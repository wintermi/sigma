// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
)

// JSON Schema allows true and false wherever a subschema goes: every value
// matches true and none matches false. Before the fix they were rejected as
// "schema is malformed", and because properties are parsed eagerly, a
// boolean property schema failed every call to the tool.
func TestValidateToolCallAcceptsBooleanSubschemas(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		schema  sigma.Schema
		args    string
		wantErr bool
	}{
		{
			name:   "true property absent from the call",
			schema: sigma.Schema{"type": "object", "properties": map[string]any{"x": true, "y": map[string]any{"type": "integer"}}},
			args:   `{"y":1}`,
		},
		{
			name:   "true property accepts any value",
			schema: sigma.Schema{"type": "object", "properties": map[string]any{"x": true}},
			args:   `{"x":{"nested":[1,"two"]}}`,
		},
		{
			name:    "false property rejects any value",
			schema:  sigma.Schema{"type": "object", "properties": map[string]any{"x": false}},
			args:    `{"x":1}`,
			wantErr: true,
		},
		{
			name:   "true items",
			schema: sigma.Schema{"type": "object", "properties": map[string]any{"list": map[string]any{"type": "array", "items": true}}},
			args:   `{"list":[1,"two",null]}`,
		},
		{
			name:    "false items",
			schema:  sigma.Schema{"type": "object", "properties": map[string]any{"list": map[string]any{"type": "array", "items": false}}},
			args:    `{"list":[1]}`,
			wantErr: true,
		},
		{
			name:   "true tuple item",
			schema: sigma.Schema{"type": "object", "properties": map[string]any{"pair": map[string]any{"type": "array", "prefixItems": []any{true, map[string]any{"type": "integer"}}}}},
			args:   `{"pair":["any",2]}`,
		},
		{
			name:   "true union branch",
			schema: sigma.Schema{"type": "object", "properties": map[string]any{"x": map[string]any{"anyOf": []any{map[string]any{"type": "integer"}, true}}}},
			args:   `{"x":"text"}`,
		},
		{
			name: "reference to true",
			schema: sigma.Schema{
				"type": "object", "properties": map[string]any{"x": map[string]any{"$ref": "#/$defs/Any"}},
				"$defs": map[string]any{"Any": true},
			},
			args: `{"x":[1,"two"]}`,
		},
		{
			name: "reference to false",
			schema: sigma.Schema{
				"type": "object", "properties": map[string]any{"x": map[string]any{"$ref": "#/$defs/None"}},
				"$defs": map[string]any{"None": false},
			},
			args:    `{"x":1}`,
			wantErr: true,
		},
		{
			name:    "false then branch",
			schema:  sigma.Schema{"type": "object", "properties": map[string]any{"x": map[string]any{"if": true, "then": false}}},
			args:    `{"x":1}`,
			wantErr: true,
		},
		{
			name:    "false pattern property",
			schema:  sigma.Schema{"type": "object", "patternProperties": map[string]any{"^x": false}},
			args:    `{"xy":1}`,
			wantErr: true,
		},
		{
			name:    "not true",
			schema:  sigma.Schema{"type": "object", "properties": map[string]any{"x": map[string]any{"not": true}}},
			args:    `{"x":1}`,
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tools := []sigma.Tool{{Name: "check", InputSchema: tt.schema}}
			_, err := sigma.ValidateToolCall(tools, sigma.ToolCall{Name: "check", Arguments: tt.args})
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("ValidateToolCall returned error: %v", err)
				}
				return
			}
			if !errors.Is(err, sigma.ErrToolValidation) {
				t.Fatalf("ValidateToolCall error = %v, want a tool validation error", err)
			}
			if strings.Contains(err.Error(), "schema is malformed") {
				t.Fatalf("boolean subschema reported as malformed: %v", err)
			}
		})
	}
}
