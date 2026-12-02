package cex

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestSprint6BKrakenMonotonicNonceAndCoinbaseCDPJWT(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Kraken rapid sequential requests produce strictly increasing nonces even within the same millisecond.
	var nonces []int64
	kCli := NewClientWithHTTP(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			b, _ := io.ReadAll(r.Body)
			vals, _ := url.ParseQuery(string(b))
			n, err := strconv.ParseInt(vals.Get("nonce"), 10, 64)
			if err != nil {
				t.Errorf("missing numeric kraken nonce in %q", string(b))
			}
			nonces = append(nonces, n)
			return jsonResp(200, `{"error":[],"result":{"ZUSD":"100.0"}}`), nil
		}),
	})
	kCreds := LiveCredentials{
		APIKey:    "kraken-key-mono",
		APISecret: base64.StdEncoding.EncodeToString([]byte("kraken-secret-key-32-bytes-00001")),
	}
	for i := 0; i < 6; i++ {
		if _, _, err := kCli.FetchBalances(ctx, VenueKraken, "mainnet", kCreds); err != nil {
			t.Fatalf("Kraken FetchBalances[%d]: %v", i, err)
		}
	}
	for i := 1; i < len(nonces); i++ {
		if nonces[i] <= nonces[i-1] {
			t.Fatalf("expected strictly monotonic Kraken nonces, got %v", nonces)
		}
	}

	// 2. Coinbase Advanced Trade v3 CDP ES256 JWT signing & signature verification.
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey(P256): %v", err)
	}
	der, err := x509.MarshalECPrivateKey(ecPriv)
	if err != nil {
		t.Fatalf("MarshalECPrivateKey: %v", err)
	}
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
	cdpKeyID := "organizations/org-123/apiKeys/key-456"

	var gotAuth string
	cbCli := NewClientWithHTTP(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/api/v3/brokerage/accounts" {
				gotAuth = r.Header.Get("Authorization")
				return jsonResp(200, `{"accounts":[{"currency":"USD","available_balance":{"value":"250"},"hold":{"value":"0"}}]}`), nil
			}
			return jsonResp(404, `{}`), nil
		}),
	})
	snap, _, err := cbCli.FetchBalances(ctx, VenueCoinbase, "mainnet", LiveCredentials{
		APIKey:    cdpKeyID,
		APISecret: pemStr,
	})
	if err != nil || snap.EquityUSD != 250 {
		t.Fatalf("Coinbase CDP FetchBalances: snap=%+v err=%v", snap, err)
	}
	if !strings.HasPrefix(gotAuth, "Bearer ") {
		t.Fatalf("expected Bearer JWT Authorization header, got %q", gotAuth)
	}
	parts := strings.Split(strings.TrimPrefix(gotAuth, "Bearer "), ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3-segment JWT, got %d", len(parts))
	}
	hdrJSON, _ := base64.RawURLEncoding.DecodeString(parts[0])
	claimsJSON, _ := base64.RawURLEncoding.DecodeString(parts[1])
	sigBytes, _ := base64.RawURLEncoding.DecodeString(parts[2])
	var hdr, claims map[string]any
	_ = json.Unmarshal(hdrJSON, &hdr)
	_ = json.Unmarshal(claimsJSON, &claims)
	if hdr["alg"] != "ES256" || hdr["kid"] != cdpKeyID {
		t.Fatalf("unexpected JWT header: %+v", hdr)
	}
	if claims["iss"] != "cdp" || claims["sub"] != cdpKeyID || claims["uri"] != "GET api.coinbase.com/api/v3/brokerage/accounts" {
		t.Fatalf("unexpected JWT claims: %+v", claims)
	}
	if len(sigBytes) != 64 {
		t.Fatalf("expected 64-byte IEEE P1363 ES256 sig, got %d", len(sigBytes))
	}
	rInt := new(big.Int).SetBytes(sigBytes[:32])
	sInt := new(big.Int).SetBytes(sigBytes[32:])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(&ecPriv.PublicKey, sum[:], rInt, sInt) {
		t.Fatal("Coinbase CDP ES256 JWT signature failed cryptographic verification")
	}

	// 3. Malformed CDP PEM MUST fail closed.
	if _, _, err := cbCli.FetchBalances(ctx, VenueCoinbase, "mainnet", LiveCredentials{
		APIKey:    cdpKeyID,
		APISecret: "not-a-valid-pem",
	}); err == nil || !strings.Contains(err.Error(), "PEM") {
		t.Fatalf("expected CDP PEM failure, got %v", err)
	}
}
