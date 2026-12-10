package fasedscript

import (
	"fmt"
	"sync"
	"testing"
)

func TestProgramCacheHitInvalidationEvictionAndRace(t *testing.T) {
	cache := NewProgramCache(2)

	srcA := `fast = ema(close, 9)
slow = ema(close, 21)
plot("fast", fast)`
	p1, err := cache.Compile("strat-1", srcA)
	if err != nil {
		t.Fatalf("Compile(1): %v", err)
	}
	p2, err := cache.Compile("strat-1", srcA)
	if err != nil {
		t.Fatalf("Compile(2): %v", err)
	}
	if p1 != p2 {
		t.Fatalf("expected identical cached *Program pointer on hit")
	}
	if cache.Len() != 1 {
		t.Fatalf("expected Len=1, got %d", cache.Len())
	}

	// Changing source with same scriptID must miss and compile updated AST.
	srcB := `fast = ema(close, 5)
plot("fast", fast)`
	p3, err := cache.Compile("strat-1", srcB)
	if err != nil {
		t.Fatalf("Compile(3): %v", err)
	}
	if p3 == p1 {
		t.Fatalf("expected cache miss when source SHA256 changes")
	}
	if cache.Len() != 2 {
		t.Fatalf("expected Len=2, got %d", cache.Len())
	}

	// Syntax error must never enter cache.
	if _, err := cache.Compile("broken", "x = ("); err == nil {
		t.Fatalf("expected syntax error")
	}
	if cache.Len() != 2 {
		t.Fatalf("failed compile polluted cache: Len=%d", cache.Len())
	}

	// Third distinct entry must evict oldest (LRU cap = 2).
	srcC := `r = rsi(close, 14)
plot("r", r)`
	if _, err := cache.Compile("strat-2", srcC); err != nil {
		t.Fatalf("Compile(4): %v", err)
	}
	if cache.Len() != 2 {
		t.Fatalf("expected LRU eviction to cap Len=2, got %d", cache.Len())
	}

	// Concurrent callers under -race.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				sid := fmt.Sprintf("s-%d", i%4)
				src := fmt.Sprintf("m = ema(close, %d)\nplot(\"m\", m)", 5+(i%4))
				if _, err := CompileCached(sid, src); err != nil {
					t.Errorf("goroutine %d CompileCached(%s): %v", id, sid, err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}
