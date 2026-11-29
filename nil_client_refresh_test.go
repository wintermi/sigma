// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"context"
	"testing"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/sigmatest"
)

// A nil *Client reads the default registry, so refreshing through one must
// update it too rather than a copy that is then discarded. Not parallel: it
// registers a source on the default registry.
func TestNilClientRefreshUpdatesDefaultRegistry(t *testing.T) {
	const provider sigma.ProviderID = "nil-client-refresh-test"
	const id sigma.ModelID = "refreshed-model"
	source := sigma.TextModelSourceFunc(func(context.Context) ([]sigma.Model, error) {
		return []sigma.Model{{Provider: provider, ID: id, API: sigmatest.TextAPI}}, nil
	})
	if err := sigma.RegisterDefaultTextProvider(provider, sigmatest.NewFauxProvider(), sigma.WithOverride()); err != nil {
		t.Fatal(err)
	}
	if err := sigma.RegisterDefaultTextModelSource(provider, source, sigma.WithOverride()); err != nil {
		t.Fatal(err)
	}

	var client *sigma.Client
	if err := client.RefreshTextModels(context.Background(), provider); err != nil {
		t.Fatal(err)
	}
	if _, ok := sigma.GetModel(provider, id); !ok {
		t.Fatal("model refreshed through a nil client is missing from the default registry")
	}
}
