// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openrouter_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wintermi/sigma"
)

// OpenRouter reports some failed generations in a 200 response. Before the
// fix each of these returned no images and a nil error, so callers treated a
// failure as a successful empty generation and never retried.
func TestGenerateImagesReportsFailedGenerationsAsErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		body          string
		wantMessage   string
		wantRetryable bool
	}{
		{
			name:        "no choices",
			body:        `{"id":"gen-1","choices":[]}`,
			wantMessage: "Provider returned no choices",
		},
		{
			name:          "choice error",
			body:          `{"id":"gen-1","choices":[{"finish_reason":"error","error":{"code":502,"message":"Upstream provider returned an error"},"message":{"content":null}}]}`,
			wantMessage:   "Upstream provider returned an error",
			wantRetryable: true,
		},
		{
			// The message text streams report for this failure, so it is
			// retried the same way.
			name:          "error finish reason",
			body:          `{"id":"gen-1","choices":[{"finish_reason":"error","message":{"content":null}}]}`,
			wantMessage:   "Provider finish_reason: error",
			wantRetryable: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tt.body)
			}))
			t.Cleanup(server.Close)

			client := openRouterTestClient(t, server.URL)
			response, err := client.GenerateImages(context.Background(), openRouterImageModel(), sigma.ImageRequest{Prompt: "hi"})
			if !errors.Is(err, sigma.ErrProviderResponse) {
				t.Fatalf("GenerateImages error = %v, want ErrProviderResponse", err)
			}
			if got, want := response.StopReason, sigma.StopReasonError; got != want {
				t.Fatalf("stop reason = %q, want %q", got, want)
			}
			var providerErr *sigma.ProviderError
			if !errors.As(err, &providerErr) {
				t.Fatalf("error type = %T, want *sigma.ProviderError", err)
			}
			if got := providerErr.ProviderMessage; got != tt.wantMessage {
				t.Fatalf("provider message = %q, want %q", got, tt.wantMessage)
			}
			if got := sigma.ClassifyError(err).RetryHint.Retryable; got != tt.wantRetryable {
				t.Fatalf("retryable = %v, want %v", got, tt.wantRetryable)
			}
		})
	}
}
