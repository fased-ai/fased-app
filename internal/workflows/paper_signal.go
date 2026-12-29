package workflows

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

// Only the owner's separate review enters this path. A research graph has no
// execution edge and neither a prompt nor a model response can supply an order.
func (s Runtime) PaperExit(ctx context.Context, id string, in trade.PaperExitRule) (trade.PaperExitReceipt, error) {
	eng, err := s.Tasks()
	if err != nil {
		return trade.PaperExitReceipt{}, err
	}
	desk, err := s.Trade()
	if err != nil {
		return trade.PaperExitReceipt{}, err
	}
	return desk.ReviewSignalExit(ctx, id, in, func(use func(context.Context, trade.PaperSignal) error) error {
		return eng.WithResearchReceipt(ctx, id, in.RunID, func(ctx context.Context, t tasks.Task, run tasks.TaskRun) error {
			signal, err := paperSignal(t, run, s.Now().Unix())
			if err != nil {
				return err
			}
			return use(ctx, signal)
		})
	})
}

func paperSignal(t tasks.Task, run tasks.TaskRun, now int64) (trade.PaperSignal, error) {
	var result struct {
		Research map[string]researchRecord `json:"research"`
	}
	var sig trade.PaperSignal
	invalid := errors.New("a fresh, cited directional classification is required")
	if json.Unmarshal([]byte(run.ResultJSON), &result) != nil || t.WorkflowGraph == nil {
		return sig, invalid
	}
	sig.Policy = t.PolicyHash
	sig.Expires = min(run.FinishedAt+300, t.Constraints.ExpiresAt)
	sig.ResultHash = fmt.Sprintf("%x", sha256.Sum256([]byte(run.ResultJSON)))
	scripts := make(map[string]bool)
	for _, n := range t.WorkflowGraph.Nodes {
		if n.Subtype != "fasedscript" {
			continue
		}
		venue := nonEmpty(configString(n.Config, "venue"), nonEmpty(t.ExecutionBinding.Venue, "hyperliquid"))
		symbol := nonEmpty(configString(n.Config, "symbol"), nonEmpty(t.ExecutionBinding.Symbol, "BTC"))
		if sig.Symbol != "" && (sig.Symbol != symbol || sig.Venue != venue) {
			return sig, invalid
		}
		sig.Venue, sig.Symbol = venue, symbol
		id := nonEmpty(configString(n.Config, "scriptId"), t.Attachments.ScriptID)
		scripts[id] = t.Attachments.ScriptDigests[id] != ""
	}
	for _, n := range t.WorkflowGraph.Nodes {
		if !n.ResearchNode() {
			continue
		}
		rec, ok := result.Research[n.ID]
		ref, model, err := t.AISelection(n)
		if err != nil || !ok || rec.Account != ref || rec.Model != model || rec.Kind != n.Subtype || rec.Expires <= now || rec.Expires > run.FinishedAt+300 {
			return sig, invalid
		}
		delete(result.Research, n.ID)
		sig.Expires = min(sig.Expires, rec.Expires)
		raw, err := json.Marshal(rec.Result)
		if err != nil {
			return sig, invalid
		}
		f, err := decodeFinding(rec.Kind, string(raw), len(rec.Evidence))
		if err != nil || *f.Abstain {
			return sig, invalid
		}
		for _, o := range rec.Evidence {
			bars := o.Unit == "closed_bars"
			if bars != (o.Source == "FasedScript") || bars && !scripts[o.ID] {
				return sig, invalid
			}
			if !o.valid(now) || o.Observed > run.FinishedAt || o.Source == "sample" {
				return sig, invalid
			}
			sig.Expires = min(sig.Expires, o.Observed+researchEvidenceLifetimeSeconds)
		}
		if rec.Kind != "classification" {
			continue
		}
		if sig.Node != "" || f.Signal == "neutral" {
			return sig, invalid
		}
		sig.Node, sig.Account, sig.Model, sig.Direction, sig.Confidence = n.ID, ref, model, f.Signal, *f.Confidence
		for _, i := range f.Sources {
			o := rec.Evidence[i-1]
			if (sig.Venue == "lighter_testnet" || sig.Venue == "hyperliquid_testnet") && !(o.Entry == "long" && f.Signal == "positive" || o.Entry == "short" && f.Signal == "negative") {
				return sig, invalid
			}
			sig.Citations = append(sig.Citations, trade.PaperCitation{Source: o.Source, ID: o.ID, Observed: o.Observed})
		}
	}
	if len(result.Research) != 0 || sig.Node == "" || sig.Expires <= now {
		return sig, invalid
	}
	sort.Slice(sig.Citations, func(i, j int) bool {
		a, b := sig.Citations[i], sig.Citations[j]
		if a.Source == b.Source {
			return a.ID < b.ID
		}
		return a.Source < b.Source
	})
	return sig, nil
}
