package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestHealth(t *testing.T) {
	pin := fmt.Sprintf("%x", sha256.Sum256([]byte("this")))
	yes, no := true, false
	r := report{"ok", "this", map[string]*bool{"restartReady": &yes, "workersHealthy": &yes, "protectedSigner": &yes, "walletSigner": &no, "financialExecution": &no}}
	if !r.ready(pin) || r.ready("other") {
		t.Fatal("identity")
	}
	for k, b := range r.Capabilities {
		v := !*b
		r.Capabilities[k] = &v
		if r.ready(pin) {
			t.Fatal(k)
		}
		r.Capabilities[k] = nil
		if r.ready(pin) {
			t.Fatal("missing", k)
		}
		r.Capabilities[k] = b
	}
}
func TestExit(t *testing.T) {
	for _, s := range []string{"exit 0", "exit 1", "kill -TERM $$", "kill -KILL $$"} {
		err := exec.Command("/bin/sh", "-c", s).Run()
		if promote(err, time.Second) != (s == "kill -KILL $$") || promote(err, 10*time.Second) {
			t.Fatal(s)
		}
	}
}
func TestPinnedImage(t *testing.T) {
	path := t.TempDir() + "/primary"
	if e := os.WriteFile(path, []byte("image"), 0500); e != nil {
		t.Fatal(e)
	}
	pin := fmt.Sprintf("%x", sha256.Sum256([]byte("image")))
	f, e := image(path, pin)
	if e != nil {
		t.Fatal(e)
	}
	f.Close()
	if _, e = image(path, "other"); e == nil {
		t.Fatal("unverified")
	}
	if e = os.Link(path, path+"2"); e != nil {
		t.Fatal(e)
	}
	if _, e = image(path, pin); e == nil {
		t.Fatal("aliased")
	}
}
