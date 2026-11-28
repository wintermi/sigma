// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Streamed Chat Completions report usage only when asked. Before the fix
// Ant Ling requests never asked, so usage and cost came back as zero.
func TestAntLingRequestsStreamingUsage(t *testing.T) {
	t.Parallel()

	model, ok := sigma.DefaultRegistry().Model(sigma.ProviderAntLing, "Ling-3.1-flash")
	if !ok {
		t.Fatal("ant-ling/Ling-3.1-flash is not in the catalog")
	}
	req := sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}
	payload, err := chatCompletionsPayload(model, req, sigma.Options{}, openAICompletionsCompat(model, ""))
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	options, _ := payload["stream_options"].(map[string]any)
	if options["include_usage"] != true {
		t.Fatalf("stream_options = %#v, want include_usage", payload["stream_options"])
	}
}
