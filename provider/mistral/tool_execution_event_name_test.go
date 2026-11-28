// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package mistral

import (
	"context"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

// Only tool executions decode the raw event, and the type that selects them
// can come from the SSE event name alone; such an event must still keep its
// raw fields, as the result is not part of the typed event.
func TestToolExecutionTypedByEventNameKeepsRawFields(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	stream, writer := sigma.NewStream(ctx)
	go func() {
		for range stream.Events() {
		}
	}()
	defer writer.Close()
	final, err := parseConversationStream(ctx, strings.NewReader(`event: tool.execution.done
data: {"id":"tool_exec_1","name":"web_search","result":{"retrieved":1}}

event: conversation.response.done
data: {"type":"conversation.response.done"}

`), writer, sigma.Model{ID: "test"})
	if err != nil {
		t.Fatalf("parseConversationStream returned error: %v", err)
	}
	executions, _ := final.ProviderMetadata["tool_executions"].([]map[string]any)
	if len(executions) != 1 {
		t.Fatalf("tool executions = %#v, want one entry", final.ProviderMetadata["tool_executions"])
	}
	if executions[0]["type"] != "tool.execution.done" {
		t.Fatalf("execution type = %v, want the SSE event name", executions[0]["type"])
	}
	if result, _ := executions[0]["result"].(map[string]any); result["retrieved"] != float64(1) {
		t.Fatalf("execution result = %#v, want the raw result", executions[0]["result"])
	}
}
