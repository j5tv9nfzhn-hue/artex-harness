package replay

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/db"
)

var ErrNoConversation = errors.New("conversation not found")

// ConversationSource is the paged, cancelable observation contract shared by the
// HTTP projection and the offline gate. Cursors are exclusive; bounds inclusive.
type ConversationSource interface {
	ConversationExists(context.Context, int64) (bool, error)
	ConvActivityRevisionsPage(context.Context, int64, int64, int64, int64, int) ([]db.Activity, error)
	ListConvRevisionsPage(context.Context, int64, int64, int64, int64, int) ([]db.ConvRevision, error)
}

// LoadConversation reads every page in [from,to]. Zero to means unbounded; the
// requested bounds and numeric task label deliberately preserve the HTTP wire
// contract. This is a read projection, not a transactional snapshot of a live run.
func LoadConversation(ctx context.Context, d ConversationSource, id, from, to int64) (*Run, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d == nil || id <= 0 {
		return nil, ErrNoConversation
	}
	exists, err := d.ConversationExists(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get conversation: %w", err)
	}
	if !exists {
		return nil, ErrNoConversation
	}
	const activityPage = 5000
	const revisionPage = 1000
	var events []Event
	var after int64
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		acts, err := d.ConvActivityRevisionsPage(ctx, id, from, to, after, activityPage)
		if err != nil {
			return nil, fmt.Errorf("conversation activities: %w", err)
		}
		for _, a := range acts {
			if a.ID <= after || a.Revision < from || (to > 0 && a.Revision > to) {
				return nil, errors.New("invalid conversation activity page")
			}
			after = a.ID
			e := Event{Revision: a.Revision, ActivityID: a.ID, Kind: a.Kind, Worker: a.Worker,
				Tool: a.Tool, ToolUseID: a.ToolUseID, Summary: a.Summary, Detail: a.Detail,
				IsError: a.IsError, At: a.CreatedAt}
			if a.InputTokens != nil {
				e.InputTokens = *a.InputTokens
			}
			if a.OutputTokens != nil {
				e.OutputTokens = *a.OutputTokens
			}
			if a.CacheReadTokens != nil {
				e.CacheReadTokens = *a.CacheReadTokens
			}
			if a.CacheWriteTokens != nil {
				e.CacheWriteTokens = *a.CacheWriteTokens
			}
			events = append(events, e)
		}
		if len(acts) < activityPage {
			break
		}
	}
	run := Build(strconv.FormatInt(id, 10), 0, events)
	run.From, run.To = from, to
	// Index boundaries once: SetTurnMeta's per-call scan/sort becomes quadratic
	// precisely for the long conversations this loader is intended to preserve.
	turns := make(map[int64]*Turn, len(run.Turns))
	for i := range run.Turns {
		turns[run.Turns[i].Revision] = &run.Turns[i]
	}
	// Keep added boundaries separately, so append cannot invalidate map pointers.
	var added []Turn
	after = -1
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		revs, err := d.ListConvRevisionsPage(ctx, id, from, to, after, revisionPage)
		if err != nil {
			return nil, fmt.Errorf("conversation revisions: %w", err)
		}
		for _, rv := range revs {
			if rv.Revision <= after || rv.Revision < from || (to > 0 && rv.Revision > to) {
				return nil, errors.New("invalid conversation revision page")
			}
			after = rv.Revision
			at, err := time.Parse(time.RFC3339Nano, rv.CreatedAt)
			if err != nil {
				return nil, fmt.Errorf("conversation revision %d timestamp: %w", rv.Revision, err)
			}
			if turn := turns[rv.Revision]; turn != nil {
				turn.Kind, turn.Ref, turn.Summary, turn.At = rv.TurnKind, rv.TurnRef, rv.Summary, at
			} else {
				added = append(added, Turn{Revision: rv.Revision, Kind: rv.TurnKind, Ref: rv.TurnRef, Summary: rv.Summary, At: at})
			}
		}
		if len(revs) < revisionPage {
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	run.Turns = append(run.Turns, added...)
	sort.Slice(run.Turns, func(i, j int) bool { return run.Turns[i].Revision < run.Turns[j].Revision })
	return run, nil
}
