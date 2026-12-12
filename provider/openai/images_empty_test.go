// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wintermi/sigma"
)

// Before the fix a response with no images returned end-turn and a nil
// error, so a failed generation looked like a successful empty one.
func TestGenerateImagesWithoutImagesIsAnError(t *testing.T) {
	t.Parallel()

	for _, body := range []string{
		`{"created":1,"data":[],"usage":{"total_tokens":5}}`,
		`{"created":1}`,
		`{"created":1,"data":[{"revised_prompt":"a cat"}]}`,
	} {
		t.Run(body, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, body)
			}))
			t.Cleanup(server.Close)

			client := openAIImagesTestClient(t, server.URL)
			result, err := client.GenerateImages(context.Background(), openAIImageModel(), sigma.ImageRequest{Prompt: "draw"})
			var providerErr *sigma.ProviderError
			if !errors.As(err, &providerErr) || !errors.Is(err, sigma.ErrProviderResponse) {
				t.Fatalf("error = %v, want a provider response error", err)
			}
			if result.StopReason != sigma.StopReasonError {
				t.Fatalf("stop reason = %q, want %q", result.StopReason, sigma.StopReasonError)
			}
		})
	}
}

func TestStreamImagesRequiresFinalOutput(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		frame   string
		success bool
	}{
		{`{"type":"image_generation.completed","data":[],"usage":{"total_tokens":5}}`, false},
		{`{"type":"image_edit.completed","usage":{"total_tokens":5}}`, false},
		{`{"type":"image_generation.completed","response":{"data":[{"b64_json":"YQ=="}]}}`, true},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: "+`{"type":"image_generation.partial_image","b64_json":"YQ=="}`+"\n\ndata: "+test.frame+"\n\ndata: [DONE]\n\n")
		}))
		t.Cleanup(server.Close)
		client := openAIImagesTestClient(t, server.URL)
		final, err := sigma.CollectImages(t.Context(), client.StreamImages(t.Context(), openAIImageModel(), sigma.ImageRequest{Prompt: "draw"}))
		if test.success {
			if err != nil || len(final.Images) != 1 {
				t.Fatalf("expected embedded image: %v, %v", final, err)
			}
		} else if !errors.Is(err, sigma.ErrProviderResponse) || final.StopReason != sigma.StopReasonError || final.Usage == nil || final.Usage.TotalTokens != 5 {
			t.Fatalf("expected failure with usage: %v, %v", final, err)
		}
	}
}
