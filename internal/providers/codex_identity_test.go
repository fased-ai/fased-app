package providers

import (
	"os"
	"testing"
)

func TestCodexIdentityActiveOnly(t *testing.T) {
	for _, s := range []string{
		`{}`, `{"activeSessionId":"a","sessions":[{"sessionId":"b","userId":"u","selectedWorkspaceAccountId":"w"}]}`,
		`{"activeSessionId":"a","sessions":[{"sessionId":"a","userId":"u"}]}`,
		`{"activeSessionId":"a","sessions":[{"sessionId":"a","userId":"u","selectedWorkspaceAccountId":"w"},{"sessionId":"a","userId":"v","selectedWorkspaceAccountId":"w"}]}`,
	} {
		if u, w := activeCodexIdentity([]byte(s)); u != "" || w != "" {
			t.Fatal("accepted missing or ambiguous identity")
		}
	}
	u, w := activeCodexIdentity([]byte(`{"activeSessionId":"a","sessions":[{"sessionId":"b","userId":"other","selectedWorkspaceAccountId":"w"},{"sessionId":"a","userId":"u","selectedWorkspaceAccountId":"w"}]}`))
	if u != "u" || w != "w" {
		t.Fatal("wrong active account")
	}
}

func TestCodexIdentityInstalled(t *testing.T) {
	home := os.Getenv("FASED_TEST_CODEX_IDENTITY_HOME")
	if home == "" {
		t.Skip("requires an explicitly selected signed-in local account")
	}
	u, w := (OsCLIRunner{}).CodexIdentity(t.Context(), "", home)
	if u == "" || w == "" {
		t.Fatal("could not identify the installed account")
	}
}
