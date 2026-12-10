package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func roundProof2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

// buildAnonymizedPaperProof summarizes closed Paper trading positions for a specific task
// over the trailing windowDays (7–30 days) with zero wallet addresses, account IDs, or symbols.
func (s *Store) buildAnonymizedPaperProof(ctx context.Context, taskID string, windowDays int) *hub.PaperJournalProof {
	nowSec := s.now().Unix()
	if windowDays < 7 {
		windowDays = 7
	} else if windowDays > 30 {
		windowDays = 30
	}
	cutoffSec := nowSec - int64(windowDays)*86400

	var (
		tradeCount int
		wins       int
		grossWin   float64
		grossLoss  float64
		netPnL     float64
	)

	if ts, err := s.tradeService(); err == nil && ts != nil {
		if snap, sErr := ts.GetSnapshot(ctx); sErr == nil {
			for _, pos := range snap.PaperPositions {
				if taskID != "" && strings.TrimSpace(pos.TaskID) != strings.TrimSpace(taskID) {
					continue
				}
				if strings.EqualFold(strings.TrimSpace(pos.Status), "open") {
					continue
				}
				tsAt := pos.ClosedAt
				if tsAt <= 0 {
					tsAt = pos.UpdatedAt
				}
				if tsAt > 0 && tsAt < cutoffSec {
					continue
				}
				tradeCount++
				pnl := pos.RealizedPnLUSD
				netPnL += pnl
				if pnl > 0 {
					wins++
					grossWin += pnl
				} else if pnl < 0 {
					grossLoss += math.Abs(pnl)
				}
			}
		}
	}

	winRate := 0.0
	if tradeCount > 0 {
		winRate = roundProof2((float64(wins) / float64(tradeCount)) * 100.0)
	}
	pf := 0.0
	if grossLoss > 0 {
		pf = roundProof2(grossWin / grossLoss)
	} else if grossWin > 0 {
		pf = 99.99
	}

	return &hub.PaperJournalProof{
		WindowDays:   windowDays,
		TradeCount:   tradeCount,
		WinRatePct:   winRate,
		NetPnLUSD:    roundProof2(netPnL),
		ProfitFactor: pf,
		Anonymized:   true,
		GeneratedAt:  nowSec,
	}
}

// forkHubTaskFlowPackage creates a local Paper+Draft+Manual+Tainted Task clone from a verified
// Hub KindTaskFlow package and exports an author-signed forked Hub package carrying forkedFrom lineage.
func (s *Store) forkHubTaskFlowPackage(ctx context.Context, packageID, name, authorName, version string, bindings *hub.InstallBindings) (map[string]any, error) {
	packageID = strings.TrimSpace(packageID)
	if packageID == "" {
		return nil, errors.New("packageId required")
	}
	rt, err := s.ensureStage6Runtime()
	if err != nil {
		return nil, err
	}
	src, err := rt.hub.GetVerified(ctx, packageID)
	if err != nil {
		return nil, err
	}
	if src.Kind != hub.KindTaskFlow {
		return nil, fmt.Errorf("only task_flow packages can be forked (got %q)", src.Kind)
	}

	var flow hubTaskFlowPayload
	if err := json.Unmarshal([]byte(src.Payload), &flow); err != nil {
		return nil, fmt.Errorf("invalid task_flow payload: %w", err)
	}
	if flow.WorkflowGraph != nil {
		if err := tasks.ValidateWorkflowGraph(flow.WorkflowGraph); err != nil {
			return nil, err
		}
	}

	eng, err := s.tasksEngine()
	if err != nil {
		return nil, err
	}

	domain := tasks.GoalDomain(strings.TrimSpace(flow.GoalDomain))
	if domain == "" {
		domain = tasks.GoalTrading
	}
	schedKind := tasks.ScheduleKind(strings.TrimSpace(flow.ScheduleKind))
	if schedKind == "" {
		schedKind = tasks.ScheduleInterval
	}
	execMode := tasks.ExecMode(strings.TrimSpace(flow.ExecMode))
	if execMode == "" {
		execMode = tasks.ExecHybrid
	}
	schedSpec := tasks.ScheduleSpec{
		IntervalSec: flow.IntervalSec,
		CronExpr:    flow.CronExpr,
	}
	if flow.ScheduleSpec != nil {
		schedSpec = *flow.ScheduleSpec
		if schedSpec.IntervalSec <= 0 {
			schedSpec.IntervalSec = flow.IntervalSec
		}
		if strings.TrimSpace(schedSpec.CronExpr) == "" {
			schedSpec.CronExpr = flow.CronExpr
		}
		schedSpec.RunAt = 0
	}
	var att tasks.TaskAttachments
	if flow.Attachments != nil {
		att = *flow.Attachments
	}
	var con tasks.TaskConstraints
	if flow.Constraints != nil {
		con = *flow.Constraints
	}
	var ref tasks.ReflectionPolicy
	if flow.ReflectionPolicy != nil {
		ref = *flow.ReflectionPolicy
	}

	boundVenue := flow.Venue
	boundSymbol := flow.Symbol
	if bindings != nil {
		if v := strings.TrimSpace(bindings.Venue); v != "" {
			boundVenue = v
		}
		if sym := strings.ToUpper(strings.TrimSpace(bindings.Symbol)); sym != "" {
			boundSymbol = sym
		}
		if bindings.MaxSpendUSD > 0 {
			con.MaxSpendUSD = bindings.MaxSpendUSD
		}
		if bindings.DailyLossCapUSD > 0 {
			con.DailyLossCapUSD = bindings.DailyLossCapUSD
		}
	}

	forkName := strings.TrimSpace(name)
	if forkName == "" {
		baseName := nonEmpty(strings.TrimSpace(flow.Name), src.Name)
		forkName = baseName + " Fork"
	}

	// Avoid slug collision with existing packages when forking repeatedly with default name.
	if strings.TrimSpace(name) == "" {
		if listView, lErr := rt.hub.List(ctx); lErr == nil {
			existingIDs := make(map[string]bool, len(listView.Packages))
			for _, p := range listView.Packages {
				existingIDs[p.ID] = true
			}
			candidate := hubTaskFlowSlug(forkName)
			for i := 2; i <= 50 && existingIDs[candidate]; i++ {
				forkName = fmt.Sprintf("%s Fork %d", nonEmpty(strings.TrimSpace(flow.Name), src.Name), i)
				candidate = hubTaskFlowSlug(forkName)
			}
		}
	}

	created, err := eng.CreateTask(ctx, tasks.Task{
		Name:           forkName,
		GoalDomain:     domain,
		GoalObjective:  nonEmpty(strings.TrimSpace(flow.GoalObjective), src.Description),
		ScheduleKind:   schedKind,
		ScheduleSpec:   schedSpec,
		ExecMode:       execMode,
		ApprovalPolicy: tasks.ApprovalManual,
		ExecutionBinding: tasks.ExecutionBinding{
			AccountID:            "paper",
			Venue:                boundVenue,
			Symbol:               boundSymbol,
			Cluster:              flow.Cluster,
			NotificationChannels: append([]string(nil), flow.NotificationChannels...),
		},
		Attachments:      att,
		Constraints:      con,
		ReflectionPolicy: ref,
		WorkflowGraph:    sanitizeWorkflowGraphForExport(flow.WorkflowGraph),
		TemplateID:       src.ID,
		Status:           tasks.StatusDraft,
		Tainted:          true,
		CreatedVia:       "hub_fork",
	})
	if err != nil {
		return nil, err
	}

	forkOrigin := &hub.ForkOrigin{
		PackageID: src.ID,
		Version:   src.Version,
		SHA256:    src.PayloadSHA256,
		Author:    src.AuthorName,
	}

	forkedPkg, err := s.exportTaskAsHubPackageWithOptions(
		ctx,
		created.ID,
		authorName,
		src.Description,
		nonEmpty(strings.TrimSpace(version), "1.0.0"),
		0,
		0,
		forkOrigin,
		false,
		0,
	)
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"task":       created,
		"package":    forkedPkg,
		"forkedFrom": forkOrigin,
	}, nil
}

func hubTaskFlowSlug(name string) string {
	slug := strings.ToLower(strings.TrimSpace(name))
	var cleanSlug strings.Builder
	lastDash := false
	for _, r := range slug {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cleanSlug.WriteRune(r)
			lastDash = false
		} else if !lastDash && cleanSlug.Len() > 0 {
			cleanSlug.WriteByte('-')
			lastDash = true
		}
		if cleanSlug.Len() >= 48 {
			break
		}
	}
	pkgID := "flow-" + strings.Trim(cleanSlug.String(), "-")
	if len(pkgID) < 8 {
		pkgID = "flow-custom-task"
	}
	return pkgID
}
