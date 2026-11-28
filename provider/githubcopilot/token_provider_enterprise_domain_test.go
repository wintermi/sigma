// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package githubcopilot_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/provider/githubcopilot"
)

// The token provider must refresh against the configured enterprise domain.
// Before the fix it ignored opts.EnterpriseDomain, so credentials saved
// without a domain sent the enterprise GitHub token to public api.github.com.
func TestGitHubCopilotOAuthTokenProviderRefreshesAgainstConfiguredEnterpriseDomain(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		credentialDomain string
	}{
		{name: "credentials without a domain"},
		{name: "credentials with another domain", credentialDomain: "ghe.old.example"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var refreshHost string
			client := githubCopilotOAuthTestClient(func(r *http.Request) *http.Response {
				refreshHost = r.URL.Host
				return githubCopilotJSONResponse(http.StatusOK, `{
					"token":"tid=test;exp=9999999999;",
					"expires_at":1893456000
				}`)
			})
			provider := githubcopilot.NewGitHubCopilotOAuthTokenProvider(githubcopilot.GitHubCopilotOAuthCredentials{
				AccessToken:      "expired-token",
				RefreshToken:     "gho_enterprise",
				Expiry:           time.Now().Add(-time.Minute),
				EnterpriseDomain: tt.credentialDomain,
			}, githubcopilot.GitHubCopilotOAuthTokenProviderOptions{
				HTTPClient:       client,
				EnterpriseDomain: "ghe.example.com",
			})

			resolution, err := provider.ResolveAuthResolution(
				context.Background(),
				sigma.Model{Provider: sigma.ProviderGitHubCopilot, ID: "copilot-test"},
				sigma.Options{},
			)
			if err != nil {
				t.Fatalf("ResolveAuthResolution returned error: %v", err)
			}
			if got, want := refreshHost, "api.ghe.example.com"; got != want {
				t.Fatalf("refresh host = %q, want %q", got, want)
			}
			if got, want := resolution.BaseURL, "https://copilot-api.ghe.example.com"; got != want {
				t.Fatalf("base URL = %q, want %q", got, want)
			}
		})
	}
}

// A configured domain given as a URL is normalized to its host, as login and
// refresh store it, so requests route correctly before the first refresh.
func TestGitHubCopilotOAuthTokenProviderNormalizesConfiguredEnterpriseDomain(t *testing.T) {
	t.Parallel()

	provider := githubcopilot.NewGitHubCopilotOAuthTokenProvider(githubcopilot.GitHubCopilotOAuthCredentials{
		AccessToken:  "tid=test;exp=9999999999;",
		RefreshToken: "gho_enterprise",
		Expiry:       time.Now().Add(time.Hour),
	}, githubcopilot.GitHubCopilotOAuthTokenProviderOptions{
		HTTPClient: githubCopilotOAuthTestClient(func(r *http.Request) *http.Response {
			t.Fatalf("unexpected request to %s", r.URL)
			return nil
		}),
		EnterpriseDomain: "https://GHE.Example.com/",
	})

	resolution, err := provider.ResolveAuthResolution(
		context.Background(),
		sigma.Model{Provider: sigma.ProviderGitHubCopilot, ID: "copilot-test"},
		sigma.Options{},
	)
	if err != nil {
		t.Fatalf("ResolveAuthResolution returned error: %v", err)
	}
	if got, want := resolution.BaseURL, "https://copilot-api.ghe.example.com"; got != want {
		t.Fatalf("base URL = %q, want %q", got, want)
	}
	if got, want := resolution.Credential.Metadata["enterpriseDomain"], "ghe.example.com"; got != want {
		t.Fatalf("enterprise domain metadata = %#v, want %q", got, want)
	}
}

// ProviderAuth falls back to the configured domain when a stored credential
// has none. Before the fix the configured value was used as given, so a URL
// such as https://GHE.Example.com/ built a broken base URL and reached the
// credential metadata.
func TestProviderAuthNormalizesConfiguredEnterpriseDomain(t *testing.T) {
	t.Parallel()

	store := sigma.NewInMemoryCredentialStore()
	if _, _, err := store.ModifyCredential(context.Background(), sigma.ProviderGitHubCopilot, func(sigma.StoredCredential, bool) (sigma.StoredCredential, bool, error) {
		return sigma.StoredCredential{
			Type:         sigma.CredentialTypeOAuthToken,
			Value:        "tid=test;exp=9999999999;",
			RefreshToken: "gho_enterprise",
			Expiry:       time.Now().Add(time.Hour),
		}, true, nil
	}); err != nil {
		t.Fatalf("ModifyCredential returned error: %v", err)
	}
	registry := sigma.NewRegistry()
	if err := githubcopilot.RegisterAuth(registry, githubcopilot.GitHubCopilotOAuthTokenProviderOptions{
		HTTPClient: githubCopilotOAuthTestClient(func(r *http.Request) *http.Response {
			t.Fatalf("unexpected request to %s", r.URL)
			return nil
		}),
		EnterpriseDomain: "https://GHE.Example.com/",
	}); err != nil {
		t.Fatalf("RegisterAuth returned error: %v", err)
	}

	resolution, err := (sigma.StoredCredentialAuthResolver{Store: store, Registry: registry}).ResolveAuthResolution(
		context.Background(),
		sigma.Model{Provider: sigma.ProviderGitHubCopilot, ID: "copilot-test"},
		sigma.Options{},
	)
	if err != nil {
		t.Fatalf("ResolveAuthResolution returned error: %v", err)
	}
	if got, want := resolution.BaseURL, "https://copilot-api.ghe.example.com"; got != want {
		t.Fatalf("base URL = %q, want %q", got, want)
	}
	if got, want := resolution.Credential.Metadata["baseURL"], "https://copilot-api.ghe.example.com"; got != want {
		t.Fatalf("baseURL metadata = %#v, want %q", got, want)
	}
	if got, want := resolution.Credential.Metadata["enterpriseDomain"], "ghe.example.com"; got != want {
		t.Fatalf("enterprise domain metadata = %#v, want %q", got, want)
	}
}

// A configured enterprise domain wins over a stored credential's, as it does
// for refresh, so a deployment moved to a new domain routes there before the
// next refresh. Before the fix requests kept the stored domain's base URL
// while refresh used the configured one.
func TestProviderAuthPrefersConfiguredEnterpriseDomainForRequests(t *testing.T) {
	t.Parallel()

	store := sigma.NewInMemoryCredentialStore()
	if _, _, err := store.ModifyCredential(context.Background(), sigma.ProviderGitHubCopilot, func(sigma.StoredCredential, bool) (sigma.StoredCredential, bool, error) {
		return sigma.StoredCredential{
			Type:         sigma.CredentialTypeOAuthToken,
			Value:        "tid=test;exp=9999999999;",
			RefreshToken: "gho_enterprise",
			Expiry:       time.Now().Add(time.Hour),
			Metadata: map[string]any{
				"enterpriseDomain": "ghe.old.example",
				"baseURL":          "https://copilot-api.ghe.old.example",
			},
		}, true, nil
	}); err != nil {
		t.Fatalf("ModifyCredential returned error: %v", err)
	}
	registry := sigma.NewRegistry()
	if err := githubcopilot.RegisterAuth(registry, githubcopilot.GitHubCopilotOAuthTokenProviderOptions{
		HTTPClient: githubCopilotOAuthTestClient(func(r *http.Request) *http.Response {
			t.Fatalf("unexpected request to %s", r.URL)
			return nil
		}),
		EnterpriseDomain: "ghe.new.example",
	}); err != nil {
		t.Fatalf("RegisterAuth returned error: %v", err)
	}

	resolution, err := (sigma.StoredCredentialAuthResolver{Store: store, Registry: registry}).ResolveAuthResolution(
		context.Background(),
		sigma.Model{Provider: sigma.ProviderGitHubCopilot, ID: "copilot-test"},
		sigma.Options{},
	)
	if err != nil {
		t.Fatalf("ResolveAuthResolution returned error: %v", err)
	}
	if got, want := resolution.BaseURL, "https://copilot-api.ghe.new.example"; got != want {
		t.Fatalf("base URL = %q, want %q", got, want)
	}
	if got, want := resolution.Credential.Metadata["enterpriseDomain"], "ghe.new.example"; got != want {
		t.Fatalf("enterprise domain metadata = %#v, want %q", got, want)
	}
}
