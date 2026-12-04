// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package google

import (
	"context"
	"errors"
	"testing"

	"github.com/wintermi/sigma"
)

// Vertex express mode serves Gemini image models to an API key without a
// project. Before the fix image requests required a project, so an
// API-key-only setup worked for Vertex text but not for Gemini images.
// Express mode does not serve Imagen, which still needs a project.
func TestVertexImagesAPIKeyWithoutProject(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		model   sigma.ModelID
		wantURL string
	}{
		{name: "gemini image", model: "gemini-2.5-flash-image", wantURL: "https://aiplatform.googleapis.com/v1/publishers/google/models/gemini-2.5-flash-image:generateContent"},
		{name: "imagen", model: "imagen-4.0-generate-001"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			model := sigma.ImageModel{ID: tt.model, Provider: sigma.ProviderGoogleVertex, API: sigma.ImageAPIGoogleVertexImages}
			httpReq, err := NewVertexImagesProvider().newRequest(context.Background(), model, sigma.ImageRequest{Prompt: "a cat"}, sigma.Options{AuthResolver: vertexAPIKeyResolver("express-key")})
			if tt.wantURL == "" {
				if !errors.Is(err, sigma.ErrInvalidOptions) {
					t.Fatalf("error = %v, want project required", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("newRequest returned error: %v", err)
			}
			if got := httpReq.URL.String(); got != tt.wantURL {
				t.Fatalf("url = %q, want %q", got, tt.wantURL)
			}
		})
	}
}
