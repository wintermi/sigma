// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package anthropic

import (
	"net/http"
	"testing"

	"github.com/wintermi/sigma"
)

// Cloudflare AI Gateway forwards session affinity to the upstream so a
// session's cached prompt stays on one route. Before the fix its Anthropic
// route sent no session-affinity header.
func TestCloudflareAIGatewayAnthropicSendsSessionAffinity(t *testing.T) {
	t.Parallel()

	model, ok := sigma.DefaultRegistry().Model(sigma.ProviderCloudflareAIGateway, "claude-sonnet-5")
	if !ok || model.API != sigma.APIAnthropicMessages {
		t.Fatal("cloudflare-ai-gateway/claude-sonnet-5 is not an Anthropic Messages catalog row")
	}
	req, err := http.NewRequest(http.MethodPost, "https://gateway.ai.cloudflare.com/v1/account/gateway/anthropic/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	opts := sigma.Options{SessionID: "session-1", CacheRetention: sigma.CacheRetentionShort}
	NewProvider().addProviderHeaders(req, model.Provider, opts, anthropicMessagesCompat(model, "https://gateway.ai.cloudflare.com/v1/account/gateway/anthropic/v1", nil))
	if len(req.Header) == 0 {
		t.Fatal("no session-affinity header sent")
	}
	for name, values := range req.Header {
		if len(values) != 1 || values[0] != "session-1" {
			t.Fatalf("%s = %v, want the session ID", name, values)
		}
	}
}
