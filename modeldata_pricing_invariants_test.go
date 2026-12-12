// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"math"
	"strings"
	"testing"
)

func roundedCost(value float64) float64 {
	return math.Round(value*1e6) / 1e6
}

// AWS prices in-region Claude requests at 1.1x the global profile: the
// geographic inference profiles, and the bare model IDs, which run in the
// request's region.
func TestBedrockRegionalClaudeProfilesCarryRegionalPremium(t *testing.T) {
	t.Parallel()
	registry := NewRegistry()
	if err := registerBuiltinTextModels(registry); err != nil {
		t.Fatal(err)
	}
	checked, bare := 0, 0
	for _, model := range registry.ListModels() {
		id := string(model.ID)
		regional := strings.HasPrefix(id, "anthropic.claude")
		for _, prefix := range []string{"us.", "eu.", "jp.", "au.", "apac."} {
			regional = regional || strings.HasPrefix(id, prefix)
		}
		if model.Provider != ProviderAmazonBedrock || !strings.Contains(id, "anthropic.claude") || !regional {
			continue
		}
		suffix := id[strings.Index(id, "anthropic.claude"):]
		global, ok := registry.Model(ProviderAmazonBedrock, ModelID("global."+suffix))
		if !ok {
			continue
		}
		checked++
		if id == suffix {
			bare++
		}
		pairs := [][2]float64{
			{model.InputCostPerMillion, global.InputCostPerMillion},
			{model.OutputCostPerMillion, global.OutputCostPerMillion},
			{model.CacheReadInputCostPerMillion, global.CacheReadInputCostPerMillion},
			{model.CacheWriteInputCostPerMillion, global.CacheWriteInputCostPerMillion},
		}
		if len(model.CostTiers) != len(global.CostTiers) {
			t.Errorf("%s has %d cost tiers, want the global profile's %d", id, len(model.CostTiers), len(global.CostTiers))
			continue
		}
		for i, tier := range model.CostTiers {
			globalTier := global.CostTiers[i]
			if tier.InputTokensAbove != globalTier.InputTokensAbove {
				t.Errorf("%s tier %d starts above %d tokens, want %d", id, i, tier.InputTokensAbove, globalTier.InputTokensAbove)
			}
			pairs = append(pairs,
				[2]float64{tier.InputCostPerMillion, globalTier.InputCostPerMillion},
				[2]float64{tier.OutputCostPerMillion, globalTier.OutputCostPerMillion},
				[2]float64{tier.CacheReadInputCostPerMillion, globalTier.CacheReadInputCostPerMillion},
				[2]float64{tier.CacheWriteInputCostPerMillion, globalTier.CacheWriteInputCostPerMillion},
			)
		}
		for _, pair := range pairs {
			if roundedCost(pair[0]) != roundedCost(pair[1]*1.1) {
				t.Errorf("%s cost %v, want 1.1x global %v", id, pair[0], pair[1])
			}
		}
	}
	if checked == 0 || bare == 0 {
		t.Fatalf("checked %d regional Bedrock Claude rows, %d of them bare IDs; want both", checked, bare)
	}
}

// Mistral bills cached prompt tokens at a tenth of the input rate. The listed
// rows have no published cached rate in the reference catalog.
func TestMistralRowsPriceCachedInput(t *testing.T) {
	t.Parallel()
	registry := NewRegistry()
	if err := registerBuiltinTextModels(registry); err != nil {
		t.Fatal(err)
	}
	withoutCachedRate := map[ModelID]bool{"mistral-medium-3-5": true}
	for _, model := range registry.ListModels() {
		if model.Provider == ProviderMistral && model.InputCostPerMillion > 0 && !withoutCachedRate[model.ID] && roundedCost(model.CacheReadInputCostPerMillion) != roundedCost(model.InputCostPerMillion/10) {
			t.Errorf("%s cache read = %v, want %v", model.ID, model.CacheReadInputCostPerMillion, model.InputCostPerMillion/10)
		}
	}
}
