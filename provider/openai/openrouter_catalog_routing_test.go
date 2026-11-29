// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

// OpenRouter caches non-Anthropic models automatically and routes by its own
// defaults. Before the fix the openai/gpt-4o-mini row carried generator test
// values, so every request sent quantization, price, and latency routing
// preferences and message cache_control markers.
func TestOpenRouterCatalogModelsSendNoRoutingPreferencesOrCacheMarkers(t *testing.T) {
	t.Parallel()

	models := sigma.DefaultRegistry().ListModels()
	checked := 0
	for _, model := range models {
		if model.Provider != sigma.ProviderOpenRouter || strings.HasPrefix(string(model.ID), "anthropic/") {
			continue
		}
		checked++
		t.Run(string(model.ID), func(t *testing.T) {
			t.Parallel()

			req := sigma.Request{SystemPrompt: "Be brief.", Messages: []sigma.Message{sigma.UserText("hi")}}
			opts := sigma.Options{CacheRetention: sigma.CacheRetentionLong}
			payload, err := chatCompletionsPayload(model, req, opts, openAICompletionsCompat(model, ""))
			if err != nil {
				t.Fatalf("chatCompletionsPayload returned error: %v", err)
			}
			if routing, ok := payload["provider"]; ok {
				t.Fatalf("provider routing = %#v, want none", routing)
			}
			encoded, err := json.Marshal(payload["messages"])
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(encoded), "cache_control") {
				t.Fatalf("messages = %s, want no cache_control markers", encoded)
			}
		})
	}
	if checked == 0 {
		t.Fatal("catalog has no non-Anthropic OpenRouter models")
	}
}
