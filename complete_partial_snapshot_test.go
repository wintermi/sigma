// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"context"
	"fmt"
	"runtime"
	"testing"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/sigmatest"
)

// completeWithBlocks runs Complete over a stream that opens blocks tool calls
// and then streams 2,000 text deltas, and returns the bytes allocated.
func completeWithBlocks(t *testing.T, blocks int) uint64 {
	t.Helper()
	events := make([]sigma.Event, 0, blocks+2_001)
	for i := range blocks {
		index := i
		events = append(events, sigma.Event{Kind: sigma.EventKindToolCallStart, ContentIndex: &index, PartialToolCall: &sigma.PartialToolCall{ID: fmt.Sprintf("call_%d", i), Name: "read"}})
	}
	text := blocks
	events = append(events, sigma.Event{Kind: sigma.EventKindTextStart, ContentIndex: &text})
	for range 2_000 {
		events = append(events, sigma.Event{Kind: sigma.EventKindTextDelta, ContentIndex: &text, DeltaText: "a"})
	}
	provider := sigmatest.NewFauxProvider(sigmatest.Script{Events: events, Final: sigma.AssistantMessage{Content: []sigma.ContentBlock{sigma.Text("done")}}})
	registry, err := sigmatest.Registry(provider)
	if err != nil {
		t.Fatal(err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	final, err := client.Complete(context.Background(), sigmatest.TextModel(), sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}})
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}
	if len(final.Content) != 1 || final.Content[0].Text != "done" {
		t.Fatalf("final content = %#v, want the terminal message", final.Content)
	}
	return after.TotalAlloc - before.TotalAlloc
}

// Complete reads only the terminal event, but every event used to carry a
// fresh snapshot of the whole partial message, so a turn with many blocks
// allocated in proportion to events times blocks. Not parallel: it measures
// process-wide allocation.
func TestCompleteDoesNotSnapshotEachEvent(t *testing.T) {
	few := completeWithBlocks(t, 4)
	many := completeWithBlocks(t, 64)
	if ratio := float64(many) / float64(few); ratio > 4 {
		t.Fatalf("16x the blocks allocated %.1fx the memory, want no per-event snapshots", ratio)
	}
}
