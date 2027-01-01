package predictions

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestA5Positions(t *testing.T) {
	const addr = "0x86c100000000000000000000000000000000fa50"
	for _, mode := range []string{"complete", "failed", "cycle", "duplicate", "foreign", "missing", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				token, next, wallet := "11", `"a+b"`, addr
				switch r.URL.Query().Get("cursor") {
				case "":
				case "a+b":
					token, next = "12", "null"
					switch mode {
					case "failed":
						w.WriteHeader(503)
						return
					case "cycle":
						next = `"a+b"`
					case "duplicate":
						token = "11"
					case "foreign":
						wallet = "other"
					case "missing":
						fmt.Fprint(w, `{}`)
						return
					case "malformed":
						next = "12"
					}
				default:
					w.WriteHeader(400)
					return
				}
				fmt.Fprintf(w, `{"data":[{"token_id":%q,"proxy_wallet":%q,"current_size":1,"current_value":0.004,"entry_fees_usdc":0.00001,"outcome":"NO"}],"pagination":{"next_cursor":%s}}`, token, wallet, next)
			}))
			defer srv.Close()
			c := NewPolymarketClient(ClientConfig{HTTPClient: srv.Client(), DataBase: srv.URL})
			got, err := c.FetchUserPositions(t.Context(), "one", addr, true)
			if mode != "complete" {
				if err == nil || len(got.Positions) != 0 || len(c.positionsCache) != 0 {
					t.Fatal("trusted incomplete page")
				}
				return
			}
			if err != nil || len(got.Positions) != 2 || got.TotalValueUSD != .01 || got.Positions[1].EntryFeesUSD != .00001 {
				t.Fatal(err, got)
			}
			got.Positions[0].TokenID = "changed"
			again, err := c.FetchUserPositions(t.Context(), "two", addr, false)
			if err != nil || again.Positions[0].WalletID != "two" || again.Positions[0].TokenID == "changed" {
				t.Fatal("shared wallet cache")
			}
		})
	}
}
func TestA5Search(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"events":[{"markets":[{"id":"10","active":true,"outcomes":["No","Yes"],"outcomePrices":["0.8","0.2"]},{"id":"11","active":true,"outcomes":["Up","Down"],"outcomePrices":["0.3","0.7"]}]}]}`)
	}))
	defer srv.Close()
	c := NewPolymarketClient(ClientConfig{HTTPClient: srv.Client(), GammaBase: srv.URL})
	got, e := c.SearchGammaMarkets(t.Context(), "example", 5)
	if e != nil || len(got) != 1 || got[0].YesProb != .2 || got[0].NoProb != .8 {
		t.Fatal(got, e)
	}
}
func TestA5CancelLostReply(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(503) }))
	defer srv.Close()
	c := NewPolymarketClient(ClientConfig{HTTPClient: srv.Client(), CLOBBase: srv.URL})
	s, e := OpenStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	creds := L2Credentials{APIKey: "key", Secret: base64.URLEncoding.EncodeToString([]byte("fixture-secret")), Passphrase: "pass", Address: fixtureIntent().Signer, ChainID: 137}
	rec, e := s.SaveOrder(ctx, OrderRecord{ExecutionMode: "live", WalletID: "w", Network: "polygon", VenueOrderID: "ord", SignerAddress: creds.Address, Status: "submitted_live"})
	if e != nil {
		t.Fatal(e)
	}
	cancel := func() error {
		_, e := s.CancelOrder(ctx, rec.ID, c, func(string) (context.Context, error) { return ctx, nil }, func(string, uint64) (*L2Credentials, error) { return &creds, nil })
		return e
	}
	if cancel() == nil {
		t.Fatal("unverified cancel")
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s, e = OpenStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	_ = cancel()
	got, _, e := s.GetOrder(ctx, rec.ID)
	if e != nil || got.Status != "cancel_pending" || calls.Load() != 1 {
		t.Fatal(e, got.Status, calls.Load())
	}
}
func TestA5PaperFee(t *testing.T) {
	r := OrderRecord{Outcome: "NO", Side: "buy", Shares: 3, LimitPrice: .5}
	b := MarketBook{NoAsks: []BookLevel{{Price: .4, Size: 1}, {Price: .5, Size: 2}}, Fees: &MarketFees{Rate: .05, Exponent: 1}}
	if err := r.fillPaper(b); err != nil || r.FeeUSD != .037 || r.NotionalUSD != 1.4 {
		t.Fatal(r, err)
	}
}

func TestA5RedemptionRestart(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	open := func() *Store {
		s, e := OpenStore(dir)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	s := open()
	r := Redemption{Wallet: "w", Address: "0x1111111111111111111111111111111111111111", Network: "polygon", Condition: "0x" + strings.Repeat("2", 64), Token: "123", Entry: 10, Amount: 80000000, Before: "1000000"}
	if e := s.ClaimRedemption(ctx, r); e != nil {
		t.Fatal(e)
	}
	s.Close()
	s = open()
	defer s.Close()
	next := r
	next.Entry++
	if s.ClaimRedemption(ctx, r) == nil || s.ClaimRedemption(ctx, next) == nil {
		t.Fatal("unknown dispatch replay")
	}
	hash := "0x" + strings.Repeat("f", 64)
	if s.RecordRedemption(ctx, r, hash, "81000001") == nil {
		t.Fatal("unexpected payout")
	}
	if s.ClaimRedemption(ctx, next) == nil {
		t.Fatal("unverified payment released")
	}
	if e := s.RecordRedemption(ctx, r, hash, "81000000"); e != nil {
		t.Fatal(e)
	}
	if s.ClaimRedemption(ctx, r) == nil || s.RecordRedemption(ctx, r, hash, "81000000") == nil {
		t.Fatal("duplicate payout")
	}
	if e := s.ClaimRedemption(ctx, next); e != nil {
		t.Fatal(e)
	}
	if s.RecordRedemption(ctx, next, hash, "81000000") == nil {
		t.Fatal("reused receipt")
	}
}

func TestA5PositionBoundary(t *testing.T) {
	const addr = "0x1111111111111111111111111111111111111111"
	for _, mode := range []string{"101", "truncated", "dust", "negative", "no-size"} {
		t.Run(mode, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("cursor") == "last" {
					fmt.Fprintf(w, `{"data":[{"token_id":"101","current_size":1,"proxy_wallet":%q}],"pagination":{"next_cursor":null}}`, addr)
					return
				}
				if mode == "no-size" {
					fmt.Fprintf(w, `{"data":[{"token_id":"11","proxy_wallet":%q}]}`, addr)
					return
				}
				n, size := 100, 1.0
				if mode == "dust" {
					n, size = 1, .000001
				}
				if mode == "negative" {
					n, size = 1, -1
				}
				fmt.Fprint(w, `{"data":[`)
				for i := 1; i <= n; i++ {
					if i > 1 {
						fmt.Fprint(w, ",")
					}
					fmt.Fprintf(w, `{"token_id":"%d","current_size":%f,"proxy_wallet":%q}`, i, size, addr)
				}
				if mode == "101" {
					fmt.Fprint(w, `],"pagination":{"next_cursor":"last"}}`)
				} else {
					fmt.Fprint(w, `]}`)
				}
			}))
			defer srv.Close()
			c := NewPolymarketClient(ClientConfig{HTTPClient: srv.Client(), DataBase: srv.URL})
			got, err := c.FetchUserPositions(t.Context(), "w", addr, true)
			switch mode {
			case "101":
				if err != nil || len(got.Positions) != 101 {
					t.Fatal(err, len(got.Positions))
				}
			case "dust":
				if err != nil || len(got.Positions) != 1 {
					t.Fatal("residual position lost")
				}
			default:
				if err == nil {
					t.Error("incomplete inventory accepted")
				}
			}
		})
	}
}
func TestA5CancelWriteFailure(t *testing.T) {
	s, e := OpenStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	r, e := s.SaveOrder(t.Context(), OrderRecord{Status: "submitted_live", ExecutionMode: "live", VenueOrderID: "id", Network: "polygon", WalletID: "w", SignerAddress: fixtureIntent().Signer})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.db.Exec("CREATE TRIGGER skip BEFORE UPDATE ON polymarket_orders BEGIN SELECT RAISE(IGNORE); END"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.TransitionOrder(t.Context(), r, "cancel_pending", ""); e == nil {
		t.Fatal("uncommitted transition")
	}
}

func TestA5RedemptionEvidenceRestart(t *testing.T) {
	for name, damage := range map[string]string{
		"lost-insert":     "CREATE TRIGGER fault AFTER INSERT ON polymarket_redemptions BEGIN DELETE FROM polymarket_redemptions; END",
		"lost-hash":       "CREATE TRIGGER fault AFTER UPDATE ON polymarket_redemptions BEGIN UPDATE polymarket_redemptions SET tx_hash=NULL; END",
		"wrong-delta":     "UPDATE polymarket_redemptions SET balance_after='102'",
		"missing-hash":    "UPDATE polymarket_redemptions SET tx_hash=NULL",
		"broken-terms":    "UPDATE polymarket_redemptions SET terms='{}'",
		"moved-condition": "UPDATE polymarket_redemptions SET condition='other'",
		"valid":           "",
	} {
		t.Run(name, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			s, e := OpenStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			defer func() { s.Close() }()
			r := Redemption{Wallet: "w", Address: testMaker, Condition: "0x" + strings.Repeat("2", 64), Network: "polygon", Token: "123", Amount: 1, Entry: 10, Before: "100"}
			hash := "0x" + strings.Repeat("a", 64)
			if strings.HasPrefix(name, "lost-") {
				if _, e = s.db.Exec(damage); e != nil {
					t.Fatal(e)
				}
			}
			e = s.ClaimRedemption(ctx, r)
			if name == "lost-insert" {
				if e == nil {
					t.Fatal("dispatch permitted without durable claim")
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			e = s.RecordRedemption(ctx, r, hash, "101")
			if name == "lost-hash" {
				if e == nil {
					t.Fatal("lost payout identity acknowledged")
				}
				if _, e = s.db.Exec("DROP TRIGGER fault"); e != nil {
					t.Fatal(e)
				}
			} else {
				if e != nil {
					t.Fatal(e)
				}
				if damage != "" {
					if _, e = s.db.Exec(damage); e != nil {
						t.Fatal(e)
					}
				}
			}
			s.Close()
			s, e = OpenStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			next := r
			next.Entry++
			if s.ClaimRedemption(ctx, r) == nil {
				t.Fatal("same entry repeated")
			}
			e = s.ClaimRedemption(ctx, next)
			if name == "valid" {
				if e != nil {
					t.Fatal(e)
				}
				return
			}
			if e == nil {
				t.Fatal("damaged receipt unlocked subsequent dispatch")
			}
			if name == "lost-hash" {
				if e = s.RecordRedemption(ctx, r, hash, "101"); e != nil {
					t.Fatal(e)
				}
				if e = s.ClaimRedemption(ctx, next); e != nil {
					t.Fatal(e)
				}
			}
		})
	}
}

func TestA5RedemptionAttribution(t *testing.T) {
	for _, kind := range []string{"intact", "lost-first-hash", "legacy-duplicate", "legacy-replay"} {
		t.Run(kind, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			s, err := OpenStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { s.Close() }()
			first := Redemption{Wallet: "w", Address: testMaker, Condition: "0x" + strings.Repeat("2", 64), Network: "polygon", Token: "123", Amount: 1, Entry: 10, Before: "100"}
			second := first
			second.Entry++
			second.Before = "101"
			third := second
			third.Entry++
			third.Before = "102"
			hash := "0x" + strings.Repeat("a", 64)
			alias := "0x" + strings.Repeat("A", 64)
			if err = s.ClaimRedemption(ctx, first); err != nil {
				t.Fatal(err)
			}
			if err = s.RecordRedemption(ctx, first, hash, "101"); err != nil {
				t.Fatal(err)
			}
			if err = s.ClaimRedemption(ctx, second); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "lost-first-hash":
				_, err = s.db.Exec("UPDATE polymarket_redemptions SET tx_hash=NULL WHERE entry=10")
			case "legacy-duplicate", "legacy-replay":
				// Simulate an earlier database lacking the transaction uniqueness constraint.
				_, err = s.db.Exec(`CREATE TABLE legacy AS SELECT * FROM polymarket_redemptions;
 DROP TABLE polymarket_redemptions; ALTER TABLE legacy RENAME TO polymarket_redemptions`)
				if err == nil && kind == "legacy-duplicate" {
					_, err = s.db.Exec("UPDATE polymarket_redemptions SET tx_hash=?,balance_after='102' WHERE entry=11", alias)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			s.Close()
			s, err = OpenStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			if kind == "legacy-duplicate" {
				if s.ClaimRedemption(ctx, third) == nil {
					t.Fatal("duplicate historical attribution unlocked new claim")
				}
				return
			}
			if s.RecordRedemption(ctx, second, alias, "102") == nil {
				t.Fatal("old transaction credited to later entry")
			}
			var pending int
			if err = s.db.QueryRow("SELECT count(*) FROM polymarket_redemptions WHERE entry=11 AND tx_hash IS NULL AND balance_after IS NULL").Scan(&pending); err != nil || pending != 1 {
				t.Fatal("pending evidence changed", pending, err)
			}
			if kind == "lost-first-hash" {
				return
			}
			if err = s.RecordRedemption(ctx, second, "0x"+strings.Repeat("b", 64), "102"); err != nil {
				t.Fatal(err)
			}
			if err = s.ClaimRedemption(ctx, third); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestA5RestoredRedemptionCondition(t *testing.T) {
	for _, kind := range []string{"paid", "pending", "reverse", "missing-token", "duplicate-entry", "different-token", "different-wallet"} {
		t.Run(kind, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			s, e := OpenStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			defer func() { s.Close() }()
			// Position 257 encodes the 31-byte condition 1 and outcome 1.
			condition := fmt.Sprintf("0x%062x", 1)
			first := Redemption{Wallet: "w", Address: testMaker, Network: "polygon", Condition: condition + "00", Token: "257", Index: 1, Entry: 10, Amount: 1, Before: "100"}
			next := first
			next.Condition = condition
			switch kind {
			case "reverse":
				first.Condition, next.Condition = next.Condition, first.Condition
			case "different-token":
				first.Token = "999"
			case "different-wallet":
				first.Wallet = "other"
				first.Address = "0x2222222222222222222222222222222222222222"
			}
			if e = s.ClaimRedemption(ctx, first); e != nil {
				t.Fatal(e)
			}
			if kind != "pending" {
				if e = s.RecordRedemption(ctx, first, "0x"+strings.Repeat("a", 64), "101"); e != nil {
					t.Fatal(e)
				}
			}
			if kind == "duplicate-entry" {
				if _, e = s.db.Exec(`INSERT INTO polymarket_redemptions SELECT address,network,?,entry,json_set(terms,'$.Condition',?),?,balance_after FROM polymarket_redemptions`, condition, condition, "0x"+strings.Repeat("b", 64)); e != nil {
					t.Fatal(e)
				}
			}
			if kind == "missing-token" {
				if _, e = s.db.Exec("UPDATE polymarket_redemptions SET terms=json_remove(terms,'$.Token')"); e != nil {
					t.Fatal(e)
				}
			}
			s.Close()
			s, e = OpenStore(dir)
			if e != nil {
				t.Fatal(e)
			}
			e = s.ClaimRedemption(ctx, next)
			if kind == "different-token" || kind == "different-wallet" {
				if e != nil {
					t.Fatal("blocked independent position", e)
				}
				return
			}
			if e == nil {
				t.Fatal("restored condition alias allowed repeated redemption")
			}
			next.Entry++
			e = s.ClaimRedemption(ctx, next)
			if (kind == "paid" || kind == "reverse") != (e == nil) {
				t.Fatal("incorrect later-entry gate", e)
			}
		})
	}
}
