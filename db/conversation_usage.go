package db

import (
	"database/sql"
	"time"
)

// ConvUsage is the latest real token sample of a conversation plus the previous
// DISTINCT sample within the same run.
type ConvUsage struct {
	InputTokens  int
	OutputTokens int
	LastAt       time.Time
	PrevInput    int
	PrevOutput   int
	PrevAt       sql.NullTime
	PrevSameRun  bool
	// Gap marks the inter-run window: a new user message exists but the new
	// run has not emitted its first usage sample yet, so Input/Output/Prev*
	// describe the PREVIOUS run's last turn (its delta is the last known
	// context size). Without this, callers presented the previous run's raw
	// cumulative counter as the current context — which clamped to 100% for
	// any multi-turn run until the first new sample landed (the "context
	// flashes full" bug). Callers should not derive a live tok/s from a Gap
	// sample.
	Gap bool
}

type usageSample struct {
	id         int64
	input, out int
	at         time.Time
}

// LatestConvUsage returns the newest usage sample and the previous distinct one.
//
// Two traps this closes:
//
//   - The runner's counters are cumulative per run, so a model turn's own input
//     is the delta from the previous sample (not the running sum). A long run
//     otherwise reads as an overflowing context.
//   - The terminal `result` row repeats the last `usage` row's counters a few ms
//     later. Pairing against that duplicate yields a zero delta — which is what
//     made output speed show 0 tok/s. Duplicates are skipped.
//
// A sample older than the run's `user` boundary belongs to a previous run; it is
// not a valid baseline, so PrevSameRun stays false and the caller reports the
// raw (resumed) context size for the first turn of a run.
//
// The one exception is the inter-run gap: the newest sample overall is still
// pre-boundary because the new run has produced nothing yet. Presenting its
// raw cumulative counter as the current context size reads as a full window
// (a multi-turn run's cumulative input dwarfs any window), so in that case we
// instead pair it with the previous distinct sample of ITS OWN run and flag
// Gap — the caller shows that last real delta (last known context size)
// until the new run's first sample lands.
func (d *DB) LatestConvUsage(convID int64) (ConvUsage, bool, error) {
	var u ConvUsage
	var boundary int64
	if err := d.QueryRow(`SELECT COALESCE(max(id),0) FROM conversation_activities
WHERE conversation_id=$1 AND kind='user'`, convID).Scan(&boundary); err != nil {
		return u, false, err
	}
	rows, err := d.Query(`
SELECT id, COALESCE(input_tokens,0), COALESCE(output_tokens,0), created_at
FROM conversation_activities
WHERE conversation_id=$1 AND kind IN ('usage','result')
  AND (input_tokens IS NOT NULL OR output_tokens IS NOT NULL)
ORDER BY id DESC LIMIT 30`, convID)
	if err != nil {
		return u, false, err
	}
	defer rows.Close()
	samples := make([]usageSample, 0, 30)
	for rows.Next() {
		var s usageSample
		if err := rows.Scan(&s.id, &s.input, &s.out, &s.at); err != nil {
			return u, false, err
		}
		samples = append(samples, s)
	}
	if err := rows.Err(); err != nil {
		return u, false, err
	}
	if len(samples) == 0 {
		return u, false, nil
	}
	latest := samples[0]
	u.InputTokens, u.OutputTokens, u.LastAt = latest.input, latest.out, latest.at
	if latest.id <= boundary {
		// Inter-run gap: pair against the previous run's own boundary (the
		// user row that started the run `latest` belongs to), not the current
		// one. A single-turn previous run has no distinct in-run predecessor —
		// then the raw value IS that turn's context size and PrevSameRun=false
		// (raw) is correct, exactly like a first turn.
		var prevBoundary int64
		if err := d.QueryRow(`SELECT COALESCE(max(id),0) FROM conversation_activities
	WHERE conversation_id=$1 AND kind='user' AND id < $2`, convID, latest.id).Scan(&prevBoundary); err != nil {
			return u, false, err
		}
		for _, s := range samples[1:] {
			if s.input == latest.input && s.out == latest.out {
				continue // duplicate emitted by the terminal result row
			}
			if s.id <= prevBoundary {
				break
			}
			u.PrevInput, u.PrevOutput = s.input, s.out
			u.PrevAt = sql.NullTime{Time: s.at, Valid: true}
			u.PrevSameRun = true
			u.Gap = true
			break
		}
		return u, true, nil
	}
	for _, s := range samples[1:] {
		if s.input == latest.input && s.out == latest.out {
			continue // duplicate emitted by the terminal result row
		}
		if s.id <= boundary {
			break // previous run: no valid baseline
		}
		u.PrevInput, u.PrevOutput = s.input, s.out
		u.PrevAt = sql.NullTime{Time: s.at, Valid: true}
		u.PrevSameRun = true
		break
	}
	return u, true, nil
}

// ConvTokenDailyAll aggregates conversation token usage per UTC day. The heat
// grid merges this with TokenDailyAll so chat usage shows up alongside tasks.
func (d *DB) ConvTokenDailyAll(days int) ([]DailyTokenBucket, error) {
	if days <= 0 {
		days = 30
	}
	rows, err := d.Query(`
SELECT TO_CHAR(DATE_TRUNC('day', created_at AT TIME ZONE 'UTC'), 'YYYY-MM-DD') AS day,
       COALESCE(SUM(input_tokens), 0),
       COALESCE(SUM(output_tokens), 0),
       COALESCE(SUM(cache_read_tokens), 0)
FROM conversation_activities
WHERE kind = 'result' AND created_at >= NOW() - ($1 * INTERVAL '1 day')
GROUP BY day ORDER BY day`, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DailyTokenBucket
	for rows.Next() {
		var b DailyTokenBucket
		if err := rows.Scan(&b.Day, &b.InputTokens, &b.OutputTokens, &b.CacheReadTokens); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ConvSearchHit is one conversation activity matching a free-text search.
type ConvSearchHit struct {
	ID      int64  `json:"id"`
	Kind    string `json:"kind"`
	Summary string `json:"summary"`
	Detail  string `json:"detail"`
}

// SearchConvActivities searches one conversation's summary and full detail,
// newest first. limit is clamped by the caller.
func (d *DB) SearchConvActivities(convID int64, q string, limit int) ([]ConvSearchHit, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := d.Query(`
SELECT id, COALESCE(kind,''), COALESCE(summary,''), COALESCE(detail,'')
FROM conversation_activities
WHERE conversation_id=$1 AND (summary ILIKE '%'||$2||'%' OR detail ILIKE '%'||$2||'%')
ORDER BY id DESC LIMIT $3`, convID, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ConvSearchHit{}
	for rows.Next() {
		var h ConvSearchHit
		if err := rows.Scan(&h.ID, &h.Kind, &h.Summary, &h.Detail); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
