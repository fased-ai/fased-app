package predictions

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	// Canonical Polygon Mainnet (137) Polymarket collateral & conditional token contracts.
	PolygonPUSD           = "0xC011a7E12a19f7B1f670d46F03B03f3342E82DFB" // 6 decimals (Polymarket CLOB V2 collateral)
	PolygonNativeUSDC     = "0x3c499c542cEF5E3811e1192ce70d8cC03d5c3359" // 6 decimals (informational only; not CLOB collateral)
	PolygonCTF            = "0x4D97DCd97eC945f40cF65F87097ACe5EA0476045" // Conditional Tokens Framework (ERC-1155)
	MainnetNegRiskAdapter = "0xd91E80cF2E7be2e162c6513ceD06f1dD0dA35296"

	// Canonical Polygon Amoy Testnet (80002) Polymarket contracts.
	AmoyUSDC           = "0x41E94Eb019C0762f9Bfcf9Fb1E58725BfB0e7582"
	AmoyCTF            = "0x4D97DCd97eC945f40cF65F87097ACe5EA0476045"
	AmoyNegRiskAdapter = "0xd91E80cF2E7be2e162c6513ceD06f1dD0dA35296"

	PolygonDefaultPublicRPC = "https://polygon-bor-rpc.publicnode.com"
	AmoyDefaultPublicRPC    = "https://rpc-amoy.polygon.technology"

	readinessCacheTTL = 15 * time.Second
	minGasPOL         = 0.01
)

// PolygonReadiness reports an EVM wallet's live Polygon balances (POL, collateral, Native USDC)
// and Polymarket CLOB V2 on-chain allowance status across CTF Exchange, NegRisk Exchange, and NegRisk Adapter.
type PolygonReadiness struct {
	PositionAllowance float64 `json:"positionAllowance"`
	PositionApproved  bool    `json:"positionApproved"`

	WalletID               string  `json:"walletId"`
	Address                string  `json:"address"`
	FunderAddress          string  `json:"funderAddress,omitempty"`
	Network                string  `json:"network"`
	ChainID                uint64  `json:"chainId"`
	POLBalance             float64 `json:"polBalance"`
	POLWei                 string  `json:"polWei"`
	CollateralBalance      float64 `json:"collateralBalance"`
	CollateralRaw          string  `json:"collateralRaw"`
	NativeUSDCBalance      float64 `json:"nativeUsdcBalance,omitempty"`
	HasGas                 bool    `json:"hasGas"`
	AllowanceCTF           float64 `json:"allowanceCtf"`
	AllowanceNegRisk       float64 `json:"allowanceNegRisk"`
	AllowanceAdapter       float64 `json:"allowanceAdapter"`
	USDCApproved           bool    `json:"usdcApproved"`
	CTFApproved            bool    `json:"ctfApproved"`
	CTFExchangeApproved    bool    `json:"ctfExchangeApproved"`
	NegRiskExchangeChecked bool    `json:"negRiskExchangeApproved"`
	NegRiskAdapterApproved bool    `json:"negRiskAdapterApproved"`
	NegRiskReady           bool    `json:"negRiskReady"`
	Ready                  bool    `json:"ready"`
	MissingApprovals       int     `json:"missingApprovals"`
	RPCHost                string  `json:"rpcHost,omitempty"`
	Fixture                bool    `json:"fixture,omitempty"`
	CheckedAt              int64   `json:"checkedAt"`
}

type cachedReadiness struct {
	val       PolygonReadiness
	expiresAt time.Time
}

type polygonContractSet struct {
	network         string
	chainID         uint64
	defaultRPC      string
	token           string
	nativeUSDC      string
	ctf             string
	ctfExchange     string
	negRiskExchange string
	negRiskAdapter  string
}

func contractsForPolygonNetwork(network string) (polygonContractSet, error) {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "", "polygon", "mainnet":
		return polygonContractSet{
			network:         "polygon",
			chainID:         PolygonMainnetChainID,
			defaultRPC:      PolygonDefaultPublicRPC,
			token:           PolygonPUSD,
			nativeUSDC:      PolygonNativeUSDC,
			ctf:             PolygonCTF,
			ctfExchange:     "0xE111180000d2663C0091e4f400237545B87B996B",
			negRiskExchange: "0xe2222d279d744050d28e00520010520000310F59",
			negRiskAdapter:  MainnetNegRiskAdapter,
		}, nil
	case "amoy", "testnet":
		return polygonContractSet{
			network:         "amoy",
			chainID:         PolygonAmoyChainID,
			defaultRPC:      AmoyDefaultPublicRPC,
			token:           AmoyUSDC,
			nativeUSDC:      "",
			ctf:             AmoyCTF,
			ctfExchange:     AmoyCTFExchange,
			negRiskExchange: AmoyNegRiskCTFExchange,
			negRiskAdapter:  AmoyNegRiskAdapter,
		}, nil
	default:
		return polygonContractSet{}, fmt.Errorf("unsupported polymarket network %q (want polygon or amoy)", network)
	}
}

// InvalidateReadinessCache drops cached Polygon balance & allowance reads for an EVM address.
func (c *PolymarketClient) InvalidateReadinessCache(address string) {
	addr := strings.ToLower(strings.TrimSpace(address))
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.readinessCache {
		if addr == "" || strings.HasPrefix(k, addr+"|") {
			delete(c.readinessCache, k)
		}
	}
}

// CheckPolygonReadiness queries Polygon balances (POL, collateral, Native USDC) and Polymarket
// collateral + CTF Exchange/NegRisk allowances in a single batched JSON-RPC round trip.
func (c *PolymarketClient) CheckPolygonReadiness(ctx context.Context, walletID, address, network, rpcURL string, negRisk bool, force bool) (PolygonReadiness, error) {
	return c.CheckPolygonReadinessWithFunder(ctx, walletID, address, "", network, rpcURL, negRisk, force)
}

// CheckPolygonReadinessWithFunder checks POL gas on the EOA signer address and collateral/CTF balances &
// allowances on funderAddr (falling back to the EOA signer address when funderAddr is empty).
func (c *PolymarketClient) CheckPolygonReadinessWithFunder(ctx context.Context, walletID, address, funderAddr, network, rpcURL string, negRisk bool, force bool) (PolygonReadiness, error) {
	canonAddr, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return PolygonReadiness{}, fmt.Errorf("invalid EVM address: %w", err)
	}
	collateralAddr := canonAddr
	canonFunder := ""
	if strings.TrimSpace(funderAddr) != "" {
		cf, fErr := venuecrypto.ValidateEthereumAddress(funderAddr)
		if fErr != nil {
			return PolygonReadiness{}, fmt.Errorf("invalid funderAddress: %w", fErr)
		}
		collateralAddr = cf
		canonFunder = cf
	}
	cs, err := contractsForPolygonNetwork(network)
	if err != nil {
		return PolygonReadiness{}, err
	}
	now := c.now().UTC()
	cacheKey := fmt.Sprintf("%s|%s|%d|%t", strings.ToLower(canonAddr), strings.ToLower(collateralAddr), cs.chainID, negRisk)
	if !force {
		c.mu.RLock()
		if entry, ok := c.readinessCache[cacheKey]; ok && now.Before(entry.expiresAt) {
			c.mu.RUnlock()
			out := entry.val
			out.WalletID = strings.TrimSpace(walletID)
			return out, nil
		}
		c.mu.RUnlock()
	}

	if c.fixtureMode {
		out := PolygonReadiness{
			WalletID:               strings.TrimSpace(walletID),
			Address:                canonAddr,
			FunderAddress:          canonFunder,
			Network:                cs.network,
			ChainID:                cs.chainID,
			POLBalance:             1.25,
			POLWei:                 "1250000000000000000",
			CollateralBalance:      250.00,
			CollateralRaw:          "250000000",
			HasGas:                 true,
			AllowanceCTF:           0,
			AllowanceNegRisk:       0,
			AllowanceAdapter:       0,
			USDCApproved:           false,
			CTFApproved:            false,
			CTFExchangeApproved:    false,
			NegRiskExchangeChecked: false,
			NegRiskAdapterApproved: false,
			NegRiskReady:           false,
			Ready:                  false,
			MissingApprovals:       6,
			RPCHost:                "fixture",
			Fixture:                true,
			CheckedAt:              now.Unix(),
		}
		return out, nil
	}

	endpoint := strings.TrimSpace(rpcURL)
	if endpoint == "" {
		endpoint = cs.defaultRPC
	}
	rpcHost := sanitizeRPCHost(endpoint)

	type rpcReq struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Method  string `json:"method"`
		Params  []any  `json:"params"`
	}
	ethCall := func(id int, to, data string) rpcReq {
		return rpcReq{
			JSONRPC: "2.0",
			ID:      id,
			Method:  "eth_call",
			Params:  []any{map[string]string{"to": to, "data": data}, "latest"},
		}
	}

	balOfData := encodeBalanceOfCalldata(collateralAddr)
	batch := []rpcReq{
		{JSONRPC: "2.0", ID: 10, Method: "eth_chainId", Params: []any{}},
		{JSONRPC: "2.0", ID: 1, Method: "eth_getBalance", Params: []any{canonAddr, "latest"}},
		ethCall(2, cs.token, balOfData),
		ethCall(4, cs.token, encodeAllowanceCalldata(collateralAddr, cs.ctfExchange)),
		ethCall(5, cs.token, encodeAllowanceCalldata(collateralAddr, cs.negRiskExchange)),
		ethCall(6, cs.token, encodeAllowanceCalldata(collateralAddr, cs.negRiskAdapter)),
		ethCall(7, cs.ctf, encodeIsApprovedForAllCalldata(collateralAddr, cs.ctfExchange)),
		ethCall(8, cs.ctf, encodeIsApprovedForAllCalldata(collateralAddr, cs.negRiskExchange)),
		ethCall(9, cs.ctf, encodeIsApprovedForAllCalldata(collateralAddr, cs.negRiskAdapter)),
	}
	if cs.nativeUSDC != "" {
		batch = append(batch, ethCall(3, cs.nativeUSDC, balOfData), ethCall(11, cs.token, encodeAllowanceCalldata(collateralAddr, venuecrypto.PositionExchange)), ethCall(12, venuecrypto.PositionManager, encodeIsApprovedForAllCalldata(collateralAddr, venuecrypto.PositionExchange)))
	}

	results, err := c.doEVMBatchRPC(ctx, endpoint, batch)
	if err != nil {
		return PolygonReadiness{}, err
	}

	if parseHexBigUint(results[10]).Cmp(new(big.Int).SetUint64(cs.chainID)) != 0 {
		return PolygonReadiness{}, fmt.Errorf("Polygon RPC chain mismatch")
	}
	polWei := parseHexBigUint(results[1])
	collateralRaw := parseHexBigUint(results[2])
	nativeUsdcRaw := parseHexBigUint(results[3])
	allowCTF := parseHexBigUint(results[4])
	allowNeg := parseHexBigUint(results[5])
	allowAdp := parseHexBigUint(results[6])
	ctfExOK := parseHexBool(results[7])
	negExOK := parseHexBool(results[8])
	negAdpOK := parseHexBool(results[9])

	polBal := bigUnitsToFloat(polWei, 18)
	collateralBal := bigUnitsToFloat(collateralRaw, 6)
	nativeUsdcBal := bigUnitsToFloat(nativeUsdcRaw, 6)
	allowCTFF := bigUnitsToFloatCapped(allowCTF, 6)
	allowNegF := bigUnitsToFloatCapped(allowNeg, 6)
	allowAdpF := bigUnitsToFloatCapped(allowAdp, 6)

	usdcCTFOK := allowCTFF > 0
	usdcNegOK := allowNegF > 0
	usdcAdpOK := allowAdpF > 0

	missing := 0
	for _, ok := range []bool{usdcCTFOK, usdcNegOK, usdcAdpOK, ctfExOK, negExOK, negAdpOK} {
		if !ok {
			missing++
		}
	}

	usdcApproved := usdcCTFOK
	ctfApproved := ctfExOK
	negRiskReady := usdcNegOK && usdcAdpOK && negExOK && negAdpOK
	if negRisk {
		usdcApproved = usdcCTFOK && usdcNegOK && usdcAdpOK
		ctfApproved = ctfExOK && negExOK && negAdpOK
	}
	hasGas := polBal >= minGasPOL

	out := PolygonReadiness{
		WalletID:               strings.TrimSpace(walletID),
		Address:                canonAddr,
		FunderAddress:          canonFunder,
		Network:                cs.network,
		ChainID:                cs.chainID,
		POLBalance:             round4(polBal),
		POLWei:                 polWei.String(),
		CollateralBalance:      collateralBal,
		CollateralRaw:          collateralRaw.String(),
		NativeUSDCBalance:      round2(nativeUsdcBal),
		HasGas:                 hasGas,
		PositionAllowance:      bigUnitsToFloat(parseHexBigUint(results[11]), 6),
		PositionApproved:       parseHexBool(results[12]),
		AllowanceCTF:           allowCTFF,
		AllowanceNegRisk:       allowNegF,
		AllowanceAdapter:       allowAdpF,
		USDCApproved:           usdcApproved,
		CTFApproved:            ctfApproved,
		CTFExchangeApproved:    ctfExOK,
		NegRiskExchangeChecked: negExOK,
		NegRiskAdapterApproved: negAdpOK,
		NegRiskReady:           negRiskReady,
		Ready:                  hasGas && usdcApproved && ctfApproved,
		MissingApprovals:       missing,
		RPCHost:                rpcHost,
		CheckedAt:              now.Unix(),
	}

	c.mu.Lock()
	if c.readinessCache == nil {
		c.readinessCache = make(map[string]cachedReadiness)
	}
	if len(c.readinessCache) > 128 {
		for k, v := range c.readinessCache {
			if now.After(v.expiresAt) {
				delete(c.readinessCache, k)
			}
		}
	}
	c.readinessCache[cacheKey] = cachedReadiness{val: out, expiresAt: now.Add(readinessCacheTTL)}
	c.mu.Unlock()
	return out, nil
}

func (c *PolymarketClient) doEVMBatchRPC(ctx context.Context, endpoint string, batch any) (map[int]string, error) {
	body, err := json.Marshal(batch)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("polygon RPC request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("polygon RPC HTTP %d", resp.StatusCode)
	}
	var items []struct {
		ID     int             `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("decode polygon batch RPC: %w", err)
	}
	if len(items) == 0 {
		return nil, errors.New("polygon RPC returned empty batch response")
	}
	out := make(map[int]string, len(items))
	var firstErr string
	for _, it := range items {
		if it.Error != nil && firstErr == "" {
			firstErr = it.Error.Message
			continue
		}
		var hexStr string
		if json.Unmarshal(it.Result, &hexStr) == nil {
			out[it.ID] = hexStr
		}
	}
	if len(out) == 0 && firstErr != "" {
		return nil, fmt.Errorf("polygon RPC error: %s", firstErr)
	}
	return out, nil
}

func padAddress32Hex(addr string) string {
	clean := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(addr)), "0x")
	if len(clean) > 40 {
		clean = clean[len(clean)-40:]
	}
	return strings.Repeat("0", 64-len(clean)) + clean
}

// balanceOf(address) -> 0x70a08231
func encodeBalanceOfCalldata(owner string) string {
	return "0x70a08231" + padAddress32Hex(owner)
}

// allowance(address,address) -> 0xdd62ed3e
func encodeAllowanceCalldata(owner, spender string) string {
	return "0xdd62ed3e" + padAddress32Hex(owner) + padAddress32Hex(spender)
}

// isApprovedForAll(address,address) -> 0xe985e9c5
func encodeIsApprovedForAllCalldata(owner, operator string) string {
	return "0xe985e9c5" + padAddress32Hex(owner) + padAddress32Hex(operator)
}

func parseHexBigUint(raw string) *big.Int {
	clean := strings.TrimPrefix(strings.TrimSpace(raw), "0x")
	if clean == "" {
		return big.NewInt(0)
	}
	if len(clean)%2 == 1 {
		clean = "0" + clean
	}
	b, err := hex.DecodeString(clean)
	if err != nil {
		return big.NewInt(0)
	}
	return new(big.Int).SetBytes(b)
}

func parseHexBool(raw string) bool {
	return parseHexBigUint(raw).Cmp(big.NewInt(1)) == 0
}

func bigUnitsToFloat(v *big.Int, decimals int) float64 {
	if v == nil || v.Sign() <= 0 {
		return 0
	}
	f := new(big.Float).SetInt(v)
	scale := new(big.Float).SetFloat64(math.Pow10(decimals))
	out, _ := new(big.Float).Quo(f, scale).Float64()
	if math.IsNaN(out) || math.IsInf(out, 0) {
		return 0
	}
	return out
}

func bigUnitsToFloatCapped(v *big.Int, decimals int) float64 {
	if v == nil || v.Sign() <= 0 {
		return 0
	}
	// Cap infinite MaxUint256 approvals cleanly at $1B for JSON/UI display.
	capAtoms := new(big.Int).Mul(big.NewInt(1_000_000_000), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil))
	if v.Cmp(capAtoms) >= 0 {
		return 1_000_000_000
	}
	return bigUnitsToFloat(v, decimals)
}

func sanitizeRPCHost(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return u.Hostname()
}
