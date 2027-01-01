package marketdata

import (
	"bytes"
	"encoding/json"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Same peers and messages as BenchmarkMarketWire, without pacing. CPU is
// diagnostic only and includes both peers, marshaling and the test process.
func TestPaperMarketCompression(t *testing.T) {
	cpu := func() time.Duration {
		var r syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &r); err != nil {
			t.Fatal(err)
		}
		return time.Duration(r.Utime.Nano() + r.Stime.Nano())
	}
	const frames = 1000
	measure := func(depth int, compressed bool) int64 {
		ctx, reader, writer, received, event := marketWirePair(t, depth, compressed, false)
		var start time.Duration
		for i := -32; i < frames; i++ {
			if i == 0 {
				received.Store(0)
				start = cpu()
			}
			event.Timestamp++
			raw, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			if err := writer.Write(ctx, websocket.MessageText, raw); err != nil {
				t.Fatal(err)
			}
			kind, got, err := reader.Read(ctx)
			if err != nil || kind != websocket.MessageText || !bytes.Equal(raw, got) {
				t.Fatalf("frame %d mismatch: %v", i, err)
			}
		}
		n := received.Load()
		t.Logf("depth=%d compressed=%t frames=%d bytes=%d process CPU=%s", depth, compressed, frames, n, cpu()-start)
		return n
	}
	for _, depth := range []int{0, 5, 25} {
		plain := measure(depth, false)
		compressed := measure(depth, true)
		if plain <= 0 || compressed <= 0 || depth == 0 && compressed != plain || depth > 0 && compressed >= plain {
			t.Fatalf("depth %d: plain %d compressed %d", depth, plain, compressed)
		}
	}
}
