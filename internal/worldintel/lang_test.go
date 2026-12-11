package worldintel

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDetectHeadlineLanguage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		title string
		want  string
	}{
		{"Federal Reserve signals cautious Treasury liquidity adjustment in Washington", "en"},
		{"Bitcoin breaks $100k after strong ETF inflows", "en"},
		{"Центральный банк повысил ключевую ставку до 18%", "ru"},
		{"البنك المركزي يرفع أسعار الفائدة وسط التوترات الإقليمية", "ar"},
		{"美联储宣布维持利率不变，市场关注通胀数据", "zh"},
		{"日銀が金融政策決定会合で利上げを検討", "ja"},
		{"El banco central anuncia nuevas medidas para controlar la inflación", "es"},
		{"La banque centrale annonce une baisse des taux pour soutenir la croissance", "fr"},
		{"Die Zentralbank senkt die Zinsen für den Euroraum nach schwachen Daten", "de"},
		{"Merkez Bankası enflasyon için faiz oranlarını sabit tuttu", "tr"},
	}
	for _, tc := range cases {
		got := DetectHeadlineLanguage(tc.title, "")
		if got != tc.want {
			t.Errorf("DetectHeadlineLanguage(%q) = %q, want %q", tc.title, got, tc.want)
		}
	}
	if !MatchesLanguageFilter("en", "SEC approves spot ETH staking ETF", "") {
		t.Fatal("expected English headline to match lang=en")
	}
	if MatchesLanguageFilter("en", "Центральный банк повысил ставку", "") {
		t.Fatal("expected Cyrillic headline rejected for lang=en")
	}
	if !MatchesLanguageFilter("all", "Центральный банк повысил ставку", "") {
		t.Fatal("expected all languages allowed for lang=all")
	}
}

func TestParseRSSOrAtomSupportsISO88591AndStylesheet(t *testing.T) {
	t.Parallel()
	raw := []byte("<?xml version=\"1.0\" encoding=\"ISO-8859-1\" ?>\n" +
		"<?xml-stylesheet href=\"/rss/rss.xsl\" type=\"text/xsl\"?>\n" +
		"<feed xmlns=\"http://www.w3.org/2005/Atom\">" +
		"<title>SEC EDGAR 8-K</title>" +
		"<entry>" +
		"<title>8-K - ACME Corp (0000123456) - Material caf\xe9 event</title>" +
		"<link rel=\"alternate\" href=\"https://www.sec.gov/Archives/edgar/data/123456/0001.htm\"/>" +
		"<updated>2026-12-11T12:00:00Z</updated>" +
		"<summary>Item 1.01 Material Definitive Agreement</summary>" +
		"</entry></feed>")
	src := SourceConfig{
		ID:       "sec-8k-filings",
		Name:     "SEC EDGAR Form 8-K",
		Kind:     KindSEC8K,
		Endpoint: "https://www.sec.gov/cgi-bin/browse-edgar?action=getcurrent&type=8-K&count=40&output=atom",
		Category: CategoryEquities,
		Region:   RegionNA,
	}
	events, err := ParseRSSOrAtom(raw, src, 1765454400)
	if err != nil || len(events) != 1 {
		t.Fatalf("expected ISO-8859-1 Atom with xml-stylesheet parsed, got len=%d err=%v", len(events), err)
	}
	if !strings.Contains(events[0].Title, "café") {
		t.Fatalf("expected ISO-8859-1 byte 0xe9 decoded to UTF-8 'é', got %q", events[0].Title)
	}
}

func TestSyncDueRespectsPollIntervalSec(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		body := `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel><item><title>Fed liquidity update</title><link>https://www.federalreserve.gov/newsevents/pressreleases/test.htm</link><pubDate>Fri, 11 Dec 2026 12:00:00 GMT</pubDate></item></channel></rss>`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/xml"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})

	cur := time.Unix(1_765_454_400, 0)
	svc, err := NewService(Config{
		DataDir:       t.TempDir(),
		FixtureMode:   false,
		HTTPTransport: tr,
		Now:           func() time.Time { return cur },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	enabled := true
	if _, err := svc.SaveSource(context.Background(), SourceInput{
		ID:       "fed-press",
		Name:     "Federal Reserve Press",
		Kind:     KindRSS,
		Endpoint: "https://www.federalreserve.gov/feeds/press_all.xml",
		Category: CategoryMacro,
		Region:   RegionNA,
		Enabled:  &enabled,
	}); err != nil {
		t.Fatalf("enable fed-press: %v", err)
	}

	// First scheduled SyncDue fetches fed-press (PollIntervalSec=300).
	if _, err := svc.SyncDue(context.Background()); err != nil {
		t.Fatalf("SyncDue #1: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 fetch on initial SyncDue, got %d", calls.Load())
	}

	// 60s later (< 300s PollIntervalSec): SyncDue skips cleanly!
	cur = cur.Add(60 * time.Second)
	if _, err := svc.SyncDue(context.Background()); err != nil {
		t.Fatalf("SyncDue #2: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected SyncDue to skip non-due source, got %d calls", calls.Load())
	}

	// Manual Sync forces fetch immediately regardless of PollIntervalSec.
	if _, err := svc.Sync(context.Background(), ""); err != nil {
		t.Fatalf("manual Sync: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected manual Sync to force fetch, got %d calls", calls.Load())
	}

	// 305s later (> 300s PollIntervalSec): SyncDue fetches again.
	cur = cur.Add(305 * time.Second)
	if _, err := svc.SyncDue(context.Background()); err != nil {
		t.Fatalf("SyncDue #3: %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("expected due SyncDue to fetch after interval elapsed, got %d calls", calls.Load())
	}
}
