package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
)

var osintEVMAddrRe = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)

const (
	osintCacheTTL       = 5 * time.Minute
	heliusWalletAPIBase = "https://api.helius.xyz"
)

type OsintNode struct {
	ID           string   `json:"id"`
	Address      string   `json:"address"`
	Label        string   `json:"label"`
	Tags         []string `json:"tags,omitempty"`
	Category     string   `json:"category"` // center | funder | inflow | outflow | entity | holder | lp | cex | burn
	ClusterID    string   `json:"clusterId,omitempty"`
	VolumeSOL    float64  `json:"volumeSol,omitempty"`
	VolumeUSD    float64  `json:"volumeUsd,omitempty"`
	PctSupply    float64  `json:"pctSupply,omitempty"`
	TxCount      int      `json:"txCount,omitempty"`
	BalanceHuman string   `json:"balanceHuman,omitempty"`
	EntityType   string   `json:"entityType,omitempty"`
	FundedBy     string   `json:"fundedBy,omitempty"`
}

type OsintEdge struct {
	ID        string  `json:"id"`
	Source    string  `json:"source"`
	Target    string  `json:"target"`
	Direction string  `json:"direction"` // in | out | both | cluster
	EdgeType  string  `json:"edgeType"`  // transfer | funding | same_funder | direct_transfer | same_block_bundle
	AmountSOL float64 `json:"amountSol,omitempty"`
	AmountUSD float64 `json:"amountUsd,omitempty"`
	TxCount   int     `json:"txCount,omitempty"`
	Symbol    string  `json:"symbol,omitempty"`
	Label     string  `json:"label,omitempty"`
	SampleSig string  `json:"sampleSig,omitempty"`
}

type OsintActivityItem struct {
	Signature         string  `json:"signature"`
	Timestamp         int64   `json:"timestamp"`
	Kind              string  `json:"kind"` // transfer_in | transfer_out | swap | funding | perp_fill | deposit | withdraw | tx
	Summary           string  `json:"summary"`
	AmountHuman       string  `json:"amountHuman,omitempty"`
	Symbol            string  `json:"symbol,omitempty"`
	Counterparty      string  `json:"counterparty,omitempty"`
	CounterpartyLabel string  `json:"counterpartyLabel,omitempty"`
	FeeSOL            float64 `json:"feeSol,omitempty"`
	Status            string  `json:"status"` // ok | failed
}

type OsintFunderInfo struct {
	Address   string  `json:"address"`
	Label     string  `json:"label,omitempty"`
	Category  string  `json:"category,omitempty"`
	AmountSOL float64 `json:"amountSol,omitempty"`
	Timestamp int64   `json:"timestamp,omitempty"`
	Signature string  `json:"signature,omitempty"`
}

type WalletSleuthRequest struct {
	Address string `json:"address"`
	Chain   string `json:"chain,omitempty"`   // solana | evm | hyperliquid
	Cluster string `json:"cluster,omitempty"` // mainnet-beta | devnet
	Hop     int    `json:"hop,omitempty"`
	Force   bool   `json:"force,omitempty"`
}

type WalletSleuthResponse struct {
	Address       string              `json:"address"`
	Chain         string              `json:"chain"`
	Cluster       string              `json:"cluster,omitempty"`
	Label         string              `json:"label,omitempty"`
	EntityType    string              `json:"entityType,omitempty"`
	BalanceNative string              `json:"balanceNative"`
	BalanceSymbol string              `json:"balanceSymbol"`
	BalanceUSD    float64             `json:"balanceUsd,omitempty"`
	Funder        *OsintFunderInfo    `json:"funder,omitempty"`
	Nodes         []OsintNode         `json:"nodes"`
	Edges         []OsintEdge         `json:"edges"`
	Activities    []OsintActivityItem `json:"activities"`
	TotalInSOL    float64             `json:"totalInSol"`
	TotalOutSOL   float64             `json:"totalOutSol"`
	TxCount       int                 `json:"txCount"`
	CreditsUsed   int64               `json:"creditsUsed"`
	Cached        bool                `json:"cached,omitempty"`
	LimitedByPlan bool                `json:"limitedByPlan,omitempty"`
	Note          string              `json:"note,omitempty"`
	FetchedAt     int64               `json:"fetchedAt"`
}

type TokenClusterGroup struct {
	ID           string   `json:"id"`
	Label        string   `json:"label"`
	ColorIndex   int      `json:"colorIndex"`
	TotalPct     float64  `json:"totalPct"`
	HolderCount  int      `json:"holderCount"`
	Reason       string   `json:"reason"`
	SharedFunder string   `json:"sharedFunder,omitempty"`
	Members      []string `json:"members"`
}

type TokenBubbleMapRequest struct {
	Mint    string `json:"mint"`
	Cluster string `json:"cluster,omitempty"`
	Depth   string `json:"depth,omitempty"` // fast | deep
	Force   bool   `json:"force,omitempty"`
}

type TokenBubbleMapResponse struct {
	Mint                  string              `json:"mint"`
	Cluster               string              `json:"cluster"`
	Symbol                string              `json:"symbol"`
	Name                  string              `json:"name"`
	LogoURI               string              `json:"logoUri,omitempty"`
	Decimals              int                 `json:"decimals"`
	TotalSupplyHuman      string              `json:"totalSupplyHuman"`
	MintAuthorityActive   bool                `json:"mintAuthorityActive"`
	FreezeAuthorityActive bool                `json:"freezeAuthorityActive"`
	Top10Pct              float64             `json:"top10Pct"`
	ConnectedPct          float64             `json:"connectedPct"`
	LargestClusterPct     float64             `json:"largestClusterPct"`
	LPBurnPct             float64             `json:"lpBurnPct"`
	HolderCount           int                 `json:"holderCount"`
	Nodes                 []OsintNode         `json:"nodes"`
	Edges                 []OsintEdge         `json:"edges"`
	Clusters              []TokenClusterGroup `json:"clusters"`
	Depth                 string              `json:"depth"`
	CreditsUsed           int64               `json:"creditsUsed"`
	EstimatedDeepCredits  int64               `json:"estimatedDeepCredits"`
	Cached                bool                `json:"cached,omitempty"`
	LimitedByPlan         bool                `json:"limitedByPlan,omitempty"`
	Note                  string              `json:"note,omitempty"`
	FetchedAt             int64               `json:"fetchedAt"`
}

type OsintDetectResponse struct {
	Address string `json:"address"`
	Kind    string `json:"kind"` // solana_wallet | solana_mint | evm_wallet | unknown
	Cluster string `json:"cluster,omitempty"`
}

var (
	osintCacheMu       sync.Mutex
	osintSleuthCache   = map[string]osintSleuthCacheEnt{}
	osintTokenMapCache = map[string]osintTokenMapCacheEnt{}
)

type osintSleuthCacheEnt struct {
	resp      WalletSleuthResponse
	fetchedAt time.Time
}

type osintTokenMapCacheEnt struct {
	resp      TokenBubbleMapResponse
	fetchedAt time.Time
}

func shortOsintAddr(addr string) string {
	s := strings.TrimSpace(addr)
	if len(s) <= 12 {
		return s
	}
	return s[:4] + "…" + s[len(s)-4:]
}

func isLoopbackOSINTURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return false
	}
	if netguard.IsLoopbackHostname(host) {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

func (s *Store) osintHTTPClient(timeout time.Duration, targetURL string) *http.Client {
	if s != nil && s.marketDataTransport != nil {
		return &http.Client{
			Transport:     s.marketDataTransport,
			Timeout:       timeout,
			CheckRedirect: netguard.RefuseRedirects,
		}
	}
	allowLoopback := !onchain.IsReleaseBuild() && os.Getenv("FASED_ALLOW_LOOPBACK_RPC") == "1" && isLoopbackOSINTURL(targetURL)
	return &http.Client{
		Transport:     getSharedSafeTransport(allowLoopback),
		Timeout:       timeout,
		CheckRedirect: netguard.RefuseRedirects,
	}
}

func osintKnownEntity(addr string) (label, category string) {
	switch strings.TrimSpace(addr) {
	case "5tzFkiKscXHK5ZXCGbXZxdw7gTjjD1mBwuoFbhUvuAi9":
		return "Binance Hot Wallet", "cex"
	case "675kPX9MHTjS2zt1qfr1NYHuzeLXfQM9H24wFSUt1Mp8":
		return "Raydium AMM", "lp"
	case "CAMMCzo5YL8w4VFF8KVHrK22GGUsp5VTaW7grrKgrWqK":
		return "Raydium CLMM", "lp"
	case "whirLbMiicVdio4qvUfM5KAg6Ct8VwpYzGff3uctyCc":
		return "Orca Whirlpool", "lp"
	case "JUP6LkbZbjS1jKKwapdHNy74zcZ3tLUZoi5QNyVTaV4":
		return "Jupiter Aggregator", "entity"
	case "1nc1nerator11111111111111111111111111111111":
		return "Burn / Incinerator", "burn"
	default:
		return "", ""
	}
}

func (s *Store) resolveHeliusKeyAndRPC(cluster string) (rpcURL, heliusAPIKey, resolvedCluster string) {
	c := strings.ToLower(strings.TrimSpace(cluster))
	if c != "devnet" {
		c = "mainnet-beta"
	}
	fallback := custody.OfficialMainnetRPC
	if c == "devnet" {
		fallback = custody.OfficialDevnetRPC
	}
	if raw, _, ok := s.resolveSolanaRPC(c); ok && strings.TrimSpace(raw) != "" {
		rpcURL = strings.TrimSpace(raw)
	} else {
		rpcURL = fallback
	}
	if u, err := url.Parse(rpcURL); err == nil {
		if key := strings.TrimSpace(u.Query().Get("api-key")); key != "" {
			heliusAPIKey = key
		}
	}
	// If requested cluster had no Helius key, check the sibling cluster's plugin
	// for Helius Wallet REST API access; when fallback is an unkeyed public endpoint
	// and a trusted sibling Helius key is present (or non-release loopback test stub),
	// route Solana JSON-RPC through Helius on the target cluster to avoid public 429s.
	if heliusAPIKey == "" || rpcURL == fallback {
		other := "devnet"
		if c == "devnet" {
			other = "mainnet-beta"
		}
		if rawOther, _, ok := s.resolveSolanaRPC(other); ok && strings.TrimSpace(rawOther) != "" {
			uOther, uErr := url.Parse(rawOther)
			if heliusAPIKey == "" && uErr == nil {
				if key := strings.TrimSpace(uOther.Query().Get("api-key")); key != "" {
					heliusAPIKey = key
				}
			}
			if rpcURL == fallback {
				if !onchain.IsReleaseBuild() && os.Getenv("FASED_ALLOW_LOOPBACK_RPC") == "1" && isLoopbackOSINTURL(rawOther) {
					rpcURL = strings.TrimSpace(rawOther)
				} else if heliusAPIKey != "" && uErr == nil && isTrustedHeliusHost(uOther) {
					if c == "devnet" {
						rpcURL = "https://devnet.helius-rpc.com/?api-key=" + url.QueryEscape(heliusAPIKey)
					} else {
						rpcURL = "https://mainnet.helius-rpc.com/?api-key=" + url.QueryEscape(heliusAPIKey)
					}
				}
			}
		}
	}
	return rpcURL, heliusAPIKey, c
}

func (s *Store) callSolanaOSINTRPC(ctx context.Context, rpcURL, method string, params any) (json.RawMessage, error) {
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
		"params":  params,
	})
	timeout := 6 * time.Second
	if isLoopbackOSINTURL(rpcURL) {
		timeout = 3 * time.Second
	}
	client := s.osintHTTPClient(timeout, rpcURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rpcURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("Solana RPC request failed")
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, errors.New("Solana RPC rate limited")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Solana RPC status %d", resp.StatusCode)
	}
	credits := int64(1)
	if strings.EqualFold(method, "getTokenAccounts") {
		credits = 10
	}
	s.recordSolanaRPCUsage(rpcURL, "osint."+method, credits)
	var envelope struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}
	if envelope.Error != nil {
		return nil, errors.New(envelope.Error.Message)
	}
	return envelope.Result, nil
}

func (s *Store) callHeliusWalletJSON(ctx context.Context, heliusKey, method, path string, reqBody any, out any) (int, error) {
	if strings.TrimSpace(heliusKey) == "" {
		return 0, errors.New("Helius API key missing")
	}
	if err := s.checkOSINTQuota(ctx); err != nil {
		return http.StatusTooManyRequests, err
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	fullURL := heliusWalletAPIBase + path + sep + "api-key=" + url.QueryEscape(heliusKey)
	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return 0, err
		}
		bodyReader = bytes.NewReader(b)
	}
	client := s.sharedPublicHTTPClient(10*time.Second, netguard.RefuseRedirects)
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, errors.New("Helius Wallet API request failed")
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		_, _ = s.RecordServiceUsageWithSource(ctx, "helius", "osint", 0, 100)
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				return resp.StatusCode, err
			}
		}
		return http.StatusOK, nil
	}
	return resp.StatusCode, fmt.Errorf("Helius Wallet API returned %d", resp.StatusCode)
}

type heliusParsedTxResp struct {
	Data []heliusParsedTxItem `json:"data"`
}

type heliusParsedTxItem struct {
	Signature    string `json:"signature"`
	ParserStatus string `json:"parserStatus"`
	Parsed       *struct {
		Slot              uint64 `json:"slot"`
		BlockTime         int64  `json:"blockTime"`
		Fee               uint64 `json:"fee"`
		FeePayer          string `json:"feePayer"`
		TransactionStatus string `json:"transactionStatus"`
		NativeTransfers   []struct {
			FromUserAccount string `json:"fromUserAccount"`
			ToUserAccount   string `json:"toUserAccount"`
			Amount          uint64 `json:"amount"`
		} `json:"nativeTransfers"`
		TokenTransfers []struct {
			FromUserAccount string `json:"fromUserAccount"`
			ToUserAccount   string `json:"toUserAccount"`
			RawTokenAmount  string `json:"rawTokenAmount"`
			Decimals        uint8  `json:"decimals"`
			Mint            string `json:"mint"`
		} `json:"tokenTransfers"`
		Summary *struct {
			Type        string `json:"type"`
			Description string `json:"description"`
		} `json:"summary"`
	} `json:"parsed"`
}

func parseHeliusRawTokenAmount(raw string, decimals uint8) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || v <= 0 {
		return 0
	}
	if decimals == 0 {
		return v
	}
	return v / math.Pow10(int(decimals))
}

func shouldFallbackToHeliusWalletTransfers(code int, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if code == http.StatusTooManyRequests || code == http.StatusForbidden || code == http.StatusUnauthorized || code == http.StatusBadRequest {
		return false
	}
	low := strings.ToLower(err.Error())
	if strings.Contains(low, "quota") || strings.Contains(low, "rate limit") || strings.Contains(low, "429") {
		return false
	}
	return code == http.StatusNotFound || code == http.StatusNotImplemented
}

func (s *Store) callHeliusParsedHistory(ctx context.Context, rpcURL, addr string, limit int) ([]heliusParsedTxItem, int, error) {
	u, err := url.Parse(strings.TrimSpace(rpcURL))
	if err != nil {
		return nil, 0, errors.New("invalid Helius RPC URL")
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host != "helius-rpc.com" && !strings.HasSuffix(host, ".helius-rpc.com") {
		return nil, 0, errors.New("not a Helius RPC endpoint")
	}
	apiKey := strings.TrimSpace(u.Query().Get("api-key"))
	if apiKey == "" {
		return nil, 0, errors.New("Helius API key missing")
	}
	if err := s.checkOSINTQuota(ctx); err != nil {
		return nil, 429, err
	}
	if limit <= 0 {
		limit = 40
	}
	endpoint := "https://" + host + "/v1/parsed-events/transaction-history?api-key=" + url.QueryEscape(apiKey)
	bodyBytes, err := json.Marshal(map[string]any{
		"address":        strings.TrimSpace(addr),
		"limit":          limit,
		"sortOrder":      "desc",
		"commitment":     "confirmed",
		"status":         "succeeded",
		"rawTransaction": "none",
	})
	if err != nil {
		return nil, 0, err
	}
	client := s.osintHTTPClient(10*time.Second, endpoint)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, errors.New("Helius Parsed Events request failed")
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("Helius Parsed Events returned %d", resp.StatusCode)
	}
	var parsedResp heliusParsedTxResp
	if err := json.Unmarshal(raw, &parsedResp); err != nil {
		return nil, resp.StatusCode, err
	}
	s.recordSolanaRPCUsage(rpcURL, "osint.parsedHistory", 10)
	return parsedResp.Data, http.StatusOK, nil
}

func (s *Store) checkOSINTQuota(ctx context.Context) error {
	if s.providerFixture {
		return nil
	}
	dec, err := s.CheckServiceQuotaForSource(ctx, "helius", "osint")
	if err == nil && !dec.Allowed && (dec.FailClosed || strings.Contains(strings.ToLower(dec.Reason), "engine")) {
		return errors.New("OSINT RPC quota exceeded: " + dec.Reason)
	}
	return nil
}

type userAddrMeta struct {
	label string
	tags  []string
}

func mergeTagsUnique(base []string, extra ...string) []string {
	seen := make(map[string]struct{}, len(base)+len(extra))
	var out []string
	for _, raw := range append(append([]string(nil), base...), extra...) {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		k := strings.ToLower(clean)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, clean)
	}
	return out
}

func (s *Store) buildUserAddressDirectory(ctx context.Context) map[string]userAddrMeta {
	dir := map[string]userAddrMeta{}
	add := func(addr, label string, tags ...string) {
		k := strings.ToLower(strings.TrimSpace(addr))
		if k == "" {
			return
		}
		cur := dir[k]
		if cur.label == "" && strings.TrimSpace(label) != "" {
			cur.label = strings.TrimSpace(label)
		}
		cur.tags = mergeTagsUnique(cur.tags, tags...)
		dir[k] = cur
	}
	if s == nil {
		return dir
	}
	if svc, err := s.custodyBackend(); err == nil && svc != nil {
		if wallets, wErr := svc.ListWallets(ctx); wErr == nil {
			for _, w := range wallets {
				add(w.PublicKey, w.Name, "Own Wallet")
			}
		}
		if evmWallets, eErr := svc.ListEVMWallets(ctx); eErr == nil {
			for _, w := range evmWallets {
				add(w.Address, w.Name, "Own Wallet")
			}
		}
	}
	if watched, err := s.ListWatchedWallets(ctx); err == nil {
		for _, w := range watched {
			tags := append([]string{"Watched"}, w.Tags...)
			add(w.Address, w.Label, tags...)
		}
	}
	addressBookMu.Lock()
	if contacts, err := s.loadAddressBookLocked(); err == nil {
		for _, c := range contacts {
			tag := "Contact"
			if strings.TrimSpace(c.Category) != "" {
				tag = strings.Title(strings.TrimSpace(c.Category)) //nolint:staticcheck
			}
			add(c.Address, c.Label, tag)
		}
	}
	addressBookMu.Unlock()
	return dir
}

func (s *Store) enrichSleuthWithUserLabels(ctx context.Context, out *WalletSleuthResponse) {
	if out == nil {
		return
	}
	dir := s.buildUserAddressDirectory(ctx)
	if len(dir) == 0 {
		return
	}
	lookup := func(addr string) (userAddrMeta, bool) {
		m, ok := dir[strings.ToLower(strings.TrimSpace(addr))]
		return m, ok
	}
	if m, ok := lookup(out.Address); ok && m.label != "" {
		out.Label = m.label
	}
	if out.Funder != nil {
		if m, ok := lookup(out.Funder.Address); ok && m.label != "" {
			out.Funder.Label = m.label
		}
	}
	for i := range out.Nodes {
		if m, ok := lookup(out.Nodes[i].Address); ok {
			if m.label != "" {
				out.Nodes[i].Label = m.label
			}
			if len(m.tags) > 0 {
				out.Nodes[i].Tags = mergeTagsUnique(out.Nodes[i].Tags, m.tags...)
			}
		}
	}
	for i := range out.Activities {
		if cp := out.Activities[i].Counterparty; cp != "" {
			if m, ok := lookup(cp); ok && m.label != "" {
				out.Activities[i].CounterpartyLabel = m.label
			}
		}
	}
}

func cloneOsintNodes(src []OsintNode) []OsintNode {
	if src == nil {
		return nil
	}
	out := make([]OsintNode, len(src))
	for i, n := range src {
		if len(n.Tags) > 0 {
			n.Tags = append([]string(nil), n.Tags...)
		}
		out[i] = n
	}
	return out
}

func cloneSleuthResponse(src WalletSleuthResponse) WalletSleuthResponse {
	out := src
	if src.Funder != nil {
		fCopy := *src.Funder
		out.Funder = &fCopy
	}
	out.Nodes = cloneOsintNodes(src.Nodes)
	if src.Edges != nil {
		out.Edges = append([]OsintEdge(nil), src.Edges...)
	}
	if src.Activities != nil {
		out.Activities = append([]OsintActivityItem(nil), src.Activities...)
	}
	return out
}

func cloneTokenBubbleMapResponse(src TokenBubbleMapResponse) TokenBubbleMapResponse {
	out := src
	out.Nodes = cloneOsintNodes(src.Nodes)
	if src.Edges != nil {
		out.Edges = append([]OsintEdge(nil), src.Edges...)
	}
	if src.Clusters != nil {
		out.Clusters = make([]TokenClusterGroup, len(src.Clusters))
		for i, c := range src.Clusters {
			if len(c.Members) > 0 {
				c.Members = append([]string(nil), c.Members...)
			}
			out.Clusters[i] = c
		}
	}
	return out
}

func (s *Store) enrichTokenMapWithUserLabels(ctx context.Context, out *TokenBubbleMapResponse) {
	if out == nil {
		return
	}
	dir := s.buildUserAddressDirectory(ctx)
	if len(dir) == 0 {
		return
	}
	if m, ok := dir[strings.ToLower(strings.TrimSpace(out.Mint))]; ok && m.label != "" && out.Name == "" {
		out.Name = m.label
	}
	for i := range out.Nodes {
		if m, ok := dir[strings.ToLower(strings.TrimSpace(out.Nodes[i].Address))]; ok {
			if m.label != "" {
				out.Nodes[i].Label = m.label
			}
			if len(m.tags) > 0 {
				out.Nodes[i].Tags = mergeTagsUnique(out.Nodes[i].Tags, m.tags...)
			}
		}
	}
}

func (s *Store) SleuthWallet(ctx context.Context, req WalletSleuthRequest) (WalletSleuthResponse, error) {
	addr := strings.TrimSpace(req.Address)
	if addr == "" {
		return WalletSleuthResponse{}, errors.New("address is required")
	}
	chain := strings.ToLower(strings.TrimSpace(req.Chain))
	if chain == "" {
		if osintEVMAddrRe.MatchString(addr) {
			chain = "evm"
		} else if _, err := onchain.Key(addr); err == nil {
			chain = "solana"
		} else {
			return WalletSleuthResponse{}, errors.New("invalid wallet address")
		}
	}
	if chain == "solana" {
		if _, err := onchain.Key(addr); err != nil {
			return WalletSleuthResponse{}, errors.New("invalid Solana address")
		}
	} else if chain == "evm" || chain == "hyperliquid" {
		if !osintEVMAddrRe.MatchString(addr) {
			return WalletSleuthResponse{}, errors.New("invalid 0x address")
		}
	} else {
		return WalletSleuthResponse{}, errors.New("chain must be solana, evm, or hyperliquid")
	}

	cluster := strings.ToLower(strings.TrimSpace(req.Cluster))
	if chain == "solana" && cluster != "devnet" {
		cluster = "mainnet-beta"
	}

	cacheKey := fmt.Sprintf("%s:%s:%s:%s:%d", s.dir, chain, cluster, strings.ToLower(addr), req.Hop)
	if chain == "solana" {
		cacheKey = fmt.Sprintf("%s:%s:%s:%s:%d", s.dir, chain, cluster, addr, req.Hop)
	}
	if !req.Force {
		osintCacheMu.Lock()
		ent, ok := osintSleuthCache[cacheKey]
		osintCacheMu.Unlock()
		if ok && time.Since(ent.fetchedAt) < osintCacheTTL {
			out := cloneSleuthResponse(ent.resp)
			out.Cached = true
			s.enrichSleuthWithUserLabels(ctx, &out)
			return out, nil
		}
	}

	if chain == "solana" {
		if err := s.checkOSINTQuota(ctx); err != nil {
			return WalletSleuthResponse{}, err
		}
	}

	var out WalletSleuthResponse
	var err error
	if s.providerFixture {
		out = s.fixtureSleuthWallet(addr, chain, cluster)
	} else {
		switch chain {
		case "hyperliquid":
			out, err = s.liveSleuthHyperliquid(ctx, addr)
		case "evm":
			out, err = s.liveSleuthEVM(ctx, addr)
		default:
			out, err = s.liveSleuthSolana(ctx, addr, cluster)
		}
		if err != nil {
			return WalletSleuthResponse{}, err
		}
	}

	out.FetchedAt = time.Now().UnixMilli()
	osintCacheMu.Lock()
	osintSleuthCache[cacheKey] = osintSleuthCacheEnt{resp: out, fetchedAt: time.Now()}
	osintCacheMu.Unlock()
	s.enrichSleuthWithUserLabels(ctx, &out)
	return out, nil
}

func (s *Store) fixtureSleuthWallet(addr, chain, cluster string) WalletSleuthResponse {
	now := time.Now().Unix()
	if chain == "hyperliquid" {
		return WalletSleuthResponse{
			Address:       addr,
			Chain:         "hyperliquid",
			Label:         "HL Perp Desk",
			EntityType:    "Trader",
			BalanceNative: "18420.50",
			BalanceSymbol: "USDC",
			BalanceUSD:    18420.50,
			TotalInSOL:    25000,
			TotalOutSOL:   6579.50,
			TxCount:       14,
			CreditsUsed:   0,
			Nodes: []OsintNode{
				{ID: addr, Address: addr, Label: "HL Perp Desk", Category: "center", BalanceHuman: "18,420.50 USDC", VolumeUSD: 18420.50, TxCount: 14},
				{ID: "hl-arb-bridge", Address: "0xArbBridge0000000000000000000000000001", Label: "Arbitrum Bridge", Category: "funder", EntityType: "Bridge", VolumeUSD: 25000, TxCount: 2},
				{ID: "hl-btc-perp", Address: "0xHyperCoreBTC0000000000000000000000002", Label: "BTC-PERP Pool", Category: "entity", EntityType: "Perp Market", VolumeUSD: 94000, TxCount: 8},
				{ID: "hl-eth-perp", Address: "0xHyperCoreETH0000000000000000000000003", Label: "ETH-PERP Pool", Category: "outflow", EntityType: "Perp Market", VolumeUSD: 32000, TxCount: 4},
			},
			Edges: []OsintEdge{
				{ID: "e1", Source: "hl-arb-bridge", Target: addr, Direction: "in", EdgeType: "funding", AmountUSD: 25000, Symbol: "USDC", TxCount: 2, Label: "25,000 USDC"},
				{ID: "e2", Source: addr, Target: "hl-btc-perp", Direction: "both", EdgeType: "transfer", AmountUSD: 94000, Symbol: "USDC", TxCount: 8, Label: "8 fills"},
				{ID: "e3", Source: addr, Target: "hl-eth-perp", Direction: "out", EdgeType: "transfer", AmountUSD: 32000, Symbol: "USDC", TxCount: 4, Label: "4 fills"},
			},
			Activities: []OsintActivityItem{
				{Signature: "0xfill1", Timestamp: now - 300, Kind: "perp_fill", Summary: "Long BTC-PERP · +0.42 BTC @ $94,200", AmountHuman: "3956.40", Symbol: "USDC", Counterparty: "0xHyperCoreBTC0000000000000000000000002", CounterpartyLabel: "BTC-PERP", Status: "ok"},
				{Signature: "0xdep1", Timestamp: now - 86400, Kind: "deposit", Summary: "Deposited 25,000 USDC via Arbitrum Bridge", AmountHuman: "25000", Symbol: "USDC", Counterparty: "0xArbBridge0000000000000000000000000001", CounterpartyLabel: "Arbitrum Bridge", Status: "ok"},
			},
		}
	}
	if chain == "evm" {
		return WalletSleuthResponse{
			Address:       addr,
			Chain:         "evm",
			Label:         "EVM Address",
			BalanceNative: "1.2500",
			BalanceSymbol: "ETH",
			BalanceUSD:    3750,
			TotalInSOL:    4.5,
			TotalOutSOL:   3.25,
			TxCount:       5,
			CreditsUsed:   1,
			Nodes: []OsintNode{
				{ID: addr, Address: addr, Label: shortOsintAddr(addr), Category: "center", BalanceHuman: "1.2500 ETH", VolumeUSD: 3750},
				{ID: "0xCoinbaseEVM", Address: "0xA9D1e08C7793af67e9d92fe308d5697FB81d3E43", Label: "Coinbase Prime", Category: "funder", EntityType: "CEX", VolumeSOL: 4.5, TxCount: 2},
				{ID: "0xUniswapV3", Address: "0x68b3465833fb72A70ecDF485E0e4C7bD8665Fc45", Label: "Uniswap Router", Category: "entity", EntityType: "DEX", VolumeSOL: 3.25, TxCount: 3},
			},
			Edges: []OsintEdge{
				{ID: "evm1", Source: "0xCoinbaseEVM", Target: addr, Direction: "in", EdgeType: "funding", AmountSOL: 4.5, Symbol: "ETH", TxCount: 2, Label: "4.50 ETH"},
				{ID: "evm2", Source: addr, Target: "0xUniswapV3", Direction: "out", EdgeType: "transfer", AmountSOL: 3.25, Symbol: "ETH", TxCount: 3, Label: "3.25 ETH"},
			},
			Activities: []OsintActivityItem{
				{Signature: "0xevmtx1", Timestamp: now - 1200, Kind: "swap", Summary: "Swapped 1.25 ETH on Uniswap v3", AmountHuman: "1.25", Symbol: "ETH", Counterparty: "0x68b3465833fb72A70ecDF485E0e4C7bD8665Fc45", CounterpartyLabel: "Uniswap Router", Status: "ok"},
			},
		}
	}

	funderAddr := "5tzFkiKscXHK5ZXCGbXZxdw7gTjjD1mBwuoFbhUvuAi9"
	raydiumAddr := "675kPX9MHTjS2zt1qfr1NYHuzeLXfQM9H24wFSUt1Mp8"
	whaleAddr := "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp"
	sniperAddr := "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin"
	jupAddr := "JUP6LkbZbjS1jKKwapdHNy74zcZ3tLUZoi5QNyVTaV4"

	return WalletSleuthResponse{
		Address:       addr,
		Chain:         "solana",
		Cluster:       cluster,
		Label:         "Tracked Whale",
		EntityType:    "Active Trader",
		BalanceNative: "142.8500",
		BalanceSymbol: "SOL",
		BalanceUSD:    18570.50,
		Funder: &OsintFunderInfo{
			Address:   funderAddr,
			Label:     "Binance Hot Wallet",
			Category:  "CEX",
			AmountSOL: 85.0,
			Timestamp: now - 86400*14,
			Signature: "5FundSig1111111111111111111111111111111111111",
		},
		TotalInSOL:  196.4,
		TotalOutSOL: 53.55,
		TxCount:     28,
		CreditsUsed: 400,
		Nodes: []OsintNode{
			{ID: addr, Address: addr, Label: "Tracked Whale", Category: "center", BalanceHuman: "142.85 SOL", VolumeSOL: 249.95, VolumeUSD: 18570.50, TxCount: 28, FundedBy: funderAddr},
			{ID: funderAddr, Address: funderAddr, Label: "Binance Hot Wallet", Category: "funder", EntityType: "CEX", VolumeSOL: 85.0, TxCount: 2},
			{ID: whaleAddr, Address: whaleAddr, Label: "Whale Vault", Category: "inflow", VolumeSOL: 111.4, TxCount: 5},
			{ID: raydiumAddr, Address: raydiumAddr, Label: "Raydium AMM", Category: "entity", EntityType: "DEX", VolumeSOL: 28.2, TxCount: 11},
			{ID: jupAddr, Address: jupAddr, Label: "Jupiter Aggregator", Category: "entity", EntityType: "DEX", VolumeSOL: 14.1, TxCount: 7},
			{ID: sniperAddr, Address: sniperAddr, Label: "Counterparty #1", Category: "outflow", VolumeSOL: 11.25, TxCount: 3},
		},
		Edges: []OsintEdge{
			{ID: "e-fund", Source: funderAddr, Target: addr, Direction: "in", EdgeType: "funding", AmountSOL: 85.0, Symbol: "SOL", TxCount: 2, Label: "Origin: 85.0 SOL", SampleSig: "5FundSig1111111111111111111111111111111111111"},
			{ID: "e-in1", Source: whaleAddr, Target: addr, Direction: "in", EdgeType: "transfer", AmountSOL: 111.4, Symbol: "SOL", TxCount: 5, Label: "111.4 SOL · 5 txs", SampleSig: "5InSig11111111111111111111111111111111111111"},
			{ID: "e-ray", Source: addr, Target: raydiumAddr, Direction: "both", EdgeType: "transfer", AmountSOL: 28.2, Symbol: "SOL", TxCount: 11, Label: "28.2 SOL · 11 swaps", SampleSig: "5SwapSig111111111111111111111111111111111111"},
			{ID: "e-jup", Source: addr, Target: jupAddr, Direction: "out", EdgeType: "transfer", AmountSOL: 14.1, Symbol: "SOL", TxCount: 7, Label: "14.1 SOL · 7 swaps", SampleSig: "5JupSig1111111111111111111111111111111111111"},
			{ID: "e-out1", Source: addr, Target: sniperAddr, Direction: "out", EdgeType: "transfer", AmountSOL: 11.25, Symbol: "SOL", TxCount: 3, Label: "11.25 SOL · 3 txs", SampleSig: "5OutSig1111111111111111111111111111111111111"},
		},
		Activities: []OsintActivityItem{
			{Signature: "5SwapSig111111111111111111111111111111111111", Timestamp: now - 420, Kind: "swap", Summary: "Swapped 12.5 SOL → 2,140 USDC via Raydium", AmountHuman: "12.5", Symbol: "SOL", Counterparty: raydiumAddr, CounterpartyLabel: "Raydium AMM", FeeSOL: 0.000015, Status: "ok"},
			{Signature: "5OutSig1111111111111111111111111111111111111", Timestamp: now - 3600, Kind: "transfer_out", Summary: "Sent 11.25 SOL to Counterparty #1", AmountHuman: "11.25", Symbol: "SOL", Counterparty: sniperAddr, CounterpartyLabel: "Counterparty #1", FeeSOL: 0.000005, Status: "ok"},
			{Signature: "5InSig11111111111111111111111111111111111111", Timestamp: now - 14400, Kind: "transfer_in", Summary: "Received 45.0 SOL from Whale Vault", AmountHuman: "45.0", Symbol: "SOL", Counterparty: whaleAddr, CounterpartyLabel: "Whale Vault", FeeSOL: 0.000005, Status: "ok"},
			{Signature: "5FundSig1111111111111111111111111111111111111", Timestamp: now - 86400*14, Kind: "funding", Summary: "Initial funding 85.0 SOL from Binance Hot Wallet", AmountHuman: "85.0", Symbol: "SOL", Counterparty: funderAddr, CounterpartyLabel: "Binance Hot Wallet", FeeSOL: 0.000005, Status: "ok"},
		},
	}
}

func (s *Store) liveSleuthSolana(ctx context.Context, addr, cluster string) (WalletSleuthResponse, error) {
	rpcURL, heliusKey, c := s.resolveHeliusKeyAndRPC(cluster)
	out := WalletSleuthResponse{
		Address:       addr,
		Chain:         "solana",
		Cluster:       c,
		Label:         shortOsintAddr(addr),
		BalanceNative: "0",
		BalanceSymbol: "SOL",
		Nodes:         []OsintNode{},
		Edges:         []OsintEdge{},
		Activities:    []OsintActivityItem{},
	}

	// 1. Live SOL balance
	var credits int64
	if balRaw, err := s.callSolanaOSINTRPC(ctx, rpcURL, "getBalance", []any{addr, map[string]any{"commitment": "confirmed"}}); err == nil {
		credits++
		var br struct {
			Value uint64 `json:"value"`
		}
		if json.Unmarshal(balRaw, &br) == nil {
			sol := float64(br.Value) / 1e9
			solPx := s.estimateSolanaBridgeInputUSD(ctx, "SOL", 1.0)
			out.BalanceNative = strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.4f", sol), "0"), ".")
			if out.BalanceNative == "" {
				out.BalanceNative = "0"
			}
			if solPx > 0 {
				out.BalanceUSD = sol * solPx
			}
		}
	}

	type cpAgg struct {
		address   string
		inSOL     float64
		outSOL    float64
		txCount   int
		sampleSig string
		symbol    string
	}
	cpMap := map[string]*cpAgg{}
	seenAddrs := map[string]struct{}{}
	getCP := func(cp string) *cpAgg {
		agg, ok := cpMap[cp]
		if !ok {
			agg = &cpAgg{address: cp, symbol: "SOL"}
			cpMap[cp] = agg
		}
		seenAddrs[cp] = struct{}{}
		return agg
	}

	// 2. Try Helius Wallet API (/transfers, /funded-by, /batch-identity) on mainnet when key present
	usedHeliusTransfers := false
	if heliusKey != "" && c == "mainnet-beta" {
		// 2a. Funded-by
		var fundedResp struct {
			Funder     string  `json:"funder"`
			FunderName string  `json:"funderName"`
			FunderType string  `json:"funderType"`
			Amount     float64 `json:"amount"`
			Timestamp  int64   `json:"timestamp"`
			Signature  string  `json:"signature"`
		}
		fCode, fErr := s.callHeliusWalletJSON(ctx, heliusKey, http.MethodGet, "/v1/wallet/"+url.PathEscape(addr)+"/funded-by", nil, &fundedResp)
		credits += 100
		if fErr == nil && strings.TrimSpace(fundedResp.Funder) != "" {
			out.Funder = &OsintFunderInfo{
				Address:   fundedResp.Funder,
				Label:     nonEmpty(strings.TrimSpace(fundedResp.FunderName), shortOsintAddr(fundedResp.Funder)),
				Category:  strings.TrimSpace(fundedResp.FunderType),
				AmountSOL: fundedResp.Amount,
				Timestamp: fundedResp.Timestamp,
				Signature: fundedResp.Signature,
			}
			seenAddrs[fundedResp.Funder] = struct{}{}
		} else if fCode == http.StatusForbidden || fCode == http.StatusUnauthorized {
			out.LimitedByPlan = true
		}

		// 2b. Transfers via Helius Parsed Events API (10 cr, 10x cheaper than /v1/wallet/.../transfers)
		parsedItems, pCode, pErr := s.callHeliusParsedHistory(ctx, rpcURL, addr, 40)
		if pErr == nil {
			credits += 10
			usedHeliusTransfers = true
			tokSyms := map[string]string{}
			var mints []string
			mintSeen := map[string]struct{}{}
			for _, it := range parsedItems {
				if it.Parsed == nil {
					continue
				}
				for _, tt := range it.Parsed.TokenTransfers {
					m := strings.TrimSpace(tt.Mint)
					if m == "" {
						continue
					}
					if _, ok := mintSeen[m]; !ok {
						mintSeen[m] = struct{}{}
						mints = append(mints, m)
					}
				}
			}
			if len(mints) > 0 {
				if eng, tErr := s.solTokens(); tErr == nil && eng != nil {
					for m, meta := range eng.LookupMints(ctx, mints, nil) {
						if sym := strings.TrimSpace(meta.Symbol); sym != "" {
							tokSyms[m] = sym
						}
					}
				}
			}
			recordParsedLeg := func(sig string, ts int64, cp, kind, verb, sym string, amt float64, isSOL, isIn bool) {
				if cp == "" || cp == addr {
					return
				}
				agg := getCP(cp)
				agg.txCount++
				if agg.sampleSig == "" {
					agg.sampleSig = sig
				}
				if isSOL {
					if isIn {
						agg.inSOL += amt
						out.TotalInSOL += amt
					} else {
						agg.outSOL += amt
						out.TotalOutSOL += amt
					}
				}
				out.Activities = append(out.Activities, OsintActivityItem{
					Signature:    sig,
					Timestamp:    ts,
					Kind:         kind,
					Summary:      fmt.Sprintf("%s %.4f %s", verb, amt, sym),
					AmountHuman:  strconv.FormatFloat(amt, 'f', 4, 64),
					Symbol:       sym,
					Counterparty: cp,
					Status:       "ok",
				})
			}
			for _, it := range parsedItems {
				if it.Parsed == nil {
					continue
				}
				ts := it.Parsed.BlockTime
				for _, nt := range it.Parsed.NativeTransfers {
					if nt.Amount == 0 {
						continue
					}
					amt := float64(nt.Amount) / 1e9
					from := strings.TrimSpace(nt.FromUserAccount)
					to := strings.TrimSpace(nt.ToUserAccount)
					if to == addr && from != "" && from != addr {
						recordParsedLeg(it.Signature, ts, from, "transfer_in", "Received", "SOL", amt, true, true)
					} else if from == addr && to != "" && to != addr {
						recordParsedLeg(it.Signature, ts, to, "transfer_out", "Sent", "SOL", amt, true, false)
					}
				}
				for _, tt := range it.Parsed.TokenTransfers {
					amt := parseHeliusRawTokenAmount(tt.RawTokenAmount, tt.Decimals)
					if amt <= 0 {
						continue
					}
					sym := tokSyms[strings.TrimSpace(tt.Mint)]
					if sym == "" {
						sym = shortOsintAddr(tt.Mint)
					}
					from := strings.TrimSpace(tt.FromUserAccount)
					to := strings.TrimSpace(tt.ToUserAccount)
					if to == addr && from != "" && from != addr {
						recordParsedLeg(it.Signature, ts, from, "transfer_in", "Received", sym, amt, false, true)
					} else if from == addr && to != "" && to != addr {
						recordParsedLeg(it.Signature, ts, to, "transfer_out", "Sent", sym, amt, false, false)
					}
				}
			}
			out.TxCount = len(parsedItems)
		} else {
			if pCode == http.StatusForbidden || pCode == http.StatusUnauthorized {
				out.LimitedByPlan = true
			}
			if shouldFallbackToHeliusWalletTransfers(pCode, pErr) {
				var tfResp struct {
					Data []struct {
						Signature    string  `json:"signature"`
						Timestamp    int64   `json:"timestamp"`
						Direction    string  `json:"direction"`
						Counterparty string  `json:"counterparty"`
						Mint         string  `json:"mint"`
						Symbol       string  `json:"symbol"`
						Amount       float64 `json:"amount"`
					} `json:"data"`
				}
				tCode, tErr := s.callHeliusWalletJSON(ctx, heliusKey, http.MethodGet, "/v1/wallet/"+url.PathEscape(addr)+"/transfers?limit=40", nil, &tfResp)
				if tErr == nil {
					credits += 100
					usedHeliusTransfers = true
					for _, tf := range tfResp.Data {
						cp := strings.TrimSpace(tf.Counterparty)
						if cp == "" || cp == addr {
							continue
						}
						sym := nonEmpty(strings.TrimSpace(tf.Symbol), "SOL")
						amt := math.Abs(tf.Amount)
						agg := getCP(cp)
						agg.txCount++
						if agg.sampleSig == "" {
							agg.sampleSig = tf.Signature
						}
						dir := strings.ToLower(strings.TrimSpace(tf.Direction))
						kind := "transfer_out"
						verb := "Sent"
						if dir == "in" || dir == "receive" || dir == "received" {
							kind = "transfer_in"
							verb = "Received"
							if sym == "SOL" {
								agg.inSOL += amt
								out.TotalInSOL += amt
							}
						} else if sym == "SOL" {
							agg.outSOL += amt
							out.TotalOutSOL += amt
						}
						out.Activities = append(out.Activities, OsintActivityItem{
							Signature:    tf.Signature,
							Timestamp:    tf.Timestamp,
							Kind:         kind,
							Summary:      fmt.Sprintf("%s %.4f %s", verb, amt, sym),
							AmountHuman:  strconv.FormatFloat(amt, 'f', 4, 64),
							Symbol:       sym,
							Counterparty: cp,
							Status:       "ok",
						})
					}
					out.TxCount = len(tfResp.Data)
				} else if tCode == http.StatusForbidden || tCode == http.StatusUnauthorized {
					out.LimitedByPlan = true
				}
			}
		}
	}

	// 3. Standard Solana RPC fallback when Helius Wallet API unavailable/empty
	if !usedHeliusTransfers {
		sigRaw, err := s.callSolanaOSINTRPC(ctx, rpcURL, "getSignaturesForAddress", []any{addr, map[string]any{"limit": 15}})
		if err == nil {
			credits++
			var sigs []struct {
				Signature string `json:"signature"`
				BlockTime int64  `json:"blockTime"`
				Err       any    `json:"err"`
			}
			if json.Unmarshal(sigRaw, &sigs) == nil {
				out.TxCount = len(sigs)
				maxInspect := 6
				if len(sigs) < maxInspect {
					maxInspect = len(sigs)
				}
				txRaws := make([]json.RawMessage, maxInspect)
				var txWG sync.WaitGroup
				txSem := make(chan struct{}, 4)
				for i := 0; i < maxInspect; i++ {
					txWG.Add(1)
					go func(idx int, sigHash string) {
						defer txWG.Done()
						txSem <- struct{}{}
						defer func() { <-txSem }()
						if raw, txErr := s.callSolanaOSINTRPC(ctx, rpcURL, "getTransaction", []any{
							sigHash,
							map[string]any{"encoding": "jsonParsed", "maxSupportedTransactionVersion": 0},
						}); txErr == nil {
							txRaws[idx] = raw
						}
					}(i, sigs[i].Signature)
				}
				txWG.Wait()
				for i := 0; i < maxInspect; i++ {
					sig := sigs[i]
					txRaw := txRaws[i]
					if len(txRaw) == 0 {
						continue
					}
					credits++
					var txDoc struct {
						BlockTime int64 `json:"blockTime"`
						Meta      *struct {
							Fee          uint64   `json:"fee"`
							PreBalances  []uint64 `json:"preBalances"`
							PostBalances []uint64 `json:"postBalances"`
							Err          any      `json:"err"`
						} `json:"meta"`
						Transaction struct {
							Message struct {
								AccountKeys []struct {
									Pubkey string `json:"pubkey"`
									Signer bool   `json:"signer"`
								} `json:"accountKeys"`
							} `json:"message"`
						} `json:"transaction"`
					}
					if json.Unmarshal(txRaw, &txDoc) != nil || txDoc.Meta == nil {
						continue
					}
					keys := txDoc.Transaction.Message.AccountKeys
					var selfDeltaLam int64
					cpBest := ""
					var cpBestAbs int64
					for kIdx, k := range keys {
						if kIdx >= len(txDoc.Meta.PreBalances) || kIdx >= len(txDoc.Meta.PostBalances) {
							continue
						}
						delta := int64(txDoc.Meta.PostBalances[kIdx]) - int64(txDoc.Meta.PreBalances[kIdx])
						if k.Pubkey == addr {
							selfDeltaLam = delta
						} else if k.Pubkey != "" && k.Pubkey != "11111111111111111111111111111111" {
							absD := delta
							if absD < 0 {
								absD = -absD
							}
							if absD > cpBestAbs && absD > 50_000 {
								cpBestAbs = absD
								cpBest = k.Pubkey
							}
						}
					}
					deltaSOL := float64(selfDeltaLam) / 1e9
					kind := "tx"
					summary := "Solana transaction"
					if deltaSOL > 0.00001 {
						kind = "transfer_in"
						summary = fmt.Sprintf("Received %.4f SOL", deltaSOL)
						out.TotalInSOL += deltaSOL
					} else if deltaSOL < -0.00001 {
						kind = "transfer_out"
						summary = fmt.Sprintf("Sent %.4f SOL", -deltaSOL)
						out.TotalOutSOL += -deltaSOL
					}
					if cpBest != "" {
						agg := getCP(cpBest)
						agg.txCount++
						if agg.sampleSig == "" {
							agg.sampleSig = sig.Signature
						}
						if deltaSOL > 0 {
							agg.inSOL += deltaSOL
						} else if deltaSOL < 0 {
							agg.outSOL += -deltaSOL
						}
					}
					st := "ok"
					if sig.Err != nil || txDoc.Meta.Err != nil {
						st = "failed"
					}
					out.Activities = append(out.Activities, OsintActivityItem{
						Signature:    sig.Signature,
						Timestamp:    sig.BlockTime,
						Kind:         kind,
						Summary:      summary,
						AmountHuman:  strconv.FormatFloat(math.Abs(deltaSOL), 'f', 4, 64),
						Symbol:       "SOL",
						Counterparty: cpBest,
						FeeSOL:       float64(txDoc.Meta.Fee) / 1e9,
						Status:       st,
					})
				}
			}
		}
	}

	// Build known local entity labels so non-Helius fallback also highlights canonical CEX/DEX/Burn addresses.
	idLabels := map[string]struct{ name, cat string }{}
	for a := range seenAddrs {
		if kName, kCat := osintKnownEntity(a); kName != "" {
			idLabels[a] = struct{ name, cat string }{name: kName, cat: kCat}
		}
	}
	if kName, kCat := osintKnownEntity(addr); kName != "" {
		idLabels[addr] = struct{ name, cat string }{name: kName, cat: kCat}
	}

	// 4. Batch resolve identity labels when Helius key present on mainnet
	if heliusKey != "" && c == "mainnet-beta" && len(seenAddrs) > 0 {
		addrs := make([]string, 0, len(seenAddrs)+1)
		addrs = append(addrs, addr)
		for a := range seenAddrs {
			if len(addrs) >= 95 {
				break
			}
			addrs = append(addrs, a)
		}
		var idResp []struct {
			Address  string   `json:"address"`
			Name     string   `json:"name"`
			Category string   `json:"category"`
			Tags     []string `json:"tags"`
		}
		code, iErr := s.callHeliusWalletJSON(ctx, heliusKey, http.MethodPost, "/v1/wallet/batch-identity", map[string]any{"addresses": addrs}, &idResp)
		if iErr == nil {
			credits += 100
			for _, rec := range idResp {
				if rec.Address == "" {
					continue
				}
				idLabels[rec.Address] = struct{ name, cat string }{
					name: strings.TrimSpace(rec.Name),
					cat:  strings.TrimSpace(rec.Category),
				}
				if rec.Address == addr && strings.TrimSpace(rec.Name) != "" {
					out.Label = strings.TrimSpace(rec.Name)
					out.EntityType = strings.TrimSpace(rec.Category)
				}
			}
		} else if code == http.StatusForbidden || code == http.StatusUnauthorized {
			out.LimitedByPlan = true
		}
	}

	// Fill entity labels into funder + activities
	if out.Funder != nil {
		if meta, ok := idLabels[out.Funder.Address]; ok && meta.name != "" {
			out.Funder.Label = meta.name
			if out.Funder.Category == "" {
				out.Funder.Category = meta.cat
			}
		}
	}
	for i := range out.Activities {
		if cp := out.Activities[i].Counterparty; cp != "" {
			if meta, ok := idLabels[cp]; ok && meta.name != "" {
				out.Activities[i].CounterpartyLabel = meta.name
			}
		}
	}

	// Build Center + Funder + Top Counterparty nodes/edges
	funderID := ""
	if out.Funder != nil {
		funderID = out.Funder.Address
	}
	out.Nodes = append(out.Nodes, OsintNode{
		ID:           addr,
		Address:      addr,
		Label:        out.Label,
		Category:     "center",
		EntityType:   out.EntityType,
		BalanceHuman: out.BalanceNative + " SOL",
		VolumeSOL:    out.TotalInSOL + out.TotalOutSOL,
		VolumeUSD:    out.BalanceUSD,
		TxCount:      out.TxCount,
		FundedBy:     funderID,
	})
	if out.Funder != nil {
		out.Nodes = append(out.Nodes, OsintNode{
			ID:         out.Funder.Address,
			Address:    out.Funder.Address,
			Label:      nonEmpty(out.Funder.Label, shortOsintAddr(out.Funder.Address)),
			Category:   "funder",
			EntityType: out.Funder.Category,
			VolumeSOL:  out.Funder.AmountSOL,
			TxCount:    1,
		})
		out.Edges = append(out.Edges, OsintEdge{
			ID:        "edge-funder-" + out.Funder.Address,
			Source:    out.Funder.Address,
			Target:    addr,
			Direction: "in",
			EdgeType:  "funding",
			AmountSOL: out.Funder.AmountSOL,
			Symbol:    "SOL",
			TxCount:   1,
			Label:     fmt.Sprintf("Origin: %.2f SOL", out.Funder.AmountSOL),
			SampleSig: out.Funder.Signature,
		})
	}

	cps := make([]*cpAgg, 0, len(cpMap))
	for _, agg := range cpMap {
		if agg.address == addr || agg.address == funderID {
			continue
		}
		cps = append(cps, agg)
	}
	sort.Slice(cps, func(i, j int) bool {
		vi := cps[i].inSOL + cps[i].outSOL
		vj := cps[j].inSOL + cps[j].outSOL
		if vi != vj {
			return vi > vj
		}
		return cps[i].txCount > cps[j].txCount
	})
	if len(cps) > 16 {
		cps = cps[:16]
	}
	for _, agg := range cps {
		meta := idLabels[agg.address]
		lbl := nonEmpty(meta.name, shortOsintAddr(agg.address))
		cat := "outflow"
		dir := "out"
		if meta.name != "" && meta.cat != "" {
			cat = "entity"
		} else if agg.inSOL > agg.outSOL {
			cat = "inflow"
		}
		if agg.inSOL > 0 && agg.outSOL > 0 {
			dir = "both"
		} else if agg.inSOL > 0 {
			dir = "in"
		}
		vol := agg.inSOL + agg.outSOL
		out.Nodes = append(out.Nodes, OsintNode{
			ID:         agg.address,
			Address:    agg.address,
			Label:      lbl,
			Category:   cat,
			EntityType: meta.cat,
			VolumeSOL:  vol,
			TxCount:    agg.txCount,
		})
		src, dst := addr, agg.address
		if dir == "in" {
			src, dst = agg.address, addr
		}
		edgeLabel := fmt.Sprintf("%d txs", agg.txCount)
		if vol > 0.001 {
			edgeLabel = fmt.Sprintf("%.2f SOL · %d tx", vol, agg.txCount)
		}
		out.Edges = append(out.Edges, OsintEdge{
			ID:        "edge-" + agg.address,
			Source:    src,
			Target:    dst,
			Direction: dir,
			EdgeType:  "transfer",
			AmountSOL: vol,
			Symbol:    "SOL",
			TxCount:   agg.txCount,
			Label:     edgeLabel,
			SampleSig: agg.sampleSig,
		})
	}
	out.CreditsUsed = credits
	return out, nil
}

func (s *Store) callOSINTHyperliquidInfo(ctx context.Context, body map[string]any) ([]byte, error) {
	payload, _ := json.Marshal(body)
	client := s.sharedPublicHTTPClient(8*time.Second, netguard.RefuseRedirects)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hyperliquidPublicInfoURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("hyperliquid info status %d", resp.StatusCode)
	}
	return raw, nil
}

func (s *Store) liveSleuthHyperliquid(ctx context.Context, addr string) (WalletSleuthResponse, error) {
	out := WalletSleuthResponse{
		Address:       addr,
		Chain:         "hyperliquid",
		Label:         shortOsintAddr(addr),
		EntityType:    "Hyperliquid",
		BalanceNative: "0",
		BalanceSymbol: "USDC",
		Nodes:         []OsintNode{},
		Edges:         []OsintEdge{},
		Activities:    []OsintActivityItem{},
	}
	chBody, _ := s.callOSINTHyperliquidInfo(ctx, map[string]any{"type": "clearinghouseState", "user": addr})
	var ch struct {
		MarginSummary struct {
			AccountValue string `json:"accountValue"`
		} `json:"marginSummary"`
	}
	if json.Unmarshal(chBody, &ch) == nil && strings.TrimSpace(ch.MarginSummary.AccountValue) != "" {
		v, _ := strconv.ParseFloat(ch.MarginSummary.AccountValue, 64)
		out.BalanceNative = fmt.Sprintf("%.2f", v)
		out.BalanceUSD = v
	}

	fillsBody, err := s.callOSINTHyperliquidInfo(ctx, map[string]any{"type": "userFills", "user": addr})
	marketStats := map[string]struct {
		cnt int
		usd float64
	}{}
	if err == nil {
		var fills []struct {
			Coin string `json:"coin"`
			Px   string `json:"px"`
			Sz   string `json:"sz"`
			Side string `json:"side"`
			Time int64  `json:"time"`
			Hash string `json:"hash"`
		}
		if json.Unmarshal(fillsBody, &fills) == nil {
			out.TxCount = len(fills)
			limit := len(fills)
			if limit > 25 {
				limit = 25
			}
			for i := 0; i < limit; i++ {
				f := fills[i]
				px, _ := strconv.ParseFloat(f.Px, 64)
				sz, _ := strconv.ParseFloat(f.Sz, 64)
				usd := px * sz
				st := marketStats[f.Coin]
				st.cnt++
				st.usd += usd
				marketStats[f.Coin] = st
				sideLbl := "Long/Buy"
				if strings.EqualFold(f.Side, "A") {
					sideLbl = "Short/Sell"
				}
				out.Activities = append(out.Activities, OsintActivityItem{
					Signature:         f.Hash,
					Timestamp:         f.Time / 1000,
					Kind:              "perp_fill",
					Summary:           fmt.Sprintf("%s %s %s @ $%s", sideLbl, f.Sz, f.Coin, f.Px),
					AmountHuman:       fmt.Sprintf("%.2f", usd),
					Symbol:            "USDC",
					Counterparty:      f.Coin + "-PERP",
					CounterpartyLabel: f.Coin + " Perp",
					Status:            "ok",
				})
			}
		}
	}
	out.Nodes = append(out.Nodes, OsintNode{
		ID:           addr,
		Address:      addr,
		Label:        out.Label,
		Category:     "center",
		EntityType:   "Hyperliquid Account",
		BalanceHuman: out.BalanceNative + " USDC",
		VolumeUSD:    out.BalanceUSD,
		TxCount:      out.TxCount,
	})
	for coin, st := range marketStats {
		nid := "hl-" + coin
		out.Nodes = append(out.Nodes, OsintNode{
			ID:         nid,
			Address:    addr,
			Label:      coin + "-PERP",
			Category:   "entity",
			EntityType: "Perp Market",
			VolumeUSD:  st.usd,
			TxCount:    st.cnt,
		})
		out.Edges = append(out.Edges, OsintEdge{
			ID:        "edge-" + nid,
			Source:    addr,
			Target:    nid,
			Direction: "both",
			EdgeType:  "transfer",
			AmountUSD: st.usd,
			Symbol:    "USDC",
			TxCount:   st.cnt,
			Label:     fmt.Sprintf("%d fills", st.cnt),
		})
	}
	return out, nil
}

func (s *Store) liveSleuthEVM(ctx context.Context, addr string) (WalletSleuthResponse, error) {
	balNative, balUSD, err := s.probeEVMWatchState(ctx, addr)
	if err != nil {
		return WalletSleuthResponse{}, err
	}
	return WalletSleuthResponse{
		Address:       addr,
		Chain:         "evm",
		Label:         shortOsintAddr(addr),
		BalanceNative: balNative,
		BalanceSymbol: "ETH",
		BalanceUSD:    balUSD,
		CreditsUsed:   1,
		Nodes: []OsintNode{
			{ID: addr, Address: addr, Label: shortOsintAddr(addr), Category: "center", BalanceHuman: balNative + " ETH", VolumeUSD: balUSD},
		},
		Edges:      []OsintEdge{},
		Activities: []OsintActivityItem{},
		Note:       "EVM live check reports current native balance (full tx indexing uses Ethereum explorer/RPC logs).",
	}, nil
}

func (s *Store) BuildTokenBubbleMap(ctx context.Context, req TokenBubbleMapRequest) (TokenBubbleMapResponse, error) {
	mint := strings.TrimSpace(req.Mint)
	if _, err := onchain.Key(mint); err != nil {
		return TokenBubbleMapResponse{}, errors.New("invalid Solana token mint address")
	}
	cluster := strings.ToLower(strings.TrimSpace(req.Cluster))
	if cluster != "devnet" {
		cluster = "mainnet-beta"
	}
	depth := strings.ToLower(strings.TrimSpace(req.Depth))
	if depth != "deep" {
		depth = "fast"
	}

	cacheKey := fmt.Sprintf("%s:%s:%s:%s", s.dir, cluster, depth, mint)
	if !req.Force {
		osintCacheMu.Lock()
		ent, ok := osintTokenMapCache[cacheKey]
		osintCacheMu.Unlock()
		if ok && time.Since(ent.fetchedAt) < osintCacheTTL {
			out := cloneTokenBubbleMapResponse(ent.resp)
			out.Cached = true
			s.enrichTokenMapWithUserLabels(ctx, &out)
			return out, nil
		}
	}

	if err := s.checkOSINTQuota(ctx); err != nil {
		return TokenBubbleMapResponse{}, err
	}

	var out TokenBubbleMapResponse
	var err error
	if s.providerFixture {
		out = s.fixtureTokenBubbleMap(mint, cluster, depth)
	} else {
		out, err = s.liveBuildTokenBubbleMap(ctx, mint, cluster, depth)
		if err != nil {
			return TokenBubbleMapResponse{}, err
		}
	}

	out.FetchedAt = time.Now().UnixMilli()
	osintCacheMu.Lock()
	osintTokenMapCache[cacheKey] = osintTokenMapCacheEnt{resp: out, fetchedAt: time.Now()}
	osintCacheMu.Unlock()
	s.enrichTokenMapWithUserLabels(ctx, &out)
	return out, nil
}

func (s *Store) fixtureTokenBubbleMap(mint, cluster, depth string) TokenBubbleMapResponse {
	lpAddr := "58oQChx4yWmvKdwLLZzBi4ChoCc2fqCUWBkwMihLYQo2"
	burnAddr := "1nc1nerator11111111111111111111111111111111"
	funderA := "9fClusterFunderA111111111111111111111111111"
	funderB := "3xClusterFunderB222222222222222222222222222"
	w1 := "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp"
	w2 := "2Ls4WW1111111111111111111111111111111111KWge"
	w3 := "C4Pu8B1111111111111111111111111111111111Y5Ha"
	w4 := "4vJ9JU1bJJE96FWSJKvHsmmFADCg4gpZQff4P3bkLKi"
	w5 := "8qbHbw2BbbTHBW1sbeqakYXVKRQM8Ne7pLK7m6CVfeR"
	w6 := "HN7cABqLq46Es1jh92dQQisAq662SmxELLLsHHe4YWrH"
	w7 := "3yFwqXBfZY4jBVUafQ1YEXw189y2dN3V5KQq9uzBDy1E"

	sym := shortOsintAddr(mint)
	name := "Solana Token"
	if mint == "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v" {
		sym = "USDC"
		name = "USD Coin"
	} else if mint == "9MruTUbDQZ8aMWZYnhvoLS6M7nhfkiZtCjHveyxZbLLo" {
		sym = "WENSAT"
		name = "WEN Satcoin"
	}

	nodes := []OsintNode{
		{ID: lpAddr, Address: lpAddr, Label: "Raydium CLMM LP", Category: "lp", EntityType: "DEX LP", PctSupply: 18.4, BalanceHuman: "184,000,000"},
		{ID: burnAddr, Address: burnAddr, Label: "Burn / Incinerator", Category: "burn", EntityType: "Burn", PctSupply: 4.2, BalanceHuman: "42,000,000"},
		{ID: w1, Address: w1, Label: shortOsintAddr(w1), Category: "holder", ClusterID: "cluster-1", PctSupply: 6.8, BalanceHuman: "68,000,000", FundedBy: funderA},
		{ID: w2, Address: w2, Label: shortOsintAddr(w2), Category: "holder", ClusterID: "cluster-1", PctSupply: 5.4, BalanceHuman: "54,000,000", FundedBy: funderA},
		{ID: w3, Address: w3, Label: shortOsintAddr(w3), Category: "holder", ClusterID: "cluster-1", PctSupply: 4.1, BalanceHuman: "41,000,000", FundedBy: funderA},
		{ID: w4, Address: w4, Label: shortOsintAddr(w4), Category: "holder", ClusterID: "cluster-2", PctSupply: 3.9, BalanceHuman: "39,000,000", FundedBy: funderB},
		{ID: w5, Address: w5, Label: shortOsintAddr(w5), Category: "holder", ClusterID: "cluster-2", PctSupply: 2.7, BalanceHuman: "27,000,000", FundedBy: funderB},
		{ID: w6, Address: w6, Label: "Binance Deposit", Category: "cex", EntityType: "CEX", PctSupply: 3.1, BalanceHuman: "31,000,000"},
		{ID: w7, Address: w7, Label: shortOsintAddr(w7), Category: "holder", PctSupply: 1.9, BalanceHuman: "19,000,000"},
	}

	edges := []OsintEdge{
		{ID: "c1-1", Source: w1, Target: w2, Direction: "cluster", EdgeType: "same_funder", Label: "Same funder (" + shortOsintAddr(funderA) + ")"},
		{ID: "c1-2", Source: w2, Target: w3, Direction: "cluster", EdgeType: "direct_transfer", Label: "Direct SOL/token transfer"},
		{ID: "c2-1", Source: w4, Target: w5, Direction: "cluster", EdgeType: "same_funder", Label: "Same funder (" + shortOsintAddr(funderB) + ")"},
	}

	clusters := []TokenClusterGroup{
		{
			ID:           "cluster-1",
			Label:        "Cluster #1 (Shared Funder)",
			ColorIndex:   0,
			TotalPct:     16.3,
			HolderCount:  3,
			Reason:       "Funded by " + shortOsintAddr(funderA) + " + direct transfers",
			SharedFunder: funderA,
			Members:      []string{w1, w2, w3},
		},
		{
			ID:           "cluster-2",
			Label:        "Cluster #2 (Shared Funder)",
			ColorIndex:   1,
			TotalPct:     6.6,
			HolderCount:  2,
			Reason:       "Funded by " + shortOsintAddr(funderB),
			SharedFunder: funderB,
			Members:      []string{w4, w5},
		},
	}

	return TokenBubbleMapResponse{
		Mint:                  mint,
		Cluster:               cluster,
		Symbol:                sym,
		Name:                  name,
		Decimals:              6,
		TotalSupplyHuman:      "1,000,000,000",
		MintAuthorityActive:   false,
		FreezeAuthorityActive: false,
		Top10Pct:              50.5,
		ConnectedPct:          22.9,
		LargestClusterPct:     16.3,
		LPBurnPct:             22.6,
		HolderCount:           len(nodes),
		Nodes:                 nodes,
		Edges:                 edges,
		Clusters:              clusters,
		Depth:                 depth,
		CreditsUsed:           400,
		EstimatedDeepCredits:  2200,
	}
}

func (s *Store) liveBuildTokenBubbleMap(ctx context.Context, mint, cluster, depth string) (TokenBubbleMapResponse, error) {
	rpcURL, heliusKey, c := s.resolveHeliusKeyAndRPC(cluster)
	out := TokenBubbleMapResponse{
		Mint:                 mint,
		Cluster:              c,
		Symbol:               shortOsintAddr(mint),
		Name:                 "SPL Token",
		Decimals:             6,
		Depth:                depth,
		EstimatedDeepCredits: 2200,
		Nodes:                []OsintNode{},
		Edges:                []OsintEdge{},
		Clusters:             []TokenClusterGroup{},
	}

	var credits int64

	// 1. Token metadata lookup via shared soltokens engine
	rpcReader := func(rCtx context.Context, addrs []string) (custody.WalletAccountsRPCResult, error) {
		raw, err := s.callSolanaOSINTRPC(rCtx, rpcURL, "getMultipleAccounts", []any{
			addrs,
			map[string]any{"encoding": "base64"},
		})
		credits++
		if err != nil {
			return custody.WalletAccountsRPCResult{}, err
		}
		var res struct {
			Value []*struct {
				Data []string `json:"data"`
			} `json:"value"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return custody.WalletAccountsRPCResult{}, err
		}
		var outRes custody.WalletAccountsRPCResult
		for _, v := range res.Value {
			if v == nil || len(v.Data) == 0 {
				outRes.Accounts = append(outRes.Accounts, nil)
				continue
			}
			b, _ := base64.StdEncoding.DecodeString(v.Data[0])
			outRes.Accounts = append(outRes.Accounts, b)
		}
		return outRes, nil
	}
	if eng, err := s.solTokens(); err == nil && eng != nil {
		metas := eng.LookupMints(ctx, []string{mint}, rpcReader)
		if m, ok := metas[mint]; ok {
			if strings.TrimSpace(m.Symbol) != "" {
				out.Symbol = m.Symbol
			}
			if strings.TrimSpace(m.Name) != "" {
				out.Name = m.Name
			}
			if m.Decimals > 0 {
				out.Decimals = int(m.Decimals)
			}
			if strings.TrimSpace(m.LogoURI) != "" {
				out.LogoURI = m.LogoURI
			}
		}
	}

	// 2. Mint layout (Mint/Freeze authority) + Total Supply
	if acctRaw, err := s.callSolanaOSINTRPC(ctx, rpcURL, "getAccountInfo", []any{mint, map[string]any{"encoding": "base64"}}); err == nil {
		credits++
		var ai struct {
			Value *struct {
				Owner string   `json:"owner"`
				Data  []string `json:"data"`
			} `json:"value"`
		}
		if json.Unmarshal(acctRaw, &ai) == nil && ai.Value != nil && len(ai.Value.Data) > 0 {
			if rawBytes, bErr := base64.StdEncoding.DecodeString(ai.Value.Data[0]); bErr == nil && len(rawBytes) >= 82 {
				out.MintAuthorityActive = binary.LittleEndian.Uint32(rawBytes[0:4]) == 1
				out.Decimals = int(rawBytes[44])
				out.FreezeAuthorityActive = binary.LittleEndian.Uint32(rawBytes[46:50]) == 1
			}
		}
	}

	var supplyUi float64
	if supRaw, err := s.callSolanaOSINTRPC(ctx, rpcURL, "getTokenSupply", []any{mint}); err == nil {
		credits++
		var sr struct {
			Value struct {
				Amount         string   `json:"amount"`
				Decimals       int      `json:"decimals"`
				UIAmount       *float64 `json:"uiAmount"`
				UIAmountString string   `json:"uiAmountString"`
			} `json:"value"`
		}
		if json.Unmarshal(supRaw, &sr) == nil {
			if sr.Value.Decimals > 0 {
				out.Decimals = sr.Value.Decimals
			}
			out.TotalSupplyHuman = sr.Value.UIAmountString
			if sr.Value.UIAmount != nil {
				supplyUi = *sr.Value.UIAmount
			} else if f, pErr := strconv.ParseFloat(sr.Value.UIAmountString, 64); pErr == nil {
				supplyUi = f
			}
		}
	}

	// 3. Top Token Accounts -> Resolve Owner Wallets via getMultipleAccounts
	type holderAgg struct {
		owner     string
		amountUi  float64
		pctSupply float64
		category  string // holder | lp | cex | burn
		label     string
		entity    string
		fundedBy  string
	}
	holdersByOwner := map[string]*holderAgg{}
	var tokenAddrs []string
	var tokenAmts []float64

	largestRaw, err := s.callSolanaOSINTRPC(ctx, rpcURL, "getTokenLargestAccounts", []any{mint})
	var lr struct {
		Value []struct {
			Address        string   `json:"address"`
			UIAmount       *float64 `json:"uiAmount"`
			UIAmountString string   `json:"uiAmountString"`
		} `json:"value"`
	}
	var rateLimitedHolders bool
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "rate limit") || strings.Contains(msg, "429") || strings.Contains(msg, "too many requests") {
			rateLimitedHolders = true
		} else {
			return TokenBubbleMapResponse{}, err
		}
	} else {
		credits++
		if err := json.Unmarshal(largestRaw, &lr); err != nil {
			return TokenBubbleMapResponse{}, err
		}
	}
	for _, ta := range lr.Value {
		amt := 0.0
		if ta.UIAmount != nil {
			amt = *ta.UIAmount
		} else if f, pErr := strconv.ParseFloat(ta.UIAmountString, 64); pErr == nil {
			amt = f
		}
		if ta.Address != "" && amt > 0 {
			tokenAddrs = append(tokenAddrs, ta.Address)
			tokenAmts = append(tokenAmts, amt)
		}
	}

	if len(tokenAddrs) > 0 {
		multiRaw, mErr := s.callSolanaOSINTRPC(ctx, rpcURL, "getMultipleAccounts", []any{
			tokenAddrs,
			map[string]any{"encoding": "base64"},
		})
		if mErr == nil {
			credits++
			var mr struct {
				Value []*struct {
					Data []string `json:"data"`
				} `json:"value"`
			}
			if json.Unmarshal(multiRaw, &mr) == nil {
				for idx, acc := range mr.Value {
					if idx >= len(tokenAmts) || acc == nil || len(acc.Data) == 0 {
						continue
					}
					rawBytes, bErr := base64.StdEncoding.DecodeString(acc.Data[0])
					if bErr != nil || len(rawBytes) < 64 {
						continue
					}
					owner := onchain.Base58(rawBytes[32:64])
					if owner == "" {
						continue
					}
					h, ok := holdersByOwner[owner]
					if !ok {
						h = &holderAgg{owner: owner, category: "holder", label: shortOsintAddr(owner)}
						holdersByOwner[owner] = h
					}
					h.amountUi += tokenAmts[idx]
				}
			}
		}
	}

	holders := make([]*holderAgg, 0, len(holdersByOwner))
	for _, h := range holdersByOwner {
		if supplyUi > 0 {
			h.pctSupply = (h.amountUi / supplyUi) * 100
		}
		if kName, kCat := osintKnownEntity(h.owner); kName != "" {
			h.label = kName
			if kCat == "burn" || kCat == "lp" || kCat == "cex" {
				h.category = kCat
			}
			h.entity = strings.ToUpper(kCat)
		}
		if h.owner == "1nc1nerator11111111111111111111111111111111" || h.owner == "11111111111111111111111111111111" {
			h.category = "burn"
			h.label = "Burn"
		}
		holders = append(holders, h)
	}
	sort.Slice(holders, func(i, j int) bool {
		return holders[i].amountUi > holders[j].amountUi
	})

	// 4. Tag LPs, CEXs & Burn via Helius Batch Identity + trace Funders / Direct Transfers
	if heliusKey != "" && c == "mainnet-beta" && len(holders) > 0 {
		owners := make([]string, 0, len(holders))
		for _, h := range holders {
			owners = append(owners, h.owner)
		}
		var idResp []struct {
			Address  string   `json:"address"`
			Name     string   `json:"name"`
			Category string   `json:"category"`
			Tags     []string `json:"tags"`
		}
		code, iErr := s.callHeliusWalletJSON(ctx, heliusKey, http.MethodPost, "/v1/wallet/batch-identity", map[string]any{"addresses": owners}, &idResp)
		if iErr == nil {
			credits += 100
			for _, rec := range idResp {
				if h, ok := holdersByOwner[rec.Address]; ok {
					if strings.TrimSpace(rec.Name) != "" {
						h.label = strings.TrimSpace(rec.Name)
					}
					h.entity = strings.TrimSpace(rec.Category)
					low := strings.ToLower(rec.Name + " " + rec.Category + " " + strings.Join(rec.Tags, " "))
					switch {
					case strings.Contains(low, "burn") || strings.Contains(low, "incinerator"):
						h.category = "burn"
					case strings.Contains(low, "raydium") || strings.Contains(low, "orca") || strings.Contains(low, "meteora") || strings.Contains(low, "pool") || strings.Contains(low, "liquidity") || strings.Contains(low, "pump") || strings.Contains(low, "amm"):
						h.category = "lp"
					case strings.Contains(low, "binance") || strings.Contains(low, "coinbase") || strings.Contains(low, "okx") || strings.Contains(low, "bybit") || strings.Contains(low, "kraken") || strings.Contains(low, "cex") || strings.Contains(low, "exchange"):
						h.category = "cex"
					}
				}
			}
		} else if code == http.StatusForbidden || code == http.StatusUnauthorized {
			out.LimitedByPlan = true
		}

		// Trace funded-by & transfers on top regular holders (bounded concurrency)
		if !out.LimitedByPlan {
			maxInspect := 10
			if depth == "deep" {
				maxInspect = 20
			}
			var candidates []*holderAgg
			for _, h := range holders {
				if h.category != "holder" {
					continue
				}
				candidates = append(candidates, h)
				if len(candidates) >= maxInspect {
					break
				}
			}

			var traceMu sync.Mutex
			var rateLimited atomic.Bool
			var sem = make(chan struct{}, 4)
			var wg sync.WaitGroup
			for _, cand := range candidates {
				wg.Add(1)
				go func(h *holderAgg) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					if rateLimited.Load() || ctx.Err() != nil {
						return
					}

					var funded struct {
						Funder string `json:"funder"`
					}
					fc, fe := s.callHeliusWalletJSON(ctx, heliusKey, http.MethodGet, "/v1/wallet/"+url.PathEscape(h.owner)+"/funded-by", nil, &funded)
					if fe == nil && strings.TrimSpace(funded.Funder) != "" {
						traceMu.Lock()
						h.fundedBy = strings.TrimSpace(funded.Funder)
						credits += 100
						traceMu.Unlock()
					} else if fc == http.StatusForbidden {
						traceMu.Lock()
						out.LimitedByPlan = true
						traceMu.Unlock()
						return
					} else if fc == http.StatusTooManyRequests || (fe != nil && strings.Contains(strings.ToLower(fe.Error()), "quota")) {
						rateLimited.Store(true)
						return
					}
					if rateLimited.Load() || ctx.Err() != nil {
						return
					}

					addDirectClusterEdge := func(cp, sig string) {
						cp = strings.TrimSpace(cp)
						if other, exists := holdersByOwner[cp]; exists && other.category == "holder" && cp != h.owner {
							src, dst := h.owner, cp
							if src > dst {
								src, dst = dst, src
							}
							eid := "direct-" + src + "-" + dst
							duplicate := false
							for _, ex := range out.Edges {
								if ex.ID == eid {
									duplicate = true
									break
								}
							}
							if !duplicate {
								out.Edges = append(out.Edges, OsintEdge{
									ID:        eid,
									Source:    h.owner,
									Target:    cp,
									Direction: "cluster",
									EdgeType:  "direct_transfer",
									Label:     "Direct transfer",
									SampleSig: sig,
								})
							}
						}
					}

					if parsedItems, pCode, pErr := s.callHeliusParsedHistory(ctx, rpcURL, h.owner, 15); pErr == nil {
						traceMu.Lock()
						credits += 10
						for _, it := range parsedItems {
							if it.Parsed == nil {
								continue
							}
							for _, nt := range it.Parsed.NativeTransfers {
								if nt.FromUserAccount == h.owner {
									addDirectClusterEdge(nt.ToUserAccount, it.Signature)
								} else if nt.ToUserAccount == h.owner {
									addDirectClusterEdge(nt.FromUserAccount, it.Signature)
								}
							}
							for _, tt := range it.Parsed.TokenTransfers {
								if tt.FromUserAccount == h.owner {
									addDirectClusterEdge(tt.ToUserAccount, it.Signature)
								} else if tt.ToUserAccount == h.owner {
									addDirectClusterEdge(tt.FromUserAccount, it.Signature)
								}
							}
						}
						traceMu.Unlock()
					} else {
						if pCode == http.StatusTooManyRequests || (pErr != nil && strings.Contains(strings.ToLower(pErr.Error()), "quota")) {
							rateLimited.Store(true)
							return
						}
						if shouldFallbackToHeliusWalletTransfers(pCode, pErr) {
							var tfResp struct {
								Data []struct {
									Signature    string `json:"signature"`
									Counterparty string `json:"counterparty"`
								} `json:"data"`
							}
							_, te := s.callHeliusWalletJSON(ctx, heliusKey, http.MethodGet, "/v1/wallet/"+url.PathEscape(h.owner)+"/transfers?limit=15", nil, &tfResp)
							if te == nil {
								traceMu.Lock()
								credits += 100
								for _, tf := range tfResp.Data {
									addDirectClusterEdge(tf.Counterparty, tf.Signature)
								}
								traceMu.Unlock()
							}
						}
					}
				}(cand)
			}
			wg.Wait()
		}
	}

	// Build Same-Funder edges across non-LP/non-CEX holders
	byFunder := map[string][]*holderAgg{}
	for _, h := range holders {
		if h.category == "holder" && h.fundedBy != "" {
			byFunder[h.fundedBy] = append(byFunder[h.fundedBy], h)
		}
	}
	for funderAddr, group := range byFunder {
		if len(group) < 2 {
			continue
		}
		for i := 0; i < len(group)-1; i++ {
			out.Edges = append(out.Edges, OsintEdge{
				ID:        fmt.Sprintf("funder-%s-%d", funderAddr, i),
				Source:    group[i].owner,
				Target:    group[i+1].owner,
				Direction: "cluster",
				EdgeType:  "same_funder",
				Label:     "Same funder (" + shortOsintAddr(funderAddr) + ")",
			})
		}
	}

	// Union-Find connected clusters
	parent := map[string]string{}
	var find func(string) string
	find = func(x string) string {
		p, ok := parent[x]
		if !ok || p == x {
			parent[x] = x
			return x
		}
		parent[x] = find(p)
		return parent[x]
	}
	union := func(a, b string) {
		ra, rb := find(a), find(b)
		if ra != rb {
			parent[rb] = ra
		}
	}
	for _, e := range out.Edges {
		union(e.Source, e.Target)
	}
	comps := map[string][]*holderAgg{}
	for _, h := range holders {
		if h.category != "holder" {
			continue
		}
		root := find(h.owner)
		comps[root] = append(comps[root], h)
	}

	clusterList := make([]TokenClusterGroup, 0)
	cIdx := 0
	for _, mems := range comps {
		if len(mems) < 2 {
			continue
		}
		cid := fmt.Sprintf("cluster-%d", cIdx+1)
		sumPct := 0.0
		memberIDs := make([]string, 0, len(mems))
		sharedFunder := ""
		for _, m := range mems {
			sumPct += m.pctSupply
			memberIDs = append(memberIDs, m.owner)
			if sharedFunder == "" && m.fundedBy != "" {
				sharedFunder = m.fundedBy
			}
		}
		reason := "Direct holder transfers"
		if sharedFunder != "" {
			reason = "Shared funder (" + shortOsintAddr(sharedFunder) + ")"
		}
		clusterList = append(clusterList, TokenClusterGroup{
			ID:           cid,
			Label:        fmt.Sprintf("Cluster #%d", cIdx+1),
			ColorIndex:   cIdx,
			TotalPct:     sumPct,
			HolderCount:  len(mems),
			Reason:       reason,
			SharedFunder: sharedFunder,
			Members:      memberIDs,
		})
		cIdx++
	}
	sort.Slice(clusterList, func(i, j int) bool {
		return clusterList[i].TotalPct > clusterList[j].TotalPct
	})
	for i := range clusterList {
		clusterList[i].ColorIndex = i
		clusterList[i].Label = fmt.Sprintf("Cluster #%d", i+1)
		for _, addr := range clusterList[i].Members {
			if h, ok := holdersByOwner[addr]; ok {
				h.label = clusterList[i].Label + " · " + shortOsintAddr(addr)
				h.category = "holder"
			}
		}
	}
	clusterByOwner := map[string]string{}
	for _, cg := range clusterList {
		out.ConnectedPct += cg.TotalPct
		if cg.TotalPct > out.LargestClusterPct {
			out.LargestClusterPct = cg.TotalPct
		}
		for _, m := range cg.Members {
			clusterByOwner[m] = cg.ID
		}
	}

	// Build Top 10 & LP/Burn KPIs + response nodes
	for idx, h := range holders {
		if idx < 10 {
			out.Top10Pct += h.pctSupply
		}
		if h.category == "lp" || h.category == "burn" {
			out.LPBurnPct += h.pctSupply
		}
		out.Nodes = append(out.Nodes, OsintNode{
			ID:           h.owner,
			Address:      h.owner,
			Label:        h.label,
			Category:     h.category,
			ClusterID:    clusterByOwner[h.owner],
			PctSupply:    h.pctSupply,
			BalanceHuman: fmt.Sprintf("%.2f", h.amountUi),
			EntityType:   h.entity,
			FundedBy:     h.fundedBy,
		})
	}
	out.HolderCount = len(holders)
	out.Clusters = clusterList
	out.CreditsUsed = credits
	if rateLimitedHolders {
		out.LimitedByPlan = true
		out.Note = "Top-holder distribution is temporarily unavailable; try again shortly."
	}
	return out, nil
}

func (s *Store) DetectOSINTAddress(ctx context.Context, rawAddr, cluster string) OsintDetectResponse {
	addr := strings.TrimSpace(rawAddr)
	if addr == "" {
		return OsintDetectResponse{Kind: "unknown"}
	}
	if osintEVMAddrRe.MatchString(addr) {
		return OsintDetectResponse{Address: addr, Kind: "evm_wallet"}
	}
	if _, err := onchain.Key(addr); err != nil {
		return OsintDetectResponse{Address: addr, Kind: "unknown"}
	}
	c := strings.ToLower(strings.TrimSpace(cluster))
	if c != "devnet" {
		c = "mainnet-beta"
	}
	if s.providerFixture {
		if addr == onchain.SOL || addr == onchain.USDC || strings.HasSuffix(addr, "Mint") || strings.HasSuffix(addr, "bLLo") || strings.HasSuffix(addr, "Dt1v") {
			return OsintDetectResponse{Address: addr, Kind: "solana_mint", Cluster: c}
		}
		return OsintDetectResponse{Address: addr, Kind: "solana_wallet", Cluster: c}
	}
	rpcURL, _, resolvedCluster := s.resolveHeliusKeyAndRPC(c)
	acctRaw, err := s.callSolanaOSINTRPC(ctx, rpcURL, "getAccountInfo", []any{addr, map[string]any{"encoding": "base64"}})
	if err == nil {
		var ai struct {
			Value *struct {
				Owner string   `json:"owner"`
				Data  []string `json:"data"`
			} `json:"value"`
		}
		if json.Unmarshal(acctRaw, &ai) == nil && ai.Value != nil && onchain.IsTokenProgram(ai.Value.Owner) && len(ai.Value.Data) > 0 {
			if rawBytes, bErr := base64.StdEncoding.DecodeString(ai.Value.Data[0]); bErr == nil && len(rawBytes) == 82 {
				return OsintDetectResponse{Address: addr, Kind: "solana_mint", Cluster: resolvedCluster}
			}
		}
	}
	return OsintDetectResponse{Address: addr, Kind: "solana_wallet", Cluster: resolvedCluster}
}

func (h *HTTPHandler) handleWalletOSINTAPI(w http.ResponseWriter, r *http.Request, token, rel string) {
	ctx := r.Context()
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.v2Mutation(w, r, token, false) {
		return
	}
	switch rel {
	case "osint/sleuth":
		var req WalletSleuthRequest
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &req) {
			return
		}
		res, err := h.store.SleuthWallet(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case "osint/token-map":
		var req TokenBubbleMapRequest
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &req) {
			return
		}
		res, err := h.store.BuildTokenBubbleMap(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case "osint/detect":
		var req struct {
			Address string `json:"address"`
			Cluster string `json:"cluster,omitempty"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &req) {
			return
		}
		writeJSON(w, 200, h.store.DetectOSINTAddress(ctx, req.Address, req.Cluster))

	default:
		writeError(w, 404, "unknown osint route")
	}
}
