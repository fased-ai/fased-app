package core

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/trade"
)

// PanicEvacuateRequest previews or executes the one-click "Evacuate to Vault" emergency workflow.
type PanicEvacuateRequest struct {
	DestinationVault string `json:"destinationVault"` // @wallet:<id> or Solana Base58 Vault/Hardware address
	DryRun           bool   `json:"dryRun"`
	Reason           string `json:"reason,omitempty"`
}

// PanicEvacuateWalletResult captures the planned or executed emergency evacuation for one hot wallet.
type PanicEvacuateWalletResult struct {
	WalletID      string `json:"walletId"`
	WalletName    string `json:"walletName"`
	Role          string `json:"role"`
	SweepLamports string `json:"sweepLamports"`
	SweepSOL      string `json:"sweepSol"`
	TokenCount    int    `json:"tokenCount"`
	Status        string `json:"status"` // planned | executed | skipped | failed
	TxSignature   string `json:"txSignature,omitempty"`
	Message       string `json:"message,omitempty"`
}

// PanicEvacuateResponse summarizes all safety freezes and hot-wallet evacuations.
type PanicEvacuateResponse struct {
	DryRun             bool                        `json:"dryRun"`
	DestinationAddress string                      `json:"destinationAddress"`
	GlobalKillActive   bool                        `json:"globalKillActive"`
	PausedTriggers     int                         `json:"pausedTriggers"`
	FrozenVenues       int                         `json:"frozenVenues"`
	EvacuatedWallets   int                         `json:"evacuatedWallets"`
	Wallets            []PanicEvacuateWalletResult `json:"wallets"`
}

// BuildTaxExportCSV builds a PnL & tax-ready CSV ledger (standard, cointracker, or koinly format)
// across all custody wallet ledgers and trade fills.
func (s *Store) BuildTaxExportCSV(ctx context.Context, format string) ([]byte, string, error) {
	fmtMode := strings.ToLower(strings.TrimSpace(format))
	switch fmtMode {
	case "cointracker", "koinly":
	default:
		fmtMode = "standard"
	}
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)

	switch fmtMode {
	case "cointracker":
		_ = cw.Write([]string{"Date", "Received Quantity", "Received Currency", "Sent Quantity", "Sent Currency", "Fee Amount", "Fee Currency", "Tag"})
	case "koinly":
		_ = cw.Write([]string{"Date", "Sent Amount", "Sent Currency", "Received Amount", "Received Currency", "Fee Amount", "Fee Currency", "Label", "Description", "TxHash"})
	default:
		_ = cw.Write([]string{"TimestampUTC", "Source", "WalletOrAccount", "Operation", "Asset", "Amount", "Destination", "Status", "TxSignature"})
	}

	if svc, err := s.custodyBackend(); err == nil && svc != nil {
		if wallets, wErr := svc.ListWallets(ctx); wErr == nil {
			for _, w := range wallets {
				_, ledger, _, lErr := svc.ListActivity(ctx, w.ID)
				if lErr != nil {
					continue
				}
				for _, entry := range ledger {
					if entry.State != custody.LedgerConfirmed && entry.State != custody.LedgerBroadcast {
						continue
					}
					ts := time.Unix(entry.CreatedAt, 0).UTC()
					sym := "SOL"
					amt := custody.FormatLamportsToSOL(entry.AmountRaw)
					if entry.Asset != "" && entry.Asset != "solana:native" {
						sym = entry.Asset
						amt = fmt.Sprintf("%d", entry.AmountRaw)
					}
					switch fmtMode {
					case "cointracker":
						tag := ""
						if strings.HasPrefix(entry.Operation, "mining.") {
							tag = "mined"
						}
						_ = cw.Write([]string{ts.Format("01/02/2006 15:04:05"), "", "", amt, sym, "0.000005", "SOL", tag})
					case "koinly":
						lbl := ""
						if strings.HasPrefix(entry.Operation, "mining.") {
							lbl = "mining"
						}
						_ = cw.Write([]string{ts.Format("2006-01-02 15:04:05 UTC"), amt, sym, "", "", "0.000005", "SOL", lbl, entry.Operation, entry.TxSignature})
					default:
						_ = cw.Write([]string{ts.Format(time.RFC3339), "solana", w.Name, entry.Operation, sym, amt, entry.Destination, entry.State, entry.TxSignature})
					}
				}
			}
		}
	}

	if ts, err := s.tradeService(); err == nil && ts != nil {
		if snap, sErr := ts.GetSnapshot(ctx); sErr == nil {
			for _, ord := range snap.Plans {
				if ord.Status != trade.StatusFilled && ord.Status != trade.StatusCompleted {
					continue
				}
				t := time.Unix(ord.UpdatedAt, 0).UTC()
				qtyVal := ord.FilledQty
				if qtyVal <= 0 {
					qtyVal = ord.Quantity
				}
				qty := fmt.Sprintf("%.6f", qtyVal)
				txRef := nonEmpty(ord.TxSignature, ord.ID)
				switch fmtMode {
				case "cointracker":
					if ord.Side == "buy" {
						_ = cw.Write([]string{t.Format("01/02/2006 15:04:05"), qty, ord.Symbol, "", "", "", "", ""})
					} else {
						_ = cw.Write([]string{t.Format("01/02/2006 15:04:05"), "", "", qty, ord.Symbol, "", "", ""})
					}
				case "koinly":
					_ = cw.Write([]string{t.Format("2006-01-02 15:04:05 UTC"), qty, ord.Symbol, "", "", "", "", "trade", ord.Venue + " " + ord.Side, txRef})
				default:
					_ = cw.Write([]string{t.Format(time.RFC3339), "trade:" + ord.Venue, ord.AccountID, ord.Side + ":" + ord.Strategy, ord.Symbol, qty, "", ord.Status, txRef})
				}
			}
		}
	}

	cw.Flush()
	if err := cw.Error(); err != nil {
		return nil, "", err
	}
	filename := fmt.Sprintf("fased-tax-%s-%s.csv", fmtMode, time.Now().UTC().Format("2006-01-02"))
	return buf.Bytes(), filename, nil
}

// RunPanicEvacuate freezes all automation/venues/triggers and plans or executes emergency sweeps
// from all hot Solana wallets to the user's chosen Vault / Hardware Vault address.
func (s *Store) RunPanicEvacuate(ctx context.Context, req PanicEvacuateRequest) (PanicEvacuateResponse, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return PanicEvacuateResponse{}, errors.New("custody signer unavailable")
	}
	wallets, err := svc.ListWallets(ctx)
	if err != nil {
		return PanicEvacuateResponse{}, err
	}
	rawDest := strings.TrimSpace(req.DestinationVault)
	destAddr := ""
	destWalletID := ""
	if strings.HasPrefix(rawDest, "@wallet:") {
		targetID := strings.TrimPrefix(rawDest, "@wallet:")
		for _, w := range wallets {
			if w.ID == targetID {
				destAddr = w.PublicKey
				destWalletID = w.ID
				break
			}
		}
		if destAddr == "" {
			return PanicEvacuateResponse{}, errors.New("destination vault wallet not found")
		}
	} else {
		clean, _, vErr := custody.ValidateSolanaPublicAddress(rawDest)
		if vErr != nil {
			return PanicEvacuateResponse{}, errors.New("destinationVault must be a valid @wallet:<id> or Solana Base58 address")
		}
		destAddr = clean
		for _, w := range wallets {
			if w.PublicKey == clean {
				destWalletID = w.ID
				break
			}
		}
	}

	out := PanicEvacuateResponse{
		DryRun:             req.DryRun,
		DestinationAddress: destAddr,
		Wallets:            make([]PanicEvacuateWalletResult, 0),
	}

	// Count or pause active triggers & multi-venue accounts.
	if ts, tErr := s.tradeService(); tErr == nil && ts != nil {
		if trigs, lErr := ts.ListSolanaTriggers(ctx, "", ""); lErr == nil {
			pausedStr := "paused"
			for _, tr := range trigs {
				if tr.Status == "active" || tr.Status == "waiting_entry" || tr.Status == "armed_exit" {
					out.PausedTriggers++
					if !req.DryRun {
						_, _ = ts.UpdateSolanaTrigger(ctx, tr.ID, trade.UpdateSolanaTriggerRequest{Status: &pausedStr})
					}
				}
			}
		}
	}

	// Freeze multi-venue accounts immediately (non-custody local freeze); engage the global custody
	// kill switch AFTER hot-wallet evacuations run so fased-signer does not reject emergency sweeps.
	if !req.DryRun {
		out.FrozenVenues = s.FreezeAllVenueAccounts(ctx)
	} else {
		if venues, vErr := s.ListVenueAccounts(ctx); vErr == nil {
			for _, v := range venues {
				if !v.Policy.Frozen {
					out.FrozenVenues++
				}
			}
		}
	}

	const keepGasBuffer uint64 = 2_000_000 // leave 0.002 SOL rent/fee buffer
	for _, w := range wallets {
		if w.Custody != custody.CustodyNativeSigner || w.Role == custody.RoleVault || w.Role == custody.RoleWatch || w.ID == destWalletID || w.PublicKey == destAddr {
			continue
		}
		bal, bErr := svc.FetchBalance(ctx, w.ID)
		if bErr != nil {
			out.Wallets = append(out.Wallets, PanicEvacuateWalletResult{
				WalletID:   w.ID,
				WalletName: w.Name,
				Role:       w.Role,
				Status:     "skipped",
				Message:    bErr.Error(),
			})
			continue
		}
		var sweepLamports uint64
		if bal.Lamports > keepGasBuffer {
			sweepLamports = bal.Lamports - keepGasBuffer
		}
		nonZeroTokens := make([]custody.TokenBalance, 0, len(bal.Tokens))
		for _, tok := range bal.Tokens {
			if tok.AmountRaw > 0 {
				nonZeroTokens = append(nonZeroTokens, tok)
			}
		}
		item := PanicEvacuateWalletResult{
			WalletID:      w.ID,
			WalletName:    w.Name,
			Role:          w.Role,
			SweepLamports: fmt.Sprintf("%d", sweepLamports),
			SweepSOL:      custody.FormatLamportsToSOL(sweepLamports),
			TokenCount:    len(nonZeroTokens),
		}
		if sweepLamports == 0 && len(nonZeroTokens) == 0 {
			item.Status = "skipped"
			item.Message = "Balance below 0.002 SOL gas reserve and no tokens held"
			out.Wallets = append(out.Wallets, item)
			continue
		}
		if req.DryRun {
			item.Status = "planned"
			if len(nonZeroTokens) > 0 {
				item.Message = fmt.Sprintf("Ready to evacuate %s SOL + %d token(s)", item.SweepSOL, len(nonZeroTokens))
			} else {
				item.Message = fmt.Sprintf("Ready to evacuate %s SOL", item.SweepSOL)
			}
			out.Wallets = append(out.Wallets, item)
			continue
		}
		var (
			evacuatedAny bool
			lastSig      string
			failMsgs     []string
		)
		// 1. Evacuate SPL & Token-2022 tokens FIRST (while wallet still has SOL to pay fees/ATA rent).
		for _, tok := range nonZeroTokens {
			tRev, trErr := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
				WalletID:      w.ID,
				Operation:     "solana.splTransferChecked",
				Destination:   destAddr,
				Mint:          tok.Mint,
				TokenProgram:  tok.TokenProgram,
				Decimals:      tok.Decimals,
				AmountRaw:     tok.AmountRaw,
				CreateDestATA: true,
				PanicEvacuate: true,
			})
			if trErr != nil {
				failMsgs = append(failMsgs, fmt.Sprintf("%s: %v", nonEmpty(tok.Symbol, tok.Mint[:min(6, len(tok.Mint))]), trErr))
				continue
			}
			if !tRev.SimulationOK {
				failMsgs = append(failMsgs, fmt.Sprintf("%s: %s", nonEmpty(tok.Symbol, tok.Mint[:min(6, len(tok.Mint))]), nonEmpty(tRev.SimulationError, "simulation failed")))
				continue
			}
			tLed, teErr := svc.ExecuteNativeReview(ctx, w.ID, tRev.ID, "owner-panic-evacuate")
			if teErr != nil {
				failMsgs = append(failMsgs, fmt.Sprintf("%s: %v", nonEmpty(tok.Symbol, tok.Mint[:min(6, len(tok.Mint))]), teErr))
				continue
			}
			evacuatedAny = true
			lastSig = nonEmpty(tLed.TxSignature, tRev.ID)
			waitCustodyLedgerTerminal(ctx, svc, w.ID, tLed, 20*time.Second)
		}
		// 2. Evacuate remaining SOL (leaving 0.002 SOL rent/fee buffer).
		if sweepLamports > 0 {
			rev, rErr := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
				WalletID:      w.ID,
				Operation:     "solana.nativeTransfer",
				Destination:   destAddr,
				AmountRaw:     sweepLamports,
				PanicEvacuate: true,
			})
			if rErr != nil {
				failMsgs = append(failMsgs, "SOL: "+rErr.Error())
			} else if !rev.SimulationOK {
				failMsgs = append(failMsgs, "SOL: "+nonEmpty(rev.SimulationError, "simulation failed"))
			} else if led, eErr := svc.ExecuteNativeReview(ctx, w.ID, rev.ID, "owner-panic-evacuate"); eErr != nil {
				failMsgs = append(failMsgs, "SOL: "+eErr.Error())
			} else {
				evacuatedAny = true
				lastSig = nonEmpty(led.TxSignature, rev.ID)
			}
		}
		if evacuatedAny {
			item.Status = "executed"
			item.TxSignature = lastSig
			if len(failMsgs) > 0 {
				item.Message = "Partial evacuation (" + strings.Join(failMsgs, "; ") + ")"
			}
			out.EvacuatedWallets++
		} else {
			item.Status = "failed"
			item.Message = nonEmpty(strings.Join(failMsgs, "; "), "evacuation failed")
		}
		out.Wallets = append(out.Wallets, item)
	}
	if !req.DryRun {
		reason := nonEmpty(strings.TrimSpace(req.Reason), "Emergency Evacuate to Vault")
		_, _ = s.syncGlobalKill(ctx, true, reason, "owner-panic")
		out.GlobalKillActive = true
	}
	return out, nil
}

func (h *HTTPHandler) handleTaxAndPanicAPI(w http.ResponseWriter, r *http.Request, token, rel string) {
	ctx := r.Context()
	switch rel {
	case "export/tax-csv":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		raw, filename, err := h.store.BuildTaxExportCSV(ctx, r.URL.Query().Get("format"))
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		if r.URL.Query().Get("envelope") == "json" {
			writeJSON(w, 200, map[string]any{"filename": filename, "csv": string(raw)})
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)

	case "panic-evacuate":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req PanicEvacuateRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		if !req.DryRun {
			if hasPW, _ := h.store.hasPassword(ctx); hasPW {
				if _, ok := h.requireStepUpCtx(w, r, token, "panic-evacuate", "*"); !ok {
					return
				}
			}
		}
		res, err := h.store.RunPanicEvacuate(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)
	default:
		writeError(w, 404, "not found")
	}
}
