// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"testing"

	"github.com/wintermi/sigma"
)

// OpenCode Go rejects request bodies over 48 MiB inside an "Upstream request
// failed" wrapper that reads as transient. Only a smaller conversation fixes
// it, so it must reach overflow recovery rather than be retried or reported as
// an invalid request.
func TestClassifyErrorTreatsRequestBodyLimitAsOverflow(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		status int
		body   string
		want   sigma.ErrorClass
	}{
		{
			name:   "invalid request type",
			status: 400,
			body:   `{"type":"error","error":{"type":"invalid_request_error","message":"Upstream request failed: [invalid_request_error] decoded body exceeds 50331648 bytes"}}`,
			want:   sigma.ErrorClassContextOverflow,
		},
		{
			name:   "message only",
			status: 400,
			body:   `{"error":{"message":"Upstream request failed: decoded body exceeds 50331648 bytes"}}`,
			want:   sigma.ErrorClassContextOverflow,
		},
		{
			name:   "upstream failure without the limit stays transient",
			status: 400,
			body:   `{"error":{"message":"Upstream request failed: connection reset"}}`,
			want:   sigma.ErrorClassTransient,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := sigma.NewProviderError(sigma.ProviderOpenCodeGo, sigma.APIOpenAICompletions, "model", tt.status, "", 0, []byte(tt.body), sigma.ErrProviderResponse)
			if got := sigma.ClassifyError(err).Class; got != tt.want {
				t.Fatalf("class = %q, want %q", got, tt.want)
			}
			message := sigma.AssistantMessage{StopReason: sigma.StopReasonError, Diagnostics: []sigma.Diagnostic{err.Diagnostic()}}
			if got := sigma.IsContextOverflow(message, 0); got != (tt.want == sigma.ErrorClassContextOverflow) {
				t.Fatalf("IsContextOverflow = %v, want %v", got, tt.want == sigma.ErrorClassContextOverflow)
			}
		})
	}
}
