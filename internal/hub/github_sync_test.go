package hub

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGitHubHubNormalizeAndSourcesCRUD(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw           string
		allowLoopback bool
		wantRepo      string
		wantURL       string
		wantErr       bool
	}{
		{
			raw:      "fased-ai/fased-hub",
			wantRepo: "fased-ai/fased-hub",
			wantURL:  "https://raw.githubusercontent.com/fased-ai/fased-hub/main/index.json",
		},
		{
			raw:      "alice/quant-packs@v2",
			wantRepo: "alice/quant-packs",
			wantURL:  "https://raw.githubusercontent.com/alice/quant-packs/v2/index.json",
		},
		{
			raw:      "https://github.com/bob/indicators",
			wantRepo: "bob/indicators",
			wantURL:  "https://raw.githubusercontent.com/bob/indicators/main/index.json",
		},
		{
			raw:           "http://127.0.0.1:9999/index.json",
			allowLoopback: false,
			wantErr:       true,
		},
		{
			raw:           "http://127.0.0.1:9999/index.json",
			allowLoopback: true,
			wantURL:       "http://127.0.0.1:9999/index.json",
		},
		{
			raw:     "../evil/path",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		repo, urlStr, err := NormalizeHubSourceURL(tc.raw, tc.allowLoopback)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("NormalizeHubSourceURL(%q, %v) expected error", tc.raw, tc.allowLoopback)
			}
			continue
		}
		if err != nil {
			t.Fatalf("NormalizeHubSourceURL(%q, %v) unexpected err: %v", tc.raw, tc.allowLoopback, err)
		}
		if tc.wantRepo != "" && repo != tc.wantRepo {
			t.Fatalf("repo=%q want %q", repo, tc.wantRepo)
		}
		if urlStr != tc.wantURL {
			t.Fatalf("url=%q want %q", urlStr, tc.wantURL)
		}
	}

	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now:         func() time.Time { return time.Unix(1796000000, 0) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	sources, err := svc.ListSources(context.Background())
	if err != nil || len(sources) != 1 || sources[0].ID != DefaultGitHubHubSourceID || !sources[0].BuiltIn {
		t.Fatalf("expected seeded default official source, got %+v err=%v", sources, err)
	}
	if err := svc.DeleteSource(context.Background(), DefaultGitHubHubSourceID); err == nil {
		t.Fatal("expected deleting built-in source to fail")
	}

	added, err := svc.UpsertSource(context.Background(), "", "Alice Packs", "alice/quant-packs@main", true, false)
	if err != nil || added.Repo != "alice/quant-packs" || !added.Enabled {
		t.Fatalf("UpsertSource failed: %+v err=%v", added, err)
	}
	svc.RecordSourceSync(context.Background(), added.ID, "ok", 3)

	sources, err = svc.ListSources(context.Background())
	if err != nil || len(sources) != 2 {
		t.Fatalf("expected 2 sources after upsert, got %+v err=%v", sources, err)
	}
	if err := svc.DeleteSource(context.Background(), added.ID); err != nil {
		t.Fatalf("DeleteSource custom failed: %v", err)
	}
}

func TestFetchGitHubHubIndexVerifiesSignatures(t *testing.T) {
	t.Parallel()
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	validPkg := Package{
		ID:          "gh-signed-ind",
		Name:        "GitHub Signed EMA",
		Kind:        KindFasedScript,
		Version:     "1.0.0",
		AuthorName:  "GitHub Quant",
		Description: "Signed GitHub Hub script",
		Category:    "indicator",
		Payload:     `plot("EMA 21", ema(close, 21), "accent", "overlay");`,
	}
	if err := SignPackage(priv, &validPkg); err != nil {
		t.Fatal(err)
	}
	tampered := Package{
		ID:              "gh-tampered-ind",
		Name:            "Tampered",
		Kind:            KindFasedScript,
		Version:         "1.0.0",
		AuthorPubKeyHex: validPkg.AuthorPubKeyHex,
		Payload:         `plot("bad", close, "accent", "overlay");`,
		SignatureHex:    strings.Repeat("ab", ed25519.SignatureSize),
	}

	doc := GitHubIndexDocument{
		Schema: "fased-hub-index/1",
		Name:   "Test Index",
		Packages: []PublishRequest{
			{
				ID:              validPkg.ID,
				Name:            validPkg.Name,
				Kind:            validPkg.Kind,
				Version:         validPkg.Version,
				AuthorPubKeyHex: validPkg.AuthorPubKeyHex,
				AuthorName:      validPkg.AuthorName,
				Description:     validPkg.Description,
				Category:        validPkg.Category,
				Payload:         validPkg.Payload,
				SignatureHex:    validPkg.SignatureHex,
			},
			{
				ID:              tampered.ID,
				Name:            tampered.Name,
				Kind:            tampered.Kind,
				Version:         tampered.Version,
				AuthorPubKeyHex: tampered.AuthorPubKeyHex,
				Payload:         tampered.Payload,
				SignatureHex:    tampered.SignatureHex,
			},
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)
	}))
	defer srv.Close()

	reqs, err := FetchGitHubHubIndex(context.Background(), srv.Client(), srv.URL+"/index.json")
	if err != nil || len(reqs) != 2 {
		t.Fatalf("FetchGitHubHubIndex failed: len=%d err=%v", len(reqs), err)
	}

	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: false})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	pub, err := svc.Publish(context.Background(), reqs[0])
	if err != nil || !pub.Verified {
		t.Fatalf("expected valid GitHub package to verify: %+v err=%v", pub, err)
	}
	if _, err := svc.Publish(context.Background(), reqs[1]); err == nil {
		t.Fatal("expected tampered GitHub package signature to be rejected")
	}
}

func TestOfficialCatalogFreshAndUpgrade(t *testing.T) {
	const full = "https://raw.githubusercontent.com/fased-ai/fased-hub/main/catalog.json"
	ctx := t.Context()
	dir := t.TempDir()
	open := func() *Service {
		s, err := NewService(Config{DataDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	sources, err := s.ListSources(ctx)
	if err != nil || len(sources) != 1 || !sources[0].Enabled || sources[0].IndexURL != full {
		t.Errorf("fresh sources: %+v %v", sources, err)
	}
	if _, err = s.store.db.ExecContext(ctx, "UPDATE hub_sources SET enabled=0, index_url=?, last_count=250 WHERE built_in=1", "https://raw.githubusercontent.com/fased-ai/fased-hub/main/index.json"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpsertSource(ctx, "custom", "Catalog", full, true, false); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	defer s.Close()
	sources, err = s.ListSources(ctx)
	if err != nil || len(sources) != 2 || sources[0].IndexURL != full || sources[0].Enabled || sources[0].LastCount != 0 || !sources[1].Enabled || sources[1].ID != "custom" {
		t.Fatalf("upgrade sources: %+v %v", sources, err)
	}
}
