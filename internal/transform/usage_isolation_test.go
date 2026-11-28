// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package transform

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Transform must return messages that share no mutable state with its input.
// Before the fix a message's Usage pointer was shared.
func TestTransformCopiesMessageUsage(t *testing.T) {
	t.Parallel()

	usage := &sigma.Usage{InputTokens: 10, Raw: map[string]any{"cached": 1}}
	req := sigma.Request{Messages: []sigma.Message{
		sigma.UserText("hi"),
		{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.Text("hello")}, Usage: usage},
	}}
	target := sigma.Model{ID: "target", Provider: "custom", API: sigma.APIOpenAICompletions}
	out, err := Transform(Input{TargetModel: target, Request: req})
	if err != nil {
		t.Fatalf("Transform returned error: %v", err)
	}
	copied := out.Messages[1].Usage
	if copied == nil || copied == usage {
		t.Fatalf("usage = %p, want a copy of %p", copied, usage)
	}
	copied.Raw["cached"] = 2
	if usage.Raw["cached"] != 1 {
		t.Fatalf("original usage raw changed: %+v", usage.Raw)
	}
}
