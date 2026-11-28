// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package vertexai

import (
	"errors"
	"fmt"
	"syscall"
	"testing"

	"github.com/wintermi/sigma"
)

// A Vertex token refresh that loses its connection can succeed when retried.
// Before the fix every auth error was classified as an invalid request, so a
// brief network failure was never retried. Other auth failures stay invalid.
func TestAuthErrorClassifiesNetworkFailuresAsTransient(t *testing.T) {
	t.Parallel()

	model := sigma.Model{Provider: sigma.ProviderGoogleVertex, ID: "gemini-test"}
	tests := []struct {
		name      string
		cause     error
		wantClass sigma.ErrorClass
	}{
		{
			name:      "connection reset during refresh",
			cause:     fmt.Errorf(`Post "https://oauth2.googleapis.com/token": %w`, syscall.ECONNRESET),
			wantClass: sigma.ErrorClassTransient,
		},
		{
			name:      "rejected refresh token",
			cause:     errors.New("oauth2: invalid_grant"),
			wantClass: sigma.ErrorClassInvalidRequest,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := AuthError(model, "google vertex: resolve token: "+tt.cause.Error(), tt.cause)
			classification := sigma.ClassifyError(err)
			if got := classification.Class; got != tt.wantClass {
				t.Fatalf("class = %q, want %q", got, tt.wantClass)
			}
			if got, want := classification.RetryHint.Retryable, tt.wantClass == sigma.ErrorClassTransient; got != want {
				t.Fatalf("retryable = %v, want %v", got, want)
			}
		})
	}
}
