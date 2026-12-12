// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/wintermi/sigma"
)

// Wrapping a single value into a one-item array must stop when the array's
// items lead back to the same array schema. Before the fix, each wrapped item
// was wrapped again against the same schema until the stack overflowed, which
// crashed the process.
func TestValidateToolCallWithOptionsStopsWrappingThroughRecursiveArrays(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		defs map[string]any
		args string
	}{
		{
			name: "self-referencing tuple prefix",
			defs: map[string]any{"x": map[string]any{"type": "array", "prefixItems": []any{map[string]any{"$ref": "#/$defs/x"}}}},
		},
		{
			name: "recursive tuple after allOf wraps a child",
			defs: map[string]any{"x": map[string]any{
				"allOf":       []any{map[string]any{"items": map[string]any{"type": "array"}}},
				"prefixItems": []any{map[string]any{"$ref": "#/$defs/x"}},
			}},
			args: `{"a":[1]}`,
		},
		{
			name: "recursive tuple after allOf wraps a scalar",
			defs: map[string]any{"x": map[string]any{
				"allOf":       []any{map[string]any{"type": "array"}},
				"prefixItems": []any{map[string]any{"$ref": "#/$defs/x"}},
			}},
		},
		{
			name: "recursive tuple in a later allOf branch",
			defs: map[string]any{"x": map[string]any{
				"allOf": []any{
					map[string]any{"type": "array"},
					map[string]any{"prefixItems": []any{map[string]any{"$ref": "#/$defs/x"}}},
				},
			}},
		},
		{
			name: "recursive tuple beside a reference that wraps a scalar",
			defs: map[string]any{
				"base": map[string]any{"type": "array"},
				"x": map[string]any{
					"$ref":        "#/$defs/base",
					"prefixItems": []any{map[string]any{"$ref": "#/$defs/x"}},
				},
			},
		},
		{
			name: "self-referencing items",
			defs: map[string]any{
				"x": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/$defs/x"}},
			},
		},
		{
			name: "mutually referencing items",
			defs: map[string]any{
				"x": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/$defs/y"}},
				"y": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/$defs/x"}},
			},
		},
		{
			name: "reference alongside the array type",
			defs: map[string]any{
				"x": map[string]any{"$ref": "#/$defs/base", "type": "array", "items": map[string]any{"$ref": "#/$defs/x"}},
				"base": map[string]any{
					"description": "array of arrays",
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tools := []sigma.Tool{{Name: "nest", InputSchema: sigma.Schema{
				"type":       "object",
				"properties": map[string]any{"a": map[string]any{"$ref": "#/$defs/x"}},
				"$defs":      tt.defs,
			}}}
			args := tt.args
			if args == "" {
				args = `{"a":5}`
			}
			call := sigma.ToolCall{Name: "nest", Arguments: args}
			_, err := sigma.ValidateToolCallWithOptions(tools, call, sigma.ToolValidationOptions{CoercePrimitives: true})
			if !errors.Is(err, sigma.ErrToolValidation) {
				t.Fatalf("ValidateToolCallWithOptions error = %v, want a tool validation error", err)
			}
		})
	}
}

func TestRecursiveUnionStopsAtCoercionDepthLimit(t *testing.T) {
	t.Parallel()
	for _, keyword := range []string{"anyOf", "oneOf"} {
		t.Run(keyword, func(t *testing.T) {
			t.Parallel()
			// Both branches wrap the child and recurse on [1] again. Retrying
			// the other branch at each depth would take exponential time.
			branch := func(limit int) sigma.Schema {
				return sigma.Schema{
					"type": "array", "maxItems": limit,
					"allOf":       []any{sigma.Schema{"items": sigma.Schema{"type": "array"}}},
					"prefixItems": []any{sigma.Schema{"$ref": "#/$defs/x"}},
				}
			}
			tools := []sigma.Tool{{Name: "nest", InputSchema: sigma.Schema{
				"type":       "object",
				"properties": sigma.Schema{"a": sigma.Schema{"$ref": "#/$defs/x"}},
				"$defs":      sigma.Schema{"x": sigma.Schema{keyword: []any{branch(1), branch(2)}}},
			}}}
			call := sigma.ToolCall{Name: "nest", Arguments: `{"a":[1]}`}
			_, err := sigma.ValidateToolCallWithOptions(tools, call, sigma.ToolValidationOptions{CoercePrimitives: true})
			var failure *sigma.ToolValidationError
			if !errors.Is(err, sigma.ErrToolValidation) || !errors.As(err, &failure) || failure.Path == "$.a" {
				t.Fatalf("want the nested depth error, got %v", err)
			}
		})
	}
}

func TestCoercionReferenceDepthIsIndependentAcrossSiblings(t *testing.T) {
	t.Parallel()
	tools := []sigma.Tool{{Name: "nest", InputSchema: sigma.Schema{
		"type":       "object",
		"properties": map[string]any{"a": map[string]any{"$ref": "#/$defs/x"}},
		"$defs": map[string]any{"x": map[string]any{
			"type": "array", "items": map[string]any{"$ref": "#/$defs/x"},
		}},
	}}}
	siblings := make([]any, 300)
	for i := range siblings {
		siblings[i] = []any{[]any{}}
	}
	call := sigma.ToolCall{Name: "nest", Arguments: map[string]any{"a": siblings}}
	got, err := sigma.ValidateToolCallWithOptions(tools, call, sigma.ToolValidationOptions{CoercePrimitives: true})
	if err != nil || !reflect.DeepEqual(got["a"], siblings) {
		t.Fatalf("valid nested arrays changed or were rejected: %v", err)
	}
}

// The recursion guard must still allow distinct array schemas to wrap the
// same value, and a recursive schema to wrap different values deeper down.
func TestValidateToolCallWithOptionsWrapsNestedArrays(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		schema sigma.Schema
		args   string
		want   map[string]any
	}{
		{
			name: "array of arrays",
			schema: sigma.Schema{"type": "object", "properties": map[string]any{
				"grid": map[string]any{"type": "array", "items": map[string]any{
					"type": "array", "items": map[string]any{"type": "integer"},
				}},
			}},
			args: `{"grid":"5"}`,
			want: map[string]any{"grid": []any{[]any{json.Number("5")}}},
		},
		{
			name: "composed tuple inside a supplied array",
			schema: sigma.Schema{"type": "object", "properties": map[string]any{
				"grid": map[string]any{"type": "array", "items": map[string]any{
					"allOf":       []any{map[string]any{"type": "array"}},
					"prefixItems": []any{map[string]any{"type": "integer"}},
				}},
			}},
			args: `{"grid":["5",["6"]]}`,
			want: map[string]any{"grid": []any{[]any{json.Number("5")}, []any{json.Number("6")}}},
		},
		{
			name: "repeated wrap guard keeps wrapped slice in union",
			schema: sigma.Schema{
				"type": "object",
				"$defs": map[string]any{
					"x": map[string]any{
						"allOf": []any{
							map[string]any{"type": "array"},
							map[string]any{
								"anyOf": []any{
									map[string]any{"prefixItems": []any{map[string]any{"$ref": "#/$defs/x"}}},
									map[string]any{"items": map[string]any{"type": "integer"}},
								},
							},
						},
					},
				},
				"properties": map[string]any{
					"a": map[string]any{
						"$ref":        "#/$defs/x",
						"prefixItems": []any{map[string]any{"not": map[string]any{"type": "integer"}}},
					},
				},
			},
			args: `{"a":"5"}`,
			want: map[string]any{"a": []any{[]any{json.Number("5")}}},
		},
		{
			name: "recursive tree",
			schema: sigma.Schema{
				"type":       "object",
				"properties": map[string]any{"nodes": map[string]any{"$ref": "#/$defs/nodes"}},
				"$defs": map[string]any{"nodes": map[string]any{"type": "array", "items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"name":     map[string]any{"type": "string"},
						"children": map[string]any{"$ref": "#/$defs/nodes"},
					},
				}}},
			},
			args: `{"nodes":{"name":"root","children":{"name":"leaf"}}}`,
			want: map[string]any{"nodes": []any{map[string]any{
				"name":     "root",
				"children": []any{map[string]any{"name": "leaf"}},
			}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tools := []sigma.Tool{{Name: "nest", InputSchema: tt.schema}}
			call := sigma.ToolCall{Name: "nest", Arguments: tt.args}
			args, err := sigma.ValidateToolCallWithOptions(tools, call, sigma.ToolValidationOptions{CoercePrimitives: true})
			if err != nil {
				t.Fatalf("ValidateToolCallWithOptions returned error: %v", err)
			}
			if !reflect.DeepEqual(args, tt.want) {
				t.Fatalf("args = %#v, want %#v", args, tt.want)
			}
		})
	}
}
