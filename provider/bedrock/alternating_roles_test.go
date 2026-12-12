// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Converse requires user and assistant turns to alternate. A dropped blank
// assistant turn, or a user message after tool results, merges into the
// previous turn of the same role instead of leaving two in a row.
func TestConverseMergesConsecutiveTurnsOfOneRole(t *testing.T) {
	t.Parallel()

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	req := sigma.Request{Messages: []sigma.Message{
		sigma.UserText("first"),
		{Role: sigma.RoleAssistant, StopReason: sigma.StopReasonAborted, Content: []sigma.ContentBlock{sigma.Text("  ")}},
		sigma.UserText("second"),
		{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.ToolCallBlock("call_1", "lookup", map[string]any{})}},
		sigma.ToolResult("call_1", "done"),
		sigma.UserText("third"),
	}}
	payload, err := conversePayload(model, req, sigma.Options{}, Config{Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	roles := make([]string, len(payload.Messages))
	for index, message := range payload.Messages {
		roles[index] = message.Role
		if index > 0 && message.Role == payload.Messages[index-1].Role {
			t.Fatalf("messages %d and %d are both %s: %+v", index-1, index, message.Role, payload.Messages)
		}
	}
	if len(roles) != 3 {
		t.Fatalf("roles = %v, want user, assistant, user", roles)
	}
	first, last := payload.Messages[0].Content, payload.Messages[2].Content
	if len(first) != 2 || first[0].Text != "first" || first[1].Text != "second" {
		t.Fatalf("first user turn = %+v, want both user texts", first)
	}
	if len(last) < 2 || last[0].ToolResult == nil || last[len(last)-1].Text != "third" {
		t.Fatalf("last user turn = %+v, want the tool result then the text", last)
	}
}

func TestConverseGroupsDelayedToolResultsWithTheirCalls(t *testing.T) {
	t.Parallel()
	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	req := sigma.Request{Messages: []sigma.Message{
		{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.ToolCallBlock("call_a", "lookup", map[string]any{})}},
		sigma.UserText("next question"),
		{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.ToolCallBlock("call_b", "read", map[string]any{})}},
		sigma.ToolResult("call_b", "immediate answer"),
		sigma.ToolResult("call_a", "delayed answer"),
	}}
	payload, err := conversePayload(model, req, sigma.Options{}, Config{Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(payload.Messages) != 4 {
		t.Fatalf("expected two call/result pairs, got %+v", payload.Messages)
	}
	first, second := payload.Messages[1].Content, payload.Messages[3].Content
	if len(first) != 2 || first[0].ToolResult == nil || first[0].ToolResult.ToolUseID != "call_a" ||
		len(first[0].ToolResult.Content) != 1 || first[0].ToolResult.Content[0].Text != "delayed answer" || first[1].Text != "next question" {
		t.Fatalf("expected delayed result before user text, got %+v", first)
	}
	if len(second) != 1 || second[0].ToolResult == nil || second[0].ToolResult.ToolUseID != "call_b" {
		t.Fatalf("expected only the second result, got %+v", second)
	}
}

// Claude with thinking enabled rejects an assistant turn that does not start
// with its reasoning, so a kept partial turn merged ahead of a signed turn
// must not lead the merged turn with its text.
func TestConverseMergedAssistantTurnLeadsWithReasoning(t *testing.T) {
	t.Parallel()

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	req := sigma.Request{Messages: []sigma.Message{
		sigma.UserText("go"),
		{Role: sigma.RoleAssistant, StopReason: sigma.StopReasonAborted, Content: []sigma.ContentBlock{sigma.Text("partial")}},
		{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{
			sigma.Thinking("plan", "sig_1"),
			sigma.ToolCallBlock("call_1", "lookup", map[string]any{}),
		}},
		sigma.ToolResult("call_1", "done"),
	}}
	payload, err := conversePayload(model, req, sigma.Options{}, Config{Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(payload.Messages) != 3 {
		t.Fatalf("messages = %+v, want user, assistant, user", payload.Messages)
	}
	assistant := payload.Messages[1].Content
	if len(assistant) != 3 || assistant[0].Reasoning == nil || assistant[1].Text != "partial" || assistant[2].ToolUse == nil {
		t.Fatalf("merged assistant turn = %+v, want reasoning, the kept text, then the tool use", assistant)
	}
}

// A merged turn that already starts with reasoning keeps the order Claude
// produced, so later reasoning stays with the tool use it preceded.
func TestConverseMergedAssistantTurnKeepsLeadingReasoningOrder(t *testing.T) {
	t.Parallel()

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	req := sigma.Request{Messages: []sigma.Message{
		sigma.UserText("go"),
		{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.Thinking("first", "sig_1"), sigma.Text("partial")}},
		{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{
			sigma.Thinking("second", "sig_2"),
			sigma.ToolCallBlock("call_1", "lookup", map[string]any{}),
		}},
		sigma.ToolResult("call_1", "done"),
	}}
	payload, err := conversePayload(model, req, sigma.Options{}, Config{Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	assistant := payload.Messages[1].Content
	if len(assistant) != 4 || assistant[0].Reasoning == nil || assistant[0].Reasoning.Text != "first" ||
		assistant[1].Text != "partial" || assistant[2].Reasoning == nil || assistant[3].ToolUse == nil {
		t.Fatalf("merged assistant turn = %+v, want the original order", assistant)
	}
}
