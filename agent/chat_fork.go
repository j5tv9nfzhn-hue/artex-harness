package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Autumn-27/artex/agentsdk/normabackend"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/agentsdk"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/transcript"
)

// ForkChatTranscript copies only the main model log, never workspace files,
// subagent jobs, traffic or credentials. ChatAgent resumes this new session on
// its next turn. No provider or tools are invoked here. cleanup removes only the
// file created by this call, for a failed database commit.
func ForkChatTranscript(dataDir, sourceID, targetID string, history []db.Activity) (func(), error) {
	if !validChatSessionID(sourceID) || !validChatSessionID(targetID) || sourceID == targetID {
		return nil, errors.New("invalid fork session ids")
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := root.Mkdir("transcripts", 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := root.Lstat("transcripts")
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("transcripts must be a real directory")
	}
	logs, err := root.OpenRoot("transcripts")
	if err != nil {
		return nil, err
	}
	defer logs.Close()

	var records []transcript.Record
	sourceName := sourceID + ".jsonl"
	info, err = logs.Lstat(sourceName)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("source transcript must be a regular file, not a symlink")
		}
		// Refuse unexpectedly large files rather than allocating without a bound.
		if info.Size() > 256<<20 {
			return nil, errors.New("source transcript exceeds 256 MiB")
		}
		f, err := logs.Open(sourceName)
		if err != nil {
			return nil, err
		}
		opened, statErr := f.Stat()
		if statErr != nil || !os.SameFile(info, opened) {
			f.Close()
			return nil, errors.New("source transcript changed while opening")
		}
		dec := json.NewDecoder(io.LimitReader(f, (256<<20)+1))
		for {
			var record transcript.Record
			err = dec.Decode(&record)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				f.Close()
				return nil, fmt.Errorf("read source transcript: %w", err)
			}
			records = append(records, record)
		}
		if err := f.Close(); err != nil {
			return nil, err
		}
	}
	messages, _ := transcript.Messages(records)
	if len(messages) == 0 {
		records = chatRecordsFromActivities(history)
	}
	// Reassign identities without changing messages, usage or compaction markers.
	// SDK Resume uses the new file and continues its independent parent chain.
	parent := ""
	for i := range records {
		records[i].UUID = transcript.NewSessionID()
		records[i].ParentUUID = parent
		records[i].SessionID = targetID
		records[i].AgentID = ""
		records[i].IsSidechain = false
		parent = records[i].UUID
	}
	targetName := targetID + ".jsonl"
	f, err := logs.OpenFile(targetName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	created, err := f.Stat()
	if err != nil {
		f.Close()
		logs.Remove(targetName)
		return nil, err
	}
	cleanup := func() {
		r, err := os.OpenRoot(dataDir)
		if err != nil {
			return
		}
		defer r.Close()
		dir, err := r.Lstat("transcripts")
		if err != nil || !dir.IsDir() || dir.Mode()&os.ModeSymlink != 0 {
			return
		}
		l, err := r.OpenRoot("transcripts")
		if err != nil {
			return
		}
		defer l.Close()
		if current, err := l.Lstat(targetName); err == nil && os.SameFile(created, current) {
			_ = l.Remove(targetName)
		}
	}
	enc := json.NewEncoder(f)
	for _, record := range records {
		if err := enc.Encode(record); err != nil {
			f.Close()
			cleanup()
			return nil, err
		}
	}
	err = f.Sync()
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		cleanup()
		return nil, err
	}
	return cleanup, nil
}

func validChatSessionID(id string) bool {
	n, err := strconv.ParseInt(strings.TrimPrefix(id, "conv-"), 10, 64)
	return err == nil && n > 0 && id == "conv-"+strconv.FormatInt(n, 10)
}

// Without a raw SDK transcript the DB still contains complete message and tool
// bodies. Replay tools as labelled historical text, so no dangling tool calls or
// old tools execute; the model can reason about their inputs and results.
func chatRecordsFromActivities(history []db.Activity) []transcript.Record {
	var records []transcript.Record
	for _, a := range history {
		body := a.Detail
		if body == "" {
			body = a.Summary
		}
		if body == "" {
			continue
		}
		role := agentsdk.RoleAssistant
		switch a.Kind {
		case "user":
			role = agentsdk.RoleUser
		case "text", "result":
		case "tool_use", "tool_result":
			body = fmt.Sprintf("[历史 %s %s %s]\n%s", a.Kind, a.Tool, a.ToolUseID, body)
		default:
			continue
		}
		message := normabackend.ToNormaMessage(agentsdk.Message{Role: role, Content: []agentsdk.ContentBlock{agentsdk.TextBlock(body)}})
		records = append(records, transcript.Record{Type: "message", Message: &message, Timestamp: time.Now().UTC().Format(time.RFC3339Nano)})
	}
	return records
}
