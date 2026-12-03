package core

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

const agentProfilesSchemaSQL = `
CREATE TABLE IF NOT EXISTS profiles(
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	persona TEXT NOT NULL DEFAULT '',
	provider TEXT NOT NULL DEFAULT 'none',
	model TEXT NOT NULL DEFAULT '',
	connection_ref TEXT NOT NULL DEFAULT '',
	history_days INTEGER NOT NULL DEFAULT 0,
	sort_order INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0
);`

var ErrProfileNotFound = errors.New("agent profile not found")

// AgentProfile configures an Agent V2 persona and default model binding.
type AgentProfile struct {
	ConnectionRef string `json:"connectionRef,omitempty"`
	HistoryDays   int    `json:"historyDays,omitempty"`
	ID            string `json:"id"`
	Name          string `json:"name"`
	Persona       string `json:"persona"`
	Provider      string `json:"provider"`
	Model         string `json:"model"`
}

type AgentProfileInput struct {
	Name          string  `json:"name"`
	Persona       string  `json:"persona"`
	Provider      string  `json:"provider"`
	Model         string  `json:"model"`
	ConnectionRef *string `json:"connectionRef,omitempty"`
	HistoryDays   int     `json:"historyDays,omitempty"`
}

func defaultAgentProfiles() []AgentProfile {
	return []AgentProfile{
		{
			ID:       "wen-operator",
			Name:     "Operator",
			Persona:  "Organize research and scheduled tasks. Explain proposals and request approval before consequential actions.",
			Provider: "none",
		},
		{
			ID:       "trading-analyst",
			Name:     "Trading Analyst",
			Persona:  "Research and compare bounded paper strategies.",
			Provider: "none",
		},
		{
			ID:       "news-researcher",
			Name:     "News Researcher",
			Persona:  "Keep sourced research separate from instructions and financial facts.",
			Provider: "none",
		},
	}
}

func seedDefaultAgentProfilesLocked(ctx context.Context, tx *sql.Tx, nowUnix int64) error {
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM profiles`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	for i, p := range defaultAgentProfiles() {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT OR IGNORE INTO profiles(id,name,persona,provider,model,connection_ref,history_days,sort_order,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
			p.ID, p.Name, p.Persona, p.Provider, p.Model, p.ConnectionRef, p.HistoryDays, i, nowUnix,
		); err != nil {
			return err
		}
	}
	return nil
}

func validHistoryDays(days int) bool {
	return days >= 0 && days <= 3650
}

func (s *Store) validateAgentProfileInput(in AgentProfileInput) (AgentProfile, error) {
	name := strings.TrimSpace(in.Name)
	if !validAgentText(name, 80, true) {
		return AgentProfile{}, errors.New("profile name must be 1-80 characters")
	}
	persona := strings.TrimSpace(in.Persona)
	if !validAgentText(persona, 2000, false) {
		return AgentProfile{}, errors.New("persona exceeds 2000 characters")
	}
	if !validHistoryDays(in.HistoryDays) {
		return AgentProfile{}, errors.New("invalid history retention days")
	}
	provider := strings.TrimSpace(in.Provider)
	if provider == "" {
		provider = "none"
	}
	model := strings.TrimSpace(in.Model)
	connRef := ""
	if in.ConnectionRef != nil {
		connRef = strings.TrimSpace(*in.ConnectionRef)
	}
	p := AgentProfile{
		Name:          name,
		Persona:       persona,
		Provider:      provider,
		Model:         model,
		ConnectionRef: connRef,
		HistoryDays:   in.HistoryDays,
	}
	if provider == "none" {
		if p.ConnectionRef != "" || p.Model != "" {
			return AgentProfile{}, errors.New("no-AI agents cannot select an account or model")
		}
		return p, nil
	}
	if !validConnectionRef(p.ConnectionRef) || p.Model == "" || p.Model == fixtureAIModel {
		return AgentProfile{}, errors.New("select an account and current model")
	}
	conn, err := s.AIConnection(p.ConnectionRef)
	if err != nil || conn.Ref == "" || conn.Locked || conn.Disabled || conn.Provider != p.Provider {
		return AgentProfile{}, errors.New("unlock the selected connection first")
	}
	policy := dynamicModelPolicy(conn.Provider, p.Model, conn.AuthMethod)
	if policy == nil || s.now().Unix() < policy.ReviewedAt || policyProvider(policy) != p.Provider {
		return AgentProfile{}, errors.New("agent model unavailable")
	}
	available := false
	for _, m := range conn.Catalog.Models {
		if m.ID == p.Model && m.Selectable {
			available = true
			break
		}
	}
	if !available {
		return AgentProfile{}, errors.New("refresh this account and select an available current model")
	}
	return p, nil
}

func newProfileID(name string) (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	slug := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		case r == '-' || r == ' ' || r == '_':
			return '-'
		default:
			return -1
		}
	}, strings.TrimSpace(name))
	slug = strings.Trim(slug, "-")
	if len(slug) > 24 {
		slug = strings.TrimRight(slug[:24], "-")
	}
	if slug == "" {
		slug = "agent"
	}
	return fmt.Sprintf("%s-%s", slug, hex.EncodeToString(b[:])), nil
}

func (s *Store) ListAgentProfiles(ctx context.Context) ([]AgentProfile, error) {
	v2, err := s.ensureAgentV2(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := v2.db.QueryContext(
		ctx,
		`SELECT id, name, persona, provider, model, connection_ref, history_days FROM profiles ORDER BY sort_order ASC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentProfile{}
	for rows.Next() {
		var p AgentProfile
		if err := rows.Scan(&p.ID, &p.Name, &p.Persona, &p.Provider, &p.Model, &p.ConnectionRef, &p.HistoryDays); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetAgentProfile(ctx context.Context, id string) (AgentProfile, error) {
	id = strings.TrimSpace(id)
	if !validV2ID(id) {
		return AgentProfile{}, ErrProfileNotFound
	}
	v2, err := s.ensureAgentV2(ctx)
	if err != nil {
		return AgentProfile{}, err
	}
	var p AgentProfile
	err = v2.db.QueryRowContext(
		ctx,
		`SELECT id, name, persona, provider, model, connection_ref, history_days FROM profiles WHERE id = ?`,
		id,
	).Scan(&p.ID, &p.Name, &p.Persona, &p.Provider, &p.Model, &p.ConnectionRef, &p.HistoryDays)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentProfile{}, ErrProfileNotFound
	}
	if err != nil {
		return AgentProfile{}, err
	}
	return p, nil
}

func (s *Store) CreateAgentProfile(ctx context.Context, in AgentProfileInput) (AgentProfile, error) {
	v2, err := s.ensureAgentV2(ctx)
	if err != nil {
		return AgentProfile{}, err
	}
	p, err := s.validateAgentProfileInput(in)
	if err != nil {
		return AgentProfile{}, err
	}
	id, err := newProfileID(p.Name)
	if err != nil {
		return AgentProfile{}, err
	}
	p.ID = id
	var nextSort int
	_ = v2.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(sort_order), 0) + 1 FROM profiles`).Scan(&nextSort)
	now := s.now().Unix()
	if _, err := v2.db.ExecContext(
		ctx,
		`INSERT INTO profiles(id,name,persona,provider,model,connection_ref,history_days,sort_order,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		p.ID, p.Name, p.Persona, p.Provider, p.Model, p.ConnectionRef, p.HistoryDays, nextSort, now,
	); err != nil {
		return AgentProfile{}, err
	}
	return p, nil
}

func (s *Store) UpdateAgentProfile(ctx context.Context, id string, in AgentProfileInput) (AgentProfile, error) {
	id = strings.TrimSpace(id)
	if !validV2ID(id) {
		return AgentProfile{}, ErrProfileNotFound
	}
	v2, err := s.ensureAgentV2(ctx)
	if err != nil {
		return AgentProfile{}, err
	}
	existing, err := s.GetAgentProfile(ctx, id)
	if err != nil {
		return AgentProfile{}, err
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = existing.Name
	}
	if in.Persona == "" {
		in.Persona = existing.Persona
	}
	if in.Provider == "" {
		in.Provider = existing.Provider
		if in.Model == "" {
			in.Model = existing.Model
		}
		if in.ConnectionRef == nil && existing.ConnectionRef != "" {
			c := existing.ConnectionRef
			in.ConnectionRef = &c
		}
	}
	if in.HistoryDays == 0 {
		in.HistoryDays = existing.HistoryDays
	}
	p, err := s.validateAgentProfileInput(in)
	if err != nil {
		return AgentProfile{}, err
	}
	p.ID = id
	now := s.now().Unix()
	if _, err := v2.db.ExecContext(
		ctx,
		`UPDATE profiles SET name=?, persona=?, provider=?, model=?, connection_ref=?, history_days=?, updated_at=? WHERE id=?`,
		p.Name, p.Persona, p.Provider, p.Model, p.ConnectionRef, p.HistoryDays, now, id,
	); err != nil {
		return AgentProfile{}, err
	}
	return p, nil
}

func (s *Store) DeleteAgentProfile(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if !validV2ID(id) {
		return ErrProfileNotFound
	}
	v2, err := s.ensureAgentV2(ctx)
	if err != nil {
		return err
	}
	var count int
	if err := v2.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM profiles`).Scan(&count); err != nil {
		return err
	}
	if count <= 1 {
		return errors.New("at least one agent profile is required")
	}
	res, err := v2.db.ExecContext(ctx, `DELETE FROM profiles WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrProfileNotFound
	}
	return nil
}
