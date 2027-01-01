package providers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fased-ai/fased-app/internal/agents"
)

func (s *Connections) usageModel(p, id string) (CurrentModel, bool) {
	var m CurrentModel
	var ok bool
	if s.Dir != "" {
		m, ok = s.ResolveManifestModel(p, id)
	}
	if !ok {
		for _, candidate := range RegistryForProvider(p).Models {
			if candidate.ID == id {
				m, ok = candidate, true
				break
			}
		}
	}
	return m, ok
}

func (s *Connections) EstimateCost(provider, modelID string, input, cached, output int64) (int64, bool) {
	m, _ := s.usageModel(provider, modelID)
	return m.estimate(provider, input, cached, output)
}

func (m CurrentModel) estimate(provider string, input, cached, output int64) (int64, bool) {
	return agents.EstimateModelCostMicroUSD(provider, m.ID, input, cached, output, func(string, string) (agents.ModelPricing, bool) {
		return agents.ModelPricing{Input: m.Input, Cached: m.Cached, Output: m.Output, Currency: m.Currency}, true
	})
}

// GetAgentV2Usage aggregates assistant turn counts, token usage, and estimated USD
// costs from agents.sqlite for a profile (or all profiles when profileID is empty).
func (s *Connections) GetAgentV2Usage(ctx context.Context, profileID string, days int) (agents.UsageSummary, error) {
	if days < 0 || days > 365 {
		return agents.UsageSummary{}, errors.New("days must be between 0 and 365")
	}
	profileID = strings.TrimSpace(profileID)
	var since int64
	if days > 0 {
		since = s.Now().Unix() - int64(days)*86400
	}
	out := agents.UsageSummary{
		ProfileID: profileID,
		Days:      days,
		Since:     since,
		Models:    []agents.UsageModelRow{},
	}
	if s.AgentPool() == nil {
		if _, err := os.Stat(filepath.Join(s.Dir, "agents.sqlite")); errors.Is(err, os.ErrNotExist) {
			return out, nil
		}
	}
	db, err := s.AgentReader(ctx)
	if err != nil {
		return agents.UsageSummary{}, err
	}

	var where strings.Builder
	where.WriteString(`m.role = 'assistant' AND (m.status != 'error' OR m.input_tokens > 0 OR m.output_tokens > 0)`)
	var args []any
	if profileID != "" {
		where.WriteString(` AND t.profile_id = ?`)
		args = append(args, profileID)
	}
	if since > 0 {
		where.WriteString(` AND m.created_at >= ?`)
		args = append(args, since)
	}

	query := `
SELECT COALESCE(NULLIF(TRIM(m.provider), ''), ''),
       COALESCE(NULLIF(TRIM(m.model), ''), ''),
       COUNT(*),
       COALESCE(SUM(m.input_tokens), 0),
       COALESCE(SUM(m.cached_tokens), 0),
       COALESCE(SUM(m.output_tokens), 0)
FROM messages m
JOIN threads t ON t.id = m.thread_id
WHERE ` + where.String() + `
GROUP BY 1, 2
`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return agents.UsageSummary{}, err
	}
	defer rows.Close()

	for rows.Next() {
		var row agents.UsageModelRow
		if err := rows.Scan(&row.Provider, &row.Model, &row.Turns, &row.InputTokens, &row.CachedTokens, &row.OutputTokens); err != nil {
			return agents.UsageSummary{}, err
		}
		row.TotalTokens = row.InputTokens + row.OutputTokens
		cost, known := s.EstimateCost(row.Provider, row.Model, row.InputTokens, row.CachedTokens, row.OutputTokens)
		row.EstimatedCostUS = cost
		row.CostKnown = known

		out.Turns += row.Turns
		out.InputTokens += row.InputTokens
		out.CachedTokens += row.CachedTokens
		out.OutputTokens += row.OutputTokens
		out.TotalTokens += row.TotalTokens
		if known {
			out.EstimatedCostUS += cost
			out.CostKnown = true
		} else {
			out.UnpricedTurns += row.Turns
		}
		out.Models = append(out.Models, row)
	}
	if err := rows.Err(); err != nil {
		return agents.UsageSummary{}, err
	}

	sort.Slice(out.Models, func(i, j int) bool {
		if out.Models[i].TotalTokens != out.Models[j].TotalTokens {
			return out.Models[i].TotalTokens > out.Models[j].TotalTokens
		}
		if out.Models[i].Turns != out.Models[j].Turns {
			return out.Models[i].Turns > out.Models[j].Turns
		}
		if out.Models[i].Provider != out.Models[j].Provider {
			return out.Models[i].Provider < out.Models[j].Provider
		}
		return out.Models[i].Model < out.Models[j].Model
	})
	return out, nil
}
