// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

type discardStreamWriter struct{}

func (discardStreamWriter) Emit(context.Context, sigma.Event) error { return nil }

func (discardStreamWriter) Done(context.Context, sigma.AssistantMessage) error { return nil }

func (discardStreamWriter) Error(context.Context, error, sigma.AssistantMessage) error { return nil }
func (discardStreamWriter) Close()                                                     {}

// streamCustomToolInput streams total bytes of grammar tool input in 20-byte
// deltas and returns the bytes allocated and the final arguments.
func streamCustomToolInput(t *testing.T, total int) (uint64, string) {
	t.Helper()
	ctx := context.Background()
	parser := newResponsesStreamParser(discardStreamWriter{}, sigma.Model{Provider: sigma.ProviderOpenAI, ID: "gpt-test", API: sigma.APIOpenAIResponses},
		responsesStreamOptions{grammarToolInputProperties: map[string]string{"parse": "input"}})
	send := func(event map[string]any) {
		data, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parser.handleEventData(ctx, "", string(data)); err != nil {
			t.Fatalf("handleEventData returned error: %v", err)
		}
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	send(map[string]any{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "custom_tool_call", "call_id": "call_1", "name": "parse", "input": ""}})
	delta := strings.Repeat("a", 20)
	for range total / len(delta) {
		send(map[string]any{"type": "response.custom_tool_call_input.delta", "output_index": 0, "delta": delta})
	}
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc, parser.toolCallState(0).ArgumentsText()
}

// Streaming grammar tool input must cost time and memory in proportion to its
// size. Before the fix each delta rebuilt and re-scanned the whole input so
// far, so four times the input allocated about sixteen times the memory.
// Not parallel: it measures process-wide allocation.
func TestCustomToolInputStreamingIsLinear(t *testing.T) {
	small, arguments := streamCustomToolInput(t, 100_000)
	if want := `{"input":"` + strings.Repeat("a", 100_000); arguments != want {
		t.Fatalf("arguments have %d bytes, want the streamed input", len(arguments))
	}
	large, _ := streamCustomToolInput(t, 400_000)
	if ratio := float64(large) / float64(small); ratio > 8 {
		t.Fatalf("4x the input allocated %.1fx the memory, want linear growth", ratio)
	}
}
