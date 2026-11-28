// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package mistral

import (
	"testing"

	"github.com/wintermi/sigma"
)

// A message's text blocks are separate pieces of text. Before the fix they
// were concatenated with nothing between them, so words merged at every block
// boundary, such as an attached file followed by a question.
func TestConversationMessageContentSeparatesTextBlocks(t *testing.T) {
	t.Parallel()

	model := sigma.Model{ID: "mistral-test", Provider: sigma.ProviderMistral, API: sigma.APIMistralConversations}
	content, err := conversationMessageContent(model, []sigma.ContentBlock{sigma.Text("first line"), sigma.Text("second line")})
	if err != nil {
		t.Fatalf("conversationMessageContent returned error: %v", err)
	}
	if got, want := content, "first line\nsecond line"; got != want {
		t.Fatalf("content = %#v, want %q", got, want)
	}
}
