package agents

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/fased-ai/fased-app/internal/auth"
)

type Memory struct {
	Open func(context.Context, bool) (*sql.DB, error)
	Now  func() time.Time
}

var ErrMemoryNotFound = errors.New("memory not found")
var credential = regexp.MustCompile(`(?i)\b(?:bearer\s+\S+|sk-[a-z0-9_-]{12,}|(?:api[_ -]?key|access[_ -]?token|password|private[_ -]?key|seed phrase)\s*[:=]\s*\S+|-----BEGIN [A-Z ]*PRIVATE KEY)`)

func SanitizeTitle(title, fallback string) string {
	t := strings.TrimSpace(SafeAIText(title))
	t = strings.Join(strings.Fields(t), " ")
	if t == "" {
		t = fallback
	}
	if len(t) > 80 {
		// Trim cleanly on UTF-8 rune boundary.
		runes := []rune(t)
		if len(runes) > 80 {
			t = strings.TrimSpace(string(runes[:77])) + "..."
		}
	}
	return t
}

func IsDraftScope(scope string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(scope)), "_draft")
}

func MemorySnippet(content string, maxRunes int) string {
	t := strings.Join(strings.Fields(strings.TrimSpace(content)), " ")
	if t == "" || maxRunes <= 0 {
		return t
	}
	runes := []rune(t)
	if len(runes) > maxRunes {
		if maxRunes <= 3 {
			return string(runes[:maxRunes])
		}
		return strings.TrimSpace(string(runes[:maxRunes-3])) + "..."
	}
	return t
}

func ValidID(id string) bool {
	if len(id) < 6 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func ValidText(v string, max int, required bool) bool {
	return (!required || strings.TrimSpace(v) != "") && len(v) <= max && !strings.ContainsRune(v, 0)
}

type MemoryInput struct {
	ExpiresAt int64  `json:"expiresAt,omitempty"`
	ProfileID string `json:"profileId,omitempty"`
	Scope     string `json:"scope,omitempty"`
	Title     string `json:"title,omitempty"`
	Content   string `json:"content"`
	Tags      string `json:"tags,omitempty"`
	Pinned    bool   `json:"pinned,omitempty"`
	Source    string `json:"source,omitempty"`
}

type MemoryUpdateInput struct {
	ExpiresAt *int64  `json:"expiresAt,omitempty"`
	Title     *string `json:"title,omitempty"`
	Content   *string `json:"content,omitempty"`
	Tags      *string `json:"tags,omitempty"`
	Pinned    *bool   `json:"pinned,omitempty"`
	Scope     *string `json:"scope,omitempty"`
}

// ImportHubSkill never promotes downloaded content to a pinned prompt.
func (s *Memory) ImportHubSkill(ctx context.Context, id, title, content string) error {
	content = strings.TrimSpace(content)
	if len(content) > 16384 {
		content = content[:16384]
	}
	_, err := s.CreateMemory(ctx, MemoryInput{Scope: "skill", Title: title, Content: content, Tags: "hub,untrusted," + id, Source: "hub_untrusted"})
	return err
}

func (s *Memory) CreateMemory(ctx context.Context, in MemoryInput) (AgentV2Memory, error) {
	content := strings.TrimSpace(in.Content)
	if content == "" || len(content) > 16384 || !utf8.ValidString(content) {
		return AgentV2Memory{}, errors.New("memory content must be 1 to 16384 UTF-8 bytes")
	}
	if ContainsCredential(in.Title, content, in.Tags) {
		return AgentV2Memory{}, errors.New("credentials cannot be saved as memory")
	}
	title := SanitizeTitle(in.Title, SanitizeTitle(content, "Memory"))
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = "workspace"
	}
	if len(scope) > 40 || !ValidText(scope, 40, true) {
		return AgentV2Memory{}, errors.New("invalid memory scope")
	}
	tags := strings.TrimSpace(in.Tags)
	if len(tags) > 256 || !utf8.ValidString(tags) {
		return AgentV2Memory{}, errors.New("invalid memory tags")
	}
	source := strings.ToLower(strings.TrimSpace(in.Source))
	if source == "" {
		source = "user"
	}
	if !slices.Contains([]string{"user", "agent", "system", "legacy", "hub_untrusted", "agent_untrusted"}, source) {
		source = "user"
	}
	profileID := strings.TrimSpace(in.ProfileID)
	if profileID != "" && !ValidID(profileID) {
		return AgentV2Memory{}, errors.New("invalid profile id")
	}
	db, err := s.Open(ctx, false)
	if err != nil {
		return AgentV2Memory{}, err
	}
	id, err := auth.RandomToken()
	if err != nil {
		return AgentV2Memory{}, err
	}
	now := s.Now().Unix()
	if in.ExpiresAt != 0 && in.ExpiresAt <= now {
		return AgentV2Memory{}, errors.New("memory expiry must be in the future")
	}
	m := AgentV2Memory{
		ExpiresAt: in.ExpiresAt,
		ID:        id,
		ProfileID: profileID,
		Scope:     scope,
		Title:     title,
		Content:   content,
		Tags:      tags,
		Pinned:    in.Pinned,
		Source:    source,
		CreatedAt: now,
		UpdatedAt: now,
	}
	pinnedInt := 0
	if m.Pinned {
		pinnedInt = 1
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return AgentV2Memory{}, err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx,
		`INSERT INTO memories(id,profile_id,scope,title,content,tags,pinned,source,created_at,updated_at,expires_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		m.ID, m.ProfileID, m.Scope, m.Title, m.Content, m.Tags, pinnedInt, m.Source, m.CreatedAt, m.UpdatedAt, m.ExpiresAt,
	)
	if err != nil {
		return AgentV2Memory{}, err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO memories_fts(memory_id,profile_id,title,content,tags) VALUES(?,?,?,?,?)`,
		m.ID, m.ProfileID, m.Title, m.Content, m.Tags,
	)
	if err != nil {
		return AgentV2Memory{}, err
	}
	if err := tx.Commit(); err != nil {
		return AgentV2Memory{}, err
	}
	return m, nil
}

func (s *Memory) DeleteMemory(ctx context.Context, id string) error {
	if !ValidID(id) {
		return ErrMemoryNotFound
	}
	db, err := s.Open(ctx, false)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM memories WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return ErrMemoryNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM memories_fts WHERE memory_id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Memory) UpdateMemory(ctx context.Context, id string, patch MemoryUpdateInput) (AgentV2Memory, error) {
	if !ValidID(id) {
		return AgentV2Memory{}, ErrMemoryNotFound
	}
	db, err := s.Open(ctx, false)
	if err != nil {
		return AgentV2Memory{}, err
	}
	var m AgentV2Memory
	var pinnedInt int
	err = db.QueryRowContext(ctx,
		`SELECT id,profile_id,scope,title,content,tags,pinned,source,created_at,updated_at,expires_at
		 FROM memories WHERE id=?`, id,
	).Scan(&m.ID, &m.ProfileID, &m.Scope, &m.Title, &m.Content, &m.Tags, &pinnedInt, &m.Source, &m.CreatedAt, &m.UpdatedAt, &m.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentV2Memory{}, ErrMemoryNotFound
	}
	if err != nil {
		return AgentV2Memory{}, err
	}
	m.Pinned = pinnedInt != 0

	if patch.Content != nil {
		content := strings.TrimSpace(*patch.Content)
		if content == "" || len(content) > 16384 || !utf8.ValidString(content) {
			return AgentV2Memory{}, errors.New("memory content must be 1 to 16384 UTF-8 bytes")
		}
		m.Content = content
	}
	if patch.Title != nil {
		m.Title = SanitizeTitle(*patch.Title, m.Title)
	}
	if patch.Scope != nil {
		scope := strings.TrimSpace(*patch.Scope)
		if scope == "" || len(scope) > 40 || !ValidText(scope, 40, true) {
			return AgentV2Memory{}, errors.New("invalid memory scope")
		}
		m.Scope = scope
	}
	if patch.Tags != nil {
		tags := strings.TrimSpace(*patch.Tags)
		if len(tags) > 256 || !utf8.ValidString(tags) {
			return AgentV2Memory{}, errors.New("invalid memory tags")
		}
		m.Tags = tags
	}
	if patch.Pinned != nil {
		m.Pinned = *patch.Pinned
	}
	if ContainsCredential(m.Title, m.Content, m.Tags) {
		return AgentV2Memory{}, errors.New("credentials cannot be saved as memory")
	}
	m.UpdatedAt = s.Now().Unix()
	if patch.ExpiresAt != nil {
		if *patch.ExpiresAt != 0 && *patch.ExpiresAt <= m.UpdatedAt {
			return AgentV2Memory{}, errors.New("memory expiry must be in the future")
		}
		m.ExpiresAt = *patch.ExpiresAt
	}
	nextPinned := 0
	if m.Pinned {
		nextPinned = 1
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return AgentV2Memory{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`UPDATE memories SET scope=?, title=?, content=?, tags=?, pinned=?, updated_at=?, expires_at=? WHERE id=?`,
		m.Scope, m.Title, m.Content, m.Tags, nextPinned, m.UpdatedAt, m.ExpiresAt, m.ID,
	); err != nil {
		return AgentV2Memory{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM memories_fts WHERE memory_id=?`, m.ID); err != nil {
		return AgentV2Memory{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO memories_fts(memory_id,profile_id,title,content,tags) VALUES(?,?,?,?,?)`,
		m.ID, m.ProfileID, m.Title, m.Content, m.Tags,
	); err != nil {
		return AgentV2Memory{}, err
	}
	if err := tx.Commit(); err != nil {
		return AgentV2Memory{}, err
	}
	return m, nil
}

func sanitizeFTSQuery(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return ' '
	}, raw)
	fields := strings.Fields(cleaned)
	if len(fields) == 0 {
		return ""
	}
	seen := map[string]bool{}
	parts := make([]string, 0, min(len(fields), 8))
	for _, tok := range fields {
		if seen[tok] {
			continue
		}
		seen[tok] = true
		parts = append(parts, `"`+tok+`"*`)
		if len(parts) >= 8 {
			break
		}
	}
	return strings.Join(parts, " ")
}

type memoryQuery struct {
	profile, query, scope        string
	limit                        int
	model, pinned, excludeDrafts bool
}

func (s *Memory) Inspect(ctx context.Context, profile, query, scope string, excludeDrafts bool, limit int) ([]AgentV2Memory, error) {
	return s.search(ctx, memoryQuery{profile: profile, query: query, scope: strings.TrimSpace(scope), excludeDrafts: excludeDrafts, limit: limit})
}

func (s *Memory) SearchMemories(ctx context.Context, profile, query string, limit int) ([]AgentV2Memory, error) {
	return s.Inspect(ctx, profile, query, "", false, limit)
}

func (s *Memory) search(ctx context.Context, q memoryQuery) ([]AgentV2Memory, error) {
	db, err := s.Open(ctx, true)
	if err != nil {
		return nil, err
	}
	if q.limit <= 0 {
		q.limit = 20
	}
	profile := strings.TrimSpace(q.profile)
	query := strings.TrimSpace(q.query)
	stmt := "SELECT m.id,m.profile_id,m.scope,m.title,m.content,m.tags,m.pinned,m.source,m.created_at,m.updated_at,m.expires_at FROM memories m"
	where := " WHERE (m.expires_at=0 OR m.expires_at>?)"
	args := []any{s.Now().Unix()}
	order := " ORDER BY m.pinned DESC,"
	if q.model || profile != "" {
		where += " AND (m.profile_id='' OR m.profile_id=?)"
		args = append(args, profile)
	}
	if q.pinned {
		where += " AND m.pinned=1"
	}
	if q.scope != "" {
		where += " AND m.scope=?"
		args = append(args, q.scope)
	} else if q.model || q.excludeDrafts {
		where += " AND lower(substr(trim(m.scope),-6)) <> '_draft'"
	}
	if q.model {
		where += " AND lower(trim(m.source)) NOT IN ('hub_untrusted','agent_untrusted')"
	}
	if fts := sanitizeFTSQuery(query); fts != "" {
		stmt += " JOIN memories_fts f ON m.id=f.memory_id"
		where += " AND memories_fts MATCH ?"
		args = append(args, fts)
		order += "bm25(memories_fts) ASC,"
	} else if query != "" {
		like := "%" + query + "%"
		where += " AND (m.title LIKE ? OR m.content LIKE ? OR m.tags LIKE ?)"
		args = append(args, like, like, like)
	}
	stmt += where + order + "m.updated_at DESC,m.id"
	q.limit = min(q.limit, 100)
	if !q.model {
		stmt += " LIMIT ?"
		args = append(args, q.limit)
	}
	rows, err := db.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []AgentV2Memory{}
	for len(out) < q.limit && rows.Next() {
		var m AgentV2Memory
		var p int
		if err := rows.Scan(&m.ID, &m.ProfileID, &m.Scope, &m.Title, &m.Content, &m.Tags, &p, &m.Source, &m.CreatedAt, &m.UpdatedAt, &m.ExpiresAt); err != nil {
			return nil, err
		}
		m.Pinned = p != 0
		if q.model && !m.VisibleTo(profile) {
			continue
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// SharedSearch is the model-facing projection. Owner inspection uses SearchMemories.
func (s *Memory) SharedSearch(ctx context.Context, profile, query string, limit int) ([]AgentV2Memory, error) {
	return s.search(ctx, memoryQuery{profile: profile, query: query, limit: limit, model: true})
}
func (s *Memory) Recall(ctx context.Context, profileID, query string) []AgentV2Memory {
	if s == nil || ctx.Err() != nil {
		return nil
	}
	const limit = 8
	pinned, _ := s.search(ctx, memoryQuery{profile: profileID, pinned: true, model: true, limit: 6})
	hits, _ := s.search(ctx, memoryQuery{profile: profileID, query: query, model: true, limit: limit + 4})
	seen := map[string]bool{}
	var out []AgentV2Memory
	for _, m := range append(pinned, hits...) {
		if seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		out = append(out, m)
		if len(out) == limit {
			break
		}
	}
	return out
}

func (m AgentV2Memory) VisibleTo(profile string) bool {
	return (m.ProfileID == "" || m.ProfileID == strings.TrimSpace(profile)) && !IsDraftScope(m.Scope) &&
		!slices.Contains([]string{"hub_untrusted", "agent_untrusted"}, strings.ToLower(strings.TrimSpace(m.Source))) && !ContainsCredential(m.Title, m.Content, m.Tags)
}

func ContainsCredential(fields ...string) bool {
	for _, field := range fields {
		if UnsafeAIText(field) || (strings.Contains(field, "{") && json.Valid([]byte(field)) && !SafeArguments(field)) {
			return true
		}
	}
	return credential.MatchString(strings.Join(fields, " "))
}
