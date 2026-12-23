package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"strings"

	"github.com/fased-ai/fased-app/internal/accounting"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/soltokens"

	"github.com/fased-ai/fased-app/internal/tradeexec"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

func (s *Sources) collectSolanaSwapJournalEntries(ctx context.Context) ([]JournalEntry, map[string]string, bool) {
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return nil, nil, true
	}
	wallets, err := cs.ListWallets(ctx)
	if err != nil || len(wallets) == 0 {
		return nil, nil, err != nil
	}

	ts, err := s.TradeService()
	if err != nil || ts == nil {
		return nil, nil, true
	}
	partial := false
	var out []JournalEntry
	mintByEntryID := make(map[string]string, 16)
	for _, w := range walletsvc.AggregateWallets(wallets, walletsvc.OwnedWallets) {
		window, ledger, err := accounting.ReadWallet(ctx, cs, w)
		if err != nil || ts.RecordEffects(ctx, window.Effects()) != nil {
			partial = true
			continue
		}
		for _, entry := range ledger {
			if entry.WalletID == w.ID && entry.Cluster == w.RPC.Cluster && tradeexec.ReconcileSwap(ctx, ts, entry) != nil {
				partial = true
			}
		}
		mints := window.SwapAssets()
		if len(mints) == 0 {
			continue
		}
		var metas map[string]soltokens.TokenMeta
		if w.RPC.Cluster == "mainnet-beta" {
			if eng, eErr := s.SolTokens(); eErr == nil && eng != nil {
				metas = eng.LookupMints(ctx, mints, nil)
			}
		}

		for _, mint := range mints {
			sym := shortMintLabel(mint)
			if mint == onchain.SOL {
				sym = "SOL"
			}
			if m := metas[mint]; m.Symbol != "" {
				sym = strings.ToUpper(m.Symbol)
			}
			position := window.Basis(mint, w.ID)
			partial = partial || position.MissingBasis
			for _, entry := range solanaCloses(w.RPC.Cluster, w.ID, mint, sym, position) {
				mintByEntryID[entry.ID] = mint
				out = append(out, entry)
			}
		}
	}
	return out, mintByEntryID, partial
}

func shortMintLabel(mint string) string {
	m := strings.TrimSpace(mint)
	if len(m) <= 8 {
		return strings.ToUpper(m)
	}
	return m[:4] + "…" + m[len(m)-4:]
}

func solanaCloses(network, wallet, mint, sym string, position accounting.WalletPosition) []JournalEntry {
	var out []JournalEntry

	mode := journalMode(network)
	if mode != "live" && mode != "testnet" {
		return nil
	}
	for _, mk := range position.Movements {
		if mk.Wallet != wallet || mk.Network != network || mk.Side != "sell" || !mk.BasisKnown {
			continue
		}
		avgEntryPx, exitPx := mk.CostUSD/mk.Quantity, mk.ValueUSD/mk.Quantity
		openMs, tsMs := mk.OpenedMS, mk.AtMS
		// Network fees stay in native units until a historical conversion is available.
		pnlUSD := mk.RealizedUSD
		outcome := classifyClosedOutcome(pnlUSD)
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%s", network, wallet, mint, mk.Signature)))
		id := "sol_" + hex.EncodeToString(sum[:6])

		out = append(out, JournalEntry{
			ID:         id,
			CycleID:    "solana_swaps",
			TicketID:   mk.Signature,
			Seat:       SeatID("solana"),
			Source:     "solana",
			Venue:      "solana",
			Symbol:     sym,
			ScriptID:   "jupiter-swap",
			Side:       "BUY",
			Mode:       mode,
			Outcome:    outcome,
			Score:      8.0,
			EntryPrice: avgEntryPx,
			ExitPrice:  exitPx,
			Quantity:   mk.Quantity,
			PnLUSD:     pnlUSD,
			SetupTag:   "solana-swap",
			Reason:     "On-chain Solana swap close",
			CreatedAt:  openMs,
			ClosedAt:   tsMs,
			UpdatedAt:  tsMs,
		})
	}
	return out
}
