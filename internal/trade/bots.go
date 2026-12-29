package trade

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"strings"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

var (
	ErrBotNotFound       = errors.New("trade bot not found")
	ErrBotApprovalDenied = errors.New("bot start requires owner approval")
)

// TradeBot preserves the strategy definition and execution history. Tasks owns activation.
type TradeBot struct {
	TaskLinked     bool    `json:"taskLinked,omitempty"`
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Kind           string  `json:"kind"` // fasedscript | ai_agent
	AccountID      string  `json:"accountId"`
	ExecutionMode  string  `json:"executionMode"` // paper | live
	Venue          string  `json:"venue"`
	Symbol         string  `json:"symbol"`
	Interval       string  `json:"interval"`
	ScriptID       string  `json:"scriptId,omitempty"`
	ScriptDigest   string  `json:"scriptDigest,omitempty"`
	DeploymentID   string  `json:"deploymentId,omitempty"`
	AgentID        string  `json:"agentId,omitempty"`
	MaxNotionalUSD float64 `json:"maxNotionalUsd"`
	Status         string  `json:"status"` // running | paused | stopped
	LastSignal     string  `json:"lastSignal,omitempty"`
	LastError      string  `json:"lastError,omitempty"`
	TotalOrders    int     `json:"totalOrders"`
	LastTickAt     int64   `json:"lastTickAt,omitempty"`
	LastBarTime    int64   `json:"lastBarTime,omitempty"`
	CreatedAt      int64   `json:"createdAt"`
	UpdatedAt      int64   `json:"updatedAt,omitempty"`
}

// CreateBotRequest validates creation of a persistent bot in trade.sqlite.
type CreateBotRequest struct {
	Name           string  `json:"name"`
	Kind           string  `json:"kind"`
	AccountID      string  `json:"accountId"`
	ExecutionMode  string  `json:"executionMode,omitempty"`
	Venue          string  `json:"venue"`
	Symbol         string  `json:"symbol"`
	Interval       string  `json:"interval"`
	ScriptID       string  `json:"scriptId,omitempty"`
	AgentID        string  `json:"agentId,omitempty"`
	MaxNotionalUSD float64 `json:"maxNotionalUsd"`
}

func newBotID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "bot-" + hex.EncodeToString(b[:]), nil
}

func (s *store) saveBot(ctx context.Context, bot TradeBot) error {
	raw, err := json.Marshal(bot)
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("trade store closed")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	// Serialize the final check with setKill. A worker can finish a tick
	// after the stop snapshot and must never restore a running bot.
	if bot.Status == BotStatusRunning {
		var active bool
		if err := s.db.QueryRowContext(ctx, "SELECT active FROM trade_kill WHERE id=1").Scan(&active); err != nil {
			return err
		}
		if active {
			return errors.New("trade kill switch active")
		}
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO trade_bots (id, kind, status, payload_json, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	kind = excluded.kind,
	status = excluded.status,
	payload_json = excluded.payload_json,
	updated_at = excluded.updated_at
`, bot.ID, bot.Kind, bot.Status, string(raw), bot.CreatedAt, bot.UpdatedAt)
	return err
}

func (s *store) getBot(ctx context.Context, id string) (TradeBot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.readerDB() == nil {
		return TradeBot{}, errors.New("trade store closed")
	}
	var raw string
	err := s.readerDB().QueryRowContext(ctx, `SELECT payload_json FROM trade_bots WHERE id = ?`, strings.TrimSpace(id)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return TradeBot{}, ErrBotNotFound
	}
	if err != nil {
		return TradeBot{}, err
	}
	var b TradeBot
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return TradeBot{}, err
	}
	return b, nil
}

func (s *store) listBots(ctx context.Context, status string, limit int) ([]TradeBot, error) {
	if limit == 0 || limit > 200 {
		limit = 100
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.readerDB() == nil {
		return nil, errors.New("trade store closed")
	}
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(status) != "" {
		rows, err = s.readerDB().QueryContext(ctx,
			`SELECT payload_json FROM trade_bots WHERE status = ? ORDER BY updated_at DESC, id ASC LIMIT ?`,
			strings.TrimSpace(status), limit,
		)
	} else {
		rows, err = s.readerDB().QueryContext(ctx,
			`SELECT payload_json FROM trade_bots ORDER BY updated_at DESC, id ASC LIMIT ?`,
			limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TradeBot, 0)
	for rows.Next() {
		var raw string
		if scanErr := rows.Scan(&raw); scanErr != nil {
			return nil, scanErr
		}
		var b TradeBot
		if uErr := json.Unmarshal([]byte(raw), &b); uErr != nil {
			continue
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *store) deleteBot(ctx context.Context, id string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return false, errors.New("trade store closed")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM trade_bots WHERE id = ?`, strings.TrimSpace(id))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Service) checkBotAccount(ctx context.Context, bot TradeBot) error {
	_, err := s.StrategyScope(ctx, bot)
	return err
}

// CreateBot registers a persistent automated FasedScript or AI Agent trading bot.
func (s *Service) CreateBot(ctx context.Context, raw CreateBotRequest) (TradeBot, error) {
	name := strings.TrimSpace(raw.Name)
	if name == "" {
		return TradeBot{}, errors.New("bot name required")
	}
	if len(name) > 80 {
		name = name[:80]
	}
	kind := strings.ToLower(strings.TrimSpace(raw.Kind))
	if kind != BotKindFasedScript && kind != BotKindAIAgent {
		return TradeBot{}, fmt.Errorf("unsupported bot kind %q", raw.Kind)
	}
	venue, err := marketdata.NormalizeVenue(raw.Venue)
	if err != nil {
		return TradeBot{}, err
	}
	symbol, err := marketdata.NormalizeSymbol(raw.Symbol)
	if err != nil {
		return TradeBot{}, err
	}
	ivRaw := strings.TrimSpace(raw.Interval)
	if ivRaw == "" {
		ivRaw = "1h"
	}
	iv, err := marketdata.NormalizeInterval(ivRaw)
	if err != nil {
		return TradeBot{}, err
	}
	accountID := strings.TrimSpace(raw.AccountID)
	if accountID == "" {
		accountID = ExecutionModePaper
	}
	execMode := strings.ToLower(strings.TrimSpace(raw.ExecutionMode))
	if execMode == "" {
		if accountID != ExecutionModePaper {
			return TradeBot{}, errors.New("explicit execution mode required for a bound bot")
		}
		execMode = ExecutionModePaper
	}
	if execMode != ExecutionModePaper && execMode != ExecutionModeLive {
		return TradeBot{}, fmt.Errorf("unsupported executionMode %q", raw.ExecutionMode)
	}
	if !isFinitePositive(raw.MaxNotionalUSD) || raw.MaxNotionalUSD > 1_000_000 {
		return TradeBot{}, errors.New("maxNotionalUsd must be between 0 and 1,000,000")
	}
	scriptID := strings.TrimSpace(raw.ScriptID)
	agentID := strings.TrimSpace(raw.AgentID)
	if kind == BotKindFasedScript && scriptID == "" {
		return TradeBot{}, errors.New("scriptId required for fasedscript bot")
	}
	if kind == BotKindAIAgent && agentID == "" {
		return TradeBot{}, errors.New("agentId required for ai_agent bot")
	}
	id, err := newBotID()
	if err != nil {
		return TradeBot{}, err
	}
	nowSec := s.now().UTC().Unix()
	bot := TradeBot{
		ID:             id,
		Name:           name,
		Kind:           kind,
		AccountID:      accountID,
		ExecutionMode:  execMode,
		Venue:          venue,
		Symbol:         symbol,
		Interval:       iv,
		ScriptID:       scriptID,
		AgentID:        agentID,
		MaxNotionalUSD: roundUSD(raw.MaxNotionalUSD),
		Status:         BotStatusPaused,
		CreatedAt:      nowSec,
		UpdatedAt:      nowSec,
	}
	if err := s.checkBotAccount(ctx, bot); err != nil {
		return TradeBot{}, err
	}
	if err := s.store.saveBot(ctx, bot); err != nil {
		return TradeBot{}, err
	}
	return s.strategyTask(ctx, bot, "ensure")
}

// RestoreStrategies imports saved definitions as inactive Tasks. Clear old
// deployment flags before consulting any account, including an unavailable one.
func (s *Service) RestoreStrategies(ctx context.Context) error {
	rows, err := s.store.listBots(ctx, "", -1)
	if err != nil {
		return err
	}
	var errs []error
	for _, b := range rows {
		if b.Status == BotStatusRunning || b.DeploymentID != "" {
			b.Status, b.DeploymentID, b.LastError = BotStatusPaused, "", "Review this strategy in Tasks"
			if err := s.store.saveBot(ctx, b); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if b.TaskLinked {
			continue
		}
		if _, err := s.strategyTask(ctx, b, "ensure"); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ListBots returns persisted trading bots ordered by latest update.
func (s *Service) ListBots(ctx context.Context) ([]TradeBot, error) {
	bots, err := s.store.listBots(ctx, "", 100)
	if err != nil {
		return nil, err
	}
	for i, b := range bots {
		bots[i], err = s.strategyTask(ctx, b, "read")
		if err != nil {
			return nil, err
		}
	}
	return bots, nil
}

func (s *Service) strategyTask(ctx context.Context, b TradeBot, action string) (TradeBot, error) {
	var network string
	if action == "ensure" || action == "start" {
		scope, err := s.StrategyScope(ctx, b)
		if err != nil {
			return TradeBot{}, err
		}
		network = scope.Network
	}
	if s.cfg.StrategyTask == nil {
		if action == "start" {
			return TradeBot{}, errors.New("Task engine unavailable")
		}
		return b, nil
	}
	result, err := s.cfg.StrategyTask(ctx, b, action, network)
	if err == nil && !b.TaskLinked && (action == "ensure" || action == "start") {
		err = s.store.updateStrategy(ctx, b.ID, false)
		result.TaskLinked = err == nil
	}
	return result, err
}

func (s *Service) StrategyScope(ctx context.Context, b TradeBot) (AccountScope, error) {
	if b.Kind != BotKindAIAgent && b.Kind != BotKindFasedScript || (b.Kind == BotKindAIAgent) != (b.AgentID != "") || (b.Kind == BotKindFasedScript) != (b.ScriptID != "") || !isFinitePositive(b.MaxNotionalUSD) {
		return AccountScope{}, errors.New("invalid strategy binding")
	}
	if b.AccountID == "" || (b.ExecutionMode != ExecutionModeLive && b.ExecutionMode != ExecutionModePaper) || (b.ExecutionMode == ExecutionModePaper) != (b.AccountID == ExecutionModePaper) {
		return AccountScope{}, errors.New("strategy account unavailable")
	}
	req := OrderRequest{Venue: b.Venue, Symbol: b.Symbol, AccountID: b.AccountID, ExecutionMode: b.ExecutionMode, Mode: ModeBot, BotID: b.ID}
	scope, err := s.bindAccount(ctx, req)
	if err != nil || b.Kind != BotKindAIAgent {
		return scope, err
	}
	req.Mode, req.BotID, req.AgentID, req.ExpectedNetwork = ModeAIAgent, "", b.AgentID, scope.Network
	return s.bindAccount(ctx, req)
}

func (s *Service) SetBotStatus(ctx context.Context, id, action string, authorize func(context.Context, string, string) (context.Context, bool)) (TradeBot, error) {
	b, err := s.store.getBot(ctx, id)
	if err != nil {
		return TradeBot{}, err
	}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "start", BotStatusRunning:
		if b.ExecutionMode == ExecutionModeLive {
			if authorize == nil {
				return TradeBot{}, ErrBotApprovalDenied
			}
			var ok bool
			ctx, ok = authorize(ctx, b.AccountID, b.Venue)
			if !ok {
				return TradeBot{}, ErrBotApprovalDenied
			}
		}
		return s.strategyTask(ctx, b, "start")
	case "pause", BotStatusPaused:
		return s.strategyTask(ctx, b, "pause")
	case "stop", BotStatusStopped:
		return s.strategyTask(ctx, b, "stop")
	default:
		return TradeBot{}, fmt.Errorf("unsupported bot action %q", action)
	}
}

func (s *Service) DeleteBot(ctx context.Context, id string) (bool, error) {
	b, err := s.store.getBot(ctx, id)
	if errors.Is(err, ErrBotNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err = s.strategyTask(ctx, b, "stop"); err != nil {
		return false, err
	}
	return s.store.deleteBot(ctx, id)
}

// RecordExternalPlan records an already-executed plan (for example, an approved Desk paper fill)
// into trade.sqlite so #trade displays a single unified book of orders & positions.
func (s *Service) RecordExternalPlan(ctx context.Context, plan OrderPlan) (OrderPlan, error) {
	if strings.TrimSpace(plan.ID) == "" {
		id, err := newPlanID()
		if err != nil {
			return OrderPlan{}, err
		}
		plan.ID = id
	}
	nowSec := s.now().UTC().Unix()
	if plan.CreatedAt == 0 {
		plan.CreatedAt = nowSec
	}
	if plan.UpdatedAt == 0 {
		plan.UpdatedAt = nowSec
	}
	if plan.AccountID == "" {
		plan.AccountID = ExecutionModePaper
	}
	if plan.ExecutionMode == "" {
		plan.ExecutionMode = ExecutionModePaper
	}
	if plan.Source == "" {
		plan.Source = SourceDesk
	}
	if err := s.store.savePlan(ctx, plan); err != nil {
		return OrderPlan{}, err
	}
	return plan, nil
}

// Strategy reads one saved definition. A legacy running flag never grants execution.
func (s *Service) Strategy(ctx context.Context, id string) (TradeBot, error) {
	return s.store.getBot(ctx, id)
}

// Keep the strategy history monotonic, including across migration from standalone bars.
func (s *Service) ClaimStrategyBar(ctx context.Context, id string, bar int64, signal string) (bool, error) {
	if bar <= 0 {
		return false, errors.New("missing strategy bar time")
	}
	st := s.store
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return false, errors.New("trade store closed")
	}
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	now := s.now().Unix()
	res, err := st.db.ExecContext(ctx, `UPDATE trade_bots SET updated_at=?,payload_json=json_set(payload_json,'$.lastBarTime',?,'$.lastTickAt',?,'$.lastSignal',?,'$.updatedAt',?) WHERE id=? AND coalesce(json_extract(payload_json,'$.lastBarTime'),0)<?`, now, bar, now, signal, now, id, bar)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *store) updateStrategy(ctx context.Context, id string, order bool) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return errors.New("trade store closed")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	query := `UPDATE trade_bots SET payload_json=json_set(payload_json,'$.taskLinked',json('true')) WHERE id=?`
	if order {
		query = `UPDATE trade_bots SET payload_json=json_set(payload_json,'$.totalOrders',coalesce(json_extract(payload_json,'$.totalOrders'),0)+1) WHERE id=?`
	}
	res, err := s.db.ExecContext(ctx, query, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrBotNotFound
	}
	return err
}

func (s *Service) RecordStrategyOrder(ctx context.Context, id string) error {
	return s.store.updateStrategy(ctx, id, true)
}

func (s *Service) StrategySignal(ctx context.Context, b TradeBot, network string) (string, string, string, marketdata.Candle, error) {
	var bar marketdata.Candle
	candles, err := s.readCandles(ctx, marketdata.EffectiveVenue(b.Venue, network), b.Symbol, b.Interval, 120)
	if err != nil {
		return "", "", "", bar, err
	}
	if len(candles) == 0 {
		return "no_candles", "", "", bar, nil
	}
	bar = candles[len(candles)-1]
	if bar.Time <= b.LastBarTime {
		return "already evaluated", "", "", bar, nil
	}
	if !isFinitePositive(bar.Close) {
		return "", "", "", bar, errors.New("invalid strategy price")
	}
	eval := s.cfg.ScriptEvaluator
	if b.Kind == BotKindAIAgent {
		eval = s.cfg.AgentEvaluator
	}
	if eval == nil {
		return "", "", "", bar, errors.New("strategy evaluator unavailable")
	}
	signal, side, note, err := eval(ctx, b, candles)
	return signal, side, note, bar, err
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
