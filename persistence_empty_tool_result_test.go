// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"testing"

	"github.com/wintermi/sigma"
)

// A tool that succeeds with no output is answered with ToolResult(id, ""),
// which every adapter sends. Before the fix MarshalRequest rejected the empty
// text block, so a conversation that ran could not be saved.
func TestMarshalRequestAcceptsAnEmptyToolResult(t *testing.T) {
	t.Parallel()

	req := sigma.Request{Messages: []sigma.Message{
		sigma.UserText("clear the cache"),
		{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.ToolCallBlock("call_1", "clear_cache", map[string]any{})}},
		sigma.ToolResult("call_1", ""),
	}}
	data, err := sigma.MarshalRequest(req)
	if err != nil {
		t.Fatalf("MarshalRequest returned error: %v", err)
	}
	if _, err := sigma.UnmarshalRequest(data); err != nil {
		t.Fatalf("UnmarshalRequest returned error: %v", err)
	}

	// Unsigned empty text elsewhere is still invalid.
	req.Messages = append(req.Messages, sigma.Message{Role: sigma.RoleUser, Content: []sigma.ContentBlock{sigma.Text("")}})
	if _, err := sigma.MarshalRequest(req); err == nil {
		t.Fatal("MarshalRequest accepted an empty user text block")
	}
}
