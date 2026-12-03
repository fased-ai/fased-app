package signer

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	ExecutionProfileMainnetCapped     = venuecrypto.ExecutionProfileMainnetCapped
	MainnetCappedHardMaxOrderMicroUSD = venuecrypto.MainnetCappedHardMaxOrderMicroUSD
	MainnetCappedHardMaxDailyMicroUSD = venuecrypto.MainnetCappedHardMaxDailyMicroUSD
)

func init() {
	hyperliquidMainnetCappedHook = func(v *Vault) (bool, uint64) {
		if v == nil || !v.mainnetCappedEnabled {
			return false, 0
		}
		return true, v.mainnetCappedPolicy.MaxOrderMicroUSD
	}
}

type MainnetCappedPolicy = venuecrypto.MainnetCappedPolicy
type SolanaMainnetCappedSignIntent = venuecrypto.SolanaMainnetCappedSignIntent

// ConfigureMainnetCappedExecution enables owner-confirmed, small-cap non-WEN Mainnet signing
// on a non-devnet Vault without modifying WEN SAT mining holds.
func (v *Vault) ConfigureMainnetCappedExecution(policy MainnetCappedPolicy) error {
	if v == nil {
		return ErrUnavailable
	}
	if err := policy.Validate(); err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed || v.testnetExecEnabled {
		return ErrUnavailable
	}
	if v.network == "devnet" {
		return ErrUnavailable
	}
	if v.network != "" && v.network != "mainnet" && v.network != "mainnet-beta" {
		return ErrUnavailable
	}
	if v.ledger != nil && !v.ledger.allowStage4PolicyReplay() {
		return ErrUnavailable
	}
	v.mainnetCappedEnabled = true
	v.mainnetCappedPolicy = policy
	v.setHyperliquidControlledLocked(true)
	return nil
}

// SignSolanaMainnetCappedIPC validates a non-WEN Solana Mainnet-Beta message against
// owner MainnetCappedPolicy and Typed Agent Vault ceilings before signing and journaling spend.
func (v *Vault) SignSolanaMainnetCappedIPC(intent SolanaMainnetCappedSignIntent, agentVaultID string) (*SolanaDevnetSignedTx, error) {
	if v == nil {
		return nil, ErrUnavailable
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.mainnetCappedEnabled || !v.allowStage4HyperliquidVaultLocked() || v.ledger.main == nil {
		return nil, ErrUnavailable
	}
	if err := v.mainnetCappedPolicy.Validate(); err != nil {
		return nil, ErrUnavailable
	}
	if !v.unlocked() {
		return nil, ErrLocked
	}
	if intent.Network != "mainnet-beta" {
		return nil, errors.New("solana mainnet-capped signing requires mainnet-beta network")
	}
	if intent.GenesisHash != onchain.SolanaMainnetGenesisHash {
		return nil, errors.New("solana mainnet genesis hash mismatch")
	}
	if strings.TrimSpace(agentVaultID) == "" {
		return nil, errors.New("solana mainnet-capped execution requires a typed agent vault")
	}
	if intent.EstimatedMicroUSD == 0 || intent.EstimatedMicroUSD > v.mainnetCappedPolicy.MaxOrderMicroUSD {
		return nil, errors.New("solana mainnet-capped estimated spend outside policy bounds")
	}
	if intent.Asset == "" || len(intent.Asset) > 24 || strings.ToUpper(strings.TrimSpace(intent.Asset)) != intent.Asset {
		return nil, errors.New("invalid solana mainnet asset symbol")
	}
	upperAsset := strings.ToUpper(strings.TrimSpace(intent.Asset))
	if upperAsset == "WEN" || upperAsset == "SAT" {
		return nil, errors.New("wen and sat assets remain held under NOT READY policy")
	}
	nowTime := v.now()
	if intent.ExpiresAt <= nowTime.Unix() {
		return nil, errors.New("solana mainnet-capped sign intent expired")
	}
	if strings.TrimSpace(intent.MessageBase64) != "" {
		return nil, errors.New("raw messageBase64 signing is disabled in signer; use typed memo fields or Custody V2 typed intents")
	}
	bhRaw, err := onchain.Key(strings.TrimSpace(intent.Blockhash))
	if err != nil {
		return nil, errors.New("valid base58 recent blockhash required")
	}
	var bh [32]byte
	copy(bh[:], bhRaw)
	cuLimit := intent.ComputeUnitLimit
	if cuLimit == 0 {
		cuLimit = 50_000
	}
	if cuLimit > 200_000 {
		return nil, errors.New("solana mainnet-capped compute unit limit exceeds 200000")
	}
	if intent.PriorityFeeMicroLamports > 100_000 {
		return nil, errors.New("solana mainnet-capped priority fee exceeds 100000 micro-lamports/CU")
	}
	memo := strings.TrimSpace(intent.Memo)
	if memo == "" || len(memo) > 256 {
		return nil, errors.New("solana mainnet-capped typed memo required (1..256 bytes)")
	}
	priv := ed25519.NewKeyFromSeed(v.seed)
	defer wipe(priv)
	var feePayer [32]byte
	copy(feePayer[:], priv[ed25519.SeedSize:])
	msgBytes, err := onchain.BuildDevnetComputeMemoMessage(feePayer, bh, cuLimit, intent.PriorityFeeMicroLamports, memo)
	if err != nil {
		return nil, err
	}
	if err := onchain.ValidateSolanaMainnetMessage(msgBytes, feePayer); err != nil {
		return nil, err
	}
	dayUTC := nowTime.UTC().Format("2006-01-02")
	if err := v.validateAgentVaultForVenueLocked(agentVaultID, "solana", intent.Asset, 0, intent.EstimatedMicroUSD, false, nowTime.Unix(), dayUTC); err != nil {
		return nil, err
	}
	spendRec := AgentVaultSpendRecord{
		VaultID:       agentVaultID,
		OperationID:   intent.OperationID,
		Venue:         "solana",
		Asset:         intent.Asset,
		DayUTC:        dayUTC,
		SpendMicroUSD: intent.EstimatedMicroUSD,
	}
	if err := ValidateAgentVaultSpendRecord(spendRec); err != nil {
		return nil, err
	}
	if v.ledger.agentVaultOps[spendRec.OperationID] {
		return nil, errors.New("duplicate agent vault operation identity")
	}
	rawSig := ed25519.Sign(priv, msgBytes)
	var sigArr [64]byte
	copy(sigArr[:], rawSig)
	wipe(rawSig)
	signedTx, sigB58 := onchain.AssembleSignedLegacyTransaction(sigArr, msgBytes)
	if err := v.ledger.append(v, journalRecord{
		Kind:       "agent-vault-spend",
		AgentSpend: &spendRec,
	}); err != nil {
		return nil, err
	}
	msgSum := sha256.Sum256(msgBytes)
	return &SolanaDevnetSignedTx{
		Signature:       sigB58,
		SignedTxBase64:  base64.StdEncoding.EncodeToString(signedTx),
		MessageSHA256:   hex.EncodeToString(msgSum[:]),
		PublicKeyBase58: base58PublicKey(feePayer[:]),
		GenesisHash:     onchain.SolanaMainnetGenesisHash,
	}, nil
}

func (v *Vault) stage4ExecutionAllowed() bool {
	if v == nil {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return false
	}
	if v.testnetExecEnabled && (v.network == "" || v.network == "devnet") {
		return true
	}
	return v.mainnetCappedEnabled && (v.network == "" || v.network == "mainnet" || v.network == "mainnet-beta")
}
