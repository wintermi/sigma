// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"testing"

	"github.com/wintermi/sigma"
)

// A $ref is a URI fragment, so its JSON Pointer is percent-decoded before it
// is resolved. Before the fix a definition named with a space, referenced as
// #/$defs/My%20Type, was reported as a malformed schema.
func TestValidateToolCallResolvesPercentEncodedReferences(t *testing.T) {
	t.Parallel()

	tools := []sigma.Tool{{Name: "check", InputSchema: sigma.Schema{
		"type":       "object",
		"properties": map[string]any{"value": map[string]any{"$ref": "#/$defs/My%20Type"}},
		"$defs":      map[string]any{"My Type": map[string]any{"type": "integer"}},
	}}}
	if _, err := sigma.ValidateToolCall(tools, sigma.ToolCall{Name: "check", Arguments: `{"value":5}`}); err != nil {
		t.Fatalf("ValidateToolCall returned error: %v", err)
	}
	if _, err := sigma.ValidateToolCall(tools, sigma.ToolCall{Name: "check", Arguments: `{"value":"five"}`}); err == nil {
		t.Fatal("ValidateToolCall accepted a string for the referenced integer schema")
	}
}

// A literal % that is not a percent-encoding is resolved as written, as it was
// before references were percent-decoded.
func TestValidateToolCallResolvesReferencesWithLiteralPercent(t *testing.T) {
	t.Parallel()

	tools := []sigma.Tool{{Name: "check", InputSchema: sigma.Schema{
		"type":       "object",
		"properties": map[string]any{"value": map[string]any{"$ref": "#/$defs/100%"}},
		"$defs":      map[string]any{"100%": map[string]any{"type": "integer"}},
	}}}
	if _, err := sigma.ValidateToolCall(tools, sigma.ToolCall{Name: "check", Arguments: `{"value":5}`}); err != nil {
		t.Fatalf("ValidateToolCall returned error: %v", err)
	}
}

// A definition whose key literally contains a percent-encoding, referenced
// without encoding the percent sign, is resolved as written when the decoded
// pointer names nothing, as it was before references were percent-decoded.
func TestValidateToolCallResolvesReferencesToLiteralPercentKeys(t *testing.T) {
	t.Parallel()

	tools := []sigma.Tool{{Name: "check", InputSchema: sigma.Schema{
		"type":       "object",
		"properties": map[string]any{"value": map[string]any{"$ref": "#/$defs/rate%20x"}},
		"$defs":      map[string]any{"rate%20x": map[string]any{"type": "integer"}},
	}}}
	if _, err := sigma.ValidateToolCall(tools, sigma.ToolCall{Name: "check", Arguments: `{"value":5}`}); err != nil {
		t.Fatalf("ValidateToolCall returned error: %v", err)
	}
	if _, err := sigma.ValidateToolCall(tools, sigma.ToolCall{Name: "check", Arguments: `{"value":"five"}`}); err == nil {
		t.Fatal("ValidateToolCall accepted a string for the referenced integer schema")
	}
}
