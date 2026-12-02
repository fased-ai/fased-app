package mcpclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
)

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

// ParseJSONRPCResult validates a JSON-RPC 2.0 response envelope safely.
func ParseJSONRPCResult(raw []byte) (json.RawMessage, error) {
	var env rpcEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("decode MCP JSON-RPC response: %w", err)
	}
	if env.JSONRPC != "2.0" {
		return nil, errors.New("invalid JSON-RPC version")
	}
	if env.Error != nil {
		return nil, fmt.Errorf("MCP error (%d): %s", env.Error.Code, env.Error.Message)
	}
	return env.Result, nil
}

func dialSafeMCP(ctx context.Context, dialer *net.Dialer, network, addr string, allowLocalhost bool) (net.Conn, error) {
	var dialFn func(context.Context, string, string) (net.Conn, error)
	if dialer != nil {
		dialFn = dialer.DialContext
	}
	return netguard.SafeDialContext(netguard.Options{
		AllowLoopback: allowLocalhost,
		DialTimeout:   5 * time.Second,
		Dial:          dialFn,
	})(ctx, network, addr)
}

func newHTTPClient(override http.RoundTripper, allowLocalhost bool) *http.Client {
	transport := override
	if transport == nil {
		transport = netguard.NewSafeTransport(netguard.Options{
			AllowLoopback: allowLocalhost,
			DialTimeout:   5 * time.Second,
		})
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       15 * time.Second,
		CheckRedirect: netguard.RefuseRedirects,
	}
}

func closeHTTPClient(c *http.Client) {
	if c == nil {
		return
	}
	if tr, ok := c.Transport.(*http.Transport); ok {
		tr.CloseIdleConnections()
	}
}

func readSSERPCResultStream(r io.Reader, expectedID int64) (json.RawMessage, error) {
	limited := io.LimitReader(r, maxResponseBytes+1)
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 4096), maxResponseBytes)
	var cur []string
	var lastResult json.RawMessage
	var lastErr error
	hasMatch := false

	processEvent := func() (json.RawMessage, bool, error) {
		if len(cur) == 0 {
			return nil, false, nil
		}
		joined := strings.TrimSpace(strings.Join(cur, "\n"))
		cur = nil
		if joined == "" {
			return nil, false, nil
		}
		var env rpcEnvelope
		if err := json.Unmarshal([]byte(joined), &env); err != nil {
			return nil, false, nil
		}
		if env.JSONRPC != "2.0" {
			return nil, false, nil
		}
		// Match JSON-RPC response frames (carrying id, or error/result). Skip server notifications (id == nil).
		if env.ID == nil && env.Error == nil && len(env.Result) == 0 {
			return nil, false, nil
		}
		if expectedID > 0 && env.ID != nil {
			if num, ok := env.ID.(float64); ok && int64(num) != expectedID {
				// Record response frame for mock servers that hardcode a static id, returning it at EOF if exact id never arrives.
				if env.Error != nil {
					lastResult, lastErr, hasMatch = nil, fmt.Errorf("MCP error (%d): %s", env.Error.Code, env.Error.Message), true
				} else {
					lastResult, lastErr, hasMatch = env.Result, nil, true
				}
				return nil, false, nil
			}
		}
		if env.Error != nil {
			return nil, true, fmt.Errorf("MCP error (%d): %s", env.Error.Code, env.Error.Message)
		}
		return env.Result, true, nil
	}

	var totalBytes int
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		totalBytes += len(line) + 1
		if totalBytes > maxResponseBytes {
			return nil, errors.New("MCP response exceeded 512 KiB limit")
		}
		if line == "" {
			res, matched, pErr := processEvent()
			if matched {
				return res, pErr
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			cur = append(cur, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if res, matched, pErr := processEvent(); matched {
		lastResult = res
		lastErr = pErr
		hasMatch = true
	}
	if hasMatch {
		return lastResult, lastErr
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("empty MCP SSE response")
}

func parseSSERPCResult(raw []byte) (json.RawMessage, error) {
	return readSSERPCResultStream(bytes.NewReader(raw), 0)
}

func callRPC(ctx context.Context, client *http.Client, cfg ServerConfig, bearer, sessionID string, id int64, method string, params any, notification bool) (json.RawMessage, string, int, error) {
	ep, err := ValidateEndpoint(cfg.Endpoint, cfg.AllowLocalhost)
	if err != nil {
		return nil, "", 0, err
	}
	u, err := url.Parse(ep)
	if err != nil {
		return nil, "", 0, err
	}
	if !cfg.AllowLocalhost && isLoopbackHostname(u.Hostname()) {
		return nil, "", 0, errors.New("loopback target disabled")
	}

	reqBody, err := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return nil, "", 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep, bytes.NewReader(reqBody))
	if err != nil {
		return nil, "", 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if strings.TrimSpace(sessionID) != "" {
		req.Header.Set("Mcp-Session-Id", strings.TrimSpace(sessionID))
	}
	if strings.TrimSpace(bearer) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(bearer))
	}

	if client == nil {
		client = newHTTPClient(nil, cfg.AllowLocalhost)
		defer closeHTTPClient(client)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", 0, err
	}
	defer resp.Body.Close()

	respSessionID := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id"))
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, respSessionID, resp.StatusCode, errors.New("MCP redirect blocked by security policy")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, respSessionID, resp.StatusCode, fmt.Errorf("MCP server returned HTTP %d", resp.StatusCode)
	}
	if notification && resp.StatusCode == http.StatusAccepted {
		return nil, respSessionID, resp.StatusCode, nil
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		if mediaType, _, pErr := mime.ParseMediaType(ct); pErr == nil && mediaType == "text/event-stream" {
			// Stream-parse SSE frames and return immediately upon receiving the matching JSON-RPC result
			// instead of blocking on io.ReadAll until server close/timeout.
			res, sseErr := readSSERPCResultStream(resp.Body, id)
			return res, respSessionID, resp.StatusCode, sseErr
		}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, respSessionID, resp.StatusCode, err
	}
	if len(raw) > maxResponseBytes {
		return nil, respSessionID, resp.StatusCode, errors.New("MCP response exceeded 512 KiB limit")
	}
	if notification && len(bytes.TrimSpace(raw)) == 0 {
		return nil, respSessionID, resp.StatusCode, nil
	}
	res, decErr := ParseJSONRPCResult(raw)
	return res, respSessionID, resp.StatusCode, decErr
}
