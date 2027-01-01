package worldintel

import (
	"context"
	"database/sql"
	"math"
	"strings"
)

// PriceLookupFunc resolves a current cached/live market price for (venue, symbol) without blocking on external RPC storms.
type PriceLookupFunc func(ctx context.Context, venue, symbol string) (float64, bool)

// OutcomeCheckpointInput schedules delayed +15m / +4h / +24h forward-return reflection for a story.
type OutcomeCheckpointInput struct {
	StoryID      string
	SourceID     string
	Symbol       string
	Venue        string
	Direction    int     // +1 bullish, -1 bearish
	EntryPrice   float64 // price at story arrival/action
	EntryYesProb float64 // optional 0..1 crowd probability
	EntryAt      int64   // Unix seconds
}

// OutcomeCheckpoint tracks realized delayed forward returns (+15m, +4h, +24h) for a news catalyst.
type OutcomeCheckpoint struct {
	StoryID      string   `json:"storyId"`
	SourceID     string   `json:"sourceId,omitempty"`
	Symbol       string   `json:"symbol"`
	Venue        string   `json:"venue"`
	Direction    int      `json:"direction"`
	EntryPrice   float64  `json:"entryPrice"`
	EntryYesProb float64  `json:"entryYesProb,omitempty"`
	EntryAt      int64    `json:"entryAt"`
	Eval15mDone  bool     `json:"eval15mDone"`
	Eval4hDone   bool     `json:"eval4hDone"`
	Eval24hDone  bool     `json:"eval24hDone"`
	Ret15mBps    *float64 `json:"ret15mBps,omitempty"`
	Ret4hBps     *float64 `json:"ret4hBps,omitempty"`
	Ret24hBps    *float64 `json:"ret24hBps,omitempty"`
	BrierScore   *float64 `json:"brierScore,omitempty"`
	UpdatedAt    int64    `json:"updatedAt"`
}

func initOutcomeCheckpointsTable(db *sql.DB) error {
	const ddl = `
CREATE TABLE IF NOT EXISTS news_outcome_checkpoints (
	story_id TEXT NOT NULL,
	source_id TEXT NOT NULL,
	symbol TEXT NOT NULL,
	venue TEXT NOT NULL,
	direction INTEGER NOT NULL,
	entry_price REAL NOT NULL,
	entry_yes_prob REAL NOT NULL,
	entry_at INTEGER NOT NULL,
	eval_15m_done INTEGER NOT NULL DEFAULT 0,
	eval_4h_done INTEGER NOT NULL DEFAULT 0,
	eval_24h_done INTEGER NOT NULL DEFAULT 0,
	ret_15m_bps REAL NOT NULL DEFAULT 0,
	ret_4h_bps REAL NOT NULL DEFAULT 0,
	ret_24h_bps REAL NOT NULL DEFAULT 0,
	brier_score REAL NOT NULL DEFAULT -1,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (story_id, symbol)
);
CREATE INDEX IF NOT EXISTS idx_news_outcomes_due ON news_outcome_checkpoints(eval_24h_done, entry_at DESC);
`
	_, err := db.Exec(ddl)
	return err
}

func (s *store) enqueueOutcomeCheckpoint(ctx context.Context, in OutcomeCheckpointInput, nowSec int64) error {
	storyID := strings.TrimSpace(in.StoryID)
	symbol := strings.ToUpper(strings.TrimSpace(in.Symbol))
	if storyID == "" || symbol == "" || in.EntryPrice <= 0 || math.IsNaN(in.EntryPrice) || math.IsInf(in.EntryPrice, 0) {
		return nil
	}
	venue := strings.ToLower(strings.TrimSpace(in.Venue))
	if venue == "" {
		venue = "hyperliquid"
	}
	dir := in.Direction
	if dir < 0 {
		dir = -1
	} else {
		dir = 1
	}
	entryAt := in.EntryAt
	if entryAt <= 0 {
		entryAt = nowSec
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `
INSERT INTO news_outcome_checkpoints
	(story_id, source_id, symbol, venue, direction, entry_price, entry_yes_prob, entry_at, updated_at)
SELECT ?, ?, ?, ?, ?, ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM news_stories WHERE story_id=?1 AND phase IN ('superseded','retracted'))
ON CONFLICT(story_id, symbol) DO UPDATE SET
	entry_yes_prob = CASE WHEN excluded.entry_yes_prob > 0 THEN excluded.entry_yes_prob ELSE news_outcome_checkpoints.entry_yes_prob END,
	source_id = CASE WHEN news_outcome_checkpoints.source_id = '' THEN excluded.source_id ELSE news_outcome_checkpoints.source_id END`,
		storyID, strings.TrimSpace(in.SourceID), symbol, venue, dir, in.EntryPrice, in.EntryYesProb, entryAt, nowSec)
	return err
}

func (s *store) listOutcomeCheckpoints(ctx context.Context, limit int) ([]OutcomeCheckpoint, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.readDB.QueryContext(ctx, `
SELECT story_id, source_id, symbol, venue, direction, entry_price, entry_yes_prob, entry_at,
       eval_15m_done, eval_4h_done, eval_24h_done, ret_15m_bps, ret_4h_bps, ret_24h_bps, brier_score, updated_at
FROM news_outcome_checkpoints
ORDER BY entry_at DESC
LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OutcomeCheckpoint{}
	for rows.Next() {
		var (
			cp                        OutcomeCheckpoint
			d15, d4h, d24             int
			r15, r4h, r24, brierScore float64
		)
		if err := rows.Scan(
			&cp.StoryID, &cp.SourceID, &cp.Symbol, &cp.Venue, &cp.Direction,
			&cp.EntryPrice, &cp.EntryYesProb, &cp.EntryAt,
			&d15, &d4h, &d24, &r15, &r4h, &r24, &brierScore, &cp.UpdatedAt,
		); err != nil {
			continue
		}
		cp.Eval15mDone = d15 != 0
		cp.Eval4hDone = d4h != 0
		cp.Eval24hDone = d24 != 0
		if cp.Eval15mDone {
			v := r15
			cp.Ret15mBps = &v
		}
		if cp.Eval4hDone {
			v := r4h
			cp.Ret4hBps = &v
		}
		if cp.Eval24hDone {
			v := r24
			cp.Ret24hBps = &v
		}
		if brierScore >= 0 {
			v := brierScore
			cp.BrierScore = &v
		}
		out = append(out, cp)
	}
	return out, nil
}

// EnqueueOutcomeCheckpoint schedules delayed +15m / +4h / +24h forward-return reflection for a story.
func (s *Service) EnqueueOutcomeCheckpoint(ctx context.Context, in OutcomeCheckpointInput) error {
	if s == nil || s.store == nil {
		return nil
	}
	return s.store.enqueueOutcomeCheckpoint(ctx, in, s.now().UTC().Unix())
}

// ListOutcomeCheckpoints returns recent realized +15m / +4h / +24h outcome evaluations.
func (s *Service) ListOutcomeCheckpoints(ctx context.Context, limit int) ([]OutcomeCheckpoint, error) {
	if s == nil || s.store == nil {
		return nil, nil
	}
	return s.store.listOutcomeCheckpoints(ctx, limit)
}

// ProcessDueOutcomeCheckpoints resolves any due +15m, +4h, or +24h outcome checkpoints against
// live/cached market prices and updates news_source_stats.avg_post_15m_move_bps for empirical scorecards.
func (s *Service) ProcessDueOutcomeCheckpoints(ctx context.Context, lookup PriceLookupFunc) (int, error) {
	if s == nil || s.store == nil || lookup == nil {
		return 0, nil
	}
	nowSec := s.now().UTC().Unix()
	rows, err := s.store.readDB.QueryContext(ctx, `
SELECT story_id, source_id, symbol, venue, direction, entry_price, entry_yes_prob, entry_at,
       eval_15m_done, eval_4h_done, eval_24h_done, ret_15m_bps, ret_4h_bps, ret_24h_bps, brier_score
FROM news_outcome_checkpoints
WHERE eval_24h_done = 0 AND entry_at <= ?
ORDER BY entry_at ASC
LIMIT 64`, nowSec-900)
	if err != nil {
		return 0, err
	}
	type pendingRow struct {
		storyID, sourceID, symbol, venue string
		direction                        int
		entryPrice, entryYesProb         float64
		entryAt                          int64
		d15, d4h, d24                    int
		r15, r4h, r24, brier             float64
	}
	var pending []pendingRow
	for rows.Next() {
		var r pendingRow
		if err := rows.Scan(
			&r.storyID, &r.sourceID, &r.symbol, &r.venue, &r.direction,
			&r.entryPrice, &r.entryYesProb, &r.entryAt,
			&r.d15, &r.d4h, &r.d24, &r.r15, &r.r4h, &r.r24, &r.brier,
		); err == nil {
			pending = append(pending, r)
		}
	}
	rows.Close()

	processed := 0
	for _, r := range pending {
		age := nowSec - r.entryAt
		due15 := r.d15 == 0 && age >= 900
		due4h := r.d4h == 0 && age >= 14400
		due24h := r.d24 == 0 && age >= 86400
		if !due15 && !due4h && !due24h {
			continue
		}
		curPx, ok := lookup(ctx, r.venue, r.symbol)
		if !ok || curPx <= 0 || math.IsNaN(curPx) || math.IsInf(curPx, 0) || r.entryPrice <= 0 {
			continue
		}
		rawBps := ((curPx - r.entryPrice) / r.entryPrice) * 10000.0
		dirBps := math.Round(rawBps*float64(r.direction)*100) / 100
		if due15 {
			r.d15 = 1
			r.r15 = dirBps
		}
		if due4h {
			r.d4h = 1
			r.r4h = dirBps
		}
		if due24h {
			r.d24 = 1
			r.r24 = dirBps
			if r.entryYesProb > 0 && r.entryYesProb < 1 {
				realized := 0.0
				if dirBps > 0 {
					realized = 1.0
				}
				r.brier = math.Round(math.Pow(r.entryYesProb-realized, 2)*10000) / 10000
			}
		}

		s.store.mu.Lock()
		res, uErr := s.store.db.ExecContext(ctx, `
UPDATE news_outcome_checkpoints
SET eval_15m_done = ?, eval_4h_done = ?, eval_24h_done = ?,
    ret_15m_bps = ?, ret_4h_bps = ?, ret_24h_bps = ?, brier_score = ?, updated_at = ?
WHERE story_id = ? AND symbol = ?`,
			r.d15, r.d4h, r.d24, r.r15, r.r4h, r.r24, r.brier, nowSec, r.storyID, r.symbol)
		if uErr == nil {
			if n, err := res.RowsAffected(); err != nil || n == 0 {
				s.store.mu.Unlock()
				continue
			}
		}
		if uErr == nil && due15 && strings.TrimSpace(r.sourceID) != "" {
			// Exponentially blended running average into news_source_stats.avg_post_15m_move_bps
			var prevAvg float64
			if qErr := s.store.db.QueryRowContext(ctx, `SELECT avg_post_15m_move_bps FROM news_source_stats WHERE source_id = ?`, r.sourceID).Scan(&prevAvg); qErr == nil {
				nextAvg := dirBps
				if prevAvg != 0 {
					nextAvg = math.Round((prevAvg*0.8+dirBps*0.2)*100) / 100
				}
				_, _ = s.store.db.ExecContext(ctx, `UPDATE news_source_stats SET avg_post_15m_move_bps = ?, updated_at = ? WHERE source_id = ?`, nextAvg, nowSec, r.sourceID)
			}
		}
		s.store.mu.Unlock()
		if uErr == nil {
			processed++
		}
	}
	return processed, nil
}
