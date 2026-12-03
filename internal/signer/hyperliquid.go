package signer

import (
	"encoding/hex"
	"math/big"
	"sync"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	HyperliquidActivationEnabled       = venuecrypto.HyperliquidActivationEnabled
	HyperliquidMaxHardLeverage         = venuecrypto.HyperliquidMaxHardLeverage
	HyperliquidMaxHardNotionalMicroUSD = venuecrypto.HyperliquidMaxHardNotionalMicroUSD

	hyperliquidDomainTag = "hyperliquid:v1"
)

type hyperliquidVaultState struct {
	enabled   bool
	lastNonce uint64
}

var (
	hyperliquidVaultMu           sync.Mutex
	hyperliquidVaultStates       = map[*Vault]*hyperliquidVaultState{}
	hyperliquidJournalFloor      func(*Vault) uint64
	recordHyperliquidJournalSign func(*Vault, string, uint64, string) error
	hyperliquidMainnetCappedHook func(*Vault) (bool, uint64)
)

func (v *Vault) hyperliquidMainnetCappedStateLocked() (bool, uint64) {
	if hyperliquidMainnetCappedHook == nil {
		return false, 0
	}
	return hyperliquidMainnetCappedHook(v)
}

type HyperliquidPolicy = venuecrypto.HyperliquidPolicy
type HyperliquidOrderIntent = venuecrypto.HyperliquidOrderIntent
type HyperliquidUpdateLeverageIntent = venuecrypto.HyperliquidUpdateLeverageIntent
type HyperliquidCancelIntent = venuecrypto.HyperliquidCancelIntent
type HyperliquidSignedAction = venuecrypto.HyperliquidSignedAction

func ParsePositiveDecimal(raw string) (*big.Int, error) {
	return venuecrypto.ParsePositiveDecimal(raw)
}

func NormalizeHyperliquidDecimal(raw string) (string, error) {
	return venuecrypto.NormalizeHyperliquidDecimal(raw)
}

func ComputeNotionalMicroUSD(priceRaw, sizeRaw string) (uint64, error) {
	return venuecrypto.ComputeNotionalMicroUSD(priceRaw, sizeRaw)
}

func PriceDeviationBps(limitRaw, markRaw string) (uint64, bool, error) {
	return venuecrypto.PriceDeviationBps(limitRaw, markRaw)
}

func ValidateHyperliquidPolicy(p HyperliquidPolicy, now int64) error {
	return venuecrypto.ValidateHyperliquidPolicy(p, now)
}

func ValidateHyperliquidPolicyForProfile(p HyperliquidPolicy, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) error {
	return venuecrypto.ValidateHyperliquidPolicyForProfile(p, now, mainnetCapped, maxOrderMicroUSD)
}

func ValidateHyperliquidOrderIntent(intent HyperliquidOrderIntent, policy HyperliquidPolicy, lastNonce uint64, now int64) (uint64, error) {
	return venuecrypto.ValidateHyperliquidOrderIntent(intent, policy, lastNonce, now)
}

func ValidateHyperliquidOrderIntentForProfile(intent HyperliquidOrderIntent, policy HyperliquidPolicy, lastNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) (uint64, error) {
	return venuecrypto.ValidateHyperliquidOrderIntentForProfile(intent, policy, lastNonce, now, mainnetCapped, maxOrderMicroUSD)
}

func ValidateHyperliquidUpdateLeverageIntent(intent HyperliquidUpdateLeverageIntent, policy HyperliquidPolicy, lastNonce uint64, now int64) error {
	return venuecrypto.ValidateHyperliquidUpdateLeverageIntent(intent, policy, lastNonce, now)
}

func ValidateHyperliquidUpdateLeverageIntentForProfile(intent HyperliquidUpdateLeverageIntent, policy HyperliquidPolicy, lastNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) error {
	return venuecrypto.ValidateHyperliquidUpdateLeverageIntentForProfile(intent, policy, lastNonce, now, mainnetCapped, maxOrderMicroUSD)
}

func validateHyperliquidUpdateLeverageIntentWithProfile(intent HyperliquidUpdateLeverageIntent, policy HyperliquidPolicy, lastNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) error {
	return venuecrypto.ValidateHyperliquidUpdateLeverageIntentForProfile(intent, policy, lastNonce, now, mainnetCapped, maxOrderMicroUSD)
}

func ValidateHyperliquidCancelIntent(intent HyperliquidCancelIntent, policy HyperliquidPolicy, lastNonce uint64, now int64) error {
	return venuecrypto.ValidateHyperliquidCancelIntent(intent, policy, lastNonce, now)
}

func validateHyperliquidCancelIntentWithProfile(intent HyperliquidCancelIntent, policy HyperliquidPolicy, lastNonce uint64, now int64, mainnetCapped bool, maxOrderMicroUSD uint64) error {
	return venuecrypto.ValidateHyperliquidCancelIntentForProfile(intent, policy, lastNonce, now, mainnetCapped, maxOrderMicroUSD)
}

func (v *Vault) clearHyperliquidState() {
	hyperliquidVaultMu.Lock()
	delete(hyperliquidVaultStates, v)
	hyperliquidVaultMu.Unlock()
}

func (v *Vault) hyperliquidState() (*hyperliquidVaultState, bool) {
	hyperliquidVaultMu.Lock()
	defer hyperliquidVaultMu.Unlock()
	st, ok := hyperliquidVaultStates[v]
	return st, ok
}

// ConfigureHyperliquidControlled enables or clears controlled-fixture Hyperliquid
// EIP-712 signing on an in-process Vault. Ordinary startup leaves this OFF.
func (v *Vault) ConfigureHyperliquidControlled(enabled bool) error {
	if v == nil {
		return ErrUnavailable
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed && enabled {
		return ErrUnavailable
	}
	v.setHyperliquidControlledLocked(enabled)
	return nil
}

func (v *Vault) setHyperliquidControlledLocked(enabled bool) {
	hyperliquidVaultMu.Lock()
	defer hyperliquidVaultMu.Unlock()
	if !enabled {
		delete(hyperliquidVaultStates, v)
		return
	}
	if existing, ok := hyperliquidVaultStates[v]; ok {
		existing.enabled = true
		return
	}
	hyperliquidVaultStates[v] = &hyperliquidVaultState{enabled: true}
}

// HyperliquidAddress derives and returns the domain-separated EIP-55 Ethereum
// address for this Vault while unlocked, leaving no key material behind.
func (v *Vault) HyperliquidAddress() (string, error) {
	if v == nil {
		return "", ErrUnavailable
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return "", ErrUnavailable
	}
	st, ok := v.hyperliquidState()
	if !ok || !st.enabled {
		return "", ErrUnavailable
	}
	if !v.unlocked() {
		return "", ErrLocked
	}
	priv, err := DeriveSecp256k1KeyFromSeed(v.seed, hyperliquidDomainTag)
	if err != nil {
		return "", err
	}
	defer wipe(priv)
	pub, _, err := Secp256k1PublicKey(priv)
	if err != nil {
		return "", err
	}
	return EthereumAddressFromPublicKey(pub)
}

func (v *Vault) signHyperliquidActionLocked(network, vaultAddress string, actionMsgpack []byte, nonce, notional uint64) (*HyperliquidSignedAction, error) {
	if !v.unlocked() {
		return nil, ErrLocked
	}
	hlCapped, _ := v.hyperliquidMainnetCappedStateLocked()
	if network == "mainnet" && !HyperliquidActivationEnabled && !hlCapped {
		return nil, ErrUnavailable
	}
	connectionID, err := HyperliquidActionConnectionID(actionMsgpack, nonce, vaultAddress)
	if err != nil {
		return nil, err
	}
	digest, err := HyperliquidAgentDigest(network, connectionID)
	if err != nil {
		return nil, err
	}
	priv, err := DeriveSecp256k1KeyFromSeed(v.seed, hyperliquidDomainTag)
	if err != nil {
		return nil, err
	}
	defer wipe(priv)
	pub, _, err := Secp256k1PublicKey(priv)
	if err != nil {
		return nil, err
	}
	signerAddr, err := EthereumAddressFromPublicKey(pub)
	if err != nil {
		return nil, err
	}
	sig, err := SignSecp256k1Digest(priv, digest)
	if err != nil {
		return nil, err
	}
	if err := VerifySecp256k1Signature(signerAddr, digest, sig); err != nil {
		return nil, err
	}
	return &HyperliquidSignedAction{
		Network:          network,
		SignerAddress:    signerAddr,
		Nonce:            nonce,
		ConnectionID:     "0x" + hex.EncodeToString(connectionID[:]),
		TypedDataDigest:  "0x" + hex.EncodeToString(digest[:]),
		SignatureHex:     sig.Hex(),
		SignatureR:       sig.RHex(),
		SignatureS:       sig.SHex(),
		SignatureV:       sig.V,
		NotionalMicroUSD: notional,
	}, nil
}

// SignHyperliquidOrder validates the policy & order intent, enforces monotonic
// nonce progression, and signs the Hyperliquid Exchange Agent EIP-712 digest.
func (v *Vault) SignHyperliquidOrder(intent HyperliquidOrderIntent, policy HyperliquidPolicy) (*HyperliquidSignedAction, error) {
	if v == nil {
		return nil, ErrUnavailable
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.signHyperliquidOrderLocked(intent, policy)
}

func (v *Vault) signHyperliquidOrderLocked(intent HyperliquidOrderIntent, policy HyperliquidPolicy) (*HyperliquidSignedAction, error) {
	if v.closed {
		return nil, ErrUnavailable
	}
	st, ok := v.hyperliquidState()
	if !ok || !st.enabled {
		return nil, ErrUnavailable
	}
	if !v.unlocked() {
		return nil, ErrLocked
	}
	hyperliquidVaultMu.Lock()
	lastNonce := st.lastNonce
	hyperliquidVaultMu.Unlock()
	if hyperliquidJournalFloor != nil {
		if floor := hyperliquidJournalFloor(v); floor > lastNonce {
			lastNonce = floor
		}
	}

	hlCapped, hlCapMaxOrder := v.hyperliquidMainnetCappedStateLocked()
	notional, err := ValidateHyperliquidOrderIntentForProfile(intent, policy, lastNonce, v.now().Unix(), hlCapped, hlCapMaxOrder)
	if err != nil {
		return nil, err
	}
	actionMsgpack, err := EncodeHyperliquidOrderAction(intent)
	if err != nil {
		return nil, err
	}
	signed, err := v.signHyperliquidActionLocked(intent.Network, policy.VaultAddress, actionMsgpack, intent.Nonce, notional)
	if err != nil {
		return nil, err
	}
	if recordHyperliquidJournalSign != nil {
		if jErr := recordHyperliquidJournalSign(v, "order", intent.Nonce, signed.TypedDataDigest); jErr != nil {
			return nil, jErr
		}
	}
	hyperliquidVaultMu.Lock()
	if cur, exists := hyperliquidVaultStates[v]; exists && cur == st && intent.Nonce > cur.lastNonce {
		cur.lastNonce = intent.Nonce
	}
	hyperliquidVaultMu.Unlock()
	return signed, nil
}

// SignHyperliquidUpdateLeverage validates leverage bounds against policy, advances nonce,
// and signs the Hyperliquid Exchange Agent EIP-712 digest for an updateLeverage action.
func (v *Vault) SignHyperliquidUpdateLeverage(intent HyperliquidUpdateLeverageIntent, policy HyperliquidPolicy) (*HyperliquidSignedAction, error) {
	if v == nil {
		return nil, ErrUnavailable
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.signHyperliquidUpdateLeverageLocked(intent, policy)
}

func (v *Vault) signHyperliquidUpdateLeverageLocked(intent HyperliquidUpdateLeverageIntent, policy HyperliquidPolicy) (*HyperliquidSignedAction, error) {
	if v.closed {
		return nil, ErrUnavailable
	}
	st, ok := v.hyperliquidState()
	if !ok || !st.enabled {
		return nil, ErrUnavailable
	}
	if !v.unlocked() {
		return nil, ErrLocked
	}
	hyperliquidVaultMu.Lock()
	lastNonce := st.lastNonce
	hyperliquidVaultMu.Unlock()
	if hyperliquidJournalFloor != nil {
		if floor := hyperliquidJournalFloor(v); floor > lastNonce {
			lastNonce = floor
		}
	}

	hlCapped, hlCapMaxOrder := v.hyperliquidMainnetCappedStateLocked()
	if err := validateHyperliquidUpdateLeverageIntentWithProfile(intent, policy, lastNonce, v.now().Unix(), hlCapped, hlCapMaxOrder); err != nil {
		return nil, err
	}
	actionMsgpack, err := EncodeHyperliquidUpdateLeverageAction(intent)
	if err != nil {
		return nil, err
	}
	signed, err := v.signHyperliquidActionLocked(intent.Network, policy.VaultAddress, actionMsgpack, intent.Nonce, 0)
	if err != nil {
		return nil, err
	}
	if recordHyperliquidJournalSign != nil {
		if jErr := recordHyperliquidJournalSign(v, "updateLeverage", intent.Nonce, signed.TypedDataDigest); jErr != nil {
			return nil, jErr
		}
	}
	hyperliquidVaultMu.Lock()
	if cur, exists := hyperliquidVaultStates[v]; exists && cur == st && intent.Nonce > cur.lastNonce {
		cur.lastNonce = intent.Nonce
	}
	hyperliquidVaultMu.Unlock()
	return signed, nil
}

// SignHyperliquidCancel validates the policy & cancel intent, advances nonce,
// and signs the Hyperliquid Exchange Agent EIP-712 digest.
func (v *Vault) SignHyperliquidCancel(intent HyperliquidCancelIntent, policy HyperliquidPolicy) (*HyperliquidSignedAction, error) {
	if v == nil {
		return nil, ErrUnavailable
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.signHyperliquidCancelLocked(intent, policy)
}

func (v *Vault) signHyperliquidCancelLocked(intent HyperliquidCancelIntent, policy HyperliquidPolicy) (*HyperliquidSignedAction, error) {
	if v.closed {
		return nil, ErrUnavailable
	}
	st, ok := v.hyperliquidState()
	if !ok || !st.enabled {
		return nil, ErrUnavailable
	}
	if !v.unlocked() {
		return nil, ErrLocked
	}
	hyperliquidVaultMu.Lock()
	lastNonce := st.lastNonce
	hyperliquidVaultMu.Unlock()
	if hyperliquidJournalFloor != nil {
		if floor := hyperliquidJournalFloor(v); floor > lastNonce {
			lastNonce = floor
		}
	}

	hlCapped, hlCapMaxOrder := v.hyperliquidMainnetCappedStateLocked()
	if err := validateHyperliquidCancelIntentWithProfile(intent, policy, lastNonce, v.now().Unix(), hlCapped, hlCapMaxOrder); err != nil {
		return nil, err
	}
	actionMsgpack, err := EncodeHyperliquidCancelAction(intent)
	if err != nil {
		return nil, err
	}
	signed, err := v.signHyperliquidActionLocked(intent.Network, policy.VaultAddress, actionMsgpack, intent.Nonce, 0)
	if err != nil {
		return nil, err
	}
	if recordHyperliquidJournalSign != nil {
		if jErr := recordHyperliquidJournalSign(v, "cancel", intent.Nonce, signed.TypedDataDigest); jErr != nil {
			return nil, jErr
		}
	}
	hyperliquidVaultMu.Lock()
	if cur, exists := hyperliquidVaultStates[v]; exists && cur == st && intent.Nonce > cur.lastNonce {
		cur.lastNonce = intent.Nonce
	}
	hyperliquidVaultMu.Unlock()
	return signed, nil
}
