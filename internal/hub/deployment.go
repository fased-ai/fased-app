package hub

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

// Deployment binds a verified catalog to the destination services of one workspace.
// Each destination still owns its validation, persistence and activation rules.
type Deployment struct {
	Catalog  func() (*Service, error)
	Tasks    func() (*tasks.Engine, error)
	Research func() (*quantlab.Service, error)
	Market   func() (*marketdata.Service, error)
	Desk     func() (*desk.Service, error)
	Trade    func() (*trade.Service, error)
	Remember func(context.Context, agents.MemoryInput) (agents.AgentV2Memory, error)
	Dir      string
	Secrets  func() providersecrets.Source
	Now      func() time.Time
}

func (s *Deployment) Install(ctx context.Context, req InstallRequest) (Package, error) {
	rt, err := s.Catalog()
	if err != nil {
		return Package{}, err
	}
	cleanID := strings.ToLower(strings.TrimSpace(req.ID))
	cleanVer := strings.TrimSpace(req.Version)
	verifiedPkg, err := rt.GetVersion(ctx, cleanID, cleanVer)
	if err != nil {
		return Package{}, err
	}
	if wantHash := strings.ToLower(strings.TrimSpace(req.PayloadSHA256)); wantHash != "" {
		if !strings.EqualFold(verifiedPkg.PayloadSHA256, wantHash) {
			return Package{}, ErrInstallHashMismatch
		}
	}
	target, summary, err := s.deploy(ctx, verifiedPkg, req)
	if err != nil {
		return Package{}, err
	}
	if err := rt.store.markInstalled(ctx, verifiedPkg.ID); err != nil {
		return Package{}, err
	}
	verifiedPkg.Installed = true
	verifiedPkg.DeployedTarget = target
	verifiedPkg.DeployedSummary = summary
	return verifiedPkg, nil
}

type TaskFlowPayload struct {
	SchemaVersion        int                     `json:"schemaVersion,omitempty"`
	Name                 string                  `json:"name"`
	GoalDomain           string                  `json:"goalDomain"`
	GoalObjective        string                  `json:"goalObjective"`
	ScheduleKind         string                  `json:"scheduleKind"`
	IntervalSec          int64                   `json:"intervalSec,omitempty"`
	CronExpr             string                  `json:"cronExpr,omitempty"`
	ScheduleSpec         *tasks.ScheduleSpec     `json:"scheduleSpec,omitempty"`
	ExecMode             string                  `json:"execMode"`
	Venue                string                  `json:"venue,omitempty"`
	Symbol               string                  `json:"symbol,omitempty"`
	Cluster              string                  `json:"cluster,omitempty"`
	NotificationChannels []string                `json:"notificationChannels,omitempty"`
	Attachments          *tasks.TaskAttachments  `json:"attachments,omitempty"`
	Constraints          *tasks.TaskConstraints  `json:"constraints,omitempty"`
	ReflectionPolicy     *tasks.ReflectionPolicy `json:"reflectionPolicy,omitempty"`
	WorkflowGraph        *tasks.WorkflowGraph    `json:"workflowGraph,omitempty"`
	Requires             *WorkflowBindingSlots   `json:"requires,omitempty"`
	Capabilities         *WorkflowCapabilities   `json:"capabilities,omitempty"`
	ForkedFrom           *ForkOrigin             `json:"forkedFrom,omitempty"`
	ProofReceipts        *ProofReceipts          `json:"proofReceipts,omitempty"`
}

var (
	exportURLCredRe   = regexp.MustCompile(`(?i)(https?://)([^/\s:@]+):([^/\s@]+)@`)
	exportQueryTokRe  = regexp.MustCompile(`(?i)([?&](?:api[_-]?key|apikey|token|secret|password|passphrase|auth|bearer|signature|sig)=)[^&\s"'` + "`" + `]+`)
	exportBearerRe    = regexp.MustCompile(`(?i)\b(bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	exportSecretKeyRe = regexp.MustCompile(`\b(sk-[A-Za-z0-9_-]{12,}|ghp_[A-Za-z0-9]{20,}|xox[baprs]-[A-Za-z0-9-]{12,})`)
)

func isSensitiveExportKey(k string) bool {
	lk := strings.ToLower(strings.TrimSpace(k))
	switch lk {
	case "wallethandle", "walletid", "accountid", "broker", "apikey", "api_key", "secret", "privatekey", "private_key",
		"passphrase", "password", "token", "accesstoken", "refreshtoken", "authorization", "cookie", "headers", "header",
		"webhooksecret", "webhookurl", "webhook_url", "credentials", "bearer", "x-api-key", "chatid", "chat_id", "telegramtoken":
		return true
	}
	for _, needle := range []string{"secret", "apikey", "api_key", "privatekey", "private_key", "passphrase", "password", "authorization", "bearer", "webhook"} {
		if strings.Contains(lk, needle) {
			return true
		}
	}
	return false
}

func sanitizeTextForExport(raw string) string {
	if raw == "" {
		return ""
	}
	out := exportURLCredRe.ReplaceAllString(raw, "${1}[REDACTED]@")
	out = exportQueryTokRe.ReplaceAllString(out, "${1}[REDACTED]")
	out = exportBearerRe.ReplaceAllString(out, "${1}[REDACTED]")
	out = exportSecretKeyRe.ReplaceAllString(out, "[REDACTED]")
	return out
}

func sanitizeExportValue(v any, depth int) any {
	if depth > 8 || v == nil {
		return nil
	}
	switch x := v.(type) {
	case string:
		return sanitizeTextForExport(x)
	case map[string]any:
		clean := make(map[string]any, len(x))
		for k, val := range x {
			if isSensitiveExportKey(k) {
				continue
			}
			clean[k] = sanitizeExportValue(val, depth+1)
		}
		return clean
	case []any:
		clean := make([]any, 0, len(x))
		for _, item := range x {
			clean = append(clean, sanitizeExportValue(item, depth+1))
		}
		return clean
	default:
		return v
	}
}

func SanitizeWorkflowGraphForExport(g *tasks.WorkflowGraph) *tasks.WorkflowGraph {
	if g == nil {
		return nil
	}
	clone := *g
	if len(g.Edges) > 0 {
		clone.Edges = make([]tasks.WorkflowEdge, len(g.Edges))
		for i, e := range g.Edges {
			clone.Edges[i] = e
			if len(e.PayloadMap) > 0 {
				pm := make(map[string]string, len(e.PayloadMap))
				for k, val := range e.PayloadMap {
					if isSensitiveExportKey(k) {
						continue
					}
					pm[k] = sanitizeTextForExport(val)
				}
				clone.Edges[i].PayloadMap = pm
			}
		}
	}
	if len(g.Nodes) > 0 {
		clone.Nodes = make([]tasks.WorkflowNode, len(g.Nodes))
		for i, n := range g.Nodes {
			clone.Nodes[i] = n
			clone.Nodes[i].Label = sanitizeTextForExport(n.Label)
			if len(n.Config) > 0 {
				if clean, ok := sanitizeExportValue(n.Config, 0).(map[string]any); ok {
					clone.Nodes[i].Config = clean
				}
			}
		}
	}
	return &clone
}

func serializeTaskNonCustodialPayload(t tasks.Task) TaskFlowPayload {
	graph := t.WorkflowGraph
	if graph == nil {
		def := tasks.DefaultWorkflowGraphForTask(t)
		graph = &def
	}
	spec := t.ScheduleSpec
	spec.RunAt = 0
	var attPtr *tasks.TaskAttachments
	if t.Attachments.PersonaID != "" || len(t.Attachments.SkillIDs) > 0 || t.Attachments.StrategyID != "" || t.Attachments.ScriptID != "" || t.Attachments.AIProvider != "" || t.Attachments.AIModel != "" || t.Attachments.HybridCadenceSec != 0 || t.Attachments.PromptTemplate != "" {
		cp := t.Attachments
		cp.PromptTemplate = sanitizeTextForExport(cp.PromptTemplate)
		if len(t.Attachments.SkillIDs) > 0 {
			cp.SkillIDs = append([]string(nil), t.Attachments.SkillIDs...)
		}
		attPtr = &cp
	}
	var conPtr *tasks.TaskConstraints
	if t.Constraints != (tasks.TaskConstraints{}) {
		cp := t.Constraints
		conPtr = &cp
	}
	var refPtr *tasks.ReflectionPolicy
	if t.ReflectionPolicy != (tasks.ReflectionPolicy{}) {
		cp := t.ReflectionPolicy
		refPtr = &cp
	}
	cleanGraph := SanitizeWorkflowGraphForExport(graph)
	slots, caps := ExtractWorkflowMetadata(string(t.ExecMode), t.ExecutionBinding.Venue, t.Attachments.ScriptID, cleanGraph)
	return TaskFlowPayload{
		SchemaVersion: 3,
		Name:          sanitizeTextForExport(t.Name),
		GoalDomain:    string(t.GoalDomain),
		GoalObjective: sanitizeTextForExport(t.GoalObjective),
		ScheduleKind:  string(t.ScheduleKind),
		IntervalSec:   spec.IntervalSec,
		CronExpr:      spec.CronExpr,
		ScheduleSpec:  &spec,
		ExecMode:      string(t.ExecMode),
		Venue:         t.ExecutionBinding.Venue,
		Symbol:        t.ExecutionBinding.Symbol,
		Cluster:       t.ExecutionBinding.Cluster,

		Attachments:      attPtr,
		Constraints:      conPtr,
		ReflectionPolicy: refPtr,
		WorkflowGraph:    cleanGraph,
		Requires:         &slots,
		Capabilities:     &caps,
	}
}

func prettyFormatHubPayload(kind, payload string) string {
	trimmed := strings.TrimSpace(payload)
	if kind == KindFasedScript || trimmed == "" {
		return payload
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(trimmed), "", "  "); err == nil {
		return buf.String()
	}
	return payload
}

func (s *Deployment) Diff(ctx context.Context, pkgID, version, against string) (PackageDiff, error) {
	rt, err := s.Catalog()
	if err != nil {
		return PackageDiff{}, err
	}
	targetPkg, err := rt.GetVersion(ctx, pkgID, version)
	if err != nil {
		return PackageDiff{}, err
	}
	targetFormatted := prettyFormatHubPayload(targetPkg.Kind, targetPkg.Payload)
	targetLabel := fmt.Sprintf("Hub v%s", targetPkg.Version)

	mode := strings.ToLower(strings.TrimSpace(against))
	if mode == "" {
		mode = "local"
	}

	var basePayload string
	var baseLabel string

	if mode == "local" {
		switch targetPkg.Kind {
		case KindFasedScript:
			if ql, qErr := s.Research(); qErr == nil {
				if rec, ok, gErr := ql.GetScript(ctx, targetPkg.ID); gErr == nil && ok {
					basePayload = rec.Source
					baseLabel = fmt.Sprintf("Local script (%s)", rec.ID)
				}
			}
		case KindTaskFlow:
			if eng, tErr := s.Tasks(); tErr == nil {
				if existingTasks, lErr := eng.Store().ListTasks(ctx, tasks.TaskFilter{}); lErr == nil {
					for _, tk := range existingTasks {
						if tk.TemplateID == targetPkg.ID || strings.EqualFold(strings.TrimSpace(tk.Name), strings.TrimSpace(targetPkg.Name)) {
							if b, mErr := json.Marshal(serializeTaskNonCustodialPayload(tk)); mErr == nil {
								basePayload = prettyFormatHubPayload(targetPkg.Kind, string(b))
								baseLabel = fmt.Sprintf("Local workflow (%s)", tk.ID)
							}
							break
						}
					}
				}
			}
		}
	}

	if baseLabel == "" {
		if vers, vErr := rt.ListVersions(ctx, targetPkg.ID); vErr == nil {
			for _, v := range vers {
				if v.Version != targetPkg.Version {
					if prevPkg, gErr := rt.GetVersion(ctx, targetPkg.ID, v.Version); gErr == nil {
						basePayload = prettyFormatHubPayload(prevPkg.Kind, prevPkg.Payload)
						baseLabel = fmt.Sprintf("Hub v%s", prevPkg.Version)
						mode = "previous"
						break
					}
				}
			}
		}
	}
	if baseLabel == "" {
		baseLabel = "Empty (new package)"
	}

	lines, adds, dels := ComputeLineDiff(basePayload, targetFormatted)
	return PackageDiff{
		PackageID:     targetPkg.ID,
		Version:       targetPkg.Version,
		TrustTier:     targetPkg.TrustTier,
		BaseLabel:     baseLabel,
		TargetLabel:   targetLabel,
		Against:       mode,
		Changed:       adds > 0 || dels > 0,
		Additions:     adds,
		Deletions:     dels,
		Lines:         lines,
		BasePayload:   basePayload,
		TargetPayload: targetFormatted,
	}, nil
}

func hubCopyTargetID(baseID string) string {
	clean := strings.ToLower(strings.TrimSpace(baseID))
	if !strings.HasPrefix(clean, "hub-") {
		clean = "hub-" + clean
	} else {
		clean = clean + "-copy"
	}
	if len(clean) > 64 {
		clean = strings.TrimRight(clean[:64], "-")
	}
	return clean
}

func (s *Deployment) pauseDependentTasks(ctx context.Context, scriptID string) {
	eng, err := s.Tasks()
	if err != nil || eng == nil {
		return
	}
	list, err := eng.Store().ListTasks(ctx, tasks.TaskFilter{})
	if err != nil {
		return
	}
	for _, tk := range list {
		uses := strings.EqualFold(strings.TrimSpace(tk.Attachments.ScriptID), scriptID)
		if !uses && tk.WorkflowGraph != nil {
			for _, n := range tk.WorkflowGraph.Nodes {
				if sid, ok := n.Config["scriptId"].(string); ok && strings.EqualFold(strings.TrimSpace(sid), scriptID) {
					uses = true
					break
				}
			}
		}
		if !uses {
			continue
		}
		updated := tk
		updated.Tainted = true
		if updated.ApprovalPolicy != tasks.ApprovalManual {
			updated.ApprovalPolicy = tasks.ApprovalManual
		}
		if updated.Status == tasks.StatusActive {
			updated.Status = tasks.StatusPaused
			updated.LastError = "bound script overwritten by Hub package; owner re-review required"
		}
		_, _ = eng.Store().UpdateTask(ctx, updated)
	}
}

func (s *Deployment) deploy(ctx context.Context, pkg Package, req InstallRequest) (string, string, error) {
	bindings := req.Bindings
	switch pkg.Kind {
	case KindFasedScript:
		ql, err := s.Research()
		if err != nil {
			return "", "", err
		}
		targetID := pkg.ID
		overwritingLocal := false
		if existing, found, gErr := ql.GetScript(ctx, targetID); gErr == nil && found {
			if existing.BuiltIn || !existing.UntrustedHub {
				if req.InstallAsCopy {
					targetID = hubCopyTargetID(pkg.ID)
				} else if !req.OverwriteConfirm {
					return "", "", fmt.Errorf("%w: local custom script %q already exists", ErrLocalCollision, targetID)
				} else if existing.BuiltIn {
					return "", "", errors.New("built-in FasedScript template cannot be overwritten; install as copy")
				} else {
					overwritingLocal = true
				}
			}
		}
		isUntrustedHub := pkg.TrustTier != TrustTierBuiltin
		if _, err := ql.SaveScript(ctx, quantlab.ScriptInput{
			ID:           targetID,
			Name:         pkg.Name,
			Category:     pkg.Category,
			Description:  cmp.Or(strings.TrimSpace(pkg.Description), fmt.Sprintf("Installed from Community Hub (%s)", pkg.Version)),
			Source:       pkg.Payload,
			UntrustedHub: isUntrustedHub,
		}); err != nil {
			return "", "", err
		}
		if overwritingLocal || isUntrustedHub {
			s.pauseDependentTasks(ctx, targetID)
		}
		return "quantlab", fmt.Sprintf("Saved FasedScript %s", targetID), nil

	case KindWatchlistPack:
		md, err := s.Market()
		if err != nil {
			return "", "", err
		}
		targetID := pkg.ID
		if existingList, lErr := md.ListWatchlists(ctx); lErr == nil {
			for _, wl := range existingList {
				if strings.EqualFold(wl.ID, targetID) && !strings.HasPrefix(strings.ToLower(wl.ID), "hub-") {
					if req.InstallAsCopy {
						targetID = hubCopyTargetID(pkg.ID)
					} else if !req.OverwriteConfirm {
						return "", "", fmt.Errorf("%w: local watchlist %q already exists", ErrLocalCollision, targetID)
					}
					break
				}
			}
		}
		var rawPack struct {
			Items   []marketdata.WatchlistItem `json:"items"`
			Venues  []string                   `json:"venues"`
			Symbols []string                   `json:"symbols"`
		}
		if err := json.Unmarshal([]byte(pkg.Payload), &rawPack); err != nil {
			return "", "", fmt.Errorf("invalid watchlist pack JSON: %w", err)
		}
		items := make([]marketdata.WatchlistItem, 0, len(rawPack.Items)+len(rawPack.Symbols))
		for _, it := range rawPack.Items {
			v, err := marketdata.NormalizeVenue(it.Venue)
			if err != nil {
				continue
			}
			sym, err := marketdata.NormalizeSymbol(it.Symbol)
			if err != nil {
				continue
			}
			items = append(items, marketdata.WatchlistItem{
				Venue:    v,
				Symbol:   sym,
				Label:    it.Label,
				Interval: it.Interval,
				Style:    it.Style,
			})
		}
		if len(items) == 0 && len(rawPack.Symbols) > 0 {
			cryptoVenue := marketdata.VenueHyperliquid
			hasAlpaca := false
			for _, rv := range rawPack.Venues {
				v, err := marketdata.NormalizeVenue(rv)
				if err != nil {
					continue
				}
				if v == marketdata.VenueAlpaca {
					hasAlpaca = true
				} else if cryptoVenue == marketdata.VenueHyperliquid && v != marketdata.VenueFRED && v != marketdata.VenueSEC {
					cryptoVenue = v
				}
			}
			equityTickers := map[string]bool{"SPY": true, "NVDA": true, "AAPL": true, "QQQ": true, "MSFT": true, "AMZN": true, "GOOGL": true, "META": true, "TSLA": true}
			for _, rs := range rawPack.Symbols {
				sym, err := marketdata.NormalizeSymbol(rs)
				if err != nil {
					continue
				}
				v := cryptoVenue
				if hasAlpaca && equityTickers[strings.ToUpper(sym)] {
					v = marketdata.VenueAlpaca
				}
				items = append(items, marketdata.WatchlistItem{Venue: v, Symbol: sym, Interval: "1h", Style: marketdata.StyleStandard})
			}
		}
		if len(items) == 0 {
			return "", "", errors.New("watchlist pack contained no valid items")
		}
		if _, err := md.SaveWatchlist(ctx, marketdata.Watchlist{
			ID:    targetID,
			Name:  pkg.Name,
			Items: items,
		}); err != nil {
			return "", "", err
		}
		return "marketdata", fmt.Sprintf("Saved watchlist %s (%d items)", targetID, len(items)), nil

	case KindDeskBlueprint:
		ds, err := s.Desk()
		if err != nil {
			return "", "", err
		}
		targetID := pkg.ID
		if lessons, lErr := ds.ListLessons(ctx, 500); lErr == nil {
			for _, ls := range lessons {
				if strings.EqualFold(ls.ID, targetID) && !strings.HasPrefix(strings.ToLower(ls.ID), "hub-") {
					if req.InstallAsCopy {
						targetID = hubCopyTargetID(pkg.ID)
					} else if !req.OverwriteConfirm {
						return "", "", fmt.Errorf("%w: local desk lesson %q already exists", ErrLocalCollision, targetID)
					}
					break
				}
			}
		}
		var bp struct {
			Category string `json:"category"`
			Symbol   string `json:"symbol"`
			Rule     string `json:"rule"`
		}
		_ = json.Unmarshal([]byte(pkg.Payload), &bp)
		rule := strings.TrimSpace(bp.Rule)
		if rule == "" {
			rule = strings.TrimSpace(pkg.Name + ": " + pkg.Payload)
		}
		if len(rule) > 512 {
			rule = rule[:512]
		}
		cat := strings.TrimSpace(bp.Category)
		if cat == "" {
			cat = "entry"
		}
		if _, err := ds.SaveLesson(ctx, desk.LessonInput{
			ID:       targetID,
			Category: cat,
			Symbol:   bp.Symbol,
			Rule:     rule,
		}); err != nil {
			return "", "", err
		}
		return "desk", fmt.Sprintf("Saved desk blueprint %s", targetID), nil

	case KindSkill:
		content := strings.TrimSpace(pkg.Payload)
		if len(content) > 16384 {
			content = content[:16384]
		}
		// Never promote third-party self-signed Hub skill packages into pinned global system prompts.
		if _, err := s.Remember(ctx, agents.MemoryInput{
			Scope:   "skill",
			Title:   pkg.Name,
			Content: content,
			Tags:    "hub,untrusted," + pkg.ID,
			Source:  "hub_untrusted",
			Pinned:  false,
		}); err != nil {
			return "", "", err
		}
		return "agent_memory", fmt.Sprintf("Saved untrusted hub skill %s", pkg.ID), nil

	case KindTaskFlow:
		eng, err := s.Tasks()
		if err != nil {
			return "", "", err
		}
		var flow TaskFlowPayload
		if err := json.Unmarshal([]byte(pkg.Payload), &flow); err != nil {
			return "", "", fmt.Errorf("invalid task_flow payload: %w", err)
		}
		if flow.WorkflowGraph != nil {
			if err := tasks.ValidateWorkflowGraph(flow.WorkflowGraph); err != nil {
				return "", "", err
			}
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
		// Apply optional user Bind & Review overrides while ALWAYS locking to Paper + Draft + Manual + Tainted.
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
		// Third-party Hub visual task flows always install as Paper + manual Draft + Tainted so the owner reviews before activating.
		created, err := eng.CreateTask(ctx, tasks.Task{
			Name:           cmp.Or(strings.TrimSpace(flow.Name), pkg.Name),
			GoalDomain:     domain,
			GoalObjective:  cmp.Or(strings.TrimSpace(flow.GoalObjective), pkg.Description),
			ScheduleKind:   schedKind,
			ScheduleSpec:   schedSpec,
			ExecMode:       execMode,
			ApprovalPolicy: tasks.ApprovalManual,
			ExecutionBinding: tasks.ExecutionBinding{
				Venue:   boundVenue,
				Symbol:  boundSymbol,
				Cluster: flow.Cluster,
			},
			Attachments:      att,
			Constraints:      con,
			ReflectionPolicy: ref,
			WorkflowGraph:    SanitizeWorkflowGraphForExport(flow.WorkflowGraph),
			TemplateID:       pkg.ID,
			Status:           tasks.StatusDraft,
			Tainted:          true,
			CreatedVia:       "hub",
		})
		if err != nil {
			return "", "", err
		}
		return "tasks", fmt.Sprintf("Installed draft visual flow %s (%s)", created.Name, created.ID), nil

	case KindWENCurve:
		rt, err := s.Catalog()
		if err != nil {
			return "", "", err
		}
		if err = rt.SaveWENCurve(pkg); err != nil {
			return "", "", err
		}
		return "wen_mining", fmt.Sprintf("Installed WEN mining curve %s", pkg.Name), nil

	default:
		return "", "", fmt.Errorf("unsupported hub package kind %q", pkg.Kind)
	}
}
