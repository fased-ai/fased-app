package venuecrypto

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

const (
	lighterTemplateChangePubKey      = "Register Lighter Account\n\npubkey: 0x%s\nnonce: %s\naccount index: %s\napi key index: %s\nOnly sign this message for a trusted client!"
	lighterTemplateApproveIntegrator = "Approve Integrator\n\nnonce: %s\naccount index: %s\napi key index: %s\nintegrator account index: %s\nmax perps taker fee: %s" +
		"\nmax perps maker fee: %s\nmax spot taker fee: %s\nmax spot maker fee: %s\napproval expiry: %s\nchainId: %s\nOnly sign this message for a trusted client!"
)

// LighterTxAttributes matches elliottech/lighter-go/types/txtypes.L2TxAttributes.
type LighterTxAttributes map[uint8]int64

type lighterAttrConfig struct {
	minValue int64
	maxValue int64
	nilValue int64
}

var lighterAttrConfigs = map[uint8]lighterAttrConfig{
	LighterAttrIntegratorAccountIndex: {minValue: 0, maxValue: LighterMaxAccountIndex, nilValue: 0},
	LighterAttrIntegratorTakerFee:     {minValue: 0, maxValue: int64(LighterFeeTick), nilValue: 0},
	LighterAttrIntegratorMakerFee:     {minValue: 0, maxValue: int64(LighterFeeTick), nilValue: 0},
	LighterAttrSkipTxNonce:            {minValue: 1, maxValue: 1, nilValue: 0},
	LighterAttrCancelAllMarketIndex:   {minValue: 0, maxValue: LighterMaxMarketIndex, nilValue: LighterNilMarketIndex},
}

// ToTxAttributes converts structured integrator/tx options into protocol L2TxAttributes.
func (a LighterIntegratorAttrs) ToTxAttributes() (LighterTxAttributes, error) {
	attrs := make(LighterTxAttributes)
	if a.IntegratorAccountIndex != 0 {
		attrs[LighterAttrIntegratorAccountIndex] = a.IntegratorAccountIndex
	}
	if a.IntegratorTakerFee != 0 {
		attrs[LighterAttrIntegratorTakerFee] = int64(a.IntegratorTakerFee)
	}
	if a.IntegratorMakerFee != 0 {
		attrs[LighterAttrIntegratorMakerFee] = int64(a.IntegratorMakerFee)
	}
	if a.SkipNonce == 1 {
		attrs[LighterAttrSkipTxNonce] = 1
	} else if a.SkipNonce != 0 {
		return nil, errors.New("lighter skipNonce must be 0 or 1")
	}
	if a.CancelAllMarketIndex != nil && *a.CancelAllMarketIndex != LighterNilMarketIndex {
		attrs[LighterAttrCancelAllMarketIndex] = *a.CancelAllMarketIndex
	}
	if len(attrs) == 0 {
		return nil, nil
	}
	if err := attrs.Validate(); err != nil {
		return nil, err
	}
	return attrs, nil
}

// Validate checks bounds and cross-attribute invariants matching elliottech/lighter-go.
func (attr LighterTxAttributes) Validate() error {
	if len(attr) == 0 {
		return nil
	}
	if len(attr) > LighterNbAttributesPerTx {
		return errors.New("too many Lighter L2TxAttributes (max 4)")
	}
	for typ, val := range attr {
		cfg, ok := lighterAttrConfigs[typ]
		if !ok {
			return fmt.Errorf("unsupported Lighter L2TxAttribute type %d", typ)
		}
		if val < cfg.minValue || val > cfg.maxValue {
			return fmt.Errorf("Lighter L2TxAttribute type %d value %d out of range [%d..%d]", typ, val, cfg.minValue, cfg.maxValue)
		}
	}
	hasFees := attr.isNonNil(LighterAttrIntegratorTakerFee) || attr.isNonNil(LighterAttrIntegratorMakerFee)
	hasIntegrator := attr.isNonNil(LighterAttrIntegratorAccountIndex)
	if hasFees && !hasIntegrator {
		return errors.New("integratorAccountIndex is required when integrator fees are non-zero")
	}
	return nil
}

func (attr LighterTxAttributes) isNonNil(typ uint8) bool {
	cfg, ok := lighterAttrConfigs[typ]
	if !ok {
		return false
	}
	v, exists := attr[typ]
	if !exists {
		return false
	}
	return v != cfg.nilValue
}

// IsEmpty reports whether all attribute entries are absent or equal to their protocol nil value.
func (attr LighterTxAttributes) IsEmpty() bool {
	for typ, val := range attr {
		cfg, ok := lighterAttrConfigs[typ]
		if !ok || val != cfg.nilValue {
			return false
		}
	}
	return true
}

// Hash computes the Poseidon2-Plonky2 Fp5 hash of sorted non-nil attributes padded to 4 pairs.
func (attr LighterTxAttributes) Hash() ([5]uint64, error) {
	if err := attr.Validate(); err != nil {
		return [5]uint64{}, err
	}
	var types [LighterNbAttributesPerTx]uint8
	n := 0
	for typ, val := range attr {
		cfg := lighterAttrConfigs[typ]
		if val == cfg.nilValue {
			continue
		}
		types[n] = typ
		n++
	}
	sort.Slice(types[:n], func(i, j int) bool { return types[i] < types[j] })

	elems := make([]uint64, 0, LighterNbAttributesPerTx*2)
	for _, typ := range types {
		var val int64
		if typ != 0 {
			val = attr[typ]
		}
		gVal, err := goldilocksInt64(val)
		if err != nil {
			return [5]uint64{}, err
		}
		elems = append(elems, gCanon(uint64(typ)), gVal)
	}
	return LighterPoseidon2HashToFp5(elems), nil
}

// AggregateTxHash combines a base tx Fp5 hash with L2TxAttributes exactly matching elliottech/lighter-go.
func (attr LighterTxAttributes) AggregateTxHash(txHash [5]uint64) ([40]byte, [5]uint64, error) {
	if attr.IsEmpty() {
		return fp5(txHash).toLEBytes(), txHash, nil
	}
	attrHash, err := attr.Hash()
	if err != nil {
		return [40]byte{}, [5]uint64{}, err
	}
	combined := make([]uint64, 0, 10)
	combined = append(combined, txHash[:]...)
	combined = append(combined, attrHash[:]...)
	final := LighterPoseidon2HashToFp5(combined)
	return fp5(final).toLEBytes(), final, nil
}

// GenerateLighterPrivateKey generates a fresh canonical 40-byte LE ECgFp5 private scalar
// and returns (privLE40, pubLE40).
func GenerateLighterPrivateKey() ([40]byte, [40]byte, error) {
	for attempts := 0; attempts < 16; attempts++ {
		sk, err := rand.Int(rand.Reader, ecgfp5Order)
		if err != nil {
			return [40]byte{}, [40]byte{}, fmt.Errorf("generate Lighter key entropy: %w", err)
		}
		if sk.Sign() > 0 {
			privLE := scalarToLE40(sk)
			pubLE := LighterPubKeyFromScalar(sk)
			sk.SetInt64(0)
			return privLE, pubLE, nil
		}
	}
	return [40]byte{}, [40]byte{}, errors.New("failed to generate non-zero ECgFp5 scalar")
}

// ParseLighterPrivateKeyHex parses an 80-hex (optional 0x) canonical little-endian ECgFp5 scalar.
func ParseLighterPrivateKeyHex(raw string) (*big.Int, [40]byte, error) {
	clean := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(raw), "0x"), "0X")
	if len(clean) != 80 {
		return nil, [40]byte{}, errors.New("lighter ECgFp5 private key must be 40-byte hex (80 hex chars)")
	}
	b, err := hex.DecodeString(clean)
	if err != nil {
		return nil, [40]byte{}, errors.New("invalid lighter private key hex")
	}
	defer clear(b)
	sk, err := LighterPrivateKeyFromLE40(b)
	if err != nil {
		return nil, [40]byte{}, err
	}
	var le [40]byte
	copy(le[:], b)
	return sk, le, nil
}

// LighterPrivateKeyFromLE40 decodes a canonical 40-byte little-endian ECgFp5 private scalar in [1, n-1].
func LighterPrivateKeyFromLE40(b []byte) (*big.Int, error) {
	sk, err := scalarFromCanonicalLE40(b)
	if err != nil {
		return nil, err
	}
	if sk.Sign() <= 0 {
		return nil, errors.New("lighter ECgFp5 private scalar must be non-zero")
	}
	return sk, nil
}

// ParseLighterPubKeyHex parses an 80-hex (optional 0x) canonical 40-byte ECgFp5 public key.
func ParseLighterPubKeyHex(raw string) ([40]byte, error) {
	clean := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(raw), "0x"), "0X")
	if len(clean) != 80 {
		return [40]byte{}, errors.New("lighter ECgFp5 public key must be 40-byte hex (80 hex chars)")
	}
	b, err := hex.DecodeString(clean)
	if err != nil {
		return [40]byte{}, errors.New("invalid lighter public key hex")
	}
	if _, err := fp5FromCanonicalLEBytes(b); err != nil {
		return [40]byte{}, err
	}
	var pk [40]byte
	copy(pk[:], b)
	return pk, nil
}

// LighterPersonalSignDigest computes Ethereum EIP-191 personal_sign digest
// keccak256("\x19Ethereum Signed Message:\n" || len(msg) || msg).
func LighterPersonalSignDigest(message string) [32]byte {
	prefix := fmt.Sprintf("\x19Ethereum Signed Message:\n%d", len(message))
	return Keccak256([]byte(prefix), []byte(message))
}

func lighterHex16(v uint64) string {
	return fmt.Sprintf("0x%016x", v)
}

// LighterChangePubKeyL1Message formats the exact L1 personal_sign message for L2ChangePubKey (Tx 8).
func LighterChangePubKeyL1Message(pubKey [40]byte, nonce, accountIndex int64, apiKeyIndex uint8) string {
	return fmt.Sprintf(
		lighterTemplateChangePubKey,
		hex.EncodeToString(pubKey[:]),
		lighterHex16(uint64(nonce)),
		lighterHex16(uint64(accountIndex)),
		lighterHex16(uint64(apiKeyIndex)),
	)
}

// LighterApproveIntegratorL1Message formats the exact L1 personal_sign message for L2ApproveIntegrator (Tx 45).
func LighterApproveIntegratorL1Message(
	nonce, accountIndex int64,
	apiKeyIndex uint8,
	integratorAccountIndex int64,
	maxPerpsTakerFee, maxPerpsMakerFee, maxSpotTakerFee, maxSpotMakerFee uint32,
	approvalExpiry int64,
	chainID uint32,
) string {
	return fmt.Sprintf(
		lighterTemplateApproveIntegrator,
		lighterHex16(uint64(nonce)),
		lighterHex16(uint64(accountIndex)),
		lighterHex16(uint64(apiKeyIndex)),
		lighterHex16(uint64(integratorAccountIndex)),
		lighterHex16(uint64(maxPerpsTakerFee)),
		lighterHex16(uint64(maxPerpsMakerFee)),
		lighterHex16(uint64(maxSpotTakerFee)),
		lighterHex16(uint64(maxSpotMakerFee)),
		lighterHex16(uint64(approvalExpiry)),
		lighterHex16(uint64(chainID)),
	)
}

// ValidateLighterL1Signature validates a 65-byte 0x-prefixed Ethereum L1 ECDSA signature string.
func ValidateLighterL1Signature(sigHex string) (string, error) {
	clean := strings.TrimSpace(sigHex)
	if !strings.HasPrefix(clean, "0x") && !strings.HasPrefix(clean, "0X") {
		clean = "0x" + clean
	}
	raw, err := hex.DecodeString(clean[2:])
	if err != nil || len(raw) != 65 {
		return "", errors.New("lighter L1 signature must be 65-byte 0x hex")
	}
	return "0x" + strings.ToLower(clean[2:]), nil
}

// AttachLighterL1Sig injects a validated 65-byte L1Sig into a serialized Lighter tx_info JSON string.
func AttachLighterL1Sig(txInfoJSON string, l1SigHex string) (string, error) {
	canonSig, err := ValidateLighterL1Signature(l1SigHex)
	if err != nil {
		return "", err
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(txInfoJSON), &payload); err != nil {
		return "", fmt.Errorf("decode lighter tx_info: %w", err)
	}
	payload["L1Sig"] = canonSig
	out, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func validateLighterCommonHeader(accountIndex int64, apiKeyIndex uint8, nonce, expiredAt int64) error {
	if accountIndex < 0 || accountIndex > LighterMaxAccountIndex {
		return fmt.Errorf("lighter accountIndex %d out of range [0..%d]", accountIndex, LighterMaxAccountIndex)
	}
	if apiKeyIndex > LighterMaxApiKeyIndex {
		return fmt.Errorf("lighter apiKeyIndex %d exceeds max %d", apiKeyIndex, LighterMaxApiKeyIndex)
	}
	if nonce < 0 {
		return errors.New("lighter nonce must be non-negative")
	}
	if expiredAt < 0 || expiredAt > LighterMaxTimestamp {
		return errors.New("lighter expiredAt out of range")
	}
	return nil
}

func validateLighterMarketIndex(marketIndex int64) error {
	if marketIndex < 0 || marketIndex == LighterNilMarketIndex || marketIndex > LighterMaxMarketIndex {
		return fmt.Errorf("invalid lighter marketIndex %d", marketIndex)
	}
	return nil
}

func validateLighterOrderFields(marketIndex, clientOrderIndex, baseAmount int64, price uint32, isAsk, orderType, tif, reduceOnly uint8, triggerPrice uint32, orderExpiry int64) error {
	if err := validateLighterMarketIndex(marketIndex); err != nil {
		return err
	}
	if clientOrderIndex < 0 || clientOrderIndex > LighterMaxClientOrderIndex {
		return errors.New("lighter clientOrderIndex out of range")
	}
	if reduceOnly != 0 && reduceOnly != 1 {
		return errors.New("lighter reduceOnly must be 0 or 1")
	}
	if reduceOnly != 1 && baseAmount == 0 {
		return errors.New("lighter baseAmount must be positive unless reduceOnly")
	}
	if baseAmount < 0 || baseAmount > LighterMaxOrderBaseAmount {
		return errors.New("lighter baseAmount out of range")
	}
	if price == 0 {
		return errors.New("lighter price must be positive")
	}
	if isAsk != 0 && isAsk != 1 {
		return errors.New("lighter isAsk must be 0 or 1")
	}
	if tif != LighterTIFImmediateOrCancel && tif != LighterTIFGoodTillTime && tif != LighterTIFPostOnly {
		return errors.New("invalid lighter timeInForce")
	}
	if orderExpiry < 0 {
		return errors.New("lighter orderExpiry must be non-negative")
	}
	switch orderType {
	case LighterOrderTypeMarket:
		if tif != LighterTIFImmediateOrCancel || orderExpiry != 0 || triggerPrice != 0 {
			return errors.New("lighter market order requires IOC, orderExpiry=0, triggerPrice=0")
		}
	case LighterOrderTypeLimit:
		if triggerPrice != 0 {
			return errors.New("lighter limit order must have triggerPrice=0")
		}
		if tif == LighterTIFImmediateOrCancel && orderExpiry != 0 {
			return errors.New("lighter IOC limit order requires orderExpiry=0")
		}
		if tif != LighterTIFImmediateOrCancel && orderExpiry == 0 {
			return errors.New("lighter resting limit order requires non-zero orderExpiry")
		}
	case LighterOrderTypeStopLoss, LighterOrderTypeTakeProfit:
		if tif != LighterTIFImmediateOrCancel || triggerPrice == 0 || orderExpiry == 0 {
			return errors.New("lighter market trigger order requires IOC, triggerPrice>0, orderExpiry>0")
		}
	case LighterOrderTypeStopLossLimit, LighterOrderTypeTakeProfitLimit:
		if triggerPrice == 0 || orderExpiry == 0 {
			return errors.New("lighter limit trigger order requires triggerPrice>0 and orderExpiry>0")
		}
	case LighterOrderTypeTWAP:
		if tif != LighterTIFGoodTillTime || triggerPrice != 0 || orderExpiry == 0 {
			return errors.New("lighter TWAP order requires GTT, triggerPrice=0, orderExpiry>0")
		}
	default:
		return fmt.Errorf("unsupported lighter orderType %d", orderType)
	}
	return nil
}

// --- Exact Wire JSON Structs matching elliottech/lighter-go/types/txtypes ---

type lighterWireOrderInfo struct {
	MarketIndex      int64
	ClientOrderIndex int64
	BaseAmount       int64
	Price            uint32
	IsAsk            uint8
	Type             uint8
	TimeInForce      uint8
	ReduceOnly       uint8
	TriggerPrice     uint32
	OrderExpiry      int64
}

type lighterWireCreateOrderTx struct {
	AccountIndex int64
	ApiKeyIndex  uint8
	*lighterWireOrderInfo
	ExpiredAt      int64
	Nonce          int64
	Sig            []byte
	L2TxAttributes LighterTxAttributes `json:"L2TxAttributes,omitempty"`
}

type lighterWireCancelOrderTx struct {
	AccountIndex   int64
	ApiKeyIndex    uint8
	MarketIndex    int64
	Index          int64
	ExpiredAt      int64
	Nonce          int64
	Sig            []byte
	L2TxAttributes LighterTxAttributes `json:"L2TxAttributes,omitempty"`
}

type lighterWireCancelAllOrdersTx struct {
	AccountIndex   int64
	ApiKeyIndex    uint8
	TimeInForce    uint8
	Time           int64
	ExpiredAt      int64
	Nonce          int64
	Sig            []byte
	L2TxAttributes LighterTxAttributes `json:"L2TxAttributes,omitempty"`
}

type lighterWireModifyOrderTx struct {
	AccountIndex   int64
	ApiKeyIndex    uint8
	MarketIndex    int64
	Index          int64
	BaseAmount     int64
	Price          uint32
	TriggerPrice   uint32
	ExpiredAt      int64
	Nonce          int64
	Sig            []byte
	L2TxAttributes LighterTxAttributes `json:"L2TxAttributes,omitempty"`
}

type lighterWireUpdateLeverageTx struct {
	AccountIndex          int64
	ApiKeyIndex           uint8
	MarketIndex           int64
	InitialMarginFraction uint16
	MarginMode            uint8
	ExpiredAt             int64
	Nonce                 int64
	Sig                   []byte
	L2TxAttributes        LighterTxAttributes `json:"L2TxAttributes,omitempty"`
}

type lighterWireUpdateMarginTx struct {
	AccountIndex   int64
	ApiKeyIndex    uint8
	MarketIndex    int64
	USDCAmount     int64
	Direction      uint8
	ExpiredAt      int64
	Nonce          int64
	Sig            []byte
	L2TxAttributes LighterTxAttributes `json:"L2TxAttributes,omitempty"`
}

type lighterWireGroupedOrdersTx struct {
	AccountIndex   int64
	ApiKeyIndex    uint8
	GroupingType   uint8
	Orders         []*lighterWireOrderInfo
	ExpiredAt      int64
	Nonce          int64
	Sig            []byte
	L2TxAttributes LighterTxAttributes `json:"L2TxAttributes,omitempty"`
}

type lighterWireChangePubKeyTx struct {
	AccountIndex   int64
	ApiKeyIndex    uint8
	PubKey         []byte
	L1Sig          string
	ExpiredAt      int64
	Nonce          int64
	Sig            []byte
	L2TxAttributes LighterTxAttributes `json:"L2TxAttributes,omitempty"`
}

type lighterWireApproveIntegratorTx struct {
	AccountIndex           int64
	ApiKeyIndex            uint8
	IntegratorAccountIndex int64
	MaxPerpsTakerFee       uint32
	MaxPerpsMakerFee       uint32
	MaxSpotTakerFee        uint32
	MaxSpotMakerFee        uint32
	ApprovalExpiry         int64
	ExpiredAt              int64
	Nonce                  int64
	Sig                    []byte
	L1Sig                  string
	L2TxAttributes         LighterTxAttributes `json:"L2TxAttributes,omitempty"`
}

// --- Protocol Hash Functions (exact Poseidon2-Plonky2 + L2TxAttributes aggregation) ---

// LighterChangePubKeyHash computes L2ChangePubKeyTxInfo (Tx 8) hash.
func LighterChangePubKeyHash(chainID uint32, nonce, expiredAt, accountIndex int64, apiKeyIndex uint8, pubKey [40]byte, attrs LighterTxAttributes) ([40]byte, [5]uint64, error) {
	if err := validateLighterCommonHeader(accountIndex, apiKeyIndex, nonce, expiredAt); err != nil {
		return [40]byte{}, [5]uint64{}, err
	}
	pkElem, err := fp5FromCanonicalLEBytes(pubKey[:])
	if err != nil {
		return [40]byte{}, [5]uint64{}, err
	}
	elems := []uint64{
		gCanon(uint64(chainID)),
		gCanon(uint64(LighterTxTypeChangePubKey)),
		gCanon(uint64(nonce)),
		gCanon(uint64(expiredAt)),
		gCanon(uint64(accountIndex)),
		gCanon(uint64(apiKeyIndex)),
		pkElem[0], pkElem[1], pkElem[2], pkElem[3], pkElem[4],
	}
	return attrs.AggregateTxHash(LighterPoseidon2HashToFp5(elems))
}

// LighterCreateOrderHashWithAttrs computes L2CreateOrderTxInfo (Tx 14) hash including L2TxAttributes.
func LighterCreateOrderHashWithAttrs(chainID uint32, nonce, expiredAt, accountIndex int64, apiKeyIndex uint8, marketIndex, clientOrderIndex, baseAmount int64, price uint32, isAsk, orderType, tif, reduceOnly uint8, triggerPrice uint32, orderExpiry int64, attrs LighterTxAttributes) ([40]byte, [5]uint64, error) {
	_, baseLimbs, err := LighterCreateOrderHash(chainID, nonce, expiredAt, accountIndex, apiKeyIndex, marketIndex, clientOrderIndex, baseAmount, price, isAsk, orderType, tif, reduceOnly, triggerPrice, orderExpiry)
	if err != nil {
		return [40]byte{}, [5]uint64{}, err
	}
	return attrs.AggregateTxHash(baseLimbs)
}

// LighterCancelOrderHashWithAttrs computes L2CancelOrderTxInfo (Tx 15) hash including L2TxAttributes.
func LighterCancelOrderHashWithAttrs(chainID uint32, nonce, expiredAt, accountIndex int64, apiKeyIndex uint8, marketIndex, orderIndex int64, attrs LighterTxAttributes) ([40]byte, [5]uint64, error) {
	_, baseLimbs, err := LighterCancelOrderHash(chainID, nonce, expiredAt, accountIndex, apiKeyIndex, marketIndex, orderIndex)
	if err != nil {
		return [40]byte{}, [5]uint64{}, err
	}
	return attrs.AggregateTxHash(baseLimbs)
}

// LighterCancelAllOrdersHash computes L2CancelAllOrdersTxInfo (Tx 16) hash including optional CancelAllMarketIndex attr.
func LighterCancelAllOrdersHash(chainID uint32, nonce, expiredAt, accountIndex int64, apiKeyIndex uint8, timeInForce uint8, cancelTime int64, attrs LighterTxAttributes) ([40]byte, [5]uint64, error) {
	if err := validateLighterCommonHeader(accountIndex, apiKeyIndex, nonce, expiredAt); err != nil {
		return [40]byte{}, [5]uint64{}, err
	}
	if attrs != nil {
		if mktIdx, ok := attrs[LighterAttrCancelAllMarketIndex]; ok && timeInForce != LighterCancelAllImmediate && mktIdx != LighterNilMarketIndex {
			return [40]byte{}, [5]uint64{}, errors.New("lighter cancel-all for a specific market cannot be scheduled")
		}
	}
	switch timeInForce {
	case LighterCancelAllImmediate, LighterCancelAllAbortScheduled:
		if cancelTime != 0 {
			return [40]byte{}, [5]uint64{}, errors.New("lighter immediate/abort cancel-all requires time=0")
		}
	case LighterCancelAllScheduled:
		if cancelTime <= 0 {
			return [40]byte{}, [5]uint64{}, errors.New("lighter scheduled cancel-all requires positive time")
		}
	default:
		return [40]byte{}, [5]uint64{}, errors.New("invalid lighter cancel-all timeInForce")
	}
	elems := []uint64{
		gCanon(uint64(chainID)),
		gCanon(uint64(LighterTxTypeCancelAll)),
		gCanon(uint64(nonce)),
		gCanon(uint64(expiredAt)),
		gCanon(uint64(accountIndex)),
		gCanon(uint64(apiKeyIndex)),
		gCanon(uint64(timeInForce)),
		gCanon(uint64(cancelTime)),
	}
	return attrs.AggregateTxHash(LighterPoseidon2HashToFp5(elems))
}

// LighterModifyOrderHash computes L2ModifyOrderTxInfo (Tx 17) hash including L2TxAttributes.
func LighterModifyOrderHash(chainID uint32, nonce, expiredAt, accountIndex int64, apiKeyIndex uint8, marketIndex, orderIndex, baseAmount int64, price, triggerPrice uint32, attrs LighterTxAttributes) ([40]byte, [5]uint64, error) {
	if err := validateLighterCommonHeader(accountIndex, apiKeyIndex, nonce, expiredAt); err != nil {
		return [40]byte{}, [5]uint64{}, err
	}
	if err := validateLighterMarketIndex(marketIndex); err != nil {
		return [40]byte{}, [5]uint64{}, err
	}
	if orderIndex < 1 || orderIndex > LighterMaxOrderIndex {
		return [40]byte{}, [5]uint64{}, errors.New("lighter modify orderIndex out of range")
	}
	if baseAmount < 0 || baseAmount > LighterMaxOrderBaseAmount {
		return [40]byte{}, [5]uint64{}, errors.New("lighter modify baseAmount out of range")
	}
	if price == 0 {
		return [40]byte{}, [5]uint64{}, errors.New("lighter modify price must be positive")
	}
	elems := []uint64{
		gCanon(uint64(chainID)),
		gCanon(uint64(LighterTxTypeModifyOrder)),
		gCanon(uint64(nonce)),
		gCanon(uint64(expiredAt)),
		gCanon(uint64(accountIndex)),
		gCanon(uint64(apiKeyIndex)),
		gCanon(uint64(marketIndex)),
		gCanon(uint64(orderIndex)),
		gCanon(uint64(baseAmount)),
		gCanon(uint64(price)),
		gCanon(uint64(triggerPrice)),
	}
	return attrs.AggregateTxHash(LighterPoseidon2HashToFp5(elems))
}

// LighterUpdateLeverageHashWithAttrs computes L2UpdateLeverageTxInfo (Tx 20) hash including L2TxAttributes.
func LighterUpdateLeverageHashWithAttrs(chainID uint32, nonce, expiredAt, accountIndex int64, apiKeyIndex uint8, marketIndex int64, initialMarginFraction uint16, marginMode uint8, attrs LighterTxAttributes) ([40]byte, [5]uint64, error) {
	_, baseLimbs, err := LighterUpdateLeverageHash(chainID, nonce, expiredAt, accountIndex, apiKeyIndex, marketIndex, initialMarginFraction, marginMode)
	if err != nil {
		return [40]byte{}, [5]uint64{}, err
	}
	return attrs.AggregateTxHash(baseLimbs)
}

// LighterUpdateMarginHash computes L2UpdateMarginTxInfo (Tx 29) hash with 64-bit lo/hi USDC split.
func LighterUpdateMarginHash(chainID uint32, nonce, expiredAt, accountIndex int64, apiKeyIndex uint8, marketIndex, usdcAmount int64, direction uint8, attrs LighterTxAttributes) ([40]byte, [5]uint64, error) {
	if err := validateLighterCommonHeader(accountIndex, apiKeyIndex, nonce, expiredAt); err != nil {
		return [40]byte{}, [5]uint64{}, err
	}
	if err := validateLighterMarketIndex(marketIndex); err != nil {
		return [40]byte{}, [5]uint64{}, err
	}
	if usdcAmount <= 0 || usdcAmount > LighterMaxTransferAmount {
		return [40]byte{}, [5]uint64{}, errors.New("lighter updateMargin usdcAmount out of range")
	}
	if direction != LighterMarginRemove && direction != LighterMarginAdd {
		return [40]byte{}, [5]uint64{}, errors.New("lighter updateMargin direction must be 0 (remove) or 1 (add)")
	}
	elems := []uint64{
		gCanon(uint64(chainID)),
		gCanon(uint64(LighterTxTypeUpdateMargin)),
		gCanon(uint64(nonce)),
		gCanon(uint64(expiredAt)),
		gCanon(uint64(accountIndex)),
		gCanon(uint64(apiKeyIndex)),
		gCanon(uint64(marketIndex)),
		gCanon(uint64(usdcAmount & 0xFFFFFFFF)),
		gCanon(uint64(usdcAmount >> 32)),
		gCanon(uint64(direction)),
	}
	return attrs.AggregateTxHash(LighterPoseidon2HashToFp5(elems))
}

// LighterCreateGroupedOrdersHash computes L2CreateGroupedOrdersTxInfo (Tx 28) hash.
func LighterCreateGroupedOrdersHash(chainID uint32, nonce, expiredAt, accountIndex int64, apiKeyIndex uint8, groupingType uint8, orders []LighterGroupedOrderLeg, attrs LighterTxAttributes) ([40]byte, [5]uint64, error) {
	if err := validateLighterCommonHeader(accountIndex, apiKeyIndex, nonce, expiredAt); err != nil {
		return [40]byte{}, [5]uint64{}, err
	}
	if len(orders) == 0 || len(orders) > LighterMaxGroupedOrders {
		return [40]byte{}, [5]uint64{}, errors.New("lighter grouped orders require 1..3 legs")
	}
	if groupingType != LighterGroupingOTO && groupingType != LighterGroupingOCO && groupingType != LighterGroupingOTOCO {
		return [40]byte{}, [5]uint64{}, errors.New("invalid lighter groupingType")
	}
	var agg [4]uint64
	firstMarket := orders[0].MarketIndex
	for i, leg := range orders {
		if leg.MarketIndex != firstMarket {
			return [40]byte{}, [5]uint64{}, errors.New("all grouped order legs must share marketIndex")
		}
		if err := validateLighterOrderFields(leg.MarketIndex, leg.ClientOrderIndex, leg.BaseAmount, leg.Price, leg.IsAsk, leg.OrderType, leg.TimeInForce, leg.ReduceOnly, leg.TriggerPrice, leg.OrderExpiry); err != nil {
			return [40]byte{}, [5]uint64{}, fmt.Errorf("grouped order leg %d: %w", i, err)
		}
		legHash := lighterPoseidon2HashNoPad([]uint64{
			gCanon(uint64(leg.MarketIndex)),
			gCanon(uint64(leg.ClientOrderIndex)),
			gCanon(uint64(leg.BaseAmount)),
			gCanon(uint64(leg.Price)),
			gCanon(uint64(leg.IsAsk)),
			gCanon(uint64(leg.OrderType)),
			gCanon(uint64(leg.TimeInForce)),
			gCanon(uint64(leg.ReduceOnly)),
			gCanon(uint64(leg.TriggerPrice)),
			gCanon(uint64(leg.OrderExpiry)),
		})
		if i == 0 {
			agg = legHash
		} else {
			agg = lighterPoseidon2HashTwoToOne(agg, legHash)
		}
	}
	elems := []uint64{
		gCanon(uint64(chainID)),
		gCanon(uint64(LighterTxTypeGroupedOrders)),
		gCanon(uint64(nonce)),
		gCanon(uint64(expiredAt)),
		gCanon(uint64(accountIndex)),
		gCanon(uint64(apiKeyIndex)),
		gCanon(uint64(groupingType)),
		agg[0], agg[1], agg[2], agg[3],
	}
	return attrs.AggregateTxHash(LighterPoseidon2HashToFp5(elems))
}

// LighterApproveIntegratorHash computes L2ApproveIntegratorTxInfo (Tx 45) hash.
func LighterApproveIntegratorHash(
	chainID uint32,
	nonce, expiredAt, accountIndex int64,
	apiKeyIndex uint8,
	integratorAccountIndex int64,
	maxPerpsTakerFee, maxPerpsMakerFee, maxSpotTakerFee, maxSpotMakerFee uint32,
	approvalExpiry int64,
	attrs LighterTxAttributes,
) ([40]byte, [5]uint64, error) {
	if err := validateLighterCommonHeader(accountIndex, apiKeyIndex, nonce, expiredAt); err != nil {
		return [40]byte{}, [5]uint64{}, err
	}
	if integratorAccountIndex <= 0 || integratorAccountIndex > LighterMaxAccountIndex {
		return [40]byte{}, [5]uint64{}, errors.New("lighter integratorAccountIndex out of range")
	}
	if maxPerpsTakerFee > LighterFeeTick || maxPerpsMakerFee > LighterFeeTick || maxSpotTakerFee > LighterFeeTick || maxSpotMakerFee > LighterFeeTick {
		return [40]byte{}, [5]uint64{}, errors.New("lighter integrator fee exceeds protocol FeeTick")
	}
	if approvalExpiry < 0 || approvalExpiry > LighterMaxTimestamp {
		return [40]byte{}, [5]uint64{}, errors.New("lighter approvalExpiry out of range")
	}
	if approvalExpiry == 0 && (maxPerpsTakerFee != 0 || maxPerpsMakerFee != 0 || maxSpotTakerFee != 0 || maxSpotMakerFee != 0) {
		return [40]byte{}, [5]uint64{}, errors.New("lighter approvalExpiry=0 (revocation) requires all fees to be 0")
	}
	elems := []uint64{
		gCanon(uint64(chainID)),
		gCanon(uint64(LighterTxTypeApproveInteg)),
		gCanon(uint64(nonce)),
		gCanon(uint64(expiredAt)),
		gCanon(uint64(accountIndex)),
		gCanon(uint64(apiKeyIndex)),
		gCanon(uint64(integratorAccountIndex)),
		gCanon(uint64(maxPerpsTakerFee)),
		gCanon(uint64(maxPerpsMakerFee)),
		gCanon(uint64(maxSpotTakerFee)),
		gCanon(uint64(maxSpotMakerFee)),
		gCanon(uint64(approvalExpiry)),
	}
	return attrs.AggregateTxHash(LighterPoseidon2HashToFp5(elems))
}

// --- High-Level Signed Transaction Packet Builders ---

func buildLighterSignedTx(network string, chainID uint32, txType uint8, pubKey [40]byte, digest [40]byte, sig [80]byte, wirePayload any, nonce int64, operationID string, estimatedMicroUSD uint64, messageToSign, l1Sig string) (LighterSignedTx, error) {
	txInfoBytes, err := json.Marshal(wirePayload)
	if err != nil {
		return LighterSignedTx{}, err
	}
	return LighterSignedTx{
		Network:           network,
		ChainID:           chainID,
		TxType:            txType,
		PublicKeyHex:      hex.EncodeToString(pubKey[:]),
		TxHashHex:         hex.EncodeToString(digest[:]),
		SignatureHex:      hex.EncodeToString(sig[:]),
		SignatureBase64:   base64.StdEncoding.EncodeToString(sig[:]),
		TxInfoJSON:        string(txInfoBytes),
		MessageToSign:     messageToSign,
		L1Sig:             l1Sig,
		Nonce:             nonce,
		OperationID:       operationID,
		EstimatedMicroUSD: estimatedMicroUSD,
	}, nil
}

// SignLighterCreateOrderTx validates, hashes, signs, and encodes L2CreateOrder (Tx 14).
func SignLighterCreateOrderTx(sk *big.Int, intent LighterOrderIntent, allowMainnet bool) (LighterSignedTx, error) {
	netName, chainID, err := ValidateLighterNetworkAndChainCustodyV2(intent.Network, intent.ChainID, allowMainnet)
	if err != nil {
		return LighterSignedTx{}, err
	}
	if err := validateLighterCommonHeader(intent.AccountIndex, intent.ApiKeyIndex, intent.Nonce, intent.ExpiredAt); err != nil {
		return LighterSignedTx{}, err
	}
	if err := validateLighterOrderFields(intent.MarketIndex, intent.ClientOrderIndex, intent.BaseAmount, intent.Price, intent.IsAsk, intent.OrderType, intent.TimeInForce, intent.ReduceOnly, intent.TriggerPrice, intent.OrderExpiry); err != nil {
		return LighterSignedTx{}, err
	}
	attrs, err := intent.Attributes.ToTxAttributes()
	if err != nil {
		return LighterSignedTx{}, err
	}
	digest, limbs, err := LighterCreateOrderHashWithAttrs(
		chainID, intent.Nonce, intent.ExpiredAt, intent.AccountIndex, intent.ApiKeyIndex,
		intent.MarketIndex, intent.ClientOrderIndex, intent.BaseAmount, intent.Price,
		intent.IsAsk, intent.OrderType, intent.TimeInForce, intent.ReduceOnly,
		intent.TriggerPrice, intent.OrderExpiry, attrs,
	)
	if err != nil {
		return LighterSignedTx{}, err
	}
	sig, err := LighterSignHashedMessage(limbs, sk)
	if err != nil {
		return LighterSignedTx{}, err
	}
	pk := LighterPubKeyFromScalar(sk)
	wire := lighterWireCreateOrderTx{
		AccountIndex: intent.AccountIndex,
		ApiKeyIndex:  intent.ApiKeyIndex,
		lighterWireOrderInfo: &lighterWireOrderInfo{
			MarketIndex:      intent.MarketIndex,
			ClientOrderIndex: intent.ClientOrderIndex,
			BaseAmount:       intent.BaseAmount,
			Price:            intent.Price,
			IsAsk:            intent.IsAsk,
			Type:             intent.OrderType,
			TimeInForce:      intent.TimeInForce,
			ReduceOnly:       intent.ReduceOnly,
			TriggerPrice:     intent.TriggerPrice,
			OrderExpiry:      intent.OrderExpiry,
		},
		ExpiredAt:      intent.ExpiredAt,
		Nonce:          intent.Nonce,
		Sig:            sig[:],
		L2TxAttributes: attrs,
	}
	return buildLighterSignedTx(netName, chainID, LighterTxTypeCreateOrder, pk, digest, sig, wire, intent.Nonce, intent.OperationID, intent.EstimatedMicroUSD, "", "")
}

// SignLighterModifyOrderTx validates, hashes, signs, and encodes L2ModifyOrder (Tx 17).
func SignLighterModifyOrderTx(sk *big.Int, intent LighterModifyIntent, allowMainnet bool) (LighterSignedTx, error) {
	netName, chainID, err := ValidateLighterNetworkAndChainCustodyV2(intent.Network, intent.ChainID, allowMainnet)
	if err != nil {
		return LighterSignedTx{}, err
	}
	attrs, err := intent.Attributes.ToTxAttributes()
	if err != nil {
		return LighterSignedTx{}, err
	}
	digest, limbs, err := LighterModifyOrderHash(
		chainID, intent.Nonce, intent.ExpiredAt, intent.AccountIndex, intent.ApiKeyIndex,
		intent.MarketIndex, intent.OrderIndex, intent.BaseAmount, intent.Price, intent.TriggerPrice, attrs,
	)
	if err != nil {
		return LighterSignedTx{}, err
	}
	sig, err := LighterSignHashedMessage(limbs, sk)
	if err != nil {
		return LighterSignedTx{}, err
	}
	pk := LighterPubKeyFromScalar(sk)
	wire := lighterWireModifyOrderTx{
		AccountIndex:   intent.AccountIndex,
		ApiKeyIndex:    intent.ApiKeyIndex,
		MarketIndex:    intent.MarketIndex,
		Index:          intent.OrderIndex,
		BaseAmount:     intent.BaseAmount,
		Price:          intent.Price,
		TriggerPrice:   intent.TriggerPrice,
		ExpiredAt:      intent.ExpiredAt,
		Nonce:          intent.Nonce,
		Sig:            sig[:],
		L2TxAttributes: attrs,
	}
	return buildLighterSignedTx(netName, chainID, LighterTxTypeModifyOrder, pk, digest, sig, wire, intent.Nonce, intent.OperationID, intent.EstimatedMicroUSD, "", "")
}

// SignLighterCancelOrderTx validates, hashes, signs, and encodes L2CancelOrder (Tx 15).
func SignLighterCancelOrderTx(sk *big.Int, intent LighterCancelIntent, allowMainnet bool) (LighterSignedTx, error) {
	netName, chainID, err := ValidateLighterNetworkAndChainCustodyV2(intent.Network, intent.ChainID, allowMainnet)
	if err != nil {
		return LighterSignedTx{}, err
	}
	if err := validateLighterCommonHeader(intent.AccountIndex, intent.ApiKeyIndex, intent.Nonce, intent.ExpiredAt); err != nil {
		return LighterSignedTx{}, err
	}
	if err := validateLighterMarketIndex(intent.MarketIndex); err != nil {
		return LighterSignedTx{}, err
	}
	if intent.OrderIndex < 1 || intent.OrderIndex > LighterMaxOrderIndex {
		return LighterSignedTx{}, errors.New("lighter cancel orderIndex out of range")
	}
	attrs, err := intent.Attributes.ToTxAttributes()
	if err != nil {
		return LighterSignedTx{}, err
	}
	digest, limbs, err := LighterCancelOrderHashWithAttrs(
		chainID, intent.Nonce, intent.ExpiredAt, intent.AccountIndex, intent.ApiKeyIndex,
		intent.MarketIndex, intent.OrderIndex, attrs,
	)
	if err != nil {
		return LighterSignedTx{}, err
	}
	sig, err := LighterSignHashedMessage(limbs, sk)
	if err != nil {
		return LighterSignedTx{}, err
	}
	pk := LighterPubKeyFromScalar(sk)
	wire := lighterWireCancelOrderTx{
		AccountIndex:   intent.AccountIndex,
		ApiKeyIndex:    intent.ApiKeyIndex,
		MarketIndex:    intent.MarketIndex,
		Index:          intent.OrderIndex,
		ExpiredAt:      intent.ExpiredAt,
		Nonce:          intent.Nonce,
		Sig:            sig[:],
		L2TxAttributes: attrs,
	}
	return buildLighterSignedTx(netName, chainID, LighterTxTypeCancelOrder, pk, digest, sig, wire, intent.Nonce, intent.OperationID, 0, "", "")
}

// SignLighterCancelAllOrdersTx validates, hashes, signs, and encodes L2CancelAllOrders (Tx 16).
func SignLighterCancelAllOrdersTx(sk *big.Int, intent LighterCancelAllIntent, allowMainnet bool) (LighterSignedTx, error) {
	netName, chainID, err := ValidateLighterNetworkAndChainCustodyV2(intent.Network, intent.ChainID, allowMainnet)
	if err != nil {
		return LighterSignedTx{}, err
	}
	attrs, err := intent.Attributes.ToTxAttributes()
	if err != nil {
		return LighterSignedTx{}, err
	}
	digest, limbs, err := LighterCancelAllOrdersHash(
		chainID, intent.Nonce, intent.ExpiredAt, intent.AccountIndex, intent.ApiKeyIndex,
		intent.TimeInForce, intent.Time, attrs,
	)
	if err != nil {
		return LighterSignedTx{}, err
	}
	sig, err := LighterSignHashedMessage(limbs, sk)
	if err != nil {
		return LighterSignedTx{}, err
	}
	pk := LighterPubKeyFromScalar(sk)
	wire := lighterWireCancelAllOrdersTx{
		AccountIndex:   intent.AccountIndex,
		ApiKeyIndex:    intent.ApiKeyIndex,
		TimeInForce:    intent.TimeInForce,
		Time:           intent.Time,
		ExpiredAt:      intent.ExpiredAt,
		Nonce:          intent.Nonce,
		Sig:            sig[:],
		L2TxAttributes: attrs,
	}
	return buildLighterSignedTx(netName, chainID, LighterTxTypeCancelAll, pk, digest, sig, wire, intent.Nonce, intent.OperationID, 0, "", "")
}

// SignLighterUpdateLeverageTx validates, hashes, signs, and encodes L2UpdateLeverage (Tx 20).
func SignLighterUpdateLeverageTx(sk *big.Int, intent LighterUpdateLeverageIntent, allowMainnet bool) (LighterSignedTx, error) {
	netName, chainID, err := ValidateLighterNetworkAndChainCustodyV2(intent.Network, intent.ChainID, allowMainnet)
	if err != nil {
		return LighterSignedTx{}, err
	}
	if err := validateLighterCommonHeader(intent.AccountIndex, intent.ApiKeyIndex, intent.Nonce, intent.ExpiredAt); err != nil {
		return LighterSignedTx{}, err
	}
	if err := validateLighterMarketIndex(intent.MarketIndex); err != nil {
		return LighterSignedTx{}, err
	}
	if intent.Leverage == 0 || intent.Leverage > LighterMaxHardLeverage {
		return LighterSignedTx{}, fmt.Errorf("lighter leverage must be 1..%d", LighterMaxHardLeverage)
	}
	if intent.MarginMode != LighterMarginModeCross && intent.MarginMode != LighterMarginModeIsolated {
		return LighterSignedTx{}, errors.New("lighter marginMode must be 0 (cross) or 1 (isolated)")
	}
	imf := uint16(uint32(LighterMarginFractionTick) / intent.Leverage)
	if imf == 0 {
		imf = 1
	}
	attrs, err := intent.Attributes.ToTxAttributes()
	if err != nil {
		return LighterSignedTx{}, err
	}
	digest, limbs, err := LighterUpdateLeverageHashWithAttrs(
		chainID, intent.Nonce, intent.ExpiredAt, intent.AccountIndex, intent.ApiKeyIndex,
		intent.MarketIndex, imf, intent.MarginMode, attrs,
	)
	if err != nil {
		return LighterSignedTx{}, err
	}
	sig, err := LighterSignHashedMessage(limbs, sk)
	if err != nil {
		return LighterSignedTx{}, err
	}
	pk := LighterPubKeyFromScalar(sk)
	wire := lighterWireUpdateLeverageTx{
		AccountIndex:          intent.AccountIndex,
		ApiKeyIndex:           intent.ApiKeyIndex,
		MarketIndex:           intent.MarketIndex,
		InitialMarginFraction: imf,
		MarginMode:            intent.MarginMode,
		ExpiredAt:             intent.ExpiredAt,
		Nonce:                 intent.Nonce,
		Sig:                   sig[:],
		L2TxAttributes:        attrs,
	}
	return buildLighterSignedTx(netName, chainID, LighterTxTypeUpdateLev, pk, digest, sig, wire, intent.Nonce, intent.OperationID, 0, "", "")
}

// SignLighterUpdateMarginTx validates, hashes, signs, and encodes L2UpdateMargin (Tx 29).
func SignLighterUpdateMarginTx(sk *big.Int, intent LighterUpdateMarginIntent, allowMainnet bool) (LighterSignedTx, error) {
	netName, chainID, err := ValidateLighterNetworkAndChainCustodyV2(intent.Network, intent.ChainID, allowMainnet)
	if err != nil {
		return LighterSignedTx{}, err
	}
	attrs, err := intent.Attributes.ToTxAttributes()
	if err != nil {
		return LighterSignedTx{}, err
	}
	digest, limbs, err := LighterUpdateMarginHash(
		chainID, intent.Nonce, intent.ExpiredAt, intent.AccountIndex, intent.ApiKeyIndex,
		intent.MarketIndex, intent.USDCAmount, intent.Direction, attrs,
	)
	if err != nil {
		return LighterSignedTx{}, err
	}
	sig, err := LighterSignHashedMessage(limbs, sk)
	if err != nil {
		return LighterSignedTx{}, err
	}
	pk := LighterPubKeyFromScalar(sk)
	wire := lighterWireUpdateMarginTx{
		AccountIndex:   intent.AccountIndex,
		ApiKeyIndex:    intent.ApiKeyIndex,
		MarketIndex:    intent.MarketIndex,
		USDCAmount:     intent.USDCAmount,
		Direction:      intent.Direction,
		ExpiredAt:      intent.ExpiredAt,
		Nonce:          intent.Nonce,
		Sig:            sig[:],
		L2TxAttributes: attrs,
	}
	return buildLighterSignedTx(netName, chainID, LighterTxTypeUpdateMargin, pk, digest, sig, wire, intent.Nonce, intent.OperationID, uint64(intent.USDCAmount), "", "")
}

// SignLighterGroupedOrdersTx validates, hashes, signs, and encodes L2CreateGroupedOrders (Tx 28).
func SignLighterGroupedOrdersTx(sk *big.Int, intent LighterGroupedOrdersIntent, allowMainnet bool) (LighterSignedTx, error) {
	netName, chainID, err := ValidateLighterNetworkAndChainCustodyV2(intent.Network, intent.ChainID, allowMainnet)
	if err != nil {
		return LighterSignedTx{}, err
	}
	attrs, err := intent.Attributes.ToTxAttributes()
	if err != nil {
		return LighterSignedTx{}, err
	}
	digest, limbs, err := LighterCreateGroupedOrdersHash(
		chainID, intent.Nonce, intent.ExpiredAt, intent.AccountIndex, intent.ApiKeyIndex,
		intent.GroupingType, intent.Orders, attrs,
	)
	if err != nil {
		return LighterSignedTx{}, err
	}
	sig, err := LighterSignHashedMessage(limbs, sk)
	if err != nil {
		return LighterSignedTx{}, err
	}
	pk := LighterPubKeyFromScalar(sk)
	wireOrders := make([]*lighterWireOrderInfo, 0, len(intent.Orders))
	for _, leg := range intent.Orders {
		wireOrders = append(wireOrders, &lighterWireOrderInfo{
			MarketIndex:      leg.MarketIndex,
			ClientOrderIndex: leg.ClientOrderIndex,
			BaseAmount:       leg.BaseAmount,
			Price:            leg.Price,
			IsAsk:            leg.IsAsk,
			Type:             leg.OrderType,
			TimeInForce:      leg.TimeInForce,
			ReduceOnly:       leg.ReduceOnly,
			TriggerPrice:     leg.TriggerPrice,
			OrderExpiry:      leg.OrderExpiry,
		})
	}
	wire := lighterWireGroupedOrdersTx{
		AccountIndex:   intent.AccountIndex,
		ApiKeyIndex:    intent.ApiKeyIndex,
		GroupingType:   intent.GroupingType,
		Orders:         wireOrders,
		ExpiredAt:      intent.ExpiredAt,
		Nonce:          intent.Nonce,
		Sig:            sig[:],
		L2TxAttributes: attrs,
	}
	return buildLighterSignedTx(netName, chainID, LighterTxTypeGroupedOrders, pk, digest, sig, wire, intent.Nonce, intent.OperationID, intent.EstimatedMicroUSD, "", "")
}

// SignLighterChangePubKeyTx validates, hashes, signs with the new ECgFp5 key, and encodes L2ChangePubKey (Tx 8).
// Optional l1SigHex (65-byte 0x hex) can be embedded directly (e.g., from local Custody V2 EVM wallet);
// otherwise MessageToSign is populated for browser personal_sign followed by AttachLighterL1Sig.
func SignLighterChangePubKeyTx(sk *big.Int, intent LighterChangePubKeyIntent, l1SigHex string, allowMainnet bool) (LighterSignedTx, error) {
	netName, chainID, err := ValidateLighterNetworkAndChainCustodyV2(intent.Network, intent.ChainID, allowMainnet)
	if err != nil {
		return LighterSignedTx{}, err
	}
	pk := LighterPubKeyFromScalar(sk)
	if strings.TrimSpace(intent.PubKeyHex) != "" {
		wantPK, err := ParseLighterPubKeyHex(intent.PubKeyHex)
		if err != nil {
			return LighterSignedTx{}, err
		}
		if wantPK != pk {
			return LighterSignedTx{}, errors.New("lighter changePubKey pubKeyHex does not match signing key")
		}
	}
	canonL1Sig := ""
	if strings.TrimSpace(l1SigHex) != "" {
		canonL1Sig, err = ValidateLighterL1Signature(l1SigHex)
		if err != nil {
			return LighterSignedTx{}, err
		}
	}
	attrs, err := intent.Attributes.ToTxAttributes()
	if err != nil {
		return LighterSignedTx{}, err
	}
	digest, limbs, err := LighterChangePubKeyHash(chainID, intent.Nonce, intent.ExpiredAt, intent.AccountIndex, intent.ApiKeyIndex, pk, attrs)
	if err != nil {
		return LighterSignedTx{}, err
	}
	sig, err := LighterSignHashedMessage(limbs, sk)
	if err != nil {
		return LighterSignedTx{}, err
	}
	if err := LighterVerifySignature(pk[:], digest[:], sig[:]); err != nil {
		return LighterSignedTx{}, fmt.Errorf("self-verify changePubKey sig: %w", err)
	}
	msgToSign := LighterChangePubKeyL1Message(pk, intent.Nonce, intent.AccountIndex, intent.ApiKeyIndex)
	wire := lighterWireChangePubKeyTx{
		AccountIndex:   intent.AccountIndex,
		ApiKeyIndex:    intent.ApiKeyIndex,
		PubKey:         pk[:],
		L1Sig:          canonL1Sig,
		ExpiredAt:      intent.ExpiredAt,
		Nonce:          intent.Nonce,
		Sig:            sig[:],
		L2TxAttributes: attrs,
	}
	return buildLighterSignedTx(netName, chainID, LighterTxTypeChangePubKey, pk, digest, sig, wire, intent.Nonce, intent.OperationID, 0, msgToSign, canonL1Sig)
}

// SignLighterApproveIntegratorTx validates, hashes, signs, and encodes L2ApproveIntegrator (Tx 45).
func SignLighterApproveIntegratorTx(sk *big.Int, intent LighterApproveIntegratorIntent, l1SigHex string, allowMainnet bool) (LighterSignedTx, error) {
	netName, chainID, err := ValidateLighterNetworkAndChainCustodyV2(intent.Network, intent.ChainID, allowMainnet)
	if err != nil {
		return LighterSignedTx{}, err
	}
	canonL1Sig := ""
	if strings.TrimSpace(l1SigHex) != "" {
		canonL1Sig, err = ValidateLighterL1Signature(l1SigHex)
		if err != nil {
			return LighterSignedTx{}, err
		}
	}
	attrs, err := intent.Attributes.ToTxAttributes()
	if err != nil {
		return LighterSignedTx{}, err
	}
	digest, limbs, err := LighterApproveIntegratorHash(
		chainID, intent.Nonce, intent.ExpiredAt, intent.AccountIndex, intent.ApiKeyIndex,
		intent.IntegratorAccountIndex, intent.MaxPerpsTakerFee, intent.MaxPerpsMakerFee,
		intent.MaxSpotTakerFee, intent.MaxSpotMakerFee, intent.ApprovalExpiry, attrs,
	)
	if err != nil {
		return LighterSignedTx{}, err
	}
	sig, err := LighterSignHashedMessage(limbs, sk)
	if err != nil {
		return LighterSignedTx{}, err
	}
	pk := LighterPubKeyFromScalar(sk)
	msgToSign := LighterApproveIntegratorL1Message(
		intent.Nonce, intent.AccountIndex, intent.ApiKeyIndex,
		intent.IntegratorAccountIndex, intent.MaxPerpsTakerFee, intent.MaxPerpsMakerFee,
		intent.MaxSpotTakerFee, intent.MaxSpotMakerFee, intent.ApprovalExpiry, chainID,
	)
	wire := lighterWireApproveIntegratorTx{
		AccountIndex:           intent.AccountIndex,
		ApiKeyIndex:            intent.ApiKeyIndex,
		IntegratorAccountIndex: intent.IntegratorAccountIndex,
		MaxPerpsTakerFee:       intent.MaxPerpsTakerFee,
		MaxPerpsMakerFee:       intent.MaxPerpsMakerFee,
		MaxSpotTakerFee:        intent.MaxSpotTakerFee,
		MaxSpotMakerFee:        intent.MaxSpotMakerFee,
		ApprovalExpiry:         intent.ApprovalExpiry,
		ExpiredAt:              intent.ExpiredAt,
		Nonce:                  intent.Nonce,
		Sig:                    sig[:],
		L1Sig:                  canonL1Sig,
		L2TxAttributes:         attrs,
	}
	return buildLighterSignedTx(netName, chainID, LighterTxTypeApproveInteg, pk, digest, sig, wire, intent.Nonce, intent.OperationID, 0, msgToSign, canonL1Sig)
}

// LighterCreateAuthToken signs a private Lighter API auth token matching elliottech/lighter-go ConstructAuthToken:
// "<deadlineUnixSec>:<accountIndex>:<apiKeyIndex>:<schnorrSigHex80B>".
func LighterCreateAuthToken(sk *big.Int, deadlineUnixSec int64, accountIndex int64, apiKeyIndex uint8) (string, error) {
	if sk == nil || sk.Sign() <= 0 {
		return "", errors.New("valid Lighter private key required")
	}
	if deadlineUnixSec <= 0 {
		return "", errors.New("lighter auth token deadline must be positive unix seconds")
	}
	if accountIndex < 0 || accountIndex > LighterMaxAccountIndex {
		return "", errors.New("lighter auth token accountIndex out of range")
	}
	if apiKeyIndex > LighterMaxApiKeyIndex {
		return "", errors.New("lighter auth token apiKeyIndex out of range")
	}
	message := fmt.Sprintf("%d:%d:%d", deadlineUnixSec, accountIndex, apiKeyIndex)
	elems, err := lighterBytesToGoldilocksArray([]byte(message))
	if err != nil {
		return "", err
	}
	msgHash := LighterPoseidon2HashToFp5(elems)
	sig, err := LighterSignHashedMessage(msgHash, sk)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s:%s", message, hex.EncodeToString(sig[:])), nil
}

// LighterVerifyAuthToken parses and cryptographically verifies a Lighter Schnorr auth token against pubKey40.
func LighterVerifyAuthToken(pubKey40 []byte, token string) (deadlineUnixSec int64, accountIndex int64, apiKeyIndex uint8, err error) {
	parts := strings.Split(strings.TrimSpace(token), ":")
	if len(parts) != 4 {
		return 0, 0, 0, errors.New("invalid lighter auth token format")
	}
	deadlineUnixSec, err = strconv.ParseInt(parts[0], 10, 64)
	if err != nil || deadlineUnixSec <= 0 {
		return 0, 0, 0, errors.New("invalid lighter auth token deadline")
	}
	accountIndex, err = strconv.ParseInt(parts[1], 10, 64)
	if err != nil || accountIndex < 0 || accountIndex > LighterMaxAccountIndex {
		return 0, 0, 0, errors.New("invalid lighter auth token accountIndex")
	}
	apiIdx64, err := strconv.ParseUint(parts[2], 10, 8)
	if err != nil || uint8(apiIdx64) > LighterMaxApiKeyIndex {
		return 0, 0, 0, errors.New("invalid lighter auth token apiKeyIndex")
	}
	apiKeyIndex = uint8(apiIdx64)
	sigBytes, err := hex.DecodeString(parts[3])
	if err != nil || len(sigBytes) != 80 {
		return 0, 0, 0, errors.New("invalid lighter auth token signature hex")
	}
	message := fmt.Sprintf("%s:%s:%s", parts[0], parts[1], parts[2])
	elems, err := lighterBytesToGoldilocksArray([]byte(message))
	if err != nil {
		return 0, 0, 0, err
	}
	msgHash := LighterPoseidon2HashToFp5(elems)
	msgBytes := fp5(msgHash).toLEBytes()
	if err := LighterVerifySignature(pubKey40, msgBytes[:], sigBytes); err != nil {
		return 0, 0, 0, err
	}
	return deadlineUnixSec, accountIndex, apiKeyIndex, nil
}
