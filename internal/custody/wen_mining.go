package custody

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/qa8"
)

// EffectiveDevnetProgramID returns FASED_WEN_DEVNET_PROGRAM_ID when set to a
// valid Solana Base58 address, or the pinned Devnet WEN mining program ID otherwise.
func EffectiveDevnetProgramID() string {
	if qa8.Enabled {
		return qa8.Program
	}
	if ov := strings.TrimSpace(os.Getenv("FASED_WEN_DEVNET_PROGRAM_ID")); ov != "" {
		if _, _, err := ValidateSolanaPublicAddress(ov); err == nil {
			return ov
		}
	}
	return onchain.WENMiningDevnetProgramID
}

// EffectiveDevnetLedgerID returns FASED_WEN_DEVNET_LEDGER_ID when set to a
// valid Solana Base58 address, or the pinned Devnet WEN mining ledger ID otherwise.
func EffectiveDevnetLedgerID() string {
	if qa8.Enabled {
		return qa8.Ledger
	}
	if ov := strings.TrimSpace(os.Getenv("FASED_WEN_DEVNET_LEDGER_ID")); ov != "" {
		if _, _, err := ValidateSolanaPublicAddress(ov); err == nil {
			return ov
		}
	}
	return onchain.WENMiningDevnetLedgerID
}

const (
	MiningOpCommit            = "mining.wen.commit"
	MiningOpReveal            = "mining.wen.reveal"
	MiningOpClaim             = "mining.wen.claim"
	MiningOpClaimSat          = "mining.wen.claim_sat"
	MiningOpClaimBtc          = "mining.wen.claim_btc"
	MiningOpClaimSatBatch     = "mining.wen.claim_sat_batch"
	MiningOpClaimBtcBatch     = "mining.wen.claim_btc_batch"
	MiningOpReclaimLp         = "mining.wen.reclaim_lp"
	MiningOpCloseNonce        = "mining.wen.close_nonce"
	MiningOpSession           = "mining.wen.session"
	MiningOpStake             = "mining.wen.stake"
	MiningOpActivateStake     = "mining.wen.activate_stake"
	MiningOpUnstake           = "mining.wen.unstake"
	MiningOpClaimStaking      = "mining.wen.claim_staking"
	MiningOpFallbackSettle    = "mining.wen.fallback_settle"
	MiningOpSubmitPriceWindow = "mining.wen.submit_price_window"
	MiningOpOpenRound         = "mining.wen.open_round"
	MiningOpReclaimRent       = "mining.wen.reclaim_rent"
	MiningOpFcodDeposit       = "mining.fcod.deposit"
	MiningOpFcodRedeem        = "mining.fcod.redeem"

	// MaxDailyFallbackGasLamports enforces the 0.005 SOL/day Tier 2 crank ceiling inside fased-signer.
	MaxDailyFallbackGasLamports = uint64(5_000_000)
	// DefaultMaxDailyKeeperGasLamports enforces the default 0.025 SOL/day Self-Keeper ceiling inside fased-signer.
	DefaultMaxDailyKeeperGasLamports = uint64(25_000_000)
	// MaxAllowedDailyKeeperGasLamports bounds the owner-configurable Self-Keeper gas ceiling (0.10 SOL/day).
	MaxAllowedDailyKeeperGasLamports = uint64(100_000_000)
)

// EffectiveFcodStakingConfig returns the configured FCOD/xFCOD SPL Share Vault
// (programID, fcodMint) for a cluster, or ok=false when the vault is in read-only preview mode.
func EffectiveFcodStakingConfig(cluster string) (programID, fcodMint string, ok bool) {
	c := strings.ToLower(strings.TrimSpace(cluster))
	if c == "" {
		c = "devnet"
	}
	var prog, mint string
	switch c {
	case "mainnet-beta":
		// Release builds strictly forbid env-injected Mainnet FCOD staking overrides;
		// Mainnet FCOD staking must come exclusively from a verified signed manifest.
		if onchain.IsReleaseBuild() {
			return "", "", false
		}
		if strings.ToLower(strings.TrimSpace(os.Getenv("FASED_FCOD_MAINNET_ENABLED"))) != "true" {
			return "", "", false
		}
		prog = strings.TrimSpace(os.Getenv("FASED_FCOD_MAINNET_STAKING_PROGRAM_ID"))
		mint = strings.TrimSpace(os.Getenv("FASED_FCOD_MAINNET_MINT"))
	default:
		prog = firstStr(strings.TrimSpace(os.Getenv("FASED_FCOD_DEVNET_STAKING_PROGRAM_ID")), firstStr(strings.TrimSpace(os.Getenv("FASED_FCOD_STAKING_PROGRAM_ID")), onchain.FcodStakingDevnetProgramID))
		mint = firstStr(strings.TrimSpace(os.Getenv("FASED_FCOD_DEVNET_MINT")), firstStr(strings.TrimSpace(os.Getenv("FASED_FCOD_MINT")), onchain.FcodStakingDevnetMint))
	}
	if prog == "" || mint == "" {
		return "", "", false
	}
	if _, _, err := ValidateSolanaPublicAddress(prog); err != nil {
		return "", "", false
	}
	if _, _, err := ValidateSolanaPublicAddress(mint); err != nil {
		return "", "", false
	}
	return prog, mint, true
}

// EffectiveFcodStakingConfigFromManifest resolves the active FCOD/xFCOD SPL Share Vault
// from a verified signed deployment manifest when present, falling back to EffectiveFcodStakingConfig.
func EffectiveFcodStakingConfigFromManifest(cluster string, vm *onchain.WENMiningVerifiedManifest) (programID, fcodMint string, pin *onchain.WENMiningManifestFcodPin, ok bool) {
	c := strings.ToLower(strings.TrimSpace(cluster))
	if c == "" {
		c = "devnet"
	}
	if vm != nil && vm.Compatible {
		if cl, exists := vm.Payload.Clusters[c]; exists && cl.Status == "active" && cl.FcodStaking != nil {
			prog := strings.TrimSpace(cl.FcodStaking.ProgramID)
			mint := strings.TrimSpace(cl.FcodStaking.Mint)
			if prog != "" && mint != "" {
				if _, _, err := ValidateSolanaPublicAddress(prog); err == nil {
					if _, _, err := ValidateSolanaPublicAddress(mint); err == nil {
						pinCopy := *cl.FcodStaking
						pinCopy.ProgramID = prog
						pinCopy.Mint = mint
						return prog, mint, &pinCopy, true
					}
				}
			}
		}
	}
	prog, mint, baseOK := EffectiveFcodStakingConfig(c)
	return prog, mint, nil, baseOK
}

// AllMiningOperations returns all WEN mining native RoleMining custody operations.
func AllMiningOperations() []string {
	return []string{
		MiningOpCommit,
		MiningOpReveal,
		MiningOpClaim,
		MiningOpClaimSat,
		MiningOpClaimBtc,
		MiningOpClaimSatBatch,
		MiningOpClaimBtcBatch,
		MiningOpReclaimLp,
		MiningOpCloseNonce,
		MiningOpSession,
		MiningOpStake,
		MiningOpActivateStake,
		MiningOpUnstake,
		MiningOpClaimStaking,
		MiningOpFallbackSettle,
		MiningOpSubmitPriceWindow,
		MiningOpOpenRound,
		MiningOpReclaimRent,
		MiningOpFcodDeposit,
		MiningOpFcodRedeem,
	}
}

// normalizeMiningOp upgrades legacy "mining.lv1x.*" policy/request names to canonical "mining.wen.*".
func normalizeMiningOp(op string) string {
	clean := strings.TrimSpace(op)
	if strings.HasPrefix(clean, "mining.lv1x.") {
		return "mining.wen." + strings.TrimPrefix(clean, "mining.lv1x.")
	}
	return clean
}

func normalizeMiningOps(ops []string) []string {
	if len(ops) == 0 {
		return ops
	}
	out := make([]string, 0, len(ops))
	for _, op := range ops {
		n := normalizeMiningOp(op)
		if n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// MiningFeeEstimateLamports is the signer reservation estimate for mining transactions.
const MiningFeeEstimateLamports uint64 = 10_000

// MiningTaskFeeReserveLamports adds headroom for a full 1.4M compute
// units at the default priority cap. This is a preflight allowance only.
const MiningTaskFeeReserveLamports = MiningFeeEstimateLamports + (1_400_000*maxPriorityFeeMicroLamport+999_999)/1_000_000

// MiningPolicy bounds WEN mining authority on RoleMining wallets.
// Devnet uses the pinned WEN mining program/ledger by default; Mainnet stays strictly
// gated behind signed manifest verification + live BPF ELF check + AllowMainnet owner step-up.
type MiningPolicy struct {
	Cluster                   string   `json:"cluster"` // devnet | mainnet-beta
	ProgramID                 string   `json:"programId"`
	LedgerID                  string   `json:"ledgerId"`
	ExpectedELFSHA256         string   `json:"expectedElfSha256"`
	MaxSOLPerRoundLamport     uint64   `json:"maxSolPerRoundLamports,string"`
	MaxDailySOLLamports       uint64   `json:"maxDailySolLamports,string"`
	AllowedStrategies         []string `json:"allowedStrategies"`
	AutoClaim                 bool     `json:"autoClaim"`
	AllowPasswordlessSessions bool     `json:"allowPasswordlessSessions,omitempty"`
	AutoStakeWensat           bool     `json:"autoStakeWensat,omitempty"`
	AllowFallbackCrank        bool     `json:"allowFallbackCrank,omitempty"`
	AllowSelfKeeper           bool     `json:"allowSelfKeeper,omitempty"`
	MaxDailyKeeperGasLamports uint64   `json:"maxDailyKeeperGasLamports,string,omitempty"`
	AllowMainnet              bool     `json:"allowMainnet,omitempty"`
}

// WENMiningCommitItem represents one range leg inside an atomic multi-range Commit tx.
type WENMiningCommitItem struct {
	EntryIndex     uint32 `json:"entryIndex"`
	Nonce          uint64 `json:"nonce,string"`
	Selection      uint8  `json:"selection"`
	AmountLamports uint64 `json:"amountLamports,string"`
	SaltHex        string `json:"saltHex"`
}

// WENMiningRevealItem represents one commit leg inside a batched RevealPageBatch (37) tx.
type WENMiningRevealItem struct {
	EntryRow  uint8  `json:"entryRow"`
	Selection uint8  `json:"selection"`
	SaltHex   string `json:"saltHex"`
}

// WENMiningClaimDest describes a single row's destination routing inside a batched SOL claim.
// When SessionRef != 0, Custody derives the owner's Session PDA directly so external callers cannot redirect funds.
type WENMiningClaimDest struct {
	Row            uint8  `json:"row"`
	SessionRef     uint64 `json:"sessionRef,string,omitempty"`
	ReturnToBudget bool   `json:"returnToBudget,omitempty"`
}

// WENMiningRequest parameterizes a mining.wen.* review.
type WENMiningRequest struct {
	Cluster              string                                 `json:"cluster,omitempty"`
	ProgramID            string                                 `json:"programId,omitempty"`
	LedgerID             string                                 `json:"ledgerId,omitempty"`
	RoundSlot            uint64                                 `json:"roundSlot,string"`
	ShardID              uint8                                  `json:"shardId"`
	Page                 uint32                                 `json:"page"`
	EntryIndex           uint32                                 `json:"entryIndex"`
	EntryRow             uint8                                  `json:"entryRow"`
	Nonce                uint64                                 `json:"nonce,string"`
	Selection            uint8                                  `json:"selection"` // 0..4 (A..E bucket)
	AmountLamports       uint64                                 `json:"amountLamports,string"`
	SatAmountAtoms       uint64                                 `json:"satAmountAtoms,string,omitempty"`
	SaltHex              string                                 `json:"saltHex,omitempty"`
	CommitItems          []WENMiningCommitItem                  `json:"commitItems,omitempty"`
	RevealItems          []WENMiningRevealItem                  `json:"revealItems,omitempty"`
	ClaimDests           []WENMiningClaimDest                   `json:"claimDests,omitempty"`
	PrependOpenRound     bool                                   `json:"prependOpenRound,omitempty"`
	GovernanceConfigAddr string                                 `json:"governanceConfigAddr,omitempty"`
	EntriesMask          uint8                                  `json:"entriesMask,omitempty"`
	BtcMint              string                                 `json:"btcMint,omitempty"`
	CreateATA            bool                                   `json:"createAta,omitempty"`
	SolEscape            bool                                   `json:"solEscape,omitempty"`
	PartialDualEscape    bool                                   `json:"partialDualEscape,omitempty"`
	FallbackStep         string                                 `json:"fallbackStep,omitempty"` // merge_shards | begin | scan_pages | allocate_pages | finish
	ShardIDs             []uint8                                `json:"shardIds,omitempty"`
	StartPage            uint32                                 `json:"startPage,omitempty"`
	PageCount            uint8                                  `json:"pageCount,omitempty"`
	SessionAction        string                                 `json:"sessionAction,omitempty"` // open | deposit | stop | close
	SessionRef           uint64                                 `json:"sessionRef,string,omitempty"`
	MaxEntry             uint64                                 `json:"maxEntry,string,omitempty"`
	MaxTurnover          uint64                                 `json:"maxTurnover,string,omitempty"`
	FirstSlot            uint64                                 `json:"firstSlot,string,omitempty"`
	LastSlot             uint64                                 `json:"lastSlot,string,omitempty"`
	ExpiresAt            int64                                  `json:"expiresAt,omitempty"`
	ReturnToBudget       *bool                                  `json:"returnToBudget,omitempty"`
	StrategyRootHex      string                                 `json:"strategyRootHex,omitempty"`
	StrategyID           string                                 `json:"strategyId,omitempty"`
	FcodProgramID        string                                 `json:"fcodProgramId,omitempty"`
	FcodMint             string                                 `json:"fcodMint,omitempty"`
	FcodAmountAtoms      uint64                                 `json:"fcodAmountAtoms,string,omitempty"`
	FcodMinOutAtoms      uint64                                 `json:"fcodMinOutAtoms,string,omitempty"`
	OracleReports        []onchain.WENMiningOracleReportPayload `json:"oracleReports,omitempty"`
	RuntimeRecorders     []string                               `json:"runtimeRecorders,omitempty"`
	OpenShardCount       uint8                                  `json:"openShardCount,omitempty"`
	OpenInnerBps         uint16                                 `json:"openInnerBps,omitempty"`
	OpenOuterBps         uint16                                 `json:"openOuterBps,omitempty"`
	ReclaimAction        string                                 `json:"reclaimAction,omitempty"`
	ReclaimPages         []uint32                               `json:"reclaimPages,omitempty"`
	ReclaimRentPayer     string                                 `json:"reclaimRentPayer,omitempty"`
	AddressLookupTables  []onchain.AddressLookupTable           `json:"addressLookupTables,omitempty"`
}

// isMiningOperation returns true when op is one of the WEN mining native mining actions.
func isMiningOperation(op string) bool {
	switch op {
	case MiningOpCommit, MiningOpReveal, MiningOpClaim, MiningOpClaimSat, MiningOpClaimBtc,
		MiningOpClaimSatBatch, MiningOpClaimBtcBatch, MiningOpReclaimLp, MiningOpCloseNonce,
		MiningOpSession, MiningOpStake, MiningOpActivateStake, MiningOpUnstake, MiningOpClaimStaking,
		MiningOpFallbackSettle, MiningOpSubmitPriceWindow, MiningOpOpenRound, MiningOpReclaimRent,
		MiningOpFcodDeposit, MiningOpFcodRedeem:
		return true
	default:
		return false
	}
}

func isMiningKeeperGasOp(op string) bool {
	switch op {
	case MiningOpFallbackSettle, MiningOpSubmitPriceWindow, MiningOpOpenRound, MiningOpReclaimRent:
		return true
	default:
		return false
	}
}

func effectiveDailyKeeperGasCap(mPol *MiningPolicy) uint64 {
	if mPol != nil && mPol.AllowSelfKeeper {
		if mPol.MaxDailyKeeperGasLamports > 0 {
			return mPol.MaxDailyKeeperGasLamports
		}
		return DefaultMaxDailyKeeperGasLamports
	}
	return MaxDailyFallbackGasLamports
}

func isMiningAutonomousKeeperOpAllowed(op string, mPol *MiningPolicy) bool {
	if mPol == nil {
		return false
	}
	switch op {
	case MiningOpFallbackSettle, MiningOpSubmitPriceWindow:
		return mPol.AllowFallbackCrank || mPol.AllowSelfKeeper
	case MiningOpOpenRound, MiningOpReclaimRent:
		return mPol.AllowSelfKeeper
	default:
		return false
	}
}

func isMiningClaimOp(op string) bool {
	switch op {
	case MiningOpClaim, MiningOpClaimSat, MiningOpClaimBtc,
		MiningOpClaimSatBatch, MiningOpClaimBtcBatch, MiningOpReclaimLp, MiningOpCloseNonce,
		MiningOpActivateStake, MiningOpClaimStaking:
		return true
	default:
		return false
	}
}

// bindMiningNetwork prepares pins and limits only. It never adds operations,
// connections or automatic approvals to a baseline, restored or derived key.
func bindMiningNetwork(p WalletPolicy, cluster string) WalletPolicy {
	if p.Role != RoleMining || p.Mining != nil || (cluster != "devnet" && cluster != "mainnet-beta") {
		return p
	}
	p.Mining = NormalizeMiningPolicy(&MiningPolicy{
		Cluster: cluster, MaxSOLPerRoundLamport: p.SOLCap.MaxPerTxRaw, MaxDailySOLLamports: p.SOLCap.MaxDailyRaw,
	})
	p.PolicyHash = ComputePolicyHash(p)
	return p
}

// MiningConfigured reports configuration for the UI, never signer authorization.
func (w WalletPublic) MiningConfigured() bool {
	m := w.Policy.Mining
	if w.Role != RoleMining || w.Custody != CustodyNativeSigner || !w.RPC.Configured || !supportedMiningRPC(w.RPC) || m == nil ||
		w.Policy.Frozen || w.Policy.Draining || w.Policy.Archived || w.RPC.Cluster != m.Cluster ||
		m.MaxSOLPerRoundLamport == 0 || m.MaxDailySOLLamports == 0 || !slices.Contains(w.Policy.Operations, MiningOpCommit) {
		return false
	}
	return m.Cluster == "devnet" || (m.Cluster == "mainnet-beta" && m.AllowMainnet &&
		m.ProgramID != "" && m.LedgerID != "" && m.ExpectedELFSHA256 != "")
}

func dormantMainnetPolicy(m *MiningPolicy) bool {
	return m != nil && m.Cluster == "mainnet-beta" && !m.AllowMainnet &&
		!m.AllowPasswordlessSessions && !m.AutoClaim && !m.AutoStakeWensat &&
		!m.AllowFallbackCrank && !m.AllowSelfKeeper && m.MaxDailyKeeperGasLamports == 0 &&
		m.ProgramID == "" && m.LedgerID == "" && m.ExpectedELFSHA256 == "" &&
		len(m.AllowedStrategies) == 0 && m.MaxSOLPerRoundLamport <= m.MaxDailySOLLamports
}

func NormalizeMiningPolicy(m *MiningPolicy) *MiningPolicy {
	if m == nil {
		return nil
	}
	cp := *m
	cp.Cluster = strings.ToLower(strings.TrimSpace(cp.Cluster))
	if cp.Cluster == "" {
		cp.Cluster = "devnet"
	}
	cp.ProgramID = strings.TrimSpace(cp.ProgramID)
	cp.LedgerID = strings.TrimSpace(cp.LedgerID)
	cp.ExpectedELFSHA256 = strings.ToLower(strings.TrimSpace(cp.ExpectedELFSHA256))
	cp.AllowedStrategies = uniqueSortedTrimmed(cp.AllowedStrategies, true)
	if cp.Cluster == "devnet" {
		if cp.ProgramID == "" {
			cp.ProgramID = EffectiveDevnetProgramID()
		}
		if cp.LedgerID == "" {
			cp.LedgerID = EffectiveDevnetLedgerID()
		}
		if cp.ExpectedELFSHA256 == "" {
			if qa8.Enabled && cp.ProgramID == qa8.Program {
				cp.ExpectedELFSHA256 = qa8.Digest
			} else if cp.ProgramID == onchain.WENMiningDevnetQAProgramID {
				cp.ExpectedELFSHA256 = onchain.WENMiningDevnetQAELFSHA256
			} else {
				cp.ExpectedELFSHA256 = onchain.WENMiningDevnetELFSHA256
			}
		}
	}
	return &cp
}

func ValidateMiningPolicyForUpdate(m *MiningPolicy) error {
	return ValidateMiningPolicyWithManifest(m, nil)
}

func ValidateMiningPolicyWithManifest(m *MiningPolicy, manifest *onchain.WENMiningVerifiedManifest) error {
	if m == nil {
		return nil
	}
	norm := NormalizeMiningPolicy(m)
	if qa8.Enabled && (norm.Cluster != "devnet" || norm.ProgramID != qa8.Program || norm.LedgerID != qa8.Ledger || norm.ExpectedELFSHA256 != qa8.Digest || norm.AllowMainnet) {
		return ErrPolicyDenied
	}
	switch norm.Cluster {
	case "devnet":
		effProg := EffectiveDevnetProgramID()
		effLedger := EffectiveDevnetLedgerID()
		expProg := effProg
		expLedger := effLedger
		if manifest != nil && manifest.Compatible {
			if dc, ok := manifest.Payload.Clusters["devnet"]; ok && dc.Status == "active" && dc.ProgramID != "" {
				// Honor explicit devnet env overrides (e.g. interactive QA / fast-staging programs)
				// matching internal/wenmining/rpc_read.go; otherwise prefer active verified manifest.
				if effProg == onchain.WENMiningDevnetProgramID {
					expProg = dc.ProgramID
				}
				if effLedger == onchain.WENMiningDevnetLedgerID {
					expLedger = dc.LedgerID
				}
			}
		}
		isAllowedProg := norm.ProgramID == expProg ||
			norm.ProgramID == onchain.WENMiningDevnetProgramID ||
			norm.ProgramID == onchain.WENMiningDevnetQAProgramID
		if !isAllowedProg {
			return fmt.Errorf("%w: devnet WEN mining program must match pinned %s (or devnet-qa %s)", ErrPolicyDenied, expProg, onchain.WENMiningDevnetQAProgramID)
		}
		isAllowedLedger := norm.LedgerID == expLedger ||
			norm.LedgerID == onchain.WENMiningDevnetLedgerID ||
			norm.LedgerID == onchain.WENMiningDevnetQALedgerID
		if !isAllowedLedger {
			return fmt.Errorf("%w: devnet WEN mining ledger must match pinned %s (or devnet-qa %s)", ErrPolicyDenied, expLedger, onchain.WENMiningDevnetQALedgerID)
		}
	case "mainnet-beta":
		if manifest == nil {
			return fmt.Errorf("%w: mainnet WEN mining requires a verified signed WEN manifest in signer", ErrPolicyDenied)
		}
		if !manifest.Compatible {
			return fmt.Errorf("%w: %s", ErrPolicyDenied, firstStr(manifest.CompatibilityError, "manifest incompatible with this Fased build"))
		}
		cl, ok := manifest.Payload.Clusters["mainnet-beta"]
		if !ok || cl.Status != "active" || cl.ProgramID == "" || cl.LedgerID == "" {
			return fmt.Errorf("%w: mainnet WEN mining deployment is still pending in signed manifest", ErrPolicyDenied)
		}
		if !norm.AllowMainnet {
			return fmt.Errorf("%w: owner must explicitly opt into AllowMainnet via step-up approval", ErrPolicyDenied)
		}
		if norm.ProgramID != cl.ProgramID || norm.LedgerID != cl.LedgerID || !strings.EqualFold(norm.ExpectedELFSHA256, cl.ExpectedELFSHA256) {
			return fmt.Errorf("%w: mainnet WEN mining policy pins must match signed manifest", ErrPolicyDenied)
		}
	default:
		return fmt.Errorf("%w: unsupported WEN mining cluster %q", ErrPolicyDenied, norm.Cluster)
	}
	if _, _, err := ValidateSolanaPublicAddress(norm.ProgramID); err != nil {
		return fmt.Errorf("invalid WEN mining program ID: %w", err)
	}
	if _, _, err := ValidateSolanaPublicAddress(norm.LedgerID); err != nil {
		return fmt.Errorf("invalid WEN mining ledger ID: %w", err)
	}
	if len(norm.ExpectedELFSHA256) != 64 {
		return errors.New("WEN mining expectedElfSha256 must be 64-char hex")
	}
	if _, err := hex.DecodeString(norm.ExpectedELFSHA256); err != nil {
		return errors.New("WEN mining expectedElfSha256 must be valid lowercase hex")
	}
	if norm.AllowPasswordlessSessions && (norm.Cluster != "devnet" || norm.MaxSOLPerRoundLamport == 0 || norm.MaxDailySOLLamports == 0) {
		return fmt.Errorf("%w: passwordless sessions require Devnet and positive round and daily limits", ErrPolicyDenied)
	}
	if norm.MaxDailySOLLamports > 0 && norm.MaxSOLPerRoundLamport > norm.MaxDailySOLLamports {
		return errors.New("maxSolPerRoundLamports cannot exceed maxDailySolLamports")
	}
	if norm.MaxDailyKeeperGasLamports > MaxAllowedDailyKeeperGasLamports {
		return fmt.Errorf("maxDailyKeeperGasLamports cannot exceed %d lamports", MaxAllowedDailyKeeperGasLamports)
	}
	return nil
}

func IsMiningPolicyTighterOrEqual(prev, next *MiningPolicy) bool {
	if prev == nil && next == nil {
		return true
	}
	if prev == nil && next != nil {
		// Adding a MiningPolicy expands capability surface -> require explicit owner confirm.
		return false
	}
	if prev != nil && next == nil {
		return true
	}
	p := NormalizeMiningPolicy(prev)
	n := NormalizeMiningPolicy(next)
	if p.Cluster != n.Cluster || p.ProgramID != n.ProgramID || p.LedgerID != n.LedgerID || p.ExpectedELFSHA256 != n.ExpectedELFSHA256 {
		return false
	}
	if !p.AllowMainnet && n.AllowMainnet {
		return false
	}
	if !p.AllowPasswordlessSessions && n.AllowPasswordlessSessions {
		return false
	}
	if !p.AutoClaim && n.AutoClaim {
		return false
	}
	if !p.AutoStakeWensat && n.AutoStakeWensat {
		return false
	}
	if !p.AllowFallbackCrank && n.AllowFallbackCrank {
		return false
	}
	if !p.AllowSelfKeeper && n.AllowSelfKeeper {
		return false
	}
	if effectiveDailyKeeperGasCap(n) > effectiveDailyKeeperGasCap(p) {
		return false
	}
	if n.MaxSOLPerRoundLamport > p.MaxSOLPerRoundLamport || n.MaxDailySOLLamports > p.MaxDailySOLLamports {
		return false
	}
	if !isSubset(n.AllowedStrategies, p.AllowedStrategies) {
		return false
	}
	return true
}

func isFrozenExemptReveal(w WalletPublic, op string) bool {
	return w.Role == RoleMining && w.Custody == CustodyNativeSigner && op == MiningOpReveal
}

func isDrainingAllowedMiningOp(op string) bool {
	switch op {
	case MiningOpReveal,
		MiningOpClaim, MiningOpClaimSat, MiningOpClaimBtc, MiningOpClaimSatBatch, MiningOpClaimBtcBatch,
		MiningOpCloseNonce, MiningOpReclaimLp,
		MiningOpActivateStake, MiningOpUnstake, MiningOpClaimStaking, MiningOpFcodRedeem,
		MiningOpFallbackSettle, MiningOpReclaimRent:
		return true
	default:
		return false
	}
}

func (s *Service) isDrainingAllowedTransferDestLocked(ctx context.Context, w WalletPublic, dest string) bool {
	destAddr, _, destHandleForm, err := s.resolveDestinationAddressLocked(ctx, dest)
	if err != nil {
		return false
	}
	if _, isVault := s.isOwnedWalletAddressLocked(ctx, destAddr); isVault {
		return true
	}
	if w.Policy.Sweep != nil && w.Policy.Sweep.Enabled && strings.TrimSpace(w.Policy.Sweep.Destination) != "" {
		if sd, _, sdHandle, sErr := s.resolveDestinationAddressLocked(ctx, w.Policy.Sweep.Destination); sErr == nil {
			if sd == destAddr || (sdHandle != "" && sdHandle == destHandleForm) {
				return true
			}
		}
	}
	return false
}

func (s *Service) checkWalletLifecycleExecutionLocked(ctx context.Context, w WalletPublic, op, dest string) error {
	if w.Policy.Archived {
		return fmt.Errorf("%w: wallet is archived", ErrPolicyDenied)
	}
	if w.Policy.Frozen && !isFrozenExemptReveal(w, op) {
		return fmt.Errorf("%w: wallet is frozen", ErrPolicyDenied)
	}
	if w.Policy.Draining {
		if isMiningOperation(op) {
			if !isDrainingAllowedMiningOp(op) {
				return fmt.Errorf("%w: wallet is draining from mining; operation %q is disabled", ErrPolicyDenied, op)
			}
			return nil
		}
		switch op {
		case "solana.closeTokenAccount", "solana.batchCloseTokenAccount", "solana.burnAndCloseTokenAccount":
			return nil
		case "solana.nativeTransfer", "solana.splTransferChecked":
			if !s.isDrainingAllowedTransferDestLocked(ctx, w, dest) {
				return fmt.Errorf("%w: wallet is draining from mining; transfers are restricted to an owned vault or sweep destination", ErrPolicyDenied)
			}
			return nil
		default:
			return fmt.Errorf("%w: wallet is draining from mining; operation %q is disabled", ErrPolicyDenied, op)
		}
	}
	return nil
}

func allowMiningAutonomousExecution(w WalletPublic, rev WalletReview, actor string) bool {
	if w.Role != RoleMining || w.Custody != CustodyNativeSigner || w.Policy.Archived {
		return false
	}
	if w.Policy.Frozen && !isFrozenExemptReveal(w, rev.Operation) {
		return false
	}
	if w.Policy.Draining && !isDrainingAllowedMiningOp(rev.Operation) {
		return false
	}
	if !isMiningOperation(rev.Operation) || !rev.IsBotOrAuto {
		return false
	}
	if !rev.matchesWallet(w) {
		return false
	}
	normM := NormalizeMiningPolicy(w.Policy.Mining)
	if normM == nil {
		return false
	}
	if normM.Cluster == "mainnet-beta" && (!normM.AllowMainnet || normM.ProgramID == "" || rev.MiningCluster != "mainnet-beta") {
		return false
	}
	actorClean := strings.TrimSpace(actor)
	if actorClean != "mining-engine" && (!strings.HasPrefix(actorClean, "task:") || strings.TrimSpace(strings.TrimPrefix(actorClean, "task:")) == "") {
		return false
	}
	// Reveal transfers 0 SOL and prevents irreversible 10% unrevealed forfeiture,
	// so locally sealed commits are ALWAYS auto-revealable across all RoleMining
	// approval modes independent of AutoClaim.
	if rev.Operation == MiningOpReveal {
		return true
	}
	// Semi-Auto permits unattended zero-principal claim/close-nonce/activate-stake txs
	// when AutoClaim is enabled; BoundedAuto adds bounded commits, optional AutoStakeWensat,
	// and optional Tier 2 fallback cranks within strict daily caps. Unstake stays manual-only.
	if w.Policy.ApprovalMode == ApprovalManualReview {
		return false
	}
	if rev.Operation == MiningOpUnstake || rev.Operation == MiningOpFcodDeposit || rev.Operation == MiningOpFcodRedeem {
		return false
	}
	if isMiningKeeperGasOp(rev.Operation) {
		return (w.Policy.ApprovalMode == ApprovalSemiAuto || w.Policy.ApprovalMode == ApprovalBoundedAuto) &&
			isMiningAutonomousKeeperOpAllowed(rev.Operation, normM)
	}
	if w.Policy.ApprovalMode == ApprovalSemiAuto {
		return isMiningClaimOp(rev.Operation) && normM.AutoClaim
	}
	if w.Policy.ApprovalMode != ApprovalBoundedAuto {
		return false
	}
	if isMiningClaimOp(rev.Operation) {
		return normM.AutoClaim
	}
	if rev.Operation == MiningOpStake {
		return normM.AutoStakeWensat
	}
	if w.Policy.AutoApproveMaxUSD <= 0 || rev.EstimatedUSD <= 0 || rev.EstimatedUSD > w.Policy.AutoApproveMaxUSD {
		return false
	}
	if normM.MaxSOLPerRoundLamport == 0 || normM.MaxDailySOLLamports == 0 || rev.AmountRaw > normM.MaxSOLPerRoundLamport {
		return false
	}
	return true
}

// AllowAutoSweepExecution reports whether a prepared review may execute autonomously under actor
// "self-keeper:auto-sweep" because its destination matches the owner-pinned Policy.Sweep.Destination.
func (s *Service) AllowAutoSweepExecution(ctx context.Context, w WalletPublic, rev WalletReview, actor string) bool {
	if s == nil || strings.TrimSpace(actor) != "self-keeper:auto-sweep" || !rev.IsBotOrAuto {
		return false
	}
	if w.Custody != CustodyNativeSigner || w.Role == RoleVault || w.Policy.Frozen || w.Policy.Archived {
		return false
	}
	if w.Policy.ApprovalMode == ApprovalManualReview || w.Policy.Sweep == nil || !w.Policy.Sweep.Enabled {
		return false
	}
	if rev.Operation != "solana.nativeTransfer" && (rev.Operation != "solana.splTransferChecked" || !w.Policy.Sweep.SweepTokens) {
		return false
	}
	if !rev.matchesWallet(w) {
		return false
	}
	rawDest := strings.TrimSpace(w.Policy.Sweep.Destination)
	if rawDest == "" {
		return false
	}
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return false
	}
	swDest, _, _, err := s.resolveDestinationAddressLocked(ctx, rawDest)
	s.mu.Unlock()
	return err == nil && swDest != "" && swDest == strings.TrimSpace(rev.Destination)
}

func (s *Service) checkMiningRoundCapLocked(ctx context.Context, w WalletPublic, cluster string, roundSlot uint64, amountLamports uint64) error {
	normM := NormalizeMiningPolicy(w.Policy.Mining)
	if normM == nil {
		return fmt.Errorf("%w: mining policy required", ErrPolicyDenied)
	}
	if normM.MaxSOLPerRoundLamport == 0 || amountLamports > normM.MaxSOLPerRoundLamport {
		return fmt.Errorf("%w: mining round amount exceeds maxSolPerRoundLamports", ErrPolicyDenied)
	}
	var spent, reserved uint64
	err := s.db.QueryRowContext(
		ctx,
		`SELECT spent_lamports, reserved_lamports FROM mining_round_usage WHERE wallet_id = ? AND cluster = ? AND round_slot = ?`,
		w.ID, cluster, int64(roundSlot),
	).Scan(&spent, &reserved)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if spent > math.MaxUint64-reserved || spent+reserved > math.MaxUint64-amountLamports || spent+reserved+amountLamports > normM.MaxSOLPerRoundLamport {
		return fmt.Errorf("%w: round %d mining cap exhausted", ErrPolicyDenied, roundSlot)
	}
	return nil
}

func (s *Service) reserveMiningRoundTxLocked(ctx context.Context, tx *sql.Tx, walletID, cluster string, roundSlot uint64, amountLamports, roundCap uint64) error {
	if roundCap == 0 {
		return fmt.Errorf("%w: mining round cap must be positive", ErrPolicyDenied)
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO mining_round_usage(wallet_id, cluster, round_slot, spent_lamports, reserved_lamports) VALUES (?, ?, ?, 0, 0)`,
		walletID, cluster, int64(roundSlot),
	); err != nil {
		return err
	}
	var spent, reserved uint64
	if err := tx.QueryRowContext(
		ctx,
		`SELECT spent_lamports, reserved_lamports FROM mining_round_usage WHERE wallet_id = ? AND cluster = ? AND round_slot = ?`,
		walletID, cluster, int64(roundSlot),
	).Scan(&spent, &reserved); err != nil {
		return err
	}
	if spent > math.MaxUint64-reserved || spent+reserved > math.MaxUint64-amountLamports || spent+reserved+amountLamports > roundCap {
		return fmt.Errorf("%w: round %d mining cap exhausted during reservation", ErrPolicyDenied, roundSlot)
	}
	_, err := tx.ExecContext(
		ctx,
		`UPDATE mining_round_usage SET reserved_lamports = reserved_lamports + ? WHERE wallet_id = ? AND cluster = ? AND round_slot = ?`,
		amountLamports, walletID, cluster, int64(roundSlot),
	)
	return err
}

func (s *Service) settleMiningRoundTxLocked(ctx context.Context, tx *sql.Tx, walletID, cluster string, roundSlot uint64, amountLamports uint64, confirmed bool) error {
	var spend uint64
	if confirmed {
		spend = amountLamports
	}
	return requireReservation(tx.ExecContext(ctx,
		`UPDATE mining_round_usage SET reserved_lamports=reserved_lamports-?, spent_lamports=spent_lamports+?
 WHERE wallet_id=? AND cluster=? AND round_slot=? AND reserved_lamports>=?`,
		amountLamports, spend, walletID, cluster, int64(roundSlot), amountLamports))
}

type preparedMiningCommitItem struct {
	EntryIndex     uint32
	Nonce          uint64
	Selection      uint8
	AmountLamports uint64
	Salt           [32]byte
}

type preparedMiningDetails struct {
	Cluster               string
	ProgramID             string
	LedgerID              string
	RoundSlot             uint64
	ShardID               uint8
	Page                  uint32
	EntryIndex            uint32
	EntryRow              uint8
	Nonce                 uint64
	Selection             uint8
	Salt                  [32]byte
	CommitItems           []preparedMiningCommitItem
	RevealItems           []onchain.WENMiningRevealItem
	PrependOpenRound      bool
	GovernanceConfigAddr  string
	StrategyRoot          [32]byte
	AmountLamports        uint64
	SatAmountAtoms        uint64
	EntriesMask           uint8
	ClaimDests            []WENMiningClaimDest
	BTCMint               string
	CreateATA             bool
	SolEscape             bool
	PartialDualEscape     bool
	FallbackStep          string
	ShardIDs              []uint8
	StartPage             uint32
	PageCount             uint8
	SessionAction         string
	SessionRef            uint64
	FirstSlot             uint64
	LastSlot              uint64
	ExpiresAt             int64
	MaxEntry              uint64
	MaxTurnover           uint64
	ReturnToBudget        bool
	FcodProgramID         string
	FcodMint              string
	FcodAmountAtoms       uint64
	FcodMinOutAtoms       uint64
	OracleReports         []onchain.WENMiningOracleReportPayload
	VerifiedOracleReports []onchain.WENMiningVerifiedOracleReport
	RuntimeRecorders      []string
	OpenShardCount        uint8
	OpenInnerBps          uint16
	OpenOuterBps          uint16
	ReclaimAction         string
	ReclaimPages          []uint32
	ReclaimRentPayer      string
	AddressLookupTables   []onchain.AddressLookupTable
	EstFeeLamports        uint64
	EstimatedUSD          float64
	DestAddr              string
	Symbol                string
	HumanAmount           string
	Programs              []string
}

func (s *Service) validateMiningPrepareLocked(ctx context.Context, w WalletPublic, op string, req PrepareReviewRequest, solPriceUSD float64) (preparedMiningDetails, error) {
	if solPriceUSD <= 0 || math.IsNaN(solPriceUSD) || math.IsInf(solPriceUSD, 0) {
		solPriceUSD = fallbackSOLPriceUSD
	}
	var out preparedMiningDetails
	if w.Role != RoleMining {
		return out, fmt.Errorf("%w: operation %q requires a mining role wallet", ErrRoleDenied, op)
	}
	if w.Policy.Mining == nil {
		return out, fmt.Errorf("%w: wallet %s lacks MiningPolicy configuration", ErrPolicyDenied, w.Handle)
	}
	mPol := NormalizeMiningPolicy(w.Policy.Mining)
	var vm *onchain.WENMiningVerifiedManifest
	if m, mErr := s.getVerifiedMiningManifestLocked(ctx); mErr == nil {
		vm = m
	}
	if err := ValidateMiningPolicyWithManifest(mPol, vm); err != nil {
		return out, err
	}
	if req.WENMining == nil {
		return out, fmt.Errorf("%w: wenMining request parameters required", ErrPolicyDenied)
	}
	m := *req.WENMining

	cluster := strings.ToLower(strings.TrimSpace(firstStr(m.Cluster, mPol.Cluster)))
	if cluster != mPol.Cluster {
		return out, fmt.Errorf("%w: cluster %q does not match pinned wallet mining cluster %q", ErrPolicyDenied, cluster, mPol.Cluster)
	}
	if !w.RPC.Configured || !supportedMiningRPC(w.RPC) || w.RPC.Cluster != cluster {
		return out, fmt.Errorf("%w: wallet pinned RPC cluster %q does not match mining cluster %q", ErrPolicyDenied, w.RPC.Cluster, cluster)
	}
	if cluster == "mainnet-beta" {
		if vm == nil || !vm.Compatible {
			return out, fmt.Errorf("%w: signed compatible manifest required for Mainnet WEN mining", ErrPolicyDenied)
		}
		cl, ok := vm.Payload.Clusters["mainnet-beta"]
		if !ok || cl.Status != "active" || !mPol.AllowMainnet || cl.ProgramID == "" {
			return out, fmt.Errorf("%w: Mainnet WEN mining is gated off", ErrPolicyDenied)
		}
	}
	if op == MiningOpFcodDeposit || op == MiningOpFcodRedeem {
		fcodProg, fcodMint, _, fcodOK := EffectiveFcodStakingConfigFromManifest(cluster, vm)
		if !fcodOK {
			return out, fmt.Errorf("%w: FCOD staking vault is not configured for cluster %q (preview mode only)", ErrPolicyDenied, cluster)
		}
		if reqProg := strings.TrimSpace(m.FcodProgramID); reqProg != "" && reqProg != fcodProg {
			return out, fmt.Errorf("%w: FCOD staking program mismatch configured vault pin", ErrPolicyDenied)
		}
		if reqMint := strings.TrimSpace(m.FcodMint); reqMint != "" && reqMint != fcodMint {
			return out, fmt.Errorf("%w: FCOD mint mismatch configured vault pin", ErrPolicyDenied)
		}
		if m.FcodAmountAtoms == 0 {
			return out, fmt.Errorf("%w: FCOD staking amount must be > 0", ErrPolicyDenied)
		}
		if !slices.Contains(w.Policy.Programs, SolanaTokenProgram) || !slices.Contains(w.Policy.Programs, SolanaATAProgram) {
			return out, fmt.Errorf("%w: SPL Token and Associated Token programs must be allowed in wallet policy", ErrPolicyDenied)
		}
		if !slices.Contains(w.Policy.Programs, fcodProg) {
			return out, fmt.Errorf("%w: FCOD staking program %s must be allowed in wallet policy", ErrPolicyDenied, fcodProg)
		}
		pdas, pErr := onchain.DeriveFcodVaultPDAs(fcodProg, fcodMint)
		if pErr != nil {
			return out, fmt.Errorf("%w: invalid FCOD vault configuration: %v", ErrPolicyDenied, pErr)
		}
		minOut := m.FcodMinOutAtoms
		if minOut == 0 {
			minOut = 1
		}
		out.Cluster = cluster
		out.ProgramID = fcodProg
		out.LedgerID = mPol.LedgerID
		out.FcodProgramID = fcodProg
		out.FcodMint = fcodMint
		out.FcodAmountAtoms = m.FcodAmountAtoms
		out.FcodMinOutAtoms = minOut
		out.CreateATA = true
		out.EstFeeLamports = MiningFeeEstimateLamports
		out.EstimatedUSD = (float64(out.EstFeeLamports) / 1e9) * solPriceUSD
		out.DestAddr = pdas.VaultState
		out.Programs = []string{SolanaComputeBudget, SolanaSystemProgram, SolanaTokenProgram, SolanaATAProgram, fcodProg}
		if op == MiningOpFcodDeposit {
			out.Symbol = "FCOD"
		} else {
			out.Symbol = "xFCOD"
		}
		out.HumanAmount = fmt.Sprintf("%.4f", float64(m.FcodAmountAtoms)/1e9)
		return out, nil
	}
	progID := firstStr(strings.TrimSpace(m.ProgramID), mPol.ProgramID)
	ledgerID := firstStr(strings.TrimSpace(m.LedgerID), mPol.LedgerID)
	if progID != mPol.ProgramID || ledgerID != mPol.LedgerID {
		return out, fmt.Errorf("%w: WEN mining program/ledger mismatch policy pin", ErrPolicyDenied)
	}
	if !slices.Contains(w.Policy.Programs, progID) {
		return out, fmt.Errorf("%w: WEN mining program %s must be allowed in wallet policy", ErrPolicyDenied, progID)
	}
	if len(mPol.AllowedStrategies) > 0 {
		strat := strings.ToLower(strings.TrimSpace(m.StrategyID))
		if op == MiningOpCommit && strat == "" {
			return out, fmt.Errorf("%w: strategyId is required when AllowedStrategies is configured", ErrPolicyDenied)
		}
		if strat != "" && !slices.Contains(mPol.AllowedStrategies, strat) {
			return out, fmt.Errorf("%w: strategy %q is not in AllowedStrategies", ErrPolicyDenied, strat)
		}
	}

	out.Cluster = cluster
	out.ProgramID = progID
	out.LedgerID = ledgerID
	out.RoundSlot = m.RoundSlot
	out.ShardID = m.ShardID
	if out.ShardID == 0 && m.EntryIndex == 0 && op == MiningOpCommit {
		// Permit explicit 0..31 shardId or 255 unsharded; leave as supplied.
	}
	if out.ShardID != onchain.WENMiningUnshardedShardID && int(out.ShardID) >= onchain.WENMiningMaxShards {
		return out, fmt.Errorf("%w: invalid shard id %d", ErrPolicyDenied, out.ShardID)
	}
	out.Page = m.Page
	out.EntryIndex = m.EntryIndex
	out.EntryRow = m.EntryRow
	if int(out.EntryRow) >= onchain.WENMiningPageEntries {
		out.EntryRow = uint8(m.EntryIndex % onchain.WENMiningPageEntries)
	}
	out.Nonce = m.Nonce
	out.Selection = m.Selection
	out.EntriesMask = m.EntriesMask
	out.ClaimDests = slices.Clone(m.ClaimDests)
	out.CreateATA = m.CreateATA
	out.SolEscape = m.SolEscape
	out.PrependOpenRound = m.PrependOpenRound
	if cleanGov := strings.TrimSpace(m.GovernanceConfigAddr); cleanGov != "" {
		expectedGov, gErr := onchain.WENMiningGovernanceConfigPDA(progID, ledgerID)
		if gErr != nil || cleanGov != expectedGov {
			return out, fmt.Errorf("%w: governance config address mismatch", ErrPolicyDenied)
		}
		out.GovernanceConfigAddr = expectedGov
	}
	if out.PrependOpenRound && out.ShardID != onchain.WENMiningUnshardedShardID {
		return out, fmt.Errorf("%w: prependOpenRound requires unsharded commit target", ErrPolicyDenied)
	}
	out.FallbackStep = strings.ToLower(strings.TrimSpace(m.FallbackStep))
	out.ShardIDs = slices.Clone(m.ShardIDs)
	out.StartPage = m.StartPage
	out.PageCount = m.PageCount
	out.ReturnToBudget = true
	if m.ReturnToBudget != nil {
		out.ReturnToBudget = *m.ReturnToBudget
	}
	if len(m.AddressLookupTables) > 0 {
		out.AddressLookupTables = make([]onchain.AddressLookupTable, 0, len(m.AddressLookupTables))
		for _, tbl := range m.AddressLookupTables {
			k := strings.TrimSpace(tbl.AccountKey)
			if _, _, err := ValidateSolanaPublicAddress(k); err != nil {
				return out, fmt.Errorf("%w: invalid mining ALT accountKey %q", ErrPolicyDenied, tbl.AccountKey)
			}
			addrs := make([]string, 0, len(tbl.Addresses))
			for _, a := range tbl.Addresses {
				ac := strings.TrimSpace(a)
				if _, _, err := ValidateSolanaPublicAddress(ac); err != nil {
					return out, fmt.Errorf("%w: invalid mining ALT address %q", ErrPolicyDenied, a)
				}
				addrs = append(addrs, ac)
			}
			out.AddressLookupTables = append(out.AddressLookupTables, onchain.AddressLookupTable{
				AccountKey: k,
				Addresses:  addrs,
			})
		}
	}
	out.OracleReports = slices.Clone(m.OracleReports)
	out.RuntimeRecorders = slices.Clone(m.RuntimeRecorders)
	out.OpenShardCount = m.OpenShardCount
	out.OpenInnerBps = m.OpenInnerBps
	out.OpenOuterBps = m.OpenOuterBps
	out.ReclaimAction = strings.ToLower(strings.TrimSpace(m.ReclaimAction))
	out.ReclaimPages = slices.Clone(m.ReclaimPages)
	out.ReclaimRentPayer = strings.TrimSpace(m.ReclaimRentPayer)
	out.EstFeeLamports = MiningFeeEstimateLamports
	out.Programs = []string{SolanaComputeBudget, SolanaSystemProgram, progID}

	requireTokenProgram := func(needATA bool) error {
		if !slices.Contains(w.Policy.Programs, SolanaTokenProgram) {
			return fmt.Errorf("%w: SPL Token program must be allowed in mining wallet policy", ErrPolicyDenied)
		}
		if !slices.Contains(out.Programs, SolanaTokenProgram) {
			out.Programs = append(out.Programs, SolanaTokenProgram)
		}
		if needATA {
			if !slices.Contains(w.Policy.Programs, SolanaATAProgram) {
				return fmt.Errorf("%w: Associated Token program must be allowed in mining wallet policy", ErrPolicyDenied)
			}
			if !slices.Contains(out.Programs, SolanaATAProgram) {
				out.Programs = append(out.Programs, SolanaATAProgram)
			}
		}
		return nil
	}

	switch op {
	case MiningOpCommit:
		var amt uint64
		if len(m.CommitItems) > 0 {
			if len(m.CommitItems) > 5 {
				return out, fmt.Errorf("%w: WEN mining commit batch exceeds 5 ranges", ErrPolicyDenied)
			}
			out.CommitItems = make([]preparedMiningCommitItem, 0, len(m.CommitItems))
			for idx, it := range m.CommitItems {
				if it.Selection > 4 {
					return out, fmt.Errorf("%w: WEN mining commit leg %d selection must be 0..4", ErrPolicyDenied, idx)
				}
				if it.AmountLamports < onchain.WENMiningMinCommitLamports {
					return out, fmt.Errorf("%w: commit leg %d (%d lamports) below minimum %d", ErrPolicyDenied, idx, it.AmountLamports, onchain.WENMiningMinCommitLamports)
				}
				if amt > math.MaxUint64-it.AmountLamports {
					return out, fmt.Errorf("%w: commit batch total overflows uint64", ErrPolicyDenied)
				}
				amt += it.AmountLamports
				var salt [32]byte
				if strings.TrimSpace(it.SaltHex) != "" {
					rawSalt, err := hex.DecodeString(strings.TrimSpace(it.SaltHex))
					if err != nil || len(rawSalt) != 32 {
						return out, errors.New("commit item saltHex must be 64-char hex")
					}
					copy(salt[:], rawSalt)
				} else if _, err := rand.Read(salt[:]); err != nil {
					return out, err
				}
				out.CommitItems = append(out.CommitItems, preparedMiningCommitItem{
					EntryIndex:     it.EntryIndex,
					Nonce:          it.Nonce,
					Selection:      it.Selection,
					AmountLamports: it.AmountLamports,
					Salt:           salt,
				})
			}
			out.Selection = out.CommitItems[0].Selection
			out.EntryIndex = out.CommitItems[0].EntryIndex
			out.Nonce = out.CommitItems[0].Nonce
			out.Salt = out.CommitItems[0].Salt
		} else {
			if out.Selection > 4 {
				return out, fmt.Errorf("%w: WEN mining selection bucket must be 0..4", ErrPolicyDenied)
			}
			amt = m.AmountLamports
			if amt == 0 {
				amt = req.AmountRaw
			}
			if amt < onchain.WENMiningMinCommitLamports {
				return out, fmt.Errorf("%w: commit %d lamports below minimum %d", ErrPolicyDenied, amt, onchain.WENMiningMinCommitLamports)
			}
			if strings.TrimSpace(m.SaltHex) != "" {
				rawSalt, err := hex.DecodeString(strings.TrimSpace(m.SaltHex))
				if err != nil || len(rawSalt) != 32 {
					return out, errors.New("saltHex must be 64-char hex")
				}
				copy(out.Salt[:], rawSalt)
			} else {
				if _, err := rand.Read(out.Salt[:]); err != nil {
					return out, err
				}
			}
		}
		if amt > math.MaxUint64-out.EstFeeLamports {
			return out, fmt.Errorf("%w: commit+fee overflows uint64", ErrPolicyDenied)
		}
		totalCommitLamports := amt + out.EstFeeLamports
		if w.Policy.SOLCap.MaxPerTxRaw == 0 || totalCommitLamports > w.Policy.SOLCap.MaxPerTxRaw {
			return out, fmt.Errorf("%w: commit+fee exceeds per-tx SOL cap", ErrPolicyDenied)
		}
		dailyMax := w.Policy.SOLCap.MaxDailyRaw
		if mPol.MaxDailySOLLamports > 0 && (dailyMax == 0 || mPol.MaxDailySOLLamports < dailyMax) {
			dailyMax = mPol.MaxDailySOLLamports
		}
		if dailyMax == 0 || w.DailySpentLamports > math.MaxUint64-w.DailyReservedLamports ||
			w.DailySpentLamports+w.DailyReservedLamports > math.MaxUint64-totalCommitLamports ||
			w.DailySpentLamports+w.DailyReservedLamports+totalCommitLamports > dailyMax {
			return out, fmt.Errorf("%w: commit+fee exceeds remaining daily mining SOL cap", ErrPolicyDenied)
		}
		if err := s.checkMiningRoundCapLocked(ctx, w, cluster, m.RoundSlot, amt); err != nil {
			return out, err
		}
		out.AmountLamports = amt
		out.EstimatedUSD = (float64(amt) / 1e9) * solPriceUSD
		out.Symbol = "SOL"
		out.HumanAmount = FormatLamportsToSOL(amt)
		rkAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, m.RoundSlot)
		out.DestAddr = rkAddr

	case MiningOpReveal:
		itemsIn := m.RevealItems
		if len(itemsIn) == 0 {
			itemsIn = []WENMiningRevealItem{{
				EntryRow:  out.EntryRow,
				Selection: out.Selection,
				SaltHex:   m.SaltHex,
			}}
		}
		if len(itemsIn) > onchain.WENMiningPageEntries {
			return out, fmt.Errorf("%w: WEN mining reveal batch exceeds %d items", ErrPolicyDenied, onchain.WENMiningPageEntries)
		}
		out.RevealItems = make([]onchain.WENMiningRevealItem, 0, len(itemsIn))
		var prevRow int = -1
		for _, it := range itemsIn {
			if int(it.EntryRow) >= onchain.WENMiningPageEntries {
				return out, fmt.Errorf("%w: WEN mining reveal entryRow %d out of range", ErrPolicyDenied, it.EntryRow)
			}
			if int(it.EntryRow) <= prevRow {
				return out, fmt.Errorf("%w: WEN mining reveal items must have strictly ascending entryRow", ErrPolicyDenied)
			}
			prevRow = int(it.EntryRow)
			if it.Selection > 4 {
				return out, fmt.Errorf("%w: WEN mining reveal selection must be 0..4", ErrPolicyDenied)
			}
			rawSalt, err := hex.DecodeString(strings.TrimSpace(it.SaltHex))
			if err != nil || len(rawSalt) != 32 {
				return out, fmt.Errorf("%w: reveal saltHex must be 64-char hex", ErrPolicyDenied)
			}
			var salt [32]byte
			copy(salt[:], rawSalt)
			out.RevealItems = append(out.RevealItems, onchain.WENMiningRevealItem{
				EntryRow:  it.EntryRow,
				Selection: it.Selection,
				Salt:      salt,
			})
		}
		out.EntryRow = out.RevealItems[0].EntryRow
		out.Selection = out.RevealItems[0].Selection
		out.Salt = out.RevealItems[0].Salt
		out.AmountLamports = 0
		out.EstimatedUSD = (float64(out.EstFeeLamports) / 1e9) * solPriceUSD
		out.Symbol = "SOL"
		out.HumanAmount = FormatLamportsToSOL(out.EstFeeLamports)
		rkAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, m.RoundSlot)
		out.DestAddr = rkAddr

	case MiningOpClaim:
		if out.EntriesMask == 0 {
			out.EntriesMask = 0x01
		}
		out.AmountLamports = 0
		out.EstimatedUSD = (float64(out.EstFeeLamports) / 1e9) * solPriceUSD
		out.Symbol = "SOL"
		out.HumanAmount = FormatLamportsToSOL(out.EstFeeLamports)
		out.DestAddr = w.PublicKey

	case MiningOpClaimSat, MiningOpClaimSatBatch, MiningOpReclaimLp:
		if err := requireTokenProgram(out.CreateATA); err != nil {
			return out, err
		}
		if op == MiningOpClaimSatBatch && out.EntriesMask == 0 {
			out.EntriesMask = 0x01
		}
		out.AmountLamports = 0
		out.EstimatedUSD = (float64(out.EstFeeLamports) / 1e9) * solPriceUSD
		if op == MiningOpReclaimLp {
			out.Symbol = "SOL"
		} else {
			out.Symbol = "SAT"
		}
		out.HumanAmount = FormatLamportsToSOL(out.EstFeeLamports)
		out.DestAddr = w.PublicKey

	case MiningOpClaimBtc, MiningOpClaimBtcBatch, MiningOpClaimStaking:
		out.PartialDualEscape = m.PartialDualEscape
		fullSolEscape := out.SolEscape && !out.PartialDualEscape && op != MiningOpClaimStaking
		if err := requireTokenProgram(out.CreateATA && !fullSolEscape); err != nil {
			return out, err
		}
		if op == MiningOpClaimBtcBatch && out.EntriesMask == 0 {
			out.EntriesMask = 0x01
		}
		pinnedBtcMint := ""
		if cluster == "mainnet-beta" {
			if vm == nil || !vm.Compatible {
				return out, fmt.Errorf("%w: signed compatible manifest required to pin Mainnet BTC mint", ErrPolicyDenied)
			}
			cl, ok := vm.Payload.Clusters["mainnet-beta"]
			if !ok || strings.TrimSpace(cl.BTCMint) == "" {
				return out, fmt.Errorf("%w: Mainnet manifest missing pinned btcMint", ErrPolicyDenied)
			}
			pinnedBtcMint = strings.TrimSpace(cl.BTCMint)
		} else {
			pinnedBtcMint = onchain.WENMiningDevnetBTCMint
			if qa8.Enabled && progID == qa8.Program {
				pinnedBtcMint = qa8.BTCMint
			} else if progID == onchain.WENMiningDevnetQAProgramID {
				pinnedBtcMint = onchain.WENMiningDevnetQABTCMint
			} else if vm != nil && vm.Compatible {
				if cl, ok := vm.Payload.Clusters["devnet"]; ok && cl.Status == "active" && strings.TrimSpace(cl.ProgramID) == progID && strings.TrimSpace(cl.BTCMint) != "" {
					pinnedBtcMint = strings.TrimSpace(cl.BTCMint)
				}
			}
		}
		btcMint := strings.TrimSpace(m.BtcMint)
		if btcMint == "" && !fullSolEscape {
			btcMint = pinnedBtcMint
		}
		if btcMint != "" {
			if _, _, err := ValidateSolanaPublicAddress(btcMint); err != nil {
				return out, fmt.Errorf("invalid BTC mint: %w", err)
			}
			if btcMint != pinnedBtcMint {
				return out, fmt.Errorf("%w: BTC mint %s does not match pinned cluster BTC mint %s", ErrPolicyDenied, btcMint, pinnedBtcMint)
			}
		}
		out.BTCMint = btcMint
		out.AmountLamports = 0
		out.EstimatedUSD = (float64(out.EstFeeLamports) / 1e9) * solPriceUSD
		if fullSolEscape {
			out.Symbol = "SOL"
		} else {
			out.Symbol = "cbBTC"
		}
		out.HumanAmount = FormatLamportsToSOL(out.EstFeeLamports)
		out.DestAddr = w.PublicKey

	case MiningOpCloseNonce:
		out.AmountLamports = 0
		out.EstimatedUSD = (float64(out.EstFeeLamports) / 1e9) * solPriceUSD
		out.Symbol = "SOL"
		out.HumanAmount = FormatLamportsToSOL(out.EstFeeLamports)
		rkAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, m.RoundSlot)
		nkAddr, _ := onchain.WENMiningNoncePDA(progID, rkAddr, w.PublicKey, m.Nonce/64)
		out.DestAddr = nkAddr

	case MiningOpFallbackSettle:
		if !mPol.AllowFallbackCrank && !mPol.AllowSelfKeeper {
			return out, fmt.Errorf("%w: fallback settlement crank is disabled on MiningPolicy", ErrPolicyDenied)
		}
		switch out.FallbackStep {
		case "merge_shards", "begin", "scan_pages", "allocate_pages", "finish":
		default:
			return out, fmt.Errorf("%w: invalid fallbackStep %q", ErrPolicyDenied, out.FallbackStep)
		}
		dayUTC := s.now().UTC().Format("2006-01-02")
		if err := s.checkFallbackGasCapLocked(ctx, w.ID, dayUTC, out.EstFeeLamports, effectiveDailyKeeperGasCap(mPol)); err != nil {
			return out, err
		}
		out.AmountLamports = 0
		out.EstimatedUSD = (float64(out.EstFeeLamports) / 1e9) * solPriceUSD
		out.Symbol = "SOL"
		out.HumanAmount = FormatLamportsToSOL(out.EstFeeLamports)
		rkAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, m.RoundSlot)
		out.DestAddr = rkAddr

	case MiningOpSubmitPriceWindow:
		if !mPol.AllowSelfKeeper && !mPol.AllowFallbackCrank {
			return out, fmt.Errorf("%w: oracle relay requires AllowSelfKeeper or AllowFallbackCrank on MiningPolicy", ErrPolicyDenied)
		}
		if len(out.OracleReports) == 0 || len(out.OracleReports) > 3 {
			return out, fmt.Errorf("%w: submit_price_window requires 1..3 oracle reports", ErrPolicyDenied)
		}
		dayUTC := s.now().UTC().Format("2006-01-02")
		if err := s.checkFallbackGasCapLocked(ctx, w.ID, dayUTC, out.EstFeeLamports, effectiveDailyKeeperGasCap(mPol)); err != nil {
			return out, err
		}
		out.AmountLamports = 0
		out.EstimatedUSD = (float64(out.EstFeeLamports) / 1e9) * solPriceUSD
		out.Symbol = "SOL"
		out.HumanAmount = FormatLamportsToSOL(out.EstFeeLamports)
		out.Programs = []string{SolanaComputeBudget, onchain.Ed25519ProgramID, progID}
		rkAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, m.RoundSlot)
		out.DestAddr = rkAddr

	case MiningOpOpenRound:
		if !mPol.AllowSelfKeeper {
			return out, fmt.Errorf("%w: autonomous round opening requires AllowSelfKeeper on MiningPolicy", ErrPolicyDenied)
		}
		if out.OpenShardCount > onchain.WENMiningMaxShards {
			return out, fmt.Errorf("%w: openShardCount %d exceeds %d", ErrPolicyDenied, out.OpenShardCount, onchain.WENMiningMaxShards)
		}
		dayUTC := s.now().UTC().Format("2006-01-02")
		if err := s.checkFallbackGasCapLocked(ctx, w.ID, dayUTC, out.EstFeeLamports, effectiveDailyKeeperGasCap(mPol)); err != nil {
			return out, err
		}
		out.AmountLamports = 0
		out.EstimatedUSD = (float64(out.EstFeeLamports) / 1e9) * solPriceUSD
		out.Symbol = "SOL"
		out.HumanAmount = FormatLamportsToSOL(out.EstFeeLamports)
		rkAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, m.RoundSlot)
		out.DestAddr = rkAddr

	case MiningOpReclaimRent:
		if !mPol.AllowSelfKeeper {
			return out, fmt.Errorf("%w: round rent reclamation requires AllowSelfKeeper on MiningPolicy", ErrPolicyDenied)
		}
		switch out.ReclaimAction {
		case "close_pages":
			if len(out.ReclaimPages) == 0 || len(out.ReclaimPages) > 4 {
				return out, fmt.Errorf("%w: close_pages requires 1..4 pages", ErrPolicyDenied)
			}
		case "close_shard_pages":
			if int(out.ShardID) >= onchain.WENMiningMaxShards || len(out.ReclaimPages) == 0 || len(out.ReclaimPages) > 4 {
				return out, fmt.Errorf("%w: close_shard_pages requires valid shardId and 1..4 pages", ErrPolicyDenied)
			}
		case "close_shards":
			if len(out.ShardIDs) == 0 || len(out.ShardIDs) > 16 {
				return out, fmt.Errorf("%w: close_shards requires 1..16 shard IDs", ErrPolicyDenied)
			}
			for _, sid := range out.ShardIDs {
				if int(sid) >= onchain.WENMiningMaxShards {
					return out, fmt.Errorf("%w: invalid shard ID %d in close_shards", ErrPolicyDenied, sid)
				}
			}
		case "close_round":
			if m.RoundSlot == 0 {
				return out, fmt.Errorf("%w: close_round requires roundSlot > 0", ErrPolicyDenied)
			}
		default:
			return out, fmt.Errorf("%w: invalid reclaimAction %q", ErrPolicyDenied, out.ReclaimAction)
		}
		out.ReclaimRentPayer = firstStr(out.ReclaimRentPayer, w.PublicKey)
		if _, _, err := ValidateSolanaPublicAddress(out.ReclaimRentPayer); err != nil {
			return out, fmt.Errorf("%w: invalid reclaimRentPayer: %v", ErrPolicyDenied, err)
		}
		dayUTC := s.now().UTC().Format("2006-01-02")
		if err := s.checkFallbackGasCapLocked(ctx, w.ID, dayUTC, out.EstFeeLamports, effectiveDailyKeeperGasCap(mPol)); err != nil {
			return out, err
		}
		out.AmountLamports = 0
		out.EstimatedUSD = (float64(out.EstFeeLamports) / 1e9) * solPriceUSD
		out.Symbol = "SOL"
		out.HumanAmount = FormatLamportsToSOL(out.EstFeeLamports)
		rkAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, m.RoundSlot)
		out.DestAddr = rkAddr

	case MiningOpStake, MiningOpUnstake:
		if err := requireTokenProgram(op == MiningOpUnstake && out.CreateATA); err != nil {
			return out, err
		}
		atoms := m.SatAmountAtoms
		if atoms == 0 {
			atoms = m.AmountLamports
		}
		if op == MiningOpStake && atoms < onchain.WENMiningMinStakeAtoms {
			return out, fmt.Errorf("%w: stake below minimum %d SAT atoms (1 WENSAT)", ErrPolicyDenied, onchain.WENMiningMinStakeAtoms)
		}
		if atoms == 0 {
			return out, fmt.Errorf("%w: SAT amount must be positive", ErrPolicyDenied)
		}
		out.SatAmountAtoms = atoms
		out.AmountLamports = 0
		out.EstimatedUSD = (float64(out.EstFeeLamports) / 1e9) * solPriceUSD
		out.Symbol = "SAT"
		out.HumanAmount = fmt.Sprintf("%.4f SAT", float64(atoms)/1e9)
		stAddr, _ := onchain.WENMiningStakingStatePDA(progID, ledgerID)
		out.DestAddr = stAddr

	case MiningOpActivateStake:
		out.AmountLamports = 0
		out.EstimatedUSD = (float64(out.EstFeeLamports) / 1e9) * solPriceUSD
		out.Symbol = "SAT"
		out.HumanAmount = FormatLamportsToSOL(out.EstFeeLamports)
		stAddr, _ := onchain.WENMiningStakingStatePDA(progID, ledgerID)
		out.DestAddr = stAddr

	case MiningOpSession:
		act := strings.ToLower(strings.TrimSpace(m.SessionAction))
		if act != "open" && act != "deposit" && act != "stop" && act != "close" {
			return out, fmt.Errorf("%w: invalid WEN mining sessionAction %q", ErrPolicyDenied, m.SessionAction)
		}
		out.SessionAction = act
		out.SessionRef = m.SessionRef
		out.FirstSlot = m.FirstSlot
		out.LastSlot = m.LastSlot
		out.ExpiresAt = m.ExpiresAt
		out.MaxEntry = m.MaxEntry
		out.MaxTurnover = m.MaxTurnover
		if strings.TrimSpace(m.StrategyRootHex) != "" {
			rawRoot, err := hex.DecodeString(strings.TrimSpace(m.StrategyRootHex))
			if err != nil || len(rawRoot) != 32 {
				return out, errors.New("strategyRootHex must be 64-char hex")
			}
			copy(out.StrategyRoot[:], rawRoot)
		}
		if act == "open" || act == "deposit" {
			amt := m.AmountLamports
			if amt < onchain.WENMiningMinCommitLamports {
				return out, fmt.Errorf("%w: session deposit below minimum %d", ErrPolicyDenied, onchain.WENMiningMinCommitLamports)
			}
			if amt > math.MaxUint64-out.EstFeeLamports {
				return out, fmt.Errorf("%w: session deposit+fee overflows uint64", ErrPolicyDenied)
			}
			totalDepositLamports := amt + out.EstFeeLamports
			if w.Policy.SOLCap.MaxPerTxRaw == 0 || totalDepositLamports > w.Policy.SOLCap.MaxPerTxRaw ||
				w.DailySpentLamports > math.MaxUint64-w.DailyReservedLamports ||
				w.DailySpentLamports+w.DailyReservedLamports > math.MaxUint64-totalDepositLamports ||
				w.DailySpentLamports+w.DailyReservedLamports+totalDepositLamports > w.Policy.SOLCap.MaxDailyRaw {
				return out, fmt.Errorf("%w: session deposit exceeds SOL caps", ErrPolicyDenied)
			}
			if mPol != nil && mPol.MaxDailySOLLamports > 0 &&
				w.DailySpentLamports+w.DailyReservedLamports+totalDepositLamports > mPol.MaxDailySOLLamports {
				return out, fmt.Errorf("%w: session deposit exceeds mining daily SOL cap", ErrPolicyDenied)
			}
			out.AmountLamports = amt
			out.EstimatedUSD = (float64(amt) / 1e9) * solPriceUSD
			out.HumanAmount = FormatLamportsToSOL(amt)
		} else {
			out.AmountLamports = 0
			out.EstimatedUSD = (float64(out.EstFeeLamports) / 1e9) * solPriceUSD
			out.HumanAmount = FormatLamportsToSOL(out.EstFeeLamports)
		}
		out.Symbol = "SOL"
		sessAddr, _ := onchain.WENMiningSessionPDA(progID, ledgerID, w.PublicKey, m.SessionRef)
		out.DestAddr = sessAddr
	}
	return out, nil
}

func buildMiningReviewMessage(feePayer [32]byte, bh [32]byte, priorityFee uint64, op string, md preparedMiningDetails) ([]byte, error) {
	if qa8.Enabled {
		if !qaOperation(op) || md.Cluster != "devnet" || md.ProgramID != qa8.Program || md.LedgerID != qa8.Ledger || md.PrependOpenRound || md.ShardID != 0 {
			return nil, ErrPolicyDenied
		}
		if op == MiningOpCommit && len(md.CommitItems) != 5 {
			return nil, ErrPolicyDenied
		}
		return buildMiningReviewWire(feePayer, bh, priorityFee, op, md, onchain.BuildWENMiningWideCandidate)
	}
	return buildMiningReviewWire(feePayer, bh, priorityFee, op, md, onchain.BuildWENMiningCommitBatchMessage)
}

// The production entrypoint above fixes the encoder. An isolated test can
// exercise a candidate without accepting an encoder or wire from a client.
func buildMiningReviewWire(feePayer, bh [32]byte, priorityFee uint64, op string, md preparedMiningDetails, encodeBatch func(onchain.WENMiningCommitBatchParams) ([]byte, error)) ([]byte, error) {
	switch op {
	case MiningOpCommit:
		ownerB58 := Base58Encode(feePayer[:])
		if len(md.CommitItems) > 0 {
			legs := make([]onchain.WENMiningCommitLeg, 0, len(md.CommitItems))
			for _, it := range md.CommitItems {
				commit, err := onchain.WENMiningCommitmentHash(md.ProgramID, md.LedgerID, md.RoundSlot, ownerB58, it.AmountLamports, it.Nonce, it.Selection, it.Salt)
				if err != nil {
					return nil, err
				}
				legs = append(legs, onchain.WENMiningCommitLeg{
					EntryIndex: it.EntryIndex,
					Amount:     it.AmountLamports,
					Nonce:      it.Nonce,
					Commitment: commit,
				})
			}
			return encodeBatch(onchain.WENMiningCommitBatchParams{
				ProgramID:            md.ProgramID,
				LedgerID:             md.LedgerID,
				Owner:                feePayer,
				Blockhash:            bh,
				Slot:                 md.RoundSlot,
				ShardID:              md.ShardID,
				Legs:                 legs,
				PrependOpenRound:     md.PrependOpenRound,
				GovernanceConfigAddr: md.GovernanceConfigAddr,
				MicroLam:             priorityFee,
			})
		}
		commit, err := onchain.WENMiningCommitmentHash(md.ProgramID, md.LedgerID, md.RoundSlot, ownerB58, md.AmountLamports, md.Nonce, md.Selection, md.Salt)
		if err != nil {
			return nil, err
		}
		return onchain.BuildWENMiningCommitMessage(onchain.WENMiningCommitParams{
			ProgramID:            md.ProgramID,
			LedgerID:             md.LedgerID,
			Owner:                feePayer,
			Blockhash:            bh,
			Slot:                 md.RoundSlot,
			ShardID:              md.ShardID,
			EntryIndex:           md.EntryIndex,
			Amount:               md.AmountLamports,
			Nonce:                md.Nonce,
			Commitment:           commit,
			PrependOpenRound:     md.PrependOpenRound,
			GovernanceConfigAddr: md.GovernanceConfigAddr,
			MicroLam:             priorityFee,
		})
	case MiningOpReveal:
		items := md.RevealItems
		if len(items) == 0 {
			items = []onchain.WENMiningRevealItem{{EntryRow: md.EntryRow, Selection: md.Selection, Salt: md.Salt}}
		}
		return onchain.BuildWENMiningRevealMessage(onchain.WENMiningRevealParams{
			ProgramID: md.ProgramID,
			LedgerID:  md.LedgerID,
			FeePayer:  feePayer,
			Blockhash: bh,
			Slot:      md.RoundSlot,
			ShardID:   md.ShardID,
			Page:      md.Page,
			Items:     items,
			MicroLam:  priorityFee,
		})
	case MiningOpClaim:
		var claimDests [][32]byte
		if len(md.ClaimDests) > 0 {
			byRow := make(map[uint8]WENMiningClaimDest, len(md.ClaimDests))
			hasSession := false
			for _, cd := range md.ClaimDests {
				byRow[cd.Row&7] = cd
				if cd.SessionRef != 0 {
					hasSession = true
				}
			}
			if hasSession {
				ownerB58 := onchain.Base58(feePayer[:])
				for row := uint8(0); row < 8; row++ {
					if md.EntriesMask&(1<<row) == 0 {
						continue
					}
					cd, ok := byRow[row]
					if !ok || cd.SessionRef == 0 {
						claimDests = append(claimDests, feePayer)
						continue
					}
					sessAddr, sErr := onchain.WENMiningSessionPDA(md.ProgramID, md.LedgerID, ownerB58, cd.SessionRef)
					if sErr != nil {
						return nil, sErr
					}
					_, sessPK, kErr := ValidateSolanaPublicAddress(sessAddr)
					if kErr != nil {
						return nil, kErr
					}
					claimDests = append(claimDests, sessPK)
					if !cd.ReturnToBudget {
						claimDests = append(claimDests, feePayer)
					}
				}
			}
		}
		return onchain.BuildWENMiningClaimSolBatchMessage(onchain.WENMiningClaimSolParams{
			ProgramID:    md.ProgramID,
			LedgerID:     md.LedgerID,
			FeePayer:     feePayer,
			Destination:  feePayer,
			Destinations: claimDests,
			Blockhash:    bh,
			Slot:         md.RoundSlot,
			ShardID:      md.ShardID,
			Page:         md.Page,
			EntriesMask:  md.EntriesMask,
			MicroLam:     priorityFee,
		})
	case MiningOpClaimSat:
		return onchain.BuildWENMiningClaimSatMessage(onchain.WENMiningClaimTokenParams{
			ProgramID: md.ProgramID,
			LedgerID:  md.LedgerID,
			Owner:     feePayer,
			Blockhash: bh,
			Slot:      md.RoundSlot,
			ShardID:   md.ShardID,
			Page:      md.Page,
			EntryRow:  md.EntryRow,
			CreateATA: md.CreateATA,
			MicroLam:  priorityFee,
		})
	case MiningOpClaimBtc:
		return onchain.BuildWENMiningClaimBtcMessage(onchain.WENMiningClaimTokenParams{
			ProgramID:         md.ProgramID,
			LedgerID:          md.LedgerID,
			Owner:             feePayer,
			Blockhash:         bh,
			Slot:              md.RoundSlot,
			ShardID:           md.ShardID,
			Page:              md.Page,
			EntryRow:          md.EntryRow,
			BTCMint:           md.BTCMint,
			CreateATA:         md.CreateATA,
			SolEscape:         md.SolEscape,
			PartialDualEscape: md.PartialDualEscape,
			MicroLam:          priorityFee,
		})
	case MiningOpClaimSatBatch:
		return onchain.BuildWENMiningClaimSatBatchMessage(onchain.WENMiningClaimTokenParams{
			ProgramID:   md.ProgramID,
			LedgerID:    md.LedgerID,
			Owner:       feePayer,
			Blockhash:   bh,
			Slot:        md.RoundSlot,
			ShardID:     md.ShardID,
			Page:        md.Page,
			EntriesMask: md.EntriesMask,
			CreateATA:   md.CreateATA,
			MicroLam:    priorityFee,
		})
	case MiningOpClaimBtcBatch:
		return onchain.BuildWENMiningClaimBtcBatchMessage(onchain.WENMiningClaimTokenParams{
			ProgramID:         md.ProgramID,
			LedgerID:          md.LedgerID,
			Owner:             feePayer,
			Blockhash:         bh,
			Slot:              md.RoundSlot,
			ShardID:           md.ShardID,
			Page:              md.Page,
			EntriesMask:       md.EntriesMask,
			BTCMint:           md.BTCMint,
			CreateATA:         md.CreateATA,
			SolEscape:         md.SolEscape,
			PartialDualEscape: md.PartialDualEscape,
			MicroLam:          priorityFee,
		})
	case MiningOpReclaimLp:
		return onchain.BuildWENMiningReclaimLpMessage(onchain.WENMiningClaimTokenParams{
			ProgramID: md.ProgramID,
			LedgerID:  md.LedgerID,
			Owner:     feePayer,
			Blockhash: bh,
			Slot:      md.RoundSlot,
			ShardID:   md.ShardID,
			Page:      md.Page,
			EntryRow:  md.EntryRow,
			CreateATA: md.CreateATA,
			MicroLam:  priorityFee,
		})
	case MiningOpCloseNonce:
		return onchain.BuildWENMiningCloseNonceMessage(onchain.WENMiningCloseNonceParams{
			ProgramID: md.ProgramID,
			LedgerID:  md.LedgerID,
			FeePayer:  feePayer,
			Owner:     feePayer,
			Blockhash: bh,
			Slot:      md.RoundSlot,
			Nonce:     md.Nonce,
			MicroLam:  priorityFee,
		})
	case MiningOpFallbackSettle:
		fb := onchain.WENMiningFallbackSettleParams{
			ProgramID:           md.ProgramID,
			LedgerID:            md.LedgerID,
			FeePayer:            feePayer,
			Blockhash:           bh,
			Slot:                md.RoundSlot,
			ShardID:             md.ShardID,
			ShardIDs:            md.ShardIDs,
			StartPage:           md.StartPage,
			PageCount:           md.PageCount,
			AddressLookupTables: md.AddressLookupTables,
			MicroLam:            priorityFee,
		}
		switch md.FallbackStep {
		case "merge_shards":
			fb.ComputeCU = 300_000
			return onchain.BuildWENMiningMergeShardsBatchMessage(fb)
		case "begin":
			return onchain.BuildWENMiningBeginSettlementMessage(fb)
		case "scan_pages":
			fb.ComputeCU = 600_000
			return onchain.BuildWENMiningScanPagesBatchMessage(fb)
		case "allocate_pages":
			fb.ComputeCU = 600_000
			return onchain.BuildWENMiningAllocatePagesBatchMessage(fb)
		case "finish":
			return onchain.BuildWENMiningFinishSettlementMessage(fb)
		default:
			return nil, fmt.Errorf("unsupported fallbackStep %q", md.FallbackStep)
		}
	case MiningOpSubmitPriceWindow:
		return onchain.BuildWENMiningSubmitPriceWindowMessage(onchain.WENMiningSubmitPriceWindowParams{
			ProgramID: md.ProgramID,
			LedgerID:  md.LedgerID,
			FeePayer:  feePayer,
			Blockhash: bh,
			Reports:   md.VerifiedOracleReports,
			MicroLam:  priorityFee,
		})
	case MiningOpOpenRound:
		opParams := onchain.WENMiningOpenRoundParams{
			ProgramID:            md.ProgramID,
			LedgerID:             md.LedgerID,
			Payer:                feePayer,
			Blockhash:            bh,
			Slot:                 md.RoundSlot,
			ShardCount:           md.OpenShardCount,
			InnerBps:             md.OpenInnerBps,
			OuterBps:             md.OpenOuterBps,
			GovernanceConfigAddr: md.GovernanceConfigAddr,
			MicroLam:             priorityFee,
		}
		if md.OpenInnerBps > 0 || md.OpenOuterBps > 0 {
			return onchain.BuildWENMiningOpenRoundWithRangesMessage(opParams)
		}
		if md.OpenShardCount > 0 {
			return onchain.BuildWENMiningOpenShardedRoundMessage(opParams)
		}
		return onchain.BuildWENMiningOpenRoundMessage(opParams)
	case MiningOpReclaimRent:
		rentPayerPK := feePayer
		if strings.TrimSpace(md.ReclaimRentPayer) != "" {
			if _, parsedPK, kErr := ValidateSolanaPublicAddress(md.ReclaimRentPayer); kErr == nil {
				rentPayerPK = parsedPK
			} else {
				return nil, kErr
			}
		}
		rp := onchain.WENMiningReclaimRentParams{
			ProgramID:           md.ProgramID,
			LedgerID:            md.LedgerID,
			FeePayer:            feePayer,
			RentPayer:           rentPayerPK,
			Blockhash:           bh,
			Slot:                md.RoundSlot,
			ShardID:             md.ShardID,
			ShardIDs:            md.ShardIDs,
			Pages:               md.ReclaimPages,
			AddressLookupTables: md.AddressLookupTables,
			MicroLam:            priorityFee,
		}
		switch md.ReclaimAction {
		case "close_pages":
			return onchain.BuildWENMiningClosePageBatchMessage(rp)
		case "close_shard_pages":
			return onchain.BuildWENMiningCloseShardPageBatchMessage(rp)
		case "close_shards":
			return onchain.BuildWENMiningCloseShardBatchMessage(rp)
		case "close_round":
			return onchain.BuildWENMiningCloseRoundMessage(rp)
		default:
			return nil, fmt.Errorf("unsupported reclaimAction %q", md.ReclaimAction)
		}
	case MiningOpStake:
		return onchain.BuildWENMiningStakeMessage(onchain.WENMiningStakeParams{
			ProgramID: md.ProgramID,
			LedgerID:  md.LedgerID,
			Owner:     feePayer,
			Blockhash: bh,
			Action:    "stake",
			Amount:    md.SatAmountAtoms,
			MicroLam:  priorityFee,
		})
	case MiningOpActivateStake:
		return onchain.BuildWENMiningStakeMessage(onchain.WENMiningStakeParams{
			ProgramID: md.ProgramID,
			LedgerID:  md.LedgerID,
			Owner:     feePayer,
			Blockhash: bh,
			Action:    "activate",
			MicroLam:  priorityFee,
		})
	case MiningOpClaimStaking:
		return onchain.BuildWENMiningStakeMessage(onchain.WENMiningStakeParams{
			ProgramID: md.ProgramID,
			LedgerID:  md.LedgerID,
			Owner:     feePayer,
			Blockhash: bh,
			Action:    "claim_reward",
			BTCMint:   md.BTCMint,
			CreateATA: md.CreateATA,
			MicroLam:  priorityFee,
		})
	case MiningOpUnstake:
		return onchain.BuildWENMiningStakeMessage(onchain.WENMiningStakeParams{
			ProgramID: md.ProgramID,
			LedgerID:  md.LedgerID,
			Owner:     feePayer,
			Blockhash: bh,
			Action:    "unstake",
			Amount:    md.SatAmountAtoms,
			CreateATA: md.CreateATA,
			MicroLam:  priorityFee,
		})
	case MiningOpSession:
		return onchain.BuildWENMiningSessionMessage(onchain.WENMiningSessionParams{
			ProgramID:      md.ProgramID,
			LedgerID:       md.LedgerID,
			Owner:          feePayer,
			Blockhash:      bh,
			Reference:      md.SessionRef,
			StrategyRoot:   md.StrategyRoot,
			FirstSlot:      md.FirstSlot,
			LastSlot:       md.LastSlot,
			ExpiresAt:      md.ExpiresAt,
			MaxEntry:       md.MaxEntry,
			MaxTurnover:    md.MaxTurnover,
			ReturnToBudget: md.ReturnToBudget,
			Deposit:        md.AmountLamports,
			Action:         md.SessionAction,
			MicroLam:       priorityFee,
		})
	case MiningOpFcodDeposit:
		return onchain.BuildFcodDepositMessage(onchain.FcodStakeTxParams{
			ProgramID: md.FcodProgramID,
			FcodMint:  md.FcodMint,
			Owner:     feePayer,
			Blockhash: bh,
			Amount:    md.FcodAmountAtoms,
			MinOut:    md.FcodMinOutAtoms,
			CreateATA: md.CreateATA,
			MicroLam:  priorityFee,
		})
	case MiningOpFcodRedeem:
		return onchain.BuildFcodRedeemInstantMessage(onchain.FcodStakeTxParams{
			ProgramID: md.FcodProgramID,
			FcodMint:  md.FcodMint,
			Owner:     feePayer,
			Blockhash: bh,
			Amount:    md.FcodAmountAtoms,
			MinOut:    md.FcodMinOutAtoms,
			CreateATA: md.CreateATA,
			MicroLam:  priorityFee,
		})
	default:
		return nil, errors.New("unsupported mining operation")
	}
}

func (s *Service) checkFallbackGasCapLocked(ctx context.Context, walletID, dayUTC string, estFee, dailyCap uint64) error {
	if dailyCap == 0 {
		dailyCap = MaxDailyFallbackGasLamports
	}
	var spent, reserved uint64
	err := s.db.QueryRowContext(
		ctx,
		`SELECT spent_lamports, reserved_lamports FROM mining_fallback_gas WHERE wallet_id = ? AND day_utc = ?`,
		walletID, dayUTC,
	).Scan(&spent, &reserved)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if spent > math.MaxUint64-reserved || spent+reserved > math.MaxUint64-estFee || spent+reserved+estFee > dailyCap {
		return fmt.Errorf("%w: keeper daily gas cap (%s SOL) exhausted", ErrPolicyDenied, FormatLamportsToSOL(dailyCap))
	}
	return nil
}

func (s *Service) reserveFallbackGasTxLocked(ctx context.Context, tx *sql.Tx, walletID, dayUTC string, gasLamports, dailyCap uint64) error {
	if dailyCap == 0 {
		dailyCap = MaxDailyFallbackGasLamports
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO mining_fallback_gas(wallet_id, day_utc, spent_lamports, reserved_lamports) VALUES (?, ?, 0, 0)`,
		walletID, dayUTC,
	); err != nil {
		return err
	}
	res, err := tx.ExecContext(
		ctx,
		`UPDATE mining_fallback_gas SET reserved_lamports = reserved_lamports + ? WHERE wallet_id = ? AND day_utc = ? AND spent_lamports + reserved_lamports + ? <= ?`,
		gasLamports, walletID, dayUTC, gasLamports, dailyCap,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: keeper daily gas cap (%s SOL) exhausted", ErrPolicyDenied, FormatLamportsToSOL(dailyCap))
	}
	return nil
}

func (s *Service) settleFallbackGasTxLocked(ctx context.Context, tx *sql.Tx, walletID, dayUTC string, gasLamports uint64, confirmed bool) error {
	var spend uint64
	if confirmed {
		spend = gasLamports
	}
	return requireReservation(tx.ExecContext(ctx,
		`UPDATE mining_fallback_gas SET reserved_lamports=reserved_lamports-?, spent_lamports=spent_lamports+?
 WHERE wallet_id=? AND day_utc=? AND reserved_lamports>=?`,
		gasLamports, spend, walletID, dayUTC, gasLamports))
}

func (s *Service) getVerifiedMiningManifestLocked(ctx context.Context) (*onchain.WENMiningVerifiedManifest, error) {
	if s.db == nil {
		return nil, errors.New("custody store closed")
	}
	var raw string
	var seq int64
	var verAt int64
	if err := s.db.QueryRowContext(ctx, `SELECT wen_mining_manifest_json, wen_mining_manifest_seq, wen_mining_manifest_verified_at FROM signer_meta WHERE id = 1`).Scan(&raw, &seq, &verAt); err != nil {
		return nil, err
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	vm, err := onchain.VerifyWENMiningManifest([]byte(raw), onchain.WENMiningManifestVerifyOptions{
		NowUnix:      s.now().UTC().Unix(),
		MinSequence:  uint64(max(0, seq)),
		ExtraKeysHex: s.cfg.ManifestVerifyKeys,
	})
	if err != nil {
		return nil, err
	}
	if verAt > 0 {
		vm.VerifiedAt = verAt
	}
	return &vm, nil
}

// GetVerifiedMiningManifest returns the currently pinned & verified WEN WEN mining manifest inside custody, or nil.
func (s *Service) GetVerifiedMiningManifest(ctx context.Context) (*onchain.WENMiningVerifiedManifest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, errors.New("custody store closed")
	}
	return s.getVerifiedMiningManifestLocked(ctx)
}

// VerifyMiningManifestCandidate checks a mirror response without changing custody.
// SetVerifiedMiningManifest still verifies the winner against the stored sequence.
func (s *Service) VerifyMiningManifestCandidate(raw []byte) (onchain.WENMiningVerifiedManifest, error) {
	return onchain.VerifyWENMiningManifest(raw, onchain.WENMiningManifestVerifyOptions{
		NowUnix: s.now().UTC().Unix(), ExtraKeysHex: s.cfg.ManifestVerifyKeys,
	})
}

// SetVerifiedMiningManifest verifies Ed25519 signature, anti-rollback sequence, and timestamps
// inside fased-signer and persists the signed envelope into signer_meta.
func (s *Service) SetVerifiedMiningManifest(ctx context.Context, rawEnvelope []byte) (onchain.WENMiningVerifiedManifest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return onchain.WENMiningVerifiedManifest{}, errors.New("custody store closed")
	}
	// Expiration or key retirement must never reset the persisted high-water mark.
	var minSeq uint64
	if err := s.db.QueryRowContext(ctx, `SELECT wen_mining_manifest_seq FROM signer_meta WHERE id=1`).Scan(&minSeq); err != nil {
		return onchain.WENMiningVerifiedManifest{}, err
	}
	nowUnix := s.now().UTC().Unix()
	vm, err := onchain.VerifyWENMiningManifest(rawEnvelope, onchain.WENMiningManifestVerifyOptions{
		NowUnix:      nowUnix,
		MinSequence:  minSeq,
		ExtraKeysHex: s.cfg.ManifestVerifyKeys,
	})
	if err != nil {
		return onchain.WENMiningVerifiedManifest{}, fmt.Errorf("%w: manifest verification rejected: %v", ErrPolicyDenied, err)
	}
	if minSeq > 0 && vm.SequenceNum == minSeq {
		current, err := s.getVerifiedMiningManifestLocked(ctx)
		if err != nil || current == nil || current.PayloadSHA256 != vm.PayloadSHA256 {
			return onchain.WENMiningVerifiedManifest{}, fmt.Errorf("%w: manifest sequence already used", ErrPolicyDenied)
		}
		return *current, nil
	}
	if _, err := s.db.ExecContext(
		ctx,
		`UPDATE signer_meta SET wen_mining_manifest_json = ?, wen_mining_manifest_seq = ?, wen_mining_manifest_verified_at = ? WHERE id = 1`,
		string(vm.RawEnvelope), int64(vm.SequenceNum), nowUnix,
	); err != nil {
		return onchain.WENMiningVerifiedManifest{}, err
	}
	return vm, nil
}

const (
	bpfVerifiedTTLSec          int64 = 300   // 5m for upgradeable BPF programs (45B header re-check)
	bpfVerifiedImmutableTTLSec int64 = 86400 // 24h once upgrade authority is permanently revoked (None)
)

type bpfVerifiedRecord struct {
	verifiedAt  int64
	slot        uint64
	fcodSlot    uint64
	immutable   bool
	rpcURLHash  [32]byte
	genesisHash string
	ledgerID    string
	mint        string
	btcMint     string
}

func bpfVerifiedCacheKey(pol *MiningPolicy, cl onchain.WENMiningManifestCluster) string {
	// Bind cached proofs to all signed identity, authority and deployment pins.
	payload, _ := json.Marshal(cl)
	return fmt.Sprintf("%s:%s:%x", pol.Cluster, pol.ProgramID, sha256.Sum256(payload))
}

func bpfRecordMatchesBinding(rec bpfVerifiedRecord, rpcURL string, pol *MiningPolicy, cl onchain.WENMiningManifestCluster) bool {
	return rec.rpcURLHash == sha256.Sum256([]byte(strings.TrimSpace(rpcURL))) &&
		rec.genesisHash == strings.TrimSpace(cl.GenesisHash) &&
		rec.ledgerID == strings.TrimSpace(pol.LedgerID) &&
		rec.mint == strings.TrimSpace(cl.Mint) &&
		rec.btcMint == strings.TrimSpace(cl.BTCMint)
}

func (s *Service) isBPFVerifiedFresh(rpcURL string, pol *MiningPolicy, cl onchain.WENMiningManifestCluster, nowSec int64) bool {
	if pol == nil {
		return false
	}
	cacheKey := bpfVerifiedCacheKey(pol, cl)
	s.bpfVerifiedMu.Lock()
	rec, ok := s.bpfVerified[cacheKey]
	s.bpfVerifiedMu.Unlock()
	if !ok || !bpfRecordMatchesBinding(rec, rpcURL, pol, cl) {
		return false
	}
	ttl := bpfVerifiedTTLSec
	if rec.immutable {
		ttl = bpfVerifiedImmutableTTLSec
	}
	return nowSec >= rec.verifiedAt && nowSec-rec.verifiedAt < ttl
}

// VerifyMiningWallet returns a read-only proof for this wallet and manifest.
// Never expose a wallet's provider URL or implicitly change any permission.
func (s *Service) VerifyMiningWallet(ctx context.Context, walletID, digest string) bool {
	s.mu.Lock()
	if s.closed || s.db == nil || !s.isMainnetCustodyAllowedLocked() || walletID == "" || digest == "" {
		s.mu.Unlock()
		return false
	}
	vm, err := s.getVerifiedMiningManifestLocked(ctx)
	if err != nil || vm == nil || vm.PayloadSHA256 != digest || !vm.Compatible {
		s.mu.Unlock()
		return false
	}
	w, err := s.getWalletLocked(ctx, walletID)
	pol := NormalizeMiningPolicy(w.Policy.Mining)
	cl := vm.Payload.Clusters["mainnet-beta"]
	if err != nil || w.Role != RoleMining || w.Custody != CustodyNativeSigner || w.Policy.Archived || w.Policy.Frozen || pol == nil || pol.Cluster != "mainnet-beta" || cl.GenesisHash != SolanaMainnetGenesis || ValidateMiningPolicyWithManifest(pol, vm) != nil {
		s.mu.Unlock()
		return false
	}
	rpc, err := s.unsealRPCLocked(ctx, walletID)
	s.mu.Unlock()
	if err != nil || s.ensureMiningProgramVerified(ctx, rpc.PrimaryURL, pol, cl) != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil || !s.isMainnetCustodyAllowedLocked() {
		return false
	}
	cur, err := s.getWalletLocked(ctx, walletID)
	if err != nil || cur.Policy.PolicyHash != w.Policy.PolicyHash || cur.RPC.Version != w.RPC.Version {
		return false
	}
	fresh, err := s.getVerifiedMiningManifestLocked(ctx)
	return err == nil && fresh != nil && fresh.PayloadSHA256 == digest
}

// ensureMiningProgramVerified is the signing hot-path verifier: it coalesces concurrent
// verifications via singleflight, honors cached TTLs (300s upgradeable, 24h immutable),
// re-checks only the 45-byte ProgramData header (lastDeployedSlot + upgradeAuthority) on
// expiry, and falls back to full un-sliced ELF SHA-256 verification on first verify, RPC
// change, slot change, or any header mismatch.
func (s *Service) ensureMiningProgramVerified(ctx context.Context, rpcURL string, pol *MiningPolicy, cl onchain.WENMiningManifestCluster) error {
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		return errors.New("live RPC transport required to verify Mainnet WEN mining program on-chain")
	}
	if strings.TrimSpace(rpcURL) == "" {
		return errors.New("wallet RPC URL required for live BPF verification")
	}
	cacheKey := bpfVerifiedCacheKey(pol, cl)
	_, err := s.bpfVerifyFlight.Do(fmt.Sprintf("%s:%x", cacheKey, sha256.Sum256([]byte(strings.TrimSpace(rpcURL)))), func() (struct{}, error) {
		nowSec := s.now().UTC().Unix()
		if s.isBPFVerifiedFresh(rpcURL, pol, cl, nowSec) {
			return struct{}{}, nil
		}
		if s.tryFastVerifyBPFHeaders(ctx, rpcURL, pol, cl, cacheKey) {
			return struct{}{}, nil
		}
		return struct{}{}, s.verifyMiningProgramOnChain(ctx, rpcURL, pol, cl)
	})
	return err
}

func (s *Service) tryFastVerifyBPFHeaders(ctx context.Context, rpcURL string, pol *MiningPolicy, cl onchain.WENMiningManifestCluster, cacheKey string) bool {
	s.bpfVerifiedMu.Lock()
	prev, hasPrev := s.bpfVerified[cacheKey]
	s.bpfVerifiedMu.Unlock()
	if !hasPrev || !bpfRecordMatchesBinding(prev, rpcURL, pol, cl) {
		return false
	}
	progDataAddr, err := onchain.BPFLoaderProgramDataPDA(pol.ProgramID)
	if err != nil {
		return false
	}
	if strings.TrimSpace(cl.ProgramDataAddress) != "" && progDataAddr != strings.TrimSpace(cl.ProgramDataAddress) {
		return false
	}
	hasFcod := cl.FcodStaking != nil && strings.TrimSpace(cl.FcodStaking.ProgramID) != ""
	var fcodProgID, fcodPDAddr string
	headerAddrs := []string{pol.ProgramID, progDataAddr}
	if hasFcod {
		fcodProgID = strings.TrimSpace(cl.FcodStaking.ProgramID)
		fcodPDAddr, err = onchain.BPFLoaderProgramDataPDA(fcodProgID)
		if err != nil {
			return false
		}
		headerAddrs = append(headerAddrs, fcodProgID, fcodPDAddr)
	}
	hAccts, hOwners, _, hExecs, hErr := fetchMultipleAccountsSlicedWithExecRPC(ctx, s.cfg.RPCTransport, rpcURL, headerAddrs, 0, 45)
	if hErr != nil || len(hAccts) != len(headerAddrs) {
		return false
	}
	if len(hAccts[0]) != 36 || len(hAccts[1]) < 45 || !hExecs[0] || hExecs[1] {
		return false
	}
	pOwn, _ := ValidateSolanaPublicAddressOnly(hOwners[0])
	pdOwn, _ := ValidateSolanaPublicAddressOnly(hOwners[1])
	slot, auth, vErr := onchain.VerifyBPFLoaderProgramDataHeader(
		pol.ProgramID, pOwn, hAccts[0], pdOwn, hAccts[1],
		cl.AllowedUpgradeAuthorities, cl.AllowImmutable,
	)
	if vErr != nil || slot != prev.slot {
		return false
	}
	immutable := auth == ""
	if hasFcod {
		if len(hAccts[2]) != 36 || len(hAccts[3]) < 45 || !hExecs[2] || hExecs[3] {
			return false
		}
		fpOwn, _ := ValidateSolanaPublicAddressOnly(hOwners[2])
		fpdOwn, _ := ValidateSolanaPublicAddressOnly(hOwners[3])
		fSlot, fAuth, fvErr := onchain.VerifyBPFLoaderProgramDataHeader(
			fcodProgID, fpOwn, hAccts[2], fpdOwn, hAccts[3],
			cl.AllowedUpgradeAuthorities, cl.AllowImmutable,
		)
		if fvErr != nil || fSlot != prev.fcodSlot {
			return false
		}
		immutable = immutable && fAuth == ""
	}
	prev.verifiedAt = s.now().UTC().Unix()
	prev.immutable = immutable
	s.bpfVerifiedMu.Lock()
	if s.bpfVerified == nil {
		s.bpfVerified = make(map[string]bpfVerifiedRecord)
	}
	s.bpfVerified[cacheKey] = prev
	s.bpfVerifiedMu.Unlock()
	return true
}

// verifyMiningProgramOnChain always executes a full un-sliced on-chain genesis, ProgramData ELF
// SHA-256, upgrade authority, and Runtime PDA verification, updating the in-process cache on success.
func (s *Service) verifyMiningProgramOnChain(ctx context.Context, rpcURL string, pol *MiningPolicy, cl onchain.WENMiningManifestCluster) error {
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		return errors.New("live RPC transport required to verify Mainnet WEN mining program on-chain")
	}
	if strings.TrimSpace(rpcURL) == "" {
		return errors.New("wallet RPC URL required for live BPF verification")
	}
	cacheKey := bpfVerifiedCacheKey(pol, cl)
	progDataAddr, err := onchain.BPFLoaderProgramDataPDA(pol.ProgramID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(cl.ProgramDataAddress) != "" && progDataAddr != strings.TrimSpace(cl.ProgramDataAddress) {
		return fmt.Errorf("programData PDA mismatch: derived %s want %s", progDataAddr, cl.ProgramDataAddress)
	}
	hasFcod := cl.FcodStaking != nil && strings.TrimSpace(cl.FcodStaking.ProgramID) != ""
	var fcodProgID, fcodPDAddr string
	if hasFcod {
		fcodProgID = strings.TrimSpace(cl.FcodStaking.ProgramID)
		fcodPDAddr, err = onchain.BPFLoaderProgramDataPDA(fcodProgID)
		if err != nil {
			return fmt.Errorf("fcod staking programData PDA failed: %w", err)
		}
	}

	rtAddr, err := onchain.WENMiningRuntimePDA(pol.ProgramID, pol.LedgerID)
	if err != nil {
		return err
	}
	var genesisHash string
	if _, err := rpcJSONCall(ctx, s.cfg.RPCTransport, rpcURL, "getGenesisHash", []any{}, &genesisHash); err != nil {
		return fmt.Errorf("getGenesisHash failed: %w", err)
	}
	if strings.TrimSpace(genesisHash) != strings.TrimSpace(cl.GenesisHash) {
		return fmt.Errorf("genesisHash mismatch: got %s want %s", genesisHash, cl.GenesisHash)
	}
	accts, owners, _, execs, err := fetchMultipleAccountsWithExecRPC(ctx, s.cfg.RPCTransport, rpcURL, []string{pol.ProgramID, progDataAddr, rtAddr})
	if err != nil {
		return err
	}
	if len(accts) != 3 || len(accts[0]) == 0 || len(accts[1]) == 0 || len(accts[2]) == 0 {
		return errors.New("missing on-chain WEN mining program/programdata/runtime account")
	}
	if !execs[0] {
		return errors.New("on-chain WEN mining program account is not executable")
	}
	if execs[1] {
		return errors.New("on-chain WEN mining programData account must not be executable")
	}
	progOwner, _ := ValidateSolanaPublicAddressOnly(owners[0])
	pdOwner, _ := ValidateSolanaPublicAddressOnly(owners[1])
	slot, mainAuth, err := onchain.VerifyBPFLoaderProgramDataPrefix(
		pol.ProgramID, progOwner, accts[0], pdOwner, accts[1],
		cl.ExpectedELFBytes, cl.ExpectedELFSHA256, cl.AllowedUpgradeAuthorities, cl.AllowImmutable,
	)
	if err != nil {
		return err
	}
	if depSlotStr := strings.TrimSpace(cl.DeploymentSlot); depSlotStr != "" {
		if depSlot, pErr := strconv.ParseUint(depSlotStr, 10, 64); pErr == nil && depSlot > 0 && slot < depSlot {
			return fmt.Errorf("programData deployment slot %d regressed below pinned manifest slot %d", slot, depSlot)
		}
	}
	rt, err := onchain.DecodeWENMiningRuntime(accts[2])
	if err != nil {
		return fmt.Errorf("runtime PDA decode failed: %w", err)
	}
	if rt.Ledger != pol.LedgerID {
		return fmt.Errorf("runtime ledger mismatch: got %s want %s", rt.Ledger, pol.LedgerID)
	}
	if cl.Mint != "" && rt.Mint != cl.Mint {
		return fmt.Errorf("runtime mint mismatch: got %s want %s", rt.Mint, cl.Mint)
	}
	if cl.BTCMint != "" && rt.BTCMint != cl.BTCMint {
		return fmt.Errorf("runtime btcMint mismatch: got %s want %s", rt.BTCMint, cl.BTCMint)
	}
	var fcodSlot uint64
	immutable := mainAuth == ""
	if hasFcod {
		fAccts, fOwners, _, fExecs, fErr := fetchMultipleAccountsWithExecRPC(ctx, s.cfg.RPCTransport, rpcURL, []string{fcodProgID, fcodPDAddr})
		if fErr != nil {
			return fmt.Errorf("fcod staking program RPC verify failed: %w", fErr)
		}
		if len(fAccts) != 2 || len(fAccts[0]) == 0 || len(fAccts[1]) == 0 {
			return errors.New("missing on-chain fcode-staking program or programData account")
		}
		if !fExecs[0] || fExecs[1] {
			return errors.New("on-chain fcode-staking executable flag mismatch")
		}
		fProgOwner, _ := ValidateSolanaPublicAddressOnly(fOwners[0])
		fPDOwner, _ := ValidateSolanaPublicAddressOnly(fOwners[1])
		var fAuth string
		var vErr error
		fcodSlot, fAuth, vErr = onchain.VerifyBPFLoaderProgramDataPrefix(
			fcodProgID, fProgOwner, fAccts[0], fPDOwner, fAccts[1],
			cl.FcodStaking.ExpectedELFBytes, cl.FcodStaking.ExpectedELFSHA256,
			cl.AllowedUpgradeAuthorities, cl.AllowImmutable,
		)
		if vErr != nil {
			return fmt.Errorf("fcod staking ELF verification failed: %w", vErr)
		}
		immutable = immutable && fAuth == ""
	}
	s.bpfVerifiedMu.Lock()
	if s.bpfVerified == nil {
		s.bpfVerified = make(map[string]bpfVerifiedRecord)
	}
	s.bpfVerified[cacheKey] = bpfVerifiedRecord{
		verifiedAt:  s.now().UTC().Unix(),
		slot:        slot,
		fcodSlot:    fcodSlot,
		immutable:   immutable,
		rpcURLHash:  sha256.Sum256([]byte(strings.TrimSpace(rpcURL))),
		genesisHash: strings.TrimSpace(cl.GenesisHash),
		ledgerID:    strings.TrimSpace(pol.LedgerID),
		mint:        strings.TrimSpace(cl.Mint),
		btcMint:     strings.TrimSpace(cl.BTCMint),
	}
	s.bpfVerifiedMu.Unlock()
	return nil
}

// ValidateSolanaPublicAddressOnly decodes a Base58 32-byte key cleanly for owner checks.
func ValidateSolanaPublicAddressOnly(raw string) ([]byte, error) {
	_, pk, err := ValidateSolanaPublicAddress(raw)
	if err != nil {
		return nil, err
	}
	return pk[:], nil
}

func fetchMultipleAccountsRPC(ctx context.Context, tr http.RoundTripper, rpcURL string, addrs []string) ([][]byte, []string, []uint64, error) {
	accts, owners, lamps, _, err := fetchMultipleAccountsWithExecRPC(ctx, tr, rpcURL, addrs)
	return accts, owners, lamps, err
}

func fetchMultipleAccountsWithExecRPC(ctx context.Context, tr http.RoundTripper, rpcURL string, addrs []string) ([][]byte, []string, []uint64, []bool, error) {
	return fetchMultipleAccountsSlicedWithExecRPC(ctx, tr, rpcURL, addrs, -1, 0)
}

func fetchMultipleAccountsSlicedWithExecRPC(ctx context.Context, tr http.RoundTripper, rpcURL string, addrs []string, sliceOffset, sliceLength int) ([][]byte, []string, []uint64, []bool, error) {
	accts, owners, lamps, execs, _, err := fetchMultipleAccountsSlicedWithSlotExecRPC(ctx, tr, rpcURL, addrs, sliceOffset, sliceLength)
	return accts, owners, lamps, execs, err
}

func fetchMultipleAccountsSlicedWithSlotExecRPC(ctx context.Context, tr http.RoundTripper, rpcURL string, addrs []string, sliceOffset, sliceLength int) ([][]byte, []string, []uint64, []bool, uint64, error) {
	var rpcOut struct {
		Context struct {
			Slot uint64 `json:"slot"`
		} `json:"context"`
		Value []*struct {
			Owner      string   `json:"owner"`
			Lamports   uint64   `json:"lamports"`
			Executable bool     `json:"executable"`
			Data       []string `json:"data"`
		} `json:"value"`
	}
	opts := map[string]any{"encoding": "base64", "commitment": "confirmed"}
	if sliceOffset >= 0 && sliceLength > 0 {
		opts["dataSlice"] = map[string]int{"offset": sliceOffset, "length": sliceLength}
	}
	if _, err := rpcJSONCall(ctx, tr, rpcURL, "getMultipleAccounts", []any{addrs, opts}, &rpcOut); err != nil {
		return nil, nil, nil, nil, 0, err
	}
	// Only an explicit null represents a missing account. Never pad a
	// truncated provider reply with apparent zero balances.
	if len(rpcOut.Value) != len(addrs) {
		return nil, nil, nil, nil, 0, errors.New("incomplete Solana account batch")
	}
	accts := make([][]byte, len(addrs))
	owners := make([]string, len(addrs))
	lamps := make([]uint64, len(addrs))
	execs := make([]bool, len(addrs))
	for i := range addrs {
		if rpcOut.Value[i] == nil {
			continue
		}
		v := rpcOut.Value[i]
		owners[i] = strings.TrimSpace(v.Owner)
		if owners[i] == "" {
			return nil, nil, nil, nil, 0, errors.New("missing Solana account owner")
		}
		lamps[i] = v.Lamports
		execs[i] = v.Executable
		if len(v.Data) > 0 && v.Data[0] != "" {
			if raw, dErr := base64.StdEncoding.DecodeString(v.Data[0]); dErr == nil {
				accts[i] = raw
			}
		}
	}
	return accts, owners, lamps, execs, rpcOut.Context.Slot, nil
}

// ReadWalletAccountsRPC reads read-only Solana account frames through the specified wallet's
// encrypted Primary/Fallback RPC without ever exposing RPC credentials to callers.
func (s *Service) ReadWalletAccountsRPC(ctx context.Context, walletID string, addrs []string) (WalletAccountsRPCResult, error) {
	return s.ReadWalletAccountsSlicedRPC(ctx, walletID, addrs, -1, 0)
}

// ReadWalletAccountsSlicedRPC reads read-only Solana account frames with an optional dataSlice
// (e.g. offset=0, length=45 for BPF ProgramData headers instead of downloading full ~860 KiB ELFs).
func (s *Service) ReadWalletAccountsSlicedRPC(ctx context.Context, walletID string, addrs []string, offset, length int) (WalletAccountsRPCResult, error) {
	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	clean, err := validateAccountReadAddrs(addrs)
	if err != nil {
		return WalletAccountsRPCResult{}, err
	}
	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, walletID)
	var rpcCreds sealedRPCPayload
	if err == nil {
		rpcCreds, err = s.unsealRPCLocked(ctx, w.ID)
	}
	s.mu.Unlock()
	if err != nil {
		return WalletAccountsRPCResult{}, err
	}
	return s.readAccountsSlicedViaCreds(ctx, clean, offset, length, w.RPC.Cluster, w.RPC.Host, rpcCreds)
}

// ReadDefaultSolanaAccountsSlicedRPC reads read-only Solana account frames through the sealed
// Workspace Default Solana RPC without exposing RPC credentials to callers.
func (s *Service) ReadDefaultSolanaAccountsSlicedRPC(ctx context.Context, addrs []string, offset, length int) (WalletAccountsRPCResult, error) {
	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	clean, err := validateAccountReadAddrs(addrs)
	if err != nil {
		return WalletAccountsRPCResult{}, err
	}
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return WalletAccountsRPCResult{}, errors.New("custody store closed")
	}
	defRPC, err := s.getDefaultRPCStatusLocked(ctx)
	var rpcCreds sealedRPCPayload
	if err == nil {
		if !defRPC.Configured {
			err = errors.New("workspace default Solana RPC is not configured")
		} else {
			rpcCreds, err = s.unsealDefaultRPCLocked(ctx)
		}
	}
	s.mu.Unlock()
	if err != nil {
		return WalletAccountsRPCResult{}, err
	}
	return s.readAccountsSlicedViaCreds(ctx, clean, offset, length, defRPC.Cluster, defRPC.Host, rpcCreds)
}

func validateAccountReadAddrs(addrs []string) ([]string, error) {
	if len(addrs) == 0 || len(addrs) > 100 {
		return nil, errors.New("addrs must contain 1..100 public keys")
	}
	clean := make([]string, len(addrs))
	for i, a := range addrs {
		c, _, err := ValidateSolanaPublicAddress(a)
		if err != nil {
			return nil, fmt.Errorf("invalid address[%d]: %w", i, err)
		}
		clean[i] = c
	}
	return clean, nil
}

func (s *Service) readAccountsSlicedViaCreds(ctx context.Context, clean []string, offset, length int, cluster, host string, rpcCreds sealedRPCPayload) (WalletAccountsRPCResult, error) {
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		return WalletAccountsRPCResult{
			Cluster:  cluster,
			RPCHost:  host,
			Accounts: make([][]byte, len(clean)),
			Owners:   make([]string, len(clean)),
			Lamports: make([]uint64, len(clean)),
		}, nil
	}
	// Only use the independently pinned origin from the sealed wallet configuration.
	// Reserve time for it even when the primary accepts a connection and stalls.
	if err := ctx.Err(); err != nil {
		return WalletAccountsRPCResult{}, err
	}
	backupHost := sanitizedRPCHostOnly(rpcCreds.FallbackURL)
	hasBackup := backupHost != "rpc" && backupHost != sanitizedRPCHostOnly(rpcCreds.PrimaryURL)
	primaryCtx := ctx
	if hasBackup {
		budget := 2 * time.Second
		if deadline, ok := ctx.Deadline(); ok {
			budget = min(budget, time.Until(deadline)/2)
		}
		var cancel context.CancelFunc
		primaryCtx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}
	accts, owners, lamps, _, ctxSlot, err := fetchMultipleAccountsSlicedWithSlotExecRPC(primaryCtx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, clean, offset, length)
	if err != nil && hasBackup && ctx.Err() == nil {
		// This includes a primary host cooldown. Both reads share the original
		// per-call credit ceiling and each attempt must pass its own quota gate.
		accts, owners, lamps, _, ctxSlot, err = fetchMultipleAccountsSlicedWithSlotExecRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, clean, offset, length)
		host = backupHost
	}
	if err != nil {
		return WalletAccountsRPCResult{}, err
	}
	return WalletAccountsRPCResult{
		Cluster:     cluster,
		RPCHost:     host,
		ContextSlot: ctxSlot,
		Accounts:    accts,
		Owners:      owners,
		Lamports:    lamps,
	}, nil
}

// ReadWalletRecentBlockhashRPC fetches a fresh recent blockhash and lastValidBlockHeight
// through the specified wallet's sealed Primary/Fallback RPC without exposing RPC credentials.
func (s *Service) ReadWalletRecentBlockhashRPC(ctx context.Context, walletID string) ([32]byte, uint64, error) {
	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, walletID)
	var rpcCreds sealedRPCPayload
	if err == nil {
		rpcCreds, err = s.unsealRPCLocked(ctx, w.ID)
	}
	s.mu.Unlock()
	if err != nil {
		return [32]byte{}, 0, err
	}
	return s.fetchBlockhashOrFixture(ctx, w.ID, rpcCreds.PrimaryURL, rpcCreds.FallbackURL)
}

func (s *Service) resolveReadRPCCredsForCluster(ctx context.Context, walletID, cluster string) (sealedRPCPayload, error) {
	wantCluster := strings.ToLower(strings.TrimSpace(cluster))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return sealedRPCPayload{}, errors.New("custody store closed")
	}
	if wid := strings.TrimSpace(walletID); wid != "" {
		w, err := s.getWalletLocked(ctx, wid)
		if err != nil {
			return sealedRPCPayload{}, err
		}
		rc := strings.ToLower(strings.TrimSpace(w.RPC.Cluster))
		if wantCluster != "" && rc != "" && rc != "custom" && rc != wantCluster {
			return sealedRPCPayload{}, fmt.Errorf("wallet RPC cluster %q does not match requested cluster %q", w.RPC.Cluster, cluster)
		}
		return s.unsealRPCLocked(ctx, w.ID)
	}
	defRPC, err := s.getDefaultRPCStatusLocked(ctx)
	if err != nil {
		return sealedRPCPayload{}, err
	}
	if !defRPC.Configured {
		return sealedRPCPayload{}, errors.New("workspace default Solana RPC is not configured")
	}
	rc := strings.ToLower(strings.TrimSpace(defRPC.Cluster))
	if wantCluster != "" && rc != "" && rc != "custom" && rc != wantCluster {
		return sealedRPCPayload{}, fmt.Errorf("default RPC cluster %q does not match requested cluster %q", defRPC.Cluster, cluster)
	}
	return s.unsealDefaultRPCLocked(ctx)
}

// ReadWalletAddressSignaturesRPC fetches recent confirmed transaction signatures + memos for addr
// through sealed wallet/default RPC credentials without ever leaking keys or API secrets.
func (s *Service) ReadWalletAddressSignaturesRPC(ctx context.Context, walletID, cluster, addr string, limit int) ([]SolanaSignatureSummary, error) {
	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	cleanAddr, _, err := ValidateSolanaPublicAddress(addr)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 25
	}
	if limit > 100 {
		limit = 100
	}
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		return []SolanaSignatureSummary{}, nil
	}
	rpcCreds, err := s.resolveReadRPCCredsForCluster(ctx, walletID, cluster)
	if err != nil {
		return nil, err
	}
	type rawSigItem struct {
		Signature string          `json:"signature"`
		BlockTime *int64          `json:"blockTime"`
		Err       json.RawMessage `json:"err"`
		Memo      string          `json:"memo"`
	}
	var raw []rawSigItem
	params := []any{cleanAddr, map[string]any{"limit": limit, "commitment": "confirmed"}}
	if _, rpcErr := rpcJSONCall(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, "getSignaturesForAddress", params, &raw); rpcErr != nil {
		if isRateLimitError(rpcErr) || strings.TrimSpace(rpcCreds.FallbackURL) == "" {
			return nil, rpcErr
		}
		if _, fbErr := rpcJSONCall(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, "getSignaturesForAddress", params, &raw); fbErr != nil {
			return nil, fbErr
		}
	}
	out := make([]SolanaSignatureSummary, 0, len(raw))
	for _, item := range raw {
		errStr := ""
		trimmedErr := strings.TrimSpace(string(item.Err))
		if trimmedErr != "" && trimmedErr != "null" {
			errStr = trimmedErr
		}
		out = append(out, SolanaSignatureSummary{
			Signature: strings.TrimSpace(item.Signature),
			BlockTime: item.BlockTime,
			Err:       errStr,
			Memo:      item.Memo,
		})
	}
	return out, nil
}

// ParseSolanaTxBalanceDeltas extracts verified preBalances/postBalances & SPL token deltas for ownerPubkey
// from a getTransaction (jsonParsed) JSON result payload.
func ParseSolanaTxBalanceDeltas(rawResult json.RawMessage, ownerPubkey string) (TxBalanceDeltas, error) {
	owner := strings.TrimSpace(ownerPubkey)
	if len(bytes.TrimSpace(rawResult)) == 0 || bytes.Equal(bytes.TrimSpace(rawResult), []byte("null")) {
		return TxBalanceDeltas{}, errors.New("transaction not yet available")
	}
	type tokenBalEntry struct {
		AccountIndex  int    `json:"accountIndex"`
		Mint          string `json:"mint"`
		Owner         string `json:"owner"`
		UITokenAmount struct {
			Amount string `json:"amount"`
		} `json:"uiTokenAmount"`
	}
	var txRes struct {
		Slot        uint64 `json:"slot"`
		Transaction struct {
			Signatures []string `json:"signatures"`
			Message    struct {
				AccountKeys []json.RawMessage `json:"accountKeys"`
			} `json:"message"`
		} `json:"transaction"`
		Meta *struct {
			Err               json.RawMessage `json:"err"`
			Fee               uint64          `json:"fee"`
			PreBalances       []uint64        `json:"preBalances"`
			PostBalances      []uint64        `json:"postBalances"`
			PreTokenBalances  []tokenBalEntry `json:"preTokenBalances"`
			PostTokenBalances []tokenBalEntry `json:"postTokenBalances"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(rawResult, &txRes); err != nil {
		return TxBalanceDeltas{}, err
	}
	if txRes.Meta == nil {
		return TxBalanceDeltas{}, errors.New("transaction metadata unavailable")
	}
	out := TxBalanceDeltas{
		Confirmed:         true,
		Slot:              txRes.Slot,
		FeeLamports:       txRes.Meta.Fee,
		TokenDeltasByMint: map[string]int64{},
	}
	if trimmedErr := strings.TrimSpace(string(txRes.Meta.Err)); trimmedErr != "" && trimmedErr != "null" {
		out.Err = trimmedErr
	}
	if sigs := txRes.Transaction.Signatures; len(sigs) == 1 && string(txRes.Meta.Err) == "null" {
		out.Signature = sigs[0]
	}
	keys := txRes.Transaction.Message.AccountKeys
	preBalances, postBalances := txRes.Meta.PreBalances, txRes.Meta.PostBalances
	var source string
	var debit uint64
	changed := 0
	for i, rawKey := range keys {
		var pub string
		if json.Unmarshal(rawKey, &pub) != nil {
			var obj struct {
				Pubkey string `json:"pubkey"`
			}
			_ = json.Unmarshal(rawKey, &obj)
			pub = obj.Pubkey
		}
		if i >= len(preBalances) || i >= len(postBalances) {
			continue
		}
		if i > 0 && preBalances[i] != postBalances[i] {
			changed++
			if preBalances[i] > postBalances[i] {
				source, debit = pub, preBalances[i]-postBalances[i]
			}
		}
		if owner != "" && strings.TrimSpace(pub) == owner {
			out.OwnerFeePayer = i == 0
			pre, post := preBalances[i], postBalances[i]
			if post >= pre && post-pre > math.MaxInt64 || pre > post && pre-post > math.MaxInt64 {
				return TxBalanceDeltas{}, errors.New("wallet balance delta out of range")
			}
			if post >= pre {
				out.SolDeltaLamports = int64(post - pre)
			} else {
				out.SolDeltaLamports = -int64(pre - post)
			}
		}
	}
	parseU64 := func(s string) int64 {
		var v int64
		for _, ch := range strings.TrimSpace(s) {
			if ch < '0' || ch > '9' {
				return 0
			}
			v = v*10 + int64(ch-'0')
		}
		return v
	}
	preTokenIdx := make(map[int]bool, len(txRes.Meta.PreTokenBalances))
	for _, tb := range txRes.Meta.PreTokenBalances {
		preTokenIdx[tb.AccountIndex] = true
		if strings.TrimSpace(tb.Owner) == owner && strings.TrimSpace(tb.Mint) != "" {
			out.TokenDeltasByMint[strings.TrimSpace(tb.Mint)] -= parseU64(tb.UITokenAmount.Amount)
		}
	}
	rentAccounted := make(map[int]bool)
	for _, tb := range txRes.Meta.PostTokenBalances {
		if strings.TrimSpace(tb.Owner) == owner && strings.TrimSpace(tb.Mint) != "" {
			out.TokenDeltasByMint[strings.TrimSpace(tb.Mint)] += parseU64(tb.UITokenAmount.Amount)
			idx := tb.AccountIndex
			if !preTokenIdx[idx] && !rentAccounted[idx] && idx > 0 && idx < len(txRes.Meta.PreBalances) && idx < len(txRes.Meta.PostBalances) {
				if txRes.Meta.PreBalances[idx] == 0 && txRes.Meta.PostBalances[idx] > 0 {
					out.ATARentLamports += txRes.Meta.PostBalances[idx]
					rentAccounted[idx] = true
				}
			}
		}
	}
	// A mixed claim can create an owner token account. Its rent is the
	// only allowed balance change besides the payer and the single debit.
	if out.OwnerFeePayer && out.Signature != "" && out.Slot > 0 && source != "" && source != owner &&
		len(keys) == len(preBalances) && len(keys) == len(postBalances) && changed == 1+len(rentAccounted) &&
		debit > 0 && debit <= 1<<53 && out.FeeLamports <= 1<<53 && out.ATARentLamports <= 1<<53 &&
		out.SolDeltaLamports == int64(debit)-int64(out.FeeLamports)-int64(out.ATARentLamports) {
		out.SoleSOLSource = source
	}
	return out, nil
}

// ReadWalletTxBalanceDeltasRPC fetches a confirmed transaction via sealed RPC and returns
// verified preBalances/postBalances and SPL token balance deltas for ownerPubkey.
func (s *Service) ReadWalletTxBalanceDeltasRPC(ctx context.Context, walletID, cluster, txSig, ownerPubkey string) (TxBalanceDeltas, error) {
	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	sig := strings.TrimSpace(txSig)
	if sig == "" {
		return TxBalanceDeltas{}, errors.New("tx signature required")
	}
	cleanOwner, _, err := ValidateSolanaPublicAddress(ownerPubkey)
	if err != nil {
		return TxBalanceDeltas{}, err
	}
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		return TxBalanceDeltas{}, nil
	}
	rpcCreds, err := s.resolveReadRPCCredsForCluster(ctx, walletID, cluster)
	if err != nil {
		return TxBalanceDeltas{}, err
	}
	var raw json.RawMessage
	params := []any{sig, map[string]any{"encoding": "jsonParsed", "maxSupportedTransactionVersion": 0, "commitment": "confirmed"}}
	if _, rpcErr := rpcJSONCall(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, "getTransaction", params, &raw); rpcErr != nil {
		if isRateLimitError(rpcErr) || strings.TrimSpace(rpcCreds.FallbackURL) == "" {
			return TxBalanceDeltas{}, rpcErr
		}
		if _, fbErr := rpcJSONCall(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, "getTransaction", params, &raw); fbErr != nil {
			return TxBalanceDeltas{}, fbErr
		}
	}
	return ParseSolanaTxBalanceDeltas(raw, cleanOwner)
}
