// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package anthropic_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

const emptyReplyEvent = `data: {"type":"message_start","message":{"id":"msg_empty","type":"message","role":"assistant","model":"claude-test","content":[]}}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":1,"output_tokens":0}}

data: {"type":"message_stop"}
`

// An empty reply converts to no message, so the thread continues after the
// messages that were sent. Before the fix the reply was recorded against the
// earlier assistant turn, so the next request resent the previous user turn
// and the server thread held two consecutive user turns.
func TestMessageThreadsContinueAfterAnEmptyReply(t *testing.T) {
	t.Parallel()

	server := &threadServer{responses: []func(http.ResponseWriter){
		func(w http.ResponseWriter) { writeMessagesSSE(t, w, completedEvent) },
		func(w http.ResponseWriter) { writeMessagesSSE(t, w, emptyReplyEvent) },
	}}
	httpServer := httptest.NewServer(server.handler(t))
	t.Cleanup(httpServer.Close)
	model := threadTestModel("anthropic-threads-empty", true)
	client := anthropicTestClient(t, model.Provider, model, httpServer.URL)
	session := "threads-empty-reply"
	t.Cleanup(func() { _ = sigma.CleanupSessionResources(session) })
	opts := []sigma.Option{sigma.WithSessionID(session), sigma.WithCacheRetention(sigma.CacheRetentionShort)}

	req := sigma.Request{SystemPrompt: "Be brief.", Messages: []sigma.Message{sigma.UserText("first")}}
	for _, next := range []string{"second", "third"} {
		final, err := client.Complete(context.Background(), model, req, opts...)
		if err != nil {
			t.Fatalf("turn before %q: %v", next, err)
		}
		req.Messages = append(req.Messages, sigma.Message{
			Role: sigma.RoleAssistant, Content: final.Content, Provider: final.Provider, API: model.API,
			Model: final.Model, StopReason: final.StopReason,
		}, sigma.UserText(next))
	}
	if _, err := client.Complete(context.Background(), model, req, opts...); err != nil {
		t.Fatalf("third turn: %v", err)
	}

	third := server.bodies[2]
	if thread := threadField(third); thread["type"] != "continue" || thread["previous_message_id"] != "msg_empty" {
		t.Fatalf("third thread = %#v, want continue from msg_empty", thread)
	}
	messages, _ := third["messages"].([]any)
	if len(messages) != 1 || !strings.Contains(mustJSON(t, messages[0]), "third") {
		t.Fatalf("continue messages = %s, want only the new user message", mustJSON(t, messages))
	}
}
