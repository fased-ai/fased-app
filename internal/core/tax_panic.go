package core

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/onchain"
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
// across custody wallet ledgers, decoded on-chain receives, trade fills, and Hyperliquid fills.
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
		_ = cw.Write([]string{"TimestampUTC", "Source", "WalletOrAccount", "Operation", "Asset", "Amount", "Destination", "Status", "TxSignature", "Direction", "ReceivedAsset", "ReceivedAmount", "FeeSOL", "SpotUSD"})
	}

	writeRow := func(ts time.Time, source, account, op, direction, sentAmt, sentAsset, recvAmt, recvAsset, feeAmt, feeAsset, spotUSD, dest, status, txHash, ctTag, koinlyLabel string) {
		switch fmtMode {
		case "cointracker":
			_ = cw.Write([]string{ts.Format("01/02/2006 15:04:05"), recvAmt, recvAsset, sentAmt, sentAsset, feeAmt, feeAsset, ctTag})
		case "koinly":
			_ = cw.Write([]string{ts.Format("2006-01-02 15:04:05 UTC"), sentAmt, sentAsset, recvAmt, recvAsset, feeAmt, feeAsset, koinlyLabel, op, txHash})
		default:
			primaryAsset := nonEmpty(sentAsset, recvAsset)
			primaryAmt := nonEmpty(sentAmt, recvAmt)
			_ = cw.Write([]string{ts.Format(time.RFC3339), source, account, op, primaryAsset, primaryAmt, dest, status, txHash, direction, recvAsset, recvAmt, feeAmt, spotUSD})
		}
	}

	if svc, err := s.custodyBackend(); err == nil && svc != nil {
		if wallets, wErr := svc.ListWallets(ctx); wErr == nil {
			for _, w := range wallets {
				seenSigs := make(map[string]bool)
				tokenDecByMint := map[string]uint8{
					onchain.SOL:  9,
					onchain.USDC: 6,
				}
				tokenSymByMint := map[string]string{
					onchain.SOL:  "SOL",
					onchain.USDC: "USDC",
				}
				tokenPriceByMint := map[string]float64{}
				var solPriceUSD float64
				if bal, bErr := svc.FetchBalance(ctx, w.ID); bErr == nil {
					solPriceUSD = bal.SOLPriceUSD
					for _, tok := range bal.Tokens {
						tokenDecByMint[tok.Mint] = tok.Decimals
						if tok.Symbol != "" {
							tokenSymByMint[tok.Mint] = tok.Symbol
						}
						if tok.PriceUSD > 0 {
							tokenPriceByMint[tok.Mint] = tok.PriceUSD
						}
					}
				}
				const (
					taxLedgerPageSize = 500
					taxLedgerMaxRows  = 10_000
				)
				var ledger []custody.LedgerEntry
				var beforeTS int64
				var beforeID string
				for len(ledger) < taxLedgerMaxRows {
					page, lErr := svc.ListLedgerEntries(ctx, w.ID, taxLedgerPageSize, beforeTS, beforeID)
					if lErr != nil || len(page) == 0 {
						break
					}
					ledger = append(ledger, page...)
					if len(page) < taxLedgerPageSize {
						break
					}
					last := page[len(page)-1]
					if last.CreatedAt == beforeTS && last.ID == beforeID {
						break
					}
					beforeTS = last.CreatedAt
					beforeID = last.ID
				}
				if len(ledger) > 0 {
					for _, entry := range ledger {
						if entry.State != custody.LedgerConfirmed && entry.State != custody.LedgerBroadcast {
							continue
						}
						if entry.TxSignature != "" {
							seenSigs[entry.TxSignature] = true
						}
						ts := time.Unix(entry.CreatedAt, 0).UTC()
						feeLam := entry.FeeLamports
						if feeLam == 0 {
							feeLam = 5_000
						}
						feeSOL := custody.FormatLamportsToSOL(feeLam)
						sym := nonEmpty(entry.Asset, "SOL")
						if sym == "solana:native" {
							sym = "SOL"
						}
						amt := strings.TrimSpace(entry.AmountHuman)
						if amt == "" {
							if sym == "SOL" || entry.Mint == "" || entry.Mint == onchain.SOL {
								amt = custody.FormatLamportsToSOL(entry.AmountRaw)
							} else if dec, ok := tokenDecByMint[entry.Mint]; ok {
								amt = custody.FormatRawAmount(entry.AmountRaw, dec)
							} else {
								amt = fmt.Sprintf("%d", entry.AmountRaw)
							}
						}
						spotUSD := ""
						if entry.EstimatedUSD > 0 {
							spotUSD = fmt.Sprintf("%.2f", entry.EstimatedUSD)
						} else if sym == "SOL" && solPriceUSD > 0 {
							if v, pErr := strconv.ParseFloat(amt, 64); pErr == nil && v > 0 {
								spotUSD = fmt.Sprintf("%.2f", v*solPriceUSD)
							}
						} else if px := tokenPriceByMint[entry.Mint]; px > 0 {
							if v, pErr := strconv.ParseFloat(amt, 64); pErr == nil && v > 0 {
								spotUSD = fmt.Sprintf("%.2f", v*px)
							}
						}

						switch {
						case entry.Operation == "jupiter.swap":
							outSym := tokenSymByMint[entry.OutputMint]
							if outSym == "" && len(entry.OutputMint) >= 6 {
								outSym = entry.OutputMint[:6]
							}
							outAmt := ""
							if entry.QuotedOutRaw > 0 {
								outDec := tokenDecByMint[entry.OutputMint]
								if outDec == 0 && entry.OutputMint == onchain.SOL {
									outDec = 9
								} else if outDec == 0 && entry.OutputMint == onchain.USDC {
									outDec = 6
								}
								outAmt = custody.FormatRawAmount(entry.QuotedOutRaw, outDec)
							}
							writeRow(ts, "solana", w.Name, entry.Operation, "swap", amt, sym, outAmt, outSym, feeSOL, "SOL", spotUSD, entry.Destination, entry.State, entry.TxSignature, "", "trade")
						case entry.Operation == custody.MiningOpClaim || entry.Operation == custody.MiningOpClaimStaking:
							tag := "mined"
							lbl := "mining"
							if entry.Operation == custody.MiningOpClaimStaking {
								tag = "staked"
								lbl = "reward"
							}
							writeRow(ts, "solana", w.Name, entry.Operation, "receive", "", "", amt, sym, feeSOL, "SOL", spotUSD, entry.Destination, entry.State, entry.TxSignature, tag, lbl)
						case entry.Operation == "solana.closeTokenAccount" || entry.Operation == "solana.batchCloseTokenAccount" || entry.Operation == "solana.burnAndCloseTokenAccount":
							writeRow(ts, "solana", w.Name, entry.Operation, "receive", "", "", amt, "SOL", feeSOL, "SOL", spotUSD, entry.Destination, entry.State, entry.TxSignature, "", "reward")
						case strings.HasPrefix(entry.Operation, "mining."):
							writeRow(ts, "solana", w.Name, entry.Operation, "send", amt, sym, "", "", feeSOL, "SOL", spotUSD, entry.Destination, entry.State, entry.TxSignature, "mined", "mining")
						default:
							writeRow(ts, "solana", w.Name, entry.Operation, "send", amt, sym, "", "", feeSOL, "SOL", spotUSD, entry.Destination, entry.State, entry.TxSignature, "", "")
						}
					}
				}

				// Capture confirmed on-chain incoming deposits/receives not initiated from Fased's local ledger
				// across paginated history pages (up to 500 transactions per wallet) instead of truncating at 15-20.
				const (
					taxHistoryPageSize = 100
					taxHistoryMaxRows  = 500
				)
				var hist []custody.OnchainTxRecord
				beforeSig := ""
				for len(hist) < taxHistoryMaxRows {
					page, hErr := svc.FetchWalletHistoryPage(ctx, w.ID, taxHistoryPageSize, beforeSig)
					if hErr != nil || len(page) == 0 {
						break
					}
					hist = append(hist, page...)
					if len(page) < taxHistoryPageSize {
						break
					}
					lastSig := strings.TrimSpace(page[len(page)-1].Signature)
					if lastSig == "" || lastSig == beforeSig {
						break
					}
					beforeSig = lastSig
				}
				if len(hist) > 0 {
					for _, tx := range hist {
						if tx.Status != "confirmed" || tx.Signature == "" || seenSigs[tx.Signature] {
							continue
						}
						if tx.Direction != "in" {
							continue
						}
						ts := time.Unix(tx.BlockTime, 0).UTC()
						if tx.BlockTime <= 0 {
							ts = time.Now().UTC()
						}
						feeSOL := custody.FormatLamportsToSOL(tx.FeeLamports)
						wroteToken := false
						for _, td := range tx.TokenDeltas {
							cleanDelta := strings.TrimPrefix(strings.TrimSpace(td.DeltaHuman), "+")
							if strings.HasPrefix(cleanDelta, "-") || cleanDelta == "" || cleanDelta == "0" {
								continue
							}
							sym := nonEmpty(td.Symbol, tokenSymByMint[td.Mint])
							if sym == "" && len(td.Mint) >= 6 {
								sym = td.Mint[:6]
							}
							spotUSD := ""
							if px := tokenPriceByMint[td.Mint]; px > 0 {
								if v, pErr := strconv.ParseFloat(cleanDelta, 64); pErr == nil && v > 0 {
									spotUSD = fmt.Sprintf("%.2f", v*px)
								}
							}
							writeRow(ts, "solana-onchain", w.Name, "onchain.receive", "receive", "", "", cleanDelta, sym, feeSOL, "SOL", spotUSD, w.PublicKey, "confirmed", tx.Signature, "", "deposit")
							wroteToken = true
						}
						if !wroteToken && tx.SOLDeltaLamports > 0 {
							recvSOL := custody.FormatLamportsToSOL(uint64(tx.SOLDeltaLamports))
							spotUSD := ""
							if solPriceUSD > 0 {
								if v, pErr := strconv.ParseFloat(recvSOL, 64); pErr == nil && v > 0 {
									spotUSD = fmt.Sprintf("%.2f", v*solPriceUSD)
								}
							}
							writeRow(ts, "solana-onchain", w.Name, "onchain.receive", "receive", "", "", recvSOL, "SOL", feeSOL, "SOL", spotUSD, w.PublicKey, "confirmed", tx.Signature, "", "deposit")
						}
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
				spotUSD := ""
				px := ord.AvgFillPrice
				if px <= 0 {
					px = ord.EntryPrice
				}
				if px > 0 && qtyVal > 0 {
					spotUSD = fmt.Sprintf("%.2f", px*qtyVal)
				}
				if strings.EqualFold(ord.Side, "buy") {
					writeRow(t, "trade:"+ord.Venue, ord.AccountID, ord.Side+":"+ord.Strategy, "buy", spotUSD, "USD", qty, ord.Symbol, "", "", spotUSD, "", ord.Status, txRef, "", "trade")
				} else {
					writeRow(t, "trade:"+ord.Venue, ord.AccountID, ord.Side+":"+ord.Strategy, "sell", qty, ord.Symbol, spotUSD, "USD", "", "", spotUSD, "", ord.Status, txRef, "", "trade")
				}
			}
		}
	}

	// Merge Hyperliquid L1 filled order records when configured.
	if hl := s.hyperliquidRuntime(); hl != nil {
		hl.mu.Lock()
		hlOrders := append([]HyperliquidOrderRecord(nil), hl.orders...)
		hlAddr := hl.address
		hl.mu.Unlock()
		for _, ho := range hlOrders {
			if ho.State != "filled" {
				continue
			}
			t := time.Unix(ho.UpdatedAt, 0).UTC()
			szStr := nonEmpty(strings.TrimSpace(ho.FilledSize), strings.TrimSpace(ho.Size))
			pxStr := nonEmpty(strings.TrimSpace(ho.AvgPrice), strings.TrimSpace(ho.LimitPrice))
			spotUSD := ""
			if szF, sErr := strconv.ParseFloat(szStr, 64); sErr == nil {
				if pxF, pErr := strconv.ParseFloat(pxStr, 64); pErr == nil && szF > 0 && pxF > 0 {
					spotUSD = fmt.Sprintf("%.2f", szF*pxF)
				}
			}
			txRef := fmt.Sprintf("hl-%d", ho.OrderID)
			if ho.OrderID == 0 {
				txRef = ho.ID
			}
			if ho.IsBuy {
				writeRow(t, "hyperliquid", hlAddr, "hyperliquid.buy", "buy", spotUSD, "USDC", szStr, ho.Asset, "", "USDC", spotUSD, "", ho.State, txRef, "", "trade")
			} else {
				writeRow(t, "hyperliquid", hlAddr, "hyperliquid.sell", "sell", szStr, ho.Asset, spotUSD, "USDC", "", "USDC", spotUSD, "", ho.State, txRef, "", "trade")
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
		if mcErr := s.checkMainnetCustodyAllowed(ctx, svc, w.ID); mcErr != nil {
			item.Status = "failed"
			item.Message = mcErr.Error()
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
		execCtx := ctx
		if !req.DryRun {
			if h.hasAnyOwnerAuth(ctx) {
				authCtx, ok := h.requireStepUpCtx(w, r, token, "panic-evacuate", "*")
				if !ok {
					return
				}
				execCtx = authCtx
			}
		}
		res, err := h.store.RunPanicEvacuate(execCtx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)
	default:
		writeError(w, 404, "not found")
	}
}
