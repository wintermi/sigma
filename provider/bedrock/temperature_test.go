// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Newer Claude models reject temperature at any setting, on Bedrock as on the
// Anthropic API, whose catalog rows record it.
func TestConverseOmitsTemperatureForClaudeModelsThatRejectIt(t *testing.T) {
	t.Parallel()

	temperature := 0.2
	tests := []struct {
		id   sigma.ModelID
		want bool
	}{
		{id: "us.anthropic.claude-opus-4-7", want: false},
		{id: "global.anthropic.claude-sonnet-5", want: false},
		{id: "anthropic.claude-opus-4-6-v1", want: true},
		{id: "us.anthropic.claude-haiku-4-5-20251001-v1:0", want: true},
		{id: "amazon.nova-pro-v1:0", want: true},
	}
	for _, tt := range tests {
		t.Run(string(tt.id), func(t *testing.T) {
			t.Parallel()
			model, ok := sigma.GetModel(sigma.ProviderAmazonBedrock, tt.id)
			if !ok {
				t.Fatalf("missing generated model %s", tt.id)
			}
			payload, err := conversePayload(model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
				sigma.Options{Temperature: &temperature}, Config{Region: "us-east-1"})
			if err != nil {
				t.Fatal(err)
			}
			sent := payload.InferenceConfig != nil && payload.InferenceConfig.Temperature != nil
			if sent != tt.want {
				t.Fatalf("temperature sent = %v, want %v", sent, tt.want)
			}
		})
	}

	custom := bedrockTestModel(sigma.ProviderAmazonBedrock)
	custom.ID = "us.anthropic.claude-opus-4-7"
	custom.AnthropicMessagesCompat = &sigma.AnthropicMessagesCompat{SupportsTemperature: sigma.AnthropicCompatSupported}
	payload, err := conversePayload(custom, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{Temperature: &temperature}, Config{Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	if payload.InferenceConfig == nil || payload.InferenceConfig.Temperature == nil {
		t.Fatal("model compat allowing temperature was overridden")
	}
}
