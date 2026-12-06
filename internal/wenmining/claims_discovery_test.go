package wenmining

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestListClaimableItemsDiscoversOnChainEntryWithoutLocalSQLiteRow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	epoch := int64(1795800000)
	var curNow atomic.Int64
	curNow.Store(epoch + 21*600 + 100) // slot 22

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	kh := sha256.Sum256(pub)
	keyID := hex.EncodeToString(kh[:])

	progID := onchain.WENMiningDevnetProgramID
	ledgerID := onchain.WENMiningDevnetLedgerID
	mintID, _ := onchain.WENMiningMintPDA(progID, ledgerID)
	btcMint := onchain.WENMiningDevnetBTCMint
	rtAddr, _ := onchain.WENMiningRuntimePDA(progID, ledgerID)
	stAddr, _ := onchain.WENMiningStakingStatePDA(progID, ledgerID)
	trAddr, _ := onchain.WENMiningTreasuryStatePDA(progID, ledgerID)

	settledSlot := uint64(20)
	settledRkAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, settledSlot)
	settledPageAddr, _ := onchain.WENMiningShardPagePDA(progID, settledRkAddr, 0, 0)

	var walletPub string
	transport := testRT(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(raw, &req)
		var res any
		switch req.Method {
		case "getGenesisHash":
			res = custody.SolanaDevnetGenesis
		case "getBalance":
			res = map[string]any{"value": 5_000_000_000}
		case "getMultipleAccounts":
			var addrs []string
			if len(req.Params) > 0 {
				_ = json.Unmarshal(req.Params[0], &addrs)
			}
			vals := make([]any, 0, len(addrs))
			for _, a := range addrs {
				var acct []byte
				owner := progID
				lamps := uint64(1_000_000)
				switch a {
				case progID:
					acct = []byte{2, 0, 0, 0}
					owner = onchain.BPFLoaderUpgradeableID
				case rtAddr:
					acct = buildTestRuntimeFrame(ledgerID, mintID, btcMint, epoch, 1)
				case stAddr:
					acct = buildTestStakingFrame(ledgerID)
				case trAddr:
					acct = buildTestTreasuryFrame(ledgerID, 55_000, 12_500_000_000)
				case settledRkAddr:
					acct = buildTestRoundFrame(ledgerID, settledSlot, epoch-90_000, 3, 2_000_000_000, 50_000_000_000, 100_000_000, 0, 6_000_000, 6_009_000)
				case settledPageAddr:
					if walletPub != "" {
						acct = buildTestPageFrame(ledgerID, settledRkAddr, walletPub, settledSlot, 9, 40_000_000, 38_000_000, 4_000_000_000)
					}
				}
				if acct == nil {
					vals = append(vals, nil)
				} else {
					vals = append(vals, map[string]any{
						"owner":    owner,
						"lamports": lamps,
						"data":     []string{base64.StdEncoding.EncodeToString(acct), "base64"},
					})
				}
			}
			res = map[string]any{"context": map[string]any{"slot": 555}, "value": vals}
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(body)),
		}, nil
	})

	payloadBytes, _ := json.Marshal(onchain.WENMiningManifestPayload{
		Schema:             onchain.WENMiningManifestSchema,
		Sequence:           "1",
		IssuedAt:           curNow.Load() - 60,
		ExpiresAt:          curNow.Load() + 86400,
		MinFasedVersion:    "0.5.0",
		ProtocolSchemaHash: onchain.WENMiningProtocolSchemaHash,
		Clusters: map[string]onchain.WENMiningManifestCluster{
			"devnet": {
				Status:            "active",
				GenesisHash:       custody.SolanaDevnetGenesis,
				ProgramID:         progID,
				LedgerID:          ledgerID,
				Mint:              mintID,
				BTCMint:           btcMint,
				ExpectedELFBytes:  onchain.WENMiningDevnetELFBytes,
				ExpectedELFSHA256: onchain.WENMiningDevnetELFSHA256,
			},
		},
	})
	msg := append([]byte(onchain.WENMiningManifestDomain), payloadBytes...)
	envBytes, _ := json.Marshal(onchain.WENMiningManifestEnvelope{
		Version:   1,
		KeyID:     keyID,
		Payload:   json.RawMessage(payloadBytes),
		Signature: ed25519.Sign(priv, msg),
	})
	manifestSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(envBytes)
	}))
	defer manifestSrv.Close()

	custSvc, err := custody.NewService(custody.Config{
		DataDir:            t.TempDir(),
		FastKDF:            true,
		RPCTransport:       transport,
		ManifestVerifyKeys: map[string]string{keyID: hex.EncodeToString(pub)},
		Now:                func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer custSvc.Close()

	w, err := custSvc.CreateNativeWallet(ctx, "Imported Miner", custody.RoleMining, "https://devnet.helius.test/?api-key=secret-token")
	if err != nil {
		t.Fatal(err)
	}
	walletPub = w.PublicKey

	eng, err := NewEngine(Config{
		DataDir:              t.TempDir(),
		Custody:              custSvc,
		FixtureMode:          false,
		ManifestURLs:         []string{manifestSrv.URL},
		ManifestSyncInterval: time.Hour,
		HTTPClient:           manifestSrv.Client(),
		Now:                  func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	var localCount int
	if err := eng.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM mining_entries WHERE wallet_id = ?`, w.ID).Scan(&localCount); err != nil {
		t.Fatal(err)
	}
	if localCount != 0 {
		t.Fatalf("expected 0 local mining_entries before discovery, got %d", localCount)
	}

	items, err := eng.ListClaimableItemsForCluster(ctx, "devnet", w.ID)
	if err != nil {
		t.Fatalf("ListClaimableItemsForCluster: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 on-chain discovered claimable item, got %d (%+v)", len(items), items)
	}
	if items[0].RoundSlot != settledSlot {
		t.Fatalf("expected RoundSlot=%d, got %d", settledSlot, items[0].RoundSlot)
	}
	if items[0].SolLamports != 38_000_000 {
		t.Fatalf("expected SolLamports=38000000, got %d", items[0].SolLamports)
	}
	if items[0].SatAtoms != 4_000_000_000 {
		t.Fatalf("expected SatAtoms=4000000000, got %d", items[0].SatAtoms)
	}
}

func TestSubmitCloseNonceFailedTxDoesNotMarkNonceClosed(t *testing.T) {
	t.Parallel()
	ctx, cs, baseEng, w := setupWave1MiningTestHarness(t, nil)
	sel := uint8(2)
	baseEng.recordEntry(ctx, w.ID, "devnet", 42, 0, 0, 0, 9, true, false, "commit", &sel, "wide", 0.05, 0, 0, strings.Repeat("ab", 32), "sig-commit", custody.LedgerConfirmed)

	fault := &wave1FaultCustody{
		Service: cs,
		onExec: func(ctx context.Context, walletID, reviewID, actor string) (custody.LedgerEntry, error) {
			return custody.LedgerEntry{
				ID:          "led-close-nonce-fail",
				WalletID:    walletID,
				State:       custody.LedgerFailed,
				TxSignature: "sig-close-fail",
				Error:       "custom program error: 0x1771",
			}, nil
		},
	}
	eng, err := NewEngine(Config{
		DataDir:     t.TempDir(),
		Custody:     fault,
		FixtureMode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	eng.db = baseEng.db
	t.Cleanup(func() { eng.db = nil; _ = eng.Close() })

	_, led, closeErr := eng.SubmitCloseNonce(ctx, CloseNonceRequest{
		WalletID:  w.ID,
		Cluster:   "devnet",
		RoundSlot: 42,
		Nonce:     9,
	})
	if closeErr == nil {
		t.Fatalf("expected SubmitCloseNonce to return error when tx failed, got nil")
	}
	if led == nil || led.State != custody.LedgerFailed {
		t.Fatalf("expected failed ledger entry, got %+v", led)
	}

	var nonceClosed int
	if err := baseEng.db.QueryRowContext(ctx, `SELECT nonce_closed FROM mining_entries WHERE wallet_id = ? AND cluster = 'devnet' AND round_slot = 42 AND kind = 'commit' LIMIT 1`, w.ID).Scan(&nonceClosed); err != nil {
		t.Fatal(err)
	}
	if nonceClosed != 0 {
		t.Fatalf("expected nonce_closed to remain 0 after failed tx, got %d", nonceClosed)
	}
}
