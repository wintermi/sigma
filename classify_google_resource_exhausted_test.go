// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Gemini reports its per-minute limits as 429 RESOURCE_EXHAUSTED with a
// message that tells the caller to check billing. The limit clears, so it is
// throttling and retryable, not a billing failure. OpenAI's own quota error,
// with the same wording, keeps its insufficient_quota code.
func TestClassifyErrorTreatsGoogleResourceExhaustedAsRateLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		api       sigma.API
		body      string
		want      sigma.ErrorClass
		retryable bool
	}{
		{
			name:      "gemini per-minute limit",
			api:       sigma.APIGoogleGenerativeAI,
			body:      `{"error":{"code":429,"message":"You exceeded your current quota, please check your plan and billing details. For more information on this error, head to: https://ai.google.dev/gemini-api/docs/rate-limits. Please retry in 41.2s.","status":"RESOURCE_EXHAUSTED"}}`,
			want:      sigma.ErrorClassRateLimited,
			retryable: true,
		},
		{
			name:      "openai insufficient quota",
			api:       sigma.APIOpenAIResponses,
			body:      `{"error":{"type":"insufficient_quota","code":"insufficient_quota","message":"You exceeded your current quota, please check your plan and billing details."}}`,
			want:      sigma.ErrorClassQuota,
			retryable: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := sigma.NewProviderError("custom", tt.api, "model", 429, "", 0, []byte(tt.body), sigma.ErrProviderResponse)
			classification := sigma.ClassifyError(err)
			if classification.Class != tt.want || classification.RetryHint.Retryable != tt.retryable {
				t.Fatalf("class = %q retryable %v, want %q retryable %v", classification.Class, classification.RetryHint.Retryable, tt.want, tt.retryable)
			}
		})
	}
}
