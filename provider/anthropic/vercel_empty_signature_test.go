// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package anthropic

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Models behind Vercel AI Gateway that are not Anthropic's return thinking
// without a signature, and the gateway accepts it back unsigned. Before the
// fix that thinking was replayed as visible text in the model's earlier turn.
func TestVercelGatewayReplaysUnsignedThinkingAsThinking(t *testing.T) {
	t.Parallel()

	model, ok := sigma.DefaultRegistry().Model(sigma.ProviderVercelAIGateway, "openai/gpt-5.5")
	if !ok {
		t.Fatal("vercel-ai-gateway/openai/gpt-5.5 is not in the catalog")
	}
	req := sigma.Request{Messages: []sigma.Message{
		sigma.UserText("hi"),
		{
			Role: sigma.RoleAssistant, Provider: model.Provider, API: model.API, Model: model.ID,
			Content: []sigma.ContentBlock{sigma.Thinking("plan the answer", ""), sigma.Text("hello")},
		},
		sigma.UserText("again"),
	}}
	payload, err := messagesPayload(model, req, sigma.Options{}, anthropicMessagesCompat(model, "https://ai-gateway.vercel.sh/v1", nil))
	if err != nil {
		t.Fatalf("messagesPayload returned error: %v", err)
	}
	assistant := payload["messages"].([]map[string]any)[1]
	first := assistant["content"].([]map[string]any)[0]
	if first["type"] != "thinking" || first["thinking"] != "plan the answer" {
		t.Fatalf("first assistant block = %#v, want the unsigned thinking replayed as thinking", first)
	}
}

// Claude behind the gateway signs its thinking, and Anthropic rejects thinking
// with an empty signature. Its unsigned thinking, as from an interrupted
// stream, must still be replayed as text rather than as unsigned thinking.
func TestVercelGatewayReplaysUnsignedClaudeThinkingAsText(t *testing.T) {
	t.Parallel()

	model, ok := sigma.DefaultRegistry().Model(sigma.ProviderVercelAIGateway, "anthropic/claude-haiku-4.5")
	if !ok {
		t.Fatal("vercel-ai-gateway/anthropic/claude-haiku-4.5 is not in the catalog")
	}
	req := sigma.Request{Messages: []sigma.Message{
		sigma.UserText("hi"),
		{
			Role: sigma.RoleAssistant, Provider: model.Provider, API: model.API, Model: model.ID,
			Content: []sigma.ContentBlock{sigma.Thinking("plan the answer", ""), sigma.Text("hello")},
		},
		sigma.UserText("again"),
	}}
	payload, err := messagesPayload(model, req, sigma.Options{}, anthropicMessagesCompat(model, "https://ai-gateway.vercel.sh/v1", nil))
	if err != nil {
		t.Fatalf("messagesPayload returned error: %v", err)
	}
	assistant := payload["messages"].([]map[string]any)[1]
	for _, block := range assistant["content"].([]map[string]any) {
		if block["type"] == "thinking" {
			t.Fatalf("assistant block = %#v, want unsigned Claude thinking replayed as text", block)
		}
	}
}
