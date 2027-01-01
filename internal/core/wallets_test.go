package core

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/dataplugins"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func doV2JSONWithStepUp(t *testing.T, method, url, origin, token, csrf, stepUp, body string) *http.Response {
	t.Helper()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, bodyReader)
	if err != nil {
		t.Fatal(err)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if stepUp != "" {
		req.Header.Set("X-Fased-Step-Up", stepUp)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestWalletsV2HardenedCustodyPoliciesRPCHardwareAndRecovery(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true

	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. Unauthenticated access denied.
	unauth := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets", "", "", "", "", "application/json")
	unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on GET /api/v1/wallets, got %d", unauth.StatusCode)
	}

	// 2. Create native agent wallet with inline Solana RPC -> NEVER returns mnemonic/private key over HTTP!
	createResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf,
		`{"name":"Agent Desk","role":"agent","rpcUrl":"https://mainnet.helius-rpc.com/?api-key=secret-token"}`,
		"application/json",
	)
	rawCreate, _ := io.ReadAll(createResp.Body)
	createResp.Body.Close()
	if createResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/wallets/create failed: code=%d body=%s", createResp.StatusCode, rawCreate)
	}
	createBody := string(rawCreate)
	if strings.Contains(createBody, "mnemonic") || strings.Contains(createBody, "privateKey") || strings.Contains(createBody, "secret-token") {
		t.Fatalf("SECURITY FAILURE: raw secret or RPC key leaked in HTTP response: %s", createBody)
	}
	var created struct {
		Wallet custody.WalletPublic `json:"wallet"`
	}
	if err := json.Unmarshal(rawCreate, &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.Wallet.PublicKey == "" || created.Wallet.RPC.Cluster != "mainnet-beta" || created.Wallet.RPC.Host != "https://mainnet.helius-rpc.com" {
		t.Fatalf("unexpected wallet metadata: %+v", created.Wallet)
	}

	// Settings edits cannot replace the dedicated lifecycle commands.
	for _, field := range []string{"archived", "draining"} {
		next := created.Wallet.Policy
		next.Archived, next.Draining = field == "archived", field == "draining"
		body, err := json.Marshal(map[string]any{"policy": next, "expectedPolicyHash": created.Wallet.Policy.PolicyHash})
		if err != nil {
			t.Fatal(err)
		}
		res := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/wallets/"+created.Wallet.ID+"/policy", ts.URL, token, csrf, string(body), "application/json")
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("settings changed %s outside lifecycle command: status %d", field, res.StatusCode)
		}
	}

	// 3. Old /export raw-secret endpoint MUST NOT EXIST (returns 404).
	legacyExport := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/"+created.Wallet.ID+"/export", ts.URL, token, csrf, `{"passphrase":"secret-pass-123"}`, "application/json")
	legacyExport.Body.Close()
	if legacyExport.StatusCode != http.StatusNotFound {
		t.Fatalf("expected legacy raw /export endpoint removed (404), got %d", legacyExport.StatusCode)
	}

	// 4. Create Vault wallet and confirm autonomous connection binding requires step-up and is hard-blocked (403).
	vaultResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf,
		`{"name":"Reserve Vault","role":"vault","rpcUrl":"https://api.mainnet-beta.solana.com"}`,
		"application/json",
	)
	rawVault, _ := io.ReadAll(vaultResp.Body)
	vaultResp.Body.Close()
	var createdVault struct {
		Wallet custody.WalletPublic `json:"wallet"`
	}
	_ = json.Unmarshal(rawVault, &createdVault)

	// Connections update MUST require step-up (403 owner_password_required before password setup).
	badConn := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/wallets/"+createdVault.Wallet.ID+"/connections", ts.URL, token, csrf,
		`{"agentIds":["wen-operator"],"allowTradeBots":true}`, "application/json")
	rawBadConn, _ := io.ReadAll(badConn.Body)
	badConn.Body.Close()
	if badConn.StatusCode != http.StatusForbidden || !strings.Contains(string(rawBadConn), "owner_password_required") {
		t.Fatalf("expected 403 owner_password_required on /connections before password setup, got code=%d body=%s", badConn.StatusCode, rawBadConn)
	}

	// 5. Fail-closed policy denies transfer before policy loosened; confirmLoosen unlocks bounded execution.
	badRev := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/"+created.Wallet.ID+"/reviews", ts.URL, token, csrf,
		`{"operation":"solana.nativeTransfer","destination":"`+createdVault.Wallet.Handle+`","amountHuman":"0.1"}`,
		"application/json",
	)
	badRev.Body.Close()
	if badRev.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 fail-closed before policy grant, got %d", badRev.StatusCode)
	}

	pol := created.Wallet.Policy
	pol.ApprovalMode = custody.ApprovalBoundedAuto
	pol.Operations = []string{"solana.nativeTransfer"}
	pol.Programs = []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget}
	pol.Destinations = []string{createdVault.Wallet.Handle}
	pol.SOLCap.MaxPerTxRaw = 500_000_000
	pol.SOLCap.MaxDailyRaw = 1_000_000_000
	polPayload, _ := json.Marshal(map[string]any{
		"policy":             pol,
		"confirmLoosen":      true,
		"expectedPolicyHash": created.Wallet.Policy.PolicyHash,
	})
	// Step-up: loosening policy before setting owner password returns 403 owner_password_required.
	noPWPol := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/wallets/"+created.Wallet.ID+"/policy", ts.URL, token, csrf, string(polPayload), "application/json")
	rawNoPW, _ := io.ReadAll(noPWPol.Body)
	noPWPol.Body.Close()
	if noPWPol.StatusCode != http.StatusForbidden || !strings.Contains(string(rawNoPW), "owner_password_required") {
		t.Fatalf("expected 403 owner_password_required before password setup, got code=%d body=%s", noPWPol.StatusCode, rawNoPW)
	}

	// Configure Local owner password & helper for single-use, action-and-wallet-scoped step-up confirmation.
	const ownerPass = "correct-owner-pass-2026"
	pwResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, `{"password":"`+ownerPass+`"}`, "application/json")
	pwResp.Body.Close()
	if pwResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/auth/password failed: %d", pwResp.StatusCode)
	}
	if hasPW, _ := s.hasPassword(t.Context()); !hasPW {
		t.Fatalf("expected hasPassword=true after configuring owner password")
	}

	getScopedStepUpBound := func(action, walletID, bindingDigest string) string {
		t.Helper()
		payload := map[string]string{
			"password": ownerPass,
			"action":   action,
			"walletId": walletID,
		}
		if bindingDigest != "" {
			payload["bindingDigest"] = bindingDigest
		}
		body, _ := json.Marshal(payload)
		resp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/auth/step-up", ts.URL, token, csrf, string(body), "application/json")
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /api/v1/auth/step-up(%s/%s) failed: code=%d body=%s", action, walletID, resp.StatusCode, raw)
		}
		var out struct {
			StepUpToken string `json:"stepUpToken"`
		}
		_ = json.Unmarshal(raw, &out)
		return out.StepUpToken
	}
	getScopedStepUp := func(action, walletID string) string {
		t.Helper()
		return getScopedStepUpBound(action, walletID, "")
	}

	// Vault autonomous binding STILL hard-blocked (403) even with valid step-up!
	connVaultStep := getScopedStepUp("connections", createdVault.Wallet.ID)
	badConnAuthed := doV2JSONWithStepUp(t, http.MethodPut, ts.URL+"/api/v1/wallets/"+createdVault.Wallet.ID+"/connections", ts.URL, token, csrf, connVaultStep,
		`{"agentIds":["wen-operator"],"allowTradeBots":true}`)
	badConnAuthed.Body.Close()
	if badConnAuthed.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 binding vault to autonomous bots/agents, got %d", badConnAuthed.StatusCode)
	}

	// Missing X-Fased-Step-Up header returns 403 step_up_required.
	noStepPol := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/wallets/"+created.Wallet.ID+"/policy", ts.URL, token, csrf, string(polPayload), "application/json")
	rawNoStep, _ := io.ReadAll(noStepPol.Body)
	noStepPol.Body.Close()
	if noStepPol.StatusCode != http.StatusForbidden || !strings.Contains(string(rawNoStep), "step_up_required") {
		t.Fatalf("expected 403 step_up_required, got code=%d body=%s", noStepPol.StatusCode, rawNoStep)
	}

	// Single-use & scope isolation: a "backup" token CANNOT be used on "policy", and once used CANNOT be replayed!
	wrongScopeTok := getScopedStepUp("backup", created.Wallet.ID)
	wrongScopeResp := doV2JSONWithStepUp(t, http.MethodPut, ts.URL+"/api/v1/wallets/"+created.Wallet.ID+"/policy", ts.URL, token, csrf, wrongScopeTok, string(polPayload))
	wrongScopeResp.Body.Close()
	if wrongScopeResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 rejecting backup-scoped token on policy endpoint, got %d", wrongScopeResp.StatusCode)
	}

	// Unbound policy step-up MUST be rejected fail-closed (Wave S-6 digest binding).
	unboundPolStep := getScopedStepUp("policy", created.Wallet.ID)
	unboundPolResp := doV2JSONWithStepUp(t, http.MethodPut, ts.URL+"/api/v1/wallets/"+created.Wallet.ID+"/policy", ts.URL, token, csrf, unboundPolStep, string(polPayload))
	unboundPolResp.Body.Close()
	if unboundPolResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 rejecting unbound policy step-up token, got %d", unboundPolResp.StatusCode)
	}

	nextPol := pol
	nextPol.Role = created.Wallet.Role
	nextPol.Version = created.Wallet.Policy.Version + 1
	polStep := getScopedStepUpBound("policy", created.Wallet.ID, custody.ComputePolicyHash(nextPol))
	polResp := doV2JSONWithStepUp(t, http.MethodPut, ts.URL+"/api/v1/wallets/"+created.Wallet.ID+"/policy", ts.URL, token, csrf, polStep, string(polPayload))
	rawPol, _ := io.ReadAll(polResp.Body)
	polResp.Body.Close()
	if polResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /policy failed: code=%d body=%s", polResp.StatusCode, rawPol)
	}
	// Replaying the already-consumed polStep token on a further policy expansion MUST fail with 403!
	pol2 := pol
	pol2.SOLCap.MaxDailyRaw = 2_000_000_000
	pol2Payload, _ := json.Marshal(map[string]any{
		"policy":        pol2,
		"confirmLoosen": true,
	})
	replayPol := doV2JSONWithStepUp(t, http.MethodPut, ts.URL+"/api/v1/wallets/"+created.Wallet.ID+"/policy", ts.URL, token, csrf, polStep, string(pol2Payload))
	replayPol.Body.Close()
	if replayPol.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 rejecting replayed single-use step-up token, got %d", replayPol.StatusCode)
	}

	// Prepare & execute via native signer -> updates balance/ledger cleanly with fresh execute-scoped step-up.
	revResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/"+created.Wallet.ID+"/reviews", ts.URL, token, csrf,
		`{"operation":"solana.nativeTransfer","destination":"`+createdVault.Wallet.Handle+`","amountHuman":"0.2"}`,
		"application/json",
	)
	rawRev, _ := io.ReadAll(revResp.Body)
	revResp.Body.Close()
	if revResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /reviews failed: code=%d body=%s", revResp.StatusCode, rawRev)
	}
	var revOut struct {
		Review custody.WalletReview `json:"review"`
	}
	_ = json.Unmarshal(rawRev, &revOut)

	// Neither a different review digest nor an unbound token may spend this review.
	wrong := getScopedStepUpBound("execute", created.Wallet.ID, strings.Repeat("f", 64))
	mismatch := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/wallets/"+created.Wallet.ID+"/reviews/"+revOut.Review.ID+"/execute", ts.URL, token, csrf, wrong, "{}")
	mismatch.Body.Close()
	if mismatch.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong digest status %d", mismatch.StatusCode)
	}

	unboundExecStep := getScopedStepUp("execute", created.Wallet.ID)
	unboundExecResp := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/wallets/"+created.Wallet.ID+"/reviews/"+revOut.Review.ID+"/execute", ts.URL, token, csrf, unboundExecStep, `{}`)
	unboundExecResp.Body.Close()
	if unboundExecResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 rejecting unbound execute step-up token, got %d", unboundExecResp.StatusCode)
	}

	execStep := getScopedStepUpBound("execute", created.Wallet.ID, revOut.Review.TxDigest)
	execResp := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/wallets/"+created.Wallet.ID+"/reviews/"+revOut.Review.ID+"/execute", ts.URL, token, csrf, execStep, `{}`)
	execResp.Body.Close()
	if execResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /execute failed: %d", execResp.StatusCode)
	}

	// Wave S-6: DELETE /api/v1/auth/passkeys/{credID} must NOT return 405; with valid step-up it reaches signer (404 for unknown credID).
	delPKStep := getScopedStepUp("passkey-delete", "*")
	delPKResp := doV2JSONWithStepUp(t, http.MethodDelete, ts.URL+"/api/v1/auth/passkeys/nonexistent-cred-id", ts.URL, token, csrf, delPKStep, "")
	delPKResp.Body.Close()
	if delPKResp.StatusCode == http.StatusMethodNotAllowed {
		t.Fatalf("DELETE /api/v1/auth/passkeys/{id} returned 405 Method Not Allowed (regression)")
	}
	if delPKResp.StatusCode != http.StatusNotFound && delPKResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 404/400 for nonexistent passkey delete, got %d", delPKResp.StatusCode)
	}

	// Creating an empty native hot wallet (0 SOL, baseline zero-spend policy) succeeds
	// immediately on an authenticated owner session without an extra password popup.
	instantCreate := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf,
		`{"name":"Instant Hot Agent","role":"agent","rpcUrl":"https://api.mainnet-beta.solana.com"}`, "application/json")
	rawInstant, _ := io.ReadAll(instantCreate.Body)
	instantCreate.Body.Close()
	if instantCreate.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on POST /wallets/create for empty hot wallet, got %d: %s", instantCreate.StatusCode, rawInstant)
	}
	var instantOut struct {
		Wallet custody.WalletPublic `json:"wallet"`
	}
	_ = json.Unmarshal(rawInstant, &instantOut)
	if len(instantOut.Wallet.Policy.Operations) != 0 || instantOut.Wallet.Policy.SOLCap.MaxDailyRaw != 0 {
		t.Fatalf("expected newly created wallet to start fail-closed with zero spend caps, got %+v", instantOut.Wallet.Policy)
	}

	// 6. Attach Hardware Wallet & verify tampered signed tx is rejected cleanly (403).
	hwPub, hwPriv, _ := ed25519.GenerateKey(rand.Reader)
	hwPubB58 := custody.Base58Encode(hwPub)
	attResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/attach", ts.URL, token, csrf,
		`{"custody":"hardware_standard","name":"Ledger Reserve","role":"vault","publicKey":"`+hwPubB58+`","rpcUrl":"https://api.mainnet-beta.solana.com"}`,
		"application/json",
	)
	rawAtt, _ := io.ReadAll(attResp.Body)
	attResp.Body.Close()
	if attResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /attach failed: code=%d body=%s", attResp.StatusCode, rawAtt)
	}
	var hwOut struct {
		Wallet custody.WalletPublic `json:"wallet"`
	}
	_ = json.Unmarshal(rawAtt, &hwOut)
	hwPol := hwOut.Wallet.Policy
	hwPol.Operations = []string{"solana.nativeTransfer"}
	hwPol.Programs = []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget}
	hwPol.Destinations = []string{created.Wallet.PublicKey}
	hwPol.SOLCap.MaxPerTxRaw = 500_000_000
	hwPol.SOLCap.MaxDailyRaw = 1_000_000_000
	hwPolPayload, _ := json.Marshal(map[string]any{
		"policy":             hwPol,
		"confirmLoosen":      true,
		"expectedPolicyHash": hwOut.Wallet.Policy.PolicyHash,
	})
	hwNextPol := hwPol
	hwNextPol.Role = hwOut.Wallet.Role
	hwNextPol.Version = hwOut.Wallet.Policy.Version + 1
	hwPolStep := getScopedStepUpBound("policy", hwOut.Wallet.ID, custody.ComputePolicyHash(hwNextPol))
	hwPolResp := doV2JSONWithStepUp(t, http.MethodPut, ts.URL+"/api/v1/wallets/"+hwOut.Wallet.ID+"/policy", ts.URL, token, csrf, hwPolStep, string(hwPolPayload))
	hwPolResp.Body.Close()
	if hwPolResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /hw policy failed: %d", hwPolResp.StatusCode)
	}

	hwRevResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/"+hwOut.Wallet.ID+"/reviews", ts.URL, token, csrf,
		`{"operation":"solana.nativeTransfer","destination":"`+created.Wallet.PublicKey+`","amountHuman":"0.1"}`,
		"application/json",
	)
	rawHWRev, _ := io.ReadAll(hwRevResp.Body)
	hwRevResp.Body.Close()
	var hwRevOut struct {
		Review custody.WalletReview `json:"review"`
	}
	_ = json.Unmarshal(rawHWRev, &hwRevOut)
	msgBytes, _ := base64.StdEncoding.DecodeString(hwRevOut.Review.UnsignedMsgBase64)
	validSignedTx, _ := custody.SignLegacyMessage(msgBytes, hwPriv)

	tamperedMsg := append([]byte(nil), msgBytes...)
	tamperedMsg[0] ^= 0x01
	badSignedTx, _ := custody.SignLegacyMessage(tamperedMsg, hwPriv)

	badSub := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/"+hwOut.Wallet.ID+"/reviews/"+hwRevOut.Review.ID+"/submit-signed", ts.URL, token, csrf,
		`{"signedTxBase64":"`+base64.StdEncoding.EncodeToString(badSignedTx)+`"}`, "application/json")
	badSub.Body.Close()
	if badSub.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on tampered hardware signed tx, got %d", badSub.StatusCode)
	}

	okSub := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/"+hwOut.Wallet.ID+"/reviews/"+hwRevOut.Review.ID+"/submit-signed", ts.URL, token, csrf,
		`{"signedTxBase64":"`+base64.StdEncoding.EncodeToString(validSignedTx)+`"}`, "application/json")
	okSub.Body.Close()
	if okSub.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on valid hardware signed tx, got %d", okSub.StatusCode)
	}

	// 7. Encrypted Argon2id Backup returns encrypted archive ONLY (no plaintext key) and hits rate limit on excess calls.
	bakResp := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/wallets/"+created.Wallet.ID+"/backup", ts.URL, token, csrf, wrongScopeTok, `{"passphrase":"secret-pass-2026"}`)
	rawBak, _ := io.ReadAll(bakResp.Body)
	bakResp.Body.Close()
	if bakResp.StatusCode != http.StatusOK || !strings.Contains(string(rawBak), `"fased-recovery/1"`) {
		t.Fatalf("POST /backup failed: code=%d body=%s", bakResp.StatusCode, rawBak)
	}

	// Rate limit check on repeated backup requests (5/min limit).
	hit429 := false
	for i := 0; i < 6; i++ {
		extra := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/wallets/"+created.Wallet.ID+"/backup", ts.URL, token, csrf, "spent-tok", `{"passphrase":"secret-pass-2026"}`)
		extra.Body.Close()
		if extra.StatusCode == http.StatusTooManyRequests {
			hit429 = true
			break
		}
	}
	if !hit429 {
		t.Fatalf("expected 429 rate limit on repeated sensitive wallet endpoints")
	}
}

func TestWalletsV2OutOfProcessSignerSocketAndPasswordDisablesAutoEnter(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	signerDir := t.TempDir()
	signerSvc, err := custody.NewService(custody.Config{
		DataDir:     signerDir,
		FixtureMode: true,
		FastKDF:     true,
	})
	if err != nil {
		t.Fatalf("custody.NewService: %v", err)
	}
	t.Cleanup(func() { _ = signerSvc.Close() })
	sockPath := filepath.Join(signerDir, "app.sock")
	sockSrv, err := custody.StartSocketServerAt(signerSvc, sockPath, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt: %v", err)
	}
	t.Cleanup(func() { _ = sockSrv.Close(t.Context()) })

	s := fixtureStore(t)
	s.providerFixture = true
	s.ConfigureCustodySocket(sockPath)
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. List wallets confirms out-of-process isolated signer posture.
	listResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets", "", token, "", "", "application/json")
	rawList, _ := io.ReadAll(listResp.Body)
	listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || !strings.Contains(string(rawList), `"processIsolated":true`) {
		t.Fatalf("expected processIsolated=true from GET /api/v1/wallets, got code=%d body=%s", listResp.StatusCode, rawList)
	}

	// 2. Creating a wallet works via socket and core's dataDir never creates signer-vault/.
	cr := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf,
		`{"name":"Isolated Bot","role":"agent","rpcUrl":"https://api.mainnet-beta.solana.com"}`, "application/json")
	rawCR, _ := io.ReadAll(cr.Body)
	cr.Body.Close()
	if cr.StatusCode != http.StatusOK {
		t.Fatalf("socket create wallet failed: %d", cr.StatusCode)
	}
	var createdSock struct {
		Wallet custody.WalletPublic `json:"wallet"`
	}
	_ = json.Unmarshal(rawCR, &createdSock)
	if _, err := os.Stat(filepath.Join(s.dir, "signer-vault")); !os.IsNotExist(err) {
		t.Fatalf("expected core dir to have NO signer-vault/, got err=%v", err)
	}

	// 2b. Creating a native signing wallet IMMEDIATELY disables passwordless local auto-entry even before password setup!
	prePWLocalReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/api/v1/auth/local", strings.NewReader(`{"action":"browser"}`))
	prePWLocalReq.Header.Set("Origin", ts.URL)
	prePWLocalReq.Header.Set("Content-Type", "application/json")
	prePWLocalReq.Header.Set("X-Fased-Local", "1")
	prePWLocalResp, err := http.DefaultClient.Do(prePWLocalReq)
	if err != nil {
		t.Fatalf("POST /api/v1/auth/local pre-pw: %v", err)
	}
	prePWLocalResp.Body.Close()
	if prePWLocalResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 blocking passwordless local auto-entry once native wallet exists, got %d", prePWLocalResp.StatusCode)
	}

	// 3. Setting Local owner password enrolls in-signer owner auth too, blocking direct app.sock /backup without proof!
	pwResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, `{"password":"correct-owner-pass-2026"}`, "application/json")
	pwResp.Body.Close()
	if pwResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/auth/password failed: %d", pwResp.StatusCode)
	}
	directClient, err := custody.NewSocketClient(sockPath)
	if err != nil {
		t.Fatalf("NewSocketClient: %v", err)
	}
	defer directClient.Close()
	if _, _, err := directClient.ExportEncryptedRecovery(ctx, createdSock.Wallet.ID, "attacker-pass-2026", "compromised-app"); err == nil {
		t.Fatalf("expected compromised direct app.sock /backup call to be rejected by fased-signer")
	}

	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/api/v1/auth/local", strings.NewReader(`{"action":"browser"}`))
	req.Header.Set("Origin", ts.URL)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Fased-Local", "1")
	localResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/v1/auth/local: %v", err)
	}
	localResp.Body.Close()
	if localResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 blocking passwordless local auto-entry after owner password set, got %d", localResp.StatusCode)
	}

	// 4. Creating an empty native wallet works immediately without extra step-up even after owner password is set.
	create2 := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf,
		`{"name":"Zero Popup Trader","role":"trading","rpcUrl":"https://api.mainnet-beta.solana.com"}`, "application/json")
	rawC2, _ := io.ReadAll(create2.Body)
	create2.Body.Close()
	if create2.StatusCode != http.StatusOK {
		t.Fatalf("expected instant empty hot-wallet creation without step-up, got %d: %s", create2.StatusCode, rawC2)
	}
}

func TestWalletsVaultLockUnlockAndIdlePolicyHTTP(t *testing.T) {
	t.Parallel()
	signerDir := t.TempDir()
	signerSvc, err := custody.NewService(custody.Config{
		DataDir:     signerDir,
		FixtureMode: true,
		FastKDF:     true,
	})
	if err != nil {
		t.Fatalf("custody.NewService: %v", err)
	}
	t.Cleanup(func() { _ = signerSvc.Close() })
	sockSrv, err := custody.StartSocketServerAt(signerSvc, filepath.Join(signerDir, "app.sock"), os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt: %v", err)
	}
	t.Cleanup(func() { _ = sockSrv.Close(t.Context()) })

	s := fixtureStore(t)
	s.providerFixture = true
	s.ConfigureCustodySocket(sockSrv.SocketPath())
	ts, token, csrf := startV2HTTPTestServer(t, s)

	pwResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, `{"password":"vault-http-owner-2026"}`, "application/json")
	pwResp.Body.Close()
	if pwResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/auth/password: %d", pwResp.StatusCode)
	}

	cr := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf,
		`{"name":"Lockable Wallet","role":"trading","rpcUrl":"https://api.devnet.solana.com"}`, "application/json")
	if cr.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(cr.Body)
		cr.Body.Close()
		t.Fatalf("create wallet: %d %s", cr.StatusCode, raw)
	}
	cr.Body.Close()

	// 1. Lock vault instantaneously (no step-up required).
	lockResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/vault/lock", ts.URL, token, csrf, `{}`, "application/json")
	rawLock, _ := io.ReadAll(lockResp.Body)
	lockResp.Body.Close()
	if lockResp.StatusCode != http.StatusOK || !strings.Contains(string(rawLock), `"locked":true`) {
		t.Fatalf("POST /vault/lock: code=%d body=%s", lockResp.StatusCode, rawLock)
	}

	// 2. Creating a wallet while locked MUST return 423 Locked with code="vault_locked".
	crLocked := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf,
		`{"name":"Should Fail","role":"trading","rpcUrl":"https://api.devnet.solana.com"}`, "application/json")
	rawCrLocked, _ := io.ReadAll(crLocked.Body)
	crLocked.Body.Close()
	if crLocked.StatusCode != http.StatusLocked || !strings.Contains(string(rawCrLocked), `"vault_locked"`) {
		t.Fatalf("expected 423 vault_locked while vault locked, got %d: %s", crLocked.StatusCode, rawCrLocked)
	}

	// 3. GET /api/v1/wallets still succeeds and surfaces security.vaultLocked=true.
	listResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets", "", token, "", "", "application/json")
	rawList, _ := io.ReadAll(listResp.Body)
	listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || !strings.Contains(string(rawList), `"vaultLocked":true`) {
		t.Fatalf("expected 200 and vaultLocked=true on GET /wallets, got %d: %s", listResp.StatusCode, rawList)
	}

	// 4. Wrong password on /vault/unlock fails with 403.
	badUnlock := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/vault/unlock", ts.URL, token, csrf, `{"password":"wrong-password-123"}`, "application/json")
	badUnlock.Body.Close()
	if badUnlock.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong password on /vault/unlock, got %d", badUnlock.StatusCode)
	}

	// 5. Correct password unlocks vault and restores wallet creation.
	okUnlock := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/vault/unlock", ts.URL, token, csrf, `{"password":"vault-http-owner-2026"}`, "application/json")
	rawUnlock, _ := io.ReadAll(okUnlock.Body)
	okUnlock.Body.Close()
	if okUnlock.StatusCode != http.StatusOK || !strings.Contains(string(rawUnlock), `"locked":false`) {
		t.Fatalf("POST /vault/unlock: %d %s", okUnlock.StatusCode, rawUnlock)
	}

	// 5b. Lock again and verify empty-password X-Fased-Step-Up (vault-unlock/*) unlocks via step-up header!
	lockAgain := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/vault/lock", ts.URL, token, csrf, `{}`, "application/json")
	lockAgain.Body.Close()
	if lockAgain.StatusCode != http.StatusOK {
		t.Fatalf("POST /vault/lock(2): %d", lockAgain.StatusCode)
	}
	unlockStepUp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/auth/step-up", ts.URL, token, csrf,
		`{"password":"vault-http-owner-2026","action":"vault-unlock","walletId":"*"}`, "application/json")
	rawUnlockStep, _ := io.ReadAll(unlockStepUp.Body)
	unlockStepUp.Body.Close()
	if unlockStepUp.StatusCode != http.StatusOK {
		t.Fatalf("step-up vault-unlock: %d %s", unlockStepUp.StatusCode, rawUnlockStep)
	}
	var unlockStepRes struct {
		StepUpToken string `json:"stepUpToken"`
	}
	_ = json.Unmarshal(rawUnlockStep, &unlockStepRes)
	stepUnlock := doV2JSONWithStepUp(t, http.MethodPost, ts.URL+"/api/v1/wallets/vault/unlock", ts.URL, token, csrf, unlockStepRes.StepUpToken, `{}`)
	rawStepUnlock, _ := io.ReadAll(stepUnlock.Body)
	stepUnlock.Body.Close()
	if stepUnlock.StatusCode != http.StatusOK || !strings.Contains(string(rawStepUnlock), `"locked":false`) {
		t.Fatalf("POST /vault/unlock via X-Fased-Step-Up failed: %d %s", stepUnlock.StatusCode, rawStepUnlock)
	}

	// 6. Step-up configures idle auto-lock minutes.
	stepUp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/auth/step-up", ts.URL, token, csrf,
		`{"password":"vault-http-owner-2026","action":"vault-policy","walletId":"*"}`, "application/json")
	rawStep, _ := io.ReadAll(stepUp.Body)
	stepUp.Body.Close()
	if stepUp.StatusCode != http.StatusOK {
		t.Fatalf("step-up vault-policy: %d %s", stepUp.StatusCode, rawStep)
	}
	var stepRes struct {
		StepUpToken string `json:"stepUpToken"`
	}
	_ = json.Unmarshal(rawStep, &stepRes)

	idleResp := doV2JSONWithStepUp(t, http.MethodPut, ts.URL+"/api/v1/wallets/vault/idle-lock", ts.URL, token, csrf, stepRes.StepUpToken, `{"idleLockMinutes":10}`)
	rawIdle, _ := io.ReadAll(idleResp.Body)
	idleResp.Body.Close()
	if idleResp.StatusCode != http.StatusOK || !strings.Contains(string(rawIdle), `"idleLockMinutes":10`) {
		t.Fatalf("PUT /vault/idle-lock: %d %s", idleResp.StatusCode, rawIdle)
	}
}

func TestWalletsListFastAnchorAndAuditVerifyEndpoint(t *testing.T) {
	t.Parallel()
	signerDir := t.TempDir()
	signerSvc, err := custody.NewService(custody.Config{
		DataDir:     signerDir,
		FixtureMode: true,
		FastKDF:     true,
	})
	if err != nil {
		t.Fatalf("custody.NewService: %v", err)
	}
	t.Cleanup(func() { _ = signerSvc.Close() })
	sockSrv, err := custody.StartSocketServerAt(signerSvc, filepath.Join(signerDir, "app.sock"), os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt: %v", err)
	}
	t.Cleanup(func() { _ = sockSrv.Close(t.Context()) })

	for i := 0; i < 20; i++ {
		if _, cErr := signerSvc.CreateNativeWallet(t.Context(), fmt.Sprintf("HTTP-Fast-%02d", i), custody.RoleTrading, "https://api.devnet.solana.com"); cErr != nil {
			t.Fatalf("CreateNativeWallet(%d): %v", i, cErr)
		}
	}

	s := fixtureStore(t)
	s.providerFixture = true
	s.ConfigureCustodySocket(sockSrv.SocketPath())
	ts, token, _ := startV2HTTPTestServer(t, s)

	// Warm up + measure GET /api/v1/wallets.
	warm := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets", "", token, "", "", "application/json")
	warm.Body.Close()
	if warm.StatusCode != http.StatusOK {
		t.Fatalf("warmup GET /wallets: %d", warm.StatusCode)
	}
	start := time.Now()
	const iters = 5
	for i := 0; i < iters; i++ {
		resp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets", "", token, "", "", "application/json")
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /wallets iter %d: %d %s", i, resp.StatusCode, raw)
		}
		var out struct {
			Count                  int  `json:"count"`
			SocketReady            bool `json:"socketReady"`
			MiningSignerCompatible bool `json:"miningSignerCompatible"`
			AuditChainCount        int  `json:"auditChainCount"`
			AuditChainVerified     bool `json:"auditChainVerified"`
		}
		if uErr := json.Unmarshal(raw, &out); uErr != nil {
			t.Fatalf("unmarshal GET /wallets: %v", uErr)
		}
		if out.Count != 20 || !out.MiningSignerCompatible || !out.SocketReady || !out.AuditChainVerified || out.AuditChainCount < 20 {
			t.Fatalf("unexpected GET /wallets response: %+v", out)
		}
	}
	avg := time.Since(start) / iters
	t.Logf("GET /api/v1/wallets (20 wallets, isolated socket) avg=%v", avg)

	// 1. On-demand /audit/verify passes before tamper.
	vOK := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/audit/verify", "", token, "", "", "application/json")
	rawOK, _ := io.ReadAll(vOK.Body)
	vOK.Body.Close()
	if vOK.StatusCode != http.StatusOK || !strings.Contains(string(rawOK), `"auditChainVerified":true`) {
		t.Fatalf("GET /audit/verify before tamper: %d %s", vOK.StatusCode, rawOK)
	}

	// 2. Tamper one audit row in SQLite; GET /wallets still uses O(1) anchor, while /audit/verify catches it!
	dbPath := filepath.Join(signerDir, "signer-vault", "custody.sqlite")
	db, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	if _, err := db.Exec(`UPDATE audit_log SET payload_json = replace(payload_json, 'wallet_created', 'wallet_tampered') WHERE rowid = (SELECT MIN(rowid) FROM audit_log)`); err != nil {
		_ = db.Close()
		t.Fatalf("tamper audit_log: %v", err)
	}
	_ = db.Close()

	vBad := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/audit/verify", "", token, "", "", "application/json")
	rawBad, _ := io.ReadAll(vBad.Body)
	vBad.Body.Close()
	if vBad.StatusCode != http.StatusOK || !strings.Contains(string(rawBad), `"auditChainVerified":false`) {
		t.Fatalf("expected GET /audit/verify to detect tampered audit row, got %d %s", vBad.StatusCode, rawBad)
	}
}

func TestStepUpHeaderAndScopeContract(t *testing.T) {
	t.Parallel()
	if stepUpHeaderName != "X-Fased-Step-Up" {
		t.Fatalf("stepUpHeaderName = %q, want X-Fased-Step-Up", stepUpHeaderName)
	}
	for _, act := range []string{
		"execute", "execute-batch", "unfreeze-cluster",
		"wallet-create", "trigger-order", "mining-claim-all",
		"policy", "unfreeze", "connections", "rpc", "backup", "delete",
		"restore", "passkey-register", "passkey-delete", "vault-unlock",
		"vault-policy", "hyperliquid-key", "hyperliquid-sign",
	} {
		if !custody.RequiresOwnerProof(act) {
			t.Fatalf("expected custody.RequiresOwnerProof(%q) to be true", act)
		}
		normAct, normWID := custody.NormalizeOwnerScope(" "+act+" ", "")
		if normAct != act || normWID != "*" {
			t.Fatalf("custody.NormalizeOwnerScope(%q, \"\") = (%q, %q), want (%q, \"*\")", act, normAct, normWID, act)
		}
	}
}

func TestWalletBalancesSummaryEndpoint(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)

	for _, name := range []string{"Wallet One", "Wallet Two"} {
		resp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf,
			fmt.Sprintf(`{"name":%q,"role":"agent","rpcUrl":"https://api.mainnet-beta.solana.com"}`, name),
			"application/json",
		)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("create %s status=%d", name, resp.StatusCode)
		}
	}

	sumResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/balances/summary", ts.URL, token, "", "", "application/json")
	rawSum, _ := io.ReadAll(sumResp.Body)
	sumResp.Body.Close()
	if sumResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /wallets/balances/summary status=%d body=%s", sumResp.StatusCode, rawSum)
	}
	var out struct {
		Balances map[string]custody.BalanceResult `json:"balances"`
	}
	if err := json.Unmarshal(rawSum, &out); err != nil {
		t.Fatalf("decode summary response: %v", err)
	}
	if len(out.Balances) != 2 {
		t.Fatalf("expected 2 wallet balances in summary, got %d (%s)", len(out.Balances), rawSum)
	}
	_ = onchain.SOL
}

func TestWalletBalancesSummarySingleCreditAndNonClobberingCache(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = false
	var batchCalls int
	s.marketDataTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var raw []byte
		if r.Body != nil {
			raw, _ = io.ReadAll(r.Body)
		}
		var req struct {
			Method string `json:"method"`
			Params []any  `json:"params"`
		}
		_ = json.Unmarshal(raw, &req)
		switch req.Method {
		case "getGenesisHash":
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":"` + custody.SolanaDevnetGenesis + `"}`))}, nil
		case "getSlot":
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":100}`))}, nil
		case "getMultipleAccounts":
			batchCalls++
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"value":[{"owner":"11111111111111111111111111111111","lamports":2000000000}]}}`))}, nil
		default:
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{}}`))}, nil
		}
	})

	svc, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := svc.CreateNativeWallet(t.Context(), "Summary Helius", custody.RoleTrading, "https://devnet.helius-rpc.com/?api-key=summary-test")
	if err != nil {
		t.Fatal(err)
	}
	ts, token, _ := startV2HTTPTestServer(t, s)

	r1 := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/balances/summary", ts.URL, token, "", "", "application/json")
	r1.Body.Close()
	if r1.StatusCode != http.StatusOK || batchCalls != 1 {
		t.Fatalf("first balances/summary status=%d batchCalls=%d", r1.StatusCode, batchCalls)
	}
	// Second call within TTL must hit walletSummaryCache with 0 RPC calls.
	r2 := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/balances/summary", ts.URL, token, "", "", "application/json")
	r2.Body.Close()
	if r2.StatusCode != http.StatusOK || batchCalls != 1 {
		t.Fatalf("cached balances/summary status=%d batchCalls=%d (want 1)", r2.StatusCode, batchCalls)
	}
	// Verify Helius credits recorded = 1 (not 2!).
	qList, err := s.Quotas.ListServiceQuotas(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var heliusCr int64
	for _, q := range qList {
		if q.ServiceID == "helius" {
			heliusCr = q.CreditsToday
		}
	}
	if heliusCr != 1 {
		t.Fatalf("expected exactly 1 Helius credit for single balances/summary batch (no double count), got %d", heliusCr)
	}
	for _, suffix := range []string{"?force=1", ""} {
		r := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/balances/summary"+suffix, ts.URL, token, "", "", "application/json")
		var payload struct {
			Balances map[string]custody.BalanceResult `json:"balances"`
		}
		err := json.NewDecoder(r.Body).Decode(&payload)
		r.Body.Close()
		got := payload.Balances[w.ID]
		if err != nil || got.Cluster != w.RPC.Cluster || got.Lamports != 2_000_000_000 || len(got.Tokens) != 0 {
			t.Errorf("summary %q reused foreign balance or tokens, cluster=%q tokens=%d err=%v", suffix, got.Cluster, len(got.Tokens), err)
		}
	}
}

func TestC7HostScope(t *testing.T) {
	s := fixtureStore(t)
	claimFixture(t, s)
	server, token, csrf := startV2HTTPTestServer(t, s)
	h := server.Config.Handler.(*HTTPHandler)
	// Host-only password confirmations do not depend on a reachable signer.
	s.ConfigureCustodySocket(filepath.Join(t.TempDir(), "absent.sock"))
	for _, tc := range []struct {
		action, wallet string
		want           int
	}{
		{"task-activate", "*", 400}, {"polymarket-order", "", 400}, {"execute", "@wallet: *", 400},
		{"task-activate", "task-A", 200}, {"polymarket-order", "account-A", 200}, {"polymarket-approve", "account-A", 503},
	} {
		body, _ := json.Marshal(map[string]string{"password": testPassword, "action": tc.action, "walletId": tc.wallet})
		resp := stage4Req(h, "POST", server.URL, "/api/v1/auth/step-up", string(body), token, server.URL, csrf)
		if resp.Code != tc.want {
			t.Errorf("%s/%s status %d want %d", tc.action, tc.wallet, resp.Code, tc.want)
			continue
		}
		if tc.want != 200 {
			continue
		}
		var out struct{ StepUpToken string }
		if json.Unmarshal(resp.Body.Bytes(), &out) != nil || out.StepUpToken == "" {
			t.Fatal("missing confirmation")
		}
		if _, ok := h.confirmations.Consume(s.now(), out.StepUpToken, tokenHash(token), tc.action, "other", "", false); ok {
			t.Error("wrong target")
		}
		if proof, ok := h.confirmations.Consume(s.now(), out.StepUpToken, tokenHash(token), tc.action, tc.wallet, "", false); !ok || proof != "" {
			t.Error("host confirmation scope or proof")
		}
	}
}

func TestStageCAuditOptionalStepUpUnavailable(t *testing.T) {
	s := fixtureStore(t)
	s.ConfigureCustodySocket(filepath.Join(t.TempDir(), "absent.sock"))
	h := &HTTPHandler{store: s}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	if _, allowed := h.requireStepUpIfOwnerAuthConfigured(w, r, "session", "task-activate", "task"); allowed || w.Code != 500 {
		t.Fatalf("unavailable authentication treated as unconfigured: allowed=%t status=%d", allowed, w.Code)
	}
}

func TestD1WalletRouteShape(t *testing.T) {
	s := fixtureStore(t)
	ts, token, csrf := startV2HTTPTestServer(t, s)
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "a/extra/backup", 404}, {"GET", "a/extra/reviews", 404}, {"GET", "a/extra/sweep/plan", 404},
		{"GET", "a/backup", 405}, {"GET", "a/reviews", 405}, {"GET", "a/sweep/plan", 405},
		{"POST", "a/reviews/r/unknown", 404}, {"POST", "a/ledger/l/extra/reconcile", 404},
		{"POST", "a/backup", 400}, {"GET", "panic-evacuate", 404},
	} {
		resp := doV2JSONWithStepUp(t, tc.method, ts.URL+"/api/v1/wallets/"+tc.path, ts.URL, token, csrf, "", `{"unexpected":true}`)
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("%s %s: %d, want %d", tc.method, tc.path, resp.StatusCode, tc.want)
		}
	}
}

func TestD1WalletProviderChanges(t *testing.T) {
	s := fixtureStore(t)
	claimFixture(t, s)
	ts, token, csrf := startV2HTTPTestServer(t, s)
	h := ts.Config.Handler.(*HTTPHandler)
	url := ts.URL + "/api/v1/wallets/rpc/helius-usage"
	for _, tc := range []struct {
		body  string
		proof bool
		want  int
	}{
		{`{"action":"clear"}`, false, 403},
		{`{"action":"unknown","projectId":"fixture-project","apiKey":"fixture-example"}`, true, 400},
		{`{"action":"clear"}`, true, 200},
	} {
		var proof string
		if tc.proof {
			var err error
			proof, _, err = h.issueStepUpTokenBound(token, "rpc", "helius-usage", "", "")
			if err != nil {
				t.Fatal(err)
			}
		}
		resp := doV2JSONWithStepUp(t, http.MethodPut, url, ts.URL, token, csrf, proof, tc.body)
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("project status %d, want %d", resp.StatusCode, tc.want)
		}
	}
}

type pendingWalletSigner struct {
	custody.Backend
	submissions int
}

func (*pendingWalletSigner) GetWallet(context.Context, string) (custody.WalletPublic, error) {
	w := custody.WalletPublic{ID: "a", PublicKey: "pk", Role: custody.RoleTrading, Custody: custody.CustodyHardware}
	w.RPC.Cluster, w.RPC.GenesisHash, w.RPC.Configured = "devnet", "genesis", true
	w.Policy.PolicyHash = "policy"
	return w, nil
}

func (b *pendingWalletSigner) GetReview(ctx context.Context, id, review string) (custody.WalletReview, error) {
	w, _ := b.GetWallet(ctx, id)
	return custody.WalletReview{ID: review, WalletID: w.ID, Role: w.Role, Custody: w.Custody, GenesisHash: w.RPC.GenesisHash, PolicyHash: w.Policy.PolicyHash, ConnectionsHash: custody.ComputeConnectionsHash(w.Connections), TxDigest: "digest"}, nil
}

func (b *pendingWalletSigner) SubmitHardwareSignedReview(context.Context, string, string, string, string) (custody.LedgerEntry, error) {
	b.submissions++
	return custody.LedgerEntry{ID: "pending", WalletID: "a", ReviewID: "r", Cluster: "devnet", PolicyHash: "policy", TxSignature: "sig", State: custody.LedgerBroadcast}, custody.ErrAmbiguousState
}

func TestD1WalletPendingReceipt(t *testing.T) {
	ts, token, csrf := startV2HTTPTestServer(t, fixtureStore(t))
	h := ts.Config.Handler.(*HTTPHandler)
	b := &pendingWalletSigner{}
	for _, tc := range []struct {
		op   string
		want int
	}{{"reviews/r/execute", 403}, {"reviews/r/submit-signed", 202}} {
		r := httptest.NewRequest("POST", ts.URL+"/api/v1/wallets/a/"+tc.op, strings.NewReader(`{"signedTxBase64":"fixture"}`))
		r.Header.Set("Origin", ts.URL)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		w := httptest.NewRecorder()
		h.walletItem(w, r, token, b, "a", tc.op)
		if w.Code != tc.want {
			t.Fatalf("%s: %d %s", tc.op, w.Code, w.Body)
		}
		if w.Code == 202 {
			var out struct {
				Entry custody.LedgerEntry
				Error string
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Entry.ID != "pending" || out.Error == "" {
				t.Fatal("lost ambiguous receipt")
			}
		}
	}
	if b.submissions != 1 {
		t.Fatalf("hardware submissions = %d", b.submissions)
	}
}

func TestM1HeliusAdmission(t *testing.T) {
	s := fixtureStore(t)
	claimFixture(t, s)
	ts, token, csrf := startV2HTTPTestServer(t, s)
	h := ts.Config.Handler.(*HTTPHandler)
	const path = "/api/v1/wallets/rpc/helius-usage"
	const clearAll = `{"action":"clear"}`
	if err := s.feeds.ChangeHeliusProject(dataplugins.HeliusProjectChange{ID: "entry", Label: "Fixture", ProjectID: "fixture-project", APIKey: "fixture-key", LowCreditPct: 20}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(s.dir, "helius-admin.json")
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	writes, calls, alerts := 0, 0, 0
	s.feeds.WritePrivate = func(string, any) error { writes++; return nil }
	s.feeds.Fixture = func() bool { return false }
	s.feeds.Transport = func(bool) http.RoundTripper {
		return roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"creditsUsed":99,"creditsRemaining":1}`))}, nil
		})
	}
	s.feeds.LowCredits = func(context.Context, dataplugins.HeliusProjectUsageReport, string) { alerts++ }
	for _, tc := range []struct {
		method, body, approval string
		want                   int
	}{
		{"POST", clearAll, "", 405}, {"PUT", "", "", 415}, {"PUT", "{", "", 400}, {"PUT", clearAll + "{}", "", 400},
		{"PUT", clearAll + strings.Repeat(" ", 8192), "", 400}, {"PUT", `{"unknown":true}`, "", 400},
		{"PUT", clearAll, "csrf", 403}, {"PUT", clearAll, "", 403}, {"PUT", clearAll, "session", 403},
		{"PUT", clearAll, "scope", 403}, {"PUT", clearAll, "expired", 403},
		{"PUT", "null", "ok", 400}, {"PUT", "{}", "ok", 400}, {"PUT", `{"projectId":"","apiKey":""}`, "ok", 400},
		{"PUT", `{"action":"clear","id":"entry"}`, "ok", 400}, {"PUT", `{"action":"delete","id":"entry","apiKey":"fixture-key"}`, "ok", 400},
		{"PUT", `{"action":"upsert","projectId":"abc"}`, "ok", 400},
	} {
		session, target, now, header := token, "helius-usage", s.now(), csrf
		switch tc.approval {
		case "csrf":
			header = ""
		case "session":
			session = "other"
		case "scope":
			target = "other"
		case "expired":
			now = now.Add(-time.Hour)
		}
		var proof string
		if tc.approval != "" {
			proof, _, err = h.confirmations.Issue(now, tokenHash(session), "rpc", target, "", "")
			if err != nil {
				t.Fatal(err)
			}
		}
		r := stage4ReqWithStepUp(h, tc.method, ts.URL, path, tc.body, token, ts.URL, header, proof)
		if r.Code != tc.want || !json.Valid(r.Body.Bytes()) {
			t.Errorf("%s %q approval=%s got %d want %d", tc.method, tc.body[:min(42, len(tc.body))], tc.approval, r.Code, tc.want)
		}
		if got, e := os.ReadFile(file); e != nil || !bytes.Equal(got, original) {
			t.Errorf("rejected %q changed projects", tc.body)
			if err := os.WriteFile(file, original, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if writes != 0 || calls != 0 || alerts != 0 {
		t.Errorf("rejected edits caused %d writes, %d requests, %d alerts", writes, calls, alerts)
	}
}

func TestM1HeliusSaveAndRetry(t *testing.T) {
	s := fixtureStore(t)
	claimFixture(t, s)
	ts, token, csrf := startV2HTTPTestServer(t, s)
	h := ts.Config.Handler.(*HTTPHandler)
	const path = "/api/v1/wallets/rpc/helius-usage"
	const save = `{"projectId":"fixture-project","apiKey":"fixture-key"}`
	approve := func() string {
		proof, _, err := h.issueStepUpTokenBound(token, "rpc", "helius-usage", "", "")
		if err != nil {
			t.Fatal(err)
		}
		return proof
	}
	request := func(method, route, body, proof string, want int) {
		t.Helper()
		r := stage4ReqWithStepUp(h, method, ts.URL, route, body, token, ts.URL, csrf, proof)
		if r.Code != want || !json.Valid(r.Body.Bytes()) || strings.Contains(r.Body.String(), "private-fixture") || strings.Contains(r.Body.String(), "fixture-key") {
			t.Errorf("%s %s: got %d want safe JSON %d", method, route, r.Code, want)
		}
	}
	write := s.feeds.WritePrivate
	s.feeds.WritePrivate = func(string, any) error {
		return &os.PathError{Op: "write", Path: "private-fixture", Err: os.ErrPermission}
	}
	proof := approve()
	request("PUT", path, save, proof, 500)
	s.feeds.WritePrivate = write
	request("PUT", path, save, proof, 403)
	request("PUT", path, save, approve(), 200)
	request("GET", path, "", "", 200)
	request("PUT", path, `{"action":"clear","projectId":"","apiKey":""}`, approve(), 200)
	if _, err := os.Stat(filepath.Join(s.dir, "helius-admin.json")); !os.IsNotExist(err) {
		t.Error("explicit clear did not remove fixture")
	}
	const jupiter = "/api/v1/wallets/jupiter/config"
	request("GET", jupiter, "", "", 200)
	request("PUT", jupiter, `{"apiKey":"fixture-key"}`, "", 200)
	request("PUT", jupiter, "{}"+strings.Repeat(" ", 4096), "", 400)
}

func TestM3HeliusCommittedEditWithUsageFailure(t *testing.T) {
	s := fixtureStore(t)
	claimFixture(t, s)
	ts, token, csrf := startV2HTTPTestServer(t, s)
	h := ts.Config.Handler.(*HTTPHandler)
	proof, _, err := h.issueStepUpTokenBound(token, "rpc", "helius-usage", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s.feeds.Fixture = func() bool { return false }
	s.feeds.Transport = func(bool) http.RoundTripper {
		return roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader("private-fixture"))}, nil
		})
	}
	r := stage4ReqWithStepUp(h, "PUT", ts.URL, "/api/v1/wallets/rpc/helius-usage", `{"projectId":"fixture-project","apiKey":"fixture-key"}`, token, ts.URL, csrf, proof)
	var got dataplugins.HeliusUsageReport
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &got) != nil || !got.Configured || got.Error == "" || len(got.Projects) != 1 || !strings.Contains(got.Projects[0].Error, "429") || strings.Contains(r.Body.String(), "private-fixture") {
		t.Fatal("committed save and usage failure not distinguished")
	}
	s.feeds.Fixture = func() bool { return true }
	next := s.feeds.FetchHeliusAdminUsage(t.Context())
	if len(next.Projects) != 1 || next.Projects[0].ID != got.Projects[0].ID || next.Error != "" {
		t.Fatal("refresh did not recover the committed project")
	}
}

func TestWalletListDoesNotProvisionSigner(t *testing.T) {
	s := fixtureStore(t)
	token := claimFixture(t, s)
	const base = "http://127.0.0.1:18765"
	h, err := NewHTTPHandler(s, base, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	get := func() *httptest.ResponseRecorder {
		return stage4Req(h, "GET", base, "/api/v1/wallets", "", token, base, "")
	}
	if s.hasCustodyState() {
		t.Fatal("expected fresh profile")
	}
	r := get()
	var result struct {
		Wallets            []any
		SignerPresent      *bool
		OwnerPasswordSet   bool
		AuditChainVerified bool
	}
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &result) != nil || result.Wallets == nil || len(result.Wallets) != 0 || result.SignerPresent == nil || *result.SignerPresent || !result.OwnerPasswordSet || result.AuditChainVerified || s.hasCustodyState() {
		t.Fatal("fresh wallet read provisioned or advertised signer state")
	}
	if _, err = s.custodyBackend(); err != nil {
		t.Fatal(err)
	}
	r = get()
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &result) != nil || result.SignerPresent == nil || !*result.SignerPresent || !result.AuditChainVerified {
		t.Fatal("attached signer was hidden")
	}
	s.ConfigureCustodyUnavailable("private-fixture")
	if r = get(); r.Code != 503 {
		t.Fatalf("unavailable signer returned %d", r.Code)
	}
}
