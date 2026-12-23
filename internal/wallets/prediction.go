package wallets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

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

func (s *Service) polymarketWalletConfigPath() string {
	return filepath.Join(s.Dir, "predictions", "wallet-config.json")
}

func (s *Service) loadPolymarketWalletConfigDocLocked() (polymarketWalletConfigDoc, error) {
	var doc polymarketWalletConfigDoc
	raw, err := s.ReadPrivate(s.polymarketWalletConfigPath())
	if errors.Is(err, os.ErrNotExist) {
		return polymarketWalletConfigDoc{Version: 1, Entries: make(map[string]PolymarketWalletConfig)}, nil
	}
	if err != nil {
		return doc, err
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return doc, err
	}
	if doc.Version != 1 || doc.Entries == nil {
		return doc, errors.New("invalid prediction wallet configuration")
	}
	for id, cfg := range doc.Entries {
		if id == "" || cfg.WalletID != id || strings.TrimSpace(id) != id || cfg.SignatureType == 0 && cfg.FunderAddress != "" {
			return doc, errors.New("inconsistent prediction funding identity")
		}
		validated, err := validateFunding(cfg)
		if err != nil {
			return doc, err
		}
		doc.Entries[id] = validated
	}
	return doc, nil
}

func validateFunding(cfg PolymarketWalletConfig) (PolymarketWalletConfig, error) {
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

	return cfg, nil
}

func (s *Service) GetPolymarketWalletConfig(id string) (PolymarketWalletConfig, error) {
	id = strings.TrimSpace(id)
	s.configMu.Lock()
	defer s.configMu.Unlock()
	doc, err := s.loadPolymarketWalletConfigDocLocked()
	if err != nil {
		return PolymarketWalletConfig{}, err
	}
	if cfg, ok := doc.Entries[id]; ok {
		return cfg, nil
	}
	return PolymarketWalletConfig{WalletID: id}, nil
}

func (s *Service) SavePolymarketWalletConfig(cfg PolymarketWalletConfig) (PolymarketWalletConfig, error) {
	cfg, err := validateFunding(cfg)
	if err != nil {
		return PolymarketWalletConfig{}, err
	}
	s.configMu.Lock()
	doc, err := s.loadPolymarketWalletConfigDocLocked()
	if err == nil {
		cfg.UpdatedAt = s.Now().UTC().Unix()
		doc.Entries[cfg.WalletID] = cfg
		err = s.WritePrivate(s.polymarketWalletConfigPath(), doc)
	}
	s.configMu.Unlock()
	if err != nil {
		return PolymarketWalletConfig{}, err
	}
	s.InvalidatePrediction()
	return cfg, nil
}

func (s *Service) PredictionFunding(id string) (tradeaccounts.PredictionFunding, error) {
	cfg, err := s.GetPolymarketWalletConfig(id)
	return tradeaccounts.PredictionFunding{SignatureType: cfg.SignatureType, FunderAddress: cfg.FunderAddress}, err
}

// Positions and journal use the same public query identity. A named
// read-only view never confers the trading eligibility used in the ticket.
func (s *Service) PredictionTargets(ctx context.Context, cs custody.Backend, id string) ([]tradeaccounts.PredictionTarget, error) {
	var ws []custody.EVMWalletPublic
	if id != "" {
		w, err := LookupEVM(ctx, cs, id)
		if err != nil {
			return nil, err
		}
		ws = []custody.EVMWalletPublic{w}
	} else {
		var err error
		ws, err = listEVMWallets(ctx, cs)
		if err != nil {
			return nil, err
		}
	}
	s.configMu.Lock()
	defer s.configMu.Unlock()
	doc, err := s.loadPolymarketWalletConfigDocLocked()
	if err != nil {
		return nil, err
	}
	var out []tradeaccounts.PredictionTarget
	seen := make(map[string]bool)
	for _, w := range ws {
		if id == "" && (w.Policy.Archived || w.Role == custody.EVMRoleWatch) {
			continue
		}
		funder := doc.Entries[w.ID].FunderAddress
		addr := nonEmpty(funder, w.Address)
		key := strings.ToLower(strings.TrimSpace(addr))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, tradeaccounts.PredictionTarget{ID: w.ID, Address: w.Address, FunderAddress: funder, QueryAddress: addr})
	}
	return out, nil
}

func (s *Service) PredictionAccounts(ctx context.Context) []map[string]any {
	cs, err := s.Backend()
	if err != nil || cs == nil {
		return nil
	}
	ws, err := listEVMWallets(ctx, cs)
	if err != nil {
		return nil
	}
	var out []map[string]any
	for _, w := range ws {
		if tradeaccounts.TradingEVMWallet(w) {
			out = append(out, map[string]any{"id": w.ID, "name": w.Name, "address": w.Address, "role": w.Role, "frozen": w.Policy.Frozen})
		}
	}
	return out
}
