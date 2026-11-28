// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"testing"

	"github.com/wintermi/sigma"
)

// TransformRequestForModel must not share mutable state with the caller's
// request. Before the fix a message's Usage, including its Raw map, was
// shared, so editing the result's usage changed the original message.
func TestTransformRequestForModelCopiesMessageUsage(t *testing.T) {
	t.Parallel()

	usage := &sigma.Usage{InputTokens: 10, Raw: map[string]any{"details": map[string]any{"cached": 1}}}
	req := sigma.Request{Messages: []sigma.Message{
		sigma.UserText("hi"),
		{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.Text("hello")}, Usage: usage},
	}}
	target := sigma.Model{ID: "target", Provider: "custom", API: sigma.APIOpenAICompletions}
	result, err := sigma.TransformRequestForModel(target, req)
	if err != nil {
		t.Fatalf("TransformRequestForModel returned error: %v", err)
	}
	copied := result.Request.Messages[1].Usage
	if copied == nil || copied == usage {
		t.Fatalf("usage = %p, want a copy of %p", copied, usage)
	}
	copied.InputTokens = 99
	copied.Raw["details"].(map[string]any)["cached"] = 2
	if usage.InputTokens != 10 || usage.Raw["details"].(map[string]any)["cached"] != 1 {
		t.Fatalf("original usage changed: %+v", usage)
	}
}
