// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package vertexai

import "testing"

// Vertex serves the us and eu multi-region locations from
// aiplatform.{location}.rep.googleapis.com. Before the fix they got the
// regional {location}-aiplatform.googleapis.com form, a host that does not
// exist, so every request failed.
func TestBaseURLForLocations(t *testing.T) {
	t.Parallel()

	for location, want := range map[string]string{
		"global":      "https://aiplatform.googleapis.com/v1",
		"us-central1": "https://us-central1-aiplatform.googleapis.com/v1",
		"us":          "https://aiplatform.us.rep.googleapis.com/v1",
		"eu":          "https://aiplatform.eu.rep.googleapis.com/v1",
	} {
		got, err := BaseURL(Config{Location: location, APIVersion: "v1"})
		if err != nil {
			t.Fatalf("%s: BaseURL returned error: %v", location, err)
		}
		if got != want {
			t.Errorf("%s: base URL = %q, want %q", location, got, want)
		}
	}
}
