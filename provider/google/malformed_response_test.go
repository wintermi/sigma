// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package google_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wintermi/sigma"
)

// MALFORMED_RESPONSE ends a generation the model did not complete; a new
// attempt succeeds, so callers must see it as retryable. OTHER stays final.
func TestGenerativeMalformedResponseStopIsRetryable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		reason    string
		class     sigma.ErrorClass
		retryable bool
	}{
		{reason: "MALFORMED_RESPONSE", class: sigma.ErrorClassTransient, retryable: true},
		{reason: "OTHER", class: sigma.ErrorClassProvider, retryable: false},
	}
	for _, tt := range tests {
		t.Run(tt.reason, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeGoogleSSE(t, w, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"partial"}]},"finishReason":"`+tt.reason+`"}]}
`)
			}))
			t.Cleanup(server.Close)

			providerID := sigma.ProviderID("google-malformed-response-test-" + tt.reason)
			model := googleTestModel(providerID)
			client := googleTestClient(t, providerID, model, server.URL)

			_, err := client.Complete(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}})
			if err == nil {
				t.Fatal("Complete error = nil, want a finish reason error")
			}
			classification := sigma.ClassifyError(err)
			if classification.Class != tt.class || classification.RetryHint.Retryable != tt.retryable {
				t.Fatalf("classification = %s retryable %v, want %s retryable %v (err %v)",
					classification.Class, classification.RetryHint.Retryable, tt.class, tt.retryable, err)
			}
		})
	}
}
