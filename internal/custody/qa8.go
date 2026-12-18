package custody

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/qa8"
)

// The launcher mounts one public genesis pin read-only in both processes.
// A missing pin must never match an empty RPC response.
var privateGenesis = sync.OnceValue(func() string {
	raw, err := os.ReadFile("/qa8/genesis")
	if err != nil {
		return ""
	}
	g := string(raw)
	b, e := onchain.DecodeBase58(g)
	if e != nil || len(b) != 32 || onchain.Base58(b) != g || g == SolanaDevnetGenesis || g == SolanaTestnetGenesis || g == SolanaMainnetGenesis {
		return ""
	}
	return g
})

func matchedDevnet(genesis string) bool {
	if qa8.Enabled {
		return genesis != "" && genesis == privateGenesis()
	}
	return genesis == SolanaDevnetGenesis
}

func qaOperation(op string) bool {
	switch op {
	case MiningOpCommit, MiningOpReveal, MiningOpClaim, MiningOpClaimSat, MiningOpClaimSatBatch, MiningOpClaimBtc, MiningOpClaimBtcBatch, MiningOpCloseNonce:
		return true
	}
	return false
}

type qaAccount struct {
	Owner      string
	Executable bool
	Data       []string
}

func (a *qaAccount) unpack(owner string, executable bool) ([]byte, error) {
	if a == nil || a.Owner != owner || a.Executable != executable || len(a.Data) != 2 || a.Data[1] != "base64" {
		return nil, errors.New("QA8 account binding mismatch")
	}
	return base64.StdEncoding.Strict().DecodeString(a.Data[0])
}

// VerifyQA8 reads one finalized bank. The private validator loads a
// non-upgradeable program, or a genesis-deployed immutable ProgramData pair.
// Never replace a failed read with cached state or a public RPC.
func VerifyQA8(ctx context.Context, transport http.RoundTripper, slot uint64) error {
	if !qa8.Enabled || privateGenesis() == "" {
		return errors.New("private QA8 genesis required")
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var genesis string
	if _, err := rpcJSONCall(ctx, transport, qa8.RPC, "getGenesisHash", []any{}, &genesis); err != nil {
		return err
	}
	if !matchedDevnet(genesis) {
		return errors.New("QA8 genesis mismatch")
	}
	pd, err := onchain.BPFLoaderProgramDataPDA(qa8.Program)
	if err != nil {
		return err
	}
	rt, err := onchain.WENMiningRuntimePDA(qa8.Program, qa8.Ledger)
	if err != nil {
		return err
	}
	round, err := onchain.WENMiningRoundPDA(qa8.Program, qa8.Ledger, slot)
	if err != nil {
		return err
	}
	var reply struct {
		Context struct{ Slot uint64 }
		Value   []*qaAccount
	}
	keys := []string{qa8.Program, pd, rt, round}
	if _, err := rpcJSONCall(ctx, transport, qa8.RPC, "getMultipleAccounts", []any{keys, map[string]string{"encoding": "base64", "commitment": "finalized"}}, &reply); err != nil {
		return err
	}
	if reply.Context.Slot == 0 || len(reply.Value) != len(keys) {
		return errors.New("QA8 incomplete finalized bank")
	}
	return verifyQA8Bank(reply.Value, slot)
}

func verifyQA8Bank(accounts []*qaAccount, slot uint64) error {
	if len(accounts) != 4 || accounts[0] == nil {
		return errors.New("QA8 program missing")
	}
	if accounts[0].Owner == onchain.BPFLoaderUpgradeableID {
		p, e := accounts[0].unpack(onchain.BPFLoaderUpgradeableID, true)
		if e != nil {
			return e
		}
		d, e := accounts[1].unpack(onchain.BPFLoaderUpgradeableID, false)
		if e != nil {
			return e
		}
		owner, _ := onchain.Key(onchain.BPFLoaderUpgradeableID)
		deploy, authority, e := onchain.VerifyBPFLoaderProgramDataPrefix(qa8.Program, owner, p, owner, d, qa8.Size, qa8.Digest, nil, true)
		if e != nil || deploy != 0 || authority != "" {
			return errors.New("QA8 program must be immutable, pinned and genesis-deployed")
		}
	} else {
		b, e := accounts[0].unpack("BPFLoader2111111111111111111111111111111111", true)
		if e != nil || len(b) != qa8.Size || fmt.Sprintf("%x", sha256.Sum256(b)) != qa8.Digest {
			return errors.New("QA8 executable mismatch")
		}
	}
	data, e := accounts[2].unpack(qa8.Program, false)
	if e != nil {
		return e
	}
	rt, e := onchain.DecodeWENMiningRuntime(data)
	if e != nil || rt.Ledger != qa8.Ledger || rt.Mint != qa8.Mint || rt.BTCMint != qa8.BTCMint || rt.Paused || rt.Epoch <= 0 || rt.Epoch%600 != 0 {
		return errors.New("QA8 runtime inactive or invalid")
	}
	data, e = accounts[3].unpack(qa8.Program, false)
	if e != nil {
		return e
	}
	round, e := onchain.DecodeWENMiningRound(data)
	if e != nil || round.Slot != slot || round.Ledger != qa8.Ledger || round.ShardCount != 8 {
		return errors.New("QA8 requires an existing eight-shard round")
	}
	return nil
}

// Check a copy of the reviewed round outside the signer mutex. The execution
// path below re-reads the same immutable review and enforces all normal caps.
func (s *Service) checkQA8Execution(ctx context.Context, wallet, id string) error {
	s.mu.Lock()
	var raw string
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return ErrPolicyDenied
	}
	err := s.db.QueryRowContext(ctx, "SELECT payload_json FROM reviews WHERE id=? AND wallet_id=?", id, wallet).Scan(&raw)
	s.mu.Unlock()
	var rev WalletReview
	if err != nil || json.Unmarshal([]byte(raw), &rev) != nil || !qaOperation(rev.Operation) || rev.MiningCluster != "devnet" || !matchedDevnet(rev.GenesisHash) {
		return ErrPolicyDenied
	}
	return VerifyQA8(ctx, s.cfg.RPCTransport, rev.MiningRoundSlot)
}
