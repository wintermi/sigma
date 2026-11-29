// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/provider/openai"
)

// OpenAI's output_text parts carry no ID, so a replayed reply's text parts get
// IDs from their position in the conversation. Before the fix the continuation
// baseline numbered the reply as the first message, so a reply after any
// earlier message never matched its replay, and every turn resent the whole
// history. A reply cut off by the output limit replays as incomplete, which
// the baseline must match too, and the system prompt Codex sends as a leading
// developer message counts as a message.
//
// Not parallel: Codex WebSocket sessions and stats are process-wide.
func TestCodexResponsesWebSocketContinuesAfterTextWithoutPartIDs(t *testing.T) {
	for _, tt := range []struct {
		name     string
		terminal map[string]any
	}{
		{name: "completed", terminal: map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp_1", "status": "completed"}}},
		{name: "max tokens", terminal: map[string]any{"type": "response.incomplete", "response": map[string]any{
			"id":                 "resp_1",
			"status":             "incomplete",
			"incomplete_details": map[string]any{"reason": "max_output_tokens"},
		}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			openai.CloseCodexResponsesWebSocketSessions()
			openai.ResetCodexResponsesWebSocketStatsAll()
			t.Cleanup(openai.CloseCodexResponsesWebSocketSessions)
			t.Cleanup(openai.ResetCodexResponsesWebSocketStatsAll)

			requests := make(chan map[string]any, 2)
			server := newCodexWebSocketTestServer(t, func(_ *http.Request, ws *codexWebSocketTestConn) {
				requests <- ws.readJSON(t)
				ws.writeJSON(t, map[string]any{
					"type": "response.output_item.added", "response_id": "resp_1", "output_index": 0,
					"item": map[string]any{"type": "message", "id": "msg_1", "role": "assistant", "content": []any{}},
				})
				ws.writeJSON(t, map[string]any{
					"type": "response.output_text.delta", "response_id": "resp_1", "item_id": "msg_1", "output_index": 0, "delta": "First",
				})
				ws.writeJSON(t, tt.terminal)
				requests <- ws.readJSON(t)
				writeCodexWebSocketTextResponse(t, ws, "resp_2", "msg_2", "txt_2", "Second")
			})
			t.Cleanup(server.Close)

			providerID := sigma.ProviderID("codex-responses-ws-part-ids-test")
			model := codexResponsesTestModel(providerID)
			client := codexResponsesTestClient(t, providerID, model, server.URL, codexTokenProvider("codex-oauth-token"))
			opts := []sigma.Option{sigma.WithTransport(sigma.TransportWebSocket), sigma.WithSessionID("part-ids-session")}

			// Codex sends the system prompt as a leading developer message,
			// which shifts every replayed message by one.
			const systemPrompt = "Be brief."
			// An earlier exchange puts the reply after the first message.
			history := []sigma.Message{
				sigma.UserText("earlier"),
				{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.Text("earlier reply")}, Provider: providerID, API: model.API, Model: model.ID, StopReason: sigma.StopReasonEndTurn},
				sigma.UserText("first"),
			}
			first, err := client.Complete(context.Background(), model, sigma.Request{SystemPrompt: systemPrompt, Messages: history}, opts...)
			if err != nil {
				t.Fatalf("first Complete returned error: %v", err)
			}
			assistant := sigma.Message{Role: sigma.RoleAssistant, Content: first.Content, Provider: first.Provider, API: model.API, Model: first.Model, StopReason: first.StopReason}
			next := append(append([]sigma.Message{}, history...), assistant, sigma.UserText("second"))
			if _, err := client.Complete(context.Background(), model, sigma.Request{SystemPrompt: systemPrompt, Messages: next}, opts...); err != nil {
				t.Fatalf("second Complete returned error: %v", err)
			}

			_ = receiveMap(t, requests)
			second := receiveMap(t, requests)
			if got, want := second["previous_response_id"], "resp_1"; got != want {
				t.Fatalf("previous response id = %v, want %v", got, want)
			}
			if input, _ := second["input"].([]any); len(input) != 1 {
				t.Fatalf("second input = %d items, want the delta of 1", len(input))
			}
		})
	}
}
