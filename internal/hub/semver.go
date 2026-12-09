package hub

import (
	"errors"
	"strconv"
	"strings"
)

// Semver represents a parsed semantic version (major.minor.patch[-pre]).
type Semver struct {
	Major int
	Minor int
	Patch int
	Pre   string
}

// ParseSemver parses v?major.minor.patch[-prerelease] strictly.
func ParseSemver(raw string) (Semver, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if s == "" {
		return Semver{}, errors.New("empty semver")
	}
	var pre string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = strings.TrimSpace(s[idx+1:])
		if pre == "" {
			return Semver{}, errors.New("empty semver prerelease")
		}
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Semver{}, errors.New("semver must have major.minor.patch")
	}
	nums := make([]int, 3)
	for i, p := range parts {
		if p == "" {
			return Semver{}, errors.New("empty semver component")
		}
		for j := 0; j < len(p); j++ {
			if p[j] < '0' || p[j] > '9' {
				return Semver{}, errors.New("non-numeric semver component")
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return Semver{}, errors.New("invalid semver integer")
		}
		nums[i] = n
	}
	return Semver{
		Major: nums[0],
		Minor: nums[1],
		Patch: nums[2],
		Pre:   pre,
	}, nil
}

// CompareSemver returns -1 if a < b, 0 if equal, +1 if a > b.
func CompareSemver(aRaw, bRaw string) (int, error) {
	a, err := ParseSemver(aRaw)
	if err != nil {
		return 0, err
	}
	b, err := ParseSemver(bRaw)
	if err != nil {
		return 0, err
	}
	if a.Major != b.Major {
		if a.Major < b.Major {
			return -1, nil
		}
		return 1, nil
	}
	if a.Minor != b.Minor {
		if a.Minor < b.Minor {
			return -1, nil
		}
		return 1, nil
	}
	if a.Patch != b.Patch {
		if a.Patch < b.Patch {
			return -1, nil
		}
		return 1, nil
	}
	if a.Pre == b.Pre {
		return 0, nil
	}
	// Release > prerelease.
	if a.Pre == "" {
		return 1, nil
	}
	if b.Pre == "" {
		return -1, nil
	}
	return comparePre(a.Pre, b.Pre), nil
}

func comparePre(a, b string) int {
	ap := strings.Split(a, ".")
	bp := strings.Split(b, ".")
	limit := len(ap)
	if len(bp) < limit {
		limit = len(bp)
	}
	for i := 0; i < limit; i++ {
		if ap[i] == bp[i] {
			continue
		}
		an, aNum := tryDigits(ap[i])
		bn, bNum := tryDigits(bp[i])
		if aNum && bNum {
			if an < bn {
				return -1
			}
			return 1
		}
		if aNum && !bNum {
			return -1
		}
		if !aNum && bNum {
			return 1
		}
		if ap[i] < bp[i] {
			return -1
		}
		return 1
	}
	if len(ap) < len(bp) {
		return -1
	}
	if len(ap) > len(bp) {
		return 1
	}
	return 0
}

func tryDigits(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

func splitDiffLines(raw string) []string {
	if raw == "" {
		return nil
	}
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// ComputeLineDiff builds a line-by-line unified diff between oldText and newText.
func ComputeLineDiff(oldText, newText string) ([]DiffLine, int, int) {
	oldLines := splitDiffLines(oldText)
	newLines := splitDiffLines(newText)
	n := len(oldLines)
	m := len(newLines)
	if n == 0 && m == 0 {
		return []DiffLine{}, 0, 0
	}
	// Bound DP memory on huge files (> 1200 lines) with direct replacement view.
	if n*m > 600*600 {
		out := make([]DiffLine, 0, n+m)
		for i, line := range oldLines {
			out = append(out, DiffLine{Kind: "del", OldLine: i + 1, Text: line})
		}
		for j, line := range newLines {
			out = append(out, DiffLine{Kind: "add", NewLine: j + 1, Text: line})
		}
		return out, m, n
	}

	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if oldLines[i] == newLines[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	out := make([]DiffLine, 0, n+m)
	additions := 0
	deletions := 0
	i, j := 0, 0
	for i < n && j < m {
		if oldLines[i] == newLines[j] {
			out = append(out, DiffLine{Kind: "ctx", OldLine: i + 1, NewLine: j + 1, Text: oldLines[i]})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			out = append(out, DiffLine{Kind: "del", OldLine: i + 1, Text: oldLines[i]})
			deletions++
			i++
		} else {
			out = append(out, DiffLine{Kind: "add", NewLine: j + 1, Text: newLines[j]})
			additions++
			j++
		}
	}
	for i < n {
		out = append(out, DiffLine{Kind: "del", OldLine: i + 1, Text: oldLines[i]})
		deletions++
		i++
	}
	for j < m {
		out = append(out, DiffLine{Kind: "add", NewLine: j + 1, Text: newLines[j]})
		additions++
		j++
	}
	return out, additions, deletions
}
