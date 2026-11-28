// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"context"
	"testing"

	"github.com/wintermi/sigma"
)

// Resolving a stored credential, or embedding through a nil *Client, reads
// the default registry. Before the fix each call copied the whole model
// catalog to do so, costing thousands of allocations per request. Not
// parallel: AllocsPerRun measures process-wide allocation.
func TestDefaultRegistryReadsDoNotCopyTheCatalog(t *testing.T) {
	store := sigma.NewInMemoryCredentialStore()
	if _, _, err := store.ModifyCredential(context.Background(), sigma.ProviderOpenAI, func(sigma.StoredCredential, bool) (sigma.StoredCredential, bool, error) {
		return sigma.StoredCredential{Type: sigma.CredentialTypeAPIKey, Value: "sk-test"}, true, nil
	}); err != nil {
		t.Fatal(err)
	}
	resolver := sigma.StoredCredentialAuthResolver{Store: store}
	model := sigma.Model{Provider: sigma.ProviderOpenAI, ID: "gpt-test"}
	resolve := testing.AllocsPerRun(20, func() {
		if _, err := resolver.Resolve(context.Background(), model, sigma.Options{}); err != nil {
			t.Fatal(err)
		}
	})

	var client *sigma.Client
	embedding := sigma.EmbeddingModel{Provider: "unregistered-provider", ID: "m"}
	embed := testing.AllocsPerRun(20, func() {
		_, _ = client.Embed(context.Background(), embedding, sigma.EmbeddingRequest{Inputs: []string{"a"}})
	})
	for name, allocs := range map[string]float64{"stored credential resolve": resolve, "nil-client embed": embed} {
		if allocs > 500 {
			t.Errorf("%s made %.0f allocations, want no catalog copy", name, allocs)
		}
	}
}
