package wenmining

import (
	"slices"
	"strings"
	"time"
)

const defaultNewsShockTTL = 20 * time.Minute

// NewsShockState describes an active high-impact BTC/macro news catalyst guard.
type NewsShockState struct {
	Active     bool   `json:"active"`
	Headline   string `json:"headline"`
	Source     string `json:"source,omitempty"`
	Severity   string `json:"severity"` // high | critical
	Action     string `json:"action"`   // pause | wide | none
	DetectedAt int64  `json:"detectedAt"`
	ExpiresAt  int64  `json:"expiresAt"`
}

// NewsShockInput captures an explicit or observed news catalyst signal.
type NewsShockInput struct {
	Cluster  string // optional target cluster; defaults to "all"
	Headline string
	Source   string
	Severity string // high | critical
	Action   string // pause | wide
	TTL      time.Duration
}

// ObserveNewsEvent evaluates a normalized World Intel event and activates a bounded
// NewsShockState when a high-urgency BTC/macro catalyst occurs.
func (e *Engine) ObserveNewsEvent(title, source, category string, urgency float64, tickers []string) *NewsShockState {
	cleanTitle := strings.TrimSpace(title)
	if cleanTitle == "" || urgency < 0.80 {
		return nil
	}
	lowerTitle := strings.ToLower(cleanTitle)
	cat := strings.ToLower(strings.TrimSpace(category))

	hasBTC := slices.ContainsFunc(tickers, func(tk string) bool {
		u := strings.ToUpper(strings.TrimSpace(tk))
		return u == "BTC" || u == "BITCOIN" || u == "BTC-USD" || u == "BTC/USD"
	}) || strings.Contains(lowerTitle, "bitcoin") || containsWord(lowerTitle, "btc")

	isMacro := cat == "macro" || cat == "regulation" || cat == "security" ||
		containsWord(lowerTitle, "fomc") || containsWord(lowerTitle, "cpi") ||
		containsWord(lowerTitle, "fed") || containsWord(lowerTitle, "sec") ||
		containsWord(lowerTitle, "etf")

	isShockKeyword := containsWord(lowerTitle, "hack") || containsWord(lowerTitle, "exploit") ||
		containsWord(lowerTitle, "liquidation") || containsWord(lowerTitle, "crash") ||
		containsWord(lowerTitle, "halt") || containsWord(lowerTitle, "emergency") ||
		containsWord(lowerTitle, "fomc") || containsWord(lowerTitle, "cpi") ||
		containsWord(lowerTitle, "etf")

	if !((hasBTC && (isShockKeyword || urgency >= 0.85)) || (isMacro && isShockKeyword && urgency >= 0.90)) {
		return nil
	}

	action := "wide"
	severity := "high"
	if urgency >= 0.90 || containsWord(lowerTitle, "hack") || containsWord(lowerTitle, "exploit") || containsWord(lowerTitle, "halt") || containsWord(lowerTitle, "crash") {
		action = "pause"
		severity = "critical"
	}
	return e.RecordNewsShock(NewsShockInput{
		Headline: cleanTitle,
		Source:   strings.TrimSpace(source),
		Severity: severity,
		Action:   action,
		TTL:      defaultNewsShockTTL,
	})
}

// RecordNewsShock installs a temporary defensive news shock guard and wakes Self-Keeper.
func (e *Engine) RecordNewsShock(in NewsShockInput) *NewsShockState {
	nowSec := e.now().UTC().Unix()
	ttl := in.TTL
	if ttl <= 0 || ttl > 2*time.Hour {
		ttl = defaultNewsShockTTL
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if action != "pause" && action != "wide" {
		action = "pause"
	}
	sev := strings.ToLower(strings.TrimSpace(in.Severity))
	if sev != "critical" {
		sev = "high"
	}
	head := strings.TrimSpace(in.Headline)
	if len(head) > 160 {
		head = head[:160]
	}
	st := &NewsShockState{
		Active:     true,
		Headline:   head,
		Source:     strings.TrimSpace(in.Source),
		Severity:   sev,
		Action:     action,
		DetectedAt: nowSec,
		ExpiresAt:  nowSec + int64(ttl.Seconds()),
	}
	e.newsMu.Lock()
	e.newsShock = st
	e.newsMu.Unlock()

	select {
	case e.keeperWakeCh <- struct{}{}:
	default:
	}
	e.publish(MiningEvent{Event: "news.shock", Cluster: nonEmptyStr(in.Cluster, "all"), Timestamp: nowSec})
	cp := *st
	return &cp
}

// ActiveNewsShock returns a copy of the currently active non-expired news shock guard, if any.
func (e *Engine) ActiveNewsShock() *NewsShockState {
	nowSec := e.now().UTC().Unix()
	e.newsMu.Lock()
	defer e.newsMu.Unlock()
	if e.newsShock == nil || !e.newsShock.Active {
		return nil
	}
	if e.newsShock.ExpiresAt > 0 && nowSec >= e.newsShock.ExpiresAt {
		e.newsShock = nil
		return nil
	}
	cp := *e.newsShock
	return &cp
}

// ClearNewsShock cancels an active news shock guard.
func (e *Engine) ClearNewsShock() {
	e.newsMu.Lock()
	e.newsShock = nil
	e.newsMu.Unlock()
}

func containsWord(s, word string) bool {
	for _, f := range strings.FieldsFunc(s, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	}) {
		if f == word {
			return true
		}
	}
	return false
}
