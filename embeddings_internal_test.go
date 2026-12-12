// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"context"
	"errors"
	"runtime"
	"testing"
)

// runSingletonEmbeddingWork runs n work items of one vector each, as a batch
// split into one group per input does, and returns the bytes allocated and
// the merged result.
func runSingletonEmbeddingWork(t *testing.T, batcher *embeddingBatcher, n int) (uint64, []Embedding) {
	t.Helper()
	vector := []float32{1}
	work := make([]embeddingBatchWork, n)
	for i := range work {
		result := []Embedding{{Index: i, Vector: vector}}
		work[i] = func() ([]Embedding, error) { return result, nil }
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	out, err := batcher.runEmbeddingWork(work)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatalf("runEmbeddingWork returned error: %v", err)
	}
	return after.TotalAlloc - before.TotalAlloc, out
}

// Models that take one input per request split a batch into one group per
// input. Before the fix merging the groups copied every result gathered so
// far for each group, so 100k inputs made about 5e9 copies. Not parallel: it
// measures process-wide allocation.
func TestEmbeddingWorkMergesResultsLinearly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for name, batcher := range map[string]*embeddingBatcher{
		"sequential": {ctx: context.Background()},
		"parallel":   {ctx: ctx, cancel: cancel, workers: make(chan struct{})},
	} {
		small, out := runSingletonEmbeddingWork(t, batcher, 5_000)
		if len(out) != 5_000 || out[0].Index != 0 || out[4_999].Index != 4_999 {
			t.Fatalf("%s: merged %d results out of order", name, len(out))
		}
		large, _ := runSingletonEmbeddingWork(t, batcher, 20_000)
		if ratio := float64(large) / float64(small); ratio > 8 {
			t.Fatalf("%s: 4x the groups allocated %.1fx the memory, want linear growth", name, ratio)
		}
	}
}

// A parallel batch waiting for a free request slot when the caller cancels
// must report an aborted embedding, as sequential batches do. Before the fix
// it returned the bare context error, so errors.Is(err, ErrAborted) was false.
func TestParallelEmbeddingSlotWaitReportsAbort(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	batcher := &embeddingBatcher{ctx: ctx, sem: make(chan struct{}, 1)}
	batcher.sem <- struct{}{}
	cancel()

	_, err := batcher.callProvider(nil, 1)
	if !errors.Is(err, ErrAborted) {
		t.Fatalf("error = %v, want ErrAborted", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want the context cause kept", err)
	}
}
