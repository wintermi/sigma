// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package main

import (
	"bytes"
	"go/format"
	"os"
	"strings"
	"testing"

	"github.com/wintermi/sigma/internal/modeldata"
)

func TestRenderGeneratedFilesIsDeterministic(t *testing.T) {
	t.Parallel()

	catalog, err := modeldata.Load("../../internal/modeldata/catalog.json")
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	firstText, err := format.Source(renderTextModels(catalog))
	if err != nil {
		t.Fatalf("format first text models: %v", err)
	}
	secondText, err := format.Source(renderTextModels(catalog))
	if err != nil {
		t.Fatalf("format second text models: %v", err)
	}
	if !bytes.Equal(firstText, secondText) {
		t.Fatal("text model rendering was not deterministic")
	}

	firstImages, err := format.Source(renderImageModels(catalog))
	if err != nil {
		t.Fatalf("format first image models: %v", err)
	}
	secondImages, err := format.Source(renderImageModels(catalog))
	if err != nil {
		t.Fatalf("format second image models: %v", err)
	}
	if !bytes.Equal(firstImages, secondImages) {
		t.Fatal("image model rendering was not deterministic")
	}
	firstEmbeddings, err := format.Source(renderEmbeddingModels(catalog))
	if err != nil {
		t.Fatalf("format first embedding models: %v", err)
	}
	secondEmbeddings, err := format.Source(renderEmbeddingModels(catalog))
	if err != nil {
		t.Fatalf("format second embedding models: %v", err)
	}
	if !bytes.Equal(firstEmbeddings, secondEmbeddings) {
		t.Fatal("embedding model rendering was not deterministic")
	}
	if !strings.Contains(string(firstText), "Source snapshot date: "+catalog.SnapshotDate) {
		t.Fatal("generated text models missing source snapshot date")
	}
	if !strings.Contains(string(firstText), "https://platform.openai.com/docs/models") {
		t.Fatal("generated text models missing source URL")
	}
}

// The generated files are checked in, so CI must catch a hand edit to them or
// a catalog change made without running go generate.
func TestCheckedInGeneratedFilesMatchCatalog(t *testing.T) {
	t.Parallel()

	catalog, err := modeldata.Load("../../internal/modeldata/catalog.json")
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	for _, file := range []struct {
		path   string
		render func(modeldata.Catalog) []byte
	}{
		{path: "../../models_generated.go", render: renderTextModels},
		{path: "../../image_models_generated.go", render: renderImageModels},
		{path: "../../embedding_models_generated.go", render: renderEmbeddingModels},
	} {
		want, err := format.Source(file.render(catalog))
		if err != nil {
			t.Fatalf("format %s: %v", file.path, err)
		}
		got, err := os.ReadFile(file.path)
		if err != nil {
			t.Fatalf("ReadFile returned error: %v", err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s does not match internal/modeldata/catalog.json; run mise run go:generate", file.path)
		}
	}
}

func TestRenderTextModelsIncludesGrammarToolCompatibility(t *testing.T) {
	t.Parallel()

	catalog := modeldata.Catalog{TextModels: []modeldata.TextModel{{
		ID:       "grammar-compatible",
		Provider: "custom",
		API:      "openai-completions",
		OpenAICompletionsCompat: &modeldata.OpenAICompletionsCompat{
			SupportsGrammarTools: "supported",
		},
	}}}

	rendered := string(renderTextModels(catalog))
	if !strings.Contains(rendered, "SupportsGrammarTools: OpenAICompatSupport(\"supported\")") {
		t.Fatalf("generated text models omitted grammar compatibility: %s", rendered)
	}
}

func TestRenderTextModelsIncludesAnthropicFallbackPricing(t *testing.T) {
	t.Parallel()

	catalog := modeldata.Catalog{TextModels: []modeldata.TextModel{
		{
			ID:       "requested",
			Provider: "anthropic",
			API:      "anthropic-messages",
			AnthropicMessagesCompat: &modeldata.AnthropicMessagesCompat{
				SupportsMidConversationEffort: "supported",
				AllowedFallbackModels:         []string{"fallback"},
			},
		},
		{
			ID:       "fallback",
			Provider: "anthropic",
			API:      "anthropic-messages",
			Cost: modeldata.Cost{
				InputPerMillion:           5,
				OutputPerMillion:          25,
				CacheReadInputPerMillion:  0.5,
				CacheWriteInputPerMillion: 6.25,
				Currency:                  "USD",
				Tiers: []modeldata.CostTier{{
					InputTokensAbove: 200_000,
					InputPerMillion:  10,
					OutputPerMillion: 37.5,
				}},
			},
		},
	}}

	rendered := string(renderTextModels(catalog))
	for _, want := range []string{
		`Model: ModelID("fallback")`,
		"InputCostPerMillion: 5",
		"OutputCostPerMillion: 25",
		"CacheReadInputCostPerMillion: 0.5",
		"CacheWriteInputCostPerMillion: 6.25",
		"InputTokensAbove: 200000",
		`CostCurrency: "USD"`,
		`SupportsMidConversationEffort: AnthropicCompatSupport("supported")`,
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("generated fallback metadata omitted %q: %s", want, rendered)
		}
	}
}

func TestRenderTextModelsIncludesFinishReasonCompatibility(t *testing.T) {
	t.Parallel()

	catalog := modeldata.Catalog{TextModels: []modeldata.TextModel{{
		ID:       "finish-reason-compatible",
		Provider: "custom",
		API:      "openai-completions",
		OpenAICompletionsCompat: &modeldata.OpenAICompletionsCompat{
			SupportsFinishReason: "unsupported",
		},
	}}}

	rendered := string(renderTextModels(catalog))
	if !strings.Contains(rendered, "SupportsFinishReason: OpenAICompatSupport(\"unsupported\")") {
		t.Fatalf("generated text models omitted finish-reason compatibility: %s", rendered)
	}
}

func TestRenderTextModelsIncludesThinkingTokenBudgetCompatibility(t *testing.T) {
	t.Parallel()

	catalog := modeldata.Catalog{TextModels: []modeldata.TextModel{{
		ID:       "thinking-budget-compatible",
		Provider: "custom",
		API:      "openai-completions",
		OpenAICompletionsCompat: &modeldata.OpenAICompletionsCompat{
			SupportsThinkingTokenBudget: "supported",
			ThinkingTokenBudgetField:    "thinking_budget_tokens",
		},
	}}}

	rendered := string(renderTextModels(catalog))
	if !strings.Contains(rendered, "SupportsThinkingTokenBudget: OpenAICompatSupport(\"supported\")") {
		t.Fatalf("generated text models omitted thinking-token-budget compatibility: %s", rendered)
	}
	if !strings.Contains(rendered, "ThinkingTokenBudgetField: OpenAICompletionsThinkingTokenBudgetField(\"thinking_budget_tokens\")") {
		t.Fatalf("generated text models omitted thinking-token-budget field: %s", rendered)
	}
}

func TestRenderTextModelsIncludesExplicitPromptCacheCompatibility(t *testing.T) {
	t.Parallel()

	catalog := modeldata.Catalog{TextModels: []modeldata.TextModel{{
		ID:       "explicit-prompt-cache-compatible",
		Provider: "openai",
		API:      "openai-responses",
		OpenAIResponsesCompat: &modeldata.OpenAIResponsesCompat{
			SupportsExplicitPromptCacheMode: true,
		},
	}}}

	rendered := string(renderTextModels(catalog))
	if !strings.Contains(rendered, "SupportsExplicitPromptCacheMode: true") {
		t.Fatalf("generated text models omitted explicit prompt-cache compatibility: %s", rendered)
	}
}

func TestRenderTextModelsIncludesOpenRouterRoutingPreferences(t *testing.T) {
	t.Parallel()

	allow := true
	catalog := modeldata.Catalog{TextModels: []modeldata.TextModel{{
		ID:       "openrouter-routed",
		Provider: "openrouter",
		API:      "openai-completions",
		OpenAICompletionsCompat: &modeldata.OpenAICompletionsCompat{
			OpenRouterRouting: &modeldata.OpenRouterRoutingPreference{
				AllowFallbacks:         &allow,
				Quantizations:          []string{"fp16", "int8"},
				MaxPrice:               map[string]any{"prompt": 1.5, "completion": "2.5"},
				PreferredMinThroughput: map[string]any{"p50": float64(40)},
				PreferredMaxLatency:    float64(3),
				Sort:                   map[string]any{"by": "latency", "partition": "model"},
			},
		},
	}}}

	formatted, err := format.Source(renderTextModels(catalog))
	if err != nil {
		t.Fatalf("format text models: %v", err)
	}
	// Alignment is gofmt's concern; compare without spacing.
	compact := strings.NewReplacer(" ", "", "\t", "").Replace(string(formatted))
	for _, want := range []string{
		`AllowFallbacks:generatedBoolPtr(true),`,
		`Quantizations:[]string{"fp16","int8"},`,
		`"completion":"2.5",`,
		`"prompt":1.5,`,
		`PreferredMinThroughput:map[string]any{"p50":40},`,
		`PreferredMaxLatency:3,`,
		`Sort:map[string]any{"by":"latency","partition":"model"},`,
	} {
		if !strings.Contains(compact, want) {
			t.Fatalf("generated text models omitted %s: %s", want, formatted)
		}
	}
}

func TestRenderCatalogReportSummarizesProviderAPIBuckets(t *testing.T) {
	t.Parallel()

	report := renderCatalogReport(modeldata.Catalog{
		SnapshotDate: "2026-06-10",
		Sources: []modeldata.Source{
			{Name: "one", URL: "https://example.test/one"},
			{Name: "two", URL: "https://example.test/two"},
		},
		TextModels: []modeldata.TextModel{
			{Provider: "z-provider", API: "chat", SupportsTools: true, SupportsThinking: true},
			{Provider: "a-provider", API: "chat", SupportsTools: true},
			{Provider: "a-provider", API: "responses", ThinkingLevelMap: map[string]string{"high": "high"}},
		},
		ImageModels: []modeldata.ImageModel{
			{Provider: "openrouter", API: "openrouter-images"},
		},
		EmbeddingModels: []modeldata.EmbeddingModel{
			{Provider: "openai", API: "openai-embeddings"},
			{Provider: "openai", API: "openai-embeddings"},
		},
	})

	for _, want := range []string{
		"Catalog snapshot: 2026-06-10\n",
		"Sources: 2\n",
		"Text models: 3 (tools: 2, reasoning: 2)\n",
		"  a-provider / chat: 1\n",
		"  a-provider / responses: 1\n",
		"  z-provider / chat: 1\n",
		"Image models: 1\n",
		"  openrouter / openrouter-images: 1\n",
		"Embedding models: 2\n",
		"  openai / openai-embeddings: 2\n",
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("catalog report missing %q:\n%s", want, report)
		}
	}
	if strings.Index(report, "a-provider / chat") > strings.Index(report, "z-provider / chat") {
		t.Fatalf("catalog report buckets are not sorted:\n%s", report)
	}
}

func TestRenderCatalogDiffReportsCandidateChanges(t *testing.T) {
	t.Parallel()

	base := modeldata.Catalog{
		SnapshotDate: "2026-06-10",
		TextModels: []modeldata.TextModel{
			{
				ID:              "unchanged-text",
				Provider:        "z-provider",
				API:             "chat",
				Name:            "Unchanged Text",
				Cost:            modeldata.Cost{InputPerMillion: 1, OutputPerMillion: 2, Currency: "USD"},
				MaxOutputTokens: 1000,
			},
			{
				ID:               "changed-text",
				Provider:         "a-provider",
				API:              "chat",
				Name:             "Old Text",
				Cost:             modeldata.Cost{InputPerMillion: 1, OutputPerMillion: 2, Currency: "USD"},
				MaxOutputTokens:  1000,
				ProviderMetadata: map[string]any{"route": "old"},
			},
			{ID: "removed-text", Provider: "a-provider", API: "chat", Name: "Removed Text"},
		},
		ImageModels: []modeldata.ImageModel{
			{
				ID:       "changed-image",
				Provider: "openrouter",
				API:      "openrouter-images",
				Name:     "Changed Image",
				Headers:  map[string]string{"X-Old": "old"},
			},
		},
		EmbeddingModels: []modeldata.EmbeddingModel{
			{
				ID:                  "changed-embedding",
				Provider:            "openai",
				API:                 "openai-embeddings",
				Name:                "Changed Embedding",
				DefaultDimensions:   1536,
				ProviderMetadata:    map[string]any{"family": "old"},
				InputCostPerMillion: 0.01,
			},
		},
	}
	candidate := modeldata.Catalog{
		SnapshotDate: "2026-06-20",
		TextModels: []modeldata.TextModel{
			{
				ID:       "added-text",
				Provider: "b-provider",
				API:      "chat",
				Name:     "Added Text",
			},
			{
				ID:              "unchanged-text",
				Provider:        "z-provider",
				API:             "chat",
				Name:            "Unchanged Text",
				Cost:            modeldata.Cost{InputPerMillion: 1, OutputPerMillion: 2, Currency: "USD"},
				MaxOutputTokens: 1000,
			},
			{
				ID:               "changed-text",
				Provider:         "a-provider",
				API:              "chat",
				Name:             "New Text",
				Cost:             modeldata.Cost{InputPerMillion: 3, OutputPerMillion: 2, Currency: "USD"},
				MaxOutputTokens:  2000,
				ProviderMetadata: map[string]any{"route": "new"},
			},
		},
		ImageModels: []modeldata.ImageModel{
			{
				ID:       "changed-image",
				Provider: "openrouter",
				API:      "openrouter-images",
				Name:     "Changed Image",
				Headers:  map[string]string{"X-New": "new"},
			},
		},
		EmbeddingModels: []modeldata.EmbeddingModel{
			{
				ID:                  "changed-embedding",
				Provider:            "openai",
				API:                 "openai-embeddings",
				Name:                "Changed Embedding",
				DefaultDimensions:   3072,
				ProviderMetadata:    map[string]any{"family": "new"},
				InputCostPerMillion: 0.01,
			},
		},
	}

	report := renderCatalogDiff(base, candidate)
	for _, want := range []string{
		"Catalog diff: 2026-06-10 -> 2026-06-20\n",
		"Text models: added 1, removed 1, changed 1, unchanged 1\n",
		"  Added:\n    + b-provider / chat / added-text\n",
		"  Removed:\n    - a-provider / chat / removed-text\n",
		"  Changed:\n    ~ a-provider / chat / changed-text: name, cost, maxOutputTokens, providerMetadata\n",
		"Image models: added 0, removed 0, changed 1, unchanged 0\n",
		"  Changed:\n    ~ openrouter / openrouter-images / changed-image: headers\n",
		"Embedding models: added 0, removed 0, changed 1, unchanged 0\n",
		"  Changed:\n    ~ openai / openai-embeddings / changed-embedding: defaultDimensions, providerMetadata\n",
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("catalog diff missing %q:\n%s", want, report)
		}
	}
}

func TestRenderCatalogDiffOrdersRowsDeterministically(t *testing.T) {
	t.Parallel()

	base := modeldata.Catalog{
		SnapshotDate: "2026-06-10",
		TextModels: []modeldata.TextModel{
			{ID: "z-removed", Provider: "z-provider", API: "chat"},
			{ID: "a-removed", Provider: "a-provider", API: "chat"},
		},
	}
	candidate := modeldata.Catalog{
		SnapshotDate: "2026-06-20",
		TextModels: []modeldata.TextModel{
			{ID: "z-added", Provider: "z-provider", API: "chat"},
			{ID: "a-added", Provider: "a-provider", API: "chat"},
		},
	}

	report := renderCatalogDiff(base, candidate)
	assertBefore(t, report, "+ a-provider / chat / a-added", "+ z-provider / chat / z-added")
	assertBefore(t, report, "- a-provider / chat / a-removed", "- z-provider / chat / z-removed")
}

func assertBefore(t *testing.T, value, before, after string) {
	t.Helper()

	beforeIndex := strings.Index(value, before)
	if beforeIndex < 0 {
		t.Fatalf("report missing %q:\n%s", before, value)
	}
	afterIndex := strings.Index(value, after)
	if afterIndex < 0 {
		t.Fatalf("report missing %q:\n%s", after, value)
	}
	if beforeIndex > afterIndex {
		t.Fatalf("%q appeared after %q:\n%s", before, after, value)
	}
}

func TestRenderTextModelsPreservesResponsesOutputTokenSupport(t *testing.T) {
	t.Parallel()
	for _, support := range []string{"", "supported", "unsupported"} {
		name := support
		if name == "" {
			name = "unspecified"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			catalog := modeldata.Catalog{TextModels: []modeldata.TextModel{{
				ID: "custom", Provider: "custom", API: "openai-responses",
				OpenAIResponsesCompat: &modeldata.OpenAIResponsesCompat{SupportsMaxOutputTokens: support},
			}}}
			rendered := string(renderTextModels(catalog))
			if support == "" {
				if strings.Contains(rendered, "SupportsMaxOutputTokens") {
					t.Fatal("unspecified support was emitted")
				}
			} else if !strings.Contains(rendered, `SupportsMaxOutputTokens: OpenAICompatSupport("`+support+`")`) {
				t.Fatalf("generated model lost output-token support: %s", rendered)
			}
		})
	}
}
