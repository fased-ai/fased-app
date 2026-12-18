package custody

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/qa8"
)

// PrepareReview validates signer policy fail-closed, constructs a canonical unsigned Solana transaction
// message, simulates it on the wallet's execution RPC, and persists an immutable review.
func (s *Service) PrepareReview(ctx context.Context, req PrepareReviewRequest) (WalletReview, error) {
	op := normalizeMiningOp(req.Operation)
	if qa8.Enabled && (!qaOperation(op) || req.WENMining == nil) {
		return WalletReview{}, ErrPolicyDenied
	}
	if op == "" {
		op = "solana.nativeTransfer"
	}
	if op != "solana.nativeTransfer" && op != "solana.batchNativeTransfer" && op != "solana.splTransferChecked" && op != "solana.closeTokenAccount" && op != "solana.batchCloseTokenAccount" && op != "solana.burnAndCloseTokenAccount" && op != "jupiter.swap" && op != "jupiter.triggerV1" && op != "jupiter.recurringV1" && !isSolanaDeFiOp(op) && !isMiningOperation(op) {
		return WalletReview{}, fmt.Errorf("%w: unsupported prepare operation %q", ErrPolicyDenied, op)
	}
	if math.IsNaN(req.EstimatedUSD) || math.IsInf(req.EstimatedUSD, 0) || req.EstimatedUSD < 0 {
		return WalletReview{}, fmt.Errorf("%w: invalid estimatedUSD", ErrPolicyDenied)
	}

	// Leave time to deliver the result and metering headers before the 35s
	// signer socket timeout. This budget applies only to unsigned mining reviews.
	if isMiningOperation(op) {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 26*time.Second)
		defer cancel()
		ctx = context.WithValue(ctx, miningReviewKey{}, true)
	}

	solPriceUSD := s.effectiveSOLPriceUSD(ctx)

	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, req.WalletID)
	if err != nil {
		s.mu.Unlock()
		return WalletReview{}, err
	}
	if w.Custody == CustodyWatch || w.Role == RoleWatch {
		s.mu.Unlock()
		return WalletReview{}, fmt.Errorf("%w: watch-only wallet cannot sign", ErrRoleDenied)
	}
	if err := s.checkWalletLifecycleExecutionLocked(ctx, w, op, req.Destination); err != nil {
		s.mu.Unlock()
		return WalletReview{}, err
	}
	panicToVaultOK := false
	if req.PanicEvacuate && !req.IsBotOrAuto && w.Role != RoleVault && (op == "solana.nativeTransfer" || op == "solana.splTransferChecked") {
		if candDest, _, _, dErr := s.resolveDestinationAddressLocked(ctx, req.Destination); dErr == nil {
			if _, isVault := s.isOwnedWalletAddressLocked(ctx, candDest); isVault {
				panicToVaultOK = true
			}
		}
	}
	if gFrozen, gReason := s.isGlobalFrozenLocked(ctx); gFrozen && !panicToVaultOK {
		s.mu.Unlock()
		return WalletReview{}, fmt.Errorf("%w: global emergency freeze active: %s", ErrPolicyDenied, firstStr(gReason, "owner freeze"))
	}
	if s.hasUnresolvedBroadcastLocked(ctx, w.ID) {
		s.mu.Unlock()
		return WalletReview{}, ErrAmbiguousState
	}
	if w.Policy.ExpiresAt > 0 && s.now().UTC().Unix() > w.Policy.ExpiresAt {
		s.mu.Unlock()
		return WalletReview{}, fmt.Errorf("%w: wallet policy expired", ErrPolicyDenied)
	}
	// Enforce hourly and daily transaction count quotas per wallet+cluster.
	if w.Policy.MaxTxPerHour > 0 || w.Policy.MaxTxPerDay > 0 {
		nowUnix := s.now().UTC().Unix()
		activeCluster := firstStr(w.RPC.Cluster, "mainnet-beta")
		if w.Policy.MaxTxPerHour > 0 {
			var hrCount uint32
			_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ledger WHERE wallet_id = ? AND cluster = ? AND state != ? AND created_at >= ?`,
				w.ID, activeCluster, LedgerFailed, nowUnix-3600).Scan(&hrCount)
			if hrCount >= w.Policy.MaxTxPerHour {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: hourly transaction quota (%d/hr) reached", ErrPolicyDenied, w.Policy.MaxTxPerHour)
			}
		}
		if w.Policy.MaxTxPerDay > 0 {
			var dayCount uint32
			_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ledger WHERE wallet_id = ? AND cluster = ? AND state != ? AND created_at >= ?`,
				w.ID, activeCluster, LedgerFailed, nowUnix-86400).Scan(&dayCount)
			if dayCount >= w.Policy.MaxTxPerDay {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: daily transaction quota (%d/day) reached", ErrPolicyDenied, w.Policy.MaxTxPerDay)
			}
		}
	}
	reqAgentID := strings.TrimSpace(req.AgentID)
	reqVenue := strings.ToLower(strings.TrimSpace(req.Venue))
	reqSkillID := strings.TrimSpace(req.SkillGrantID)
	var activeSkillGrant *SkillGrant
	if reqSkillID != "" {
		for i := range w.Connections.SkillGrants {
			if strings.TrimSpace(w.Connections.SkillGrants[i].SkillID) == reqSkillID {
				g := w.Connections.SkillGrants[i]
				activeSkillGrant = &g
				break
			}
		}
		if activeSkillGrant == nil {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: skill grant %q is not bound to wallet %s", ErrRoleDenied, reqSkillID, w.Handle)
		}
		if len(activeSkillGrant.Actions) == 0 || !slices.Contains(activeSkillGrant.Actions, op) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: skill grant %q does not permit operation %q", ErrPolicyDenied, reqSkillID, op)
		}
		if req.IsBotOrAuto && !activeSkillGrant.ScheduledAllowed {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: skill grant %q prohibits scheduled/autonomous execution", ErrPolicyDenied, reqSkillID)
		}
	}
	if req.IsBotOrAuto {
		if isMiningOperation(op) {
			if w.Role != RoleMining || w.Policy.Mining == nil {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: mining wallet requires MiningPolicy", ErrRoleDenied)
			}
			// MiningOpReveal moves 0 SOL and strictly prevents irreversible 10% unrevealed
			// forfeiture, so locally sealed commits are ALWAYS auto-revealable across all
			// RoleMining approval modes independent of AutoClaim.
			if op != MiningOpReveal {
				if w.Policy.ApprovalMode == ApprovalManualReview {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: mining wallet requires Semi-Auto or Auto policy", ErrRoleDenied)
				}
				if w.Policy.ApprovalMode == ApprovalSemiAuto && !((isMiningClaimOp(op) && w.Policy.Mining.AutoClaim) || isMiningAutonomousKeeperOpAllowed(op, w.Policy.Mining)) {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: Semi-Auto mining prohibits unattended commit, stake, or session operations", ErrRoleDenied)
				}
				if op == MiningOpStake && !w.Policy.Mining.AutoStakeWensat {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: unattended stake requires AutoStakeWensat enabled on MiningPolicy", ErrRoleDenied)
				}
				if op == MiningOpUnstake || op == MiningOpFcodDeposit || op == MiningOpFcodRedeem {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: %s requires manual owner authorization", ErrRoleDenied, op)
				}
			}
		} else {
			// Allow owner-configured Auto-Sweep transfers to w.Policy.Sweep.Destination on any non-manual native wallet (including Mining).
			isAuthorizedSweep := false
			if (op == "solana.nativeTransfer" || op == "solana.splTransferChecked") &&
				w.Custody == CustodyNativeSigner &&
				w.Role != RoleVault &&
				w.Policy.ApprovalMode != ApprovalManualReview &&
				w.Policy.Sweep != nil &&
				w.Policy.Sweep.Enabled &&
				strings.TrimSpace(w.Policy.Sweep.Destination) != "" {
				if op == "solana.nativeTransfer" || w.Policy.Sweep.SweepTokens {
					if reqDest, _, reqHandle, dErr := s.resolveDestinationAddressLocked(ctx, req.Destination); dErr == nil {
						if swDest, _, swHandle, sErr := s.resolveDestinationAddressLocked(ctx, w.Policy.Sweep.Destination); sErr == nil {
							isAuthorizedSweep = reqDest == swDest || (swHandle != "" && reqHandle == swHandle)
						}
					}
				}
			}
			if !isAuthorizedSweep {
				if w.Role == RoleVault || w.Role == RoleMining || w.Policy.ApprovalMode == ApprovalManualReview || !w.Connections.AllowTradeBots {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: wallet prohibits autonomous execution", ErrRoleDenied)
				}
				if reqAgentID != "" && !slices.Contains(w.Connections.AgentIDs, reqAgentID) {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: agent %q is not bound to wallet %s", ErrRoleDenied, reqAgentID, w.Handle)
				}
				if reqVenue != "" && (len(w.Connections.AllowedVenues) == 0 || !slices.Contains(w.Connections.AllowedVenues, reqVenue)) {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: venue %q is not allowed on wallet %s", ErrPolicyDenied, reqVenue, w.Handle)
				}
			}
		}
	}
	opAllowed := op == "solana.closeTokenAccount" || op == "solana.batchCloseTokenAccount" || panicToVaultOK || slices.Contains(w.Policy.Operations, op)
	if !opAllowed && op == "solana.burnAndCloseTokenAccount" && w.Role != RoleVault {
		opAllowed = slices.Contains(w.Policy.Operations, "solana.splTransferChecked")
	}
	if !opAllowed && op == "solana.batchNativeTransfer" {
		opAllowed = slices.Contains(w.Policy.Operations, "solana.nativeTransfer")
	}
	if !opAllowed && (op == "jupiter.triggerV1" || op == "jupiter.recurringV1") {
		opAllowed = slices.Contains(w.Policy.Operations, "jupiter.swap")
	}
	if !opAllowed && isSolanaDeFiOp(op) && !req.IsBotOrAuto {
		opAllowed = slices.Contains(w.Policy.Operations, "jupiter.swap")
	}
	if !opAllowed && !req.IsBotOrAuto && w.Policy.AllowOwnerAnyDestination && (op == "solana.nativeTransfer" || op == "solana.splTransferChecked") {
		opAllowed = true
	}
	if !opAllowed {
		s.mu.Unlock()
		return WalletReview{}, fmt.Errorf("%w: operation %q is not permitted in policy", ErrPolicyDenied, op)
	}
	if s.mainnetCustodyBlocked(w, op) {
		s.mu.Unlock()
		return WalletReview{}, fmt.Errorf("%w: mainnet non-WEN custody signing is locked inside fased-signer (start with --allow-mainnet-custody to unlock)", ErrPolicyDenied)
	}
	if op != "solana.closeTokenAccount" && op != "solana.batchCloseTokenAccount" && op != "solana.burnAndCloseTokenAccount" && !panicToVaultOK && (!slices.Contains(w.Policy.Programs, SolanaSystemProgram) || !slices.Contains(w.Policy.Programs, SolanaComputeBudget)) {
		s.mu.Unlock()
		return WalletReview{}, fmt.Errorf("%w: System and ComputeBudget programs must be allowed", ErrPolicyDenied)
	}

	var (
		destAddr           string
		destPK             [32]byte
		mintAddr           string
		outputMintAddr     string
		mintPK             [32]byte
		symbol             = "SOL"
		amountRaw          = req.AmountRaw
		amountHuman        string
		quotedOutRaw       uint64
		minOutRaw          uint64
		slippageBps        uint32
		estimatedUSD       float64
		decimals           uint8  = 9
		estFeeLamports     uint64 = 5_000
		programs           []string
		miningDetails      preparedMiningDetails
		batchTransferLegs  []onchain.NativeTransferLeg
		batchCloseLegs     []onchain.CloseTokenAccountLeg
		batchBurnLegs      []onchain.BurnAndCloseTokenAccountLeg
		extMsgBytes        []byte
		extALTKeys         []string
		extALTRefs         []onchain.AddressLookupTableRef
		extHasCoSigs       bool
		usedBridgeDest     bool
		isExternalTransfer bool
		exceedsAutoCap     bool
	)
	ownerCapOverrideAllowed := !req.IsBotOrAuto && w.Policy.AllowOwnerCapOverride

	switch op {
	case "solana.nativeTransfer":
		if amountRaw == 0 {
			parsed, pErr := ParseHumanSOLToLamports(req.AmountHuman)
			if pErr != nil {
				s.mu.Unlock()
				return WalletReview{}, pErr
			}
			amountRaw = parsed
		}
		var destHandleForm string
		destAddr, destPK, destHandleForm, err = s.resolveDestinationAddressLocked(ctx, req.Destination)
		if err != nil {
			s.mu.Unlock()
			return WalletReview{}, err
		}
		sweepDestOK := false
		if w.Policy.Sweep != nil && w.Policy.Sweep.Enabled && strings.TrimSpace(w.Policy.Sweep.Destination) != "" {
			if sd, _, sdHandle, sErr := s.resolveDestinationAddressLocked(ctx, w.Policy.Sweep.Destination); sErr == nil {
				sweepDestOK = sd == destAddr || (sdHandle != "" && sdHandle == destHandleForm)
			}
		}
		destOwned, _ := s.isOwnedWalletAddressLocked(ctx, destAddr)
		isExternalTransfer = !destOwned
		bridgeDestOK := req.AllowBridgeDeposit && w.Policy.AllowBridgeDeposits && !req.IsBotOrAuto && w.Role != RoleVault && w.Role != RoleMining
		if bridgeDestOK {
			usedBridgeDest = true
		}
		ownerAnyDestOK := !req.IsBotOrAuto && w.Policy.AllowOwnerAnyDestination && len(w.Policy.Destinations) == 0 && !(req.AllowBridgeDeposit && w.Role == RoleVault)
		if !panicToVaultOK && !sweepDestOK && !bridgeDestOK && !(!req.IsBotOrAuto && destOwned) && !ownerAnyDestOK && !slices.Contains(w.Policy.Destinations, destAddr) && !slices.Contains(w.Policy.Destinations, destHandleForm) {
			s.mu.Unlock()
			if req.AllowBridgeDeposit && !w.Policy.AllowBridgeDeposits {
				return WalletReview{}, fmt.Errorf("%w: destination %s is not in wallet allowlist (enable allowBridgeDeposits in wallet policy to permit ephemeral bridge/private-send deposit addresses)", ErrPolicyDenied, destAddr)
			}
			return WalletReview{}, fmt.Errorf("%w: destination %s is not in wallet allowlist", ErrPolicyDenied, destAddr)
		}
		if !panicToVaultOK && w.Policy.MinPerTxLamports > 0 && amountRaw < w.Policy.MinPerTxLamports {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: amount (%s SOL) is below minimum per-transaction floor (%s SOL)", ErrPolicyDenied, FormatLamportsToSOL(amountRaw), FormatLamportsToSOL(w.Policy.MinPerTxLamports))
		}
		if amountRaw > math.MaxUint64-estFeeLamports {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: amount overflows uint64 with fee", ErrPolicyDenied)
		}
		totalDebit := amountRaw + estFeeLamports
		if !panicToVaultOK {
			if w.Policy.SOLCap.MaxPerTxRaw == 0 || totalDebit > w.Policy.SOLCap.MaxPerTxRaw {
				if ownerCapOverrideAllowed {
					exceedsAutoCap = true
				} else {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: amount+fee exceeds per-transaction cap", ErrPolicyDenied)
				}
			}
			if w.DailySpentLamports > math.MaxUint64-w.DailyReservedLamports ||
				w.DailySpentLamports+w.DailyReservedLamports > math.MaxUint64-totalDebit ||
				w.Policy.SOLCap.MaxDailyRaw == 0 ||
				w.DailySpentLamports+w.DailyReservedLamports+totalDebit > w.Policy.SOLCap.MaxDailyRaw {
				if ownerCapOverrideAllowed {
					exceedsAutoCap = true
				} else {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: amount+fee exceeds remaining daily cap", ErrPolicyDenied)
				}
			}
		}
		amountHuman = FormatLamportsToSOL(amountRaw)
		estimatedUSD = effectiveSOLValuationUSD(solPriceUSD, amountRaw, req.EstimatedUSD)
		programs = []string{SolanaComputeBudget, SolanaSystemProgram}

	case "solana.batchNativeTransfer":
		if req.IsBotOrAuto {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: batch native transfers require manual owner authorization", ErrRoleDenied)
		}
		if len(req.BatchTransfers) == 0 || len(req.BatchTransfers) > 16 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: batchTransfers requires 1..16 legs", ErrPolicyDenied)
		}
		batchTransferLegs = make([]onchain.NativeTransferLeg, 0, len(req.BatchTransfers))
		var totalBatchLam uint64
		for i, leg := range req.BatchTransfers {
			if leg.AmountRaw == 0 {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: batch leg %d amount must be non-zero", ErrPolicyDenied, i)
			}
			dAddr, dPK, dHandle, dErr := s.resolveDestinationAddressLocked(ctx, leg.Destination)
			if dErr != nil {
				s.mu.Unlock()
				return WalletReview{}, dErr
			}
			dOwned, _ := s.isOwnedWalletAddressLocked(ctx, dAddr)
			if !dOwned && !slices.Contains(w.Policy.Destinations, dAddr) && !slices.Contains(w.Policy.Destinations, dHandle) {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: batch destination %s is not an owned wallet or allowlisted", ErrPolicyDenied, dAddr)
			}
			if totalBatchLam > math.MaxUint64-leg.AmountRaw {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: batch transfer sum overflows uint64", ErrPolicyDenied)
			}
			totalBatchLam += leg.AmountRaw
			batchTransferLegs = append(batchTransferLegs, onchain.NativeTransferLeg{
				Destination: dPK,
				Lamports:    leg.AmountRaw,
			})
			if destAddr == "" {
				destAddr = dAddr
			}
		}
		amountRaw = totalBatchLam
		if len(batchTransferLegs) > 1 {
			destAddr = fmt.Sprintf("batch:%d-wallets", len(batchTransferLegs))
		}
		if amountRaw > math.MaxUint64-estFeeLamports {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: batch amount overflows uint64 with fee", ErrPolicyDenied)
		}
		totalDebit := amountRaw + estFeeLamports
		if w.Policy.SOLCap.MaxPerTxRaw == 0 || totalDebit > w.Policy.SOLCap.MaxPerTxRaw {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: batch amount+fee exceeds per-transaction cap", ErrPolicyDenied)
		}
		if w.DailySpentLamports > math.MaxUint64-w.DailyReservedLamports ||
			w.DailySpentLamports+w.DailyReservedLamports > math.MaxUint64-totalDebit ||
			w.Policy.SOLCap.MaxDailyRaw == 0 ||
			w.DailySpentLamports+w.DailyReservedLamports+totalDebit > w.Policy.SOLCap.MaxDailyRaw {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: batch amount+fee exceeds remaining daily cap", ErrPolicyDenied)
		}
		amountHuman = FormatLamportsToSOL(amountRaw)
		estimatedUSD = effectiveSOLValuationUSD(solPriceUSD, amountRaw, req.EstimatedUSD)
		programs = []string{SolanaComputeBudget, SolanaSystemProgram}

	case "solana.splTransferChecked":
		mintAddr, mintPK, err = ValidateSolanaPublicAddress(req.Mint)
		if err != nil {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: invalid SPL mint address", ErrPolicyDenied)
		}
		var destHandleForm string
		destAddr, destPK, destHandleForm, err = s.resolveDestinationAddressLocked(ctx, req.Destination)
		if err != nil {
			s.mu.Unlock()
			return WalletReview{}, err
		}
		sweepTokenOK := false
		if w.Policy.Sweep != nil && w.Policy.Sweep.Enabled && w.Policy.Sweep.SweepTokens && strings.TrimSpace(w.Policy.Sweep.Destination) != "" {
			if sd, _, sdHandle, sErr := s.resolveDestinationAddressLocked(ctx, w.Policy.Sweep.Destination); sErr == nil {
				if sd == destAddr || (sdHandle != "" && sdHandle == destHandleForm) {
					if len(w.Policy.Sweep.SweepTokenMints) == 0 || slices.Contains(w.Policy.Sweep.SweepTokenMints, mintAddr) {
						sweepTokenOK = true
					}
				}
			}
		}
		destOwned, _ := s.isOwnedWalletAddressLocked(ctx, destAddr)
		isExternalTransfer = !destOwned
		tokProg := SolanaTokenProgram
		if strings.EqualFold(strings.TrimSpace(req.TokenProgram), "token-2022") || strings.TrimSpace(req.TokenProgram) == SolanaToken2022 {
			tokProg = SolanaToken2022
		}
		openManualSendOK := !req.IsBotOrAuto && (panicToVaultOK || w.Policy.AllowAnySwapToken)
		tc, ok := findTokenCap(w.Policy.TokenCaps, mintAddr)
		if !sweepTokenOK && !openManualSendOK && (!ok || tc.MaxPerTxRaw == 0 || tc.MaxDailyRaw == 0) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: SPL mint %s has no active token cap", ErrPolicyDenied, mintAddr)
		}
		tokProgAllowed := slices.Contains(w.Policy.Programs, tokProg) || (tokProg == SolanaToken2022 && slices.Contains(w.Policy.Programs, SolanaTokenProgram))
		if !panicToVaultOK && (!tokProgAllowed || !slices.Contains(w.Policy.Programs, SolanaATAProgram)) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: Token and AssociatedToken programs must be allowed", ErrPolicyDenied)
		}
		decimals = req.Decimals
		if decimals == 0 && ok {
			decimals = tc.Decimals
		} else if ok && tc.Decimals != 0 && decimals != tc.Decimals {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: SPL decimals mismatch policy cap (%d != %d)", ErrPolicyDenied, decimals, tc.Decimals)
		}
		if amountRaw == 0 {
			parsed, pErr := ParseHumanAmountToRaw(req.AmountHuman, decimals)
			if pErr != nil {
				s.mu.Unlock()
				return WalletReview{}, pErr
			}
			amountRaw = parsed
		}
		if !sweepTokenOK && !panicToVaultOK && ok && tc.MaxPerTxRaw > 0 && tc.MaxDailyRaw > 0 {
			if amountRaw > tc.MaxPerTxRaw || amountRaw > tc.MaxDailyRaw {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: SPL amount exceeds token cap", ErrPolicyDenied)
			}
			tokUse := w.DailyTokenUsage[mintAddr]
			if tokUse.SpentRaw > math.MaxUint64-tokUse.ReservedRaw ||
				tokUse.SpentRaw+tokUse.ReservedRaw > math.MaxUint64-amountRaw ||
				tokUse.SpentRaw+tokUse.ReservedRaw+amountRaw > tc.MaxDailyRaw {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: SPL amount exceeds remaining daily token cap", ErrPolicyDenied)
			}
		}
		bridgeTokenDestOK := req.AllowBridgeDeposit && w.Policy.AllowBridgeDeposits && !req.IsBotOrAuto && w.Role != RoleVault && w.Role != RoleMining && (mintAddr == onchain.USDC || mintAddr == onchain.USDT)
		if bridgeTokenDestOK {
			usedBridgeDest = true
		}
		ownerAnyTokenDestOK := !req.IsBotOrAuto && w.Policy.AllowOwnerAnyDestination && len(w.Policy.Destinations) == 0 && !(req.AllowBridgeDeposit && w.Role == RoleVault)
		if !panicToVaultOK && !sweepTokenOK && !bridgeTokenDestOK && !(!req.IsBotOrAuto && destOwned) && !ownerAnyTokenDestOK && !slices.Contains(w.Policy.Destinations, destAddr) && !slices.Contains(w.Policy.Destinations, destHandleForm) {
			s.mu.Unlock()
			if req.AllowBridgeDeposit && !w.Policy.AllowBridgeDeposits {
				return WalletReview{}, fmt.Errorf("%w: destination %s is not in wallet allowlist (enable allowBridgeDeposits in wallet policy to permit ephemeral bridge/private-send deposit addresses)", ErrPolicyDenied, destAddr)
			}
			return WalletReview{}, fmt.Errorf("%w: destination %s is not in wallet allowlist", ErrPolicyDenied, destAddr)
		}
		if activeSkillGrant != nil && len(activeSkillGrant.AllowedMints) > 0 && !slices.Contains(activeSkillGrant.AllowedMints, mintAddr) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: skill grant %q does not allow mint %s", ErrPolicyDenied, activeSkillGrant.SkillID, mintAddr)
		}
		const splATARentLamports uint64 = 2_039_280
		if req.CreateDestATA {
			estFeeLamports += splATARentLamports
		}
		if !panicToVaultOK && (w.Policy.SOLCap.MaxPerTxRaw < estFeeLamports ||
			w.Policy.SOLCap.MaxDailyRaw == 0 ||
			w.DailySpentLamports+w.DailyReservedLamports+estFeeLamports > w.Policy.SOLCap.MaxDailyRaw) {
			if ownerCapOverrideAllowed {
				exceedsAutoCap = true
			} else {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: fee and ATA rent lamports exceed remaining SOL cap", ErrPolicyDenied)
			}
		}
		symbol = firstStr(tc.Symbol, mintAddr[:6])
		amountHuman = FormatRawAmount(amountRaw, decimals)
		estimatedUSD = max(req.EstimatedUSD, stableMintValuationUSD(mintAddr, amountRaw))
		programs = []string{SolanaComputeBudget, SolanaATAProgram, tokProg}

	case "solana.closeTokenAccount":
		if req.IsBotOrAuto {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: closing token accounts requires manual owner authorization", ErrRoleDenied)
		}
		mintAddr, mintPK, err = ValidateSolanaPublicAddress(req.Mint)
		if err != nil {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: invalid mint address for CloseAccount", ErrPolicyDenied)
		}
		if strings.TrimSpace(req.Destination) != "" {
			var destHandleForm string
			destAddr, destPK, destHandleForm, err = s.resolveDestinationAddressLocked(ctx, req.Destination)
			if err != nil {
				s.mu.Unlock()
				return WalletReview{}, err
			}
			if destAddr != w.PublicKey {
				ownDest, _ := s.isOwnedWalletAddressLocked(ctx, destAddr)
				if !ownDest && !slices.Contains(w.Policy.Destinations, destAddr) && !slices.Contains(w.Policy.Destinations, destHandleForm) {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: rent reclaim destination %s must be an owned wallet or allowlisted destination", ErrPolicyDenied, destAddr)
				}
			}
		} else {
			destAddr, destPK, err = ValidateSolanaPublicAddress(w.PublicKey)
			if err != nil {
				s.mu.Unlock()
				return WalletReview{}, err
			}
		}
		tokProg := SolanaTokenProgram
		if strings.EqualFold(strings.TrimSpace(req.TokenProgram), "token-2022") || strings.TrimSpace(req.TokenProgram) == SolanaToken2022 {
			tokProg = SolanaToken2022
		}
		amountRaw = 0
		symbol = mintAddr[:6]
		amountHuman = "0.00203928"
		programs = []string{SolanaComputeBudget, tokProg}

	case "solana.batchCloseTokenAccount":
		if req.IsBotOrAuto {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: closing token accounts requires manual owner authorization", ErrRoleDenied)
		}
		if len(req.BatchCloseAccounts) == 0 || len(req.BatchCloseAccounts) > 16 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: batchCloseAccounts requires 1..16 accounts", ErrPolicyDenied)
		}
		if strings.TrimSpace(req.Destination) != "" {
			var destHandleForm string
			destAddr, destPK, destHandleForm, err = s.resolveDestinationAddressLocked(ctx, req.Destination)
			if err != nil {
				s.mu.Unlock()
				return WalletReview{}, err
			}
			if destAddr != w.PublicKey {
				ownDest, _ := s.isOwnedWalletAddressLocked(ctx, destAddr)
				if !ownDest && !slices.Contains(w.Policy.Destinations, destAddr) && !slices.Contains(w.Policy.Destinations, destHandleForm) {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: rent reclaim destination %s must be an owned wallet or allowlisted destination", ErrPolicyDenied, destAddr)
				}
			}
		} else {
			destAddr, destPK, err = ValidateSolanaPublicAddress(w.PublicKey)
			if err != nil {
				s.mu.Unlock()
				return WalletReview{}, err
			}
		}
		batchCloseLegs = make([]onchain.CloseTokenAccountLeg, 0, len(req.BatchCloseAccounts))
		progSet := map[string]bool{SolanaComputeBudget: true}
		programs = []string{SolanaComputeBudget}
		for i, cLeg := range req.BatchCloseAccounts {
			mAddr, mPK, mErr := ValidateSolanaPublicAddress(cLeg.Mint)
			if mErr != nil {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: invalid mint at batch close index %d", ErrPolicyDenied, i)
			}
			tp := SolanaTokenProgram
			if strings.EqualFold(strings.TrimSpace(cLeg.TokenProgram), "token-2022") || strings.TrimSpace(cLeg.TokenProgram) == SolanaToken2022 {
				tp = SolanaToken2022
			}
			if !progSet[tp] {
				progSet[tp] = true
				programs = append(programs, tp)
			}
			batchCloseLegs = append(batchCloseLegs, onchain.CloseTokenAccountLeg{
				Mint:           mPK,
				TokenProgramID: tp,
			})
			if mintAddr == "" {
				mintAddr = mAddr
			}
		}
		amountRaw = 0
		symbol = fmt.Sprintf("%d", len(batchCloseLegs))
		amountHuman = FormatLamportsToSOL(uint64(len(batchCloseLegs)) * 2_039_280)

	case "solana.burnAndCloseTokenAccount":
		if req.IsBotOrAuto {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: burning and closing token accounts requires manual owner authorization", ErrRoleDenied)
		}
		if math.IsNaN(req.EstimatedUSD) || math.IsInf(req.EstimatedUSD, 0) || req.EstimatedUSD < 0 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: invalid estimatedUSD for burnAndCloseTokenAccount", ErrPolicyDenied)
		}
		if req.EstimatedUSD > MaxBurnDustUSD {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: burnAndCloseTokenAccount value ($%.2f) exceeds dust ceiling ($%.2f)", ErrPolicyDenied, req.EstimatedUSD, MaxBurnDustUSD)
		}
		if !slices.Contains(w.Policy.Programs, SolanaComputeBudget) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: burnAndCloseTokenAccount requires ComputeBudget program in wallet policy", ErrPolicyDenied)
		}
		burnInputs := req.BatchBurnCloseAccounts
		if len(burnInputs) == 0 && strings.TrimSpace(req.Mint) != "" && req.AmountRaw > 0 {
			burnInputs = []BatchBurnCloseInput{{
				Mint:         req.Mint,
				AmountRaw:    req.AmountRaw,
				Decimals:     req.Decimals,
				TokenProgram: req.TokenProgram,
			}}
		}
		if len(burnInputs) == 0 || len(burnInputs) > 8 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: burnAndCloseTokenAccount requires 1..8 dust accounts", ErrPolicyDenied)
		}
		if strings.TrimSpace(req.Destination) != "" {
			var destHandleForm string
			destAddr, destPK, destHandleForm, err = s.resolveDestinationAddressLocked(ctx, req.Destination)
			if err != nil {
				s.mu.Unlock()
				return WalletReview{}, err
			}
			if destAddr != w.PublicKey {
				ownDest, _ := s.isOwnedWalletAddressLocked(ctx, destAddr)
				if !ownDest && !slices.Contains(w.Policy.Destinations, destAddr) && !slices.Contains(w.Policy.Destinations, destHandleForm) {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: rent reclaim destination %s must be an owned wallet or allowlisted destination", ErrPolicyDenied, destAddr)
				}
			}
		} else {
			destAddr, destPK, err = ValidateSolanaPublicAddress(w.PublicKey)
			if err != nil {
				s.mu.Unlock()
				return WalletReview{}, err
			}
		}
		var verifiedManifest *onchain.WENMiningVerifiedManifest
		if vm, mErr := s.getVerifiedMiningManifestLocked(ctx); mErr == nil {
			verifiedManifest = vm
		}
		batchBurnLegs = make([]onchain.BurnAndCloseTokenAccountLeg, 0, len(burnInputs))
		progSet := map[string]bool{SolanaComputeBudget: true}
		programs = []string{SolanaComputeBudget}
		for i, bLeg := range burnInputs {
			mAddr, mPK, mErr := ValidateSolanaPublicAddress(bLeg.Mint)
			if mErr != nil || bLeg.AmountRaw == 0 || bLeg.Decimals > 18 {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: invalid burn-and-close leg at index %d", ErrPolicyDenied, i)
			}
			if isProtectedBurnMint(mAddr, w, verifiedManifest) {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: mint %s is protected and cannot be burned by rent reclaim", ErrPolicyDenied, mAddr)
			}
			tp := SolanaTokenProgram
			if strings.EqualFold(strings.TrimSpace(bLeg.TokenProgram), "token-2022") || strings.TrimSpace(bLeg.TokenProgram) == SolanaToken2022 {
				tp = SolanaToken2022
			}
			tpAllowed := slices.Contains(w.Policy.Programs, tp) || (tp == SolanaToken2022 && slices.Contains(w.Policy.Programs, SolanaTokenProgram))
			if !tpAllowed {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: burnAndCloseTokenAccount requires token program %s in wallet policy", ErrPolicyDenied, tp)
			}
			if !progSet[tp] {
				progSet[tp] = true
				programs = append(programs, tp)
			}
			batchBurnLegs = append(batchBurnLegs, onchain.BurnAndCloseTokenAccountLeg{
				Mint:           mPK,
				AmountRaw:      bLeg.AmountRaw,
				Decimals:       bLeg.Decimals,
				TokenProgramID: tp,
			})
			if mintAddr == "" {
				mintAddr = mAddr
			}
		}
		amountRaw = 0
		estimatedUSD = req.EstimatedUSD
		symbol = fmt.Sprintf("%d", len(batchBurnLegs))
		amountHuman = FormatLamportsToSOL(uint64(len(batchBurnLegs)) * 2_039_280)

	case "jupiter.triggerV1", "jupiter.recurringV1":
		if req.IsBotOrAuto {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: on-chain Jupiter orders require manual owner authorization", ErrRoleDenied)
		}
		if strings.TrimSpace(req.RawUnsignedTxBase64) == "" {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: rawUnsignedTxBase64 required for %s", ErrPolicyDenied, op)
		}
		_, ownerPK, pkErr := ValidateSolanaPublicAddress(w.PublicKey)
		if pkErr != nil {
			s.mu.Unlock()
			return WalletReview{}, pkErr
		}
		mintAddr = strings.TrimSpace(req.Mint)
		outputMintAddr = strings.TrimSpace(req.OutputMint)
		decimals = req.Decimals
		if decimals == 0 {
			if mintAddr == onchain.SOL {
				decimals = 9
			} else {
				decimals = 6
			}
		}
		amountHuman = strings.TrimSpace(req.AmountHuman)
		if amountRaw == 0 && amountHuman != "" && amountHuman != "0" {
			parsed, pErr := ParseHumanAmountToRaw(amountHuman, decimals)
			if pErr != nil {
				s.mu.Unlock()
				return WalletReview{}, pErr
			}
			amountRaw = parsed
		}
		if amountHuman == "" {
			amountHuman = FormatRawAmount(amountRaw, decimals)
		}
		auxSpec := onchain.JupiterAuxSpec{
			ExpectedOwner: ownerPK,
			InputMint:     mintAddr,
			OutputMint:    outputMintAddr,
			MaxInputRaw:   amountRaw,
			MinOutputRaw:  req.MinOutputRaw,
			IsCancel:      amountRaw == 0,
			EnforceCaps:   true,
		}
		var (
			trigPkt onchain.ValidatedSolanaPacket
			vErr    error
		)
		if op == "jupiter.recurringV1" {
			trigPkt, vErr = onchain.ExtractAndValidateJupiterRecurringPacketStrict(req.RawUnsignedTxBase64, auxSpec)
			destAddr = onchain.JupiterRecurringV1
		} else {
			trigPkt, vErr = onchain.ExtractAndValidateJupiterTriggerPacketStrict(req.RawUnsignedTxBase64, auxSpec)
			destAddr = onchain.JupiterTriggerV1
		}
		if vErr != nil {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: %v", ErrPolicyDenied, vErr)
		}
		extMsgBytes = trigPkt.Message
		extALTKeys = trigPkt.AddressLookupTables
		extALTRefs = trigPkt.AddressLookupTableRefs
		extHasCoSigs = trigPkt.RequiredSignatures > 1
		symbol = firstStr(strings.TrimSpace(req.Symbol), firstStr(shortMintLabel(mintAddr), "ORDER"))
		estFeeLamports = 15_000
		estimatedUSD = req.EstimatedUSD
		if amountRaw > 0 {
			if mintAddr == onchain.SOL {
				if amountRaw > math.MaxUint64-estFeeLamports {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: Trigger V1 SOL amount overflows uint64", ErrPolicyDenied)
				}
				solNeed := amountRaw + estFeeLamports
				if w.Policy.SOLCap.MaxPerTxRaw < solNeed ||
					w.DailySpentLamports > math.MaxUint64-w.DailyReservedLamports ||
					w.DailySpentLamports+w.DailyReservedLamports > math.MaxUint64-solNeed ||
					w.DailySpentLamports+w.DailyReservedLamports+solNeed > w.Policy.SOLCap.MaxDailyRaw {
					if ownerCapOverrideAllowed {
						exceedsAutoCap = true
					} else {
						s.mu.Unlock()
						return WalletReview{}, fmt.Errorf("%w: Trigger V1 SOL amount exceeds wallet SOL cap", ErrPolicyDenied)
					}
				}
				estimatedUSD = max(estimatedUSD, effectiveSOLValuationUSD(solPriceUSD, amountRaw, 0))
			} else if mintAddr != "" {
				if tc, ok := findTokenCap(w.Policy.TokenCaps, mintAddr); ok {
					if amountRaw > tc.MaxPerTxRaw {
						s.mu.Unlock()
						return WalletReview{}, fmt.Errorf("%w: Trigger V1 token amount exceeds per-tx cap for %s", ErrPolicyDenied, mintAddr)
					}
					tokUse := w.DailyTokenUsage[mintAddr]
					if tokUse.SpentRaw > math.MaxUint64-tokUse.ReservedRaw ||
						tokUse.SpentRaw+tokUse.ReservedRaw > math.MaxUint64-amountRaw ||
						tokUse.SpentRaw+tokUse.ReservedRaw+amountRaw > tc.MaxDailyRaw {
						s.mu.Unlock()
						return WalletReview{}, fmt.Errorf("%w: Trigger V1 token amount exceeds daily cap for %s", ErrPolicyDenied, mintAddr)
					}
				} else if !w.Policy.AllowAnySwapToken {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: Trigger V1 token mint %s is not allowlisted in wallet token caps", ErrPolicyDenied, mintAddr)
				}
				if w.Policy.SOLCap.MaxPerTxRaw < estFeeLamports ||
					w.DailySpentLamports+w.DailyReservedLamports+estFeeLamports > w.Policy.SOLCap.MaxDailyRaw {
					if ownerCapOverrideAllowed {
						exceedsAutoCap = true
					} else {
						s.mu.Unlock()
						return WalletReview{}, fmt.Errorf("%w: fee lamports exceed remaining SOL cap", ErrPolicyDenied)
					}
				}
				estimatedUSD = max(estimatedUSD, stableMintValuationUSD(mintAddr, amountRaw))
			}
			if (w.Policy.MaxDailyUSD > 0 || w.Policy.MaxWeeklyUSD > 0 || w.Policy.DailyLossCapUSD > 0) && estimatedUSD <= 0 {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: Trigger V1 order requires non-zero USD valuation when USD caps are configured", ErrPolicyDenied)
			}
			if w.Policy.MaxDailyUSD > 0 && estimatedUSD > w.Policy.MaxDailyUSD {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: Trigger V1 order ($%.2f) exceeds max daily USD cap ($%.2f)", ErrPolicyDenied, estimatedUSD, w.Policy.MaxDailyUSD)
			}
		} else {
			if w.Policy.SOLCap.MaxPerTxRaw < estFeeLamports ||
				w.DailySpentLamports+w.DailyReservedLamports+estFeeLamports > w.Policy.SOLCap.MaxDailyRaw {
				if ownerCapOverrideAllowed {
					exceedsAutoCap = true
				} else {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: fee lamports exceed remaining SOL cap", ErrPolicyDenied)
				}
			}
		}
		programs = trigPkt.Programs

	case "jupiter.swap":
		if req.JupiterQuote == nil {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: jupiterQuote required for jupiter.swap", ErrPolicyDenied)
		}
		q := *req.JupiterQuote
		if !slices.Contains(w.Policy.Programs, SolanaJupiterV6Program) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: Jupiter v6 program is not permitted in policy", ErrPolicyDenied)
		}
		for _, ix := range q.Instructions {
			progOK := slices.Contains(w.Policy.Programs, ix.ProgramID)
			if !progOK && ix.ProgramID == SolanaToken2022 && slices.Contains(w.Policy.Programs, SolanaTokenProgram) {
				progOK = true
			}
			if !progOK {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: swap instruction program %s not permitted in policy", ErrPolicyDenied, ix.ProgramID)
			}
		}
		maxSlip := w.Policy.MaxSlippageBps
		if activeSkillGrant != nil && activeSkillGrant.MaxSlippageBps > 0 && activeSkillGrant.MaxSlippageBps < maxSlip {
			maxSlip = activeSkillGrant.MaxSlippageBps
		}
		if maxSlip == 0 || uint32(q.SlippageBPS) > maxSlip {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: swap slippage %d bps exceeds max %d bps", ErrPolicyDenied, q.SlippageBPS, maxSlip)
		}
		if req.OutputMint != "" && q.OutputMint != strings.TrimSpace(req.OutputMint) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: swap output mint mismatch", ErrPolicyDenied)
		}
		openSwapsEnabled := w.Policy.AllowAnySwapToken
		if q.OutputMint != onchain.SOL && !openSwapsEnabled {
			if _, ok := findTokenCap(w.Policy.TokenCaps, q.OutputMint); !ok {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: swap output mint %s is not allowlisted in wallet token caps", ErrPolicyDenied, q.OutputMint)
			}
		}
		if w.Policy.BlockFreezeAuthority && req.OutputFreezeAuthority && q.OutputMint != onchain.SOL {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: output token has active freeze authority (blocked by wallet policy)", ErrPolicyDenied)
		}
		if w.Policy.MinOrganicScore > 0 && q.OutputMint != onchain.SOL && q.OutputMint != onchain.USDC {
			if req.OutputOrganicScore == nil {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: missing output token organic score (policy floor %.0f)", ErrPolicyDenied, w.Policy.MinOrganicScore)
			}
			if *req.OutputOrganicScore < w.Policy.MinOrganicScore {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: output token organic score %.0f is below policy floor %.0f", ErrPolicyDenied, *req.OutputOrganicScore, w.Policy.MinOrganicScore)
			}
		}
		if activeSkillGrant != nil && len(activeSkillGrant.AllowedMints) > 0 {
			if !slices.Contains(activeSkillGrant.AllowedMints, q.InputMint) || !slices.Contains(activeSkillGrant.AllowedMints, q.OutputMint) {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: skill grant %q does not allow swap mint pair", ErrPolicyDenied, activeSkillGrant.SkillID)
			}
		}
		if q.Owner != "" && q.Owner != w.PublicKey {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: swap quote owner differs from wallet", ErrPolicyDenied)
		}
		q.Owner = w.PublicKey
		inRaw, uErr := onchain.Uint(q.Amount)
		if uErr != nil || inRaw == 0 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: invalid swap input amount", ErrPolicyDenied)
		}
		outRaw, oErr := onchain.Uint(q.Output)
		if oErr != nil || outRaw == 0 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: swap output amount must be positive", ErrPolicyDenied)
		}
		// Compute conservative minOutRaw and enforce caller/floor minimums so worst-price
		// outputs (e.g. q.Output="1") cannot drain a wallet cap.
		minOutRaw = outRaw
		if q.SlippageBPS > 0 && q.SlippageBPS < 10_000 {
			minOutRaw = outRaw * uint64(10_000-q.SlippageBPS) / 10_000
		}
		if q.MinimumOutput != "" {
			if parsedMin, mErr := onchain.Uint(q.MinimumOutput); mErr == nil && parsedMin > minOutRaw {
				minOutRaw = parsedMin
			}
		}
		if req.MinOutputRaw > 0 && outRaw < req.MinOutputRaw {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: swap output %d below required floor %d", ErrPolicyDenied, outRaw, req.MinOutputRaw)
		}
		if minOutRaw == 0 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: swap minimum output must be positive after slippage", ErrPolicyDenied)
		}
		// Catch degenerate USDC/USDT/SOL worst-price drain (e.g. >= 0.01 SOL quoted for < $0.01 stablecoin).
		if q.InputMint == onchain.SOL && (q.OutputMint == onchain.USDC || q.OutputMint == onchain.USDT) && inRaw >= 10_000_000 && outRaw < 10_000 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: swap output %d micro-stable for %d lamports fails minimum price floor", ErrPolicyDenied, outRaw, inRaw)
		}
		estimatedUSD = max(req.EstimatedUSD, stableMintValuationUSD(q.InputMint, inRaw))
		estimatedUSD = max(estimatedUSD, stableMintValuationUSD(q.OutputMint, outRaw))
		if q.InputMint == onchain.SOL {
			estimatedUSD = max(estimatedUSD, effectiveSOLValuationUSD(solPriceUSD, inRaw, 0))
		}
		if q.OutputMint == onchain.SOL {
			estimatedUSD = max(estimatedUSD, effectiveSOLValuationUSD(solPriceUSD, outRaw, 0))
		}
		if w.Policy.MaxDailyUSD > 0 && estimatedUSD > w.Policy.MaxDailyUSD {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: estimated swap notional ($%.2f) exceeds daily USD cap ($%.2f)", ErrPolicyDenied, estimatedUSD, w.Policy.MaxDailyUSD)
		}
		quotedOutRaw = outRaw
		outputMintAddr = q.OutputMint
		slippageBps = uint32(q.SlippageBPS)

		feeWorst := max(q.FeeLamports, q.MaxFeeLamports)
		if feeWorst > estFeeLamports {
			estFeeLamports = feeWorst
		}
		// Derive ATA creation rent inside signer from actual AssociatedToken setup instructions
		// instead of trusting caller-supplied q.RentLamports (which could be zeroed).
		const solanaATARentLamports uint64 = 2_039_280
		var ataSetupCount uint64
		for _, ix := range q.Instructions {
			if ix.ProgramID == SolanaATAProgram {
				ataSetupCount++
			}
		}
		effectiveRent := max(q.RentLamports, ataSetupCount*solanaATARentLamports)
		if effectiveRent > 0 {
			if estFeeLamports > math.MaxUint64-effectiveRent {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: swap fee+rent overflows uint64", ErrPolicyDenied)
			}
			estFeeLamports += effectiveRent
		}
		if q.InputMint == onchain.SOL {
			if inRaw > math.MaxUint64-estFeeLamports {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: swap SOL amount overflows with fee", ErrPolicyDenied)
			}
			totalDebit := inRaw + estFeeLamports
			if w.Policy.SOLCap.MaxPerTxRaw == 0 || totalDebit > w.Policy.SOLCap.MaxPerTxRaw ||
				w.DailySpentLamports+w.DailyReservedLamports+totalDebit > w.Policy.SOLCap.MaxDailyRaw {
				if ownerCapOverrideAllowed {
					exceedsAutoCap = true
				} else {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: swap SOL amount+fee exceeds wallet cap", ErrPolicyDenied)
				}
			}
			amountHuman = FormatLamportsToSOL(inRaw)
		} else {
			tc, ok := findTokenCap(w.Policy.TokenCaps, q.InputMint)
			if ok {
				if tc.MaxPerTxRaw == 0 || tc.MaxDailyRaw == 0 || inRaw > tc.MaxPerTxRaw || inRaw > tc.MaxDailyRaw {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: swap input mint %s exceeds or lacks token cap", ErrPolicyDenied, q.InputMint)
				}
				tokUse := w.DailyTokenUsage[q.InputMint]
				if tokUse.SpentRaw > math.MaxUint64-tokUse.ReservedRaw ||
					tokUse.SpentRaw+tokUse.ReservedRaw > math.MaxUint64-inRaw ||
					tokUse.SpentRaw+tokUse.ReservedRaw+inRaw > tc.MaxDailyRaw {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: swap input mint %s exceeds remaining daily token cap", ErrPolicyDenied, q.InputMint)
				}
				amountHuman = FormatRawAmount(inRaw, tc.Decimals)
			} else if !openSwapsEnabled {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: swap input mint %s exceeds or lacks token cap", ErrPolicyDenied, q.InputMint)
			} else {
				inDec := req.Decimals
				if inDec == 0 {
					inDec = 6
				}
				amountHuman = FormatRawAmount(inRaw, inDec)
			}
			if w.Policy.SOLCap.MaxPerTxRaw < estFeeLamports ||
				w.DailySpentLamports+w.DailyReservedLamports+estFeeLamports > w.Policy.SOLCap.MaxDailyRaw {
				if ownerCapOverrideAllowed {
					exceedsAutoCap = true
				} else {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: fee lamports exceed remaining SOL cap", ErrPolicyDenied)
				}
			}
		}
		if q.PlatformFeeBPS > 0 {
			if strings.TrimSpace(q.FeeOwner) == "" || strings.TrimSpace(q.FeeAccount) == "" {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: platformFeeBps requires explicit feeOwner and feeAccount", ErrPolicyDenied)
			}
			if pinnedTreasury := onchain.ConfiguredSolanaFeeTreasury(); pinnedTreasury != "" && strings.TrimSpace(q.FeeOwner) != pinnedTreasury {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: swap feeOwner %s does not match pinned Fased fee treasury", ErrPolicyDenied, q.FeeOwner)
			}
		}
		if vErr := onchain.ValidateInstructions(q); vErr != nil {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: %v", ErrPolicyDenied, vErr)
		}
		mintAddr = q.InputMint
		destAddr = q.OutputMint
		amountRaw = inRaw
		symbol = "JUP-SWAP"
		progList := []string{SolanaComputeBudget}
		for _, ix := range q.Instructions {
			if !slices.Contains(progList, ix.ProgramID) {
				progList = append(progList, ix.ProgramID)
			}
		}
		programs = progList

	case DeFiOpDeposit, DeFiOpWithdraw, DeFiOpClaim, DeFiOpStake, DeFiOpSupply:
		progID := strings.TrimSpace(req.DeFiProgramID)
		if progID == "" {
			progID = strings.TrimSpace(req.Destination)
		}
		if !onchain.IsAllowedSolanaDeFiProgram(progID) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: DeFi program %q is not in Fased pinned allowlist", ErrPolicyDenied, progID)
		}
		if !slices.Contains(w.Policy.Programs, progID) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: DeFi execution requires program %s allowlisted in wallet policy", ErrPolicyDenied, progID)
		}
		destAddr = progID
		mintAddr = strings.TrimSpace(req.Mint)
		if mintAddr == "" {
			mintAddr = onchain.SOL
		}
		outputMintAddr = strings.TrimSpace(req.OutputMint)
		symbol = firstStr(strings.TrimSpace(req.Symbol), shortMintLabel(mintAddr))
		decimals = req.Decimals
		if decimals == 0 {
			if mintAddr == onchain.SOL {
				decimals = 9
			} else {
				decimals = 6
			}
		}
		amountHuman = strings.TrimSpace(req.AmountHuman)
		if amountRaw == 0 && amountHuman != "" && amountHuman != "0" {
			parsed, pErr := ParseHumanAmountToRaw(amountHuman, decimals)
			if pErr != nil {
				s.mu.Unlock()
				return WalletReview{}, pErr
			}
			amountRaw = parsed
		}
		if isSolanaDeFiOutgoingOp(op) && amountRaw == 0 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: amount must be positive for %s", ErrPolicyDenied, op)
		}
		if amountHuman == "" {
			amountHuman = FormatRawAmount(amountRaw, decimals)
		}
		minOutRaw = req.MinOutputRaw
		slippageBps = req.SlippageBps
		rawTx := strings.TrimSpace(req.RawUnsignedTxBase64)
		if rawTx != "" {
			_, ownerPK, pkErr := ValidateSolanaPublicAddress(w.PublicKey)
			if pkErr != nil {
				s.mu.Unlock()
				return WalletReview{}, pkErr
			}
			defiPkt, vErr := onchain.ExtractAndValidateSolanaDeFiPacketStrict(rawTx, onchain.DeFiValidationSpec{
				Owner:             ownerPK,
				Op:                op,
				ExpectedProgramID: progID,
				InputMint:         mintAddr,
				OutputMint:        outputMintAddr,
				MaxInputRaw:       amountRaw,
				MinOutputRaw:      req.MinOutputRaw,
				MaxSlippageBps:    req.SlippageBps,
			})
			if vErr != nil {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: %v", ErrPolicyDenied, vErr)
			}
			extMsgBytes = defiPkt.Message
			extALTKeys = defiPkt.AddressLookupTables
			extALTRefs = defiPkt.AddressLookupTableRefs
			extHasCoSigs = defiPkt.RequiredSignatures > 1
			programs = defiPkt.Programs
		} else {
			isFixtureOrDevnet := s.cfg.FixtureMode || strings.EqualFold(strings.TrimSpace(w.RPC.Cluster), "devnet")
			if !isFixtureOrDevnet {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: Mainnet DeFi %s requires rawUnsignedTxBase64 from protocol builder or LST Jupiter route", ErrPolicyDenied, op)
			}
			programs = []string{SolanaComputeBudget, SolanaMemoProgram, progID}
		}
		estimatedUSD = req.EstimatedUSD
		estFeeLamports = 15_000
		if isSolanaDeFiOutgoingOp(op) {
			if mintAddr == onchain.SOL {
				if amountRaw > math.MaxUint64-estFeeLamports {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: DeFi SOL amount overflows uint64", ErrPolicyDenied)
				}
				solNeed := amountRaw + estFeeLamports
				if w.Policy.SOLCap.MaxPerTxRaw < solNeed ||
					w.DailySpentLamports > math.MaxUint64-w.DailyReservedLamports ||
					w.DailySpentLamports+w.DailyReservedLamports > math.MaxUint64-solNeed ||
					w.DailySpentLamports+w.DailyReservedLamports+solNeed > w.Policy.SOLCap.MaxDailyRaw {
					if ownerCapOverrideAllowed {
						exceedsAutoCap = true
					} else {
						s.mu.Unlock()
						return WalletReview{}, fmt.Errorf("%w: DeFi SOL amount exceeds wallet SOL cap", ErrPolicyDenied)
					}
				}
			} else {
				if tc, ok := findTokenCap(w.Policy.TokenCaps, mintAddr); ok {
					if amountRaw > tc.MaxPerTxRaw {
						s.mu.Unlock()
						return WalletReview{}, fmt.Errorf("%w: DeFi token amount exceeds per-tx cap for %s", ErrPolicyDenied, mintAddr)
					}
					tokUse := w.DailyTokenUsage[mintAddr]
					if tokUse.SpentRaw > math.MaxUint64-tokUse.ReservedRaw ||
						tokUse.SpentRaw+tokUse.ReservedRaw > math.MaxUint64-amountRaw ||
						tokUse.SpentRaw+tokUse.ReservedRaw+amountRaw > tc.MaxDailyRaw {
						s.mu.Unlock()
						return WalletReview{}, fmt.Errorf("%w: DeFi token amount exceeds daily cap for %s", ErrPolicyDenied, mintAddr)
					}
				} else if !w.Policy.AllowAnySwapToken {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: DeFi token mint %s is not allowlisted in wallet token caps", ErrPolicyDenied, mintAddr)
				}
				if w.Policy.SOLCap.MaxPerTxRaw < estFeeLamports ||
					w.DailySpentLamports+w.DailyReservedLamports+estFeeLamports > w.Policy.SOLCap.MaxDailyRaw {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: fee lamports exceed remaining SOL cap", ErrPolicyDenied)
				}
			}
		} else {
			if w.Policy.SOLCap.MaxPerTxRaw < estFeeLamports ||
				w.DailySpentLamports+w.DailyReservedLamports+estFeeLamports > w.Policy.SOLCap.MaxDailyRaw {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: fee lamports exceed remaining SOL cap", ErrPolicyDenied)
			}
		}
		if isSolanaDeFiOutgoingOp(op) {
			estimatedUSD = max(estimatedUSD, stableMintValuationUSD(mintAddr, amountRaw))
			if mintAddr == onchain.SOL {
				estimatedUSD = max(estimatedUSD, effectiveSOLValuationUSD(solPriceUSD, amountRaw, 0))
			}
		}
		if isSolanaDeFiOutgoingOp(op) && (w.Policy.MaxDailyUSD > 0 || w.Policy.MaxWeeklyUSD > 0 || w.Policy.DailyLossCapUSD > 0) && estimatedUSD <= 0 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: outgoing DeFi action requires non-zero USD valuation when USD caps are configured", ErrPolicyDenied)
		}
		if w.Policy.MaxDailyUSD > 0 && estimatedUSD > 0 {
			var usdSpent, usdReserved uint64
			usdCluster := firstStr(strings.TrimSpace(w.RPC.Cluster), "mainnet-beta")
			_ = s.db.QueryRowContext(ctx, `SELECT spent_raw, reserved_raw FROM daily_asset_usage WHERE wallet_id = ? AND cluster = ? AND asset_key = 'usd:daily' AND day_utc = ?`, w.ID, usdCluster, w.DayUTC).Scan(&usdSpent, &usdReserved)
			usedUSD := float64(usdSpent+usdReserved) / 1_000_000.0
			if usedUSD+estimatedUSD > w.Policy.MaxDailyUSD {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: DeFi action ($%.2f + $%.2f used today) exceeds max daily USD cap ($%.2f)", ErrPolicyDenied, estimatedUSD, usedUSD, w.Policy.MaxDailyUSD)
			}
		}

	default:
		if !isMiningOperation(op) {
			break
		}
		md, mErr := s.validateMiningPrepareLocked(ctx, w, op, req, solPriceUSD)
		if mErr != nil {
			s.mu.Unlock()
			return WalletReview{}, mErr
		}
		miningDetails = md
		destAddr = md.DestAddr
		symbol = md.Symbol
		amountRaw = md.AmountLamports
		amountHuman = md.HumanAmount
		estimatedUSD = md.EstimatedUSD
		estFeeLamports = md.EstFeeLamports
		programs = md.Programs
	}

	rpcCreds, err := s.unsealRPCLocked(ctx, w.ID)
	s.mu.Unlock()
	if err != nil {
		return WalletReview{}, err
	}

	_, feePayerPK, err := ValidateSolanaPublicAddress(w.PublicKey)
	if err != nil {
		return WalletReview{}, err
	}

	ctx, _ = withRPCRuntime(ctx, s.rpcRT)

	needMinReserve := w.Policy.MinReserveLamports > 0 && (op == "solana.nativeTransfer" || op == "solana.batchNativeTransfer" || (op == "jupiter.swap" && mintAddr == onchain.SOL) || ((op == "jupiter.triggerV1" || op == "jupiter.recurringV1") && mintAddr == onchain.SOL && amountRaw > 0) || (isSolanaDeFiOutgoingOp(op) && mintAddr == onchain.SOL) || op == MiningOpCommit || (op == MiningOpSession && amountRaw > 0))
	needPriorityFee := !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil)
	needBlockhash := op == "solana.nativeTransfer" ||
		op == "solana.batchNativeTransfer" ||
		op == "solana.splTransferChecked" ||
		op == "solana.closeTokenAccount" ||
		op == "solana.batchCloseTokenAccount" ||
		op == "solana.burnAndCloseTokenAccount" ||
		op == "jupiter.swap" ||
		isMiningOperation(op) ||
		((op == DeFiOpDeposit || op == DeFiOpWithdraw || op == DeFiOpClaim || op == DeFiOpStake || op == DeFiOpSupply) &&
			(strings.TrimSpace(req.RawUnsignedTxBase64) == "" || (!extHasCoSigs && !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil))))

	var altVerifyList []onchain.AddressLookupTable
	var extALTVerifyRefs []onchain.AddressLookupTableRef
	if !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil) {
		switch op {
		case "jupiter.triggerV1", "jupiter.recurringV1", DeFiOpDeposit, DeFiOpWithdraw, DeFiOpClaim, DeFiOpStake, DeFiOpSupply:
			if op == "jupiter.triggerV1" || op == "jupiter.recurringV1" || strings.TrimSpace(req.RawUnsignedTxBase64) != "" {
				if len(extALTRefs) > 0 {
					extALTVerifyRefs = extALTRefs
				} else if len(extALTKeys) > 0 {
					altVerifyList = make([]onchain.AddressLookupTable, 0, len(extALTKeys))
					for _, k := range extALTKeys {
						altVerifyList = append(altVerifyList, onchain.AddressLookupTable{AccountKey: k})
					}
				}
			}
		case "jupiter.swap":
			if len(req.JupiterQuote.AddressLookupTables) > 0 {
				altVerifyList = req.JupiterQuote.AddressLookupTables
			}
		default:
			if isMiningOperation(op) && len(miningDetails.AddressLookupTables) > 0 {
				altVerifyList = miningDetails.AddressLookupTables
			}
		}
	}

	var (
		minReserveErr        error
		minReserveChecked    bool
		minReserveCurBal     uint64
		priorityFeeMicro     uint64
		bhBytes              [32]byte
		lastValidBlockHeight uint64
		bhErr                error
		altErr               error
		freezeAuthErr        error
		oracleVerifyErr      error
		preWG                sync.WaitGroup
	)

	if needMinReserve {
		minReserveChecked = true
		preWG.Add(1)
		go func() {
			defer preWG.Done()
			if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
				minReserveCurBal = 2_500_000_000
				return
			}
			var balOut struct {
				Value uint64 `json:"value"`
			}
			_, bErr := rpcJSONCall(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, "getBalance", []any{w.PublicKey}, &balOut)
			if bErr != nil && !isRateLimitError(bErr) && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
				if _, fbErr := rpcJSONCall(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, "getBalance", []any{w.PublicKey}, &balOut); fbErr == nil {
					bErr = nil
				}
			}
			if bErr != nil {
				minReserveErr = fmt.Errorf("%w: cannot verify minimum SOL reserve floor (balance RPC failed: %s)", ErrPolicyDenied, scrubRPCSecrets(bErr.Error()))
				return
			}
			minReserveCurBal = balOut.Value
		}()
	}

	if needPriorityFee {
		var feeAccts []string
		capMicro := uint64(maxPriorityFeeMicroLamport)
		if isMiningOperation(op) && miningDetails.ProgramID != "" && miningDetails.LedgerID != "" {
			if rtAddr, rErr := onchain.WENMiningRuntimePDA(miningDetails.ProgramID, miningDetails.LedgerID); rErr == nil && rtAddr != "" {
				feeAccts = append(feeAccts, rtAddr)
			}
		} else if op == "jupiter.swap" {
			feeAccts = append(feeAccts, onchain.Jupiter)
			capMicro = maxSwapPriorityFeeMicroLamport
		}
		preWG.Add(1)
		go func() {
			defer preWG.Done()
			fee, fErr := estimatePriorityFeeRPCWithCap(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, capMicro, feeAccts...)
			if fErr != nil && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
				if fbFee, fbErr := estimatePriorityFeeRPCWithCap(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, capMicro, feeAccts...); fbErr == nil {
					fee = fbFee
				}
			}
			priorityFeeMicro = fee
		}()
	}

	if needBlockhash {
		preWG.Add(1)
		go func() {
			defer preWG.Done()
			bhBytes, lastValidBlockHeight, bhErr = s.fetchBlockhashOrFixture(ctx, w.ID, rpcCreds.PrimaryURL, rpcCreds.FallbackURL)
		}()
	}

	if len(extALTVerifyRefs) > 0 {
		preWG.Add(1)
		go func() {
			defer preWG.Done()
			vErr := verifyExternalALTRefsRPC(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, extALTVerifyRefs, w.PublicKey)
			if vErr != nil && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
				vErr = verifyExternalALTRefsRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, extALTVerifyRefs, w.PublicKey)
			}
			if vErr != nil {
				altErr = fmt.Errorf("%w: %v", ErrPolicyDenied, vErr)
			}
		}()
	} else if len(altVerifyList) > 0 {
		preWG.Add(1)
		go func() {
			defer preWG.Done()
			vErr := verifyAddressLookupTablesRPC(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, altVerifyList)
			if vErr != nil && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
				vErr = verifyAddressLookupTablesRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, altVerifyList)
			}
			if vErr != nil {
				altErr = fmt.Errorf("%w: %v", ErrPolicyDenied, vErr)
			}
		}()
	}

	if op == "jupiter.swap" && w.Policy.BlockFreezeAuthority && outputMintAddr != "" && outputMintAddr != onchain.SOL && !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil) {
		preWG.Add(1)
		go func() {
			defer preWG.Done()
			hasFreeze, fErr := verifyMintNoFreezeAuthorityRPC(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, outputMintAddr)
			if fErr != nil && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
				hasFreeze, fErr = verifyMintNoFreezeAuthorityRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, outputMintAddr)
			}
			if fErr != nil {
				freezeAuthErr = fmt.Errorf("%w: cannot verify output token freeze authority on-chain: %s", ErrPolicyDenied, scrubRPCSecrets(fErr.Error()))
				return
			}
			if hasFreeze {
				freezeAuthErr = fmt.Errorf("%w: output token %s has active on-chain freeze authority (blocked by wallet policy)", ErrPolicyDenied, outputMintAddr)
			}
		}()
	}

	if op == MiningOpSubmitPriceWindow {
		preWG.Add(1)
		go func() {
			defer preWG.Done()
			progRaw, pErr := onchain.Key(miningDetails.ProgramID)
			ledgerRaw, lErr := onchain.Key(miningDetails.LedgerID)
			if pErr != nil || lErr != nil {
				oracleVerifyErr = fmt.Errorf("%w: invalid program or ledger ID for oracle verification", ErrPolicyDenied)
				return
			}
			var progK, ledgerK [32]byte
			copy(progK[:], progRaw)
			copy(ledgerK[:], ledgerRaw)

			var rtRecorders [3][32]byte
			if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
				if len(miningDetails.RuntimeRecorders) != 3 {
					oracleVerifyErr = fmt.Errorf("%w: fixture oracle verification requires 3 runtimeRecorders", ErrPolicyDenied)
					return
				}
				for i, rk := range miningDetails.RuntimeRecorders {
					rkRaw, kErr := onchain.Key(strings.TrimSpace(rk))
					if kErr != nil {
						oracleVerifyErr = fmt.Errorf("%w: invalid fixture runtimeRecorders[%d]", ErrPolicyDenied, i)
						return
					}
					copy(rtRecorders[i][:], rkRaw)
				}
			} else {
				rtAddr, rErr := onchain.WENMiningRuntimePDA(miningDetails.ProgramID, miningDetails.LedgerID)
				if rErr != nil {
					oracleVerifyErr = fmt.Errorf("%w: derive runtime PDA failed: %v", ErrPolicyDenied, rErr)
					return
				}
				var rtOut struct {
					Value *struct {
						Owner string   `json:"owner"`
						Data  []string `json:"data"`
					} `json:"value"`
				}
				_, rpcErr := rpcJSONCall(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, "getAccountInfo", []any{
					rtAddr, map[string]any{"encoding": "base64", "commitment": "confirmed"},
				}, &rtOut)
				if rpcErr != nil && !isRateLimitError(rpcErr) && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
					if _, fbErr := rpcJSONCall(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, "getAccountInfo", []any{
						rtAddr, map[string]any{"encoding": "base64", "commitment": "confirmed"},
					}, &rtOut); fbErr == nil {
						rpcErr = nil
					}
				}
				if rpcErr != nil || rtOut.Value == nil || rtOut.Value.Owner != miningDetails.ProgramID || len(rtOut.Value.Data) < 1 {
					oracleVerifyErr = fmt.Errorf("%w: cannot load on-chain Runtime recorders for oracle verification", ErrPolicyDenied)
					return
				}
				rtBytes, dErr := base64.StdEncoding.DecodeString(rtOut.Value.Data[0])
				if dErr != nil {
					oracleVerifyErr = fmt.Errorf("%w: invalid Runtime account base64", ErrPolicyDenied)
					return
				}
				rtState, decErr := onchain.DecodeWENMiningRuntime(rtBytes)
				if decErr != nil {
					oracleVerifyErr = fmt.Errorf("%w: decode Runtime failed: %v", ErrPolicyDenied, decErr)
					return
				}
				for i := 0; i < 3; i++ {
					rkRaw, kErr := onchain.Key(strings.TrimSpace(rtState.Recorders[i]))
					if kErr != nil {
						oracleVerifyErr = fmt.Errorf("%w: invalid on-chain Runtime.Recorders[%d]", ErrPolicyDenied, i)
						return
					}
					copy(rtRecorders[i][:], rkRaw)
				}
			}

			verified := make([]onchain.WENMiningVerifiedOracleReport, 0, len(miningDetails.OracleReports))
			seenRec := make(map[uint8]bool, 3)
			var phase uint8
			for i, p := range miningDetails.OracleReports {
				v, vErr := onchain.VerifyWENMiningWindowReport(progK, ledgerK, rtRecorders, p)
				if vErr != nil {
					oracleVerifyErr = fmt.Errorf("%w: oracle report[%d] verification failed: %v", ErrPolicyDenied, i, vErr)
					return
				}
				if miningDetails.RoundSlot > 0 && v.Report.Slot != miningDetails.RoundSlot {
					oracleVerifyErr = fmt.Errorf("%w: oracle report[%d] slot %d != roundSlot %d", ErrPolicyDenied, i, v.Report.Slot, miningDetails.RoundSlot)
					return
				}
				if i == 0 {
					phase = v.Report.Phase
				} else if v.Report.Phase != phase {
					oracleVerifyErr = fmt.Errorf("%w: oracle report[%d] phase mismatch", ErrPolicyDenied, i)
					return
				}
				if seenRec[v.Report.Recorder] {
					oracleVerifyErr = fmt.Errorf("%w: duplicate oracle recorder index %d", ErrPolicyDenied, v.Report.Recorder)
					return
				}
				seenRec[v.Report.Recorder] = true
				verified = append(verified, v)
			}
			miningDetails.VerifiedOracleReports = verified
		}()
	}

	preWG.Wait()
	if priorityFeeMicro > 0 {
		// Conservative CU budget of 200k CU to include priority fee in reserve/estimate checks.
		prioFeeLamports := (200_000 * priorityFeeMicro) / 1_000_000
		if estFeeLamports <= math.MaxUint64-prioFeeLamports {
			estFeeLamports += prioFeeLamports
		}
	}
	if minReserveChecked && minReserveErr == nil {
		solDebit := amountRaw + estFeeLamports
		if solDebit > minReserveCurBal || minReserveCurBal-solDebit < w.Policy.MinReserveLamports {
			minReserveErr = fmt.Errorf("%w: transaction would breach minimum SOL reserve floor (%s SOL)", ErrPolicyDenied, FormatLamportsToSOL(w.Policy.MinReserveLamports))
		}
	}
	if minReserveErr != nil {
		return WalletReview{}, minReserveErr
	}
	if oracleVerifyErr != nil {
		return WalletReview{}, oracleVerifyErr
	}
	if altErr != nil {
		return WalletReview{}, altErr
	}
	if freezeAuthErr != nil {
		return WalletReview{}, freezeAuthErr
	}
	if bhErr != nil {
		return WalletReview{}, bhErr
	}

	var msgBytes []byte
	switch op {
	case "solana.nativeTransfer":
		msgBytes, err = onchain.BuildSolanaTransferMessage(feePayerPK, destPK, bhBytes, amountRaw, 50_000, priorityFeeMicro)
	case "solana.batchNativeTransfer":
		msgBytes, err = onchain.BuildBatchSolanaTransferMessage(feePayerPK, bhBytes, batchTransferLegs, 0, priorityFeeMicro)
	case "solana.splTransferChecked":
		msgBytes, err = onchain.BuildSPLTransferMessageForProgram(feePayerPK, destPK, mintPK, bhBytes, req.TokenProgram, amountRaw, decimals, req.CreateDestATA, 100_000, priorityFeeMicro)
	case "solana.closeTokenAccount":
		msgBytes, err = onchain.BuildCloseTokenAccountMessage(feePayerPK, destPK, mintPK, bhBytes, req.TokenProgram, 40_000, priorityFeeMicro)
	case "solana.batchCloseTokenAccount":
		msgBytes, err = onchain.BuildBatchCloseTokenAccountMessage(feePayerPK, destPK, bhBytes, batchCloseLegs, 0, priorityFeeMicro)
	case "solana.burnAndCloseTokenAccount":
		msgBytes, err = onchain.BuildBatchBurnAndCloseTokenAccountMessage(feePayerPK, destPK, bhBytes, batchBurnLegs, 0, priorityFeeMicro)
	case "jupiter.triggerV1", "jupiter.recurringV1":
		msgBytes = extMsgBytes
	case DeFiOpDeposit, DeFiOpWithdraw, DeFiOpClaim, DeFiOpStake, DeFiOpSupply:
		if strings.TrimSpace(req.RawUnsignedTxBase64) != "" {
			msgBytes = extMsgBytes
			if !extHasCoSigs && !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil) {
				if updatedMsg, repErr := ReplaceSolanaMessageBlockhash(msgBytes, bhBytes); repErr == nil {
					msgBytes = updatedMsg
				}
			}
		} else {
			msgBytes, err = onchain.BuildSolanaDeFiRehearsalMessage(feePayerPK, bhBytes, destAddr, op, firstStr(strings.TrimSpace(req.DeFiPoolID), destAddr), amountHuman, 80_000, priorityFeeMicro)
		}
	case "jupiter.swap":
		q := *req.JupiterQuote
		q.Owner = w.PublicKey
		q.Blockhash = Base58Encode(bhBytes[:])
		if q.ComputeUnits == 0 {
			q.ComputeUnits = 300_000
		}
		if priorityFeeMicro > 0 && q.PriorityFeeMicroLamports == 0 && q.MaxFeeLamports > 5000 {
			maxMicro := (q.MaxFeeLamports - 5000) * 1_000_000 / uint64(q.ComputeUnits)
			feeMicro := priorityFeeMicro
			if feeMicro > maxMicro {
				feeMicro = maxMicro
			}
			q.PriorityFeeMicroLamports = feeMicro
		}
		msgBytes, err = onchain.Message(q)
	default:
		if isMiningOperation(op) {
			msgBytes, err = buildMiningReviewMessage(feePayerPK, bhBytes, priorityFeeMicro, op, miningDetails)
		}
	}
	if err != nil {
		return WalletReview{}, err
	}
	unsignedPkt := BuildPacketPreservingCoSigs(msgBytes, req.RawUnsignedTxBase64)
	nowMs := s.now().UTC().UnixMilli()
	simOK := true
	simErr := ""
	simSkipped := isFreshFastSwapQuote(op, req.FastSwap, req.QuoteFetchedAtMs, nowMs)
	if !simSkipped && !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil) {
		if isMiningOperation(op) {
			simOK, simErr = simulateMiningReview(ctx, s.cfg.RPCTransport, rpcCreds, unsignedPkt)
		} else {
			simOK, simErr = simulateRPCMessage(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, unsignedPkt)
			if !simOK && strings.Contains(simErr, "RPC ") && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
				if fbOK, fbErr := simulateRPCMessage(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, unsignedPkt); fbOK || !strings.Contains(fbErr, "RPC ") {
					simOK, simErr = fbOK, fbErr
				}
			}
		}
	}
	digestBytes := sha256.Sum256(msgBytes)
	revID, err := randomHexID("rev", 8)
	if err != nil {
		return WalletReview{}, err
	}
	nowSec := s.now().UTC().Unix()
	blockhashStr := ""
	if lastValidBlockHeight > 0 {
		blockhashStr = Base58Encode(bhBytes[:])
	}
	review := WalletReview{
		GenesisHash:          w.RPC.GenesisHash,
		ID:                   revID,
		WalletID:             w.ID,
		Role:                 w.Role,
		Custody:              w.Custody,
		Operation:            op,
		Programs:             programs,
		Destination:          destAddr,
		Mint:                 mintAddr,
		OutputMint:           outputMintAddr,
		Symbol:               symbol,
		AmountRaw:            amountRaw,
		AmountHuman:          amountHuman,
		QuotedOutRaw:         quotedOutRaw,
		MinOutRaw:            minOutRaw,
		SlippageBps:          slippageBps,
		EstimatedUSD:         estimatedUSD,
		EstimatedFeeLamports: estFeeLamports,
		PolicyVersion:        w.Policy.Version,
		PolicyHash:           w.Policy.PolicyHash,
		ConnectionsHash:      ComputeConnectionsHash(w.Connections),
		TxDigest:             hex.EncodeToString(digestBytes[:]),
		UnsignedTxBase64:     base64.StdEncoding.EncodeToString(unsignedPkt),
		UnsignedMsgBase64:    base64.StdEncoding.EncodeToString(msgBytes),
		SimulationOK:         simOK,
		SimulationError:      simErr,
		SimulationSkipped:    simSkipped,
		FastSwap:             simSkipped,
		QuoteFetchedAtMs:     req.QuoteFetchedAtMs,
		CreatedAtMs:          nowMs,
		SimPreview:           buildReviewSimPreview(op, symbol, mintAddr, outputMintAddr, amountHuman, quotedOutRaw, minOutRaw, decimals, req.OutputDecimals, estimatedUSD, estFeeLamports, programs, simOK, simErr, req.OutputFreezeAuthority, usedBridgeDest, req.JupiterQuote),
		IsBotOrAuto:          req.IsBotOrAuto,
		IsExternalTransfer:   isExternalTransfer,
		ExceedsAutoCap:       exceedsAutoCap,
		PanicEvacuate:        panicToVaultOK,
		AllowBridgeDeposit:   usedBridgeDest || req.AllowBridgeDeposit,
		HasExternalRawTx:     strings.TrimSpace(req.RawUnsignedTxBase64) != "",
		HasCoSignerSigs:      extHasCoSigs,
		MevProtectMode:       strings.ToLower(strings.TrimSpace(req.MevProtectMode)),
		AgentID:              reqAgentID,
		SkillGrantID:         strings.TrimSpace(req.SkillGrantID),
		Venue:                reqVenue,
		MiningCluster:        miningDetails.Cluster,
		MiningRoundSlot:      miningDetails.RoundSlot,
		Blockhash:            blockhashStr,
		LastValidBlockHeight: lastValidBlockHeight,
		ExpiresAt:            nowSec + 90,
		Status:               ReviewStatusPrepared,
		CreatedAt:            nowSec,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletReview{}, errors.New("custody store closed")
	}
	// Simulation released the lock. Never publish a review for a stale wallet.
	current, err := s.getWalletLocked(ctx, w.ID)
	if err != nil {
		return WalletReview{}, err
	}
	if !review.matchesWallet(current) {
		return WalletReview{}, ErrPolicyConflict
	}
	rawRev, _ := json.Marshal(review)
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO reviews (id, wallet_id, status, payload_json, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		review.ID, review.WalletID, review.Status, string(rawRev), review.ExpiresAt, review.CreatedAt,
	); err != nil {
		return WalletReview{}, err
	}
	bridgeNote := ""
	if review.AllowBridgeDeposit {
		bridgeNote = " [bridge-deposit]"
	}
	if err := s.appendAuditLocked(ctx, w.ID, "review_prepared", "system", fmt.Sprintf("Prepared %s %s %s -> %s%s (simOK=%t)", review.ID, review.AmountHuman, review.Symbol, review.Destination, bridgeNote, review.SimulationOK), w.Policy.PolicyHash); err != nil {
		return WalletReview{}, err
	}
	return review, nil
}

var devnetWENSATProtectedMint = func() string {
	m, _ := onchain.WENMiningMintPDA(onchain.WENMiningDevnetProgramID, onchain.WENMiningDevnetLedgerID)
	return m
}()

func stableMintValuationUSD(mint string, amountRaw uint64) float64 {
	switch strings.TrimSpace(mint) {
	case onchain.USDC, onchain.USDT:
		return float64(amountRaw) / 1_000_000.0
	default:
		return 0
	}
}

// isProtectedBurnMint returns true if mint is a high-value/core/protocol/allowlisted asset that
// must NEVER be destroyed by rent-reclaim burnAndCloseTokenAccount.
func isProtectedBurnMint(mint string, w WalletPublic, vm *onchain.WENMiningVerifiedManifest) bool {
	m := strings.TrimSpace(mint)
	if m == "" {
		return true
	}
	switch m {
	case onchain.SOL,
		onchain.USDC,
		onchain.USDT,
		onchain.JitoSOLMainnetMint,
		onchain.MarinadeMSOLMainnetMint,
		onchain.FcodStakingDevnetMint,
		onchain.WENMiningMainnetBTCMint,
		onchain.WENMiningDevnetBTCMint,
		onchain.WENMiningDevnetQABTCMint,
		onchain.WENMiningDevnetQAMint:
		return true
	}
	if devnetWENSATProtectedMint != "" && m == devnetWENSATProtectedMint {
		return true
	}
	if _, capped := findTokenCap(w.Policy.TokenCaps, m); capped {
		return true
	}
	if vm != nil {
		for _, cl := range vm.Payload.Clusters {
			if strings.TrimSpace(cl.BTCMint) == m {
				return true
			}
			if cl.FcodStaking != nil && strings.TrimSpace(cl.FcodStaking.Mint) == m {
				return true
			}
			if cl.ProgramID != "" && cl.LedgerID != "" {
				if satMint, err := onchain.WENMiningMintPDA(cl.ProgramID, cl.LedgerID); err == nil && satMint == m {
					return true
				}
			}
		}
	}
	return false
}
