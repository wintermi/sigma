// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"context"
	"testing"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/sigmatest"
)

// EmbedBatch copies each vector fewer times than it did, so its results must
// still not share memory with each other or with the cache: changing one
// returned vector must leave a duplicate input's vector and the cached value
// as they were.
func TestEmbedBatchResultsShareNoVectorMemory(t *testing.T) {
	t.Parallel()

	provider := sigmatest.NewFauxEmbeddingProvider(
		sigmatest.EmbeddingScript{Response: sigma.Embeddings{Vectors: []sigma.Embedding{{Index: 0, Vector: []float32{1, 2}}}}},
	)
	registry, err := sigmatest.EmbeddingRegistry(provider)
	if err != nil {
		t.Fatalf("EmbeddingRegistry returned error: %v", err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))
	cache := newTestEmbeddingCache()
	config := sigma.EmbeddingBatchConfig{ReuseDuplicateInputs: true, Cache: cache, CacheNamespace: "test"}
	result, err := client.EmbedBatch(context.Background(), sigmatest.EmbeddingModel(), sigma.EmbeddingRequest{Inputs: []string{"same", "same"}}, config)
	if err != nil {
		t.Fatalf("EmbedBatch returned error: %v", err)
	}
	vectors := result.Embeddings.Vectors
	if len(vectors) != 2 {
		t.Fatalf("vectors = %d, want 2", len(vectors))
	}
	vectors[0].Vector[0] = 99
	if got := vectors[1].Vector[0]; got != 1 {
		t.Fatalf("duplicate input's vector = %v after changing the first, want 1", got)
	}

	cached, err := client.EmbedBatch(context.Background(), sigmatest.EmbeddingModel(), sigma.EmbeddingRequest{Inputs: []string{"same"}}, config)
	if err != nil {
		t.Fatalf("cached EmbedBatch returned error: %v", err)
	}
	if got := cached.Embeddings.Vectors[0].Vector[0]; got != 1 {
		t.Fatalf("cached vector = %v after changing a returned vector, want 1", got)
	}
}
