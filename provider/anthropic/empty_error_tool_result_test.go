// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package anthropic

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Anthropic rejects is_error tool results without content. The turn stays in
// history, so without placeholder content every later request fails too.
func TestErrorToolResultWithoutContentGetsPlaceholder(t *testing.T) {
	t.Parallel()

	model := sigma.Model{ID: "claude-test", Provider: sigma.ProviderAnthropic, API: sigma.APIAnthropicMessages}
	tests := []struct {
		name    string
		content []sigma.ContentBlock
		isError bool
		want    any
	}{
		{name: "error without content", isError: true, want: emptyErrorToolResultText},
		{name: "error with empty text", content: []sigma.ContentBlock{sigma.Text("")}, isError: true, want: emptyErrorToolResultText},
		{name: "error with blank texts", content: []sigma.ContentBlock{sigma.Text(" "), sigma.Text("\n")}, isError: true, want: emptyErrorToolResultText},
		{name: "error with text", content: []sigma.ContentBlock{sigma.Text("boom")}, isError: true, want: "boom"},
		{name: "success with empty text", content: []sigma.ContentBlock{sigma.Text("")}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			message := sigma.Message{Role: sigma.RoleTool, ToolCallID: "call_1", IsError: tt.isError, Content: tt.content}
			block, err := anthropicToolResultBlock(model, message)
			if err != nil {
				t.Fatalf("anthropicToolResultBlock returned error: %v", err)
			}
			if got := block["content"]; got != tt.want {
				t.Fatalf("content = %#v, want %#v", got, tt.want)
			}
		})
	}
}
