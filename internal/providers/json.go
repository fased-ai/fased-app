package providers

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode"
)

// UniqueJSON verifies that raw decodes as a single JSON value with unique object keys
// within bounded depth (<=16) and token count (<=4096 by default).
func UniqueJSON(raw []byte, budgets ...int) bool {
	budget := 4096
	if len(budgets) > 0 {
		budget = budgets[0]
	}
	return uniqueJSON(raw, budget, false, false)
}

// Settlement structs use case-insensitive JSON field matching. Reject aliases
// and duplicate members before combining identity and metering from a frame.
func uniqueReceipt(raw string) bool {
	return uniqueJSON([]byte(raw), len(raw), false, true)
}

// Match encoding/json's struct field equivalence (strings.EqualFold).
// Lowercasing alone can miss aliases or collapse unrelated names.
func billingFieldRune(r rune) rune {
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			return next
		}
		r = next
	}
}

// In a non-null record array, encoding/json would silently accept null
// counters as zero and case variants as assignments to the same struct field.
// Keep nested map keys and arbitrary provider responses case-sensitive.
func uniqueJSON(raw []byte, budget int, nonNullRecords, foldKeys bool) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	tokens := 0
	var value func(int) bool
	value = func(depth int) bool {
		tokens++
		if depth > 16 || tokens > budget {
			return false
		}
		t, e := d.Token()
		if e != nil || nonNullRecords && t == nil {
			return false
		}
		open, container := t.(json.Delim)
		if !container {
			return true
		}
		keys := map[string]bool{}
		for d.More() {
			if open == '{' {
				key, err := d.Token()
				name, ok := key.(string)
				if foldKeys || nonNullRecords && depth == 1 {
					name = strings.Map(billingFieldRune, name)
				}
				if err != nil || !ok || keys[name] {
					return false
				}
				keys[name] = true
			}
			if !value(depth + 1) {
				return false
			}
		}
		closeDelim, err := d.Token()
		return err == nil && ((open == '{' && closeDelim == json.Delim('}')) || (open == '[' && closeDelim == json.Delim(']')))
	}
	if !value(0) {
		return false
	}
	_, e := d.Token()
	return e == io.EOF
}
