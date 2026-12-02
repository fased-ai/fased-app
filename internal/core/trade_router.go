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
	"time"

	"github.com/fased-ai/fased-app/internal/cex"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/decision"
	"github.com/fased-ai/fased-app/internal/equities"
	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/signer"
	"github.com/fased-ai/fased-app/internal/trade"
)

// TradeAccountOption describes a selectable execution account surfaced to the #trade ticket and bot runner.
type TradeAccountOption struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	Kind          string `json:"kind"` // paper | solana | hardware | exchange
	Role          string `json:"role,omitempty"`
	Custody       string `json:"custody,omitempty"`
	Cluster       string `json:"cluster,omitempty"`
	ExecutionMode string `json:"executionMode"`
	Address       string `json:"address,omitempty"`
	Venue         string `json:"venue,omitempty"`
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
				ID:            "venue:" + v.ID,
				Label:         v.Name,
				Kind:          "exchange",
				Cluster:       v.Network,
				ExecutionMode: trade.ExecutionModeLive,
				Address:       nonEmpty(v.MainAddress, v.AgentAddress),
				Venue:         v.Venue,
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
			WalletHandle: strings.TrimSpace(req.AccountID),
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
		return trade.LiveExecReceipt{}, fmt.Errorf("trading is disabled for venue %q; enable Trading in Settings -> Data & Feeds", req.Venue)
	}
	rt := s.stage4Runtime()
	if rt == nil || (rt.profile != signer.ExecutionProfileTestnet && rt.profile != signer.ExecutionProfileMainnetCapped) {
		return trade.LiveExecReceipt{}, errors.New("live execution disabled (--execution-profile=off); switch account to Paper or restart with --execution-profile=testnet|mainnet-capped")
	}

	var (
		rec    trade.LiveExecReceipt
		err    error
		estUSD float64
	)

	effPrice := req.EntryPrice
	if effPrice <= 0 {
		effPrice = refPrice
	}

	var resolvedVenueRec *venueAccountRecord
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(req.AccountID)), "venue:") {
		vRec, vErr := s.loadVenueAccountRecord(req.AccountID)
		if vErr != nil {
			return trade.LiveExecReceipt{}, vErr
		}
		if pErr := validateVenueAccountOrderPolicy(vRec, req, req.Quantity*effPrice); pErr != nil {
			return trade.LiveExecReceipt{}, fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr)
		}
		resolvedVenueRec = &vRec
	}

	switch strings.ToLower(strings.TrimSpace(req.Venue)) {
	case marketdata.VenueHyperliquid:
		rec, err = s.executeLiveHyperliquidOrder(ctx, req, effPrice)

	case marketdata.VenueSolana, "onchain":
		if resolvedWallet != nil && custodyBackend != nil {
			// Execute live @wallet: Solana orders strictly through signer-verified Jupiter Swap v2.
			// Never silently translate a #trade buy/sell signal into an outbound solana.nativeTransfer.
			targetMint := ""
			symClean := strings.TrimSpace(req.Symbol)
			if canon, _, vErr := custody.ValidateSolanaPublicAddress(symClean); vErr == nil {
				targetMint = canon
			} else {
				base := strings.ToUpper(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(symClean, "-PERP"), "-USD"), "USDC"))
				base = strings.TrimSuffix(base, "/USD")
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
			quoteMint := "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v" // USDC
			if targetMint == quoteMint {
				quoteMint = "So11111111111111111111111111111111111111112" // SOL
			}
			inMint, outMint := quoteMint, targetMint
			amtHuman := strconv.FormatFloat(req.Quantity*math.Max(effPrice, 0.0001), 'f', 6, 64)
			if strings.EqualFold(req.Side, trade.SideSell) {
				inMint, outMint = targetMint, quoteMint
				amtHuman = strconv.FormatFloat(req.Quantity, 'f', -1, 64)
			}
			qRes, qErr := s.quoteJupiterSwap(ctx, resolvedWallet.ID, JupiterSwapQuoteRequest{
				WalletID:      resolvedWallet.ID,
				InputMint:     inMint,
				OutputMint:    outMint,
				AmountHuman:   amtHuman,
				PrepareReview: true,
				IsBotOrAuto:   isBotOrAuto,
				AgentID:       req.AgentID,
				Venue:         marketdata.VenueSolana,
			})
			if qErr != nil {
				return trade.LiveExecReceipt{}, qErr
			}
			if qRes.Review == nil || !qRes.Review.SimulationOK {
				simErr := "swap simulation failed"
				if qRes.Review != nil && qRes.Review.SimulationError != "" {
					simErr = qRes.Review.SimulationError
				}
				return trade.LiveExecReceipt{}, errors.New(simErr)
			}
			actor := "trade:" + req.Mode
			if req.AgentID != "" {
				actor = "agent:" + req.AgentID
			}
			led, eErr := custodyBackend.ExecuteNativeReview(ctx, resolvedWallet.ID, qRes.Review.ID, actor)
			if eErr != nil {
				return trade.LiveExecReceipt{}, eErr
			}
			estUSD = qRes.InputValueUSD
			rec = trade.LiveExecReceipt{
				VenueOrderID: led.ID,
				TxSignature:  led.TxSignature,
				FilledPrice:  effPrice,
				Immediate:    led.State == custody.LedgerConfirmed || led.State == custody.LedgerBroadcast,
			}
			break
		}
		if !s.providerFixture && rt.profile == signer.ExecutionProfileMainnetCapped {
			return trade.LiveExecReceipt{}, errors.New("live Mainnet Solana spot execution requires a @wallet:<id> custody account")
		}
		estMicro := uint64(math.Max(1000, math.Round(req.Quantity*refPrice*1_000_000)))
		memo := fmt.Sprintf("fased-%s-%s-%s", req.Symbol, req.Side, strconv.FormatFloat(req.Quantity, 'f', -1, 64))
		if len(memo) > 64 {
			memo = memo[:64]
		}
		if rt.profile == signer.ExecutionProfileMainnetCapped && rt.mainnetExecutor != nil {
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

	case marketdata.VenueLighter:
		lighterOrderType := "LIMIT"
		if req.Strategy == trade.StrategyMarket {
			lighterOrderType = "MARKET"
		}
		res, lErr := s.rehearseLighter(ctx, LighterRehearseRequest{
			Symbol:    req.Symbol,
			Side:      strings.ToUpper(req.Side),
			Price:     strconv.FormatFloat(refPrice, 'f', -1, 64),
			Size:      strconv.FormatFloat(req.Quantity, 'f', -1, 64),
			OrderType: lighterOrderType,
			Submit:    true,
		})
		if lErr != nil {
			return trade.LiveExecReceipt{}, lErr
		}
		rec = trade.LiveExecReceipt{
			VenueOrderID: res.OperationID,
			FilledPrice:  refPrice,
			Immediate:    res.Submission != nil && res.Submission.Submitted,
		}

	case "polymarket":
		res, pErr := s.rehearsePolymarket(ctx, PolymarketRehearseRequest{
			TokenID: req.Symbol,
			Side:    strings.ToUpper(req.Side),
			Price:   strconv.FormatFloat(refPrice, 'f', -1, 64),
			Shares:  strconv.FormatFloat(req.Quantity, 'f', -1, 64),
			Submit:  true,
		})
		if pErr != nil {
			return trade.LiveExecReceipt{}, pErr
		}
		rec = trade.LiveExecReceipt{
			VenueOrderID: res.OperationID,
			FilledPrice:  refPrice,
			Immediate:    res.Submission != nil && res.Submission.Submitted,
		}

	case "kalshi":
		kalshiSide := strings.ToLower(strings.TrimSpace(req.Side))
		switch kalshiSide {
		case "buy":
			kalshiSide = "bid"
		case "sell":
			kalshiSide = "ask"
		}
		res, kErr := s.rehearseKalshi(ctx, KalshiRehearseRequest{
			Ticker: req.Symbol,
			Side:   kalshiSide,
			Count:  strconv.FormatFloat(math.Max(1, math.Round(req.Quantity)), 'f', 0, 64),
			Price:  strconv.FormatFloat(refPrice, 'f', -1, 64),
			Submit: true,
		})
		if kErr != nil {
			return trade.LiveExecReceipt{}, kErr
		}
		rec = trade.LiveExecReceipt{
			VenueOrderID: res.OperationID,
			FilledPrice:  refPrice,
			Immediate:    res.Submission != nil && res.Submission.Submitted,
		}

	case marketdata.VenueBinance, marketdata.VenueCoinbase, marketdata.VenueKraken, marketdata.VenueBybit, marketdata.VenueOKX:
		st5, sErr := s.ensureStage5Runtime()
		if sErr != nil {
			return trade.LiveExecReceipt{}, sErr
		}
		env := "testnet"
		orderType := "MARKET"
		if req.Strategy == trade.StrategyLimit || rt.profile == signer.ExecutionProfileMainnetCapped {
			orderType = "LIMIT"
		}
		if rt.profile == signer.ExecutionProfileMainnetCapped {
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
		if req.Strategy == trade.StrategyLimit || rt.profile == signer.ExecutionProfileMainnetCapped {
			orderType = "LIMIT"
		}
		if rt.profile == signer.ExecutionProfileMainnetCapped {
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
		if rt := s.stage4Runtime(); rt != nil && rt.profile == signer.ExecutionProfileMainnetCapped {
			env = "mainnet"
		}
		sym := strings.ToUpper(strings.TrimSpace(plan.Symbol))
		if sym != "" && !strings.ContainsAny(sym, "-/") && !strings.HasSuffix(sym, "USD") && !strings.HasSuffix(sym, "USDT") && !strings.HasSuffix(sym, "USDC") {
			sym += "-USD"
		}
		return st5.cex.Client().CancelLiveOrder(ctx, v, env, creds, sym, strings.TrimSpace(plan.VenueOrderID))
	case marketdata.VenueHyperliquid:
		return s.cancelLiveHyperliquidOrder(ctx, plan)
	default:
		return nil
	}
}

func (s *Store) resolveHyperliquidExecClient(vNet string) (*hyperliquid.Client, error) {
	netName := strings.ToLower(strings.TrimSpace(vNet))
	if netName != "mainnet" {
		netName = "testnet"
	}
	if hlRT := s.hyperliquidRuntime(); hlRT != nil && hlRT.client != nil && strings.EqualFold(hlRT.client.Network(), netName) {
		return hlRT.client, nil
	}
	if netName == "mainnet" {
		rt := s.stage4Runtime()
		if rt == nil || rt.profile != signer.ExecutionProfileMainnetCapped {
			return nil, errors.New("mainnet Hyperliquid execution requires --execution-profile=mainnet-capped")
		}
		return hyperliquid.NewMainnetCappedExecutionClient()
	}
	return hyperliquid.NewTestnetExecutionClient()
}

func (s *Store) resolveHyperliquidCustodyV2Account(ctx context.Context, accountID string) (*venueAccountRecord, custody.Backend, bool) {
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(accountID)), "venue:") {
		return nil, nil, false
	}
	vRec, err := s.loadVenueAccountRecord(accountID)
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

func (s *Store) nextHyperliquidCustodyV2Nonce(ctx context.Context, cs custody.Backend, accountID string) uint64 {
	floor := uint64(s.now().UnixMilli())
	if keys, err := cs.ListHyperliquidAgentKeys(ctx); err == nil {
		for _, k := range keys {
			if k.AccountID == accountID && k.LastNonce >= floor {
				floor = k.LastNonce + 1
			}
		}
	}
	return floor
}

func (s *Store) cancelLiveHyperliquidOrder(ctx context.Context, plan trade.OrderPlan) error {
	oid, err := strconv.ParseUint(strings.TrimSpace(plan.VenueOrderID), 10, 64)
	if err != nil || oid == 0 {
		return nil
	}
	assetSym := strings.ToUpper(strings.TrimSuffix(strings.TrimSpace(plan.Symbol), "-PERP"))

	// Prefer unified Custody V2 secp256k1 signing inside fased-signer for venue:<id> accounts.
	if vRec, cs, ok := s.resolveHyperliquidCustodyV2Account(ctx, plan.AccountID); ok {
		client, cErr := s.resolveHyperliquidExecClient(vRec.Network)
		if cErr != nil {
			return cErr
		}
		markets, mErr := client.FetchMarkets(ctx)
		if mErr != nil {
			return mErr
		}
		var assetID *uint32
		for _, m := range markets.Markets {
			if strings.EqualFold(m.Symbol, assetSym) {
				id := m.AssetIndex
				assetID = &id
				break
			}
		}
		if assetID == nil {
			return fmt.Errorf("hyperliquid asset %q not found for cancel", assetSym)
		}
		cancelNonce := s.nextHyperliquidCustodyV2Nonce(ctx, cs, vRec.ID)
		policy := signer.HyperliquidPolicy{
			Version: 1,
			Network: vRec.Network,
		}
		intent := signer.HyperliquidCancelIntent{
			Network:    vRec.Network,
			Asset:      assetSym,
			AssetIndex: *assetID,
			OrderID:    oid,
			Nonce:      cancelNonce,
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

	s.ensureHyperliquidIPC(ctx)
	hlRT := s.hyperliquidRuntime()
	if hlRT == nil {
		return nil
	}
	hlRT.mu.Lock()
	needRefresh := len(hlRT.markets.Markets) == 0
	hlRT.mu.Unlock()
	if needRefresh {
		if err := s.refreshHyperliquidState(ctx, hlRT); err != nil {
			return err
		}
	}
	hlRT.mu.Lock()
	floor := uint64(s.now().UnixMilli())
	if hlRT.lastNonce >= floor {
		floor = hlRT.lastNonce + 1
	}
	if hlRT.nextNonce < floor {
		hlRT.nextNonce = floor
	} else {
		hlRT.nextNonce++
	}
	cancelNonce := hlRT.nextNonce
	markets := hlRT.markets
	policy := hlRT.policy
	signerBackend := hlRT.signer
	client := hlRT.client
	hlRT.mu.Unlock()

	var assetID *uint32
	for _, m := range markets.Markets {
		if strings.EqualFold(m.Symbol, assetSym) {
			id := m.AssetIndex
			assetID = &id
			break
		}
	}
	if assetID == nil {
		return fmt.Errorf("hyperliquid asset %q not found for cancel", assetSym)
	}
	intent := signer.HyperliquidCancelIntent{
		Network:    policy.Network,
		Asset:      assetSym,
		AssetIndex: *assetID,
		OrderID:    oid,
		Nonce:      cancelNonce,
		ExpiresAt:  s.now().UTC().Unix() + 60,
	}
	signCtx, cancelSign := context.WithTimeout(ctx, 5*time.Second)
	signed, err := signerBackend.SignCancel(signCtx, intent, policy)
	cancelSign()
	if err != nil {
		return err
	}
	subCtx, cancelSub := context.WithTimeout(ctx, 5*time.Second)
	_, subErr := client.SubmitSignedCancel(subCtx, intent, signed, policy.VaultAddress)
	cancelSub()
	return subErr
}

func (s *Store) executeLiveHyperliquidOrder(ctx context.Context, req trade.OrderRequest, effPrice float64) (trade.LiveExecReceipt, error) {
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
	draft := hyperliquid.OrderDraft{
		Asset:         strings.ToUpper(strings.TrimSuffix(req.Symbol, "-PERP")),
		IsBuy:         req.Side == trade.SideBuy,
		IsCross:       isCross,
		LimitPrice:    strconv.FormatFloat(effPrice, 'g', 5, 64),
		Size:          strconv.FormatFloat(req.Quantity, 'f', -1, 64),
		Leverage:      lev,
		ReduceOnly:    req.ReduceOnly,
		TimeInForce:   tif,
		ClientOrderID: "0x" + hex.EncodeToString(cloid[:]),
	}

	// Route Hyperliquid venue:<id> accounts directly through fased-signer Custody V2 secp256k1/EIP-712.
	if vRec, cs, ok := s.resolveHyperliquidCustodyV2Account(ctx, req.AccountID); ok {
		client, cErr := s.resolveHyperliquidExecClient(vRec.Network)
		if cErr != nil {
			return trade.LiveExecReceipt{}, cErr
		}
		markets, mErr := client.FetchMarkets(ctx)
		if mErr != nil {
			return trade.LiveExecReceipt{}, mErr
		}
		maxLev := vRec.Policy.MaxLeverage
		if maxLev == 0 {
			maxLev = 5
		}
		maxNotional := uint64(signer.HyperliquidMaxHardNotionalMicroUSD)
		if vRec.Policy.MaxOrderUSD > 0 {
			maxNotional = uint64(vRec.Policy.MaxOrderUSD * 1_000_000)
		}
		policy := signer.HyperliquidPolicy{
			Version:                   1,
			Network:                   vRec.Network,
			AllowedAssets:             []string{draft.Asset},
			MaxLeverage:               maxLev,
			MaxNotionalMicroUSD:       maxNotional,
			MaxOrderPriceBpsDeviation: 500,
			ExpiresAt:                 now + 300,
		}
		levNonce := s.nextHyperliquidCustodyV2Nonce(ctx, cs, vRec.ID)
		orderNonce := levNonce + 1
		cappedProfile, previewMaxOrder := s.stage4MainnetCapped()
		previewMainnetCapped := cappedProfile && policy.Network == "mainnet"
		if !previewMainnetCapped {
			previewMaxOrder = 0
		}
		preview, _, pErr := hyperliquid.PreviewOrderForProfile(markets, policy, draft, levNonce, orderNonce, now, previewMainnetCapped, previewMaxOrder)
		if pErr != nil {
			return trade.LiveExecReceipt{}, pErr
		}
		signCtx, cancelSign := context.WithTimeout(ctx, 5*time.Second)
		signed, sErr := cs.SignHyperliquidOrder(signCtx, vRec.ID, preview.Intent, policy)
		cancelSign()
		if sErr != nil {
			return trade.LiveExecReceipt{}, sErr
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
		return trade.LiveExecReceipt{
			VenueOrderID: strconv.FormatUint(res.OrderID, 10),
			FilledPrice:  filledPx,
			Immediate:    res.State == "filled",
		}, nil
	}

	s.ensureHyperliquidIPC(ctx)
	hlRT := s.hyperliquidRuntime()
	if hlRT == nil {
		return trade.LiveExecReceipt{}, signer.ErrUnavailable
	}
	hlRT.mu.Lock()
	needRefresh := len(hlRT.markets.Markets) == 0
	hlRT.mu.Unlock()
	if needRefresh {
		if err := s.refreshHyperliquidState(ctx, hlRT); err != nil {
			return trade.LiveExecReceipt{}, err
		}
	}

	hlRT.mu.Lock()
	floor := uint64(s.now().UnixMilli())
	if hlRT.lastNonce >= floor {
		floor = hlRT.lastNonce + 1
	}
	if hlRT.nextNonce < floor {
		hlRT.nextNonce = floor
	} else {
		hlRT.nextNonce++
	}
	levNonce := hlRT.nextNonce
	orderNonce := levNonce + 1
	hlRT.nextNonce = orderNonce
	markets := hlRT.markets
	policy := hlRT.policy
	signerBackend := hlRT.signer
	client := hlRT.client
	hlRT.mu.Unlock()

	cappedProfile, previewMaxOrder := s.stage4MainnetCapped()
	previewMainnetCapped := cappedProfile && policy.Network == "mainnet"
	if !previewMainnetCapped {
		previewMaxOrder = 0
	}
	preview, _, err := hyperliquid.PreviewOrderForProfile(markets, policy, draft, levNonce, orderNonce, now, previewMainnetCapped, previewMaxOrder)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}

	signCtx, cancelSign := context.WithTimeout(ctx, 5*time.Second)
	signed, err := signerBackend.SignOrder(signCtx, preview.Intent, policy)
	cancelSign()
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}

	subCtx, cancelSub := context.WithTimeout(ctx, 5*time.Second)
	res, subErr := client.SubmitSignedOrder(subCtx, preview.Intent, signed, policy.VaultAddress)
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
	return trade.LiveExecReceipt{
		VenueOrderID: strconv.FormatUint(res.OrderID, 10),
		FilledPrice:  filledPx,
		Immediate:    res.State == "filled",
	}, nil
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
	prog, err := fasedscript.Compile(rec.Source)
	if err != nil {
		return "", "", "", err
	}
	res, err := prog.Eval(candles, nil)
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
	var resp decision.EvaluateResponse
	if decSvc, dErr := s.decisionService(); dErr == nil && decSvc != nil {
		resp, dErr = decSvc.Evaluate(ctx, req)
		if dErr != nil {
			resp, _ = decision.EvaluateFallback(req, s.now())
		}
	} else {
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
