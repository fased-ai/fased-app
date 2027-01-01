package tradeexec

import (
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"sync"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/predictions"
)

type PredictionKeys struct {
	mu           sync.Mutex
	Dir          string
	Seal         func(string, string, string) (*providersecrets.SealedValue, error)
	Unseal       func(string, string, *providersecrets.SealedValue) (string, error)
	WritePrivate func(string, any) error
}

type polymarketL2StoreDoc struct {
	Version int                                `json:"version"`
	Entries map[string]sealedPolymarketL2Entry `json:"entries"`
}

type sealedPolymarketL2Entry struct {
	WalletID         string                       `json:"walletId"`
	Address          string                       `json:"address"`
	ChainID          uint64                       `json:"chainId"`
	DerivedAt        int64                        `json:"derivedAt"`
	APIKeyMasked     string                       `json:"apiKeyMasked"`
	SealedAPIKey     *providersecrets.SealedValue `json:"sealedApiKey"`
	SealedSecret     *providersecrets.SealedValue `json:"sealedSecret"`
	SealedPassphrase *providersecrets.SealedValue `json:"sealedPassphrase"`
}

// PolymarketL2Status reports non-secret L2 CLOB credential derivation status for an EVM wallet.
type PolymarketL2Status struct {
	WalletID     string `json:"walletId"`
	Address      string `json:"address,omitempty"`
	Network      string `json:"network"`
	ChainID      uint64 `json:"chainId"`
	Derived      bool   `json:"derived"`
	APIKeyMasked string `json:"apiKeyMasked,omitempty"`
	DerivedAt    int64  `json:"derivedAt,omitempty"`
}

func polymarketL2Key(walletID string, chainID uint64) string {
	return fmt.Sprintf("%s:%d", strings.TrimSpace(walletID), chainID)
}

func (s *PredictionKeys) polymarketL2FilePath() string {
	return filepath.Join(s.Dir, "predictions", "l2-creds.json")
}

func (s *PredictionKeys) loadPolymarketL2DocLocked() (polymarketL2StoreDoc, error) {
	doc := polymarketL2StoreDoc{Version: 1, Entries: map[string]sealedPolymarketL2Entry{}}
	raw, err := os.ReadFile(s.polymarketL2FilePath())
	if errors.Is(err, os.ErrNotExist) {
		return doc, nil
	}
	if err != nil {
		return doc, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return doc, nil
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return doc, err
	}
	if doc.Version != 1 || doc.Entries == nil {
		return doc, errors.New("invalid prediction credential document")
	}
	for key, e := range doc.Entries {
		if e.WalletID == "" || e.ChainID == 0 || strings.TrimSpace(e.WalletID) != e.WalletID || key != polymarketL2Key(e.WalletID, e.ChainID) {
			return doc, errors.New("prediction credential identity mismatch")
		}
	}
	return doc, nil
}

func (s *PredictionKeys) savePolymarketL2DocLocked(doc polymarketL2StoreDoc) error {
	doc.Version = 1
	if doc.Entries == nil {
		doc.Entries = map[string]sealedPolymarketL2Entry{}
	}
	path := s.polymarketL2FilePath()
	return s.WritePrivate(path, doc)
}

// GetPolymarketL2Status returns whether L2 CLOB credentials are derived & sealed for (walletID, network).
func (s *PredictionKeys) GetPolymarketL2Status(walletID, network string) (PolymarketL2Status, error) {
	walletID = strings.TrimSpace(walletID)
	normNet, chainID, err := predictions.NetworkChainID(network)
	if err != nil {
		return PolymarketL2Status{}, err
	}
	st := PolymarketL2Status{
		WalletID: walletID,
		Network:  normNet,
		ChainID:  chainID,
		Derived:  false,
	}
	if walletID == "" {
		return st, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.loadPolymarketL2DocLocked()
	if err != nil {
		return st, err
	}
	entry, ok := doc.Entries[polymarketL2Key(walletID, chainID)]
	if !ok || entry.SealedAPIKey == nil || entry.SealedSecret == nil || entry.SealedPassphrase == nil {
		return st, nil
	}
	st.Derived = true
	st.Address = entry.Address
	st.APIKeyMasked = entry.APIKeyMasked
	st.DerivedAt = entry.DerivedAt
	return st, nil
}

func (s *PredictionKeys) LoadCredentials(walletID string, chainID uint64) (*predictions.L2Credentials, error) {
	walletID = strings.TrimSpace(walletID)
	if walletID == "" {
		return nil, nil
	}
	if chainID == 0 {
		chainID = predictions.PolygonMainnetChainID
	}
	key := polymarketL2Key(walletID, chainID)

	s.mu.Lock()
	doc, err := s.loadPolymarketL2DocLocked()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	entry, ok := doc.Entries[key]
	if !ok || entry.SealedAPIKey == nil || entry.SealedSecret == nil || entry.SealedPassphrase == nil {
		return nil, nil
	}
	pluginID := "polymarket-l2:" + key
	apiKey, err := s.Unseal(pluginID, "apiKey", entry.SealedAPIKey)
	if err != nil {
		return nil, fmt.Errorf("unseal polymarket L2 apiKey: %w", err)
	}
	secret, err := s.Unseal(pluginID, "secret", entry.SealedSecret)
	if err != nil {
		return nil, fmt.Errorf("unseal polymarket L2 secret: %w", err)
	}
	passphrase, err := s.Unseal(pluginID, "passphrase", entry.SealedPassphrase)
	if err != nil {
		return nil, fmt.Errorf("unseal polymarket L2 passphrase: %w", err)
	}
	if strings.TrimSpace(apiKey) == "" || strings.TrimSpace(secret) == "" || strings.TrimSpace(passphrase) == "" {
		return nil, nil
	}
	return &predictions.L2Credentials{
		APIKey:     apiKey,
		Secret:     secret,
		Passphrase: passphrase,
		Address:    entry.Address,
		ChainID:    entry.ChainID,
		DerivedAt:  entry.DerivedAt,
	}, nil
}

// DerivePolymarketL2Credentials signs Polymarket's L1 ClobAuth EIP-712 message locally via Custody V2,
// derives/creates CLOB L2 HMAC API credentials, seals them at rest (0o600), and returns non-secret status.
func (s PredictionExecution) DerivePolymarketL2Credentials(ctx context.Context, walletID, network string) (PolymarketL2Status, error) {
	_, execFn, err := s.PrepareDerivePolymarketL2Credentials(ctx, walletID, network)
	if err != nil {
		return PolymarketL2Status{}, err
	}
	res, err := execFn(ctx)
	if err != nil {
		return PolymarketL2Status{}, err
	}
	return res.(PolymarketL2Status), nil
}

func (s PredictionExecution) PrepareDerivePolymarketL2Credentials(ctx context.Context, walletID, network string) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
	return s.PrepareCredentials(ctx, walletID, network, func(ew custody.EVMWalletPublic, normNet string, chainID uint64, ts int64, creds predictions.L2Credentials) (any, error) {
		key := polymarketL2Key(ew.ID, chainID)
		pluginID := "polymarket-l2:" + key
		sealedKey, e1 := s.Seal(pluginID, "apiKey", creds.APIKey)
		if e1 != nil {
			return PolymarketL2Status{}, fmt.Errorf("seal polymarket L2 apiKey: %w", e1)
		}
		sealedSecret, e2 := s.Seal(pluginID, "secret", creds.Secret)
		if e2 != nil {
			return PolymarketL2Status{}, fmt.Errorf("seal polymarket L2 secret: %w", e2)
		}
		sealedPass, e3 := s.Seal(pluginID, "passphrase", creds.Passphrase)
		if e3 != nil {
			return PolymarketL2Status{}, fmt.Errorf("seal polymarket L2 passphrase: %w", e3)
		}

		entry := sealedPolymarketL2Entry{
			WalletID:         ew.ID,
			Address:          ew.Address,
			ChainID:          chainID,
			DerivedAt:        ts,
			APIKeyMasked:     sealedKey.Masked,
			SealedAPIKey:     sealedKey,
			SealedSecret:     sealedSecret,
			SealedPassphrase: sealedPass,
		}

		s.mu.Lock()
		doc, wErr := s.loadPolymarketL2DocLocked()
		if wErr == nil {
			doc.Entries[key] = entry
			wErr = s.savePolymarketL2DocLocked(doc)
		}
		s.mu.Unlock()
		if wErr != nil {
			return PolymarketL2Status{}, wErr
		}

		return PolymarketL2Status{
			WalletID:     ew.ID,
			Address:      ew.Address,
			Network:      normNet,
			ChainID:      chainID,
			Derived:      true,
			APIKeyMasked: entry.APIKeyMasked,
			DerivedAt:    entry.DerivedAt,
		}, nil
	})
}

// CancelPolymarketOrder cancels a Paper order locally or cancels a Live CLOB order via DELETE /order (L2 HMAC).
func (s PredictionExecution) CancelPolymarketOrder(ctx context.Context, orderID string, authorize func(string) (context.Context, error)) (predictions.OrderRecord, error) {
	rt, err := s.Runtime()
	if err != nil {
		return predictions.OrderRecord{}, err
	}
	return rt.Store.CancelOrder(ctx, orderID, rt.Client, authorize, s.Credentials)
}

// CheckPolymarketPolygonReadiness checks a Custody V2 EVM wallet's Polygon balances (POL, collateral, Native USDC)
// and Polymarket CLOB V2 contract allowances (CTF Exchange, NegRisk Exchange, NegRisk Adapter).
func (s PredictionExecution) CheckPolymarketPolygonReadiness(ctx context.Context, walletID, network string, negRisk, force bool) (predictions.PolygonReadiness, error) {
	walletID = strings.TrimSpace(walletID)
	if walletID == "" {
		return predictions.PolygonReadiness{}, errors.New("walletId (Custody V2 EVM wallet) is required")
	}
	normNet, chainID, err := predictions.NetworkChainID(network)
	if err != nil {
		return predictions.PolygonReadiness{}, err
	}
	rt, err := s.Runtime()
	if err != nil {
		return predictions.PolygonReadiness{}, err
	}
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return predictions.PolygonReadiness{}, errors.New("custody signer unavailable for Polymarket readiness check")
	}
	targets, err := s.Targets(ctx, cs, walletID)
	if err != nil {
		return predictions.PolygonReadiness{}, err
	}
	if len(targets) != 1 {
		return predictions.PolygonReadiness{}, custody.ErrWalletNotFound
	}
	ew := targets[0]
	res, err := rt.Client.CheckPolygonReadinessWithFunder(ctx, ew.ID, ew.Address, ew.FunderAddress, normNet, "", negRisk, force)
	if err != nil {
		return predictions.PolygonReadiness{}, err
	}
	if s.ProviderFixture() {
		standard, negative, position := rt.fixtures.allowances(ew.ID, chainID)
		res.PositionAllowance = position
		res.AllowanceCTF, res.AllowanceNegRisk, res.AllowanceAdapter = standard, negative, negative
		if chainID == 137 {
			res.USDCApproved = standard > 0 && (!negRisk || negative > 0)
			res.MissingApprovals = 3
			if standard == 0 {
				res.MissingApprovals++
			}
			if negative == 0 {
				res.MissingApprovals += 2
			}
			return res, nil
		}
		res.CTFExchangeApproved = standard > 0
		res.NegRiskExchangeChecked, res.NegRiskAdapterApproved, res.NegRiskReady = negative > 0, negative > 0, negative > 0
		res.USDCApproved = standard > 0 && (!negRisk || negative > 0)
		res.CTFApproved = res.USDCApproved
		res.Ready = res.HasGas && res.USDCApproved
		res.MissingApprovals = 0
		if standard == 0 {
			res.MissingApprovals += 2
		}
		if negative == 0 {
			res.MissingApprovals += 4
		}
	}
	return res, nil
}

// ApprovePolymarketContracts executes strictly-pinned one-time Polygon collateral & CTF Exchange approvals
// inside fased-signer for a Custody V2 EVM trading wallet and refreshes its Polygon readiness state.
func (s PredictionExecution) ApprovePolymarketContracts(
	ctx context.Context,
	walletID string, req custody.PolymarketApprovalRequest,
) (custody.PolymarketApprovalResult, predictions.PolygonReadiness, error) {
	rt, err := s.Runtime()
	if err != nil {
		return custody.PolymarketApprovalResult{}, predictions.PolygonReadiness{}, err
	}
	includeNegRisk := req.IncludeNegRisk
	if net, _, err := predictions.NetworkChainID(req.Network); err == nil && net == "polygon" {
		cfg, e := s.Funding(walletID)
		if e != nil {
			return custody.PolymarketApprovalResult{}, predictions.PolygonReadiness{}, e
		}
		if cfg.SignatureType != 0 || cfg.FunderAddress != "" {
			return custody.PolymarketApprovalResult{}, predictions.PolygonReadiness{}, custody.ErrPolicyDenied
		}
	}
	res, err := s.ApprovePrediction(ctx, &rt.fixtures, walletID, req)
	if err != nil {
		return res, predictions.PolygonReadiness{}, err
	}
	rt.Client.InvalidateReadinessCache(res.Address)
	readiness, _ := s.CheckPolymarketPolygonReadiness(ctx, res.WalletID, res.Network, includeNegRisk == nil || *includeNegRisk, true)
	return res, readiness, nil
}

// ListPolymarketPositions fetches live Polymarket Data API v2 positions for one EVM wallet or aggregated across all EVM trading wallets.
func (s PredictionExecution) ListPolymarketPositions(ctx context.Context, walletID string, force bool) (predictions.PolymarketPositionsSummary, error) {
	rt, err := s.Runtime()
	if err != nil {
		return predictions.PolymarketPositionsSummary{}, err
	}
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return predictions.PolymarketPositionsSummary{}, errors.New("Polymarket wallet inventory unavailable")
	}
	walletID = strings.TrimSpace(walletID)

	targets, err := s.Targets(ctx, cs, walletID)
	if err != nil {
		return predictions.PolymarketPositionsSummary{}, err
	}
	agg := predictions.PolymarketPositionsSummary{
		WalletID:  walletID,
		Positions: []predictions.PolymarketPosition{},
		Fixture:   s.ProviderFixture(),
		CheckedAt: s.Now().UTC().Unix(),
	}
	for _, ew := range targets {
		if len(targets) == 1 {
			agg.Address = ew.Address
			agg.FunderAddress = ew.FunderAddress
		}
		sub, pErr := rt.Client.FetchUserPositions(ctx, ew.ID, ew.QueryAddress, force)
		if pErr != nil {
			return predictions.PolymarketPositionsSummary{}, fmt.Errorf("incomplete Polymarket positions: %w", pErr)
		}
		for _, pos := range sub.Positions {
			if s.ProviderFixture() && rt.fixtures.Redeemed(ew.ID, pos.ConditionID) {
				continue
			}
			pos.WalletID = ew.ID
			agg.Positions = append(agg.Positions, pos)
			agg.TotalValueUSD += pos.CurrentValueUSD
			agg.TotalCostUSD += pos.EntryCostUSD
			agg.UnrealizedPnLUSD += pos.UnrealizedPnL
			agg.RealizedPnLUSD += pos.RealizedPnL
			if pos.Redeemable && pos.CurrentSize >= 0.01 {
				agg.RedeemableCount++
				agg.RedeemableValueUSD += pos.CurrentValueUSD
			}
		}
	}
	agg.TotalValueUSD = math.Round(agg.TotalValueUSD*100) / 100
	agg.TotalCostUSD = math.Round(agg.TotalCostUSD*100) / 100
	agg.UnrealizedPnLUSD = math.Round(agg.UnrealizedPnLUSD*100) / 100
	agg.RealizedPnLUSD = math.Round(agg.RealizedPnLUSD*100) / 100
	agg.RedeemableValueUSD = math.Round(agg.RedeemableValueUSD*100) / 100
	sort.Slice(agg.Positions, func(i, j int) bool {
		if agg.Positions[i].Redeemable != agg.Positions[j].Redeemable {
			return agg.Positions[i].Redeemable
		}
		return agg.Positions[i].CurrentValueUSD > agg.Positions[j].CurrentValueUSD
	})
	return agg, nil
}

// RedeemPolymarketPosition executes strictly-pinned CTF/NegRiskAdapter redeemPositions inside fased-signer
// and refreshes cached positions & Polygon readiness.
func (s PredictionExecution) RedeemPolymarketPosition(
	ctx context.Context,
	walletID, network, conditionID string,
	negRisk bool,
	yesAtoms, noAtoms string,
	dryRun bool,
) (custody.PolymarketRedeemResult, predictions.PolymarketPositionsSummary, error) {
	rt, err := s.Runtime()
	if err != nil {
		return custody.PolymarketRedeemResult{}, predictions.PolymarketPositionsSummary{}, err
	}
	cfg, e := s.Funding(walletID)
	if e != nil || cfg.SignatureType != 0 || cfg.FunderAddress != "" {
		return custody.PolymarketRedeemResult{}, predictions.PolymarketPositionsSummary{}, custody.ErrPolicyDenied
	}
	walletID = strings.TrimSpace(walletID)
	req, chain, err := PredictionRedeemRequest(network, conditionID, negRisk, yesAtoms, noAtoms, dryRun)
	var empty predictions.PolymarketPositionsSummary
	if err != nil {
		return custody.PolymarketRedeemResult{}, empty, err
	}
	var claim predictions.Redemption
	var contract string
	if !dryRun && !s.ProviderFixture() {
		if chain != 137 || rt.Store == nil {
			return custody.PolymarketRedeemResult{}, empty, errors.New("redemption requires verifiable Polygon inventory")
		}
		contract, _, err = custody.PolygonRedemption(req)
		if err != nil {
			return custody.PolymarketRedeemResult{}, empty, err
		}
		claim, err = s.reviewPayout(ctx, walletID, req)
		if err != nil {
			return custody.PolymarketRedeemResult{}, empty, err
		}
		if err = rt.Store.ClaimRedemption(ctx, claim); err != nil {
			return custody.PolymarketRedeemResult{}, empty, err
		}
	}
	res, sendErr := s.RedeemPrediction(ctx, &rt.fixtures, walletID, req.Network, req.ConditionID, negRisk, req.YesAmountAtoms, req.NoAmountAtoms, dryRun)
	if dryRun {
		return res, empty, sendErr
	}
	rt.Client.InvalidateReadinessCache(res.Address)
	rt.Client.InvalidatePositionsCache("")
	if claim.Wallet == "" {
		if sendErr != nil {
			return res, empty, sendErr
		}
		pos, err := s.ListPolymarketPositions(ctx, walletID, true)
		return res, pos, err
	}
	// Even after a disconnect keep the known hash with this claim. Never
	// infer a payout from a successful transaction alone.
	var pos predictions.PolymarketPositionsSummary
	after := ""
	if sendErr == nil && res.State == "confirmed" && res.ChainID == chain && res.Network == req.Network && res.WalletID == walletID && strings.EqualFold(res.Address, claim.Address) && res.ConditionID == claim.Condition && res.NegRisk == negRisk && strings.EqualFold(res.Contract, contract) {
		pos, err = s.ListPolymarketPositions(ctx, walletID, true)
		if err == nil && strings.EqualFold(pos.Address, claim.Address) && pos.FunderAddress == "" {
			cleared := true
			for _, p := range pos.Positions {
				if p.TokenID == claim.Token && p.CurrentSize > 0 {
					cleared = false
				}
			}
			if cleared {
				ready, e := s.CheckPolymarketPolygonReadiness(ctx, walletID, req.Network, negRisk, true)
				if e == nil && ready.ChainID == chain && ready.WalletID == walletID && ready.FunderAddress == "" && strings.EqualFold(ready.Address, claim.Address) {
					after = ready.CollateralRaw
				}
			}
		}
	}
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if e := rt.Store.RecordRedemption(commit, claim, res.TxHash, after); e != nil {
		return res, empty, errors.Join(sendErr, err, e)
	}
	return res, pos, nil
}

func (s PredictionExecution) reviewPayout(ctx context.Context, wallet string, req custody.PolymarketRedeemRequest) (predictions.Redemption, error) {
	var r predictions.Redemption
	pos, err := s.ListPolymarketPositions(ctx, wallet, true)
	if err != nil {
		return r, err
	}
	ready, err := s.CheckPolymarketPolygonReadiness(ctx, wallet, req.Network, req.NegRisk, true)
	if err != nil {
		return r, err
	}
	if ready.ChainID != 137 || ready.WalletID != wallet || ready.FunderAddress != "" || pos.FunderAddress != "" || !strings.EqualFold(ready.Address, pos.Address) {
		return r, custody.ErrPolicyDenied
	}
	for _, p := range pos.Positions {
		if !strings.EqualFold(p.ConditionID, req.ConditionID) || p.CurrentSize == 0 {
			continue
		}
		amount := math.Round(p.CurrentSize * 1e6)
		if r.Token != "" || !p.Redeemable || p.NegRisk != req.NegRisk || p.WalletID != wallet || !strings.EqualFold(p.ProxyWallet, ready.Address) || p.CurrentPrice != 1 || p.CurrentValueUSD != p.CurrentSize || amount <= 0 || amount >= 1<<53 || amount/1e6 != p.CurrentSize || p.OutcomeIndex < 0 || p.OutcomeIndex > 1 {
			return r, errors.New("ambiguous or unverified redemption amount")
		}
		if len(req.ConditionID) == 64 {
			atoms := []string{req.YesAmountAtoms, req.NoAmountAtoms}
			if atoms[p.OutcomeIndex] != strconv.FormatInt(int64(amount), 10) {
				return r, errors.New("redemption does not match winning outcome")
			}
		}
		r = predictions.Redemption{Wallet: wallet, Network: req.Network, Address: ready.Address, Before: ready.CollateralRaw, Condition: req.ConditionID, Token: p.TokenID, Index: p.OutcomeIndex, Negative: req.NegRisk, Entry: p.FirstEntryAt, Amount: int64(amount)}
	}
	if r.Token == "" {
		return r, errors.New("no verified winning position")
	}
	return r, nil
}

// SearchPolymarketMarkets searches Polymarket's live Gamma catalog by keyword.
func (s PredictionExecution) SearchPolymarketMarkets(ctx context.Context, query string, limit int) ([]predictions.SearchMarketResult, error) {
	rt, err := s.Runtime()
	if err != nil {
		return nil, err
	}
	return rt.Client.SearchGammaMarkets(ctx, query, limit)
}

// PredictionHistory grants Journal only the public fill query for this sync.
type PredictionHistory func(context.Context, string, int) ([]predictions.PolymarketTradeFill, error)

func (s PredictionExecution) OpenHistory() (PredictionHistory, error) {
	rt, err := s.Runtime()
	if err != nil || rt == nil || rt.Client == nil {
		return nil, errors.New("Polymarket trade history unavailable")
	}
	return func(ctx context.Context, address string, limit int) ([]predictions.PolymarketTradeFill, error) {
		history, e := rt.Client.FetchUserTrades(ctx, address, limit)
		if e == nil && rt.Store != nil {
			e = rt.Store.AttachFees(ctx, address, history)
		}
		return history, e
	}, nil
}

type PredictionRuntime struct {
	Client   *predictions.PolymarketClient
	Store    *predictions.Store
	fixtures PredictionFixtures
}

func (p *PredictionRuntime) Close() error {
	if p == nil || p.Store == nil {
		return nil
	}
	return p.Store.Close()
}
