package server

import (
	"context"
	"fmt"

	"github.com/Autumn-27/artex/db"
)

// Called before publishing a reloaded task or starting any runtime for it.
func (m *Manager) restoreHarnessMessages(t *Task) error {
	if !t.HarnessMode || m.pg == nil {
		return nil
	}
	messages, err := m.pg.PendingHarnessMessages(context.Background(), taskIDInt(t.ID))
	if err != nil {
		return err
	}
	if len(messages) > harnessInboxDepth {
		return fmt.Errorf("persisted harness inbox exceeds capacity: %d", len(messages))
	}
	for _, message := range messages {
		if !t.pushHarnessMessageLocked(message) {
			return fmt.Errorf("restore harness inbox is full")
		}
	}
	return nil
}

// The caller holds harnessMu through durable acceptance and channel publication.
func (m *Manager) persistHarnessMessage(t *Task, input string) (db.HarnessMessage, error) {
	if m.pg == nil {
		return db.HarnessMessage{Input: input}, nil
	}
	return m.pg.EnqueueHarnessMessage(context.Background(), taskIDInt(t.ID), input)
}

// Called after transcript restoration, immediately before Prompt. Failure leaves
// both the local input and its durable pending row available for another attempt.
// Lock order stays concMu -> harnessMu; this path never acquires concMu.
func (e *Engine) handoffHarnessMessage(ctx context.Context, t *Task, message db.HarnessMessage) error {
	t.harnessMu.Lock()
	defer t.harnessMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if message.ID != 0 && e.m.pg != nil {
		if err := e.m.pg.HandoffHarnessMessage(ctx, taskIDInt(t.ID), message.ID); err != nil {
			return err
		}
	}
	if t.harnessPending > 0 {
		t.harnessPending--
	}
	return nil
}
