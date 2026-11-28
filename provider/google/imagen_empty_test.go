// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package google

import (
	"errors"
	"testing"

	"github.com/wintermi/sigma"
)

// Imagen answers a prompt whose images were all filtered with no images.
// Before the fix both shapes below returned a successful end-turn result with
// zero images and no error, so a blocked prompt looked like an empty success.
func TestImagenResponsesWithoutImagesAreNotSuccess(t *testing.T) {
	t.Parallel()

	model := sigma.ImageModel{ID: "imagen-test", Provider: sigma.ProviderGoogle, API: sigma.ImageAPIGoogleImages}
	tests := []struct {
		name     string
		body     string
		wantStop sigma.StopReason
		wantErr  bool
	}{
		{
			name:     "filtered with reasons",
			body:     `{"predictions":[{"raiFilteredReason":"Your current safety filter threshold filtered out the generated image."}]}`,
			wantStop: sigma.StopReasonContentFilter,
		},
		{
			name:     "no predictions",
			body:     `{}`,
			wantStop: sigma.StopReasonError,
			wantErr:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			out, err := decodeGoogleImagenResponse([]byte(tt.body), model)
			if got := out.StopReason; got != tt.wantStop {
				t.Fatalf("stop reason = %q, want %q", got, tt.wantStop)
			}
			if tt.wantErr != errors.Is(err, sigma.ErrProviderResponse) {
				t.Fatalf("error = %v, want provider error %v", err, tt.wantErr)
			}
			if len(out.Images) != 0 {
				t.Fatalf("images = %d, want none", len(out.Images))
			}
		})
	}
}
