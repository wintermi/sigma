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
	for _, provider := range strictToolProviders {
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

	// Cloudflare AI Gateway shares Workers AI's host and is not on the list.
	gateway := sigma.Model{ID: "openai/gpt-test", Provider: sigma.ProviderCloudflareAIGateway, API: sigma.APIOpenAICompletions}
	if strictSent(t, gateway) {
		t.Error("cloudflare-ai-gateway: strict sent, want unchanged")
	}
}
