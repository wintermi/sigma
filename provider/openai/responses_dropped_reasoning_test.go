// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

func TestResponsesPayloadOmitsToolItemIDWhenReasoningIsDropped(t *testing.T) {
	t.Parallel()

	model, ok := sigma.GetModel(sigma.ProviderOpenAI, "gpt-6.3-astra")
	if !ok {
		t.Fatal("gpt-6.3-astra not in catalog")
	}
	reasoning := func(id string, encrypted string) sigma.ContentBlock {
		block := sigma.Thinking("", "")
		block.ProviderSignature = encrypted
		block.ProviderMetadata = map[string]any{"id": id}
		return block
	}
	call := func(callID string, itemID string) sigma.ContentBlock {
		block := sigma.ToolCallBlock(callID, "lookup", map[string]any{})
		block.ProviderMetadata = map[string]any{"id": itemID}
		return block
	}

	tests := []struct {
		name     string
		provider sigma.ProviderID
		api      sigma.API
		content  []sigma.ContentBlock
		wantIDs  map[string]string
	}{
		{
			name:     "same model reasoning without encrypted content",
			provider: model.Provider,
			api:      model.API,
			content:  []sigma.ContentBlock{reasoning("rs_1", ""), call("call_1", "fc_1")},
			wantIDs:  map[string]string{"call_1": ""},
		},
		{
			name:     "foreign provider encrypted reasoning",
			provider: sigma.ProviderOpenAICodex,
			api:      sigma.APIOpenAICodexResponses,
			content:  []sigma.ContentBlock{reasoning("rs_9", "enc"), call("call_9", "fc_9")},
			wantIDs:  map[string]string{"call_9": ""},
		},
		{
			name:     "only calls after a dropped reasoning item",
			provider: model.Provider,
			api:      model.API,
			content: []sigma.ContentBlock{
				reasoning("rs_1", ""), call("call_1", "fc_1"),
				reasoning("rs_2", "enc"), call("call_2", "fc_2"),
			},
			wantIDs: map[string]string{"call_1": "", "call_2": "fc_2"},
		},
		{
			name:    "foreign item ID without reasoning is normalized",
			content: []sigma.ContentBlock{sigma.ToolCallBlock("call_foreign|foreign/item+", "lookup", map[string]any{})},
			wantIDs: map[string]string{"call_foreign": "fc_*"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assistant := sigma.Message{Role: sigma.RoleAssistant, Content: tt.content, Provider: tt.provider, API: tt.api, Model: model.ID}
			payload, err := responsesPayload(model, sigma.Request{Messages: []sigma.Message{sigma.UserText("q"), assistant}}, sigma.Options{})
			if err != nil {
				t.Fatal(err)
			}
			items, _ := payload["input"].([]map[string]any)
			got := map[string]string{}
			for _, item := range items {
				if item["type"] == "function_call" {
					id, _ := item["id"].(string)
					got[item["call_id"].(string)] = id
				}
			}
			for callID, want := range tt.wantIDs {
				if prefix, ok := strings.CutSuffix(want, "*"); ok && strings.HasPrefix(got[callID], prefix) {
					continue
				}
				if got[callID] != want {
					t.Fatalf("function_call %s id = %q, want %q (items %v)", callID, got[callID], want, items)
				}
			}
		})
	}
}

func TestResponsesPayloadReplacesMessageIDWithoutItsReasoning(t *testing.T) {
	t.Parallel()

	model, ok := sigma.GetModel(sigma.ProviderOpenAI, "gpt-6.3-astra")
	if !ok {
		t.Fatal("gpt-6.3-astra not in catalog")
	}
	reasoning := func(encrypted string) sigma.ContentBlock {
		block := sigma.Thinking("", "")
		block.ProviderSignature = encrypted
		block.ProviderMetadata = map[string]any{"id": "rs_1"}
		return block
	}
	text := sigma.Text("answer")
	text.ProviderMetadata = map[string]any{"id": "msg_original"}

	for _, tt := range []struct {
		name     string
		model    sigma.ModelID
		content  []sigma.ContentBlock
		wantKeep bool
	}{
		{name: "replayed reasoning keeps the message ID", model: model.ID, content: []sigma.ContentBlock{reasoning("enc"), text}, wantKeep: true},
		{name: "no reasoning keeps the message ID", model: model.ID, content: []sigma.ContentBlock{text}, wantKeep: true},
		{name: "dropped reasoning replaces the message ID", model: model.ID, content: []sigma.ContentBlock{reasoning(""), text}},
		{name: "other model replaces the message ID", model: "gpt-other", content: []sigma.ContentBlock{reasoning("enc"), text}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assistant := sigma.Message{Role: sigma.RoleAssistant, Content: tt.content, Provider: model.Provider, API: model.API, Model: tt.model}
			payload, err := responsesPayload(model, sigma.Request{Messages: []sigma.Message{sigma.UserText("q"), assistant}}, sigma.Options{})
			if err != nil {
				t.Fatal(err)
			}
			items, _ := payload["input"].([]map[string]any)
			var id string
			for _, item := range items {
				if item["type"] == "message" && item["role"] == "assistant" {
					id, _ = item["id"].(string)
				}
			}
			if kept := id == "msg_original"; kept != tt.wantKeep {
				t.Fatalf("message id = %q, want original kept %v (items %v)", id, tt.wantKeep, items)
			}
			if !strings.HasPrefix(id, "msg_") {
				t.Fatalf("message id = %q, want a msg_ ID", id)
			}
		})
	}
}

func TestResponsesStoredReasoningRequiresUnchangedID(t *testing.T) {
	t.Parallel()
	model := sigma.Model{Provider: sigma.ProviderOpenAI, API: sigma.APIOpenAIResponses, ID: "test"}
	for _, tt := range []struct {
		name, id, encrypted string
		wantReplay          bool
	}{
		{name: "punctuation", id: "rs:1"},
		{name: "oversized", id: "rs_" + strings.Repeat("x", 62)},
		{name: "maximum length", id: "rs_" + strings.Repeat("x", 61), wantReplay: true},
		{name: "encrypted content can replay independently", id: "rs:1", encrypted: "enc", wantReplay: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			reasoning := sigma.Thinking("summary", "")
			reasoning.ProviderMetadata = map[string]any{"id": tt.id, "responses_stored": true}
			reasoning.ProviderSignature = tt.encrypted
			answer := sigma.Text("answer")
			answer.ProviderMetadata = map[string]any{"id": "msg_original"}
			req := sigma.Request{Messages: []sigma.Message{{
				Role: sigma.RoleAssistant, Provider: model.Provider, API: model.API, Model: model.ID,
				Content: []sigma.ContentBlock{reasoning, answer},
			}}}
			payload, _, err := responsesPayloadWithReplay(model, req, sigma.Options{}, true)
			if err != nil {
				t.Fatal(err)
			}
			items := payload["input"].([]map[string]any)
			if tt.wantReplay {
				if len(items) != 2 || items[0]["type"] != "reasoning" {
					t.Fatalf("missing reasoning: %v", items)
				}
				if tt.encrypted == "" && items[0]["id"] != tt.id {
					t.Fatalf("stored ID changed: %v", items[0])
				}
				if tt.encrypted != "" && items[0]["encrypted_content"] != tt.encrypted {
					t.Fatalf("lost encrypted content: %v", items[0])
				}
				items = items[1:]
			}
			if len(items) != 1 || items[0]["type"] != "message" || (items[0]["id"] == "msg_original") != tt.wantReplay {
				t.Fatalf("unexpected replay after reasoning: %v", items)
			}
		})
	}
}
