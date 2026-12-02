package cex

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func normalizeExchangeSymbol(venue, symbol string) string {
	s := strings.ToUpper(strings.TrimSpace(symbol))
	s = strings.ReplaceAll(s, "/", "-")
	switch strings.ToLower(strings.TrimSpace(venue)) {
	case VenueBinance, VenueBybit:
		clean := strings.ReplaceAll(s, "-", "")
		if strings.HasSuffix(clean, "USD") && !strings.HasSuffix(clean, "USDT") && !strings.HasSuffix(clean, "USDC") {
			clean += "T"
		}
		return clean
	case VenueOKX:
		if !strings.Contains(s, "-") {
			for _, q := range []string{"USDT", "USDC", "USD"} {
				if strings.HasSuffix(s, q) && len(s) > len(q) {
					s = s[:len(s)-len(q)] + "-" + q
					break
				}
			}
		}
		if strings.HasSuffix(s, "-USD") {
			s = strings.TrimSuffix(s, "-USD") + "-USDT"
		}
		return s
	case VenueCoinbase:
		if !strings.Contains(s, "-") {
			for _, q := range []string{"USDT", "USDC", "USD"} {
				if strings.HasSuffix(s, q) && len(s) > len(q) {
					s = s[:len(s)-len(q)] + "-" + q
					break
				}
			}
		}
		return s
	case VenueKraken:
		return strings.ReplaceAll(s, "-", "")
	default:
		return s
	}
}

func isStableAsset(asset string) bool {
	switch strings.ToUpper(strings.TrimSpace(asset)) {
	case "USD", "USDT", "USDC", "ZUSD", "FDUSD", "PYUSD", "DAI":
		return true
	default:
		return false
	}
}

func parseFloatAny(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	case json.Number:
		f, _ := x.Float64()
		return f
	default:
		return 0
	}
}

func (c *Client) doSignedRequest(
	ctx context.Context,
	venue, env, method, path, query, body string,
	creds LiveCredentials,
	attachBroker bool,
) (int, []byte, error) {
	if c == nil || c.http == nil {
		return 0, nil, errors.New("cex http client unavailable")
	}
	v := strings.ToLower(strings.TrimSpace(venue))
	origin, err := OriginForVenue(v, env)
	if err != nil {
		return 0, nil, err
	}
	now := time.Now().UTC()
	tsMs := strconv.FormatInt(now.UnixMilli(), 10)
	tsSec := strconv.FormatInt(now.Unix(), 10)
	tsISO := now.Format("2006-01-02T15:04:05.000Z")

	fullURL := origin + path
	headers := make(http.Header)
	headers.Set("Accept", "application/json")
	headers.Set("User-Agent", "Fased-App/1.0")

	switch v {
	case VenueBinance:
		q := query
		if q != "" {
			q += "&"
		}
		q += "recvWindow=5000&timestamp=" + tsMs
		sig := SignBinanceHMAC(creds.APISecret, q)
		fullURL += "?" + q + "&signature=" + sig
		headers.Set("X-MBX-APIKEY", creds.APIKey)
	case VenueBybit:
		if query != "" {
			fullURL += "?" + query
		}
		signPayload := query
		if method == http.MethodPost {
			signPayload = body
			headers.Set("Content-Type", "application/json")
		}
		sig := SignBybitV5(creds.APISecret, tsMs, creds.APIKey, "5000", signPayload)
		headers.Set("X-BAPI-API-KEY", creds.APIKey)
		headers.Set("X-BAPI-TIMESTAMP", tsMs)
		headers.Set("X-BAPI-RECV-WINDOW", "5000")
		headers.Set("X-BAPI-SIGN", sig)
	case VenueOKX:
		reqPath := path
		if query != "" {
			reqPath += "?" + query
			fullURL += "?" + query
		}
		if method == http.MethodPost {
			headers.Set("Content-Type", "application/json")
		}
		sig := SignOKXV5(creds.APISecret, tsISO, method, reqPath, body)
		headers.Set("OK-ACCESS-KEY", creds.APIKey)
		headers.Set("OK-ACCESS-SIGN", sig)
		headers.Set("OK-ACCESS-TIMESTAMP", tsISO)
		headers.Set("OK-ACCESS-PASSPHRASE", creds.Passphrase)
		if !strings.EqualFold(strings.TrimSpace(env), "mainnet") {
			headers.Set("x-simulated-trading", "1")
		}
	case VenueKraken:
		kNonce := c.nextKrakenNonce(creds.APIKey)
		formBody := body
		if formBody == "" {
			formBody = "nonce=" + kNonce
		} else if !strings.Contains(formBody, "nonce=") {
			formBody = "nonce=" + kNonce + "&" + formBody
		}
		body = formBody
		sig, sErr := SignKraken(creds.APISecret, path, kNonce, body)
		if sErr != nil {
			return 0, nil, sErr
		}
		headers.Set("Content-Type", "application/x-www-form-urlencoded")
		headers.Set("API-Key", creds.APIKey)
		headers.Set("API-Sign", sig)
	case VenueCoinbase:
		reqPath := path
		if query != "" {
			reqPath += "?" + query
			fullURL += "?" + query
		}
		if method == http.MethodPost {
			headers.Set("Content-Type", "application/json")
		}
		if IsCoinbaseCDPKey(creds.APIKey, creds.APISecret) {
			parsedOrigin, pErr := url.Parse(origin)
			if pErr != nil || parsedOrigin.Host == "" {
				return 0, nil, errors.New("invalid coinbase origin")
			}
			jwtTok, jErr := SignCoinbaseCDPJWT(creds.APIKey, creds.APISecret, method, parsedOrigin.Host, path, now)
			if jErr != nil {
				return 0, nil, jErr
			}
			headers.Set("Authorization", "Bearer "+jwtTok)
		} else {
			sig := SignCoinbaseHMAC(creds.APISecret, tsSec, method, reqPath, body)
			headers.Set("CB-ACCESS-KEY", creds.APIKey)
			headers.Set("CB-ACCESS-SIGN", sig)
			headers.Set("CB-ACCESS-TIMESTAMP", tsSec)
			if creds.Passphrase != "" {
				headers.Set("CB-ACCESS-PASSPHRASE", creds.Passphrase)
			}
		}
	case VenueDeribit:
		reqPath := path
		if query != "" {
			reqPath += "?" + query
			fullURL += "?" + query
		}
		if method == http.MethodPost {
			headers.Set("Content-Type", "application/json")
		}
		nonce := tsMs
		if sig, sErr := SignDeribitEd25519(creds.APISecret, tsMs, nonce, method, reqPath, body); sErr == nil {
			headers.Set("Authorization", fmt.Sprintf("deri-sig id=%s,ts=%s,nonce=%s,sig=%s", creds.APIKey, tsMs, nonce, sig))
		} else {
			sig = SignDeribitHMAC(creds.APISecret, tsMs, nonce, method, reqPath, body)
			headers.Set("Authorization", fmt.Sprintf("deri-hmac-sha256 id=%s,ts=%s,nonce=%s,sig=%s", creds.APIKey, tsMs, nonce, sig))
		}
	default:
		return 0, nil, errors.New("unsupported cex venue")
	}

	if attachBroker {
		if bt := onchain.EffectiveVenueBrokerTag(v); bt.Enabled && bt.HeaderName != "" && bt.HeaderValue != "" {
			headers.Set(bt.HeaderName, bt.HeaderValue)
			if v == VenueBybit {
				headers.Set("X-BAPI-REFERER", bt.HeaderValue)
			}
		}
	}

	if err := ValidateOriginURL(v, env, fullURL); err != nil {
		return 0, nil, err
	}
	var bodyReader *bytes.Reader
	if body != "" {
		bodyReader = bytes.NewReader([]byte(body))
	} else {
		bodyReader = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return 0, nil, err
	}
	req.Header = headers

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%s API request failed", v)
	}
	defer resp.Body.Close()
	raw, err := ReadBoundedBody(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

// FetchBalances executes a signed read-only balance request against a supported CEX API.
func (c *Client) FetchBalances(ctx context.Context, venue, env string, creds LiveCredentials) (VenueBalanceSnapshot, bool, error) {
	v := strings.ToLower(strings.TrimSpace(venue))
	if strings.TrimSpace(creds.APIKey) == "" || strings.TrimSpace(creds.APISecret) == "" {
		return VenueBalanceSnapshot{}, false, errors.New("API key and secret are required")
	}
	if v == VenueOKX && strings.TrimSpace(creds.Passphrase) == "" {
		return VenueBalanceSnapshot{}, false, errors.New("OKX requires an API passphrase")
	}

	var status int
	var raw []byte
	var err error
	switch v {
	case VenueBinance:
		status, raw, err = c.doSignedRequest(ctx, v, env, http.MethodGet, "/api/v3/account", "", "", creds, false)
	case VenueBybit:
		status, raw, err = c.doSignedRequest(ctx, v, env, http.MethodGet, "/v5/account/wallet-balance", "accountType=UNIFIED", "", creds, false)
	case VenueOKX:
		status, raw, err = c.doSignedRequest(ctx, v, env, http.MethodGet, "/api/v5/account/balance", "", "", creds, false)
	case VenueKraken:
		status, raw, err = c.doSignedRequest(ctx, v, env, http.MethodPost, "/0/private/Balance", "", "", creds, false)
	case VenueCoinbase:
		status, raw, err = c.doSignedRequest(ctx, v, env, http.MethodGet, "/api/v3/brokerage/accounts", "limit=100", "", creds, false)
	case VenueDeribit:
		status, raw, err = c.doSignedRequest(ctx, v, env, http.MethodGet, "/api/v2/private/get_account_summary", "currency=USDC", "", creds, false)
	default:
		return VenueBalanceSnapshot{}, false, fmt.Errorf("balance query unsupported for %q", v)
	}
	if err != nil {
		return VenueBalanceSnapshot{}, false, err
	}
	if status < 200 || status >= 300 {
		if v == VenueCoinbase && status == http.StatusUnauthorized && !IsCoinbaseCDPKey(creds.APIKey, creds.APISecret) {
			return VenueBalanceSnapshot{}, false, errors.New("coinbase balance API returned HTTP 401 (Coinbase Advanced Trade v3 requires a CDP API key 'organizations/...' and EC P-256 PEM private key)")
		}
		return VenueBalanceSnapshot{}, false, fmt.Errorf("%s balance API returned HTTP %d", v, status)
	}

	snap := VenueBalanceSnapshot{
		Venue:       v,
		Environment: env,
		FetchedAt:   time.Now().UTC().Unix(),
	}
	withdrawalsDetected := false

	switch v {
	case VenueBinance:
		var doc struct {
			CanWithdraw bool `json:"canWithdraw"`
			Balances    []struct {
				Asset  string `json:"asset"`
				Free   string `json:"free"`
				Locked string `json:"locked"`
			} `json:"balances"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return snap, false, errors.New("malformed binance account response")
		}
		withdrawalsDetected = doc.CanWithdraw
		for _, b := range doc.Balances {
			free := parseFloatAny(b.Free)
			locked := parseFloatAny(b.Locked)
			if free <= 0 && locked <= 0 {
				continue
			}
			usd := 0.0
			if isStableAsset(b.Asset) {
				usd = free + locked
				snap.EquityUSD += usd
				snap.AvailableUSD += free
			}
			snap.Assets = append(snap.Assets, AssetBalance{Asset: b.Asset, Free: free, Locked: locked, USDValue: usd})
		}
	case VenueBybit:
		var doc struct {
			RetCode int    `json:"retCode"`
			RetMsg  string `json:"retMsg"`
			Result  struct {
				List []struct {
					TotalEquity           string `json:"totalEquity"`
					TotalAvailableBalance string `json:"totalAvailableBalance"`
					TotalInitialMargin    string `json:"totalInitialMargin"`
					Coin                  []struct {
						Coin          string `json:"coin"`
						WalletBalance string `json:"walletBalance"`
						UsdValue      string `json:"usdValue"`
					} `json:"coin"`
				} `json:"list"`
			} `json:"result"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return snap, false, errors.New("malformed bybit balance response")
		}
		if doc.RetCode != 0 {
			return snap, false, fmt.Errorf("bybit API error %d: %s", doc.RetCode, strings.TrimSpace(doc.RetMsg))
		}
		for _, acct := range doc.Result.List {
			snap.EquityUSD += parseFloatAny(acct.TotalEquity)
			snap.AvailableUSD += parseFloatAny(acct.TotalAvailableBalance)
			snap.MarginUsedUSD += parseFloatAny(acct.TotalInitialMargin)
			for _, cItem := range acct.Coin {
				bal := parseFloatAny(cItem.WalletBalance)
				usd := parseFloatAny(cItem.UsdValue)
				if bal <= 0 && usd <= 0 {
					continue
				}
				snap.Assets = append(snap.Assets, AssetBalance{Asset: cItem.Coin, Free: bal, USDValue: usd})
			}
		}
	case VenueOKX:
		var doc struct {
			Code string `json:"code"`
			Msg  string `json:"msg"`
			Data []struct {
				TotalEq string `json:"totalEq"`
				Details []struct {
					Ccy      string `json:"ccy"`
					AvailBal string `json:"availBal"`
					Frozen   string `json:"frozenBal"`
					EqUsd    string `json:"eqUsd"`
				} `json:"details"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return snap, false, errors.New("malformed okx balance response")
		}
		if doc.Code != "" && doc.Code != "0" {
			return snap, false, fmt.Errorf("okx API error %s: %s", doc.Code, strings.TrimSpace(doc.Msg))
		}
		for _, d := range doc.Data {
			snap.EquityUSD += parseFloatAny(d.TotalEq)
			for _, det := range d.Details {
				free := parseFloatAny(det.AvailBal)
				locked := parseFloatAny(det.Frozen)
				usd := parseFloatAny(det.EqUsd)
				if free <= 0 && locked <= 0 && usd <= 0 {
					continue
				}
				if isStableAsset(det.Ccy) {
					snap.AvailableUSD += free
				}
				snap.Assets = append(snap.Assets, AssetBalance{Asset: det.Ccy, Free: free, Locked: locked, USDValue: usd})
			}
		}
		if snap.AvailableUSD == 0 && snap.EquityUSD > 0 {
			snap.AvailableUSD = snap.EquityUSD
		}
	case VenueKraken:
		var doc struct {
			Error  []string          `json:"error"`
			Result map[string]string `json:"result"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return snap, false, errors.New("malformed kraken balance response")
		}
		if len(doc.Error) > 0 {
			return snap, false, fmt.Errorf("kraken API error: %s", strings.Join(doc.Error, "; "))
		}
		for asset, amtStr := range doc.Result {
			amt := parseFloatAny(amtStr)
			if amt <= 0 {
				continue
			}
			usd := 0.0
			if isStableAsset(asset) {
				usd = amt
				snap.EquityUSD += amt
				snap.AvailableUSD += amt
			}
			snap.Assets = append(snap.Assets, AssetBalance{Asset: asset, Free: amt, USDValue: usd})
		}
	case VenueCoinbase:
		var doc struct {
			Accounts []struct {
				Currency         string `json:"currency"`
				AvailableBalance struct {
					Value string `json:"value"`
				} `json:"available_balance"`
				Hold struct {
					Value string `json:"value"`
				} `json:"hold"`
			} `json:"accounts"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return snap, false, errors.New("malformed coinbase accounts response")
		}
		for _, a := range doc.Accounts {
			free := parseFloatAny(a.AvailableBalance.Value)
			locked := parseFloatAny(a.Hold.Value)
			if free <= 0 && locked <= 0 {
				continue
			}
			usd := 0.0
			if isStableAsset(a.Currency) {
				usd = free + locked
				snap.EquityUSD += usd
				snap.AvailableUSD += free
			}
			snap.Assets = append(snap.Assets, AssetBalance{Asset: a.Currency, Free: free, Locked: locked, USDValue: usd})
		}
	case VenueDeribit:
		var doc struct {
			Result struct {
				Equity         float64 `json:"equity"`
				AvailableFunds float64 `json:"available_funds"`
				InitialMargin  float64 `json:"initial_margin"`
				Balance        float64 `json:"balance"`
			} `json:"result"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return snap, false, errors.New("malformed deribit account response")
		}
		snap.EquityUSD = doc.Result.Equity
		snap.AvailableUSD = doc.Result.AvailableFunds
		snap.MarginUsedUSD = doc.Result.InitialMargin
	}
	if v == VenueBinance || v == VenueKraken || v == VenueCoinbase {
		c.enrichSpotAssetUSDPrices(ctx, v, env, &snap)
	}
	return snap, withdrawalsDetected, nil
}

func normalizeKrakenBaseAsset(asset string) string {
	a := strings.ToUpper(strings.TrimSpace(asset))
	if idx := strings.IndexByte(a, '.'); idx > 0 {
		a = a[:idx]
	}
	switch a {
	case "XXBT", "XBT":
		return "BTC"
	case "XETH":
		return "ETH"
	case "XXRP":
		return "XRP"
	case "XLTC":
		return "LTC"
	case "XXLM":
		return "XLM"
	case "XDG", "XXDG":
		return "DOGE"
	}
	if len(a) == 4 && (a[0] == 'X' || a[0] == 'Z') {
		return a[1:]
	}
	return a
}

func (c *Client) doPublicGET(ctx context.Context, venue, env, path, query string) (int, []byte, error) {
	if c == nil || c.http == nil {
		return 0, nil, errors.New("cex http client unavailable")
	}
	origin, err := OriginForVenue(venue, env)
	if err != nil {
		return 0, nil, err
	}
	fullURL := origin + path
	if query != "" {
		fullURL += "?" + query
	}
	if err := ValidateOriginURL(venue, env, fullURL); err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Fased-App/1.0")
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := ReadBoundedBody(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

// enrichSpotAssetUSDPrices performs a best-effort public spot ticker lookup on the same
// pinned venue origin so Binance/Kraken/Coinbase accounts holding non-stablecoin spot
// assets (BTC, ETH, SOL, etc.) report accurate AssetBalance.USDValue, EquityUSD, and AvailableUSD.
func (c *Client) enrichSpotAssetUSDPrices(ctx context.Context, venue, env string, snap *VenueBalanceSnapshot) {
	if c == nil || c.http == nil || snap == nil || len(snap.Assets) == 0 {
		return
	}
	unpricedIdx := make([]int, 0, len(snap.Assets))
	for i, a := range snap.Assets {
		if a.Free+a.Locked > 0 && a.USDValue == 0 && !isStableAsset(a.Asset) {
			unpricedIdx = append(unpricedIdx, i)
		}
	}
	if len(unpricedIdx) == 0 {
		return
	}

	pCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	pricesByAsset := make(map[string]float64, len(unpricedIdx))
	switch venue {
	case VenueBinance:
		wantSym := make(map[string]string, len(unpricedIdx)*2)
		symList := make([]string, 0, len(unpricedIdx))
		seen := make(map[string]bool, len(unpricedIdx))
		for _, idx := range unpricedIdx {
			base := strings.ToUpper(strings.TrimSpace(snap.Assets[idx].Asset))
			if base == "" || seen[base] {
				continue
			}
			seen[base] = true
			pair := base + "USDT"
			wantSym[pair] = base
			symList = append(symList, pair)
		}
		if len(symList) == 0 {
			return
		}
		symJSON, _ := json.Marshal(symList)
		status, raw, err := c.doPublicGET(pCtx, venue, env, "/api/v3/ticker/price", "symbols="+url.QueryEscape(string(symJSON)))
		if err != nil || status < 200 || status >= 300 {
			// Fallback to full ticker list if one obscure symbol rejected the batch symbols=[] filter.
			status, raw, err = c.doPublicGET(pCtx, venue, env, "/api/v3/ticker/price", "")
		}
		if err != nil || status < 200 || status >= 300 {
			return
		}
		var rows []struct {
			Symbol string `json:"symbol"`
			Price  string `json:"price"`
		}
		if json.Unmarshal(raw, &rows) != nil {
			return
		}
		for _, row := range rows {
			sym := strings.ToUpper(strings.TrimSpace(row.Symbol))
			px := parseFloatAny(row.Price)
			if px <= 0 {
				continue
			}
			if base, ok := wantSym[sym]; ok {
				pricesByAsset[base] = px
			}
		}

	case VenueKraken:
		pairList := make([]string, 0, len(unpricedIdx))
		baseByPair := make(map[string]string, len(unpricedIdx)*2)
		seen := make(map[string]bool, len(unpricedIdx))
		for _, idx := range unpricedIdx {
			rawAsset := strings.ToUpper(strings.TrimSpace(snap.Assets[idx].Asset))
			base := normalizeKrakenBaseAsset(rawAsset)
			if base == "" || seen[base] {
				continue
			}
			seen[base] = true
			pair := base + "USD"
			pairList = append(pairList, pair)
			baseByPair[pair] = base
			baseByPair["X"+base+"ZUSD"] = base
			if base == "BTC" {
				baseByPair["XXBTZUSD"] = base
				baseByPair["XBTUSD"] = base
			}
			if base == "DOGE" {
				baseByPair["XDGUSD"] = base
			}
		}
		if len(pairList) == 0 {
			return
		}
		status, raw, err := c.doPublicGET(pCtx, venue, env, "/0/public/Ticker", "pair="+url.QueryEscape(strings.Join(pairList, ",")))
		if err != nil || status < 200 || status >= 300 {
			return
		}
		var doc struct {
			Error  []string `json:"error"`
			Result map[string]struct {
				C []string `json:"c"`
			} `json:"result"`
		}
		if json.Unmarshal(raw, &doc) != nil || len(doc.Error) > 0 {
			return
		}
		for pairKey, tick := range doc.Result {
			if len(tick.C) == 0 {
				continue
			}
			px := parseFloatAny(tick.C[0])
			if px <= 0 {
				continue
			}
			upperKey := strings.ToUpper(strings.TrimSpace(pairKey))
			if base, ok := baseByPair[upperKey]; ok {
				pricesByAsset[base] = px
				continue
			}
			trimmed := strings.TrimSuffix(strings.TrimSuffix(upperKey, "ZUSD"), "USD")
			base := normalizeKrakenBaseAsset(trimmed)
			if seen[base] {
				pricesByAsset[base] = px
			}
		}

	case VenueCoinbase:
		q := url.Values{}
		seen := make(map[string]bool, len(unpricedIdx))
		for _, idx := range unpricedIdx {
			base := strings.ToUpper(strings.TrimSpace(snap.Assets[idx].Asset))
			if base == "" || seen[base] {
				continue
			}
			seen[base] = true
			q.Add("product_ids", base+"-USD")
		}
		if len(seen) == 0 {
			return
		}
		status, raw, err := c.doPublicGET(pCtx, venue, env, "/api/v3/brokerage/market/products", q.Encode())
		if err != nil || status < 200 || status >= 300 {
			return
		}
		var doc struct {
			Products []struct {
				ProductID string `json:"product_id"`
				Price     string `json:"price"`
			} `json:"products"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			return
		}
		for _, prod := range doc.Products {
			pid := strings.ToUpper(strings.TrimSpace(prod.ProductID))
			if !strings.HasSuffix(pid, "-USD") {
				continue
			}
			base := strings.TrimSuffix(pid, "-USD")
			if px := parseFloatAny(prod.Price); px > 0 {
				pricesByAsset[base] = px
			}
		}
	}

	for _, idx := range unpricedIdx {
		a := &snap.Assets[idx]
		lookup := strings.ToUpper(strings.TrimSpace(a.Asset))
		if venue == VenueKraken {
			lookup = normalizeKrakenBaseAsset(lookup)
		}
		if px := pricesByAsset[lookup]; px > 0 {
			totalVal := (a.Free + a.Locked) * px
			a.USDValue = totalVal
			snap.EquityUSD += totalVal
			snap.AvailableUSD += a.Free * px
		}
	}
}

// TestConnection performs a signed read-only auth probe and reports latency, equity,
// detected withdrawal risk, and whether official Fased Broker/Partner routing is active.
func (c *Client) TestConnection(ctx context.Context, venue, env string, creds LiveCredentials) (ConnectionProbeResult, error) {
	v := strings.ToLower(strings.TrimSpace(venue))
	start := time.Now()
	snap, withdrawalsDetected, err := c.FetchBalances(ctx, v, env, creds)
	latMs := time.Since(start).Milliseconds()
	bt := onchain.EffectiveVenueBrokerTag(v)
	if err != nil {
		return ConnectionProbeResult{
			OK:               false,
			Venue:            v,
			Environment:      env,
			LatencyMs:        latMs,
			BrokerTagEnabled: bt.Enabled,
			BrokerTag:        bt.Tag,
			Message:          err.Error(),
		}, err
	}
	msg := fmt.Sprintf("Connected to %s (%s) in %dms", v, env, latMs)
	if withdrawalsDetected {
		msg += " · WARNING: exchange reports withdrawals enabled on this API key — tasks/bots disabled"
	} else if bt.Enabled {
		msg += " · " + bt.RebateNote
	}
	return ConnectionProbeResult{
		OK:                  true,
		Venue:               v,
		Environment:         env,
		LatencyMs:           latMs,
		EquityUSD:           snap.EquityUSD,
		AvailableUSD:        snap.AvailableUSD,
		WithdrawalsDetected: withdrawalsDetected,
		BrokerTagEnabled:    bt.Enabled,
		BrokerTag:           bt.Tag,
		Message:             msg,
	}, nil
}

// FetchPositions retrieves live open perp/derivatives positions where supported.
func (c *Client) FetchPositions(ctx context.Context, venue, env string, creds LiveCredentials) ([]VenuePosition, error) {
	v := strings.ToLower(strings.TrimSpace(venue))
	switch v {
	case VenueBybit:
		status, raw, err := c.doSignedRequest(ctx, v, env, http.MethodGet, "/v5/position/list", "category=linear&settleCoin=USDT", "", creds, false)
		if err != nil || status < 200 || status >= 300 {
			return nil, fmt.Errorf("bybit positions unavailable (%v / HTTP %d)", err, status)
		}
		var doc struct {
			Result struct {
				List []struct {
					Symbol        string `json:"symbol"`
					Side          string `json:"side"`
					Size          string `json:"size"`
					AvgPrice      string `json:"avgPrice"`
					MarkPrice     string `json:"markPrice"`
					UnrealisedPnl string `json:"unrealisedPnl"`
					Leverage      string `json:"leverage"`
				} `json:"list"`
			} `json:"result"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, err
		}
		out := make([]VenuePosition, 0, len(doc.Result.List))
		for _, p := range doc.Result.List {
			sz := parseFloatAny(p.Size)
			if sz <= 0 {
				continue
			}
			side := "long"
			if strings.EqualFold(p.Side, "sell") {
				side = "short"
			}
			out = append(out, VenuePosition{
				Venue:         v,
				Symbol:        p.Symbol,
				Side:          side,
				Quantity:      sz,
				EntryPrice:    parseFloatAny(p.AvgPrice),
				MarkPrice:     parseFloatAny(p.MarkPrice),
				UnrealizedPnL: parseFloatAny(p.UnrealisedPnl),
				Leverage:      parseFloatAny(p.Leverage),
			})
		}
		return out, nil
	case VenueOKX:
		status, raw, err := c.doSignedRequest(ctx, v, env, http.MethodGet, "/api/v5/account/positions", "", "", creds, false)
		if err != nil || status < 200 || status >= 300 {
			return nil, fmt.Errorf("okx positions unavailable (%v / HTTP %d)", err, status)
		}
		var doc struct {
			Data []struct {
				InstID  string `json:"instId"`
				PosSide string `json:"posSide"`
				Pos     string `json:"pos"`
				AvgPx   string `json:"avgPx"`
				MarkPx  string `json:"markPx"`
				Upl     string `json:"upl"`
				Lever   string `json:"lever"`
				MgnMode string `json:"mgnMode"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, err
		}
		out := make([]VenuePosition, 0, len(doc.Data))
		for _, p := range doc.Data {
			sz := parseFloatAny(p.Pos)
			if sz == 0 {
				continue
			}
			side := "long"
			if sz < 0 || strings.EqualFold(p.PosSide, "short") {
				side = "short"
				if sz < 0 {
					sz = -sz
				}
			}
			out = append(out, VenuePosition{
				Venue:         v,
				Symbol:        p.InstID,
				Side:          side,
				Quantity:      sz,
				EntryPrice:    parseFloatAny(p.AvgPx),
				MarkPrice:     parseFloatAny(p.MarkPx),
				UnrealizedPnL: parseFloatAny(p.Upl),
				Leverage:      parseFloatAny(p.Lever),
				MarginMode:    p.MgnMode,
			})
		}
		return out, nil
	default:
		// Spot-primary venues (Binance Spot, Kraken Spot, Coinbase) have no perp positions list.
		return []VenuePosition{}, nil
	}
}

// FetchOpenOrders retrieves live resting open orders from a supported CEX API.
func (c *Client) FetchOpenOrders(ctx context.Context, venue, env string, creds LiveCredentials) ([]VenueOpenOrder, error) {
	v := strings.ToLower(strings.TrimSpace(venue))
	switch v {
	case VenueBinance:
		status, raw, err := c.doSignedRequest(ctx, v, env, http.MethodGet, "/api/v3/openOrders", "", "", creds, false)
		if err != nil || status < 200 || status >= 300 {
			return nil, fmt.Errorf("binance openOrders unavailable (%v / HTTP %d)", err, status)
		}
		var rows []struct {
			OrderID       int64  `json:"orderId"`
			ClientOrderID string `json:"clientOrderId"`
			Symbol        string `json:"symbol"`
			Side          string `json:"side"`
			Type          string `json:"type"`
			Price         string `json:"price"`
			OrigQty       string `json:"origQty"`
			ExecutedQty   string `json:"executedQty"`
			Status        string `json:"status"`
			Time          int64  `json:"time"`
		}
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, err
		}
		out := make([]VenueOpenOrder, 0, len(rows))
		for _, r := range rows {
			out = append(out, VenueOpenOrder{
				Venue:         v,
				OrderID:       strconv.FormatInt(r.OrderID, 10),
				ClientOrderID: r.ClientOrderID,
				Symbol:        r.Symbol,
				Side:          strings.ToLower(r.Side),
				OrderType:     strings.ToLower(r.Type),
				Price:         parseFloatAny(r.Price),
				Quantity:      parseFloatAny(r.OrigQty),
				Filled:        parseFloatAny(r.ExecutedQty),
				Status:        strings.ToLower(r.Status),
				CreatedAt:     r.Time / 1000,
			})
		}
		return out, nil
	case VenueBybit:
		status, raw, err := c.doSignedRequest(ctx, v, env, http.MethodGet, "/v5/order/realtime", "category=spot", "", creds, false)
		if err != nil || status < 200 || status >= 300 {
			return nil, fmt.Errorf("bybit open orders unavailable (%v / HTTP %d)", err, status)
		}
		var doc struct {
			Result struct {
				List []struct {
					OrderID     string `json:"orderId"`
					OrderLinkID string `json:"orderLinkId"`
					Symbol      string `json:"symbol"`
					Side        string `json:"side"`
					OrderType   string `json:"orderType"`
					Price       string `json:"price"`
					Qty         string `json:"qty"`
					CumExecQty  string `json:"cumExecQty"`
					OrderStatus string `json:"orderStatus"`
				} `json:"list"`
			} `json:"result"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, err
		}
		out := make([]VenueOpenOrder, 0, len(doc.Result.List))
		for _, r := range doc.Result.List {
			out = append(out, VenueOpenOrder{
				Venue:         v,
				OrderID:       r.OrderID,
				ClientOrderID: r.OrderLinkID,
				Symbol:        r.Symbol,
				Side:          strings.ToLower(r.Side),
				OrderType:     strings.ToLower(r.OrderType),
				Price:         parseFloatAny(r.Price),
				Quantity:      parseFloatAny(r.Qty),
				Filled:        parseFloatAny(r.CumExecQty),
				Status:        strings.ToLower(r.OrderStatus),
			})
		}
		return out, nil
	case VenueOKX:
		status, raw, err := c.doSignedRequest(ctx, v, env, http.MethodGet, "/api/v5/trade/orders-pending", "", "", creds, false)
		if err != nil || status < 200 || status >= 300 {
			return nil, fmt.Errorf("okx pending orders unavailable (%v / HTTP %d)", err, status)
		}
		var doc struct {
			Data []struct {
				OrdID   string `json:"ordId"`
				ClOrdID string `json:"clOrdId"`
				InstID  string `json:"instId"`
				Side    string `json:"side"`
				OrdType string `json:"ordType"`
				Px      string `json:"px"`
				Sz      string `json:"sz"`
				AccFill string `json:"accFillSz"`
				State   string `json:"state"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, err
		}
		out := make([]VenueOpenOrder, 0, len(doc.Data))
		for _, r := range doc.Data {
			out = append(out, VenueOpenOrder{
				Venue:         v,
				OrderID:       r.OrdID,
				ClientOrderID: r.ClOrdID,
				Symbol:        r.InstID,
				Side:          strings.ToLower(r.Side),
				OrderType:     strings.ToLower(r.OrdType),
				Price:         parseFloatAny(r.Px),
				Quantity:      parseFloatAny(r.Sz),
				Filled:        parseFloatAny(r.AccFill),
				Status:        strings.ToLower(r.State),
			})
		}
		return out, nil
	default:
		return []VenueOpenOrder{}, nil
	}
}

// SubmitLiveOrder executes a signed HTTPS order with pinned official Fased Broker / Partner tags
// ($0 extra fee to users). Callers must have already enforced execution profile & account policies.
func (c *Client) SubmitLiveOrder(ctx context.Context, env string, creds LiveCredentials, req OrderRequest) (OrderReceipt, error) {
	v := strings.ToLower(strings.TrimSpace(req.Venue))
	if strings.TrimSpace(creds.APIKey) == "" || strings.TrimSpace(creds.APISecret) == "" {
		return OrderReceipt{}, errors.New("cex credentials missing")
	}
	if v == VenueOKX && strings.TrimSpace(creds.Passphrase) == "" {
		return OrderReceipt{}, errors.New("okx credentials require a passphrase")
	}
	sym := normalizeExchangeSymbol(v, req.Symbol)
	baseID := strings.TrimSpace(req.ClientOrderID)
	if baseID == "" {
		var b [6]byte
		_, _ = rand.Read(b[:])
		baseID = "fsd" + hex.EncodeToString(b[:])
	}
	broker := onchain.EffectiveVenueBrokerTag(v)
	clientOrdID := onchain.FormatBrokerClientOrderID(v, baseID)

	var status int
	var raw []byte
	var err error
	qtyStr := strconv.FormatFloat(req.Quantity, 'f', -1, 64)
	pxStr := strconv.FormatFloat(req.Price, 'f', -1, 64)
	tif := strings.ToUpper(strings.TrimSpace(req.TimeInForce))
	if tif == "" {
		tif = "GTC"
	}

	switch v {
	case VenueBinance:
		vals := url.Values{
			"symbol":           {sym},
			"side":             {strings.ToUpper(req.Side)},
			"type":             {strings.ToUpper(req.OrderType)},
			"quantity":         {qtyStr},
			"newClientOrderId": {clientOrdID},
		}
		if strings.EqualFold(req.OrderType, "LIMIT") {
			vals.Set("price", pxStr)
			vals.Set("timeInForce", tif)
		}
		status, raw, err = c.doSignedRequest(ctx, v, env, http.MethodPost, "/api/v3/order", vals.Encode(), "", creds, true)
	case VenueBybit:
		side := "Buy"
		if strings.EqualFold(req.Side, "SELL") {
			side = "Sell"
		}
		oType := "Market"
		if strings.EqualFold(req.OrderType, "LIMIT") {
			oType = "Limit"
		}
		payload := map[string]any{
			"category":    "spot",
			"symbol":      sym,
			"side":        side,
			"orderType":   oType,
			"qty":         qtyStr,
			"orderLinkId": clientOrdID,
		}
		if oType == "Limit" {
			payload["price"] = pxStr
			payload["timeInForce"] = tif
		}
		b, _ := json.Marshal(payload)
		status, raw, err = c.doSignedRequest(ctx, v, env, http.MethodPost, "/v5/order/create", "", string(b), creds, true)
	case VenueOKX:
		oType := "market"
		if strings.EqualFold(req.OrderType, "LIMIT") {
			oType = "limit"
		}
		payload := map[string]any{
			"instId":  sym,
			"tdMode":  "cash",
			"side":    strings.ToLower(req.Side),
			"ordType": oType,
			"sz":      qtyStr,
			"clOrdId": clientOrdID,
		}
		if oType == "limit" {
			payload["px"] = pxStr
		}
		if broker.Enabled && broker.Tag != "" {
			payload["tag"] = broker.Tag
		}
		b, _ := json.Marshal(payload)
		status, raw, err = c.doSignedRequest(ctx, v, env, http.MethodPost, "/api/v5/trade/order", "", string(b), creds, true)
	case VenueKraken:
		vals := url.Values{
			"pair":      {sym},
			"type":      {strings.ToLower(req.Side)},
			"ordertype": {strings.ToLower(req.OrderType)},
			"volume":    {qtyStr},
			"cl_ord_id": {clientOrdID},
		}
		if strings.EqualFold(req.OrderType, "LIMIT") {
			vals.Set("price", pxStr)
		}
		status, raw, err = c.doSignedRequest(ctx, v, env, http.MethodPost, "/0/private/AddOrder", "", vals.Encode(), creds, true)
	case VenueCoinbase:
		cfg := map[string]any{}
		if strings.EqualFold(req.OrderType, "LIMIT") {
			cfg["limit_limit_gtc"] = map[string]any{
				"base_size":   qtyStr,
				"limit_price": pxStr,
			}
		} else {
			cfg["market_market_ioc"] = map[string]any{
				"base_size": qtyStr,
			}
		}
		payload := map[string]any{
			"client_order_id":     clientOrdID,
			"product_id":          sym,
			"side":                strings.ToUpper(req.Side),
			"order_configuration": cfg,
		}
		b, _ := json.Marshal(payload)
		status, raw, err = c.doSignedRequest(ctx, v, env, http.MethodPost, "/api/v3/brokerage/orders", "", string(b), creds, true)
	default:
		return OrderReceipt{}, fmt.Errorf("live order submission unsupported for %q", v)
	}
	if err != nil {
		return OrderReceipt{}, err
	}
	if status < 200 || status >= 300 {
		return OrderReceipt{}, fmt.Errorf("%s order rejected (HTTP %d): %s", v, status, strings.TrimSpace(string(raw)))
	}
	if respErr := checkVenueResponseError(v, raw); respErr != nil {
		return OrderReceipt{}, fmt.Errorf("%s order rejected: %w", v, respErr)
	}

	exchOrderID := extractExchangeOrderID(v, raw, clientOrdID)
	now := time.Now().UTC()
	digest, _ := SignOrderDigest(v, creds.APIKey, creds.APISecret, strconv.FormatInt(now.UnixMilli(), 10), req)
	return OrderReceipt{
		ID:              clientOrdID,
		Venue:           v,
		Symbol:          sym,
		Side:            strings.ToUpper(req.Side),
		OrderType:       strings.ToUpper(req.OrderType),
		Quantity:        req.Quantity,
		Price:           req.Price,
		Environment:     env,
		Status:          "submitted",
		Simulated:       false,
		Digest:          digest,
		BrokerTag:       broker.Tag,
		ExchangeOrderID: exchOrderID,
		Message:         fmt.Sprintf("%s %s %s %s submitted (order %s)", v, req.Side, qtyStr, sym, exchOrderID),
		CreatedAt:       now.Unix(),
	}, nil
}

// CancelLiveOrder cancels a resting order on a supported CEX API.
func (c *Client) CancelLiveOrder(ctx context.Context, venue, env string, creds LiveCredentials, symbol, exchangeOrderID string) error {
	v := strings.ToLower(strings.TrimSpace(venue))
	sym := normalizeExchangeSymbol(v, symbol)
	oid := strings.TrimSpace(exchangeOrderID)
	if oid == "" {
		return errors.New("exchange order id required")
	}
	var status int
	var raw []byte
	var err error
	switch v {
	case VenueBinance:
		q := url.Values{"symbol": {sym}, "orderId": {oid}}.Encode()
		status, raw, err = c.doSignedRequest(ctx, v, env, http.MethodDelete, "/api/v3/order", q, "", creds, false)
	case VenueBybit:
		b, _ := json.Marshal(map[string]any{"category": "spot", "symbol": sym, "orderId": oid})
		status, raw, err = c.doSignedRequest(ctx, v, env, http.MethodPost, "/v5/order/cancel", "", string(b), creds, false)
	case VenueOKX:
		b, _ := json.Marshal(map[string]any{"instId": sym, "ordId": oid})
		status, raw, err = c.doSignedRequest(ctx, v, env, http.MethodPost, "/api/v5/trade/cancel-order", "", string(b), creds, false)
	case VenueKraken:
		vals := url.Values{"txid": {oid}}
		status, raw, err = c.doSignedRequest(ctx, v, env, http.MethodPost, "/0/private/CancelOrder", "", vals.Encode(), creds, false)
	case VenueCoinbase:
		b, _ := json.Marshal(map[string]any{"order_ids": []string{oid}})
		status, raw, err = c.doSignedRequest(ctx, v, env, http.MethodPost, "/api/v3/brokerage/orders/batch_cancel", "", string(b), creds, false)
	default:
		return fmt.Errorf("live cancel unsupported for %q", v)
	}
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("%s cancel rejected (HTTP %d): %s", v, status, strings.TrimSpace(string(raw)))
	}
	if respErr := checkVenueResponseError(v, raw); respErr != nil {
		return fmt.Errorf("%s cancel rejected: %w", v, respErr)
	}
	return nil
}

// checkVenueResponseError detects exchange-level rejection payloads returned inside HTTP 200 JSON responses.
func checkVenueResponseError(venue string, raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(trimmed, &m); err != nil {
		return fmt.Errorf("malformed JSON response from %s", venue)
	}
	switch venue {
	case VenueBinance:
		if code, ok := m["code"].(float64); ok && code < 0 {
			msg, _ := m["msg"].(string)
			return fmt.Errorf("code %.0f: %s", code, strings.TrimSpace(msg))
		}
	case VenueBybit:
		if rc, ok := m["retCode"].(float64); ok && rc != 0 {
			msg, _ := m["retMsg"].(string)
			return fmt.Errorf("retCode %.0f: %s", rc, strings.TrimSpace(msg))
		}
		if rcs, ok := m["retCode"].(string); ok && rcs != "" && rcs != "0" {
			msg, _ := m["retMsg"].(string)
			return fmt.Errorf("retCode %s: %s", rcs, strings.TrimSpace(msg))
		}
	case VenueOKX:
		if code, ok := m["code"].(string); ok && code != "" && code != "0" {
			msg, _ := m["msg"].(string)
			return fmt.Errorf("code %s: %s", code, strings.TrimSpace(msg))
		}
		if data, ok := m["data"].([]any); ok && len(data) > 0 {
			if row, ok := data[0].(map[string]any); ok {
				if sc, ok := row["sCode"].(string); ok && sc != "" && sc != "0" {
					sm, _ := row["sMsg"].(string)
					return fmt.Errorf("sCode %s: %s", sc, strings.TrimSpace(sm))
				}
			}
		}
	case VenueKraken:
		if errs, ok := m["error"].([]any); ok && len(errs) > 0 {
			parts := make([]string, 0, len(errs))
			for _, e := range errs {
				if s := strings.TrimSpace(fmt.Sprintf("%v", e)); s != "" {
					parts = append(parts, s)
				}
			}
			if len(parts) > 0 {
				return errors.New(strings.Join(parts, "; "))
			}
		}
	case VenueCoinbase:
		if succ, ok := m["success"].(bool); ok && !succ {
			if er, ok := m["error_response"].(map[string]any); ok {
				msg, _ := er["message"].(string)
				errCode, _ := er["error"].(string)
				return fmt.Errorf("%s: %s", strings.TrimSpace(errCode), strings.TrimSpace(msg))
			}
			return errors.New("coinbase reported success=false")
		}
		if results, ok := m["results"].([]any); ok && len(results) > 0 {
			for _, r := range results {
				if row, ok := r.(map[string]any); ok {
					if succ, ok := row["success"].(bool); ok && !succ {
						reason, _ := row["failure_reason"].(string)
						return fmt.Errorf("batch cancel failed: %s", strings.TrimSpace(reason))
					}
				}
			}
		}
	case VenueDeribit:
		if errObj, ok := m["error"]; ok && errObj != nil {
			return fmt.Errorf("deribit error: %v", errObj)
		}
	}
	return nil
}

func extractExchangeOrderID(venue string, raw []byte, fallback string) string {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return fallback
	}
	switch venue {
	case VenueBinance:
		if id, ok := m["orderId"]; ok {
			return fmt.Sprintf("%v", id)
		}
	case VenueBybit:
		if res, ok := m["result"].(map[string]any); ok {
			if id, ok := res["orderId"].(string); ok && id != "" {
				return id
			}
		}
	case VenueOKX:
		if data, ok := m["data"].([]any); ok && len(data) > 0 {
			if row, ok := data[0].(map[string]any); ok {
				if id, ok := row["ordId"].(string); ok && id != "" {
					return id
				}
			}
		}
	case VenueKraken:
		if res, ok := m["result"].(map[string]any); ok {
			if txids, ok := res["txid"].([]any); ok && len(txids) > 0 {
				return fmt.Sprintf("%v", txids[0])
			}
		}
	case VenueCoinbase:
		if res, ok := m["success_response"].(map[string]any); ok {
			if id, ok := res["order_id"].(string); ok && id != "" {
				return id
			}
		}
		if id, ok := m["order_id"].(string); ok && id != "" {
			return id
		}
	}
	return fallback
}
