// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package radius

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/wintermi/sigma"
)

// The gateway takes reasoning as a thinking level (minimal to max) and maps it
// with its own catalog, and expects no level when thinking is off.
func TestRequestPayloadSendsThinkingLevel(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID: "radius-model", Provider: sigma.ProviderRadius, SupportsThinking: true,
		ThinkingLevelMap: map[sigma.ThinkingLevel]string{sigma.ThinkingLevelLow: "minimal", sigma.ThinkingLevelHigh: "thorough"},
	}
	req := sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}
	for level, want := range map[sigma.ThinkingLevel]any{
		"":                        nil,
		sigma.ThinkingLevelOff:    nil,
		sigma.ThinkingLevelLow:    "low",
		sigma.ThinkingLevelHigh:   "high",
		sigma.ThinkingLevelMedium: "medium",
	} {
		payload, err := requestPayload(model, req, sigma.Options{ReasoningLevel: level})
		if err != nil {
			t.Fatalf("level %q: requestPayload returned error: %v", level, err)
		}
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		var decoded struct {
			Options map[string]any `json:"options"`
		}
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatal(err)
		}
		if got := decoded.Options["reasoning"]; got != want {
			t.Fatalf("level %q: reasoning = %#v, want %#v", level, got, want)
		}
	}

	model.ThinkingLevelMap = map[sigma.ThinkingLevel]string{sigma.ThinkingLevelXHigh: ""}
	model.UnsupportedThinkingLevels = []sigma.ThinkingLevel{sigma.ThinkingLevelXHigh}
	var sigmaErr *sigma.Error
	if _, err := requestPayload(model, req, sigma.Options{ReasoningLevel: sigma.ThinkingLevelXHigh}); !errors.As(err, &sigmaErr) || sigmaErr.Code != sigma.ErrorUnsupported {
		t.Fatalf("unsupported level error = %v, want unsupported", err)
	}
}
