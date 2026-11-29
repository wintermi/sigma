// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package streamblocks

import (
	"strings"
	"testing"
)

// BenchmarkToolCallStreamArguments streams tool arguments in 16-byte deltas,
// as parsers do, and builds the final tool call.
func BenchmarkToolCallStreamArguments(b *testing.B) {
	for _, size := range []struct {
		name  string
		bytes int
	}{{"1KiB", 1 << 10}, {"16KiB", 16 << 10}, {"256KiB", 256 << 10}} {
		raw := `{"path":"main.go","content":"` + strings.Repeat("x", size.bytes) + `"}`
		b.Run(size.name, func(b *testing.B) {
			b.SetBytes(int64(len(raw)))
			for b.Loop() {
				var call ToolCall
				for offset := 0; offset < len(raw); offset += 16 {
					delta := raw[offset:min(offset+16, len(raw))]
					call.AppendArguments(delta)
					_ = call.Partial(delta, ToolPartialArgumentsText)
				}
				_ = call.ToolCall()
			}
		})
	}
}
