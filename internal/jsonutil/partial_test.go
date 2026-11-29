// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package jsonutil

import "testing"

func TestCompletePartial(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, text, completed string
		appended, ok          bool
	}{
		{"closed object", `{"a":1}`, `{"a":1}`, false, true},
		{"open string", `{"a":"x`, `{"a":"x"}`, true, true},
		{"open nesting", ` {"a":[1,{"b":2`, `{"a":[1,{"b":2}]}`, true, true},
		{"dangling escape", `{"a":"x\`, `{"a":"x\\"}`, true, true},
		{"raw control character", "{\"a\":\"x\ty", `{"a":"x\ty"}`, true, true},
		{"after colon", `{"a":`, "", false, false},
		{"after comma", `[1,`, "", false, false},
		{"mismatched closer", `{"a":1]`, "", false, false},
		{"scalar", `42`, "", false, false},
		{"empty", "  ", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			completed, appended, ok := CompletePartial(tc.text)
			if ok != tc.ok || appended != tc.appended || ok && completed != tc.completed {
				t.Fatalf("CompletePartial(%q) = %q, %v, %v; want %q, %v, %v", tc.text, completed, appended, ok, tc.completed, tc.appended, tc.ok)
			}
		})
	}
}
