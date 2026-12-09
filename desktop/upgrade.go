package main

import (
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/bundle"
	"github.com/fased-ai/fased-app/internal/localinstall"
)

func parseCanonicalSemver(raw string) ([3]uint64, bool, bool) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if idx := strings.IndexByte(trimmed, '+'); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	prerelease := false
	if idx := strings.IndexByte(trimmed, '-'); idx >= 0 {
		prerelease = strings.TrimSpace(trimmed[idx+1:]) != ""
		trimmed = trimmed[:idx]
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 {
		return [3]uint64{}, false, false
	}
	var out [3]uint64
	for i, part := range parts {
		v, err := strconv.ParseUint(part, 10, 20)
		if err != nil || strconv.FormatUint(v, 10) != part {
			return [3]uint64{}, false, false
		}
		out[i] = v
	}
	if out == ([3]uint64{0, 0, 0}) {
		return [3]uint64{}, false, false
	}
	return out, prerelease, true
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
	cur, curPre, okCur := parseCanonicalSemver(installed.Version)
	nxt, nxtPre, okNxt := parseCanonicalSemver(pkg.Version)
	if okCur && okNxt {
		for i := 0; i < 3; i++ {
			if nxt[i] != cur[i] {
				return nxt[i] > cur[i]
			}
		}
		// Never downgrade stable X.Y.Z to a prerelease X.Y.Z-rc1; allow prerelease -> stable.
		if !curPre && nxtPre {
			return false
		}
		if curPre && !nxtPre {
			return true
		}
	}
	return true
}
