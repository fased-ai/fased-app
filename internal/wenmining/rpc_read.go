package wenmining

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/qa8"
)

type clusterBinding struct {
	Cluster   string
	ProgramID string
	LedgerID  string
	Mint      string
	BTCMint   string
	Enabled   bool
	Manifest  *onchain.WENMiningVerifiedManifest
}

// Negative evidence is useful only for speculative discovery. Never apply it
// to a recorded entry, ledger hit, index hit or an execution-time check.
type recentEmptyRounds struct {
	slots       [4]uint64
	at          int64
	contextSlot uint64
}

func (s rpcSnapshot) skipEmptyProbe(back uint64, now int64, floor uint64) bool {
	r := s.recentEmpty
	return back >= 1 && back <= uint64(len(r.slots)) && s.RoundSlot > back &&
		s.Source == "devnet-rpc" && r.contextSlot > 0 && r.contextSlot >= floor &&
		now >= r.at && now-r.at < roundItemsCacheTTLSec &&
		r.slots[back-1] == s.RoundSlot-back && (back != 1 || s.LiveRaceRound == nil)
}

type rpcSnapshot struct {
	recentEmpty           recentEmptyRounds
	Source                string
	ProgramID             string
	LedgerID              string
	Mint                  string
	BTCMint               string
	MainnetActive         bool
	RoundSlot             uint64
	EndsAt                int64
	Runtime               *onchain.WENMiningRuntimeAccount
	Round                 *onchain.WENMiningRoundAccount
	LiveRaceRound         *onchain.WENMiningRoundAccount
	LivePool              *LiveRoundPool
	Shard                 *onchain.WENMiningRoundShardAccount
	Shards                map[uint8]*onchain.WENMiningRoundShardAccount
	Staking               *onchain.WENMiningStakingStateAccount
	Treasury              *onchain.WENMiningTreasuryStateAccount
	StakePos              *onchain.WENMiningStakePositionAccount
	StakeAbsent           bool
	BalancesReady         bool
	WalletSol             float64
	WalletSat             float64
	WalletBtc             float64
	WalletSolLamports     uint64
	WalletSatAtoms        uint64
	WalletBtcAtoms        uint64
	SupplyAtoms           uint64
	UpgradeAuthority      string
	UpgradeAuthorityKnown bool
	ProgramLive           bool
	qaCheck               qaBinaryCheck
	MinerBTCVaultFrozen   bool
	UsingPublicFallback   bool
	ClaimableItems        []ClaimableRoundItem
}

func sanitizeRPCHost(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "rpc"
	}
	return u.Scheme + "://" + u.Host
}

func (e *Engine) resolveClusterBinding(ctx context.Context, cluster string) clusterBinding {
	c := normalizeCluster(cluster)
	out := clusterBinding{Cluster: c}
	var devProg, devLedger, devMint, devBTCMint string
	var explicitDevOverride bool
	if c == "devnet" {
		devProg = custody.EffectiveDevnetProgramID()
		devLedger = custody.EffectiveDevnetLedgerID()
		devBTCMint = onchain.WENMiningDevnetBTCMint
		explicitDevOverride = strings.TrimSpace(devProg) != onchain.WENMiningDevnetProgramID
		if !explicitDevOverride && e.DevnetProfile() == DevnetProfileQA {
			devProg = onchain.WENMiningDevnetQAProgramID
			devLedger = onchain.WENMiningDevnetQALedgerID
		}
		// Explicit program overrides must select the same BTC mint as custody.
		if qa8.Enabled && devProg == qa8.Program {
			devBTCMint = qa8.BTCMint
		} else if devProg == onchain.WENMiningDevnetQAProgramID {
			devBTCMint = onchain.WENMiningDevnetQABTCMint
		}
		devMint, _ = onchain.WENMiningMintPDA(devProg, devLedger)
		out.ProgramID = devProg
		out.LedgerID = devLedger
		out.Mint = devMint
		out.BTCMint = devBTCMint
		out.Enabled = true
	}
	if e.custody == nil {
		return out
	}
	vm, err := e.custody.GetVerifiedMiningManifest(ctx)
	if err != nil || vm == nil {
		return out
	}
	out.Manifest = vm
	if c == "mainnet-beta" {
		out.Enabled = false
		if vm.Compatible && vm.Payload.ExpiresAt > e.now().Unix() {
			if cl, ok := vm.Payload.Clusters["mainnet-beta"]; ok && cl.Status == "active" && cl.GenesisHash == custody.SolanaMainnetGenesis && strings.TrimSpace(cl.ProgramID) != "" && strings.TrimSpace(cl.LedgerID) != "" && len(cl.OraclePubkeys) == 3 {
				out.ProgramID = strings.TrimSpace(cl.ProgramID)
				out.LedgerID = strings.TrimSpace(cl.LedgerID)
				mint, err := onchain.WENMiningMintPDA(out.ProgramID, out.LedgerID)
				if err != nil || mint != cl.Mint || cl.BTCMint == "" {
					return clusterBinding{Cluster: c}
				}
				out.Mint = mint
				out.BTCMint = cl.BTCMint
				out.Enabled = true
			}
		}
		return out
	}
	if cl, ok := vm.Payload.Clusters["devnet"]; ok && cl.Status == "active" && strings.TrimSpace(cl.ProgramID) != "" && strings.TrimSpace(cl.LedgerID) != "" {
		// Honor explicit env override or Devnet QA profile; otherwise prefer active verified release manifest.
		if !explicitDevOverride && e.DevnetProfile() != DevnetProfileQA {
			out.ProgramID = strings.TrimSpace(cl.ProgramID)
			out.LedgerID = strings.TrimSpace(cl.LedgerID)
			out.Mint = nonEmptyStr(cl.Mint, devMint)
			out.BTCMint = nonEmptyStr(cl.BTCMint, onchain.WENMiningDevnetBTCMint)
		}
	}
	return out
}

func isNonKeyedCustodyRPCHost(host string) bool {
	u, err := url.Parse(strings.TrimSpace(host))
	if err != nil || u.Host == "" {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return h != "" && !strings.Contains(h, "helius-rpc.com") && !strings.Contains(h, "alchemy.com")
}

func (e *Engine) resolveClusterDirectRPC(cluster string) (rawURL string, host string, ok bool) {
	if qa8.Enabled {
		if normalizeCluster(cluster) != "devnet" {
			return "", "", false
		}
		return qa8.RPC, qa8.RPC, true
	}
	c := normalizeCluster(cluster)
	if e.resolveSolanaRPC != nil {
		if raw, h, found := e.resolveSolanaRPC(c); found && strings.TrimSpace(raw) != "" {
			clean := strings.TrimSpace(raw)
			return clean, nonEmptyStr(h, sanitizeRPCHost(clean)), true
		}
	}
	if e.custody != nil {
		if w := e.resolveMiningWallet(context.Background(), c, ""); w != nil && isNonKeyedCustodyRPCHost(w.RPC.Host) {
			return w.RPC.Host, w.RPC.Host, true
		}
		if def, err := e.custody.GetDefaultRPC(context.Background()); err == nil && def.Configured && isNonKeyedCustodyRPCHost(def.Host) {
			dc := strings.ToLower(strings.TrimSpace(def.Cluster))
			if dc == "" || dc == "custom" || normalizeCluster(dc) == c {
				return def.Host, def.Host, true
			}
		}
	}
	if c != "mainnet-beta" && strings.TrimSpace(e.devnetRPC) != "" {
		clean := strings.TrimSpace(e.devnetRPC)
		return clean, sanitizeRPCHost(clean), true
	}
	return "", "", false
}

func (e *Engine) clusterSlotFloorValue(cluster string) uint64 {
	c := normalizeCluster(cluster)
	nowSec := e.now().UTC().Unix()
	e.cacheMu.Lock()
	defer e.cacheMu.Unlock()
	ent, ok := e.writeSlotFloor[c]
	if !ok || ent.slot == 0 {
		return 0
	}
	if nowSec > ent.expiresAt {
		delete(e.writeSlotFloor, c)
		return 0
	}
	return ent.slot
}

// advanceClusterSlotFloor sets a short post-write minimum contextSlot floor for cluster
// so read-after-write verification awaits propagation without failing ordinary reads on lag.
func (e *Engine) advanceClusterSlotFloor(cluster string, slot uint64) uint64 {
	if slot == 0 {
		return e.clusterSlotFloorValue(cluster)
	}
	c := normalizeCluster(cluster)
	nowSec := e.now().UTC().Unix()
	e.cacheMu.Lock()
	ent := e.writeSlotFloor[c]
	if slot > ent.slot {
		ent.slot = slot
	}
	ent.expiresAt = nowSec + postWriteFloorTTLSec
	e.writeSlotFloor[c] = ent
	cur := ent.slot
	e.cacheMu.Unlock()
	return cur
}

func (e *Engine) clearClusterSlotFloor(cluster string, observedSlot uint64) {
	if observedSlot == 0 {
		return
	}
	c := normalizeCluster(cluster)
	e.cacheMu.Lock()
	if ent, ok := e.writeSlotFloor[c]; ok && observedSlot >= ent.slot {
		delete(e.writeSlotFloor, c)
	}
	e.cacheMu.Unlock()
}

func (e *Engine) recordObservedSlot(cluster string, slot uint64) {
	if slot == 0 {
		return
	}
	c := normalizeCluster(cluster)
	e.cacheMu.Lock()
	if e.lastObservedSlot == nil {
		e.lastObservedSlot = make(map[string]uint64)
	}
	if slot > e.lastObservedSlot[c] {
		e.lastObservedSlot[c] = slot
	}
	e.cacheMu.Unlock()
}

// advanceClusterSlotFloorFromObserved sets a short read-after-write slot floor from the
// latest already-observed RPC ContextSlot so no extra getTransaction/getSlot RPC call is needed.
func (e *Engine) advanceClusterSlotFloorFromObserved(cluster string) {
	c := normalizeCluster(cluster)
	e.cacheMu.RLock()
	slot := e.lastObservedSlot[c]
	e.cacheMu.RUnlock()
	if slot > 0 {
		e.advanceClusterSlotFloor(c, slot+1)
	}
}

var slotFloorRetryDelays = []time.Duration{150 * time.Millisecond, 350 * time.Millisecond, 700 * time.Millisecond}

func (e *Engine) callSolanaRPC(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return e.callSolanaRPCForCluster(ctx, "devnet", method, params)
}

// Private receipt history uses the same fixed endpoint as the QA8 signer.
// Keep redirect refusal and do not grant the general HTTP client local access.
var privateHistoryClient = sync.OnceValue(func() *http.Client {
	return netguard.NewSafeClient(8*time.Second, netguard.Options{LoopbackOnly: true})
})

func (e *Engine) callSolanaRPCForCluster(ctx context.Context, cluster, method string, params any) (json.RawMessage, error) {
	if e.fixture {
		return nil, errors.New("fixture mode active")
	}
	c := normalizeCluster(cluster)
	rawRPC, rpcHost, ok := e.resolveClusterDirectRPC(c)
	if !ok {
		return nil, fmt.Errorf("%s RPC not configured", c)
	}
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		return nil, err
	}
	retryRead := false
	switch method {
	case "getMultipleAccounts", "getBalance", "getTokenAccountBalance", "getSignaturesForAddress", "getTransaction", "getSlot":
		retryRead = true
	}
	backoffDelays := []time.Duration{250 * time.Millisecond, 600 * time.Millisecond}
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			wait := backoffDelays[min(attempt-1, len(backoffDelays)-1)]
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawRPC, bytes.NewReader(payload))
		if err != nil {
			return nil, fmt.Errorf("rpc request init failed (%s)", rpcHost)
		}
		req.Header.Set("Content-Type", "application/json")
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cost := custody.ClassifyHeliusCredits(method, params)
		if e.miningRPCGate != nil {
			if _, _, err := e.miningRPCGate(rpcHost, cost); err != nil {
				return nil, err
			}
		} else {
			if e.checkRPCQuota != nil {
				if err := e.checkRPCQuota(rpcHost, method); err != nil {
					return nil, err
				}
			}
			if e.onRPCUsage != nil {
				e.onRPCUsage(rpcHost, method, cost)
			}
		}
		e.traffic.record(custody.DirectMiningUsage(rawRPC, cost, attempt > 0))
		client := e.httpClient
		if qa8.Enabled && (method == "getTransaction" || method == "getBlock" || method == "getSignaturesForAddress") && c == "devnet" && rawRPC == qa8.RPC {
			client = privateHistoryClient()
		}
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// A pooled connection can be gone after sleep. Retry one known read
			// through the same quota gate. Never replay a write on a lost response.
			var netErr net.Error
			disconnected := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
				errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
			if retryRead && attempt == 0 && (disconnected || (errors.As(err, &netErr) && netErr.Timeout())) {
				continue
			}
			return nil, fmt.Errorf("rpc unreachable (%s)", rpcHost)
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout {
			ra := strings.TrimSpace(resp.Header.Get("Retry-After"))
			_ = resp.Body.Close()
			if retryRead && attempt < 2 {
				if secs, pErr := strconv.Atoi(ra); pErr == nil && secs > 0 {
					capWait := min(time.Duration(secs)*time.Second, 2*time.Second)
					timer := time.NewTimer(capWait)
					select {
					case <-ctx.Done():
						timer.Stop()
						return nil, ctx.Err()
					case <-timer.C:
					}
					backoffDelays[min(attempt, len(backoffDelays)-1)] = 0
				}
				continue
			}
			return nil, fmt.Errorf("rpc status %d (%s)", resp.StatusCode, rpcHost)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("rpc status %d (%s)", resp.StatusCode, rpcHost)
		}
		var out struct {
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4*1024*1024)).Decode(&out); err != nil {
			return nil, fmt.Errorf("rpc decode failed (%s)", rpcHost)
		}
		if out.Error != nil {
			lowerMsg := strings.ToLower(out.Error.Message)
			if out.Error.Code == -32016 || strings.Contains(lowerMsg, "min context slot") {
				return nil, fmt.Errorf("RECOVERY_WINDOW_EXCEEDED: minContextSlot not reached (%s)", rpcHost)
			}
			if retryRead && out.Error.Code == -32005 && attempt < 2 {
				_ = resp.Body.Close()
				continue
			}
			return nil, fmt.Errorf("rpc error %d (%s)", out.Error.Code, rpcHost)
		}
		return out.Result, nil
	}
	return nil, fmt.Errorf("rpc unreachable (%s)", rpcHost)
}

func (e *Engine) getMultipleAccountsRaw(ctx context.Context, addrs []string) ([][]byte, []string, []uint64, error) {
	accts, owners, lamps, _, err := e.getMultipleAccountsSlicedRawWithSlot(ctx, "devnet", addrs, -1, 0, 0)
	return accts, owners, lamps, err
}

func (e *Engine) getMultipleAccountsSlicedRawWithSlot(ctx context.Context, cluster string, addrs []string, offset, length int, minSlot uint64) ([][]byte, []string, []uint64, uint64, error) {
	opts := map[string]any{"encoding": "base64", "commitment": "confirmed"}
	if offset >= 0 && length > 0 {
		opts["dataSlice"] = map[string]int{"offset": offset, "length": length}
	}
	if minSlot > 0 {
		opts["minContextSlot"] = minSlot
	}
	raw, err := e.callSolanaRPCForCluster(ctx, cluster, "getMultipleAccounts", []any{addrs, opts})
	if err != nil {
		return nil, nil, nil, 0, err
	}
	var res struct {
		Context struct {
			Slot uint64 `json:"slot"`
		} `json:"context"`
		Value []*struct {
			Owner    string    `json:"owner"`
			Lamports uint64    `json:"lamports"`
			Data     [2]string `json:"data"`
		} `json:"value"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, nil, nil, 0, err
	}
	out := make([][]byte, len(addrs))
	owners := make([]string, len(addrs))
	lamps := make([]uint64, len(addrs))
	if len(res.Value) != len(addrs) {
		return nil, nil, nil, 0, errors.New("incomplete Solana account batch")
	}
	for i := range addrs {
		if res.Value[i] == nil {
			continue
		}
		owners[i] = strings.TrimSpace(res.Value[i].Owner)
		if owners[i] == "" {
			return nil, nil, nil, 0, errors.New("missing Solana account owner")
		}
		lamps[i] = res.Value[i].Lamports
		if res.Value[i].Data[0] != "" {
			if b, dErr := base64.StdEncoding.DecodeString(res.Value[i].Data[0]); dErr == nil {
				out[i] = b
			}
		}
	}
	return out, owners, lamps, res.Context.Slot, nil
}

func walletMatchesCluster(w custody.WalletPublic, targetCluster string) bool {
	want := normalizeCluster(targetCluster)
	rawRPC := strings.ToLower(strings.TrimSpace(w.RPC.Cluster))
	policyCluster := ""
	if w.Policy.Mining != nil {
		policyCluster = strings.TrimSpace(w.Policy.Mining.Cluster)
	}
	if policyCluster != "" {
		if normalizeCluster(policyCluster) != want {
			return false
		}
		// Reject misconfigured wallets whose RPC cluster contradicts their mining policy cluster.
		if rawRPC != "" && rawRPC != "custom" && normalizeCluster(rawRPC) != want {
			return false
		}
		return true
	}
	if rawRPC == "custom" || rawRPC == "" {
		return true
	}
	return normalizeCluster(rawRPC) == want
}

func (e *Engine) resolveMiningWallet(ctx context.Context, cluster, preferredID string) *custody.WalletPublic {
	if e.custody == nil {
		return nil
	}
	c := normalizeCluster(cluster)
	if clean := strings.TrimSpace(preferredID); clean != "" {
		if w, err := e.custody.GetWallet(ctx, clean); err == nil && w.Role == custody.RoleMining && w.Custody == custody.CustodyNativeSigner && !w.Policy.Archived && walletMatchesCluster(w, c) {
			return &w
		}
		return nil
	}
	wallets, err := e.custody.ListWallets(ctx)
	if err != nil {
		return nil
	}
	for i := range wallets {
		w := wallets[i]
		if w.Role != custody.RoleMining || w.Custody != custody.CustodyNativeSigner || w.Policy.Archived || w.Policy.Frozen || w.Policy.Draining {
			continue
		}
		if walletMatchesCluster(w, c) {
			cp := w
			return &cp
		}
	}
	return nil
}

// listMiningWallets returns ALL non-archived native RoleMining wallets on the requested cluster.
// Frozen and Draining wallets remain included so Self-Keeper continues auto-reveal and drain cleanup.
func (e *Engine) listMiningWallets(ctx context.Context, cluster string) []custody.WalletPublic {
	if e.custody == nil {
		return nil
	}
	c := normalizeCluster(cluster)
	wallets, err := e.custody.ListWallets(ctx)
	if err != nil {
		return nil
	}
	out := make([]custody.WalletPublic, 0, len(wallets))
	for _, w := range wallets {
		if w.Role != custody.RoleMining || w.Custody != custody.CustodyNativeSigner || w.Policy.Archived {
			continue
		}
		if walletMatchesCluster(w, c) {
			out = append(out, w)
		}
	}
	return out
}

// ResolveDefaultMiningWalletID returns the first active native RoleMining wallet ID on cluster.
func (e *Engine) ResolveDefaultMiningWalletID(ctx context.Context, cluster string) string {
	if w := e.resolveMiningWallet(ctx, cluster, ""); w != nil {
		return w.ID
	}
	return ""
}

// fetchAccounts routes on-chain RPC reads through the custody daemon's encrypted wallet RPC
// whenever a mining wallet is bound, ensuring Mainnet/Devnet API keys never leave fased-signer.
func (e *Engine) fetchAccounts(ctx context.Context, cluster, walletID string, addrs []string) ([][]byte, []uint64, string, error) {
	accts, _, lamps, _, src, err := e.fetchAccountsSlicedWithOwnersAndSlot(ctx, cluster, walletID, addrs, -1, 0)
	return accts, lamps, src, err
}

// fetchAccountsChunked fetches arbitrary-length address lists in <=100-address batches
// to satisfy custody's Solana getMultipleAccounts 1..100 limit.
func (e *Engine) fetchAccountsChunked(ctx context.Context, cluster, walletID string, addrs []string) ([][]byte, []uint64, string, error) {
	if len(addrs) <= 100 {
		return e.fetchAccounts(ctx, cluster, walletID, addrs)
	}
	outAccts := make([][]byte, len(addrs))
	outLamps := make([]uint64, len(addrs))
	var lastSrc string
	for start := 0; start < len(addrs); start += 100 {
		end := min(len(addrs), start+100)
		accts, lamps, src, err := e.fetchAccounts(ctx, cluster, walletID, addrs[start:end])
		if err != nil {
			return nil, nil, src, err
		}
		lastSrc = src
		copy(outAccts[start:end], accts)
		copy(outLamps[start:end], lamps)
	}
	return outAccts, outLamps, lastSrc, nil
}

func (e *Engine) fetchAccountsWithOwners(ctx context.Context, cluster, walletID string, addrs []string) ([][]byte, []string, []uint64, string, error) {
	accts, owners, lamps, _, src, err := e.fetchAccountsSlicedWithOwnersAndSlot(ctx, cluster, walletID, addrs, -1, 0)
	return accts, owners, lamps, src, err
}

func (e *Engine) fetchAccountsSlicedWithOwners(ctx context.Context, cluster, walletID string, addrs []string, offset, length int) ([][]byte, []string, []uint64, string, error) {
	accts, owners, lamps, _, src, err := e.fetchAccountsSlicedWithOwnersAndSlot(ctx, cluster, walletID, addrs, offset, length)
	return accts, owners, lamps, src, err
}

func (e *Engine) fetchAccountsSlicedWithOwnersAndSlot(ctx context.Context, cluster, walletID string, addrs []string, offset, length int) ([][]byte, []string, []uint64, uint64, string, error) {
	if len(addrs) == 0 {
		return nil, nil, nil, 0, normalizeCluster(cluster), nil
	}
	c := normalizeCluster(cluster)
	if !e.fixture && e.custody != nil {
		wid := strings.TrimSpace(walletID)
		if wid == "" {
			if w := e.resolveMiningWallet(ctx, c, ""); w != nil {
				wid = w.ID
			}
		}
		if wid != "" {
			var (
				res custody.WalletAccountsRPCResult
				err error
			)
			if offset >= 0 && length > 0 {
				res, err = e.custody.ReadWalletAccountsSlicedRPC(custody.WithMiningRPC(ctx, e.miningRPCGate), wid, addrs, offset, length)
			} else {
				res, err = e.custody.ReadWalletAccountsRPC(custody.WithMiningRPC(ctx, e.miningRPCGate), wid, addrs)
			}
			if err == nil {
				rawResCluster := strings.ToLower(strings.TrimSpace(res.Cluster))
				if rawResCluster != "" && rawResCluster != "custom" && normalizeCluster(rawResCluster) != c {
					return nil, nil, nil, 0, c + "-rpc", fmt.Errorf("wallet RPC cluster %q does not match requested cluster %q", res.Cluster, c)
				}
				if floor := e.clusterSlotFloorValue(c); floor > 0 && res.ContextSlot < floor {
					for retryIdx, delay := range []time.Duration{150 * time.Millisecond, 300 * time.Millisecond} {
						_ = retryIdx
						t := time.NewTimer(delay)
						select {
						case <-ctx.Done():
							t.Stop()
							return nil, nil, nil, 0, c + "-rpc", ctx.Err()
						case <-t.C:
						}
						var retry custody.WalletAccountsRPCResult
						var rErr error
						if offset >= 0 && length > 0 {
							retry, rErr = e.custody.ReadWalletAccountsSlicedRPC(custody.WithMiningRPC(ctx, e.miningRPCGate), wid, addrs, offset, length)
						} else {
							retry, rErr = e.custody.ReadWalletAccountsRPC(custody.WithMiningRPC(ctx, e.miningRPCGate), wid, addrs)
						}
						if rErr == nil {
							if !strings.EqualFold(strings.TrimSpace(retry.Cluster), rawResCluster) {
								return nil, nil, nil, 0, c + "-rpc", errors.New("RPC cluster changed during recovery")
							}
							res = retry
							if res.ContextSlot >= floor {
								break
							}
						}
					}
					if res.ContextSlot < floor {
						return nil, nil, nil, 0, c + "-rpc", fmt.Errorf("RECOVERY_WINDOW_EXCEEDED: wallet RPC slot %d behind floor %d", res.ContextSlot, floor)
					}
				}
				if res.ContextSlot > 0 {
					e.recordObservedSlot(c, res.ContextSlot)
					e.clearClusterSlotFloor(c, res.ContextSlot)
				}
				src := "devnet-rpc"
				if rawResCluster == "mainnet-beta" || (rawResCluster == "custom" && c == "mainnet-beta") {
					src = "mainnet-rpc"
				}
				pubFB := strings.EqualFold(res.RPCHost, custody.OfficialDevnetRPC) || strings.EqualFold(res.RPCHost, custody.OfficialMainnetRPC)
				e.recordRPCSource(res.RPCHost, pubFB)
				return res.Accounts, res.Owners, res.Lamports, res.ContextSlot, src, nil
			}
			// Do not fall back from mainnet to public devnet RPC on mainnet cluster.
			if c == "mainnet-beta" {
				return nil, nil, nil, 0, "mainnet-rpc", err
			}
		} else if res, err := e.custody.ReadDefaultSolanaAccountsSlicedRPC(custody.WithMiningRPC(ctx, e.miningRPCGate), addrs, offset, length); err == nil {
			rawResCluster := strings.ToLower(strings.TrimSpace(res.Cluster))
			if rawResCluster == "" || rawResCluster == "custom" || normalizeCluster(rawResCluster) == c {
				if floor := e.clusterSlotFloorValue(c); floor > 0 && res.ContextSlot < floor {
					for _, delay := range []time.Duration{150 * time.Millisecond, 300 * time.Millisecond} {
						t := time.NewTimer(delay)
						select {
						case <-ctx.Done():
							t.Stop()
							return nil, nil, nil, 0, c + "-rpc", ctx.Err()
						case <-t.C:
						}
						if retry, rErr := e.custody.ReadDefaultSolanaAccountsSlicedRPC(custody.WithMiningRPC(ctx, e.miningRPCGate), addrs, offset, length); rErr == nil {
							if !strings.EqualFold(strings.TrimSpace(retry.Cluster), rawResCluster) {
								return nil, nil, nil, 0, c + "-rpc", errors.New("RPC cluster changed during recovery")
							}
							res = retry
							if res.ContextSlot >= floor {
								break
							}
						}
					}
					if res.ContextSlot < floor {
						return nil, nil, nil, 0, c + "-rpc", fmt.Errorf("RECOVERY_WINDOW_EXCEEDED: default RPC slot %d behind floor %d", res.ContextSlot, floor)
					}
				}
				if res.ContextSlot > 0 {
					e.recordObservedSlot(c, res.ContextSlot)
					e.clearClusterSlotFloor(c, res.ContextSlot)
				}
				src := "devnet-rpc"
				if rawResCluster == "mainnet-beta" || (rawResCluster == "custom" && c == "mainnet-beta") {
					src = "mainnet-rpc"
				}
				pubFB := strings.EqualFold(res.RPCHost, custody.OfficialDevnetRPC) || strings.EqualFold(res.RPCHost, custody.OfficialMainnetRPC)
				e.recordRPCSource(res.RPCHost, pubFB)
				return res.Accounts, res.Owners, res.Lamports, res.ContextSlot, src, nil
			}
		}
	}
	if e.fixture {
		return nil, nil, nil, 0, "simulation", errors.New("fixture mode")
	}
	if c == "mainnet-beta" {
		if _, _, ok := e.resolveClusterDirectRPC(c); !ok {
			return nil, nil, nil, 0, "mainnet-rpc", errors.New("mainnet RPC requires bound mining wallet or workspace default RPC")
		}
	}
	floor := e.clusterSlotFloorValue(c)
	accts, owners, lamps, ctxSlot, err := e.getMultipleAccountsSlicedRawWithSlot(ctx, c, addrs, offset, length, floor)
	if floor > 0 && ((err != nil && strings.Contains(err.Error(), "RECOVERY_WINDOW_EXCEEDED")) || (err == nil && ctxSlot < floor)) {
		for _, delay := range slotFloorRetryDelays {
			t := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				t.Stop()
				return nil, nil, nil, 0, c + "-rpc", ctx.Err()
			case <-t.C:
			}
			accts, owners, lamps, ctxSlot, err = e.getMultipleAccountsSlicedRawWithSlot(ctx, c, addrs, offset, length, floor)
			if err == nil && ctxSlot >= floor {
				break
			}
			if err != nil && !strings.Contains(err.Error(), "RECOVERY_WINDOW_EXCEEDED") {
				break
			}
		}
		if err == nil && ctxSlot < floor {
			return nil, nil, nil, 0, c + "-rpc", fmt.Errorf("RECOVERY_WINDOW_EXCEEDED: rpc context slot %d behind floor %d", ctxSlot, floor)
		}
	}
	if err == nil {
		if ctxSlot > 0 {
			e.recordObservedSlot(c, ctxSlot)
			if floor > 0 {
				e.clearClusterSlotFloor(c, ctxSlot)
			}
		}
		_, rpcHost, _ := e.resolveClusterDirectRPC(c)
		pubFB := strings.EqualFold(rpcHost, custody.OfficialDevnetRPC) || strings.EqualFold(rpcHost, custody.OfficialMainnetRPC)
		e.recordRPCSource(rpcHost, pubFB)
	}
	if c == "mainnet-beta" {
		return accts, owners, lamps, ctxSlot, "mainnet-rpc", err
	}
	return accts, owners, lamps, ctxSlot, "devnet-rpc", err
}

func (e *Engine) readTxBalanceDeltas(ctx context.Context, cluster, walletID, txSig, ownerPubkey string) (custody.TxBalanceDeltas, error) {
	c := normalizeCluster(cluster)
	if e.custody != nil && !e.fixture {
		if deltas, err := e.custody.ReadWalletTxBalanceDeltasRPC(custody.WithMiningRPC(ctx, e.miningRPCGate), walletID, c, txSig, ownerPubkey); err == nil {
			return deltas, nil
		}
	}
	if e.fixture {
		return custody.TxBalanceDeltas{}, nil
	}
	raw, err := e.callSolanaRPCForCluster(ctx, c, "getTransaction", []any{
		txSig,
		map[string]any{"encoding": "jsonParsed", "maxSupportedTransactionVersion": 0, "commitment": "confirmed"},
	})
	if err != nil {
		return custody.TxBalanceDeltas{}, err
	}
	return custody.ParseSolanaTxBalanceDeltas(raw, ownerPubkey)
}

// parseVerifiedSPLTokenAmount validates a 165-byte SPL Token Account owned by the SPL Token
// program and confirms mint, owner, and initialized/frozen account state before reading amount.
func parseVerifiedSPLTokenAmount(data []byte, accountOwner, expectedMint, expectedOwner string) uint64 {
	amount, _ := verifiedTokenBalance(data, accountOwner, expectedMint, expectedOwner)
	return amount
}

func verifiedTokenBalance(data []byte, accountOwner, expectedMint, expectedOwner string) (uint64, bool) {
	if accountOwner == "" && data == nil {
		return 0, true
	}
	if len(data) != 165 {
		return 0, false
	}
	if strings.TrimSpace(accountOwner) != custody.SolanaTokenProgram {
		return 0, false
	}
	_, mintBytes, mErr := custody.ValidateSolanaPublicAddress(expectedMint)
	if mErr != nil || !bytes.Equal(data[0:32], mintBytes[:]) {
		return 0, false
	}
	_, ownerBytes, oErr := custody.ValidateSolanaPublicAddress(expectedOwner)
	if oErr != nil || !bytes.Equal(data[32:64], ownerBytes[:]) {
		return 0, false
	}
	// SPL Token AccountState at offset 108: 0=Uninitialized, 1=Initialized, 2=Frozen.
	if data[108] != 1 && data[108] != 2 {
		return 0, false
	}
	return binary.LittleEndian.Uint64(data[64:72]), true
}

func (e *Engine) fetchWalletBalances(ctx context.Context, cluster, walletID, owner, satMint, btcMint string) (sol float64, sat float64, btc float64, solLamps uint64, satAtoms uint64, btcAtoms uint64) {
	if owner == "" {
		return 0, 0, 0, 0, 0, 0
	}
	addrs := []string{owner}
	satIdx, btcIdx := -1, -1
	if satMint != "" {
		if ata, err := onchain.WENMiningAssociatedTokenAddress(owner, satMint); err == nil {
			satIdx = len(addrs)
			addrs = append(addrs, ata)
		}
	}
	if btcMint != "" {
		if ata, err := onchain.WENMiningAssociatedTokenAddress(owner, btcMint); err == nil {
			btcIdx = len(addrs)
			addrs = append(addrs, ata)
		}
	}
	accts, owners, lamps, _, err := e.fetchAccountsWithOwners(ctx, cluster, walletID, addrs)
	if err == nil && len(lamps) > 0 {
		solLamps = lamps[0]
		sol = float64(solLamps) / 1e9
		if satIdx > 0 && satIdx < len(accts) && satIdx < len(owners) {
			satAtoms = parseVerifiedSPLTokenAmount(accts[satIdx], owners[satIdx], satMint, owner)
			sat = float64(satAtoms) / 1e9
		}
		if btcIdx > 0 && btcIdx < len(accts) && btcIdx < len(owners) {
			btcAtoms = parseVerifiedSPLTokenAmount(accts[btcIdx], owners[btcIdx], btcMint, owner)
			btc = float64(btcAtoms) / 1e8
		}
		return sol, sat, btc, solLamps, satAtoms, btcAtoms
	}
	if normalizeCluster(cluster) == "mainnet-beta" {
		return 0, 0, 0, 0, 0, 0
	}
	// Legacy direct fallback when ReadWalletAccountsRPC is not configured cleanly on devnet.
	if rawBal, rErr := e.callSolanaRPC(ctx, "getBalance", []any{owner, map[string]any{"commitment": "confirmed"}}); rErr == nil {
		var bRes struct {
			Value uint64 `json:"value"`
		}
		if json.Unmarshal(rawBal, &bRes) == nil {
			solLamps = bRes.Value
			sol = float64(solLamps) / 1e9
		}
	}
	readToken := func(mint string, decimals float64) (uint64, float64) {
		if mint == "" {
			return 0, 0
		}
		ata, aErr := onchain.WENMiningAssociatedTokenAddress(owner, mint)
		if aErr != nil {
			return 0, 0
		}
		rawTok, tErr := e.callSolanaRPC(ctx, "getTokenAccountBalance", []any{ata, map[string]any{"commitment": "confirmed"}})
		if tErr != nil {
			return 0, 0
		}
		var tRes struct {
			Value *struct {
				Amount string `json:"amount"`
			} `json:"value"`
		}
		if json.Unmarshal(rawTok, &tRes) == nil && tRes.Value != nil {
			if atoms, pErr := strconv.ParseUint(tRes.Value.Amount, 10, 64); pErr == nil {
				return atoms, float64(atoms) / decimals
			}
		}
		return 0, 0
	}
	satAtoms, sat = readToken(satMint, 1e9)
	btcAtoms, btc = readToken(btcMint, 1e8)
	return sol, sat, btc, solLamps, satAtoms, btcAtoms
}

func deriveWENMiningSlot(nowSec int64, rt *onchain.WENMiningRuntimeAccount) (uint64, int64) {
	if rt != nil && rt.Epoch > 0 && nowSec+onchain.WENMiningRoundIntervalSec >= rt.Epoch {
		slot := uint64((nowSec - rt.Epoch + onchain.WENMiningRoundIntervalSec) / onchain.WENMiningRoundIntervalSec)
		endsAt := rt.Epoch + int64(slot)*onchain.WENMiningRoundIntervalSec
		return slot, endsAt
	}
	slot := uint64((nowSec + onchain.WENMiningRoundIntervalSec) / onchain.WENMiningRoundIntervalSec)
	endsAt := int64(slot) * onchain.WENMiningRoundIntervalSec
	return slot, endsAt
}

func winningBucketFromMoveBps(moveBps, innerBps, outerBps int) uint8 {
	if innerBps < 1 {
		innerBps = 5
	}
	if outerBps <= innerBps {
		outerBps = 20
	}
	switch {
	case moveBps < -outerBps:
		return 0
	case moveBps < -innerBps:
		return 1
	case moveBps < innerBps:
		return 2
	case moveBps < outerBps:
		return 3
	default:
		return 4
	}
}

func (e *Engine) loadSettledRoundPages(ctx context.Context, cluster, walletID, prog, rkAddr string, rk onchain.WENMiningRoundAccount) ([5]float64, [5]float64, []RoundMinerEntry, uint32) {
	var rangeStake [5]float64
	var shares [5]float64
	if rk.Count == 0 && rk.TotalStake == 0 {
		return rangeStake, shares, nil, 0
	}
	pageAddrs := make([]string, 0, 16)
	if rk.ShardCount > 0 {
		activeShards := make([]uint8, 0, int(rk.ShardCount))
		shardAddrs := make([]string, 0, int(rk.ShardCount))
		for sh := uint8(0); sh < rk.ShardCount; sh++ {
			if rk.ActiveShardsMask != 0 && (rk.ActiveShardsMask&(1<<sh)) == 0 {
				continue
			}
			if shAddr, sErr := onchain.WENMiningShardPDA(prog, rkAddr, sh); sErr == nil {
				activeShards = append(activeShards, sh)
				shardAddrs = append(shardAddrs, shAddr)
			}
		}
		shardCounts := make(map[uint8]uint32, len(activeShards))
		if len(shardAddrs) > 0 {
			if shRaws, _, _, shErr := e.fetchAccounts(ctx, cluster, walletID, shardAddrs); shErr == nil {
				for idx, raw := range shRaws {
					if idx < len(activeShards) && len(raw) == onchain.WENMiningSpaceRoundShard {
						if sh, dErr := onchain.DecodeWENMiningRoundShard(raw); dErr == nil {
							shardCounts[sh.ShardID] = sh.Count
						}
					}
				}
			}
		}
		const maxSettledPages = 100
		for _, sh := range activeShards {
			if len(pageAddrs) >= maxSettledPages {
				break
			}
			pages := uint32(1)
			if cnt, ok := shardCounts[sh]; ok {
				if cnt == 0 {
					continue
				}
				pages = (cnt + uint32(onchain.WENMiningPageEntries) - 1) / uint32(onchain.WENMiningPageEntries)
			}
			for pg := uint32(0); pg < pages && len(pageAddrs) < maxSettledPages; pg++ {
				if pAddr, pErr := onchain.WENMiningShardPagePDA(prog, rkAddr, sh, pg); pErr == nil {
					pageAddrs = append(pageAddrs, pAddr)
				}
			}
		}
	} else {
		estPages := rk.TotalPages
		if estPages == 0 && rk.Count > 0 {
			estPages = (rk.Count + uint32(onchain.WENMiningPageEntries) - 1) / uint32(onchain.WENMiningPageEntries)
		}
		if estPages == 0 {
			estPages = 1
		}
		if estPages > 100 {
			estPages = 100
		}
		for pg := uint32(0); pg < estPages; pg++ {
			if pAddr, err := onchain.WENMiningPagePDA(prog, rkAddr, pg); err == nil {
				pageAddrs = append(pageAddrs, pAddr)
			}
		}
	}
	if len(pageAddrs) == 0 {
		return rangeStake, shares, nil, 0
	}
	raws, _, _, err := e.fetchAccounts(ctx, cluster, walletID, pageAddrs)
	if err != nil {
		return rangeStake, shares, nil, 0
	}

	type perMiner struct {
		address     string
		entries     int
		exactHits   int
		stake       uint64
		exactStake  uint64
		returned    uint64
		forfeited   uint64
		sat         uint64
		creditWt    *big.Int
		rangeStake  [5]uint64
		rangeCounts [5]int
	}
	byOwner := make(map[string]*perMiner)
	var rangeStakeLamports [5]uint64
	totalCredit := new(big.Int)

	for _, raw := range raws {
		if len(raw) != onchain.WENMiningSpacePage {
			continue
		}
		page, dErr := onchain.DecodeWENMiningPage(raw)
		if dErr != nil {
			continue
		}
		for _, row := range page.Rows {
			if row.Owner == "" || row.Amount == 0 {
				continue
			}
			pm, ok := byOwner[row.Owner]
			if !ok {
				pm = &perMiner{address: row.Owner, creditWt: new(big.Int)}
				byOwner[row.Owner] = pm
			}
			pm.entries++
			pm.stake += row.Amount
			pm.returned += row.Principal + row.StakingRefund
			pm.forfeited += row.Forfeiture
			pm.sat += row.Sat
			if row.Exact {
				pm.exactHits++
				pm.exactStake += row.Amount
			}
			if row.Selection != nil && int(*row.Selection) < 5 {
				b := int(*row.Selection)
				pm.rangeStake[b] += row.Amount
				pm.rangeCounts[b]++
				rangeStakeLamports[b] += row.Amount
			}
			if row.CreditPpm > 0 {
				cw := new(big.Int).Mul(new(big.Int).SetUint64(row.Amount), new(big.Int).SetUint64(row.CreditPpm))
				pm.creditWt.Add(pm.creditWt, cw)
				totalCredit.Add(totalCredit, cw)
			}
		}
	}

	var sumStake uint64
	for b := 0; b < 5; b++ {
		rangeStake[b] = float64(rangeStakeLamports[b]) / 1e9
		sumStake += rangeStakeLamports[b]
	}
	if sumStake > 0 {
		for b := 0; b < 5; b++ {
			shares[b] = float64(rangeStakeLamports[b]) / float64(sumStake)
		}
	}
	btcWeightDenom := rk.CreditWeight
	if btcWeightDenom == nil || btcWeightDenom.Sign() <= 0 {
		btcWeightDenom = totalCredit
	}

	miners := make([]RoundMinerEntry, 0, len(byOwner))
	for _, pm := range byOwner {
		var fav *uint8
		var favMax uint64
		for b := 0; b < 5; b++ {
			if pm.rangeStake[b] > favMax {
				favMax = pm.rangeStake[b]
				idx := uint8(b)
				fav = &idx
			}
		}
		netLamports := int64(pm.returned) - int64(pm.stake)
		roiBps := 0
		if pm.stake > 0 {
			roiBps = int(math.Round((float64(netLamports) / float64(pm.stake)) * 10000.0))
		}
		var btcAtoms uint64
		if rk.MinerBtcTotal > 0 && pm.creditWt.Sign() > 0 && btcWeightDenom.Sign() > 0 {
			num := new(big.Int).Mul(new(big.Int).SetUint64(rk.MinerBtcTotal), pm.creditWt)
			num.Div(num, btcWeightDenom)
			if num.IsUint64() {
				btcAtoms = num.Uint64()
			}
		}
		var minerRangeSOL [5]float64
		for b := 0; b < 5; b++ {
			minerRangeSOL[b] = float64(pm.rangeStake[b]) / 1e9
		}
		miners = append(miners, RoundMinerEntry{
			Address:       pm.address,
			ShortAddress:  shortB58(pm.address),
			Entries:       pm.entries,
			ExactHits:     pm.exactHits,
			CommittedSOL:  float64(pm.stake) / 1e9,
			ReturnedSOL:   float64(pm.returned) / 1e9,
			ExactStakeSOL: float64(pm.exactStake) / 1e9,
			NetSOL:        float64(netLamports) / 1e9,
			ForfeitedSOL:  float64(pm.forfeited) / 1e9,
			ROIBps:        roiBps,
			EarnedSAT:     float64(pm.sat) / 1e9,
			EarnedBTC:     float64(btcAtoms) / 1e8,
			FavoriteRange: fav,
			RangeStakeSOL: minerRangeSOL,
			RangeCounts:   pm.rangeCounts,
		})
	}
	sort.Slice(miners, func(i, j int) bool {
		if miners[i].NetSOL != miners[j].NetSOL {
			return miners[i].NetSOL > miners[j].NetSOL
		}
		return miners[i].EarnedSAT > miners[j].EarnedSAT
	})
	return rangeStake, shares, miners, uint32(len(byOwner))
}

func (e *Engine) stopBackgroundSync() {
	if e == nil {
		return
	}
	e.bgSyncMu.Lock()
	cancel := e.bgSyncCancel
	e.bgSyncCancel = nil
	e.bgSyncMu.Unlock()
	if cancel != nil {
		cancel()
	}
	e.bgSyncWG.Wait()
}

func (e *Engine) waitBackgroundSync() {
	if e == nil {
		return
	}
	e.bgSyncWG.Wait()
}

func (e *Engine) launchAsyncRecentRoundsSync(cluster, walletID, prog, ledger string, currentSlot uint64, limit int, liveSlotSettled bool) {
	if e == nil || e.fixture || currentSlot == 0 || limit <= 0 {
		return
	}
	c := normalizeCluster(cluster)
	nowSec := e.now().UTC().Unix()
	key := "streak:" + c + ":" + prog + ":" + ledger
	e.cacheMu.RLock()
	lastSync := e.streakSyncAt[key]
	lastSlot := e.streakSyncSlot[key]
	e.cacheMu.RUnlock()
	if lastSlot == currentSlot && nowSec >= lastSync && nowSec-lastSync < streakSyncThrottleSec {
		return
	}

	e.bgSyncMu.Lock()
	baseCtx := e.bgSyncCtx
	if e.bgSyncCancel == nil || baseCtx == nil || baseCtx.Err() != nil {
		e.bgSyncMu.Unlock()
		return
	}
	e.bgSyncWG.Add(1)
	e.bgSyncMu.Unlock()

	go func() {
		defer e.bgSyncWG.Done()
		bgCtx, cancel := context.WithTimeout(baseCtx, 15*time.Second)
		defer cancel()
		e.syncRecentRoundsOnChain(bgCtx, c, walletID, prog, ledger, currentSlot, limit, liveSlotSettled)
	}()
}

func (e *Engine) syncRecentRoundsOnChain(ctx context.Context, cluster, walletID, prog, ledger string, currentSlot uint64, limit int, liveSlotSettled bool) {
	if e.fixture || currentSlot == 0 || limit <= 0 {
		return
	}
	c := normalizeCluster(cluster)
	key := "streak:" + c + ":" + prog + ":" + ledger
	_, _ = e.streakSyncFlight.Do(key, func() (struct{}, error) {
		e.syncRecentRoundsOnChainOnce(ctx, c, walletID, prog, ledger, currentSlot, limit, liveSlotSettled)
		return struct{}{}, nil
	})
}

func (e *Engine) syncRecentRoundsOnChainOnce(ctx context.Context, c, walletID, prog, ledger string, currentSlot uint64, limit int, liveSlotSettled bool) {
	nowSec := e.now().UTC().Unix()
	key := "streak:" + c + ":" + prog + ":" + ledger
	e.cacheMu.RLock()
	lastSync := e.streakSyncAt[key]
	lastSlot := e.streakSyncSlot[key]
	e.cacheMu.RUnlock()
	if lastSlot == currentSlot && nowSec >= lastSync && nowSec-lastSync < streakSyncThrottleSec {
		return
	}
	e.cacheMu.Lock()
	e.streakSyncAt[key] = nowSec
	e.streakSyncSlot[key] = currentSlot
	e.cacheMu.Unlock()

	// Purge stale future/pre-redeploy streak slots >= currentSlot so live Devnet/Mainnet never mixes old fixture slots.
	_, _ = e.db.ExecContext(ctx, `DELETE FROM mining_streak WHERE round_slot >= ?`, int64(currentSlot))

	if limit > 144 {
		limit = 144
	}
	startSlot := uint64(0)
	if currentSlot > uint64(limit) {
		startSlot = currentSlot - uint64(limit)
	}

	// Skip rounds already finalized (stage >= 3) in mining_settled_rounds so steady-state sync is O(1) new rounds.
	existing := make(map[uint64]bool)
	if rows, err := e.db.QueryContext(ctx, `SELECT round_slot FROM mining_settled_rounds WHERE cluster = ? AND program_id = ? AND ledger_id = ? AND stage >= 3 AND round_slot >= ? AND round_slot < ?`,
		c, prog, ledger, int64(startSlot), int64(currentSlot)); err == nil {
		for rows.Next() {
			var sl uint64
			if rows.Scan(&sl) == nil {
				existing[sl] = true
			}
		}
		_ = rows.Close()
	}

	tombPrefix := c + ":" + prog + ":" + ledger + ":"
	e.cacheMu.RLock()
	missingSlots := make([]uint64, 0, limit)
	missingAddrs := make([]string, 0, limit)
	// Scan NEWEST-FIRST so live just-settled rounds are captured immediately before keeper CloseRound reclaims them.
	// Skip currentSlot-1 when readGlobalSnapshot already saw it as nil or live (< Stage 3) to avoid wasted re-reads.
	scanStart := currentSlot - 1
	if !liveSlotSettled {
		if currentSlot <= 2 {
			e.cacheMu.RUnlock()
			return
		}
		scanStart = currentSlot - 2
	}
	for s := scanStart; s >= startSlot; s-- {
		if !existing[s] && !e.nilSlotTombstones[tombPrefix+strconv.FormatUint(s, 10)] {
			if rkAddr, err := onchain.WENMiningRoundPDA(prog, ledger, s); err == nil {
				missingSlots = append(missingSlots, s)
				missingAddrs = append(missingAddrs, rkAddr)
			}
		}
		if s <= startSlot {
			break
		}
	}
	e.cacheMu.RUnlock()
	if len(missingAddrs) == 0 {
		return
	}

	syncCtx, syncCancel := context.WithTimeout(ctx, 5*time.Second)
	defer syncCancel()

	type pendingSettledWrite struct {
		slot        uint64
		stage       int
		startSec    int64
		settledAt   int64
		win         uint8
		moveBps     int
		poolSOL     float64
		exactWinSOL float64
		minerSat    float64
		minerBtc    float64
		creditWt    string
		innerBps    int
		outerBps    int
		payloadJSON string
	}
	pending := make([]pendingSettledWrite, 0, min(len(missingAddrs), 32))

	const batchSize = 100
	for off := 0; off < len(missingAddrs); off += batchSize {
		if syncCtx.Err() != nil {
			break
		}
		end := min(off+batchSize, len(missingAddrs))
		batchSlots := missingSlots[off:end]
		batchAddrs := missingAddrs[off:end]
		raws, _, _, err := e.fetchAccounts(syncCtx, c, walletID, batchAddrs)
		if err != nil {
			break
		}
		for i := range batchSlots {
			if i >= len(raws) || len(raws[i]) != onchain.WENMiningSpaceRound {
				// Reclaimed / permanently closed round slots older than currentSlot-2 will never reappear on-chain;
				// tombstone them so subsequent sweeps do not burn RPC credits re-scanning empty PDAs forever.
				if batchSlots[i]+2 < currentSlot {
					e.cacheMu.Lock()
					if len(e.nilSlotTombstones) > 2048 {
						clear(e.nilSlotTombstones)
					}
					e.nilSlotTombstones[tombPrefix+strconv.FormatUint(batchSlots[i], 10)] = true
					e.cacheMu.Unlock()
				}
				continue
			}
			rk, dErr := onchain.DecodeWENMiningRound(raws[i])
			if dErr != nil || rk.Stage != 3 {
				continue
			}
			inner := int(rk.RangeInnerBps)
			outer := int(rk.RangeOuterBps)
			if inner < 1 {
				inner = 5
			}
			if outer <= inner {
				outer = 20
			}
			var win uint8 = 2
			var moveBps int
			var openUsd, closeUsd float64
			if rk.Open != nil && rk.Close != nil && *rk.Open > 0 {
				w, mv, ok := onchain.WENMiningClassifyOpenClose(*rk.Open, *rk.Close, uint16(inner), uint16(outer))
				if ok {
					win = w
					moveBps = mv
				}
				openUsd = float64(*rk.Open) / 100.0
				closeUsd = float64(*rk.Close) / 100.0
			}
			poolLamports := rk.TotalStake
			if poolLamports == 0 {
				poolLamports = rk.AcceptedStake
			}
			pool := float64(poolLamports) / 1e9
			settledAt := rk.Start + onchain.WENMiningRoundIntervalSec
			if rk.Start <= 0 {
				settledAt = int64(batchSlots[i]+1) * onchain.WENMiningRoundIntervalSec
			}

			var rangeStake [5]float64
			var shares [5]float64
			var miners []RoundMinerEntry
			var uniqueMiners uint32
			if (rk.Count > 0 || poolLamports > 0) && syncCtx.Err() == nil {
				rangeStake, shares, miners, uniqueMiners = e.loadSettledRoundPages(syncCtx, c, walletID, prog, batchAddrs[i], rk)
			}
			exactWinRateBps := 0
			if poolLamports > 0 && rk.ExactWinningStake > 0 {
				exactWinRateBps = int(math.Round((float64(rk.ExactWinningStake) / float64(poolLamports)) * 10000.0))
			}
			phaseName := "normal"
			if rk.OriginalPhase == 0 {
				phaseName = "bootstrap"
			}
			var creditWeightStr string
			if rk.CreditWeight != nil && rk.CreditWeight.Sign() > 0 {
				creditWeightStr = rk.CreditWeight.String()
			}
			winCopy := win
			exactWinSOL := float64(rk.ExactWinningStake) / 1e9
			minerSat := float64(rk.MinerSat) / 1e9
			minerBtc := float64(rk.MinerBtcTotal) / 1e8
			rec := LeaderboardRound{
				RoundSlot:         batchSlots[i],
				Start:             rk.Start,
				Phase:             phaseName,
				WinningRange:      &winCopy,
				Code:              BucketCodes[win],
				MoveBps:           moveBps,
				InnerBps:          inner,
				OuterBps:          outer,
				OpenPriceUSD:      openUsd,
				ClosePriceUSD:     closeUsd,
				PoolSOL:           pool,
				ExactWinStakeSOL:  exactWinSOL,
				ExactWinRateBps:   exactWinRateBps,
				ForfeituresSOL:    float64(rk.Forfeitures) / 1e9,
				WinnerFeesSOL:     float64(rk.WinnerFees) / 1e9,
				EntryCount:        rk.Count,
				MinerCount:        uniqueMiners,
				MinerSat:          minerSat,
				MinerBtcTotal:     minerBtc,
				MinerBtcSolSOL:    float64(rk.MinerBtcSol) / 1e9,
				StakingSolSOL:     float64(rk.StakingSol) / 1e9,
				TotalCreditWeight: creditWeightStr,
				RangeStakeSOL:     rangeStake,
				CrowdShares:       shares,
				Miners:            miners,
				SettledAt:         settledAt,
			}
			var payloadJSON string
			if payloadBytes, mErr := json.Marshal(rec); mErr == nil {
				payloadJSON = string(payloadBytes)
			}
			pending = append(pending, pendingSettledWrite{
				slot:        batchSlots[i],
				stage:       int(rk.Stage),
				startSec:    rk.Start,
				settledAt:   settledAt,
				win:         win,
				moveBps:     moveBps,
				poolSOL:     pool,
				exactWinSOL: exactWinSOL,
				minerSat:    minerSat,
				minerBtc:    minerBtc,
				creditWt:    creditWeightStr,
				innerBps:    inner,
				outerBps:    outer,
				payloadJSON: payloadJSON,
			})
		}
	}
	if len(pending) == 0 || e.db == nil {
		return
	}
	tx, txErr := e.db.BeginTx(ctx, nil)
	if txErr != nil {
		return
	}
	settledStmt, sErr := tx.PrepareContext(ctx, `
INSERT INTO mining_settled_rounds(
  cluster, program_id, ledger_id, round_slot, stage, start_sec, settled_at,
  winning_range, move_bps, pool_sol, exact_win_stake_sol, miner_sat, miner_btc, total_credit_weight,
  payload_json, updated_at
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(cluster, program_id, ledger_id, round_slot) DO UPDATE SET
  stage = excluded.stage,
  start_sec = excluded.start_sec,
  settled_at = excluded.settled_at,
  winning_range = excluded.winning_range,
  move_bps = excluded.move_bps,
  pool_sol = excluded.pool_sol,
  exact_win_stake_sol = excluded.exact_win_stake_sol,
  miner_sat = excluded.miner_sat,
  miner_btc = excluded.miner_btc,
  total_credit_weight = excluded.total_credit_weight,
  payload_json = excluded.payload_json,
  updated_at = excluded.updated_at
WHERE mining_settled_rounds.stage < 3`)
	if sErr != nil {
		_ = tx.Rollback()
		return
	}
	defer settledStmt.Close()

	streakStmt, kErr := tx.PrepareContext(ctx, `
INSERT INTO mining_streak(round_slot, winning_range, code, move_bps, pool_sol, user_staked, user_won, sat_reward, settled_at, inner_bps, outer_bps)
VALUES (?, ?, ?, ?, ?, 0, 0, ?, ?, ?, ?)
ON CONFLICT(round_slot) DO UPDATE SET
  winning_range = excluded.winning_range,
  code = excluded.code,
  move_bps = excluded.move_bps,
  pool_sol = excluded.pool_sol,
  sat_reward = excluded.sat_reward,
  settled_at = excluded.settled_at,
  inner_bps = excluded.inner_bps,
  outer_bps = excluded.outer_bps`)
	if kErr != nil {
		_ = tx.Rollback()
		return
	}
	defer streakStmt.Close()

	for _, item := range pending {
		if item.payloadJSON != "" {
			_, _ = settledStmt.ExecContext(ctx,
				c, prog, ledger, int64(item.slot), item.stage, item.startSec, item.settledAt,
				int(item.win), item.moveBps, item.poolSOL, item.exactWinSOL, item.minerSat, item.minerBtc, item.creditWt,
				item.payloadJSON, nowSec,
			)
		}
		_, _ = streakStmt.ExecContext(ctx,
			int64(item.slot), int(item.win), BucketCodes[item.win], item.moveBps, item.poolSOL,
			item.minerSat, item.settledAt, item.innerBps, item.outerBps,
		)
	}
	_ = tx.Commit()
}

// QA status evidence only. Custody still applies its own policy before signing.
// This replaces the authority-only probe on QA, outside the fast chart poll.
type qaBinaryCheck struct {
	checkedAt int64
	verified  bool
	authority string
}

func (q qaBinaryCheck) fresh(now int64) bool {
	ttl := int64(30)
	if q.verified {
		ttl = 300
	}
	return q.checkedAt > 0 && now >= q.checkedAt && now-q.checkedAt < ttl
}

func verifyQABinary(now int64, raws [][]byte, owners []string) qaBinaryCheck {
	result := qaBinaryCheck{checkedAt: now}
	if len(raws) != 2 || len(owners) != 2 || len(raws[1]) != bpfProgramDataSliceLen+onchain.WENMiningDevnetQAELFBytes {
		return result
	}
	progOwner, err := onchain.Key(owners[0])
	if err != nil {
		return result
	}
	dataOwner, err := onchain.Key(owners[1])
	if err != nil {
		return result
	}
	slot, authority, err := onchain.VerifyBPFLoaderProgramDataPrefix(
		onchain.WENMiningDevnetQAProgramID, progOwner, raws[0], dataOwner, raws[1],
		onchain.WENMiningDevnetQAELFBytes, onchain.WENMiningDevnetQAELFSHA256, nil, true)
	if err == nil && slot > 0 {
		result.verified = true
		result.authority = authority
	}
	return result
}

func (s rpcSnapshot) qaVerified(now int64) bool {
	return s.ProgramID == onchain.WENMiningDevnetQAProgramID && s.ProgramLive && s.Source == "devnet-rpc" && s.qaCheck.verified && s.qaCheck.fresh(now)
}

func (e *Engine) readProgramUpgradeAuthority(ctx context.Context, cluster, walletID, progDataAddr string) (string, bool) {
	if strings.TrimSpace(progDataAddr) == "" {
		return "", false
	}
	nowSec := e.now().UTC().Unix()
	e.cacheMu.RLock()
	cached, ok := e.progAuthCache[progDataAddr]
	e.cacheMu.RUnlock()
	if ok && nowSec >= cached.fetchedAt && nowSec-cached.fetchedAt < progAuthorityTTLSec {
		return cached.authority, cached.known
	}
	// Read ONLY the 45-byte BPF Loader Upgradeable ProgramData header (dataSlice) instead of downloading the ~860 KiB ELF!
	raws, _, _, _, err := e.fetchAccountsSlicedWithOwners(ctx, cluster, walletID, []string{progDataAddr}, 0, bpfProgramDataSliceLen)
	if err != nil || len(raws) == 0 {
		if ok {
			return cached.authority, cached.known
		}
		return "", false
	}
	auth, known := onchain.DecodeBPFUpgradeAuthority(raws[0])
	if known {
		e.cacheMu.Lock()
		if len(e.progAuthCache) > 32 {
			clear(e.progAuthCache)
		}
		e.progAuthCache[progDataAddr] = cachedProgramAuthority{
			fetchedAt: nowSec,
			authority: auth,
			known:     true,
		}
		e.cacheMu.Unlock()
	}
	return auth, known
}

const sysvarClockPubkey = "SysvarC1ock11111111111111111111111111111111"

func (e *Engine) globalSnapshotTTLForCluster(cluster string, nowSec int64) int64 {
	c := normalizeCluster(cluster)
	e.cacheMu.RLock()
	wsUntil := e.wsHealthyUntil[c]
	e.cacheMu.RUnlock()
	if wsUntil > nowSec {
		return globalSnapshotWSHealthyTTLSec
	}
	return globalSnapshotTTLSec
}

func (e *Engine) readGlobalSnapshot(ctx context.Context, c, walletID string, bind clusterBinding) rpcSnapshot {
	prog := bind.ProgramID
	ledger := bind.LedgerID
	mintAddr := bind.Mint
	btcMint := bind.BTCMint
	nowSec := e.now().UTC().Unix()
	globalKey := c + ":" + prog + ":" + ledger
	ttl := e.globalSnapshotTTLForCluster(c, nowSec)

	e.cacheMu.RLock()
	cached, hasCache := e.globalCache[globalKey]
	e.cacheMu.RUnlock()
	if hasCache && cached.fetchedAt > 0 && nowSec >= cached.fetchedAt && nowSec-cached.fetchedAt < ttl {
		return cached.data
	}

	snap, _ := e.globalFlight.Do(globalKey, func() (rpcSnapshot, error) {
		nowInner := e.now().UTC().Unix()
		ttlInner := e.globalSnapshotTTLForCluster(c, nowInner)
		e.cacheMu.RLock()
		if hit, ok := e.globalCache[globalKey]; ok && hit.fetchedAt > 0 && nowInner >= hit.fetchedAt && nowInner-hit.fetchedAt < ttlInner {
			e.cacheMu.RUnlock()
			return hit.data, nil
		}
		e.cacheMu.RUnlock()

		rtAddr, _ := onchain.WENMiningRuntimePDA(prog, ledger)
		stAddr, _ := onchain.WENMiningStakingStatePDA(prog, ledger)
		trAddr, _ := onchain.WENMiningTreasuryStatePDA(prog, ledger)
		mbvAddr, _ := onchain.WENMiningMinerBTCVaultPDA(prog, ledger)

		addrs := []string{prog, rtAddr, stAddr, trAddr}
		mintIdx := -1
		if mintAddr != "" {
			mintIdx = len(addrs)
			addrs = append(addrs, mintAddr)
		}
		mbvIdx := -1
		if mbvAddr != "" {
			mbvIdx = len(addrs)
			addrs = append(addrs, mbvAddr)
		}
		clockIdx := len(addrs)
		addrs = append(addrs, sysvarClockPubkey)

		// Fold current round, shard 0, and live race (slot-1) PDAs directly into this same 1-credit
		// getMultipleAccounts call whenever the runtime epoch is already known from cache!
		var prefetchedSlot uint64
		prefetchedRKIdx, prefetchedSHIdx, prefetchedLRIdx := -1, -1, -1
		prefetchedRKAddr := ""
		var prefetchedExtraShards map[uint8]int
		if hasCache && cached.data.Runtime != nil && cached.data.Runtime.Epoch > 0 {
			prefetchedSlot, _ = deriveWENMiningSlot(e.chainNowUnix(), cached.data.Runtime)
			if rkAddr, rkErr := onchain.WENMiningRoundPDA(prog, ledger, prefetchedSlot); rkErr == nil && rkAddr != "" {
				prefetchedRKAddr = rkAddr
				prefetchedRKIdx = len(addrs)
				addrs = append(addrs, rkAddr)
				if sh0Addr, sErr := onchain.WENMiningShardPDA(prog, rkAddr, 0); sErr == nil && sh0Addr != "" {
					prefetchedSHIdx = len(addrs)
					addrs = append(addrs, sh0Addr)
				}
				if prefetchedSlot > 0 {
					if lrAddr, lrErr := onchain.WENMiningRoundPDA(prog, ledger, prefetchedSlot-1); lrErr == nil && lrAddr != "" {
						prefetchedLRIdx = len(addrs)
						addrs = append(addrs, lrAddr)
					}
				}
				if cached.data.Round != nil && cached.data.Round.Slot == prefetchedSlot && cached.data.Round.ShardCount > 1 {
					prefetchedExtraShards = make(map[uint8]int, int(cached.data.Round.ShardCount)-1)
					for sid := uint8(1); sid < cached.data.Round.ShardCount && len(addrs) < 100; sid++ {
						if cached.data.Round.Stage > 0 && cached.data.Round.ActiveShardsMask != 0 && (cached.data.Round.ActiveShardsMask&(1<<sid)) == 0 {
							continue
						}
						if shAddr, sErr := onchain.WENMiningShardPDA(prog, rkAddr, sid); sErr == nil && shAddr != "" {
							prefetchedExtraShards[sid] = len(addrs)
							addrs = append(addrs, shAddr)
						}
					}
				}
			}
		}

		// Piggyback the past window on the public round batch. Always give
		// current shards priority within the provider's 100-account cap.
		recentIdx := [4]int{prefetchedLRIdx, -1, -1, -1}
		if c == "devnet" && prefetchedRKIdx >= 0 {
			for i := 1; i < len(recentIdx) && prefetchedSlot > uint64(i+1) && len(addrs) < 100; i++ {
				if addr, err := onchain.WENMiningRoundPDA(prog, ledger, prefetchedSlot-uint64(i+1)); err == nil && addr != "" {
					recentIdx[i] = len(addrs)
					addrs = append(addrs, addr)
				}
			}
		}
		rCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		raws, owners, lamps, ctxSlot, rpcSource, err := e.fetchAccountsSlicedWithOwnersAndSlot(rCtx, c, walletID, addrs, -1, 0)
		if err != nil {
			if hasCache {
				out := cached.data
				out.Source = "cached"
				return out, nil
			}
			slot, endsAt := deriveWENMiningSlot(e.chainNowUnix(), nil)
			return rpcSnapshot{
				Source:        "cached",
				ProgramID:     prog,
				LedgerID:      ledger,
				Mint:          mintAddr,
				BTCMint:       btcMint,
				MainnetActive: bind.Enabled && c == "mainnet-beta",
				RoundSlot:     slot,
				EndsAt:        endsAt,
			}, nil
		}

		out := rpcSnapshot{
			Source:        rpcSource,
			ProgramID:     prog,
			LedgerID:      ledger,
			Mint:          mintAddr,
			BTCMint:       btcMint,
			MainnetActive: bind.Enabled && c == "mainnet-beta",
			ProgramLive:   len(raws) > 0 && len(raws[0]) > 0,
		}
		e.cacheMu.RLock()
		out.UsingPublicFallback = e.lastUsingPublicFallback
		e.cacheMu.RUnlock()
		if len(raws) > 1 && len(raws[1]) == onchain.WENMiningSpaceRuntime {
			if rt, dErr := onchain.DecodeWENMiningRuntime(raws[1]); dErr == nil {
				out.Runtime = &rt
				if strings.TrimSpace(rt.BTCMint) != "" {
					out.BTCMint = rt.BTCMint
				}
				if strings.TrimSpace(rt.Mint) != "" {
					out.Mint = rt.Mint
				}
			}
		}
		if len(raws) > 2 && len(raws[2]) == onchain.WENMiningSpaceStakingState {
			if st, dErr := onchain.DecodeWENMiningStakingState(raws[2]); dErr == nil {
				out.Staking = &st
			}
		}
		if len(raws) > 3 && len(raws[3]) == onchain.WENMiningSpaceTreasuryState {
			if tr, dErr := onchain.DecodeWENMiningTreasuryState(raws[3]); dErr == nil {
				out.Treasury = &tr
			}
		}
		if mintIdx >= 0 && mintIdx < len(raws) {
			if sup, ok := onchain.DecodeSPLMintSupplyLE(raws[mintIdx]); ok {
				out.SupplyAtoms = sup
			}
		}
		if mbvIdx >= 0 && mbvIdx < len(raws) && len(raws[mbvIdx]) > 108 {
			// SPL TokenAccount state byte offset 108: 0=Uninitialized, 1=Initialized, 2=Frozen.
			out.MinerBTCVaultFrozen = raws[mbvIdx][108] == 2
		}
		if clockIdx >= 0 && clockIdx < len(raws) && len(raws[clockIdx]) >= 40 {
			chainTs := int64(binary.LittleEndian.Uint64(raws[clockIdx][32:40]))
			if chainTs > 1_700_000_000 {
				offset := chainTs - nowInner
				if offset < -600 {
					offset = -600
				} else if offset > 600 {
					offset = 600
				}
				e.chainClockOffsetSec.Store(offset)
			}
		}

		slot, endsAt := deriveWENMiningSlot(e.chainNowUnix(), out.Runtime)
		out.RoundSlot = slot
		out.EndsAt = endsAt

		if len(raws) > 0 {
			if progDataAddr, ok := onchain.DecodeBPFProgramDataAddress(raws[0]); ok && progDataAddr != "" {
				if c == "devnet" && prog == onchain.WENMiningDevnetQAProgramID {
					if progDataAddr == onchain.WENMiningDevnetQAProgramDataID {
						if hasCache && cached.data.qaCheck.fresh(nowInner) {
							out.qaCheck = cached.data.qaCheck
						} else {
							pair, owners, _, _, readErr := e.fetchAccountsWithOwners(rCtx, c, walletID, []string{prog, progDataAddr})
							if readErr == nil {
								out.qaCheck = verifyQABinary(nowInner, pair, owners)
							} else {
								out.qaCheck = qaBinaryCheck{checkedAt: nowInner}
							}
						}
						out.UpgradeAuthority, out.UpgradeAuthorityKnown = out.qaCheck.authority, out.qaCheck.verified
					}
				} else {
					out.UpgradeAuthority, out.UpgradeAuthorityKnown = e.readProgramUpgradeAuthority(rCtx, c, walletID, progDataAddr)
				}
			}
		}

		var rkAddrForShards string
		if prefetchedRKIdx >= 0 && slot == prefetchedSlot && prefetchedRKIdx < len(raws) {
			rkAddrForShards = prefetchedRKAddr
			if c == "devnet" && ctxSlot > 0 && out.Runtime != nil && len(raws) == len(addrs) && len(owners) == len(raws) && len(lamps) == len(raws) {
				out.recentEmpty = recentEmptyRounds{at: nowInner, contextSlot: ctxSlot}
				for i, idx := range recentIdx {
					if idx >= 0 && owners[idx] == "" && lamps[idx] == 0 && len(raws[idx]) == 0 {
						out.recentEmpty.slots[i] = slot - uint64(i+1)
					}
				}
			}
			if len(raws[prefetchedRKIdx]) == onchain.WENMiningSpaceRound {
				if rk, dErr := onchain.DecodeWENMiningRound(raws[prefetchedRKIdx]); dErr == nil {
					out.Round = &rk
				}
			}
			if prefetchedLRIdx >= 0 && prefetchedLRIdx < len(raws) && len(raws[prefetchedLRIdx]) == onchain.WENMiningSpaceRound {
				if lrk, dErr := onchain.DecodeWENMiningRound(raws[prefetchedLRIdx]); dErr == nil {
					out.LiveRaceRound = &lrk
				}
			}
			if prefetchedSHIdx >= 0 && prefetchedSHIdx < len(raws) && len(raws[prefetchedSHIdx]) == onchain.WENMiningSpaceRoundShard {
				if sh, dErr := onchain.DecodeWENMiningRoundShard(raws[prefetchedSHIdx]); dErr == nil {
					out.Shard = &sh
					if out.Shards == nil {
						out.Shards = make(map[uint8]*onchain.WENMiningRoundShardAccount)
					}
					shCopy := sh
					out.Shards[sh.ShardID] = &shCopy
				}
			}
			for _, idx := range prefetchedExtraShards {
				if idx >= 0 && idx < len(raws) && len(raws[idx]) == onchain.WENMiningSpaceRoundShard {
					if sh, dErr := onchain.DecodeWENMiningRoundShard(raws[idx]); dErr == nil {
						if out.Shards == nil {
							out.Shards = make(map[uint8]*onchain.WENMiningRoundShardAccount)
						}
						shCopy := sh
						out.Shards[sh.ShardID] = &shCopy
					}
				}
			}
		} else if rkAddr, rkErr := onchain.WENMiningRoundPDA(prog, ledger, slot); rkErr == nil {
			rkAddrForShards = rkAddr
			sh0Addr, _ := onchain.WENMiningShardPDA(prog, rkAddr, 0)
			roundAddrs := []string{rkAddr}
			shIdx := -1
			if sh0Addr != "" {
				shIdx = len(roundAddrs)
				roundAddrs = append(roundAddrs, sh0Addr)
			}
			liveRaceIdx := -1
			if slot > 0 {
				if lrAddr, lrErr := onchain.WENMiningRoundPDA(prog, ledger, slot-1); lrErr == nil && lrAddr != "" {
					liveRaceIdx = len(roundAddrs)
					roundAddrs = append(roundAddrs, lrAddr)
				}
			}
			if r2, _, _, r2Err := e.fetchAccounts(rCtx, c, walletID, roundAddrs); r2Err == nil && len(r2) > 0 {
				if len(r2[0]) == onchain.WENMiningSpaceRound {
					if rk, dErr := onchain.DecodeWENMiningRound(r2[0]); dErr == nil {
						out.Round = &rk
					}
				}
				if liveRaceIdx >= 0 && liveRaceIdx < len(r2) && len(r2[liveRaceIdx]) == onchain.WENMiningSpaceRound {
					if lrk, dErr := onchain.DecodeWENMiningRound(r2[liveRaceIdx]); dErr == nil {
						out.LiveRaceRound = &lrk
					}
				}
				if shIdx >= 0 && shIdx < len(r2) && len(r2[shIdx]) == onchain.WENMiningSpaceRoundShard {
					if sh, dErr := onchain.DecodeWENMiningRoundShard(r2[shIdx]); dErr == nil {
						out.Shard = &sh
						if out.Shards == nil {
							out.Shards = make(map[uint8]*onchain.WENMiningRoundShardAccount)
						}
						shCopy := sh
						out.Shards[sh.ShardID] = &shCopy
					}
				}
			}
		}

		var remIDs []uint8
		var remAddrs []string
		if rkAddrForShards != "" && out.Round != nil && out.Round.ShardCount > 1 {
			if out.Shards == nil {
				out.Shards = make(map[uint8]*onchain.WENMiningRoundShardAccount, int(out.Round.ShardCount))
			}
			for sid := uint8(1); sid < out.Round.ShardCount; sid++ {
				if _, already := out.Shards[sid]; already {
					continue
				}
				if out.Round.Stage > 0 && out.Round.ActiveShardsMask != 0 && (out.Round.ActiveShardsMask&(1<<sid)) == 0 {
					continue
				}
				if shAddr, sErr := onchain.WENMiningShardPDA(prog, rkAddrForShards, sid); sErr == nil {
					remIDs = append(remIDs, sid)
					remAddrs = append(remAddrs, shAddr)
				}
			}
		}

		// The observed race has stopped accepting entries. Read its unmerged
		// shards once per slot, sharing the entry-shard batch on a cold cache.
		live := out.LiveRaceRound
		var liveAddr string
		if live != nil && live.Slot > 0 && live.Slot+1 == slot && live.Ledger == ledger && live.ShardCount <= onchain.WENMiningMaxShards {
			if prev := cached.data.LivePool; hasCache && prev != nil && prev.RoundSlot == live.Slot && cached.data.ProgramID == prog && cached.data.LedgerID == ledger {
				out.LivePool = prev
			} else if live.Stage >= 2 || live.ShardCount == 0 {
				out.LivePool = observedPool(live, "", prog, nil, nil)
			} else if addr, err := onchain.WENMiningRoundPDA(prog, ledger, live.Slot); err == nil {
				liveAddr = addr
				for sid := uint8(0); sid < live.ShardCount; sid++ {
					sh, err := onchain.WENMiningShardPDA(prog, addr, sid)
					if err != nil {
						liveAddr = ""
						remAddrs = remAddrs[:len(remIDs)]
						break
					}
					remAddrs = append(remAddrs, sh)
				}
			}
		}
		if len(remAddrs) > 0 {
			raw, owners, _, _, err := e.fetchAccountsWithOwners(rCtx, c, walletID, remAddrs)
			if err == nil && len(raw) == len(remAddrs) {
				for i, sid := range remIDs {
					if sh, err := onchain.DecodeWENMiningRoundShard(raw[i]); err == nil && sh.ShardID == sid {
						out.Shards[sid] = &sh
					}
				}
				if liveAddr != "" && len(owners) == len(raw) {
					out.LivePool = observedPool(live, liveAddr, prog, raw[len(remIDs):], owners[len(remIDs):])
				}
			}
		}

		liveSlotSettled := out.LiveRaceRound != nil && out.LiveRaceRound.Stage >= 3

		e.cacheMu.Lock()
		e.globalCache[globalKey] = cachedGlobalSnapshot{
			fetchedAt:     nowInner,
			fullFetchedAt: nowInner,
			contextSlot:   ctxSlot,
			runtimeSlot:   ctxSlot,
			stakingSlot:   ctxSlot,
			roundSlot:     ctxSlot,
			shardSlot:     ctxSlot,
			liveRaceSlot:  ctxSlot,
			cluster:       c,
			data:          out,
		}
		e.cacheMu.Unlock()

		// Run the 144-slot settled-round backfill asynchronously so concurrent global reads never block on it.
		e.launchAsyncRecentRoundsSync(c, walletID, prog, ledger, slot, 144, liveSlotSettled)
		return out, nil
	})
	return snap
}

// Decode only a complete, slot-bound sample. Unused shard PDAs may be
// absent. A merged shard is already included in the round account.
func observedPool(r *onchain.WENMiningRoundAccount, addr, program string, raw [][]byte, owners []string) *LiveRoundPool {
	total, count := r.AcceptedStake, r.Count
	if r.Stage >= 2 {
		total = r.TotalStake
	} else {
		if len(raw) != int(r.ShardCount) || len(owners) != len(raw) {
			return nil
		}
		for i, frame := range raw {
			if r.MergedShardsMask&(1<<i) != 0 {
				continue
			}
			if len(frame) == 0 && owners[i] == "" && r.ActiveShardsMask&(1<<i) == 0 {
				continue
			}
			sh, err := onchain.DecodeWENMiningRoundShard(frame)
			if err != nil || owners[i] != program || sh.Round != addr || sh.Slot != r.Slot || sh.Ledger != r.Ledger || int(sh.ShardID) != i || sh.Merged ||
				sh.AcceptedStake > math.MaxUint64-total || sh.Count > math.MaxUint32-count {
				return nil
			}
			total += sh.AcceptedStake
			count += sh.Count
		}
	}
	return &LiveRoundPool{RoundSlot: r.Slot, PoolSOL: float64(total) / 1e9, Entries: count}
}

func (e *Engine) readWalletOverlay(ctx context.Context, c, walletID, walletPub string, bind clusterBinding, satMint, btcMint string) cachedWalletOverlay {
	if walletPub == "" {
		return cachedWalletOverlay{}
	}
	prog := bind.ProgramID
	ledger := bind.LedgerID
	nowSec := e.now().UTC().Unix()
	wKey := c + ":" + prog + ":" + ledger + ":" + walletID
	e.cacheMu.RLock()
	cached, hasCache := e.walletCache[wKey]
	e.cacheMu.RUnlock()
	if hasCache && nowSec >= cached.fetchedAt && nowSec-cached.fetchedAt < walletSnapshotTTLSec {
		return cached
	}
	ov, _ := e.walletFlight.Do(wKey, func() (cachedWalletOverlay, error) {
		nowInner := e.now().UTC().Unix()
		e.cacheMu.RLock()
		if hit, ok := e.walletCache[wKey]; ok && nowInner >= hit.fetchedAt && nowInner-hit.fetchedAt < walletSnapshotTTLSec {
			e.cacheMu.RUnlock()
			return hit, nil
		}
		e.cacheMu.RUnlock()

		// Fold [walletPub, satATA, btcATA, stakePosPDA] into ONE single 1-credit getMultipleAccounts call!
		addrs := []string{walletPub}
		satIdx, btcIdx, posIdx := -1, -1, -1
		if satMint != "" {
			if ata, err := onchain.WENMiningAssociatedTokenAddress(walletPub, satMint); err == nil {
				satIdx = len(addrs)
				addrs = append(addrs, ata)
			}
		}
		if btcMint != "" {
			if ata, err := onchain.WENMiningAssociatedTokenAddress(walletPub, btcMint); err == nil {
				btcIdx = len(addrs)
				addrs = append(addrs, ata)
			}
		}
		if posAddr, err := onchain.WENMiningStakePositionPDA(prog, ledger, walletPub); err == nil {
			posIdx = len(addrs)
			addrs = append(addrs, posAddr)
		}

		rCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		out := cachedWalletOverlay{fetchedAt: nowInner, cluster: c, walletID: walletID}
		accts, owners, lamps, _, err := e.fetchAccountsWithOwners(rCtx, c, walletID, addrs)
		if err == nil && len(lamps) == len(addrs) && len(owners) == len(addrs) && len(accts) == len(addrs) {
			out.balancesReady = satIdx > 0 && btcIdx > 0
			out.walletSolLamports = lamps[0]
			out.walletSol = float64(out.walletSolLamports) / 1e9
			if satIdx > 0 && satIdx < len(accts) && satIdx < len(owners) {
				var ok bool
				out.walletSatAtoms, ok = verifiedTokenBalance(accts[satIdx], owners[satIdx], satMint, walletPub)
				out.balancesReady = out.balancesReady && ok
				out.walletSat = float64(out.walletSatAtoms) / 1e9
			}
			if btcIdx > 0 && btcIdx < len(accts) && btcIdx < len(owners) {
				var ok bool
				out.walletBtcAtoms, ok = verifiedTokenBalance(accts[btcIdx], owners[btcIdx], btcMint, walletPub)
				out.balancesReady = out.balancesReady && ok
				out.walletBtc = float64(out.walletBtcAtoms) / 1e8
			}
			// A null position and an unresolved position are different. Do not
			// manufacture a position that might be consumed by the self-keeper.
			if posIdx > 0 && owners[posIdx] == "" && lamps[posIdx] == 0 && accts[posIdx] == nil {
				out.stakeAbsent = true
			} else if posIdx > 0 && owners[posIdx] == prog && len(accts[posIdx]) == onchain.WENMiningSpaceStakePosition {
				if pos, dErr := onchain.DecodeWENMiningStakePosition(accts[posIdx]); dErr == nil && pos.Owner == walletPub && pos.Ledger == ledger {
					out.stakePos = &pos
				}
			}
		} else if hasCache {
			return cached, nil
		} else {
			out.walletSol, out.walletSat, out.walletBtc, out.walletSolLamports, out.walletSatAtoms, out.walletBtcAtoms = e.fetchWalletBalances(rCtx, c, walletID, walletPub, satMint, btcMint)
		}

		e.cacheMu.Lock()
		if len(e.walletCache) > 128 {
			clear(e.walletCache)
		}
		e.walletCache[wKey] = out
		e.cacheMu.Unlock()
		return out, nil
	})
	return ov
}

func (e *Engine) readGlobalOnlySnapshot(ctx context.Context, cluster string) rpcSnapshot {
	return e.readSnapshotWithOverlay(ctx, cluster, "", false)
}

func (e *Engine) readSnapshot(ctx context.Context, cluster, walletID string) rpcSnapshot {
	return e.readSnapshotWithOverlay(ctx, cluster, walletID, true)
}

func (e *Engine) readSnapshotWithOverlay(ctx context.Context, cluster, walletID string, includeWalletOverlay bool) rpcSnapshot {
	c := normalizeCluster(cluster)
	bind := e.resolveClusterBinding(ctx, c)
	nowSec := e.now().UTC().Unix()

	if c == "mainnet-beta" && !bind.Enabled {
		return rpcSnapshot{Source: "gated", ProgramID: bind.ProgramID, LedgerID: bind.LedgerID, Mint: bind.Mint, BTCMint: bind.BTCMint}
	}
	if e.fixture {
		slot, endsAt := deriveWENMiningSlot(nowSec, nil)
		return rpcSnapshot{
			Source:        "simulation",
			ProgramID:     bind.ProgramID,
			LedgerID:      bind.LedgerID,
			Mint:          bind.Mint,
			BTCMint:       bind.BTCMint,
			MainnetActive: bind.Enabled && c == "mainnet-beta",
			RoundSlot:     slot,
			EndsAt:        endsAt,
			ProgramLive:   true,
		}
	}
	if !e.IsMiningEnabled() {
		return rpcSnapshot{
			Source:        "stopped",
			ProgramID:     bind.ProgramID,
			LedgerID:      bind.LedgerID,
			Mint:          bind.Mint,
			BTCMint:       bind.BTCMint,
			MainnetActive: bind.Enabled && c == "mainnet-beta",
		}
	}

	var walletPub string
	if includeWalletOverlay {
		if w := e.resolveMiningWallet(ctx, c, walletID); w != nil {
			if walletID == "" {
				walletID = w.ID
			}
			walletPub = w.PublicKey
		}
	}

	snap := e.readGlobalSnapshot(ctx, c, walletID, bind)
	if includeWalletOverlay && walletPub != "" {
		ov := e.readWalletOverlay(ctx, c, walletID, walletPub, bind, snap.Mint, snap.BTCMint)
		snap.WalletSol = ov.walletSol
		snap.WalletSat = ov.walletSat
		snap.WalletBtc = ov.walletBtc
		snap.WalletSolLamports = ov.walletSolLamports
		snap.WalletSatAtoms = ov.walletSatAtoms
		snap.WalletBtcAtoms = ov.walletBtcAtoms
		snap.StakePos = ov.stakePos
		snap.StakeAbsent = ov.stakeAbsent
		snap.BalancesReady = ov.balancesReady
	}
	return snap
}

// invalidateGlobalRPCCache marks global round/depth caches stale in-place when third-party WS notifications arrive,
// preserving Runtime/ShardCount metadata for 1-credit prefetch folding as well as per-wallet caches and SelfKeeper sleep state.
func (e *Engine) invalidateGlobalRPCCache(cluster string) {
	c := normalizeCluster(cluster)
	e.cacheMu.Lock()
	for k, v := range e.globalCache {
		if v.cluster == c {
			v.fetchedAt = 0
			e.globalCache[k] = v
		}
	}
	revPrefix := c + ":"
	for k := range e.revealedDepthCache {
		if strings.HasPrefix(k, revPrefix) {
			delete(e.revealedDepthCache, k)
		}
	}
	e.cacheMu.Unlock()
}

// invalidateRPCCache marks global snapshots stale and clears all wallet/claimable-item caches for cluster,
// waking an idle Self-Keeper. Prefer invalidateRPCCacheScoped for single-wallet or autonomous keeper mutations.
func (e *Engine) invalidateRPCCache(cluster string) {
	e.invalidateRPCCacheScoped(cluster, "", true)
}

// invalidateRPCCacheScoped expires globalCache entries in-place (preserving Runtime & ShardCount for
// single-batch prefetch folding and wsCurrentDerivedSlot), clears walletCache & roundItemsCache scoped
// to walletID (or all wallets in cluster when walletID is empty), and optionally wakes Self-Keeper.
func (e *Engine) invalidateRPCCacheScoped(cluster, walletID string, wake bool) {
	c := normalizeCluster(cluster)
	wid := strings.TrimSpace(walletID)
	e.cacheMu.Lock()
	for k, v := range e.globalCache {
		if v.cluster == c {
			v.fetchedAt = 0
			e.globalCache[k] = v
		}
	}
	for k, v := range e.walletCache {
		if v.cluster == c && (wid == "" || v.walletID == wid) {
			delete(e.walletCache, k)
		}
	}
	for k, v := range e.roundItemsCache {
		if v.cluster == c && (wid == "" || v.walletID == wid) {
			delete(e.roundItemsCache, k)
		}
	}
	revPrefix := c + ":"
	for k := range e.revealedDepthCache {
		if strings.HasPrefix(k, revPrefix) {
			delete(e.revealedDepthCache, k)
		}
	}
	e.cacheMu.Unlock()
	if wake {
		select {
		case e.keeperWakeCh <- struct{}{}:
		default:
		}
	}
}

// readRevealedCrowdDepth aggregates revealed Page row stakes across buckets A..E during the
// reveal/finalizing window (rem <= 60s), cached for 10s and coalesced via singleflight.
func (e *Engine) readRevealedCrowdDepth(ctx context.Context, cluster string, rk *onchain.WENMiningRoundAccount, shards map[uint8]*onchain.WENMiningRoundShardAccount) ([5]float64, float64, bool) {
	if e.fixture || rk == nil {
		return [5]float64{}, 0, false
	}
	c := normalizeCluster(cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if bind.ProgramID == "" || bind.LedgerID == "" {
		return [5]float64{}, 0, false
	}
	key := fmt.Sprintf("%s:%s:%s:%d", c, bind.ProgramID, bind.LedgerID, rk.Slot)
	nowSec := e.now().UTC().Unix()
	e.cacheMu.RLock()
	if hit, ok := e.revealedDepthCache[key]; ok && nowSec >= hit.fetchedAt && nowSec-hit.fetchedAt < revealedDepthCacheTTLSec {
		e.cacheMu.RUnlock()
		return hit.crowdPool, hit.totalRevealed, hit.hasData
	}
	e.cacheMu.RUnlock()

	res, _ := e.revealedDepthFlight.Do(key, func() (cachedRevealedDepth, error) {
		nowInner := e.now().UTC().Unix()
		e.cacheMu.RLock()
		if hit, ok := e.revealedDepthCache[key]; ok && nowInner >= hit.fetchedAt && nowInner-hit.fetchedAt < revealedDepthCacheTTLSec {
			e.cacheMu.RUnlock()
			return hit, nil
		}
		e.cacheMu.RUnlock()

		rkAddr, err := onchain.WENMiningRoundPDA(bind.ProgramID, bind.LedgerID, rk.Slot)
		if err != nil || rkAddr == "" {
			return cachedRevealedDepth{fetchedAt: nowInner}, nil
		}
		const maxPages = 64
		addrs := make([]string, 0, 16)
		if rk.ShardCount == 0 {
			pages := (rk.Count + onchain.WENMiningPageEntries - 1) / onchain.WENMiningPageEntries
			if pages > maxPages {
				pages = maxPages
			}
			for pg := uint32(0); pg < pages; pg++ {
				if pAddr, pErr := onchain.WENMiningPagePDA(bind.ProgramID, rkAddr, pg); pErr == nil && pAddr != "" {
					addrs = append(addrs, pAddr)
				}
			}
		} else {
			for sid := uint8(0); sid < rk.ShardCount && len(addrs) < maxPages; sid++ {
				sh := shards[sid]
				if sh == nil || sh.Count == 0 {
					continue
				}
				pages := (sh.Count + onchain.WENMiningPageEntries - 1) / onchain.WENMiningPageEntries
				for pg := uint32(0); pg < pages && len(addrs) < maxPages; pg++ {
					if pAddr, pErr := onchain.WENMiningShardPagePDA(bind.ProgramID, rkAddr, sid, pg); pErr == nil && pAddr != "" {
						addrs = append(addrs, pAddr)
					}
				}
			}
		}
		out := cachedRevealedDepth{fetchedAt: nowInner}
		if len(addrs) > 0 {
			rCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			if raws, _, _, fErr := e.fetchAccounts(rCtx, c, "", addrs); fErr == nil {
				for _, raw := range raws {
					if len(raw) != onchain.WENMiningSpacePage {
						continue
					}
					pg, dErr := onchain.DecodeWENMiningPage(raw)
					if dErr != nil {
						continue
					}
					for _, row := range pg.Rows {
						if row.Selection != nil && *row.Selection < 5 && row.Amount > 0 {
							sol := float64(row.Amount) / 1e9
							out.crowdPool[*row.Selection] += sol
							out.totalRevealed += sol
							out.hasData = true
						}
					}
				}
			}
		}
		e.cacheMu.Lock()
		if e.revealedDepthCache == nil {
			e.revealedDepthCache = make(map[string]cachedRevealedDepth)
		}
		e.revealedDepthCache[key] = out
		e.cacheMu.Unlock()
		return out, nil
	})
	return res.crowdPool, res.totalRevealed, res.hasData
}

// readFreshRoundAndShards bypasses rpcCache and reads the latest Round + all RoundShard[0..ShardCount-1] accounts,
// folding expected shard PDAs into the same 1-credit getMultipleAccounts call whenever possible.
func (e *Engine) readFreshRoundAndShards(ctx context.Context, cluster, walletID, prog, ledger string, slot uint64) (*onchain.WENMiningRoundAccount, map[uint8]*onchain.WENMiningRoundShardAccount) {
	if e.fixture {
		return nil, nil
	}
	rkAddr, err := onchain.WENMiningRoundPDA(prog, ledger, slot)
	if err != nil {
		return nil, nil
	}
	c := normalizeCluster(cluster)
	expectedShards := uint8(1)
	e.cacheMu.RLock()
	if cached, ok := e.globalCache[c+":"+prog+":"+ledger]; ok && cached.data.Round != nil && cached.data.Round.Slot == slot && cached.data.Round.ShardCount > expectedShards {
		expectedShards = cached.data.Round.ShardCount
	}
	e.cacheMu.RUnlock()

	addrs := make([]string, 0, 1+int(expectedShards))
	addrs = append(addrs, rkAddr)
	prefetchedSIDs := make(map[uint8]bool, int(expectedShards))
	for sid := uint8(0); sid < expectedShards && len(addrs) < 100; sid++ {
		if shAddr, sErr := onchain.WENMiningShardPDA(prog, rkAddr, sid); sErr == nil && shAddr != "" {
			addrs = append(addrs, shAddr)
			prefetchedSIDs[sid] = true
		}
	}
	rCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	raws, _, _, fErr := e.fetchAccounts(rCtx, cluster, walletID, addrs)
	if fErr != nil || len(raws) == 0 || len(raws[0]) != onchain.WENMiningSpaceRound {
		return nil, nil
	}
	rk, dErr := onchain.DecodeWENMiningRound(raws[0])
	if dErr != nil {
		return nil, nil
	}
	if rk.ShardCount == 0 {
		return &rk, nil
	}
	shards := make(map[uint8]*onchain.WENMiningRoundShardAccount, int(rk.ShardCount))
	for _, raw := range raws[1:] {
		if len(raw) == onchain.WENMiningSpaceRoundShard {
			if sh, decErr := onchain.DecodeWENMiningRoundShard(raw); decErr == nil && sh.ShardID < rk.ShardCount {
				cp := sh
				shards[sh.ShardID] = &cp
			}
		}
	}
	var missingAddrs []string
	for sid := uint8(0); sid < rk.ShardCount; sid++ {
		if prefetchedSIDs[sid] {
			continue
		}
		if shAddr, sErr := onchain.WENMiningShardPDA(prog, rkAddr, sid); sErr == nil && shAddr != "" {
			missingAddrs = append(missingAddrs, shAddr)
		}
	}
	if len(missingAddrs) > 0 {
		if shRaws, _, _, shErr := e.fetchAccountsChunked(rCtx, cluster, walletID, missingAddrs); shErr == nil {
			for _, raw := range shRaws {
				if len(raw) == onchain.WENMiningSpaceRoundShard {
					if sh, decErr := onchain.DecodeWENMiningRoundShard(raw); decErr == nil {
						cp := sh
						shards[sh.ShardID] = &cp
					}
				}
			}
		}
	}
	return &rk, shards
}

func (e *Engine) CheckTaskWallet(ctx context.Context, cluster, id string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("missing mining wallet")
	}
	w := e.resolveMiningWallet(ctx, cluster, id)
	if w == nil || w.ID != id || w.Policy.Frozen || w.Policy.Draining {
		return fmt.Errorf("bound mining wallet unavailable on %s", cluster)
	}
	return nil
}
