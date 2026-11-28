// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/wintermi/sigma"
)

// GitHub Copilot keeps a model's reasoning state between turns in an opaque
// reasoning_opaque value that must be sent back with the reasoning. Before the
// fix it was dropped, so the model lost its reasoning state, and a value that
// arrived without reasoning text left no thinking block at all.
func TestCompletionsReplaysCopilotReasoningOpaque(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		chunks     []string
		wantText   any
		wantOpaque string
	}{
		{
			// Copilot sends one value per reasoning segment; the latest is
			// replayed with the concatenated text.
			name: "with reasoning text",
			chunks: []string{
				`{"id":"c","choices":[{"index":0,"delta":{"reasoning_text":"plan ","reasoning_opaque":"opaque-1"},"finish_reason":null}]}`,
				`{"id":"c","choices":[{"index":0,"delta":{"reasoning_text":"the call","reasoning_opaque":"opaque-2"},"finish_reason":null}]}`,
			},
			wantText:   "plan the call",
			wantOpaque: "opaque-2",
		},
		{
			name: "without reasoning text",
			chunks: []string{
				`{"id":"c","choices":[{"index":0,"delta":{"reasoning_opaque":"opaque-only"},"finish_reason":null}]}`,
			},
			wantOpaque: "opaque-only",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var calls atomic.Int32
			requests := make(chan capturedRequest, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 2 {
					captureRequest(t, requests, r)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				chunks := append(append([]string(nil), tt.chunks...),
					`{"id":"c","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"read","arguments":"{}"}}]},"finish_reason":null}]}`,
					`{"id":"c","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
				)
				for _, chunk := range chunks {
					_, _ = io.WriteString(w, "data: "+chunk+"\n\n")
				}
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
			}))
			t.Cleanup(server.Close)

			providerID := sigma.ProviderID("completions-reasoning-opaque-test")
			model := openAITestModel(providerID)
			client := openAITestClient(t, providerID, model, server.URL)
			req := sigma.Request{
				Messages: []sigma.Message{sigma.UserText("hi")},
				Tools:    []sigma.Tool{{Name: "read", InputSchema: sigma.Schema{"type": "object"}}},
			}
			first, err := client.Complete(context.Background(), model, req)
			if err != nil {
				t.Fatalf("first Complete returned error: %v", err)
			}
			replayed := sigma.Message{Role: sigma.RoleAssistant, Content: first.Content, Provider: model.Provider, API: model.API, Model: model.ID, StopReason: first.StopReason}
			if _, err := sigma.MarshalRequest(sigma.Request{Messages: []sigma.Message{sigma.UserText("hi"), replayed}}); err != nil {
				t.Fatalf("final with opaque reasoning does not persist: %v", err)
			}

			req.Messages = append(req.Messages, replayed, sigma.ToolResult("call_a", "ok"))
			_, _ = client.Complete(context.Background(), model, req)

			messages := decodeResponsesPayload(t, receiveRequest(t, requests).Body)["messages"].([]any)
			assistant := messages[1].(map[string]any)
			if got := assistant["reasoning_opaque"]; got != tt.wantOpaque {
				t.Fatalf("replayed assistant = %#v, want reasoning_opaque %q", assistant, tt.wantOpaque)
			}
			if got := assistant["reasoning_text"]; got != tt.wantText {
				t.Fatalf("replayed reasoning_text = %#v, want %#v", got, tt.wantText)
			}
		})
	}
}

// Another model's opaque reasoning state is not sent to a different model.
func TestCompletionsDoesNotReplayForeignReasoningOpaque(t *testing.T) {
	t.Parallel()

	requests := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captureRequest(t, requests, r)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"id":"c","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)

	providerID := sigma.ProviderID("completions-reasoning-opaque-foreign-test")
	model := openAITestModel(providerID)
	client := openAITestClient(t, providerID, model, server.URL)
	thinking := sigma.Thinking("plan", "")
	thinking.ProviderSignature = "opaque-other"
	_, _ = client.Complete(context.Background(), model, sigma.Request{Messages: []sigma.Message{
		sigma.UserText("hi"),
		{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{thinking, sigma.Text("answer")}, Provider: model.Provider, API: model.API, Model: "other-model"},
		sigma.UserText("again"),
	}})

	messages := decodeResponsesPayload(t, receiveRequest(t, requests).Body)["messages"].([]any)
	if got, ok := messages[1].(map[string]any)["reasoning_opaque"]; ok {
		t.Fatalf("foreign reasoning_opaque replayed: %#v", got)
	}
}
