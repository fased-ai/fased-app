package window

import "testing"

func TestWindowOptionsUsesMutedProBackground(t *testing.T) {
	opts := Options(t.TempDir())
	if opts.BackgroundColour == nil {
		t.Fatal("expected non-nil BackgroundColour")
	}
	if opts.BackgroundColour.R != 10 || opts.BackgroundColour.G != 12 || opts.BackgroundColour.B != 16 || opts.BackgroundColour.A != 255 {
		t.Fatalf("expected WEN Muted Pro #0A0C10 RGBA(10,12,16,255), got %+v", opts.BackgroundColour)
	}
}
