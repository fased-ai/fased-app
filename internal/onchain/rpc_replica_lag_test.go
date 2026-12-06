package onchain_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/onchaintest"
)

type replicaLagScriptedRT struct {
	base             *onchaintest.Chain
	mu               sync.Mutex
	simulateFailures int
	sendErrorCodes   []int
	sendHTTPStatus   int
	callsByMethod    map[string]int
}

func (rt *replicaLagScriptedRT) ControlledFixture() bool { return true }

func (rt *replicaLagScriptedRT) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "rpc.fased-fixture.invalid" && r.Method == "POST" {
		body, err := io.ReadAll(io.LimitReader(r.Body, 65536))
		if err != nil {
			return nil, err
		}
		var call struct {
			ID     uint64 `json:"id"`
			Method string `json:"method"`
		}
		if err := json.Unmarshal(body, &call); err != nil {
			return nil, err
		}
		rt.mu.Lock()
		if rt.callsByMethod == nil {
			rt.callsByMethod = make(map[string]int)
		}
		rt.callsByMethod[call.Method]++
		simAttempt := rt.callsByMethod["simulateTransaction"]
		sendAttempt := rt.callsByMethod["sendTransaction"]
		simFails := rt.simulateFailures
		sendStatus := rt.sendHTTPStatus
		var sendCode int
		if sendAttempt > 0 && sendAttempt-1 < len(rt.sendErrorCodes) {
			sendCode = rt.sendErrorCodes[sendAttempt-1]
		}
		rt.mu.Unlock()

		if call.Method == "simulateTransaction" && simAttempt <= simFails {
			return jsonRPCErrorResponse(r, call.ID, -32016, "Minimum context slot has not been reached"), nil
		}
		if call.Method == "sendTransaction" {
			if sendStatus != 0 {
				return &http.Response{
					StatusCode: sendStatus,
					Header:     make(http.Header),
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":"unavailable"}`))),
					Request:    r,
				}, nil
			}
			if sendCode != 0 {
				return jsonRPCErrorResponse(r, call.ID, sendCode, "rpc error"), nil
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	return rt.base.RoundTrip(r)
}

func jsonRPCErrorResponse(r *http.Request, id uint64, code int, message string) *http.Response {
	b, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	})
	return &http.Response{
		StatusCode: 200,
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewReader(b)),
		Request:    r,
	}
}

func TestOnchainSimulateAndSendReplicaLagRetries(t *testing.T) {
	t.Run("simulate_recovers_from_32016", func(t *testing.T) {
		chain, _, q, _ := fixture(t)
		rt := &replicaLagScriptedRT{base: chain, simulateFailures: 2}
		client, err := onchain.NewControlledClient(rt)
		if err != nil {
			t.Fatal(err)
		}
		q, err = client.Prepare(t.Context(), q)
		if err != nil {
			t.Fatalf("Prepare failed after -32016 recovery: %v", err)
		}
		sim, err := client.Simulate(t.Context(), q)
		if err != nil {
			t.Fatalf("Simulate failed: %v", err)
		}
		if sim.Units == 0 || rt.callsByMethod["simulateTransaction"] != 5 {
			t.Fatalf("expected 4 calls in Prepare (2 fail + preSim + finalSim) + 1 call in Simulate = 5, got calls=%d", rt.callsByMethod["simulateTransaction"])
		}
	})

	t.Run("send_retries_32016_and_never_retries_503_or_32002_or_32005", func(t *testing.T) {
		chain, _, q, key := fixture(t)
		rt := &replicaLagScriptedRT{base: chain}
		client, err := onchain.NewControlledClient(rt)
		if err != nil {
			t.Fatal(err)
		}
		q, err = client.Prepare(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		msg, err := onchain.Message(q)
		if err != nil {
			t.Fatal(err)
		}
		packet, err := onchain.Signed(q, ed25519.Sign(key, msg))
		if err != nil {
			t.Fatal(err)
		}

		// Two -32016 responses followed by success.
		rt.sendErrorCodes = []int{-32016, -32016}
		attempted, err := client.Send(t.Context(), q, packet)
		if !attempted || err != nil || rt.callsByMethod["sendTransaction"] != 3 {
			t.Fatalf("expected Send to recover after 3 attempts, got attempted=%v calls=%d err=%v", attempted, rt.callsByMethod["sendTransaction"], err)
		}

		// -32005 and -32002 and HTTP 503 MUST NOT retry on sendTransaction.
		for _, code := range []int{-32005, -32002} {
			rt.mu.Lock()
			rt.callsByMethod["sendTransaction"] = 0
			rt.sendErrorCodes = []int{code}
			rt.sendHTTPStatus = 0
			rt.mu.Unlock()
			_, err := client.Send(t.Context(), q, packet)
			if err == nil || rt.callsByMethod["sendTransaction"] != 1 {
				t.Fatalf("code %d must fail without retry, got calls=%d err=%v", code, rt.callsByMethod["sendTransaction"], err)
			}
		}

		rt.mu.Lock()
		rt.callsByMethod["sendTransaction"] = 0
		rt.sendErrorCodes = nil
		rt.sendHTTPStatus = http.StatusServiceUnavailable
		rt.mu.Unlock()
		_, err = client.Send(t.Context(), q, packet)
		if err == nil || rt.callsByMethod["sendTransaction"] != 1 {
			t.Fatalf("HTTP 503 must fail without retry, got calls=%d err=%v", rt.callsByMethod["sendTransaction"], err)
		}
	})
}
