package onchain

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
)

// Exact WEN mining framed account spaces & magics matching wen/vendor/satcoin-mining-v2/lean-v1-pda.mjs.
const (
	WENMiningSpaceRuntime       = 512
	WENMiningSpaceYear          = 128
	WENMiningSpaceRound         = 768
	WENMiningSpaceRoundShard    = 192
	WENMiningSpacePage          = 1792
	WENMiningSpaceNonce         = 160
	WENMiningSpaceStakingState  = 192
	WENMiningSpaceStakePosition = 160
	WENMiningSpaceTreasuryState = 128
	WENMiningSpaceSessionState  = 256

	WENMiningMagicRuntime       = "LV1RUNTM"
	WENMiningMagicRound         = "LV1ROUND"
	WENMiningMagicRoundShard    = "LV1SHRD!"
	WENMiningMagicPage          = "LV1PAGE!"
	WENMiningMagicStakingState  = "LV1STAK!"
	WENMiningMagicStakePosition = "LV1SPOS!"
	WENMiningMagicTreasuryState = "LV1TREAS"
	WENMiningMagicSessionState  = "LV1SESS!"
)

type wenMiningReader struct {
	b   []byte
	off int
}

func readWENMiningFrame(data []byte, magic string, space int) (*wenMiningReader, error) {
	if len(data) != space {
		return nil, fmt.Errorf("wrong %s account size %d != %d", magic, len(data), space)
	}
	if string(data[:8]) != magic {
		return nil, fmt.Errorf("wrong account magic: got %q want %q", string(data[:8]), magic)
	}
	bodyLen := int(binary.LittleEndian.Uint32(data[8:12]))
	if bodyLen > space-12 {
		return nil, fmt.Errorf("%s framed length %d exceeds space", magic, bodyLen)
	}
	for i := 12 + bodyLen; i < space; i++ {
		if data[i] != 0 {
			return nil, fmt.Errorf("%s noncanonical zero padding at byte %d", magic, i)
		}
	}
	return &wenMiningReader{b: data[12 : 12+bodyLen]}, nil
}

func writeWENMiningFrame(magic string, body []byte, space int) ([]byte, error) {
	if len(body)+12 > space {
		return nil, fmt.Errorf("%s frame %d exceeds space %d", magic, len(body)+12, space)
	}
	out := make([]byte, space)
	copy(out[:8], magic)
	binary.LittleEndian.PutUint32(out[8:12], uint32(len(body)))
	copy(out[12:], body)
	return out, nil
}

func (r *wenMiningReader) take(n int) ([]byte, error) {
	if n < 0 || r.off+n > len(r.b) {
		return nil, errors.New("WEN mining unexpected EOF")
	}
	s := r.b[r.off : r.off+n]
	r.off += n
	return s, nil
}

func (r *wenMiningReader) u8() (uint8, error) {
	s, err := r.take(1)
	if err != nil {
		return 0, err
	}
	return s[0], nil
}

func (r *wenMiningReader) bool() (bool, error) {
	v, err := r.u8()
	if err != nil {
		return false, err
	}
	if v > 1 {
		return false, errors.New("WEN mining invalid bool")
	}
	return v == 1, nil
}

func (r *wenMiningReader) u16() (uint16, error) {
	s, err := r.take(2)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint16(s), nil
}

func (r *wenMiningReader) u32() (uint32, error) {
	s, err := r.take(4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(s), nil
}

func (r *wenMiningReader) u64() (uint64, error) {
	s, err := r.take(8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(s), nil
}

func (r *wenMiningReader) i64() (int64, error) {
	u, err := r.u64()
	return int64(u), err
}

func (r *wenMiningReader) u128() ([16]byte, error) {
	var out [16]byte
	s, err := r.take(16)
	if err != nil {
		return out, err
	}
	copy(out[:], s)
	return out, nil
}

func (r *wenMiningReader) key() ([32]byte, error) {
	var out [32]byte
	s, err := r.take(32)
	if err != nil {
		return out, err
	}
	copy(out[:], s)
	return out, nil
}

func (r *wenMiningReader) optU8() (*uint8, error) {
	tag, err := r.u8()
	if err != nil {
		return nil, err
	}
	if tag == 0 {
		return nil, nil
	}
	if tag != 1 {
		return nil, errors.New("WEN mining invalid optU8 tag")
	}
	v, err := r.u8()
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (r *wenMiningReader) optU64() (*uint64, error) {
	tag, err := r.u8()
	if err != nil {
		return nil, err
	}
	if tag == 0 {
		return nil, nil
	}
	if tag != 1 {
		return nil, errors.New("WEN mining invalid optU64 tag")
	}
	v, err := r.u64()
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (r *wenMiningReader) remaining() int { return len(r.b) - r.off }

func (r *wenMiningReader) done() error {
	if r.off != len(r.b) {
		return fmt.Errorf("WEN mining trailing unparsed bytes: %d", len(r.b)-r.off)
	}
	return nil
}

type WENMiningIssuanceAccount struct {
	Awarded      uint64
	Pending      uint64
	BoostAwarded uint64
	BoostPending uint64
	BoostRetired bool
	LatestSlot   *uint64
}

type WENMiningRuntimeAccount struct {
	Ledger            string
	Epoch             int64
	Admins            [3]string
	Recorders         [3]string
	QuorumThreshold   uint8
	Mint              string
	BTCMint           string
	Phase             uint8
	Paused            bool
	BootstrapWinddown bool
	Issuance          WENMiningIssuanceAccount
	SettledSlot       *uint64
	BootstrapGross    uint64
	LPSol             uint64
	LPSat             uint64
	Operating         uint64
	NormalFrom        uint64
	GraduatedAt       int64
	Pool              string
	BTCPool           string
	LPSolMin          uint64
	LPSatMin          uint64
	TGEBps            uint16
	VestingDuration   uint32
	BoostBudgetSat    uint32
	BoostMultiplier   uint8
	HasGovConfig      bool
}

func DecodeWENMiningRuntime(data []byte) (WENMiningRuntimeAccount, error) {
	r, err := readWENMiningFrame(data, WENMiningMagicRuntime, WENMiningSpaceRuntime)
	if err != nil {
		return WENMiningRuntimeAccount{}, err
	}
	// Legacy truncated Runtime account defaults match token/sat/wen-genesis/satcoin-mining/src/lean_v1/state.rs:160-165.
	out := WENMiningRuntimeAccount{
		TGEBps:          2500,
		VestingDuration: 604800,
		BoostBudgetSat:  60000,
		BoostMultiplier: 8,
	}
	readKey := func() (string, error) {
		k, e := r.key()
		if e != nil {
			return "", e
		}
		return Base58(k[:]), nil
	}
	if out.Ledger, err = readKey(); err != nil {
		return out, err
	}
	if out.Epoch, err = r.i64(); err != nil {
		return out, err
	}
	for i := range 3 {
		if out.Admins[i], err = readKey(); err != nil {
			return out, err
		}
	}
	for i := range 3 {
		if out.Recorders[i], err = readKey(); err != nil {
			return out, err
		}
	}
	if out.QuorumThreshold, err = r.u8(); err != nil {
		return out, err
	}
	if out.Mint, err = readKey(); err != nil {
		return out, err
	}
	if out.BTCMint, err = readKey(); err != nil {
		return out, err
	}
	if out.Phase, err = r.u8(); err != nil {
		return out, err
	}
	if out.Paused, err = r.bool(); err != nil {
		return out, err
	}
	if out.BootstrapWinddown, err = r.bool(); err != nil {
		return out, err
	}
	if out.Issuance.Awarded, err = r.u64(); err != nil {
		return out, err
	}
	if out.Issuance.Pending, err = r.u64(); err != nil {
		return out, err
	}
	if out.Issuance.BoostAwarded, err = r.u64(); err != nil {
		return out, err
	}
	if out.Issuance.BoostPending, err = r.u64(); err != nil {
		return out, err
	}
	if out.Issuance.BoostRetired, err = r.bool(); err != nil {
		return out, err
	}
	if out.Issuance.LatestSlot, err = r.optU64(); err != nil {
		return out, err
	}
	if out.SettledSlot, err = r.optU64(); err != nil {
		return out, err
	}
	if out.BootstrapGross, err = r.u64(); err != nil {
		return out, err
	}
	if out.LPSol, err = r.u64(); err != nil {
		return out, err
	}
	if out.LPSat, err = r.u64(); err != nil {
		return out, err
	}
	if out.Operating, err = r.u64(); err != nil {
		return out, err
	}
	if out.NormalFrom, err = r.u64(); err != nil {
		return out, err
	}
	if out.GraduatedAt, err = r.i64(); err != nil {
		return out, err
	}
	if out.Pool, err = readKey(); err != nil {
		return out, err
	}
	if out.BTCPool, err = readKey(); err != nil {
		return out, err
	}
	if out.LPSolMin, err = r.u64(); err != nil {
		return out, err
	}
	if out.LPSatMin, err = r.u64(); err != nil {
		return out, err
	}
	if r.remaining() > 0 {
		if out.TGEBps, err = r.u16(); err != nil {
			return out, err
		}
		if out.VestingDuration, err = r.u32(); err != nil {
			return out, err
		}
		if out.BoostBudgetSat, err = r.u32(); err != nil {
			return out, err
		}
		if out.BoostMultiplier, err = r.u8(); err != nil {
			return out, err
		}
		if out.HasGovConfig, err = r.bool(); err != nil {
			return out, err
		}
	}
	return out, r.done()
}

type WENMiningWindowVotes struct {
	VotedMask      uint8
	Medians        [3]uint64
	FinalizedPrice *uint64
}

func decodeWENMiningWindowVotes(r *wenMiningReader) (WENMiningWindowVotes, error) {
	var out WENMiningWindowVotes
	mask, err := r.u8()
	if err != nil {
		return out, err
	}
	if mask >= 8 {
		return out, errors.New("invalid voted_mask")
	}
	out.VotedMask = mask
	for i := range 3 {
		if mask&(1<<i) != 0 {
			if out.Medians[i], err = r.u64(); err != nil {
				return out, err
			}
			if _, err = r.key(); err != nil {
				return out, err
			}
		}
	}
	out.FinalizedPrice, err = r.optU64()
	return out, err
}

type WENMiningRoundAccount struct {
	Ledger                  string
	RentPayer               string
	Slot                    uint64
	PreviousSlot            *uint64
	Start                   int64
	OriginalPhase           uint8
	ResSlot                 uint64
	ResCeiling              uint64
	ResBoosted              bool
	ResAward                *uint64
	ActiveStake             uint64
	Count                   uint32
	AcceptedStake           uint64
	Stage                   uint8
	Open                    *uint64
	Close                   *uint64
	OpenVotes               WENMiningWindowVotes
	CloseVotes              WENMiningWindowVotes
	Scanned                 uint32
	Allocated               uint32
	ClosedPages             uint32
	TotalStake              uint64
	Forfeitures             uint64
	WinnerFees              uint64
	CreditWeight            *big.Int
	MaxCreditPpm            uint64
	ExactWinningStake       uint64
	IncorrectStake          uint64
	GrossSat                uint64
	MinerSat                uint64
	LPSat                   uint64
	LPSol                   uint64
	Operating               uint64
	MinerBtcSol             uint64
	StakingSol              uint64
	StakingRefund           uint64
	TreasuryBtcSol          uint64
	TreasuryLpSol           uint64
	MinerBtcRemaining       uint64
	MinerBtcTotal           uint64
	MinerBtcUnclaimed       uint64
	MinerBtcAllocatedWeight *big.Int
	MinerBtcAllocatedOut    uint64
	ShardCount              uint8
	MergedShardsMask        uint32
	ActiveShardsMask        uint32
	ScannedShardsMask       uint32
	AllocatedShardsMask     uint32
	ClosedShardsMask        uint32
	TotalPages              uint32
	RangeInnerBps           uint16
	RangeOuterBps           uint16
}

func DecodeWENMiningRound(data []byte) (WENMiningRoundAccount, error) {
	r, err := readWENMiningFrame(data, WENMiningMagicRound, WENMiningSpaceRound)
	if err != nil {
		return WENMiningRoundAccount{}, err
	}
	var out WENMiningRoundAccount
	readKey := func() (string, error) {
		k, e := r.key()
		if e != nil {
			return "", e
		}
		return Base58(k[:]), nil
	}
	if out.Ledger, err = readKey(); err != nil {
		return out, err
	}
	if out.RentPayer, err = readKey(); err != nil {
		return out, err
	}
	if out.Slot, err = r.u64(); err != nil {
		return out, err
	}
	if out.PreviousSlot, err = r.optU64(); err != nil {
		return out, err
	}
	if out.Start, err = r.i64(); err != nil {
		return out, err
	}
	if out.OriginalPhase, err = r.u8(); err != nil {
		return out, err
	}
	if out.ResSlot, err = r.u64(); err != nil {
		return out, err
	}
	if out.ResCeiling, err = r.u64(); err != nil {
		return out, err
	}
	if out.ResBoosted, err = r.bool(); err != nil {
		return out, err
	}
	if out.ResAward, err = r.optU64(); err != nil {
		return out, err
	}
	if out.ActiveStake, err = r.u64(); err != nil {
		return out, err
	}
	if out.Count, err = r.u32(); err != nil {
		return out, err
	}
	if out.AcceptedStake, err = r.u64(); err != nil {
		return out, err
	}
	if out.Stage, err = r.u8(); err != nil {
		return out, err
	}
	if out.Open, err = r.optU64(); err != nil {
		return out, err
	}
	if out.Close, err = r.optU64(); err != nil {
		return out, err
	}
	if out.OpenVotes, err = decodeWENMiningWindowVotes(r); err != nil {
		return out, err
	}
	if out.CloseVotes, err = decodeWENMiningWindowVotes(r); err != nil {
		return out, err
	}
	if out.Scanned, err = r.u32(); err != nil {
		return out, err
	}
	if out.Allocated, err = r.u32(); err != nil {
		return out, err
	}
	if out.ClosedPages, err = r.u32(); err != nil {
		return out, err
	}
	// Totals
	if out.TotalStake, err = r.u64(); err != nil {
		return out, err
	}
	if out.Forfeitures, err = r.u64(); err != nil {
		return out, err
	}
	if out.WinnerFees, err = r.u64(); err != nil {
		return out, err
	}
	cwBytes, err := r.u128()
	if err != nil {
		return out, err
	}
	var cwBE [16]byte
	for i := range 16 {
		cwBE[15-i] = cwBytes[i]
	}
	out.CreditWeight = new(big.Int).SetBytes(cwBE[:])
	if out.MaxCreditPpm, err = r.u64(); err != nil {
		return out, err
	}
	if out.ExactWinningStake, err = r.u64(); err != nil {
		return out, err
	}
	if out.IncorrectStake, err = r.u64(); err != nil {
		return out, err
	}
	// Budget
	if out.GrossSat, err = r.u64(); err != nil {
		return out, err
	}
	if out.MinerSat, err = r.u64(); err != nil {
		return out, err
	}
	if out.LPSat, err = r.u64(); err != nil {
		return out, err
	}
	if out.LPSol, err = r.u64(); err != nil {
		return out, err
	}
	if out.Operating, err = r.u64(); err != nil {
		return out, err
	}
	if out.MinerBtcSol, err = r.u64(); err != nil {
		return out, err
	}
	if out.StakingSol, err = r.u64(); err != nil {
		return out, err
	}
	if out.StakingRefund, err = r.u64(); err != nil {
		return out, err
	}
	if out.TreasuryBtcSol, err = r.u64(); err != nil {
		return out, err
	}
	if out.TreasuryLpSol, err = r.u64(); err != nil {
		return out, err
	}
	// Apportion (nextOrdinal u32, weight u128, 6x u64) + principalPaid + refundPaid = 8 u64s before minerBtcRemaining.
	if _, err = r.u32(); err != nil {
		return out, err
	}
	if _, err = r.u128(); err != nil {
		return out, err
	}
	for range 8 { // apportion.{sat, forfeitures, deductions, refund, lpSol, lpSat}, principalPaid, refundPaid
		if _, err = r.u64(); err != nil {
			return out, err
		}
	}
	if out.MinerBtcRemaining, err = r.u64(); err != nil {
		return out, err
	}
	if out.MinerBtcTotal, err = r.u64(); err != nil {
		return out, err
	}
	if out.MinerBtcUnclaimed, err = r.u64(); err != nil {
		return out, err
	}
	allocWBytes, err := r.u128()
	if err != nil {
		return out, err
	}
	var allocWBE [16]byte
	for i := range 16 {
		allocWBE[15-i] = allocWBytes[i]
	}
	out.MinerBtcAllocatedWeight = new(big.Int).SetBytes(allocWBE[:])
	if out.MinerBtcAllocatedOut, err = r.u64(); err != nil {
		return out, err
	}
	if r.remaining() > 0 {
		shardCount, err := r.u8()
		if err != nil {
			return out, err
		}
		if shardCount > 0 {
			if int(shardCount) > WENMiningMaxShards {
				return out, errors.New("invalid sharded round shardCount")
			}
			out.ShardCount = shardCount
			if out.MergedShardsMask, err = r.u32(); err != nil {
				return out, err
			}
			if out.ActiveShardsMask, err = r.u32(); err != nil {
				return out, err
			}
			if out.ScannedShardsMask, err = r.u32(); err != nil {
				return out, err
			}
			if out.AllocatedShardsMask, err = r.u32(); err != nil {
				return out, err
			}
			if out.ClosedShardsMask, err = r.u32(); err != nil {
				return out, err
			}
			if out.TotalPages, err = r.u32(); err != nil {
				return out, err
			}
			if r.remaining() > 0 {
				if out.RangeInnerBps, err = r.u16(); err != nil {
					return out, err
				}
				if out.RangeOuterBps, err = r.u16(); err != nil {
					return out, err
				}
				if err = validateWENMiningRangeBounds(out.RangeInnerBps, out.RangeOuterBps); err != nil {
					return out, err
				}
			}
		} else {
			if out.RangeInnerBps, err = r.u16(); err != nil {
				return out, err
			}
			if out.RangeOuterBps, err = r.u16(); err != nil {
				return out, err
			}
			if err = validateWENMiningRangeBounds(out.RangeInnerBps, out.RangeOuterBps); err != nil {
				return out, err
			}
		}
	}
	return out, r.done()
}

func validateWENMiningRangeBounds(innerBps, outerBps uint16) error {
	if innerBps < 4 || innerBps > 50 || outerBps < 8 || outerBps > 200 || outerBps < innerBps*2 {
		return fmt.Errorf("invalid dynamic range bounds (%d/%d bps)", innerBps, outerBps)
	}
	return nil
}

// WENMiningRoundShardAccount represents a sharded round shard PDA (192 bytes, magic "LV1SHRD!").
type WENMiningRoundShardAccount struct {
	Ledger         string
	RentPayer      string
	Round          string
	Slot           uint64
	ShardID        uint8
	Count          uint32
	AcceptedStake  uint64
	Merged         bool
	ScannedPages   uint32
	AllocatedPages uint32
	ClosedPages    uint32
}

// DecodeWENMiningRoundShard decodes a canonical WEN mining RoundShard frame.
func DecodeWENMiningRoundShard(data []byte) (WENMiningRoundShardAccount, error) {
	r, err := readWENMiningFrame(data, WENMiningMagicRoundShard, WENMiningSpaceRoundShard)
	if err != nil {
		return WENMiningRoundShardAccount{}, err
	}
	var out WENMiningRoundShardAccount
	readKey := func() (string, error) {
		k, e := r.key()
		if e != nil {
			return "", e
		}
		return Base58(k[:]), nil
	}
	if out.Ledger, err = readKey(); err != nil {
		return out, err
	}
	if out.RentPayer, err = readKey(); err != nil {
		return out, err
	}
	if out.Round, err = readKey(); err != nil {
		return out, err
	}
	if out.Slot, err = r.u64(); err != nil {
		return out, err
	}
	if out.ShardID, err = r.u8(); err != nil {
		return out, err
	}
	if int(out.ShardID) >= WENMiningMaxShards {
		return out, errors.New("invalid RoundShard shardId")
	}
	if out.Count, err = r.u32(); err != nil {
		return out, err
	}
	if out.AcceptedStake, err = r.u64(); err != nil {
		return out, err
	}
	if out.Merged, err = r.bool(); err != nil {
		return out, err
	}
	if out.ScannedPages, err = r.u32(); err != nil {
		return out, err
	}
	if out.AllocatedPages, err = r.u32(); err != nil {
		return out, err
	}
	if out.ClosedPages, err = r.u32(); err != nil {
		return out, err
	}
	return out, r.done()
}

type WENMiningPageRow struct {
	Owner             string
	Nonce             uint64
	Amount            uint64
	CommitmentHex     string
	Selection         *uint8
	Principal         uint64
	Sat               uint64
	SatClaimedAmount  uint64
	StakingRefund     uint64
	LPSolContribution uint64
	LPSatContribution uint64
	CreditPpm         uint64
	Exact             bool
	Forfeiture        uint64
	WinnerFee         uint64
	SessionRef        uint64
	SolClaimed        bool
	BtcClaimed        bool
	LpReclaimed       bool
}

type WENMiningPageAccount struct {
	Ledger    string
	RentPayer string
	Slot      uint64
	Index     uint32
	Rows      []WENMiningPageRow
}

func DecodeWENMiningPage(data []byte) (WENMiningPageAccount, error) {
	r, err := readWENMiningFrame(data, WENMiningMagicPage, WENMiningSpacePage)
	if err != nil {
		return WENMiningPageAccount{}, err
	}
	var out WENMiningPageAccount
	lk, err := r.key()
	if err != nil {
		return out, err
	}
	rk, err := r.key()
	if err != nil {
		return out, err
	}
	out.Ledger = Base58(lk[:])
	out.RentPayer = Base58(rk[:])
	if out.Slot, err = r.u64(); err != nil {
		return out, err
	}
	if out.Index, err = r.u32(); err != nil {
		return out, err
	}
	cnt, err := r.u8()
	if err != nil {
		return out, err
	}
	if int(cnt) > WENMiningPageEntries {
		return out, errors.New("page row count exceeds 8")
	}
	out.Rows = make([]WENMiningPageRow, 0, cnt)
	for range cnt {
		var row WENMiningPageRow
		ok, e := r.key()
		if e != nil {
			return out, e
		}
		row.Owner = Base58(ok[:])
		if row.Nonce, err = r.u64(); err != nil {
			return out, err
		}
		if row.Amount, err = r.u64(); err != nil {
			return out, err
		}
		ck, e := r.key()
		if e != nil {
			return out, e
		}
		row.CommitmentHex = fmt.Sprintf("%x", ck[:])
		if row.Selection, err = r.optU8(); err != nil {
			return out, err
		}
		if row.Principal, err = r.u64(); err != nil {
			return out, err
		}
		if row.Sat, err = r.u64(); err != nil {
			return out, err
		}
		if row.SatClaimedAmount, err = r.u64(); err != nil {
			return out, err
		}
		if row.StakingRefund, err = r.u64(); err != nil {
			return out, err
		}
		if row.LPSolContribution, err = r.u64(); err != nil {
			return out, err
		}
		if row.LPSatContribution, err = r.u64(); err != nil {
			return out, err
		}
		if row.CreditPpm, err = r.u64(); err != nil {
			return out, err
		}
		if row.Exact, err = r.bool(); err != nil {
			return out, err
		}
		if row.Forfeiture, err = r.u64(); err != nil {
			return out, err
		}
		if row.WinnerFee, err = r.u64(); err != nil {
			return out, err
		}
		if row.SessionRef, err = r.u64(); err != nil {
			return out, err
		}
		if row.SolClaimed, err = r.bool(); err != nil {
			return out, err
		}
		if row.BtcClaimed, err = r.bool(); err != nil {
			return out, err
		}
		if row.LpReclaimed, err = r.bool(); err != nil {
			return out, err
		}
		out.Rows = append(out.Rows, row)
	}
	return out, r.done()
}

type WENMiningStakingStateAccount struct {
	Ledger              string
	TotalActiveStake    uint64
	TotalPendingStake   uint64
	AccBtcPerSatE18     *big.Int
	PendingSolForBtc    uint64
	TotalBtcDistributed uint64
	StreamRemainingBtc  uint64
	StreamLastTs        int64
	StreamEndTs         int64
}

func u128LEToBigInt(raw [16]byte) *big.Int {
	lo := binary.LittleEndian.Uint64(raw[:8])
	hi := binary.LittleEndian.Uint64(raw[8:16])
	out := new(big.Int).SetUint64(hi)
	out.Lsh(out, 64)
	out.Or(out, new(big.Int).SetUint64(lo))
	return out
}

func DecodeWENMiningStakingState(data []byte) (WENMiningStakingStateAccount, error) {
	r, err := readWENMiningFrame(data, WENMiningMagicStakingState, WENMiningSpaceStakingState)
	if err != nil {
		return WENMiningStakingStateAccount{}, err
	}
	var out WENMiningStakingStateAccount
	lk, err := r.key()
	if err != nil {
		return out, err
	}
	out.Ledger = Base58(lk[:])
	if out.TotalActiveStake, err = r.u64(); err != nil {
		return out, err
	}
	if out.TotalPendingStake, err = r.u64(); err != nil {
		return out, err
	}
	acc, err := r.u128()
	if err != nil {
		return out, err
	}
	out.AccBtcPerSatE18 = u128LEToBigInt(acc)
	if out.PendingSolForBtc, err = r.u64(); err != nil {
		return out, err
	}
	if out.TotalBtcDistributed, err = r.u64(); err != nil {
		return out, err
	}
	if r.remaining() > 0 {
		if out.StreamRemainingBtc, err = r.u64(); err != nil {
			return out, err
		}
		if out.StreamLastTs, err = r.i64(); err != nil {
			return out, err
		}
		if out.StreamEndTs, err = r.i64(); err != nil {
			return out, err
		}
	}
	return out, r.done()
}

type WENMiningStakePositionAccount struct {
	Ledger          string
	Owner           string
	ActiveStake     uint64
	PendingStake    uint64
	PendingMatureAt int64
	RewardDebtBtc   *big.Int
	UnclaimedBtc    uint64
}

func DecodeWENMiningStakePosition(data []byte) (WENMiningStakePositionAccount, error) {
	r, err := readWENMiningFrame(data, WENMiningMagicStakePosition, WENMiningSpaceStakePosition)
	if err != nil {
		return WENMiningStakePositionAccount{}, err
	}
	var out WENMiningStakePositionAccount
	lk, err := r.key()
	if err != nil {
		return out, err
	}
	ok, err := r.key()
	if err != nil {
		return out, err
	}
	out.Ledger = Base58(lk[:])
	out.Owner = Base58(ok[:])
	if out.ActiveStake, err = r.u64(); err != nil {
		return out, err
	}
	if out.PendingStake, err = r.u64(); err != nil {
		return out, err
	}
	if out.PendingMatureAt, err = r.i64(); err != nil {
		return out, err
	}
	debt, err := r.u128()
	if err != nil {
		return out, err
	}
	out.RewardDebtBtc = u128LEToBigInt(debt)
	if out.UnclaimedBtc, err = r.u64(); err != nil {
		return out, err
	}
	return out, r.done()
}

type WENMiningTreasuryStateAccount struct {
	Ledger         string
	BtcSolPending  uint64
	LpSolPending   uint64
	TotalBtcBought uint64
	TotalLpBurned  uint64
}

func DecodeWENMiningTreasuryState(data []byte) (WENMiningTreasuryStateAccount, error) {
	r, err := readWENMiningFrame(data, WENMiningMagicTreasuryState, WENMiningSpaceTreasuryState)
	if err != nil {
		return WENMiningTreasuryStateAccount{}, err
	}
	var out WENMiningTreasuryStateAccount
	lk, err := r.key()
	if err != nil {
		return out, err
	}
	out.Ledger = Base58(lk[:])
	if out.BtcSolPending, err = r.u64(); err != nil {
		return out, err
	}
	if out.LpSolPending, err = r.u64(); err != nil {
		return out, err
	}
	if out.TotalBtcBought, err = r.u64(); err != nil {
		return out, err
	}
	if out.TotalLpBurned, err = r.u64(); err != nil {
		return out, err
	}
	return out, r.done()
}

type WENMiningSessionStateAccount struct {
	Ledger         string
	Owner          string
	Reference      uint64
	StrategyRoot   string
	FirstSlot      uint64
	LastSlot       uint64
	ExpiresAt      int64
	MaxEntry       uint64
	MaxTurnover    uint64
	Available      uint64
	UsedTurnover   uint64
	Unsettled      uint64
	ReturnToBudget bool
	Stopped        bool
}

func DecodeWENMiningSessionState(data []byte) (WENMiningSessionStateAccount, error) {
	r, err := readWENMiningFrame(data, WENMiningMagicSessionState, WENMiningSpaceSessionState)
	if err != nil {
		return WENMiningSessionStateAccount{}, err
	}
	var out WENMiningSessionStateAccount
	lk, err := r.key()
	if err != nil {
		return out, err
	}
	ok, err := r.key()
	if err != nil {
		return out, err
	}
	out.Ledger = Base58(lk[:])
	out.Owner = Base58(ok[:])
	if out.Reference, err = r.u64(); err != nil {
		return out, err
	}
	rk, err := r.key()
	if err != nil {
		return out, err
	}
	out.StrategyRoot = fmt.Sprintf("%x", rk[:])
	if out.FirstSlot, err = r.u64(); err != nil {
		return out, err
	}
	if out.LastSlot, err = r.u64(); err != nil {
		return out, err
	}
	if out.ExpiresAt, err = r.i64(); err != nil {
		return out, err
	}
	if out.MaxEntry, err = r.u64(); err != nil {
		return out, err
	}
	if out.MaxTurnover, err = r.u64(); err != nil {
		return out, err
	}
	if out.Available, err = r.u64(); err != nil {
		return out, err
	}
	if out.UsedTurnover, err = r.u64(); err != nil {
		return out, err
	}
	if out.Unsettled, err = r.u64(); err != nil {
		return out, err
	}
	if out.ReturnToBudget, err = r.bool(); err != nil {
		return out, err
	}
	if out.Stopped, err = r.bool(); err != nil {
		return out, err
	}
	return out, r.done()
}

// WENMiningVestedBootstrapSat computes vested SAT matching leanVestedBootstrapSat in lean-v1-pda.mjs.
func WENMiningVestedBootstrapSat(totalSat uint64, phase uint8, graduatedAt, nowSec int64, vestingDuration uint32, tgeBps uint16) uint64 {
	if totalSat == 0 {
		return 0
	}
	if phase == 3 {
		return totalSat
	}
	if phase == 1 {
		if nowSec < graduatedAt {
			return 0
		}
		dur := int64(vestingDuration)
		if dur <= 0 {
			dur = 1
		}
		capped := uint64(tgeBps)
		if capped > 10_000 {
			capped = 10_000
		}
		totalBig := new(big.Int).SetUint64(totalSat)
		tge := new(big.Int).Mul(totalBig, new(big.Int).SetUint64(capped))
		tge.Div(tge, big.NewInt(10_000))
		elapsed := nowSec - graduatedAt
		if elapsed >= dur {
			return totalSat
		}
		linearPool := new(big.Int).Sub(totalBig, tge)
		vestedLinear := new(big.Int).Mul(linearPool, big.NewInt(elapsed))
		vestedLinear.Div(vestedLinear, big.NewInt(dur))
		vested := new(big.Int).Add(tge, vestedLinear)
		if vested.Cmp(totalBig) > 0 {
			return totalSat
		}
		return vested.Uint64()
	}
	return 0
}

// WENMiningClassifyOpenClose classifies an exact integer (openP2, closeP2) pair against dynamic
// innerBps/outerBps boundaries matching WEN's strict `<` upper-bound rule in mining-protocol-ledger.mjs.
func WENMiningClassifyOpenClose(openP2, closeP2 uint64, innerBps, outerBps uint16) (winningRange uint8, moveBps int, ok bool) {
	if openP2 == 0 {
		return 2, 0, false
	}
	inner := int64(innerBps)
	outer := int64(outerBps)
	if inner < 1 {
		inner = 5
	}
	if outer <= inner {
		outer = 20
	}
	o := new(big.Int).SetUint64(openP2)
	c := new(big.Int).SetUint64(closeP2)
	diff := new(big.Int).Sub(c, o)
	scaled := new(big.Int).Mul(diff, big.NewInt(10_000))

	negOuter := new(big.Int).Mul(big.NewInt(-outer), o)
	negInner := new(big.Int).Mul(big.NewInt(-inner), o)
	posInner := new(big.Int).Mul(big.NewInt(inner), o)
	posOuter := new(big.Int).Mul(big.NewInt(outer), o)

	switch {
	case scaled.Cmp(negOuter) < 0:
		winningRange = 0
	case scaled.Cmp(negInner) < 0:
		winningRange = 1
	case scaled.Cmp(posInner) < 0:
		winningRange = 2
	case scaled.Cmp(posOuter) < 0:
		winningRange = 3
	default:
		winningRange = 4
	}
	// Exact rounded integer bps: (diff * 10000 +/- open/2) / open
	half := new(big.Int).Rsh(new(big.Int).Set(o), 1)
	rounded := new(big.Int).Set(scaled)
	if rounded.Sign() >= 0 {
		rounded.Add(rounded, half)
	} else {
		rounded.Sub(rounded, half)
	}
	rounded.Quo(rounded, o)
	moveBps = int(rounded.Int64())
	return winningRange, moveBps, true
}

// DecodeSPLMintSupplyLE extracts the 8-byte little-endian circulating supply at offset 36..44 of an SPL Mint account.
func DecodeSPLMintSupplyLE(data []byte) (uint64, bool) {
	if len(data) < 44 {
		return 0, false
	}
	return binary.LittleEndian.Uint64(data[36:44]), true
}

// DecodeBPFProgramDataAddress extracts the ProgramData pubkey from a BPF Loader Upgradeable Program account.
func DecodeBPFProgramDataAddress(data []byte) (string, bool) {
	if len(data) < 36 || binary.LittleEndian.Uint32(data[0:4]) != 2 {
		return "", false
	}
	return Base58(data[4:36]), true
}

// DecodeBPFUpgradeAuthority extracts the optional upgrade authority pubkey from a BPF ProgramData account.
// Returns ("", true) when authority is explicitly revoked (immutable), and ("", false) if data is malformed.
func DecodeBPFUpgradeAuthority(data []byte) (authority string, known bool) {
	if len(data) < 13 || binary.LittleEndian.Uint32(data[0:4]) != 3 {
		return "", false
	}
	if data[12] == 0 {
		return "", true
	}
	if data[12] == 1 && len(data) >= 45 {
		return Base58(data[13:45]), true
	}
	return "", false
}

// Unused import safeguard if needed later.
var _ = bytes.Equal
