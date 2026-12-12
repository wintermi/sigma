// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

func TestEstimateTextTokensRoundsUp(t *testing.T) {
	t.Parallel()

	if got, want := sigma.EstimateTextTokens("12345"), 2; got != want {
		t.Fatalf("EstimateTextTokens = %d, want %d", got, want)
	}
	if got, want := sigma.EstimateTextTokens("ééééé"), 2; got != want {
		t.Fatalf("EstimateTextTokens unicode = %d, want %d", got, want)
	}
	// Estimates use 3.5 characters per token so context-based output limits
	// leave room for denser tokenizers.
	if got, want := sigma.EstimateTextTokens("12345678"), 3; got != want {
		t.Fatalf("EstimateTextTokens 8 characters = %d, want %d", got, want)
	}
	if got, want := sigma.EstimateTextTokens("1234567"), 2; got != want {
		t.Fatalf("EstimateTextTokens 7 characters = %d, want %d", got, want)
	}
}

func TestEstimateRequestTokensWithoutUsageAnchor(t *testing.T) {
	t.Parallel()

	req := sigma.Request{
		SystemPrompt: "1234",
		Messages: []sigma.Message{
			sigma.UserContent(
				sigma.Text("12345"),
				sigma.ImageURL("image/png", "https://example.test/image.png"),
				sigma.DocumentFileID("application/pdf", "input.pdf", "file_123"),
			),
			{
				Role: sigma.RoleAssistant,
				Content: []sigma.ContentBlock{
					sigma.Thinking("123456789", "sig"),
					sigma.ToolCallBlock("call_1", "tool", map[string]any{"q": "1234"}),
				},
			},
			sigma.ToolResult("call_1", "1234"),
		},
	}

	estimate := sigma.EstimateRequestTokens(req)
	if got, want := estimate.Tokens, 2415; got != want {
		t.Fatalf("EstimateRequestTokens tokens = %d, want %d", got, want)
	}
	if estimate.LastUsageMessageIndex != nil {
		t.Fatalf("last usage message index = %v, want nil", *estimate.LastUsageMessageIndex)
	}
	if got, want := estimate.TrailingTokens, estimate.Tokens; got != want {
		t.Fatalf("trailing tokens = %d, want %d", got, want)
	}
}

func TestEstimateRequestTokensIgnoresToolResultUsage(t *testing.T) {
	t.Parallel()

	withoutUsage := sigma.Request{Messages: toolUsageMessages(nil)}
	withUsage := sigma.Request{Messages: toolUsageMessages(&sigma.Usage{TotalTokens: 1_000_000})}

	withoutEstimate := sigma.EstimateRequestTokens(withoutUsage)
	withEstimate := sigma.EstimateRequestTokens(withUsage)
	if !reflect.DeepEqual(withEstimate, withoutEstimate) {
		t.Fatalf("estimate with tool usage = %#v, want %#v", withEstimate, withoutEstimate)
	}
}

func TestEstimateRequestTokensIncludesTools(t *testing.T) {
	t.Parallel()

	req := sigma.Request{
		Messages: []sigma.Message{sigma.UserText("1234")},
		Tools: []sigma.Tool{{
			Name:        "x",
			InputSchema: sigma.Schema{"type": "object"},
		}},
	}

	estimate := sigma.EstimateRequestTokens(req)
	toolJSON := `[{"name":"x","inputSchema":{"type":"object"}}]`
	want := sigma.EstimateTextTokens("1234") + ((2*len(toolJSON) + 6) / 7)
	if got := estimate.Tokens; got != want {
		t.Fatalf("EstimateRequestTokens tokens = %d, want %d", got, want)
	}
}

func TestEstimateRequestTokensUsesLatestSuccessfulUsageAnchor(t *testing.T) {
	t.Parallel()

	req := sigma.Request{
		SystemPrompt: "this should be covered by provider usage",
		Messages: []sigma.Message{
			sigma.UserText("this should be covered by provider usage"),
			{
				Role:       sigma.RoleAssistant,
				Content:    []sigma.ContentBlock{sigma.Text("covered")},
				StopReason: sigma.StopReasonEndTurn,
				Usage:      &sigma.Usage{TotalTokens: 200},
			},
			sigma.UserText("12345"),
			{
				Role:       sigma.RoleAssistant,
				Content:    []sigma.ContentBlock{sigma.Text("12345678")},
				StopReason: sigma.StopReasonAborted,
				Usage:      &sigma.Usage{TotalTokens: 999},
			},
		},
		Tools: []sigma.Tool{{
			Name:        "covered_by_usage",
			InputSchema: sigma.Schema{"type": "object"},
		}},
	}

	estimate := sigma.EstimateRequestTokens(req)
	if got, want := estimate.Tokens, 205; got != want {
		t.Fatalf("EstimateRequestTokens tokens = %d, want %d", got, want)
	}
	if got, want := estimate.UsageTokens, 200; got != want {
		t.Fatalf("usage tokens = %d, want %d", got, want)
	}
	if got, want := estimate.TrailingTokens, 5; got != want {
		t.Fatalf("trailing tokens = %d, want %d", got, want)
	}
	if estimate.LastUsageMessageIndex == nil || *estimate.LastUsageMessageIndex != 1 {
		t.Fatalf("last usage message index = %v, want 1", estimate.LastUsageMessageIndex)
	}
}

func TestEstimateRequestTokensUsesUsageTotalFallback(t *testing.T) {
	t.Parallel()

	req := sigma.Request{
		Messages: []sigma.Message{{
			Role: sigma.RoleAssistant,
			Usage: &sigma.Usage{
				InputTokens:           3,
				OutputTokens:          4,
				CacheReadInputTokens:  5,
				CacheWriteInputTokens: 6,
				ToolUseInputTokens:    7,
			},
		}},
	}

	estimate := sigma.EstimateRequestTokens(req)
	if got, want := estimate.Tokens, 25; got != want {
		t.Fatalf("EstimateRequestTokens tokens = %d, want %d", got, want)
	}
}

func TestMaxTokensForContext(t *testing.T) {
	t.Parallel()

	usageAnchoredReq := sigma.Request{Messages: []sigma.Message{
		sigma.UserText("covered by provider usage"),
		{
			Role:       sigma.RoleAssistant,
			StopReason: sigma.StopReasonEndTurn,
			Usage:      &sigma.Usage{TotalTokens: 800},
		},
		sigma.UserText("12345678"),
	}}
	shortReq := sigma.Request{Messages: []sigma.Message{sigma.UserText("12345678")}}

	tests := []struct {
		name      string
		model     sigma.Model
		req       sigma.Request
		requested int
		want      int
	}{
		{
			name:      "uses requested cap when context allows",
			model:     sigma.Model{ContextWindow: 5000, MaxOutputTokens: 1000},
			req:       shortReq,
			requested: 100,
			want:      100,
		},
		{
			name:      "clamps requested cap to model output cap",
			model:     sigma.Model{ContextWindow: 50000, MaxOutputTokens: 1000},
			req:       shortReq,
			requested: 2000,
			want:      1000,
		},
		{
			name:      "clamps to available context",
			model:     sigma.Model{ContextWindow: 5000, MaxOutputTokens: 1000},
			req:       shortReq,
			requested: 1000,
			want:      901,
		},
		{
			name:      "uses usage anchored estimate",
			model:     sigma.Model{ContextWindow: 5000, MaxOutputTokens: 1000},
			req:       usageAnchoredReq,
			requested: 1000,
			want:      101,
		},
		{
			name:      "keeps positive budget for overfull context",
			model:     sigma.Model{ContextWindow: 4098, MaxOutputTokens: 1000},
			req:       sigma.Request{Messages: []sigma.Message{sigma.UserText("123456789")}},
			requested: 1000,
			want:      1,
		},
		{
			name:      "unknown context applies requested cap",
			model:     sigma.Model{MaxOutputTokens: 500},
			req:       shortReq,
			requested: 250,
			want:      250,
		},
		{
			name:      "unknown context applies model cap",
			model:     sigma.Model{MaxOutputTokens: 500},
			req:       shortReq,
			requested: 0,
			want:      500,
		},
		{
			name:      "without usable cap returns zero",
			model:     sigma.Model{ContextWindow: 5000},
			req:       shortReq,
			requested: 0,
			want:      0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := sigma.MaxTokensForContext(tt.model, tt.req, tt.requested); got != tt.want {
				t.Fatalf("MaxTokensForContext = %d, want %d", got, tt.want)
			}
		})
	}

	// Routers such as OpenRouter count input up to 12% higher than the estimate
	// and reject input plus max_tokens above the window, so the cap leaves a
	// proportional margin while it still allows a useful amount of output.
	t.Run("leaves room for input overcount", func(t *testing.T) {
		t.Parallel()

		request := func(chars int) sigma.Request {
			return sigma.Request{Messages: []sigma.Message{sigma.UserText(strings.Repeat("a", chars))}}
		}

		large := sigma.Model{ContextWindow: 1_000_000, MaxOutputTokens: 1_000_000}
		req := request(1_750_000)
		input := sigma.EstimateRequestTokens(req).Tokens
		got := sigma.MaxTokensForContext(large, req, 0)
		if overcounted := input + input*12/100; overcounted+got > large.ContextWindow {
			t.Fatalf("cap %d with input %d does not fit a 12%% overcount in %d", got, input, large.ContextWindow)
		}

		// Near a full window the percentage margin would leave too little output,
		// so only the fixed margin is kept.
		small := sigma.Model{ContextWindow: 200_000, MaxOutputTokens: 64_000}
		req = request(630_000)
		input = sigma.EstimateRequestTokens(req).Tokens
		if got, want := sigma.MaxTokensForContext(small, req, 0), small.ContextWindow-input-4096; got != want {
			t.Fatalf("near-full cap = %d, want %d", got, want)
		}
	})
}

func TestReasoningBudgetForContext(t *testing.T) {
	t.Parallel()

	shortReq := sigma.Request{Messages: []sigma.Message{sigma.UserText("12345678")}}
	usageAnchoredReq := sigma.Request{Messages: []sigma.Message{
		sigma.UserText("covered by provider usage"),
		{
			Role:       sigma.RoleAssistant,
			StopReason: sigma.StopReasonEndTurn,
			Usage:      &sigma.Usage{TotalTokens: 800},
		},
		sigma.UserText("12345678"),
	}}

	tests := []struct {
		name       string
		model      sigma.Model
		req        sigma.Request
		level      sigma.ThinkingLevel
		visibleCap int
		want       sigma.ReasoningBudget
	}{
		{
			name:       "adds thinking to visible cap",
			model:      sigma.Model{ContextWindow: 50000, MaxOutputTokens: 20000},
			req:        shortReq,
			level:      sigma.ThinkingLevelMedium,
			visibleCap: 2048,
			want:       sigma.ReasoningBudget{MaxTokens: 10240, ThinkingBudgetTokens: 8192},
		},
		{
			name:       "clamps to model and preserves visible output",
			model:      sigma.Model{ContextWindow: 50000, MaxOutputTokens: 6000},
			req:        shortReq,
			level:      sigma.ThinkingLevelMedium,
			visibleCap: 2048,
			want:       sigma.ReasoningBudget{MaxTokens: 6000, ThinkingBudgetTokens: 4976},
		},
		{
			name:       "uses usage anchored estimate",
			model:      sigma.Model{ContextWindow: 5000, MaxOutputTokens: 20000},
			req:        usageAnchoredReq,
			level:      sigma.ThinkingLevelLow,
			visibleCap: 2000,
			want:       sigma.ReasoningBudget{MaxTokens: 101},
		},
		{
			name:       "empty level has no thinking budget",
			model:      sigma.Model{MaxOutputTokens: 1000},
			req:        shortReq,
			level:      "",
			visibleCap: 500,
			want:       sigma.ReasoningBudget{MaxTokens: 500},
		},
		{
			name:       "off level has no thinking budget",
			model:      sigma.Model{MaxOutputTokens: 1000},
			req:        shortReq,
			level:      sigma.ThinkingLevelOff,
			visibleCap: 500,
			want:       sigma.ReasoningBudget{MaxTokens: 500},
		},
		{
			name: "uses numeric provider thinking level",
			model: sigma.Model{
				ContextWindow:   50000,
				MaxOutputTokens: 20000,
				ThinkingLevelMap: map[sigma.ThinkingLevel]string{
					sigma.ThinkingLevelHigh: "4096",
				},
			},
			req:        shortReq,
			level:      sigma.ThinkingLevelHigh,
			visibleCap: 1000,
			want:       sigma.ReasoningBudget{MaxTokens: 5096, ThinkingBudgetTokens: 4072},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := sigma.ReasoningBudgetForContext(tt.model, tt.req, tt.level, tt.visibleCap); got != tt.want {
				t.Fatalf("ReasoningBudgetForContext(%q) = %+v, want %+v", tt.level, got, tt.want)
			}
		})
	}

	// Catalog models map the max level to a provider value such as "max", which
	// is not a token count. Before the fix max then reserved no thinking budget,
	// less than xhigh, and did not raise the visible output cap.
	t.Run("reserves thinking at max", func(t *testing.T) {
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
	})
}
