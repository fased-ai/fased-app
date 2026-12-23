package workflows

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

type observationSink interface {
	HasActiveEventTasks(context.Context) bool
	Observe(context.Context, tasks.Observation) int
}

// An observation before attachment or across a delivery gap is not a
// complete trigger. Never replay historical chart data into an action.
func acceptTaskObservation(last *uint64, seq uint64, gap bool, stamp, since, now int64) bool {
	expected := *last + 1
	if seq > *last {
		*last = seq
	}
	if stamp >= 1e12 {
		stamp /= 1000
	}
	return !gap && seq == expected && stamp >= since && stamp <= now
}

// Market clocks are independent across venues and instruments. Keep only
// the last observed time for a stream, not the entire history of ticks.
type bridgeClock map[string]int64

func (c bridgeClock) ordered(key string, stamp int64) bool {
	if stamp <= 0 {
		return false
	}
	if stamp < 1e12 {
		stamp *= 1000
	}
	if stamp < c[key] {
		return false
	}
	c[key] = stamp
	return true
}

func (c bridgeClock) market(bridgeCtx context.Context, eng observationSink, ev marketdata.Event) {
	rawType := strings.ToLower(strings.TrimSpace(ev.Type))
	if rawType == "" {
		return
	}
	if ev.Symbol == "" || !c.ordered(strings.Join([]string{ev.Venue, ev.Symbol, rawType, ev.Interval, ev.Style}, "\x00"), ev.Timestamp) {
		return
	}
	topic := "market." + rawType
	evMap := map[string]any{
		"type":      ev.Type,
		"venue":     ev.Venue,
		"symbol":    ev.Symbol,
		"interval":  ev.Interval,
		"timestamp": ev.Timestamp,
	}
	if ev.Payload != nil && (rawType == "liquidation" || rawType == "funding_spike" || rawType == "composite") {
		if pb, pErr := json.Marshal(ev.Payload); pErr == nil && len(pb) <= 2048 {
			evMap["payload"] = json.RawMessage(pb)
		}
	}
	if b, err := json.Marshal(evMap); err == nil {
		// Distinct trades may have the same millisecond. Include the source
		// payload in identity without expanding the public task payload.
		observation, err := json.Marshal(ev)
		if err != nil {
			return
		}
		event := tasks.Observation{Topic: topic, Payload: b, Source: fmt.Sprintf("market:%x", sha256.Sum256(observation)), Timestamp: ev.Timestamp}
		eng.Observe(bridgeCtx, event)
		if rawType != "tick" {
			event.Topic = "market.tick"
			eng.Observe(bridgeCtx, event)
		}
	}
}
func (c bridgeClock) intel(bridgeCtx context.Context, eng observationSink, ev worldintel.StreamEvent) {
	clockKey := ev.Type
	if ev.Event != nil {
		clockKey += ":" + ev.Event.SourceID
	} else if ev.Prediction != nil {
		clockKey += ":" + ev.Prediction.Venue
	}
	if !c.ordered(clockKey, ev.Timestamp) {
		return
	}
	emit := func(topic string, body []byte) {
		eng.Observe(bridgeCtx, tasks.Observation{Topic: topic, Payload: body, Source: fmt.Sprintf("intel:%x", sha256.Sum256(body)), Timestamp: ev.Timestamp})
	}
	if (ev.Event != nil && ev.Event.IsHistorical) || (ev.Story != nil && ev.Story.IsHistorical) {
		return
	}
	if ev.Type == "odds_shift" && ev.Prediction != nil && ev.Prediction.ID != "" {
		if b, err := json.Marshal(map[string]any{
			"id":       ev.Prediction.ID,
			"marketId": ev.Prediction.ID,
			"venue":    ev.Prediction.Venue,
			"slug":     ev.Prediction.Slug,
			"title":    ev.Prediction.Question,
			"yesProb":  ev.Prediction.YesProb,
			"noProb":   ev.Prediction.NoProb,
			"deltaPct": ev.Prediction.Change24h,
		}); err == nil {
			emit("prediction.odds_shift", b)
			emit("world.prediction", b)
		}
	} else if ev.Story != nil && ev.Story.StoryID != "" && (ev.Lane == worldintel.LaneFast || ev.Story.Importance >= 65) {
		if b, err := json.Marshal(map[string]any{
			"storyId":      ev.Story.StoryID,
			"title":        ev.Story.Title,
			"category":     ev.Story.Category,
			"catalyst":     ev.Story.Catalyst,
			"importance":   ev.Story.Importance,
			"credibility":  ev.Story.Credibility,
			"sentiment":    ev.Story.Sentiment,
			"tickers":      ev.Story.Tickers,
			"lane":         ev.Story.Lane,
			"receivedAtMs": ev.Story.ReceivedAtMs,
		}); err == nil {
			emit("news.fast", b)
		}
	}
	if ev.Event != nil && ev.Event.ID != "" && ev.Event.Urgency >= 0.7 {
		if b, err := json.Marshal(map[string]any{
			"id":        ev.Event.ID,
			"sourceId":  ev.Event.SourceID,
			"category":  ev.Event.Category,
			"urgency":   ev.Event.Urgency,
			"sentiment": ev.Event.Sentiment,
			"tickers":   ev.Event.Tickers,
		}); err == nil {
			emit("world.urgent", b)
		}
	} else if ev.Prediction != nil && ev.Prediction.ID != "" && ev.Type != "odds_shift" {
		if b, err := json.Marshal(map[string]any{
			"id":    ev.Prediction.ID,
			"venue": ev.Prediction.Venue,
			"slug":  ev.Prediction.Slug,
		}); err == nil {
			emit("world.prediction", b)
		}
	}
}

// Sources owns subscriptions and ordering for one event loop. The host
// supplies loaded services only. Replacing a source resets its own clock.
type Sources struct {
	Market                <-chan marketdata.Event
	Intel                 <-chan worldintel.StreamEvent
	market                *marketdata.Service
	intel                 *worldintel.Service
	marketFeed, intelFeed feed
	closed                bool
}
type feed struct {
	close func()
	since int64
	seq   uint64
	clock bridgeClock
}

func (f *feed) reset(now int64) {
	if f.close != nil {
		f.close()
	}
	*f = feed{since: now, clock: bridgeClock{}}
}
func (f *Sources) Close() { f.Attach(nil, nil, 0); f.closed = true }

func (f *Sources) Attach(md *marketdata.Service, wi *worldintel.Service, now int64) {
	if f.closed {
		return
	}
	if md != f.market {
		f.marketFeed.reset(now)
		f.market, f.Market = md, nil
		if md != nil {
			f.Market, f.marketFeed.close = md.SubscribeMulti([]marketdata.Filter{
				{Type: "candle"}, {Type: "trade"}, {Type: "drawing"},
				{Type: "liquidation"}, {Type: "funding_spike"}, {Type: "composite"},
			})
		}
	}
	if wi != f.intel {
		f.intelFeed.reset(now)
		f.intel, f.Intel = wi, nil
		if wi != nil {
			f.Intel, f.intelFeed.close = wi.Subscribe(worldintel.StreamFilter{})
		}
	}
}

// A closed channel stays disabled until the host replaces that service.
func (f *Sources) OnMarket(ctx context.Context, eng observationSink, current *marketdata.Service, ev marketdata.Event, ok bool, now int64) {
	if f.closed || ctx.Err() != nil {
		return
	}
	if current != f.market {
		f.Attach(current, f.intel, now)
		return
	}
	if !ok {
		f.Market = nil
		return
	}
	if f.Market == nil || eng == nil {
		return
	}
	m := &f.marketFeed
	if acceptTaskObservation(&m.seq, ev.Delivery, ev.Gap, ev.Timestamp, m.since, now) && eng.HasActiveEventTasks(ctx) {
		m.clock.market(ctx, eng, ev)
	}
}
func (f *Sources) OnIntel(ctx context.Context, eng observationSink, current *worldintel.Service, ev worldintel.StreamEvent, ok bool, now int64) {
	if f.closed || ctx.Err() != nil {
		return
	}
	if current != f.intel {
		f.Attach(f.market, current, now)
		return
	}
	if !ok {
		f.Intel = nil
		return
	}
	if f.Intel == nil || eng == nil {
		return
	}
	i := &f.intelFeed
	if acceptTaskObservation(&i.seq, ev.Delivery, ev.Gap, ev.Timestamp, i.since, now) && eng.HasActiveEventTasks(ctx) {
		i.clock.intel(ctx, eng, ev)
	}
}
