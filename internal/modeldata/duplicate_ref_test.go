// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package modeldata

import (
	"strings"
	"testing"
)

// The registry keys models by provider and ID, so two catalog rows that
// differ only by API cannot both register. Before the fix validation allowed
// them, and registering the built-in catalog stopped at the second row,
// silently leaving out every row after it.
func TestCatalogValidationRejectsRowsSharingProviderAndID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		duplicate func(Catalog) Catalog
	}{
		{name: "text", duplicate: func(c Catalog) Catalog {
			row := c.TextModels[0]
			row.API = row.API + "-other"
			c.TextModels = append(c.TextModels, row)
			return c
		}},
		{name: "image", duplicate: func(c Catalog) Catalog {
			row := c.ImageModels[0]
			row.API = row.API + "-other"
			c.ImageModels = append(c.ImageModels, row)
			return c
		}},
		{name: "embedding", duplicate: func(c Catalog) Catalog {
			row := c.EmbeddingModels[0]
			row.API = row.API + "-other"
			c.EmbeddingModels = append(c.EmbeddingModels, row)
			return c
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			catalog, err := Load("catalog.json")
			if err != nil {
				t.Fatalf("Load returned error: %v", err)
			}
			err = tt.duplicate(catalog).Validate()
			if err == nil || !strings.Contains(err.Error(), "duplicate provider/id") {
				t.Fatalf("Validate error = %v, want a duplicate provider/id error", err)
			}
		})
	}
}
