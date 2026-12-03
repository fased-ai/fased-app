package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
)

const (
	jitoSOLMint = "J1toso1uCk3RLmjorhTtrVwY9HJ7X8V9yYac6Y7kGCPn"
	mSOLMint    = "mSoLzYCxHdYgdzU16g5QSh3i5K3z3KZK7ytfqcJm7So"
	infLSTMint  = "5oVNBeEEQvYi1cX3ir8Dx5n1P7pdxydbGF2X4TxVusJm"
	aaplxMint   = "XsbEhLAtcf6HdfpFZ5xEMdqW8nfAvcsP5bdudRLJzJp"
	nvdaxMint   = "Xsc9qvGR1efVDFGLrVsmkzv3qi45LTBjeUKSPmx9qEh"
)

// SolanaDeFiPool describes a curated or live-enriched Solana LP, Lending, or Liquid Staking pool.
type SolanaDeFiPool struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Protocol       string   `json:"protocol"` // meteora | raydium | orca | kamino | jito | marinade | sanctum
	Category       string   `json:"category"` // wen_fcode | meteora | raydium | orca | kamino | lst
	Kind           string   `json:"kind"`     // dlmm_lp | damm_lp | clmm_lp | lending_rwa | lst_stake
	ProgramID      string   `json:"programId"`
	PoolAddress    string   `json:"poolAddress,omitempty"`
	TokenAMint     string   `json:"tokenAMint"`
	TokenASymbol   string   `json:"tokenASymbol"`
	TokenBMint     string   `json:"tokenBMint,omitempty"`
	TokenBSymbol   string   `json:"tokenBSymbol,omitempty"`
	APY            float64  `json:"apy"`
	TVLUSD         float64  `json:"tvlUsd"`
	Volume24hUSD   float64  `json:"volume24hUsd"`
	FeeTierPct     string   `json:"feeTierPct"`
	SupportsRange  bool     `json:"supportsRange"`
	AutopilotModes []string `json:"autopilotModes"` // lp-auto-compound | lp-rebalance-watch | lp-sweep-yield
	Highlight      string   `json:"highlight,omitempty"`
	LiveEnriched   bool     `json:"liveEnriched,omitempty"`
	PreviewOnly    bool     `json:"previewOnly,omitempty"`
}

type SolanaDeFiActionPreviewRequest struct {
	WalletID          string `json:"walletId"`
	PoolID            string `json:"poolId"`
	Action            string `json:"action"` // deposit_lp | withdraw_lp | stake_lst | supply_collateral | claim_fees
	AmountHuman       string `json:"amountHuman"`
	RangeWidthPct     int    `json:"rangeWidthPct,omitempty"` // e.g. 10 = ±10%
	AutopilotStrategy string `json:"autopilotStrategy,omitempty"`
}

type SolanaDeFiActionPrepareRequest struct {
	WalletID            string `json:"walletId"`
	PoolID              string `json:"poolId"`
	Action              string `json:"action"` // deposit_lp | withdraw_lp | stake_lst | supply_collateral | claim_fees
	AmountHuman         string `json:"amountHuman"`
	RangeWidthPct       int    `json:"rangeWidthPct,omitempty"`
	AutopilotStrategy   string `json:"autopilotStrategy,omitempty"`
	SlippageBps         uint32 `json:"slippageBps,omitempty"`
	RawUnsignedTxBase64 string `json:"rawUnsignedTxBase64,omitempty"`
	PositionAddr        string `json:"positionAddr,omitempty"`
	PositionMint        string `json:"positionMint,omitempty"`
	LowerBinID          int32  `json:"lowerBinId,omitempty"`
	UpperBinID          int32  `json:"upperBinId,omitempty"`
	TickLower           int32  `json:"tickLower,omitempty"`
	TickUpper           int32  `json:"tickUpper,omitempty"`
	Liquidity           uint64 `json:"liquidity,omitempty"`
	BpsToRemove         uint16 `json:"bpsToRemove,omitempty"`
}

type SolanaDeFiActionPrepareResponse struct {
	Preview       SolanaDeFiActionPreview `json:"preview"`
	Review        custody.WalletReview    `json:"review"`
	ExecutionPath string                  `json:"executionPath"` // direct_defi_tx | jupiter_lst_swap | devnet_rehearsal_intent
}

type SolanaDeFiTaskDraft struct {
	Title       string `json:"title"`
	Strategy    string `json:"strategy"`
	Cron        string `json:"cron"`
	Description string `json:"description"`
}

type SolanaDeFiActionPreview struct {
	WalletID          string               `json:"walletId"`
	WalletName        string               `json:"walletName"`
	Pool              SolanaDeFiPool       `json:"pool"`
	Action            string               `json:"action"`
	AmountHuman       string               `json:"amountHuman"`
	EstimatedUSD      float64              `json:"estimatedUsd"`
	EstDailyYieldUSD  float64              `json:"estDailyYieldUsd"`
	EstAnnualYieldUSD float64              `json:"estAnnualYieldUsd"`
	RangeSummary      string               `json:"rangeSummary,omitempty"`
	EstimatedFeeSOL   string               `json:"estimatedFeeSol"`
	RouteSummary      string               `json:"routeSummary"`
	AutopilotDraft    *SolanaDeFiTaskDraft `json:"autopilotDraft,omitempty"`
	Ready             bool                 `json:"ready"`
}

type WalletDeFiPosition struct {
	PoolID       string  `json:"poolId"`
	PoolName     string  `json:"poolName"`
	Protocol     string  `json:"protocol"`
	Kind         string  `json:"kind"`
	Mint         string  `json:"mint"`
	PositionAddr string  `json:"positionAddr,omitempty"`
	Symbol       string  `json:"symbol"`
	AmountHuman  string  `json:"amountHuman"`
	ValueUSD     float64 `json:"valueUsd"`
	EstAPY       float64 `json:"estApy"`
}

var (
	defiCacheMu      sync.Mutex
	defiCachePools   []SolanaDeFiPool
	defiCacheFetched time.Time
)

func curatedSolanaDeFiPools() []SolanaDeFiPool {
	wensatMint, _ := onchain.WENMiningMintPDA(custody.EffectiveDevnetProgramID(), custody.EffectiveDevnetLedgerID())
	if wensatMint == "" {
		wensatMint, _ = onchain.WENMiningMintPDA(onchain.WENMiningDevnetProgramID, onchain.WENMiningDevnetLedgerID)
	}
	return []SolanaDeFiPool{
		{
			ID:             "meteora-wensat-sol",
			Name:           "WENSAT / SOL",
			Protocol:       "meteora",
			Category:       "wen_fcode",
			Kind:           "dlmm_lp",
			ProgramID:      onchain.MeteoraDLMMProgram,
			TokenAMint:     nonEmpty(wensatMint, onchain.SOL),
			TokenASymbol:   "WENSAT",
			TokenBMint:     onchain.SOL,
			TokenBSymbol:   "SOL",
			APY:            0,
			TVLUSD:         0,
			Volume24hUSD:   0,
			FeeTierPct:     "0.25%",
			SupportsRange:  true,
			AutopilotModes: []string{"lp-auto-compound", "lp-rebalance-watch", "lp-sweep-yield"},
			Highlight:      "WEN Ecosystem (Pre-Launch)",
			PreviewOnly:    true,
		},
		{
			ID:             "meteora-fcode-sol",
			Name:           "FCOD / SOL",
			Protocol:       "meteora",
			Category:       "wen_fcode",
			Kind:           "damm_lp",
			ProgramID:      onchain.MeteoraDAMMProgram,
			TokenAMint:     "",
			TokenASymbol:   "FCOD",
			TokenBMint:     onchain.SOL,
			TokenBSymbol:   "SOL",
			APY:            0,
			TVLUSD:         0,
			Volume24hUSD:   0,
			FeeTierPct:     "0.25%",
			SupportsRange:  true,
			AutopilotModes: []string{"lp-auto-compound", "lp-sweep-yield"},
			Highlight:      "FCOD Ecosystem (Pre-Launch)",
			PreviewOnly:    true,
		},
		{
			ID:             "meteora-sol-usdc-dlmm",
			Name:           "SOL / USDC DLMM",
			Protocol:       "meteora",
			Category:       "meteora",
			Kind:           "dlmm_lp",
			ProgramID:      onchain.MeteoraDLMMProgram,
			PoolAddress:    onchain.MeteoraMainnetSOLUSDCDLMM,
			TokenAMint:     onchain.SOL,
			TokenASymbol:   "SOL",
			TokenBMint:     onchain.USDC,
			TokenBSymbol:   "USDC",
			APY:            28.4,
			TVLUSD:         24_500_000,
			Volume24hUSD:   41_200_000,
			FeeTierPct:     "0.04%",
			SupportsRange:  true,
			AutopilotModes: []string{"lp-auto-compound", "lp-rebalance-watch", "lp-sweep-yield"},
		},
		{
			ID:             "raydium-sol-usdc-clmm",
			Name:           "SOL / USDC CLMM",
			Protocol:       "raydium",
			Category:       "raydium",
			Kind:           "clmm_lp",
			ProgramID:      onchain.RaydiumCLMMProgram,
			PoolAddress:    onchain.RaydiumMainnetSOLUSDCCLMM,
			TokenAMint:     onchain.SOL,
			TokenASymbol:   "SOL",
			TokenBMint:     onchain.USDC,
			TokenBSymbol:   "USDC",
			APY:            24.1,
			TVLUSD:         48_900_000,
			Volume24hUSD:   68_500_000,
			FeeTierPct:     "0.04%",
			SupportsRange:  true,
			AutopilotModes: []string{"lp-auto-compound", "lp-rebalance-watch"},
		},
		{
			ID:             "orca-sol-usdc-whirlpool",
			Name:           "SOL / USDC Whirlpool",
			Protocol:       "orca",
			Category:       "orca",
			Kind:           "clmm_lp",
			ProgramID:      onchain.OrcaWhirlpoolProgram,
			PoolAddress:    onchain.OrcaMainnetSOLUSDCWhirl,
			TokenAMint:     onchain.SOL,
			TokenASymbol:   "SOL",
			TokenBMint:     onchain.USDC,
			TokenBSymbol:   "USDC",
			APY:            21.6,
			TVLUSD:         32_400_000,
			Volume24hUSD:   39_100_000,
			FeeTierPct:     "0.04%",
			SupportsRange:  true,
			AutopilotModes: []string{"lp-auto-compound", "lp-rebalance-watch"},
		},
		{
			ID:             "kamino-usdc-lend",
			Name:           "Kamino USDC Lending Vault",
			Protocol:       "kamino",
			Category:       "kamino",
			Kind:           "lending_rwa",
			ProgramID:      onchain.KaminoLendProgram,
			PoolAddress:    onchain.KaminoMainnetUSDCReserve,
			TokenAMint:     onchain.USDC,
			TokenASymbol:   "USDC",
			APY:            8.9,
			TVLUSD:         310_000_000,
			Volume24hUSD:   18_400_000,
			FeeTierPct:     "0.00%",
			SupportsRange:  false,
			AutopilotModes: []string{"lp-sweep-yield"},
		},
		{
			ID:             "kamino-rwa-xstocks-vault",
			Name:           "xStocks RWA Collateral (NVDAx / AAPLx → USDC)",
			Protocol:       "kamino",
			Category:       "kamino",
			Kind:           "lending_rwa",
			ProgramID:      onchain.KaminoLendProgram,
			PoolAddress:    onchain.KaminoMainnetMarket,
			TokenAMint:     nvdaxMint,
			TokenASymbol:   "NVDAx",
			TokenBMint:     onchain.USDC,
			TokenBSymbol:   "USDC",
			APY:            6.4,
			TVLUSD:         42_000_000,
			Volume24hUSD:   5_200_000,
			FeeTierPct:     "0.00%",
			SupportsRange:  false,
			AutopilotModes: []string{"lp-sweep-yield"},
			Highlight:      "RWA Collateral",
		},
		{
			ID:             "jito-jitosol-lst",
			Name:           "JitoSOL MEV Staking",
			Protocol:       "jito",
			Category:       "lst",
			Kind:           "lst_stake",
			ProgramID:      onchain.JitoStakePoolProgram,
			PoolAddress:    onchain.JitoMainnetStakePool,
			TokenAMint:     jitoSOLMint,
			TokenASymbol:   "JitoSOL",
			TokenBMint:     onchain.SOL,
			TokenBSymbol:   "SOL",
			APY:            7.8,
			TVLUSD:         2_150_000_000,
			Volume24hUSD:   44_000_000,
			FeeTierPct:     "0.00%",
			SupportsRange:  false,
			AutopilotModes: []string{"lp-sweep-yield"},
		},
		{
			ID:             "marinade-msol-lst",
			Name:           "Marinade mSOL Liquid Stake",
			Protocol:       "marinade",
			Category:       "lst",
			Kind:           "lst_stake",
			ProgramID:      onchain.MarinadeFinanceProgram,
			PoolAddress:    onchain.MarinadeMainnetState,
			TokenAMint:     mSOLMint,
			TokenASymbol:   "mSOL",
			TokenBMint:     onchain.SOL,
			TokenBSymbol:   "SOL",
			APY:            7.3,
			TVLUSD:         980_000_000,
			Volume24hUSD:   19_200_000,
			FeeTierPct:     "0.00%",
			SupportsRange:  false,
			AutopilotModes: []string{"lp-sweep-yield"},
		},
		{
			ID:             "sanctum-inf-lst",
			Name:           "Sanctum INF Infinity Pool",
			Protocol:       "sanctum",
			Category:       "lst",
			Kind:           "lst_stake",
			ProgramID:      onchain.SanctumRouterProgram,
			PoolAddress:    onchain.SanctumRouterProgram,
			TokenAMint:     infLSTMint,
			TokenASymbol:   "INF",
			TokenBMint:     onchain.SOL,
			TokenBSymbol:   "SOL",
			APY:            8.4,
			TVLUSD:         340_000_000,
			Volume24hUSD:   12_800_000,
			FeeTierPct:     "0.01%",
			SupportsRange:  false,
			AutopilotModes: []string{"lp-sweep-yield"},
		},
	}
}

func (s *Store) ListSolanaDeFiPools(ctx context.Context, category, query string) []SolanaDeFiPool {
	defiCacheMu.Lock()
	cached := defiCachePools
	fresh := len(cached) > 0 && time.Since(defiCacheFetched) < 60*time.Second
	defiCacheMu.Unlock()

	var pools []SolanaDeFiPool
	if fresh {
		pools = make([]SolanaDeFiPool, len(cached))
		copy(pools, cached)
	} else {
		pools = curatedSolanaDeFiPools()
		// Optional live pool enrichment across Meteora, Raydium, Orca, and Sanctum when live networking is enabled.
		if !s.providerFixture {
			s.enrichDeFiPoolsLive(ctx, pools)
		}
		defiCacheMu.Lock()
		defiCachePools = make([]SolanaDeFiPool, len(pools))
		copy(defiCachePools, pools)
		defiCacheFetched = time.Now()
		defiCacheMu.Unlock()
	}

	cat := strings.ToLower(strings.TrimSpace(category))
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]SolanaDeFiPool, 0, len(pools))
	for _, p := range pools {
		if cat != "" && cat != "all" && p.Category != cat && p.Protocol != cat {
			continue
		}
		if q != "" {
			hay := strings.ToLower(p.Name + " " + p.Protocol + " " + p.TokenASymbol + " " + p.TokenBSymbol + " " + p.Highlight)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, p)
	}
	return out
}

func (s *Store) enrichDeFiPoolsLive(ctx context.Context, pools []SolanaDeFiPool) {
	client := s.sharedPublicHTTPClient(4*time.Second, netguard.RefuseRedirects)
	fetchJSON := func(u string, out any) bool {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return false
		}
		req.Header.Set("Accept", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return false
		}
		return json.Unmarshal(raw, out) == nil
	}
	for i := range pools {
		if pools[i].PreviewOnly || pools[i].PoolAddress == "" {
			continue
		}
		switch pools[i].Protocol {
		case "meteora":
			var parsed struct {
				Liquidity      string  `json:"liquidity"`
				TradeVolume24h float64 `json:"trade_volume_24h"`
				APY            float64 `json:"apy"`
				APR            float64 `json:"apr"`
			}
			if fetchJSON("https://dlmm-api.meteora.ag/pair/"+pools[i].PoolAddress, &parsed) {
				if tvl, err := strconv.ParseFloat(parsed.Liquidity, 64); err == nil && tvl > 0 {
					pools[i].TVLUSD = tvl
					pools[i].LiveEnriched = true
				}
				if parsed.TradeVolume24h > 0 {
					pools[i].Volume24hUSD = parsed.TradeVolume24h
				}
				if parsed.APY > 0 && parsed.APY < 5000 {
					pools[i].APY = parsed.APY
				} else if parsed.APR > 0 && parsed.APR < 5000 {
					pools[i].APY = parsed.APR
				}
			}
		case "raydium":
			var parsed struct {
				Data []struct {
					TVL float64 `json:"tvl"`
					Day struct {
						Volume float64 `json:"volume"`
						APR    float64 `json:"apr"`
					} `json:"day"`
				} `json:"data"`
			}
			if fetchJSON("https://api-v3.raydium.io/pools/info/ids?ids="+pools[i].PoolAddress, &parsed) && len(parsed.Data) > 0 {
				d := parsed.Data[0]
				if d.TVL > 0 {
					pools[i].TVLUSD = d.TVL
					pools[i].LiveEnriched = true
				}
				if d.Day.Volume > 0 {
					pools[i].Volume24hUSD = d.Day.Volume
				}
				if d.Day.APR > 0 && d.Day.APR < 5000 {
					pools[i].APY = d.Day.APR
				}
			}
		case "orca":
			var parsed struct {
				Data struct {
					TVLUsdc string `json:"tvlUsdc"`
					Stats   struct {
						H24 struct {
							Volume string `json:"volume"`
							Yield  string `json:"yieldOverTvl"`
						} `json:"24h"`
					} `json:"stats"`
				} `json:"data"`
			}
			if fetchJSON("https://api.orca.so/v2/solana/pools/"+pools[i].PoolAddress, &parsed) {
				if tvl, err := strconv.ParseFloat(parsed.Data.TVLUsdc, 64); err == nil && tvl > 0 {
					pools[i].TVLUSD = tvl
					pools[i].LiveEnriched = true
				}
				if vol, err := strconv.ParseFloat(parsed.Data.Stats.H24.Volume, 64); err == nil && vol > 0 {
					pools[i].Volume24hUSD = vol
				}
				if y, err := strconv.ParseFloat(parsed.Data.Stats.H24.Yield, 64); err == nil && y > 0 {
					apy := y * 365 * 100
					if apy < 5000 {
						pools[i].APY = apy
					}
				}
			}
		case "jito", "marinade", "sanctum":
			var parsed struct {
				APYs map[string]float64 `json:"apys"`
			}
			if fetchJSON("https://extra-api.sanctum.so/v1/apy/latest?lst="+pools[i].TokenAMint, &parsed) {
				if apy, ok := parsed.APYs[pools[i].TokenAMint]; ok && apy > 0 && apy < 5 {
					pools[i].APY = apy * 100.0
					pools[i].LiveEnriched = true
				}
			}
		}
	}
}

func (s *Store) PreviewSolanaDeFiAction(ctx context.Context, req SolanaDeFiActionPreviewRequest) (SolanaDeFiActionPreview, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return SolanaDeFiActionPreview{}, errors.New("custody signer unavailable")
	}
	w, err := svc.GetWallet(ctx, strings.TrimSpace(req.WalletID))
	if err != nil {
		return SolanaDeFiActionPreview{}, err
	}
	if w.Policy.Frozen {
		return SolanaDeFiActionPreview{}, errors.New("wallet is frozen — unfreeze before DeFi pool operations")
	}

	var target *SolanaDeFiPool
	for _, p := range s.ListSolanaDeFiPools(ctx, "", "") {
		if p.ID == strings.TrimSpace(req.PoolID) {
			cp := p
			target = &cp
			break
		}
	}
	if target == nil {
		return SolanaDeFiActionPreview{}, errors.New("DeFi pool not found")
	}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "deposit_lp", "withdraw_lp", "stake_lst", "supply_collateral", "claim_fees":
	default:
		switch target.Kind {
		case "lst_stake":
			action = "stake_lst"
		case "lending_rwa":
			action = "supply_collateral"
		default:
			action = "deposit_lp"
		}
	}

	amtStr := strings.TrimSpace(req.AmountHuman)
	var amt float64
	if action == "claim_fees" && (amtStr == "" || amtStr == "0") {
		amt = 0
		amtStr = "0"
	} else {
		parsedAmt, pErr := strconv.ParseFloat(amtStr, 64)
		if pErr != nil || parsedAmt <= 0 {
			return SolanaDeFiActionPreview{}, errors.New("amountHuman must be positive")
		}
		amt = parsedAmt
	}

	// Estimate USD value cleanly (stablecoins ~ $1, SOL/LST ~ live or $150 estimate).
	unitUSD := 150.0
	if target.TokenASymbol == "USDC" {
		unitUSD = 1.0
	} else if target.TokenASymbol == "WENSAT" || target.TokenASymbol == "FCOD" {
		unitUSD = 1.0
	} else if !s.providerFixture {
		if eng, tErr := s.solTokens(); tErr == nil && eng != nil {
			if pm := eng.FetchPrices(ctx, []string{target.TokenAMint}); pm[target.TokenAMint].USDPrice > 0 {
				unitUSD = pm[target.TokenAMint].USDPrice
			}
		}
	}
	estUSD := amt * unitUSD
	estAnnual := estUSD * (target.APY / 100.0)
	estDaily := estAnnual / 365.0

	rangeSummary := ""
	if target.SupportsRange {
		wPct := req.RangeWidthPct
		if wPct <= 0 || wPct > 80 {
			wPct = 10
		}
		rangeSummary = fmt.Sprintf("±%d%% concentrated bin range around active spot", wPct)
	}

	var draft *SolanaDeFiTaskDraft
	auto := strings.ToLower(strings.TrimSpace(req.AutopilotStrategy))
	switch auto {
	case "lp-auto-compound":
		draft = &SolanaDeFiTaskDraft{
			Title:       fmt.Sprintf("Auto-Compound %s (%s)", target.Name, strings.ToUpper(target.Protocol)),
			Strategy:    auto,
			Cron:        "0 */6 * * *",
			Description: fmt.Sprintf("Every 6h claim fees from %s and compound back into LP while respecting wallet daily caps.", target.Name),
		}
	case "lp-rebalance-watch":
		draft = &SolanaDeFiTaskDraft{
			Title:       fmt.Sprintf("Rebalance Watch: %s", target.Name),
			Strategy:    auto,
			Cron:        "*/15 * * * *",
			Description: fmt.Sprintf("Check %s active range every 15m; alert or re-center when spot exits configured bins.", target.Name),
		}
	case "lp-sweep-yield":
		draft = &SolanaDeFiTaskDraft{
			Title:       fmt.Sprintf("Sweep Yield → Vault: %s", target.Name),
			Strategy:    auto,
			Cron:        "0 0 * * *",
			Description: fmt.Sprintf("Daily harvest yield from %s and sweep profits directly to Vault (or Privacy Ring Vault).", target.Name),
		}
	}

	return SolanaDeFiActionPreview{
		WalletID:          w.ID,
		WalletName:        w.Name,
		Pool:              *target,
		Action:            action,
		AmountHuman:       amtStr,
		EstimatedUSD:      estUSD,
		EstDailyYieldUSD:  estDaily,
		EstAnnualYieldUSD: estAnnual,
		RangeSummary:      rangeSummary,
		EstimatedFeeSOL:   "0.00205",
		RouteSummary:      fmt.Sprintf("%s → %s (%s, %s fee)", w.Name, target.Name, strings.ToUpper(target.Protocol), target.FeeTierPct),
		AutopilotDraft:    draft,
		Ready:             true,
	}, nil
}

func defiTokenDecimals(mint, symbol string) uint8 {
	switch strings.TrimSpace(mint) {
	case onchain.SOL, jitoSOLMint, mSOLMint, infLSTMint:
		return 9
	case onchain.USDC:
		return 6
	}
	if strings.EqualFold(strings.TrimSpace(symbol), "SOL") {
		return 9
	}
	return 6
}

func (s *Store) PrepareSolanaDeFiAction(ctx context.Context, req SolanaDeFiActionPrepareRequest) (SolanaDeFiActionPrepareResponse, error) {
	prev, err := s.PreviewSolanaDeFiAction(ctx, SolanaDeFiActionPreviewRequest{
		WalletID:          req.WalletID,
		PoolID:            req.PoolID,
		Action:            req.Action,
		AmountHuman:       req.AmountHuman,
		RangeWidthPct:     req.RangeWidthPct,
		AutopilotStrategy: req.AutopilotStrategy,
	})
	if err != nil {
		return SolanaDeFiActionPrepareResponse{}, err
	}
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return SolanaDeFiActionPrepareResponse{}, errors.New("custody signer unavailable")
	}
	w, err := svc.GetWallet(ctx, prev.WalletID)
	if err != nil {
		return SolanaDeFiActionPrepareResponse{}, err
	}
	if s.isGlobalKillActive(ctx) {
		return SolanaDeFiActionPrepareResponse{}, errGlobalKillSwitchActive
	}
	if err := s.checkMainnetCustodyAllowed(ctx, svc, w.ID); err != nil {
		return SolanaDeFiActionPrepareResponse{}, err
	}

	rawTx := strings.TrimSpace(req.RawUnsignedTxBase64)
	if prev.Pool.Protocol == "orca" && prev.Action == "deposit_lp" && rawTx == "" {
		return SolanaDeFiActionPrepareResponse{}, errors.New("Orca Whirlpool deposit_lp is not yet supported; use withdraw_lp or claim_fees on existing positions")
	}
	isMainnetLive := !s.providerFixture && strings.EqualFold(strings.TrimSpace(w.RPC.Cluster), "mainnet-beta")
	slipBps := req.SlippageBps
	if slipBps == 0 || slipBps > 1000 {
		slipBps = 50 // 0.50% default slippage protection
	}
	var builtExecPath string
	var minOutRaw uint64

	// Native pure-Go Mainnet DeFi builders (zero third-party SDKs, strictly validated inside fased-signer):
	//   - Jito Stake Pool: live StakePool read via wallet RPC -> DepositSolWithSlippage(25) / WithdrawSolWithSlippage(26)
	//   - Marinade Finance: live State read via wallet RPC -> deposit / liquid_unstake
	//   - Meteora DLMM: live pair metadata + PDA existence check -> deposit_lp / withdraw_lp / claim_fees
	//   - Kamino Lend: live Reserve + Obligation PDA read via wallet RPC -> supply_collateral / withdraw_lp
	//   - Raydium CLMM: live pool vaults/config -> open_position_with_token22_nft / decrease_liquidity_v2
	//   - Orca Whirlpools: live pool vaults/ticks -> update_fees_and_rewards + collect_fees_v2 / decrease_liquidity_v2
	//   - Sanctum INF (or LST fallback): atomic Jupiter SOL <-> LST route via onchain.ValidateInstructions
	if isMainnetLive && rawTx == "" {
		if prev.Pool.PreviewOnly {
			return SolanaDeFiActionPrepareResponse{}, errors.New("this ecosystem pool is pre-launch preview-only until its Mainnet pool address is published")
		}
		_, ownerPK, pkErr := custody.ValidateSolanaPublicAddress(w.PublicKey)
		if pkErr != nil {
			return SolanaDeFiActionPrepareResponse{}, pkErr
		}
		liveBH, _, bhErr := svc.ReadWalletRecentBlockhashRPC(ctx, w.ID)
		if bhErr != nil {
			return SolanaDeFiActionPrepareResponse{}, fmt.Errorf("fetch live Mainnet blockhash: %w", bhErr)
		}
		switch {
		case prev.Pool.Protocol == "jito" && (prev.Action == "stake_lst" || prev.Action == "withdraw_lp"):
			if acctRes, aErr := svc.ReadWalletAccountsRPC(ctx, w.ID, []string{prev.Pool.PoolAddress}); aErr == nil && len(acctRes.Accounts) == 1 && len(acctRes.Accounts[0]) >= 274 {
				if jp, dErr := onchain.DecodeJitoStakePoolAccount(prev.Pool.PoolAddress, acctRes.Accounts[0]); dErr == nil {
					amtRaw, pErr := custody.ParseHumanAmountToRaw(prev.AmountHuman, 9)
					if pErr == nil && amtRaw > 0 {
						var msgBytes []byte
						var bErr error
						if prev.Action == "stake_lst" {
							_, minOutRaw = onchain.QuoteJitoDepositOut(jp, amtRaw, slipBps)
							msgBytes, bErr = onchain.BuildJitoDepositSolWithSlippageMessage(onchain.JitoStakeParams{
								Owner: ownerPK, Blockhash: liveBH, Pool: jp, AmountIn: amtRaw, MinAmountOut: minOutRaw, CreateATA: true,
							})
						} else {
							_, minOutRaw = onchain.QuoteJitoWithdrawOut(jp, amtRaw, slipBps)
							msgBytes, bErr = onchain.BuildJitoWithdrawSolWithSlippageMessage(onchain.JitoStakeParams{
								Owner: ownerPK, Blockhash: liveBH, Pool: jp, AmountIn: amtRaw, MinAmountOut: minOutRaw,
							})
						}
						if bErr == nil {
							if b64, wErr := onchain.WrapUnsignedLegacyMessagePacket(msgBytes, 1); wErr == nil {
								rawTx = b64
								builtExecPath = "native_jito_stake_pool"
							}
						}
					}
				}
			}
		case prev.Pool.Protocol == "marinade" && (prev.Action == "stake_lst" || prev.Action == "withdraw_lp"):
			stCfg := onchain.DefaultMainnetMarinadeState()
			if acctRes, aErr := svc.ReadWalletAccountsRPC(ctx, w.ID, []string{prev.Pool.PoolAddress}); aErr == nil && len(acctRes.Accounts) == 1 && len(acctRes.Accounts[0]) >= 136 {
				if dec, dErr := onchain.DecodeMarinadeStateAccount(prev.Pool.PoolAddress, acctRes.Accounts[0]); dErr == nil {
					stCfg = dec
				}
			}
			if amtRaw, pErr := custody.ParseHumanAmountToRaw(prev.AmountHuman, 9); pErr == nil && amtRaw > 0 {
				var msgBytes []byte
				var bErr error
				if prev.Action == "stake_lst" {
					msgBytes, bErr = onchain.BuildMarinadeDepositMessage(onchain.MarinadeTxParams{
						Owner: ownerPK, Blockhash: liveBH, State: stCfg, AmountIn: amtRaw, CreateATA: true,
					})
				} else {
					msgBytes, bErr = onchain.BuildMarinadeLiquidUnstakeMessage(onchain.MarinadeTxParams{
						Owner: ownerPK, Blockhash: liveBH, State: stCfg, AmountIn: amtRaw,
					})
				}
				if bErr == nil {
					if b64, wErr := onchain.WrapUnsignedLegacyMessagePacket(msgBytes, 1); wErr == nil {
						rawTx = b64
						builtExecPath = "native_marinade_lst"
					}
				}
			}
		case prev.Pool.Protocol == "meteora" && prev.Pool.Kind == "dlmm_lp" && prev.Pool.PoolAddress != "":
			if meta, mErr := s.fetchMeteoraDLMMPoolMeta(ctx, prev.Pool.PoolAddress); mErr == nil {
				width := int32(20)
				if req.RangeWidthPct >= 2 && req.RangeWidthPct <= 60 {
					width = int32(req.RangeWidthPct)
				}
				lowerBin := meta.ActiveID - width/2
				upperBin := lowerBin + width - 1
				if req.LowerBinID != 0 || req.UpperBinID != 0 {
					lowerBin = req.LowerBinID
					upperBin = req.UpperBinID
					if upperBin >= lowerBin && upperBin-lowerBin+1 <= 69 {
						width = upperBin - lowerBin + 1
					}
				}
				posAddr := strings.TrimSpace(req.PositionAddr)
				if posAddr == "" {
					posAddr, _ = onchain.DeriveMeteoraDLMMPositionPDA(meta.LbPair, ownerPK, lowerBin, width)
				}
				switch prev.Action {
				case "deposit_lp":
					amtRaw, pErr := custody.ParseHumanAmountToRaw(prev.AmountHuman, defiTokenDecimals(prev.Pool.TokenAMint, prev.Pool.TokenASymbol))
					if pErr == nil && amtRaw > 0 {
						skipInit := false
						if posAddr != "" {
							if posRes, pAccErr := svc.ReadWalletAccountsRPC(ctx, w.ID, []string{posAddr}); pAccErr == nil && len(posRes.Accounts) == 1 && len(posRes.Accounts[0]) > 0 {
								skipInit = true
							}
						}
						var amtX, amtY uint64
						if meta.MintX == prev.Pool.TokenAMint {
							amtX = amtRaw
						} else {
							amtY = amtRaw
						}
						if msgBytes, bErr := onchain.BuildMeteoraDLMMAddLiquidityPDAMessage(onchain.MeteoraDLMMAddLiquidityParams{
							Owner: ownerPK, Blockhash: liveBH, Pool: meta,
							AmountX: amtX, AmountY: amtY, LowerBinID: lowerBin, Width: width,
							MaxActiveBinSlippage: 10, SkipInitPosition: skipInit,
						}); bErr == nil {
							if b64, wErr := onchain.WrapUnsignedLegacyMessagePacket(msgBytes, 1); wErr == nil {
								rawTx = b64
								builtExecPath = "native_meteora_dlmm"
							}
						}
					}
				case "withdraw_lp":
					if posAddr != "" {
						bps := req.BpsToRemove
						if bps == 0 || bps > 10_000 {
							bps = 10_000
						}
						if msgBytes, bErr := onchain.BuildMeteoraDLMMRemoveLiquidityMessage(ownerPK, liveBH, meta, posAddr, lowerBin, upperBin, bps, 0, 0); bErr == nil {
							if b64, wErr := onchain.WrapUnsignedLegacyMessagePacket(msgBytes, 1); wErr == nil {
								rawTx = b64
								builtExecPath = "native_meteora_dlmm"
							}
						}
					}
				case "claim_fees":
					if posAddr != "" {
						if msgBytes, bErr := onchain.BuildMeteoraDLMMClaimFeeMessage(ownerPK, liveBH, meta, posAddr, lowerBin, upperBin, 0, 0); bErr == nil {
							if b64, wErr := onchain.WrapUnsignedLegacyMessagePacket(msgBytes, 1); wErr == nil {
								rawTx = b64
								builtExecPath = "native_meteora_dlmm"
							}
						}
					}
				}
			}
		case prev.Pool.Protocol == "kamino" && (prev.Action == "supply_collateral" || prev.Action == "withdraw_lp") && prev.Pool.PoolAddress != "":
			obligAddr, oErr := onchain.DeriveKaminoVanillaObligationPDA(ownerPK, onchain.KaminoMainnetMarket)
			if oErr == nil {
				if acctRes, aErr := svc.ReadWalletAccountsRPC(ctx, w.ID, []string{prev.Pool.PoolAddress, obligAddr}); aErr == nil && len(acctRes.Accounts) == 2 && len(acctRes.Accounts[0]) >= 5256 {
					if kp, dErr := onchain.DecodeKaminoReserveAccount(prev.Pool.PoolAddress, acctRes.Accounts[0]); dErr == nil {
						amtRaw, pErr := custody.ParseHumanAmountToRaw(prev.AmountHuman, defiTokenDecimals(kp.LiquidityMint, prev.Pool.TokenASymbol))
						if pErr == nil && amtRaw > 0 {
							kp.Owner = ownerPK
							kp.Blockhash = liveBH
							kp.Amount = amtRaw
							kp.InitObligation = len(acctRes.Accounts[1]) == 0
							var msgBytes []byte
							var bErr error
							if prev.Action == "supply_collateral" {
								msgBytes, bErr = onchain.BuildKaminoSupplyV2Message(kp)
							} else {
								msgBytes, bErr = onchain.BuildKaminoWithdrawV2Message(kp)
							}
							if bErr == nil {
								if b64, wErr := onchain.WrapUnsignedLegacyMessagePacket(msgBytes, 1); wErr == nil {
									rawTx = b64
									builtExecPath = "native_kamino_lend"
								}
							}
						}
					}
				}
			}
		case prev.Pool.Protocol == "raydium" && prev.Pool.Kind == "clmm_lp" && prev.Pool.PoolAddress != "":
			if meta, mErr := s.fetchRaydiumCLMMPoolMeta(ctx, prev.Pool.PoolAddress); mErr == nil {
				spacing := meta.TickSpacing
				if spacing <= 0 {
					spacing = 10
				}
				tickLo, tickHi := req.TickLower, req.TickUpper
				if tickLo == 0 && tickHi == 0 {
					span := int32(1000)
					if req.RangeWidthPct >= 2 && req.RangeWidthPct <= 80 {
						span = int32(req.RangeWidthPct * 100)
					}
					center := (meta.CurrentTick / spacing) * spacing
					tickLo = ((center - span) / spacing) * spacing
					tickHi = ((center + span) / spacing) * spacing
				}
				switch prev.Action {
				case "deposit_lp":
					amtRaw, pErr := custody.ParseHumanAmountToRaw(prev.AmountHuman, defiTokenDecimals(prev.Pool.TokenAMint, prev.Pool.TokenASymbol))
					if pErr == nil && amtRaw > 0 {
						var amt0, amt1 uint64
						if meta.Mint0 == prev.Pool.TokenAMint {
							amt0 = amtRaw
						} else {
							amt1 = amtRaw
						}
						liq := req.Liquidity
						if liq == 0 {
							liq = amtRaw
						}
						if pktB64, _, bErr := onchain.BuildRaydiumCLMMOpenPositionNFTPacket(onchain.CLMMLiquidityParams{
							Owner: ownerPK, Blockhash: liveBH, PoolAddress: prev.Pool.PoolAddress,
							TokenVault0: meta.Vault0, TokenVault1: meta.Vault1,
							Mint0: meta.Mint0, Mint1: meta.Mint1,
							TickLower: tickLo, TickUpper: tickHi, TickSpacing: spacing,
							Liquidity: liq, Amount0Bound: amt0, Amount1Bound: amt1,
						}); bErr == nil {
							rawTx = pktB64
							builtExecPath = "native_raydium_clmm"
						}
					}
				case "withdraw_lp", "claim_fees":
					posMint := strings.TrimSpace(req.PositionMint)
					if posMint == "" {
						return SolanaDeFiActionPrepareResponse{}, errors.New("Raydium CLMM withdraw/claim requires positionMint (select an open LP Position NFT)")
					}
					liq := req.Liquidity
					if prev.Action == "claim_fees" {
						liq = 0
					}
					if msgBytes, bErr := onchain.BuildRaydiumCLMMDecreaseLiquidityV2Message(onchain.CLMMLiquidityParams{
						Owner: ownerPK, Blockhash: liveBH, PoolAddress: prev.Pool.PoolAddress,
						PositionAddr: strings.TrimSpace(req.PositionAddr), PositionMint: posMint,
						TokenVault0: meta.Vault0, TokenVault1: meta.Vault1,
						Mint0: meta.Mint0, Mint1: meta.Mint1,
						TickLower: tickLo, TickUpper: tickHi, TickSpacing: spacing,
						Liquidity: liq,
					}); bErr == nil {
						if b64, wErr := onchain.WrapUnsignedLegacyMessagePacket(msgBytes, 1); wErr == nil {
							rawTx = b64
							builtExecPath = "native_raydium_clmm"
						}
					}
				}
			}
		case prev.Pool.Protocol == "orca" && prev.Pool.Kind == "clmm_lp" && prev.Pool.PoolAddress != "":
			if meta, mErr := s.fetchOrcaWhirlpoolMeta(ctx, prev.Pool.PoolAddress); mErr == nil {
				spacing := meta.TickSpacing
				if spacing <= 0 {
					spacing = 64
				}
				tickLo, tickHi := req.TickLower, req.TickUpper
				if tickLo == 0 && tickHi == 0 {
					center := (meta.CurrentTick / spacing) * spacing
					tickLo = center - spacing*10
					tickHi = center + spacing*10
				}
				posMint := strings.TrimSpace(req.PositionMint)
				posAddr := strings.TrimSpace(req.PositionAddr)
				if posAddr == "" && posMint != "" {
					if _, pmPK, pmErr := custody.ValidateSolanaPublicAddress(posMint); pmErr == nil {
						posAddr, _, _ = onchain.FindProgramAddress(onchain.OrcaWhirlpoolProgram, []byte("position"), pmPK[:])
					}
				}
				switch prev.Action {
				case "claim_fees":
					if posMint == "" || posAddr == "" {
						return SolanaDeFiActionPrepareResponse{}, errors.New("Orca Whirlpool claim_fees requires positionMint (select an open Whirlpool Position NFT)")
					}
					if msgBytes, bErr := onchain.BuildOrcaWhirlpoolCollectFeesV2Message(onchain.CLMMLiquidityParams{
						Owner: ownerPK, Blockhash: liveBH, PoolAddress: prev.Pool.PoolAddress,
						PositionAddr: posAddr, PositionMint: posMint,
						TokenVault0: meta.Vault0, TokenVault1: meta.Vault1,
						Mint0: meta.Mint0, Mint1: meta.Mint1,
						TickLower: tickLo, TickUpper: tickHi, TickSpacing: spacing,
					}); bErr == nil {
						if b64, wErr := onchain.WrapUnsignedLegacyMessagePacket(msgBytes, 1); wErr == nil {
							rawTx = b64
							builtExecPath = "native_orca_whirlpool"
						}
					}
				case "withdraw_lp":
					if posMint == "" || posAddr == "" {
						return SolanaDeFiActionPrepareResponse{}, errors.New("Orca Whirlpool withdraw_lp requires positionMint and liquidity > 0")
					}
					liq := req.Liquidity
					if liq == 0 {
						if parsed, pErr := custody.ParseHumanAmountToRaw(prev.AmountHuman, defiTokenDecimals(prev.Pool.TokenAMint, prev.Pool.TokenASymbol)); pErr == nil {
							liq = parsed
						}
					}
					if msgBytes, bErr := onchain.BuildOrcaWhirlpoolDecreaseLiquidityV2Message(onchain.CLMMLiquidityParams{
						Owner: ownerPK, Blockhash: liveBH, PoolAddress: prev.Pool.PoolAddress,
						PositionAddr: posAddr, PositionMint: posMint,
						TokenVault0: meta.Vault0, TokenVault1: meta.Vault1,
						Mint0: meta.Mint0, Mint1: meta.Mint1,
						TickLower: tickLo, TickUpper: tickHi, TickSpacing: spacing,
						Liquidity: liq,
					}); bErr == nil {
						if b64, wErr := onchain.WrapUnsignedLegacyMessagePacket(msgBytes, 1); wErr == nil {
							rawTx = b64
							builtExecPath = "native_orca_whirlpool"
						}
					}
				}
			}
		}
		// Fallback for Sanctum INF (or if live stake-pool read failed on LST): atomic Jupiter SOL <-> LST swap.
		if rawTx == "" && prev.Pool.Kind == "lst_stake" && (prev.Action == "stake_lst" || prev.Action == "withdraw_lp") {
			inMint, outMint := onchain.SOL, prev.Pool.TokenAMint
			if prev.Action == "withdraw_lp" {
				inMint, outMint = prev.Pool.TokenAMint, onchain.SOL
			}
			qRes, qErr := s.quoteJupiterSwap(ctx, w.ID, JupiterSwapQuoteRequest{
				WalletID:       w.ID,
				InputMint:      inMint,
				OutputMint:     outMint,
				AmountHuman:    prev.AmountHuman,
				InputDecimals:  9,
				OutputDecimals: 9,
				SlippageBps:    slipBps,
				PrepareReview:  true,
			})
			if qErr != nil {
				return SolanaDeFiActionPrepareResponse{}, qErr
			}
			if qRes.Review == nil {
				return SolanaDeFiActionPrepareResponse{}, errors.New("failed to prepare LST swap review")
			}
			return SolanaDeFiActionPrepareResponse{
				Preview:       prev,
				Review:        *qRes.Review,
				ExecutionPath: "jupiter_lst_swap",
			}, nil
		}
	}

	var op string
	switch prev.Action {
	case "withdraw_lp":
		op = custody.DeFiOpWithdraw
	case "claim_fees":
		op = custody.DeFiOpClaim
	case "stake_lst":
		op = custody.DeFiOpStake
	case "supply_collateral":
		op = custody.DeFiOpSupply
	default:
		op = custody.DeFiOpDeposit
	}

	mint := prev.Pool.TokenAMint
	outMint := prev.Pool.TokenBMint
	sym := prev.Pool.TokenASymbol
	if prev.Pool.Kind == "lst_stake" && prev.Action == "stake_lst" {
		mint = onchain.SOL
		outMint = prev.Pool.TokenAMint
		sym = "SOL"
	}
	dec := defiTokenDecimals(mint, sym)

	rev, err := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
		WalletID:            w.ID,
		Operation:           op,
		Destination:         prev.Pool.ProgramID,
		Mint:                mint,
		OutputMint:          outMint,
		Decimals:            dec,
		SlippageBps:         slipBps,
		MinOutputRaw:        minOutRaw,
		AmountHuman:         prev.AmountHuman,
		EstimatedUSD:        prev.EstimatedUSD,
		RawUnsignedTxBase64: rawTx,
		DeFiProgramID:       prev.Pool.ProgramID,
		DeFiPoolID:          prev.Pool.ID,
		DeFiPoolName:        prev.Pool.Name,
		Symbol:              sym,
	})
	if err != nil {
		return SolanaDeFiActionPrepareResponse{}, err
	}
	path := "devnet_rehearsal_intent"
	if builtExecPath != "" {
		path = builtExecPath
	} else if rawTx != "" {
		path = "direct_defi_tx"
	}
	return SolanaDeFiActionPrepareResponse{
		Preview:       prev,
		Review:        rev,
		ExecutionPath: path,
	}, nil
}

func (s *Store) fetchMeteoraDLMMPoolMeta(ctx context.Context, poolAddr string) (onchain.MeteoraDLMMPoolMeta, error) {
	client := s.sharedPublicHTTPClient(4*time.Second, netguard.RefuseRedirects)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://dlmm-api.meteora.ag/pair/"+strings.TrimSpace(poolAddr), nil)
	if err != nil {
		return onchain.MeteoraDLMMPoolMeta{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return onchain.MeteoraDLMMPoolMeta{}, err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return onchain.MeteoraDLMMPoolMeta{}, fmt.Errorf("meteora pair lookup failed (%d)", resp.StatusCode)
	}
	var parsed struct {
		Address  string `json:"address"`
		MintX    string `json:"mint_x"`
		MintY    string `json:"mint_y"`
		ReserveX string `json:"reserve_x"`
		ReserveY string `json:"reserve_y"`
		BinStep  uint16 `json:"bin_step"`
		ActiveID int32  `json:"active_id"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return onchain.MeteoraDLMMPoolMeta{}, err
	}
	if parsed.MintX == "" || parsed.MintY == "" || parsed.ReserveX == "" || parsed.ReserveY == "" {
		return onchain.MeteoraDLMMPoolMeta{}, errors.New("incomplete Meteora DLMM pair metadata")
	}
	return onchain.MeteoraDLMMPoolMeta{
		LbPair:   nonEmpty(parsed.Address, poolAddr),
		MintX:    parsed.MintX,
		MintY:    parsed.MintY,
		ReserveX: parsed.ReserveX,
		ReserveY: parsed.ReserveY,
		ActiveID: parsed.ActiveID,
		BinStep:  parsed.BinStep,
	}, nil
}

type clmmPoolLiveMeta struct {
	Mint0       string
	Mint1       string
	Vault0      string
	Vault1      string
	TickSpacing int32
	CurrentTick int32
}

func (s *Store) fetchRaydiumCLMMPoolMeta(ctx context.Context, poolAddr string) (clmmPoolLiveMeta, error) {
	client := s.sharedPublicHTTPClient(4*time.Second, netguard.RefuseRedirects)
	fetch := func(u string, out any) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("raydium pool lookup failed (%d)", resp.StatusCode)
		}
		return json.Unmarshal(raw, out)
	}
	var keyResp struct {
		Data []struct {
			MintA struct {
				Address string `json:"address"`
			} `json:"mintA"`
			MintB struct {
				Address string `json:"address"`
			} `json:"mintB"`
			Vault struct {
				A string `json:"A"`
				B string `json:"B"`
			} `json:"vault"`
		} `json:"data"`
	}
	if err := fetch("https://api-v3.raydium.io/pools/key/ids?ids="+strings.TrimSpace(poolAddr), &keyResp); err != nil {
		return clmmPoolLiveMeta{}, err
	}
	if len(keyResp.Data) == 0 || keyResp.Data[0].Vault.A == "" || keyResp.Data[0].Vault.B == "" {
		return clmmPoolLiveMeta{}, errors.New("incomplete Raydium CLMM vault metadata")
	}
	var infoResp struct {
		Data []struct {
			Config struct {
				TickSpacing int32 `json:"tickSpacing"`
			} `json:"config"`
		} `json:"data"`
	}
	spacing := int32(10)
	if err := fetch("https://api-v3.raydium.io/pools/info/ids?ids="+strings.TrimSpace(poolAddr), &infoResp); err == nil && len(infoResp.Data) > 0 && infoResp.Data[0].Config.TickSpacing > 0 {
		spacing = infoResp.Data[0].Config.TickSpacing
	}
	return clmmPoolLiveMeta{
		Mint0:       keyResp.Data[0].MintA.Address,
		Mint1:       keyResp.Data[0].MintB.Address,
		Vault0:      keyResp.Data[0].Vault.A,
		Vault1:      keyResp.Data[0].Vault.B,
		TickSpacing: spacing,
	}, nil
}

func (s *Store) fetchOrcaWhirlpoolMeta(ctx context.Context, poolAddr string) (clmmPoolLiveMeta, error) {
	client := s.sharedPublicHTTPClient(4*time.Second, netguard.RefuseRedirects)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.orca.so/v2/solana/pools/"+strings.TrimSpace(poolAddr), nil)
	if err != nil {
		return clmmPoolLiveMeta{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return clmmPoolLiveMeta{}, err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return clmmPoolLiveMeta{}, fmt.Errorf("orca whirlpool lookup failed (%d)", resp.StatusCode)
	}
	var parsed struct {
		Data struct {
			TokenMintA       string `json:"tokenMintA"`
			TokenMintB       string `json:"tokenMintB"`
			TokenVaultA      string `json:"tokenVaultA"`
			TokenVaultB      string `json:"tokenVaultB"`
			TickSpacing      int32  `json:"tickSpacing"`
			TickCurrentIndex int32  `json:"tickCurrentIndex"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return clmmPoolLiveMeta{}, err
	}
	if parsed.Data.TokenMintA == "" || parsed.Data.TokenMintB == "" || parsed.Data.TokenVaultA == "" || parsed.Data.TokenVaultB == "" {
		return clmmPoolLiveMeta{}, errors.New("incomplete Orca Whirlpool metadata")
	}
	return clmmPoolLiveMeta{
		Mint0:       parsed.Data.TokenMintA,
		Mint1:       parsed.Data.TokenMintB,
		Vault0:      parsed.Data.TokenVaultA,
		Vault1:      parsed.Data.TokenVaultB,
		TickSpacing: parsed.Data.TickSpacing,
		CurrentTick: parsed.Data.TickCurrentIndex,
	}, nil
}

func (s *Store) ListWalletDeFiPositions(ctx context.Context, walletID string) ([]WalletDeFiPosition, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return nil, errors.New("custody signer unavailable")
	}
	cleanWalletID := strings.TrimSpace(walletID)
	bal, err := svc.FetchBalance(ctx, cleanWalletID)
	if err != nil {
		return nil, err
	}
	pools := curatedSolanaDeFiPools()
	poolsByMint := map[string]SolanaDeFiPool{}
	poolsByID := map[string]SolanaDeFiPool{}
	for _, p := range pools {
		poolsByID[p.ID] = p
		if p.Kind == "lst_stake" || p.TokenAMint == aaplxMint || p.TokenAMint == nvdaxMint {
			poolsByMint[p.TokenAMint] = p
		}
	}
	out := make([]WalletDeFiPosition, 0)
	nftMints := make([]string, 0, 8)
	for _, tok := range bal.Tokens {
		if tok.AmountRaw == 0 {
			continue
		}
		if p, ok := poolsByMint[tok.Mint]; ok {
			out = append(out, WalletDeFiPosition{
				PoolID:      p.ID,
				PoolName:    p.Name,
				Protocol:    p.Protocol,
				Kind:        p.Kind,
				Mint:        tok.Mint,
				Symbol:      nonEmpty(tok.Symbol, p.TokenASymbol),
				AmountHuman: tok.AmountHuman,
				ValueUSD:    tok.ValueUSD,
				EstAPY:      p.APY,
			})
			continue
		}
		if tok.Decimals == 0 && tok.AmountRaw == 1 && len(nftMints) < 20 {
			nftMints = append(nftMints, tok.Mint)
		}
	}

	// Single batched getMultipleAccounts probe for Kamino Lend Obligation PDA and Raydium/Orca LP Position NFT PDAs.
	if w, wErr := svc.GetWallet(ctx, cleanWalletID); wErr == nil {
		if _, ownerPK, pkErr := custody.ValidateSolanaPublicAddress(w.PublicKey); pkErr == nil {
			type pdaCheck struct {
				kind string // kamino | raydium | orca
				addr string
				mint string
			}
			checks := make([]pdaCheck, 0, 1+len(nftMints)*2)
			if obligAddr, oErr := onchain.DeriveKaminoVanillaObligationPDA(ownerPK, onchain.KaminoMainnetMarket); oErr == nil {
				checks = append(checks, pdaCheck{kind: "kamino", addr: obligAddr, mint: onchain.USDC})
			}
			for _, m := range nftMints {
				if _, mPK, mErr := custody.ValidateSolanaPublicAddress(m); mErr == nil {
					if rPos, _, rErr := onchain.FindProgramAddress(onchain.RaydiumCLMMProgram, []byte("position"), mPK[:]); rErr == nil {
						checks = append(checks, pdaCheck{kind: "raydium", addr: rPos, mint: m})
					}
					if oPos, _, oErr := onchain.FindProgramAddress(onchain.OrcaWhirlpoolProgram, []byte("position"), mPK[:]); oErr == nil {
						checks = append(checks, pdaCheck{kind: "orca", addr: oPos, mint: m})
					}
				}
			}
			if len(checks) > 0 {
				addrs := make([]string, len(checks))
				for i, c := range checks {
					addrs[i] = c.addr
				}
				if res, rErr := svc.ReadWalletAccountsSlicedRPC(ctx, cleanWalletID, addrs, 0, 16); rErr == nil && len(res.Accounts) == len(checks) && len(res.Owners) == len(checks) {
					for i, c := range checks {
						if len(res.Accounts[i]) == 0 {
							continue
						}
						switch c.kind {
						case "kamino":
							if res.Owners[i] == onchain.KaminoLendProgram {
								p := poolsByID["kamino-usdc-lend"]
								out = append(out, WalletDeFiPosition{
									PoolID:       p.ID,
									PoolName:     p.Name,
									Protocol:     "kamino",
									Kind:         "lending_rwa",
									Mint:         onchain.USDC,
									PositionAddr: c.addr,
									Symbol:       "kUSDC",
									AmountHuman:  "active",
									EstAPY:       p.APY,
								})
							}
						case "raydium":
							if res.Owners[i] == onchain.RaydiumCLMMProgram {
								p := poolsByID["raydium-sol-usdc-clmm"]
								out = append(out, WalletDeFiPosition{
									PoolID:       p.ID,
									PoolName:     p.Name,
									Protocol:     "raydium",
									Kind:         "clmm_lp",
									Mint:         c.mint,
									PositionAddr: c.addr,
									Symbol:       "CLMM-NFT",
									AmountHuman:  "1",
									EstAPY:       p.APY,
								})
							}
						case "orca":
							if res.Owners[i] == onchain.OrcaWhirlpoolProgram {
								p := poolsByID["orca-sol-usdc-whirlpool"]
								out = append(out, WalletDeFiPosition{
									PoolID:       p.ID,
									PoolName:     p.Name,
									Protocol:     "orca",
									Kind:         "clmm_lp",
									Mint:         c.mint,
									PositionAddr: c.addr,
									Symbol:       "WP-NFT",
									AmountHuman:  "1",
									EstAPY:       p.APY,
								})
							}
						}
					}
				}
			}
		}
	}
	return out, nil
}

func (h *HTTPHandler) handleSolanaDeFiAPI(w http.ResponseWriter, r *http.Request, token string) {
	ctx := r.Context()
	switch r.URL.Path {
	case "/api/v1/solana/defi/pools":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		cat := r.URL.Query().Get("category")
		q := r.URL.Query().Get("q")
		pools := h.store.ListSolanaDeFiPools(ctx, cat, q)
		writeJSON(w, 200, map[string]any{"pools": pools, "count": len(pools)})

	case "/api/v1/solana/defi/action/preview":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req SolanaDeFiActionPreviewRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		prev, err := h.store.PreviewSolanaDeFiAction(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, prev)

	case "/api/v1/solana/defi/action/prepare":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req SolanaDeFiActionPrepareRequest
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
			return
		}
		res, err := h.store.PrepareSolanaDeFiAction(ctx, req)
		if err != nil {
			code := 400
			if errors.Is(err, custody.ErrPolicyDenied) || errors.Is(err, custody.ErrRoleDenied) {
				code = 403
			}
			writeError(w, code, err.Error())
			return
		}
		writeJSON(w, 200, res)

	default:
		writeError(w, 404, "not found")
	}
}
