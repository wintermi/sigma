// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package radius

import (
	"encoding/json"
	"testing"

	"github.com/wintermi/sigma"
)

// The gateway reports reasoning tokens and 1-hour cache writes as subsets of
// output and cache writes. Before the fix both were dropped, so thinking
// tokens went unreported and 1-hour cache writes were priced at the 5-minute
// rate.
func TestRadiusUsageKeepsReasoningAndLongCacheWrites(t *testing.T) {
	t.Parallel()

	var decoded radiusUsage
	if err := json.Unmarshal([]byte(`{"input":10,"output":20,"cacheRead":0,"cacheWrite":8,"cacheWrite1h":5,"reasoning":12,"totalTokens":38}`), &decoded); err != nil {
		t.Fatal(err)
	}
	got := usage(&decoded, sigma.Model{Provider: sigma.ProviderRadius, ID: "gateway-model"})
	if got.ThinkingTokens != 12 {
		t.Fatalf("thinking tokens = %d, want 12", got.ThinkingTokens)
	}
	if got.LongCacheWriteInputTokens != 5 {
		t.Fatalf("long cache write tokens = %d, want 5", got.LongCacheWriteInputTokens)
	}
}
