// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"testing"

	"github.com/wintermi/sigma"
)

// The continuation baseline must be exactly what the next request replays for
// the reply. Replay IDs are allocated across the whole history, so an earlier
// item ID that matches the reply's fallback ID gives the reply a suffixed ID;
// a baseline numbered from the reply alone kept the bare ID, failed to match,
// and the whole history was resent.
func TestCodexContinuationItemsMatchNextRequestReplay(t *testing.T) {
	t.Parallel()

	model := sigma.Model{ID: "codex-test", Provider: "codex-ids-test", API: sigma.APIOpenAICodexResponses, SupportsTools: true}
	earlierCall := sigma.ToolCallBlock("call_a", "read", map[string]any{})
	// The reply below is message 4 and makes its call without a provider item
	// ID, so its fallback item ID is fc_sigma_4_0; an earlier item already
	// uses that ID.
	earlierCall.ProviderMetadata = map[string]any{"id": "fc_sigma_4_0"}
	req := sigma.Request{
		SystemPrompt: "Be brief.",
		Tools:        []sigma.Tool{{Name: "read", InputSchema: sigma.Schema{"type": "object"}}},
		Messages: []sigma.Message{
			{Role: sigma.RoleAssistant, Provider: model.Provider, API: model.API, Model: model.ID, StopReason: sigma.StopReasonToolCalls, Content: []sigma.ContentBlock{earlierCall}},
			sigma.ToolResult("call_a", "ok"),
			sigma.UserText("read it again"),
		},
	}
	provider := &CodexResponsesProvider{}
	current, err := provider.requestBody(model, req, sigma.Options{})
	if err != nil {
		t.Fatal(err)
	}
	reply := sigma.AssistantMessage{Provider: model.Provider, Model: model.ID, StopReason: sigma.StopReasonToolCalls, Content: []sigma.ContentBlock{sigma.ToolCallBlock("call_b", "read", map[string]any{})}}
	items, ok := decodedJSONItems(codexContinuationItemsForTest(t, provider, model, req, reply))
	if !ok {
		t.Fatal("continuation items did not encode")
	}

	next := req
	next.Messages = append(append([]sigma.Message{}, req.Messages...),
		sigma.Message{Role: sigma.RoleAssistant, Provider: reply.Provider, API: model.API, Model: reply.Model, StopReason: reply.StopReason, Content: reply.Content},
		sigma.ToolResult("call_b", "ok"),
	)
	nextBody, err := provider.requestBody(model, next, sigma.Options{})
	if err != nil {
		t.Fatal(err)
	}
	last, err := decodeCodexWebSocketBody(current)
	if err != nil {
		t.Fatal(err)
	}
	body, err := decodeCodexWebSocketBody(nextBody)
	if err != nil {
		t.Fatal(err)
	}
	delta, ok := codexWebSocketInputDelta(body, &codexWebSocketContinuation{lastRequestBody: last, lastResponseID: "resp_1", lastResponseItems: items})
	if !ok || len(delta) != 1 {
		t.Fatalf("continuation baseline does not match the next request's replay (delta %d items, ok %t)", len(delta), ok)
	}
}

func codexContinuationItemsForTest(t *testing.T, provider *CodexResponsesProvider, model sigma.Model, req sigma.Request, reply sigma.AssistantMessage) []any {
	t.Helper()
	_, replay, err := provider.requestBodyWithReplay(model, req, sigma.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return codexResponsesAssistantInputItems(model, reply, replay, nil)
}
