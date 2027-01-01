package hub

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
)

type TaskAccess struct {
	GetTask        func(context.Context, string) (tasks.Task, error)
	ListTasks      func(context.Context, tasks.TaskFilter) ([]tasks.Task, error)
	ListRevisions  func(context.Context, string, int) ([]tasks.TaskRevision, error)
	CreateTask     func(context.Context, tasks.Task) (tasks.Task, error)
	PauseForScript func(context.Context, string) error
}
type Scripts interface {
	GetScript(context.Context, string) (quantlab.ScriptRecord, bool, error)
	SaveScript(context.Context, quantlab.ScriptInput) (quantlab.ScriptRecord, error)
	ListRuns(context.Context, int) ([]quantlab.ValidationRunSummary, error)
}
type Watchlists interface {
	ListWatchlists(context.Context) ([]marketdata.Watchlist, error)
	SaveWatchlist(context.Context, marketdata.Watchlist) (marketdata.Watchlist, error)
}
type Lessons interface {
	ListLessons(context.Context, int) ([]desk.LessonRecord, error)
	SaveLesson(context.Context, desk.LessonInput) (desk.LessonRecord, error)
}

// Deployment binds a verified catalog to the destination services of one workspace.
// Each destination still owns its validation, persistence and activation rules.
type Deployment struct {
	Catalog      func() (*Service, error)
	Tasks        func() (TaskAccess, error)
	Research     func() (Scripts, error)
	Market       func() (Watchlists, error)
	Desk         func() (Lessons, error)
	PaperResults func(context.Context, string, int64) ([]float64, error)
	ImportSkill  func(context.Context, string, string, string) error
	Dir          string
	Secrets      func() providersecrets.Source
	Now          func() time.Time
}

// InstallReview pins the verified package presented to the owner. Chat cannot
// authorize overwrite, copy or binding overrides through extra tool arguments.
type InstallReview struct {
	ID              string `json:"id"`
	Version         string `json:"version"`
	Kind            string `json:"kind"`
	Name            string `json:"name"`
	TrustTier       string `json:"trustTier"`
	AuthorPubKeyHex string `json:"authorPubKeyHex"`
	PayloadSHA256   string `json:"payloadSha256"`
	PayloadPreview  string `json:"payloadPreview"`
}

func (pkg Package) installReview() InstallReview {
	snippet := strings.TrimSpace(pkg.Payload)
	if len(snippet) > 220 {
		snippet = strings.ToValidUTF8(snippet[:220], "") + "…"
	}
	return InstallReview{ID: pkg.ID, Version: pkg.Version, Kind: pkg.Kind, Name: pkg.Name, TrustTier: pkg.TrustTier, AuthorPubKeyHex: pkg.AuthorPubKeyHex, PayloadSHA256: pkg.PayloadSHA256, PayloadPreview: snippet}
}

func (s *Service) PreviewInstall(ctx context.Context, req InstallRequest) (InstallReview, error) {
	if req.OverwriteConfirm || req.InstallAsCopy || req.Bindings != nil {
		return InstallReview{}, errors.New("use Hub for collision or binding choices")
	}
	pkg, err := s.installPackage(ctx, req)
	if err != nil {
		return InstallReview{}, err
	}
	return pkg.installReview(), nil
}

func (s *Service) installPackage(ctx context.Context, req InstallRequest) (Package, error) {
	if strings.TrimSpace(req.ID) == "" {
		return Package{}, errors.New("hub package id required")
	}
	pkg, err := s.GetVersion(ctx, req.ID, req.Version)
	if err != nil {
		return Package{}, err
	}
	if want := strings.TrimSpace(req.PayloadSHA256); want != "" && !strings.EqualFold(pkg.PayloadSHA256, want) {
		return Package{}, ErrInstallHashMismatch
	}
	return pkg, nil
}

func (s *Deployment) InstallReviewed(ctx context.Context, review InstallReview) (Package, error) {
	if review.ID == "" || review.Version == "" || review.PayloadSHA256 == "" || review.AuthorPubKeyHex == "" {
		return Package{}, errors.New("hub install approval requires pinned id, version, authorPubKeyHex and payloadSha256 (TOCTOU blocked)")
	}
	return s.Install(ctx, InstallRequest{ID: review.ID, Version: review.Version, PayloadSHA256: review.PayloadSHA256, review: &review})
}

func (s *Deployment) Install(ctx context.Context, req InstallRequest) (Package, error) {
	rt, err := s.Catalog()
	if err != nil {
		return Package{}, err
	}
	verifiedPkg, err := rt.installPackage(ctx, req)
	if err != nil {
		return Package{}, err
	}
	if req.review != nil && verifiedPkg.installReview() != *req.review {
		return Package{}, errors.New("hub package changed since approval preview")
	}
	target, summary, err := s.deploy(ctx, &verifiedPkg, req)
	if err != nil {
		return Package{}, err
	}
	if err := rt.store.markInstalled(ctx, verifiedPkg); err != nil {
		return Package{}, err
	}
	verifiedPkg.Installed = true
	verifiedPkg.PaperReplay = replayCompatibility(verifiedPkg, req.Bindings)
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
	case "grantid", "scriptdigests", "connectionref", "aiprovider", "aimodel", "mcpread", "disclosure", "isolatedruntime",
		"wallethandle", "walletid", "accountid", "broker", "apikey", "api_key", "secret", "privatekey", "private_key",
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
					if n.Kind == tasks.NodeKindAIGovernor {
						delete(clean, "provider")
						delete(clean, "model")
					}
					clone.Nodes[i].Config = clean
				}
			}
		}
	}
	return &clone
}

// Share authoring inputs only. Grants, local routes and activation evidence
// belong to the receiving instance, even for older packages and forks.
func portableAttachments(a *tasks.TaskAttachments) *tasks.TaskAttachments {
	if a == nil || (a.PersonaID == "" && len(a.SkillIDs) == 0 && a.StrategyID == "" && a.ScriptID == "" && a.HybridCadenceSec == 0 && a.PromptTemplate == "") {
		return nil
	}
	return &tasks.TaskAttachments{PersonaID: a.PersonaID, SkillIDs: append([]string(nil), a.SkillIDs...), StrategyID: a.StrategyID, ScriptID: a.ScriptID, HybridCadenceSec: a.HybridCadenceSec, PromptTemplate: sanitizeTextForExport(a.PromptTemplate)}
}

func serializeTaskNonCustodialPayload(t tasks.Task) TaskFlowPayload {
	spec := t.ScheduleSpec
	spec.RunAt = 0
	attPtr := portableAttachments(&t.Attachments)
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
	cleanGraph := SanitizeWorkflowGraphForExport(t.GraphOrDefault())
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
				if existingTasks, lErr := eng.ListTasks(ctx, tasks.TaskFilter{}); lErr == nil {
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
		// Preserve a distinct suffix even for 64-byte IDs with a shared prefix.
		clean = strings.TrimRight(clean[:51], "-") + "-" + HashPayload(baseID)[:12]
	}
	return clean
}

// Watchlists and desk lessons share the same collision rules. A copy
// cannot replace an earlier import, even with overwrite confirmation.
func listTarget[T any](id, kind string, req InstallRequest, items []T, key func(T) string) (string, error) {
	target := id
	copyID := hubCopyTargetID(id)
	var copyExists bool
	for _, item := range items {
		name := key(item)
		if strings.EqualFold(name, copyID) {
			copyExists = true
		}
		if strings.EqualFold(name, id) {
			if req.InstallAsCopy {
				target = copyID
			} else if !req.OverwriteConfirm {
				return "", fmt.Errorf("%w: local %s %q already exists", ErrLocalCollision, kind, id)
			}
		}
	}
	if req.InstallAsCopy && target == copyID && copyExists {
		return "", fmt.Errorf("%w: %s copy %q already exists", ErrLocalCollision, kind, target)
	}
	return target, nil
}

// Destination writers enforce the same decision at commit time. The initial
// lookup alone cannot protect an item saved while the import is in progress.
func destinationError(id string, err error) error {
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%w: destination %q already exists", ErrLocalCollision, id)
	}
	return err
}

func (s *Deployment) deploy(ctx context.Context, result *Package, req InstallRequest) (string, string, error) {
	// Keep the signed catalog identity distinct from the destination selected locally.
	pkg := *result

	switch pkg.Kind {
	case KindFasedScript:
		ql, err := s.Research()
		if err != nil {
			return "", "", err
		}
		targetID := pkg.ID
		existing, found, err := ql.GetScript(ctx, targetID)
		if err != nil {
			return "", "", err
		}
		overwritingLocal := found && (existing.BuiltIn || !existing.UntrustedHub)
		if found && req.InstallAsCopy {
			targetID = hubCopyTargetID(pkg.ID)
			if _, taken, err := ql.GetScript(ctx, targetID); err != nil {
				return "", "", err
			} else if taken {
				return "", "", fmt.Errorf("%w: script copy %q already exists", ErrLocalCollision, targetID)
			}
			overwritingLocal = false
		} else if overwritingLocal {
			if !req.OverwriteConfirm {
				return "", "", fmt.Errorf("%w: local custom script %q already exists", ErrLocalCollision, targetID)
			}
			if existing.BuiltIn {
				return "", "", errors.New("built-in FasedScript template cannot be overwritten; install as copy")
			}
		}
		isUntrustedHub := pkg.TrustTier != TrustTierBuiltin
		if _, err := ql.SaveScript(ctx, quantlab.ScriptInput{
			CreateOnly:       !found || req.InstallAsCopy,
			RequireHubOrigin: found && existing.UntrustedHub && !req.InstallAsCopy,
			ID:               targetID,
			Name:             pkg.Name,
			Category:         pkg.Category,
			Description:      cmp.Or(strings.TrimSpace(pkg.Description), fmt.Sprintf("Installed from Community Hub (%s)", pkg.Version)),
			Source:           pkg.Payload,
			UntrustedHub:     isUntrustedHub,
		}); err != nil {
			return "", "", destinationError(targetID, err)
		}
		if overwritingLocal || isUntrustedHub {
			eng, err := s.Tasks()
			if err == nil {
				err = eng.PauseForScript(ctx, targetID)
			}
			if err != nil {
				return "", "", fmt.Errorf("script saved but dependent tasks require review: %w", err)
			}
		}
		result.DeployedID = targetID
		return "quantlab", fmt.Sprintf("Saved FasedScript %s", targetID), nil

	case KindWatchlistPack:
		md, err := s.Market()
		if err != nil {
			return "", "", err
		}
		itemsOnDisk, err := md.ListWatchlists(ctx)
		if err != nil {
			return "", "", err
		}
		targetID, err := listTarget(pkg.ID, "watchlist", req, itemsOnDisk, func(item marketdata.Watchlist) string { return item.ID })
		if err != nil {
			return "", "", err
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
			CreateOnly: req.InstallAsCopy || !req.OverwriteConfirm,
			ID:         targetID,
			Name:       pkg.Name,
			Items:      items,
		}); err != nil {
			return "", "", destinationError(targetID, err)
		}
		result.DeployedID = targetID
		return "marketdata", fmt.Sprintf("Saved watchlist %s (%d items)", targetID, len(items)), nil

	case KindDeskBlueprint:
		ds, err := s.Desk()
		if err != nil {
			return "", "", err
		}
		itemsOnDisk, err := ds.ListLessons(ctx, 500)
		if err != nil {
			return "", "", err
		}
		targetID, err := listTarget(pkg.ID, "desk lesson", req, itemsOnDisk, func(item desk.LessonRecord) string { return item.ID })
		if err != nil {
			return "", "", err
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
			CreateOnly: req.InstallAsCopy || !req.OverwriteConfirm,
			ID:         targetID,
			Category:   cat,
			Symbol:     bp.Symbol,
			Rule:       rule,
		}); err != nil {
			return "", "", destinationError(targetID, err)
		}
		result.DeployedID = targetID
		return "desk", fmt.Sprintf("Saved desk blueprint %s", targetID), nil

	case KindSkill:
		if err := s.ImportSkill(ctx, pkg.ID, pkg.Name, pkg.Payload); err != nil {
			return "", "", err
		}
		return "agent_memory", fmt.Sprintf("Saved untrusted hub skill %s", pkg.ID), nil

	case KindTaskFlow:
		eng, err := s.Tasks()
		if err != nil {
			return "", "", err
		}
		draft, err := taskFlowDraft(pkg, req.Bindings)
		if err != nil {
			return "", "", err
		}
		created, err := eng.importDraft(ctx, pkg, draft, req.InstallAsCopy)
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

// The task commit precedes catalog marking or fork export. The Tasks primary
// key admits one writer even across retries. Never replace an edited draft.
func (eng TaskAccess) importDraft(ctx context.Context, pkg Package, draft tasks.Task, asCopy bool) (tasks.Task, error) {
	draft.ID = importedTaskID(pkg, draft, asCopy)
	existing, err := eng.GetTask(ctx, draft.ID)
	if errors.Is(err, tasks.ErrTaskNotFound) {
		return eng.CreateTask(ctx, draft)
	}
	if err != nil {
		return tasks.Task{}, err
	}
	if err := tasks.NormalizeAndValidate(&draft); err != nil {
		return tasks.Task{}, err
	}
	if existing.CreatedVia != draft.CreatedVia || existing.TemplateID != draft.TemplateID ||
		existing.Status != tasks.StatusDraft || existing.Name != draft.Name ||
		existing.PolicyHash != draft.PolicyHash || tasks.ComputeTaskPolicyHash(existing) != draft.PolicyHash {
		return tasks.Task{}, ErrLocalCollision
	}
	return existing, nil
}

// Both catalog installation and forking start from the same restricted draft.
func taskFlowDraft(pkg Package, bindings *InstallBindings) (tasks.Task, error) {
	var flow TaskFlowPayload
	if err := json.Unmarshal([]byte(pkg.Payload), &flow); err != nil {
		return tasks.Task{}, fmt.Errorf("invalid task_flow payload: %w", err)
	}
	if flow.WorkflowGraph != nil {
		if err := tasks.ValidateWorkflowGraph(flow.WorkflowGraph); err != nil {
			return tasks.Task{}, err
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
	if clean := portableAttachments(flow.Attachments); clean != nil {
		att = *clean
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
	graph := SanitizeWorkflowGraphForExport(flow.WorkflowGraph)
	if graph != nil && bindings != nil {
		// Only replace copies of the original default. Independent markets
		// require a separate edit, never silently redirect a second leg.
		for _, binding := range []struct{ key, before, after string }{
			{"venue", flow.Venue, boundVenue}, {"symbol", flow.Symbol, boundSymbol},
		} {
			if binding.before == binding.after {
				continue
			}
			for _, node := range graph.Nodes {
				v := node.Config[binding.key]
				if v == nil || v == "" || v == binding.after {
					continue
				}
				if v != binding.before {
					return tasks.Task{}, fmt.Errorf("review independent %s on node %s before rebinding", binding.key, node.ID)
				}
				node.Config[binding.key] = binding.after
			}
		}
	}
	// Third-party Hub visual task flows always install as Paper + manual Draft + Tainted so the owner reviews before activating.
	return tasks.Task{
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
		WorkflowGraph:    graph,
		TemplateID:       pkg.ID,
		Status:           tasks.StatusDraft,
		Tainted:          true,
		CreatedVia:       "hub"}, nil
}

func importedTaskID(pkg Package, draft tasks.Task, asCopy bool) string {
	key := fmt.Sprintf("%s|%s|%s|%s|%s|%t|%s", pkg.ID, pkg.Version, pkg.AuthorPubKeyHex, pkg.PayloadSHA256, draft.CreatedVia, asCopy, draft.Name)
	return "tsk_" + HashPayload(key)[:24]
}

// VerifiedSignalSource accepts only an unchanged local import of the current
// signed flow. The script is checked independently against its installed bytes.
func (s *Service) VerifiedSignalSource(ctx context.Context, task tasks.Task) (string, error) {
	pkg, err := s.GetVerified(ctx, task.TemplateID)
	if err != nil || pkg.Kind != KindTaskFlow || !pkg.Installed {
		return "", ErrInstallHashMismatch
	}
	draft, err := taskFlowDraft(pkg, nil)
	if err != nil || draft.WorkflowGraph == nil || len(draft.WorkflowGraph.Nodes) != 5 {
		return "", ErrInstallHashMismatch
	}
	draft.ID = importedTaskID(pkg, draft, false)
	if draft.ID != task.ID || tasks.NormalizeAndValidate(&draft) != nil || draft.PolicyHash != tasks.ComputeTaskPolicyHash(task) {
		return "", ErrInstallHashMismatch
	}
	id, _ := draft.WorkflowGraph.Nodes[2].Config["scriptId"].(string)
	script, err := s.GetVerified(ctx, id)
	if err != nil || script.Kind != KindFasedScript || script.ID != id || !script.Installed {
		return "", errors.New("install the matching verified Hub script before preview")
	}
	return script.Payload, nil
}
