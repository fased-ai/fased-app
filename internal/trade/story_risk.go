package trade

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

const storyRiskWindowSec = 24 * 3600

// ErrStoryRiskRejected indicates an order exceeded per-story or correlated-cluster exposure ceilings.
var ErrStoryRiskRejected = fmt.Errorf("%w: story risk cap", ErrRiskRejected)

// StoryRiskAllocation records an atomic notional allocation attributed to a canonical news story
// and optional correlated macro/sector cluster key.
type StoryRiskAllocation struct {
	Environment string  `json:"environment"`
	ID          string  `json:"id"`
	StoryID     string  `json:"storyId"`
	ClusterKey  string  `json:"clusterKey,omitempty"`
	TaskID      string  `json:"taskId,omitempty"`
	PlanID      string  `json:"planId,omitempty"`
	Venue       string  `json:"venue"`
	Symbol      string  `json:"symbol"`
	Side        string  `json:"side"`
	NotionalUSD float64 `json:"notionalUsd"`
	CreatedAt   int64   `json:"createdAt"`
}

func initStoryRiskSchema(ctx context.Context, db *sql.DB) error {
	const ddl = `
CREATE TABLE IF NOT EXISTS story_risk_allocations(
	id TEXT PRIMARY KEY,
	story_id TEXT NOT NULL DEFAULT '',
	cluster_key TEXT NOT NULL DEFAULT '',
	task_id TEXT NOT NULL DEFAULT '',
	plan_id TEXT NOT NULL DEFAULT '',
	venue TEXT NOT NULL,
	symbol TEXT NOT NULL,
	side TEXT NOT NULL,
	notional_usd REAL NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_story_risk_story ON story_risk_allocations (story_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_story_risk_cluster ON story_risk_allocations (cluster_key, created_at DESC);
`
	if _, err := db.ExecContext(ctx, ddl); err != nil {
		return err
	}
	var exists bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pragma_table_info('story_risk_allocations') WHERE name='environment')`).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	// Preserve old allocations and their conservative cap until they expire.
	_, err := db.ExecContext(ctx, `ALTER TABLE story_risk_allocations ADD COLUMN environment TEXT NOT NULL DEFAULT ''`)
	return err
}

func (st *store) storyAllocatedUSD(ctx context.Context, storyID string, sinceSec int64, environment string) (float64, error) {
	return st.allocatedUSD(ctx, storyID, sinceSec, environment, false)
}

func (st *store) clusterAllocatedUSD(ctx context.Context, clusterKey string, sinceSec int64, environment string) (float64, error) {
	return st.allocatedUSD(ctx, clusterKey, sinceSec, environment, true)
}

func (st *store) allocatedUSD(ctx context.Context, key string, sinceSec int64, environment string, cluster bool) (float64, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return 0, nil
	}
	column, hold := "story_id", "story"
	if cluster {
		column, hold = "cluster_key", "cluster"
	}
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed || st.db == nil {
		return 0, errors.New("trade store closed")
	}
	var sum float64
	err := st.readerDB().QueryRowContext(ctx, `SELECT `+riskSumSQL+` FROM (
 SELECT notional_usd AS amount FROM story_risk_allocations WHERE `+column+`=?1 AND created_at>=?2 AND environment IN (?3,'')
 UNION ALL SELECT amount FROM trade_reservations WHERE `+hold+`=?1 AND kind IN ('plan','prediction','amend') AND (`+reservationEnvironmentSQL+`) IN (?3,'','-testnet'))`, key, sinceSec, environment).Scan(&sum)
	return sum, err
}

const addAllocationSQL = `
INSERT INTO story_risk_allocations
	(id, story_id, cluster_key, task_id, plan_id, venue, symbol, side, notional_usd, created_at,environment)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`

func (st *store) listStoryAllocations(ctx context.Context, storyID, clusterKey string, sinceSec int64, limit int) ([]StoryRiskAllocation, error) {
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed || st.db == nil {
		return nil, errors.New("trade store closed")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	where := []string{"created_at >= ?"}
	args := []any{sinceSec}
	if sid := strings.TrimSpace(storyID); sid != "" {
		where = append(where, "story_id = ?")
		args = append(args, sid)
	}
	if ck := strings.TrimSpace(clusterKey); ck != "" {
		where = append(where, "cluster_key = ?")
		args = append(args, ck)
	}
	args = append(args, limit)
	rows, err := st.readerDB().QueryContext(ctx, `
SELECT id, story_id, cluster_key, task_id, plan_id, venue, symbol, side, notional_usd, created_at,environment
FROM story_risk_allocations
WHERE `+strings.Join(where, " AND ")+`
ORDER BY created_at DESC
LIMIT ?
`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]StoryRiskAllocation, 0, 16)
	for rows.Next() {
		var a StoryRiskAllocation
		if err := rows.Scan(&a.ID, &a.StoryID, &a.ClusterKey, &a.TaskID, &a.PlanID, &a.Venue, &a.Symbol, &a.Side, &a.NotionalUSD, &a.CreatedAt, &a.Environment); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// checkStoryRiskLocked enforces MaxNotionalPerStoryUSD & MaxCorrelatedClusterExposureUSD atomically
// under s.opMu. Reduce-only defensive risk actions ALWAYS bypass both caps.
func (s *Service) checkStoryRiskLocked(ctx context.Context, pol RiskPolicy, environment, storyID, clusterKey string, reduceOnly bool, notional float64) error {
	if reduceOnly || notional <= 0 {
		return nil
	}
	sid := strings.TrimSpace(storyID)
	ck := strings.TrimSpace(clusterKey)
	if sid == "" && ck == "" {
		return nil
	}
	sinceSec := s.now().UTC().Unix() - storyRiskWindowSec
	if sid != "" && pol.MaxNotionalPerStoryUSD > 0 {
		used, err := s.store.storyAllocatedUSD(ctx, sid, sinceSec, environment)
		if err != nil {
			return err
		}
		if exceedsRiskUSD(pol.MaxNotionalPerStoryUSD, used, notional) {
			return fmt.Errorf("%w: story %s notional $%.2f + $%.2f exceeds cap $%.2f",
				ErrStoryRiskRejected, sid, used, notional, pol.MaxNotionalPerStoryUSD)
		}
	}
	if ck != "" && pol.MaxCorrelatedClusterExposureUSD > 0 {
		used, err := s.store.clusterAllocatedUSD(ctx, ck, sinceSec, environment)
		if err != nil {
			return err
		}
		if exceedsRiskUSD(pol.MaxCorrelatedClusterExposureUSD, used, notional) {
			return fmt.Errorf("%w: cluster %s exposure $%.2f + $%.2f exceeds cap $%.2f",
				ErrStoryRiskRejected, ck, used, notional, pol.MaxCorrelatedClusterExposureUSD)
		}
	}
	return nil
}

// ListStoryAllocations returns recent per-story / correlated-cluster notional allocations.
func (s *Service) ListStoryAllocations(ctx context.Context, storyID, clusterKey string, limit int) ([]StoryRiskAllocation, error) {
	sinceSec := s.now().UTC().Unix() - storyRiskWindowSec
	return s.store.listStoryAllocations(ctx, storyID, clusterKey, sinceSec, limit)
}

// CheckStoryExposure applies the same rolling risk window to prediction orders.
// It is a read check, not a reservation or a second allocation writer.
func (s *Service) CheckStoryExposure(ctx context.Context, storyID, clusterKey string, notional float64, network string, paper bool) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	policy, err := s.store.getPolicy(ctx)
	if err != nil {
		return err
	}
	return s.checkStoryRiskLocked(ctx, policy, riskEnvironment("polymarket", network, paper), storyID, clusterKey, false, notional)
}
