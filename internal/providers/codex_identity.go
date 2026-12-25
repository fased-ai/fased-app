package providers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

// Read the active login only. Do not request a token refresh, enumerate emails
// into the UI, or infer ownership from a plan, model list or directory.
func (r OsCLIRunner) CodexIdentity(ctx context.Context, binary, home string) (string, string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	path, err := resolveCLIBinary(r, cliProviderCredential{Binary: "codex", BinaryPath: binary})
	if err != nil {
		return "", ""
	}
	session, err := spawnCodexAppServerSession(r, codexAppServerKey{binPath: path}, 0, nil, cliConfigEnvWithShadow("openai", "codex", home, ""))
	if err != nil {
		return "", ""
	}
	defer session.close()
	if session.initializeCapabilities(ctx, true) != nil {
		return "", ""
	}
	res, err := session.call(ctx, "accountSession/list", map[string]bool{"refreshWorkspaceMetadata": false}, nil)
	if err != nil || res.Error != nil {
		return "", ""
	}
	return activeCodexIdentity(res.Result)
}

func activeCodexIdentity(raw []byte) (string, string) {
	var list struct {
		ActiveSessionID string
		Sessions        []struct{ SessionID, UserID, SelectedWorkspaceAccountID string }
	}
	if json.Unmarshal(raw, &list) != nil || list.ActiveSessionID == "" {
		return "", ""
	}
	var user, workspace string
	for _, s := range list.Sessions {
		if s.SessionID != list.ActiveSessionID {
			continue
		}
		if user != "" || s.UserID == "" || s.SelectedWorkspaceAccountID == "" {
			return "", ""
		}
		user, workspace = s.UserID, s.SelectedWorkspaceAccountID
	}
	return user, workspace
}

type codexIdentifier interface {
	CodexIdentity(context.Context, string, string) (string, string)
}

func (s *Connections) codexIdentity(ctx context.Context, c cliProviderCredential) string {
	r, ok := s.cliRunner().(codexIdentifier)
	if !ok || c.ShadowHome != "" || c.LaunchArgs != "" {
		return ""
	}
	user, workspace := r.CodexIdentity(ctx, c.BinaryPath, c.ConfigDir)
	if user == "" || workspace == "" {
		return ""
	}
	raw, _ := json.Marshal([]string{"openai", "codex", s.InstanceID(), user, workspace})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Snapshot unlocked bindings before probing legacy runtimes. No subprocess
// runs under the vault mutex or inside the writer transaction.
type loginBinding struct {
	credential cliProviderCredential
	digest     [32]byte
}

func (s *Connections) codexBindings(ctx context.Context, ref string) map[string]loginBinding {
	bindings := map[string]loginBinding{}
	s.State.Mu.Lock()
	for id, a := range s.State.Accounts {
		if a == nil || ref != "" && id != ref || !a.osProtected && a.Expires <= s.Now().Unix() {
			continue
		}
		if c, ok := ParseCLIProviderCredential(a.Key); ok && c.Binary == "codex" {
			bindings[id] = loginBinding{c, a.digest}
		}
	}
	s.State.Mu.Unlock()
	for id, b := range bindings {
		if b.credential.Identity == "" {
			b.credential.Identity = s.codexIdentity(ctx, b.credential)
			bindings[id] = b
		}
	}
	return bindings
}

var errIdentityUnknown = errors.New("Could not verify the ChatGPT account and workspace. Unlock saved connections and try again.")

func (s *Connections) matchCodex(col AiVaultCollection, bindings map[string]loginBinding, identity, ref string) (string, error) {
	match := ""
	for _, a := range col.Accounts {
		if a.Mode != "cli" || a.Provider != "openai" || ref != "" && a.Ref != ref {
			continue
		}
		b, ok := bindings[a.Ref]
		state := s.State.Accounts[a.Ref]
		raw, _ := json.Marshal(a)
		if !ok || state == nil || len(state.Key) == 0 || !state.osProtected && state.Expires <= s.Now().Unix() || b.digest != state.digest || b.digest != sha256.Sum256(raw) || b.credential.Identity == "" || identity == "" {
			return "", errIdentityUnknown
		}
		if b.credential.Identity != identity {
			continue
		}
		if match != "" {
			return "", errors.New("Several saved connections match. Select one and choose Reconnect.")
		}
		if a.Disabled || state.planPaused {
			return "", errors.New("This account is disabled or paused. Review it before reconnecting.")
		}
		match = a.Ref
	}
	if ref != "" && match != ref {
		return "", errors.New("Different ChatGPT account or workspace. Use Add another account.")
	}
	return match, nil
}
