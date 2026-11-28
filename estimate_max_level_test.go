// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Catalog models map the max level to a provider value such as "max", which
// is not a token count. Before the fix max then reserved no thinking budget,
// less than xhigh, and did not raise the visible output cap.
func TestReasoningBudgetForContextReservesThinkingAtMax(t *testing.T) {
	t.Parallel()

	maxLevel := sigma.ThinkingLevel("max")
	model := sigma.Model{
		ID: "budget-test", Provider: "custom", SupportsThinking: true,
		ContextWindow: 200000, MaxOutputTokens: 64000,
		ThinkingLevelMap: map[sigma.ThinkingLevel]string{sigma.ThinkingLevelXHigh: "xhigh", maxLevel: "max"},
	}
	req := sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}

	atMax := sigma.ReasoningBudgetForContext(model, req, maxLevel, 2048)
	atXHigh := sigma.ReasoningBudgetForContext(model, req, sigma.ThinkingLevelXHigh, 2048)
	if atMax.ThinkingBudgetTokens == 0 || atMax.ThinkingBudgetTokens < atXHigh.ThinkingBudgetTokens {
		t.Fatalf("max thinking budget = %d, want at least the xhigh budget %d", atMax.ThinkingBudgetTokens, atXHigh.ThinkingBudgetTokens)
	}
	if got, want := atMax.MaxTokens, 2048+atMax.ThinkingBudgetTokens; got != want {
		t.Fatalf("max tokens = %d, want the visible cap plus the thinking budget, %d", got, want)
	}
}
