// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package base64data

import (
	"encoding/base64"
	"strings"
	"testing"
)

func BenchmarkValidate(b *testing.B) {
	raw := make([]byte, 3<<20)
	for i := range raw {
		raw[i] = byte(i * 7)
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	// MIME-style base64 wraps lines at 76 characters.
	var wrapped strings.Builder
	for start := 0; start < len(encoded); start += 76 {
		wrapped.WriteString(encoded[start:min(start+76, len(encoded))])
		wrapped.WriteString("\r\n")
	}
	for _, input := range []struct{ name, data string }{{"4MiB", encoded}, {"4MiB-wrapped", wrapped.String()}} {
		b.Run(input.name, func(b *testing.B) {
			b.SetBytes(int64(len(input.data)))
			for b.Loop() {
				if err := Validate(input.data); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
