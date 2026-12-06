package onchain

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/bits"
	"strings"

	"filippo.io/edwards25519"
)

const (
	// Canonical Lean V1 (WEN mining) protocol constants matching token/sat freeze/mainnet-v1-rc1.
	WENMiningMagic                   = "LV1X"
	WENMiningVersion                 = 1
	WENMiningProtocolSchemaHash      = "76d3a86010f7e22a02006fdce70b79b7773dd2cd0f0462bef28548bbcb7d5d72"
	WENMiningMinCommitLamports       = uint64(10_000_000)
	WENMiningMinStakeAtoms           = uint64(1_000_000_000) // 1 SAT (9 decimals)
	WENMiningLifetimeSatAtoms        = uint64(30_000_000_000_000_000)
	WENMiningDefaultLPSolMin         = uint64(200_000_000_000)     // 200 SOL Balanced-A
	WENMiningDefaultLPSatMin         = uint64(200_000_000_000_000) // 200,000 WENSAT Balanced-A
	WENMiningDefaultBoostBudget      = uint64(400_000)             // 400,000 WENSAT boost pool
	WENMiningDefaultBoostMult        = uint16(24)                  // 24x bootstrap multiplier
	WENMiningBootstrapVestingSec     = uint32(2_592_000)           // 30d vest
	WENMiningDefaultTGEBps           = uint16(1000)                // 10% TGE
	WENMiningRoundIntervalSec        = int64(600)
	WENMiningOpenRoundWindowSec      = int64(30)
	WENMiningOpenRoundPublicDelaySec = int64(15)
	WENMiningSlotsPerYear            = uint64(52_560)
	WENMiningMaxShards               = 32
	WENMiningUnshardedShardID        = uint8(255)
	WENMiningPageEntries             = 8
	WENMiningMaxPagesPerShard        = 128
	WENMiningMaxUnshardedPages       = 768
	BPFLoaderUpgradeableID           = "BPFLoaderUpgradeab1e11111111111111111111111"
	SolanaTokenProgramID             = Token
	SolanaAssociatedTokenID          = AssociatedToken
	WENMiningDevnetELFBytes          = 642_624
	WENMiningMainnetELFBytes         = 644_896

	// Pinned Devnet (Release & Live 24/7 QA) & Zero-Pyth Mainnet ELF metadata (Mainnet addresses come from signed manifest).
	WENMiningDevnetProgramID        = "WAcbznz9veHLEU4qup2eqvwQcGzLeV7hYvAtfaQTrVY"
	WENMiningDevnetProgramDataID    = "6YHn2R8rauQs5JT1ACd6oyrZ5PsJ2SKEP6oZLdvx1S7z"
	WENMiningDevnetLedgerID         = "DXYmEs4veeHR5sFXMdnsfmrjL3gEuGhuawcQwxgb5V46"
	WENMiningDevnetBTCMint          = "2bBh5wMSYniLm8jpH9JtR4sxw4BCx7Q2q2AkX2FmGsd9"
	WENMiningDevnetELFSHA256        = "0f1a356ce4960f2fa50d3792f79eb41c9a1e8c4f94f1ccf94c81ebef8e44bb46"
	WENMiningDevnetVendorELFSHA256  = "0f1a356ce4960f2fa50d3792f79eb41c9a1e8c4f94f1ccf94c81ebef8e44bb46"
	WENMiningDevnetQAProgramID      = "2p7AcpX49n6rMxqj2T9iDk4ANUF5w3eDC8LAdmSv6WpG"
	WENMiningDevnetQAProgramDataID  = "5XTGYV2SSDS1qep871JxTzRkMwYmt3VrBkUco4uUGdfN"
	WENMiningDevnetQALedgerID       = "HpQ6rcRaCX1d6Top4wwqARHa6uDyuwT2tfuMDTDa1ZeR"
	WENMiningDevnetQAMint           = "9MruTUbDQZ8aMWZYnhvoLS6M7nhfkiZtCjHveyxZbLLo"
	WENMiningDevnetQABTCMint        = "9Hqm6M2sm42y3Wg6YgYWyPPdQNNMnZDQ9JET5oiQ4B7x"
	WENMiningDevnetQAELFBytes       = 641_656
	WENMiningDevnetQAELFSHA256      = "c53da714c399c1c76d5582eeb7c5c4178c24219be6a9926e3652a6a815215029"
	WENMiningMainnetELFSHA256       = "260e34771cdad30e0cb8d86aa19c7145bee9b0b295f39b62645514896cfd34c6"
	WENMiningMainnetVendorELFSHA256 = "260e34771cdad30e0cb8d86aa19c7145bee9b0b295f39b62645514896cfd34c6"
	WENMiningMainnetBTCMint         = "cbbtcf3aa214zXHbiAZQwf4122FBYbraNdFqgw4iMij"

	// Mainnet remains intentionally empty until unlocked via signed manifest + BPF check + owner step-up.
	WENMiningMainnetProgramID = ""
)

// Canonical LEAN_IX_TAGS matching wen/vendor/satcoin-mining-v2/lean-v1-pda.mjs.
const (
	WENMiningTagInitialize               uint8 = 0
	WENMiningTagOpenRound                uint8 = 4
	WENMiningTagCommit                   uint8 = 5
	WENMiningTagCommitFromSession        uint8 = 6
	WENMiningTagRevealBatch              uint8 = 7
	WENMiningTagSubmitPriceWindow        uint8 = 8
	WENMiningTagBeginSettlement          uint8 = 9
	WENMiningTagFinishSettlement         uint8 = 12
	WENMiningTagClaimSolBatch            uint8 = 13
	WENMiningTagClaimSat                 uint8 = 14
	WENMiningTagClaimBtc                 uint8 = 16
	WENMiningTagReclaimLp                uint8 = 17
	WENMiningTagCloseNonce               uint8 = 18
	WENMiningTagClosePage                uint8 = 19
	WENMiningTagCloseRound               uint8 = 20
	WENMiningTagStake                    uint8 = 21
	WENMiningTagActivateStake            uint8 = 22
	WENMiningTagClaimStakingReward       uint8 = 25
	WENMiningTagUnstake                  uint8 = 26
	WENMiningTagOpenSession              uint8 = 30
	WENMiningTagDepositSession           uint8 = 31
	WENMiningTagStopSession              uint8 = 32
	WENMiningTagCloseSession             uint8 = 33
	WENMiningTagCommitToShard            uint8 = 35
	WENMiningTagCommitFromSessionToShard uint8 = 36
	WENMiningTagRevealPageBatch          uint8 = 37
	WENMiningTagMergeShardsBatch         uint8 = 38
	WENMiningTagOpenShardedRound         uint8 = 39
	WENMiningTagScanPagesBatch           uint8 = 40
	WENMiningTagAllocatePagesBatch       uint8 = 41
	WENMiningTagClaimShardSolBatch       uint8 = 42
	WENMiningTagClaimShardSat            uint8 = 43
	WENMiningTagClaimShardBtc            uint8 = 44
	WENMiningTagReclaimShardLp           uint8 = 45
	WENMiningTagCloseShardPage           uint8 = 46
	WENMiningTagCloseShard               uint8 = 47
	WENMiningTagClaimSatBatch            uint8 = 52
	WENMiningTagClaimBtcBatch            uint8 = 53
	WENMiningTagOpenRoundWithRanges      uint8 = 54
)

// FindProgramAddress derives a canonical Solana off-curve PDA from seeds.
func FindProgramAddress(programID string, seeds ...[]byte) (string, byte, error) {
	prog, err := Key(programID)
	if err != nil {
		return "", 0, err
	}
	if len(seeds) > 16 {
		return "", 0, errors.New("too many PDA seeds")
	}
	for _, s := range seeds {
		if len(s) > 32 {
			return "", 0, errors.New("PDA seed exceeds 32 bytes")
		}
	}
	const pdaMarker = "ProgramDerivedAddress"
	for bump := 255; bump >= 0; bump-- {
		h := sha256.New()
		for _, s := range seeds {
			_, _ = h.Write(s)
		}
		_, _ = h.Write([]byte{byte(bump)})
		_, _ = h.Write(prog)
		_, _ = h.Write([]byte(pdaMarker))
		sum := h.Sum(nil)
		if _, err := new(edwards25519.Point).SetBytes(sum); err != nil {
			return Base58(sum), byte(bump), nil
		}
	}
	return "", 0, errors.New("PDA derivation exhausted bumps")
}

func u64LEBytes(v uint64) []byte {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	return b[:]
}

func u32LEBytes(v uint32) []byte {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	return b[:]
}

func i64LEBytes(v int64) []byte {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(v))
	return b[:]
}

// WENMiningRuntimePDA derives findProgramAddress(["lv1-runtime", ledger], program).
func WENMiningRuntimePDA(programID, ledgerID string) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-runtime"), l)
	return addr, err
}

// WENMiningMintPDA derives findProgramAddress(["lv1-mint", ledger], program).
func WENMiningMintPDA(programID, ledgerID string) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-mint"), l)
	return addr, err
}

// WENMiningIssuancePDA derives findProgramAddress(["lv1-issuance", ledger], program).
func WENMiningIssuancePDA(programID, ledgerID string) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-issuance"), l)
	return addr, err
}

// WENMiningRoundPDA derives findProgramAddress(["lv1-round", ledger, u64le(slot)], program).
func WENMiningRoundPDA(programID, ledgerID string, slot uint64) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-round"), l, u64LEBytes(slot))
	return addr, err
}

// WENMiningPagePDA derives findProgramAddress(["lv1-page", round, u32le(page)], program).
func WENMiningPagePDA(programID, roundAddr string, page uint32) (string, error) {
	rk, err := Key(roundAddr)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-page"), rk, u32LEBytes(page))
	return addr, err
}

// WENMiningShardPDA derives findProgramAddress(["lv1-shard", round, shardId], program).
func WENMiningShardPDA(programID, roundAddr string, shardID uint8) (string, error) {
	if int(shardID) >= WENMiningMaxShards {
		return "", errors.New("invalid WEN mining shard id")
	}
	rk, err := Key(roundAddr)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-shard"), rk, []byte{shardID})
	return addr, err
}

// WENMiningShardPagePDA derives findProgramAddress(["lv1-spage", round, shardId, u32le(page)], program).
func WENMiningShardPagePDA(programID, roundAddr string, shardID uint8, page uint32) (string, error) {
	if int(shardID) >= WENMiningMaxShards {
		return "", errors.New("invalid WEN mining shard id")
	}
	rk, err := Key(roundAddr)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-spage"), rk, []byte{shardID}, u32LEBytes(page))
	return addr, err
}

// WENMiningNoncePDA derives findProgramAddress(["lv1-nonce", round, owner, u64le(group)], program).
func WENMiningNoncePDA(programID, roundAddr, owner string, group uint64) (string, error) {
	rk, err := Key(roundAddr)
	if err != nil {
		return "", err
	}
	ok, err := Key(owner)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-nonce"), rk, ok, u64LEBytes(group))
	return addr, err
}

// WENMiningSessionPDA derives findProgramAddress(["lv1-session", ledger, owner, u64le(reference)], program).
func WENMiningSessionPDA(programID, ledgerID, owner string, reference uint64) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	ok, err := Key(owner)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-session"), l, ok, u64LEBytes(reference))
	return addr, err
}

// WENMiningMinerBTCVaultPDA derives findProgramAddress(["lv1-miner-btc", ledger], program).
func WENMiningMinerBTCVaultPDA(programID, ledgerID string) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-miner-btc"), l)
	return addr, err
}

// WENMiningStakingStatePDA derives findProgramAddress(["lv1-staking", ledger], program).
func WENMiningStakingStatePDA(programID, ledgerID string) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-staking"), l)
	return addr, err
}

// WENMiningStakingVaultPDA derives findProgramAddress(["lv1-stake-vault", ledger], program).
func WENMiningStakingVaultPDA(programID, ledgerID string) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-stake-vault"), l)
	return addr, err
}

// WENMiningStakingBTCVaultPDA derives findProgramAddress(["lv1-stake-btc-vault", ledger], program).
func WENMiningStakingBTCVaultPDA(programID, ledgerID string) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-stake-btc-vault"), l)
	return addr, err
}

// WENMiningStakePositionPDA derives findProgramAddress(["lv1-stake-pos", ledger, owner], program).
func WENMiningStakePositionPDA(programID, ledgerID, owner string) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	ok, err := Key(owner)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-stake-pos"), l, ok)
	return addr, err
}

// WENMiningTreasuryStatePDA derives findProgramAddress(["lv1-treasury", ledger], program).
func WENMiningTreasuryStatePDA(programID, ledgerID string) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-treasury"), l)
	return addr, err
}

// WENMiningTreasuryBTCVaultPDA derives findProgramAddress(["lv1-treasury-btc", ledger], program).
func WENMiningTreasuryBTCVaultPDA(programID, ledgerID string) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-treasury-btc"), l)
	return addr, err
}

// WENMiningYearPDA derives findProgramAddress(["lv1-year", ledger, u64le(year)], program).
func WENMiningYearPDA(programID, ledgerID string, year uint64) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-year"), l, u64LEBytes(year))
	return addr, err
}

// WENMiningGovernanceConfigPDA derives findProgramAddress(["lv1-gov", ledger], program).
func WENMiningGovernanceConfigPDA(programID, ledgerID string) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-gov"), l)
	return addr, err
}

// WENMiningLPSolPDA derives findProgramAddress(["lv1-lp-sol", ledger], program).
func WENMiningLPSolPDA(programID, ledgerID string) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-lp-sol"), l)
	return addr, err
}

// WENMiningLPSatPDA derives findProgramAddress(["lv1-lp-sat", ledger], program).
func WENMiningLPSatPDA(programID, ledgerID string) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-lp-sat"), l)
	return addr, err
}

// WENMiningLPOwnerPDA derives findProgramAddress(["lv1-lp-owner", ledger], program).
func WENMiningLPOwnerPDA(programID, ledgerID string) (string, error) {
	l, err := Key(ledgerID)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(programID, []byte("lv1-lp-owner"), l)
	return addr, err
}

// WENMiningAssociatedTokenAddress derives the SPL Associated Token Account PDA for (owner, mint).
func WENMiningAssociatedTokenAddress(owner, mint string) (string, error) {
	return TokenAccount(owner, mint)
}

// BPFLoaderProgramDataPDA derives the Upgradeable BPF Loader ProgramData address for programID.
func BPFLoaderProgramDataPDA(programID string) (string, error) {
	pk, err := Key(programID)
	if err != nil {
		return "", err
	}
	addr, _, err := FindProgramAddress(BPFLoaderUpgradeableID, pk)
	return addr, err
}

// VerifyBPFLoaderProgramDataHeader validates the BPF Loader Upgradeable program account
// pointer, owners, 45-byte ProgramData header discriminator, and upgrade authority policy,
// returning (deploymentSlot, upgradeAuthority, nil). Safe to use with dataSlice(0, 45).
func VerifyBPFLoaderProgramDataHeader(
	programID string,
	progAcctOwner, progAcctData, progDataAcctOwner, progDataHeader []byte,
	allowedAuthorities []string,
	allowImmutable bool,
) (uint64, string, error) {
	loaderKey, _ := Key(BPFLoaderUpgradeableID)
	expectedDataAddr, err := BPFLoaderProgramDataPDA(programID)
	if err != nil {
		return 0, "", err
	}
	expectedDataKey, _ := Key(expectedDataAddr)
	if !bytes.Equal(progAcctOwner, loaderKey) || !bytes.Equal(progDataAcctOwner, loaderKey) {
		return 0, "", errors.New("BPF loader owner mismatch")
	}
	if len(progAcctData) != 36 || binary.LittleEndian.Uint32(progAcctData[:4]) != 2 || !bytes.Equal(progAcctData[4:36], expectedDataKey) {
		return 0, "", errors.New("BPF loader program account pointer mismatch")
	}
	if len(progDataHeader) < 45 || binary.LittleEndian.Uint32(progDataHeader[:4]) != 3 {
		return 0, "", errors.New("BPF loader programdata account invalid")
	}
	deploymentSlot := binary.LittleEndian.Uint64(progDataHeader[4:12])
	hasAuth := progDataHeader[12]
	upgradeAuthority := ""
	switch hasAuth {
	case 0:
		if !allowImmutable {
			return 0, "", errors.New("immutable BPF program forbidden by policy")
		}
	case 1:
		upgradeAuthority = Base58(progDataHeader[13:45])
		if len(allowedAuthorities) > 0 {
			matched := false
			for _, a := range allowedAuthorities {
				if strings.TrimSpace(a) == upgradeAuthority {
					matched = true
					break
				}
			}
			if !matched {
				return 0, "", fmt.Errorf("BPF upgrade authority %s not in allowlist", upgradeAuthority)
			}
		}
	default:
		return 0, "", fmt.Errorf("invalid BPF upgrade authority option byte %d", hasAuth)
	}
	return deploymentSlot, upgradeAuthority, nil
}

// VerifyBPFLoaderProgramDataPrefix validates BPF Loader Upgradeable account state,
// upgrade authority, zero-padded executable ELF prefix [45 : 45+expectedBytes] SHA-256,
// and trailing zero bytes. When expectedBytes <= 0, hashes the full data[45:] slice.
func VerifyBPFLoaderProgramDataPrefix(
	programID string,
	progAcctOwner, progAcctData, progDataAcctOwner, progDataAcctData []byte,
	expectedBytes int,
	expectedSHA256 string,
	allowedAuthorities []string,
	allowImmutable bool,
) (uint64, string, error) {
	if len(progDataAcctData) <= 45 || len(progDataAcctData) > 10*1024*1024 {
		return 0, "", errors.New("BPF loader programdata account invalid")
	}
	deploymentSlot, upgradeAuthority, err := VerifyBPFLoaderProgramDataHeader(
		programID, progAcctOwner, progAcctData, progDataAcctOwner, progDataAcctData[:45],
		allowedAuthorities, allowImmutable,
	)
	if err != nil {
		return 0, "", err
	}
	elfSlice := progDataAcctData[45:]
	if expectedBytes > 0 {
		if len(elfSlice) < expectedBytes {
			return 0, "", fmt.Errorf("BPF ELF truncated: have %d need >= %d bytes", len(elfSlice), expectedBytes)
		}
		for _, tailByte := range elfSlice[expectedBytes:] {
			if tailByte != 0 {
				return 0, "", errors.New("BPF ELF trailing bytes are not zero-padded")
			}
		}
		elfSlice = elfSlice[:expectedBytes]
	}
	sum := sha256.Sum256(elfSlice)
	got := hex.EncodeToString(sum[:])
	want := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if want == "" || got != want {
		return 0, "", fmt.Errorf("BPF ELF SHA-256 mismatch: got %s want %s", got, want)
	}
	return deploymentSlot, upgradeAuthority, nil
}

// VerifyBPFLoaderProgramData validates BPF Loader Upgradeable account state and deployed ELF SHA-256.
func VerifyBPFLoaderProgramData(programID string, progAcctOwner, progAcctData, progDataAcctOwner, progDataAcctData []byte, expectedSHA256 string) error {
	_, _, err := VerifyBPFLoaderProgramDataPrefix(
		programID, progAcctOwner, progAcctData, progDataAcctOwner, progDataAcctData,
		0, expectedSHA256, nil, true,
	)
	return err
}

// WENMiningCommitmentHash computes SHA-256("lv1-commit-v1"||program||ledger||slot||owner||amount||nonce||selection||salt).
func WENMiningCommitmentHash(programID, ledgerID string, slot uint64, owner string, amount, nonce uint64, selection uint8, salt [32]byte) ([32]byte, error) {
	var zero [32]byte
	if selection > 4 {
		return zero, errors.New("WEN mining selection must be 0..4")
	}
	pk, err := Key(programID)
	if err != nil {
		return zero, err
	}
	lk, err := Key(ledgerID)
	if err != nil {
		return zero, err
	}
	ok, err := Key(owner)
	if err != nil {
		return zero, err
	}
	h := sha256.New()
	_, _ = h.Write([]byte("lv1-commit-v1"))
	_, _ = h.Write(pk)
	_, _ = h.Write(lk)
	_, _ = h.Write(u64LEBytes(slot))
	_, _ = h.Write(ok)
	_, _ = h.Write(u64LEBytes(amount))
	_, _ = h.Write(u64LEBytes(nonce))
	_, _ = h.Write([]byte{selection})
	_, _ = h.Write(salt[:])
	copy(zero[:], h.Sum(nil))
	return zero, nil
}

// WENMiningCommitParams specifies an unsharded or sharded WEN mining commit transaction.
type WENMiningCommitParams struct {
	ProgramID            string
	LedgerID             string
	Owner                [32]byte
	Blockhash            [32]byte
	Slot                 uint64
	ShardID              uint8 // WENMiningUnshardedShardID (255) for unsharded, 0..31 for sharded
	EntryIndex           uint32
	Amount               uint64
	Nonce                uint64
	Commitment           [32]byte
	PrependOpenRound     bool
	GovernanceConfigAddr string
	ComputeCU            uint32
	MicroLam             uint64
}

// WENMiningOpenRoundParams builds OpenRound (Tag 4) or OpenRoundWithRanges (Tag 54).
type WENMiningOpenRoundParams struct {
	ProgramID            string
	LedgerID             string
	Payer                [32]byte
	Blockhash            [32]byte
	Slot                 uint64
	ShardCount           uint8
	InnerBps             uint16
	OuterBps             uint16
	GovernanceConfigAddr string
	ComputeCU            uint32
	MicroLam             uint64
}

// WENMiningClaimSolParams claims settled SOL winnings from a single round page.
type WENMiningClaimSolParams struct {
	ProgramID    string
	LedgerID     string
	FeePayer     [32]byte
	Destination  [32]byte
	Destinations [][32]byte // Optional per-bit destinations matching popcount(EntriesMask); defaults to repeating Destination
	Blockhash    [32]byte
	Slot         uint64
	ShardID      uint8
	Page         uint32
	EntriesMask  uint8
	ComputeCU    uint32
	MicroLam     uint64
}

// WENMiningSessionParams creates, stops, or closes an on-chain session PDA.
type WENMiningSessionParams struct {
	ProgramID      string
	LedgerID       string
	Owner          [32]byte
	Blockhash      [32]byte
	Reference      uint64
	StrategyRoot   [32]byte
	FirstSlot      uint64
	LastSlot       uint64
	ExpiresAt      int64
	MaxEntry       uint64
	MaxTurnover    uint64
	ReturnToBudget bool
	Deposit        uint64
	Action         string // open | stop | close
	ComputeCU      uint32
	MicroLam       uint64
}

type legacyAccountSpec struct {
	key        [32]byte
	isSigner   bool
	isWritable bool
}

type legacyIxSpec struct {
	program  [32]byte
	accounts []int
	data     []byte
}

func appendComputeBudgetIxs(specs *[]legacyIxSpec, addKey func([32]byte, bool, bool) int, cuLimit uint32, microLamports uint64) {
	if cuLimit == 0 {
		cuLimit = 200_000
	}
	cbRaw, _ := Key(Compute)
	var cb [32]byte
	copy(cb[:], cbRaw)
	setCU := make([]byte, 5)
	setCU[0] = 2
	binary.LittleEndian.PutUint32(setCU[1:5], cuLimit)
	_ = addKey(cb, false, false)
	*specs = append(*specs, legacyIxSpec{program: cb, data: setCU})
	if microLamports > 0 {
		setPrice := make([]byte, 9)
		setPrice[0] = 3
		binary.LittleEndian.PutUint64(setPrice[1:9], microLamports)
		*specs = append(*specs, legacyIxSpec{program: cb, data: setPrice})
	}
}

func encodeLegacyMessage(feePayer [32]byte, blockhash [32]byte, keysIn []legacyAccountSpec, ixs []legacyIxSpec) ([]byte, error) {
	// Canonical Solana legacy account ordering:
	// 1. writable signers (feePayer first)
	// 2. readonly signers
	// 3. writable non-signers
	// 4. readonly non-signers
	var wSign, roSign, wNon, roNon []legacyAccountSpec
	for _, k := range keysIn {
		switch {
		case k.isSigner && k.isWritable:
			wSign = append(wSign, k)
		case k.isSigner && !k.isWritable:
			roSign = append(roSign, k)
		case !k.isSigner && k.isWritable:
			wNon = append(wNon, k)
		default:
			roNon = append(roNon, k)
		}
	}
	if len(wSign) == 0 || wSign[0].key != feePayer {
		return nil, errors.New("fee payer must be writable signer #0")
	}
	ordered := make([]legacyAccountSpec, 0, len(keysIn))
	ordered = append(ordered, wSign...)
	ordered = append(ordered, roSign...)
	ordered = append(ordered, wNon...)
	ordered = append(ordered, roNon...)
	if len(ordered) > 48 {
		return nil, errors.New("WEN mining legacy message exceeds 48 accounts")
	}
	idxByKey := make(map[[32]byte]byte, len(ordered))
	for i, k := range ordered {
		idxByKey[k.key] = byte(i)
	}
	numReq := byte(len(wSign) + len(roSign))
	numROSign := byte(len(roSign))
	numROUnsigned := byte(len(roNon))

	var msg []byte
	msg = append(msg, numReq, numROSign, numROUnsigned)
	msg = append(msg, short(len(ordered))...)
	for _, k := range ordered {
		msg = append(msg, k.key[:]...)
	}
	msg = append(msg, blockhash[:]...)
	msg = append(msg, short(len(ixs))...)
	for _, ix := range ixs {
		progIdx, ok := idxByKey[ix.program]
		if !ok {
			return nil, errors.New("missing program key in account table")
		}
		msg = append(msg, progIdx)
		msg = append(msg, short(len(ix.accounts))...)
		for _, rawPos := range ix.accounts {
			acctIdx := idxByKey[keysIn[rawPos].key]
			msg = append(msg, acctIdx)
		}
		msg = append(msg, short(len(ix.data))...)
		msg = append(msg, ix.data...)
	}
	if len(msg)+65 > 1232 {
		return nil, errors.New("WEN mining message exceeds 1232 bytes")
	}
	return msg, nil
}

func encodeV0MessageWithALT(
	feePayer [32]byte,
	blockhash [32]byte,
	keysIn []legacyAccountSpec,
	ixs []legacyIxSpec,
	alts []AddressLookupTable,
) ([]byte, error) {
	if len(alts) == 0 {
		return encodeLegacyMessage(feePayer, blockhash, keysIn, ixs)
	}
	if err := validateAddressLookupTables(alts); err != nil {
		return nil, err
	}
	var wSign, roSign, wNon, roNon []legacyAccountSpec
	progKeys := make(map[[32]byte]bool)
	for _, ix := range ixs {
		progKeys[ix.program] = true
	}
	for _, k := range keysIn {
		switch {
		case k.isSigner && k.isWritable:
			wSign = append(wSign, k)
		case k.isSigner && !k.isWritable:
			roSign = append(roSign, k)
		case !k.isSigner && k.isWritable:
			wNon = append(wNon, k)
		default:
			roNon = append(roNon, k)
		}
	}
	if len(wSign) == 0 || wSign[0].key != feePayer {
		return nil, errors.New("fee payer must be writable signer #0")
	}

	type altEntry struct {
		tableKey [32]byte
		wIdx     []byte
		wKeys    [][32]byte
		roIdx    []byte
		roKeys   [][32]byte
	}
	specByKey := make(map[[32]byte]legacyAccountSpec, len(keysIn))
	for _, k := range keysIn {
		specByKey[k.key] = k
	}
	assigned := make(map[[32]byte]bool)
	usedALTs := make([]altEntry, 0, len(alts))
	for _, tbl := range alts {
		tk, err := mustKey32(tbl.AccountKey)
		if err != nil {
			return nil, fmt.Errorf("invalid ALT key: %w", err)
		}
		ent := altEntry{tableKey: tk}
		for pos, addr := range tbl.Addresses {
			pk, err := mustKey32(addr)
			if err != nil {
				continue
			}
			sp, used := specByKey[pk]
			if !used || sp.isSigner || progKeys[pk] || assigned[pk] {
				continue
			}
			assigned[pk] = true
			if sp.isWritable {
				ent.wIdx = append(ent.wIdx, byte(pos))
				ent.wKeys = append(ent.wKeys, pk)
			} else {
				ent.roIdx = append(ent.roIdx, byte(pos))
				ent.roKeys = append(ent.roKeys, pk)
			}
		}
		if len(ent.wIdx) > 0 || len(ent.roIdx) > 0 {
			usedALTs = append(usedALTs, ent)
		}
	}
	if len(usedALTs) == 0 {
		return encodeLegacyMessage(feePayer, blockhash, keysIn, ixs)
	}

	var staticKeys []legacyAccountSpec
	staticKeys = append(staticKeys, wSign...)
	staticKeys = append(staticKeys, roSign...)
	for _, k := range wNon {
		if !assigned[k.key] {
			staticKeys = append(staticKeys, k)
		}
	}
	staticROStart := len(staticKeys)
	for _, k := range roNon {
		if !assigned[k.key] {
			staticKeys = append(staticKeys, k)
		}
	}
	if len(staticKeys) > 48 {
		return nil, errors.New("WEN mining v0 static accounts exceed 48")
	}

	idxByKey := make(map[[32]byte]byte, len(keysIn))
	for i, k := range staticKeys {
		idxByKey[k.key] = byte(i)
	}
	nextIdx := len(staticKeys)
	for _, ent := range usedALTs {
		for _, k := range ent.wKeys {
			if nextIdx >= 255 {
				return nil, errors.New("WEN mining v0 exceeds 255 total accounts")
			}
			idxByKey[k] = byte(nextIdx)
			nextIdx++
		}
	}
	for _, ent := range usedALTs {
		for _, k := range ent.roKeys {
			if nextIdx >= 255 {
				return nil, errors.New("WEN mining v0 exceeds 255 total accounts")
			}
			idxByKey[k] = byte(nextIdx)
			nextIdx++
		}
	}

	numReq := byte(len(wSign) + len(roSign))
	numROSign := byte(len(roSign))
	numROUnsigned := byte(len(staticKeys) - staticROStart)

	var msg []byte
	msg = append(msg, 0x80, numReq, numROSign, numROUnsigned)
	msg = append(msg, short(len(staticKeys))...)
	for _, k := range staticKeys {
		msg = append(msg, k.key[:]...)
	}
	msg = append(msg, blockhash[:]...)
	msg = append(msg, short(len(ixs))...)
	for _, ix := range ixs {
		progIdx, ok := idxByKey[ix.program]
		if !ok {
			return nil, errors.New("missing program key in v0 account table")
		}
		msg = append(msg, progIdx)
		msg = append(msg, short(len(ix.accounts))...)
		for _, rawPos := range ix.accounts {
			acctIdx, ok := idxByKey[keysIn[rawPos].key]
			if !ok {
				return nil, errors.New("missing instruction account key in v0 table")
			}
			msg = append(msg, acctIdx)
		}
		msg = append(msg, short(len(ix.data))...)
		msg = append(msg, ix.data...)
	}
	msg = append(msg, short(len(usedALTs))...)
	for _, ent := range usedALTs {
		msg = append(msg, ent.tableKey[:]...)
		msg = append(msg, short(len(ent.wIdx))...)
		msg = append(msg, ent.wIdx...)
		msg = append(msg, short(len(ent.roIdx))...)
		msg = append(msg, ent.roIdx...)
	}
	if len(msg)+65 > 1232 {
		return nil, errors.New("WEN mining v0 message exceeds 1232 bytes")
	}
	return msg, nil
}

func mustKey32(b58 string) ([32]byte, error) {
	var out [32]byte
	raw, err := Key(b58)
	if err != nil {
		return out, err
	}
	copy(out[:], raw)
	return out, nil
}

// wenMiningIxPrefix returns a buffer initialized with the canonical 5-byte "LV1X\x01" header + 1-byte tag.
func wenMiningIxPrefix(tag uint8, payloadCap int) []byte {
	buf := make([]byte, 0, 6+payloadCap)
	return append(buf, 'L', 'V', '1', 'X', WENMiningVersion, tag)
}

// WENMiningCommitLeg describes one range commit instruction inside an atomic multi-range Commit tx.
type WENMiningCommitLeg struct {
	EntryIndex uint32
	Amount     uint64
	Nonce      uint64
	Commitment [32]byte
}

// WENMiningCommitBatchParams packs 1..5 WEN mining range commits into one atomic Solana legacy tx.
type WENMiningCommitBatchParams struct {
	ProgramID            string
	LedgerID             string
	Owner                [32]byte
	Blockhash            [32]byte
	Slot                 uint64
	ShardID              uint8
	Legs                 []WENMiningCommitLeg
	PrependOpenRound     bool
	GovernanceConfigAddr string
	ComputeCU            uint32
	MicroLam             uint64
}

func appendWENMiningOpenRoundIx(
	ixs *[]legacyIxSpec,
	addKey func([32]byte, bool, bool) int,
	programID, ledgerID string,
	progPK [32]byte,
	iRT, iRK, iPayer, iSys int,
	slot uint64,
	tag uint8,
	shardCount uint8,
	innerBps, outerBps uint16,
	govAddr string,
) error {
	year := slot / WENMiningSlotsPerYear
	ykAddr, err := WENMiningYearPDA(programID, ledgerID, year)
	if err != nil {
		return err
	}
	skAddr, err := WENMiningStakingStatePDA(programID, ledgerID)
	if err != nil {
		return err
	}
	ykPK, err := mustKey32(ykAddr)
	if err != nil {
		return err
	}
	skPK, err := mustKey32(skAddr)
	if err != nil {
		return err
	}
	iYK := addKey(ykPK, false, true)
	iSK := addKey(skPK, false, false)
	accts := []int{iRT, iYK, iRK, iSK, iPayer, iSys}
	if cleanGov := strings.TrimSpace(govAddr); cleanGov != "" {
		govPK, err := mustKey32(cleanGov)
		if err != nil {
			return err
		}
		iGov := addKey(govPK, false, false)
		accts = append(accts, iGov)
	}
	var data []byte
	switch tag {
	case WENMiningTagOpenRound:
		data = wenMiningIxPrefix(WENMiningTagOpenRound, 8)
		data = append(data, u64LEBytes(slot)...)
	case WENMiningTagOpenShardedRound:
		if shardCount == 0 || int(shardCount) > WENMiningMaxShards {
			return fmt.Errorf("invalid sharded open shardCount %d (must be 1..32)", shardCount)
		}
		data = wenMiningIxPrefix(WENMiningTagOpenShardedRound, 8+1)
		data = append(data, u64LEBytes(slot)...)
		data = append(data, shardCount)
	case WENMiningTagOpenRoundWithRanges:
		if int(shardCount) > WENMiningMaxShards {
			return fmt.Errorf("invalid shardCount %d", shardCount)
		}
		if (innerBps == 0) != (outerBps == 0) {
			return fmt.Errorf("invalid range bounds inner=%d outer=%d", innerBps, outerBps)
		}
		if innerBps > 0 {
			if err := validateWENMiningRangeBounds(innerBps, outerBps); err != nil {
				return err
			}
		}
		data = wenMiningIxPrefix(WENMiningTagOpenRoundWithRanges, 8+1+2+2)
		data = append(data, u64LEBytes(slot)...)
		data = append(data, shardCount)
		var b2 [2]byte
		binary.LittleEndian.PutUint16(b2[:], innerBps)
		data = append(data, b2[:]...)
		binary.LittleEndian.PutUint16(b2[:], outerBps)
		data = append(data, b2[:]...)
	default:
		return fmt.Errorf("unsupported open round tag %d", tag)
	}
	*ixs = append(*ixs, legacyIxSpec{
		program:  progPK,
		accounts: accts,
		data:     data,
	})
	return nil
}

// BuildWENMiningOpenRoundMessage builds a standalone OpenRound (Tag 4) Solana legacy tx message.
func BuildWENMiningOpenRoundMessage(p WENMiningOpenRoundParams) ([]byte, error) {
	return buildWENMiningOpenRoundMessageWithTag(p, WENMiningTagOpenRound)
}

// BuildWENMiningOpenShardedRoundMessage builds a standalone OpenShardedRound (Tag 39) tx message.
func BuildWENMiningOpenShardedRoundMessage(p WENMiningOpenRoundParams) ([]byte, error) {
	return buildWENMiningOpenRoundMessageWithTag(p, WENMiningTagOpenShardedRound)
}

// BuildWENMiningOpenRoundWithRangesMessage builds OpenRoundWithRanges (Tag 54).
func BuildWENMiningOpenRoundWithRangesMessage(p WENMiningOpenRoundParams) ([]byte, error) {
	return buildWENMiningOpenRoundMessageWithTag(p, WENMiningTagOpenRoundWithRanges)
}

func buildWENMiningOpenRoundMessageWithTag(p WENMiningOpenRoundParams, tag uint8) ([]byte, error) {
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)
	sysPK, _ := mustKey32(System)

	var specs []legacyAccountSpec
	posMap := map[[32]byte]int{}
	addKey := func(k [32]byte, signer, writable bool) int {
		if idx, ok := posMap[k]; ok {
			if signer {
				specs[idx].isSigner = true
			}
			if writable {
				specs[idx].isWritable = true
			}
			return idx
		}
		posMap[k] = len(specs)
		specs = append(specs, legacyAccountSpec{key: k, isSigner: signer, isWritable: writable})
		return len(specs) - 1
	}

	iPayer := addKey(p.Payer, true, true)
	var ixs []legacyIxSpec
	appendComputeBudgetIxs(&ixs, addKey, p.ComputeCU, p.MicroLam)

	iRT := addKey(rtPK, false, true)
	iRK := addKey(rkPK, false, true)
	iSys := addKey(sysPK, false, false)
	_ = addKey(progPK, false, false)
	if err := appendWENMiningOpenRoundIx(&ixs, addKey, p.ProgramID, p.LedgerID, progPK, iRT, iRK, iPayer, iSys, p.Slot, tag, p.ShardCount, p.InnerBps, p.OuterBps, p.GovernanceConfigAddr); err != nil {
		return nil, err
	}
	return encodeLegacyMessage(p.Payer, p.Blockhash, specs, ixs)
}

// BuildWENMiningCommitMessage builds an unsharded (Tag 5) or sharded (Tag 35) WEN mining Commit message.
func BuildWENMiningCommitMessage(p WENMiningCommitParams) ([]byte, error) {
	return BuildWENMiningCommitBatchMessage(WENMiningCommitBatchParams{
		ProgramID:            p.ProgramID,
		LedgerID:             p.LedgerID,
		Owner:                p.Owner,
		Blockhash:            p.Blockhash,
		Slot:                 p.Slot,
		ShardID:              p.ShardID,
		PrependOpenRound:     p.PrependOpenRound,
		GovernanceConfigAddr: p.GovernanceConfigAddr,
		Legs: []WENMiningCommitLeg{{
			EntryIndex: p.EntryIndex,
			Amount:     p.Amount,
			Nonce:      p.Nonce,
			Commitment: p.Commitment,
		}},
		ComputeCU: p.ComputeCU,
		MicroLam:  p.MicroLam,
	})
}

// BuildWENMiningCommitBatchMessage builds 1..5 unsharded (Tag 5) or sharded (Tag 35) commit
// instructions inside a single atomic legacy Solana transaction message.
func BuildWENMiningCommitBatchMessage(p WENMiningCommitBatchParams) ([]byte, error) {
	if len(p.Legs) == 0 || len(p.Legs) > 5 {
		return nil, fmt.Errorf("WEN mining commit batch requires 1..5 legs (got %d)", len(p.Legs))
	}
	for i, leg := range p.Legs {
		if leg.Amount < WENMiningMinCommitLamports {
			return nil, fmt.Errorf("WEN mining commit leg %d below minimum %d lamports", i, WENMiningMinCommitLamports)
		}
	}
	ownerB58 := Base58(p.Owner[:])
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)
	sysPK, _ := mustKey32(System)

	var specs []legacyAccountSpec
	posMap := map[[32]byte]int{}
	addKey := func(k [32]byte, signer, writable bool) int {
		if idx, ok := posMap[k]; ok {
			if signer {
				specs[idx].isSigner = true
			}
			if writable {
				specs[idx].isWritable = true
			}
			return idx
		}
		posMap[k] = len(specs)
		specs = append(specs, legacyAccountSpec{key: k, isSigner: signer, isWritable: writable})
		return len(specs) - 1
	}

	iOwner := addKey(p.Owner, true, true)
	var ixs []legacyIxSpec
	cu := p.ComputeCU
	if cu == 0 && (len(p.Legs) > 1 || p.PrependOpenRound) {
		cu = uint32(150_000 + 80_000*len(p.Legs))
		if p.PrependOpenRound {
			cu += 80_000
		}
	}
	appendComputeBudgetIxs(&ixs, addKey, cu, p.MicroLam)

	iRT := addKey(rtPK, false, p.PrependOpenRound)
	iSys := addKey(sysPK, false, false)
	_ = addKey(progPK, false, false)

	if p.PrependOpenRound {
		if p.ShardID != WENMiningUnshardedShardID {
			return nil, errors.New("PrependOpenRound requires unsharded commit target")
		}
		iRKOpen := addKey(rkPK, false, true)
		if err := appendWENMiningOpenRoundIx(&ixs, addKey, p.ProgramID, p.LedgerID, progPK, iRT, iRKOpen, iOwner, iSys, p.Slot, WENMiningTagOpenRound, 0, 0, 0, p.GovernanceConfigAddr); err != nil {
			return nil, err
		}
	}

	if p.ShardID == WENMiningUnshardedShardID {
		iRK := addKey(rkPK, false, true)
		for _, leg := range p.Legs {
			page := leg.EntryIndex / WENMiningPageEntries
			pkAddr, err := WENMiningPagePDA(p.ProgramID, rkAddr, page)
			if err != nil {
				return nil, err
			}
			group := leg.Nonce / 64
			nkAddr, err := WENMiningNoncePDA(p.ProgramID, rkAddr, ownerB58, group)
			if err != nil {
				return nil, err
			}
			pkPK, _ := mustKey32(pkAddr)
			nkPK, _ := mustKey32(nkAddr)
			iPK := addKey(pkPK, false, true)
			iNK := addKey(nkPK, false, true)

			data := make([]byte, 5+1+8+8+8+32)
			copy(data[:5], wenMiningIxPrefix(WENMiningTagCommit, 0))
			data[5] = WENMiningTagCommit
			binary.LittleEndian.PutUint64(data[6:14], p.Slot)
			binary.LittleEndian.PutUint64(data[14:22], leg.Amount)
			binary.LittleEndian.PutUint64(data[22:30], leg.Nonce)
			copy(data[30:62], leg.Commitment[:])

			ixs = append(ixs, legacyIxSpec{
				program:  progPK,
				accounts: []int{iRT, iRK, iPK, iNK, iOwner, iOwner, iSys},
				data:     data,
			})
		}
	} else {
		skAddr, err := WENMiningShardPDA(p.ProgramID, rkAddr, p.ShardID)
		if err != nil {
			return nil, err
		}
		skPK, _ := mustKey32(skAddr)
		iRK := addKey(rkPK, false, false)
		iSK := addKey(skPK, false, true)
		for _, leg := range p.Legs {
			page := leg.EntryIndex / WENMiningPageEntries
			pkAddr, err := WENMiningShardPagePDA(p.ProgramID, rkAddr, p.ShardID, page)
			if err != nil {
				return nil, err
			}
			group := leg.Nonce / 64
			nkAddr, err := WENMiningNoncePDA(p.ProgramID, rkAddr, ownerB58, group)
			if err != nil {
				return nil, err
			}
			pkPK, _ := mustKey32(pkAddr)
			nkPK, _ := mustKey32(nkAddr)
			iPK := addKey(pkPK, false, true)
			iNK := addKey(nkPK, false, true)

			data := make([]byte, 5+1+8+1+8+8+32)
			copy(data[:5], wenMiningIxPrefix(WENMiningTagCommitToShard, 0))
			data[5] = WENMiningTagCommitToShard
			binary.LittleEndian.PutUint64(data[6:14], p.Slot)
			data[14] = p.ShardID
			binary.LittleEndian.PutUint64(data[15:23], leg.Amount)
			binary.LittleEndian.PutUint64(data[23:31], leg.Nonce)
			copy(data[31:63], leg.Commitment[:])

			ixs = append(ixs, legacyIxSpec{
				program:  progPK,
				accounts: []int{iRT, iRK, iSK, iPK, iNK, iOwner, iOwner, iSys},
				data:     data,
			})
		}
	}
	return encodeLegacyMessage(p.Owner, p.Blockhash, specs, ixs)
}

// BuildWENMiningClaimSolBatchMessage builds ClaimSolBatch (Tag 13) or ClaimShardSolBatch (Tag 42).
func BuildWENMiningClaimSolBatchMessage(p WENMiningClaimSolParams) ([]byte, error) {
	if p.EntriesMask == 0 {
		return nil, errors.New("non-zero 8-bit entries mask required")
	}
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)

	var specs []legacyAccountSpec
	posMap := map[[32]byte]int{}
	addKey := func(k [32]byte, signer, writable bool) int {
		if idx, ok := posMap[k]; ok {
			if signer {
				specs[idx].isSigner = true
			}
			if writable {
				specs[idx].isWritable = true
			}
			return idx
		}
		posMap[k] = len(specs)
		specs = append(specs, legacyAccountSpec{key: k, isSigner: signer, isWritable: writable})
		return len(specs) - 1
	}

	_ = addKey(p.FeePayer, true, true)
	var ixs []legacyIxSpec
	appendComputeBudgetIxs(&ixs, addKey, p.ComputeCU, p.MicroLam)

	iRT := addKey(rtPK, false, false)
	iRK := addKey(rkPK, false, true)
	destCount := bits.OnesCount8(p.EntriesMask)
	destIdxs := make([]int, 0, destCount)
	if len(p.Destinations) > 0 {
		// On-chain claims.rs consumes 1 destination per direct/return-to-budget entry and
		// 2 destinations (session_pda, owner_wallet) per return_to_budget==false session entry.
		if len(p.Destinations) < destCount || len(p.Destinations) > destCount*2 {
			return nil, fmt.Errorf("destinations count %d must be between %d and %d for entries mask popcount %d", len(p.Destinations), destCount, destCount*2, destCount)
		}
		for _, d := range p.Destinations {
			destIdxs = append(destIdxs, addKey(d, false, true))
		}
	} else {
		iDest := addKey(p.Destination, false, true)
		for range destCount {
			destIdxs = append(destIdxs, iDest)
		}
	}
	_ = addKey(progPK, false, false)

	if p.ShardID == WENMiningUnshardedShardID {
		pkAddr, err := WENMiningPagePDA(p.ProgramID, rkAddr, p.Page)
		if err != nil {
			return nil, err
		}
		pkPK, _ := mustKey32(pkAddr)
		iPK := addKey(pkPK, false, true)
		data := wenMiningIxPrefix(WENMiningTagClaimSolBatch, 8+4+1)
		data = append(data, u64LEBytes(p.Slot)...)
		data = append(data, u32LEBytes(p.Page)...)
		data = append(data, p.EntriesMask)
		accts := make([]int, 0, 3+len(destIdxs))
		accts = append(accts, iRT, iRK, iPK)
		accts = append(accts, destIdxs...)
		ixs = append(ixs, legacyIxSpec{
			program:  progPK,
			accounts: accts,
			data:     data,
		})
	} else {
		pkAddr, err := WENMiningShardPagePDA(p.ProgramID, rkAddr, p.ShardID, p.Page)
		if err != nil {
			return nil, err
		}
		pkPK, _ := mustKey32(pkAddr)
		iPK := addKey(pkPK, false, true)
		data := wenMiningIxPrefix(WENMiningTagClaimShardSolBatch, 8+1+4+1)
		data = append(data, u64LEBytes(p.Slot)...)
		data = append(data, p.ShardID)
		data = append(data, u32LEBytes(p.Page)...)
		data = append(data, p.EntriesMask)
		accts := make([]int, 0, 3+len(destIdxs))
		accts = append(accts, iRT, iRK, iPK)
		accts = append(accts, destIdxs...)
		ixs = append(ixs, legacyIxSpec{
			program:  progPK,
			accounts: accts,
			data:     data,
		})
	}
	return encodeLegacyMessage(p.FeePayer, p.Blockhash, specs, ixs)
}

// WENMiningRevealItem describes one entry reveal payload inside a page.
type WENMiningRevealItem struct {
	EntryRow  uint8
	Selection uint8
	Salt      [32]byte
}

// WENMiningRevealParams builds RevealBatch (Tag 7) or RevealPageBatch (Tag 37).
type WENMiningRevealParams struct {
	ProgramID string
	LedgerID  string
	FeePayer  [32]byte
	Blockhash [32]byte
	Slot      uint64
	ShardID   uint8
	Page      uint32
	Items     []WENMiningRevealItem
	ComputeCU uint32
	MicroLam  uint64
}

// WENMiningClaimTokenParams builds ClaimSat / ClaimShardSat, ClaimBtc / ClaimShardBtc (or Batch variants), or ReclaimLp.
type WENMiningClaimTokenParams struct {
	ProgramID         string
	LedgerID          string
	Owner             [32]byte
	Blockhash         [32]byte
	Slot              uint64
	ShardID           uint8
	Page              uint32
	EntryRow          uint8
	EntriesMask       uint8
	BTCMint           string // Required when claiming cbBTC (normal or PartialDualEscape)
	CreateATA         bool
	SolEscape         bool // Full SOL escape (miner_btc_total == 0): 6 accounts with a[4] = owner
	PartialDualEscape bool // Dual escape (miner_btc_total > 0 && miner_btc_remaining > 0): 7 accounts with a[4] = ownerBtcAta, a[6] = owner
	ComputeCU         uint32
	MicroLam          uint64
}

// WENMiningCloseNonceParams builds CloseNonce (Tag 18) to reclaim owner's nonce PDA rent.
type WENMiningCloseNonceParams struct {
	ProgramID string
	LedgerID  string
	FeePayer  [32]byte
	Owner     [32]byte
	RentPayer [32]byte // Optional; defaults to FeePayer when zero
	Blockhash [32]byte
	Slot      uint64
	Nonce     uint64 // Group is derived as Nonce / 64 unless Group is set explicitly via UseGroup
	Group     uint64
	UseGroup  bool
	ComputeCU uint32
	MicroLam  uint64
}

// WENMiningFallbackSettleParams parameterizes Tier 2 permissionless fallback settlement builders.
type WENMiningFallbackSettleParams struct {
	ProgramID           string
	LedgerID            string
	FeePayer            [32]byte
	Blockhash           [32]byte
	Slot                uint64
	ShardID             uint8
	ShardIDs            []uint8
	StartPage           uint32
	PageCount           uint8
	AddressLookupTables []AddressLookupTable
	ComputeCU           uint32
	MicroLam            uint64
}

// WENMiningSubmitPriceWindowParams builds paired [Ed25519VerifyIx, SubmitPriceWindow(8)] messages.
type WENMiningSubmitPriceWindowParams struct {
	ProgramID string
	LedgerID  string
	FeePayer  [32]byte
	Blockhash [32]byte
	Reports   []WENMiningVerifiedOracleReport
	ComputeCU uint32
	MicroLam  uint64
}

// WENMiningReclaimRentParams builds ClosePage(19), CloseRound(20), CloseShardPage(46), or CloseShard(47).
type WENMiningReclaimRentParams struct {
	ProgramID           string
	LedgerID            string
	FeePayer            [32]byte
	RentPayer           [32]byte
	Blockhash           [32]byte
	Slot                uint64
	ShardID             uint8
	ShardIDs            []uint8
	Pages               []uint32
	AddressLookupTables []AddressLookupTable
	ComputeCU           uint32
	MicroLam            uint64
}

// WENMiningStakeParams builds Stake (Tag 21), ActivateStake (Tag 22), ClaimStakingReward (Tag 25), or Unstake (Tag 26).
type WENMiningStakeParams struct {
	ProgramID string
	LedgerID  string
	Owner     [32]byte
	Blockhash [32]byte
	Action    string // stake | activate | claim_reward | unstake
	Amount    uint64 // SAT atoms (9 decimals)
	BTCMint   string // Required for claim_reward
	CreateATA bool
	ComputeCU uint32
	MicroLam  uint64
}

type wenMiningMsgBuilder struct {
	specs  []legacyAccountSpec
	posMap map[[32]byte]int
	ixs    []legacyIxSpec
}

func newWENMiningMsgBuilder(feePayer [32]byte, cu uint32, microLam uint64) (*wenMiningMsgBuilder, int) {
	b := &wenMiningMsgBuilder{posMap: make(map[[32]byte]int)}
	iPayer := b.addKey(feePayer, true, true)
	appendComputeBudgetIxs(&b.ixs, b.addKey, cu, microLam)
	return b, iPayer
}

func (b *wenMiningMsgBuilder) addKey(k [32]byte, signer, writable bool) int {
	if idx, ok := b.posMap[k]; ok {
		if signer {
			b.specs[idx].isSigner = true
		}
		if writable {
			b.specs[idx].isWritable = true
		}
		return idx
	}
	b.posMap[k] = len(b.specs)
	b.specs = append(b.specs, legacyAccountSpec{key: k, isSigner: signer, isWritable: writable})
	return len(b.specs) - 1
}

func (b *wenMiningMsgBuilder) appendCreateATAIdempotent(iPayer int, ataPK, ownerPK, mintPK [32]byte) error {
	ataProgPK, err := mustKey32(AssociatedToken)
	if err != nil {
		return err
	}
	sysPK, err := mustKey32(System)
	if err != nil {
		return err
	}
	tokPK, err := mustKey32(Token)
	if err != nil {
		return err
	}
	iATA := b.addKey(ataPK, false, true)
	iOwner := b.addKey(ownerPK, false, false)
	iMint := b.addKey(mintPK, false, false)
	iSys := b.addKey(sysPK, false, false)
	iTok := b.addKey(tokPK, false, false)
	_ = b.addKey(ataProgPK, false, false)
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  ataProgPK,
		accounts: []int{iPayer, iATA, iOwner, iMint, iSys, iTok},
		data:     []byte{1}, // CreateIdempotent
	})
	return nil
}

// BuildWENMiningRevealMessage builds RevealBatch (Tag 7) or RevealPageBatch (Tag 37).
func BuildWENMiningRevealMessage(p WENMiningRevealParams) ([]byte, error) {
	if len(p.Items) == 0 || len(p.Items) > WENMiningPageEntries {
		return nil, errors.New("reveal batch requires 1..8 items")
	}
	for i, it := range p.Items {
		if int(it.EntryRow) >= WENMiningPageEntries {
			return nil, errors.New("reveal entry row must be 0..7")
		}
		if it.Selection > 4 {
			return nil, errors.New("reveal selection must be 0..4")
		}
		if i > 0 && it.EntryRow <= p.Items[i-1].EntryRow {
			return nil, errors.New("reveal entry rows must be strictly ascending")
		}
	}
	if p.ShardID != WENMiningUnshardedShardID && int(p.ShardID) >= WENMiningMaxShards {
		return nil, errors.New("invalid WEN mining shard id")
	}
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	var pkAddr string
	if p.ShardID == WENMiningUnshardedShardID {
		pkAddr, err = WENMiningPagePDA(p.ProgramID, rkAddr, p.Page)
	} else {
		pkAddr, err = WENMiningShardPagePDA(p.ProgramID, rkAddr, p.ShardID, p.Page)
	}
	if err != nil {
		return nil, err
	}
	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)
	pkPK, _ := mustKey32(pkAddr)

	b, _ := newWENMiningMsgBuilder(p.FeePayer, p.ComputeCU, p.MicroLam)
	iRT := b.addKey(rtPK, false, false)
	iRK := b.addKey(rkPK, false, false)
	iPK := b.addKey(pkPK, false, true)
	_ = b.addKey(progPK, false, false)

	var data []byte
	if p.ShardID == WENMiningUnshardedShardID && p.Page == 0 {
		data = wenMiningIxPrefix(WENMiningTagRevealBatch, 8+1+len(p.Items)*34)
		data = append(data, u64LEBytes(p.Slot)...)
		data = append(data, byte(len(p.Items)))
	} else {
		data = wenMiningIxPrefix(WENMiningTagRevealPageBatch, 8+1+4+1+len(p.Items)*34)
		data = append(data, u64LEBytes(p.Slot)...)
		data = append(data, p.ShardID)
		data = append(data, u32LEBytes(p.Page)...)
		data = append(data, byte(len(p.Items)))
	}
	for _, it := range p.Items {
		data = append(data, it.EntryRow, it.Selection)
		data = append(data, it.Salt[:]...)
	}
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: []int{iRT, iRK, iPK},
		data:     data,
	})
	return encodeLegacyMessage(p.FeePayer, p.Blockhash, b.specs, b.ixs)
}

// BuildWENMiningClaimSatMessage builds ClaimSat (Tag 14) or ClaimShardSat (Tag 43) with optional ATA creation.
func BuildWENMiningClaimSatMessage(p WENMiningClaimTokenParams) ([]byte, error) {
	if int(p.EntryRow) >= WENMiningPageEntries {
		return nil, errors.New("entry row must be 0..7")
	}
	if p.ShardID != WENMiningUnshardedShardID && int(p.ShardID) >= WENMiningMaxShards {
		return nil, errors.New("invalid WEN mining shard id")
	}
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	mintAddr, err := WENMiningMintPDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	issAddr, err := WENMiningIssuancePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	ownerB58 := Base58(p.Owner[:])
	ataAddr, err := WENMiningAssociatedTokenAddress(ownerB58, mintAddr)
	if err != nil {
		return nil, err
	}
	var pkAddr string
	if p.ShardID == WENMiningUnshardedShardID {
		pkAddr, err = WENMiningPagePDA(p.ProgramID, rkAddr, p.Page)
	} else {
		pkAddr, err = WENMiningShardPagePDA(p.ProgramID, rkAddr, p.ShardID, p.Page)
	}
	if err != nil {
		return nil, err
	}

	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)
	pkPK, _ := mustKey32(pkAddr)
	mintPK, _ := mustKey32(mintAddr)
	issPK, _ := mustKey32(issAddr)
	ataPK, _ := mustKey32(ataAddr)
	tokPK, _ := mustKey32(Token)

	b, iPayer := newWENMiningMsgBuilder(p.Owner, p.ComputeCU, p.MicroLam)
	if p.CreateATA {
		if err := b.appendCreateATAIdempotent(iPayer, ataPK, p.Owner, mintPK); err != nil {
			return nil, err
		}
	}
	iRT := b.addKey(rtPK, false, false)
	iRK := b.addKey(rkPK, false, false)
	iPK := b.addKey(pkPK, false, true)
	iMint := b.addKey(mintPK, false, true)
	iIss := b.addKey(issPK, false, false)
	iATA := b.addKey(ataPK, false, true)
	iTok := b.addKey(tokPK, false, false)
	_ = b.addKey(progPK, false, false)

	var data []byte
	if p.ShardID == WENMiningUnshardedShardID {
		data = wenMiningIxPrefix(WENMiningTagClaimSat, 8+4+1)
		data = append(data, u64LEBytes(p.Slot)...)
		data = append(data, u32LEBytes(p.Page)...)
		data = append(data, p.EntryRow)
	} else {
		data = wenMiningIxPrefix(WENMiningTagClaimShardSat, 8+1+4+1)
		data = append(data, u64LEBytes(p.Slot)...)
		data = append(data, p.ShardID)
		data = append(data, u32LEBytes(p.Page)...)
		data = append(data, p.EntryRow)
	}
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: []int{iRT, iRK, iPK, iMint, iIss, iATA, iTok},
		data:     data,
	})
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}

// BuildWENMiningClaimBtcMessage builds ClaimBtc (Tag 16) or ClaimShardBtc (Tag 44).
// Matches on-chain claims.rs:416-441:
// - Full SolEscape (miner_btc_total == 0): 6 accounts [rt, rk, pk, vault, owner(W), tok], no ATA creation.
// - PartialDualEscape (miner_btc_total > 0 && remaining > 0): 7 accounts [rt, rk, pk, vault, ownerBtcAta(W), tok, owner(W)].
// - Normal BTC claim: 6 accounts [rt, rk, pk, vault, ownerBtcAta(W), tok].
func BuildWENMiningClaimBtcMessage(p WENMiningClaimTokenParams) ([]byte, error) {
	if int(p.EntryRow) >= WENMiningPageEntries {
		return nil, errors.New("entry row must be 0..7")
	}
	if p.ShardID != WENMiningUnshardedShardID && int(p.ShardID) >= WENMiningMaxShards {
		return nil, errors.New("invalid WEN mining shard id")
	}
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	vaultAddr, err := WENMiningMinerBTCVaultPDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	var pkAddr string
	if p.ShardID == WENMiningUnshardedShardID {
		pkAddr, err = WENMiningPagePDA(p.ProgramID, rkAddr, p.Page)
	} else {
		pkAddr, err = WENMiningShardPagePDA(p.ProgramID, rkAddr, p.ShardID, p.Page)
	}
	if err != nil {
		return nil, err
	}

	b, iPayer := newWENMiningMsgBuilder(p.Owner, p.ComputeCU, p.MicroLam)
	fullSolEscape := p.SolEscape && !p.PartialDualEscape
	var destPK [32]byte
	if fullSolEscape {
		destPK = p.Owner
	} else {
		btcMint := strings.TrimSpace(p.BTCMint)
		if btcMint == "" {
			return nil, errors.New("btcMint required unless full solEscape is set")
		}
		btcMintPK, mErr := mustKey32(btcMint)
		if mErr != nil {
			return nil, mErr
		}
		ataAddr, aErr := WENMiningAssociatedTokenAddress(Base58(p.Owner[:]), btcMint)
		if aErr != nil {
			return nil, aErr
		}
		destPK, _ = mustKey32(ataAddr)
		if p.CreateATA {
			if err := b.appendCreateATAIdempotent(iPayer, destPK, p.Owner, btcMintPK); err != nil {
				return nil, err
			}
		}
	}

	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)
	pkPK, _ := mustKey32(pkAddr)
	vaultPK, _ := mustKey32(vaultAddr)
	tokPK, _ := mustKey32(Token)

	iRT := b.addKey(rtPK, false, false)
	iRK := b.addKey(rkPK, false, true)
	iPK := b.addKey(pkPK, false, true)
	iVault := b.addKey(vaultPK, false, true)
	iDest := b.addKey(destPK, false, true)
	iTok := b.addKey(tokPK, false, false)
	accounts := []int{iRT, iRK, iPK, iVault, iDest, iTok}
	if p.PartialDualEscape {
		iEscape := b.addKey(p.Owner, false, true)
		accounts = append(accounts, iEscape)
	}
	_ = b.addKey(progPK, false, false)

	var data []byte
	if p.ShardID == WENMiningUnshardedShardID {
		data = wenMiningIxPrefix(WENMiningTagClaimBtc, 8+4+1)
		data = append(data, u64LEBytes(p.Slot)...)
		data = append(data, u32LEBytes(p.Page)...)
		data = append(data, p.EntryRow)
	} else {
		data = wenMiningIxPrefix(WENMiningTagClaimShardBtc, 8+1+4+1)
		data = append(data, u64LEBytes(p.Slot)...)
		data = append(data, p.ShardID)
		data = append(data, u32LEBytes(p.Page)...)
		data = append(data, p.EntryRow)
	}
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: accounts,
		data:     data,
	})
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}

// BuildWENMiningClaimSatBatchMessage builds ClaimSatBatch (Tag 52) across <= 8 page rows.
func BuildWENMiningClaimSatBatchMessage(p WENMiningClaimTokenParams) ([]byte, error) {
	if p.EntriesMask == 0 {
		return nil, errors.New("non-zero 8-bit entries mask required")
	}
	if p.ShardID != WENMiningUnshardedShardID && int(p.ShardID) >= WENMiningMaxShards {
		return nil, errors.New("invalid WEN mining shard id")
	}
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	mintAddr, err := WENMiningMintPDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	issAddr, err := WENMiningIssuancePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	ownerB58 := Base58(p.Owner[:])
	ataAddr, err := WENMiningAssociatedTokenAddress(ownerB58, mintAddr)
	if err != nil {
		return nil, err
	}
	var pkAddr string
	if p.ShardID == WENMiningUnshardedShardID {
		pkAddr, err = WENMiningPagePDA(p.ProgramID, rkAddr, p.Page)
	} else {
		pkAddr, err = WENMiningShardPagePDA(p.ProgramID, rkAddr, p.ShardID, p.Page)
	}
	if err != nil {
		return nil, err
	}

	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)
	pkPK, _ := mustKey32(pkAddr)
	mintPK, _ := mustKey32(mintAddr)
	issPK, _ := mustKey32(issAddr)
	ataPK, _ := mustKey32(ataAddr)
	tokPK, _ := mustKey32(Token)

	b, iPayer := newWENMiningMsgBuilder(p.Owner, p.ComputeCU, p.MicroLam)
	if p.CreateATA {
		if err := b.appendCreateATAIdempotent(iPayer, ataPK, p.Owner, mintPK); err != nil {
			return nil, err
		}
	}
	iRT := b.addKey(rtPK, false, false)
	iRK := b.addKey(rkPK, false, false)
	iPK := b.addKey(pkPK, false, true)
	iMint := b.addKey(mintPK, false, true)
	iIss := b.addKey(issPK, false, false)
	iATA := b.addKey(ataPK, false, true)
	iTok := b.addKey(tokPK, false, false)
	_ = b.addKey(progPK, false, false)

	data := wenMiningIxPrefix(WENMiningTagClaimSatBatch, 8+1+4+1)
	data = append(data, u64LEBytes(p.Slot)...)
	data = append(data, p.ShardID)
	data = append(data, u32LEBytes(p.Page)...)
	data = append(data, p.EntriesMask)
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: []int{iRT, iRK, iPK, iMint, iIss, iATA, iTok},
		data:     data,
	})
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}

// BuildWENMiningClaimBtcBatchMessage builds ClaimBtcBatch (Tag 53), routing to owner SOL when SolEscape is true.
func BuildWENMiningClaimBtcBatchMessage(p WENMiningClaimTokenParams) ([]byte, error) {
	if p.EntriesMask == 0 {
		return nil, errors.New("non-zero 8-bit entries mask required")
	}
	if p.ShardID != WENMiningUnshardedShardID && int(p.ShardID) >= WENMiningMaxShards {
		return nil, errors.New("invalid WEN mining shard id")
	}
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	vaultAddr, err := WENMiningMinerBTCVaultPDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	var pkAddr string
	if p.ShardID == WENMiningUnshardedShardID {
		pkAddr, err = WENMiningPagePDA(p.ProgramID, rkAddr, p.Page)
	} else {
		pkAddr, err = WENMiningShardPagePDA(p.ProgramID, rkAddr, p.ShardID, p.Page)
	}
	if err != nil {
		return nil, err
	}

	b, iPayer := newWENMiningMsgBuilder(p.Owner, p.ComputeCU, p.MicroLam)
	fullSolEscape := p.SolEscape && !p.PartialDualEscape
	var destPK [32]byte
	if fullSolEscape {
		destPK = p.Owner
	} else {
		btcMint := strings.TrimSpace(p.BTCMint)
		if btcMint == "" {
			return nil, errors.New("btcMint required unless full solEscape is set")
		}
		btcMintPK, mErr := mustKey32(btcMint)
		if mErr != nil {
			return nil, mErr
		}
		ataAddr, aErr := WENMiningAssociatedTokenAddress(Base58(p.Owner[:]), btcMint)
		if aErr != nil {
			return nil, aErr
		}
		destPK, _ = mustKey32(ataAddr)
		if p.CreateATA {
			if err := b.appendCreateATAIdempotent(iPayer, destPK, p.Owner, btcMintPK); err != nil {
				return nil, err
			}
		}
	}

	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)
	pkPK, _ := mustKey32(pkAddr)
	vaultPK, _ := mustKey32(vaultAddr)
	tokPK, _ := mustKey32(Token)

	iRT := b.addKey(rtPK, false, false)
	iRK := b.addKey(rkPK, false, true)
	iPK := b.addKey(pkPK, false, true)
	iVault := b.addKey(vaultPK, false, true)
	iDest := b.addKey(destPK, false, true)
	iTok := b.addKey(tokPK, false, false)
	accounts := []int{iRT, iRK, iPK, iVault, iDest, iTok}
	if p.PartialDualEscape {
		iEscape := b.addKey(p.Owner, false, true)
		accounts = append(accounts, iEscape)
	}
	_ = b.addKey(progPK, false, false)

	data := wenMiningIxPrefix(WENMiningTagClaimBtcBatch, 8+1+4+1)
	data = append(data, u64LEBytes(p.Slot)...)
	data = append(data, p.ShardID)
	data = append(data, u32LEBytes(p.Page)...)
	data = append(data, p.EntriesMask)
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: accounts,
		data:     data,
	})
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}

// BuildWENMiningReclaimLpMessage builds ReclaimLp (Tag 17) or ReclaimShardLp (Tag 45) for bootstrap wind-down recovery.
// Matches wen/vendor/satcoin-mining-v2/lean-v1-builders.mjs buildLeanReclaimLpIx / buildLeanReclaimShardLpIx.
func BuildWENMiningReclaimLpMessage(p WENMiningClaimTokenParams) ([]byte, error) {
	if int(p.EntryRow) >= WENMiningPageEntries {
		return nil, errors.New("entry row must be 0..7")
	}
	if p.ShardID != WENMiningUnshardedShardID && int(p.ShardID) >= WENMiningMaxShards {
		return nil, errors.New("invalid WEN mining shard id")
	}
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	lpSolAddr, err := WENMiningLPSolPDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	lpSatAddr, err := WENMiningLPSatPDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	lpOwnerAddr, err := WENMiningLPOwnerPDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	mintAddr, err := WENMiningMintPDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	ataAddr, err := WENMiningAssociatedTokenAddress(Base58(p.Owner[:]), mintAddr)
	if err != nil {
		return nil, err
	}
	var pkAddr string
	if p.ShardID == WENMiningUnshardedShardID {
		pkAddr, err = WENMiningPagePDA(p.ProgramID, rkAddr, p.Page)
	} else {
		pkAddr, err = WENMiningShardPagePDA(p.ProgramID, rkAddr, p.ShardID, p.Page)
	}
	if err != nil {
		return nil, err
	}

	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)
	pkPK, _ := mustKey32(pkAddr)
	lpSolPK, _ := mustKey32(lpSolAddr)
	lpSatPK, _ := mustKey32(lpSatAddr)
	lpOwnerPK, _ := mustKey32(lpOwnerAddr)
	mintPK, _ := mustKey32(mintAddr)
	ataPK, _ := mustKey32(ataAddr)
	tokPK, _ := mustKey32(Token)

	b, iPayer := newWENMiningMsgBuilder(p.Owner, p.ComputeCU, p.MicroLam)
	if p.CreateATA {
		if err := b.appendCreateATAIdempotent(iPayer, ataPK, p.Owner, mintPK); err != nil {
			return nil, err
		}
	}
	iRT := b.addKey(rtPK, false, true)
	iRK := b.addKey(rkPK, false, false)
	iPK := b.addKey(pkPK, false, true)
	iLpSol := b.addKey(lpSolPK, false, true)
	iLpSat := b.addKey(lpSatPK, false, true)
	iLpOwner := b.addKey(lpOwnerPK, false, false)
	iOwner := b.addKey(p.Owner, false, true)
	iATA := b.addKey(ataPK, false, true)
	iTok := b.addKey(tokPK, false, false)
	_ = b.addKey(progPK, false, false)

	var data []byte
	if p.ShardID == WENMiningUnshardedShardID {
		data = wenMiningIxPrefix(WENMiningTagReclaimLp, 8+4+1)
		data = append(data, u64LEBytes(p.Slot)...)
		data = append(data, u32LEBytes(p.Page)...)
		data = append(data, p.EntryRow)
	} else {
		data = wenMiningIxPrefix(WENMiningTagReclaimShardLp, 8+1+4+1)
		data = append(data, u64LEBytes(p.Slot)...)
		data = append(data, p.ShardID)
		data = append(data, u32LEBytes(p.Page)...)
		data = append(data, p.EntryRow)
	}
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: []int{iRT, iRK, iPK, iLpSol, iLpSat, iLpOwner, iOwner, iATA, iTok},
		data:     data,
	})
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}

// BuildWENMiningCloseNonceMessage builds CloseNonce (Tag 18), refunding nonce PDA rent to FeePayer.
func BuildWENMiningCloseNonceMessage(p WENMiningCloseNonceParams) ([]byte, error) {
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	group := p.Nonce / 64
	if p.UseGroup {
		group = p.Group
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	ownerB58 := Base58(p.Owner[:])
	nkAddr, err := WENMiningNoncePDA(p.ProgramID, rkAddr, ownerB58, group)
	if err != nil {
		return nil, err
	}
	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)
	nkPK, _ := mustKey32(nkAddr)
	rentPayer := p.RentPayer
	var zeroKey [32]byte
	if rentPayer == zeroKey {
		rentPayer = p.FeePayer
	}

	b, _ := newWENMiningMsgBuilder(p.FeePayer, p.ComputeCU, p.MicroLam)
	iRT := b.addKey(rtPK, false, false)
	iRK := b.addKey(rkPK, false, false)
	iNK := b.addKey(nkPK, false, true)
	iRent := b.addKey(rentPayer, false, true)
	_ = b.addKey(progPK, false, false)

	data := wenMiningIxPrefix(WENMiningTagCloseNonce, 8+32+8)
	data = append(data, u64LEBytes(p.Slot)...)
	data = append(data, p.Owner[:]...)
	data = append(data, u64LEBytes(group)...)
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: []int{iRT, iRK, iNK, iRent},
		data:     data,
	})
	return encodeLegacyMessage(p.FeePayer, p.Blockhash, b.specs, b.ixs)
}

// BuildWENMiningMergeShardsBatchMessage builds MergeShardsBatch (Tag 38).
func BuildWENMiningMergeShardsBatchMessage(p WENMiningFallbackSettleParams) ([]byte, error) {
	if len(p.ShardIDs) == 0 || len(p.ShardIDs) > 16 {
		return nil, errors.New("MergeShardsBatch requires 1..16 unique shard IDs")
	}
	seen := make(map[uint8]bool, len(p.ShardIDs))
	for _, sid := range p.ShardIDs {
		if int(sid) >= WENMiningMaxShards || seen[sid] {
			return nil, fmt.Errorf("invalid or duplicate shardId %d", sid)
		}
		seen[sid] = true
	}
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)

	b, _ := newWENMiningMsgBuilder(p.FeePayer, p.ComputeCU, p.MicroLam)
	iRT := b.addKey(rtPK, false, false)
	iRK := b.addKey(rkPK, false, true)
	accts := []int{iRT, iRK}
	data := wenMiningIxPrefix(WENMiningTagMergeShardsBatch, 8+1+len(p.ShardIDs))
	data = append(data, u64LEBytes(p.Slot)...)
	data = append(data, uint8(len(p.ShardIDs)))
	for _, sid := range p.ShardIDs {
		shAddr, sErr := WENMiningShardPDA(p.ProgramID, rkAddr, sid)
		if sErr != nil {
			return nil, sErr
		}
		shPK, _ := mustKey32(shAddr)
		accts = append(accts, b.addKey(shPK, false, true))
		data = append(data, sid)
	}
	_ = b.addKey(progPK, false, false)
	b.ixs = append(b.ixs, legacyIxSpec{program: progPK, accounts: accts, data: data})
	return encodeV0MessageWithALT(p.FeePayer, p.Blockhash, b.specs, b.ixs, p.AddressLookupTables)
}

// BuildWENMiningBeginSettlementMessage builds BeginSettlement (Tag 9).
func BuildWENMiningBeginSettlementMessage(p WENMiningFallbackSettleParams) ([]byte, error) {
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)

	b, _ := newWENMiningMsgBuilder(p.FeePayer, p.ComputeCU, p.MicroLam)
	iRT := b.addKey(rtPK, false, false)
	iRK := b.addKey(rkPK, false, true)
	_ = b.addKey(progPK, false, false)
	data := wenMiningIxPrefix(WENMiningTagBeginSettlement, 8)
	data = append(data, u64LEBytes(p.Slot)...)
	b.ixs = append(b.ixs, legacyIxSpec{program: progPK, accounts: []int{iRT, iRK}, data: data})
	return encodeLegacyMessage(p.FeePayer, p.Blockhash, b.specs, b.ixs)
}

func buildWENMiningPagesBatchSettlementMessage(tag uint8, p WENMiningFallbackSettleParams) ([]byte, error) {
	if p.PageCount < 1 || p.PageCount > 8 {
		return nil, errors.New("pageCount must be 1..8")
	}
	if p.ShardID != WENMiningUnshardedShardID && int(p.ShardID) >= WENMiningMaxShards {
		return nil, errors.New("invalid WEN mining shard id")
	}
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)

	b, _ := newWENMiningMsgBuilder(p.FeePayer, p.ComputeCU, p.MicroLam)
	iRT := b.addKey(rtPK, false, false)
	iRK := b.addKey(rkPK, false, true)
	accts := []int{iRT, iRK}
	if p.ShardID != WENMiningUnshardedShardID {
		shAddr, sErr := WENMiningShardPDA(p.ProgramID, rkAddr, p.ShardID)
		if sErr != nil {
			return nil, sErr
		}
		shPK, _ := mustKey32(shAddr)
		accts = append(accts, b.addKey(shPK, false, true))
	}
	for i := uint32(0); i < uint32(p.PageCount); i++ {
		var pgAddr string
		if p.ShardID == WENMiningUnshardedShardID {
			pgAddr, err = WENMiningPagePDA(p.ProgramID, rkAddr, p.StartPage+i)
		} else {
			pgAddr, err = WENMiningShardPagePDA(p.ProgramID, rkAddr, p.ShardID, p.StartPage+i)
		}
		if err != nil {
			return nil, err
		}
		pgPK, _ := mustKey32(pgAddr)
		accts = append(accts, b.addKey(pgPK, false, true))
	}
	_ = b.addKey(progPK, false, false)
	data := wenMiningIxPrefix(tag, 8+1+4+1)
	data = append(data, u64LEBytes(p.Slot)...)
	data = append(data, p.ShardID)
	data = append(data, u32LEBytes(p.StartPage)...)
	data = append(data, p.PageCount)
	b.ixs = append(b.ixs, legacyIxSpec{program: progPK, accounts: accts, data: data})
	return encodeLegacyMessage(p.FeePayer, p.Blockhash, b.specs, b.ixs)
}

// BuildWENMiningScanPagesBatchMessage builds ScanPagesBatch (Tag 40).
func BuildWENMiningScanPagesBatchMessage(p WENMiningFallbackSettleParams) ([]byte, error) {
	return buildWENMiningPagesBatchSettlementMessage(WENMiningTagScanPagesBatch, p)
}

// BuildWENMiningAllocatePagesBatchMessage builds AllocatePagesBatch (Tag 41).
func BuildWENMiningAllocatePagesBatchMessage(p WENMiningFallbackSettleParams) ([]byte, error) {
	return buildWENMiningPagesBatchSettlementMessage(WENMiningTagAllocatePagesBatch, p)
}

// BuildWENMiningFinishSettlementMessage builds FinishSettlement (Tag 12).
func BuildWENMiningFinishSettlementMessage(p WENMiningFallbackSettleParams) ([]byte, error) {
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	year := p.Slot / WENMiningSlotsPerYear
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	ykAddr, err := WENMiningYearPDA(p.ProgramID, p.LedgerID, year)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	lpSolAddr, _ := WENMiningLPSolPDA(p.ProgramID, p.LedgerID)
	lpSatAddr, _ := WENMiningLPSatPDA(p.ProgramID, p.LedgerID)
	mintAddr, _ := WENMiningMintPDA(p.ProgramID, p.LedgerID)
	issAddr, _ := WENMiningIssuancePDA(p.ProgramID, p.LedgerID)
	stAddr, _ := WENMiningStakingStatePDA(p.ProgramID, p.LedgerID)
	trAddr, _ := WENMiningTreasuryStatePDA(p.ProgramID, p.LedgerID)

	rtPK, _ := mustKey32(rtAddr)
	ykPK, _ := mustKey32(ykAddr)
	rkPK, _ := mustKey32(rkAddr)
	lpSolPK, _ := mustKey32(lpSolAddr)
	lpSatPK, _ := mustKey32(lpSatAddr)
	mintPK, _ := mustKey32(mintAddr)
	issPK, _ := mustKey32(issAddr)
	stPK, _ := mustKey32(stAddr)
	trPK, _ := mustKey32(trAddr)
	tokPK, _ := mustKey32(Token)

	b, _ := newWENMiningMsgBuilder(p.FeePayer, p.ComputeCU, p.MicroLam)
	accts := []int{
		b.addKey(rtPK, false, true),
		b.addKey(ykPK, false, true),
		b.addKey(rkPK, false, true),
		b.addKey(lpSolPK, false, true),
		b.addKey(lpSatPK, false, true),
		b.addKey(mintPK, false, true),
		b.addKey(issPK, false, false),
		b.addKey(stPK, false, true),
		b.addKey(trPK, false, true),
		b.addKey(tokPK, false, false),
	}
	_ = b.addKey(progPK, false, false)
	data := wenMiningIxPrefix(WENMiningTagFinishSettlement, 8)
	data = append(data, u64LEBytes(p.Slot)...)
	b.ixs = append(b.ixs, legacyIxSpec{program: progPK, accounts: accts, data: data})
	return encodeLegacyMessage(p.FeePayer, p.Blockhash, b.specs, b.ixs)
}

// BuildWENMiningStakeMessage builds Stake (21), ActivateStake (22), ClaimStakingReward (25), or Unstake (26).
func BuildWENMiningStakeMessage(p WENMiningStakeParams) ([]byte, error) {
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	ownerB58 := Base58(p.Owner[:])
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	stAddr, err := WENMiningStakingStatePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	posAddr, err := WENMiningStakePositionPDA(p.ProgramID, p.LedgerID, ownerB58)
	if err != nil {
		return nil, err
	}
	rtPK, _ := mustKey32(rtAddr)
	stPK, _ := mustKey32(stAddr)
	posPK, _ := mustKey32(posAddr)
	sysPK, _ := mustKey32(System)
	tokPK, _ := mustKey32(Token)

	b, iOwner := newWENMiningMsgBuilder(p.Owner, p.ComputeCU, p.MicroLam)
	iRT := b.addKey(rtPK, false, false)
	iSt := b.addKey(stPK, false, true)
	iPos := b.addKey(posPK, false, true)
	_ = b.addKey(progPK, false, false)

	act := strings.ToLower(strings.TrimSpace(p.Action))
	switch act {
	case "stake":
		if p.Amount < WENMiningMinStakeAtoms {
			return nil, fmt.Errorf("stake below minimum %d SAT atoms", WENMiningMinStakeAtoms)
		}
		vaultAddr, err := WENMiningStakingVaultPDA(p.ProgramID, p.LedgerID)
		if err != nil {
			return nil, err
		}
		mintAddr, err := WENMiningMintPDA(p.ProgramID, p.LedgerID)
		if err != nil {
			return nil, err
		}
		ataAddr, err := WENMiningAssociatedTokenAddress(ownerB58, mintAddr)
		if err != nil {
			return nil, err
		}
		vaultPK, _ := mustKey32(vaultAddr)
		ataPK, _ := mustKey32(ataAddr)
		iVault := b.addKey(vaultPK, false, true)
		iATA := b.addKey(ataPK, false, true)
		iSys := b.addKey(sysPK, false, false)
		iTok := b.addKey(tokPK, false, false)
		data := wenMiningIxPrefix(WENMiningTagStake, 8)
		data = append(data, u64LEBytes(p.Amount)...)
		b.ixs = append(b.ixs, legacyIxSpec{
			program:  progPK,
			accounts: []int{iRT, iSt, iPos, iVault, iATA, iOwner, iSys, iTok},
			data:     data,
		})

	case "activate":
		b.ixs = append(b.ixs, legacyIxSpec{
			program:  progPK,
			accounts: []int{iRT, iSt, iPos},
			data:     wenMiningIxPrefix(WENMiningTagActivateStake, 0),
		})

	case "claim_reward":
		btcMint := strings.TrimSpace(p.BTCMint)
		if btcMint == "" {
			return nil, errors.New("btcMint required for claim_reward")
		}
		btcMintPK, err := mustKey32(btcMint)
		if err != nil {
			return nil, err
		}
		btcVaultAddr, err := WENMiningStakingBTCVaultPDA(p.ProgramID, p.LedgerID)
		if err != nil {
			return nil, err
		}
		ataAddr, err := WENMiningAssociatedTokenAddress(ownerB58, btcMint)
		if err != nil {
			return nil, err
		}
		btcVaultPK, _ := mustKey32(btcVaultAddr)
		ataPK, _ := mustKey32(ataAddr)
		if p.CreateATA {
			if err := b.appendCreateATAIdempotent(iOwner, ataPK, p.Owner, btcMintPK); err != nil {
				return nil, err
			}
		}
		iBtcVault := b.addKey(btcVaultPK, false, true)
		iATA := b.addKey(ataPK, false, true)
		iTok := b.addKey(tokPK, false, false)
		b.ixs = append(b.ixs, legacyIxSpec{
			program:  progPK,
			accounts: []int{iRT, iSt, iPos, iBtcVault, iATA, iOwner, iTok},
			data:     wenMiningIxPrefix(WENMiningTagClaimStakingReward, 0),
		})

	case "unstake":
		if p.Amount == 0 {
			return nil, errors.New("unstake amount must be non-zero")
		}
		vaultAddr, err := WENMiningStakingVaultPDA(p.ProgramID, p.LedgerID)
		if err != nil {
			return nil, err
		}
		mintAddr, err := WENMiningMintPDA(p.ProgramID, p.LedgerID)
		if err != nil {
			return nil, err
		}
		mintPK, _ := mustKey32(mintAddr)
		ataAddr, err := WENMiningAssociatedTokenAddress(ownerB58, mintAddr)
		if err != nil {
			return nil, err
		}
		vaultPK, _ := mustKey32(vaultAddr)
		ataPK, _ := mustKey32(ataAddr)
		if p.CreateATA {
			if err := b.appendCreateATAIdempotent(iOwner, ataPK, p.Owner, mintPK); err != nil {
				return nil, err
			}
		}
		iVault := b.addKey(vaultPK, false, true)
		iATA := b.addKey(ataPK, false, true)
		iTok := b.addKey(tokPK, false, false)
		data := wenMiningIxPrefix(WENMiningTagUnstake, 8)
		data = append(data, u64LEBytes(p.Amount)...)
		b.ixs = append(b.ixs, legacyIxSpec{
			program:  progPK,
			accounts: []int{iRT, iSt, iPos, iVault, iATA, iOwner, iTok},
			data:     data,
		})

	default:
		return nil, fmt.Errorf("unsupported WEN mining stake action %q", p.Action)
	}
	return encodeLegacyMessage(p.Owner, p.Blockhash, b.specs, b.ixs)
}

// BuildWENMiningSessionMessage builds OpenSession (Tag 30), StopSession (Tag 32), or CloseSession (Tag 33).
func BuildWENMiningSessionMessage(p WENMiningSessionParams) ([]byte, error) {
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	ownerB58 := Base58(p.Owner[:])
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	skAddr, err := WENMiningSessionPDA(p.ProgramID, p.LedgerID, ownerB58, p.Reference)
	if err != nil {
		return nil, err
	}
	rtPK, _ := mustKey32(rtAddr)
	skPK, _ := mustKey32(skAddr)
	sysPK, _ := mustKey32(System)

	var specs []legacyAccountSpec
	posMap := map[[32]byte]int{}
	addKey := func(k [32]byte, signer, writable bool) int {
		if idx, ok := posMap[k]; ok {
			if signer {
				specs[idx].isSigner = true
			}
			if writable {
				specs[idx].isWritable = true
			}
			return idx
		}
		posMap[k] = len(specs)
		specs = append(specs, legacyAccountSpec{key: k, isSigner: signer, isWritable: writable})
		return len(specs) - 1
	}

	iOwner := addKey(p.Owner, true, true)
	var ixs []legacyIxSpec
	appendComputeBudgetIxs(&ixs, addKey, p.ComputeCU, p.MicroLam)

	iRT := addKey(rtPK, false, false)
	iSK := addKey(skPK, false, true)
	_ = addKey(progPK, false, false)

	switch strings.ToLower(strings.TrimSpace(p.Action)) {
	case "open":
		iSys := addKey(sysPK, false, false)
		data := wenMiningIxPrefix(WENMiningTagOpenSession, 8+32+8+8+8+8+8+1+8)
		data = append(data, u64LEBytes(p.Reference)...)
		data = append(data, p.StrategyRoot[:]...)
		data = append(data, u64LEBytes(p.FirstSlot)...)
		data = append(data, u64LEBytes(p.LastSlot)...)
		data = append(data, i64LEBytes(p.ExpiresAt)...)
		data = append(data, u64LEBytes(p.MaxEntry)...)
		data = append(data, u64LEBytes(p.MaxTurnover)...)
		if p.ReturnToBudget {
			data = append(data, 1)
		} else {
			data = append(data, 0)
		}
		data = append(data, u64LEBytes(p.Deposit)...)
		ixs = append(ixs, legacyIxSpec{
			program:  progPK,
			accounts: []int{iRT, iSK, iOwner, iSys},
			data:     data,
		})
	case "deposit":
		if p.Deposit == 0 {
			return nil, errors.New("deposit amount must be positive")
		}
		iSys := addKey(sysPK, false, false)
		data := wenMiningIxPrefix(WENMiningTagDepositSession, 8+8)
		data = append(data, u64LEBytes(p.Reference)...)
		data = append(data, u64LEBytes(p.Deposit)...)
		ixs = append(ixs, legacyIxSpec{
			program:  progPK,
			accounts: []int{iRT, iSK, iOwner, iSys},
			data:     data,
		})
	case "stop":
		data := wenMiningIxPrefix(WENMiningTagStopSession, 8)
		data = append(data, u64LEBytes(p.Reference)...)
		ixs = append(ixs, legacyIxSpec{
			program:  progPK,
			accounts: []int{iRT, iSK, iOwner},
			data:     data,
		})
	case "close":
		data := wenMiningIxPrefix(WENMiningTagCloseSession, 8)
		data = append(data, u64LEBytes(p.Reference)...)
		ixs = append(ixs, legacyIxSpec{
			program:  progPK,
			accounts: []int{iRT, iSK, iOwner},
			data:     data,
		})
	default:
		return nil, fmt.Errorf("unsupported WEN mining session action %q", p.Action)
	}
	return encodeLegacyMessage(p.Owner, p.Blockhash, specs, ixs)
}

// BuildWENMiningSubmitPriceWindowMessage packs 1..3 [Ed25519Verify, SubmitPriceWindow(8)] pairs.
// oracle.rs:102-106 enforces ed25519_ix == current_ix_index - 1 for each SubmitPriceWindow ix.
func BuildWENMiningSubmitPriceWindowMessage(p WENMiningSubmitPriceWindowParams) ([]byte, error) {
	if len(p.Reports) == 0 || len(p.Reports) > 3 {
		return nil, errors.New("SubmitPriceWindow requires 1..3 verified oracle reports")
	}
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	slot := p.Reports[0].Report.Slot
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, slot)
	if err != nil {
		return nil, err
	}
	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)
	edPK, _ := mustKey32(Ed25519ProgramID)
	sysIxPK, _ := mustKey32(SysvarInstructionsID)

	b, _ := newWENMiningMsgBuilder(p.FeePayer, p.ComputeCU, p.MicroLam)
	iRT := b.addKey(rtPK, false, false)
	iRK := b.addKey(rkPK, false, true)
	iSysIx := b.addKey(sysIxPK, false, false)
	_ = b.addKey(edPK, false, false)
	_ = b.addKey(progPK, false, false)

	seenRec := make(map[uint8]bool, len(p.Reports))
	for _, rep := range p.Reports {
		if rep.Report.Slot != slot {
			return nil, errors.New("all reports in one SubmitPriceWindow tx must target the same slot")
		}
		if rep.Report.Recorder >= 3 || seenRec[rep.Report.Recorder] {
			return nil, errors.New("invalid or duplicate recorder index in SubmitPriceWindow")
		}
		seenRec[rep.Report.Recorder] = true

		edData := BuildEd25519VerifyIxData(rep.RecorderPubkey, rep.Digest, rep.Signature)
		b.ixs = append(b.ixs, legacyIxSpec{
			program:  edPK,
			accounts: nil, // verify_ed25519_sysvar requires empty accounts slice
			data:     edData[:],
		})
		encRep := EncodeWENMiningPriceWindowReport(rep.Report)
		ixData := wenMiningIxPrefix(WENMiningTagSubmitPriceWindow, WENMiningOracleReportBytes)
		ixData = append(ixData, encRep[:]...)
		b.ixs = append(b.ixs, legacyIxSpec{
			program:  progPK,
			accounts: []int{iRT, iRK, iSysIx},
			data:     ixData,
		})
	}
	return encodeLegacyMessage(p.FeePayer, p.Blockhash, b.specs, b.ixs)
}

// BuildWENMiningClosePageBatchMessage packs up to 4 ClosePage (Tag 19) instructions into one tx.
func BuildWENMiningClosePageBatchMessage(p WENMiningReclaimRentParams) ([]byte, error) {
	if len(p.Pages) == 0 || len(p.Pages) > 4 {
		return nil, errors.New("ClosePage batch requires 1..4 pages")
	}
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)
	rentPK := p.RentPayer
	if rentPK == ([32]byte{}) {
		rentPK = p.FeePayer
	}

	b, _ := newWENMiningMsgBuilder(p.FeePayer, p.ComputeCU, p.MicroLam)
	iRT := b.addKey(rtPK, false, false)
	iRK := b.addKey(rkPK, false, true)
	iRent := b.addKey(rentPK, false, true)
	_ = b.addKey(progPK, false, false)
	for _, pg := range p.Pages {
		pgAddr, pErr := WENMiningPagePDA(p.ProgramID, rkAddr, pg)
		if pErr != nil {
			return nil, pErr
		}
		pgPK, _ := mustKey32(pgAddr)
		iPG := b.addKey(pgPK, false, true)
		data := wenMiningIxPrefix(WENMiningTagClosePage, 8+4)
		data = append(data, u64LEBytes(p.Slot)...)
		var b4 [4]byte
		binary.LittleEndian.PutUint32(b4[:], pg)
		data = append(data, b4[:]...)
		b.ixs = append(b.ixs, legacyIxSpec{
			program:  progPK,
			accounts: []int{iRT, iRK, iPG, iRent},
			data:     data,
		})
	}
	return encodeV0MessageWithALT(p.FeePayer, p.Blockhash, b.specs, b.ixs, p.AddressLookupTables)
}

// BuildWENMiningCloseShardPageBatchMessage packs up to 4 CloseShardPage (Tag 46) instructions for one shard.
func BuildWENMiningCloseShardPageBatchMessage(p WENMiningReclaimRentParams) ([]byte, error) {
	if int(p.ShardID) >= WENMiningMaxShards {
		return nil, errors.New("CloseShardPage requires valid shardId 0..31")
	}
	if len(p.Pages) == 0 || len(p.Pages) > 4 {
		return nil, errors.New("CloseShardPage batch requires 1..4 pages")
	}
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	shAddr, err := WENMiningShardPDA(p.ProgramID, rkAddr, p.ShardID)
	if err != nil {
		return nil, err
	}
	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)
	shPK, _ := mustKey32(shAddr)
	rentPK := p.RentPayer
	if rentPK == ([32]byte{}) {
		rentPK = p.FeePayer
	}

	b, _ := newWENMiningMsgBuilder(p.FeePayer, p.ComputeCU, p.MicroLam)
	iRT := b.addKey(rtPK, false, false)
	iRK := b.addKey(rkPK, false, true)
	iSH := b.addKey(shPK, false, true)
	iRent := b.addKey(rentPK, false, true)
	_ = b.addKey(progPK, false, false)
	for _, pg := range p.Pages {
		spAddr, pErr := WENMiningShardPagePDA(p.ProgramID, rkAddr, p.ShardID, pg)
		if pErr != nil {
			return nil, pErr
		}
		spPK, _ := mustKey32(spAddr)
		iSP := b.addKey(spPK, false, true)
		data := wenMiningIxPrefix(WENMiningTagCloseShardPage, 8+1+4)
		data = append(data, u64LEBytes(p.Slot)...)
		data = append(data, p.ShardID)
		var b4 [4]byte
		binary.LittleEndian.PutUint32(b4[:], pg)
		data = append(data, b4[:]...)
		b.ixs = append(b.ixs, legacyIxSpec{
			program:  progPK,
			accounts: []int{iRT, iRK, iSH, iSP, iRent},
			data:     data,
		})
	}
	return encodeV0MessageWithALT(p.FeePayer, p.Blockhash, b.specs, b.ixs, p.AddressLookupTables)
}

// BuildWENMiningCloseShardBatchMessage packs up to 16 CloseShard (Tag 47) instructions into one tx.
func BuildWENMiningCloseShardBatchMessage(p WENMiningReclaimRentParams) ([]byte, error) {
	if len(p.ShardIDs) == 0 || len(p.ShardIDs) > 16 {
		return nil, errors.New("CloseShard batch requires 1..16 shard IDs")
	}
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)
	rentPK := p.RentPayer
	if rentPK == ([32]byte{}) {
		rentPK = p.FeePayer
	}

	b, _ := newWENMiningMsgBuilder(p.FeePayer, p.ComputeCU, p.MicroLam)
	iRT := b.addKey(rtPK, false, false)
	iRK := b.addKey(rkPK, false, true)
	iRent := b.addKey(rentPK, false, true)
	_ = b.addKey(progPK, false, false)
	seen := make(map[uint8]bool, len(p.ShardIDs))
	for _, sid := range p.ShardIDs {
		if int(sid) >= WENMiningMaxShards || seen[sid] {
			return nil, fmt.Errorf("invalid or duplicate shardId %d", sid)
		}
		seen[sid] = true
		shAddr, sErr := WENMiningShardPDA(p.ProgramID, rkAddr, sid)
		if sErr != nil {
			return nil, sErr
		}
		shPK, _ := mustKey32(shAddr)
		iSH := b.addKey(shPK, false, true)
		data := wenMiningIxPrefix(WENMiningTagCloseShard, 8+1)
		data = append(data, u64LEBytes(p.Slot)...)
		data = append(data, sid)
		b.ixs = append(b.ixs, legacyIxSpec{
			program:  progPK,
			accounts: []int{iRT, iRK, iSH, iRent},
			data:     data,
		})
	}
	return encodeV0MessageWithALT(p.FeePayer, p.Blockhash, b.specs, b.ixs, p.AddressLookupTables)
}

// BuildWENMiningCloseRoundMessage builds CloseRound (Tag 20).
func BuildWENMiningCloseRoundMessage(p WENMiningReclaimRentParams) ([]byte, error) {
	progPK, err := mustKey32(p.ProgramID)
	if err != nil {
		return nil, err
	}
	rtAddr, err := WENMiningRuntimePDA(p.ProgramID, p.LedgerID)
	if err != nil {
		return nil, err
	}
	rkAddr, err := WENMiningRoundPDA(p.ProgramID, p.LedgerID, p.Slot)
	if err != nil {
		return nil, err
	}
	rtPK, _ := mustKey32(rtAddr)
	rkPK, _ := mustKey32(rkAddr)
	rentPK := p.RentPayer
	if rentPK == ([32]byte{}) {
		rentPK = p.FeePayer
	}

	b, _ := newWENMiningMsgBuilder(p.FeePayer, p.ComputeCU, p.MicroLam)
	iRT := b.addKey(rtPK, false, false)
	iRK := b.addKey(rkPK, false, true)
	iRent := b.addKey(rentPK, false, true)
	_ = b.addKey(progPK, false, false)
	data := wenMiningIxPrefix(WENMiningTagCloseRound, 8)
	data = append(data, u64LEBytes(p.Slot)...)
	b.ixs = append(b.ixs, legacyIxSpec{
		program:  progPK,
		accounts: []int{iRT, iRK, iRent},
		data:     data,
	})
	return encodeLegacyMessage(p.FeePayer, p.Blockhash, b.specs, b.ixs)
}
