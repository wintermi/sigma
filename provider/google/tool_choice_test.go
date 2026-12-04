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

// Before the fix an unsupported tool choice was dropped, so a request for
// "required" ran in AUTO mode and the model could answer without a call.
func TestGenerativePayloadRejectsUnsupportedToolChoice(t *testing.T) {
	t.Parallel()

	tool := sigma.Tool{Name: "lookup", InputSchema: sigma.Schema{"type": "object"}}
	tests := []struct {
		name    string
		opts    sigma.Options
		wantErr bool
	}{
		{name: "provider neutral", opts: sigma.Options{ToolChoice: "required"}, wantErr: true},
		{name: "google option", opts: sigma.Options{GoogleOptions: &sigma.GoogleOptions{ToolChoice: "required"}}, wantErr: true},
		{name: "supported", opts: sigma.Options{ToolChoice: "ANY"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := generativePayload(sigma.Model{ID: "gemini-2.5-pro", Provider: sigma.ProviderGoogle}, sigma.Request{
				Messages: []sigma.Message{sigma.UserText("hi")},
				Tools:    []sigma.Tool{tool},
			}, tt.opts)
			if got := errors.Is(err, sigma.ErrInvalidOptions); got != tt.wantErr {
				t.Fatalf("error = %v, want invalid options %v", err, tt.wantErr)
			}
		})
	}
}
