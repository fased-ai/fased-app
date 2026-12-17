package wenmining

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math/bits"
	"slices"
	"strconv"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

type pageSignature struct {
	Signature, ConfirmationStatus string
	Slot                          uint64
	Err                           json.RawMessage
}
type pageProof struct {
	historicalBatch
	program, owner, runtime, roundKey, shardKey, pageKey, vault, mint, issuance, ata string
	closed                                                                           bool
	solMask, satMask, paidMask                                                       byte
	returned, awarded, paid                                                          uint64
}

// Look up the public page, never the wallet. Require a bounded, finalized
// history spanning the local commit through the actual page close. A missing
// transaction, mixed claim, or truncated response leaves the record pending.
func (h historicalBatch) finalizedPayout(ctx context.Context, b clusterBinding, pub string, rpc historyRPC) uint64 {
	p := pageProof{historicalBatch: h, program: b.ProgramID, owner: pub, mint: b.Mint}
	p.runtime, _ = onchain.WENMiningRuntimePDA(b.ProgramID, b.LedgerID)
	p.roundKey, _ = onchain.WENMiningRoundPDA(b.ProgramID, b.LedgerID, h.slot)
	p.shardKey, _ = onchain.WENMiningShardPDA(b.ProgramID, p.roundKey, h.shard)
	p.pageKey, _ = onchain.WENMiningShardPagePDA(b.ProgramID, p.roundKey, h.shard, h.page)
	p.vault, _ = onchain.WENMiningMinerBTCVaultPDA(b.ProgramID, b.LedgerID)
	p.issuance, _ = onchain.WENMiningIssuancePDA(b.ProgramID, b.LedgerID)
	p.ata, _ = onchain.WENMiningAssociatedTokenAddress(pub, b.Mint)
	if p.runtime == "" || p.roundKey == "" || p.shardKey == "" || p.pageKey == "" || p.vault == "" || p.issuance == "" || p.ata == "" {
		return 0
	}
	const limit = 20
	raw, err := rpc(ctx, b.Cluster, "getSignaturesForAddress", []any{p.pageKey, map[string]any{"limit": limit, "commitment": "finalized"}})
	var rows []pageSignature
	if err != nil || json.Unmarshal(raw, &rows) != nil || len(rows) > limit {
		return 0
	}
	seen := map[string]bool{}
	end := -1
	for i, s := range rows {
		if s.Signature == "" || seen[s.Signature] || s.Slot == 0 || i > 0 && s.Slot > rows[i-1].Slot || s.ConfirmationStatus != "finalized" || len(s.Err) == 0 {
			return 0
		}
		seen[s.Signature] = true
		if s.Signature == h.commit && string(s.Err) == "null" {
			end = i
			break
		}
	}
	if end < 4 {
		return 0
	}
	for _, s := range rows[:end] {
		if string(s.Err) != "null" {
			continue
		}
		raw, err = rpc(ctx, b.Cluster, "getTransaction", []any{s.Signature, map[string]any{"commitment": "finalized", "encoding": "json", "maxSupportedTransactionVersion": 0}})
		if err != nil || !p.consume(raw, s) {
			return 0
		}
	}
	if !p.closed || p.solMask != h.mask || p.returned != h.principal || p.awarded != h.sat || p.satMask != p.paidMask || p.paid == 0 || p.paid > h.budget || h.sole && p.paid != h.budget {
		return 0
	}
	return p.paid
}

type historicalToken struct {
	AccountIndex  int
	Owner, Mint   string
	UITokenAmount struct{ Amount string }
}
type pageTransaction struct {
	Slot        uint64
	Transaction struct {
		Signatures []string
		Message    struct {
			AccountKeys  []string
			Instructions []struct {
				ProgramIDIndex int
				Accounts       []int
				Data           string
			}
		}
	}
	Meta struct {
		Err                                 json.RawMessage
		Fee                                 uint64
		PreBalances, PostBalances           []uint64
		PreTokenBalances, PostTokenBalances []historicalToken
		LoadedAddresses                     struct{ Writable, Readonly []string }
	}
}

type pageInstruction struct {
	data     []byte
	accounts []string
}

func (p *pageProof) consume(raw json.RawMessage, s pageSignature) bool {
	var tx pageTransaction
	if json.Unmarshal(raw, &tx) != nil || tx.Slot != s.Slot || string(tx.Meta.Err) != "null" || len(tx.Transaction.Signatures) != 1 || tx.Transaction.Signatures[0] != s.Signature {
		return false
	}
	m := tx.Meta
	msg := tx.Transaction.Message
	keys := append(append(msg.AccountKeys, m.LoadedAddresses.Writable...), m.LoadedAddresses.Readonly...)
	if len(keys) != len(m.PreBalances) || len(keys) != len(m.PostBalances) {
		return false
	}
	seen := map[string]bool{}
	for _, k := range keys {
		if k == "" || seen[k] {
			return false
		}
		seen[k] = true
	}
	var instructions []pageInstruction
	createATA := false
	for _, ix := range msg.Instructions {
		if ix.ProgramIDIndex < 0 || ix.ProgramIDIndex >= len(keys) {
			return false
		}
		switch keys[ix.ProgramIDIndex] {
		case custody.SolanaComputeBudget:
			continue
		case custody.SolanaATAProgram:
			if createATA || len(instructions) != 0 || ix.Data != "2" {
				return false
			}
			createATA = true
			continue
		case p.program:
			if len(ix.Data) > 1024 {
				return false
			}
			var accounts []string
			data, err := onchain.DecodeBase58(ix.Data)
			if err != nil {
				return false
			}
			for _, i := range ix.Accounts {
				if i < 0 || i >= len(keys) {
					return false
				}
				accounts = append(accounts, keys[i])
			}
			instructions = append(instructions, pageInstruction{data, accounts})
		default:
			return false
		}
	}
	if len(instructions) == 0 || len(instructions[0].data) < 19 {
		return false
	}
	data, accounts := instructions[0].data, instructions[0].accounts
	tag := data[5]
	if tag == onchain.WENMiningTagScanPagesBatch || tag == onchain.WENMiningTagAllocatePagesBatch || tag == onchain.WENMiningTagClaimShardSolBatch {
		return !createATA && p.consumePages(&tx, keys, instructions, tag)
	}
	if len(instructions) != 1 || string(data[:5]) != "LV1X\x01" || binary.LittleEndian.Uint64(data[6:]) != p.slot || data[14] != p.shard || binary.LittleEndian.Uint32(data[15:]) != p.page {
		return false
	}
	if createATA && tag != onchain.WENMiningTagClaimSatBatch && tag != onchain.WENMiningTagClaimShardSat {
		return false
	}
	switch tag {
	case onchain.WENMiningTagCloseShardPage:
		i := slices.Index(keys, p.pageKey)
		if p.closed || len(data) != 19 || len(accounts) != 5 || !slices.Equal(accounts[:4], []string{p.runtime, p.roundKey, p.shardKey, p.pageKey}) || i < 0 || m.PreBalances[i] == 0 || m.PostBalances[i] != 0 {
			return false
		}
		p.closed = true
		return true
	case onchain.WENMiningTagRevealPageBatch:
		return slices.Contains(accounts, p.pageKey)
	}
	if !p.closed || len(data) != 20 || len(accounts) < 4 || !slices.Equal(accounts[:3], []string{p.runtime, p.roundKey, p.pageKey}) {
		return false
	}
	mask := data[19]
	if tag == onchain.WENMiningTagClaimShardSat || tag == onchain.WENMiningTagClaimShardBtc {
		mask = 1 << mask
	}
	if mask == 0 || mask&^p.mask != 0 {
		return false
	}
	switch tag {
	case onchain.WENMiningTagClaimShardBtc, onchain.WENMiningTagClaimBtcBatch:
		if p.paidMask&mask != 0 || !slices.Equal(accounts[3:], []string{p.vault, p.owner, custody.SolanaTokenProgram}) {
			return false
		}
		credit := tx.roundCredit(keys, p.roundKey, p.owner, map[string]bool{p.owner: true})
		if credit == 0 || credit > p.budget-p.paid {
			return false
		}
		p.paid += credit
		p.paidMask |= mask
	case onchain.WENMiningTagClaimShardSat, onchain.WENMiningTagClaimSatBatch:
		if p.satMask&mask != 0 || !slices.Equal(accounts[3:], []string{p.mint, p.issuance, p.ata, custody.SolanaTokenProgram}) {
			return false
		}
		idx := slices.Index(keys, p.ata)
		amount := func(rows []historicalToken) (uint64, bool) {
			if len(rows) != 1 || rows[0].AccountIndex != idx || rows[0].Owner != p.owner || rows[0].Mint != p.mint {
				return 0, false
			}
			n, err := strconv.ParseUint(rows[0].UITokenAmount.Amount, 10, 64)
			return n, err == nil
		}
		before, ok := amount(m.PreTokenBalances)
		if !ok && !(len(m.PreTokenBalances) == 0 && createATA && m.PreBalances[idx] == 0) {
			return false
		}
		after, ok := amount(m.PostTokenBalances)
		if !ok || after <= before || after-before > p.sat-p.awarded {
			return false
		}
		p.awarded += after - before
		p.satMask |= mask
	default:
		return false
	}
	return true
}

// A public keeper can batch several shards in one transaction. Only
// homogeneous operations on distinct, derived pages of this round qualify.
// Principal must have one distinct recipient per page, and only the local
// page contributes to this receipt. Never apportion the total by stake.
func (p *pageProof) consumePages(tx *pageTransaction, keys []string, ixs []pageInstruction, tag byte) bool {
	principal := tag == onchain.WENMiningTagClaimShardSolBatch
	pages, recipients := map[string]bool{}, map[string]bool{}
	var localMask byte
	for _, ix := range ixs {
		data, ac := ix.data, ix.accounts
		if len(data) != 20 || string(data[:5]) != "LV1X\x01" || data[5] != tag || binary.LittleEndian.Uint64(data[6:]) != p.slot || len(ac) < 4 || ac[0] != p.runtime || ac[1] != p.roundKey {
			return false
		}
		shardID, pageID, mask := data[14], binary.LittleEndian.Uint32(data[15:]), data[19]
		page, err := onchain.WENMiningShardPagePDA(p.program, p.roundKey, shardID, pageID)
		if err != nil || pages[page] || mask == 0 {
			return false
		}
		pages[page] = true
		if !principal {
			shard, err := onchain.WENMiningShardPDA(p.program, p.roundKey, shardID)
			if err != nil || len(ac) != 4 || mask != 1 || ac[2] != shard || ac[3] != page {
				return false
			}
			continue
		}
		dest := ac[3]
		if ac[2] != page || len(ac) != 3+bits.OnesCount8(mask) || recipients[dest] || dest == p.roundKey || (page == p.pageKey) != (dest == p.owner) {
			return false
		}
		for _, k := range ac[3:] {
			if k != dest {
				return false
			}
		}
		recipients[dest] = true
		if page == p.pageKey {
			localMask = mask
		}
	}
	if !pages[p.pageKey] {
		return false
	}
	if !principal {
		for i, pre := range tx.Meta.PreBalances {
			if i == 0 {
				if pre < tx.Meta.Fee {
					return false
				}
				pre -= tx.Meta.Fee
			}
			if pre != tx.Meta.PostBalances[i] {
				return false
			}
		}
		return true
	}
	if !p.closed || localMask&^p.mask != 0 || p.solMask&localMask != 0 {
		return false
	}
	credit := tx.roundCredit(keys, p.roundKey, p.owner, recipients)
	if credit == 0 || credit > p.principal-p.returned {
		return false
	}
	p.returned += credit
	p.solMask |= localMask
	return true
}

// The fee payer may be an external keeper. Require exactly one round debit,
// no unlisted balance changes and a positive credit to each named recipient.
func (tx *pageTransaction) roundCredit(keys []string, round, owner string, recipients map[string]bool) uint64 {
	var debit, total, credit uint64
	for i, k := range keys {
		pre, post := tx.Meta.PreBalances[i], tx.Meta.PostBalances[i]
		if i == 0 {
			if pre < tx.Meta.Fee {
				return 0
			}
			pre -= tx.Meta.Fee
		}
		switch {
		case k == round:
			if pre <= post {
				return 0
			}
			debit = pre - post
		case recipients[k]:
			if post <= pre || post-pre > ^uint64(0)-total {
				return 0
			}
			total += post - pre
			if k == owner {
				credit = post - pre
			}
		default:
			if pre != post {
				return 0
			}
		}
	}
	if total != debit {
		return 0
	}
	return credit
}
