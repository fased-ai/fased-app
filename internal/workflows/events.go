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

// Feed tracks a single attached source. Reattachment resets its sequence
// and rejects data observed before the new subscription.
type Feed struct {
	since int64
	seq   uint64
	clock bridgeClock
}

func NewFeed(since int64) Feed { return Feed{since: since, clock: bridgeClock{}} }

func (f *Feed) Market(ctx context.Context, eng observationSink, ev marketdata.Event, now int64) {
	if acceptTaskObservation(&f.seq, ev.Delivery, ev.Gap, ev.Timestamp, f.since, now) && eng.HasActiveEventTasks(ctx) {
		f.clock.market(ctx, eng, ev)
	}
}
func (f *Feed) Intel(ctx context.Context, eng observationSink, ev worldintel.StreamEvent, now int64) {
	if acceptTaskObservation(&f.seq, ev.Delivery, ev.Gap, ev.Timestamp, f.since, now) && eng.HasActiveEventTasks(ctx) {
		f.clock.intel(ctx, eng, ev)
	}
}
