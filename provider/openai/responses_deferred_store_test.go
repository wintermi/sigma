// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wintermi/sigma"
)

// OpenAI rejects background requests that are not stored, so deferred requests
// are stored unless the caller sets the store option.
func TestResponsesDeferredStoresByDefault(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		options []sigma.Option
		want    bool
	}{
		{name: "default", want: true},
		{name: "explicit store", options: []sigma.Option{sigma.WithProviderOption(sigma.ProviderOpenAI, "store", true)}, want: true},
		{name: "explicit no store", options: []sigma.Option{sigma.WithProviderOption(sigma.ProviderOpenAI, "store", false)}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			requests := make(chan capturedRequest, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				captureRequest(t, requests, r)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"resp_background","status":"queued"}`))
			}))
			t.Cleanup(server.Close)

			model := responsesTestModel(sigma.ProviderOpenAI)
			client := responsesTestClient(t, sigma.ProviderOpenAI, model, server.URL)
			if _, err := client.SubmitDeferred(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}, tt.options...); err != nil {
				t.Fatalf("SubmitDeferred returned error: %v", err)
			}
			var payload map[string]any
			if err := json.Unmarshal(receiveRequest(t, requests).Body, &payload); err != nil {
				t.Fatalf("decode request payload: %v", err)
			}
			if payload["background"] != true || payload["store"] != tt.want {
				t.Fatalf("background = %v store = %v, want background true store %v", payload["background"], payload["store"], tt.want)
			}
		})
	}
}
