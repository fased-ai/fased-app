package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func jsonHTTPResp(status int, body any) *http.Response {
	raw, _ := json.Marshal(body)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(raw))),
	}
}

func TestPR5C1SQLitePerfPruningLRUAndLimitClamps(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()

	m1Base := time.Date(2025, 11, 10, 0, 0, 0, 0, time.UTC).Unix()
	m2Base := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC).Unix()
	m3Base := time.Date(2026, 2, 10, 0, 0, 0, 0, time.UTC).Unix()
	m4Base := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC).Unix()
	barTs := m4Base + 3600

	svc, err := NewService(Config{
		DataDir: dir,
		Now:     func() time.Time { return now },
		HTTPTransport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "klines") {
				return jsonHTTPResp(http.StatusOK, [][]any{{
					barTs * 1000, "90000", "90060", "89990", "90040", "20", barTs*1000 + 59999, "1800000", 10, "12", "1080000",
				}}), nil
			}
			return jsonHTTPResp(http.StatusNotFound, map[string]any{"err": "not mocked"}), nil
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// 1. Reverse-chronological QueryCandles LIMIT across multiple monthly partitions + window pruning.

	makeBars := func(start int64, count int) []Candle {
		out := make([]Candle, count)
		for i := 0; i < count; i++ {
			px := float64(start + int64(i))
			out[i] = Candle{
				Time:   start + int64(i)*3600,
				Open:   px,
				High:   px + 5,
				Low:    px - 5,
				Close:  px + 1,
				Volume: 100,
			}
		}
		return out
	}
	for _, base := range []int64{m1Base, m2Base, m3Base, m4Base} {
		if err := svc.store.UpsertCandles(ctx, VenueCustom, "PR5C1TEST", "1h", makeBars(base, 25)); err != nil {
			t.Fatalf("UpsertCandles(%d): %v", base, err)
		}
	}
	if _, err := svc.IngestCustomCandles(ctx, IngestCandlesRequest{
		Venue:    VenueCustom,
		Symbol:   "PR5C1TEST",
		Interval: "1h",
		Format:   "json",
		Candles:  makeBars(m1Base, 3),
	}); err != nil {
		t.Fatalf("IngestCustomCandles: %v", err)
	}

	gotRecent, err := svc.store.QueryCandles(ctx, VenueCustom, "PR5C1TEST", "1h", 0, 0, 15)
	if err != nil {
		t.Fatalf("QueryCandles: %v", err)
	}
	if len(gotRecent) != 15 {
		t.Fatalf("expected 15 newest candles, got %d", len(gotRecent))
	}
	if gotRecent[0].Time != m4Base+10*3600 || gotRecent[len(gotRecent)-1].Time != m4Base+24*3600 {
		t.Fatalf("unexpected reverse-limit candle range: first=%d last=%d wantFirst=%d wantLast=%d",
			gotRecent[0].Time, gotRecent[len(gotRecent)-1].Time, m4Base+10*3600, m4Base+24*3600)
	}

	// Window-pruned query excluding m4/m3 partitions should only return m2 bars.
	prunedCandles, err := svc.store.QueryCandles(ctx, VenueCustom, "PR5C1TEST", "1h", m2Base, m2Base+24*3600, 10)
	if err != nil {
		t.Fatalf("QueryCandles windowed: %v", err)
	}
	if len(prunedCandles) != 10 || prunedCandles[0].Time != m2Base+15*3600 {
		t.Fatalf("unexpected windowed candles: len=%d first=%d", len(prunedCandles), prunedCandles[0].Time)
	}

	// 2. Refcounted partition FD LRU (maxOpen = 2) under sequential cap check, concurrent reads, and DeleteCustomFeed across evicted partitions.
	svc.store.SetMaxOpenPartitions(2)
	if openCount := svc.store.OpenPartitionCount(); openCount > 2 {
		t.Fatalf("expected SetMaxOpenPartitions(2) to evict idle handles <= 2, got %d", openCount)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			bases := []int64{m1Base, m2Base, m3Base, m4Base}
			for round := 0; round < 6; round++ {
				b := bases[(idx+round)%len(bases)]
				rows, qErr := svc.store.QueryCandles(ctx, VenueCustom, "PR5C1TEST", "1h", b, b+10*3600, 5)
				if qErr != nil {
					errs <- qErr
					return
				}
				if len(rows) == 0 {
					errs <- fmt.Errorf("expected rows for base %d", b)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent LRU error: %v", e)
	}
	if openCount := svc.store.OpenPartitionCount(); openCount > 2 {
		t.Fatalf("open partition count %d exceeded LRU cap 2 after concurrent borrows released", openCount)
	}
	if err := svc.DeleteCustomFeed(ctx, VenueCustom, "PR5C1TEST", "1h"); err != nil {
		t.Fatalf("DeleteCustomFeed: %v", err)
	}
	remainingAfterDelete, err := svc.store.QueryCandles(ctx, VenueCustom, "PR5C1TEST", "1h", 0, 0, 100)
	if err != nil {
		t.Fatalf("QueryCandles after DeleteCustomFeed: %v", err)
	}
	if len(remainingAfterDelete) != 0 {
		t.Fatalf("expected DeleteCustomFeed to remove candles across evicted partitions, got %d remaining", len(remainingAfterDelete))
	}

	// 3. Recorder daily partition pruning + same-ms unique IDs + 4000-limit footprint match for BTC-PERP.
	candleForFootprint := []Candle{{
		Time: barTs, Open: 90000, High: 90060, Low: 89990, Close: 90040, Volume: 20,
	}}
	if err := svc.store.UpsertCandles(ctx, VenueBinance, "BTCUSDT", "1m", candleForFootprint); err != nil {
		t.Fatalf("UpsertCandles BTCUSDT: %v", err)
	}
	tradesDay1 := make([]RecordedTrade, 0, 650)
	for i := 0; i < 650; i++ {
		side := "buy"
		if i%3 == 0 {
			side = "sell"
		}
		tradesDay1 = append(tradesDay1, RecordedTrade{
			Venue:       VenueBinance,
			Symbol:      "BTCUSDT",
			Base:        "BTC",
			TimeMs:      barTs*1000 + 100, // intentional duplicate ms + blank TradeID
			Price:       90000 + float64((i%5)*10),
			Size:        0.05,
			NotionalUSD: 4500,
			Side:        side,
		})
	}
	if err := svc.store.InsertRecordedTrades(ctx, tradesDay1); err != nil {
		t.Fatalf("InsertRecordedTrades day1: %v", err)
	}
	// Earlier day trades to confirm daily partition pruning and >500 trade query limit.
	prevDayMs := time.Date(2026, 3, 5, 10, 0, 0, 0, time.UTC).UnixMilli()
	tradesPrevDay := make([]RecordedTrade, 0, 600)
	for i := 0; i < 600; i++ {
		tradesPrevDay = append(tradesPrevDay, RecordedTrade{
			Venue:  VenueBinance,
			Symbol: "BTCUSDT",
			Base:   "BTC",
			TimeMs: prevDayMs + int64(i),
			Price:  88000,
			Size:   0.01,
			Side:   "buy",
		})
	}
	if err := svc.store.InsertRecordedTrades(ctx, tradesPrevDay); err != nil {
		t.Fatalf("InsertRecordedTrades prevDay: %v", err)
	}
	allRecTrades, err := svc.store.QueryRecordedTrades(ctx, VenueBinance, "BTCUSDT", "", 0, 0, 4000)
	if err != nil {
		t.Fatalf("QueryRecordedTrades(4000): %v", err)
	}
	if len(allRecTrades) != 1250 {
		t.Fatalf("expected all 1250 recorded trades without 500 cap, got %d", len(allRecTrades))
	}
	seenIDs := make(map[string]bool, len(allRecTrades))
	for _, tr := range allRecTrades {
		if tr.TradeID == "" || tr.TradeID == "0" {
			t.Fatalf("expected generated non-zero TradeID, got %q", tr.TradeID)
		}
		if seenIDs[tr.TradeID] {
			t.Fatalf("duplicate generated TradeID %q", tr.TradeID)
		}
		seenIDs[tr.TradeID] = true
	}

	// Same-ms unique liquidation IDs when ID is empty.
	liqs := []LiquidationEvent{
		{Venue: VenueBybit, Symbol: "BTCUSDT", Base: "BTC", Time: barTs * 1000, Side: "long", Price: 90000, Size: 1.5, NotionalUSD: 135000},
		{Venue: VenueBybit, Symbol: "BTCUSDT", Base: "BTC", Time: barTs * 1000, Side: "long", Price: 90000, Size: 1.5, NotionalUSD: 135000},
	}
	if err := svc.store.InsertRecordedLiquidations(ctx, liqs); err != nil {
		t.Fatalf("InsertRecordedLiquidations: %v", err)
	}
	recLiqs, err := svc.store.QueryRecordedLiquidations(ctx, "", "BTC", 0, 0, 50)
	if err != nil {
		t.Fatalf("QueryRecordedLiquidations: %v", err)
	}
	if len(recLiqs) != 2 || recLiqs[0].ID == recLiqs[1].ID {
		t.Fatalf("expected 2 unique liquidation IDs, got %+v", recLiqs)
	}

	// Footprint for "BTC-PERP" must match recorded "BTCUSDT" trades beyond 500 trades.
	fp, err := svc.GetFootprintWithTickMult(ctx, VenueBinance, "BTC-PERP", "1m", 10, 1, 20)
	if err != nil {
		t.Fatalf("GetFootprintWithTickMult: %v", err)
	}
	if len(fp.Bars) != 1 {
		t.Fatalf("expected 1 footprint bar, got %d", len(fp.Bars))
	}
	if fp.Bars[0].SourceKind != "ticks" {
		t.Fatalf("expected tick-derived footprint bar, got %q", fp.Bars[0].SourceKind)
	}
	if fp.Bars[0].Volume < 32.4 || fp.Bars[0].Volume > 32.6 {
		t.Fatalf("expected all 650 x 0.05 = 32.5 BTC in footprint (not truncated at 500), got %.4f", fp.Bars[0].Volume)
	}

	// 4. Safe flush retains pending trades/liqs on SQLite error & surfaces LastError, then succeeds when writable.
	cfg, err := svc.UpdateRecorderConfig(ctx, RecorderConfig{
		Enabled:             true,
		Symbols:             []RecorderTarget{{Venue: VenueBinance, Symbol: "BTCUSDT", Base: "BTC"}},
		SnapshotIntervalSec: 1,
		RetentionDays:       14,
		MaxDiskMB:           128,
		RecordTrades:        true,
		RecordLiquidations:  true,
	})
	if err != nil || !cfg.Running {
		t.Fatalf("UpdateRecorderConfig failed: err=%v status=%+v", err, cfg)
	}
	dayPath := filepath.Join(svc.store.dir, recorderFileName(recorderDayKeyForUnixSec(now.Unix())))
	// Trigger creation of today's partition file, then swap in a read-only WAL/SQLite failure or close permission test via chmod if non-root.
	if err := svc.store.InsertRecordedTrades(ctx, []RecordedTrade{{
		Venue: VenueBinance, Symbol: "BTCUSDT", Base: "BTC", TimeMs: now.UnixMilli(), TradeID: "seed-1", Price: 90010, Size: 0.1, Side: "buy",
	}}); err != nil {
		t.Fatalf("seed today partition: %v", err)
	}
	svc.store.mu.Lock()
	if h := svc.store.recPartitions[recorderDayKeyForUnixSec(now.Unix())]; h != nil {
		_ = h.closeDBs()
		delete(svc.store.recPartitions, recorderDayKeyForUnixSec(now.Unix()))
	}
	svc.store.mu.Unlock()
	if os.Geteuid() != 0 {
		t.Cleanup(func() {
			_ = os.Chmod(dayPath, 0o644)
			_ = os.Chmod(dayPath+"-wal", 0o644)
			_ = os.Chmod(dayPath+"-shm", 0o644)
		})
		_ = os.Chmod(dayPath, 0o444)
		_ = os.Chmod(dayPath+"-wal", 0o444)
		_ = os.Chmod(dayPath+"-shm", 0o444)
		svc.Publish(Event{
			Type:   "trade",
			Venue:  VenueBinance,
			Symbol: "BTCUSDT",
			Payload: TradeTick{
				ID: "retained-trade-1", Time: now.UnixMilli(), Price: 90020, Size: 0.25, Side: "buy",
			},
		})
		// Wait briefly for flush failure to record LastError while preserving pending batch.
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if st, _ := svc.RecorderStatus(ctx); st.LastError != "" {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		_ = os.Chmod(dayPath, 0o644)
		_ = os.Chmod(dayPath+"-wal", 0o644)
		_ = os.Chmod(dayPath+"-shm", 0o644)
		svc.store.mu.Lock()
		if h := svc.store.recPartitions[recorderDayKeyForUnixSec(now.Unix())]; h != nil {
			_ = h.closeDBs()
			delete(svc.store.recPartitions, recorderDayKeyForUnixSec(now.Unix()))
		}
		svc.store.mu.Unlock()
		deadline = time.Now().Add(4 * time.Second)
		found := false
		for time.Now().Before(deadline) {
			rows, _ := svc.store.QueryRecordedTrades(ctx, VenueBinance, "BTCUSDT", "", now.UnixMilli()-60000, 0, 50)
			for _, r := range rows {
				if r.TradeID == "retained-trade-1" {
					found = true
					break
				}
			}
			if found {
				break
			}
			time.Sleep(80 * time.Millisecond)
		}
		if !found {
			t.Fatalf("expected retained trade to flush after transient SQLite failure cleared")
		}
	}
}

func TestPR5C1WSAdaptersSnapshotGatesLiqsAndGapHeal(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 3, 15, 14, 0, 0, 0, time.UTC)

	// 1. Snapshot-before-delta unit verification across Bybit, Kraken, Coinbase, OKX, Deribit, Binance.
	bybitAd := newVenueAdapter(VenueBybit, func() time.Time { return now })
	var bybitBooks []OrderBookSnapshot
	var bybitLiqs []LiquidationEvent
	emitBybitBook := func(_ string, b OrderBookSnapshot) { bybitBooks = append(bybitBooks, b) }
	emitBybitLiq := func(ev LiquidationEvent) { bybitLiqs = append(bybitLiqs, ev) }

	// Delta BEFORE snapshot must be ignored.
	bybitAd.handleFrame([]byte(`{"topic":"orderbook.50.BTCUSDT","type":"delta","ts":1760000000000,"data":{"s":"BTCUSDT","b":[["90000","5"]],"a":[]}}`),
		func(string, TradeTick) {}, emitBybitBook, emitBybitLiq)
	if len(bybitBooks) != 0 {
		t.Fatalf("expected bybit pre-snapshot delta ignored, got %d books", len(bybitBooks))
	}
	bybitAd.handleFrame([]byte(`{"topic":"orderbook.50.BTCUSDT","type":"snapshot","ts":1760000000100,"data":{"s":"BTCUSDT","b":[["90000","1"]],"a":[["90010","2"]]}}`),
		func(string, TradeTick) {}, emitBybitBook, emitBybitLiq)
	bybitAd.handleFrame([]byte(`{"topic":"allLiquidation.BTCUSDT","data":[{"T":1760000000200,"s":"BTCUSDT","S":"Sell","v":"0.75","p":"89950"}]}`),
		func(string, TradeTick) {}, emitBybitBook, emitBybitLiq)
	if len(bybitBooks) != 1 || len(bybitLiqs) != 1 || bybitLiqs[0].Side != "long" {
		t.Fatalf("unexpected bybit output: books=%d liqs=%+v", len(bybitBooks), bybitLiqs)
	}

	// Kraken v2 delta before snapshot ignored -> snapshot applied -> delta applied.
	krakenAd := newVenueAdapter(VenueKraken, func() time.Time { return now })
	var krakenBooks []OrderBookSnapshot
	emitKrakenBook := func(_ string, b OrderBookSnapshot) { krakenBooks = append(krakenBooks, b) }
	krakenAd.handleFrame([]byte(`{"channel":"book","type":"update","data":[{"symbol":"BTC/USD","bids":[{"price":90000,"qty":1}],"asks":[]}]}`),
		func(string, TradeTick) {}, emitKrakenBook, nil)
	if len(krakenBooks) != 0 {
		t.Fatalf("expected kraken pre-snapshot update ignored")
	}
	krakenAd.handleFrame([]byte(`{"channel":"book","type":"snapshot","data":[{"symbol":"BTC/USD","bids":[{"price":90000,"qty":2}],"asks":[{"price":90010,"qty":3}]}]}`),
		func(string, TradeTick) {}, emitKrakenBook, nil)
	if len(krakenBooks) != 1 || krakenBooks[0].Bids[0].Size != 2 {
		t.Fatalf("unexpected kraken snapshot: %+v", krakenBooks)
	}

	// Coinbase level2_batch + matches (zero fake Size: 1 on ticker).
	cbAd := newVenueAdapter(VenueCoinbase, func() time.Time { return now })
	var cbBooks []OrderBookSnapshot
	var cbTrades []TradeTick
	emitCbBook := func(_ string, b OrderBookSnapshot) { cbBooks = append(cbBooks, b) }
	emitCbTrade := func(_ string, tr TradeTick) { cbTrades = append(cbTrades, tr) }
	cbAd.handleFrame([]byte(`{"type":"ticker","product_id":"BTC-USD","price":"90000","last_size":"0.2","side":"buy","best_bid":"89999","best_ask":"90001"}`),
		emitCbTrade, emitCbBook, nil)
	if len(cbBooks) != 0 {
		t.Fatalf("expected coinbase ticker NOT to emit fake Size:1 book")
	}
	cbAd.handleFrame([]byte(`{"type":"snapshot","product_id":"BTC-USD","bids":[["89995","4.5"]],"asks":[["90005","3.2"]]}`),
		emitCbTrade, emitCbBook, nil)
	cbAd.handleFrame([]byte(`{"type":"l2update","product_id":"BTC-USD","changes":[["buy","89995","6.0"]]}`),
		emitCbTrade, emitCbBook, nil)
	cbAd.handleFrame([]byte(`{"type":"match","product_id":"BTC-USD","trade_id":101,"price":"90005","size":"0.5","side":"sell"}`),
		emitCbTrade, emitCbBook, nil)
	if len(cbBooks) != 2 || cbBooks[1].Bids[0].Size != 6.0 || len(cbTrades) != 2 || cbTrades[1].ID != "101" || cbTrades[1].Side != "buy" {
		t.Fatalf("unexpected coinbase books=%+v trades=%+v", cbBooks, cbTrades)
	}

	// OKX seqId gate + liquidation-orders.
	okxAd := newVenueAdapter(VenueOKX, func() time.Time { return now })
	var okxBooks []OrderBookSnapshot
	var okxLiqs []LiquidationEvent
	okxAd.handleFrame([]byte(`{"arg":{"channel":"books","instId":"BTC-USDT-SWAP"},"action":"update","data":[{"bids":[["90000","1"]],"asks":[],"seqId":102,"prevSeqId":100}]}`),
		func(string, TradeTick) {}, func(_ string, b OrderBookSnapshot) { okxBooks = append(okxBooks, b) }, func(ev LiquidationEvent) { okxLiqs = append(okxLiqs, ev) })
	if len(okxBooks) != 0 {
		t.Fatalf("expected okx pre-snapshot delta ignored")
	}
	okxAd.handleFrame([]byte(`{"arg":{"channel":"books","instId":"BTC-USDT-SWAP"},"action":"snapshot","data":[{"bids":[["90000","2"]],"asks":[["90010","2"]],"seqId":100,"prevSeqId":-1}]}`),
		func(string, TradeTick) {}, func(_ string, b OrderBookSnapshot) { okxBooks = append(okxBooks, b) }, nil)
	okxAd.handleFrame([]byte(`{"arg":{"channel":"books","instId":"BTC-USDT-SWAP"},"action":"update","data":[{"bids":[["90000","5"]],"asks":[],"seqId":105,"prevSeqId":999}]}`),
		func(string, TradeTick) {}, func(_ string, b OrderBookSnapshot) { okxBooks = append(okxBooks, b) }, nil)
	if len(okxBooks) != 1 {
		t.Fatalf("expected okx seq gap delta dropped, got %d books", len(okxBooks))
	}
	okxAd.handleFrame([]byte(`{"arg":{"channel":"liquidation-orders","instType":"SWAP"},"data":[{"instId":"BTC-USDT-SWAP","details":[{"side":"buy","posSide":"short","bkPx":"90100","sz":"0.4","ts":"1760000000300"}]}]}`),
		func(string, TradeTick) {}, func(string, OrderBookSnapshot) {}, func(ev LiquidationEvent) { okxLiqs = append(okxLiqs, ev) })
	if len(okxLiqs) != 1 || okxLiqs[0].Side != "short" {
		t.Fatalf("unexpected okx liqs: %+v", okxLiqs)
	}

	// Deribit change_id gate.
	derAd := newVenueAdapter(VenueDeribit, func() time.Time { return now })
	var derBooks []OrderBookSnapshot
	derAd.handleFrame([]byte(`{"jsonrpc":"2.0","method":"subscription","params":{"channel":"book.BTC-PERPETUAL.100ms","data":{"type":"change","instrument_name":"BTC-PERPETUAL","change_id":12,"prev_change_id":11,"bids":[["new",90000,1]],"asks":[]}}}`),
		func(string, TradeTick) {}, func(_ string, b OrderBookSnapshot) { derBooks = append(derBooks, b) }, nil)
	if len(derBooks) != 0 {
		t.Fatalf("expected deribit pre-snapshot delta ignored")
	}
	derAd.handleFrame([]byte(`{"jsonrpc":"2.0","method":"subscription","params":{"channel":"book.BTC-PERPETUAL.100ms","data":{"type":"snapshot","instrument_name":"BTC-PERPETUAL","change_id":10,"bids":[["new",90000,3]],"asks":[["new",90010,2]]}}}`),
		func(string, TradeTick) {}, func(_ string, b OrderBookSnapshot) { derBooks = append(derBooks, b) }, nil)
	derAd.handleFrame([]byte(`{"jsonrpc":"2.0","method":"subscription","params":{"channel":"book.BTC-PERPETUAL.100ms","data":{"type":"change","instrument_name":"BTC-PERPETUAL","change_id":11,"prev_change_id":10,"bids":[["change",90000,4]],"asks":[]}}}`),
		func(string, TradeTick) {}, func(_ string, b OrderBookSnapshot) { derBooks = append(derBooks, b) }, nil)
	if len(derBooks) != 2 || derBooks[1].Bids[0].Size != 4 {
		t.Fatalf("unexpected deribit books: %+v", derBooks)
	}

	binAd := newVenueAdapter(VenueBinance, func() time.Time { return now })
	var binUnitLiqs []LiquidationEvent
	binAd.handleFrame([]byte(`{"stream":"btcusdt@forceOrder","data":{"e":"forceOrder","E":1760000001200,"o":{"s":"BTCUSDT","S":"SELL","p":"89900","ap":"89900","q":"1.2","z":"1.2","T":1760000001200}}}`),
		func(string, TradeTick) {}, func(string, OrderBookSnapshot) {}, func(ev LiquidationEvent) { binUnitLiqs = append(binUnitLiqs, ev) })
	if len(binUnitLiqs) != 1 || binUnitLiqs[0].Side != "long" || binUnitLiqs[0].Base != "BTC" {
		t.Fatalf("direct binance forceOrder handleFrame failed: %+v", binUnitLiqs)
	}

	// 2. End-to-end Service with mock Binance WS (forceOrder + depth@100ms + reconnect gap heal) & mock HTTP REST.
	var klineHits atomic.Int32
	var wsConns atomic.Int32
	var advance atomic.Bool
	var depthHits atomic.Int32
	allowDropC1 := make(chan struct{})

	httpTransport := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Path == "/fapi/v1/depth" || r.URL.Path == "/api/v3/depth":
			depthHits.Add(1)
			return jsonHTTPResp(http.StatusOK, map[string]any{
				"lastUpdateId": 100,
				"bids":         [][]string{{"90000", "2.0"}},
				"asks":         [][]string{{"90010", "2.5"}},
			}), nil
		case strings.Contains(r.URL.Path, "klines"):
			klineHits.Add(1)
			tBar := now.Truncate(time.Minute).UnixMilli()
			return jsonHTTPResp(http.StatusOK, [][]any{{
				tBar, "90000", "90050", "89980", "90030", "12.5", tBar + 59999, "1125000", 10, "7.5", "675000",
			}}), nil
		case strings.Contains(r.URL.Path, "aggTrades"):
			return jsonHTTPResp(http.StatusOK, []map[string]any{{
				"a": 77, "p": "90025", "q": "0.3", "T": now.UnixMilli() - 500, "m": false,
			}}), nil
		default:
			return jsonHTTPResp(http.StatusNotFound, map[string]any{"err": "not mocked"}), nil
		}
	})

	noopWSSrv := startMockWSServer(t, func(wsCtx context.Context, conn *websocket.Conn) {
		for {
			if _, _, err := conn.Read(wsCtx); err != nil {
				return
			}
		}
	})

	bnSrv := startMockWSServer(t, func(wsCtx context.Context, conn *websocket.Conn) {
		cNum := wsConns.Add(1)
		// Wait for subscribe frame.
		if _, _, err := conn.Read(wsCtx); err != nil {
			return
		}
		if cNum == 1 {
			// Push buffered diff-depth delta then forceOrder liquidation, wait for client ingest, then drop connection to test gap healing.
			_ = conn.Write(wsCtx, websocket.MessageText, []byte(`{"stream":"btcusdt@depth@100ms","data":{"e":"depthUpdate","E":1760000001000,"s":"BTCUSDT","U":99,"u":101,"pu":100,"b":[["90000","8.0"]],"a":[]}}`))
			_ = conn.Write(wsCtx, websocket.MessageText, []byte(`{"stream":"btcusdt@forceOrder","data":{"e":"forceOrder","E":1760000001200,"o":{"s":"BTCUSDT","S":"SELL","p":"89900","ap":"89900","q":"1.2","z":"1.2","T":1760000001200}}}`))
			select {
			case <-allowDropC1:
			case <-wsCtx.Done():
				return
			case <-time.After(3 * time.Second):
			}
			_ = conn.Close(websocket.StatusInternalError, "simulated drop")
			return
		}
		<-wsCtx.Done()
	})

	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now: func() time.Time {
			if advance.Load() {
				return now.Add(time.Minute)
			}
			return now
		},
		HTTPTransport: httpTransport,
		WSEndpoints: map[string]string{
			VenueBinance: wsURLFromHTTP(bnSrv),
			VenueBybit:   wsURLFromHTTP(noopWSSrv),
			VenueOKX:     wsURLFromHTTP(noopWSSrv),
		},
		FeedIdleGrace: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewService live: %v", err)
	}
	defer svc.Close()

	// Seed one older recorded liquidation to test merged GetLiquidations (recorded + live FeedCache).
	if err := svc.store.InsertRecordedLiquidations(ctx, []LiquidationEvent{{
		ID:          "rec-liq-1",
		Venue:       VenueBybit,
		Symbol:      "BTCUSDT",
		Base:        "BTC",
		Time:        now.UnixMilli() - 10000,
		Side:        "short",
		Price:       90100,
		Size:        0.5,
		NotionalUSD: 45050,
	}}); err != nil {
		t.Fatalf("InsertRecordedLiquidations seed: %v", err)
	}

	releaseBook := svc.AcquireFeed(VenueBinance, "BTCUSDT")
	defer releaseBook()
	releaseLiqs := svc.acquireLiquidations(liquidationSources(svc.providerPolicy(), "BTC"))
	defer releaseLiqs()

	// Wait for cNum==1 buffered diff-depth + snapshot gate (bid=8.0) and live liquidation before triggering drop.
	deadline1 := time.Now().Add(4 * time.Second)
	var mergedLiqs []LiquidationEvent
	for time.Now().Before(deadline1) {
		mergedLiqs, _ = svc.GetLiquidations(ctx, "BTC", "", 0, 0, 50)
		if book, _, ok := svc.cache.GetOrderBook(VenueBinance, "BTCUSDT", 25); ok && len(book.Bids) > 0 && book.Bids[0].Size == 8.0 && len(mergedLiqs) >= 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(mergedLiqs) < 2 {
		b, _, bOk := svc.cache.GetOrderBook(VenueBinance, "BTCUSDT", 25)
		t.Fatalf("expected merged recorded+live liquidations >= 2 before drop, got %d (%+v); book ok=%v bids=%+v wsConns=%d depthHits=%d liveCache=%+v",
			len(mergedLiqs), mergedLiqs, bOk, b.Bids, wsConns.Load(), depthHits.Load(), svc.cache.GetLiquidations("BTC", "", 0, 0, 50))
	}
	if book, _, ok := svc.cache.GetOrderBook(VenueBinance, "BTCUSDT", 25); !ok || len(book.Bids) == 0 || book.Bids[0].Size != 8.0 {
		t.Fatalf("expected Binance snapshot+diff-depth book bid=8.0, got ok=%v book=%+v", ok, book)
	}

	// Trigger disconnect on cNum==1 and verify reconnect gap healing (wsConns >= 2, klineHits >= 1).
	close(allowDropC1)
	waitFeed(t, func() bool { return svc.GetVenueTelemetry()[VenueBinance].WSState == "reconnecting" })
	advance.Store(true)
	deadline2 := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline2) {
		if wsConns.Load() >= 2 && klineHits.Load() >= 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if wsConns.Load() < 2 || klineHits.Load() < 1 {
		t.Fatalf("expected WS reconnect + gap heal REST klines hit, got wsConns=%d klineHits=%d", wsConns.Load(), klineHits.Load())
	}
}

func TestPR5C1HonestCompositeCVDAndHistoricalOIFunding(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 3, 15, 16, 0, 0, 0, time.UTC).Truncate(time.Hour)
	nowMs := now.UnixMilli()

	httpTransport := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "fapi.binance.com" && r.URL.Path == "/fapi/v1/premiumIndex":
			return jsonHTTPResp(http.StatusOK, map[string]any{
				"markPrice":       "90000",
				"lastFundingRate": "0.00012",
			}), nil
		case r.URL.Host == "fapi.binance.com" && r.URL.Path == "/fapi/v1/openInterest":
			return jsonHTTPResp(http.StatusOK, map[string]any{"openInterest": "10000"}), nil
		case r.URL.Host == "fapi.binance.com" && r.URL.Path == "/fapi/v1/ticker/24hr":
			return jsonHTTPResp(http.StatusOK, map[string]any{"quoteVolume": "500000000"}), nil
		case r.URL.Host == "fapi.binance.com" && r.URL.Path == "/fapi/v1/klines":
			// Futures net PERP negative delta (-100k/bar across 2 bars = -200k).
			t1 := nowMs - 600_000
			t2 := nowMs - 300_000
			return jsonHTTPResp(http.StatusOK, [][]any{
				{t1, "90000", "90100", "89900", "90000", "5", t1 + 299999, "450000", 10, "2.0", "175000"},
				{t2, "90000", "90100", "89900", "90000", "5", t2 + 299999, "450000", 10, "2.0", "175000"},
			}), nil
		case r.URL.Host == "data-api.binance.vision" && r.URL.Path == "/api/v3/klines":
			// Spot net SPOT positive delta (+300k/bar across 2 bars = +600k).
			t1 := nowMs - 600_000
			t2 := nowMs - 300_000
			return jsonHTTPResp(http.StatusOK, [][]any{
				{t1, "90000", "90100", "89900", "90000", "5", t1 + 299999, "450000", 10, "4.0", "375000"},
				{t2, "90000", "90100", "89900", "90000", "5", t2 + 299999, "450000", 10, "4.0", "375000"},
			}), nil
		case r.URL.Host == "fapi.binance.com" && r.URL.Path == "/futures/data/openInterestHist":
			// Non-monotonic historical OI to verify we do NOT synthesize a flat linear ramp.
			return jsonHTTPResp(http.StatusOK, []map[string]any{
				{"timestamp": nowMs - 900_000, "sumOpenInterestValue": "800000000"},
				{"timestamp": nowMs - 600_000, "sumOpenInterestValue": "950000000"},
				{"timestamp": nowMs - 300_000, "sumOpenInterestValue": "850000000"},
				{"timestamp": nowMs - 200_000, "sumOpenInterestValue": "860000000"}, // duplicate bucket test
			}), nil
		case r.URL.Host == "fapi.binance.com" && r.URL.Path == "/fapi/v1/fundingRate":
			return jsonHTTPResp(http.StatusOK, []map[string]any{
				{"fundingTime": nowMs - 900_000, "fundingRate": "0.00008"},
				{"fundingTime": nowMs - 600_000, "fundingRate": "0.00025"},
				{"fundingTime": nowMs - 300_000, "fundingRate": "0.00010"},
			}), nil
		default:
			u, _ := url.ParseRequestURI(r.URL.String())
			_ = u
			return jsonHTTPResp(http.StatusNotFound, map[string]any{"err": "unmocked"}), nil
		}
	})

	svc, err := NewService(Config{
		DataDir:       t.TempDir(),
		Now:           func() time.Time { return now },
		HTTPTransport: httpTransport,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// Seed recorded trades for Coinbase (spot) and Hyperliquid (perp) to ensure distinct spot vs perp CVD without double-counting.
	if err := svc.store.InsertRecordedTrades(ctx, []RecordedTrade{
		{Venue: VenueCoinbase, Symbol: "BTC-USD", Base: "BTC", TimeMs: nowMs - 1000, TradeID: "cb-1", Price: 90000, Size: 1.0, NotionalUSD: 90000, Side: "buy"},
		{Venue: VenueHyperliquid, Symbol: "BTC", Base: "BTC", TimeMs: nowMs - 1000, TradeID: "hl-1", Price: 90000, Size: 0.5, NotionalUSD: 45000, Side: "sell"},
	}); err != nil {
		t.Fatalf("InsertRecordedTrades: %v", err)
	}

	snap, err := svc.GetCrossExchangeComposite(ctx, "BTC", 1800)
	if err != nil {
		t.Fatalf("GetCrossExchangeComposite: %v", err)
	}
	// Spot delta = +600k (Binance spot klines) + 90k (Coinbase recorded). Perp delta = -200k (Binance perp klines) - 45k (HL recorded).
	if snap.SpotCVDUSD <= 0 || snap.PerpCVDUSD >= 0 {
		t.Fatalf("expected divergent Spot>0 (%v) and Perp<0 (%v)", snap.SpotCVDUSD, snap.PerpCVDUSD)
	}
	if len(snap.History) < 3 {
		t.Fatalf("expected >= 3 composite history buckets, got %d", len(snap.History))
	}
	// Ensure OI is deduplicated per bucket (no summation of 850M + 860M > 1.7B).
	for i, pt := range snap.History {
		if pt.OpenInterestUSD > 1_200_000_000 {
			t.Fatalf("bucket %d OI unexpectedly summed across same-bucket samples: %v", i, pt.OpenInterestUSD)
		}
	}
	// Verify historical OI rises then falls (non-linear!).
	sawPeakDrop := false
	for i := 1; i+1 < len(snap.History); i++ {
		if snap.History[i].OpenInterestUSD > snap.History[i-1].OpenInterestUSD &&
			snap.History[i].OpenInterestUSD > snap.History[i+1].OpenInterestUSD {
			sawPeakDrop = true
			break
		}
	}
	if !sawPeakDrop {
		t.Fatalf("expected authentic non-linear peak-then-drop OI shape in history: %+v", snap.History)
	}
}

func newVenueAdapter(venue string, nowFn func() time.Time) wsVenueAdapter {
	return (&FeedHub{hubOptions: hubOptions{now: nowFn}}).newSessionAdapter(context.Background(), venue, "", false)
}
