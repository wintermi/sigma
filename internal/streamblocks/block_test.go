// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package streamblocks

import (
	"reflect"
	"testing"
)

func TestToolCallPartialMetadata(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		mode     ToolPartialMode
		input    string
		delta    string
		wantArgs any
		hasArgs  bool
	}{
		{
			name:  "arguments text mode omits incomplete value",
			mode:  ToolPartialArgumentsText,
			input: `{"city":`,
			delta: `{"city":`,
		},
		{
			name:     "arguments text mode decodes partial string value",
			mode:     ToolPartialArgumentsText,
			input:    `{"city":"Par`,
			delta:    `"Par`,
			wantArgs: map[string]any{"city": "Par"},
			hasArgs:  true,
		},
		{
			name:     "arguments text mode decodes complete object",
			mode:     ToolPartialArgumentsText,
			input:    `{"city":"Paris"}`,
			delta:    `"Paris"}`,
			wantArgs: map[string]any{"city": "Paris"},
			hasArgs:  true,
		},
		{
			name:  "arguments text mode omits scalar fragment",
			mode:  ToolPartialArgumentsText,
			input: `"scalar`,
			delta: `"scalar`,
		},
		{
			name:  "arguments text mode omits trailing comma",
			mode:  ToolPartialArgumentsText,
			input: `{"city":"Mel",`,
			delta: `{"city":"Mel",`,
		},
		{
			name:  "arguments text mode omits mismatched closing bracket",
			mode:  ToolPartialArgumentsText,
			input: `{"city":"Mel"]`,
			delta: `{"city":"Mel"]`,
		},
		{
			name:     "arguments mode uses best-effort decode",
			mode:     ToolPartialArguments,
			input:    `{"city":"Mel`,
			delta:    `"Mel`,
			wantArgs: map[string]any{"city": "Mel"},
			hasArgs:  true,
		},
		{
			name:  "arguments mode omits unsafe fragment",
			mode:  ToolPartialArguments,
			input: `{"city":`,
			delta: `{"city":`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			call := &ToolCall{ContentIndex: 1}
			call.SetID("call_1")
			call.SetName("lookup")
			call.AppendArguments(tt.input)

			partial := call.Partial(tt.delta, tt.mode)
			if partial.ProviderMetadata == nil {
				t.Fatal("partial metadata missing")
			}
			if got := partial.ProviderMetadata["argumentsText"]; got != tt.input {
				t.Fatalf("argumentsText = %v, want %q", got, tt.input)
			}
			got, ok := partial.ProviderMetadata["arguments"]
			if ok != tt.hasArgs {
				t.Fatalf("has arguments = %v (%#v), want %v", ok, got, tt.hasArgs)
			}
			if tt.hasArgs && !reflect.DeepEqual(got, tt.wantArgs) {
				t.Fatalf("arguments = %#v, want %#v", got, tt.wantArgs)
			}
		})
	}
}

func TestToolCallPartialMetadataRepairsStringFragments(t *testing.T) {
	t.Parallel()

	call := &ToolCall{}
	call.AppendArguments("{\"path\":\"A\\H\",\"text\":\"col1\tcol2\"}")

	partial := call.Partial(call.ArgumentsText(), ToolPartialArgumentsText)
	got, ok := partial.ProviderMetadata["arguments"].(map[string]any)
	if !ok {
		t.Fatalf("arguments = %#v, want decoded map", partial.ProviderMetadata["arguments"])
	}
	if got["path"] != `A\H` || got["text"] != "col1\tcol2" {
		t.Fatalf("arguments = %#v, want repaired string values", got)
	}
}

func TestToolCallArgumentsValueFallsBackToRawText(t *testing.T) {
	t.Parallel()

	call := &ToolCall{}
	if got, want := call.ArgumentsValue(), map[string]any{}; !reflect.DeepEqual(got, want) {
		t.Fatalf("empty arguments = %#v, want %#v", got, want)
	}

	call.SetArguments(`{"ok":true}`)
	if got, want := call.ToolCall().Arguments, map[string]any{"ok": true}; !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded arguments = %#v, want %#v", got, want)
	}

	call.SetArguments(`{"ok":`)
	if got, want := call.ArgumentsValue(), `{"ok":`; got != want {
		t.Fatalf("invalid arguments = %#v, want %#v", got, want)
	}
}

// Partial decoding trims Unicode whitespace that JSON itself rejects, so a
// closed value with such whitespace around it still decodes.
func TestToolCallPartialDecodeTrimsUnicodeWhitespace(t *testing.T) {
	t.Parallel()

	for _, text := range []string{"{\"a\":1} ", "\v{\"a\":1}", "{\"a\":1}\f", "\u0085[1]"} {
		var call ToolCall
		call.AppendArguments(text)
		if _, ok := call.DecodePartialArguments(); !ok {
			t.Errorf("DecodePartialArguments(%q) failed, want the trimmed value decoded", text)
		}
	}
}
