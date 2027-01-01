package custody

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/fased-ai/fased-app/internal/miningcompat"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// SocketClient implements Backend against an isolated out-of-process fased-signer daemon over Unix socket.
type SocketClient struct {
	sockPath   string
	client     *http.Client
	obsMu      sync.RWMutex
	onUsage    RPCUsageFunc
	checkQuota RPCQuotaCheckFunc
}

// SetRPCUsageObserver attaches a callback receiving exact upstream RPC credits reported by fased-signer.
func (c *SocketClient) SetRPCUsageObserver(fn RPCUsageFunc) {
	if c == nil {
		return
	}
	c.obsMu.Lock()
	c.onUsage = fn
	c.obsMu.Unlock()
}

// SetRPCQuotaChecker attaches a pre-flight fail-closed quota guard evaluated before RPC-calling daemon IPC requests.
func (c *SocketClient) SetRPCQuotaChecker(fn RPCQuotaCheckFunc) {
	if c == nil {
		return
	}
	c.obsMu.Lock()
	c.checkQuota = fn
	c.obsMu.Unlock()
}

func socketPathRPCQuotaMethod(method, path string) (string, bool) {
	clean := strings.TrimSpace(path)
	if i := strings.IndexByte(clean, '?'); i >= 0 {
		clean = clean[:i]
	}
	if strings.HasPrefix(clean, "/v1/evm/") {
		return "", false
	}
	m := strings.ToUpper(strings.TrimSpace(method))
	switch {
	case (m == http.MethodGet || m == http.MethodPost) && strings.HasSuffix(clean, "/balance"):
		return "getAssetsByOwner", true
	case (m == http.MethodGet || m == http.MethodPost) && strings.HasSuffix(clean, "/history"):
		return "getSignaturesForAddress", true
	case m == http.MethodGet && strings.HasSuffix(clean, "/closable-tokens"):
		return "getAssetsByOwner", true
	case m == http.MethodPost && (strings.HasSuffix(clean, "/rpc-accounts") || clean == "/v1/rpc/default/accounts"):
		return "getMultipleAccounts", true
	case m == http.MethodPost && (strings.HasSuffix(clean, "/rpc-blockhash") || clean == "/v1/rpc/signatures" || clean == "/v1/rpc/tx-deltas"):
		return "rpc", true
	case m == http.MethodPost && (strings.HasSuffix(clean, "/reconcile") || strings.HasSuffix(clean, "/reconcile-pending")):
		return "getSignatureStatuses", true
	case m == http.MethodPost && strings.Contains(clean, "/mining/"):
		return "mining", true
	case m == http.MethodPost && (strings.HasSuffix(clean, "/sweep/plan") || strings.HasSuffix(clean, "/reviews/prepare") || strings.HasSuffix(clean, "/execute") || strings.HasSuffix(clean, "/submit-signed")):
		return "rpc", true
	default:
		return "", false
	}
}

// NewSocketClient connects to a running fased-signer daemon over Unix domain socket or Windows Named Pipe.
func NewSocketClient(sockPath string) (*SocketClient, error) {
	clean := strings.TrimSpace(sockPath)
	if clean == "" {
		return nil, errors.New("custody socket path required")
	}
	tr := &http.Transport{
		DisableCompression:  true,
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     90 * time.Second,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			dCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			return dialCustodyTransport(dCtx, clean)
		},
	}
	return &SocketClient{
		sockPath: clean,
		client:   &http.Client{Transport: tr, Timeout: 35 * time.Second},
	}, nil
}

func (c *SocketClient) Close() error {
	if tr, ok := c.client.Transport.(*http.Transport); ok {
		tr.CloseIdleConnections()
	}
	return nil
}

func mapSentinelCode(code, msg string) error {
	var base error
	switch code {
	case "wallet_not_found":
		base = ErrWalletNotFound
	case "review_not_found":
		base = ErrReviewNotFound
	case "ledger_not_found":
		base = ErrLedgerNotFound
	case "policy_denied":
		base = ErrPolicyDenied
	case "role_denied":
		base = ErrRoleDenied
	case "policy_conflict":
		base = ErrPolicyConflict
	case "wrong_password":
		base = ErrWrongPassword
	case "rate_limited":
		base = ErrRateLimited
	case "owner_auth_required":
		base = ErrOwnerAuthRequired
	case "tx_tampered":
		base = ErrTxTampered
	case "ambiguous_state":
		base = ErrAmbiguousState
	case "vault_keys_incomplete":
		base = ErrVaultKeysIncomplete
	case "vault_root_included":
		base = ErrVaultRootIncluded
	case "vault_locked":
		base = ErrVaultLocked
	case "protected_kek_unavailable":
		base = ErrProtectedKEKUnavailable
	default:
		if msg == "" {
			return errors.New("signer daemon request failed")
		}
		return errors.New(msg)
	}
	if msg == "" || msg == base.Error() {
		return base
	}
	prefix := base.Error() + ": "
	if strings.HasPrefix(msg, prefix) {
		msg = strings.TrimSpace(strings.TrimPrefix(msg, prefix))
	}
	if msg == "" {
		return base
	}
	return fmt.Errorf("%w: %s", base, msg)
}

func (c *SocketClient) do(ctx context.Context, method, path string, reqBody, out any) error {
	var finish func(MiningRPCUsage)
	var usage MiningRPCUsage
	var limit MiningRPCBudget

	if gate := miningGate(ctx); gate != nil {
		var err error
		limit, finish, err = gate("", 0)
		if err != nil {
			return err
		}
		defer func() { finish(usage) }()
	} else if rpcMethod, gated := socketPathRPCQuotaMethod(method, path); gated {
		c.obsMu.RLock()
		qFn := c.checkQuota
		c.obsMu.RUnlock()
		if qFn != nil {
			if err := qFn("https://helius-rpc.com", rpcMethod); err != nil {
				return err
			}
		}
	}
	var bodyReader io.Reader
	var reqBytes []byte
	if reqBody != nil {
		var err error
		reqBytes, err = json.Marshal(reqBody)
		if err != nil {
			return err
		}
		defer clear(reqBytes)
		bodyReader = bytes.NewReader(reqBytes)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://fased-signer"+path, bodyReader)
	if err != nil {
		return err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(miningcompat.Header, strconv.Itoa(miningcompat.Protocol))
	}
	if limit.Attempts > 0 {
		req.Header.Set("X-Fased-Mining-Request-Limit", strconv.FormatInt(limit.Attempts, 10))
	}
	if limit.Credits > 0 {
		req.Header.Set("X-Fased-Mining-Credit-Limit", strconv.FormatInt(limit.Credits, 10))
	}
	if proof := OwnerProofFromContext(ctx); proof != "" {
		req.Header.Set(ownerProofHeader, proof)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("signer daemon unreachable at %s: %w", c.sockPath, err)
	}
	defer resp.Body.Close()
	if rawCr := strings.TrimSpace(resp.Header.Get("X-Fased-RPC-Credits")); rawCr != "" {
		if cr, pErr := strconv.ParseInt(rawCr, 10, 64); pErr == nil && cr > 0 {
			c.obsMu.RLock()
			fn := c.onUsage
			c.obsMu.RUnlock()
			// Older signers return only the boolean provider flag.
			helius, parseErr := strconv.ParseInt(resp.Header.Get("X-Fased-RPC-Helius-Credits"), 10, 64)
			if parseErr != nil || helius < 0 || helius > cr {
				helius = 0
				if resp.Header.Get("X-Fased-RPC-Helius") == "1" {
					helius = cr
				}
			}
			attempts, _ := strconv.ParseInt(resp.Header.Get("X-Fased-RPC-Attempts"), 10, 64)
			if attempts < 1 || attempts > cr {
				attempts = 1
			}
			if finish != nil {
				usage = MiningRPCUsage{Credits: cr, HeliusCredits: helius, Attempts: attempts}
				// Optional diagnostics from newer signers never alter quota accounting.
				h, hErr := strconv.ParseInt(resp.Header.Get("X-Fased-RPC-Helius-Attempts"), 10, 64)
				retries, rErr := strconv.ParseInt(resp.Header.Get("X-Fased-RPC-Retries"), 10, 64)
				if hErr == nil && rErr == nil && h >= 0 && h <= attempts && h <= helius && attempts-h <= cr-helius && retries >= 0 && retries < attempts {
					usage.HeliusAttempts, usage.Retries, usage.BreakdownKnown = h, retries, true
				}
			} else if fn != nil {
				if helius > 0 {
					fn("https://helius-rpc.com", path, helius)
				}
				if cr > helius {
					fn("rpc", path, cr-helius)
				}
			}
		}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	defer clear(raw)
	if resp.StatusCode >= 400 {
		var errEnv struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		if json.Unmarshal(raw, &errEnv) == nil && (errEnv.Error != "" || errEnv.Code != "") {
			return mapSentinelCode(errEnv.Code, errEnv.Error)
		}
		return fmt.Errorf("signer daemon HTTP %d", resp.StatusCode)
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func signerCall[T any](ctx context.Context, c *SocketClient, method, path string, request any) (T, error) {
	var out T
	err := c.do(ctx, method, path, request, &out)
	return out, err
}

func (c *SocketClient) SecurityStatus(ctx context.Context) (SecurityStatus, error) {
	var resp struct {
		Security SecurityStatus `json:"security"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/status", nil, &resp); err != nil {
		return SecurityStatus{}, err
	}
	resp.Security.ProcessIsolated = true
	resp.Security.SocketPath = c.sockPath
	return resp.Security, nil
}

func (c *SocketClient) VerifyAuditChain(ctx context.Context) (int, error) {
	var resp struct {
		Count int `json:"count"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/audit/verify", nil, &resp); err != nil {
		return 0, err
	}
	return resp.Count, nil
}

func (c *SocketClient) HasOwnerAuth(ctx context.Context) (bool, error) {
	var resp struct {
		HasOwnerAuth bool `json:"hasOwnerAuth"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/owner/status", nil, &resp); err != nil {
		return false, err
	}
	return resp.HasOwnerAuth, nil
}

func (c *SocketClient) HasOwnerPasskeys(ctx context.Context) (bool, error) {
	var resp struct {
		HasPasskeys bool `json:"hasPasskeys"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/owner/status", nil, &resp); err != nil {
		return false, err
	}
	return resp.HasPasskeys, nil
}

func (c *SocketClient) ConfigureOwnerAuth(ctx context.Context, password string) error {
	payload := map[string]string{
		"password": password,
	}
	if tok := OwnerBootstrapTokenFromContext(ctx); tok != "" {
		payload["bootstrapToken"] = tok
	}
	return c.do(ctx, http.MethodPost, "/v1/owner/configure", payload, nil)
}

func (c *SocketClient) RotateOwnerPassword(ctx context.Context, currentPassword, newPassword string) error {
	return c.do(ctx, http.MethodPost, "/v1/owner/password/rotate", map[string]string{
		"currentPassword": currentPassword,
		"newPassword":     newPassword,
	}, nil)
}

func (c *SocketClient) AuthorizeOwnerAction(ctx context.Context, password, action, walletID string) (string, time.Time, error) {
	return c.AuthorizeOwnerActionBound(ctx, password, action, walletID, "")
}

func (c *SocketClient) AuthorizeOwnerActionBound(ctx context.Context, password, action, walletID, bindingDigest string) (string, time.Time, error) {
	var resp struct {
		Proof     string `json:"proof"`
		ExpiresAt int64  `json:"expiresAt"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/owner/authorize", map[string]string{
		"password":      password,
		"action":        action,
		"walletId":      walletID,
		"bindingDigest": bindingDigest,
	}, &resp); err != nil {
		return "", time.Time{}, err
	}
	return resp.Proof, time.Unix(resp.ExpiresAt, 0).UTC(), nil
}

func (c *SocketClient) RegisterBatchManifest(ctx context.Context, actor string, items []BatchManifestItem) (string, error) {
	var resp struct {
		BindingDigest string `json:"bindingDigest"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/owner/batch-manifest", map[string]any{
		"actor": actor,
		"items": items,
	}, &resp); err != nil {
		return "", err
	}
	return resp.BindingDigest, nil
}

// Preserve [] rather than null on successful empty socket list reads.
func signerRows[T any](rows []T) []T {
	if rows == nil {
		return []T{}
	}
	return rows
}

func (c *SocketClient) ListOwnerPasskeys(ctx context.Context) ([]OwnerPasskey, error) {
	var resp struct {
		Passkeys []OwnerPasskey `json:"passkeys"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/owner/passkeys", nil, &resp); err != nil {
		return nil, err
	}
	return signerRows(resp.Passkeys), nil
}

func (c *SocketClient) deleteResource(ctx context.Context, path string) (bool, error) {
	var resp struct {
		Deleted bool `json:"deleted"`
	}
	err := c.do(ctx, http.MethodDelete, path, nil, &resp)
	return resp.Deleted, err
}

func (c *SocketClient) DeleteOwnerPasskey(ctx context.Context, credentialID string) (bool, error) {
	var resp struct {
		Deleted bool `json:"deleted"`
	}
	if err := c.do(ctx, http.MethodDelete, "/v1/owner/passkeys/"+url.PathEscape(credentialID), nil, &resp); err != nil {
		return false, err
	}
	return resp.Deleted, nil
}

func (c *SocketClient) BeginPasskeyRegistration(ctx context.Context, rpID, origin, label string) (PasskeyRegisterOptions, error) {
	return signerCall[PasskeyRegisterOptions](ctx, c, http.MethodPost, "/v1/owner/passkeys/register/begin", map[string]string{
		"rpId": rpID, "origin": origin, "label": label,
	})
}

func (c *SocketClient) FinishPasskeyRegistration(ctx context.Context, req PasskeyRegisterFinishRequest) (OwnerPasskey, error) {
	return signerCall[OwnerPasskey](ctx, c, http.MethodPost, "/v1/owner/passkeys/register/finish", req)
}

func (c *SocketClient) BeginPasskeyAssertion(ctx context.Context, rpID, origin, action, walletID, bindingDigest string) (PasskeyAssertOptions, error) {
	return signerCall[PasskeyAssertOptions](ctx, c, http.MethodPost, "/v1/owner/passkeys/assert/begin", map[string]string{
		"rpId": rpID, "origin": origin, "action": action, "walletId": walletID, "bindingDigest": bindingDigest,
	})
}

func (c *SocketClient) FinishPasskeyAssertion(ctx context.Context, req PasskeyAssertFinishRequest) (string, time.Time, string, string, string, error) {
	var resp struct {
		Proof         string `json:"proof"`
		ExpiresAt     int64  `json:"expiresAt"`
		Action        string `json:"action"`
		WalletID      string `json:"walletId"`
		BindingDigest string `json:"bindingDigest"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/owner/passkeys/assert/finish", req, &resp); err != nil {
		return "", time.Time{}, "", "", "", err
	}
	return resp.Proof, time.Unix(resp.ExpiresAt, 0).UTC(), resp.Action, resp.WalletID, resp.BindingDigest, nil
}

func (c *SocketClient) ImportSolanaKeypairFile(ctx context.Context, absPath, name, role, primaryRPCURL string) (WalletPublic, error) {
	return signerCall[WalletPublic](ctx, c, http.MethodPost, "/v1/owner/import-raw", map[string]string{
		"filePath": absPath, "name": name, "role": role, "primaryRpcUrl": primaryRPCURL,
	})
}

func (c *SocketClient) ListWallets(ctx context.Context) ([]WalletPublic, error) {
	return c.readWalletPages(ctx, "", nil)
}

func (c *SocketClient) GetWallet(ctx context.Context, idOrHandle string) (WalletPublic, error) {
	return signerCall[WalletPublic](ctx, c, http.MethodGet, "/v1/wallets/"+url.PathEscape(idOrHandle), nil)
}

func (c *SocketClient) ResolveWallet(ctx context.Context, sel WalletSelector) (WalletPublic, error) {
	return signerCall[WalletPublic](ctx, c, http.MethodPost, "/v1/wallets/resolve", sel)
}

func (c *SocketClient) CreateNativeWallet(ctx context.Context, name, role, primaryRPCURL string) (WalletPublic, error) {
	return c.CreateNativeWalletWithOptions(ctx, NativeWalletCreateOptions{
		Name:          name,
		Role:          role,
		PrimaryRPCURL: primaryRPCURL,
	})
}

func (c *SocketClient) CreateNativeWalletWithOptions(ctx context.Context, opts NativeWalletCreateOptions) (WalletPublic, error) {
	var resp struct {
		Wallet WalletPublic `json:"wallet"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/wallets/create", opts, &resp)
	return resp.Wallet, err
}

func (c *SocketClient) CreateNativeWalletCluster(ctx context.Context, namePrefix string, count int, role, primaryRPCURL string, policyTmpl ...ClusterPolicyTemplate) (string, []WalletPublic, error) {
	var resp struct {
		RootID  string         `json:"rootId"`
		Wallets []WalletPublic `json:"wallets"`
	}
	payload := map[string]any{
		"namePrefix": namePrefix, "count": count, "role": role, "primaryRpcUrl": primaryRPCURL,
	}
	if len(policyTmpl) > 0 && (policyTmpl[0].MaxPerTxLamports > 0 || policyTmpl[0].MaxDailyLamports > 0 || strings.TrimSpace(policyTmpl[0].ApprovalMode) != "") {
		payload["policy"] = policyTmpl[0]
	}
	err := c.do(ctx, http.MethodPost, "/v1/wallets/cluster", payload, &resp)
	return resp.RootID, resp.Wallets, err
}

func (c *SocketClient) AttachExternalWallet(ctx context.Context, custodyMode, name, role, publicKeyB58, primaryRPCURL string) (WalletPublic, error) {
	return signerCall[WalletPublic](ctx, c, http.MethodPost, "/v1/wallets/attach", map[string]string{
		"custody": custodyMode, "name": name, "role": role, "publicKey": publicKeyB58, "primaryRpcUrl": primaryRPCURL,
	})
}

func (c *SocketClient) UpdatePolicy(ctx context.Context, walletID string, next WalletPolicy, confirmLoosen bool, expectedPolicyHash, actor string) (WalletPublic, error) {
	if _, err := policyMicros(next); err != nil {
		return WalletPublic{}, err
	}
	return signerCall[WalletPublic](ctx, c, http.MethodPut, "/v1/wallets/"+url.PathEscape(walletID)+"/policy", map[string]any{
		"policy": next, "confirmLoosen": confirmLoosen, "expectedPolicyHash": expectedPolicyHash, "actor": actor,
	})
}

func (c *SocketClient) UpdatePolicyAndConnections(ctx context.Context, walletID string, next WalletPolicy, nextConn WalletConnections, confirmLoosen bool, expectedPolicyHash, actor string) (WalletPublic, error) {
	if _, err := policyMicros(next); err != nil {
		return WalletPublic{}, err
	}
	return signerCall[WalletPublic](ctx, c, http.MethodPut, "/v1/wallets/"+url.PathEscape(walletID)+"/policy", map[string]any{
		"policy": next, "connections": nextConn, "confirmLoosen": confirmLoosen, "expectedPolicyHash": expectedPolicyHash, "actor": actor,
	})
}

func (c *SocketClient) SetFreeze(ctx context.Context, walletID string, frozen bool, reason, actor string) (WalletPublic, error) {
	return signerCall[WalletPublic](ctx, c, http.MethodPost, "/v1/wallets/"+url.PathEscape(walletID)+"/freeze", map[string]any{
		"frozen": frozen, "reason": reason, "actor": actor,
	})
}

func (c *SocketClient) RenameWallet(ctx context.Context, walletID, name, actor string) (WalletPublic, error) {
	return signerCall[WalletPublic](ctx, c, http.MethodPatch, "/v1/wallets/"+url.PathEscape(walletID), map[string]any{
		"name": name, "actor": actor,
	})
}

func (c *SocketClient) GetGlobalFreeze(ctx context.Context) (GlobalFreezeState, error) {
	return signerCall[GlobalFreezeState](ctx, c, http.MethodGet, "/v1/global-freeze", nil)
}

func (c *SocketClient) SetGlobalFreeze(ctx context.Context, active bool, reason, actor string) (GlobalFreezeState, error) {
	return signerCall[GlobalFreezeState](ctx, c, http.MethodPost, "/v1/global-freeze", map[string]any{
		"active": active, "reason": reason, "actor": actor,
	})
}

func (c *SocketClient) UpdateConnections(ctx context.Context, walletID string, next WalletConnections, actor string) (WalletPublic, error) {
	return signerCall[WalletPublic](ctx, c, http.MethodPut, "/v1/wallets/"+url.PathEscape(walletID)+"/connections", map[string]any{
		"connections": next, "actor": actor,
	})
}

func (c *SocketClient) GetDefaultRPC(ctx context.Context) (WalletRPCStatus, error) {
	return signerCall[WalletRPCStatus](ctx, c, http.MethodGet, "/v1/rpc/default", nil)
}

func (c *SocketClient) SetDefaultRPC(ctx context.Context, primaryURL, fallbackURL, actor string) (WalletRPCStatus, error) {
	return signerCall[WalletRPCStatus](ctx, c, http.MethodPut, "/v1/rpc/default", map[string]string{
		"primaryUrl": primaryURL, "fallbackUrl": fallbackURL, "actor": actor,
	})
}

func (c *SocketClient) SetWalletRPC(ctx context.Context, walletID, primaryURL, fallbackURL, actor string) (WalletPublic, error) {
	return signerCall[WalletPublic](ctx, c, http.MethodPut, "/v1/wallets/"+url.PathEscape(walletID)+"/rpc", map[string]string{
		"primaryUrl": primaryURL, "fallbackUrl": fallbackURL, "actor": actor,
	})
}

func (c *SocketClient) DeleteWallet(ctx context.Context, walletID string) (bool, error) {
	var resp struct {
		Deleted bool `json:"deleted"`
	}
	path := "/v1/wallets/" + url.PathEscape(walletID)
	if digest := removalDigest(ctx); digest != "" {
		path += "?removalDigest=" + url.QueryEscape(digest)
	}
	err := c.do(ctx, http.MethodDelete, path, nil, &resp)
	return resp.Deleted, err
}

func (c *SocketClient) FetchBalance(ctx context.Context, walletID string) (BalanceResult, error) {
	var out BalanceResult
	path := "/v1/wallets/" + url.PathEscape(walletID) + "/balance"
	if isRemovalBalance(ctx) {
		path += "?removal=1"
	}
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *SocketClient) FetchClosableTokenAccounts(ctx context.Context, walletID string) ([]TokenBalance, error) {
	var resp struct {
		Tokens []TokenBalance `json:"tokens"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/wallets/"+url.PathEscape(walletID)+"/closable-tokens", nil, &resp)
	if err != nil {
		return nil, err
	}
	return signerRows(resp.Tokens), nil
}

func (c *SocketClient) FetchWalletHistory(ctx context.Context, walletID string, limit int) ([]OnchainTxRecord, error) {
	if limit <= 0 || limit > 20 {
		limit = 15
	}
	var resp struct {
		Transactions []OnchainTxRecord `json:"transactions"`
	}
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/v1/wallets/%s/history?limit=%d", url.PathEscape(walletID), limit), nil, &resp)
	if err != nil {
		return nil, err
	}
	return signerRows(resp.Transactions), nil
}

func (c *SocketClient) FetchWalletHistoryPage(ctx context.Context, walletID string, limit int, beforeSig string) ([]OnchainTxRecord, error) {
	return c.FetchWalletHistoryPageFiltered(ctx, walletID, limit, beforeSig, nil)
}

func (c *SocketClient) FetchWalletHistoryPageFiltered(ctx context.Context, walletID string, limit int, beforeSig string, skipSigs []string) ([]OnchainTxRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	var resp struct {
		Transactions []OnchainTxRecord `json:"transactions"`
	}
	var err error
	if len(skipSigs) > 0 {
		if len(skipSigs) > 10_000 {
			skipSigs = skipSigs[:10_000]
		}
		err = c.do(ctx, http.MethodPost, fmt.Sprintf("/v1/wallets/%s/history", url.PathEscape(walletID)), map[string]any{
			"limit":    limit,
			"before":   strings.TrimSpace(beforeSig),
			"skipSigs": skipSigs,
		}, &resp)
	} else {
		q := url.Values{}
		q.Set("limit", strconv.Itoa(limit))
		q.Set("page", "1")
		if b := strings.TrimSpace(beforeSig); b != "" {
			q.Set("before", b)
		}
		err = c.do(ctx, http.MethodGet, fmt.Sprintf("/v1/wallets/%s/history?%s", url.PathEscape(walletID), q.Encode()), nil, &resp)
	}
	if err != nil {
		return nil, err
	}
	return signerRows(resp.Transactions), nil
}

func (c *SocketClient) ListCachedWalletHistory(ctx context.Context, walletID string, limit int) ([]OnchainTxRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	var resp struct {
		Transactions []OnchainTxRecord `json:"transactions"`
	}
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/v1/wallets/%s/history?cached=1&limit=%d", url.PathEscape(walletID), limit), nil, &resp)
	if err != nil {
		return nil, err
	}
	return signerRows(resp.Transactions), nil
}

func (c *SocketClient) ListLedgerEntries(ctx context.Context, walletID string, limit int, beforeCreatedAt int64, beforeID string) ([]LedgerEntry, error) {
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	q := url.Values{}
	q.Set("limit", strconv.Itoa(limit))
	if beforeCreatedAt > 0 {
		q.Set("beforeCreatedAt", strconv.FormatInt(beforeCreatedAt, 10))
	}
	if b := strings.TrimSpace(beforeID); b != "" {
		q.Set("beforeId", b)
	}
	var resp struct {
		Entries []LedgerEntry `json:"entries"`
	}
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/v1/wallets/%s/ledger?%s", url.PathEscape(walletID), q.Encode()), nil, &resp)
	if err != nil {
		return nil, err
	}
	return signerRows(resp.Entries), nil
}

func (c *SocketClient) PlanWalletSweep(ctx context.Context, walletID string) (SweepPlan, error) {
	return signerCall[SweepPlan](ctx, c, http.MethodPost, "/v1/wallets/"+url.PathEscape(walletID)+"/sweep/plan", map[string]any{})
}

func (c *SocketClient) ReadWalletAccountsRPC(ctx context.Context, walletID string, addrs []string) (WalletAccountsRPCResult, error) {
	return signerCall[WalletAccountsRPCResult](ctx, c, http.MethodPost, "/v1/wallets/"+url.PathEscape(walletID)+"/rpc-accounts", map[string]any{
		"addrs": addrs,
	})
}

func (c *SocketClient) ReadWalletAccountsSlicedRPC(ctx context.Context, walletID string, addrs []string, offset, length int) (WalletAccountsRPCResult, error) {
	var out WalletAccountsRPCResult
	body := map[string]any{"addrs": addrs}
	if offset >= 0 && length > 0 {
		body["dataSlice"] = map[string]int{"offset": offset, "length": length}
	}
	err := c.do(ctx, http.MethodPost, "/v1/wallets/"+url.PathEscape(walletID)+"/rpc-accounts", body, &out)
	return out, err
}

func (c *SocketClient) ReadDefaultSolanaAccountsSlicedRPC(ctx context.Context, addrs []string, offset, length int) (WalletAccountsRPCResult, error) {
	var out WalletAccountsRPCResult
	body := map[string]any{"addrs": addrs}
	if offset >= 0 && length > 0 {
		body["dataSlice"] = map[string]int{"offset": offset, "length": length}
	}
	err := c.do(ctx, http.MethodPost, "/v1/rpc/default/accounts", body, &out)
	return out, err
}

func (c *SocketClient) ReadWalletRecentBlockhashRPC(ctx context.Context, walletID string) ([32]byte, uint64, error) {
	var resp struct {
		Blockhash            string `json:"blockhash"`
		LastValidBlockHeight uint64 `json:"lastValidBlockHeight"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/wallets/"+url.PathEscape(walletID)+"/rpc-blockhash", map[string]any{}, &resp); err != nil {
		return [32]byte{}, 0, err
	}
	raw, err := Base58Decode(strings.TrimSpace(resp.Blockhash))
	if err != nil || len(raw) != 32 {
		return [32]byte{}, 0, errors.New("invalid blockhash returned by signer")
	}
	var bh [32]byte
	copy(bh[:], raw)
	return bh, resp.LastValidBlockHeight, nil
}

func (c *SocketClient) ReadWalletAddressSignaturesRPC(ctx context.Context, walletID, cluster, addr string, limit int) ([]SolanaSignatureSummary, error) {
	var resp struct {
		Signatures []SolanaSignatureSummary `json:"signatures"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/rpc/signatures", map[string]any{
		"walletId": walletID,
		"cluster":  cluster,
		"addr":     addr,
		"limit":    limit,
	}, &resp)
	return resp.Signatures, err
}

func (c *SocketClient) ReadWalletTxBalanceDeltasRPC(ctx context.Context, walletID, cluster, txSig, ownerPubkey string) (TxBalanceDeltas, error) {
	return signerCall[TxBalanceDeltas](ctx, c, http.MethodPost, "/v1/rpc/tx-deltas", map[string]any{
		"walletId":    walletID,
		"cluster":     cluster,
		"txSignature": txSig,
		"ownerPubkey": ownerPubkey,
	})
}

func (c *SocketClient) SetVerifiedMiningManifest(ctx context.Context, rawEnvelope []byte) (onchain.WENMiningVerifiedManifest, error) {
	var out onchain.WENMiningVerifiedManifest
	err := c.do(ctx, http.MethodPost, "/v1/mining/manifest", map[string]any{
		"rawEnvelope": json.RawMessage(rawEnvelope),
	}, &out)
	return out, err
}

func (c *SocketClient) VerifyMiningWallet(ctx context.Context, walletID, digest string) bool {
	var out struct {
		Verified bool `json:"verified"`
	}
	q := url.Values{"walletId": {walletID}, "digest": {digest}}
	return c.do(ctx, http.MethodGet, "/v1/mining/manifest?"+q.Encode(), nil, &out) == nil && out.Verified
}

func (c *SocketClient) GetVerifiedMiningManifest(ctx context.Context) (*onchain.WENMiningVerifiedManifest, error) {
	var resp struct {
		Manifest *onchain.WENMiningVerifiedManifest `json:"manifest"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/mining/manifest", nil, &resp)
	return resp.Manifest, err
}

func (c *SocketClient) PrepareReview(ctx context.Context, req PrepareReviewRequest) (WalletReview, error) {
	return signerCall[WalletReview](ctx, c, http.MethodPost, "/v1/wallets/"+url.PathEscape(req.WalletID)+"/reviews/prepare", req)
}

func (c *SocketClient) GetReview(ctx context.Context, walletID, reviewID string) (WalletReview, error) {
	return signerCall[WalletReview](ctx, c, http.MethodGet, "/v1/wallets/"+url.PathEscape(walletID)+"/reviews/"+url.PathEscape(reviewID), nil)
}

func (c *SocketClient) ExecuteNativeReview(ctx context.Context, walletID, reviewID, actor string) (LedgerEntry, error) {
	return signerCall[LedgerEntry](ctx, c, http.MethodPost, "/v1/wallets/"+url.PathEscape(walletID)+"/reviews/"+url.PathEscape(reviewID)+"/execute", map[string]string{
		"actor": actor,
	})
}

func (c *SocketClient) SubmitHardwareSignedReview(ctx context.Context, walletID, reviewID, signedTxB64, actor string) (LedgerEntry, error) {
	return signerCall[LedgerEntry](ctx, c, http.MethodPost, "/v1/wallets/"+url.PathEscape(walletID)+"/reviews/"+url.PathEscape(reviewID)+"/submit-signed", map[string]string{
		"signedTxBase64": signedTxB64, "actor": actor,
	})
}

func (c *SocketClient) ReconcileLedgerEntry(ctx context.Context, walletID, entryID string) (LedgerEntry, error) {
	return signerCall[LedgerEntry](ctx, c, http.MethodPost, "/v1/wallets/"+url.PathEscape(walletID)+"/ledger/"+url.PathEscape(entryID)+"/reconcile", nil)
}

func (c *SocketClient) ReconcileWalletPending(ctx context.Context, walletID string) ([]LedgerEntry, error) {
	var resp struct {
		Entries []LedgerEntry `json:"entries"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/wallets/"+url.PathEscape(walletID)+"/ledger/reconcile-pending", nil, &resp)
	return resp.Entries, err
}

func (c *SocketClient) ListActivity(ctx context.Context, walletID string) ([]WalletReview, []LedgerEntry, []AuditEntry, error) {
	var resp struct {
		Reviews []WalletReview `json:"reviews"`
		Ledger  []LedgerEntry  `json:"ledger"`
		Audit   []AuditEntry   `json:"audit"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/wallets/"+url.PathEscape(walletID)+"/activity", nil, &resp)
	return resp.Reviews, resp.Ledger, resp.Audit, err
}

func (c *SocketClient) ExportEncryptedRecovery(ctx context.Context, walletID, passphrase, actor string) ([]byte, string, error) {
	var resp struct {
		Archive     json.RawMessage `json:"archive"`
		Fingerprint string          `json:"fingerprint"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/wallets/"+url.PathEscape(walletID)+"/backup", map[string]string{
		"passphrase": passphrase, "actor": actor,
	}, &resp)
	return resp.Archive, resp.Fingerprint, err
}

func (c *SocketClient) ImportEncryptedRecovery(ctx context.Context, archiveRaw []byte, passphrase, name, role, primaryRPCURL string) (WalletPublic, error) {
	return signerCall[WalletPublic](ctx, c, http.MethodPost, "/v1/wallets/restore", map[string]any{
		"archive": json.RawMessage(archiveRaw), "passphrase": passphrase, "name": name, "role": role, "primaryRpcUrl": primaryRPCURL,
	})
}

func (c *SocketClient) DeriveNextClusterWallet(ctx context.Context, hdRootID, name, role, primaryRPCURL string, policyTmpl ...ClusterPolicyTemplate) (WalletPublic, error) {
	var out WalletPublic
	payload := map[string]any{
		"name": name, "role": role, "primaryRpcUrl": primaryRPCURL,
	}
	if len(policyTmpl) > 0 && (policyTmpl[0].MaxPerTxLamports > 0 || policyTmpl[0].MaxDailyLamports > 0 || strings.TrimSpace(policyTmpl[0].ApprovalMode) != "") {
		payload["policy"] = policyTmpl[0]
	}
	err := c.do(ctx, http.MethodPost, "/v1/wallets/clusters/"+url.PathEscape(hdRootID)+"/derive", payload, &out)
	return out, err
}

func (c *SocketClient) ExportEncryptedHDRootRecovery(ctx context.Context, hdRootID, passphrase, actor string) ([]byte, string, error) {
	var resp struct {
		Archive     json.RawMessage `json:"archive"`
		Fingerprint string          `json:"fingerprint"`
	}
	err := c.do(ctx, http.MethodPost, "/v1/wallets/clusters/"+url.PathEscape(hdRootID)+"/export-recovery", map[string]string{
		"passphrase": passphrase, "actor": actor,
	}, &resp)
	return resp.Archive, resp.Fingerprint, err
}

func (c *SocketClient) PreviewEncryptedHDRootRecovery(ctx context.Context, raw []byte, passphrase string) ([]HDRecoveryAddress, error) {
	return signerCall[[]HDRecoveryAddress](ctx, c, http.MethodPost, "/v1/wallets/clusters/preview-recovery", map[string]any{"archive": json.RawMessage(raw), "passphrase": passphrase})
}

func (c *SocketClient) ImportEncryptedHDRootRecovery(ctx context.Context, archiveRaw []byte, passphrase, namePrefix string, _ int, _, primaryRPCURL string) (string, []WalletPublic, error) {
	var resp recoveryReceipt
	err := c.do(ctx, http.MethodPost, "/v1/wallets/clusters/import-recovery?pages=1", map[string]any{
		"operation":     hdOperation(ctx),
		"archive":       json.RawMessage(archiveRaw),
		"passphrase":    passphrase,
		"namePrefix":    namePrefix,
		"count":         0,
		"role":          RoleVault,
		"primaryRpcUrl": primaryRPCURL,
	}, &resp)
	if err != nil {
		var transport net.Error
		if errors.As(err, &transport) {
			err = errors.Join(ErrAmbiguousState, err)
		}
		return "", nil, err
	}
	if resp.RootID == "" {
		return "", nil, ErrAmbiguousState
	}
	if resp.Total == 0 && len(resp.Wallets) > 0 { // Older signer, single reply.
		return resp.RootID, resp.Wallets, nil
	}
	if err := resp.record(ctx); err != nil {
		return resp.RootID, nil, err
	}
	rows, err := c.readWalletPages(ctx, resp.RootID, resp.IDs)
	if err != nil {
		return resp.RootID, nil, fmt.Errorf("%w: cluster committed, read inventory before retry: %w", ErrAmbiguousState, err)
	}
	return resp.RootID, rows, nil
}

func (c *SocketClient) RegisterHyperliquidAgentKey(ctx context.Context, req HyperliquidKeyRegisterRequest) (HyperliquidKeyPublic, error) {
	return signerCall[HyperliquidKeyPublic](ctx, c, http.MethodPost, "/v1/hyperliquid/keys", req)
}

func (c *SocketClient) GenerateHyperliquidAgentKey(ctx context.Context, req HyperliquidKeyRegisterRequest) (HyperliquidKeyPublic, error) {
	req.AgentPrivateKey = ""
	return signerCall[HyperliquidKeyPublic](ctx, c, http.MethodPost, "/v1/hyperliquid/keys/generate", req)
}

func (c *SocketClient) UpdateHyperliquidAgentKeyPolicy(ctx context.Context, accountID string, req HyperliquidKeyPolicyUpdateRequest) (HyperliquidKeyPublic, error) {
	return signerCall[HyperliquidKeyPublic](ctx, c, http.MethodPatch, "/v1/hyperliquid/keys/"+url.PathEscape(accountID)+"/policy", req)
}

func (c *SocketClient) ListHyperliquidAgentKeys(ctx context.Context) ([]HyperliquidKeyPublic, error) {
	var resp struct {
		Keys []HyperliquidKeyPublic `json:"keys"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/hyperliquid/keys", nil, &resp); err != nil {
		return nil, err
	}
	return signerRows(resp.Keys), nil
}

func (c *SocketClient) DeleteHyperliquidAgentKey(ctx context.Context, accountID string) (bool, error) {
	return c.deleteResource(ctx, "/v1/hyperliquid/keys/"+url.PathEscape(accountID))
}

type hlSignedWithLeverageResp struct {
	venuecrypto.HyperliquidSignedAction
	SignedLeverage *venuecrypto.HyperliquidSignedAction `json:"signedLeverage,omitempty"`
}

func hlSignedLeverageOrNil(sync *HyperliquidLeverageSync) *venuecrypto.HyperliquidSignedAction {
	if sync == nil {
		return nil
	}
	return sync.Signed
}

func (c *SocketClient) signHLOrder(ctx context.Context, accountID, operation string, intent any, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	body := map[string]any{"intent": intent, "policy": policy}
	levSync := HyperliquidLeverageSyncFromCtx(ctx)
	if levSync != nil {
		body["syncLeverage"] = levSync.Intent
	}
	var out hlSignedWithLeverageResp
	err := c.do(ctx, http.MethodPost, "/v1/hyperliquid/keys/"+url.PathEscape(accountID)+"/"+operation, body, &out)
	if err == nil && levSync != nil && out.SignedLeverage != nil {
		levSync.Signed = out.SignedLeverage
		levSync.Intent.Nonce = out.SignedLeverage.Nonce
	}
	return out.HyperliquidSignedAction, err
}

func (c *SocketClient) SignHyperliquidOrder(ctx context.Context, accountID string, intent venuecrypto.HyperliquidOrderIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	return c.signHLOrder(ctx, accountID, "sign-order", intent, policy)
}

func (c *SocketClient) SignHyperliquidModify(ctx context.Context, accountID string, intent venuecrypto.HyperliquidModifyIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	return signerCall[venuecrypto.HyperliquidSignedAction](ctx, c, http.MethodPost, "/v1/hyperliquid/keys/"+url.PathEscape(accountID)+"/sign-modify", map[string]any{
		"intent": intent, "policy": policy,
	})
}

func (c *SocketClient) SignHyperliquidCancel(ctx context.Context, accountID string, intent venuecrypto.HyperliquidCancelIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	return signerCall[venuecrypto.HyperliquidSignedAction](ctx, c, http.MethodPost, "/v1/hyperliquid/keys/"+url.PathEscape(accountID)+"/sign-cancel", map[string]any{
		"intent": intent, "policy": policy,
	})
}

func (c *SocketClient) SignHyperliquidUpdateLeverage(ctx context.Context, accountID string, intent venuecrypto.HyperliquidUpdateLeverageIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	return signerCall[venuecrypto.HyperliquidSignedAction](ctx, c, http.MethodPost, "/v1/hyperliquid/keys/"+url.PathEscape(accountID)+"/sign-leverage", map[string]any{
		"intent": intent, "policy": policy,
	})
}

func (c *SocketClient) SignHyperliquidBatchOrder(ctx context.Context, accountID string, intent venuecrypto.HyperliquidBatchOrderIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	return c.signHLOrder(ctx, accountID, "sign-batch-order", intent, policy)
}

func (c *SocketClient) SignHyperliquidBatchModify(ctx context.Context, accountID string, intent venuecrypto.HyperliquidBatchModifyIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	return signerCall[venuecrypto.HyperliquidSignedAction](ctx, c, http.MethodPost, "/v1/hyperliquid/keys/"+url.PathEscape(accountID)+"/sign-batch-modify", map[string]any{
		"intent": intent, "policy": policy,
	})
}

func (c *SocketClient) SignHyperliquidBatchCancel(ctx context.Context, accountID string, intent venuecrypto.HyperliquidBatchCancelIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	return signerCall[venuecrypto.HyperliquidSignedAction](ctx, c, http.MethodPost, "/v1/hyperliquid/keys/"+url.PathEscape(accountID)+"/sign-batch-cancel", map[string]any{
		"intent": intent, "policy": policy,
	})
}

func (c *SocketClient) SignHyperliquidUpdateIsolatedMargin(ctx context.Context, accountID string, intent venuecrypto.HyperliquidUpdateIsolatedMarginIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	return signerCall[venuecrypto.HyperliquidSignedAction](ctx, c, http.MethodPost, "/v1/hyperliquid/keys/"+url.PathEscape(accountID)+"/sign-isolated-margin", map[string]any{
		"intent": intent, "policy": policy,
	})
}

func (c *SocketClient) SignHyperliquidTwapOrder(ctx context.Context, accountID string, intent venuecrypto.HyperliquidTwapOrderIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	return c.signHLOrder(ctx, accountID, "sign-twap-order", intent, policy)
}

func (c *SocketClient) SignHyperliquidTwapCancel(ctx context.Context, accountID string, intent venuecrypto.HyperliquidTwapCancelIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	return signerCall[venuecrypto.HyperliquidSignedAction](ctx, c, http.MethodPost, "/v1/hyperliquid/keys/"+url.PathEscape(accountID)+"/sign-twap-cancel", map[string]any{
		"intent": intent, "policy": policy,
	})
}

func (c *SocketClient) SignHyperliquidScheduleCancel(ctx context.Context, accountID string, intent venuecrypto.HyperliquidScheduleCancelIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	return signerCall[venuecrypto.HyperliquidSignedAction](ctx, c, http.MethodPost, "/v1/hyperliquid/keys/"+url.PathEscape(accountID)+"/sign-schedule-cancel", map[string]any{
		"intent": intent, "policy": policy,
	})
}

func (c *SocketClient) RegisterLighterAPIKey(ctx context.Context, req LighterKeyRegisterRequest) (LighterKeyPublic, error) {
	return signerCall[LighterKeyPublic](ctx, c, http.MethodPost, "/v1/lighter/keys", req)
}

func (c *SocketClient) GenerateLighterAPIKey(ctx context.Context, req LighterKeyRegisterRequest) (LighterKeyPublic, error) {
	return signerCall[LighterKeyPublic](ctx, c, http.MethodPost, "/v1/lighter/keys/generate", req)
}

func (c *SocketClient) UpdateLighterAPIKeyPolicy(ctx context.Context, accountID string, req LighterKeyPolicyUpdateRequest) (LighterKeyPublic, error) {
	return signerCall[LighterKeyPublic](ctx, c, http.MethodPatch, "/v1/lighter/keys/"+url.PathEscape(accountID)+"/policy", req)
}

func (c *SocketClient) ListLighterAPIKeys(ctx context.Context) ([]LighterKeyPublic, error) {
	var resp struct {
		Keys []LighterKeyPublic `json:"keys"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/lighter/keys", nil, &resp)
	return resp.Keys, err
}

func (c *SocketClient) DeleteLighterAPIKey(ctx context.Context, accountID string) (bool, error) {
	return c.deleteResource(ctx, "/v1/lighter/keys/"+url.PathEscape(accountID))
}

func (c *SocketClient) SignLighterOrder(ctx context.Context, accountID string, intent venuecrypto.LighterOrderIntent, policy venuecrypto.LighterPolicy) (venuecrypto.LighterSignedTx, error) {
	return signerCall[venuecrypto.LighterSignedTx](ctx, c, http.MethodPost, "/v1/lighter/keys/"+url.PathEscape(accountID)+"/sign-order", map[string]any{
		"intent": intent, "policy": policy,
	})
}

func (c *SocketClient) SignLighterModify(ctx context.Context, accountID string, intent venuecrypto.LighterModifyIntent, policy venuecrypto.LighterPolicy) (venuecrypto.LighterSignedTx, error) {
	return signerCall[venuecrypto.LighterSignedTx](ctx, c, http.MethodPost, "/v1/lighter/keys/"+url.PathEscape(accountID)+"/sign-modify", map[string]any{
		"intent": intent, "policy": policy,
	})
}

func (c *SocketClient) SignLighterCancel(ctx context.Context, accountID string, intent venuecrypto.LighterCancelIntent) (venuecrypto.LighterSignedTx, error) {
	return signerCall[venuecrypto.LighterSignedTx](ctx, c, http.MethodPost, "/v1/lighter/keys/"+url.PathEscape(accountID)+"/sign-cancel", map[string]any{
		"intent": intent,
	})
}

func (c *SocketClient) SignLighterCancelAll(ctx context.Context, accountID string, intent venuecrypto.LighterCancelAllIntent) (venuecrypto.LighterSignedTx, error) {
	return signerCall[venuecrypto.LighterSignedTx](ctx, c, http.MethodPost, "/v1/lighter/keys/"+url.PathEscape(accountID)+"/sign-cancel-all", map[string]any{
		"intent": intent,
	})
}

func (c *SocketClient) SignLighterUpdateLeverage(ctx context.Context, accountID string, intent venuecrypto.LighterUpdateLeverageIntent) (venuecrypto.LighterSignedTx, error) {
	return signerCall[venuecrypto.LighterSignedTx](ctx, c, http.MethodPost, "/v1/lighter/keys/"+url.PathEscape(accountID)+"/sign-leverage", map[string]any{
		"intent": intent,
	})
}

func (c *SocketClient) SignLighterUpdateMargin(ctx context.Context, accountID string, intent venuecrypto.LighterUpdateMarginIntent) (venuecrypto.LighterSignedTx, error) {
	return signerCall[venuecrypto.LighterSignedTx](ctx, c, http.MethodPost, "/v1/lighter/keys/"+url.PathEscape(accountID)+"/sign-margin", map[string]any{
		"intent": intent,
	})
}

func (c *SocketClient) SignLighterGroupedOrders(ctx context.Context, accountID string, intent venuecrypto.LighterGroupedOrdersIntent, policy venuecrypto.LighterPolicy) (venuecrypto.LighterSignedTx, error) {
	return signerCall[venuecrypto.LighterSignedTx](ctx, c, http.MethodPost, "/v1/lighter/keys/"+url.PathEscape(accountID)+"/sign-grouped", map[string]any{
		"intent": intent, "policy": policy,
	})
}

func (c *SocketClient) SignLighterChangePubKey(ctx context.Context, accountID string, intent venuecrypto.LighterChangePubKeyIntent, localEVMWalletID string) (venuecrypto.LighterSignedTx, error) {
	return signerCall[venuecrypto.LighterSignedTx](ctx, c, http.MethodPost, "/v1/lighter/keys/"+url.PathEscape(accountID)+"/sign-change-pubkey", map[string]any{
		"intent": intent, "localEvmWalletId": localEVMWalletID,
	})
}

func (c *SocketClient) SignLighterApproveIntegrator(ctx context.Context, accountID string, intent venuecrypto.LighterApproveIntegratorIntent, localEVMWalletID string) (venuecrypto.LighterSignedTx, error) {
	return signerCall[venuecrypto.LighterSignedTx](ctx, c, http.MethodPost, "/v1/lighter/keys/"+url.PathEscape(accountID)+"/sign-approve-integrator", map[string]any{
		"intent": intent, "localEvmWalletId": localEVMWalletID,
	})
}

func (c *SocketClient) SignLighterAuthToken(ctx context.Context, accountID string, deadlineUnixSec int64) (LighterAuthTokenResult, error) {
	return signerCall[LighterAuthTokenResult](ctx, c, http.MethodPost, "/v1/lighter/keys/"+url.PathEscape(accountID)+"/sign-auth-token", map[string]any{
		"deadlineUnixSec": deadlineUnixSec,
	})
}

func (c *SocketClient) GetVaultLockStatus(ctx context.Context) (VaultLockStatus, error) {
	return signerCall[VaultLockStatus](ctx, c, http.MethodGet, "/v1/vault/lock", nil)
}

func (c *SocketClient) LockVault(ctx context.Context, reason, actor string) (VaultLockStatus, error) {
	return signerCall[VaultLockStatus](ctx, c, http.MethodPost, "/v1/vault/lock", map[string]string{"reason": reason, "actor": actor})
}

func (c *SocketClient) UnlockVault(ctx context.Context, password string) (VaultLockStatus, error) {
	return signerCall[VaultLockStatus](ctx, c, http.MethodPost, "/v1/vault/unlock", map[string]string{"password": password})
}

func (c *SocketClient) SetIdleLockMinutes(ctx context.Context, minutes int, actor string) (VaultLockStatus, error) {
	return signerCall[VaultLockStatus](ctx, c, http.MethodPut, "/v1/vault/idle-lock", map[string]any{"idleLockMinutes": minutes, "actor": actor})
}

func (c *SocketClient) SetMainnetLiveEnabled(ctx context.Context, enabled bool, actor string) (SecurityStatus, error) {
	return signerCall[SecurityStatus](ctx, c, http.MethodPut, "/v1/vault/mainnet-live", map[string]any{"enabled": enabled, "actor": actor})
}

func (c *SocketClient) ListEVMWallets(ctx context.Context) ([]EVMWalletPublic, error) {
	var resp struct {
		Wallets []EVMWalletPublic `json:"wallets"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/evm/wallets", nil, &resp); err != nil {
		return nil, err
	}
	return signerRows(resp.Wallets), nil
}

func (c *SocketClient) GetEVMWallet(ctx context.Context, idOrHandle string) (EVMWalletPublic, error) {
	return signerCall[EVMWalletPublic](ctx, c, http.MethodGet, "/v1/evm/wallets/"+url.PathEscape(idOrHandle), nil)
}

func (c *SocketClient) CreateNativeEVMWallet(ctx context.Context, req EVMCreateWalletRequest) (EVMWalletPublic, error) {
	return signerCall[EVMWalletPublic](ctx, c, http.MethodPost, "/v1/evm/wallets/create", req)
}

func (c *SocketClient) AttachWatchEVMWallet(ctx context.Context, req EVMAttachWatchRequest) (EVMWalletPublic, error) {
	return signerCall[EVMWalletPublic](ctx, c, http.MethodPost, "/v1/evm/wallets/attach", req)
}

func (c *SocketClient) UpdateEVMPolicy(ctx context.Context, walletID string, next EVMPolicy, confirmLoosen bool, actor string) (EVMWalletPublic, error) {
	return signerCall[EVMWalletPublic](ctx, c, http.MethodPut, "/v1/evm/wallets/"+url.PathEscape(walletID)+"/policy", map[string]any{
		"policy": next, "confirmLoosen": confirmLoosen, "actor": actor,
	})
}

func (c *SocketClient) SetEVMFreeze(ctx context.Context, walletID string, frozen bool, reason, actor string) (EVMWalletPublic, error) {
	return signerCall[EVMWalletPublic](ctx, c, http.MethodPost, "/v1/evm/wallets/"+url.PathEscape(walletID)+"/freeze", map[string]any{
		"frozen": frozen, "reason": reason, "actor": actor,
	})
}

func (c *SocketClient) RenameEVMWallet(ctx context.Context, walletID, name, actor string) (EVMWalletPublic, error) {
	return signerCall[EVMWalletPublic](ctx, c, http.MethodPatch, "/v1/evm/wallets/"+url.PathEscape(walletID), map[string]any{
		"name": name, "actor": actor,
	})
}

func (c *SocketClient) DeleteEVMWallet(ctx context.Context, walletID string) (bool, error) {
	return c.deleteResource(ctx, "/v1/evm/wallets/"+url.PathEscape(walletID))
}

func (c *SocketClient) GetDefaultEVMRPC(ctx context.Context) (EVMRPCStatus, error) {
	return signerCall[EVMRPCStatus](ctx, c, http.MethodGet, "/v1/evm/rpc/default", nil)
}

func (c *SocketClient) SetDefaultEVMRPC(ctx context.Context, primaryURL, fallbackURL, actor string) (EVMRPCStatus, error) {
	return signerCall[EVMRPCStatus](ctx, c, http.MethodPut, "/v1/evm/rpc/default", map[string]string{
		"primaryUrl": primaryURL, "fallbackUrl": fallbackURL, "actor": actor,
	})
}

func (c *SocketClient) SetEVMWalletRPC(ctx context.Context, walletID, primaryURL, fallbackURL, actor string) (EVMWalletPublic, error) {
	return signerCall[EVMWalletPublic](ctx, c, http.MethodPut, "/v1/evm/wallets/"+url.PathEscape(walletID)+"/rpc", map[string]string{
		"primaryUrl": primaryURL, "fallbackUrl": fallbackURL, "actor": actor,
	})
}

func (c *SocketClient) FetchEVMBalance(ctx context.Context, walletID string, tokenContracts []string) (EVMBalanceResult, error) {
	var out EVMBalanceResult
	q := ""
	if len(tokenContracts) > 0 {
		q = "?tokens=" + url.QueryEscape(strings.Join(tokenContracts, ","))
	}
	err := c.do(ctx, http.MethodGet, "/v1/evm/wallets/"+url.PathEscape(walletID)+"/balance"+q, nil, &out)
	return out, err
}

func (c *SocketClient) SendEVMTransfer(ctx context.Context, walletID string, req EVMSendRequest, actor string) (EVMLedgerEntry, error) {
	return signerCall[EVMLedgerEntry](ctx, c, http.MethodPost, "/v1/evm/wallets/"+url.PathEscape(walletID)+"/send", map[string]any{
		"request": req, "actor": actor,
	})
}

func (c *SocketClient) SignEVMTypedData(ctx context.Context, walletID string, req EVMSignTypedDataRequest, actor string) (EVMSignedTypedData, error) {
	return signerCall[EVMSignedTypedData](ctx, c, http.MethodPost, "/v1/evm/wallets/"+url.PathEscape(walletID)+"/sign-typed-data", map[string]any{
		"request": req, "actor": actor,
	})
}

func (c *SocketClient) ApprovePolymarketContracts(ctx context.Context, walletID string, req PolymarketApprovalRequest, actor string) (PolymarketApprovalResult, error) {
	var out PolymarketApprovalResult
	err := c.do(ctx, http.MethodPost, "/v1/evm/wallets/"+url.PathEscape(walletID)+"/polymarket-approve", map[string]any{
		"request": req, "actor": actor,
	}, &out)
	return out, err
}

func (c *SocketClient) RedeemPolymarketPosition(ctx context.Context, walletID string, req PolymarketRedeemRequest, actor string) (PolymarketRedeemResult, error) {
	var out PolymarketRedeemResult
	err := c.do(ctx, http.MethodPost, "/v1/evm/wallets/"+url.PathEscape(walletID)+"/polymarket-redeem", map[string]any{
		"request": req, "actor": actor,
	}, &out)
	return out, err
}

func (c *SocketClient) ListEVMLedger(ctx context.Context, walletID string, limit int) ([]EVMLedgerEntry, error) {
	var resp struct {
		Entries []EVMLedgerEntry `json:"entries"`
	}
	q := ""
	if limit > 0 {
		q = "?limit=" + strconv.Itoa(limit)
	}
	if err := c.do(ctx, http.MethodGet, "/v1/evm/wallets/"+url.PathEscape(walletID)+"/ledger"+q, nil, &resp); err != nil {
		return nil, err
	}
	return signerRows(resp.Entries), nil
}

func (c *SocketClient) ExportEVMEncryptedRecovery(ctx context.Context, walletID, passphrase, actor string) ([]byte, string, error) {
	var resp struct {
		Archive     json.RawMessage `json:"archive"`
		Fingerprint string          `json:"fingerprint"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/evm/wallets/"+url.PathEscape(walletID)+"/backup", map[string]string{
		"passphrase": passphrase, "actor": actor,
	}, &resp); err != nil {
		return nil, "", err
	}
	return resp.Archive, resp.Fingerprint, nil
}

func (c *SocketClient) ImportEVMEncryptedRecovery(ctx context.Context, archiveRaw []byte, passphrase, name, role, primaryRPCURL string) (EVMWalletPublic, error) {
	return signerCall[EVMWalletPublic](ctx, c, http.MethodPost, "/v1/evm/wallets/restore", map[string]any{
		"archive": json.RawMessage(archiveRaw), "passphrase": passphrase, "name": name, "role": role, "primaryRpcUrl": primaryRPCURL,
	})
}
