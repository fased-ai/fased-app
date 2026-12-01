package custody

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

const (
	SolanaMainnetGenesis = "5eykt4UsFv8P8NJdTREpY1vzqKqZKvdpKuc147dw2N9d"
	SolanaDevnetGenesis  = "EtWTRABZaYq6iMfeYKouRu166VU2xqa1wcaWoxPkrZBG"
	SolanaTestnetGenesis = "4uhcVJyU9pJkvQyS88uRDiswHXSCkY3zQawwpjk2NsNY"

	OfficialMainnetRPC = "https://api.mainnet-beta.solana.com"
	OfficialDevnetRPC  = "https://api.devnet.solana.com"
	OfficialTestnetRPC = "https://api.testnet.solana.com"

	maxWitnessSlotSkew = 250

	// maxSolanaRPCResponseBytes matches WEN's 4 MiB RPC transport cap so full BPF ProgramData
	// ELFs (641-644 KiB raw / ~860 KiB base64) and 100-account batches never truncate.
	maxSolanaRPCResponseBytes = 4 * 1024 * 1024
)

var (
	rpcSecretRedactRe     = regexp.MustCompile(`(?i)((?:api[-_]?key|token|secret|auth|password)=)[^\s&"';]+`)
	rpcPathSecretRedactRe = regexp.MustCompile(`(?i)(/(?:v2|v3|apikey|token)/)[A-Za-z0-9_-]{12,}`)

	pooledTransportOnce     sync.Once
	pooledPublicTransport   *http.Transport
	pooledLoopbackTransport *http.Transport
)

func getPooledRPCTransport(rpcURL string) *http.Transport {
	pooledTransportOnce.Do(func() {
		pooledPublicTransport = NewSafeTransport(false)
		pooledLoopbackTransport = NewSafeTransport(true)
	})
	if isLoopbackURL(rpcURL) {
		return pooledLoopbackTransport
	}
	return pooledPublicTransport
}

func scrubRPCSecrets(msg string) string {
	if msg == "" {
		return msg
	}
	redacted := rpcSecretRedactRe.ReplaceAllString(msg, "${1}REDACTED")
	return rpcPathSecretRedactRe.ReplaceAllString(redacted, "${1}REDACTED")
}

// ValidateSolanaRPCURL enforces strict HTTPS/SSRF rules (allowing loopback HTTP for local testing only).
func ValidateSolanaRPCURL(raw string) (canonicalURL string, hostOnly string, err error) {
	return ValidateSolanaRPCURLWithOptions(raw, true)
}

// ValidateSolanaRPCURLWithOptions enforces strict HTTPS/SSRF rules and only allows loopback URLs when allowLoopback is true.
func ValidateSolanaRPCURLWithOptions(raw string, allowLoopback bool) (canonicalURL string, hostOnly string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", errors.New("Solana RPC URL is required")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return "", "", errors.New("invalid Solana RPC URL")
	}
	if parsed.User != nil {
		return "", "", errors.New("RPC URL must not contain userinfo")
	}
	if parsed.Fragment != "" {
		return "", "", errors.New("RPC URL must not contain fragments")
	}
	hostname := strings.ToLower(parsed.Hostname())
	isLoopback := isLoopbackHostname(hostname)
	if isLoopback && !allowLoopback {
		return "", "", errors.New("loopback Solana RPC URLs are disabled in production (enable --allow-loopback-rpc for localnet)")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && !(scheme == "http" && isLoopback) {
		return "", "", errors.New("Solana RPC URL must use HTTPS (or loopback HTTP for localnet)")
	}
	if ip, ipErr := netip.ParseAddr(hostname); ipErr == nil {
		if !isLoopback && !IsPublicUnicastIP(ip) {
			return "", "", errors.New("RPC URL cannot target private, CGNAT, link-local, multicast, or unspecified IPs")
		}
	}
	parsed.Scheme = scheme
	hostOnly = parsed.Scheme + "://" + parsed.Host
	return parsed.String(), hostOnly, nil
}

// ResolveClusterFromGenesis maps Solana genesis hashes to cluster names.
func ResolveClusterFromGenesis(genesis string) string {
	switch strings.TrimSpace(genesis) {
	case SolanaMainnetGenesis:
		return "mainnet-beta"
	case SolanaDevnetGenesis:
		return "devnet"
	case SolanaTestnetGenesis:
		return "testnet"
	default:
		return "custom"
	}
}

// WitnessOriginForCluster returns the official Solana RPC witness for verified clusters.
func WitnessOriginForCluster(cluster string) string {
	switch cluster {
	case "mainnet-beta":
		return OfficialMainnetRPC
	case "devnet":
		return OfficialDevnetRPC
	case "testnet":
		return OfficialTestnetRPC
	default:
		return ""
	}
}

func sanitizeRPCError(err error, rpcURL string) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		host := "rpc"
		if u, pErr := url.Parse(rpcURL); pErr == nil && u.Host != "" {
			host = u.Scheme + "://" + u.Host
		}
		return fmt.Errorf("%s %s: %v", ue.Op, host, ue.Err)
	}
	return err
}

func parseRetryAfter(val string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(val)
	if raw == "" {
		return fallback
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
		d := time.Duration(secs) * time.Second
		if d < 150*time.Millisecond {
			return 150 * time.Millisecond
		}
		if d > 1500*time.Millisecond {
			return 1500 * time.Millisecond
		}
		return d
	}
	return fallback
}

type rpcCallError struct {
	Code    int
	Message string
}

func (e *rpcCallError) Error() string {
	return fmt.Sprintf("RPC error %d: %s", e.Code, e.Message)
}

// isPreflightRejectedError returns true ONLY for synchronous Solana JSON-RPC -32002
// preflight simulation rejections, where the RPC node guarantees the transaction was
// never forwarded to the cluster. Network errors, HTTP 429/5xx, and timeouts return false.
func isPreflightRejectedError(err error) bool {
	var re *rpcCallError
	return errors.As(err, &re) && re.Code == -32002
}

func isBlockhashNotFoundPreflight(err error) bool {
	var re *rpcCallError
	if !errors.As(err, &re) || re.Code != -32002 {
		return false
	}
	return strings.Contains(strings.ToLower(re.Message), "blockhash not found")
}

func rpcJSONCall(ctx context.Context, transport http.RoundTripper, rpcURL, method string, params any, resultOut any) (int64, error) {
	if transport == nil {
		transport = getPooledRPCTransport(rpcURL)
	}
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		return 0, err
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("RPC redirects blocked")
		},
	}
	// Bounded retry on 429/503 or JSON-RPC rate-limit (-32016/-32005) for read/prepare calls only (never sendTransaction).
	maxAttempts := 3
	if method == "sendTransaction" {
		maxAttempts = 1
	}
	backoffs := []time.Duration{250 * time.Millisecond, 600 * time.Millisecond}
	var lastLatency int64
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		req, rErr := http.NewRequestWithContext(ctx, http.MethodPost, rpcURL, strings.NewReader(string(payload)))
		if rErr != nil {
			return 0, sanitizeRPCError(rErr, rpcURL)
		}
		req.Header.Set("Content-Type", "application/json")
		start := time.Now()
		resp, doErr := client.Do(req)
		if doErr != nil {
			lastErr = sanitizeRPCError(doErr, rpcURL)
			if attempt+1 < maxAttempts && ctx.Err() == nil {
				wait := backoffs[min(attempt, len(backoffs)-1)]
				select {
				case <-time.After(wait):
					continue
				case <-ctx.Done():
					return lastLatency, ctx.Err()
				}
			}
			return lastLatency, lastErr
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxSolanaRPCResponseBytes))
		_ = resp.Body.Close()
		lastLatency = time.Since(start).Milliseconds()
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
			lastErr = fmt.Errorf("RPC HTTP %d", resp.StatusCode)
			if attempt+1 < maxAttempts && ctx.Err() == nil {
				wait := parseRetryAfter(resp.Header.Get("Retry-After"), backoffs[min(attempt, len(backoffs)-1)])
				select {
				case <-time.After(wait):
					continue
				case <-ctx.Done():
					return lastLatency, ctx.Err()
				}
			}
			return lastLatency, lastErr
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return lastLatency, fmt.Errorf("RPC HTTP %d", resp.StatusCode)
		}
		var env struct {
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if uErr := json.Unmarshal(raw, &env); uErr != nil {
			return lastLatency, errors.New("invalid JSON-RPC response")
		}
		if env.Error != nil {
			lastErr = &rpcCallError{
				Code:    env.Error.Code,
				Message: scrubRPCSecrets(env.Error.Message),
			}
			if (env.Error.Code == -32016 || env.Error.Code == -32005) && attempt+1 < maxAttempts && ctx.Err() == nil {
				wait := backoffs[min(attempt, len(backoffs)-1)]
				select {
				case <-time.After(wait):
					continue
				case <-ctx.Done():
					return lastLatency, ctx.Err()
				}
			}
			return lastLatency, lastErr
		}
		if resultOut != nil {
			if dErr := json.Unmarshal(env.Result, resultOut); dErr != nil {
				return lastLatency, fmt.Errorf("decode RPC result: %w", dErr)
			}
		}
		return lastLatency, nil
	}
	return lastLatency, lastErr
}

// VerifyAndPinRPC verifies genesis hash and slot freshness against an independent witness RPC
// whenever available, refusing any cluster change or forked/stale primary.
func VerifyAndPinRPC(ctx context.Context, transport http.RoundTripper, primaryURL, fallbackURL, expectedGenesis string, fixtureMode bool) (WalletRPCStatus, string, string, error) {
	canonPrimary, primaryHost, err := ValidateSolanaRPCURL(primaryURL)
	if err != nil {
		return WalletRPCStatus{}, "", "", err
	}
	var canonFallback, fallbackHost string
	if strings.TrimSpace(fallbackURL) != "" {
		cf, fh, fErr := ValidateSolanaRPCURL(fallbackURL)
		if fErr != nil {
			return WalletRPCStatus{}, "", "", fErr
		}
		if fh == primaryHost {
			return WalletRPCStatus{}, "", "", errors.New("fallback execution RPC must use a distinct origin")
		}
		canonFallback = cf
		fallbackHost = fh
	}

	var genesis string
	var latency int64
	if fixtureMode && transport == nil {
		if strings.Contains(strings.ToLower(canonPrimary), "devnet") {
			genesis = SolanaDevnetGenesis
		} else {
			genesis = SolanaMainnetGenesis
		}
		latency = 4
	} else {
		lat, gErr := rpcJSONCall(ctx, transport, canonPrimary, "getGenesisHash", []any{}, &genesis)
		if gErr != nil {
			return WalletRPCStatus{}, "", "", fmt.Errorf("primary RPC genesis check failed: %w", gErr)
		}
		latency = lat
	}
	if expectedGenesis != "" && genesis != expectedGenesis {
		return WalletRPCStatus{}, "", "", fmt.Errorf("RPC genesis hash %s does not match wallet pinned cluster %s", genesis, expectedGenesis)
	}

	cluster := ResolveClusterFromGenesis(genesis)
	witnessOrigin := WitnessOriginForCluster(cluster)
	witnessStatus := "custom"
	if witnessOrigin != "" && primaryHost == witnessOrigin {
		witnessStatus = "self-public-no-witness"
	}

	if canonFallback != "" && !(fixtureMode && transport == nil) {
		var fbGenesis string
		if _, fbErr := rpcJSONCall(ctx, transport, canonFallback, "getGenesisHash", []any{}, &fbGenesis); fbErr != nil {
			return WalletRPCStatus{}, "", "", fmt.Errorf("fallback RPC genesis check failed: %w", fbErr)
		}
		if fbGenesis != genesis {
			return WalletRPCStatus{}, "", "", errors.New("fallback RPC genesis hash disagrees with primary execution RPC")
		}
	}

	// Real independent witness verification: compare genesis hash and live slot skew.
	witnessTarget := ""
	witnessExplicit := false
	if canonFallback != "" {
		witnessTarget = canonFallback
		witnessExplicit = true
	} else if witnessOrigin != "" && primaryHost != witnessOrigin {
		witnessTarget = witnessOrigin
	}
	if witnessTarget != "" && !(fixtureMode && transport == nil) {
		wCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		var wGenesis string
		if _, wErr := rpcJSONCall(wCtx, transport, witnessTarget, "getGenesisHash", []any{}, &wGenesis); wErr != nil {
			if witnessExplicit {
				return WalletRPCStatus{}, "", "", fmt.Errorf("witness RPC check failed: %w", wErr)
			}
			witnessStatus = "witness-unreachable"
		} else if wGenesis != genesis {
			return WalletRPCStatus{}, "", "", fmt.Errorf("witness RPC genesis %s disagrees with primary %s", wGenesis, genesis)
		} else {
			var pSlot, wSlot uint64
			_, pErr := rpcJSONCall(wCtx, transport, canonPrimary, "getSlot", []any{}, &pSlot)
			_, wSlotErr := rpcJSONCall(wCtx, transport, witnessTarget, "getSlot", []any{}, &wSlot)
			if pErr != nil || wSlotErr != nil {
				if witnessExplicit {
					return WalletRPCStatus{}, "", "", errors.New("witness slot freshness check failed")
				}
				witnessStatus = "slot-unverified"
			} else {
				diff := pSlot - wSlot
				if wSlot > pSlot {
					diff = wSlot - pSlot
				}
				if diff > maxWitnessSlotSkew {
					return WalletRPCStatus{}, "", "", fmt.Errorf("primary RPC slot (%d) diverged from witness slot (%d) by %d slots", pSlot, wSlot, diff)
				}
				witnessStatus = "verified"
			}
		}
	} else if fixtureMode && witnessOrigin != "" && primaryHost != witnessOrigin {
		witnessStatus = "verified"
	}

	return WalletRPCStatus{
		Configured:    true,
		Host:          primaryHost,
		Cluster:       cluster,
		GenesisHash:   genesis,
		WitnessHost:   witnessOrigin,
		WitnessStatus: witnessStatus,
		FallbackHost:  fallbackHost,
		LatencyMs:     latency,
		Version:       1,
	}, canonPrimary, canonFallback, nil
}

func simulateRPCMessage(ctx context.Context, transport http.RoundTripper, rpcURL string, unsignedPacket []byte) (bool, string) {
	b64 := base64.StdEncoding.EncodeToString(unsignedPacket)
	var out struct {
		Value struct {
			Err any `json:"err"`
		} `json:"value"`
	}
	_, err := rpcJSONCall(ctx, transport, rpcURL, "simulateTransaction", []any{
		b64,
		map[string]any{
			"encoding":   "base64",
			"sigVerify":  false,
			"commitment": "processed",
		},
	}, &out)
	if err != nil {
		return false, err.Error()
	}
	if out.Value.Err != nil {
		b, _ := json.Marshal(out.Value.Err)
		return false, string(b)
	}
	return true, ""
}

const (
	jitoBlockEngineTxURL = "https://mainnet.block-engine.jito.wtf/api/v1/transactions?bundleOnly=true"
	heliusSenderFastURL  = "https://sender.helius-rpc.com/fast"
)

func sendSignedRPCTxWithMEV(ctx context.Context, transport http.RoundTripper, rpcURL, cluster, mevMode string, signedPacket []byte) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(mevMode))
	cl := strings.ToLower(strings.TrimSpace(cluster))
	if cl == "mainnet-beta" && (mode == "jito_turbo" || mode == "helius_sender") {
		b64 := base64.StdEncoding.EncodeToString(signedPacket)
		targetURL := jitoBlockEngineTxURL
		params := []any{b64, map[string]any{"encoding": "base64"}}
		if mode == "helius_sender" {
			targetURL = heliusSenderFastURL
			params = []any{b64, map[string]any{"encoding": "base64", "skipPreflight": true, "maxRetries": 0}}
		}
		var mevSig string
		if _, err := rpcJSONCall(ctx, transport, targetURL, "sendTransaction", params, &mevSig); err == nil && strings.TrimSpace(mevSig) != "" {
			return strings.TrimSpace(mevSig), nil
		}
		// If MEV relay rejects or times out before forwarding, fall back cleanly to the wallet's primary RPC.
	}
	return sendSignedRPCTx(ctx, transport, rpcURL, signedPacket)
}

func sendSignedRPCTx(ctx context.Context, transport http.RoundTripper, rpcURL string, signedPacket []byte) (string, error) {
	b64 := base64.StdEncoding.EncodeToString(signedPacket)
	params := []any{
		b64,
		map[string]any{
			"encoding":            "base64",
			"preflightCommitment": "processed",
			"maxRetries":          2,
		},
	}
	var sig string
	_, err := rpcJSONCall(ctx, transport, rpcURL, "sendTransaction", params, &sig)
	// Load-balanced RPC backends can briefly lag 1-2 slots right after getLatestBlockhash("confirmed"),
	// returning synchronous -32002 "Blockhash not found" before forwarding. Retrying the exact same
	// signed transaction bytes once after 300ms is strictly idempotent (identical tx signature).
	if isBlockhashNotFoundPreflight(err) && ctx.Err() == nil {
		select {
		case <-time.After(300 * time.Millisecond):
			sig = ""
			_, err = rpcJSONCall(ctx, transport, rpcURL, "sendTransaction", params, &sig)
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return sig, err
}

func checkSignatureStatusRPC(ctx context.Context, transport http.RoundTripper, rpcURL, sig string) (string, string, error) {
	var out struct {
		Value []*struct {
			ConfirmationStatus string `json:"confirmationStatus"`
			Err                any    `json:"err"`
		} `json:"value"`
	}
	_, err := rpcJSONCall(ctx, transport, rpcURL, "getSignatureStatuses", []any{
		[]string{sig},
		map[string]any{"searchTransactionHistory": true},
	}, &out)
	if err != nil {
		return LedgerUnknown, err.Error(), err
	}
	if len(out.Value) == 0 || out.Value[0] == nil || (out.Value[0].ConfirmationStatus == "" && out.Value[0].Err == nil) {
		return LedgerUnknown, "transaction not yet observed on chain", nil
	}
	if out.Value[0].Err != nil {
		b, _ := json.Marshal(out.Value[0].Err)
		return LedgerFailed, string(b), nil
	}
	if out.Value[0].ConfirmationStatus == "confirmed" || out.Value[0].ConfirmationStatus == "finalized" {
		return LedgerConfirmed, "", nil
	}
	return LedgerBroadcast, "", nil
}

// checkBlockhashExpiredRPC returns true only when finalized block height has passed
// lastValidBlockHeight AND isBlockhashValid(finalized) confirms the blockhash is expired.
func checkBlockhashExpiredRPC(ctx context.Context, transport http.RoundTripper, rpcURL, blockhash string, lastValidBlockHeight uint64) (bool, error) {
	if strings.TrimSpace(blockhash) == "" || lastValidBlockHeight == 0 {
		return false, nil
	}
	var height uint64
	if _, err := rpcJSONCall(ctx, transport, rpcURL, "getBlockHeight", []any{map[string]string{"commitment": "finalized"}}, &height); err != nil {
		return false, err
	}
	if height <= lastValidBlockHeight {
		return false, nil
	}
	var validResp struct {
		Value bool `json:"value"`
	}
	if _, err := rpcJSONCall(ctx, transport, rpcURL, "isBlockhashValid", []any{blockhash, map[string]string{"commitment": "finalized"}}, &validResp); err != nil {
		return false, err
	}
	return !validResp.Value, nil
}

const (
	solanaALTProgramID                  = "AddressLookupTab1e1111111111111111111111111"
	solanaALTHeaderBytes                = 56
	minCongestedPriorityFeeMicroLamport = 5_000
	maxPriorityFeeMicroLamport          = 50_000
	priorityFeeCacheTTL                 = 15 * time.Second
)

type cachedPriorityFee struct {
	microLamports uint64
	expiresAt     time.Time
}

var (
	priorityFeeCacheMu sync.Mutex
	priorityFeeCache   = map[string]cachedPriorityFee{}
)

// DecodeAddressLookupTableData validates and decodes an active Solana AddressLookupTab1e
// account payload (type == 1, deactivation_slot == u64::MAX, <= 256 addresses).
func DecodeAddressLookupTableData(raw []byte) ([]string, error) {
	if len(raw) < solanaALTHeaderBytes || (len(raw)-solanaALTHeaderBytes)%32 != 0 {
		return nil, errors.New("invalid on-chain ALT data layout")
	}
	if binary.LittleEndian.Uint32(raw[0:4]) != 1 || binary.LittleEndian.Uint64(raw[4:12]) != math.MaxUint64 {
		return nil, errors.New("ALT is uninitialized or deactivating")
	}
	count := (len(raw) - solanaALTHeaderBytes) / 32
	if count > 256 {
		return nil, fmt.Errorf("ALT exceeds 256 entries (%d)", count)
	}
	addrs := make([]string, count)
	for pos := 0; pos < count; pos++ {
		offset := solanaALTHeaderBytes + pos*32
		addrs[pos] = Base58Encode(raw[offset : offset+32])
	}
	return addrs, nil
}

// verifyAddressLookupTablesRPC fetches each referenced Address Lookup Table account from the
// wallet's pinned execution RPC and verifies every caller-supplied address matches the actual
// on-chain table contents byte-for-byte, preventing v0 ALT account substitution.
func verifyAddressLookupTablesRPC(ctx context.Context, transport http.RoundTripper, rpcURL string, tables []onchain.AddressLookupTable) error {
	for _, tbl := range tables {
		if _, _, err := ValidateSolanaPublicAddress(tbl.AccountKey); err != nil {
			return fmt.Errorf("invalid ALT account key %q", tbl.AccountKey)
		}
		var out struct {
			Value *struct {
				Owner      string   `json:"owner"`
				Executable bool     `json:"executable"`
				Data       []string `json:"data"`
			} `json:"value"`
		}
		if _, err := rpcJSONCall(ctx, transport, rpcURL, "getAccountInfo", []any{
			tbl.AccountKey,
			map[string]any{"encoding": "base64", "commitment": "confirmed"},
		}, &out); err != nil {
			return fmt.Errorf("verify ALT %s failed: %w", tbl.AccountKey, err)
		}
		if out.Value == nil || out.Value.Owner != solanaALTProgramID || out.Value.Executable || len(out.Value.Data) < 1 || (len(out.Value.Data) >= 2 && out.Value.Data[1] != "base64") {
			return fmt.Errorf("ALT %s is missing, executable, or not owned by AddressLookupTable program", tbl.AccountKey)
		}
		raw, err := base64.StdEncoding.DecodeString(out.Value.Data[0])
		if err != nil || len(raw) < solanaALTHeaderBytes || (len(raw)-solanaALTHeaderBytes)%32 != 0 {
			return fmt.Errorf("ALT %s has invalid on-chain data layout", tbl.AccountKey)
		}
		// Verify Solana AddressLookupTableState header: type == 1 (LookupTable) and active (deactivation_slot == u64::MAX).
		if binary.LittleEndian.Uint32(raw[0:4]) != 1 || binary.LittleEndian.Uint64(raw[4:12]) != math.MaxUint64 {
			return fmt.Errorf("ALT %s is uninitialized or deactivating", tbl.AccountKey)
		}
		onchainCount := (len(raw) - solanaALTHeaderBytes) / 32
		if len(tbl.Addresses) > onchainCount {
			return fmt.Errorf("ALT %s caller address count (%d) exceeds on-chain table (%d)", tbl.AccountKey, len(tbl.Addresses), onchainCount)
		}
		for pos, expectedAddr := range tbl.Addresses {
			offset := solanaALTHeaderBytes + pos*32
			actualAddr := Base58Encode(raw[offset : offset+32])
			if actualAddr != expectedAddr {
				return fmt.Errorf("ALT %s index %d mismatch: caller=%s onchain=%s", tbl.AccountKey, pos, expectedAddr, actualAddr)
			}
		}
	}
	return nil
}

// estimatePriorityFeeRPC queries recent prioritization fees matching WEN's bounded fee policy:
// returns 0 when uncongested/all-zero/error, or P75 clamped to [5_000, 50_000] micro-lamports/CU
// when congested, cached for 15s per (rpcURL, accounts).
func estimatePriorityFeeRPC(ctx context.Context, transport http.RoundTripper, rpcURL string, accounts ...string) uint64 {
	cleanAccts := make([]string, 0, len(accounts))
	for _, a := range accounts {
		if t := strings.TrimSpace(a); t != "" {
			cleanAccts = append(cleanAccts, t)
		}
	}
	urlSum := sha256.Sum256([]byte(rpcURL))
	cacheKey := hex.EncodeToString(urlSum[:8]) + "|" + strings.Join(cleanAccts, ",")
	useCache := transport == nil || transport == pooledPublicTransport || transport == pooledLoopbackTransport
	if useCache {
		now := time.Now()
		priorityFeeCacheMu.Lock()
		if hit, ok := priorityFeeCache[cacheKey]; ok && now.Before(hit.expiresAt) {
			priorityFeeCacheMu.Unlock()
			return hit.microLamports
		}
		priorityFeeCacheMu.Unlock()
	}

	var fees []struct {
		PrioritizationFee uint64 `json:"prioritizationFee"`
	}
	if _, err := rpcJSONCall(ctx, transport, rpcURL, "getRecentPrioritizationFees", []any{cleanAccts}, &fees); err != nil || len(fees) == 0 {
		return 0
	}
	vals := make([]uint64, 0, len(fees))
	for _, f := range fees {
		if f.PrioritizationFee > 0 {
			vals = append(vals, f.PrioritizationFee)
		}
	}
	var result uint64
	if len(vals) > 0 {
		slices.Sort(vals)
		p75 := vals[((len(vals)-1)*3)/4]
		if p75 < minCongestedPriorityFeeMicroLamport {
			result = minCongestedPriorityFeeMicroLamport
		} else if p75 > maxPriorityFeeMicroLamport {
			result = maxPriorityFeeMicroLamport
		} else {
			result = p75
		}
	}
	if useCache {
		priorityFeeCacheMu.Lock()
		if len(priorityFeeCache) > 64 {
			clear(priorityFeeCache)
		}
		priorityFeeCache[cacheKey] = cachedPriorityFee{
			microLamports: result,
			expiresAt:     time.Now().Add(priorityFeeCacheTTL),
		}
		priorityFeeCacheMu.Unlock()
	}
	return result
}

// isHeliusRPCHost reports whether rpcURL points to a Helius RPC endpoint supporting DAS.
func isHeliusRPCHost(rpcURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rpcURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return strings.HasSuffix(host, ".helius-rpc.com") || host == "helius-rpc.com"
}

type dasBalanceSnapshot struct {
	Lamports    uint64
	SOLPriceUSD float64
	SOLValueUSD float64
	Tokens      []TokenBalance
	LatencyMs   int64
}

// fetchDASAssetsRPC uses Helius DAS getAssetsByOwner to retrieve native SOL, SPL, Token-2022,
// metadata, and USD pricing in a single JSON-RPC call.
func fetchDASAssetsRPC(ctx context.Context, transport http.RoundTripper, rpcURL, ownerPubkey string) (dasBalanceSnapshot, error) {
	return fetchDASAssetsRPCWithOptions(ctx, transport, rpcURL, ownerPubkey, false)
}

func fetchDASAssetsRPCWithOptions(ctx context.Context, transport http.RoundTripper, rpcURL, ownerPubkey string, includeZero bool) (dasBalanceSnapshot, error) {
	var out struct {
		NativeBalance *struct {
			Lamports    uint64  `json:"lamports"`
			PricePerSOL float64 `json:"price_per_sol"`
			TotalPrice  float64 `json:"total_price"`
		} `json:"nativeBalance"`
		Items []struct {
			ID        string `json:"id"`
			Interface string `json:"interface"`
			Content   struct {
				Metadata struct {
					Name   string `json:"name"`
					Symbol string `json:"symbol"`
				} `json:"metadata"`
				Links struct {
					Image string `json:"image"`
				} `json:"links"`
			} `json:"content"`
			TokenInfo *struct {
				Symbol       string `json:"symbol"`
				Balance      uint64 `json:"balance"`
				Decimals     uint8  `json:"decimals"`
				TokenProgram string `json:"token_program"`
				PriceInfo    *struct {
					PricePerToken float64 `json:"price_per_token"`
					TotalPrice    float64 `json:"total_price"`
				} `json:"price_info"`
			} `json:"token_info"`
		} `json:"items"`
	}
	lat, err := rpcJSONCall(ctx, transport, rpcURL, "getAssetsByOwner", map[string]any{
		"ownerAddress": ownerPubkey,
		"page":         1,
		"limit":        200,
		"displayOptions": map[string]bool{
			"showFungible":      true,
			"showNativeBalance": true,
			"showZeroBalance":   includeZero,
		},
	}, &out)
	if err != nil {
		return dasBalanceSnapshot{}, err
	}
	if out.NativeBalance == nil {
		return dasBalanceSnapshot{}, errors.New("DAS response omitted nativeBalance")
	}
	byMint := make(map[string]*TokenBalance)
	for _, item := range out.Items {
		if item.TokenInfo == nil || (!includeZero && item.TokenInfo.Balance == 0) {
			continue
		}
		iface := strings.TrimSpace(item.Interface)
		if iface != "" && iface != "FungibleToken" && iface != "FungibleAsset" {
			continue
		}
		mint := strings.TrimSpace(item.ID)
		if mint == "" || mint == onchain.SOL {
			continue
		}
		prog := "spl"
		if strings.TrimSpace(item.TokenInfo.TokenProgram) == SolanaToken2022 {
			prog = "token-2022"
		}
		sym := strings.TrimSpace(item.TokenInfo.Symbol)
		if sym == "" {
			sym = strings.TrimSpace(item.Content.Metadata.Symbol)
		}
		name := strings.TrimSpace(item.Content.Metadata.Name)
		img := strings.TrimSpace(item.Content.Links.Image)
		var priceUSD, valUSD float64
		if item.TokenInfo.PriceInfo != nil {
			if !math.IsNaN(item.TokenInfo.PriceInfo.PricePerToken) && item.TokenInfo.PriceInfo.PricePerToken > 0 {
				priceUSD = item.TokenInfo.PriceInfo.PricePerToken
			}
			if !math.IsNaN(item.TokenInfo.PriceInfo.TotalPrice) && item.TokenInfo.PriceInfo.TotalPrice > 0 {
				valUSD = item.TokenInfo.PriceInfo.TotalPrice
			}
		}
		if cur, ok := byMint[mint]; ok {
			cur.AmountRaw += item.TokenInfo.Balance
			cur.AmountHuman = FormatRawAmount(cur.AmountRaw, cur.Decimals)
			if cur.PriceUSD > 0 {
				cur.ValueUSD = (float64(cur.AmountRaw) / math.Pow10(int(cur.Decimals))) * cur.PriceUSD
			} else if valUSD > 0 {
				cur.ValueUSD += valUSD
			}
		} else {
			if valUSD == 0 && priceUSD > 0 {
				valUSD = (float64(item.TokenInfo.Balance) / math.Pow10(int(item.TokenInfo.Decimals))) * priceUSD
			}
			byMint[mint] = &TokenBalance{
				Mint:         mint,
				TokenProgram: prog,
				AmountRaw:    item.TokenInfo.Balance,
				Decimals:     item.TokenInfo.Decimals,
				AmountHuman:  FormatRawAmount(item.TokenInfo.Balance, item.TokenInfo.Decimals),
				Symbol:       sym,
				Name:         name,
				LogoURI:      img,
				PriceUSD:     priceUSD,
				ValueUSD:     valUSD,
			}
		}
	}
	tokens := make([]TokenBalance, 0, len(byMint))
	for _, tb := range byMint {
		tokens = append(tokens, *tb)
	}
	slices.SortFunc(tokens, func(a, b TokenBalance) int {
		if a.ValueUSD != b.ValueUSD {
			if a.ValueUSD > b.ValueUSD {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Mint, b.Mint)
	})
	solPrice := out.NativeBalance.PricePerSOL
	if math.IsNaN(solPrice) || solPrice < 0 {
		solPrice = 0
	}
	solVal := out.NativeBalance.TotalPrice
	if (math.IsNaN(solVal) || solVal <= 0) && solPrice > 0 {
		solVal = (float64(out.NativeBalance.Lamports) / 1e9) * solPrice
	}
	return dasBalanceSnapshot{
		Lamports:    out.NativeBalance.Lamports,
		SOLPriceUSD: solPrice,
		SOLValueUSD: solVal,
		Tokens:      tokens,
		LatencyMs:   lat,
	}, nil
}

// fetchTokenProgramBalancesRPC queries accounts for one token program (SPL or Token-2022).
// When includeZero is true, 0-balance ATAs are retained so rent-reclaim scans can close them.
func fetchTokenProgramBalancesRPC(ctx context.Context, transport http.RoundTripper, rpcURL, ownerPubkey, programID, progLabel string, includeZero bool) ([]TokenBalance, error) {
	var out struct {
		Value []struct {
			Account struct {
				Data struct {
					Parsed struct {
						Info struct {
							Mint        string `json:"mint"`
							TokenAmount struct {
								Amount         string `json:"amount"`
								Decimals       uint8  `json:"decimals"`
								UIAmountString string `json:"uiAmountString"`
							} `json:"tokenAmount"`
						} `json:"info"`
					} `json:"parsed"`
				} `json:"data"`
			} `json:"account"`
		} `json:"value"`
	}
	if _, err := rpcJSONCall(ctx, transport, rpcURL, "getTokenAccountsByOwner", []any{
		ownerPubkey,
		map[string]string{"programId": programID},
		map[string]string{"encoding": "jsonParsed"},
	}, &out); err != nil {
		return nil, err
	}
	byMint := make(map[string]*TokenBalance)
	for _, item := range out.Value {
		info := item.Account.Data.Parsed.Info
		if info.Mint == "" {
			continue
		}
		amt, pErr := strconv.ParseUint(strings.TrimSpace(info.TokenAmount.Amount), 10, 64)
		if pErr != nil || (!includeZero && amt == 0) {
			continue
		}
		if cur, ok := byMint[info.Mint]; ok {
			cur.AmountRaw += amt
			cur.AmountHuman = FormatRawAmount(cur.AmountRaw, cur.Decimals)
		} else {
			human := strings.TrimSpace(info.TokenAmount.UIAmountString)
			if human == "" {
				human = FormatRawAmount(amt, info.TokenAmount.Decimals)
			}
			byMint[info.Mint] = &TokenBalance{
				Mint:         info.Mint,
				TokenProgram: progLabel,
				AmountRaw:    amt,
				Decimals:     info.TokenAmount.Decimals,
				AmountHuman:  human,
			}
		}
	}
	tokens := make([]TokenBalance, 0, len(byMint))
	for _, tb := range byMint {
		tokens = append(tokens, *tb)
	}
	return tokens, nil
}

// fetchSPLBalancesRPC queries BOTH standard SPL Token and Token-2022 balances for ownerPubkey.
func fetchSPLBalancesRPC(ctx context.Context, transport http.RoundTripper, rpcURL, ownerPubkey string) ([]TokenBalance, error) {
	return fetchSPLBalancesRPCWithOptions(ctx, transport, rpcURL, ownerPubkey, false)
}

func fetchSPLBalancesRPCWithOptions(ctx context.Context, transport http.RoundTripper, rpcURL, ownerPubkey string, includeZero bool) ([]TokenBalance, error) {
	var (
		splTokens []TokenBalance
		t22Tokens []TokenBalance
		splErr    error
		t22Err    error
		wg        sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		splTokens, splErr = fetchTokenProgramBalancesRPC(ctx, transport, rpcURL, ownerPubkey, SolanaTokenProgram, "spl", includeZero)
	}()
	go func() {
		defer wg.Done()
		t22Tokens, t22Err = fetchTokenProgramBalancesRPC(ctx, transport, rpcURL, ownerPubkey, SolanaToken2022, "token-2022", includeZero)
	}()
	wg.Wait()
	if splErr != nil && t22Err != nil {
		return nil, splErr
	}
	byMint := make(map[string]*TokenBalance, len(splTokens)+len(t22Tokens))
	for _, list := range [][]TokenBalance{splTokens, t22Tokens} {
		for _, tok := range list {
			if cur, ok := byMint[tok.Mint]; ok {
				cur.AmountRaw += tok.AmountRaw
				cur.AmountHuman = FormatRawAmount(cur.AmountRaw, cur.Decimals)
			} else {
				cp := tok
				byMint[tok.Mint] = &cp
			}
		}
	}
	tokens := make([]TokenBalance, 0, len(byMint))
	for _, tb := range byMint {
		tokens = append(tokens, *tb)
	}
	slices.SortFunc(tokens, func(a, b TokenBalance) int { return strings.Compare(a.Mint, b.Mint) })
	return tokens, nil
}

// fetchWalletHistoryRPC queries recent confirmed/failed on-chain transactions for ownerPubkey.
func fetchWalletHistoryRPC(ctx context.Context, transport http.RoundTripper, rpcURL, ownerPubkey, cluster string, limit int) ([]OnchainTxRecord, error) {
	if limit <= 0 {
		limit = 15
	}
	if limit > 20 {
		limit = 20
	}
	var sigs []struct {
		Signature string `json:"signature"`
		Slot      uint64 `json:"slot"`
		Err       any    `json:"err"`
		BlockTime *int64 `json:"blockTime"`
	}
	if _, err := rpcJSONCall(ctx, transport, rpcURL, "getSignaturesForAddress", []any{
		ownerPubkey,
		map[string]any{"limit": limit},
	}, &sigs); err != nil {
		return nil, err
	}
	if len(sigs) == 0 {
		return []OnchainTxRecord{}, nil
	}
	records := make([]OnchainTxRecord, len(sigs))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, s := range sigs {
		idx := i
		sigInfo := s
		var bt int64
		if sigInfo.BlockTime != nil {
			bt = *sigInfo.BlockTime
		}
		status := "confirmed"
		errMsg := ""
		if sigInfo.Err != nil {
			status = "failed"
			if b, jErr := json.Marshal(sigInfo.Err); jErr == nil {
				errMsg = string(b)
			}
		}
		records[idx] = OnchainTxRecord{
			Signature: sigInfo.Signature,
			Slot:      sigInfo.Slot,
			BlockTime: bt,
			Status:    status,
			Error:     errMsg,
			Direction: "contract",
			Cluster:   cluster,
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			var tx struct {
				Slot      uint64 `json:"slot"`
				BlockTime *int64 `json:"blockTime"`
				Meta      *struct {
					Err          any      `json:"err"`
					Fee          uint64   `json:"fee"`
					PreBalances  []uint64 `json:"preBalances"`
					PostBalances []uint64 `json:"postBalances"`
					PreToken     []struct {
						Mint          string `json:"mint"`
						Owner         string `json:"owner"`
						UITokenAmount struct {
							Amount   string `json:"amount"`
							Decimals uint8  `json:"decimals"`
						} `json:"uiTokenAmount"`
					} `json:"preTokenBalances"`
					PostToken []struct {
						Mint          string `json:"mint"`
						Owner         string `json:"owner"`
						UITokenAmount struct {
							Amount   string `json:"amount"`
							Decimals uint8  `json:"decimals"`
						} `json:"uiTokenAmount"`
					} `json:"postTokenBalances"`
				} `json:"meta"`
				Transaction *struct {
					Message *struct {
						AccountKeys []json.RawMessage `json:"accountKeys"`
					} `json:"message"`
				} `json:"transaction"`
			}
			if _, err := rpcJSONCall(ctx, transport, rpcURL, "getTransaction", []any{
				sigInfo.Signature,
				map[string]any{
					"encoding":                       "jsonParsed",
					"maxSupportedTransactionVersion": 0,
				},
			}, &tx); err != nil || tx.Meta == nil {
				return
			}
			rec := records[idx]
			if tx.Slot > 0 {
				rec.Slot = tx.Slot
			}
			if tx.BlockTime != nil {
				rec.BlockTime = *tx.BlockTime
			}
			rec.FeeLamports = tx.Meta.Fee
			if tx.Meta.Err != nil {
				rec.Status = "failed"
				if b, jErr := json.Marshal(tx.Meta.Err); jErr == nil {
					rec.Error = string(b)
				}
			}
			// Extract account pubkeys (jsonParsed returns objects {pubkey: "..."} or strings).
			var keys []string
			if tx.Transaction != nil && tx.Transaction.Message != nil {
				keys = make([]string, 0, len(tx.Transaction.Message.AccountKeys))
				for _, rawKey := range tx.Transaction.Message.AccountKeys {
					var strKey string
					if json.Unmarshal(rawKey, &strKey) == nil && strKey != "" {
						keys = append(keys, strKey)
						continue
					}
					var objKey struct {
						Pubkey string `json:"pubkey"`
					}
					if json.Unmarshal(rawKey, &objKey) == nil && objKey.Pubkey != "" {
						keys = append(keys, objKey.Pubkey)
						continue
					}
					keys = append(keys, "")
				}
			}
			ownerIdx := -1
			for kIdx, pk := range keys {
				if pk == ownerPubkey {
					ownerIdx = kIdx
					break
				}
			}
			if ownerIdx >= 0 && ownerIdx < len(tx.Meta.PreBalances) && ownerIdx < len(tx.Meta.PostBalances) {
				rec.SOLDeltaLamports = int64(tx.Meta.PostBalances[ownerIdx]) - int64(tx.Meta.PreBalances[ownerIdx])
			}
			// Find a counterparty (first non-owner account with opposite SOL change, excluding fee-only).
			for kIdx, pk := range keys {
				if pk == "" || pk == ownerPubkey || kIdx >= len(tx.Meta.PreBalances) || kIdx >= len(tx.Meta.PostBalances) {
					continue
				}
				if pk == SolanaSystemProgram || pk == SolanaComputeBudget || pk == SolanaTokenProgram || pk == SolanaToken2022 || pk == SolanaATAProgram {
					continue
				}
				d := int64(tx.Meta.PostBalances[kIdx]) - int64(tx.Meta.PreBalances[kIdx])
				if (rec.SOLDeltaLamports < 0 && d > 0) || (rec.SOLDeltaLamports > 0 && d < 0) {
					rec.Counterparty = pk
					break
				}
			}
			// Compute net token deltas for ownerPubkey.
			type tokAcc struct {
				pre      int64
				post     int64
				decimals uint8
			}
			tokMap := make(map[string]*tokAcc)
			for _, pt := range tx.Meta.PreToken {
				if pt.Owner != ownerPubkey || pt.Mint == "" {
					continue
				}
				amt, pErr := strconv.ParseInt(strings.TrimSpace(pt.UITokenAmount.Amount), 10, 64)
				if pErr != nil {
					continue
				}
				acc := tokMap[pt.Mint]
				if acc == nil {
					acc = &tokAcc{decimals: pt.UITokenAmount.Decimals}
					tokMap[pt.Mint] = acc
				}
				acc.pre += amt
			}
			for _, pt := range tx.Meta.PostToken {
				if pt.Owner != ownerPubkey || pt.Mint == "" {
					continue
				}
				amt, pErr := strconv.ParseInt(strings.TrimSpace(pt.UITokenAmount.Amount), 10, 64)
				if pErr != nil {
					continue
				}
				acc := tokMap[pt.Mint]
				if acc == nil {
					acc = &tokAcc{decimals: pt.UITokenAmount.Decimals}
					tokMap[pt.Mint] = acc
				}
				acc.post += amt
			}
			hasPosTok, hasNegTok := false, false
			for mint, acc := range tokMap {
				diff := acc.post - acc.pre
				if diff == 0 {
					continue
				}
				sign := "+"
				abs := uint64(diff)
				if diff < 0 {
					sign = "-"
					abs = uint64(-diff)
					hasNegTok = true
				} else {
					hasPosTok = true
				}
				rec.TokenDeltas = append(rec.TokenDeltas, OnchainTokenDelta{
					Mint:       mint,
					Decimals:   acc.decimals,
					DeltaHuman: sign + FormatRawAmount(abs, acc.decimals),
				})
			}
			slices.SortFunc(rec.TokenDeltas, func(a, b OnchainTokenDelta) int {
				return strings.Compare(a.Mint, b.Mint)
			})
			// Classify direction cleanly.
			netSOLNoFee := rec.SOLDeltaLamports
			if ownerIdx == 0 {
				netSOLNoFee += int64(rec.FeeLamports)
			}
			switch {
			case (hasPosTok && hasNegTok) || (hasPosTok && netSOLNoFee < -1_000_000) || (hasNegTok && netSOLNoFee > 1_000_000):
				rec.Direction = "swap"
			case hasPosTok || netSOLNoFee > 0:
				rec.Direction = "in"
			case hasNegTok || netSOLNoFee < 0:
				rec.Direction = "out"
			case ownerIdx == 0 && len(rec.TokenDeltas) == 0 && netSOLNoFee == 0:
				rec.Direction = "self"
			default:
				rec.Direction = "contract"
			}
			records[idx] = rec
		}()
	}
	wg.Wait()
	return records, nil
}
