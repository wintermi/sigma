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

// When no branch matches, the value is wrong, not the schema: the call reports
// a union violation the model can correct, and an optional null is dropped as
// omitted, as it is for the same union without the dangling branch.
func TestValidateToolCallUnionWithUnresolvedReferenceRejectsValue(t *testing.T) {
	t.Parallel()

	for _, keyword := range []string{"anyOf", "oneOf"} {
		t.Run(keyword, func(t *testing.T) {
			t.Parallel()

			tools := []sigma.Tool{{Name: "check", InputSchema: sigma.Schema{
				"type": "object",
				"properties": map[string]any{
					"q": map[string]any{"type": "string"},
					"v": map[string]any{keyword: []any{map[string]any{"$ref": "#/$defs/missing"}, map[string]any{"type": "string"}}},
				},
				"required": []any{"q"},
			}}}
			args, err := sigma.ValidateToolCall(tools, sigma.ToolCall{Name: "check", Arguments: `{"q":"x","v":null}`})
			if err != nil {
				t.Fatalf("optional null: ValidateToolCall returned error: %v", err)
			}
			if _, ok := args["v"]; ok {
				t.Fatalf("args = %#v, want the null optional property dropped", args)
			}

			_, err = sigma.ValidateToolCall(tools, sigma.ToolCall{Name: "check", Arguments: `{"q":"x","v":5}`})
			var validationErr *sigma.ToolValidationError
			if !errors.As(err, &validationErr) || validationErr.Reason != keyword+" violation" {
				t.Fatalf("wrong value: error = %v, want an %s violation", err, keyword)
			}
		})
	}
}

// A reference that names no schema, through a missing key, an array index
// that is not there, or a value that is not a schema, is unresolved: in a
// union it only rejects the value. A reference that is itself malformed is a
// schema fault, even in a union another branch matches.
func TestValidateToolCallUnionBranchReferenceKinds(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		ref   string
		fault bool
	}{
		{ref: "#/$defs/missing"},
		{ref: "#/$defs/list/5"},
		{ref: "#/$defs/list/first"},
		{ref: "#/$defs/name"},
		{ref: "#/$defs/list/01", fault: true},
		{ref: "#/$defs/bad~2escape", fault: true},
		{ref: "https://example.com/schema.json", fault: true},
	} {
		t.Run(tt.ref, func(t *testing.T) {
			t.Parallel()

			schema := sigma.Schema{
				"type":  "object",
				"$defs": map[string]any{"list": []any{map[string]any{"type": "integer"}}, "name": "not a schema"},
				"properties": map[string]any{
					"value": map[string]any{"anyOf": []any{map[string]any{"$ref": tt.ref}, map[string]any{"type": "string"}}},
				},
			}
			_, err := sigma.ValidateToolCall([]sigma.Tool{{Name: "check", InputSchema: schema}}, sigma.ToolCall{Name: "check", Arguments: `{"value":"x"}`})
			if !tt.fault {
				if err != nil {
					t.Fatalf("ValidateToolCall returned error: %v", err)
				}
				return
			}
			var validationErr *sigma.ToolValidationError
			if !errors.As(err, &validationErr) || validationErr.Reason != "schema is malformed" {
				t.Fatalf("error = %v, want a malformed schema error", err)
			}
		})
	}
}

// A reference that names no schema rejects the value at every composition
// keyword, not only in unions. Before the fix one in if or not failed the
// whole call as a malformed schema.
func TestValidateToolCallUnresolvedReferenceInConditionalAndNot(t *testing.T) {
	t.Parallel()

	missing := map[string]any{"$ref": "#/$defs/missing"}
	for name, value := range map[string]map[string]any{
		"if selects else": {"if": missing, "then": map[string]any{"type": "integer"}, "else": map[string]any{"type": "string"}},
		"not passes":      {"not": missing},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			schema := sigma.Schema{"type": "object", "properties": map[string]any{"value": value}}
			if _, err := sigma.ValidateToolCall([]sigma.Tool{{Name: "check", InputSchema: schema}}, sigma.ToolCall{Name: "check", Arguments: `{"value":"x"}`}); err != nil {
				t.Fatalf("ValidateToolCall returned error: %v", err)
			}
		})
	}
}
