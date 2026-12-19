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
			// A per-day quota does not clear for hours, so retrying is
			// pointless.
			name:      "gemini per-day quota",
			api:       sigma.APIGoogleGenerativeAI,
			body:      `{"error":{"code":429,"message":"You exceeded your current quota, please check your plan and billing details.","status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.QuotaFailure","violations":[{"quotaMetric":"generativelanguage.googleapis.com/generate_content_free_tier_requests","quotaId":"GenerateRequestsPerDayPerProjectPerModel-FreeTier"}]}]}}`,
			want:      sigma.ErrorClassQuota,
			retryable: false,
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
		name      string
		api       sigma.API
		status    int
		code      string
		text      string
		wantClass sigma.ErrorClass
	}{
		{name: "timeout validation", status: 400, text: "invalid timeout"},
		{name: "timeout validation positive integer", api: sigma.APIOpenAIResponses, status: 400, text: "timeout must be a positive integer", wantClass: sigma.ErrorClassInvalidRequest},
		{name: "unterminated string", text: "unterminated string in JSON input"},
		{name: "timeout validation without status", text: "Invalid value for 'timeout'"},
		{name: "provider code decides", code: "unsupported_parameter", text: "timeout"},
		{name: "terminated for another reason", text: "response terminated by content policy"},
		{name: "timeout as a setting", text: "tool execution timeout must be at most 600s"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			api := tt.api
			if api == "" {
				api = sigma.APIOpenAICompletions
			}
			body, _ := json.Marshal(map[string]any{"error": map[string]any{"code": tt.code, "message": tt.text}})
			err := sigma.NewProviderError("custom", api, "model", tt.status, "", 0, body, sigma.ErrProviderResponse)
			classification := sigma.ClassifyError(err)
			if classification.RetryHint.Retryable {
				t.Fatalf("%q with status %d and code %q classified as retryable", tt.text, tt.status, tt.code)
			}
			if tt.wantClass != "" && classification.Class != tt.wantClass {
				t.Fatalf("class = %q, want %q", classification.Class, tt.wantClass)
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

// OpenCode Go rejects request bodies over 48 MiB inside an "Upstream request
// failed" wrapper that reads as transient. Only a smaller conversation fixes
// it, so it must reach overflow recovery rather than be retried or reported as
// an invalid request.
func TestClassifyErrorTreatsRequestBodyLimitAsOverflow(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		status int
		body   string
		want   sigma.ErrorClass
	}{
		{
			name:   "invalid request type",
			status: 400,
			body:   `{"type":"error","error":{"type":"invalid_request_error","message":"Upstream request failed: [invalid_request_error] decoded body exceeds 50331648 bytes"}}`,
			want:   sigma.ErrorClassContextOverflow,
		},
		{
			name:   "message only",
			status: 400,
			body:   `{"error":{"message":"Upstream request failed: decoded body exceeds 50331648 bytes"}}`,
			want:   sigma.ErrorClassContextOverflow,
		},
		{
			name:   "upstream failure without the limit stays transient",
			status: 400,
			body:   `{"error":{"message":"Upstream request failed: connection reset"}}`,
			want:   sigma.ErrorClassTransient,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := sigma.NewProviderError(sigma.ProviderOpenCodeGo, sigma.APIOpenAICompletions, "model", tt.status, "", 0, []byte(tt.body), sigma.ErrProviderResponse)
			if got := sigma.ClassifyError(err).Class; got != tt.want {
				t.Fatalf("class = %q, want %q", got, tt.want)
			}
			message := sigma.AssistantMessage{StopReason: sigma.StopReasonError, Diagnostics: []sigma.Diagnostic{err.Diagnostic()}}
			if got := sigma.IsContextOverflow(message, 0); got != (tt.want == sigma.ErrorClassContextOverflow) {
				t.Fatalf("IsContextOverflow = %v, want %v", got, tt.want == sigma.ErrorClassContextOverflow)
			}
		})
	}
}

// Anthropic's request_too_large code signals context overflow only as a whole
// identifier. Before the fix any longer identifier containing it, such as
// plugin_request_too_large, sent unrelated request errors into overflow
// recovery.
func TestClassifyErrorMatchesRequestTooLargeAsWholeIdentifier(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		status int
		body   string
		want   sigma.ErrorClass
	}{
		{
			name: "anthropic size error relayed as text",
			body: `{"error":{"message":"413 {\"error\":{\"type\":\"request_too_large\",\"message\":\"Request exceeds the maximum size\"}}"}}`,
			want: sigma.ErrorClassContextOverflow,
		},
		{
			name: "longer identifier without a status",
			body: `{"error":{"message":"plugin_request_too_large: plugin payload rejected"}}`,
			want: sigma.ErrorClassUnknown,
		},
		{
			name:   "longer identifier type without a message",
			status: 400,
			body:   `{"error":{"type":"plugin_request_too_large"}}`,
			want:   sigma.ErrorClassInvalidRequest,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := sigma.NewProviderError("custom", sigma.APIAnthropicMessages, "model", tt.status, "", 0, []byte(tt.body), sigma.ErrProviderResponse)
			if got := sigma.ClassifyError(err).Class; got != tt.want {
				t.Fatalf("class = %q, want %q", got, tt.want)
			}
		})
	}
}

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

func TestClassifyErrorTreatsStatusZeroTokenThrottlingAsRateLimited(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		status       int
		body         string
		wantClass    sigma.ErrorClass
		wantOverflow bool
	}{
		{
			name:      "status-0 too many tokens please wait",
			body:      `{"error":{"message":"Too many tokens, please wait before trying again."}}`,
			wantClass: sigma.ErrorClassRateLimited,
		},
		{
			name:      "status-0 too many tokens per minute",
			body:      `{"error":{"message":"Too many tokens per minute for this model."}}`,
			wantClass: sigma.ErrorClassRateLimited,
		},
		{
			name:      "status-0 too many tokens per day",
			body:      `{"error":{"message":"Too many tokens per day for this model."}}`,
			wantClass: sigma.ErrorClassRateLimited,
		},
		{
			name:         "http 400 too many tokens per request is context overflow",
			status:       400,
			body:         `{"error":{"message":"Too many tokens per request. Maximum context length is 8192."}}`,
			wantClass:    sigma.ErrorClassContextOverflow,
			wantOverflow: true,
		},
		{
			name:         "status-0 too many tokens per request is context overflow",
			body:         `{"error":{"message":"Too many tokens per request. Maximum context length is 8192."}}`,
			wantClass:    sigma.ErrorClassContextOverflow,
			wantOverflow: true,
		},
		{
			name:         "status-0 genuine context overflow wording",
			body:         `{"error":{"message":"Too many tokens: prompt length 210000 exceeds 200000"}}`,
			wantClass:    sigma.ErrorClassContextOverflow,
			wantOverflow: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := sigma.NewProviderError(sigma.ProviderAmazonBedrock, sigma.APIBedrockConverseStream, "model", tt.status, "", 0, []byte(tt.body), sigma.ErrProviderResponse)
			if got := sigma.ClassifyError(err).Class; got != tt.wantClass {
				t.Fatalf("class = %q, want %q", got, tt.wantClass)
			}
			msg := sigma.AssistantMessage{
				StopReason:  sigma.StopReasonError,
				Diagnostics: []sigma.Diagnostic{err.Diagnostic()},
			}
			if got := sigma.IsContextOverflow(msg, 0); got != tt.wantOverflow {
				t.Fatalf("IsContextOverflow = %v, want %v", got, tt.wantOverflow)
			}
		})
	}
}
