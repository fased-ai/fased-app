package tradeexec

import (
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestPR6G_ResolveDefaultSolanaTrackMintAndDecimals(t *testing.T) {
	const bonkMint = "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263"

	// SOL -> BONK must track BONK's USD price (not SOL's).
	tm, ts := resolveDefaultSolanaTrackMint(onchain.SOL, bonkMint, "SOL", "BONK")
	if tm != bonkMint || ts != "BONK" {
		t.Fatalf("expected SOL->BONK to track BONK, got %s (%s)", tm, ts)
	}
	// BONK -> SOL must also track BONK's USD price.
	tm, ts = resolveDefaultSolanaTrackMint(bonkMint, onchain.SOL, "BONK", "SOL")
	if tm != bonkMint || ts != "BONK" {
		t.Fatalf("expected BONK->SOL to track BONK, got %s (%s)", tm, ts)
	}
	// USDC -> SOL tracks SOL; SOL -> USDC tracks SOL.
	tm, ts = resolveDefaultSolanaTrackMint(onchain.USDC, onchain.SOL, "USDC", "SOL")
	if tm != onchain.SOL || ts != "SOL" {
		t.Fatalf("expected USDC->SOL to track SOL, got %s (%s)", tm, ts)
	}
	tm, ts = resolveDefaultSolanaTrackMint(onchain.SOL, onchain.USDC, "SOL", "USDC")
	if tm != onchain.SOL || ts != "SOL" {
		t.Fatalf("expected SOL->USDC to track SOL, got %s (%s)", tm, ts)
	}
}
