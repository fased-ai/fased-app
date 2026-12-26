package dataplugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

func (r *Record) clearProbeHealth() {
	r.LastCheckedAt, r.LastLatencyMs = 0, 0
	r.LastStatus, r.LastError = "", ""
}

// Catalog edits share immutable sealed values until a credential is replaced.
func (r Record) sameProbeTarget(p Record) bool {
	return r.ID == p.ID && r.Category == p.Category && r.Kind == p.Kind && r.Cluster == p.Cluster &&
		r.Endpoint == p.Endpoint && r.AllowLocalhost == p.AllowLocalhost &&
		r.SealedAPIKey == p.SealedAPIKey && r.SealedAPISecret == p.SealedAPISecret
}

func (s *Catalog) TestDataPlugin(ctx context.Context, id string) (DataPluginView, error) {
	if s == nil {
		return DataPluginView{}, errors.New("workspace store unavailable")
	}
	id = strings.TrimSpace(id)
	s.mu.Lock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil {
		s.mu.Unlock()
		return DataPluginView{}, err
	}
	i := doc.activeIndex(id)
	if i < 0 {
		s.mu.Unlock()
		return DataPluginView{}, os.ErrNotExist
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return DataPluginView{}, err
	}
	tested := doc.Plugins[i]
	if s.probes == nil {
		s.probes = make(map[string]*Record)
	}
	// Only the latest started check may publish, even within the same clock tick.
	s.probes[id] = &tested
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	start := time.Now()
	message := ""
	latency := int64(4)
	if !s.Fixture() {
		var key string
		if tested.SealedAPIKey != nil && !tested.publicHL() {
			key, err = s.Unseal(id, "apiKey", tested.SealedAPIKey)
		}
		if err == nil && ctx.Err() == nil {
			message = s.probe(ctx, tested, key)
			latency = time.Since(start).Milliseconds()
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.probes[id] != &tested {
		return DataPluginView{}, errors.New("provider check superseded")
	}
	delete(s.probes, id)
	if err != nil {
		return DataPluginView{}, errors.New("provider credential unavailable")
	}
	if err := ctx.Err(); err != nil {
		return DataPluginView{}, err
	}
	doc, err = s.editLocked()
	if err != nil {
		return DataPluginView{}, err
	}
	i = doc.activeIndex(id)
	if i < 0 {
		return DataPluginView{}, os.ErrNotExist
	}
	p := &doc.Plugins[i]
	p.LastCheckedAt = s.Now().UTC().Unix()
	p.LastLatencyMs = latency
	p.LastError = message
	p.LastStatus = "ready"
	if message != "" {
		p.LastStatus = "error"
	}
	if err := s.saveDataPluginsLocked(doc); err != nil {
		return DataPluginView{}, err
	}
	return toDataPluginView(*p), nil
}

func (s *Catalog) probe(ctx context.Context, p Record, key string) string {
	req, err := probeRequest(ctx, p, key, s.Now())
	if err != nil {
		return "invalid plugin endpoint"
	}
	client := http.Client{Transport: s.Transport(p.AllowLocalhost), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "connection probe failed"
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "HTTP " + http.StatusText(resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil || !validProbeReply(p, resp.Header.Get("Content-Type"), body) {
		return "invalid provider response"
	}
	return ""
}

func (p Record) publicHL() bool {
	return p.ID == "hyperliquid" && p.BuiltIn && p.Category == PluginCatExchanges
}

func validProbeReply(p Record, contentType string, body []byte) bool {
	sample := bytes.TrimSpace(body)
	if len(sample) == 0 {
		return false
	}
	if p.publicHL() {
		var book struct {
			Coin   string
			Levels [][]struct{ Px string }
		}
		if json.Unmarshal(sample, &book) != nil || book.Coin != "BTC" || len(book.Levels) != 2 {
			return false
		}
		for _, side := range book.Levels {
			if len(side) == 0 {
				return false
			}
			px, err := strconv.ParseFloat(side[0].Px, 64)
			if err != nil || !(px > 0) {
				return false
			}
		}
		return true
	}
	if p.Category == PluginCatRPCs {
		var rpc struct {
			JSONRPC string
			ID      int
			Result  string
			Error   json.RawMessage
		}
		if json.Unmarshal(sample, &rpc) != nil || rpc.JSONRPC != "2.0" || rpc.ID != 1 || len(rpc.Error) > 0 {
			return false
		}
		if p.Kind != "evm" {
			return rpc.Result == "ok"
		}
		hex, ok := strings.CutPrefix(rpc.Result, "0x")
		_, err := strconv.ParseUint(hex, 16, 64)
		return ok && err == nil
	}
	strict := p.ID == "birdeye" || p.ID == "coingecko_pro" || p.ID == "mobula"
	if sample[0] != '{' && sample[0] != '[' {
		switch p.ID {
		case "goplus", "finnhub", "tradingeconomics", "cryptopanic", "marketaux", "fmp", "twelvedata", "massive", "rugcheck", "solana", "geckoterminal_dex", "cftc_cot", "defillama", "btc_onchain", "sec_edgar":
			return false
		}
		return !strict && !strings.Contains(strings.ToLower(contentType), "json")
	}
	// Only large feeds may use a partial JSON sample. Short health replies must be complete.
	if !json.Valid(sample) {
		var payload json.RawMessage
		return !strict && len(body) == 4096 && errors.Is(json.NewDecoder(bytes.NewReader(sample)).Decode(&payload), io.ErrUnexpectedEOF)
	}
	if sample[0] == '[' {
		return !strict
	}
	var result struct {
		Error       json.RawMessage
		Success, OK *bool
		Status      string
		Data        json.RawMessage
		GeckoSays   string `json:"gecko_says"`
	}
	if json.Unmarshal(sample, &result) != nil || result.Status == "error" || result.Error != nil && string(result.Error) != "null" {
		return false
	}
	if result.Success != nil && !*result.Success || result.OK != nil && !*result.OK {
		return false
	}
	if !strict || result.OK != nil {
		return true
	}
	if p.ID == "coingecko_pro" {
		return result.GeckoSays != ""
	}
	return len(result.Data) > 0 && result.Data[0] == '{' && (p.ID != "birdeye" || result.Success != nil)
}

func probeRequest(ctx context.Context, p Record, key string, now time.Time) (*http.Request, error) {
	if p.publicHL() {
		endpoint := strings.TrimRight(p.Endpoint, "/")
		if !strings.HasSuffix(endpoint, "/info") {
			endpoint += "/info"
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(`{"type":"l2Book","coin":"BTC"}`))
		if err != nil || req.URL.Hostname() == "" {
			return nil, errors.New("invalid plugin endpoint")
		}
		req.Header.Set("Content-Type", "application/json")
		return req, nil
	}
	method := http.MethodGet
	var body io.Reader
	if p.Category == PluginCatRPCs {
		method = http.MethodPost
		body = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"getHealth"}`)
		if p.Kind == "evm" {
			body = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"eth_blockNumber","params":[]}`)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, p.Endpoint, body)
	if err != nil || req.URL.Hostname() == "" {
		return nil, errors.New("invalid plugin endpoint")
	}
	u := req.URL
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		if key != "" && IsTrustedHeliusHost(u) && !u.Query().Has("api-key") {
			q := u.Query()
			q.Set("api-key", key)
			u.RawQuery = q.Encode()
		} else if key != "" && IsTrustedAlchemyHost(u) && !strings.Contains(u.Path, "/v2/") {
			u.Path = "/v2/" + key
		}
		return req, nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; FasedApp/1.0)")
	host := strings.ToLower(u.Hostname())
	root := u.Path == "" || u.Path == "/"
	path := func(route, query string) {
		if root {
			u.Path = route
			if query != "" {
				u.RawQuery = query
			}
		}
	}
	const sol = "So11111111111111111111111111111111111111112"
	if key != "" && u.Scheme == "https" {
		token := url.QueryEscape(key)
		switch {
		case p.ID == "birdeye" && host == "public-api.birdeye.so":
			path("/defi/price", "address="+sol)
			req.Header.Set("X-API-KEY", key)
			req.Header.Set("x-chain", "solana")
		case p.ID == "coingecko_pro" && host == "pro-api.coingecko.com":
			path("/api/v3/ping", "")
			req.Header.Set("x-cg-pro-api-key", key)
		case p.ID == "mobula" && host == "api.mobula.io":
			path("/api/1/market/data", "blockchain=solana&asset="+sol)
			req.Header.Set("Authorization", key)
		case p.ID == "goplus" && host == "api.gopluslabs.io":
			path("/api/v1/solana/token_security", "contract_addresses="+sol)
			req.Header.Set("Authorization", key)
		case p.ID == "finnhub" && host == "finnhub.io":
			path("/api/v1/calendar/economic", "")
			req.Header.Set("X-Finnhub-Token", key)
		case p.ID == "tradingeconomics" && host == "api.tradingeconomics.com":
			path("/calendar", "c="+token)
		case p.ID == "cryptopanic" && host == "cryptopanic.com":
			path("/api/v1/posts/", "auth_token="+token+"&public=true")
		case p.ID == "marketaux" && host == "api.marketaux.com":
			path("/v1/news/all", "language=en&limit=1&api_token="+token)
		case p.ID == "fmp" && host == "financialmodelingprep.com":
			path("/stable/news/general-latest", "limit=1&apikey="+token)
		case p.ID == "twelvedata" && host == "api.twelvedata.com":
			path("/quote", "symbol=AAPL&apikey="+token)
		case p.ID == "massive" && host == "api.massive.com":
			path("/v2/reference/news", "limit=1")
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	if root {
		switch {
		case p.ID == "rugcheck" && host == "api.rugcheck.xyz":
			u.Path = "/v1/tokens/" + sol + "/report/summary"
		case p.ID == "solana" && host == "api.geckoterminal.com":
			u.Path = "/api/v2/networks/solana/trending_pools"
		case p.ID == "geckoterminal_dex" && host == "api.geckoterminal.com":
			u.Path = "/api/v2/networks/base/trending_pools"
		case p.ID == "cftc_cot" && host == "publicreporting.cftc.gov":
			path("/resource/gpe5-46if.json", "$limit=1")
		case p.ID == "us_treasury" && host == "home.treasury.gov":
			yr := now.UTC().Format("2006")
			path("/resource-center/data-chart-center/interest-rates/daily-treasury-rates.csv/"+yr+"/all", "type=daily_treasury_yield_curve&field_tdr_date_value="+yr+"&page&_format=csv")
		case p.ID == "defillama" && host == "api.llama.fi":
			path("/overview/dexs", "excludeTotalDataChart=true&excludeTotalDataChartBreakdown=true")
		case p.ID == "etf_flows" && host == "farside.co.uk":
			u.Path = "/btc/"
		case p.ID == "btc_onchain" && host == "mempool.space":
			u.Path = "/api/v1/fees/recommended"
		case p.ID == "fred" && host == "fred.stlouisfed.org":
			path("/graph/fredgraph.csv", "id=DGS10")
		case p.ID == "sec_edgar" && host == "data.sec.gov":
			u.Path = "/submissions/CIK0000320193.json"
			req.Header.Set("User-Agent", "FasedApp/1.0 (contact@fased.ai)")
		}
	}
	return req, nil
}
