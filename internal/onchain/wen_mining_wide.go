package onchain

import (
	"encoding/binary"
	"errors"
)

// WENMiningWidePageWindow is the maximum contiguous set signed in the private wire.
const WENMiningWidePageWindow = 8
const WENMiningWideCandidateTag = 56

// BuildWENMiningWideCandidate is a separate wire format for isolated QA.
// Never selected by the live compiler. The owner signs exactly five amounts,
// nonces and commitments, one shard and a contiguous window of PDAs.
func BuildWENMiningWideCandidate(p WENMiningCommitBatchParams) ([]byte, error) {
	if len(p.Legs) != 5 || p.PrependOpenRound || p.ShardID >= WENMiningMaxShards || p.Owner == [32]byte{} {
		return nil, errors.New("invalid Wide scope")
	}
	base := p.Legs[0].EntryIndex / WENMiningPageEntries
	if p.Legs[0].EntryIndex > WENMiningMaxPagesPerShard*WENMiningPageEntries-5 {
		return nil, errors.New("Wide shard capacity exceeded")
	}
	prog, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rt, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rk, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	sk, err := WENMiningShardPDA(p.ProgramID, rk, p.ShardID)
	if err != nil {
		return nil, err
	}
	var specs []legacyAccountSpec
	add := func(k [32]byte, s, w bool) int {
		for i, v := range specs {
			if v.key == k {
				return i
			}
		}
		specs = append(specs, legacyAccountSpec{key: k, isSigner: s, isWritable: w})
		return len(specs) - 1
	}
	owner := add(p.Owner, true, true)
	var ixs []legacyIxSpec
	cu := p.ComputeCU
	if cu == 0 {
		cu = 200000
	}
	appendComputeBudgetIxs(&ixs, add, cu, p.MicroLam)
	key := func(a string, w bool) int { k, _ := mustKey32(a); return add(k, false, w) }
	keys := []int{key(rt, false), key(rk, false), key(sk, true), owner, owner, owner, key(System, false)}
	add(prog, false, false)
	data := make([]byte, 18+5*48)
	copy(data, wenMiningIxPrefix(WENMiningWideCandidateTag, 0))
	data[5] = WENMiningWideCandidateTag
	binary.LittleEndian.PutUint64(data[6:], p.Slot)
	data[14] = p.ShardID
	data[15] = byte(base)
	seen := map[uint64]bool{}
	for i, l := range p.Legs {
		if l.EntryIndex != p.Legs[0].EntryIndex+uint32(i) || l.Amount < WENMiningMinCommitLamports || seen[l.Nonce] {
			return nil, errors.New("invalid Wide leg")
		}
		seen[l.Nonce] = true
		a, err := WENMiningNoncePDA(p.ProgramID, rk, Base58(p.Owner[:]), l.Nonce/64)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key(a, true))
		b := data[18+i*48:]
		binary.LittleEndian.PutUint64(b, l.Amount)
		binary.LittleEndian.PutUint64(b[8:], l.Nonce)
		copy(b[16:], l.Commitment[:])
	}
	for j := base; j < base+WENMiningWidePageWindow && j < WENMiningMaxPagesPerShard; j++ {
		a, err := WENMiningShardPagePDA(p.ProgramID, rk, p.ShardID, j)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key(a, true))
	}
	ixs = append(ixs, legacyIxSpec{program: prog, accounts: keys, data: data})
	return encodeLegacyMessage(p.Owner, p.Blockhash, specs, ixs)
}
