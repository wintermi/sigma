// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"cmp"
	"errors"
	"math"
	"math/big"
	"slices"
)

var (
	// ErrEmbeddingVectorDimensionMismatch reports vectors with incompatible dimensions.
	ErrEmbeddingVectorDimensionMismatch = errors.New("embedding vector dimensions do not match")
	// ErrEmbeddingVectorZeroNorm reports a vector that cannot be normalized.
	ErrEmbeddingVectorZeroNorm = errors.New("embedding vector norm is zero")
	// ErrEmbeddingVectorWeightMismatch reports a weight list that does not match the vector list.
	ErrEmbeddingVectorWeightMismatch = errors.New("embedding vector weights do not match vectors")
	// ErrEmbeddingVectorZeroWeight reports a weighted operation with no effective weight.
	ErrEmbeddingVectorZeroWeight = errors.New("embedding vector weight sum is zero")
	// ErrEmbeddingVectorNonFinite reports a vector containing NaN or infinity.
	ErrEmbeddingVectorNonFinite = errors.New("embedding vector contains NaN or infinity")
)

// DotProduct calculates the dot product for two embedding vectors.
func DotProduct(a, b []float32) (float64, error) {
	if len(a) != len(b) {
		return 0, ErrEmbeddingVectorDimensionMismatch
	}
	if len(a) == 0 {
		return 0, nil
	}
	// Finite float32 products cannot overflow float64, while any NaN or Inf
	// element makes the accumulator non-finite irreversibly.
	score := dotProduct(a, b)
	if math.IsNaN(score) || math.IsInf(score, 0) {
		return 0, ErrEmbeddingVectorNonFinite
	}
	return score, nil
}

// dotProduct is DotProduct for vectors of equal length already known to be
// finite.
func dotProduct(a, b []float32) float64 {
	if len(a) == 0 {
		return 0
	}
	_ = b[len(a)-1]
	var score float64
	for i, av := range a {
		score += float64(av) * float64(b[i])
	}
	return score
}

// CosineSimilarity calculates cosine similarity for two embedding vectors.
func CosineSimilarity(a, b []float32) (float64, error) {
	if len(a) != len(b) {
		return 0, ErrEmbeddingVectorDimensionMismatch
	}
	if len(a) == 0 {
		return 0, ErrEmbeddingVectorZeroNorm
	}
	_ = b[len(a)-1]
	var dot, sumA, sumB float64
	for i, av := range a {
		fa := float64(av)
		fb := float64(b[i])
		dot += fa * fb
		sumA += fa * fa
		sumB += fb * fb
	}
	if math.IsNaN(sumA) || math.IsInf(sumA, 0) || math.IsNaN(sumB) || math.IsInf(sumB, 0) {
		return 0, ErrEmbeddingVectorNonFinite
	}
	if sumA == 0 || sumB == 0 {
		return 0, ErrEmbeddingVectorZeroNorm
	}
	return dot / (math.Sqrt(sumA) * math.Sqrt(sumB)), nil
}

// NormalizeEmbeddingVector returns a unit-length copy of vector.
func NormalizeEmbeddingVector(vector []float32) ([]float32, error) {
	norm, err := checkedEmbeddingVectorNorm(vector)
	if err != nil {
		return nil, err
	}
	normalized := make([]float32, len(vector))
	for i, value := range vector {
		normalized[i] = float32(float64(value) / norm)
	}
	return normalized, nil
}

// normalizeEmbeddingVectorInPlace normalizes a caller-owned vector without
// allocating a second slice.
func normalizeEmbeddingVectorInPlace(vector []float32) error {
	norm, err := checkedEmbeddingVectorNorm(vector)
	if err != nil {
		return err
	}
	for i, value := range vector {
		vector[i] = float32(float64(value) / norm)
	}
	return nil
}

func checkedEmbeddingVectorNorm(vector []float32) (float64, error) {
	var sumSq float64
	for _, value := range vector {
		fv := float64(value)
		sumSq += fv * fv
	}
	if math.IsNaN(sumSq) || math.IsInf(sumSq, 0) {
		return 0, ErrEmbeddingVectorNonFinite
	}
	if sumSq == 0 {
		return 0, ErrEmbeddingVectorZeroNorm
	}
	return math.Sqrt(sumSq), nil
}

// CombineEmbeddingVectors returns a normalized weighted average of embedding vectors.
func CombineEmbeddingVectors(vectors [][]float32, weights []int) ([]float32, error) {
	if len(vectors) != len(weights) {
		return nil, ErrEmbeddingVectorWeightMismatch
	}
	if len(vectors) == 0 {
		return nil, ErrEmbeddingVectorZeroWeight
	}
	dimensions := len(vectors[0])
	combined := make([]float64, dimensions)
	var weightSum int64
	var bigTotal, bigWeight big.Int
	useBigWeight := false

	for i, vector := range vectors {
		if len(vector) != dimensions {
			return nil, ErrEmbeddingVectorDimensionMismatch
		}
		weight := weights[i]
		fw := float64(weight)
		for j, value := range vector {
			if value-value != 0 {
				return nil, ErrEmbeddingVectorNonFinite
			}
			combined[j] += float64(value) * fw
		}
		weightSum, useBigWeight = accumulateWeight(weightSum, useBigWeight, &bigTotal, &bigWeight, int64(weight))
	}

	weightSign := combinedWeightSign(weightSum, useBigWeight, &bigTotal)
	if weightSign == 0 {
		return nil, ErrEmbeddingVectorZeroWeight
	}
	return normalizeCombinedVector(combined, weightSign)
}

func accumulateWeight(weightSum int64, useBig bool, bigTotal *big.Int, bigWeight *big.Int, w int64) (int64, bool) {
	if useBig {
		bigTotal.Add(bigTotal, bigWeight.SetInt64(w))
		return weightSum, true
	}
	if sum, ok := addInt64(weightSum, w); ok {
		return sum, false
	}
	bigTotal.SetInt64(weightSum)
	bigTotal.Add(bigTotal, bigWeight.SetInt64(w))
	return weightSum, true
}

func combinedWeightSign(weightSum int64, useBig bool, bigTotal *big.Int) int {
	if useBig {
		return bigTotal.Sign()
	}
	switch {
	case weightSum > 0:
		return 1
	case weightSum < 0:
		return -1
	default:
		return 0
	}
}

func normalizeCombinedVector(combined []float64, weightSign int) ([]float32, error) {
	var maxAbs float64
	for _, value := range combined {
		if abs := math.Abs(value); abs > maxAbs {
			maxAbs = abs
		}
	}
	if maxAbs == 0 {
		return nil, ErrEmbeddingVectorZeroNorm
	}
	// Normalization cancels the magnitude of the total weight. Its sign still
	// determines the direction of an average with signed weights.
	result := make([]float32, len(combined))
	sign := float64(weightSign)
	if maxAbs >= 1e-140 && maxAbs <= 1e140 {
		var sumSq float64
		for _, value := range combined {
			sumSq += value * value
		}
		norm := math.Sqrt(sumSq)
		for i, value := range combined {
			result[i] = float32(value / norm * sign)
		}
		return result, nil
	}
	var sumSq float64
	for _, value := range combined {
		scaled := value / maxAbs
		sumSq += scaled * scaled
	}
	scaledNorm := math.Sqrt(sumSq)
	for i, value := range combined {
		result[i] = float32((value / maxAbs) / scaledNorm * sign)
	}
	return result, nil
}

// RankEmbeddingsByCosine scores candidates against query and sorts by descending similarity.
func RankEmbeddingsByCosine(query []float32, candidates []Embedding) ([]EmbeddingScore, error) {
	scores := make([]EmbeddingScore, 0, len(candidates))
	// The query is checked and measured once rather than per candidate. Each
	// candidate still reports the error CosineSimilarity would.
	queryFinite, querySumSq, queryNorm := false, 0.0, 0.0
	if len(candidates) > 0 {
		for _, value := range query {
			fv := float64(value)
			querySumSq += fv * fv
		}
		queryFinite = !math.IsNaN(querySumSq) && !math.IsInf(querySumSq, 0)
		if queryFinite {
			queryNorm = math.Sqrt(querySumSq)
		}
	}
	for _, candidate := range candidates {
		if len(candidate.Vector) != len(query) {
			return nil, ErrEmbeddingVectorDimensionMismatch
		}
		if !queryFinite {
			return nil, ErrEmbeddingVectorNonFinite
		}
		var dot, candidateSumSq float64
		if len(query) > 0 {
			vec := candidate.Vector
			_ = vec[len(query)-1]
			for i, qv := range query {
				fq := float64(qv)
				fc := float64(vec[i])
				dot += fq * fc
				candidateSumSq += fc * fc
			}
		}
		if math.IsNaN(candidateSumSq) || math.IsInf(candidateSumSq, 0) {
			return nil, ErrEmbeddingVectorNonFinite
		}
		if querySumSq == 0 || candidateSumSq == 0 {
			return nil, ErrEmbeddingVectorZeroNorm
		}
		score := dot / (queryNorm * math.Sqrt(candidateSumSq))
		scores = append(scores, EmbeddingScore{
			Embedding: Embedding{
				Index:  candidate.Index,
				Vector: append([]float32(nil), candidate.Vector...),
			},
			Score: score,
		})
	}
	slices.SortStableFunc(scores, func(a, b EmbeddingScore) int {
		if a.Score == b.Score {
			return cmp.Compare(a.Embedding.Index, b.Embedding.Index)
		}
		if a.Score > b.Score {
			return -1
		}
		return 1
	})
	return scores, nil
}
