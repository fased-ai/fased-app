package custody

import (
	"context"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// Backend defines the typed boundary implemented both by the in-process custody *Service
// and the out-of-process Unix socket *SocketClient. Neither interface ever exposes raw keys.
type Backend interface {
	Close() error
	VerifyAuditChain(ctx context.Context) (int, error)
	SecurityStatus(ctx context.Context) (SecurityStatus, error)
	GetVaultLockStatus(ctx context.Context) (VaultLockStatus, error)
	LockVault(ctx context.Context, reason, actor string) (VaultLockStatus, error)
	UnlockVault(ctx context.Context, password string) (VaultLockStatus, error)
	SetIdleLockMinutes(ctx context.Context, minutes int, actor string) (VaultLockStatus, error)
	HasOwnerAuth(ctx context.Context) (bool, error)
	ConfigureOwnerAuth(ctx context.Context, password string) error
	AuthorizeOwnerAction(ctx context.Context, password, action, walletID string) (string, time.Time, error)
	AuthorizeOwnerActionBound(ctx context.Context, password, action, walletID, bindingDigest string) (string, time.Time, error)
	ListOwnerPasskeys(ctx context.Context) ([]OwnerPasskey, error)
	DeleteOwnerPasskey(ctx context.Context, credentialID string) (bool, error)
	BeginPasskeyRegistration(ctx context.Context, rpID, origin, label string) (PasskeyRegisterOptions, error)
	FinishPasskeyRegistration(ctx context.Context, req PasskeyRegisterFinishRequest) (OwnerPasskey, error)
	BeginPasskeyAssertion(ctx context.Context, rpID, origin, action, walletID, bindingDigest string) (PasskeyAssertOptions, error)
	FinishPasskeyAssertion(ctx context.Context, req PasskeyAssertFinishRequest) (proof string, expiresAt time.Time, action string, walletID string, bindingDigest string, err error)
	ListWallets(ctx context.Context) ([]WalletPublic, error)
	GetWallet(ctx context.Context, idOrHandle string) (WalletPublic, error)
	ResolveWallet(ctx context.Context, sel WalletSelector) (WalletPublic, error)
	CreateNativeWallet(ctx context.Context, name, role, primaryRPCURL string) (WalletPublic, error)
	CreateNativeWalletCluster(ctx context.Context, namePrefix string, count int, role, primaryRPCURL string, policyTmpl ...ClusterPolicyTemplate) (rootID string, wallets []WalletPublic, err error)
	DeriveNextClusterWallet(ctx context.Context, hdRootID, name, role, primaryRPCURL string, policyTmpl ...ClusterPolicyTemplate) (WalletPublic, error)
	ExportEncryptedHDRootRecovery(ctx context.Context, hdRootID, passphrase, actor string) ([]byte, string, error)
	ImportEncryptedHDRootRecovery(ctx context.Context, archiveRaw []byte, passphrase, namePrefix string, count int, role, primaryRPCURL string) (rootID string, wallets []WalletPublic, err error)
	RegisterHyperliquidAgentKey(ctx context.Context, req HyperliquidKeyRegisterRequest) (HyperliquidKeyPublic, error)
	ListHyperliquidAgentKeys(ctx context.Context) ([]HyperliquidKeyPublic, error)
	DeleteHyperliquidAgentKey(ctx context.Context, accountID string) (bool, error)
	SignHyperliquidOrder(ctx context.Context, accountID string, intent venuecrypto.HyperliquidOrderIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error)
	SignHyperliquidCancel(ctx context.Context, accountID string, intent venuecrypto.HyperliquidCancelIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error)
	SignHyperliquidUpdateLeverage(ctx context.Context, accountID string, intent venuecrypto.HyperliquidUpdateLeverageIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error)
	AttachExternalWallet(ctx context.Context, custodyMode, name, role, publicKeyB58, primaryRPCURL string) (WalletPublic, error)
	UpdatePolicy(ctx context.Context, walletID string, next WalletPolicy, confirmLoosen bool, expectedPolicyHash, actor string) (WalletPublic, error)
	SetFreeze(ctx context.Context, walletID string, frozen bool, reason, actor string) (WalletPublic, error)
	GetGlobalFreeze(ctx context.Context) (GlobalFreezeState, error)
	SetGlobalFreeze(ctx context.Context, active bool, reason, actor string) (GlobalFreezeState, error)
	UpdateConnections(ctx context.Context, walletID string, next WalletConnections, actor string) (WalletPublic, error)
	GetDefaultRPC(ctx context.Context) (WalletRPCStatus, error)
	SetDefaultRPC(ctx context.Context, primaryURL, fallbackURL, actor string) (WalletRPCStatus, error)
	SetWalletRPC(ctx context.Context, walletID, primaryURL, fallbackURL, actor string) (WalletPublic, error)
	DeleteWallet(ctx context.Context, walletID string) (bool, error)
	FetchBalance(ctx context.Context, walletID string) (BalanceResult, error)
	FetchClosableTokenAccounts(ctx context.Context, walletID string) ([]TokenBalance, error)
	FetchWalletHistory(ctx context.Context, walletID string, limit int) ([]OnchainTxRecord, error)
	FetchWalletHistoryPage(ctx context.Context, walletID string, limit int, beforeSig string) ([]OnchainTxRecord, error)
	ListLedgerEntries(ctx context.Context, walletID string, limit int, beforeCreatedAt int64, beforeID string) ([]LedgerEntry, error)
	PlanWalletSweep(ctx context.Context, walletID string) (SweepPlan, error)
	ReadWalletAccountsRPC(ctx context.Context, walletID string, addrs []string) (WalletAccountsRPCResult, error)
	ReadWalletAccountsSlicedRPC(ctx context.Context, walletID string, addrs []string, offset, length int) (WalletAccountsRPCResult, error)
	ReadDefaultSolanaAccountsSlicedRPC(ctx context.Context, addrs []string, offset, length int) (WalletAccountsRPCResult, error)
	ReadWalletRecentBlockhashRPC(ctx context.Context, walletID string) (blockhash [32]byte, lastValidHeight uint64, err error)
	ReadWalletAddressSignaturesRPC(ctx context.Context, walletID, cluster, addr string, limit int) ([]SolanaSignatureSummary, error)
	ReadWalletTxBalanceDeltasRPC(ctx context.Context, walletID, cluster, txSig, ownerPubkey string) (TxBalanceDeltas, error)
	SetVerifiedMiningManifest(ctx context.Context, rawEnvelope []byte) (onchain.WENMiningVerifiedManifest, error)
	GetVerifiedMiningManifest(ctx context.Context) (*onchain.WENMiningVerifiedManifest, error)
	PrepareReview(ctx context.Context, req PrepareReviewRequest) (WalletReview, error)
	GetReview(ctx context.Context, walletID, reviewID string) (WalletReview, error)
	ExecuteNativeReview(ctx context.Context, walletID, reviewID, actor string) (LedgerEntry, error)
	SubmitHardwareSignedReview(ctx context.Context, walletID, reviewID, signedTxB64, actor string) (LedgerEntry, error)
	SignOwnershipProof(ctx context.Context, walletID, tier, nonce, issuer string) (OwnershipProof, error)
	ReconcileLedgerEntry(ctx context.Context, walletID, entryID string) (LedgerEntry, error)
	ReconcileWalletPending(ctx context.Context, walletID string) ([]LedgerEntry, error)
	ListActivity(ctx context.Context, walletID string) (reviews []WalletReview, ledger []LedgerEntry, audit []AuditEntry, err error)
	ExportEncryptedRecovery(ctx context.Context, walletID, passphrase, actor string) ([]byte, string, error)
	ImportEncryptedRecovery(ctx context.Context, archiveRaw []byte, passphrase, name, role, primaryRPCURL string) (WalletPublic, error)
}

var (
	_ Backend = (*Service)(nil)
	_ Backend = (*SocketClient)(nil)
)
