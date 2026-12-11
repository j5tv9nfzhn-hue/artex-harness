package db

// 对话回滚（ADR-0011）：撤回最近一轮人类提问及其后的全部产出。
//
// 回滚只动「消息与轮次记录」；是否同时把工作区文件恢复到该轮之前由调用方
// （检查点 Restore）决定。子代理完成通知与人类消息同为 kind='user'，尾部通知
// 跳过不当作轮次起点，但会随所属轮次一并删除。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// ErrNothingToRollback 表示对话没有可撤回的人类轮次。
var ErrNothingToRollback = errors.New("没有可撤回的轮次")

// RollbackTurn 是一次回滚的结果：被撤走的用户消息（恢复为草稿）与剩余游标。
type RollbackTurn struct {
	Revision   int64  // 0 = 该轮未被分配 revision（还没起跑），文件类恢复跳过
	Draft      string // 原始消息正文（附件消息取 text 字段）
	LastSeq    int64  // 删除后剩余活动的最大 id，客户端用它重置 since 游标
	CutID      int64  // 被当作切点的用户活动 id（终点校验）
	CutOrdinal int64  // 切点是人类第几条消息（1-based，含切点；跳过通知计数），transcript 截断用
	HasAttach  bool
}

const taskNotificationPrefix = "<task-notification>"

// RollbackLastTurn deletes the newest human turn (its user activity, every later
// activity, the revision rows from that turn on) inside one transaction and
// returns the withdrawn message for the composer. Runs only when no turn is live
// (the handler enforces that), so there is no concurrent appender inside the tx.
func (d *DB) RollbackLastTurn(ctx context.Context, convID int64) (*RollbackTurn, error) {
	var userID int64
	// 跳过尾部通知（它们是某一轮的后续产物，不是轮次起点）。
	err := d.QueryRowContext(ctx, `
SELECT id FROM conversation_activities
WHERE conversation_id=$1 AND kind='user'
  AND COALESCE(detail, '') NOT LIKE $2
ORDER BY id DESC LIMIT 1`, convID, taskNotificationPrefix+"%").Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNothingToRollback
	}
	if err != nil {
		return nil, err
	}
	return d.RollbackFromTurn(ctx, convID, userID)
}

// RollbackFromTurn deletes one specific human message and everything after it
// (the bubble-level rollback: the icon sits on each user message, so any turn can
// be the cut point, not only the last one). userID must be a non-notification
// user activity of convID.
func (d *DB) RollbackFromTurn(ctx context.Context, convID, userID int64) (*RollbackTurn, error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var summary, detail sql.NullString
	err = tx.QueryRowContext(ctx, `
SELECT summary, detail FROM conversation_activities
WHERE conversation_id=$1 AND id=$2 AND kind='user'
  AND COALESCE(detail, '') NOT LIKE $3`, convID, userID, taskNotificationPrefix+"%").Scan(&summary, &detail)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNothingToRollback
	}
	if err != nil {
		return nil, err
	}

	// 该轮开始的 revision = 用户消息之后出现的最小正 revision；没起跑则为 0。
	var rev int64
	if err := tx.QueryRowContext(ctx, `
SELECT COALESCE(MIN(revision), 0) FROM conversation_activities
WHERE conversation_id=$1 AND id >= $2 AND revision > 0`, convID, userID).Scan(&rev); err != nil {
		return nil, err
	}

	// Count the cut turn BEFORE deleting it: the transcript truncation consumes
	// this 1-based ordinal, and counting after the DELETE would point one turn
	// too early (the previous completed turn would be dropped as well).
	var cutOrdinal int64
	if err := tx.QueryRowContext(ctx, `
SELECT count(*) FROM conversation_activities
WHERE conversation_id=$1 AND kind='user' AND COALESCE(detail, '') NOT LIKE $2 AND id <= $3`,
		convID, taskNotificationPrefix+"%", userID).Scan(&cutOrdinal); err != nil {
		return nil, err
	}

	// A human message can land inside a turn that started from a notification or
	// an earlier continuation (its revision predates the message id). Roll back
	// that whole revision too, not just rows after the message: otherwise its
	// pre-message activities survive and resurface under the next turn's reused
	// revision number.
	if rev > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM conversation_activities WHERE conversation_id=$1 AND (id >= $2 OR revision >= $3)`, convID, userID, rev); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM conversation_revisions WHERE conversation_id=$1 AND revision >= $2`, convID, rev); err != nil {
			return nil, err
		}
		// All revisions from the cut on are gone; the next turn must continue at
		// rev-1, not merely one below the previous counter (a middle rollback can
		// remove several revisions at once).
		if _, err := tx.ExecContext(ctx, `UPDATE conversations SET revision = GREATEST($2 - 1, 0) WHERE id=$1`, convID, rev); err != nil {
			return nil, err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `DELETE FROM conversation_activities WHERE conversation_id=$1 AND id >= $2`, convID, userID); err != nil {
			return nil, err
		}
	}

	out := &RollbackTurn{Revision: rev, Draft: detail.String, CutID: userID, CutOrdinal: cutOrdinal}
	if out.Draft == "" {
		out.Draft = summary.String
	}
	// 附件消息的 detail 是 {text, attachments} JSON：取 text 作草稿。
	var att struct {
		Text        string `json:"text"`
		Attachments []any  `json:"attachments"`
	}
	if json.Unmarshal([]byte(out.Draft), &att) == nil && att.Text != "" {
		out.Draft = att.Text
		out.HasAttach = len(att.Attachments) > 0
	}
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM conversation_activities WHERE conversation_id=$1`, convID).Scan(&out.LastSeq); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}
