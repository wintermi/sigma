// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package embeddingwire

import (
	"math"
	"testing"
)

// The fast path must accept only what the JSON decoder accepts, with the same
// values; everything else falls back to the JSON decoder and its errors.
func FuzzDecodeMatchesJSONDecoder(f *testing.F) {
	for _, seed := range []string{
		`[1,2,3]`, ` [ 1 , -2.5e-3 , 0 ] `, "\t[1]\n", `[-0.0e-0]`, `[1E+2]`, `[3.4028234e38]`,
		`[01]`, `[+1]`, `[.5]`, `[1.]`, `[0x10]`, `[1e]`, `[-]`, `[1,]`, `[,1]`, `[1 2]`, `[1]x`,
		"\f[1]", "[1] ", `[NaN]`, `[Infinity]`, `[1e39]`, `[1e-50]`, `[]`, `null`, `[null]`, `["1"]`, `[[1]]`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		want, wantErr := decodeJSON(raw)
		if fast, ok := decodeNumberArray(raw); ok {
			if wantErr != nil {
				t.Fatalf("fast path accepted %q, JSON decoder rejected it: %v", raw, wantErr)
			}
			if len(fast) != len(want) {
				t.Fatalf("fast path decoded %d values from %q, want %d", len(fast), raw, len(want))
			}
			for i := range fast {
				if math.Float32bits(fast[i]) != math.Float32bits(want[i]) {
					t.Fatalf("element %d of %q = %v, want %v", i, raw, fast[i], want[i])
				}
			}
		}
		got, err := Decode(raw)
		if (err == nil) != (wantErr == nil) || len(got) != len(want) {
			t.Fatalf("Decode(%q) = %v, %v; want %v, %v", raw, got, err, want, wantErr)
		}
	})
}
