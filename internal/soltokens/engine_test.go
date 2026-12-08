package soltokens

import (
	"bytes"
	"encoding/binary"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func makeBorshStr(s string) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, uint32(len(s)))
	b.WriteString(s)
	return b.Bytes()
}

func TestDecodeMetaplexAndToken2022Metadata(t *testing.T) {
	t.Parallel()

	// 1. Build a synthetic Metaplex Token Metadata V1 account.
	var mp bytes.Buffer
	mp.WriteByte(4)            // MetadataV1 key
	mp.Write(make([]byte, 32)) // updateAuthority
	mp.Write(make([]byte, 32)) // mint
	mp.Write(makeBorshStr("WEN Satcoin\x00\x00"))
	mp.Write(makeBorshStr("WENSAT\x00"))
	mp.Write(makeBorshStr("https://wen.network/sat.json\x00"))
	name, sym, uri, ok := DecodeMetaplexMetadata(mp.Bytes())
	if !ok || name != "WEN Satcoin" || sym != "WENSAT" || uri != "https://wen.network/sat.json" {
		t.Fatalf("DecodeMetaplexMetadata mismatch: ok=%v name=%q sym=%q uri=%q", ok, name, sym, uri)
	}

	// 2. Build a synthetic Token-2022 Mint with TokenMetadata TLV extension (type 19).
	t22 := make([]byte, 166)
	t22[44] = 9 // decimals
	t22[45] = 1 // isInitialized
	t22[165] = token2022AccountTypeMint
	var extPayload bytes.Buffer
	extPayload.Write(make([]byte, 64)) // updateAuthority + mint
	extPayload.Write(makeBorshStr("Super Token 2022"))
	extPayload.Write(makeBorshStr("SUP22"))
	extPayload.Write(makeBorshStr("ipfs://QmTestHash"))
	var tlv bytes.Buffer
	_ = binary.Write(&tlv, binary.LittleEndian, uint16(token2022ExtTokenMetadata))
	_ = binary.Write(&tlv, binary.LittleEndian, uint16(extPayload.Len()))
	tlv.Write(extPayload.Bytes())
	t22 = append(t22, tlv.Bytes()...)

	n2, s2, u2, dec2, ok2 := DecodeToken2022Metadata(t22)
	if !ok2 || n2 != "Super Token 2022" || s2 != "SUP22" || u2 != "ipfs://QmTestHash" || dec2 != 9 {
		t.Fatalf("DecodeToken2022Metadata mismatch: ok=%v name=%q sym=%q uri=%q dec=%d", ok2, n2, s2, u2, dec2)
	}
}

func TestEngineSearchEnrichAndCSPSafeIconProxy(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	validPNG := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, bytes.Repeat([]byte{0x42}, 32)...)
	maliciousSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)

	fakeMint := "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin"
	svgMint := "7xKXtg2CW87d97TXJSDpbD5jBkheTqA83TZRuJosgAsU"

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := ""
		ct := "application/json"
		switch {
		case strings.Contains(r.URL.String(), "/tokens/v2/search"):
			q := r.URL.Query().Get("query")
			if strings.Contains(q, fakeMint) || strings.EqualFold(q, "FASED") {
				body = `[{"id":"` + fakeMint + `","name":"Fased Token","symbol":"FASED","icon":"https://cdn.example.com/fased.png","decimals":6,"tokenProgram":"TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb","isVerified":true,"organicScore":91.5,"organicScoreLabel":"high","usdPrice":2.5,"liquidity":1200000,"mcap":25000000,"stats24h":{"priceChange":4.25},"audit":{"isSus":false,"mintAuthorityDisabled":true,"freezeAuthorityDisabled":true}}]`
			} else if strings.Contains(q, svgMint) {
				body = `[{"id":"` + svgMint + `","name":"SVG Coin","symbol":"SVGC","icon":"https://cdn.example.com/bad.svg","decimals":9,"tokenProgram":"TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA","usdPrice":0.1}]`
			} else if strings.Contains(q, "EKpQGSJtjMFqKZ9KQanSqYXRcF8fBopzLHYxdM65zcjm") {
				body = `[{"id":"EKpQGSJtjMFqKZ9KQanSqYXRcF8fBopzLHYxdM65zcjm","name":"dogwifhat","symbol":"WIF","icon":"https://cdn.example.com/wif.png","decimals":6,"tokenProgram":"TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA","isVerified":true,"usdPrice":1.8}]`
			} else {
				body = `[]`
			}
		case strings.Contains(r.URL.String(), "/price/v3"):
			body = `{"` + onchain.SOL + `":{"usdPrice":160.0,"priceChange24h":3.5,"liquidity":500000000},"` + fakeMint + `":{"usdPrice":2.5,"priceChange24h":4.25,"liquidity":1200000}}`
		case strings.HasSuffix(r.URL.Path, "/fased.png"), strings.HasSuffix(r.URL.Path, "/wif.png"):
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"image/png"}}, Body: io.NopCloser(bytes.NewReader(validPNG))}, nil
		case strings.HasSuffix(r.URL.Path, "/bad.svg"):
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"image/svg+xml"}}, Body: io.NopCloser(bytes.NewReader(maliciousSVG))}, nil
		default:
			return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("not found"))}, nil
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{ct}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	eng, err := NewEngine(Config{
		DataDir:       t.TempDir(),
		HTTPTransport: rt,
		TokensBaseURL: "https://mock.jup.ag/tokens/v2/search",
		PriceBaseURL:  "https://mock.jup.ag/price/v3",
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	// 1. Search resolves Jupiter Tokens v2 + Shield flags + proxy logo path.
	hits := eng.Search(ctx, "FASED", 10)
	if len(hits) == 0 || hits[0].Symbol != "FASED" || hits[0].TokenProgram != "token-2022" {
		t.Fatalf("expected FASED token-2022 search hit, got %+v", hits)
	}
	if hits[0].Verified == nil || !*hits[0].Verified || hits[0].FreezeAuthorityDisabled == nil || !*hits[0].FreezeAuthorityDisabled {
		t.Fatalf("expected Shield flags populated, got %+v", hits[0])
	}
	if !strings.HasPrefix(hits[0].LogoURI, "/api/v1/solana/token-icon?mint=") {
		t.Fatalf("expected CSP-safe proxy logoUri, got %q", hits[0].LogoURI)
	}

	// 2. EnrichBalance computes USD totals and merges SOL + Token-2022 metadata/prices.
	bal := eng.EnrichBalance(ctx, custody.BalanceResult{
		WalletID: "w1",
		Lamports: 2_000_000_000, // 2 SOL * $160 = $320
		SOL:      "2",
		Tokens: []custody.TokenBalance{
			{
				Mint:         fakeMint,
				TokenProgram: "token-2022",
				AmountRaw:    100_000_000, // 100 FASED * $2.50 = $250
				Decimals:     6,
				AmountHuman:  "100",
			},
		},
	}, nil)
	if bal.SOLPriceUSD != 160.0 || bal.SOLValueUSD != 320.0 || bal.TotalUSD != 570.0 {
		t.Fatalf("unexpected USD totals: solPrice=%v solVal=%v total=%v", bal.SOLPriceUSD, bal.SOLValueUSD, bal.TotalUSD)
	}
	if len(bal.Tokens) != 1 || bal.Tokens[0].Symbol != "FASED" || bal.Tokens[0].ValueUSD != 250.0 {
		t.Fatalf("unexpected enriched token: %+v", bal.Tokens)
	}

	// 3. CSP-safe icon proxy serves validated raster PNG and caches on disk.
	iconBytes, ct, err := eng.GetTokenIcon(ctx, fakeMint)
	if err != nil || ct != "image/png" || !bytes.Equal(iconBytes, validPNG) {
		t.Fatalf("expected valid PNG icon, err=%v ct=%q len=%d", err, ct, len(iconBytes))
	}

	// 4. Malicious remote SVG is rejected and replaced with clean safe SVG monogram!
	svgBytes, svgCT, err := eng.GetTokenIcon(ctx, svgMint)
	if err != nil || !strings.HasPrefix(svgCT, "image/svg+xml") || bytes.Contains(svgBytes, []byte("<script>")) {
		t.Fatalf("expected safe monogram SVG fallback without script tag, err=%v ct=%q body=%s", err, svgCT, string(svgBytes))
	}

	// 5. Pinned token without hardcoded RemoteLogoURI dynamically resolves its icon via Jupiter metadata
	// AND getMetaFast merges SQLite remote_logo_uri onto pinned metadata without shadowing!
	wifMint := "EKpQGSJtjMFqKZ9KQanSqYXRcF8fBopzLHYxdM65zcjm"
	wifBytes, wifCT, err := eng.GetTokenIcon(ctx, wifMint)
	if err != nil || wifCT != "image/png" || !bytes.Equal(wifBytes, validPNG) {
		t.Fatalf("expected dynamic Jupiter metadata PNG icon for WIF, err=%v ct=%q len=%d", err, wifCT, len(wifBytes))
	}
	if mergedMeta, ok := eng.getMetaFast(ctx, wifMint); !ok || mergedMeta.RemoteLogoURI == "" {
		t.Fatalf("expected getMetaFast to merge persisted RemoteLogoURI onto pinned token, got %+v", mergedMeta)
	}
}

func TestDecodeSPLMintInfoAndPinnedSupplyPreserved(t *testing.T) {
	mintBytes := make([]byte, 82)
	binary.LittleEndian.PutUint64(mintBytes[36:44], 1_500_000_000_000) // 1.5M tokens @ 6 decimals
	mintBytes[44] = 6
	mintBytes[45] = 1

	supplyRaw, dec, err := DecodeSPLMintInfo(mintBytes)
	if err != nil {
		t.Fatalf("DecodeSPLMintInfo failed: %v", err)
	}
	if supplyRaw != 1_500_000_000_000 || dec != 6 {
		t.Fatalf("unexpected SPL mint info: supply=%d dec=%d", supplyRaw, dec)
	}

	eng, err := NewEngine(Config{
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	solMint := onchain.SOL
	eng.upsertMeta(t.Context(), TokenMeta{
		Mint:              solMint,
		Symbol:            "SOL",
		Name:              "Solana",
		Decimals:          9,
		MarketCapUSD:      95_000_000_000,
		LiquidityUSD:      450_000_000,
		CirculatingSupply: 475_000_000,
		TotalSupply:       580_000_000,
		FDVUSD:            116_000_000_000,
		Source:            "jupiter-v2",
		UpdatedAt:         1760000000,
	})
	got, ok := eng.getMetaFast(t.Context(), solMint)
	if !ok || got.MarketCapUSD != 95_000_000_000 || got.CirculatingSupply != 475_000_000 || got.FDVUSD != 116_000_000_000 {
		t.Fatalf("getMetaFast dropped pinned supply/mcap fields: %+v ok=%v", got, ok)
	}
}
