package custody

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestMEVBroadcastRoutingJitoAndHeliusSenderWithFallback(t *testing.T) {
	t.Parallel()
	var (
		mu         sync.Mutex
		seenURLs   []string
		failJito   bool
		failHelius bool
	)
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		seenURLs = append(seenURLs, r.URL.String())
		fj, fh := failJito, failHelius
		mu.Unlock()

		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)

		if strings.Contains(r.URL.String(), "block-engine.jito.wtf") && fj {
			return &http.Response{
				StatusCode: http.StatusBadGateway,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{"error":"jito congested"}`)),
			}, nil
		}
		if strings.Contains(r.URL.String(), "sender.helius-rpc.com") && fh {
			return &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{"error":"sender busy"}`)),
			}, nil
		}
		sig := "sig_primary"
		if strings.Contains(r.URL.String(), "block-engine.jito.wtf") {
			sig = "sig_jito_bundle"
		} else if strings.Contains(r.URL.String(), "sender.helius-rpc.com") {
			sig = "sig_helius_sender"
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"result":"` + sig + `"}`)),
		}, nil
	})

	// 1. Mainnet jito_turbo routes to Jito Block Engine.
	sig, err := sendSignedRPCTxWithMEV(t.Context(), rt, "https://mainnet.helius-rpc.com", "mainnet-beta", "jito_turbo", []byte{1, 2, 3})
	if err != nil || sig != "sig_jito_bundle" {
		t.Fatalf("expected sig_jito_bundle, got sig=%q err=%v", sig, err)
	}

	// 2. Mainnet helius_sender routes to Helius Sender.
	sig, err = sendSignedRPCTxWithMEV(t.Context(), rt, "https://mainnet.helius-rpc.com", "mainnet-beta", "helius_sender", []byte{1, 2, 3})
	if err != nil || sig != "sig_helius_sender" {
		t.Fatalf("expected sig_helius_sender, got sig=%q err=%v", sig, err)
	}

	// 3. Mainnet jito_turbo FAILS CLOSED if Jito rejects (NEVER falls back to public RPC).
	mu.Lock()
	seenURLs = nil
	failJito = true
	mu.Unlock()
	sig, err = sendSignedRPCTxWithMEV(t.Context(), rt, "https://mainnet.helius-rpc.com", "mainnet-beta", "jito_turbo", []byte{1, 2, 3})
	if err == nil || sig != "" || !strings.Contains(err.Error(), "refusing public RPC fallback") {
		t.Fatalf("expected fail-closed MEV rejection without public fallback, got sig=%q err=%v", sig, err)
	}
	mu.Lock()
	for _, u := range seenURLs {
		if strings.Contains(u, "mainnet.helius-rpc.com") {
			t.Fatalf("MEV failure must NEVER fall back to public RPC %s", u)
		}
	}
	mu.Unlock()

	// 4. Devnet NEVER calls mainnet Jito/Helius Sender endpoints.
	mu.Lock()
	seenURLs = nil
	mu.Unlock()
	sig, err = sendSignedRPCTxWithMEV(t.Context(), rt, "https://devnet.helius-rpc.com", "devnet", "jito_turbo", []byte{1, 2, 3})
	if err != nil || sig != "sig_primary" {
		t.Fatalf("expected devnet to stay on primary RPC, got sig=%q err=%v", sig, err)
	}
	mu.Lock()
	for _, u := range seenURLs {
		if strings.Contains(u, "jito.wtf") || strings.Contains(u, "sender.helius-rpc.com") {
			t.Fatalf("devnet must not hit mainnet MEV endpoint %s", u)
		}
	}
	mu.Unlock()
}

func TestBurnAndCloseTokenAccountOwnerOnly(t *testing.T) {
	t.Parallel()
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	w, err := svc.CreateNativeWallet(t.Context(), "Incinerator Desk", RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}

	// Bot/auto must be denied from burning tokens.
	if _, err := svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   "solana.burnAndCloseTokenAccount",
		IsBotOrAuto: true,
		BatchBurnCloseAccounts: []BatchBurnCloseInput{
			{Mint: onchain.USDC, AmountRaw: 1, Decimals: 6, TokenProgram: "spl-token"},
		},
	}); err == nil {
		t.Fatal("expected bot/auto burnAndCloseTokenAccount to be denied")
	}

	// Default policy without burnAndCloseTokenAccount / splTransferChecked MUST deny burnAndCloseTokenAccount.
	if _, err := svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:  w.ID,
		Operation: "solana.burnAndCloseTokenAccount",
		BatchBurnCloseAccounts: []BatchBurnCloseInput{
			{Mint: "XsbEhLAtcf6HdfpFZ5xEMdqW8nfAvcsP5bdudRLJzJp", AmountRaw: 5, Decimals: 8, TokenProgram: "token-2022"},
		},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected burnAndCloseTokenAccount denied when absent from policy, got %v", err)
	}

	// Enable burnAndCloseTokenAccount + Token/ComputeBudget on policy.
	pol := w.Policy
	pol.Operations = append(pol.Operations, "solana.burnAndCloseTokenAccount")
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaToken2022, SolanaATAProgram}
	w, err = svc.UpdatePolicy(t.Context(), w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	// Protected high-value mints (e.g. USDC) and values above MaxBurnDustUSD MUST ALWAYS be denied.
	if _, err := svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:     w.ID,
		Operation:    "solana.burnAndCloseTokenAccount",
		EstimatedUSD: 0.01,
		BatchBurnCloseAccounts: []BatchBurnCloseInput{
			{Mint: onchain.USDC, AmountRaw: 12, Decimals: 6, TokenProgram: "spl-token"},
		},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected protected mint USDC burn to fail with ErrPolicyDenied, got %v", err)
	}
	if _, err := svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:     w.ID,
		Operation:    "solana.burnAndCloseTokenAccount",
		EstimatedUSD: MaxBurnDustUSD + 0.50,
		BatchBurnCloseAccounts: []BatchBurnCloseInput{
			{Mint: "XsbEhLAtcf6HdfpFZ5xEMdqW8nfAvcsP5bdudRLJzJp", AmountRaw: 5, Decimals: 8, TokenProgram: "token-2022"},
		},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected burn exceeding MaxBurnDustUSD to fail with ErrPolicyDenied, got %v", err)
	}

	// Owner burn+close on unprotected spam dust mints within MaxBurnDustUSD succeeds with 0 net SOL debit & populates LedgerEntry metadata.
	spamMint2Pub, _, _ := ed25519.GenerateKey(rand.Reader)
	rev, err := svc.PrepareReview(t.Context(), PrepareReviewRequest{
		WalletID:     w.ID,
		Operation:    "solana.burnAndCloseTokenAccount",
		EstimatedUSD: 0.15,
		BatchBurnCloseAccounts: []BatchBurnCloseInput{
			{Mint: Base58Encode(spamMint2Pub), AmountRaw: 12, Decimals: 6, TokenProgram: "spl-token"},
			{Mint: "XsbEhLAtcf6HdfpFZ5xEMdqW8nfAvcsP5bdudRLJzJp", AmountRaw: 5, Decimals: 8, TokenProgram: "token-2022"},
		},
	})
	if err != nil || !rev.SimulationOK {
		t.Fatalf("owner burnAndCloseTokenAccount prepare failed: rev=%+v err=%v", rev, err)
	}
	led, err := svc.ExecuteNativeReview(t.Context(), w.ID, rev.ID, "owner")
	if err != nil {
		t.Fatalf("owner burnAndCloseTokenAccount execute failed: %v", err)
	}
	if led.FeeLamports == 0 || led.AmountHuman == "" {
		t.Fatalf("expected LedgerEntry to record FeeLamports and AmountHuman, got %+v", led)
	}
}
