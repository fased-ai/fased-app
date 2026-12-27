package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/tailnet"
)

const RemoteOwnerStateSchema = 38
const remoteOwnerFeature = "remote-device-owner-v1"

var remoteOwnerSalt = []byte("fased-tail-owner-v1")

type remoteIdentityKey struct{}

func readRemoteOwner(ctx context.Context, r snapshotReader) (tailnet.Owner, error) {
	var version int
	if err := r.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return tailnet.Owner{}, err
	}
	if version < RemoteOwnerStateSchema {
		return tailnet.Owner{}, nil
	}
	var data string
	if err := r.QueryRowContext(ctx, "SELECT document FROM remote_owner WHERE id=1").Scan(&data); err != nil {
		return tailnet.Owner{}, err
	}
	var owner tailnet.Owner
	if json.Unmarshal([]byte(data), &owner) != nil || !owner.Valid() {
		return tailnet.Owner{}, errors.New("Remote owner recovery required")
	}
	return owner, nil
}

func writeRemoteOwner(ctx context.Context, tx *sql.Tx, owner tailnet.Owner) error {
	document, err := json.Marshal(owner)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO remote_owner VALUES(1,?) ON CONFLICT(id) DO UPDATE SET document=excluded.document", string(document))
	return err
}

func createRemoteOwner(ctx context.Context, tx *sql.Tx, id tailnet.Identity) error {
	if _, err := tx.ExecContext(ctx, `CREATE TABLE remote_owner(id INTEGER PRIMARY KEY CHECK(id=1),document TEXT NOT NULL); CREATE TABLE remote_sessions(token_hash TEXT PRIMARY KEY REFERENCES sessions(token_hash) ON DELETE CASCADE,node_id TEXT NOT NULL); PRAGMA user_version=38;`); err != nil {
		return err
	}
	return writeRemoteOwner(ctx, tx, tailnet.Owner{UserID: id.UserID, Devices: []tailnet.Identity{id}})
}

// Called under authMu in the password transaction. Only the verified, paired
// node keeping its own active session may initialize an empty device registry.
func (s *Store) enrollPairedOwnerLocked(ctx context.Context, tx *sql.Tx, hash string) error {
	id, ok := ctx.Value(remoteIdentityKey{}).(tailnet.Identity)
	if !ok {
		return nil
	}
	owner, err := readRemoteOwner(ctx, tx)
	if err != nil || owner.UserID != 0 {
		return err
	}
	if !id.Valid() || !s.matchPairedSessionNodeLocked(hash, id.NodeID) {
		return ErrUnauthorized
	}
	if err = createRemoteOwner(ctx, tx, id); err != nil {
		return err
	}
	if !s.sessions.Current(ctx, tx, hash, s.now().Unix()) {
		return ErrUnauthorized
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO remote_sessions(token_hash,node_id) VALUES(?,?)", hash, id.NodeID)
	return err
}

// First enrollment requires the protected initial handoff or the existing
// owner's authenticated session. A tailnet login alone cannot claim an instance.
// Old password hashes and session rows are never rewritten or deleted.
func (s *Store) remoteSession(ctx context.Context, id tailnet.Identity, code, existing string) (string, error) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if !id.Valid() {
		return "", ErrUnauthorized
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	owner, err := readRemoteOwner(ctx, tx)
	if err != nil {
		return "", err
	}
	if owner.UserID == 0 {
		var hash string
		var expires int64
		var password []byte
		if err = tx.QueryRowContext(ctx, "SELECT COALESCE(claim_hash,''),COALESCE(claim_expires,0),password_hash FROM instance WHERE id=1").Scan(&hash, &expires, &password); err != nil {
			return "", err
		}
		if password == nil {
			expected := remoteClaimScope(id) + tokenHash(code)
			// Plain old-format claims are retained only for authenticated legacy readers;
			// the new Remote wizard always issues a device-bound initial handoff.
			if len(code) != 43 || expires <= s.now().Unix() || !auth.ConstantTimeEqual([]byte(hash), []byte(expected)) {
				return "", ErrUnauthorized
			}
		} else {
			if existing == "" || !s.sessions.Current(ctx, tx, tokenHash(existing), s.now().Unix()) {
				return "", ErrUnauthorized
			}
		}
		if err = createRemoteOwner(ctx, tx, id); err != nil {
			return "", err
		}
		if password == nil {
			if _, err = claimPasswordlessOwner(ctx, tx, remoteOwnerSalt); err != nil {
				return "", err
			}
		}
	} else if !owner.Allows(id) {
		hash := tokenHash(code)
		if owner.Reenroll {
			hash = remoteClaimScope(id) + hash
		}
		if len(code) != 43 || !owner.Enroll(id, hash, s.now().Unix()) {
			return "", ErrUnauthorized
		}
		if err = writeRemoteOwner(ctx, tx, owner); err != nil {
			return "", err
		}
	}
	return s.commitSession(ctx, tx, id.NodeID)
}

func (h *HTTPHandler) ownerSession(r *http.Request, token string) bool {
	if !h.store.Session(r.Context(), token) {
		return false
	}
	ctx := r.Context()
	id, remote := ctx.Value(remoteIdentityKey{}).(tailnet.Identity)
	if !remote && ctx.Value(privateIPCKey{}) == true {
		return true
	}
	owner, err := readRemoteOwner(ctx, h.store.db)
	if err != nil || remote && !owner.AcceptsUser(id) {
		return false
	}
	hash := tokenHash(token)
	if owner.UserID != 0 {
		var node string
		err = h.store.db.QueryRowContext(ctx, "SELECT node_id FROM remote_sessions WHERE token_hash=?", hash).Scan(&node)
		if err == nil {
			return remote && owner.Allows(id) && node == id.NodeID
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false
		}
	}
	return !remote || h.store.matchPairedSessionNode(hash, id.NodeID)
}

func (s *Store) setRemoteSignedOut(nodeID string, signedOut bool) {
	if nodeID == "" {
		return
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if !signedOut {
		delete(s.remoteSignedOut, nodeID)
		return
	}
	if s.remoteSignedOut == nil {
		s.remoteSignedOut = map[string]bool{}
	}
	s.remoteSignedOut[nodeID] = true
}

func (s *Store) isRemoteSignedOut(nodeID string) bool {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	return s.remoteSignedOut[nodeID]
}

func (h *HTTPHandler) remoteOwnerAPI(w http.ResponseWriter, r *http.Request) {
	if !h.mutation(w, r) {
		return
	}
	id, ok := r.Context().Value(remoteIdentityKey{}).(tailnet.Identity)
	if !ok {
		writeError(w, 403, "Open Fased through Tailscale.")
		return
	}
	if !h.allowRate(r, "auth-remote", 20) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	var request struct {
		Code    string `json:"code"`
		Confirm bool   `json:"confirm"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	owner, err := readRemoteOwner(r.Context(), h.store.db)
	existing := h.session(r)
	if err != nil {
		writeError(w, 409, "Remote owner recovery required")
		return
	}
	if owner.UserID == 0 && h.store.Session(r.Context(), existing) && !h.csrf(w, r, existing) {
		return
	}
	if owner.Allows(id) && request.Code == "" && !request.Confirm && h.store.isRemoteSignedOut(id.NodeID) {
		writeError(w, 401, "Sign in again to reconnect.")
		return
	}
	token, err := h.store.remoteSession(r.Context(), id, request.Code, existing)
	if err != nil {
		writeError(w, 401, "Use an approved device or a setup link.")
		return
	}
	h.store.setRemoteSignedOut(id.NodeID, false)
	h.writeSessionResponse(w, r, token)
}

// Only the installed app-identity IPC may bind the previously verified
// Tailscale device. The browser cannot choose a different initial owner.
func (h *HTTPHandler) remotePackageSetupAPI(w http.ResponseWriter, r *http.Request) {
	if r.Context().Value(privateIPCKey{}) != true || r.Context().Value(remoteIdentityKey{}) != nil || !h.remoteIngress || h.instanceLocation != "remote" ||
		h.instanceOwnerKind != "custody" || h.instanceOwnerUID <= 0 || h.instanceOwnerUID != h.store.protectedOwnerUID {
		writeError(w, 403, "protected Remote setup required")
		return
	}
	if !h.mutation(w, r) {
		return
	}
	var request struct {
		Device tailnet.Identity `json:"device"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	device := request.Device
	if !device.Valid() {
		writeError(w, 400, "approved Remote device required")
		return
	}
	owner, err := readRemoteOwner(r.Context(), h.store.db)
	if err != nil {
		writeError(w, 409, "Remote owner recovery required")
		return
	}
	code := ""
	if owner.Reenroll {
		code, err = h.store.restoreDeviceCode(r.Context(), device)
		if err != nil {
			writeError(w, 403, "verified original owner required")
			return
		}
	} else if owner.UserID != 0 {
		if !owner.Allows(device) {
			writeError(w, 403, "the original Remote owner is required")
			return
		}
	} else {
		claim, e := h.store.IssueRemoteClaim(r.Context(), device)
		if errors.Is(e, ErrClaimed) {
			writeError(w, 409, "existing owner must be preserved")
			return
		}
		if e != nil {
			writeError(w, 409, "the original Remote device is required")
			return
		}
		code = claim.Code
	}
	writeJSON(w, 200, map[string]string{"instanceId": h.store.instanceID, "code": code})
}

func remoteProxyPeer(r *http.Request, publicHost string) (string, bool) {
	protos := r.Header.Values("X-Forwarded-Proto")
	hosts := r.Header.Values("X-Forwarded-Host")
	xff := r.Header.Values("X-Forwarded-For")
	if len(r.Header.Values("Tailscale-Funnel-Request")) != 0 || len(protos) != 1 || protos[0] != "https" || len(hosts) != 1 || hosts[0] != publicHost {
		return "", false
	}
	if len(xff) != 1 || xff[0] == "" || strings.Contains(xff[0], ",") {
		return "", false
	}
	return xff[0], true
}

// Only the separate root-peer Unix ingress may supply proxy identity. Loopback
// HTTP, private maintenance IPC and caller-provided headers grant no such role.
func (h *HTTPHandler) remoteProxy(resolve tailnet.Resolver) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !tailnet.Trusted(r) {
			writeError(w, 403, "Private Tailscale access required")
			return
		}
		peer, ok := remoteProxyPeer(r, h.publicHost)
		if !ok {
			writeError(w, 403, "Private client identity required")
			return
		}
		if r.URL.Path == "/api/v1/health" && r.Method == http.MethodGet && tailnet.PrivateAddress(peer) {
			copy := r.Clone(context.WithValue(r.Context(), remoteIdentityKey{}, tailnet.Identity{}))
			copy.Host = h.publicHost
			h.ServeHTTP(w, copy)
			return
		}
		id, err := resolve(r.Context(), peer)
		if err != nil {
			writeError(w, 403, "Connect your approved Tailscale device.")
			return
		}
		owner, err := readRemoteOwner(r.Context(), h.store.db)
		path := r.URL.Path
		setup := path == "/api/v1/auth/remote" || path == "/api/v1/auth/pair" || path == "/api/v1/auth/state" || !strings.HasPrefix(path, "/api/")
		if err != nil || path != "/api/v1/health" && owner.UserID != 0 && !owner.Allows(id) && !(setup && owner.AcceptsUser(id)) {
			writeError(w, 403, "This device is not approved.")
			return
		}
		// Unix Serve backends use Host: localhost. The daemon supplies the exact
		// external host separately; only restore it after verifying daemon provenance.
		copy := r.Clone(context.WithValue(r.Context(), remoteIdentityKey{}, id))
		copy.Host = h.publicHost
		h.ServeHTTP(w, copy)
	})
}

func (h *HTTPHandler) remoteDevicesAPI(w http.ResponseWriter, r *http.Request) {
	id, ok := r.Context().Value(remoteIdentityKey{}).(tailnet.Identity)
	token := h.session(r)
	if !ok || !h.ownerSession(r, token) {
		writeError(w, 403, "Use your approved device.")
		return
	}
	if r.Method == http.MethodGet {
		owner, err := readRemoteOwner(r.Context(), h.store.db)
		if err != nil {
			writeError(w, 500, "Device list unavailable")
			return
		}
		if owner.Devices == nil {
			owner.Devices = []tailnet.Identity{}
		}
		writeJSON(w, 200, map[string]any{"devices": owner.Devices, "current": id.NodeID})
		return
	}
	if !h.mutation(w, r) || !h.csrf(w, r, token) {
		return
	}
	var request struct {
		Action string `json:"action"`
		NodeID string `json:"nodeId"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	link, revokedHashes, err := h.store.changeRemoteDevicesWithRevoked(r.Context(), id, request.Action, request.NodeID)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	for _, rh := range revokedHashes {
		h.revokeSessionAccess(rh)
	}
	if request.Action == "revoke" {
		h.store.RecordSecurityAudit(r.Context(), "remote.device.revoke", id.NodeID, request.NodeID, "revoked", "")
	}
	result := map[string]string{}
	if link != "" {
		result["url"] = "https://" + h.publicHost + "/?instance=" + h.store.instanceID + "#setup=" + link
	}
	writeJSON(w, 200, result)
}

func (s *Store) changeRemoteDevicesWithRevoked(ctx context.Context, id tailnet.Identity, action, node string) (string, []string, error) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback()
	owner, err := readRemoteOwner(ctx, tx)
	if err != nil {
		return "", nil, err
	}
	if !owner.Allows(id) {
		return "", nil, ErrUnauthorized
	}
	var proof string
	var revoked []string
	switch action {
	case "invite":
		proof, err = auth.RandomToken()
		if err == nil {
			err = owner.Invite(tokenHash(proof), s.now().Add(ClaimLifetime).Unix())
		}
	case "revoke":
		if err = owner.Remove(id, node); err != nil {
			return "", nil, err
		}
		pairs, e := s.loadPairingStateLocked()
		if e != nil {
			return "", nil, e
		}
		revoked, err = pairs.RevokeNode(ctx, tx, node)
	default:
		return "", nil, errors.New("Unsupported device action")
	}
	if err != nil {
		return "", nil, err
	}
	if err = writeRemoteOwner(ctx, tx, owner); err != nil {
		return "", nil, err
	}
	if err = tx.Commit(); err != nil {
		return "", nil, err
	}
	if len(revoked) > 0 {
		s.sessions.Forget(revoked...)
	}
	return proof, revoked, nil
}

func remoteClaimScope(id tailnet.Identity) string {
	return "remote-v1:" + strconv.FormatInt(id.UserID, 10) + ":" + base64.RawURLEncoding.EncodeToString([]byte(id.NodeID)) + ":"
}

// IssueRemoteClaim is used only by the existing verified data-owner OS helper.
// It carries the predeployment owner/device binding through initial setup without
// adding a password or changing an existing claimed identity.
func (s *Store) IssueRemoteClaim(ctx context.Context, id tailnet.Identity) (ClaimCode, error) {
	if id.UserID <= 0 || id.NodeID == "" || len(id.NodeID) > 128 {
		return ClaimCode{}, ErrUnauthorized
	}
	return s.issueClaimCode(ctx, remoteClaimScope(id))
}

// PendingRemoteClaim is read only by the verified setup helper when reopening
// interrupted initial setup. It preserves the predeployment identity binding.
func (s *Store) PendingRemoteClaim(ctx context.Context) (tailnet.Identity, error) {
	var hash string
	if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(claim_hash,'') FROM instance WHERE id=1 AND password_hash IS NULL").Scan(&hash); err != nil {
		return tailnet.Identity{}, err
	}
	return parseRemoteClaim(hash)
}

func parseRemoteClaim(hash string) (tailnet.Identity, error) {
	parts := strings.Split(hash, ":")
	if len(parts) != 4 || parts[0] != "remote-v1" {
		return tailnet.Identity{}, ErrUnauthorized
	}
	user, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || user <= 0 {
		return tailnet.Identity{}, ErrUnauthorized
	}
	node, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(node) == 0 || len(node) > 128 {
		return tailnet.Identity{}, ErrUnauthorized
	}
	return tailnet.Identity{UserID: user, NodeID: string(node)}, nil
}

// A published predecessor's existing password session keeps its original
// private HTTP route only until guided same-instance Serve migration. It cannot
// use headers to acquire device authority, claim a new owner or bypass format38.
func (h *HTTPHandler) legacyRemoteAccess(ctx context.Context) bool {
	var version int
	var salt, hash []byte
	if h.store.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version) != nil || version >= RemoteOwnerStateSchema {
		return false
	}
	if h.store.db.QueryRowContext(ctx, "SELECT password_salt,password_hash FROM instance WHERE id=1").Scan(&salt, &hash) != nil || len(hash) == 0 || bytes.Equal(salt, localOwnerSalt) || bytes.Equal(salt, remoteOwnerSalt) {
		return false
	}
	return true
}

// A restored Remote keeps its owner binding but has no trusted devices.
// Only the existing private setup handler can request a fresh, device-bound code.
func (s *Store) restoreDeviceCode(ctx context.Context, id tailnet.Identity) (string, error) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	owner, err := readRemoteOwner(ctx, tx)
	if err != nil || !owner.Reenroll || !owner.AcceptsUser(id) {
		return "", ErrUnauthorized
	}
	code, err := auth.RandomToken()
	if err != nil {
		return "", err
	}
	if err = owner.Invite(remoteClaimScope(id)+tokenHash(code), s.now().Add(ClaimLifetime).Unix()); err != nil {
		return "", err
	}
	if err = writeRemoteOwner(ctx, tx, owner); err != nil {
		return "", err
	}
	return code, tx.Commit()
}

func resetRestoredDevices(ctx context.Context, tx *sql.Tx) error {
	owner, err := readRemoteOwner(ctx, tx)
	if err != nil {
		return err
	}
	return writeRemoteOwner(ctx, tx, tailnet.Owner{UserID: owner.UserID, Reenroll: true})
}
