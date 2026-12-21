package desk

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/accounting"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

func isCanonicalUSDStablecoin(mint string) bool { return mint == onchain.USDC || mint == onchain.USDT }

type TaxExportInfo struct {
	Filename string
	Partial  bool
}

// BuildTaxExportCSV labels bounded history and never returns a file on read failure.
func (s *Sources) BuildTaxExportCSV(ctx context.Context, format, cluster string) ([]byte, *TaxExportInfo, error) {
	if cluster == "" {
		cluster = "mainnet-beta"
	}
	if cluster != "mainnet-beta" && cluster != "devnet" && cluster != "testnet" {
		return nil, nil, errors.New("invalid export cluster")
	}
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
		_ = cw.Write([]string{"TimestampUTC", "Source", "WalletOrAccount", "Operation", "Asset", "Amount", "Destination", "Status", "TxSignature", "Direction", "ReceivedAsset", "ReceivedAmount", "FeeSOL", "SpotUSD", "FeeAmount", "FeeAsset", "Cluster"})
	}

	writeRow := func(ts time.Time, source, account, op, direction, sentAmt, sentAsset, recvAmt, recvAsset, feeAmt, feeAsset, spotUSD, dest, status, txHash, ctTag, koinlyLabel string) {
		switch fmtMode {
		case "cointracker":
			_ = cw.Write([]string{ts.Format("01/02/2006 15:04:05"), recvAmt, recvAsset, sentAmt, sentAsset, feeAmt, feeAsset, ctTag})
		case "koinly":
			_ = cw.Write([]string{ts.Format("2006-01-02 15:04:05 UTC"), sentAmt, sentAsset, recvAmt, recvAsset, feeAmt, feeAsset, koinlyLabel, op, txHash})
		default:
			solFee := ""
			if feeAsset == "SOL" {
				solFee = feeAmt
			}
			primaryAsset := nonEmpty(sentAsset, recvAsset)
			primaryAmt := nonEmpty(sentAmt, recvAmt)
			_ = cw.Write([]string{ts.Format(time.RFC3339), source, account, op, primaryAsset, primaryAmt, dest, status, txHash, direction, recvAsset, recvAmt, solFee, spotUSD, feeAmt, feeAsset, cluster})
		}
	}

	info := &TaxExportInfo{}
	svc, err := s.CustodyBackend()
	if err != nil || svc == nil {
		return nil, nil, errors.New("wallet export unavailable: custody is not ready")
	}
	wallets, err := svc.ListWallets(ctx)
	if err != nil {
		return nil, nil, errors.New("wallet export unavailable: could not list wallets")
	}
	// Index every scoped sender first so receiver order cannot change the report.
	type historySource struct {
		wallet  custody.WalletPublic
		seen    map[string]bool
		symbols map[string]string
	}
	var histories []historySource
	internal := accounting.InternalTransfers{}
	owned := map[string]bool{}
	for _, w := range wallets {
		if w.RPC.Cluster == cluster && w.Role != custody.RoleWatch && w.PublicKey != "" {
			owned[w.PublicKey] = true
		}
	}
	seenWallets := map[string]bool{}
	for _, w := range wallets {
		if w.RPC.Cluster != cluster || w.Role == custody.RoleWatch || w.PublicKey == "" || seenWallets[w.PublicKey] {
			continue
		}
		seenWallets[w.PublicKey] = true
		seenSigs := make(map[string]bool)
		tokenDecByMint := map[string]uint8{
			onchain.SOL:  9,
			onchain.USDC: 6,
		}
		tokenSymByMint := map[string]string{
			onchain.SOL:  "SOL",
			onchain.USDC: "USDC",
		}
		if bal, bErr := walletsvc.VerifiedBalance(ctx, svc, w); bErr == nil {
			for _, tok := range bal.Tokens {
				tokenDecByMint[tok.Mint] = tok.Decimals
				if tok.Symbol != "" {
					tokenSymByMint[tok.Mint] = tok.Symbol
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
		for {
			limit := taxLedgerPageSize
			if len(ledger) == taxLedgerMaxRows {
				limit = 1
			}
			page, err := svc.ListLedgerEntries(ctx, w.ID, limit, beforeTS, beforeID)
			if err != nil || len(page) > limit {
				return nil, nil, errors.New("wallet export incomplete: ledger read failed")
			}
			if limit == 1 {
				info.Partial = info.Partial || len(page) > 0
				break
			}
			ledger = append(ledger, page...)
			if len(page) < limit {
				break
			}
			last := page[len(page)-1]
			if last.CreatedAt <= 0 || last.ID == "" || beforeTS > 0 && (last.CreatedAt > beforeTS || last.CreatedAt == beforeTS && last.ID >= beforeID) {
				return nil, nil, errors.New("wallet export incomplete: invalid ledger cursor")
			}
			beforeTS, beforeID = last.CreatedAt, last.ID
		}
		if len(ledger) > 0 {
			for _, entry := range ledger {
				if entry.State != custody.LedgerConfirmed || entry.WalletID != w.ID || entry.Cluster != cluster || entry.TxSignature == "" || seenSigs[entry.TxSignature] {
					continue
				}
				seenSigs[entry.TxSignature] = true
				ts := time.Unix(entry.CreatedAt, 0).UTC()
				feeSOL := ""
				if entry.FeeLamports > 0 {
					feeSOL = custody.FormatLamportsToSOL(entry.FeeLamports)
				}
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
						return nil, nil, errors.New("wallet export incomplete: token decimals unavailable")
					}
				}
				spotUSD := ""
				if entry.EstimatedUSD > 0 {
					spotUSD = fmt.Sprintf("%.2f", entry.EstimatedUSD)
				} else if isCanonicalUSDStablecoin(entry.Mint) {
					if v, pErr := strconv.ParseFloat(amt, 64); pErr == nil && v > 0 {
						spotUSD = fmt.Sprintf("%.2f", v)
					}
				}

				switch {
				case entry.Operation == "jupiter.swap":
					outSym := tokenSymByMint[entry.OutputMint]
					if outSym == "" && len(entry.OutputMint) >= 6 {
						outSym = entry.OutputMint[:6]
					}
					outAmt := ""
					// The quoted swap output is not a receipt.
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
				case owned[entry.Destination]:
					mint := entry.Mint
					if mint == "" && sym == "SOL" {
						mint = onchain.SOL
					}
					if err := internal.Record(entry.TxSignature, entry.Destination, mint, amt); err != nil {
						return nil, nil, err
					}
					writeRow(ts, "solana", w.Name, entry.Operation, "transfer", amt, sym, amt, sym, feeSOL, "SOL", "", entry.Destination, entry.State, entry.TxSignature, "transfer", "transfer")
				default:
					writeRow(ts, "solana", w.Name, entry.Operation, "send", amt, sym, "", "", feeSOL, "SOL", spotUSD, entry.Destination, entry.State, entry.TxSignature, "", "")
				}
			}
		}

		histories = append(histories, historySource{w, seenSigs, tokenSymByMint})
	}
	for _, source := range histories {
		w, seenSigs, tokenSymByMint := source.wallet, source.seen, source.symbols
		const (
			taxHistoryPageSize = 100
			taxHistoryMaxRows  = 500
		)
		skipSigList := make([]string, 0, len(seenSigs))
		for sig := range seenSigs {
			skipSigList = append(skipSigList, sig)
		}
		var hist []custody.OnchainTxRecord
		beforeSig := ""
		cursors := map[string]bool{}
		for {
			limit := taxHistoryPageSize
			if len(hist) == taxHistoryMaxRows {
				limit = 1
			}
			page, err := svc.FetchWalletHistoryPageFiltered(ctx, w.ID, limit, beforeSig, skipSigList)
			if err != nil || len(page) > limit {
				return nil, nil, errors.New("wallet export incomplete: history read failed")
			}
			if limit == 1 {
				info.Partial = info.Partial || len(page) > 0
				break
			}
			hist = append(hist, page...)
			if len(page) < limit {
				break
			}
			beforeSig = strings.TrimSpace(page[len(page)-1].Signature)
			if beforeSig == "" || cursors[beforeSig] {
				return nil, nil, errors.New("wallet export incomplete: invalid history cursor")
			}
			cursors[beforeSig] = true
		}
		if len(hist) > 0 {
			for _, tx := range hist {
				if tx.Cluster != cluster || tx.Signature == "" {
					return nil, nil, errors.New("wallet export incomplete: invalid history identity")
				}
				if tx.Status == "failed" || seenSigs[tx.Signature] {
					continue
				}
				if tx.Error != "" || tx.Status != "confirmed" || tx.Direction == "in" && tx.BlockTime <= 0 {
					return nil, nil, errors.New("wallet export incomplete: transaction details unavailable")
				}
				if tx.Direction != "in" {
					continue
				}
				seenSigs[tx.Signature] = true
				ts := time.Unix(tx.BlockTime, 0).UTC()
				feeSOL := ""
				if tx.OwnerPaidFee && tx.FeeLamports > 0 {
					feeSOL = custody.FormatLamportsToSOL(tx.FeeLamports)
				}

				for _, td := range tx.TokenDeltas {
					cleanDelta := strings.TrimPrefix(strings.TrimSpace(td.DeltaHuman), "+")
					cleanDelta = internal.External(tx.Signature, w.PublicKey, td.Mint, cleanDelta)
					if cleanDelta == "" {
						continue
					}
					sym := nonEmpty(td.Symbol, tokenSymByMint[td.Mint])
					if sym == "" && len(td.Mint) >= 6 {
						sym = td.Mint[:6]
					}
					spotUSD := ""
					if isCanonicalUSDStablecoin(td.Mint) {
						if v, pErr := strconv.ParseFloat(cleanDelta, 64); pErr == nil && v > 0 {
							spotUSD = fmt.Sprintf("%.2f", v)
						}
					}
					writeRow(ts, "solana-onchain", w.Name, "onchain.receive", "receive", "", "", cleanDelta, sym, feeSOL, "SOL", spotUSD, w.PublicKey, "confirmed", tx.Signature, "", "deposit")
					feeSOL = ""

				}
				if tx.SOLDeltaLamports > 0 {
					recvSOL := internal.External(tx.Signature, w.PublicKey, onchain.SOL, custody.FormatLamportsToSOL(uint64(tx.SOLDeltaLamports)))
					if recvSOL == "" {
						continue
					}
					writeRow(ts, "solana-onchain", w.Name, "onchain.receive", "receive", "", "", recvSOL, "SOL", feeSOL, "SOL", "", w.PublicKey, "confirmed", tx.Signature, "", "deposit")
				}
			}
		}
	}

	if cluster != "devnet" {
		ts, err := s.TradeService()
		if err != nil {
			return nil, nil, err
		}
		network := "mainnet"
		if cluster == "testnet" {
			network = "testnet"
		}
		err = ts.VisitFills(ctx, network, func(e trade.Effect) {
			qty, qok := trade.Decimal(e.Quantity)
			px, pok := trade.Decimal(e.Price)
			if !qok || !pok {
				return
			}
			usd := qty.Mul(qty, px).FloatString(8)
			fee, asset := "", ""
			for _, leg := range e.Postings {
				if leg.To == "fee" {
					fee, asset = leg.Units, leg.Asset
				}
			}
			sent, from, received, to := usd, "USD", e.Quantity, e.Ref.Symbol
			if e.Side == trade.SideSell {
				sent, from, received, to = received, to, sent, from
			}
			writeRow(time.UnixMilli(e.AtMS).UTC(), "trade:"+e.Ref.Venue, e.Ref.AccountID, e.Side, e.Side, sent, from, received, to, fee, asset, usd, "", "filled", e.ID, "", "trade")
		})
		if err != nil {
			return nil, nil, err
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if info.Partial {
		fmtMode += "-partial"
	}
	info.Filename = fmt.Sprintf("fased-tax-%s-%s.csv", fmtMode, s.Now().UTC().Format("2006-01-02"))
	return buf.Bytes(), info, nil
}
