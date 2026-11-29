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

// Schema generators commonly reach properties through references: zod with a
// name emits a root $ref, and Pydantic refers to nested models. Before the fix
// a null for an optional property behind a $ref was not treated as omitted,
// so the call failed where the same schema written inline passed.
func TestValidateToolCallDropsOptionalNullsBehindReferences(t *testing.T) {
	t.Parallel()

	args := map[string]any{"type": "object", "properties": map[string]any{
		"q":     map[string]any{"type": "string"},
		"limit": map[string]any{"type": "integer"},
	}, "required": []any{"q"}}
	for _, tt := range []struct {
		name      string
		schema    sigma.Schema
		arguments string
		dropped   func(map[string]any) bool
	}{
		{
			name:      "root reference",
			schema:    sigma.Schema{"$ref": "#/$defs/Args", "$defs": map[string]any{"Args": args}},
			arguments: `{"q":"x","limit":null}`,
			dropped:   func(got map[string]any) bool { _, ok := got["limit"]; return !ok },
		},
		{
			name: "nested model reference",
			schema: sigma.Schema{
				"type":       "object",
				"properties": map[string]any{"args": map[string]any{"$ref": "#/$defs/Args"}},
				"required":   []any{"args"},
				"$defs":      map[string]any{"Args": args},
			},
			arguments: `{"args":{"q":"x","limit":null}}`,
			dropped: func(got map[string]any) bool {
				_, ok := got["args"].(map[string]any)["limit"]
				return !ok
			},
		},
		{
			name: "optional model reference",
			schema: sigma.Schema{
				"type":       "object",
				"properties": map[string]any{"q": map[string]any{"type": "string"}, "address": map[string]any{"$ref": "#/$defs/Address"}},
				"required":   []any{"q"},
				"$defs":      map[string]any{"Address": map[string]any{"type": "object"}},
			},
			arguments: `{"q":"x","address":null}`,
			dropped:   func(got map[string]any) bool { _, ok := got["address"]; return !ok },
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := sigma.ValidateToolCall([]sigma.Tool{{Name: "search", InputSchema: tt.schema}}, sigma.ToolCall{Name: "search", Arguments: tt.arguments})
			if err != nil {
				t.Fatalf("ValidateToolCall returned error: %v", err)
			}
			if !tt.dropped(got) {
				t.Fatalf("args = %#v, want the null optional property dropped", got)
			}
		})
	}
}

// A reference cycle that consumes no arguments must not loop forever.
func TestValidateToolCallOptionalNullsWithCyclicReference(t *testing.T) {
	t.Parallel()

	schema := sigma.Schema{"$ref": "#/$defs/a", "$defs": map[string]any{"a": map[string]any{"$ref": "#/$defs/a"}}}
	if _, err := sigma.ValidateToolCall([]sigma.Tool{{Name: "loop", InputSchema: schema}}, sigma.ToolCall{Name: "loop", Arguments: `{"x":null}`}); err == nil {
		t.Fatal("ValidateToolCall accepted a cyclic schema")
	}
}
