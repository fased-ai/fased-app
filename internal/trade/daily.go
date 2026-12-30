package trade

import (
	"context"
	"database/sql"
	"fmt"
)

// The source rows are authoritative. A projection is rebuilt transactionally on
// migration or missing schema. Readers never observe a half-rebuilt day.
// Keep floor, receipt and submission on distinct UTC days, even on amendment.
const dailySchema = `
CREATE TABLE trade_daily(
 source TEXT,account TEXT COLLATE NOCASE,network TEXT,day INTEGER,venue TEXT,
 volume_e8 INTEGER NOT NULL CHECK(typeof(volume_e8)='integer'),
 loss_e8 INTEGER NOT NULL CHECK(typeof(loss_e8)='integer'),pending INTEGER NOT NULL,
 PRIMARY KEY(source,account,network,day,venue)
) WITHOUT ROWID;
CREATE VIEW trade_day_plans AS
WITH terms AS (
 SELECT id,venue,status,json_extract(payload_json,'$.accountId') account,
 coalesce(json_extract(payload_json,'$.executionNetwork'),'') network,
 coalesce(nullif(json_extract(payload_json,'$.submittedAt'),0),created_at)/86400*86400 submitted,
 coalesce(json_extract(payload_json,'$.amendmentDay'),0) amended,
 coalesce(json_extract(payload_json,'$.amendmentVolume'),0) floor_usd,
 coalesce(json_extract(payload_json,'$.receiptDay'),0) received,
 coalesce(json_extract(payload_json,'$.receiptVolume'),0) receipt,
 coalesce(nullif(json_extract(payload_json,'$.avgFillPrice'),0),json_extract(payload_json,'$.entryPrice'),0) price,
 coalesce(json_extract(payload_json,'$.reservedPrice'),0) reserved,
 coalesce(json_extract(payload_json,'$.filledQty'),0) filled,
 coalesce(json_extract(payload_json,'$.quantity'),0) qty,
 min(coalesce(json_extract(payload_json,'$.realizedPnlUsd'),0),0) pnl
 FROM trade_plans WHERE coalesce(json_extract(payload_json,'$.simulated'),0)=0
), days AS (
 SELECT terms.*,d.value day FROM terms JOIN json_each(json_array(submitted,
 CASE WHEN received>submitted THEN received END,
 CASE WHEN amended>submitted AND amended<>received THEN amended END)) d
 WHERE d.value IS NOT NULL AND account IS NOT NULL
)
SELECT id,account,network,day,venue,
 CAST(round(1e8*max(CASE WHEN day=amended THEN floor_usd ELSE 0 END,
 CASE WHEN day<>submitted THEN receipt*(day=received)
 WHEN status='active' AND qty>filled THEN qty*max(price,reserved) ELSE filled*price END)) AS INTEGER) volume,
 CAST(round(-1e8*pnl*(day=submitted)) AS INTEGER) loss,0 pending FROM days;
CREATE VIEW trade_day_loss_receipts AS SELECT venue,account,network,market,fill_id,
 occurred_ms/86400000*86400 day,0 volume,loss_e8*(1-cleared) loss,pending_entry pending FROM trade_loss_receipts;
CREATE VIEW trade_day_reservations AS SELECT id,account,network,0 day,'' venue,
 CAST(round(amount*1e8) AS INTEGER) volume,0 loss,0 pending FROM trade_reservations WHERE kind IN ('plan','reduce','amend');
CREATE INDEX IF NOT EXISTS idx_trade_loss_binding ON trade_loss_accounts(local_account,network,venue,account);
`

func initDaily(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE name='trade_daily' OR name GLOB 'trade_day_*'").Scan(&count); err != nil {
		return err
	}
	if count == 16 {
		return nil
	}
	var setup, reset string
	for _, src := range []string{"plans", "loss_receipts", "reservations"} {
		view := "trade_day_" + src
		reset += "DROP VIEW IF EXISTS " + view + ";"
		for i, when := range []string{"AFTER INSERT", "BEFORE UPDATE", "AFTER UPDATE", "BEFORE DELETE", ""} {
			name := fmt.Sprintf("%s_%d", view, i)
			row, sign := "NEW", ""
			if i == 1 || i == 3 {
				row, sign = "OLD", "-"
			}
			filter := "id=" + row + ".id"
			if src == "loss_receipts" {
				filter = fmt.Sprintf("(venue,network,account,market,fill_id)=(%[1]s.venue,%[1]s.network,%[1]s.account,%[1]s.market,%[1]s.fill_id)", row)
			}
			if when == "" {
				filter = "1"
			} else {
				reset += "DROP TRIGGER IF EXISTS " + name + ";"
				setup += "CREATE TRIGGER " + name + " " + when + " ON trade_" + src + " BEGIN "
			}
			setup += fmt.Sprintf(`INSERT INTO trade_daily SELECT '%s',account,network,day,venue,%svolume,%sloss,%spending FROM %s WHERE %s
 ON CONFLICT DO UPDATE SET volume_e8=volume_e8+excluded.volume_e8,loss_e8=loss_e8+excluded.loss_e8,pending=pending+excluded.pending;`, src, sign, sign, sign, view, filter)
			if when != "" {
				setup += "END;"
			}
		}
	}
	if _, err = tx.ExecContext(ctx, reset+"DROP TABLE IF EXISTS trade_daily;"+dailySchema+setup); err != nil {
		return fmt.Errorf("build daily risk totals: %w", err)
	}
	return tx.Commit()
}

// Live holds survive midnight. Exclude only the current dispatch. The legacy
// loss floor may overlap the same authenticated fills and must not be added.
const venueUsageSQL = `SELECT
 (SELECT coalesce(sum(volume_e8),0) FROM trade_daily WHERE source='plans' AND account=?1 AND network IN (?2,'') AND day=?3)
 +(SELECT coalesce(sum(volume_e8),0) FROM trade_daily WHERE source='reservations' AND account=?1 AND network=?2 AND day=0)
 -coalesce((SELECT round(amount*1e8) FROM trade_reservations WHERE id=?4 AND account=?1 COLLATE NOCASE AND network=?2 AND kind IN ('plan','reduce','amend')),0),
 max((SELECT coalesce(sum(loss_e8),0) FROM trade_daily WHERE source='plans' AND account=?1 AND network IN (?2,'') AND day=?3),
 (SELECT coalesce(sum(d.loss_e8),0) FROM trade_loss_accounts a JOIN trade_daily d USING(venue,network,account)
 WHERE d.source='loss_receipts' AND a.local_account=?1 AND a.network=?2 AND d.day=?3))`
