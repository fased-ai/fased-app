package custody

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
	"math/big"
	"net/http"
	"reflect"
	"strings"
	"time"
)

const (
	PositionSpendingScope     = "exchange-v3-pusd"
	PolygonSpendingScope      = "ctf-v2-pusd"
	polymarketPUSD            = "0xC011a7E12a19f7B1f670d46F03B03f3342E82DFB"
	polymarketSpender         = venuecrypto.CTFExchange
	polymarketNegativeSpender = venuecrypto.NegativeCTFExchange
	// Strictly pinned canonical Polymarket Polygon Mainnet (137) contracts inside fased-signer.
	// Never accepts arbitrary user/Core contract or spender addresses.
	polymarketPolygonUSDCE          = "0x2791Bca1f2de4661ED88A30C99A7a9449Aa84174"
	polymarketPolygonCTF            = "0x4D97DCd97eC945f40cF65F87097ACe5EA0476045"
	polymarketPolygonCTFExchange    = "0x4bFb41d5B3570DeFd03C39a9A4D8dE6Bd8B8982E"
	polymarketPolygonNegRiskExch    = "0xC5d563A36AE78145C45a50134d48A1215220f80a"
	polymarketPolygonNegRiskAdapter = "0xd91E80cF2E7be2e162c6513ceD06f1dD0dA35296"

	// Strictly pinned canonical Polymarket Polygon Amoy Testnet (80002) contracts.
	polymarketAmoyUSDC           = "0x41E94Eb019C0762f9Bfcf9Fb1E58725BfB0e7582"
	polymarketAmoyCTF            = "0x4D97DCd97eC945f40cF65F87097ACe5EA0476045"
	polymarketAmoyCTFExchange    = "0xdFE02Eb6733538f8Ea35D585af8DE5958AD99E40"
	polymarketAmoyNegRiskExch    = "0xC5d563A36AE78145C45a50134d48A1215220f80a"
	polymarketAmoyNegRiskAdapter = "0xd91E80cF2E7be2e162c6513ceD06f1dD0dA35296"
)

// PolymarketApprovalRequest triggers strictly-pinned one-time collateral
// on-chain approvals inside fased-signer for a Custody V2 EVM trading wallet.
type PolymarketApprovalRequest struct {
	Scope          string      `json:"scope,omitempty"`
	Network        string      `json:"network"`                  // "polygon" (137) | "amoy" (80002)
	IncludeNegRisk *bool       `json:"includeNegRisk,omitempty"` // defaults to true (approves NegRisk + Adapter too)
	MaxApprovalUSD ApprovalUSD `json:"maxApprovalUsd,omitempty"` // explicit per-spender token cap
	DryRun         bool        `json:"dryRun,omitempty"`
}

// PolymarketApprovalTx summarizes one pinned Polymarket on-chain approval transaction.
type PolymarketApprovalTx struct {
	Kind     string `json:"kind"` // usdc_approve | ctf_set_approval_for_all
	Contract string `json:"contract"`
	Spender  string `json:"spender"`
	Label    string `json:"label"`
	TxHash   string `json:"txHash,omitempty"`
	State    string `json:"state"` // already_approved | confirmed | broadcast | simulated | failed
	Error    string `json:"error,omitempty"`
}

// PolymarketApprovalResult reports all Polymarket contract approval outcomes for an EVM wallet.
type PolymarketApprovalResult struct {
	WalletID  string                 `json:"walletId"`
	Address   string                 `json:"address"`
	Network   string                 `json:"network"`
	ChainID   uint64                 `json:"chainId"`
	Submitted int                    `json:"submitted"`
	Skipped   int                    `json:"skipped"`
	Results   []PolymarketApprovalTx `json:"results"`
}

type pinnedPolymarketApprovalSpec struct {
	kind     string
	contract string
	spender  string
	label    string
}

func pinnedPolymarketApprovalsForNetwork(network string, includeNegRisk bool, scope string) (normNet string, chainID uint64, specs []pinnedPolymarketApprovalSpec, err error) {
	var usdc, ctf, ctfEx, negEx, negAdp string
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "", "polygon", "mainnet":
		normNet, chainID = "polygon", 137
		if scope == PositionSpendingScope {
			if includeNegRisk {
				return "", 0, nil, fmt.Errorf("%w: conflicting ExchangeV3 targets", ErrPolicyDenied)
			}
			return normNet, chainID, []pinnedPolymarketApprovalSpec{{"usdc_approve", polymarketPUSD, venuecrypto.PositionExchange, "pUSD → ExchangeV3"}}, nil
		}
		// A collateral approval never grants control over positions.
		specs = []pinnedPolymarketApprovalSpec{{"usdc_approve", polymarketPUSD, polymarketSpender, "pUSD → CTF Exchange V2"}}
		if includeNegRisk {
			specs = append(specs,
				pinnedPolymarketApprovalSpec{"usdc_approve", polymarketPUSD, polymarketNegativeSpender, "pUSD → NegRisk Exchange V2"},
				pinnedPolymarketApprovalSpec{"usdc_approve", polymarketPUSD, polymarketPolygonNegRiskAdapter, "pUSD → NegRisk Adapter"})
		}
		return normNet, chainID, specs, nil

	case "amoy", "testnet":
		normNet, chainID = "amoy", 80002
		usdc, ctf = polymarketAmoyUSDC, polymarketAmoyCTF
		ctfEx, negEx, negAdp = polymarketAmoyCTFExchange, polymarketAmoyNegRiskExch, polymarketAmoyNegRiskAdapter
	default:
		return "", 0, nil, fmt.Errorf("unsupported polymarket network %q (want polygon or amoy)", network)
	}
	specs = []pinnedPolymarketApprovalSpec{
		{kind: "usdc_approve", contract: usdc, spender: ctfEx, label: "USDC.e -> CTF Exchange"},
		{kind: "ctf_set_approval_for_all", contract: ctf, spender: ctfEx, label: "CTF -> CTF Exchange"},
	}
	if includeNegRisk {
		specs = append(specs,
			pinnedPolymarketApprovalSpec{kind: "usdc_approve", contract: usdc, spender: negEx, label: "USDC.e -> NegRisk Exchange"},
			pinnedPolymarketApprovalSpec{kind: "usdc_approve", contract: usdc, spender: negAdp, label: "USDC.e -> NegRisk Adapter"},
			pinnedPolymarketApprovalSpec{kind: "ctf_set_approval_for_all", contract: ctf, spender: negEx, label: "CTF -> NegRisk Exchange"},
			pinnedPolymarketApprovalSpec{kind: "ctf_set_approval_for_all", contract: ctf, spender: negAdp, label: "CTF -> NegRisk Adapter"},
		)
	}
	return normNet, chainID, specs, nil
}

// PolymarketApprovalPreview exposes copies of the signer's pinned targets.
// No RPC, wallet lookup or signing is performed.
func PolymarketApprovalPreview(network string, negRisk bool, scope string) ([]PolymarketApprovalTx, error) {
	_, _, specs, err := pinnedPolymarketApprovalsForNetwork(network, negRisk, scope)
	if err != nil {
		return nil, err
	}
	out := make([]PolymarketApprovalTx, len(specs))
	for i, p := range specs {
		out[i] = PolymarketApprovalTx{Kind: p.kind, Contract: p.contract, Spender: p.spender, Label: p.label}
	}
	return out, nil
}

// EncodeERC20Approve encodes ERC-20 approve(address,uint256) calldata (selector 0x095ea7b3).
func EncodeERC20Approve(spender string, amount *big.Int) ([]byte, error) {
	addrBytes, _, err := DecodeEVMAddressBytes(spender)
	if err != nil {
		return nil, err
	}
	if amount == nil || amount.Sign() < 0 {
		return nil, errors.New("approval amount must be non-negative")
	}
	if amount.BitLen() > 256 {
		return nil, errors.New("approval amount overflows uint256")
	}
	out := make([]byte, 68)
	out[0], out[1], out[2], out[3] = 0x09, 0x5e, 0xa7, 0xb3
	copy(out[4+12:36], addrBytes[:])
	amount.FillBytes(out[36:68])
	return out, nil
}

// EncodeERC1155SetApprovalForAll encodes setApprovalForAll(address,bool) calldata (selector 0xa22cb465).
func EncodeERC1155SetApprovalForAll(operator string, approved bool) ([]byte, error) {
	addrBytes, _, err := DecodeEVMAddressBytes(operator)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 68)
	out[0], out[1], out[2], out[3] = 0xa2, 0x2c, 0xb4, 0x65
	copy(out[4+12:36], addrBytes[:])
	if approved {
		out[67] = 1
	}
	return out, nil
}

func encodeERC20AllowanceProbe(owner, spender string) (string, error) {
	oBytes, _, err := DecodeEVMAddressBytes(owner)
	if err != nil {
		return "", err
	}
	sBytes, _, err := DecodeEVMAddressBytes(spender)
	if err != nil {
		return "", err
	}
	out := make([]byte, 68)
	out[0], out[1], out[2], out[3] = 0xdd, 0x62, 0xed, 0x3e
	copy(out[4+12:36], oBytes[:])
	copy(out[36+12:68], sBytes[:])
	return "0x" + hex.EncodeToString(out), nil
}

func encodeERC1155IsApprovedProbe(owner, operator string) (string, error) {
	oBytes, _, err := DecodeEVMAddressBytes(owner)
	if err != nil {
		return "", err
	}
	opBytes, _, err := DecodeEVMAddressBytes(operator)
	if err != nil {
		return "", err
	}
	out := make([]byte, 68)
	out[0], out[1], out[2], out[3] = 0xe9, 0x85, 0xe9, 0xc5
	copy(out[4+12:36], oBytes[:])
	copy(out[36+12:68], opBytes[:])
	return "0x" + hex.EncodeToString(out), nil
}

// Account the entire new allowance as exposure, even if the spender draws later.
func (s *Service) checkPUSDLocked(ctx context.Context, w EVMWalletPublic, day string, amount *big.Int, count int) error {
	per, err := parseBigUintOrZero(w.Policy.MaxPerTxWei)
	if err != nil || amount.Cmp(defaultEVMERC20CapUnits(per, 6)) > 0 {
		return fmt.Errorf("%w: pUSD transaction cap", ErrPolicyDenied)
	}
	daily, err := parseBigUintOrZero(w.Policy.MaxDailyWei)
	if err != nil {
		return ErrPolicyDenied
	}
	used, _ := s.getEVMTokenDailyUsageLocked(ctx, w.ID, 137, polymarketPUSD, day)
	total := new(big.Int).Mul(amount, big.NewInt(int64(count)))
	if total.Add(total, used).Cmp(defaultEVMERC20CapUnits(daily, 6)) > 0 {
		return fmt.Errorf("%w: pUSD daily cap", ErrPolicyDenied)
	}
	return nil
}

// ApprovePolymarketContracts checks existing Polygon USDC.e & CTF allowances and signs/broadcasts
// only missing pinned approvals. Polygon grants only pUSD, never operator rights.
func (s *Service) ApprovePolymarketContracts(ctx context.Context, walletID string, req PolymarketApprovalRequest, actor string) (PolymarketApprovalResult, error) {
	includeNegRisk := true
	if req.IncludeNegRisk != nil {
		includeNegRisk = *req.IncludeNegRisk
	}
	normNet, chainID, specs, err := pinnedPolymarketApprovalsForNetwork(req.Network, includeNegRisk, req.Scope)
	if err != nil {
		return PolymarketApprovalResult{}, err
	}
	atoms, err := req.MaxApprovalUSD.Atoms()
	if err != nil {
		return PolymarketApprovalResult{}, err
	}
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return PolymarketApprovalResult{}, errors.New("custody store closed")
	}
	if frozen, reason := s.isGlobalFrozenLocked(ctx); frozen {
		s.mu.Unlock()
		return PolymarketApprovalResult{}, fmt.Errorf("%w: global freeze active (%s)", ErrPolicyDenied, reason)
	}
	s.checkIdleLockLocked(ctx)
	if s.vaultLocked || len(s.masterKey) != masterKeyBytes {
		s.mu.Unlock()
		return PolymarketApprovalResult{}, ErrVaultLocked
	}
	if !req.DryRun && !s.cfg.FixtureMode && !isEVMTestnetChainID(chainID) && !s.isMainnetCustodyAllowedLocked() {
		s.mu.Unlock()
		return PolymarketApprovalResult{}, fmt.Errorf("%w: Mainnet EVM signing is disabled (enable Live Mainnet Trading in Settings -> Security or start signer with --allow-mainnet-custody)", ErrPolicyDenied)
	}
	w, err := s.getEVMWalletLocked(ctx, walletID)
	if err != nil {
		s.mu.Unlock()
		return PolymarketApprovalResult{}, err
	}
	if w.Role != EVMRoleTrading || w.Custody != EVMCustodyNativeSigner {
		s.mu.Unlock()
		return PolymarketApprovalResult{}, fmt.Errorf("%w: only native EVM trading wallets can approve Polymarket contracts", ErrRoleDenied)
	}
	if chainID == 137 && (req.Scope != PolygonSpendingScope && req.Scope != PositionSpendingScope || req.IncludeNegRisk == nil || req.Network != "polygon") {
		s.mu.Unlock()
		return PolymarketApprovalResult{}, fmt.Errorf("%w: explicit Polygon pUSD scope required", ErrPolicyDenied)
	}
	// An external spender can draw later without another signer check.
	// Never issue a standing allowance around recipient or token restrictions.
	if chainID == 137 && (len(w.Policy.TokenCaps) > 0 || len(w.Policy.AllowedRecipients) > 0) {
		s.mu.Unlock()
		return PolymarketApprovalResult{}, fmt.Errorf("%w: standing allowance incompatible with wallet restrictions", ErrPolicyDenied)
	}
	if w.Policy.Frozen {
		s.mu.Unlock()
		return PolymarketApprovalResult{}, fmt.Errorf("%w: EVM wallet is frozen", ErrPolicyDenied)
	}
	if w.Policy.Archived {
		s.mu.Unlock()
		return PolymarketApprovalResult{}, fmt.Errorf("%w: archived EVM wallet cannot sign transactions", ErrPolicyDenied)
	}
	creds, err := s.unsealEVMWalletRPCLocked(ctx, w)
	s.mu.Unlock()
	if err != nil {
		return PolymarketApprovalResult{}, err
	}
	if w.RPC.ChainID != chainID || strings.TrimSpace(creds.PrimaryURL) == "" {
		pubURL, _, ok := publicEVMRPCByChainID(chainID)
		if !ok {
			return PolymarketApprovalResult{}, fmt.Errorf("unsupported Polygon chainId %d", chainID)
		}
		creds = sealedRPCPayload{PrimaryURL: pubURL}
	}

	unlockSend := s.lockEVMSend(w.ID, chainID)
	defer unlockSend()

	client := s.evmHTTPClient()
	var usedEndpt string
	var liveChainID uint64
	var balanceWei *big.Int
	var nonce uint64

	if err := s.callEVMWithFallback(ctx, creds, func(endpoint string) error {
		var chHex string
		if e := evmJSONRPCCall(ctx, client, endpoint, "eth_chainId", []any{}, &chHex); e != nil {
			return e
		}
		cid, e := parseHexUint64(chHex)
		if e != nil {
			return e
		}
		if cid != chainID {
			return fmt.Errorf("EVM RPC chainId mismatch: got %d, want %d", cid, chainID)
		}
		var balHex string
		if e := evmJSONRPCCall(ctx, client, endpoint, "eth_getBalance", []any{w.Address, "latest"}, &balHex); e != nil {
			return e
		}
		bal, e := parseHexBigInt(balHex)
		if e != nil {
			return e
		}
		var nonceHex string
		if e := evmJSONRPCCall(ctx, client, endpoint, "eth_getTransactionCount", []any{w.Address, "pending"}, &nonceHex); e != nil {
			return e
		}
		n, e := parseHexUint64(nonceHex)
		if e != nil {
			return e
		}
		usedEndpt = endpoint
		liveChainID = cid
		balanceWei = bal
		nonce = n
		return nil
	}); err != nil {
		return PolymarketApprovalResult{}, err
	}

	if !req.DryRun {
		if err := s.checkPolygonPending(ctx, client, usedEndpt, w.ID, liveChainID); err != nil {
			return PolymarketApprovalResult{}, err
		}
	}
	approveAmount := new(big.Int).SetUint64(atoms)

	// Probe existing on-chain allowances first so already-approved contracts are skipped cleanly.
	out := PolymarketApprovalResult{
		WalletID: w.ID,
		Address:  w.Address,
		Network:  normNet,
		ChainID:  liveChainID,
		Results:  make([]PolymarketApprovalTx, 0, len(specs)),
	}
	var pendingSpecs []pinnedPolymarketApprovalSpec
	for _, spec := range specs {
		probe := encodeERC20AllowanceProbe
		if spec.kind != "usdc_approve" {
			probe = encodeERC1155IsApprovedProbe
		}
		data, err := probe(w.Address, spec.spender)
		if err != nil {
			return out, err
		}
		var raw string
		if err = evmJSONRPCCall(ctx, client, usedEndpt, "eth_call", []any{map[string]any{"to": spec.contract, "data": data}, "latest"}, &raw); err != nil {
			return out, err
		}
		cur, err := parseHexBigInt(raw)
		if err != nil || cur.Sign() < 0 || cur.BitLen() > 256 {
			return out, errors.New("invalid approval evidence")
		}
		expected := approveAmount
		if spec.kind != "usdc_approve" {
			expected = big.NewInt(1)
		}
		if cur.Sign() != 0 && cur.Cmp(expected) != 0 {
			return out, fmt.Errorf("%w: existing approval differs from requested limit", ErrPolicyDenied)
		}
		if cur.Sign() != 0 {
			out.Skipped++
			out.Results = append(out.Results, PolymarketApprovalTx{
				Kind:     spec.kind,
				Contract: spec.contract,
				Spender:  spec.spender,
				Label:    spec.label,
				State:    "already_approved",
			})
			continue
		}
		pendingSpecs = append(pendingSpecs, spec)
	}
	if len(pendingSpecs) == 0 {
		return out, nil
	}

	var exposure *big.Int
	if chainID == 137 {
		exposure = approveAmount
		s.mu.Lock()
		err = s.checkPUSDLocked(ctx, w, s.dayUTC(), exposure, len(pendingSpecs))
		s.mu.Unlock()
		if err != nil {
			return out, err
		}
	}
	if req.DryRun {
		for _, spec := range pendingSpecs {
			out.Results = append(out.Results, PolymarketApprovalTx{
				Kind:     spec.kind,
				Contract: spec.contract,
				Spender:  spec.spender,
				Label:    spec.label,
				State:    "simulated",
			})
		}
		return out, nil
	}

	// Resolve Polygon EIP-1559 fee parameters (Polygon requires >= 25-30 gwei tip floor on public nodes).
	var maxPrioFee *big.Int
	var prioHex string
	if evmJSONRPCCall(ctx, client, usedEndpt, "eth_maxPriorityFeePerGas", []any{}, &prioHex) == nil {
		if p, pErr := parseHexBigInt(prioHex); pErr == nil && p.Sign() > 0 {
			maxPrioFee = p
		}
	}
	minPolyTip := big.NewInt(30_000_000_000) // 30 gwei safe Polygon minimum
	if maxPrioFee == nil || (liveChainID == 137 && maxPrioFee.Cmp(minPolyTip) < 0) {
		maxPrioFee = minPolyTip
	}
	var maxFeeGas *big.Int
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
	if maxFeeGas == nil || maxFeeGas.Cmp(maxPrioFee) < 0 {
		maxFeeGas = new(big.Int).Mul(maxPrioFee, big.NewInt(2))
	}
	if maxFeeGas.Cmp(big.NewInt(MaxEVMFeePerGasWei)) > 0 {
		return out, fmt.Errorf("%w: RPC maxFeePerGas exceeds safety ceiling (5000 gwei)", ErrPolicyDenied)
	}

	// Pre-compute calldata and gas limits so we verify total POL balance BEFORE signing/broadcasting any tx.
	type preparedApproval struct {
		spec     pinnedPolymarketApprovalSpec
		toBytes  [20]byte
		calldata []byte
		gasLimit uint64
	}
	prepared := make([]preparedApproval, 0, len(pendingSpecs))
	totalGas := uint64(0)
	for _, spec := range pendingSpecs {
		toBytes, _, err := DecodeEVMAddressBytes(spec.contract)
		if err != nil {
			return out, err
		}
		var cd []byte
		if spec.kind == "usdc_approve" {
			cd, err = EncodeERC20Approve(spec.spender, approveAmount)
		} else {
			cd, err = EncodeERC1155SetApprovalForAll(spec.spender, true)
		}
		if err != nil {
			return out, err
		}
		gasLimit := uint64(85_000)
		var estHex string
		if gErr := evmJSONRPCCall(ctx, client, usedEndpt, "eth_estimateGas", []any{map[string]any{
			"from":  w.Address,
			"to":    spec.contract,
			"value": "0x0",
			"data":  "0x" + hex.EncodeToString(cd),
		}}, &estHex); gErr == nil {
			if est, pErr := parseHexUint64(estHex); pErr == nil && est > 0 {
				buffered := (est*125 + 99) / 100
				if buffered < 65_000 {
					buffered = 65_000
				} else if buffered > 350_000 {
					buffered = 350_000
				}
				gasLimit = buffered
			}
		}
		if cap, err := parseBigUintOrZero(w.Policy.MaxPerTxWei); err != nil || cap.Sign() > 0 && new(big.Int).Mul(maxFeeGas, new(big.Int).SetUint64(gasLimit)).Cmp(cap) > 0 {
			return out, fmt.Errorf("%w: approval gas exceeds transaction cap", ErrPolicyDenied)
		}
		totalGas += gasLimit
		prepared = append(prepared, preparedApproval{spec: spec, toBytes: toBytes, calldata: cd, gasLimit: gasLimit})
	}
	neededGasWei := new(big.Int).Mul(maxFeeGas, new(big.Int).SetUint64(totalGas))
	minReserveWei, _ := parseBigUintOrZero(w.Policy.MinReserveWei)
	requiredPOL := new(big.Int).Add(neededGasWei, minReserveWei)
	if balanceWei.Cmp(requiredPOL) < 0 {
		return out, fmt.Errorf("%w: insufficient POL gas balance (%s POL available, need ~%s POL + %s POL reserve for %d approval txs)",
			ErrPolicyDenied, FormatBaseUnitsToDecimal(balanceWei, 18), FormatBaseUnitsToDecimal(neededGasWei, 18), FormatBaseUnitsToDecimal(minReserveWei, 18), len(prepared))
	}

	// Re-verify lock & policy atomically, sign all missing txs with sequential nonces, then zero private key immediately.
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return out, errors.New("custody store closed")
	}
	if frozen, reason := s.isGlobalFrozenLocked(ctx); frozen {
		s.mu.Unlock()
		return out, fmt.Errorf("%w: global freeze active (%s)", ErrPolicyDenied, reason)
	}
	if s.vaultLocked || len(s.masterKey) != masterKeyBytes {
		s.mu.Unlock()
		return out, ErrVaultLocked
	}
	if !s.cfg.FixtureMode && !isEVMTestnetChainID(liveChainID) && !s.isMainnetCustodyAllowedLocked() {
		s.mu.Unlock()
		return out, fmt.Errorf("%w: Mainnet EVM signing is disabled (enable Live Mainnet Trading in Settings -> Security or start signer with --allow-mainnet-custody)", ErrPolicyDenied)
	}
	freshW, fErr := s.getEVMWalletLocked(ctx, w.ID)
	if fErr != nil {
		s.mu.Unlock()
		return out, fErr
	}
	if freshW.Role != w.Role || freshW.Custody != w.Custody || freshW.Address != w.Address || !reflect.DeepEqual(freshW.Policy, w.Policy) || !reflect.DeepEqual(freshW.RPC, w.RPC) {
		s.mu.Unlock()
		return out, ErrPolicyDenied
	}
	if freshW.Policy.Frozen || freshW.Policy.Archived {
		s.mu.Unlock()
		return out, fmt.Errorf("%w: EVM wallet is frozen or archived", ErrPolicyDenied)
	}
	day := s.dayUTC()
	if maxDailyWei, _ := parseBigUintOrZero(freshW.Policy.MaxDailyWei); maxDailyWei.Sign() > 0 {
		prevSpent, _ := s.getEVMDailyUsageLocked(ctx, w.ID, liveChainID, day)
		if new(big.Int).Add(prevSpent, neededGasWei).Cmp(maxDailyWei) > 0 {
			s.mu.Unlock()
			return out, fmt.Errorf("%w: approval gas (%s POL) exceeds remaining daily cap", ErrPolicyDenied, FormatBaseUnitsToDecimal(neededGasWei, 18))
		}
	}

	var kn, kc []byte
	if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM evm_wallets WHERE id = ?`, w.ID).Scan(&kn, &kc); err != nil {
		s.mu.Unlock()
		return out, err
	}
	privKey, err := s.openBytes("custody-evm:"+w.ID+":"+w.Address, kn, kc)
	if err != nil {
		s.mu.Unlock()
		return out, err
	}
	type signedApproval struct {
		spec   pinnedPolymarketApprovalSpec
		rawHex string
		txHash string
	}
	signedList := make([]signedApproval, 0, len(prepared))
	var signErr error
	for i, p := range prepared {
		rawTx, txHash, sErr := SignEVMType2Tx(privKey, EVMType2Tx{
			ChainID:              liveChainID,
			Nonce:                nonce + uint64(i),
			MaxPriorityFeePerGas: maxPrioFee,
			MaxFeePerGas:         maxFeeGas,
			GasLimit:             p.gasLimit,
			To:                   p.toBytes,
			Value:                big.NewInt(0),
			Data:                 p.calldata,
		})
		if sErr != nil {
			signErr = sErr
			break
		}
		signedList = append(signedList, signedApproval{
			spec:   p.spec,
			rawHex: "0x" + hex.EncodeToString(rawTx),
			txHash: txHash,
		})
	}
	clear(privKey)
	s.mu.Unlock()
	if signErr != nil {
		return out, signErr
	}

	for i, stx := range signedList {
		gas := new(big.Int).Mul(maxFeeGas, new(big.Int).SetUint64(prepared[i].gasLimit))
		hash := stx.txHash
		state, sendErr := s.submitPolygon(ctx, client, usedEndpt, w, liveChainID, day, gas, exposure, hash, stx.rawHex, stx.spec.contract, "polymarket_approval", actor)
		errMsg := ""
		if sendErr != nil {
			errMsg = sendErr.Error()
		}
		if state == "broadcast" || state == "confirmed" {
			out.Submitted++
		}
		out.Results = append(out.Results, PolymarketApprovalTx{
			Kind:     stx.spec.kind,
			Contract: stx.spec.contract,
			Spender:  stx.spec.spender,
			Label:    stx.spec.label,
			TxHash:   hash,
			State:    state,
			Error:    errMsg,
		})

		if sendErr != nil {
			return out, sendErr
		}
	}
	return out, nil
}

// PolymarketRedeemRequest triggers strictly-pinned Polygon CTF or NegRiskAdapter redeemPositions
// inside fased-signer for a resolved winning Polymarket position.
type PolymarketRedeemRequest struct {
	Network        string `json:"network"`                  // "polygon" (137) | "amoy" (80002)
	ConditionID    string `json:"conditionId"`              // 32-byte 0x-prefixed conditionId
	NegRisk        bool   `json:"negRisk,omitempty"`        // true => NegRiskAdapter.redeemPositions
	YesAmountAtoms string `json:"yesAmountAtoms,omitempty"` // 6-dec uint256 atoms (required when NegRisk && NoAmountAtoms empty)
	NoAmountAtoms  string `json:"noAmountAtoms,omitempty"`  // 6-dec uint256 atoms
	DryRun         bool   `json:"dryRun,omitempty"`
}

// PolymarketRedeemResult summarizes an on-chain Polymarket CTF/NegRisk redemption transaction.
type PolymarketRedeemResult struct {
	WalletID    string `json:"walletId"`
	Address     string `json:"address"`
	Network     string `json:"network"`
	ChainID     uint64 `json:"chainId"`
	Contract    string `json:"contract"`
	ConditionID string `json:"conditionId"`
	NegRisk     bool   `json:"negRisk"`
	TxHash      string `json:"txHash,omitempty"`
	State       string `json:"state"` // confirmed | broadcast | simulated | failed
	Error       string `json:"error,omitempty"`
}

func decodeBytes32Hex(raw string) ([32]byte, string, error) {
	var out [32]byte
	trimmed := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "0x")
	if len(trimmed) != 64 {
		return out, "", errors.New("conditionId must be a 32-byte 0x-prefixed hex value")
	}
	b, err := hex.DecodeString(trimmed)
	if err != nil || len(b) != 32 {
		return out, "", errors.New("conditionId must be valid 32-byte hex")
	}
	copy(out[:], b)
	return out, "0x" + trimmed, nil
}

// EncodeCTFRedeemPositions encodes CTF.redeemPositions(address,bytes32,bytes32,uint256[]) (selector 0x01b7037c)
// with parentCollectionId=0x0 and indexSets=[1, 2].
func EncodeCTFRedeemPositions(collateralToken, conditionIDHex string) ([]byte, error) {
	colBytes, _, err := DecodeEVMAddressBytes(collateralToken)
	if err != nil {
		return nil, err
	}
	condBytes, _, err := decodeBytes32Hex(conditionIDHex)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 4+7*32)
	out[0], out[1], out[2], out[3] = 0x01, 0xb7, 0x03, 0x7c
	// Word 0: collateralToken
	copy(out[4+12:36], colBytes[:])
	// Word 1: parentCollectionId = 0x0
	// Word 2: conditionId
	copy(out[68:100], condBytes[:])
	// Word 3: dynamic array offset = 0x80 (128 bytes)
	out[131] = 0x80
	// Word 4: indexSets.length = 2
	out[163] = 2
	// Word 5: indexSets[0] = 1 (YES)
	out[195] = 1
	// Word 6: indexSets[1] = 2 (NO)
	out[227] = 2
	return out, nil
}

// EncodeNegRiskRedeemPositions encodes NegRiskAdapter.redeemPositions(bytes32,uint256[]) (selector 0xdbeccb23).
func EncodeNegRiskRedeemPositions(conditionIDHex string, yesAtoms, noAtoms *big.Int) ([]byte, error) {
	condBytes, _, err := decodeBytes32Hex(conditionIDHex)
	if err != nil {
		return nil, err
	}
	if yesAtoms == nil {
		yesAtoms = big.NewInt(0)
	}
	if noAtoms == nil {
		noAtoms = big.NewInt(0)
	}
	if yesAtoms.Sign() < 0 || noAtoms.Sign() < 0 {
		return nil, errors.New("redeem amounts must be non-negative")
	}
	if yesAtoms.Sign() == 0 && noAtoms.Sign() == 0 {
		return nil, errors.New("at least one positive yes/no amount is required for NegRisk redeem")
	}
	if yesAtoms.BitLen() > 256 || noAtoms.BitLen() > 256 {
		return nil, errors.New("redeem amount overflows uint256")
	}
	out := make([]byte, 4+5*32)
	out[0], out[1], out[2], out[3] = 0xdb, 0xec, 0xcb, 0x23
	// Word 0: conditionId
	copy(out[4:36], condBytes[:])
	// Word 1: dynamic array offset = 0x40 (64 bytes)
	out[67] = 0x40
	// Word 2: amounts.length = 2
	out[99] = 2
	// Word 3: amounts[0] = yesAtoms
	yesAtoms.FillBytes(out[100:132])
	// Word 4: amounts[1] = noAtoms
	noAtoms.FillBytes(out[132:164])
	return out, nil
}

const (
	PolygonRouter          = "0x12121212006e4CD160D18e3f00711DA5c3372600"
	PolygonCTFAdapter      = "0xAdA100Db00Ca00073811820692005400218FcE1f"
	PolygonNegativeAdapter = "0xadA2005600Dec949baf300f4C6120000bDB6eAab"
)

// PolygonRedemption returns only pinned calls. Native V2 IDs are unpadded bytes31.
// CTF always redeems both outcomes, so partial amounts must never be ignored.
func PolygonRedemption(req PolymarketRedeemRequest) (string, []byte, error) {
	id := req.ConditionID
	if !strings.HasPrefix(id, "0x") {
		return "", nil, errors.New("missing condition ID")
	}
	if len(id) == 64 {
		cond, err := hex.DecodeString(id[2:])
		if err != nil {
			return "", nil, err
		}
		yes, e1 := parseBigUintOrZero(req.YesAmountAtoms)
		no, e2 := parseBigUintOrZero(req.NoAmountAtoms)
		if e1 != nil || e2 != nil || yes.BitLen() > 256 || no.BitLen() > 256 || (yes.Sign() > 0) == (no.Sign() > 0) {
			return "", nil, errors.New("one exact V2 outcome amount required")
		}
		call := make([]byte, 100)
		selector := venuecrypto.Keccak256([]byte("redeem(bytes31,uint256,uint256)"))
		copy(call, selector[:4])
		copy(call[4:35], cond)
		if no.Sign() > 0 {
			call[67] = 1
			yes = no
		}
		yes.FillBytes(call[68:])
		return PolygonRouter, call, nil
	}
	if req.YesAmountAtoms != "" || req.NoAmountAtoms != "" {
		return "", nil, errors.New("CTF redeems both outcomes in full")
	}
	target := PolygonCTFAdapter
	if req.NegRisk {
		target = PolygonNegativeAdapter
	}
	cd, err := EncodeCTFRedeemPositions(polymarketPUSD, id)
	return target, cd, err
}

func (s *Service) RedeemPolymarketPosition(ctx context.Context, walletID string, req PolymarketRedeemRequest, actor string) (PolymarketRedeemResult, error) {
	canonCondID := strings.ToLower(strings.TrimSpace(req.ConditionID))
	req.ConditionID = canonCondID
	var normNet, targetContract string
	var chainID uint64
	var calldata []byte
	var err error
	switch strings.ToLower(strings.TrimSpace(req.Network)) {
	case "polygon", "mainnet", "":
		normNet, chainID = "polygon", 137
		targetContract, calldata, err = PolygonRedemption(req)
	case "amoy", "testnet":
		normNet, chainID = "amoy", 80002
		if req.NegRisk {
			targetContract = polymarketAmoyNegRiskAdapter
			yes, e1 := parseBigUintOrZero(req.YesAmountAtoms)
			no, e2 := parseBigUintOrZero(req.NoAmountAtoms)
			if e1 != nil || e2 != nil {
				return PolymarketRedeemResult{}, errors.New("invalid amounts")
			}
			calldata, err = EncodeNegRiskRedeemPositions(canonCondID, yes, no)
		} else {
			targetContract = polymarketAmoyCTF
			calldata, err = EncodeCTFRedeemPositions(polymarketAmoyUSDC, canonCondID)
		}
	default:
		return PolymarketRedeemResult{}, errors.New("unknown redemption network")
	}
	if err != nil {
		return PolymarketRedeemResult{}, err
	}
	toBytes, _, err := DecodeEVMAddressBytes(targetContract)
	if err != nil {
		return PolymarketRedeemResult{}, err
	}

	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return PolymarketRedeemResult{}, errors.New("custody store closed")
	}
	if frozen, reason := s.isGlobalFrozenLocked(ctx); frozen {
		s.mu.Unlock()
		return PolymarketRedeemResult{}, fmt.Errorf("%w: global freeze active (%s)", ErrPolicyDenied, reason)
	}
	s.checkIdleLockLocked(ctx)
	if s.vaultLocked || len(s.masterKey) != masterKeyBytes {
		s.mu.Unlock()
		return PolymarketRedeemResult{}, ErrVaultLocked
	}
	if !req.DryRun && !s.cfg.FixtureMode && !isEVMTestnetChainID(chainID) && !s.isMainnetCustodyAllowedLocked() {
		s.mu.Unlock()
		return PolymarketRedeemResult{}, fmt.Errorf("%w: Mainnet EVM signing is disabled (enable Live Mainnet Trading in Settings -> Security or start signer with --allow-mainnet-custody)", ErrPolicyDenied)
	}
	w, err := s.getEVMWalletLocked(ctx, walletID)
	if err != nil {
		s.mu.Unlock()
		return PolymarketRedeemResult{}, err
	}
	if w.Role != EVMRoleTrading || w.Custody != EVMCustodyNativeSigner {
		s.mu.Unlock()
		return PolymarketRedeemResult{}, fmt.Errorf("%w: only native EVM trading wallets can redeem Polymarket positions", ErrRoleDenied)
	}
	if w.Policy.Frozen {
		s.mu.Unlock()
		return PolymarketRedeemResult{}, fmt.Errorf("%w: EVM wallet is frozen", ErrPolicyDenied)
	}
	if w.Policy.Archived {
		s.mu.Unlock()
		return PolymarketRedeemResult{}, fmt.Errorf("%w: archived EVM wallet cannot sign transactions", ErrPolicyDenied)
	}
	creds, err := s.unsealEVMWalletRPCLocked(ctx, w)
	s.mu.Unlock()
	if err != nil {
		return PolymarketRedeemResult{}, err
	}
	if w.RPC.ChainID != chainID || strings.TrimSpace(creds.PrimaryURL) == "" {
		pubURL, _, ok := publicEVMRPCByChainID(chainID)
		if !ok {
			return PolymarketRedeemResult{}, fmt.Errorf("unsupported Polygon chainId %d", chainID)
		}
		creds = sealedRPCPayload{PrimaryURL: pubURL}
	}

	out := PolymarketRedeemResult{
		WalletID:    w.ID,
		Address:     w.Address,
		Network:     normNet,
		ChainID:     chainID,
		Contract:    targetContract,
		ConditionID: canonCondID,
		NegRisk:     req.NegRisk,
	}
	if req.DryRun {
		out.State = "simulated"
		return out, nil
	}

	unlockSend := s.lockEVMSend(w.ID, chainID)
	defer unlockSend()

	client := s.evmHTTPClient()
	var usedEndpt string
	var liveChainID uint64
	var balanceWei *big.Int
	var nonce uint64
	if err := s.callEVMWithFallback(ctx, creds, func(endpoint string) error {
		var chHex string
		if e := evmJSONRPCCall(ctx, client, endpoint, "eth_chainId", []any{}, &chHex); e != nil {
			return e
		}
		cid, e := parseHexUint64(chHex)
		if e != nil {
			return e
		}
		if cid != chainID {
			return fmt.Errorf("EVM RPC chainId mismatch: got %d, want %d", cid, chainID)
		}
		var balHex string
		if e := evmJSONRPCCall(ctx, client, endpoint, "eth_getBalance", []any{w.Address, "latest"}, &balHex); e != nil {
			return e
		}
		bal, e := parseHexBigInt(balHex)
		if e != nil {
			return e
		}
		var nonceHex string
		if e := evmJSONRPCCall(ctx, client, endpoint, "eth_getTransactionCount", []any{w.Address, "pending"}, &nonceHex); e != nil {
			return e
		}
		n, e := parseHexUint64(nonceHex)
		if e != nil {
			return e
		}
		usedEndpt, liveChainID, balanceWei, nonce = endpoint, cid, bal, n
		return nil
	}); err != nil {
		return out, err
	}

	if err := s.checkPolygonPending(ctx, client, usedEndpt, w.ID, liveChainID); err != nil {
		return out, err
	}
	// Resolve EIP-1559 fee parameters (30 gwei safe Polygon tip floor).
	var maxPrioFee *big.Int
	var prioHex string
	if evmJSONRPCCall(ctx, client, usedEndpt, "eth_maxPriorityFeePerGas", []any{}, &prioHex) == nil {
		if p, pErr := parseHexBigInt(prioHex); pErr == nil && p.Sign() > 0 {
			maxPrioFee = p
		}
	}
	minPolyTip := big.NewInt(30_000_000_000)
	if maxPrioFee == nil || (liveChainID == 137 && maxPrioFee.Cmp(minPolyTip) < 0) {
		maxPrioFee = minPolyTip
	}
	var maxFeeGas *big.Int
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
	if maxFeeGas == nil || maxFeeGas.Cmp(maxPrioFee) < 0 {
		maxFeeGas = new(big.Int).Mul(maxPrioFee, big.NewInt(2))
	}
	if maxFeeGas.Cmp(big.NewInt(MaxEVMFeePerGasWei)) > 0 {
		return out, fmt.Errorf("%w: RPC maxFeePerGas exceeds safety ceiling (5000 gwei)", ErrPolicyDenied)
	}

	var estHex string
	if err = evmJSONRPCCall(ctx, client, usedEndpt, "eth_estimateGas", []any{map[string]any{"from": w.Address, "to": targetContract, "value": "0x0", "data": "0x" + hex.EncodeToString(calldata)}}, &estHex); err != nil {
		return out, fmt.Errorf("redemption simulation failed: %w", err)
	}
	est, e := parseHexUint64(estHex)
	if e != nil || est == 0 || est > 480000 {
		return out, errors.New("invalid redemption gas estimate")
	}
	gasLimit := max(uint64(95000), (est*125+99)/100)
	if cap, e := parseBigUintOrZero(w.Policy.MaxPerTxWei); e != nil || cap.Sign() > 0 && new(big.Int).Mul(maxFeeGas, new(big.Int).SetUint64(gasLimit)).Cmp(cap) > 0 {
		return out, ErrPolicyDenied
	}
	neededGasWei := new(big.Int).Mul(maxFeeGas, new(big.Int).SetUint64(gasLimit))
	minReserveWei, _ := parseBigUintOrZero(w.Policy.MinReserveWei)
	requiredPOL := new(big.Int).Add(neededGasWei, minReserveWei)
	if balanceWei.Cmp(requiredPOL) < 0 {
		return out, fmt.Errorf("%w: insufficient POL gas balance (%s POL available, need ~%s POL + %s POL reserve to redeem)",
			ErrPolicyDenied, FormatBaseUnitsToDecimal(balanceWei, 18), FormatBaseUnitsToDecimal(neededGasWei, 18), FormatBaseUnitsToDecimal(minReserveWei, 18))
	}

	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return out, errors.New("custody store closed")
	}
	if frozen, reason := s.isGlobalFrozenLocked(ctx); frozen {
		s.mu.Unlock()
		return out, fmt.Errorf("%w: global freeze active (%s)", ErrPolicyDenied, reason)
	}
	if s.vaultLocked || len(s.masterKey) != masterKeyBytes {
		s.mu.Unlock()
		return out, ErrVaultLocked
	}
	if !s.cfg.FixtureMode && !isEVMTestnetChainID(liveChainID) && !s.isMainnetCustodyAllowedLocked() {
		s.mu.Unlock()
		return out, fmt.Errorf("%w: Mainnet EVM signing is disabled", ErrPolicyDenied)
	}
	freshW, fErr := s.getEVMWalletLocked(ctx, w.ID)
	if fErr != nil {
		s.mu.Unlock()
		return out, fErr
	}
	if freshW.Role != w.Role || freshW.Custody != w.Custody || freshW.Address != w.Address || !reflect.DeepEqual(freshW.Policy, w.Policy) || !reflect.DeepEqual(freshW.RPC, w.RPC) {
		s.mu.Unlock()
		return out, ErrPolicyDenied
	}
	if freshW.Policy.Frozen || freshW.Policy.Archived {
		s.mu.Unlock()
		return out, fmt.Errorf("%w: EVM wallet is frozen or archived", ErrPolicyDenied)
	}
	day := s.dayUTC()
	if maxDailyWei, _ := parseBigUintOrZero(freshW.Policy.MaxDailyWei); maxDailyWei.Sign() > 0 {
		prevSpent, _ := s.getEVMDailyUsageLocked(ctx, w.ID, liveChainID, day)
		if new(big.Int).Add(prevSpent, neededGasWei).Cmp(maxDailyWei) > 0 {
			s.mu.Unlock()
			return out, fmt.Errorf("%w: redeem gas (%s POL) exceeds remaining daily cap", ErrPolicyDenied, FormatBaseUnitsToDecimal(neededGasWei, 18))
		}
	}

	var kn, kc []byte
	if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM evm_wallets WHERE id = ?`, w.ID).Scan(&kn, &kc); err != nil {
		s.mu.Unlock()
		return out, err
	}
	privKey, err := s.openBytes("custody-evm:"+w.ID+":"+w.Address, kn, kc)
	if err != nil {
		s.mu.Unlock()
		return out, err
	}
	rawTx, txHash, signErr := SignEVMType2Tx(privKey, EVMType2Tx{
		ChainID:              liveChainID,
		Nonce:                nonce,
		MaxPriorityFeePerGas: maxPrioFee,
		MaxFeePerGas:         maxFeeGas,
		GasLimit:             gasLimit,
		To:                   toBytes,
		Value:                big.NewInt(0),
		Data:                 calldata,
	})
	clear(privKey)
	s.mu.Unlock()
	if signErr != nil {
		return out, signErr
	}

	out.TxHash = txHash
	out.State, err = s.submitPolygon(ctx, client, usedEndpt, w, liveChainID, day, neededGasWei, nil, txHash, "0x"+hex.EncodeToString(rawTx), targetContract, "polymarket_redeem", actor)
	if err != nil {
		out.Error = err.Error()
	}
	return out, err
}

// A missing response is ambiguous. The local signed hash is the sole identity
// for receipt lookup. Never replace it with an RPC-provided hash.
func polygonReceipt(ctx context.Context, client *http.Client, endpoint, hash string) (string, error) {
	var receipt struct {
		Hash   string `json:"transactionHash"`
		Status string `json:"status"`
	}
	if err := evmJSONRPCCall(ctx, client, endpoint, "eth_getTransactionReceipt", []any{hash}, &receipt); err != nil {
		return "broadcast", err
	}
	if !strings.EqualFold(receipt.Hash, hash) {
		return "broadcast", errors.New("missing or mismatched Polygon receipt")
	}
	switch receipt.Status {
	case "0x1":
		return "confirmed", nil
	case "0x0":
		return "failed", errors.New("Polygon transaction reverted")
	}
	return "broadcast", errors.New("pending Polygon receipt")
}

func (s *Service) finishPolygon(ctx context.Context, id, wallet, kind, hash, state, actor string, sendErr error) error {
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return errors.New("custody store closed")
	}
	msg := ""
	if sendErr != nil {
		msg = "Polygon receipt unresolved"
		if state == "failed" {
			msg = "Polygon transaction reverted"
		}
	}
	result, err := s.db.ExecContext(commit, `UPDATE evm_ledger SET state=?,error_msg=? WHERE id=? AND tx_hash=? AND wallet_id=? AND state='broadcast'`, state, msg, id, hash, wallet)
	if err != nil {
		return err
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return errors.New("Polygon ledger entry changed")
	}
	return s.appendAuditLocked(commit, wallet, kind+"_"+state, firstStr(actor, "owner"), fmt.Sprintf("%s hash=%s", state, hash), "")
}

// Reconcile prior interrupted work without issuing a second transfer. The
// caller must refresh its position or allowance even after a terminal read.
func (s *Service) checkPolygonPending(ctx context.Context, client *http.Client, endpoint, wallet string, chain uint64) error {
	s.mu.Lock()
	if s.db == nil {
		s.mu.Unlock()
		return errors.New("custody store closed")
	}
	var id, hash, kind string
	err := s.db.QueryRowContext(ctx, `SELECT id,tx_hash,kind FROM evm_ledger WHERE wallet_id=? AND chain_id=? AND kind IN ('polymarket_approval','polymarket_redeem') AND state='broadcast' ORDER BY created_at,id LIMIT 1`, wallet, chain).Scan(&id, &hash, &kind)
	s.mu.Unlock()
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	state, err := polygonReceipt(ctx, client, endpoint, hash)
	if state != "broadcast" {
		if e := s.finishPolygon(ctx, id, wallet, kind, hash, state, "reconciliation", err); e != nil {
			return e
		}
	}
	return fmt.Errorf("previous Polygon transaction %s is %s, refresh before another review", hash, state)
}

func (s *Service) submitPolygon(ctx context.Context, client *http.Client, endpoint string, w EVMWalletPublic, chain uint64, day string, gas, exposure *big.Int, hash, raw, target, kind, actor string) (string, error) {
	id, err := randomHexID("evm_tx", 8)
	if err != nil {
		return "", err
	}
	// The gas reservation and pending identity must both survive interruption.
	err = func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.db == nil {
			return errors.New("custody store closed")
		}
		if frozen, _ := s.isGlobalFrozenLocked(ctx); frozen {
			return ErrPolicyDenied
		}
		s.checkIdleLockLocked(ctx)
		fresh, err := s.getEVMWalletLocked(ctx, w.ID)
		if err != nil {
			return err
		}
		if fresh.Address != w.Address || fresh.Role != EVMRoleTrading || fresh.Custody != EVMCustodyNativeSigner || !reflect.DeepEqual(fresh.Policy, w.Policy) || !reflect.DeepEqual(fresh.RPC, w.RPC) || s.dayUTC() != day || s.vaultLocked || !s.cfg.FixtureMode && !isEVMTestnetChainID(chain) && !s.isMainnetCustodyAllowedLocked() {
			return ErrPolicyDenied
		}
		if max, err := parseBigUintOrZero(w.Policy.MaxDailyWei); err != nil {
			return err
		} else if max.Sign() > 0 {
			used, _ := s.getEVMDailyUsageLocked(ctx, w.ID, chain, day)
			if new(big.Int).Add(used, gas).Cmp(max) > 0 {
				return ErrPolicyDenied
			}
		}
		if exposure != nil {
			if err := s.checkPUSDLocked(ctx, w, day, exposure, 1); err != nil {
				return err
			}
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var held bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM evm_ledger WHERE wallet_id=? AND chain_id=? AND (tx_hash=? OR (kind IN ('polymarket_approval','polymarket_redeem') AND state='broadcast')))`, w.ID, chain, hash).Scan(&held); err != nil {
			return err
		}
		if held {
			return errors.New("Polygon transaction already recorded or pending")
		}
		if err = adjustEVMDailyUsage(ctx, tx, w.ID, chain, day, gas, 1); err != nil {
			return err
		}
		if exposure != nil {
			if err = adjustEVMTokenDailyUsage(ctx, tx, w.ID, chain, polymarketPUSD, day, exposure, 1); err != nil {
				return err
			}
		}
		asset := "POLY"
		if kind == "polymarket_redeem" {
			asset = "pUSD"
			if chain != 137 {
				asset = "USDC"
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO evm_ledger(id,wallet_id,chain_id,tx_hash,to_address,asset_symbol,amount_raw,kind,state,error_msg,created_at) VALUES(?,?,?,?,?,?,'0',?,'broadcast','',?)`, id, w.ID, chain, hash, target, asset, kind, s.now().Unix()); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if err != nil {
		return "", err
	}
	var returned string
	state := "broadcast"
	err = evmJSONRPCCall(ctx, client, endpoint, "eth_sendRawTransaction", []any{raw}, &returned)
	if err == nil && !strings.EqualFold(hash, returned) {
		err = errors.New("Polygon transaction hash mismatch")
	}
	if err == nil {
		state, err = polygonReceipt(ctx, client, endpoint, hash)
	}
	if state == "broadcast" {
		err = errors.New("Polygon submission unresolved, check the signed transaction before retrying")
	}
	if e := s.finishPolygon(ctx, id, w.ID, kind, hash, state, actor, err); e != nil {
		return "broadcast", e
	}
	return state, err
}
