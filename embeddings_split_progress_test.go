// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"context"
	"slices"
	"testing"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/sigmatest"
)

// oneVectorPerInput answers every embedding request with one vector per input.
type oneVectorPerInput struct{}

func (oneVectorPerInput) API() sigma.EmbeddingAPI { return sigmatest.EmbeddingAPI }

func (oneVectorPerInput) Embed(_ context.Context, model sigma.EmbeddingModel, req sigma.EmbeddingRequest, _ sigma.Options) (sigma.Embeddings, error) {
	out := sigma.Embeddings{Model: model.ID, Provider: model.Provider}
	for i := range req.Inputs {
		out.Vectors = append(out.Vectors, sigma.Embedding{Index: i, Vector: []float32{1}})
	}
	return out, nil
}

// Progress events name the caller's inputs. Before the fix the parts of a
// split input were reported by part number, so the parts of input 1 were
// reported as inputs 0 and 1.
func TestEmbedBatchReportsSplitPartsByTheirInputIndex(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	model := sigmatest.EmbeddingModel()
	if err := registry.RegisterEmbeddingProvider(model.Provider, oneVectorPerInput{}); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterEmbeddingModel(model); err != nil {
		t.Fatal(err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))

	var starts [][]int
	_, err := client.EmbedBatch(context.Background(), model,
		sigma.EmbeddingRequest{Inputs: []string{"aa", "bbbb cccc"}},
		sigma.EmbeddingBatchConfig{
			MaxBatchBytes:  5,
			SplitOversized: true,
			Progress: func(progress sigma.EmbeddingBatchProgress) error {
				if progress.Phase == sigma.EmbeddingBatchPhaseBatchStart {
					starts = append(starts, append([]int(nil), progress.InputIndexes...))
				}
				return nil
			},
		},
	)
	if err != nil {
		t.Fatalf("EmbedBatch returned error: %v", err)
	}
	reportedZero := 0
	for _, indexes := range starts {
		if slices.Contains(indexes, 0) {
			reportedZero++
		}
	}
	if reportedZero != 1 || len(starts) < 3 {
		t.Fatalf("batch_start indexes = %v, want input 0 once and the split parts as input 1", starts)
	}
}
