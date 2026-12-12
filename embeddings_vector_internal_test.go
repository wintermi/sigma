// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"errors"
	"math"
	"reflect"
	"testing"
)

func TestRegressionFiniteWeightedVectorRemainsFinite(t *testing.T) {
	t.Parallel()
	got, err := CombineEmbeddingVectors([][]float32{{math.MaxFloat32}}, []int{2})
	if err != nil || len(got) != 1 || got[0] != 1 {
		t.Fatalf("weighted single positive finite vector = %v, %v; want [1], nil", got, err)
	}
}

func TestCombineEmbeddingVectorsWideArithmetic(t *testing.T) {
	t.Parallel()
	maxInt := int(^uint(0) >> 1)
	for _, tc := range []struct {
		name    string
		vectors [][]float32
		weights []int
		want    []float32
		wantErr error
	}{
		{"wide coordinates", [][]float32{{math.MaxFloat32, math.MaxFloat32}}, []int{2}, []float32{float32(1 / math.Sqrt2), float32(1 / math.Sqrt2)}, nil},
		{"large total", [][]float32{{1}, {1}}, []int{maxInt, maxInt}, []float32{1}, nil},
		{"negative total", [][]float32{{1, 0}, {0, 1}}, []int{-3, -4}, []float32{0.6, 0.8}, nil},
		{"exact zero total", [][]float32{{1}, {1}, {1}, {1}}, []int{maxInt, 1, -maxInt, -1}, nil, ErrEmbeddingVectorZeroWeight},
		{"zero vector", [][]float32{{1}, {1}}, []int{1, -1}, nil, ErrEmbeddingVectorZeroWeight},
		{"zero norm", [][]float32{{1}, {-1}}, []int{1, 1}, nil, ErrEmbeddingVectorZeroNorm},
		{"dimensions", [][]float32{{1}, {1, 2}}, []int{1, 1}, nil, ErrEmbeddingVectorDimensionMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			before := make([][]float32, len(tc.vectors))
			for i := range tc.vectors {
				before[i] = append([]float32(nil), tc.vectors[i]...)
			}
			got, err := CombineEmbeddingVectors(tc.vectors, tc.weights)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err=%v; want %v", err, tc.wantErr)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("vector=%v; want %v", got, tc.want)
			}
			if !reflect.DeepEqual(tc.vectors, before) {
				t.Fatal("input mutated")
			}
		})
	}
}

// RankEmbeddingsByCosine checks and measures the query once instead of per
// candidate, so each candidate must still score, and fail, exactly as
// CosineSimilarity does.
func TestRankEmbeddingsByCosineMatchesCosineSimilarity(t *testing.T) {
	t.Parallel()

	nan := float32(math.NaN())
	for name, tt := range map[string]struct {
		query      []float32
		candidates [][]float32
	}{
		"scores":           {[]float32{1, 2}, [][]float32{{2, 1}, {-1, 0.5}, {1, 2}}},
		"dimension":        {[]float32{1, 2}, [][]float32{{1, 2}, {1}}},
		"nonfinite query":  {[]float32{nan, 1}, [][]float32{{1, 2}}},
		"nonfinite vector": {[]float32{1, 2}, [][]float32{{1, nan}}},
		"zero query":       {[]float32{0, 0}, [][]float32{{1, 2}}},
		"zero candidate":   {[]float32{1, 2}, [][]float32{{0, 0}}},
		"mismatch first":   {[]float32{nan, 1}, [][]float32{{1}}},
	} {
		candidates := make([]Embedding, len(tt.candidates))
		for i, vector := range tt.candidates {
			candidates[i] = Embedding{Index: i, Vector: vector}
		}
		ranked, err := RankEmbeddingsByCosine(tt.query, candidates)
		var wantErr error
		want := make(map[int]float64)
		for i, vector := range tt.candidates {
			score, err := CosineSimilarity(tt.query, vector)
			if err != nil {
				wantErr = err
				break
			}
			want[i] = score
		}
		if !errors.Is(err, wantErr) || (wantErr == nil) != (err == nil) {
			t.Fatalf("%s: error = %v, want %v", name, err, wantErr)
		}
		for _, score := range ranked {
			if score.Score != want[score.Embedding.Index] {
				t.Fatalf("%s: candidate %d scored %v, want %v", name, score.Embedding.Index, score.Score, want[score.Embedding.Index])
			}
		}
	}
}

func TestEmbeddingBatchIndexCoverage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		indexes []int
		valid   bool
	}{
		{"complete", []int{0, 1, 2}, true},
		{"missing", []int{0, 1}, false},
		{"extra duplicate", []int{0, 1, 2, 2}, false},
		{"extra distinct", []int{0, 1, 2, 3}, false},
		{"duplicate", []int{0, 1, 1}, false},
		{"out of order", []int{1, 0, 2}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			vectors := make([]Embedding, len(tc.indexes))
			for i, index := range tc.indexes {
				vectors[i].Index = index
			}
			err := validateEmbeddingBatchIndexes(vectors, 3)
			if tc.valid {
				if err != nil {
					t.Fatal(err)
				}
			} else if !errors.Is(err, ErrProviderResponse) {
				t.Fatalf("indexes %v returned %v", tc.indexes, err)
			}
		})
	}
}
