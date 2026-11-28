// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"testing"

	"github.com/wintermi/sigma"
)

// xAI supports the xhigh reasoning effort for Grok 4.5. Before the fix its
// catalog row listed only low through high, so an xhigh request was rejected
// before it was sent.
func TestGrok45SendsXHighReasoning(t *testing.T) {
	t.Parallel()

	model, ok := sigma.DefaultRegistry().Model(sigma.ProviderXAI, "grok-4.5")
	if !ok {
		t.Fatal("xai/grok-4.5 is not in the catalog")
	}
	req := sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}
	payload, err := responsesPayload(model, req, sigma.Options{ReasoningLevel: sigma.ThinkingLevelXHigh})
	if err != nil {
		t.Fatalf("responsesPayload returned error: %v", err)
	}
	if reasoning, _ := payload["reasoning"].(map[string]any); reasoning["effort"] != "xhigh" {
		t.Fatalf("reasoning = %#v, want effort xhigh", payload["reasoning"])
	}
}
