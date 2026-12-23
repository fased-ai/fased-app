package agents

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMCPDraftRechecksGrant(t *testing.T) {
	for _, reason := range []string{"withdraw", "cancel", "scope", "unchanged"} {
		t.Run(reason, func(t *testing.T) {
			specs := []AgentToolSpec{{Name: "draft_swap", Tier: ToolTierAction}}
			grants := map[string]bool{"draft": true}
			ctx, cancel := context.WithCancel(context.WithValue(t.Context(), TokenScopesKey{}, grants))
			defer cancel()
			queued := false
			host := BridgeHost{Specs: func() []AgentToolSpec { return specs }, DefaultProfile: func(context.Context) string { return "a" },
				Lookup: func(string) (ToolBinding, bool) {
					return ToolBinding{Spec: AgentToolSpec{Name: "draft_swap", Tier: ToolTierAction}, Execute: func(context.Context, string, json.RawMessage) (any, error) { t.Fatal("executed"); return nil, nil },
						Preview: func(context.Context, string, json.RawMessage) (Draft, error) {
							switch reason {
							case "withdraw":
								specs = nil
							case "cancel":
								cancel()
							case "scope":
								delete(grants, "draft")
							}
							return Draft{}, nil
						}}, true
				},
				Queue: func(context.Context, string, string, json.RawMessage, Draft) (AgentApproval, AgentThread, error) {
					queued = true
					return AgentApproval{}, AgentThread{}, errors.New("queue boundary")
				}}
			host.callScoped(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "POST", "/", nil), 1, "draft_swap", nil)
			if queued != (reason == "unchanged") {
				t.Errorf("queued=%v", queued)
			}
		})
	}
}

func TestMCPLeaseResourcesRespectTools(t *testing.T) {
	ctx := t.Context()
	reads := 0
	specs := []AgentToolSpec{{Name: "list_wallets", Tier: ToolTierRead}}
	host := BridgeHost{Specs: func() []AgentToolSpec { return specs }, ReadResource: func(context.Context, string) (any, error) { reads++; return nil, nil }}
	lease := Lease{turnCtx: ctx, allowedTools: map[string]bool{"list_wallets": true}}
	call := func(method, uri string) string {
		w := httptest.NewRecorder()
		host.serve(w, httptest.NewRequestWithContext(ctx, "POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"resources/`+method+`","params":{"uri":"`+uri+`"}}`)), &lease)
		return w.Body.String()
	}
	list := call("list", "")
	if strings.Contains(list, "fased://mcp/clients") || strings.Contains(list, "fased://memories") || !strings.Contains(list, "fased://wallets") {
		t.Error("resource list exceeds turn")
	}
	call("read", "fased://wallets")
	if reads != 1 {
		t.Fatal("authorized wallet resource missing")
	}
	call("read", "fased://memories")
	specs = nil
	call("read", "fased://wallets")
	if reads != 1 {
		t.Fatalf("unauthorized reads=%d", reads-1)
	}
}

func TestMCPReadRevokedDuringCall(t *testing.T) {
	for _, mode := range []string{"profile", "execution", "resource", "withdraw", "cancel", "allowed"} {
		t.Run(mode, func(t *testing.T) {
			grants := map[string]bool{"read": true}
			ctx, cancel := context.WithCancel(context.WithValue(t.Context(), TokenScopesKey{}, grants))
			defer cancel()
			specs := []AgentToolSpec{{Name: "list_wallets", Tier: ToolTierRead}}
			calls := 0
			read := func() (any, error) {
				calls++
				switch mode {
				case "execution", "resource":
					delete(grants, "read")
				case "withdraw":
					specs = nil
				case "cancel":
					cancel()
				}
				return "private-marker", nil
			}
			host := BridgeHost{Specs: func() []AgentToolSpec { return specs }, DefaultProfile: func(context.Context) string {
				if mode == "profile" {
					delete(grants, "read")
				}
				return "operator"
			}, Lookup: func(string) (ToolBinding, bool) {
				return ToolBinding{Spec: AgentToolSpec{Name: "list_wallets", Tier: ToolTierRead}, Execute: func(context.Context, string, json.RawMessage) (any, error) { return read() }}, true
			}, ReadResource: func(context.Context, string) (any, error) { return read() }}
			w := httptest.NewRecorder()
			if mode == "resource" {
				host.ServeMCP(w, httptest.NewRequestWithContext(ctx, "POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"fased://wallets"}}`)))
			} else {
				host.callScoped(w, httptest.NewRequestWithContext(ctx, "POST", "/", nil), 1, "list_wallets", nil)
			}
			if strings.Contains(w.Body.String(), "private-marker") != (mode == "allowed") || mode == "profile" && calls != 0 {
				t.Fatalf("read authority mismatch, calls=%d", calls)
			}
		})
	}
}

func TestMCPLeaseReadRevokedDuringCall(t *testing.T) {
	const tool = "list_wallets"
	specs := []AgentToolSpec{{Name: tool, Tier: ToolTierRead}}
	lease := &Lease{ID: "test", turnCtx: t.Context(), profileID: "operator", allowedTools: map[string]bool{tool: true}}
	b := Bridge{turns: map[string]*Lease{lease.ID: lease}, store: &BridgeHost{
		Specs: func() []AgentToolSpec { return specs },
		Lookup: func(string) (ToolBinding, bool) {
			return ToolBinding{Spec: AgentToolSpec{Name: "list_wallets", Tier: ToolTierRead}, Execute: func(context.Context, string, json.RawMessage) (any, error) { specs = nil; return "private-marker", nil }}, true
		},
	}}
	result, rpcErr := b.ExecuteLeaseTool(t.Context(), lease, tool, nil)
	if rpcErr != nil || specs != nil || result["isError"] != true || strings.Contains(EncodeToolResultJSON(result), "private-marker") {
		t.Fatal("lease returned a withdrawn result")
	}
}
