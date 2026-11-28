// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"runtime"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

// The splitter indexes runes to cut chunks on rune boundaries. Its table took
// 16 bytes per byte of text, so a 50 MB document needed 800 MB. Not parallel:
// it measures process-wide allocation.
func TestSplitRetrievalTextIndexesRunesCompactly(t *testing.T) {
	text := strings.Repeat("retrieval text ", 1<<20/15)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	chunks, err := sigma.SplitRetrievalText(text, sigma.RetrievalSplitterConfig{ChunkSize: 4096})
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatalf("SplitRetrievalText returned error: %v", err)
	}
	if len(chunks) == 0 || chunks[len(chunks)-1].EndByte != len(text) {
		t.Fatal("chunks do not cover the text")
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 10*uint64(len(text)) {
		t.Fatalf("splitting %d bytes allocated %d bytes, want well under 16 per byte", len(text), allocated)
	}
}
