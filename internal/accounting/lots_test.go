package accounting

import (
	"math"
	"testing"

	"github.com/fased-ai/fased-app/internal/trade"
)

func TestLotFeesAndReversals(t *testing.T) {
	var fifo Lots
	fifo.Apply("BUY", 2, 10, 2, 1, true)
	fifo.Apply("BUY", 1, 40, -1, 2, true)
	first := fifo.Apply("SELL", 1, 15, 1, 3, true)
	next := fifo.Apply("SELL", 3, 20, 3, 4, true)
	last := fifo.Apply("BUY", 1, 19, -0.5, 5, true)
	if first.Entry != 10 || first.Fees != 2 || next.Entry != 25 || next.Fees != 2 || next.Touched != 2 || last.Side != "SELL" || last.Entry != 20 || last.Fees != 0.5 || len(fifo) != 0 {
		t.Fatal(first, next, last)
	}
	var avg AverageLot
	avg.Open("BUY", 2, 10, 2, 1)
	avg.Open("BUY", 1, 40, 1, 2)
	partial := avg.Close("BUY", 1, 25, 1, 3, false)
	flip := avg.Close("BUY", 3, 25, 3, 4, true)
	closeShort := avg.Close("SELL", 1, 24, -0.5, 5, false)
	if partial.Entry != 20 || partial.Fees != 2 || flip.Quantity != 2 || flip.Fees != 4 || closeShort.Entry != 25 || closeShort.Fees != 0.5 || closeShort.OpenedMS != 4 {
		t.Fatal(partial, flip, closeShort)
	}
}

func TestInvalidAverageLotsLeaveBasisIntact(t *testing.T) {
	for _, qty := range []float64{-1, 0, math.NaN(), math.Inf(1)} {
		var book AverageLot
		book.Open("BUY", 2, 10, 2, 1)
		book.Open("BUY", qty, 20, 3, 2)
		bad := book.Close("BUY", qty, 20, 3, 3, true)
		good := book.Close("BUY", 2, 30, 1, 4, false)
		if bad.Quantity != 0 || bad.Fees != 0 || good.Entry != 10 || good.Fees != 3 || good.Quantity != 2 {
			t.Errorf("invalid qty %v changed basis: %+v %+v", qty, bad, good)
		}
	}
}

func TestWalletWindowCombine(t *testing.T) {
	a := WalletWindow{rows: []trade.Effect{{ID: "one", AtMS: 20, Slot: 5}}}
	single, err := CombineWallets([]WalletWindow{a})
	if err != nil || len(single.rows) != 1 || &single.rows[0] != &a.rows[0] {
		t.Fatal("single confirmed window reprocessed", err)
	}
	b := WalletWindow{rows: []trade.Effect{{ID: "two", AtMS: 10, Slot: 4}}}
	merged, err := CombineWallets([]WalletWindow{a, b, a})
	if err != nil || len(merged.rows) != 2 || merged.rows[0].ID != "two" {
		t.Fatal("wrong merge", merged, err)
	}
	b.rows[0] = a.rows[0]
	b.rows[0].Slot++
	if _, err = CombineWallets([]WalletWindow{a, b}); err == nil {
		t.Fatal("conflicting receipt accepted")
	}
}

func TestExactLotRemainders(t *testing.T) {
	for _, n := range []float64{1e-12, 1e-13} {
		var book Lots
		book.Apply("BUY", 2*n, 10, 2, 1, true)
		for range 2 {
			m := book.Apply("SELL", n, 11, .5, 2, true)
			if m.Quantity != n || m.Fees != 1.5 {
				t.Errorf("lost FIFO fill %+v", m)
			}
		}
		var a AverageLot
		a.Open("BUY", 2*n, 10, 2, 1)
		for range 2 {
			m := a.Close("BUY", n, 11, .5, 2, false)
			if m.Quantity != n || m.Fees != 1.5 {
				t.Errorf("lost average fill %+v", m)
			}
		}
	}
	var book Lots
	book.Apply("BUY", .3, 10, 0, 1, true)
	book.Apply("SELL", .1, 11, 0, 2, true)
	m := book.Apply("SELL", .2, 11, 0, 3, true)
	if len(book) != 0 || m.Remaining != 0 || m.Quantity != .2 {
		t.Error("phantom reversal", m)
	}
}

func TestLotBasisExtremePrices(t *testing.T) {
	var fifo Lots
	fifo.Apply("BUY", 2, math.MaxFloat64, 0, 1, true)
	if m := fifo.Apply("SELL", 2, math.MaxFloat64, 0, 2, true); m.Entry != math.MaxFloat64 {
		t.Errorf("FIFO basis %g", m.Entry)
	}
	var avg AverageLot
	avg.Open("BUY", 1e-20, 1e20, 0, 1)
	avg.Open("BUY", 1, 1, 0, 2)
	if m := avg.Close("BUY", 1, 1, 0, 3, false); m.Entry != 2 {
		t.Errorf("average basis %g", m.Entry)
	}
}
