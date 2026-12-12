// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import "testing"

func TestGeneratedModelMetadataRegistersIntoFreshRegistry(t *testing.T) {
	t.Parallel()

	registry := NewRegistry()
	if err := registerBuiltinTextModels(registry); err != nil {
		t.Fatalf("registerBuiltinTextModels returned error: %v", err)
	}
	if err := registerBuiltinImageModels(registry); err != nil {
		t.Fatalf("registerBuiltinImageModels returned error: %v", err)
	}
	if err := registerBuiltinEmbeddingModels(registry); err != nil {
		t.Fatalf("registerBuiltinEmbeddingModels returned error: %v", err)
	}

	assertProviderConstantsHaveGeneratedTextMetadata(t, registry)
	assertGeneratedAnthropicStrictToolSupport(t, registry)
}

func assertProviderConstantsHaveGeneratedTextMetadata(t *testing.T, registry *Registry) {
	t.Helper()

	providers := map[ProviderID]bool{}
	for _, model := range registry.ListModels() {
		providers[model.Provider] = true
	}
	for _, provider := range []ProviderID{
		ProviderAmazonBedrock,
		ProviderAntLing,
		ProviderAnthropic,
		ProviderAzureOpenAIResponses,
		ProviderBaseten,
		ProviderCerebras,
		ProviderCloudflareAIGateway,
		ProviderCloudflareWorkersAI,
		ProviderDeepSeek,
		ProviderFireworks,
		ProviderGitHubCopilot,
		ProviderGoogle,
		ProviderGoogleVertex,
		ProviderGoogleVertexAnthropic,
		ProviderGoogleVertexOpenAI,
		ProviderGroq,
		ProviderHuggingFace,
		ProviderKimi,
		ProviderKimiCoding,
		ProviderMistral,
		ProviderMiniMax,
		ProviderMiniMaxCN,
		ProviderMoonshotAI,
		ProviderMoonshotAICN,
		ProviderNVIDIA,
		ProviderOpenAICodex,
		ProviderOpenAI,
		ProviderOpenCode,
		ProviderOpenCodeGo,
		ProviderOpenRouter,
		ProviderQwenTokenPlan,
		ProviderQwenTokenPlanIndividual,
		ProviderQwenTokenPlanCN,
		ProviderTogether,
		ProviderVercelAIGateway,
		ProviderXAI,
		ProviderXiaomi,
		ProviderXiaomiTokenPlanAMS,
		ProviderXiaomiTokenPlanCN,
		ProviderXiaomiTokenPlanSGP,
		ProviderZAI,
		ProviderZAICodingCN,
	} {
		if !providers[provider] {
			t.Fatalf("generated text metadata missing provider %q", provider)
		}
	}
}

func assertGeneratedAnthropicStrictToolSupport(t *testing.T, registry *Registry) {
	t.Helper()

	for _, model := range registry.ListModels() {
		if model.API != APIAnthropicMessages {
			continue
		}
		strictSupported := model.AnthropicMessagesCompat != nil &&
			model.AnthropicMessagesCompat.SupportsStrictTools == AnthropicCompatSupported
		// GitHub Copilot's Messages endpoint also accepts strict tools on Claude.
		strictProvider := model.Provider == ProviderAnthropic || model.Provider == ProviderGitHubCopilot
		if strictProvider && !strictSupported {
			t.Fatalf("%s/%s compatibility = %#v, want strict tools enabled", model.Provider, model.ID, model.AnthropicMessagesCompat)
		}
		if !strictProvider && strictSupported {
			t.Fatalf("%s/%s compatibility = %#v, want strict tools disabled", model.Provider, model.ID, model.AnthropicMessagesCompat)
		}
	}
}

func TestGeneratedModelMetadataOrder(t *testing.T) {
	t.Parallel()

	assertSortedModelOrder(t, builtinTextModels())
	assertSortedImageModelOrder(t, builtinImageModels())
}

func assertSortedModelOrder(t *testing.T, models []Model) {
	t.Helper()
	for i := 1; i < len(models); i++ {
		if modelOrderKey(models[i-1].Provider, string(models[i-1].API), models[i-1].ID) > modelOrderKey(models[i].Provider, string(models[i].API), models[i].ID) {
			t.Fatalf("text models are not sorted at %d: %s before %s", i, models[i-1].ID, models[i].ID)
		}
	}
}

func assertSortedImageModelOrder(t *testing.T, models []ImageModel) {
	t.Helper()
	for i := 1; i < len(models); i++ {
		if modelOrderKey(models[i-1].Provider, string(models[i-1].API), models[i-1].ID) > modelOrderKey(models[i].Provider, string(models[i].API), models[i].ID) {
			t.Fatalf("image models are not sorted at %d: %s before %s", i, models[i-1].ID, models[i].ID)
		}
	}
}

func modelOrderKey(provider ProviderID, api string, id ModelID) string {
	return string(provider) + "\x00" + api + "\x00" + string(id)
}

func assertMetadataString(t *testing.T, metadata map[string]any, key string, want string) {
	t.Helper()
	got, ok := metadata[key].(string)
	if !ok {
		t.Fatalf("metadata %q type = %T, want string", key, metadata[key])
	}
	if got != want {
		t.Fatalf("metadata %q = %q, want %q", key, got, want)
	}
}

func assertMetadataStrings(t *testing.T, metadata map[string]any, key string, want []string) {
	t.Helper()
	got, ok := metadata[key].([]string)
	if !ok {
		t.Fatalf("metadata %q type = %T, want []string", key, metadata[key])
	}
	if len(got) != len(want) {
		t.Fatalf("metadata %q length = %d, want %d", key, len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("metadata %q[%d] = %q, want %q", key, i, got[i], want[i])
		}
	}
}
