package main

import (
	"io"
	"os"
	"strings"
	"testing"
)

func TestGoogleTasksInteractiveOnly(t *testing.T) {
	for _, a := range [][]string{{"--google-tasks", "--remote"}, {"--google-tasks", "--request-stdin"}, {"--google-tasks"}} {
		r, w, _ := os.Pipe()
		w.Close()
		err := aiConnectionCommand(a, r, io.Discard, io.Discard)
		r.Close()
		if err == nil || !strings.Contains(err.Error(), "local terminal") {
			t.Fatalf("expected local terminal gate, got %v", err)
		}
	}
}
