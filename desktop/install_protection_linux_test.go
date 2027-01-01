//go:build linux

package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/localinstall"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

func TestDesktopProtection(t *testing.T) {
	base := t.TempDir()
	paths := localinstall.Paths{Root: filepath.Join(base, "app"), Data: filepath.Join(base, "data")}
	output := filepath.Join(base, "私密 recovery.key")
	for _, tc := range []struct {
		name, answer, path             string
		wantSave, wantPrepare, success bool
	}{
		{"approved", "Yes", output, true, true, true},
		{"decline", "No", output, false, false, false},
		{"close", "", output, false, false, false},
		{"question failure", "Yes", output, false, false, false},
		{"cancel save", "Yes", "", true, false, false},
		{"save failure", "Yes", output, true, false, false},
		{"cancel context", "Yes", output, true, false, false},
		{"authorization failure", "Yes", output, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			dialogErr := errors.New("private dialog detail")
			var questions, saves, prepares int
			err := guideProtection(ctx, paths, func(_ context.Context, opts runtime.MessageDialogOptions) (string, error) {
				questions++
				if opts.Type != runtime.QuestionDialog || opts.DefaultButton != "No" || opts.CancelButton != "No" {
					t.Fatal("expected explicit consent")
				}
				for _, text := range []string{"private", "No administrator password", "create and verify a backup"} {
					if !strings.Contains(opts.Message, text) {
						t.Fatalf("missing %q", text)
					}
				}
				if tc.name == "question failure" {
					return tc.answer, dialogErr
				}
				return tc.answer, nil
			}, func(_ context.Context, opts runtime.SaveDialogOptions) (string, error) {
				saves++
				if opts.DefaultFilename != "fased-owner-recovery.key" {
					t.Fatal(opts.DefaultFilename)
				}
				if tc.name == "cancel context" {
					cancel()
				}
				if tc.name == "save failure" {
					return tc.path, dialogErr
				}
				return tc.path, nil
			}, func(got context.Context, p localinstall.Paths, file string) error {
				prepares++
				if got != ctx || p != paths || file != output {
					t.Fatal("wrong preparation target")
				}
				if tc.name == "authorization failure" {
					return errors.New("Authorization declined")
				}
				return nil
			})
			if questions != 1 || saves > 1 || prepares > 1 || (saves == 1) != tc.wantSave || (prepares == 1) != tc.wantPrepare || (err == nil) != tc.success {
				t.Fatalf("questions=%d saves=%d prepares=%d err=%v", questions, saves, prepares, err)
			}
			if err != nil && strings.Contains(err.Error(), dialogErr.Error()) {
				t.Fatal("dialog detail leaked")
			}
		})
	}
}
