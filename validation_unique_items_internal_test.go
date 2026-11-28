// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"
)

// referenceUniqueItemsError is the pairwise uniqueItems check that keyed
// grouping replaced.
func referenceUniqueItemsError(array []any) string {
	for i := range array {
		for j := i + 1; j < len(array); j++ {
			if jsonEqual(array[i], array[j]) {
				return fmt.Sprintf("$[%d]", j)
			}
		}
	}
	return ""
}

// uniqueItems now groups items by a canonical key instead of comparing every
// pair, so it must accept and reject the same arrays and name the same item.
func TestUniqueItemsMatchesPairwiseCheck(t *testing.T) {
	t.Parallel()

	values := []any{
		json.Number("1"), json.Number("1.0"), json.Number("10e-1"), 1.0, int64(1), json.Number("2"), json.Number("-0"), json.Number("0"),
		"1", "a", "b", true, false, nil,
		map[string]any{"a": json.Number("1"), "b": "x"},
		map[string]any{"b": "x", "a": json.Number("1.00")},
		map[string]any{"a": json.Number("2")},
		[]any{json.Number("1"), "a"},
		[]any{"a", json.Number("1")},
		[]string{"x"},
		[]string{"y"},
	}
	schema := map[string]any{"uniqueItems": true}
	random := rand.New(rand.NewPCG(3, 4))
	for trial := range 2000 {
		array := make([]any, random.IntN(8))
		for i := range array {
			array[i] = values[random.IntN(len(values))]
		}
		want := referenceUniqueItemsError(array)
		err := validateUniqueItems(schema, array, "$", "tool")
		if (err == nil) != (want == "") {
			t.Fatalf("trial %d %v: error = %v, want duplicate at %q", trial, array, err, want)
		}
		if err != nil {
			var validation *ToolValidationError
			if !errors.As(err, &validation) || validation.Path != want {
				t.Fatalf("trial %d %v: error = %v, want duplicate at %q", trial, array, err, want)
			}
		}
	}
}
