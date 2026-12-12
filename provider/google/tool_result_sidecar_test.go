// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package google

import (
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

func TestGenerativePayloadKeepsParallelFunctionResponsesTogether(t *testing.T) {
	t.Parallel()

	model, ok := sigma.GetModel(sigma.ProviderGoogle, "gemini-2.5-flash")
	if !ok {
		t.Fatal("gemini-2.5-flash not in catalog")
	}
	req := sigma.Request{Messages: []sigma.Message{
		sigma.UserText("look at both"),
		{Role: sigma.RoleAssistant, Provider: model.Provider, API: model.API, Model: model.ID, Content: []sigma.ContentBlock{
			sigma.ToolCallBlock("call_1", "screenshot", map[string]any{}),
			sigma.ToolCallBlock("call_2", "read", map[string]any{}),
		}},
		{Role: sigma.RoleTool, ToolCallID: "call_1", ToolName: "screenshot", Content: []sigma.ContentBlock{sigma.ImageBase64("image/png", "aGk=")}},
		{Role: sigma.RoleTool, ToolCallID: "call_2", ToolName: "read", Content: []sigma.ContentBlock{sigma.Text("file text")}},
		sigma.UserText("next"),
	}}

	payload, err := generativePayload(model, req, sigma.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var turns []string
	for _, content := range payload["contents"].([]map[string]any) {
		var keys []string
		for _, part := range content["parts"].([]map[string]any) {
			for key := range part {
				keys = append(keys, key)
			}
		}
		turns = append(turns, content["role"].(string)+":"+strings.Join(keys, ","))
	}
	want := []string{
		"user:text",
		"model:functionCall,functionCall",
		"user:functionResponse,functionResponse",
		"user:text,inlineData",
		"user:text",
	}
	if strings.Join(turns, " | ") != strings.Join(want, " | ") {
		t.Fatalf("turns = %q, want %q", turns, want)
	}
}

func TestParallelToolResultsFollowCallOrderWhenIDsAreOmitted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		model   sigma.Model
		wantIDs bool
	}{
		{"Vertex without IDs", sigma.Model{Provider: sigma.ProviderGoogleVertex, API: sigma.APIGoogleVertex, ID: "gemini-2.5-flash"}, false},
		{"Vertex with IDs", sigma.Model{Provider: sigma.ProviderGoogleVertex, API: sigma.APIGoogleVertex, ID: "gemini-3.5-flash"}, true},
		{"native with IDs", sigma.Model{Provider: sigma.ProviderGoogle, API: sigma.APIGoogleGenerativeAI, ID: "gemini-2.5-flash"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := sigma.Request{Messages: []sigma.Message{
				{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{
					sigma.ToolCallBlock("call_z", "lookup", map[string]any{"key": "first"}),
					sigma.ToolCallBlock("call_a", "lookup", map[string]any{"key": "second"}),
				}},
				sigma.UserText("continue"),
				sigma.ToolResult("call_z", "first result"),
			}}
			payload, err := generativePayload(tc.model, req, sigma.Options{})
			if err != nil {
				t.Fatal(err)
			}
			turns := payload["contents"].([]map[string]any)
			if len(turns) != 3 || turns[2]["parts"].([]map[string]any)[0]["text"] != "continue" {
				t.Fatalf("expected results before user text, got %v", turns)
			}
			parts := turns[1]["parts"].([]map[string]any)
			if len(parts) != 2 {
				t.Fatalf("expected one result per call, got %v", parts)
			}
			first := parts[0]["functionResponse"].(map[string]any)
			second := parts[1]["functionResponse"].(map[string]any)
			if tc.wantIDs {
				if first["id"] != "call_a" || second["id"] != "call_z" {
					t.Fatalf("changed order on a route with IDs: %v", parts)
				}
				return
			}
			if first["id"] != nil || second["id"] != nil ||
				first["response"].(map[string]any)["output"] != "first result" ||
				second["response"].(map[string]any)["error"] == nil {
				t.Fatalf("expected the delayed answer first and the missing result second, got %v", parts)
			}
		})
	}
}

func TestParallelToolResultsKeepUnmatchedResultsAfterMatchedCalls(t *testing.T) {
	t.Parallel()

	model := sigma.Model{Provider: sigma.ProviderGoogleVertex, API: sigma.APIGoogleVertex, ID: "gemini-2.5-flash"}
	req := sigma.Request{Messages: []sigma.Message{
		{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{
			sigma.Text("checking"),
			sigma.ToolCallBlock("call_z", "lookup", map[string]any{"key": "first"}),
			sigma.ToolCallBlock("call_a", "lookup", map[string]any{"key": "second"}),
		}},
		{Role: sigma.RoleTool, ToolCallID: "call_orphan", ToolName: "stale", Content: []sigma.ContentBlock{sigma.Text("orphan")}},
		sigma.ToolResult("call_a", "second result"),
		sigma.ToolResult("call_z", "first result"),
	}}

	payload, err := generativePayload(model, req, sigma.Options{})
	if err != nil {
		t.Fatal(err)
	}
	turns := payload["contents"].([]map[string]any)
	parts := turns[1]["parts"].([]map[string]any)
	if len(parts) != 3 {
		t.Fatalf("expected 3 functionResponse parts, got %v", parts)
	}
	got := []any{
		parts[0]["functionResponse"].(map[string]any)["response"].(map[string]any)["output"],
		parts[1]["functionResponse"].(map[string]any)["response"].(map[string]any)["output"],
		parts[2]["functionResponse"].(map[string]any)["response"].(map[string]any)["output"],
	}
	if got[0] != "first result" || got[1] != "second result" || got[2] != "orphan" {
		t.Fatalf("functionResponse outputs = %v, want [first result, second result, orphan]", got)
	}
}
