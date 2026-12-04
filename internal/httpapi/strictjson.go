package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

// StrictJSONBounded decodes JSON strictly within limit bytes, rejecting
// duplicate object keys, excessive nesting, trailing data, invalid UTF-8,
// unknown fields, and case-insensitive field name aliases.
func StrictJSONBounded(b []byte, v any, limit int) error {
	if len(b) == 0 || len(b) > limit || !utf8.Valid(b) {
		return errors.New("invalid document size or encoding")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var walk func(int) error
	walk = func(depth int) error {
		if depth > 20 {
			return errors.New("document nesting limit")
		}
		t, err := d.Token()
		if err != nil {
			return err
		}
		switch t {
		case json.Delim('{'):
			seen := map[string]bool{}
			for d.More() {
				k, e := d.Token()
				if e != nil {
					return e
				}
				s, ok := k.(string)
				if !ok || seen[s] {
					return errors.New("duplicate document field")
				}
				seen[s] = true
				if e = walk(depth + 1); e != nil {
					return e
				}
			}
			_, err = d.Token()
		case json.Delim('['):
			for d.More() {
				if err = walk(depth + 1); err != nil {
					return err
				}
			}
			_, err = d.Token()
		}
		return err
	}
	if err := walk(0); err != nil {
		return errors.New("invalid or ambiguous JSON")
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("trailing JSON")
	}
	d = json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return errors.New("invalid document fields")
	}
	// encoding/json matches struct fields case-insensitively. Require exact field
	// spelling by comparing names against the typed round-trip at every depth.
	canonical, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var original, typed any
	d = json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	_ = d.Decode(&original)
	d = json.NewDecoder(bytes.NewReader(canonical))
	d.UseNumber()
	_ = d.Decode(&typed)
	if !sameNames(original, typed) {
		return errors.New("noncanonical document field name")
	}
	return nil
}

func sameNames(a, b any) bool {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok {
			return false
		}
		for k, v := range x {
			w, ok := y[k]
			if !ok || !sameNames(v, w) {
				return false
			}
		}
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !sameNames(x[i], y[i]) {
				return false
			}
		}
	}
	return true
}
