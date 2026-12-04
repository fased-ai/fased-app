package onchain

import (
	"encoding/base64"
	"encoding/binary"
	"math/big"
	"testing"
)

func TestWENMiningAccountCodecsAndBootstrapVesting(t *testing.T) {
	t.Parallel()

	var k1, k2, k3 [32]byte
	k1[0], k2[0], k3[0] = 1, 2, 3

	// 1. StakingState round-trip (including optional streaming tail).
	var stBody []byte
	stBody = append(stBody, k1[:]...)
	stBody = append(stBody, u64LEBytes(500_000_000_000)...)
	stBody = append(stBody, u64LEBytes(25_000_000_000)...)
	acc := make([]byte, 16)
	binary.LittleEndian.PutUint64(acc[:8], 42)
	binary.LittleEndian.PutUint64(acc[8:], 1)
	stBody = append(stBody, acc...)
	stBody = append(stBody, u64LEBytes(1_000_000)...)
	stBody = append(stBody, u64LEBytes(900_000)...)
	stBody = append(stBody, u64LEBytes(120_000)...)
	stBody = append(stBody, i64LEBytes(1750000000)...)
	stBody = append(stBody, i64LEBytes(1750086400)...)
	stFrame, err := writeWENMiningFrame(WENMiningMagicStakingState, stBody, WENMiningSpaceStakingState)
	if err != nil {
		t.Fatalf("write StakingState: %v", err)
	}
	stDec, err := DecodeWENMiningStakingState(stFrame)
	if err != nil {
		t.Fatalf("DecodeWENMiningStakingState: %v", err)
	}
	wantAcc := new(big.Int).Add(new(big.Int).Lsh(big.NewInt(1), 64), big.NewInt(42))
	if stDec.TotalActiveStake != 500_000_000_000 || stDec.StreamRemainingBtc != 120_000 || stDec.AccBtcPerSatE18.Cmp(wantAcc) != 0 {
		t.Fatalf("unexpected StakingState: %+v", stDec)
	}

	// Non-canonical zero padding MUST fail.
	badPad := append([]byte(nil), stFrame...)
	badPad[len(badPad)-1] = 1
	if _, err := DecodeWENMiningStakingState(badPad); err == nil {
		t.Fatal("expected noncanonical zero padding failure")
	}

	// 2. StakePosition decode.
	var posBody []byte
	posBody = append(posBody, k1[:]...)
	posBody = append(posBody, k2[:]...)
	posBody = append(posBody, u64LEBytes(20_000_000_000)...)
	posBody = append(posBody, u64LEBytes(10_000_000_000)...)
	posBody = append(posBody, i64LEBytes(1750001000)...)
	posBody = append(posBody, make([]byte, 16)...)
	posBody = append(posBody, u64LEBytes(55_000)...)
	posFrame, _ := writeWENMiningFrame(WENMiningMagicStakePosition, posBody, WENMiningSpaceStakePosition)
	posDec, err := DecodeWENMiningStakePosition(posFrame)
	if err != nil || posDec.UnclaimedBtc != 55_000 || posDec.ActiveStake != 20_000_000_000 {
		t.Fatalf("DecodeWENMiningStakePosition: %+v err=%v", posDec, err)
	}

	// 3. TreasuryState & SessionState decode.
	var trBody []byte
	trBody = append(trBody, k1[:]...)
	trBody = append(trBody, u64LEBytes(1_000)...)
	trBody = append(trBody, u64LEBytes(2_000)...)
	trBody = append(trBody, u64LEBytes(3_000_000)...)
	trBody = append(trBody, u64LEBytes(4_000)...)
	trFrame, _ := writeWENMiningFrame(WENMiningMagicTreasuryState, trBody, WENMiningSpaceTreasuryState)
	trDec, err := DecodeWENMiningTreasuryState(trFrame)
	if err != nil || trDec.TotalBtcBought != 3_000_000 {
		t.Fatalf("DecodeWENMiningTreasuryState: %+v err=%v", trDec, err)
	}

	var seBody []byte
	seBody = append(seBody, k1[:]...)
	seBody = append(seBody, k2[:]...)
	seBody = append(seBody, u64LEBytes(77)...)
	seBody = append(seBody, k3[:]...)
	seBody = append(seBody, u64LEBytes(10)...)
	seBody = append(seBody, u64LEBytes(20)...)
	seBody = append(seBody, i64LEBytes(1800000000)...)
	seBody = append(seBody, u64LEBytes(50_000_000)...)
	seBody = append(seBody, u64LEBytes(500_000_000)...)
	seBody = append(seBody, u64LEBytes(250_000_000)...)
	seBody = append(seBody, u64LEBytes(100_000_000)...)
	seBody = append(seBody, u64LEBytes(0)...)
	seBody = append(seBody, 1, 0)
	seFrame, _ := writeWENMiningFrame(WENMiningMagicSessionState, seBody, WENMiningSpaceSessionState)
	seDec, err := DecodeWENMiningSessionState(seFrame)
	if err != nil || seDec.Reference != 77 || !seDec.ReturnToBudget || seDec.Stopped {
		t.Fatalf("DecodeWENMiningSessionState: %+v err=%v", seDec, err)
	}

	// 4. Bootstrap vesting curve: TGE 25% + linear remainder over vestingDuration.
	if got := WENMiningVestedBootstrapSat(10_000, 0, 1000, 2000, 1000, 2500); got != 0 {
		t.Fatalf("phase 0 vesting expected 0, got %d", got)
	}
	if got := WENMiningVestedBootstrapSat(10_000, 1, 1000, 1500, 1000, 2500); got != 6250 {
		t.Fatalf("50%% elapsed vesting expected 6250, got %d", got)
	}
	if got := WENMiningVestedBootstrapSat(10_000, 3, 1000, 1000, 1000, 2500); got != 10_000 {
		t.Fatalf("draining phase vesting expected 10000, got %d", got)
	}

	// 5. RoundShard round-trip decoding.
	var shBody []byte
	shBody = append(shBody, k1[:]...)
	shBody = append(shBody, k2[:]...)
	shBody = append(shBody, k3[:]...)
	shBody = append(shBody, u64LEBytes(21)...)
	shBody = append(shBody, 2)
	shBody = append(shBody, u32LEBytes(7)...)
	shBody = append(shBody, u64LEBytes(50_000_000)...)
	shBody = append(shBody, 0)
	shBody = append(shBody, u32LEBytes(0)...)
	shBody = append(shBody, u32LEBytes(0)...)
	shBody = append(shBody, u32LEBytes(0)...)
	shFrame, _ := writeWENMiningFrame(WENMiningMagicRoundShard, shBody, WENMiningSpaceRoundShard)
	shDec, err := DecodeWENMiningRoundShard(shFrame)
	if err != nil || shDec.Slot != 21 || shDec.ShardID != 2 || shDec.Count != 7 || shDec.AcceptedStake != 50_000_000 {
		t.Fatalf("DecodeWENMiningRoundShard: %+v err=%v", shDec, err)
	}
}

func TestDecodeWENMiningRoundGoldenFromWENReferenceCodec(t *testing.T) {
	t.Parallel()

	// Golden frames encoded directly by /home/fc/fasedbot/wen/vendor/satcoin-mining-v2/lean-v1-codecs.mjs (encodeLeanRound).
	const shardedB64 = "TFYxUk9VTkTcAQAAEREREREREREREREREREREREREREREREREREREREREREiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIgYBAAAAAAAAAQUBAAAAAAAAsAUMawAAAAABBgEAAAAAAAAAdDukCwAAAAABAH27ogYAAAAAiFJqdAAAAA4AAAAATnJTAAAAAAMBKJdZAAAAAAABLKdZAAAAAAAAAAAADgAAAA4AAAAAAAAAAE5yUwAAAAAACK8vAAAAAMDGLQAAAAAAAICv5kr5BAAAAAAAAAAAAEBCDwAAAAAAAEbDIwAAAAAACK8vAAAAAAB9u6IGAAAAAH27ogYAAAAAAAAAAAAAAAAAAAAAAAAAALTEBAAAAAAAEFUiAAAAAADqMgYAAAAAAAAAAAAAAAAAAAAAAAAAAABaYgIAAAAADgAAAACAr+ZK+QQAAAAAAAAAAAAAfbuiBgAAAAAIry8AAAAAAAivLwAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAARsMjAAAAAAAAAAAAAAAATmG8AAAAAAAGEg8AAAAAAFX4BgAAAAAAAICv5kr5BAAAAAAAAAAAALEZCAAAAAAABA8AAAADAAAAAwAAAAMAAAAAAAAAAgAAAAgAHgAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	const unshardedB64 = "TFYxUk9VTkTEAQAAEREREREREREREREREREREREREREREREREREREREREREiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIiIgYBAAAAAAAAAQUBAAAAAAAAsAUMawAAAAABBgEAAAAAAAAAdDukCwAAAAABAH27ogYAAAAAiFJqdAAAAA4AAAAATnJTAAAAAAMBKJdZAAAAAAABLKdZAAAAAAAAAAAADgAAAA4AAAAAAAAAAE5yUwAAAAAACK8vAAAAAMDGLQAAAAAAAICv5kr5BAAAAAAAAAAAAEBCDwAAAAAAAEbDIwAAAAAACK8vAAAAAAB9u6IGAAAAAH27ogYAAAAAAAAAAAAAAAAAAAAAAAAAALTEBAAAAAAAEFUiAAAAAADqMgYAAAAAAAAAAAAAAAAAAAAAAAAAAABaYgIAAAAADgAAAACAr+ZK+QQAAAAAAAAAAAAAfbuiBgAAAAAIry8AAAAAAAivLwAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAARsMjAAAAAAAAAAAAAAAATmG8AAAAAAAGEg8AAAAAAFX4BgAAAAAAAICv5kr5BAAAAAAAAAAAALEZCAAAAAAAAAwALQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

	shRaw, err := base64.StdEncoding.DecodeString(shardedB64)
	if err != nil {
		t.Fatalf("decode sharded b64: %v", err)
	}
	sh, err := DecodeWENMiningRound(shRaw)
	if err != nil {
		t.Fatalf("DecodeWENMiningRound(sharded) failed: %v", err)
	}
	if sh.Slot != 262 || sh.ShardCount != 4 || sh.MergedShardsMask != 15 || sh.ActiveShardsMask != 3 || sh.TotalPages != 2 {
		t.Fatalf("sharded round shard fields mismatch: %+v", sh)
	}
	if sh.RangeInnerBps != 8 || sh.RangeOuterBps != 30 {
		t.Fatalf("sharded dynamic ranges mismatch: got %d/%d want 8/30", sh.RangeInnerBps, sh.RangeOuterBps)
	}
	if sh.MinerBtcRemaining != 12345678 || sh.MinerBtcTotal != 987654 || sh.MinerBtcUnclaimed != 456789 || sh.MinerBtcAllocatedOut != 530865 {
		t.Fatalf("sharded miner BTC fields mismatch: rem=%d tot=%d uncl=%d out=%d", sh.MinerBtcRemaining, sh.MinerBtcTotal, sh.MinerBtcUnclaimed, sh.MinerBtcAllocatedOut)
	}
	wantWeight := big.NewInt(1400000000000000)
	if sh.MinerBtcAllocatedWeight == nil || sh.MinerBtcAllocatedWeight.Cmp(wantWeight) != 0 {
		t.Fatalf("sharded minerBtcAllocatedWeight mismatch: got %v want %v", sh.MinerBtcAllocatedWeight, wantWeight)
	}

	unRaw, err := base64.StdEncoding.DecodeString(unshardedB64)
	if err != nil {
		t.Fatalf("decode unsharded b64: %v", err)
	}
	un, err := DecodeWENMiningRound(unRaw)
	if err != nil {
		t.Fatalf("DecodeWENMiningRound(unsharded) failed: %v", err)
	}
	if un.Slot != 262 || un.ShardCount != 0 || un.RangeInnerBps != 12 || un.RangeOuterBps != 45 || un.MinerBtcRemaining != 12345678 || un.MinerBtcTotal != 987654 {
		t.Fatalf("unsharded round mismatch: %+v", un)
	}
}

func TestDecodeWENMiningRuntimeLegacyDefaults(t *testing.T) {
	t.Parallel()
	var k [32]byte
	k[0] = 9
	var body []byte
	body = append(body, k[:]...)                   // ledger
	body = append(body, i64LEBytes(1700000000)...) // epoch
	for range 3 {
		body = append(body, k[:]...) // admins[3]
	}
	for range 3 {
		body = append(body, k[:]...) // recorders[3]
	}
	body = append(body, 2)                          // quorum
	body = append(body, k[:]...)                    // mint
	body = append(body, k[:]...)                    // btc_mint
	body = append(body, 1, 0, 0)                    // phase=1, paused=false, winddown=false
	body = append(body, make([]byte, 8*4+1+1+8)...) // issuance: 4*u64 + bool + opt_u64(none=1) + wait: opt_u64=1+8? No, opt_u64(none)=1 byte!
	// Let's write canonical optU64(none)=1 byte for issuance.latest_slot and settled_slot:
	body = body[:len(body)-(8*4+1+1+8)]
	body = append(body, make([]byte, 8*4)...)      // awarded, pending, boost_awarded, boost_pending
	body = append(body, 0)                         // boost_retired
	body = append(body, 0)                         // issuance.latest_slot = None
	body = append(body, 0)                         // settled_slot = None
	body = append(body, make([]byte, 8*4+8)...)    // bootstrap_gross, lp_sol, lp_sat, operating, normal_from
	body = append(body, i64LEBytes(1700001000)...) // graduated_at
	body = append(body, k[:]...)                   // pool
	body = append(body, k[:]...)                   // btc_pool
	body = append(body, make([]byte, 16)...)       // lp_sol_min, lp_sat_min
	frame, err := writeWENMiningFrame(WENMiningMagicRuntime, body, WENMiningSpaceRuntime)
	if err != nil {
		t.Fatalf("write legacy runtime frame: %v", err)
	}
	dec, err := DecodeWENMiningRuntime(frame)
	if err != nil {
		t.Fatalf("DecodeWENMiningRuntime legacy failed: %v", err)
	}
	if dec.TGEBps != 2500 || dec.VestingDuration != 604800 || dec.BoostBudgetSat != 60000 || dec.BoostMultiplier != 8 || dec.HasGovConfig {
		t.Fatalf("unexpected legacy runtime defaults: tge=%d vest=%d budget=%d mult=%d gov=%v",
			dec.TGEBps, dec.VestingDuration, dec.BoostBudgetSat, dec.BoostMultiplier, dec.HasGovConfig)
	}
}
