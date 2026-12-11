package worldintel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	defaultOddsVelocityWindow   = 15 * time.Minute
	defaultOddsVelocityMinDelta = 0.10 // >= 10 percentage points in 15m
	defaultBurstWindowRadius    = 2 * time.Minute
	defaultBurstInterval        = 3 * time.Second
	defaultBaselineInterval     = 5 * time.Minute
	pushWSReadLimitBytes        = 512 * 1024
)

// ParseTreeOfAlphaFrame decodes a breaking news JSON frame from wss://news.treeofalpha.com/ws.
func ParseTreeOfAlphaFrame(raw []byte, src SourceConfig, nowMs int64) ([]IntelEvent, error) {
	var msg struct {
		ID      string   `json:"_id"`
		Title   string   `json:"title"`
		Body    string   `json:"body"`
		URL     string   `json:"url"`
		Link    string   `json:"link"`
		Source  string   `json:"source"`
		Coin    string   `json:"coin"`
		Symbols []string `json:"symbols"`
		Time    int64    `json:"time"`
		Info    struct {
			TwitterID string `json:"twitterId"`
		} `json:"info"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return nil, err
	}
	title := StripUntrustedMarkup(msg.Title, 280)
	body := StripUntrustedMarkup(msg.Body, 400)
	if title == "" {
		title = StripUntrustedMarkup(body, 280)
	}
	if title == "" {
		return nil, nil // Ignore heartbeat/ack frames.
	}
	nowSec := nowMs / 1000
	pubSec := nowSec
	if msg.Time > 0 {
		if msg.Time > 1e12 {
			pubSec = msg.Time / 1000
		} else {
			pubSec = msg.Time
		}
		if pubSec > nowSec {
			pubSec = nowSec
		}
	}
	link := msg.URL
	if link == "" {
		link = msg.Link
	}
	safeURL := ValidateEventURL(link)
	tickers := ExtractTickers(title + " " + body)
	if tk := NormalizeTicker(msg.Coin); tk != "" {
		tickers = append(tickers, tk)
	}
	for _, s := range msg.Symbols {
		base := strings.Split(strings.TrimSpace(s), "_")[0]
		base = strings.TrimSuffix(strings.ToUpper(base), "USDT")
		if tk := NormalizeTicker(base); tk != "" {
			tickers = append(tickers, tk)
		}
	}
	tickers = uniqueSortedStrings(filterNoisyTickers(tickers))

	srcName := StripUntrustedMarkup(msg.Source, 60)
	if srcName == "" {
		srcName = src.Name
	}
	idSeed := msg.ID
	if idSeed == "" {
		idSeed = msg.Info.TwitterID
	}
	if idSeed == "" {
		idSeed = safeURL
	}
	reg, cc, lat, lon := InferLocation(title+" "+body, RegionGlobal)
	cat := src.Category
	if cat == "" {
		cat = CategoryCrypto
	}
	return []IntelEvent{{
		ID:           makeEventID(src.ID, idSeed, title),
		SourceID:     src.ID,
		SourceName:   srcName,
		Category:     cat,
		Title:        title,
		Summary:      body,
		URL:          safeURL,
		LinkVerified: safeURL != "",
		Region:       reg,
		CountryCode:  cc,
		Lat:          lat,
		Lon:          lon,
		Tickers:      tickers,
		PublishedAt:  pubSec,
		IngestedAt:   nowSec,
		ReceivedAtMs: nowMs,
		Lane:         LaneFast,
		Catalyst:     DetectCatalyst(title, body, KindTreeOfAlphaWS),
		Untrusted:    true,
	}}, nil
}

// ParseAlpacaNewsFrame decodes a JSON array frame from wss://stream.data.alpaca.markets/v1beta1/news.
func ParseAlpacaNewsFrame(raw []byte, src SourceConfig, nowMs int64) ([]IntelEvent, error) {
	var frames []struct {
		T         string   `json:"T"`
		ID        int64    `json:"id"`
		Headline  string   `json:"headline"`
		Summary   string   `json:"summary"`
		Source    string   `json:"source"`
		URL       string   `json:"url"`
		Symbols   []string `json:"symbols"`
		CreatedAt string   `json:"created_at"`
	}
	if err := json.Unmarshal(raw, &frames); err != nil {
		return nil, err
	}
	nowSec := nowMs / 1000
	out := make([]IntelEvent, 0, len(frames))
	for _, f := range frames {
		if f.T != "n" {
			continue // Skip auth/subscription status frames ("success", "subscription").
		}
		title := StripUntrustedMarkup(f.Headline, 280)
		if title == "" {
			continue
		}
		summary := StripUntrustedMarkup(f.Summary, 400)
		safeURL := ValidateEventURL(f.URL)
		tickers := ExtractTickers(title + " " + summary)
		for _, sym := range f.Symbols {
			if tk := NormalizeTicker(sym); tk != "" {
				tickers = append(tickers, tk)
			}
		}
		tickers = uniqueSortedStrings(filterNoisyTickers(tickers))
		pubAt := parseFlexibleTimestamp(f.CreatedAt, nowSec)
		reg, cc, lat, lon := InferLocation(title+" "+summary, RegionNA)
		srcName := StripUntrustedMarkup(f.Source, 60)
		if srcName == "" {
			srcName = "Benzinga (Alpaca)"
		}
		out = append(out, IntelEvent{
			ID:           makeEventID(src.ID, fmt.Sprintf("alp:%d", f.ID), title),
			SourceID:     src.ID,
			SourceName:   srcName,
			Category:     CategoryEquities,
			Title:        title,
			Summary:      summary,
			URL:          safeURL,
			LinkVerified: safeURL != "",
			Region:       reg,
			CountryCode:  cc,
			Lat:          lat,
			Lon:          lon,
			Tickers:      tickers,
			PublishedAt:  pubAt,
			IngestedAt:   nowSec,
			ReceivedAtMs: nowMs,
			Lane:         LaneFast,
			Catalyst:     DetectCatalyst(title, summary, KindAlpacaNewsWS),
			Untrusted:    true,
		})
	}
	return out, nil
}

// ExtractBlueskyWantedDIDs parses explicit wantedDids query parameters from a Bluesky Jetstream endpoint.
func ExtractBlueskyWantedDIDs(endpoint string) map[string]bool {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return nil
	}
	rawVals := u.Query()["wantedDids"]
	if len(rawVals) == 0 {
		return nil
	}
	out := make(map[string]bool, len(rawVals))
	for _, raw := range rawVals {
		for _, part := range strings.Split(raw, ",") {
			if did := strings.TrimSpace(part); did != "" {
				out[did] = true
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ParseBlueskyJetstreamFrame decodes a commit event from Bluesky Jetstream filtered by wantedDIDs.
// Fails closed when wantedDIDs is empty so an unfiltered global social firehose is never ingested.
func ParseBlueskyJetstreamFrame(raw []byte, src SourceConfig, wantedDIDs map[string]bool, nowMs int64) ([]IntelEvent, error) {
	if len(wantedDIDs) == 0 {
		return nil, nil
	}
	var frame struct {
		DID    string `json:"did"`
		TimeUS int64  `json:"time_us"`
		Kind   string `json:"kind"`
		Commit struct {
			Operation  string `json:"operation"`
			Collection string `json:"collection"`
			RKey       string `json:"rkey"`
			Record     struct {
				Text      string `json:"text"`
				CreatedAt string `json:"createdAt"`
			} `json:"record"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(raw, &frame); err != nil {
		return nil, err
	}
	if frame.Kind != "commit" || frame.Commit.Operation != "create" || frame.Commit.Collection != "app.bsky.feed.post" {
		return nil, nil
	}
	if !wantedDIDs[frame.DID] {
		return nil, nil
	}
	text := StripUntrustedMarkup(frame.Commit.Record.Text, 400)
	if text == "" {
		return nil, nil
	}
	title := StripUntrustedMarkup(text, 240)
	nowSec := nowMs / 1000
	pubAt := parseFlexibleTimestamp(frame.Commit.Record.CreatedAt, nowSec)
	if frame.TimeUS > 0 && pubAt == nowSec {
		sec := frame.TimeUS / 1_000_000
		if sec > 0 && sec <= nowSec {
			pubAt = sec
		}
	}
	permalink := fmt.Sprintf("https://bsky.app/profile/%s/post/%s", frame.DID, frame.Commit.RKey)
	reg, cc, lat, lon := InferLocation(text, RegionGlobal)
	return []IntelEvent{{
		ID:           makeEventID(src.ID, frame.DID+":"+frame.Commit.RKey, title),
		SourceID:     src.ID,
		SourceName:   src.Name,
		Category:     src.Category,
		Title:        title,
		Summary:      text,
		URL:          ValidateEventURL(permalink),
		LinkVerified: true,
		Region:       reg,
		CountryCode:  cc,
		Lat:          lat,
		Lon:          lon,
		Tickers:      ExtractTickers(text),
		PublishedAt:  pubAt,
		IngestedAt:   nowSec,
		ReceivedAtMs: nowMs,
		Lane:         LaneFast,
		Catalyst:     DetectCatalyst(title, text, KindBlueskyJetstream),
		Untrusted:    true,
	}}, nil
}

var errNoPolymarketTokens = errors.New("no polymarket CLOB token IDs cached yet")

// PolymarketWSPriceUpdate holds a decoded real-time price tick from Polymarket's CLOB market WS channel.
type PolymarketWSPriceUpdate struct {
	AssetID string
	Price   float64
}

// ParsePolymarketCLOBWSFrame decodes official Polymarket CLOB WS market channel frames
// (last_trade_price, price_change, book; single object or JSON array).
func ParsePolymarketCLOBWSFrame(raw []byte) ([]PolymarketWSPriceUpdate, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("PONG")) || bytes.Equal(trimmed, []byte("PING")) {
		return nil, nil
	}
	var rawMessages []json.RawMessage
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &rawMessages); err != nil {
			return nil, err
		}
	case '{':
		rawMessages = []json.RawMessage{trimmed}
	default:
		return nil, nil
	}

	type clobLevel struct {
		Price string `json:"price"`
	}
	type clobPriceChange struct {
		AssetID string `json:"asset_id"`
		Price   string `json:"price"`
		BestBid string `json:"best_bid"`
		BestAsk string `json:"best_ask"`
	}
	type clobFrame struct {
		EventType    string            `json:"event_type"`
		AssetID      string            `json:"asset_id"`
		Price        string            `json:"price"`
		BestBid      string            `json:"best_bid"`
		BestAsk      string            `json:"best_ask"`
		PriceChanges []clobPriceChange `json:"price_changes"`
		Bids         []clobLevel       `json:"bids"`
		Asks         []clobLevel       `json:"asks"`
	}

	parsePx := func(s string) float64 {
		v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v >= 1 {
			return 0
		}
		return v
	}

	out := make([]PolymarketWSPriceUpdate, 0, len(rawMessages))
	idxByAsset := make(map[string]int, len(rawMessages))
	recordUpdate := func(aid string, px float64) {
		if idx, exists := idxByAsset[aid]; exists {
			out[idx].Price = px
			return
		}
		idxByAsset[aid] = len(out)
		out = append(out, PolymarketWSPriceUpdate{AssetID: aid, Price: px})
	}
	for _, rm := range rawMessages {
		var f clobFrame
		if err := json.Unmarshal(rm, &f); err != nil {
			continue
		}
		if len(f.PriceChanges) > 0 {
			for _, pc := range f.PriceChanges {
				aid := strings.TrimSpace(pc.AssetID)
				if aid == "" {
					continue
				}
				bid, ask := parsePx(pc.BestBid), parsePx(pc.BestAsk)
				px := 0.0
				if bid > 0 && ask > 0 {
					px = (bid + ask) / 2
				} else {
					px = parsePx(pc.Price)
				}
				if px > 0 {
					recordUpdate(aid, px)
				}
			}
			continue
		}
		aid := strings.TrimSpace(f.AssetID)
		if aid == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(f.EventType)) {
		case "last_trade_price", "price_change", "":
			bid, ask := parsePx(f.BestBid), parsePx(f.BestAsk)
			px := 0.0
			if bid > 0 && ask > 0 {
				px = (bid + ask) / 2
			} else {
				px = parsePx(f.Price)
			}
			if px > 0 {
				recordUpdate(aid, px)
			}
		case "book":
			var bestBid, bestAsk float64
			for _, b := range f.Bids {
				if v := parsePx(b.Price); v > bestBid {
					bestBid = v
				}
			}
			for _, a := range f.Asks {
				if v := parsePx(a.Price); v > 0 && (bestAsk == 0 || v < bestAsk) {
					bestAsk = v
				}
			}
			px := 0.0
			if bestBid > 0 && bestAsk > 0 {
				px = (bestBid + bestAsk) / 2
			} else if bestBid > 0 {
				px = bestBid
			} else if bestAsk > 0 {
				px = bestAsk
			}
			if px > 0 {
				recordUpdate(aid, px)
			}
		}
	}
	return out, nil
}

type oddsObservation struct {
	prob float64
	tsMs int64
}

// OddsVelocityTracker monitors Polymarket/Kalshi probability updates and emits fast-lane
// synthetic shift events when |Δprob| >= threshold within the sliding window (default 10% in 15m).
type OddsVelocityTracker struct {
	mu          sync.Mutex
	window      time.Duration
	minDelta    float64
	history     map[string][]oddsObservation
	cooldown    map[string]int64
	lastPruneMs int64
}

// NewOddsVelocityTracker constructs a bounded odds-jump detector.
func NewOddsVelocityTracker(window time.Duration, minDelta float64) *OddsVelocityTracker {
	if window <= 0 {
		window = defaultOddsVelocityWindow
	}
	if minDelta <= 0 {
		minDelta = defaultOddsVelocityMinDelta
	}
	return &OddsVelocityTracker{
		window:   window,
		minDelta: minDelta,
		history:  make(map[string][]oddsObservation),
		cooldown: make(map[string]int64),
	}
}

// Observe records a prediction market quote and returns a fast-lane IntelEvent if a sharp jump occurred.
func (t *OddsVelocityTracker) Observe(m PredictionMarket, nowMs int64) (*IntelEvent, bool) {
	if m.ID == "" || m.YesProb < 0 || m.YesProb > 1 {
		return nil, false
	}
	if IsNoisySportsOrMicroMarket(m.Question, m.Slug, m.Category) {
		return nil, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	if (len(t.history) > 256 || nowMs-t.lastPruneMs >= 5*60_000) && nowMs > 0 {
		t.pruneStaleLocked(nowMs)
	}

	cutoff := nowMs - t.window.Milliseconds()
	hist := t.history[m.ID]
	keep := hist[:0]
	for _, obs := range hist {
		if obs.tsMs >= cutoff {
			keep = append(keep, obs)
		}
	}
	keep = append(keep, oddsObservation{prob: m.YesProb, tsMs: nowMs})
	if len(keep) > 64 {
		keep = keep[len(keep)-64:]
	}
	t.history[m.ID] = keep

	if len(keep) < 2 {
		return nil, false
	}
	baseline := keep[0].prob
	delta := m.YesProb - baseline
	if math.Abs(delta) < t.minDelta {
		return nil, false
	}
	if lastFired, ok := t.cooldown[m.ID]; ok && nowMs-lastFired < t.window.Milliseconds() {
		return nil, false
	}
	t.cooldown[m.ID] = nowMs

	dir := "surges"
	sent := "bullish"
	if delta < 0 {
		dir = "drops"
		sent = "bearish"
	}
	nowSec := nowMs / 1000
	title := fmt.Sprintf("[%s Odds Shift %+.1f%%] %s (%s %.0f%% -> %.0f%%)",
		strings.ToUpper(m.Venue), delta*100, StripUntrustedMarkup(m.Question, 180), dir, baseline*100, m.YesProb*100)
	ev := &IntelEvent{
		ID:           makeEventID("odds-velocity", m.ID+":"+fmt.Sprintf("%d", nowMs/60_000), title),
		SourceID:     m.Venue + "-ws",
		SourceName:   strings.ToUpper(m.Venue) + " Odds Velocity",
		Category:     CategoryPrediction,
		Title:        title,
		Summary:      fmt.Sprintf("Implied YES odds moved %+.1f%% in <=%dm (Vol 24h $%.0f)", delta*100, int(t.window.Minutes()), m.Volume24h),
		URL:          ValidateEventURL(m.URL),
		LinkVerified: true,
		Region:       m.Region,
		Lat:          m.Lat,
		Lon:          m.Lon,
		Tickers:      m.Tickers,
		PublishedAt:  nowSec,
		IngestedAt:   nowSec,
		ReceivedAtMs: nowMs,
		Lane:         LaneFast,
		Catalyst:     CatalystPolicy,
		Urgency:      0.86,
		Sentiment:    sent,
		Verified:     true,
		Untrusted:    true,
	}
	return ev, true
}

func (t *OddsVelocityTracker) pruneStaleLocked(nowMs int64) int {
	t.lastPruneMs = nowMs
	maxAgeMs := max(t.window.Milliseconds()*2, int64(time.Hour/time.Millisecond))
	staleCutoff := nowMs - maxAgeMs
	evicted := 0
	for id, hist := range t.history {
		if len(hist) == 0 || hist[len(hist)-1].tsMs < staleCutoff {
			delete(t.history, id)
			evicted++
		}
	}
	for id, ts := range t.cooldown {
		if ts < staleCutoff {
			delete(t.cooldown, id)
		}
	}
	return evicted
}

// PruneStale evicts closed or inactive market histories and expired cooldown entries.
func (t *OddsVelocityTracker) PruneStale(nowMs int64) int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pruneStaleLocked(nowMs)
}

// EvictMarket removes state for a closed/resolved prediction market immediately.
func (t *OddsVelocityTracker) EvictMarket(marketID string) {
	if t == nil || marketID == "" {
		return
	}
	t.mu.Lock()
	delete(t.history, marketID)
	delete(t.cooldown, marketID)
	t.mu.Unlock()
}

// TrackedMarkets returns the number of active markets retained in memory.
func (t *OddsVelocityTracker) TrackedMarkets() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.history)
}

// NextCentralBankPollInterval returns 3s burst polling inside ±2m of any scheduled high-impact
// macro release timestamp (Unix seconds), otherwise 5m baseline polling.
func NextCentralBankPollInterval(now time.Time, scheduledReleaseUnix []int64) time.Duration {
	nowSec := now.UTC().Unix()
	radius := int64(defaultBurstWindowRadius.Seconds())
	for _, ts := range scheduledReleaseUnix {
		if ts <= 0 {
			continue
		}
		diff := nowSec - ts
		if diff < 0 {
			diff = -diff
		}
		if diff <= radius {
			return defaultBurstInterval
		}
	}
	return defaultBaselineInterval
}

// PushFrameReader abstracts a single persistent WebSocket or push stream connection for deterministic testing.
type PushFrameReader interface {
	ReadFrame(ctx context.Context) ([]byte, error)
	Close() error
}

// PushDialer opens a persistent stream for a push-enabled SourceConfig.
type PushDialer func(ctx context.Context, src SourceConfig) (PushFrameReader, error)

type wsConnReader struct {
	conn     *websocket.Conn
	stopPing context.CancelFunc
}

func (r *wsConnReader) ReadFrame(ctx context.Context) ([]byte, error) {
	_, data, err := r.conn.Read(ctx)
	return data, err
}

func (r *wsConnReader) Close() error {
	if r.stopPing != nil {
		r.stopPing()
	}
	return r.conn.Close(websocket.StatusNormalClosure, "shutdown")
}

// PushEngine runs reconnectable fast-lane WebSocket listeners (Tree of Alpha, Alpaca News, Bluesky Jetstream)
// and funnels parsed events straight into Service's 3-layer ingest + clustering pipeline.
type PushEngine struct {
	svc        *Service
	dialer     PushDialer
	wantedDIDs map[string]bool

	mu      sync.Mutex
	parent  context.Context
	cancel  context.CancelFunc
	active  map[string]context.CancelFunc
	wg      sync.WaitGroup
	running bool
}

// NewPushEngine attaches a two-lane push runner to a WorldIntel Service.
func NewPushEngine(svc *Service, dialer PushDialer, wantedDIDs []string) *PushEngine {
	dids := make(map[string]bool, len(wantedDIDs))
	for _, d := range wantedDIDs {
		if trimmed := strings.TrimSpace(d); trimmed != "" {
			dids[trimmed] = true
		}
	}
	if dialer == nil {
		dialer = defaultWSPushDialer(svc)
	}
	return &PushEngine{
		svc:        svc,
		dialer:     dialer,
		wantedDIDs: dids,
		active:     make(map[string]context.CancelFunc),
	}
}

func defaultWSPushDialer(svc *Service) PushDialer {
	return func(ctx context.Context, src SourceConfig) (PushFrameReader, error) {
		if _, err := ValidateSourceEndpoint(src.Endpoint, src.Kind, src.AllowLocalhost); err != nil {
			return nil, err
		}
		if src.Kind == KindBlueskyJetstream && len(ExtractBlueskyWantedDIDs(src.Endpoint)) == 0 {
			return nil, fmt.Errorf("%w: bluesky-jetstream requires wantedDids", ErrBYOKNotConfigured)
		}
		var alpacaKey, alpacaSecret string
		if src.Kind == KindAlpacaNewsWS {
			if svc == nil || svc.byokCreds == nil {
				return nil, fmt.Errorf("%w: alpaca", ErrBYOKNotConfigured)
			}
			var ok bool
			alpacaKey, alpacaSecret, ok = svc.byokCreds("alpaca")
			if !ok || strings.TrimSpace(alpacaKey) == "" || strings.TrimSpace(alpacaSecret) == "" {
				return nil, fmt.Errorf("%w: alpaca", ErrBYOKNotConfigured)
			}
		}
		var polyTokenIDs []string
		if src.Kind == KindPolymarketWS {
			if svc != nil {
				// Subscribe to top 20 curated non-sports / non-HFT-noise Polymarket tokens.
				polyTokenIDs = svc.ActivePolymarketTokenIDs(ctx, 20)
			}
			if len(polyTokenIDs) == 0 {
				return nil, errNoPolymarketTokens
			}
		}
		httpCli := svc.publicClient
		if httpCli == nil {
			httpCli = newHTTPClient(svc.httpTransport, src.Kind, false)
		}
		conn, _, err := websocket.Dial(ctx, src.Endpoint, &websocket.DialOptions{
			HTTPClient: httpCli,
			HTTPHeader: http.Header{"User-Agent": []string{"fased-worldintel/1.0"}},
		})
		if err != nil {
			return nil, err
		}
		conn.SetReadLimit(pushWSReadLimitBytes)
		if src.Kind == KindAlpacaNewsWS {
			authMsg, _ := json.Marshal(map[string]string{
				"action": "auth",
				"key":    strings.TrimSpace(alpacaKey),
				"secret": strings.TrimSpace(alpacaSecret),
			})
			if wErr := conn.Write(ctx, websocket.MessageText, authMsg); wErr != nil {
				_ = conn.Close(websocket.StatusInternalError, "auth write failed")
				return nil, wErr
			}
			subMsg, _ := json.Marshal(map[string]any{
				"action": "subscribe",
				"news":   []string{"*"},
			})
			if wErr := conn.Write(ctx, websocket.MessageText, subMsg); wErr != nil {
				_ = conn.Close(websocket.StatusInternalError, "subscribe write failed")
				return nil, wErr
			}
		} else if src.Kind == KindPolymarketWS {
			subMsg, _ := json.Marshal(map[string]any{
				"assets_ids": polyTokenIDs,
				"type":       "market",
			})
			if wErr := conn.Write(ctx, websocket.MessageText, subMsg); wErr != nil {
				_ = conn.Close(websocket.StatusInternalError, "polymarket subscribe write failed")
				return nil, wErr
			}
			pingCtx, stopPing := context.WithCancel(context.Background())
			go func() {
				t := time.NewTicker(15 * time.Second)
				defer t.Stop()
				for {
					select {
					case <-pingCtx.Done():
						return
					case <-t.C:
						wCtx, cancel := context.WithTimeout(pingCtx, 3*time.Second)
						wErr := conn.Write(wCtx, websocket.MessageText, []byte("PING"))
						cancel()
						if wErr != nil {
							return
						}
					}
				}
			}()
			return &wsConnReader{conn: conn, stopPing: stopPing}, nil
		}
		return &wsConnReader{conn: conn}, nil
	}
}

// Start launches one goroutine per enabled push-stream source. Safe in FixtureMode (no-op unless custom dialer injected).
func (e *PushEngine) Start(parent context.Context, sources []SourceConfig) error {
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return errors.New("push engine already running")
	}
	ctx, cancel := context.WithCancel(parent)
	e.parent = ctx
	e.cancel = cancel
	e.running = true
	if e.active == nil {
		e.active = make(map[string]context.CancelFunc)
	}
	e.mu.Unlock()
	e.SyncSources(ctx, sources)
	return nil
}

// SyncSources hot-reloads active WebSocket streams: starts newly enabled WS sources and stops disabled ones.
func (e *PushEngine) SyncSources(parent context.Context, sources []SourceConfig) {
	e.mu.Lock()
	if !e.running {
		ctx, cancel := context.WithCancel(parent)
		e.parent = ctx
		e.cancel = cancel
		e.running = true
	}
	if e.active == nil {
		e.active = make(map[string]context.CancelFunc)
	}
	baseCtx := e.parent

	desired := make(map[string]SourceConfig)
	for _, src := range sources {
		if src.Enabled && wsSourceKinds[src.Kind] {
			desired[src.ID] = src
		}
	}
	// Stop streams that were disabled or removed.
	for id, stopFn := range e.active {
		if _, ok := desired[id]; !ok {
			stopFn()
			delete(e.active, id)
		}
	}
	// Launch newly enabled streams.
	for id, src := range desired {
		if _, exists := e.active[id]; exists {
			continue
		}
		srcCtx, srcCancel := context.WithCancel(baseCtx)
		e.active[id] = srcCancel
		sCopy := src
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			e.runSourceLoop(srcCtx, sCopy)
		}()
	}
	e.mu.Unlock()
}

// ActiveStreamCount reports how many fast-lane WebSocket listeners are currently active.
func (e *PushEngine) ActiveStreamCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.active)
}

// Stop cancels all push goroutines and waits deterministically for clean shutdown.
func (e *PushEngine) Stop() {
	e.mu.Lock()
	if !e.running {
		e.mu.Unlock()
		return
	}
	cancel := e.cancel
	e.running = false
	e.cancel = nil
	e.parent = nil
	for id, stopFn := range e.active {
		stopFn()
		delete(e.active, id)
	}
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	e.wg.Wait()
	if e.svc != nil {
		_ = e.svc.FlushPendingPolymarketQuotes(context.Background())
	}
}

func (e *PushEngine) runSourceLoop(ctx context.Context, src SourceConfig) {
	backoff := 250 * time.Millisecond
	for {
		if ctx.Err() != nil {
			return
		}
		dialCtx, cancelDial := context.WithTimeout(ctx, 8*time.Second)
		reader, err := e.dialer(dialCtx, src)
		cancelDial()
		if err != nil {
			wait := backoff
			if errors.Is(err, ErrBYOKNotConfigured) {
				wait = 5 * time.Minute
			} else if errors.Is(err, errNoPolymarketTokens) {
				wait = 15 * time.Second
			}
			if !sleepWithContext(ctx, wait) {
				return
			}
			if !errors.Is(err, ErrBYOKNotConfigured) && !errors.Is(err, errNoPolymarketTokens) {
				backoff *= 2
				if backoff > 30*time.Second {
					backoff = 30 * time.Second
				}
			}
			continue
		}
		backoff = 250 * time.Millisecond

		connectedAtMs := e.svc.now().UTC().UnixMilli()
		for {
			frame, rErr := reader.ReadFrame(ctx)
			if rErr != nil {
				_ = reader.Close()
				if src.Kind == KindPolymarketWS {
					_ = e.svc.FlushPendingPolymarketQuotes(context.Background())
				}
				break
			}
			nowMs := e.svc.now().UTC().UnixMilli()
			if src.Kind == KindPolymarketWS {
				// After initial 2s snapshot warmup, skip heavy full-depth "book" dumps while continuing
				// to process lightweight last_trade_price and price_change frames (which carry best_bid/best_ask).
				if nowMs-connectedAtMs > 2000 && bytes.Contains(frame, []byte(`"event_type":"book"`)) && !bytes.Contains(frame, []byte(`"price_change"`)) && !bytes.Contains(frame, []byte(`"last_trade_price"`)) {
					continue
				}
				if updates, pErr := ParsePolymarketCLOBWSFrame(frame); pErr == nil && len(updates) > 0 {
					_, _ = e.svc.IngestPolymarketWSUpdates(ctx, updates, nowMs)
				}
				continue
			}
			var evs []IntelEvent
			var pErr error
			switch src.Kind {
			case KindTreeOfAlphaWS:
				evs, pErr = ParseTreeOfAlphaFrame(frame, src, nowMs)
			case KindAlpacaNewsWS:
				evs, pErr = ParseAlpacaNewsFrame(frame, src, nowMs)
			case KindBlueskyJetstream:
				dids := e.wantedDIDs
				if epDIDs := ExtractBlueskyWantedDIDs(src.Endpoint); len(epDIDs) > 0 {
					merged := make(map[string]bool, len(dids)+len(epDIDs))
					for k, v := range dids {
						merged[k] = v
					}
					for k, v := range epDIDs {
						merged[k] = v
					}
					dids = merged
				}
				evs, pErr = ParseBlueskyJetstreamFrame(frame, src, dids, nowMs)
			}
			if pErr == nil && len(evs) > 0 {
				_, _ = e.svc.IngestFastLaneEvents(ctx, src, evs, nowMs)
			}
		}
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
