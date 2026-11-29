// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"encoding/json"
	"testing"

	"github.com/wintermi/sigma"
)

// Gateways relay upstream timeouts and terminated connections as text, often
// mid-stream with no HTTP status. Before the fix only "timed out", "gateway
// timeout", and "upstream request timeout" were retried.
func TestClassifyErrorRetriesRelayedTimeoutsWithoutStatus(t *testing.T) {
	t.Parallel()

	for _, message := range []string{"Request timeout", "upstream timeout", "Timeout while waiting for upstream", "terminated", "upstream timeout: invalid upstream response"} {
		t.Run(message, func(t *testing.T) {
			t.Parallel()

			relayed := sigma.NewProviderError("custom", sigma.APIOpenAICompletions, "model", 0, "", 0, []byte(`{"error":{"message":"`+message+`"}}`), sigma.ErrProviderResponse)
			stream := &sigma.Error{Code: sigma.ErrorStream, Message: "openai completions: " + message}
			for _, err := range []error{relayed, stream} {
				classification := sigma.ClassifyError(err)
				if classification.Class != sigma.ErrorClassTransient || !classification.RetryHint.Retryable {
					t.Fatalf("%T class = %q retryable %t, want a retryable transient failure", err, classification.Class, classification.RetryHint.Retryable)
				}
			}
		})
	}
}

// With a client-error status the wording is a validation message, and words
// that only contain "terminated" are not terminated connections.
func TestClassifyErrorKeepsTimeoutWordsWithClientStatusOrInsideWords(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		status int
		code   string
		text   string
	}{
		{name: "timeout validation", status: 400, text: "invalid timeout"},
		{name: "unterminated string", text: "unterminated string in JSON input"},
		{name: "timeout validation without status", text: "Invalid value for 'timeout'"},
		{name: "provider code decides", code: "unsupported_parameter", text: "timeout"},
		{name: "terminated for another reason", text: "response terminated by content policy"},
		{name: "timeout as a setting", text: "tool execution timeout must be at most 600s"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body, _ := json.Marshal(map[string]any{"error": map[string]any{"code": tt.code, "message": tt.text}})
			err := sigma.NewProviderError("custom", sigma.APIOpenAICompletions, "model", tt.status, "", 0, body, sigma.ErrProviderResponse)
			if sigma.ClassifyError(err).RetryHint.Retryable {
				t.Fatalf("%q with status %d and code %q classified as retryable", tt.text, tt.status, tt.code)
			}
			if tt.status == 0 && tt.code == "" {
				stream := &sigma.Error{Code: sigma.ErrorStream, Message: "openai completions: " + tt.text}
				if sigma.ClassifyError(stream).RetryHint.Retryable {
					t.Fatalf("stream error %q classified as retryable", tt.text)
				}
			}
		})
	}
}

// Overflow detection needs the context window, length, or size, not the word
// "context" near "exceed" or "maximum". Before the fix these request errors
// were classified as context overflow, which steers callers into compaction
// instead of reporting the invalid request.
func TestClassifyErrorDoesNotTreatOtherContextLimitsAsOverflow(t *testing.T) {
	t.Parallel()

	for _, message := range []string{
		"Invalid 'context_management.edits[0]': exceeds maximum",
		"Context exceeded max nesting depth",
		"context_management.clear_at_least must not be greater than the trigger",
	} {
		err := sigma.NewProviderError("custom", sigma.APIOpenAICompletions, "model", 400, "", 0, []byte(`{"error":{"message":"`+message+`"}}`), sigma.ErrProviderResponse)
		if got := sigma.ClassifyError(err).Class; got == sigma.ErrorClassContextOverflow {
			t.Errorf("%q classified as context overflow", message)
		}
	}
	for _, message := range []string{
		"ContextWindowExceededError: context window exceeded",
		// Anthropic's overflow error.
		"input length and `max_tokens` exceed context limit: 197000 + 21333 > 200000, decrease input length or `max_tokens` and try again",
		"context_window_exceeded",
		"context-window-exceeded",
		"the number of tokens in the prompt (9000) is greater than the context size (8192)",
		"prompt (9000 tokens) is longer than the context window (8192 tokens)",
		"request is larger than the context limit",
	} {
		body, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]any{"type": "invalid_request_error", "message": message}})
		err := sigma.NewProviderError(sigma.ProviderAnthropic, sigma.APIAnthropicMessages, "model", 400, "", 0, body, sigma.ErrProviderResponse)
		if got, want := sigma.ClassifyError(err).Class, sigma.ErrorClassContextOverflow; got != want {
			t.Errorf("%q classified as %q, want %q", message, got, want)
		}
	}
}
