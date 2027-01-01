package predictions

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type settlementReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// A release marker is not a receipt. Check prior releases in the same
// snapshot as a new reservation, without rewriting historical evidence.
func checkReleased(ctx context.Context, db settlementReader, signer, funder, wallet string) error {
	if wallet == "" || signer == "" {
		return errHoldReview
	}
	// A fill alone carries no maker. If the hold is gone we cannot safely
	// assign its inventory to any wallet, even by replaying the same ID.
	var missing bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM polygon_fills f LEFT JOIN polygon_holds h ON h.id=f.id WHERE h.id IS NULL
 UNION ALL
 SELECT 1 FROM polymarket_orders o LEFT JOIN polygon_holds h ON h.id=o.id
 WHERE h.id IS NULL AND o.execution_mode='live'
 AND coalesce(lower(trim(json_extract(o.payload_json,'$.network'))),'') NOT IN ('amoy','testnet')
 AND (o.status IN ('dispatch_pending','submitted_live','cancel_pending','filled_live','partially_filled_cancelled','cancelled')
 OR coalesce(json_extract(o.payload_json,'$.venueOrderId'),'')<>'')
 AND (json_extract(o.payload_json,'$.walletId')=? OR lower(json_extract(o.payload_json,'$.signerAddress'))=lower(?)
 OR coalesce(json_extract(o.payload_json,'$.walletId'),'')='')
 )`, wallet, signer).Scan(&missing)
	if err != nil || missing {
		return errHoldReview
	}
	return checkSettlementRows(ctx, db, signer, funder, wallet)
}

// Journal reads by maker address only. Reservation checks additionally
// require the selected signer and wallet to own every relevant receipt.
func checkSettlementRows(ctx context.Context, db settlementReader, signer, funder, wallet string) error {
	// Count distinct order identities, not the two matching fields of one
	// receipt. Only an explicit other chain excludes a competing projection.
	rows, err := db.QueryContext(ctx, `WITH live AS (
 SELECT id,payload_json FROM polymarket_orders WHERE execution_mode='live'
 AND coalesce(lower(trim(json_extract(payload_json,'$.network'))),'') NOT IN ('amoy','testnet')
 ), hashes AS (
 SELECT id,lower(trim(json_extract(payload_json,'$.orderHash'))) AS hash FROM live
 UNION SELECT id,lower(trim(json_extract(payload_json,'$.venueOrderId'))) FROM live
 ), identities AS (SELECT hash,count(*) AS n FROM hashes GROUP BY hash)
 SELECT h.id,h.maker,h.asset,h.amount,h.exchange,h.first_block,h.settled,o.payload_json,o.status,
 o.market_id,o.story_id,o.task_id,o.created_at,i.n,
 coalesce(sum(f.shares),0),coalesce(sum(f.cash),0),coalesce(sum(f.fee),0),
 count(*) FILTER (WHERE f.id IS NOT NULL AND (f.idx<0 OR f.shares<=0 OR f.cash<=0 OR f.cash>f.shares
 OR f.fee<0 OR f.fee>f.cash OR length(f.tx)<>66 OR substr(f.tx,1,2)<>'0x'
 OR substr(f.tx,3) GLOB '*[^0-9a-fA-F]*' OR substr(f.tx,3)=printf('%064d',0)))
 FROM polygon_holds h LEFT JOIN polymarket_orders o ON o.id=h.id AND o.execution_mode='live'
 LEFT JOIN identities i ON i.hash='0x'||substr(h.id,6)
 LEFT JOIN polygon_fills f ON f.id=h.id
 WHERE h.settled<>0 AND (h.maker=? OR (?<>'' AND (h.maker=? OR json_extract(o.payload_json,'$.walletId')=?)))
 GROUP BY h.id`, funder, wallet, signer, wallet)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, owner, asset, exchange, raw, status, market, story, task string
		var amount, first, settled, created, identities, shares, cash, fee, bad int64
		if err = rows.Scan(&id, &owner, &asset, &amount, &exchange, &first, &settled, &raw, &status, &market, &story, &task, &created, &identities, &shares, &cash, &fee, &bad); err != nil {
			return errHoldReview
		}
		var r OrderRecord
		if settled != 1 || identities != 1 || bad != 0 || first <= 0 || !validHoldExchange(exchange) ||
			json.Unmarshal([]byte(raw), &r) != nil || r.ID != id || r.Status != status || r.MarketID != market || r.StoryID != story || r.TaskID != task || r.CreatedAt != created ||
			!strings.EqualFold(r.OrderHash, r.VenueOrderID) || r.SignerAddress == "" ||
			(wallet != "" && (r.WalletID != wallet || !strings.EqualFold(r.SignerAddress, signer))) ||
			(!strings.EqualFold(owner, signer) && !strings.EqualFold(owner, funder)) {
			return errHoldReview
		}
		a, n, e := heldTerms(r)
		matched, ok := MatchedMicros(r.MatchedShares)
		if e != nil || a != asset || n != amount || !ok || matched != shares || !terminalMatch(status, matched, micros(r.Shares)) ||
			r.FeeUSD != float64(fee)/1e6 || (shares > 0 && r.FillPrice != float64(cash)/float64(shares)) ||
			(shares == 0 && r.FillPrice != 0) || (r.Side == "buy" && cash+fee > amount) {
			return errHoldReview
		}
	}
	return rows.Err()
}

func validHoldExchange(exchange string) bool {
	return strings.EqualFold(exchange, MainnetCTFExchange) || strings.EqualFold(exchange, MainnetNegRiskCTFExchange) || strings.EqualFold(exchange, venuecrypto.PositionExchange)
}
