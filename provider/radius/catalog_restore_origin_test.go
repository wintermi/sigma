// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package radius_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/provider/radius"
)

// Restored models carry the Radius credential to their cached base URL, so a
// snapshot from another gateway, after the gateway URL changed or from a
// tampered store, must be rejected as a live catalog would be. Before the fix
// it was restored as stored.
func TestRadiusRestoreRejectsCatalogsFromAnotherGateway(t *testing.T) {
	t.Parallel()

	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, radiusCatalog(server.URL))
	}))
	t.Cleanup(server.Close)

	store := &radiusCatalogStore{}
	online := sigma.NewRegistry()
	if err := radius.Register(online, radius.WithGatewayURL(server.URL), radius.WithCatalogAPIKey("catalog-key"), radius.WithCatalogStore(store)); err != nil {
		t.Fatalf("Register(online) returned error: %v", err)
	}
	if err := sigma.NewClient(sigma.WithRegistry(online)).RefreshTextModels(context.Background(), sigma.ProviderRadius); err != nil {
		t.Fatalf("RefreshTextModels returned error: %v", err)
	}

	moved := sigma.NewRegistry()
	if err := radius.Register(moved, radius.WithGatewayURL("https://other-gateway.example"), radius.WithCatalogStore(store)); err != nil {
		t.Fatalf("Register(moved) returned error: %v", err)
	}
	client := sigma.NewClient(sigma.WithRegistry(moved))
	if err := client.RestoreTextModels(context.Background(), sigma.ProviderRadius); err == nil {
		t.Fatal("RestoreTextModels restored a catalog from another gateway")
	}
	if got := len(client.Models()); got != 0 {
		t.Fatalf("models after rejected restore = %d, want 0", got)
	}
}
