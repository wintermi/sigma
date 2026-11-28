// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package google

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Gemini 4 Hydrogen and Neon take thinkingLevel XHIGH. Before the fix an
// xhigh mapping failed the request with "google thinking level is not
// supported" before anything was sent.
func TestThinkingConfigSendsXHigh(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID: "gemini-4-hydrogen", Provider: sigma.ProviderGoogle, API: sigma.APIGoogleGenerativeAI, SupportsThinking: true,
		ThinkingLevelMap: map[sigma.ThinkingLevel]string{sigma.ThinkingLevelHigh: "high", sigma.ThinkingLevelXHigh: "xhigh"},
	}
	thinking, err := googleThinkingConfig(model, sigma.Options{ReasoningLevel: sigma.ThinkingLevelXHigh})
	if err != nil {
		t.Fatalf("googleThinkingConfig returned error: %v", err)
	}
	if got, want := thinking["thinkingLevel"], "XHIGH"; got != want {
		t.Fatalf("thinkingLevel = %#v, want %q", got, want)
	}
}
