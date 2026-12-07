package soltokens

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const maxTokenIconBytes = 1024 * 1024

var monogramPalette = []string{
	"#E5476A",
	"#3B82F6",
	"#10B981",
	"#F59E0B",
	"#8B5CF6",
	"#06B6D4",
	"#EC4899",
	"#6366F1",
}

// NormalizeIconURL rewrites ipfs:// and ar:// gateways to HTTPS and rejects non-HTTPS schemes.
func NormalizeIconURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return ""
	}
	if strings.HasPrefix(u, "ipfs://") {
		cid := strings.TrimPrefix(u, "ipfs://")
		cid = strings.TrimPrefix(cid, "ipfs/")
		if cid == "" {
			return ""
		}
		return "https://ipfs.io/ipfs/" + cid
	}
	if strings.HasPrefix(u, "ar://") {
		id := strings.TrimPrefix(u, "ar://")
		if id == "" {
			return ""
		}
		return "https://arweave.net/" + id
	}
	parsed, err := url.Parse(u)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Hostname() == "" || parsed.User != nil {
		return ""
	}
	return parsed.String()
}

// DetectSafeRasterImage validates magic bytes for raster formats ONLY (PNG, JPEG, WebP, GIF).
// Untrusted remote SVGs are intentionally rejected to eliminate XSS risks.
func DetectSafeRasterImage(data []byte) (contentType string, ext string, ok bool) {
	if len(data) < 12 || len(data) > maxTokenIconBytes {
		return "", "", false
	}
	switch {
	case bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png", ".png", true
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "image/jpeg", ".jpg", true
	case bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp", ".webp", true
	case bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")):
		return "image/gif", ".gif", true
	default:
		return "", "", false
	}
}

func sanitizeMonogramText(symbol, mint string) string {
	src := strings.ToUpper(strings.TrimSpace(symbol))
	var b strings.Builder
	for _, r := range src {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			if b.Len() >= 3 {
				break
			}
		}
	}
	if b.Len() == 0 {
		for _, r := range strings.ToUpper(strings.TrimSpace(mint)) {
			if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
				b.WriteRune(r)
				if b.Len() >= 2 {
					break
				}
			}
		}
	}
	if b.Len() == 0 {
		return "TK"
	}
	return b.String()
}

// GenerateMonogramSVG builds an XSS-safe deterministic SVG token badge from strictly alphanumeric initials.
func GenerateMonogramSVG(mint, symbol string) []byte {
	label := sanitizeMonogramText(symbol, mint)
	sum := sha256.Sum256([]byte(mint + ":" + label))
	bg := monogramPalette[int(sum[0])%len(monogramPalette)]
	fontSize := 13
	if len(label) >= 3 {
		fontSize = 11
	}
	svg := fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32" width="32" height="32" role="img" aria-label="%s"><rect width="32" height="32" rx="16" fill="%s"/><text x="16" y="17" fill="#FFFFFF" font-family="ui-sans-serif,system-ui,-apple-system,sans-serif" font-size="%d" font-weight="700" text-anchor="middle" dominant-baseline="middle">%s</text></svg>`,
		label, bg, fontSize, label,
	)
	return []byte(svg)
}

// IconDataURI encodes icon bytes into a CSP-safe data URI (for bearer-authenticated desktop views).
func IconDataURI(data []byte, contentType string) string {
	return "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString(data)
}

func (e *Engine) iconCachePrefix(mint string) string {
	sum := sha256.Sum256([]byte(mint))
	return filepath.Join(e.iconDir, hex.EncodeToString(sum[:16]))
}

func (e *Engine) readCachedIcon(mint string) ([]byte, string, bool) {
	if e.iconDir == "" {
		return nil, "", false
	}
	prefix := e.iconCachePrefix(mint)
	for _, entry := range []struct {
		ext string
		ct  string
	}{
		{".png", "image/png"},
		{".jpg", "image/jpeg"},
		{".webp", "image/webp"},
		{".gif", "image/gif"},
	} {
		data, err := os.ReadFile(prefix + entry.ext)
		if err == nil && len(data) > 0 && len(data) <= maxTokenIconBytes {
			if ct, _, ok := DetectSafeRasterImage(data); ok {
				return data, ct, true
			}
		}
	}
	return nil, "", false
}

func (e *Engine) writeCachedIcon(mint, ext string, data []byte) {
	if e.iconDir == "" || ext == "" || len(data) == 0 || len(data) > maxTokenIconBytes {
		return
	}
	if err := os.MkdirAll(e.iconDir, 0o700); err != nil {
		return
	}
	dst := e.iconCachePrefix(mint) + ext
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, dst)
}

// GetTokenIcon returns a CSP-safe cached raster logo for mint or a clean deterministic SVG monogram fallback.
func (e *Engine) GetTokenIcon(ctx context.Context, mint string) ([]byte, string, error) {
	cleanMint := strings.TrimSpace(mint)
	if cleanMint == "" {
		return nil, "", errors.New("mint required")
	}
	if data, ct, ok := e.readCachedIcon(cleanMint); ok {
		return data, ct, nil
	}
	e.iconMu.Lock()
	if e.iconInflight == nil {
		e.iconInflight = make(map[string]*iconCall)
	}
	if call, active := e.iconInflight[cleanMint]; active {
		e.iconMu.Unlock()
		select {
		case <-call.done:
			return call.data, call.ct, call.err
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
	}
	call := &iconCall{done: make(chan struct{})}
	e.iconInflight[cleanMint] = call
	e.iconMu.Unlock()

	call.data, call.ct, call.err = e.resolveAndCacheIcon(ctx, cleanMint)
	close(call.done)

	e.iconMu.Lock()
	delete(e.iconInflight, cleanMint)
	e.iconMu.Unlock()
	return call.data, call.ct, call.err
}

func (e *Engine) resolveAndCacheIcon(ctx context.Context, cleanMint string) ([]byte, string, error) {
	var symbol, remoteURL string
	if meta, ok := e.getMetaFast(ctx, cleanMint); ok {
		symbol = meta.Symbol
		remoteURL = meta.RemoteLogoURI
	} else if !e.cfg.FixtureMode {
		found := e.LookupMints(ctx, []string{cleanMint}, nil)
		if m, exists := found[cleanMint]; exists {
			symbol = m.Symbol
			remoteURL = m.RemoteLogoURI
		}
	}
	if safeURL := NormalizeIconURL(remoteURL); safeURL != "" && !e.cfg.FixtureMode {
		if data, ct, ext, ok := e.fetchSafeRasterIcon(ctx, safeURL); ok {
			e.writeCachedIcon(cleanMint, ext, data)
			return data, ct, nil
		}
	}
	if !e.cfg.FixtureMode {
		if jupURL := e.lookupJupiterIconURL(ctx, cleanMint); jupURL != "" && jupURL != NormalizeIconURL(remoteURL) {
			if data, ct, ext, ok := e.fetchSafeRasterIcon(ctx, jupURL); ok {
				e.writeCachedIcon(cleanMint, ext, data)
				return data, ct, nil
			}
		}
		if dsURL := e.lookupDexScreenerIconURL(ctx, cleanMint); dsURL != "" && dsURL != NormalizeIconURL(remoteURL) {
			if data, ct, ext, ok := e.fetchSafeRasterIcon(ctx, dsURL); ok {
				e.writeCachedIcon(cleanMint, ext, data)
				return data, ct, nil
			}
		}
	}
	return GenerateMonogramSVG(cleanMint, symbol), "image/svg+xml; charset=utf-8", nil
}

func (e *Engine) fetchSafeRasterIcon(ctx context.Context, targetURL string) ([]byte, string, string, bool) {
	candidates := []string{targetURL}
	if strings.HasPrefix(targetURL, "https://ipfs.io/ipfs/") {
		candidates = append(candidates, "https://gateway.pinata.cloud/ipfs/"+strings.TrimPrefix(targetURL, "https://ipfs.io/ipfs/"))
	}
	for _, candidate := range candidates {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, candidate, nil)
		if err != nil {
			continue
		}
		req.Header.Set("Accept", "image/png,image/webp,image/jpeg,image/gif;q=0.9,*/*;q=0.1")
		req.Header.Set("User-Agent", "FasedTokenIconProxy/1.0")
		resp, err := e.iconClient.Do(req)
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenIconBytes+1))
		_ = resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 || err != nil || len(data) > maxTokenIconBytes {
			continue
		}
		if ct, ext, ok := DetectSafeRasterImage(data); ok {
			return data, ct, ext, true
		}
	}
	return nil, "", "", false
}
