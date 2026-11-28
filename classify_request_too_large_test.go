// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Anthropic's request_too_large code signals context overflow only as a whole
// identifier. Before the fix any longer identifier containing it, such as
// plugin_request_too_large, sent unrelated request errors into overflow
// recovery.
func TestClassifyErrorMatchesRequestTooLargeAsWholeIdentifier(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		status int
		body   string
		want   sigma.ErrorClass
	}{
		{
			name: "anthropic size error relayed as text",
			body: `{"error":{"message":"413 {\"error\":{\"type\":\"request_too_large\",\"message\":\"Request exceeds the maximum size\"}}"}}`,
			want: sigma.ErrorClassContextOverflow,
		},
		{
			name: "longer identifier without a status",
			body: `{"error":{"message":"plugin_request_too_large: plugin payload rejected"}}`,
			want: sigma.ErrorClassUnknown,
		},
		{
			name:   "longer identifier type without a message",
			status: 400,
			body:   `{"error":{"type":"plugin_request_too_large"}}`,
			want:   sigma.ErrorClassInvalidRequest,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := sigma.NewProviderError("custom", sigma.APIAnthropicMessages, "model", tt.status, "", 0, []byte(tt.body), sigma.ErrProviderResponse)
			if got := sigma.ClassifyError(err).Class; got != tt.want {
				t.Fatalf("class = %q, want %q", got, tt.want)
			}
		})
	}
}
