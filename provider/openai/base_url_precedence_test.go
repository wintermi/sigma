// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"testing"

	"github.com/wintermi/sigma"
)

// A custom model's own base URL beats a configured provider base URL, which
// beats built-in metadata, which beats a provider default.
func TestOpenAICompatibleBaseURLPrecedence(t *testing.T) {
	t.Parallel()

	const provider, catalog, custom = "https://provider.example/v1", "https://catalog.example/v1", "https://custom.example/v1"
	tests := []struct {
		name       string
		metadata   map[string]any
		configured bool
		want       string
	}{
		{name: "default yields to catalog", metadata: map[string]any{"baseURL": catalog}, want: catalog},
		{name: "configured replaces catalog", metadata: map[string]any{"baseURL": catalog}, configured: true, want: provider},
		{name: "custom model beats configured", metadata: map[string]any{sigma.MetadataOpenAICompatibleBaseURL: custom, "baseURL": catalog}, configured: true, want: custom},
		{name: "default without metadata", want: provider},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			model := sigma.Model{ProviderMetadata: tt.metadata}
			if got := openAICompatibleBaseURL(model, provider, tt.configured); got != tt.want {
				t.Fatalf("base URL = %q, want %q", got, tt.want)
			}
		})
	}
}
