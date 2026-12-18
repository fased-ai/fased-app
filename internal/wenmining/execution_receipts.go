package wenmining

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math/big"
	"slices"
	"strconv"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/qa8"
)

// A signature can cover five legs. Keep its costs independent of the
// principal archive, including failed transactions with no position.
type ExecutionReceipt struct {
	// Commit accounts are retained for the keeper to verify externally paid
	// rent refunds. A missing account alone is never a payment receipt.
	RentAccounts map[string]string `json:"rentAccounts,omitempty"`
	RefundProofs map[string]string `json:"refundProofs,omitempty"`
	WalletID     string            `json:"walletId"`
	Cluster      string            `json:"cluster"`
	RoundSlot    uint64            `json:"roundSlot"`
	Signature    string            `json:"signature"`
	Kind         string            `json:"kind"`
	Status       string            `json:"status"`
	Slot         uint64            `json:"slot,omitempty"`
	Fee          uint64            `json:"feeLamports,string"`
	Deposit      uint64            `json:"rentDepositedLamports,string"`
	Refund       uint64            `json:"rentRefundedLamports,string"`
	Committed    uint64            `json:"committedLamports,string"`
	SatDelta     string            `json:"satDeltaAtoms,omitempty"`
	BtcDelta     string            `json:"btcDeltaAtoms,omitempty"`
}

var executionTags = map[string][]byte{
	"commit":         {onchain.WENMiningTagCommit, onchain.WENMiningTagCommitToShard},
	"reveal":         {onchain.WENMiningTagRevealBatch, onchain.WENMiningTagRevealPageBatch},
	"claim_sol":      {onchain.WENMiningTagClaimSolBatch, onchain.WENMiningTagClaimShardSolBatch},
	"claim_sat":      {onchain.WENMiningTagClaimSat, onchain.WENMiningTagClaimShardSat, onchain.WENMiningTagClaimSatBatch},
	"claim_btc":      {onchain.WENMiningTagClaimBtc, onchain.WENMiningTagClaimShardBtc, onchain.WENMiningTagClaimBtcBatch},
	"close_nonce":    {onchain.WENMiningTagCloseNonce},
	"reclaim_rent":   {onchain.WENMiningTagClosePage, onchain.WENMiningTagCloseShardPage, onchain.WENMiningTagCloseShard, onchain.WENMiningTagCloseRound},
	"stake":          {onchain.WENMiningTagStake},
	"unstake":        {onchain.WENMiningTagUnstake},
	"activate_stake": {onchain.WENMiningTagActivateStake},
	"claim_staking":  {onchain.WENMiningTagClaimStakingReward},
}

// Use only the finalized payer's transaction, bound WEN program, instruction
// family and deployment PDA. A group payout signed by a remote keeper never
// incurs a local network fee. Its principal is proven by the page verifier.
func proveExecution(raw json.RawMessage, b clusterBinding, pub string, r ExecutionReceipt) (ExecutionReceipt, bool) {
	var tx pageTransaction
	if json.Unmarshal(raw, &tx) != nil || tx.Slot == 0 || len(tx.Transaction.Signatures) != 1 || tx.Transaction.Signatures[0] != r.Signature || r.Cluster != b.Cluster {
		return r, false
	}
	m, msg := tx.Meta, tx.Transaction.Message
	keys := append(append(msg.AccountKeys, m.LoadedAddresses.Writable...), m.LoadedAddresses.Readonly...)
	if len(keys) == 0 || keys[0] != pub || len(m.PreBalances) != len(keys) || len(m.PostBalances) != len(keys) || m.Fee == 0 || len(m.Err) == 0 {
		return r, false
	}
	failed := string(m.Err) != "null"
	if failed && r.Status != "failed" || !failed && r.Status != "confirmed" {
		return r, false
	}
	seen := map[string]bool{}
	for _, key := range keys {
		if key == "" || seen[key] {
			return r, false
		}
		seen[key] = true
	}
	round, _ := onchain.WENMiningRoundPDA(b.ProgramID, b.LedgerID, r.RoundSlot)
	runtime, _ := onchain.WENMiningRuntimePDA(b.ProgramID, b.LedgerID)
	staking, _ := onchain.WENMiningStakingStatePDA(b.ProgramID, b.LedgerID)
	pos, _ := onchain.WENMiningStakePositionPDA(b.ProgramID, b.LedgerID, pub)
	rent := map[string]bool{}
	var matched bool
	var stakeAmount uint64
	shardPrincipal := map[string]uint64{}
	for _, ix := range msg.Instructions {
		if ix.ProgramIDIndex < 0 || ix.ProgramIDIndex >= len(keys) {
			return r, false
		}
		switch keys[ix.ProgramIDIndex] {
		case custody.SolanaComputeBudget:
			continue
		case custody.SolanaATAProgram:
			continue
		case b.ProgramID:
		default:
			return r, false
		}
		if len(ix.Data) > 2048 {
			return r, false
		}
		data, err := onchain.DecodeBase58(ix.Data)
		if err != nil || len(data) < 6 || string(data[:5]) != "LV1X\x01" {
			return r, false
		}
		wide := qa8.Enabled && r.Kind == "commit" && data[5] == onchain.WENMiningWideCandidateTag && receiptProgram(b)
		if !wide && !slices.Contains(executionTags[r.Kind], data[5]) {
			return r, false
		}
		var accounts []string
		for _, i := range ix.Accounts {
			if i < 0 || i >= len(keys) {
				return r, false
			}
			accounts = append(accounts, keys[i])
		}
		if runtime == "" || !slices.Contains(accounts, runtime) {
			return r, false
		}
		if r.RoundSlot > 0 {
			if len(data) < 14 || binary.LittleEndian.Uint64(data[6:]) != r.RoundSlot || !slices.Contains(accounts, round) {
				return r, false
			}
		} else if !slices.Contains(accounts, staking) || !slices.Contains(accounts, pos) {
			return r, false
		}
		if wide {
			if matched || !verifyWideCommitAccounts(data, accounts, b.ProgramID, pub, runtime, round, &r, rent, shardPrincipal) {
				return r, false
			}
			matched = true
			if failed {
				r.Committed = 0
			}
			continue
		}
		if qa8.Enabled && r.Kind == "commit" {
			return r, false
		}
		matched = true
		if failed {
			continue
		}
		switch r.Kind {
		case "commit":
			off := 14
			if data[5] == onchain.WENMiningTagCommitToShard {
				off++
			}
			if len(data) != off+48 || !slices.Contains(accounts, pub) {
				return r, false
			}
			amount, nonce := binary.LittleEndian.Uint64(data[off:]), binary.LittleEndian.Uint64(data[off+8:])
			if amount == 0 || amount > ^uint64(0)-r.Committed {
				return r, false
			}
			r.Committed += amount
			if off == 15 {
				shard, _ := onchain.WENMiningShardPDA(b.ProgramID, round, data[14])
				if len(accounts) != 8 || accounts[2] != shard {
					return r, false
				}
				shardPrincipal[shard] += amount
				rent[shard] = true
			}
			nk, _ := onchain.WENMiningNoncePDA(b.ProgramID, round, pub, nonce/64)
			if !slices.Contains(accounts, nk) {
				return r, false
			}
			rent[nk] = true
			// Page follows round or shard in the validated commit layout.
			idx := off - 12
			if len(accounts) <= idx+3 || accounts[idx+1] != nk || accounts[idx+2] != pub || accounts[idx+3] != pub {
				return r, false
			}
			rent[accounts[idx]] = true
		case "stake", "unstake":
			if len(data) != 14 || stakeAmount != 0 {
				return r, false
			}
			stakeAmount = binary.LittleEndian.Uint64(data[6:])
			if stakeAmount == 0 {
				return r, false
			}
			if r.Kind == "stake" {
				rent[pos] = true
			}
		case "close_nonce":
			if len(data) != 54 || len(accounts) != 4 || accounts[3] != pub || onchain.Base58(data[14:46]) != pub {
				return r, false
			}
			nk, _ := onchain.WENMiningNoncePDA(b.ProgramID, round, pub, binary.LittleEndian.Uint64(data[46:]))
			if !slices.Contains(accounts, nk) {
				return r, false
			}
			rent[nk] = true
		case "reclaim_rent":
			if len(accounts) < 3 || accounts[len(accounts)-1] != pub {
				return r, false
			}
			rent[accounts[len(accounts)-2]] = true
		}
	}
	if !matched {
		return r, false
	}
	r.Fee, r.Slot = m.Fee, tx.Slot
	sat, btc := new(big.Int), new(big.Int)
	tokenSides := map[int]int{}
	for side, balances := range [][]historicalToken{m.PreTokenBalances, m.PostTokenBalances} {
		used := map[int]bool{}
		for _, token := range balances {
			if token.Owner != pub || token.Mint != b.Mint && token.Mint != b.BTCMint {
				continue
			}
			i := token.AccountIndex
			if i <= 0 || i >= len(keys) || used[i] {
				return r, false
			}
			used[i] = true
			tokenSides[i] |= 1 << side
			ata, _ := onchain.WENMiningAssociatedTokenAddress(pub, token.Mint)
			if keys[i] != ata {
				return r, false
			}
			rent[ata] = true
			v, err := strconv.ParseUint(token.UITokenAmount.Amount, 10, 64)
			if err != nil {
				return r, false
			}
			delta := new(big.Int).SetUint64(v)
			if side == 0 {
				delta.Neg(delta)
			}
			if token.Mint == b.Mint {
				sat.Add(sat, delta)
			} else {
				btc.Add(btc, delta)
			}
		}
	}
	for i, sides := range tokenSides {
		// A missing balance is zero only on a proven creation or close.
		if sides&1 == 0 && m.PreBalances[i] != 0 || sides&2 == 0 && m.PostBalances[i] != 0 {
			return r, false
		}
	}
	if !failed {
		if sat.Sign() != 0 && r.Kind != "claim_sat" && r.Kind != "stake" && r.Kind != "unstake" || btc.Sign() != 0 && r.Kind != "claim_staking" && r.Kind != "claim_btc" {
			return r, false
		}
		switch r.Kind {
		case "stake", "unstake":
			if new(big.Int).Abs(sat).Cmp(new(big.Int).SetUint64(stakeAmount)) != 0 || r.Kind == "stake" && sat.Sign() >= 0 || r.Kind == "unstake" && sat.Sign() <= 0 {
				return r, false
			}
		case "claim_sat":
			if sat.Sign() <= 0 {
				return r, false
			}
		case "claim_staking":
			if btc.Sign() <= 0 {
				return r, false
			}
		}
	}
	r.SatDelta, r.BtcDelta = sat.String(), btc.String()
	for i, k := range keys {
		if !rent[k] || failed {
			continue
		}
		pre, post := m.PreBalances[i], m.PostBalances[i]
		if pre == 0 && post > 0 {
			// A new shard holds both the committed SOL and rent.
			if post < shardPrincipal[k] {
				return r, false
			}
			post -= shardPrincipal[k]
			if post > ^uint64(0)-r.Deposit {
				return r, false
			}
			r.Deposit += post
			if r.Kind == "commit" && post > 0 {
				if r.RentAccounts == nil {
					r.RentAccounts = map[string]string{}
				}
				r.RentAccounts[k] = strconv.FormatUint(post, 10)
			}
		}
		if post == 0 && pre > 0 && (r.Kind == "close_nonce" || r.Kind == "reclaim_rent") {
			if pre > ^uint64(0)-r.Refund {
				return r, false
			}
			r.Refund += pre
			if r.RefundProofs == nil {
				r.RefundProofs = map[string]string{}
			}
			r.RefundProofs[k] = r.Signature
		}
	}
	// A failed instruction cannot transfer principal, rent or token credits.
	// Confirmed claims can also return SOL, independently of transaction costs.
	paid := new(big.Int).Sub(new(big.Int).SetUint64(m.PreBalances[0]), new(big.Int).SetUint64(m.PostBalances[0]))
	for _, n := range []uint64{r.Fee, r.Deposit, r.Committed} {
		paid.Sub(paid, new(big.Int).SetUint64(n))
	}
	paid.Add(paid, new(big.Int).SetUint64(r.Refund))
	if !failed && r.Kind == "claim_btc" && btc.Sign() <= 0 && paid.Sign() >= 0 {
		return r, false
	}
	if failed && (sat.Sign() != 0 || btc.Sign() != 0) || paid.Sign() != 0 && (failed || r.Kind != "claim_sol" && r.Kind != "claim_btc" || paid.Sign() > 0) {
		return r, false
	}
	return r, true
}

// Display newest first, but reconcile older outstanding rounds first. A missing
// proof must stay visible rather than contributing an estimated or zero fee.
func (e *Engine) executionRows(ctx context.Context, b clusterBinding, w historyWallet, now int64, limit int, before uint64) []ExecutionReceipt {
	if e.db == nil || w.id == "" || w.pub == "" || !b.Enabled {
		return nil
	}
	query := `SELECT m.tx_signature,min(m.round_slot),min(m.kind),min(m.status),x.payload_json
 FROM mining_entries m LEFT JOIN mining_execution_receipts x ON x.cluster=m.cluster
 AND x.program_id=? AND x.ledger_id=? AND x.wallet_id=m.wallet_id AND x.wallet_pubkey=? AND x.signature=m.tx_signature
 WHERE m.wallet_id=? AND m.cluster=? AND m.tx_signature<>''`
	if now != 0 {
		query += ` AND x.payload_json IS NULL AND length(m.tx_signature) BETWEEN 64 AND 88 AND coalesce(x.retry_after,0)<=? AND m.status IN ('confirmed','failed')`
	}
	query += ` GROUP BY m.tx_signature HAVING min(m.round_slot)=max(m.round_slot) AND min(m.kind)=max(m.kind) AND min(m.status)=max(m.status)`
	args := []any{b.ProgramID, b.LedgerID, w.pub, w.id, b.Cluster}
	if now != 0 {
		args = append(args, now)
		// Filter after grouping so inconsistent round bindings still fail closed.
		if before != 0 {
			query += " AND max(m.round_slot)<?"
			args = append(args, before)
		}
		query += " ORDER BY min(m.round_slot),max(m.created_at),m.tx_signature"
	} else {
		query += " ORDER BY max(m.created_at) DESC,m.tx_signature"
	}
	query += " LIMIT ?"
	rows, err := e.db.QueryContext(ctx, query, append(args, limit)...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []ExecutionReceipt
	for rows.Next() {
		var data []byte
		r := ExecutionReceipt{WalletID: w.id, Cluster: b.Cluster}
		if rows.Scan(&r.Signature, &r.RoundSlot, &r.Kind, &r.Status, &data) != nil {
			return nil
		}
		var proof ExecutionReceipt
		if json.Unmarshal(data, &proof) == nil && proof.Signature == r.Signature && proof.WalletID == w.id && proof.Cluster == b.Cluster && proof.RoundSlot == r.RoundSlot && proof.Status == r.Status && proof.Kind == r.Kind {
			r = proof
		}
		out = append(out, r)
	}
	if rows.Err() != nil {
		return nil
	}
	return out
}

func (e *Engine) executionReceipts(ctx context.Context, b clusterBinding, w historyWallet) []ExecutionReceipt {
	return e.executionRows(ctx, b, w, 0, 500, 0)
}

func (e *Engine) recoverExecutionReceipts(ctx context.Context, b clusterBinding, w historyWallet, now int64, limit int, rpc historyRPC) int {
	return e.saveExecutionReceipts(ctx, b, w, now, e.executionRows(ctx, b, w, now, limit, 0), rpc)
}

func (e *Engine) saveExecutionReceipts(ctx context.Context, b clusterBinding, w historyWallet, now int64, rows []ExecutionReceipt, rpc historyRPC) int {
	calls := 0
	for _, r := range rows {
		if ctx.Err() != nil || e.IsMiningStopping() {
			break
		}
		sig, err := onchain.DecodeBase58(r.Signature)
		valid := err == nil && len(sig) == 64 && len(executionTags[r.Kind]) != 0
		// Reserve the retry window before RPC. Parallel sweeps cannot duplicate
		// the request, and unavailable history cannot monopolize the next sweep.
		key := []any{b.Cluster, b.ProgramID, b.LedgerID, w.id, w.pub, r.Signature}
		res, err := e.db.ExecContext(ctx, `INSERT INTO mining_execution_receipts(cluster,program_id,ledger_id,wallet_id,wallet_pubkey,signature,retry_after)
 VALUES(?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET retry_after=excluded.retry_after WHERE payload_json IS NULL AND retry_after<=?`, append(key, now+900, now)...)
		if err != nil {
			continue
		}
		if count, _ := res.RowsAffected(); count != 1 {
			continue
		}
		if !valid {
			continue
		}
		calls++
		raw, err := rpc(ctx, b.Cluster, "getTransaction", []any{r.Signature, map[string]any{"encoding": "json", "commitment": "finalized", "maxSupportedTransactionVersion": 0}})
		if err != nil {
			continue
		}
		proof, ok := proveExecution(raw, b, w.pub, r)
		if !ok {
			continue
		}
		data, err := json.Marshal(proof)
		if err != nil {
			continue
		}
		saved, err := e.db.ExecContext(ctx, `UPDATE mining_execution_receipts SET payload_json=?,retry_after=0 WHERE cluster=? AND program_id=? AND ledger_id=? AND wallet_id=? AND wallet_pubkey=? AND signature=? AND payload_json IS NULL`, append([]any{string(data)}, key...)...)
		if err == nil {
			if n, _ := saved.RowsAffected(); n == 1 {
				e.publish(MiningEvent{Event: "receipt.updated", Cluster: b.Cluster, RoundSlot: r.RoundSlot})
			}
		}
	}
	return calls
}

// Validate every account in the isolated five-leg format. The caller checks
// the finalized payer delta against principal, actual rent changes and fees.
func verifyWideCommitAccounts(data []byte, a []string, program, pub, runtime, round string, r *ExecutionReceipt, rent map[string]bool, principal map[string]uint64) bool {
	if !qa8.Enabled || program != qa8.Program || len(data) != 18+5*48 || data[14] != 0 || data[16] != 0 || data[17] != 0 {
		return false
	}
	base := int(data[15])
	pages := min(onchain.WENMiningWidePageWindow, onchain.WENMiningMaxPagesPerShard-base)
	if pages < 1 || len(a) != 12+pages || a[0] != runtime || a[1] != round || a[3] != pub || a[4] != pub || a[5] != pub || a[6] != onchain.System {
		return false
	}
	shard, err := onchain.WENMiningShardPDA(program, round, 0)
	if err != nil || a[2] != shard {
		return false
	}
	seen := make(map[uint64]bool, 5)
	for i := range 5 {
		leg := data[18+i*48:]
		amount, nonce := binary.LittleEndian.Uint64(leg), binary.LittleEndian.Uint64(leg[8:])
		if seen[nonce] || amount < onchain.WENMiningMinCommitLamports || amount > ^uint64(0)-r.Committed {
			return false
		}
		nk, err := onchain.WENMiningNoncePDA(program, round, pub, nonce/64)
		if err != nil || nk != a[7+i] {
			return false
		}
		r.Committed += amount
		seen[nonce] = true
		rent[nk] = true
	}
	for i := range pages {
		page, err := onchain.WENMiningShardPagePDA(program, round, 0, uint32(base+i))
		if err != nil || page != a[12+i] {
			return false
		}
		rent[page] = true
	}
	rent[shard] = true
	principal[shard] = r.Committed
	return true
}
