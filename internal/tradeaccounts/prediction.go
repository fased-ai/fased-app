package tradeaccounts

import (
	"errors"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
)

// TradingEVMWallet is distinct from API wallets and native Solana wallets.
// Signing permission and the order's chain/domain remain signer-enforced.
func TradingEVMWallet(w custody.EVMWalletPublic) bool {
	return w.ID != "" && w.Address != "" && w.Role == custody.EVMRoleTrading && w.Custody == custody.EVMCustodyNativeSigner && !w.Policy.Archived && !w.Policy.Frozen
}

type PredictionFunding struct {
	SignatureType int
	FunderAddress string
}

func ReviewPrediction(w custody.EVMWalletPublic, chain uint64, configured, requested PredictionFunding) (string, error) {
	if !TradingEVMWallet(w) || chain == 0 {
		return "", errors.New("prediction wallet unavailable")
	}
	if requested.SignatureType != 0 || strings.TrimSpace(requested.FunderAddress) != "" {
		if requested.SignatureType != configured.SignatureType || !strings.EqualFold(strings.TrimSpace(requested.FunderAddress), configured.FunderAddress) {
			return "", errors.New("prediction funding identity differs from the selected wallet")
		}
	}
	digest := tradeAccountDigest(w.ID, w.Address, w.Custody, w.Role, w.Policy, chain, configured)
	if digest == "" {
		return "", errors.New("prediction wallet policy unavailable")
	}
	return digest, nil
}
