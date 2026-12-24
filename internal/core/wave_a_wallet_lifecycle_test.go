package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

func TestWaveAWalletRemovalDrainArchiveGlobalStopAndAutoClaimPolicy(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())

	var failToken, balanceChanged atomic.Bool
	transport := devnetRPCTestTransport()
	srv.Store.marketDataTransport = aiTestTransport(func(r *http.Request) (*http.Response, error) {
		if (failToken.Load() || balanceChanged.Load()) && r.Body != nil {
			raw, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(raw))
			if balanceChanged.Load() && bytes.Contains(raw, []byte(`"getBalance"`)) {
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"value":1}}`))}, nil
			}
			if failToken.Load() && bytes.Contains(raw, []byte(custody.SolanaToken2022)) {
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"unavailable"}}`))}, nil
			}
		}
		return transport.RoundTrip(r)
	})
	token := claimFixture(t, srv.Store)
	h := srv.HTTP.Handler.(*HTTPHandler)
	csrf := csrfToken(token)

	// Activate mining Stage 1.
	if act := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/lifecycle/activate", `{}`, token, srv.URL, csrf); act.Code != http.StatusOK {
		t.Fatalf("activate failed: %d %s", act.Code, act.Body.String())
	}

	// Create Wallet A and Wallet B; RoleMining response signals miningActivationPending=true.
	crA := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/wallets/create", `{"name":"Miner A","role":"mining","rpcUrl":"https://api.devnet.solana.com"}`, token, srv.URL, csrf)
	if crA.Code != http.StatusOK || !strings.Contains(crA.Body.String(), `"miningActivationPending":true`) {
		t.Fatalf("expected 200 + miningActivationPending=true for Miner A, got %d: %s", crA.Code, crA.Body.String())
	}
	crB := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/wallets/create", `{"name":"Miner B","role":"mining","rpcUrl":"https://api.devnet.solana.com"}`, token, srv.URL, csrf)
	if crB.Code != http.StatusOK {
		t.Fatalf("create Miner B failed: %d: %s", crB.Code, crB.Body.String())
	}

	// PUT /api/v1/mining/policy omitting approvalMode/autoConfirmManual and sending autoClaim=false:
	// backend must force autoClaim=true, ApprovalBoundedAuto, AutoConfirmManual=true, and derived AutoApproveMaxUSD.
	cust, err := srv.Store.custodyBackend()
	if err != nil || cust == nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	applyPolicy := func(walletID string) custody.WalletPublic {
		cur, gErr := cust.GetWallet(t.Context(), walletID)
		if gErr != nil {
			t.Fatalf("GetWallet(%s): %v", walletID, gErr)
		}
		body := `{"walletId":"` + walletID + `","maxPerTxLamports":"500000000","maxDailyLamports":"5000000000","confirmLoosen":true,"expectedPolicyHash":"` + cur.Policy.PolicyHash + `","mining":{"cluster":"devnet","maxSolPerRoundLamports":"500000000","maxDailySolLamports":"5000000000","autoClaim":false}}`
		ch := stage4Req(h, http.MethodPut, srv.URL, "/api/v1/mining/policy", body, token, srv.URL, csrf)
		if ch.Code != http.StatusForbidden {
			t.Fatalf("expected 403 challenge on policy loosen (%s), got %d: %s", walletID, ch.Code, ch.Body.String())
		}
		var chal struct {
			BindingDigest string `json:"bindingDigest"`
		}
		if err := json.Unmarshal(ch.Body.Bytes(), &chal); err != nil || chal.BindingDigest == "" {
			t.Fatalf("missing challenge bindingDigest (%s): %s", walletID, ch.Body.String())
		}
		stTok, _, err := h.issueStepUpTokenBound(token, "policy", walletID, chal.BindingDigest, "")
		if err != nil {
			t.Fatalf("issueStepUpTokenBound(%s): %v", walletID, err)
		}
		res := stage4ReqWithStepUp(h, http.MethodPut, srv.URL, "/api/v1/mining/policy", body, token, srv.URL, csrf, stTok)
		if res.Code != http.StatusOK {
			t.Fatalf("PUT /api/v1/mining/policy (%s) failed: %d: %s", walletID, res.Code, res.Body.String())
		}
		up, _ := cust.GetWallet(t.Context(), walletID)
		return up
	}

	wA := applyPolicy("miner-a")
	if wA.Policy.ApprovalMode != custody.ApprovalBoundedAuto || !wA.Policy.AutoConfirmManual || wA.Policy.AutoApproveMaxUSD < 250 || wA.Policy.Mining == nil || !wA.Policy.Mining.AutoClaim {
		t.Fatalf("expected bounded_auto + AutoConfirmManual + AutoApproveMaxUSD>=250 + AutoClaim=true on Miner A, got %+v", wA.Policy)
	}
	wB := applyPolicy("miner-b")
	_ = wB

	// Create an active GoalMining task bound to @wallet:miner-b AND insert an unrevealed commit on Miner B.
	taskRes := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/tasks", `{
		"name":"Miner B Yield Watcher",
		"goalDomain":"mining",
		"scheduleKind":"interval",
		"scheduleSpec":{"intervalSec":300},
		"execMode":"standalone",
		"approvalPolicy":"semi_auto",
		"executionBinding":{"walletHandle":"@wallet:miner-b","cluster":"devnet"},
		"status":"active"
	}`, token, srv.URL, csrf)
	if taskRes.Code != http.StatusCreated {
		t.Fatalf("create mining task failed: %d: %s", taskRes.Code, taskRes.Body.String())
	}
	var createdTask struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	if err := json.Unmarshal(taskRes.Body.Bytes(), &createdTask); err != nil || createdTask.Task.ID == "" {
		t.Fatalf("decode task response: %s", taskRes.Body.String())
	}

	eng, err := srv.Store.wenMiningEngine()
	if err != nil || eng == nil {
		t.Fatalf("wenMiningEngine: %v", err)
	}
	round := eng.CurrentRound(t.Context(), "devnet")
	mDB, err := sql.Open("sqlite", sqliteDSN(filepath.Join(dir, "mining", "mining.sqlite")))
	if err != nil {
		t.Fatalf("open mining.sqlite: %v", err)
	}
	defer mDB.Close()
	if _, err := mDB.ExecContext(t.Context(),
		`INSERT INTO mining_entries(id, wallet_id, cluster, round_slot, shard_id, page, entry_row, kind, selection, strategy_id, amount_sol, salt_hex, nonce, revealed, nonce_closed, sol_claimed, sat_claimed, btc_claimed, sol_escape, tx_signature, status, created_at)
		 VALUES ('ent-wavea-b', 'miner-b', 'devnet', ?, 255, 0, 0, 'commit', 2, 'wide', 0.05, 'salt-b', 9, 0, 0, 0, 0, 0, 0, 'sig-b', 'confirmed', 1700000000)`,
		int64(round.RoundSlot),
	); err != nil {
		t.Fatalf("insert unrevealed commit: %v", err)
	}

	// Global Stop Preflight passed walletId=miner-a MUST still catch Miner B's unrevealed commit!
	pfStop := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/mining/lifecycle/preflight-stop?cluster=devnet&walletId=miner-a", "", token, "", "")
	if pfStop.Code != http.StatusOK || !strings.Contains(pfStop.Body.String(), `"unrevealedCommits":1`) || !strings.Contains(pfStop.Body.String(), `"canStopCompletely":false`) {
		t.Fatalf("expected global preflight-stop to catch Miner B commit even with walletId=miner-a, got %d: %s", pfStop.Code, pfStop.Body.String())
	}

	// DELETE /api/v1/wallets/miner-b MUST fail closed with 409 wallet_removal_blocked.
	delStep, _, err := h.issueStepUpTokenBound(token, "delete", "miner-b", "", "")
	if err != nil {
		t.Fatalf("issueStepUpToken delete: %v", err)
	}
	delBlocked := stage4ReqWithStepUp(h, http.MethodDelete, srv.URL, "/api/v1/wallets/miner-b", "{}", token, srv.URL, csrf, delStep)
	if delBlocked.Code != http.StatusConflict || !strings.Contains(delBlocked.Body.String(), `"wallet_removal_blocked"`) {
		t.Fatalf("expected 409 wallet_removal_blocked on active Miner B, got %d: %s", delBlocked.Code, delBlocked.Body.String())
	}

	// POST /api/v1/wallets/miner-b/drain stops sessions, pauses Miner B task, and sets Draining=true.
	drainRes := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/wallets/miner-b/drain", `{}`, token, srv.URL, csrf)
	if drainRes.Code != http.StatusOK || !strings.Contains(drainRes.Body.String(), `"pausedTasks":1`) || !strings.Contains(drainRes.Body.String(), `"draining":true`) {
		t.Fatalf("expected drain to pause 1 task & set draining=true, got %d: %s", drainRes.Code, drainRes.Body.String())
	}

	// Archiving while commit is still unrevealed returns 409 wallet_removal_blocked.
	archBlocked := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/wallets/miner-b/archive", `{}`, token, srv.URL, csrf)
	if archBlocked.Code != http.StatusConflict || !strings.Contains(archBlocked.Body.String(), `"wallet_removal_blocked"`) {
		t.Fatalf("expected 409 wallet_removal_blocked before commit settles, got %d: %s", archBlocked.Code, archBlocked.Body.String())
	}

	// Clear Miner B commit/claim/nonce -> archive succeeds (200), unarchive restores with step-up (200).
	if _, err := mDB.ExecContext(t.Context(), `UPDATE mining_entries SET revealed = 1, sol_claimed = 1, sat_claimed = 1, btc_claimed = 1, nonce_closed = 1 WHERE wallet_id = 'miner-b'`); err != nil {
		t.Fatal(err)
	}
	if _, err := mDB.ExecContext(t.Context(), `INSERT INTO mining_settled_rounds(cluster, program_id, ledger_id, round_slot, stage, start_sec, settled_at, payload_json, updated_at) VALUES (?, ?, ?, ?, 3, 0, 0, '{}', 0)`, "devnet", round.ProgramID, round.LedgerID, int64(round.RoundSlot)); err != nil {
		t.Fatal(err)
	}
	_ = mDB.Close()
	archOK := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/wallets/miner-b/archive", `{}`, token, srv.URL, csrf)
	if archOK.Code != http.StatusOK || !strings.Contains(archOK.Body.String(), `"archived":true`) {
		t.Fatalf("expected archive 200 after drain clears, got %d: %s", archOK.Code, archOK.Body.String())
	}
	unarchChallenge := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/wallets/miner-b/unarchive", `{}`, token, srv.URL, csrf)
	if unarchChallenge.Code != http.StatusForbidden {
		t.Fatalf("expected unarchive 403 step-up challenge without proof, got %d: %s", unarchChallenge.Code, unarchChallenge.Body.String())
	}
	var challengePayload struct {
		BindingDigest string `json:"bindingDigest"`
	}
	if err := json.Unmarshal(unarchChallenge.Body.Bytes(), &challengePayload); err != nil {
		t.Fatalf("decode unarchive challenge: %v", err)
	}
	if strings.TrimSpace(challengePayload.BindingDigest) == "" {
		t.Fatalf("expected non-empty bindingDigest from /unarchive step-up challenge, got %s", unarchChallenge.Body.String())
	}
	unarchStep, _, err := h.issueStepUpTokenBound(token, "policy", "miner-b", challengePayload.BindingDigest, "")
	if err != nil {
		t.Fatalf("issueStepUpTokenBound policy: %v", err)
	}
	unarchOK := stage4ReqWithStepUp(h, http.MethodPost, srv.URL, "/api/v1/wallets/miner-b/unarchive", `{}`, token, srv.URL, csrf, unarchStep)
	if unarchOK.Code != http.StatusOK || strings.Contains(unarchOK.Body.String(), `"archived":true`) || strings.Contains(unarchOK.Body.String(), `"draining":true`) {
		t.Fatalf("expected unarchive 200 clearing archived & draining flags, got %d: %s", unarchOK.Code, unarchOK.Body.String())
	}

	failToken.Store(true)
	badStep, _, err := h.issueStepUpTokenBound(token, "delete", "miner-b", "", "")
	if err != nil {
		t.Fatal(err)
	}
	refused := stage4ReqWithStepUp(h, http.MethodDelete, srv.URL, "/api/v1/wallets/miner-b?ackFundedDelete=true", "{}", token, srv.URL, csrf, badStep)
	if refused.Code != 409 || !strings.Contains(refused.Body.String(), "wallet_balance_unverified") {
		t.Fatalf("partial token lookup must block even with acknowledgement: %d", refused.Code)
	}
	failToken.Store(false)
	// An empty balance does not prove the owner has a recovery copy.
	getCheck := func() string {
		t.Helper()
		w, err := cust.GetWallet(t.Context(), "miner-b")
		if err != nil {
			t.Fatal(err)
		}
		pf := h.buildWalletRemovalPreflight(t.Context(), cust, w)
		if !pf.BalanceVerified {
			t.Fatal("unverified balance")
		}
		return pf.RemovalDigest
	}
	if getCheck() != "" {
		t.Fatal("unbacked wallet eligible for deletion")
	}
	if _, _, err := cust.ExportEncryptedRecovery(t.Context(), "miner-b", "isolated-wallet-recovery-pass", "owner"); err != nil {
		t.Fatal(err)
	}
	digest := getCheck()
	if digest == "" {
		t.Fatal("missing bound removal digest")
	}
	stale, _, err := h.issueStepUpTokenBound(token, "delete", "miner-b", digest, "")
	if err != nil {
		t.Fatal(err)
	}
	balanceChanged.Store(true)
	denied := stage4ReqWithStepUp(h, http.MethodDelete, srv.URL, "/api/v1/wallets/miner-b?ackFundedDelete=true", "{}", token, srv.URL, csrf, stale)
	if denied.Code != 409 || !strings.Contains(denied.Body.String(), "wallet_removal_stale") {
		t.Fatalf("stale check accepted: %d", denied.Code)
	}
	digest = getCheck()
	delStep2, _, err := h.issueStepUpTokenBound(token, "delete", "miner-b", digest, "")
	if err != nil {
		t.Fatalf("issueStepUpToken delete 2: %v", err)
	}
	delOK := stage4ReqWithStepUp(h, http.MethodDelete, srv.URL, "/api/v1/wallets/miner-b", "{}", token, srv.URL, csrf, delStep2)
	if delOK.Code != http.StatusOK || !strings.Contains(delOK.Body.String(), `"deleted":true`) {
		t.Fatalf("expected clean delete once cleared, got %d: %s", delOK.Code, delOK.Body.String())
	}
}

func TestWalletRemovalUnknownBalanceIsNotEmpty(t *testing.T) {
	svc, err := fixtureStore(t).custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w := custody.WalletPublic{ID: "w", PublicKey: "owner", Role: custody.RoleTrading, Custody: custody.CustodyNativeSigner}
	h := &HTTPHandler{}
	for _, configured := range []bool{false, true} {
		w.RPC.Configured = configured
		pf := h.buildWalletRemovalPreflight(t.Context(), svc, w)
		if pf.CanDelete || !pf.CanArchive || len(pf.DeleteBlockingReasons) == 0 {
			t.Fatal("missing balance allowed deletion or blocked safe archive")
		}
	}
}
