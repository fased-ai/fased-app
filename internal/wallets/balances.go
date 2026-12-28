package wallets

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

type snapshot struct {
	genesis, host string
	value         custody.BalanceResult
	expires       time.Time
}

type snapshots struct {
	mu    sync.Mutex
	epoch uint64
	data  map[cacheKey]snapshot
}

type cacheKey struct {
	id      string
	summary bool
}

func matches(w custody.WalletPublic, b custody.BalanceResult) bool {
	return w.ID != "" && w.PublicKey != "" && w.RPC.Cluster != "" && b.WalletID == w.ID && b.PublicKey == w.PublicKey && b.Cluster == w.RPC.Cluster
}

func copyPtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneBalance(b custody.BalanceResult) custody.BalanceResult {
	b.SOLChange24hPct = copyPtr(b.SOLChange24hPct)
	b.Tokens = slices.Clone(b.Tokens)
	for i := range b.Tokens {
		t := &b.Tokens[i]
		t.Change24hPct = copyPtr(t.Change24hPct)
		t.OrganicScore = copyPtr(t.OrganicScore)
		t.Verified = copyPtr(t.Verified)
		t.MintAuthorityDisabled = copyPtr(t.MintAuthorityDisabled)
		t.FreezeAuthorityDisabled = copyPtr(t.FreezeAuthorityDisabled)
	}
	return b
}

func (c *snapshots) version() uint64 { c.mu.Lock(); defer c.mu.Unlock(); return c.epoch }
func (c *snapshots) get(w custody.WalletPublic, summary bool) (custody.BalanceResult, bool) {
	c.mu.Lock()
	ent, ok := c.data[cacheKey{w.ID, summary}]
	c.mu.Unlock()
	if !ok || !ent.valid(w) {
		return custody.BalanceResult{}, false
	}
	return cloneBalance(ent.value), true
}

func (ent snapshot) valid(w custody.WalletPublic) bool {
	return ent.genesis == w.RPC.GenesisHash && ent.host == w.RPC.Host && time.Now().Before(ent.expires) && matches(w, ent.value)
}

func (c *snapshots) save(epoch uint64, w custody.WalletPublic, b custody.BalanceResult, summary bool) custody.BalanceResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.epoch != epoch {
		return b
	}
	if c.data == nil {
		c.data = make(map[cacheKey]snapshot)
	}
	expires := time.Now().Add(30 * time.Second)
	if summary {
		expires = time.Now().Add(20 * time.Second)
		// A refreshed summary shadows the older SOL amount only until the
		// original full snapshot expires. It cannot renew token evidence.
		if full, ok := c.data[cacheKey{w.ID, false}]; ok && full.valid(w) {
			expires = full.expires
			b.Tokens = cloneBalance(full.value).Tokens
			for _, tok := range b.Tokens {
				b.TotalUSD += tok.ValueUSD
			}
		}
	} else {
		delete(c.data, cacheKey{w.ID, true})
	}
	c.data[cacheKey{b.WalletID, summary}] = snapshot{w.RPC.GenesisHash, w.RPC.Host, cloneBalance(b), expires}
	return b
}

func (s *Service) Invalidate(id string) { s.balances.invalidate(id) }
func (c *snapshots) invalidate(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.epoch++
	if id == "" {
		clear(c.data)
		return
	}
	delete(c.data, cacheKey{id, true})
	delete(c.data, cacheKey{id, false})
}

type QuotaError string

func (q QuotaError) Error() string { return string(q) }
func (s *Service) SOLPriceUSD(ctx context.Context) float64 {
	if s == nil || s.Tokens == nil {
		return 0
	}
	eng, err := s.Tokens()
	if err != nil || eng == nil {
		return 0
	}
	pCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	prices := eng.FetchPrices(pCtx, []string{onchain.SOL})
	if p, ok := prices[onchain.SOL]; ok && p.USDPrice > 0 {
		return p.USDPrice
	}
	return 0
}

func (s *Service) Balance(ctx context.Context, svc custody.Backend, id string, force bool) (custody.BalanceResult, error) {
	epoch := s.balances.version()
	w, err := Lookup(ctx, svc, id)
	if err != nil {
		return custody.BalanceResult{}, err
	}
	if !force {
		if cached, ok := s.balances.get(w, false); ok {
			return cached, nil
		}
	}
	if strings.Contains(strings.ToLower(w.RPC.Host), "helius") {
		if reason := s.Quota(ctx, "helius", "balance"); reason != "" {
			return custody.BalanceResult{}, QuotaError("Helius RPC quota exceeded: " + reason)
		}
	}
	bal, err := VerifiedBalance(ctx, svc, w)
	if err != nil {
		return custody.BalanceResult{}, err
	}
	if eng, e := s.Tokens(); e == nil && eng != nil {
		bal = eng.EnrichBalance(ctx, bal, s.AccountReader(svc, w.ID))
	}
	s.balances.save(epoch, w, bal, false)
	if epoch != s.balances.version() {
		return custody.BalanceResult{}, custody.ErrPolicyConflict
	}
	return bal, nil
}

func (s *Service) Summary(ctx context.Context, svc custody.Backend, force bool) (map[string]custody.BalanceResult, int, error) {
	// A wallet event can invalidate an in-flight dashboard read. Re-list
	// once, without retrying signer errors or publishing the stale snapshot.
	total := 0
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, total, err
		}
		epoch := s.balances.version()
		out, calls, err := s.readSummary(ctx, svc, force, epoch)
		total += calls
		if err != nil {
			return nil, total, err
		}
		if err := ctx.Err(); err != nil {
			return nil, total, err
		}
		if epoch == s.balances.version() {
			return out, total, nil
		}
	}
	return nil, total, custody.ErrPolicyConflict
}

func (s *Service) readSummary(ctx context.Context, svc custody.Backend, force bool, epoch uint64) (map[string]custody.BalanceResult, int, error) {
	wallets, err := listWallets(ctx, svc)
	if err != nil {
		return nil, 0, err
	}
	out := make(map[string]custody.BalanceResult, len(wallets))
	batchedCalls := 0

	// Resolve SOL USD price & 24h delta from universal token engine cache (0 RPC credits).
	var solPriceUSD float64
	var solChgPct *float64
	if eng, eErr := s.Tokens(); eErr == nil && eng != nil {
		if p, ok := eng.FetchPrices(ctx, []string{onchain.SOL})[onchain.SOL]; ok && p.USDPrice > 0 {
			solPriceUSD = p.USDPrice
			solChgPct = p.Change24hPct
		}
	}

	type network struct{ cluster, genesis, host string }
	groups := map[network][]custody.WalletPublic{}
	var groupOrder []network
	for _, wal := range wallets {
		if !wal.RPC.Configured {
			continue
		}
		if !force {
			if cached, ok := s.balances.get(wal, true); ok {
				out[wal.ID] = cached
				continue
			}
			if cached, ok := s.balances.get(wal, false); ok {
				out[wal.ID] = cached
				continue
			}
		}
		if s.Fixture() {
			if bal, bErr := VerifiedBalance(ctx, svc, wal); bErr == nil {
				if eng, eErr := s.Tokens(); eErr == nil && eng != nil {
					bal = eng.EnrichBalance(ctx, bal, s.AccountReader(svc, wal.ID))
				}
				out[wal.ID] = bal
				continue
			}
		}
		key := network{wal.RPC.Cluster, wal.RPC.GenesisHash, wal.RPC.Host}
		if _, ok := groups[key]; !ok {
			groupOrder = append(groupOrder, key)
		}
		groups[key] = append(groups[key], wal)
	}
	for _, g := range groupOrder {
		for chunk := range slices.Chunk(groups[g], 100) {
			if strings.Contains(strings.ToLower(g.host), "helius") && s.Quota(ctx, "helius", "balance") != "" {
				continue
			}
			addrs := make([]string, len(chunk))
			for idx, wal := range chunk {
				addrs[idx] = wal.PublicKey
			}
			tStart := time.Now()
			res, rErr := svc.ReadWalletAccountsSlicedRPC(ctx, chunk[0].ID, addrs, 0, 1)
			if rErr != nil || len(res.Lamports) != len(chunk) || res.Cluster != g.cluster || (res.GenesisHash != "" && g.genesis != "" && res.GenesisHash != g.genesis) {
				continue
			}
			batchedCalls++
			latMs := time.Since(tStart).Milliseconds()
			for idx, wal := range chunk {
				lamps := res.Lamports[idx]
				solVal := (float64(lamps) / 1e9) * solPriceUSD
				summaryEnt := custody.BalanceResult{
					WalletID:        wal.ID,
					PublicKey:       wal.PublicKey,
					Cluster:         g.cluster,
					RPCHost:         nonEmpty(res.RPCHost, g.host),
					Lamports:        lamps,
					SOL:             custody.FormatLamportsToSOL(lamps),
					SOLPriceUSD:     solPriceUSD,
					SOLValueUSD:     solVal,
					SOLChange24hPct: solChgPct,
					TotalUSD:        solVal,
					LatencyMs:       latMs,
				}
				out[wal.ID] = s.balances.save(epoch, wal, summaryEnt, true)
			}
		}
	}
	return out, batchedCalls, nil
}

func (s *Service) EVMBalance(ctx context.Context, svc custody.Backend, id string, tokens []string) (custody.EVMBalanceResult, error) {
	epoch := s.balances.version()
	if err := s.EVMQuota(); err != nil {
		return custody.EVMBalanceResult{}, QuotaError(err.Error())
	}
	w, err := LookupEVM(ctx, svc, id)
	if err != nil {
		return custody.EVMBalanceResult{}, err
	}
	if w.ID == "" || w.Address == "" || !w.RPC.Configured || w.RPC.ChainID == 0 {
		return custody.EVMBalanceResult{}, networkMismatch
	}
	bal, err := svc.FetchEVMBalance(ctx, w.ID, tokens)
	if err != nil {
		return custody.EVMBalanceResult{}, err
	}
	if bal.WalletID != w.ID || !strings.EqualFold(bal.Address, w.Address) || bal.ChainID != w.RPC.ChainID || !strings.EqualFold(w.RPC.NetworkName, bal.NetworkName) {
		return custody.EVMBalanceResult{}, networkMismatch
	}

	s.EVMUsage(bal.RPCHost, "balance", int64(1+len(tokens)*3))
	if epoch != s.balances.version() {
		return custody.EVMBalanceResult{}, custody.ErrPolicyConflict
	}
	return bal, nil
}

func (s *Service) agentSnapshot(ctx context.Context, cs custody.Backend, chosen custody.WalletPublic, maxTokens int, rpc bool, symbol func(string) string) (map[string]any, error) {
	if !rpc {
		return map[string]any{
			"accountId":           chosen.ID,
			"name":                chosen.Name,
			"network":             chosen.RPC.Cluster,
			"address":             chosen.PublicKey,
			"status":              "fixture_mode",
			"fixtureOnly":         true,
			"sol":                 "0",
			"lamports":            "0",
			"tokens":              []any{},
			"recentActivityCount": 0,
			"signingEnabled":      false,
			"watchOnly":           watchOnly(chosen),
		}, nil
	}
	if chosen.ID == "" || chosen.PublicKey == "" || chosen.RPC.Cluster == "" {
		return nil, networkMismatch
	}
	bal, err := s.Balance(ctx, cs, chosen.ID, false)
	if err == nil && !matches(chosen, bal) {
		return nil, networkMismatch
	}
	if err != nil {
		return nil, err
	}
	knownTokens := make([]map[string]any, 0, len(bal.Tokens))
	unknownTokens := make([]map[string]any, 0, len(bal.Tokens))
	for _, tok := range bal.Tokens {
		if tok.AmountRaw == 0 {
			continue
		}
		sym := tok.Symbol
		known := false
		if canonical := symbol(tok.Mint); canonical != "" {
			sym = canonical
			known = true
		}
		if sym == "" {
			sym = tok.Mint
			if len(sym) > 10 {
				sym = sym[:4] + "..." + sym[len(sym)-4:]
			}
		}
		row := map[string]any{
			"mint":     tok.Mint,
			"symbol":   sym,
			"amount":   strconv.FormatUint(tok.AmountRaw, 10),
			"uiAmount": tok.AmountHuman,
			"decimals": tok.Decimals,
			"program":  tok.TokenProgram,
		}
		if known {
			knownTokens = append(knownTokens, row)
		} else {
			unknownTokens = append(unknownTokens, row)
		}
	}
	tokens := append(knownTokens, unknownTokens...)
	totalNonZero := len(tokens)
	if maxTokens > 0 && len(tokens) > maxTokens {
		tokens = tokens[:maxTokens]
	}
	return map[string]any{
		"accountId":           chosen.ID,
		"name":                chosen.Name,
		"network":             bal.Cluster,
		"address":             bal.PublicKey,
		"endpoint":            bal.RPCHost,
		"lamports":            strconv.FormatUint(bal.Lamports, 10),
		"sol":                 bal.SOL,
		"tokens":              tokens,
		"tokenCount":          totalNonZero,
		"tokensTruncated":     totalNonZero > len(tokens),
		"recentActivityCount": 0,
		"liveRPC":             true,
		"fixtureOnly":         false,
		"signingEnabled":      false,
		"watchOnly":           watchOnly(chosen),
	}, nil
}

func (s *Service) agentWallets(ctx context.Context) (custody.Backend, []custody.WalletPublic, error) {
	cs, err := s.Backend()
	if err != nil {
		return nil, nil, err
	}
	if cs == nil {
		return nil, nil, errors.New("wallet backend unavailable")
	}
	ws, err := listWallets(ctx, cs)
	return cs, ws, err
}

func (s *Service) AgentBalance(ctx context.Context, query string, rpc bool, symbol func(string) string) (map[string]any, error) {
	cs, ws, err := s.agentWallets(ctx)
	if err != nil {
		return nil, err
	}
	if len(ws) == 0 {
		return map[string]any{"accounts": []any{}, "count": 0, "signingEnabled": false, "message": "No wallets configured. Create or watch a wallet in Wallets."}, nil
	}
	w, err := SelectReadOnly(ws, query)
	if err != nil {
		return nil, err
	}
	return s.agentSnapshot(ctx, cs, w, 25, rpc, symbol)
}

func (s *Service) AgentPortfolio(ctx context.Context, netFilter string, rpc bool, symbol func(string) string) ([]map[string]any, int, error) {
	cs, ws, err := s.agentWallets(ctx)
	if err != nil {
		return nil, 0, err
	}
	count := 0
	wallets := make([]map[string]any, 0, len(ws))

	for _, w := range AggregateWallets(ws, observedWallets) {
		if netFilter != "" && strings.ToLower(strings.TrimSpace(w.RPC.Cluster)) != netFilter {
			continue
		}
		count++
		if len(wallets) >= 10 {
			continue
		}
		snap, readErr := s.agentSnapshot(ctx, cs, w, 10, rpc, symbol)
		if readErr != nil {
			wallets = append(wallets, map[string]any{
				"accountId":      w.ID,
				"name":           w.Name,
				"network":        w.RPC.Cluster,
				"status":         "locked_or_unavailable",
				"watchOnly":      watchOnly(w),
				"signingEnabled": false,
				"error":          readErr.Error(),
			})
			continue
		}
		wallets = append(wallets, snap)
	}

	return wallets, count, ctx.Err()
}
