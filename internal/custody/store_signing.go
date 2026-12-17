package custody

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

// ExecuteNativeReview signs an immutable review inside the signer after atomically reserving
// daily cap in SQLite, then broadcasts once and records durable state.
func (s *Service) ExecuteNativeReview(ctx context.Context, walletID, reviewID, actor string) (LedgerEntry, error) {
	return s.executePreparedReview(ctx, walletID, reviewID, "", firstStr(actor, "owner"))
}

// SignOwnershipProof signs ONLY the strictly domain-separated Fased Cloud tier-claim message
// ("fased-ownership-v1\naction:claim_tier\n...") using the wallet's sealed Ed25519 key inside
// fased-signer. Arbitrary messages and Solana transaction wire formats are never accepted.
func (s *Service) SignOwnershipProof(ctx context.Context, walletID, tier, nonce, issuer string) (OwnershipProof, error) {
	cleanTier := strings.ToLower(strings.TrimSpace(tier))
	if cleanTier != "wensat_staker" && cleanTier != "pro" {
		return OwnershipProof{}, fmt.Errorf("%w: ownership proof tier must be wensat_staker or pro", ErrPolicyDenied)
	}
	cleanIssuer := strings.ToLower(strings.TrimSpace(issuer))
	if cleanIssuer == "" {
		cleanIssuer = "api.fased.ai"
	}
	if len(cleanIssuer) > 128 || strings.ContainsAny(cleanIssuer, " \t\r\n/\\") {
		return OwnershipProof{}, fmt.Errorf("%w: invalid ownership proof issuer", ErrPolicyDenied)
	}
	cleanNonce := strings.TrimSpace(nonce)
	if cleanNonce == "" {
		var rnd [16]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return OwnershipProof{}, err
		}
		cleanNonce = hex.EncodeToString(rnd[:])
	}
	if len(cleanNonce) < 12 || len(cleanNonce) > 64 {
		return OwnershipProof{}, fmt.Errorf("%w: ownership proof nonce must be 12..64 safe chars", ErrPolicyDenied)
	}
	for _, r := range cleanNonce {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return OwnershipProof{}, fmt.Errorf("%w: ownership proof nonce contains invalid characters", ErrPolicyDenied)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return OwnershipProof{}, errors.New("custody store closed")
	}
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return OwnershipProof{}, err
	}
	if w.Custody != CustodyNativeSigner || w.Role == RoleWatch {
		return OwnershipProof{}, fmt.Errorf("%w: ownership proof requires a native signer wallet", ErrRoleDenied)
	}
	if w.Policy.Archived {
		return OwnershipProof{}, fmt.Errorf("%w: wallet is archived", ErrPolicyDenied)
	}
	if w.Policy.Frozen {
		return OwnershipProof{}, fmt.Errorf("%w: wallet is frozen", ErrPolicyDenied)
	}
	if gFrozen, gReason := s.isGlobalFrozenLocked(ctx); gFrozen {
		return OwnershipProof{}, fmt.Errorf("%w: global emergency freeze active: %s", ErrPolicyDenied, firstStr(gReason, "owner freeze"))
	}

	var kn, kc []byte
	if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM wallet_keys WHERE wallet_id = ?`, w.ID).Scan(&kn, &kc); err != nil {
		return OwnershipProof{}, err
	}
	seed, oErr := s.openBytes("custody-key:"+w.ID+":"+w.PublicKey, kn, kc)
	if oErr != nil {
		return OwnershipProof{}, oErr
	}
	nowUnix := s.now().UTC().Unix()
	canonical := fmt.Sprintf(
		"fased-ownership-v1\naction:claim_tier\ntier:%s\nwallet:%s\nnonce:%s\nissuedAt:%d\nissuer:%s",
		cleanTier,
		w.PublicKey,
		cleanNonce,
		nowUnix,
		cleanIssuer,
	)
	priv := ed25519.NewKeyFromSeed(seed)
	clear(seed)
	sig := ed25519.Sign(priv, []byte(canonical))
	clear(priv)

	_ = s.appendAuditLocked(ctx, w.ID, "wallet.ownership_proof", "owner", fmt.Sprintf("Signed domain-separated ownership proof for %s (%s)", cleanTier, cleanIssuer), w.Policy.PolicyHash)
	return OwnershipProof{
		WalletID:     w.ID,
		WalletPubkey: w.PublicKey,
		Tier:         cleanTier,
		Nonce:        cleanNonce,
		IssuedAt:     nowUnix,
		Issuer:       cleanIssuer,
		Message:      canonical,
		SignatureHex: hex.EncodeToString(sig),
	}, nil
}

// SubmitHardwareSignedReview verifies a hardware/Wallet-Standard signed transaction matches
// the prepared message byte-for-byte, reserves daily allowance atomically, and broadcasts once.
func (s *Service) SubmitHardwareSignedReview(ctx context.Context, walletID, reviewID, signedTxBase64, actor string) (LedgerEntry, error) {
	if strings.TrimSpace(signedTxBase64) == "" {
		return LedgerEntry{}, errors.New("signedTxBase64 required")
	}
	return s.executePreparedReview(ctx, walletID, reviewID, signedTxBase64, firstStr(actor, "hardware-device"))
}

// Prepared reviews are short-lived. A legacy review without a verified
// network or a connection binding must be prepared again after an update.
func (rev WalletReview) matchesWallet(w WalletPublic) bool {
	return rev.WalletID == w.ID && rev.Role == w.Role && rev.Custody == w.Custody &&
		w.RPC.Configured && rev.GenesisHash != "" && rev.GenesisHash == w.RPC.GenesisHash &&
		rev.PolicyHash != "" && rev.PolicyHash == w.Policy.PolicyHash &&
		rev.ConnectionsHash == ComputeConnectionsHash(w.Connections)
}

func (s *Service) recheckReviewAndWalletLocked(ctx context.Context, walletID, reviewID, policyHash, connectionsHash string, allowGlobalFreeze bool) (int64, error) {
	if s.closed || s.db == nil {
		return 0, errors.New("custody store closed")
	}
	if !allowGlobalFreeze {
		if frozen, reason := s.isGlobalFrozenLocked(ctx); frozen {
			return 0, fmt.Errorf("%w: global emergency freeze active: %s", ErrPolicyDenied, firstStr(reason, "owner freeze"))
		}
	}
	if s.hasUnresolvedBroadcastLocked(ctx, walletID) {
		return 0, ErrAmbiguousState
	}
	var curRevRaw string
	if qErr := s.db.QueryRowContext(ctx, `SELECT payload_json FROM reviews WHERE id = ? AND wallet_id = ?`, reviewID, walletID).Scan(&curRevRaw); qErr != nil {
		return 0, ErrReviewNotFound
	}
	var curRev WalletReview
	if uErr := json.Unmarshal([]byte(curRevRaw), &curRev); uErr != nil || curRev.Status != ReviewStatusPrepared {
		return 0, fmt.Errorf("review %s is %s, not prepared", reviewID, curRev.Status)
	}
	nowSec := s.now().UTC().Unix()
	if curRev.ExpiresAt > 0 && nowSec > curRev.ExpiresAt {
		return 0, fmt.Errorf("%w: review expired; re-prepare a fresh transaction", ErrPolicyDenied)
	}
	curW, wErr := s.getWalletLocked(ctx, walletID)
	if wErr != nil || curRev.PolicyHash != policyHash || curRev.ConnectionsHash != connectionsHash || !curRev.matchesWallet(curW) {
		return 0, fmt.Errorf("%w: wallet state changed during signing preparation", ErrPolicyConflict)
	}
	if lcErr := s.checkWalletLifecycleExecutionLocked(ctx, curW, curRev.Operation, curRev.Destination); lcErr != nil {
		return 0, lcErr
	}
	if curW.Policy.ExpiresAt > 0 && nowSec > curW.Policy.ExpiresAt {
		return 0, fmt.Errorf("%w: wallet policy window expired; re-enable authorization in Wallets", ErrPolicyDenied)
	}
	return nowSec, nil
}

func (s *Service) executePreparedReview(ctx context.Context, walletID, reviewID, hardwareSignedB64, actor string) (LedgerEntry, error) {
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return LedgerEntry{}, errors.New("custody store closed")
	}
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	if w.Policy.Archived {
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: wallet is archived", ErrPolicyDenied)
	}
	if s.hasUnresolvedBroadcastLocked(ctx, w.ID) {
		s.mu.Unlock()
		return LedgerEntry{}, ErrAmbiguousState
	}

	var revRaw string
	if err := s.db.QueryRowContext(ctx, `SELECT payload_json FROM reviews WHERE id = ? AND wallet_id = ?`, strings.TrimSpace(reviewID), w.ID).Scan(&revRaw); errors.Is(err, sql.ErrNoRows) {
		s.mu.Unlock()
		return LedgerEntry{}, ErrReviewNotFound
	} else if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	var review WalletReview
	if err := json.Unmarshal([]byte(revRaw), &review); err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	if lcErr := s.checkWalletLifecycleExecutionLocked(ctx, w, review.Operation, review.Destination); lcErr != nil {
		s.mu.Unlock()
		return LedgerEntry{}, lcErr
	}
	panicToVaultOK := false
	if review.PanicEvacuate && !review.IsBotOrAuto && w.Role != RoleVault && (review.Operation == "solana.nativeTransfer" || review.Operation == "solana.splTransferChecked") {
		if _, isVault := s.isOwnedWalletAddressLocked(ctx, review.Destination); isVault {
			panicToVaultOK = true
		}
	}
	if gFrozen, gReason := s.isGlobalFrozenLocked(ctx); gFrozen && !panicToVaultOK {
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: global emergency freeze active: %s", ErrPolicyDenied, firstStr(gReason, "owner freeze"))
	}
	if (review.Operation == MiningOpUnstake || review.Operation == MiningOpFcodDeposit || review.Operation == MiningOpFcodRedeem) && strings.TrimSpace(actor) != "owner" {
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: %s requires manual owner authorization", ErrRoleDenied, review.Operation)
	}
	if review.Status != ReviewStatusPrepared {
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("review %s is %s, not prepared", review.ID, review.Status)
	}
	nowSec := s.now().UTC().Unix()
	if w.Policy.ExpiresAt > 0 && nowSec > w.Policy.ExpiresAt {
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: wallet policy expired", ErrPolicyDenied)
	}
	if review.ExpiresAt <= nowSec {
		s.mu.Unlock()
		return LedgerEntry{}, errors.New("review expired; prepare a new transaction")
	}
	if !review.matchesWallet(w) {
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: wallet network, policy or permissions changed, prepare a new review", ErrPolicyConflict)
	}
	if !review.SimulationOK {
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: simulation failed: %s", ErrPolicyDenied, firstStr(review.SimulationError, "unknown error"))
	}
	if s.mainnetCustodyBlocked(w, review.Operation) {
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: mainnet non-WEN custody signing is locked inside fased-signer (start with --allow-mainnet-custody to unlock)", ErrPolicyDenied)
	}
	if isMiningOperation(review.Operation) && review.MiningCluster == "mainnet-beta" {
		mPol := NormalizeMiningPolicy(w.Policy.Mining)
		vm, vmErr := s.getVerifiedMiningManifestLocked(ctx)
		if vmErr != nil || vm == nil || !vm.Compatible || mPol == nil || !mPol.AllowMainnet {
			s.mu.Unlock()
			return LedgerEntry{}, fmt.Errorf("%w: Mainnet WEN mining execution requires verified compatible manifest and AllowMainnet policy", ErrPolicyDenied)
		}
		cl, ok := vm.Payload.Clusters["mainnet-beta"]
		if !ok || cl.Status != "active" || mPol.ProgramID != cl.ProgramID || mPol.LedgerID != cl.LedgerID {
			s.mu.Unlock()
			return LedgerEntry{}, fmt.Errorf("%w: Mainnet WEN mining execution rejected by manifest gate", ErrPolicyDenied)
		}
		rpcCredsCheck, rErr := s.unsealRPCLocked(ctx, w.ID)
		if rErr != nil {
			s.mu.Unlock()
			return LedgerEntry{}, rErr
		}
		nowSec := s.now().UTC().Unix()
		cachedFresh := s.isBPFVerifiedFresh(rpcCredsCheck.PrimaryURL, mPol, cl, nowSec)
		if !cachedFresh {
			s.mu.Unlock()
			if bErr := s.ensureMiningProgramVerified(ctx, rpcCredsCheck.PrimaryURL, mPol, cl); bErr != nil {
				return LedgerEntry{}, fmt.Errorf("%w: live Mainnet BPF verification failed: %v", ErrPolicyDenied, bErr)
			}
			s.mu.Lock()
			var reErr error
			nowSec, reErr = s.recheckReviewAndWalletLocked(ctx, w.ID, review.ID, review.PolicyHash, review.ConnectionsHash, panicToVaultOK)
			if reErr != nil {
				s.mu.Unlock()
				return LedgerEntry{}, reErr
			}
		}
	}

	msgBytes, err := base64.StdEncoding.DecodeString(review.UnsignedMsgBase64)
	if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, errors.New("corrupt prepared message bytes")
	}
	// Interactive owner step-up reviews (password/passkey) can sit pending for 20-80s while
	// the user reviews details. Refresh ONLY the 32-byte recentBlockhash right before native
	// signing when the prepared review is >=10s old so Solana never rejects with BlockhashNotFound.
	// Never mutate blockhash on multi-signer co-signed packets (e.g., ephemeral NFT mint co-signers)
	// or Jupiter Trigger V1 API packets.
	canRefreshBlockhash := !review.HasExternalRawTx || (review.Operation != "jupiter.triggerV1" && review.Operation != "jupiter.recurringV1" && !review.HasCoSignerSigs)
	if canRefreshBlockhash {
		if nSigs, sErr := messageRequiredSignatures(msgBytes); sErr != nil || nSigs != 1 {
			canRefreshBlockhash = false
		}
	}
	if hardwareSignedB64 == "" && w.Custody == CustodyNativeSigner && canRefreshBlockhash && !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil) && nowSec-review.CreatedAt >= 10 {
		rpcRefresh, rErr := s.unsealRPCLocked(ctx, w.ID)
		if rErr == nil && strings.TrimSpace(rpcRefresh.PrimaryURL) != "" {
			s.mu.Unlock()
			freshBH, freshLVH, bhErr := s.fetchBlockhashOrFixture(ctx, w.ID, rpcRefresh.PrimaryURL, rpcRefresh.FallbackURL)
			s.mu.Lock()
			var reErr error
			nowSec, reErr = s.recheckReviewAndWalletLocked(ctx, w.ID, review.ID, review.PolicyHash, review.ConnectionsHash, panicToVaultOK)
			if reErr != nil {
				s.mu.Unlock()
				return LedgerEntry{}, reErr
			}
			if bhErr == nil {
				if updatedMsg, repErr := ReplaceSolanaMessageBlockhash(msgBytes, freshBH); repErr == nil {
					msgBytes = updatedMsg
					review.UnsignedMsgBase64 = base64.StdEncoding.EncodeToString(updatedMsg)
					if freshLVH > 0 {
						review.Blockhash = Base58Encode(freshBH[:])
						review.LastValidBlockHeight = freshLVH
					}
				}
			}
		}
	}
	nowMs := s.now().UTC().UnixMilli()
	fastSwapActive := isFreshFastSwapExecution(review, nowMs)
	if review.SimulationSkipped && !fastSwapActive && !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil) {
		rpcSim, rErr := s.unsealRPCLocked(ctx, w.ID)
		if rErr != nil {
			s.mu.Unlock()
			return LedgerEntry{}, rErr
		}
		rawUnsigned, dErr := base64.StdEncoding.DecodeString(review.UnsignedTxBase64)
		if dErr != nil || len(rawUnsigned) == 0 {
			s.mu.Unlock()
			return LedgerEntry{}, errors.New("corrupt prepared transaction bytes")
		}
		s.mu.Unlock()
		simOK, simErr := simulateRPCMessage(ctx, s.cfg.RPCTransport, rpcSim.PrimaryURL, rawUnsigned)
		if !simOK {
			return LedgerEntry{}, fmt.Errorf("%w: stale fast-swap simulation failed: %s", ErrPolicyDenied, firstStr(simErr, "unknown error"))
		}
		s.mu.Lock()
		var reErr error
		nowSec, reErr = s.recheckReviewAndWalletLocked(ctx, w.ID, review.ID, review.PolicyHash, review.ConnectionsHash, panicToVaultOK)
		if reErr != nil {
			s.mu.Unlock()
			return LedgerEntry{}, reErr
		}
	}
	_, pubPK, err := ValidateSolanaPublicAddress(w.PublicKey)
	if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}

	var signedRawTx []byte
	var sigStr string
	if hardwareSignedB64 != "" {
		if w.Custody != CustodyHardware {
			s.mu.Unlock()
			return LedgerEntry{}, fmt.Errorf("%w: wallet is not hardware-backed", ErrRoleDenied)
		}
		sigStr, signedRawTx, err = VerifyHardwareSignedTransaction(msgBytes, pubPK, hardwareSignedB64)
		if err != nil {
			s.mu.Unlock()
			return LedgerEntry{}, err
		}
	} else {
		if w.Custody != CustodyNativeSigner {
			s.mu.Unlock()
			return LedgerEntry{}, fmt.Errorf("%w: wallet requires hardware signature submission", ErrRoleDenied)
		}
		var kn, kc []byte
		if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM wallet_keys WHERE wallet_id = ?`, w.ID).Scan(&kn, &kc); err != nil {
			s.mu.Unlock()
			return LedgerEntry{}, err
		}
		seed, oErr := s.openBytes("custody-key:"+w.ID+":"+w.PublicKey, kn, kc)
		if oErr != nil {
			s.mu.Unlock()
			return LedgerEntry{}, oErr
		}
		priv := ed25519.NewKeyFromSeed(seed)
		clear(seed)
		origUnsignedPkt, _ := base64.StdEncoding.DecodeString(review.UnsignedTxBase64)
		signedRawTx, sigStr = SignPreparedPacket(origUnsignedPkt, msgBytes, priv)
		clear(priv)
	}

	rpcCreds, err := s.unsealRPCLocked(ctx, w.ID)
	if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}

	// Atomically reserve daily cap and mark review executed BEFORE broadcast, deriving day
	// from nowSec (matching entry.CreatedAt) to prevent UTC midnight rollover cap leaks.
	day := time.Unix(nowSec, 0).UTC().Format("2006-01-02")
	ledID, err := randomHexID("led", 8)
	if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	entryCluster := firstStr(w.RPC.Cluster, "mainnet-beta")
	entry := LedgerEntry{
		ID:                   ledID,
		ReviewID:             review.ID,
		WalletID:             w.ID,
		Operation:            review.Operation,
		Destination:          review.Destination,
		Asset:                review.Symbol,
		Mint:                 review.Mint,
		OutputMint:           review.OutputMint,
		AmountRaw:            review.AmountRaw,
		AmountHuman:          review.AmountHuman,
		QuotedOutRaw:         review.QuotedOutRaw,
		FeeLamports:          review.EstimatedFeeLamports,
		EstimatedUSD:         review.EstimatedUSD,
		State:                LedgerReserved,
		TxSignature:          sigStr,
		Blockhash:            review.Blockhash,
		LastValidBlockHeight: review.LastValidBlockHeight,
		Cluster:              entryCluster,
		PolicyHash:           review.PolicyHash,
		CreatedAt:            nowSec,
		UpdatedAt:            nowSec,
	}

	internalOwnSPL := false
	if review.Operation == "solana.splTransferChecked" && review.EstimatedUSD <= 0 {
		internalOwnSPL, _ = s.isOwnedWalletAddressLocked(ctx, review.Destination)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO daily_usage(wallet_id, cluster, day_utc, spent_raw, reserved_raw) VALUES (?, ?, ?, 0, 0)`, w.ID, entryCluster, day); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	var spent, reserved uint64
	if err := tx.QueryRowContext(ctx, `SELECT spent_raw, reserved_raw FROM daily_usage WHERE wallet_id = ? AND cluster = ? AND day_utc = ?`, w.ID, entryCluster, day).Scan(&spent, &reserved); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	debitRaw, dErr := reviewSOLDebit(review)
	if dErr != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: %v", ErrPolicyDenied, dErr)
	}
	effectiveDailySOLCap := w.Policy.SOLCap.MaxDailyRaw
	var mPolExec *MiningPolicy
	if review.Operation == MiningOpCommit || review.Operation == MiningOpSession {
		mPolExec = NormalizeMiningPolicy(w.Policy.Mining)
		if mPolExec == nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return LedgerEntry{}, fmt.Errorf("%w: missing mining policy on execution", ErrPolicyDenied)
		}
		if mPolExec.MaxDailySOLLamports > 0 && (effectiveDailySOLCap == 0 || mPolExec.MaxDailySOLLamports < effectiveDailySOLCap) {
			effectiveDailySOLCap = mPolExec.MaxDailySOLLamports
		}
	}
	ownerCapOverrideOK := w.Policy.AllowOwnerCapOverride && !review.IsBotOrAuto && isOwnerInteractiveActor(review.Operation, actor)
	if review.Operation != "solana.closeTokenAccount" && review.Operation != "solana.batchCloseTokenAccount" && review.Operation != "solana.burnAndCloseTokenAccount" && !panicToVaultOK && !ownerCapOverrideOK && (spent > math.MaxUint64-reserved || spent+reserved > math.MaxUint64-debitRaw || effectiveDailySOLCap == 0 || spent+reserved+debitRaw > effectiveDailySOLCap) {
		_ = tx.Rollback()
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: daily cap exhausted during atomic reservation", ErrPolicyDenied)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE daily_usage SET reserved_raw = reserved_raw + ? WHERE wallet_id = ? AND cluster = ? AND day_utc = ?`, debitRaw, w.ID, entryCluster, day); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	if review.Operation == MiningOpCommit && review.AmountRaw > 0 {
		if rErr := s.reserveMiningRoundTxLocked(ctx, tx, w.ID, firstStr(review.MiningCluster, mPolExec.Cluster), review.MiningRoundSlot, review.AmountRaw, mPolExec.MaxSOLPerRoundLamport); rErr != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return LedgerEntry{}, rErr
		}
	}
	if isMiningKeeperGasOp(review.Operation) {
		gasFee := review.EstimatedFeeLamports
		if gasFee == 0 {
			gasFee = 10_000
		}
		if fErr := s.reserveFallbackGasTxLocked(ctx, tx, w.ID, day, gasFee, effectiveDailyKeeperGasCap(w.Policy.Mining)); fErr != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return LedgerEntry{}, fErr
		}
	}
	splMint, splDebitRaw := reviewSPLDebit(review)
	if splMint != "" && splDebitRaw > 0 {
		tc, ok := findTokenCap(w.Policy.TokenCaps, splMint)
		openSwapOK := (review.Operation == "jupiter.swap" || review.Operation == "jupiter.triggerV1" || review.Operation == "jupiter.recurringV1" || isSolanaDeFiOutgoingOp(review.Operation) || (!review.IsBotOrAuto && review.Operation == "solana.splTransferChecked")) && (panicToVaultOK || w.Policy.AllowAnySwapToken)
		sweepTokenOK := false
		if review.Operation == "solana.splTransferChecked" && w.Policy.Sweep != nil && w.Policy.Sweep.Enabled && w.Policy.Sweep.SweepTokens && strings.TrimSpace(w.Policy.Sweep.Destination) != "" {
			if sd, _, _, sErr := s.resolveDestinationAddressLocked(ctx, w.Policy.Sweep.Destination); sErr == nil && sd == review.Destination {
				if len(w.Policy.Sweep.SweepTokenMints) == 0 || slices.Contains(w.Policy.Sweep.SweepTokenMints, splMint) {
					sweepTokenOK = true
				}
			}
		}
		if (!ok || tc.MaxDailyRaw == 0) && !openSwapOK && !sweepTokenOK {
			_ = tx.Rollback()
			s.mu.Unlock()
			return LedgerEntry{}, fmt.Errorf("%w: SPL mint %s cap removed before execution", ErrPolicyDenied, splMint)
		}
		splAssetKey := "spl:" + splMint
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO daily_asset_usage(wallet_id, cluster, asset_key, day_utc, spent_raw, reserved_raw) VALUES (?, ?, ?, ?, 0, 0)`, w.ID, entryCluster, splAssetKey, day); err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return LedgerEntry{}, err
		}
		var splSpent, splReserved uint64
		if err := tx.QueryRowContext(ctx, `SELECT spent_raw, reserved_raw FROM daily_asset_usage WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc = ?`, w.ID, entryCluster, splAssetKey, day).Scan(&splSpent, &splReserved); err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return LedgerEntry{}, err
		}
		if ok && tc.MaxDailyRaw > 0 && !sweepTokenOK && !panicToVaultOK {
			if splSpent > math.MaxUint64-splReserved || splSpent+splReserved > math.MaxUint64-splDebitRaw || splSpent+splReserved+splDebitRaw > tc.MaxDailyRaw {
				_ = tx.Rollback()
				s.mu.Unlock()
				return LedgerEntry{}, fmt.Errorf("%w: daily SPL token cap exhausted during atomic reservation", ErrPolicyDenied)
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = reserved_raw + ? WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc = ?`, splDebitRaw, w.ID, entryCluster, splAssetKey, day); err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return LedgerEntry{}, err
		}
	}
	var usdReservedMicro uint64
	hasUSDCap := w.Policy.MaxDailyUSD > 0 || w.Policy.MaxWeeklyUSD > 0 || w.Policy.DailyLossCapUSD > 0
	if !panicToVaultOK && hasUSDCap {
		if review.EstimatedUSD <= 0 && !internalOwnSPL && isOutgoingValueOp(review.Operation) && review.AmountRaw > 0 {
			_ = tx.Rollback()
			s.mu.Unlock()
			return LedgerEntry{}, fmt.Errorf("%w: outgoing %s requires non-zero USD valuation when USD caps are configured", ErrPolicyDenied, review.Operation)
		}
		if review.EstimatedUSD > 0 {
			usdMicro := uint64(math.Round(review.EstimatedUSD * 1_000_000))
			if usdMicro > 0 {
				const usdKey = "usd:daily"
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO daily_asset_usage(wallet_id, cluster, asset_key, day_utc, spent_raw, reserved_raw) VALUES (?, ?, ?, ?, 0, 0)`, w.ID, entryCluster, usdKey, day); err != nil {
					_ = tx.Rollback()
					s.mu.Unlock()
					return LedgerEntry{}, err
				}
				var usdSpent, usdReserved uint64
				if err := tx.QueryRowContext(ctx, `SELECT spent_raw, reserved_raw FROM daily_asset_usage WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc = ?`, w.ID, entryCluster, usdKey, day).Scan(&usdSpent, &usdReserved); err != nil {
					_ = tx.Rollback()
					s.mu.Unlock()
					return LedgerEntry{}, err
				}
				if usdSpent > math.MaxUint64-usdReserved || usdSpent+usdReserved > math.MaxUint64-usdMicro {
					_ = tx.Rollback()
					s.mu.Unlock()
					return LedgerEntry{}, fmt.Errorf("%w: daily USD reservation overflow", ErrPolicyDenied)
				}
				nextDailyUSD := usdSpent + usdReserved + usdMicro
				if w.Policy.MaxDailyUSD > 0 {
					capMicro := uint64(math.Round(w.Policy.MaxDailyUSD * 1_000_000))
					if capMicro > 0 && nextDailyUSD > capMicro {
						_ = tx.Rollback()
						s.mu.Unlock()
						return LedgerEntry{}, fmt.Errorf("%w: daily USD cap ($%.2f) exhausted during atomic reservation", ErrPolicyDenied, w.Policy.MaxDailyUSD)
					}
				}
				if w.Policy.DailyLossCapUSD > 0 {
					lossCapMicro := uint64(math.Round(w.Policy.DailyLossCapUSD * 1_000_000))
					if lossCapMicro > 0 && nextDailyUSD > lossCapMicro {
						_ = tx.Rollback()
						s.mu.Unlock()
						return LedgerEntry{}, fmt.Errorf("%w: daily loss cap ($%.2f) exhausted during atomic reservation", ErrPolicyDenied, w.Policy.DailyLossCapUSD)
					}
				}
				if w.Policy.MaxWeeklyUSD > 0 {
					weekCapMicro := uint64(math.Round(w.Policy.MaxWeeklyUSD * 1_000_000))
					weekStartDay := time.Unix(nowSec, 0).UTC().AddDate(0, 0, -6).Format("2006-01-02")
					var weekTotal uint64
					if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(spent_raw + reserved_raw), 0) FROM daily_asset_usage WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc >= ?`, w.ID, entryCluster, usdKey, weekStartDay).Scan(&weekTotal); err != nil {
						_ = tx.Rollback()
						s.mu.Unlock()
						return LedgerEntry{}, err
					}
					if weekTotal > math.MaxUint64-usdMicro || (weekCapMicro > 0 && weekTotal+usdMicro > weekCapMicro) {
						_ = tx.Rollback()
						s.mu.Unlock()
						return LedgerEntry{}, fmt.Errorf("%w: rolling 7-day USD cap ($%.2f) exhausted during atomic reservation", ErrPolicyDenied, w.Policy.MaxWeeklyUSD)
					}
				}
				if _, err := tx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = reserved_raw + ? WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc = ?`, usdMicro, w.ID, entryCluster, usdKey, day); err != nil {
					_ = tx.Rollback()
					s.mu.Unlock()
					return LedgerEntry{}, err
				}
				usdReservedMicro = usdMicro
			}
		}
	}
	review.Status = ReviewStatusExecuted
	revBytes, _ := json.Marshal(review)
	if _, err := tx.ExecContext(ctx, `UPDATE reviews SET status = ?, payload_json = ? WHERE id = ?`, review.Status, string(revBytes), review.ID); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	ledBytes, _ := json.Marshal(entry)
	if _, err := tx.ExecContext(ctx, `INSERT INTO ledger (id, review_id, wallet_id, cluster, state, payload_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.ID, entry.ReviewID, entry.WalletID, entryCluster, entry.State, string(ledBytes), entry.CreatedAt, entry.UpdatedAt,
	); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	s.mu.Unlock()

	// Network broadcast runs outside DB mutex.
	nextState := LedgerBroadcast
	var sendErr error
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		nextState = LedgerConfirmed
	} else {
		var rbCfg onchain.RebroadcastConfig
		if s.cfg.BroadcastRebroadcast != nil {
			rbCfg = *s.cfg.BroadcastRebroadcast
		}
		rpcSig, stateHint, bErr := sendSignedRPCTxWithRebroadcastOpts(
			ctx, s.cfg.RPCTransport,
			rpcCreds.PrimaryURL, rpcCreds.FallbackURL,
			entryCluster, review.MevProtectMode,
			sigStr, review.Blockhash, review.LastValidBlockHeight,
			signedRawTx, rbCfg, fastSwapActive,
		)
		if bErr != nil {
			sendErr = bErr
			if stateHint == LedgerFailed {
				// On non-fixture Mainnet or high-value outgoing value transfers, never release caps solely
				// on an uncorroborated primary-RPC preflight error; hold as LedgerUnknown until witness reconcile.
				if !s.cfg.FixtureMode && isOutgoingValueOp(review.Operation) && (isNonTestnetSolanaCluster(entryCluster) || review.EstimatedUSD >= 100.0) {
					nextState = LedgerUnknown
				} else {
					nextState = LedgerFailed
				}
			} else {
				nextState = LedgerUnknown
			}
		} else {
			if stateHint == LedgerConfirmed {
				nextState = LedgerConfirmed
			}
			if rpcSig != "" {
				sigStr = rpcSig
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return entry, errors.New("custody store closed")
	}
	entry.State = nextState
	entry.TxSignature = sigStr
	entry.UpdatedAt = s.now().UTC().Unix()
	if sendErr != nil {
		entry.Error = sendErr.Error()
	}
	postTx, pErr := s.db.BeginTx(ctx, nil)
	if pErr != nil {
		return entry, pErr
	}
	defer func() { _ = postTx.Rollback() }()
	switch nextState {
	case LedgerConfirmed:
		if _, err := postTx.ExecContext(ctx, `UPDATE daily_usage SET reserved_raw = MAX(0, reserved_raw - ?), spent_raw = spent_raw + ? WHERE wallet_id = ? AND cluster = ? AND day_utc = ?`, debitRaw, debitRaw, w.ID, entryCluster, day); err != nil {
			return entry, err
		}
		if splMint != "" && splDebitRaw > 0 {
			if _, err := postTx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = MAX(0, reserved_raw - ?), spent_raw = spent_raw + ? WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc = ?`, splDebitRaw, splDebitRaw, w.ID, entryCluster, "spl:"+splMint, day); err != nil {
				return entry, err
			}
		}
		if usdReservedMicro > 0 {
			if _, err := postTx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = MAX(0, reserved_raw - ?), spent_raw = spent_raw + ? WHERE wallet_id = ? AND cluster = ? AND asset_key = 'usd:daily' AND day_utc = ?`, usdReservedMicro, usdReservedMicro, w.ID, entryCluster, day); err != nil {
				return entry, err
			}
		}
	case LedgerFailed:
		if _, err := postTx.ExecContext(ctx, `UPDATE daily_usage SET reserved_raw = MAX(0, reserved_raw - ?) WHERE wallet_id = ? AND cluster = ? AND day_utc = ?`, debitRaw, w.ID, entryCluster, day); err != nil {
			return entry, err
		}
		if splMint != "" && splDebitRaw > 0 {
			if _, err := postTx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = MAX(0, reserved_raw - ?) WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc = ?`, splDebitRaw, w.ID, entryCluster, "spl:"+splMint, day); err != nil {
				return entry, err
			}
		}
		if usdReservedMicro > 0 {
			if _, err := postTx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = MAX(0, reserved_raw - ?) WHERE wallet_id = ? AND cluster = ? AND asset_key = 'usd:daily' AND day_utc = ?`, usdReservedMicro, w.ID, entryCluster, day); err != nil {
				return entry, err
			}
		}
	}
	if review.Operation == MiningOpCommit && review.AmountRaw > 0 && (nextState == LedgerConfirmed || nextState == LedgerFailed) {
		cluster := firstStr(review.MiningCluster, "devnet")
		if err := s.settleMiningRoundTxLocked(ctx, postTx, w.ID, cluster, review.MiningRoundSlot, review.AmountRaw, nextState == LedgerConfirmed); err != nil {
			return entry, err
		}
	}
	if isMiningKeeperGasOp(review.Operation) && (nextState == LedgerConfirmed || nextState == LedgerFailed) {
		gasFee := review.EstimatedFeeLamports
		if gasFee == 0 {
			gasFee = 10_000
		}
		if err := s.settleFallbackGasTxLocked(ctx, postTx, w.ID, day, gasFee, nextState == LedgerConfirmed); err != nil {
			return entry, err
		}
	}
	updatedBytes, _ := json.Marshal(entry)
	if _, err := postTx.ExecContext(ctx, `UPDATE ledger SET state = ?, payload_json = ?, updated_at = ? WHERE id = ?`, entry.State, string(updatedBytes), entry.UpdatedAt, entry.ID); err != nil {
		return entry, err
	}
	auditSummary := fmt.Sprintf("%s %s %s -> %s sig=%s", review.ID, review.AmountHuman, review.Symbol, review.Destination, entry.TxSignature)
	if sendErr != nil {
		errTxt := scrubRPCSecrets(sendErr.Error())
		if len(errTxt) > 220 {
			errTxt = errTxt[:220] + "…"
		}
		auditSummary += " err=" + errTxt
	}
	if err := s.appendAuditExecLocked(ctx, postTx, w.ID, "tx_"+nextState, actor, auditSummary, review.PolicyHash); err != nil {
		return entry, err
	}
	if err := postTx.Commit(); err != nil {
		return entry, err
	}
	if s.rpcRT != nil {
		s.rpcRT.invalidateWallet(w.ID)
	}
	return entry, sendErr
}

// ReconcileWalletPending batches all pending (broadcast/unknown) ledger entries for walletID
// into ONE getSignatureStatuses RPC call (up to 256 signatures for 1 Helius credit) and only
// falls back to single-entry archival/witness reconciliation for entries that changed or aged >60s.
func (s *Service) ReconcileWalletPending(ctx context.Context, walletID string) ([]LedgerEntry, error) {
	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT payload_json FROM ledger WHERE wallet_id = ? AND state IN (?, ?) ORDER BY created_at DESC LIMIT 64`, w.ID, LedgerBroadcast, LedgerUnknown)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	var pending []LedgerEntry
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var e LedgerEntry
			if json.Unmarshal([]byte(raw), &e) == nil && strings.TrimSpace(e.TxSignature) != "" {
				pending = append(pending, e)
			}
		}
	}
	_ = rows.Close()
	if len(pending) == 0 {
		s.mu.Unlock()
		return nil, nil
	}
	rpcCreds, err := s.unsealRPCLocked(ctx, w.ID)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		out := make([]LedgerEntry, 0, len(pending))
		for _, p := range pending {
			if rec, rErr := s.ReconcileLedgerEntry(ctx, w.ID, p.ID); rErr == nil {
				out = append(out, rec)
			}
		}
		return out, nil
	}
	sigs := make([]string, len(pending))
	for i, p := range pending {
		sigs[i] = p.TxSignature
	}
	batchRes, bErr := checkSignatureStatusesBatchRPC(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, sigs, false)
	if bErr != nil && !isRateLimitError(bErr) && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
		if fbRes, fbErr := checkSignatureStatusesBatchRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, sigs, false); fbErr == nil {
			batchRes, bErr = fbRes, nil
		}
	}
	if bErr != nil {
		return nil, bErr
	}
	nowUnix := s.now().UTC().Unix()
	updated := make([]LedgerEntry, 0, len(pending))
	for i, p := range pending {
		st := batchRes[i]
		// If confirmed directly in the 1-credit batch check, commit immediately without re-querying RPC.
		if st.State == LedgerConfirmed {
			if rec, cErr := s.finalizeLedgerEntryState(ctx, w, p, LedgerConfirmed, ""); cErr == nil {
				updated = append(updated, rec)
			}
			continue
		}
		// Only perform single-entry archival/expiry/witness checks on explicit failure or entries older than 45s.
		if st.State == LedgerFailed || (st.State == LedgerUnknown && nowUnix-p.CreatedAt >= 45) {
			if rec, rErr := s.reconcileLedgerEntryWithHint(ctx, w, p, rpcCreds, &st); rErr == nil {
				updated = append(updated, rec)
			}
		}
	}
	if len(updated) > 0 && s.rpcRT != nil {
		s.rpcRT.invalidateWallet(w.ID)
	}
	return updated, nil
}

// ReconcileLedgerEntry checks getSignatureStatuses on the signer execution RPC and transitions
// broadcast/unknown entries cleanly without rebroadcasting.
func (s *Service) ReconcileLedgerEntry(ctx context.Context, walletID, entryID string) (LedgerEntry, error) {
	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT payload_json FROM ledger WHERE id = ? AND wallet_id = ?`, strings.TrimSpace(entryID), w.ID).Scan(&raw); errors.Is(err, sql.ErrNoRows) {
		s.mu.Unlock()
		return LedgerEntry{}, ErrLedgerNotFound
	} else if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	var entry LedgerEntry
	if err := json.Unmarshal([]byte(raw), &entry); err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	if entry.State == LedgerConfirmed || entry.State == LedgerFailed {
		s.mu.Unlock()
		return entry, nil
	}
	if entry.Blockhash == "" || entry.LastValidBlockHeight == 0 {
		var revRaw string
		if s.db.QueryRowContext(ctx, `SELECT payload_json FROM reviews WHERE id = ? AND wallet_id = ?`, entry.ReviewID, w.ID).Scan(&revRaw) == nil {
			var rev WalletReview
			if json.Unmarshal([]byte(revRaw), &rev) == nil {
				if entry.Blockhash == "" {
					entry.Blockhash = rev.Blockhash
				}
				if entry.LastValidBlockHeight == 0 {
					entry.LastValidBlockHeight = rev.LastValidBlockHeight
				}
			}
		}
	}
	rpcCreds, err := s.unsealRPCLocked(ctx, w.ID)
	s.mu.Unlock()
	if err != nil {
		return LedgerEntry{}, err
	}
	return s.reconcileLedgerEntryWithHint(ctx, w, entry, rpcCreds, nil)
}

func (s *Service) reconcileLedgerEntryWithHint(ctx context.Context, w WalletPublic, entry LedgerEntry, rpcCreds sealedRPCPayload, hint *sigStatusResult) (LedgerEntry, error) {
	nextState := LedgerConfirmed
	statusErr := ""
	var checkErr error
	if !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil) {
		if hint != nil {
			nextState, statusErr = hint.State, hint.Err
		} else {
			// Use 1-credit fast check first; only pay 10-credit archival searchTransactionHistory on entries >= 60s old.
			nextState, statusErr, checkErr = checkSignatureStatusWithHistoryRPC(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, entry.TxSignature, false)
			if checkErr != nil && !isRateLimitError(checkErr) && rpcCreds.FallbackURL != "" {
				if fbState, fbStatusErr, fbErr := checkSignatureStatusWithHistoryRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, entry.TxSignature, false); fbErr == nil {
					nextState, statusErr, checkErr = fbState, fbStatusErr, nil
				}
			}
			if checkErr != nil {
				return entry, checkErr
			}
		}
		if nextState == LedgerUnknown && s.now().UTC().Unix()-entry.CreatedAt >= 60 {
			archState, archErrStr, archErr := checkSignatureStatusWithHistoryRPC(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, entry.TxSignature, true)
			if archErr == nil {
				nextState, statusErr = archState, archErrStr
			}
		}
		expiredDropped := false
		if nextState == LedgerUnknown && entry.LastValidBlockHeight > 0 && entry.Blockhash != "" {
			exp, expErr := checkBlockhashExpiredRPC(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, entry.Blockhash, entry.LastValidBlockHeight)
			if expErr != nil && !isRateLimitError(expErr) && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
				exp, expErr = checkBlockhashExpiredRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, entry.Blockhash, entry.LastValidBlockHeight)
			}
			if expErr == nil && exp {
				nextState = LedgerFailed
				statusErr = "transaction blockhash expired without landing on chain"
				expiredDropped = true
			}
		}
		if nextState == LedgerFailed {
			entryCluster := firstStr(firstStr(entry.Cluster, w.RPC.Cluster), "mainnet-beta")
			primaryHost := sanitizedRPCHostOnly(rpcCreds.PrimaryURL)
			witnessURL := strings.TrimSpace(rpcCreds.FallbackURL)
			if witnessURL != "" && sanitizedRPCHostOnly(witnessURL) == primaryHost {
				// Same-host fallback is not an independent witness; fall through to public witness.
				witnessURL = ""
			}
			if witnessURL == "" {
				if pubWitness := WitnessOriginForCluster(entryCluster); pubWitness != "" && pubWitness != w.RPC.Host && sanitizedRPCHostOnly(pubWitness) != primaryHost {
					witnessURL = pubWitness
				}
			}
			if witnessURL == "" {
				return entry, errors.New("no independent witness RPC configured to corroborate failure; keeping cap reservation")
			}
			wState, wStatusErr, wErr := checkSignatureStatusWithHistoryRPC(ctx, s.cfg.RPCTransport, witnessURL, entry.TxSignature, true)
			if wErr != nil {
				return entry, errors.New("independent witness RPC unreachable to corroborate failure; keeping cap reservation")
			}
			if wState == LedgerConfirmed {
				// Witness confirms the tx actually landed on-chain; treat as confirmed & spent!
				nextState = LedgerConfirmed
				statusErr = wStatusErr
			} else if expiredDropped && wState == LedgerUnknown {
				wExp, wExpErr := checkBlockhashExpiredRPC(ctx, s.cfg.RPCTransport, witnessURL, entry.Blockhash, entry.LastValidBlockHeight)
				if wExpErr != nil || !wExp {
					return entry, errors.New("independent witness RPC did not corroborate blockhash expiry; keeping reservation")
				}
			} else if wState != LedgerFailed {
				return entry, errors.New("independent witness RPC did not corroborate transaction failure; keeping reservation")
			}
		}
	}
	return s.finalizeLedgerEntryState(ctx, w, entry, nextState, statusErr)
}

func (s *Service) finalizeLedgerEntryState(ctx context.Context, w WalletPublic, entry LedgerEntry, nextState, statusErr string) (LedgerEntry, error) {

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return entry, errors.New("custody store closed")
	}
	reservedAmount := uint64(5_000)
	var splMint string
	var splReservedAmount uint64
	var usdReservedMicro uint64
	var revPayloadRaw string
	if s.db.QueryRowContext(ctx, `SELECT payload_json FROM reviews WHERE id = ? AND wallet_id = ?`, entry.ReviewID, w.ID).Scan(&revPayloadRaw) == nil {
		var rev WalletReview
		if json.Unmarshal([]byte(revPayloadRaw), &rev) == nil {
			if amt, err := reviewSOLDebit(rev); err == nil {
				reservedAmount = amt
			}
			splMint, splReservedAmount = reviewSPLDebit(rev)
			if rev.EstimatedUSD > 0 {
				usdReservedMicro = uint64(math.Round(rev.EstimatedUSD * 1_000_000))
			}
		}
	} else if entry.Operation == "solana.nativeTransfer" && entry.AmountRaw <= math.MaxUint64-5_000 {
		reservedAmount = entry.AmountRaw + 5_000
	}
	day := time.Unix(entry.CreatedAt, 0).UTC().Format("2006-01-02")
	tx, txErr := s.db.BeginTx(ctx, nil)
	if txErr != nil {
		return entry, txErr
	}
	defer func() { _ = tx.Rollback() }()
	entry.State = nextState
	entry.Error = statusErr
	entry.UpdatedAt = s.now().UTC().Unix()
	b, _ := json.Marshal(entry)
	updRes, err := tx.ExecContext(ctx, `UPDATE ledger SET state = ?, payload_json = ?, updated_at = ? WHERE id = ? AND state NOT IN (?, ?)`, entry.State, string(b), entry.UpdatedAt, entry.ID, LedgerConfirmed, LedgerFailed)
	if err != nil {
		return entry, err
	}
	affected, _ := updRes.RowsAffected()
	if affected == 0 {
		// Another concurrent reconcile already finalized this entry; return its committed state without double-adjusting caps.
		var curRaw string
		if sErr := tx.QueryRowContext(ctx, `SELECT payload_json FROM ledger WHERE id = ? AND wallet_id = ?`, entry.ID, w.ID).Scan(&curRaw); sErr == nil {
			var curEntry LedgerEntry
			if json.Unmarshal([]byte(curRaw), &curEntry) == nil {
				return curEntry, nil
			}
		}
		return entry, nil
	}
	entryCluster := firstStr(firstStr(entry.Cluster, w.RPC.Cluster), "mainnet-beta")
	switch nextState {
	case LedgerConfirmed:
		if _, err := tx.ExecContext(ctx, `UPDATE daily_usage SET reserved_raw = MAX(0, reserved_raw - ?), spent_raw = spent_raw + ? WHERE wallet_id = ? AND cluster = ? AND day_utc = ?`, reservedAmount, reservedAmount, w.ID, entryCluster, day); err != nil {
			return entry, err
		}
		if splMint != "" && splReservedAmount > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = MAX(0, reserved_raw - ?), spent_raw = spent_raw + ? WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc = ?`, splReservedAmount, splReservedAmount, w.ID, entryCluster, "spl:"+splMint, day); err != nil {
				return entry, err
			}
		}
		if usdReservedMicro > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = MAX(0, reserved_raw - ?), spent_raw = spent_raw + ? WHERE wallet_id = ? AND cluster = ? AND asset_key = 'usd:daily' AND day_utc = ?`, usdReservedMicro, usdReservedMicro, w.ID, entryCluster, day); err != nil {
				return entry, err
			}
		}
	case LedgerFailed:
		if _, err := tx.ExecContext(ctx, `UPDATE daily_usage SET reserved_raw = MAX(0, reserved_raw - ?) WHERE wallet_id = ? AND cluster = ? AND day_utc = ?`, reservedAmount, w.ID, entryCluster, day); err != nil {
			return entry, err
		}
		if splMint != "" && splReservedAmount > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = MAX(0, reserved_raw - ?) WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc = ?`, splReservedAmount, w.ID, entryCluster, "spl:"+splMint, day); err != nil {
				return entry, err
			}
		}
		if usdReservedMicro > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = MAX(0, reserved_raw - ?) WHERE wallet_id = ? AND cluster = ? AND asset_key = 'usd:daily' AND day_utc = ?`, usdReservedMicro, w.ID, entryCluster, day); err != nil {
				return entry, err
			}
		}
	}
	if entry.Operation == MiningOpCommit && (nextState == LedgerConfirmed || nextState == LedgerFailed) && revPayloadRaw != "" {
		var rev WalletReview
		if json.Unmarshal([]byte(revPayloadRaw), &rev) == nil && rev.AmountRaw > 0 {
			cluster := firstStr(rev.MiningCluster, "devnet")
			if err := s.settleMiningRoundTxLocked(ctx, tx, w.ID, cluster, rev.MiningRoundSlot, rev.AmountRaw, nextState == LedgerConfirmed); err != nil {
				return entry, err
			}
		}
	}
	if isMiningKeeperGasOp(entry.Operation) && (nextState == LedgerConfirmed || nextState == LedgerFailed) {
		var fallbackGas uint64 = 10_000
		if revPayloadRaw != "" {
			var rev WalletReview
			if json.Unmarshal([]byte(revPayloadRaw), &rev) == nil && rev.EstimatedFeeLamports > 0 {
				fallbackGas = rev.EstimatedFeeLamports
			}
		}
		if err := s.settleFallbackGasTxLocked(ctx, tx, w.ID, day, fallbackGas, nextState == LedgerConfirmed); err != nil {
			return entry, err
		}
	}
	if err := s.appendAuditExecLocked(ctx, tx, w.ID, "tx_reconciled", "owner", fmt.Sprintf("Reconciled %s -> %s", entry.ID, entry.State), entry.PolicyHash); err != nil {
		return entry, err
	}
	if err := tx.Commit(); err != nil {
		return entry, err
	}
	return entry, nil
}
