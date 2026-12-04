// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"errors"
	"testing"

	"github.com/wintermi/sigma"
)

// A typed ReasoningEffort overrides ReasoningLevel on the wire. Before the fix
// only ReasoningLevel was validated, so an unsupported typed effort reached
// the provider and failed there instead of locally.
func TestValidateReasoningLevelChecksTheSentLevel(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID: "o-test", Provider: sigma.ProviderOpenAI, API: sigma.APIOpenAIResponses, SupportsThinking: true,
		UnsupportedThinkingLevels: []sigma.ThinkingLevel{sigma.ThinkingLevelOff},
	}
	tests := []struct {
		name    string
		opts    sigma.Options
		wantErr bool
	}{
		{name: "supported level", opts: sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh}},
		{name: "unsupported level", opts: sigma.Options{ReasoningLevel: sigma.ThinkingLevelOff}, wantErr: true},
		{
			name:    "unsupported typed effort over a supported level",
			opts:    sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh, OpenAIOptions: &sigma.OpenAIOptions{ReasoningEffort: sigma.ThinkingLevelOff}},
			wantErr: true,
		},
		{
			name: "supported typed effort over an unsupported level",
			opts: sigma.Options{ReasoningLevel: sigma.ThinkingLevelOff, OpenAIOptions: &sigma.OpenAIOptions{ReasoningEffort: sigma.ThinkingLevelLow}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := validateReasoningLevel(model, tt.opts, completionsCompat{})
			if got := errors.Is(err, sigma.ErrInvalidOptions); got != tt.wantErr {
				t.Fatalf("error = %v, want invalid options %v", err, tt.wantErr)
			}
		})
	}
}
