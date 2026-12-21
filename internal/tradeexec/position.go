package tradeexec

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// PositionPlan fixes both legs at review time. The opening leg gets a new
// nonce and a separate review only after the close has been confirmed.
type PositionPlan struct {
	Close, Open OrderTerms
	Fingerprint string
}

func positionPlan(id string, pos tradeaccounts.VenuePosition, req HyperliquidPositionActionRequest, reverse bool) (PositionPlan, error) {
	if !isFinitePos(pos.Quantity) || req.Quantity < 0 || math.IsNaN(req.Quantity) || math.IsInf(req.Quantity, 0) {
		return PositionPlan{}, errors.New("invalid position quantity")
	}
	side := trade.SideSell
	if strings.EqualFold(pos.Side, "short") || strings.EqualFold(pos.Side, "sell") {
		side = trade.SideBuy
	}
	close := OrderTerms{Symbol: pos.Symbol, Side: side, Quantity: pos.Quantity, OrderType: "market", MarginMode: pos.MarginMode, ReduceOnly: true, TimeInForce: "Ioc"}
	open := close
	open.ReduceOnly = false
	open.Leverage = max(1, uint32(pos.Leverage))
	if reverse && req.Quantity > 0 {
		open.Quantity = req.Quantity
	}
	if !reverse && req.Quantity > 0 {
		close.Quantity = min(req.Quantity, pos.Quantity)
	}
	fp := Fingerprint(id, strconv.FormatBool(reverse), strings.ToUpper(pos.Symbol), side, strconv.FormatFloat(close.Quantity, 'f', -1, 64), strconv.FormatFloat(open.Quantity, 'f', -1, 64), strings.ToLower(strings.TrimSpace(req.VaultAddress)), strconv.Itoa(req.SlippageBps), strconv.FormatUint(uint64(open.Leverage), 10), pos.MarginMode)
	return PositionPlan{Close: close, Open: open, Fingerprint: fp}, nil
}

func (s *HyperliquidAdapter) PlanPosition(ctx context.Context, id string, req HyperliquidPositionActionRequest, reverse bool) (PositionPlan, error) {
	rec, pos, err := s.FindOpenVenuePosition(ctx, id, req.Symbol, req.VaultAddress)
	if err != nil {
		return PositionPlan{}, err
	}
	plan, err := positionPlan(id, pos, req, reverse)
	if err != nil {
		return PositionPlan{}, err
	}
	symbol := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(pos.Symbol), "-PERP"), "-perp"), "-USD")
	px := pos.MarkPrice
	if px <= 0 {
		px = pos.EntryPrice
	}
	if !(s.ProviderFixture() && s.Stage4HyperliquidClient(rec.Network) == nil) {
		px = s.ComputeHyperliquidIOCPrice(ctx, rec, symbol, plan.Close.Side == trade.SideBuy, px, req.SlippageBps)
	} else if fm, ok := FixtureHyperliquidMarketSnapshot(rec.Network).LookupMarket(symbol); ok {
		if mp, e := strconv.ParseFloat(fm.MarkPrice, 64); e == nil && mp > 0 {
			px = mp
		}
	}
	if !isFinitePos(px) {
		return PositionPlan{}, errors.New("unable to determine Hyperliquid reference mark price")
	}
	for _, leg := range []*OrderTerms{&plan.Close, &plan.Open} {
		leg.Symbol = symbol
		leg.Price = px
		leg.Leverage = plan.Open.Leverage
		leg.MarginMode = strings.ToLower(strings.TrimSpace(pos.MarginMode))
		leg.VaultAddress = req.VaultAddress
	}
	return plan, nil
}

func (s *LighterAdapter) PlanPosition(ctx context.Context, id string, req HyperliquidPositionActionRequest, reverse bool) (PositionPlan, error) {
	if req.VaultAddress != "" {
		return PositionPlan{}, errLighterVault
	}
	rec, pos, err := s.FindOpenLighterPosition(ctx, id, req.Symbol)
	if err != nil {
		return PositionPlan{}, err
	}
	plan, err := positionPlan(id, pos, req, reverse)
	if err == nil && rec.Policy.MaxLeverage > 0 {
		plan.Open.Leverage = min(plan.Open.Leverage, uint32(rec.Policy.MaxLeverage))
	}
	return plan, err
}

func (s *LighterAdapter) PrepareTWAP(ctx context.Context, sessHash, id string, req TWAPTerms, hasOwner bool) (*LighterAction, error) {
	if req.VaultAddress != "" {
		return nil, errLighterVault
	}
	dur := req.DurationMinutes
	if dur == 0 {
		dur = 30
	}
	return s.PrepareLighterOrderAction(ctx, sessHash, id, OrderTerms{
		Symbol:     req.Symbol,
		Side:       req.Side,
		Quantity:   req.Quantity,
		OrderType:  "twap",
		ReduceOnly: req.ReduceOnly,
		Leverage:   req.Leverage,
		MarginMode: req.MarginMode,
	}, LTPrepKindTwapOrder, hasOwner, dur, nil)
}

func LighterModifyKey(id string, orderIndex int64, req ModifyTerms) string {
	return Fingerprint(id, LTPrepKindModify, strconv.FormatInt(orderIndex, 10),
		lighter.NormalizeLighterSymbol(req.Symbol), strings.ToLower(strings.TrimSpace(req.Side)),
		strconv.FormatFloat(req.Price, 'f', -1, 64), strconv.FormatFloat(req.Size, 'f', -1, 64),
		strconv.FormatFloat(req.TriggerPrice, 'f', -1, 64), strconv.FormatBool(req.TriggerIsMarket),
		strconv.FormatBool(req.ReduceOnly), strconv.FormatUint(uint64(req.Leverage), 10),
		req.TimeInForce, req.TPSL, req.VaultAddress, req.ClientOrderID)
}

func lighterMarginMode(rec tradeaccounts.Record, req HyperliquidLeverageRequest) uint8 {
	modeStr := strings.ToLower(strings.TrimSpace(req.MarginMode))
	if modeStr == "" {
		modeStr = strings.ToLower(strings.TrimSpace(rec.Policy.MarginMode))
	}
	marginMode := venuecrypto.LighterMarginModeIsolated
	if modeStr == "cross" {
		marginMode = venuecrypto.LighterMarginModeCross
	}
	return marginMode
}

func LighterLeverageKey(rec tradeaccounts.Record, req HyperliquidLeverageRequest) string {
	return Fingerprint(rec.ID, LTPrepKindLeverage, lighter.NormalizeLighterSymbol(req.Symbol), strconv.FormatUint(uint64(req.Leverage), 10), strconv.FormatUint(uint64(lighterMarginMode(rec, req)), 10))
}

func (a *LighterAction) IsCross() bool {
	return a.LeverageIntent.MarginMode == venuecrypto.LighterMarginModeCross
}

func (s *HyperliquidAdapter) PreparePosition(ctx context.Context, session, id string, req HyperliquidPositionActionRequest, reverse, owner bool, digest string) (*HyperliquidAction, OrderTerms, error) {
	plan, err := s.PlanPosition(ctx, id, req, reverse)
	if err != nil {
		return nil, OrderTerms{}, err
	}
	prep, ok := s.Reviews.HL(s.Now(), session, id, HLPrepKindClose, req.PrepareID, digest, plan.Fingerprint)
	if ok {
		return prep, plan.Open, nil
	}
	if strings.TrimSpace(req.PrepareID) != "" {
		return nil, OrderTerms{}, errors.New("prepared position missing, expired or changed; prepare again")
	}
	prep, _, err = s.PrepareHLOrderAction(ctx, session, id, plan.Close, HLPrepKindClose, 0, owner, nil)
	if err != nil {
		return nil, OrderTerms{}, err
	}
	prep.RequestFingerprint = plan.Fingerprint
	s.Reviews.KeepHL(s.Now(), prep)
	return prep, plan.Open, nil
}

func (s *LighterAdapter) PreparePosition(ctx context.Context, session, id string, req HyperliquidPositionActionRequest, reverse, owner bool, digest string) (*LighterAction, OrderTerms, error) {
	plan, err := s.PlanPosition(ctx, id, req, reverse)
	if err != nil {
		return nil, OrderTerms{}, err
	}
	prep, ok := s.Reviews.Lighter(s.Now(), session, id, LTPrepKindClose, req.PrepareID, digest, plan.Fingerprint)
	if ok {
		return prep, plan.Open, nil
	}
	if strings.TrimSpace(req.PrepareID) != "" {
		return nil, OrderTerms{}, errors.New("prepared position missing, expired or changed; prepare again")
	}
	prep, err = s.PrepareLighterOrderAction(ctx, session, id, plan.Close, LTPrepKindClose, owner, 0, nil)
	if err != nil {
		return nil, OrderTerms{}, err
	}
	prep.RequestFingerprint = plan.Fingerprint
	s.Reviews.KeepLighter(s.Now(), prep)
	return prep, plan.Open, nil
}
