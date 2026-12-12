// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package transform

import (
	"reflect"
	"testing"

	"github.com/wintermi/sigma"
)

func TestPrepareReplayBeforeToolPlanning(t *testing.T) {
	t.Parallel()
	for _, stop := range []sigma.StopReason{sigma.StopReasonError, sigma.StopReasonAborted} {
		t.Run(string(stop), func(t *testing.T) {
			t.Parallel()
			model := sigma.Model{Provider: sigma.ProviderAnthropic, API: sigma.APIAnthropicMessages, ID: "claude"}
			text := sigma.Text(" exact \n\t")
			text.Signature = "signature"
			text.ProviderSignature = "opaque"
			text.ProviderMetadata = map[string]any{"opaque": true}
			usage := &sigma.Usage{TotalTokens: 7}
			req := sigma.Request{Tools: []sigma.Tool{{Name: "base"}, {Name: "late"}}, Messages: []sigma.Message{
				{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.ToolCallBlock("load", "base", nil)}},
				{Role: sigma.RoleTool, ToolCallID: "load", AddedToolNames: []string{"late"}},
				{Role: sigma.RoleAssistant, Provider: model.Provider, API: model.API, Model: model.ID, StopReason: stop, Usage: usage, ProviderThinkingLevel: "high", Content: []sigma.ContentBlock{text, sigma.Thinking("secret", "sig"), sigma.ToolCallBlock("failed", "late", `{"x":`), sigma.Text(" \t")}},
				{Role: sigma.RoleTool, ToolCallID: "failed", AddedToolNames: []string{"bad"}, Content: []sigma.ContentBlock{sigma.Text("discard")}},
				{Role: sigma.RoleAssistant, StopReason: stop, Content: []sigma.ContentBlock{sigma.Thinking("hidden", "")}},
				{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.ToolCallBlock("unanswered", "base", nil)}},
				sigma.UserText("continue"),
			}}
			prepared := PrepareReplay(model, req)
			if len(prepared.Messages) != 5 {
				t.Fatalf("messages = %#v", prepared.Messages)
			}
			kept := prepared.Messages[2]
			if !reflect.DeepEqual(kept.Content, []sigma.ContentBlock{sigma.Text(text.Text)}) || kept.ProviderThinkingLevel != "" {
				t.Fatalf("retained = %#v", kept)
			}
			if kept.Provider != model.Provider || kept.API != model.API || kept.Model != model.ID || kept.StopReason != stop || kept.Usage != usage {
				t.Fatalf("provenance/usage = %#v", kept)
			}
			plan := PlanDeferredTools(prepared, true, nil)
			if _, ok := plan.Deferred["late"]; !ok {
				t.Fatalf("failed call loaded a deferred tool: %#v", plan)
			}
			transformed, err := Transform(Input{TargetModel: model, Request: req, Compatibility: Compatibility{DropUnansweredToolCalls: true}})
			if err != nil {
				t.Fatal(err)
			}
			synthetic := 0
			for _, msg := range transformed.Messages {
				if msg.Role == sigma.RoleTool && msg.ToolCallID == "unanswered" {
					synthetic++
				}
			}
			if synthetic != 1 {
				t.Fatalf("successful unanswered call got %d synthetic results", synthetic)
			}
			if req.Messages[2].Content[0].Signature != "signature" || len(req.Messages[2].Content) != 4 {
				t.Fatal("mutated original")
			}
		})
	}
}

func TestTransformDiscardsDelayedResultForFailedCallWithReusedID(t *testing.T) {
	t.Parallel()
	for _, stop := range []sigma.StopReason{sigma.StopReasonError, sigma.StopReasonAborted} {
		t.Run(string(stop), func(t *testing.T) {
			t.Parallel()
			req := sigma.Request{Messages: []sigma.Message{
				{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.ToolCallBlock("same", "first", nil)}},
				{Role: sigma.RoleAssistant, StopReason: stop, Content: []sigma.ContentBlock{sigma.ToolCallBlock("same", "failed", nil)}},
				{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.ToolCallBlock("other", "read", nil)}},
				sigma.ToolResult("same", "stale"),
				sigma.ToolResult("other", "unrelated"),
				{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.ToolCallBlock("same", "retry", nil)}},
				sigma.ToolResult("same", "fresh"),
			}}
			got, err := Transform(Input{
				TargetModel:   sigma.Model{Provider: sigma.ProviderOpenAI, API: sigma.APIOpenAIResponses, ID: "test"},
				Request:       req,
				Compatibility: Compatibility{DropUnansweredToolCalls: true},
			})
			if err != nil {
				t.Fatal(err)
			}
			messages := got.Messages
			if len(messages) != 6 || !messages[1].IsError || messages[1].ToolName != "first" ||
				messages[3].Content[0].Text != "unrelated" || messages[5].Content[0].Text != "fresh" {
				t.Fatalf("wrong results after %s: %#v", stop, messages)
			}
		})
	}
}

func TestPrepareReplayKeepsResultForToolCallIDReusedAfterFailedTurn(t *testing.T) {
	t.Parallel()
	for _, stop := range []sigma.StopReason{sigma.StopReasonError, sigma.StopReasonAborted} {
		t.Run(string(stop), func(t *testing.T) {
			t.Parallel()
			model := sigma.Model{Provider: sigma.ProviderKimiCoding, API: sigma.APIAnthropicMessages, ID: "kimi"}
			// Kimi-style IDs repeat across turns, so a later successful call can
			// reuse the ID of a call from a failed turn.
			req := sigma.Request{Messages: []sigma.Message{
				sigma.UserText("read the file"),
				{Role: sigma.RoleAssistant, StopReason: stop, Content: []sigma.ContentBlock{sigma.ToolCallBlock("functions.read:0", "read", nil)}},
				{Role: sigma.RoleTool, ToolCallID: "functions.read:0", Content: []sigma.ContentBlock{sigma.Text("stale")}},
				sigma.UserText("continue"),
				{Role: sigma.RoleAssistant, StopReason: sigma.StopReasonToolCalls, Content: []sigma.ContentBlock{sigma.ToolCallBlock("functions.read:0", "read", nil)}},
				{Role: sigma.RoleTool, ToolCallID: "functions.read:0", Content: []sigma.ContentBlock{sigma.Text("real result")}},
			}}
			prepared := PrepareReplay(model, req)
			var results []string
			for _, message := range prepared.Messages {
				if message.Role == sigma.RoleTool {
					results = append(results, message.Content[0].Text)
				}
			}
			if !reflect.DeepEqual(results, []string{"real result"}) {
				t.Fatalf("tool results = %q, want only the later call's result", results)
			}
		})
	}
}

// No provider accepts images in assistant input, so a generated image, such as
// OpenAI Responses image generation output, is replayed as placeholder text on
// every target, including the model that generated it and text-only models.
func TestPrepareReplayReplacesGeneratedImages(t *testing.T) {
	t.Parallel()

	source := sigma.Model{Provider: sigma.ProviderOpenAI, API: sigma.APIOpenAIResponses, ID: "gpt-image-source"}
	turn := sigma.Message{
		Role: sigma.RoleAssistant, Provider: source.Provider, API: source.API, Model: source.ID, StopReason: sigma.StopReasonEndTurn,
		Content: []sigma.ContentBlock{sigma.Text("Here it is."), sigma.ImageBase64("image/png", "ZmluYWw=")},
	}
	req := sigma.Request{Messages: []sigma.Message{sigma.UserText("draw a cat"), turn, sigma.UserText("thanks")}}
	want := []sigma.ContentBlock{sigma.Text("Here it is."), sigma.Text(generatedImagePlaceholder)}

	for _, target := range []sigma.Model{
		source,
		{Provider: sigma.ProviderAnthropic, API: sigma.APIAnthropicMessages, ID: "claude", SupportedInputs: []sigma.ContentBlockType{sigma.ContentBlockText, sigma.ContentBlockImage}},
		{Provider: sigma.ProviderMistral, API: sigma.APIMistralConversations, ID: "text-only"},
	} {
		prepared := PrepareReplay(target, req)
		if got := prepared.Messages[1].Content; !reflect.DeepEqual(got, want) {
			t.Fatalf("%s replayed content = %#v, want %#v", target.ID, got, want)
		}
		if _, err := Transform(Input{TargetModel: target, Request: req}); err != nil {
			t.Fatalf("%s Transform error = %v", target.ID, err)
		}
	}
	if req.Messages[1].Content[1].Type != sigma.ContentBlockImage {
		t.Fatal("PrepareReplay changed the caller's history")
	}

	failed := turn
	failed.StopReason = sigma.StopReasonError
	prepared := PrepareReplay(source, sigma.Request{Messages: []sigma.Message{failed}})
	if got := prepared.Messages[0].Content; !reflect.DeepEqual(got, []sigma.ContentBlock{sigma.Text("Here it is.")}) {
		t.Fatalf("failed turn content = %#v, want only its text", got)
	}
}

func TestPrepareReplayDropsEmptyHostedTextAnchorsForIncompatibleTarget(t *testing.T) {
	t.Parallel()

	source := sigma.Model{Provider: sigma.ProviderAnthropic, API: sigma.APIAnthropicMessages, ID: "claude"}
	target := sigma.Model{Provider: sigma.ProviderOpenAI, API: sigma.APIOpenAIResponses, ID: "gpt"}
	anchor := sigma.ContentBlock{
		Type: sigma.ContentBlockText,
		ProviderMetadata: map[string]any{
			"anthropic_hosted_replay": map[string]any{"results_after": []any{map[string]any{"type": "web_search_tool_result"}}},
		},
	}
	req := sigma.Request{Messages: []sigma.Message{
		sigma.UserText("search"),
		{Role: sigma.RoleAssistant, Provider: source.Provider, API: source.API, Model: source.ID, Content: []sigma.ContentBlock{anchor}},
		{Role: sigma.RoleAssistant, Provider: source.Provider, API: source.API, Model: source.ID, Content: []sigma.ContentBlock{anchor, sigma.Text("summary")}},
		sigma.UserText("thanks"),
	}}

	prepared := PrepareReplay(target, req)
	if err := sigma.ValidateRequest(prepared); err != nil {
		t.Fatalf("prepared request failed ValidateRequest: %v", err)
	}
	if got, want := len(prepared.Messages), 3; got != want {
		t.Fatalf("message count = %d, want %d: %#v", got, want, prepared.Messages)
	}
	if got, want := prepared.Messages[1].Content, []sigma.ContentBlock{sigma.Text("summary")}; !reflect.DeepEqual(got, want) {
		t.Fatalf("retained assistant content = %#v, want %#v", got, want)
	}
}
