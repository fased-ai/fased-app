package hub

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
)

func TestHubSignedVerificationAndFasedScriptAST(t *testing.T) {
	t.Parallel()
	now := time.Unix(1795600000, 0)
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Close()

	list, err := svc.List(context.Background())
	if err != nil || !list.WENHeld || list.SATStatus != StatusDeferredWEN || len(list.Packages) < 2 {
		t.Fatalf("unexpected fixture list: %+v err=%v", list, err)
	}

	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	// Tampered signature fails closed.
	pkg := Package{
		ID:      "hub-custom-trend",
		Name:    "Custom Trend Script",
		Kind:    KindFasedScript,
		Version: "1.0.0",
		Payload: `const m = ema(close, 9);
signal("long", close > m);`,
		SATBond: SATBondMetadata{AmountSAT: 500},
	}
	if err := SignPackage(priv, &pkg); err != nil {
		t.Fatalf("SignPackage failed: %v", err)
	}
	if _, err := svc.Publish(context.Background(), PublishRequest{
		ID:              pkg.ID,
		Name:            pkg.Name,
		Kind:            pkg.Kind,
		Version:         pkg.Version,
		AuthorPubKeyHex: pkg.AuthorPubKeyHex,
		Payload:         pkg.Payload + "\n// tampered",
		SignatureHex:    pkg.SignatureHex,
		AmountSAT:       500,
	}); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid on tampered payload, got %v", err)
	}

	// Oversized payload > 256 KiB rejected.
	if _, err := svc.Publish(context.Background(), PublishRequest{
		ID:              "hub-oversized-pack",
		Name:            "Too Big",
		Kind:            KindWatchlistPack,
		Version:         "1.0.0",
		AuthorPubKeyHex: pkg.AuthorPubKeyHex,
		Payload:         strings.Repeat("a", MaxPayloadBytes+1),
		SignatureHex:    pkg.SignatureHex,
	}); !errors.Is(err, ErrPackageTooLarge) {
		t.Fatalf("expected ErrPackageTooLarge, got %v", err)
	}

	// Invalid FasedScript fails AST compilation even when validly signed.
	badScript := Package{
		ID:      "hub-bad-fasedscript",
		Name:    "Broken Script",
		Kind:    KindFasedScript,
		Version: "1.0.0",
		Payload: `const = broken(;;`,
	}
	if err := SignPackage(priv, &badScript); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Publish(context.Background(), PublishRequest{
		ID:              badScript.ID,
		Name:            badScript.Name,
		Kind:            badScript.Kind,
		Version:         badScript.Version,
		AuthorPubKeyHex: badScript.AuthorPubKeyHex,
		Payload:         badScript.Payload,
		SignatureHex:    badScript.SignatureHex,
	}); err == nil {
		t.Fatal("expected invalid fasedscript AST to be rejected")
	}

	// Valid signed fasedscript publishes and installs cleanly with deferred WEN hold metadata.
	pubPkg, err := svc.Publish(context.Background(), PublishRequest{
		ID:              pkg.ID,
		Name:            pkg.Name,
		Kind:            pkg.Kind,
		Version:         pkg.Version,
		AuthorPubKeyHex: pkg.AuthorPubKeyHex,
		Payload:         pkg.Payload,
		SignatureHex:    pkg.SignatureHex,
		AmountSAT:       500,
	})
	if err != nil {
		t.Fatalf("Publish failed: %v", err)
	}
	if !pubPkg.Verified || pubPkg.SATBond.Status != StatusDeferredWEN || pubPkg.AuthorPubKeyHex == "" || hex.EncodeToString([]byte{}) != "" {
		t.Fatalf("unexpected published package: %+v", pubPkg)
	}

	inst, err := svc.Install(context.Background(), pkg.ID)
	if err != nil || !inst.Installed || !inst.Verified {
		t.Fatalf("Install failed: %+v err=%v", inst, err)
	}

	// Second author keypair cannot overwrite or hijack an existing package ID.
	_, otherPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	hijackPkg := Package{
		ID:      pkg.ID,
		Name:    "Hijacked Script",
		Kind:    KindFasedScript,
		Version: "2.0.0",
		Payload: `const m = ema(close, 5);
signal("short", close < m);`,
	}
	if err := SignPackage(otherPriv, &hijackPkg); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Publish(context.Background(), PublishRequest{
		ID:              hijackPkg.ID,
		Name:            hijackPkg.Name,
		Kind:            hijackPkg.Kind,
		Version:         hijackPkg.Version,
		AuthorPubKeyHex: hijackPkg.AuthorPubKeyHex,
		Payload:         hijackPkg.Payload,
		SignatureHex:    hijackPkg.SignatureHex,
	}); !errors.Is(err, ErrAuthorMismatch) {
		t.Fatalf("expected ErrAuthorMismatch on package ID hijack, got %v", err)
	}

	// Original author keypair can publish an update cleanly.
	updatePkg := Package{
		ID:      pkg.ID,
		Name:    "Custom Trend Script v1.0.1",
		Kind:    KindFasedScript,
		Version: "1.0.1",
		Payload: pkg.Payload,
	}
	if err := SignPackage(priv, &updatePkg); err != nil {
		t.Fatal(err)
	}
	if updated, err := svc.Publish(context.Background(), PublishRequest{
		ID:              updatePkg.ID,
		Name:            updatePkg.Name,
		Kind:            updatePkg.Kind,
		Version:         updatePkg.Version,
		AuthorPubKeyHex: updatePkg.AuthorPubKeyHex,
		Payload:         updatePkg.Payload,
		SignatureHex:    updatePkg.SignatureHex,
	}); err != nil || updated.Version != "1.0.1" {
		t.Fatalf("expected original author update to succeed, got %+v err=%v", updated, err)
	}
}

type lessonDestination struct {
	list   []desk.LessonRecord
	err    error
	writes int
}

func (d *lessonDestination) ListLessons(context.Context, int) ([]desk.LessonRecord, error) {
	return d.list, d.err
}
func (d *lessonDestination) SaveLesson(context.Context, desk.LessonInput) (desk.LessonRecord, error) {
	d.writes++
	return desk.LessonRecord{}, nil
}

func TestDeploymentCollisionRead(t *testing.T) {
	failure := errors.New("destination offline")
	dest := &lessonDestination{err: failure}
	d := Deployment{Desk: func() (Lessons, error) { return dest, nil }}
	pkg := Package{Kind: KindDeskBlueprint, ID: "daily", Name: "Daily", Payload: `{"rule":"Review daily"}`}
	if _, _, err := d.deploy(t.Context(), &pkg, InstallRequest{}); !errors.Is(err, failure) || dest.writes != 0 {
		t.Errorf("failed lookup allowed %d writes: %v", dest.writes, err)
	}
	dest.err = nil
	dest.writes = 0
	dest.list = []desk.LessonRecord{{ID: "daily"}, {ID: "hub-daily"}}
	if _, _, err := d.deploy(t.Context(), &pkg, InstallRequest{InstallAsCopy: true}); !errors.Is(err, ErrLocalCollision) || dest.writes != 0 {
		t.Errorf("existing copy received %d writes: %v", dest.writes, err)
	}
}

func TestHubCopyKeepsOriginalDestinations(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	ds, err := desk.NewService(desk.Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	md, err := marketdata.NewStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer md.Close()
	d := Deployment{Desk: func() (Lessons, error) { return ds, nil }, Market: func() (Watchlists, error) { return md, nil }}
	prefix := "hub-" + strings.Repeat("a", 57)
	a, b := prefix+"btc", prefix+"eth"
	if hubCopyTargetID(a) == hubCopyTargetID(b) {
		t.Fatal("distinct long package IDs share a copy target")
	}
	for _, pkg := range []Package{
		{ID: a, Name: "Imported", Kind: KindDeskBlueprint, Payload: `{"rule":"Imported"}`},
		{ID: b, Name: "Imported", Kind: KindWatchlistPack, Payload: `{"symbols":["ETH"]}`},
	} {
		t.Run(string(pkg.Kind), func(t *testing.T) {
			if pkg.Kind == KindDeskBlueprint {
				_, err = ds.SaveLesson(ctx, desk.LessonInput{ID: pkg.ID, Rule: "Local"})
			} else {
				_, err = md.SaveWatchlist(ctx, marketdata.Watchlist{ID: pkg.ID, Name: "Local"})
			}
			if err != nil {
				t.Fatal(err)
			}
			read := func(id string) string {
				t.Helper()
				if pkg.Kind == KindDeskBlueprint {
					rows, e := ds.ListLessons(ctx, 0)
					if e != nil {
						t.Fatal(e)
					}
					for _, r := range rows {
						if r.ID == id {
							return r.Rule
						}
					}
				} else {
					rows, e := md.ListWatchlists(ctx)
					if e != nil {
						t.Fatal(e)
					}
					for _, r := range rows {
						if r.ID == id {
							return r.Name
						}
					}
				}
				return ""
			}
			install := func(req InstallRequest) error { _, _, err := d.deploy(ctx, &pkg, req); return err }
			if err := install(InstallRequest{}); !errors.Is(err, ErrLocalCollision) || read(pkg.ID) != "Local" {
				t.Errorf("unconfirmed import changed local destination: %v", err)
			}
			if err := install(InstallRequest{InstallAsCopy: true}); err != nil {
				t.Fatal(err)
			}
			if pkg.DeployedID != hubCopyTargetID(pkg.ID) || read(pkg.ID) != "Local" || read(pkg.DeployedID) != "Imported" {
				t.Fatal("copy did not preserve local item")
			}
			if err := install(InstallRequest{InstallAsCopy: true, OverwriteConfirm: true}); !errors.Is(err, ErrLocalCollision) {
				t.Fatal("replaced an occupied copy")
			}
			if err := install(InstallRequest{OverwriteConfirm: true}); err != nil || read(pkg.ID) != "Imported" {
				t.Fatalf("confirmed replacement: %v", err)
			}
		})
	}
}

// Return the snapshot observed just before a second writer saved the copy.
// All writes and post-install reads use the real destination stores.
type beforeCopy struct {
	Lessons
	Watchlists
	Scripts
}

func (s beforeCopy) ListLessons(context.Context, int) ([]desk.LessonRecord, error) {
	return []desk.LessonRecord{{ID: "daily"}}, nil
}
func (s beforeCopy) ListWatchlists(context.Context) ([]marketdata.Watchlist, error) {
	return []marketdata.Watchlist{{ID: "daily"}}, nil
}
func (s beforeCopy) GetScript(_ context.Context, id string) (quantlab.ScriptRecord, bool, error) {
	return quantlab.ScriptRecord{ID: id, UntrustedHub: true}, id == "daily" || id == "edited", nil
}

func TestHubCopyRejectsLateWriter(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	ds, err := desk.NewService(desk.Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	md, err := marketdata.NewStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer md.Close()
	ql, err := quantlab.NewService(quantlab.Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer ql.Close()
	const id = "hub-daily"
	const source = `const m = ema(close, 9); signal("long", close > m);`
	if _, err = ds.SaveLesson(ctx, desk.LessonInput{ID: id, Rule: "Local"}); err != nil {
		t.Fatal(err)
	}
	if _, err = md.SaveWatchlist(ctx, marketdata.Watchlist{ID: id, Name: "Local"}); err != nil {
		t.Fatal(err)
	}
	if _, err = ql.SaveScript(ctx, quantlab.ScriptInput{ID: id, Name: "Local", Source: source}); err != nil {
		t.Fatal(err)
	}
	view := beforeCopy{ds, md, ql}
	d := Deployment{
		Desk:     func() (Lessons, error) { return view, nil },
		Market:   func() (Watchlists, error) { return view, nil },
		Research: func() (Scripts, error) { return view, nil },
	}
	for _, pkg := range []Package{
		{ID: "daily", Kind: KindDeskBlueprint, Name: "Imported", Payload: `{"rule":"Imported"}`},
		{ID: "daily", Kind: KindWatchlistPack, Name: "Imported", Payload: `{"symbols":["ETH"]}`},
		{ID: "daily", Kind: KindFasedScript, Name: "Imported", TrustTier: TrustTierBuiltin, Payload: source},
	} {
		if _, _, err := d.deploy(ctx, &pkg, InstallRequest{InstallAsCopy: true, OverwriteConfirm: true}); !errors.Is(err, ErrLocalCollision) {
			t.Errorf("%s should refuse an occupied copy, got %v", pkg.Kind, err)
		}
	}
	// A local edit can also take ownership after Hub reads an untrusted import.
	if _, err = ql.SaveScript(ctx, quantlab.ScriptInput{ID: "edited", Name: "Edited", Source: source}); err != nil {
		t.Fatal(err)
	}
	update := Package{ID: "edited", Kind: KindFasedScript, Name: "Imported", TrustTier: TrustTierBuiltin, Payload: source}
	if _, _, err := d.deploy(ctx, &update, InstallRequest{}); !errors.Is(err, ErrLocalCollision) {
		t.Errorf("replaced local script after origin changed: %v", err)
	}
	if script, ok, err := ql.GetScript(ctx, update.ID); err != nil || !ok || script.Name != "Edited" {
		t.Fatalf("lost local edit: %v", err)
	}
	if _, err := ql.SaveScript(ctx, quantlab.ScriptInput{ID: update.ID, Name: "Previous", Source: source, UntrustedHub: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.deploy(ctx, &update, InstallRequest{}); err != nil {
		t.Fatalf("unchanged Hub origin should allow update: %v", err)
	}
	if script, ok, err := ql.GetScript(ctx, update.ID); err != nil || !ok || script.Name != update.Name {
		t.Errorf("missing Hub update: %v", err)
	}
	if rows, err := ds.ListLessons(ctx, 0); err != nil || len(rows) != 1 || rows[0].Rule != "Local" {
		t.Errorf("desk lesson replaced: %v", err)
	}
	if rows, err := md.ListWatchlists(ctx); err != nil || len(rows) != 1 || rows[0].Name != "Local" {
		t.Errorf("watchlist replaced: %v", err)
	}
	if script, ok, err := ql.GetScript(ctx, id); err != nil || !ok || script.Name != "Local" {
		t.Errorf("script replaced: %v", err)
	}
}

func TestHubUpgradeRecovery(t *testing.T) {
	ctx := t.Context()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	request := func(version, period string) PublishRequest {
		p := Package{ID: "hub-upgrade-recovery", Name: "Upgrade recovery", Kind: KindFasedScript, Version: version,
			Payload: "const m = ema(close, " + period + ");\nsignal(\"long\", close > m);"}
		if err := SignPackage(key, &p); err != nil {
			t.Fatal(err)
		}
		return PublishRequest{ID: p.ID, Name: p.Name, Kind: p.Kind, Version: p.Version, Payload: p.Payload, AuthorPubKeyHex: p.AuthorPubKeyHex, SignatureHex: p.SignatureHex}
	}
	first, next := request("1.0.0", "9"), request("1.1.0", "14")
	for name, fault := range map[string]string{
		"catalog": "BEFORE UPDATE ON hub_packages BEGIN SELECT RAISE(IGNORE); END",
		"history": "BEFORE INSERT ON hub_package_versions BEGIN SELECT RAISE(IGNORE); END",
		"lost":    "AFTER INSERT ON hub_package_versions BEGIN DELETE FROM hub_package_versions WHERE package_id=NEW.package_id AND version=NEW.version; END",
		"abort":   "BEFORE INSERT ON hub_package_versions BEGIN SELECT RAISE(ABORT,'interrupted'); END",
	} {
		t.Run(name, func(t *testing.T) {
			cfg := Config{DataDir: t.TempDir(), FixtureMode: true}
			open := func() *Service {
				s, err := NewService(cfg)
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
			s := open()
			defer func() { s.Close() }()
			reopen := func() {
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				s = open()
			}
			if _, err := s.Publish(ctx, first); err != nil {
				t.Fatal(err)
			}
			if _, err := s.store.db.ExecContext(ctx, "CREATE TEMP TRIGGER fault "+fault); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Publish(ctx, next); err == nil {
				t.Error("acknowledged interrupted upgrade")
			}
			check := func(want PublishRequest, count int) {
				t.Helper()
				got, err := s.GetVerified(ctx, want.ID)
				if err != nil || got.Version != want.Version || got.Payload != want.Payload {
					t.Fatalf("catalog version %s want %s err %v", got.Version, want.Version, err)
				}
				versions, err := s.ListVersions(ctx, want.ID)
				if err != nil || len(versions) != count || versions[0].Version != want.Version || versions[0].PayloadSHA256 != got.PayloadSHA256 {
					t.Fatalf("history disagrees with catalog, count=%d err=%v", len(versions), err)
				}
			}
			reopen()
			check(first, 1)
			reviewed, err := s.GetVerified(ctx, first.ID)
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, err := s.Publish(ctx, next); err != nil {
					t.Fatal(err)
				}
			}
			reopen()
			check(next, 2)
			if err := s.store.markInstalled(ctx, reviewed); !errors.Is(err, ErrInstallHashMismatch) {
				t.Fatalf("stale completion: %v", err)
			}
			current, err := s.GetVerified(ctx, next.ID)
			if err != nil || current.Installed {
				t.Fatalf("replacement marked installed: %v", err)
			}
			if got, err := s.Install(ctx, next.ID); err != nil || !got.Installed || got.Version != next.Version {
				t.Fatalf("current install failed: %v", err)
			}
		})
	}
}
