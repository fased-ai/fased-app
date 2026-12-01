package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// RemoteHealthView mirrors https://api.fased.ai/v1/health.
type RemoteHealthView struct {
	Service             string   `json:"service"`
	Status              string   `json:"status"`
	Env                 string   `json:"env"`
	Issuer              string   `json:"issuer"`
	RPCEndpoint         string   `json:"rpcEndpoint"`
	IssuerPubKeyHex     string   `json:"issuerPubKeyHex"`
	IssuerSigningReady  bool     `json:"issuerSigningReady"`
	StripeReady         bool     `json:"stripeReady"`
	CryptoTreasuryReady bool     `json:"cryptoTreasuryReady"`
	EdgeColo            string   `json:"edgeColo"`
	Regions             []string `json:"regions"`
}

// PricingTierView mirrors one tier entry returned by https://api.fased.ai/v1/pricing.
type PricingTierView struct {
	Tier                     string  `json:"tier"`
	Name                     string  `json:"name"`
	MonthlyUSD               float64 `json:"monthlyUsd"`
	MonthlyFCODUSDEquivalent float64 `json:"monthlyFcodUsdEquivalent"`
	SolanaSwapFeeBps         uint16  `json:"solanaSwapFeeBps"`
	HyperliquidFeeTenthsBps  uint32  `json:"hyperliquidFeeTenthsBps"`
	WENMiningFeeBps          uint16  `json:"wenMiningFeeBps"`
	APICallsPerMonth         int64   `json:"apiCallsPerMonth"`
	CloudRunnerSlots         int     `json:"cloudRunnerSlots"`
}

// PricingCatalogView mirrors https://api.fased.ai/v1/pricing.
type PricingCatalogView struct {
	Issuer                   string            `json:"issuer"`
	Currency                 string            `json:"currency"`
	FCODDiscountPct          float64           `json:"fcodDiscountPct"`
	StripeLiveConfigured     bool              `json:"stripeLiveConfigured"`
	CryptoTreasuryConfigured bool              `json:"cryptoTreasuryConfigured"`
	PaymentRails             []string          `json:"paymentRails"`
	Tiers                    []PricingTierView `json:"tiers"`
}

// RemoteStatusBundle aggregates live health, pricing, and runner status from api.fased.ai.
type RemoteStatusBundle struct {
	Reachable bool                `json:"reachable"`
	Endpoint  string              `json:"endpoint"`
	Health    *RemoteHealthView   `json:"health,omitempty"`
	Pricing   *PricingCatalogView `json:"pricing,omitempty"`
	Runner    *RunnerRemoteStatus `json:"runner,omitempty"`
	Error     string              `json:"error,omitempty"`
}

// WalletClaimPayload is sent to POST https://api.fased.ai/v1/billing/wallet/claim.
type WalletClaimPayload struct {
	WalletPubkey string `json:"walletPubkey"`
	Tier         string `json:"tier"`
	Nonce        string `json:"nonce"`
	IssuedAt     int64  `json:"issuedAt"`
	SignatureHex string `json:"signatureHex"`
	Cluster      string `json:"cluster,omitempty"`
}

// WalletClaimResponse mirrors POST https://api.fased.ai/v1/billing/wallet/claim responses.
type WalletClaimResponse struct {
	Verified       bool               `json:"verified"`
	WalletVerified bool               `json:"walletVerified,omitempty"`
	WalletPubkey   string             `json:"walletPubkey,omitempty"`
	Tier           string             `json:"tier,omitempty"`
	Entitlement    *EntitlementClaims `json:"entitlement,omitempty"`
	Error          string             `json:"error,omitempty"`
	Message        string             `json:"message,omitempty"`
}

// CryptoClaimPayload is sent to POST https://api.fased.ai/v1/billing/crypto/verify.
type CryptoClaimPayload struct {
	Rail          string `json:"rail"`
	Tier          string `json:"tier"`
	Subject       string `json:"subject,omitempty"`
	TxSignature   string `json:"txSignature,omitempty"`
	WalletAddress string `json:"walletAddress,omitempty"`
	Cluster       string `json:"cluster,omitempty"`
}

// StripeCheckoutPayload is sent to POST https://api.fased.ai/v1/billing/stripe/checkout.
type StripeCheckoutPayload struct {
	Subject    string `json:"subject"`
	Tier       string `json:"tier"`
	SuccessURL string `json:"successUrl,omitempty"`
	CancelURL  string `json:"cancelUrl,omitempty"`
}

// FetchRemoteHealth checks GET <apiBaseURL>/v1/health.
func FetchRemoteHealth(ctx context.Context, client *http.Client, apiBaseURL string) (RemoteHealthView, error) {
	c := defaultCloudHTTPClient(client)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(apiBaseURL, "/")+"/v1/health", nil)
	if err != nil {
		return RemoteHealthView{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "fased-app/cloud-client")
	resp, err := c.Do(req)
	if err != nil {
		return RemoteHealthView{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return RemoteHealthView{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return RemoteHealthView{}, fmt.Errorf("cloud health HTTP %d", resp.StatusCode)
	}
	var out RemoteHealthView
	if err := json.Unmarshal(raw, &out); err != nil {
		return RemoteHealthView{}, err
	}
	return out, nil
}

// FetchRemotePricing fetches GET <apiBaseURL>/v1/pricing.
func FetchRemotePricing(ctx context.Context, client *http.Client, apiBaseURL string) (PricingCatalogView, error) {
	c := defaultCloudHTTPClient(client)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(apiBaseURL, "/")+"/v1/pricing", nil)
	if err != nil {
		return PricingCatalogView{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "fased-app/cloud-client")
	resp, err := c.Do(req)
	if err != nil {
		return PricingCatalogView{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return PricingCatalogView{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return PricingCatalogView{}, fmt.Errorf("cloud pricing HTTP %d", resp.StatusCode)
	}
	var out PricingCatalogView
	if err := json.Unmarshal(raw, &out); err != nil {
		return PricingCatalogView{}, err
	}
	return out, nil
}

// SubmitWalletClaim submits a domain-separated Ed25519 wallet ownership proof to api.fased.ai.
func SubmitWalletClaim(ctx context.Context, client *http.Client, apiBaseURL string, payload WalletClaimPayload) (WalletClaimResponse, int, error) {
	c := defaultCloudHTTPClient(client)
	body, err := json.Marshal(payload)
	if err != nil {
		return WalletClaimResponse{}, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(apiBaseURL, "/")+"/v1/billing/wallet/claim", bytes.NewReader(body))
	if err != nil {
		return WalletClaimResponse{}, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "fased-app/cloud-client")
	resp, err := c.Do(req)
	if err != nil {
		return WalletClaimResponse{}, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return WalletClaimResponse{}, resp.StatusCode, err
	}
	var out WalletClaimResponse
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode >= 400 {
		msg := strings.TrimSpace(out.Message)
		if msg == "" {
			msg = strings.TrimSpace(out.Error)
		}
		if msg == "" {
			msg = fmt.Sprintf("wallet claim HTTP %d", resp.StatusCode)
		}
		return out, resp.StatusCode, fmt.Errorf("%s", msg)
	}
	return out, resp.StatusCode, nil
}

// RequestStripeCheckout creates a Stripe checkout session via api.fased.ai.
func RequestStripeCheckout(ctx context.Context, client *http.Client, apiBaseURL string, payload StripeCheckoutPayload) (map[string]any, int, error) {
	c := defaultCloudHTTPClient(client)
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(apiBaseURL, "/")+"/v1/billing/stripe/checkout", bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "fased-app/cloud-client")
	resp, err := c.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode >= 400 {
		msg, _ := out["message"].(string)
		if msg == "" {
			msg, _ = out["error"].(string)
		}
		if msg == "" {
			msg = fmt.Sprintf("stripe checkout HTTP %d", resp.StatusCode)
		}
		return out, resp.StatusCode, fmt.Errorf("%s", msg)
	}
	return out, resp.StatusCode, nil
}

// VerifyCryptoPayment submits an on-chain USDC/FCOD settlement tx signature to api.fased.ai.
func VerifyCryptoPayment(ctx context.Context, client *http.Client, apiBaseURL string, payload CryptoClaimPayload) (WalletClaimResponse, int, error) {
	c := defaultCloudHTTPClient(client)
	body, err := json.Marshal(payload)
	if err != nil {
		return WalletClaimResponse{}, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(apiBaseURL, "/")+"/v1/billing/crypto/verify", bytes.NewReader(body))
	if err != nil {
		return WalletClaimResponse{}, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "fased-app/cloud-client")
	resp, err := c.Do(req)
	if err != nil {
		return WalletClaimResponse{}, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return WalletClaimResponse{}, resp.StatusCode, err
	}
	var out WalletClaimResponse
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode >= 400 {
		msg := strings.TrimSpace(out.Message)
		if msg == "" {
			msg = strings.TrimSpace(out.Error)
		}
		if msg == "" {
			msg = fmt.Sprintf("crypto payment verification HTTP %d", resp.StatusCode)
		}
		return out, resp.StatusCode, fmt.Errorf("%s", msg)
	}
	return out, resp.StatusCode, nil
}
