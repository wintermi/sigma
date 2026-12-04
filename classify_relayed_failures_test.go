// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Stream errors and relayed gateway failures often arrive without an HTTP
// status, so their wording decides whether they are retried. Before the fix
// each of these was classified as unknown or provider and not retried.
func TestClassifyErrorRetriesRelayedThrottlingAndGatewayFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string
		want sigma.ErrorClass
	}{
		{
			name: "codex slow_down code",
			body: `{"error":{"code":"slow_down","message":"Please slow down."}}`,
			want: sigma.ErrorClassRateLimited,
		},
		{
			name: "rate increased too quickly",
			body: `{"error":{"message":"Request rate increased too quickly. To ensure system stability, please adjust your client logic."}}`,
			want: sigma.ErrorClassRateLimited,
		},
		{
			name: "upstream provider returned an error",
			body: `{"error":{"message":"The upstream provider returned an error."}}`,
			want: sigma.ErrorClassTransient,
		},
		{
			name: "upstream sse stream failure code",
			body: `{"error":{"code":"upstream_error","message":"upstream SSE stream failed"}}`,
			want: sigma.ErrorClassTransient,
		},
		{
			name: "upstream sse stream failure text",
			body: `{"error":{"message":"upstream_error: upstream SSE stream failed"}}`,
			want: sigma.ErrorClassTransient,
		},
		{
			name: "gateway timeout",
			body: `{"error":{"message":"Gateway Timeout"}}`,
			want: sigma.ErrorClassTransient,
		},
		{
			name: "envoy upstream request timeout",
			body: `{"error":{"message":"upstream request timeout"}}`,
			want: sigma.ErrorClassTransient,
		},
		{
			name: "anthropic api_error relayed as text",
			body: `{"error":{"message":"{\"type\":\"error\",\"error\":{\"type\": \"api_error\",\"message\":\"Unable to complete this request right now.\"}}"}}`,
			want: sigma.ErrorClassTransient,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := sigma.NewProviderError("custom", sigma.APIOpenAIResponses, "model", 0, "", 0, []byte(tt.body), sigma.ErrProviderResponse)
			classification := sigma.ClassifyError(err)
			if got := classification.Class; got != tt.want {
				t.Fatalf("class = %q, want %q", got, tt.want)
			}
			if !classification.RetryHint.Retryable {
				t.Fatal("relayed failure classified as not retryable")
			}
		})
	}
}

// Timeout wording must not make an invalid request retryable.
func TestClassifyErrorKeepsTimeoutValidationErrorsInvalid(t *testing.T) {
	t.Parallel()

	err := sigma.NewProviderError("custom", sigma.APIOpenAIResponses, "model", 400, "", 0, []byte(`{"error":{"message":"timeout must be a positive integer"}}`), sigma.ErrProviderResponse)
	if got, want := sigma.ClassifyError(err).Class, sigma.ErrorClassInvalidRequest; got != want {
		t.Fatalf("class = %q, want %q", got, want)
	}
}

// A relay wrapper says who failed, not why, so the overflow it wraps still
// decides the class. Wrapped overflow must go to compaction, not be retried
// as a transient failure.
func TestClassifyErrorKeepsOverflowInsideRelayWrappers(t *testing.T) {
	t.Parallel()

	for _, body := range []string{
		`{"error":{"message":"The upstream provider returned an error: This model's maximum context length is 128000 tokens."}}`,
		`{"error":{"message":"Provider returned error: prompt is too long: 210000 tokens > 200000 maximum"}}`,
		`{"error":{"message":"{\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"input token count exceeds the maximum\"}}"}}`,
	} {
		err := sigma.NewProviderError("custom", sigma.APIOpenAIResponses, "model", 0, "", 0, []byte(body), sigma.ErrProviderResponse)
		if got, want := sigma.ClassifyError(err).Class, sigma.ErrorClassContextOverflow; got != want {
			t.Fatalf("%s: class = %q, want %q", body, got, want)
		}
	}
}
