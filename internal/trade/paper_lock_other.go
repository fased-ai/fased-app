//go:build !linux

package trade

// Non-Linux builds support only the original in-process worker handoff.
func lockPaperRoot(string) (func() error, error) { return func() error { return nil }, nil }
