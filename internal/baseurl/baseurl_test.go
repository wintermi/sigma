// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package baseurl

import "testing"

// Each source gives way only to those above it, and blank sources are skipped.
func TestResolvePrecedence(t *testing.T) {
	t.Parallel()

	all := Sources{Request: "https://request/", Model: "https://model", Configured: "https://configured", Catalog: "https://catalog", Fallback: "https://fallback"}
	tests := []struct {
		name    string
		sources Sources
		want    string
	}{
		{name: "request option wins", sources: all, want: "https://request"},
		{name: "custom model beats configured", sources: Sources{Model: all.Model, Configured: all.Configured, Catalog: all.Catalog, Fallback: all.Fallback}, want: "https://model"},
		{name: "configured beats catalog", sources: Sources{Configured: all.Configured, Catalog: all.Catalog, Fallback: all.Fallback}, want: "https://configured"},
		{name: "catalog beats fallback", sources: Sources{Catalog: all.Catalog, Fallback: all.Fallback}, want: "https://catalog"},
		{name: "fallback", sources: Sources{Configured: "  ", Fallback: all.Fallback}, want: "https://fallback"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := Resolve(tt.sources); got != tt.want {
				t.Fatalf("Resolve = %q, want %q", got, tt.want)
			}
		})
	}
}
