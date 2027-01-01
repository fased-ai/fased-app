package core

import (
	"context"

	"github.com/fased-ai/fased-app/internal/backup"
)

type RetirementInventory = backup.RetirementInventory

func CheckSourceActive(dir string) error        { return backup.CheckSourceActive(dir) }
func RetireSource(dir string) error             { return backup.RetireSource(dir) }
func RetireSourcePair(dir, signer string) error { return backup.RetireSourcePair(dir, signer) }
func RetireLocalSources(dir, signer string, copies, signerCopies []string) error {
	return backup.RetireLocalSources(dir, signer, copies, signerCopies)
}
func RetireReviewedSources(dir, signer string, copies, signerCopies []string, root, expected string) error {
	return backup.RetireReviewedSources(dir, signer, copies, signerCopies, root, expected)
}
func DiscoverRetirement(dir, signer, root string) (RetirementInventory, error) {
	return backup.DiscoverRetirement(dir, signer, root)
}
func ReserveRetiredCopy(dest string) error                { return backup.ReserveRetiredCopy(dest) }
func RetireBinary(path, expected string) error            { return backup.RetireBinary(path, expected) }
func offlineLock(dir, name string) (*InstanceLock, error) { return backup.OfflineLock(dir, name) }
func checkColdFinancialWAL(ctx context.Context, dir string) error {
	return backup.CheckColdFinancialWAL(ctx, dir)
}

var financialSQLitePaths = backup.FinancialPaths()
