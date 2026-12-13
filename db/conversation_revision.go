package db

import (
	"context"
	"encoding/json"
	"time"
)

// ConversationRevision reads the current turn revision (0 before the first
// turn). Used to stamp out-of-band system activities (insert-delivery acks)
// into the turn they happened in, so trajectory/replay group them correctly.
func (d *DB) ConversationRevision(id int64) (int64, error) {
	if d == nil || id <= 0 {
		return 0, nil
	}
	var rev int64
	err := d.QueryRow(`SELECT revision FROM conversations WHERE id=$1`, id).Scan(&rev)
	return rev, err
}

// NextConversationRevision allocates the next revision for a conversation and
// records the turn boundary in one transaction. It mirrors NextRevision, which
// does the same for tasks: the UPDATE ... RETURNING on conversations takes the
// row lock, so two concurrent turns can never receive the same revision.
//
// A conversation deleted underneath the run returns (0, nil) instead of an error;
// revision bookkeeping must never fail the chat turn.
func (d *DB) NextConversationRevision(ctx context.Context, convID int64, turnKind, turnRef, summary string) (int64, error) {
	if d == nil || convID <= 0 {
		return 0, nil
	}
	if len(summary) > harnessSummaryMax {
		summary = truncateUTF8Safe(summary, harnessSummaryMax)
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var rev int64
	err = tx.QueryRowContext(ctx,
		`UPDATE conversations SET revision = revision + 1 WHERE id = $1 RETURNING revision`,
		convID).Scan(&rev)
	if err != nil {
		if err.Error() == "sql: no rows in result set" {
			return 0, nil
		}
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO conversation_revisions(conversation_id, revision, turn_kind, turn_ref, summary)
VALUES ($1,$2,$3,$4,$5)
ON CONFLICT (conversation_id, revision) DO NOTHING`,
		convID, rev, turnKind, turnRef, summary); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return rev, nil
}

// ConvRevision is one recorded conversation turn boundary.
type ConvRevision struct {
	Revision  int64  `json:"revision"`
	TurnKind  string `json:"turn_kind"`
	TurnRef   string `json:"turn_ref"`
	Summary   string `json:"summary"`
	CreatedAt string `json:"created_at"`
}

// ListConvRevisions returns turn boundaries with revision > since, oldest first.
func (d *DB) ListConvRevisions(convID, since int64, limit int) ([]ConvRevision, error) {
	if d == nil || convID <= 0 {
		return nil, nil
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := d.Query(`
SELECT revision, COALESCE(turn_kind,''), COALESCE(turn_ref,''), COALESCE(summary,''), created_at::text
FROM conversation_revisions
WHERE conversation_id=$1 AND revision > $2
ORDER BY revision ASC LIMIT $3`, convID, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ConvRevision, 0, 16)
	for rows.Next() {
		var r ConvRevision
		if err := rows.Scan(&r.Revision, &r.TurnKind, &r.TurnRef, &r.Summary, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ConversationExists checks replay source identity without losing cancellation.
func (d *DB) ConversationExists(ctx context.Context, id int64) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if d == nil || id <= 0 {
		return false, nil
	}
	var exists bool
	err := d.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations WHERE id=$1)`, id).Scan(&exists)
	return exists, err
}

// ListConvRevisionsPage reads inclusive revision bounds after the exclusive
// revision cursor. Unlike the legacy list method it supports request cancellation.
func (d *DB) ListConvRevisionsPage(ctx context.Context, convID, from, to, after int64, limit int) ([]ConvRevision, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d == nil || convID <= 0 {
		return nil, nil
	}
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	rows, err := d.QueryContext(ctx, `
SELECT revision, COALESCE(turn_kind,''), COALESCE(turn_ref,''), COALESCE(summary,''), created_at
FROM conversation_revisions
WHERE conversation_id=$1 AND revision >= $2 AND ($3::bigint <= 0 OR revision <= $3) AND revision > $4
ORDER BY revision ASC LIMIT $5`, convID, from, to, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ConvRevision, 0)
	for rows.Next() {
		var r ConvRevision
		var at time.Time
		if err := rows.Scan(&r.Revision, &r.TurnKind, &r.TurnRef, &r.Summary, &at); err != nil {
			return nil, err
		}
		// PostgreSQL's timestamp::text is not RFC3339; normalize only the new
		// paging contract so replay metadata does not silently lose its time.
		r.CreatedAt = at.Format(time.RFC3339Nano)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ConvActivityRevisionsPage reads full activity rows in inclusive revision
// bounds after an exclusive activity id cursor. IDs, not offsets or revisions,
// allow arbitrarily many activities in one turn without skips or duplicates.
func (d *DB) ConvActivityRevisionsPage(ctx context.Context, convID, from, to, afterID int64, limit int) ([]Activity, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d == nil || convID <= 0 {
		return nil, nil
	}
	if limit <= 0 || limit > 5000 {
		limit = 5000
	}
	rows, err := d.QueryContext(ctx, `
SELECT id, revision, COALESCE(worker,''), COALESCE(kind,''), COALESCE(tool,''), COALESCE(tool_use_id,''),
       is_error, COALESCE(summary,''), COALESCE(detail,''), created_at,
       input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, metadata
FROM conversation_activities
WHERE conversation_id=$1 AND revision >= $2 AND ($3::bigint <= 0 OR revision <= $3) AND id > $4
ORDER BY id ASC LIMIT $5`, convID, from, to, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Activity, 0)
	for rows.Next() {
		var a Activity
		if err := rows.Scan(&a.ID, &a.Revision, &a.Worker, &a.Kind, &a.Tool, &a.ToolUseID,
			&a.IsError, &a.Summary, &a.Detail, &a.CreatedAt,
			&a.InputTokens, &a.OutputTokens, &a.CacheReadTokens, &a.CacheWriteTokens, &a.Metadata); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AppendConvActivityRev records one step stamped with its turn revision.
// AppendConvActivity uses Activity.Revision (0 for legacy/out-of-turn callers).
func (d *DB) AppendConvActivityRev(convID, revision int64, a Activity) (int64, error) {
	metadata := a.Metadata
	if len(metadata) == 0 {
		metadata = json.RawMessage(`{}`)
	}
	var id int64
	err := d.QueryRow(`
INSERT INTO conversation_activities(conversation_id, revision, worker, kind, tool, tool_use_id, is_error, summary, detail, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, metadata)
VALUES ($1,$2,NULLIF($3,''),NULLIF($4,''),NULLIF($5,''),NULLIF($6,''),$7,NULLIF($8,''),NULLIF($9,''),$10,$11,$12,$13,$14)
RETURNING id`, convID, revision, utf8Clean(a.Worker), utf8Clean(a.Kind), utf8Clean(a.Tool), utf8Clean(a.ToolUseID), a.IsError,
		utf8Clean(a.Summary), utf8Clean(a.Detail), a.InputTokens, a.OutputTokens, a.CacheReadTokens, a.CacheWriteTokens, metadata).Scan(&id)
	return id, err
}

// LinkConvActivitySources associates only the explicitly supplied input rows with
// their consuming turn. Inline inputs may already belong to an earlier revision;
// preserve that arrival revision, recording subsequent delivery in the ack instead.
func (d *DB) LinkConvActivitySources(convID, revision int64, ids []int64) error {
	if revision <= 0 || len(ids) == 0 {
		return nil
	}
	_, err := d.Exec(`UPDATE conversation_activities SET revision=$2
WHERE conversation_id=$1 AND id=ANY($3) AND revision=0`, convID, revision, ids)
	return err
}

// ConvActivityRevisions loads the conversation's activity rows in [from, to]
// revision order, carrying full detail and usage. This is the trajectory/replay
// source for conversations (the analogue of TurnItemsInRange + ActivityByIDs).
func (d *DB) ConvActivityRevisions(convID, from, to int64, limit int) ([]Activity, error) {
	if d == nil || convID <= 0 {
		return nil, nil
	}
	if limit <= 0 || limit > 20000 {
		limit = 5000
	}
	if to <= 0 {
		to = 1<<62 - 1
	}
	rows, err := d.Query(`
SELECT id, revision, COALESCE(worker,''), COALESCE(kind,''), COALESCE(tool,''), COALESCE(tool_use_id,''),
       is_error, COALESCE(summary,''), COALESCE(detail,''), created_at,
       input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, metadata
FROM conversation_activities
WHERE conversation_id=$1 AND revision >= $2 AND revision <= $3
ORDER BY id ASC LIMIT $4`, convID, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Activity, 0, 256)
	for rows.Next() {
		var a Activity
		var rev int64
		if err := rows.Scan(&a.ID, &rev, &a.Worker, &a.Kind, &a.Tool, &a.ToolUseID,
			&a.IsError, &a.Summary, &a.Detail, &a.CreatedAt,
			&a.InputTokens, &a.OutputTokens, &a.CacheReadTokens, &a.CacheWriteTokens, &a.Metadata); err != nil {
			return nil, err
		}
		a.Revision = rev
		out = append(out, a)
	}
	return out, rows.Err()
}
