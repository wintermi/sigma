// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/sigmatest"
)

type countingEmbeddingCache struct {
	mu     sync.Mutex
	gets   map[sigma.EmbeddingCacheKey]int
	values map[sigma.EmbeddingCacheKey]sigma.Embedding
}

func (c *countingEmbeddingCache) Get(key sigma.EmbeddingCacheKey) (sigma.Embedding, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gets[key]++
	embedding, ok := c.values[key]
	return embedding, ok, nil
}

func (c *countingEmbeddingCache) Set(key sigma.EmbeddingCacheKey, embedding sigma.Embedding) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.values[key] = embedding
	return nil
}

// A batch over the input limit is split into groups, and each group resolved
// the cache again. Before the fix every miss was looked up in the external
// cache once per level, doubling cache round-trips for split batches.
func TestEmbedBatchLooksUpEachInputInTheCacheOnce(t *testing.T) {
	t.Parallel()

	provider := sigmatest.NewFauxEmbeddingProvider(
		sigmatest.EmbeddingScript{Response: sigma.Embeddings{Vectors: []sigma.Embedding{{Index: 0, Vector: []float32{1}}, {Index: 1, Vector: []float32{2}}}}},
		sigmatest.EmbeddingScript{Response: sigma.Embeddings{Vectors: []sigma.Embedding{{Index: 0, Vector: []float32{3}}, {Index: 1, Vector: []float32{4}}}}},
	)
	registry, err := sigmatest.EmbeddingRegistry(provider)
	if err != nil {
		t.Fatalf("EmbeddingRegistry returned error: %v", err)
	}
	cache := &countingEmbeddingCache{gets: make(map[sigma.EmbeddingCacheKey]int), values: make(map[sigma.EmbeddingCacheKey]sigma.Embedding)}
	result, err := sigma.NewClient(sigma.WithRegistry(registry)).EmbedBatch(
		context.Background(),
		sigmatest.EmbeddingModel(),
		sigma.EmbeddingRequest{Inputs: []string{"a", "b", "c", "d"}},
		sigma.EmbeddingBatchConfig{MaxBatchInputs: 2, Cache: cache, CacheNamespace: "test"},
	)
	if err != nil {
		t.Fatalf("EmbedBatch returned error: %v", err)
	}
	if got := len(result.Embeddings.Vectors); got != 4 {
		t.Fatalf("vectors = %d, want 4", got)
	}
	if len(cache.gets) != 4 || len(cache.values) != 4 {
		t.Fatalf("cache saw %d keys and stored %d, want 4 each", len(cache.gets), len(cache.values))
	}
	for key, gets := range cache.gets {
		if gets != 1 {
			t.Fatalf("input %s looked up %d times, want once", key.InputSHA256[:8], gets)
		}
	}
	lookups := 0
	for _, event := range result.Summary.Trace {
		if event.Phase == sigma.EmbeddingBatchPhaseCacheLookup {
			lookups++
		}
	}
	if lookups != 4 {
		t.Fatalf("trace has %d cache lookups, want 4", lookups)
	}
}

func TestEmbedBatchRetainsCacheHitsThroughRecovery(t *testing.T) {
	t.Parallel()
	response := func(values ...float32) sigmatest.EmbeddingScript {
		var vectors []sigma.Embedding
		for i, v := range values {
			vectors = append(vectors, sigma.Embedding{Index: i, Vector: []float32{v}})
		}
		return sigmatest.EmbeddingScript{Response: sigma.Embeddings{Vectors: vectors}}
	}
	for _, tc := range []struct {
		inputs  []string
		scripts []sigmatest.EmbeddingScript
	}{
		{[]string{"ab", "cached", "cd", "cached"}, []sigmatest.EmbeddingScript{{Err: &sigma.ProviderError{StatusCode: 503}}, response(1), response(1)}},
		{[]string{"abcd", "cached", "cached"}, []sigmatest.EmbeddingScript{{Err: sigma.ErrContextOverflow}, response(1, 1)}},
	} {
		provider := sigmatest.NewFauxEmbeddingProvider(append([]sigmatest.EmbeddingScript{response(7)}, tc.scripts...)...)
		registry, err := sigmatest.EmbeddingRegistry(provider)
		if err != nil {
			t.Fatal(err)
		}
		client := sigma.NewClient(sigma.WithRegistry(registry))
		cache := &countingEmbeddingCache{gets: make(map[sigma.EmbeddingCacheKey]int), values: make(map[sigma.EmbeddingCacheKey]sigma.Embedding)}
		cfg := sigma.EmbeddingBatchConfig{MaxRetries: 1, SplitOversized: true, MaxParallelBatches: 2, ReuseDuplicateInputs: true, CacheNamespace: "test", Cache: cache}
		if _, err := client.EmbedBatch(t.Context(), sigmatest.EmbeddingModel(), sigma.EmbeddingDocuments([]string{"cached"}), cfg); err != nil {
			t.Fatal(err)
		}
		got, err := client.EmbedBatch(t.Context(), sigmatest.EmbeddingModel(), sigma.EmbeddingDocuments(tc.inputs), cfg)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Embeddings.Vectors) != len(tc.inputs) {
			t.Fatalf("missing vectors for %v: %v", tc.inputs, got.Embeddings.Vectors)
		}
		for i, v := range got.Embeddings.Vectors {
			want := float32(1)
			if tc.inputs[i] == "cached" {
				want = 7
			}
			if v.Index != i || v.Vector[0] != want {
				t.Fatalf("input %d: got %v, want %v", i, v, want)
			}
		}
	}
}

func TestEmbedBatchDiscardsFailedProviderVectors(t *testing.T) {
	t.Parallel()
	failure := errors.New("permanent provider failure")
	provider := sigmatest.NewFauxEmbeddingProvider(
		sigmatest.EmbeddingScript{Response: sigma.Embeddings{Vectors: []sigma.Embedding{{Index: 0, Vector: []float32{7}}}}},
		sigmatest.EmbeddingScript{Response: sigma.Embeddings{Vectors: []sigma.Embedding{{Index: 0, Vector: []float32{99}}}}, Err: failure},
	)
	registry, err := sigmatest.EmbeddingRegistry(provider)
	if err != nil {
		t.Fatal(err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))
	cache := &countingEmbeddingCache{gets: make(map[sigma.EmbeddingCacheKey]int), values: make(map[sigma.EmbeddingCacheKey]sigma.Embedding)}
	cfg := sigma.EmbeddingBatchConfig{MaxRetries: 1, SplitOversized: true, CacheNamespace: "test", Cache: cache}
	model := sigmatest.EmbeddingModel()
	if _, err := client.EmbedBatch(t.Context(), model, sigma.EmbeddingDocuments([]string{"cached"}), cfg); err != nil {
		t.Fatal(err)
	}
	got, err := client.EmbedBatch(t.Context(), model, sigma.EmbeddingDocuments([]string{"uncached", "cached"}), cfg)
	if !errors.Is(err, failure) || len(got.Embeddings.Vectors) != 0 || len(cache.values) != 1 {
		t.Fatalf("failed batch returned %v, cache entries %d, error %v", got.Embeddings.Vectors, len(cache.values), err)
	}
}
