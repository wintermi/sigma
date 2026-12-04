// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

// A turn that generated an image through the Responses image_generation tool
// must not stop the conversation: the next request replays the turn with the
// image as placeholder text.
func TestResponsesReplaysGeneratedImageTurn(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID: "gpt-test", Provider: sigma.ProviderOpenAI, API: sigma.APIOpenAIResponses,
		SupportedInputs: []sigma.ContentBlockType{sigma.ContentBlockText, sigma.ContentBlockImage},
	}
	req := sigma.Request{Messages: []sigma.Message{
		sigma.UserText("draw a cat"),
		{
			Role: sigma.RoleAssistant, Provider: model.Provider, API: model.API, Model: model.ID, StopReason: sigma.StopReasonEndTurn,
			Content: []sigma.ContentBlock{sigma.ImageBase64("image/png", "ZmluYWw=")},
		},
		sigma.UserText("make it blue"),
	}}
	payload, err := responsesPayload(model, req, sigma.Options{})
	if err != nil {
		t.Fatalf("responsesPayload returned error: %v", err)
	}
	data, err := json.Marshal(payload["input"])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "(generated image omitted)") || strings.Contains(string(data), "ZmluYWw=") {
		t.Fatalf("input = %s, want the image replayed as placeholder text", data)
	}
}
