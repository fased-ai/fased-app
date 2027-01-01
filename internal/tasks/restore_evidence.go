package tasks

import (
	"context"
	"database/sql"
	"strings"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

// CheckRestoreEvidence checks the destination (main) against the attached
// candidate (restored). The caller owns the read snapshot and replacement fence.
// A snapshot is not proof of settlement, even if its total spend is higher.
func CheckRestoreEvidence(ctx context.Context, conn *sql.Conn) error {
	catalog, err := sqliteutil.RestoreColumns(ctx, conn, "main", "tasks")
	if err != nil {
		return err
	}
	var staged map[string]bool
	if len(catalog) > 0 {
		staged, err = sqliteutil.RestoreColumns(ctx, conn, "restored", "tasks")
		if err != nil {
			return err
		}
	}
	// A retained receipt or per-task replay veto needs one unambiguous
	// owner. Source-wide bindings and shared reservations have no parent.
	owner := "1"
	if len(catalog) > 0 {
		owner = "0"
		if staged["id"] {
			owner = `(SELECT COUNT(*)=1 AND MIN(typeof(t.id)='text' AND t.id=m.task_id COLLATE BINARY)
 FROM restored.tasks t WHERE t.id=m.task_id)
 AND m.task_id NOT IN (SELECT CAST(id AS TEXT) FROM restored.tasks WHERE typeof(id) NOT IN ('text','null'))`
		}
	}
	// Source claims can outlive their run history. Even an otherwise empty
	// destination may have already consumed an event or research allowance.
	claims, err := sqliteutil.RestoreColumns(ctx, conn, "main", "task_signal_dedupe")
	if err != nil {
		return err
	}
	candidate, err := sqliteutil.RestoreColumns(ctx, conn, "restored", "task_signal_dedupe")
	if err != nil {
		return err
	}
	// The exact row comparison protects existing bindings. Preserve their
	// absence and cardinality too, even when only a trigger log survives.
	bindingCount := func(node string) string {
		if len(candidate) == 0 {
			return "1"
		}
		match := " WHERE b.task_id='' AND b.bar_time=0 AND b.node_id=" + node + ")"
		original := "0"
		if len(claims) > 0 {
			original = "(SELECT count(*) FROM main.task_signal_dedupe b" + match
		}
		return "(SELECT count(*) FROM restored.task_signal_dedupe b" + match + "=" + original
	}
	// Keep both forms used by admitRun: per-task observation claims and
	// the shared @observation veto written when subscriber lookup fails.
	replay := sqliteutil.RestoreRule{Table: "task_signal_dedupe", Keys: "task_id node_id bar_time signal_kind",
		Where: `m.node_id GLOB '@source:webhook:*' OR m.node_id GLOB '@source:trade.fill:*'
 OR m.node_id GLOB '@source:dag:*' OR m.node_id GLOB '@source:schedule:*'
 OR m.node_id GLOB '@source:market:*' OR m.node_id GLOB '@source:intel:*'
 OR m.node_id GLOB '@source:watch:*' OR m.task_id='@observation'
 OR (m.task_id='@research' AND m.node_id='daily')`}
	// SQLite allows a BLOB alongside the same byte sequence in a TEXT
	// primary key. Keep the indexed exact match, then exclude aliases.
	// The uncorrelated set contains only differently typed staged keys.
	// A tuple NOT IN used as a value scans the set again on every miss
	// to resolve NULLs. CASE lets SQLite branch on the indexed hit alone.
	// Staged keys below exclude NULL, and the exact join requires a match.
	replay.Require = `CASE WHEN (m.task_id,m.node_id,m.bar_time,m.signal_kind) IN (
 SELECT CAST(task_id AS TEXT),CAST(node_id AS TEXT),CAST(bar_time AS TEXT),CAST(signal_kind AS TEXT)
 FROM restored.task_signal_dedupe
 WHERE task_id IS NOT NULL AND node_id IS NOT NULL AND bar_time IS NOT NULL AND signal_kind IS NOT NULL
 AND (typeof(task_id)<>'text' OR typeof(node_id)<>'text' OR typeof(bar_time)<>'integer' OR typeof(signal_kind)<>'text'))
 THEN 0 ELSE 1 END
 AND (m.task_id='@observation' OR (m.task_id='@research' AND m.node_id='daily')
 OR (m.task_id='' AND m.node_id GLOB '@source:webhook:*' AND m.bar_time=0) OR ` + owner + `)`
	replay.Require += " AND CASE WHEN m.node_id GLOB '@source:webhook:*' THEN " + bindingCount("m.node_id") + " ELSE 1 END"
	if err := replay.Check(ctx, conn, claims); err != nil {
		return err
	}

	// A retained trigger log can be the last evidence that a webhook ran.
	// Allow normal log pruning when the primary claim above survives.
	logs, err := sqliteutil.RestoreColumns(ctx, conn, "main", "task_logs")
	if err != nil {
		return err
	}
	if logs["meta_json"] && logs["stage"] && logs["seq"] {
		const source = `CASE WHEN json_valid(m.meta_json) THEN json_extract(m.meta_json,'$.source') END`
		where := `m.stage='trigger' AND m.seq=0 AND ` + source + ` GLOB 'webhook:tradingview:*'`
		if len(claims) > 0 {
			where += ` AND NOT EXISTS (SELECT 1 FROM main.task_signal_dedupe c
 WHERE c.task_id=m.task_id AND c.node_id='@source:'||` + source + ` AND c.signal_kind='event')`
		}
		fallback := sqliteutil.RestoreRule{Table: "task_logs", Keys: "id", Where: where, Require: "(" + owner + ") AND " + bindingCount("'@source:'||"+source)}
		if err := fallback.Check(ctx, conn, logs); err != nil {
			return err
		}
	}

	// A completed free run may have no retained receipt. The counter is
	// still the authority for one-shot and count-limited tasks. Compare only
	// identity and the consumed allowance, not mutable deployment settings.
	if catalog["run_count"] {
		limited := "1"
		if catalog["schedule_kind"] && catalog["constraints_json"] {
			const hasLimit = `m.schedule_kind='once' OR EXISTS(
 SELECT 1 FROM json_each(m.constraints_json) WHERE key='maxRuns' COLLATE NOCASE AND value>0)`
			limited = hasLimit
			// A backup can reintroduce an older limit after the task became
			// uncapped. That policy consumes the same lifetime run count.
			if staged["schedule_kind"] && staged["constraints_json"] {
				limited += " OR EXISTS(SELECT 1 FROM restored.tasks t WHERE t.id=m.id AND (" +
					strings.ReplaceAll(hasLimit, "m.", "t.") + "))"
			}
		}
		if catalog["goal_domain"] {
			limited = "m.goal_domain<>'mining' AND (" + limited + ")"
		}
		allowance := sqliteutil.RestoreRule{Table: "tasks", Keys: "id",
			Where: "(typeof(m.run_count)<>'integer' OR m.run_count<>0) AND (" + limited + ")",
			Require: `typeof(m.run_count)='integer' AND m.run_count>0
 AND typeof(r.run_count)='integer' AND r.run_count>=m.run_count`}
		if err := allowance.Check(ctx, conn, map[string]bool{"id": true}); err != nil {
			return err
		}
	}

	current, err := sqliteutil.RestoreColumns(ctx, conn, "main", "task_runs")
	if err != nil || len(current) == 0 {
		return err
	}

	// Legacy histories can predate individual columns. Never require a staged
	// table until the destination has a receipt that must survive replacement.
	var predicates []string
	for _, col := range []string{"cost_microusd", "pnl_microusd"} {
		if current[col] {
			predicates = append(predicates, "typeof(m."+col+")<>'integer' OR m."+col+"<>0")
		}
	}
	// A neutral close also consumes its leg ID and cannot be replayed as a loss.
	// A completed webhook receipt can be the last veto after claim and log loss.
	if current["trigger_source"] {
		predicates = append(predicates, "m.trigger_source IN ('pnl_settlement','event:webhook.tradingview','webhook:tradingview')")
	}
	if current["status"] {
		predicates = append(predicates, "m.status IN ('running','uncertain','pending_approval','pending','admitted','dispatching')")
	}
	if current["action_taken"] {
		predicates = append(predicates, "m.action_taken IN ('run_admitted','fill_admitted','schedule_admitted','paper_admitted','paper_routing')")
	}
	if len(predicates) == 0 {
		return nil
	}
	rule := sqliteutil.RestoreRule{Table: "task_runs", Keys: "id", Where: strings.Join(predicates, " OR "),
		Require: "typeof(m.id)='text' AND trim(m.id)<>'' AND typeof(m.task_id)='text' AND trim(m.task_id)<>''"}
	rule.Require += ` AND m.id NOT IN (SELECT CAST(id AS TEXT) FROM restored.task_runs WHERE typeof(id) NOT IN ('text','null'))
 AND ` + owner

	// The replay check already preserves each original claim exactly.
	// Additional claims at the same admission can create a missing pair
	// or make a unique pair ambiguous. Do not change retry eligibility.
	if current["status"] && current["action_taken"] && current["started_at"] && current["deployment_policy"] {
		if candidate["claimed_at"] {
			const matching = ` WHERE d.claimed_at=m.started_at AND (
 (d.task_id=m.task_id AND d.node_id='@source:schedule:'||m.deployment_policy AND d.signal_kind='event')
 OR (d.task_id='@research' AND d.node_id='daily' AND d.bar_time=m.started_at-m.started_at%86400
 AND instr(d.signal_kind,'schedule:'||m.deployment_policy||':')=1))`
			original := "0"
			if claims["claimed_at"] {
				original = "(SELECT count(*) FROM main.task_signal_dedupe d" + matching + ")"
			}
			rule.Require += ` AND CASE WHEN m.status='uncertain' AND m.action_taken='schedule_admitted'
 THEN (SELECT count(*) FROM restored.task_signal_dedupe d` + matching + ")=" + original + " ELSE 1 END"
		}
	}
	return rule.Check(ctx, conn, current)
}
