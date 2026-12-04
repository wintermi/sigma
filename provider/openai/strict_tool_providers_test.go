// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"testing"

	"github.com/wintermi/sigma"
)

// These providers accept strict function tools. Before the fix a tool marked
// strict was sent to them without strict or a strict schema, so its arguments
// were not constrained and the caller was not told.
func TestStrictToolsReachProvidersThatAcceptThem(t *testing.T) {
	t.Parallel()

	tool := sigma.Tool{
		Name:             "lookup",
		InputSchema:      sigma.Schema{"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}}},
		ProviderMetadata: map[string]any{"strict": true},
	}
	strictSent := func(t *testing.T, model sigma.Model) bool {
		t.Helper()
		tools, err := chatTools(model, []sigma.Tool{tool}, openAICompletionsCompat(model, ""), nil)
		if err != nil {
			t.Fatalf("chatTools returned error: %v", err)
		}
		function, _ := tools[0]["function"].(map[string]any)
		return function["strict"] == true
	}

	providers := map[sigma.ProviderID]bool{}
	for _, provider := range []sigma.ProviderID{
		sigma.ProviderDeepSeek, sigma.ProviderHuggingFace,
		sigma.ProviderZAI, sigma.ProviderZAICodingCN, sigma.ProviderAntLing,
		sigma.ProviderCloudflareWorkersAI,
		sigma.ProviderXiaomi, sigma.ProviderXiaomiTokenPlanCN, sigma.ProviderXiaomiTokenPlanAMS, sigma.ProviderXiaomiTokenPlanSGP,
		sigma.ProviderQwenTokenPlan, sigma.ProviderQwenTokenPlanIndividual, sigma.ProviderQwenTokenPlanCN, sigma.ProviderQwenTokenPlanIndividualCN,
	} {
		providers[provider] = false
	}
	for _, model := range sigma.DefaultRegistry().ListModels() {
		if _, ok := providers[model.Provider]; !ok || model.API != sigma.APIOpenAICompletions {
			continue
		}
		providers[model.Provider] = true
		if !strictSent(t, model) {
			t.Errorf("%s/%s: strict tool sent without strict", model.Provider, model.ID)
		}
	}
	for provider, checked := range providers {
		if !checked {
			t.Errorf("%s: no Chat Completions catalog row checked", provider)
		}
	}

	// Cloudflare AI Gateway shares Workers AI's detection branch and does not
	// accept strict tools.
	gateway := sigma.Model{ID: "openai/gpt-test", Provider: sigma.ProviderCloudflareAIGateway, API: sigma.APIOpenAICompletions}
	if strictSent(t, gateway) {
		t.Error("cloudflare-ai-gateway: strict sent, want unchanged")
	}

	// Groq validates tool arguments without constraining them, so a strict
	// schema turns an omitted optional argument into a 400. Its catalog rows and
	// custom providers on its host get the tool's original schema.
	groqModels := 0
	for _, model := range sigma.DefaultRegistry().ListModels() {
		if model.Provider != sigma.ProviderGroq || model.API != sigma.APIOpenAICompletions {
			continue
		}
		groqModels++
		if strictSent(t, model) {
			t.Errorf("%s/%s: strict sent, want the original schema", model.Provider, model.ID)
		}
	}
	if groqModels == 0 {
		t.Error("groq: no Chat Completions catalog row checked")
	}
	customGroq := sigma.Model{
		ID: "groq-test", Provider: "my-groq", API: sigma.APIOpenAICompletions,
		ProviderMetadata: map[string]any{"baseURL": "https://api.groq.com/openai/v1"},
	}
	groqTools, err := chatTools(customGroq, []sigma.Tool{tool}, openAICompletionsCompat(customGroq, NewProvider().baseURLForModel(customGroq, sigma.Options{})), nil)
	if err != nil {
		t.Fatalf("chatTools returned error: %v", err)
	}
	if function, _ := groqTools[0]["function"].(map[string]any); function["strict"] != nil {
		t.Errorf("custom provider on api.groq.com: strict = %v, want unset", function["strict"])
	}

	// A custom provider on a strict-capable host is detected by its host.
	custom := sigma.Model{
		ID: "deepseek-test", Provider: "my-deepseek", API: sigma.APIOpenAICompletions,
		ProviderMetadata: map[string]any{"baseURL": "https://api.deepseek.com"},
	}
	tools, err := chatTools(custom, []sigma.Tool{tool}, openAICompletionsCompat(custom, NewProvider().baseURLForModel(custom, sigma.Options{})), nil)
	if err != nil {
		t.Fatalf("chatTools returned error: %v", err)
	}
	if function, _ := tools[0]["function"].(map[string]any); function["strict"] != true {
		t.Error("custom provider on api.deepseek.com: strict tool sent without strict")
	}
}
