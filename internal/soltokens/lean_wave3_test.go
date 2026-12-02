package soltokens

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestWave3OnchainMetadataPDAAndSPLDecimals(t *testing.T) {
	t.Parallel()

	// Canonical USDC mainnet mint -> deterministic Metaplex Metadata PDA.
	pda1, err := DeriveMetaplexMetadataPDA(onchain.USDC)
	if err != nil || len(pda1) < 32 {
		t.Fatalf("DeriveMetaplexMetadataPDA(USDC) failed: pda=%q err=%v", pda1, err)
	}
	pda2, err := DeriveMetaplexMetadataPDA(onchain.USDC)
	if err != nil || pda1 != pda2 {
		t.Fatalf("expected deterministic PDA, got %q vs %q (err=%v)", pda1, pda2, err)
	}
	if _, err := DeriveMetaplexMetadataPDA("not-valid-base58!!!"); err == nil {
		t.Fatal("expected error for invalid base58 mint")
	}

	// Standard 82-byte SPL mint account decoding.
	mintBuf := make([]byte, 82)
	mintBuf[44] = 6
	mintBuf[45] = 1 // initialized
	dec, err := DecodeSPLMintDecimals(mintBuf)
	if err != nil || dec != 6 {
		t.Fatalf("DecodeSPLMintDecimals = (%d, %v), want (6, nil)", dec, err)
	}
	// Uninitialized mint must be rejected.
	mintBuf[45] = 0
	if _, err := DecodeSPLMintDecimals(mintBuf); err == nil {
		t.Fatal("expected error for uninitialized SPL mint")
	}
	// Short buffer must be rejected.
	if _, err := DecodeSPLMintDecimals(make([]byte, 40)); err == nil {
		t.Fatal("expected error for truncated SPL mint buffer")
	}
}

func TestWave3IconURLRasterValidationAndDataURI(t *testing.T) {
	t.Parallel()

	urlCases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"ipfs://QmHash123", "https://ipfs.io/ipfs/QmHash123"},
		{"ipfs://ipfs/QmNested", "https://ipfs.io/ipfs/QmNested"},
		{"ipfs://", ""},
		{"ar://TxId999", "https://arweave.net/TxId999"},
		{"ar://", ""},
		{"https://cdn.example.com/logo.png", "https://cdn.example.com/logo.png"},
		{"http://insecure.example.com/logo.png", ""},
		{"javascript:alert(1)", ""},
		{"file:///etc/passwd", ""},
		{"https://user:pass@cdn.example.com/a.png", ""},
	}
	for _, tc := range urlCases {
		if got := NormalizeIconURL(tc.in); got != tc.want {
			t.Errorf("NormalizeIconURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Raster magic-byte checks (PNG, JPEG, WebP, GIF allowed; SVG/HTML/oversized rejected).
	png := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, bytes.Repeat([]byte{1}, 16)...)
	jpg := append([]byte{0xff, 0xd8, 0xff, 0xe0}, bytes.Repeat([]byte{2}, 16)...)
	webp := append(append([]byte("RIFF\x00\x00\x00\x00"), []byte("WEBP")...), bytes.Repeat([]byte{3}, 16)...)
	gif := append([]byte("GIF89a"), bytes.Repeat([]byte{4}, 16)...)
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	oversized := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, make([]byte, maxTokenIconBytes+1)...)

	if ct, ext, ok := DetectSafeRasterImage(png); !ok || ct != "image/png" || ext != ".png" {
		t.Fatalf("PNG detection failed: %v %q %q", ok, ct, ext)
	}
	if ct, ext, ok := DetectSafeRasterImage(jpg); !ok || ct != "image/jpeg" || ext != ".jpg" {
		t.Fatalf("JPEG detection failed: %v %q %q", ok, ct, ext)
	}
	if ct, ext, ok := DetectSafeRasterImage(webp); !ok || ct != "image/webp" || ext != ".webp" {
		t.Fatalf("WebP detection failed: %v %q %q", ok, ct, ext)
	}
	if ct, ext, ok := DetectSafeRasterImage(gif); !ok || ct != "image/gif" || ext != ".gif" {
		t.Fatalf("GIF detection failed: %v %q %q", ok, ct, ext)
	}
	if _, _, ok := DetectSafeRasterImage(svg); ok {
		t.Fatal("expected remote SVG to be rejected by DetectSafeRasterImage")
	}
	if _, _, ok := DetectSafeRasterImage(oversized); ok {
		t.Fatal("expected oversized raster image (>256 KiB) to be rejected")
	}
	if _, _, ok := DetectSafeRasterImage([]byte("short")); ok {
		t.Fatal("expected <12 byte buffer to be rejected")
	}

	// IconDataURI encoding check.
	uri := IconDataURI([]byte("hello"), "image/png")
	wantURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("hello"))
	if uri != wantURI {
		t.Fatalf("IconDataURI = %q, want %q", uri, wantURI)
	}

	// GenerateMonogramSVG strips XSS characters cleanly and falls back to mint/TK.
	mono := string(GenerateMonogramSVG("9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin", `<img onerror=alert(1)>`))
	if strings.Contains(mono, "<img") || strings.Contains(mono, "onerror") {
		t.Fatalf("monogram SVG must sanitize non-alphanumeric symbol input: %s", mono)
	}
	fallback := string(GenerateMonogramSVG("!!!", "!!!"))
	if !strings.Contains(fallback, ">TK<") {
		t.Fatalf("expected TK fallback monogram, got %s", fallback)
	}
}

func TestWave3EnrichHistoryAndSearchEdgeCases(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	eng, err := NewEngine(Config{
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	// Empty history returns cleanly without panicking.
	if out := eng.EnrichHistory(ctx, nil, nil); len(out) != 0 {
		t.Fatalf("expected empty slice for nil history, got %d", len(out))
	}

	// Known built-in mint (USDC) + unknown custom mint receive CSP-safe proxy logo paths.
	unknownMint := "4k3Dyjzvzp8eMZWUXbBCjEvwSkkk59S5iCNLY3QrkX6R"
	txs := []custody.OnchainTxRecord{
		{
			Signature: "sig-1",
			TokenDeltas: []custody.OnchainTokenDelta{
				{Mint: onchain.USDC, DeltaHuman: "+25.0", Decimals: 6},
				{Mint: unknownMint, DeltaHuman: "-1.0", Decimals: 6},
			},
		},
		{
			Signature: "sig-sol-only",
		},
	}
	enriched := eng.EnrichHistory(ctx, txs, nil)
	if len(enriched) != 2 {
		t.Fatalf("expected 2 txs, got %d", len(enriched))
	}
	if enriched[0].TokenDeltas[0].Symbol != "USDC" {
		t.Fatalf("expected built-in USDC symbol, got %q", enriched[0].TokenDeltas[0].Symbol)
	}
	if !strings.HasPrefix(enriched[0].TokenDeltas[0].LogoURI, "/api/v1/solana/token-icon?mint=") {
		t.Fatalf("expected CSP-safe proxy logo URI for USDC, got %q", enriched[0].TokenDeltas[0].LogoURI)
	}
	if !strings.HasPrefix(enriched[0].TokenDeltas[1].LogoURI, "/api/v1/solana/token-icon?mint=") {
		t.Fatalf("expected CSP-safe proxy logo URI for unknown mint, got %q", enriched[0].TokenDeltas[1].LogoURI)
	}

	// Empty search returns default curated tokens bounded by limit.
	defaultHits := eng.Search(ctx, "   ", 3)
	if len(defaultHits) == 0 || len(defaultHits) > 3 {
		t.Fatalf("expected 1..3 default search hits, got %d", len(defaultHits))
	}
}
