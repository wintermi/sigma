// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"errors"
	"testing"

	"github.com/wintermi/sigma"
)

// A union branch whose $ref names nothing rejects the value; the other
// branches still decide the call. Before the fix one dangling definition in a
// union, as some MCP servers publish, failed every call through it as a
// malformed schema.
func TestValidateToolCallUnionBranchWithUnresolvedReference(t *testing.T) {
	t.Parallel()

	union := func(keyword string, other string) sigma.Schema {
		return sigma.Schema{
			"type": "object",
			"properties": map[string]any{
				"value": map[string]any{keyword: []any{map[string]any{"$ref": "#/$defs/missing"}, map[string]any{"type": other}}},
			},
			"required": []any{"value"},
		}
	}
	for _, tt := range []struct {
		name      string
		schema    sigma.Schema
		arguments string
		options   sigma.ToolValidationOptions
		want      any
		wantError bool
	}{
		{name: "anyOf other branch matches", schema: union("anyOf", "string"), arguments: `{"value":"x"}`, want: "x"},
		{name: "oneOf other branch matches", schema: union("oneOf", "string"), arguments: `{"value":"x"}`, want: "x"},
		{name: "anyOf no branch matches", schema: union("anyOf", "string"), arguments: `{"value":5}`, wantError: true},
		{name: "oneOf no branch matches", schema: union("oneOf", "string"), arguments: `{"value":5}`, wantError: true},
		{name: "anyOf coerced into other branch", schema: union("anyOf", "integer"), arguments: `{"value":"5"}`, options: sigma.ToolValidationOptions{CoercePrimitives: true}, want: int64(5)},
		{name: "oneOf coerced into other branch", schema: union("oneOf", "integer"), arguments: `{"value":"5"}`, options: sigma.ToolValidationOptions{CoercePrimitives: true}, want: int64(5)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			args, err := sigma.ValidateToolCallWithOptions([]sigma.Tool{{Name: "check", InputSchema: tt.schema}}, sigma.ToolCall{Name: "check", Arguments: tt.arguments}, tt.options)
			if tt.wantError {
				var validationErr *sigma.ToolValidationError
				if !errors.As(err, &validationErr) {
					t.Fatalf("error = %v, want a tool validation error", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateToolCall returned error: %v", err)
			}
			got := args["value"]
			if number, ok := got.(interface{ Int64() (int64, error) }); ok {
				got, _ = number.Int64()
			}
			if got != tt.want {
				t.Fatalf("value = %#v (%T), want %#v", args["value"], args["value"], tt.want)
			}
		})
	}
}
