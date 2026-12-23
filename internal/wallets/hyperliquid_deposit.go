package wallets

import (
	"context"
	"errors"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func (s *Service) EstimateSolanaBridgeInputUSD(ctx context.Context, asset string, amt float64) float64 {
	if asset != "SOL" {
		return amt
	}
	solPrice := s.SOLPriceUSD(ctx)
	if solPrice == 0 && s.Fixture() {
		solPrice = 150
	}
	return amt * solPrice
}

func isDisallowedDepositProgram(addr string) bool {
	switch strings.TrimSpace(addr) {
	case "",
		"11111111111111111111111111111111",
		"ComputeBudget111111111111111111111111111111",
		"TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA",
		"TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb",
		"ATokenGPvbdGVxr1b2hvZbsiqW5xWH25efTNsLJA8knL",
		"BPFLoaderUpgradeab1e11111111111111111111111",
		"BPFLoader2111111111111111111111111111111111":
		return true
	default:
		return false
	}
}

func bridgeReview(ctx context.Context, svc custody.Backend, wid, deposit, amount, asset string) (custody.WalletReview, error) {
	in := custody.PrepareReviewRequest{WalletID: wid, Destination: deposit, AmountHuman: amount, AllowBridgeDeposit: true}
	switch asset {
	case "SOL":
		in.Operation = "solana.nativeTransfer"
	case "USDC":
		in.Operation = "solana.splTransferChecked"
		in.Mint = onchain.USDC
		in.Decimals = 6
		in.CreateDestATA = true
	default:
		return custody.WalletReview{}, errors.New("asset must be SOL or USDC")
	}
	return svc.PrepareReview(ctx, in)
}
