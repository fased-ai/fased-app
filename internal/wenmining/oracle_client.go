package wenmining

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
)

var DefaultOracleEndpoints = [3]string{
	"https://oracle0.wen.network",
	"https://oracle1.wen.network",
	"https://oracle2.wen.network",
}

const (
	oracleInfoCacheTTL    = 15 * time.Second
	oracleReportCacheCap  = 512
	oracleHTTPTimeout     = 3 * time.Second
	oracleQuorumGraceWait = 1200 * time.Millisecond
	oracleMaxClockBoundUs = uint64(250_000)
)

// OracleNodeInfo summarizes health and latency for one standalone WEN oracle node.
type OracleNodeInfo struct {
	Endpoint         string `json:"endpoint"`
	Schema           string `json:"schema,omitempty"`
	RecorderIndex    uint8  `json:"recorderIndex"`
	RecorderPubkey   string `json:"recorderPubkey,omitempty"`
	ExpectedPubkey   string `json:"expectedPubkey,omitempty"`
	PubkeyVerified   bool   `json:"pubkeyVerified,omitempty"`
	ClockSynced      *bool  `json:"clockSynced,omitempty"`
	ClockBoundUs     uint64 `json:"clockBoundUs,omitempty"`
	LatestWindowSlot string `json:"latestWindowSlot,omitempty"`
	LatestPhase      uint8  `json:"latestPhase,omitempty"`
	Healthy          bool   `json:"healthy"`
	LatencyMs        int64  `json:"latencyMs,omitempty"`
	Error            string `json:"error,omitempty"`
}

// OracleClusterStatus bundles health across the 3-node oracle cluster.
type OracleClusterStatus struct {
	Cluster    string           `json:"cluster"`
	QuorumMet  bool             `json:"quorumMet"`
	Online     int              `json:"online"`
	Total      int              `json:"total"`
	Endpoints  []string         `json:"endpoints"`
	Nodes      []OracleNodeInfo `json:"nodes"`
	ObservedAt int64            `json:"observedAt"`
}

type cachedOracleInfo struct {
	status    OracleClusterStatus
	fetchedAt time.Time
}

// OracleClient fetches and cryptographically verifies WEN price-window reports
// from the standalone oracle0..2 nodes with SSRF checks, bounded caches, and
// early-quorum cancellation.
type OracleClient struct {
	httpClient      *http.Client
	allowCustomHTTP bool
	now             func() time.Time

	mu          sync.Mutex
	infoCache   map[string]cachedOracleInfo
	reportCache map[string]onchain.WENMiningVerifiedOracleReport
	reportOrder []string
}

// NewOracleClient constructs a bounded caching WEN Oracle HTTP verifier client.
func NewOracleClient(hc *http.Client, allowCustomHTTP bool, now func() time.Time) *OracleClient {
	if hc == nil {
		hc = netguard.NewSafeClient(oracleHTTPTimeout, netguard.Options{})
	}
	if now == nil {
		now = time.Now
	}
	return &OracleClient{
		httpClient:      hc,
		allowCustomHTTP: allowCustomHTTP,
		now:             now,
		infoCache:       make(map[string]cachedOracleInfo),
		reportCache:     make(map[string]onchain.WENMiningVerifiedOracleReport),
	}
}

func (c *OracleClient) normalizeEndpoints(endpoints []string) []string {
	raw := endpoints
	if len(raw) != 3 {
		raw = DefaultOracleEndpoints[:]
	}
	out := make([]string, 3)
	for i := 0; i < 3; i++ {
		ep := strings.TrimRight(strings.TrimSpace(raw[i]), "/")
		if ep == "" {
			ep = DefaultOracleEndpoints[i]
		}
		if !c.allowCustomHTTP {
			if _, err := netguard.ValidatePublicHTTPURL(ep, false); err != nil {
				ep = DefaultOracleEndpoints[i]
			}
		}
		out[i] = ep
	}
	return out
}

// CachedStatus returns the most recently cached OracleClusterStatus without performing I/O.
func (c *OracleClient) CachedStatus(cluster string) *OracleClusterStatus {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if ent, ok := c.infoCache[normalizeCluster(cluster)]; ok {
		cp := ent.status
		cp.Endpoints = append([]string(nil), ent.status.Endpoints...)
		cp.Nodes = append([]OracleNodeInfo(nil), ent.status.Nodes...)
		return &cp
	}
	return nil
}

// FetchInfo queries /v1/oracle/info across the 3 oracle nodes with a 15s cache.
// Optional expectedPubkeys (3 entries) enforce RecorderPubkey matching per recorder index.
func (c *OracleClient) FetchInfo(ctx context.Context, cluster string, endpoints []string, expectedPubkeys ...string) OracleClusterStatus {
	cl := normalizeCluster(cluster)
	eps := c.normalizeEndpoints(endpoints)
	var exp [3]string
	for i := 0; i < 3 && i < len(expectedPubkeys); i++ {
		exp[i] = strings.TrimSpace(expectedPubkeys[i])
	}
	nowT := c.now().UTC()

	c.mu.Lock()
	if ent, ok := c.infoCache[cl]; ok && nowT.Sub(ent.fetchedAt) < oracleInfoCacheTTL {
		if len(ent.status.Endpoints) == 3 && ent.status.Endpoints[0] == eps[0] && ent.status.Endpoints[1] == eps[1] && ent.status.Endpoints[2] == eps[2] {
			pubkeyCacheMatch := true
			if len(ent.status.Nodes) == 3 {
				for i := 0; i < 3; i++ {
					if ent.status.Nodes[i].ExpectedPubkey != exp[i] {
						pubkeyCacheMatch = false
						break
					}
				}
			}
			if pubkeyCacheMatch {
				cp := ent.status
				cp.Endpoints = append([]string(nil), ent.status.Endpoints...)
				cp.Nodes = append([]OracleNodeInfo(nil), ent.status.Nodes...)
				c.mu.Unlock()
				return cp
			}
		}
	}
	c.mu.Unlock()

	nodes := make([]OracleNodeInfo, 3)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(idx int, ep, expectedPK string) {
			defer wg.Done()
			nodes[idx] = c.fetchNodeInfo(ctx, uint8(idx), ep, expectedPK)
		}(i, eps[i], exp[i])
	}
	wg.Wait()

	online := 0
	for _, n := range nodes {
		if n.Healthy {
			online++
		}
	}
	st := OracleClusterStatus{
		Cluster:    cl,
		QuorumMet:  online >= 2,
		Online:     online,
		Total:      3,
		Endpoints:  eps,
		Nodes:      nodes,
		ObservedAt: nowT.Unix(),
	}
	c.mu.Lock()
	c.infoCache[cl] = cachedOracleInfo{status: st, fetchedAt: nowT}
	c.mu.Unlock()
	return st
}

func (c *OracleClient) fetchNodeInfo(ctx context.Context, idx uint8, ep, expectedPubkey string) OracleNodeInfo {
	info := OracleNodeInfo{Endpoint: ep, RecorderIndex: idx, ExpectedPubkey: expectedPubkey}
	reqCtx, cancel := context.WithTimeout(ctx, oracleHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, ep+"/v1/oracle/info", nil)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	start := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	info.LatencyMs = time.Since(start).Milliseconds()
	body, rErr := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	_ = resp.Body.Close()
	if rErr != nil {
		info.Error = rErr.Error()
		return info
	}
	if resp.StatusCode != http.StatusOK {
		info.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return info
	}
	var raw struct {
		Schema           string          `json:"schema"`
		RecorderIndex    *uint8          `json:"recorderIndex"`
		RecorderPubkey   string          `json:"recorderPubkey"`
		ClockSynced      *bool           `json:"clockSynced"`
		ClockBoundUs     uint64          `json:"clockBoundUs"`
		LatestWindowSlot json.RawMessage `json:"latestWindowSlot"`
		LatestSlot       json.RawMessage `json:"latestSlot"`
		LatestPhase      uint8           `json:"latestPhase"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		info.Error = err.Error()
		return info
	}
	if raw.Schema != "" && raw.Schema != "wen-oracle-info/1" {
		info.Error = fmt.Sprintf("unexpected schema %q", raw.Schema)
		return info
	}
	info.Schema = raw.Schema
	if raw.RecorderIndex != nil {
		info.RecorderIndex = *raw.RecorderIndex
		if *raw.RecorderIndex != idx {
			info.Error = fmt.Sprintf("recorder index mismatch: got %d want %d", *raw.RecorderIndex, idx)
			return info
		}
	}
	info.RecorderPubkey = strings.TrimSpace(raw.RecorderPubkey)
	info.ClockSynced = raw.ClockSynced
	info.ClockBoundUs = raw.ClockBoundUs
	info.LatestPhase = raw.LatestPhase
	info.LatestWindowSlot = parseFlexibleSlotString(raw.LatestWindowSlot)
	if info.LatestWindowSlot == "" {
		info.LatestWindowSlot = parseFlexibleSlotString(raw.LatestSlot)
	}
	if raw.ClockSynced != nil && !*raw.ClockSynced {
		info.Error = "oracle clock unsynced"
		return info
	}
	if raw.ClockBoundUs > oracleMaxClockBoundUs {
		info.Error = fmt.Sprintf("oracle clock bound too wide (%dus)", raw.ClockBoundUs)
		return info
	}
	if info.RecorderPubkey != "" {
		if kRaw, kErr := onchain.Key(info.RecorderPubkey); kErr != nil || len(kRaw) != 32 {
			info.Error = "invalid recorder pubkey"
			return info
		}
	}
	if expectedPubkey != "" {
		if info.RecorderPubkey != expectedPubkey {
			info.Error = "recorder pubkey mismatch"
			return info
		}
		info.PubkeyVerified = true
	}
	info.Healthy = true
	return info
}

func parseFlexibleSlotString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var n uint64
	if json.Unmarshal(raw, &n) == nil && n > 0 {
		return fmt.Sprintf("%d", n)
	}
	return ""
}

// FetchLatestReports queries GET /v1/oracle/latest across the 3 nodes and verifies responses against Runtime recorders.
func (c *OracleClient) FetchLatestReports(
	ctx context.Context,
	programID, ledgerID string,
	rtRecorders [3][32]byte,
	endpoints []string,
) ([]onchain.WENMiningVerifiedOracleReport, error) {
	progRaw, err := onchain.Key(programID)
	if err != nil {
		return nil, err
	}
	ledgerRaw, err := onchain.Key(ledgerID)
	if err != nil {
		return nil, err
	}
	var progK, ledgerK [32]byte
	copy(progK[:], progRaw)
	copy(ledgerK[:], ledgerRaw)

	eps := c.normalizeEndpoints(endpoints)
	type resItem struct {
		rep onchain.WENMiningVerifiedOracleReport
		err error
	}
	res := make([]resItem, 3)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(idx int, ep string) {
			defer wg.Done()
			reqCtx, cancel := context.WithTimeout(ctx, oracleHTTPTimeout)
			defer cancel()
			payload, fErr := c.fetchReportPayload(reqCtx, ep+"/v1/oracle/latest", true)
			if fErr != nil {
				res[idx].err = fErr
				return
			}
			v, vErr := onchain.VerifyWENMiningWindowReport(progK, ledgerK, rtRecorders, payload)
			if vErr != nil {
				res[idx].err = vErr
				return
			}
			res[idx].rep = v
		}(i, eps[i])
	}
	wg.Wait()

	out := make([]onchain.WENMiningVerifiedOracleReport, 0, 3)
	var firstErr error
	for _, r := range res {
		if r.err == nil {
			out = append(out, r.rep)
		} else if firstErr == nil {
			firstErr = r.err
		}
	}
	if len(out) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

// FetchVerifiedQuorumReports collects and cryptographically verifies price window reports for (slot, phase),
// returning the maximal agreeing clique (>= 1, targeting >= 2 quorum) with bounded caching and early-quorum grace.
func (c *OracleClient) FetchVerifiedQuorumReports(
	ctx context.Context,
	programID, ledgerID string,
	slot uint64,
	phase uint8,
	rtRecorders [3][32]byte,
	endpoints []string,
	existing *onchain.WENMiningWindowVotes,
) ([]onchain.WENMiningVerifiedOracleReport, error) {
	if c == nil {
		return nil, errors.New("oracle client unavailable")
	}
	if existing != nil && existing.FinalizedPrice != nil {
		return nil, nil
	}
	progRaw, err := onchain.Key(programID)
	if err != nil {
		return nil, err
	}
	ledgerRaw, err := onchain.Key(ledgerID)
	if err != nil {
		return nil, err
	}
	var progK, ledgerK [32]byte
	copy(progK[:], progRaw)
	copy(ledgerK[:], ledgerRaw)

	eps := c.normalizeEndpoints(endpoints)
	collected := make([]onchain.WENMiningVerifiedOracleReport, 0, 3)
	missing := make([]int, 0, 3)

	c.mu.Lock()
	for idx := 0; idx < 3; idx++ {
		if existing != nil && (existing.VotedMask&(1<<idx)) != 0 {
			continue
		}
		key := reportCacheKey(programID, ledgerID, slot, phase, uint8(idx))
		if cached, ok := c.reportCache[key]; ok {
			collected = append(collected, cached)
		} else {
			missing = append(missing, idx)
		}
	}
	c.mu.Unlock()

	if len(missing) == 0 {
		return onchain.SelectMaximalOracleClique(collected, existing), nil
	}

	fanCtx, cancelFan := context.WithTimeout(ctx, oracleHTTPTimeout)
	defer cancelFan()

	type fetchResult struct {
		idx int
		rep onchain.WENMiningVerifiedOracleReport
		err error
	}
	ch := make(chan fetchResult, len(missing))
	for _, idx := range missing {
		go func(recIdx int, ep string) {
			urlStr := fmt.Sprintf("%s/v1/oracle/report/%d/%d", ep, slot, phase)
			payload, fErr := c.fetchReportPayload(fanCtx, urlStr, false)
			if fErr != nil {
				ch <- fetchResult{idx: recIdx, err: fErr}
				return
			}
			v, vErr := onchain.VerifyWENMiningWindowReport(progK, ledgerK, rtRecorders, payload)
			if vErr != nil {
				ch <- fetchResult{idx: recIdx, err: vErr}
				return
			}
			if v.Report.Slot != slot || v.Report.Phase != phase {
				ch <- fetchResult{idx: recIdx, err: errors.New("oracle report slot/phase mismatch")}
				return
			}
			ch <- fetchResult{idx: recIdx, rep: v}
		}(idx, eps[idx])
	}

	var graceTimer *time.Timer
	var graceC <-chan time.Time
	remaining := len(missing)
	var lastErr error

	for remaining > 0 {
		select {
		case res := <-ch:
			remaining--
			if res.err != nil {
				lastErr = res.err
				continue
			}
			c.putCachedReport(programID, ledgerID, res.rep)
			collected = append(collected, res.rep)
			if remaining > 0 && graceTimer == nil {
				clique := onchain.SelectMaximalOracleClique(collected, existing)
				if len(clique) >= 2 && existingVoteCount(existing)+len(clique) >= 2 {
					graceTimer = time.NewTimer(oracleQuorumGraceWait)
					graceC = graceTimer.C
				}
			}
		case <-graceC:
			cancelFan()
			remaining = 0
		case <-fanCtx.Done():
			remaining = 0
		}
	}
	if graceTimer != nil {
		graceTimer.Stop()
	}

	clique := onchain.SelectMaximalOracleClique(collected, existing)
	if len(clique) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return clique, nil
}

func existingVoteCount(existing *onchain.WENMiningWindowVotes) int {
	if existing == nil {
		return 0
	}
	n := 0
	for i := 0; i < 3; i++ {
		if existing.VotedMask&(1<<i) != 0 {
			n++
		}
	}
	return n
}

func reportCacheKey(programID, ledgerID string, slot uint64, phase, recorder uint8) string {
	return fmt.Sprintf("%s:%s:%d:%d:%d", programID, ledgerID, slot, phase, recorder)
}

func (c *OracleClient) putCachedReport(programID, ledgerID string, rep onchain.WENMiningVerifiedOracleReport) {
	key := reportCacheKey(programID, ledgerID, rep.Report.Slot, rep.Report.Phase, rep.Report.Recorder)
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.reportCache[key]; exists {
		c.reportCache[key] = rep
		return
	}
	c.reportCache[key] = rep
	c.reportOrder = append(c.reportOrder, key)
	if len(c.reportOrder) > oracleReportCacheCap {
		evict := c.reportOrder[0]
		c.reportOrder = c.reportOrder[1:]
		delete(c.reportCache, evict)
	}
}

var (
	errReportMissing = errors.New("oracle HTTP 404")
	errReportInvalid = errors.New("invalid oracle report")
)

func (c *OracleClient) fetchReportPayload(ctx context.Context, rawURL string, acceptLatestWrapper bool) (onchain.WENMiningOracleReportPayload, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return onchain.WENMiningOracleReportPayload{}, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return onchain.WENMiningOracleReportPayload{}, err
	}
	const maxReportSize = 64 * 1024
	body, rErr := io.ReadAll(io.LimitReader(resp.Body, maxReportSize+1))
	_ = resp.Body.Close()
	if rErr != nil {
		return onchain.WENMiningOracleReportPayload{}, rErr
	}
	if resp.StatusCode == http.StatusNotFound {
		return onchain.WENMiningOracleReportPayload{}, errReportMissing
	}
	if resp.StatusCode != http.StatusOK {
		return onchain.WENMiningOracleReportPayload{}, fmt.Errorf("oracle HTTP %d", resp.StatusCode)
	}
	if len(body) > maxReportSize {
		return onchain.WENMiningOracleReportPayload{}, errReportInvalid
	}
	if acceptLatestWrapper {
		var wrap struct {
			Schema       string                                 `json:"schema"`
			LatestWindow *onchain.WENMiningOracleReportPayload  `json:"latestWindow,omitempty"`
			Report       *onchain.WENMiningOracleReportPayload  `json:"reportPayload,omitempty"`
			Reports      []onchain.WENMiningOracleReportPayload `json:"reports,omitempty"`
		}
		if json.Unmarshal(body, &wrap) == nil {
			if wrap.Schema != "" && wrap.Schema != "wen-oracle-latest/1" && wrap.Schema != "wen-lean-recorder-report/1" {
				return onchain.WENMiningOracleReportPayload{}, fmt.Errorf("unexpected oracle latest schema %q", wrap.Schema)
			}
			if wrap.LatestWindow != nil {
				return validateReportPayloadSchema(*wrap.LatestWindow)
			}
			if wrap.Report != nil {
				return validateReportPayloadSchema(*wrap.Report)
			}
			if len(wrap.Reports) > 0 {
				best := pickLatestOracleReportPayload(wrap.Reports)
				return validateReportPayloadSchema(best)
			}
		}
	}
	var payload onchain.WENMiningOracleReportPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return onchain.WENMiningOracleReportPayload{}, fmt.Errorf("%w: %v", errReportInvalid, err)
	}
	return validateReportPayloadSchema(payload)
}

func pickLatestOracleReportPayload(reports []onchain.WENMiningOracleReportPayload) onchain.WENMiningOracleReportPayload {
	best := reports[0]
	bestSlot, _ := strconv.ParseUint(strings.TrimSpace(best.Report.Slot), 10, 64)
	bestPhase := best.Report.Phase
	for i := 1; i < len(reports); i++ {
		cand := reports[i]
		slot, err := strconv.ParseUint(strings.TrimSpace(cand.Report.Slot), 10, 64)
		if err != nil {
			continue
		}
		if slot > bestSlot || (slot == bestSlot && cand.Report.Phase > bestPhase) {
			best = cand
			bestSlot = slot
			bestPhase = cand.Report.Phase
		}
	}
	return best
}

func validateReportPayloadSchema(p onchain.WENMiningOracleReportPayload) (onchain.WENMiningOracleReportPayload, error) {
	if p.Schema != "" && p.Schema != "wen-lean-recorder-report/1" {
		return onchain.WENMiningOracleReportPayload{}, fmt.Errorf("%w: unexpected report schema %q", errReportInvalid, p.Schema)
	}
	return p, nil
}

// VerifiedOracleReportToPayload serializes a verified oracle report back to its canonical JSON wire payload
// for Custody PrepareReview validation.
func VerifiedOracleReportToPayload(v onchain.WENMiningVerifiedOracleReport) onchain.WENMiningOracleReportPayload {
	pStrs := make([]string, 7)
	for i, p := range v.Report.PricesP2 {
		pStrs[i] = strconv.FormatUint(p, 10)
	}
	return onchain.WENMiningOracleReportPayload{
		Schema:         "wen-lean-recorder-report/1",
		RecorderIndex:  v.Report.Recorder,
		RecorderPubkey: onchain.Base58(v.RecorderPubkey[:]),
		Report: onchain.WENMiningOracleReportInner{
			Slot:            strconv.FormatUint(v.Report.Slot, 10),
			Phase:           v.Report.Phase,
			Recorder:        v.Report.Recorder,
			PricesP2:        pStrs,
			ValidMask:       v.Report.ValidMask,
			WindowDigest:    hex.EncodeToString(v.Report.WindowDigest[:]),
			MaxClockBoundUs: v.Report.MaxClockBoundUs,
		},
		SignatureHex: hex.EncodeToString(v.Signature[:]),
	}
}

// OracleWindowProof describes a recorder signature, not a vote accepted on chain.
type OracleWindowProof struct {
	Phase    uint8  `json:"phase"`
	Recorder uint8  `json:"recorder"`
	Status   string `json:"status"`
	MedianP2 uint64 `json:"medianP2,omitempty,string"`
}

// Historical lookups never add to or rely on the keeper's live quorum cache.
func (c *OracleClient) inspectWindows(ctx context.Context, program, ledger [32]byte, keys [3][32]byte, endpoints []string, slot uint64) [6]OracleWindowProof {
	var rows [6]OracleWindowProof
	eps := c.normalizeEndpoints(endpoints)
	var wg sync.WaitGroup
	for i := range rows {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			idx, phase := uint8(i%3), uint8(i/3)
			row := &rows[i]
			*row = OracleWindowProof{Recorder: idx, Phase: phase, Status: "unavailable"}
			payload, err := c.fetchReportPayload(ctx, fmt.Sprintf("%s/v1/oracle/report/%d/%d", eps[idx], slot, phase), false)
			if err != nil {
				switch {
				case errors.Is(err, errReportMissing):
					row.Status = "missing"
				case errors.Is(err, errReportInvalid):
					row.Status = "invalid"
				}
				return
			}
			row.Status = "invalid"
			if payload.RecorderIndex != idx || payload.Report.Recorder != idx || payload.Report.Phase != phase || payload.Report.Slot != strconv.FormatUint(slot, 10) {
				return
			}
			v, err := onchain.VerifyWENMiningWindowReport(program, ledger, keys, payload)
			if err == nil && v.Report.Slot == slot && v.Report.Phase == phase && v.Report.Recorder == idx {
				row.Status = "valid"
				row.MedianP2 = v.MedianP2
			}
		}(i)
	}
	wg.Wait()
	return rows
}

func (e *Engine) OracleHistory(ctx context.Context, cluster string, slot uint64) ([6]OracleWindowProof, error) {
	var empty [6]OracleWindowProof
	unavailable := errors.New("verified mining deployment and recorder keys required")
	if (cluster != "devnet" && cluster != "mainnet-beta") || e.oracle == nil || e.fixture {
		return empty, unavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	b := e.resolveClusterBinding(ctx, cluster)
	if !b.Enabled {
		return empty, unavailable
	}
	snap := e.readGlobalOnlySnapshot(ctx, cluster)
	if snap.Runtime == nil || !snap.ProgramLive || snap.ProgramID != b.ProgramID || snap.LedgerID != b.LedgerID || slot == 0 || slot > latestClosedRound(snap.RoundSlot) {
		return empty, unavailable
	}
	var keys [3][32]byte
	var program, ledger [32]byte
	for i, s := range []string{b.ProgramID, b.LedgerID, snap.Runtime.Recorders[0], snap.Runtime.Recorders[1], snap.Runtime.Recorders[2]} {
		raw, err := onchain.Key(s)
		if err != nil || len(raw) != 32 || [32]byte(raw) == ([32]byte{}) {
			return empty, unavailable
		}
		switch i {
		case 0:
			program = [32]byte(raw)
		case 1:
			ledger = [32]byte(raw)
		default:
			keys[i-2] = [32]byte(raw)
		}
	}
	if keys[0] == keys[1] || keys[0] == keys[2] || keys[1] == keys[2] {
		return empty, unavailable
	}
	return e.oracle.inspectWindows(ctx, program, ledger, keys, e.resolveOracleEndpoints(b), slot), nil
}
