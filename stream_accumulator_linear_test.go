// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

// streamFullTextDeltas emits total bytes of text in 20-byte deltas that each
// carry the full text so far, as parsers send it, and returns the bytes
// allocated and the final text.
func streamFullTextDeltas(t *testing.T, total int) (uint64, string) {
	t.Helper()
	ctx := context.Background()
	stream, writer := sigma.NewStream(ctx)
	defer stream.Close()
	done := make(chan struct{})
	var last sigma.AssistantMessage
	go func() {
		defer close(done)
		for event := range stream.Events() {
			if event.PartialMessage != nil {
				last = *event.PartialMessage
			}
		}
	}()
	full := strings.Repeat("a", total)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	index := 0
	if err := writer.Emit(ctx, sigma.Event{Kind: sigma.EventKindTextStart, ContentIndex: &index}); err != nil {
		t.Fatal(err)
	}
	for end := 20; end <= total; end += 20 {
		if err := writer.Emit(ctx, sigma.Event{Kind: sigma.EventKindTextDelta, ContentIndex: &index, DeltaText: full[end-20 : end], Text: full[:end]}); err != nil {
			t.Fatal(err)
		}
	}
	runtime.ReadMemStats(&after)
	// A delta-only event after full-text events still appends.
	if err := writer.Emit(ctx, sigma.Event{Kind: sigma.EventKindTextDelta, ContentIndex: &index, DeltaText: "!"}); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	<-done
	if len(last.Content) == 0 {
		return after.TotalAlloc - before.TotalAlloc, ""
	}
	return after.TotalAlloc - before.TotalAlloc, last.Content[0].Text
}

// Keeping a stream's partial message must cost memory in proportion to its
// text. Before the fix each event that carried the full text copied it into
// the accumulator, so long text, thinking, and tool-call arguments allocated
// quadratically. Not parallel: it measures process-wide allocation.
func TestStreamAccumulatorKeepsFullTextWithoutCopying(t *testing.T) {
	small, text := streamFullTextDeltas(t, 100_000)
	if want := strings.Repeat("a", 100_000) + "!"; text != want {
		t.Fatalf("partial text has %d bytes, want the streamed text and the final delta", len(text))
	}
	large, _ := streamFullTextDeltas(t, 400_000)
	if ratio := float64(large) / float64(small); ratio > 8 {
		t.Fatalf("4x the text allocated %.1fx the memory, want linear growth", ratio)
	}
}
