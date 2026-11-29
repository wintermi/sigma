// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Gateways relay upstream timeouts and terminated connections as text, often
// mid-stream with no HTTP status. Before the fix only "timed out", "gateway
// timeout", and "upstream request timeout" were retried.
func TestClassifyErrorRetriesRelayedTimeoutsWithoutStatus(t *testing.T) {
	t.Parallel()

	for _, message := range []string{"Request timeout", "upstream timeout", "Timeout while waiting for upstream", "terminated"} {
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
		text   string
	}{
		{name: "timeout validation", status: 400, text: "invalid timeout"},
		{name: "unterminated string", text: "unterminated string in JSON input"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := sigma.NewProviderError("custom", sigma.APIOpenAICompletions, "model", tt.status, "", 0, []byte(`{"error":{"message":"`+tt.text+`"}}`), sigma.ErrProviderResponse)
			if sigma.ClassifyError(err).RetryHint.Retryable {
				t.Fatalf("%q with status %d classified as retryable", tt.text, tt.status)
			}
		})
	}
}
