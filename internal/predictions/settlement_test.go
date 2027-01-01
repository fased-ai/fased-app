package predictions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const testMaker = "0x1111111111111111111111111111111111111111"

func testOrder(n int, side string) OrderRecord {
	return OrderRecord{ID: fmt.Sprintf("poly_%064x", n), OrderHash: fmt.Sprintf("0x%064x", n), WalletID: "w", SignerAddress: testMaker, ExecutionMode: "live", Network: "polygon", MarketID: "market", ConditionID: "cond", TokenID: "42", Side: side, Shares: 2, NotionalUSD: 1, LimitPrice: .5, FeeEstimateUSD: .01, Status: "submitted_live", VenueOrderID: fmt.Sprintf("0x%064x", n)}
}
func testHold(r OrderRecord) venueHold {
	return venueHold{r: r, maker: testMaker, exchange: venuecrypto.CTFExchange, first: 10}
}

func funds(limit int64) func(context.Context) (int64, uint64, error) {
	return func(context.Context) (int64, uint64, error) { return limit, 10, nil }
}
func TestA5CompetingHolds(t *testing.T) {
	for _, side := range []string{"buy", "sell"} {
		dir := t.TempDir()
		s, e := OpenStore(dir)
		if e != nil {
			t.Fatal(e)
		}
		ch := make(chan error, 2)
		for i := 1; i <= 2; i++ {
			go func(n int) {
				ch <- s.ReserveVenue(t.Context(), testOrder(n, side), testMaker, venuecrypto.CTFExchange, funds(2000000))
			}(i)
		}
		a, b := <-ch, <-ch
		if (a == nil) == (b == nil) {
			t.Fatal(side, a, b)
		}
		s.Close()
		s, e = OpenStore(dir)
		if e != nil {
			t.Fatal(e)
		}
		if s.ReserveVenue(t.Context(), testOrder(3, side), testMaker, venuecrypto.CTFExchange, funds(2000000)) == nil {
			t.Fatal("lost unknown dispatch")
		}
		s.Close()
	}
}
func TestA5CancelRestartFees(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	s, e := OpenStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	r := testOrder(1, "sell")
	reserve := func(n int) error {
		return s.ReserveVenue(ctx, testOrder(n, "sell"), testMaker, venuecrypto.CTFExchange, funds(2000000))
	}
	if e = reserve(1); e != nil {
		t.Fatal(e)
	}
	r, e = s.SaveOrder(ctx, r)
	if e != nil {
		t.Fatal(e)
	}
	r, e = s.TransitionOrder(ctx, r, "cancel_pending", "1")
	if e != nil {
		t.Fatal(e)
	}
	s.Close()
	s, e = OpenStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if reserve(2) == nil {
		t.Fatal("pending cancel released shares")
	}
	r, e = s.TransitionOrder(ctx, r, "partially_filled_cancelled", "1")
	if e != nil {
		t.Fatal(e)
	}
	if reserve(2) == nil {
		t.Fatal("unsettled trade released")
	}
	tx := "0x" + strings.Repeat("a", 64)
	fill := venueFill{Tx: tx, Index: 1, Shares: 1000000, Cash: 500000, Fee: 4321}
	if e = s.settle(ctx, testHold(r), []venueFill{fill, fill}); e == nil {
		t.Fatal("duplicate")
	}
	// An ignored second log must roll back the first log and retain the hold.
	if _, e = s.db.Exec("CREATE TRIGGER skip_log BEFORE INSERT ON polygon_fills WHEN NEW.idx=2 BEGIN SELECT RAISE(IGNORE); END"); e != nil {
		t.Fatal(e)
	}
	part := venueFill{Tx: tx, Index: 1, Shares: 500000, Cash: 250000, Fee: 2000}
	last := part
	last.Index, last.Fee = 2, 2321
	err := s.settle(ctx, testHold(r), []venueFill{part, last})
	var logs, settled int
	if e = s.db.QueryRow("SELECT (SELECT count(*) FROM polygon_fills WHERE id=h.id), settled FROM polygon_holds h WHERE id=?", r.ID).Scan(&logs, &settled); e != nil {
		t.Fatal(e)
	}
	if err == nil || logs != 0 || settled != 0 || reserve(2) == nil {
		t.Fatalf("skipped log: err=%v logs=%d settled=%d", err, logs, settled)
	}
	if _, e = s.db.Exec("DROP TRIGGER skip_log"); e != nil {
		t.Fatal(e)
	}
	if e = s.settle(ctx, testHold(r), []venueFill{fill}); e != nil {
		t.Fatal(e)
	}
	if e = reserve(2); e != nil {
		t.Fatal(e)
	}
	h := []PolymarketTradeFill{{TransactionHash: tx, ProxyWallet: testMaker, Side: "SELL", Size: 1, Price: .5, TokenID: "42", ConditionID: "cond"}}
	if e = s.AttachFees(ctx, testMaker, h); e != nil || h[0].FeeMicros == nil || *h[0].FeeMicros != 4321 {
		t.Fatal(e, h)
	}
	h[0].Price = .51
	if e = s.AttachFees(ctx, testMaker, h); e != nil || h[0].FeeMicros != nil {
		t.Fatal("changed terms", e)
	}
}

type settlementHTTP func(*http.Request) (*http.Response, error)

func (f settlementHTTP) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestA5FinalizedExchange(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	s, e := OpenStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { s.Close() }()
	reopen := func() {
		t.Helper()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		nextStore, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		s = nextStore
	}
	r := testOrder(9, "buy")
	r.SignatureHex, r.CreatedAt = "fixture-signature", 1700000000
	mode := "foreign"
	txNumber, reads := 22, 0
	c := &PolymarketClient{httpClient: &http.Client{Transport: settlementHTTP(func(req *http.Request) (*http.Response, error) {
		var request []struct {
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		var result any
		switch request[1].Method {
		case "eth_blockNumber":
			result = "0xa"
		case "eth_getLogs":
			reads++
			if !bytes.Contains(request[1].Params[0], []byte(`"toBlock":"finalized"`)) {
				t.Fatal("unfinalized query")
			}
			hash := r.OrderHash
			if mode == "foreign" {
				hash = testOrder(2, "buy").OrderHash
			}
			data := fmt.Sprintf("0x%064x%064x%064x%064x%064x%0128x", 0, 42, 1000000, 2000000, 7654, 0)
			result = []any{map[string]any{"address": venuecrypto.CTFExchange, "topics": []string{orderFilledTopic, hash, "0x" + padAddress32Hex(testMaker), "0x" + padAddress32Hex(testMaker)}, "data": data, "transactionHash": fmt.Sprintf("0x%064x", txNumber), "logIndex": "0x1", "blockNumber": "0xb", "removed": mode == "removed"}}
		default:
			t.Fatal(request)
		}
		out := []any{map[string]any{"id": 1, "result": "0x89"}, map[string]any{"id": 2, "result": result}}
		if mode == "chain" {
			out[0] = map[string]any{"id": 1, "result": "0x1"}
		}
		if len(request) == 4 {
			out = append(out, map[string]any{"id": 3, "result": fmt.Sprintf("0x%064x", 15000000)}, map[string]any{"id": 4, "result": fmt.Sprintf("0x%064x", 1000023)})
		}
		if len(request) == 3 {
			out = append(out, map[string]any{"id": 3, "result": fmt.Sprintf("0x%064x", 12340000)})
		}
		raw, _ := json.Marshal(out)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(raw))}, nil
	})}}
	if n, _, e := c.VenueBalance(ctx, testMaker, venuecrypto.CTFExchange, "42", "buy"); e != nil || n != 1000023 {
		t.Fatal(n, e)
	}
	n, b, e := c.VenueBalance(ctx, testMaker, venuecrypto.CTFExchange, "42", "sell")
	if e != nil || n != 12340000 || b != 10 {
		t.Fatal(n, b, e)
	}
	if e = s.ReserveVenue(ctx, r, testMaker, venuecrypto.CTFExchange, funds(2000000)); e != nil {
		t.Fatal(e)
	}
	// The venue acknowledgement survived outside the failed local projection.
	// No new dispatch is needed or permitted to restore it.
	if _, e = s.db.Exec("CREATE TEMP TRIGGER lose_projection BEFORE INSERT ON polymarket_orders BEGIN SELECT RAISE(IGNORE); END"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.SaveOrder(ctx, r); e == nil {
		t.Fatal("ignored projection reported success")
	}
	next := testOrder(10, "buy")
	held := func(candidate OrderRecord) {
		t.Helper()
		if err := s.ReserveVenue(ctx, candidate, testMaker, venuecrypto.CTFExchange, funds(2000000)); err != errFunds {
			t.Fatal("expected insufficient unreserved funds", err)
		}
	}
	reopen()
	if s.CheckVenueHolds(ctx, "w", testMaker, "") == nil {
		t.Fatal("orphan not flagged")
	}
	held(next)
	r, e = s.SaveOrder(ctx, r)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.TransitionOrder(ctx, r, "filled_live", "2"); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{"foreign", "removed", "chain"} {
		mode = bad
		if s.ReconcileVenue(ctx, c, "w", testMaker) == nil {
			t.Fatal(mode)
		}
	}
	reopen()
	held(next)
	mode = "valid"
	if _, e = s.db.Exec("CREATE TRIGGER fail_order BEFORE UPDATE ON polymarket_orders BEGIN SELECT RAISE(ABORT,'failed order update'); END"); e != nil {
		t.Fatal(e)
	}
	if s.ReconcileVenue(ctx, c, "w", testMaker) == nil {
		t.Fatal("failed update released funds")
	}
	if _, e = s.db.Exec("DROP TRIGGER fail_order"); e != nil {
		t.Fatal(e)
	}
	reopen()
	held(next)
	for range 2 {
		if e = s.ReconcileVenue(ctx, c, "w", testMaker); e != nil {
			t.Fatal(e)
		}
	}
	got, _, e := s.GetOrder(ctx, r.ID)
	if e != nil || got.FeeUSD != .007654 || got.FillPrice != .5 {
		t.Fatal(got, e)
	}

	// An independent order may use the released capacity, but never the
	// same transaction log, even with a matching order topic on a later read.
	first := r
	reopen()
	if e = s.ReserveVenue(ctx, next, testMaker, venuecrypto.CTFExchange, funds(2000000)); e != nil {
		t.Fatal(e)
	}
	r, e = s.SaveOrder(ctx, next)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.TransitionOrder(ctx, r, "filled_live", "2"); e != nil {
		t.Fatal(e)
	}
	if s.ReconcileVenue(ctx, c, "w", testMaker) == nil {
		t.Fatal("reused first fill")
	}
	reopen()
	held(testOrder(11, "buy"))
	txNumber++
	if e = s.ReconcileVenue(ctx, c, "w", testMaker); e != nil {
		t.Fatal(e)
	}
	reopen()
	before := reads
	if e = s.ReconcileVenue(ctx, c, "w", testMaker); e != nil || reads != before {
		t.Fatal("settled orders queried again", e)
	}
	if e = s.CheckVenueHolds(ctx, "w", testMaker, ""); e != nil {
		t.Fatal(e)
	}
	for i, order := range []OrderRecord{first, r} {
		got, ok, err := s.GetOrder(ctx, order.ID)
		if err != nil || !ok || got.SignatureHex != order.SignatureHex || got.FeeUSD != .007654 || got.FillPrice != .5 || got.MatchedShares != "2" {
			t.Fatal("settlement changed on restart", got, err)
		}
		var count int
		if err = s.db.QueryRow("SELECT count(*) FROM polygon_fills WHERE id=? AND tx=? AND idx=1 AND fee=7654", order.ID, fmt.Sprintf("0x%064x", 22+i)).Scan(&count); err != nil || count != 1 {
			t.Fatal("missing original fee receipt", count, err)
		}
	}
}

func TestA5SettlementSnapshotRace(t *testing.T) {
	s, e := OpenStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := t.Context()
	r := testOrder(1, "sell")
	if e = s.ReserveVenue(ctx, r, testMaker, venuecrypto.CTFExchange, funds(2000000)); e != nil {
		t.Fatal(e)
	}
	r, e = s.SaveOrder(ctx, r)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.TransitionOrder(ctx, r, "cancelled", "0"); e != nil {
		t.Fatal(e)
	}
	read := func(ctx context.Context) (int64, uint64, error) {
		return 2000000, 20, s.ReconcileVenue(ctx, nil, "w", testMaker)
	}
	if e = s.ReserveVenue(ctx, testOrder(2, "sell"), testMaker, venuecrypto.CTFExchange, read); e == nil {
		t.Fatal("accepted stale snapshot")
	}
	r = testOrder(3, "sell")
	r.TokenID = "042"
	if e = s.ReserveVenue(ctx, r, testMaker, venuecrypto.CTFExchange, funds(2000000)); e == nil {
		t.Fatal("token alias")
	}
	if e = s.ReserveVenue(ctx, testOrder(4, "sell"), testMaker, venuecrypto.CTFExchange, funds(2000000)); e != nil {
		t.Fatal(e)
	}
}

func TestA5PendingHoldRestart(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	open := func() *Store {
		s, e := OpenStore(dir)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	s := open()
	defer func() { s.Close() }()
	r := testOrder(14, "sell")
	reserve := func(id int) error {
		return s.ReserveVenue(ctx, testOrder(id, "sell"), testMaker, venuecrypto.CTFExchange, funds(2000000))
	}
	if e := reserve(14); e != nil {
		t.Fatal(e)
	}
	r, e := s.SaveOrder(ctx, r)
	if e != nil {
		t.Fatal(e)
	}
	r, e = s.TransitionOrder(ctx, r, "submitted_live", "1")
	if e != nil {
		t.Fatal(e)
	}
	r, e = s.TransitionOrder(ctx, r, "cancel_pending", "1")
	if e != nil {
		t.Fatal(e)
	}
	s.Close()
	s = open()
	for _, bad := range [][2]string{{"cancelled", "0"}, {"partially_filled_cancelled", "1.0000001"}, {"cancelled", ""}, {"submitted_live", "1.5"}} {
		if _, e = s.TransitionOrder(ctx, r, bad[0], bad[1]); e == nil {
			t.Fatalf("accepted %v after durable partial", bad)
		}
	}
	pending, e := s.PendingOrders(ctx, "w")
	if e != nil || len(pending) != 1 || pending[0].MatchedShares != "1" || reserve(15) == nil {
		t.Fatal(pending, e)
	}
	r, e = s.TransitionOrder(ctx, r, "partially_filled_cancelled", "1.5000000")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.db.Exec("CREATE TRIGGER skip_projection BEFORE UPDATE ON polymarket_orders BEGIN SELECT RAISE(IGNORE); END"); e != nil {
		t.Fatal(e)
	}
	fills := []venueFill{{Tx: fmt.Sprintf("0x%064x", 17), Index: 2, Shares: 1500000, Cash: 750000, Fee: 321}}
	if e = s.settle(ctx, testHold(r), fills); e == nil {
		t.Fatal("ignored projection write")
	}
	s.Close()
	s = open()
	var logs int
	if e = s.db.QueryRow("SELECT count(*) FROM polygon_fills").Scan(&logs); e != nil || logs != 0 || reserve(16) == nil {
		t.Fatal(logs, e)
	}
	if _, e = s.db.Exec("DROP TRIGGER skip_projection"); e != nil {
		t.Fatal(e)
	}
	if e = s.settle(ctx, testHold(r), fills); e != nil {
		t.Fatal(e)
	}
	s.Close()
	s = open()
	got, ok, e := s.GetOrder(ctx, r.ID)
	if e != nil || !ok || got.FeeUSD != .000321 || got.FillPrice != .5 || reserve(17) != nil {
		t.Fatal(got, e)
	}
	if _, e = s.TransitionOrder(ctx, got, "cancelled", "0"); e == nil {
		t.Fatal("rewrote settled receipt")
	}
}

func TestA5CancellationHoldIdentity(t *testing.T) {
	for _, kind := range []string{"identity", "amount", "asset", "network"} {
		t.Run(kind, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			s, e := OpenStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			r := testOrder(21, "buy")
			if e = s.ReserveVenue(ctx, r, testMaker, venuecrypto.CTFExchange, funds(2000000)); e != nil {
				t.Fatal(e)
			}
			r.Status, r.MatchedShares = "cancelled", "0"
			switch kind {
			case "identity":
				r.OrderHash = testOrder(22, "buy").OrderHash
				r.VenueOrderID = r.OrderHash
			case "amount":
				r.NotionalUSD = .5
			case "asset":
				r.Side = "sell"
			case "network":
				r.Network = "amoy"
			}
			if _, e = s.SaveOrder(ctx, r); e != nil {
				t.Fatal(e)
			}
			s.Close()
			s, e = OpenStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			defer s.Close()
			if s.ReconcileVenue(ctx, nil, "w", testMaker) == nil || s.ReserveVenue(ctx, testOrder(23, "buy"), testMaker, venuecrypto.CTFExchange, funds(2000000)) == nil {
				t.Fatal("foreign cancellation released local funds")
			}
		})
	}
}

func TestA5DispatchProjectionRestart(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := testOrder(17, "sell")
	r.Status, r.VenueOrderID = "dispatch_pending", ""
	if err = s.ReserveVenue(ctx, r, testMaker, venuecrypto.CTFExchange, funds(2000000)); err != nil {
		t.Fatal(err)
	}
	r, err = s.SaveOrder(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("CREATE TEMP TRIGGER ignore_ack BEFORE UPDATE ON polymarket_orders BEGIN SELECT RAISE(IGNORE); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ConfirmDispatch(ctx, r, r.OrderHash, "submitted_live", "", "signed"); err == nil {
		t.Fatal("ignored write acknowledged")
	}
	s.Close()
	s, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pending, err := s.PendingOrders(ctx, "w")
	if err != nil || len(pending) != 1 || pending[0].Status != "dispatch_pending" {
		t.Fatal("lost pending", err)
	}
	changed := r
	changed.LimitPrice = .6
	if _, err = s.ConfirmDispatch(ctx, changed, r.OrderHash, "filled_live", "2", ""); err == nil {
		t.Fatal("accepted changed review")
	}
	if _, err = s.ConfirmDispatch(ctx, r, testOrder(18, "sell").OrderHash, "filled_live", "2", ""); err == nil {
		t.Fatal("accepted different hash")
	}
	got, err := s.ConfirmDispatch(ctx, pending[0], r.OrderHash, "filled_live", "2", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ConfirmDispatch(ctx, r, r.OrderHash, "submitted_live", "", "signed"); err == nil {
		t.Fatal("stale ack")
	}
	if s.ReserveVenue(ctx, testOrder(18, "sell"), testMaker, venuecrypto.CTFExchange, funds(2000000)) == nil {
		t.Fatal("released without settlement")
	}
	if err = s.settle(ctx, testHold(got), []venueFill{{Tx: "0x" + strings.Repeat("a", 64), Index: 1, Shares: 2000000, Cash: 1000000, Fee: 6000}}); err != nil {
		t.Fatal(err)
	}

	ack := testOrder(18, "sell")
	ack.Status, ack.VenueOrderID = "dispatch_pending", ""
	if err = s.ReserveVenue(ctx, ack, testMaker, venuecrypto.CTFExchange, funds(2000000)); err != nil {
		t.Fatal(err)
	}
	ack, err = s.SaveOrder(ctx, ack)
	if err != nil {
		t.Fatal(err)
	}
	direct, err := s.ConfirmDispatch(ctx, ack, ack.OrderHash, "submitted_live", "", "signed")
	if err != nil || direct.SignatureHex != "signed" || direct.VenueOrderID != ack.OrderHash || direct.Status != "submitted_live" {
		t.Fatal("lost direct acknowledgement", err)
	}
}

func TestA5ConflictingLegacyCancellation(t *testing.T) {
	for _, kind := range []string{"alias", "legacy-network", "testnet", "fill"} {
		t.Run(kind, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			s, err := OpenStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			r := testOrder(91, "sell")
			if err = s.ReserveVenue(ctx, r, testMaker, venuecrypto.CTFExchange, funds(2000000)); err != nil {
				t.Fatal(err)
			}
			r.Status, r.MatchedShares = "cancelled", "0"
			r, err = s.SaveOrder(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			if kind != "fill" {
				alias := r
				if kind == "testnet" {
					alias.Network = "amoy"
				}
				alias.ID = "legacy"
				alias.VenueOrderID = strings.ToUpper(r.OrderHash)
				if _, err = s.SaveOrder(ctx, alias); err != nil {
					t.Fatal(err)
				}
				if kind == "legacy-network" {
					if _, err = s.db.Exec("UPDATE polymarket_orders SET payload_json=json_remove(payload_json,'$.network') WHERE id='legacy'"); err != nil {
						t.Fatal(err)
					}
				}
			} else if _, err = s.db.Exec("INSERT INTO polygon_fills VALUES(?,0,?,1000000,500000,1000)", "0x"+strings.Repeat("a", 64), r.ID); err != nil {
				t.Fatal(err)
			}
			s.Close()
			s, err = OpenStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if kind == "testnet" {
				if err = s.CheckVenueHolds(ctx, "w", testMaker, ""); err != nil {
					t.Fatal(err)
				}
				if err = s.ReconcileVenue(ctx, nil, "w", testMaker); err != nil {
					t.Fatal(err)
				}
				return
			}
			if s.CheckVenueHolds(ctx, "w", testMaker, "") == nil {
				t.Error("conflict invisible before sync")
			}
			if s.ReconcileVenue(ctx, nil, "w", testMaker) == nil {
				t.Fatal("released conflicting cancellation")
			}
			if s.ReserveVenue(ctx, testOrder(92, "sell"), testMaker, venuecrypto.CTFExchange, funds(2000000)) == nil {
				t.Fatal("inventory reused")
			}
		})
	}
}

func TestA5RestartFinalizedIdentity(t *testing.T) {
	for _, kind := range []string{"same-log", "split-transaction", "zero-hash", "changed-start", "valid"} {
		t.Run(kind, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			s, err := OpenStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			r := testOrder(71, "buy")
			r.SignatureHex = "0x" + strings.Repeat("ab", 65)
			r.Status, r.MatchedShares = "filled_live", "2"
			if err = s.ReserveVenue(ctx, r, testMaker, venuecrypto.CTFExchange, funds(2000000)); err != nil {
				t.Fatal(err)
			}
			if _, err = s.SaveOrder(ctx, r); err != nil {
				t.Fatal(err)
			}
			s.Close()
			s, err = OpenStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			reads := 0
			c := &PolymarketClient{httpClient: &http.Client{Transport: settlementHTTP(func(req *http.Request) (*http.Response, error) {
				reads++
				log := func(tx int, block, idx string) map[string]any {
					return map[string]any{"address": venuecrypto.CTFExchange, "topics": []string{orderFilledTopic, r.OrderHash, "0x" + padAddress32Hex(testMaker), "0x" + padAddress32Hex(testMaker)}, "transactionHash": fmt.Sprintf("0x%064x", tx), "blockNumber": block, "logIndex": idx, "removed": false, "data": fmt.Sprintf("0x%064x%064x%064x%064x%064x%0128x", 0, 42, 500000, 1000000, 123, 0)}
				}
				a, b := log(1, "0xb", "0x1"), log(1, "0xb", "0x2")
				switch kind {
				case "same-log":
					b = log(2, "0xb", "0x1")
				case "split-transaction":
					b = log(1, "0xc", "0x2")
				case "zero-hash":
					b = log(0, "0xb", "0x2")
				case "changed-start":
					if _, err := s.db.Exec("UPDATE polygon_holds SET first_block=12 WHERE id=?", r.ID); err != nil {
						t.Fatal(err)
					}
				}
				raw, _ := json.Marshal([]any{map[string]any{"id": 1, "result": "0x89"}, map[string]any{"id": 2, "result": []any{a, b}}})
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(raw))}, nil
			})}}
			err = s.ReconcileVenue(ctx, c, "w", testMaker)
			var count, settled int
			if e := s.db.QueryRow("SELECT settled,(SELECT count(*) FROM polygon_fills WHERE id=h.id) FROM polygon_holds h WHERE id=?", r.ID).Scan(&settled, &count); e != nil {
				t.Fatal(e)
			}
			if kind != "valid" {
				if err == nil || settled != 0 || count != 0 {
					t.Fatalf("inconsistent evidence released: %v settled=%d fills=%d", err, settled, count)
				}
				return
			}
			if err != nil || settled != 1 || count != 2 {
				t.Fatal(err, settled, count)
			}
			s.Close()
			again, e := OpenStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			defer again.Close()
			if e = again.ReconcileVenue(ctx, c, "w", testMaker); e != nil || reads != 1 {
				t.Fatal(e, reads)
			}
			got, ok, e := again.GetOrder(ctx, r.ID)
			if e != nil || !ok || got.SignatureHex != r.SignatureHex || got.FeeUSD != .000246 || got.FillPrice != .5 {
				t.Fatal("receipt mismatch", e)
			}
		})
	}
}

func TestA5SettlementWriteReadback(t *testing.T) {
	for name, fault := range map[string]string{
		"ignored-release": "BEFORE UPDATE ON polygon_holds BEGIN SELECT RAISE(IGNORE); END",
		"undo-release":    "AFTER UPDATE ON polygon_holds BEGIN UPDATE polygon_holds SET settled=0 WHERE id=NEW.id; END",
		"drop-fill":       "AFTER INSERT ON polygon_fills BEGIN DELETE FROM polygon_fills WHERE idx=NEW.idx; END",
		"swap-fees":       "AFTER UPDATE ON polymarket_orders BEGIN UPDATE polygon_fills SET fee=300-fee WHERE id=NEW.id; END",
		"extra-fill":      "AFTER UPDATE ON polymarket_orders BEGIN INSERT INTO polygon_fills SELECT tx,3,id,shares,cash,fee FROM polygon_fills WHERE idx=1; END",
		"terminal-state":  "AFTER UPDATE ON polymarket_orders BEGIN UPDATE polymarket_orders SET status='cancelled' WHERE id=NEW.id; END",
		"fee":             "AFTER UPDATE ON polymarket_orders BEGIN UPDATE polymarket_orders SET payload_json=OLD.payload_json WHERE id=NEW.id; END",
	} {
		t.Run(name, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			open := func() *Store {
				s, e := OpenStore(dir)
				if e != nil {
					t.Fatal(e)
				}
				return s
			}
			s := open()
			defer func() { s.Close() }()
			r := testOrder(75, "sell")
			r.Status, r.MatchedShares = "filled_live", "2"
			if e := s.ReserveVenue(ctx, r, testMaker, venuecrypto.CTFExchange, funds(2000000)); e != nil {
				t.Fatal(e)
			}
			r, err := s.SaveOrder(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.db.Exec("CREATE TRIGGER fault " + fault); err != nil {
				t.Fatal(err)
			}
			tx := "0x" + strings.Repeat("c", 64)
			fills := []venueFill{{Tx: tx, Index: 1, Shares: 1000000, Cash: 500000, Fee: 100}, {Tx: tx, Index: 2, Shares: 1000000, Cash: 500000, Fee: 200}}
			if s.settle(ctx, testHold(r), fills) == nil {
				t.Fatal("accepted faulty finalization")
			}
			s.Close()
			s = open()
			check := func(wantSettled, wantCount int, fee float64) {
				t.Helper()
				var settled, count int
				if e := s.db.QueryRow("SELECT settled,(SELECT count(*) FROM polygon_fills WHERE id=h.id) FROM polygon_holds h WHERE id=?", r.ID).Scan(&settled, &count); e != nil {
					t.Fatal(e)
				}
				got, ok, e := s.GetOrder(ctx, r.ID)
				if e != nil || !ok || got.Status != r.Status || got.FeeUSD != fee || settled != wantSettled || count != wantCount {
					t.Fatalf("restart: %v status=%s fee=%v settled=%d fills=%d", e, got.Status, got.FeeUSD, settled, count)
				}
			}
			check(0, 0, 0)
			if _, err = s.db.Exec("DROP TRIGGER fault"); err != nil {
				t.Fatal(err)
			}
			if s.ReserveVenue(ctx, testOrder(76, "sell"), testMaker, venuecrypto.CTFExchange, funds(2000000)) == nil {
				t.Fatal("reservation lost")
			}
			if err = s.settle(ctx, testHold(r), fills); err != nil {
				t.Fatal(err)
			}
			s.Close()
			s = open()
			if s.settle(ctx, testHold(r), fills) == nil {
				t.Fatal("duplicate finalization")
			}
			check(1, 2, .0003)
		})
	}
}

func TestA5SettledCapacityRestart(t *testing.T) {
	for name, fault := range map[string]string{
		"missing-order":  "DELETE FROM polymarket_orders",
		"wrong-signer":   "UPDATE polymarket_orders SET payload_json=json_set(payload_json,'$.signerAddress','0x2222222222222222222222222222222222222222')",
		"wrong-wallet":   "UPDATE polymarket_orders SET payload_json=json_set(payload_json,'$.walletId','other')",
		"missing-fill":   "DELETE FROM polygon_fills",
		"changed-fee":    "UPDATE polygon_fills SET fee=fee+1",
		"changed-cash":   "UPDATE polygon_fills SET cash=cash-1",
		"wrong-terminal": "UPDATE polymarket_orders SET status='cancelled'",
		"invalid-marker": "UPDATE polygon_holds SET settled=2",
		"extra-fill":     "INSERT INTO polygon_fills SELECT tx,9,id,shares,cash,fee FROM polygon_fills",
		"alias":          "INSERT INTO polymarket_orders SELECT 'legacy',market_id,execution_mode,status,story_id,task_id,payload_json,created_at FROM polymarket_orders",
		"valid":          "",
	} {
		t.Run(name, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			s, err := OpenStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			side := "buy"
			if name == "missing-fill" || name == "changed-fee" || name == "valid" {
				side = "sell"
			}
			r := testOrder(80, side)
			r.Status, r.MatchedShares = "filled_live", "2"
			reserve := func(order OrderRecord) error {
				return s.ReserveVenue(ctx, order, testMaker, venuecrypto.CTFExchange, funds(2000000))
			}
			if err = reserve(r); err != nil {
				t.Fatal(err)
			}
			r, err = s.SaveOrder(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			fill := venueFill{Tx: "0x" + strings.Repeat("b", 64), Index: 1, Shares: 2000000, Cash: 1000000, Fee: 200}
			if err = s.settle(ctx, testHold(r), []venueFill{fill}); err != nil {
				t.Fatal(err)
			}
			if fault != "" {
				if _, err = s.db.Exec(fault); err != nil {
					t.Fatal(err)
				}
			}
			s.Close()
			s, err = OpenStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			syncErr := s.CheckVenueHolds(ctx, "w", testMaker, "")
			reserveErr := reserve(testOrder(81, side))
			if fault == "" {
				if syncErr != nil || reserveErr != nil {
					t.Fatal(syncErr, reserveErr)
				}
				return
			}
			if syncErr == nil || reserveErr == nil {
				t.Fatalf("invalid settlement restored capacity: sync=%v reserve=%v", syncErr, reserveErr)
			}
			var count int
			if err = s.db.QueryRow("SELECT count(*) FROM polygon_holds").Scan(&count); err != nil || count != 1 {
				t.Fatal("unexpected mutation", count, err)
			}
		})
	}
}

func TestA5MissingHoldRestart(t *testing.T) {
	for _, kind := range []string{"fills-only", "receipt-only", "both", "cancelled", "other-wallet", "amoy", "paper", "rejected"} {
		t.Run(kind, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			s, e := OpenStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			r := testOrder(90, "sell")
			r.Status, r.MatchedShares = "filled_live", "2"
			if kind == "cancelled" {
				r.Status, r.MatchedShares = "cancelled", "0"
			}
			if kind == "other-wallet" {
				r.WalletID = "another"
				r.SignerAddress = "0x2222222222222222222222222222222222222222"
			}
			if kind == "amoy" {
				r.Network = "amoy"
			}
			if kind == "paper" {
				r.ExecutionMode, r.Status = "paper", "filled_paper"
			}
			if kind == "rejected" {
				r.Status, r.OrderHash, r.VenueOrderID = "rejected", "", ""
			}
			if kind == "both" || kind == "fills-only" {
				if e = s.ReserveVenue(ctx, r, testMaker, venuecrypto.CTFExchange, funds(4000000)); e != nil {
					t.Fatal(e)
				}
			}
			r, e = s.SaveOrder(ctx, r)
			if e != nil {
				t.Fatal(e)
			}
			if kind == "both" || kind == "fills-only" {
				fill := venueFill{Tx: "0x" + strings.Repeat("b", 64), Index: 1, Shares: 2000000, Cash: 1000000, Fee: 200}
				if e = s.settle(ctx, testHold(r), []venueFill{fill}); e != nil {
					t.Fatal(e)
				}
				// Simulate a damaged snapshot on this disposable connection only.
				conn, err := s.db.Conn(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF; DELETE FROM polygon_holds; PRAGMA foreign_keys=ON"); err != nil {
					t.Fatal(err)
				}
				conn.Close()
				if kind == "fills-only" {
					if _, e = s.db.Exec("DELETE FROM polymarket_orders"); e != nil {
						t.Fatal(e)
					}
				}
			}
			s.Close()
			s, e = OpenStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			defer s.Close()
			syncErr := s.CheckVenueHolds(ctx, "w", testMaker, "")
			reserve := func(n int) error {
				return s.ReserveVenue(ctx, testOrder(n, "sell"), testMaker, venuecrypto.CTFExchange, funds(4000000))
			}
			if kind == "other-wallet" && reserve(90) == nil {
				t.Fatal("adopted another wallet receipt")
			}
			if kind == "other-wallet" || kind == "amoy" || kind == "paper" || kind == "rejected" {
				if syncErr != nil || reserve(91) != nil {
					t.Fatal("unrelated row blocked", syncErr)
				}
				return
			}
			same, newID := reserve(90), reserve(91)
			if syncErr == nil || same == nil || newID == nil {
				t.Fatalf("orphan accepted sync=%v same=%v new=%v", syncErr, same, newID)
			}
			var count int
			if e = s.db.QueryRow("SELECT count(*) FROM polygon_holds").Scan(&count); e != nil || count != 0 {
				t.Fatal("reconstructed hold", count, e)
			}
		})
	}
}

func TestA5PartialEvidenceRestart(t *testing.T) {
	for _, kind := range []string{"dispatch", "partial", "cancellation", "terminal", "malformed", "overfilled"} {
		t.Run(kind, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			s, e := OpenStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			defer func() { s.Close() }()
			r := testOrder(94, "sell")
			r.MatchedShares = "0.5"
			switch kind {
			case "dispatch":
				r.Status, r.MatchedShares, r.VenueOrderID = "dispatch_pending", "", ""
			case "malformed":
				r.MatchedShares = "0.0000001"
			case "overfilled":
				r.MatchedShares = "3"
			}
			if e = s.ReserveVenue(ctx, r, testMaker, venuecrypto.CTFExchange, funds(2000000)); e != nil {
				t.Fatal(e)
			}
			r, e = s.SaveOrder(ctx, r)
			if e != nil {
				t.Fatal(e)
			}
			if kind == "malformed" || kind == "overfilled" {
				if s.CheckVenueHolds(ctx, "w", testMaker, "") == nil {
					t.Error("accepted inconsistent pending quantity")
				}
				if _, e = s.TransitionOrder(ctx, r, "cancel_pending", r.MatchedShares); e == nil {
					t.Error("accepted malformed cancellation claim")
				}
				return
			}
			if _, e = s.db.Exec("CREATE TRIGGER strip AFTER UPDATE ON polymarket_orders BEGIN UPDATE polymarket_orders SET payload_json=json_remove(NEW.payload_json,'$.matchedShares') WHERE id=NEW.id; END"); e != nil {
				t.Fatal(e)
			}
			observe := func() (OrderRecord, error) {
				switch kind {
				case "dispatch":
					return s.ConfirmDispatch(ctx, r, r.OrderHash, "submitted_live", "1", "")
				case "cancellation":
					return s.TransitionOrder(ctx, r, "cancel_pending", "0.5")
				case "terminal":
					return s.TransitionOrder(ctx, r, "partially_filled_cancelled", "1")
				default:
					return s.TransitionOrder(ctx, r, "submitted_live", "1")
				}
			}
			if _, e = observe(); e == nil {
				t.Fatal("lost partial accepted")
			}
			s.Close()
			s, e = OpenStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			if got, ok, err := s.GetOrder(ctx, r.ID); err != nil || !ok || got.MatchedShares != r.MatchedShares || got.Status != r.Status {
				t.Fatal("partial lost on restart", err)
			}
			if _, e = s.db.Exec("DROP TRIGGER strip"); e != nil {
				t.Fatal(e)
			}
			got, e := observe()
			if e != nil {
				t.Fatal(e)
			}
			if _, e = s.TransitionOrder(ctx, got, "cancelled", "0"); e == nil {
				t.Fatal("zero cancellation erased partial")
			}
			if got.Status != "partially_filled_cancelled" {
				got, e = s.TransitionOrder(ctx, got, "partially_filled_cancelled", "1")
				if e != nil {
					t.Fatal(e)
				}
			}
			if e = s.settle(ctx, testHold(got), nil); e == nil {
				t.Fatal("missing fills released funds")
			}
			fill := venueFill{Tx: "0x" + strings.Repeat("d", 64), Index: 1, Shares: 1000000, Cash: 500000, Fee: 12}
			if e = s.settle(ctx, testHold(got), []venueFill{fill}); e != nil {
				t.Fatal(e)
			}
			if e = s.CheckVenueHolds(ctx, "w", testMaker, ""); e != nil {
				t.Fatal(e)
			}
		})
	}
}

func TestA5RestoredPartialConflict(t *testing.T) {
	for _, kind := range []string{"cancel-fee", "cancel-price", "stale-zero", "partial-fee", "partial-price", "short-log", "excess-log", "matching"} {
		t.Run(kind, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			s, e := OpenStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			r := testOrder(97, "sell")
			r.Status, r.MatchedShares = "partially_filled_cancelled", "1"
			r.FeeUSD, r.FillPrice = .000123, .5
			f := venueFill{Tx: "0x" + strings.Repeat("c", 64), Index: 1, Shares: 1000000, Cash: 500000, Fee: 123}
			switch kind {
			case "cancel-fee":
				r.Status, r.MatchedShares, r.FillPrice = "cancelled", "0", 0
			case "cancel-price":
				r.Status, r.MatchedShares, r.FeeUSD = "cancelled", "0", 0
			case "stale-zero":
				r.Status, r.MatchedShares = "cancel_pending", ""
			case "partial-fee":
				f.Fee++
			case "partial-price":
				f.Cash++
			case "short-log":
				f.Shares--
			case "excess-log":
				f.Shares++
			}
			if e = s.ReserveVenue(ctx, r, testMaker, venuecrypto.CTFExchange, funds(2000000)); e != nil {
				t.Fatal(e)
			}
			r, e = s.SaveOrder(ctx, r)
			if e != nil {
				t.Fatal(e)
			}
			s.Close()
			s, e = OpenStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			defer s.Close()
			switch kind {
			case "cancel-fee", "cancel-price":
				if s.CheckVenueHolds(ctx, "w", testMaker, "") == nil {
					t.Error("accepted conflicting cancellation")
				}
				e = s.ReconcileVenue(ctx, nil, "w", testMaker)
			case "stale-zero":
				_, e = s.TransitionOrder(ctx, r, "cancelled", "0")
			default:
				e = s.settle(ctx, testHold(r), []venueFill{f})
			}
			var settled, count int
			if err := s.db.QueryRow("SELECT settled,(SELECT count(*) FROM polygon_fills WHERE id=h.id) FROM polygon_holds h WHERE id=?", r.ID).Scan(&settled, &count); err != nil {
				t.Fatal(err)
			}
			got, ok, err := s.GetOrder(ctx, r.ID)
			if err != nil || !ok || got.Status != r.Status || got.FeeUSD != r.FeeUSD || got.FillPrice != r.FillPrice || got.MatchedShares != r.MatchedShares {
				t.Fatal("overwrote prior evidence", err)
			}
			if kind == "matching" {
				if e != nil || settled != 1 || count != 1 {
					t.Fatal(e, settled, count)
				}
			} else if e == nil || settled != 0 || count != 0 {
				t.Fatal("released disputed hold", e, settled, count)
			}
		})
	}
}

func TestA5JournalPartialEvidence(t *testing.T) {
	for kind, damage := range map[string]string{
		"changed-fee":   "UPDATE polygon_fills SET fee=fee+1",
		"missing-log":   "DELETE FROM polygon_fills WHERE idx=2",
		"cancelled":     "UPDATE polymarket_orders SET status='cancelled'",
		"verified-zero": "",
	} {
		t.Run(kind, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			s, e := OpenStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			r := testOrder(98, "sell")
			r.Status, r.MatchedShares = "partially_filled_cancelled", "1"
			if e = s.ReserveVenue(ctx, r, testMaker, venuecrypto.CTFExchange, funds(2000000)); e != nil {
				t.Fatal(e)
			}
			r, e = s.SaveOrder(ctx, r)
			if e != nil {
				t.Fatal(e)
			}
			a := venueFill{Tx: "0x" + strings.Repeat("a", 64), Index: 1, Shares: 500000, Cash: 250000, Fee: 0}
			b := venueFill{Tx: "0x" + strings.Repeat("b", 64), Index: 2, Shares: 500000, Cash: 250000, Fee: 321}
			if e = s.settle(ctx, testHold(r), []venueFill{a, b}); e != nil {
				t.Fatal(e)
			}
			if damage != "" {
				if _, e = s.db.Exec(damage); e != nil {
					t.Fatal(e)
				}
			}
			s.Close()
			s, e = OpenStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			defer s.Close()
			history := []PolymarketTradeFill{{ProxyWallet: testMaker, Side: "SELL", Size: .5, Price: .5, ConditionID: r.ConditionID, TokenID: r.TokenID, TransactionHash: a.Tx, FeeMicros: &b.Fee}}
			history = append(history, history[0])
			history[1].TransactionHash = b.Tx
			e = s.AttachFees(ctx, testMaker, history)
			if damage != "" {
				if e == nil || history[0].FeeMicros != nil || history[1].FeeMicros != nil {
					t.Fatal("disputed history supplied verified fees", e)
				}
				return
			}
			if e != nil || history[0].FeeMicros == nil || *history[0].FeeMicros != 0 || history[1].FeeMicros == nil || *history[1].FeeMicros != 321 {
				t.Fatal("lost verified fees", e)
			}
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			if e = s.AttachFees(cancelled, testMaker, history); e == nil || history[0].FeeMicros != nil || history[1].FeeMicros != nil {
				t.Fatal("cancelled refresh retained verified fees", e)
			}
			if e = s.AttachFees(ctx, testMaker, history); e != nil || history[1].FeeMicros == nil || *history[1].FeeMicros != 321 {
				t.Fatal("failed to refresh after cancellation", e)
			}
			history = append(history, history[1])
			if e = s.AttachFees(ctx, testMaker, history); e != nil || history[0].FeeMicros == nil || *history[0].FeeMicros != 0 || history[1].FeeMicros != nil || history[2].FeeMicros != nil {
				t.Fatal("ambiguous refresh retained fees or lost independent zero", e)
			}
		})
	}
}
