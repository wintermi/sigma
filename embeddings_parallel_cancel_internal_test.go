// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"context"
	"errors"
	"testing"
)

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
