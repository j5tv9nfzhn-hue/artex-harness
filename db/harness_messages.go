package db

import "context"

// HarnessMessage keeps the acceptance order independently of an in-memory loop.
// A handed-off message is retained for diagnosis, never restored as pending.
type HarnessMessage struct {
	ID    int64
	Input string
}

func (d *DB) EnqueueHarnessMessage(ctx context.Context, taskID int64, input string) (HarnessMessage, error) {
	message := HarnessMessage{Input: input}
	err := d.QueryRowContext(ctx, `INSERT INTO task_harness_messages(task_id, input)
		VALUES ($1, $2) RETURNING id`, taskID, input).Scan(&message.ID)
	return message, err
}

func (d *DB) PendingHarnessMessages(ctx context.Context, taskID int64) ([]HarnessMessage, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, input FROM task_harness_messages
		WHERE task_id=$1 AND handed_off_at IS NULL ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var messages []HarnessMessage
	for rows.Next() {
		var message HarnessMessage
		if err := rows.Scan(&message.ID, &message.Input); err != nil {
			return nil, err
		}
		messages = append(messages, message)
	}
	return messages, rows.Err()
}

// HandoffHarnessMessage commits before Prompt can call the provider or tools.
// PostgreSQL and the JSONL transcript cannot commit atomically: a crash between
// this mark and Prompt's transcript append may leave an unexecuted handed-off
// input. Keeping the mark prevents automatic replay of already executed tools.
func (d *DB) HandoffHarnessMessage(ctx context.Context, taskID, messageID int64) error {
	_, err := d.ExecContext(ctx, `UPDATE task_harness_messages SET handed_off_at=now()
		WHERE task_id=$1 AND id=$2 AND handed_off_at IS NULL`, taskID, messageID)
	return err
}
