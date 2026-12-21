package core

import (
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

func TestWatchlistTokenMeta(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	stFix := fixtureStore(t)
	stFix.providerFixture = true
	added, aErr := stFix.funds.AddWatchedWallet(ctx, walletsvc.WatchedWalletInput{
		Chain:   "solana",
		Kind:    "token",
		Address: onchain.USDC,
	})
	if aErr != nil {
		t.Fatalf("AddWatchedWallet(USDC): %v", aErr)
	}
	if added.Symbol != "USDC" || added.Verified == nil || !*added.Verified || added.Label == walletsvc.ShortWatchAddr(onchain.USDC) {
		t.Fatalf("expected USDC metadata auto-enriched on watchlist add, got %+v", added)
	}
	listed, lErr := stFix.funds.ListWatchedWallets(ctx)
	if lErr != nil || len(listed) != 1 || listed[0].Symbol != "USDC" || listed[0].PriceUSD <= 0 {
		t.Fatalf("expected enriched USDC on ListWatchedWallets, got %+v err=%v", listed, lErr)
	}
}
