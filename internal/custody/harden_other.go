//go:build !linux && !darwin && !windows

package custody

// HardenProcessMemory is a no-op on platforms without native process memory hardening.
func HardenProcessMemory() error {
	return nil
}
