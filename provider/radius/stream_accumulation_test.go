// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package radius

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

// discardWriter accepts events without recording them, so a test measures
// only the parser's own allocation.
type discardWriter struct{}

func (discardWriter) Emit(context.Context, sigma.Event) error                    { return nil }
func (discardWriter) Done(context.Context, sigma.AssistantMessage) error         { return nil }
func (discardWriter) Error(context.Context, error, sigma.AssistantMessage) error { return nil }
func (discardWriter) Close()                                                     {}

// streamRadiusDeltas streams total bytes each of text, thinking, and tool
// arguments in 4-byte deltas, and returns the bytes allocated and the result.
func streamRadiusDeltas(t *testing.T, total int) (uint64, sigma.AssistantMessage) {
	t.Helper()
	var wire strings.Builder
	wire.WriteString("data: {\"type\":\"text_start\",\"contentIndex\":0}\n\n")
	wire.WriteString("data: {\"type\":\"thinking_start\",\"contentIndex\":1}\n\n")
	wire.WriteString("data: {\"type\":\"toolcall_start\",\"contentIndex\":2,\"id\":\"call_1\",\"toolName\":\"write\"}\n\n")
	wire.WriteString("data: {\"type\":\"toolcall_delta\",\"contentIndex\":2,\"delta\":\"{\\\"content\\\":\\\"\"}\n\n")
	for range total / 4 {
		wire.WriteString("data: {\"type\":\"text_delta\",\"contentIndex\":0,\"delta\":\"abcd\"}\n\n")
		wire.WriteString("data: {\"type\":\"thinking_delta\",\"contentIndex\":1,\"delta\":\"efgh\"}\n\n")
		wire.WriteString("data: {\"type\":\"toolcall_delta\",\"contentIndex\":2,\"delta\":\"ijkl\"}\n\n")
	}
	wire.WriteString("data: {\"type\":\"toolcall_delta\",\"contentIndex\":2,\"delta\":\"\\\"}\"}\n\n")
	wire.WriteString("data: {\"type\":\"thinking_end\",\"contentIndex\":1}\n\n")
	wire.WriteString("data: {\"type\":\"toolcall_end\",\"contentIndex\":2}\n\n")
	wire.WriteString("data: {\"type\":\"done\",\"reason\":\"stop\"}\n\n")
	body := wire.String()

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	final, err := parseStream(context.Background(), strings.NewReader(body), discardWriter{}, sigma.Model{ID: "test"})
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatalf("parseStream returned error: %v", err)
	}
	return after.TotalAlloc - before.TotalAlloc, final
}

// Long text, thinking, and tool arguments must cost memory in proportion to
// their length. Before the fix every delta copied the whole block streamed so
// far. The text block never ends, so its deltas must still reach the result.
// Not parallel: it measures process-wide allocation.
func TestParseStreamAccumulatesDeltasLinearly(t *testing.T) {
	small, final := streamRadiusDeltas(t, 64<<10)
	if len(final.Content) != 3 {
		t.Fatalf("content = %d blocks, want text, thinking, and tool call", len(final.Content))
	}
	if got := final.Content[0].Text; got != strings.Repeat("abcd", 16<<10) {
		t.Fatalf("unended text has %d bytes, want the streamed deltas", len(got))
	}
	if got := final.Content[1].ThinkingText; got != strings.Repeat("efgh", 16<<10) {
		t.Fatalf("thinking has %d bytes, want the streamed deltas", len(got))
	}
	arguments, ok := final.Content[2].ToolArguments.(map[string]any)
	if !ok || arguments["content"] != strings.Repeat("ijkl", 16<<10) {
		t.Fatalf("tool arguments = %T, want the streamed object", final.Content[2].ToolArguments)
	}
	large, _ := streamRadiusDeltas(t, 256<<10)
	if ratio := float64(large) / float64(small); ratio > 8 {
		t.Fatalf("4x the deltas allocated %.1fx the memory, want linear growth", ratio)
	}
}
