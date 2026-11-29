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

// An embedder or retrieval index built with a nil client uses the default
// registry, as other nil-client calls do, so it sees embedding providers and
// models registered after it was built. Not parallel: it registers on the
// default registry.
func TestNilClientEmbeddingHelpersUseDefaultRegistry(t *testing.T) {
	model := sigmatest.EmbeddingModel()
	model.Provider = "nil-client-embedding-test"
	embedder := sigma.NewEmbeddingEmbedder(nil, model, sigma.EmbeddingEmbedderConfig{})
	index := sigma.NewInMemoryRetrievalIndex(nil, model, sigma.InMemoryRetrievalIndexConfig{})

	script := sigmatest.EmbeddingScript{Response: sigma.Embeddings{Vectors: []sigma.Embedding{{Index: 0, Vector: []float32{1, 0}}}}}
	if err := sigma.RegisterDefaultEmbeddingProvider(model.Provider, sigmatest.NewFauxEmbeddingProvider(script, script), sigma.WithOverride()); err != nil {
		t.Fatal(err)
	}
	if err := sigma.RegisterDefaultEmbeddingModel(model, sigma.WithOverride()); err != nil {
		t.Fatal(err)
	}

	if _, err := embedder.EmbedQuery(context.Background(), "query"); err != nil {
		t.Errorf("embedder: %v", err)
	}
	if err := index.AddDocuments(context.Background(), []sigma.RetrievalDocument{{ID: "doc", Text: "text"}}); err != nil {
		t.Errorf("retrieval index: %v", err)
	}
}
