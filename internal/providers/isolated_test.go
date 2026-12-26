package providers

import (
	"context"
	"encoding/json"
	"fmt"

	"net"
	"strings"
	"testing"
	"time"
)

func TestIsolatedWorkerProtocols(t *testing.T) {
	for _, runtime := range []string{"codex", "antigravity"} {
		for _, mode := range []string{"success", "wrong-model", "tool", "cancel", "no-quota", "exhausted", "paid", "unknown", "revoked"} {
			if mode == "revoked" && runtime != "antigravity" {
				continue
			}
			denied := mode == "no-quota" || mode == "exhausted" || mode == "paid" || mode == "unknown"
			if runtime != "codex" && denied && mode != "unknown" && mode != "paid" {
				continue
			}
			t.Run(runtime+"/"+mode, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				client, server := net.Pipe()
				defer client.Close()
				done := make(chan bool, 1)
				interrupted := false
				go func() {
					defer server.Close()
					sent := false
					defer func() { done <- sent }()
					dec := json.NewDecoder(server)
					for {
						var req struct {
							ID     int
							Method string
							Params json.RawMessage
						}
						if dec.Decode(&req) != nil {
							return
						}
						if strings.Contains(string(req.Params), "owner@example.com") || strings.Contains(string(req.Params), "Authorization") {
							t.Error("private context leaked")
						}
						respond := func(body string) { fmt.Fprintf(server, `{"jsonrpc":"2.0","id":%d,"result":%s}`+"\n", req.ID, body) }
						notify := func(method, params string) {
							fmt.Fprintf(server, `{"jsonrpc":"2.0","method":"%s","params":%s}`+"\n", method, params)
						}
						model := "model-1"
						if mode == "wrong-model" {
							model = "wrong"
						}
						switch req.Method {
						case "initialize", "session/set_model":
							respond("{}")
						case "account/rateLimits/read":
							quota := `{"ordinaryUsageAllowed":true,"rateLimits":{"primary":{"usedPercent":10},"credits":{"hasCredits":false,"unlimited":false}}}`
							switch mode {
							case "unknown":
								quota = "{}"
							case "no-quota":
								quota = strings.Replace(quota, "true", "false", 1)
							case "exhausted":
								quota = strings.Replace(quota, "10", "100", 1)
							case "paid":
								quota = strings.Replace(quota, "false", "true", 1)
							}
							respond(quota)
						case "initialized":
						case "thread/start":
							if !strings.Contains(string(req.Params), `"cwd":"/work"`) || !strings.Contains(string(req.Params), "read-only") {
								t.Error("unsafe thread")
							}
							respond(fmt.Sprintf(`{"thread":{"id":"t"},"model":"%s"}`, model))
						case "session/new":
							if !strings.Contains(string(req.Params), `"mcpServers":[]`) || !strings.Contains(string(req.Params), `"cwd":"/work"`) {
								t.Error("unsafe ACP session")
							}
							tier := "g1-pro-tier"
							if mode == "paid" {
								tier = "enterprise"
							}
							if mode == "unknown" {
								tier = ""
							}
							respond(fmt.Sprintf(`{"sessionId":"s","_meta":{"antigravity":{"tier":{"id":"%s"}}},"models":{"availableModels":[{"modelId":"%s"}]}}`, tier, model))
						case "turn/interrupt", "session/cancel":
							interrupted = runtime == "codex" && req.Method == "turn/interrupt" && strings.Contains(string(req.Params), `"turnId":"r"`) || runtime == "antigravity" && req.Method == "session/cancel" && strings.Contains(string(req.Params), `"sessionId":"s"`)
							return
						case "turn/start", "session/prompt":
							sent = true
							if !strings.Contains(string(req.Params), "headline") {
								t.Error("evidence missing")
							}
							if mode == "cancel" {
								if runtime == "codex" {
									respond(`{"turn":{"id":"r"}}`)
									notify("item/agentMessage/delta", `{"threadId":"t","turnId":"r","itemId":"a","delta":"partial"}`)
								}
								time.AfterFunc(20*time.Millisecond, cancel)
								continue
							}
							if runtime == "codex" {
								respond(`{"turn":{"id":"r"}}`)
								if mode == "tool" {
									notify("item/started", `{"item":{"type":"commandExecution"}}`)
								}
								notify("item/agentMessage/delta", `{"threadId":"t","turnId":"r","itemId":"a","delta":"answer"}`)
								notify("thread/tokenUsage/updated", `{"tokenUsage":{"last":{"inputTokens":9,"outputTokens":2}}}`)
								notify("turn/completed", `{"threadId":"t","turn":{"id":"r","status":"completed"}}`)
							} else {
								if mode == "tool" {
									notify("session/update", `{"sessionId":"s","update":{"sessionUpdate":"tool_call"}}`)
								}
								notify("session/update", `{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"answer"}}}`)
								respond(`{"stopReason":"end_turn","usage":{"inputTokens":9,"outputTokens":2}}`)
							}
						default:
							t.Errorf("unexpected method %s", req.Method)
							return
						}
					}
				}()
				verify := func() error {
					if mode == "revoked" {
						return errWorker
					}
					return nil
				}
				r, err := workerTurn(ctx, client, runtime, "model-1", "read", `{"evidence":[{"text":"headline owner@example.com"}]}`, verify)
				client.Close()
				if sent := <-done; sent != (!denied && mode != "wrong-model" && mode != "revoked") {
					t.Error("model check", sent)
				}
				if mode == "cancel" && (!interrupted || r.Text != "") {
					t.Error("worker did not interrupt active turn cleanly")
				}
				if mode == "success" && (err != nil || r.Text != "answer" || r.InputTokens != 9 || r.OutputTokens != 2) || mode != "success" && err == nil {
					t.Fatal(r, err)
				}
			})
		}
	}
}

func TestSubscriptionTaskIsolation(t *testing.T) {
	for _, v := range []AIConnectionView{{Provider: "openai", Binary: "codex", AuthMethod: "cli"}, {Provider: "google", Binary: "antigravity", AuthMethod: "cli"}} {
		v.Ref = "account"
		v.LiveCallsEnabled = true
		v.Catalog.State = "ready"
		v.Catalog.Models = append(v.Catalog.Models, ProviderModel{ID: "example", ConnectionRef: v.Ref, Provider: v.Provider, Method: v.AuthMethod, Selectable: true, Availability: "available"})
		c := accountCapabilities(v)
		if !c.Chat || c.TaskCandidate || !strings.Contains(c.TaskReason, "isolation") || !strings.Contains(c.TaskReason, "paid") {
			t.Errorf("%s: %s", v.Provider, c.TaskReason)
		}
	}
}
