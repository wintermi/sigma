// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/wintermi/sigma"
)

// A stored OAuth credential owns its provider: when it cannot produce a token,
// the chain must report that failure instead of silently dispatching with an
// environment API key. Environment keys apply only when nothing is stored.
func TestChainAuthResolverDoesNotFallBackFromFailedStoredOAuth(t *testing.T) {
	t.Parallel()

	const provider sigma.ProviderID = "stored-oauth-fallback"
	minimum := 3 * time.Hour
	tests := []struct {
		name      string
		stored    bool
		refresh   func(context.Context, sigma.StoredCredential) (sigma.StoredCredential, error)
		opts      sigma.Options
		wantError bool
	}{
		{
			name:   "refresh misses the requested minimum validity",
			stored: true,
			refresh: func(_ context.Context, stored sigma.StoredCredential) (sigma.StoredCredential, error) {
				stored.Value, stored.Expiry = "new", time.Now().Add(30*time.Minute)
				return stored, nil
			},
			opts:      sigma.Options{OAuthMinimumValidity: &minimum},
			wantError: true,
		},
		{
			name:   "refresh reports the credential unavailable",
			stored: true,
			refresh: func(context.Context, sigma.StoredCredential) (sigma.StoredCredential, error) {
				return sigma.StoredCredential{}, &sigma.CredentialUnavailableError{Provider: provider, Sources: []string{"refresh-token"}}
			},
			wantError: true,
		},
		{
			name: "nothing stored uses the environment",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			store := sigma.NewInMemoryCredentialStore()
			if tt.stored {
				if _, _, err := store.ModifyCredential(context.Background(), provider, func(sigma.StoredCredential, bool) (sigma.StoredCredential, bool, error) {
					return sigma.StoredCredential{Type: sigma.CredentialTypeOAuthToken, Value: "old", RefreshToken: "r", Expiry: time.Now().Add(time.Second)}, true, nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			registry := sigma.NewRegistry()
			if err := registry.RegisterProviderAuth(provider, sigma.ProviderAuth{OAuth: &sigma.OAuthAuth{
				Refresh: tt.refresh,
				Credential: func(_ context.Context, _ sigma.Model, _ sigma.Options, stored sigma.StoredCredential) (sigma.Credential, error) {
					return sigma.Credential{Type: sigma.CredentialTypeOAuthToken, Value: stored.Value, Expiry: stored.Expiry}, nil
				},
			}}); err != nil {
				t.Fatal(err)
			}
			chain := sigma.ChainAuthResolver{
				Client: sigma.StoredCredentialAuthResolver{Store: store, Registry: registry},
				Environment: sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
					return sigma.Credential{Type: sigma.CredentialTypeAPIKey, Value: "env-key", Source: "env:TEST_API_KEY"}, nil
				}),
			}

			credential, err := chain.Resolve(context.Background(), sigma.Model{Provider: provider, ID: "m"}, tt.opts)
			if !tt.wantError {
				if err != nil || credential.Value != "env-key" {
					t.Fatalf("Resolve = %q, %v; want the environment key", credential.Value, err)
				}
				return
			}
			if credential.Value == "env-key" {
				t.Fatal("Resolve fell back to the environment API key")
			}
			if !errors.Is(err, sigma.ErrCredentialUnavailable) {
				t.Fatalf("error = %v, want one wrapping ErrCredentialUnavailable", err)
			}
		})
	}
}

// raceStore is a credential store whose stored credential changes after it is
// first read, as when another process refreshes or deletes it. As the
// CredentialStore contract requires, a declined write returns the credential
// left in place.
type raceStore struct {
	observed sigma.StoredCredential
	current  *sigma.StoredCredential
	reads    int
}

func (s *raceStore) ReadCredential(context.Context, sigma.ProviderID) (sigma.StoredCredential, bool, error) {
	s.reads++
	if s.reads == 1 {
		return s.observed, true, nil
	}
	if s.current == nil {
		return sigma.StoredCredential{}, false, nil
	}
	return *s.current, true, nil
}

func (s *raceStore) ModifyCredential(_ context.Context, _ sigma.ProviderID, modify sigma.CredentialModifyFunc) (sigma.StoredCredential, bool, error) {
	var current sigma.StoredCredential
	if s.current != nil {
		current = *s.current
	}
	next, ok, err := modify(current, s.current != nil)
	if err != nil {
		return sigma.StoredCredential{}, false, err
	}
	if !ok {
		return current, s.current != nil, nil
	}
	s.current = &next
	return next, true, nil
}

func (s *raceStore) DeleteCredential(context.Context, sigma.ProviderID) error {
	s.current = nil
	return nil
}

// A refresh that finds the stored credential already changed by another
// request leaves it alone and uses what that request stored. If the
// credential was deleted meanwhile, the request must not fall back to an
// environment API key, billing another account.
func TestStoredOAuthRefreshRaceDoesNotFallBackToEnvironment(t *testing.T) {
	t.Parallel()

	const provider sigma.ProviderID = "stored-oauth-race"
	expired := sigma.StoredCredential{Type: sigma.CredentialTypeOAuthToken, Value: "old", RefreshToken: "r1", Expiry: time.Now().Add(time.Second)}
	rotated := sigma.StoredCredential{Type: sigma.CredentialTypeOAuthToken, Value: "rotated", RefreshToken: "r2", Expiry: time.Now().Add(time.Hour)}
	tests := []struct {
		name      string
		current   *sigma.StoredCredential
		wantToken string
	}{
		{name: "refreshed by another request", current: &rotated, wantToken: "rotated"},
		{name: "deleted during the refresh"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			registry := sigma.NewRegistry()
			if err := registry.RegisterProviderAuth(provider, sigma.ProviderAuth{OAuth: &sigma.OAuthAuth{
				Refresh: func(context.Context, sigma.StoredCredential) (sigma.StoredCredential, error) {
					return sigma.StoredCredential{}, errors.New("refresh must not run for a credential another request changed")
				},
				Credential: func(_ context.Context, _ sigma.Model, _ sigma.Options, stored sigma.StoredCredential) (sigma.Credential, error) {
					return sigma.Credential{Type: sigma.CredentialTypeOAuthToken, Value: stored.Value, Expiry: stored.Expiry}, nil
				},
			}}); err != nil {
				t.Fatal(err)
			}
			chain := sigma.ChainAuthResolver{
				Client: sigma.StoredCredentialAuthResolver{Store: &raceStore{observed: expired, current: tt.current}, Registry: registry},
				Environment: sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
					return sigma.Credential{Type: sigma.CredentialTypeAPIKey, Value: "env-key", Source: "env:TEST_API_KEY"}, nil
				}),
			}

			credential, err := chain.Resolve(context.Background(), sigma.Model{Provider: provider, ID: "m"}, sigma.Options{})
			if credential.Value == "env-key" {
				t.Fatal("Resolve fell back to the environment API key")
			}
			if tt.wantToken != "" {
				if err != nil || credential.Value != tt.wantToken {
					t.Fatalf("Resolve = %q, %v; want the credential the other request stored", credential.Value, err)
				}
				return
			}
			if !errors.Is(err, sigma.ErrCredentialUnavailable) {
				t.Fatalf("error = %v, want one wrapping ErrCredentialUnavailable", err)
			}
		})
	}
}
