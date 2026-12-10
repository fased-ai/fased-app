package venuecrypto

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
)

// EIP712Domain defines the structured typed-data domain parameters.
type EIP712Domain struct {
	Name              string
	Version           string
	ChainID           *big.Int
	VerifyingContract string
	Salt              [32]byte
	HasSalt           bool
}

var eip712AgentTypeHash = Keccak256([]byte("Agent(string source,bytes32 connectionId)"))

// EIP712DomainSeparator computes hashStruct(eip712Domain) per EIP-712.
func EIP712DomainSeparator(d EIP712Domain) ([32]byte, error) {
	var fields []string
	var encoded [][]byte

	if d.Name != "" {
		fields = append(fields, "string name")
		h := Keccak256([]byte(d.Name))
		encoded = append(encoded, h[:])
	}
	if d.Version != "" {
		fields = append(fields, "string version")
		h := Keccak256([]byte(d.Version))
		encoded = append(encoded, h[:])
	}
	if d.ChainID != nil {
		if d.ChainID.Sign() < 0 || d.ChainID.BitLen() > 256 {
			return [32]byte{}, errors.New("invalid EIP-712 chainId")
		}
		fields = append(fields, "uint256 chainId")
		var word [32]byte
		d.ChainID.FillBytes(word[:])
		encoded = append(encoded, word[:])
	}
	if d.VerifyingContract != "" {
		canon, err := ValidateEthereumAddress(d.VerifyingContract)
		if err != nil {
			return [32]byte{}, err
		}
		raw, _ := hex.DecodeString(canon[2:])
		fields = append(fields, "address verifyingContract")
		var word [32]byte
		copy(word[12:], raw)
		encoded = append(encoded, word[:])
	}
	if d.HasSalt {
		fields = append(fields, "bytes32 salt")
		saltCopy := d.Salt
		encoded = append(encoded, saltCopy[:])
	}
	if len(fields) == 0 {
		return [32]byte{}, errors.New("empty EIP-712 domain")
	}

	typeString := "EIP712Domain(" + strings.Join(fields, ",") + ")"
	typeHash := Keccak256([]byte(typeString))

	var buf bytes.Buffer
	buf.Write(typeHash[:])
	for _, w := range encoded {
		buf.Write(w)
	}
	return Keccak256(buf.Bytes()), nil
}

// EIP712Digest computes keccak256("\x19\x01" || domainSeparator || structHash).
func EIP712Digest(domainSeparator, structHash [32]byte) [32]byte {
	return Keccak256([]byte{0x19, 0x01}, domainSeparator[:], structHash[:])
}

// HyperliquidExchangeDomain returns the canonical Hyperliquid L1 phantom-agent domain.
func HyperliquidExchangeDomain() EIP712Domain {
	return EIP712Domain{
		Name:              "Exchange",
		Version:           "1",
		ChainID:           big.NewInt(1337),
		VerifyingContract: "0x0000000000000000000000000000000000000000",
	}
}

type msgpackKV struct {
	Key string
	Val any
}

func appendMsgpackString(buf *bytes.Buffer, s string) error {
	b := []byte(s)
	n := len(b)
	switch {
	case n < 32:
		buf.WriteByte(byte(0xa0 | n))
	case n <= 0xff:
		buf.WriteByte(0xd9)
		buf.WriteByte(byte(n))
	case n <= 0xffff:
		buf.WriteByte(0xda)
		var l [2]byte
		binary.BigEndian.PutUint16(l[:], uint16(n))
		buf.Write(l[:])
	default:
		return errors.New("msgpack string too large")
	}
	buf.Write(b)
	return nil
}

func appendMsgpackUint(buf *bytes.Buffer, v uint64) {
	switch {
	case v <= 0x7f:
		buf.WriteByte(byte(v))
	case v <= 0xff:
		buf.WriteByte(0xcc)
		buf.WriteByte(byte(v))
	case v <= 0xffff:
		buf.WriteByte(0xcd)
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(v))
		buf.Write(b[:])
	case v <= 0xffffffff:
		buf.WriteByte(0xce)
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(v))
		buf.Write(b[:])
	default:
		buf.WriteByte(0xcf)
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], v)
		buf.Write(b[:])
	}
}

func appendMsgpackValue(buf *bytes.Buffer, v any) error {
	switch val := v.(type) {
	case nil:
		buf.WriteByte(0xc0)
	case bool:
		if val {
			buf.WriteByte(0xc3)
		} else {
			buf.WriteByte(0xc2)
		}
	case int64:
		if val >= 0 {
			appendMsgpackUint(buf, uint64(val))
		} else if val >= -32 {
			buf.WriteByte(byte(int8(val)))
		} else if val >= -128 {
			buf.WriteByte(0xd0)
			buf.WriteByte(byte(int8(val)))
		} else if val >= -32768 {
			buf.WriteByte(0xd1)
			var b [2]byte
			binary.BigEndian.PutUint16(b[:], uint16(int16(val)))
			buf.Write(b[:])
		} else if val >= -2147483648 {
			buf.WriteByte(0xd2)
			var b [4]byte
			binary.BigEndian.PutUint32(b[:], uint32(int32(val)))
			buf.Write(b[:])
		} else {
			buf.WriteByte(0xd3)
			var b [8]byte
			binary.BigEndian.PutUint64(b[:], uint64(val))
			buf.Write(b[:])
		}
	case uint8:
		appendMsgpackUint(buf, uint64(val))
	case uint32:
		appendMsgpackUint(buf, uint64(val))
	case uint64:
		appendMsgpackUint(buf, val)
	case string:
		return appendMsgpackString(buf, val)
	case []msgpackKV:
		n := len(val)
		if n < 16 {
			buf.WriteByte(byte(0x80 | n))
		} else if n <= 0xffff {
			buf.WriteByte(0xde)
			var l [2]byte
			binary.BigEndian.PutUint16(l[:], uint16(n))
			buf.Write(l[:])
		} else {
			return errors.New("msgpack map too large")
		}
		for _, kv := range val {
			if err := appendMsgpackString(buf, kv.Key); err != nil {
				return err
			}
			if err := appendMsgpackValue(buf, kv.Val); err != nil {
				return err
			}
		}
	case []any:
		n := len(val)
		if n < 16 {
			buf.WriteByte(byte(0x90 | n))
		} else if n <= 0xffff {
			buf.WriteByte(0xdc)
			var l [2]byte
			binary.BigEndian.PutUint16(l[:], uint16(n))
			buf.Write(l[:])
		} else {
			return errors.New("msgpack array too large")
		}
		for _, item := range val {
			if err := appendMsgpackValue(buf, item); err != nil {
				return err
			}
		}
	default:
		return errors.New("unsupported msgpack field type")
	}
	return nil
}

func encodeHyperliquidMsgpack(kvs []msgpackKV) ([]byte, error) {
	var buf bytes.Buffer
	if err := appendMsgpackValue(&buf, kvs); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func buildHyperliquidOrderWireKV(intent HyperliquidOrderIntent) ([]msgpackKV, error) {
	pxNorm, err := NormalizeHyperliquidDecimal(intent.LimitPrice)
	if err != nil {
		return nil, err
	}
	szNorm, err := NormalizeHyperliquidDecimal(intent.Size)
	if err != nil {
		return nil, err
	}
	var typeKV []msgpackKV
	if intent.Trigger != nil {
		tpsl := strings.ToLower(strings.TrimSpace(intent.Trigger.TPSL))
		if tpsl != "tp" && tpsl != "sl" {
			return nil, errors.New("unsupported trigger tpsl (expected tp or sl)")
		}
		trigNorm, tErr := NormalizeHyperliquidDecimal(intent.Trigger.TriggerPrice)
		if tErr != nil {
			return nil, tErr
		}
		typeKV = []msgpackKV{
			{Key: "trigger", Val: []msgpackKV{
				{Key: "isMarket", Val: intent.Trigger.IsMarket},
				{Key: "triggerPx", Val: trigNorm},
				{Key: "tpsl", Val: tpsl},
			}},
		}
	} else {
		if intent.TimeInForce != "Gtc" && intent.TimeInForce != "Ioc" && intent.TimeInForce != "Alo" {
			return nil, errors.New("unsupported timeInForce")
		}
		typeKV = []msgpackKV{
			{Key: "limit", Val: []msgpackKV{
				{Key: "tif", Val: intent.TimeInForce},
			}},
		}
	}
	orderKV := []msgpackKV{
		{Key: "a", Val: intent.AssetIndex},
		{Key: "b", Val: intent.IsBuy},
		{Key: "p", Val: pxNorm},
		{Key: "s", Val: szNorm},
		{Key: "r", Val: intent.ReduceOnly},
		{Key: "t", Val: typeKV},
	}
	if intent.ClientOrderID != "" {
		orderKV = append(orderKV, msgpackKV{Key: "c", Val: strings.ToLower(intent.ClientOrderID)})
	}
	return orderKV, nil
}

// EncodeHyperliquidOrderAction serializes a single limit or trigger order action in canonical
// Hyperliquid L1 msgpack key order.
func EncodeHyperliquidOrderAction(intent HyperliquidOrderIntent) ([]byte, error) {
	orderKV, err := buildHyperliquidOrderWireKV(intent)
	if err != nil {
		return nil, err
	}
	grouping := intent.Grouping
	if grouping == "" {
		grouping = "na"
	}
	if grouping != "na" && grouping != "normalTpsl" && grouping != "positionTpsl" {
		return nil, errors.New("unsupported Hyperliquid grouping")
	}
	actionKV := []msgpackKV{
		{Key: "type", Val: "order"},
		{Key: "orders", Val: []any{orderKV}},
		{Key: "grouping", Val: grouping},
	}
	if strings.TrimSpace(intent.BuilderAddress) != "" && intent.BuilderFeeTenthsBps > 0 {
		canonBuilder, err := ValidateEthereumAddress(intent.BuilderAddress)
		if err != nil {
			return nil, err
		}
		if intent.BuilderFeeTenthsBps > 100 {
			return nil, errors.New("builderFeeTenthsBps exceeds Hyperliquid 0.10% perp cap (100)")
		}
		actionKV = append(actionKV, msgpackKV{
			Key: "builder",
			Val: []msgpackKV{
				{Key: "b", Val: strings.ToLower(canonBuilder)},
				{Key: "f", Val: intent.BuilderFeeTenthsBps},
			},
		})
	}
	return encodeHyperliquidMsgpack(actionKV)
}

// EncodeHyperliquidModifyAction serializes a native modify-by-oid L1 action in canonical
// Hyperliquid msgpack key order (type, oid, order).
func EncodeHyperliquidModifyAction(intent HyperliquidModifyIntent) ([]byte, error) {
	if intent.OrderID == 0 {
		return nil, errors.New("modify requires non-zero orderId")
	}
	if strings.TrimSpace(intent.Order.BuilderAddress) != "" || intent.Order.BuilderFeeTenthsBps > 0 {
		return nil, errors.New("modify action cannot include builder fee fields")
	}
	orderKV, err := buildHyperliquidOrderWireKV(intent.Order)
	if err != nil {
		return nil, err
	}
	return encodeHyperliquidMsgpack([]msgpackKV{
		{Key: "type", Val: "modify"},
		{Key: "oid", Val: intent.OrderID},
		{Key: "order", Val: orderKV},
	})
}

// EncodeHyperliquidUpdateLeverageAction serializes an updateLeverage L1 action
// in canonical Hyperliquid msgpack key order (type, asset, isCross, leverage).
func EncodeHyperliquidUpdateLeverageAction(intent HyperliquidUpdateLeverageIntent) ([]byte, error) {
	if IsHyperliquidSpotAssetIndex(intent.AssetIndex) || intent.AssetIndex > HyperliquidMaxAssetIndex || intent.Leverage == 0 {
		return nil, errors.New("updateLeverage requires valid perp asset index and non-zero leverage")
	}
	return encodeHyperliquidMsgpack([]msgpackKV{
		{Key: "type", Val: "updateLeverage"},
		{Key: "asset", Val: intent.AssetIndex},
		{Key: "isCross", Val: intent.IsCross},
		{Key: "leverage", Val: intent.Leverage},
	})
}

// EncodeHyperliquidCancelAction serializes a single cancel-by-oid action in canonical
// Hyperliquid L1 msgpack key order.
func EncodeHyperliquidCancelAction(intent HyperliquidCancelIntent) ([]byte, error) {
	if intent.OrderID == 0 {
		return nil, errors.New("cancel requires non-zero orderId")
	}
	cancelKV := []msgpackKV{
		{Key: "a", Val: intent.AssetIndex},
		{Key: "o", Val: intent.OrderID},
	}
	return encodeHyperliquidMsgpack([]msgpackKV{
		{Key: "type", Val: "cancel"},
		{Key: "cancels", Val: []any{cancelKV}},
	})
}

// EncodeHyperliquidBatchOrderAction serializes 1..20 orders (normalTpsl/scale) in canonical L1 msgpack key order.
func EncodeHyperliquidBatchOrderAction(intent HyperliquidBatchOrderIntent) ([]byte, error) {
	if len(intent.Orders) == 0 {
		return nil, errors.New("batch order requires at least 1 order")
	}
	orderItems := make([]any, 0, len(intent.Orders))
	for _, leg := range intent.Orders {
		kv, err := buildHyperliquidOrderWireKV(leg)
		if err != nil {
			return nil, err
		}
		orderItems = append(orderItems, kv)
	}
	grouping := intent.Grouping
	if grouping == "" {
		grouping = "na"
	}
	if grouping != "na" && grouping != "normalTpsl" && grouping != "positionTpsl" {
		return nil, errors.New("unsupported Hyperliquid grouping")
	}
	actionKV := []msgpackKV{
		{Key: "type", Val: "order"},
		{Key: "orders", Val: orderItems},
		{Key: "grouping", Val: grouping},
	}
	if strings.TrimSpace(intent.BuilderAddress) != "" && intent.BuilderFeeTenthsBps > 0 {
		canonBuilder, err := ValidateEthereumAddress(intent.BuilderAddress)
		if err != nil {
			return nil, err
		}
		if intent.BuilderFeeTenthsBps > 100 {
			return nil, errors.New("builderFeeTenthsBps exceeds Hyperliquid 0.10% perp cap (100)")
		}
		actionKV = append(actionKV, msgpackKV{
			Key: "builder",
			Val: []msgpackKV{
				{Key: "b", Val: strings.ToLower(canonBuilder)},
				{Key: "f", Val: intent.BuilderFeeTenthsBps},
			},
		})
	}
	return encodeHyperliquidMsgpack(actionKV)
}

// EncodeHyperliquidBatchModifyAction serializes 1..20 native modify items in canonical batchModify msgpack key order.
func EncodeHyperliquidBatchModifyAction(intent HyperliquidBatchModifyIntent) ([]byte, error) {
	if len(intent.Modifies) == 0 {
		return nil, errors.New("batchModify requires at least 1 modify")
	}
	modItems := make([]any, 0, len(intent.Modifies))
	for _, m := range intent.Modifies {
		if m.OrderID == 0 {
			return nil, errors.New("batchModify requires non-zero orderId")
		}
		if strings.TrimSpace(m.Order.BuilderAddress) != "" || m.Order.BuilderFeeTenthsBps > 0 {
			return nil, errors.New("batchModify cannot include builder fee fields")
		}
		orderKV, err := buildHyperliquidOrderWireKV(m.Order)
		if err != nil {
			return nil, err
		}
		modItems = append(modItems, []msgpackKV{
			{Key: "oid", Val: m.OrderID},
			{Key: "order", Val: orderKV},
		})
	}
	return encodeHyperliquidMsgpack([]msgpackKV{
		{Key: "type", Val: "batchModify"},
		{Key: "modifies", Val: modItems},
	})
}

// EncodeHyperliquidBatchCancelAction serializes 1..50 cancel items in canonical cancel msgpack key order.
func EncodeHyperliquidBatchCancelAction(intent HyperliquidBatchCancelIntent) ([]byte, error) {
	if len(intent.Cancels) == 0 {
		return nil, errors.New("batch cancel requires at least 1 item")
	}
	cancels := make([]any, 0, len(intent.Cancels))
	for _, item := range intent.Cancels {
		if item.OrderID == 0 {
			return nil, errors.New("cancel requires non-zero orderId")
		}
		cancels = append(cancels, []msgpackKV{
			{Key: "a", Val: item.AssetIndex},
			{Key: "o", Val: item.OrderID},
		})
	}
	return encodeHyperliquidMsgpack([]msgpackKV{
		{Key: "type", Val: "cancel"},
		{Key: "cancels", Val: cancels},
	})
}

// EncodeHyperliquidUpdateIsolatedMarginAction serializes updateIsolatedMargin in canonical msgpack key order.
func EncodeHyperliquidUpdateIsolatedMarginAction(intent HyperliquidUpdateIsolatedMarginIntent) ([]byte, error) {
	if IsHyperliquidSpotAssetIndex(intent.AssetIndex) || intent.AssetIndex > HyperliquidMaxAssetIndex || intent.DeltaMicroUSD == 0 {
		return nil, errors.New("updateIsolatedMargin requires valid perp assetIndex and non-zero ntli")
	}
	return encodeHyperliquidMsgpack([]msgpackKV{
		{Key: "type", Val: "updateIsolatedMargin"},
		{Key: "asset", Val: intent.AssetIndex},
		{Key: "isBuy", Val: intent.IsBuy},
		{Key: "ntli", Val: intent.DeltaMicroUSD},
	})
}

// EncodeHyperliquidTwapOrderAction serializes twapOrder in canonical msgpack key order (a, b, s, r, m, t).
func EncodeHyperliquidTwapOrderAction(intent HyperliquidTwapOrderIntent) ([]byte, error) {
	szNorm, err := NormalizeHyperliquidDecimal(intent.Size)
	if err != nil {
		return nil, err
	}
	if intent.DurationMinutes < 5 || intent.DurationMinutes > 10080 {
		return nil, errors.New("twapOrder duration minutes must be 5..10080")
	}
	return encodeHyperliquidMsgpack([]msgpackKV{
		{Key: "type", Val: "twapOrder"},
		{Key: "twap", Val: []msgpackKV{
			{Key: "a", Val: intent.AssetIndex},
			{Key: "b", Val: intent.IsBuy},
			{Key: "s", Val: szNorm},
			{Key: "r", Val: intent.ReduceOnly},
			{Key: "m", Val: intent.DurationMinutes},
			{Key: "t", Val: intent.Randomize},
		}},
	})
}

// EncodeHyperliquidTwapCancelAction serializes twapCancel in canonical msgpack key order (type, a, t).
func EncodeHyperliquidTwapCancelAction(intent HyperliquidTwapCancelIntent) ([]byte, error) {
	if intent.TwapID == 0 {
		return nil, errors.New("twapCancel requires non-zero twapId")
	}
	return encodeHyperliquidMsgpack([]msgpackKV{
		{Key: "type", Val: "twapCancel"},
		{Key: "a", Val: intent.AssetIndex},
		{Key: "t", Val: intent.TwapID},
	})
}

// EncodeHyperliquidScheduleCancelAction serializes scheduleCancel in canonical msgpack key order.
func EncodeHyperliquidScheduleCancelAction(intent HyperliquidScheduleCancelIntent) ([]byte, error) {
	kvs := []msgpackKV{
		{Key: "type", Val: "scheduleCancel"},
	}
	if intent.TimeMs > 0 {
		kvs = append(kvs, msgpackKV{Key: "time", Val: intent.TimeMs})
	}
	return encodeHyperliquidMsgpack(kvs)
}

// HyperliquidActionConnectionID computes keccak256(msgpack(action) || uint64_be(nonce) || vaultFlag [|| vault20]).
func HyperliquidActionConnectionID(actionMsgpack []byte, nonce uint64, vaultAddress string) ([32]byte, error) {
	if len(actionMsgpack) == 0 || nonce == 0 {
		return [32]byte{}, errors.New("action msgpack and non-zero nonce required")
	}
	var nonceBE [8]byte
	binary.BigEndian.PutUint64(nonceBE[:], nonce)
	if vaultAddress == "" {
		return Keccak256(actionMsgpack, nonceBE[:], []byte{0x00}), nil
	}
	canonVault, err := ValidateEthereumAddress(vaultAddress)
	if err != nil {
		return [32]byte{}, err
	}
	vault20, _ := hex.DecodeString(canonVault[2:])
	return Keccak256(actionMsgpack, nonceBE[:], []byte{0x01}, vault20), nil
}

// HyperliquidAgentDigest computes the EIP-712 Exchange Agent typed-data digest for
// mainnet ("a") or testnet ("b").
func HyperliquidAgentDigest(network string, connectionID [32]byte) ([32]byte, error) {
	var source string
	switch network {
	case "mainnet":
		source = "a"
	case "testnet":
		source = "b"
	default:
		return [32]byte{}, errors.New("Hyperliquid network must be mainnet or testnet")
	}
	domainSep, err := EIP712DomainSeparator(HyperliquidExchangeDomain())
	if err != nil {
		return [32]byte{}, err
	}
	sourceHash := Keccak256([]byte(source))
	structHash := Keccak256(eip712AgentTypeHash[:], sourceHash[:], connectionID[:])
	return EIP712Digest(domainSep, structHash), nil
}

var eip712ApproveBuilderFeeTypeHash = Keccak256([]byte("HyperliquidTransaction:ApproveBuilderFee(string hyperliquidChain,string maxFeeRate,address builder,uint64 nonce)"))

// HyperliquidUserSignedDomain returns the EIP-712 domain for Hyperliquid L1 user-signed actions
// (such as approveBuilderFee), bound to Arbitrum One (42161) on mainnet or Arbitrum Sepolia (421614) on testnet.
func HyperliquidUserSignedDomain(network string) (EIP712Domain, string, error) {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "", "mainnet":
		return EIP712Domain{
			Name:              "HyperliquidSignTransaction",
			Version:           "1",
			ChainID:           big.NewInt(42161),
			VerifyingContract: "0x0000000000000000000000000000000000000000",
		}, "Mainnet", nil
	case "testnet":
		return EIP712Domain{
			Name:              "HyperliquidSignTransaction",
			Version:           "1",
			ChainID:           big.NewInt(421614),
			VerifyingContract: "0x0000000000000000000000000000000000000000",
		}, "Testnet", nil
	default:
		return EIP712Domain{}, "", errors.New("Hyperliquid network must be mainnet or testnet")
	}
}

// HyperliquidApproveBuilderFeeStructHash returns the EIP-712 domain and struct hash for
// Hyperliquid's user-signed ApproveBuilderFee action (covering native HL & all HIP-3 DEXes).
func HyperliquidApproveBuilderFeeStructHash(network, builderAddress, maxFeeRatePct string, nonce uint64) (EIP712Domain, [32]byte, error) {
	if nonce == 0 {
		return EIP712Domain{}, [32]byte{}, errors.New("approveBuilderFee requires non-zero nonce")
	}
	canonBuilder, err := ValidateEthereumAddress(builderAddress)
	if err != nil {
		return EIP712Domain{}, [32]byte{}, err
	}
	rate := strings.TrimSpace(maxFeeRatePct)
	if rate == "" {
		rate = "0.03%"
	}
	domain, chainName, err := HyperliquidUserSignedDomain(network)
	if err != nil {
		return EIP712Domain{}, [32]byte{}, err
	}
	chainHash := Keccak256([]byte(chainName))
	rateHash := Keccak256([]byte(rate))
	builderRaw, _ := hex.DecodeString(canonBuilder[2:])
	var builderWord [32]byte
	copy(builderWord[12:], builderRaw)
	var nonceWord [32]byte
	binary.BigEndian.PutUint64(nonceWord[24:], nonce)
	structHash := Keccak256(
		eip712ApproveBuilderFeeTypeHash[:],
		chainHash[:],
		rateHash[:],
		builderWord[:],
		nonceWord[:],
	)
	return domain, structHash, nil
}

// HyperliquidApproveBuilderFeeDigest computes the canonical EIP-712 digest for Hyperliquid's
// user-signed ApproveBuilderFee action.
func HyperliquidApproveBuilderFeeDigest(network, builderAddress, maxFeeRatePct string, nonce uint64) ([32]byte, error) {
	domain, structHash, err := HyperliquidApproveBuilderFeeStructHash(network, builderAddress, maxFeeRatePct, nonce)
	if err != nil {
		return [32]byte{}, err
	}
	domainSep, err := EIP712DomainSeparator(domain)
	if err != nil {
		return [32]byte{}, err
	}
	return EIP712Digest(domainSep, structHash), nil
}

// VerifyHyperliquidApproveBuilderFeeSignature cryptographically verifies that an external EVM wallet's
// EIP-712 signature (r, s, v) over ApproveBuilderFee was produced by expectedSigner.
func VerifyHyperliquidApproveBuilderFeeSignature(expectedSigner, network, builderAddress, maxFeeRatePct string, nonce uint64, rHex, sHex string, v uint8) error {
	canonSigner, err := ValidateEthereumAddress(expectedSigner)
	if err != nil {
		return err
	}
	digest, err := HyperliquidApproveBuilderFeeDigest(network, builderAddress, maxFeeRatePct, nonce)
	if err != nil {
		return err
	}
	rBytes, err := hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(rHex), "0x"))
	if err != nil || len(rBytes) != 32 {
		return errors.New("invalid signature r (expected 32-byte hex)")
	}
	sBytes, err := hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(sHex), "0x"))
	if err != nil || len(sBytes) != 32 {
		return errors.New("invalid signature s (expected 32-byte hex)")
	}
	if v == 0 || v == 1 {
		v += 27
	}
	var sig ECDSASignature
	copy(sig.R[:], rBytes)
	copy(sig.S[:], sBytes)
	sig.V = v
	return VerifySecp256k1Signature(canonSigner, digest, sig)
}

// SignHyperliquidApproveBuilderFeeWithKey signs an ApproveBuilderFee EIP-712 digest using an ephemeral
// hex secp256k1 private key and zeroizes the key material immediately before returning.
func SignHyperliquidApproveBuilderFeeWithKey(privKeyHex, network, builderAddress, maxFeeRatePct string, nonce uint64) (string, string, uint8, string, error) {
	rawHex := strings.TrimPrefix(strings.TrimSpace(privKeyHex), "0x")
	priv, err := hex.DecodeString(rawHex)
	if err != nil || len(priv) != 32 {
		clear(priv)
		return "", "", 0, "", errors.New("invalid secp256k1 private key hex")
	}
	defer clear(priv)
	uncompressed, _, err := Secp256k1PublicKey(priv)
	if err != nil {
		return "", "", 0, "", err
	}
	addr, err := EthereumAddressFromPublicKey(uncompressed)
	if err != nil {
		return "", "", 0, "", err
	}
	digest, err := HyperliquidApproveBuilderFeeDigest(network, builderAddress, maxFeeRatePct, nonce)
	if err != nil {
		return "", "", 0, "", err
	}
	sig, err := SignSecp256k1Digest(priv, digest)
	if err != nil {
		return "", "", 0, "", err
	}
	return "0x" + hex.EncodeToString(sig.R[:]), "0x" + hex.EncodeToString(sig.S[:]), sig.V, addr, nil
}

var (
	eip712UsdClassTransferTypeHash = Keccak256([]byte("HyperliquidTransaction:UsdClassTransfer(string hyperliquidChain,string amount,bool toPerp,uint64 nonce)"))
	eip712ApproveAgentTypeHash     = Keccak256([]byte("HyperliquidTransaction:ApproveAgent(string hyperliquidChain,address agentAddress,string agentName,uint64 nonce)"))
	eip712WithdrawTypeHash         = Keccak256([]byte("HyperliquidTransaction:Withdraw(string hyperliquidChain,string destination,string amount,uint64 time)"))
)

func verifyECDSAHexSignature(expectedSigner string, digest [32]byte, rHex, sHex string, v uint8) error {
	canonSigner, err := ValidateEthereumAddress(expectedSigner)
	if err != nil {
		return err
	}
	rBytes, err := hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(rHex), "0x"))
	if err != nil || len(rBytes) != 32 {
		return errors.New("invalid signature r (expected 32-byte hex)")
	}
	sBytes, err := hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(sHex), "0x"))
	if err != nil || len(sBytes) != 32 {
		return errors.New("invalid signature s (expected 32-byte hex)")
	}
	if v == 0 || v == 1 {
		v += 27
	}
	var sig ECDSASignature
	copy(sig.R[:], rBytes)
	copy(sig.S[:], sBytes)
	sig.V = v
	return VerifySecp256k1Signature(canonSigner, digest, sig)
}

func signECDSADigestHexWithKey(privKeyHex string, digest [32]byte) (string, string, uint8, string, error) {
	rawHex := strings.TrimPrefix(strings.TrimSpace(privKeyHex), "0x")
	priv, err := hex.DecodeString(rawHex)
	if err != nil || len(priv) != 32 {
		clear(priv)
		return "", "", 0, "", errors.New("invalid secp256k1 private key hex")
	}
	defer clear(priv)
	uncompressed, _, err := Secp256k1PublicKey(priv)
	if err != nil {
		return "", "", 0, "", err
	}
	addr, err := EthereumAddressFromPublicKey(uncompressed)
	if err != nil {
		return "", "", 0, "", err
	}
	sig, err := SignSecp256k1Digest(priv, digest)
	if err != nil {
		return "", "", 0, "", err
	}
	return "0x" + hex.EncodeToString(sig.R[:]), "0x" + hex.EncodeToString(sig.S[:]), sig.V, addr, nil
}

// HyperliquidUsdClassTransferStructHash computes the EIP-712 struct hash for HyperliquidTransaction:UsdClassTransfer.
func HyperliquidUsdClassTransferStructHash(network, amount string, toPerp bool, nonce uint64) (EIP712Domain, [32]byte, error) {
	if nonce == 0 {
		return EIP712Domain{}, [32]byte{}, errors.New("usdClassTransfer requires non-zero nonce")
	}
	amtNorm, err := NormalizeHyperliquidDecimal(strings.TrimSpace(amount))
	if err != nil {
		return EIP712Domain{}, [32]byte{}, err
	}
	domain, chainName, err := HyperliquidUserSignedDomain(network)
	if err != nil {
		return EIP712Domain{}, [32]byte{}, err
	}
	chainHash := Keccak256([]byte(chainName))
	amtHash := Keccak256([]byte(amtNorm))
	var toPerpWord [32]byte
	if toPerp {
		toPerpWord[31] = 1
	}
	var nonceWord [32]byte
	binary.BigEndian.PutUint64(nonceWord[24:], nonce)
	structHash := Keccak256(
		eip712UsdClassTransferTypeHash[:],
		chainHash[:],
		amtHash[:],
		toPerpWord[:],
		nonceWord[:],
	)
	return domain, structHash, nil
}

// HyperliquidUsdClassTransferDigest computes the EIP-712 digest for HyperliquidTransaction:UsdClassTransfer.
func HyperliquidUsdClassTransferDigest(network, amount string, toPerp bool, nonce uint64) ([32]byte, error) {
	domain, structHash, err := HyperliquidUsdClassTransferStructHash(network, amount, toPerp, nonce)
	if err != nil {
		return [32]byte{}, err
	}
	domainSep, err := EIP712DomainSeparator(domain)
	if err != nil {
		return [32]byte{}, err
	}
	return EIP712Digest(domainSep, structHash), nil
}

// VerifyHyperliquidUsdClassTransferSignature verifies an external EIP-712 signature for usdClassTransfer.
func VerifyHyperliquidUsdClassTransferSignature(expectedSigner, network, amount string, toPerp bool, nonce uint64, rHex, sHex string, v uint8) error {
	digest, err := HyperliquidUsdClassTransferDigest(network, amount, toPerp, nonce)
	if err != nil {
		return err
	}
	return verifyECDSAHexSignature(expectedSigner, digest, rHex, sHex, v)
}

// SignHyperliquidUsdClassTransferWithKey signs UsdClassTransfer using a hex secp256k1 key and zeroizes it.
func SignHyperliquidUsdClassTransferWithKey(privKeyHex, network, amount string, toPerp bool, nonce uint64) (string, string, uint8, string, error) {
	digest, err := HyperliquidUsdClassTransferDigest(network, amount, toPerp, nonce)
	if err != nil {
		return "", "", 0, "", err
	}
	return signECDSADigestHexWithKey(privKeyHex, digest)
}

// HyperliquidApproveAgentStructHash computes the EIP-712 struct hash for HyperliquidTransaction:ApproveAgent.
func HyperliquidApproveAgentStructHash(network, agentAddress, agentName string, nonce uint64) (EIP712Domain, [32]byte, error) {
	if nonce == 0 {
		return EIP712Domain{}, [32]byte{}, errors.New("approveAgent requires non-zero nonce")
	}
	canonAgent, err := ValidateEthereumAddress(agentAddress)
	if err != nil {
		return EIP712Domain{}, [32]byte{}, err
	}
	domain, chainName, err := HyperliquidUserSignedDomain(network)
	if err != nil {
		return EIP712Domain{}, [32]byte{}, err
	}
	chainHash := Keccak256([]byte(chainName))
	agentRaw, _ := hex.DecodeString(canonAgent[2:])
	var agentWord [32]byte
	copy(agentWord[12:], agentRaw)
	nameHash := Keccak256([]byte(strings.TrimSpace(agentName)))
	var nonceWord [32]byte
	binary.BigEndian.PutUint64(nonceWord[24:], nonce)
	structHash := Keccak256(
		eip712ApproveAgentTypeHash[:],
		chainHash[:],
		agentWord[:],
		nameHash[:],
		nonceWord[:],
	)
	return domain, structHash, nil
}

// HyperliquidApproveAgentDigest computes the EIP-712 digest for HyperliquidTransaction:ApproveAgent.
func HyperliquidApproveAgentDigest(network, agentAddress, agentName string, nonce uint64) ([32]byte, error) {
	domain, structHash, err := HyperliquidApproveAgentStructHash(network, agentAddress, agentName, nonce)
	if err != nil {
		return [32]byte{}, err
	}
	domainSep, err := EIP712DomainSeparator(domain)
	if err != nil {
		return [32]byte{}, err
	}
	return EIP712Digest(domainSep, structHash), nil
}

// VerifyHyperliquidApproveAgentSignature verifies an external EIP-712 signature for approveAgent.
func VerifyHyperliquidApproveAgentSignature(expectedSigner, network, agentAddress, agentName string, nonce uint64, rHex, sHex string, v uint8) error {
	digest, err := HyperliquidApproveAgentDigest(network, agentAddress, agentName, nonce)
	if err != nil {
		return err
	}
	return verifyECDSAHexSignature(expectedSigner, digest, rHex, sHex, v)
}

// SignHyperliquidApproveAgentWithKey signs ApproveAgent using a hex secp256k1 key and zeroizes it.
func SignHyperliquidApproveAgentWithKey(privKeyHex, network, agentAddress, agentName string, nonce uint64) (string, string, uint8, string, error) {
	digest, err := HyperliquidApproveAgentDigest(network, agentAddress, agentName, nonce)
	if err != nil {
		return "", "", 0, "", err
	}
	return signECDSADigestHexWithKey(privKeyHex, digest)
}

// HyperliquidWithdrawStructHash computes the EIP-712 struct hash for HyperliquidTransaction:Withdraw (withdraw3).
func HyperliquidWithdrawStructHash(network, destination, amount string, timeMs uint64) (EIP712Domain, [32]byte, error) {
	if timeMs == 0 {
		return EIP712Domain{}, [32]byte{}, errors.New("withdraw3 requires non-zero time")
	}
	canonDest, err := ValidateEthereumAddress(destination)
	if err != nil {
		return EIP712Domain{}, [32]byte{}, err
	}
	amtNorm, err := NormalizeHyperliquidDecimal(strings.TrimSpace(amount))
	if err != nil {
		return EIP712Domain{}, [32]byte{}, err
	}
	domain, chainName, err := HyperliquidUserSignedDomain(network)
	if err != nil {
		return EIP712Domain{}, [32]byte{}, err
	}
	chainHash := Keccak256([]byte(chainName))
	destHash := Keccak256([]byte(strings.ToLower(canonDest)))
	amtHash := Keccak256([]byte(amtNorm))
	var timeWord [32]byte
	binary.BigEndian.PutUint64(timeWord[24:], timeMs)
	structHash := Keccak256(
		eip712WithdrawTypeHash[:],
		chainHash[:],
		destHash[:],
		amtHash[:],
		timeWord[:],
	)
	return domain, structHash, nil
}

// HyperliquidWithdrawDigest computes the EIP-712 digest for HyperliquidTransaction:Withdraw (withdraw3).
func HyperliquidWithdrawDigest(network, destination, amount string, timeMs uint64) ([32]byte, error) {
	domain, structHash, err := HyperliquidWithdrawStructHash(network, destination, amount, timeMs)
	if err != nil {
		return [32]byte{}, err
	}
	domainSep, err := EIP712DomainSeparator(domain)
	if err != nil {
		return [32]byte{}, err
	}
	return EIP712Digest(domainSep, structHash), nil
}

// VerifyHyperliquidWithdrawSignature verifies an external EIP-712 signature for Hyperliquid L1 withdraw3.
func VerifyHyperliquidWithdrawSignature(expectedSigner, network, destination, amount string, timeMs uint64, rHex, sHex string, v uint8) error {
	digest, err := HyperliquidWithdrawDigest(network, destination, amount, timeMs)
	if err != nil {
		return err
	}
	return verifyECDSAHexSignature(expectedSigner, digest, rHex, sHex, v)
}

// SignHyperliquidWithdrawWithKey signs Hyperliquid L1 withdraw3 using a hex secp256k1 key and zeroizes it.
func SignHyperliquidWithdrawWithKey(privKeyHex, network, destination, amount string, timeMs uint64) (string, string, uint8, string, error) {
	digest, err := HyperliquidWithdrawDigest(network, destination, amount, timeMs)
	if err != nil {
		return "", "", 0, "", err
	}
	return signECDSADigestHexWithKey(privKeyHex, digest)
}
