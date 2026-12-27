package wenmining

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
)

type manifestCandidate struct {
	source string
	record onchain.WENMiningVerifiedManifest
	err    error
}

func (e *Engine) readManifestMirror(ctx context.Context, cli *http.Client, url string) (onchain.WENMiningVerifiedManifest, error) {
	var empty onchain.WENMiningVerifiedManifest
	if len(e.manifestURLs) == 0 {
		if _, err := netguard.ValidatePublicHTTPURL(url, false); err != nil {
			return empty, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return empty, err
	}
	resp, err := cli.Do(req)
	if err != nil {
		return empty, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return empty, fmt.Errorf("manifest endpoint status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (128<<10)+1))
	if err != nil {
		return empty, err
	}
	if local, ok := e.custody.(*custody.Service); ok {
		return local.VerifyMiningManifestCandidate(raw)
	}
	return onchain.VerifyWENMiningManifest(raw, onchain.WENMiningManifestVerifyOptions{NowUnix: e.now().Unix()})
}

// The embedded, signed release is a floor even after expiry. Check it at
// issuance for identity only. Custody always rechecks current time before use.
func embeddedFloor(raw []byte) (onchain.WENMiningVerifiedManifest, error) {
	var seed struct{ Payload struct{ IssuedAt int64 } }
	if err := json.Unmarshal(raw, &seed); err != nil {
		return onchain.WENMiningVerifiedManifest{}, err
	}
	return onchain.VerifyWENMiningManifest(raw, onchain.WENMiningManifestVerifyOptions{NowUnix: seed.Payload.IssuedAt})
}

// Verify all candidates without writing, then pin only the newest compatible
// record. Preserve configured source priority for equivalent responses.
func (e *Engine) syncVerifiedMirrors(ctx context.Context, urls []string) (*onchain.WENMiningVerifiedManifest, string, error) {
	var best manifestCandidate
	if len(e.embeddedManifest) > 0 {
		seed, err := embeddedFloor(e.embeddedManifest)
		if err != nil {
			return nil, "", err
		}
		best = manifestCandidate{source: "embedded", record: seed}
	}
	deadline, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cli := e.manifestHTTPClient()
	results := make([]chan manifestCandidate, 0, len(urls))
	for _, addr := range urls {
		url := strings.TrimSpace(addr)
		if url == "" {
			continue
		}
		reply := make(chan manifestCandidate, 1)
		results = append(results, reply)
		go func() {
			vm, err := e.readManifestMirror(deadline, cli, url)
			reply <- manifestCandidate{url, vm, err}
		}()
	}
	lastErr := errors.New("no usable manifest mirror")
	seen := map[uint64]string{best.record.SequenceNum: best.record.PayloadSHA256}
	for _, reply := range results {
		item := <-reply
		if item.err != nil {
			lastErr = item.err
			continue
		}
		vm := item.record
		if hash, exists := seen[vm.SequenceNum]; exists && hash != vm.PayloadSHA256 {
			return nil, "", fmt.Errorf("conflicting signed manifest sequence %d", vm.SequenceNum)
		}
		seen[vm.SequenceNum] = vm.PayloadSHA256
		if !vm.Compatible {
			lastErr = errors.New(vm.CompatibilityError)
			continue
		}
		if vm.SequenceNum < best.record.SequenceNum {
			lastErr = errors.New("manifest older than verified floor")
			continue
		}
		if vm.SequenceNum > best.record.SequenceNum || best.source == "embedded" {
			best = item
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if best.source == "" {
		return nil, "", lastErr
	}
	if best.source == "embedded" {
		cur, err := e.custody.GetVerifiedMiningManifest(ctx)
		if err != nil {
			return nil, "", err
		}
		if cur != nil && cur.SequenceNum >= best.record.SequenceNum {
			return nil, "", lastErr
		}
	} else {
		lastErr = nil
	}
	pinned, err := e.custody.SetVerifiedMiningManifest(ctx, best.record.RawEnvelope)
	if err != nil {
		return nil, "", err
	}
	return &pinned, best.source, lastErr
}
