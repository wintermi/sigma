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

// Before the fix a finish with no image, such as stop with only a refusal in
// text, returned a nil error, so a failed generation looked like a success. A
// content filter or token limit explains the missing image and stays a result.
func TestGenerateImagesWithoutImages(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		body     string
		wantStop sigma.StopReason
		wantErr  bool
	}{
		{
			name:     "stop with refusal text",
			body:     `{"id":"gen-1","choices":[{"finish_reason":"stop","message":{"content":"I can't make that image."}}]}`,
			wantStop: sigma.StopReasonError,
			wantErr:  true,
		},
		{
			name:     "end without output",
			body:     `{"id":"gen-1","choices":[{"finish_reason":"end","message":{"content":null}}]}`,
			wantStop: sigma.StopReasonError,
			wantErr:  true,
		},
		{
			name:     "image in content parts",
			body:     `{"id":"gen-1","choices":[{"finish_reason":"stop","message":{"content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,aW1hZ2U="}}]}}]}`,
			wantStop: sigma.StopReasonEndTurn,
		},
		{
			name:     "content filter",
			body:     `{"id":"gen-1","choices":[{"finish_reason":"content_filter","message":{"content":null}}]}`,
			wantStop: sigma.StopReasonContentFilter,
		},
		{
			name:     "length",
			body:     `{"id":"gen-1","choices":[{"finish_reason":"length","message":{"content":"partial"}}]}`,
			wantStop: sigma.StopReasonMaxTokens,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tt.body)
			}))
			t.Cleanup(server.Close)

			client := openRouterTestClient(t, server.URL)
			result, err := client.GenerateImages(context.Background(), openRouterImageModel(), sigma.ImageRequest{Prompt: "hi"})
			if got := result.StopReason; got != tt.wantStop {
				t.Fatalf("stop reason = %q, want %q", got, tt.wantStop)
			}
			if tt.wantErr != errors.Is(err, sigma.ErrProviderResponse) {
				t.Fatalf("error = %v, want provider response error %v", err, tt.wantErr)
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("error = %v, want nil", err)
			}
		})
	}
}
