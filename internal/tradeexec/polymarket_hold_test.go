package tradeexec

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestA5HoldBeforeSignature(t *testing.T) {
	dir := t.TempDir()
	orders, e := predictions.OpenStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer orders.Close()
	risk, e := trade.NewService(trade.Config{DataDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	defer risk.Close()
	const maker = "0x1111111111111111111111111111111111111111"
	o := PredictionOrder{WalletID: "w", Address: maker, Record: predictions.OrderRecord{MarketID: "x", ConditionID: "c", TokenID: "42", Side: "buy", Network: "polygon", NotionalUSD: 10, FeeEstimateUSD: .1, Shares: 20, LimitPrice: .5, ExecutionMode: "live"}, Intent: venuecrypto.PolymarketOrderIntent{ChainID: 137, Maker: maker, Signer: maker, Timestamp: 1, TokenID: "42", MakerAmount: "10000000", TakerAmount: "20000000"}, Domain: venuecrypto.EIP712Domain{Name: "fixture", Version: "2", ChainID: big.NewInt(137), VerifyingContract: predictions.MainnetCTFExchange}}
	limit := int64(10000000)
	o.balance = func(context.Context) (int64, uint64, error) { return limit, 10, nil }
	signs, sends := 0, 0
	run := func(n byte) error {
		o.Intent.Salt = strconv.Itoa(int(n))
		o.Hash, e = venuecrypto.PolymarketOrderStructHash(o.Intent)
		if e != nil && o.Intent.Maker != "" {
			t.Fatal(e)
		}
		_, err := o.Execute(t.Context(), risk, func(context.Context, bool) error { return nil }, func(context.Context, string, custody.EVMSignTypedDataRequest, string) (custody.EVMSignedTypedData, error) {
			signs++
			if signs == 1 {
				return custody.EVMSignedTypedData{}, custody.ErrPolicyDenied
			}
			return custody.EVMSignedTypedData{}, nil
		}, func(context.Context, venuecrypto.PolymarketOrderIntent, string, string, *predictions.L2Credentials) (string, error) {
			sends++
			return "", context.DeadlineExceeded
		}, nil, orders)
		return err
	}
	read := o.balance
	o.balance = nil
	for _, addr := range []string{"", maker} {
		o.Intent.Maker = addr
		if err := run(1); err == nil || err.Error() != "missing prediction funding check" || signs != 0 || sends != 0 {
			t.Fatalf("unguarded dispatch: %v signs=%d sends=%d", err, signs, sends)
		}
	}
	o.balance = read
	if run(1) == nil || signs != 0 {
		t.Fatal("missing fee cover", signs)
	}
	limit = 10100000
	o.Intent.MakerAmount = "20000000"
	if run(5) == nil || signs != 0 {
		t.Fatal("signed amount differs from cash hold")
	}
	o.Intent.MakerAmount = "10000000"
	if !errors.Is(run(1), custody.ErrPolicyDenied) {
		t.Fatal("signer refusal")
	}
	if err := run(1); !errors.Is(err, trade.ErrExecutionUncertain) || sends != 1 {
		t.Fatal(err, sends)
	}
	if run(4) == nil || signs != 2 || sends != 1 {
		t.Fatal("reused after unknown submit", signs, sends)
	}

	orders.Close()
	risk.Close()
	orders, e = predictions.OpenStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer orders.Close()
	risk, e = trade.NewService(trade.Config{DataDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	defer risk.Close()
	ctx := t.Context()
	pending, e := orders.PendingOrders(ctx, "w")
	if e != nil || len(pending) != 1 || pending[0].Status != "dispatch_pending" || pending[0].SignatureHex != "" || pending[0].VenueOrderID != "" {
		t.Fatal("missing unsigned recovery record", e, len(pending))
	}
	if !errors.Is(run(1), trade.ErrExecutionUncertain) || signs != 2 || sends != 1 {
		t.Fatal("retried uncertain dispatch")
	}
	rec := pending[0]
	good := predictions.LiveOpenOrder{ID: rec.OrderHash, Status: "LIVE", Market: "c", AssetID: "42", Side: "BUY", Price: "0.50", OrigSize: "20", SizeMatched: "1"}
	bad := good
	bad.Price = "0.51"
	var rows []predictions.LiveOpenOrder
	client := predictions.NewPolymarketClient(predictions.ClientConfig{CLOBBase: "https://fixture.invalid", HTTPClient: &http.Client{Transport: accountReply(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Path != "/data/orders" {
			t.Fatalf("unexpected request %s", r.URL.Path)
		}
		raw, _ := json.Marshal(rows)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
	})}})
	svc := PredictionExecution{VenueServices: &VenueServices{ProviderFixture: func() bool { return false }, LoadedOrExistingTradeService: func() *trade.Service { return risk }}, Runtime: func() (*PredictionRuntime, error) { return &PredictionRuntime{Client: client, Store: orders}, nil }, Credentials: func(string, uint64) (*predictions.L2Credentials, error) {
		return &predictions.L2Credentials{APIKey: "key", Secret: "Zml4dHVyZQ==", Passphrase: "pass", Address: maker, ChainID: 137}, nil
	}}
	alias := bad
	alias.ID = strings.ToUpper(bad.ID)
	for _, rows = range [][]predictions.LiveOpenOrder{{}, {bad}, {good, bad}, {good, alias}} {
		if _, err := svc.Sync(ctx, "w", "polygon"); !errors.Is(err, trade.ErrExecutionUncertain) {
			t.Fatal("ambiguous observation", err)
		}
		got, ok, err := orders.GetOrder(ctx, rec.ID)
		if err != nil || !ok || got.Status != "dispatch_pending" || got.VenueOrderID != "" {
			t.Fatal("incorrect recovery", err)
		}
	}
	rows = []predictions.LiveOpenOrder{good}
	result, err := svc.Sync(ctx, "w", "polygon")
	if err != nil || result.UpdatedCount != 1 {
		t.Fatal("sync", err, result.UpdatedCount)
	}
	got, ok, err := orders.GetOrder(ctx, rec.ID)
	if err != nil || !ok || got.Status != "submitted_live" || got.MatchedShares != "1" || got.VenueOrderID != rec.OrderHash || got.SignatureHex != "" {
		t.Fatal("lost partial fill", err)
	}
	if run(1) != nil || run(4) == nil || signs != 2 || sends != 1 {
		t.Fatal("replay or premature release", signs, sends)
	}
}

func TestA5LegacyOrphanSync(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	const signer = "0x1111111111111111111111111111111111111111"
	const maker = "0x2222222222222222222222222222222222222222"
	store, err := predictions.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 64)
	r := predictions.OrderRecord{ID: "poly_" + hash, OrderHash: "0x" + hash, WalletID: "w", SignerAddress: signer, MarketID: "x", ConditionID: "c", TokenID: "42", Side: "sell", Shares: 2, LimitPrice: .5, ExecutionMode: "live", Network: "polygon"}
	balance := func(context.Context) (int64, uint64, error) { return 2000000, 10, nil }
	if err = store.ReserveVenue(ctx, r, maker, venuecrypto.CTFExchange, balance); err != nil {
		t.Fatal(err)
	}
	store.Close()
	store, err = predictions.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	calls := 0
	client := predictions.NewPolymarketClient(predictions.ClientConfig{CLOBBase: "https://fixture.invalid", HTTPClient: &http.Client{Transport: accountReply(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("[]"))}, nil
	})}})
	funder := ""
	svc := PredictionExecution{VenueServices: &VenueServices{ProviderFixture: func() bool { return false }, LoadedOrExistingTradeService: func() *trade.Service { return nil }}, Runtime: func() (*PredictionRuntime, error) { return &PredictionRuntime{Client: client, Store: store}, nil }, Credentials: func(string, uint64) (*predictions.L2Credentials, error) {
		return &predictions.L2Credentials{APIKey: "key", Secret: "Zml4dHVyZQ==", Passphrase: "pass", Address: signer, ChainID: 137}, nil
	}, Funding: func(string) (tradeaccounts.PredictionFunding, error) {
		return tradeaccounts.PredictionFunding{FunderAddress: funder}, nil
	}}
	if _, err = svc.Sync(ctx, "w", "polygon"); err != nil || calls != 1 {
		t.Fatal("unrelated scope", err, calls)
	}
	funder = maker
	for i := 0; i < 2; i++ {
		if _, err = svc.Sync(ctx, "w", "polygon"); !errors.Is(err, trade.ErrExecutionUncertain) || calls != 1 {
			t.Fatalf("orphan invisible: %v requests=%d", err, calls)
		}
		if _, ok, e := store.GetOrder(ctx, r.ID); e != nil || ok {
			t.Fatal("invented projection", e)
		}
		if store.ReserveVenue(ctx, r, maker, venuecrypto.CTFExchange, balance) == nil {
			t.Fatal("hold replay")
		}
	}
	r.Status, r.VenueOrderID, r.MatchedShares = "cancelled", r.OrderHash, "0"
	if _, err = store.SaveOrder(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Sync(ctx, "w", "polygon"); err != nil || calls != 2 {
		t.Fatal("matching receipt", err, calls)
	}
	r.ID, r.OrderHash = "poly_"+strings.Repeat("b", 64), "0x"+strings.Repeat("b", 64)
	if err = store.ReserveVenue(ctx, r, maker, venuecrypto.CTFExchange, balance); err != nil {
		t.Fatal("cash still held", err)
	}
}
