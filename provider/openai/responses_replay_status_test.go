// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Replayed items carry the status OpenAI kept for them, so a resent history
// matches. A turn cut off by the output limit is replayed whole, and OpenAI
// kept its items as incomplete; before the fix they were sent as completed,
// recreating the prefix mismatch for exactly those turns.
func TestResponsesReplayStatusFollowsTheTurnsStopReason(t *testing.T) {
	t.Parallel()

	model := sigma.Model{Provider: sigma.ProviderOpenAI, API: sigma.APIOpenAIResponses, ID: "gpt-test"}
	for stop, want := range map[sigma.StopReason]string{
		sigma.StopReasonEndTurn:   "completed",
		sigma.StopReasonToolCalls: "completed",
		sigma.StopReasonMaxTokens: "incomplete",
		sigma.StopReasonError:     "incomplete",
		sigma.StopReasonAborted:   "incomplete",
	} {
		message := sigma.Message{
			Role:       sigma.RoleAssistant,
			Content:    []sigma.ContentBlock{sigma.Text("partial"), sigma.ToolCallBlock("call_1", "read", map[string]any{})},
			Provider:   model.Provider,
			API:        model.API,
			Model:      model.ID,
			StopReason: stop,
		}
		items, err := responsesAssistantItems(model, message, 0, newResponsesIDs([]sigma.Message{message}), nil, nil, responsesStorage{})
		if err != nil {
			t.Fatalf("%s: responsesAssistantItems returned error: %v", stop, err)
		}
		if len(items) != 2 {
			t.Fatalf("%s: items = %d, want a message and a function call", stop, len(items))
		}
		for _, item := range items {
			if got := item["status"]; got != want {
				t.Fatalf("%s: %v item status = %v, want %q", stop, item["type"], got, want)
			}
		}
	}
}
