// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"runtime"
	"strings"
	"testing"
)

// mergeReasoningTextDeltas merges total bytes of reasoning text in 4-byte
// deltas and returns the bytes allocated and the merged details.
func mergeReasoningTextDeltas(total int) (uint64, []any) {
	deltas := make([]any, 0, total/4)
	for range total / 4 {
		deltas = append(deltas, map[string]any{"type": "reasoning.text", "text": "abcd", "id": "r1"})
	}
	var details reasoningDetails
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for _, delta := range deltas {
		details.add(delta)
	}
	merged := details.all()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc, merged
}

// A long OpenRouter reasoning trace arrives as many reasoning_details deltas
// that merge into one detail. Before the fix each delta copied the whole text
// merged so far. Not parallel: it measures process-wide allocation.
func TestReasoningDetailsMergeTextLinearly(t *testing.T) {
	small, merged := mergeReasoningTextDeltas(64 << 10)
	if len(merged) != 1 || merged[0].(map[string]any)["text"] != strings.Repeat("abcd", 16<<10) {
		t.Fatalf("merged details = %d items, want one detail with every delta", len(merged))
	}
	large, _ := mergeReasoningTextDeltas(256 << 10)
	if ratio := float64(large) / float64(small); ratio > 8 {
		t.Fatalf("4x the reasoning text allocated %.1fx the memory, want linear growth", ratio)
	}
}
