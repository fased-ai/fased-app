package custody

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/vault"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	EVMCustodyNativeSigner = "native_signer"
	EVMCustodyWatchOnly    = "watch_only"

	EVMRoleTrading = "trading"
	EVMRoleVault   = "vault"
	EVMRoleWatch   = "watch"

	evmRecoveryFormat    = "fased-evm-v1"
	defaultPublicEVMRPC  = "https://ethereum-rpc.publicnode.com"
	defaultPublicEVMHost = "ethereum-rpc.publicnode.com"
)

// ValidEVMRole reports whether an EVM wallet role is supported.
func ValidEVMRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case EVMRoleTrading, EVMRoleVault, EVMRoleWatch:
		return true
	default:
		return false
	}
}

// EVMAssetCap configures per-transaction and daily raw-unit caps for an ERC-20 token contract.
type EVMAssetCap struct {
	Contract    string `json:"contract"`
	Symbol      string `json:"symbol,omitempty"`
	Decimals    int    `json:"decimals,omitempty"`
	MaxPerTxRaw string `json:"maxPerTxRaw"`
	MaxDailyRaw string `json:"maxDailyRaw"`
}

// EVMPolicy governs spend caps, agent permissions, and auto-sweep on an EVM wallet.
type EVMPolicy struct {
	ApprovalMode      string        `json:"approvalMode"`
	MaxPerTxWei       string        `json:"maxPerTxWei"`
	MaxDailyWei       string        `json:"maxDailyWei"`
	MinReserveWei     string        `json:"minReserveWei"`
	AllowAgents       bool          `json:"allowAgents"`
	AllowedRecipients []string      `json:"allowedRecipients,omitempty"`
	TokenCaps         []EVMAssetCap `json:"tokenCaps,omitempty"`
	Frozen            bool          `json:"frozen"`
	Archived          bool          `json:"archived,omitempty"`
	SweepDestination  string        `json:"sweepDestination,omitempty"`
	SweepTriggerWei   string        `json:"sweepTriggerWei,omitempty"`
	SweepKeepReserve  string        `json:"sweepKeepReserveWei,omitempty"`
}

// EVMRPCStatus contains sanitized EVM JSON-RPC metadata (never secrets or query params).
type EVMRPCStatus struct {
	Configured      bool   `json:"configured"`
	UsingDefaultRPC bool   `json:"usingDefaultRpc"`
	Host            string `json:"host"`
	ChainID         uint64 `json:"chainId"`
	NetworkName     string `json:"networkName"`
	LatencyMs       int64  `json:"latencyMs,omitempty"`
	LastCheckedAt   int64  `json:"lastCheckedAt,omitempty"`
	LastError       string `json:"lastError,omitempty"`
}

// EVMWalletPublic contains sanitized EVM wallet metadata exposed to Core and Web UI.
type EVMWalletPublic struct {
	ID            string       `json:"id"`
	Handle        string       `json:"handle"`
	Name          string       `json:"name"`
	Custody       string       `json:"custody"`
	Role          string       `json:"role"`
	Address       string       `json:"address"`
	Policy        EVMPolicy    `json:"policy"`
	RPC           EVMRPCStatus `json:"rpc"`
	DayUTC        string       `json:"dayUtc,omitempty"`
	DailySpentWei string       `json:"dailySpentWei,omitempty"`
	DailyTxCount  int          `json:"dailyTxCount,omitempty"`
	CreatedAt     int64        `json:"createdAt"`
	UpdatedAt     int64        `json:"updatedAt"`
}

// EVMTokenBalance represents an ERC-20 balance on an EVM wallet.
type EVMTokenBalance struct {
	Contract string `json:"contract"`
	Symbol   string `json:"symbol"`
	Decimals int    `json:"decimals"`
	Raw      string `json:"raw"`
	UI       string `json:"ui"`
}

// EVMBalanceResult contains native ETH/gas coin + requested ERC-20 balances.
type EVMBalanceResult struct {
	WalletID    string            `json:"walletId"`
	Address     string            `json:"address"`
	ChainID     uint64            `json:"chainId"`
	NetworkName string            `json:"networkName"`
	RPCHost     string            `json:"rpcHost,omitempty"`
	BalanceWei  string            `json:"balanceWei"`
	BalanceETH  string            `json:"balanceEth"`
	Tokens      []EVMTokenBalance `json:"tokens"`
	LatencyMs   int64             `json:"latencyMs"`
	FetchedAt   int64             `json:"fetchedAt"`
}

// EVMCreateWalletRequest defines parameters for generating an EVM wallet inside signer custody.
type EVMCreateWalletRequest struct {
	Name          string `json:"name"`
	Role          string `json:"role"`
	PrimaryRPCURL string `json:"primaryRpcUrl"`
	AllowAgents   *bool  `json:"allowAgents,omitempty"`
}

// EVMAttachWatchRequest defines parameters for attaching an EVM watch-only address.
type EVMAttachWatchRequest struct {
	Name          string `json:"name"`
	Address       string `json:"address"`
	PrimaryRPCURL string `json:"primaryRpcUrl"`
}

// EVMSendRequest defines a native ETH or ERC-20 transfer initiated by the owner.
type EVMSendRequest struct {
	ChainID         uint64 `json:"chainId,omitempty"`
	To              string `json:"to"`
	AmountEth       string `json:"amountEth,omitempty"`
	AmountWei       string `json:"amountWei,omitempty"`
	TokenContract   string `json:"tokenContract,omitempty"`
	TokenSymbol     string `json:"tokenSymbol,omitempty"`
	Decimals        int    `json:"decimals,omitempty"`
	GasLimit        uint64 `json:"gasLimit,omitempty"`
	MaxPriorityWei  string `json:"maxPriorityWei,omitempty"`
	MaxFeePerGasWei string `json:"maxFeePerGasWei,omitempty"`
	DryRun          bool   `json:"dryRun,omitempty"`
}

// EVMLedgerEntry records an EVM transaction signed/broadcast by the signer.
type EVMLedgerEntry struct {
	ID          string `json:"id"`
	WalletID    string `json:"walletId"`
	ChainID     uint64 `json:"chainId"`
	RPCHost     string `json:"rpcHost,omitempty"`
	TxHash      string `json:"txHash"`
	ToAddress   string `json:"toAddress"`
	AssetSymbol string `json:"assetSymbol"`
	AmountRaw   string `json:"amountRaw"`
	Kind        string `json:"kind"`
	State       string `json:"state"`
	ErrorMsg    string `json:"errorMsg,omitempty"`
	CreatedAt   int64  `json:"createdAt"`
}

func evmRPCHostLabel(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	if u, err := url.Parse(trimmed); err == nil && u.Hostname() != "" {
		return strings.ToLower(u.Hostname())
	}
	return ""
}

// EVMRawKeyExport holds sensitive secp256k1 private key hex for local owner backup only.
type EVMRawKeyExport struct {
	WalletID      string `json:"walletId"`
	Address       string `json:"address"`
	PrivateKeyHex string `json:"privateKeyHex"`
}

// EVMRecoveryPackage stores an Argon2id+AES-GCM encrypted EVM private key backup.
type EVMRecoveryPackage struct {
	Version    int    `json:"version"`
	Format     string `json:"format"`
	WalletID   string `json:"walletId"`
	Role       string `json:"role"`
	Address    string `json:"address"`
	KDF        string `json:"kdf"`
	KDFTime    uint32 `json:"kdfTime"`
	KDFMemory  uint32 `json:"kdfMemory"`
	KDFThreads uint8  `json:"kdfThreads"`
	Salt       []byte `json:"salt"`
	Nonce      []byte `json:"nonce"`
	Ciphertext []byte `json:"ciphertext"`
}

// EVMSignTypedDataRequest contains an EIP-712 domain, explicit primaryType, and 32-byte struct hash to sign.
type EVMSignTypedDataRequest struct {
	Domain        venuecrypto.EIP712Domain `json:"domain"`
	PrimaryType   string                   `json:"primaryType,omitempty"`
	StructHashHex string                   `json:"structHashHex"`
}

const (
	MaxEVMGasLimit     uint64 = 1_500_000
	MinEVMGasLimit     uint64 = 21_000
	MaxEVMFeePerGasWei int64  = 5_000_000_000_000 // 5,000 gwei hard safety ceiling
)

// ComputeEVMPolicyHash computes a canonical SHA-256 digest of a normalized EVMPolicy.
func ComputeEVMPolicyHash(role string, p EVMPolicy) string {
	norm, err := NormalizeEVMPolicy(role, p)
	if err != nil {
		norm = p
	}
	raw, _ := json.Marshal(norm)
	sum := sha256.Sum256(append([]byte("fased-custody-evm-policy:v1\x00"), raw...))
	return hex.EncodeToString(sum[:])
}

// EVMSendProofDigest binds an "evm-send" owner proof to exact transfer/gas parameters.
func EVMSendProofDigest(walletID string, req EVMSendRequest) string {
	payload := strings.Join([]string{
		"fased-custody-evm-send:v1",
		strings.TrimSpace(walletID),
		strconv.FormatUint(req.ChainID, 10),
		strings.ToLower(strings.TrimSpace(req.To)),
		strings.ToLower(strings.TrimSpace(req.TokenContract)),
		strings.TrimSpace(req.AmountEth),
		strings.TrimSpace(req.AmountWei),
		strconv.Itoa(req.Decimals),
		strconv.FormatUint(req.GasLimit, 10),
		strings.TrimSpace(req.MaxFeePerGasWei),
		strings.TrimSpace(req.MaxPriorityWei),
	}, "|")
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// EVMSignTypedDataProofDigest binds an "evm-sign" owner proof to exact EIP-712 domain, primaryType, and structHash.
func EVMSignTypedDataProofDigest(walletID string, req EVMSignTypedDataRequest) string {
	cid := "0"
	if req.Domain.ChainID != nil {
		cid = req.Domain.ChainID.String()
	}
	sh := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(req.StructHashHex), "0x"))
	payload := strings.Join([]string{
		"fased-custody-evm-sign:v1",
		strings.TrimSpace(walletID),
		strings.TrimSpace(req.Domain.Name),
		strings.TrimSpace(req.Domain.Version),
		cid,
		strings.ToLower(strings.TrimSpace(req.Domain.VerifyingContract)),
		strings.TrimSpace(req.PrimaryType),
		sh,
	}, "|")
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// PolymarketApproveProofDigest binds a "polymarket-approve" owner proof to exact network and approval bounds.
func PolymarketApproveProofDigest(walletID string, req PolymarketApprovalRequest) string {
	incNeg := true
	if req.IncludeNegRisk != nil {
		incNeg = *req.IncludeNegRisk
	}
	maxUSD := req.MaxApprovalUSD
	if math.IsNaN(maxUSD) || math.IsInf(maxUSD, 0) || maxUSD < 0 {
		maxUSD = 0
	}
	payload := strings.Join([]string{
		"fased-custody-polymarket-approve:v1",
		strings.TrimSpace(walletID),
		strings.ToLower(strings.TrimSpace(req.Network)),
		strconv.FormatBool(incNeg),
		strconv.FormatFloat(maxUSD, 'f', 6, 64),
	}, "|")
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// PolymarketRedeemProofDigest binds a "polymarket-redeem" owner proof to exact condition and outcome amounts.
func PolymarketRedeemProofDigest(walletID string, req PolymarketRedeemRequest) string {
	payload := strings.Join([]string{
		"fased-custody-polymarket-redeem:v1",
		strings.TrimSpace(walletID),
		strings.ToLower(strings.TrimSpace(req.Network)),
		strings.ToLower(strings.TrimSpace(req.ConditionID)),
		strconv.FormatBool(req.NegRisk),
		strings.TrimSpace(req.YesAmountAtoms),
		strings.TrimSpace(req.NoAmountAtoms),
	}, "|")
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// ValidateAllowedEVMTypedData enforces an explicit allowlist of EIP-712 domains, pinned contracts,
// chain IDs, and primaryTypes so SignEVMTypedData can NEVER act as an arbitrary Permit/Permit2/Seaport signing oracle.
func ValidateAllowedEVMTypedData(domain venuecrypto.EIP712Domain, primaryType string) error {
	if domain.HasSalt {
		return fmt.Errorf("%w: salted EIP-712 domains are not allowlisted", ErrPolicyDenied)
	}
	if domain.ChainID == nil || !domain.ChainID.IsUint64() || domain.ChainID.Uint64() == 0 {
		return fmt.Errorf("%w: EIP-712 domain requires an explicit positive chainId", ErrPolicyDenied)
	}
	cid := domain.ChainID.Uint64()
	name := strings.TrimSpace(domain.Name)
	version := strings.TrimSpace(domain.Version)
	vc := strings.TrimSpace(domain.VerifyingContract)
	pt := strings.TrimSpace(primaryType)

	switch {
	case name == "HyperliquidSignTransaction" && version == "1":
		if cid != 42161 && cid != 421614 {
			return fmt.Errorf("%w: HyperliquidSignTransaction chainId %d is not allowlisted", ErrPolicyDenied, cid)
		}
		if !strings.EqualFold(vc, "0x0000000000000000000000000000000000000000") {
			return fmt.Errorf("%w: HyperliquidSignTransaction verifyingContract %q is not allowlisted", ErrPolicyDenied, vc)
		}
		switch pt {
		case "HyperliquidTransaction:ApproveBuilderFee",
			"HyperliquidTransaction:UsdClassTransfer",
			"HyperliquidTransaction:ApproveAgent",
			"HyperliquidTransaction:Withdraw":
			return nil
		default:
			return fmt.Errorf("%w: HyperliquidSignTransaction primaryType %q is not allowlisted", ErrPolicyDenied, pt)
		}

	case name == "ClobAuthDomain" && version == "1":
		if cid != 137 && cid != 80002 {
			return fmt.Errorf("%w: ClobAuthDomain chainId %d is not allowlisted", ErrPolicyDenied, cid)
		}
		if vc != "" {
			return fmt.Errorf("%w: ClobAuthDomain must not carry a verifyingContract", ErrPolicyDenied)
		}
		if pt != "ClobAuth" {
			return fmt.Errorf("%w: ClobAuthDomain primaryType %q is not allowlisted", ErrPolicyDenied, pt)
		}
		return nil

	case name == "Polymarket CTF Exchange" && version == "1":
		if pt != "Order" {
			return fmt.Errorf("%w: Polymarket CTF Exchange primaryType %q is not allowlisted", ErrPolicyDenied, pt)
		}
		validContract := false
		switch cid {
		case 137:
			validContract = strings.EqualFold(vc, polymarketPolygonCTFExchange) || strings.EqualFold(vc, polymarketPolygonNegRiskExch)
		case 80002:
			validContract = strings.EqualFold(vc, polymarketAmoyCTFExchange) || strings.EqualFold(vc, polymarketAmoyNegRiskExch)
		}
		if !validContract {
			return fmt.Errorf("%w: Polymarket CTF Exchange (chainId=%d, contract=%q) is not allowlisted", ErrPolicyDenied, cid, vc)
		}
		return nil

	default:
		return fmt.Errorf("%w: EIP-712 domain (%q v%q chainId=%d) is not allowlisted", ErrPolicyDenied, name, version, cid)
	}
}

// EVMSignedTypedData returns a canonical ECDSA signature over the EIP-712 digest.
type EVMSignedTypedData struct {
	Address string `json:"address"`
	Digest  string `json:"digest"`
	R       string `json:"r"`
	S       string `json:"s"`
	V       uint8  `json:"v"`
	Hex     string `json:"signature"`
}

func defaultEVMPolicy(role string, allowAgents *bool) EVMPolicy {
	switch role {
	case EVMRoleTrading:
		ag := true
		if allowAgents != nil {
			ag = *allowAgents
		}
		return EVMPolicy{
			ApprovalMode:  ApprovalBoundedAuto,
			MaxPerTxWei:   "100000000000000000",  // 0.1 ETH
			MaxDailyWei:   "1000000000000000000", // 1.0 ETH
			MinReserveWei: "5000000000000000",    // 0.005 ETH gas floor
			AllowAgents:   ag,
		}
	case EVMRoleVault:
		return EVMPolicy{
			ApprovalMode:  ApprovalManualReview,
			MaxPerTxWei:   "0",
			MaxDailyWei:   "0",
			MinReserveWei: "5000000000000000",
			AllowAgents:   false,
		}
	default:
		return EVMPolicy{
			ApprovalMode:  ApprovalManualReview,
			MaxPerTxWei:   "0",
			MaxDailyWei:   "0",
			MinReserveWei: "0",
			AllowAgents:   false,
		}
	}
}

func parseBigUintOrZero(raw string) (*big.Int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "0" {
		return big.NewInt(0), nil
	}
	v, ok := new(big.Int).SetString(trimmed, 10)
	if !ok || v.Sign() < 0 {
		return nil, fmt.Errorf("invalid non-negative integer %q", raw)
	}
	return v, nil
}

func evmApprovalRank(mode string) int {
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

func normalizeEVMPolicy(role string, pol EVMPolicy) (EVMPolicy, error) {
	return NormalizeEVMPolicy(role, pol)
}

// NormalizeEVMPolicy validates and canonicalizes an EVMPolicy for a wallet role.
func NormalizeEVMPolicy(role string, pol EVMPolicy) (EVMPolicy, error) {
	out := pol
	if out.ApprovalMode == "" {
		out.ApprovalMode = ApprovalManualReview
	}
	switch out.ApprovalMode {
	case ApprovalManualReview, ApprovalSemiAuto, ApprovalBoundedAuto:
	default:
		return EVMPolicy{}, fmt.Errorf("invalid EVM approvalMode %q", out.ApprovalMode)
	}
	if role == EVMRoleVault || role == EVMRoleWatch {
		out.ApprovalMode = ApprovalManualReview
		out.AllowAgents = false
	}
	maxPerTxVal, err := parseBigUintOrZero(out.MaxPerTxWei)
	if err != nil {
		return EVMPolicy{}, fmt.Errorf("invalid maxPerTxWei: %w", err)
	}
	maxDailyVal, err := parseBigUintOrZero(out.MaxDailyWei)
	if err != nil {
		return EVMPolicy{}, fmt.Errorf("invalid maxDailyWei: %w", err)
	}
	if maxDailyVal.Sign() > 0 && maxPerTxVal.Cmp(maxDailyVal) > 0 {
		return EVMPolicy{}, errors.New("maxPerTxWei cannot exceed maxDailyWei")
	}
	minResVal, err := parseBigUintOrZero(out.MinReserveWei)
	if err != nil {
		return EVMPolicy{}, fmt.Errorf("invalid minReserveWei: %w", err)
	}
	out.MaxPerTxWei = maxPerTxVal.String()
	out.MaxDailyWei = maxDailyVal.String()
	out.MinReserveWei = minResVal.String()
	if strings.TrimSpace(out.SweepTriggerWei) != "" {
		st, err := parseBigUintOrZero(out.SweepTriggerWei)
		if err != nil {
			return EVMPolicy{}, fmt.Errorf("invalid sweepTriggerWei: %w", err)
		}
		out.SweepTriggerWei = st.String()
	}
	if strings.TrimSpace(out.SweepKeepReserve) != "" {
		sk, err := parseBigUintOrZero(out.SweepKeepReserve)
		if err != nil {
			return EVMPolicy{}, fmt.Errorf("invalid sweepKeepReserveWei: %w", err)
		}
		out.SweepKeepReserve = sk.String()
	}
	if len(out.TokenCaps) > 0 {
		cleanCaps := make([]EVMAssetCap, 0, len(out.TokenCaps))
		seenCap := make(map[string]bool, len(out.TokenCaps))
		for _, tc := range out.TokenCaps {
			canonContract, cErr := venuecrypto.ValidateEthereumAddress(tc.Contract)
			if cErr != nil {
				return EVMPolicy{}, fmt.Errorf("invalid tokenCap contract %q: %w", tc.Contract, cErr)
			}
			cKey := strings.ToLower(canonContract)
			if seenCap[cKey] {
				return EVMPolicy{}, fmt.Errorf("duplicate tokenCap contract %s", canonContract)
			}
			seenCap[cKey] = true
			if tc.Decimals < 0 || tc.Decimals > 18 {
				return EVMPolicy{}, fmt.Errorf("invalid tokenCap decimals %d for %s", tc.Decimals, canonContract)
			}
			ptx, pErr := parseBigUintOrZero(tc.MaxPerTxRaw)
			if pErr != nil {
				return EVMPolicy{}, fmt.Errorf("invalid tokenCap maxPerTxRaw for %s: %w", canonContract, pErr)
			}
			pd, dErr := parseBigUintOrZero(tc.MaxDailyRaw)
			if dErr != nil {
				return EVMPolicy{}, fmt.Errorf("invalid tokenCap maxDailyRaw for %s: %w", canonContract, dErr)
			}
			if pd.Sign() > 0 && ptx.Cmp(pd) > 0 {
				return EVMPolicy{}, fmt.Errorf("tokenCap maxPerTxRaw exceeds maxDailyRaw for %s", canonContract)
			}
			cleanCaps = append(cleanCaps, EVMAssetCap{
				Contract:    canonContract,
				Symbol:      strings.TrimSpace(tc.Symbol),
				Decimals:    tc.Decimals,
				MaxPerTxRaw: ptx.String(),
				MaxDailyRaw: pd.String(),
			})
		}
		out.TokenCaps = cleanCaps
	}
	cleanedRecips := make([]string, 0, len(out.AllowedRecipients))
	seen := make(map[string]bool)
	for _, r := range out.AllowedRecipients {
		t := strings.TrimSpace(r)
		if t == "" {
			continue
		}
		if !strings.HasPrefix(t, "@wallet:") {
			canon, err := venuecrypto.ValidateEthereumAddress(t)
			if err != nil {
				return EVMPolicy{}, fmt.Errorf("invalid recipient %q: %w", t, err)
			}
			t = canon
		}
		key := strings.ToLower(t)
		if !seen[key] {
			seen[key] = true
			cleanedRecips = append(cleanedRecips, t)
		}
	}
	out.AllowedRecipients = cleanedRecips
	if strings.TrimSpace(out.SweepDestination) != "" {
		sd := strings.TrimSpace(out.SweepDestination)
		if !strings.HasPrefix(sd, "@wallet:") {
			canon, err := venuecrypto.ValidateEthereumAddress(sd)
			if err != nil {
				return EVMPolicy{}, fmt.Errorf("invalid sweep destination %q: %w", sd, err)
			}
			sd = canon
		}
		out.SweepDestination = sd
	}
	if out.MaxPerTxWei == "" {
		out.MaxPerTxWei = "0"
	}
	if out.MaxDailyWei == "" {
		out.MaxDailyWei = "0"
	}
	if out.MinReserveWei == "" {
		out.MinReserveWei = "0"
	}
	return out, nil
}

func isEVMPolicyTighterOrEqual(prev, next EVMPolicy) bool {
	return IsEVMPolicyTighterOrEqual(prev, next)
}

// IsEVMPolicyTighterOrEqual reports whether next never weakens caps or permissions relative to prev.
func IsEVMPolicyTighterOrEqual(prev, next EVMPolicy) bool {
	if evmApprovalRank(next.ApprovalMode) > evmApprovalRank(prev.ApprovalMode) {
		return false
	}
	if next.AllowAgents && !prev.AllowAgents {
		return false
	}
	if prev.Frozen && !next.Frozen {
		return false
	}
	if prev.Archived && !next.Archived {
		return false
	}
	prevTx, err1 := parseBigUintOrZero(prev.MaxPerTxWei)
	nextTx, err2 := parseBigUintOrZero(next.MaxPerTxWei)
	if err1 != nil || err2 != nil {
		return false
	}
	if (prevTx.Sign() > 0 && nextTx.Sign() == 0) || nextTx.Cmp(prevTx) > 0 {
		return false
	}
	prevDaily, err1 := parseBigUintOrZero(prev.MaxDailyWei)
	nextDaily, err2 := parseBigUintOrZero(next.MaxDailyWei)
	if err1 != nil || err2 != nil {
		return false
	}
	if (prevDaily.Sign() > 0 && nextDaily.Sign() == 0) || nextDaily.Cmp(prevDaily) > 0 {
		return false
	}
	if nextDaily.Sign() > 0 && nextTx.Cmp(nextDaily) > 0 {
		return false
	}
	prevRes, err1 := parseBigUintOrZero(prev.MinReserveWei)
	nextRes, err2 := parseBigUintOrZero(next.MinReserveWei)
	if err1 != nil || err2 != nil {
		return false
	}
	if nextRes.Cmp(prevRes) < 0 {
		return false
	}
	if len(prev.AllowedRecipients) > 0 {
		if len(next.AllowedRecipients) == 0 {
			return false
		}
		prevSet := make(map[string]bool, len(prev.AllowedRecipients))
		for _, r := range prev.AllowedRecipients {
			prevSet[strings.ToLower(r)] = true
		}
		for _, r := range next.AllowedRecipients {
			if !prevSet[strings.ToLower(r)] {
				return false
			}
		}
	}
	if len(prev.TokenCaps) > 0 {
		if len(next.TokenCaps) == 0 {
			return false
		}
		prevCaps := make(map[string]EVMAssetCap, len(prev.TokenCaps))
		for _, tc := range prev.TokenCaps {
			prevCaps[strings.ToLower(strings.TrimSpace(tc.Contract))] = tc
		}
		for _, tc := range next.TokenCaps {
			ptc, ok := prevCaps[strings.ToLower(strings.TrimSpace(tc.Contract))]
			if !ok {
				return false
			}
			if tc.Decimals != ptc.Decimals {
				return false
			}
			nPtx, e1 := parseBigUintOrZero(tc.MaxPerTxRaw)
			pPtx, e2 := parseBigUintOrZero(ptc.MaxPerTxRaw)
			nDaily, e3 := parseBigUintOrZero(tc.MaxDailyRaw)
			pDaily, e4 := parseBigUintOrZero(ptc.MaxDailyRaw)
			if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
				return false
			}
			if nPtx.Cmp(pPtx) > 0 || nDaily.Cmp(pDaily) > 0 {
				return false
			}
		}
	}
	if !strings.EqualFold(prev.SweepDestination, next.SweepDestination) && next.SweepDestination != "" {
		return false
	}
	if strings.TrimSpace(next.SweepDestination) != "" {
		prevTrig, e1 := parseBigUintOrZero(prev.SweepTriggerWei)
		nextTrig, e2 := parseBigUintOrZero(next.SweepTriggerWei)
		prevKeep, e3 := parseBigUintOrZero(prev.SweepKeepReserve)
		nextKeep, e4 := parseBigUintOrZero(next.SweepKeepReserve)
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
			return false
		}
		if prevTrig.Sign() > 0 && nextTrig.Cmp(prevTrig) < 0 {
			return false
		}
		if prevKeep.Sign() > 0 && nextKeep.Cmp(prevKeep) < 0 {
			return false
		}
	}
	return true
}

func evmChainName(chainID uint64) string {
	switch chainID {
	case 1:
		return "Ethereum"
	case 10:
		return "Optimism"
	case 56:
		return "BNB Chain"
	case 100:
		return "Gnosis"
	case 137:
		return "Polygon"
	case 8453:
		return "Base"
	case 42161:
		return "Arbitrum One"
	case 43114:
		return "Avalanche"
	case 59144:
		return "Linea"
	case 84532:
		return "Base Sepolia"
	case 421614:
		return "Arbitrum Sepolia"
	case 11155111:
		return "Sepolia"
	case 31337:
		return "Local Dev"
	default:
		if chainID == 0 {
			return ""
		}
		return fmt.Sprintf("Chain %d", chainID)
	}
}

func isEVMTestnetChainID(chainID uint64) bool {
	switch chainID {
	case 11155111, 421614, 84532, 17000, 31337, 80002:
		return true
	default:
		return false
	}
}

func (s *Service) lockEVMSend(walletID string, chainID uint64) func() {
	key := walletID + ":" + strconv.FormatUint(chainID, 10)
	s.evmSendMu.Lock()
	if s.evmSendLocks == nil {
		s.evmSendLocks = make(map[string]*sync.Mutex)
	}
	mu, ok := s.evmSendLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		s.evmSendLocks[key] = mu
	}
	s.evmSendMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

func (s *Service) evmHTTPClient() *http.Client {
	tr := s.cfg.RPCTransport
	if tr == nil {
		if s.allowLoopbackRPC() {
			tr = getPooledRPCTransport("http://127.0.0.1")
		} else {
			tr = getPooledRPCTransport("https://ethereum-rpc.publicnode.com")
		}
	}
	return &http.Client{
		Transport: tr,
		Timeout:   12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (s *Service) checkEVMRPCURLsAllowed(primaryURL, fallbackURL string) (canonPrimary, hostPrimary, canonFallback string, err error) {
	canonPrimary, hostPrimary, err = ValidateSolanaRPCURLWithOptions(primaryURL, s.allowLoopbackRPC())
	if err != nil {
		msg := strings.ReplaceAll(err.Error(), "Solana RPC URL", "RPC URL")
		return "", "", "", errors.New(msg)
	}
	if strings.TrimSpace(fallbackURL) != "" {
		canonFallback, _, fErr := ValidateSolanaRPCURLWithOptions(fallbackURL, s.allowLoopbackRPC())
		if fErr != nil {
			msg := strings.ReplaceAll(fErr.Error(), "Solana RPC URL", "Fallback RPC URL")
			return "", "", "", errors.New(msg)
		}
		return canonPrimary, hostPrimary, canonFallback, nil
	}
	return canonPrimary, hostPrimary, "", nil
}

func evmJSONRPCCall(ctx context.Context, client *http.Client, endpoint, method string, params any, out any) error {
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
		"params":  params,
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("EVM RPC HTTP %d", resp.StatusCode)
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("invalid EVM RPC JSON response: %w", err)
	}
	if envelope.Error != nil {
		return fmt.Errorf("EVM RPC error %d: %s", envelope.Error.Code, envelope.Error.Message)
	}
	if out != nil {
		if len(envelope.Result) == 0 || string(envelope.Result) == "null" {
			return fmt.Errorf("EVM RPC %s returned empty result", method)
		}
		return json.Unmarshal(envelope.Result, out)
	}
	return nil
}

func parseHexUint64(raw string) (uint64, error) {
	clean := strings.TrimSpace(raw)
	clean = strings.TrimPrefix(strings.TrimPrefix(clean, "0x"), "0X")
	if clean == "" {
		return 0, nil
	}
	return strconv.ParseUint(clean, 16, 64)
}

func parseHexBigInt(raw string) (*big.Int, error) {
	clean := strings.TrimSpace(raw)
	clean = strings.TrimPrefix(strings.TrimPrefix(clean, "0x"), "0X")
	if clean == "" {
		return big.NewInt(0), nil
	}
	v, ok := new(big.Int).SetString(clean, 16)
	if !ok {
		return nil, fmt.Errorf("invalid hex integer %q", raw)
	}
	return v, nil
}

func probeEVMRPC(ctx context.Context, client *http.Client, endpoint string) (chainID uint64, latencyMs int64, err error) {
	start := time.Now()
	var hexChain string
	if err := evmJSONRPCCall(ctx, client, endpoint, "eth_chainId", []any{}, &hexChain); err != nil {
		return 0, 0, err
	}
	chainID, err = parseHexUint64(hexChain)
	if err != nil || chainID == 0 {
		return 0, 0, errors.New("RPC returned invalid eth_chainId")
	}
	return chainID, max(int64(1), time.Since(start).Milliseconds()), nil
}

func (s *Service) uniqueEVMWalletIDLocked(ctx context.Context, name, role string) (string, error) {
	base := normalizeWalletSlug(name, "evm-"+role)
	candidate := base
	for i := 0; i < 100; i++ {
		if i > 0 {
			candidate = fmt.Sprintf("%s-%d", base, i+1)
		}
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM evm_wallets WHERE id = ?`, candidate).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
			return candidate, nil
		}
	}
	return randomHexID(base, 4)
}

func publicEVMRPCByChainID(chainID uint64) (string, string, bool) {
	switch chainID {
	case 1:
		return "https://ethereum-rpc.publicnode.com", "Ethereum", true
	case 42161:
		return "https://arb1.arbitrum.io/rpc", "Arbitrum One", true
	case 421614:
		return "https://sepolia-rollup.arbitrum.io/rpc", "Arbitrum Sepolia", true
	case 8453:
		return "https://mainnet.base.org", "Base", true
	case 10:
		return "https://mainnet.optimism.io", "Optimism", true
	case 137:
		return "https://polygon-bor-rpc.publicnode.com", "Polygon", true
	case 80002:
		return "https://rpc-amoy.polygon.technology", "Polygon Amoy", true
	default:
		return "", "", false
	}
}

func defaultPublicEVMRPCStatus() EVMRPCStatus {
	return EVMRPCStatus{
		Configured:      true,
		UsingDefaultRPC: true,
		Host:            defaultPublicEVMHost,
		ChainID:         1,
		NetworkName:     "Ethereum",
	}
}

func (s *Service) getDefaultEVMRPCStatusLocked(ctx context.Context) (EVMRPCStatus, error) {
	if s.db == nil {
		return EVMRPCStatus{}, errors.New("custody store closed")
	}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT rpc_status_json FROM evm_default_rpc WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || strings.TrimSpace(raw) == "" {
		return defaultPublicEVMRPCStatus(), nil
	}
	if err != nil {
		return EVMRPCStatus{}, err
	}
	var out EVMRPCStatus
	if json.Unmarshal([]byte(raw), &out) != nil || !out.Configured {
		return defaultPublicEVMRPCStatus(), nil
	}
	return out, nil
}

func (s *Service) unsealDefaultEVMRPCLocked(ctx context.Context) (sealedRPCPayload, error) {
	var pn, pc, fn, fc []byte
	err := s.db.QueryRowContext(ctx, `SELECT primary_nonce, primary_ct, fallback_nonce, fallback_ct FROM evm_default_rpc WHERE id = 1`).
		Scan(&pn, &pc, &fn, &fc)
	if errors.Is(err, sql.ErrNoRows) || len(pc) == 0 {
		return sealedRPCPayload{PrimaryURL: defaultPublicEVMRPC}, nil
	}
	if err != nil {
		return sealedRPCPayload{}, err
	}
	pURL, err := s.openBytes("custody-evm-rpc:default:primary", pn, pc)
	if err != nil {
		return sealedRPCPayload{}, err
	}
	out := sealedRPCPayload{PrimaryURL: string(pURL)}
	clear(pURL)
	if len(fn) == 12 && len(fc) > 0 {
		if fURL, fErr := s.openBytes("custody-evm-rpc:default:fallback", fn, fc); fErr == nil {
			out.FallbackURL = string(fURL)
			clear(fURL)
		}
	}
	return out, nil
}

func (s *Service) unsealEVMWalletRPCLocked(ctx context.Context, w EVMWalletPublic) (sealedRPCPayload, error) {
	var pn, pc, fn, fc []byte
	err := s.db.QueryRowContext(ctx, `SELECT rpc_primary_nonce, rpc_primary_ct, rpc_fallback_nonce, rpc_fallback_ct FROM evm_wallets WHERE id = ?`, w.ID).
		Scan(&pn, &pc, &fn, &fc)
	if err != nil {
		return sealedRPCPayload{}, err
	}
	if len(pc) == 0 {
		return s.unsealDefaultEVMRPCLocked(ctx)
	}
	pURL, err := s.openBytes("custody-evm-rpc:"+w.ID+":primary", pn, pc)
	if err != nil {
		return sealedRPCPayload{}, err
	}
	out := sealedRPCPayload{PrimaryURL: string(pURL)}
	clear(pURL)
	if len(fn) == 12 && len(fc) > 0 {
		if fURL, fErr := s.openBytes("custody-evm-rpc:"+w.ID+":fallback", fn, fc); fErr == nil {
			out.FallbackURL = string(fURL)
			clear(fURL)
		}
	}
	return out, nil
}

func (s *Service) getEVMWalletLocked(ctx context.Context, idOrHandle string) (EVMWalletPublic, error) {
	if s.db == nil {
		return EVMWalletPublic{}, errors.New("custody store closed")
	}
	clean := strings.TrimSpace(idOrHandle)
	cleanID := strings.TrimPrefix(clean, "@wallet:")
	var (
		w      EVMWalletPublic
		polRaw string
		rpcRaw string
	)
	err := s.db.QueryRowContext(ctx, `
SELECT id, handle, name, custody, role, address, policy_json, rpc_status_json, created_at, updated_at
FROM evm_wallets WHERE id = ? OR handle = ?`, cleanID, clean).Scan(
		&w.ID, &w.Handle, &w.Name, &w.Custody, &w.Role, &w.Address, &polRaw, &rpcRaw, &w.CreatedAt, &w.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return EVMWalletPublic{}, ErrWalletNotFound
	}
	if err != nil {
		return EVMWalletPublic{}, err
	}
	_ = json.Unmarshal([]byte(polRaw), &w.Policy)
	_ = json.Unmarshal([]byte(rpcRaw), &w.RPC)
	if w.RPC.UsingDefaultRPC || !w.RPC.Configured {
		if defRPC, dErr := s.getDefaultEVMRPCStatusLocked(ctx); dErr == nil && defRPC.Configured {
			defRPC.UsingDefaultRPC = true
			w.RPC = defRPC
		}
	}
	day := s.dayUTC()
	w.DayUTC = day
	spentSum, txCountSum := s.getEVMDailyUsageLocked(ctx, w.ID, w.RPC.ChainID, day)
	w.DailySpentWei = spentSum.String()
	w.DailyTxCount = txCountSum
	return w, nil
}

func (s *Service) getEVMDailyUsageLocked(ctx context.Context, walletID string, chainID uint64, day string) (*big.Int, int) {
	total := big.NewInt(0)
	totalCount := 0
	if s.db == nil {
		return total, 0
	}
	if isEVMTestnetChainID(chainID) {
		var spentStr string
		var cnt int
		if s.db.QueryRowContext(ctx, `SELECT spent_wei, tx_count FROM evm_daily_usage WHERE wallet_id = ? AND chain_id = ? AND day_utc = ?`,
			walletID, chainID, day).Scan(&spentStr, &cnt) == nil {
			if v, err := parseBigUintOrZero(spentStr); err == nil {
				total.Add(total, v)
			}
			totalCount = cnt
		}
		return total, totalCount
	}
	// Aggregate daily native spend across ALL Mainnet EVM chains jointly so multi-chain sends
	// cannot multiply the wallet's daily spend cap.
	rows, err := s.db.QueryContext(ctx, `SELECT chain_id, spent_wei, tx_count FROM evm_daily_usage WHERE wallet_id = ? AND day_utc = ?`, walletID, day)
	if err != nil {
		return total, 0
	}
	defer rows.Close()
	for rows.Next() {
		var cid uint64
		var spentStr string
		var cnt int
		if rows.Scan(&cid, &spentStr, &cnt) == nil && !isEVMTestnetChainID(cid) {
			if v, pErr := parseBigUintOrZero(spentStr); pErr == nil {
				total.Add(total, v)
			}
			totalCount += cnt
		}
	}
	return total, totalCount
}

func (s *Service) getEVMTokenDailyUsageLocked(ctx context.Context, walletID string, chainID uint64, tokenContract, day string) (*big.Int, int) {
	total := big.NewInt(0)
	totalCount := 0
	if s.db == nil {
		return total, 0
	}
	cLower := strings.ToLower(strings.TrimSpace(tokenContract))
	if isEVMTestnetChainID(chainID) {
		var spentStr string
		var cnt int
		if s.db.QueryRowContext(ctx, `SELECT spent_raw, tx_count FROM evm_token_daily_usage WHERE wallet_id = ? AND chain_id = ? AND token_contract = ? AND day_utc = ?`,
			walletID, chainID, cLower, day).Scan(&spentStr, &cnt) == nil {
			if v, err := parseBigUintOrZero(spentStr); err == nil {
				total.Add(total, v)
			}
			totalCount = cnt
		}
		return total, totalCount
	}
	rows, err := s.db.QueryContext(ctx, `SELECT chain_id, spent_raw, tx_count FROM evm_token_daily_usage WHERE wallet_id = ? AND token_contract = ? AND day_utc = ?`,
		walletID, cLower, day)
	if err != nil {
		return total, 0
	}
	defer rows.Close()
	for rows.Next() {
		var cid uint64
		var spentStr string
		var cnt int
		if rows.Scan(&cid, &spentStr, &cnt) == nil && !isEVMTestnetChainID(cid) {
			if v, pErr := parseBigUintOrZero(spentStr); pErr == nil {
				total.Add(total, v)
			}
			totalCount += cnt
		}
	}
	return total, totalCount
}

func (s *Service) adjustEVMDailyUsageLocked(ctx context.Context, walletID string, chainID uint64, day string, deltaWei *big.Int, deltaTx int) error {
	if s.db == nil {
		return errors.New("custody store closed")
	}
	var curStr string
	var curCnt int
	_ = s.db.QueryRowContext(ctx, `SELECT spent_wei, tx_count FROM evm_daily_usage WHERE wallet_id = ? AND chain_id = ? AND day_utc = ?`,
		walletID, chainID, day).Scan(&curStr, &curCnt)
	curWei, _ := parseBigUintOrZero(curStr)
	nextWei := new(big.Int).Add(curWei, deltaWei)
	if nextWei.Sign() < 0 {
		nextWei = big.NewInt(0)
	}
	nextCnt := curCnt + deltaTx
	if nextCnt < 0 {
		nextCnt = 0
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO evm_daily_usage (wallet_id, chain_id, day_utc, spent_wei, tx_count)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT(wallet_id, chain_id, day_utc) DO UPDATE SET
	spent_wei = excluded.spent_wei,
	tx_count = excluded.tx_count`,
		walletID, chainID, day, nextWei.String(), nextCnt,
	)
	return err
}

func (s *Service) adjustEVMTokenDailyUsageLocked(ctx context.Context, walletID string, chainID uint64, tokenContract, day string, deltaRaw *big.Int, deltaTx int) error {
	if s.db == nil {
		return errors.New("custody store closed")
	}
	cLower := strings.ToLower(strings.TrimSpace(tokenContract))
	var curStr string
	var curCnt int
	_ = s.db.QueryRowContext(ctx, `SELECT spent_raw, tx_count FROM evm_token_daily_usage WHERE wallet_id = ? AND chain_id = ? AND token_contract = ? AND day_utc = ?`,
		walletID, chainID, cLower, day).Scan(&curStr, &curCnt)
	curRaw, _ := parseBigUintOrZero(curStr)
	nextRaw := new(big.Int).Add(curRaw, deltaRaw)
	if nextRaw.Sign() < 0 {
		nextRaw = big.NewInt(0)
	}
	nextCnt := curCnt + deltaTx
	if nextCnt < 0 {
		nextCnt = 0
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO evm_token_daily_usage (wallet_id, chain_id, token_contract, day_utc, spent_raw, tx_count)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(wallet_id, chain_id, token_contract, day_utc) DO UPDATE SET
	spent_raw = excluded.spent_raw,
	tx_count = excluded.tx_count`,
		walletID, chainID, cLower, day, nextRaw.String(), nextCnt,
	)
	return err
}

func defaultEVMERC20CapUnits(weiCap *big.Int, decimals int) *big.Int {
	if weiCap == nil || weiCap.Sign() <= 0 {
		return big.NewInt(0)
	}
	// Derive a conservative token cap from native ETH cap at $5,000/ETH ceiling scaled to token decimals:
	// e.g. 0.1 ETH -> 500 tokens, 1.0 ETH -> 5,000 tokens.
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)
	weiPerEth := new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)
	num := new(big.Int).Mul(weiCap, big.NewInt(5_000))
	num.Mul(num, scale)
	out := new(big.Int).Quo(num, weiPerEth)
	if out.Sign() == 0 && weiCap.Sign() > 0 {
		return big.NewInt(1)
	}
	return out
}

func isDeterministicEVMPreBroadcastError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "timeout") || strings.Contains(msg, "eof") || strings.Contains(msg, "connection reset") || strings.Contains(msg, "http 5") || strings.Contains(msg, "http 429") || strings.Contains(msg, "already known") {
		return false
	}
	return strings.Contains(msg, "evm rpc error") ||
		strings.Contains(msg, "insufficient funds") ||
		strings.Contains(msg, "nonce too low") ||
		strings.Contains(msg, "intrinsic gas too low") ||
		strings.Contains(msg, "execution reverted")
}

// GetDefaultEVMRPC returns the sanitized Default EVM RPC status.
func (s *Service) GetDefaultEVMRPC(ctx context.Context) (EVMRPCStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return EVMRPCStatus{}, errors.New("custody store closed")
	}
	return s.getDefaultEVMRPCStatusLocked(ctx)
}

// SetDefaultEVMRPC verifies, encrypts, and saves the workspace Default EVM RPC.
func (s *Service) SetDefaultEVMRPC(ctx context.Context, primaryURL, fallbackURL, actor string) (EVMRPCStatus, error) {
	canonPrimary, hostOnly, canonFallback, err := s.checkEVMRPCURLsAllowed(primaryURL, fallbackURL)
	if err != nil {
		return EVMRPCStatus{}, err
	}
	chainID, latencyMs, err := probeEVMRPC(ctx, s.evmHTTPClient(), canonPrimary)
	if err != nil {
		return EVMRPCStatus{}, err
	}
	if canonFallback != "" {
		fbChainID, _, fbErr := probeEVMRPC(ctx, s.evmHTTPClient(), canonFallback)
		if fbErr != nil {
			return EVMRPCStatus{}, fmt.Errorf("fallback EVM RPC check failed: %w", fbErr)
		}
		if fbChainID != chainID {
			return EVMRPCStatus{}, fmt.Errorf("fallback EVM RPC chainId (%d) does not match primary chainId (%d)", fbChainID, chainID)
		}
	}

	nowSec := s.now().UTC().Unix()
	st := EVMRPCStatus{
		Configured:      true,
		UsingDefaultRPC: false,
		Host:            hostOnly,
		ChainID:         chainID,
		NetworkName:     evmChainName(chainID),
		LatencyMs:       latencyMs,
		LastCheckedAt:   nowSec,
	}
	stJSON, _ := json.Marshal(st)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return EVMRPCStatus{}, errors.New("custody store closed")
	}
	pn, pc, err := s.sealBytes("custody-evm-rpc:default:primary", []byte(canonPrimary))
	if err != nil {
		return EVMRPCStatus{}, err
	}
	var fn, fc []byte
	if canonFallback != "" {
		fn, fc, err = s.sealBytes("custody-evm-rpc:default:fallback", []byte(canonFallback))
		if err != nil {
			return EVMRPCStatus{}, err
		}
	}
	if _, err := s.db.ExecContext(ctx, `
INSERT INTO evm_default_rpc (id, rpc_status_json, primary_nonce, primary_ct, fallback_nonce, fallback_ct, updated_at)
VALUES (1, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	rpc_status_json = excluded.rpc_status_json,
	primary_nonce = excluded.primary_nonce,
	primary_ct = excluded.primary_ct,
	fallback_nonce = excluded.fallback_nonce,
	fallback_ct = excluded.fallback_ct,
	updated_at = excluded.updated_at`,
		string(stJSON), pn, pc, fn, fc, nowSec,
	); err != nil {
		return EVMRPCStatus{}, err
	}
	_ = s.appendAuditLocked(ctx, "evm:default", "evm_default_rpc_updated", firstStr(actor, "owner"),
		fmt.Sprintf("Default EVM RPC -> %s (%s, chainId=%d)", hostOnly, st.NetworkName, chainID), "")
	return st, nil
}

// SetEVMWalletRPC sets a per-wallet EVM RPC override or resets to inherit the Default EVM RPC when primaryURL is empty.
func (s *Service) SetEVMWalletRPC(ctx context.Context, walletID, primaryURL, fallbackURL, actor string) (EVMWalletPublic, error) {
	s.mu.Lock()
	cur, err := s.getEVMWalletLocked(ctx, walletID)
	s.mu.Unlock()
	if err != nil {
		return EVMWalletPublic{}, err
	}

	if strings.TrimSpace(primaryURL) == "" {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || s.db == nil {
			return EVMWalletPublic{}, errors.New("custody store closed")
		}
		defRPC, dErr := s.getDefaultEVMRPCStatusLocked(ctx)
		if dErr != nil {
			return EVMWalletPublic{}, dErr
		}
		if !defRPC.Configured {
			return EVMWalletPublic{}, errors.New("default EVM RPC is not configured")
		}
		inheritJSON, _ := json.Marshal(EVMRPCStatus{UsingDefaultRPC: true})
		nowSec := s.now().UTC().Unix()
		if _, err := s.db.ExecContext(ctx, `
UPDATE evm_wallets SET rpc_status_json = ?, rpc_primary_nonce = NULL, rpc_primary_ct = NULL, rpc_fallback_nonce = NULL, rpc_fallback_ct = NULL, updated_at = ?
WHERE id = ?`, string(inheritJSON), nowSec, cur.ID); err != nil {
			return EVMWalletPublic{}, err
		}
		_ = s.appendAuditLocked(ctx, cur.ID, "evm_rpc_reset", firstStr(actor, "owner"), "Inherited Default EVM RPC", "")
		return s.getEVMWalletLocked(ctx, cur.ID)
	}

	canonPrimary, hostOnly, canonFallback, err := s.checkEVMRPCURLsAllowed(primaryURL, fallbackURL)
	if err != nil {
		return EVMWalletPublic{}, err
	}
	chainID, latencyMs, err := probeEVMRPC(ctx, s.evmHTTPClient(), canonPrimary)
	if err != nil {
		return EVMWalletPublic{}, err
	}
	if canonFallback != "" {
		fbChainID, _, fbErr := probeEVMRPC(ctx, s.evmHTTPClient(), canonFallback)
		if fbErr != nil {
			return EVMWalletPublic{}, fmt.Errorf("fallback EVM RPC check failed: %w", fbErr)
		}
		if fbChainID != chainID {
			return EVMWalletPublic{}, fmt.Errorf("fallback EVM RPC chainId (%d) does not match primary chainId (%d)", fbChainID, chainID)
		}
	}

	nowSec := s.now().UTC().Unix()
	st := EVMRPCStatus{
		Configured:      true,
		UsingDefaultRPC: false,
		Host:            hostOnly,
		ChainID:         chainID,
		NetworkName:     evmChainName(chainID),
		LatencyMs:       latencyMs,
		LastCheckedAt:   nowSec,
	}
	stJSON, _ := json.Marshal(st)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return EVMWalletPublic{}, errors.New("custody store closed")
	}
	pn, pc, err := s.sealBytes("custody-evm-rpc:"+cur.ID+":primary", []byte(canonPrimary))
	if err != nil {
		return EVMWalletPublic{}, err
	}
	var fn, fc []byte
	if canonFallback != "" {
		fn, fc, err = s.sealBytes("custody-evm-rpc:"+cur.ID+":fallback", []byte(canonFallback))
		if err != nil {
			return EVMWalletPublic{}, err
		}
	}
	if _, err := s.db.ExecContext(ctx, `
UPDATE evm_wallets SET rpc_status_json = ?, rpc_primary_nonce = ?, rpc_primary_ct = ?, rpc_fallback_nonce = ?, rpc_fallback_ct = ?, updated_at = ?
WHERE id = ?`, string(stJSON), pn, pc, fn, fc, nowSec, cur.ID); err != nil {
		return EVMWalletPublic{}, err
	}
	_ = s.appendAuditLocked(ctx, cur.ID, "evm_rpc_updated", firstStr(actor, "owner"),
		fmt.Sprintf("Custom EVM RPC -> %s (%s, chainId=%d)", hostOnly, st.NetworkName, chainID), "")
	return s.getEVMWalletLocked(ctx, cur.ID)
}

func (s *Service) resolveEVMCreateRPC(ctx context.Context, primaryRPCURL string) (EVMRPCStatus, string, error) {
	if strings.TrimSpace(primaryRPCURL) == "" {
		s.mu.Lock()
		if s.closed || s.db == nil {
			s.mu.Unlock()
			return EVMRPCStatus{}, "", errors.New("custody store closed")
		}
		defRPC, err := s.getDefaultEVMRPCStatusLocked(ctx)
		s.mu.Unlock()
		if err != nil {
			return EVMRPCStatus{}, "", err
		}
		if defRPC.Configured {
			return EVMRPCStatus{UsingDefaultRPC: true}, "", nil
		}
		return EVMRPCStatus{UsingDefaultRPC: true}, "", nil
	}
	canonPrimary, hostOnly, _, err := s.checkEVMRPCURLsAllowed(primaryRPCURL, "")
	if err != nil {
		return EVMRPCStatus{}, "", err
	}
	chainID, latencyMs, err := probeEVMRPC(ctx, s.evmHTTPClient(), canonPrimary)
	if err != nil {
		return EVMRPCStatus{}, "", err
	}
	return EVMRPCStatus{
		Configured:      true,
		UsingDefaultRPC: false,
		Host:            hostOnly,
		ChainID:         chainID,
		NetworkName:     evmChainName(chainID),
		LatencyMs:       latencyMs,
		LastCheckedAt:   s.now().UTC().Unix(),
	}, canonPrimary, nil
}

// ListEVMWallets lists all EVM wallets with sanitized policy and RPC metadata.
func (s *Service) ListEVMWallets(ctx context.Context) ([]EVMWalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, errors.New("custody store closed")
	}
	defRPC, defErr := s.getDefaultEVMRPCStatusLocked(ctx)
	hasDef := defErr == nil && defRPC.Configured
	rows, err := s.db.QueryContext(ctx, `
SELECT id, handle, name, custody, role, address, policy_json, rpc_status_json, created_at, updated_at
FROM evm_wallets ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	day := s.dayUTC()
	out := make([]EVMWalletPublic, 0)
	for rows.Next() {
		var (
			w      EVMWalletPublic
			polRaw string
			rpcRaw string
		)
		if err := rows.Scan(&w.ID, &w.Handle, &w.Name, &w.Custody, &w.Role, &w.Address, &polRaw, &rpcRaw, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(polRaw), &w.Policy)
		_ = json.Unmarshal([]byte(rpcRaw), &w.RPC)
		if (w.RPC.UsingDefaultRPC || !w.RPC.Configured) && hasDef {
			d := defRPC
			d.UsingDefaultRPC = true
			w.RPC = d
		}
		w.DayUTC = day
		w.DailySpentWei = "0"
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		spentSum, cntSum := s.getEVMDailyUsageLocked(ctx, out[i].ID, out[i].RPC.ChainID, day)
		out[i].DailySpentWei = spentSum.String()
		out[i].DailyTxCount = cntSum
	}
	return out, nil
}

// GetEVMWallet fetches a single EVM wallet by ID or @wallet: handle.
func (s *Service) GetEVMWallet(ctx context.Context, idOrHandle string) (EVMWalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getEVMWalletLocked(ctx, idOrHandle)
}

// CreateNativeEVMWallet generates a new secp256k1 private key inside signer custody.
func (s *Service) CreateNativeEVMWallet(ctx context.Context, req EVMCreateWalletRequest) (EVMWalletPublic, error) {
	cleanRole := strings.ToLower(strings.TrimSpace(req.Role))
	if cleanRole == "" {
		cleanRole = EVMRoleTrading
	}
	if cleanRole != EVMRoleTrading && cleanRole != EVMRoleVault {
		return EVMWalletPublic{}, errors.New("native EVM wallet role must be trading or vault")
	}
	rpcStatus, canonRPC, err := s.resolveEVMCreateRPC(ctx, req.PrimaryRPCURL)
	if err != nil {
		return EVMWalletPublic{}, err
	}

	var priv []byte
	for attempt := 0; attempt < 8; attempt++ {
		cand := make([]byte, 32)
		if _, rErr := rand.Read(cand); rErr != nil {
			return EVMWalletPublic{}, rErr
		}
		if venuecrypto.ValidateSecp256k1PrivateKey(cand) == nil {
			priv = cand
			break
		}
		clear(cand)
	}
	if len(priv) != 32 {
		return EVMWalletPublic{}, errors.New("failed to generate valid secp256k1 key")
	}
	defer clear(priv)

	uncomp65, _, err := venuecrypto.Secp256k1PublicKey(priv)
	if err != nil {
		return EVMWalletPublic{}, err
	}
	addr, err := venuecrypto.EthereumAddressFromPublicKey(uncomp65)
	if err != nil {
		return EVMWalletPublic{}, err
	}
	cleanName := strings.TrimSpace(req.Name)
	if cleanName == "" {
		if cleanRole == EVMRoleVault {
			cleanName = "EVM Vault"
		} else {
			cleanName = "EVM Trading"
		}
	}
	return s.insertEVMWalletRecord(ctx, cleanName, EVMCustodyNativeSigner, cleanRole, addr, priv, req.AllowAgents, rpcStatus, canonRPC, "owner-create")
}

// AttachWatchEVMWallet attaches a read-only EIP-55 EVM address.
func (s *Service) AttachWatchEVMWallet(ctx context.Context, req EVMAttachWatchRequest) (EVMWalletPublic, error) {
	addr, err := venuecrypto.ValidateEthereumAddress(req.Address)
	if err != nil {
		return EVMWalletPublic{}, err
	}
	rpcStatus, canonRPC, err := s.resolveEVMCreateRPC(ctx, req.PrimaryRPCURL)
	if err != nil {
		return EVMWalletPublic{}, err
	}
	cleanName := firstStr(strings.TrimSpace(req.Name), "EVM Watch")
	return s.insertEVMWalletRecord(ctx, cleanName, EVMCustodyWatchOnly, EVMRoleWatch, addr, nil, nil, rpcStatus, canonRPC, "owner-watch")
}

func (s *Service) insertEVMWalletRecord(
	ctx context.Context,
	name, custodyType, role, address string,
	privKey []byte,
	allowAgents *bool,
	rpcStatus EVMRPCStatus,
	canonPrimaryRPC, actor string,
) (EVMWalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return EVMWalletPublic{}, errors.New("custody store closed")
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM evm_wallets`).Scan(&count); err == nil && count >= 64 {
		return EVMWalletPublic{}, errors.New("EVM wallet cap reached (64)")
	}
	id, err := s.uniqueEVMWalletIDLocked(ctx, name, role)
	if err != nil {
		return EVMWalletPublic{}, err
	}
	handle := "@wallet:" + id
	pol := defaultEVMPolicy(role, allowAgents)
	polJSON, _ := json.Marshal(pol)
	rpcJSON, _ := json.Marshal(rpcStatus)
	nowSec := s.now().UTC().Unix()

	var keyNonce, keyCT []byte
	if len(privKey) > 0 {
		keyNonce, keyCT, err = s.sealBytes("custody-evm:"+id+":"+address, privKey)
		if err != nil {
			return EVMWalletPublic{}, err
		}
	}
	var rpcNonce, rpcCT []byte
	if canonPrimaryRPC != "" {
		rpcNonce, rpcCT, err = s.sealBytes("custody-evm-rpc:"+id+":primary", []byte(canonPrimaryRPC))
		if err != nil {
			return EVMWalletPublic{}, err
		}
	}

	if _, err := s.db.ExecContext(ctx, `
INSERT INTO evm_wallets (id, handle, name, custody, role, address, key_nonce, key_ciphertext, policy_json, rpc_status_json, rpc_primary_nonce, rpc_primary_ct, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, handle, name, custodyType, role, address, keyNonce, keyCT, string(polJSON), string(rpcJSON), rpcNonce, rpcCT, nowSec, nowSec,
	); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return EVMWalletPublic{}, errors.New("an EVM wallet with this address already exists")
		}
		return EVMWalletPublic{}, err
	}
	_ = s.appendAuditLocked(ctx, id, "evm_wallet_created", firstStr(actor, "owner"),
		fmt.Sprintf("Created %s %s EVM wallet (%s)", role, custodyType, address), "")
	return s.getEVMWalletLocked(ctx, id)
}

// UpdateEVMPolicy updates caps, agent allowance, recipient allowlist, or auto-sweep on an EVM wallet.
func (s *Service) UpdateEVMPolicy(ctx context.Context, walletID string, next EVMPolicy, confirmLoosen bool, actor string) (EVMWalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return EVMWalletPublic{}, errors.New("custody store closed")
	}
	cur, err := s.getEVMWalletLocked(ctx, walletID)
	if err != nil {
		return EVMWalletPublic{}, err
	}
	norm, err := normalizeEVMPolicy(cur.Role, next)
	if err != nil {
		return EVMWalletPublic{}, err
	}
	if !isEVMPolicyTighterOrEqual(cur.Policy, norm) && !confirmLoosen {
		return EVMWalletPublic{}, fmt.Errorf("%w: loosening EVM policy requires owner confirmation", ErrPolicyDenied)
	}
	polJSON, _ := json.Marshal(norm)
	nowSec := s.now().UTC().Unix()
	if _, err := s.db.ExecContext(ctx, `UPDATE evm_wallets SET policy_json = ?, updated_at = ? WHERE id = ?`, string(polJSON), nowSec, cur.ID); err != nil {
		return EVMWalletPublic{}, err
	}
	_ = s.appendAuditLocked(ctx, cur.ID, "evm_policy_updated", firstStr(actor, "owner"),
		fmt.Sprintf("Updated EVM policy mode=%s agents=%t", norm.ApprovalMode, norm.AllowAgents), "")
	return s.getEVMWalletLocked(ctx, cur.ID)
}

// RenameEVMWallet updates the display name of an EVM wallet without touching its handle, key, or policy.
func (s *Service) RenameEVMWallet(ctx context.Context, walletID, name, actor string) (EVMWalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return EVMWalletPublic{}, errors.New("custody store closed")
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" || len([]rune(cleanName)) > 64 {
		return EVMWalletPublic{}, errors.New("wallet name must be 1–64 characters")
	}
	cur, err := s.getEVMWalletLocked(ctx, walletID)
	if err != nil {
		return EVMWalletPublic{}, err
	}
	nowSec := s.now().UTC().Unix()
	if _, err := s.db.ExecContext(ctx, `UPDATE evm_wallets SET name = ?, updated_at = ? WHERE id = ?`, cleanName, nowSec, cur.ID); err != nil {
		return EVMWalletPublic{}, err
	}
	_ = s.appendAuditLocked(ctx, cur.ID, "evm_wallet_renamed", firstStr(actor, "owner"),
		fmt.Sprintf("Renamed EVM wallet %q -> %q", cur.Name, cleanName), "")
	return s.getEVMWalletLocked(ctx, cur.ID)
}

// SetEVMFreeze freezes or unfreezes an EVM wallet.
func (s *Service) SetEVMFreeze(ctx context.Context, walletID string, frozen bool, reason, actor string) (EVMWalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return EVMWalletPublic{}, errors.New("custody store closed")
	}
	cur, err := s.getEVMWalletLocked(ctx, walletID)
	if err != nil {
		return EVMWalletPublic{}, err
	}
	cur.Policy.Frozen = frozen
	polJSON, _ := json.Marshal(cur.Policy)
	nowSec := s.now().UTC().Unix()
	if _, err := s.db.ExecContext(ctx, `UPDATE evm_wallets SET policy_json = ?, updated_at = ? WHERE id = ?`, string(polJSON), nowSec, cur.ID); err != nil {
		return EVMWalletPublic{}, err
	}
	action := "evm_wallet_frozen"
	if !frozen {
		action = "evm_wallet_unfrozen"
	}
	_ = s.appendAuditLocked(ctx, cur.ID, action, firstStr(actor, "owner"), firstStr(reason, action), "")
	return s.getEVMWalletLocked(ctx, cur.ID)
}

// DeleteEVMWallet removes an EVM wallet and its local ledger/usage rows.
func (s *Service) DeleteEVMWallet(ctx context.Context, walletID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return false, errors.New("custody store closed")
	}
	cur, err := s.getEVMWalletLocked(ctx, walletID)
	if err != nil {
		return false, err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM evm_wallets WHERE id = ?`, cur.ID)
	if err != nil {
		return false, err
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM evm_daily_usage WHERE wallet_id = ?`, cur.ID)
	_, _ = s.db.ExecContext(ctx, `DELETE FROM evm_token_daily_usage WHERE wallet_id = ?`, cur.ID)
	_, _ = s.db.ExecContext(ctx, `DELETE FROM evm_ledger WHERE wallet_id = ?`, cur.ID)
	affected, _ := res.RowsAffected()
	if affected > 0 {
		_ = s.appendAuditLocked(ctx, cur.ID, "evm_wallet_deleted", "owner", "Removed EVM wallet "+cur.Address, "")
	}
	return affected > 0, nil
}

func (s *Service) callEVMWithFallback(ctx context.Context, creds sealedRPCPayload, fn func(endpoint string) error) error {
	err := fn(creds.PrimaryURL)
	if err != nil && strings.TrimSpace(creds.FallbackURL) != "" {
		if fbErr := fn(creds.FallbackURL); fbErr == nil {
			return nil
		}
	}
	return err
}

// FetchEVMBalance queries live native gas balance and optional ERC-20 token balances.
func (s *Service) FetchEVMBalance(ctx context.Context, walletID string, tokenContracts []string) (EVMBalanceResult, error) {
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return EVMBalanceResult{}, errors.New("custody store closed")
	}
	w, err := s.getEVMWalletLocked(ctx, walletID)
	if err != nil {
		s.mu.Unlock()
		return EVMBalanceResult{}, err
	}
	creds, err := s.unsealEVMWalletRPCLocked(ctx, w)
	s.mu.Unlock()
	if err != nil {
		return EVMBalanceResult{}, err
	}

	client := s.evmHTTPClient()
	start := time.Now()
	var (
		chainID   uint64
		balWeiHex string
		tokensOut = make([]EVMTokenBalance, 0, len(tokenContracts))
		usedEndpt = creds.PrimaryURL
	)
	err = s.callEVMWithFallback(ctx, creds, func(ep string) error {
		usedEndpt = ep
		cid, _, pErr := probeEVMRPC(ctx, client, ep)
		if pErr != nil {
			return pErr
		}
		if bErr := evmJSONRPCCall(ctx, client, ep, "eth_getBalance", []any{w.Address, "latest"}, &balWeiHex); bErr != nil {
			return bErr
		}
		chainID = cid
		return nil
	})
	if err != nil {
		return EVMBalanceResult{}, err
	}
	balWei, err := parseHexBigInt(balWeiHex)
	if err != nil {
		return EVMBalanceResult{}, err
	}

	calldataBal, _ := EncodeERC20BalanceOf(w.Address)
	for _, rawContract := range tokenContracts {
		canonContract, cErr := venuecrypto.ValidateEthereumAddress(rawContract)
		if cErr != nil {
			continue
		}
		var rawHex string
		cCall := map[string]string{
			"to":   canonContract,
			"data": "0x" + hex.EncodeToString(calldataBal),
		}
		if err := evmJSONRPCCall(ctx, client, usedEndpt, "eth_call", []any{cCall, "latest"}, &rawHex); err != nil {
			continue
		}
		amt, pErr := parseHexBigInt(rawHex)
		if pErr != nil {
			continue
		}
		dec := 18
		var decHex string
		if dErr := evmJSONRPCCall(ctx, client, usedEndpt, "eth_call", []any{
			map[string]string{"to": canonContract, "data": "0x313ce567"},
			"latest",
		}, &decHex); dErr == nil {
			if parsedDec, ok := DecodeABIUint8(decHex); ok {
				dec = parsedDec
			}
		}
		sym := canonContract[:6] + "…" + canonContract[len(canonContract)-4:]
		var symHex string
		if sErr := evmJSONRPCCall(ctx, client, usedEndpt, "eth_call", []any{
			map[string]string{"to": canonContract, "data": "0x95d89b41"},
			"latest",
		}, &symHex); sErr == nil {
			if parsedSym, ok := DecodeABIStringOrBytes32(symHex); ok {
				sym = parsedSym
			}
		}
		tokensOut = append(tokensOut, EVMTokenBalance{
			Contract: canonContract,
			Symbol:   sym,
			Decimals: dec,
			Raw:      amt.String(),
			UI:       FormatTokenUnits(amt, dec),
		})
	}

	return EVMBalanceResult{
		WalletID:    w.ID,
		Address:     w.Address,
		ChainID:     chainID,
		NetworkName: evmChainName(chainID),
		RPCHost:     evmRPCHostLabel(usedEndpt),
		BalanceWei:  balWei.String(),
		BalanceETH:  FormatBaseUnitsToDecimal(balWei, 18),
		Tokens:      tokensOut,
		LatencyMs:   max(int64(1), time.Since(start).Milliseconds()),
		FetchedAt:   s.now().UTC().Unix(),
	}, nil
}

func (s *Service) resolveEVMDestinationLocked(ctx context.Context, rawTo string) (string, error) {
	trimmed := strings.TrimSpace(rawTo)
	if strings.HasPrefix(trimmed, "@wallet:") {
		target, err := s.getEVMWalletLocked(ctx, trimmed)
		if err != nil {
			return "", fmt.Errorf("unknown destination wallet handle %q", trimmed)
		}
		return target.Address, nil
	}
	return venuecrypto.ValidateEthereumAddress(trimmed)
}

// SendEVMTransfer enforces policy caps, gas reserve, recipient allowlist, signs an EIP-1559 tx,
// broadcasts via JSON-RPC, and records daily spend and ledger history.
func (s *Service) SendEVMTransfer(ctx context.Context, walletID string, req EVMSendRequest, actor string) (EVMLedgerEntry, error) {
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return EVMLedgerEntry{}, errors.New("custody store closed")
	}
	if frozen, reason := s.isGlobalFrozenLocked(ctx); frozen {
		s.mu.Unlock()
		return EVMLedgerEntry{}, fmt.Errorf("%w: global freeze active (%s)", ErrPolicyDenied, reason)
	}
	s.checkIdleLockLocked(ctx)
	if s.vaultLocked || len(s.masterKey) != masterKeyBytes {
		s.mu.Unlock()
		return EVMLedgerEntry{}, ErrVaultLocked
	}
	w, err := s.getEVMWalletLocked(ctx, walletID)
	if err != nil {
		s.mu.Unlock()
		return EVMLedgerEntry{}, err
	}
	if w.Role == EVMRoleWatch || w.Custody != EVMCustodyNativeSigner {
		s.mu.Unlock()
		return EVMLedgerEntry{}, fmt.Errorf("%w: watch-only EVM wallets cannot sign transactions", ErrRoleDenied)
	}
	if w.Policy.Frozen {
		s.mu.Unlock()
		return EVMLedgerEntry{}, fmt.Errorf("%w: EVM wallet is frozen", ErrPolicyDenied)
	}
	if w.Policy.Archived {
		s.mu.Unlock()
		return EVMLedgerEntry{}, fmt.Errorf("%w: archived EVM wallet cannot sign transactions", ErrPolicyDenied)
	}
	maxPerTxWei, _ := parseBigUintOrZero(w.Policy.MaxPerTxWei)
	maxDailyWei, _ := parseBigUintOrZero(w.Policy.MaxDailyWei)
	if !req.DryRun && (maxPerTxWei.Sign() <= 0 || maxDailyWei.Sign() <= 0) {
		s.mu.Unlock()
		return EVMLedgerEntry{}, fmt.Errorf("%w: EVM transfer limit is 0 (raise per-tx and daily limits to send)", ErrPolicyDenied)
	}
	destAddr, err := s.resolveEVMDestinationLocked(ctx, req.To)
	if err != nil {
		s.mu.Unlock()
		return EVMLedgerEntry{}, err
	}
	if len(w.Policy.AllowedRecipients) > 0 {
		matched := false
		for _, allowed := range w.Policy.AllowedRecipients {
			resolvedAllowed, rErr := s.resolveEVMDestinationLocked(ctx, allowed)
			if rErr == nil && strings.EqualFold(resolvedAllowed, destAddr) {
				matched = true
				break
			}
		}
		if !matched {
			s.mu.Unlock()
			return EVMLedgerEntry{}, fmt.Errorf("%w: recipient %s is not in allowedRecipients", ErrPolicyDenied, destAddr)
		}
	}
	creds, err := s.unsealEVMWalletRPCLocked(ctx, w)
	s.mu.Unlock()
	if err != nil {
		return EVMLedgerEntry{}, err
	}
	if req.ChainID > 0 && w.RPC.ChainID > 0 && req.ChainID != w.RPC.ChainID {
		pubURL, _, ok := publicEVMRPCByChainID(req.ChainID)
		if !ok {
			return EVMLedgerEntry{}, fmt.Errorf("unsupported target EVM chainId %d", req.ChainID)
		}
		creds = sealedRPCPayload{PrimaryURL: pubURL}
	}

	isERC20 := strings.TrimSpace(req.TokenContract) != ""
	var tokenContract string
	if isERC20 {
		tokenContract, err = venuecrypto.ValidateEthereumAddress(req.TokenContract)
		if err != nil {
			return EVMLedgerEntry{}, fmt.Errorf("invalid tokenContract: %w", err)
		}
		if req.Decimals < 0 || req.Decimals > 18 {
			return EVMLedgerEntry{}, errors.New("token decimals must be between 1 and 18")
		}
		if w.Role == EVMRoleVault && len(w.Policy.AllowedRecipients) == 0 {
			return EVMLedgerEntry{}, fmt.Errorf("%w: vault EVM wallets require explicit allowedRecipients for ERC-20 transfers", ErrPolicyDenied)
		}
	}
	decimals := 18
	if isERC20 {
		decimals = req.Decimals
	}
	var amountUnits *big.Int
	var calldata []byte
	toHex := destAddr
	if !isERC20 {
		if strings.TrimSpace(req.AmountWei) != "" {
			amountUnits, err = parseBigUintOrZero(req.AmountWei)
		} else {
			amountUnits, err = ParseDecimalToBaseUnits(req.AmountEth, 18)
		}
		if err != nil {
			return EVMLedgerEntry{}, err
		}
		if amountUnits.Sign() <= 0 {
			return EVMLedgerEntry{}, errors.New("transfer amount must be positive")
		}
	} else {
		toHex = tokenContract
		if decimals > 0 {
			if strings.TrimSpace(req.AmountWei) != "" {
				amountUnits, err = parseBigUintOrZero(req.AmountWei)
			} else {
				amountUnits, err = ParseDecimalToBaseUnits(req.AmountEth, decimals)
			}
			if err != nil {
				return EVMLedgerEntry{}, err
			}
			if amountUnits.Sign() <= 0 {
				return EVMLedgerEntry{}, errors.New("transfer amount must be positive")
			}
			calldata, err = EncodeERC20Transfer(destAddr, amountUnits)
			if err != nil {
				return EVMLedgerEntry{}, err
			}
		}
	}
	toBytes, _, err := DecodeEVMAddressBytes(toHex)
	if err != nil {
		return EVMLedgerEntry{}, err
	}

	// Serialize per wallet across ALL chains so concurrent sends on different L1/L2 chains
	// cannot race the shared Mainnet cross-chain daily spending limit.
	unlockSend := s.lockEVMSend(w.ID, 0)
	defer unlockSend()

	client := s.evmHTTPClient()
	var (
		chainID    uint64
		nonce      uint64
		balanceWei *big.Int
		maxPrioFee *big.Int
		maxFeeGas  *big.Int
		usedEndpt  = creds.PrimaryURL
	)
	err = s.callEVMWithFallback(ctx, creds, func(ep string) error {
		usedEndpt = ep
		cid, _, pErr := probeEVMRPC(ctx, client, ep)
		if pErr != nil {
			return pErr
		}
		if req.ChainID > 0 && cid != req.ChainID {
			return fmt.Errorf("EVM RPC chainId %d does not match requested chainId %d", cid, req.ChainID)
		}
		if !req.DryRun && !s.cfg.FixtureMode && !s.isMainnetCustodyAllowed() && !isEVMTestnetChainID(cid) {
			return fmt.Errorf("%w: Mainnet EVM signing is disabled (enable Live Mainnet Trading in Settings -> Security or start signer with --allow-mainnet-custody)", ErrPolicyDenied)
		}
		var nonceHex, balHex string
		if nErr := evmJSONRPCCall(ctx, client, ep, "eth_getTransactionCount", []any{w.Address, "pending"}, &nonceHex); nErr != nil {
			return nErr
		}
		nVal, pErr := parseHexUint64(nonceHex)
		if pErr != nil {
			return pErr
		}
		if bErr := evmJSONRPCCall(ctx, client, ep, "eth_getBalance", []any{w.Address, "latest"}, &balHex); bErr != nil {
			return bErr
		}
		bVal, pErr := parseHexBigInt(balHex)
		if pErr != nil {
			return pErr
		}
		chainID = cid
		nonce = nVal
		balanceWei = bVal
		return nil
	})
	if err != nil {
		return EVMLedgerEntry{}, err
	}

	if isERC20 && decimals == 0 {
		var decHex string
		if dErr := evmJSONRPCCall(ctx, client, usedEndpt, "eth_call", []any{
			map[string]string{"to": tokenContract, "data": "0x313ce567"},
			"latest",
		}, &decHex); dErr != nil {
			return EVMLedgerEntry{}, fmt.Errorf("%w: unable to verify ERC-20 token decimals on-chain (%v); specify decimals explicitly", ErrPolicyDenied, dErr)
		}
		parsedDec, ok := DecodeABIUint8(decHex)
		if !ok || parsedDec <= 0 || parsedDec > 18 {
			return EVMLedgerEntry{}, fmt.Errorf("%w: unable to decode ERC-20 token decimals on-chain; specify decimals explicitly", ErrPolicyDenied)
		}
		decimals = parsedDec
		if strings.TrimSpace(req.AmountWei) != "" {
			amountUnits, err = parseBigUintOrZero(req.AmountWei)
		} else {
			amountUnits, err = ParseDecimalToBaseUnits(req.AmountEth, decimals)
		}
		if err != nil {
			return EVMLedgerEntry{}, err
		}
		if amountUnits.Sign() <= 0 {
			return EVMLedgerEntry{}, errors.New("transfer amount must be positive")
		}
		calldata, err = EncodeERC20Transfer(destAddr, amountUnits)
		if err != nil {
			return EVMLedgerEntry{}, err
		}
	}

	maxFeeCeiling := big.NewInt(MaxEVMFeePerGasWei)
	if strings.TrimSpace(req.MaxPriorityWei) != "" {
		maxPrioFee, err = parseBigUintOrZero(req.MaxPriorityWei)
		if err != nil {
			return EVMLedgerEntry{}, err
		}
		if maxPrioFee.Cmp(maxFeeCeiling) > 0 {
			return EVMLedgerEntry{}, fmt.Errorf("%w: maxPriorityWei exceeds safety ceiling (5000 gwei)", ErrPolicyDenied)
		}
	} else {
		var prioHex string
		if evmJSONRPCCall(ctx, client, usedEndpt, "eth_maxPriorityFeePerGas", []any{}, &prioHex) == nil {
			if p, pErr := parseHexBigInt(prioHex); pErr == nil && p.Sign() > 0 {
				maxPrioFee = p
			}
		}
		if maxPrioFee == nil {
			maxPrioFee = big.NewInt(1_500_000_000) // 1.5 gwei fallback
		}
		if maxPrioFee.Cmp(maxFeeCeiling) > 0 {
			return EVMLedgerEntry{}, fmt.Errorf("%w: RPC maxPriorityFeePerGas exceeds safety ceiling (5000 gwei)", ErrPolicyDenied)
		}
	}

	if strings.TrimSpace(req.MaxFeePerGasWei) != "" {
		maxFeeGas, err = parseBigUintOrZero(req.MaxFeePerGasWei)
		if err != nil {
			return EVMLedgerEntry{}, err
		}
		if maxFeeGas.Cmp(maxFeeCeiling) > 0 {
			return EVMLedgerEntry{}, fmt.Errorf("%w: maxFeePerGasWei exceeds safety ceiling (5000 gwei)", ErrPolicyDenied)
		}
	} else {
		var block struct {
			BaseFeePerGas string `json:"baseFeePerGas"`
		}
		if evmJSONRPCCall(ctx, client, usedEndpt, "eth_getBlockByNumber", []any{"latest", false}, &block) == nil && block.BaseFeePerGas != "" {
			if bf, bErr := parseHexBigInt(block.BaseFeePerGas); bErr == nil && bf.Sign() > 0 {
				maxFeeGas = new(big.Int).Add(new(big.Int).Mul(bf, big.NewInt(2)), maxPrioFee)
			}
		}
		if maxFeeGas == nil {
			var gpHex string
			if evmJSONRPCCall(ctx, client, usedEndpt, "eth_gasPrice", []any{}, &gpHex) == nil {
				if gp, gErr := parseHexBigInt(gpHex); gErr == nil && gp.Sign() > 0 {
					maxFeeGas = new(big.Int).Add(gp, maxPrioFee)
				}
			}
		}
		if maxFeeGas == nil {
			maxFeeGas = new(big.Int).Mul(maxPrioFee, big.NewInt(2))
		}
		if maxFeeGas.Cmp(maxFeeCeiling) > 0 {
			return EVMLedgerEntry{}, fmt.Errorf("%w: RPC maxFeePerGas exceeds safety ceiling (5000 gwei)", ErrPolicyDenied)
		}
	}
	if maxFeeGas.Cmp(maxPrioFee) < 0 {
		maxFeeGas = new(big.Int).Set(maxPrioFee)
	}

	gasLimit := req.GasLimit
	if gasLimit > 0 {
		if gasLimit < MinEVMGasLimit || gasLimit > MaxEVMGasLimit {
			return EVMLedgerEntry{}, fmt.Errorf("%w: gasLimit %d out of allowed bounds (%d..%d)", ErrPolicyDenied, gasLimit, MinEVMGasLimit, MaxEVMGasLimit)
		}
	}
	if gasLimit == 0 {
		valHex := "0x0"
		if !isERC20 && amountUnits.Sign() > 0 {
			valHex = "0x" + amountUnits.Text(16)
		}
		callObj := map[string]any{
			"from":  w.Address,
			"to":    toHex,
			"value": valHex,
		}
		if len(calldata) > 0 {
			callObj["data"] = "0x" + hex.EncodeToString(calldata)
		}
		var estHex string
		if gErr := evmJSONRPCCall(ctx, client, usedEndpt, "eth_estimateGas", []any{callObj}, &estHex); gErr == nil {
			if estGas, pErr := parseHexUint64(estHex); pErr == nil && estGas > 0 {
				buffered := (estGas*120 + 99) / 100
				if buffered < 21_000 {
					buffered = 21_000
				} else if buffered > 1_500_000 {
					buffered = 1_500_000
				}
				gasLimit = buffered
			}
		} else if !strings.Contains(gErr.Error(), "-32601") {
			return EVMLedgerEntry{}, fmt.Errorf("EVM gas simulation failed: %w", gErr)
		}
		if gasLimit == 0 {
			if isERC20 {
				gasLimit = 100_000
			} else {
				gasLimit = 21_000
			}
		}
	}
	if isERC20 {
		balCallBytes, eErr := EncodeERC20BalanceOf(w.Address)
		if eErr != nil {
			return EVMLedgerEntry{}, eErr
		}
		balCallData := "0x" + hex.EncodeToString(balCallBytes)
		var tokBalHex string
		if tbErr := evmJSONRPCCall(ctx, client, usedEndpt, "eth_call", []any{map[string]any{"to": tokenContract, "data": balCallData}, "latest"}, &tokBalHex); tbErr != nil {
			if !strings.Contains(tbErr.Error(), "-32601") {
				return EVMLedgerEntry{}, fmt.Errorf("ERC-20 balanceOf verification failed: %w", tbErr)
			}
		} else {
			tokBal, pErr := parseHexBigInt(tokBalHex)
			if pErr != nil {
				return EVMLedgerEntry{}, fmt.Errorf("invalid ERC-20 balanceOf response: %w", pErr)
			}
			if tokBal.Cmp(amountUnits) < 0 {
				return EVMLedgerEntry{}, fmt.Errorf("%w: insufficient ERC-20 balance (%s available, %s requested)", ErrPolicyDenied,
					FormatBaseUnitsToDecimal(tokBal, decimals), FormatBaseUnitsToDecimal(amountUnits, decimals))
			}
		}
	}
	maxGasCost := new(big.Int).Mul(maxFeeGas, new(big.Int).SetUint64(gasLimit))
	txValueWei := big.NewInt(0)
	if !isERC20 {
		txValueWei = amountUnits
	}

	// Enforce reserve & policy caps atomically before decrypting & signing.
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return EVMLedgerEntry{}, errors.New("custody store closed")
	}
	if frozen, reason := s.isGlobalFrozenLocked(ctx); frozen {
		s.mu.Unlock()
		return EVMLedgerEntry{}, fmt.Errorf("%w: global freeze active (%s)", ErrPolicyDenied, reason)
	}
	w, err = s.getEVMWalletLocked(ctx, walletID)
	if err != nil {
		s.mu.Unlock()
		return EVMLedgerEntry{}, err
	}
	if w.Policy.Frozen {
		s.mu.Unlock()
		return EVMLedgerEntry{}, fmt.Errorf("%w: EVM wallet is frozen", ErrPolicyDenied)
	}
	if w.Policy.Archived {
		s.mu.Unlock()
		return EVMLedgerEntry{}, fmt.Errorf("%w: archived EVM wallet cannot sign transactions", ErrPolicyDenied)
	}
	if len(w.Policy.AllowedRecipients) > 0 {
		matched := false
		for _, allowed := range w.Policy.AllowedRecipients {
			resolvedAllowed, rErr := s.resolveEVMDestinationLocked(ctx, allowed)
			if rErr == nil && strings.EqualFold(resolvedAllowed, destAddr) {
				matched = true
				break
			}
		}
		if !matched {
			s.mu.Unlock()
			return EVMLedgerEntry{}, fmt.Errorf("%w: recipient %s is not in allowedRecipients", ErrPolicyDenied, destAddr)
		}
	}
	if isERC20 && w.Role == EVMRoleVault && len(w.Policy.AllowedRecipients) == 0 {
		s.mu.Unlock()
		return EVMLedgerEntry{}, fmt.Errorf("%w: vault EVM wallets require explicit allowedRecipients for ERC-20 transfers", ErrPolicyDenied)
	}
	minReserveWei, _ := parseBigUintOrZero(w.Policy.MinReserveWei)
	requiredETH := new(big.Int).Add(new(big.Int).Add(txValueWei, maxGasCost), minReserveWei)
	if balanceWei.Cmp(requiredETH) < 0 {
		s.mu.Unlock()
		return EVMLedgerEntry{}, fmt.Errorf("%w: insufficient ETH balance after %s ETH gas/reserve floor", ErrPolicyDenied, FormatBaseUnitsToDecimal(minReserveWei, 18))
	}

	day := s.dayUTC()
	prevSpent, _ := s.getEVMDailyUsageLocked(ctx, w.ID, chainID, day)

	maxPerTxWei, _ = parseBigUintOrZero(w.Policy.MaxPerTxWei)
	maxDailyWei, _ = parseBigUintOrZero(w.Policy.MaxDailyWei)
	if !req.DryRun && (maxPerTxWei.Sign() <= 0 || maxDailyWei.Sign() <= 0) {
		s.mu.Unlock()
		return EVMLedgerEntry{}, fmt.Errorf("%w: EVM transfer limit is 0 (raise per-tx and daily limits to send)", ErrPolicyDenied)
	}

	// Include worst-case gas cost (gasLimit * maxFeePerGas) in native per-tx & cross-chain daily caps.
	totalNativeSpend := new(big.Int).Add(txValueWei, maxGasCost)
	if maxPerTxWei.Sign() > 0 && totalNativeSpend.Cmp(maxPerTxWei) > 0 {
		s.mu.Unlock()
		return EVMLedgerEntry{}, fmt.Errorf("%w: transfer+gas (%s ETH) exceeds maxPerTx (%s ETH)", ErrPolicyDenied,
			FormatBaseUnitsToDecimal(totalNativeSpend, 18), FormatBaseUnitsToDecimal(maxPerTxWei, 18))
	}
	if maxDailyWei.Sign() > 0 {
		newDaily := new(big.Int).Add(prevSpent, totalNativeSpend)
		if newDaily.Cmp(maxDailyWei) > 0 {
			s.mu.Unlock()
			return EVMLedgerEntry{}, fmt.Errorf("%w: daily limit (%s ETH) exceeded including gas across mainnet chains", ErrPolicyDenied, FormatBaseUnitsToDecimal(maxDailyWei, 18))
		}
	}

	if isERC20 {
		var matchedCap *EVMAssetCap
		for i := range w.Policy.TokenCaps {
			if strings.EqualFold(strings.TrimSpace(w.Policy.TokenCaps[i].Contract), tokenContract) {
				c := w.Policy.TokenCaps[i]
				matchedCap = &c
				break
			}
		}
		var maxTokPerTx, maxTokDaily *big.Int
		if matchedCap != nil {
			maxTokPerTx, _ = parseBigUintOrZero(matchedCap.MaxPerTxRaw)
			maxTokDaily, _ = parseBigUintOrZero(matchedCap.MaxDailyRaw)
			if maxTokPerTx.Sign() <= 0 || maxTokDaily.Sign() <= 0 {
				s.mu.Unlock()
				return EVMLedgerEntry{}, fmt.Errorf("%w: ERC-20 token %s has 0 spend cap", ErrPolicyDenied, tokenContract)
			}
		} else if len(w.Policy.TokenCaps) > 0 {
			s.mu.Unlock()
			return EVMLedgerEntry{}, fmt.Errorf("%w: ERC-20 token %s is not allowlisted in wallet tokenCaps", ErrPolicyDenied, tokenContract)
		} else if w.Role == EVMRoleVault {
			s.mu.Unlock()
			return EVMLedgerEntry{}, fmt.Errorf("%w: vault EVM wallets require explicit tokenCaps for ERC-20 transfers", ErrPolicyDenied)
		} else {
			maxTokPerTx = defaultEVMERC20CapUnits(maxPerTxWei, decimals)
			maxTokDaily = defaultEVMERC20CapUnits(maxDailyWei, decimals)
		}
		if maxTokPerTx.Sign() > 0 && amountUnits.Cmp(maxTokPerTx) > 0 {
			s.mu.Unlock()
			return EVMLedgerEntry{}, fmt.Errorf("%w: ERC-20 amount %s exceeds per-tx cap (%s)", ErrPolicyDenied,
				FormatBaseUnitsToDecimal(amountUnits, decimals), FormatBaseUnitsToDecimal(maxTokPerTx, decimals))
		}
		prevTokSpent, _ := s.getEVMTokenDailyUsageLocked(ctx, w.ID, chainID, tokenContract, day)
		if maxTokDaily.Sign() > 0 && new(big.Int).Add(prevTokSpent, amountUnits).Cmp(maxTokDaily) > 0 {
			s.mu.Unlock()
			return EVMLedgerEntry{}, fmt.Errorf("%w: ERC-20 daily cap (%s) exceeded", ErrPolicyDenied,
				FormatBaseUnitsToDecimal(maxTokDaily, decimals))
		}
	}

	if req.DryRun {
		s.mu.Unlock()
		return EVMLedgerEntry{
			WalletID:    w.ID,
			ChainID:     chainID,
			RPCHost:     evmRPCHostLabel(usedEndpt),
			ToAddress:   destAddr,
			AssetSymbol: firstStr(strings.TrimSpace(req.TokenSymbol), "ETH"),
			AmountRaw:   amountUnits.String(),
			Kind:        "dry_run",
			State:       "simulated",
			CreatedAt:   s.now().UTC().Unix(),
		}, nil
	}

	var kn, kc []byte
	if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM evm_wallets WHERE id = ?`, w.ID).Scan(&kn, &kc); err != nil {
		s.mu.Unlock()
		return EVMLedgerEntry{}, err
	}
	privKey, err := s.openBytes("custody-evm:"+w.ID+":"+w.Address, kn, kc)
	if err != nil {
		s.mu.Unlock()
		return EVMLedgerEntry{}, err
	}
	rawTx, txHash, signErr := SignEVMType2Tx(privKey, EVMType2Tx{
		ChainID:              chainID,
		Nonce:                nonce,
		MaxPriorityFeePerGas: maxPrioFee,
		MaxFeePerGas:         maxFeeGas,
		GasLimit:             gasLimit,
		To:                   toBytes,
		Value:                txValueWei,
		Data:                 calldata,
	})
	clear(privKey)
	if signErr != nil {
		s.mu.Unlock()
		return EVMLedgerEntry{}, signErr
	}
	// Reserve native+gas (and ERC-20 token) daily spend atomically BEFORE broadcast so
	// timeouts or crashes can never leak uncharged spend across chains.
	if rErr := s.adjustEVMDailyUsageLocked(ctx, w.ID, chainID, day, totalNativeSpend, 1); rErr != nil {
		s.mu.Unlock()
		return EVMLedgerEntry{}, rErr
	}
	if isERC20 {
		if rErr := s.adjustEVMTokenDailyUsageLocked(ctx, w.ID, chainID, tokenContract, day, amountUnits, 1); rErr != nil {
			_ = s.adjustEVMDailyUsageLocked(ctx, w.ID, chainID, day, new(big.Int).Neg(totalNativeSpend), -1)
			s.mu.Unlock()
			return EVMLedgerEntry{}, rErr
		}
	}
	s.mu.Unlock()

	var rpcHash string
	rawHex := "0x" + hex.EncodeToString(rawTx)
	bErr := evmJSONRPCCall(ctx, client, usedEndpt, "eth_sendRawTransaction", []any{rawHex}, &rpcHash)
	if strings.TrimSpace(rpcHash) != "" {
		txHash = rpcHash
	}

	state := "broadcast"
	errMsg := ""
	if bErr != nil {
		state = "failed"
		errMsg = bErr.Error()
	} else if txHash != "" {
		var rcpt struct {
			Status string `json:"status"`
		}
		if rErr := evmJSONRPCCall(ctx, client, usedEndpt, "eth_getTransactionReceipt", []any{txHash}, &rcpt); rErr == nil {
			switch strings.ToLower(strings.TrimSpace(rcpt.Status)) {
			case "0x1":
				state = "confirmed"
			case "0x0":
				state = "failed"
				errMsg = "EVM transaction reverted on-chain"
			}
		}
	}

	kind := "native_transfer"
	sym := "ETH"
	if isERC20 {
		kind = "erc20_transfer"
		sym = firstStr(strings.TrimSpace(req.TokenSymbol), tokenContract[:6]+"…"+tokenContract[len(tokenContract)-4:])
	}
	entryID, _ := randomHexID("evm_tx", 8)
	nowSec := s.now().UTC().Unix()
	entry := EVMLedgerEntry{
		ID:          entryID,
		WalletID:    w.ID,
		ChainID:     chainID,
		RPCHost:     evmRPCHostLabel(usedEndpt),
		TxHash:      txHash,
		ToAddress:   destAddr,
		AssetSymbol: sym,
		AmountRaw:   amountUnits.String(),
		Kind:        kind,
		State:       state,
		ErrorMsg:    errMsg,
		CreatedAt:   nowSec,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		_, _ = s.db.ExecContext(ctx, `
INSERT INTO evm_ledger (id, wallet_id, chain_id, tx_hash, to_address, asset_symbol, amount_raw, kind, state, error_msg, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			entry.ID, entry.WalletID, entry.ChainID, entry.TxHash, entry.ToAddress, entry.AssetSymbol,
			entry.AmountRaw, entry.Kind, entry.State, entry.ErrorMsg, entry.CreatedAt,
		)
		// Roll back pre-broadcast reservation ONLY on deterministic pre-broadcast RPC rejection
		// (never on ambiguous transport timeouts/5xx where tx may have entered the mempool).
		if bErr != nil && isDeterministicEVMPreBroadcastError(bErr) {
			_ = s.adjustEVMDailyUsageLocked(ctx, w.ID, chainID, day, new(big.Int).Neg(totalNativeSpend), -1)
			if isERC20 {
				_ = s.adjustEVMTokenDailyUsageLocked(ctx, w.ID, chainID, tokenContract, day, new(big.Int).Neg(amountUnits), -1)
			}
		}
		_ = s.appendAuditLocked(ctx, w.ID, "evm_tx_"+state, firstStr(actor, "owner"),
			fmt.Sprintf("%s %s %s to %s hash=%s", state, FormatBaseUnitsToDecimal(amountUnits, decimals), sym, destAddr, txHash), "")
	}
	if bErr != nil {
		return entry, bErr
	}
	return entry, nil
}

// SignEVMTypedData signs an allowlisted EIP-712 digest using an EVM native wallet under policy guardrails.
func (s *Service) SignEVMTypedData(ctx context.Context, walletID string, req EVMSignTypedDataRequest, actor string) (EVMSignedTypedData, error) {
	shBytes, err := hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(req.StructHashHex), "0x"))
	if err != nil || len(shBytes) != 32 {
		return EVMSignedTypedData{}, errors.New("structHashHex must be a 32-byte hex digest")
	}
	if err := ValidateAllowedEVMTypedData(req.Domain, req.PrimaryType); err != nil {
		return EVMSignedTypedData{}, err
	}
	var structHash [32]byte
	copy(structHash[:], shBytes)
	domSep, err := venuecrypto.EIP712DomainSeparator(req.Domain)
	if err != nil {
		return EVMSignedTypedData{}, err
	}
	var domainChainID uint64
	if req.Domain.ChainID != nil && req.Domain.ChainID.IsUint64() {
		domainChainID = req.Domain.ChainID.Uint64()
	}
	if !s.cfg.FixtureMode && !s.isMainnetCustodyAllowed() && (domainChainID == 0 || !isEVMTestnetChainID(domainChainID)) {
		return EVMSignedTypedData{}, fmt.Errorf("%w: Mainnet EVM signing is disabled (enable Live Mainnet Trading in Settings -> Security or start signer with --allow-mainnet-custody)", ErrPolicyDenied)
	}
	digest := venuecrypto.EIP712Digest(domSep, structHash)

	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return EVMSignedTypedData{}, errors.New("custody store closed")
	}
	if frozen, reason := s.isGlobalFrozenLocked(ctx); frozen {
		s.mu.Unlock()
		return EVMSignedTypedData{}, fmt.Errorf("%w: global freeze active (%s)", ErrPolicyDenied, reason)
	}
	s.checkIdleLockLocked(ctx)
	if s.vaultLocked || len(s.masterKey) != masterKeyBytes {
		s.mu.Unlock()
		return EVMSignedTypedData{}, ErrVaultLocked
	}
	w, err := s.getEVMWalletLocked(ctx, walletID)
	if err != nil {
		s.mu.Unlock()
		return EVMSignedTypedData{}, err
	}
	if w.Role == EVMRoleWatch || w.Custody != EVMCustodyNativeSigner {
		s.mu.Unlock()
		return EVMSignedTypedData{}, fmt.Errorf("%w: watch-only EVM wallets cannot sign messages", ErrRoleDenied)
	}
	if w.Role == EVMRoleVault {
		s.mu.Unlock()
		return EVMSignedTypedData{}, fmt.Errorf("%w: EVM vault wallets cannot sign typed data", ErrRoleDenied)
	}
	if w.Policy.Frozen {
		s.mu.Unlock()
		return EVMSignedTypedData{}, fmt.Errorf("%w: EVM wallet is frozen", ErrPolicyDenied)
	}
	if w.Policy.Archived {
		s.mu.Unlock()
		return EVMSignedTypedData{}, fmt.Errorf("%w: archived EVM wallet cannot sign messages", ErrPolicyDenied)
	}
	var kn, kc []byte
	if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM evm_wallets WHERE id = ?`, w.ID).Scan(&kn, &kc); err != nil {
		s.mu.Unlock()
		return EVMSignedTypedData{}, err
	}
	privKey, err := s.openBytes("custody-evm:"+w.ID+":"+w.Address, kn, kc)
	if err != nil {
		s.mu.Unlock()
		return EVMSignedTypedData{}, err
	}
	sig, err := venuecrypto.SignSecp256k1Digest(privKey, digest)
	clear(privKey)
	if err != nil {
		s.mu.Unlock()
		return EVMSignedTypedData{}, err
	}
	_ = s.appendAuditLocked(ctx, w.ID, "evm_typed_data_signed", firstStr(actor, "owner"),
		"Signed EIP-712 digest "+hex.EncodeToString(digest[:8]), "")
	s.mu.Unlock()

	return EVMSignedTypedData{
		Address: w.Address,
		Digest:  "0x" + hex.EncodeToString(digest[:]),
		R:       sig.RHex(),
		S:       sig.SHex(),
		V:       sig.V,
		Hex:     sig.Hex(),
	}, nil
}

// ListEVMLedger returns recent locally recorded EVM transactions for a wallet.
func (s *Service) ListEVMLedger(ctx context.Context, walletID string, limit int) ([]EVMLedgerEntry, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, errors.New("custody store closed")
	}
	w, err := s.getEVMWalletLocked(ctx, walletID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, wallet_id, chain_id, tx_hash, to_address, asset_symbol, amount_raw, kind, state, error_msg, created_at
FROM evm_ledger WHERE wallet_id = ? ORDER BY created_at DESC LIMIT ?`, w.ID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]EVMLedgerEntry, 0)
	for rows.Next() {
		var e EVMLedgerEntry
		if err := rows.Scan(&e.ID, &e.WalletID, &e.ChainID, &e.TxHash, &e.ToAddress, &e.AssetSymbol, &e.AmountRaw, &e.Kind, &e.State, &e.ErrorMsg, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func evmRecoveryAAD(pkg EVMRecoveryPackage) []byte {
	return []byte(fmt.Sprintf("%s:v1:%s:%s:%s:%s:%d:%d:%d",
		pkg.Format, pkg.WalletID, pkg.Role, pkg.Address, pkg.KDF, pkg.KDFTime, pkg.KDFMemory, pkg.KDFThreads))
}

// ExportEVMEncryptedRecovery exports a password-protected Argon2id+AES-GCM EVM private key backup.
func (s *Service) ExportEVMEncryptedRecovery(ctx context.Context, walletID, passphrase, actor string) (archive []byte, fingerprint string, err error) {
	if len(strings.TrimSpace(passphrase)) < recoveryMinPass {
		return nil, "", fmt.Errorf("recovery passphrase must be at least %d characters", recoveryMinPass)
	}
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return nil, "", errors.New("custody store closed")
	}
	w, err := s.getEVMWalletLocked(ctx, walletID)
	if err != nil {
		s.mu.Unlock()
		return nil, "", err
	}
	if w.Custody != EVMCustodyNativeSigner {
		s.mu.Unlock()
		return nil, "", fmt.Errorf("%w: only native EVM wallets have an exportable key", ErrRoleDenied)
	}
	var kn, kc []byte
	if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM evm_wallets WHERE id = ?`, w.ID).Scan(&kn, &kc); err != nil {
		s.mu.Unlock()
		return nil, "", err
	}
	privKey, err := s.openBytes("custody-evm:"+w.ID+":"+w.Address, kn, kc)
	kdfT, kdfM, kdfP := s.kdfTime, s.kdfMemory, s.kdfThreads
	s.mu.Unlock()
	if err != nil {
		return nil, "", err
	}
	defer clear(privKey)

	salt, err := vault.RandomBytes(16)
	if err != nil {
		return nil, "", err
	}
	nonce, err := vault.RandomBytes(12)
	if err != nil {
		return nil, "", err
	}
	if err := s.acquireKDFSlot(ctx); err != nil {
		return nil, "", err
	}
	key := vault.DeriveKey(passphrase, salt, kdfT, kdfM, kdfP)
	s.releaseKDFSlot()
	defer clear(key)

	pkg := EVMRecoveryPackage{
		Version:    1,
		Format:     evmRecoveryFormat,
		WalletID:   w.ID,
		Role:       w.Role,
		Address:    w.Address,
		KDF:        "argon2id",
		KDFTime:    kdfT,
		KDFMemory:  kdfM,
		KDFThreads: kdfP,
		Salt:       salt,
		Nonce:      nonce,
	}
	ct, err := vault.SealAESGCM(key, nonce, privKey, evmRecoveryAAD(pkg))
	if err != nil {
		return nil, "", err
	}
	pkg.Ciphertext = ct
	archive, err = json.MarshalIndent(pkg, "", "  ")
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(archive)
	fp := hex.EncodeToString(sum[:])

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		_ = s.appendAuditLocked(ctx, w.ID, "evm_encrypted_recovery_exported", firstStr(actor, "owner"),
			"Exported Argon2id EVM backup fp="+fp[:16], "")
	}
	return archive, fp, nil
}

// ImportEVMEncryptedRecovery decrypts an EVM recovery archive and restores it into signer custody.
func (s *Service) ImportEVMEncryptedRecovery(ctx context.Context, archiveRaw []byte, passphrase, name, role, primaryRPCURL string) (EVMWalletPublic, error) {
	if len(archiveRaw) == 0 || len(archiveRaw) > 64*1024 {
		return EVMWalletPublic{}, errors.New("invalid recovery archive size")
	}
	var pkg EVMRecoveryPackage
	if err := json.Unmarshal(archiveRaw, &pkg); err != nil || pkg.Version != 1 || pkg.Format != evmRecoveryFormat {
		return EVMWalletPublic{}, errors.New("unsupported EVM encrypted recovery archive")
	}
	if pkg.KDF != "argon2id" || len(pkg.Salt) != 16 || len(pkg.Nonce) != 12 {
		return EVMWalletPublic{}, errors.New("invalid recovery KDF parameters")
	}
	if pkg.KDFTime < 1 || pkg.KDFTime > 8 || pkg.KDFThreads < 1 || pkg.KDFThreads > 8 {
		return EVMWalletPublic{}, errors.New("recovery KDF time/threads out of bounds")
	}
	minMem := uint32(16384)
	if s.cfg.FastKDF {
		minMem = 64
	}
	if pkg.KDFMemory < minMem || pkg.KDFMemory > 262144 {
		return EVMWalletPublic{}, errors.New("recovery KDF memory out of bounds")
	}
	if err := s.acquireKDFSlot(ctx); err != nil {
		return EVMWalletPublic{}, err
	}
	key := vault.DeriveKey(passphrase, pkg.Salt, pkg.KDFTime, pkg.KDFMemory, pkg.KDFThreads)
	s.releaseKDFSlot()
	defer clear(key)

	privKey, err := vault.OpenAESGCM(key, pkg.Nonce, pkg.Ciphertext, evmRecoveryAAD(pkg))
	defer clear(privKey)
	if err != nil || venuecrypto.ValidateSecp256k1PrivateKey(privKey) != nil {
		return EVMWalletPublic{}, ErrWrongPassword
	}
	uncomp65, _, err := venuecrypto.Secp256k1PublicKey(privKey)
	if err != nil {
		return EVMWalletPublic{}, err
	}
	addr, err := venuecrypto.EthereumAddressFromPublicKey(uncomp65)
	if err != nil || !strings.EqualFold(addr, pkg.Address) {
		return EVMWalletPublic{}, errors.New("recovered private key does not match backup address")
	}

	targetRole := strings.ToLower(strings.TrimSpace(role))
	if targetRole == "" {
		targetRole = pkg.Role
	}
	if pkg.Role == EVMRoleVault && targetRole != EVMRoleVault {
		return EVMWalletPublic{}, fmt.Errorf("%w: vault EVM backup cannot be downgraded to role %q", ErrRoleDenied, targetRole)
	}
	if targetRole != EVMRoleTrading && targetRole != EVMRoleVault {
		return EVMWalletPublic{}, errors.New("invalid restored EVM wallet role")
	}
	rpcStatus, canonRPC, err := s.resolveEVMCreateRPC(ctx, primaryRPCURL)
	if err != nil {
		return EVMWalletPublic{}, err
	}
	targetName := firstStr(strings.TrimSpace(name), "Restored EVM "+targetRole)
	return s.insertEVMWalletRecord(ctx, targetName, EVMCustodyNativeSigner, targetRole, addr, privKey, nil, rpcStatus, canonRPC, "owner-restore")
}

// ExportEVMRawPrivateKey exports the 0x hex secp256k1 private key strictly on owner.sock.
func (s *Service) ExportEVMRawPrivateKey(ctx context.Context, walletID string, ack bool) (EVMRawKeyExport, error) {
	if !ack {
		return EVMRawKeyExport{}, errors.New("explicit acknowledgement required before exporting raw private key")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return EVMRawKeyExport{}, errors.New("custody store closed")
	}
	w, err := s.getEVMWalletLocked(ctx, walletID)
	if err != nil {
		return EVMRawKeyExport{}, err
	}
	if w.Custody != EVMCustodyNativeSigner {
		return EVMRawKeyExport{}, fmt.Errorf("%w: only native EVM wallets have an exportable key", ErrRoleDenied)
	}
	var kn, kc []byte
	if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM evm_wallets WHERE id = ?`, w.ID).Scan(&kn, &kc); err != nil {
		return EVMRawKeyExport{}, err
	}
	privKey, err := s.openBytes("custody-evm:"+w.ID+":"+w.Address, kn, kc)
	if err != nil {
		return EVMRawKeyExport{}, err
	}
	defer clear(privKey)
	outHex := "0x" + hex.EncodeToString(privKey)
	_ = s.appendAuditLocked(ctx, w.ID, "evm_raw_key_exported", "owner-local",
		"Exported raw secp256k1 private key (custody reduced)", "")
	return EVMRawKeyExport{
		WalletID:      w.ID,
		Address:       w.Address,
		PrivateKeyHex: outHex,
	}, nil
}
