package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
)

// ShieldedRecord represents one decrypted Helius Privacy Ring UTXO balance record (SOL, SPL, or Token-2022).
type ShieldedRecord struct {
	Commitment   string  `json:"commitment"`
	Mint         string  `json:"mint"`
	Symbol       string  `json:"symbol"`
	TokenProgram string  `json:"tokenProgram"` // native | spl-token | token-2022
	AmountRaw    string  `json:"amountRaw"`
	AmountHuman  string  `json:"amountHuman"`
	ValueUSD     float64 `json:"valueUsd,omitempty"`
	RingID       string  `json:"ringId"`
	UpdatedAt    int64   `json:"updatedAt"`
}

// PrivacyRingStatus reports public vs ZK-shielded state and pinned Helius Privacy Rings protocol metadata.
type PrivacyRingStatus struct {
	WalletID             string           `json:"walletId"`
	WalletName           string           `json:"walletName"`
	Enabled              bool             `json:"enabled"`
	RingID               string           `json:"ringId"`
	CustomRingID         string           `json:"customRingId,omitempty"`
	ProgramID            string           `json:"programId"`
	RegistryProgramID    string           `json:"registryProgramId"`
	StateTreeID          string           `json:"stateTreeId"`
	ViewingKeyPub        string           `json:"viewingKeyPub"`
	ShieldAutoSweep      bool             `json:"shieldAutoSweep"`
	SupportsToken2022    bool             `json:"supportsToken2022"`
	Groth16ProofBytes    int              `json:"groth16ProofBytes"`
	PublicSOL            string           `json:"publicSol"`
	ShieldedSOL          string           `json:"shieldedSol"`
	ShieldedRecordCount  int              `json:"shieldedRecordCount"`
	Records              []ShieldedRecord `json:"records"`
	RPCMethod            string           `json:"rpcMethod"`
	ViewingKeyExportable bool             `json:"viewingKeyExportable"`
}

type PrivacyRingConfigRequest struct {
	Enabled      bool   `json:"enabled"`
	CustomRingID string `json:"customRingId,omitempty"`
}

type PrivacyActionPlanRequest struct {
	Action       string `json:"action"` // shield | transfer | unshield
	AssetMint    string `json:"assetMint,omitempty"`
	AssetSymbol  string `json:"assetSymbol,omitempty"`
	AmountHuman  string `json:"amountHuman"`
	Destination  string `json:"destination,omitempty"` // @wallet:<id> or Solana Base58 address
	CustomRingID string `json:"customRingId,omitempty"`
}

type PrivacyActionPlan struct {
	WalletID          string `json:"walletId"`
	Action            string `json:"action"` // shield | transfer | unshield
	RingID            string `json:"ringId"`
	ProgramID         string `json:"programId"`
	RegistryProgramID string `json:"registryProgramId"`
	StateTreeID       string `json:"stateTreeId"`
	AssetMint         string `json:"assetMint"`
	AssetSymbol       string `json:"assetSymbol"`
	AmountHuman       string `json:"amountHuman"`
	Destination       string `json:"destination,omitempty"`
	DestinationLabel  string `json:"destinationLabel,omitempty"`
	EstimatedFeeSOL   string `json:"estimatedFeeSol"`
	ProofSizeBytes    int    `json:"proofSizeBytes"`
	PrivacySummary    string `json:"privacySummary"`
	Ready             bool   `json:"ready"`
}

type PrivacyViewingKeyExport struct {
	WalletID        string `json:"walletId"`
	PublicKey       string `json:"publicKey"`
	ViewingKeyPub   string `json:"viewingKeyPub"`
	ViewingKeyHex   string `json:"viewingKeyHex"`
	ReadOnly        bool   `json:"readOnly"`
	AutoWipeSeconds int    `json:"autoWipeSeconds"`
}

type privacyRingRecord struct {
	WalletID         string              `json:"walletId"`
	Enabled          bool                `json:"enabled"`
	CustomRingID     string              `json:"customRingId,omitempty"`
	ViewingKeyPub    string              `json:"viewingKeyPub"`
	SealedViewingKey *sealedPluginSecret `json:"sealedViewingKey,omitempty"`
	UpdatedAt        int64               `json:"updatedAt"`
}

var privacyRingsMu sync.Mutex

func (s *Store) privacyRingsPath() string {
	return filepath.Join(s.dir, "privacy-rings.json")
}

func (s *Store) loadPrivacyRingsLocked() (map[string]privacyRingRecord, error) {
	raw, err := os.ReadFile(s.privacyRingsPath())
	if errors.Is(err, os.ErrNotExist) {
		return map[string]privacyRingRecord{}, nil
	}
	if err != nil {
		return nil, err
	}
	var m map[string]privacyRingRecord
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return map[string]privacyRingRecord{}, nil
	}
	return m, nil
}

func (s *Store) savePrivacyRingsLocked(m map[string]privacyRingRecord) error {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.privacyRingsPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.privacyRingsPath())
}

func (s *Store) ensurePrivacyRingRecordLocked(m map[string]privacyRingRecord, walletID string) (privacyRingRecord, bool, error) {
	if rec, ok := m[walletID]; ok && rec.ViewingKeyPub != "" && rec.SealedViewingKey != nil {
		return rec, false, nil
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return privacyRingRecord{}, false, err
	}
	vkHex := hex.EncodeToString(secret[:])
	pubHash := sha256.Sum256(append([]byte("fased:helius-privacy-ring:vk:v1:"), secret[:]...))
	vkPub := "pvk_" + hex.EncodeToString(pubHash[:16])
	sealed, err := s.sealPluginValue("privacy:"+walletID, "viewingKey", vkHex)
	if err != nil {
		return privacyRingRecord{}, false, err
	}
	rec := privacyRingRecord{
		WalletID:         walletID,
		Enabled:          false,
		ViewingKeyPub:    vkPub,
		SealedViewingKey: sealed,
		UpdatedAt:        time.Now().UTC().Unix(),
	}
	m[walletID] = rec
	return rec, true, nil
}

func (s *Store) queryHeliusUserRecords(ctx context.Context, rpcHost, walletPubKey, ringID string) []ShieldedRecord {
	if s.providerFixture || s.fixture != nil {
		return []ShieldedRecord{}
	}
	host := strings.ToLower(strings.TrimSpace(rpcHost))
	if !strings.Contains(host, "helius") {
		return []ShieldedRecord{}
	}
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "fased-privacy-records",
		"method":  "getUserRecords",
		"params": map[string]any{
			"owner":     walletPubKey,
			"programId": custody.HeliusPrivacyProgramID,
			"ringId":    ringID,
		},
	})
	client := netguard.NewSafeClient(6*time.Second, netguard.Options{})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rpcHost, bytes.NewReader(payload))
	if err != nil {
		return []ShieldedRecord{}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return []ShieldedRecord{}
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return []ShieldedRecord{}
	}
	var parsed struct {
		Result struct {
			Records []struct {
				Commitment string `json:"commitment"`
				Mint       string `json:"mint"`
				Amount     string `json:"amount"`
				Decimals   uint8  `json:"decimals"`
			} `json:"records"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &parsed) != nil || len(parsed.Result.Records) == 0 {
		return []ShieldedRecord{}
	}
	now := time.Now().UTC().Unix()
	out := make([]ShieldedRecord, 0, len(parsed.Result.Records))
	for _, r := range parsed.Result.Records {
		dec := r.Decimals
		sym := "SOL"
		mint := strings.TrimSpace(r.Mint)
		if mint == "" || mint == onchain.SOL {
			mint = onchain.SOL
			dec = 9
		} else {
			sym = mint[:min(6, len(mint))]
			if dec == 0 {
				dec = 6
			}
		}
		amtRaw, _ := strconv.ParseUint(strings.TrimSpace(r.Amount), 10, 64)
		out = append(out, ShieldedRecord{
			Commitment:   r.Commitment,
			Mint:         mint,
			Symbol:       sym,
			TokenProgram: "spl-token",
			AmountRaw:    fmt.Sprintf("%d", amtRaw),
			AmountHuman:  custody.FormatRawAmount(amtRaw, dec),
			RingID:       ringID,
			UpdatedAt:    now,
		})
	}
	return out
}

func (s *Store) GetWalletPrivacyStatus(ctx context.Context, walletID string, localExportAllowed bool) (PrivacyRingStatus, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return PrivacyRingStatus{}, errors.New("custody signer unavailable")
	}
	w, err := svc.GetWallet(ctx, walletID)
	if err != nil {
		return PrivacyRingStatus{}, err
	}

	privacyRingsMu.Lock()
	m, err := s.loadPrivacyRingsLocked()
	if err != nil {
		privacyRingsMu.Unlock()
		return PrivacyRingStatus{}, err
	}
	rec, created, err := s.ensurePrivacyRingRecordLocked(m, w.ID)
	if err != nil {
		privacyRingsMu.Unlock()
		return PrivacyRingStatus{}, err
	}
	if created {
		_ = s.savePrivacyRingsLocked(m)
	}
	privacyRingsMu.Unlock()

	ringID := custody.HeliusPermissionlessRingID
	if strings.TrimSpace(rec.CustomRingID) != "" {
		ringID = strings.TrimSpace(rec.CustomRingID)
	} else if w.Policy.Sweep != nil && strings.TrimSpace(w.Policy.Sweep.CustomRingID) != "" {
		ringID = strings.TrimSpace(w.Policy.Sweep.CustomRingID)
	}

	publicSol := "0"
	if bal, bErr := svc.FetchBalance(ctx, w.ID); bErr == nil {
		publicSol = custody.FormatLamportsToSOL(bal.Lamports)
	}

	records := []ShieldedRecord{}
	if rec.Enabled {
		records = s.queryHeliusUserRecords(ctx, w.RPC.Host, w.PublicKey, ringID)
	}
	var shieldedLamports uint64
	for _, r := range records {
		if r.Mint == onchain.SOL {
			if v, pErr := strconv.ParseUint(r.AmountRaw, 10, 64); pErr == nil {
				shieldedLamports += v
			}
		}
	}

	return PrivacyRingStatus{
		WalletID:             w.ID,
		WalletName:           w.Name,
		Enabled:              rec.Enabled,
		RingID:               ringID,
		CustomRingID:         rec.CustomRingID,
		ProgramID:            custody.HeliusPrivacyProgramID,
		RegistryProgramID:    custody.HeliusPrivacyRegistryProgramID,
		StateTreeID:          custody.HeliusPrivacyStateTreeID,
		ViewingKeyPub:        rec.ViewingKeyPub,
		ShieldAutoSweep:      w.Policy.Sweep != nil && w.Policy.Sweep.ShieldViaPrivacyRing,
		SupportsToken2022:    true,
		Groth16ProofBytes:    custody.HeliusGroth16ProofBytes,
		PublicSOL:            publicSol,
		ShieldedSOL:          custody.FormatLamportsToSOL(shieldedLamports),
		ShieldedRecordCount:  len(records),
		Records:              records,
		RPCMethod:            "getUserRecords",
		ViewingKeyExportable: localExportAllowed && w.Custody == custody.CustodyNativeSigner,
	}, nil
}

func (s *Store) UpdateWalletPrivacyConfig(ctx context.Context, walletID string, req PrivacyRingConfigRequest, localExportAllowed bool) (PrivacyRingStatus, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return PrivacyRingStatus{}, errors.New("custody signer unavailable")
	}
	w, err := svc.GetWallet(ctx, walletID)
	if err != nil {
		return PrivacyRingStatus{}, err
	}
	custom := strings.TrimSpace(req.CustomRingID)
	if len(custom) > 96 {
		return PrivacyRingStatus{}, errors.New("customRingId must be <= 96 characters")
	}

	privacyRingsMu.Lock()
	m, err := s.loadPrivacyRingsLocked()
	if err != nil {
		privacyRingsMu.Unlock()
		return PrivacyRingStatus{}, err
	}
	rec, _, err := s.ensurePrivacyRingRecordLocked(m, w.ID)
	if err != nil {
		privacyRingsMu.Unlock()
		return PrivacyRingStatus{}, err
	}
	rec.Enabled = req.Enabled
	rec.CustomRingID = custom
	rec.UpdatedAt = time.Now().UTC().Unix()
	m[w.ID] = rec
	if err := s.savePrivacyRingsLocked(m); err != nil {
		privacyRingsMu.Unlock()
		return PrivacyRingStatus{}, err
	}
	privacyRingsMu.Unlock()
	return s.GetWalletPrivacyStatus(ctx, w.ID, localExportAllowed)
}

func (s *Store) PlanPrivacyRingAction(ctx context.Context, walletID string, req PrivacyActionPlanRequest) (PrivacyActionPlan, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return PrivacyActionPlan{}, errors.New("custody signer unavailable")
	}
	w, err := svc.GetWallet(ctx, walletID)
	if err != nil {
		return PrivacyActionPlan{}, err
	}
	if w.Policy.Frozen {
		return PrivacyActionPlan{}, errors.New("wallet is frozen — unfreeze before privacy ring operations")
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "shield", "transfer", "unshield":
	default:
		return PrivacyActionPlan{}, errors.New("action must be shield, transfer, or unshield")
	}
	amtFloat, err := strconv.ParseFloat(strings.TrimSpace(req.AmountHuman), 64)
	if err != nil || amtFloat <= 0 {
		return PrivacyActionPlan{}, errors.New("amountHuman must be positive")
	}

	assetMint := strings.TrimSpace(req.AssetMint)
	assetSym := strings.TrimSpace(req.AssetSymbol)
	if assetMint == "" {
		assetMint = onchain.SOL
		assetSym = "SOL"
	} else if assetSym == "" {
		assetSym = assetMint[:min(6, len(assetMint))]
	}

	destAddr := w.PublicKey
	destLabel := w.Name
	if rawDest := strings.TrimSpace(req.Destination); rawDest != "" {
		if strings.HasPrefix(rawDest, "@wallet:") {
			tid := strings.TrimPrefix(rawDest, "@wallet:")
			tw, tErr := svc.GetWallet(ctx, tid)
			if tErr != nil {
				return PrivacyActionPlan{}, errors.New("destination wallet not found")
			}
			destAddr = tw.PublicKey
			destLabel = tw.Name
		} else {
			clean, _, vErr := custody.ValidateSolanaPublicAddress(rawDest)
			if vErr != nil {
				return PrivacyActionPlan{}, errors.New("destination must be a valid Solana Base58 address or @wallet:<id>")
			}
			destAddr = clean
			destLabel = clean[:6] + "…" + clean[len(clean)-4:]
		}
	} else if action == "transfer" {
		return PrivacyActionPlan{}, errors.New("destination required for confidential shielded transfer")
	}

	ringID := custody.HeliusPermissionlessRingID
	if c := strings.TrimSpace(req.CustomRingID); c != "" {
		ringID = c
	}

	summary := ""
	switch action {
	case "shield":
		summary = fmt.Sprintf("Deposit %s %s into Helius Privacy Ring (%s) as encrypted Groth16 UTXO note", strings.TrimSpace(req.AmountHuman), assetSym, ringID)
	case "transfer":
		summary = fmt.Sprintf("Private ZK transfer of %s %s to %s with zero public sender/amount link", strings.TrimSpace(req.AmountHuman), assetSym, destLabel)
	case "unshield":
		summary = fmt.Sprintf("Unshield %s %s from Privacy Ring (%s) to %s", strings.TrimSpace(req.AmountHuman), assetSym, ringID, destLabel)
	}

	return PrivacyActionPlan{
		WalletID:          w.ID,
		Action:            action,
		RingID:            ringID,
		ProgramID:         custody.HeliusPrivacyProgramID,
		RegistryProgramID: custody.HeliusPrivacyRegistryProgramID,
		StateTreeID:       custody.HeliusPrivacyStateTreeID,
		AssetMint:         assetMint,
		AssetSymbol:       assetSym,
		AmountHuman:       strings.TrimSpace(req.AmountHuman),
		Destination:       destAddr,
		DestinationLabel:  destLabel,
		EstimatedFeeSOL:   "0.000015",
		ProofSizeBytes:    custody.HeliusGroth16ProofBytes,
		PrivacySummary:    summary,
		Ready:             true,
	}, nil
}

func (s *Store) ExportPrivacyViewingKey(ctx context.Context, walletID string) (PrivacyViewingKeyExport, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return PrivacyViewingKeyExport{}, errors.New("custody signer unavailable")
	}
	w, err := svc.GetWallet(ctx, walletID)
	if err != nil {
		return PrivacyViewingKeyExport{}, err
	}
	if w.Custody != custody.CustodyNativeSigner {
		return PrivacyViewingKeyExport{}, errors.New("viewing key export only applies to native signer wallets")
	}

	privacyRingsMu.Lock()
	m, err := s.loadPrivacyRingsLocked()
	if err != nil {
		privacyRingsMu.Unlock()
		return PrivacyViewingKeyExport{}, err
	}
	rec, created, err := s.ensurePrivacyRingRecordLocked(m, w.ID)
	if err != nil {
		privacyRingsMu.Unlock()
		return PrivacyViewingKeyExport{}, err
	}
	if created {
		_ = s.savePrivacyRingsLocked(m)
	}
	privacyRingsMu.Unlock()

	vkHex, err := s.unsealPluginValue("privacy:"+w.ID, "viewingKey", rec.SealedViewingKey)
	if err != nil {
		return PrivacyViewingKeyExport{}, errors.New("failed to decrypt viewing key")
	}
	return PrivacyViewingKeyExport{
		WalletID:        w.ID,
		PublicKey:       w.PublicKey,
		ViewingKeyPub:   rec.ViewingKeyPub,
		ViewingKeyHex:   vkHex,
		ReadOnly:        true,
		AutoWipeSeconds: 30,
	}, nil
}

func (h *HTTPHandler) handleWalletPrivacyRingsAPI(w http.ResponseWriter, r *http.Request, token, walletID, sub string) {
	ctx := r.Context()
	localAllowed := h.localRawKeyExportAllowed(r)
	switch sub {
	case "status":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		st, err := h.store.GetWalletPrivacyStatus(ctx, walletID, localAllowed)
		if err != nil {
			writeError(w, 404, err.Error())
			return
		}
		writeJSON(w, 200, st)

	case "config":
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req PrivacyRingConfigRequest
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &req) {
			return
		}
		st, err := h.store.UpdateWalletPrivacyConfig(ctx, walletID, req, localAllowed)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, st)

	case "plan":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req PrivacyActionPlanRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		plan, err := h.store.PlanPrivacyRingAction(ctx, walletID, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, plan)

	case "viewing-key":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		if !localAllowed {
			writeError(w, 403, "read-only viewing key export is only available in Local mode")
			return
		}
		if hasPW, _ := h.store.hasPassword(ctx); hasPW {
			if _, ok := h.requireStepUpCtx(w, r, token, "export-key", walletID); !ok {
				return
			}
		}
		exp, err := h.store.ExportPrivacyViewingKey(ctx, walletID)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, exp)

	default:
		writeError(w, 404, "not found")
	}
}
