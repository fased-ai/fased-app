package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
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

// PolymarketOrderSyncResult summarizes live CLOB open-order reconciliation.
type PolymarketOrderSyncResult struct {
	WalletID     string                      `json:"walletId"`
	Network      string                      `json:"network"`
	ChainID      uint64                      `json:"chainId"`
	OpenCount    int                         `json:"openCount"`
	UpdatedCount int                         `json:"updatedCount"`
	OpenOrders   []predictions.LiveOpenOrder `json:"openOrders"`
	Orders       []predictions.OrderRecord   `json:"orders"`
}

func polymarketNetworkChainID(network string) (string, uint64, error) {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "", "polygon", "mainnet":
		return "polygon", predictions.PolygonMainnetChainID, nil
	case "amoy", "testnet":
		return "amoy", predictions.PolygonAmoyChainID, nil
	default:
		return "", 0, fmt.Errorf("unsupported polymarket network %q (want polygon or amoy)", network)
	}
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
	normNet, chainID, err := polymarketNetworkChainID(network)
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
	if s.isGlobalKillActive(ctx) {
		return custody.EVMSignTypedDataRequest{}, nil, errors.New("global kill switch is active; Polymarket key derivation halted")
	}
	walletID = strings.TrimSpace(walletID)
	if walletID == "" {
		return custody.EVMSignTypedDataRequest{}, nil, errors.New("walletId (Custody V2 EVM wallet) is required")
	}
	normNet, chainID, err := polymarketNetworkChainID(network)
	if err != nil {
		return custody.EVMSignTypedDataRequest{}, nil, err
	}
	rt, err := s.predictionsService()
	if err != nil {
		return custody.EVMSignTypedDataRequest{}, nil, err
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return custody.EVMSignTypedDataRequest{}, nil, errors.New("custody signer unavailable for Polymarket L2 derivation")
	}
	ew, err := cs.GetEVMWallet(ctx, walletID)
	if err != nil {
		return custody.EVMSignTypedDataRequest{}, nil, fmt.Errorf("EVM wallet lookup failed: %w", err)
	}
	if ew.Role == custody.EVMRoleWatch || ew.Role == custody.EVMRoleVault {
		return custody.EVMSignTypedDataRequest{}, nil, custody.ErrRoleDenied
	}
	if ew.Policy.Archived || ew.Policy.Frozen {
		return custody.EVMSignTypedDataRequest{}, nil, custody.ErrPolicyDenied
	}

	ts := s.now().UTC().Unix()
	domain, structHash, err := predictions.BuildClobAuthTypedData(ew.Address, ts, 0, chainID)
	if err != nil {
		return custody.EVMSignTypedDataRequest{}, nil, err
	}
	signReq := custody.EVMSignTypedDataRequest{
		Domain:        domain,
		PrimaryType:   "ClobAuth",
		StructHashHex: "0x" + hex.EncodeToString(structHash[:]),
	}
	execFn := func(execCtx context.Context) (any, error) {
		signed, sErr := cs.SignEVMTypedData(execCtx, ew.ID, signReq, "owner")
		if sErr != nil {
			return PolymarketL2Status{}, sErr
		}
		sigHex := formatEIP712SigHex(signed.R, signed.S, signed.V)

		creds, dErr := rt.client.DeriveOrCreateL2Credentials(execCtx, ew.Address, sigHex, ts, 0, chainID)
		if dErr != nil {
			return PolymarketL2Status{}, dErr
		}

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
	}
	return signReq, execFn, nil
}

// CancelPolymarketOrder cancels a Paper order locally or cancels a Live CLOB order via DELETE /order (L2 HMAC).
func (s *Store) CancelPolymarketOrder(ctx context.Context, orderID string) (predictions.OrderRecord, error) {
	rt, err := s.predictionsService()
	if err != nil {
		return predictions.OrderRecord{}, err
	}
	rec, found, err := rt.store.GetOrder(ctx, orderID)
	if err != nil {
		return predictions.OrderRecord{}, err
	}
	if !found {
		return predictions.OrderRecord{}, fmt.Errorf("polymarket order %q not found", strings.TrimSpace(orderID))
	}
	if rec.Status == "cancelled" {
		return rec, nil
	}
	if strings.EqualFold(rec.ExecutionMode, "live") {
		_, chainID, err := polymarketNetworkChainID(rec.Network)
		if err != nil {
			return predictions.OrderRecord{}, err
		}
		creds, err := s.loadPolymarketL2Creds(rec.WalletID, chainID)
		if err != nil {
			return predictions.OrderRecord{}, err
		}
		if !s.providerFixture && creds == nil {
			return predictions.OrderRecord{}, predictions.ErrL2CredentialsRequired
		}
		if strings.TrimSpace(rec.VenueOrderID) != "" {
			var credsVal predictions.L2Credentials
			if creds != nil {
				credsVal = *creds
			}
			if err := rt.client.CancelOrder(ctx, credsVal, rec.VenueOrderID); err != nil {
				return predictions.OrderRecord{}, err
			}
		}
	}
	return rt.store.UpdateOrderStatus(ctx, rec.ID, "cancelled")
}

// SyncPolymarketOpenOrders reconciles local submitted_live Polymarket orders against live CLOB GET /data/orders.
func (s *Store) SyncPolymarketOpenOrders(ctx context.Context, walletID, network string) (PolymarketOrderSyncResult, error) {
	walletID = strings.TrimSpace(walletID)
	if walletID == "" {
		return PolymarketOrderSyncResult{}, errors.New("walletId is required")
	}
	normNet, chainID, err := polymarketNetworkChainID(network)
	if err != nil {
		return PolymarketOrderSyncResult{}, err
	}
	rt, err := s.predictionsService()
	if err != nil {
		return PolymarketOrderSyncResult{}, err
	}
	creds, err := s.loadPolymarketL2Creds(walletID, chainID)
	if err != nil {
		return PolymarketOrderSyncResult{}, err
	}
	if !s.providerFixture && creds == nil {
		return PolymarketOrderSyncResult{}, predictions.ErrL2CredentialsRequired
	}
	var credsVal predictions.L2Credentials
	if creds != nil {
		credsVal = *creds
	}
	openOrders, err := rt.client.FetchOpenOrders(ctx, credsVal)
	if err != nil {
		return PolymarketOrderSyncResult{}, err
	}
	openByID := make(map[string]predictions.LiveOpenOrder, len(openOrders))
	for _, oo := range openOrders {
		if id := strings.TrimSpace(oo.ID); id != "" {
			openByID[id] = oo
		}
	}

	localOrders, err := rt.store.ListOrders(ctx, "", 200)
	if err != nil {
		return PolymarketOrderSyncResult{}, err
	}
	updatedCount := 0
	for i, rec := range localOrders {
		if !strings.EqualFold(rec.ExecutionMode, "live") || rec.WalletID != walletID {
			continue
		}
		recNet, _, _ := polymarketNetworkChainID(rec.Network)
		if recNet != normNet || rec.Status != "submitted_live" || strings.TrimSpace(rec.VenueOrderID) == "" {
			continue
		}
		if oo, ok := openByID[strings.TrimSpace(rec.VenueOrderID)]; ok {
			switch strings.ToUpper(strings.TrimSpace(oo.Status)) {
			case "MATCHED", "FILLED":
				if upd, uErr := rt.store.UpdateOrderStatus(ctx, rec.ID, "filled_live"); uErr == nil {
					localOrders[i] = upd
					updatedCount++
				}
			case "CANCELED", "CANCELLED":
				if upd, uErr := rt.store.UpdateOrderStatus(ctx, rec.ID, "cancelled"); uErr == nil {
					localOrders[i] = upd
					updatedCount++
				}
			}
			continue
		}
		// Not present on live CLOB open-orders book -> reconciled as closed on venue.
		if !s.providerFixture {
			if upd, uErr := rt.store.UpdateOrderStatus(ctx, rec.ID, "closed_live"); uErr == nil {
				localOrders[i] = upd
				updatedCount++
			}
		}
	}

	if openOrders == nil {
		openOrders = []predictions.LiveOpenOrder{}
	}
	return PolymarketOrderSyncResult{
		WalletID:     walletID,
		Network:      normNet,
		ChainID:      chainID,
		OpenCount:    len(openOrders),
		UpdatedCount: updatedCount,
		OpenOrders:   openOrders,
		Orders:       localOrders,
	}, nil
}

// CheckPolymarketPolygonReadiness checks a Custody V2 EVM wallet's Polygon balances (POL, USDC.e, Native USDC)
// and Polymarket CLOB V2 contract allowances (CTF Exchange, NegRisk Exchange, NegRisk Adapter).
func (s *Store) CheckPolymarketPolygonReadiness(ctx context.Context, walletID, network string, negRisk, force bool) (predictions.PolygonReadiness, error) {
	walletID = strings.TrimSpace(walletID)
	if walletID == "" {
		return predictions.PolygonReadiness{}, errors.New("walletId (Custody V2 EVM wallet) is required")
	}
	normNet, chainID, err := polymarketNetworkChainID(network)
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
	ew, err := cs.GetEVMWallet(ctx, walletID)
	if err != nil {
		return predictions.PolygonReadiness{}, fmt.Errorf("EVM wallet lookup failed: %w", err)
	}
	funderAddr := ""
	if cfg, cErr := s.GetPolymarketWalletConfig(ew.ID); cErr == nil && (cfg.SignatureType == 1 || cfg.SignatureType == 2) {
		funderAddr = strings.TrimSpace(cfg.FunderAddress)
	}
	res, err := rt.client.CheckPolygonReadinessWithFunder(ctx, ew.ID, ew.Address, funderAddr, normNet, "", negRisk, force)
	if err != nil {
		return predictions.PolygonReadiness{}, err
	}
	if s.providerFixture {
		s.predictionsL2Mu.Lock()
		approved := rt.fixtureApproved != nil && rt.fixtureApproved[polymarketL2Key(ew.ID, chainID)]
		s.predictionsL2Mu.Unlock()
		if approved {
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
	if !dryRun && s.isGlobalKillActive(ctx) {
		return custody.PolymarketApprovalResult{}, predictions.PolygonReadiness{}, errors.New("global kill switch is active; Polymarket contract approvals halted")
	}
	walletID = strings.TrimSpace(walletID)
	if walletID == "" {
		return custody.PolymarketApprovalResult{}, predictions.PolygonReadiness{}, errors.New("walletId (Custody V2 EVM wallet) is required")
	}
	normNet, chainID, err := polymarketNetworkChainID(network)
	if err != nil {
		return custody.PolymarketApprovalResult{}, predictions.PolygonReadiness{}, err
	}
	rt, err := s.predictionsService()
	if err != nil {
		return custody.PolymarketApprovalResult{}, predictions.PolygonReadiness{}, err
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return custody.PolymarketApprovalResult{}, predictions.PolygonReadiness{}, errors.New("custody signer unavailable for Polymarket approvals")
	}
	ew, err := cs.GetEVMWallet(ctx, walletID)
	if err != nil {
		return custody.PolymarketApprovalResult{}, predictions.PolygonReadiness{}, fmt.Errorf("EVM wallet lookup failed: %w", err)
	}
	if ew.Role == custody.EVMRoleWatch || ew.Role == custody.EVMRoleVault {
		return custody.PolymarketApprovalResult{}, predictions.PolygonReadiness{}, custody.ErrRoleDenied
	}
	if ew.Policy.Archived || ew.Policy.Frozen {
		return custody.PolymarketApprovalResult{}, predictions.PolygonReadiness{}, custody.ErrPolicyDenied
	}

	incNeg := true
	if includeNegRisk != nil {
		incNeg = *includeNegRisk
	}

	if s.providerFixture {
		key := polymarketL2Key(ew.ID, chainID)
		s.predictionsL2Mu.Lock()
		if rt.fixtureApproved == nil {
			rt.fixtureApproved = make(map[string]bool)
		}
		already := rt.fixtureApproved[key]
		if !dryRun {
			rt.fixtureApproved[key] = true
		}
		s.predictionsL2Mu.Unlock()

		state := "confirmed"
		if dryRun {
			state = "simulated"
		}
		if already {
			state = "already_approved"
		}
		pairs := []struct{ kind, contract, spender, label string }{
			{"usdc_approve", predictions.PolygonUSDCE, predictions.MainnetCTFExchange, "USDC.e -> CTF Exchange"},
			{"ctf_set_approval_for_all", predictions.PolygonCTF, predictions.MainnetCTFExchange, "CTF -> CTF Exchange"},
		}
		if incNeg {
			pairs = append(pairs,
				struct{ kind, contract, spender, label string }{"usdc_approve", predictions.PolygonUSDCE, predictions.MainnetNegRiskCTFExchange, "USDC.e -> NegRisk Exchange"},
				struct{ kind, contract, spender, label string }{"usdc_approve", predictions.PolygonUSDCE, predictions.MainnetNegRiskAdapter, "USDC.e -> NegRisk Adapter"},
				struct{ kind, contract, spender, label string }{"ctf_set_approval_for_all", predictions.PolygonCTF, predictions.MainnetNegRiskCTFExchange, "CTF -> NegRisk Exchange"},
				struct{ kind, contract, spender, label string }{"ctf_set_approval_for_all", predictions.PolygonCTF, predictions.MainnetNegRiskAdapter, "CTF -> NegRisk Adapter"},
			)
		}
		out := custody.PolymarketApprovalResult{
			WalletID: ew.ID,
			Address:  ew.Address,
			Network:  normNet,
			ChainID:  chainID,
			Results:  make([]custody.PolymarketApprovalTx, 0, len(pairs)),
		}
		for i, p := range pairs {
			txHash := ""
			if state == "confirmed" {
				txHash = fmt.Sprintf("0xfixturepolyapprove%046d", i+1)
				out.Submitted++
			} else if state == "already_approved" {
				out.Skipped++
			}
			out.Results = append(out.Results, custody.PolymarketApprovalTx{
				Kind:     p.kind,
				Contract: p.contract,
				Spender:  p.spender,
				Label:    p.label,
				TxHash:   txHash,
				State:    state,
			})
		}
		readiness, _ := s.CheckPolymarketPolygonReadiness(ctx, ew.ID, normNet, incNeg, true)
		return out, readiness, nil
	}

	res, err := cs.ApprovePolymarketContracts(ctx, ew.ID, custody.PolymarketApprovalRequest{
		Network:        normNet,
		IncludeNegRisk: includeNegRisk,
		MaxApprovalUSD: maxApprovalUSD,
		DryRun:         dryRun,
	}, "owner")
	if err != nil {
		return res, predictions.PolygonReadiness{}, err
	}
	rt.client.InvalidateReadinessCache(ew.Address)
	readiness, _ := s.CheckPolymarketPolygonReadiness(ctx, ew.ID, normNet, incNeg, true)
	return res, readiness, nil
}

// PolymarketWalletConfig stores optional per-wallet Polymarket Proxy/Safe execution settings (0o600).
type PolymarketWalletConfig struct {
	WalletID      string `json:"walletId"`
	SignatureType int    `json:"signatureType"`           // 0=EOA | 1=Poly/Magic Proxy | 2=Gnosis Safe
	FunderAddress string `json:"funderAddress,omitempty"` // required when signatureType is 1 or 2
	UpdatedAt     int64  `json:"updatedAt,omitempty"`
}

type polymarketWalletConfigDoc struct {
	Version int                               `json:"version"`
	Entries map[string]PolymarketWalletConfig `json:"entries"`
}

func (s *Store) polymarketWalletConfigPath() string {
	return filepath.Join(s.dir, "predictions", "wallet-config.json")
}

func (s *Store) loadPolymarketWalletConfigDocLocked() (polymarketWalletConfigDoc, error) {
	doc := polymarketWalletConfigDoc{Version: 1, Entries: map[string]PolymarketWalletConfig{}}
	raw, err := os.ReadFile(s.polymarketWalletConfigPath())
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
		doc.Entries = map[string]PolymarketWalletConfig{}
	}
	return doc, nil
}

func (s *Store) savePolymarketWalletConfigDocLocked(doc polymarketWalletConfigDoc) error {
	doc.Version = 1
	if doc.Entries == nil {
		doc.Entries = map[string]PolymarketWalletConfig{}
	}
	path := s.polymarketWalletConfigPath()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "poly-wcfg-*.tmp")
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

// GetPolymarketWalletConfig returns the saved EOA/Proxy/Safe execution config for an EVM wallet.
func (s *Store) GetPolymarketWalletConfig(walletID string) (PolymarketWalletConfig, error) {
	walletID = strings.TrimSpace(walletID)
	def := PolymarketWalletConfig{WalletID: walletID, SignatureType: 0}
	if walletID == "" {
		return def, nil
	}
	s.predictionsL2Mu.Lock()
	defer s.predictionsL2Mu.Unlock()
	doc, err := s.loadPolymarketWalletConfigDocLocked()
	if err != nil {
		return def, err
	}
	if cfg, ok := doc.Entries[walletID]; ok {
		cfg.WalletID = walletID
		return cfg, nil
	}
	return def, nil
}

// SavePolymarketWalletConfig validates and persists a wallet's Polymarket EOA/Proxy/Safe configuration.
func (s *Store) SavePolymarketWalletConfig(cfg PolymarketWalletConfig) (PolymarketWalletConfig, error) {
	cfg.WalletID = strings.TrimSpace(cfg.WalletID)
	if cfg.WalletID == "" {
		return PolymarketWalletConfig{}, errors.New("walletId is required")
	}
	if cfg.SignatureType < 0 || cfg.SignatureType > 2 {
		return PolymarketWalletConfig{}, fmt.Errorf("unsupported signatureType %d (want 0=EOA, 1=Proxy, 2=Safe)", cfg.SignatureType)
	}
	funder := strings.TrimSpace(cfg.FunderAddress)
	if cfg.SignatureType == 0 {
		funder = ""
	} else {
		if funder == "" {
			return PolymarketWalletConfig{}, errors.New("funderAddress is required for Proxy or Gnosis Safe mode")
		}
		canon, err := venuecrypto.ValidateEthereumAddress(funder)
		if err != nil {
			return PolymarketWalletConfig{}, fmt.Errorf("invalid funderAddress: %w", err)
		}
		funder = canon
	}
	cfg.FunderAddress = funder
	cfg.UpdatedAt = s.now().UTC().Unix()

	s.predictionsL2Mu.Lock()
	doc, err := s.loadPolymarketWalletConfigDocLocked()
	if err == nil {
		doc.Entries[cfg.WalletID] = cfg
		err = s.savePolymarketWalletConfigDocLocked(doc)
	}
	s.predictionsL2Mu.Unlock()
	if err != nil {
		return PolymarketWalletConfig{}, err
	}
	if rt, rErr := s.predictionsService(); rErr == nil && rt != nil {
		rt.client.InvalidateReadinessCache("")
		rt.client.InvalidatePositionsCache("")
	}
	return cfg, nil
}

func (s *Store) polymarketQueryAddressForWallet(ew custody.EVMWalletPublic) (addr string, funder string) {
	addr = ew.Address
	if cfg, err := s.GetPolymarketWalletConfig(ew.ID); err == nil && (cfg.SignatureType == 1 || cfg.SignatureType == 2) && strings.TrimSpace(cfg.FunderAddress) != "" {
		return cfg.FunderAddress, cfg.FunderAddress
	}
	return addr, ""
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

	var targets []custody.EVMWalletPublic
	if walletID != "" {
		ew, wErr := cs.GetEVMWallet(ctx, walletID)
		if wErr != nil {
			return predictions.PolymarketPositionsSummary{}, fmt.Errorf("EVM wallet lookup failed: %w", wErr)
		}
		targets = []custody.EVMWalletPublic{ew}
	} else {
		all, lErr := cs.ListEVMWallets(ctx)
		if lErr != nil {
			return predictions.PolymarketPositionsSummary{}, lErr
		}
		for _, ew := range all {
			if ew.Policy.Archived || ew.Role == custody.EVMRoleWatch {
				continue
			}
			targets = append(targets, ew)
		}
	}

	agg := predictions.PolymarketPositionsSummary{
		WalletID:  walletID,
		Positions: []predictions.PolymarketPosition{},
		Fixture:   s.providerFixture,
		CheckedAt: s.now().UTC().Unix(),
	}
	if len(targets) == 0 {
		return agg, nil
	}

	seenAddr := make(map[string]bool, len(targets))
	for _, ew := range targets {
		qAddr, funder := s.polymarketQueryAddressForWallet(ew)
		low := strings.ToLower(strings.TrimSpace(qAddr))
		if low == "" || seenAddr[low] {
			continue
		}
		seenAddr[low] = true
		if len(targets) == 1 {
			agg.Address = ew.Address
			agg.FunderAddress = funder
		}
		sub, pErr := rt.client.FetchUserPositions(ctx, ew.ID, qAddr, force)
		if pErr != nil {
			if len(targets) == 1 {
				return agg, pErr
			}
			continue
		}
		for _, pos := range sub.Positions {
			if s.providerFixture {
				s.predictionsL2Mu.Lock()
				isRedeemed := rt.fixtureRedeemed != nil && rt.fixtureRedeemed[ew.ID+":"+strings.ToLower(pos.ConditionID)]
				s.predictionsL2Mu.Unlock()
				if isRedeemed {
					continue
				}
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
	if !dryRun && s.isGlobalKillActive(ctx) {
		return custody.PolymarketRedeemResult{}, predictions.PolymarketPositionsSummary{}, errors.New("global kill switch is active; Polymarket redeem halted")
	}
	walletID = strings.TrimSpace(walletID)
	if walletID == "" {
		return custody.PolymarketRedeemResult{}, predictions.PolymarketPositionsSummary{}, errors.New("walletId (Custody V2 EVM wallet) is required")
	}
	normNet, chainID, err := polymarketNetworkChainID(network)
	if err != nil {
		return custody.PolymarketRedeemResult{}, predictions.PolymarketPositionsSummary{}, err
	}
	condClean := strings.ToLower(strings.TrimSpace(conditionID))
	if !strings.HasPrefix(condClean, "0x") || len(condClean) != 66 {
		return custody.PolymarketRedeemResult{}, predictions.PolymarketPositionsSummary{}, errors.New("conditionId must be a 32-byte 0x-prefixed hex value")
	}
	rt, err := s.predictionsService()
	if err != nil {
		return custody.PolymarketRedeemResult{}, predictions.PolymarketPositionsSummary{}, err
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return custody.PolymarketRedeemResult{}, predictions.PolymarketPositionsSummary{}, errors.New("custody signer unavailable for Polymarket redeem")
	}
	ew, err := cs.GetEVMWallet(ctx, walletID)
	if err != nil {
		return custody.PolymarketRedeemResult{}, predictions.PolymarketPositionsSummary{}, fmt.Errorf("EVM wallet lookup failed: %w", err)
	}
	if ew.Role == custody.EVMRoleWatch || ew.Role == custody.EVMRoleVault {
		return custody.PolymarketRedeemResult{}, predictions.PolymarketPositionsSummary{}, custody.ErrRoleDenied
	}
	if ew.Policy.Archived || ew.Policy.Frozen {
		return custody.PolymarketRedeemResult{}, predictions.PolymarketPositionsSummary{}, custody.ErrPolicyDenied
	}

	if s.providerFixture {
		state := "confirmed"
		txHash := "0xfixturepolyredeem00000000000000000000000000000000000000000000001"
		if dryRun {
			state = "simulated"
			txHash = ""
		} else {
			s.predictionsL2Mu.Lock()
			if rt.fixtureRedeemed == nil {
				rt.fixtureRedeemed = make(map[string]bool)
			}
			rt.fixtureRedeemed[ew.ID+":"+condClean] = true
			s.predictionsL2Mu.Unlock()
		}
		contract := predictions.PolygonCTF
		if negRisk {
			contract = predictions.MainnetNegRiskAdapter
		}
		res := custody.PolymarketRedeemResult{
			WalletID:    ew.ID,
			Address:     ew.Address,
			Network:     normNet,
			ChainID:     chainID,
			Contract:    contract,
			ConditionID: condClean,
			NegRisk:     negRisk,
			TxHash:      txHash,
			State:       state,
		}
		pos, _ := s.ListPolymarketPositions(ctx, ew.ID, true)
		return res, pos, nil
	}

	res, err := cs.RedeemPolymarketPosition(ctx, ew.ID, custody.PolymarketRedeemRequest{
		Network:        normNet,
		ConditionID:    condClean,
		NegRisk:        negRisk,
		YesAmountAtoms: strings.TrimSpace(yesAtoms),
		NoAmountAtoms:  strings.TrimSpace(noAtoms),
		DryRun:         dryRun,
	}, "owner")
	if err != nil {
		return res, predictions.PolymarketPositionsSummary{}, err
	}
	rt.client.InvalidateReadinessCache(ew.Address)
	rt.client.InvalidatePositionsCache("")
	pos, _ := s.ListPolymarketPositions(ctx, ew.ID, true)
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

// collectPolymarketJournalEntries converts closed Polymarket trade round-trips (FIFO per tokenId)
// and redeemable resolved positions into deduplicated desk.JournalEntry rows.
func (s *Store) collectPolymarketJournalEntries(ctx context.Context, nowMs int64) []desk.JournalEntry {
	rt, err := s.predictionsService()
	if err != nil || rt == nil {
		return nil
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return nil
	}
	wallets, err := cs.ListEVMWallets(ctx)
	if err != nil || len(wallets) == 0 {
		return nil
	}

	type polyLot struct {
		qty    float64
		px     float64
		openMs int64
	}
	var out []desk.JournalEntry
	seenAddr := make(map[string]bool, len(wallets))

	for _, ew := range wallets {
		if ew.Policy.Archived || ew.Role == custody.EVMRoleWatch {
			continue
		}
		qAddr, _ := s.polymarketQueryAddressForWallet(ew)
		low := strings.ToLower(strings.TrimSpace(qAddr))
		if low == "" || seenAddr[low] {
			continue
		}
		seenAddr[low] = true

		trades, tErr := rt.client.FetchUserTrades(ctx, qAddr, 200)
		if tErr == nil && len(trades) > 0 {
			sort.Slice(trades, func(i, j int) bool { return trades[i].Timestamp < trades[j].Timestamp })
			lotsByToken := make(map[string][]polyLot)
			for _, tr := range trades {
				tokKey := tr.TokenID
				if tokKey == "" {
					tokKey = tr.ConditionID + ":" + tr.Outcome
				}
				tsMs := tr.Timestamp * 1000
				if tsMs <= 0 {
					tsMs = nowMs
				}
				if tr.Side == "BUY" {
					lotsByToken[tokKey] = append(lotsByToken[tokKey], polyLot{qty: tr.Size, px: tr.Price, openMs: tsMs})
					continue
				}
				if tr.Side != "SELL" {
					continue
				}
				lots := lotsByToken[tokKey]
				rem := tr.Size
				var matched, entryCost float64
				var openMs int64
				for rem > 1e-9 && len(lots) > 0 {
					take := math.Min(rem, lots[0].qty)
					matched += take
					entryCost += take * lots[0].px
					if openMs == 0 || (lots[0].openMs > 0 && lots[0].openMs < openMs) {
						openMs = lots[0].openMs
					}
					lots[0].qty -= take
					rem -= take
					if lots[0].qty <= 1e-9 {
						lots = lots[1:]
					}
				}
				lotsByToken[tokKey] = lots
				if matched <= 1e-9 {
					continue
				}
				entryPx := entryCost / matched
				netPnL := (tr.Price - entryPx) * matched
				outcome := desk.OutcomeClosedFlat
				if netPnL > 0.0001 {
					outcome = desk.OutcomeClosedWin
				} else if netPnL < -0.0001 {
					outcome = desk.OutcomeClosedLoss
				}
				sym := nonEmpty(tr.Slug, tr.Outcome)
				if len(sym) > 36 {
					sym = sym[:36]
				}
				sum := sha256.Sum256([]byte(fmt.Sprintf("poly|%s|%s|%d|%.6f|%.4f", low, tr.TransactionHash, tr.Timestamp, matched, tr.Price)))
				out = append(out, desk.JournalEntry{
					ID:         "poly_" + hex.EncodeToString(sum[:6]),
					CycleID:    "polymarket_roundtrip",
					Seat:       desk.SeatID("polymarket"),
					Source:     "polymarket",
					Venue:      "polymarket",
					Symbol:     strings.ToUpper(sym) + " (" + strings.ToUpper(tr.Outcome) + ")",
					ScriptID:   "polymarket-clob",
					Side:       "BUY",
					Mode:       "live",
					Outcome:    outcome,
					Score:      8.0,
					EntryPrice: math.Round(entryPx*10000) / 10000,
					ExitPrice:  tr.Price,
					Quantity:   math.Round(matched*10000) / 10000,
					PnLUSD:     math.Round(netPnL*100) / 100,
					SetupTag:   "polymarket",
					Reason:     nonEmpty(tr.Title, "Polymarket CLOB close"),
					CreatedAt:  openMs,
					ClosedAt:   tsMs,
					UpdatedAt:  tsMs,
				})
			}
		}
	}
	return out
}

// SyncPolymarketJournal imports settled Polymarket trade round-trips into desk_journal without duplicates.
func (s *Store) SyncPolymarketJournal(ctx context.Context) (map[string]any, error) {
	svc, err := s.deskService()
	if err != nil {
		return nil, err
	}
	entries := s.collectPolymarketJournalEntries(ctx, s.now().UTC().UnixMilli())
	synced, skipped := 0, 0
	for _, je := range entries {
		inserted, uErr := svc.UpsertExternalJournalEntry(ctx, je)
		if uErr != nil || !inserted {
			skipped++
		} else {
			synced++
		}
	}
	return map[string]any{
		"synced":  synced,
		"skipped": skipped,
		"entries": entries,
	}, nil
}
