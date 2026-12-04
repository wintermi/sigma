// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Gemini and xAI reject a bad key with HTTP 400, not 401, so only the
// wording tells callers to fix the credential rather than the request.
func TestClassifyErrorTreatsInvalidAPIKeyWordingAsAuth(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"gemini": `{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT"}}`,
		"xai":    `{"code":"Client specified an invalid argument","error":"Incorrect API key provided: xa***yz. You can obtain an API key from https://console.x.ai."}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := sigma.NewProviderError("custom", sigma.APIOpenAICompletions, "model", 400, "", 0, []byte(body), sigma.ErrProviderResponse)
			if got := sigma.ClassifyError(err).Class; got != sigma.ErrorClassAuth {
				t.Fatalf("class = %q, want %q", got, sigma.ErrorClassAuth)
			}
		})
	}
}

// OpenRouter reports exhausted credits as 402 Payment Required, with wording
// that names no billing term.
func TestClassifyErrorTreatsPaymentRequiredAsBilling(t *testing.T) {
	t.Parallel()

	body := `{"error":{"message":"This request requires more credits, or fewer max_tokens. You requested up to 4096 tokens, but can only afford 100.","code":402}}`
	for _, status := range []int{402, 0} {
		err := sigma.NewProviderError(sigma.ProviderOpenRouter, sigma.APIOpenAICompletions, "model", status, "", 0, []byte(body), sigma.ErrProviderResponse)
		classification := sigma.ClassifyError(err)
		if classification.Class != sigma.ErrorClassBilling || classification.RetryHint.Retryable {
			t.Fatalf("status %d: class = %q retryable %v, want billing and not retryable", status, classification.Class, classification.RetryHint.Retryable)
		}
	}
}
