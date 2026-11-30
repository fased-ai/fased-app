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
)

const (
	TriggerKindLimit        = "limit"
	TriggerKindTrailingStop = "trailing_stop"
	TriggerKindOCO          = "oco"
	TriggerKindOTOCO        = "otoco"
	TriggerKindDCA          = "dca"

	TriggerEngineLocal        = "local_sovereign"
	TriggerEngineOnchainJupV1 = "onchain_jupiter_v1"

	TriggerTargetPriceUSD     = "price_usd"
	TriggerTargetMarketCapUSD = "market_cap_usd"

	TriggerStatusActive       = "active"
	TriggerStatusWaitingEntry = "waiting_entry"
	TriggerStatusArmedExit    = "armed_exit"
	TriggerStatusPaused       = "paused"
	TriggerStatusFilled       = "filled"
	TriggerStatusCancelled    = "cancelled"
	TriggerStatusExpired      = "expired"
	TriggerStatusFailed       = "failed"
)

var ErrTriggerNotFound = errors.New("solana trigger not found")

// SolanaPricePoint supplies live USD price and optional market cap for trigger evaluation.
type SolanaPricePoint struct {
	PriceUSD     float64
	MarketCapUSD float64
}

// SolanaTrigger is a self-custodial Fased Sovereign Local Trigger (or optional On-Chain Jupiter Trigger V1 order).
type SolanaTrigger struct {
	ID                 string  `json:"id"`
	WalletID           string  `json:"walletId"`
	WalletHandle       string  `json:"walletHandle"`
	Cluster            string  `json:"cluster,omitempty"`
	Kind               string  `json:"kind"`   // limit | trailing_stop | oco | otoco | dca
	Engine             string  `json:"engine"` // local_sovereign | onchain_jupiter_v1
	Status             string  `json:"status"` // active | waiting_entry | armed_exit | paused | filled | cancelled | expired | failed
	InputMint          string  `json:"inputMint"`
	InputSymbol        string  `json:"inputSymbol"`
	InputDecimals      uint8   `json:"inputDecimals"`
	OutputMint         string  `json:"outputMint"`
	OutputSymbol       string  `json:"outputSymbol"`
	OutputDecimals     uint8   `json:"outputDecimals"`
	TrackMint          string  `json:"trackMint"`
	TrackSymbol        string  `json:"trackSymbol,omitempty"`
	AmountHuman        string  `json:"amountHuman"`
	SlippageBps        uint32  `json:"slippageBps"`
	Direction          string  `json:"direction,omitempty"`  // below | above
	TargetMode         string  `json:"targetMode,omitempty"` // price_usd | market_cap_usd
	TargetPriceUSD     float64 `json:"targetPriceUsd,omitempty"`
	TargetMarketCapUSD float64 `json:"targetMarketCapUsd,omitempty"`
	TrailBps           uint32  `json:"trailBps,omitempty"`
	PeakPriceUSD       float64 `json:"peakPriceUsd,omitempty"`
	TakeProfitPriceUSD float64 `json:"takeProfitPriceUsd,omitempty"`
	StopLossPriceUSD   float64 `json:"stopLossPriceUsd,omitempty"`
	TotalSlices        int     `json:"totalSlices,omitempty"`
	ExecutedSlices     int     `json:"executedSlices,omitempty"`
	IntervalSeconds    int64   `json:"intervalSeconds,omitempty"`
	NextRunAt          int64   `json:"nextRunAt,omitempty"`
	OnchainOrderPubkey string  `json:"onchainOrderPubkey,omitempty"`
	LastPriceUSD       float64 `json:"lastPriceUsd,omitempty"`
	LastMarketCapUSD   float64 `json:"lastMarketCapUsd,omitempty"`
	LastTxSignature    string  `json:"lastTxSignature,omitempty"`
	TriggeredLeg       string  `json:"triggeredLeg,omitempty"`
	LastError          string  `json:"lastError,omitempty"`
	ExpiresAt          int64   `json:"expiresAt,omitempty"`
	CreatedAt          int64   `json:"createdAt"`
	UpdatedAt          int64   `json:"updatedAt"`
}

// CreateSolanaTriggerRequest creates a new Sovereign Local Trigger or optional On-Chain Jupiter Trigger V1 order.
type CreateSolanaTriggerRequest struct {
	WalletID           string  `json:"walletId"`
	WalletHandle       string  `json:"walletHandle,omitempty"`
	Cluster            string  `json:"cluster,omitempty"`
	Kind               string  `json:"kind"`
	Engine             string  `json:"engine,omitempty"`
	InputMint          string  `json:"inputMint"`
	InputSymbol        string  `json:"inputSymbol,omitempty"`
	InputDecimals      uint8   `json:"inputDecimals,omitempty"`
	OutputMint         string  `json:"outputMint"`
	OutputSymbol       string  `json:"outputSymbol,omitempty"`
	OutputDecimals     uint8   `json:"outputDecimals,omitempty"`
	TrackMint          string  `json:"trackMint,omitempty"`
	TrackSymbol        string  `json:"trackSymbol,omitempty"`
	AmountHuman        string  `json:"amountHuman"`
	SlippageBps        uint32  `json:"slippageBps,omitempty"`
	Direction          string  `json:"direction,omitempty"`
	TargetMode         string  `json:"targetMode,omitempty"`
	TargetPriceUSD     float64 `json:"targetPriceUsd,omitempty"`
	TargetMarketCapUSD float64 `json:"targetMarketCapUsd,omitempty"`
	TrailBps           uint32  `json:"trailBps,omitempty"`
	PeakPriceUSD       float64 `json:"peakPriceUsd,omitempty"`
	TakeProfitPriceUSD float64 `json:"takeProfitPriceUsd,omitempty"`
	StopLossPriceUSD   float64 `json:"stopLossPriceUsd,omitempty"`
	TotalSlices        int     `json:"totalSlices,omitempty"`
	IntervalSeconds    int64   `json:"intervalSeconds,omitempty"`
	OnchainOrderPubkey string  `json:"onchainOrderPubkey,omitempty"`
	ExpiresAt          int64   `json:"expiresAt,omitempty"`
}

// UpdateSolanaTriggerRequest performs a $0-gas live edit on a local sovereign trigger.
type UpdateSolanaTriggerRequest struct {
	Status             *string  `json:"status,omitempty"` // active | paused
	AmountHuman        *string  `json:"amountHuman,omitempty"`
	SlippageBps        *uint32  `json:"slippageBps,omitempty"`
	TargetPriceUSD     *float64 `json:"targetPriceUsd,omitempty"`
	TargetMarketCapUSD *float64 `json:"targetMarketCapUsd,omitempty"`
	TrailBps           *uint32  `json:"trailBps,omitempty"`
	TakeProfitPriceUSD *float64 `json:"takeProfitPriceUsd,omitempty"`
	StopLossPriceUSD   *float64 `json:"stopLossPriceUsd,omitempty"`
	ExpiresAt          *int64   `json:"expiresAt,omitempty"`
}

// SolanaTriggerEvalSummary reports results from one evaluation sweep.
type SolanaTriggerEvalSummary struct {
	Evaluated int      `json:"evaluated"`
	Triggered int      `json:"triggered"`
	Expired   int      `json:"expired"`
	Failed    int      `json:"failed"`
	Halted    bool     `json:"halted,omitempty"`
	Errors    []string `json:"errors,omitempty"`
}

func newTriggerID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "strg_" + hex.EncodeToString(b[:])
}

func normalizeTriggerKind(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", TriggerKindLimit:
		return TriggerKindLimit, nil
	case TriggerKindTrailingStop, "trailing":
		return TriggerKindTrailingStop, nil
	case TriggerKindOCO:
		return TriggerKindOCO, nil
	case TriggerKindOTOCO:
		return TriggerKindOTOCO, nil
	case TriggerKindDCA:
		return TriggerKindDCA, nil
	default:
		return "", fmt.Errorf("unsupported solana trigger kind %q", raw)
	}
}

func normalizeTriggerEngine(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", TriggerEngineLocal, "local":
		return TriggerEngineLocal, nil
	case TriggerEngineOnchainJupV1, "onchain", "jupiter_v1":
		return TriggerEngineOnchainJupV1, nil
	default:
		return "", fmt.Errorf("unsupported solana trigger engine %q", raw)
	}
}

func (s *store) saveSolanaTrigger(ctx context.Context, tr SolanaTrigger) error {
	raw, err := json.Marshal(tr)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return errors.New("trade store closed")
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO solana_triggers (id, wallet_id, kind, engine, status, payload_json, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	status = excluded.status,
	payload_json = excluded.payload_json,
	updated_at = excluded.updated_at
`, tr.ID, tr.WalletID, tr.Kind, tr.Engine, tr.Status, string(raw), tr.CreatedAt, tr.UpdatedAt)
	return err
}

func (s *store) getSolanaTrigger(ctx context.Context, id string) (SolanaTrigger, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return SolanaTrigger{}, errors.New("trade store closed")
	}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT payload_json FROM solana_triggers WHERE id = ?`, strings.TrimSpace(id)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return SolanaTrigger{}, ErrTriggerNotFound
	}
	if err != nil {
		return SolanaTrigger{}, err
	}
	var tr SolanaTrigger
	if err := json.Unmarshal([]byte(raw), &tr); err != nil {
		return SolanaTrigger{}, err
	}
	return tr, nil
}

func (s *store) listSolanaTriggers(ctx context.Context, walletID, status string) ([]SolanaTrigger, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, errors.New("trade store closed")
	}
	wid := strings.TrimSpace(walletID)
	st := strings.TrimSpace(status)
	var (
		rows *sql.Rows
		err  error
	)
	switch {
	case wid != "" && st != "":
		rows, err = s.db.QueryContext(ctx,
			`SELECT payload_json FROM solana_triggers WHERE wallet_id = ? AND status = ? ORDER BY updated_at DESC, id ASC LIMIT 200`,
			wid, st,
		)
	case wid != "":
		rows, err = s.db.QueryContext(ctx,
			`SELECT payload_json FROM solana_triggers WHERE wallet_id = ? ORDER BY updated_at DESC, id ASC LIMIT 200`,
			wid,
		)
	case st != "":
		rows, err = s.db.QueryContext(ctx,
			`SELECT payload_json FROM solana_triggers WHERE status = ? ORDER BY updated_at DESC, id ASC LIMIT 200`,
			st,
		)
	default:
		rows, err = s.db.QueryContext(ctx,
			`SELECT payload_json FROM solana_triggers ORDER BY updated_at DESC, id ASC LIMIT 200`,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SolanaTrigger, 0)
	for rows.Next() {
		var raw string
		if scanErr := rows.Scan(&raw); scanErr != nil {
			return nil, scanErr
		}
		var tr SolanaTrigger
		if json.Unmarshal([]byte(raw), &tr) == nil {
			out = append(out, tr)
		}
	}
	return out, rows.Err()
}

func (s *store) deleteSolanaTrigger(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return errors.New("trade store closed")
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM solana_triggers WHERE id = ?`, strings.TrimSpace(id))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrTriggerNotFound
	}
	return nil
}

// CreateSolanaTrigger validates and persists a Sovereign Local Trigger or optional On-Chain Jupiter Trigger V1 order.
func (s *Service) CreateSolanaTrigger(ctx context.Context, req CreateSolanaTriggerRequest) (SolanaTrigger, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	if halted, ks, err := s.isKillHalted(ctx); err != nil {
		return SolanaTrigger{}, err
	} else if halted {
		return SolanaTrigger{}, fmt.Errorf("%w: %s", ErrKillSwitchActive, ks.Reason)
	}

	kind, err := normalizeTriggerKind(req.Kind)
	if err != nil {
		return SolanaTrigger{}, err
	}
	engine, err := normalizeTriggerEngine(req.Engine)
	if err != nil {
		return SolanaTrigger{}, err
	}
	if engine == TriggerEngineOnchainJupV1 && kind != TriggerKindLimit {
		return SolanaTrigger{}, errors.New("on-chain Jupiter Trigger V1 only supports simple limit orders; use Local Sovereign for Trailing, OCO, OTOCO, or DCA")
	}
	wid := strings.TrimSpace(req.WalletID)
	if wid == "" {
		return SolanaTrigger{}, errors.New("walletId required")
	}
	inMint := strings.TrimSpace(req.InputMint)
	outMint := strings.TrimSpace(req.OutputMint)
	if inMint == "" || outMint == "" || inMint == outMint {
		return SolanaTrigger{}, errors.New("distinct inputMint and outputMint required")
	}
	amtStr := strings.TrimSpace(req.AmountHuman)
	if amtStr == "" || amtStr == "0" {
		return SolanaTrigger{}, errors.New("amountHuman must be positive")
	}
	slippage := req.SlippageBps
	if slippage == 0 {
		slippage = 50
	}
	if slippage > 500 {
		return SolanaTrigger{}, errors.New("slippageBps exceeds safety ceiling 500")
	}
	targetMode := strings.ToLower(strings.TrimSpace(req.TargetMode))
	if targetMode == "" {
		if req.TargetMarketCapUSD > 0 && req.TargetPriceUSD <= 0 {
			targetMode = TriggerTargetMarketCapUSD
		} else {
			targetMode = TriggerTargetPriceUSD
		}
	}
	if targetMode != TriggerTargetPriceUSD && targetMode != TriggerTargetMarketCapUSD {
		return SolanaTrigger{}, fmt.Errorf("unsupported targetMode %q", req.TargetMode)
	}
	dir := strings.ToLower(strings.TrimSpace(req.Direction))
	if dir != "below" && dir != "above" {
		dir = "below"
	}

	nowSec := s.now().UTC().Unix()
	status := TriggerStatusActive
	switch kind {
	case TriggerKindLimit:
		if targetMode == TriggerTargetMarketCapUSD {
			if req.TargetMarketCapUSD <= 0 {
				return SolanaTrigger{}, errors.New("targetMarketCapUsd must be positive for market cap limit trigger")
			}
		} else if req.TargetPriceUSD <= 0 {
			return SolanaTrigger{}, errors.New("targetPriceUsd must be positive for price limit trigger")
		}
	case TriggerKindTrailingStop:
		if req.TrailBps < 25 || req.TrailBps > 5000 {
			return SolanaTrigger{}, errors.New("trailBps must be between 25 (0.25%) and 5000 (50%)")
		}
	case TriggerKindOCO:
		if req.TakeProfitPriceUSD <= 0 || req.StopLossPriceUSD <= 0 {
			return SolanaTrigger{}, errors.New("both takeProfitPriceUsd and stopLossPriceUsd are required for OCO")
		}
		if req.StopLossPriceUSD >= req.TakeProfitPriceUSD {
			return SolanaTrigger{}, errors.New("stopLossPriceUsd must be below takeProfitPriceUsd for OCO")
		}
	case TriggerKindOTOCO:
		if req.TargetPriceUSD <= 0 || req.TakeProfitPriceUSD <= 0 || req.StopLossPriceUSD <= 0 {
			return SolanaTrigger{}, errors.New("targetPriceUsd, takeProfitPriceUsd, and stopLossPriceUsd are required for OTOCO")
		}
		if req.StopLossPriceUSD >= req.TakeProfitPriceUSD {
			return SolanaTrigger{}, errors.New("stopLossPriceUsd must be below takeProfitPriceUsd for OTOCO")
		}
		status = TriggerStatusWaitingEntry
	case TriggerKindDCA:
		if req.TotalSlices < 2 || req.TotalSlices > 100 {
			return SolanaTrigger{}, errors.New("totalSlices must be between 2 and 100 for DCA")
		}
		if req.IntervalSeconds < 60 || req.IntervalSeconds > 30*86400 {
			return SolanaTrigger{}, errors.New("intervalSeconds must be between 60s and 30d for DCA")
		}
	}

	trackMint := strings.TrimSpace(req.TrackMint)
	if trackMint == "" {
		trackMint = outMint
	}
	handle := strings.TrimSpace(req.WalletHandle)
	if handle == "" {
		handle = "@wallet:" + wid
	}
	tr := SolanaTrigger{
		ID:                 newTriggerID(),
		WalletID:           wid,
		WalletHandle:       handle,
		Cluster:            strings.TrimSpace(req.Cluster),
		Kind:               kind,
		Engine:             engine,
		Status:             status,
		InputMint:          inMint,
		InputSymbol:        strings.TrimSpace(req.InputSymbol),
		InputDecimals:      req.InputDecimals,
		OutputMint:         outMint,
		OutputSymbol:       strings.TrimSpace(req.OutputSymbol),
		OutputDecimals:     req.OutputDecimals,
		TrackMint:          trackMint,
		TrackSymbol:        strings.TrimSpace(req.TrackSymbol),
		AmountHuman:        amtStr,
		SlippageBps:        slippage,
		Direction:          dir,
		TargetMode:         targetMode,
		TargetPriceUSD:     req.TargetPriceUSD,
		TargetMarketCapUSD: req.TargetMarketCapUSD,
		TrailBps:           req.TrailBps,
		PeakPriceUSD:       req.PeakPriceUSD,
		TakeProfitPriceUSD: req.TakeProfitPriceUSD,
		StopLossPriceUSD:   req.StopLossPriceUSD,
		TotalSlices:        req.TotalSlices,
		IntervalSeconds:    req.IntervalSeconds,
		OnchainOrderPubkey: strings.TrimSpace(req.OnchainOrderPubkey),
		ExpiresAt:          req.ExpiresAt,
		CreatedAt:          nowSec,
		UpdatedAt:          nowSec,
	}
	if kind == TriggerKindDCA {
		tr.NextRunAt = nowSec + tr.IntervalSeconds
	}
	if err := s.store.saveSolanaTrigger(ctx, tr); err != nil {
		return SolanaTrigger{}, err
	}
	return tr, nil
}

// ListSolanaTriggers returns persisted Solana triggers filtered optionally by walletId and status.
func (s *Service) ListSolanaTriggers(ctx context.Context, walletID, status string) ([]SolanaTrigger, error) {
	return s.store.listSolanaTriggers(ctx, walletID, status)
}

// GetSolanaTrigger retrieves one Solana trigger by ID.
func (s *Service) GetSolanaTrigger(ctx context.Context, id string) (SolanaTrigger, error) {
	return s.store.getSolanaTrigger(ctx, id)
}

// UpdateSolanaTrigger performs a $0-gas live edit on a local sovereign trigger.
func (s *Service) UpdateSolanaTrigger(ctx context.Context, id string, patch UpdateSolanaTriggerRequest) (SolanaTrigger, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	tr, err := s.store.getSolanaTrigger(ctx, id)
	if err != nil {
		return SolanaTrigger{}, err
	}
	if tr.Engine != TriggerEngineLocal {
		return SolanaTrigger{}, errors.New("on-chain Trigger V1 orders cannot be edited in place; cancel and recreate")
	}
	if tr.Status == TriggerStatusFilled || tr.Status == TriggerStatusCancelled || tr.Status == TriggerStatusExpired {
		return SolanaTrigger{}, fmt.Errorf("cannot edit %s trigger", tr.Status)
	}
	if patch.Status != nil {
		nextSt := strings.ToLower(strings.TrimSpace(*patch.Status))
		if nextSt != TriggerStatusPaused && nextSt != TriggerStatusActive {
			return SolanaTrigger{}, errors.New("status patch must be 'active' or 'paused'")
		}
		if nextSt == TriggerStatusActive && tr.Kind == TriggerKindOTOCO && tr.TriggeredLeg == "" {
			tr.Status = TriggerStatusWaitingEntry
		} else if nextSt == TriggerStatusActive && tr.Kind == TriggerKindOTOCO && tr.TriggeredLeg == "entry" {
			tr.Status = TriggerStatusArmedExit
		} else {
			tr.Status = nextSt
		}
	}
	if patch.AmountHuman != nil && strings.TrimSpace(*patch.AmountHuman) != "" {
		tr.AmountHuman = strings.TrimSpace(*patch.AmountHuman)
	}
	if patch.SlippageBps != nil && *patch.SlippageBps > 0 && *patch.SlippageBps <= 500 {
		tr.SlippageBps = *patch.SlippageBps
	}
	if patch.TargetPriceUSD != nil && *patch.TargetPriceUSD > 0 {
		tr.TargetPriceUSD = *patch.TargetPriceUSD
	}
	if patch.TargetMarketCapUSD != nil && *patch.TargetMarketCapUSD > 0 {
		tr.TargetMarketCapUSD = *patch.TargetMarketCapUSD
	}
	if patch.TrailBps != nil && *patch.TrailBps >= 25 && *patch.TrailBps <= 5000 {
		tr.TrailBps = *patch.TrailBps
	}
	if patch.TakeProfitPriceUSD != nil && *patch.TakeProfitPriceUSD > 0 {
		tr.TakeProfitPriceUSD = *patch.TakeProfitPriceUSD
	}
	if patch.StopLossPriceUSD != nil && *patch.StopLossPriceUSD > 0 {
		tr.StopLossPriceUSD = *patch.StopLossPriceUSD
	}
	if patch.ExpiresAt != nil && *patch.ExpiresAt >= 0 {
		tr.ExpiresAt = *patch.ExpiresAt
	}
	tr.LastError = ""
	tr.UpdatedAt = s.now().UTC().Unix()
	if err := s.store.saveSolanaTrigger(ctx, tr); err != nil {
		return SolanaTrigger{}, err
	}
	return tr, nil
}

// CancelSolanaTrigger cancels an open trigger.
func (s *Service) CancelSolanaTrigger(ctx context.Context, id string) (SolanaTrigger, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	tr, err := s.store.getSolanaTrigger(ctx, id)
	if err != nil {
		return SolanaTrigger{}, err
	}
	if tr.Status == TriggerStatusFilled || tr.Status == TriggerStatusCancelled {
		return tr, nil
	}
	tr.Status = TriggerStatusCancelled
	tr.UpdatedAt = s.now().UTC().Unix()
	if err := s.store.saveSolanaTrigger(ctx, tr); err != nil {
		return SolanaTrigger{}, err
	}
	return tr, nil
}

// DeleteSolanaTrigger removes a trigger record.
func (s *Service) DeleteSolanaTrigger(ctx context.Context, id string) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	return s.store.deleteSolanaTrigger(ctx, id)
}

// EvaluateSolanaTriggers runs one deterministic evaluation pass across all active Local Sovereign Triggers.
func (s *Service) EvaluateSolanaTriggers(
	ctx context.Context,
	priceLookup func(ctx context.Context, mints []string) map[string]SolanaPricePoint,
	swapExec func(ctx context.Context, trig SolanaTrigger, leg, inMint, outMint, amountHuman string) (string, error),
) (SolanaTriggerEvalSummary, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	var sum SolanaTriggerEvalSummary
	if halted, _, err := s.isKillHalted(ctx); err != nil {
		return sum, err
	} else if halted {
		sum.Halted = true
		return sum, nil
	}

	all, err := s.store.listSolanaTriggers(ctx, "", "")
	if err != nil {
		return sum, err
	}
	live := make([]SolanaTrigger, 0, len(all))
	mintsSet := map[string]bool{}
	mints := make([]string, 0)
	for _, tr := range all {
		if tr.Engine != TriggerEngineLocal {
			continue
		}
		if tr.Status != TriggerStatusActive && tr.Status != TriggerStatusWaitingEntry && tr.Status != TriggerStatusArmedExit {
			continue
		}
		live = append(live, tr)
		if tr.TrackMint != "" && !mintsSet[tr.TrackMint] {
			mintsSet[tr.TrackMint] = true
			mints = append(mints, tr.TrackMint)
		}
	}
	if len(live) == 0 {
		return sum, nil
	}

	var prices map[string]SolanaPricePoint
	if priceLookup != nil && len(mints) > 0 {
		prices = priceLookup(ctx, mints)
	}
	nowSec := s.now().UTC().Unix()

	for _, tr := range live {
		sum.Evaluated++
		if tr.ExpiresAt > 0 && nowSec >= tr.ExpiresAt {
			tr.Status = TriggerStatusExpired
			tr.UpdatedAt = nowSec
			_ = s.store.saveSolanaTrigger(ctx, tr)
			sum.Expired++
			continue
		}

		pt := prices[tr.TrackMint]
		dirty := false
		if pt.PriceUSD > 0 {
			tr.LastPriceUSD = pt.PriceUSD
			dirty = true
		}
		if pt.MarketCapUSD > 0 {
			tr.LastMarketCapUSD = pt.MarketCapUSD
			dirty = true
		}

		var (
			shouldFire bool
			leg        string
			execIn     = tr.InputMint
			execOut    = tr.OutputMint
			execAmt    = tr.AmountHuman
		)

		switch tr.Kind {
		case TriggerKindLimit:
			if tr.TargetMode == TriggerTargetMarketCapUSD {
				if pt.MarketCapUSD > 0 {
					if (tr.Direction == "below" && pt.MarketCapUSD <= tr.TargetMarketCapUSD) ||
						(tr.Direction == "above" && pt.MarketCapUSD >= tr.TargetMarketCapUSD) {
						shouldFire = true
						leg = "limit"
					}
				}
			} else if pt.PriceUSD > 0 {
				if (tr.Direction == "below" && pt.PriceUSD <= tr.TargetPriceUSD) ||
					(tr.Direction == "above" && pt.PriceUSD >= tr.TargetPriceUSD) {
					shouldFire = true
					leg = "limit"
				}
			}

		case TriggerKindTrailingStop:
			if pt.PriceUSD > 0 {
				if pt.PriceUSD > tr.PeakPriceUSD {
					tr.PeakPriceUSD = pt.PriceUSD
					dirty = true
				}
				if tr.PeakPriceUSD > 0 {
					stopLevel := tr.PeakPriceUSD * (1.0 - float64(tr.TrailBps)/10_000.0)
					if pt.PriceUSD <= stopLevel {
						shouldFire = true
						leg = "trailing"
					}
				}
			}

		case TriggerKindOCO:
			if pt.PriceUSD > 0 {
				if tr.TakeProfitPriceUSD > 0 && pt.PriceUSD >= tr.TakeProfitPriceUSD {
					shouldFire = true
					leg = "take_profit"
				} else if tr.StopLossPriceUSD > 0 && pt.PriceUSD <= tr.StopLossPriceUSD {
					shouldFire = true
					leg = "stop_loss"
				}
			}

		case TriggerKindOTOCO:
			if pt.PriceUSD > 0 {
				if tr.Status == TriggerStatusWaitingEntry {
					if (tr.Direction == "below" && pt.PriceUSD <= tr.TargetPriceUSD) ||
						(tr.Direction == "above" && pt.PriceUSD >= tr.TargetPriceUSD) {
						shouldFire = true
						leg = "entry"
					}
				} else if tr.Status == TriggerStatusArmedExit {
					// Exit leg swaps the acquired output token back into input token.
					execIn = tr.OutputMint
					execOut = tr.InputMint
					if tr.TakeProfitPriceUSD > 0 && pt.PriceUSD >= tr.TakeProfitPriceUSD {
						shouldFire = true
						leg = "take_profit"
					} else if tr.StopLossPriceUSD > 0 && pt.PriceUSD <= tr.StopLossPriceUSD {
						shouldFire = true
						leg = "stop_loss"
					}
				}
			}

		case TriggerKindDCA:
			if tr.ExecutedSlices < tr.TotalSlices && nowSec >= tr.NextRunAt {
				shouldFire = true
				leg = fmt.Sprintf("dca_%d_of_%d", tr.ExecutedSlices+1, tr.TotalSlices)
			}
		}

		if !shouldFire {
			if dirty {
				tr.UpdatedAt = nowSec
				_ = s.store.saveSolanaTrigger(ctx, tr)
			}
			continue
		}

		if swapExec == nil {
			continue
		}
		txSig, execErr := swapExec(ctx, tr, leg, execIn, execOut, execAmt)
		tr.UpdatedAt = nowSec
		if execErr != nil {
			tr.LastError = execErr.Error()
			sum.Failed++
			sum.Errors = append(sum.Errors, fmt.Sprintf("%s: %v", tr.ID, execErr))
			// Keep trigger alive on transient execution error unless expired; record error cleanly.
			_ = s.store.saveSolanaTrigger(ctx, tr)
			continue
		}
		tr.LastError = ""
		tr.LastTxSignature = txSig
		tr.TriggeredLeg = leg
		sum.Triggered++

		switch {
		case tr.Kind == TriggerKindOTOCO && leg == "entry":
			tr.Status = TriggerStatusArmedExit
		case tr.Kind == TriggerKindDCA:
			tr.ExecutedSlices++
			if tr.ExecutedSlices >= tr.TotalSlices {
				tr.Status = TriggerStatusFilled
			} else {
				tr.NextRunAt = nowSec + tr.IntervalSeconds
			}
		default:
			tr.Status = TriggerStatusFilled
		}
		_ = s.store.saveSolanaTrigger(ctx, tr)
		if s.cfg.OnAlert != nil {
			s.cfg.OnAlert(ctx, "info", "Solana trigger executed", fmt.Sprintf("%s (%s) leg=%s tx=%s", tr.Kind, tr.WalletHandle, leg, txSig))
		}
	}

	return sum, nil
}
