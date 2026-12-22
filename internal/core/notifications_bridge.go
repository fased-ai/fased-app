package core

import (
	"github.com/fased-ai/fased-app/internal/dataplugins"

	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/wenmining"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

// runNotificationsBridge subscribes lazily to loaded Core engines and records
// unified notifications with deterministic deduplication keys.
func (s *Store) runNotificationsBridge(ctx context.Context) {
	if s == nil {
		return
	}

	var wi *worldintel.Service
	var eng *tasks.Engine
	var mine *wenmining.Engine
	var wiCh <-chan worldintel.StreamEvent
	var taskCh <-chan tasks.TaskEvent
	var mineCh <-chan wenmining.MiningEvent
	noop := func() {}
	offWi, offTasks, offMine := noop, noop, noop
	defer func() { offWi(); offTasks(); offMine() }()
	var retry <-chan time.Time
	attempts := 0
	deliver := func(hint *tasks.TaskEvent) {
		if eng == nil {
			return
		}
		if err := eng.DeliverNotices(ctx, hint, s.workflows().ProjectRunNotice); err != nil {
			if attempts < 3 && retry == nil {
				attempts++
				retry = time.After(time.Duration(attempts) * time.Second)
			}
		} else if hint == nil {
			attempts = 0
		}
	}
	attach := func() {
		if next := s.loadedWorldIntelService(); next != wi {
			offWi()
			wi, wiCh, offWi = next, nil, noop
			if wi != nil {
				wiCh, offWi = wi.Subscribe(worldintel.StreamFilter{})
			}
		}
		if next := s.loadedTasksEngine(); next != eng {
			offTasks()
			eng, taskCh, offTasks = next, nil, noop
			retry = nil
			attempts = 0
			if eng != nil {
				taskCh, offTasks = eng.Subscribe()
				deliver(nil)
			}
		}
		if next := s.loadedWENMiningEngine(); next != mine {
			offMine()
			mine, mineCh, offMine = next, nil, noop
			if mine != nil {
				mineCh, offMine = mine.Subscribe()
			}
		}
	}
	bus := s.busNotifyChannel()
	attach()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-bus:
			bus = s.busNotifyChannel()
			attach()
		case <-retry:
			retry = nil
			deliver(nil)
		case ev, ok := <-wiCh:
			if !ok {
				wiCh = nil
				attach()
				continue
			}
			if wi != s.loadedWorldIntelService() {
				attach()
				continue
			}
			s.handleWorldIntelNotificationEvent(ctx, ev)
		case ev, ok := <-taskCh:
			if !ok {
				taskCh = nil
				attach()
				continue
			}
			if eng != s.loadedTasksEngine() {
				attach()
				continue
			}
			if ev.Gap {
				deliver(nil)
			}
			if ev.Event == tasks.RunCompleted {
				if !ev.Gap {
					deliver(&ev)
				}
			} else {
				s.handleTaskNotificationEvent(ctx, ev)
			}
		case ev, ok := <-mineCh:
			if !ok {
				mineCh = nil
				attach()
				continue
			}
			if mine != s.loadedWENMiningEngine() {
				attach()
				continue
			}
			s.handleMiningNotificationEvent(ctx, ev)
		}
	}
}

func (s *Store) handleWorldIntelNotificationEvent(ctx context.Context, ev worldintel.StreamEvent) {
	if ev.Type != "event" || ev.Event == nil {
		return
	}
	autoSvc, err := s.automationService()
	if err != nil || autoSvc == nil {
		return
	}
	prefs, pErr := autoSvc.GetNotificationPreferences(ctx)
	minUrgency := 0.75
	if pErr == nil {
		if newsPref, ok := prefs.Engines[automation.SourceNews]; ok {
			if !newsPref.Enabled {
				return
			}
			if newsPref.MinUrgency > 0 {
				minUrgency = newsPref.MinUrgency
			}
		}
	}
	if ev.Event.Urgency < minUrgency {
		return
	}
	ticker := ""
	if len(ev.Event.Tickers) > 0 {
		ticker = ev.Event.Tickers[0]
	}
	sev := automation.SeverityInfo
	tone := "info"
	if ev.Event.Urgency >= 0.85 {
		sev = automation.SeverityWarn
		tone = "warn"
	}
	_, _ = autoSvc.RecordNotification(ctx, automation.Notification{
		Source:      automation.SourceNews,
		Category:    "breaking",
		EventKey:    "breaking",
		Kind:        automation.KindNews,
		Severity:    sev,
		Tone:        tone,
		Title:       ev.Event.Title,
		Body:        strings.TrimSpace(ev.Event.SourceName + " · " + ev.Event.Category),
		Ticker:      ticker,
		ActionRoute: "news",
		ActionLabel: "Read",
		DedupeKey:   "news:" + ev.Event.ID,
		Urgency:     ev.Event.Urgency,
		Untrusted:   ev.Event.Untrusted,
	})
}

func (s *Store) handleTaskNotificationEvent(ctx context.Context, ev tasks.TaskEvent) {
	switch ev.Event {
	case tasks.TasksKilled:
		autoSvc, err := s.automationService()
		if err != nil || autoSvc == nil {
			return
		}
		reason := strings.TrimSpace(ev.Reason)
		if reason == "" {
			reason = "Emergency tasks kill switch activated"
		}
		bucket := ev.Timestamp / 10
		_, _ = autoSvc.RecordNotification(ctx, automation.Notification{
			Source:      automation.SourceTasks,
			Category:    "security",
			EventKey:    "kill_switch",
			Kind:        "kill_switch",
			Severity:    automation.SeverityCritical,
			Tone:        "error",
			Sound:       "error",
			Title:       "Tasks stopped",
			Body:        reason,
			ActionRoute: "tasks",
			ActionLabel: "Open Tasks",
			DedupeKey:   fmt.Sprintf("tasks-killed:%d", bucket),
			Urgency:     1.0,
		})
	}
}

func (s *Store) handleMiningNotificationEvent(ctx context.Context, ev wenmining.MiningEvent) {
	switch ev.Event {
	case "round.reveal_window", "round.settled":
		// Avoid spamming the inbox every 10-minute idle round when no local wallet participated.
		if !ev.Participated {
			return
		}
	case "stake.matured":
	default:
		return
	}
	autoSvc, err := s.automationService()
	if err != nil || autoSvc == nil {
		return
	}
	var n automation.Notification
	switch ev.Event {
	case "round.reveal_window":
		n = automation.Notification{
			Source:      automation.SourceMine,
			Category:    "signal",
			EventKey:    "reveal",
			Kind:        "mining",
			Severity:    automation.SeverityWarn,
			Tone:        "warn",
			Sound:       "reveal",
			Title:       fmt.Sprintf("Reveal window open · Round #%d", ev.RoundSlot),
			Body:        fmt.Sprintf("Submit or verify reveal on %s", strings.TrimSpace(ev.Cluster)),
			ActionRoute: "mine",
			ActionLabel: "Mine",
			DedupeKey:   fmt.Sprintf("mine:reveal:%s:%d", ev.Cluster, ev.RoundSlot),
			Urgency:     0.85,
		}
	case "round.settled":
		n = automation.Notification{
			Source:      automation.SourceMine,
			Category:    "claim",
			EventKey:    "wins",
			Kind:        "mining",
			Severity:    automation.SeverityInfo,
			Tone:        "info",
			Title:       fmt.Sprintf("Round #%d settled", ev.RoundSlot),
			Body:        fmt.Sprintf("Settlement finalized on %s", strings.TrimSpace(ev.Cluster)),
			ActionRoute: "mine",
			ActionLabel: "Activity",
			DedupeKey:   fmt.Sprintf("mine:settled:%s:%d", ev.Cluster, ev.RoundSlot),
			Urgency:     0.65,
		}
	case "stake.matured":
		n = automation.Notification{
			Source:      automation.SourceMine,
			Category:    "claim",
			EventKey:    "keeper",
			Kind:        "mining",
			Severity:    automation.SeverityInfo,
			Tone:        "success",
			Sound:       "win",
			Title:       "WEN stake matured",
			Body:        "Pending stake can now be settled.",
			ActionRoute: "mine/stake",
			ActionLabel: "Stake",
			DedupeKey:   fmt.Sprintf("mine:stake-matured:%s", ev.Cluster),
			Urgency:     0.75,
		}
	}
	_, _ = autoSvc.RecordNotification(ctx, n)
}

func (s *Store) notifyLowCredits(ctx context.Context, r dataplugins.HeliusProjectUsageReport, dayUTC string) {
	if autoSvc, aErr := s.automationService(); aErr == nil && autoSvc != nil {
		_, _ = autoSvc.RecordNotification(ctx, automation.Notification{
			Source:      automation.SourceWallets,
			Category:    "rpc",
			EventKey:    "helius_low_credits",
			Kind:        "system",
			Severity:    automation.SeverityWarn,
			Tone:        "warn",
			Title:       fmt.Sprintf("Helius RPC credits low · %s", r.Label),
			Body:        fmt.Sprintf("%d credits remaining (%.1f%% left)", r.CreditsRemaining, r.PctRemaining),
			ActionRoute: "wallets/usage",
			ActionLabel: "View Usage",
			DedupeKey:   fmt.Sprintf("helius-low:%s:%s", r.ID, dayUTC),
		})
	}
}
