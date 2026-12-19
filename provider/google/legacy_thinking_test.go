// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package google

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Models before Gemini 3 take thinkingBudget and reject thinkingLevel, so a
// custom one without a level mapping gets a budget for the requested level.
func TestThinkingConfigForModelsWithoutLevelMapping(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		id         sigma.ModelID
		wantBudget any
		wantLevel  any
	}{
		{id: "gemini-2.5-flash", wantBudget: 24576},
		{id: "gemini-2.5-pro-custom", wantBudget: 32768},
		{id: "gemini-2.0-experimental", wantBudget: -1},
		{id: "vendor-gemini-2.5-flash-lite", wantBudget: 24576},
		{id: "gemini-3-flash-custom", wantLevel: "HIGH"},
	} {
		model := sigma.Model{ID: tt.id, Provider: sigma.ProviderGoogle, API: sigma.APIGoogleGenerativeAI, SupportsThinking: true}
		thinking, err := googleThinkingConfig(model, sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh})
		if err != nil {
			t.Fatalf("%s: %v", tt.id, err)
		}
		if thinking["thinkingBudget"] != tt.wantBudget || thinking["thinkingLevel"] != tt.wantLevel {
			t.Errorf("%s: thinking = %#v, want budget %v level %v", tt.id, thinking, tt.wantBudget, tt.wantLevel)
		}
	}

	// Extended thinking levels clamp to the high budget on pre-Gemini-3 models.
	for _, level := range []sigma.ThinkingLevel{sigma.ThinkingLevelXHigh, sigma.ThinkingLevelMax} {
		model := sigma.Model{
			ID:               "gemini-2.5-pro-custom",
			Provider:         sigma.ProviderGoogle,
			API:              sigma.APIGoogleGenerativeAI,
			SupportsThinking: true,
			ThinkingLevels:   []sigma.ThinkingLevel{sigma.ThinkingLevelLow, sigma.ThinkingLevelHigh, level},
		}
		thinking, err := googleThinkingConfig(model, sigma.Options{ReasoningLevel: level})
		if err != nil {
			t.Fatalf("level %s: %v", level, err)
		}
		if thinking["thinkingBudget"] != 32768 {
			t.Fatalf("level %s: thinking = %#v, want budget 32768", level, thinking)
		}
	}
}

// Some hosts prefix Gemini IDs; the version still decides tool call IDs.
func TestGeminiVersionDetectedInPrefixedIDs(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		id   sigma.ModelID
		want int
		ok   bool
	}{
		{id: "gemini-3.8-flash", want: 3, ok: true},
		{id: "vendor-gemini-4-argon", want: 4, ok: true},
		{id: "gemini-live-2.5-flash", want: 2, ok: true},
		{id: "gemma-4-27b"},
	} {
		got, ok := geminiMajorVersion(tt.id)
		if got != tt.want || ok != tt.ok {
			t.Errorf("%s: version = %d, %v; want %d, %v", tt.id, got, ok, tt.want, tt.ok)
		}
	}
}

func TestUnversionedGeminiCatalogFlagsAndVertexXHigh(t *testing.T) {
	t.Parallel()

	for _, ref := range []struct {
		provider sigma.ProviderID
		id       sigma.ModelID
	}{
		{sigma.ProviderGoogle, "gemini-pro-latest"},
		{sigma.ProviderGoogle, "gemini-flash-latest"},
		{sigma.ProviderGoogle, "gemini-flash-lite-latest"},
		{sigma.ProviderGoogle, "gemini-robotics-er-2-preview"},
		{sigma.ProviderGoogleVertex, "gemini-robotics-er-2-preview"},
	} {
		model, ok := sigma.GetModel(ref.provider, ref.id)
		if !ok {
			t.Fatalf("missing generated model %s/%s", ref.provider, ref.id)
		}
		if !requiresGoogleToolCallID(model) {
			t.Errorf("%s/%s: requiresGoogleToolCallID = false, want true", ref.provider, ref.id)
		}
		if !newGoogleToolCallIDNormalizer(model).emit {
			t.Errorf("%s/%s: tool call IDs would not be emitted", ref.provider, ref.id)
		}
		if !googleSupportsStrictTools(model) {
			t.Errorf("%s/%s: googleSupportsStrictTools = false, want true", ref.provider, ref.id)
		}
	}

	// Vertex gemini-robotics-er-2-preview cannot disable thinking and falls back to MINIMAL.
	roboticsVertex, ok := sigma.GetModel(sigma.ProviderGoogleVertex, "gemini-robotics-er-2-preview")
	if !ok {
		t.Fatal("missing google-vertex/gemini-robotics-er-2-preview")
	}
	if got := googleDisabledThinkingConfig(roboticsVertex); got["thinkingLevel"] != "MINIMAL" {
		t.Fatalf("vertex robotics disabled thinking = %#v, want thinkingLevel MINIMAL", got)
	}

	// Explicit thinkingConfig: "level" overrides legacy version detection on unversioned custom IDs.
	customLevel := sigma.Model{
		ID:               "gemini-2-custom-alias",
		Provider:         sigma.ProviderGoogle,
		API:              sigma.APIGoogleGenerativeAI,
		SupportsThinking: true,
		ProviderMetadata: map[string]any{"thinkingConfig": "level"},
	}
	thinking, err := googleThinkingConfig(customLevel, sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh})
	if err != nil {
		t.Fatalf("custom level model: %v", err)
	}
	if thinking["thinkingLevel"] != "HIGH" {
		t.Fatalf("custom level thinking = %#v, want thinkingLevel HIGH", thinking)
	}

	// Gemini 4 Hydrogen and Neon accept xhigh on both Google and Vertex.
	for _, provider := range []sigma.ProviderID{sigma.ProviderGoogle, sigma.ProviderGoogleVertex} {
		for _, id := range []sigma.ModelID{"gemini-4-hydrogen", "gemini-4-neon"} {
			model, ok := sigma.GetModel(provider, id)
			if !ok {
				t.Fatalf("missing generated model %s/%s", provider, id)
			}
			cfg, err := googleThinkingConfig(model, sigma.Options{ReasoningLevel: sigma.ThinkingLevelXHigh})
			if err != nil {
				t.Fatalf("%s/%s xhigh: %v", provider, id, err)
			}
			if cfg["thinkingLevel"] != "XHIGH" {
				t.Fatalf("%s/%s xhigh config = %#v, want thinkingLevel XHIGH", provider, id, cfg)
			}
		}
	}
}

func TestGoogleDisabledThinkingRespectsCapabilityAndDeclaredFormat(t *testing.T) {
	t.Parallel()

	t.Run("gemini-2.5-pro with thinkingConfig budget preserves minimum 128 budget", func(t *testing.T) {
		t.Parallel()

		pro, ok := sigma.GetModel(sigma.ProviderGoogle, "gemini-2.5-pro")
		if !ok {
			t.Fatal("missing google/gemini-2.5-pro")
		}
		meta := make(map[string]any, len(pro.ProviderMetadata)+1)
		for k, v := range pro.ProviderMetadata {
			meta[k] = v
		}
		meta["thinkingConfig"] = "budget"
		pro.ProviderMetadata = meta

		got := googleDisabledThinkingConfig(pro)
		if got["thinkingBudget"] != 128 {
			t.Fatalf("gemini-2.5-pro disabled thinking = %#v, want thinkingBudget 128", got)
		}
		if _, hasLevel := got["thinkingLevel"]; hasLevel {
			t.Fatalf("gemini-2.5-pro disabled thinking unexpectedly set thinkingLevel: %#v", got)
		}
	})

	t.Run("unmapped budget model that cannot disable thinking uses legacy minimum budget", func(t *testing.T) {
		t.Parallel()

		model := sigma.Model{
			ID:                        "gemini-2.5-pro-custom",
			Provider:                  sigma.ProviderGoogle,
			API:                       sigma.APIGoogleGenerativeAI,
			SupportsThinking:          true,
			UnsupportedThinkingLevels: []sigma.ThinkingLevel{sigma.ThinkingLevelOff},
			ProviderMetadata:          map[string]any{"thinkingConfig": "budget"},
		}
		got := googleDisabledThinkingConfig(model)
		if got["thinkingBudget"] != 128 {
			t.Fatalf("disabled thinking = %#v, want thinkingBudget 128", got)
		}
	})

	t.Run("gemini-flash-latest with thinkingConfig level uses thinkingLevel MINIMAL instead of budget 0", func(t *testing.T) {
		t.Parallel()

		for _, id := range []sigma.ModelID{"gemini-flash-latest", "gemini-flash-lite-latest"} {
			model, ok := sigma.GetModel(sigma.ProviderGoogle, id)
			if !ok {
				t.Fatalf("missing google/%s", id)
			}
			got := googleDisabledThinkingConfig(model)
			if got["thinkingLevel"] != "MINIMAL" {
				t.Fatalf("%s disabled thinking = %#v, want thinkingLevel MINIMAL", id, got)
			}
			if _, hasBudget := got["thinkingBudget"]; hasBudget {
				t.Fatalf("%s disabled thinking unexpectedly set thinkingBudget: %#v", id, got)
			}
		}
	})

	t.Run("gemini-pro-latest with thinkingConfig level uses LOW", func(t *testing.T) {
		t.Parallel()

		model, ok := sigma.GetModel(sigma.ProviderGoogle, "gemini-pro-latest")
		if !ok {
			t.Fatal("missing google/gemini-pro-latest")
		}
		got := googleDisabledThinkingConfig(model)
		if got["thinkingLevel"] != "LOW" {
			t.Fatalf("gemini-pro-latest disabled thinking = %#v, want thinkingLevel LOW", got)
		}
	})

	t.Run("explicit thinkingConfig budget applies to enabled reasoning on unversioned and Gemini 3+ IDs", func(t *testing.T) {
		t.Parallel()

		for _, id := range []sigma.ModelID{"gemini-custom-alias", "gemini-3-custom-budget"} {
			model := sigma.Model{
				ID:               id,
				Provider:         sigma.ProviderGoogle,
				API:              sigma.APIGoogleGenerativeAI,
				SupportsThinking: true,
				ProviderMetadata: map[string]any{"thinkingConfig": "budget"},
			}
			got, err := googleThinkingConfig(model, sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh})
			if err != nil {
				t.Fatalf("%s: googleThinkingConfig returned error: %v", id, err)
			}
			if got["thinkingBudget"] != -1 {
				t.Fatalf("%s: thinking = %#v, want thinkingBudget -1", id, got)
			}
			if _, hasLevel := got["thinkingLevel"]; hasLevel {
				t.Fatalf("%s: thinking unexpectedly set thinkingLevel: %#v", id, got)
			}
		}
	})
}
