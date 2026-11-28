// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"fmt"
	"strings"
	"testing"
)

// codexContinuationFixture returns a session entry whose last request had
// turns input items and a reply, and the next request, which adds one item.
func codexContinuationFixture(t *testing.T, turns int) (*codexWebSocketSessionEntry, map[string]any) {
	t.Helper()
	items := make([]string, 0, turns+2)
	for i := range turns {
		items = append(items, fmt.Sprintf(`{"type":"message","role":"user","content":[{"type":"input_text","text":"turn %d"}]}`, i))
	}
	last, err := decodeCodexWebSocketBody([]byte(`{"model":"m","tools":[{"type":"function","name":"read"}],"input":[` + strings.Join(items, ",") + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	reply := `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"reply"}]}`
	replyItems, ok := decodedJSONItems([]any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "reply"}}}})
	if !ok {
		t.Fatal("reply items did not encode")
	}
	items = append(items, reply, `{"type":"message","role":"user","content":[{"type":"input_text","text":"next"}]}`)
	next, err := decodeCodexWebSocketBody([]byte(`{"model":"m","tools":[{"type":"function","name":"read"}],"input":[` + strings.Join(items, ",") + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	return &codexWebSocketSessionEntry{continuation: &codexWebSocketContinuation{lastRequestBody: last, lastResponseID: "resp_1", lastResponseItems: replyItems}}, next
}

// Each WebSocket turn checks that the history matches the previous request.
// Before the fix the check deep-copied and encoded the whole history several
// times, so its cost grew with the conversation. Not parallel: AllocsPerRun
// measures process-wide allocation.
func TestCodexWebSocketContinuationCheckDoesNotCopyHistory(t *testing.T) {
	allocs := make(map[int]float64)
	for _, turns := range []int{10, 1000} {
		entry, next := codexContinuationFixture(t, turns)
		var body map[string]any
		allocs[turns] = testing.AllocsPerRun(5, func() {
			body = cachedCodexWebSocketRequestBody(entry, next)
		})
		delta, _ := body["input"].([]any)
		if body["previous_response_id"] != "resp_1" || len(delta) != 1 {
			t.Fatalf("%d turns: body = previous %v with %d input items, want the continuation with one new item", turns, body["previous_response_id"], len(delta))
		}
	}
	if allocs[1000] > allocs[10]+50 {
		t.Fatalf("continuation check made %.0f allocations for 1000 turns and %.0f for 10, want no growth with history", allocs[1000], allocs[10])
	}
}
