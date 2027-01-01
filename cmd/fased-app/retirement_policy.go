package main

import (
	"crypto/sha256"
	"crypto/sha512"
	"debug/buildinfo"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type engineHashes struct{ sha256, sha512 string }

// Read artifacts without executing them. RPM and non-RPM trust sources may
// select different digest lengths for the same bytes.
func readEngineHashes(path string) (engineHashes, error) {
	var empty engineHashes
	real, e := filepath.EvalSymlinks(path)
	if e != nil || !filepath.IsAbs(path) || real != path {
		return empty, errors.New("expected a real absolute engine path")
	}
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() {
		return empty, errors.New("expected a regular engine file")
	}
	f, e := os.Open(path)
	if e != nil {
		return empty, e
	}
	defer f.Close()
	info, e := buildinfo.Read(f)
	if e != nil || info.Path != "github.com/fased-ai/fased-app/cmd/fased-app" {
		return empty, errors.New("expected a Fased engine")
	}
	a, b := sha256.New(), sha512.New()
	n, e := io.Copy(io.MultiWriter(a, b), f)
	if e != nil {
		return empty, e
	}
	held, herr := f.Stat()
	after, e := os.Lstat(path)
	if e != nil || herr != nil || !os.SameFile(st, held) || !os.SameFile(st, after) || n != st.Size() || n != held.Size() || !st.ModTime().Equal(held.ModTime()) {
		return empty, errors.New("engine changed during policy review")
	}
	return engineHashes{fmt.Sprintf("%x", a.Sum(nil)), fmt.Sprintf("%x", b.Sum(nil))}, nil
}

// Emit a deny-only fragment after validating the entire inventory. Never
// change host policy, or give a replacement engine an implicit allow rule.
func retirementPolicy(args []string, out, errOut io.Writer, read func(string) (engineHashes, error), self string) error {
	f := flag.NewFlagSet("backup retirement-policy", flag.ContinueOnError)
	f.SetOutput(errOut)
	keep := map[string]bool{}
	seen := map[string]bool{}
	var deny []engineHashes
	f.Func("keep-engine", "protected engine path", func(path string) error {
		h, e := read(path)
		if e != nil {
			return e
		}
		keep[h.sha256] = true
		return nil
	})
	f.Func("deny-engine", "trusted lowercase SHA-256=engine path", func(arg string) error {
		pin, path, ok := strings.Cut(arg, "=")
		if !ok || len(pin) != 64 {
			return errors.New("expected SHA-256=path")
		}
		h, e := read(path)
		if e != nil {
			return e
		}
		if h.sha256 != pin {
			return errors.New("engine digest mismatch")
		}
		if !seen[pin] {
			deny = append(deny, h)
			seen[pin] = true
		}
		return nil
	})
	if e := f.Parse(args); e != nil {
		return e
	}
	if f.NArg() != 0 || len(keep) == 0 || len(deny) == 0 {
		return errors.New("require a protected engine and at least one retired engine")
	}
	running, e := read(self)
	if e != nil {
		return e
	}
	keep[running.sha256] = true
	var rules strings.Builder
	for _, h := range deny {
		if keep[h.sha256] {
			return errors.New("retired digest matches a protected engine, no rules emitted")
		}
		for _, hash := range []string{h.sha256, h.sha512} {
			fmt.Fprintf(&rules, "deny_audit perm=execute all : filehash=%s\n", hash)
		}
	}
	_, e = io.WriteString(out, rules.String())
	return e
}
