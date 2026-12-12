// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package jsonutil

import (
	"encoding/json"
	"reflect"
	"testing"
)

func roundTrip(t *testing.T, value any) any {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("Marshal(%#v) returned error: %v", value, err)
	}
	var out any
	if err := Decode(data, &out); err != nil {
		t.Fatalf("Decode returned error: %v", err)
	}
	return out
}

// Payload builders skip encoding and decoding tool arguments that are already
// decoded JSON, so CloneDecoded must return exactly what that round trip did,
// and decline anything the round trip would change.
func TestCloneDecodedMatchesEncodingRoundTrip(t *testing.T) {
	t.Parallel()

	for name, value := range map[string]any{
		"nil":         nil,
		"object":      map[string]any{"path": "a<b>&c", "n": json.Number("9007199254740993"), "ok": true, "none": nil},
		"nested":      map[string]any{"items": []any{json.Number("-1.5e3"), map[string]any{"x": []any{}}, "y"}},
		"nil map":     map[string]any(nil),
		"nil slice":   []any(nil),
		"nested nils": map[string]any{"m": map[string]any(nil), "s": []any(nil)},
		"empty":       map[string]any{},
	} {
		got, ok := CloneDecoded(value)
		if !ok {
			t.Fatalf("%s: CloneDecoded declined a decoded value", name)
		}
		if want := roundTrip(t, value); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: CloneDecoded = %#v, want the round trip's %#v", name, got, want)
		}
	}

	for name, value := range map[string]any{
		"float":          map[string]any{"n": 1.5},
		"int":            []any{3},
		"struct":         struct{ A int }{1},
		"typed map":      map[string]string{"a": "b"},
		"invalid utf8":   map[string]any{"s": "\xff"},
		"invalid key":    map[string]any{"\xff": "v"},
		"bad number":     json.Number("abc"),
		"number spaced":  json.Number(" 1"),
		"number object":  json.Number("{}"),
		"number trailer": json.Number("1."),
	} {
		if _, ok := CloneDecoded(value); ok {
			t.Fatalf("%s: CloneDecoded accepted %#v, which the round trip changes or rejects", name, value)
		}
	}
}

// The copy must share nothing with the source, so payload hooks cannot change
// the caller's history through it.
func TestCloneDecodedSharesNothing(t *testing.T) {
	t.Parallel()

	source := map[string]any{"list": []any{map[string]any{"k": "v"}}}
	cloned, ok := CloneDecoded(source)
	if !ok {
		t.Fatal("CloneDecoded declined a decoded value")
	}
	cloned.(map[string]any)["list"].([]any)[0].(map[string]any)["k"] = "changed"
	if source["list"].([]any)[0].(map[string]any)["k"] != "v" {
		t.Fatal("changing the copy changed the source")
	}
}

func TestNormalizeValueMatchesEncodingRoundTrip(t *testing.T) {
	t.Parallel()

	for name, value := range map[string]any{
		"nil":            nil,
		"integers":       map[string]any{"i": 42, "i64": int64(-9007199254740993), "u": uint(7)},
		"floats":         map[string]any{"zero": 0.0, "frac": 1.5, "small": 1e-5},
		"string slice":   []string{"a", "b"},
		"nil str slice":  []string(nil),
		"map slice":      []map[string]any{{"k": 1}, {"k": []string{"x"}}},
		"nil map slice":  []map[string]any(nil),
		"valid numbers":  []any{json.Number("0"), json.Number("-1.25e+3"), json.Number("9007199254740993")},
		"empty map":      map[string]any{},
		"empty map list": []map[string]any{},
	} {
		got, ok := NormalizeValue(value)
		if !ok {
			t.Fatalf("%s: NormalizeValue declined supported value %#v", name, value)
		}
		if want := roundTrip(t, value); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: NormalizeValue = %#v, want %#v", name, got, want)
		}
	}

	for name, value := range map[string]any{
		"struct":         struct{ A int }{1},
		"invalid utf8":   map[string]any{"s": "\xff"},
		"bad number":     json.Number("01"),
		"number trailer": json.Number("1."),
		"number exp":     json.Number("1e"),
	} {
		if _, ok := NormalizeValue(value); ok {
			t.Fatalf("%s: NormalizeValue accepted %#v", name, value)
		}
	}
}
