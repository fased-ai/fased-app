package tradeexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
)

func loadHyperliquidSpotNames(ctx context.Context, cli *hyperliquid.Client) map[string]string {
	if cli == nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	snap, err := cli.FetchAllMarkets(cctx)
	if err != nil {
		return nil
	}
	out := make(map[string]string, 64)
	for _, m := range snap.Markets {
		if m.IsSpot && strings.TrimSpace(m.CoinID) != "" && strings.TrimSpace(m.Symbol) != "" {
			out[strings.ToUpper(strings.TrimSpace(m.CoinID))] = strings.ToUpper(strings.TrimSpace(m.Symbol))
		}
	}
	return out
}

func historyFills(ctx context.Context, cli *hyperliquid.Client, addr string, nowMs int64, retryEmpty bool) ([]hyperliquid.UserFill, error) {
	start := nowMs - 180*24*int64(time.Hour/time.Millisecond)
	fills, err := cli.FetchUserFillsByTime(ctx, addr, start, 0)
	if err != nil || retryEmpty && len(fills) == 0 {
		return cli.FetchUserFills(ctx, addr)
	}
	return fills, nil
}

func (s *HyperliquidAdapter) AddressFills(ctx context.Context, network, address string, nowMs int64) ([]hyperliquid.UserFill, map[string]string, error) {
	cli, err := s.HyperliquidInfoClient(network)
	if err != nil {
		return nil, nil, err
	}
	fills, err := historyFills(ctx, cli, address, nowMs, true)
	if err != nil || len(fills) == 0 {
		return nil, nil, err
	}
	return fills, loadHyperliquidSpotNames(ctx, cli), nil
}

// VisitAccountFills binds each observed fill batch to its actual vault.
// Stop on a primary reconciliation error. Subaccount discovery is best effort.
func (s *HyperliquidAdapter) VisitAccountFills(ctx context.Context, rec tradeaccounts.Record, nowMs int64, ts *trade.Service, requiredAddress string, accept func(scope string, rows []JournalFill, missed int)) error {
	addr, err := s.ResolveHyperliquidReadAddress(ctx, rec, "")
	if err != nil {
		return err
	}
	cli, err := s.HyperliquidInfoClient(rec.Network)
	if err != nil {
		return err
	}
	names := loadHyperliquidSpotNames(ctx, cli)
	ref := trade.VenueOrderRef{Venue: "hyperliquid", AccountID: "venue:" + rec.ID, Network: rec.Network}
	if !strings.EqualFold(addr, nonEmpty(rec.MainAddress, rec.AgentAddress)) {
		ref.VaultAddress = addr
	}
	visit := func(scope string, batch []hyperliquid.UserFill) error {
		if err := ReconcileHLFills(ctx, ts, ref, batch, names); err != nil {
			accept(scope, nil, len(batch))
			return err
		}
		if err := recordHLLosses(ctx, ts, ref, nonEmpty(ref.VaultAddress, addr), batch, names); err != nil {
			accept(scope, nil, len(batch))
			return err
		}
		accept(scope, HyperliquidJournal(batch, names, nowMs), 0)
		return nil
	}
	fills, err := historyFills(ctx, cli, addr, nowMs, false)
	if err != nil {
		return err
	}
	if len(fills) > 0 {
		if err := visit(rec.ID, fills); err != nil {
			return err
		}
	}
	matched := requiredAddress == "" || strings.EqualFold(requiredAddress, addr)
	mainAddr := strings.TrimSpace(rec.MainAddress)
	if mainAddr == "" {
		if !matched {
			return errors.New("unverified Hyperliquid history address")
		}
		return nil
	}
	subCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	subs, err := cli.FetchSubAccounts(subCtx, mainAddr)
	cancel()
	if err != nil {
		return err
	}
	seen := map[string]bool{strings.ToLower(addr): true}
	for _, sub := range subs {
		target := strings.TrimSpace(sub.SubAccountUser)
		key := strings.ToLower(target)
		if target == "" || seen[key] {
			continue
		}
		seen[key] = true
		fills, err := historyFills(ctx, cli, target, nowMs, false)
		if requiredAddress != "" && err != nil {
			return err
		}
		matched = matched || strings.EqualFold(requiredAddress, target)
		if err == nil && len(fills) > 0 {
			ref.VaultAddress = target
			if err := visit(rec.ID+":"+key, fills); err != nil && requiredAddress != "" {
				return err
			}
		}
	}
	if !matched {
		return errors.New("unverified Hyperliquid history address")
	}
	return nil
}

const lighterHistoryLimit = 500

func (s *LighterAdapter) AccountTrades(ctx context.Context, rec tradeaccounts.Record) ([]lighter.AccountTrade, map[int64]string, error) {
	cli, snap, isFixture, err := s.LoadLighterMarketsForExec(ctx, rec.Network)
	if err != nil || isFixture || cli == nil {
		return nil, nil, err
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return nil, nil, errors.Join(cErr, errors.New("Lighter history signer unavailable"))
	}
	authTok, aErr := s.LighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		return nil, nil, aErr
	}
	trades, err := cli.FetchAccountTrades(ctx, rec.LighterAccountIndex, authTok, lighterHistoryLimit)
	if err != nil {
		return nil, nil, err
	}
	symByMarket := make(map[int64]string, 64)
	if snap != nil {
		for _, m := range snap.Markets {
			symByMarket[m.MarketID] = m.Symbol
		}
	}
	return trades, symByMarket, nil
}

// A bounded page can prove today's loss only if it reaches the UTC reset
// or exhausts the account history. Never promote an unavailable fixture.
func lighterHistoryComplete(trades []lighter.AccountTrade, index int64, now time.Time) bool {
	if trades == nil || index <= 0 {
		return false
	}
	for _, f := range trades {
		if f.TradeID <= 0 || f.TimestampMs <= 0 || (f.BidAccountID == index) == (f.AskAccountID == index) {
			return false
		}
	}
	return len(trades) < lighterHistoryLimit || trades[len(trades)-1].TimestampMs < now.UTC().Truncate(24*time.Hour).UnixMilli()
}

// Public mainnet observations use the host's restricted HTTP transport.
// Never use a trading account, credential or execution client for these reads.
func publicHLInfo(ctx context.Context, client *http.Client, kind, addr string, limit int64, dst any) error {
	payload, err := json.Marshal(map[string]string{"type": kind, "user": addr})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.hyperliquid.xyz/info", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("hyperliquid info status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) > limit {
		return errors.New("hyperliquid info response too large")
	}
	return json.Unmarshal(raw, dst)
}

type PublicWatchSnapshot struct {
	MarginSummary struct {
		AccountValue string `json:"accountValue"`
	} `json:"marginSummary"`
	AssetPositions []struct {
		Position struct {
			Coin          string `json:"coin"`
			Szi           string `json:"szi"`
			UnrealizedPnl string `json:"unrealizedPnl"`
		} `json:"position"`
	} `json:"assetPositions"`
}

func (*HyperliquidAdapter) PublicWatch(ctx context.Context, client *http.Client, addr string) (PublicWatchSnapshot, error) {
	var out PublicWatchSnapshot
	err := publicHLInfo(ctx, client, "clearinghouseState", addr, 128*1024, &out)
	return out, err
}

// Read through the selected account only. A Hyperliquid vault must never
// silently fall back to the primary Lighter account.
func readAccount[T any](ctx context.Context, book *tradeaccounts.Book, id, vault string,
	hl func(context.Context, tradeaccounts.Record, string) (T, error),
	lt func(context.Context, tradeaccounts.Record) (T, error)) (T, error) {
	var zero T
	rec, err := scopedAccount(book, id, vault)
	if err != nil {
		return zero, err
	}
	if rec.AccountType == "lighter_api" {
		return lt(ctx, rec)
	}
	return hl(ctx, rec, vault)
}

func ReadBalance(ctx context.Context, hl *HyperliquidAdapter, lt *LighterAdapter, id, vault string) (tradeaccounts.VenueAccountPublic, error) {
	return readAccount(ctx, hl.Accounts, id, vault, hl.ReadBalance, lt.FetchLighterAccountBalance)
}

func ReadPositions(ctx context.Context, hl *HyperliquidAdapter, lt *LighterAdapter, id, vault string) ([]tradeaccounts.VenuePosition, error) {
	return readAccount(ctx, hl.Accounts, id, vault, hl.ReadPositions, lt.FetchLighterAccountPositions)
}

func ReadOpenOrders(ctx context.Context, hl *HyperliquidAdapter, lt *LighterAdapter, id, vault string) ([]tradeaccounts.VenueOpenOrder, error) {
	return readAccount(ctx, hl.Accounts, id, vault, hl.ReadOpenOrders, lt.FetchLighterAccountOpenOrders)
}

func ReadOrderHistory(ctx context.Context, hl *HyperliquidAdapter, lt *LighterAdapter, id, vault string) ([]hyperliquid.HistoricalOrder, error) {
	return readAccount(ctx, hl.Accounts, id, vault, hl.ReadOrderHistory, lt.FetchLighterAccountOrderHistory)
}

func ReadFills(ctx context.Context, hl *HyperliquidAdapter, lt *LighterAdapter, id, vault string) ([]hyperliquid.UserFill, error) {
	return readAccount(ctx, hl.Accounts, id, vault, hl.ReadFills, lt.FetchLighterAccountFills)
}

func ReadFunding(ctx context.Context, hl *HyperliquidAdapter, lt *LighterAdapter, id, vault string) ([]hyperliquid.UserFunding, error) {
	return readAccount(ctx, hl.Accounts, id, vault, hl.ReadFunding, lt.FetchLighterAccountFunding)
}

func ReadPortfolio(ctx context.Context, hl *HyperliquidAdapter, lt *LighterAdapter, id, vault string) ([]hyperliquid.PortfolioPeriod, error) {
	return readAccount(ctx, hl.Accounts, id, vault, hl.ReadPortfolio, lt.FetchLighterAccountPortfolio)
}

func ReadSpotBalances(ctx context.Context, hl *HyperliquidAdapter, lt *LighterAdapter, id, vault string) ([]hyperliquid.SpotBalance, error) {
	return readAccount(ctx, hl.Accounts, id, vault, hl.ReadSpotBalances, lt.FetchLighterAccountSpotBalances)
}

// Probes must use the existing Book snapshot, never a second lookup by ID.
func ProbeBalance(ctx context.Context, hl *HyperliquidAdapter, lt *LighterAdapter, rec tradeaccounts.Record) (tradeaccounts.VenueAccountPublic, error) {
	if rec.AccountType == "lighter_api" {
		return lt.FetchLighterAccountBalance(ctx, rec)
	}
	return hl.ReadBalance(ctx, rec, "")
}

func ReadTwapStates(ctx context.Context, hl *HyperliquidAdapter, lt *LighterAdapter, id, vault string) ([]hyperliquid.TwapState, error) {
	return readAccount(ctx, hl.Accounts, id, vault, hl.readTwapStates, lt.FetchLighterAccountTwapStates)
}
