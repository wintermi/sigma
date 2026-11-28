// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"testing"

	"github.com/wintermi/sigma"
)

// A provider's WithBaseURL must reach the configured URL for built-in
// embedding and image models too. Before the fix their catalog base URL
// always won, so a proxy's credential went to the public provider host.
func TestEmbeddingAndImageProvidersHonorConfiguredBaseURL(t *testing.T) {
	t.Parallel()

	const proxy = "https://proxy.example.test/v1"
	registry := sigma.DefaultRegistry()
	embedding, ok := registry.EmbeddingModel(sigma.ProviderOpenAI, "text-embedding-3-large")
	if !ok {
		t.Fatal("openai/text-embedding-3-large is not in the catalog")
	}
	image, ok := registry.ImageModel(sigma.ProviderOpenAI, "gpt-image-1")
	if !ok {
		t.Fatal("openai/gpt-image-1 is not in the catalog")
	}

	if got := NewEmbeddingsProvider(WithBaseURL(proxy)).baseURLForModel(embedding, sigma.Options{}); got != proxy {
		t.Errorf("embedding base URL = %q, want %q", got, proxy)
	}
	if got := NewImagesProvider(WithBaseURL(proxy)).baseURLForModel(image, sigma.Options{}); got != proxy {
		t.Errorf("image base URL = %q, want %q", got, proxy)
	}
	// A default base URL still gives way to the catalog.
	if got := NewEmbeddingsProvider(WithDefaultBaseURL(proxy)).baseURLForModel(embedding, sigma.Options{}); got != "https://api.openai.com/v1" {
		t.Errorf("default embedding base URL = %q, want the catalog URL", got)
	}
}
