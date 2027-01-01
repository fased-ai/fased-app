package custody

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type transferFixture struct {
	s             *Service
	cfg           Config
	wallet        EVMWalletPublic
	req           EVMSendRequest
	sends         int
	depleted      bool
	hash, receipt string
	onSend        func() error
}

func (f *transferFixture) open(t *testing.T) {
	t.Helper()
	if f.s != nil {
		if err := f.s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	s, err := NewService(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.s = s
}
func newTransferFixture(t *testing.T, token bool) *transferFixture {
	t.Helper()
	f := &transferFixture{req: EVMSendRequest{ChainID: 11155111, To: "0x000000000000000000000000000000000000dEaD", AmountEth: "0.01", GasLimit: 60000, MaxPriorityWei: "1000000000", MaxFeePerGasWei: "2000000000"}}
	if token {
		f.req.TokenContract = "0x0000000000000000000000000000000000001234"
		f.req.Decimals = 6
	}
	f.cfg = Config{DataDir: t.TempDir(), FastKDF: true, RPCTransport: p0RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		var q struct {
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			return nil, err
		}
		var result any
		switch q.Method {
		case "eth_chainId":
			result = "0xaa36a7"
		case "eth_getBalance", "eth_call":
			result = "0x1bc16d674ec80000"
			if q.Method == "eth_call" && f.depleted {
				result = "0x0"
			}
		case "eth_getTransactionCount":
			result = fmt.Sprintf("0x%x", f.sends)
		case "eth_blockNumber":
			result = "0x1"
		case "eth_sendRawTransaction":
			var raw string
			_ = json.Unmarshal(q.Params[0], &raw)
			data, _ := hex.DecodeString(strings.TrimPrefix(raw, "0x"))
			hash := venuecrypto.Keccak256(data)
			f.hash = "0x" + hex.EncodeToString(hash[:])
			f.sends++
			if f.onSend != nil {
				if err := f.onSend(); err != nil {
					return nil, err
				}
			}
			result = f.hash
			if f.receipt == "wrong reply" {
				result = "0x" + strings.Repeat("a", 64)
			}
		case "eth_getTransactionReceipt":
			if f.receipt != "" {
				result = map[string]any{"transactionHash": f.receipt, "status": "0x1"}
			}
		default:
			return nil, fmt.Errorf("unexpected RPC %s", q.Method)
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}
	if dir := os.Getenv("FASED_SYNTHETIC_TRANSFER_CRASH_DIR"); dir != "" {
		f.cfg.DataDir = dir
		f.open(t)
		f.wallet.ID = "synthetic"
		f.onSend = func() error { os.Exit(79); return nil }
		_, err := f.send(t.Context())
		t.Fatalf("child never reached mock transport %v", err)
	}
	f.open(t)
	t.Cleanup(func() { f.s.Close() })
	w, err := f.s.CreateNativeEVMWallet(t.Context(), EVMCreateWalletRequest{Name: "Synthetic", Role: EVMRoleTrading, PrimaryRPCURL: "https://test.rpc.example"})
	if err != nil {
		t.Fatal(err)
	}
	f.wallet = w
	return f
}
func (f *transferFixture) send(ctx context.Context) (EVMLedgerEntry, error) {
	return f.s.SendEVMTransfer(ctx, f.wallet.ID, f.req, "owner")
}
func TestTransferInterrupted(t *testing.T) {
	for _, token := range []bool{false, true} {
		t.Run(fmt.Sprint("token=", token), func(t *testing.T) {
			ctx := t.Context()
			f := newTransferFixture(t, token)
			sendCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			f.onSend = func() error {
				var n int
				if err := f.s.db.QueryRow("SELECT count(*) FROM evm_ledger WHERE tx_hash=?", f.hash).Scan(&n); err != nil || n != 1 {
					t.Errorf("missing reservation at dispatch %d %v", n, err)
				}
				cancel()
				return context.Canceled
			}
			if _, err := f.send(sendCtx); err == nil {
				t.Fatal("ambiguous send treated as success")
			}
			original := f.hash
			f.open(t)
			entries, err := f.s.ListEVMLedger(ctx, f.wallet.ID, 20)
			if err != nil || len(entries) != 1 || entries[0].TxHash != original || entries[0].State != "unknown" {
				t.Errorf("pending ledger %+v %v", entries, err)
			}
			f.onSend = nil
			for _, receipt := range []string{"", "0x" + strings.Repeat("1", 64), original} {
				f.receipt = receipt
				if _, err = f.send(ctx); err == nil || f.sends != 1 {
					t.Fatalf("unreviewed second dispatch %d %v", f.sends, err)
				}
			}
			f.open(t)
			entries, err = f.s.ListEVMLedger(ctx, f.wallet.ID, 20)
			if err != nil || len(entries) != 1 || entries[0].TxHash != original || entries[0].State != "confirmed" {
				t.Fatalf("confirmed ledger %+v %v", entries, err)
			}
			var nonce, amount, contract, proof string
			if err = f.s.db.QueryRow("SELECT nonce,reserved_wei,token_contract,proof FROM evm_transfer_intents WHERE ledger_id=?", entries[0].ID).Scan(&nonce, &amount, &contract, &proof); err != nil || nonce != "0" || !strings.EqualFold(contract, f.req.TokenContract) || proof != EVMSendProofDigest(f.wallet.ID, f.req) {
				t.Fatalf("missing intent %v", err)
			}
			native, count := f.s.getEVMDailyUsageLocked(ctx, f.wallet.ID, f.req.ChainID, f.s.dayUTC())
			if count != 1 || amount != native.String() {
				t.Fatalf("reserved twice %s %d", native, count)
			}
			if token {
				v, n := f.s.getEVMTokenDailyUsageLocked(ctx, f.wallet.ID, f.req.ChainID, contract, f.s.dayUTC())
				if n != 1 || v.String() != "10000" {
					t.Fatalf("token charge %s %d", v, n)
				}
			}
		})
	}
}

func TestTransferReservationAndDeletion(t *testing.T) {
	ctx := t.Context()
	f := newTransferFixture(t, true)
	if _, err := f.s.db.Exec("CREATE TRIGGER no_ledger BEFORE INSERT ON evm_ledger BEGIN SELECT RAISE(ABORT,'ledger offline'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.send(ctx); err == nil || f.sends != 0 {
		t.Errorf("dispatch despite ledger failure %v sends=%d", err, f.sends)
	}
	for _, tbl := range []string{"evm_daily_usage", "evm_token_daily_usage"} {
		var n int
		if err := f.s.db.QueryRow("SELECT count(*) FROM " + tbl).Scan(&n); err != nil || n != 0 {
			t.Errorf("orphan charge %s %d %v", tbl, n, err)
		}
	}
	if _, err := f.s.db.Exec("DROP TRIGGER no_ledger"); err != nil {
		t.Fatal(err)
	}
	f.onSend = func() error { return errors.New("synthetic lost reply") }
	if _, err := f.send(ctx); err == nil {
		t.Fatal("expected unknown")
	}
	if ok, err := f.s.DeleteEVMWallet(ctx, f.wallet.ID); ok || err == nil {
		t.Fatal("removed unresolved wallet")
	}
}

func TestTransferSnapshotAndMigration(t *testing.T) {
	for _, version := range []int{5, 6} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			f := newTransferFixture(t, false)
			if _, err := f.s.db.Exec(fmt.Sprintf("DROP TABLE evm_transfer_intents; PRAGMA user_version=%d", version)); err != nil {
				t.Fatal(err)
			}
			f.open(t)
			var v int
			if err := f.s.db.QueryRow("PRAGMA user_version").Scan(&v); err != nil || v != version {
				t.Fatal("schema", v, err)
			}
			if _, err := f.s.db.Exec("CREATE TRIGGER interrupted BEFORE UPDATE OF state ON evm_ledger BEGIN SELECT RAISE(ABORT,'offline'); END"); err != nil {
				t.Fatal(err)
			}
			if _, err := f.send(t.Context()); err == nil || f.sends != 1 {
				t.Fatal("failed update hidden", err)
			}
			snapshot := filepath.Join(t.TempDir(), "snapshot.sqlite")
			if _, err := f.s.db.Exec("VACUUM INTO ?", snapshot); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", sqliteURI(snapshot))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var count int
			if err = db.QueryRow("SELECT count(*) FROM evm_transfer_intents i JOIN evm_ledger e ON e.id=i.ledger_id JOIN evm_daily_usage u ON u.wallet_id=e.wallet_id AND u.day_utc=i.day_utc AND u.chain_id=i.chain_id WHERE e.state='unknown' AND e.tx_hash=? AND i.reserved_wei=u.spent_wei", f.hash).Scan(&count); err != nil || count != 1 {
				t.Fatal("invalid recovery image", count, err)
			}
			f.open(t)
			if _, err = f.s.db.Exec("DROP TRIGGER interrupted"); err != nil {
				t.Fatal(err)
			}
			f.receipt = f.hash
			if _, err = f.send(t.Context()); err == nil || f.sends != 1 {
				t.Fatal("retry sent a second payment")
			}
			if ok, err := f.s.DeleteEVMWallet(t.Context(), f.wallet.ID); !ok || err != nil {
				t.Fatal("confirmed delete", err)
			}
			if err = f.s.db.QueryRow("SELECT count(*) FROM evm_ledger WHERE state='confirmed' AND tx_hash=?", f.hash).Scan(&count); err != nil || count != 1 {
				t.Fatal("lost history", count, err)
			}
		})
	}
}
func TestTransferFailedSchema(t *testing.T) {
	f := newTransferFixture(t, false)
	if _, err := f.s.db.Exec("DROP TABLE evm_transfer_intents; CREATE INDEX evm_transfer_intents ON evm_ledger(state)"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	if next, err := NewService(f.cfg); err == nil {
		next.Close()
		t.Fatal("ignored schema error")
	}
}
func TestTransferUntrustedReplyAndLegacy(t *testing.T) {
	f := newTransferFixture(t, false)
	f.receipt = "wrong reply"
	if e, err := f.send(t.Context()); err == nil || e.TxHash != f.hash || e.State != "unknown" {
		t.Fatal("accepted replacement hash", e, err)
	}
	if _, err := f.s.db.Exec("DELETE FROM evm_transfer_intents; UPDATE evm_ledger SET state='failed',error_msg='timeout'"); err != nil {
		t.Fatal(err)
	}
	f.open(t)
	f.receipt = f.hash
	if _, err := f.send(t.Context()); err == nil || f.sends != 1 {
		t.Fatal("pre-upgrade unknown replayed")
	}
}

// Exit inside the synthetic provider before returning any acknowledgement.
// No defer, close, or application cleanup runs in the interrupted process.
func TestTransferProcessExit(t *testing.T) {
	f := newTransferFixture(t, false)
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestTransferProcessExit$")
	cmd.Env = append(os.Environ(), "FASED_SYNTHETIC_TRANSFER_CRASH_DIR="+f.cfg.DataDir)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 79 {
		t.Fatalf("child %v %s", err, out)
	}
	f.open(t)
	rows, err := f.s.ListEVMLedger(t.Context(), f.wallet.ID, 10)
	if err != nil || len(rows) != 1 || rows[0].State != "unknown" || len(rows[0].TxHash) != 66 {
		t.Fatalf("lost signed identity %v %v", rows, err)
	}
	f.receipt = rows[0].TxHash
	if _, err = f.send(t.Context()); err == nil || f.sends != 0 {
		t.Fatal("recovery dispatched a replacement")
	}
}

func TestTransferUnknownAfterDepletion(t *testing.T) {
	f := newTransferFixture(t, true)
	if _, err := f.send(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.receipt, f.depleted = f.hash, true
	if _, err := f.send(t.Context()); err == nil {
		t.Fatal("expected separate review")
	}
	rows, err := f.s.ListEVMLedger(t.Context(), f.wallet.ID, 10)
	if err != nil || len(rows) != 1 || rows[0].State != "confirmed" || f.sends != 1 {
		t.Fatal("insufficient remaining balance hid original receipt", rows, err)
	}
}
func TestTransferOrphanHeld(t *testing.T) {
	f := newTransferFixture(t, false)
	if _, err := f.send(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec("PRAGMA foreign_keys=OFF; DELETE FROM evm_ledger; PRAGMA foreign_keys=ON"); err != nil {
		t.Fatal(err)
	}
	f.open(t)
	if _, err := f.send(t.Context()); err == nil || f.sends != 1 {
		t.Fatal("lost receipt allowed a new nonce")
	}
	if ok, err := f.s.DeleteEVMWallet(t.Context(), f.wallet.ID); ok || err == nil {
		t.Fatal("orphaned evidence permitted removal")
	}
}

func TestTransferConcurrentWhileBroadcasting(t *testing.T) {
	f := newTransferFixture(t, false)
	entered, release := make(chan struct{}), make(chan struct{})
	f.onSend = func() error {
		if f.sends == 1 {
			close(entered)
			<-release
		}
		return nil
	}
	done := make(chan error, 2)
	send := func() { _, err := f.send(t.Context()); done <- err }
	go send()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("never reached broadcast: %v", err)
	}
	go send()
	removed, err := f.s.DeleteEVMWallet(t.Context(), f.wallet.ID)
	close(release)
	first, second := <-done, <-done
	if removed || err == nil || (first == nil) == (second == nil) || f.sends != 1 {
		t.Fatal("in-flight transfer not held", removed, err, first, second, f.sends)
	}
}

func TestTransferRestartStatus(t *testing.T) {
	f := newTransferFixture(t, false)
	ctx := t.Context()
	check := func(stage string, want bool) {
		t.Helper()
		sec, err := f.s.SecurityStatus(ctx)
		if err != nil || sec.PendingTransactions != want {
			t.Errorf("%s: pending=%t want %t err=%v", stage, sec.PendingTransactions, want, err)
		}
	}
	check("empty", false)
	f.onSend = func() error { check("reserved", true); return errors.New("lost acknowledgement") }
	if _, err := f.send(ctx); err == nil {
		t.Fatal("fixture lost reply accepted")
	}
	f.open(t)
	check("unknown after restart", true)
	change := func(sql string) {
		t.Helper()
		if _, err := f.s.db.ExecContext(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	change("UPDATE evm_ledger SET state='broadcast'")
	check("broadcast", true)
	change("UPDATE evm_ledger SET state='failed',error_msg='timeout'")
	check("legacy unknown", true)
	change("UPDATE evm_ledger SET error_msg='EVM transaction reverted on-chain'")
	check("reverted", false)
	change("UPDATE evm_ledger SET state='confirmed',error_msg=''")
	check("confirmed", false)
	change("UPDATE evm_transfer_intents SET chain_id=chain_id+1")
	check("missing matching ledger", true)
	change("DROP TABLE evm_transfer_intents")
	check("unreadable reservations", true)
}

func TestSignerStatusUnavailable(t *testing.T) {
	for _, table := range []string{"signer_meta", "owner_passkeys"} {
		t.Run(table, func(t *testing.T) {
			f := newTransferFixture(t, false)
			if _, err := f.s.db.Exec("DROP TABLE " + table); err != nil {
				t.Fatal(err)
			}
			if sec, err := f.s.SecurityStatus(t.Context()); err == nil {
				t.Errorf("unavailable %s read as healthy status, anchor valid=%t", table, sec.AuditAnchorValid)
			}
		})
	}
}
