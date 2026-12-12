// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

func parseOpenRouterTestStream(t *testing.T, frames ...string) (sigma.AssistantMessage, error) {
	t.Helper()
	return parseNativeReasonTestStream(t, sigma.ProviderOpenRouter, "", frames...)
}

func parseNativeReasonTestStream(t *testing.T, provider sigma.ProviderID, baseURL string, frames ...string) (sigma.AssistantMessage, error) {
	t.Helper()

	ctx := context.Background()
	stream, writer := sigma.NewStream(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range stream.Events() {
		}
	}()
	var wire strings.Builder
	for _, frame := range frames {
		wire.WriteString("data: " + frame + "\n\n")
	}
	model := sigma.Model{Provider: provider, ID: "google/gemini-test"}
	final, err := parseCompletionsStream(ctx, strings.NewReader(wire.String()), writer, model, nil, openAICompletionsCompat(model, baseURL))
	writer.Close()
	<-done
	return final, err
}

// OpenRouter reports upstream finish reasons it has no failure case for as
// finish_reason "stop", naming the failure only in native_finish_reason.
// Before the fix Gemini's MALFORMED_RESPONSE after streamed reasoning ended
// the turn successfully with nothing but a thinking block.
func TestCompletionsStreamFlagsEmptyStopWithFailedNativeReason(t *testing.T) {
	t.Parallel()

	reasoning := `{"choices":[{"delta":{"reasoning":"Let me think."}}]}`
	tests := []struct {
		name    string
		frames  []string
		wantErr bool
	}{
		{
			name:    "reasoning only with a failed native reason",
			frames:  []string{reasoning, `{"choices":[{"delta":{},"finish_reason":"stop","native_finish_reason":"MALFORMED_RESPONSE"}]}`},
			wantErr: true,
		},
		{
			name:    "whitespace text with a failed native reason",
			frames:  []string{`{"choices":[{"delta":{"content":"  "}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop","native_finish_reason":"OTHER"}]}`},
			wantErr: true,
		},
		{
			name:   "empty turn with a clean native reason",
			frames: []string{`{"choices":[{"delta":{},"finish_reason":"stop","native_finish_reason":"end_turn"}]}`},
		},
		{
			name:   "clean native reason in upper case",
			frames: []string{reasoning, `{"choices":[{"delta":{},"finish_reason":"stop","native_finish_reason":"STOP"}]}`},
		},
		{
			name:    "reasoning only with a malformed function call",
			frames:  []string{reasoning, `{"choices":[{"delta":{},"finish_reason":"stop","native_finish_reason":"MALFORMED_FUNCTION_CALL"}]}`},
			wantErr: true,
		},
		{
			name:    "reasoning only with insufficient resources",
			frames:  []string{reasoning, `{"choices":[{"delta":{},"finish_reason":"stop","native_finish_reason":"insufficient_system_resource"}]}`},
			wantErr: true,
		},
		{
			// Before the fix any native reason missing from a list of clean
			// stops turned an empty turn into a retried error.
			name:   "empty turn with an unlisted native reason",
			frames: []string{`{"choices":[{"delta":{},"finish_reason":"stop","native_finish_reason":"end_of_turn"}]}`},
		},
		{
			name:   "text with a failed native reason",
			frames: []string{`{"choices":[{"delta":{"content":"Done."}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop","native_finish_reason":"MALFORMED_RESPONSE"}]}`},
		},
		{
			name:   "empty turn without a native reason",
			frames: []string{`{"choices":[{"delta":{},"finish_reason":"stop"}]}`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := parseOpenRouterTestStream(t, tt.frames...)
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("parseCompletionsStream returned error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("parseCompletionsStream returned nil error for an empty stop")
			}
			if !strings.Contains(err.Error(), "native_finish_reason") {
				t.Fatalf("error = %v, want the native finish reason", err)
			}
			if !sigma.ClassifyError(err).RetryHint.Retryable {
				t.Fatalf("empty stop error is not retryable: %v", err)
			}
		})
	}
}

// Other providers keep an empty turn as a successful stop even when
// they supply a native finish reason.
func TestCompletionsStreamFlagsEmptyFailedNativeStopsOnlyForOpenRouter(t *testing.T) {
	t.Parallel()

	frames := []string{
		`{"choices":[{"delta":{"reasoning":"Let me think."}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"stop","native_finish_reason":"MALFORMED_RESPONSE"}]}`,
	}
	for _, tt := range []struct {
		provider sigma.ProviderID
		baseURL  string
		wantErr  bool
	}{
		{provider: sigma.ProviderOpenRouter, wantErr: true},
		{provider: "custom", baseURL: "https://openrouter.ai/api/v1", wantErr: true},
		{provider: sigma.ProviderOpenAI, baseURL: "https://api.openai.com/v1"},
	} {
		_, err := parseNativeReasonTestStream(t, tt.provider, tt.baseURL, frames...)
		if (err != nil) != tt.wantErr {
			t.Errorf("%s at %q: got %v, want error=%t", tt.provider, tt.baseURL, err, tt.wantErr)
		}
	}
}

// A native finish reason that differs from finish_reason is kept for
// diagnostics and named in finish-reason errors.
func TestCompletionsStreamReportsNativeFinishReason(t *testing.T) {
	t.Parallel()

	final, err := parseOpenRouterTestStream(t,
		`{"choices":[{"delta":{"content":"Done."}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"stop","native_finish_reason":"end_turn"}]}`,
	)
	if err != nil {
		t.Fatalf("parseCompletionsStream returned error: %v", err)
	}
	if got, want := final.ProviderMetadata["native_finish_reason"], "end_turn"; got != want {
		t.Fatalf("native_finish_reason metadata = %#v, want %q", got, want)
	}

	_, err = parseOpenRouterTestStream(t,
		`{"choices":[{"delta":{"content":"partial"},"finish_reason":"error","native_finish_reason":"SAFETY_TIMEOUT"}]}`,
	)
	if err == nil || !strings.Contains(err.Error(), "native_finish_reason: SAFETY_TIMEOUT") {
		t.Fatalf("error = %v, want the native finish reason", err)
	}
}

func TestCompletionsRejectsReusedIDAcrossStreamIndexes(t *testing.T) {
	t.Parallel()
	_, err := parseNativeReasonTestStream(t, sigma.ProviderOpenAI, "",
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"dup","function":{"name":"first","arguments":"{}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"dup","function":{"name":"second","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	if !errors.Is(err, sigma.ErrProviderResponse) {
		t.Fatalf("expected conflicting calls to fail, got %v", err)
	}
}

func TestCompletionsDoesNotAliasIgnoredConflictingToolCallID(t *testing.T) {
	t.Parallel()
	final, err := parseNativeReasonTestStream(t, sigma.ProviderOpenAI, "",
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"first","arguments":"{\"a\":"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_2","function":{"arguments":"1}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_2","function":{"name":"second","arguments":"{\"b\":2}"}}]},"finish_reason":"tool_calls"}]}`)
	if err != nil {
		t.Fatalf("expected distinct index 1 call_2 to succeed, got %v", err)
	}
	if got, want := len(final.Content), 2; got != want {
		t.Fatalf("content blocks = %d, want %d: %#v", got, want, final.Content)
	}
	if final.Content[0].ToolCallID != "call_1" || final.Content[1].ToolCallID != "call_2" {
		t.Fatalf("tool call IDs = [%q, %q], want [call_1, call_2]", final.Content[0].ToolCallID, final.Content[1].ToolCallID)
	}
}

func TestCompletionsRejectsToolFinishWithoutCalls(t *testing.T) {
	t.Parallel()
	for _, frames := range [][]string{
		{`{"choices":[{"delta":{"function_call":{"name":"read","arguments":"{"}}}]}`, `{"choices":[{"delta":{"function_call":{"arguments":"}"}},"finish_reason":"function_call"}]}`},
		{`{"choices":[{"delta":{"function_call":{"arguments":"{}"},"content":"answer"},"finish_reason":"stop"}]}`},
		{`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`},
		{`{"choices":[{"delta":{"content":"  "},"finish_reason":"tool_calls"}]}`},
		{`{"choices":[{"delta":{"reasoning":"plan"},"finish_reason":"tool_calls"}]}`},
		{`{"choices":[{"delta":{"content":"answer","function_call":{"name":"read"}}}]}`, `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`},
		{`{"choices":[{"delta":{"content":"answer","function_call":{"name":"read"}},"finish_reason":"function_call"}]}`},
		{`{"choices":[{"delta":{"content":"answer","tool_calls":[{"id":"bad","function":{"arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`},
		{`{"choices":[{"delta":{"content":"answer","tool_calls":[{"id":"bad","function":{"arguments":"{}"}}]},"finish_reason":"stop"}]}`},
		{`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{}"}}]},"finish_reason":"stop"}]}`},
	} {
		if _, err := parseNativeReasonTestStream(t, sigma.ProviderOpenAI, "", frames...); !errors.Is(err, sigma.ErrProviderResponse) {
			t.Fatalf("frames %v: expected a provider error, got %v", frames, err)
		}
	}
	final, err := parseNativeReasonTestStream(t, sigma.ProviderOpenAI, "", `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	if err != nil || len(final.Content) != 1 || final.StopReason != sigma.StopReasonToolCalls {
		t.Fatalf("valid tool call failed: %v, %v", final, err)
	}
}

func TestOpenRouterFilteredStopsDoNotAdviseRetry(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"content_filter", "guardrail_intervened", "SAFETY", "refusal", "MALFORMED_RESPONSE"} {
		frame := `{"choices":[{"delta":{},"finish_reason":"stop","native_finish_reason":"` + reason + `"}]}`
		final, err := parseOpenRouterTestStream(t, frame)
		advice := (sigma.RoutePolicy{}).Fallback(sigma.RouteDecision{}, nil, err)
		retry := reason == "MALFORMED_RESPONSE"
		if sigma.ClassifyError(err).RetryHint.Retryable != retry || (advice.Action == sigma.RouteActionRetry) != retry {
			t.Fatalf("%s got advice %v", reason, advice)
		}
		if !retry && (err != nil || final.StopReason != sigma.StopReasonContentFilter || final.ProviderMetadata["native_finish_reason"] != reason) {
			t.Fatalf("%s got %v, %v", reason, final, err)
		}
		visible, err := parseOpenRouterTestStream(t, `{"choices":[{"delta":{"content":"answer"}}]}`, frame)
		if err != nil || visible.StopReason != sigma.StopReasonEndTurn {
			t.Fatalf("%s changed visible turn: %v, %v", reason, visible, err)
		}
	}
}

func TestOpenRouterToolFinishTakesPrecedenceOverNativeStop(t *testing.T) {
	t.Parallel()
	final, err := parseOpenRouterTestStream(t, `{"choices":[{"delta":{},"finish_reason":"tool_calls","native_finish_reason":"SAFETY"}]}`)
	if !errors.Is(err, sigma.ErrProviderResponse) || final.StopReason != sigma.StopReasonError {
		t.Fatalf("empty tool finish was reclassified: %v, %v", final.StopReason, err)
	}
}

func TestOpenRouterEmptyNativeLimits(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"length", "MAX_TOKENS", "model_context_window_exceeded"} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			frame := `{"choices":[{"delta":{},"finish_reason":"stop","native_finish_reason":"` + reason + `"}]}`
			final, err := parseOpenRouterTestStream(t, frame)
			if final.ProviderMetadata["native_finish_reason"] != reason {
				t.Fatalf("lost native reason: %v", final.ProviderMetadata)
			}
			if reason != "model_context_window_exceeded" {
				if err != nil || final.StopReason != sigma.StopReasonMaxTokens {
					t.Fatalf("expected output limit, got %s, %v", final.StopReason, err)
				}
				return
			}
			class := sigma.ClassifyError(err)
			if class.Class != sigma.ErrorClassContextOverflow || class.RetryHint.Retryable {
				t.Fatalf("expected context overflow, got %+v", class)
			}
			small := sigma.ModelRef{Provider: sigma.ProviderOpenRouter, ID: "small"}
			large := sigma.ModelRef{Provider: sigma.ProviderOpenRouter, ID: "large"}
			policy := sigma.RoutePolicy{Tiers: map[sigma.RouteTier][]sigma.ModelRef{sigma.RouteTierSimple: {small, large}}}
			windows := map[sigma.ModelRef]int{small: 8192, large: 32768}
			lookup := func(ref sigma.ModelRef) (sigma.Model, bool) {
				window, ok := windows[ref]
				return sigma.Model{ContextWindow: window}, ok
			}
			advice := policy.Fallback(sigma.RouteDecision{Tier: sigma.RouteTierSimple, Model: small}, nil, err, sigma.WithRouteModelLookup(lookup))
			if advice.Action != sigma.RouteActionFallback || advice.Model != large {
				t.Fatalf("expected larger model, got %+v", advice)
			}
		})
	}
}

func TestCompletionsIgnoresLegacyCallPlaceholders(t *testing.T) {
	t.Parallel()
	for _, placeholder := range []string{`null`, `{}`, `{"name":"","arguments":""}`} {
		text, err := parseNativeReasonTestStream(t, sigma.ProviderOpenAI, "",
			`{"choices":[{"delta":{"function_call":`+placeholder+`,"content":"answer"},"finish_reason":"stop"}]}`)
		if err != nil || text.StopReason != sigma.StopReasonEndTurn || len(text.Content) != 1 || text.Content[0].Text != "answer" {
			t.Fatalf("placeholder %s lost answer: %v, %v", placeholder, text, err)
		}
		call, err := parseNativeReasonTestStream(t, sigma.ProviderOpenAI, "",
			`{"choices":[{"delta":{"function_call":`+placeholder+`,"tool_calls":[{"index":0,"id":"call","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
		if err != nil || call.StopReason != sigma.StopReasonToolCalls || len(call.Content) != 1 || call.Content[0].ToolName != "read" {
			t.Fatalf("placeholder %s lost tool call: %v, %v", placeholder, call, err)
		}
	}
}

func TestCompletionsKeepsVisibleAnswerWithoutToolData(t *testing.T) {
	t.Parallel()
	final, err := parseNativeReasonTestStream(t, sigma.ProviderOpenAI, "",
		`{"choices":[{"delta":{"content":"answer"}}]}`,
		`{"choices":[{"delta":{"tool_calls":[]},"finish_reason":"tool_calls"}]}`)
	if err != nil || final.StopReason != sigma.StopReasonEndTurn || len(final.Content) != 1 || final.Content[0].Text != "answer" || final.ProviderMetadata["finish_reason"] != "tool_calls" {
		t.Fatalf("contradictory finish lost answer or diagnostics: %v, %v", final, err)
	}
}
