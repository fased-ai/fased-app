package predictions

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type MarketFees struct {
	Rate      float64 `json:"r"`
	Exponent  int     `json:"e"`
	TakerOnly bool    `json:"to"`
}

func decodeBuilder(code string, out *[32]byte) (int, error) {
	if len(code) != 66 || !strings.HasPrefix(code, "0x") {
		return 0, errors.New("expected bytes32 builder code")
	}
	return hex.Decode(out[:], []byte(code[2:]))
}

// Only CLOB metadata matching both assets can establish a zero-fee market.
func (c *PolymarketClient) marketFees(ctx context.Context, b MarketBook) *MarketFees {
	if b.YesTokenID == "" || b.NoTokenID == "" || b.ConditionID == "" {
		return nil
	}
	var info struct {
		Tokens []struct {
			ID      string `json:"t"`
			Outcome string `json:"o"`
		} `json:"t"`
		Details      json.RawMessage `json:"fd"`
		MakerBaseFee int             `json:"mbf"`
		TakerBaseFee int             `json:"tbf"`
	}
	if c.protocolRead(ctx, "/clob-markets/"+url.PathEscape(b.ConditionID), &info) != nil || len(info.Tokens) != 2 {
		return nil
	}
	ids := map[string]string{}
	for _, t := range info.Tokens {
		ids[strings.ToUpper(t.Outcome)] = t.ID
	}
	if ids["YES"] != b.YesTokenID || ids["NO"] != b.NoTokenID {
		return nil
	}
	if len(info.Details) == 0 {
		// Either legacy flag can indicate a fee, but neither supplies the curve.
		if info.MakerBaseFee != 0 || info.TakerBaseFee != 0 {
			return nil
		}
		return &MarketFees{TakerOnly: true}
	}
	var f MarketFees
	if json.Unmarshal(info.Details, &f) != nil || f.Rate <= 0 || f.Rate > 1 || f.Exponent < 0 || f.Exponent > 8 || !f.TakerOnly {
		return nil
	}
	return &f
}

func (c *PolymarketClient) protocolRead(ctx context.Context, path string, dest any) error {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, c.clobBase+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("CLOB metadata HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil {
		return err
	}
	if len(raw) > 1<<20 {
		return errors.New("CLOB metadata too large")
	}
	return json.Unmarshal(raw, dest)
}

type clobLevel struct {
	Price string `json:"price"`
	Size  string `json:"size"`
}
type clobBook struct {
	Timestamp string      `json:"timestamp"`
	Bids      []clobLevel `json:"bids"`
	Asks      []clobLevel `json:"asks"`
	Asset     string      `json:"asset_id"`
	Market    string      `json:"market"`
	Version   string      `json:"version"`
	Negative  *bool       `json:"neg_risk"`
	Tick      string      `json:"tick_size"`
	Minimum   string      `json:"min_order_size"`
}

// Cross-check the actual selected outcome, not a derived complementary quote.
func (c *PolymarketClient) VerifyOrderBook(ctx context.Context, b MarketBook, id string) error {
	_, err := c.verifiedBook(ctx, b, id)
	return err
}

func (c *PolymarketClient) verifiedBook(ctx context.Context, b MarketBook, id string) (clobBook, error) {
	var v clobBook
	if err := c.protocolRead(ctx, "/book?token_id="+url.QueryEscape(id), &v); err != nil {
		return v, err
	}
	tick, _ := strconv.ParseFloat(v.Tick, 64)
	min, _ := strconv.ParseFloat(v.Minimum, 64)
	if v.Version == "" {
		v.Version = "v1"
	}
	if v.Asset != id || v.Market != "" && !strings.EqualFold(v.Market, b.ConditionID) || v.Version != b.Version || tick != b.TickSize || min != b.MinOrderSize || b.Version == "v1" && (v.Negative == nil || *v.Negative != b.NegRisk) {
		return v, errors.New("Polymarket book changed, refresh the market")
	}
	return v, nil
}

// Integer hundredths of a share times 1/10000 price ticks yield exact micro-pUSD.
func polygonAmounts(usd, price float64, b MarketBook) (uint64, uint64, error) {
	px := math.Round(price * 1e4)
	tick := math.Round(b.TickSize * 1e4)
	if !(usd > 0 && usd < 1<<32) || math.Round(usd*1e6)/1e6 != usd || px/1e4 != price || px < 1 || px >= 10000 || tick < 1 || tick/1e4 != b.TickSize || math.Mod(px, tick) != 0 {
		return 0, 0, errors.New("invalid pUSD precision or price tick")
	}
	lots := uint64(math.Round(usd*1e6)) / uint64(px)
	if lots == 0 || float64(lots)/100 < b.MinOrderSize {
		return 0, 0, errors.New("below minimum order size")
	}
	return lots * uint64(px), lots * 10000, nil
}

func (f MarketFees) Estimate(shares, price float64) float64 {
	return math.Round(shares*f.Rate*math.Pow(price*(1-price), float64(f.Exponent))*1e5) / 1e5
}

// CheckOrder distinguishes collateral spending from standing ERC-1155 authority.
func (r PolygonReadiness) CheckOrder(b MarketBook, rec OrderRecord) error {
	if r.ChainID != 137 || r.WalletID != rec.WalletID {
		return errors.New("wrong Polymarket funding scope")
	}
	allowance, operator := r.AllowanceCTF, r.CTFExchangeApproved
	switch b.Version {
	case "v2":
		allowance, operator = r.PositionAllowance, r.PositionApproved
	case "v1":
		if b.NegRisk {
			allowance = math.Min(r.AllowanceNegRisk, r.AllowanceAdapter)
			operator = r.NegRiskExchangeChecked && r.NegRiskAdapterApproved
		}
	default:
		return errors.New("unknown market protocol")
	}
	if rec.Side == "sell" {
		if !operator {
			return errors.New("position operator not approved")
		}
		return nil
	}
	cost := math.Round((rec.NotionalUSD + rec.FeeEstimateUSD) * 1e6)
	if cost <= 0 || math.Round(allowance*1e6) < cost || math.Round(r.CollateralBalance*1e6) < cost {
		return errors.New("insufficient pUSD balance or allowance including fees")
	}
	return nil
}
