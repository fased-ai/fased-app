package custody

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/fased-ai/fased-app/internal/miningcompat"
	"math"
	"slices"
	"strings"

	"github.com/fased-ai/fased-app/internal/onchain"
)

const (
	CustodyNativeSigner = "native_signer"
	CustodyHardware     = "hardware_standard"
	CustodyWatch        = "watch_only"

	RoleVault   = "vault"
	RoleTrading = "trading"
	RoleAgent   = "agent"
	RoleMining  = "mining"
	RoleWatch   = "watch"

	ApprovalManualReview = "manual_review"
	ApprovalSemiAuto     = "semi_auto"
	ApprovalBoundedAuto  = "bounded_auto"

	ReviewStatusPrepared  = "prepared"
	ReviewStatusExecuted  = "executed"
	ReviewStatusCancelled = "cancelled"
	ReviewStatusExpired   = "expired"

	LedgerReserved  = "reserved"
	MaxBurnDustUSD  = 1.00
	LedgerBroadcast = "broadcast"
	LedgerConfirmed = "confirmed"
	LedgerFailed    = "failed"
	LedgerUnknown   = "unknown"

	DeFiOpDeposit  = "solana.defi.deposit"
	DeFiOpWithdraw = "solana.defi.withdraw"
	DeFiOpClaim    = "solana.defi.claim"
	DeFiOpStake    = "solana.defi.stake"
	DeFiOpSupply   = "solana.defi.supply"
)

func isSolanaDeFiOp(op string) bool {
	switch op {
	case DeFiOpDeposit, DeFiOpWithdraw, DeFiOpClaim, DeFiOpStake, DeFiOpSupply:
		return true
	default:
		return false
	}
}

func isSolanaDeFiOutgoingOp(op string) bool {
	switch op {
	case DeFiOpDeposit, DeFiOpStake, DeFiOpSupply:
		return true
	default:
		return false
	}
}

var (
	ErrWalletNotFound          = errors.New("wallet not found")
	ErrReviewNotFound          = errors.New("review not found")
	ErrLedgerNotFound          = errors.New("ledger entry not found")
	ErrPolicyDenied            = errors.New("signer policy denied operation")
	ErrRoleDenied              = errors.New("wallet role prohibits operation")
	ErrPolicyConflict          = errors.New("wallet policy changed concurrently; refresh and retry")
	ErrWrongPassword           = errors.New("incorrect recovery passphrase or corrupt backup")
	ErrTxTampered              = errors.New("signed transaction payload does not match prepared review byte-for-byte")
	ErrAmbiguousState          = errors.New("unresolved broadcast state; reconcile existing entry before retrying")
	ErrOwnerAuthRequired       = errors.New("signer owner authorization required")
	ErrRateLimited             = errors.New("signer owner authorization rate limited")
	ErrProtectedKEKUnavailable = errors.New("protected OS KEK required (systemd-creds or OS keychain unavailable)")
	ErrVaultLocked             = errors.New("custody vault is locked; unlock with owner credential before signing or accessing secrets")
)

// AssetCap defines fail-closed per-transaction and daily raw-unit caps for SOL or one SPL mint.
type AssetCap struct {
	Asset       string `json:"asset"` // "solana:native" or "solana:spl:<mint>"
	Mint        string `json:"mint,omitempty"`
	Symbol      string `json:"symbol,omitempty"`
	Decimals    uint8  `json:"decimals"`
	MaxPerTxRaw uint64 `json:"maxPerTxRaw,string"`
	MaxDailyRaw uint64 `json:"maxDailyRaw,string"`
}

// SkillGrant binds a specific skill to explicit wallet actions, mints, and caps.
type SkillGrant struct {
	SkillID          string   `json:"skillId"`
	Actions          []string `json:"actions"`
	AllowedMints     []string `json:"allowedMints,omitempty"`
	MaxPerTxUSD      float64  `json:"maxPerTxUsd,omitempty"`
	MaxSlippageBps   uint32   `json:"maxSlippageBps,omitempty"`
	ScheduledAllowed bool     `json:"scheduledAllowed"`
}

// SweepPolicy configures automatic or 1-click sweeping of excess SOL and/or post-mining/post-trade
// SPL/Token-2022 tokens to a Vault wallet (including Hardware Vaults) or whitelisted cold address.
type SweepPolicy struct {
	Enabled              bool     `json:"enabled"`
	Destination          string   `json:"destination,omitempty"` // @wallet:<id> or Base58 cold address
	TriggerAboveLamports uint64   `json:"triggerAboveLamports,string,omitempty"`
	KeepReserveLamports  uint64   `json:"keepReserveLamports,string,omitempty"`
	SweepPercent         uint8    `json:"sweepPercent,omitempty"` // 1..100 (default 100)
	SweepTokens          bool     `json:"sweepTokens,omitempty"`
	SweepTokenMints      []string `json:"sweepTokenMints,omitempty"` // empty = all non-zero tokens
}

// RawKeyExport holds strictly Local-only owner-revealed private key material (never exposed on Remote VPS or app.sock).
type RawKeyExport struct {
	WalletID         string `json:"walletId"`
	PublicKey        string `json:"publicKey"`
	Base58PrivateKey string `json:"base58PrivateKey"`
	SolanaCLIJSON    []int  `json:"solanaCliJson"`
}

// OwnershipProof is a strictly domain-separated Ed25519 signature proving control of a Solana
// wallet for Fased Cloud tier claims ("fased-ownership-v1\naction:claim_tier\n..."). It can
// never sign arbitrary text or Solana transaction wire bytes.
type OwnershipProof struct {
	WalletID     string `json:"walletId"`
	WalletPubkey string `json:"walletPubkey"`
	Tier         string `json:"tier"`
	Nonce        string `json:"nonce"`
	IssuedAt     int64  `json:"issuedAt"`
	Issuer       string `json:"issuer"`
	Message      string `json:"message"`
	SignatureHex string `json:"signatureHex"`
}

// SweepTokenItem represents one token balance eligible for sweeping to a Vault/cold address.
type SweepTokenItem struct {
	Mint         string `json:"mint"`
	TokenProgram string `json:"tokenProgram,omitempty"`
	Symbol       string `json:"symbol,omitempty"`
	Decimals     uint8  `json:"decimals"`
	AmountRaw    uint64 `json:"amountRaw,string"`
	AmountHuman  string `json:"amountHuman"`
}

// SweepPlan previews exact SOL & token amounts eligible to sweep under the wallet's SweepPolicy.
type SweepPlan struct {
	WalletID         string           `json:"walletId"`
	Enabled          bool             `json:"enabled"`
	Eligible         bool             `json:"eligible"`
	Reason           string           `json:"reason,omitempty"`
	Destination      string           `json:"destination,omitempty"`
	DestinationLabel string           `json:"destinationLabel,omitempty"`
	CurrentLamports  uint64           `json:"currentLamports,string"`
	ReserveLamports  uint64           `json:"reserveLamports,string"`
	SweepLamports    uint64           `json:"sweepLamports,string"`
	SweepSOL         string           `json:"sweepSol"`
	TokenSweeps      []SweepTokenItem `json:"tokenSweeps,omitempty"`
}

// WalletPolicy defines fail-closed signer-enforced authority bounds.
// Empty lists or zero caps mean DENY.
type WalletPolicy struct {
	Version                  int           `json:"version"`
	PolicyHash               string        `json:"policyHash"`
	Role                     string        `json:"role"`
	Frozen                   bool          `json:"frozen"`
	FreezeReason             string        `json:"freezeReason,omitempty"`
	Draining                 bool          `json:"draining,omitempty"`
	Archived                 bool          `json:"archived,omitempty"`
	ApprovalMode             string        `json:"approvalMode"` // manual_review | semi_auto | bounded_auto
	AutoApproveMaxUSD        float64       `json:"autoApproveMaxUsd,omitempty"`
	AutoConfirmManual        bool          `json:"autoConfirmManual,omitempty"`
	Operations               []string      `json:"operations"`
	Programs                 []string      `json:"programs"`
	Destinations             []string      `json:"destinations"`
	SOLCap                   AssetCap      `json:"solCap"`
	TokenCaps                []AssetCap    `json:"tokenCaps"`
	MinReserveLamports       uint64        `json:"minReserveLamports,string,omitempty"`
	MinPerTxLamports         uint64        `json:"minPerTxLamports,string,omitempty"`
	MaxDailyUSD              float64       `json:"maxDailyUsd,omitempty"`
	MaxWeeklyUSD             float64       `json:"maxWeeklyUsd,omitempty"`
	MaxTxPerHour             uint32        `json:"maxTxPerHour,omitempty"`
	MaxTxPerDay              uint32        `json:"maxTxPerDay,omitempty"`
	MaxSlippageBps           uint32        `json:"maxSlippageBps"`
	DailyLossCapUSD          float64       `json:"dailyLossCapUsd,omitempty"`
	BlockFreezeAuthority     bool          `json:"blockFreezeAuthority,omitempty"`
	MinOrganicScore          float64       `json:"minOrganicScore,omitempty"`
	AllowAnySwapToken        bool          `json:"allowAnySwapToken,omitempty"`
	AllowBridgeDeposits      bool          `json:"allowBridgeDeposits,omitempty"`
	AllowOwnerAnyDestination bool          `json:"allowOwnerAnyDestination,omitempty"`
	AllowOwnerCapOverride    bool          `json:"allowOwnerCapOverride,omitempty"`
	ExpiresAt                int64         `json:"expiresAt,omitempty"`
	Mining                   *MiningPolicy `json:"mining,omitempty"`
	Sweep                    *SweepPolicy  `json:"sweep,omitempty"`
}

// NativeWalletCreateOptions parameterizes ready-to-use native Solana wallet creation.
type NativeWalletCreateOptions struct {
	Name             string `json:"name"`
	Role             string `json:"role"`
	PrimaryRPCURL    string `json:"primaryRpcUrl,omitempty"`
	ReadyDefaults    bool   `json:"readyDefaults,omitempty"`
	MaxPerTxLamports uint64 `json:"maxPerTxLamports,omitempty"`
	MaxDailyLamports uint64 `json:"maxDailyLamports,omitempty"`
}

// WalletConnections tracks explicit opt-in bindings between a wallet and Fased agents/modules.
type WalletConnections struct {
	AgentIDs           []string     `json:"agentIds"`
	DefaultAgentWallet bool         `json:"defaultAgentWallet"`
	AllowTradeManual   bool         `json:"allowTradeManual"`
	AllowTradeBots     bool         `json:"allowTradeBots"`
	AllowedVenues      []string     `json:"allowedVenues"`
	SkillGrants        []SkillGrant `json:"skillGrants"`
	SweepToWalletID    string       `json:"sweepToWalletId,omitempty"`
}

// WalletRPCStatus projects sanitized network configuration (NEVER raw URLs or API keys).
type WalletRPCStatus struct {
	Configured      bool   `json:"configured"`
	UsingDefaultRPC bool   `json:"usingDefaultRpc,omitempty"`
	Host            string `json:"host,omitempty"`
	Cluster         string `json:"cluster,omitempty"`
	GenesisHash     string `json:"genesisHash,omitempty"`
	WitnessHost     string `json:"witnessHost,omitempty"`
	WitnessStatus   string `json:"witnessStatus,omitempty"` // verified | self-public-no-witness | custom
	FallbackHost    string `json:"fallbackHost,omitempty"`
	LatencyMs       int64  `json:"latencyMs,omitempty"`
	Version         int    `json:"version"`
}

// TokenDailyUsage reports signer-enforced daily spent & reserved raw units for one SPL mint.
type TokenDailyUsage struct {
	SpentRaw    uint64 `json:"spentRaw,string"`
	ReservedRaw uint64 `json:"reservedRaw,string"`
}

// ClusterPolicyTemplate optionally specifies initial SOL spend caps and approval mode
// applied atomically to every derived child wallet inside CreateNativeWalletCluster.
type ClusterPolicyTemplate struct {
	MaxPerTxLamports uint64 `json:"maxPerTxLamports,omitempty"`
	MaxDailyLamports uint64 `json:"maxDailyLamports,omitempty"`
	ApprovalMode     string `json:"approvalMode,omitempty"`
}

// WalletPublic is the ONLY wallet projection ever returned across IPC or HTTP.
type WalletPublic struct {
	ID                    string                     `json:"id"`
	Handle                string                     `json:"handle"`
	Name                  string                     `json:"name"`
	Custody               string                     `json:"custody"`
	Role                  string                     `json:"role"`
	Capabilities          []string                   `json:"capabilities,omitempty"`
	PublicKey             string                     `json:"publicKey"`
	HDRootID              string                     `json:"hdRootId,omitempty"`
	DerivationPath        string                     `json:"derivationPath,omitempty"`
	Policy                WalletPolicy               `json:"policy"`
	PolicyAcknowledged    bool                       `json:"policyAcknowledged"`
	Connections           WalletConnections          `json:"connections"`
	RPC                   WalletRPCStatus            `json:"rpc"`
	DailySpentLamports    uint64                     `json:"dailySpentLamports,string"`
	DailyReservedLamports uint64                     `json:"dailyReservedLamports,string"`
	DailyTokenUsage       map[string]TokenDailyUsage `json:"dailyTokenUsage,omitempty"`
	DayUTC                string                     `json:"dayUtc,omitempty"`
	CreatedAt             int64                      `json:"createdAt"`
	UpdatedAt             int64                      `json:"updatedAt"`
}

// GlobalFreezeState tracks the signer-authoritative global emergency freeze latch.
type GlobalFreezeState struct {
	Active    bool   `json:"active"`
	Reason    string `json:"reason,omitempty"`
	UpdatedBy string `json:"updatedBy,omitempty"`
	UpdatedAt int64  `json:"updatedAt,omitempty"`
}

// SimBalanceDelta describes one human-readable balance change in a pre-sign simulation diff.
type SimBalanceDelta struct {
	Direction   string  `json:"direction"` // out | in | fee
	Symbol      string  `json:"symbol"`
	Mint        string  `json:"mint,omitempty"`
	AmountHuman string  `json:"amountHuman"`
	USD         float64 `json:"usd,omitempty"`
}

// SimPreview gives a zero-blind-signing plain-English summary of balance deltas, fees, and programs.
type SimPreview struct {
	Summary      string            `json:"summary"`
	FeeLamports  uint64            `json:"feeLamports,string"`
	FeeSOL       string            `json:"feeSol"`
	ComputeUnits uint64            `json:"computeUnits,omitempty"`
	Programs     []string          `json:"programs,omitempty"`
	Deltas       []SimBalanceDelta `json:"deltas,omitempty"`
	Warnings     []string          `json:"warnings,omitempty"`
}

// WalletReview is an immutable prepared & simulated transaction authorization request.
type WalletReview struct {
	GenesisHash          string      `json:"genesisHash"`
	ID                   string      `json:"id"`
	WalletID             string      `json:"walletId"`
	Role                 string      `json:"role"`
	Custody              string      `json:"custody"`
	Operation            string      `json:"operation"`
	Programs             []string    `json:"programs"`
	Destination          string      `json:"destination"`
	Mint                 string      `json:"mint,omitempty"`
	OutputMint           string      `json:"outputMint,omitempty"`
	Symbol               string      `json:"symbol"`
	AmountRaw            uint64      `json:"amountRaw,string"`
	AmountHuman          string      `json:"amountHuman"`
	QuotedOutRaw         uint64      `json:"quotedOutRaw,string,omitempty"`
	MinOutRaw            uint64      `json:"minOutRaw,string,omitempty"`
	SlippageBps          uint32      `json:"slippageBps,omitempty"`
	EstimatedUSD         float64     `json:"estimatedUsd,omitempty"`
	EstimatedFeeLamports uint64      `json:"estimatedFeeLamports,string"`
	PolicyVersion        int         `json:"policyVersion"`
	PolicyHash           string      `json:"policyHash"`
	ConnectionsHash      string      `json:"connectionsHash,omitempty"`
	TxDigest             string      `json:"txDigest"`
	UnsignedTxBase64     string      `json:"unsignedTxBase64"`
	UnsignedMsgBase64    string      `json:"unsignedMsgBase64"`
	SimulationOK         bool        `json:"simulationOk"`
	SimulationError      string      `json:"simulationError,omitempty"`
	SimulationSkipped    bool        `json:"simulationSkipped,omitempty"`
	FastSwap             bool        `json:"fastSwap,omitempty"`
	QuoteFetchedAtMs     int64       `json:"quoteFetchedAtMs,omitempty"`
	CreatedAtMs          int64       `json:"createdAtMs,omitempty"`
	SimPreview           *SimPreview `json:"simPreview,omitempty"`
	IsBotOrAuto          bool        `json:"isBotOrAuto,omitempty"`
	IsExternalTransfer   bool        `json:"isExternalTransfer,omitempty"`
	ExceedsAutoCap       bool        `json:"exceedsAutoCap,omitempty"`
	PanicEvacuate        bool        `json:"panicEvacuate,omitempty"`
	AllowBridgeDeposit   bool        `json:"allowBridgeDeposit,omitempty"`
	HasExternalRawTx     bool        `json:"hasExternalRawTx,omitempty"`
	HasCoSignerSigs      bool        `json:"hasCoSignerSigs,omitempty"`
	MevProtectMode       string      `json:"mevProtectMode,omitempty"`
	AgentID              string      `json:"agentId,omitempty"`
	SkillGrantID         string      `json:"skillGrantId,omitempty"`
	Venue                string      `json:"venue,omitempty"`
	MiningCluster        string      `json:"miningCluster,omitempty"`
	MiningRoundSlot      uint64      `json:"miningRoundSlot,string,omitempty"`
	Blockhash            string      `json:"blockhash,omitempty"`
	LastValidBlockHeight uint64      `json:"lastValidBlockHeight,string,omitempty"`
	ExpiresAt            int64       `json:"expiresAt"`
	Status               string      `json:"status"`
	CreatedAt            int64       `json:"createdAt"`
}

// LedgerEntry records every durable pre-sign reservation and broadcast state.
type LedgerEntry struct {
	// A routing hint for finalized receipt reads only. Never a finality proof.
	ObservedSlot         uint64  `json:"observedSlot,omitempty"`
	ID                   string  `json:"id"`
	ReviewID             string  `json:"reviewId"`
	WalletID             string  `json:"walletId"`
	Operation            string  `json:"operation"`
	Destination          string  `json:"destination"`
	Asset                string  `json:"asset"`
	Mint                 string  `json:"mint,omitempty"`
	OutputMint           string  `json:"outputMint,omitempty"`
	AmountRaw            uint64  `json:"amountRaw,string"`
	AmountHuman          string  `json:"amountHuman,omitempty"`
	QuotedOutRaw         uint64  `json:"quotedOutRaw,string,omitempty"`
	FeeLamports          uint64  `json:"feeLamports,string,omitempty"`
	EstimatedUSD         float64 `json:"estimatedUsd,omitempty"`
	State                string  `json:"state"`
	TxSignature          string  `json:"txSignature,omitempty"`
	Blockhash            string  `json:"blockhash,omitempty"`
	LastValidBlockHeight uint64  `json:"lastValidBlockHeight,string,omitempty"`
	Cluster              string  `json:"cluster,omitempty"`
	PolicyHash           string  `json:"policyHash"`
	Error                string  `json:"error,omitempty"`
	CreatedAt            int64   `json:"createdAt"`
	UpdatedAt            int64   `json:"updatedAt"`
}

// AuditEntry records tamper-evident hash-chained custody and policy lifecycle changes.
type AuditEntry struct {
	ID         string `json:"id"`
	WalletID   string `json:"walletId"`
	Action     string `json:"action"`
	Actor      string `json:"actor"`
	Summary    string `json:"summary"`
	PolicyHash string `json:"policyHash,omitempty"`
	Timestamp  int64  `json:"timestamp"`
	PrevHash   string `json:"prevHash,omitempty"`
	EntryHash  string `json:"entryHash,omitempty"`
}

// VaultLockStatus reports the in-memory master-key lock state and idle auto-lock policy.
type VaultLockStatus struct {
	Locked          bool   `json:"locked"`
	IdleLockMinutes int    `json:"idleLockMinutes"`
	LastActivityAt  int64  `json:"lastActivityAt,omitempty"`
	LockedAt        int64  `json:"lockedAt,omitempty"`
	LockedReason    string `json:"lockedReason,omitempty"`
}

// SecurityStatus reports the signer process isolation, master-key protection & vault lock posture.
type SecurityStatus struct {
	PendingTransactions  bool                  `json:"pendingTransactions,omitempty"`
	MiningCompatibility  miningcompat.Contract `json:"miningCompatibility"`
	ProcessIsolated      bool                  `json:"processIsolated"`
	KEKProtection        string                `json:"kekProtection"` // systemd-creds | os-keychain | file-dev-only
	OwnerAuthEnforced    bool                  `json:"ownerAuthEnforced"`
	PasskeyCount         int                   `json:"passkeyCount"`
	PasskeyEnabled       bool                  `json:"passkeyEnabled"`
	VaultLocked          bool                  `json:"vaultLocked"`
	IdleLockMinutes      int                   `json:"idleLockMinutes"`
	LastActivityAt       int64                 `json:"lastActivityAt,omitempty"`
	MainnetLiveEnabled   bool                  `json:"mainnetLiveEnabled"`
	MainnetLiveSource    string                `json:"mainnetLiveSource,omitempty"` // cli | vault | disabled | forbidden
	MainnetLiveForbidden bool                  `json:"mainnetLiveForbidden,omitempty"`
	AuditCount           int                   `json:"auditCount"`
	AuditAnchorValid     bool                  `json:"auditAnchorValid"`
	SocketPath           string                `json:"socketPath,omitempty"`
	AllowedPeerUID       int                   `json:"allowedPeerUid,omitempty"`
}

// WalletAccountsRPCResult returns read-only account state decoded via the wallet's encrypted RPC.
type WalletAccountsRPCResult struct {
	Cluster     string   `json:"cluster"`
	RPCHost     string   `json:"rpcHost"`
	GenesisHash string   `json:"genesisHash,omitempty"`
	ContextSlot uint64   `json:"contextSlot,omitempty"`
	Accounts    [][]byte `json:"accounts"`
	Owners      []string `json:"owners,omitempty"`
	Lamports    []uint64 `json:"lamports,omitempty"`
}

// SolanaSignatureSummary captures a verified read-only transaction signature summary returned by Custody.
type SolanaSignatureSummary struct {
	Signature string `json:"signature"`
	BlockTime *int64 `json:"blockTime,omitempty"`
	Err       string `json:"err,omitempty"`
	Memo      string `json:"memo,omitempty"`
}

// TxBalanceDeltas captures parsed preBalances/postBalances & token balance deltas for one owner in a confirmed tx.
type TxBalanceDeltas struct {
	// Set only when the owner paid the fee and exactly one other account
	// funded the owner's entire gross SOL credit.
	SoleSOLSource     string           `json:"soleSolSource,omitempty"`
	Signature         string           `json:"signature,omitempty"`
	OwnerFeePayer     bool             `json:"ownerFeePayer,omitempty"`
	Confirmed         bool             `json:"confirmed"`
	Slot              uint64           `json:"slot,omitempty"`
	FeeLamports       uint64           `json:"feeLamports,omitempty"`
	SolDeltaLamports  int64            `json:"solDeltaLamports,omitempty"`
	ATARentLamports   uint64           `json:"ataRentLamports,omitempty"`
	TokenDeltasByMint map[string]int64 `json:"tokenDeltasByMint,omitempty"`
	Err               string           `json:"err,omitempty"`
}

// WalletSelector resolves a wallet deterministically according to the selection contract.
type WalletSelector struct {
	WalletHandle string `json:"walletHandle,omitempty"`
	WalletID     string `json:"walletId,omitempty"`
	SkillGrantID string `json:"skillGrantId,omitempty"`
	AgentID      string `json:"agentId,omitempty"`
	IsAutonomous bool   `json:"isAutonomous,omitempty"`
	Venue        string `json:"venue,omitempty"`
}

// BatchTransferInput specifies one leg of a batched native SOL transfer transaction.
type BatchTransferInput struct {
	Destination string `json:"destination"`
	AmountRaw   uint64 `json:"amountRaw,string"`
}

// BatchCloseInput specifies one empty token account to close in a batched rent-reclaim transaction.
type BatchCloseInput struct {
	Mint         string `json:"mint"`
	TokenProgram string `json:"tokenProgram,omitempty"`
}

// BatchBurnCloseInput specifies one dust SPL/Token-2022 account to burn (BurnChecked) and close (CloseAccount).
type BatchBurnCloseInput struct {
	Mint         string `json:"mint"`
	AmountRaw    uint64 `json:"amountRaw,string"`
	Decimals     uint8  `json:"decimals"`
	TokenProgram string `json:"tokenProgram,omitempty"`
}

// PrepareReviewRequest builds and validates a transaction against wallet policy.
type PrepareReviewRequest struct {
	WalletID               string                `json:"walletId"`
	Operation              string                `json:"operation"`   // solana.nativeTransfer | solana.splTransferChecked | solana.batchNativeTransfer | solana.closeTokenAccount | solana.batchCloseTokenAccount | solana.burnAndCloseTokenAccount | jupiter.swap | jupiter.triggerV1 | jupiter.recurringV1 | trade.order
	Destination            string                `json:"destination"` // recipient Base58 or @wallet:<id>
	Mint                   string                `json:"mint,omitempty"`
	OutputMint             string                `json:"outputMint,omitempty"`
	Decimals               uint8                 `json:"decimals,omitempty"`
	OutputDecimals         uint8                 `json:"outputDecimals,omitempty"`
	SlippageBps            uint32                `json:"slippageBps,omitempty"`
	CreateDestATA          bool                  `json:"createDestAta,omitempty"`
	AmountHuman            string                `json:"amountHuman,omitempty"`
	AmountRaw              uint64                `json:"amountRaw,string,omitempty"`
	MinOutputRaw           uint64                `json:"minOutputRaw,string,omitempty"`
	EstimatedUSD           float64               `json:"estimatedUsd,omitempty"`
	OutputFreezeAuthority  bool                  `json:"outputFreezeAuthority,omitempty"`
	OutputOrganicScore     *float64              `json:"outputOrganicScore,omitempty"`
	IsBotOrAuto            bool                  `json:"isBotOrAuto,omitempty"`
	PanicEvacuate          bool                  `json:"panicEvacuate,omitempty"`
	AllowBridgeDeposit     bool                  `json:"allowBridgeDeposit,omitempty"`
	MevProtectMode         string                `json:"mevProtectMode,omitempty"` // standard | jito_turbo | helius_sender
	FastSwap               bool                  `json:"fastSwap,omitempty"`
	QuoteFetchedAtMs       int64                 `json:"quoteFetchedAtMs,omitempty"`
	RawUnsignedTxBase64    string                `json:"rawUnsignedTxBase64,omitempty"`
	AgentID                string                `json:"agentId,omitempty"`
	SkillGrantID           string                `json:"skillGrantId,omitempty"`
	Venue                  string                `json:"venue,omitempty"`
	JupiterQuote           *onchain.Quote        `json:"jupiterQuote,omitempty"`
	TokenProgram           string                `json:"tokenProgram,omitempty"` // spl-token | token-2022
	BatchTransfers         []BatchTransferInput  `json:"batchTransfers,omitempty"`
	BatchCloseAccounts     []BatchCloseInput     `json:"batchCloseAccounts,omitempty"`
	BatchBurnCloseAccounts []BatchBurnCloseInput `json:"batchBurnCloseAccounts,omitempty"`
	WENMining              *WENMiningRequest     `json:"wenMining,omitempty"`
	DeFiProgramID          string                `json:"defiProgramId,omitempty"`
	DeFiPoolID             string                `json:"defiPoolId,omitempty"`
	DeFiPoolName           string                `json:"defiPoolName,omitempty"`
	Symbol                 string                `json:"symbol,omitempty"`
}

// TokenBalance holds a single SPL or Token-2022 account balance queried via signer RPC
// and optionally enriched with metadata, pricing, and Shield audit signals.
type TokenBalance struct {
	Mint                    string   `json:"mint"`
	TokenProgram            string   `json:"tokenProgram,omitempty"` // spl | token-2022
	AmountRaw               uint64   `json:"amountRaw,string"`
	Decimals                uint8    `json:"decimals"`
	AmountHuman             string   `json:"amountHuman"`
	Symbol                  string   `json:"symbol,omitempty"`
	Name                    string   `json:"name,omitempty"`
	LogoURI                 string   `json:"logoUri,omitempty"`
	PriceUSD                float64  `json:"priceUsd,omitempty"`
	ValueUSD                float64  `json:"valueUsd,omitempty"`
	Change24hPct            *float64 `json:"change24hPct,omitempty"`
	Verified                *bool    `json:"verified,omitempty"`
	OrganicScore            *float64 `json:"organicScore,omitempty"`
	MintAuthorityDisabled   *bool    `json:"mintAuthorityDisabled,omitempty"`
	FreezeAuthorityDisabled *bool    `json:"freezeAuthorityDisabled,omitempty"`
}

// BalanceResult holds signer-queried SOL, SPL, and Token-2022 balance metrics plus USD valuations.
type BalanceResult struct {
	RecoveryExported bool           `json:"recoveryExported,omitempty"`
	RemovalDigest    string         `json:"removalDigest,omitempty"`
	RemovalVerified  bool           `json:"removalVerified,omitempty"`
	WalletID         string         `json:"walletId"`
	PublicKey        string         `json:"publicKey"`
	Cluster          string         `json:"cluster"`
	RPCHost          string         `json:"rpcHost"`
	Lamports         uint64         `json:"lamports,string"`
	SOL              string         `json:"sol"`
	SOLPriceUSD      float64        `json:"solPriceUsd,omitempty"`
	SOLValueUSD      float64        `json:"solValueUsd,omitempty"`
	SOLChange24hPct  *float64       `json:"solChange24hPct,omitempty"`
	TotalUSD         float64        `json:"totalUsd,omitempty"`
	DASUsed          bool           `json:"dasUsed,omitempty"`
	Tokens           []TokenBalance `json:"tokens,omitempty"`
	LatencyMs        int64          `json:"latencyMs"`
}

// OnchainTokenDelta describes a net SPL/Token-2022 balance change in a confirmed on-chain transaction.
type OnchainTokenDelta struct {
	Mint       string `json:"mint"`
	Decimals   uint8  `json:"decimals"`
	DeltaHuman string `json:"deltaHuman"`
	Symbol     string `json:"symbol,omitempty"`
	LogoURI    string `json:"logoUri,omitempty"`
}

// OnchainTxRecord represents a live on-chain transaction parsed via the wallet's signer-sealed RPC.
type OnchainTxRecord struct {
	Signature        string              `json:"signature"`
	Slot             uint64              `json:"slot"`
	BlockTime        int64               `json:"blockTime"`
	Status           string              `json:"status"` // confirmed | failed
	Error            string              `json:"error,omitempty"`
	FeeLamports      uint64              `json:"feeLamports,string"`
	Direction        string              `json:"direction"` // in | out | swap | self | contract
	SOLDeltaLamports int64               `json:"solDeltaLamports,string"`
	TokenDeltas      []OnchainTokenDelta `json:"tokenDeltas,omitempty"`
	Counterparty     string              `json:"counterparty,omitempty"`
	Cluster          string              `json:"cluster,omitempty"`
}

// RecoveryPackage is an Argon2id + AES-256-GCM encrypted backup safe for Local & VPS portability.
type RecoveryPackage struct {
	Version    int    `json:"version"`
	Format     string `json:"format"`
	WalletID   string `json:"walletId"`
	Role       string `json:"role"`
	PublicKey  string `json:"publicKey"`
	KDF        string `json:"kdf"`
	KDFTime    uint32 `json:"kdfTime"`
	KDFMemory  uint32 `json:"kdfMemory"`
	KDFThreads uint8  `json:"kdfThreads"`
	Salt       []byte `json:"salt"`
	Nonce      []byte `json:"nonce"`
	Ciphertext []byte `json:"ciphertext"`
}

// ValidRole returns true for supported permanent wallet roles.
func ValidRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case RoleVault, RoleTrading, RoleAgent, RoleMining, RoleWatch:
		return true
	default:
		return false
	}
}

// ValidCustody returns true for supported custody backends.
func ValidCustody(c string) bool {
	switch strings.ToLower(strings.TrimSpace(c)) {
	case CustodyNativeSigner, CustodyHardware, CustodyWatch:
		return true
	default:
		return false
	}
}

// DefaultBaselinePolicy returns a strict fail-closed read-only policy for a newly created wallet.
func DefaultBaselinePolicy(role string) WalletPolicy {
	cleanRole := strings.ToLower(strings.TrimSpace(role))
	if !ValidRole(cleanRole) {
		cleanRole = RoleTrading
	}
	p := WalletPolicy{
		Version:      1,
		Role:         cleanRole,
		Frozen:       false,
		ApprovalMode: ApprovalManualReview,
		Operations:   []string{},
		Programs:     []string{},
		Destinations: []string{},
		SOLCap: AssetCap{
			Asset:    "solana:native",
			Symbol:   "SOL",
			Decimals: 9,
		},
		TokenCaps:      []AssetCap{},
		MaxSlippageBps: 50,
	}
	p.PolicyHash = ComputePolicyHash(p)
	return p
}

// DefaultConnections returns zero-authority default connections (all OFF by default).
func DefaultConnections() WalletConnections {
	return WalletConnections{
		AgentIDs:      []string{},
		AllowedVenues: []string{},
		SkillGrants:   []SkillGrant{},
	}
}

// ReadyPolicyForRole applies requested role defaults. Mainnet mining stays inactive
// until the owner approves a verified deployment.
func ReadyPolicyForRole(role, cluster string, maxPerTxLamports, maxDailyLamports uint64) WalletPolicy {
	cleanRole := strings.ToLower(strings.TrimSpace(role))
	if !ValidRole(cleanRole) {
		return DefaultBaselinePolicy(RoleWatch)
	}
	cleanCluster := strings.ToLower(strings.TrimSpace(cluster))
	p := DefaultBaselinePolicy(cleanRole)
	p.AllowAnySwapToken = true
	p.AllowOwnerAnyDestination = true
	p.AllowOwnerCapOverride = true
	p.BlockFreezeAuthority = false
	p.MinReserveLamports = 0
	p.MaxSlippageBps = 2500

	baseProgs := []string{
		SolanaSystemProgram,
		SolanaComputeBudget,
		SolanaTokenProgram,
		SolanaToken2022,
		SolanaATAProgram,
		SolanaMemoProgram,
	}
	jupiterProgs := []string{
		SolanaJupiterV6Program,
		onchain.JupiterTriggerV1,
		onchain.JupiterRecurringV1,
	}
	defiProgs := []string{
		onchain.MeteoraDLMMProgram,
		onchain.MeteoraDAMMProgram,
		onchain.RaydiumCLMMProgram,
		onchain.OrcaWhirlpoolProgram,
		onchain.KaminoLendProgram,
		onchain.JitoStakePoolProgram,
		onchain.MarinadeFinanceProgram,
		onchain.SanctumRouterProgram,
	}

	switch cleanRole {
	case RoleTrading:
		perTx := maxPerTxLamports
		if perTx == 0 {
			perTx = 5_000_000_000 // 5 SOL 1-click quick-trade cap
		}
		daily := maxDailyLamports
		if daily == 0 {
			daily = 25_000_000_000 // 25 SOL daily quick-trade cap
		}
		if daily < perTx {
			perTx = daily
		}
		p.ApprovalMode = ApprovalBoundedAuto
		p.AutoConfirmManual = true
		p.AllowBridgeDeposits = true
		p.SOLCap.MaxPerTxRaw = perTx
		p.SOLCap.MaxDailyRaw = daily
		p.Operations = []string{
			"solana.nativeTransfer",
			"solana.batchNativeTransfer",
			"solana.splTransferChecked",
			"jupiter.swap",
			"jupiter.triggerV1",
			"jupiter.recurringV1",
			DeFiOpDeposit,
			DeFiOpWithdraw,
			DeFiOpClaim,
			DeFiOpStake,
			DeFiOpSupply,
		}
		p.Programs = append(append(append([]string(nil), baseProgs...), jupiterProgs...), defiProgs...)

	case RoleAgent:
		perTx := maxPerTxLamports
		if perTx == 0 {
			perTx = 250_000_000 // 0.25 SOL per bot trade
		}
		daily := maxDailyLamports
		if daily == 0 {
			daily = 1_000_000_000 // 1 SOL daily bot cap
		}
		if daily < perTx {
			perTx = daily
		}
		p.ApprovalMode = ApprovalBoundedAuto
		p.AutoConfirmManual = true
		p.AllowBridgeDeposits = false
		p.SOLCap.MaxPerTxRaw = perTx
		p.SOLCap.MaxDailyRaw = daily
		// Bots are strictly restricted to Swaps & Orders — zero external transfer operations.
		// Human owners may still withdraw via interactive owner step-up (AllowOwnerAnyDestination).
		p.Operations = []string{
			"jupiter.swap",
			"jupiter.triggerV1",
			"jupiter.recurringV1",
		}
		p.Programs = append(append([]string(nil), baseProgs...), jupiterProgs...)

	case RoleMining:
		perTx := maxPerTxLamports
		if perTx == 0 {
			perTx = 500_000_000 // 0.5 SOL per round
		}
		daily := maxDailyLamports
		if daily == 0 {
			daily = 5_000_000_000 // 5 SOL daily mining cap
		}
		if daily < perTx {
			perTx = daily
		}
		if cleanCluster != "devnet" {
			// An RPC selection cannot authorize a Mainnet deployment.
			p = DefaultBaselinePolicy(RoleMining)
			if cleanCluster == "mainnet-beta" {
				p.SOLCap.MaxPerTxRaw, p.SOLCap.MaxDailyRaw = perTx, daily
				p = bindMiningNetwork(p, cleanCluster)
			}
			return p
		}
		p.ApprovalMode = ApprovalBoundedAuto
		p.AutoConfirmManual = true
		p.AllowAnySwapToken = false
		p.AllowBridgeDeposits = false
		p.SOLCap.MaxPerTxRaw = perTx
		p.SOLCap.MaxDailyRaw = daily
		p.Operations = append(AllMiningOperations(), "solana.nativeTransfer", "solana.splTransferChecked")
		p = bindMiningNetwork(p, cleanCluster)
		p.Programs = append(baseProgs, p.Mining.ProgramID)
		p.Mining.AutoClaim = true

	case RoleVault:
		p.ApprovalMode = ApprovalManualReview
		p.AutoConfirmManual = false
		p.AllowBridgeDeposits = false
		p.Operations = []string{
			"solana.nativeTransfer",
			"solana.splTransferChecked",
		}
		p.Programs = append([]string(nil), baseProgs...)
	}

	p = NormalizePolicy(p)
	p.PolicyHash = ComputePolicyHash(p)
	return p
}

// ReadyConnectionsForRole returns default module bindings matching each ready wallet role.
func ReadyConnectionsForRole(role string) WalletConnections {
	cleanRole := strings.ToLower(strings.TrimSpace(role))
	switch cleanRole {
	case RoleTrading:
		return WalletConnections{
			AgentIDs:         []string{},
			AllowTradeManual: true,
			AllowTradeBots:   false,
			AllowedVenues:    []string{"solana"},
			SkillGrants:      []SkillGrant{},
		}
	case RoleAgent:
		return WalletConnections{
			AgentIDs:         []string{"operator", "trading-analyst"},
			AllowTradeManual: true,
			AllowTradeBots:   true,
			AllowedVenues:    []string{"solana"},
			SkillGrants:      []SkillGrant{},
		}
	default:
		return DefaultConnections()
	}
}

// ComputePolicyHash computes a canonical SHA-256 digest of a normalized WalletPolicy.
func ComputePolicyHash(p WalletPolicy) string {
	norm := NormalizePolicy(p)
	norm.PolicyHash = ""
	raw, _ := json.Marshal(norm)
	sum := sha256.Sum256(append([]byte("fased-custody-policy:v1\x00"), raw...))
	return hex.EncodeToString(sum[:])
}

// ComputeConnectionsHash computes a canonical SHA-256 digest of WalletConnections so
// post-prepare revocations of venues, agents, or skill grants invalidate in-flight reviews.
func ComputeConnectionsHash(c WalletConnections) string {
	norm := c
	norm.AgentIDs = uniqueSortedTrimmed(norm.AgentIDs, false)
	norm.AllowedVenues = uniqueSortedTrimmed(norm.AllowedVenues, true)
	if norm.SkillGrants == nil {
		norm.SkillGrants = []SkillGrant{}
	}
	norm.SweepToWalletID = strings.TrimSpace(norm.SweepToWalletID)
	raw, _ := json.Marshal(norm)
	sum := sha256.Sum256(append([]byte("fased-custody-connections:v1\x00"), raw...))
	return hex.EncodeToString(sum[:])
}

// ComputePolicyAndConnectionsDigest binds an atomic policy + connections update into one step-up digest.
func ComputePolicyAndConnectionsDigest(p WalletPolicy, c WalletConnections) string {
	sum := sha256.Sum256([]byte("fased-custody-policy-conn:v1\x00" + ComputePolicyHash(p) + "|" + ComputeConnectionsHash(c)))
	return hex.EncodeToString(sum[:])
}

// NormalizePolicy canonicalizes slices and enforces strict role invariants.
func NormalizePolicy(p WalletPolicy) WalletPolicy {
	out := p
	out.Role = strings.ToLower(strings.TrimSpace(out.Role))
	if out.Version < 1 {
		out.Version = 1
	}
	if out.ApprovalMode == "" {
		out.ApprovalMode = ApprovalManualReview
	}
	// Hard invariant: Watch wallets are strictly read-only. Vault wallets NEVER run
	// autonomous bots/agents or auto-confirm transactions without interactive owner proof
	// (ApprovalManualReview, AutoApproveMaxUSD=0, AutoConfirmManual=false).
	if out.Role == RoleWatch {
		out.ApprovalMode = ApprovalManualReview
		out.AutoApproveMaxUSD = 0
		out.AutoConfirmManual = false
	} else if out.Role == RoleVault {
		out.ApprovalMode = ApprovalManualReview
		out.AutoApproveMaxUSD = 0
		out.AutoConfirmManual = false
	} else if out.ApprovalMode != ApprovalBoundedAuto {
		out.AutoConfirmManual = false
	}
	if out.Operations == nil {
		out.Operations = []string{}
	} else {
		out.Operations = uniqueSortedTrimmed(out.Operations, false)
	}
	if out.Programs == nil {
		out.Programs = []string{}
	} else {
		out.Programs = uniqueSortedTrimmed(out.Programs, false)
	}
	if out.Destinations == nil {
		out.Destinations = []string{}
	} else {
		out.Destinations = uniqueSortedTrimmed(out.Destinations, false)
	}
	if out.SOLCap.Asset == "" {
		out.SOLCap.Asset = "solana:native"
		out.SOLCap.Symbol = "SOL"
		out.SOLCap.Decimals = 9
	}
	if out.SOLCap.MaxDailyRaw > 0 && out.SOLCap.MaxPerTxRaw > out.SOLCap.MaxDailyRaw {
		out.SOLCap.MaxPerTxRaw = out.SOLCap.MaxDailyRaw
	}
	if out.TokenCaps == nil {
		out.TokenCaps = []AssetCap{}
	} else {
		normCaps := make([]AssetCap, len(out.TokenCaps))
		for i, tc := range out.TokenCaps {
			tc.Mint = strings.TrimSpace(tc.Mint)
			tc.Symbol = strings.TrimSpace(tc.Symbol)
			normCaps[i] = tc
		}
		out.TokenCaps = normCaps
	}
	out.FreezeReason = strings.TrimSpace(out.FreezeReason)
	if out.Archived {
		out.Draining = false
	}
	out.Mining = NormalizeMiningPolicy(out.Mining)
	if out.Sweep != nil {
		sp := NormalizeSweepPolicy(*out.Sweep)
		out.Sweep = &sp
	}
	return out
}

// NormalizeSweepPolicy canonicalizes SweepPolicy bounds.
func NormalizeSweepPolicy(s SweepPolicy) SweepPolicy {
	out := s
	out.Destination = strings.TrimSpace(out.Destination)
	if out.SweepPercent == 0 {
		out.SweepPercent = 100
	}
	if out.SweepPercent > 100 {
		out.SweepPercent = 100
	}
	if out.KeepReserveLamports == 0 && out.Enabled {
		out.KeepReserveLamports = 50_000_000 // default 0.05 SOL gas/rent reserve
	}
	if out.SweepTokenMints != nil {
		out.SweepTokenMints = uniqueSortedTrimmed(out.SweepTokenMints, false)
	}
	return out
}

// IsSweepPolicyTighterOrEqual returns true only if next does not introduce or loosen an auto-sweep rule.
func IsSweepPolicyTighterOrEqual(prev, next *SweepPolicy) bool {
	if next == nil || !next.Enabled {
		return true
	}
	if prev == nil || !prev.Enabled {
		return false
	}
	p := NormalizeSweepPolicy(*prev)
	n := NormalizeSweepPolicy(*next)
	if n.Destination != p.Destination {
		return false
	}
	if n.SweepPercent > p.SweepPercent {
		return false
	}
	if n.KeepReserveLamports < p.KeepReserveLamports {
		return false
	}
	if n.TriggerAboveLamports < p.TriggerAboveLamports {
		return false
	}
	if n.SweepTokens && !p.SweepTokens {
		return false
	}
	if n.SweepTokens {
		if len(n.SweepTokenMints) == 0 && len(p.SweepTokenMints) > 0 {
			return false
		}
		if len(p.SweepTokenMints) > 0 && !isSubset(n.SweepTokenMints, p.SweepTokenMints) {
			return false
		}
	}
	return true
}

// BatchManifestItem identifies one prepared signer review bound into a single-batch owner proof.
type BatchManifestItem struct {
	WalletID  string `json:"walletId"`
	ReviewID  string `json:"reviewId"`
	Operation string `json:"operation,omitempty"`
	TxDigest  string `json:"txDigest,omitempty"`
}

// ComputeBatchManifestDigest returns the canonical 64-hex SHA-256 digest binding a batch actor
// to an exact sorted set of prepared (walletId, reviewId, operation, txDigest) items.
func ComputeBatchManifestDigest(actor string, items []BatchManifestItem) string {
	norm := make([]string, 0, len(items))
	for _, it := range items {
		norm = append(norm, strings.TrimSpace(it.WalletID)+"|"+
			strings.TrimSpace(it.ReviewID)+"|"+
			strings.TrimSpace(it.Operation)+"|"+
			strings.ToLower(strings.TrimSpace(it.TxDigest)))
	}
	slices.Sort(norm)
	payload := "fased-custody-batch:v1\x00" + strings.TrimSpace(actor) + "\x00" + strings.Join(norm, "\n")
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// ValidateWalletPolicyNumbers rejects negative, NaN, Inf, or out-of-range numeric/timestamp policy fields.
func ValidateWalletPolicyNumbers(p WalletPolicy) error {
	if math.IsNaN(p.AutoApproveMaxUSD) || math.IsInf(p.AutoApproveMaxUSD, 0) || p.AutoApproveMaxUSD < 0 {
		return fmt.Errorf("%w: autoApproveMaxUsd must be a finite non-negative number", ErrPolicyDenied)
	}
	if math.IsNaN(p.DailyLossCapUSD) || math.IsInf(p.DailyLossCapUSD, 0) || p.DailyLossCapUSD < 0 {
		return fmt.Errorf("%w: dailyLossCapUsd must be a finite non-negative number", ErrPolicyDenied)
	}
	if math.IsNaN(p.MaxDailyUSD) || math.IsInf(p.MaxDailyUSD, 0) || p.MaxDailyUSD < 0 {
		return fmt.Errorf("%w: maxDailyUsd must be a finite non-negative number", ErrPolicyDenied)
	}
	if math.IsNaN(p.MaxWeeklyUSD) || math.IsInf(p.MaxWeeklyUSD, 0) || p.MaxWeeklyUSD < 0 {
		return fmt.Errorf("%w: maxWeeklyUsd must be a finite non-negative number", ErrPolicyDenied)
	}
	if math.IsNaN(p.MinOrganicScore) || math.IsInf(p.MinOrganicScore, 0) || p.MinOrganicScore < 0 || p.MinOrganicScore > 100 {
		return fmt.Errorf("%w: minOrganicScore must be a finite number between 0 and 100", ErrPolicyDenied)
	}
	if p.ExpiresAt < 0 {
		return fmt.Errorf("%w: expiresAt must be non-negative", ErrPolicyDenied)
	}
	if p.MaxSlippageBps > 5000 {
		return fmt.Errorf("%w: maxSlippageBps cannot exceed 5000 (50%%)", ErrPolicyDenied)
	}
	if p.SOLCap.Decimals > 18 {
		return fmt.Errorf("%w: invalid SOL decimals %d", ErrPolicyDenied, p.SOLCap.Decimals)
	}
	return nil
}

// IsPolicyTighterOrEqual returns true when next never expands authority relative to prev.
func IsPolicyTighterOrEqual(prevRaw, nextRaw WalletPolicy) bool {
	if ValidateWalletPolicyNumbers(nextRaw) != nil {
		return false
	}
	prev := NormalizePolicy(prevRaw)
	next := NormalizePolicy(nextRaw)
	if ValidateWalletPolicyNumbers(next) != nil {
		return false
	}
	if prev.Role != next.Role {
		return false
	}
	if prev.Frozen && !next.Frozen {
		return false
	}
	if prev.Draining && !next.Draining && !next.Archived {
		return false
	}
	if prev.Archived && !next.Archived {
		return false
	}
	if approvalRank(next.ApprovalMode) > approvalRank(prev.ApprovalMode) {
		return false
	}
	if next.AutoApproveMaxUSD > prev.AutoApproveMaxUSD {
		return false
	}
	if !prev.AutoConfirmManual && next.AutoConfirmManual {
		return false
	}
	if !isSubset(next.Operations, prev.Operations) {
		return false
	}
	if !isSubset(next.Programs, prev.Programs) {
		return false
	}
	if !isSubset(next.Destinations, prev.Destinations) {
		return false
	}
	if next.SOLCap.MaxPerTxRaw > prev.SOLCap.MaxPerTxRaw || next.SOLCap.MaxDailyRaw > prev.SOLCap.MaxDailyRaw {
		return false
	}
	prevTokens := map[string]AssetCap{}
	nextTokens := map[string]AssetCap{}
	for _, tc := range prev.TokenCaps {
		prevTokens[strings.TrimSpace(tc.Mint)] = tc
	}
	for _, tc := range next.TokenCaps {
		mint := strings.TrimSpace(tc.Mint)
		nextTokens[mint] = tc
		ptc, ok := prevTokens[mint]
		if !ok {
			return false
		}
		if tc.Decimals != ptc.Decimals {
			return false
		}
		if tc.MaxPerTxRaw > ptc.MaxPerTxRaw || tc.MaxDailyRaw > ptc.MaxDailyRaw {
			return false
		}
	}
	// Deleting a restrictive per-mint cap while swap/USD spending remains permitted widens spend on that mint.
	if next.AllowAnySwapToken || next.MaxDailyUSD > 0 {
		for mint := range prevTokens {
			if _, ok := nextTokens[mint]; !ok {
				return false
			}
		}
	}
	if next.MaxSlippageBps > prev.MaxSlippageBps {
		return false
	}
	if prev.DailyLossCapUSD > 0 && (next.DailyLossCapUSD == 0 || next.DailyLossCapUSD > prev.DailyLossCapUSD) {
		return false
	}
	if prev.MinReserveLamports > 0 && next.MinReserveLamports < prev.MinReserveLamports {
		return false
	}
	if prev.MinPerTxLamports > 0 && next.MinPerTxLamports < prev.MinPerTxLamports {
		return false
	}
	if prev.MaxDailyUSD > 0 && (next.MaxDailyUSD == 0 || next.MaxDailyUSD > prev.MaxDailyUSD) {
		return false
	}
	if prev.MaxWeeklyUSD > 0 && (next.MaxWeeklyUSD == 0 || next.MaxWeeklyUSD > prev.MaxWeeklyUSD) {
		return false
	}
	if prev.MaxTxPerHour > 0 && (next.MaxTxPerHour == 0 || next.MaxTxPerHour > prev.MaxTxPerHour) {
		return false
	}
	if prev.MaxTxPerDay > 0 && (next.MaxTxPerDay == 0 || next.MaxTxPerDay > prev.MaxTxPerDay) {
		return false
	}
	if prev.BlockFreezeAuthority && !next.BlockFreezeAuthority {
		return false
	}
	if !prev.AllowAnySwapToken && next.AllowAnySwapToken {
		return false
	}
	if !prev.AllowBridgeDeposits && next.AllowBridgeDeposits {
		return false
	}
	if !prev.AllowOwnerAnyDestination && next.AllowOwnerAnyDestination {
		return false
	}
	if !prev.AllowOwnerCapOverride && next.AllowOwnerCapOverride {
		return false
	}
	if next.MinOrganicScore < prev.MinOrganicScore {
		return false
	}
	if prev.ExpiresAt > 0 && (next.ExpiresAt == 0 || next.ExpiresAt > prev.ExpiresAt) {
		return false
	}
	if !IsMiningPolicyTighterOrEqual(prev.Mining, next.Mining) {
		return false
	}
	if !IsSweepPolicyTighterOrEqual(prev.Sweep, next.Sweep) {
		return false
	}
	return true
}

func isOwnerInteractiveActor(op, actor string) bool {
	actorClean := strings.TrimSpace(actor)
	return actorClean == "owner" ||
		(op == "jupiter.triggerV1" && (actorClean == "owner:jupiter-trigger-v1-create" || actorClean == "owner:jupiter-trigger-v1-cancel")) ||
		(op == "jupiter.recurringV1" && (actorClean == "owner:jupiter-recurring-v1-create" || actorClean == "owner:jupiter-recurring-v1-cancel"))
}

// AllowInteractiveAutoExecution returns true when an interactive owner UI click
// (IsBotOrAuto == false, actor == "owner" or verified Jupiter order owner actor) may execute
// without a per-tx password/passkey popup because the owner explicitly enabled AutoConfirmManual
// within signer-enforced caps. Autonomous bots/agents, Watch wallets, Vault wallets, external
// transfers, over-cap owner actions, Bridge deposits, and unverified external raw DeFi transactions NEVER match.
func AllowInteractiveAutoExecution(w WalletPublic, rev WalletReview, actor string) bool {
	if w.Custody != CustodyNativeSigner || w.Policy.Frozen || w.Role == RoleWatch || w.Role == RoleVault {
		return false
	}
	isJupiterOrderOp := rev.Operation == "jupiter.triggerV1" || rev.Operation == "jupiter.recurringV1"
	if rev.IsBotOrAuto || !isOwnerInteractiveActor(rev.Operation, actor) {
		return false
	}
	// External transfers, over-cap owner overrides, bridge deposits, and non-Jupiter externally-supplied
	// raw DeFi transactions ALWAYS require explicit interactive owner password/passkey step-up.
	if rev.IsExternalTransfer || rev.ExceedsAutoCap || rev.AllowBridgeDeposit || (rev.HasExternalRawTx && !isJupiterOrderOp) {
		return false
	}
	if !w.Policy.AutoConfirmManual {
		return false
	}
	if !rev.matchesWallet(w) {
		return false
	}
	if w.Policy.ApprovalMode != ApprovalBoundedAuto {
		return false
	}
	if w.Policy.DailyLossCapUSD > 0 && rev.EstimatedUSD > w.Policy.DailyLossCapUSD {
		return false
	}
	if isMiningOperation(rev.Operation) {
		normM := NormalizeMiningPolicy(w.Policy.Mining)
		if normM == nil {
			return false
		}
		if normM.Cluster == "mainnet-beta" && (!normM.AllowMainnet || normM.ProgramID == "" || rev.MiningCluster != "mainnet-beta") {
			return false
		}
		if rev.Operation == MiningOpCommit {
			if normM.MaxSOLPerRoundLamport == 0 || rev.AmountRaw > normM.MaxSOLPerRoundLamport {
				return false
			}
		}
	}
	// Enforce AutoApproveMaxUSD when configured (or on legacy policies without AllowOwnerCapOverride).
	// Clean ready policies (AllowOwnerCapOverride=true, AutoApproveMaxUSD=0) use SOLCap directly via !rev.ExceedsAutoCap.
	isZeroValueClaim := rev.AmountRaw == 0 && (isMiningOperation(rev.Operation) || rev.Operation == "solana.closeTokenAccount" || rev.Operation == "solana.batchCloseTokenAccount" || rev.Operation == DeFiOpClaim || rev.Operation == DeFiOpWithdraw || isJupiterOrderOp)
	if !isZeroValueClaim {
		if w.Policy.AutoApproveMaxUSD > 0 {
			if rev.EstimatedUSD <= 0 || rev.EstimatedUSD > w.Policy.AutoApproveMaxUSD {
				return false
			}
		} else if !w.Policy.AllowOwnerCapOverride {
			return false
		} else if rev.Operation == "jupiter.swap" {
			// A SOL fee allowance alone cannot authorize spending a different token.
			cap := w.Policy.SOLCap
			if rev.Mint != onchain.SOL {
				tc, ok := findTokenCap(w.Policy.TokenCaps, rev.Mint)
				if !ok {
					return false
				}
				cap.MaxPerTxRaw, cap.MaxDailyRaw = tc.MaxPerTxRaw, tc.MaxDailyRaw
			}
			if rev.AmountRaw == 0 || rev.AmountRaw > cap.MaxPerTxRaw || rev.AmountRaw > cap.MaxDailyRaw {
				return false
			}
		}
	}
	return true
}

// ComputeWalletCapabilities derives composable capability tags ("mine", "trade", "tasks", "vault", "watch")
// while strictly preserving Hardware Vault manual-only and Watch read-only invariants.
func ComputeWalletCapabilities(w WalletPublic) []string {
	if w.Custody == CustodyWatch || w.Role == RoleWatch {
		return []string{"watch"}
	}
	caps := make([]string, 0, 4)
	add := func(c string) {
		if !slices.Contains(caps, c) {
			caps = append(caps, c)
		}
	}
	switch w.Role {
	case RoleVault:
		add("vault")
		if w.Connections.AllowTradeManual {
			add("trade")
		}
	case RoleMining:
		add("mine")
		if w.MiningConfigured() && w.Policy.ApprovalMode != ApprovalManualReview {
			add("tasks")
		}
	case RoleTrading:
		add("trade")
		if w.Connections.AllowTradeBots || len(w.Connections.AgentIDs) > 0 || w.Connections.DefaultAgentWallet {
			add("tasks")
		}
	case RoleAgent:
		add("tasks")
		add("trade")
	default:
		add(w.Role)
	}
	if w.Custody == CustodyHardware {
		// Hard invariant: hardware vaults never carry autonomous tasks or mining capabilities.
		filtered := make([]string, 0, len(caps))
		for _, c := range caps {
			if c == "vault" || c == "trade" {
				filtered = append(filtered, c)
			}
		}
		if len(filtered) == 0 {
			return []string{"vault"}
		}
		return filtered
	}
	return caps
}

// ValidateConnectionsForRole enforces strict isolation between Vault/Watch and autonomous modules.
func ValidateConnectionsForRole(role string, conn WalletConnections) (WalletConnections, error) {
	out := conn
	out.AgentIDs = uniqueSortedTrimmed(out.AgentIDs, false)
	out.AllowedVenues = uniqueSortedTrimmed(out.AllowedVenues, true)
	if out.SkillGrants == nil {
		out.SkillGrants = []SkillGrant{}
	}
	out.SweepToWalletID = strings.TrimSpace(out.SweepToWalletID)
	switch role {
	case RoleWatch:
		if len(out.AgentIDs) > 0 || out.DefaultAgentWallet || out.AllowTradeManual || out.AllowTradeBots || len(out.AllowedVenues) > 0 || len(out.SkillGrants) > 0 {
			return WalletConnections{}, fmt.Errorf("%w: watch-only wallet cannot be connected to agents, bots, or trading", ErrRoleDenied)
		}
	case RoleVault:
		if len(out.AgentIDs) > 0 || out.DefaultAgentWallet || out.AllowTradeBots || len(out.SkillGrants) > 0 {
			return WalletConnections{}, fmt.Errorf("%w: vault wallet cannot be assigned to autonomous agents, bots, or skills", ErrRoleDenied)
		}
	case RoleMining:
		if len(out.AgentIDs) > 0 || out.DefaultAgentWallet || out.AllowTradeManual || out.AllowTradeBots {
			return WalletConnections{}, fmt.Errorf("%w: mining wallet cannot enter generic agent or trading routing", ErrRoleDenied)
		}
	}
	return out, nil
}

func approvalRank(mode string) int {
	switch mode {
	case ApprovalManualReview:
		return 0
	case ApprovalSemiAuto:
		return 1
	case ApprovalBoundedAuto:
		return 2
	default:
		return 0
	}
}

func isSubset(sub, sup []string) bool {
	set := make(map[string]bool, len(sup))
	for _, s := range sup {
		set[s] = true
	}
	for _, s := range sub {
		if !set[s] {
			return false
		}
	}
	return true
}

func uniqueSortedTrimmed(src []string, lower bool) []string {
	seen := make(map[string]bool, len(src))
	out := make([]string, 0, len(src))
	for _, item := range src {
		v := strings.TrimSpace(item)
		if lower {
			v = strings.ToLower(v)
		}
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}
