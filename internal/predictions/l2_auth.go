package predictions

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// ClobAuthMessage is the canonical EIP-712 attestation message defined by Polymarket CLOB V2.
const ClobAuthMessage = "This message attests that I control the given wallet"

var clobAuthTypeHash = venuecrypto.Keccak256([]byte("ClobAuth(address address,string timestamp,uint256 nonce,string message)"))

// ErrL2CredentialsRequired indicates a live CLOB request was attempted without derived L2 API credentials.
var ErrL2CredentialsRequired = errors.New("Polymarket L2 API credentials required for live CLOB orders (derive CLOB key first)")

// L2Credentials holds a wallet's derived Polymarket CLOB L2 HMAC API credentials.
// Stored strictly KEK-sealed at rest; never returned in API responses or logs.
type L2Credentials struct {
	APIKey     string `json:"apiKey"`
	Secret     string `json:"secret"`
	Passphrase string `json:"passphrase"`
	Address    string `json:"address"`
	ChainID    uint64 `json:"chainId"`
	DerivedAt  int64  `json:"derivedAt"`
}

// LiveOpenOrder summarizes a resting order returned by Polymarket CLOB GET /data/orders.
type LiveOpenOrder struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	Market      string `json:"market,omitempty"`
	AssetID     string `json:"asset_id,omitempty"`
	Side        string `json:"side,omitempty"`
	Price       string `json:"price,omitempty"`
	OrigSize    string `json:"original_size,omitempty"`
	SizeMatched string `json:"size_matched,omitempty"`
}

// BuildClobAuthTypedData constructs the official Polymarket CLOB L1 ClobAuth EIP-712 domain and struct hash.
func BuildClobAuthTypedData(address string, timestampSec int64, nonce uint64, chainID uint64) (venuecrypto.EIP712Domain, [32]byte, error) {
	canonAddr, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return venuecrypto.EIP712Domain{}, [32]byte{}, fmt.Errorf("invalid address: %w", err)
	}
	if chainID == 0 {
		chainID = PolygonMainnetChainID
	}
	if timestampSec <= 0 {
		return venuecrypto.EIP712Domain{}, [32]byte{}, errors.New("positive timestamp required")
	}

	domain := venuecrypto.EIP712Domain{
		Name:    "ClobAuthDomain",
		Version: "1",
		ChainID: new(big.Int).SetUint64(chainID),
	}

	rawAddr, _ := hex.DecodeString(canonAddr[2:])
	var addrWord [32]byte
	copy(addrWord[12:], rawAddr)

	tsHash := venuecrypto.Keccak256([]byte(strconv.FormatInt(timestampSec, 10)))

	var nonceWord [32]byte
	new(big.Int).SetUint64(nonce).FillBytes(nonceWord[:])

	msgHash := venuecrypto.Keccak256([]byte(ClobAuthMessage))

	var buf bytes.Buffer
	buf.Write(clobAuthTypeHash[:])
	buf.Write(addrWord[:])
	buf.Write(tsHash[:])
	buf.Write(nonceWord[:])
	buf.Write(msgHash[:])

	return domain, venuecrypto.Keccak256(buf.Bytes()), nil
}

// BuildL2AuthHeaders computes official Polymarket CLOB V2 L2 HMAC-SHA256 request headers.
func BuildL2AuthHeaders(creds L2Credentials, timestampSec int64, method, requestPath string, body []byte) (map[string]string, error) {
	if strings.TrimSpace(creds.APIKey) == "" || strings.TrimSpace(creds.Secret) == "" || strings.TrimSpace(creds.Passphrase) == "" || strings.TrimSpace(creds.Address) == "" {
		return nil, ErrL2CredentialsRequired
	}
	secretBytes, err := decodePolymarketBase64Secret(creds.Secret)
	if err != nil {
		return nil, fmt.Errorf("decode polymarket L2 secret: %w", err)
	}
	tsStr := strconv.FormatInt(timestampSec, 10)
	upperMethod := strings.ToUpper(strings.TrimSpace(method))
	var msg bytes.Buffer
	msg.WriteString(tsStr)
	msg.WriteString(upperMethod)
	msg.WriteString(requestPath)
	if len(body) > 0 {
		msg.Write(body)
	}
	mac := hmac.New(sha256.New, secretBytes)
	_, _ = mac.Write(msg.Bytes())
	sig := base64.URLEncoding.EncodeToString(mac.Sum(nil))
	return map[string]string{
		"POLY_ADDRESS":    strings.TrimSpace(creds.Address),
		"POLY_SIGNATURE":  sig,
		"POLY_TIMESTAMP":  tsStr,
		"POLY_API_KEY":    strings.TrimSpace(creds.APIKey),
		"POLY_PASSPHRASE": strings.TrimSpace(creds.Passphrase),
	}, nil
}

func decodePolymarketBase64Secret(secret string) ([]byte, error) {
	clean := strings.TrimSpace(secret)
	for _, enc := range []*base64.Encoding{
		base64.URLEncoding,
		base64.RawURLEncoding,
		base64.StdEncoding,
		base64.RawStdEncoding,
	} {
		if b, err := enc.DecodeString(clean); err == nil && len(b) > 0 {
			return b, nil
		}
	}
	return nil, errors.New("invalid base64 secret")
}

// DeriveOrCreateL2Credentials derives (or creates on first use) Polymarket CLOB L2 API credentials
// using an L1 EIP-712 ClobAuth signature produced locally by Custody V2.
func (c *PolymarketClient) DeriveOrCreateL2Credentials(ctx context.Context, address, l1SigHex string, timestampSec int64, nonce uint64, chainID uint64) (L2Credentials, error) {
	canonAddr, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return L2Credentials{}, err
	}
	if chainID == 0 {
		chainID = PolygonMainnetChainID
	}
	if c.fixtureMode {
		return L2Credentials{
			APIKey:     "poly-fixture-key-" + strings.ToLower(canonAddr[2:10]),
			Secret:     base64.URLEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")),
			Passphrase: "poly-fixture-passphrase",
			Address:    canonAddr,
			ChainID:    chainID,
			DerivedAt:  timestampSec,
		}, nil
	}

	callAuth := func(method, path string) (L2Credentials, int, string, error) {
		req, err := http.NewRequestWithContext(ctx, method, c.clobBase+path, nil)
		if err != nil {
			return L2Credentials{}, 0, "", err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("POLY_ADDRESS", canonAddr)
		req.Header.Set("POLY_SIGNATURE", strings.TrimSpace(l1SigHex))
		req.Header.Set("POLY_TIMESTAMP", strconv.FormatInt(timestampSec, 10))
		req.Header.Set("POLY_NONCE", strconv.FormatUint(nonce, 10))
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return L2Credentials{}, 0, "", err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		if err != nil {
			return L2Credentials{}, resp.StatusCode, "", err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return L2Credentials{}, resp.StatusCode, strings.TrimSpace(string(raw)), fmt.Errorf("polymarket %s %s HTTP %d", method, path, resp.StatusCode)
		}
		var out struct {
			APIKey     string `json:"apiKey"`
			Secret     string `json:"secret"`
			Passphrase string `json:"passphrase"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return L2Credentials{}, resp.StatusCode, "", fmt.Errorf("decode polymarket L2 creds: %w", err)
		}
		if strings.TrimSpace(out.APIKey) == "" || strings.TrimSpace(out.Secret) == "" || strings.TrimSpace(out.Passphrase) == "" {
			return L2Credentials{}, resp.StatusCode, "", errors.New("polymarket L2 response missing apiKey/secret/passphrase")
		}
		return L2Credentials{
			APIKey:     strings.TrimSpace(out.APIKey),
			Secret:     strings.TrimSpace(out.Secret),
			Passphrase: strings.TrimSpace(out.Passphrase),
			Address:    canonAddr,
			ChainID:    chainID,
			DerivedAt:  timestampSec,
		}, resp.StatusCode, "", nil
	}

	creds, status, bodyErr, err := callAuth(http.MethodGet, "/auth/derive-api-key")
	if err == nil {
		return creds, nil
	}
	if status == http.StatusBadRequest || status == http.StatusNotFound {
		creds2, _, bodyErr2, err2 := callAuth(http.MethodPost, "/auth/api-key")
		if err2 == nil {
			return creds2, nil
		}
		return L2Credentials{}, fmt.Errorf("%w: %s", err2, bodyErr2)
	}
	return L2Credentials{}, fmt.Errorf("%w: %s", err, bodyErr)
}

// CancelOrder cancels a live resting Polymarket CLOB order via DELETE /order with L2 HMAC authentication.
func (c *PolymarketClient) CancelOrder(ctx context.Context, creds L2Credentials, venueOrderID string) error {
	venueOrderID = strings.TrimSpace(venueOrderID)
	if venueOrderID == "" {
		return errors.New("venueOrderId required")
	}
	if c.fixtureMode {
		return nil
	}
	body, _ := json.Marshal(map[string]string{"orderID": venueOrderID})
	hdrs, err := BuildL2AuthHeaders(creds, c.now().UTC().Unix(), http.MethodDelete, "/order", body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.clobBase+"/order", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	const limit = 64 * 1024
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if readErr != nil || len(raw) > limit {
		return errors.New("incomplete Polymarket cancel receipt")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("polymarket cancel HTTP %d", resp.StatusCode)
	}
	var receipt struct {
		Canceled []string                   `json:"canceled"`
		Rejected map[string]json.RawMessage `json:"not_canceled"`
	}
	if json.Unmarshal(raw, &receipt) != nil || len(receipt.Canceled) != 1 || receipt.Canceled[0] != venueOrderID || len(receipt.Rejected) != 0 {
		return errors.New("Polymarket cancellation unconfirmed")
	}
	return nil
}

func (c *PolymarketClient) readOrders(ctx context.Context, creds L2Credentials, path string) ([]byte, error) {
	if c.fixtureMode {
		return nil, nil
	}
	hdrs, err := BuildL2AuthHeaders(creds, c.now().UTC().Unix(), http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.clobBase+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (512<<10)+1))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound && path != "/data/orders" {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK || len(raw) > 512<<10 {
		return nil, fmt.Errorf("incomplete Polymarket order response (HTTP %d)", resp.StatusCode)
	}
	return raw, nil
}

// FetchOrder checks a missing order individually. Absence is not a fill.
func (c *PolymarketClient) FetchOrder(ctx context.Context, creds L2Credentials, id string) (LiveOpenOrder, error) {
	var order LiveOpenOrder
	if id == "" || len(id) > 256 || strings.Trim(id, "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz_-") != "" {
		return order, errors.New("invalid venue order ID")
	}
	raw, err := c.readOrders(ctx, creds, "/data/order/"+id)
	if err != nil || raw == nil {
		return order, err
	}
	if json.Unmarshal(raw, &order) != nil || order.ID != id {
		return LiveOpenOrder{}, errors.New("invalid Polymarket order receipt")
	}
	return order, nil
}

func (c *PolymarketClient) FetchOpenOrders(ctx context.Context, creds L2Credentials) ([]LiveOpenOrder, error) {
	raw, err := c.readOrders(ctx, creds, "/data/orders")
	if err != nil || raw == nil {
		return nil, err
	}
	var orders []LiveOpenOrder
	if json.Unmarshal(raw, &orders) == nil && orders != nil {
		return orders, nil
	}
	var wrapped struct {
		Data []LiveOpenOrder `json:"data"`
	}
	if json.Unmarshal(raw, &wrapped) != nil || wrapped.Data == nil {
		return nil, errors.New("missing Polymarket order list")
	}
	return wrapped.Data, nil
}
