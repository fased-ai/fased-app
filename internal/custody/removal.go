package custody

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

type removalDigestKey struct{}

// WithRemovalDigest binds permanent removal to the wallet and balances reviewed
// by the owner. A digest does not replace the signer's single-use owner proof.
func WithRemovalDigest(ctx context.Context, digest string) context.Context {
	return context.WithValue(ctx, removalDigestKey{}, digest)
}
func removalDigest(ctx context.Context) string {
	digest, _ := ctx.Value(removalDigestKey{}).(string)
	return digest
}

func removalFingerprint(w WalletPublic, b BalanceResult) string {
	tokens := make([]string, 0, len(b.Tokens))
	for _, t := range b.Tokens {
		tokens = append(tokens, fmt.Sprintf("%s/%s/%d/%d", t.TokenProgram, t.Mint, t.Decimals, t.AmountRaw))
	}
	slices.Sort(tokens)
	data, _ := json.Marshal([]any{"wallet-removal-v1", w.ID, w.PublicKey, w.Policy.PolicyHash, ComputeConnectionsHash(w.Connections), w.RPC.GenesisHash, w.RPC.Version, w.RPC.UsingDefaultRPC, b.Lamports, tokens})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Count only exports for this incarnation of the key. Older installations
// could assign the same wallet ID to another key after deletion.
func (s *Service) removalEvidence(ctx context.Context, w WalletPublic, b BalanceResult) (BalanceResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return BalanceResult{}, errors.New("custody store closed")
	}
	current, err := s.getWalletLocked(ctx, w.ID)
	if err != nil {
		return BalanceResult{}, err
	}
	if current.PublicKey != w.PublicKey || current.RPC != w.RPC || current.Policy.PolicyHash != w.Policy.PolicyHash || s.hasUnresolvedBroadcastLocked(ctx, w.ID) {
		return BalanceResult{}, ErrAmbiguousState
	}
	if w.Custody != CustodyNativeSigner {
		return b, nil
	}
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS(
        SELECT 1 FROM audit_log WHERE rowid > COALESCE((
            SELECT MAX(rowid) FROM audit_log WHERE wallet_id=? AND json_extract(payload_json,'$.action')='wallet_created'
        ),0) AND ((wallet_id=? AND json_extract(payload_json,'$.action')='encrypted_recovery_exported')
         OR (?<>'' AND wallet_id=? AND json_extract(payload_json,'$.action')='hd_root_recovery_exported'))
    )`, w.ID, w.ID, w.HDRootID, w.HDRootID).Scan(&b.RecoveryExported)
	if err != nil {
		return BalanceResult{}, err
	}
	if b.RecoveryExported {
		b.RemovalDigest = removalFingerprint(w, b)
	}
	return b, nil
}
