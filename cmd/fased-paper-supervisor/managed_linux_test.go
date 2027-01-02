package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestManagedRestart(t *testing.T) {
	root := t.TempDir()
	b := binding{root + "/core", root + "/vault", root + "/authority/state", ""}
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	put := func(path, body string) {
		t.Helper()
		must(os.MkdirAll(filepath.Dir(path), 0700))
		must(os.WriteFile(path, []byte(body), 0600))
	}
	for _, f := range []string{"core/core.sqlite", "vault/custody.sqlite", "core/tasks/tasks.sqlite", "core/trade/trade.sqlite", "core/automation/automation.sqlite", "core/agents.sqlite", "core/predictions/polymarket.sqlite", "core/.paper-locks/instance.lock", "vault/.paper-locks/signer.lock"} {
		put(root+"/"+f, "synthetic")
	}
	for _, p := range []string{b.core, b.vault} {
		put(p+"/paper.authority", b.authority+"\n")
	}
	epoch := func(n int) { put(b.authority, fmt.Sprintf("header\n%020d\n", n)) }
	epoch(0)
	var e error
	b.pin, e = b.fingerprint()
	must(e)
	args := []string{"--managed", b.core, "/app", "/owner", "127.0.0.1:7777", "instance", b.vault, b.authority, b.pin}
	blocked := func() {
		t.Helper()
		if _, _, e := managed(args, ""); e == nil {
			t.Fatal("unapproved restart")
		}
	}
	blocked()
	put(b.authority+".ready", "0 "+b.pin+"\n")
	_, a, e := managed(args, "")
	must(e)
	if a[5] != "0" {
		t.Fatal("not initial")
	}
	epoch(1)
	blocked()
	must(b.advance(1))
	if b.advance(1) == nil {
		t.Fatal("replayed approval")
	}
	_, a, e = managed(args, "")
	must(e)
	if a[5] != "1" {
		t.Fatal("wrong prior")
	}
	epoch(0)
	blocked()
	epoch(2)
	blocked()
	epoch(1)
	db := b.core + "/trade/trade.sqlite"
	must(os.Rename(db, db+".old"))
	put(db, "synthetic")
	blocked()
	must(os.Rename(db+".old", db))
	_, _, e = managed(args, "")
	must(e)
	must(os.Rename(b.authority, b.authority+".old"))
	epoch(1)
	blocked()
}
