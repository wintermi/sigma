// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"testing"

	"github.com/wintermi/sigma"
)

// ChatGPT subscription usage limits reset after hours, or only when a
// workspace admin raises them. Before the fix they arrived as 429s classified
// as retryable rate limits, so callers retried against a limit that would not
// clear.
func TestClassifyErrorTreatsSubscriptionUsageLimitsAsQuota(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		status int
		body   string
	}{
		{
			name:   "shared usage limit code",
			status: 429,
			body:   `{"error":{"code":"subscription_sharing_usage_limit_exceeded","message":"You have hit your ChatGPT plan's limit."}}`,
		},
		{
			name:   "workspace individual usage limit code",
			status: 429,
			body:   `{"error":{"code":"subscription_sharing_workplace_individual_usage_limit_exceeded","message":"Your workspace admin has set a limit for you."}}`,
		},
		{
			name: "usage limit code relayed as stream text",
			body: `{"error":{"message":"Codex error: subscription_sharing_usage_limit_exceeded"}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := sigma.NewProviderError(sigma.ProviderOpenAICodex, sigma.APIOpenAICodexResponses, "model", tt.status, "", 0, []byte(tt.body), sigma.ErrProviderResponse)
			classification := sigma.ClassifyError(err)
			if got, want := classification.Class, sigma.ErrorClassQuota; got != want {
				t.Fatalf("class = %q, want %q", got, want)
			}
			if classification.RetryHint.Retryable {
				t.Fatal("subscription usage limit classified as retryable")
			}
		})
	}
}
