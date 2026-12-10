package core

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

type newsEventStudyHTTPRequest struct {
	Venue       string                    `json:"venue,omitempty"`
	Symbol      string                    `json:"symbol"`
	Interval    string                    `json:"interval,omitempty"`
	Category    string                    `json:"category,omitempty"`
	Catalyst    string                    `json:"catalyst,omitempty"`
	Ticker      string                    `json:"ticker,omitempty"`
	Limit       int                       `json:"limit,omitempty"`
	SlippageBps float64                   `json:"slippageBps,omitempty"`
	FeeBps      float64                   `json:"feeBps,omitempty"`
	Events      []quantlab.NewsStudyEvent `json:"events,omitempty"`
}

func (s *Store) runNewsEventStudyForCore(ctx context.Context, req newsEventStudyHTTPRequest) (quantlab.NewsEventStudyReport, error) {
	ql, err := s.quantLabService()
	if err != nil {
		return quantlab.NewsEventStudyReport{}, err
	}
	venue := nonEmpty(strings.TrimSpace(req.Venue), marketdata.VenueHyperliquid)
	sym := strings.ToUpper(strings.TrimSpace(nonEmpty(req.Symbol, "BTC")))
	iv := nonEmpty(strings.TrimSpace(req.Interval), "5m")

	events := req.Events
	if len(events) == 0 {
		if wi, wErr := s.worldIntelService(); wErr == nil && wi != nil {
			lim := req.Limit
			if lim <= 0 || lim > 100 {
				lim = 30
			}
			stories, sErr := wi.ListStories(ctx, worldintel.StoryFilter{
				Category: req.Category,
				Catalyst: req.Catalyst,
				Ticker:   req.Ticker,
				Limit:    lim,
			})
			if sErr == nil {
				events = make([]quantlab.NewsStudyEvent, 0, len(stories))
				for _, st := range stories {
					dir := 1
					if strings.EqualFold(st.Sentiment, "bearish") {
						dir = -1
					}
					events = append(events, quantlab.NewsStudyEvent{
						StoryID:        st.StoryID,
						Title:          st.Title,
						Category:       st.Category,
						Catalyst:       st.Catalyst,
						Direction:      dir,
						ReceivedAtMs:   st.ReceivedAtMs,
						PublishedAtSec: st.PublishedAt,
					})
				}
			}
		}
	}

	return ql.RunNewsEventStudy(ctx, quantlab.NewsEventStudyRequest{
		Venue:       venue,
		Symbol:      sym,
		Interval:    iv,
		SlippageBps: req.SlippageBps,
		FeeBps:      req.FeeBps,
		Events:      events,
	})
}

func toolRunNewsEventStudy(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args newsEventStudyHTTPRequest
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	return s.runNewsEventStudyForCore(ctx, args)
}
