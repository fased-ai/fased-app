package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/cex"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/decision"
	"github.com/fased-ai/fased-app/internal/equities"
	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// TradeAccountOption describes a selectable execution account surfaced to the #trade ticket and bot runner.
type TradeAccountOption struct {
	ID                 string `json:"id"`
	Label              string `json:"label"`
	Kind               string `json:"kind"` // paper | solana | hardware | exchange
	Role               string `json:"role,omitempty"`
	Custody            string `json:"custody,omitempty"`
	Cluster            string `json:"cluster,omitempty"`
	ExecutionMode      string `json:"executionMode"`
	Address            string `json:"address,omitempty"`
	Venue              string `json:"venue,omitempty"`
	BuilderFeeApproved bool   `json:"builderFeeApproved,omitempty"`
	BuilderFeeRatePct  string `json:"builderFeeRatePct,omitempty"`
	BuilderAddress     string `json:"builderAddress,omitempty"`
}

func (s *Store) tradeAccountsView(ctx context.Context) []TradeAccountOption {
	out := []TradeAccountOption{
		{
			ID:            trade.ExecutionModePaper,
			Label:         "Paper",
			Kind:          "paper",
			ExecutionMode: trade.ExecutionModePaper,
		},
	}
	if s == nil {
		return out
	}
	if cs, err := s.custodyBackend(); err == nil && cs != nil {
		if wallets, wErr := cs.ListWallets(ctx); wErr == nil {
			for _, w := range wallets {
				if w.Custody != custody.CustodyNativeSigner || w.Role == custody.RoleVault || w.Role == custody.RoleWatch || w.Role == custody.RoleMining || w.Policy.Frozen {
					continue
				}
				out = append(out, TradeAccountOption{
					ID:            w.Handle,
					Label:         w.Name,
					Kind:          "solana",
					Role:          w.Role,
					Custody:       w.Custody,
					Cluster:       w.RPC.Cluster,
					ExecutionMode: trade.ExecutionModeLive,
					Address:       w.PublicKey,
					Venue:         marketdata.VenueSolana,
				})
			}
		}
	}
	s.pluginsMu.Lock()
	doc, err := s.loadDataPluginsLocked()
	var plugins []dataPluginRecord
	if err == nil && doc != nil {
		plugins = append(plugins, doc.Plugins...)
	}
	s.pluginsMu.Unlock()
	for _, p := range plugins {
		if p.Category == PluginCatExchanges && p.Enabled && p.TradingEnabled {
			out = append(out, TradeAccountOption{
				ID:            "plugin:" + p.ID,
				Label:         p.Name,
				Kind:          "exchange",
				ExecutionMode: trade.ExecutionModeLive,
				Venue:         p.ID,
			})
		}
	}
	if venues, vErr := s.ListVenueAccounts(ctx); vErr == nil {
		for _, v := range venues {
			if v.Policy.Frozen {
				continue
			}
			out = append(out, TradeAccountOption{
				ID:                 "venue:" + v.ID,
				Label:              v.Name,
				Kind:               "exchange",
				Cluster:            v.Network,
				ExecutionMode:      trade.ExecutionModeLive,
				Address:            nonEmpty(v.MainAddress, v.AgentAddress),
				Venue:              v.Venue,
				BuilderFeeApproved: v.BuilderFeeApproved,
				BuilderFeeRatePct:  v.BuilderFeeRatePct,
				BuilderAddress:     v.BuilderAddress,
			})
		}
	}
	return out
}

func (s *Store) isTradingVenueEnabled(venue string) bool {
	if s == nil {
		return false
	}
	if s.providerFixture && !s.enforceDataPlugins {
		return true
	}
	cleanVenue := strings.ToLower(strings.TrimSpace(venue))
	if cleanVenue == marketdata.VenueSolana || cleanVenue == "onchain" {
		if cs, cErr := s.custodyBackend(); cErr == nil && cs != nil {
			if wallets, err := cs.ListWallets(context.Background()); err == nil && len(wallets) > 0 {
				return true
			}
		}
		if _, _, ok := s.resolveSolanaRPC("mainnet-beta"); ok {
			return true
		}
		if _, _, ok := s.resolveSolanaRPC("devnet"); ok {
			return true
		}
		return false
	}
	if venues, vErr := s.ListVenueAccounts(context.Background()); vErr == nil {
		for _, v := range venues {
			if strings.EqualFold(v.Venue, cleanVenue) && !v.Policy.Frozen {
				return true
			}
		}
	}
	s.pluginsMu.Lock()
	defer s.pluginsMu.Unlock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil || doc == nil {
		return false
	}
	candidates := pluginIDsForMarketVenue(cleanVenue)
	for _, p := range doc.Plugins {
		if p.Category != PluginCatExchanges || !p.Enabled || !p.TradingEnabled {
			continue
		}
		for _, want := range candidates {
			if p.ID == want {
				return true
			}
		}
	}
	return false
}

func (s *Store) executeLiveTradeRoute(ctx context.Context, req trade.OrderRequest, refPrice float64) (trade.LiveExecReceipt, error) {
	if s.isExternalKillActiveForTrade(ctx) || s.isCustodyGlobalFrozen(ctx) {
		return trade.LiveExecReceipt{}, errGlobalKillSwitchActive
	}
	if ts := s.loadedOrExistingTradeService(); ts != nil {
		if snap, sErr := ts.GetSnapshot(ctx); sErr == nil && snap.KillSwitchActive {
			return trade.LiveExecReceipt{}, errGlobalKillSwitchActive
		}
	}
	isBotOrAuto := req.Mode == trade.ModeBot || req.Mode == trade.ModeAIAgent
	var (
		custodyBackend custody.Backend
		resolvedWallet *custody.WalletPublic
	)
	if strings.HasPrefix(req.AccountID, "@wallet:") || strings.HasPrefix(req.AccountID, "wallet:") {
		cs, cErr := s.custodyBackend()
		if cErr != nil || cs == nil {
			return trade.LiveExecReceipt{}, errors.New("custody signer unavailable")
		}
		resolved, rErr := cs.ResolveWallet(ctx, custody.WalletSelector{
			WalletHandle: "@" + strings.TrimPrefix(strings.TrimSpace(req.AccountID), "@"),
			AgentID:      req.AgentID,
			IsAutonomous: isBotOrAuto,
			Venue:        req.Venue,
		})
		if rErr != nil {
			return trade.LiveExecReceipt{}, rErr
		}
		if !isBotOrAuto && !resolved.Connections.AllowTradeManual {
			return trade.LiveExecReceipt{}, fmt.Errorf("%w: manual #trade execution is disabled on %s", custody.ErrPolicyDenied, resolved.Handle)
		}
		if resolved.Custody == custody.CustodyHardware {
			return trade.LiveExecReceipt{}, fmt.Errorf("hardware wallet %s requires 2-step manual review & on-device signing in Wallets", resolved.Handle)
		}
		custodyBackend = cs
		resolvedWallet = &resolved
	}
	if !s.isTradingVenueEnabled(req.Venue) {
		return trade.LiveExecReceipt{}, fmt.Errorf("trading is disabled for venue %q; enable Trading in Data & APIs", req.Venue)
	}
	rt := s.stage4Runtime()
	hasProfile := rt != nil && (rt.profile == venuecrypto.ExecutionProfileTestnet || rt.profile == venuecrypto.ExecutionProfileMainnetCapped)
	hlCustodyRec, _, isHLCustodyV2 := s.resolveHyperliquidCustodyV2Account(ctx, req.AccountID)
	hlCustodyAllowed := false
	if isHLCustodyV2 && hlCustodyRec != nil {
		if strings.EqualFold(strings.TrimSpace(hlCustodyRec.Network), "testnet") {
			hlCustodyAllowed = true
		} else if err := s.checkVenueAccountMainnetLiveEnabled(*hlCustodyRec); err != nil {
			return trade.LiveExecReceipt{}, err
		} else if s.liveCustodyEnabled() {
			hlCustodyAllowed = true
		} else {
			return trade.LiveExecReceipt{}, fmt.Errorf("%w: mainnet Hyperliquid execution is locked; enable Live Trading on this wallet in Wallets -> API Wallets or switch to Paper / Testnet", custody.ErrPolicyDenied)
		}
	}
	ltCustodyRec, _, isLTCustodyV2 := s.resolveLighterCustodyV2Account(ctx, req.AccountID)
	ltCustodyAllowed := false
	if isLTCustodyV2 && ltCustodyRec != nil {
		if strings.EqualFold(strings.TrimSpace(ltCustodyRec.Network), "testnet") {
			ltCustodyAllowed = true
		} else if err := s.checkVenueAccountMainnetLiveEnabled(*ltCustodyRec); err != nil {
			return trade.LiveExecReceipt{}, err
		} else if s.liveCustodyEnabled() {
			ltCustodyAllowed = true
		} else {
			return trade.LiveExecReceipt{}, fmt.Errorf("%w: mainnet Lighter execution is locked; enable Live Trading on this wallet in Wallets -> API Wallets or switch to Paper / Testnet", custody.ErrPolicyDenied)
		}
	}
	if !hasProfile && !hlCustodyAllowed && !ltCustodyAllowed && !(resolvedWallet != nil && s.liveCustodyEnabled()) {
		return trade.LiveExecReceipt{}, errors.New("live execution disabled (--execution-profile=off); switch account to Paper or connect a Custody V2 wallet")
	}

	var (
		rec    trade.LiveExecReceipt
		err    error
		estUSD float64
	)

	effPrice := req.EntryPrice
	if req.Strategy == trade.StrategyMarket && refPrice > 0 {
		effPrice = refPrice
	} else if effPrice <= 0 {
		effPrice = refPrice
	}

	var resolvedVenueRec *venueAccountRecord
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(req.AccountID)), "venue:") {
		vRec, vErr := s.loadVenueAccountRecord(req.AccountID)
		if vErr != nil {
			return trade.LiveExecReceipt{}, vErr
		}
		if pErr := s.validateVenueAccountOrderPolicy(ctx, vRec, req, req.Quantity*effPrice); pErr != nil {
			return trade.LiveExecReceipt{}, fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr)
		}
		resolvedVenueRec = &vRec
	}

	switch strings.ToLower(strings.TrimSpace(req.Venue)) {
	case marketdata.VenueHyperliquid:
		rec, err = s.executeLiveHyperliquidOrder(ctx, req, effPrice)

	case marketdata.VenueLighter:
		rec, err = s.executeLiveLighterOrder(ctx, req, effPrice)

	case marketdata.VenueSolana, "onchain":
		if resolvedWallet != nil && custodyBackend != nil {
			if req.Strategy == trade.StrategyLimit {
				return trade.LiveExecReceipt{}, errors.New("live Solana limit orders must be placed via Solana triggers (/api/v1/trade/solana/triggers), not immediate market swaps")
			}
			// Execute live @wallet: Solana orders strictly through signer-verified Jupiter Swap v2.
			// Never silently translate a #trade buy/sell signal into an outbound solana.nativeTransfer.
			targetMint := ""
			symClean := strings.TrimSpace(req.Symbol)
			if canon, _, vErr := custody.ValidateSolanaPublicAddress(symClean); vErr == nil {
				targetMint = canon
			} else {
				base := strings.ToUpper(symClean)
				for _, suf := range []string{"-PERP", "/USDC", "-USDC", "/USD", "-USD", "USDC"} {
					if strings.HasSuffix(base, suf) && len(base) > len(suf) {
						base = strings.TrimSuffix(base, suf)
						break
					}
				}
				for _, kt := range solanaKnownTokens {
					if strings.EqualFold(kt.Symbol, base) {
						targetMint = kt.Mint
						break
					}
				}
				if targetMint == "" {
					if eng, tErr := s.solTokens(); tErr == nil && eng != nil {
						if hits := eng.Search(ctx, base, 1); len(hits) > 0 {
							targetMint = hits[0].Mint
						}
					}
				}
			}
			if targetMint == "" {
				return trade.LiveExecReceipt{}, fmt.Errorf("%w: could not resolve Solana token mint for %q", custody.ErrPolicyDenied, req.Symbol)
			}
			quoteMint := onchain.USDC // USDC
			if targetMint == quoteMint {
				quoteMint = onchain.SOL // SOL
			}
			inMint, outMint := quoteMint, targetMint
			actor, skillID, authErr := swapAuthority(ctx, req)
			if authErr != nil {
				return trade.LiveExecReceipt{}, authErr
			}
			m, _ := ctx.Value(manualSwapKey{}).(*manualSwap)
			var qRes JupiterSwapQuoteResponse
			if m != nil && m.retry {
				if strings.EqualFold(req.Side, trade.SideSell) {
					inMint, outMint = targetMint, quoteMint
				}
				qRes = m.pending.quote
				if isBotOrAuto || resolvedWallet.ID != qRes.WalletID || req.Quantity != m.pending.quantity || inMint != qRes.InputMint || outMint != qRes.OutputMint {
					return trade.LiveExecReceipt{}, errors.New("wallet or swap terms changed; review again")
				}
			} else {
				var qErr error
				var amtHuman string
				if strings.EqualFold(req.Side, trade.SideSell) {
					inMint, outMint = targetMint, quoteMint
					amtHuman = strconv.FormatFloat(req.Quantity, 'f', -1, 64)
				} else {
					if effPrice <= 0 {
						return trade.LiveExecReceipt{}, errors.New("positive reference price required to size Solana buy swap")
					}
					quoteAmt := req.Quantity * effPrice
					if quoteMint == onchain.SOL {
						// Buying USDC with SOL: convert USD notional into SOL quantity using live SOL USD price.
						var solPriceUSD float64
						if eng, tErr := s.solTokens(); tErr == nil && eng != nil {
							if pMap := eng.FetchPrices(ctx, []string{onchain.SOL}); pMap[onchain.SOL].USDPrice > 0 {
								solPriceUSD = pMap[onchain.SOL].USDPrice
							}
						}
						if solPriceUSD <= 0 {
							return trade.LiveExecReceipt{}, errors.New("unable to resolve live SOL USD price for USDC buy swap")
						}
						quoteAmt = quoteAmt / solPriceUSD
					}
					if quoteAmt <= 0 || math.IsNaN(quoteAmt) || math.IsInf(quoteAmt, 0) {
						return trade.LiveExecReceipt{}, errors.New("computed Solana buy swap amount must be positive")
					}
					amtHuman = strconv.FormatFloat(quoteAmt, 'f', 6, 64)
					if parsedAmt, pErr := strconv.ParseFloat(amtHuman, 64); pErr != nil || parsedAmt <= 0 {
						return trade.LiveExecReceipt{}, errors.New("computed Solana buy swap amount underflows 6 decimals")
					}
				}
				qRes, qErr = s.quoteJupiterSwap(ctx, resolvedWallet.ID, JupiterSwapQuoteRequest{
					WalletID:      resolvedWallet.ID,
					InputMint:     inMint,
					OutputMint:    outMint,
					AmountHuman:   amtHuman,
					FastSwap:      req.FastSwap,
					PrepareReview: true,
					IsBotOrAuto:   isBotOrAuto,
					AgentID:       req.AgentID, SkillGrantID: skillID,
					Venue: marketdata.VenueSolana,
				})
				if qErr != nil {
					return trade.LiveExecReceipt{}, qErr
				}
			}
			if qRes.Review == nil || !qRes.Review.SimulationOK {
				simErr := "swap simulation failed"
				if qRes.Review != nil && qRes.Review.SimulationError != "" {
					simErr = qRes.Review.SimulationError
				}
				return trade.LiveExecReceipt{}, errors.New(simErr)
			}
			if !isBotOrAuto && !m.retry {
				if err := m.review(*resolvedWallet, req.Quantity, qRes); err != nil {
					return trade.LiveExecReceipt{}, err
				}
			}
			led, eErr := custodyBackend.ExecuteNativeReview(ctx, resolvedWallet.ID, qRes.Review.ID, actor)
			if eErr != nil {
				return trade.LiveExecReceipt{}, eErr
			}
			estUSD = qRes.InputValueUSD
			filledPx := effPrice
			inF, errIn := strconv.ParseFloat(qRes.AmountHuman, 64)
			outF, errOut := strconv.ParseFloat(qRes.OutAmountHuman, 64)
			if quoteMint == onchain.USDC {
				if errIn == nil && errOut == nil && inF > 0 && outF > 0 {
					if strings.EqualFold(req.Side, trade.SideSell) {
						filledPx = outF / inF
					} else {
						filledPx = inF / outF
					}
				}
			} else if strings.EqualFold(req.Side, trade.SideSell) && qRes.InputValueUSD > 0 && errIn == nil && inF > 0 {
				filledPx = qRes.InputValueUSD / inF
			} else if qRes.OutputValueUSD > 0 && errOut == nil && outF > 0 {
				filledPx = qRes.OutputValueUSD / outF
			}
			rec = trade.LiveExecReceipt{
				VenueOrderID: led.ID,
				TxSignature:  led.TxSignature,
				FilledPrice:  filledPx,
				Immediate:    led.State == custody.LedgerConfirmed || led.State == custody.LedgerBroadcast,
			}
			break
		}
		if !s.providerFixture && rt != nil && rt.profile == venuecrypto.ExecutionProfileMainnetCapped {
			return trade.LiveExecReceipt{}, errors.New("live Mainnet Solana spot execution requires a @wallet:<id> custody account")
		}
		estMicro := uint64(math.Max(1000, math.Round(req.Quantity*refPrice*1_000_000)))
		memo := fmt.Sprintf("fased-%s-%s-%s", req.Symbol, req.Side, strconv.FormatFloat(req.Quantity, 'f', -1, 64))
		if len(memo) > 64 {
			memo = memo[:64]
		}
		if rt != nil && rt.profile == venuecrypto.ExecutionProfileMainnetCapped && rt.mainnetExecutor != nil {
			res, mErr := s.executeSolanaMainnet(ctx, SolanaMainnetExecuteRequest{
				Asset:             req.Symbol,
				Memo:              memo,
				EstimatedMicroUSD: estMicro,
			})
			if mErr != nil {
				return trade.LiveExecReceipt{}, mErr
			}
			rec = trade.LiveExecReceipt{
				VenueOrderID: res.OperationID,
				TxSignature:  res.Signature,
				FilledPrice:  refPrice,
				Immediate:    false,
			}
		} else {
			res, dErr := s.rehearseSolanaDevnet(ctx, SolanaDevnetRehearseRequest{
				Asset:             req.Symbol,
				Memo:              memo,
				EstimatedMicroUSD: estMicro,
			})
			if dErr != nil {
				return trade.LiveExecReceipt{}, dErr
			}
			rec = trade.LiveExecReceipt{
				VenueOrderID: res.OperationID,
				TxSignature:  res.Signature,
				FilledPrice:  refPrice,
				Immediate:    false,
			}
		}

	case marketdata.VenueBinance, marketdata.VenueCoinbase, marketdata.VenueKraken, marketdata.VenueBybit, marketdata.VenueOKX:
		st5, sErr := s.ensureStage5Runtime()
		if sErr != nil {
			return trade.LiveExecReceipt{}, sErr
		}
		env := "testnet"
		orderType := "MARKET"
		if req.Strategy == trade.StrategyLimit || (rt != nil && rt.profile == venuecrypto.ExecutionProfileMainnetCapped) {
			orderType = "LIMIT"
		}
		if rt != nil && rt.profile == venuecrypto.ExecutionProfileMainnetCapped {
			maxOrd := uint64(250_000_000)
			if rt.mainnetPolicy.MaxOrderMicroUSD > 0 && rt.mainnetPolicy.MaxOrderMicroUSD < maxOrd {
				maxOrd = rt.mainnetPolicy.MaxOrderMicroUSD
			}
			if cErr := st5.cex.ConfigureMainnetCapped(maxOrd); cErr != nil {
				return trade.LiveExecReceipt{}, cErr
			}
			env = "mainnet"
		}
		sym := strings.ToUpper(strings.TrimSpace(req.Symbol))
		if sym != "" && !strings.ContainsAny(sym, "-/") && !strings.HasSuffix(sym, "USD") && !strings.HasSuffix(sym, "USDT") && !strings.HasSuffix(sym, "USDC") {
			sym += "-USD"
		}
		cexReq := cex.OrderRequest{
			Venue:       strings.ToLower(strings.TrimSpace(req.Venue)),
			Symbol:      sym,
			Side:        strings.ToUpper(req.Side),
			OrderType:   orderType,
			TimeInForce: strings.ToUpper(strings.TrimSpace(req.TimeInForce)),
			Quantity:    req.Quantity,
			Price:       effPrice,
			Environment: env,
		}
		var cexRec cex.OrderReceipt
		var cErr error
		if s.providerFixture {
			cexRec, cErr = st5.cex.SubmitOrder(ctx, cexReq)
		} else {
			if resolvedVenueRec == nil || resolvedVenueRec.AccountType != "cex_api" {
				return trade.LiveExecReceipt{}, fmt.Errorf("live %s execution requires a connected CEX API account (venue:<id>); switch account to Paper for simulated fills", cexReq.Venue)
			}
			creds, uErr := s.unsealVenueCEXCreds(*resolvedVenueRec)
			if uErr != nil {
				return trade.LiveExecReceipt{}, fmt.Errorf("failed to unseal %s API credentials (fail-closed, no paper fallback): %w", cexReq.Venue, uErr)
			}
			// Validate order bounds & daily mainnet spend cap BEFORE sending live HTTP,
			// and only record into cex.sqlite after the exchange accepts the order.
			if vErr := st5.cex.ValidateLiveOrderPolicy(ctx, cexReq); vErr != nil {
				return trade.LiveExecReceipt{}, vErr
			}
			cexRec, cErr = st5.cex.Client().SubmitLiveOrder(ctx, env, creds, cexReq)
			if cErr == nil {
				if rErr := st5.cex.RecordLiveOrder(ctx, cexRec); rErr != nil {
					return trade.LiveExecReceipt{}, fmt.Errorf("live order submitted (%s) but audit persistence failed: %w", cexRec.ExchangeOrderID, rErr)
				}
			}
		}
		if cErr != nil {
			return trade.LiveExecReceipt{}, cErr
		}
		fillPx := cexRec.Price
		if fillPx <= 0 {
			fillPx = effPrice
		}
		estUSD = cexRec.Quantity * fillPx
		ordID := cexRec.ExchangeOrderID
		if ordID == "" {
			ordID = cexRec.ID
		}
		rec = trade.LiveExecReceipt{
			VenueOrderID: ordID,
			TxSignature:  cexRec.Digest,
			FilledPrice:  fillPx,
			Immediate:    orderType == "MARKET" || (s.providerFixture && cexRec.Simulated),
		}

	case marketdata.VenueAlpaca, "ibkr":
		if !s.providerFixture {
			return trade.LiveExecReceipt{}, fmt.Errorf("live %s equities execution is not yet enabled; switch account to Paper", strings.ToLower(strings.TrimSpace(req.Venue)))
		}
		st5, sErr := s.ensureStage5Runtime()
		if sErr != nil {
			return trade.LiveExecReceipt{}, sErr
		}
		env := "paper"
		orderType := "MARKET"
		if req.Strategy == trade.StrategyLimit || (rt != nil && rt.profile == venuecrypto.ExecutionProfileMainnetCapped) {
			orderType = "LIMIT"
		}
		if rt != nil && rt.profile == venuecrypto.ExecutionProfileMainnetCapped {
			maxOrd := uint64(250_000_000)
			if rt.mainnetPolicy.MaxOrderMicroUSD > 0 && rt.mainnetPolicy.MaxOrderMicroUSD < maxOrd {
				maxOrd = rt.mainnetPolicy.MaxOrderMicroUSD
			}
			if cErr := st5.equities.ConfigureMainnetCapped(maxOrd); cErr != nil {
				return trade.LiveExecReceipt{}, cErr
			}
			env = "live"
		}
		acct := strings.TrimSpace(req.AccountID)
		if strings.HasPrefix(strings.ToLower(acct), "plugin:") {
			acct = ""
		}
		eqRec, eErr := st5.equities.SubmitOrder(ctx, equities.OrderRequest{
			Venue:       strings.ToLower(strings.TrimSpace(req.Venue)),
			AccountID:   acct,
			Symbol:      strings.ToUpper(strings.TrimSpace(req.Symbol)),
			Side:        strings.ToUpper(req.Side),
			OrderType:   orderType,
			Quantity:    req.Quantity,
			LimitPrice:  effPrice,
			Environment: env,
		})
		if eErr != nil {
			return trade.LiveExecReceipt{}, eErr
		}
		fillPx := eqRec.LimitPrice
		if fillPx <= 0 {
			fillPx = effPrice
		}
		estUSD = eqRec.Quantity * fillPx
		rec = trade.LiveExecReceipt{
			VenueOrderID: eqRec.ID,
			FilledPrice:  fillPx,
			Immediate:    true,
		}

	default:
		return trade.LiveExecReceipt{}, fmt.Errorf("live execution is not supported for venue %q; switch account to Paper", req.Venue)
	}
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	if eng := s.loadedTasksEngine(); eng != nil {
		if payload, mErr := json.Marshal(map[string]any{
			"venue":        req.Venue,
			"symbol":       req.Symbol,
			"side":         req.Side,
			"quantity":     req.Quantity,
			"filledPrice":  rec.FilledPrice,
			"venueOrderId": rec.VenueOrderID,
			"notionalUsd":  estUSD,
		}); mErr == nil {
			eng.EmitEvent(ctx, "trade.fill", string(payload))
		}
	}
	return rec, nil
}

func (s *Store) readTopOfBookForTrade(ctx context.Context, venue, symbol string) (float64, float64, bool) {
	if s == nil {
		return 0, 0, false
	}
	md := s.loadedMarketDataService()
	if md == nil {
		return 0, 0, false
	}
	effVenue := venue
	if strings.EqualFold(venue, marketdata.VenueHyperliquid) || strings.EqualFold(venue, marketdata.VenueLighter) {
		effVenue = tradeMarketVenueFromCtx(ctx, venue)
	}
	ob, err := md.GetOrderBook(ctx, effVenue, symbol, 1)
	if err != nil || len(ob.Bids) == 0 || len(ob.Asks) == 0 {
		return 0, 0, false
	}
	bid, ask := ob.Bids[0].Price, ob.Asks[0].Price
	if bid <= 0 || ask <= 0 || math.IsNaN(bid) || math.IsNaN(ask) {
		return 0, 0, false
	}
	return bid, ask, true
}

func (s *Store) hyperliquidFastLaneTelemetry() *trade.FastLaneTelemetry {
	var best *hyperliquid.Client
	candidates := []*hyperliquid.Client{
		s.stage4HyperliquidClient("mainnet"),
		s.stage4HyperliquidClient("testnet"),
		pooledHLExecCustodyMainnet,
		pooledHLExecMainnet,
		pooledHLExecTestnet,
	}
	for _, c := range candidates {
		if c == nil {
			continue
		}
		st := c.TransportStats()
		if st.Enabled && (best == nil || st.Connected || st.WSRequests > 0) {
			best = c
			if st.Connected && st.WSRequests > 0 {
				break
			}
		}
	}
	if best == nil {
		return &trade.FastLaneTelemetry{Enabled: true, Connected: false}
	}
	st := best.TransportStats()
	return &trade.FastLaneTelemetry{
		Enabled:       st.Enabled,
		Connected:     st.Connected,
		LastTransport: st.LastTransport,
		LastLatencyMs: st.LastLatencyMs,
		WSRequests:    st.WSRequests,
		RESTFallbacks: st.RESTFallbacks,
	}
}

func buildTPSLBatchRequest(norm trade.OrderRequest, prepQty, prepPrice float64, prepStrategy, prepTIF, vaultAddr string) HyperliquidBatchOrderRequest {
	oppSide := trade.SideSell
	if strings.EqualFold(norm.Side, trade.SideSell) {
		oppSide = trade.SideBuy
	}
	grouping := "normalTpsl"
	if len(norm.TakeProfitLegs) > 1 {
		grouping = "na"
	}
	batchReq := HyperliquidBatchOrderRequest{
		Grouping:     grouping,
		VaultAddress: vaultAddr,
		Orders: []HyperliquidOrderPrepareRequest{{
			Symbol:       norm.Symbol,
			Side:         norm.Side,
			Quantity:     prepQty,
			Price:        prepPrice,
			OrderType:    nonEmpty(prepStrategy, "market"),
			Strategy:     nonEmpty(prepStrategy, "market"),
			Leverage:     norm.Leverage,
			MarginMode:   norm.MarginMode,
			ReduceOnly:   norm.ReduceOnly,
			TimeInForce:  prepTIF,
			VaultAddress: vaultAddr,
		}},
	}
	if len(norm.TakeProfitLegs) > 0 {
		for _, leg := range norm.TakeProfitLegs {
			legQty := prepQty * (leg.SizePct / 100.0)
			if legQty <= 0 {
				continue
			}
			batchReq.Orders = append(batchReq.Orders, HyperliquidOrderPrepareRequest{
				Symbol:          norm.Symbol,
				Side:            oppSide,
				Quantity:        legQty,
				Price:           0,
				OrderType:       "trigger",
				Leverage:        norm.Leverage,
				ReduceOnly:      true,
				TimeInForce:     "Gtc",
				TriggerPrice:    leg.Price,
				TriggerIsMarket: true,
				TPSL:            "tp",
			})
		}
	} else if norm.TargetPrice > 0 {
		batchReq.Orders = append(batchReq.Orders, HyperliquidOrderPrepareRequest{
			Symbol:          norm.Symbol,
			Side:            oppSide,
			Quantity:        prepQty,
			Price:           0,
			OrderType:       "trigger",
			Leverage:        norm.Leverage,
			ReduceOnly:      true,
			TimeInForce:     "Gtc",
			TriggerPrice:    norm.TargetPrice,
			TriggerIsMarket: true,
			TPSL:            "tp",
		})
	}
	if norm.StopPrice > 0 {
		batchReq.Orders = append(batchReq.Orders, HyperliquidOrderPrepareRequest{
			Symbol:          norm.Symbol,
			Side:            oppSide,
			Quantity:        prepQty,
			Price:           0,
			OrderType:       "trigger",
			Leverage:        norm.Leverage,
			ReduceOnly:      true,
			TimeInForce:     "Gtc",
			TriggerPrice:    norm.StopPrice,
			TriggerIsMarket: true,
			TPSL:            "sl",
		})
	}
	return batchReq
}

func (s *Store) modifyLiveTradeRoute(ctx context.Context, plan trade.OrderPlan, newPrice, newQty float64) (trade.LiveExecReceipt, error) {
	if s == nil || plan.Simulated || strings.TrimSpace(plan.VenueOrderID) == "" {
		return trade.LiveExecReceipt{}, errors.New("live modify requires an active venue order id")
	}
	v := strings.ToLower(strings.TrimSpace(plan.Venue))
	switch v {
	case marketdata.VenueHyperliquid:
		return s.modifyLiveHyperliquidOrder(ctx, plan, newPrice, newQty)
	case marketdata.VenueLighter:
		return s.modifyLiveLighterOrder(ctx, plan, newPrice, newQty)
	default:
		return trade.LiveExecReceipt{}, fmt.Errorf("live modify is not supported for venue %q", plan.Venue)
	}
}

func (s *Store) modifyLiveHyperliquidOrder(ctx context.Context, plan trade.OrderPlan, newPrice, newQty float64) (trade.LiveExecReceipt, error) {
	oid, err := strconv.ParseUint(strings.TrimSpace(plan.VenueOrderID), 10, 64)
	if err != nil || oid == 0 {
		return trade.LiveExecReceipt{}, errors.New("valid positive numeric Hyperliquid order id required")
	}
	vRec, _, ok := s.resolveHyperliquidCustodyV2Account(ctx, plan.AccountID)
	if !ok || vRec == nil {
		return trade.LiveExecReceipt{}, errors.New("live Hyperliquid modify requires a Custody V2 venue:<id> account")
	}
	ordType := "limit"
	tif := nonEmpty(strings.TrimSpace(plan.TimeInForce), "Alo")
	if plan.TriggerPrice > 0 && plan.TPSL != "" {
		ordType = "trigger"
		tif = "Gtc"
	}
	modReq := HyperliquidOrderPrepareRequest{
		Symbol:          plan.Symbol,
		Side:            plan.Side,
		Quantity:        newQty,
		Price:           newPrice,
		OrderType:       ordType,
		Leverage:        plan.Leverage,
		MarginMode:      plan.MarginMode,
		ReduceOnly:      plan.ReduceOnly,
		TimeInForce:     tif,
		TriggerPrice:    plan.TriggerPrice,
		TriggerIsMarket: plan.TriggerIsMarket,
		TPSL:            plan.TPSL,
		VaultAddress:    plan.VaultAddress,
	}
	if ordType == "trigger" && plan.TriggerIsMarket {
		modReq.Price = 0
	}
	prep, _, err := s.prepareHLOrderAction(ctx, "", vRec.ID, modReq, hlPrepKindModify, oid, false, nil)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	res, err := s.executePreparedHLModify(ctx, prep)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	rec := trade.LiveExecReceipt{
		VenueOrderID: strconv.FormatUint(res.OrderID, 10),
		FilledPrice:  newPrice,
		Immediate:    res.State == "filled",
	}
	if cli, cErr := s.resolveHyperliquidExecClient(vRec.Network); cErr == nil && cli != nil {
		st := cli.TransportStats()
		rec.ExecTransport = st.LastTransport
		rec.ExecLatencyMs = st.LastLatencyMs
	}
	return rec, nil
}

func (s *Store) cancelLiveTradeRoute(ctx context.Context, plan trade.OrderPlan) error {
	if s == nil || plan.Simulated || strings.TrimSpace(plan.VenueOrderID) == "" {
		return nil
	}
	v := strings.ToLower(strings.TrimSpace(plan.Venue))
	switch v {
	case marketdata.VenueBinance, marketdata.VenueCoinbase, marketdata.VenueKraken, marketdata.VenueBybit, marketdata.VenueOKX:
		if s.providerFixture {
			return nil
		}
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(plan.AccountID)), "venue:") {
			return nil
		}
		vRec, err := s.loadVenueAccountRecord(plan.AccountID)
		if err != nil {
			return err
		}
		if vRec.AccountType != "cex_api" {
			return nil
		}
		creds, err := s.unsealVenueCEXCreds(vRec)
		if err != nil {
			return err
		}
		st5, err := s.ensureStage5Runtime()
		if err != nil {
			return err
		}
		env := "testnet"
		if rt := s.stage4Runtime(); rt != nil && rt.profile == venuecrypto.ExecutionProfileMainnetCapped {
			env = "mainnet"
		}
		sym := strings.ToUpper(strings.TrimSpace(plan.Symbol))
		if sym != "" && !strings.ContainsAny(sym, "-/") && !strings.HasSuffix(sym, "USD") && !strings.HasSuffix(sym, "USDT") && !strings.HasSuffix(sym, "USDC") {
			sym += "-USD"
		}
		return st5.cex.Client().CancelLiveOrder(ctx, v, env, creds, sym, strings.TrimSpace(plan.VenueOrderID))
	case marketdata.VenueHyperliquid:
		return s.cancelLiveHyperliquidOrder(ctx, plan)
	case marketdata.VenueLighter:
		return s.cancelLiveLighterOrder(ctx, plan)
	default:
		return nil
	}
}

var (
	pooledHLExecMainnetOnce        sync.Once
	pooledHLExecMainnet            *hyperliquid.Client
	pooledHLExecMainnetErr         error
	pooledHLExecCustodyMainnetOnce sync.Once
	pooledHLExecCustodyMainnet     *hyperliquid.Client
	pooledHLExecCustodyMainnetErr  error
	pooledHLExecTestnetOnce        sync.Once
	pooledHLExecTestnet            *hyperliquid.Client
	pooledHLExecTestnetErr         error
)

func (s *Store) resolveHyperliquidExecClient(vNet string) (*hyperliquid.Client, error) {
	netName := strings.ToLower(strings.TrimSpace(vNet))
	if netName != "mainnet" {
		netName = "testnet"
	}
	if cli := s.stage4HyperliquidClient(netName); cli != nil {
		return cli, nil
	}
	if netName == "mainnet" {
		rt := s.stage4Runtime()
		if rt != nil && rt.profile == venuecrypto.ExecutionProfileMainnetCapped {
			pooledHLExecMainnetOnce.Do(func() {
				pooledHLExecMainnet, pooledHLExecMainnetErr = hyperliquid.NewMainnetCappedExecutionClient()
			})
			return pooledHLExecMainnet, pooledHLExecMainnetErr
		}
		if s.liveCustodyEnabled() {
			pooledHLExecCustodyMainnetOnce.Do(func() {
				pooledHLExecCustodyMainnet, pooledHLExecCustodyMainnetErr = hyperliquid.NewCustodyMainnetExecutionClient()
			})
			return pooledHLExecCustodyMainnet, pooledHLExecCustodyMainnetErr
		}
		return nil, fmt.Errorf("%w: mainnet Hyperliquid execution is locked; enable Live Trading on this wallet in Wallets -> API Wallets or switch to Paper / Testnet", custody.ErrPolicyDenied)
	}
	pooledHLExecTestnetOnce.Do(func() {
		pooledHLExecTestnet, pooledHLExecTestnetErr = hyperliquid.NewTestnetExecutionClient()
	})
	return pooledHLExecTestnet, pooledHLExecTestnetErr
}

func (s *Store) resolveHyperliquidCustodyV2Account(ctx context.Context, accountID string) (*venueAccountRecord, custody.Backend, bool) {
	cleanID := strings.TrimPrefix(strings.TrimSpace(accountID), "@")
	if !strings.HasPrefix(strings.ToLower(cleanID), "venue:") {
		return nil, nil, false
	}
	vRec, err := s.loadVenueAccountRecord(cleanID)
	if err != nil || vRec.AccountType != "hyperliquid_api" {
		return nil, nil, false
	}
	cs, cErr := s.custodyBackend()
	if cErr != nil || cs == nil {
		return nil, nil, false
	}
	if vRec.SealedAgentKey != nil && !vRec.CustodyV2Managed {
		if _, mErr := s.MigrateLegacyHyperliquidAgentKeys(ctx); mErr == nil {
			if refreshed, rErr := s.loadVenueAccountRecord(accountID); rErr == nil {
				vRec = refreshed
			}
		}
	}
	if !vRec.CustodyV2Managed {
		return nil, nil, false
	}
	return &vRec, cs, true
}

func (s *Store) nextHyperliquidCustodyV2KeyState(ctx context.Context, cs custody.Backend, accountID string) (uint64, string) {
	floor := uint64(s.now().UnixMilli())
	vaultAddr := ""
	if keys, err := cs.ListHyperliquidAgentKeys(ctx); err == nil {
		for _, k := range keys {
			if k.AccountID == accountID {
				vaultAddr = strings.TrimSpace(k.VaultAddress)
				if k.LastNonce >= floor {
					floor = k.LastNonce + 1
				}
				break
			}
		}
	}
	return floor, vaultAddr
}

// formatHyperliquidPerpPrice formats a Hyperliquid perp order limit price cleanly
// without scientific notation, obeying <= 5 significant figures and <= max(0, 6-szDecimals) decimals.
func formatHyperliquidPerpPrice(price float64, szDecimals int) string {
	return formatHyperliquidPrice(price, szDecimals, false)
}

func formatHyperliquidSize(qty float64, szDecimals int) (string, error) {
	if math.IsNaN(qty) || math.IsInf(qty, 0) || qty <= 0 {
		return "", errors.New("order size must be positive")
	}
	dec := szDecimals
	if dec < 0 {
		dec = 0
	}
	if dec > 8 {
		dec = 8
	}
	factor := math.Pow10(dec)
	rounded := math.Round(qty*factor) / factor
	if rounded <= 0 {
		return "", fmt.Errorf("order size %.8f rounds to zero at szDecimals=%d", qty, dec)
	}
	s := strconv.FormatFloat(rounded, 'f', dec, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimRight(s, ".")
	}
	if s == "" || s == "0" {
		return "", fmt.Errorf("order size rounds to zero at szDecimals=%d", dec)
	}
	return s, nil
}

func (s *Store) cancelLiveHyperliquidOrder(ctx context.Context, plan trade.OrderPlan) error {
	oid, err := strconv.ParseUint(strings.TrimSpace(plan.VenueOrderID), 10, 64)
	if err != nil || oid == 0 {
		return nil
	}
	assetSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(plan.Symbol), "-PERP"), "-perp")

	// Prefer unified Custody V2 secp256k1 signing inside fased-signer for venue:<id> accounts.
	if vRec, cs, ok := s.resolveHyperliquidCustodyV2Account(ctx, plan.AccountID); ok {
		client, cErr := s.resolveHyperliquidExecClient(vRec.Network)
		if cErr != nil {
			return cErr
		}
		markets, mErr := client.FetchAllMarkets(ctx)
		if mErr != nil {
			return mErr
		}
		var assetID *uint32
		canonAsset := assetSym
		if m, found := lookupHyperliquidMarketMeta(ctx, client, markets, assetSym); found {
			id := m.AssetIndex
			assetID = &id
			canonAsset = m.Symbol
		}
		if assetID == nil {
			return fmt.Errorf("hyperliquid asset %q not found for cancel", assetSym)
		}
		vaultAddr, vErr := s.resolveHyperliquidExecVault(ctx, cs, *vRec, plan.VaultAddress)
		if vErr != nil {
			return vErr
		}
		policy := venuecrypto.HyperliquidPolicy{
			Version:      1,
			Network:      vRec.Network,
			VaultAddress: vaultAddr,
		}
		intent := venuecrypto.HyperliquidCancelIntent{
			Network:    vRec.Network,
			Asset:      canonAsset,
			AssetIndex: *assetID,
			OrderID:    oid,
			Nonce:      0, // Minted atomically inside custody signer.
			ExpiresAt:  s.now().UTC().Unix() + 60,
		}
		signCtx, cancelSign := context.WithTimeout(ctx, 5*time.Second)
		signed, sErr := cs.SignHyperliquidCancel(signCtx, vRec.ID, intent, policy)
		cancelSign()
		if sErr != nil {
			return sErr
		}
		subCtx, cancelSub := context.WithTimeout(ctx, 5*time.Second)
		_, subErr := client.SubmitSignedCancel(subCtx, intent, &signed, policy.VaultAddress)
		cancelSub()
		return subErr
	}

	return errors.New("live Hyperliquid cancel requires a Custody V2 venue:<id> account")
}

func hlBatchOrderReceipt(prep *hlPreparedAction, res hyperliquid.BatchOrderSubmissionResult, fallbackPx float64, client *hyperliquid.Client) trade.LiveExecReceipt {
	var oid uint64
	filledPx := fallbackPx
	var state string
	var extras, tpOIDs []string
	var stopOID string
	if len(res.Statuses) > 0 {
		oid = res.Statuses[0].OrderID
		state = res.Statuses[0].State
		if res.Statuses[0].AvgPrice != "" {
			if parsed, pErr := strconv.ParseFloat(res.Statuses[0].AvgPrice, 64); pErr == nil && parsed > 0 {
				filledPx = parsed
			}
		}
		for i := 1; i < len(res.Statuses); i++ {
			subID := res.Statuses[i].OrderID
			if subID == 0 {
				continue
			}
			idStr := strconv.FormatUint(subID, 10)
			extras = append(extras, idStr)
			if prep != nil && i < len(prep.BatchOrderIntent.Orders) {
				leg := prep.BatchOrderIntent.Orders[i]
				if leg.Trigger != nil {
					if strings.EqualFold(leg.Trigger.TPSL, "tp") {
						tpOIDs = append(tpOIDs, idStr)
					} else if strings.EqualFold(leg.Trigger.TPSL, "sl") && stopOID == "" {
						stopOID = idStr
					}
				}
			}
		}
	}
	rec := trade.LiveExecReceipt{
		VenueOrderID:    strconv.FormatUint(oid, 10),
		ExtraOrderIDs:   extras,
		TPOrderIDs:      tpOIDs,
		StopOrderID:     stopOID,
		FilledPrice:     filledPx,
		Immediate:       state == "filled",
		ExchangeManaged: true,
	}
	if client != nil {
		st := client.TransportStats()
		rec.ExecTransport = st.LastTransport
		rec.ExecLatencyMs = st.LastLatencyMs
	}
	return rec
}

func (s *Store) executeLiveHyperliquidOrder(ctx context.Context, req trade.OrderRequest, effPrice float64) (trade.LiveExecReceipt, error) {
	if prep, ok := preparedHLOrderFromCtx(ctx); ok {
		if prep.Kind == hlPrepKindBatchOrder {
			res, bErr := s.executePreparedHLBatchOrder(ctx, prep)
			if bErr != nil {
				return trade.LiveExecReceipt{}, bErr
			}
			cli, _ := s.resolveHyperliquidExecClient(prep.Policy.Network)
			return hlBatchOrderReceipt(prep, res, effPrice, cli), nil
		}
		prepSz, pErr := strconv.ParseFloat(strings.TrimSpace(prep.OrderIntent.Size), 64)
		if pErr != nil || prepSz <= 0 || math.Abs(prepSz-req.Quantity) > math.Max(1e-4, math.Max(prepSz, req.Quantity)*0.05) {
			return trade.LiveExecReceipt{}, fmt.Errorf("prepared Hyperliquid order size (%s) does not match execution leg quantity (%.8g)", prep.OrderIntent.Size, req.Quantity)
		}
		return s.executePreparedHLOrder(ctx, prep)
	}
	var cloid [16]byte
	if _, err := rand.Read(cloid[:]); err != nil {
		return trade.LiveExecReceipt{}, err
	}
	now := s.now().Unix()
	tif := "Gtc"
	if req.Strategy == trade.StrategyMarket {
		tif = "Ioc"
	}
	switch strings.ToLower(strings.TrimSpace(req.TimeInForce)) {
	case "gtc":
		tif = "Gtc"
	case "ioc":
		tif = "Ioc"
	case "alo":
		tif = "Alo"
	}
	lev := req.Leverage
	if lev == 0 {
		lev = 1
	}
	var isCross *bool
	switch strings.ToLower(strings.TrimSpace(req.MarginMode)) {
	case "cross":
		v := true
		isCross = &v
	case "isolated":
		v := false
		isCross = &v
	}
	baseSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(req.Symbol), "-PERP"), "-perp")

	// Route Hyperliquid venue:<id> accounts directly through fased-signer Custody V2 secp256k1/EIP-712.
	if vRec, cs, ok := s.resolveHyperliquidCustodyV2Account(ctx, req.AccountID); ok {
		client, cErr := s.resolveHyperliquidExecClient(vRec.Network)
		if cErr != nil {
			return trade.LiveExecReceipt{}, cErr
		}
		markets, mErr := client.FetchAllMarkets(ctx)
		if mErr != nil {
			return trade.LiveExecReceipt{}, mErr
		}
		canonAsset := baseSym
		szDecimals := 2
		isSpot := false
		var mktMeta hyperliquid.MarketMeta
		if m, found := lookupHyperliquidMarketMeta(ctx, client, markets, baseSym); found {
			mktMeta = m
			canonAsset = m.Symbol // Preserve exact HL asset casing (e.g. kPEPE, HYPE/USDC)
			szDecimals = m.SzDecimals
			isSpot = m.IsSpot || venuecrypto.IsHyperliquidSpotAssetIndex(m.AssetIndex)
		}
		reduceOnly := req.ReduceOnly
		if isSpot {
			if lev > 1 {
				return trade.LiveExecReceipt{}, fmt.Errorf("%w: Hyperliquid spot orders only support 1x leverage", custody.ErrPolicyDenied)
			}
			lev = 1
			if reduceOnly {
				return trade.LiveExecReceipt{}, fmt.Errorf("%w: Hyperliquid spot orders cannot set reduceOnly", custody.ErrPolicyDenied)
			}
			v := false
			isCross = &v
		}
		vaultAddr, vErr := s.resolveHyperliquidExecVault(ctx, cs, *vRec, req.VaultAddress)
		if vErr != nil {
			return trade.LiveExecReceipt{}, vErr
		}
		var trig *venuecrypto.HyperliquidOrderTrigger
		effTriggerPx := req.TriggerPrice
		effTriggerIsMarket := req.TriggerIsMarket
		effTPSL := strings.ToLower(strings.TrimSpace(req.TPSL))
		if req.Strategy == trade.StrategyStopMarket || req.Strategy == trade.StrategyStopLimit {
			if effTriggerPx <= 0 && req.StopPrice > 0 {
				effTriggerPx = req.StopPrice
			}
			effTriggerIsMarket = req.Strategy == trade.StrategyStopMarket
			if effTPSL == "" {
				effTPSL = "sl"
			}
		}
		if effTriggerPx > 0 && effTPSL != "" {
			trig = &venuecrypto.HyperliquidOrderTrigger{
				IsMarket:     effTriggerIsMarket,
				TriggerPrice: formatHyperliquidPrice(effTriggerPx, szDecimals, isSpot),
				TPSL:         effTPSL,
			}
		}
		limitPxVal := effPrice
		if trig != nil && effTriggerIsMarket && effTriggerPx > 0 {
			if req.Side == trade.SideBuy {
				limitPxVal = effTriggerPx * 1.015
			} else {
				limitPxVal = effTriggerPx * 0.985
			}
		} else if tif == "Ioc" && limitPxVal > 0 && req.Strategy == trade.StrategyMarket {
			if req.Side == trade.SideBuy {
				limitPxVal = limitPxVal * 1.015
			} else {
				limitPxVal = limitPxVal * 0.985
			}
		}
		sizeStr, szErr := formatHyperliquidSize(req.Quantity, szDecimals)
		if szErr != nil {
			return trade.LiveExecReceipt{}, szErr
		}
		if !isSpot && (req.TargetPrice > 0 || req.StopPrice > 0 || len(req.TakeProfitLegs) > 0) && effTPSL == "" && req.Strategy != trade.StrategyStopMarket && req.Strategy != trade.StrategyStopLimit {
			normCopy := req
			normCopy.Symbol = canonAsset
			normCopy.Leverage = lev
			normCopy.ReduceOnly = reduceOnly
			batchReq := buildTPSLBatchRequest(normCopy, req.Quantity, limitPxVal, nonEmpty(req.Strategy, "market"), tif, vaultAddr)
			if len(batchReq.Orders) > 0 {
				batchReq.Orders[0].ClientOrderID = "0x" + hex.EncodeToString(cloid[:])
			}
			prep, _, bErr := s.prepareHLBatchOrderAction(ctx, "", vRec.ID, batchReq, false)
			if bErr != nil {
				return trade.LiveExecReceipt{}, bErr
			}
			bRes, exErr := s.executePreparedHLBatchOrder(ctx, prep)
			if exErr != nil {
				return trade.LiveExecReceipt{}, exErr
			}
			return hlBatchOrderReceipt(prep, bRes, effPrice, client), nil
		}
		draft := hyperliquid.OrderDraft{
			Asset:         canonAsset,
			IsBuy:         req.Side == trade.SideBuy,
			IsCross:       isCross,
			LimitPrice:    formatHyperliquidPrice(limitPxVal, szDecimals, isSpot),
			Size:          sizeStr,
			Leverage:      lev,
			ReduceOnly:    reduceOnly,
			TimeInForce:   tif,
			Grouping:      nonEmpty(strings.TrimSpace(req.Grouping), "na"),
			Trigger:       trig,
			ClientOrderID: "0x" + hex.EncodeToString(cloid[:]),
		}
		if sched := onchain.EffectiveHyperliquidBuilderFee(vRec.Network, s.ActiveFeeTier(ctx)); sched.Enabled {
			draft.BuilderAddress = sched.BuilderAddress
			draft.BuilderFeeTenthsBps = sched.FeeTenthsBps
		}
		maxLev := vRec.Policy.MaxLeverage
		if maxLev == 0 {
			maxLev = venuecrypto.HyperliquidMaxHardLeverage
		}
		if !isSpot && mktMeta.MaxLeverage > 0 && mktMeta.MaxLeverage < maxLev {
			maxLev = mktMeta.MaxLeverage
		}
		if maxLev > venuecrypto.HyperliquidMaxHardLeverage {
			maxLev = venuecrypto.HyperliquidMaxHardLeverage
		}
		maxNotional := uint64(venuecrypto.HyperliquidMaxHardNotionalMicroUSD)
		if vRec.Policy.MaxOrderUSD > 0 {
			maxNotional = uint64(vRec.Policy.MaxOrderUSD * 1_000_000)
		}
		previewNonce := uint64(s.now().UnixMilli())
		if previewNonce == 0 {
			previewNonce = 1
		}
		lastNonce := previewNonce - 1
		collarBps := uint32(500)
		policy := venuecrypto.HyperliquidPolicy{
			Version:                   1,
			Network:                   vRec.Network,
			VaultAddress:              vaultAddr,
			AllowedAssets:             []string{canonAsset},
			MaxLeverage:               maxLev,
			MaxNotionalMicroUSD:       maxNotional,
			MaxOrderPriceBpsDeviation: collarBps,
			ExpiresAt:                 now + 300,
		}
		cappedProfile, previewMaxOrder := s.stage4MainnetCapped()
		previewMainnetCapped := cappedProfile && policy.Network == "mainnet"
		if !previewMainnetCapped {
			previewMaxOrder = 0
		}
		var (
			preview hyperliquid.OrderPreview
			pErr    error
		)
		if policy.Network == "mainnet" && !previewMainnetCapped && s.liveCustodyEnabled() {
			preview, _, pErr = hyperliquid.PreviewOrderForCustodyV2(markets, policy, draft, lastNonce, previewNonce, now)
		} else {
			preview, _, pErr = hyperliquid.PreviewOrderForProfile(markets, policy, draft, lastNonce, previewNonce, now, previewMainnetCapped, previewMaxOrder)
		}
		if pErr != nil {
			return trade.LiveExecReceipt{}, pErr
		}
		// Let the custody signer mint max(nowMs, lastNonce+1) atomically in a single IPC hop,
		// bundling leverage/margin-mode sync when needed so leverage never silently fails.
		preview.Intent.Nonce = 0
		var levSync *custody.HyperliquidLeverageSync
		if !isSpot && mktMeta.Symbol != "" && s.needsHyperliquidLeverageSync(vRec.ID, vaultAddr, mktMeta.Symbol, lev, req.MarginMode) {
			isCrossSync := strings.EqualFold(strings.TrimSpace(req.MarginMode), "cross")
			if mktMeta.OnlyIsolated {
				isCrossSync = false
			}
			levSync = &custody.HyperliquidLeverageSync{
				Intent: venuecrypto.HyperliquidUpdateLeverageIntent{
					Network:    policy.Network,
					Asset:      mktMeta.Symbol,
					AssetIndex: mktMeta.AssetIndex,
					Leverage:   lev,
					IsCross:    isCrossSync,
					Nonce:      0,
					ExpiresAt:  now + 60,
				},
			}
		}
		signCtx, cancelSign := context.WithTimeout(ctx, 5*time.Second)
		if levSync != nil {
			signCtx = custody.WithHyperliquidLeverageSync(signCtx, levSync)
		}
		signed, sErr := cs.SignHyperliquidOrder(signCtx, vRec.ID, preview.Intent, policy)
		cancelSign()
		if sErr != nil {
			return trade.LiveExecReceipt{}, sErr
		}
		if levSync != nil && levSync.Signed != nil {
			levCtx, cancelLev := context.WithTimeout(ctx, 5*time.Second)
			_, levErr := client.SubmitSignedUpdateLeverage(levCtx, levSync.Intent, levSync.Signed, policy.VaultAddress)
			cancelLev()
			if levErr != nil {
				return trade.LiveExecReceipt{}, fmt.Errorf("sync Hyperliquid leverage (%s %dx): %w", levSync.Intent.Asset, levSync.Intent.Leverage, levErr)
			}
			s.recordHyperliquidLeverageSynced(vRec.ID, policy.VaultAddress, levSync.Intent.Asset, levSync.Intent.Leverage, levSync.Intent.IsCross)
		}
		subCtx, cancelSub := context.WithTimeout(ctx, 5*time.Second)
		res, subErr := client.SubmitSignedOrder(subCtx, preview.Intent, &signed, policy.VaultAddress)
		cancelSub()
		if subErr != nil {
			return trade.LiveExecReceipt{}, subErr
		}
		if res.State != "" && res.State != "ok" && res.State != "resting" && res.State != "filled" {
			return trade.LiveExecReceipt{}, fmt.Errorf("hyperliquid rejected order (%s): %s", res.State, res.Message)
		}
		filledPx := effPrice
		if res.AvgPrice != "" {
			if parsed, pErr := strconv.ParseFloat(res.AvgPrice, 64); pErr == nil && parsed > 0 {
				filledPx = parsed
			}
		}
		st := client.TransportStats()
		return trade.LiveExecReceipt{
			VenueOrderID:  strconv.FormatUint(res.OrderID, 10),
			FilledPrice:   filledPx,
			Immediate:     res.State == "filled",
			ExecTransport: st.LastTransport,
			ExecLatencyMs: st.LastLatencyMs,
		}, nil
	}

	return trade.LiveExecReceipt{}, errors.New("live Hyperliquid execution requires a Custody V2 venue:<id> account")
}

func (s *Store) evaluateFasedScriptBot(ctx context.Context, bot trade.TradeBot, candles []marketdata.Candle) (string, string, string, error) {
	ql, err := s.quantLabService()
	if err != nil {
		return "", "", "", err
	}
	rec, ok, err := ql.GetScript(ctx, bot.ScriptID)
	if err != nil {
		return "", "", "", err
	}
	if !ok {
		return "", "", "", fmt.Errorf("fasedscript %q not found", bot.ScriptID)
	}
	prog, err := fasedscript.CompileCached(rec.ID, rec.Source)
	if err != nil {
		return "", "", "", err
	}
	evalCtx, cancelEval := context.WithTimeout(ctx, fasedscript.DefaultEvalTimeout)
	res, err := prog.EvalContext(evalCtx, candles, nil)
	cancelEval()
	if err != nil {
		return "", "", "", err
	}
	last := len(candles) - 1
	if last < 0 {
		return "hold", "", "", nil
	}
	if last < len(res.Strategy.Long) && res.Strategy.Long[last] {
		return "enter_long", trade.SideBuy, "FasedScript bot " + bot.Name + " long signal", nil
	}
	if last < len(res.Strategy.Short) && res.Strategy.Short[last] {
		return "enter_short", trade.SideSell, "FasedScript bot " + bot.Name + " short signal", nil
	}
	return "hold", "", "", nil
}

func (s *Store) evaluateAIAgentBot(ctx context.Context, bot trade.TradeBot, candles []marketdata.Candle) (string, string, string, error) {
	if len(candles) < 3 {
		return "hold", "", "", nil
	}
	first := candles[0].Close
	last := candles[len(candles)-1].Close
	pctMove := 0.0
	if first > 0 {
		pctMove = ((last - first) / first) * 100
	}
	req := decision.EvaluateRequest{
		State: fmt.Sprintf("bot=%s agent=%s venue=%s symbol=%s interval=%s close=%.4f pctMove=%.2f",
			bot.Name, bot.AgentID, bot.Venue, bot.Symbol, bot.Interval, last, pctMove),
		Questions: map[string]decision.QuestionSpec{
			"bullish": {
				Type:         decision.TypeNoul,
				Instructions: "Probability that price continues upward with disciplined risk/reward.",
			},
		},
	}
	if strings.TrimSpace(bot.AgentID) != "" {
		if prof, pErr := s.GetAgentProfile(ctx, bot.AgentID); pErr == nil {
			req.ProviderAccountRef = strings.TrimSpace(prof.ConnectionRef)
			if req.ProviderAccountRef == "" && prof.Provider != "" && prof.Provider != "none" {
				req.Provider = prof.Provider
			}
			req.Model = strings.TrimSpace(prof.Model)
		}
	}
	resp, err := s.ClassifyWithAI(ctx, req)
	if err != nil {
		resp, _ = decision.EvaluateFallback(req, s.now())
	}
	ans, ok := resp.Answers["bullish"]
	if ok && ans.Noul != nil && ans.Confidence >= 0.70 {
		if *ans.Noul >= 0.72 {
			return "ai_long", trade.SideBuy, fmt.Sprintf("AI bot %s long (p=%.2f)", bot.Name, *ans.Noul), nil
		}
		if *ans.Noul <= 0.28 {
			return "ai_short", trade.SideSell, fmt.Sprintf("AI bot %s short (p=%.2f)", bot.Name, *ans.Noul), nil
		}
	}
	return "hold", "", "", nil
}

func (s *Store) evaluateTradeBots(ctx context.Context, ts *trade.Service) {
	if s == nil || ts == nil {
		return
	}
	if _, err := ts.EvaluateBots(ctx); err != nil && !errors.Is(err, context.Canceled) {
		coreLogger.Warn("trade bots sweep held", "err", sanitizeDiagValue(err.Error(), 200))
	}
}
