// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"reflect"
	"testing"

	"github.com/wintermi/sigma"
)

// A single value sent for an array inside a union, such as Pydantic's
// Optional[List[str]], must be wrapped like a bare array. Before the fix the
// union skipped the array branch because its pre-check never considered
// wrapping, and the call failed with an anyOf violation.
func TestValidateToolCallWithOptionsWrapsSingleValuesInUnionArrays(t *testing.T) {
	t.Parallel()

	stringArray := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	tests := []struct {
		name  string
		paths map[string]any
		args  string
		want  any
	}{
		{
			name:  "optional array",
			paths: map[string]any{"anyOf": []any{stringArray, map[string]any{"type": "null"}}},
			args:  `{"paths":"a.txt"}`,
			want:  []any{"a.txt"},
		},
		{
			name:  "one of an array or an integer",
			paths: map[string]any{"oneOf": []any{stringArray, map[string]any{"type": "integer"}}},
			args:  `{"paths":"a.txt"}`,
			want:  []any{"a.txt"},
		},
		{
			name:  "null stays null",
			paths: map[string]any{"anyOf": []any{stringArray, map[string]any{"type": "null"}}},
			args:  `{"paths":null}`,
			want:  nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tools := []sigma.Tool{{Name: "read", InputSchema: sigma.Schema{
				"type":       "object",
				"properties": map[string]any{"paths": tt.paths},
			}}}
			args, err := sigma.ValidateToolCallWithOptions(tools, sigma.ToolCall{Name: "read", Arguments: tt.args}, sigma.ToolValidationOptions{CoercePrimitives: true})
			if err != nil {
				t.Fatalf("ValidateToolCallWithOptions returned error: %v", err)
			}
			if got := args["paths"]; !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("paths = %#v, want %#v", got, tt.want)
			}
		})
	}
}
