// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"testing"

	"github.com/wintermi/sigma"
)

// The OpenAI-compatible providers map a custom model's own base URL, the
// configured provider URL, built-in metadata, and the default onto
// baseurl.Sources: a custom model's URL beats a configured provider URL,
// which beats built-in metadata, which beats a default.
func TestOpenAICompatibleBaseURLPrecedence(t *testing.T) {
	t.Parallel()

	const provider, catalog, custom = "https://provider.example/v1", "https://catalog.example/v1", "https://custom.example/v1"
	tests := []struct {
		name     string
		metadata map[string]any
		option   ProviderOption
		want     string
	}{
		{name: "default yields to catalog", metadata: map[string]any{"baseURL": catalog}, option: WithDefaultBaseURL(provider), want: catalog},
		{name: "configured replaces catalog", metadata: map[string]any{"baseURL": catalog}, option: WithBaseURL(provider), want: provider},
		{name: "custom model beats configured", metadata: map[string]any{sigma.MetadataOpenAICompatibleBaseURL: custom, "baseURL": catalog}, option: WithBaseURL(provider), want: custom},
		{name: "default without metadata", option: WithDefaultBaseURL(provider), want: provider},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			model := sigma.Model{ProviderMetadata: tt.metadata}
			if got := NewProvider(tt.option).baseURLForModel(model, sigma.Options{}); got != tt.want {
				t.Fatalf("base URL = %q, want %q", got, tt.want)
			}
		})
	}
}

// Configured and default base URLs are separate settings, so the order of
// the options does not matter.
func TestBaseURLOptionsAreOrderIndependent(t *testing.T) {
	t.Parallel()

	model := sigma.Model{ProviderMetadata: map[string]any{"baseURL": "https://catalog.example/v1"}}
	for _, provider := range []*Provider{
		NewProvider(WithBaseURL("https://proxy.example/v1"), WithDefaultBaseURL("https://default.example/v1")),
		NewProvider(WithDefaultBaseURL("https://default.example/v1"), WithBaseURL("https://proxy.example/v1")),
	} {
		if got, want := provider.baseURLForModel(model, sigma.Options{}), "https://proxy.example/v1"; got != want {
			t.Fatalf("base URL = %q, want %q", got, want)
		}
	}
}
