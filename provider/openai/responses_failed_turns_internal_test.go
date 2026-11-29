// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"reflect"
	"testing"

	"github.com/wintermi/sigma"
)

// A failed turn's tool calls are dropped with their results, but only the
// results that follow that turn answer them. Before the fix a later turn that
// reused a call ID, as Kimi's per-turn IDs do, lost its real result and was
// answered with a synthetic error.
func TestResponsesReplayKeepsResultForToolCallIDReusedAfterFailedTurn(t *testing.T) {
	t.Parallel()

	for _, api := range []sigma.API{sigma.APIOpenAIResponses, sigma.APIOpenAICodexResponses} {
		t.Run(string(api), func(t *testing.T) {
			t.Parallel()

			model := sigma.Model{ID: "gpt-test", Provider: "failed-turns-test", API: api}
			req := sigma.Request{Messages: []sigma.Message{
				sigma.UserText("read the file"),
				{Role: sigma.RoleAssistant, StopReason: sigma.StopReasonAborted, Content: []sigma.ContentBlock{sigma.ToolCallBlock("functions.read:0", "read", map[string]any{})}},
				sigma.ToolResult("functions.read:0", "stale"),
				sigma.UserText("continue"),
				{Role: sigma.RoleAssistant, StopReason: sigma.StopReasonToolCalls, Content: []sigma.ContentBlock{sigma.ToolCallBlock("functions.read:0", "read", map[string]any{})}},
				sigma.ToolResult("functions.read:0", "real result"),
			}}
			payload, err := responsesPayload(model, req, sigma.Options{})
			if err != nil {
				t.Fatal(err)
			}
			var outputs []any
			for _, item := range payload["input"].([]map[string]any) {
				if item["type"] == "function_call_output" {
					outputs = append(outputs, item["output"])
				}
			}
			if !reflect.DeepEqual(outputs, []any{"real result"}) {
				t.Fatalf("function call outputs = %#v, want only the later call's result", outputs)
			}
		})
	}
}
