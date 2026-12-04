// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"context"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

type thinkingSnapshotWriter struct {
	auditWriter
	last *string
}

func (w thinkingSnapshotWriter) Emit(_ context.Context, event sigma.Event) error {
	if event.Kind == sigma.EventKindThinkingDelta {
		*w.last = event.Thinking
	}
	return nil
}

// Each reasoning_summary_text.done event carries one summary part. Before the
// fix it replaced the text accumulated so far, so a stream that ended before
// output_item.done lost every earlier part.
func TestResponsesSummaryPartsAccumulate(t *testing.T) {
	t.Parallel()

	event := func(data string) string { return "data: " + data + "\n\n" }
	tests := []struct {
		name string
		wire string
		want string
	}{
		{
			name: "streamed parts",
			wire: event(`{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","output_index":0,"summary_index":0,"delta":"A"}`) +
				event(`{"type":"response.reasoning_summary_text.done","item_id":"rs_1","output_index":0,"summary_index":0,"text":"A"}`) +
				event(`{"type":"response.reasoning_summary_part.done","item_id":"rs_1","output_index":0,"summary_index":0}`) +
				event(`{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","output_index":0,"summary_index":1,"delta":"B"}`) +
				event(`{"type":"response.reasoning_summary_text.done","item_id":"rs_1","output_index":0,"summary_index":1,"text":"B"}`) +
				event(`{"type":"response.reasoning_summary_part.done","item_id":"rs_1","output_index":0,"summary_index":1}`),
			want: "A\n\nB\n\n",
		},
		{
			name: "second part without deltas",
			wire: event(`{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","output_index":0,"summary_index":0,"delta":"A"}`) +
				event(`{"type":"response.reasoning_summary_text.done","item_id":"rs_1","output_index":0,"summary_index":0,"text":"A"}`) +
				event(`{"type":"response.reasoning_summary_part.done","item_id":"rs_1","output_index":0,"summary_index":0}`) +
				event(`{"type":"response.reasoning_summary_text.done","item_id":"rs_1","output_index":0,"summary_index":1,"text":"B"}`) +
				event(`{"type":"response.reasoning_summary_part.done","item_id":"rs_1","output_index":0,"summary_index":1}`),
			want: "A\n\nB\n\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var last string
			model := sigma.Model{ID: "m", Provider: sigma.ProviderOpenAI, API: sigma.APIOpenAIResponses}
			// The stream ends before the reasoning item completes, so the
			// result is the partial message.
			final, _ := parseResponsesStream(context.Background(), strings.NewReader(tt.wire), thinkingSnapshotWriter{last: &last}, model, responsesStreamOptions{})
			if last != tt.want {
				t.Fatalf("last thinking snapshot = %q, want %q", last, tt.want)
			}
			var thinking string
			for _, block := range final.Content {
				thinking += block.ThinkingText
			}
			if thinking != tt.want {
				t.Fatalf("partial thinking = %q, want %q", thinking, tt.want)
			}
		})
	}
}

// Summary parts that arrive only as done events, with no deltas, are joined
// with the same separator streamed parts get, not run together.
func TestResponsesUnstreamedSummaryPartsAreSeparated(t *testing.T) {
	t.Parallel()

	event := func(data string) string { return "data: " + data + "\n\n" }
	wire := event(`{"type":"response.reasoning_summary_text.done","item_id":"rs_1","output_index":0,"summary_index":0,"text":"A"}`) +
		event(`{"type":"response.reasoning_summary_part.done","item_id":"rs_1","output_index":0,"summary_index":0}`) +
		event(`{"type":"response.reasoning_summary_text.done","item_id":"rs_1","output_index":0,"summary_index":1,"text":"B"}`) +
		event(`{"type":"response.reasoning_summary_part.done","item_id":"rs_1","output_index":0,"summary_index":1}`)
	model := sigma.Model{ID: "m", Provider: sigma.ProviderOpenAI, API: sigma.APIOpenAIResponses}
	final, _ := parseResponsesStream(context.Background(), strings.NewReader(wire), thinkingSnapshotWriter{last: new(string)}, model, responsesStreamOptions{})
	var thinking string
	for _, block := range final.Content {
		thinking += block.ThinkingText
	}
	if thinking != "A\n\nB" {
		t.Fatalf("partial thinking = %q, want %q", thinking, "A\n\nB")
	}
}
