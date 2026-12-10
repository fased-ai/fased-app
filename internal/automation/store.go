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
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/providersecrets"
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

func sqliteFileURI(path string) string {
	slashPath := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	escaped := strings.ReplaceAll(slashPath, "?", "%3F")
	escaped = strings.ReplaceAll(escaped, "#", "%23")
	return "file://" + escaped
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
	dsn := sqliteFileURI(dbPath) + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_pragma=cache_size(-4000)&_pragma=temp_store(MEMORY)&_pragma=mmap_size(67108864)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const schemaSQL = `
CREATE TABLE IF NOT EXISTS control_state(
	id INTEGER PRIMARY KEY CHECK(id=1),
	paused INTEGER NOT NULL DEFAULT 0,
	kill_switch_active INTEGER NOT NULL DEFAULT 0,
	kill_switch_reason TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL DEFAULT 0,
	updated_by TEXT NOT NULL DEFAULT ''
);
INSERT OR IGNORE INTO control_state(id, paused, kill_switch_active, kill_switch_reason, updated_at, updated_by)
VALUES(1, 0, 0, '', 0, 'init');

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
	if _, err := st.db.ExecContext(ctx,
		`UPDATE control_state SET paused=?, kill_switch_active=?, kill_switch_reason=?, updated_at=?, updated_by=? WHERE id=1`,
		boolToInt(cur.Paused), boolToInt(cur.KillSwitchActive), cur.KillSwitchReason, cur.UpdatedAt, cur.UpdatedBy,
	); err != nil {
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
		var tr Trigger
		var enabledInt, oneShotInt int
		var condJSON, actJSON string
		if err := rows.Scan(
			&tr.ID, &tr.Name, &tr.Kind, &enabledInt, &oneShotInt, &tr.CooldownSeconds,
			&condJSON, &actJSON, &tr.LastEvaluatedAt, &tr.LastFiredAt,
			&tr.LastValue, &tr.LastFingerprint, &tr.FireCount, &tr.CreatedAt, &tr.UpdatedAt,
		); err != nil {
			return nil, err
		}
		tr.Enabled = enabledInt != 0
		tr.OneShot = oneShotInt != 0
		_ = json.Unmarshal([]byte(condJSON), &tr.Condition)
		_ = json.Unmarshal([]byte(actJSON), &tr.Action)
		out = append(out, tr)
	}
	return out, rows.Err()
}

func (st *store) getTrigger(ctx context.Context, id string) (Trigger, bool, error) {
	safeID, err := ValidateSafeID(id)
	if err != nil {
		return Trigger{}, false, err
	}
	var tr Trigger
	var enabledInt, oneShotInt int
	var condJSON, actJSON string
	err = st.db.QueryRowContext(ctx,
		`SELECT id, name, kind, enabled, one_shot, cooldown_seconds, condition_json, action_json,
		        last_evaluated_at, last_fired_at, last_value, last_fingerprint, fire_count, created_at, updated_at
		 FROM triggers WHERE id=?`, safeID,
	).Scan(
		&tr.ID, &tr.Name, &tr.Kind, &enabledInt, &oneShotInt, &tr.CooldownSeconds,
		&condJSON, &actJSON, &tr.LastEvaluatedAt, &tr.LastFiredAt,
		&tr.LastValue, &tr.LastFingerprint, &tr.FireCount, &tr.CreatedAt, &tr.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Trigger{}, false, nil
	}
	if err != nil {
		return Trigger{}, false, err
	}
	tr.Enabled = enabledInt != 0
	tr.OneShot = oneShotInt != 0
	_ = json.Unmarshal([]byte(condJSON), &tr.Condition)
	_ = json.Unmarshal([]byte(actJSON), &tr.Action)
	return tr, true, nil
}

func (st *store) saveTrigger(ctx context.Context, in TriggerInput) (Trigger, error) {
	tr, err := NormalizeTriggerInput(in)
	if err != nil {
		return Trigger{}, err
	}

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

func (st *store) updateTriggerRuntime(ctx context.Context, tr Trigger) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	_, err := st.db.ExecContext(ctx,
		`UPDATE triggers SET enabled=?, last_evaluated_at=?, last_fired_at=?, last_value=?, last_fingerprint=?, fire_count=? WHERE id=?`,
		boolToInt(tr.Enabled), tr.LastEvaluatedAt, tr.LastFiredAt, tr.LastValue, tr.LastFingerprint, tr.FireCount, tr.ID,
	)
	return err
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
		if strings.HasPrefix(n.DedupeKey, "system:update:") {
			cutoff = 0
		}
		row := st.db.QueryRowContext(ctx,
			fmt.Sprintf(`SELECT %s FROM notifications WHERE dedupe_key=? AND created_at >= ? ORDER BY created_at DESC LIMIT 1`, notificationColumnsSQL),
			n.DedupeKey, cutoff,
		)
		if existing, dErr := scanNotificationRow(row); dErr == nil && existing.ID != "" {
			return existing, true, nil
		}
	}

	_, err := st.db.ExecContext(ctx,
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
	_, _ = st.db.ExecContext(ctx,
		`DELETE FROM notifications WHERE id NOT IN (SELECT id FROM notifications ORDER BY created_at DESC, id DESC LIMIT ?)`,
		maxNotificationsRetained,
	)
	return n, false, nil
}

func (st *store) updateNotificationDelivery(ctx context.Context, id, status string) error {
	if id == "" {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	_, err := st.db.ExecContext(ctx, `UPDATE notifications SET delivery_status=? WHERE id=?`, status, id)
	return err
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
	rows, err := st.db.QueryContext(ctx, query, args...)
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
	_ = st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM notifications WHERE is_read=0`).Scan(&unread)
	_ = st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM notifications`).Scan(&total)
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
		res, err = st.db.ExecContext(ctx, `UPDATE notifications SET is_read=1 WHERE id=?`, strings.TrimSpace(id))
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
