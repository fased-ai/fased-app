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

func receiptFeeSOL(e trade.Effect) string {
	for _, leg := range e.Postings {
		if leg.To == "fee" && leg.Asset == onchain.SOL {
			return leg.Units
		}
	}
	return ""
}

// Ledger signatures are excluded from paginated history. Read the bounded
// receipt cache once per wallet with swaps, without triggering reconciliation.
func swapReceipts(ctx context.Context, svc custody.Backend, w custody.WalletPublic, ledger []custody.LedgerEntry) (map[string]trade.Effect, error) {
	rows, err := svc.ListCachedWalletHistory(ctx, w.ID, 500)
	if err != nil {
		return nil, errors.New("wallet export incomplete: swap receipt read failed")
	}
	window, err := accounting.NewWalletWindow(w.ID, w.RPC.Cluster, ledger, rows)
	if err != nil {
		return nil, err
	}
	swaps := make(map[string]trade.Effect)
	for _, e := range window.Effects() {
		swaps[e.ID] = e
	}
	return swaps, nil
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
		_ = cw.Write([]string{"TimestampUTC", "Source", "WalletOrAccount", "Operation", "Asset", "Amount", "Destination", "Status", "TxSignature", "Direction", "ReceivedAsset", "ReceivedAmount", "FeeSOL", "SpotUSD", "FeeAmount", "FeeAsset", "Cluster", "PlanLink"})
	}

	var planLink string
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
			_ = cw.Write([]string{ts.Format(time.RFC3339), source, account, op, primaryAsset, primaryAmt, dest, status, txHash, direction, recvAsset, recvAmt, solFee, spotUSD, feeAmt, feeAsset, cluster, planLink})
		}
	}

	info := &TaxExportInfo{}
	svc, err := s.CustodyBackend()
	if err != nil || svc == nil {
		return nil, nil, errors.New("wallet export unavailable: custody is not ready")
	}
	all, err := svc.ListWallets(ctx)
	if err != nil {
		return nil, nil, errors.New("wallet export unavailable: could not list wallets")
	}
	// Index every scoped sender first so receiver order cannot change the report.
	type historySource struct {
		wallet  custody.WalletPublic
		seen    map[string]int
		symbols map[string]string
	}
	var histories []historySource
	internal := accounting.InternalTransfers{}
	wallets := walletsvc.AggregateWallets(all, walletsvc.OwnedHistory)
	owned := map[string]bool{}
	for _, w := range wallets {
		if w.RPC.Cluster == cluster {
			owned[w.PublicKey] = true
		}
	}
	for _, w := range wallets {
		if w.RPC.Cluster != cluster {
			continue
		}
		seenSigs := make(map[string]int)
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
			var swaps map[string]trade.Effect
			for i, entry := range ledger {
				if entry.State != custody.LedgerConfirmed || entry.WalletID != w.ID || entry.Cluster != cluster || entry.TxSignature == "" {
					continue
				}
				if prev, ok := seenSigs[entry.TxSignature]; ok {
					if ledger[prev] != entry {
						return nil, nil, errors.New("wallet export incomplete: conflicting ledger entries")
					}
					continue
				}
				seenSigs[entry.TxSignature] = i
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
					if swaps == nil {
						swaps, err = swapReceipts(ctx, svc, w, ledger)
						if err != nil {
							return nil, nil, err
						}
					}
					e := swaps[entry.TxSignature]
					outAmt, err := e.SwapCredit(entry.Mint, entry.OutputMint, amt)
					if err != nil || e.AtMS/1000 < entry.CreatedAt || e.AtMS <= 0 {
						info.Partial = true
						outAmt = ""
					} else {
						feeSOL = receiptFeeSOL(e)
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
		incoming := hist[:0]
		for _, tx := range hist {
			if tx.Cluster != cluster || tx.Signature == "" || tx.Signature != strings.TrimSpace(tx.Signature) {
				return nil, nil, errors.New("wallet export incomplete: invalid history identity")
			}
			if _, recorded := seenSigs[tx.Signature]; recorded {
				continue
			}
			if tx.Status != "failed" && (tx.Error != "" || tx.Status != "confirmed") {
				return nil, nil, errors.New("wallet export incomplete: transaction details unavailable")
			}
			if tx.Status == "failed" || tx.Direction == "in" {
				incoming = append(incoming, tx)
				for _, td := range tx.TokenDeltas {
					if tokenSymByMint[td.Mint] == "" {
						tokenSymByMint[td.Mint] = td.Symbol
					}
				}
			}
		}
		window, err := accounting.NewWalletWindow(w.ID, cluster, nil, incoming)
		if err != nil {
			return nil, nil, err
		}
		for _, e := range window.Effects() {
			if e.AtMS <= 0 {
				return nil, nil, errors.New("wallet export incomplete: missing receipt time")
			}
			ts := time.UnixMilli(e.AtMS).UTC()
			feeSOL := receiptFeeSOL(e)
			for _, leg := range e.Postings {
				if leg.To != e.Ref.AccountID {
					continue
				}
				amt := internal.External(e.ID, w.PublicKey, leg.Asset, leg.Units)
				if amt == "" {
					continue
				}
				sym := nonEmpty(tokenSymByMint[leg.Asset], leg.Asset[:min(6, len(leg.Asset))])
				spotUSD := ""
				if isCanonicalUSDStablecoin(leg.Asset) {
					v, _ := trade.Decimal(amt)
					spotUSD = v.FloatString(2)
				}
				writeRow(ts, "solana-onchain", w.Name, "onchain.receive", "receive", "", "", amt, sym, feeSOL, "SOL", spotUSD, w.PublicKey, "confirmed", e.ID, "", "deposit")
				feeSOL = ""
			}
			if feeSOL != "" {
				writeRow(ts, "solana-onchain", w.Name, "onchain.fee", "fee", "", "", "", "", feeSOL, "SOL", "", w.PublicKey, "charged", e.ID, "", "cost")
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
			planLink = ""
			if e.PlanUnresolved {
				planLink = "plan_unresolved"
			}
			at, source, account := time.UnixMilli(e.AtMS).UTC(), "trade:"+e.Ref.Venue, e.Ref.AccountID
			var sent, from, received, to, fee, asset, usd string
			for _, leg := range e.Postings {
				switch {
				case leg.From == account && leg.To == "fee":
					fee, asset = leg.Units, leg.Asset
				case leg.From == "fee" && leg.To == account:
					writeRow(at, source, account, "rebate", "receive", "", "", leg.Units, leg.Asset, "", "", "", "", "filled", e.ID, "", "")
				case leg.From == account && leg.To == "venue":
					sent, from = leg.Units, leg.Asset
				case leg.From == "venue" && leg.To == account:
					received, to = leg.Units, leg.Asset
				default:
					info.Partial = true
				}
			}
			// Only inventory postings move assets. A perpetual's notional
			// never becomes cash, even when a fee was paid in dollars.
			if sent != "" && received != "" {
				switch {
				case from == "USD" || from == "USDC" || from == "USDT":
					usd = sent
				case to == "USD" || to == "USDC" || to == "USDT":
					usd = received
				}
				writeRow(at, source, account, e.Side, e.Side, sent, from, received, to, fee, asset, usd, "", "filled", e.ID, "", "trade")
			} else if fmtMode == "standard" && sent == "" && received == "" && !strings.Contains(e.Ref.Symbol, "/") {
				writeRow(at, source, account, e.Side, "exposure", e.Quantity, e.Ref.Symbol, "", "", fee, asset, "", "", "filled", e.ID, "", "")
			} else {
				info.Partial = true
				if fee != "" {
					writeRow(at, source, account, "fee", "fee", "", "", "", "", fee, asset, "", "", "charged", e.ID, "", "cost")
				}
			}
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
