package wenmining

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
)

const fcodStateCacheTTLSec = 60

type cachedFcodState struct {
	fetchedAt int64
	state     FcodStakingState
}

func defaultFcodPreviewPolicy() FcodStakingPolicy {
	return FcodStakingPolicy{
		LabSharePct:              95,
		FcodShareBaselinePct:     5,
		FcodShareTargetCeilingPc: 10,
		ExitFeeBps:               25,
		StreamDays:               7,
		TotalSupplyRemaining:     "700000000",
		BurnedSupply:             "300000000",
	}
}

func previewFcodStakingState(cluster string, nowSec int64, source string) FcodStakingState {
	return FcodStakingState{
		Cluster:      cluster,
		Mode:         "preview",
		Configured:   false,
		Paused:       false,
		Decimals:     9,
		ExitFeeBps:   25,
		ExchangeRate: 1.0,
		RateHistory:  []FcodRatePoint{},
		Buybacks:     []FcodBuybackEvent{},
		Policy:       defaultFcodPreviewPolicy(),
		Source:       source,
		ObservedAt:   nowSec,
	}
}

func (e *Engine) fcodStateEndpoints(cluster string) ([]string, bool) {
	if env := strings.TrimSpace(os.Getenv("FASED_FCOD_STATE_URL")); env != "" {
		return []string{env}, true
	}
	statsURLs, isCustom := e.protocolStatsEndpoints(cluster)
	out := make([]string, 0, len(statsURLs))
	for _, raw := range statsURLs {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u.Scheme == "" || u.Host == "" {
			continue
		}
		u.Path = "/__wen/fcod-staking/state"
		u.RawQuery = ""
		u.Fragment = ""
		out = append(out, u.String())
	}
	return out, isCustom
}

func computeFcodRemainingApyPct(streamRemFcod, effectiveAssetsFcod float64, streamEndTs, nowSec int64) float64 {
	if streamRemFcod <= 0 || effectiveAssetsFcod <= 0 || streamEndTs <= nowSec {
		return 0
	}
	remSec := float64(streamEndTs - nowSec)
	if remSec < 60 {
		remSec = 60
	}
	apy := (streamRemFcod / effectiveAssetsFcod) * (31_536_000.0 / remSec) * 100.0
	if math.IsNaN(apy) || math.IsInf(apy, 0) || apy < 0 {
		return 0
	}
	if apy > 5000 {
		apy = 5000
	}
	return math.Round(apy*100) / 100
}

// GetFcodStakingState reads live FCOD/xFCOD SPL Share Vault state from RPC when configured,
// falls back to the pinned WEN fcod-staking read API on Devnet when reachable, and returns
// an honest read-only preview payload when unconfigured (e.g. Mainnet pre-audit).
func (e *Engine) GetFcodStakingState(ctx context.Context, cluster, walletID string) (FcodStakingState, error) {
	c := normalizeCluster(cluster)
	nowSec := e.now().UTC().Unix()
	pub := strings.TrimSpace(e.resolveWalletPublicKey(ctx, walletID))
	cacheKey := c + ":" + pub

	e.cacheMu.RLock()
	cached, hasCache := e.fcodCache[cacheKey]
	e.cacheMu.RUnlock()
	if hasCache && nowSec >= cached.fetchedAt && nowSec-cached.fetchedAt < fcodStateCacheTTLSec {
		return cached.state, nil
	}

	if e.fixture {
		st := previewFcodStakingState(c, nowSec, "fixture")
		return st, nil
	}
	if !e.IsMiningEnabled() {
		return previewFcodStakingState(c, nowSec, "stopped"), nil
	}

	st, _ := e.fcodFlight.Do(cacheKey, func() (FcodStakingState, error) {
		e.cacheMu.RLock()
		c2, ok2 := e.fcodCache[cacheKey]
		e.cacheMu.RUnlock()
		tNow := e.now().UTC().Unix()
		if ok2 && tNow >= c2.fetchedAt && tNow-c2.fetchedAt < fcodStateCacheTTLSec {
			return c2.state, nil
		}

		// 1. Direct sovereign RPC read when manifest-pinned or operator-configured FCOD vault exists.
		chainNow := e.chainNowUnix()
		bind := e.resolveClusterBinding(ctx, c)
		if progID, fcodMint, _, ok := custody.EffectiveFcodStakingConfigFromManifest(c, bind.Manifest); ok {
			if st, err := e.readFcodVaultOnChain(ctx, c, walletID, pub, progID, fcodMint, chainNow); err == nil {
				e.cacheMu.Lock()
				if len(e.fcodCache) > 256 {
					clear(e.fcodCache)
				}
				e.fcodCache[cacheKey] = cachedFcodState{fetchedAt: tNow, state: st}
				e.cacheMu.Unlock()
				return st, nil
			}
		}

		// 2. Fallback read from pinned WEN fcod-staking state endpoint (if live on Devnet/custom).
		if st, ok := e.fetchRemoteFcodState(ctx, c, pub, chainNow); ok {
			e.cacheMu.Lock()
			if len(e.fcodCache) > 256 {
				clear(e.fcodCache)
			}
			e.fcodCache[cacheKey] = cachedFcodState{fetchedAt: tNow, state: st}
			e.cacheMu.Unlock()
			return st, nil
		}

		// 3. Honest read-only preview fallback (no synthetic fake rate history).
		st := previewFcodStakingState(c, chainNow, "preview")
		e.cacheMu.Lock()
		if len(e.fcodCache) > 256 {
			clear(e.fcodCache)
		}
		e.fcodCache[cacheKey] = cachedFcodState{fetchedAt: tNow, state: st}
		e.cacheMu.Unlock()
		return st, nil
	})
	return st, nil
}

func (e *Engine) readFcodVaultOnChain(ctx context.Context, cluster, walletID, pub, progID, fcodMint string, nowSec int64) (FcodStakingState, error) {
	pdas, err := onchain.DeriveFcodVaultPDAs(progID, fcodMint)
	if err != nil {
		return FcodStakingState{}, err
	}
	addrs := []string{pdas.VaultState, pdas.XfcodMint}
	userFcodIdx, userXfcodIdx := -1, -1
	if pub != "" {
		if fAta, err := onchain.WENMiningAssociatedTokenAddress(pub, fcodMint); err == nil {
			userFcodIdx = len(addrs)
			addrs = append(addrs, fAta)
		}
		if xAta, err := onchain.WENMiningAssociatedTokenAddress(pub, pdas.XfcodMint); err == nil {
			userXfcodIdx = len(addrs)
			addrs = append(addrs, xAta)
		}
	}
	raws, _, src, err := e.fetchAccounts(ctx, cluster, walletID, addrs)
	if err != nil || len(raws) < 2 || len(raws[0]) != onchain.FcodVaultSpace || len(raws[1]) < 82 {
		return FcodStakingState{}, errors.New("fcod vault account unavailable")
	}
	vs, err := onchain.DecodeFcodVaultState(raws[0])
	if err != nil {
		return FcodStakingState{}, err
	}
	xfcodSupplyAtoms := binary.LittleEndian.Uint64(raws[1][36:44])
	dec := vs.Decimals
	if dec == 0 {
		dec = raws[1][44]
	}
	if dec == 0 || dec > 12 {
		dec = 9
	}
	scale := math.Pow10(int(dec))
	proj := onchain.ProjectFcodVaultAt(vs, xfcodSupplyAtoms, nowSec)

	var walletFcod, walletXfcod float64
	var walletFcodAtoms, walletXfcodAtoms uint64
	if userFcodIdx >= 0 && userFcodIdx < len(raws) && len(raws[userFcodIdx]) >= 165 {
		walletFcodAtoms = binary.LittleEndian.Uint64(raws[userFcodIdx][64:72])
		walletFcod = float64(walletFcodAtoms) / scale
	}
	if userXfcodIdx >= 0 && userXfcodIdx < len(raws) && len(raws[userXfcodIdx]) >= 165 {
		walletXfcodAtoms = binary.LittleEndian.Uint64(raws[userXfcodIdx][64:72])
		walletXfcod = float64(walletXfcodAtoms) / scale
	}
	supplyHuman := float64(xfcodSupplyAtoms) / scale
	totalSharesHuman := float64(proj.TotalShares) / scale
	if totalSharesHuman <= 0 {
		totalSharesHuman = supplyHuman
	}
	sharePct := 0.0
	if totalSharesHuman > 0 && walletXfcod > 0 {
		sharePct = (walletXfcod / totalSharesHuman) * 100.0
	}
	walletPosFcod := walletXfcod * proj.ExchangeRate
	if walletXfcodAtoms > 0 && proj.TotalShares > 0 {
		grossAtoms, _, _ := onchain.QuoteFcodRedeemInstant(walletXfcodAtoms, proj.EffectiveAssetsFcod, proj.TotalShares, vs.ExitFeeBps)
		walletPosFcod = float64(grossAtoms) / scale
	}
	pendingHashHex := ""
	var zeroHash [32]byte
	if vs.PendingActionHash != zeroHash {
		pendingHashHex = hex.EncodeToString(vs.PendingActionHash[:])
	}
	pol := defaultFcodPreviewPolicy()
	pol.ExitFeeBps = vs.ExitFeeBps
	if vs.StreamDurationSecs >= 86400 {
		pol.StreamDays = max(1, int(math.Round(float64(vs.StreamDurationSecs)/86400.0)))
	}
	buybacks, totalBuybackSol, totalBuybackFcod := e.readFcodBuybacksOnChain(ctx, cluster, walletID, progID, pdas.VaultState, vs.EpochCount)
	return FcodStakingState{
		Cluster:               cluster,
		Mode:                  "live",
		Configured:            true,
		Paused:                vs.Paused,
		ProgramID:             progID,
		FcodMint:              vs.FcodMint,
		XfcodMint:             vs.XfcodMint,
		VaultAddress:          pdas.VaultState,
		VaultFcodATA:          vs.FcodVault,
		Decimals:              dec,
		ExitFeeBps:            vs.ExitFeeBps,
		ExchangeRate:          proj.ExchangeRate,
		EffectiveAssetsFcod:   float64(proj.EffectiveAssetsFcod) / scale,
		EffectiveAssetsAtoms:  strconv.FormatUint(proj.EffectiveAssetsFcod, 10),
		StreamRemainingFcod:   float64(proj.StreamRemainingFcod) / scale,
		StreamRemainingAtoms:  strconv.FormatUint(proj.StreamRemainingFcod, 10),
		StreamEndTs:           vs.StreamEndTs,
		StreamDurationSecs:    vs.StreamDurationSecs,
		XfcodSupply:           supplyHuman,
		TotalShares:           totalSharesHuman,
		TotalSharesAtoms:      strconv.FormatUint(proj.TotalShares, 10),
		PendingActionHash:     pendingHashHex,
		PendingActionEta:      vs.PendingActionEta,
		TotalRewardsFunded:    float64(vs.TotalRewardsFunded) / scale,
		TotalExitFeesRetained: float64(vs.TotalExitFeesRetained) / scale,
		EpochCount:            vs.EpochCount,
		AnnualizedApyPct:      proj.AnnualizedApyPct,
		WalletFcodBalance:     walletFcod,
		WalletFcodAtoms:       strconv.FormatUint(walletFcodAtoms, 10),
		WalletXfcodBalance:    walletXfcod,
		WalletXfcodAtoms:      strconv.FormatUint(walletXfcodAtoms, 10),
		WalletPositionFcod:    walletPosFcod,
		WalletSharePct:        sharePct,
		RateHistory:           []FcodRatePoint{{Ts: nowSec, Rate: proj.ExchangeRate}},
		Buybacks:              buybacks,
		TotalBuybackSol:       totalBuybackSol,
		TotalBuybackFcod:      totalBuybackFcod,
		Policy:                pol,
		Source:                "rpc:" + src,
		ObservedAt:            nowSec,
	}, nil
}

func (e *Engine) persistFcodVerifiedBuyback(ctx context.Context, cluster, progID, sig string, verified bool) {
	sigKey := cluster + ":" + progID + ":" + sig
	e.cacheMu.Lock()
	if e.fcodVerifiedBuybacks == nil {
		e.fcodVerifiedBuybacks = make(map[string]bool)
	} else if len(e.fcodVerifiedBuybacks) > 2048 {
		clear(e.fcodVerifiedBuybacks)
	}
	e.fcodVerifiedBuybacks[sigKey] = verified
	e.cacheMu.Unlock()
	if e.db != nil {
		vInt := 0
		if verified {
			vInt = 1
		}
		_, _ = e.db.ExecContext(ctx, `
INSERT INTO fcod_verified_buybacks (cluster, program_id, tx_signature, verified, updated_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT(cluster, program_id, tx_signature) DO UPDATE SET
	verified = excluded.verified,
	updated_at = excluded.updated_at`,
			cluster, progID, sig, vInt, e.now().UTC().Unix(),
		)
	}
}

func (e *Engine) verifyFcodFundRewardsTx(ctx context.Context, cluster, progID, vaultStateAddr, sig string) bool {
	c := normalizeCluster(cluster)
	sigKey := c + ":" + progID + ":" + sig
	e.cacheMu.RLock()
	if verified, ok := e.fcodVerifiedBuybacks[sigKey]; ok {
		e.cacheMu.RUnlock()
		return verified
	}
	e.cacheMu.RUnlock()
	if e.db != nil {
		var vInt int
		if err := e.db.QueryRowContext(ctx, `
SELECT verified FROM fcod_verified_buybacks
WHERE cluster = ? AND program_id = ? AND tx_signature = ?`, c, progID, sig).Scan(&vInt); err == nil {
			verified := vInt == 1
			e.cacheMu.Lock()
			if e.fcodVerifiedBuybacks == nil {
				e.fcodVerifiedBuybacks = make(map[string]bool)
			} else if len(e.fcodVerifiedBuybacks) > 2048 {
				clear(e.fcodVerifiedBuybacks)
			}
			e.fcodVerifiedBuybacks[sigKey] = verified
			e.cacheMu.Unlock()
			return verified
		}
	}

	raw, err := e.callSolanaRPCForCluster(ctx, c, "getTransaction", []any{
		sig,
		map[string]any{"encoding": "jsonParsed", "maxSupportedTransactionVersion": 0, "commitment": "confirmed"},
	})
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		return false
	}
	type parsedIx struct {
		ProgramID string   `json:"programId"`
		Accounts  []string `json:"accounts"`
		Data      string   `json:"data"`
	}
	var txRes struct {
		Transaction struct {
			Message struct {
				Instructions []parsedIx `json:"instructions"`
			} `json:"message"`
		} `json:"transaction"`
		Meta *struct {
			Err               json.RawMessage `json:"err"`
			InnerInstructions []struct {
				Instructions []parsedIx `json:"instructions"`
			} `json:"innerInstructions"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(raw, &txRes); err != nil {
		return false
	}
	if txRes.Meta != nil {
		errTrim := strings.TrimSpace(string(txRes.Meta.Err))
		if errTrim != "" && errTrim != "null" {
			e.persistFcodVerifiedBuyback(ctx, c, progID, sig, false)
			return false
		}
	}

	isFundRewards := func(ix parsedIx) bool {
		if strings.TrimSpace(ix.ProgramID) != progID {
			return false
		}
		if len(ix.Accounts) < 2 || !slices.Contains(ix.Accounts, vaultStateAddr) {
			return false
		}
		rawData, dErr := onchain.DecodeBase58(strings.TrimSpace(ix.Data))
		if dErr != nil || len(rawData) < 9 || rawData[0] != onchain.FcodIxFundRewards {
			return false
		}
		return binary.LittleEndian.Uint64(rawData[1:9]) > 0
	}

	verified := false
	for _, ix := range txRes.Transaction.Message.Instructions {
		if isFundRewards(ix) {
			verified = true
			break
		}
	}
	if !verified && txRes.Meta != nil {
		for _, inner := range txRes.Meta.InnerInstructions {
			for _, ix := range inner.Instructions {
				if isFundRewards(ix) {
					verified = true
					break
				}
			}
			if verified {
				break
			}
		}
	}

	e.persistFcodVerifiedBuyback(ctx, c, progID, sig, verified)
	return verified
}

func isFcodBuybackCacheFresh(hit cachedFcodBuybacks, epochCount uint64, nowSec int64) bool {
	if nowSec < hit.fetchedAt {
		return false
	}
	if hit.isError {
		return nowSec-hit.fetchedAt < fcodBuybackErrorTTLSec
	}
	if hit.hasEpoch {
		return hit.epochCount == epochCount && nowSec-hit.fetchedAt < fcodBuybackFallbackTTLSec
	}
	return nowSec-hit.fetchedAt < fcodBuybackCacheTTLSec
}

func (e *Engine) readFcodBuybacksOnChain(ctx context.Context, cluster, walletID, progID, vaultStateAddr string, epochCount uint64) ([]FcodBuybackEvent, float64, float64) {
	if strings.TrimSpace(vaultStateAddr) == "" || e.fixture {
		return []FcodBuybackEvent{}, 0, 0
	}
	c := normalizeCluster(cluster)
	cacheKey := c + ":" + progID + ":" + vaultStateAddr
	nowSec := e.now().UTC().Unix()
	e.cacheMu.RLock()
	if hit, ok := e.fcodBuybackCache[cacheKey]; ok && isFcodBuybackCacheFresh(hit, epochCount, nowSec) {
		e.cacheMu.RUnlock()
		return append([]FcodBuybackEvent(nil), hit.events...), hit.totalBuybackSol, hit.totalBuybackFcod
	}
	e.cacheMu.RUnlock()

	res, _ := e.fcodBuybackFlight.Do(cacheKey, func() (cachedFcodBuybacks, error) {
		nowInner := e.now().UTC().Unix()
		e.cacheMu.RLock()
		if hit, ok := e.fcodBuybackCache[cacheKey]; ok && isFcodBuybackCacheFresh(hit, epochCount, nowInner) {
			e.cacheMu.RUnlock()
			return hit, nil
		}
		e.cacheMu.RUnlock()

		var sigs []custody.SolanaSignatureSummary
		if e.custody != nil {
			if proxySigs, cErr := e.custody.ReadWalletAddressSignaturesRPC(custody.WithMiningRPC(ctx, e.miningRPCGate), walletID, c, vaultStateAddr, 25); cErr == nil {
				sigs = proxySigs
			}
		}
		if sigs == nil {
			raw, err := e.callSolanaRPCForCluster(ctx, c, "getSignaturesForAddress", []any{
				vaultStateAddr,
				map[string]any{"limit": 25, "commitment": "confirmed"},
			})
			cacheErr := func() cachedFcodBuybacks {
				e.cacheMu.Lock()
				defer e.cacheMu.Unlock()
				if e.fcodBuybackCache == nil {
					e.fcodBuybackCache = make(map[string]cachedFcodBuybacks)
				}
				out := cachedFcodBuybacks{fetchedAt: nowInner, isError: true, events: []FcodBuybackEvent{}}
				if prev, ok := e.fcodBuybackCache[cacheKey]; ok && len(prev.events) > 0 {
					out.events = prev.events
					out.totalBuybackSol = prev.totalBuybackSol
					out.totalBuybackFcod = prev.totalBuybackFcod
				}
				e.fcodBuybackCache[cacheKey] = out
				return out
			}
			if err != nil {
				return cacheErr(), nil
			}
			var rawItems []struct {
				Signature string          `json:"signature"`
				BlockTime *int64          `json:"blockTime"`
				Err       json.RawMessage `json:"err"`
				Memo      string          `json:"memo"`
			}
			if err := json.Unmarshal(raw, &rawItems); err != nil {
				return cacheErr(), nil
			}
			for _, item := range rawItems {
				errStr := ""
				if te := strings.TrimSpace(string(item.Err)); te != "" && te != "null" {
					errStr = te
				}
				sigs = append(sigs, custody.SolanaSignatureSummary{
					Signature: item.Signature,
					BlockTime: item.BlockTime,
					Err:       errStr,
					Memo:      item.Memo,
				})
			}
		}
		if len(sigs) == 0 {
			out := cachedFcodBuybacks{fetchedAt: nowInner, epochCount: epochCount, hasEpoch: true, events: []FcodBuybackEvent{}}
			e.cacheMu.Lock()
			if e.fcodBuybackCache == nil {
				e.fcodBuybackCache = make(map[string]cachedFcodBuybacks)
			}
			e.fcodBuybackCache[cacheKey] = out
			e.cacheMu.Unlock()
			return out, nil
		}
		events := make([]FcodBuybackEvent, 0, len(sigs))
		seenEpoch := make(map[uint64]bool)
		var totalSol, totalFcod float64
		for _, s := range sigs {
			if s.Err != "" || strings.TrimSpace(s.Signature) == "" || strings.TrimSpace(s.Memo) == "" {
				continue
			}
			var memoParsed *onchain.FcodBuybackMemo
			if m, ok := onchain.ParseFcodBuybackMemo(s.Memo); ok {
				memoParsed = m
			} else if strings.Contains(s.Memo, ";") {
				for _, part := range strings.Split(s.Memo, ";") {
					if m, ok := onchain.ParseFcodBuybackMemo(part); ok {
						memoParsed = m
						break
					}
				}
			}
			if memoParsed == nil {
				continue
			}
			if memoParsed.Epoch > 0 && seenEpoch[memoParsed.Epoch] {
				continue
			}
			// Security guard: verify on-chain FundRewards (tag 3) instruction targeting vaultStateAddr
			// so third-party spoofed Memo transfers touching vaultStateAddr can never forge buyback telemetry.
			if !e.verifyFcodFundRewardsTx(ctx, c, progID, vaultStateAddr, s.Signature) {
				continue
			}
			if memoParsed.Epoch > 0 {
				seenEpoch[memoParsed.Epoch] = true
			}
			var solSpent, fcodBought, netLabSol float64
			if memoParsed.BuybackSol != nil {
				solSpent = *memoParsed.BuybackSol
			} else if memoParsed.NetSol != nil {
				solSpent = *memoParsed.NetSol
			}
			if memoParsed.NetSol != nil {
				netLabSol = *memoParsed.NetSol
			}
			if memoParsed.FcodStreamed != nil {
				fcodBought = *memoParsed.FcodStreamed
			}
			var bt int64
			if s.BlockTime != nil && *s.BlockTime > 0 {
				bt = *s.BlockTime
			}
			events = append(events, FcodBuybackEvent{
				Signature:  s.Signature,
				BlockTime:  bt,
				SolSpent:   solSpent,
				FcodBought: fcodBought,
				Epoch:      memoParsed.Epoch,
				Period:     memoParsed.Period,
				NetLabSol:  netLabSol,
				Source:     "rpc-memo",
			})
			totalSol += solSpent
			totalFcod += fcodBought
		}
		out := cachedFcodBuybacks{
			fetchedAt:        nowInner,
			epochCount:       epochCount,
			hasEpoch:         true,
			events:           events,
			totalBuybackSol:  totalSol,
			totalBuybackFcod: totalFcod,
		}
		e.cacheMu.Lock()
		if e.fcodBuybackCache == nil {
			e.fcodBuybackCache = make(map[string]cachedFcodBuybacks)
		}
		e.fcodBuybackCache[cacheKey] = out
		e.cacheMu.Unlock()
		return out, nil
	})
	return append([]FcodBuybackEvent(nil), res.events...), res.totalBuybackSol, res.totalBuybackFcod
}

func (e *Engine) fetchRemoteFcodState(ctx context.Context, cluster, pub string, nowSec int64) (FcodStakingState, bool) {
	urls, isCustom := e.fcodStateEndpoints(cluster)
	cli := e.indexerHTTPClient(isCustom)
	for _, rawURL := range urls {
		clean := strings.TrimSpace(rawURL)
		if clean == "" {
			continue
		}
		if pub != "" {
			if u, err := url.Parse(clean); err == nil {
				q := u.Query()
				q.Set("owner", pub)
				u.RawQuery = q.Encode()
				clean = u.String()
			}
		}
		if !isCustom {
			if _, err := netguard.ValidatePublicHTTPURL(clean, false); err != nil {
				continue
			}
		}
		rCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		req, err := http.NewRequestWithContext(rCtx, http.MethodGet, clean, nil)
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("Accept", "application/json")
		resp, err := cli.Do(req)
		if err != nil {
			cancel()
			continue
		}
		body, rErr := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		_ = resp.Body.Close()
		cancel()
		if rErr != nil || resp.StatusCode != http.StatusOK {
			continue
		}
		var payload struct {
			Mode       string `json:"mode"`
			Configured bool   `json:"configured"`
			ProgramID  string `json:"programId"`
			FcodMint   string `json:"fcodMint"`
			XfcodMint  string `json:"xfcodMint"`
			VaultState string `json:"vaultState"`
			FcodVault  string `json:"fcodVault"`
			Vault      *struct {
				Paused                bool    `json:"paused"`
				Decimals              uint8   `json:"decimals"`
				ExitFeeBps            uint16  `json:"exitFeeBps"`
				ExchangeRate          float64 `json:"exchangeRate"`
				EffectiveAssetsFcod   string  `json:"effectiveAssetsFcod"`
				StreamRemainingFcod   string  `json:"streamRemainingFcod"`
				StreamEndTs           int64   `json:"streamEndTs"`
				StreamDurationSecs    int64   `json:"streamDurationSecs"`
				XfcodSupply           string  `json:"xfcodSupply"`
				TotalShares           string  `json:"totalShares"`
				PendingActionHash     string  `json:"pendingActionHash"`
				PendingActionEta      int64   `json:"pendingActionEta"`
				TotalRewardsFunded    string  `json:"totalRewardsFunded"`
				TotalExitFeesRetained string  `json:"totalExitFeesRetained"`
				EpochCount            string  `json:"epochCount"`
			} `json:"vault"`
			Projection *struct {
				ExchangeRate        float64 `json:"exchangeRate"`
				EffectiveAssetsFcod string  `json:"effectiveAssetsFcod"`
				StreamRemainingFcod string  `json:"streamRemainingFcod"`
				XfcodSupply         string  `json:"xfcodSupply"`
				TotalShares         string  `json:"totalShares"`
				AnnualizedApyPct    float64 `json:"annualizedApyPct"`
			} `json:"projection"`
			WalletBalances *struct {
				FcodAtoms  string `json:"fcodAtoms"`
				XfcodAtoms string `json:"xfcodAtoms"`
			} `json:"walletBalances"`
			User *struct {
				FcodBalance  string `json:"fcodBalance"`
				XfcodBalance string `json:"xfcodBalance"`
			} `json:"user"`
			RateHistory []struct {
				Ts   int64   `json:"ts"`
				Rate float64 `json:"rate"`
			} `json:"rateHistory"`
			RecentBuybacks []struct {
				Signature    string  `json:"signature"`
				BlockTime    int64   `json:"blockTime"`
				BuybackSol   float64 `json:"buybackSol"`
				FcodStreamed float64 `json:"fcodStreamed"`
				SolSpent     float64 `json:"solSpent"`
				FcodBought   float64 `json:"fcodBought"`
				NetSol       float64 `json:"netSol"`
				NetLabSol    float64 `json:"netLabSol"`
				Period       string  `json:"period"`
				Epoch        uint64  `json:"epoch"`
				Source       string  `json:"source"`
			} `json:"recentBuybacks"`
			Buybacks []struct {
				Signature  string  `json:"signature"`
				BlockTime  int64   `json:"blockTime"`
				SolSpent   float64 `json:"solSpent"`
				FcodBought float64 `json:"fcodBought"`
				NetSol     float64 `json:"netSol"`
				NetLabSol  float64 `json:"netLabSol"`
				Period     string  `json:"period"`
				Epoch      uint64  `json:"epoch"`
				Source     string  `json:"source"`
			} `json:"buybacks"`
			Policy *struct {
				StreamDays int `json:"streamDays"`
			} `json:"policy"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			continue
		}
		if (payload.Mode != "live" && payload.Mode != "devnet-live") || payload.Vault == nil {
			return previewFcodStakingState(cluster, nowSec, "remote-preview"), true
		}
		dec := payload.Vault.Decimals
		if dec == 0 || dec > 12 {
			dec = 9
		}
		scale := math.Pow10(int(dec))
		effAssetsRaw := strings.TrimSpace(payload.Vault.EffectiveAssetsFcod)
		streamRemRaw := strings.TrimSpace(payload.Vault.StreamRemainingFcod)
		supplyRaw := strings.TrimSpace(payload.Vault.XfcodSupply)
		totalSharesRaw := strings.TrimSpace(payload.Vault.TotalShares)
		rate := payload.Vault.ExchangeRate
		var projApy float64
		if payload.Projection != nil {
			if s := strings.TrimSpace(payload.Projection.EffectiveAssetsFcod); s != "" {
				effAssetsRaw = s
			}
			if s := strings.TrimSpace(payload.Projection.StreamRemainingFcod); s != "" {
				streamRemRaw = s
			}
			if s := strings.TrimSpace(payload.Projection.XfcodSupply); s != "" {
				supplyRaw = s
			}
			if s := strings.TrimSpace(payload.Projection.TotalShares); s != "" {
				totalSharesRaw = s
			}
			if payload.Projection.ExchangeRate > 0 {
				rate = payload.Projection.ExchangeRate
			}
			if payload.Projection.AnnualizedApyPct > 0 {
				projApy = payload.Projection.AnnualizedApyPct
			}
		}
		effAssets := parseAtomsFloat(effAssetsRaw, scale)
		streamRem := parseAtomsFloat(streamRemRaw, scale)
		supply := parseAtomsFloat(supplyRaw, scale)
		totalShares := parseAtomsFloat(totalSharesRaw, scale)
		if totalShares <= 0 {
			totalShares = supply
			totalSharesRaw = supplyRaw
		}
		if rate <= 0 {
			rate = 1.0
		}
		var userFcod, userXfcod float64
		var userFcodAtomsStr, userXfcodAtomsStr string
		if payload.WalletBalances != nil {
			userFcodAtomsStr = strings.TrimSpace(payload.WalletBalances.FcodAtoms)
			userXfcodAtomsStr = strings.TrimSpace(payload.WalletBalances.XfcodAtoms)
			userFcod = parseAtomsFloat(userFcodAtomsStr, scale)
			userXfcod = parseAtomsFloat(userXfcodAtomsStr, scale)
		} else if payload.User != nil {
			userFcodAtomsStr = strings.TrimSpace(payload.User.FcodBalance)
			userXfcodAtomsStr = strings.TrimSpace(payload.User.XfcodBalance)
			userFcod = parseAtomsFloat(userFcodAtomsStr, scale)
			userXfcod = parseAtomsFloat(userXfcodAtomsStr, scale)
		}
		sharePct := 0.0
		if totalShares > 0 && userXfcod > 0 {
			sharePct = (userXfcod / totalShares) * 100.0
		}
		epochCount, _ := strconv.ParseUint(strings.TrimSpace(payload.Vault.EpochCount), 10, 64)
		hist := make([]FcodRatePoint, 0, len(payload.RateHistory))
		for _, pt := range payload.RateHistory {
			if pt.Ts > 0 && pt.Rate > 0 {
				hist = append(hist, FcodRatePoint{Ts: pt.Ts, Rate: pt.Rate})
			}
		}
		buybacks := make([]FcodBuybackEvent, 0, len(payload.RecentBuybacks)+len(payload.Buybacks))
		var totalSol, totalFcod float64
		if len(payload.RecentBuybacks) > 0 {
			for _, bb := range payload.RecentBuybacks {
				sol := bb.BuybackSol
				if sol == 0 {
					sol = bb.SolSpent
				}
				fcodAmt := bb.FcodStreamed
				if fcodAmt == 0 {
					fcodAmt = bb.FcodBought
				}
				netLab := bb.NetLabSol
				if netLab == 0 {
					netLab = bb.NetSol
				}
				buybacks = append(buybacks, FcodBuybackEvent{
					Signature:  bb.Signature,
					BlockTime:  bb.BlockTime,
					SolSpent:   sol,
					FcodBought: fcodAmt,
					Epoch:      bb.Epoch,
					Period:     strings.TrimSpace(bb.Period),
					NetLabSol:  netLab,
					Source:     bb.Source,
				})
				totalSol += sol
				totalFcod += fcodAmt
			}
		} else {
			for _, bb := range payload.Buybacks {
				netLab := bb.NetLabSol
				if netLab == 0 {
					netLab = bb.NetSol
				}
				buybacks = append(buybacks, FcodBuybackEvent{
					Signature:  bb.Signature,
					BlockTime:  bb.BlockTime,
					SolSpent:   bb.SolSpent,
					FcodBought: bb.FcodBought,
					Epoch:      bb.Epoch,
					Period:     strings.TrimSpace(bb.Period),
					NetLabSol:  netLab,
					Source:     bb.Source,
				})
				totalSol += bb.SolSpent
				totalFcod += bb.FcodBought
			}
		}
		pol := defaultFcodPreviewPolicy()
		pol.ExitFeeBps = payload.Vault.ExitFeeBps
		if payload.Policy != nil && payload.Policy.StreamDays > 0 {
			pol.StreamDays = payload.Policy.StreamDays
		} else if payload.Vault.StreamDurationSecs >= 86400 {
			pol.StreamDays = max(1, int(math.Round(float64(payload.Vault.StreamDurationSecs)/86400.0)))
		}
		apy := projApy
		if apy <= 0 {
			apy = computeFcodRemainingApyPct(streamRem, effAssets, payload.Vault.StreamEndTs, nowSec)
		}
		bind := e.resolveClusterBinding(ctx, cluster)
		_, _, _, localConfigured := custody.EffectiveFcodStakingConfigFromManifest(cluster, bind.Manifest)
		return FcodStakingState{
			Cluster:               cluster,
			Mode:                  "live",
			Configured:            localConfigured,
			Paused:                payload.Vault.Paused,
			ProgramID:             payload.ProgramID,
			FcodMint:              payload.FcodMint,
			XfcodMint:             payload.XfcodMint,
			VaultAddress:          payload.VaultState,
			VaultFcodATA:          payload.FcodVault,
			Decimals:              dec,
			ExitFeeBps:            payload.Vault.ExitFeeBps,
			ExchangeRate:          rate,
			EffectiveAssetsFcod:   effAssets,
			EffectiveAssetsAtoms:  effAssetsRaw,
			StreamRemainingFcod:   streamRem,
			StreamRemainingAtoms:  streamRemRaw,
			StreamEndTs:           payload.Vault.StreamEndTs,
			StreamDurationSecs:    payload.Vault.StreamDurationSecs,
			XfcodSupply:           supply,
			TotalShares:           totalShares,
			TotalSharesAtoms:      totalSharesRaw,
			PendingActionHash:     strings.TrimSpace(payload.Vault.PendingActionHash),
			PendingActionEta:      payload.Vault.PendingActionEta,
			TotalRewardsFunded:    parseAtomsFloat(payload.Vault.TotalRewardsFunded, scale),
			TotalExitFeesRetained: parseAtomsFloat(payload.Vault.TotalExitFeesRetained, scale),
			EpochCount:            epochCount,
			AnnualizedApyPct:      apy,
			WalletFcodBalance:     userFcod,
			WalletFcodAtoms:       userFcodAtomsStr,
			WalletXfcodBalance:    userXfcod,
			WalletXfcodAtoms:      userXfcodAtomsStr,
			WalletPositionFcod:    userXfcod * rate,
			WalletSharePct:        sharePct,
			RateHistory:           hist,
			Buybacks:              buybacks,
			TotalBuybackSol:       totalSol,
			TotalBuybackFcod:      totalFcod,
			Policy:                pol,
			Source:                "remote",
			ObservedAt:            nowSec,
		}, true
	}
	return FcodStakingState{}, false
}

// SubmitFcodStakeAction prepares and executes a live FCOD Deposit or instant xFCOD Redeem
// via fased-signer when the FCOD vault is explicitly configured for the active cluster.
func (e *Engine) SubmitFcodStakeAction(ctx context.Context, action string, req FcodStakeActionRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	bind := e.resolveClusterBinding(ctx, c)
	progID, fcodMint, _, ok := custody.EffectiveFcodStakingConfigFromManifest(c, bind.Manifest)
	if !ok {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: FCOD staking vault is in read-only preview mode on %s", custody.ErrPolicyDenied, c)
	}
	var op, entryKind string
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "deposit":
		op = custody.MiningOpFcodDeposit
		entryKind = "fcod_deposit"
	case "redeem":
		op = custody.MiningOpFcodRedeem
		entryKind = "fcod_redeem"
	default:
		return custody.WalletReview{}, nil, errors.New("unsupported FCOD staking action")
	}
	if strings.TrimSpace(req.ReviewID) != "" {
		rev, err := e.custody.GetReview(ctx, req.WalletID, strings.TrimSpace(req.ReviewID))
		if err != nil {
			return custody.WalletReview{}, nil, err
		}
		if req.DryRunPreview {
			return rev, nil, nil
		}
		entry, execErr := e.executeNativeReview(ctx, req.WalletID, rev.ID, "owner")
		if execErr != nil {
			return rev, nil, execErr
		}
		amtRecord := req.Amount
		if amtRecord <= 0 {
			amtRecord = float64(req.Amount)
		}
		e.recordEntry(ctx, req.WalletID, c, 0, 0, 0, 0, 0, false, false, entryKind, nil, "", 0, amtRecord, 0, "", entry.TxSignature, entry.State)
		e.advanceClusterSlotFloorFromObserved(c)
		e.invalidateFcodCache()
		e.publish(MiningEvent{Event: "stake.updated", Cluster: c})
		return rev, &entry, nil
	}

	rawAtoms := strings.TrimSpace(req.AmountAtoms)
	if rawAtoms == "" && (req.Amount <= 0 || math.IsNaN(req.Amount) || math.IsInf(req.Amount, 0)) {
		return custody.WalletReview{}, nil, errors.New("amount must be > 0")
	}
	st, _ := e.GetFcodStakingState(ctx, c, req.WalletID)
	// On-chain fcode-staking intentionally allows RedeemInstant even when state.paused is set.
	if st.Paused && op == custody.MiningOpFcodDeposit {
		return custody.WalletReview{}, nil, errors.New("FCOD staking vault is currently paused")
	}
	dec := st.Decimals
	if dec == 0 || dec > 12 {
		dec = 9
	}
	scale := math.Pow10(int(dec))
	var amtAtoms uint64
	if rawAtoms != "" {
		parsedAtoms, pErr := strconv.ParseUint(rawAtoms, 10, 64)
		if pErr != nil || parsedAtoms == 0 {
			return custody.WalletReview{}, nil, errors.New("amountAtoms must be a positive base-10 integer")
		}
		amtAtoms = parsedAtoms
	} else {
		amtAtoms = uint64(math.Round(req.Amount * scale))
	}
	if amtAtoms == 0 {
		return custody.WalletReview{}, nil, errors.New("amount below minimum atomic unit")
	}
	amtHuman := req.Amount
	if amtHuman <= 0 || math.IsNaN(amtHuman) || math.IsInf(amtHuman, 0) {
		amtHuman = float64(amtAtoms) / scale
	}
	if op == custody.MiningOpFcodDeposit {
		minDepositAtoms := uint64(math.Round(scale))
		if amtAtoms < minDepositAtoms {
			return custody.WalletReview{}, nil, errors.New("minimum FCOD deposit is 1 FCOD")
		}
	}
	minOutAtoms := uint64(1)
	if req.MinOut > 0 {
		minOutAtoms = uint64(math.Floor(req.MinOut * scale))
	} else {
		slipBps := req.SlippageBps
		if slipBps == 0 || slipBps > 5000 {
			slipBps = 50 // 0.50% default slippage guard
		}
		effAssetsAtoms, effParsedErr := strconv.ParseUint(strings.TrimSpace(st.EffectiveAssetsAtoms), 10, 64)
		if effParsedErr != nil {
			effAssetsAtoms = uint64(math.Round(max(0, st.EffectiveAssetsFcod) * scale))
		}
		totalSharesAtoms, shParsedErr := strconv.ParseUint(strings.TrimSpace(st.TotalSharesAtoms), 10, 64)
		if shParsedErr != nil {
			totalSharesHuman := st.TotalShares
			if totalSharesHuman <= 0 {
				totalSharesHuman = st.XfcodSupply
			}
			totalSharesAtoms = uint64(math.Round(max(0, totalSharesHuman) * scale))
		}
		var expectedAtoms uint64
		if effAssetsAtoms > 0 || totalSharesAtoms > 0 || st.ExchangeRate == 1.0 || st.ExchangeRate <= 0 {
			if op == custody.MiningOpFcodDeposit {
				expectedAtoms = onchain.QuoteFcodDepositShares(amtAtoms, effAssetsAtoms, totalSharesAtoms)
			} else {
				_, _, expectedAtoms = onchain.QuoteFcodRedeemInstant(amtAtoms, effAssetsAtoms, totalSharesAtoms, st.ExitFeeBps)
			}
			minOutAtoms = expectedAtoms * uint64(10_000-slipBps) / 10_000
		} else {
			rate := st.ExchangeRate
			var expected float64
			if op == custody.MiningOpFcodDeposit {
				expected = amtHuman / rate
			} else {
				exitFee := float64(st.ExitFeeBps) / 10000.0
				expected = amtHuman * rate * (1.0 - exitFee)
			}
			minOutAtoms = uint64(math.Floor(expected * (1.0 - float64(slipBps)/10000.0) * scale))
		}
	}
	if minOutAtoms == 0 {
		minOutAtoms = 1
	}

	rev, err := e.custody.PrepareReview(custody.WithMiningRPC(ctx, e.miningRPCGate), custody.PrepareReviewRequest{
		WalletID:  req.WalletID,
		Operation: op,
		WENMining: &custody.WENMiningRequest{
			Cluster:         c,
			FcodProgramID:   progID,
			FcodMint:        fcodMint,
			FcodAmountAtoms: amtAtoms,
			FcodMinOutAtoms: minOutAtoms,
			CreateATA:       true,
		},
	})
	if err != nil {
		return custody.WalletReview{}, nil, err
	}
	if req.DryRunPreview {
		return rev, nil, nil
	}
	entry, err := e.executeNativeReview(ctx, req.WalletID, rev.ID, "owner")
	if err != nil {
		return rev, nil, err
	}
	e.recordEntry(ctx, req.WalletID, c, 0, 0, 0, 0, 0, false, false, entryKind, nil, "", 0, req.Amount, 0, "", entry.TxSignature, entry.State)
	e.advanceClusterSlotFloorFromObserved(c)
	e.invalidateFcodCache()
	e.publish(MiningEvent{Event: "stake.updated", Cluster: c})
	return rev, &entry, nil
}

func (e *Engine) invalidateFcodCache() {
	e.cacheMu.Lock()
	clear(e.fcodCache)
	e.cacheMu.Unlock()
}
