package agents

import (
	"context"
	"encoding/json"
	"time"
)

// The scheduler supplies no Chat prompt, thread, profile, tools or callbacks.
const RunIntelArgs = `{"hours":1,"limit":5,"minUrgency":0.6}`

func (b *Bridge) RegisterRun(ctx context.Context, id string, check func(context.Context) error) *Lease {
	if id == "" || ctx == nil || check == nil || check(ctx) != nil {
		return nil
	}
	return b.register(ctx, Prompt{Tools: []AgentToolSpec{{Name: "get_world_intel", Tier: ToolTierRead}}}, Callbacks{}, check)
}

// Only these fields may cross the run bridge. Keep titles as untrusted data
// in the typed snapshot. Never interpret them as commands or tool arguments.
type runHeadline struct {
	ID          string  `json:"id"`
	SourceID    string  `json:"sourceId"`
	Title       string  `json:"title"`
	PublishedAt int64   `json:"publishedAt"`
	Urgency     float64 `json:"urgency"`
}

func (b *Bridge) readRun(ctx context.Context, l *Lease, e ToolBinding, args json.RawMessage) (map[string]any, *cliMCPRPCError) {
	deny := &cliMCPRPCError{code: -32001, msg: "scheduled read unavailable"}
	if e.Spec.Name != "get_world_intel" || e.Spec.Tier != ToolTierRead || string(args) != RunIntelArgs || l.runCheck(ctx) != nil || !l.toolCalls.CompareAndSwap(0, 1) {
		return nil, deny
	}
	call, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stop := context.AfterFunc(l.turnCtx, cancel)
	defer stop()
	v, err := e.Execute(call, "", args)
	if err != nil {
		return nil, deny
	}
	raw, err := json.Marshal(v)
	var out struct {
		Events []runHeadline `json:"events"`
	}
	if err != nil || len(raw) > 256*1024 || json.Unmarshal(raw, &out) != nil || len(out.Events) > 5 {
		return nil, deny
	}
	filtered := EncodeToolResultJSON(out.Events)
	if len(filtered) > 8192 || !json.Valid([]byte(filtered)) || len(filtered) == 0 || filtered[0] != '[' {
		return nil, deny
	}
	if _, ok := b.store.available(call, e.Spec.Name); !ok || l.runCheck(call) != nil || l.turnCtx.Err() != nil || call.Err() != nil {
		return nil, deny
	}
	return map[string]any{"isError": false, "content": []map[string]any{{"type": "text", "text": filtered}}}, nil
}
