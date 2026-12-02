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
	PoolID      string  `json:"poolId"`
	PoolName    string  `json:"poolName"`
	Protocol    string  `json:"protocol"`
	Kind        string  `json:"kind"`
	Mint        string  `json:"mint"`
	Symbol      string  `json:"symbol"`
	AmountHuman string  `json:"amountHuman"`
	ValueUSD    float64 `json:"valueUsd"`
	EstAPY      float64 `json:"estApy"`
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
			TokenAMint:     onchain.SOL,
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
		if !s.providerFixture && s.fixture == nil {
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
	client := netguard.NewSafeClient(4*time.Second, netguard.Options{})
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
	} else if !s.providerFixture && s.fixture == nil {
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
	isMainnetLive := !s.providerFixture && s.fixture == nil && strings.EqualFold(strings.TrimSpace(w.RPC.Cluster), "mainnet-beta")
	slipBps := req.SlippageBps
	if slipBps == 0 || slipBps > 1000 {
		slipBps = 50 // 0.50% default slippage protection
	}
	var builtExecPath string
	var minOutRaw uint64

	// Native pure-Go Mainnet DeFi builders (zero third-party SDKs, strictly validated inside fased-signer):
	//   - Jito Stake Pool: live StakePool read via wallet RPC -> DepositSolWithSlippage(25) / WithdrawSolWithSlippage(26)
	//   - Marinade Finance: live State read via wallet RPC -> deposit / liquid_unstake
	//   - Meteora DLMM: live pair metadata -> 1-signer PDA initialize_position_pda + add_liquidity_by_strategy2
	//   - Sanctum INF (or fallback): atomic Jupiter SOL <-> LST route via onchain.ValidateInstructions
	if isMainnetLive && rawTx == "" {
		if prev.Pool.PreviewOnly {
			return SolanaDeFiActionPrepareResponse{}, errors.New("this ecosystem pool is pre-launch preview-only until its Mainnet pool address is published")
		}
		_, ownerPK, pkErr := custody.ValidateSolanaPublicAddress(w.PublicKey)
		if pkErr != nil {
			return SolanaDeFiActionPrepareResponse{}, pkErr
		}
		var placeholderBH [32]byte
		placeholderBH[0] = 1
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
								Owner: ownerPK, Blockhash: placeholderBH, Pool: jp, AmountIn: amtRaw, MinAmountOut: minOutRaw, CreateATA: true,
							})
						} else {
							_, minOutRaw = onchain.QuoteJitoWithdrawOut(jp, amtRaw, slipBps)
							msgBytes, bErr = onchain.BuildJitoWithdrawSolWithSlippageMessage(onchain.JitoStakeParams{
								Owner: ownerPK, Blockhash: placeholderBH, Pool: jp, AmountIn: amtRaw, MinAmountOut: minOutRaw,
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
						Owner: ownerPK, Blockhash: placeholderBH, State: stCfg, AmountIn: amtRaw, CreateATA: true,
					})
				} else {
					msgBytes, bErr = onchain.BuildMarinadeLiquidUnstakeMessage(onchain.MarinadeTxParams{
						Owner: ownerPK, Blockhash: placeholderBH, State: stCfg, AmountIn: amtRaw,
					})
				}
				if bErr == nil {
					if b64, wErr := onchain.WrapUnsignedLegacyMessagePacket(msgBytes, 1); wErr == nil {
						rawTx = b64
						builtExecPath = "native_marinade_lst"
					}
				}
			}
		case prev.Pool.Protocol == "meteora" && prev.Pool.Kind == "dlmm_lp" && prev.Action == "deposit_lp" && prev.Pool.PoolAddress != "":
			if meta, mErr := s.fetchMeteoraDLMMPoolMeta(ctx, prev.Pool.PoolAddress); mErr == nil {
				amtRaw, pErr := custody.ParseHumanAmountToRaw(prev.AmountHuman, defiTokenDecimals(prev.Pool.TokenAMint, prev.Pool.TokenASymbol))
				if pErr == nil && amtRaw > 0 {
					width := int32(20)
					if req.RangeWidthPct >= 2 && req.RangeWidthPct <= 60 {
						width = int32(req.RangeWidthPct)
					}
					lowerBin := meta.ActiveID - width/2
					var amtX, amtY uint64
					if meta.MintX == prev.Pool.TokenAMint {
						amtX = amtRaw
					} else {
						amtY = amtRaw
					}
					if msgBytes, bErr := onchain.BuildMeteoraDLMMAddLiquidityPDAMessage(onchain.MeteoraDLMMAddLiquidityParams{
						Owner: ownerPK, Blockhash: placeholderBH, Pool: meta,
						AmountX: amtX, AmountY: amtY, LowerBinID: lowerBin, Width: width, MaxActiveBinSlippage: 10,
					}); bErr == nil {
						if b64, wErr := onchain.WrapUnsignedLegacyMessagePacket(msgBytes, 1); wErr == nil {
							rawTx = b64
							builtExecPath = "native_meteora_dlmm"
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
	client := netguard.NewSafeClient(4*time.Second, netguard.Options{})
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

func (s *Store) ListWalletDeFiPositions(ctx context.Context, walletID string) ([]WalletDeFiPosition, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return nil, errors.New("custody signer unavailable")
	}
	bal, err := svc.FetchBalance(ctx, strings.TrimSpace(walletID))
	if err != nil {
		return nil, err
	}
	poolsByMint := map[string]SolanaDeFiPool{}
	for _, p := range curatedSolanaDeFiPools() {
		if p.Kind == "lst_stake" || p.TokenAMint == aaplxMint || p.TokenAMint == nvdaxMint {
			poolsByMint[p.TokenAMint] = p
		}
	}
	out := make([]WalletDeFiPosition, 0)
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
