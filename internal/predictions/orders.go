package predictions

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"time"
)

var ErrRuleVeto = errors.New("polymarket skeptic resolution-rule audit veto")

func orderSide(req OrderRequest) (string, string, error) {
	outcome := strings.ToUpper(strings.TrimSpace(req.Outcome))
	if outcome != "YES" && outcome != "NO" {
		return "", "", errors.New("outcome must be YES or NO")
	}
	side := strings.ToLower(strings.TrimSpace(req.Side))
	if side == "" {
		side = "buy"
	}
	if side != "buy" && side != "sell" {
		return "", "", errors.New("side must be buy or sell")
	}
	if req.NotionalUSD <= 0 || req.NotionalUSD > 250000 || math.IsNaN(req.NotionalUSD) || math.IsInf(req.NotionalUSD, 0) {
		return "", "", errors.New("notionalUsd must be positive and no greater than 250,000")
	}

	return outcome, side, nil
}

func orderPrice(req OrderRequest, book MarketBook, outcome, side string) (float64, string, error) {
	id := strings.TrimSpace(req.MarketID)
	canonical := strings.TrimPrefix(strings.TrimPrefix(id, "poly-"), "poly_")
	if book.MarketID == "" || id != "" && id != book.MarketID && canonical != book.MarketID || strings.TrimSpace(req.Slug) != "" && strings.TrimSpace(req.Slug) != book.Slug {
		return 0, "", errors.New("prediction market does not match requested identity")
	}
	if !isAllDigits(book.YesTokenID) || !isAllDigits(book.NoTokenID) || strings.TrimLeft(book.YesTokenID, "0") == "" || strings.TrimLeft(book.NoTokenID, "0") == "" || strings.TrimLeft(book.YesTokenID, "0") == strings.TrimLeft(book.NoTokenID, "0") {
		return 0, "", errors.New("distinct binary outcome tokens required")
	}
	limitPx := req.LimitPrice
	if limitPx <= 0 {
		if outcome == "YES" {
			if side == "buy" {
				limitPx = book.YesBestAsk
			} else {
				limitPx = book.YesBestBid
			}
		} else {
			if side == "buy" {
				limitPx = book.NoBestAsk
			} else {
				limitPx = book.NoBestBid
			}
		}
	}
	if limitPx <= 0 || limitPx >= 1 || math.IsNaN(limitPx) || math.IsInf(limitPx, 0) {
		return 0, "", fmt.Errorf("limitPrice %.4f outside (0,1)", limitPx)
	}

	tokenID := book.YesTokenID
	if outcome == "NO" {
		tokenID = book.NoTokenID
	}

	return limitPx, tokenID, nil
}

// PrepareOrder evaluates the same outcome, book and rules for Paper and live.
// A rejected order is returned for display only. Live settlement is never inferred.
func (c *PolymarketClient) PrepareOrder(ctx context.Context, req OrderRequest, now time.Time) (OrderRecord, MarketBook, error) {
	mode := strings.ToLower(strings.TrimSpace(req.ExecutionMode))
	if mode == "" {
		mode = "paper"
	}
	if mode != "live" && mode != "paper" {
		return OrderRecord{}, MarketBook{}, fmt.Errorf("unsupported executionMode %q (want paper or live)", req.ExecutionMode)
	}
	outcome, side, err := orderSide(req)
	if err != nil {
		return OrderRecord{}, MarketBook{}, err
	}
	paperOutcome := ""
	if mode == "paper" {
		paperOutcome = outcome
	}
	book, err := c.fetchMarketBook(ctx, req.MarketID, req.Slug, paperOutcome)
	if err != nil {
		return OrderRecord{}, MarketBook{}, err
	}
	audit, veto := auditOrder(req, book, now)
	question := strings.TrimSpace(book.Question)
	if question == "" {
		question = req.Question
	}
	rec := OrderRecord{ConditionID: book.ConditionID, MarketID: book.MarketID, Slug: book.Slug, Question: question, Outcome: outcome, Side: side, ExecutionMode: mode, Status: "rejected", NotionalUSD: req.NotionalUSD, RuleAudit: audit, CreatedAt: now.Unix()}
	if veto != nil {
		return rec, book, veto
	}
	rec.LimitPrice, rec.TokenID, err = orderPrice(req, book, outcome, side)
	if err != nil {
		return OrderRecord{}, book, err
	}
	rec.Network = strings.ToLower(strings.TrimSpace(req.Network))
	if rec.Network == "" {
		rec.Network = "polygon"
	}
	rec.NotionalUSD = req.NotionalUSD
	if book.Version == "v1" || book.Version == "v2" {
		usd, shares, e := polygonAmounts(req.NotionalUSD, rec.LimitPrice, book)
		if e != nil {
			return rec, book, e
		}
		rec.NotionalUSD = float64(usd) / 1e6
		rec.Shares = float64(shares) / 1e6
		if book.Fees != nil {
			rec.FeeEstimateUSD = book.Fees.Estimate(rec.Shares, rec.LimitPrice)
		}
	}
	rec.StoryID, rec.ClusterKey, rec.TaskID = strings.TrimSpace(req.StoryID), strings.TrimSpace(req.ClusterKey), strings.TrimSpace(req.TaskID)
	rec.Status = "prepared"
	if mode == "paper" {
		if err := rec.fillPaper(book); err != nil {
			rec.Status = "rejected"
			return rec, book, err
		}
	}
	return rec, book, nil
}

// Paper is fill-or-kill. A short book never creates an order or a resting
// remainder. Record the actual cost separately from the submitted limit.
func (r *OrderRecord) fillPaper(book MarketBook) error {
	bids, asks := book.YesBids, book.YesAsks
	if r.Outcome == "NO" {
		bids, asks = book.NoBids, book.NoAsks
	}
	levels := asks
	if r.Side == "sell" {
		levels = bids
	}
	if book.Fixture {
		_, shares, err := polygonAmounts(r.NotionalUSD, r.LimitPrice, book)
		if err != nil {
			return err
		}
		r.Shares = float64(shares) / 1e6
		book.Fees = &MarketFees{TakerOnly: true}
	}
	remaining := math.Round(r.Shares * 100)
	var micros, fee float64
	for _, l := range levels {
		if r.Side == "buy" && l.Price > r.LimitPrice || r.Side == "sell" && l.Price < r.LimitPrice {
			break
		}
		// Compare in shares before rounding down. E.g. 0.29 * 100 is just below 29.
		lots := math.Round(l.Size * 100)
		if lots/100 > l.Size {
			lots--
		}
		lots = math.Min(remaining, lots)
		if lots == 0 {
			continue
		}
		micros += lots * math.Round(l.Price*1e4)
		fee += book.Fees.Estimate(lots/100, l.Price)
		remaining -= lots
		if remaining == 0 {
			r.NotionalUSD = micros / 1e6
			r.FillPrice = r.NotionalUSD / r.Shares
			r.FeeUSD = math.Round(fee*1e5) / 1e5
			r.Status = "filled_paper"
			return nil
		}
	}
	return errors.New("insufficient Polymarket depth at the requested limit")
}

// CancelOrder never holds the store lock during credential reads or venue I/O.
func (s *Store) CancelOrder(ctx context.Context, id string, c *PolymarketClient, authorize func(string) (context.Context, error), load func(string, uint64) (*L2Credentials, error)) (OrderRecord, error) {
	rec, found, err := s.GetOrder(ctx, id)
	if err != nil {
		return OrderRecord{}, err
	}
	if !found {
		return OrderRecord{}, fmt.Errorf("polymarket order %q not found", strings.TrimSpace(id))
	}
	if rec.ID != strings.TrimSpace(id) {
		return OrderRecord{}, errors.New("prediction order identity mismatch")
	}
	if rec.ExecutionMode == "live" {
		wallet := strings.TrimSpace(rec.WalletID)
		if wallet == "" || wallet != rec.WalletID || authorize == nil {
			return OrderRecord{}, errors.New("live cancellation requires a bound wallet and authorization")
		}
		ctx, err = authorize(wallet)
		if err != nil {
			return OrderRecord{}, err
		}
		if ctx == nil {
			return OrderRecord{}, errors.New("missing cancellation authorization")
		}
	}
	if rec.Status == "cancelled" || rec.Status == "cancel_pending" || rec.Status == "partially_filled_cancelled" {
		return rec, nil
	}
	switch rec.ExecutionMode {
	case "paper":
		return OrderRecord{}, errors.New("a filled Paper order cannot be cancelled")
	case "live":
		if rec.Status != "submitted_live" || strings.TrimSpace(rec.Network) == "" || strings.TrimSpace(rec.VenueOrderID) == "" || strings.TrimSpace(rec.SignerAddress) == "" {
			return OrderRecord{}, errors.New("live cancellation requires a submitted order with a bound wallet, network, signer and venue ID")
		}
		_, chain, err := NetworkChainID(rec.Network)
		if err != nil {
			return OrderRecord{}, err
		}
		credentials, err := load(rec.WalletID, chain)
		if err != nil {
			return OrderRecord{}, err
		}
		var creds L2Credentials
		if credentials != nil {
			creds = *credentials
			if creds.ChainID != chain || !strings.EqualFold(creds.Address, rec.SignerAddress) {
				return OrderRecord{}, errors.New("prediction credentials do not match order")
			}
		} else if !c.fixtureMode {
			return OrderRecord{}, ErrL2CredentialsRequired
		}
		// Only the caller that durably claimed cancellation may dispatch.
		// A lost reply leaves the order pending until an authoritative sync.
		pending, err := s.TransitionOrder(ctx, rec, "cancel_pending", rec.MatchedShares)
		if err != nil {
			return OrderRecord{}, err
		}
		if err = c.CancelOrder(ctx, creds, rec.VenueOrderID); err != nil {
			return pending, fmt.Errorf("cancellation pending verification: %w", err)
		}
		return pending, nil
	default:
		return OrderRecord{}, errors.New("unknown prediction execution mode")
	}
}

func NetworkChainID(network string) (string, uint64, error) {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "", "polygon", "mainnet":
		return "polygon", PolygonMainnetChainID, nil
	case "amoy", "testnet":
		return "amoy", PolygonAmoyChainID, nil
	default:
		return "", 0, fmt.Errorf("unsupported polymarket network %q (want polygon or amoy)", network)
	}
}

func auditOrder(req OrderRequest, book MarketBook, now time.Time) (RuleAuditResult, error) {
	audit := AuditResolutionRules(book, RuleAuditOptions{MaxSpreadPct: req.MaxSpreadPct, AllowSubjective: req.AllowSubjective}, now)
	if !audit.Passed {
		return audit, fmt.Errorf("%w: %s", ErrRuleVeto, audit.Summary)
	}
	return audit, nil
}

// RecheckLive uses the reviewed snapshot only. Never fetch from the venue under a reservation.
func (c *PolymarketClient) RecheckLive(req OrderRequest, book MarketBook, now time.Time) (RuleAuditResult, error) {
	audit, err := auditOrder(req, book, now)
	if err != nil {
		return audit, err
	}
	c.mu.RLock()
	entry, ok := c.cache[strings.TrimSpace(req.MarketID)+"|"+strings.TrimSpace(req.Slug)]
	c.mu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) || !reflect.DeepEqual(entry.book, book) {
		const msg = "market snapshot changed or expired, review again"
		return RuleAuditResult{Verdict: "veto", Code: "stale_review", Summary: msg, AuditedAt: now.Unix()}, fmt.Errorf("%w: %s", ErrRuleVeto, msg)
	}
	return audit, nil
}
