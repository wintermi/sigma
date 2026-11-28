// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package transform

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Most replayed turns need no change, and some providers prepare a request
// twice. Before the change every assistant turn's content was copied on each
// call; unchanged turns are now kept as they are, so preparing a long history
// allocates only the message lists. Not parallel: AllocsPerRun measures
// process-wide allocation.
func TestPrepareReplayKeepsUnchangedTurnsWithoutCopying(t *testing.T) {
	model := sigma.Model{Provider: sigma.ProviderOpenAI, API: sigma.APIOpenAIResponses, ID: "gpt-test"}
	messages := make([]sigma.Message, 0, 400)
	for range 200 {
		messages = append(messages,
			sigma.UserText("question"),
			sigma.Message{
				Role:       sigma.RoleAssistant,
				Provider:   model.Provider,
				API:        model.API,
				Model:      model.ID,
				StopReason: sigma.StopReasonEndTurn,
				Content:    []sigma.ContentBlock{sigma.Thinking("plan", "sig"), sigma.Text("answer")},
			},
		)
	}
	req := sigma.Request{Messages: messages}

	var prepared sigma.Request
	allocs := testing.AllocsPerRun(10, func() {
		prepared = PrepareReplay(model, req)
	})
	if len(prepared.Messages) != len(messages) {
		t.Fatalf("prepared %d messages, want %d", len(prepared.Messages), len(messages))
	}
	if allocs > 10 {
		t.Fatalf("PrepareReplay made %.0f allocations for 200 unchanged turns, want only its message lists", allocs)
	}
}
