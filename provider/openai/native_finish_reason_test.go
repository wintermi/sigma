// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"context"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

func parseOpenRouterTestStream(t *testing.T, frames ...string) (sigma.AssistantMessage, error) {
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
	final, err := parseCompletionsStream(ctx, strings.NewReader(wire.String()), writer, sigma.Model{Provider: sigma.ProviderOpenRouter, ID: "google/gemini-test"}, nil, true)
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
