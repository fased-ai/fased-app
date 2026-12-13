package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const maxWatchedWallets = 500

// WatchedWallet tracks an external Solana, EVM, or Hyperliquid address (or token mint) for monitoring & alerts.
type WatchedWallet struct {
	ID                string   `json:"id"`
	Chain             string   `json:"chain"`          // solana | evm | hyperliquid
	Kind              string   `json:"kind,omitempty"` // wallet | token (default wallet)
	Symbol            string   `json:"symbol,omitempty"`
	Name              string   `json:"name,omitempty"`
	ChainID           int      `json:"chainId,omitempty"`
	Address           string   `json:"address"`
	Label             string   `json:"label"`
	Tags              []string `json:"tags,omitempty"`
	Verified          *bool    `json:"verified,omitempty"`
	IsSus             bool     `json:"isSus,omitempty"`
	PriceUSD          float64  `json:"priceUsd,omitempty"`
	Change24hPct      *float64 `json:"change24hPct,omitempty"`
	LiquidityUSD      float64  `json:"liquidityUsd,omitempty"`
	MarketCapUSD      float64  `json:"marketCapUsd,omitempty"`
	WatchAssets       bool     `json:"watchAssets"`
	WatchActivity     bool     `json:"watchActivity"`
	WatchSend         bool     `json:"watchSend"`
	WatchReceive      bool     `json:"watchReceive"`
	MinDeltaUSD       float64  `json:"minDeltaUsd,omitempty"`
	AlertsEnabled     bool     `json:"alertsEnabled"`
	LastBalanceNative string   `json:"lastBalanceNative,omitempty"`
	LastBalanceUSD    float64  `json:"lastBalanceUsd,omitempty"`
	LastTxHash        string   `json:"lastTxHash,omitempty"`
	LastCheckedAt     int64    `json:"lastCheckedAt,omitempty"`
	LastEventSummary  string   `json:"lastEventSummary,omitempty"`
	CreatedAt         int64    `json:"createdAt"`
}

// WatchedWalletInput creates a watched address or token entry.
type WatchedWalletInput struct {
	Chain         string   `json:"chain,omitempty"`
	Kind          string   `json:"kind,omitempty"`
	Symbol        string   `json:"symbol,omitempty"`
	ChainID       int      `json:"chainId,omitempty"`
	Address       string   `json:"address"`
	Label         string   `json:"label,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	WatchAssets   *bool    `json:"watchAssets,omitempty"`
	WatchActivity *bool    `json:"watchActivity,omitempty"`
	WatchSend     *bool    `json:"watchSend,omitempty"`
	WatchReceive  *bool    `json:"watchReceive,omitempty"`
	MinDeltaUSD   *float64 `json:"minDeltaUsd,omitempty"`
	AlertsEnabled *bool    `json:"alertsEnabled,omitempty"`
}

// WatchedWalletPatch updates watch filters or tags on an existing entry.
type WatchedWalletPatch struct {
	Kind          *string   `json:"kind,omitempty"`
	Symbol        *string   `json:"symbol,omitempty"`
	Label         *string   `json:"label,omitempty"`
	Tags          *[]string `json:"tags,omitempty"`
	WatchAssets   *bool     `json:"watchAssets,omitempty"`
	WatchActivity *bool     `json:"watchActivity,omitempty"`
	WatchSend     *bool     `json:"watchSend,omitempty"`
	WatchReceive  *bool     `json:"watchReceive,omitempty"`
	MinDeltaUSD   *float64  `json:"minDeltaUsd,omitempty"`
	AlertsEnabled *bool     `json:"alertsEnabled,omitempty"`
}

// WatchedWalletBatchRequest imports multiple addresses from a .txt or .csv list.
type WatchedWalletBatchRequest struct {
	RawText       string   `json:"rawText"`
	DefaultChain  string   `json:"defaultChain,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	WatchAssets   *bool    `json:"watchAssets,omitempty"`
	WatchActivity *bool    `json:"watchActivity,omitempty"`
	WatchSend     *bool    `json:"watchSend,omitempty"`
	WatchReceive  *bool    `json:"watchReceive,omitempty"`
	MinDeltaUSD   *float64 `json:"minDeltaUsd,omitempty"`
	AlertsEnabled *bool    `json:"alertsEnabled,omitempty"`
}

// WatchedWalletBatchResult summarizes bulk .txt import results.
type WatchedWalletBatchResult struct {
	Added   int             `json:"added"`
	Skipped int             `json:"skipped"`
	Errors  []string        `json:"errors,omitempty"`
	Items   []WatchedWallet `json:"items"`
}

// WatchedWalletCheckEvent describes one detected movement on a watched address.
type WatchedWalletCheckEvent struct {
	WalletID  string `json:"walletId"`
	Chain     string `json:"chain"`
	Address   string `json:"address"`
	Label     string `json:"label"`
	Direction string `json:"direction"` // receive | send | activity
	Summary   string `json:"summary"`
	TxHash    string `json:"txHash,omitempty"`
	CheckedAt int64  `json:"checkedAt"`
}

// WatchedWalletCheckResult reports watchlist check execution summary.
type WatchedWalletCheckResult struct {
	Checked int                       `json:"checked"`
	Events  []WatchedWalletCheckEvent `json:"events"`
	Items   []WatchedWallet           `json:"items"`
}

func (s *Store) watchedWalletsPath() string {
	return filepath.Join(s.dir, "watched-wallets.json")
}

func newWatchID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("wch_%d", time.Now().UnixNano())
	}
	return "wch_" + hex.EncodeToString(b[:])
}

func (s *Store) loadWatchedWalletsLocked() ([]WatchedWallet, error) {
	raw, err := os.ReadFile(s.watchedWalletsPath())
	if errors.Is(err, os.ErrNotExist) {
		return []WatchedWallet{}, nil
	}
	if err != nil {
		return nil, err
	}
	var list []WatchedWallet
	if err := json.Unmarshal(raw, &list); err != nil {
		return []WatchedWallet{}, nil
	}
	return list, nil
}

func (s *Store) saveWatchedWalletsLocked(list []WatchedWallet) error {
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.watchedWalletsPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.watchedWalletsPath())
}

func boolOrDefault(ptr *bool, fallback bool) bool {
	if ptr == nil {
		return fallback
	}
	return *ptr
}

func normalizeWatchedAddress(chainHint, rawAddr string) (chain, canonical string, err error) {
	addr := strings.TrimSpace(rawAddr)
	if addr == "" {
		return "", "", errors.New("address required")
	}
	hint := strings.ToLower(strings.TrimSpace(chainHint))
	if hint == "hyperliquid" || hint == "hl" {
		cleanHL, eErr := venuecrypto.ValidateEthereumAddress(addr)
		if eErr != nil {
			return "", "", fmt.Errorf("invalid Hyperliquid address %q", addr)
		}
		return "hyperliquid", cleanHL, nil
	}
	if hint == "evm" || (hint == "" && strings.HasPrefix(strings.ToLower(addr), "0x")) {
		cleanEVM, eErr := venuecrypto.ValidateEthereumAddress(addr)
		if eErr != nil {
			return "", "", fmt.Errorf("invalid EVM address %q", addr)
		}
		return "evm", cleanEVM, nil
	}
	if hint == "solana" || hint == "" {
		cleanSol, _, sErr := custody.ValidateSolanaPublicAddress(addr)
		if sErr != nil {
			return "", "", fmt.Errorf("invalid Solana address %q", addr)
		}
		return "solana", cleanSol, nil
	}
	return "", "", fmt.Errorf("unsupported chain %q", chainHint)
}

func normalizeWatchKind(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "token") {
		return "token"
	}
	return "wallet"
}

func normalizeWatchTags(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, t := range in {
		clean := strings.TrimSpace(t)
		if clean == "" {
			continue
		}
		if len(clean) > 24 {
			clean = clean[:24]
		}
		key := strings.ToLower(clean)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, clean)
		if len(out) >= 8 {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func shortWatchAddr(addr string) string {
	if len(addr) <= 14 {
		return addr
	}
	return addr[:6] + "..." + addr[len(addr)-4:]
}

func (s *Store) enrichWatchedSolanaTokens(ctx context.Context, list []WatchedWallet) []WatchedWallet {
	if s == nil || len(list) == 0 {
		return list
	}
	seen := make(map[string]struct{}, len(list))
	mints := make([]string, 0, len(list))
	for _, w := range list {
		if normalizeWatchKind(w.Kind) != "token" || w.Chain != "solana" {
			continue
		}
		mint := strings.TrimSpace(w.Address)
		if mint == "" {
			continue
		}
		if _, ok := seen[mint]; ok {
			continue
		}
		seen[mint] = struct{}{}
		mints = append(mints, mint)
		if len(mints) >= 100 {
			break
		}
	}
	if len(mints) == 0 {
		return list
	}
	eng, err := s.solTokens()
	if err != nil || eng == nil {
		return list
	}
	subCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	metas := eng.LookupMints(subCtx, mints, nil)
	prices := eng.FetchPrices(subCtx, mints)

	out := make([]WatchedWallet, len(list))
	copy(out, list)
	for i := range out {
		if normalizeWatchKind(out[i].Kind) != "token" || out[i].Chain != "solana" {
			continue
		}
		mint := strings.TrimSpace(out[i].Address)
		if m, ok := metas[mint]; ok {
			if strings.TrimSpace(out[i].Symbol) == "" && strings.TrimSpace(m.Symbol) != "" {
				sym := strings.TrimSpace(m.Symbol)
				if len(sym) > 16 {
					sym = sym[:16]
				}
				out[i].Symbol = sym
			}
			if name := strings.TrimSpace(m.Name); name != "" {
				out[i].Name = name
			}
			if strings.TrimSpace(out[i].Label) == "" || out[i].Label == shortWatchAddr(mint) {
				if out[i].Name != "" {
					out[i].Label = out[i].Name
				} else if out[i].Symbol != "" {
					out[i].Label = out[i].Symbol
				}
			}
			out[i].Verified = m.Verified
			out[i].IsSus = m.IsSus
			if m.LiquidityUSD > 0 {
				out[i].LiquidityUSD = m.LiquidityUSD
			}
			if m.MarketCapUSD > 0 {
				out[i].MarketCapUSD = m.MarketCapUSD
			}
			if m.PriceUSD > 0 {
				out[i].PriceUSD = m.PriceUSD
			}
			if m.Change24hPct != nil {
				out[i].Change24hPct = m.Change24hPct
			}
		}
		if p, ok := prices[mint]; ok && p.USDPrice > 0 {
			out[i].PriceUSD = p.USDPrice
			if p.Change24hPct != nil {
				out[i].Change24hPct = p.Change24hPct
			}
		}
	}
	return out
}

func (s *Store) ListWatchedWallets(ctx context.Context) ([]WatchedWallet, error) {
	if s == nil {
		return nil, errors.New("store unavailable")
	}
	s.watchMu.Lock()
	list, err := s.loadWatchedWalletsLocked()
	s.watchMu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.enrichWatchedSolanaTokens(ctx, list), nil
}

func (s *Store) AddWatchedWallet(ctx context.Context, in WatchedWalletInput) (WatchedWallet, error) {
	if s == nil {
		return WatchedWallet{}, errors.New("store unavailable")
	}
	chain, addr, err := normalizeWatchedAddress(in.Chain, in.Address)
	if err != nil {
		return WatchedWallet{}, err
	}
	kind := normalizeWatchKind(in.Kind)
	label := strings.TrimSpace(in.Label)
	if len(label) > 64 {
		label = label[:64]
	}
	if label == "" {
		label = shortWatchAddr(addr)
	}
	sym := strings.TrimSpace(in.Symbol)
	if len(sym) > 16 {
		sym = sym[:16]
	}
	minDelta := 0.0
	if in.MinDeltaUSD != nil && *in.MinDeltaUSD >= 0 {
		minDelta = *in.MinDeltaUSD
	}
	var tokenMetaPreview *WatchedWallet
	if kind == "token" && chain == "solana" {
		enriched := s.enrichWatchedSolanaTokens(ctx, []WatchedWallet{{
			Chain:   chain,
			Kind:    kind,
			Symbol:  sym,
			Address: addr,
			Label:   label,
		}})
		if len(enriched) == 1 {
			tokenMetaPreview = &enriched[0]
			if sym == "" && tokenMetaPreview.Symbol != "" {
				sym = tokenMetaPreview.Symbol
			}
			if (label == "" || label == shortWatchAddr(addr)) && tokenMetaPreview.Label != "" {
				label = tokenMetaPreview.Label
			}
		}
	}

	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	list, err := s.loadWatchedWalletsLocked()
	if err != nil {
		return WatchedWallet{}, err
	}
	if len(list) >= maxWatchedWallets {
		return WatchedWallet{}, fmt.Errorf("watch list capped at %d addresses", maxWatchedWallets)
	}
	for _, item := range list {
		if item.Chain == chain && strings.EqualFold(item.Address, addr) {
			return WatchedWallet{}, errors.New("address is already in watchlist")
		}
	}

	now := time.Now().Unix()
	if s.now != nil {
		now = s.now().Unix()
	}
	rec := WatchedWallet{
		ID:            newWatchID(),
		Chain:         chain,
		Kind:          kind,
		Symbol:        sym,
		ChainID:       in.ChainID,
		Address:       addr,
		Label:         label,
		Tags:          normalizeWatchTags(in.Tags),
		WatchAssets:   boolOrDefault(in.WatchAssets, true),
		WatchActivity: boolOrDefault(in.WatchActivity, true),
		WatchSend:     boolOrDefault(in.WatchSend, true),
		WatchReceive:  boolOrDefault(in.WatchReceive, true),
		MinDeltaUSD:   minDelta,
		AlertsEnabled: boolOrDefault(in.AlertsEnabled, true),
		CreatedAt:     now,
	}
	if tokenMetaPreview != nil {
		rec.Name = tokenMetaPreview.Name
		rec.Verified = tokenMetaPreview.Verified
		rec.IsSus = tokenMetaPreview.IsSus
		rec.PriceUSD = tokenMetaPreview.PriceUSD
		rec.Change24hPct = tokenMetaPreview.Change24hPct
		rec.LiquidityUSD = tokenMetaPreview.LiquidityUSD
		rec.MarketCapUSD = tokenMetaPreview.MarketCapUSD
	}
	list = append([]WatchedWallet{rec}, list...)
	if err := s.saveWatchedWalletsLocked(list); err != nil {
		return WatchedWallet{}, err
	}
	return rec, nil
}

func parseWatchBatchLine(line string) (chainHint, addr, label string, ok bool) {
	clean := strings.TrimSpace(line)
	if clean == "" || strings.HasPrefix(clean, "#") || strings.HasPrefix(clean, "//") {
		return "", "", "", false
	}
	if idx := strings.Index(clean, "#"); idx > 0 {
		label = strings.TrimSpace(clean[idx+1:])
		clean = strings.TrimSpace(clean[:idx])
	}
	parts := strings.Split(clean, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	switch {
	case len(parts) >= 3:
		cLow := strings.ToLower(parts[0])
		if cLow == "solana" || cLow == "sol" {
			chainHint = "solana"
		} else if cLow == "hyperliquid" || cLow == "hl" {
			chainHint = "hyperliquid"
		} else if cLow == "evm" || cLow == "eth" || cLow == "arb" || cLow == "base" {
			chainHint = "evm"
		}
		addr = parts[1]
		if label == "" {
			label = parts[2]
		}
	case len(parts) == 2:
		if _, _, err0 := normalizeWatchedAddress("", parts[0]); err0 == nil {
			addr = parts[0]
			if label == "" {
				label = parts[1]
			}
		} else {
			label = parts[0]
			addr = parts[1]
		}
	default:
		fields := strings.Fields(clean)
		addr = fields[0]
		if len(fields) > 1 && label == "" {
			label = strings.Join(fields[1:], " ")
		}
	}
	return chainHint, addr, label, strings.TrimSpace(addr) != ""
}

func (s *Store) BatchImportWatchedWallets(_ context.Context, req WatchedWalletBatchRequest) (WatchedWalletBatchResult, error) {
	if s == nil {
		return WatchedWalletBatchResult{}, errors.New("store unavailable")
	}
	lines := strings.Split(req.RawText, "\n")
	if len(lines) > 1000 {
		return WatchedWalletBatchResult{}, errors.New("batch import limited to 1000 lines per request")
	}
	minDelta := 0.0
	if req.MinDeltaUSD != nil && *req.MinDeltaUSD >= 0 {
		minDelta = *req.MinDeltaUSD
	}

	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	list, err := s.loadWatchedWalletsLocked()
	if err != nil {
		return WatchedWalletBatchResult{}, err
	}
	seen := make(map[string]bool, len(list))
	for _, w := range list {
		seen[w.Chain+"|"+strings.ToLower(w.Address)] = true
	}

	now := time.Now().Unix()
	if s.now != nil {
		now = s.now().Unix()
	}

	added := 0
	skipped := 0
	var errs []string
	var created []WatchedWallet

	for idx, rawLine := range lines {
		chainHint, addrRaw, label, hasData := parseWatchBatchLine(rawLine)
		if !hasData {
			continue
		}
		if chainHint == "" && strings.TrimSpace(req.DefaultChain) != "" {
			// Only override auto-detection if raw address isn't 0x...
			if !strings.HasPrefix(strings.ToLower(addrRaw), "0x") {
				chainHint = strings.TrimSpace(req.DefaultChain)
			}
		}
		chain, addr, nErr := normalizeWatchedAddress(chainHint, addrRaw)
		if nErr != nil {
			errs = append(errs, fmt.Sprintf("line %d: %s", idx+1, nErr.Error()))
			continue
		}
		key := chain + "|" + strings.ToLower(addr)
		if seen[key] {
			skipped++
			continue
		}
		if len(list)+len(created) >= maxWatchedWallets {
			errs = append(errs, fmt.Sprintf("line %d: watch list cap (%d) reached", idx+1, maxWatchedWallets))
			break
		}
		seen[key] = true
		cleanLabel := strings.TrimSpace(label)
		if len(cleanLabel) > 64 {
			cleanLabel = cleanLabel[:64]
		}
		if cleanLabel == "" {
			cleanLabel = shortWatchAddr(addr)
		}
		rec := WatchedWallet{
			ID:            newWatchID(),
			Chain:         chain,
			Kind:          "wallet",
			Address:       addr,
			Label:         cleanLabel,
			Tags:          normalizeWatchTags(req.Tags),
			WatchAssets:   boolOrDefault(req.WatchAssets, true),
			WatchActivity: boolOrDefault(req.WatchActivity, true),
			WatchSend:     boolOrDefault(req.WatchSend, true),
			WatchReceive:  boolOrDefault(req.WatchReceive, true),
			MinDeltaUSD:   minDelta,
			AlertsEnabled: boolOrDefault(req.AlertsEnabled, true),
			CreatedAt:     now,
		}
		created = append(created, rec)
		added++
	}

	if len(created) > 0 {
		list = append(created, list...)
		if err := s.saveWatchedWalletsLocked(list); err != nil {
			return WatchedWalletBatchResult{}, err
		}
	}
	return WatchedWalletBatchResult{
		Added:   added,
		Skipped: skipped,
		Errors:  errs,
		Items:   list,
	}, nil
}

func (s *Store) UpdateWatchedWallet(_ context.Context, id string, patch WatchedWalletPatch) (WatchedWallet, error) {
	if s == nil {
		return WatchedWallet{}, errors.New("store unavailable")
	}
	cleanID := strings.TrimSpace(id)
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	list, err := s.loadWatchedWalletsLocked()
	if err != nil {
		return WatchedWallet{}, err
	}
	for i := range list {
		if list[i].ID != cleanID {
			continue
		}
		if patch.Kind != nil {
			list[i].Kind = normalizeWatchKind(*patch.Kind)
		}
		if patch.Symbol != nil {
			sym := strings.TrimSpace(*patch.Symbol)
			if len(sym) > 16 {
				sym = sym[:16]
			}
			list[i].Symbol = sym
		}
		if patch.Label != nil {
			lbl := strings.TrimSpace(*patch.Label)
			if len(lbl) > 64 {
				lbl = lbl[:64]
			}
			if lbl != "" {
				list[i].Label = lbl
			}
		}
		if patch.Tags != nil {
			list[i].Tags = normalizeWatchTags(*patch.Tags)
		}
		if patch.WatchAssets != nil {
			list[i].WatchAssets = *patch.WatchAssets
		}
		if patch.WatchActivity != nil {
			list[i].WatchActivity = *patch.WatchActivity
		}
		if patch.WatchSend != nil {
			list[i].WatchSend = *patch.WatchSend
		}
		if patch.WatchReceive != nil {
			list[i].WatchReceive = *patch.WatchReceive
		}
		if patch.MinDeltaUSD != nil && *patch.MinDeltaUSD >= 0 {
			list[i].MinDeltaUSD = *patch.MinDeltaUSD
		}
		if patch.AlertsEnabled != nil {
			list[i].AlertsEnabled = *patch.AlertsEnabled
		}
		if err := s.saveWatchedWalletsLocked(list); err != nil {
			return WatchedWallet{}, err
		}
		return list[i], nil
	}
	return WatchedWallet{}, errors.New("watched wallet not found")
}

func (s *Store) DeleteWatchedWallet(_ context.Context, id string) (bool, error) {
	if s == nil {
		return false, errors.New("store unavailable")
	}
	cleanID := strings.TrimSpace(id)
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	list, err := s.loadWatchedWalletsLocked()
	if err != nil {
		return false, err
	}
	out := make([]WatchedWallet, 0, len(list))
	removed := false
	for _, item := range list {
		if item.ID == cleanID {
			removed = true
			continue
		}
		out = append(out, item)
	}
	if !removed {
		return false, nil
	}
	if err := s.saveWatchedWalletsLocked(out); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) resolveWatchRPCEndpoint(pluginID, fallback string) string {
	s.pluginsMu.Lock()
	defer s.pluginsMu.Unlock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil || doc == nil {
		return fallback
	}
	for _, rec := range doc.Plugins {
		if rec.ID != pluginID {
			continue
		}
		if strings.TrimSpace(rec.Endpoint) != "" {
			return strings.TrimSpace(rec.Endpoint)
		}
	}
	return fallback
}

func (s *Store) batchProbeSolanaWatchBalances(ctx context.Context, addrs []string) (map[string]float64, map[string]error, error) {
	out := make(map[string]float64, len(addrs))
	failed := make(map[string]error)
	if s.providerFixture || len(addrs) == 0 {
		return out, failed, nil
	}
	if qDec, qErr := s.CheckServiceQuotaForSource(ctx, "helius", "watch"); qErr == nil && !qDec.Allowed && (qDec.FailClosed || strings.Contains(strings.ToLower(qDec.Reason), "engine")) {
		return out, failed, errors.New("Solana RPC quota exceeded: " + qDec.Reason)
	}
	dedup := make([]string, 0, len(addrs))
	seen := make(map[string]bool, len(addrs))
	for _, a := range addrs {
		if a != "" && !seen[a] {
			seen[a] = true
			dedup = append(dedup, a)
		}
	}
	for i := 0; i < len(dedup); i += 100 {
		end := i + 100
		if end > len(dedup) {
			end = len(dedup)
		}
		chunk := dedup[i:end]
		resolved := false
		var chunkErr error
		if svc, sErr := s.custodyBackend(); sErr == nil && svc != nil {
			if res, rErr := svc.ReadDefaultSolanaAccountsSlicedRPC(ctx, chunk, 0, 1); rErr == nil && len(res.Lamports) == len(chunk) {
				for j, a := range chunk {
					out[a] = float64(res.Lamports[j]) / 1e9
				}
				resolved = true
			} else {
				if rErr != nil {
					chunkErr = rErr
				}
				if wallets, wErr := svc.ListWallets(ctx); wErr == nil {
					for _, w := range wallets {
						if !w.RPC.Configured {
							continue
						}
						if res, rErr2 := svc.ReadWalletAccountsSlicedRPC(ctx, w.ID, chunk, 0, 1); rErr2 == nil && len(res.Lamports) == len(chunk) {
							for j, a := range chunk {
								out[a] = float64(res.Lamports[j]) / 1e9
							}
							resolved = true
							chunkErr = nil
						} else if rErr2 != nil {
							chunkErr = rErr2
						}
						break
					}
				}
			}
		}
		if !resolved && (chunkErr == nil || !strings.Contains(strings.ToLower(chunkErr.Error()), "quota")) {
			endpoint := s.resolveWatchRPCEndpoint("solana-mainnet", custody.OfficialMainnetRPC)
			client := s.sharedPublicHTTPClient(8*time.Second, netguard.RefuseRedirects)
			payload, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"method":  "getMultipleAccounts",
				"params": []any{
					chunk,
					map[string]any{"encoding": "base64", "dataSlice": map[string]int{"offset": 0, "length": 0}, "commitment": "confirmed"},
				},
			})
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				chunkErr = err
			} else {
				raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					s.recordSolanaRPCUsage(endpoint, "watch.getMultipleAccounts", 1)
					var rpcResp struct {
						Result struct {
							Value []*struct {
								Lamports uint64 `json:"lamports"`
							} `json:"value"`
						} `json:"result"`
					}
					if err := json.Unmarshal(raw, &rpcResp); err == nil && len(rpcResp.Result.Value) == len(chunk) {
						for j, a := range chunk {
							if rpcResp.Result.Value[j] != nil {
								out[a] = float64(rpcResp.Result.Value[j].Lamports) / 1e9
							} else {
								out[a] = 0
							}
						}
						resolved = true
						chunkErr = nil
					} else {
						chunkErr = errors.New("solana watch getMultipleAccounts invalid response")
					}
				} else {
					chunkErr = fmt.Errorf("solana watch rpc status %d", resp.StatusCode)
				}
			}
		}
		if !resolved {
			if chunkErr == nil {
				chunkErr = errors.New("solana watch batch probe failed")
			}
			for _, a := range chunk {
				failed[a] = chunkErr
			}
			lowErr := strings.ToLower(chunkErr.Error())
			if strings.Contains(lowErr, "429") || strings.Contains(lowErr, "rate limit") || strings.Contains(lowErr, "quota") {
				for _, rem := range dedup[end:] {
					failed[rem] = chunkErr
				}
				break
			}
		}
	}
	return out, failed, nil
}

func (s *Store) probeSolanaWatchState(ctx context.Context, addr string) (nativeBal string, usdEst float64, sig string, err error) {
	if s.providerFixture {
		return "2.5000", 375.0, "5f4xFixtureWatchSig1111111111111111111111111111", nil
	}
	if qDec, qErr := s.CheckServiceQuotaForSource(ctx, "helius", "watch"); qErr == nil && !qDec.Allowed && (qDec.FailClosed || strings.Contains(strings.ToLower(qDec.Reason), "engine")) {
		return "", 0, "", errors.New("Solana RPC quota exceeded: " + qDec.Reason)
	}
	if svc, sErr := s.custodyBackend(); sErr == nil && svc != nil {
		if res, rErr := svc.ReadDefaultSolanaAccountsSlicedRPC(ctx, []string{addr}, 0, 1); rErr == nil && len(res.Lamports) > 0 {
			sol := float64(res.Lamports[0]) / 1e9
			solPrice := s.estimateSolanaBridgeInputUSD(ctx, "SOL", 1.0)
			return fmt.Sprintf("%.4f", sol), sol * solPrice, "", nil
		}
		if wallets, wErr := svc.ListWallets(ctx); wErr == nil {
			for _, w := range wallets {
				if w.RPC.Configured {
					if res, rErr := svc.ReadWalletAccountsSlicedRPC(ctx, w.ID, []string{addr}, 0, 1); rErr == nil && len(res.Lamports) > 0 {
						sol := float64(res.Lamports[0]) / 1e9
						solPrice := s.estimateSolanaBridgeInputUSD(ctx, "SOL", 1.0)
						return fmt.Sprintf("%.4f", sol), sol * solPrice, "", nil
					}
					break
				}
			}
		}
	}
	endpoint := s.resolveWatchRPCEndpoint("solana-mainnet", custody.OfficialMainnetRPC)
	client := s.sharedPublicHTTPClient(8*time.Second, netguard.RefuseRedirects)

	balPayload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "getBalance",
		"params":  []any{addr, map[string]any{"commitment": "confirmed"}},
	})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(balPayload))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, "", err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, "", fmt.Errorf("solana watch rpc status %d", resp.StatusCode)
	}
	s.recordSolanaRPCUsage(endpoint, "watch.getBalance", 1)

	var balResp struct {
		Result struct {
			Value uint64 `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &balResp); err != nil {
		return "", 0, "", err
	}
	sol := float64(balResp.Result.Value) / 1e9
	solPrice := s.estimateSolanaBridgeInputUSD(ctx, "SOL", 1.0)
	nativeBal = fmt.Sprintf("%.4f", sol)
	usdEst = sol * solPrice

	sigPayload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "getSignaturesForAddress",
		"params":  []any{addr, map[string]any{"limit": 1}},
	})
	sReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(sigPayload))
	sReq.Header.Set("Content-Type", "application/json")
	if sResp, sErr := client.Do(sReq); sErr == nil {
		sRaw, _ := io.ReadAll(io.LimitReader(sResp.Body, 64*1024))
		_ = sResp.Body.Close()
		if sResp.StatusCode == http.StatusOK {
			sigCredits := int64(1)
			if strings.Contains(strings.ToLower(endpoint), "helius") {
				sigCredits = 10
			}
			s.recordSolanaRPCUsage(endpoint, "watch.getSignaturesForAddress", sigCredits)
			var sigList struct {
				Result []struct {
					Signature string `json:"signature"`
				} `json:"result"`
			}
			if json.Unmarshal(sRaw, &sigList) == nil && len(sigList.Result) > 0 {
				sig = sigList.Result[0].Signature
			}
		}
	}
	return nativeBal, usdEst, sig, nil
}

const (
	wormholeWETHMint = "7vfCXTUXx5WJV5JADk17DUJ4ksgau7utNKj4b963voxs"
	wormholePOLMint  = "Gz7VkD4MacbEB6yC5XD3HcumEiYx2EtDYYrfikGsvopG"
)

func publicEVMRPCForWatchChain(chainID int) string {
	switch chainID {
	case 42161:
		return "https://arb1.arbitrum.io/rpc"
	case 8453:
		return "https://mainnet.base.org"
	case 10:
		return "https://mainnet.optimism.io"
	case 137:
		return "https://polygon-bor-rpc.publicnode.com"
	default:
		return "https://ethereum-rpc.publicnode.com"
	}
}

func (s *Store) estimateETHPriceUSD(ctx context.Context) float64 {
	if s != nil && !s.providerFixture {
		if eng, err := s.solTokens(); err == nil && eng != nil {
			if pm := eng.FetchPrices(ctx, []string{wormholeWETHMint}); pm[wormholeWETHMint].USDPrice > 0 {
				return pm[wormholeWETHMint].USDPrice
			}
		}
	}
	return 3000.0
}

func (s *Store) estimateNativeEVMPriceUSD(ctx context.Context, chainID int) float64 {
	if chainID == 137 {
		if s != nil && !s.providerFixture {
			if eng, err := s.solTokens(); err == nil && eng != nil {
				if pm := eng.FetchPrices(ctx, []string{wormholePOLMint}); pm[wormholePOLMint].USDPrice > 0 {
					return pm[wormholePOLMint].USDPrice
				}
			}
		}
		return 0
	}
	return s.estimateETHPriceUSD(ctx)
}

func (s *Store) probeEVMWatchState(ctx context.Context, addr string) (nativeBal string, usdEst float64, err error) {
	return s.probeEVMWatchStateForChain(ctx, addr, 1)
}

func (s *Store) probeEVMWatchStateForChain(ctx context.Context, addr string, chainID int) (nativeBal string, usdEst float64, err error) {
	if s.providerFixture {
		return "1.2500", 3750.0, nil
	}
	if qErr := s.checkEVMRPCQuota(); qErr != nil {
		return "", 0, qErr
	}
	fallbackEP := publicEVMRPCForWatchChain(chainID)
	endpoint := fallbackEP
	if chainID <= 0 || chainID == 1 {
		endpoint = s.resolveWatchRPCEndpoint("evm-mainnet", fallbackEP)
	}
	client := s.sharedPublicHTTPClient(8*time.Second, netguard.RefuseRedirects)
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "eth_getBalance",
		"params":  []any{addr, "latest"},
	})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("evm watch rpc status %d", resp.StatusCode)
	}
	s.recordEVMRPCUsage(endpoint, "watch", 1)

	var out struct {
		Result string `json:"result"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", 0, err
	}
	hexWei := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(out.Result)), "0x")
	if hexWei == "" {
		return "0.0000", 0, nil
	}
	weiBig, ok := new(big.Int).SetString(hexWei, 16)
	if !ok || weiBig.Sign() < 0 {
		return "0.0000", 0, nil
	}
	ethFloat := new(big.Float).Quo(new(big.Float).SetInt(weiBig), new(big.Float).SetFloat64(1e18))
	eth, _ := ethFloat.Float64()
	if math.IsNaN(eth) || math.IsInf(eth, 0) || eth < 0 {
		eth = 0
	}
	nativePrice := s.estimateNativeEVMPriceUSD(ctx, chainID)
	return fmt.Sprintf("%.4f", eth), eth * nativePrice, nil
}

const hyperliquidPublicInfoURL = "https://api.hyperliquid.xyz/info"

func (s *Store) probeHyperliquidWatchState(ctx context.Context, addr string) (nativeBal string, usdEst float64, sig string, posSummary string, err error) {
	if s.providerFixture {
		return "12500.00", 12500.0, "hl:BTC:+0.50", "1 open position: BTC +0.50 ($+142.30)", nil
	}
	client := s.sharedPublicHTTPClient(8*time.Second, netguard.RefuseRedirects)
	payload, _ := json.Marshal(map[string]any{
		"type": "clearinghouseState",
		"user": addr,
	})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, hyperliquidPublicInfoURL, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, "", "", err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, "", "", fmt.Errorf("hyperliquid info status %d", resp.StatusCode)
	}
	var out struct {
		MarginSummary struct {
			AccountValue string `json:"accountValue"`
		} `json:"marginSummary"`
		AssetPositions []struct {
			Position struct {
				Coin          string `json:"coin"`
				Szi           string `json:"szi"`
				UnrealizedPnl string `json:"unrealizedPnl"`
			} `json:"position"`
		} `json:"assetPositions"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", 0, "", "", err
	}
	equity, _ := strconv.ParseFloat(strings.TrimSpace(out.MarginSummary.AccountValue), 64)
	var active []string
	var fpParts []string
	for _, ap := range out.AssetPositions {
		sz, _ := strconv.ParseFloat(strings.TrimSpace(ap.Position.Szi), 64)
		if math.Abs(sz) < 1e-9 || strings.TrimSpace(ap.Position.Coin) == "" {
			continue
		}
		upnl, _ := strconv.ParseFloat(strings.TrimSpace(ap.Position.UnrealizedPnl), 64)
		fpParts = append(fpParts, fmt.Sprintf("%s:%s", ap.Position.Coin, ap.Position.Szi))
		if len(active) < 3 {
			active = append(active, fmt.Sprintf("%s %+.4g (%+.2f)", ap.Position.Coin, sz, upnl))
		}
	}
	if len(fpParts) == 0 {
		posSummary = "No open perp positions"
		sig = "hl:0"
	} else {
		posSummary = fmt.Sprintf("%d open: %s", len(fpParts), strings.Join(active, ", "))
		sig = "hl:" + strings.Join(fpParts, "|")
	}
	return fmt.Sprintf("%.2f", equity), equity, sig, posSummary, nil
}

// CheckWatchedWallets polls live RPCs (or fixture delta) and emits Notifications + Tasks events when thresholds trigger.
func (s *Store) CheckWatchedWallets(ctx context.Context, ids []string) (WatchedWalletCheckResult, error) {
	if s == nil {
		return WatchedWalletCheckResult{}, errors.New("store unavailable")
	}
	filterSet := map[string]bool{}
	for _, id := range ids {
		if clean := strings.TrimSpace(id); clean != "" {
			filterSet[clean] = true
		}
	}

	s.watchMu.Lock()
	list, err := s.loadWatchedWalletsLocked()
	s.watchMu.Unlock()
	if err != nil {
		return WatchedWalletCheckResult{}, err
	}

	now := time.Now().Unix()
	if s.now != nil {
		now = s.now().Unix()
	}

	type updatedState struct {
		id        string
		nativeBal string
		usdEst    float64
		sig       string
		summary   string
		checkedAt int64
		event     *WatchedWalletCheckEvent
	}
	var updates []updatedState
	checked := 0

	// Pre-batch ALL Solana wallet addresses into a single 1-credit getMultipleAccounts RPC call!
	var solAddrs []string
	for _, w := range list {
		if len(filterSet) > 0 && !filterSet[w.ID] {
			continue
		}
		if w.Kind != "token" && w.Chain != "evm" && w.Chain != "hyperliquid" {
			solAddrs = append(solAddrs, w.Address)
		}
	}
	solBatchBals, solBatchFailed, solQuotaErr := s.batchProbeSolanaWatchBalances(ctx, solAddrs)
	var batchSolPrice float64
	if len(solBatchBals) > 0 {
		batchSolPrice = s.estimateSolanaBridgeInputUSD(ctx, "SOL", 1.0)
	}
	enrichedTokens := s.enrichWatchedSolanaTokens(ctx, list)
	enrichedTokByID := make(map[string]WatchedWallet, len(enrichedTokens))
	for _, et := range enrichedTokens {
		if normalizeWatchKind(et.Kind) == "token" && et.Chain == "solana" {
			enrichedTokByID[et.ID] = et
		}
	}

	for _, w := range list {
		if len(filterSet) > 0 && !filterSet[w.ID] {
			continue
		}
		checked++
		var (
			nativeBal  string
			usdEst     float64
			sig        string
			posSummary string
			pErr       error
		)
		if w.Kind == "token" {
			sym := strings.TrimSpace(w.Symbol)
			if tok, ok := enrichedTokByID[w.ID]; ok {
				if sym == "" && strings.TrimSpace(tok.Symbol) != "" {
					sym = strings.TrimSpace(tok.Symbol)
				}
				if tok.PriceUSD > 0 {
					usdEst = tok.PriceUSD
					priceLine := fmt.Sprintf("%s $%.4g", nonEmpty(sym, "SPL"), tok.PriceUSD)
					if tok.Change24hPct != nil {
						priceLine += fmt.Sprintf(" (%+.1f%%)", *tok.Change24hPct)
					}
					posSummary = priceLine
				}
			}
			if sym == "" {
				sym = "Token"
			}
			if posSummary == "" {
				posSummary = "Monitoring " + sym + " holders"
			}
			nativeBal = sym
		} else {
			switch w.Chain {
			case "evm":
				nativeBal, usdEst, pErr = s.probeEVMWatchStateForChain(ctx, w.Address, w.ChainID)
			case "hyperliquid":
				nativeBal, usdEst, sig, posSummary, pErr = s.probeHyperliquidWatchState(ctx, w.Address)
			default:
				if solQuotaErr != nil {
					pErr = solQuotaErr
				} else if solVal, batched := solBatchBals[w.Address]; batched {
					nativeBal = fmt.Sprintf("%.4f", solVal)
					usdEst = solVal * batchSolPrice
				} else if fErr, didFail := solBatchFailed[w.Address]; didFail {
					pErr = fErr
				} else if s.providerFixture {
					nativeBal, usdEst, sig, pErr = s.probeSolanaWatchState(ctx, w.Address)
				} else {
					pErr = errors.New("solana watch batch balance unavailable")
				}
			}
		}
		if pErr != nil {
			continue
		}

		prevNativeNum, _ := strconv.ParseFloat(w.LastBalanceNative, 64)
		nextNativeNum, _ := strconv.ParseFloat(nativeBal, 64)
		firstObservation := w.LastCheckedAt == 0
		balChanged := !firstObservation && math.Abs(nextNativeNum-prevNativeNum) > 1e-6
		sigChanged := !firstObservation && sig != "" && sig != w.LastTxHash
		deltaUSD := math.Abs(usdEst - w.LastBalanceUSD)
		if firstObservation && s.providerFixture {
			// Fixture mode simulates an initial inbound observation so alert & task trigger pipelines are testable.
			balChanged = true
			deltaUSD = usdEst
		}

		var ev *WatchedWalletCheckEvent
		summary := w.LastEventSummary
		if posSummary != "" && (firstObservation || !balChanged) {
			summary = posSummary
		}
		if (balChanged || sigChanged) && (!balChanged || deltaUSD >= w.MinDeltaUSD) {
			dir := "activity"
			if balChanged {
				if nextNativeNum >= prevNativeNum {
					dir = "receive"
				} else {
					dir = "send"
				}
			}
			matched := (dir == "receive" && w.WatchReceive) ||
				(dir == "send" && w.WatchSend) ||
				(dir == "activity" && w.WatchActivity) ||
				(balChanged && w.WatchAssets)
			if matched {
				unit := "SOL"
				if w.Chain == "evm" {
					unit = "ETH"
				} else if w.Chain == "hyperliquid" {
					unit = "USDC"
				}
				summary = fmt.Sprintf("%s: %s balance %s %s (~$%.2f)", w.Label, strings.ToUpper(dir), nativeBal, unit, usdEst)
				if posSummary != "" {
					summary += " · " + posSummary
				}
				ev = &WatchedWalletCheckEvent{
					WalletID:  w.ID,
					Chain:     w.Chain,
					Address:   w.Address,
					Label:     w.Label,
					Direction: dir,
					Summary:   summary,
					TxHash:    sig,
					CheckedAt: now,
				}
			}
		}

		updates = append(updates, updatedState{
			id:        w.ID,
			nativeBal: nativeBal,
			usdEst:    usdEst,
			sig:       sig,
			summary:   summary,
			checkedAt: now,
			event:     ev,
		})
	}

	var events []WatchedWalletCheckEvent
	s.watchMu.Lock()
	latestList, lErr := s.loadWatchedWalletsLocked()
	if lErr == nil {
		idxByID := make(map[string]int, len(latestList))
		for idx, item := range latestList {
			idxByID[item.ID] = idx
		}
		changed := false
		for _, up := range updates {
			targetIdx, exists := idxByID[up.id]
			if !exists {
				continue
			}
			latestList[targetIdx].LastBalanceNative = up.nativeBal
			latestList[targetIdx].LastBalanceUSD = up.usdEst
			if up.sig != "" {
				latestList[targetIdx].LastTxHash = up.sig
			}
			latestList[targetIdx].LastCheckedAt = up.checkedAt
			if up.summary != "" {
				latestList[targetIdx].LastEventSummary = up.summary
			}
			if up.event != nil {
				events = append(events, *up.event)
			}
			changed = true
		}
		if changed {
			_ = s.saveWatchedWalletsLocked(latestList)
		}
		list = latestList
	}
	s.watchMu.Unlock()

	if len(events) > 0 {
		if autoSvc, aErr := s.automationService(); aErr == nil && autoSvc != nil {
			byID := map[string]WatchedWallet{}
			for _, w := range list {
				byID[w.ID] = w
			}
			for _, ev := range events {
				if w, ok := byID[ev.WalletID]; ok && w.AlertsEnabled {
					metaRaw, _ := json.Marshal(map[string]any{
						"watchId":   ev.WalletID,
						"chain":     ev.Chain,
						"address":   ev.Address,
						"direction": ev.Direction,
						"txHash":    ev.TxHash,
					})
					_, _ = autoSvc.RecordNotification(ctx, automation.Notification{
						Source:       automation.SourceWallets,
						Category:     "watch",
						EventKey:     "watch",
						Kind:         automation.KindPrice,
						Severity:     automation.SeverityInfo,
						Tone:         "info",
						Title:        fmt.Sprintf("Watched wallet activity · %s", ev.Label),
						Body:         ev.Summary,
						ActionRoute:  "wallets/watch",
						ActionLabel:  "View",
						DedupeKey:    fmt.Sprintf("watch:%s:%s:%d", ev.WalletID, ev.Direction, ev.CheckedAt),
						MetadataJSON: string(metaRaw),
					})
				}
			}
		}
		if taskEng := s.loadedTasksEngine(); taskEng != nil {
			for _, ev := range events {
				if rawEv, mErr := json.Marshal(ev); mErr == nil {
					taskEng.EmitEvent(ctx, "wallet.watch.activity", string(rawEv))
				}
			}
		}
	}

	return WatchedWalletCheckResult{
		Checked: checked,
		Events:  events,
		Items:   s.enrichWatchedSolanaTokens(ctx, list),
	}, nil
}

func (h *HTTPHandler) handleWalletWatchAPI(w http.ResponseWriter, r *http.Request, token, rel string) {
	ctx := r.Context()
	switch {
	case rel == "watch":
		switch r.Method {
		case http.MethodGet:
			items, err := h.store.ListWatchedWallets(ctx)
			if err != nil {
				writeError(w, 500, "watchlist unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"items": items, "count": len(items)})
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			var req WatchedWalletInput
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
				return
			}
			created, err := h.store.AddWatchedWallet(ctx, req)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 201, map[string]any{"item": created})
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "watch/batch":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var req WatchedWalletBatchRequest
		if !httpapi.DecodeStrictJSON(w, r, 256*1024, &req) {
			return
		}
		res, err := h.store.BatchImportWatchedWallets(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "watch/check":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var req struct {
			IDs []string `json:"ids,omitempty"`
		}
		if r.ContentLength > 0 {
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
				return
			}
		}
		res, err := h.store.CheckWatchedWallets(ctx, req.IDs)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case strings.HasPrefix(rel, "watch/"):
		id := strings.TrimPrefix(rel, "watch/")
		if id == "" || strings.Contains(id, "/") {
			writeError(w, 404, "not found")
			return
		}
		switch r.Method {
		case http.MethodPatch:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			var patch WatchedWalletPatch
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &patch) {
				return
			}
			updated, err := h.store.UpdateWatchedWallet(ctx, id, patch)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"item": updated})
		case http.MethodDelete:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			removed, err := h.store.DeleteWatchedWallet(ctx, id)
			if err != nil {
				writeError(w, 500, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"removed": removed})
		default:
			writeError(w, 405, "method not allowed")
		}

	default:
		writeError(w, 404, "not found")
	}
}
