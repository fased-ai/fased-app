package core

import (
	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/dataplugins"

	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/mcpclient"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/wenmining"
)

// prs4MachineKeyring simulates an isolated OS Keychain / DPAPI / systemd-creds root for one machine.
type prs4MachineKeyring struct {
	mu   sync.Mutex
	seed byte
	keys map[string][]byte
}

func newPRS4MachineKeyring(seed byte) *prs4MachineKeyring {
	return &prs4MachineKeyring{seed: seed, keys: make(map[string][]byte)}
}

func (m *prs4MachineKeyring) Key(_ context.Context, instanceID string, create bool) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.keys[instanceID]; ok {
		out := make([]byte, len(existing))
		copy(out, existing)
		return out, nil
	}
	if !create {
		return nil, providersecrets.ErrMissing
	}
	k := bytes.Repeat([]byte{m.seed}, 32)
	for i := range k {
		k[i] ^= byte((i*17 + len(instanceID)) & 0xff)
	}
	m.keys[instanceID] = k
	out := make([]byte, 32)
	copy(out, k)
	return out, nil
}

func (m *prs4MachineKeyring) Description() string { return "test-os-keyring" }

type refuseRestoreKeyring struct {
	*prs4MachineKeyring
	reads int
}

func (k *refuseRestoreKeyring) Key(ctx context.Context, name string, create bool) ([]byte, error) {
	if !create && name == providersecrets.SignerKEKName {
		k.reads++
		if k.reads == 2 {
			return nil, errors.New("restore keyring unavailable")
		}
	}
	return k.prs4MachineKeyring.Key(ctx, name, create)
}

func TestPRS4CrossMachineDisasterRecoveryEndToEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// === MACHINE A (Original host at path A with OS Keyring A) ===
	dirA := filepath.Join(t.TempDir(), "machine-a-core")
	signerDirA := filepath.Join(t.TempDir(), "machine-a-signer")
	if err := EnsurePrivateDirectory(dirA); err != nil {
		t.Fatal(err)
	}
	if err := EnsurePrivateDirectory(signerDirA); err != nil {
		t.Fatal(err)
	}
	keyringA := newPRS4MachineKeyring(0xA1)

	storeA, err := openStoreWithTaskSecrets(dirA, keyringA)
	if err != nil {
		t.Fatalf("openStoreWithTaskSecrets A: %v", err)
	}
	t.Cleanup(func() { _ = storeA.Close() })

	custA, err := custody.NewService(custody.Config{
		DataDir:      signerDirA,
		RequireOSKEK: true,
		KEKSource:    keyringA,
		RPCTransport: devnetRPCTestTransport(),
	})
	if err != nil {
		t.Fatalf("custody.NewService A: %v", err)
	}
	t.Cleanup(func() { _ = custA.Close() })
	factor := filepath.Join(t.TempDir(), "recovery")
	if err := custody.ProvisionSignerRecovery(ctx, signerDirA, custody.Config{RequireOSKEK: true, KEKSource: keyringA}, factor, ""); err != nil {
		t.Fatal(err)
	}
	storeA.custodySvc = custA

	// 1. Create Solana Trader, Solana Vault, HD cluster, EVM Trader, EVM Vault, and Hyperliquid Agent Key.
	solTraderA, err := custA.CreateNativeWallet(ctx, "SolTraderA", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet trader: %v", err)
	}
	solVaultA, err := custA.CreateNativeWallet(ctx, "SolVaultA", custody.RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet vault: %v", err)
	}
	_, hdWalletsA, err := custA.CreateNativeWalletCluster(ctx, "HDWalletA", 2, custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil || len(hdWalletsA) != 2 {
		t.Fatalf("CreateNativeWalletCluster: %v len=%d", err, len(hdWalletsA))
	}
	evmTraderA, err := custA.CreateNativeEVMWallet(ctx, custody.EVMCreateWalletRequest{
		Name: "EVMTraderA",
		Role: custody.EVMRoleTrading,
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet trader: %v", err)
	}
	evmVaultA, err := custA.CreateNativeEVMWallet(ctx, custody.EVMCreateWalletRequest{
		Name: "EVMVaultA",
		Role: custody.EVMRoleVault,
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet vault: %v", err)
	}
	hlKeyA, err := custA.GenerateHyperliquidAgentKey(ctx, custody.HyperliquidKeyRegisterRequest{
		AccountID:   "hl-acct-1",
		Network:     "testnet",
		MainAddress: evmTraderA.Address,
	})
	if err != nil {
		t.Fatalf("GenerateHyperliquidAgentKey: %v", err)
	}

	// 2. Seed OS-protected AI credential (portable :os:v2 backed by ai-vault.key).
	localModels := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object": "list",
			"data":   []map[string]any{{"id": "gemma4:e2b", "object": "model", "owned_by": "local"}},
		})
	}))
	t.Cleanup(localModels.Close)
	aiAddedA, err := storeA.AI.ChangeAIConnection(ctx, AIConnectionCommand{
		Action:         "add",
		Provider:       "local",
		Name:           "PRS4 Local AI",
		Endpoint:       localModels.URL + "/v1",
		CredentialMode: "local",
	})
	if err != nil || !aiAddedA.OSProtected || aiAddedA.Ref == "" {
		t.Fatalf("ChangeAIConnection OS-protected: %+v err=%v", aiAddedA, err)
	}

	// 3. Seed data-plugins secret + Polymarket L2 credentials + predictions/polymarket.sqlite.
	pluginSecret := "helius-prs4-secret-api-key-5544"
	sealedPlug, err := storeA.sealPluginValue("helius", "apiKey", pluginSecret)
	if err != nil {
		t.Fatalf("sealPluginValue: %v", err)
	}
	plugDoc := dataplugins.Document{
		Version: 1,
		Plugins: []dataplugins.Record{{
			ID:           "helius",
			Enabled:      true,
			SealedAPIKey: sealedPlug,
		}},
	}
	plugRaw, _ := json.MarshalIndent(plugDoc, "", "  ")
	if err := os.WriteFile(filepath.Join(dirA, "data-plugins.json"), plugRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	polyAPIKey := "poly-key-prs4-111"
	polySecret := "poly-secret-prs4-222"
	polyPass := "poly-pass-prs4-333"
	polyKey := evmTraderA.ID + ":137"
	polyPluginID := "polymarket-l2:" + polyKey
	sealedPolyKey, _ := storeA.sealPluginValue(polyPluginID, "apiKey", polyAPIKey)
	sealedPolySec, _ := storeA.sealPluginValue(polyPluginID, "secret", polySecret)
	sealedPolyPass, _ := storeA.sealPluginValue(polyPluginID, "passphrase", polyPass)
	if err := WritePrivateJSON(filepath.Join(dirA, "predictions", "l2-creds.json"), map[string]any{
		"version": 1,
		"entries": map[string]map[string]any{
			polyKey: {
				"walletId":         evmTraderA.ID,
				"address":          evmTraderA.Address,
				"chainId":          predictions.PolygonMainnetChainID,
				"derivedAt":        1700000000,
				"sealedApiKey":     sealedPolyKey,
				"sealedSecret":     sealedPolySec,
				"sealedPassphrase": sealedPolyPass,
			},
		},
	}); err != nil {
		t.Fatalf("savePolymarketL2DocLocked: %v", err)
	}
	// Seed predictions/polymarket.sqlite (DB #23).
	if err := os.MkdirAll(filepath.Join(dirA, "predictions"), 0o700); err != nil {
		t.Fatal(err)
	}
	polyDB, err := sql.Open("sqlite", filepath.Join(dirA, "predictions", "polymarket.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := polyDB.Exec(`CREATE TABLE poly_note(id TEXT PRIMARY KEY, val TEXT); INSERT INTO poly_note VALUES('n1','btc-100k');`); err != nil {
		t.Fatal(err)
	}
	_ = polyDB.Close()

	// 4. Seed Automation KV secret (Telegram), MCP server token.
	autoSvcA, err := automation.NewService(automation.Config{DataDir: dirA, FixtureMode: true, SecretSource: keyringA})
	if err != nil {
		t.Fatalf("automation.NewService A: %v", err)
	}
	tgSecret := map[string]string{"botToken": "123456:PRS4-TELEGRAM-SECRET-TOKEN"}
	if err := autoSvcA.SetJSONValue(ctx, "telegram_config", tgSecret); err != nil {
		t.Fatalf("automation SetJSONValue: %v", err)
	}
	_ = autoSvcA.Close()

	mcpSvcA, err := mcpclient.NewService(mcpclient.Config{DataDir: dirA, FixtureMode: true, SecretSource: keyringA})
	if err != nil {
		t.Fatalf("mcpclient.NewService A: %v", err)
	}
	boolTrue := true
	mcpSecret := "mcp-prs4-bearer-token-7766"
	if _, err := mcpSvcA.SaveServer(ctx, mcpclient.ServerInput{
		ID:        "srv-a",
		Name:      "Remote Tools",
		Endpoint:  "https://mcp.example.com/rpc",
		AuthToken: mcpSecret,
		Enabled:   &boolTrue,
		ReadOnly:  &boolTrue,
	}); err != nil {
		t.Fatalf("mcpclient SaveServer: %v", err)
	}
	_ = mcpSvcA.Close()

	// 5. Seed WEN mining salt-master.key + mining.sqlite commit salt, Hub author.key.
	wenEngA, err := wenmining.NewEngine(wenmining.Config{DataDir: dirA, FixtureMode: true, KEKSource: keyringA})
	if err != nil {
		t.Fatalf("wenmining.NewEngine A: %v", err)
	}
	saltMasterA, _, err := providersecrets.LoadExistingSealedKeyWithLegacy(ctx, keyringA, filepath.Join(dirA, "mining", "salt-master.key"), "fased-wen-lv1x-salts:v1", nil)
	if err != nil || len(saltMasterA) != 32 {
		t.Fatalf("load salt-master.key A: %v", err)
	}
	_ = wenEngA.Close()

	hubKeyA, err := storeA.deployment.AuthorKey(ctx)
	if err != nil {
		t.Fatalf("localHubAuthorKey A: %v", err)
	}
	hubPubA := hex.EncodeToString(hubKeyA.Public().(ed25519.PublicKey))

	// 6. Seed the user JSON files, including the validated quota book.
	now := time.Now().UTC()
	quota := ServiceQuotaRule{ServiceID: "openai", Category: "ai_provider", DayUTC: now.Format(time.DateOnly), MonthUTC: now.Format("2006-01"),
		MaxDailyUSD: 1, SpentTodayUSD: 0.000102, SpentMonthUSD: 0.000192, RequestsToday: 2, HeldRequestsMonth: 1, HeldTodayMicroUSD: 12, HeldMonthMicroUSD: 12}
	for i, rel := range backup.NonSecretUserJSONFiles {
		p := filepath.Join(dirA, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		var payload any = map[string]any{"file": rel, "marker": i + 100}
		if rel == "service-quotas.json" {
			payload = []ServiceQuotaRule{quota}
		}
		raw, _ := json.Marshal(payload)
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 7. Create streaming encrypted fased-backup/2 archive with a 24-word recovery key!
	words, recoveryKey, err := backup.GenerateRecoveryKey24()
	if err != nil || len(words) != 24 {
		t.Fatalf("GenerateRecoveryKey24: %v len=%d", err, len(words))
	}
	var archiveBuf bytes.Buffer
	written, manifest, err := storeA.CreateFullEncryptedBackupStream(ctx, &archiveBuf, FullBackupOptions{
		Passphrase:     recoveryKey,
		IncludeCustody: true,
	}, "owner-a")
	if err != nil {
		t.Fatalf("CreateFullEncryptedBackupStream: %v", err)
	}
	if written == 0 || !manifest.CustodyVaultIncluded || manifest.CustodyMeta == nil {
		t.Fatalf("unexpected backup manifest: written=%d manifest=%+v", written, manifest)
	}
	if manifest.CustodyMeta.SolanaWallets != 4 || manifest.CustodyMeta.EVMWallets != 2 || manifest.CustodyMeta.HyperliquidKeys != 1 {
		t.Fatalf("unexpected custody counts: %+v", manifest.CustodyMeta)
	}

	// === MACHINE B (Brand-new directory, brand-new signer dir, brand-new OS Keyring B!) ===
	dirB := filepath.Join(t.TempDir(), "machine-b-fresh-core")
	signerDirB := filepath.Join(t.TempDir(), "machine-b-fresh-signer")
	if err := EnsurePrivateDirectory(dirB); err != nil {
		t.Fatal(err)
	}
	if err := EnsurePrivateDirectory(signerDirB); err != nil {
		t.Fatal(err)
	}
	keyringB := newPRS4MachineKeyring(0xB9) // Completely distinct OS KEK seed — zero access to keyringA!

	storeB, err := openStoreWithTaskSecrets(dirB, keyringB)
	if err != nil {
		t.Fatalf("openStoreWithTaskSecrets B: %v", err)
	}
	t.Cleanup(func() { _ = storeB.Close() })

	custB, err := custody.NewService(custody.Config{
		DataDir:      signerDirB,
		RequireOSKEK: true,
		KEKSource:    keyringB,
	})
	if err != nil {
		t.Fatalf("custody.NewService B: %v", err)
	}
	t.Cleanup(func() { _ = custB.Close() })
	if err := custody.ProvisionSignerRecovery(ctx, signerDirB, custody.Config{RequireOSKEK: true, KEKSource: keyringB}, "", factor); err != nil {
		t.Fatal(err)
	}
	storeB.custodySvc = custB

	// Wrong passphrase MUST fail verification with ErrInvalidPassphrase.
	if _, err := storeB.VerifyEncryptedBackupStream(ctx, bytes.NewReader(archiveBuf.Bytes()), "wrong-passphrase-12345"); !errors.Is(err, backup.ErrInvalidPassphrase) {
		t.Fatalf("expected ErrInvalidPassphrase, got %v", err)
	}

	// Verify after importing the separate signer recovery file.
	verifyRes, err := storeB.VerifyEncryptedBackupStream(ctx, bytes.NewReader(archiveBuf.Bytes()), recoveryKey)
	if err != nil || !verifyRes.Valid || verifyRes.AppDEKCount != 6 || !verifyRes.CustodyIncluded {
		t.Fatalf("VerifyEncryptedBackupStream failed: %+v err=%v", verifyRes, err)
	}

	oldSession, err := storeB.NewSession(ctx)
	if err != nil || !storeB.Session(ctx, oldSession) {
		t.Fatalf("prime destination session: %v", err)
	}
	// A signer refusal after file replacement must restore the original app.
	refuseDir := t.TempDir()
	cfg := custody.Config{RequireOSKEK: true, DataDir: refuseDir, KEKSource: keyringB}
	if err := custody.ProvisionSignerRecovery(ctx, refuseDir, cfg, "", factor); err != nil {
		t.Fatal(err)
	}
	refusal := &refuseRestoreKeyring{prs4MachineKeyring: keyringB}
	cfg.KEKSource = refusal
	refused, err := custody.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer refused.Close()
	refusal.reads = 0
	oldID := storeB.instanceID
	storeB.custodySvc = refused
	if _, err := storeB.ApplyEncryptedBackupRestore(ctx, bytes.NewReader(archiveBuf.Bytes()), recoveryKey, "owner-b"); err == nil || !strings.Contains(err.Error(), "restore keyring unavailable") || refusal.reads != 2 {
		t.Fatalf("expected signer refusal: %v", err)
	}
	if storeB.instanceID != oldID || !storeB.Session(ctx, oldSession) {
		t.Fatal("previous instance or session unavailable after rollback")
	}
	storeB.custodySvc = custB
	// Apply live cross-machine restore onto Machine B!
	hostConfig := []byte(`{"signerDataDir":"/destination-only"}`)
	if err := os.WriteFile(filepath.Join(dirB, backup.HostConfigEntry), hostConfig, 0600); err != nil {
		t.Fatal(err)
	}
	restoreRes, err := storeB.ApplyEncryptedBackupRestore(ctx, bytes.NewReader(archiveBuf.Bytes()), recoveryKey, "owner-b")
	if err != nil {
		t.Fatalf("ApplyEncryptedBackupRestore: %v", err)
	}
	if !restoreRes.Restored || !restoreRes.CustodyRestored || restoreRes.AppDEKsResealed != verifyRes.AppDEKCount {
		t.Fatalf("unexpected restore result: %+v", restoreRes)
	}

	for _, warnings := range [][]string{verifyRes.Warnings, restoreRes.Warnings} {
		if strings.Count(strings.Join(warnings, "\n"), "The restored signer is frozen") != 1 {
			t.Fatal("expected one signer freeze reminder on verification and restore")
		}
	}

	if storeB.Session(ctx, oldSession) {
		t.Error("destination session survived database replacement")
	}

	// === PROVE EVERY SINGLE KEY, WALLET, SECRET & FILE WORKS ON MACHINE B WITH KEYRING B ===

	// A. Solana Trader, Vault, and HD child wallets match 100%.
	solListB, err := custB.ListWallets(ctx)
	if err != nil || len(solListB) != 4 {
		t.Fatalf("Machine B ListWallets: err=%v len=%d", err, len(solListB))
	}
	gotSolPubs := map[string]bool{}
	for _, w := range solListB {
		gotSolPubs[w.PublicKey] = true
	}
	for _, wantPub := range []string{solTraderA.PublicKey, solVaultA.PublicKey, hdWalletsA[0].PublicKey, hdWalletsA[1].PublicKey} {
		if !gotSolPubs[wantPub] {
			t.Fatalf("missing restored Solana pubkey %s on Machine B", wantPub)
		}
	}

	// B. EVM Trader & Vault match 100% AND Machine B starts frozen.
	evmListB, err := custB.ListEVMWallets(ctx)
	if err != nil || len(evmListB) != 2 {
		t.Fatalf("Machine B ListEVMWallets: err=%v len=%d", err, len(evmListB))
	}
	foundEVMVault := false
	for _, ew := range evmListB {
		if ew.Address == evmVaultA.Address {
			foundEVMVault = true
		}
	}
	if !foundEVMVault {
		t.Fatalf("missing restored EVM Vault address %s on Machine B", evmVaultA.Address)
	}
	domain, structHash, err := predictions.BuildClobAuthTypedData(evmTraderA.Address, 1700000100, 0, predictions.PolygonAmoyChainID)
	if err != nil {
		t.Fatal(err)
	}
	if sigB, sErr := custB.SignEVMTypedData(ctx, evmTraderA.ID, custody.EVMSignTypedDataRequest{
		Domain:        domain,
		PrimaryType:   "ClobAuth",
		StructHashHex: hex.EncodeToString(structHash[:]),
	}, "owner-b"); sErr == nil || sigB.Hex != "" || !strings.Contains(sErr.Error(), "global freeze") {
		t.Fatalf("Machine B must reject signing pending independent recovery review: %v", sErr)
	}

	// C. Hyperliquid agent key matches 100%.
	hlKeysB, err := custB.ListHyperliquidAgentKeys(ctx)
	if err != nil || len(hlKeysB) != 1 || hlKeysB[0].AgentAddress != hlKeyA.AgentAddress {
		t.Fatalf("Machine B Hyperliquid keys mismatch: %+v err=%v", hlKeysB, err)
	}

	// D. OS-protected AI credential auto-unlocked on Machine B!
	aiViewB, err := storeB.AI.AIConnection(aiAddedA.Ref)
	if err != nil || aiViewB.Locked || !aiViewB.OSProtected || aiViewB.Ref != aiAddedA.Ref {
		t.Fatalf("Machine B OS-protected AI vault failed to auto-unlock: %+v err=%v", aiViewB, err)
	}
	envB, err := storeB.AI.ReadAIVault(aiAddedA.Ref)
	if err != nil {
		t.Fatalf("Machine B readAIVault: %v", err)
	}
	plainAIB, err := storeB.AI.OpenAIVaultWithContext(ctx, envB, "")
	if err != nil || !strings.Contains(string(plainAIB), localModels.URL) {
		t.Fatalf("Machine B openAIVaultWithContext mismatch: plain=%q err=%v", string(plainAIB), err)
	}

	// E. Data-plugin secret & Polymarket L2 credentials decrypt cleanly on Machine B!
	rawPlugB, err := os.ReadFile(filepath.Join(dirB, "data-plugins.json"))
	if err != nil {
		t.Fatal(err)
	}
	var plugDocB dataplugins.Document
	if err := json.Unmarshal(rawPlugB, &plugDocB); err != nil {
		t.Fatal(err)
	}
	gotPlugSecret, err := storeB.unsealPluginValue("helius", "apiKey", plugDocB.Plugins[0].SealedAPIKey)
	if err != nil || gotPlugSecret != pluginSecret {
		t.Fatalf("Machine B data-plugins unseal mismatch: got %q err=%v", gotPlugSecret, err)
	}

	polyCredsB, err := storeB.predictionKeys.LoadCredentials(evmTraderA.ID, predictions.PolygonMainnetChainID)
	if err != nil || polyCredsB.APIKey != polyAPIKey || polyCredsB.Secret != polySecret || polyCredsB.Passphrase != polyPass {
		t.Fatalf("Machine B Polymarket L2 creds mismatch: %+v err=%v", polyCredsB, err)
	}
	polyDBB, err := sql.Open("sqlite", filepath.Join(dirB, "predictions", "polymarket.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	var noteVal string
	if err := polyDBB.QueryRow(`SELECT val FROM poly_note WHERE id='n1'`).Scan(&noteVal); err != nil || noteVal != "btc-100k" {
		t.Fatalf("Machine B polymarket.sqlite row mismatch: val=%q err=%v", noteVal, err)
	}
	_ = polyDBB.Close()

	// F. Automation Telegram KV, MCP Client decrypt cleanly on Machine B!
	autoSvcB, err := automation.NewService(automation.Config{DataDir: dirB, FixtureMode: true, SecretSource: keyringB})
	if err != nil {
		t.Fatalf("automation.NewService B: %v", err)
	}
	var gotTG map[string]string
	if ok, gErr := autoSvcB.GetJSONValue(ctx, "telegram_config", &gotTG); gErr != nil || !ok || gotTG["botToken"] != tgSecret["botToken"] {
		t.Fatalf("Machine B Telegram secret mismatch: ok=%t got=%+v err=%v", ok, gotTG, gErr)
	}
	_ = autoSvcB.Close()

	mcpSvcB, err := mcpclient.NewService(mcpclient.Config{DataDir: dirB, FixtureMode: true, SecretSource: keyringB})
	if err != nil {
		t.Fatalf("mcpclient.NewService B: %v", err)
	}
	if srvsB, sErr := mcpSvcB.ListServers(ctx); sErr != nil || len(srvsB) != 1 || !srvsB[0].HasAuthToken {
		t.Fatalf("Machine B mcpclient servers mismatch: %+v err=%v", srvsB, sErr)
	}
	_ = mcpSvcB.Close()

	// G. WEN salt-master.key matches byte-for-byte AND is re-sealed under keyringB (unreadable by keyringA!).
	saltMasterB, modeB, err := providersecrets.LoadExistingSealedKeyWithLegacy(ctx, keyringB, filepath.Join(dirB, "mining", "salt-master.key"), "fased-wen-lv1x-salts:v1", nil)
	if err != nil || modeB != "os_hkdf" || !bytes.Equal(saltMasterA, saltMasterB) {
		t.Fatalf("Machine B WEN salt-master.key mismatch: mode=%s err=%v", modeB, err)
	}
	if _, _, errA := providersecrets.LoadExistingSealedKeyWithLegacy(ctx, keyringA, filepath.Join(dirB, "mining", "salt-master.key"), "fased-wen-lv1x-salts:v1", nil); errA == nil {
		t.Fatal("expected Machine B re-sealed salt-master.key to reject Machine A keyring")
	}

	// H. Hub author Ed25519 pubkey match 100%!
	hubKeyB, err := storeB.deployment.AuthorKey(ctx)
	if err != nil {
		t.Fatalf("localHubAuthorKey B: %v", err)
	}
	if hubPubB := hex.EncodeToString(hubKeyB.Public().(ed25519.PublicKey)); hubPubB != hubPubA {
		t.Fatalf("Machine B Hub author pubkey mismatch: got %s want %s", hubPubB, hubPubA)
	}

	// I. Verify each restored file, including held and non-held usage.
	for i, rel := range backup.NonSecretUserJSONFiles {
		raw, err := os.ReadFile(filepath.Join(dirB, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("missing restored non-secret JSON %s: %v", rel, err)
		}
		if rel == backup.HostConfigEntry {
			if !bytes.Equal(raw, hostConfig) {
				t.Fatal("host settings replaced")
			}
			continue
		}
		if rel == "service-quotas.json" {
			var rules []ServiceQuotaRule
			if err := json.Unmarshal(raw, &rules); err != nil || len(rules) != 1 || !reflect.DeepEqual(rules[0], quota) {
				t.Fatal("restored provider evidence changed", err)
			}
			continue
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil || int(doc["marker"].(float64)) != i+100 {
			t.Fatalf("unexpected restored JSON %s: %s", rel, string(raw))
		}
	}

	// J. Machine B's signer-master.key.sealed rejects Machine A's keyring!
	if _, _, errA := custody.LoadMasterKeyFromDir(ctx, signerDirB, custody.Config{RequireOSKEK: true, KEKSource: keyringA}); errA == nil {
		t.Fatal("expected Machine B signer-master.key.sealed to reject Machine A keyring")
	}
}

func TestPRS4ExcludeVaultKeysAndHonestZeroSecretsExport(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	dir := filepath.Join(t.TempDir(), "core")
	signerDir := filepath.Join(t.TempDir(), "signer")
	if err := EnsurePrivateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	if err := EnsurePrivateDirectory(signerDir); err != nil {
		t.Fatal(err)
	}
	kr := newPRS4MachineKeyring(0xC3)
	store, err := openStoreWithTaskSecrets(dir, kr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	cust, err := custody.NewService(custody.Config{DataDir: signerDir, RequireOSKEK: true, KEKSource: kr, RPCTransport: devnetRPCTestTransport()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cust.Close() })
	store.custodySvc = cust
	if err := custody.ProvisionSignerRecovery(ctx, signerDir, custody.Config{RequireOSKEK: true, KEKSource: kr}, filepath.Join(t.TempDir(), "recovery"), ""); err != nil {
		t.Fatal(err)
	}

	if _, err := cust.CreateNativeWallet(ctx, "SolTrader", custody.RoleTrading, "https://api.devnet.solana.com"); err != nil {
		t.Fatal(err)
	}
	solVault, err := cust.CreateNativeWallet(ctx, "SolVault", custody.RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cust.CreateNativeEVMWallet(ctx, custody.EVMCreateWalletRequest{Name: "EVMVault", Role: custody.EVMRoleVault}); err != nil {
		t.Fatal(err)
	}

	// Seed secret markers across core.sqlite + engine DBs + sealed JSONs.
	code, err := store.IssueClaimCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(ctx, code.Code, "OwnerPass123!"); err != nil {
		t.Fatal(err)
	}
	const (
		secretPlugin = "helius-ZERO-LEAK-PLUG-556677"
		secretTG     = "999:ZERO-LEAK-TELEGRAM-889900"
		secretSalt   = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
	)
	localModelsZS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object": "list",
			"data":   []map[string]any{{"id": "gemma4:e2b", "object": "model", "owned_by": "local"}},
		})
	}))
	t.Cleanup(localModelsZS.Close)
	if _, err := store.AI.ChangeAIConnection(ctx, AIConnectionCommand{
		Action:         "add",
		Provider:       "local",
		Name:           "ZeroLeakAI",
		Endpoint:       localModelsZS.URL + "/v1",
		CredentialMode: "local",
	}); err != nil {
		t.Fatal(err)
	}
	sp, _ := store.sealPluginValue("helius", "apiKey", secretPlugin)
	rawP, _ := json.Marshal(dataplugins.Document{Version: 1, Plugins: []dataplugins.Record{{ID: "helius", SealedAPIKey: sp}}})
	_ = os.WriteFile(filepath.Join(dir, "data-plugins.json"), rawP, 0o600)

	autoSvc, err := automation.NewService(automation.Config{DataDir: dir, FixtureMode: true, SecretSource: kr})
	if err != nil {
		t.Fatal(err)
	}
	_ = autoSvc.SetJSONValue(ctx, "telegram_config", map[string]string{"botToken": secretTG})
	_ = autoSvc.Close()

	// Seed a WEN mining entry with plaintext/sealed salt marker.
	wenEng, err := wenmining.NewEngine(wenmining.Config{DataDir: dir, FixtureMode: true, KEKSource: kr})
	if err != nil {
		t.Fatal(err)
	}
	_ = wenEng.Close()
	mDB, err := sql.Open("sqlite", filepath.Join(dir, "mining", "mining.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = mDB.Exec(`INSERT INTO mining_entries(id, wallet_id, cluster, round_slot, kind, salt_hex, created_at) VALUES('e1','w1','devnet',1,'commit',?,1)`, secretSalt)
	_ = mDB.Close()

	var omitted bytes.Buffer
	if _, _, err := store.CreateFullEncryptedBackupStream(ctx, &omitted, FullBackupOptions{Passphrase: "StrongBackupPass!2026", ExcludeVaultKeys: true}, "owner"); err == nil || omitted.Len() != 0 {
		t.Fatal("claimed vault exclusion without a signer")
	}

	// 1. Test ExcludeVaultKeys scrubs vault private keys in the backup while retaining Trader keys.
	var bkBuf bytes.Buffer
	_, manifest, err := store.CreateFullEncryptedBackupStream(ctx, &bkBuf, FullBackupOptions{
		Passphrase:       "StrongBackupPass!2026",
		IncludeCustody:   true,
		ExcludeVaultKeys: true,
	}, "owner")
	if err != nil {
		t.Fatalf("CreateFullEncryptedBackupStream ExcludeVaultKeys: %v", err)
	}
	if !manifest.VaultKeysExcluded {
		t.Fatal("expected manifest.VaultKeysExcluded=true")
	}
	stageCheck := t.TempDir()
	verified, err := backup.ExtractAndVerifyEncrypted(ctx, bytes.NewReader(bkBuf.Bytes()), stageCheck, "StrongBackupPass!2026", IsAllowedBackupStatePath)
	if err != nil {
		t.Fatal(err)
	}
	defer verified.Keybag.Clear()
	cDB, err := sql.Open("sqlite", filepath.Join(stageCheck, filepath.FromSlash(backup.CustodyArchiveEntry)))
	if err != nil {
		t.Fatal(err)
	}
	var vaultCT []byte
	if err := cDB.QueryRow(`SELECT key_ciphertext FROM wallet_keys WHERE wallet_id = ?`, solVault.ID).Scan(&vaultCT); err != nil {
		t.Fatal(err)
	}
	if len(vaultCT) != 0 {
		t.Fatalf("expected vault key_ciphertext to be scrubbed when ExcludeVaultKeys=true, got %d bytes", len(vaultCT))
	}
	var traderNonEmpty int
	if err := cDB.QueryRow(`SELECT COUNT(1) FROM wallet_keys WHERE length(key_ciphertext) > 0`).Scan(&traderNonEmpty); err != nil || traderNonEmpty != 1 {
		t.Fatalf("expected 1 intact Trader wallet key, got %d (err=%v)", traderNonEmpty, err)
	}
	_ = cDB.Close()

	// The scope declared by the archive and the signer's staged rows must agree.
	for _, change := range []string{"intact", "claims_full", "wrong_count"} {
		t.Run(change, func(t *testing.T) {
			stage := t.TempDir()
			v, err := backup.ExtractAndVerifyEncrypted(ctx, bytes.NewReader(bkBuf.Bytes()), stage, "StrongBackupPass!2026", IsAllowedBackupStatePath)
			if err != nil {
				t.Fatal(err)
			}
			defer v.Keybag.Clear()
			switch change {
			case "claims_full":
				v.Manifest.VaultKeysExcluded = false
				v.Manifest.CustodyMeta.VaultKeysExcluded = false
			case "wrong_count":
				v.Manifest.CustodyMeta.SolanaWallets++
			}
			_, result, err := ValidateBackupFiles(ctx, stage, v, func(context.Context, string, []byte) (custody.CustodyBackupMeta, error) {
				return custody.CustodyBackupMeta(*v.Manifest.CustodyMeta), nil
			})
			if (err == nil) != (change == "intact") || result.Valid != (change == "intact") {
				t.Fatalf("inventory valid=%t err=%v", result.Valid, err)
			}
		})
	}

	t.Run("legacy HD exclusion", func(t *testing.T) {
		if _, _, err := cust.CreateNativeWalletCluster(ctx, "old vault", 1, custody.RoleVault, "https://api.devnet.solana.com"); err != nil {
			t.Fatal(err)
		}
		var raw bytes.Buffer
		const pass = "StrongBackupPass!2026"
		if _, _, err := store.CreateFullEncryptedBackupStream(ctx, &raw, FullBackupOptions{Passphrase: pass, IncludeCustody: true}, "owner"); err != nil {
			t.Fatal(err)
		}
		stage := t.TempDir()
		v, err := backup.ExtractAndVerifyEncrypted(ctx, bytes.NewReader(raw.Bytes()), stage, pass, IsAllowedBackupStatePath)
		if err != nil {
			t.Fatal(err)
		}
		defer v.Keybag.Clear()
		// Recreate the earlier filtered inventory after authenticated extraction.
		if err := custody.ExcludeVaultKeysFromSnapshot(ctx, filepath.Join(stage, backup.CustodyArchiveEntry)); err != nil {
			t.Fatal(err)
		}
		v.Manifest.VaultKeysExcluded = true
		v.Manifest.CustodyMeta.VaultKeysExcluded = true
		_, result, err := ValidateBackupFiles(ctx, stage, v, func(context.Context, string, []byte) (custody.CustodyBackupMeta, error) {
			return custody.CustodyBackupMeta(*v.Manifest.CustodyMeta), nil
		})
		if err != nil || !result.Valid || result.VaultKeysExcluded || result.CustodyMeta.VaultKeysExcluded || !strings.Contains(strings.Join(result.Warnings, " "), "HD root") {
			t.Fatalf("legacy HD warning missing: %v %v", result.Warnings, err)
		}
	})

	// 2. Test Honest Zero-Secrets Export leaks ZERO secret files, ZERO secret rows, and ZERO secret markers!
	var zsBuf bytes.Buffer
	if _, err := store.CreateZeroSecretsBackupStream(ctx, &zsBuf, false); err != nil {
		t.Fatalf("CreateZeroSecretsBackupStream: %v", err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(zsBuf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	var allRawBytes bytes.Buffer
	seenEntries := map[string]bool{}
	for {
		hdr, nextErr := tr.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			t.Fatal(nextErr)
		}
		seenEntries[hdr.Name] = true
		data, _ := io.ReadAll(tr)
		allRawBytes.Write(data)
		// Assert zero secret tables survive in core.sqlite.
		if hdr.Name == "core.sqlite" {
			tmpCore := filepath.Join(t.TempDir(), "zs-core.sqlite")
			_ = os.WriteFile(tmpCore, data, 0o600)
			zdb, _ := sql.Open("sqlite", tmpCore)
			var csrfCount, sessCount int
			var pwHash []byte
			_ = zdb.QueryRow(`SELECT COUNT(1) FROM instance_security_meta WHERE k = 'csrf_secret'`).Scan(&csrfCount)
			_ = zdb.QueryRow(`SELECT COUNT(1) FROM sessions`).Scan(&sessCount)
			_ = zdb.QueryRow(`SELECT password_hash FROM instance WHERE id = 1`).Scan(&pwHash)
			_ = zdb.Close()
			if csrfCount != 0 || sessCount != 0 || len(pwHash) != 0 {
				t.Fatalf("zero-secrets core.sqlite leaked auth data: csrf=%d sess=%d pwHash=%d", csrfCount, sessCount, len(pwHash))
			}
		}
	}
	_ = gz.Close()

	for _, forbidden := range append(append([]string(nil), backup.SealedSecretJSONFiles...), backup.CustodyArchiveEntry) {
		if seenEntries[forbidden] {
			t.Fatalf("zero-secrets export included forbidden secret file %s", forbidden)
		}
	}
	rawStr := allRawBytes.String()
	for _, needle := range []string{localModelsZS.URL, secretPlugin, secretTG, secretSalt} {
		if strings.Contains(rawStr, needle) {
			t.Fatalf("zero-secrets export leaked secret marker %q in archive bytes!", needle)
		}
	}
}

func TestPRS4HTTPBackupRestoreFreshnessAndOnboarding(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Source Server A (authenticated owner with password + custody signer).
	dirA := filepath.Join(t.TempDir(), "http-a")
	signerDirA := filepath.Join(t.TempDir(), "http-signer-a")
	_ = EnsurePrivateDirectory(dirA)
	_ = EnsurePrivateDirectory(signerDirA)
	krA := newPRS4MachineKeyring(0xD1)
	storeA, err := openStoreWithTaskSecrets(dirA, krA)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storeA.Close() })
	custA, err := custody.NewService(custody.Config{DataDir: signerDirA, RequireOSKEK: true, KEKSource: krA, RPCTransport: devnetRPCTestTransport()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = custA.Close() })
	factor := filepath.Join(t.TempDir(), "recovery")
	if err := custody.ProvisionSignerRecovery(ctx, signerDirA, custody.Config{RequireOSKEK: true, KEKSource: krA}, factor, ""); err != nil {
		t.Fatal(err)
	}
	storeA.custodySvc = custA

	ownerPW := "OwnerPassPRS4!2026"
	codeA, err := storeA.IssueClaimCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tokenA, err := storeA.Claim(ctx, codeA.Code, ownerPW)
	if err != nil {
		t.Fatal(err)
	}
	if err := custA.ConfigureOwnerAuth(ctx, ownerPW); err != nil {
		t.Fatal(err)
	}
	csrfA := storeA.CSRFToken(tokenA)
	if _, err := custA.CreateNativeWallet(ctx, "HTTPWallet1", custody.RoleTrading, "https://api.devnet.solana.com"); err != nil {
		t.Fatal(err)
	}

	tsA := httptest.NewUnstartedServer(nil)
	hA, err := NewHTTPHandler(storeA, "http://"+tsA.Listener.Addr().String(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	tsA.Config.Handler = hA
	tsA.Start()
	t.Cleanup(tsA.Close)

	// 1. Backup status initially warns never_backed_up.
	stResp := doV2JSONRequest(t, http.MethodGet, tsA.URL+"/api/v1/system/backup/status", tsA.URL, tokenA, "", "", "application/json")
	if stResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /backup/status: %d", stResp.StatusCode)
	}
	var st1 BackupStatusView
	_ = json.NewDecoder(stResp.Body).Decode(&st1)
	_ = stResp.Body.Close()
	if !st1.StaleWarning || st1.StaleReason != "never_backed_up" || st1.CurrentWalletCount != 1 {
		t.Fatalf("unexpected initial backup status: %+v", st1)
	}

	// 2. Generate 24-word recovery key via HTTP.
	rkResp := doV2JSONRequest(t, http.MethodPost, tsA.URL+"/api/v1/system/backup/recovery-key", tsA.URL, tokenA, csrfA, "", "application/json")
	if rkResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /backup/recovery-key: %d", rkResp.StatusCode)
	}
	var rkData struct {
		RecoveryKey string   `json:"recoveryKey"`
		Words       []string `json:"words"`
	}
	_ = json.NewDecoder(rkResp.Body).Decode(&rkData)
	_ = rkResp.Body.Close()
	if len(rkData.Words) != 24 || rkData.RecoveryKey == "" {
		t.Fatalf("unexpected recovery key response: %+v", rkData)
	}

	// 3. POST /api/v1/system/backup mode=full requires step-up when owner password is set!
	bkReqBody, _ := json.Marshal(map[string]any{
		"mode":              "full",
		"passphrase":        rkData.RecoveryKey,
		"includeCustody":    true,
		"includeMarketData": true,
	})
	noStepResp := doV2JSONRequest(t, http.MethodPost, tsA.URL+"/api/v1/system/backup", tsA.URL, tokenA, csrfA, string(bkReqBody), "application/json")
	_ = noStepResp.Body.Close()
	if noStepResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 step-up required without X-Fased-Step-Up, got %d", noStepResp.StatusCode)
	}

	// 4. Mint step-up token for action="system-backup" and download streaming .fasedbackup!
	suBody, _ := json.Marshal(map[string]any{"password": ownerPW, "action": "system-backup", "walletId": "*"})
	suResp := doV2JSONRequest(t, http.MethodPost, tsA.URL+"/api/v1/auth/step-up", tsA.URL, tokenA, csrfA, string(suBody), "application/json")
	var suOut struct {
		StepUpToken string `json:"stepUpToken"`
	}
	_ = json.NewDecoder(suResp.Body).Decode(&suOut)
	_ = suResp.Body.Close()
	if suOut.StepUpToken == "" {
		t.Fatalf("failed to obtain system-backup step-up token (status=%d)", suResp.StatusCode)
	}

	req, _ := http.NewRequest(http.MethodPost, tsA.URL+"/api/v1/system/backup", bytes.NewReader(bkReqBody))
	req.Header.Set("Authorization", "Bearer "+tokenA)
	req.Header.Set("X-CSRF-Token", csrfA)
	req.Header.Set("Origin", tsA.URL)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Fased-Step-Up", suOut.StepUpToken)
	bkResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	archiveBytes, _ := io.ReadAll(bkResp.Body)
	_ = bkResp.Body.Close()
	if bkResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /backup full failed: %d %s", bkResp.StatusCode, string(archiveBytes))
	}
	if bkResp.Header.Get("X-Fased-Backup-Format") != backup.FormatV2 || bkResp.Header.Get("X-Fased-Custody-Included") != "true" {
		t.Fatalf("unexpected backup response headers: %+v", bkResp.Header)
	}

	// 5. Backup status is now fresh; creating another wallet triggers staleWarning=new_wallets!
	// The client can receive the last byte before the handler records successful delivery.
	var st2 BackupStatusView
	for deadline := time.Now().Add(2 * time.Second); ; {
		stResp2 := doV2JSONRequest(t, http.MethodGet, tsA.URL+"/api/v1/system/backup/status", tsA.URL, tokenA, "", "", "application/json")
		err := json.NewDecoder(stResp2.Body).Decode(&st2)
		stResp2.Body.Close()
		if err != nil || stResp2.StatusCode != http.StatusOK {
			t.Fatalf("backup status %d: %v", stResp2.StatusCode, err)
		}
		if st2.LastBackupAt > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st2.StaleWarning || !st2.LastBackupCustody || st2.LastWalletCount != 1 {
		t.Fatalf("expected fresh backup status after full backup, got %+v", st2)
	}
	actual := sha256.Sum256(archiveBytes)
	digest := hex.EncodeToString(actual[:])
	probe := func(private bool, hash string) bool {
		r := httptest.NewRequest(http.MethodGet, tsA.URL+RestartProbePath, nil)
		if private {
			r = r.WithContext(context.WithValue(r.Context(), privateIPCKey{}, true))
		}
		r.Header.Set("X-Fased-Archive-SHA256", hash)
		w := httptest.NewRecorder()
		hA.ServeHTTP(w, r)
		var health Health
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &health) != nil {
			t.Fatalf("probe status %d", w.Code)
		}
		return health.Capabilities["recoveryVerified"]
	}
	if !probe(true, digest) || probe(false, digest) || probe(true, strings.Repeat("0", 64)) {
		t.Fatal("recovery receipt must match private exact archive only")
	}
	if _, err := custA.CreateNativeWallet(ctx, "HTTPWallet2", custody.RoleTrading, "https://api.devnet.solana.com"); err != nil {
		t.Fatal(err)
	}
	stResp3 := doV2JSONRequest(t, http.MethodGet, tsA.URL+"/api/v1/system/backup/status", tsA.URL, tokenA, "", "", "application/json")
	var st3 BackupStatusView
	_ = json.NewDecoder(stResp3.Body).Decode(&st3)
	_ = stResp3.Body.Close()
	if !st3.StaleWarning || st3.StaleReason != "new_wallets" || st3.WalletsCreatedSince != 1 {
		t.Fatalf("expected new_wallets freshness warning, got %+v", st3)
	}

	if probe(true, digest) {
		t.Fatal("changed wallet inventory still accepted")
	}
	// 6. Fresh Unclaimed Server B restores via pre-auth X-Fased-Claim-Code!
	dirB := filepath.Join(t.TempDir(), "http-b")
	signerDirB := filepath.Join(t.TempDir(), "http-signer-b")
	_ = EnsurePrivateDirectory(dirB)
	_ = EnsurePrivateDirectory(signerDirB)
	krB := newPRS4MachineKeyring(0xE2)
	storeB, err := openStoreWithTaskSecrets(dirB, krB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storeB.Close() })
	custB, err := custody.NewService(custody.Config{DataDir: signerDirB, RequireOSKEK: true, KEKSource: krB})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = custB.Close() })
	if err := custody.ProvisionSignerRecovery(ctx, signerDirB, custody.Config{RequireOSKEK: true, KEKSource: krB}, "", factor); err != nil {
		t.Fatal(err)
	}
	storeB.custodySvc = custB

	claimB, err := storeB.IssueClaimCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tsB := httptest.NewUnstartedServer(nil)
	hB, err := NewHTTPHandler(storeB, "http://"+tsB.Listener.Addr().String(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	tsB.Config.Handler = hB
	tsB.Start()
	t.Cleanup(tsB.Close)

	stream, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	unregister := hB.registerSessionStream(tokenHash("old-session"), cancelStream)
	defer unregister()
	// Unicode credentials and edge whitespace must survive the browser header path.
	const unicodePass = "  密钥 café 🔑 тест  "
	var encodedArchive bytes.Buffer
	if _, _, err := storeA.CreateFullEncryptedBackupStream(ctx, &encodedArchive, FullBackupOptions{Passphrase: unicodePass}, "owner"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		value     string
		duplicate bool
		status    int
	}{
		{base64.StdEncoding.EncodeToString([]byte(unicodePass)), false, 200},
		{base64.StdEncoding.EncodeToString([]byte(unicodePass)), true, 400},
		{"invalid!", false, 400}, {"/w==", false, 400},
	} {
		req, err := http.NewRequest(http.MethodPost, tsB.URL+"/api/v1/system/restore/verify", bytes.NewReader(encodedArchive.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", tsB.URL)
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("X-Fased-Claim-Code", claimB.Code)
		req.Header.Set("X-Fased-Backup-Passphrase-B64", tc.value)
		if tc.duplicate {
			req.Header.Set("X-Fased-Backup-Passphrase", unicodePass[2:len(unicodePass)-2])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Fatalf("encoded verification status %d, want %d", resp.StatusCode, tc.status)
		}
	}
	// Wrong passphrase returns HTTP 400 invalid_passphrase (NEVER 401!).
	badReq, _ := http.NewRequest(http.MethodPost, tsB.URL+"/api/v1/system/restore/verify", bytes.NewReader(archiveBytes))
	badReq.Header.Set("Origin", tsB.URL)
	badReq.Header.Set("Content-Type", "application/octet-stream")
	badReq.Header.Set("X-Fased-Claim-Code", claimB.Code)
	badReq.Header.Set("X-Fased-Backup-Passphrase", "wrong-key-9999999")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	var badErr map[string]string
	_ = json.NewDecoder(badResp.Body).Decode(&badErr)
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest || badErr["code"] != "invalid_passphrase" {
		t.Fatalf("expected 400 invalid_passphrase, got %d %+v", badResp.StatusCode, badErr)
	}

	var reviewed string
	for _, data := range [][]byte{archiveBytes[:len(archiveBytes)/2], archiveBytes} {
		req, err := http.NewRequest(http.MethodPost, badReq.URL.String(), bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header = badReq.Header.Clone()
		req.Header.Set("X-Fased-Backup-Passphrase", rkData.RecoveryKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode == http.StatusOK {
			var result struct {
				Digest string `json:"archiveSha256"`
			}
			want := sha256.Sum256(data)
			if err := json.NewDecoder(resp.Body).Decode(&result); err != nil || result.Digest != hex.EncodeToString(want[:]) {
				t.Error("missing or wrong archive identity")
			}
			reviewed = result.Digest
		}
		_ = resp.Body.Close()
		if (resp.StatusCode == http.StatusOK) != (len(data) == len(archiveBytes)) || !storeB.VerifyUnclaimedClaimCode(ctx, claimB.Code) {
			t.Fatalf("verify-only status %d for %d bytes or claim consumed", resp.StatusCode, len(data))
		}
	}
	if stream.Err() != nil {
		t.Fatal("verification closed existing session stream")
	}
	// Correct 24-word recovery key verifies & restores onto Server B cleanly!
	restReq, _ := http.NewRequest(http.MethodPost, tsB.URL+"/api/v1/system/restore", bytes.NewReader(archiveBytes))
	restReq.Header.Set("Origin", tsB.URL)
	restReq.Header.Set("Content-Type", "application/octet-stream")
	restReq.Header.Set("X-Fased-Claim-Code", claimB.Code)
	restReq.Header.Set("X-Fased-Backup-Passphrase", rkData.RecoveryKey)
	// A different valid archive with valid credentials must not replace the reviewed one.
	for _, digests := range [][]string{nil, {reviewed, reviewed}, {reviewed}} {
		req, err := http.NewRequest(http.MethodPost, restReq.URL.String(), bytes.NewReader(encodedArchive.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header = restReq.Header.Clone()
		req.Header.Del("X-Fased-Backup-Passphrase")
		req.Header.Set("X-Fased-Backup-Passphrase-B64", base64.StdEncoding.EncodeToString([]byte(unicodePass)))
		for _, d := range digests {
			req.Header.Add("X-Fased-Archive-SHA256", d)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var fault map[string]string
		_ = json.NewDecoder(resp.Body).Decode(&fault)
		resp.Body.Close()
		want := 400
		if len(digests) == 1 {
			want = 409
		}
		if resp.StatusCode != want || fault["code"] != "archive_mismatch" || !storeB.VerifyUnclaimedClaimCode(ctx, claimB.Code) {
			t.Fatalf("archive mismatch status %d code %s", resp.StatusCode, fault["code"])
		}
	}
	restReq.Header.Set("X-Fased-Archive-SHA256", reviewed)
	restResp, err := http.DefaultClient.Do(restReq)
	if err != nil {
		t.Fatal(err)
	}
	var restOut BackupRestoreResult
	_ = json.NewDecoder(restResp.Body).Decode(&restOut)
	_ = restResp.Body.Close()
	if restResp.StatusCode != http.StatusOK || !restOut.Restored || !restOut.CustodyRestored {
		t.Fatalf("pre-auth onboarding restore failed: status=%d out=%+v", restResp.StatusCode, restOut)
	}
	if stream.Err() == nil {
		t.Fatal("restore left prior session stream active")
	}
	wsB, err := custB.ListWallets(ctx)
	if err != nil || len(wsB) != 1 || wsB[0].Name != "HTTPWallet1" {
		t.Fatalf("expected restored HTTPWallet1 on Server B, got %+v err=%v", wsB, err)
	}
}

func TestHost7ScrubOlderSchema(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "core.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("CREATE TABLE instance(id INTEGER PRIMARY KEY,password_hash BLOB,claim_hash BLOB); INSERT INTO instance VALUES(1,'private-password-marker','private-claim-marker')")
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	if err := backup.ScrubZeroSecretsSnapshot(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte("private-")) {
		t.Fatalf("legacy credential survived staged scrub: %v", err)
	}
}

func TestHost7RegistrationRevocation(t *testing.T) {
	h := &HTTPHandler{store: fixtureStore(t)}
	for _, all := range []bool{false, true} {
		h.confirmations.BeginPasskey(h.store.now(), auth.Registration, "challenge", "session")
		if all {
			h.revokeWorkspaceAccess("")
		} else {
			h.revokeSessionAccess("session")
		}
		if h.confirmations.FinishPasskey(h.store.now(), auth.Registration, "challenge", "session") {
			t.Errorf("registration survived revocation (all=%v)", all)
		}
	}
}

func TestC9SessionAccess(t *testing.T) {
	h := &HTTPHandler{streamTickets: map[string]streamTicketEntry{}}
	for _, id := range []string{"a", "b", "c"} {
		h.streamTickets[id] = streamTicketEntry{sessionToken: id}
		h.registerSessionStream(tokenHash(id), func() { h.streamRegMu.Lock(); defer h.streamRegMu.Unlock() })
		h.confirmations.BeginPasskey(time.Now(), auth.Assertion, id, tokenHash(id))
	}
	check := func(want string) {
		t.Helper()
		if len(h.activeStreams) != len(want) || len(h.streamTickets) != len(want) {
			t.Fatalf("want %q, got %d streams and %d tickets", want, len(h.activeStreams), len(h.streamTickets))
		}
		for _, id := range want {
			if _, ok := h.streamTickets[string(id)]; !ok {
				t.Fatalf("lost ticket %c", id)
			}
		}
	}
	h.revokeSessionAccess("")
	check("abc")
	h.revokeSessionAccess(tokenHash("a"))
	check("bc")
	if h.confirmations.FinishPasskey(time.Now(), auth.Assertion, "a", tokenHash("a")) || !h.confirmations.FinishPasskey(time.Now(), auth.Assertion, "b", tokenHash("b")) {
		t.Fatal("wrong session revoked")
	}
	h.revokeWorkspaceAccess(tokenHash("c"))
	check("c")
	if h.confirmations.FinishPasskey(time.Now(), auth.Assertion, "c", tokenHash("c")) {
		t.Fatal("retained session kept old confirmation")
	}
	h.revokeWorkspaceAccess("")
	check("")
}

type cancelBackupWriter struct{ cancel context.CancelFunc }

func (w cancelBackupWriter) Write(p []byte) (int, error) { w.cancel(); return len(p), nil }

func TestD2CancelledBackupCleanup(t *testing.T) {
	s := fixtureStore(t)
	for _, mode := range []string{"zero", "full"} {
		ctx, cancel := context.WithCancel(t.Context())
		dst := cancelBackupWriter{cancel}
		var err error
		if mode == "zero" {
			_, err = s.CreateZeroSecretsBackupStream(ctx, dst, false)
		} else {
			_, _, err = s.CreateFullEncryptedBackupStream(ctx, dst, FullBackupOptions{Passphrase: "fixture-backup-passphrase"}, "owner")
		}
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s: cancellation reported as %v", mode, err)
		}
		if left, _ := filepath.Glob(filepath.Join(s.dir, ".fased-*backup*")); len(left) != 0 {
			t.Fatalf("staging left behind: %v", left)
		}

	}
}

func TestD2BackupRequiresCore(t *testing.T) {
	for _, sealed := range []bool{true, false} {
		if _, err := StageStateFilesForBackup(t.Context(), t.TempDir(), t.TempDir(), false, sealed, ""); err == nil {
			t.Errorf("sealed=%v accepted unrestorable inventory", sealed)
		}
	}
}

func TestD2FailedVerificationCleanup(t *testing.T) {
	s := fixtureStore(t)
	const pass = "backup-fixture-passphrase"
	var b bytes.Buffer
	if _, _, err := s.CreateFullEncryptedBackupStream(t.Context(), &b, FullBackupOptions{Passphrase: pass}, "owner"); err != nil {
		t.Fatal(err)
	}
	truncated := b.Bytes()[:b.Len()-4]
	if _, err := s.VerifyEncryptedBackupStream(t.Context(), bytes.NewReader(truncated), pass); err == nil {
		t.Fatal("verified a partial archive")
	}
	if _, err := s.ApplyEncryptedBackupRestore(t.Context(), bytes.NewReader(truncated), pass, "owner"); err == nil {
		t.Fatal("restored a partial archive")
	}
	if err := s.db.PingContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if left, err := filepath.Glob(filepath.Join(s.dir, ".fased-backup-*")); err != nil || len(left) != 0 {
		t.Fatal("staging cleanup", left, err)
	}
}

func TestPass3ExclusiveRestore(t *testing.T) {
	s := fixtureStore(t)
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := s.ApplyEncryptedBackupRestore(t.Context(), &blockedArchive{entered: entered, release: release}, "test", "fixture")
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("restore did not start")
	}
	h := &HTTPHandler{store: s, hosts: map[string]bool{"localhost": true}}
	health := func() int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/api/v1/health", nil))
		return w.Code
	}
	status := health()
	walErr := s.CheckpointWAL(t.Context())
	_, parallel := s.ApplyEncryptedBackupRestore(t.Context(), strings.NewReader("bad"), "test", "fixture")
	close(release)
	if err := <-done; err == nil {
		t.Fatal("accepted corrupt input")
	}
	if status != 503 || walErr == nil || parallel == nil || !strings.Contains(parallel.Error(), "maintenance") {
		t.Fatalf("during restore: HTTP %d WAL %v second restore %v", status, walErr, parallel)
	}
	if status = health(); status != 200 {
		t.Errorf("health after refusal %d", status)
	}
	if err := s.CheckpointWAL(t.Context()); err != nil {
		t.Fatal(err)
	}
}

type blockedArchive struct{ entered, release chan struct{} }

func (b *blockedArchive) Read([]byte) (int, error) {
	select {
	case <-b.entered:
	default:
		close(b.entered)
	}
	<-b.release
	return 0, io.ErrUnexpectedEOF
}

// Count bytes consumed without allocating a multi-gigabyte test archive.
type restoreCountReader struct{}

func (restoreCountReader) Read(p []byte) (int, error) { return len(p), nil }
func TestRestoreArchiveBodyBoundary(t *testing.T) {
	body := limitRestoreBody(httptest.NewRecorder(), io.NopCloser(restoreCountReader{}))
	defer body.Close()
	buf := make([]byte, 1<<20)
	var total int64
	for total < 5<<30 {
		n, err := body.Read(buf)
		total += int64(n)
		if err != nil {
			var limit *http.MaxBytesError
			if !errors.As(err, &limit) || total != limit.Limit || total <= backup.MaxTotalExtractBytes {
				t.Fatalf("limit %d: %v", total, err)
			}
			return
		}
	}
	t.Fatal("unbounded restore")
}

func TestBackupForeignKeyRecovery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "core.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec("PRAGMA foreign_keys=OFF; CREATE TABLE owners(id INTEGER PRIMARY KEY); CREATE TABLE receipts(owner INTEGER REFERENCES owners(id)); INSERT INTO receipts VALUES(17)")
	if err != nil {
		t.Fatal(err)
	}
	for _, broken := range []bool{true, false} {
		if !broken {
			if _, err = db.Exec("INSERT INTO owners VALUES(17)"); err != nil {
				t.Fatal(err)
			}
		}
		_, err := StageStateFilesForBackup(t.Context(), dir, t.TempDir(), false, true, "")
		if (err != nil) != broken {
			t.Errorf("stage broken=%v: %v", broken, err)
		}
		verified := &backup.VerifiedArchive{Manifest: backup.ManifestV2{Files: map[string]backup.FileRecord{"core.sqlite": {}}}}
		_, result, err := ValidateBackupFiles(t.Context(), dir, verified, nil)
		if (err != nil) != broken || result.Valid == broken {
			t.Errorf("verify broken=%v valid=%v: %v", broken, result.Valid, err)
		}
	}
}

func TestBackupRoleIdentity(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "profile")
	st, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := st.instanceID
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	const roles = "ai-roles.json"
	files := map[string]backup.FileRecord{"core.sqlite": {}, roles: {}}
	for _, tc := range []struct {
		name, doc string
		valid     bool
	}{
		{"foreign", `{"Instance":"foreign","Roles":{}}`, false},
		{"missing", `{"Roles":{}}`, false},
		{"null", `{"Instance":"` + id + `","Roles":null}`, false},
		{"broken", `{"Instance":`, false},
		{"matched", `{"Instance":"` + id + `","Roles":{"fast":{"ask":true},"deep":{"ask":true},"chat":{"ask":true}}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, roles), []byte(tc.doc), 0600); err != nil {
				t.Fatal(err)
			}
			stage := filepath.Join(t.TempDir(), "stage")
			if err := os.Mkdir(stage, 0700); err != nil {
				t.Fatal(err)
			}
			_, err := StageStateFilesForBackup(ctx, dir, stage, false, true, "")
			if (err == nil) != tc.valid {
				t.Errorf("export valid=%t err=%v", tc.valid, err)
			}
			v := &backup.VerifiedArchive{Manifest: backup.ManifestV2{Files: files}}
			_, res, err := ValidateBackupFiles(ctx, stage, v, nil)
			if (err == nil) != tc.valid || res.Valid != tc.valid {
				t.Errorf("verify valid=%t err=%v", res.Valid, err)
			}
			err = PrepareRestoredState(ctx, &backup.Restore{}, stage, t.TempDir(), []string{roles, "core.sqlite"})
			if (err == nil) != tc.valid {
				t.Errorf("restore valid=%t err=%v", tc.valid, err)
			}
		})
	}
}
