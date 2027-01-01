package tasks

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// WorkflowNodeKind classifies nodes on the n8n-style visual task canvas.
type WorkflowNodeKind string

const (
	NodeKindTrigger    WorkflowNodeKind = "trigger"
	NodeKindData       WorkflowNodeKind = "data"
	NodeKindCondition  WorkflowNodeKind = "condition"
	NodeKindAIGovernor WorkflowNodeKind = "ai_governor"
	NodeKindAction     WorkflowNodeKind = "action"
	NodeKindNotify     WorkflowNodeKind = "notify"
	NodeKindReflect    WorkflowNodeKind = "reflect"
)

const (
	MaxWorkflowNodes = 32
	MaxWorkflowEdges = 64
)

// WorkflowNode represents a draggable, typed node inside a Task's visual DAG canvas.
type WorkflowNode struct {
	ID      string           `json:"id"`
	Kind    WorkflowNodeKind `json:"kind"`
	Subtype string           `json:"subtype,omitempty"` // cron | event | market_candle | world_intel | fasedscript | threshold | llm_eval | wen_mine | trade_order | wallet_sweep | notify_alert | reflect_4gate
	Label   string           `json:"label"`
	X       float64          `json:"x"`
	Y       float64          `json:"y"`
	Config  map[string]any   `json:"config,omitempty"`
}

// WorkflowEdge links one node output port to a downstream node input port with a routing condition.
type WorkflowEdge struct {
	ID         string            `json:"id"`
	Source     string            `json:"source"`
	Target     string            `json:"target"`
	SourcePort string            `json:"sourcePort,omitempty"` // "" | out | true | false
	Condition  EdgeCondition     `json:"condition"`
	Label      string            `json:"label,omitempty"`
	PayloadMap map[string]string `json:"payloadMap,omitempty"`
}

// WorkflowViewport remembers the canvas pan/zoom camera state.
type WorkflowViewport struct {
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	Zoom float64 `json:"zoom"`
}

// WorkflowGraph stores the typed visual n8n-style DAG layout and node wiring for a Task.
type WorkflowGraph struct {
	Version  int              `json:"version"`
	Nodes    []WorkflowNode   `json:"nodes"`
	Edges    []WorkflowEdge   `json:"edges"`
	Viewport WorkflowViewport `json:"viewport"`
}

// NodeTrace records the execution status and summary of a single node inside a workflow graph run.
type NodeTrace struct {
	NodeID     string           `json:"nodeId"`
	Kind       WorkflowNodeKind `json:"kind"`
	Subtype    string           `json:"subtype,omitempty"`
	Label      string           `json:"label"`
	Status     string           `json:"status"` // completed | skipped | failed
	Summary    string           `json:"summary,omitempty"`
	DurationMs int64            `json:"durationMs"`
}

// ValidWorkflowNodeKind reports whether k is a known node category.
func ValidWorkflowNodeKind(k WorkflowNodeKind) bool {
	switch k {
	case NodeKindTrigger, NodeKindData, NodeKindCondition, NodeKindAIGovernor, NodeKindAction, NodeKindNotify, NodeKindReflect:
		return true
	default:
		return false
	}
}

// ValidateWorkflowGraph sanitizes and enforces strict DAG acyclicity and size bounds on a visual graph.
func ValidateWorkflowGraph(g *WorkflowGraph) error {
	if g == nil {
		return nil
	}
	if g.Version <= 0 {
		g.Version = 1
	}
	if len(g.Nodes) > MaxWorkflowNodes {
		return fmt.Errorf("workflow graph exceeds max %d nodes", MaxWorkflowNodes)
	}
	if len(g.Edges) > MaxWorkflowEdges {
		return fmt.Errorf("workflow graph exceeds max %d edges", MaxWorkflowEdges)
	}
	if math.IsNaN(g.Viewport.Zoom) || math.IsInf(g.Viewport.Zoom, 0) || g.Viewport.Zoom < 0.25 || g.Viewport.Zoom > 2.5 {
		g.Viewport.Zoom = 1
	}
	if math.IsNaN(g.Viewport.X) || math.IsInf(g.Viewport.X, 0) {
		g.Viewport.X = 0
	}
	if math.IsNaN(g.Viewport.Y) || math.IsInf(g.Viewport.Y, 0) {
		g.Viewport.Y = 0
	}

	nodeSet := make(map[string]struct{}, len(g.Nodes))
	for i := range g.Nodes {
		n := &g.Nodes[i]
		n.ID = strings.TrimSpace(n.ID)
		if n.ID == "" || !safeIDRe.MatchString(n.ID) {
			return fmt.Errorf("invalid workflow node id %q", n.ID)
		}
		if _, dup := nodeSet[n.ID]; dup {
			return fmt.Errorf("duplicate workflow node id %q", n.ID)
		}
		if !ValidWorkflowNodeKind(n.Kind) {
			return fmt.Errorf("invalid workflow node kind %q", n.Kind)
		}
		n.Label = strings.TrimSpace(n.Label)
		if n.Label == "" {
			n.Label = string(n.Kind)
		}
		if len(n.Label) > 80 {
			n.Label = n.Label[:80]
		}
		if math.IsNaN(n.X) || math.IsInf(n.X, 0) {
			n.X = float64(i * 220)
		}
		if math.IsNaN(n.Y) || math.IsInf(n.Y, 0) {
			n.Y = 120
		}
		nodeSet[n.ID] = struct{}{}
	}

	edgeSet := make(map[string]struct{}, len(g.Edges))
	for i := range g.Edges {
		e := &g.Edges[i]
		e.ID = strings.TrimSpace(e.ID)
		if e.ID == "" {
			e.ID = fmt.Sprintf("we_%d", i+1)
		}
		if !safeIDRe.MatchString(e.ID) {
			return fmt.Errorf("invalid workflow edge id %q", e.ID)
		}
		if _, dup := edgeSet[e.ID]; dup {
			return fmt.Errorf("duplicate workflow edge id %q", e.ID)
		}
		if _, ok := nodeSet[e.Source]; !ok {
			return fmt.Errorf("workflow edge %q references unknown source %q", e.ID, e.Source)
		}
		if _, ok := nodeSet[e.Target]; !ok {
			return fmt.Errorf("workflow edge %q references unknown target %q", e.ID, e.Target)
		}
		if e.Source == e.Target {
			return fmt.Errorf("workflow edge %q cannot self-loop on %q", e.ID, e.Source)
		}
		e.SourcePort = strings.TrimSpace(strings.ToLower(e.SourcePort))
		switch e.SourcePort {
		case "", "out", "true", "false":
		default:
			return fmt.Errorf("invalid workflow edge sourcePort %q", e.SourcePort)
		}
		if e.Condition == "" {
			if e.SourcePort == "false" {
				e.Condition = EdgeOnFalse
			} else {
				e.Condition = EdgeOnSuccess
			}
		}
		if !ValidEdgeCondition(e.Condition) {
			return fmt.Errorf("invalid workflow edge condition %q", e.Condition)
		}
		edgeSet[e.ID] = struct{}{}
	}

	// Verify strict DAG acyclicity via Kahn's topological sort.
	if _, err := TopologicalOrder(g); err != nil {
		return err
	}
	return nil
}

// TopologicalOrder returns workflow nodes in deterministic topological order or an error if a cycle exists.
func TopologicalOrder(g *WorkflowGraph) ([]WorkflowNode, error) {
	if g == nil || len(g.Nodes) == 0 {
		return nil, nil
	}
	byID := make(map[string]WorkflowNode, len(g.Nodes))
	inDeg := make(map[string]int, len(g.Nodes))
	adj := make(map[string][]string, len(g.Nodes))
	for _, n := range g.Nodes {
		byID[n.ID] = n
		inDeg[n.ID] = 0
	}
	for _, e := range g.Edges {
		// Mappings can carry observations, never change reviewed authority.
		for key := range e.PayloadMap {
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "params", "limit", "interval", "evalmode", "scriptid", "scriptdigest", "provider", "model", "prompt", "failclosed", "account", "accountid", "wallet", "wallethandle", "recipient", "recipients", "notificationchannels", "channel", "destination", "url", "scope", "tools", "mcpread", "venue", "symbol", "cluster", "amountusd", "ordertype", "notionalusd", "entryprice", "side", "qty", "quantity", "reduceonly":
				return nil, fmt.Errorf("workflow edge %q cannot override %s", e.ID, key)
			}
		}
		adj[e.Source] = append(adj[e.Source], e.Target)
		inDeg[e.Target]++
	}
	queue := make([]string, 0, len(g.Nodes))
	for _, n := range g.Nodes {
		if inDeg[n.ID] == 0 {
			queue = append(queue, n.ID)
		}
	}
	ordered := make([]WorkflowNode, 0, len(g.Nodes))
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		ordered = append(ordered, byID[id])
		for _, nxt := range adj[id] {
			inDeg[nxt]--
			if inDeg[nxt] == 0 {
				queue = append(queue, nxt)
			}
		}
	}
	if len(ordered) != len(g.Nodes) {
		return nil, errors.New("cycle detected in visual workflow graph")
	}
	return ordered, nil
}

// EvalPayloadMap projects selected keys/dot-paths from parentOutputJSON using payloadMapJSON.
// When payloadMapJSON is empty or invalid, returns parentOutputJSON unchanged.
func EvalPayloadMap(payloadMapJSON, parentOutputJSON string) string {
	parent := parentPayload{raw: parentOutputJSON}
	return parent.project(payloadMapJSON)
}

// One parent result feeds multiple links. Decode it only for mappings, on
// the dispatch goroutine. Children receive independent serialized projections.
type parentPayload struct {
	raw     string
	decoded bool
	fields  map[string]any
}

func (p *parentPayload) project(payloadMapJSON string) string {
	rawMap := strings.TrimSpace(payloadMapJSON)
	if rawMap == "" {
		return p.raw
	}
	var spec map[string]string
	if err := json.Unmarshal([]byte(rawMap), &spec); err != nil || len(spec) == 0 {
		return p.raw
	}
	if !p.decoded {
		p.decoded = true
		if strings.TrimSpace(p.raw) != "" {
			_ = json.Unmarshal([]byte(p.raw), &p.fields)
		}
	}
	projected := make(map[string]any, len(spec))
	for dstKey, expr := range spec {
		cleanDst := strings.TrimSpace(dstKey)
		if cleanDst == "" {
			continue
		}
		projected[cleanDst] = evalPayloadExpr(strings.TrimSpace(expr), p.fields)
	}
	if len(projected) == 0 {
		return p.raw
	}
	out, err := json.Marshal(projected)
	if err != nil {
		return p.raw
	}
	return string(out)
}

const (
	maxPayloadMapSubs  = 32
	maxPayloadMapBytes = 4096
)

func evalPayloadExpr(expr string, src map[string]any) any {
	if expr == "" {
		return ""
	}
	if strings.HasPrefix(expr, "$.") {
		if v, ok := lookupDotPath(src, strings.TrimPrefix(expr, "$.")); ok {
			return v
		}
		return nil
	}
	if strings.Contains(expr, "{{") && strings.Contains(expr, "}}") {
		var sb strings.Builder
		pos := 0
		subs := 0
		for pos < len(expr) {
			if subs >= maxPayloadMapSubs || sb.Len() >= maxPayloadMapBytes {
				rem := expr[pos:]
				if sb.Len()+len(rem) > maxPayloadMapBytes {
					rem = rem[:maxPayloadMapBytes-sb.Len()]
				}
				sb.WriteString(rem)
				break
			}
			relStart := strings.Index(expr[pos:], "{{")
			if relStart < 0 {
				rem := expr[pos:]
				if sb.Len()+len(rem) > maxPayloadMapBytes {
					rem = rem[:maxPayloadMapBytes-sb.Len()]
				}
				sb.WriteString(rem)
				break
			}
			start := pos + relStart
			relEnd := strings.Index(expr[start+2:], "}}")
			if relEnd < 0 {
				rem := expr[pos:]
				if sb.Len()+len(rem) > maxPayloadMapBytes {
					rem = rem[:maxPayloadMapBytes-sb.Len()]
				}
				sb.WriteString(rem)
				break
			}
			prefix := expr[pos:start]
			if sb.Len()+len(prefix) > maxPayloadMapBytes {
				prefix = prefix[:maxPayloadMapBytes-sb.Len()]
			}
			sb.WriteString(prefix)
			if sb.Len() >= maxPayloadMapBytes {
				break
			}
			path := strings.TrimSpace(expr[start+2 : start+2+relEnd])
			path = strings.TrimPrefix(path, "$.")
			valStr := ""
			if v, ok := lookupDotPath(src, path); ok && v != nil {
				valStr = fmt.Sprint(v)
			}
			if sb.Len()+len(valStr) > maxPayloadMapBytes {
				valStr = valStr[:maxPayloadMapBytes-sb.Len()]
			}
			sb.WriteString(valStr)
			subs++
			pos = start + 2 + relEnd + 2
		}
		return sb.String()
	}
	if v, ok := lookupDotPath(src, expr); ok {
		return v
	}
	return expr
}

func lookupDotPath(src map[string]any, path string) (any, bool) {
	if src == nil || path == "" {
		return nil, false
	}
	parts := strings.Split(path, ".")
	var cur any = src
	for _, p := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		nxt, exists := m[p]
		if !exists {
			return nil, false
		}
		cur = nxt
	}
	return cur, true
}

// GraphOrDefault uses a saved graph as-is and synthesizes a starter only for an unconfigured task.
func (t Task) GraphOrDefault() *WorkflowGraph {
	if t.WorkflowGraph != nil {
		return t.WorkflowGraph
	}
	graph := DefaultWorkflowGraphForTask(t)
	return &graph
}

// DefaultWorkflowGraphForTask synthesizes a clean n8n-style starter node graph from a task definition.
func DefaultWorkflowGraphForTask(t Task) WorkflowGraph {
	trigSubtype := "interval"
	trigLabel := "Interval Trigger"
	switch t.ScheduleKind {
	case ScheduleCron:
		trigSubtype = "cron"
		trigLabel = "Cron Schedule"
	case ScheduleEvent:
		trigSubtype = "event"
		trigLabel = "Event Bus Trigger"
	case ScheduleContinuous:
		trigSubtype = "continuous"
		trigLabel = "Stream Trigger"
	case ScheduleOnce:
		trigSubtype = "once"
		trigLabel = "One-Shot Trigger"
	}

	dataSubtype := "market_candle"
	dataLabel := "Market Feed"
	actionSubtype := "trade_order"
	actionLabel := "Execute Order"
	switch t.GoalDomain {
	case GoalMining:
		dataSubtype = "wen_round"
		dataLabel = "WEN Round Feed"
		actionSubtype = "wen_mine"
		actionLabel = "WEN Mining Action"
	case GoalNews:
		dataSubtype = "world_intel"
		dataLabel = "WorldIntel Feed"
		actionSubtype = "notify_alert"
		actionLabel = "Dispatch Alert"
	case GoalPortfolio:
		dataSubtype = "wallet_balance"
		dataLabel = "Wallet Balances"
		actionSubtype = "wallet_sweep"
		actionLabel = "Auto-Sweep"
	}

	nodes := []WorkflowNode{
		{ID: "n_trigger", Kind: NodeKindTrigger, Subtype: trigSubtype, Label: trigLabel, X: 60, Y: 140},
		{ID: "n_data", Kind: NodeKindData, Subtype: dataSubtype, Label: dataLabel, X: 310, Y: 140},
	}
	edges := []WorkflowEdge{
		{ID: "e_1", Source: "n_trigger", Target: "n_data", Condition: EdgeAlways},
	}
	prev := "n_data"
	nextX := 560.0

	if t.ExecMode == ExecAI || t.ExecMode == ExecHybrid {
		nodes = append(nodes, WorkflowNode{
			ID: "n_ai", Kind: NodeKindAIGovernor, Subtype: "llm_eval", Label: "AI Governor", X: nextX, Y: 140,
		})
		edges = append(edges, WorkflowEdge{
			ID: "e_ai", Source: prev, Target: "n_ai", Condition: EdgeOnSuccess,
		})
		prev = "n_ai"
		nextX += 250
	}

	nodes = append(nodes, WorkflowNode{
		ID: "n_action", Kind: NodeKindAction, Subtype: actionSubtype, Label: actionLabel, X: nextX, Y: 140,
	})
	edges = append(edges, WorkflowEdge{
		ID: "e_act", Source: prev, Target: "n_action", Condition: EdgeOnSignal,
	})
	nextX += 250

	if t.ReflectionPolicy.Enabled {
		nodes = append(nodes, WorkflowNode{
			ID: "n_reflect", Kind: NodeKindReflect, Subtype: "reflect_4gate", Label: "Self-Learn & Validate", X: nextX, Y: 140,
		})
		edges = append(edges, WorkflowEdge{
			ID: "e_ref", Source: "n_action", Target: "n_reflect", Condition: EdgeOnSuccess,
		})
	}

	return WorkflowGraph{
		Version:  1,
		Nodes:    nodes,
		Edges:    edges,
		Viewport: WorkflowViewport{X: 0, Y: 0, Zoom: 1},
	}
}

// AISelection uses only the reviewed node configuration. Incoming graph data
// may supply context, but must never redirect an approved inference request.
func (t Task) AISelection(n WorkflowNode) (string, string, error) {
	ref, model := t.Attachments.AIProvider, t.Attachments.AIModel
	if !t.Tainted {
		p, pOK := n.Config["provider"].(string)
		m, mOK := n.Config["model"].(string)
		if (!pOK && n.Config["provider"] != nil) || (!mOK && n.Config["model"] != nil) {
			return "", "", errors.New("invalid AI route")
		}
		if p != "" && p != "auto" {
			ref, model = p, m
		} else if m != "" {
			return "", "", errors.New("choose the model's account")
		}
	}
	if ref == "auto" {
		ref = ""
	}
	if (ref == "") != (model == "") {
		return "", "", errors.New("choose both AI account and model")
	}
	return ref, model, nil
}

// Research nodes share the editor's AI account picker but never return a governor verdict.
func (n WorkflowNode) ResearchNode() bool {
	return n.Kind == NodeKindAIGovernor && (n.Subtype == "analysis" || n.Subtype == "classification" || n.Subtype == "generation")
}
func (t Task) ResearchGraph() bool {
	if t.WorkflowGraph != nil {
		for _, n := range t.WorkflowGraph.Nodes {
			if n.ResearchNode() {
				return true
			}
		}
	}
	return false
}

// Check the whole graph before visiting even a disconnected action or sibling.
func (t Task) CheckResearchGraph() error {
	if !t.ResearchGraph() {
		return nil
	}
	if t.ExecMode != ExecAI && t.ExecMode != ExecHybrid || t.Tainted || t.Imported() || t.HasLiveWalletBinding() || t.GoalDomain == GoalMining {
		return errors.New("AI research requires an owner-created AI or hybrid Task without live wallet access")
	}
	calls := 0
	read := false
	for _, n := range t.WorkflowGraph.Nodes {
		if _, legacy := n.Config["isolatedRuntime"]; legacy || n.Config["disclosure"] == "redacted-news-v1" {
			return errors.New("legacy research route disabled, create a new Task for fresh review")
		}
		if name, ok := n.Config["mcpRead"]; ok && name != "" {
			if read || n.Kind != NodeKindData || n.Subtype != "world_intel" || name != "get_world_intel" {
				return errors.New("research permits only one World Intel MCP read on a data node")
			}
			read = true
		}
		switch {
		case n.ResearchNode():
			// Reject a malformed override before an earlier node consumes quota.
			if _, _, err := t.AISelection(n); err != nil {
				return err
			}
			if n.Config["useTaskObjective"] == true && len(t.GoalObjective) > 1024 {
				return errors.New("scheduled prompt must fit 1024 bytes")
			}
			if p, ok := n.Config["prompt"]; ok {
				if str, ok := p.(string); !ok || len(str) > 1024 {
					return errors.New("research prompt must be text up to 1024 bytes")
				}
			}
			calls++
			if calls > 3 {
				return errors.New("research is limited to three AI calls per run")
			}
		case n.Kind == NodeKindTrigger && (n.Subtype == "manual" || n.Subtype == "interval" || n.Subtype == "cron"):
		case n.Kind == NodeKindData && n.Subtype == "sample":
			text, ok := n.Config["headline"].(string)
			if !ok || strings.TrimSpace(text) == "" || len(text) > 240 || len(n.Config) != 1 {
				return errors.New("invalid manual headline")
			}
			for _, other := range t.WorkflowGraph.Nodes {
				if other.ID != n.ID && !other.ResearchNode() {
					return errors.New("manual example cannot use another source")
				}
			}
		case n.Kind == NodeKindData && n.Subtype == "world_intel":
		case n.Kind == NodeKindCondition && n.Subtype == "fasedscript" && (n.Config["evalMode"] == nil || n.Config["evalMode"] == "bar_close"):
		default:
			return errors.New("AI research allows only triggers, News, closed-bar FasedScript and research nodes")
		}
	}
	for _, e := range t.WorkflowGraph.Edges {
		if len(e.PayloadMap) != 0 {
			return errors.New("research uses typed evidence, not payload mappings")
		}
	}
	return nil
}

// Only side-effect-free draft observations can commit their telemetry
// together. Notification nodes describe a receipt, delivered after commit.
// Unknown nodes and action-capable runs retain the separate start write.
func (t Task) manualObservation(source string) bool {
	if source != "manual" || t.Status != StatusDraft || t.GoalDomain == GoalMining || t.Imported() ||
		t.HasLiveWalletBinding() || t.Attachments.GrantID != "" || t.WorkflowGraph == nil || len(t.WorkflowGraph.Nodes) == 0 ||
		(t.ExecMode != ExecStandalone && t.ExecMode != ExecHybrid) {
		return false
	}
	for _, node := range t.WorkflowGraph.Nodes {
		switch node.Kind {
		case NodeKindTrigger, NodeKindNotify:
		case NodeKindCondition:
			if node.Subtype != "threshold" {
				return false
			}
		case NodeKindData:
			switch node.Subtype {
			case "market_candle", "tpo_profile", "orderflow_composite", "liquidation_feed":
			default:
				return false
			}
		default:
			return false
		}
	}
	return true
}
