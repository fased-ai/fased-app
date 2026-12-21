package core

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestAIAccountsPreserveLegacyAssignmentAndIsolation(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	a := saveTestConnection(t, s)
	env, err := s.AI.ReadAIVault()
	if err != nil {
		t.Fatal(err)
	}
	// A genuine old envelope remains readable, unchanged when adding an account.
	if err = WritePrivateJSON(s.AI.AiVaultPath(), env); err != nil {
		t.Fatal(err)
	}
	original, _ := json.Marshal(env)
	b, err := s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "add", Name: "Research", Key: "fased-test-second-disposable-key", Passphrase: testVaultPassword})
	if err != nil || b.Ref == a.Ref || b.Locked {
		t.Fatal(b, err)
	}
	got, err := s.AI.ReadAIVault(a.Ref)
	if err != nil {
		t.Fatal(err)
	}
	retained, _ := json.Marshal(got)
	if !bytes.Equal(original, retained) {
		t.Fatal("legacy envelope changed")
	}
	view, err := s.AI.AIConnection()
	if err != nil || view.Ref != a.Ref || len(view.Connections) != 2 {
		t.Fatal("default changed", view, err)
	}
	raw, _ := os.ReadFile(s.AI.AiVaultPath())
	if bytes.Contains(raw, []byte(testAPIKey)) || bytes.Contains(raw, []byte("fased-test-second-disposable-key")) {
		t.Fatal("plaintext key")
	}
	if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "lock", Ref: b.Ref}); err != nil {
		t.Fatal(err)
	}
	if !s.AI.AiConnectionValid(a.Ref) || s.AI.AiConnectionValid(b.Ref) {
		t.Fatal("lock crossed accounts")
	}
	if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "unlock", Ref: b.Ref, Passphrase: "incorrect-password-long"}); err == nil {
		t.Fatal("wrong passphrase accepted")
	}
	if !s.AI.AiConnectionValid(a.Ref) {
		t.Fatal("failed unlock changed other account")
	}
	if _, err = s.AI.ChangeAIConnection(t.Context(), AIConnectionCommand{Action: "remove", Ref: b.Ref, Passphrase: testVaultPassword}); err != nil {
		t.Fatal(err)
	}
	if s.AI.AiConnectionValid(b.Ref) || !s.AI.AiConnectionValid(a.Ref) {
		t.Fatal("removed account fell back")
	}
	s.AI.LockAIConnection()
	if s.AI.AiConnectionValid(a.Ref) {
		t.Fatal("global lock missed account")
	}
}
