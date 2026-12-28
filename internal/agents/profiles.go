package agents

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

type Profiles struct {
	Memory        *Memory
	ValidateRoute func(AgentProfile) error
}

const ProfilesSchemaSQL = `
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

func SeedDefaultAgentProfiles(ctx context.Context, tx *sql.Tx, nowUnix int64) error {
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

func (s *Profiles) validateAgentProfileInput(in AgentProfileInput) (AgentProfile, error) {
	name := strings.TrimSpace(in.Name)
	if !ValidText(name, 80, true) {
		return AgentProfile{}, errors.New("profile name must be 1-80 characters")
	}
	persona := strings.TrimSpace(in.Persona)
	if !ValidText(persona, 2000, false) {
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
	return p, s.ValidateRoute(p)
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

func (s *Profiles) ListAgentProfiles(ctx context.Context) ([]AgentProfile, error) {
	db, err := s.Memory.Open(ctx, false)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(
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

// ProfileNames keeps personas and connection choices out of tool responses.
func (s *Profiles) ProfileNames(ctx context.Context) []map[string]string {
	out := []map[string]string{}
	if profiles, err := s.ListAgentProfiles(ctx); err == nil {
		for _, p := range profiles {
			out = append(out, map[string]string{"id": p.ID, "name": p.Name})
		}
	}
	return out
}

func (s *Profiles) GetAgentProfile(ctx context.Context, id string) (AgentProfile, error) {
	id = strings.TrimSpace(id)
	if !ValidID(id) {
		return AgentProfile{}, ErrProfileNotFound
	}
	db, err := s.Memory.Open(ctx, false)
	if err != nil {
		return AgentProfile{}, err
	}
	var p AgentProfile
	err = db.QueryRowContext(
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

func (s *Profiles) CreateAgentProfile(ctx context.Context, in AgentProfileInput) (AgentProfile, error) {
	db, err := s.Memory.Open(ctx, false)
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
	_ = db.QueryRowContext(ctx, `SELECT COALESCE(MAX(sort_order), 0) + 1 FROM profiles`).Scan(&nextSort)
	now := s.Memory.Now().Unix()
	if _, err := db.ExecContext(
		ctx,
		`INSERT INTO profiles(id,name,persona,provider,model,connection_ref,history_days,sort_order,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		p.ID, p.Name, p.Persona, p.Provider, p.Model, p.ConnectionRef, p.HistoryDays, nextSort, now,
	); err != nil {
		return AgentProfile{}, err
	}
	return p, nil
}

func (s *Profiles) UpdateAgentProfile(ctx context.Context, id string, in AgentProfileInput) (AgentProfile, error) {
	id = strings.TrimSpace(id)
	if !ValidID(id) {
		return AgentProfile{}, ErrProfileNotFound
	}
	db, err := s.Memory.Open(ctx, false)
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
	now := s.Memory.Now().Unix()
	if _, err := db.ExecContext(
		ctx,
		`UPDATE profiles SET name=?, persona=?, provider=?, model=?, connection_ref=?, history_days=?, updated_at=? WHERE id=?`,
		p.Name, p.Persona, p.Provider, p.Model, p.ConnectionRef, p.HistoryDays, now, id,
	); err != nil {
		return AgentProfile{}, err
	}
	return p, nil
}

func (s *Profiles) DeleteAgentProfile(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if !ValidID(id) {
		return ErrProfileNotFound
	}
	db, err := s.Memory.Open(ctx, false)
	if err != nil {
		return err
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM profiles`).Scan(&count); err != nil {
		return err
	}
	if count <= 1 {
		return errors.New("at least one agent profile is required")
	}
	res, err := db.ExecContext(ctx, `DELETE FROM profiles WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrProfileNotFound
	}
	return nil
}

func (s *Profiles) DefaultProfileID(ctx context.Context) string {
	if s == nil {
		return "operator"
	}
	if profiles, err := s.ListAgentProfiles(ctx); err == nil && len(profiles) > 0 {
		for _, p := range profiles {
			if p.ID == "operator" {
				return p.ID
			}
		}
		return profiles[0].ID
	}
	return "operator"
}
