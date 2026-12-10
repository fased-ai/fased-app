package core

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	if s.isGlobalKillActive(ctx) {
		return PolymarketL2Status{}, errors.New("global kill switch is active; Polymarket key derivation halted")
	}
	walletID = strings.TrimSpace(walletID)
	if walletID == "" {
		return PolymarketL2Status{}, errors.New("walletId (Custody V2 EVM wallet) is required")
	}
	normNet, chainID, err := polymarketNetworkChainID(network)
	if err != nil {
		return PolymarketL2Status{}, err
	}
	rt, err := s.predictionsService()
	if err != nil {
		return PolymarketL2Status{}, err
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return PolymarketL2Status{}, errors.New("custody signer unavailable for Polymarket L2 derivation")
	}
	ew, err := cs.GetEVMWallet(ctx, walletID)
	if err != nil {
		return PolymarketL2Status{}, fmt.Errorf("EVM wallet lookup failed: %w", err)
	}
	if ew.Role == custody.EVMRoleWatch || ew.Role == custody.EVMRoleVault {
		return PolymarketL2Status{}, custody.ErrRoleDenied
	}
	if ew.Policy.Archived || ew.Policy.Frozen {
		return PolymarketL2Status{}, custody.ErrPolicyDenied
	}

	ts := s.now().UTC().Unix()
	domain, structHash, err := predictions.BuildClobAuthTypedData(ew.Address, ts, 0, chainID)
	if err != nil {
		return PolymarketL2Status{}, err
	}
	signed, err := cs.SignEVMTypedData(ctx, ew.ID, custody.EVMSignTypedDataRequest{
		Domain:        domain,
		StructHashHex: "0x" + hex.EncodeToString(structHash[:]),
	}, "owner")
	if err != nil {
		return PolymarketL2Status{}, err
	}
	sigHex := formatEIP712SigHex(signed.R, signed.S, signed.V)

	creds, err := rt.client.DeriveOrCreateL2Credentials(ctx, ew.Address, sigHex, ts, 0, chainID)
	if err != nil {
		return PolymarketL2Status{}, err
	}

	key := polymarketL2Key(ew.ID, chainID)
	pluginID := "polymarket-l2:" + key
	sealedKey, err := s.sealPluginValue(pluginID, "apiKey", creds.APIKey)
	if err != nil {
		return PolymarketL2Status{}, fmt.Errorf("seal polymarket L2 apiKey: %w", err)
	}
	sealedSecret, err := s.sealPluginValue(pluginID, "secret", creds.Secret)
	if err != nil {
		return PolymarketL2Status{}, fmt.Errorf("seal polymarket L2 secret: %w", err)
	}
	sealedPass, err := s.sealPluginValue(pluginID, "passphrase", creds.Passphrase)
	if err != nil {
		return PolymarketL2Status{}, fmt.Errorf("seal polymarket L2 passphrase: %w", err)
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
	doc, err := s.loadPolymarketL2DocLocked()
	if err == nil {
		doc.Entries[key] = entry
		err = s.savePolymarketL2DocLocked(doc)
	}
	s.predictionsL2Mu.Unlock()
	if err != nil {
		return PolymarketL2Status{}, err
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
