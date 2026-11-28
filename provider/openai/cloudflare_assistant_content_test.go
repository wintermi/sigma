// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"testing"

	"github.com/wintermi/sigma"
)

// These Cloudflare Workers AI models reject an assistant turn with only tool
// calls unless it carries string content. Before the fix the catalog rows did
// not require it, so the replayed turn was sent without content and rejected.
func TestCloudflareWorkersAIToolCallTurnsCarryContent(t *testing.T) {
	t.Parallel()

	for _, id := range []sigma.ModelID{
		"@cf/ibm-granite/granite-4.0-h-micro",
		"@cf/meta/llama-3.3-70b-instruct-fp8-fast",
		"@cf/openai/gpt-oss-120b",
		"@cf/openai/gpt-oss-20b",
	} {
		t.Run(string(id), func(t *testing.T) {
			t.Parallel()

			model, ok := sigma.DefaultRegistry().Model(sigma.ProviderCloudflareWorkersAI, id)
			if !ok {
				t.Fatal("model is not in the catalog")
			}
			call := sigma.ContentBlock{Type: sigma.ContentBlockToolCall, ToolCallID: "call_1", ToolName: "read", ToolArguments: map[string]any{}}
			req := sigma.Request{
				Messages: []sigma.Message{
					sigma.UserText("hi"),
					{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{call}},
					sigma.ToolResult("call_1", "ok"),
				},
				Tools: []sigma.Tool{{Name: "read", InputSchema: sigma.Schema{"type": "object"}}},
			}
			payload, err := chatCompletionsPayload(model, req, sigma.Options{}, openAICompletionsCompat(model, ""))
			if err != nil {
				t.Fatalf("chatCompletionsPayload returned error: %v", err)
			}
			assistant := payload["messages"].([]map[string]any)[1]
			if got, ok := assistant["content"].(string); !ok || got != "" {
				t.Fatalf("assistant content = %#v, want an empty string", assistant["content"])
			}
		})
	}
}
