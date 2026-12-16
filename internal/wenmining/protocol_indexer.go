package wenmining

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
)

const (
	wenProtocolStatsSchema = "wen-protocol-stats/1"
	indexerMaxBodyBytes    = 4 * 1024 * 1024
	indexerPositiveTTLSec  = 30
	indexerNegativeTTLSec  = 15
	dexScreenerTTLSec      = 60
)

type cachedIndexerPayload struct {
	fetchedAt int64
	ok        bool
	payload   *wenProtocolStatsPayload
}

type cachedLPMarket struct {
	fetchedAt int64
	market    *LPMarketStats
}

// Mirror of WEN's canonical wen-protocol-stats/1 JSON contract.
type wenProtocolStatsPayload struct {
	Schema       string                   `json:"schema"`
	ObservedAtMs int64                    `json:"observedAtMs"`
	RoundCount   int                      `json:"roundCount"`
	Source       string                   `json:"source"`
	Identity     *wenProtocolIdentity     `json:"identity"`
	Addresses    map[string]*string       `json:"addresses"`
	LPMarket     *LPMarketStats           `json:"lpMarket"`
	Totals24h    *wenProtocolTotals       `json:"totals24h"`
	Totals7d     *wenProtocolTotals       `json:"totals7d"`
	Totals30d    *wenProtocolTotals       `json:"totals30d"`
	TotalsAll    *wenProtocolTotals       `json:"totalsAllTime"`
	Series24h    []wenProtocolSeriesPoint `json:"series24h"`
	Series7d     []wenProtocolSeriesPoint `json:"series7d"`
	Series30d    []wenProtocolSeriesPoint `json:"series30d"`
	SeriesAll    []wenProtocolSeriesPoint `json:"seriesAllTime"`
	Winners24h   []wenProtocolMiner       `json:"leaderboard24h"`
	Winners7d    []wenProtocolMiner       `json:"leaderboard7d"`
	Winners30d   []wenProtocolMiner       `json:"leaderboard30d"`
	WinnersAll   []wenProtocolMiner       `json:"leaderboardAllTime"`
	Active24h    []wenProtocolMiner       `json:"active24h"`
	Active7d     []wenProtocolMiner       `json:"active7d"`
	Active30d    []wenProtocolMiner       `json:"active30d"`
	ActiveAll    []wenProtocolMiner       `json:"activeAllTime"`
	Losers24h    []wenProtocolMiner       `json:"losers24h"`
	Losers7d     []wenProtocolMiner       `json:"losers7d"`
	Losers30d    []wenProtocolMiner       `json:"losers30d"`
	LosersAll    []wenProtocolMiner       `json:"losersAllTime"`
	Rounds       []wenProtocolRound       `json:"rounds"`
	RecentRounds []wenProtocolRound       `json:"recentRoundsWithMiners"`
}

type wenProtocolIdentity struct {
	Binding *struct {
		Program string `json:"program"`
		Ledger  string `json:"ledger"`
	} `json:"binding"`
}

type wenProtocolTotals struct {
	Rounds                    int      `json:"rounds"`
	Entries                   int      `json:"entries"`
	UniqueWallets             int      `json:"uniqueWallets"`
	TotalStakeLamports        string   `json:"totalStakeLamports"`
	ExactWinningStakeLamports string   `json:"exactWinningStakeLamports"`
	AvgWinRateBps             int      `json:"avgWinRateBps"`
	RewardRatioBps            int      `json:"rewardRatioBps"`
	AvgPoolLamports           string   `json:"avgPoolLamports"`
	AvgMinersPerRound         float64  `json:"avgMinersPerRound"`
	ForfeituresLamports       string   `json:"forfeituresLamports"`
	WinnerFeesLamports        string   `json:"winnerFeesLamports"`
	MinerSatAtoms             string   `json:"minerSatAtoms"`
	MinerBtcTotalAtoms        string   `json:"minerBtcTotalAtoms"`
	CrowdRangeStakeLamports   []string `json:"crowdRangeStakeLamports"`
	WinningRangeCounts        []int    `json:"winningRangeCounts"`
}

// flexUint64 accepts JSON numbers (213), JSON strings ("213"), or null/"" -> 0
// because WEN's Node.js protocol ledger serializes BigInt slots & P2 prices as strings.
type flexUint64 uint64

func (f *flexUint64) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" || s == `""` {
		*f = 0
		return nil
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = strings.TrimSpace(s[1 : len(s)-1])
		if s == "" {
			*f = 0
			return nil
		}
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return err
	}
	*f = flexUint64(v)
	return nil
}

type wenProtocolSeriesPoint struct {
	StartSlot           flexUint64 `json:"startSlot"`
	EndSlot             flexUint64 `json:"endSlot"`
	StartSec            int64      `json:"startSec"`
	Rounds              int        `json:"rounds"`
	StakeLamports       string     `json:"stakeLamports"`
	ForfeituresLamports string     `json:"forfeituresLamports"`
	AvgWinRateBps       int        `json:"avgWinRateBps"`
	AvgMiners           float64    `json:"avgMiners"`
	MinerSatAtoms       string     `json:"minerSatAtoms"`
	MinerBtcTotalAtoms  string     `json:"minerBtcTotalAtoms"`
}

type wenProtocolMiner struct {
	Wallet                string     `json:"wallet"`
	Rounds                int        `json:"rounds"`
	Entries               int        `json:"entries"`
	ExactHits             int        `json:"exactHits"`
	WinRounds             int        `json:"winRounds"`
	LossRounds            int        `json:"lossRounds"`
	HitRateBps            int        `json:"hitRateBps"`
	CurrentStreak         int        `json:"currentStreak"`
	BestStreak            int        `json:"bestStreak"`
	WorstLossStreak       int        `json:"worstLossStreak"`
	StakeLamports         string     `json:"stakeLamports"`
	ReturnedLamports      string     `json:"returnedLamports"`
	ExactStakeLamports    string     `json:"exactStakeLamports"`
	NetSolLamports        string     `json:"netSolLamports"`
	ForfeitedLamports     string     `json:"forfeitedLamports"`
	WinnerFeesLamports    string     `json:"winnerFeesLamports"`
	ROIBps                int        `json:"roiBps"`
	SatAtoms              string     `json:"satAtoms"`
	BtcAtoms              string     `json:"btcAtoms"`
	FavoriteRange         *uint8     `json:"favoriteRange"`
	RangeCounts           []int      `json:"rangeCounts"`
	RangeStakeLamports    []string   `json:"rangeStakeLamports"`
	CurrentLossStreak     int        `json:"currentLossStreak"`
	BestRoundSlot         flexUint64 `json:"bestRoundSlot"`
	BestRoundNetLamports  string     `json:"bestRoundNetLamports"`
	BestRoundSatAtoms     string     `json:"bestRoundSatAtoms"`
	WorstRoundSlot        flexUint64 `json:"worstRoundSlot"`
	WorstRoundNetLamports string     `json:"worstRoundNetLamports"`
}

type wenProtocolRoundMiner struct {
	ReturnedIncludesFallback bool     `json:"returnedIncludesFallback,omitempty"`
	FallbackPaidLamports     string   `json:"fallbackPaidLamports"`
	CreditWeight             string   `json:"creditWeight"`
	Wallet                   string   `json:"wallet"`
	StakeLamports            string   `json:"stakeLamports"`
	ReturnedLamports         string   `json:"returnedLamports"`
	ExactStakeLamports       string   `json:"exactStakeLamports"`
	ForfeitedLamports        string   `json:"forfeitedLamports"`
	NetSolLamports           string   `json:"netSolLamports"`
	ROIBps                   int      `json:"roiBps"`
	SatAtoms                 string   `json:"satAtoms"`
	BtcAtoms                 string   `json:"btcAtoms"`
	Entries                  int      `json:"entries"`
	ExactHits                int      `json:"exactHits"`
	FavoriteRange            *uint8   `json:"favoriteRange"`
	RangeCounts              []int    `json:"rangeCounts"`
	RangeStakeLamports       []string `json:"rangeStakeLamports"`
}

type wenProtocolRound struct {
	CompletePrincipal         bool                    `json:"completePrincipal"`
	RoundSlot                 flexUint64              `json:"roundSlot"`
	Start                     int64                   `json:"start"`
	Phase                     string                  `json:"phase"`
	RangeInnerBps             int                     `json:"rangeInnerBps"`
	RangeOuterBps             int                     `json:"rangeOuterBps"`
	OpenP2                    flexUint64              `json:"openP2"`
	CloseP2                   flexUint64              `json:"closeP2"`
	MoveBps                   int                     `json:"moveBps"`
	WinningRange              *uint8                  `json:"winningRange"`
	WinningLetter             string                  `json:"winningLetter"`
	EntryCount                uint32                  `json:"entryCount"`
	UniqueMiners              uint32                  `json:"uniqueMiners"`
	TotalStakeLamports        string                  `json:"totalStakeLamports"`
	ExactWinningStakeLamports string                  `json:"exactWinningStakeLamports"`
	ExactWinRateBps           int                     `json:"exactWinRateBps"`
	ForfeituresLamports       string                  `json:"forfeituresLamports"`
	WinnerFeesLamports        string                  `json:"winnerFeesLamports"`
	MinerSatAtoms             string                  `json:"minerSatAtoms"`
	MinerBtcTotalAtoms        string                  `json:"minerBtcTotalAtoms"`
	MinerBtcSolLamports       string                  `json:"minerBtcSolLamports"`
	StakingSolLamports        string                  `json:"stakingSolLamports"`
	TotalCreditWeight         string                  `json:"totalCreditWeight"`
	RangeStakeLamports        []string                `json:"rangeStakeLamports"`
	Miners                    []wenProtocolRoundMiner `json:"miners"`
	RecordedAtMs              int64                   `json:"recordedAtMs"`
}

func parseAtomsFloat(s string, scale float64) float64 {
	clean := strings.TrimSpace(s)
	if clean == "" {
		return 0
	}
	v, err := strconv.ParseInt(clean, 10, 64)
	if err == nil {
		return float64(v) / scale
	}
	bi, ok := new(big.Int).SetString(clean, 10)
	if !ok {
		return 0
	}
	f, _ := new(big.Float).SetInt(bi).Float64()
	return f / scale
}

func hexOrBase58ToBase58(raw string) string {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return ""
	}
	hexBody := clean
	hasHexPrefix := false
	if strings.HasPrefix(hexBody, "0x") || strings.HasPrefix(hexBody, "0X") {
		hexBody = hexBody[2:]
		hasHexPrefix = true
	}
	if !hasHexPrefix && len(clean) >= 32 && len(clean) <= 44 {
		if b, err := onchain.DecodeBase58(clean); err == nil && len(b) == 32 {
			return clean
		}
	}
	if len(hexBody) >= 1 && len(hexBody) <= 64 {
		isHex := true
		for i := 0; i < len(hexBody); i++ {
			c := hexBody[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				isHex = false
				break
			}
		}
		if isHex {
			padded := strings.Repeat("0", 64-len(hexBody)) + hexBody
			if b, err := hex.DecodeString(padded); err == nil && len(b) == 32 {
				return onchain.Base58(b)
			}
		}
	}
	return clean
}

func (e *Engine) protocolStatsEndpoints(cluster string) ([]string, bool) {
	c := normalizeCluster(cluster)
	if e.protocolStatsURLs != nil {
		if urls := e.protocolStatsURLs[c]; len(urls) > 0 {
			return urls, true
		}
	}
	if c == "mainnet-beta" {
		if env := strings.TrimSpace(os.Getenv("FASED_WEN_MAINNET_INDEXER_URL")); env != "" {
			return []string{env}, true
		}
		return []string{
			"https://app.wen.network/__wen/mining-read/protocol-stats",
		}, false
	}
	if env := strings.TrimSpace(os.Getenv("FASED_WEN_DEVNET_INDEXER_URL")); env != "" {
		return []string{env}, true
	}
	return []string{
		"https://devnet.app.wen.network/__wen/mining-read/protocol-stats",
	}, false
}

func (e *Engine) indexerHTTPClient(allowCustom bool) *http.Client {
	if allowCustom && e.httpClient != nil {
		return e.httpClient
	}
	if e.safeHTTPClient != nil {
		return e.safeHTTPClient
	}
	return netguard.NewSafeClient(6*time.Second, netguard.Options{})
}

func (e *Engine) fetchPinnedProtocolStats(ctx context.Context, cluster string, bind clusterBinding) *wenProtocolStatsPayload {
	return e.fetchPinnedStatsWithTTL(ctx, cluster, bind, indexerPositiveTTLSec)
}

func (e *Engine) fetchPinnedStatsWithTTL(ctx context.Context, cluster string, bind clusterBinding, positiveTTL int64) *wenProtocolStatsPayload {
	if e.fixture {
		return nil
	}
	c := normalizeCluster(cluster)
	nowSec := e.now().UTC().Unix()
	key := c + ":" + bind.ProgramID + ":" + bind.LedgerID

	e.cacheMu.RLock()
	cached, hasCache := e.indexerCache[key]
	e.cacheMu.RUnlock()
	if hasCache {
		ttl := positiveTTL
		if !cached.ok {
			ttl = int64(indexerNegativeTTLSec)
		}
		if nowSec-cached.fetchedAt < ttl {
			return cached.payload
		}
	}

	res, _ := e.indexerFlight.Do(key, func() (cachedIndexerPayload, error) {
		urls, isCustom := e.protocolStatsEndpoints(c)
		cli := e.indexerHTTPClient(isCustom)
		var fetched *wenProtocolStatsPayload
		for _, rawURL := range urls {
			clean := strings.TrimSpace(rawURL)
			if clean == "" {
				continue
			}
			if !isCustom {
				if _, vErr := netguard.ValidatePublicHTTPURL(clean, false); vErr != nil {
					continue
				}
			}
			rCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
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
			body, rErr := io.ReadAll(io.LimitReader(resp.Body, indexerMaxBodyBytes))
			_ = resp.Body.Close()
			cancel()
			if rErr != nil || resp.StatusCode != http.StatusOK {
				continue
			}
			var payload wenProtocolStatsPayload
			if err := json.Unmarshal(body, &payload); err != nil {
				continue
			}
			if payload.Schema != wenProtocolStatsSchema {
				continue
			}
			// Strict identity pin: verify program + ledger binding match our active cluster binding!
			if payload.Identity == nil || payload.Identity.Binding == nil {
				continue
			}
			gotProg := hexOrBase58ToBase58(payload.Identity.Binding.Program)
			gotLedger := hexOrBase58ToBase58(payload.Identity.Binding.Ledger)
			if gotProg != bind.ProgramID || gotLedger != bind.LedgerID {
				continue
			}
			fetched = &payload
			e.persistIndexerRounds(ctx, c, bind, fetched, e.now().UTC().Unix())
			break
		}

		e.cacheMu.Lock()
		if len(e.indexerCache) > 128 {
			clear(e.indexerCache)
		}
		var entry cachedIndexerPayload
		if fetched != nil {
			entry = cachedIndexerPayload{fetchedAt: nowSec, ok: true, payload: fetched}
		} else if hasCache && cached.ok && nowSec-cached.fetchedAt < 300 {
			// Retain last good snapshot briefly during transient blips while backing off retries.
			entry = cachedIndexerPayload{fetchedAt: nowSec - indexerPositiveTTLSec + indexerNegativeTTLSec, ok: true, payload: cached.payload}
		} else {
			entry = cachedIndexerPayload{fetchedAt: nowSec, ok: false, payload: nil}
		}
		e.indexerCache[key] = entry
		e.cacheMu.Unlock()
		return entry, nil
	})
	return res.payload
}

// persistIndexerRounds durably stores binding-verified settled rounds from the WEN indexer into SQLite
// so historical rounds reclaimed by keeper CloseRound remain permanently available offline/sovereignly.
func (e *Engine) persistIndexerRounds(ctx context.Context, cluster string, bind clusterBinding, payload *wenProtocolStatsPayload, nowSec int64) {
	if e.db == nil || payload == nil {
		return
	}
	observedAt := e.now().UnixMilli()
	bySlot := make(map[uint64]LeaderboardRound, len(payload.Rounds)+len(payload.RecentRounds))
	for _, r := range payload.Rounds {
		conv := convertIndexerRound(r)
		if conv.Start > 0 || conv.SettledAt > 0 || conv.RoundSlot > 0 {
			bySlot[conv.RoundSlot] = conv
		}
	}
	for _, r := range payload.RecentRounds {
		conv := convertIndexerRound(r)
		if conv.Start > 0 || conv.SettledAt > 0 || conv.RoundSlot > 0 {
			bySlot[conv.RoundSlot] = conv
		}
	}
	if len(bySlot) == 0 {
		return
	}
	type storedRound struct {
		size int
		paid bool
	}
	// Bound the local lookup to this response, even after years of mining.
	slots := make([]uint64, 0, len(bySlot))
	for slot := range bySlot {
		slots = append(slots, slot)
	}
	slotJSON, _ := json.Marshal(slots)
	existing := make(map[uint64]storedRound, len(bySlot))
	if rows, qErr := e.db.QueryContext(ctx,
		`SELECT round_slot, length(payload_json), instr(payload_json,'"fallbackPaidLamports":')>0
 FROM mining_settled_rounds WHERE cluster = ? AND program_id = ? AND ledger_id = ? AND stage = 3
 AND round_slot IN (SELECT value FROM json_each(?))`,
		cluster, bind.ProgramID, bind.LedgerID, string(slotJSON),
	); qErr == nil {
		for rows.Next() {
			var sl uint64
			var old storedRound
			if rows.Scan(&sl, &old.size, &old.paid) == nil {
				existing[sl] = old
			}
		}
		_ = rows.Close()
	}
	type preparedRow struct {
		rec LeaderboardRound
		raw string
		win int
	}
	toWrite := make([]preparedRow, 0, len(bySlot))
	for _, rec := range bySlot {
		// The first complete payment is immutable. Avoid scanning recipients
		// and re-encoding every paid round on subsequent public refreshes.
		old, exists := existing[rec.RoundSlot]
		if old.paid {
			continue
		}
		if rec.fullFallbackPaid() {
			rec.PayoutObservedAtMs = observedAt
		}
		raw, err := json.Marshal(rec)
		if err != nil {
			continue
		}
		// A verified payment can arrive in a shorter snapshot. Prefer explicit
		// receipts over payload length, and never replace them with stale data.
		if exists && old.size >= len(raw) && !bytes.Contains(raw, []byte(`"fallbackPaidLamports":`)) {
			continue
		}
		win := -1
		if rec.WinningRange != nil {
			win = int(*rec.WinningRange)
		}
		toWrite = append(toWrite, preparedRow{rec: rec, raw: string(raw), win: win})
	}
	if len(toWrite) == 0 {
		return
	}
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO mining_settled_rounds(
  cluster, program_id, ledger_id, round_slot, stage, start_sec, settled_at,
  winning_range, move_bps, pool_sol, exact_win_stake_sol, miner_sat, miner_btc, total_credit_weight,
  payload_json, updated_at
)
VALUES (?, ?, ?, ?, 3, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(cluster, program_id, ledger_id, round_slot) DO UPDATE SET
  stage = 3,
  start_sec = excluded.start_sec,
  settled_at = excluded.settled_at,
  winning_range = CASE WHEN excluded.winning_range >= 0 THEN excluded.winning_range ELSE mining_settled_rounds.winning_range END,
  move_bps = CASE WHEN excluded.winning_range >= 0 THEN excluded.move_bps ELSE mining_settled_rounds.move_bps END,
  pool_sol = CASE WHEN excluded.pool_sol > 0 THEN excluded.pool_sol ELSE mining_settled_rounds.pool_sol END,
  exact_win_stake_sol = CASE WHEN excluded.exact_win_stake_sol > 0 THEN excluded.exact_win_stake_sol ELSE mining_settled_rounds.exact_win_stake_sol END,
  miner_sat = CASE WHEN excluded.miner_sat > 0 THEN excluded.miner_sat ELSE mining_settled_rounds.miner_sat END,
  miner_btc = CASE WHEN excluded.miner_btc > 0 THEN excluded.miner_btc ELSE mining_settled_rounds.miner_btc END,
  total_credit_weight = CASE WHEN excluded.total_credit_weight != '' THEN excluded.total_credit_weight ELSE mining_settled_rounds.total_credit_weight END,
  payload_json = excluded.payload_json,
  updated_at = excluded.updated_at
WHERE instr(mining_settled_rounds.payload_json,'"fallbackPaidLamports":')=0
 AND (length(excluded.payload_json) >= length(mining_settled_rounds.payload_json)
      OR instr(excluded.payload_json,'"fallbackPaidLamports":')>0)`)
	if err != nil {
		_ = tx.Rollback()
		return
	}
	defer stmt.Close()
	var paid []uint64
	for _, item := range toWrite {
		rec := item.rec
		result, writeErr := stmt.ExecContext(ctx,
			cluster, bind.ProgramID, bind.LedgerID, int64(rec.RoundSlot), rec.Start, rec.SettledAt,
			item.win, rec.MoveBps, rec.PoolSOL, rec.ExactWinStakeSOL, rec.MinerSat, rec.MinerBtcTotal, rec.TotalCreditWeight,
			item.raw, nowSec,
		)
		if writeErr == nil && rec.PayoutObservedAtMs > 0 {
			if n, err := result.RowsAffected(); err == nil && n > 0 {
				paid = append(paid, rec.RoundSlot)
			}
		}
	}
	if err := tx.Commit(); err == nil && len(paid) > 0 {
		e.archiveIndexedPayments(ctx, bind, paid)
	}
}

const dexWSOLMint58 = "So11111111111111111111111111111111111111112"

// fetchDexScreenerMarket fetches live Raydium WENSAT/SOL USD pricing on Mainnet (60s TTL cache).
func (e *Engine) fetchDexScreenerMarket(ctx context.Context, cluster, poolAddr, satMint string) *LPMarketStats {
	if e.fixture || normalizeCluster(cluster) != "mainnet-beta" || strings.TrimSpace(poolAddr) == "" {
		return nil
	}
	nowSec := e.now().UTC().Unix()
	cacheKey := poolAddr + ":" + strings.TrimSpace(satMint)
	e.cacheMu.RLock()
	cached, ok := e.lpMarketCache[cacheKey]
	e.cacheMu.RUnlock()
	if ok && nowSec-cached.fetchedAt < dexScreenerTTLSec {
		return cached.market
	}

	mkt, _ := e.lpMarketFlight.Do(cacheKey, func() (*LPMarketStats, error) {
		endpoint := "https://api.dexscreener.com/latest/dex/pairs/solana/" + poolAddr
		if _, err := netguard.ValidatePublicHTTPURL(endpoint, false); err != nil {
			return nil, nil
		}
		rCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(rCtx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, nil
		}
		cli := e.indexerHTTPClient(false)
		resp, err := cli.Do(req)
		if err != nil {
			return nil, nil
		}
		body, rErr := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		_ = resp.Body.Close()
		if rErr != nil || resp.StatusCode != http.StatusOK {
			return nil, nil
		}
		type dexPair struct {
			PairAddress string `json:"pairAddress"`
			BaseToken   struct {
				Address string `json:"address"`
			} `json:"baseToken"`
			QuoteToken struct {
				Address string `json:"address"`
			} `json:"quoteToken"`
			PriceUsd    string `json:"priceUsd"`
			PriceNative string `json:"priceNative"`
			Liquidity   struct {
				Usd   float64 `json:"usd"`
				Base  float64 `json:"base"`
				Quote float64 `json:"quote"`
			} `json:"liquidity"`
			Volume struct {
				H24 float64 `json:"h24"`
			} `json:"volume"`
			PriceChange struct {
				H24 float64 `json:"h24"`
			} `json:"priceChange"`
			Txns struct {
				H24 struct {
					Buys  int `json:"buys"`
					Sells int `json:"sells"`
				} `json:"h24"`
			} `json:"txns"`
		}
		var parsed struct {
			Pair  *dexPair  `json:"pair"`
			Pairs []dexPair `json:"pairs"`
		}
		if json.Unmarshal(body, &parsed) != nil {
			return nil, nil
		}
		var candidates []dexPair
		if parsed.Pair != nil {
			candidates = append(candidates, *parsed.Pair)
		}
		candidates = append(candidates, parsed.Pairs...)
		if len(candidates) == 0 {
			e.cacheMu.Lock()
			if len(e.lpMarketCache) > 256 {
				clear(e.lpMarketCache)
			}
			e.lpMarketCache[cacheKey] = cachedLPMarket{fetchedAt: nowSec, market: nil}
			e.cacheMu.Unlock()
			return nil, nil
		}
		var p *dexPair
		satTrim := strings.TrimSpace(satMint)
		inverted := false
		for i := range candidates {
			cPair := &candidates[i]
			baseAddr := strings.TrimSpace(cPair.BaseToken.Address)
			quoteAddr := strings.TrimSpace(cPair.QuoteToken.Address)
			if satTrim != "" {
				if baseAddr == satTrim && quoteAddr == dexWSOLMint58 {
					p = cPair
					inverted = false
					break
				}
				if baseAddr == dexWSOLMint58 && quoteAddr == satTrim {
					p = cPair
					inverted = true
					break
				}
			} else if baseAddr != "" || quoteAddr != "" {
				p = cPair
				inverted = baseAddr == dexWSOLMint58
				break
			}
		}
		if p == nil && satTrim == "" {
			p = &candidates[0]
		}
		if p == nil {
			e.cacheMu.Lock()
			if len(e.lpMarketCache) > 256 {
				clear(e.lpMarketCache)
			}
			e.lpMarketCache[cacheKey] = cachedLPMarket{fetchedAt: nowSec, market: nil}
			e.cacheMu.Unlock()
			return nil, nil
		}
		pUsd, _ := strconv.ParseFloat(p.PriceUsd, 64)
		pNat, _ := strconv.ParseFloat(p.PriceNative, 64)
		liqBase, liqQuote := p.Liquidity.Base, p.Liquidity.Quote
		if inverted {
			if pNat > 0 {
				if pUsd > 0 {
					pUsd = pUsd / pNat
				}
				pNat = 1.0 / pNat
			}
			liqBase, liqQuote = liqQuote, liqBase
		}
		out := &LPMarketStats{
			Source:            "dexscreener",
			PairAddress:       nonEmptyStr(p.PairAddress, poolAddr),
			PriceUSD:          pUsd,
			PriceNative:       pNat,
			TVLUSD:            p.Liquidity.Usd,
			LiquidityBase:     liqBase,
			LiquidityQuote:    liqQuote,
			Volume24hUSD:      p.Volume.H24,
			PriceChange24hPct: p.PriceChange.H24,
			Txns24h:           p.Txns.H24.Buys + p.Txns.H24.Sells,
			ObservedAtMs:      nowSec * 1000,
		}
		e.cacheMu.Lock()
		if len(e.lpMarketCache) > 256 {
			clear(e.lpMarketCache)
		}
		e.lpMarketCache[cacheKey] = cachedLPMarket{fetchedAt: nowSec, market: out}
		e.cacheMu.Unlock()
		return out, nil
	})
	return mkt
}

func convertIndexerMiner(m wenProtocolMiner, defaultStatus string) LeaderboardMiner {
	addr := hexOrBase58ToBase58(m.Wallet)
	st := defaultStatus
	if st == "" {
		if m.WinRounds > 0 {
			st = "winner"
		} else if m.LossRounds > 0 {
			st = "missed"
		} else {
			st = "active"
		}
	}
	lastSlot := uint64(m.BestRoundSlot)
	if uint64(m.WorstRoundSlot) > lastSlot {
		lastSlot = uint64(m.WorstRoundSlot)
	}
	var rangeCounts [5]int
	var rangeStakeSOL [5]float64
	for i := 0; i < 5 && i < len(m.RangeCounts); i++ {
		rangeCounts[i] = m.RangeCounts[i]
	}
	for i := 0; i < 5 && i < len(m.RangeStakeLamports); i++ {
		rangeStakeSOL[i] = parseAtomsFloat(m.RangeStakeLamports[i], 1e9)
	}
	return LeaderboardMiner{
		Address:          addr,
		ShortAddress:     shortB58(addr),
		Status:           st,
		Rounds:           m.Rounds,
		Entries:          m.Entries,
		Wins:             m.WinRounds,
		LossRounds:       m.LossRounds,
		ExactHits:        m.ExactHits,
		HitRateBps:       m.HitRateBps,
		CurrentStreak:    m.CurrentStreak,
		BestStreak:       m.BestStreak,
		WorstLossStreak:  m.WorstLossStreak,
		CommittedSOL:     parseAtomsFloat(m.StakeLamports, 1e9),
		ReturnedSOL:      parseAtomsFloat(m.ReturnedLamports, 1e9),
		ExactStakeSOL:    parseAtomsFloat(m.ExactStakeLamports, 1e9),
		NetSOL:           parseAtomsFloat(m.NetSolLamports, 1e9),
		ForfeitedSOL:     parseAtomsFloat(m.ForfeitedLamports, 1e9),
		WinnerFeesSOL:    parseAtomsFloat(m.WinnerFeesLamports, 1e9),
		ROIBps:           m.ROIBps,
		EarnedSAT:        parseAtomsFloat(m.SatAtoms, 1e9),
		EarnedBTC:        parseAtomsFloat(m.BtcAtoms, 1e8),
		FavoriteRange:    m.FavoriteRange,
		RangeCounts:      rangeCounts,
		RangeStakeSOL:    rangeStakeSOL,
		BestRoundSlot:    uint64(m.BestRoundSlot),
		BestRoundNetSOL:  parseAtomsFloat(m.BestRoundNetLamports, 1e9),
		BestRoundSat:     parseAtomsFloat(m.BestRoundSatAtoms, 1e9),
		WorstRoundSlot:   uint64(m.WorstRoundSlot),
		WorstRoundNetSOL: parseAtomsFloat(m.WorstRoundNetLamports, 1e9),
		LastRoundSlot:    lastSlot,
	}
}

// Only carry explicit per-recipient payments from a complete, binding-checked
// public snapshot. A conversion budget alone never proves a wallet received SOL.
func (r wenProtocolRound) hasBalancedFallback() bool {
	if !r.CompletePrincipal || r.Phase != "normal" || r.MinerBtcTotalAtoms != "0" || r.UniqueMiners == 0 || int(r.UniqueMiners) != len(r.Miners) {
		return false
	}
	left, err := strconv.ParseUint(r.MinerBtcSolLamports, 10, 64)
	if err != nil || left == 0 {
		return false
	}
	stakeLeft, err := strconv.ParseUint(r.TotalStakeLamports, 10, 64)
	if err != nil || stakeLeft == 0 {
		return false
	}
	entriesLeft := int64(r.EntryCount)
	var weights big.Int
	seen := make(map[string]bool, len(r.Miners))
	for _, m := range r.Miners {
		addr := hexOrBase58ToBase58(m.Wallet)
		if _, err := onchain.Key(addr); err != nil || (len(m.Wallet) != 64 && m.Wallet != addr) || seen[addr] || m.BtcAtoms != "0" {
			return false
		}
		seen[addr] = true
		stake, err := strconv.ParseUint(m.StakeLamports, 10, 64)
		if err != nil || stake == 0 || stake > stakeLeft || m.Entries <= 0 || int64(m.Entries) > entriesLeft {
			return false
		}
		stakeLeft -= stake
		entriesLeft -= int64(m.Entries)
		returned, err := strconv.ParseUint(m.ReturnedLamports, 10, 64)
		if err != nil || returned > stake || len(m.CreditWeight) > 39 {
			return false
		}
		weight, ok := new(big.Int).SetString(m.CreditWeight, 10)
		if !ok || weight.Sign() < 0 {
			return false
		}
		weights.Add(&weights, weight)
		if m.FallbackPaidLamports == "" {
			continue
		}
		paid, err := strconv.ParseUint(m.FallbackPaidLamports, 10, 64)
		if err != nil || paid > left || paid == 0 || weight.Sign() <= 0 {
			return false
		}
		left -= paid
	}
	return left == 0 && stakeLeft == 0 && entriesLeft == 0 && weights.String() == r.TotalCreditWeight
}

func convertIndexerRound(r wenProtocolRound) LeaderboardRound {
	var rangeStake [5]float64
	var shares [5]float64
	var sumStake float64
	for i := 0; i < 5 && i < len(r.RangeStakeLamports); i++ {
		rangeStake[i] = parseAtomsFloat(r.RangeStakeLamports[i], 1e9)
		sumStake += rangeStake[i]
	}
	if sumStake > 0 {
		for i := 0; i < 5; i++ {
			shares[i] = rangeStake[i] / sumStake
		}
	}
	code := r.WinningLetter
	if code == "" && r.WinningRange != nil && int(*r.WinningRange) < len(BucketCodes) {
		code = BucketCodes[*r.WinningRange]
	}
	paid := r.hasBalancedFallback()
	miners := make([]RoundMinerEntry, 0, len(r.Miners))
	for _, rm := range r.Miners {
		addr := hexOrBase58ToBase58(rm.Wallet)
		var rmCounts [5]int
		var rmStakeSOL [5]float64
		for i := 0; i < 5 && i < len(rm.RangeCounts); i++ {
			rmCounts[i] = rm.RangeCounts[i]
		}
		for i := 0; i < 5 && i < len(rm.RangeStakeLamports); i++ {
			rmStakeSOL[i] = parseAtomsFloat(rm.RangeStakeLamports[i], 1e9)
		}
		var fallback string
		if paid {
			fallback = rm.FallbackPaidLamports
		}
		miners = append(miners, RoundMinerEntry{
			SatAtoms:                 rm.SatAtoms,
			BtcAtoms:                 rm.BtcAtoms,
			StakeLamports:            rm.StakeLamports,
			ReturnedLamports:         rm.ReturnedLamports,
			RangeStakeLamports:       rm.RangeStakeLamports,
			ReturnedIncludesFallback: rm.ReturnedIncludesFallback,
			FallbackPaidLamports:     fallback,
			Address:                  addr,
			ShortAddress:             shortB58(addr),
			Entries:                  rm.Entries,
			ExactHits:                rm.ExactHits,
			CommittedSOL:             parseAtomsFloat(rm.StakeLamports, 1e9),
			ReturnedSOL:              parseAtomsFloat(rm.ReturnedLamports, 1e9),
			ExactStakeSOL:            parseAtomsFloat(rm.ExactStakeLamports, 1e9),
			NetSOL:                   parseAtomsFloat(rm.NetSolLamports, 1e9),
			ForfeitedSOL:             parseAtomsFloat(rm.ForfeitedLamports, 1e9),
			ROIBps:                   rm.ROIBps,
			EarnedSAT:                parseAtomsFloat(rm.SatAtoms, 1e9),
			EarnedBTC:                parseAtomsFloat(rm.BtcAtoms, 1e8),
			FavoriteRange:            rm.FavoriteRange,
			RangeCounts:              rmCounts,
			RangeStakeSOL:            rmStakeSOL,
		})
	}
	settledAt := r.Start + onchain.WENMiningRoundIntervalSec
	if r.Start <= 0 && r.RecordedAtMs > 0 {
		settledAt = r.RecordedAtMs / 1000
	}
	inner := r.RangeInnerBps
	if inner < 1 {
		inner = 5
	}
	outer := r.RangeOuterBps
	if outer <= inner {
		outer = 20
	}
	return LeaderboardRound{
		RoundSlot:         uint64(r.RoundSlot),
		Start:             r.Start,
		Phase:             nonEmptyStr(r.Phase, "settled"),
		WinningRange:      r.WinningRange,
		Code:              code,
		MoveBps:           r.MoveBps,
		InnerBps:          inner,
		OuterBps:          outer,
		OpenPriceUSD:      float64(uint64(r.OpenP2)) / 100.0,
		ClosePriceUSD:     float64(uint64(r.CloseP2)) / 100.0,
		PoolSOL:           parseAtomsFloat(r.TotalStakeLamports, 1e9),
		ExactWinStakeSOL:  parseAtomsFloat(r.ExactWinningStakeLamports, 1e9),
		ExactWinRateBps:   r.ExactWinRateBps,
		ForfeituresSOL:    parseAtomsFloat(r.ForfeituresLamports, 1e9),
		WinnerFeesSOL:     parseAtomsFloat(r.WinnerFeesLamports, 1e9),
		EntryCount:        r.EntryCount,
		MinerCount:        r.UniqueMiners,
		MinerSat:          parseAtomsFloat(r.MinerSatAtoms, 1e9),
		MinerBtcTotal:     parseAtomsFloat(r.MinerBtcTotalAtoms, 1e8),
		MinerBtcSolSOL:    parseAtomsFloat(r.MinerBtcSolLamports, 1e9),
		StakingSolSOL:     parseAtomsFloat(r.StakingSolLamports, 1e9),
		TotalCreditWeight: strings.TrimSpace(r.TotalCreditWeight),
		RangeStakeSOL:     rangeStake,
		CrowdShares:       shares,
		Miners:            miners,
		SettledAt:         settledAt,
	}
}

func convertIndexerWindow(win string, tot *wenProtocolTotals, ser []wenProtocolSeriesPoint, wList, aList, lList []wenProtocolMiner) LeaderboardWindowData {
	wd := LeaderboardWindowData{
		Window:  win,
		Series:  make([]LeaderboardSeriesPoint, 0, len(ser)),
		Winners: make([]LeaderboardMiner, 0, len(wList)),
		Active:  make([]LeaderboardMiner, 0, len(aList)),
		Missed:  make([]LeaderboardMiner, 0, len(lList)),
	}
	if tot != nil {
		wd.VolumeSOL = parseAtomsFloat(tot.TotalStakeLamports, 1e9)
		wd.RoundsCnt = tot.Rounds
		wd.EntriesCnt = tot.Entries
		wd.MinersCnt = tot.UniqueWallets
		wd.SatAwarded = parseAtomsFloat(tot.MinerSatAtoms, 1e9)
		wd.ForfeituresSOL = parseAtomsFloat(tot.ForfeituresLamports, 1e9)
		wd.WinnerFeesSOL = parseAtomsFloat(tot.WinnerFeesLamports, 1e9)
		wd.ExactWinStakeSOL = parseAtomsFloat(tot.ExactWinningStakeLamports, 1e9)
		wd.AvgWinRateBps = tot.AvgWinRateBps
		wd.RewardRatioBps = tot.RewardRatioBps
		wd.AvgPoolSOL = parseAtomsFloat(tot.AvgPoolLamports, 1e9)
		wd.AvgMinersPerRound = tot.AvgMinersPerRound
		wd.MinerBtcTotal = parseAtomsFloat(tot.MinerBtcTotalAtoms, 1e8)
		for i := 0; i < 5 && i < len(tot.WinningRangeCounts); i++ {
			wd.WinningRangeCounts[i] = tot.WinningRangeCounts[i]
		}
		for i := 0; i < 5 && i < len(tot.CrowdRangeStakeLamports); i++ {
			wd.CrowdRangeStakeSOL[i] = parseAtomsFloat(tot.CrowdRangeStakeLamports[i], 1e9)
		}
	}
	for _, pt := range ser {
		wd.Series = append(wd.Series, LeaderboardSeriesPoint{
			StartSlot:      uint64(pt.StartSlot),
			EndSlot:        uint64(pt.EndSlot),
			StartSec:       pt.StartSec,
			Rounds:         pt.Rounds,
			StakeSOL:       parseAtomsFloat(pt.StakeLamports, 1e9),
			ForfeituresSOL: parseAtomsFloat(pt.ForfeituresLamports, 1e9),
			AvgWinRateBps:  pt.AvgWinRateBps,
			AvgMiners:      pt.AvgMiners,
			MinerSat:       parseAtomsFloat(pt.MinerSatAtoms, 1e9),
			MinerBtc:       parseAtomsFloat(pt.MinerBtcTotalAtoms, 1e8),
		})
	}
	for _, m := range wList {
		wd.Winners = append(wd.Winners, convertIndexerMiner(m, "winner"))
	}
	for _, m := range aList {
		wd.Active = append(wd.Active, convertIndexerMiner(m, "active"))
	}
	for _, m := range lList {
		wd.Missed = append(wd.Missed, convertIndexerMiner(m, "missed"))
	}
	return wd
}

func buildLeaderboardFromIndexer(cluster, window string, payload *wenProtocolStatsPayload, nowSec int64) LeaderboardResponse {
	windows := map[string]LeaderboardWindowData{
		"24h": convertIndexerWindow("24h", payload.Totals24h, payload.Series24h, payload.Winners24h, payload.Active24h, payload.Losers24h),
		"7d":  convertIndexerWindow("7d", payload.Totals7d, payload.Series7d, payload.Winners7d, payload.Active7d, payload.Losers7d),
		"30d": convertIndexerWindow("30d", payload.Totals30d, payload.Series30d, payload.Winners30d, payload.Active30d, payload.Losers30d),
		"all": convertIndexerWindow("all", payload.TotalsAll, payload.SeriesAll, payload.WinnersAll, payload.ActiveAll, payload.LosersAll),
	}
	cur := windows[window]
	recent := make([]LeaderboardRound, 0, len(payload.RecentRounds))
	for _, r := range payload.RecentRounds {
		recent = append(recent, convertIndexerRound(r))
	}
	archive := make([]LeaderboardRound, 0, len(payload.Rounds))
	for _, r := range payload.Rounds {
		archive = append(archive, convertIndexerRound(r))
	}
	if len(recent) == 0 {
		n := min(48, len(archive))
		recent = append(recent, archive[:n]...)
	}
	obs := nowSec
	if payload.ObservedAtMs > 0 {
		obs = payload.ObservedAtMs / 1000
	}
	return LeaderboardResponse{
		Cluster:            cluster,
		Window:             window,
		TotalRoundCount:    payload.RoundCount,
		VolumeSOL:          cur.VolumeSOL,
		RoundsCnt:          cur.RoundsCnt,
		EntriesCnt:         cur.EntriesCnt,
		MinersCnt:          cur.MinersCnt,
		SatAwarded:         cur.SatAwarded,
		ForfeituresSOL:     cur.ForfeituresSOL,
		AvgWinRateBps:      cur.AvgWinRateBps,
		RewardRatioBps:     cur.RewardRatioBps,
		AvgPoolSOL:         cur.AvgPoolSOL,
		MinerBtcTotal:      cur.MinerBtcTotal,
		WinningRangeCounts: cur.WinningRangeCounts,
		CrowdRangeStakeSOL: cur.CrowdRangeStakeSOL,
		Series:             cur.Series,
		Miners:             cur.Winners,
		Winners:            cur.Winners,
		Active:             cur.Active,
		Missed:             cur.Missed,
		Rounds:             recent,
		RoundsArchive:      archive,
		Windows:            windows,
		Source:             "wen-indexer",
		ObservedAt:         obs,
	}
}

// buildLeaderboardWindowFromRounds computes exact WEN-compatible KPIs, 36-pt time series,
// and 3 independently ranked miner lists (winners/active/missed) from sovereign on-chain settled rounds.
func buildLeaderboardWindowFromRounds(win string, allRounds []LeaderboardRound, nowSec int64) LeaderboardWindowData {
	var cutoff int64
	switch win {
	case "24h":
		cutoff = nowSec - 86_400
	case "7d":
		cutoff = nowSec - 7*86_400
	case "30d":
		cutoff = nowSec - 30*86_400
	default:
		cutoff = 0
	}
	filtered := make([]LeaderboardRound, 0, len(allRounds))
	for _, r := range allRounds {
		ts := r.Start
		if ts <= 0 {
			ts = r.SettledAt - onchain.WENMiningRoundIntervalSec
		}
		if cutoff == 0 || ts >= cutoff {
			filtered = append(filtered, r)
		}
	}
	// Sort ascending by RoundSlot for streak calculation and series bucketing.
	asc := make([]LeaderboardRound, len(filtered))
	copy(asc, filtered)
	sort.Slice(asc, func(i, j int) bool { return asc[i].RoundSlot < asc[j].RoundSlot })

	wd := LeaderboardWindowData{
		Window:    win,
		RoundsCnt: len(asc),
		Series:    make([]LeaderboardSeriesPoint, 0, 36),
		Winners:   make([]LeaderboardMiner, 0),
		Active:    make([]LeaderboardMiner, 0),
		Missed:    make([]LeaderboardMiner, 0),
	}

	type minerAgg struct {
		address         string
		rounds          int
		entries         int
		wins            int
		lossRounds      int
		exactHits       int
		curStreak       int
		bestStreak      int
		curLossStreak   int
		worstLossStreak int
		committed       float64
		returned        float64
		exactStake      float64
		net             float64
		forfeited       float64
		sat             float64
		btc             float64
		rangeStake      [5]float64
		rangeCounts     [5]int
		bestSlot        uint64
		bestNet         float64
		bestSat         float64
		hasBest         bool
		worstSlot       uint64
		worstNet        float64
		hasWorst        bool
		lastSlot        uint64
	}
	byMiner := make(map[string]*minerAgg)
	var sumMiners uint64
	for _, r := range asc {
		wd.VolumeSOL += r.PoolSOL
		wd.ExactWinStakeSOL += r.ExactWinStakeSOL
		wd.ForfeituresSOL += r.ForfeituresSOL
		wd.WinnerFeesSOL += r.WinnerFeesSOL
		wd.SatAwarded += r.MinerSat
		wd.MinerBtcTotal += r.MinerBtcTotal
		wd.EntriesCnt += int(r.EntryCount)
		sumMiners += uint64(r.MinerCount)
		if r.WinningRange != nil && int(*r.WinningRange) < 5 {
			wd.WinningRangeCounts[*r.WinningRange]++
		}
		for b := 0; b < 5; b++ {
			wd.CrowdRangeStakeSOL[b] += r.RangeStakeSOL[b]
		}
		for _, rm := range r.Miners {
			ag, ok := byMiner[rm.Address]
			if !ok {
				ag = &minerAgg{address: rm.Address}
				byMiner[rm.Address] = ag
			}
			ag.rounds++
			ag.entries += rm.Entries
			ag.exactHits += rm.ExactHits
			ag.committed += rm.CommittedSOL
			ag.returned += rm.ReturnedSOL
			ag.exactStake += rm.ExactStakeSOL
			ag.net += rm.NetSOL
			ag.forfeited += rm.ForfeitedSOL
			ag.sat += rm.EarnedSAT
			ag.btc += rm.EarnedBTC
			hasRangeBreakdown := false
			for b := 0; b < 5; b++ {
				if rm.RangeStakeSOL[b] > 0 || rm.RangeCounts[b] > 0 {
					hasRangeBreakdown = true
				}
				ag.rangeStake[b] += rm.RangeStakeSOL[b]
				ag.rangeCounts[b] += rm.RangeCounts[b]
			}
			if !hasRangeBreakdown && rm.FavoriteRange != nil && int(*rm.FavoriteRange) < 5 {
				ag.rangeStake[*rm.FavoriteRange] += rm.CommittedSOL
				ag.rangeCounts[*rm.FavoriteRange] += max(1, rm.Entries)
			}
			if rm.ExactHits > 0 {
				ag.wins++
				ag.curStreak++
				if ag.curStreak > ag.bestStreak {
					ag.bestStreak = ag.curStreak
				}
				ag.curLossStreak = 0
			} else {
				ag.lossRounds++
				ag.curStreak = 0
				ag.curLossStreak++
				if ag.curLossStreak > ag.worstLossStreak {
					ag.worstLossStreak = ag.curLossStreak
				}
			}
			if !ag.hasBest || rm.EarnedSAT > ag.bestSat || (rm.EarnedSAT == ag.bestSat && rm.NetSOL > ag.bestNet) {
				ag.hasBest = true
				ag.bestSlot = r.RoundSlot
				ag.bestNet = rm.NetSOL
				ag.bestSat = rm.EarnedSAT
			}
			if !ag.hasWorst || rm.NetSOL < ag.worstNet {
				ag.hasWorst = true
				ag.worstSlot = r.RoundSlot
				ag.worstNet = rm.NetSOL
			}
			if r.RoundSlot > ag.lastSlot {
				ag.lastSlot = r.RoundSlot
			}
		}
	}

	wd.MinersCnt = len(byMiner)
	if wd.VolumeSOL > 0 {
		wd.AvgWinRateBps = int(math.Round((wd.ExactWinStakeSOL / wd.VolumeSOL) * 10000.0))
		wd.RewardRatioBps = int(math.Round((wd.ForfeituresSOL / wd.VolumeSOL) * 10000.0))
	}
	if wd.RoundsCnt > 0 {
		wd.AvgPoolSOL = wd.VolumeSOL / float64(wd.RoundsCnt)
		wd.AvgMinersPerRound = float64(sumMiners) / float64(wd.RoundsCnt)
	}

	// Build up to 36 time-bucketed series points matching WEN buildTimeSeries.
	if len(asc) > 0 {
		buckets := min(36, len(asc))
		for bi := 0; bi < buckets; bi++ {
			lo := (bi * len(asc)) / buckets
			hi := ((bi + 1) * len(asc)) / buckets
			if hi <= lo {
				continue
			}
			var stake, exactStake, forf, sat, btc float64
			var mSum uint64
			for _, r := range asc[lo:hi] {
				stake += r.PoolSOL
				exactStake += r.ExactWinStakeSOL
				forf += r.ForfeituresSOL
				sat += r.MinerSat
				btc += r.MinerBtcTotal
				mSum += uint64(r.MinerCount)
			}
			cnt := hi - lo
			wrBps := 0
			if stake > 0 {
				wrBps = int(math.Round((exactStake / stake) * 10000.0))
			}
			startSec := asc[lo].Start
			if startSec <= 0 {
				startSec = asc[lo].SettledAt - onchain.WENMiningRoundIntervalSec
			}
			wd.Series = append(wd.Series, LeaderboardSeriesPoint{
				StartSlot:      asc[lo].RoundSlot,
				EndSlot:        asc[hi-1].RoundSlot,
				StartSec:       startSec,
				Rounds:         cnt,
				StakeSOL:       stake,
				ForfeituresSOL: forf,
				AvgWinRateBps:  wrBps,
				AvgMiners:      float64(mSum) / float64(cnt),
				MinerSat:       sat,
				MinerBtc:       btc,
			})
		}
	}

	allMiners := make([]LeaderboardMiner, 0, len(byMiner))
	for _, ag := range byMiner {
		var fav *uint8
		var favMax float64
		for b := 0; b < 5; b++ {
			if ag.rangeStake[b] > favMax {
				favMax = ag.rangeStake[b]
				idx := uint8(b)
				fav = &idx
			}
		}
		hitBps := 0
		if ag.committed > 0 && ag.exactStake > 0 {
			hitBps = int(math.Round((ag.exactStake / ag.committed) * 10000.0))
		} else if ag.entries > 0 {
			hitBps = int(math.Round((float64(ag.exactHits) / float64(ag.entries)) * 10000.0))
		}
		roiBps := 0
		if ag.committed > 0 {
			roiBps = int(math.Round((ag.net / ag.committed) * 10000.0))
		}
		st := "active"
		if ag.wins > 0 {
			st = "winner"
		} else if ag.forfeited > 0 {
			st = "missed"
		}
		allMiners = append(allMiners, LeaderboardMiner{
			Address:          ag.address,
			ShortAddress:     shortB58(ag.address),
			Status:           st,
			Rounds:           ag.rounds,
			Entries:          ag.entries,
			Wins:             ag.wins,
			LossRounds:       ag.lossRounds,
			ExactHits:        ag.exactHits,
			HitRateBps:       hitBps,
			CurrentStreak:    ag.curStreak,
			BestStreak:       ag.bestStreak,
			WorstLossStreak:  ag.worstLossStreak,
			CommittedSOL:     ag.committed,
			ReturnedSOL:      ag.returned,
			ExactStakeSOL:    ag.exactStake,
			NetSOL:           ag.net,
			ForfeitedSOL:     ag.forfeited,
			ROIBps:           roiBps,
			EarnedSAT:        ag.sat,
			EarnedBTC:        ag.btc,
			FavoriteRange:    fav,
			RangeCounts:      ag.rangeCounts,
			RangeStakeSOL:    ag.rangeStake,
			BestRoundSlot:    ag.bestSlot,
			BestRoundNetSOL:  ag.bestNet,
			BestRoundSat:     ag.bestSat,
			WorstRoundSlot:   ag.worstSlot,
			WorstRoundNetSOL: ag.worstNet,
			LastRoundSlot:    ag.lastSlot,
		})
	}

	// 1. Winners: sat DESC, roi DESC, exactHits DESC
	winners := append([]LeaderboardMiner(nil), allMiners...)
	sort.Slice(winners, func(i, j int) bool {
		if winners[i].EarnedSAT != winners[j].EarnedSAT {
			return winners[i].EarnedSAT > winners[j].EarnedSAT
		}
		if winners[i].ROIBps != winners[j].ROIBps {
			return winners[i].ROIBps > winners[j].ROIBps
		}
		return winners[i].ExactHits > winners[j].ExactHits
	})
	if len(winners) > 100 {
		winners = winners[:100]
	}
	wd.Winners = winners

	// 2. Active: rounds DESC, committed DESC, entries DESC
	active := append([]LeaderboardMiner(nil), allMiners...)
	sort.Slice(active, func(i, j int) bool {
		if active[i].Rounds != active[j].Rounds {
			return active[i].Rounds > active[j].Rounds
		}
		if active[i].CommittedSOL != active[j].CommittedSOL {
			return active[i].CommittedSOL > active[j].CommittedSOL
		}
		return active[i].Entries > active[j].Entries
	})
	if len(active) > 100 {
		active = active[:100]
	}
	wd.Active = active

	// 3. Missed: forfeited > 0, sorted by forfeited DESC, roi ASC, lossRounds DESC
	missed := make([]LeaderboardMiner, 0)
	for _, m := range allMiners {
		if m.ForfeitedSOL > 0 {
			m.Status = "missed"
			missed = append(missed, m)
		}
	}
	sort.Slice(missed, func(i, j int) bool {
		if missed[i].ForfeitedSOL != missed[j].ForfeitedSOL {
			return missed[i].ForfeitedSOL > missed[j].ForfeitedSOL
		}
		if missed[i].ROIBps != missed[j].ROIBps {
			return missed[i].ROIBps < missed[j].ROIBps
		}
		return missed[i].LossRounds > missed[j].LossRounds
	})
	if len(missed) > 100 {
		missed = missed[:100]
	}
	wd.Missed = missed

	return wd
}

// buildLeaderboardFromSettledRounds compiles the full multi-window LeaderboardResponse from sovereign settled rounds.
func buildLeaderboardFromSettledRounds(cluster, window string, roundsDesc []LeaderboardRound, nowSec int64, source string) LeaderboardResponse {
	windows := map[string]LeaderboardWindowData{
		"24h": buildLeaderboardWindowFromRounds("24h", roundsDesc, nowSec),
		"7d":  buildLeaderboardWindowFromRounds("7d", roundsDesc, nowSec),
		"30d": buildLeaderboardWindowFromRounds("30d", roundsDesc, nowSec),
		"all": buildLeaderboardWindowFromRounds("all", roundsDesc, nowSec),
	}
	cur := windows[window]
	recentCount := min(48, len(roundsDesc))
	archiveCount := min(144, len(roundsDesc))
	recent := make([]LeaderboardRound, recentCount)
	copy(recent, roundsDesc[:recentCount])
	archive := make([]LeaderboardRound, archiveCount)
	copy(archive, roundsDesc[:archiveCount])
	return LeaderboardResponse{
		Cluster:            cluster,
		Window:             window,
		TotalRoundCount:    len(roundsDesc),
		VolumeSOL:          cur.VolumeSOL,
		RoundsCnt:          cur.RoundsCnt,
		EntriesCnt:         cur.EntriesCnt,
		MinersCnt:          cur.MinersCnt,
		SatAwarded:         cur.SatAwarded,
		ForfeituresSOL:     cur.ForfeituresSOL,
		AvgWinRateBps:      cur.AvgWinRateBps,
		RewardRatioBps:     cur.RewardRatioBps,
		AvgPoolSOL:         cur.AvgPoolSOL,
		MinerBtcTotal:      cur.MinerBtcTotal,
		WinningRangeCounts: cur.WinningRangeCounts,
		CrowdRangeStakeSOL: cur.CrowdRangeStakeSOL,
		Series:             cur.Series,
		Miners:             cur.Winners,
		Winners:            cur.Winners,
		Active:             cur.Active,
		Missed:             cur.Missed,
		Rounds:             recent,
		RoundsArchive:      archive,
		Windows:            windows,
		Source:             source,
		ObservedAt:         nowSec,
	}
}

const (
	wenWalletLedgerSchema = "wen-wallet-ledger/1"
	walletLedgerTTLSec    = 60
)

type wenWalletLedgerPayload struct {
	Schema       string `json:"schema"`
	ObservedAtMs int64  `json:"observedAtMs"`
	Wallet       string `json:"wallet"`
	Rounds       []struct {
		RoundSlot                flexUint64 `json:"roundSlot"`
		Start                    int64      `json:"start"`
		Phase                    string     `json:"phase"`
		WinningRange             *uint8     `json:"winningRange"`
		WinningLetter            string     `json:"winningLetter"`
		MoveBps                  int        `json:"moveBps"`
		RangeInnerBps            int        `json:"rangeInnerBps"`
		RangeOuterBps            int        `json:"rangeOuterBps"`
		CompletePrincipal        bool       `json:"completePrincipal"`
		ReturnedIncludesFallback bool       `json:"returnedIncludesFallback,omitempty"`
		FallbackPaidLamports     string     `json:"fallbackPaidLamports"`
		StakeLamports            string     `json:"stakeLamports"`
		ReturnedLamports         string     `json:"returnedLamports"`
		ExactStakeLamports       string     `json:"exactStakeLamports"`
		SatAtoms                 string     `json:"satAtoms"`
		BtcAtoms                 string     `json:"btcAtoms"`
		Entries                  int        `json:"entries"`
		ExactHits                int        `json:"exactHits"`
		FavoriteRange            *uint8     `json:"favoriteRange"`
		RangeStakeLamports       []string   `json:"rangeStakeLamports"`
	} `json:"rounds"`
}

func (e *Engine) walletLedgerEndpoints(cluster string) ([]string, bool) {
	statsURLs, isCustom := e.protocolStatsEndpoints(cluster)
	out := make([]string, 0, len(statsURLs))
	for _, raw := range statsURLs {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		if strings.HasSuffix(clean, "/protocol-stats") {
			out = append(out, strings.TrimSuffix(clean, "/protocol-stats")+"/wallet-ledger")
			continue
		}
		if u, err := url.Parse(clean); err == nil && u.Scheme != "" && u.Host != "" {
			u.Path = "/__wen/mining-read/wallet-ledger"
			u.RawQuery = ""
			u.Fragment = ""
			out = append(out, u.String())
		}
	}
	return out, isCustom
}

// ListArchivedWalletRounds repairs and reads the wallet archive from local SQLite only.
func (e *Engine) ListArchivedWalletRounds(ctx context.Context, cluster, walletID string, limit int) ([]ArchivedWalletRound, error) {
	if e == nil || e.db == nil {
		return nil, nil
	}
	c := normalizeCluster(cluster)
	pub := strings.TrimSpace(e.resolveWalletPublicKey(ctx, walletID))
	if pub == "" {
		return []ArchivedWalletRound{}, nil
	}
	bind := e.resolveClusterBinding(ctx, c)
	if err := e.archiveLocalSettlements(ctx, c, bind, strings.TrimSpace(walletID), pub); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := e.db.QueryContext(ctx, `
SELECT payload_json
FROM mining_wallet_ledger
WHERE cluster = ? AND program_id = ? AND ledger_id = ? AND wallet_pubkey = ?
ORDER BY round_slot DESC
LIMIT ?`, c, bind.ProgramID, bind.LedgerID, pub, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ArchivedWalletRound, 0)
	for rows.Next() {
		var raw string
		if sErr := rows.Scan(&raw); sErr != nil {
			continue
		}
		var rec ArchivedWalletRound
		if json.Unmarshal([]byte(raw), &rec) == nil {
			out = append(out, rec)
		}
	}
	return out, rows.Err()
}

// SyncWalletLedger performs an opt-in sync of archived wallet history from WEN's
// /__wen/mining-read/wallet-ledger endpoint, caches results in SQLite mining_wallet_ledger,
// and returns the merged persisted history.
func (e *Engine) SyncWalletLedger(ctx context.Context, cluster, walletID string, force bool) ([]ArchivedWalletRound, error) {
	if e == nil || e.db == nil {
		return nil, errors.New("mining engine unavailable")
	}
	c := normalizeCluster(cluster)
	pub := strings.TrimSpace(e.resolveWalletPublicKey(ctx, walletID))
	if pub == "" {
		return []ArchivedWalletRound{}, nil
	}
	if e.fixture {
		return e.ListArchivedWalletRounds(ctx, c, walletID, 200)
	}
	bind := e.resolveClusterBinding(ctx, c)
	nowSec := e.now().UTC().Unix()
	cacheKey := c + ":" + bind.ProgramID + ":" + bind.LedgerID + ":" + pub
	if !force {
		e.cacheMu.RLock()
		lastSync := e.walletLedgerSyncAt[cacheKey]
		e.cacheMu.RUnlock()
		if lastSync > 0 && nowSec-lastSync < walletLedgerTTLSec {
			return e.ListArchivedWalletRounds(ctx, c, walletID, 200)
		}
	}

	pkBytes, err := onchain.Key(pub)
	if err != nil {
		return e.ListArchivedWalletRounds(ctx, c, walletID, 200)
	}
	reqBody, _ := json.Marshal(map[string]any{
		"wallet": hex.EncodeToString(pkBytes[:]),
	})

	urls, isCustom := e.walletLedgerEndpoints(c)
	// The public Devnet archive serves QA only. Its v1 payload has no program identifier.
	if !bind.Enabled || bind.ProgramID == "" || bind.LedgerID == "" || (!isCustom && c == "devnet" && (bind.ProgramID != onchain.WENMiningDevnetQAProgramID || bind.LedgerID != onchain.WENMiningDevnetQALedgerID)) {
		return nil, errors.New("wallet archive unavailable for this mining deployment")
	}
	cli := e.indexerHTTPClient(isCustom)
	var synced bool
	// Keep diagnostics safe for the UI. Never return a request URL, wallet or response body.
	failure := "service unavailable"
	for _, rawURL := range urls {
		clean := strings.TrimSpace(rawURL)
		if clean == "" {
			continue
		}
		if !isCustom {
			if _, vErr := netguard.ValidatePublicHTTPURL(clean, false); vErr != nil {
				continue
			}
		}
		rCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		req, rErr := http.NewRequestWithContext(rCtx, http.MethodPost, clean, bytes.NewReader(reqBody))
		if rErr != nil {
			cancel()
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		if parsedURL, uErr := url.Parse(clean); uErr == nil && parsedURL.Scheme != "" && parsedURL.Host != "" {
			req.Header.Set("Origin", parsedURL.Scheme+"://"+parsedURL.Host)
		}
		resp, dErr := cli.Do(req)
		if dErr != nil {
			failure = "connection failed"
			if errors.Is(dErr, context.DeadlineExceeded) {
				failure = "request timed out"
			}
			cancel()
			continue
		}
		body, bErr := io.ReadAll(io.LimitReader(resp.Body, indexerMaxBodyBytes+1))
		_ = resp.Body.Close()
		cancel()
		if resp.StatusCode != http.StatusOK {
			failure = fmt.Sprintf("HTTP %d", resp.StatusCode)
			continue
		}
		if bErr != nil || len(body) > indexerMaxBodyBytes {
			failure = "incomplete or oversized response"
			continue
		}
		var payload wenWalletLedgerPayload
		if json.Unmarshal(body, &payload) != nil || payload.Schema != wenWalletLedgerSchema || payload.Rounds == nil {
			failure = "invalid response format"
			continue
		}
		if payload.Wallet != hex.EncodeToString(pkBytes[:]) {
			failure = "wallet mismatch"
			continue
		}
		if err := payload.validateRounds(); err != nil {
			failure = err.Error()
			continue
		}
		if len(payload.Rounds) > 0 && e.db != nil {
			tx, txErr := e.db.BeginTx(ctx, nil)
			if txErr != nil {
				return nil, txErr
			}
			defer tx.Rollback()
			stmt, sErr := tx.PrepareContext(ctx, `
INSERT INTO mining_wallet_ledger(cluster, program_id, ledger_id, wallet_pubkey, round_slot, start_sec, payload_json, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(cluster, program_id, ledger_id, wallet_pubkey, round_slot) DO UPDATE SET
  start_sec = excluded.start_sec,
  payload_json = excluded.payload_json,
  updated_at = excluded.updated_at
WHERE (coalesce(json_extract(mining_wallet_ledger.payload_json,'$.completePrincipal'),0)=0
 OR (json_extract(excluded.payload_json,'$.completePrincipal')=1
 AND coalesce(json_extract(excluded.payload_json,'$.returnedIncludesFallback'),0)=coalesce(json_extract(mining_wallet_ledger.payload_json,'$.returnedIncludesFallback'),0)
 AND (json_extract(mining_wallet_ledger.payload_json,'$.satAtoms') IS NULL OR json_extract(excluded.payload_json,'$.satAtoms')=json_extract(mining_wallet_ledger.payload_json,'$.satAtoms'))
 AND (json_extract(mining_wallet_ledger.payload_json,'$.btcAtoms') IS NULL OR json_extract(excluded.payload_json,'$.btcAtoms')=json_extract(mining_wallet_ledger.payload_json,'$.btcAtoms'))
 AND json_extract(excluded.payload_json,'$.stakeLamports')=json_extract(mining_wallet_ledger.payload_json,'$.stakeLamports')
 AND json_extract(excluded.payload_json,'$.returnedLamports')=json_extract(mining_wallet_ledger.payload_json,'$.returnedLamports')))
 AND (coalesce(json_extract(mining_wallet_ledger.payload_json,'$.fallbackPaidLamports'),'0')='0'
 OR json_extract(excluded.payload_json,'$.fallbackPaidLamports')=json_extract(mining_wallet_ledger.payload_json,'$.fallbackPaidLamports'))`)
			if sErr != nil {
				return nil, sErr
			}
			defer stmt.Close()
			for _, r := range payload.Rounds {
				rec := ArchivedWalletRound{
					SatAtoms:                 r.SatAtoms,
					BtcAtoms:                 r.BtcAtoms,
					ReturnedIncludesFallback: r.ReturnedIncludesFallback,
					ReturnComplete:           r.FallbackPaidLamports != "" && r.FallbackPaidLamports != "0" || r.BtcAtoms != "" && r.BtcAtoms != "0",
					CompletePrincipal:        r.CompletePrincipal,
					StakeLamports:            r.StakeLamports,
					ReturnedLamports:         r.ReturnedLamports,
					FallbackPaidLamports:     r.FallbackPaidLamports,
					RangeStakeLamports:       r.RangeStakeLamports,
					RoundSlot:                uint64(r.RoundSlot),
					Start:                    r.Start,
					Phase:                    r.Phase,
					WinningRange:             r.WinningRange,
					WinningLetter:            r.WinningLetter,
					MoveBps:                  r.MoveBps,
					RangeInnerBps:            r.RangeInnerBps,
					RangeOuterBps:            r.RangeOuterBps,
					StakeSOL:                 parseAtomsFloat(r.StakeLamports, 1e9),
					ReturnedSOL:              parseAtomsFloat(r.ReturnedLamports, 1e9),
					ExactStakeSOL:            parseAtomsFloat(r.ExactStakeLamports, 1e9),
					SatAwarded:               parseAtomsFloat(r.SatAtoms, 1e9),
					BtcAwarded:               parseAtomsFloat(r.BtcAtoms, 1e8),
					Entries:                  r.Entries,
					ExactHits:                r.ExactHits,
					FavoriteRange:            r.FavoriteRange,
				}
				for i := 0; i < 5 && i < len(r.RangeStakeLamports); i++ {
					rec.RangeStakeSOL[i] = parseAtomsFloat(r.RangeStakeLamports[i], 1e9)
				}
				rawJSON, mErr := json.Marshal(rec)
				if mErr != nil {
					return nil, mErr
				}
				if _, err := stmt.ExecContext(ctx, c, bind.ProgramID, bind.LedgerID, pub, int64(rec.RoundSlot), rec.Start, string(rawJSON), nowSec); err != nil {
					return nil, err
				}
			}
			if err := stmt.Close(); err != nil {
				return nil, err
			}
			if err := tx.Commit(); err != nil {
				return nil, err
			}
		}
		synced = true
		break
	}
	e.cacheMu.Lock()
	if synced {
		e.walletLedgerSyncAt[cacheKey] = nowSec
	}
	e.cacheMu.Unlock()
	if !synced {
		cached, err := e.ListArchivedWalletRounds(ctx, c, walletID, 200)
		if err != nil {
			return nil, err
		}
		return cached, fmt.Errorf("Archive sync failed (%s). Local history retained.", failure)
	}
	return e.ListArchivedWalletRounds(ctx, c, walletID, 200)
}
