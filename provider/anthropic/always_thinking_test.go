// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package anthropic

import (
	"errors"
	"testing"

	"github.com/wintermi/sigma"
)

// Kimi K3 models always think, and their metadata says thinking cannot be
// turned off. Before the fix every request without a thinking level asked
// them to disable thinking, and Off was sent as a disable instead of being
// rejected like other unsupported levels.
func TestAlwaysThinkingModelsAreNotAskedToDisableThinking(t *testing.T) {
	t.Parallel()

	model, ok := sigma.DefaultRegistry().Model(sigma.ProviderKimiCoding, "k3")
	if !ok {
		t.Fatal("kimi-coding/k3 is not in the catalog")
	}
	compat := anthropicMessagesCompat(model, DefaultBaseURL, nil)
	req := sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}

	payload, err := messagesPayload(model, req, sigma.Options{}, compat)
	if err != nil {
		t.Fatalf("messagesPayload returned error: %v", err)
	}
	if thinking, ok := payload["thinking"]; ok {
		t.Fatalf("thinking = %#v, want the model's own default without a level", thinking)
	}

	_, err = messagesPayload(model, req, sigma.Options{ReasoningLevel: sigma.ThinkingLevelOff}, compat)
	if !errors.Is(err, sigma.ErrInvalidOptions) {
		t.Fatalf("Off error = %v, want ErrInvalidOptions", err)
	}

	// A model that can turn thinking off is still sent a disable.
	switchable, _ := sigma.DefaultRegistry().Model(sigma.ProviderKimiCoding, "kimi-for-coding")
	payload, err = messagesPayload(switchable, req, sigma.Options{ReasoningLevel: sigma.ThinkingLevelOff}, anthropicMessagesCompat(switchable, DefaultBaseURL, nil))
	if err != nil {
		t.Fatalf("messagesPayload returned error: %v", err)
	}
	if thinking, _ := payload["thinking"].(map[string]any); thinking["type"] != "disabled" {
		t.Fatalf("thinking = %#v, want disabled", payload["thinking"])
	}
}
