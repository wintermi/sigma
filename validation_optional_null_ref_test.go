// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"testing"

	"github.com/wintermi/sigma"
)

// A null sent for an optional property that rejects null is treated as
// omitted. Before the fix any $ref nested anywhere in the property schema,
// such as in its items, disabled this, so the call failed with a type error
// that the same schema without the $ref did not produce.
func TestValidateToolCallDropsOptionalNullsAroundNestedReferences(t *testing.T) {
	t.Parallel()

	tools := []sigma.Tool{{Name: "search", InputSchema: sigma.Schema{
		"type": "object",
		"properties": map[string]any{
			"query":   map[string]any{"type": "string"},
			"filters": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/$defs/filter"}},
		},
		"required": []any{"query"},
		"$defs":    map[string]any{"filter": map[string]any{"type": "string"}},
	}}}
	args, err := sigma.ValidateToolCall(tools, sigma.ToolCall{Name: "search", Arguments: `{"query":"go","filters":null}`})
	if err != nil {
		t.Fatalf("ValidateToolCall returned error: %v", err)
	}
	if _, ok := args["filters"]; ok {
		t.Fatalf("args = %#v, want the null optional property dropped", args)
	}
}

// A null an optional property accepts through a reference is kept.
func TestValidateToolCallKeepsNullsAcceptedThroughReferences(t *testing.T) {
	t.Parallel()

	tools := []sigma.Tool{{Name: "search", InputSchema: sigma.Schema{
		"type": "object",
		"properties": map[string]any{
			"cursor": map[string]any{"anyOf": []any{map[string]any{"$ref": "#/$defs/cursor"}, map[string]any{"type": "null"}}},
		},
		"$defs": map[string]any{"cursor": map[string]any{"type": "string"}},
	}}}
	args, err := sigma.ValidateToolCall(tools, sigma.ToolCall{Name: "search", Arguments: `{"cursor":null}`})
	if err != nil {
		t.Fatalf("ValidateToolCall returned error: %v", err)
	}
	if value, ok := args["cursor"]; !ok || value != nil {
		t.Fatalf("args = %#v, want cursor kept as null", args)
	}
}
