// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/provider/deepseek"
	"github.com/wintermi/sigma/provider/kimi"
	"github.com/wintermi/sigma/provider/minimax"
	"github.com/wintermi/sigma/provider/opencode"
)

type recordingTransport struct {
	mu   sync.Mutex
	urls []string
}

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.urls = append(r.urls, req.URL.String())
	r.mu.Unlock()
	return nil, errors.New("recorded")
}

func (r *recordingTransport) only(t *testing.T) string {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.urls) != 1 {
		t.Fatalf("requests = %v, want one", r.urls)
	}
	return r.urls[0]
}

// A provider package's WithBaseURL must reach the configured URL for built-in
// models, as it does for custom ones, so a proxy receives the request and its
// credential. Before the fix the model's catalog base URL always won, and the
// request went to the public provider host. Without WithBaseURL the catalog
// URL still applies.
func TestProviderWithBaseURLOverridesCatalogBaseURL(t *testing.T) {
	t.Parallel()

	const proxy = "https://proxy.example.test/v1"
	type registerFunc func(registry *sigma.Registry, baseURL string, client *http.Client) error
	tests := []struct {
		name        string
		provider    sigma.ProviderID
		model       sigma.ModelID
		register    registerFunc
		catalogBase string
		path        string
	}{
		{
			name: "openai-compatible wrapper", provider: sigma.ProviderDeepSeek, model: "deepseek-v4-pro",
			register: func(registry *sigma.Registry, baseURL string, client *http.Client) error {
				opts := []deepseek.ProviderOption{deepseek.WithHTTPClient(client)}
				if baseURL != "" {
					opts = append(opts, deepseek.WithBaseURL(baseURL))
				}
				return deepseek.Register(registry, opts...)
			},
			catalogBase: "https://api.deepseek.com", path: "/chat/completions",
		},
		{
			name: "anthropic-compatible wrapper", provider: sigma.ProviderMiniMax, model: "MiniMax-M3",
			register: func(registry *sigma.Registry, baseURL string, client *http.Client) error {
				opts := []minimax.ProviderOption{minimax.WithHTTPClient(client)}
				if baseURL != "" {
					opts = append(opts, minimax.WithBaseURL(baseURL))
				}
				return minimax.Register(registry, opts...)
			},
			catalogBase: "https://api.minimax.io/anthropic/v1", path: "/messages",
		},
		{
			name: "wrapper with a region default", provider: sigma.ProviderKimiCoding, model: "k3",
			register: func(registry *sigma.Registry, baseURL string, client *http.Client) error {
				opts := []kimi.ProviderOption{kimi.WithHTTPClient(client)}
				if baseURL != "" {
					opts = append(opts, kimi.WithBaseURL(baseURL))
				}
				return kimi.RegisterCoding(registry, opts...)
			},
			catalogBase: "https://api.kimi.com/coding/v1", path: "/messages",
		},
	}
	for _, tt := range tests {
		for _, configured := range []bool{true, false} {
			name := tt.name + "/catalog"
			if configured {
				name = tt.name + "/configured"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				transport := &recordingTransport{}
				registry := sigma.DefaultRegistry()
				baseURL := ""
				if configured {
					baseURL = proxy
				}
				if err := tt.register(registry, baseURL, &http.Client{Transport: transport}); err != nil {
					t.Fatalf("register returned error: %v", err)
				}
				model, ok := registry.Model(tt.provider, tt.model)
				if !ok {
					t.Fatalf("%s/%s is not in the catalog", tt.provider, tt.model)
				}
				client := sigma.NewClient(sigma.WithRegistry(registry))
				_, _ = client.Complete(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}, sigma.WithAPIKey("proxy-key"))

				got := transport.only(t)
				want := tt.catalogBase + tt.path
				if configured {
					want = proxy + tt.path
				}
				if got != want {
					t.Fatalf("request URL = %q, want %q", got, want)
				}
			})
		}
	}
}

// OpenCode routes each built-in model to its protocol's endpoint. A configured
// proxy URL serves every protocol; without it each protocol keeps its catalog
// endpoint.
func TestOpenCodeWithBaseURLOverridesEveryProtocol(t *testing.T) {
	t.Parallel()

	const proxy = "https://proxy.example.test"
	models := map[sigma.API]sigma.Model{}
	for _, model := range sigma.DefaultRegistry().ListModels() {
		if model.Provider != sigma.ProviderOpenCode {
			continue
		}
		if _, seen := models[opencode.OpenCodeAPI(model)]; !seen {
			models[opencode.OpenCodeAPI(model)] = model
		}
	}
	for _, api := range []sigma.API{sigma.APIOpenAICompletions, sigma.APIOpenAIResponses, sigma.APIAnthropicMessages, sigma.APIGoogleGenerativeAI} {
		model, ok := models[api]
		if !ok {
			t.Fatalf("no OpenCode Zen model routed through %s", api)
		}
		for _, configured := range []bool{true, false} {
			name := string(api) + "/catalog"
			if configured {
				name = string(api) + "/configured"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				transport := &recordingTransport{}
				registry := sigma.DefaultRegistry()
				opts := []opencode.ProviderOption{opencode.WithHTTPClient(&http.Client{Transport: transport})}
				if configured {
					opts = append(opts, opencode.WithBaseURL(proxy))
				}
				if err := opencode.RegisterZen(registry, opts...); err != nil {
					t.Fatalf("RegisterZen returned error: %v", err)
				}
				client := sigma.NewClient(sigma.WithRegistry(registry))
				_, _ = client.Complete(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}, sigma.WithAPIKey("proxy-key"))

				got := transport.only(t)
				catalogBase, _ := model.ProviderMetadata["baseURL"].(string)
				if configured && !strings.HasPrefix(got, proxy+"/") {
					t.Fatalf("request URL = %q, want the proxy %q", got, proxy)
				}
				if !configured && !strings.HasPrefix(got, catalogBase+"/") {
					t.Fatalf("request URL = %q, want the catalog endpoint %q", got, catalogBase)
				}
			})
		}
	}
}
