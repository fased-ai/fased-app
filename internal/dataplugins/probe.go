package dataplugins

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

func (s *Catalog) TestDataPlugin(ctx context.Context, id string) (DataPluginView, error) {
	if s == nil {
		return DataPluginView{}, errors.New("workspace store unavailable")
	}
	cleanID := strings.TrimSpace(id)
	s.mu.Lock()
	doc, err := s.loadDataPluginsLocked()
	if err != nil {
		s.mu.Unlock()
		return DataPluginView{}, err
	}
	idx := -1
	var rec Record
	for i := range doc.Plugins {
		if doc.Plugins[i].ID == cleanID {
			idx = i
			rec = doc.Plugins[i]
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return DataPluginView{}, os.ErrNotExist
	}
	apiKey, _ := s.Unseal(rec.ID, "apiKey", rec.SealedAPIKey)
	s.mu.Unlock()

	start := time.Now()
	nowSec := s.Now().UTC().Unix()
	status := "ready"
	probeErr := ""

	if s.Fixture() {
		rec.LastCheckedAt = nowSec
		rec.LastStatus = "ready"
		rec.LastLatencyMs = 4
		rec.LastError = ""
	} else if rec.Endpoint != "" {
		probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		transport := s.Transport(rec.AllowLocalhost)
		client := &http.Client{
			Transport: transport,
			Timeout:   8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("redirects blocked")
			},
		}
		var req *http.Request
		var reqErr error
		if rec.Category == PluginCatRPCs {
			ep := rec.Endpoint
			if parsed, pErr := url.Parse(ep); pErr == nil && apiKey != "" {
				if IsTrustedHeliusHost(parsed) && !parsed.Query().Has("api-key") {
					q := parsed.Query()
					q.Set("api-key", apiKey)
					parsed.RawQuery = q.Encode()
					ep = parsed.String()
				} else if IsTrustedAlchemyHost(parsed) && !strings.Contains(parsed.Path, "/v2/") {
					parsed.Path = "/v2/" + apiKey
					ep = parsed.String()
				}
			}
			body := `{"jsonrpc":"2.0","id":1,"method":"getHealth"}`
			if rec.Kind == "evm" {
				body = `{"jsonrpc":"2.0","id":1,"method":"eth_blockNumber","params":[]}`
			}
			req, reqErr = http.NewRequestWithContext(probeCtx, http.MethodPost, ep, strings.NewReader(body))
			if reqErr == nil {
				req.Header.Set("Content-Type", "application/json")
			}
		} else {
			ep := rec.Endpoint
			var extraHeaders map[string]string
			if apiKey != "" {
				if parsed, pErr := url.Parse(ep); pErr == nil {
					host := strings.ToLower(parsed.Hostname())
					pathEmpty := parsed.Path == "" || parsed.Path == "/"
					switch rec.ID {
					case "birdeye":
						if host == "public-api.birdeye.so" {
							if pathEmpty {
								parsed.Path = "/defi/price"
								parsed.RawQuery = "address=So11111111111111111111111111111111111111112"
								ep = parsed.String()
							}
							extraHeaders = map[string]string{
								"X-API-KEY": apiKey,
								"x-chain":   "solana",
							}
						}
					case "coingecko_pro":
						if host == "pro-api.coingecko.com" {
							if pathEmpty {
								parsed.Path = "/api/v3/ping"
								ep = parsed.String()
							}
							extraHeaders = map[string]string{
								"x-cg-pro-api-key": apiKey,
							}
						}
					case "mobula":
						if host == "api.mobula.io" {
							if pathEmpty {
								parsed.Path = "/api/1/market/data"
								parsed.RawQuery = "blockchain=solana&asset=So11111111111111111111111111111111111111112"
								ep = parsed.String()
							}
							extraHeaders = map[string]string{
								"Authorization": apiKey,
							}
						}
					case "goplus":
						if host == "api.gopluslabs.io" {
							if pathEmpty {
								parsed.Path = "/api/v1/solana/token_security"
								parsed.RawQuery = "contract_addresses=So11111111111111111111111111111111111111112"
								ep = parsed.String()
							}
							extraHeaders = map[string]string{
								"Authorization": apiKey,
							}
						}
					case "finnhub":
						if host == "finnhub.io" {
							if pathEmpty {
								parsed.Path = "/api/v1/calendar/economic"
								ep = parsed.String()
							}
							extraHeaders = map[string]string{
								"X-Finnhub-Token": apiKey,
							}
						}
					case "tradingeconomics":
						if host == "api.tradingeconomics.com" {
							if pathEmpty {
								parsed.Path = "/calendar"
								parsed.RawQuery = "c=" + url.QueryEscape(apiKey)
								ep = parsed.String()
							}
						}
					case "cryptopanic":
						if host == "cryptopanic.com" {
							if pathEmpty {
								parsed.Path = "/api/v1/posts/"
								parsed.RawQuery = "auth_token=" + url.QueryEscape(apiKey) + "&public=true"
								ep = parsed.String()
							}
						}
					case "marketaux":
						if host == "api.marketaux.com" {
							if pathEmpty {
								parsed.Path = "/v1/news/all"
								parsed.RawQuery = "language=en&limit=1&api_token=" + url.QueryEscape(apiKey)
								ep = parsed.String()
							}
						}
					case "fmp":
						if host == "financialmodelingprep.com" {
							if pathEmpty {
								parsed.Path = "/stable/news/general-latest"
								parsed.RawQuery = "limit=1&apikey=" + url.QueryEscape(apiKey)
								ep = parsed.String()
							}
						}
					case "twelvedata":
						if host == "api.twelvedata.com" {
							if pathEmpty {
								parsed.Path = "/quote"
								parsed.RawQuery = "symbol=AAPL&apikey=" + url.QueryEscape(apiKey)
								ep = parsed.String()
							}
						}
					case "massive":
						if host == "api.massive.com" {
							if pathEmpty {
								parsed.Path = "/v2/reference/news"
								parsed.RawQuery = "limit=1"
								ep = parsed.String()
							}
							extraHeaders = map[string]string{
								"Authorization": "Bearer " + apiKey,
							}
						}
					}
				}
			}
			if parsed, pErr := url.Parse(ep); pErr == nil && (parsed.Path == "" || parsed.Path == "/") {
				host := strings.ToLower(parsed.Hostname())
				switch rec.ID {
				case "rugcheck":
					if host == "api.rugcheck.xyz" {
						parsed.Path = "/v1/tokens/So11111111111111111111111111111111111111112/report/summary"
						ep = parsed.String()
					}
				case "solana":
					if host == "api.geckoterminal.com" {
						parsed.Path = "/api/v2/networks/solana/trending_pools"
						ep = parsed.String()
					}
				case "geckoterminal_dex":
					if host == "api.geckoterminal.com" {
						parsed.Path = "/api/v2/networks/base/trending_pools"
						ep = parsed.String()
					}
				case "cftc_cot":
					if host == "publicreporting.cftc.gov" {
						parsed.Path = "/resource/gpe5-46if.json"
						parsed.RawQuery = "$limit=1"
						ep = parsed.String()
					}
				case "us_treasury":
					if host == "home.treasury.gov" {
						yr := s.Now().UTC().Format("2006")
						parsed.Path = "/resource-center/data-chart-center/interest-rates/daily-treasury-rates.csv/" + yr + "/all"
						parsed.RawQuery = "type=daily_treasury_yield_curve&field_tdr_date_value=" + yr + "&page&_format=csv"
						ep = parsed.String()
					}
				case "defillama":
					if host == "api.llama.fi" {
						parsed.Path = "/overview/dexs"
						parsed.RawQuery = "excludeTotalDataChart=true&excludeTotalDataChartBreakdown=true"
						ep = parsed.String()
					}
				case "etf_flows":
					if host == "farside.co.uk" {
						parsed.Path = "/btc/"
						ep = parsed.String()
					}
				case "btc_onchain":
					if host == "mempool.space" {
						parsed.Path = "/api/v1/fees/recommended"
						ep = parsed.String()
					}
				case "fred":
					if host == "fred.stlouisfed.org" {
						parsed.Path = "/graph/fredgraph.csv"
						parsed.RawQuery = "id=DGS10"
						ep = parsed.String()
					}
				case "sec_edgar":
					if host == "data.sec.gov" {
						parsed.Path = "/submissions/CIK0000320193.json"
						ep = parsed.String()
						if extraHeaders == nil {
							extraHeaders = map[string]string{}
						}
						extraHeaders["User-Agent"] = "FasedApp/1.0 (contact@fased.ai)"
					}
				}
			}
			req, reqErr = http.NewRequestWithContext(probeCtx, http.MethodGet, ep, nil)
			if reqErr == nil {
				req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; FasedApp/1.0)")
				for hk, hv := range extraHeaders {
					req.Header.Set(hk, hv)
				}
			}
		}
		if reqErr != nil {
			status = "error"
			probeErr = "invalid plugin endpoint"
		} else {
			resp, doErr := client.Do(req)
			if doErr != nil {
				status = "error"
				probeErr = "connection probe failed"
			} else {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				if resp.StatusCode >= 500 || resp.StatusCode == 401 || resp.StatusCode == 403 {
					status = "error"
					probeErr = "HTTP " + http.StatusText(resp.StatusCode)
				}
			}
		}
		rec.LastCheckedAt = nowSec
		rec.LastStatus = status
		rec.LastLatencyMs = time.Since(start).Milliseconds()
		rec.LastError = probeErr
	}

	s.mu.Lock()
	doc, err = s.editLocked()
	if err == nil {
		for i := range doc.Plugins {
			if doc.Plugins[i].ID == cleanID {
				doc.Plugins[i].LastCheckedAt = rec.LastCheckedAt
				doc.Plugins[i].LastStatus = rec.LastStatus
				doc.Plugins[i].LastLatencyMs = rec.LastLatencyMs
				doc.Plugins[i].LastError = rec.LastError
				_ = s.saveDataPluginsLocked(doc)
				rec = doc.Plugins[i]
				break
			}
		}
	}
	s.mu.Unlock()
	return toDataPluginView(rec), nil
}
