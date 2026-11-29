// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"testing"

	"github.com/wintermi/sigma"
)

// With thinking display omitted, Claude streams signed thinking with no text.
// Claude requires that block back before the tool use it led to, so dropping
// it fails the next request in a tool loop.
func TestClaudeReplaysSignedThinkingWithoutText(t *testing.T) {
	t.Parallel()

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	model.ID = "anthropic.claude-sonnet-4-5-20250929-v1:0"
	payload, err := conversePayload(model, sigma.Request{Messages: []sigma.Message{
		sigma.UserText("read it"),
		{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{
			sigma.Thinking("", "signed"),
			sigma.ToolCallBlock("call_1", "read", map[string]any{}),
		}},
		sigma.ToolResult("call_1", "ok"),
	}}, sigma.Options{}, Config{})
	if err != nil {
		t.Fatalf("conversePayload returned error: %v", err)
	}
	content := payload.Messages[1].Content
	if len(content) != 2 || content[0].Type != converseBlockReasoning || content[0].Reasoning == nil {
		t.Fatalf("assistant content = %#v, want signed reasoning before the tool use", content)
	}
	if got, want := content[0].Reasoning.Signature, "signed"; got != want {
		t.Fatalf("reasoning signature = %q, want %q", got, want)
	}
}

// Other models get no signatures, so empty thinking has nothing to replay.
func TestNonClaudeSkipsThinkingWithoutText(t *testing.T) {
	t.Parallel()

	payload, err := conversePayload(bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Request{Messages: []sigma.Message{
		sigma.UserText("hi"),
		{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.Thinking("", "signed"), sigma.Text("hello")}},
		sigma.UserText("again"),
	}}, sigma.Options{}, Config{})
	if err != nil {
		t.Fatalf("conversePayload returned error: %v", err)
	}
	if content := payload.Messages[1].Content; len(content) != 1 || content[0].Type != converseBlockText {
		t.Fatalf("assistant content = %#v, want only the text", content)
	}
}
