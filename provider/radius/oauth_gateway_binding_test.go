// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package radius

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wintermi/sigma"
)

func TestRadiusOAuthBindsCredentialsToIssuingGateway(t *testing.T) {
	t.Parallel()

	var otherHits atomic.Int32
	otherGateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		otherHits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(otherGateway.Close)

	var issuer *httptest.Server
	issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix/v1/oauth/device":
			_, _ = io.WriteString(w, `{"device_code":"dev","user_code":"ABCD","verification_uri":"https://radius.example/pair","expires_in":600,"interval":0.001}`)
		case "/prefix/v1/oauth/token":
			_, _ = io.WriteString(w, `{"access_token":"tok-1","refresh_token":"ref-1","expires_in":3600}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(issuer.Close)

	creds, err := LoginRadiusDeviceCode(context.Background(), RadiusDeviceCodeLoginOptions{
		Client: radiusOAuthTestClientConfig(issuer.URL + "/prefix"),
	})
	if err != nil {
		t.Fatalf("LoginRadiusDeviceCode failed: %v", err)
	}
	if creds.Gateway != issuer.URL {
		t.Fatalf("Gateway = %q, want %q", creds.Gateway, issuer.URL)
	}

	// TokenProvider configured for another gateway refuses to return or refresh.
	tokenProvider := NewRadiusOAuthTokenProvider(creds, RadiusOAuthTokenProviderOptions{
		Client: radiusOAuthTestClientConfig(otherGateway.URL),
		Now:    func() time.Time { return time.Now().Add(2 * time.Hour) },
	})
	if _, err := tokenProvider.Token(context.Background(), sigma.Model{Provider: sigma.ProviderRadius, ID: "m"}, sigma.Options{}); !errors.Is(err, sigma.ErrCredentialUnavailable) {
		t.Fatalf("Token across gateway = %v, want ErrCredentialUnavailable", err)
	}
	if otherHits.Load() != 0 {
		t.Fatalf("other gateway received %d requests, want 0", otherHits.Load())
	}

	// Stored credential auth rejects both active use and refresh on another gateway.
	store := sigma.NewInMemoryCredentialStore()
	if _, _, err := store.ModifyCredential(context.Background(), sigma.ProviderRadius, func(sigma.StoredCredential, bool) (sigma.StoredCredential, bool, error) {
		return sigma.StoredCredential{
			Type:         sigma.CredentialTypeOAuthToken,
			Value:        creds.AccessToken,
			RefreshToken: creds.RefreshToken,
			Expiry:       time.Now().Add(time.Hour),
			Metadata:     map[string]any{radiusOAuthMetadataGateway: creds.Gateway},
		}, true, nil
	}); err != nil {
		t.Fatal(err)
	}
	registry := sigma.NewRegistry()
	if err := RegisterAuth(registry, RadiusOAuthTokenProviderOptions{Client: radiusOAuthTestClientConfig(otherGateway.URL)}); err != nil {
		t.Fatal(err)
	}
	resolver := sigma.StoredCredentialAuthResolver{Store: store, Registry: registry}
	model := sigma.Model{Provider: sigma.ProviderRadius, ID: "m", API: sigma.APIRadiusMessages}
	if _, err := resolver.Resolve(context.Background(), model, sigma.Options{}); !errors.Is(err, sigma.ErrCredentialUnavailable) {
		t.Fatalf("Resolve across gateway = %v, want ErrCredentialUnavailable", err)
	}
	// Expired credential must also fail before attempting refresh on otherGateway.
	resolver.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if _, err := resolver.Resolve(context.Background(), model, sigma.Options{}); !errors.Is(err, sigma.ErrCredentialUnavailable) {
		t.Fatalf("Resolve refresh across gateway = %v, want ErrCredentialUnavailable", err)
	}
	if otherHits.Load() != 0 {
		t.Fatalf("other gateway received %d requests, want 0", otherHits.Load())
	}
}

func TestRadiusLegacyCredentialWithoutGatewayGainsOriginOnRefresh(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/oauth/token" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"access_token":"refreshed-tok","refresh_token":"refreshed-ref","expires_in":3600}`)
	}))
	t.Cleanup(server.Close)

	store := sigma.NewInMemoryCredentialStore()
	if _, _, err := store.ModifyCredential(context.Background(), sigma.ProviderRadius, func(sigma.StoredCredential, bool) (sigma.StoredCredential, bool, error) {
		return sigma.StoredCredential{
			Type:         sigma.CredentialTypeOAuthToken,
			Value:        "legacy-tok",
			RefreshToken: "legacy-ref",
			Expiry:       time.Now().Add(-time.Minute),
		}, true, nil
	}); err != nil {
		t.Fatal(err)
	}
	registry := sigma.NewRegistry()
	if err := RegisterAuth(registry, RadiusOAuthTokenProviderOptions{Client: radiusOAuthTestClientConfig(server.URL)}); err != nil {
		t.Fatal(err)
	}
	resolver := sigma.StoredCredentialAuthResolver{Store: store, Registry: registry}
	got, err := resolver.Resolve(context.Background(), sigma.Model{Provider: sigma.ProviderRadius, ID: "m"}, sigma.Options{})
	if err != nil {
		t.Fatalf("Resolve legacy credential failed: %v", err)
	}
	if got.Value != "refreshed-tok" {
		t.Fatalf("token = %q, want refreshed-tok", got.Value)
	}
	stored, ok, err := store.ReadCredential(context.Background(), sigma.ProviderRadius)
	if err != nil || !ok {
		t.Fatalf("ReadCredential = %v, %v", ok, err)
	}
	if gotGateway := storedRadiusGateway(stored); gotGateway != server.URL {
		t.Fatalf("stored gateway = %q, want %q", gotGateway, server.URL)
	}
}

func TestRadiusProviderAndCatalogRejectForeignGatewayCredential(t *testing.T) {
	t.Parallel()

	var hits atomic.Int32
	otherGateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(otherGateway.Close)

	foreignResolver := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{
			Type:     sigma.CredentialTypeOAuthToken,
			Value:    "foreign-token",
			Metadata: map[string]any{radiusOAuthMetadataGateway: "https://issuer.example"},
		}, nil
	})

	source := NewModelSource(WithGatewayURL(otherGateway.URL), WithCatalogAuthResolver(foreignResolver))
	if _, err := source.TextModels(context.Background()); !errors.Is(err, sigma.ErrCredentialUnavailable) {
		t.Fatalf("TextModels with foreign gateway credential = %v, want ErrCredentialUnavailable", err)
	}

	registry := sigma.NewRegistry()
	if err := Register(registry, WithGatewayURL(otherGateway.URL)); err != nil {
		t.Fatal(err)
	}
	model := sigma.Model{
		Provider: sigma.ProviderRadius,
		ID:       "test-model",
		API:      sigma.APIRadiusMessages,
	}
	if err := registry.RegisterModel(model); err != nil {
		t.Fatal(err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry), sigma.WithAuthResolver(foreignResolver))
	if _, err := client.Complete(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}); !errors.Is(err, sigma.ErrCredentialUnavailable) {
		t.Fatalf("Complete with foreign gateway credential = %v, want ErrCredentialUnavailable", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("other gateway received %d requests, want 0", hits.Load())
	}
}
