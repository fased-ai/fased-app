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
	if _, _, err := d.deploy(t.Context(), pkg, InstallRequest{}); !errors.Is(err, failure) || dest.writes != 0 {
		t.Errorf("failed lookup allowed %d writes: %v", dest.writes, err)
	}
	dest.err = nil
	dest.writes = 0
	dest.list = []desk.LessonRecord{{ID: "daily"}, {ID: "hub-daily"}}
	if _, _, err := d.deploy(t.Context(), pkg, InstallRequest{InstallAsCopy: true}); !errors.Is(err, ErrLocalCollision) || dest.writes != 0 {
		t.Errorf("existing copy received %d writes: %v", dest.writes, err)
	}
}
