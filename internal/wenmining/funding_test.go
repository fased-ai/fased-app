package wenmining

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestFunding2456(t *testing.T) {
	p := fundingPlan{slot: 2456, legs: 5, rounds: 1, nonce: 1, autoClaim: true}
	bind := clusterBinding{ProgramID: onchain.WENMiningDevnetProgramID, LedgerID: onchain.WENMiningDevnetLedgerID, Mint: onchain.WENMiningDevnetBTCMint}
	ac, err := p.accounts(bind, custody.SolanaSystemProgram)
	if err != nil || len(ac) != 4 {
		t.Fatalf("plan %v %v", ac, err)
	}
	rent := make([]byte, 17)
	binary.LittleEndian.PutUint64(rent, 2575)
	binary.LittleEndian.PutUint64(rent[8:], math.Float64bits(1))
	owners := []string{custody.SolanaSystemProgram, sysvarOwner, custody.SolanaTokenProgram, "", "", ""}
	data := [][]byte{nil, rent, make([]byte, 165), nil, nil, nil}
	balances := []uint64{65_000_000, 1, 754475, 0, 0, 0}
	quote := func() (FundingQuote, error) { return p.quote(ac, data, owners, balances, 1_000_000) }
	q, err := quote()
	if err != nil || q.Rent != 6_509_600 || q.Fees < 25_000 || q.check(60_000_000) == nil {
		t.Fatalf("underfunded %+v %v", q, err)
	}
	p.boundedTask = true
	if task, err := quote(); err != nil || task.Fees != 5*custody.MiningTaskFeeReserveLamports || task.Rent != q.Rent {
		t.Fatalf("task reserve %+v %v", task, err)
	}
	p.boundedTask = false
	balances[0] = 60_000_000 + q.Rent + q.Fees + 1_000_000
	q, err = quote()
	if err != nil || q.check(60_000_000) != nil || q.check(60_000_001) == nil || q.check(math.MaxUint64) == nil {
		t.Fatalf("boundary %+v %v", q, err)
	}
	balances[0] = 0
	if zero, err := quote(); err != nil || zero.check(60_000_000) == nil {
		t.Fatal("empty wallet must not fund a commit")
	}
	if _, err := p.quote(ac, data, owners, balances[:len(balances)-1], 0); err == nil {
		t.Fatal("truncated quote")
	}
	owners[2] = ""
	data[2] = nil
	balances[2] = 0
	p.rounds = 2
	q, err = quote()
	if err != nil || q.Rent != 2*6_509_600+754475 {
		t.Fatalf("one ATA %+v %v", q, err)
	}
	owners[3] = bind.ProgramID
	data[3] = make([]byte, 192)
	balances[3] = 824000
	if q, err = quote(); err != nil || q.Rent != 2*6_509_600+754475-824000 {
		t.Fatalf("reuse %+v %v", q, err)
	}
	owners[3] = "unknown"
	if _, err = quote(); err == nil {
		t.Fatal("wrong owner")
	}
	owners[3] = bind.ProgramID
	binary.LittleEndian.PutUint64(rent[8:], math.Float64bits(math.NaN()))
	if _, err = quote(); err == nil {
		t.Fatal("bad rent")
	}
	if q.check(0) == nil {
		t.Fatal("zero amount")
	}
	p.index = 7
	p.nonce = 63
	p.shard = onchain.WENMiningUnshardedShardID
	p.open = true
	if a, err := p.accounts(bind, custody.SolanaSystemProgram); err != nil || len(a) != 6 {
		t.Fatalf("page and nonce boundary %v %v", a, err)
	}
}
