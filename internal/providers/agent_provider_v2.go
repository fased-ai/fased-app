package providers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/permissions"
)

type Route agents.Route

func lastUserMessageIdx(msgs []agents.AgentV2Message) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return i
		}
	}
	return -1
}

type providerToolCall = agents.ProviderToolCall
type Result = agents.Result

func Resolve(ctx context.Context, s *Connections, explicitRef, threadRef, explicitModel, threadModel, profileID string) (Route, error) {
	return resolve(ctx, s, explicitRef, threadRef, explicitModel, threadModel, profileID, true)
}
func resolve(ctx context.Context, s *Connections, explicitRef, threadRef, explicitModel, threadModel, profileID string, interactive bool) (Route, error) {
	if err := ctx.Err(); err != nil {
		return Route{}, err
	}
	if m := strings.TrimSpace(explicitModel); m != "" && !ValidProviderModelID(m) {
		return Route{}, errors.New("invalid AI model identifier")
	}
	profileRef, profileProvider, profileModel := "", "", ""
	if interactive {
		if p, err := s.GetAgentProfile(ctx, profileID); err == nil {
			profileRef = p.Ref
			profileProvider = p.Provider
			profileModel = p.Model
		}

		if (explicitRef == "" || explicitRef == "auto") && threadRef == "" && profileRef == "" && explicitModel == "" && threadModel == "" {
			roles, err := s.Roles()
			if err != nil {
				return Route{}, err
			}
			if pin, ok := roles["chat"]; ok {
				if err := s.CheckPin(ctx, pin, false); err != nil {
					return Route{}, err
				}
				explicitRef, explicitModel = pin.Ref, pin.Model
			}
		}
	}
	pickModel := func(v AIConnectionView) string {
		if m := strings.TrimSpace(explicitModel); m != "" {
			return m
		}
		if m := strings.TrimSpace(threadModel); m != "" && ValidProviderModelID(m) && (strings.TrimSpace(threadRef) == v.Ref || strings.TrimSpace(explicitRef) == "" || strings.TrimSpace(explicitRef) == "auto") {
			return m
		}
		if m := strings.TrimSpace(profileModel); m != "" && ValidProviderModelID(m) && (profileRef == v.Ref || (profileRef == "" && profileProvider == v.Provider)) {
			return m
		}
		if v.Catalog.State == "ready" {
			if v.Model != "" {
				for _, m := range v.Catalog.Models {
					if m.ID == v.Model && m.Selectable {
						return m.ID
					}
				}
			}
			for _, m := range v.Catalog.Models {
				if m.Selectable && m.Recommended && m.ID != "" {
					return m.ID
				}
			}
			for _, m := range v.Catalog.Models {
				if m.Selectable && m.ID != "" {
					return m.ID
				}
			}
		}
		if v.Model != "" {
			return v.Model
		}
		for _, m := range v.Catalog.Models {
			if m.Selectable && m.ID != "" {
				return m.ID
			}
		}
		for _, m := range v.Catalog.Models {
			if m.ID != "" {
				return m.ID
			}
		}
		reg := RegistryForProvider(v.Provider)
		if len(reg.Models) > 0 {
			return reg.Models[0].ID
		}
		return ""
	}

	buildResolved := func(v AIConnectionView) (Route, error) {
		model := pickModel(v)
		for _, m := range v.Catalog.Models {
			if m.ID == model && m.Disabled {
				return Route{}, errors.New("selected model is disabled")
			}
		}
		if model == "" {
			return Route{}, fmt.Errorf("no model available for provider %s", v.Provider)
		}
		if (!v.TestOnly || v.AuthMethod == "sign-in" || (v.AuthMethod == "cli" && v.Binary == "codex")) && !s.pinAvailable(v, RolePin{Ref: v.Ref, Model: model}, false) {
			return Route{}, errors.New("refresh the account and select an available model")
		}
		return Route{
			Ref:        v.Ref,
			Provider:   v.Provider,
			Name:       v.Name,
			AuthMethod: v.AuthMethod,
			Model:      model,
			Fixture:    s.ProviderFixture() && v.TestOnly,
		}, nil
	}

	fixtureRoute := func(provider string) Route {
		model := strings.TrimSpace(explicitModel)
		if model == "" {
			model = strings.TrimSpace(threadModel)
		}
		if model == "" {
			model = "fixture-v2"
		}
		return Route{Provider: provider, Name: "Fixture", AuthMethod: "fixture", Model: model, Fixture: true}
	}
	// Priority 1: explicit connectionRef (or provider brand name e.g. "xai", "openai") from request.
	if ref := strings.TrimSpace(explicitRef); ref != "" && !strings.EqualFold(ref, "auto") {
		if ValidConnectionRef(ref) {
			v, err := s.AIConnection(ref)
			if err == nil && v.Ref == ref {
				if v.Locked || v.Disabled || v.PlanPaused {
					return Route{}, errors.New("selected AI provider is locked or unavailable; unlock or reconnect it in Providers")
				}
				return buildResolved(v)
			}
			return Route{}, errors.New("saved AI connection is unavailable, choose a provider before continuing")
		} else if strings.ContainsAny(ref, ":/\\ \t\n.") || len(ref) > 32 {
			return Route{}, errors.New("invalid AI connection reference")
		}
		// Brand name fallback (e.g. "xai", "openai") when ref is not an explicit saved connection ID.
		if all, aErr := s.AIConnection(); aErr == nil {
			var match *AIConnectionView
			for i := range all.Connections {
				c := &all.Connections[i]
				if !strings.EqualFold(c.Provider, ref) {
					continue
				}
				if match != nil {
					return Route{}, errors.New("multiple accounts for this AI provider, choose a specific connection")
				}
				match = c
			}
			if match != nil {
				if match.Locked || match.Disabled || match.PlanPaused {
					return Route{}, errors.New("selected AI provider is locked or unavailable; unlock or reconnect it in Providers")
				}
				return buildResolved(*match)
			}
		}
		if s.ProviderFixture() && s.AgentV2TransportOverride() == nil && !strings.Contains(ref, ":") {
			return fixtureRoute(strings.ToLower(ref)), nil
		}
		return Route{}, errors.New("selected AI provider is locked or unavailable; unlock or reconnect it in Providers")
	}

	// A saved route is a permission boundary. Losing it cannot select a different provider.
	for _, ref := range []string{strings.TrimSpace(threadRef), strings.TrimSpace(profileRef)} {
		if ref == "" || ref == "auto" {
			continue
		}
		if ValidConnectionRef(ref) {
			v, err := s.AIConnection(ref)
			if err == nil && v.Ref == ref && !v.Locked && !v.Disabled && !v.PlanPaused {
				return buildResolved(v)
			}
		}
		return Route{}, errors.New("saved AI connection is unavailable, choose a provider before continuing")
	}
	// A configured remote account alone is not consent to disclose a new prompt.
	v, err := s.AIConnection()
	if err == nil {
		for _, c := range append([]AIConnectionView{v}, v.Connections...) {
			if c.Provider == "local" && c.Ref != "" && !c.Locked && !c.Disabled && !c.PlanPaused {
				return buildResolved(c)
			}
		}
	}
	// Fixture server fallback when no live connection is configured.
	if s.ProviderFixture() && s.AgentV2TransportOverride() == nil {
		return fixtureRoute("openai"), nil
	}
	if err == nil && (v.Ref != "" || len(v.Connections) > 0) {
		return Route{}, errors.New("no local model is available, select a provider explicitly before sending")
	}
	return Route{}, errors.New("no AI provider connected; connect one in Providers first")
}

func streamAdmitted(ctx context.Context, s *Connections, target Route, prompt agents.Prompt, cb agents.Callbacks) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if target.Fixture && s.AgentV2TransportOverride() == nil {
		return runFixtureProviderV2(ctx, prompt, cb)
	}
	var (
		meter *paidAttempt
		res   Result
		err   error
	)
	if target.AuthMethod == "cli" {
		if !s.cliSubscriptionsAvailable() {
			return Result{}, errors.New("provider calls are disabled on this instance")
		}
		res, err = streamProviderCLIV2(ctx, s, target, prompt, cb)
	} else {
		if !s.aiExecutionAvailable(s.ProviderFixture()) && s.AgentV2TransportOverride() == nil {
			return Result{}, errors.New("provider calls are disabled on this instance")
		}
		baseRT := s.AgentV2TransportOverride()
		if baseRT == nil {
			baseRT = s.ProviderRuntimeTransport()
		}
		if target.Provider != "local" && !membershipQuota(target.Provider) && (target.AuthMethod == "api-key" || target.AuthMethod == "oauth") {
			m, _ := s.usageModel(target.Provider, target.Model)
			meter = &paidAttempt{book: s.Quotas, provider: target.Provider, model: m, next: baseRT}
			defer meter.settle(Result{}, false)
			baseRT = meter
		}
		rt := AuthenticatedAITransport{
			Store: s,
			Ref:   target.Ref,
			Next:  baseRT,
			route: &target,
		}
		client := &http.Client{
			Transport: rt,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("provider redirect refused")
			},
		}

		switch {
		case target.Provider == "anthropic":
			res, err = CallAnthropicV2(ctx, client, target, prompt, cb)
		case target.Provider == "local":
			res, err = callLocalV2(ctx, client, target, prompt, cb)
		case CompatibleProvider(target.Provider):
			res, err = CallCompatibleV2(ctx, client, target, prompt, cb)
		default:
			res, err = CallResponsesV2(ctx, client, target, prompt, cb)
		}
	}
	if meter != nil {
		if meter.denied != nil {
			return Result{}, meter.denied
		}
		if meter.finish != nil {
			// An interrupted reader can return a complete metering receipt.
			// Never turn the interrupted answer into a successful response.
			res.CostMicroUSD = meter.charge(res)
			settleErr := meter.settle(res, res.CostMicroUSD > 0)
			if prompt.Purpose == string(aiTaskGovernor) && (res.CostMicroUSD == 0 || err != nil || settleErr != nil) {
				return Result{CostMicroUSD: res.CostMicroUSD}, permissions.ErrPaidAttemptUnresolved
			}
			if settleErr != nil {
				return Result{}, errors.Join(err, settleErr)
			}
			if err != nil {
				return Result{}, err
			}
		}
	} else if err == nil && target.Provider != "" {
		s.RecordServiceUsage(ctx, target.Provider, float64(res.CostMicroUSD)/1_000_000, res.InputTokens+res.OutputTokens)
	}
	return res, err
}

func callLocalV2(ctx context.Context, client *http.Client, target Route, prompt agents.Prompt, cb agents.Callbacks) (Result, error) {
	out, err := CallResponsesV2(ctx, client, target, prompt, cb)
	if err == nil {
		return out, nil
	}
	var statusErr *providerHTTPStatusError
	if errors.As(err, &statusErr) && (statusErr.StatusCode == http.StatusNotFound || statusErr.StatusCode == http.StatusMethodNotAllowed || statusErr.StatusCode == http.StatusNotImplemented) {
		return CallCompatibleV2(ctx, client, target, prompt, cb)
	}
	return Result{}, err
}

func toolOutputJSONForWire(tc agents.AgentToolCall) string {
	if strings.TrimSpace(tc.ResultJSON) != "" {
		return tc.ResultJSON
	}
	if tc.Status == "rejected" {
		msg := tc.ErrorText
		if msg == "" {
			msg = "Owner rejected action."
		}
		b, _ := json.Marshal(map[string]any{"status": "rejected", "reason": msg})
		return string(b)
	}
	if tc.ErrorText != "" {
		b, _ := json.Marshal(map[string]any{"status": "error", "error": tc.ErrorText})
		return string(b)
	}
	return `{"status":"skipped","reason":"action did not complete"}`
}

func safeCallID(tc agents.AgentToolCall, idx int) string {
	if strings.TrimSpace(tc.CallID) != "" {
		return tc.CallID
	}
	if strings.TrimSpace(tc.ID) != "" {
		return tc.ID
	}
	return fmt.Sprintf("call_%d", idx)
}

func CallResponsesV2(ctx context.Context, client *http.Client, target Route, prompt agents.Prompt, cb agents.Callbacks) (Result, error) {
	input := make([]any, 0, len(prompt.Messages)*2)
	lastUserIdx := lastUserMessageIdx(prompt.Messages)
	for idx, m := range prompt.Messages {
		switch m.Role {
		case "user":
			parts := []any{map[string]string{"type": "input_text", "text": m.Content}}
			if idx == lastUserIdx && len(prompt.CurrentTurnImages) > 0 {
				for _, img := range prompt.CurrentTurnImages {
					parts = append(parts, map[string]string{
						"type":      "input_image",
						"image_url": "data:" + img.MediaType + ";base64," + img.Data,
					})
				}
			}
			input = append(input, map[string]any{
				"role":    "user",
				"content": parts,
			})
		case "assistant":
			if strings.TrimSpace(m.Content) != "" {
				input = append(input, map[string]any{
					"type":    "message",
					"role":    "assistant",
					"content": []any{map[string]string{"type": "output_text", "text": m.Content}},
				})
			}
			for i, tc := range m.ToolCalls {
				cid := safeCallID(tc, i)
				args := strings.TrimSpace(tc.ArgsJSON)
				if args == "" {
					args = "{}"
				}
				input = append(input, map[string]any{
					"type":      "function_call",
					"call_id":   cid,
					"name":      tc.ToolName,
					"arguments": args,
				})
				input = append(input, map[string]any{
					"type":    "function_call_output",
					"call_id": cid,
					"output":  toolOutputJSONForWire(tc),
				})
			}
		case "tool":
			// Tool outputs are emitted immediately beside each parent assistant function_call.
		}
	}

	payload := map[string]any{
		"model":        target.Model,
		"instructions": prompt.Instructions,
		"input":        input,
		"store":        false,
		"stream":       true,
	}
	if len(prompt.Tools) > 0 {
		tools := make([]map[string]any, 0, len(prompt.Tools))
		for _, spec := range prompt.Tools {
			tools = append(tools, map[string]any{
				"type":        "function",
				"name":        spec.Name,
				"description": spec.Description,
				"parameters":  spec.Parameters,
			})
		}
		payload["tools"] = tools
		payload["tool_choice"] = "auto"
	}
	if schema, ok := ctx.Value(researchSchemaKey{}).(map[string]any); ok && target.Provider == "local" {
		payload["response_format"] = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "research", "strict": true, "schema": schema}}
	}
	if target.AuthMethod != "sign-in" {
		payload["max_output_tokens"] = streamOutputLimit
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Result{}, err
	}

	endpoint := ProviderOrigin(target.Provider) + "/v1/responses"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")

	resp, err := client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{}, readProviderHTTPError(resp)
	}
	return ParseResponsesV2SSE(resp.Body, cb)
}

var errStreamReceipt = errors.New("incomplete or conflicting provider usage evidence")

// A reset after the terminal delimiter does not invalidate an already
// received usage record. Never forward a partial answer, tools or reasoning.
func interruptedUsage(r Result, err error, complete bool) Result {
	if err != errStreamReset && err != io.ErrUnexpectedEOF {
		return Result{}
	}
	if !complete || strings.TrimSpace(r.ResponseID) == "" || r.ReportedModel == "" {
		return Result{}
	}
	return Result{ResponseID: r.ResponseID, ReportedModel: r.ReportedModel, InputTokens: r.InputTokens, CachedTokens: r.CachedTokens, OutputTokens: r.OutputTokens}
}

func ParseResponsesV2SSE(body io.Reader, cb agents.Callbacks) (Result, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 8192), 2*1024*1024)

	var out Result
	var textBuf, reasonBuf strings.Builder
	byIndex := map[int]*providerToolCall{}
	order := []int{}
	byItemID := map[string]*providerToolCall{}
	eventName := ""
	var dataLines []string
	var seenTerminal, terminalID bool
	var initialModel string

	ensureIndex := func(idx int) *providerToolCall {
		if tc, ok := byIndex[idx]; ok {
			return tc
		}
		tc := &providerToolCall{}
		byIndex[idx] = tc
		order = append(order, idx)
		return tc
	}

	flush := func() error {
		if len(dataLines) == 0 {
			eventName = ""
			return nil
		}
		rawData := strings.TrimSpace(strings.Join(dataLines, "\n"))
		ev := eventName
		eventName = ""
		dataLines = nil
		if rawData == "" || rawData == "[DONE]" {
			return nil
		}
		var frame struct {
			Type        string          `json:"type"`
			Delta       string          `json:"delta"`
			Text        string          `json:"text"`
			Arguments   string          `json:"arguments"`
			ItemID      string          `json:"item_id"`
			OutputIndex int             `json:"output_index"`
			Item        json.RawMessage `json:"item"`
			Response    json.RawMessage `json:"response"`
			Error       *struct {
				Message string `json:"message"`
				Code    string `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(rawData), &frame) != nil {
			return errStreamReceipt
		}
		kind := frame.Type
		if kind == "" {
			kind = ev
		}
		switch kind {
		case "response.created":
			var r struct{ ID, Model string }
			if seenTerminal || out.ResponseID != "" || initialModel != "" || !uniqueReceipt(rawData) || json.Unmarshal(frame.Response, &r) != nil {
				return errStreamReceipt
			}
			out.ResponseID, initialModel = r.ID, r.Model
		case "response.output_text.delta":
			if frame.Delta != "" {
				textBuf.WriteString(frame.Delta)
				if cb.OnTextDelta != nil {
					cb.OnTextDelta(frame.Delta)
				}
			}
		case "response.output_text.done":
			if textBuf.Len() == 0 && frame.Text != "" {
				textBuf.WriteString(frame.Text)
				if cb.OnTextDelta != nil {
					cb.OnTextDelta(frame.Text)
				}
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if frame.Delta != "" {
				reasonBuf.WriteString(frame.Delta)
				if cb.OnThinkingDelta != nil {
					cb.OnThinkingDelta(frame.Delta)
				}
			}
		case "response.output_item.added", "response.output_item.done":
			var item struct {
				ID        string `json:"id"`
				Type      string `json:"type"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}
			if json.Unmarshal(frame.Item, &item) == nil && item.Type == "function_call" {
				tc := byItemID[item.ID]
				if tc == nil {
					tc = ensureIndex(frame.OutputIndex)
				}
				if item.ID != "" {
					tc.ItemID = item.ID
					byItemID[item.ID] = tc
				}
				if item.CallID != "" {
					tc.CallID = item.CallID
				}
				if item.Name != "" {
					tc.Name = item.Name
				}
				if item.Arguments != "" && (kind == "response.output_item.done" || tc.ArgsJSON == "") {
					tc.ArgsJSON = item.Arguments
				}
			}
		case "response.function_call_arguments.delta":
			tc := byItemID[frame.ItemID]
			if tc == nil {
				tc = ensureIndex(frame.OutputIndex)
				if frame.ItemID != "" {
					tc.ItemID = frame.ItemID
					byItemID[frame.ItemID] = tc
				}
			}
			tc.ArgsJSON += frame.Delta
		case "response.function_call_arguments.done":
			tc := byItemID[frame.ItemID]
			if tc == nil {
				tc = ensureIndex(frame.OutputIndex)
			}
			if frame.Arguments != "" {
				tc.ArgsJSON = frame.Arguments
			}
		case "response.completed", "response.incomplete":
			if seenTerminal || !uniqueReceipt(rawData) {
				return errStreamReceipt
			}
			seenTerminal = true
			var r struct {
				Model  string `json:"model"`
				ID     string `json:"id"`
				Status string `json:"status"`
				Output []struct {
					ID        string `json:"id"`
					Type      string `json:"type"`
					CallID    string `json:"call_id"`
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
					Content   []struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"content"`
				} `json:"output"`
				Usage *struct {
					InputTokens        int64 `json:"input_tokens"`
					OutputTokens       int64 `json:"output_tokens"`
					InputTokensDetails *struct {
						CachedTokens int64 `json:"cached_tokens"`
					} `json:"input_tokens_details"`
				} `json:"usage"`
			}
			if json.Unmarshal(frame.Response, &r) != nil ||
				(out.ResponseID != "" && r.ID != "" && r.ID != out.ResponseID) ||
				(initialModel != "" && r.Model != "" && r.Model != initialModel) {
				return errStreamReceipt
			}
			terminalID = r.ID != ""
			if r.ID != "" {
				out.ResponseID = r.ID
			}
			out.ReportedModel = r.Model
			if kind == "response.incomplete" {
				out.FinishReason = "incomplete"
			} else if r.Status != "" {
				out.FinishReason = r.Status
			}
			if r.Usage != nil {
				out.InputTokens = r.Usage.InputTokens
				out.OutputTokens = r.Usage.OutputTokens
				if r.Usage.InputTokensDetails != nil {
					out.CachedTokens = r.Usage.InputTokensDetails.CachedTokens
				}
			}
			for idx, item := range r.Output {
				if item.Type == "function_call" && item.Name != "" {
					tc := byItemID[item.ID]
					if tc == nil {
						tc = ensureIndex(idx)
					}
					if item.ID != "" {
						tc.ItemID = item.ID
						byItemID[item.ID] = tc
					}
					if item.CallID != "" {
						tc.CallID = item.CallID
					}
					tc.Name = item.Name
					if item.Arguments != "" {
						tc.ArgsJSON = item.Arguments
					}
				} else if item.Type == "message" && textBuf.Len() == 0 {
					for _, part := range item.Content {
						if part.Text != "" {
							textBuf.WriteString(part.Text)
							if cb.OnTextDelta != nil {
								cb.OnTextDelta(part.Text)
							}
						}
					}
				}
			}
		case "response.failed":
			var r struct {
				Error *struct {
					Message string `json:"message"`
					Code    string `json:"code"`
				} `json:"error"`
			}
			_ = json.Unmarshal(frame.Response, &r)
			if r.Error != nil && r.Error.Message != "" {
				return fmt.Errorf("provider error: %s", SanitizeDiagValue(r.Error.Message, 240))
			}
			return errors.New("provider response failed")
		case "error":
			if frame.Error != nil && frame.Error.Message != "" {
				return fmt.Errorf("provider stream error: %s", SanitizeDiagValue(frame.Error.Message, 240))
			}
			return errors.New("provider stream error")
		}
		return nil
	}

	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			if err := flush(); err != nil {
				return Result{}, err
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(line[len("event:"):])
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimPrefix(line[len("data:"):], " "))
		}
	}
	if err := scanner.Err(); err != nil {
		return interruptedUsage(out, err, seenTerminal && len(dataLines) == 0 && eventName == "" && terminalID), err
	}
	if err := flush(); err != nil {
		return Result{}, err
	}
	if !seenTerminal {
		return Result{}, errors.New("incomplete provider response stream")
	}

	out.Text = textBuf.String()
	out.Reasoning = reasonBuf.String()
	for i, idx := range order {
		tc := byIndex[idx]
		if tc == nil || tc.Name == "" {
			continue
		}
		cid := strings.TrimSpace(tc.CallID)
		if cid == "" {
			cid = tc.ItemID
		}
		if cid == "" {
			cid = fmt.Sprintf("call_%d", i+1)
		}
		args := strings.TrimSpace(tc.ArgsJSON)
		if args == "" {
			args = "{}"
		}
		out.ToolCalls = append(out.ToolCalls, providerToolCall{
			ItemID:   tc.ItemID,
			CallID:   cid,
			Name:     tc.Name,
			ArgsJSON: args,
		})
	}
	return out, nil
}

func CallAnthropicV2(ctx context.Context, client *http.Client, target Route, prompt agents.Prompt, cb agents.Callbacks) (Result, error) {
	type antMsg struct {
		Role    string
		Content []map[string]any
	}
	var merged []antMsg
	appendRole := func(role string, blocks []map[string]any) {
		if len(blocks) == 0 {
			return
		}
		if len(merged) > 0 && merged[len(merged)-1].Role == role {
			merged[len(merged)-1].Content = append(merged[len(merged)-1].Content, blocks...)
			return
		}
		merged = append(merged, antMsg{Role: role, Content: blocks})
	}

	lastUserIdx := lastUserMessageIdx(prompt.Messages)
	for idx, m := range prompt.Messages {
		switch m.Role {
		case "user":
			blocks := []map[string]any{{"type": "text", "text": m.Content}}
			if idx == lastUserIdx && len(prompt.CurrentTurnImages) > 0 {
				for _, img := range prompt.CurrentTurnImages {
					blocks = append(blocks, map[string]any{
						"type": "image",
						"source": map[string]any{
							"type":       "base64",
							"media_type": img.MediaType,
							"data":       img.Data,
						},
					})
				}
			}
			appendRole("user", blocks)
		case "assistant":
			blocks := []map[string]any{}
			if strings.TrimSpace(m.Content) != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": m.Content})
			}
			for i, tc := range m.ToolCalls {
				cid := safeCallID(tc, i)
				var inputObj any = map[string]any{}
				if err := json.Unmarshal([]byte(tc.ArgsJSON), &inputObj); err != nil || inputObj == nil {
					inputObj = map[string]any{}
				}
				blocks = append(blocks, map[string]any{
					"type":  "tool_use",
					"id":    cid,
					"name":  tc.ToolName,
					"input": inputObj,
				})
			}
			appendRole("assistant", blocks)
			if len(m.ToolCalls) > 0 {
				results := make([]map[string]any, 0, len(m.ToolCalls))
				for i, tc := range m.ToolCalls {
					results = append(results, map[string]any{
						"type":        "tool_result",
						"tool_use_id": safeCallID(tc, i),
						"content":     toolOutputJSONForWire(tc),
					})
				}
				appendRole("user", results)
			}
		}
	}
	if len(merged) == 0 || merged[0].Role != "user" {
		merged = append([]antMsg{{Role: "user", Content: []map[string]any{{"type": "text", "text": "Continue."}}}}, merged...)
	}

	wireMsgs := make([]map[string]any, 0, len(merged))
	for _, mm := range merged {
		wireMsgs = append(wireMsgs, map[string]any{
			"role":    mm.Role,
			"content": mm.Content,
		})
	}
	payload := map[string]any{
		"model":      target.Model,
		"max_tokens": streamOutputLimit,
		"system":     prompt.Instructions,
		"messages":   wireMsgs,
		"stream":     true,
	}
	if len(prompt.Tools) > 0 {
		tools := make([]map[string]any, 0, len(prompt.Tools))
		for _, spec := range prompt.Tools {
			tools = append(tools, map[string]any{
				"name":         spec.Name,
				"description":  spec.Description,
				"input_schema": spec.Parameters,
			})
		}
		payload["tools"] = tools
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Result{}, err
	}

	endpoint := ProviderOrigin("anthropic") + "/v1/messages"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")

	resp, err := client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{}, readProviderHTTPError(resp)
	}
	return ParseAnthropicV2SSE(resp.Body, cb)
}

func ParseAnthropicV2SSE(body io.Reader, cb agents.Callbacks) (Result, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 8192), 2*1024*1024)

	var out Result
	var textBuf, reasonBuf strings.Builder
	blockKind := map[int]string{}
	toolsByIndex := map[int]*providerToolCall{}
	toolOrder := []int{}
	eventName := ""
	var dataLines []string
	var started, stopped, metered bool
	var initialOutput int64

	flush := func() error {
		if len(dataLines) == 0 {
			eventName = ""
			return nil
		}
		rawData := strings.TrimSpace(strings.Join(dataLines, "\n"))
		ev := eventName
		eventName = ""
		dataLines = nil
		if rawData == "" {
			return nil
		}
		var frame struct {
			Type    string `json:"type"`
			Index   int    `json:"index"`
			Message *struct {
				ID    string `json:"id"`
				Model string `json:"model"`
				Usage *struct {
					InputTokens  int64 `json:"input_tokens"`
					CacheRead    int64 `json:"cache_read_input_tokens"`
					CacheWrite   int64 `json:"cache_creation_input_tokens"`
					OutputTokens int64 `json:"output_tokens"`
				} `json:"usage"`
			} `json:"message"`
			ContentBlock *struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"content_block"`
			Delta *struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				Thinking    string `json:"thinking"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
			Usage *struct {
				InputTokens  *int64 `json:"input_tokens"`
				CacheRead    *int64 `json:"cache_read_input_tokens"`
				CacheWrite   int64  `json:"cache_creation_input_tokens"`
				OutputTokens int64  `json:"output_tokens"`
			} `json:"usage"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(rawData), &frame) != nil {
			return errStreamReceipt
		}
		kind := frame.Type
		if kind == "" {
			kind = ev
		}
		if stopped && kind != "ping" || frame.Usage != nil && kind != "message_delta" {
			return errStreamReceipt
		}
		switch kind {
		case "message_stop":
			if !started || !uniqueReceipt(rawData) {
				return errStreamReceipt
			}
			stopped = true
		case "message_start":
			if started || frame.Message == nil || !uniqueReceipt(rawData) {
				return errStreamReceipt
			}
			started = true
			out.ResponseID = frame.Message.ID
			out.ReportedModel = frame.Message.Model
			if u := frame.Message.Usage; u != nil {
				// Cache creation has a separate tariff. Never settle it as ordinary input.
				if u.CacheWrite != 0 || u.InputTokens < 0 || u.CacheRead < 0 || u.InputTokens > math.MaxInt64-u.CacheRead || u.OutputTokens < 0 {
					return errors.New("unverified provider input charges")
				}
				out.InputTokens = u.InputTokens + u.CacheRead
				out.CachedTokens = u.CacheRead
				initialOutput = u.OutputTokens
			}
		case "content_block_start":
			if frame.ContentBlock != nil {
				blockKind[frame.Index] = frame.ContentBlock.Type
				if frame.ContentBlock.Type == "tool_use" {
					toolsByIndex[frame.Index] = &providerToolCall{
						CallID: frame.ContentBlock.ID,
						Name:   frame.ContentBlock.Name,
					}
					toolOrder = append(toolOrder, frame.Index)
				}
			}
		case "content_block_delta":
			if frame.Delta == nil {
				return nil
			}
			switch frame.Delta.Type {
			case "text_delta":
				if frame.Delta.Text != "" {
					textBuf.WriteString(frame.Delta.Text)
					if cb.OnTextDelta != nil {
						cb.OnTextDelta(frame.Delta.Text)
					}
				}
			case "thinking_delta":
				if frame.Delta.Thinking != "" {
					reasonBuf.WriteString(frame.Delta.Thinking)
					if cb.OnThinkingDelta != nil {
						cb.OnThinkingDelta(frame.Delta.Thinking)
					}
				}
			case "input_json_delta":
				if tc := toolsByIndex[frame.Index]; tc != nil {
					tc.ArgsJSON += frame.Delta.PartialJSON
				}
			}
		case "message_delta":
			if !started || !uniqueReceipt(rawData) {
				return errStreamReceipt
			}
			if u := frame.Usage; u != nil {
				// A delta may omit or null the opening counters. Repeated values
				// must agree before either budget releases its reservation.
				if metered || u.CacheWrite != 0 || u.OutputTokens < initialOutput ||
					u.InputTokens != nil && *u.InputTokens != out.InputTokens-out.CachedTokens ||
					u.CacheRead != nil && *u.CacheRead != out.CachedTokens {
					return errStreamReceipt
				}
				metered = true
				out.OutputTokens = u.OutputTokens
			}
			if frame.Delta != nil && frame.Delta.StopReason != "" {
				out.FinishReason = frame.Delta.StopReason
			}
		case "error":
			if frame.Error != nil && frame.Error.Message != "" {
				return fmt.Errorf("anthropic stream error: %s", SanitizeDiagValue(frame.Error.Message, 240))
			}
			return errors.New("anthropic stream error")
		}
		return nil
	}

	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			if err := flush(); err != nil {
				return Result{}, err
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(line[len("event:"):])
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimPrefix(line[len("data:"):], " "))
		}
	}
	if err := scanner.Err(); err != nil {
		return interruptedUsage(out, err, stopped && len(dataLines) == 0 && eventName == ""), err
	}
	if err := flush(); err != nil {
		return Result{}, err
	}
	if !stopped {
		return Result{}, errStreamReceipt
	}
	out.Text = textBuf.String()
	out.Reasoning = reasonBuf.String()
	for i, idx := range toolOrder {
		tc := toolsByIndex[idx]
		if tc == nil || tc.Name == "" {
			continue
		}
		cid := strings.TrimSpace(tc.CallID)
		if cid == "" {
			cid = fmt.Sprintf("toolu_%d", i+1)
		}
		args := strings.TrimSpace(tc.ArgsJSON)
		if args == "" {
			args = "{}"
		}
		out.ToolCalls = append(out.ToolCalls, providerToolCall{
			CallID:   cid,
			Name:     tc.Name,
			ArgsJSON: args,
		})
	}
	return out, nil
}

func CallCompatibleV2(ctx context.Context, client *http.Client, target Route, prompt agents.Prompt, cb agents.Callbacks) (Result, error) {
	remoteModel := ProviderRemoteModel(target.Provider, target.Model)
	if remoteModel == "" {
		remoteModel = target.Model
	}
	msgs := make([]map[string]any, 0, len(prompt.Messages)*2+1)
	if strings.TrimSpace(prompt.Instructions) != "" {
		msgs = append(msgs, map[string]any{
			"role":    "system",
			"content": prompt.Instructions,
		})
	}
	lastUserIdx := lastUserMessageIdx(prompt.Messages)
	for idx, m := range prompt.Messages {
		switch m.Role {
		case "user":
			if idx == lastUserIdx && len(prompt.CurrentTurnImages) > 0 {
				parts := []any{map[string]any{"type": "text", "text": m.Content}}
				for _, img := range prompt.CurrentTurnImages {
					parts = append(parts, map[string]any{
						"type": "image_url",
						"image_url": map[string]any{
							"url": "data:" + img.MediaType + ";base64," + img.Data,
						},
					})
				}
				msgs = append(msgs, map[string]any{
					"role":    "user",
					"content": parts,
				})
			} else {
				msgs = append(msgs, map[string]any{
					"role":    "user",
					"content": m.Content,
				})
			}
		case "assistant":
			entry := map[string]any{
				"role": "assistant",
			}
			if m.Content != "" {
				entry["content"] = m.Content
			} else if len(m.ToolCalls) > 0 {
				entry["content"] = nil
			} else {
				continue
			}
			if len(m.ToolCalls) > 0 {
				tcs := make([]map[string]any, 0, len(m.ToolCalls))
				for i, tc := range m.ToolCalls {
					args := strings.TrimSpace(tc.ArgsJSON)
					if args == "" {
						args = "{}"
					}
					tcs = append(tcs, map[string]any{
						"id":   safeCallID(tc, i),
						"type": "function",
						"function": map[string]any{
							"name":      tc.ToolName,
							"arguments": args,
						},
					})
				}
				entry["tool_calls"] = tcs
			}
			msgs = append(msgs, entry)
			for i, tc := range m.ToolCalls {
				msgs = append(msgs, map[string]any{
					"role":         "tool",
					"tool_call_id": safeCallID(tc, i),
					"content":      toolOutputJSONForWire(tc),
				})
			}
		}
	}

	payload := map[string]any{
		"model":          remoteModel,
		"messages":       msgs,
		"max_tokens":     streamOutputLimit,
		"stream":         true,
		"stream_options": map[string]bool{"include_usage": true},
	}
	if len(prompt.Tools) > 0 {
		tools := make([]map[string]any, 0, len(prompt.Tools))
		for _, spec := range prompt.Tools {
			tools = append(tools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        spec.Name,
					"description": spec.Description,
					"parameters":  spec.Parameters,
				},
			})
		}
		payload["tools"] = tools
		payload["tool_choice"] = "auto"
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Result{}, err
	}

	endpoint := ProviderOrigin(target.Provider) + ProviderBasePath(target.Provider) + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")

	resp, err := client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{}, readProviderHTTPError(resp)
	}
	return ParseCompatibleV2SSE(resp.Body, cb)
}

func ParseCompatibleV2SSE(body io.Reader, cb agents.Callbacks) (Result, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 8192), 2*1024*1024)

	var out Result
	var done, delimited, metered, usageID bool
	var textBuf, reasonBuf strings.Builder
	byIndex := map[int]*providerToolCall{}
	order := []int{}

	ensureTool := func(idx int) *providerToolCall {
		if tc, ok := byIndex[idx]; ok {
			return tc
		}
		tc := &providerToolCall{}
		byIndex[idx] = tc
		order = append(order, idx)
		return tc
	}

	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if done && line == "" {
			delimited = true
		}
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "" {
			continue
		}
		if done {
			return Result{}, errStreamReceipt
		}
		if raw == "[DONE]" {
			done = true
			continue
		}
		var frame struct {
			Model   string `json:"model"`
			ID      string `json:"id"`
			Choices []struct {
				Delta struct {
					Content          *string `json:"content"`
					ReasoningContent *string `json:"reasoning_content"`
					Reasoning        *string `json:"reasoning"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function *struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens        int64 `json:"prompt_tokens"`
				CompletionTokens    int64 `json:"completion_tokens"`
				PromptTokensDetails *struct {
					CachedTokens int64 `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(raw), &frame) != nil {
			return Result{}, errStreamReceipt
		}
		if frame.Error != nil && frame.Error.Message != "" {
			return Result{}, fmt.Errorf("provider stream error: %s", SanitizeDiagValue(frame.Error.Message, 240))
		}
		if frame.Model != "" {
			if out.ReportedModel != "" && out.ReportedModel != frame.Model {
				return Result{}, errStreamReceipt
			}
			out.ReportedModel = frame.Model
		}
		if frame.ID != "" {
			if out.ResponseID != "" && out.ResponseID != frame.ID {
				return Result{}, errStreamReceipt
			}
			out.ResponseID = frame.ID
		}
		if frame.Usage != nil {
			if metered || !uniqueReceipt(raw) {
				return Result{}, errStreamReceipt
			}
			metered = true
			usageID = frame.ID != ""
			out.InputTokens = frame.Usage.PromptTokens
			out.OutputTokens = frame.Usage.CompletionTokens
			if frame.Usage.PromptTokensDetails != nil {
				out.CachedTokens = frame.Usage.PromptTokensDetails.CachedTokens
			}
		}
		for _, ch := range frame.Choices {
			if ch.FinishReason != nil && *ch.FinishReason != "" {
				out.FinishReason = *ch.FinishReason
			}
			for _, piece := range []*string{ch.Delta.ReasoningContent, ch.Delta.Reasoning} {
				if piece != nil && *piece != "" {
					reasonBuf.WriteString(*piece)
					if cb.OnThinkingDelta != nil {
						cb.OnThinkingDelta(*piece)
					}
				}
			}
			if ch.Delta.Content != nil && *ch.Delta.Content != "" {
				textBuf.WriteString(*ch.Delta.Content)
				if cb.OnTextDelta != nil {
					cb.OnTextDelta(*ch.Delta.Content)
				}
			}
			for _, tcDelta := range ch.Delta.ToolCalls {
				tc := ensureTool(tcDelta.Index)
				if tcDelta.ID != "" {
					tc.CallID = tcDelta.ID
				}
				if tcDelta.Function != nil {
					if tcDelta.Function.Name != "" {
						tc.Name += tcDelta.Function.Name
					}
					if tcDelta.Function.Arguments != "" {
						tc.ArgsJSON += tcDelta.Function.Arguments
					}
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return interruptedUsage(out, err, delimited && metered && usageID), err
	}
	if metered && !done {
		return Result{}, errStreamReceipt
	}
	out.Text = textBuf.String()
	out.Reasoning = reasonBuf.String()
	for i, idx := range order {
		tc := byIndex[idx]
		if tc == nil || tc.Name == "" {
			continue
		}
		cid := strings.TrimSpace(tc.CallID)
		if cid == "" {
			cid = fmt.Sprintf("call_%d", i+1)
		}
		args := strings.TrimSpace(tc.ArgsJSON)
		if args == "" {
			args = "{}"
		}
		out.ToolCalls = append(out.ToolCalls, providerToolCall{
			CallID:   cid,
			Name:     tc.Name,
			ArgsJSON: args,
		})
	}
	return out, nil
}

type providerHTTPStatusError struct {
	StatusCode int
	Message    string
}

func (e *providerHTTPStatusError) Error() string {
	return fmt.Sprintf("provider returned HTTP %d: %s", e.StatusCode, e.Message)
}

func readProviderHTTPError(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var parsed struct {
		Error *struct {
			Message string          `json:"message"`
			Type    string          `json:"type"`
			Code    json.RawMessage `json:"code"`
		} `json:"error"`
		Message string `json:"message"`
	}
	msg := ""
	if json.Unmarshal(raw, &parsed) == nil {
		if resp.StatusCode == http.StatusBadRequest && parsed.Error != nil &&
			(parsed.Error.Type == "exceed_context_size_error" || string(parsed.Error.Code) == `"context_length_exceeded"`) {
			return agents.ErrChatContextLimit
		}
		if parsed.Error != nil && parsed.Error.Message != "" {
			msg = parsed.Error.Message
		} else if parsed.Message != "" {
			msg = parsed.Message
		}
	}
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	return &providerHTTPStatusError{
		StatusCode: resp.StatusCode,
		Message:    SanitizeDiagValue(msg, 240),
	}
}

func runFixtureProviderV2(_ context.Context, prompt agents.Prompt, cb agents.Callbacks) (Result, error) {
	// Deterministic fixture responder that exercises multi-step Tier-1 read tools
	// and Tier-2 owner-approved actions without external network calls.
	var lastUser string
	hasRecentToolResult := false
	var lastToolName, lastToolStatus, lastToolOutput string
	for i := len(prompt.Messages) - 1; i >= 0; i-- {
		m := prompt.Messages[i]
		if m.Role == "user" {
			lastUser = strings.ToLower(m.Content)
			break
		}
		if m.Role == "assistant" && len(m.ToolCalls) > 0 && !hasRecentToolResult {
			hasRecentToolResult = true
			lastTC := m.ToolCalls[len(m.ToolCalls)-1]
			lastToolName = lastTC.ToolName
			lastToolStatus = lastTC.Status
			lastToolOutput = toolOutputJSONForWire(lastTC)
		}
	}

	if hasRecentToolResult {
		reply := fmt.Sprintf("Fixture agent reviewed `%s` (%s): %s", lastToolName, lastToolStatus, agents.SanitizeTitle(lastToolOutput, "completed"))
		if lastToolName == "web_search" {
			reply = "Fixture agent reviewed `web_search` (completed): see [Solana Documentation](https://docs.solana.invalid/fees) and [Jupiter Docs](https://docs.jup.invalid/routing)."
		}
		for _, chunk := range splitFixtureChunks(reply, 18) {
			if cb.OnTextDelta != nil {
				cb.OnTextDelta(chunk)
			}
		}
		return Result{
			ResponseID:   "fixture-resp-tool-followup",
			Text:         reply,
			InputTokens:  64,
			OutputTokens: 28,
			FinishReason: "completed",
		}, nil
	}

	if len(prompt.Tools) > 0 {
		switch {
		case hasFixtureTool(prompt.Tools, "request_secret") && (strings.Contains(lastUser, "request secret") || strings.Contains(lastUser, "secret card")):
			return Result{
				ResponseID: "fixture-resp-request-secret",
				ToolCalls: []providerToolCall{{
					CallID:   "fixture_call_secret_1",
					Name:     "request_secret",
					ArgsJSON: `{"kind":"provider_api_key","provider":"anthropic","label":"Anthropic API key","reason":"Connect Anthropic for portfolio review"}`,
				}},
				InputTokens:  44,
				OutputTokens: 20,
				FinishReason: "tool_calls",
			}, nil
		case hasFixtureTool(prompt.Tools, "web_search") && (strings.Contains(lastUser, "web search") || strings.Contains(lastUser, "search the web") || strings.Contains(lastUser, "search web")):
			return Result{
				ResponseID: "fixture-resp-web-search",
				ToolCalls: []providerToolCall{{
					CallID:   "fixture_call_web_search_1",
					Name:     "web_search",
					ArgsJSON: `{"query":"solana transaction fees","limit":3}`,
				}},
				InputTokens:  42,
				OutputTokens: 18,
				FinishReason: "tool_calls",
			}, nil
		case strings.Contains(lastUser, "draft a task") || strings.Contains(lastUser, "draft task") || strings.Contains(lastUser, "monitor sol"):
			return Result{
				ResponseID: "fixture-resp-task",
				ToolCalls: []providerToolCall{{
					CallID:   "fixture_call_task_1",
					Name:     "draft_task",
					ArgsJSON: `{"name":"SOL Volatility Watch","description":"Check live SOL price and quote 1 SOL to USDC for spread drift.","intervalSeconds":300}`,
				}},
				InputTokens:  48,
				OutputTokens: 24,
				FinishReason: "tool_calls",
			}, nil
		case strings.Contains(lastUser, "quote") && !strings.Contains(lastUser, "swap"):
			return Result{
				ResponseID: "fixture-resp-quote",
				ToolCalls: []providerToolCall{{
					CallID:   "fixture_call_quote_1",
					Name:     "get_swap_quote",
					ArgsJSON: `{"fromToken":"SOL","toToken":"USDC","amount":"1","slippageBps":50}`,
				}},
				InputTokens:  44,
				OutputTokens: 18,
				FinishReason: "tool_calls",
			}, nil
		case strings.Contains(lastUser, "price"):
			return Result{
				ResponseID: "fixture-resp-price",
				ToolCalls: []providerToolCall{{
					CallID:   "fixture_call_price_1",
					Name:     "get_token_price",
					ArgsJSON: `{"tokens":["SOL","USDC"]}`,
				}},
				InputTokens:  44,
				OutputTokens: 18,
				FinishReason: "tool_calls",
			}, nil
		case strings.Contains(lastUser, "balance"):
			return Result{
				ResponseID: "fixture-resp-balances",
				ToolCalls: []providerToolCall{{
					CallID:   "fixture_call_balances_1",
					Name:     "get_wallet_balances",
					ArgsJSON: `{}`,
				}},
				InputTokens:  44,
				OutputTokens: 18,
				FinishReason: "tool_calls",
			}, nil
		case strings.Contains(lastUser, "swap"):
			return Result{
				ResponseID: "fixture-resp-swap",
				ToolCalls: []providerToolCall{{
					CallID:   "fixture_call_swap_1",
					Name:     "draft_swap",
					ArgsJSON: `{"fromToken":"USDC","toToken":"SOL","amount":"10","network":"devnet","maxSlippageBps":50,"rationale":"Fixture swap draft for owner review."}`,
				}},
				InputTokens:  48,
				OutputTokens: 24,
				FinishReason: "tool_calls",
			}, nil
		case strings.Contains(lastUser, "remember") || strings.Contains(lastUser, "save memory"):
			return Result{
				ResponseID: "fixture-resp-mem",
				ToolCalls: []providerToolCall{{
					CallID:   "fixture_call_mem_1",
					Name:     "save_memory",
					ArgsJSON: `{"title":"Fixture trading rule","content":"Never risk more than 1% per setup.","tags":"risk,rule","pinned":true}`,
				}},
				InputTokens:  48,
				OutputTokens: 24,
				FinishReason: "tool_calls",
			}, nil
		case strings.Contains(lastUser, "wallet") || strings.Contains(lastUser, "account"):
			return Result{
				ResponseID: "fixture-resp-wallets",
				ToolCalls: []providerToolCall{{
					CallID:   "fixture_call_wallets_1",
					Name:     "list_wallets",
					ArgsJSON: `{}`,
				}},
				InputTokens:  42,
				OutputTokens: 16,
				FinishReason: "tool_calls",
			}, nil
		case strings.Contains(lastUser, "status"):
			return Result{
				ResponseID: "fixture-resp-status",
				ToolCalls: []providerToolCall{{
					CallID:   "fixture_call_status_1",
					Name:     "workspace_status",
					ArgsJSON: `{}`,
				}},
				InputTokens:  42,
				OutputTokens: 16,
				FinishReason: "tool_calls",
			}, nil
		}
	}

	reply := "Fixture response ready. Ask about wallets, status, or propose a draft swap."
	if len(prompt.CurrentTurnImages) > 0 {
		reply = fmt.Sprintf("Fixture vision inspected %d chart screenshot(s): key support/resistance and momentum context noted.", len(prompt.CurrentTurnImages))
	} else if strings.Contains(strings.ToLower(prompt.Instructions), "autonomous desk governor") {
		reply = "APPROVE: Fixture risk governor verified context and constraints."
	} else if strings.Contains(lastUser, "render visual") || strings.Contains(lastUser, "visual report") {
		reply = "Visual snapshot ready:\n\n```fased-visual\n{\"type\":\"metrics\",\"title\":\"Portfolio Snapshot\",\"items\":[{\"label\":\"SOL\",\"value\":\"$184.20\",\"delta\":\"+4.2%\",\"tone\":\"positive\"},{\"label\":\"USDC\",\"value\":\"$1,250.00\"}]}\n```\n\n```fased-html\n<section><h4>Fee Breakdown</h4><p>Priority fee: <strong>0.0002 SOL</strong></p><script>window.__fasedXss=1</script><a href=\"javascript:alert(1)\">blocked</a></section>\n```"
	}
	for _, chunk := range splitFixtureChunks(reply, 18) {
		if cb.OnTextDelta != nil {
			cb.OnTextDelta(chunk)
		}
	}
	return Result{
		ResponseID:   "fixture-resp-text",
		Text:         reply,
		InputTokens:  32,
		OutputTokens: 18,
		FinishReason: "completed",
	}, nil
}

func hasFixtureTool(tools []agents.AgentToolSpec, name string) bool {
	for _, spec := range tools {
		if spec.Name == name {
			return true
		}
	}
	return false
}

func splitFixtureChunks(s string, size int) []string {
	if size <= 0 || len(s) <= size {
		return []string{s}
	}
	var out []string
	for i := 0; i < len(s); i += size {
		end := i + size
		if end > len(s) {
			end = len(s)
		}
		out = append(out, s[i:end])
	}
	return out
}

func (s *Connections) ValidateProfileRoute(p agents.AgentProfile) error {
	if !ValidConnectionRef(p.ConnectionRef) || p.Model == "" || p.Model == FixtureAIModel {
		return errors.New("select an account and current model")
	}
	conn, err := s.AIConnection(p.ConnectionRef)
	if err != nil || conn.Ref != p.ConnectionRef || conn.PlanPaused || conn.Locked || conn.Disabled || conn.Provider != p.Provider {
		return errors.New("unlock the selected connection first")
	}
	policy := DynamicModelPolicy(conn.Provider, p.Model, conn.AuthMethod)
	if policy == nil || s.Now().Unix() < policy.ReviewedAt || PolicyProvider(policy) != p.Provider {
		return errors.New("agent model unavailable")
	}
	available := false
	for _, m := range conn.Catalog.Models {
		if m.ID == p.Model && m.Selectable {
			available = true
			break
		}
	}
	if !available {
		return errors.New("refresh this account and select an available current model")
	}
	return nil
}

func ValidateChatRoute(ref, model string) error {
	if ref != "" && !ValidConnectionRef(ref) {
		return errors.New("invalid AI connection reference")
	}
	if model != "" && !ValidProviderModelID(model) {
		return errors.New("invalid model identifier")
	}
	return nil
}

func (s *Connections) ContextCharLimit(modelID string, ceiling int) int {
	id := strings.TrimSpace(modelID)
	meta, ok := s.ResolveManifestModel("", id)
	if !ok {
		meta, ok = CurrentProviderModel(id)
	}
	if !ok || meta.ContextTokens <= 0 {
		return ceiling
	}
	return min(ceiling, max(8000, int(meta.ContextTokens*2)))
}

func (r Route) matches(v AIConnectionView) bool {
	return !v.Locked && !v.Disabled && !v.PlanPaused && r.Ref == v.Ref && r.Provider == v.Provider && r.AuthMethod == v.AuthMethod
}
