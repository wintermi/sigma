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

// Google stream errors carry the HTTP status as a numeric code next to a gRPC
// status name. Before the fix the name replaced the code, so throttling and
// unavailability reported mid-stream were not retryable.
func TestStreamErrorEventClassifiesByNumericCode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string
		want sigma.ErrorClass
	}{
		{
			name: "resource exhausted",
			body: `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"Resource has been exhausted (e.g. check quota)."}}`,
			want: sigma.ErrorClassRateLimited,
		},
		{
			name: "deadline exceeded",
			body: `{"error":{"code":504,"status":"DEADLINE_EXCEEDED","message":"Deadline expired before operation could complete."}}`,
			want: sigma.ErrorClassTransient,
		},
		{
			name: "unavailable",
			body: `{"error":{"code":503,"status":"UNAVAILABLE","message":"The model is overloaded. Please try again later."}}`,
			want: sigma.ErrorClassTransient,
		},
		{
			name: "invalid argument",
			body: `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Request contains an invalid argument."}}`,
			want: sigma.ErrorClassInvalidRequest,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeGoogleSSE(t, w, "data: "+tt.body+"\n")
			}))
			t.Cleanup(server.Close)

			providerID := sigma.ProviderID("google-stream-error-status-test")
			model := googleTestModel(providerID)
			client := googleTestClient(t, providerID, model, server.URL)

			_, err := client.Complete(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}})
			if err == nil {
				t.Fatal("Complete returned nil error")
			}
			if got := sigma.ClassifyError(err).Class; got != tt.want {
				t.Fatalf("class = %q, want %q (err: %v)", got, tt.want, err)
			}
		})
	}
}
