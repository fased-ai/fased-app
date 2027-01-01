//go:build !linux

package localinstall

import "context"

func localProtection(context.Context, Paths, Options) error { return nil }

func checkUpgradeBackup(context.Context, Paths, func(context.Context) (string, error)) error {
	return nil
}
