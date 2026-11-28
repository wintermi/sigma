// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package opencode

import (
	"context"
	"net/http"
	"strings"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/headerutil"
	"github.com/wintermi/sigma/provider/anthropic"
	"github.com/wintermi/sigma/provider/google"
	"github.com/wintermi/sigma/provider/openai"
)

const (
	// ZenBaseURL is the OpenCode Zen OpenAI-compatible API base URL. Anthropic
	// Messages and Gemini models use the sibling /anthropic/v1 and
	// /google/v1beta endpoints.
	ZenBaseURL = "https://opencode.ai/inference/openai/v1"
	// GoBaseURL is the OpenCode Go OpenAI-compatible API base URL, with the
	// same sibling endpoints for other protocols.
	GoBaseURL = "https://opencode.ai/inference/go/openai/v1"

	openAIRouteSuffix = "/openai/v1"

	metadataAPI = "opencodeAPI"
)

// Provider dispatches OpenCode models to their real API-compatible route.
type Provider struct {
	sessionHeaderConfigured bool
	chat                    sigma.TextProvider
	responses               sigma.TextProvider
	anthropic               sigma.TextProvider
	google                  sigma.TextProvider
}

type providerConfig struct {
	baseURL string
	// baseURLConfigured records a base URL set with WithBaseURL, which
	// replaces the protocol endpoints in built-in model metadata.
	baseURLConfigured bool
	client            *http.Client
	headers           map[string]string
}

// ProviderOption configures an OpenCode provider.
type ProviderOption func(*providerConfig)

// NewProvider constructs an OpenCode provider.
func NewProvider(opts ...ProviderOption) *Provider {
	cfg := providerConfig{baseURL: ZenBaseURL}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	openAIOpts := openAIOptions(cfg)
	anthropicOpts := anthropicOptions(cfg)
	googleOpts := googleOptions(cfg)
	return &Provider{
		sessionHeaderConfigured: hasSessionHeader(cfg.headers),
		chat:                    openai.NewProvider(openAIOpts...),
		responses:               openai.NewResponsesProvider(openAIOpts...),
		anthropic:               anthropic.NewProvider(anthropicOpts...),
		google:                  google.NewProvider(googleOpts...),
	}
}

// WithBaseURL configures the OpenCode route base URL. It replaces the protocol
// endpoints in built-in model metadata: a URL in OpenCode's /inference layout
// derives each protocol's endpoint, and any other URL, such as a proxy, is used
// for every protocol.
func WithBaseURL(baseURL string) ProviderOption {
	return func(cfg *providerConfig) {
		cfg.baseURL = strings.TrimRight(baseURL, "/")
		cfg.baseURLConfigured = true
	}
}

// withDefaultBaseURL sets the base URL for models whose metadata names no
// endpoint, keeping built-in models on their catalog endpoints.
func withDefaultBaseURL(baseURL string) ProviderOption {
	return func(cfg *providerConfig) {
		cfg.baseURL = baseURL
		cfg.baseURLConfigured = false
	}
}

// WithHTTPClient configures the HTTP client for wrapped providers.
func WithHTTPClient(client *http.Client) ProviderOption {
	return func(cfg *providerConfig) {
		cfg.client = client
	}
}

// WithHeader configures a provider default request header.
func WithHeader(key, value string) ProviderOption {
	return WithHeaders(map[string]string{key: value})
}

// WithHeaders configures provider default request headers.
func WithHeaders(headers map[string]string) ProviderOption {
	return func(cfg *providerConfig) {
		cfg.headers = headerutil.Merge(cfg.headers, headers)
	}
}

// RegisterZen registers the OpenCode Zen provider.
func RegisterZen(registry *sigma.Registry, opts ...ProviderOption) error {
	return Register(registry, sigma.ProviderOpenCode, append([]ProviderOption{withDefaultBaseURL(ZenBaseURL)}, opts...)...)
}

// RegisterGo registers the OpenCode Go provider.
func RegisterGo(registry *sigma.Registry, opts ...ProviderOption) error {
	return Register(registry, sigma.ProviderOpenCodeGo, append([]ProviderOption{withDefaultBaseURL(GoBaseURL)}, opts...)...)
}

// RegisterDefault registers both OpenCode Zen and OpenCode Go providers.
func RegisterDefault(registry *sigma.Registry, opts ...ProviderOption) error {
	if err := RegisterZen(registry, opts...); err != nil {
		return err
	}
	return RegisterGo(registry, opts...)
}

// Register registers an OpenCode provider with a caller-selected provider ID.
func Register(registry *sigma.Registry, providerID sigma.ProviderID, opts ...ProviderOption) error {
	if registry == nil {
		return &sigma.Error{Code: sigma.ErrorUnsupported, Message: "registry is required"}
	}
	return registry.RegisterTextProvider(providerID, NewProvider(opts...))
}

// RegisterZenDefault registers OpenCode Zen on sigma's default registry.
func RegisterZenDefault(opts ...ProviderOption) error {
	return sigma.RegisterDefaultTextProvider(
		sigma.ProviderOpenCode,
		NewProvider(append([]ProviderOption{withDefaultBaseURL(ZenBaseURL)}, opts...)...),
	)
}

// RegisterGoDefault registers OpenCode Go on sigma's default registry.
func RegisterGoDefault(opts ...ProviderOption) error {
	return sigma.RegisterDefaultTextProvider(
		sigma.ProviderOpenCodeGo,
		NewProvider(append([]ProviderOption{withDefaultBaseURL(GoBaseURL)}, opts...)...),
	)
}

// API reports the registry-facing API surface. The real wire API is selected
// per model at request time.
func (p *Provider) API() sigma.API {
	return sigma.APIOpenAICompletions
}

// Stream dispatches the request to the adapter matching the model metadata.
func (p *Provider) Stream(ctx context.Context, model sigma.Model, req sigma.Request, opts sigma.Options) *sigma.Stream {
	api := OpenCodeAPI(model)
	req.Messages = routedHistory(req.Messages, model, api)
	model.API = api
	modelHeaders := model.ProviderMetadata["headers"]
	if api == sigma.APIOpenAICompletions || api == sigma.APIOpenAIResponses {
		if headers, ok := model.ProviderMetadata[sigma.MetadataOpenAICompatibleHeaders]; ok {
			modelHeaders = headers
		}
	}
	if opts.SessionID != "" && !p.sessionHeaderConfigured && !hasSessionHeader(modelHeaders) {
		// Routing identity is independent of optional prompt caching.
		opts.Headers = headerutil.Merge(map[string]string{"x-opencode-session": opts.SessionID}, opts.Headers)
	}
	switch api {
	case sigma.APIGoogleGenerativeAI:
		return p.google.Stream(ctx, model, req, opts)
	case sigma.APIAnthropicMessages:
		return p.anthropic.Stream(ctx, model, req, opts)
	case sigma.APIOpenAIResponses:
		return p.responses.Stream(ctx, model, req, opts)
	default:
		return p.chat.Stream(ctx, model, req, opts)
	}
}

// routedHistory records this model's own history under the routed wire API.
// Callers persist Model.API, the catalog API, which would otherwise fail the
// adapters' exact provenance check and drop signatures and encrypted reasoning.
func routedHistory(messages []sigma.Message, model sigma.Model, api sigma.API) []sigma.Message {
	if api == model.API {
		return messages
	}
	var routed []sigma.Message
	for index, message := range messages {
		if message.Provider != model.Provider || message.Model != model.ID || message.API != model.API {
			continue
		}
		if routed == nil {
			routed = append([]sigma.Message(nil), messages...)
		}
		routed[index].API = api
	}
	if routed == nil {
		return messages
	}
	return routed
}

func hasSessionHeader(raw any) bool {
	switch headers := raw.(type) {
	case map[string]string:
		for key := range headers {
			if strings.EqualFold(key, "x-opencode-session") {
				return true
			}
		}
	case map[string]any:
		for key, value := range headers {
			if _, ok := value.(string); ok && strings.EqualFold(key, "x-opencode-session") {
				return true
			}
		}
	}
	return false
}

// OpenCodeAPI returns the real API family for model.
func OpenCodeAPI(model sigma.Model) sigma.API {
	if model.ProviderMetadata != nil {
		if api, ok := model.ProviderMetadata[metadataAPI].(string); ok && api != "" {
			return sigma.API(api)
		}
	}
	if model.API != "" {
		return model.API
	}
	return sigma.APIOpenAICompletions
}

func openAIOptions(cfg providerConfig) []openai.ProviderOption {
	opts := []openai.ProviderOption{openai.WithDefaultBaseURL(cfg.baseURL)}
	if cfg.baseURLConfigured {
		opts[0] = openai.WithBaseURL(cfg.baseURL)
	}
	if cfg.client != nil {
		opts = append(opts, openai.WithHTTPClient(cfg.client))
	}
	if len(cfg.headers) > 0 {
		opts = append(opts, openai.WithHeaders(cfg.headers))
	}
	return opts
}

// protocolBaseURL returns OpenCode's endpoint for another protocol beside an
// OpenAI-compatible base in OpenCode's /inference layout, such as
// .../inference/anthropic/v1 for .../inference/openai/v1. Other base URLs,
// such as a proxy or test server, serve every protocol and are kept.
func protocolBaseURL(baseURL string, route string) string {
	if root, ok := strings.CutSuffix(baseURL, openAIRouteSuffix); ok {
		return root + route
	}
	return baseURL
}

func anthropicOptions(cfg providerConfig) []anthropic.ProviderOption {
	baseURL := protocolBaseURL(cfg.baseURL, "/anthropic/v1")
	opts := []anthropic.ProviderOption{anthropic.WithDefaultBaseURL(baseURL)}
	if cfg.baseURLConfigured {
		opts[0] = anthropic.WithBaseURL(baseURL)
	}
	if cfg.client != nil {
		opts = append(opts, anthropic.WithHTTPClient(cfg.client))
	}
	if len(cfg.headers) > 0 {
		opts = append(opts, anthropic.WithHeaders(cfg.headers))
	}
	return opts
}

func googleOptions(cfg providerConfig) []google.ProviderOption {
	baseURL := protocolBaseURL(cfg.baseURL, "/google/v1beta")
	opts := []google.ProviderOption{google.WithDefaultBaseURL(baseURL)}
	if cfg.baseURLConfigured {
		opts[0] = google.WithBaseURL(baseURL)
	}
	if cfg.client != nil {
		opts = append(opts, google.WithHTTPClient(cfg.client))
	}
	if len(cfg.headers) > 0 {
		opts = append(opts, google.WithHeaders(cfg.headers))
	}
	return opts
}
