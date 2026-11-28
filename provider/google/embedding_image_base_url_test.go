// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package google

import (
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

// A provider's WithBaseURL must reach the configured URL for built-in
// embedding and image models too. Before the fix their catalog base URL
// always won, so a proxy's credential went to the public provider host.
func TestEmbeddingAndImageProvidersHonorConfiguredBaseURL(t *testing.T) {
	t.Parallel()

	const proxy = "https://proxy.example.test/v1beta"
	registry := sigma.DefaultRegistry()
	embedding, ok := registry.EmbeddingModel(sigma.ProviderGoogle, "gemini-embedding-2")
	if !ok {
		t.Fatal("google/gemini-embedding-2 is not in the catalog")
	}
	image, ok := registry.ImageModel(sigma.ProviderGoogle, "gemini-2.5-flash-image")
	if !ok {
		t.Fatal("google/gemini-2.5-flash-image is not in the catalog")
	}

	endpoint, err := NewEmbeddingsProvider(WithBaseURL(proxy)).endpoint(embedding, sigma.Options{})
	if err != nil || !strings.HasPrefix(endpoint, proxy+"/") {
		t.Errorf("embedding endpoint = %q, %v; want the proxy", endpoint, err)
	}
	endpoint, err = NewImagesProvider(WithBaseURL(proxy)).endpoint(image, sigma.Options{})
	if err != nil || !strings.HasPrefix(endpoint, proxy+"/") {
		t.Errorf("image endpoint = %q, %v; want the proxy", endpoint, err)
	}
	endpoint, err = NewEmbeddingsProvider(WithDefaultBaseURL(proxy)).endpoint(embedding, sigma.Options{})
	if err != nil || !strings.HasPrefix(endpoint, "https://generativelanguage.googleapis.com/") {
		t.Errorf("default embedding endpoint = %q, %v; want the catalog URL", endpoint, err)
	}
}
