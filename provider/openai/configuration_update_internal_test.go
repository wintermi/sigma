// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"reflect"
	"testing"

	"github.com/wintermi/sigma"
)

// Each earlier turn of this model is preceded by the effort it ran with and
// the requested effort follows the conversation, so the input grows as a
// stable prefix and a thinking-level change keeps the prompt cache.
func TestConfigurationUpdatesFollowRecordedEfforts(t *testing.T) {
	t.Parallel()
	model := sigma.Model{
		ID: "gpt-6-sol", Provider: sigma.ProviderOpenAI, API: sigma.APIOpenAIResponses, SupportsThinking: true,
		ThinkingLevelMap:      map[sigma.ThinkingLevel]string{sigma.ThinkingLevelOff: "none"},
		OpenAIResponsesCompat: &sigma.OpenAIResponsesCompat{SupportsMidConversationEffort: true},
	}
	own := sigma.Message{Role: sigma.RoleAssistant, Provider: model.Provider, API: model.API, Model: model.ID, ProviderThinkingLevel: "low", Content: []sigma.ContentBlock{sigma.Text("first")}}
	other := sigma.Message{Role: sigma.RoleAssistant, Provider: sigma.ProviderAnthropic, API: sigma.APIAnthropicMessages, Model: "claude", ProviderThinkingLevel: "max", Content: []sigma.ContentBlock{sigma.Text("second")}}
	req := sigma.Request{Messages: []sigma.Message{sigma.UserText("one"), own, sigma.UserText("two"), other, sigma.UserText("three")}}
	payload, err := responsesPayload(model, req, sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh})
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, item := range payload["input"].([]map[string]any) {
		switch {
		case item["type"] == "configuration_update":
			kinds = append(kinds, "update:"+item["reasoning"].(map[string]any)["effort"].(string))
		case item["role"] != nil:
			kinds = append(kinds, item["role"].(string))
		default:
			kinds = append(kinds, item["type"].(string))
		}
	}
	want := []string{"user", "update:low", "assistant", "user", "assistant", "user", "update:high"}
	if !reflect.DeepEqual(kinds, want) {
		t.Fatalf("input = %v, want %v", kinds, want)
	}
	if effort := payload["reasoning"].(map[string]any)["effort"]; effort != "medium" {
		t.Fatalf("reasoning.effort = %v, want the fixed medium", effort)
	}
	options, err := openAIResponsesStreamOptions(model, req, sigma.Options{ReasoningLevel: sigma.ThinkingLevelOff})
	if err != nil || options.providerThinkingLevel != "none" {
		t.Fatalf("recorded effort = %q, %v; want none", options.providerThinkingLevel, err)
	}
}

// On the Codex backend, a medium request with a later high update can reason
// less than a request sent at high. Before the fix Codex always started at
// medium; the conversation's first effort is now the request effort, and only
// changes from it are sent as configuration_update items.
func TestCodexConfigurationUpdatesPinTheInitialEffort(t *testing.T) {
	t.Parallel()
	model := sigma.Model{
		ID: "gpt-6-sol", Provider: sigma.ProviderOpenAICodex, API: sigma.APIOpenAICodexResponses, SupportsThinking: true,
		OpenAIResponsesCompat: &sigma.OpenAIResponsesCompat{SupportsMidConversationEffort: true},
	}
	turn := func(effort string) sigma.Message {
		return sigma.Message{Role: sigma.RoleAssistant, Provider: model.Provider, API: model.API, Model: model.ID, ProviderThinkingLevel: effort, Content: []sigma.ContentBlock{sigma.Text("reply")}}
	}
	tests := []struct {
		name       string
		history    []sigma.Message
		level      sigma.ThinkingLevel
		wantEffort string
		wantKinds  []string
	}{
		{
			name:       "first turn",
			level:      sigma.ThinkingLevelHigh,
			wantEffort: "high",
			wantKinds:  []string{"user"},
		},
		{
			name:       "unchanged effort",
			history:    []sigma.Message{turn("high"), sigma.UserText("two")},
			level:      sigma.ThinkingLevelHigh,
			wantEffort: "high",
			wantKinds:  []string{"user", "assistant", "user"},
		},
		{
			name:       "changed effort",
			history:    []sigma.Message{turn("high"), sigma.UserText("two"), turn("low"), sigma.UserText("three")},
			level:      sigma.ThinkingLevelHigh,
			wantEffort: "high",
			wantKinds:  []string{"user", "assistant", "user", "update:low", "assistant", "user", "update:high"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			req := sigma.Request{Messages: append([]sigma.Message{sigma.UserText("one")}, tt.history...)}
			payload, err := responsesPayload(model, req, sigma.Options{ReasoningLevel: tt.level})
			if err != nil {
				t.Fatal(err)
			}
			var kinds []string
			for _, item := range payload["input"].([]map[string]any) {
				switch {
				case item["type"] == "configuration_update":
					kinds = append(kinds, "update:"+item["reasoning"].(map[string]any)["effort"].(string))
				case item["role"] != nil:
					kinds = append(kinds, item["role"].(string))
				default:
					kinds = append(kinds, item["type"].(string))
				}
			}
			if !reflect.DeepEqual(kinds, tt.wantKinds) {
				t.Fatalf("input = %v, want %v", kinds, tt.wantKinds)
			}
			if effort := payload["reasoning"].(map[string]any)["effort"]; effort != tt.wantEffort {
				t.Fatalf("reasoning.effort = %v, want %q", effort, tt.wantEffort)
			}
		})
	}
}

// Without a requested effort the request carries no configuration update, so
// no earlier turn's effort may become its reasoning.effort.
func TestCodexConfigurationUpdatesDoNotPinWithoutARequestedEffort(t *testing.T) {
	t.Parallel()
	model := sigma.Model{
		ID: "gpt-6-sol", Provider: sigma.ProviderOpenAICodex, API: sigma.APIOpenAICodexResponses, SupportsThinking: true,
		OpenAIResponsesCompat: &sigma.OpenAIResponsesCompat{SupportsMidConversationEffort: true},
	}
	earlier := sigma.Message{Role: sigma.RoleAssistant, Provider: model.Provider, API: model.API, Model: model.ID, ProviderThinkingLevel: "high", Content: []sigma.ContentBlock{sigma.Text("reply")}}
	req := sigma.Request{Messages: []sigma.Message{sigma.UserText("one"), earlier, sigma.UserText("two")}}
	payload, err := responsesPayload(model, req, sigma.Options{OpenAIOptions: &sigma.OpenAIOptions{ReasoningSummary: "detailed"}})
	if err != nil {
		t.Fatal(err)
	}
	if reasoning, ok := payload["reasoning"].(map[string]any); ok {
		if effort, set := reasoning["effort"]; set {
			t.Fatalf("reasoning.effort = %v, want none without a requested effort", effort)
		}
	}
}

// Each configuration_update item sets the effort from its position on, so
// without a requested effort no earlier turn's effort may be replayed: the
// reply would run at the last recorded effort instead of the provider default.
func TestConfigurationUpdatesOmittedWithoutARequestedEffort(t *testing.T) {
	t.Parallel()
	for _, api := range []sigma.API{sigma.APIOpenAIResponses, sigma.APIOpenAICodexResponses} {
		t.Run(string(api), func(t *testing.T) {
			t.Parallel()
			model := sigma.Model{
				ID: "gpt-6-sol", Provider: "effort-test", API: api, SupportsThinking: true,
				OpenAIResponsesCompat: &sigma.OpenAIResponsesCompat{SupportsMidConversationEffort: true},
			}
			earlier := sigma.Message{Role: sigma.RoleAssistant, Provider: model.Provider, API: model.API, Model: model.ID, ProviderThinkingLevel: "high", Content: []sigma.ContentBlock{sigma.Text("reply")}}
			req := sigma.Request{Messages: []sigma.Message{sigma.UserText("one"), earlier, sigma.UserText("two")}}
			payload, err := responsesPayload(model, req, sigma.Options{})
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range payload["input"].([]map[string]any) {
				if item["type"] == "configuration_update" {
					t.Fatalf("input carries %v, want no configuration_update without a requested effort", item)
				}
			}
		})
	}
}

// planEffortUpdates is the whole configuration_update rule: given the efforts
// of earlier turns and the requested effort, it returns the items to place
// and the top-level effort, with no state carried between calls.
func TestPlanEffortUpdates(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		api       sigma.API
		history   []string
		requested string
		want      effortPlan
	}{
		{name: "no requested effort", api: sigma.APIOpenAICodexResponses, history: []string{"low", "high"}, want: effortPlan{history: []bool{false, false}}},
		{name: "responses no requested effort", api: sigma.APIOpenAIResponses, history: []string{"low", "high"}, want: effortPlan{history: []bool{false, false}}},
		{name: "responses", api: sigma.APIOpenAIResponses, history: []string{"low", "low"}, requested: "high", want: effortPlan{history: []bool{true, true}, trailing: "high", requestEffort: "medium"}},
		{name: "codex first turn", api: sigma.APIOpenAICodexResponses, requested: "high", want: effortPlan{history: []bool{}, requestEffort: "high"}},
		{name: "codex unchanged", api: sigma.APIOpenAICodexResponses, history: []string{"high", "high"}, requested: "high", want: effortPlan{history: []bool{false, false}, requestEffort: "high"}},
		{name: "codex changes", api: sigma.APIOpenAICodexResponses, history: []string{"high", "low"}, requested: "high", want: effortPlan{history: []bool{false, true}, trailing: "high", requestEffort: "high"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := planEffortUpdates(tt.api, tt.history, tt.requested); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("plan = %+v, want %+v", got, tt.want)
			}
		})
	}
}
