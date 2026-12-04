// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package anthropic_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wintermi/sigma"
)

// Catalog rows carry an anthropic-version header. Before the fix it was
// applied after the anthropic_version option, so the option had no effect on
// catalog models.
func TestAnthropicVersionOptionOutranksCatalogHeader(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		options []sigma.Option
		want    string
	}{
		{name: "catalog header", want: "2023-06-01"},
		{
			name:    "version option",
			options: []sigma.Option{sigma.WithProviderOptions("anthropic-version-test", map[string]any{"anthropic_version": "2099-01-01"})},
			want:    "2099-01-01",
		},
		{
			name: "request header outranks the option",
			options: []sigma.Option{
				sigma.WithProviderOptions("anthropic-version-test", map[string]any{"anthropicVersion": "2099-01-01"}),
				sigma.WithHeader("Anthropic-Version", "2100-01-01"),
			},
			want: "2100-01-01",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			requests := make(chan capturedRequest, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				captureRequest(t, requests, r)
				writeMessagesSSE(t, w, completedEvent)
			}))
			t.Cleanup(server.Close)

			providerID := sigma.ProviderID("anthropic-version-test")
			model := anthropicTestModel(providerID)
			model.ProviderMetadata = map[string]any{"headers": map[string]any{"anthropic-version": "2023-06-01"}}
			client := anthropicTestClient(t, providerID, model, server.URL)
			if _, err := client.Complete(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}, tt.options...); err != nil {
				t.Fatalf("Complete returned error: %v", err)
			}
			assertHeader(t, receiveRequest(t, requests).Headers, "Anthropic-Version", tt.want)
		})
	}
}
