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

// Claude rejects temperature with thinking enabled, as the direct Messages
// adapter accounts for by not sending it.
func TestClaudeThinkingOmitsTemperature(t *testing.T) {
	t.Parallel()

	temperature := 0.2
	maxTokens := 16000
	claude := bedrockTestModel(sigma.ProviderAmazonBedrock)
	claude.ID = "anthropic.claude-sonnet-4-5-20250929-v1:0"
	for _, tt := range []struct {
		name            string
		model           sigma.Model
		level           sigma.ThinkingLevel
		wantTemperature bool
	}{
		{name: "claude thinking", model: claude, level: sigma.ThinkingLevelHigh},
		{name: "claude without thinking", model: claude, wantTemperature: true},
		{name: "claude thinking off", model: claude, level: sigma.ThinkingLevelOff, wantTemperature: true},
		{name: "other model", model: bedrockTestModel(sigma.ProviderAmazonBedrock), level: sigma.ThinkingLevelHigh, wantTemperature: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			opts := sigma.Options{Temperature: &temperature, MaxTokens: &maxTokens, ReasoningLevel: tt.level}
			payload, err := conversePayload(tt.model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}, opts, Config{})
			if err != nil {
				t.Fatalf("conversePayload returned error: %v", err)
			}
			got := payload.InferenceConfig != nil && payload.InferenceConfig.Temperature != nil
			if got != tt.wantTemperature {
				t.Fatalf("temperature sent = %t, want %t (thinking fields %#v)", got, tt.wantTemperature, payload.AdditionalModelRequestFields)
			}
		})
	}
}

// While thinking, Claude accepts top_p only from 0.95 to 1, so a lower value
// is left out and a value in range is kept.
func TestClaudeThinkingOmitsTopPBelowMinimum(t *testing.T) {
	t.Parallel()

	maxTokens := 16000
	claude := bedrockTestModel(sigma.ProviderAmazonBedrock)
	claude.ID = "anthropic.claude-sonnet-4-5-20250929-v1:0"
	for _, tt := range []struct {
		name  string
		topP  float64
		level sigma.ThinkingLevel
		want  bool
	}{
		{name: "below minimum while thinking", topP: 0.9, level: sigma.ThinkingLevelHigh},
		{name: "in range while thinking", topP: 0.95, level: sigma.ThinkingLevelHigh, want: true},
		{name: "below minimum without thinking", topP: 0.9, want: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			topP := tt.topP
			opts := sigma.Options{MaxTokens: &maxTokens, ReasoningLevel: tt.level, BedrockOptions: &sigma.BedrockOptions{TopP: &topP}}
			payload, err := conversePayload(claude, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}, opts, Config{})
			if err != nil {
				t.Fatalf("conversePayload returned error: %v", err)
			}
			got := payload.InferenceConfig != nil && payload.InferenceConfig.TopP != nil
			if got != tt.want {
				t.Fatalf("topP sent = %t, want %t", got, tt.want)
			}
		})
	}
}
