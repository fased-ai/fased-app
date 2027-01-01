package core

import (
	"context"

	"github.com/fased-ai/fased-app/internal/backup"
)

// enrollPaperPair is the offline filesystem step only. Keep it out of the
// normal installer until the owner cutover can independently exclude older
// copies. Never infer permission from a successful local ledger inspection.
func enrollPaperPair(ctx context.Context, dir, signer, path, coreIdentity, vaultIdentity string) error {
	return enrollReviewedPair(ctx, dir, signer, path, coreIdentity, vaultIdentity, "")
}

// Do not compute review from the candidate. It must come from a separately
// verified historical disposition, supplied by the offline operator.
func enrollReviewedPair(ctx context.Context, dir, signer, path, coreIdentity, vaultIdentity, review string) error {
	return backup.EnrollPaperPair(ctx, dir, signer, path, coreIdentity, vaultIdentity, review, checkEnrollmentLedgers)
}
