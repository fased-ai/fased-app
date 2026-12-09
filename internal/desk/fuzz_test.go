package desk

import (
	"strings"
	"testing"
)

func FuzzDeskInputs(f *testing.F) {
	f.Add("risk", "BTC", "No overtrading on CPI day", "symbol,side,entry,exit,qty,pnl", "ETH,SELL,3000,2900,1,100")

	f.Fuzz(func(_ *testing.T, cat, symbol, rule, headerLine, rowLine string) {
		in := LessonInput{
			Category: cat,
			Symbol:   symbol,
			Rule:     rule,
		}
		_ = in.Validate()
		idx := buildHeaderIndex(strings.Split(headerLine, ","))
		_, _ = parseCSVTradeRow(idx, strings.Split(rowLine, ","), "hyperliquid", "breakout", []string{"tag1"}, 1764000000000)
	})
}
