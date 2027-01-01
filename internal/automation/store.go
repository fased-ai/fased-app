package automation

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const (
	automationDirName = "automation"
	keyFileName       = "automation.key"
	automationKeyPurp = "fased-automation-key:v1"
	automationDBName  = "automation.sqlite"
	secretAAD         = "fased-automation/v1"
)

type store struct {
	dir string
	key []byte
	db  *sql.DB
	now func() time.Time
	mu  sync.Mutex
}

func loadOrCreateKey(dir string, src providersecrets.Source) ([]byte, error) {
	keyPath := filepath.Join(dir, keyFileName)
	key, _, err := providersecrets.LoadOrCreateSealedKey(context.Background(), src, keyPath, automationKeyPurp, false)
	return key, err
}

func sealSecret(key []byte, plaintext string) ([]byte, error) {
	if plaintext == "" {
		return nil, nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	sealed := aead.Seal(nonce, nonce, []byte(plaintext), []byte(secretAAD))
	return sealed, nil
}

func openSecret(key, blob []byte) (string, error) {
	if len(blob) == 0 {
		return "", nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	ns := aead.NonceSize()
	if len(blob) < ns {
		return "", errors.New("corrupted encrypted secret")
	}
	plain, err := aead.Open(nil, blob[:ns], blob[ns:], []byte(secretAAD))
	if err != nil {
		return "", errors.New("failed to decrypt automation secret")
	}
	return string(plain), nil
}

func maskSecret(secret string) string {
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) <= 4 {
		return "****"
	}
	return "****" + trimmed[len(trimmed)-4:]
}

func openStore(dataDir string, nowFn func() time.Time, src providersecrets.Source) (*store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("automation DataDir required")
	}
	dir := filepath.Join(dataDir, automationDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	key, err := loadOrCreateKey(dir, src)
	if err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, automationDBName)
	db, err := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		Durability:              sqliteutil.SynchronousFull,
		CacheSizeKB:             -4000,
		MmapBytes:               sqliteutil.DefaultMmapBytes,
		EnableIncrementalVacuum: true,
		RegisterForMaintenance:  true,
	})
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sqliteutil.InitSingleton(ctx, db, "control_state", `
CREATE TABLE control_state(
	id INTEGER PRIMARY KEY CHECK(id=1),
	paused INTEGER NOT NULL DEFAULT 0,
	kill_switch_active INTEGER NOT NULL DEFAULT 0,
	kill_switch_reason TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL DEFAULT 0,
	updated_by TEXT NOT NULL DEFAULT ''
);
INSERT INTO control_state(id, paused, kill_switch_active, kill_switch_reason, updated_at, updated_by)
VALUES(1, 0, 0, '', 0, 'init');
`); err != nil {
		sqliteutil.UnregisterDB(db)
		_ = db.Close()
		return nil, err
	}
	const schemaSQL = `
CREATE TABLE IF NOT EXISTS news_revisions(receipt TEXT PRIMARY KEY, source_id TEXT NOT NULL, story_id TEXT NOT NULL, revision INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS idx_news_revision_story ON news_revisions(story_id);
CREATE TABLE IF NOT EXISTS inbound_alerts(id TEXT PRIMARY KEY, claimed_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS inbound_alert_expiry ON inbound_alerts(claimed_at);
CREATE TABLE IF NOT EXISTS triggers(
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	kind TEXT NOT NULL,
	enabled INTEGER NOT NULL,
	one_shot INTEGER NOT NULL DEFAULT 0,
	cooldown_seconds INTEGER NOT NULL,
	condition_json TEXT NOT NULL,
	action_json TEXT NOT NULL,
	last_evaluated_at INTEGER NOT NULL DEFAULT 0,
	last_fired_at INTEGER NOT NULL DEFAULT 0,
	last_value REAL NOT NULL DEFAULT 0,
	last_fingerprint TEXT NOT NULL DEFAULT '',
	fire_count INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS notifications(
	id TEXT PRIMARY KEY,
	trigger_id TEXT NOT NULL DEFAULT '',
	trigger_name TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL,
	severity TEXT NOT NULL,
	title TEXT NOT NULL,
	body TEXT NOT NULL,
	ticker TEXT NOT NULL DEFAULT '',
	venue TEXT NOT NULL DEFAULT '',
	urgency REAL NOT NULL DEFAULT 0,
	is_read INTEGER NOT NULL DEFAULT 0,
	untrusted INTEGER NOT NULL DEFAULT 0,
	metadata_json TEXT NOT NULL DEFAULT '{}',
	delivery_status TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notifications_created ON notifications(created_at DESC);

CREATE TABLE IF NOT EXISTS kv_secrets(
	key TEXT PRIMARY KEY,
	value_enc BLOB,
	updated_at INTEGER NOT NULL
);
`
	if _, err := db.ExecContext(ctx, schemaSQL); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := ensureNotificationColumns(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := ensureTriggerColumns(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &store{
		dir: dir,
		key: key,
		db:  db,
		now: nowFn,
	}, nil
}

func ensureNotificationColumns(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(notifications)`)
	if err != nil {
		return err
	}
	existing := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dflt sql.NullString
		var pk int
		if sErr := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); sErr == nil {
			existing[strings.ToLower(strings.TrimSpace(name))] = true
		}
	}
	_ = rows.Close()

	addCols := []string{
		"source",
		"category",
		"tone",
		"sound",
		"event_key",
		"tx_signature",
		"action_route",
		"action_label",
		"dedupe_key",
	}
	for _, col := range addCols {
		if existing[col] {
			continue
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE notifications ADD COLUMN %s TEXT NOT NULL DEFAULT ''`, col)); err != nil {
			return err
		}
	}
	if _, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_notifications_source ON notifications(source, created_at DESC)`); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_notifications_dedupe ON notifications(dedupe_key, created_at DESC)`); err != nil {
		return err
	}
	return nil
}

func ensureTriggerColumns(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(triggers)`)
	if err != nil {
		return err
	}
	existing := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dflt sql.NullString
		var pk int
		if sErr := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); sErr == nil {
			existing[strings.ToLower(strings.TrimSpace(name))] = true
		}
	}
	_ = rows.Close()
	if !existing["one_shot"] {
		if _, err := db.ExecContext(ctx, `ALTER TABLE triggers ADD COLUMN one_shot INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	return nil
}

func (st *store) close() error {
	if st == nil || st.db == nil {
		return nil
	}
	sqliteutil.UnregisterDB(st.db)
	return st.db.Close()
}

func (st *store) getState(ctx context.Context) (ControlState, error) {
	var state ControlState
	var pausedInt, killInt int
	err := st.db.QueryRowContext(ctx,
		`SELECT paused, kill_switch_active, kill_switch_reason, updated_at, updated_by FROM control_state WHERE id=1`,
	).Scan(&pausedInt, &killInt, &state.KillSwitchReason, &state.UpdatedAt, &state.UpdatedBy)
	if err != nil {
		return ControlState{}, err
	}
	state.Paused = pausedInt != 0
	state.KillSwitchActive = killInt != 0
	return state, nil
}

func (st *store) setState(ctx context.Context, action, reason, actor string) (ControlState, error) {
	st.mu.Lock()
	defer st.mu.Unlock()

	cur, err := st.getState(ctx)
	if err != nil {
		return ControlState{}, err
	}
	trimmedReason := strings.TrimSpace(reason)
	if len(trimmedReason) > 240 {
		trimmedReason = trimmedReason[:240]
	}
	trimmedActor := strings.TrimSpace(actor)
	if trimmedActor == "" {
		trimmedActor = "owner"
	}
	if len(trimmedActor) > 64 {
		trimmedActor = trimmedActor[:64]
	}

	switch strings.ToLower(strings.TrimSpace(action)) {
	case StateActionPause:
		cur.Paused = true
	case StateActionResume:
		if cur.KillSwitchActive {
			return ControlState{}, errors.New("kill switch is active; clear kill switch before resuming automation")
		}
		cur.Paused = false
	case StateActionKill:
		cur.KillSwitchActive = true
		cur.Paused = true
		if trimmedReason != "" {
			cur.KillSwitchReason = trimmedReason
		} else if cur.KillSwitchReason == "" {
			cur.KillSwitchReason = "owner kill switch triggered"
		}
	case StateActionUnkill:
		cur.KillSwitchActive = false
		cur.Paused = false
		cur.KillSwitchReason = ""
	default:
		return ControlState{}, fmt.Errorf("unsupported automation control action %q", action)
	}

	cur.UpdatedAt = st.now().UTC().Unix()
	cur.UpdatedBy = trimmedActor
	var id int
	if err := st.db.QueryRowContext(ctx,
		`UPDATE control_state SET paused=?, kill_switch_active=?, kill_switch_reason=?, updated_at=?, updated_by=? WHERE id=1 RETURNING id`,
		boolToInt(cur.Paused), boolToInt(cur.KillSwitchActive), cur.KillSwitchReason, cur.UpdatedAt, cur.UpdatedBy,
	).Scan(&id); err != nil {
		return ControlState{}, err
	}
	return cur, nil
}

func (st *store) listTriggers(ctx context.Context) ([]Trigger, error) {
	rows, err := st.db.QueryContext(ctx,
		`SELECT id, name, kind, enabled, one_shot, cooldown_seconds, condition_json, action_json,
		        last_evaluated_at, last_fired_at, last_value, last_fingerprint, fire_count, created_at, updated_at
		 FROM triggers ORDER BY updated_at DESC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Trigger{}
	for rows.Next() {
		tr, err := scanTrigger(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, tr)
	}
	return out, rows.Err()
}

func (st *store) getTrigger(ctx context.Context, id string) (Trigger, bool, error) {
	safeID, err := ValidateSafeID(id)
	if err != nil {
		return Trigger{}, false, err
	}
	tr, err := scanTrigger(st.db.QueryRowContext(ctx,
		`SELECT id, name, kind, enabled, one_shot, cooldown_seconds, condition_json, action_json,
		        last_evaluated_at, last_fired_at, last_value, last_fingerprint, fire_count, created_at, updated_at
		 FROM triggers WHERE id=?`, safeID))
	if errors.Is(err, sql.ErrNoRows) {
		return Trigger{}, false, nil
	}
	return tr, err == nil, err
}

// Read obsolete or malformed actions without activating or rewriting their saved rows.
func scanTrigger(row interface{ Scan(...any) error }) (Trigger, error) {
	var tr Trigger
	var enabled, oneShot int
	var cond, action string
	if err := row.Scan(&tr.ID, &tr.Name, &tr.Kind, &enabled, &oneShot, &tr.CooldownSeconds, &cond, &action, &tr.LastEvaluatedAt, &tr.LastFiredAt, &tr.LastValue, &tr.LastFingerprint, &tr.FireCount, &tr.CreatedAt, &tr.UpdatedAt); err != nil {
		return Trigger{}, err
	}
	tr.OneShot = oneShot != 0
	_ = json.Unmarshal([]byte(cond), &tr.Condition)
	decodeErr := json.Unmarshal([]byte(action), &tr.Action)
	tr.Action.Type = canonicalAction(tr.Action.Type)
	tr.UnsupportedAction = decodeErr != nil || !validActions[tr.Action.Type]
	tr.Enabled = enabled != 0 && !tr.UnsupportedAction
	return tr, nil
}

func (st *store) saveTrigger(ctx context.Context, tr Trigger) (Trigger, error) {
	var err error
	st.mu.Lock()
	defer st.mu.Unlock()

	var exists bool
	var existingCreated int64
	var existingEnabled int
	var existingCondJSON string
	var lastEval, lastFire, fireCount int
	var lastVal float64
	var lastFP string
	err = st.db.QueryRowContext(ctx,
		`SELECT created_at, enabled, condition_json, last_evaluated_at, last_fired_at, last_value, last_fingerprint, fire_count FROM triggers WHERE id=?`,
		tr.ID,
	).Scan(&existingCreated, &existingEnabled, &existingCondJSON, &lastEval, &lastFire, &lastVal, &lastFP, &fireCount)
	if err == nil {
		exists = true
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Trigger{}, err
	}

	if !exists {
		var count int
		if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM triggers`).Scan(&count); err != nil {
			return Trigger{}, err
		}
		if count >= maxTriggers {
			return Trigger{}, fmt.Errorf("maximum of %d event triggers reached", maxTriggers)
		}
	}

	condJSON, _ := json.Marshal(tr.Condition)
	actJSON, _ := json.Marshal(tr.Action)

	nowSec := st.now().UTC().Unix()
	if exists {
		tr.CreatedAt = existingCreated
		tr.FireCount = fireCount
		condChanged := strings.TrimSpace(existingCondJSON) != string(condJSON)
		reEnabled := existingEnabled == 0 && tr.Enabled
		if condChanged || reEnabled {
			// Condition changed (e.g. dragged alert line or edited threshold) or re-armed:
			// clear stale crossing/cooldown state so the alert evaluates cleanly from live price.
			tr.LastEvaluatedAt = 0
			tr.LastFiredAt = 0
			tr.LastValue = 0
			tr.LastFingerprint = ""
		} else {
			tr.LastEvaluatedAt = int64(lastEval)
			tr.LastFiredAt = int64(lastFire)
			tr.LastValue = lastVal
			tr.LastFingerprint = lastFP
		}
	} else {
		tr.CreatedAt = nowSec
	}
	tr.UpdatedAt = nowSec

	_, err = st.db.ExecContext(ctx,
		`INSERT INTO triggers(id, name, kind, enabled, one_shot, cooldown_seconds, condition_json, action_json,
		                      last_evaluated_at, last_fired_at, last_value, last_fingerprint, fire_count, created_at, updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET
		   name=excluded.name,
		   kind=excluded.kind,
		   enabled=excluded.enabled,
		   one_shot=excluded.one_shot,
		   cooldown_seconds=excluded.cooldown_seconds,
		   condition_json=excluded.condition_json,
		   action_json=excluded.action_json,
		   last_evaluated_at=excluded.last_evaluated_at,
		   last_fired_at=excluded.last_fired_at,
		   last_value=excluded.last_value,
		   last_fingerprint=excluded.last_fingerprint,
		   updated_at=excluded.updated_at`,
		tr.ID, tr.Name, tr.Kind, boolToInt(tr.Enabled), boolToInt(tr.OneShot), tr.CooldownSeconds,
		string(condJSON), string(actJSON),
		tr.LastEvaluatedAt, tr.LastFiredAt, tr.LastValue, tr.LastFingerprint, tr.FireCount,
		tr.CreatedAt, tr.UpdatedAt,
	)
	if err != nil {
		return Trigger{}, err
	}
	return tr, nil
}

// Compare the full snapshot because edits can share the same timestamp.
// The caller holds st.mu across the check and the write.
func (st *store) currentTrigger(ctx context.Context, expected Trigger) bool {
	cur, ok, err := st.getTrigger(ctx, expected.ID)
	if err != nil || !ok || cur != expected || cur.UnsupportedAction {
		return false
	}
	state, err := st.getState(ctx)
	return err == nil && !state.Paused && !state.KillSwitchActive
}

func (st *store) observeTrigger(ctx context.Context, tr Trigger, at int64, value float64) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if tr.Enabled && st.currentTrigger(ctx, tr) {
		_, _ = st.db.ExecContext(ctx, "UPDATE triggers SET last_evaluated_at=?,last_value=? WHERE id=?", at, value, tr.ID)
	}
}

// A firing and its incident must survive restart together. No hook runs
// while the store lock or transaction is held.
func (st *store) fireTrigger(ctx context.Context, before, tr Trigger, n Notification) (Notification, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if !before.Enabled || !st.currentTrigger(ctx, before) {
		return Notification{}, errors.New("trigger changed or automation stopped")
	}
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return Notification{}, err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx,
		`UPDATE triggers SET enabled=?, last_evaluated_at=?, last_fired_at=?, last_value=?, last_fingerprint=?, fire_count=? WHERE id=?`,
		boolToInt(tr.Enabled), tr.LastEvaluatedAt, tr.LastFiredAt, tr.LastValue, tr.LastFingerprint, tr.FireCount, tr.ID,
	)
	if err != nil {
		return Notification{}, err
	}
	saved, _, err := st.writeNotification(ctx, tx, n)
	if err != nil {
		return Notification{}, err
	}
	return saved, tx.Commit()
}

func (st *store) deleteTrigger(ctx context.Context, id string) (bool, error) {
	safeID, err := ValidateSafeID(id)
	if err != nil {
		return false, err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	res, err := st.db.ExecContext(ctx, `DELETE FROM triggers WHERE id=?`, safeID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func clampText(raw string, max int) string {
	trimmed := strings.TrimSpace(raw)
	if max <= 0 || len(trimmed) <= max {
		return trimmed
	}
	return trimmed[:max]
}

const notificationColumnsSQL = `id, trigger_id, trigger_name, source, category, kind, severity, tone, sound, event_key, title, body, ticker, venue, tx_signature, action_route, action_label, dedupe_key, urgency, is_read, untrusted, metadata_json, delivery_status, created_at`

func scanNotificationRow(scanner interface{ Scan(dest ...any) error }) (Notification, error) {
	var n Notification
	var readInt, untrustedInt int
	err := scanner.Scan(
		&n.ID, &n.TriggerID, &n.TriggerName, &n.Source, &n.Category, &n.Kind, &n.Severity, &n.Tone,
		&n.Sound, &n.EventKey, &n.Title, &n.Body, &n.Ticker, &n.Venue, &n.TxSignature,
		&n.ActionRoute, &n.ActionLabel, &n.DedupeKey, &n.Urgency, &readInt, &untrustedInt,
		&n.MetadataJSON, &n.DeliveryStatus, &n.CreatedAt,
	)
	if err != nil {
		return Notification{}, err
	}
	n.Source = InferNotificationSource(n.Source, n.Kind)
	n.Tone = NormalizeNotificationTone(n.Tone, n.Severity)
	n.Read = readInt != 0
	n.Untrusted = untrustedInt != 0
	return n, nil
}

func (st *store) insertNotification(ctx context.Context, n Notification) (Notification, bool, error) {
	st.mu.Lock()
	defer st.mu.Unlock()

	if n.Source == SourceNews && n.Kind == KindNews && strings.HasPrefix(n.DedupeKey, "news:") {
		var meta struct {
			StoryID string `json:"storyId"`
		}
		if n.MetadataJSON != "" && json.Unmarshal([]byte(n.MetadataJSON), &meta) != nil {
			return Notification{}, false, errors.New("invalid news receipt metadata")
		}
		var seen bool
		err := st.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM news_revisions WHERE receipt=?1 OR (?2<>'' AND story_id=?2))
			OR (?2<>'' AND EXISTS(SELECT 1 FROM notifications WHERE source=?3 AND dedupe_key GLOB 'news:*'
			AND CASE WHEN json_valid(metadata_json) THEN json_extract(metadata_json,'$.storyId') END=?2))`, n.DedupeKey, meta.StoryID, SourceNews).Scan(&seen)
		if err != nil || seen {
			return Notification{}, seen, err
		}
	}
	return st.writeNotification(ctx, st.db, n)
}

func (st *store) writeNotification(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, n Notification) (Notification, bool, error) {
	if n.ID == "" {
		buf := make([]byte, 8)
		_, _ = rand.Read(buf)
		n.ID = fmt.Sprintf("ntf-%d-%x", st.now().UTC().UnixMilli(), buf[:4])
	}
	n.Severity = strings.ToLower(strings.TrimSpace(n.Severity))
	if !validSeverities[n.Severity] {
		n.Severity = SeverityInfo
	}
	n.Kind = clampText(n.Kind, 64)
	if n.Kind == "" {
		n.Kind = "system"
	}
	n.Source = InferNotificationSource(n.Source, n.Kind)
	n.Category = clampText(n.Category, 48)
	n.Tone = NormalizeNotificationTone(n.Tone, n.Severity)
	n.Sound = clampText(strings.ToLower(n.Sound), 24)
	n.EventKey = clampText(strings.ToLower(n.EventKey), 48)
	n.Title = clampText(n.Title, 180)
	n.Body = clampText(n.Body, 800)
	n.Ticker = clampText(n.Ticker, 32)
	n.Venue = clampText(n.Venue, 48)
	n.TxSignature = clampText(n.TxSignature, 128)
	n.ActionRoute = clampText(n.ActionRoute, 128)
	n.ActionLabel = clampText(n.ActionLabel, 48)
	n.DedupeKey = clampText(n.DedupeKey, 160)
	if n.MetadataJSON == "" {
		n.MetadataJSON = "{}"
	}
	if n.CreatedAt == 0 {
		n.CreatedAt = st.now().UTC().Unix()
	}

	if n.DedupeKey != "" {
		cutoff := n.CreatedAt - 120
		if n.EventKey == "helius_low_credits" && strings.HasPrefix(n.DedupeKey, "helius-low:") {
			cutoff = 0 // The key already includes project and UTC date.
		}
		if strings.HasPrefix(n.DedupeKey, "system:update:") || strings.HasPrefix(n.DedupeKey, "task-run:") || strings.HasPrefix(n.DedupeKey, "tasks-killed:") || strings.HasPrefix(n.DedupeKey, "mine:reveal:") || strings.HasPrefix(n.DedupeKey, "mine:settled:") || strings.HasPrefix(n.DedupeKey, "news:") {
			cutoff = 0
		}
		row := db.QueryRowContext(ctx,
			fmt.Sprintf(`SELECT %s FROM notifications WHERE dedupe_key=? AND created_at >= ? ORDER BY created_at DESC LIMIT 1`, notificationColumnsSQL),
			n.DedupeKey, cutoff,
		)
		if existing, dErr := scanNotificationRow(row); dErr == nil && existing.ID != "" {
			return existing, true, nil
		} else if dErr != nil && !errors.Is(dErr, sql.ErrNoRows) {
			return Notification{}, false, dErr
		}
	}

	_, err := db.ExecContext(ctx,
		`INSERT INTO notifications(id, trigger_id, trigger_name, source, category, kind, severity, tone, sound, event_key, title, body, ticker, venue, tx_signature, action_route, action_label, dedupe_key, urgency, is_read, untrusted, metadata_json, delivery_status, created_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		n.ID, n.TriggerID, n.TriggerName, n.Source, n.Category, n.Kind, n.Severity, n.Tone,
		n.Sound, n.EventKey, n.Title, n.Body, n.Ticker, n.Venue, n.TxSignature,
		n.ActionRoute, n.ActionLabel, n.DedupeKey, n.Urgency, boolToInt(n.Read), boolToInt(n.Untrusted),
		n.MetadataJSON, n.DeliveryStatus, n.CreatedAt,
	)
	if err != nil {
		return Notification{}, false, err
	}
	_, _ = db.ExecContext(ctx,
		`DELETE FROM notifications WHERE id NOT IN (SELECT id FROM notifications ORDER BY created_at DESC, id DESC LIMIT ?)`,
		maxNotificationsRetained,
	)
	return n, false, nil
}

// Only a previously unsent incident can enter the initial delivery path.
// A crash after this commit must never permit a blind resend.
func (st *store) claimNotificationDelivery(ctx context.Context, id string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	res, err := st.db.ExecContext(ctx, "UPDATE notifications SET delivery_status='unknown' WHERE id=? AND delivery_status=''", id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("notification absent or delivery already claimed")
	}
	return nil
}

func (st *store) updateNotificationDelivery(ctx context.Context, id, status string) error {
	if id == "" {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	res, err := st.db.ExecContext(ctx, `UPDATE notifications SET delivery_status=? WHERE id=?`, status, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("notification no longer available")
	}
	return nil
}

func (st *store) listNotifications(ctx context.Context, filter NotificationFilter) (NotificationList, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var args []any
	var where []string
	if filter.UnreadOnly {
		where = append(where, "is_read = 0")
	}
	if sev := strings.ToLower(strings.TrimSpace(filter.Severity)); sev != "" {
		if !validSeverities[sev] {
			return NotificationList{}, fmt.Errorf("unsupported severity filter %q", filter.Severity)
		}
		where = append(where, "severity = ?")
		args = append(args, sev)
	}
	if src := strings.ToLower(strings.TrimSpace(filter.Source)); src != "" {
		if !validSources[src] {
			return NotificationList{}, fmt.Errorf("unsupported source filter %q", filter.Source)
		}
		where = append(where, "source = ?")
		args = append(args, src)
	}
	whereClause := ""
	if len(where) > 0 {
		whereClause = "WHERE " + strings.Join(where, " AND ")
	}
	query := fmt.Sprintf(
		`SELECT %s FROM notifications %s ORDER BY created_at DESC, id DESC LIMIT ?`,
		notificationColumnsSQL, whereClause,
	)
	args = append(args, limit)
	// A gap recovery can publish between the list and badge queries.
	// Hold one read snapshot for the filtered page and global counts.
	tx, err := st.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return NotificationList{}, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return NotificationList{}, err
	}
	defer rows.Close()

	items := []Notification{}
	for rows.Next() {
		n, sErr := scanNotificationRow(rows)
		if sErr != nil {
			return NotificationList{}, sErr
		}
		items = append(items, n)
	}
	if err := rows.Err(); err != nil {
		return NotificationList{}, err
	}

	var unread, total int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(CASE WHEN is_read=0 THEN 1 END) FROM notifications`).Scan(&total, &unread); err != nil {
		return NotificationList{}, err
	}
	return NotificationList{
		Notifications: items,
		UnreadCount:   unread,
		Total:         total,
	}, nil
}

func (st *store) clearNotifications(ctx context.Context, source string) (int, error) {
	src := strings.ToLower(strings.TrimSpace(source))
	if src != "" && !validSources[src] {
		return 0, fmt.Errorf("unsupported source filter %q", source)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	var res sql.Result
	var err error
	if src == "" {
		res, err = st.db.ExecContext(ctx, `DELETE FROM notifications`)
	} else {
		res, err = st.db.ExecContext(ctx, `DELETE FROM notifications WHERE source=?`, src)
	}
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (st *store) markNotificationsRead(ctx context.Context, id string, all bool) (int, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	var res sql.Result
	var err error
	if all {
		res, err = st.db.ExecContext(ctx, `UPDATE notifications SET is_read=1 WHERE is_read=0`)
	} else {
		if strings.TrimSpace(id) == "" {
			return 0, errors.New("notification id or all=true required")
		}
		res, err = st.db.ExecContext(ctx, `UPDATE notifications SET is_read=1 WHERE id=? AND is_read=0`, strings.TrimSpace(id))
	}
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (st *store) getSealedValue(ctx context.Context, key string) (string, bool, error) {
	if strings.TrimSpace(key) == "" {
		return "", false, errors.New("secret key required")
	}
	var blob []byte
	err := st.db.QueryRowContext(ctx, `SELECT value_enc FROM kv_secrets WHERE key=?`, key).Scan(&blob)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if len(blob) == 0 {
		return "", false, nil
	}
	plain, err := openSecret(st.key, blob)
	if err != nil {
		return "", false, err
	}
	return plain, true, nil
}

func (st *store) setSealedValue(ctx context.Context, key, plaintext string) error {
	if strings.TrimSpace(key) == "" {
		return errors.New("secret key required")
	}
	st.mu.Lock()
	defer st.mu.Unlock()

	sealed, err := sealSecret(st.key, plaintext)
	if err != nil {
		return err
	}
	nowSec := st.now().UTC().Unix()
	_, err = st.db.ExecContext(ctx,
		`INSERT INTO kv_secrets(key, value_enc, updated_at) VALUES(?,?,?)
		 ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc, updated_at=excluded.updated_at`,
		key, sealed, nowSec,
	)
	return err
}

func (st *store) deleteSealedValue(ctx context.Context, key string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	_, err := st.db.ExecContext(ctx, `DELETE FROM kv_secrets WHERE key=?`, key)
	return err
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func SuspendRestoredTriggers(ctx context.Context, tx *sql.Tx) error {
	if err := sqliteutil.ExecIfPresent(ctx, tx, "control_state", "UPDATE control_state SET paused=1"); err != nil {
		return err
	}
	return sqliteutil.ExecIfPresent(ctx, tx, "triggers", "UPDATE triggers SET enabled=0")
}
