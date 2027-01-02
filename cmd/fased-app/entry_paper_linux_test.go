//go:build fased_paper_pair && !fasedqa8

package main

import (
	"io"
	"os"
	"testing"
)

func TestPairedEntrypoint(t *testing.T) {
	root := t.TempDir()
	for _, slot := range []string{"primary", "rollback"} {
		for _, args := range [][]string{
			{"serve"}, {"signer-daemon"}, {"update"}, {"wallet"}, {"open"},
			{"paper-core", root, root + "/a", root + "/b", "127.0.0.1:7331", "1"},
			{"paper-core", root, root + "/a", root + "/b", "127.0.0.1:7331", "1", "--execution-profile=testnet"},
			{"paper-core", root, root + "/a", root + "/b", "0.0.0.0:7331", "1"},
			{"paper-signer", root, root + "/a", root + "/b", "6", "--allow-mainnet-custody"},
			{"paper-signer", root, root + "/a", root + "/b", "6"},
		} {
			if err := paperEntry(args, slot); err == nil {
				t.Fatal(slot, args)
			}
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatal("unpaired profile changed", err)
	}
}

func TestOrdinaryLauncherCannotAdoptPair(t *testing.T) {
	root := t.TempDir()
	vault := root + "/signer-vault"
	if e := os.Mkdir(vault, 0700); e != nil {
		t.Fatal(e)
	}
	for _, dir := range []string{root, vault} {
		if e := os.WriteFile(dir+"/paper.authority", []byte(root+"/authority\n"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for _, args := range [][]string{
		{"serve", "--data-dir", root, "--forbid-live-custody", "--custody-socket", root + "/app", "--custody-owner-socket", root + "/owner"},
		{"signer-daemon", "--data-dir", root, "--socket", root + "/app", "--owner-socket", root + "/owner", "--require-os-kek", "--require-owner-auth", "--forbid-mainnet-custody"},
	} {
		if err := run(args, nil, io.Discard, io.Discard); err == nil {
			t.Fatal("ordinary launcher admitted")
		}
	}
	for _, file := range []string{root + "/instance.lock", vault + "/signer.lock", root + "/authority", root + "/core.sqlite", vault + "/custody.sqlite"} {
		if _, err := os.Lstat(file); !os.IsNotExist(err) {
			t.Fatal("unexpected creation", file)
		}
	}
}
