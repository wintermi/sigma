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

// Before the fix an unsupported tool choice was dropped, so the request ran
// in AUTO mode and the model could answer without a call. required is the
// provider-neutral forced call and maps to ANY.
func TestGenerativePayloadMapsOrRejectsToolChoice(t *testing.T) {
	t.Parallel()

	tool := sigma.Tool{Name: "lookup", InputSchema: sigma.Schema{"type": "object"}}
	tests := []struct {
		name     string
		opts     sigma.Options
		wantMode string
	}{
		{name: "provider neutral required", opts: sigma.Options{ToolChoice: "required"}, wantMode: "ANY"},
		{name: "google option required", opts: sigma.Options{GoogleOptions: &sigma.GoogleOptions{ToolChoice: "required"}}, wantMode: "ANY"},
		{name: "native mode", opts: sigma.Options{ToolChoice: "ANY"}, wantMode: "ANY"},
		{name: "unknown", opts: sigma.Options{ToolChoice: "sometimes"}},
	}
	model := sigma.Model{ID: "gemini-2.5-pro", Provider: sigma.ProviderGoogle}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			payload, err := generativePayload(model, sigma.Request{
				Messages: []sigma.Message{sigma.UserText("hi")},
				Tools:    []sigma.Tool{tool},
			}, tt.opts)
			if tt.wantMode == "" {
				var sigmaErr *sigma.Error
				if !errors.Is(err, sigma.ErrInvalidOptions) || !errors.As(err, &sigmaErr) || sigmaErr.Provider != model.Provider || sigmaErr.Model != model.ID {
					t.Fatalf("error = %#v, want invalid options naming the provider and model", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			config, _ := payload["toolConfig"].(map[string]any)
			calling, _ := config["functionCallingConfig"].(map[string]any)
			if calling["mode"] != tt.wantMode {
				t.Fatalf("toolConfig = %#v, want mode %s", payload["toolConfig"], tt.wantMode)
			}
		})
	}
}
