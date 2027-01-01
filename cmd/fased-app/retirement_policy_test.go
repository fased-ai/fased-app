//go:build linux

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRetirementPolicy(t *testing.T) {
	a, b, c := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	ids := map[string]engineHashes{"current": {a, a + a}, "prior": {b, b + b}, "alias": {b, b + b}, "another": {c, c + c}}
	read := func(p string) (engineHashes, error) {
		if h, ok := ids[p]; ok {
			return h, nil
		}
		return engineHashes{}, os.ErrNotExist
	}
	base := []string{"--keep-engine", "current", "--deny-engine", b + "=prior"}
	for _, args := range [][]string{nil, []string{"--keep-engine", "another", "--deny-engine", a + "=current"}, base[:2], base[2:], append(base, "--keep-engine", "alias"), append(base, "--deny-engine", a+"=current"), append(base, "--deny-engine", b+"=another"), append(base, "--deny-engine", c+"=unknown"), append(base, "--deny-engine", c+"\nallow perm=any all : all=another"), append(base, "--keep-engine", "unknown"), append(base, "extra")} {
		var out bytes.Buffer
		if err := retirementPolicy(args, &out, io.Discard, read, "current"); err == nil || out.Len() != 0 {
			t.Fatalf("unsafe partial output %q %v", out.String(), err)
		}
	}
	var out bytes.Buffer
	if err := retirementPolicy(append(base, "--deny-engine", b+"=alias", "--deny-engine", c+"=another"), &out, io.Discard, read, "current"); err != nil {
		t.Fatal(err)
	}
	var want string
	for _, h := range []string{b, b + b, c, c + c} {
		want += "deny_audit perm=execute all : filehash=" + h + "\n"
	}
	if out.String() != want {
		t.Fatal(out.String())
	}
}
func TestRetirementPolicyFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "engine")
	if err := os.WriteFile(p, []byte("other app"), 0700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := run([]string{"backup", "retirement-policy", "--keep-engine", p, "--deny-engine", strings.Repeat("0", 64) + "=" + p}, nil, &out, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "Fased engine") || out.Len() != 0 {
		t.Fatal(err, out.String())
	}
}
