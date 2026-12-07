package db

import "database/sql"

// ForkConversation publishes the new thread and its cloned activities together.
// prepare writes the independent model transcript before commit; its cleanup is
// called on ANY later failure. The caller must reserve the source against runs.
func (d *DB) ForkConversation(sourceID int64, title string, prepare func(*Conversation, []Activity) (func(), error)) (*Conversation, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	source, err := scanConv(tx.QueryRow(`SELECT `+convCols+` FROM conversations WHERE id=$1 FOR SHARE`, sourceID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// A fork inherits the source's model pin and depth; both are properties of
	// the thread being continued, not of the (snapshotted) messages.
	child, err := scanConv(tx.QueryRow(`INSERT INTO conversations(agent_key,title,parent_id,thinking_type,reasoning_effort)
VALUES($1,$2,$3,$4,$5) RETURNING `+convCols, source.AgentKey, title, source.ID, source.ThinkingType, source.ReasoningEffort))
	if err != nil {
		return nil, err
	}
	if err := lockLLMProfileForReference(tx, source.LLMProfileID); err != nil {
		return nil, err
	}
	if source.LLMProfileID != nil {
		child, err = scanConv(tx.QueryRow(`UPDATE conversations SET llm_profile_id=$2 WHERE id=$1 RETURNING `+convCols, child.ID, source.LLMProfileID))
		if err != nil {
			return nil, err
		}
	}
	// Deliberately omit id: each clone receives a fresh sequence cursor. Preserve
	// full detail (including tool inputs/results), not just sidebar summaries.
	_, err = tx.Exec(`INSERT INTO conversation_activities
(conversation_id,worker,kind,tool,tool_use_id,is_error,summary,detail,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,created_at)
SELECT $2,worker,kind,tool,tool_use_id,is_error,summary,detail,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,created_at
FROM conversation_activities WHERE conversation_id=$1 ORDER BY id`, source.ID, child.ID)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(`SELECT COALESCE(kind,''), COALESCE(tool,''), COALESCE(tool_use_id,''), COALESCE(summary,''), COALESCE(detail,'')
FROM conversation_activities WHERE conversation_id=$1 ORDER BY id`, child.ID)
	if err != nil {
		return nil, err
	}
	var history []Activity
	for rows.Next() {
		var a Activity
		if err := rows.Scan(&a.Kind, &a.Tool, &a.ToolUseID, &a.Summary, &a.Detail); err != nil {
			rows.Close()
			return nil, err
		}
		history = append(history, a)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	cleanup, err := prepare(&child, history)
	committed := false
	defer func() {
		if !committed && cleanup != nil {
			cleanup()
		}
	}()
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	committed = true
	return &child, nil
}
