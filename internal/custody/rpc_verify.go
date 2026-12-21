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

	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/qa8"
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
	isLoopback := netguard.IsLoopbackHostname(hostname)
	if isLoopback && !allowLoopback {
		return "", "", errors.New("loopback Solana RPC URLs are disabled in production (enable --allow-loopback-rpc for localnet)")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && !(scheme == "http" && isLoopback) {
		return "", "", errors.New("Solana RPC URL must use HTTPS (or loopback HTTP for localnet)")
	}
	if ip, ipErr := netip.ParseAddr(hostname); ipErr == nil {
		if !isLoopback && !netguard.IsPublicUnicastIP(ip) {
			return "", "", errors.New("RPC URL cannot target private, CGNAT, link-local, multicast, or unspecified IPs")
		}
	}
	parsed.Scheme = scheme
	hostOnly = parsed.Scheme + "://" + parsed.Host
	return parsed.String(), hostOnly, nil
}

// ResolveClusterFromGenesis maps Solana genesis hashes to cluster names.
func ResolveClusterFromGenesis(genesis string) string {
	if qa8.Enabled {
		if matchedDevnet(genesis) {
			return "devnet"
		}
		return "custom"
	}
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
		if d > maxRetryAfterWait {
			return maxRetryAfterWait
		}
		return d
	}
	return fallback
}

func jitterDuration(base time.Duration) time.Duration {
	if base <= 0 {
		return 0
	}
	// Deterministic-cost ±20% jitter using monotonic nanosecond phase to spread synchronized bursts.
	pct := int64(80 + (time.Now().UnixNano() % 41))
	return time.Duration((int64(base) * pct) / 100)
}

type rpcCallError struct {
	Code    int
	Message string
}

var custodyReplicaLagBackoffs = []time.Duration{150 * time.Millisecond, 350 * time.Millisecond, 700 * time.Millisecond}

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

type miningReviewKey struct{}

func rpcJSONCall(ctx context.Context, transport http.RoundTripper, rpcURL, method string, params any, resultOut any) (int64, error) {
	if qa8.Enabled && rpcURL != qa8.RPC {
		return 0, errors.New("QA8 RPC endpoint denied")
	}
	// Bound the entire retry loop per provider. A stalled primary must
	// leave the caller time for its pinned backup and the remaining checks.
	if ctx.Value(miningReviewKey{}) == true && method != "sendTransaction" {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		budget := 4 * time.Second
		if deadline, ok := ctx.Deadline(); ok {
			budget = min(budget, time.Until(deadline)/2)
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}
	if transport == nil {
		transport = getPooledRPCTransport(rpcURL)
	}
	sc := rpcScopeFromContext(ctx)
	hostOnly := sanitizedRPCHostOnly(rpcURL)
	if sc != nil && sc.rt != nil {
		if sc.rt.checkQuota != nil && miningGate(ctx) == nil {
			if qErr := sc.rt.checkQuota(hostOnly, method); qErr != nil {
				return 0, qErr
			}
		}
		if rem, cooling := sc.rt.checkHostCooldown(hostOnly); cooling && method != "sendTransaction" {
			return 0, &rpcRateLimitError{
				Host:       hostOnly,
				StatusCode: http.StatusTooManyRequests,
				RetryAfter: rem,
				Detail:     fmt.Sprintf("RPC rate-limit cooldown active for %s (%dms remaining)", hostOnly, rem.Milliseconds()),
			}
		}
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
		Timeout:   15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("RPC redirects blocked")
		},
	}
	// Bounded retry on 429/503 or JSON-RPC rate-limit (-32005) for read/prepare calls only (never sendTransaction).
	// JSON-RPC -32016 (minimum context slot not reached) is transient replica lag rejected before tx acceptance,
	// so it retries independently on reads AND sendTransaction without tripping host rate-limit cooldowns.
	maxAttempts := 3
	if method == "sendTransaction" {
		maxAttempts = 1
	}
	backoffs := []time.Duration{300 * time.Millisecond, 800 * time.Millisecond}
	replicaLagRetries := 0
	var lastLatency int64
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		req, rErr := http.NewRequestWithContext(ctx, http.MethodPost, rpcURL, strings.NewReader(string(payload)))
		if rErr != nil {
			return 0, sanitizeRPCError(rErr, rpcURL)
		}
		req.Header.Set("Content-Type", "application/json")
		if err := recordRPCUsageFromContext(ctx, rpcURL, method, params); err != nil {
			return 0, err
		}
		if sc != nil && (attempt > 0 || replicaLagRetries > 0) {
			sc.retries.Add(1)
		}
		start := time.Now()
		resp, doErr := client.Do(req)
		if doErr != nil {
			lastErr = sanitizeRPCError(doErr, rpcURL)
			if attempt+1 < maxAttempts && ctx.Err() == nil {
				wait := jitterDuration(backoffs[min(attempt, len(backoffs)-1)])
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
			wait := parseRetryAfter(resp.Header.Get("Retry-After"), backoffs[min(attempt, len(backoffs)-1)])
			if resp.StatusCode == http.StatusTooManyRequests {
				lastErr = &rpcRateLimitError{
					Host:       hostOnly,
					StatusCode: resp.StatusCode,
					RetryAfter: wait,
					Detail:     fmt.Sprintf("RPC HTTP %d", resp.StatusCode),
				}
			} else {
				lastErr = fmt.Errorf("RPC HTTP %d", resp.StatusCode)
			}
			if attempt+1 < maxAttempts && ctx.Err() == nil {
				// Respect Retry-After with small jitter; if Retry-After exceeds context budget, trip cooldown and bail cleanly.
				sleepWait := wait
				if resp.Header.Get("Retry-After") == "" {
					sleepWait = jitterDuration(wait)
				}
				if dl, ok := ctx.Deadline(); ok && time.Until(dl) < sleepWait {
					if resp.StatusCode == http.StatusTooManyRequests && sc != nil && sc.rt != nil {
						sc.rt.tripHostCooldown(hostOnly, wait)
					}
					return lastLatency, lastErr
				}
				select {
				case <-time.After(sleepWait):
					continue
				case <-ctx.Done():
					return lastLatency, ctx.Err()
				}
			}
			if resp.StatusCode == http.StatusTooManyRequests && sc != nil && sc.rt != nil {
				sc.rt.tripHostCooldown(hostOnly, wait)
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
			if env.Error.Code == -32016 {
				lastErr = &rpcCallError{
					Code:    env.Error.Code,
					Message: scrubRPCSecrets(env.Error.Message),
				}
				if replicaLagRetries < len(custodyReplicaLagBackoffs) && ctx.Err() == nil {
					wait := jitterDuration(custodyReplicaLagBackoffs[replicaLagRetries])
					replicaLagRetries++
					select {
					case <-time.After(wait):
						attempt--
						continue
					case <-ctx.Done():
						return lastLatency, ctx.Err()
					}
				}
				return lastLatency, lastErr
			}
			if env.Error.Code == -32005 {
				wait := jitterDuration(backoffs[min(attempt, len(backoffs)-1)])
				lastErr = &rpcRateLimitError{
					Host:       hostOnly,
					StatusCode: http.StatusTooManyRequests,
					RetryAfter: wait,
					Detail:     fmt.Sprintf("RPC error %d: %s", env.Error.Code, scrubRPCSecrets(env.Error.Message)),
				}
				if attempt+1 < maxAttempts && ctx.Err() == nil {
					select {
					case <-time.After(wait):
						continue
					case <-ctx.Done():
						return lastLatency, ctx.Err()
					}
				}
				if sc != nil && sc.rt != nil {
					sc.rt.tripHostCooldown(hostOnly, wait)
				}
				return lastLatency, lastErr
			}
			lastErr = &rpcCallError{
				Code:    env.Error.Code,
				Message: scrubRPCSecrets(env.Error.Message),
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
	if qa8.Enabled && (primaryURL != qa8.RPC || fallbackURL != "" || fixtureMode) {
		return WalletRPCStatus{}, "", "", errors.New("QA8 requires the single private RPC")
	}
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

	if qa8.Enabled && !matchedDevnet(genesis) {
		return WalletRPCStatus{}, "", "", errors.New("QA8 genesis mismatch")
	}
	cluster := ResolveClusterFromGenesis(genesis)
	witnessOrigin := WitnessOriginForCluster(cluster)
	primaryLoopback := isLoopbackURL(canonPrimary)
	witnessStatus := "custom"
	if primaryLoopback {
		witnessStatus = "local-loopback"
	} else if witnessOrigin != "" && primaryHost == witnessOrigin {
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
	} else if !primaryLoopback && witnessOrigin != "" && primaryHost != witnessOrigin {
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
	detail, err := simulatePacket(ctx, transport, rpcURL, unsignedPacket)
	if err != nil {
		return false, err.Error()
	}
	return detail == "", detail
}

func simulateMiningReview(ctx context.Context, transport http.RoundTripper, creds sealedRPCPayload, packet []byte) (bool, string) {
	detail, err := simulatePacket(ctx, transport, creds.PrimaryURL, packet)
	// Only retry a failed RPC. Never bypass a program rejection or re-send a
	// transaction. Both unsigned simulations share one metered request scope.
	if err != nil && !isPreflightRejectedError(err) && ctx.Err() == nil && strings.TrimSpace(creds.FallbackURL) != "" &&
		sanitizedRPCHostOnly(creds.PrimaryURL) != sanitizedRPCHostOnly(creds.FallbackURL) {
		detail, err = simulatePacket(ctx, transport, creds.FallbackURL, packet)
	}
	if err != nil {
		return false, err.Error()
	}
	return detail == "", detail
}

func simulatePacket(ctx context.Context, transport http.RoundTripper, rpcURL string, unsignedPacket []byte) (string, error) {
	var out struct {
		Value struct {
			Err json.RawMessage `json:"err"`
		} `json:"value"`
	}
	_, err := rpcJSONCall(ctx, transport, rpcURL, "simulateTransaction", []any{
		base64.StdEncoding.EncodeToString(unsignedPacket),
		map[string]any{
			"encoding":   "base64",
			"sigVerify":  false,
			"commitment": "processed",
		},
	}, &out)
	if err != nil {
		return "", err
	}
	if len(out.Value.Err) == 0 {
		return "", errors.New("missing simulation result")
	}
	if string(out.Value.Err) != "null" {
		return string(out.Value.Err), nil
	}
	return "", nil
}

const (
	jitoBlockEngineTxURL = "https://mainnet.block-engine.jito.wtf/api/v1/transactions?bundleOnly=true"
	heliusSenderFastURL  = "https://sender.helius-rpc.com/fast"
)

func sendViaMEVRelay(ctx context.Context, transport http.RoundTripper, mode string, signedPacket []byte, sleepFn func(context.Context, time.Duration) error, retryDelay time.Duration) (string, error) {
	b64 := base64.StdEncoding.EncodeToString(signedPacket)
	targetURL := jitoBlockEngineTxURL
	params := []any{b64, map[string]any{"encoding": "base64"}}
	if mode == "helius_sender" {
		targetURL = heliusSenderFastURL
		params = []any{b64, map[string]any{"encoding": "base64", "skipPreflight": true, "maxRetries": 0}}
	}
	if retryDelay <= 0 {
		retryDelay = 200 * time.Millisecond
	}
	var lastErr error
	for attempt := 1; attempt <= 2; attempt++ {
		if attempt > 1 && sleepFn != nil {
			if err := sleepFn(ctx, retryDelay); err != nil {
				if lastErr != nil {
					return "", lastErr
				}
				return "", err
			}
		}
		var mevSig string
		if _, err := rpcJSONCall(ctx, transport, targetURL, "sendTransaction", params, &mevSig); err == nil {
			if s := strings.TrimSpace(mevSig); s != "" {
				return s, nil
			}
			lastErr = errors.New("MEV relay returned empty signature")
		} else {
			lastErr = err
			if isDeterministicPreflightRejection(err) {
				break
			}
		}
	}
	return "", fmt.Errorf("MEV relay (%s) rejected transaction; refusing public RPC fallback to prevent sandwich exposure: %w", mode, lastErr)
}

func pollMEVSignatureStatus(ctx context.Context, transport http.RoundTripper, primary, fallback, sig string, sleepFn func(context.Context, time.Duration) error, pollDelay time.Duration) (string, error) {
	if sig == "" || (primary == "" && fallback == "") {
		return LedgerBroadcast, nil
	}
	if pollDelay <= 0 {
		pollDelay = 250 * time.Millisecond
	}
	for i := 0; i < 3; i++ {
		if i > 0 && sleepFn != nil {
			if err := sleepFn(ctx, pollDelay); err != nil {
				return LedgerBroadcast, nil
			}
		}
		if ctx.Err() != nil {
			return LedgerBroadcast, nil
		}
		var batch []sigStatusResult
		var sErr error
		if primary != "" {
			batch, sErr = checkSignatureStatusesBatchRPC(ctx, transport, primary, []string{sig}, false)
		}
		if (sErr != nil || len(batch) == 0) && fallback != "" {
			batch, sErr = checkSignatureStatusesBatchRPC(ctx, transport, fallback, []string{sig}, false)
		}
		if sErr == nil && len(batch) > 0 {
			switch batch[0].State {
			case LedgerConfirmed:
				return LedgerConfirmed, nil
			case LedgerFailed:
				// Hold reservation as LedgerUnknown until independent witness reconciliation corroborates failure.
				return LedgerUnknown, errors.New(firstStr(batch[0].Err, "MEV transaction failed on-chain (awaiting witness reconciliation)"))
			}
		}
	}
	return LedgerBroadcast, nil
}

func sendSignedRPCTxWithMEV(ctx context.Context, transport http.RoundTripper, rpcURL, cluster, mevMode string, signedPacket []byte) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(mevMode))
	cl := strings.ToLower(strings.TrimSpace(cluster))
	if cl == "mainnet-beta" && (mode == "jito_turbo" || mode == "helius_sender") {
		// Fail closed: the packet carries an embedded MEV tip, so falling back to public RPC exposes
		// the swap to sandwiching and wastes the tip.
		return sendViaMEVRelay(ctx, transport, mode, signedPacket, defaultBroadcastSleep, 100*time.Millisecond)
	}
	return sendSignedRPCTx(ctx, transport, rpcURL, signedPacket)
}

const fastSwapMaxQuoteAgeMs int64 = 3000

func isFreshFastSwapQuote(op string, fastSwap bool, quoteFetchedAtMs, nowMs int64) bool {
	if !fastSwap || op != "jupiter.swap" || quoteFetchedAtMs <= 0 {
		return false
	}
	age := nowMs - quoteFetchedAtMs
	return age >= -500 && age < fastSwapMaxQuoteAgeMs
}

func isFreshFastSwapExecution(review WalletReview, nowMs int64) bool {
	if !review.FastSwap || review.Operation != "jupiter.swap" || review.CreatedAtMs <= 0 {
		return false
	}
	if nowMs-review.CreatedAtMs >= fastSwapMaxQuoteAgeMs {
		return false
	}
	if review.QuoteFetchedAtMs > 0 {
		age := nowMs - review.QuoteFetchedAtMs
		if age < -500 || age >= fastSwapMaxQuoteAgeMs {
			return false
		}
	}
	return true
}

func sendSignedRPCTxOnce(ctx context.Context, transport http.RoundTripper, rpcURL string, signedPacket []byte) (string, error) {
	return sendSignedRPCTxOnceWithOpts(ctx, transport, rpcURL, signedPacket, false)
}

func sendSignedRPCTxOnceWithOpts(ctx context.Context, transport http.RoundTripper, rpcURL string, signedPacket []byte, skipPreflight bool) (string, error) {
	b64 := base64.StdEncoding.EncodeToString(signedPacket)
	opts := map[string]any{
		"encoding":            "base64",
		"preflightCommitment": "processed",
		"maxRetries":          2,
	}
	if skipPreflight {
		opts["skipPreflight"] = true
	}
	params := []any{b64, opts}
	var sig string
	_, err := rpcJSONCall(ctx, transport, rpcURL, "sendTransaction", params, &sig)
	return strings.TrimSpace(sig), err
}

func isDeterministicPreflightRejection(err error) bool {
	return isPreflightRejectedError(err) && !isBlockhashNotFoundPreflight(err)
}

func defaultBroadcastSleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// sendSignedRPCTxWithRebroadcast broadcasts an already-signed immutable Solana transaction packet
// with mainnet MEV relay routing (when enabled), immediate FallbackURL failover on transient or
// lagging-node -32002 "Blockhash not found" errors, and bounded idempotent rebroadcast retries
// (checking getSignatureStatuses and blockhash expiry before each retry).
// Returns (signature, ledgerStateHint, error) where ledgerStateHint is LedgerConfirmed,
// LedgerBroadcast, LedgerFailed, or LedgerUnknown.
func sendSignedRPCTxWithRebroadcast(
	ctx context.Context,
	transport http.RoundTripper,
	primaryURL, fallbackURL, cluster, mevMode, expectedSig, blockhash string,
	lastValidBlockHeight uint64,
	signedPacket []byte,
	cfg onchain.RebroadcastConfig,
) (string, string, error) {
	return sendSignedRPCTxWithRebroadcastOpts(ctx, transport, primaryURL, fallbackURL, cluster, mevMode, expectedSig, blockhash, lastValidBlockHeight, signedPacket, cfg, false)
}

func sendSignedRPCTxWithRebroadcastOpts(
	ctx context.Context,
	transport http.RoundTripper,
	primaryURL, fallbackURL, cluster, mevMode, expectedSig, blockhash string,
	lastValidBlockHeight uint64,
	signedPacket []byte,
	cfg onchain.RebroadcastConfig,
	skipPreflight bool,
) (string, string, error) {
	maxAttempts := cfg.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = onchain.DefaultRebroadcastMaxAttempts
	}
	if maxAttempts > onchain.MaxRebroadcastAttempts {
		maxAttempts = onchain.MaxRebroadcastAttempts
	}
	delay := cfg.InitialDelay
	if delay <= 0 {
		delay = onchain.DefaultRebroadcastInitialDelay
	}
	maxDelay := cfg.MaxDelay
	if maxDelay <= 0 {
		maxDelay = onchain.DefaultRebroadcastMaxDelay
	}
	if maxDelay < delay {
		maxDelay = delay
	}
	sleepFn := cfg.Sleep
	if sleepFn == nil {
		sleepFn = defaultBroadcastSleep
	}

	primary := strings.TrimSpace(primaryURL)
	fallback := strings.TrimSpace(fallbackURL)
	if fallback == primary {
		fallback = ""
	}
	sigRef := strings.TrimSpace(expectedSig)

	// Mainnet MEV relay path: fail closed on relay rejection (never leak MEV-tipped tx to public RPC)
	// and poll signature status when accepted.
	mode := strings.ToLower(strings.TrimSpace(mevMode))
	cl := strings.ToLower(strings.TrimSpace(cluster))
	if cl == "mainnet-beta" && (mode == "jito_turbo" || mode == "helius_sender") {
		mevSig, mevErr := sendViaMEVRelay(ctx, transport, mode, signedPacket, sleepFn, delay)
		if mevErr != nil {
			// Only deterministic preflight rejection is immediately failed; HTTP errors, timeouts,
			// 5xx, or empty responses may still have delivered the bundle and MUST hold caps as LedgerUnknown.
			if isDeterministicPreflightRejection(mevErr) {
				return "", LedgerFailed, mevErr
			}
			return sigRef, LedgerUnknown, mevErr
		}
		state, stErr := pollMEVSignatureStatus(ctx, transport, primary, fallback, mevSig, sleepFn, delay)
		if stErr != nil {
			return mevSig, state, stErr
		}
		return mevSig, state, nil
	}

	var lastErr error
	allBlockhashNotFound := true
	rateLimited := map[string]bool{}

	tryEndpoint := func(url string) (sig string, done bool, state string, err error) {
		if url == "" || rateLimited[url] {
			return "", false, "", nil
		}
		s, e := sendSignedRPCTxOnceWithOpts(ctx, transport, url, signedPacket, skipPreflight)
		if e == nil {
			if s == "" {
				s = sigRef
			}
			return s, true, LedgerBroadcast, nil
		}
		if isDeterministicPreflightRejection(e) {
			return "", true, LedgerFailed, e
		}
		if isRateLimitError(e) {
			rateLimited[url] = true
		}
		if !isBlockhashNotFoundPreflight(e) {
			allBlockhashNotFound = false
		}
		return "", false, "", e
	}

	hasAvailableEndpoint := func() bool {
		if primary != "" && !rateLimited[primary] {
			return true
		}
		if fallback != "" && !rateLimited[fallback] {
			return true
		}
		return false
	}

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			if lastErr != nil {
				return "", LedgerUnknown, lastErr
			}
			return "", LedgerUnknown, err
		}
		if attempt > 1 {
			if !hasAvailableEndpoint() {
				break
			}
			if err := sleepFn(ctx, delay); err != nil {
				if lastErr != nil {
					return "", LedgerUnknown, lastErr
				}
				return "", LedgerUnknown, err
			}
			delay *= 2
			if delay > maxDelay {
				delay = maxDelay
			}
			// Before rebroadcasting, check if an earlier attempt already landed or failed on-chain.
			if sigRef != "" {
				batch, sErr := checkSignatureStatusesBatchRPC(ctx, transport, primary, []string{sigRef}, false)
				if sErr != nil && fallback != "" {
					batch, sErr = checkSignatureStatusesBatchRPC(ctx, transport, fallback, []string{sigRef}, false)
				}
				if sErr == nil && len(batch) > 0 {
					switch batch[0].State {
					case LedgerConfirmed:
						return sigRef, LedgerConfirmed, nil
					case LedgerFailed:
						return sigRef, LedgerUnknown, errors.New(firstStr(batch[0].Err, "transaction failed on-chain; reconcile with witness"))
					}
				}
			}
			// Stop rebroadcasting if the signed blockhash has already expired, keeping LedgerUnknown
			// so ReconcileLedgerEntry corroborates expiry with an independent witness before releasing caps.
			if blockhash != "" && lastValidBlockHeight > 0 {
				expired, eErr := checkBlockhashExpiredRPC(ctx, transport, primary, blockhash, lastValidBlockHeight)
				if eErr != nil && fallback != "" {
					expired, eErr = checkBlockhashExpiredRPC(ctx, transport, fallback, blockhash, lastValidBlockHeight)
				}
				if eErr == nil && expired {
					return "", LedgerUnknown, errors.New("transaction blockhash expired before broadcast acceptance")
				}
			}
		}

		// Alternate preferred endpoint across retries when a fallback RPC is configured,
		// while immediately failing over within attempt 1 if primary fails transiently.
		firstURL, secondURL := primary, fallback
		if attempt > 1 && attempt%2 == 0 && fallback != "" {
			firstURL, secondURL = fallback, primary
		}
		if sig, done, state, err := tryEndpoint(firstURL); done {
			return sig, state, err
		} else if err != nil {
			lastErr = err
		}
		if secondURL != "" {
			if sig, done, state, err := tryEndpoint(secondURL); done {
				return sig, state, err
			} else if err != nil {
				lastErr = err
			}
		}
		if !hasAvailableEndpoint() {
			break
		}
	}

	// If every node synchronously rejected with -32002 "Blockhash not found", the tx was never
	// forwarded to leaders; release reservation immediately instead of leaving LedgerUnknown.
	if allBlockhashNotFound && isBlockhashNotFoundPreflight(lastErr) {
		return "", LedgerFailed, lastErr
	}
	return "", LedgerUnknown, lastErr
}

func sendSignedRPCTx(ctx context.Context, transport http.RoundTripper, rpcURL string, signedPacket []byte) (string, error) {
	sig, err := sendSignedRPCTxOnce(ctx, transport, rpcURL, signedPacket)
	// Load-balanced RPC backends can briefly lag 1-2 slots right after getLatestBlockhash("confirmed"),
	// returning synchronous -32002 "Blockhash not found" before forwarding. Retrying the exact same
	// signed transaction bytes once after 300ms is strictly idempotent (identical tx signature).
	if isBlockhashNotFoundPreflight(err) && ctx.Err() == nil {
		select {
		case <-time.After(300 * time.Millisecond):
			sig, err = sendSignedRPCTxOnce(ctx, transport, rpcURL, signedPacket)
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return sig, err
}

type sigStatusResult struct {
	Slot  uint64
	State string
	Err   string
}

func checkSignatureStatusesBatchRPC(ctx context.Context, transport http.RoundTripper, rpcURL string, sigs []string, searchHistory bool) ([]sigStatusResult, error) {
	if len(sigs) == 0 {
		return nil, nil
	}
	var out struct {
		Value []*struct {
			Slot               uint64 `json:"slot"`
			ConfirmationStatus string `json:"confirmationStatus"`
			Err                any    `json:"err"`
		} `json:"value"`
	}
	params := []any{sigs}
	if searchHistory {
		params = append(params, map[string]any{"searchTransactionHistory": true})
	} else {
		params = append(params, map[string]any{"searchTransactionHistory": false})
	}
	_, err := rpcJSONCall(ctx, transport, rpcURL, "getSignatureStatuses", params, &out)
	if err != nil {
		return nil, err
	}
	res := make([]sigStatusResult, len(sigs))
	for i := range sigs {
		if i >= len(out.Value) || out.Value[i] == nil || (out.Value[i].ConfirmationStatus == "" && out.Value[i].Err == nil) {
			res[i] = sigStatusResult{State: LedgerUnknown, Err: "transaction not yet observed on chain"}
			continue
		}
		if out.Value[i].Err != nil {
			b, _ := json.Marshal(out.Value[i].Err)
			res[i] = sigStatusResult{State: LedgerFailed, Err: string(b)}
			continue
		}
		if out.Value[i].ConfirmationStatus == "confirmed" || out.Value[i].ConfirmationStatus == "finalized" {
			res[i] = sigStatusResult{State: LedgerConfirmed, Slot: out.Value[i].Slot}
			continue
		}
		res[i] = sigStatusResult{State: LedgerBroadcast}
	}
	return res, nil
}

func checkSignatureStatusWithHistoryRPC(ctx context.Context, transport http.RoundTripper, rpcURL, sig string, searchHistory bool) (string, string, error) {
	batch, err := checkSignatureStatusesBatchRPC(ctx, transport, rpcURL, []string{sig}, searchHistory)
	if err != nil {
		return LedgerUnknown, err.Error(), err
	}
	if len(batch) == 0 {
		return LedgerUnknown, "transaction not yet observed on chain", nil
	}
	return batch[0].State, batch[0].Err, nil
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
	maxSwapPriorityFeeMicroLamport      = 2_000_000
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

// verifyAddressLookupTablesRPC fetches all uncached Address Lookup Table accounts in ONE
// batched getMultipleAccounts call from the wallet's pinned execution RPC (cached 5m per host)
// and verifies every caller-supplied address matches the actual on-chain table contents byte-for-byte.
func verifyAddressLookupTablesRPC(ctx context.Context, transport http.RoundTripper, rpcURL string, tables []onchain.AddressLookupTable) error {
	if len(tables) == 0 {
		return nil
	}
	sc := rpcScopeFromContext(ctx)
	var rt *rpcRuntime
	if sc != nil {
		rt = sc.rt
	}
	urlKey := rpcURLHashKey(rpcURL)
	resolved := make(map[string][]string, len(tables))
	missingKeys := make([]string, 0, len(tables))
	missingSeen := make(map[string]bool, len(tables))

	for _, tbl := range tables {
		if _, _, err := ValidateSolanaPublicAddress(tbl.AccountKey); err != nil {
			return fmt.Errorf("invalid ALT account key %q", tbl.AccountKey)
		}
		cacheKey := urlKey + "|" + tbl.AccountKey
		if rt != nil {
			if hit, ok := rt.getCachedALT(cacheKey); ok {
				resolved[tbl.AccountKey] = hit
				continue
			}
		}
		if !missingSeen[tbl.AccountKey] {
			missingSeen[tbl.AccountKey] = true
			missingKeys = append(missingKeys, tbl.AccountKey)
		}
	}

	if len(missingKeys) == 1 {
		key := missingKeys[0]
		var out struct {
			Value *struct {
				Owner      string   `json:"owner"`
				Executable bool     `json:"executable"`
				Data       []string `json:"data"`
			} `json:"value"`
		}
		if _, err := rpcJSONCall(ctx, transport, rpcURL, "getAccountInfo", []any{
			key,
			map[string]any{"encoding": "base64", "commitment": "confirmed"},
		}, &out); err != nil {
			return fmt.Errorf("verify ALT %s failed: %w", key, err)
		}
		if out.Value == nil || out.Value.Owner != solanaALTProgramID || out.Value.Executable || len(out.Value.Data) < 1 || (len(out.Value.Data) >= 2 && out.Value.Data[1] != "base64") {
			return fmt.Errorf("ALT %s is missing, executable, or not owned by AddressLookupTable program", key)
		}
		raw, err := base64.StdEncoding.DecodeString(out.Value.Data[0])
		if err != nil {
			return fmt.Errorf("ALT %s has invalid on-chain data layout", key)
		}
		addrs, err := DecodeAddressLookupTableData(raw)
		if err != nil {
			return fmt.Errorf("ALT %s: %w", key, err)
		}
		resolved[key] = addrs
		if rt != nil {
			rt.putCachedALT(urlKey+"|"+key, addrs)
		}
	} else if len(missingKeys) > 1 {
		var out struct {
			Value []*struct {
				Owner      string   `json:"owner"`
				Executable bool     `json:"executable"`
				Data       []string `json:"data"`
			} `json:"value"`
		}
		if _, err := rpcJSONCall(ctx, transport, rpcURL, "getMultipleAccounts", []any{
			missingKeys,
			map[string]any{"encoding": "base64", "commitment": "confirmed"},
		}, &out); err != nil {
			return fmt.Errorf("verify ALTs failed: %w", err)
		}
		for i, key := range missingKeys {
			if i >= len(out.Value) || out.Value[i] == nil {
				return fmt.Errorf("ALT %s is missing, executable, or not owned by AddressLookupTable program", key)
			}
			v := out.Value[i]
			if v.Owner != solanaALTProgramID || v.Executable || len(v.Data) < 1 || (len(v.Data) >= 2 && v.Data[1] != "base64") {
				return fmt.Errorf("ALT %s is missing, executable, or not owned by AddressLookupTable program", key)
			}
			raw, err := base64.StdEncoding.DecodeString(v.Data[0])
			if err != nil {
				return fmt.Errorf("ALT %s has invalid on-chain data layout", key)
			}
			addrs, err := DecodeAddressLookupTableData(raw)
			if err != nil {
				return fmt.Errorf("ALT %s: %w", key, err)
			}
			resolved[key] = addrs
			if rt != nil {
				rt.putCachedALT(urlKey+"|"+key, addrs)
			}
		}
	}

	for _, tbl := range tables {
		onchainAddrs := resolved[tbl.AccountKey]
		if len(tbl.Addresses) > len(onchainAddrs) {
			return fmt.Errorf("ALT %s caller address count (%d) exceeds on-chain table (%d)", tbl.AccountKey, len(tbl.Addresses), len(onchainAddrs))
		}
		for pos, expectedAddr := range tbl.Addresses {
			if onchainAddrs[pos] != expectedAddr {
				return fmt.Errorf("ALT %s index %d mismatch: caller=%s onchain=%s", tbl.AccountKey, pos, expectedAddr, onchainAddrs[pos])
			}
		}
	}
	return nil
}

// verifyExternalALTRefsRPC fetches all referenced v0 Address Lookup Tables for an externally-supplied
// Jupiter Trigger/Recurring or Solana DeFi transaction, confirms every ALT is active on-chain,
// ensures every referenced writable/readonly index is in-bounds, and rejects any ALT reference
// resolving to the wallet owner's pubkey (preventing ALT-obscured owner account smuggling).
func verifyExternalALTRefsRPC(ctx context.Context, transport http.RoundTripper, rpcURL string, refs []onchain.AddressLookupTableRef, ownerPubkey string) error {
	if len(refs) == 0 {
		return nil
	}
	tables := make([]onchain.AddressLookupTable, 0, len(refs))
	for _, ref := range refs {
		tables = append(tables, onchain.AddressLookupTable{AccountKey: ref.AccountKey})
	}
	if err := verifyAddressLookupTablesRPC(ctx, transport, rpcURL, tables); err != nil {
		return err
	}
	sc := rpcScopeFromContext(ctx)
	var rt *rpcRuntime
	if sc != nil {
		rt = sc.rt
	}
	urlKey := rpcURLHashKey(rpcURL)
	resolved := make(map[string][]string, len(refs))
	missingKeys := make([]string, 0, len(refs))
	missingSeen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if rt != nil {
			if hit, ok := rt.getCachedALT(urlKey + "|" + ref.AccountKey); ok {
				resolved[ref.AccountKey] = hit
				continue
			}
		}
		if !missingSeen[ref.AccountKey] {
			missingSeen[ref.AccountKey] = true
			missingKeys = append(missingKeys, ref.AccountKey)
		}
	}
	if len(missingKeys) > 0 {
		var out struct {
			Value []*struct {
				Owner      string   `json:"owner"`
				Executable bool     `json:"executable"`
				Data       []string `json:"data"`
			} `json:"value"`
		}
		if len(missingKeys) == 1 {
			var single struct {
				Value *struct {
					Owner      string   `json:"owner"`
					Executable bool     `json:"executable"`
					Data       []string `json:"data"`
				} `json:"value"`
			}
			if _, err := rpcJSONCall(ctx, transport, rpcURL, "getAccountInfo", []any{
				missingKeys[0],
				map[string]any{"encoding": "base64", "commitment": "confirmed"},
			}, &single); err != nil {
				return fmt.Errorf("verify ALT %s failed: %w", missingKeys[0], err)
			}
			out.Value = append(out.Value, single.Value)
		} else {
			if _, err := rpcJSONCall(ctx, transport, rpcURL, "getMultipleAccounts", []any{
				missingKeys,
				map[string]any{"encoding": "base64", "commitment": "confirmed"},
			}, &out); err != nil {
				return fmt.Errorf("verify ALTs failed: %w", err)
			}
		}
		for i, key := range missingKeys {
			if i >= len(out.Value) || out.Value[i] == nil {
				return fmt.Errorf("ALT %s missing on-chain", key)
			}
			v := out.Value[i]
			if v.Owner != solanaALTProgramID || v.Executable || len(v.Data) < 1 {
				return fmt.Errorf("ALT %s invalid owner or executable", key)
			}
			raw, err := base64.StdEncoding.DecodeString(v.Data[0])
			if err != nil {
				return fmt.Errorf("ALT %s invalid base64", key)
			}
			addrs, err := DecodeAddressLookupTableData(raw)
			if err != nil {
				return fmt.Errorf("ALT %s: %w", key, err)
			}
			resolved[key] = addrs
			if rt != nil {
				rt.putCachedALT(urlKey+"|"+key, addrs)
			}
		}
	}
	ownerClean := strings.TrimSpace(ownerPubkey)
	for _, ref := range refs {
		addrs := resolved[ref.AccountKey]
		for _, idx := range ref.WritableIndexes {
			if int(idx) >= len(addrs) {
				return fmt.Errorf("ALT %s writable index %d out of bounds (%d)", ref.AccountKey, idx, len(addrs))
			}
			if ownerClean != "" && addrs[idx] == ownerClean {
				return fmt.Errorf("ALT %s writable index %d illegally references wallet owner", ref.AccountKey, idx)
			}
		}
		for _, idx := range ref.ReadonlyIndexes {
			if int(idx) >= len(addrs) {
				return fmt.Errorf("ALT %s readonly index %d out of bounds (%d)", ref.AccountKey, idx, len(addrs))
			}
			if ownerClean != "" && addrs[idx] == ownerClean {
				return fmt.Errorf("ALT %s readonly index %d illegally references wallet owner", ref.AccountKey, idx)
			}
		}
	}
	return nil
}

// verifyMintNoFreezeAuthorityRPC inspects an SPL Token or Token-2022 mint account directly via the
// signer's pinned execution RPC and reports whether an on-chain freeze authority is active.
// Fails closed (returns error) if the mint account is missing, non-token-owned, uninitialized, or unreachable.
func verifyMintNoFreezeAuthorityRPC(ctx context.Context, transport http.RoundTripper, rpcURL, mint string) (bool, error) {
	m := strings.TrimSpace(mint)
	if _, _, err := ValidateSolanaPublicAddress(m); err != nil {
		return true, fmt.Errorf("invalid mint address %q", mint)
	}
	var out struct {
		Value *struct {
			Owner string   `json:"owner"`
			Data  []string `json:"data"`
		} `json:"value"`
	}
	if _, err := rpcJSONCall(ctx, transport, rpcURL, "getAccountInfo", []any{
		m,
		map[string]any{"encoding": "base64", "commitment": "confirmed"},
	}, &out); err != nil {
		return true, err
	}
	if out.Value == nil || len(out.Value.Data) < 1 {
		return true, fmt.Errorf("mint account %s not found on-chain", m)
	}
	if out.Value.Owner != SolanaTokenProgram && out.Value.Owner != SolanaToken2022 {
		return true, fmt.Errorf("mint account %s owner %s is not SPL Token or Token-2022", m, out.Value.Owner)
	}
	raw, err := base64.StdEncoding.DecodeString(out.Value.Data[0])
	if err != nil || len(raw) < 82 {
		return true, fmt.Errorf("mint account %s has invalid SPL mint layout", m)
	}
	if raw[45] != 1 {
		return true, fmt.Errorf("mint account %s is not initialized", m)
	}
	freezeOptionTag := binary.LittleEndian.Uint32(raw[46:50])
	return freezeOptionTag != 0, nil
}

func clampCongestedPriorityFeeWithCap(raw, capMicro uint64) uint64 {
	if raw == 0 {
		return 0
	}
	if raw < minCongestedPriorityFeeMicroLamport {
		return minCongestedPriorityFeeMicroLamport
	}
	if capMicro == 0 {
		capMicro = maxPriorityFeeMicroLamport
	}
	if raw > capMicro {
		return capMicro
	}
	return raw
}

func isMainnetHeliusRPCHost(rpcURL string) bool {
	if !isHeliusRPCHost(rpcURL) {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(rpcURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return !strings.HasPrefix(host, "devnet.") && !strings.HasPrefix(host, "testnet.")
}

// estimatePriorityFeeRPC queries Helius getPriorityFeeEstimate (1 cr on Mainnet Helius RPCs,
// with automatic fallback to getRecentPrioritizationFees) or standard getRecentPrioritizationFees,
// returning 0 when uncongested or bounded [5_000, 50_000] micro-lamports/CU cached for 15s.
func estimatePriorityFeeRPC(ctx context.Context, transport http.RoundTripper, rpcURL string, accounts ...string) (uint64, error) {
	return estimatePriorityFeeRPCWithCap(ctx, transport, rpcURL, maxPriorityFeeMicroLamport, accounts...)
}

func estimatePriorityFeeRPCWithCap(ctx context.Context, transport http.RoundTripper, rpcURL string, maxCapMicro uint64, accounts ...string) (uint64, error) {
	if maxCapMicro == 0 {
		maxCapMicro = maxPriorityFeeMicroLamport
	}
	cleanAccts := make([]string, 0, len(accounts))
	for _, a := range accounts {
		if t := strings.TrimSpace(a); t != "" {
			cleanAccts = append(cleanAccts, t)
		}
	}
	urlSum := sha256.Sum256([]byte(rpcURL))
	cacheKey := fmt.Sprintf("%s|%d|%s", hex.EncodeToString(urlSum[:8]), maxCapMicro, strings.Join(cleanAccts, ","))
	useCache := transport == nil || transport == pooledPublicTransport || transport == pooledLoopbackTransport
	if useCache {
		now := time.Now()
		priorityFeeCacheMu.Lock()
		if hit, ok := priorityFeeCache[cacheKey]; ok && now.Before(hit.expiresAt) {
			priorityFeeCacheMu.Unlock()
			return hit.microLamports, nil
		}
		priorityFeeCacheMu.Unlock()
	}

	var result uint64
	resolved := false
	if isMainnetHeliusRPCHost(rpcURL) {
		paramObj := map[string]any{
			"options": map[string]any{
				"priorityLevel": "Medium",
				"recommended":   true,
			},
		}
		if len(cleanAccts) > 0 {
			paramObj["accountKeys"] = cleanAccts
		}
		var heliusRes struct {
			PriorityFeeEstimate float64 `json:"priorityFeeEstimate"`
		}
		if _, err := rpcJSONCall(ctx, transport, rpcURL, "getPriorityFeeEstimate", []any{paramObj}, &heliusRes); err == nil {
			var est uint64
			if heliusRes.PriorityFeeEstimate > 0 {
				est = uint64(math.Round(heliusRes.PriorityFeeEstimate))
			}
			result = clampCongestedPriorityFeeWithCap(est, maxCapMicro)
			resolved = true
		}
	}

	if !resolved {
		var fees []struct {
			PrioritizationFee uint64 `json:"prioritizationFee"`
		}
		if _, err := rpcJSONCall(ctx, transport, rpcURL, "getRecentPrioritizationFees", []any{cleanAccts}, &fees); err != nil {
			return 0, err
		}
		if len(fees) == 0 {
			return 0, nil
		}
		vals := make([]uint64, 0, len(fees))
		for _, f := range fees {
			if f.PrioritizationFee > 0 {
				vals = append(vals, f.PrioritizationFee)
			}
		}
		if len(vals) > 0 {
			slices.Sort(vals)
			result = clampCongestedPriorityFeeWithCap(vals[((len(vals)-1)*3)/4], maxCapMicro)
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
	return result, nil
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
	if sc := rpcScopeFromContext(ctx); sc != nil && sc.rt != nil {
		release, aErr := sc.rt.acquireDAS(ctx, sanitizedRPCHostOnly(rpcURL))
		if aErr != nil {
			return dasBalanceSnapshot{}, aErr
		}
		defer release()
	}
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
	options := map[string]string{"encoding": "jsonParsed"}
	if isRemovalBalance(ctx) {
		options["commitment"] = "finalized"
	}
	if _, err := rpcJSONCall(ctx, transport, rpcURL, "getTokenAccountsByOwner", []any{
		ownerPubkey,
		map[string]string{"programId": programID},
		options,
	}, &out); err != nil {
		return nil, err
	}
	if isRemovalBalance(ctx) && out.Value == nil {
		return nil, errors.New("token account list missing")
	}
	byMint := make(map[string]*TokenBalance)
	for _, item := range out.Value {
		info := item.Account.Data.Parsed.Info
		if info.Mint == "" {
			if isRemovalBalance(ctx) {
				return nil, errors.New("token mint missing")
			}
			continue
		}
		amt, pErr := strconv.ParseUint(strings.TrimSpace(info.TokenAmount.Amount), 10, 64)
		if pErr != nil && isRemovalBalance(ctx) {
			return nil, pErr
		}
		if pErr != nil || (!includeZero && amt == 0) {
			continue
		}
		if cur, ok := byMint[info.Mint]; ok {
			if isRemovalBalance(ctx) && amt > ^uint64(0)-cur.AmountRaw {
				return nil, errors.New("invalid token balance")
			}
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
	if isRemovalBalance(ctx) && (splErr != nil || t22Err != nil) {
		return nil, errors.New("both token programs must be verified")
	}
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
	return fetchWalletHistoryIncrementalRPC(ctx, transport, rpcURL, ownerPubkey, cluster, limit, "")
}

// fetchWalletHistoryIncrementalRPC uses an optional untilSig cursor and immutable per-signature cache
// from rpcRuntime so repeat refreshes never pay N×10-credit getTransaction fees on already-decoded txs.
func fetchWalletHistoryIncrementalRPC(ctx context.Context, transport http.RoundTripper, rpcURL, ownerPubkey, cluster string, limit int, untilSig string) ([]OnchainTxRecord, error) {
	return fetchWalletHistoryCursorRPC(ctx, transport, rpcURL, ownerPubkey, cluster, limit, untilSig, "", 20)
}

// fetchWalletHistoryCursorRPC fetches a bounded page of decoded transactions supporting both
// incremental ("until") and backward pagination ("before") cursors while reusing rpcRuntime.txBySig.
func fetchWalletHistoryCursorRPC(ctx context.Context, transport http.RoundTripper, rpcURL, ownerPubkey, cluster string, limit int, untilSig, beforeSig string, maxLimit int) ([]OnchainTxRecord, error) {
	return fetchWalletHistoryCursorWithSkipRPC(ctx, transport, rpcURL, ownerPubkey, cluster, limit, untilSig, beforeSig, maxLimit, nil)
}

func fetchWalletHistoryCursorWithSkipRPC(ctx context.Context, transport http.RoundTripper, rpcURL, ownerPubkey, cluster string, limit int, untilSig, beforeSig string, maxLimit int, skipSigs map[string]struct{}) ([]OnchainTxRecord, error) {
	if maxLimit <= 0 {
		maxLimit = 100
	}
	if limit <= 0 {
		limit = 15
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	sigParams := map[string]any{"limit": limit}
	if u := strings.TrimSpace(untilSig); u != "" {
		sigParams["until"] = u
	}
	if b := strings.TrimSpace(beforeSig); b != "" {
		sigParams["before"] = b
	}
	var sigs []struct {
		Signature string `json:"signature"`
		Slot      uint64 `json:"slot"`
		Err       any    `json:"err"`
		BlockTime *int64 `json:"blockTime"`
	}
	if _, err := rpcJSONCall(ctx, transport, rpcURL, "getSignaturesForAddress", []any{
		ownerPubkey,
		sigParams,
	}, &sigs); err != nil {
		return nil, err
	}
	if len(sigs) == 0 {
		return []OnchainTxRecord{}, nil
	}
	var rt *rpcRuntime
	if sc := rpcScopeFromContext(ctx); sc != nil {
		rt = sc.rt
	}
	records := make([]OnchainTxRecord, len(sigs))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, s := range sigs {
		idx := i
		sigInfo := s
		if len(skipSigs) > 0 {
			if _, skip := skipSigs[sigInfo.Signature]; skip {
				var bt int64
				if sigInfo.BlockTime != nil {
					bt = *sigInfo.BlockTime
				}
				records[idx] = OnchainTxRecord{
					Signature: sigInfo.Signature,
					Slot:      sigInfo.Slot,
					BlockTime: bt,
					Status:    "skipped",
					Cluster:   cluster,
				}
				continue
			}
		}
		if rt != nil {
			if cachedRec, ok := rt.getCachedTx(ownerPubkey, sigInfo.Signature); ok && cachedRec.Cluster == cluster && cachedRec.Signature == sigInfo.Signature {
				records[idx] = cachedRec
				continue
			}
		}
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
				if records[idx].Error == "" {
					records[idx].Error = "transaction details unavailable"
				}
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
				rec.OpeningSOL = FormatRawAmount(tx.Meta.PreBalances[ownerIdx], 9)
				rec.ClosingSOL = FormatRawAmount(tx.Meta.PostBalances[ownerIdx], 9)
				rec.OwnerPaidFee = ownerIdx == 0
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
				pre      uint64
				post     uint64
				decimals uint8
			}
			invalid := map[string]bool{}
			tokMap := make(map[string]*tokAcc)
			for _, pt := range tx.Meta.PreToken {
				if pt.Owner != ownerPubkey || pt.Mint == "" {
					continue
				}
				amt, pErr := strconv.ParseUint(strings.TrimSpace(pt.UITokenAmount.Amount), 10, 64)
				if pErr != nil {
					invalid[pt.Mint] = true
					continue
				}
				acc := tokMap[pt.Mint]
				if acc == nil {
					acc = &tokAcc{decimals: pt.UITokenAmount.Decimals}
					tokMap[pt.Mint] = acc
				}
				if acc.decimals != pt.UITokenAmount.Decimals || amt > ^uint64(0)-acc.pre {
					invalid[pt.Mint] = true
					continue
				}
				acc.pre += amt
			}
			for _, pt := range tx.Meta.PostToken {
				if pt.Owner != ownerPubkey || pt.Mint == "" {
					continue
				}
				amt, pErr := strconv.ParseUint(strings.TrimSpace(pt.UITokenAmount.Amount), 10, 64)
				if pErr != nil {
					invalid[pt.Mint] = true
					continue
				}
				acc := tokMap[pt.Mint]
				if acc == nil {
					acc = &tokAcc{decimals: pt.UITokenAmount.Decimals}
					tokMap[pt.Mint] = acc
				}
				if acc.decimals != pt.UITokenAmount.Decimals || amt > ^uint64(0)-acc.post {
					invalid[pt.Mint] = true
					continue
				}
				acc.post += amt
			}
			hasPosTok, hasNegTok := false, false
			for mint, acc := range tokMap {
				if invalid[mint] || acc.pre == acc.post {
					continue
				}
				sign := "+"
				abs := acc.post - acc.pre
				if acc.pre > acc.post {
					sign = "-"
					abs = acc.pre - acc.post
					hasNegTok = true
				} else {
					hasPosTok = true
				}
				rec.TokenDeltas = append(rec.TokenDeltas, OnchainTokenDelta{
					Mint:       mint,
					Decimals:   acc.decimals,
					DeltaHuman: sign + FormatRawAmount(abs, acc.decimals),
					Opening:    FormatRawAmount(uint64(acc.pre), acc.decimals),
					Closing:    FormatRawAmount(uint64(acc.post), acc.decimals),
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
			if rt != nil {
				rt.putCachedTx(ownerPubkey, rec)
			}
		}()
	}
	wg.Wait()
	return records, nil
}
