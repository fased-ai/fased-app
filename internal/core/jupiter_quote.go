package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/soltokens"
)

const (
	jupiterAPIV2BuildURL = "https://api.jup.ag/swap/v2/build"
	jupiterLiteQuoteURL  = "https://lite-api.jup.ag/swap/v1/quote"
	jupiterLiteSwapURL   = "https://lite-api.jup.ag/swap/v1/swap-instructions"
	jupiterAPIQuoteURL   = "https://api.jup.ag/swap/v1/quote"
	jupiterAPISwapURL    = "https://api.jup.ag/swap/v1/swap-instructions"
	maxJupiterRespBytes  = 512 * 1024
	maxSwapALTs          = 12
	defaultSwapComputeCU = uint32(300_000)
)

type solanaKnownToken struct {
	Mint     string
	Symbol   string
	Decimals uint8
}

var solanaKnownTokens = []solanaKnownToken{
	{Mint: onchain.SOL, Symbol: "SOL", Decimals: 9},
	{Mint: "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v", Symbol: "USDC", Decimals: 6},
	{Mint: "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB", Symbol: "USDT", Decimals: 6},
	{Mint: "JUPyiwrYJFskUPiHa7hkeR8VUtAeFoSYbKedZNsDvCN", Symbol: "JUP", Decimals: 6},
	{Mint: "3NZ9JMVBmGAqocybic2c7LQCJScmgsAZ6vQqTDzcqmJh", Symbol: "WBTC", Decimals: 8},
	{Mint: "7vfCXTUXx5WJV5JADk17DUJ4ksgau7utNKj4b963voxs", Symbol: "WETH", Decimals: 8},
	{Mint: "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263", Symbol: "BONK", Decimals: 5},
	{Mint: "J1toso1uCk3RLmjorhTtrVwY9HJ7X8V9yYac6Y7kGCPn", Symbol: "JitoSOL", Decimals: 9},
	{Mint: "mSoLzYCxHdYgdzU16g5QSh3i5K3z3KZK7ytfqcJm7So", Symbol: "mSOL", Decimals: 9},
}

func lookupKnownSolanaToken(mint string) (solanaKnownToken, bool) {
	m := strings.TrimSpace(mint)
	for _, tok := range solanaKnownTokens {
		if tok.Mint == m {
			return tok, true
		}
	}
	return solanaKnownToken{}, false
}

// JupiterSwapQuoteRequest requests a live Jupiter route quote and optionally prepares
// a signer-verified custody WalletReview (operation: jupiter.swap).
type JupiterSwapQuoteRequest struct {
	WalletID               string `json:"walletId,omitempty"`
	InputMint              string `json:"inputMint"`
	OutputMint             string `json:"outputMint"`
	AmountHuman            string `json:"amountHuman,omitempty"`
	AmountRaw              uint64 `json:"amountRaw,string,omitempty"`
	InputDecimals          uint8  `json:"inputDecimals,omitempty"`
	OutputDecimals         uint8  `json:"outputDecimals,omitempty"`
	SlippageBps            uint32 `json:"slippageBps,omitempty"`
	DynamicSlippage        bool   `json:"dynamicSlippage,omitempty"`
	FeeTier                string `json:"feeTier,omitempty"`
	MevProtectMode         string `json:"mevProtectMode,omitempty"` // standard | jito_turbo | helius_sender
	MevTipLamports         uint64 `json:"mevTipLamports,omitempty"`
	MaxPriorityFeeLamports uint64 `json:"maxPriorityFeeLamports,string,omitempty"`
	FastSwap               bool   `json:"fastSwap,omitempty"`
	PrepareReview          bool   `json:"prepareReview,omitempty"`
	IsBotOrAuto            bool   `json:"-"`
	AgentID                string `json:"-"`
	SkillGrantID           string `json:"-"`
	Venue                  string `json:"-"`
}

// JupiterSwapQuoteResponse returns a bounded route preview, rich token metadata, Shield
// safety signals, canonical onchain.Quote, and (when prepareReview=true) the WalletReview.
type JupiterSwapQuoteResponse struct {
	WalletID              string                `json:"walletId"`
	WalletHandle          string                `json:"walletHandle"`
	Cluster               string                `json:"cluster"`
	SwapEngine            string                `json:"swapEngine,omitempty"` // jupiter-v2 | jupiter-v1 | fixture
	InputMint             string                `json:"inputMint"`
	OutputMint            string                `json:"outputMint"`
	InputSymbol           string                `json:"inputSymbol"`
	OutputSymbol          string                `json:"outputSymbol"`
	InputName             string                `json:"inputName,omitempty"`
	OutputName            string                `json:"outputName,omitempty"`
	InputLogoURI          string                `json:"inputLogoUri,omitempty"`
	OutputLogoURI         string                `json:"outputLogoUri,omitempty"`
	InputTokenProgram     string                `json:"inputTokenProgram,omitempty"`
	OutputTokenProgram    string                `json:"outputTokenProgram,omitempty"`
	InputDecimals         uint8                 `json:"inputDecimals"`
	OutputDecimals        uint8                 `json:"outputDecimals"`
	InputPriceUSD         float64               `json:"inputPriceUsd,omitempty"`
	OutputPriceUSD        float64               `json:"outputPriceUsd,omitempty"`
	InputValueUSD         float64               `json:"inputValueUsd,omitempty"`
	OutputValueUSD        float64               `json:"outputValueUsd,omitempty"`
	OutputVerified        *bool                 `json:"outputVerified,omitempty"`
	OutputFreezeAuthority bool                  `json:"outputFreezeAuthority,omitempty"`
	OutputOrganicScore    *float64              `json:"outputOrganicScore,omitempty"`
	OutputIsSus           bool                  `json:"outputIsSus,omitempty"`
	AmountRaw             string                `json:"amountRaw"`
	AmountHuman           string                `json:"amountHuman"`
	OutAmountRaw          string                `json:"outAmountRaw"`
	OutAmountHuman        string                `json:"outAmountHuman"`
	MinOutAmountRaw       string                `json:"minOutAmountRaw"`
	MinOutAmountHuman     string                `json:"minOutAmountHuman"`
	PriceImpactPct        string                `json:"priceImpactPct"`
	SlippageBps           uint32                `json:"slippageBps"`
	PlatformFeeBps        uint16                `json:"platformFeeBps,omitempty"`
	PlatformFeeHuman      string                `json:"platformFeeHuman,omitempty"`
	PlatformFeeSymbol     string                `json:"platformFeeSymbol,omitempty"`
	PlatformFeeUSD        float64               `json:"platformFeeUsd,omitempty"`
	FeeTier               string                `json:"feeTier,omitempty"`
	MevProtectMode        string                `json:"mevProtectMode,omitempty"`
	RouteHops             []string              `json:"routeHops"`
	JupiterQuote          *onchain.Quote        `json:"jupiterQuote,omitempty"`
	Review                *custody.WalletReview `json:"review,omitempty"`
}

type jupRawQuoteResp struct {
	InputMint            string `json:"inputMint"`
	InAmount             string `json:"inAmount"`
	OutputMint           string `json:"outputMint"`
	OutAmount            string `json:"outAmount"`
	OtherAmountThreshold string `json:"otherAmountThreshold"`
	SlippageBps          uint32 `json:"slippageBps"`
	PriceImpactPct       string `json:"priceImpactPct"`
	RoutePlan            []struct {
		SwapInfo struct {
			Label string `json:"label"`
		} `json:"swapInfo"`
	} `json:"routePlan"`
}

type jupSwapInstructionsResp struct {
	ComputeBudgetInstructions   []onchain.Instruction `json:"computeBudgetInstructions"`
	SetupInstructions           []onchain.Instruction `json:"setupInstructions"`
	SwapInstruction             onchain.Instruction   `json:"swapInstruction"`
	CleanupInstruction          *onchain.Instruction  `json:"cleanupInstruction"`
	AddressLookupTableAddresses []string              `json:"addressLookupTableAddresses"`
}

type jupV2BuildResp struct {
	InputMint                   string                `json:"inputMint"`
	OutputMint                  string                `json:"outputMint"`
	InAmount                    string                `json:"inAmount"`
	OutAmount                   string                `json:"outAmount"`
	OtherAmountThreshold        string                `json:"otherAmountThreshold"`
	SlippageBps                 uint32                `json:"slippageBps"`
	PriceImpactPct              string                `json:"priceImpactPct"`
	Router                      string                `json:"router"`
	ComputeBudgetInstructions   []onchain.Instruction `json:"computeBudgetInstructions"`
	SetupInstructions           []onchain.Instruction `json:"setupInstructions"`
	SwapInstruction             onchain.Instruction   `json:"swapInstruction"`
	CleanupInstruction          *onchain.Instruction  `json:"cleanupInstruction"`
	AddressLookupTableAddresses []string              `json:"addressLookupTableAddresses"`
	RoutePlan                   []struct {
		SwapInfo struct {
			Label string `json:"label"`
		} `json:"swapInfo"`
	} `json:"routePlan"`
}

// JupiterConfigResponse reports non-secret Jupiter routing API key status.
type JupiterConfigResponse struct {
	HasAPIKey    bool   `json:"hasApiKey"`
	Source       string `json:"source"` // user | plugin | none
	MaskedAPIKey string `json:"maskedApiKey,omitempty"`
	UpdatedAt    int64  `json:"updatedAt,omitempty"`
}

type jupiterConfigDoc struct {
	Version      int                 `json:"version"`
	SealedAPIKey *sealedPluginSecret `json:"sealedApiKey,omitempty"`
	UpdatedAt    int64               `json:"updatedAt,omitempty"`
}

func (s *Store) jupiterConfigPath() string {
	return filepath.Join(s.dir, "jupiter-config.json")
}

func (s *Store) loadJupiterConfigDoc() (jupiterConfigDoc, error) {
	if s == nil || strings.TrimSpace(s.dir) == "" {
		return jupiterConfigDoc{Version: 1}, nil
	}
	raw, err := readPrivateFile(s.jupiterConfigPath())
	if errors.Is(err, os.ErrNotExist) {
		return jupiterConfigDoc{Version: 1}, nil
	}
	if err != nil {
		return jupiterConfigDoc{Version: 1}, err
	}
	var doc jupiterConfigDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return jupiterConfigDoc{Version: 1}, nil
	}
	if doc.Version <= 0 {
		doc.Version = 1
	}
	return doc, nil
}

func (s *Store) resolveJupiterAPIKey() (apiKey, source, masked string, updatedAt int64) {
	if s == nil {
		return "", "none", "", 0
	}
	if doc, err := s.loadJupiterConfigDoc(); err == nil && doc.SealedAPIKey != nil && len(doc.SealedAPIKey.Ciphertext) > 0 {
		if plain, uErr := s.unsealPluginValue("jupiter", "apiKey", doc.SealedAPIKey); uErr == nil && strings.TrimSpace(plain) != "" {
			m := doc.SealedAPIKey.Masked
			if m == "" {
				m = maskPluginSecret(plain)
			}
			return strings.TrimSpace(plain), "user", m, doc.UpdatedAt
		}
	}
	s.pluginsMu.Lock()
	doc, err := s.loadDataPluginsLocked()
	s.pluginsMu.Unlock()
	if err == nil && doc != nil {
		for _, p := range doc.Plugins {
			if p.ID == "solana" && p.SealedAPIKey != nil {
				if k, kErr := s.unsealPluginValue(p.ID, "apiKey", p.SealedAPIKey); kErr == nil && strings.TrimSpace(k) != "" {
					m := p.SealedAPIKey.Masked
					if m == "" {
						m = maskPluginSecret(k)
					}
					return strings.TrimSpace(k), "plugin", m, 0
				}
			}
		}
	}
	return "", "none", "", 0
}

// GetJupiterConfig returns non-secret metadata for the configured Jupiter Swap API key.
func (s *Store) GetJupiterConfig() JupiterConfigResponse {
	key, src, masked, updatedAt := s.resolveJupiterAPIKey()
	return JupiterConfigResponse{
		HasAPIKey:    key != "",
		Source:       src,
		MaskedAPIKey: masked,
		UpdatedAt:    updatedAt,
	}
}

// SaveJupiterConfig stores or clears the user's sealed Jupiter API key on disk (0o600).
func (s *Store) SaveJupiterConfig(apiKey string) (JupiterConfigResponse, error) {
	if s == nil || strings.TrimSpace(s.dir) == "" {
		return JupiterConfigResponse{}, errors.New("workspace store unavailable")
	}
	trimmed := strings.TrimSpace(apiKey)
	if trimmed == "" {
		_ = os.Remove(s.jupiterConfigPath())
		return s.GetJupiterConfig(), nil
	}
	sealed, err := s.sealPluginValue("jupiter", "apiKey", trimmed)
	if err != nil {
		return JupiterConfigResponse{}, err
	}
	doc := jupiterConfigDoc{
		Version:      1,
		SealedAPIKey: sealed,
		UpdatedAt:    time.Now().UnixMilli(),
	}
	if err := WritePrivateJSON(s.jupiterConfigPath(), doc); err != nil {
		return JupiterConfigResponse{}, err
	}
	return s.GetJupiterConfig(), nil
}

func (s *Store) jupiterAPIKey() string {
	key, _, _, _ := s.resolveJupiterAPIKey()
	return key
}

func (s *Store) jupiterHTTPClient() *http.Client {
	var rt http.RoundTripper
	if s != nil && s.marketDataTransport != nil {
		rt = s.marketDataTransport
	}
	if rt == nil {
		rt = getSharedSafeTransport(false)
	}
	return &http.Client{
		Transport: rt,
		Timeout:   12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("jupiter redirects denied")
		},
	}
}

func extractComputeUnitLimit(groups ...[]onchain.Instruction) uint32 {
	for _, g := range groups {
		for _, ix := range g {
			if strings.TrimSpace(ix.ProgramID) != onchain.Compute {
				continue
			}
			raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(ix.Data))
			if err != nil || len(raw) != 5 || raw[0] != 2 {
				continue
			}
			cu := binary.LittleEndian.Uint32(raw[1:5])
			if cu == 0 {
				continue
			}
			if cu < 50_000 {
				return 50_000
			}
			if cu > 1_400_000 {
				return 1_400_000
			}
			return cu
		}
	}
	return defaultSwapComputeCU
}

func buildFixtureJupiterSwapInstruction(ownerPubkey, inMint, outMint, inProg, outProg string, inAmt, outAmt uint64, slippageBps uint16, feeSched onchain.SolanaFeeSchedule) (onchain.Instruction, error) {
	srcATA, err := onchain.TokenAccountForProgram(ownerPubkey, inMint, inProg)
	if err != nil {
		return onchain.Instruction{}, err
	}
	dstATA, err := onchain.TokenAccountForProgram(ownerPubkey, outMint, outProg)
	if err != nil {
		return onchain.Instruction{}, err
	}
	feeAcct := onchain.Jupiter
	if feeSched.FeeBps > 0 && strings.TrimSpace(feeSched.FeeAccount) != "" {
		feeAcct = feeSched.FeeAccount
	}
	data := make([]byte, 39)
	copy(data[:8], []byte{187, 100, 250, 204, 49, 196, 175, 20}) // routeV2
	binary.LittleEndian.PutUint64(data[8:16], inAmt)
	binary.LittleEndian.PutUint64(data[16:24], outAmt)
	binary.LittleEndian.PutUint16(data[24:26], slippageBps)
	binary.LittleEndian.PutUint16(data[26:28], feeSched.FeeBps)
	binary.LittleEndian.PutUint16(data[28:30], 0)
	binary.LittleEndian.PutUint32(data[30:34], 1)
	return onchain.Instruction{
		ProgramID: onchain.Jupiter,
		Accounts: []onchain.Meta{
			{Pubkey: ownerPubkey, IsSigner: true, IsWritable: true},
			{Pubkey: srcATA, IsWritable: true},
			{Pubkey: dstATA, IsWritable: true},
			{Pubkey: inMint},
			{Pubkey: outMint},
			{Pubkey: inProg},
			{Pubkey: outProg},
			{Pubkey: feeAcct, IsWritable: true},
			{Pubkey: onchain.EventAuthority},
			{Pubkey: onchain.Jupiter},
		},
		Data: base64.StdEncoding.EncodeToString(data),
	}, nil
}

func resolveTokenMeta(mint string, w custody.WalletPublic, overrideDec uint8, metaMap map[string]soltokens.TokenMeta) (string, uint8, soltokens.TokenMeta, bool) {
	var tm soltokens.TokenMeta
	knownDec := overrideDec > 0
	if m, ok := metaMap[mint]; ok {
		tm = m
	}
	sym := strings.TrimSpace(tm.Symbol)
	dec := overrideDec
	if !knownDec && tm.Mint != "" {
		dec = tm.Decimals
		knownDec = true
	} else if dec == 0 && tm.Decimals > 0 {
		dec = tm.Decimals
		knownDec = true
	}
	if known, ok := lookupKnownSolanaToken(mint); ok {
		if sym == "" {
			sym = known.Symbol
		}
		if !knownDec {
			dec = known.Decimals
			knownDec = true
		}
	}
	for _, tc := range w.Policy.TokenCaps {
		if strings.TrimSpace(tc.Mint) == mint {
			if sym == "" && strings.TrimSpace(tc.Symbol) != "" {
				sym = strings.TrimSpace(tc.Symbol)
			}
			if !knownDec && tc.Decimals > 0 {
				dec = tc.Decimals
				knownDec = true
			}
		}
	}
	if sym == "" {
		if len(mint) >= 6 {
			sym = mint[:6]
		} else {
			sym = "SPL"
		}
	}
	if dec == 0 && !knownDec {
		dec = 6
	}
	return sym, dec, tm, knownDec
}

func resolveALTsViaCustody(ctx context.Context, svc custody.Backend, walletID string, altAddrs []string) ([]onchain.AddressLookupTable, error) {
	clean := make([]string, 0, len(altAddrs))
	seen := make(map[string]bool, len(altAddrs))
	for _, raw := range altAddrs {
		a := strings.TrimSpace(raw)
		if a == "" || seen[a] {
			continue
		}
		seen[a] = true
		clean = append(clean, a)
		if len(clean) > maxSwapALTs {
			return nil, fmt.Errorf("swap requires %d address lookup tables (max %d)", len(altAddrs), maxSwapALTs)
		}
	}
	if len(clean) == 0 {
		return nil, nil
	}
	acctRes, err := svc.ReadWalletAccountsRPC(ctx, walletID, clean)
	if err != nil {
		return nil, fmt.Errorf("resolve address lookup tables: %w", err)
	}
	out := make([]onchain.AddressLookupTable, 0, len(clean))
	for i, addr := range clean {
		if i >= len(acctRes.Accounts) || len(acctRes.Accounts[i]) == 0 {
			return nil, fmt.Errorf("address lookup table %s missing on-chain", addr)
		}
		if i < len(acctRes.Owners) && acctRes.Owners[i] != "" && acctRes.Owners[i] != onchain.AddressLookupTableProgram {
			return nil, fmt.Errorf("address lookup table %s has invalid owner %s", addr, acctRes.Owners[i])
		}
		decoded, dErr := custody.DecodeAddressLookupTableData(acctRes.Accounts[i])
		if dErr != nil {
			return nil, fmt.Errorf("decode address lookup table %s: %w", addr, dErr)
		}
		out = append(out, onchain.AddressLookupTable{
			AccountKey: addr,
			Addresses:  decoded,
		})
	}
	return out, nil
}

func (s *Store) tryJupiterV2Build(
	ctx context.Context,
	client *http.Client,
	apiKey, ownerPubkey, inMint, outMint, inAmtStr string,
	slippage uint32,
	wrapSOL bool,
	dynamicSlippage bool,
	prioFeeLamports uint64,
	feeSched onchain.SolanaFeeSchedule,
) (*jupV2BuildResp, bool, error) {
	if apiKey == "" {
		return nil, false, nil
	}
	params := url.Values{
		"inputMint":          {inMint},
		"outputMint":         {outMint},
		"amount":             {inAmtStr},
		"taker":              {ownerPubkey},
		"slippageBps":        {strconv.Itoa(int(slippage))},
		"wrapAndUnwrapSol":   {strconv.FormatBool(wrapSOL)},
		"maxAccounts":        {"32"},
		"transactionVersion": {"0"},
	}
	if dynamicSlippage {
		params.Set("dynamicSlippage", "true")
	}
	if prioFeeLamports > 0 {
		params.Set("prioritizationFeeLamports", strconv.FormatUint(prioFeeLamports, 10))
	}
	if feeSched.Enabled && feeSched.FeeBps > 0 && feeSched.FeeAccount != "" {
		params.Set("platformFeeBps", strconv.Itoa(int(feeSched.FeeBps)))
		params.Set("feeAccount", feeSched.FeeAccount)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jupiterAPIV2BuildURL+"?"+params.Encode(), nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-api-key", apiKey)
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, err
	}
	raw, rErr := io.ReadAll(io.LimitReader(resp.Body, maxJupiterRespBytes+1))
	_ = resp.Body.Close()
	if rErr != nil || len(raw) > maxJupiterRespBytes {
		return nil, false, errors.New("jupiter v2 build read error")
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound {
		return nil, false, nil // clean fallback to v1
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("jupiter v2 build failed (HTTP %d)", resp.StatusCode)
	}
	var parsed jupV2BuildResp
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.SwapInstruction.ProgramID == "" {
		return nil, false, nil // fallback cleanly if response shape differs
	}
	if parsed.InputMint != inMint || parsed.OutputMint != outMint || parsed.InAmount != inAmtStr {
		return nil, false, errors.New("jupiter v2 build response mint/amount mismatch")
	}
	return &parsed, true, nil
}

type cachedFeeATAEntry struct {
	verified    bool
	mintProgram string
	expiresAt   time.Time
}

var (
	solanaFeeATACacheMu sync.Mutex
	solanaFeeATACache   = map[string]cachedFeeATAEntry{}
)

// verifySolanaTreasuryFeeATA performs a single batched getMultipleAccounts RPC check verifying
// both the mint's on-chain owner program (SPL Token vs Token-2022) and that the derived treasury
// ATA exists, matches (mint, treasury), is owned by that same token program, and is initialized.
func verifySolanaTreasuryFeeATA(ctx context.Context, svc custody.Backend, walletID, cluster, treasury, feeMint string, now time.Time) (mintProg string, ok bool) {
	if svc == nil || strings.TrimSpace(walletID) == "" || strings.TrimSpace(treasury) == "" || strings.TrimSpace(feeMint) == "" {
		return "", false
	}
	cacheKey := strings.ToLower(strings.TrimSpace(cluster)) + "|" + strings.TrimSpace(treasury) + "|" + strings.TrimSpace(feeMint)
	solanaFeeATACacheMu.Lock()
	if ent, found := solanaFeeATACache[cacheKey]; found && now.Before(ent.expiresAt) {
		solanaFeeATACacheMu.Unlock()
		return ent.mintProgram, ent.verified
	}
	solanaFeeATACacheMu.Unlock()

	cacheNegative := func() (string, bool) {
		solanaFeeATACacheMu.Lock()
		solanaFeeATACache[cacheKey] = cachedFeeATAEntry{verified: false, expiresAt: now.Add(30 * time.Second)}
		solanaFeeATACacheMu.Unlock()
		return "", false
	}

	mintPub, err := onchain.Key(feeMint)
	if err != nil {
		return cacheNegative()
	}
	treasuryPub, err := onchain.Key(treasury)
	if err != nil {
		return cacheNegative()
	}
	splATA, err := onchain.TokenAccountForProgram(treasury, feeMint, onchain.Token)
	if err != nil {
		return cacheNegative()
	}
	t22ATA, err := onchain.TokenAccountForProgram(treasury, feeMint, onchain.Token2022)
	if err != nil {
		return cacheNegative()
	}

	rpcCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	res, err := svc.ReadWalletAccountsRPC(rpcCtx, walletID, []string{feeMint, splATA, t22ATA})
	if err != nil || len(res.Accounts) != 3 || len(res.Owners) != 3 {
		return cacheNegative()
	}
	mintOwner := strings.TrimSpace(res.Owners[0])
	if len(res.Accounts[0]) < 82 || !onchain.IsTokenProgram(mintOwner) {
		return cacheNegative()
	}
	ataIdx := 1
	if mintOwner == onchain.Token2022 {
		ataIdx = 2
	}
	ataData := res.Accounts[ataIdx]
	ataOwner := strings.TrimSpace(res.Owners[ataIdx])
	// SPL Token & Token-2022 base account layout: [0..32]=mint, [32..64]=owner, [108]=state (1=Initialized).
	if len(ataData) < 165 || ataOwner != mintOwner ||
		!bytes.Equal(ataData[0:32], mintPub[:]) ||
		!bytes.Equal(ataData[32:64], treasuryPub[:]) ||
		ataData[108] != 1 {
		return cacheNegative()
	}

	solanaFeeATACacheMu.Lock()
	solanaFeeATACache[cacheKey] = cachedFeeATAEntry{
		verified:    true,
		mintProgram: mintOwner,
		expiresAt:   now.Add(5 * time.Minute),
	}
	solanaFeeATACacheMu.Unlock()
	return mintOwner, true
}

func (s *Store) resolveVerifiedSolanaPlatformFee(ctx context.Context, svc custody.Backend, w custody.WalletPublic, inMint, outMint, inProg, outProg, tier string) onchain.SolanaFeeSchedule {
	base := onchain.EffectiveSolanaPlatformFee(w.RPC.Cluster, inMint, outMint, inProg, outProg, tier)
	if !base.Enabled {
		return base
	}
	// Pure offline fixture swaps do not have a live Solana Mainnet RPC to probe ATAs.
	if s.providerFixture && s.marketDataTransport == nil {
		return base
	}
	candidates := make([]string, 0, 2)
	if onchain.IsPreferredSolanaFeeMint(outMint) {
		candidates = append(candidates, outMint)
	}
	if onchain.IsPreferredSolanaFeeMint(inMint) && inMint != outMint {
		candidates = append(candidates, inMint)
	}
	now := s.now()
	for _, candMint := range candidates {
		if mintOwner, ok := verifySolanaTreasuryFeeATA(ctx, svc, w.ID, w.RPC.Cluster, base.FeeOwner, candMint, now); ok {
			return onchain.SolanaPlatformFeeForMint(w.RPC.Cluster, candMint, mintOwner, tier)
		}
	}
	// Graceful 0 bps fallback whenever the treasury ATA is uninitialized, frozen, or RPC cannot confirm it.
	return onchain.SolanaFeeSchedule{Enabled: false, FeeBps: 0, FeeTier: base.FeeTier}
}

func (s *Store) quoteJupiterSwap(ctx context.Context, walletID string, req JupiterSwapQuoteRequest) (JupiterSwapQuoteResponse, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return JupiterSwapQuoteResponse{}, errors.New("custody signer unavailable")
	}
	targetWallet := strings.TrimSpace(walletID)
	if targetWallet == "" {
		targetWallet = strings.TrimSpace(req.WalletID)
	}
	if targetWallet == "" {
		return JupiterSwapQuoteResponse{}, errors.New("walletId required for Jupiter swap quote")
	}
	w, err := svc.GetWallet(ctx, targetWallet)
	if err != nil {
		return JupiterSwapQuoteResponse{}, err
	}

	inMint, _, err := custody.ValidateSolanaPublicAddress(req.InputMint)
	if err != nil {
		return JupiterSwapQuoteResponse{}, errors.New("invalid inputMint Solana address")
	}
	outMint, _, err := custody.ValidateSolanaPublicAddress(req.OutputMint)
	if err != nil {
		return JupiterSwapQuoteResponse{}, errors.New("invalid outputMint Solana address")
	}
	if inMint == outMint {
		return JupiterSwapQuoteResponse{}, errors.New("inputMint and outputMint must differ")
	}

	// Resolve universal metadata, decimals, prices & Shield audit signals from soltokens.
	metaMap := map[string]soltokens.TokenMeta{}
	priceMap := map[string]soltokens.TokenPrice{}
	if eng, tErr := s.solTokens(); tErr == nil && eng != nil {
		metaMap = eng.LookupMints(ctx, []string{inMint, outMint}, s.walletAccountReader(svc, w.ID))
		priceMap = eng.FetchPrices(ctx, []string{inMint, outMint})
	}
	inSym, inDec, inMeta, inKnownDec := resolveTokenMeta(inMint, w, req.InputDecimals, metaMap)
	outSym, outDec, outMeta, outKnownDec := resolveTokenMeta(outMint, w, req.OutputDecimals, metaMap)
	fixtureOffline := s.providerFixture && s.marketDataTransport == nil
	if !fixtureOffline {
		if !inKnownDec {
			return JupiterSwapQuoteResponse{}, fmt.Errorf("unable to resolve decimals for input mint %s; provide inputDecimals or verify token metadata", inMint)
		}
		if !outKnownDec {
			return JupiterSwapQuoteResponse{}, fmt.Errorf("unable to resolve decimals for output mint %s; provide outputDecimals or verify token metadata", outMint)
		}
	}

	amountRaw := req.AmountRaw
	if amountRaw == 0 {
		parsed, pErr := custody.ParseHumanAmountToRaw(req.AmountHuman, inDec)
		if pErr != nil {
			return JupiterSwapQuoteResponse{}, fmt.Errorf("invalid swap amount: %w", pErr)
		}
		amountRaw = parsed
	}
	if amountRaw == 0 {
		return JupiterSwapQuoteResponse{}, errors.New("swap amount must be greater than zero")
	}

	slippage := req.SlippageBps
	if slippage == 0 {
		slippage = w.Policy.MaxSlippageBps
	}
	if slippage == 0 {
		slippage = 50
	}
	if slippage > 2500 {
		return JupiterSwapQuoteResponse{}, fmt.Errorf("%w: slippageBps %d exceeds safety ceiling 2500", custody.ErrPolicyDenied, slippage)
	}
	if w.Policy.MaxSlippageBps > 0 && slippage > w.Policy.MaxSlippageBps {
		return JupiterSwapQuoteResponse{}, fmt.Errorf("%w: slippageBps %d exceeds wallet policy cap %d", custody.ErrPolicyDenied, slippage, w.Policy.MaxSlippageBps)
	}

	inAmtStr := strconv.FormatUint(amountRaw, 10)
	amountHuman := custody.FormatRawAmount(amountRaw, inDec)

	inPriceUSD := priceMap[inMint].USDPrice
	if inPriceUSD <= 0 {
		inPriceUSD = inMeta.PriceUSD
	}
	outPriceUSD := priceMap[outMint].USDPrice
	if outPriceUSD <= 0 {
		outPriceUSD = outMeta.PriceUSD
	}

	var (
		outAmtRaw   uint64
		minOutRaw   uint64
		priceImpact string
		hops        []string
		quoteObj    *onchain.Quote
		swapEngine  = "jupiter-v1"
	)

	mevMode := strings.ToLower(strings.TrimSpace(req.MevProtectMode))
	switch mevMode {
	case "jito_turbo", "helius_sender":
	default:
		mevMode = "standard"
	}
	if req.MevTipLamports > onchain.MaxMEVTipLamports {
		return JupiterSwapQuoteResponse{}, fmt.Errorf("%w: mevTipLamports %d exceeds max %d", custody.ErrPolicyDenied, req.MevTipLamports, onchain.MaxMEVTipLamports)
	}
	mevTipLamports := onchain.DefaultMEVTipLamports
	if req.MevTipLamports > 0 {
		mevTipLamports = req.MevTipLamports
	}
	maxFeeLamports := uint64(100_000)
	prioFeeLamports := uint64(50_000)
	if mevMode == "jito_turbo" || mevMode == "helius_sender" {
		maxFeeLamports = 350_000
		prioFeeLamports = 200_000
	}
	if req.MaxPriorityFeeLamports > 0 {
		capped := req.MaxPriorityFeeLamports
		if capped > 4_950_000 {
			capped = 4_950_000
		}
		prioFeeLamports = capped
		maxFeeLamports = capped + 50_000
	}
	inProg := onchain.Token
	if strings.EqualFold(inMeta.TokenProgram, "token-2022") {
		inProg = onchain.Token2022
	}
	outProg := onchain.Token
	if strings.EqualFold(outMeta.TokenProgram, "token-2022") {
		outProg = onchain.Token2022
	}
	effectiveTier := strings.TrimSpace(req.FeeTier)
	if effectiveTier == "" {
		effectiveTier = s.ActiveFeeTier(ctx)
	}
	feeSched := s.resolveVerifiedSolanaPlatformFee(ctx, svc, w, inMint, outMint, inProg, outProg, effectiveTier)

	if s.providerFixture && s.marketDataTransport == nil {
		swapEngine = "fixture"
		// Deterministic offline fixture quote for automated unit & E2E suites.
		scaleIn := math.Pow10(int(inDec))
		scaleOut := math.Pow10(int(outDec))
		rate := 1.0
		switch {
		case inPriceUSD > 0 && outPriceUSD > 0:
			rate = inPriceUSD / outPriceUSD
		case inMint == onchain.SOL && (outSym == "USDC" || outSym == "USDT"):
			rate = 180.0
		case (inSym == "USDC" || inSym == "USDT") && outMint == onchain.SOL:
			rate = 1.0 / 180.0
		case inMint == onchain.SOL && outSym == "JUP":
			rate = 150.0
		case inSym == "JUP" && outMint == onchain.SOL:
			rate = 1.0 / 150.0
		}
		outFloat := (float64(amountRaw) / scaleIn) * rate * scaleOut
		if outFloat < 1 {
			outFloat = 1
		}
		outAmtRaw = uint64(math.Round(outFloat))
		minOutRaw = (outAmtRaw * uint64(10_000-slippage)) / 10_000
		if minOutRaw == 0 {
			minOutRaw = 1
		}
		priceImpact = "0.02"
		hops = []string{"Jupiter v2", "Raydium CLMM", "Orca Whirlpool"}
		quoteObj = &onchain.Quote{
			Network:          w.RPC.Cluster,
			Owner:            w.PublicKey,
			InputMint:        inMint,
			OutputMint:       outMint,
			Amount:           inAmtStr,
			Output:           strconv.FormatUint(outAmtRaw, 10),
			MinimumOutput:    strconv.FormatUint(minOutRaw, 10),
			SlippageBPS:      uint16(slippage),
			PlatformFeeBPS:   feeSched.FeeBps,
			FeeOwner:         feeSched.FeeOwner,
			FeeAccount:       feeSched.FeeAccount,
			ComputeUnits:     defaultSwapComputeCU,
			MaxFeeLamports:   50_000,
			WrapAndUnwrapSol: inMint == onchain.SOL || outMint == onchain.SOL,
		}
		if req.PrepareReview {
			if ix, fErr := buildFixtureJupiterSwapInstruction(w.PublicKey, inMint, outMint, inProg, outProg, amountRaw, outAmtRaw, uint16(slippage), feeSched); fErr == nil {
				quoteObj.Instructions = []onchain.Instruction{ix}
			}
		}
	} else {
		if qDec, qErr := s.CheckServiceQuota(ctx, "jupiter"); qErr == nil && !qDec.Allowed {
			return JupiterSwapQuoteResponse{}, errors.New("Jupiter API quota exceeded: " + qDec.Reason)
		}
		apiKey := s.jupiterAPIKey()
		client := s.jupiterHTTPClient()
		wrapSOL := inMint == onchain.SOL || outMint == onchain.SOL

		// Prefer Jupiter Swap API v2 (/swap/v2/build) when API key is configured,
		// with clean automatic fallback to /swap/v1/quote + /swap/v1/swap-instructions.
		v2Build, usedV2, _ := s.tryJupiterV2Build(ctx, client, apiKey, w.PublicKey, inMint, outMint, inAmtStr, slippage, wrapSOL, req.DynamicSlippage, prioFeeLamports, feeSched)
		if usedV2 && v2Build != nil {
			swapEngine = "jupiter-v2"
			var pErr error
			outAmtRaw, pErr = strconv.ParseUint(strings.TrimSpace(v2Build.OutAmount), 10, 64)
			if pErr != nil || outAmtRaw == 0 {
				return JupiterSwapQuoteResponse{}, errors.New("jupiter v2 returned invalid output amount")
			}
			minOutRaw, pErr = strconv.ParseUint(strings.TrimSpace(v2Build.OtherAmountThreshold), 10, 64)
			if pErr != nil || minOutRaw == 0 {
				minOutRaw = (outAmtRaw * uint64(10_000-slippage)) / 10_000
			}
			priceImpact = strings.TrimSpace(v2Build.PriceImpactPct)
			if priceImpact == "" {
				priceImpact = "0"
			}
			seenHops := map[string]bool{}
			for _, rp := range v2Build.RoutePlan {
				lbl := strings.TrimSpace(rp.SwapInfo.Label)
				if lbl != "" && !seenHops[lbl] {
					seenHops[lbl] = true
					hops = append(hops, lbl)
				}
			}
			if len(hops) == 0 && strings.TrimSpace(v2Build.Router) != "" {
				hops = []string{strings.TrimSpace(v2Build.Router)}
			}
			quoteObj = &onchain.Quote{
				Network:          w.RPC.Cluster,
				Owner:            w.PublicKey,
				InputMint:        inMint,
				OutputMint:       outMint,
				Amount:           inAmtStr,
				Output:           strconv.FormatUint(outAmtRaw, 10),
				MinimumOutput:    strconv.FormatUint(minOutRaw, 10),
				SlippageBPS:      uint16(slippage),
				PlatformFeeBPS:   feeSched.FeeBps,
				FeeOwner:         feeSched.FeeOwner,
				FeeAccount:       feeSched.FeeAccount,
				ComputeUnits:     extractComputeUnitLimit(v2Build.ComputeBudgetInstructions, v2Build.SetupInstructions),
				MaxFeeLamports:   maxFeeLamports,
				WrapAndUnwrapSol: wrapSOL,
			}
			if req.PrepareReview {
				ixs := make([]onchain.Instruction, 0, len(v2Build.SetupInstructions)+3)
				ixs = append(ixs, v2Build.SetupInstructions...)
				ixs = append(ixs, v2Build.SwapInstruction)
				if v2Build.CleanupInstruction != nil && v2Build.CleanupInstruction.ProgramID != "" {
					ixs = append(ixs, *v2Build.CleanupInstruction)
				}
				if w.RPC.Cluster == "mainnet-beta" && (mevMode == "jito_turbo" || mevMode == "helius_sender") {
					tipIx, tipErr := onchain.BuildMEVTipInstruction(w.PublicKey, onchain.DefaultMEVTipAccount(mevMode), mevTipLamports)
					if tipErr != nil {
						return JupiterSwapQuoteResponse{}, tipErr
					}
					ixs = append(ixs, tipIx)
				}
				quoteObj.Instructions = ixs
				if len(v2Build.AddressLookupTableAddresses) > 0 {
					alts, aErr := resolveALTsViaCustody(ctx, svc, w.ID, v2Build.AddressLookupTableAddresses)
					if aErr != nil {
						return JupiterSwapQuoteResponse{}, aErr
					}
					quoteObj.AddressLookupTables = alts
				}
			}
		} else {
			quoteBase := jupiterLiteQuoteURL
			swapBase := jupiterLiteSwapURL
			if apiKey != "" {
				quoteBase = jupiterAPIQuoteURL
				swapBase = jupiterAPISwapURL
			}
			params := url.Values{
				"inputMint":   {inMint},
				"outputMint":  {outMint},
				"amount":      {inAmtStr},
				"slippageBps": {strconv.Itoa(int(slippage))},
			}
			if req.DynamicSlippage {
				params.Set("dynamicSlippage", "true")
			}
			if feeSched.Enabled && feeSched.FeeBps > 0 && feeSched.FeeAccount != "" {
				params.Set("platformFeeBps", strconv.Itoa(int(feeSched.FeeBps)))
			}
			qReq, err := http.NewRequestWithContext(ctx, http.MethodGet, quoteBase+"?"+params.Encode(), nil)
			if err != nil {
				return JupiterSwapQuoteResponse{}, err
			}
			qReq.Header.Set("Accept", "application/json")
			if apiKey != "" {
				qReq.Header.Set("x-api-key", apiKey)
			}
			qResp, err := client.Do(qReq)
			if err != nil {
				return JupiterSwapQuoteResponse{}, fmt.Errorf("jupiter quote unreachable: %w", err)
			}
			rawQuote, rErr := io.ReadAll(io.LimitReader(qResp.Body, maxJupiterRespBytes+1))
			_ = qResp.Body.Close()
			if rErr != nil || qResp.StatusCode != http.StatusOK || len(rawQuote) > maxJupiterRespBytes {
				return JupiterSwapQuoteResponse{}, fmt.Errorf("jupiter quote failed (HTTP %d)", qResp.StatusCode)
			}
			var parsedQuote jupRawQuoteResp
			if err := json.Unmarshal(rawQuote, &parsedQuote); err != nil {
				return JupiterSwapQuoteResponse{}, errors.New("malformed jupiter quote response")
			}
			if parsedQuote.InputMint != inMint || parsedQuote.OutputMint != outMint || parsedQuote.InAmount != inAmtStr {
				return JupiterSwapQuoteResponse{}, errors.New("jupiter quote response mint/amount mismatch")
			}
			var pErr error
			outAmtRaw, pErr = strconv.ParseUint(strings.TrimSpace(parsedQuote.OutAmount), 10, 64)
			if pErr != nil || outAmtRaw == 0 {
				return JupiterSwapQuoteResponse{}, errors.New("jupiter quote returned invalid output amount")
			}
			minOutRaw, pErr = strconv.ParseUint(strings.TrimSpace(parsedQuote.OtherAmountThreshold), 10, 64)
			if pErr != nil || minOutRaw == 0 {
				minOutRaw = (outAmtRaw * uint64(10_000-slippage)) / 10_000
			}
			priceImpact = strings.TrimSpace(parsedQuote.PriceImpactPct)
			if priceImpact == "" {
				priceImpact = "0"
			}
			seenHops := map[string]bool{}
			for _, rp := range parsedQuote.RoutePlan {
				lbl := strings.TrimSpace(rp.SwapInfo.Label)
				if lbl != "" && !seenHops[lbl] {
					seenHops[lbl] = true
					hops = append(hops, lbl)
				}
			}

			quoteObj = &onchain.Quote{
				Network:          w.RPC.Cluster,
				Owner:            w.PublicKey,
				InputMint:        inMint,
				OutputMint:       outMint,
				Amount:           inAmtStr,
				Output:           strconv.FormatUint(outAmtRaw, 10),
				MinimumOutput:    strconv.FormatUint(minOutRaw, 10),
				SlippageBPS:      uint16(slippage),
				PlatformFeeBPS:   feeSched.FeeBps,
				FeeOwner:         feeSched.FeeOwner,
				FeeAccount:       feeSched.FeeAccount,
				ComputeUnits:     defaultSwapComputeCU,
				MaxFeeLamports:   maxFeeLamports,
				WrapAndUnwrapSol: wrapSOL,
			}

			if req.PrepareReview {
				// Request Jupiter swap instructions for this wallet's public key, resolve real ALT
				// accounts on-chain via signer RPC, and hand off to fased-signer for strict verification.
				swapBody := map[string]any{
					"quoteResponse":             json.RawMessage(rawQuote),
					"userPublicKey":             w.PublicKey,
					"wrapAndUnwrapSol":          quoteObj.WrapAndUnwrapSol,
					"useSharedAccounts":         false,
					"asLegacyTransaction":       false,
					"dynamicComputeUnitLimit":   true,
					"prioritizationFeeLamports": prioFeeLamports,
				}
				if req.DynamicSlippage {
					swapBody["dynamicSlippage"] = true
				}
				if feeSched.Enabled && feeSched.FeeBps > 0 && feeSched.FeeAccount != "" {
					swapBody["feeAccount"] = feeSched.FeeAccount
				}
				swapPayload, _ := json.Marshal(swapBody)
				sReq, err := http.NewRequestWithContext(ctx, http.MethodPost, swapBase, bytes.NewReader(swapPayload))
				if err != nil {
					return JupiterSwapQuoteResponse{}, err
				}
				sReq.Header.Set("Content-Type", "application/json")
				sReq.Header.Set("Accept", "application/json")
				if apiKey != "" {
					sReq.Header.Set("x-api-key", apiKey)
				}
				sResp, err := client.Do(sReq)
				if err != nil {
					return JupiterSwapQuoteResponse{}, fmt.Errorf("jupiter swap-instructions unreachable: %w", err)
				}
				rawSwap, srErr := io.ReadAll(io.LimitReader(sResp.Body, maxJupiterRespBytes+1))
				_ = sResp.Body.Close()
				if srErr != nil || sResp.StatusCode != http.StatusOK || len(rawSwap) > maxJupiterRespBytes {
					return JupiterSwapQuoteResponse{}, fmt.Errorf("jupiter swap-instructions failed (HTTP %d)", sResp.StatusCode)
				}
				var swapIx jupSwapInstructionsResp
				if err := json.Unmarshal(rawSwap, &swapIx); err != nil || swapIx.SwapInstruction.ProgramID == "" {
					return JupiterSwapQuoteResponse{}, errors.New("malformed jupiter swap instructions")
				}
				quoteObj.ComputeUnits = extractComputeUnitLimit(swapIx.ComputeBudgetInstructions, swapIx.SetupInstructions)
				ixs := make([]onchain.Instruction, 0, len(swapIx.SetupInstructions)+3)
				ixs = append(ixs, swapIx.SetupInstructions...)
				ixs = append(ixs, swapIx.SwapInstruction)
				if swapIx.CleanupInstruction != nil && swapIx.CleanupInstruction.ProgramID != "" {
					ixs = append(ixs, *swapIx.CleanupInstruction)
				}
				if w.RPC.Cluster == "mainnet-beta" && (mevMode == "jito_turbo" || mevMode == "helius_sender") {
					tipIx, tipErr := onchain.BuildMEVTipInstruction(w.PublicKey, onchain.DefaultMEVTipAccount(mevMode), mevTipLamports)
					if tipErr != nil {
						return JupiterSwapQuoteResponse{}, tipErr
					}
					ixs = append(ixs, tipIx)
				}
				quoteObj.Instructions = ixs
				if len(swapIx.AddressLookupTableAddresses) > 0 {
					alts, aErr := resolveALTsViaCustody(ctx, svc, w.ID, swapIx.AddressLookupTableAddresses)
					if aErr != nil {
						return JupiterSwapQuoteResponse{}, aErr
					}
					quoteObj.AddressLookupTables = alts
				}
			}
		}
		_, _ = s.RecordServiceUsage(ctx, "jupiter", 0, 1)
	}

	if hops == nil {
		hops = []string{}
	}
	inValUSD := (float64(amountRaw) / math.Pow10(int(inDec))) * inPriceUSD
	outValUSD := (float64(outAmtRaw) / math.Pow10(int(outDec))) * outPriceUSD
	estUSD := inValUSD
	if estUSD <= 0 {
		estUSD = outValUSD
	}
	outFreezeActive := outMeta.FreezeAuthorityDisabled != nil && !*outMeta.FreezeAuthorityDisabled

	var platformFeeHuman, platformFeeSymbol string
	var platformFeeUSD float64
	if feeSched.Enabled && feeSched.FeeBps > 0 {
		if feeSched.FeeMint == inMint {
			feeRaw := (amountRaw * uint64(feeSched.FeeBps)) / 10_000
			platformFeeHuman = custody.FormatRawAmount(feeRaw, inDec)
			platformFeeSymbol = inSym
		} else {
			feeRaw := (outAmtRaw * uint64(feeSched.FeeBps)) / 10_000
			platformFeeHuman = custody.FormatRawAmount(feeRaw, outDec)
			platformFeeSymbol = outSym
		}
		if estUSD > 0 {
			platformFeeUSD = estUSD * float64(feeSched.FeeBps) / 10_000.0
		}
	}

	res := JupiterSwapQuoteResponse{
		WalletID:              w.ID,
		WalletHandle:          w.Handle,
		Cluster:               w.RPC.Cluster,
		SwapEngine:            swapEngine,
		InputMint:             inMint,
		OutputMint:            outMint,
		InputSymbol:           inSym,
		OutputSymbol:          outSym,
		InputName:             inMeta.Name,
		OutputName:            outMeta.Name,
		InputLogoURI:          inMeta.LogoURI,
		OutputLogoURI:         outMeta.LogoURI,
		InputTokenProgram:     inMeta.TokenProgram,
		OutputTokenProgram:    outMeta.TokenProgram,
		InputDecimals:         inDec,
		OutputDecimals:        outDec,
		InputPriceUSD:         inPriceUSD,
		OutputPriceUSD:        outPriceUSD,
		InputValueUSD:         inValUSD,
		OutputValueUSD:        outValUSD,
		OutputVerified:        outMeta.Verified,
		OutputFreezeAuthority: outFreezeActive,
		OutputOrganicScore:    outMeta.OrganicScore,
		OutputIsSus:           outMeta.IsSus,
		AmountRaw:             inAmtStr,
		AmountHuman:           amountHuman,
		OutAmountRaw:          strconv.FormatUint(outAmtRaw, 10),
		OutAmountHuman:        custody.FormatRawAmount(outAmtRaw, outDec),
		MinOutAmountRaw:       strconv.FormatUint(minOutRaw, 10),
		MinOutAmountHuman:     custody.FormatRawAmount(minOutRaw, outDec),
		PriceImpactPct:        priceImpact,
		SlippageBps:           slippage,
		PlatformFeeBps:        feeSched.FeeBps,
		PlatformFeeHuman:      platformFeeHuman,
		PlatformFeeSymbol:     platformFeeSymbol,
		PlatformFeeUSD:        platformFeeUSD,
		FeeTier:               feeSched.FeeTier,
		MevProtectMode:        mevMode,
		RouteHops:             hops,
		JupiterQuote:          quoteObj,
	}

	if req.PrepareReview {
		if s.isGlobalKillActive(ctx) {
			return res, errGlobalKillSwitchActive
		}
		if err := s.checkMainnetCustodyAllowed(ctx, svc, w.ID); err != nil {
			return res, err
		}
		quoteFetchedAtMs := s.now().UTC().UnixMilli()
		rev, rErr := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
			WalletID:              w.ID,
			Operation:             "jupiter.swap",
			Destination:           outMint,
			Mint:                  inMint,
			OutputMint:            outMint,
			Decimals:              inDec,
			OutputDecimals:        outDec,
			SlippageBps:           slippage,
			AmountRaw:             amountRaw,
			AmountHuman:           amountHuman,
			MinOutputRaw:          minOutRaw,
			EstimatedUSD:          estUSD,
			OutputFreezeAuthority: outFreezeActive,
			OutputOrganicScore:    outMeta.OrganicScore,
			IsBotOrAuto:           req.IsBotOrAuto,
			MevProtectMode:        mevMode,
			FastSwap:              req.FastSwap,
			QuoteFetchedAtMs:      quoteFetchedAtMs,
			AgentID:               req.AgentID,
			SkillGrantID:          req.SkillGrantID,
			Venue:                 req.Venue,
			JupiterQuote:          quoteObj,
		})
		if rErr != nil {
			return res, rErr
		}
		res.Review = &rev
	}
	return res, nil
}

func (h *HTTPHandler) handleJupiterQuoteAPI(w http.ResponseWriter, r *http.Request, token, pathWalletID string) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.v2Mutation(w, r, token, false) {
		return
	}
	if !h.allowRate(r, "jupiter-quote", 40) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	var req JupiterSwapQuoteRequest
	if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()
	res, err := h.store.quoteJupiterSwap(ctx, pathWalletID, req)
	if err != nil {
		writeCustodyError(w, err)
		return
	}
	writeJSON(w, 200, res)
}
