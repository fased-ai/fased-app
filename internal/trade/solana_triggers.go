package trade

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
)

const (
	TriggerKindLimit        = "limit"
	TriggerKindTrailingStop = "trailing_stop"
	TriggerKindOCO          = "oco"
	TriggerKindOTOCO        = "otoco"
	TriggerKindDCA          = "dca"
	TriggerKindLadder       = "ladder"
	TriggerKindTWAP         = "twap"
	TriggerKindGrid         = "grid"
	TriggerKindRatioGate    = "ratio_gate"
	TriggerKindEjector      = "ejector"
	TriggerKindWhaleCopy    = "whale_copy"

	TriggerEngineLocal               = "local_sovereign"
	TriggerEngineOnchainJupV1        = "onchain_jupiter_v1"
	TriggerEngineOnchainJupRecurring = "onchain_jupiter_recurring"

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

// TriggerRung represents one price/mcap rung inside a Scaled / Ladder trigger.
type TriggerRung struct {
	TargetPriceUSD     float64 `json:"targetPriceUsd,omitempty"`
	TargetMarketCapUSD float64 `json:"targetMarketCapUsd,omitempty"`
	AllocationPct      float64 `json:"allocationPct"` // 1..100, sum <= 100
	Filled             bool    `json:"filled,omitempty"`
	TxSignature        string  `json:"txSignature,omitempty"`
}

// SolanaPricePoint supplies live USD price, market cap, liquidity, and Shield risk signals for trigger evaluation.
type SolanaPricePoint struct {
	PriceUSD              float64
	MarketCapUSD          float64
	LiquidityUSD          float64
	FreezeAuthorityActive bool
	IsSus                 bool
	WhaleAddress          string
	WhaleTradeUSD         float64
	WhaleTradeSide        string // buy | sell
}

// SolanaTrigger is a self-custodial Fased Sovereign Local Trigger (or optional On-Chain Jupiter Trigger V1 order).
type SolanaTrigger struct {
	ID                      string        `json:"id"`
	WalletID                string        `json:"walletId"`
	WalletHandle            string        `json:"walletHandle"`
	Cluster                 string        `json:"cluster,omitempty"`
	Kind                    string        `json:"kind"`   // limit | trailing_stop | oco | otoco | dca | ladder | twap | grid | ratio_gate | ejector
	Engine                  string        `json:"engine"` // local_sovereign | onchain_jupiter_v1 | onchain_jupiter_recurring
	Status                  string        `json:"status"` // active | waiting_entry | armed_exit | paused | filled | cancelled | expired | failed
	InputMint               string        `json:"inputMint"`
	InputSymbol             string        `json:"inputSymbol"`
	InputDecimals           uint8         `json:"inputDecimals"`
	OutputMint              string        `json:"outputMint"`
	OutputSymbol            string        `json:"outputSymbol"`
	OutputDecimals          uint8         `json:"outputDecimals"`
	TrackMint               string        `json:"trackMint"`
	TrackSymbol             string        `json:"trackSymbol,omitempty"`
	AmountHuman             string        `json:"amountHuman"`
	SlippageBps             uint32        `json:"slippageBps"`
	DynamicSlippage         bool          `json:"dynamicSlippage,omitempty"`
	MevProtectMode          string        `json:"mevProtectMode,omitempty"` // standard | jito_turbo | helius_sender
	MevTipLamports          uint64        `json:"mevTipLamports,omitempty"`
	MaxPriorityFeeLamports  uint64        `json:"maxPriorityFeeLamports,omitempty"`
	Direction               string        `json:"direction,omitempty"`  // below | above
	TargetMode              string        `json:"targetMode,omitempty"` // price_usd | market_cap_usd
	TargetPriceUSD          float64       `json:"targetPriceUsd,omitempty"`
	MinPriceUSD             float64       `json:"minPriceUsd,omitempty"`
	MaxPriceUSD             float64       `json:"maxPriceUsd,omitempty"`
	TargetMarketCapUSD      float64       `json:"targetMarketCapUsd,omitempty"`
	TrailBps                uint32        `json:"trailBps,omitempty"`
	PeakPriceUSD            float64       `json:"peakPriceUsd,omitempty"`
	TakeProfitPriceUSD      float64       `json:"takeProfitPriceUsd,omitempty"`
	StopLossPriceUSD        float64       `json:"stopLossPriceUsd,omitempty"`
	EntryPriceUSD           float64       `json:"entryPriceUsd,omitempty"`
	MoveStopToBreakeven     bool          `json:"moveStopToBreakeven,omitempty"`
	LadderRungs             []TriggerRung `json:"ladderRungs,omitempty"`
	TotalSlices             int           `json:"totalSlices,omitempty"`
	ExecutedSlices          int           `json:"executedSlices,omitempty"`
	IntervalSeconds         int64         `json:"intervalSeconds,omitempty"`
	JitterPct               uint32        `json:"jitterPct,omitempty"`
	MaxPriceImpactBps       uint32        `json:"maxPriceImpactBps,omitempty"`
	GridLowerUSD            float64       `json:"gridLowerUsd,omitempty"`
	GridUpperUSD            float64       `json:"gridUpperUsd,omitempty"`
	GridLevels              int           `json:"gridLevels,omitempty"`
	LastGridIndex           int           `json:"lastGridIndex"`
	GateMint                string        `json:"gateMint,omitempty"` // "BTC" or any Solana mint
	GateSymbol              string        `json:"gateSymbol,omitempty"`
	GateDirection           string        `json:"gateDirection,omitempty"` // above | below
	GatePriceUSD            float64       `json:"gatePriceUsd,omitempty"`
	LiquidityDropPct        float64       `json:"liquidityDropPct,omitempty"`
	BaselineLiquidityUSD    float64       `json:"baselineLiquidityUsd,omitempty"`
	FlashDropBps            uint32        `json:"flashDropBps,omitempty"`
	EjectOnFreezeAuthority  bool          `json:"ejectOnFreezeAuthority,omitempty"`
	EjectOnSus              bool          `json:"ejectOnSus,omitempty"`
	WhaleAddress            string        `json:"whaleAddress,omitempty"`
	WhaleLabel              string        `json:"whaleLabel,omitempty"`
	MinWhaleTradeUSD        float64       `json:"minWhaleTradeUsd,omitempty"`
	CopyScalePct            uint32        `json:"copyScalePct,omitempty"` // 1..100
	CopyAction              string        `json:"copyAction,omitempty"`   // mirror_swap | alert_only
	NextRunAt               int64         `json:"nextRunAt,omitempty"`
	FilledOutputAmountHuman string        `json:"filledOutputAmountHuman,omitempty"`
	PendingAction           string        `json:"pendingAction,omitempty"`
	OnchainOrderPubkey      string        `json:"onchainOrderPubkey,omitempty"`
	SkillGrantID            string        `json:"skillGrantId,omitempty"`
	LastPriceUSD            float64       `json:"lastPriceUsd,omitempty"`
	LastMarketCapUSD        float64       `json:"lastMarketCapUsd,omitempty"`
	LastTxSignature         string        `json:"lastTxSignature,omitempty"`
	TriggeredLeg            string        `json:"triggeredLeg,omitempty"`
	LastError               string        `json:"lastError,omitempty"`
	ExpiresAt               int64         `json:"expiresAt,omitempty"`
	CreatedAt               int64         `json:"createdAt"`
	UpdatedAt               int64         `json:"updatedAt"`
}

// CreateSolanaTriggerRequest creates a new Sovereign Local Trigger or optional On-Chain Jupiter Trigger V1 order.
type CreateSolanaTriggerRequest struct {
	WalletID               string        `json:"walletId"`
	WalletHandle           string        `json:"walletHandle,omitempty"`
	Cluster                string        `json:"cluster,omitempty"`
	Kind                   string        `json:"kind"`
	Engine                 string        `json:"engine,omitempty"`
	InputMint              string        `json:"inputMint"`
	InputSymbol            string        `json:"inputSymbol,omitempty"`
	InputDecimals          uint8         `json:"inputDecimals,omitempty"`
	OutputMint             string        `json:"outputMint"`
	OutputSymbol           string        `json:"outputSymbol,omitempty"`
	OutputDecimals         uint8         `json:"outputDecimals,omitempty"`
	TrackMint              string        `json:"trackMint,omitempty"`
	TrackSymbol            string        `json:"trackSymbol,omitempty"`
	AmountHuman            string        `json:"amountHuman"`
	SlippageBps            uint32        `json:"slippageBps,omitempty"`
	DynamicSlippage        bool          `json:"dynamicSlippage,omitempty"`
	MevProtectMode         string        `json:"mevProtectMode,omitempty"`
	MevTipLamports         uint64        `json:"mevTipLamports,omitempty"`
	MaxPriorityFeeLamports uint64        `json:"maxPriorityFeeLamports,omitempty"`
	Direction              string        `json:"direction,omitempty"`
	TargetMode             string        `json:"targetMode,omitempty"`
	TargetPriceUSD         float64       `json:"targetPriceUsd,omitempty"`
	MinPriceUSD            float64       `json:"minPriceUsd,omitempty"`
	MaxPriceUSD            float64       `json:"maxPriceUsd,omitempty"`
	TargetMarketCapUSD     float64       `json:"targetMarketCapUsd,omitempty"`
	TrailBps               uint32        `json:"trailBps,omitempty"`
	PeakPriceUSD           float64       `json:"peakPriceUsd,omitempty"`
	TakeProfitPriceUSD     float64       `json:"takeProfitPriceUsd,omitempty"`
	StopLossPriceUSD       float64       `json:"stopLossPriceUsd,omitempty"`
	EntryPriceUSD          float64       `json:"entryPriceUsd,omitempty"`
	MoveStopToBreakeven    bool          `json:"moveStopToBreakeven,omitempty"`
	LadderRungs            []TriggerRung `json:"ladderRungs,omitempty"`
	TotalSlices            int           `json:"totalSlices,omitempty"`
	IntervalSeconds        int64         `json:"intervalSeconds,omitempty"`
	JitterPct              uint32        `json:"jitterPct,omitempty"`
	MaxPriceImpactBps      uint32        `json:"maxPriceImpactBps,omitempty"`
	GridLowerUSD           float64       `json:"gridLowerUsd,omitempty"`
	GridUpperUSD           float64       `json:"gridUpperUsd,omitempty"`
	GridLevels             int           `json:"gridLevels,omitempty"`
	GateMint               string        `json:"gateMint,omitempty"`
	GateSymbol             string        `json:"gateSymbol,omitempty"`
	GateDirection          string        `json:"gateDirection,omitempty"`
	GatePriceUSD           float64       `json:"gatePriceUsd,omitempty"`
	LiquidityDropPct       float64       `json:"liquidityDropPct,omitempty"`
	BaselineLiquidityUSD   float64       `json:"baselineLiquidityUsd,omitempty"`
	FlashDropBps           uint32        `json:"flashDropBps,omitempty"`
	EjectOnFreezeAuthority bool          `json:"ejectOnFreezeAuthority,omitempty"`
	EjectOnSus             bool          `json:"ejectOnSus,omitempty"`
	WhaleAddress           string        `json:"whaleAddress,omitempty"`
	WhaleLabel             string        `json:"whaleLabel,omitempty"`
	MinWhaleTradeUSD       float64       `json:"minWhaleTradeUsd,omitempty"`
	CopyScalePct           uint32        `json:"copyScalePct,omitempty"`
	CopyAction             string        `json:"copyAction,omitempty"`
	OnchainOrderPubkey     string        `json:"onchainOrderPubkey,omitempty"`
	SkillGrantID           string        `json:"skillGrantId,omitempty"`
	ExpiresAt              int64         `json:"expiresAt,omitempty"`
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

// NormalizeTriggerKind resolves aliases before admission and validation.
func NormalizeTriggerKind(raw string) (string, error) {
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
	case TriggerKindLadder, "scaled":
		return TriggerKindLadder, nil
	case TriggerKindTWAP, "iceberg":
		return TriggerKindTWAP, nil
	case TriggerKindGrid:
		return TriggerKindGrid, nil
	case TriggerKindRatioGate, "cross_asset", "btc_gate":
		return TriggerKindRatioGate, nil
	case TriggerKindEjector, "rug_exit":
		return TriggerKindEjector, nil
	case TriggerKindWhaleCopy, "copy_trade":
		return TriggerKindWhaleCopy, nil
	default:
		return "", fmt.Errorf("unsupported solana trigger kind %q", raw)
	}
}

func normalizeTriggerEngine(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", TriggerEngineLocal, "local":
		return TriggerEngineLocal, nil
	case TriggerEngineOnchainJupV1:
		return TriggerEngineOnchainJupV1, nil
	case TriggerEngineOnchainJupRecurring:
		return TriggerEngineOnchainJupRecurring, nil
	default:
		return "", fmt.Errorf("unsupported solana trigger engine %q", raw)
	}
}

func (s *store) saveSolanaTrigger(ctx context.Context, tr SolanaTrigger) error {
	return s.writeTrigger(ctx, tr, "")
}

// The existing trigger row is the durable escrow intent. Claim a new order
// atomically, independent of the display page and before any signer I/O.
func (s *store) writeTrigger(ctx context.Context, tr SolanaTrigger, action string) error {
	raw, err := json.Marshal(tr)
	if err != nil {
		return err
	}
	return s.riskWrite(ctx, func(tx *sql.Tx) error {
		if action == "cancel" {
			result, e := tx.ExecContext(ctx, `UPDATE solana_triggers SET payload_json=? WHERE id=? AND status=? AND json_extract(payload_json,'$.pendingAction') IS NULL AND json_extract(payload_json,'$.onchainOrderPubkey')=?`, string(raw), tr.ID, TriggerStatusActive, tr.OnchainOrderPubkey)
			if e != nil {
				return e
			}
			if n, e := result.RowsAffected(); e != nil || n != 1 {
				return errors.Join(ErrExecutionUncertain, e)
			}
			return nil
		}
		if action == "create" && tr.OnchainOrderPubkey != "" {
			var conflict bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM solana_triggers
 WHERE COALESCE(json_extract(payload_json,'$.cluster'),'')=?
 AND (json_extract(payload_json,'$.onchainOrderPubkey')=? OR
 (wallet_id=? AND json_extract(payload_json,'$.pendingAction')='create')))`, tr.Cluster, tr.OnchainOrderPubkey, tr.WalletID).Scan(&conflict)
			if err != nil {
				return err
			}
			if conflict {
				return ErrExecutionUncertain
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO solana_triggers (id,wallet_id,kind,engine,status,payload_json,created_at,updated_at)
 VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
 status=excluded.status,payload_json=excluded.payload_json,updated_at=excluded.updated_at`, tr.ID, tr.WalletID, tr.Kind, tr.Engine, tr.Status, string(raw), tr.CreatedAt, tr.UpdatedAt)
		return err
	})
}

func (s *store) getSolanaTrigger(ctx context.Context, id string) (SolanaTrigger, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.readerDB() == nil {
		return SolanaTrigger{}, errors.New("trade store closed")
	}
	var raw string
	err := s.readerDB().QueryRowContext(ctx, `SELECT payload_json FROM solana_triggers WHERE id = ?`, strings.TrimSpace(id)).Scan(&raw)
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

func (s *store) listSolanaTriggers(ctx context.Context, walletID, status string, escrows bool) ([]SolanaTrigger, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.readerDB() == nil {
		return nil, errors.New("trade store closed")
	}
	wid := strings.TrimSpace(walletID)
	st := strings.TrimSpace(status)
	var (
		rows *sql.Rows
		err  error
	)
	switch {
	case escrows:
		rows, err = s.readerDB().QueryContext(ctx, `SELECT payload_json FROM solana_triggers WHERE status=? AND engine IN (?,?) ORDER BY id`, st, TriggerEngineOnchainJupV1, TriggerEngineOnchainJupRecurring)
	case wid != "" && st != "":
		rows, err = s.readerDB().QueryContext(ctx,
			`SELECT payload_json FROM solana_triggers WHERE wallet_id = ? AND status = ? ORDER BY updated_at DESC, id ASC LIMIT 200`,
			wid, st,
		)
	case wid != "":
		rows, err = s.readerDB().QueryContext(ctx,
			`SELECT payload_json FROM solana_triggers WHERE wallet_id = ? ORDER BY updated_at DESC, id ASC LIMIT 200`,
			wid,
		)
	case st != "":
		rows, err = s.readerDB().QueryContext(ctx,
			`SELECT payload_json FROM solana_triggers WHERE status = ? ORDER BY updated_at DESC, id ASC LIMIT 200`,
			st,
		)
	default:
		rows, err = s.readerDB().QueryContext(ctx,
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
		if e := json.Unmarshal([]byte(raw), &tr); e != nil {
			return nil, e
		}
		out = append(out, tr)
	}
	return out, rows.Err()
}

func (s *store) deleteSolanaTrigger(ctx context.Context, id string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("trade store closed")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM solana_triggers WHERE id = ?`, strings.TrimSpace(id))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrTriggerNotFound
	}
	return nil
}

// ValidateSolanaTriggerRequest checks kill-switch and all schema/bounds invariants before any
// external on-chain escrow transaction is broadcast.
func (s *Service) ValidateSolanaTriggerRequest(ctx context.Context, req CreateSolanaTriggerRequest) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	_, err := s.buildValidatedSolanaTriggerLocked(ctx, req)
	return err
}

// CreateSolanaTrigger validates and persists a Sovereign Local Trigger or optional On-Chain Jupiter Trigger V1 order.
func (s *Service) CreateSolanaTrigger(ctx context.Context, req CreateSolanaTriggerRequest) (SolanaTrigger, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	tr, err := s.buildValidatedSolanaTriggerLocked(ctx, req)
	if err != nil {
		return SolanaTrigger{}, err
	}
	if (tr.Engine != TriggerEngineLocal) != (tr.OnchainOrderPubkey != "") {
		return SolanaTrigger{}, errors.New("on-chain triggers require a bound order, local triggers cannot have one")
	}
	if err := s.store.writeTrigger(ctx, tr, "create"); err != nil {
		return SolanaTrigger{}, err
	}
	return tr, nil
}

// ExecuteEscrow records the provider order before dispatch. A missing result
// leaves a visible pending action for readback, never a second submission.
func (s *Service) ExecuteEscrow(ctx context.Context, req CreateSolanaTriggerRequest, cancelID string, send func(context.Context) (string, bool, error)) (SolanaTrigger, error) {
	var tr SolanaTrigger
	if send == nil || req.OnchainOrderPubkey == "" {
		return tr, ErrRiskRejected
	}
	s.opMu.Lock()
	var err error
	create := cancelID == ""
	if create {
		tr, err = s.buildValidatedSolanaTriggerLocked(ctx, req)
		if err == nil && (tr.Engine == TriggerEngineLocal || tr.OnchainOrderPubkey == "") {
			err = ErrRiskRejected
		}
		tr.PendingAction = "create"
	} else {
		tr, err = s.store.mutableSolanaTrigger(ctx, cancelID)
		if err == nil && (tr.Engine == TriggerEngineLocal || tr.WalletID != req.WalletID || tr.OnchainOrderPubkey != req.OnchainOrderPubkey || tr.Status != TriggerStatusActive || tr.PendingAction != "") {
			err = ErrExecutionUncertain
		}
		tr.PendingAction = "cancel"
	}
	if err == nil {
		err = s.store.writeTrigger(ctx, tr, tr.PendingAction)
	}
	s.opMu.Unlock()
	if err != nil {
		return SolanaTrigger{}, err
	}
	sig, confirmed, dispatchErr := send(ctx)
	if errors.Is(dispatchErr, ErrExecutionUncertain) || dispatchErr != nil && sig != "" || dispatchErr == nil && strings.TrimSpace(sig) == "" {
		return tr, errors.Join(ErrExecutionUncertain, dispatchErr)
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	s.opMu.Lock()
	defer s.opMu.Unlock()
	latest, err := s.store.getSolanaTrigger(finish, tr.ID)
	if err != nil {
		return tr, errors.Join(ErrExecutionUncertain, err)
	}
	if latest.PendingAction != tr.PendingAction || latest.Status != tr.Status {
		return latest, ErrExecutionUncertain
	}
	tr.UpdatedAt = s.now().Unix()
	if dispatchErr != nil {
		tr.PendingAction = ""
		if create {
			tr.Status = TriggerStatusFailed
		}
	} else {
		tr.LastTxSignature = sig
		if confirmed {
			tr.PendingAction = ""
			if !create {
				tr.Status = TriggerStatusCancelled
			}
		}
	}
	if err := s.store.saveSolanaTrigger(finish, tr); err != nil {
		return tr, errors.Join(ErrExecutionUncertain, err)
	}
	return tr, dispatchErr
}

func (s *Service) buildValidatedSolanaTriggerLocked(ctx context.Context, req CreateSolanaTriggerRequest) (SolanaTrigger, error) {
	if halted, ks, err := s.isKillHalted(ctx); err != nil {
		return SolanaTrigger{}, err
	} else if halted {
		return SolanaTrigger{}, fmt.Errorf("%w: %s", ErrKillSwitchActive, ks.Reason)
	}

	kind, err := NormalizeTriggerKind(req.Kind)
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
	if engine == TriggerEngineOnchainJupRecurring && kind != TriggerKindDCA {
		return SolanaTrigger{}, errors.New("on-chain Jupiter Recurring only supports DCA orders")
	}
	if req.MinPriceUSD < 0 || req.MaxPriceUSD < 0 || (req.MinPriceUSD > 0 && req.MaxPriceUSD > 0 && req.MaxPriceUSD <= req.MinPriceUSD) {
		return SolanaTrigger{}, errors.New("maxPriceUsd must be greater than minPriceUsd when both bounds are set")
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
	if slippage > 2500 {
		return SolanaTrigger{}, errors.New("slippageBps exceeds safety ceiling 2500")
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
	case TriggerKindLadder:
		if len(req.LadderRungs) < 2 || len(req.LadderRungs) > 8 {
			return SolanaTrigger{}, errors.New("ladder requires between 2 and 8 rungs")
		}
		var sumPct float64
		for i, rg := range req.LadderRungs {
			if rg.AllocationPct <= 0 || rg.AllocationPct > 100 {
				return SolanaTrigger{}, fmt.Errorf("rung %d allocationPct must be between 1 and 100", i+1)
			}
			if targetMode == TriggerTargetMarketCapUSD {
				if rg.TargetMarketCapUSD <= 0 {
					return SolanaTrigger{}, fmt.Errorf("rung %d requires positive targetMarketCapUsd", i+1)
				}
			} else if rg.TargetPriceUSD <= 0 {
				return SolanaTrigger{}, fmt.Errorf("rung %d requires positive targetPriceUsd", i+1)
			}
			sumPct += rg.AllocationPct
		}
		if sumPct > 100.01 {
			return SolanaTrigger{}, errors.New("sum of ladder rung allocations cannot exceed 100%")
		}
	case TriggerKindTWAP:
		if req.TotalSlices < 2 || req.TotalSlices > 100 {
			return SolanaTrigger{}, errors.New("totalSlices must be between 2 and 100 for TWAP")
		}
		if req.IntervalSeconds < 15 || req.IntervalSeconds > 30*86400 {
			return SolanaTrigger{}, errors.New("intervalSeconds must be between 15s and 30d for TWAP")
		}
		if req.JitterPct > 40 {
			return SolanaTrigger{}, errors.New("jitterPct cannot exceed 40%")
		}
	case TriggerKindGrid:
		if req.GridLowerUSD <= 0 || req.GridUpperUSD <= req.GridLowerUSD {
			return SolanaTrigger{}, errors.New("grid requires positive gridLowerUsd < gridUpperUsd")
		}
		if req.GridLevels < 3 || req.GridLevels > 20 {
			return SolanaTrigger{}, errors.New("gridLevels must be between 3 and 20")
		}
	case TriggerKindRatioGate:
		if strings.TrimSpace(req.GateMint) == "" || req.GatePriceUSD <= 0 {
			return SolanaTrigger{}, errors.New("ratio_gate requires gateMint (e.g. BTC) and positive gatePriceUsd")
		}
		if targetMode == TriggerTargetMarketCapUSD {
			if req.TargetMarketCapUSD <= 0 {
				return SolanaTrigger{}, errors.New("targetMarketCapUsd must be positive")
			}
		} else if req.TargetPriceUSD <= 0 {
			return SolanaTrigger{}, errors.New("targetPriceUsd must be positive")
		}
	case TriggerKindEjector:
		if req.LiquidityDropPct <= 0 && req.FlashDropBps == 0 && !req.EjectOnFreezeAuthority && !req.EjectOnSus {
			return SolanaTrigger{}, errors.New("ejector requires at least one defense rule (liquidityDropPct, flashDropBps, ejectOnFreezeAuthority, or ejectOnSus)")
		}
		if req.LiquidityDropPct > 95 {
			return SolanaTrigger{}, errors.New("liquidityDropPct must be <= 95")
		}
		if req.FlashDropBps > 9000 {
			return SolanaTrigger{}, errors.New("flashDropBps must be <= 9000")
		}
	case TriggerKindWhaleCopy:
		wAddr := strings.TrimSpace(req.WhaleAddress)
		if len(wAddr) < 32 || len(wAddr) > 48 {
			return SolanaTrigger{}, errors.New("whale_copy trigger requires a valid Solana whaleAddress")
		}
		req.CopyAction = strings.ToLower(strings.TrimSpace(req.CopyAction))
		if req.CopyAction != "alert_only" && req.CopyAction != "mirror_swap" {
			return SolanaTrigger{}, errors.New("whale_copy requires explicit alert_only or mirror_swap")
		}
		if req.MinWhaleTradeUSD <= 0 || math.IsNaN(req.MinWhaleTradeUSD) || math.IsInf(req.MinWhaleTradeUSD, 0) {
			return SolanaTrigger{}, errors.New("whale_copy trigger requires minWhaleTradeUsd > 0")
		}
		if req.CopyScalePct == 0 {
			req.CopyScalePct = 25
		}
		if req.CopyScalePct > 100 {
			return SolanaTrigger{}, errors.New("copyScalePct must be 1..100")
		}
	}

	mevMode := strings.ToLower(strings.TrimSpace(req.MevProtectMode))
	switch mevMode {
	case "jito_turbo", "helius_sender":
	default:
		mevMode = "standard"
	}
	gateDir := strings.ToLower(strings.TrimSpace(req.GateDirection))
	if gateDir != "below" && gateDir != "above" {
		gateDir = "above"
	}
	rungsCopy := make([]TriggerRung, len(req.LadderRungs))
	copy(rungsCopy, req.LadderRungs)

	trackMint := strings.TrimSpace(req.TrackMint)
	if trackMint == "" {
		trackMint = outMint
	}
	handle := strings.TrimSpace(req.WalletHandle)
	if handle == "" {
		handle = "@wallet:" + wid
	}
	tr := SolanaTrigger{
		ID:                     newTriggerID(),
		WalletID:               wid,
		WalletHandle:           handle,
		Cluster:                strings.TrimSpace(req.Cluster),
		Kind:                   kind,
		Engine:                 engine,
		Status:                 status,
		InputMint:              inMint,
		InputSymbol:            strings.TrimSpace(req.InputSymbol),
		InputDecimals:          req.InputDecimals,
		OutputMint:             outMint,
		OutputSymbol:           strings.TrimSpace(req.OutputSymbol),
		OutputDecimals:         req.OutputDecimals,
		TrackMint:              trackMint,
		TrackSymbol:            strings.TrimSpace(req.TrackSymbol),
		AmountHuman:            amtStr,
		SlippageBps:            slippage,
		DynamicSlippage:        req.DynamicSlippage,
		MevProtectMode:         mevMode,
		MevTipLamports:         req.MevTipLamports,
		MaxPriorityFeeLamports: req.MaxPriorityFeeLamports,
		Direction:              dir,
		TargetMode:             targetMode,
		TargetPriceUSD:         req.TargetPriceUSD,
		MinPriceUSD:            req.MinPriceUSD,
		MaxPriceUSD:            req.MaxPriceUSD,
		TargetMarketCapUSD:     req.TargetMarketCapUSD,
		TrailBps:               req.TrailBps,
		PeakPriceUSD:           req.PeakPriceUSD,
		TakeProfitPriceUSD:     req.TakeProfitPriceUSD,
		StopLossPriceUSD:       req.StopLossPriceUSD,
		EntryPriceUSD:          req.EntryPriceUSD,
		MoveStopToBreakeven:    req.MoveStopToBreakeven,
		LadderRungs:            rungsCopy,
		TotalSlices:            req.TotalSlices,
		IntervalSeconds:        req.IntervalSeconds,
		JitterPct:              req.JitterPct,
		MaxPriceImpactBps:      req.MaxPriceImpactBps,
		GridLowerUSD:           req.GridLowerUSD,
		GridUpperUSD:           req.GridUpperUSD,
		GridLevels:             req.GridLevels,
		LastGridIndex:          -1,
		GateMint:               strings.TrimSpace(req.GateMint),
		GateSymbol:             strings.TrimSpace(req.GateSymbol),
		GateDirection:          gateDir,
		GatePriceUSD:           req.GatePriceUSD,
		LiquidityDropPct:       req.LiquidityDropPct,
		BaselineLiquidityUSD:   req.BaselineLiquidityUSD,
		FlashDropBps:           req.FlashDropBps,
		EjectOnFreezeAuthority: req.EjectOnFreezeAuthority,
		EjectOnSus:             req.EjectOnSus,
		WhaleAddress:           strings.TrimSpace(req.WhaleAddress),
		WhaleLabel:             strings.TrimSpace(req.WhaleLabel),
		MinWhaleTradeUSD:       req.MinWhaleTradeUSD,
		CopyScalePct:           req.CopyScalePct,
		CopyAction:             req.CopyAction,
		OnchainOrderPubkey:     strings.TrimSpace(req.OnchainOrderPubkey),
		SkillGrantID:           strings.TrimSpace(req.SkillGrantID),
		ExpiresAt:              req.ExpiresAt,
		CreatedAt:              nowSec,
		UpdatedAt:              nowSec,
	}
	if kind == TriggerKindDCA || kind == TriggerKindTWAP {
		tr.NextRunAt = nowSec + tr.IntervalSeconds
	}
	return tr, nil
}

// ListSolanaTriggers returns persisted Solana triggers filtered optionally by walletId and status.
func (s *Service) ListSolanaTriggers(ctx context.Context, walletID, status string) ([]SolanaTrigger, error) {
	return s.store.listSolanaTriggers(ctx, walletID, status, false)
}

// GetSolanaTrigger retrieves one Solana trigger by ID.
func (s *Service) GetSolanaTrigger(ctx context.Context, id string) (SolanaTrigger, error) {
	return s.store.getSolanaTrigger(ctx, id)
}

// UpdateSolanaTrigger performs a $0-gas live edit on a local sovereign trigger.
func (s *Service) UpdateSolanaTrigger(ctx context.Context, id string, patch UpdateSolanaTriggerRequest) (SolanaTrigger, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	tr, err := s.store.mutableSolanaTrigger(ctx, id)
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
	if patch.SlippageBps != nil && *patch.SlippageBps > 0 && *patch.SlippageBps <= 2500 {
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

	tr, err := s.store.mutableSolanaTrigger(ctx, id)
	if err != nil {
		return SolanaTrigger{}, err
	}
	if tr.Engine != TriggerEngineLocal {
		if tr.Status == TriggerStatusActive || tr.PendingAction != "" {
			return tr, ErrExecutionUncertain
		}
		return tr, nil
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

// DeleteSolanaTrigger removes a trigger record, refusing to orphan active on-chain escrows.
func (s *Service) DeleteSolanaTrigger(ctx context.Context, id string) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	tr, err := s.store.mutableSolanaTrigger(ctx, id)
	if err != nil {
		return err
	}
	if (tr.Engine == TriggerEngineOnchainJupV1 || tr.Engine == TriggerEngineOnchainJupRecurring) &&
		tr.Status == TriggerStatusActive && strings.TrimSpace(tr.OnchainOrderPubkey) != "" {
		return errors.New("cancel active on-chain escrow order before deleting")
	}
	return s.store.deleteSolanaTrigger(ctx, id)
}

// ReconcileOnchainSolanaTriggers reconciles active on-chain Jupiter Trigger V1 orders
// against external order state (filled, cancelled, or expired) and persists transitions.
func (s *Service) ReconcileOnchainSolanaTriggers(
	ctx context.Context,
	check func(ctx context.Context, tr SolanaTrigger) (status, fillSig, reason string, err error),
) (int, error) {
	// Provider reads may block. Do not hold the global order/stop lock over I/O.
	all, err := s.store.listSolanaTriggers(ctx, "", TriggerStatusActive, true)
	if err != nil {
		return 0, err
	}
	updated := 0
	var failures error
	for _, tr := range all {
		if ctx.Err() != nil {
			return updated, errors.Join(failures, ctx.Err())
		}
		var status, sig, reason string
		if check != nil {
			status, sig, reason, err = check(ctx, tr)
			if err != nil {
				failures = errors.Join(failures, err)
				continue
			}
		}
		if status == "" && check == nil && tr.PendingAction == "" && tr.ExpiresAt > 0 && s.now().Unix() >= tr.ExpiresAt {
			status, reason = TriggerStatusExpired, "expired past expiresAt"
		}
		switch status {
		case TriggerStatusActive:
			if tr.PendingAction != "create" {
				continue
			}
		case TriggerStatusFilled:
			if strings.TrimSpace(sig) == "" {
				failures = errors.Join(failures, ErrExecutionUncertain)
				continue
			}
		case TriggerStatusCancelled, TriggerStatusExpired:
		default:
			continue
		}
		s.opMu.Lock()
		latest, e := s.store.getSolanaTrigger(ctx, tr.ID)
		if e == nil && latest.Status == TriggerStatusActive && latest.PendingAction == tr.PendingAction && latest.OnchainOrderPubkey == tr.OnchainOrderPubkey {
			latest.Status, latest.PendingAction = status, ""
			if sig = strings.TrimSpace(sig); sig != "" {
				latest.LastTxSignature = sig
			}
			latest.TriggeredLeg, latest.LastError, latest.UpdatedAt = "onchain_reconcile", strings.TrimSpace(reason), s.now().Unix()
			e = s.store.saveSolanaTrigger(ctx, latest)
			if e == nil {
				updated++
			}
		}
		s.opMu.Unlock()
		failures = errors.Join(failures, e)
	}
	return updated, failures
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

	all, err := s.store.listSolanaTriggers(ctx, "", "", false)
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
		if tr.GateMint != "" && !mintsSet[tr.GateMint] {
			mintsSet[tr.GateMint] = true
			mints = append(mints, tr.GateMint)
		}
		if tr.Kind == TriggerKindOTOCO || tr.Kind == TriggerKindGrid {
			if tr.InputMint != "" && !mintsSet[tr.InputMint] {
				mintsSet[tr.InputMint] = true
				mints = append(mints, tr.InputMint)
			}
			if tr.OutputMint != "" && !mintsSet[tr.OutputMint] {
				mintsSet[tr.OutputMint] = true
				mints = append(mints, tr.OutputMint)
			}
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
		original := tr
		current, err := s.store.getSolanaTrigger(ctx, tr.ID)
		if err != nil {
			return sum, err
		}
		if !reflect.DeepEqual(original, current) {
			continue
		}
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
			shouldFire  bool
			leg         string
			execIn      = tr.InputMint
			execOut     = tr.OutputMint
			execAmt     = tr.AmountHuman
			hitRungIdx  = -1
			nextGridIdx = tr.LastGridIndex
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
					// Exit leg swaps the acquired output token quantity (not input-mint AmountHuman) back into input token.
					execIn = tr.OutputMint
					execOut = tr.InputMint
					execAmt = resolveReverseLegAmount(tr, prices)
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
				inBounds := true
				if tr.MinPriceUSD > 0 && (pt.PriceUSD <= 0 || pt.PriceUSD < tr.MinPriceUSD) {
					inBounds = false
				}
				if tr.MaxPriceUSD > 0 && (pt.PriceUSD <= 0 || pt.PriceUSD > tr.MaxPriceUSD) {
					inBounds = false
				}
				if inBounds {
					shouldFire = true
					leg = fmt.Sprintf("dca_%d_of_%d", tr.ExecutedSlices+1, tr.TotalSlices)
				}
			}

		case TriggerKindLadder:
			if pt.PriceUSD > 0 || pt.MarketCapUSD > 0 {
				if tr.StopLossPriceUSD > 0 && pt.PriceUSD > 0 && pt.PriceUSD <= tr.StopLossPriceUSD {
					var remPct float64
					for _, rg := range tr.LadderRungs {
						if !rg.Filled {
							remPct += rg.AllocationPct
						}
					}
					if remPct > 0 {
						shouldFire = true
						leg = "ladder_stop_loss"
						execAmt = scaleHumanAmountForDecimals(tr.AmountHuman, remPct/100.0, tr.InputDecimals)
					}
				} else {
					for i, rg := range tr.LadderRungs {
						if rg.Filled {
							continue
						}
						hit := false
						if tr.TargetMode == TriggerTargetMarketCapUSD {
							hit = pt.MarketCapUSD > 0 && ((tr.Direction == "below" && pt.MarketCapUSD <= rg.TargetMarketCapUSD) ||
								(tr.Direction == "above" && pt.MarketCapUSD >= rg.TargetMarketCapUSD))
						} else {
							hit = pt.PriceUSD > 0 && ((tr.Direction == "below" && pt.PriceUSD <= rg.TargetPriceUSD) ||
								(tr.Direction == "above" && pt.PriceUSD >= rg.TargetPriceUSD))
						}
						if hit {
							shouldFire = true
							hitRungIdx = i
							leg = fmt.Sprintf("ladder_rung_%d_of_%d", i+1, len(tr.LadderRungs))
							execAmt = scaleHumanAmountForDecimals(tr.AmountHuman, rg.AllocationPct/100.0, tr.InputDecimals)
							break
						}
					}
				}
			}

		case TriggerKindTWAP:
			if tr.ExecutedSlices < tr.TotalSlices && nowSec >= tr.NextRunAt {
				shouldFire = true
				sliceFrac := 1.0 / float64(tr.TotalSlices)
				if tr.JitterPct > 0 && tr.ExecutedSlices < tr.TotalSlices-1 {
					// Deterministic bounded jitter so size varies naturally across slices without randomness flakes.
					sign := 1.0
					if tr.ExecutedSlices%2 == 1 {
						sign = -1.0
					}
					sliceFrac = sliceFrac * (1.0 + sign*(float64(tr.JitterPct)/200.0))
				}
				execAmt = scaleHumanAmountForDecimals(tr.AmountHuman, sliceFrac, tr.InputDecimals)
				leg = fmt.Sprintf("twap_%d_of_%d", tr.ExecutedSlices+1, tr.TotalSlices)
			}

		case TriggerKindGrid:
			if pt.PriceUSD > 0 && tr.GridUpperUSD > tr.GridLowerUSD && tr.GridLevels >= 3 {
				step := (tr.GridUpperUSD - tr.GridLowerUSD) / float64(tr.GridLevels-1)
				rawIdx := int(math.Floor((pt.PriceUSD - tr.GridLowerUSD) / step))
				if rawIdx < 0 {
					rawIdx = 0
				}
				if rawIdx >= tr.GridLevels {
					rawIdx = tr.GridLevels - 1
				}
				if tr.LastGridIndex < 0 {
					tr.LastGridIndex = rawIdx
					dirty = true
				} else if rawIdx < tr.LastGridIndex {
					shouldFire = true
					nextGridIdx = rawIdx
					execIn = tr.InputMint
					execOut = tr.OutputMint
					leg = fmt.Sprintf("grid_buy_L%d", rawIdx)
				} else if rawIdx > tr.LastGridIndex {
					shouldFire = true
					nextGridIdx = rawIdx
					execIn = tr.OutputMint
					execOut = tr.InputMint
					execAmt = resolveReverseLegAmount(tr, prices)
					leg = fmt.Sprintf("grid_sell_L%d", rawIdx)
				}
			}

		case TriggerKindRatioGate:
			gatePt := prices[tr.GateMint]
			gateOK := gatePt.PriceUSD > 0 && ((tr.GateDirection == "above" && gatePt.PriceUSD >= tr.GatePriceUSD) ||
				(tr.GateDirection == "below" && gatePt.PriceUSD <= tr.GatePriceUSD))
			if gateOK {
				primaryOK := false
				if tr.TargetMode == TriggerTargetMarketCapUSD {
					primaryOK = pt.MarketCapUSD > 0 && ((tr.Direction == "below" && pt.MarketCapUSD <= tr.TargetMarketCapUSD) ||
						(tr.Direction == "above" && pt.MarketCapUSD >= tr.TargetMarketCapUSD))
				} else {
					primaryOK = pt.PriceUSD > 0 && ((tr.Direction == "below" && pt.PriceUSD <= tr.TargetPriceUSD) ||
						(tr.Direction == "above" && pt.PriceUSD >= tr.TargetPriceUSD))
				}
				if primaryOK {
					shouldFire = true
					leg = "ratio_gate_" + strings.ToLower(firstTriggerStr(tr.GateSymbol, tr.GateMint))
				}
			}

		case TriggerKindEjector:
			if pt.PriceUSD > 0 && pt.PriceUSD > tr.PeakPriceUSD {
				tr.PeakPriceUSD = pt.PriceUSD
				dirty = true
			}
			if pt.LiquidityUSD > 0 && tr.BaselineLiquidityUSD <= 0 {
				tr.BaselineLiquidityUSD = pt.LiquidityUSD
				dirty = true
			}
			switch {
			case tr.EjectOnFreezeAuthority && pt.FreezeAuthorityActive:
				shouldFire = true
				leg = "ejector_freeze_authority"
			case tr.EjectOnSus && pt.IsSus:
				shouldFire = true
				leg = "ejector_shield_sus"
			case tr.LiquidityDropPct > 0 && tr.BaselineLiquidityUSD > 0 && pt.LiquidityUSD > 0 &&
				pt.LiquidityUSD <= tr.BaselineLiquidityUSD*(1.0-tr.LiquidityDropPct/100.0):
				shouldFire = true
				leg = "ejector_liquidity_drop"
			case tr.FlashDropBps > 0 && tr.PeakPriceUSD > 0 && pt.PriceUSD > 0 &&
				pt.PriceUSD <= tr.PeakPriceUSD*(1.0-float64(tr.FlashDropBps)/10_000.0):
				shouldFire = true
				leg = "ejector_flash_crash"
			}

		case TriggerKindWhaleCopy:
			// A mint price alone cannot identify the watched account or authorize a swap.
			if tr.WhaleAddress == "" || pt.WhaleAddress != tr.WhaleAddress || pt.WhaleTradeSide != "buy" ||
				!(tr.MinWhaleTradeUSD > 0 && pt.WhaleTradeUSD >= tr.MinWhaleTradeUSD) || math.IsInf(pt.WhaleTradeUSD, 0) {
				continue
			}
			switch tr.CopyAction {
			case "alert_only":
				tr.Status, tr.TriggeredLeg, tr.UpdatedAt = TriggerStatusPaused, "whale_copy_alert_only", nowSec
				if err := s.store.saveSolanaTrigger(ctx, tr); err != nil {
					return sum, err
				}
				sum.Triggered++
				continue
			case "mirror_swap":
				shouldFire = true
				leg = "whale_copy_mirror_swap"
			}
		}

		if !shouldFire {
			if dirty {
				tr.UpdatedAt = nowSec
				_ = s.store.saveSolanaTrigger(ctx, tr)
			}
			continue
		}

		if (tr.Kind == TriggerKindOTOCO && leg != "entry" || tr.Kind == TriggerKindGrid && strings.HasPrefix(leg, "grid_sell_")) && execAmt == "" {
			sum.Failed++
			sum.Errors = append(sum.Errors, tr.ID+": measured exit quantity unavailable")
			continue
		}
		if swapExec == nil {
			continue
		}
		if halted, _, err := s.isKillHalted(ctx); err != nil || halted {
			sum.Halted = halted
			return sum, err
		}
		id := "trigger:" + tr.ID
		err = s.store.riskWrite(ctx, func(tx *sql.Tx) error {
			return claimAttempt(ctx, tx, id, tr.WalletID, "solana", tr.TrackMint, "trigger", nowSec)
		})
		if errors.Is(err, ErrExecutionUncertain) {
			sum.Errors = append(sum.Errors, tr.ID+": prior execution needs reconciliation")
			sum.Failed++
			continue
		}
		if err != nil {
			return sum, err
		}
		// Stop and unrelated orders must proceed during custody and provider I/O.
		rawSig, execErr := func() (string, error) {
			s.opMu.Unlock()
			defer s.opMu.Lock()
			return swapExec(ctx, tr, leg, execIn, execOut, execAmt)
		}()
		current, err = s.store.getSolanaTrigger(ctx, tr.ID)
		if err != nil || !reflect.DeepEqual(original, current) {
			return sum, errors.Join(ErrExecutionUncertain, err)
		}
		if execErr == nil && (tr.Kind == TriggerKindOTOCO && leg == "entry" || tr.Kind == TriggerKindGrid && strings.HasPrefix(leg, "grid_buy_")) {
			sig, out := splitSwapExecResult(rawSig)
			if n, ok := Decimal(out); sig == "" || !ok || n.Sign() <= 0 {
				execErr = ErrExecutionUncertain
			}
		}
		if strings.TrimSpace(rawSig) == "" && execErr == nil {
			execErr = ErrExecutionUncertain
		}

		tr.UpdatedAt = nowSec
		if execErr != nil {
			tr.LastError = execErr.Error()
			sum.Failed++
			sum.Errors = append(sum.Errors, fmt.Sprintf("%s: %v", tr.ID, execErr))
			if errors.Is(execErr, ErrExecutionUncertain) {
				tr.Status = TriggerStatusPaused
				tr.LastTxSignature, _ = splitSwapExecResult(rawSig)
				tr.TriggeredLeg = leg
			}
			if err := s.finishTriggerAttempt(ctx, tr, id, !errors.Is(execErr, ErrExecutionUncertain)); err != nil {
				return sum, err
			}
			continue
		}
		txSig, filledOutHuman := splitSwapExecResult(rawSig)
		tr.LastError = ""
		tr.LastTxSignature = txSig
		tr.TriggeredLeg = leg
		sum.Triggered++

		switch {
		case tr.Kind == TriggerKindOTOCO && leg == "entry":
			tr.Status = TriggerStatusArmedExit
			tr.FilledOutputAmountHuman = filledOutHuman
		case tr.Kind == TriggerKindDCA || tr.Kind == TriggerKindTWAP:
			tr.ExecutedSlices++
			if tr.ExecutedSlices >= tr.TotalSlices {
				tr.Status = TriggerStatusFilled
			} else {
				stepSec := tr.IntervalSeconds
				if tr.Kind == TriggerKindTWAP && tr.JitterPct > 0 {
					sign := int64(1)
					if tr.ExecutedSlices%2 == 1 {
						sign = -1
					}
					delta := (stepSec * int64(tr.JitterPct)) / 200
					stepSec += sign * delta
					if stepSec < 10 {
						stepSec = 10
					}
				}
				tr.NextRunAt = nowSec + stepSec
			}
		case tr.Kind == TriggerKindLadder && hitRungIdx >= 0 && hitRungIdx < len(tr.LadderRungs):
			tr.fillRung(hitRungIdx, txSig)
		case tr.Kind == TriggerKindGrid:
			tr.LastGridIndex = nextGridIdx
			tr.ExecutedSlices++
			if strings.HasPrefix(leg, "grid_buy_") {
				tr.FilledOutputAmountHuman = filledOutHuman
			} else {
				tr.FilledOutputAmountHuman = ""
			}
			if tr.TotalSlices > 0 && tr.ExecutedSlices >= tr.TotalSlices {
				tr.Status = TriggerStatusFilled
			}
		default:
			tr.Status = TriggerStatusFilled
		}
		if err := s.finishTriggerAttempt(ctx, tr, id, true); err != nil {
			return sum, err
		}
		s.emitTradeAlert(ctx, TradeNotification{
			Category: "order", EventKey: "fills", Title: "Solana trigger executed",
			Body: fmt.Sprintf("%s (%s) leg=%s tx=%s", tr.Kind, tr.WalletHandle, leg, txSig),
		})
	}

	return sum, nil
}

func scaleHumanAmountForDecimals(raw string, factor float64, decimals uint8) string {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || v <= 0 || factor <= 0 {
		return strings.TrimSpace(raw)
	}
	return formatTrimmedTriggerAmountForDecimals(v*factor, decimals)
}

func splitSwapExecResult(raw string) (sig string, filledOut string) {
	if idx := strings.Index(raw, "|out="); idx >= 0 {
		return strings.TrimSpace(raw[:idx]), strings.TrimSpace(raw[idx+len("|out="):])
	}
	return strings.TrimSpace(raw), ""
}

func resolveReverseLegAmount(tr SolanaTrigger, _ map[string]SolanaPricePoint) string {
	if n, ok := Decimal(tr.FilledOutputAmountHuman); ok && n.Sign() > 0 {
		return tr.FilledOutputAmountHuman
	}
	return ""
}

func formatTrimmedTriggerAmountForDecimals(v float64, decimals uint8) string {
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return ""
	}
	prec := 6
	if decimals < 6 {
		prec = int(decimals)
	}
	s := strconv.FormatFloat(v, 'f', prec, 64)
	if prec > 0 {
		s = strings.TrimRight(s, "0")
		s = strings.TrimRight(s, ".")
	}
	if s == "" || s == "0" {
		if prec == 0 {
			return "1"
		}
		return "0." + strings.Repeat("0", prec-1) + "1"
	}
	return s
}

func firstTriggerStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}

func (s *Service) finishTriggerAttempt(ctx context.Context, tr SolanaTrigger, id string, release bool) error {
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := s.store.saveSolanaTrigger(finish, tr); err != nil {
		return errors.Join(ErrExecutionUncertain, err)
	}
	if release {
		return s.store.release(finish, id)
	}
	return nil
}

// A paused, uncertain trigger is the durable link to its custody receipt.
// Editing or deleting it would make a later confirmation unmatchable.
func (st *store) mutableSolanaTrigger(ctx context.Context, id string) (SolanaTrigger, error) {
	tr, err := st.getSolanaTrigger(ctx, id)
	if err != nil {
		return SolanaTrigger{}, err
	}
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return SolanaTrigger{}, errors.New("trade store closed")
	}
	var pending bool
	if err = st.readerDB().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM trade_reservations WHERE id=? AND kind='trigger')", "trigger:"+tr.ID).Scan(&pending); err != nil {
		return SolanaTrigger{}, err
	}
	if pending {
		return SolanaTrigger{}, ErrExecutionUncertain
	}
	return tr, nil
}

func (tr *SolanaTrigger) fillRung(idx int, txSig string) {
	tr.LadderRungs[idx].Filled = true
	tr.LadderRungs[idx].TxSignature = txSig
	if idx == 0 && tr.MoveStopToBreakeven && tr.EntryPriceUSD > 0 {
		if tr.StopLossPriceUSD < tr.EntryPriceUSD {
			tr.StopLossPriceUSD = tr.EntryPriceUSD
		}
	}
	allFilled := true
	for _, rg := range tr.LadderRungs {
		if !rg.Filled {
			allFilled = false
			break
		}
	}
	if allFilled {
		tr.Status = TriggerStatusFilled
	}
}
