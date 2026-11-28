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
