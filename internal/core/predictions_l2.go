package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/predictions"
)

type polymarketL2StoreDoc struct {
	Version int                                `json:"version"`
	Entries map[string]sealedPolymarketL2Entry `json:"entries"`
}

type sealedPolymarketL2Entry struct {
	WalletID         string              `json:"walletId"`
	Address          string              `json:"address"`
	ChainID          uint64              `json:"chainId"`
	DerivedAt        int64               `json:"derivedAt"`
	APIKeyMasked     string              `json:"apiKeyMasked"`
	SealedAPIKey     *sealedPluginSecret `json:"sealedApiKey"`
	SealedSecret     *sealedPluginSecret `json:"sealedSecret"`
	SealedPassphrase *sealedPluginSecret `json:"sealedPassphrase"`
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

func (s *Store) polymarketL2FilePath() string {
	return filepath.Join(s.dir, "predictions", "l2-creds.json")
}

func (s *Store) loadPolymarketL2DocLocked() (polymarketL2StoreDoc, error) {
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
	if doc.Entries == nil {
		doc.Entries = map[string]sealedPolymarketL2Entry{}
	}
	return doc, nil
}

func (s *Store) savePolymarketL2DocLocked(doc polymarketL2StoreDoc) error {
	doc.Version = 1
	if doc.Entries == nil {
		doc.Entries = map[string]sealedPolymarketL2Entry{}
	}
	path := s.polymarketL2FilePath()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "l2-creds-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// GetPolymarketL2Status returns whether L2 CLOB credentials are derived & sealed for (walletID, network).
func (s *Store) GetPolymarketL2Status(walletID, network string) (PolymarketL2Status, error) {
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
	s.predictionsL2Mu.Lock()
	defer s.predictionsL2Mu.Unlock()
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

func (s *Store) loadPolymarketL2Creds(walletID string, chainID uint64) (*predictions.L2Credentials, error) {
	walletID = strings.TrimSpace(walletID)
	if walletID == "" {
		return nil, nil
	}
	if chainID == 0 {
		chainID = predictions.PolygonMainnetChainID
	}
	key := polymarketL2Key(walletID, chainID)

	s.predictionsL2Mu.Lock()
	doc, err := s.loadPolymarketL2DocLocked()
	s.predictionsL2Mu.Unlock()
	if err != nil {
		return nil, err
	}
	entry, ok := doc.Entries[key]
	if !ok || entry.SealedAPIKey == nil || entry.SealedSecret == nil || entry.SealedPassphrase == nil {
		return nil, nil
	}
	pluginID := "polymarket-l2:" + key
	apiKey, err := s.unsealPluginValue(pluginID, "apiKey", entry.SealedAPIKey)
	if err != nil {
		return nil, fmt.Errorf("unseal polymarket L2 apiKey: %w", err)
	}
	secret, err := s.unsealPluginValue(pluginID, "secret", entry.SealedSecret)
	if err != nil {
		return nil, fmt.Errorf("unseal polymarket L2 secret: %w", err)
	}
	passphrase, err := s.unsealPluginValue(pluginID, "passphrase", entry.SealedPassphrase)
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
func (s *Store) DerivePolymarketL2Credentials(ctx context.Context, walletID, network string) (PolymarketL2Status, error) {
	_, execFn, err := s.prepareDerivePolymarketL2Credentials(ctx, walletID, network)
	if err != nil {
		return PolymarketL2Status{}, err
	}
	res, err := execFn(ctx)
	if err != nil {
		return PolymarketL2Status{}, err
	}
	return res.(PolymarketL2Status), nil
}

func (s *Store) prepareDerivePolymarketL2Credentials(ctx context.Context, walletID, network string) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
	return s.predictionExecution().PrepareCredentials(ctx, walletID, network, func(ew custody.EVMWalletPublic, normNet string, chainID uint64, ts int64, creds predictions.L2Credentials) (any, error) {
		key := polymarketL2Key(ew.ID, chainID)
		pluginID := "polymarket-l2:" + key
		sealedKey, e1 := s.sealPluginValue(pluginID, "apiKey", creds.APIKey)
		if e1 != nil {
			return PolymarketL2Status{}, fmt.Errorf("seal polymarket L2 apiKey: %w", e1)
		}
		sealedSecret, e2 := s.sealPluginValue(pluginID, "secret", creds.Secret)
		if e2 != nil {
			return PolymarketL2Status{}, fmt.Errorf("seal polymarket L2 secret: %w", e2)
		}
		sealedPass, e3 := s.sealPluginValue(pluginID, "passphrase", creds.Passphrase)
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

		s.predictionsL2Mu.Lock()
		doc, wErr := s.loadPolymarketL2DocLocked()
		if wErr == nil {
			doc.Entries[key] = entry
			wErr = s.savePolymarketL2DocLocked(doc)
		}
		s.predictionsL2Mu.Unlock()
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
func (s *Store) CancelPolymarketOrder(ctx context.Context, orderID string) (predictions.OrderRecord, error) {
	rt, err := s.predictionsService()
	if err != nil {
		return predictions.OrderRecord{}, err
	}
	return rt.store.CancelOrder(ctx, orderID, rt.client, s.loadPolymarketL2Creds)
}

// CheckPolymarketPolygonReadiness checks a Custody V2 EVM wallet's Polygon balances (POL, USDC.e, Native USDC)
// and Polymarket CLOB V2 contract allowances (CTF Exchange, NegRisk Exchange, NegRisk Adapter).
func (s *Store) CheckPolymarketPolygonReadiness(ctx context.Context, walletID, network string, negRisk, force bool) (predictions.PolygonReadiness, error) {
	walletID = strings.TrimSpace(walletID)
	if walletID == "" {
		return predictions.PolygonReadiness{}, errors.New("walletId (Custody V2 EVM wallet) is required")
	}
	normNet, chainID, err := predictions.NetworkChainID(network)
	if err != nil {
		return predictions.PolygonReadiness{}, err
	}
	rt, err := s.predictionsService()
	if err != nil {
		return predictions.PolygonReadiness{}, err
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return predictions.PolygonReadiness{}, errors.New("custody signer unavailable for Polymarket readiness check")
	}
	targets, err := s.funds.PredictionTargets(ctx, cs, walletID)
	if err != nil {
		return predictions.PolygonReadiness{}, err
	}
	if len(targets) != 1 {
		return predictions.PolygonReadiness{}, custody.ErrWalletNotFound
	}
	ew := targets[0]
	res, err := rt.client.CheckPolygonReadinessWithFunder(ctx, ew.ID, ew.Address, ew.FunderAddress, normNet, "", negRisk, force)
	if err != nil {
		return predictions.PolygonReadiness{}, err
	}
	if s.providerFixture {
		if rt.fixtures.Approved(ew.ID, chainID) {
			res.AllowanceCTF = 1_000_000
			res.AllowanceNegRisk = 1_000_000
			res.AllowanceAdapter = 1_000_000
			res.USDCApproved = true
			res.CTFApproved = true
			res.CTFExchangeApproved = true
			res.NegRiskExchangeChecked = true
			res.NegRiskAdapterApproved = true
			res.NegRiskReady = true
			res.MissingApprovals = 0
			res.Ready = res.HasGas
		}
	}
	return res, nil
}

// ApprovePolymarketContracts executes strictly-pinned one-time Polygon USDC.e & CTF Exchange approvals
// inside fased-signer for a Custody V2 EVM trading wallet and refreshes its Polygon readiness state.
func (s *Store) ApprovePolymarketContracts(
	ctx context.Context,
	walletID, network string,
	includeNegRisk *bool,
	maxApprovalUSD float64,
	dryRun bool,
) (custody.PolymarketApprovalResult, predictions.PolygonReadiness, error) {
	rt, err := s.predictionsService()
	if err != nil {
		return custody.PolymarketApprovalResult{}, predictions.PolygonReadiness{}, err
	}
	res, err := s.execution.ApprovePrediction(ctx, &rt.fixtures, walletID, network, includeNegRisk, maxApprovalUSD, dryRun)
	if err != nil {
		return res, predictions.PolygonReadiness{}, err
	}
	rt.client.InvalidateReadinessCache(res.Address)
	readiness, _ := s.CheckPolymarketPolygonReadiness(ctx, res.WalletID, res.Network, includeNegRisk == nil || *includeNegRisk, true)
	return res, readiness, nil
}

// ListPolymarketPositions fetches live Polymarket Data API v2 positions for one EVM wallet or aggregated across all EVM trading wallets.
func (s *Store) ListPolymarketPositions(ctx context.Context, walletID string, force bool) (predictions.PolymarketPositionsSummary, error) {
	rt, err := s.predictionsService()
	if err != nil {
		return predictions.PolymarketPositionsSummary{}, err
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return predictions.PolymarketPositionsSummary{Positions: []predictions.PolymarketPosition{}, CheckedAt: s.now().UTC().Unix()}, nil
	}
	walletID = strings.TrimSpace(walletID)

	targets, err := s.funds.PredictionTargets(ctx, cs, walletID)
	if err != nil {
		return predictions.PolymarketPositionsSummary{}, err
	}
	agg := predictions.PolymarketPositionsSummary{
		WalletID:  walletID,
		Positions: []predictions.PolymarketPosition{},
		Fixture:   s.providerFixture,
		CheckedAt: s.now().UTC().Unix(),
	}
	for _, ew := range targets {
		if len(targets) == 1 {
			agg.Address = ew.Address
			agg.FunderAddress = ew.FunderAddress
		}
		sub, pErr := rt.client.FetchUserPositions(ctx, ew.ID, ew.QueryAddress, force)
		if pErr != nil {
			if len(targets) == 1 {
				return agg, pErr
			}
			continue
		}
		for _, pos := range sub.Positions {
			if s.providerFixture && rt.fixtures.Redeemed(ew.ID, pos.ConditionID) {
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
func (s *Store) RedeemPolymarketPosition(
	ctx context.Context,
	walletID, network, conditionID string,
	negRisk bool,
	yesAtoms, noAtoms string,
	dryRun bool,
) (custody.PolymarketRedeemResult, predictions.PolymarketPositionsSummary, error) {
	rt, err := s.predictionsService()
	if err != nil {
		return custody.PolymarketRedeemResult{}, predictions.PolymarketPositionsSummary{}, err
	}
	res, err := s.execution.RedeemPrediction(ctx, &rt.fixtures, walletID, network, conditionID, negRisk, yesAtoms, noAtoms, dryRun)
	if err != nil {
		return res, predictions.PolymarketPositionsSummary{}, err
	}
	rt.client.InvalidateReadinessCache(res.Address)
	rt.client.InvalidatePositionsCache("")
	pos, _ := s.ListPolymarketPositions(ctx, res.WalletID, true)
	return res, pos, nil
}

// SearchPolymarketMarkets searches Polymarket's live Gamma catalog by keyword.
func (s *Store) SearchPolymarketMarkets(ctx context.Context, query string, limit int) ([]predictions.SearchMarketResult, error) {
	rt, err := s.predictionsService()
	if err != nil {
		return nil, err
	}
	return rt.client.SearchGammaMarkets(ctx, query, limit)
}
