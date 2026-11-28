// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"net/http"
	"testing"

	"github.com/wintermi/sigma"
)

// Baseten's prompt cache needs requests of one session to reach the same
// replica. Before the fix Baseten requests never carried session-affinity
// headers, so a cached session's prompt cache mostly missed.
func TestBasetenSendsSessionAffinityHeaders(t *testing.T) {
	t.Parallel()

	model, ok := sigma.DefaultRegistry().Model(sigma.ProviderBaseten, "zai-org/GLM-5.2")
	if !ok {
		t.Fatal("baseten/zai-org/GLM-5.2 is not in the catalog")
	}
	req, err := http.NewRequest(http.MethodPost, "https://inference.baseten.co/v1/chat/completions", nil)
	if err != nil {
		t.Fatal(err)
	}
	opts := sigma.Options{SessionID: "session-1", CacheRetention: sigma.CacheRetentionShort}
	NewProvider().addProviderHeaders(req, model.Provider, opts, openAICompletionsCompat(model, ""))

	for _, header := range []string{"session_id", "x-client-request-id", "x-session-affinity"} {
		if got := req.Header.Get(header); got != "session-1" {
			t.Fatalf("%s = %q, want the session ID", header, got)
		}
	}
}
