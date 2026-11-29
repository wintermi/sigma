// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

// An optional string, as Pydantic writes Optional[str], fails its null branch
// on every string value.
func BenchmarkValidateToolCallOptionalString(b *testing.B) {
	tools := []sigma.Tool{{
		Name: "write",
		InputSchema: sigma.Schema{
			"type":     "object",
			"required": []any{"path"},
			"properties": map[string]any{
				"path":    map[string]any{"type": "string"},
				"content": map[string]any{"anyOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "null"}}},
			},
		},
	}}
	for _, size := range []struct {
		name  string
		bytes int
	}{{"1KiB", 1 << 10}, {"64KiB", 64 << 10}, {"1MiB", 1 << 20}} {
		call := sigma.ToolCall{Name: "write", Arguments: map[string]any{"path": "a.txt", "content": strings.Repeat("x", size.bytes)}}
		b.Run(size.name, func(b *testing.B) {
			b.SetBytes(int64(size.bytes))
			for b.Loop() {
				if _, err := sigma.ValidateToolCall(tools, call); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
