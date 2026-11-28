// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"math/rand/v2"
	"sort"
	"testing"
)

// Search keeps only its best results in a heap instead of sorting every item,
// so it must return what a stable sort by descending score did, ties in
// insertion order, for every limit.
func TestRetrievalTopItemsMatchesStableSort(t *testing.T) {
	t.Parallel()

	random := rand.New(rand.NewPCG(1, 2))
	items := make([]retrievalScoredItem, 200)
	for position := range items {
		// Few distinct scores, so ties are common.
		items[position] = retrievalScoredItem{score: float64(random.IntN(8)) / 8, position: position}
	}
	want := append([]retrievalScoredItem(nil), items...)
	sort.SliceStable(want, func(left, right int) bool { return want[left].score > want[right].score })

	for _, limit := range []int{1, 2, 7, 50, 199, 200} {
		best := make(retrievalTopItems, 0, limit)
		for _, item := range items {
			best.offer(item, limit)
		}
		got := best.sorted()
		if len(got) != limit {
			t.Fatalf("limit %d: kept %d items", limit, len(got))
		}
		for index := range got {
			if got[index].position != want[index].position {
				t.Fatalf("limit %d: result %d is item %d, want item %d", limit, index, got[index].position, want[index].position)
			}
		}
	}
}
