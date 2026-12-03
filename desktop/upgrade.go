package main

import (
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/bundle"
	"github.com/fased-ai/fased-app/internal/localinstall"
)

func parseCanonicalSemver(raw string) ([3]uint64, bool) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if idx := strings.IndexAny(trimmed, "-+"); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 {
		return [3]uint64{}, false
	}
	var out [3]uint64
	for i, part := range parts {
		v, err := strconv.ParseUint(part, 10, 20)
		if err != nil || strconv.FormatUint(v, 10) != part {
			return [3]uint64{}, false
		}
		out[i] = v
	}
	if out == ([3]uint64{0, 0, 0}) {
		return [3]uint64{}, false
	}
	return out, true
}

// shouldAutoUpgradeDesktopBundle decides whether a bundle.Verify-validated desktop
// package (signed or UnsignedEngineering) should upgrade the installed local service.
func shouldAutoUpgradeDesktopBundle(installed localinstall.Manifest, pkg bundle.Manifest) bool {
	if !pkg.Desktop {
		return false
	}
	pkgEngine := strings.TrimSpace(pkg.Files[localinstall.EngineName()].SHA256)
	if pkgEngine == "" || installed.Files[localinstall.EngineName()] == pkgEngine {
		return false
	}
	cur, okCur := parseCanonicalSemver(installed.Version)
	nxt, okNxt := parseCanonicalSemver(pkg.Version)
	if okCur && okNxt {
		for i := 0; i < 3; i++ {
			if nxt[i] != cur[i] {
				return nxt[i] > cur[i]
			}
		}
	}
	return true
}
