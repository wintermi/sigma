// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/provider/openai"
)

// A cached connection the server closed while it was idle is only noticed when
// the next request uses it. Before the fix that request fell back to SSE, and
// the fallback kept the session on SSE; it now retries once on a new
// connection, sending the full input.
func TestCodexResponsesWebSocketRetriesServerClosedConnection(t *testing.T) {
	openai.CloseCodexResponsesWebSocketSessions()
	openai.ResetCodexResponsesWebSocketStatsAll()
	t.Cleanup(openai.CloseCodexResponsesWebSocketSessions)
	t.Cleanup(openai.ResetCodexResponsesWebSocketStatsAll)

	var postCalls atomic.Int32
	var webSocketCalls atomic.Int32
	requests := make(chan map[string]any, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			postCalls.Add(1)
			writeResponsesSSE(t, w, responsesCompletedEvent)
			return
		}
		connection := webSocketCalls.Add(1)
		ws := acceptCodexWebSocket(t, w, r)
		defer ws.Close()
		requests <- ws.readJSON(t)
		if connection == 1 {
			// Answer, then close the socket as an idle server would.
			writeCodexWebSocketTextResponse(t, ws, "resp_1", "msg_1", "txt_1", "first")
			return
		}
		writeCodexWebSocketTextResponse(t, ws, "resp_2", "msg_2", "txt_2", "second")
	}))
	t.Cleanup(server.Close)

	providerID := sigma.ProviderID("codex-responses-ws-server-closed-test")
	model := codexResponsesTestModel(providerID)
	client := codexResponsesTestClient(t, providerID, model, server.URL, codexTokenProvider("codex-oauth-token"))
	sessionID := "server-closed-session"
	options := []sigma.Option{sigma.WithTransport(sigma.TransportWebSocket), sigma.WithSessionID(sessionID)}

	request := sigma.Request{Messages: []sigma.Message{sigma.UserText("one")}}
	first, err := client.Complete(context.Background(), model, request, options...)
	if err != nil {
		t.Fatalf("first Complete returned error: %v", err)
	}
	request.Messages = append(request.Messages,
		sigma.Message{Role: sigma.RoleAssistant, Content: first.Content, Provider: model.Provider, API: model.API, Model: model.ID, StopReason: first.StopReason},
		sigma.UserText("two"),
	)
	second, err := client.Complete(context.Background(), model, request, options...)
	if err != nil {
		t.Fatalf("second Complete returned error: %v", err)
	}
	if got, want := second.Content[0].Text, "second"; got != want {
		t.Fatalf("second text = %q, want %q", got, want)
	}

	_ = receiveMap(t, requests)
	retried := receiveMap(t, requests)
	if _, ok := retried["previous_response_id"]; ok {
		t.Fatalf("retried request = %v, want the full input on the new connection", retried["previous_response_id"])
	}
	if got, want := webSocketCalls.Load(), int32(2); got != want {
		t.Fatalf("WebSocket connections = %d, want %d", got, want)
	}
	if got := postCalls.Load(); got != 0 {
		t.Fatalf("SSE fallback POSTs = %d, want 0", got)
	}
	stats, ok := openai.CodexResponsesWebSocketStats(sessionID)
	if !ok {
		t.Fatal("CodexResponsesWebSocketStats returned ok=false")
	}
	if stats.WebSocketFallbackActive || stats.SSEFallbacks != 0 {
		t.Fatalf("stats = %+v, want no SSE fallback", stats)
	}
}
