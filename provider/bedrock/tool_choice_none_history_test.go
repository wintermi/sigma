// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Bedrock rejects toolUse and toolResult blocks without a toolConfig, and has
// no "none" tool choice. Before the fix ToolChoice none dropped the toolConfig
// even when the history had tool turns, so ending a tool loop with a forced
// text answer failed; the replayed tools' specs are now sent without a choice.
func TestBedrockToolChoiceNoneKeepsToolConfigForToolHistory(t *testing.T) {
	t.Parallel()

	payload, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		sigma.Request{
			Messages: []sigma.Message{
				sigma.UserText("look it up"),
				{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{{Type: sigma.ContentBlockToolCall, ToolCallID: "call_1", ToolName: "lookup", ToolArguments: map[string]any{}}}},
				sigma.ToolResult("call_1", "found"),
			},
			Tools: []sigma.Tool{{Name: "lookup", InputSchema: sigma.Schema{"type": "object"}}},
		},
		sigma.Options{ToolChoice: sigma.ToolChoiceNone},
		Config{ModelID: "model"},
	)
	if err != nil {
		t.Fatalf("conversePayload returned error: %v", err)
	}
	if len(payload.Tools) == 0 {
		t.Fatal("tool config omitted for a history with tool turns")
	}
	if payload.ToolChoice != nil {
		t.Fatalf("tool choice = %+v, want none sent", payload.ToolChoice)
	}
}
