// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import "testing"

// Validation checks a schema pattern once per string value on every pass.
// Before the fix each check compiled the pattern again, so an array of
// strings compiled it once per item. Compile results, including annotations
// and malformed patterns, must be reused unchanged.
func TestCompileSchemaPatternReusesCompiledPatterns(t *testing.T) {
	t.Parallel()

	first, err := compileSchemaPattern(`^item-A[0-9]+$`)
	if err != nil || first == nil {
		t.Fatalf("compileSchemaPattern = %v, %v, want a regexp", first, err)
	}
	second, err := compileSchemaPattern(`^item-A[0-9]+$`)
	if err != nil || second != first {
		t.Fatal("compileSchemaPattern compiled a cached pattern again")
	}
	if !second.MatchString("item-A42") {
		t.Fatal("cached pattern does not match its \\u escape")
	}

	for range 2 {
		if re, err := compileSchemaPattern(`^(?=lookahead)`); re != nil || err != nil {
			t.Fatalf("unsupported pattern = %v, %v, want an annotation", re, err)
		}
		if _, err := compileSchemaPattern(`[unclosed`); err == nil {
			t.Fatal("malformed pattern compiled without error")
		}
	}
}
