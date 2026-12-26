package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/fased-ai/fased-app/internal/permissions"
)

// FieldPolicy is per inference run. Alias values never become tool parameters.
type FieldPolicy struct {
	Exclude                      permissions.Exclusions
	Remote, Exact, Private       bool
	validationOnly, sharedMemory bool
	aliases                      map[string]string
}

var sensitiveText = regexp.MustCompile(`(?i)(?:\b(?:mnemonic|seed phrase|recovery phrase|backup phrase|private key)\s+(?:is\s+)?(?:[a-z]+\s+){3,}|\b(?:signing[ _-]?key|backup[ _-]?phrase|seed|access_token|id_token|session_token|recovery[ _-]?(?:phrase|words|key)|seed[ _-]?(?:phrase|words)|mnemonic|private[ _-]?key|access[ _-]?token|refresh[ _-]?token|password|api[ _-]?key|passphrase|client[ _-]?secret|authorization|cookie|secret)\b["']?\s*[:=]\s*[^\s,}]|\bbearer\s+[a-z0-9._+/=-]{6,}|\b(?:xai-|sk-|ghp_|fased_(?:cli_)?mcp_|AIza|xox[bp]-)[a-z0-9_-]{8,}|\b(?:0x)?[a-f0-9]{64}\b|\b[1-9A-HJ-NP-Za-km-z]{85,88}\b|-----BEGIN [A-Z ]*PRIVATE KEY|(?:data:[^,]*;base64,)|\beyJ[a-z0-9_-]+\.[a-z0-9_-]+\.)`)
var privateURL = regexp.MustCompile(`(?i)(?:https?|wss?)://[^\s"<>]*(?:@|\?|rpc|helius|infura|alchemy|/v[23]/)[^\s"<>]*`)
var identity = regexp.MustCompile(`\b(?:0x[a-fA-F0-9]{40}|[1-9A-HJ-NP-Za-km-z]{32,44})\b|[\w.+-]+@[\w.-]+\.[A-Za-z]{2,}`)
var accountText = regexp.MustCompile(`(?i)\b(?:account|wallet|owner|user)(?:[ _-]?(?:id|name|ref|label))?\s*[:=]\s*("[^"\n]+"|[^\s,;}]+)`)
var denominated = regexp.MustCompile(`(?i)\b[0-9][0-9,.]*\s*(?:btc|eth|sol|usdt?|usdc|usd|eur|lamports?|sats?)\b`)
var financialText = regexp.MustCompile(`(?i)(?:\b(?:balance|equity|portfolio value|net worth|position size|quantity|notional|pnl|collateral|amount|holdings?)\s*(?:is|of|[:=])?\s*[$€£]?[+-]?[0-9][0-9,._]*|[$€£][0-9][0-9,.]*)`)
var privateField = regexp.MustCompile(`(?:backup|signingkey|masterkey|keystore|privatekey|secret|apikey|password|passphrase|mnemonic|recovery|seedphrase|authorization|cookie|rpcurl|rpcendpoint|accesstoken|refreshtoken|bearertoken|signature|keypair|sessiontoken|credential|rawtransaction)`)
var aliasMarker = regexp.MustCompile(`(?i)\[(?:private-|account )[0-9]+\]`)
var identifierField = regexp.MustCompile(`(?:address|wallet|owner|account|publickey|pubkey|email|userid|identity|beneficiary|recipient)(?:id|ref|name|label|key|address|number)?$`)
var publicField = regexp.MustCompile(`(?:market|headline|news|quote|price|candle|ticker|indicator|symbol|orderbook|chart|public|worldintel|source|ohlcv|^bars$)`)
var valueField = regexp.MustCompile(`(?:accounting|costbasis|totalbought|totalsold|netposition|valueusd|totalcost|qty|allocation|balance|amount|equity|quantity|notional|portfoliovalue|totalvalue|positionvalue|positionsize|size|pnl|margin|collateral|cash|networth|exposure|holdings|riskbudget|riskamount|lamports|freeusd|lockedusd)`)

func (f *FieldPolicy) Rules() permissions.DataRules {
	to := permissions.Local
	if f.Private {
		to = permissions.Private
	} else if f.Remote {
		to = permissions.External
	}
	return f.Exclude.Apply(permissions.Classify(to, f.Exact))
}

func UnsafeAIText(text string) bool {
	return !utf8.ValidString(text) || strings.ContainsRune(text, 0) || sensitiveText.MatchString(text) || privateURL.MatchString(text)
}
func SafeAIText(text string) string {
	if UnsafeAIText(text) {
		return "[sensitive content withheld]"
	}
	if json.Valid([]byte(text)) && strings.Contains(text, "{") {
		return (&FieldPolicy{}).JSON(text)
	}
	return text
}
func deliveryText(s string) string { return (&FieldPolicy{Remote: true}).Content(s) }
func (f *FieldPolicy) alias(key string) string {
	if f.aliases == nil {
		f.aliases = make(map[string]string)
	}
	if a, ok := f.aliases[key]; ok {
		return a
	}
	a := fmt.Sprintf("[private-%d]", len(f.aliases)+1)
	f.aliases[key] = a
	return a
}

// Display is one way. No financial identifier is returned to the caller.
func (f *FieldPolicy) Display(text string) string {
	text = aliasMarker.ReplaceAllStringFunc(text, func(a string) string {
		if strings.HasPrefix(a, "[private-") {
			n, _ := strconv.Atoi(a[len("[private-") : len(a)-1])
			if n > 0 && n <= len(f.aliases) {
				return fmt.Sprintf("[Account %d]", n)
			}
		}
		return a
	})
	return SafeAIText(text)
}
func (f *FieldPolicy) text(text string) string {
	if UnsafeAIText(text) {
		return "[sensitive content withheld]"
	}
	if f.Remote {
		alias := f.alias
		if f.Exclude.Identity {
			alias = func(string) string { return "[identity withheld]" }
		}
		text = accountText.ReplaceAllStringFunc(text, func(match string) string {
			value := accountText.FindStringSubmatch(match)[1]
			return strings.TrimSuffix(match, value) + alias(strings.Trim(value, "\""))
		})
		text = identity.ReplaceAllStringFunc(text, alias)
		if f.Rules().Financial != permissions.Full {
			text = financialText.ReplaceAllString(text, "[amount withheld]")
			text = denominated.ReplaceAllString(text, "[amount withheld]")
		}
	}
	return text
}

var keySeparators = strings.NewReplacer("_", "", "-", "", " ", "", ".", "")

func normalKey(k string) string {
	return keySeparators.Replace(strings.ToLower(k))
}
func number(v any) (float64, bool) {
	var raw string
	switch x := v.(type) {
	case json.Number:
		raw = x.String()
	case string:
		raw = x
	default:
		return 0, false
	}
	n, err := strconv.ParseFloat(raw, 64)
	return n, err == nil && !math.IsInf(n, 0) && !math.IsNaN(n)
}

func project(out map[string]any, key string, v any, base, scale float64) {
	if n, ok := number(v); ok && base > 0 {
		if ratio := n / base * scale; !math.IsInf(ratio, 0) {
			out[key] = ratio
		}
	}
}

func restrictedField(key string, r permissions.DataRules) bool {
	switch {
	case strings.Contains(key, "journal"):
		return r.Journal != permissions.Full
	case strings.Contains(key, "strategy") || key == "strategies" || key == "fasedscript" || key == "scripts":
		return r.Strategies != permissions.Full
	case strings.Contains(key, "attachment") || key == "file" || key == "files" || key == "filecontent" || key == "filepath":
		return r.Files != permissions.Full
	case key == "history" || key == "memory" || key == "memories" || key == "messages" || key == "chathistory":
		return true
	}
	return false
}

func (f *FieldPolicy) walk(v any, depth int) any {
	if depth > 24 {
		return "[nested content withheld]"
	}
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		rules := f.Rules()
		var total, risk float64
		for k, w := range x {
			switch normalKey(k) {
			case "portfoliovalue":
				total, _ = number(w)
			case "riskbudget":
				risk, _ = number(w)
			}
		}
		for k, w := range x {
			key := normalKey(k)
			if privateField.MatchString(key) || key == "idtoken" || key == "seedwords" || key == "signedtransaction" || key == "seed" || key == "token" || key == "rpc" || key == "raw" || key == "base64" || UnsafeAIText(k) {
				continue
			}
			if f.Exclude.Identity && (identifierField.MatchString(key) || identity.MatchString(k)) ||
				f.Exclude.Financial && (valueField.MatchString(key) || key == "riskunits" || key == "equitypointscount" || key == "positionvaluepercent" || key == "positions") ||
				f.Exclude.Orders && (strings.Contains(key, "order") || strings.Contains(key, "fill") || key == "trades" || key == "limitprice" || key == "stopprice") ||
				f.Exclude.Public && publicField.MatchString(key) {
				continue
			}
			if f.Remote && identity.MatchString(k) {
				k = f.alias(k)
			}
			switch {
			case !f.validationOnly && restrictedField(key, rules) && !(depth == 0 && f.sharedMemory && key == "memories"):
				continue
			case rules.Orders != permissions.Full && (strings.Contains(key, "orderid") || key == "order" || key == "orders" || key == "orderprice" || key == "limitprice" || key == "stopprice" || key == "fillprice"):
				continue
			case rules.Identity == permissions.Masked && identifierField.MatchString(key):
				if s, ok := w.(string); ok && s != "" {
					out[k] = f.alias(s)
				}
			case k == "equityPointsCount" && rules.Financial == permissions.Masked:
				// QuantLab exposes the series length, never equity values or arbitrary strings.
				if n, ok := w.(json.Number); ok {
					if count, err := n.Int64(); err == nil && count >= 0 {
						out[k] = count
					}
				}
			case !f.validationOnly && (key == "balancepercent" || key == "allocationpercent" || key == "allocationpct" || key == "positionvaluepercent" || key == "riskunits"):
				if n, ok := number(w); ok {
					if _, exists := out[k]; !exists {
						out[k] = n
					}
				}
			case rules.Financial == permissions.Masked && valueField.MatchString(key):
				switch key {
				case "balance", "positionvalue", "allocation":
					project(out, k+"Percent", w, total, 100)
				case "riskamount":
					project(out, "riskUnits", w, risk, 1)
				}
			default:
				out[k] = f.walk(w, depth+1)
			}
		}
		return out
	case []any:
		for i := range x {
			x[i] = f.walk(x[i], depth+1)
		}
	case string:
		if strings.HasPrefix(strings.TrimSpace(x), "{") || strings.HasPrefix(strings.TrimSpace(x), "[") {
			if u, ok := decodePrivacyJSON(x); ok {
				return f.encode(f.walk(u, depth+1))
			}
		}
		if f.Remote && strings.Contains(x, "{") {
			return "[unstructured data withheld]"
		}
		return f.text(x)
	}
	return v
}
func decodePrivacyJSON(raw string) (any, bool) {
	if len(raw) > 1024*1024 || !json.Valid([]byte(raw)) {
		return nil, false
	}
	var v any
	d := json.NewDecoder(bytes.NewBufferString(raw))
	d.UseNumber()
	err := d.Decode(&v)
	return v, err == nil
}
func (f *FieldPolicy) encode(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return `{"error":"withheld"}`
	}
	return string(data)
}
func (f *FieldPolicy) JSON(raw string) string {
	v, ok := decodePrivacyJSON(raw)
	if !ok {
		return `{"error":"withheld"}`
	}
	return f.encode(f.walk(v, 0))
}
func (f *FieldPolicy) Content(s string) string {
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") && json.Valid([]byte(trimmed)) {
		return f.JSON(trimmed)
	}
	if (f.Remote || strings.Contains(s, `{"`)) && strings.Contains(s, "{") {
		// Filter embedded JSON before treating untrusted prose as text.
		var b strings.Builder
		for i := strings.IndexByte(s, '{'); i >= 0; i = strings.IndexByte(s, '{') {
			b.WriteString(f.text(s[:i]))
			d := json.NewDecoder(strings.NewReader(s[i:]))
			var raw json.RawMessage
			if d.Decode(&raw) != nil {
				return "[unstructured data withheld]"
			}
			b.WriteString(f.JSON(string(raw)))
			s = s[i+int(d.InputOffset()):]
		}
		b.WriteString(f.text(s))
		return b.String()
	}
	return f.text(s)
}
func SafeArguments(raw string) bool {
	if raw == "" {
		return true
	}
	if UnsafeAIText(raw) || strings.Contains(raw, "[private-") {
		return false
	}
	v, ok := decodePrivacyJSON(raw)
	if !ok {
		return false
	}
	f := FieldPolicy{validationOnly: true}
	canonical := f.encode(v)
	return canonical == f.JSON(raw) && !aliasMarker.MatchString(canonical)
}
func toolDisclosure(name string, result any) any {
	if privateTool(name) {
		return map[string]string{"status": "selection required"}
	}
	return result
}

func privateTool(name string) bool {
	switch name {
	case "list_desk_journal", "list_desk_lessons", "analyze_journal", "list_lab_scripts", "list_strategies":
		return true
	}
	return false
}

func (f *FieldPolicy) FilterPrompt(p Prompt, tools bool) (Prompt, error) {
	// No independent CLI tool channel may restore excluded data.
	if f.Exclude != (permissions.Exclusions{}) {
		tools = false
	}
	if !tools {
		p.Tools = nil
	}
	if f.Exclude.Public || f.Exclude.Context {
		if p.Purpose != "" && p.Purpose != "chat" {
			return Prompt{}, errors.New("task inputs excluded by data permissions")
		}
		last := len(p.Messages) - 1
		if last < 0 || p.Messages[last].Role != "user" || len(p.CurrentTurnImages) > 0 {
			return Prompt{}, errors.New("select a single message without context or tools")
		}
		p.Messages = p.Messages[last:]
		p.Instructions = baseInstructions("Answer the current message only.")
	}
	if (f.Remote || f.Exclude.Files) && len(p.CurrentTurnImages) > 0 {
		return Prompt{}, errors.New("remote images cannot be redacted, remove the attachment or use local AI")
	}
	p.Instructions = f.Content(p.Instructions)
	p.Messages = append([]AgentV2Message(nil), p.Messages...)
	for i := range p.Messages {
		m := &p.Messages[i]
		if f.Remote {
			m.ID, m.ThreadID, m.CallID = "", "", ""
			if privateTool(m.ToolName) {
				m.Content = ""
			}
		}
		m.Content = f.Content(m.Content)
		m.Reasoning = ""
		m.ErrorText = ""
		m.Approvals = nil
		if !tools {
			m.ToolCalls = nil
			if m.Role == "tool" {
				m.Content = ""
			}
			continue
		}
		m.ToolCalls = append([]AgentToolCall(nil), m.ToolCalls...)
		for j := range m.ToolCalls {
			tc := &m.ToolCalls[j]
			if f.Remote {
				tc.CallID = fmt.Sprintf("call_%d_%d", i, j)
				tc.ID = tc.CallID
				tc.MessageID, tc.ThreadID = "", ""
				if privateTool(tc.ToolName) {
					tc.ResultJSON, tc.ArgsJSON, tc.ErrorText = "", "", ""
				}
			}
			if tc.ArgsJSON != "" {
				tc.ArgsJSON = f.JSON(tc.ArgsJSON)
			}
			if tc.ResultJSON != "" {
				tc.ResultJSON = f.JSON(tc.ResultJSON)
			}
			tc.ErrorText = f.text(tc.ErrorText)
		}
	}
	return p, nil
}

func safeMessage(m AgentV2Message) AgentV2Message {
	m.Content = SafeAIText(m.Content)
	m.Reasoning = SafeAIText(m.Reasoning)
	m.ErrorText = SafeAIText(m.ErrorText)
	return m
}
func safeToolRecord(tc AgentToolCall) AgentToolCall {
	tc.ErrorText = SafeAIText(tc.ErrorText)
	if !SafeArguments(tc.ArgsJSON) {
		tc.ArgsJSON = "{}"
	}
	if tc.ResultJSON != "" {
		tc.ResultJSON = (&FieldPolicy{Remote: true}).JSON(tc.ResultJSON)
	}
	return tc
}
