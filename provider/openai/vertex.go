// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/headerutil"
	"github.com/wintermi/sigma/internal/sse"
	"github.com/wintermi/sigma/internal/streamlifecycle"
	"github.com/wintermi/sigma/internal/vertexai"
)

const (
	defaultVertexOpenAIAPIVersion = "v1beta1"

	vertexOptionProjectID        = "project_id"
	vertexOptionProjectIDGo      = "projectID"
	vertexOptionLocation         = "location"
	vertexOptionRegion           = "region"
	vertexOptionAPIVersion       = "api_version"
	vertexOptionAPIVersionGo     = "apiVersion"
	vertexOptionCredentialMode   = "credential_mode"
	vertexOptionCredentialModeGo = "credentialMode"
	vertexMetadataProjectID      = "vertexProjectID"
	vertexMetadataLocation       = "vertexLocation"
	vertexMetadataRegion         = "vertexRegion"
	vertexMetadataAPIVersion     = "vertexAPIVersion"
	vertexMetadataCredentialMode = "vertexCredentialMode"
)

// VertexCredentialMode selects the Google Vertex AI authentication path.
type VertexCredentialMode string

const (
	// VertexCredentialAuto resolves a sigma credential first, then falls back to
	// the configured token provider when no API key or token is available.
	VertexCredentialAuto VertexCredentialMode = VertexCredentialMode(vertexai.CredentialAuto)
	// VertexCredentialAPIKey requires an API-key credential.
	VertexCredentialAPIKey VertexCredentialMode = VertexCredentialMode(vertexai.CredentialAPIKey)
	// VertexCredentialToken requires an OAuth token credential.
	VertexCredentialToken VertexCredentialMode = VertexCredentialMode(vertexai.CredentialToken)
)

// VertexConfig carries Vertex OpenAI-compatible request configuration.
type VertexConfig struct {
	ProjectID      string
	Location       string
	APIVersion     string
	CredentialMode VertexCredentialMode
}

// VertexProvider adapts Vertex OpenAI-compatible MaaS Chat Completions to sigma.
type VertexProvider struct {
	config        VertexConfig
	baseURL       string
	client        *http.Client
	headers       map[string]string
	tokenProvider sigma.OAuthTokenProvider
}

type vertexRequestConfig struct {
	ProjectID      string
	Location       string
	APIVersion     string
	CredentialMode VertexCredentialMode
	BaseURL        string
}

// VertexProviderOption configures a VertexProvider.
type VertexProviderOption func(*VertexProvider)

// NewVertexProvider constructs a Vertex OpenAI-compatible provider.
func NewVertexProvider(opts ...VertexProviderOption) *VertexProvider {
	provider := &VertexProvider{}
	for _, opt := range opts {
		if opt != nil {
			opt(provider)
		}
	}
	return provider
}

// WithVertexConfig configures provider-level Vertex routing and auth defaults.
func WithVertexConfig(config VertexConfig) VertexProviderOption {
	return func(provider *VertexProvider) {
		provider.config = config
	}
}

// WithVertexBaseURL configures the Vertex service base URL including API version.
func WithVertexBaseURL(baseURL string) VertexProviderOption {
	return func(provider *VertexProvider) {
		provider.baseURL = strings.TrimRight(baseURL, "/")
	}
}

// WithVertexHTTPClient configures the provider fallback HTTP client.
func WithVertexHTTPClient(client *http.Client) VertexProviderOption {
	return func(provider *VertexProvider) {
		provider.client = client
	}
}

// WithVertexTokenProvider configures an ADC or OAuth token provider.
func WithVertexTokenProvider(tokenProvider sigma.OAuthTokenProvider) VertexProviderOption {
	return func(provider *VertexProvider) {
		provider.tokenProvider = tokenProvider
	}
}

// WithVertexHeader configures a provider default request header.
func WithVertexHeader(key, value string) VertexProviderOption {
	return WithVertexHeaders(map[string]string{key: value})
}

// WithVertexHeaders configures provider default request headers.
func WithVertexHeaders(headers map[string]string) VertexProviderOption {
	return func(provider *VertexProvider) {
		provider.headers = headerutil.Merge(provider.headers, headers)
	}
}

// RegisterVertex adds a Vertex OpenAI-compatible text provider to registry.
func RegisterVertex(registry *sigma.Registry, providerID sigma.ProviderID, opts ...VertexProviderOption) error {
	if registry == nil {
		return &sigma.Error{Code: sigma.ErrorUnsupported, Message: "registry is required"}
	}
	return registry.RegisterTextProvider(providerID, NewVertexProvider(opts...))
}

// RegisterVertexDefault adds a Vertex OpenAI-compatible text provider to sigma's default registry.
func RegisterVertexDefault(providerID sigma.ProviderID, opts ...VertexProviderOption) error {
	return sigma.RegisterDefaultTextProvider(providerID, NewVertexProvider(opts...))
}

// API reports the OpenAI Chat Completions API surface.
func (p *VertexProvider) API() sigma.API {
	return sigma.APIOpenAICompletions
}

// Stream sends req to Vertex OpenAI-compatible Chat Completions and emits sigma events.
func (p *VertexProvider) Stream(ctx context.Context, model sigma.Model, req sigma.Request, opts sigma.Options) *sigma.Stream {
	ctx, stream, writer, cleanup := streamlifecycle.NewTextStream(ctx, model, opts)
	go func() {
		defer cleanup()
		p.run(ctx, writer, model, req, opts)
	}()
	return stream
}

func (p *VertexProvider) run(ctx context.Context, writer sigma.StreamWriter, model sigma.Model, req sigma.Request, opts sigma.Options) {
	final := sigma.AssistantMessage{
		Model:    model.ID,
		Provider: model.Provider,
	}

	resp, err := sigma.DoHTTPWithRetry(
		ctx,
		p.httpClient(opts),
		opts,
		func(ctx context.Context) (*http.Request, error) {
			return p.newRequest(ctx, model, req, opts)
		},
		func(resp *http.Response) *sigma.ProviderError {
			return responseError(resp, model)
		},
		sigma.TextResponseDebugHTTPHook(ctx, opts, model.Provider, sigma.APIOpenAICompletions, model.ID),
	)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			final.StopReason = sigma.StopReasonAborted
			_ = writer.Error(ctx, contextError(ctx, err), final)
			return
		}
		_ = writer.Error(ctx, err, final)
		return
	}
	defer resp.Body.Close()
	body := sse.CloseOnContextDone(ctx, resp.Body)
	defer body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		providerErr := responseError(resp, model)
		final.StopReason = sigma.StopReasonError
		final.Diagnostics = []sigma.Diagnostic{providerErr.Diagnostic()}
		_ = writer.Error(ctx, providerErr, final)
		return
	}

	compat := openAICompletionsCompat(model, p.baseURLForModel(model, opts))
	grammarTools, err := chatGrammarToolInputProperties(req, opts, compat)
	if err != nil {
		final.StopReason = sigma.StopReasonError
		_ = writer.Error(ctx, err, final)
		return
	}
	final, err = parseCompletionsStream(ctx, body, writer, model, grammarTools, compat.supportsFinishReason, compat.flagsEmptyFailedNativeStops)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			final.StopReason = sigma.StopReasonAborted
			_ = writer.Error(ctx, contextError(ctx, err), final)
			return
		}
		final.StopReason = sigma.StopReasonError
		_ = writer.Error(ctx, err, final)
		return
	}
	_ = writer.Done(ctx, final)
}

func (p *VertexProvider) newRequest(ctx context.Context, model sigma.Model, req sigma.Request, opts sigma.Options) (*http.Request, error) {
	opts, credential, config, err := p.resolveAuth(ctx, model, opts)
	if err != nil {
		return nil, err
	}

	baseURL := p.baseURLForModel(model, opts)
	compat := openAICompletionsCompat(model, baseURL)
	payload, err := chatCompletionsPayload(model, req, opts, compat)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("vertex openai completions: encode request: %w", err)
	}

	endpoint, err := p.endpoint(model, opts, config)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("User-Agent", "sigma/vertex-openai-completions")

	p.addProviderHeaders(httpReq, model.Provider, opts, compat)
	for key, value := range p.headers {
		httpReq.Header.Set(key, value)
	}
	addOpenAICompatibleModelHeaders(httpReq, model)
	addCopilotDynamicHeaders(httpReq, model, req)
	if err := vertexai.ApplyCredential(httpReq, model, credential); err != nil {
		return nil, fmt.Errorf("vertex openai auth: %w", err)
	}
	for key, value := range opts.Headers {
		httpReq.Header.Set(key, value)
	}
	sigma.ApplySuppressedHeaders(httpReq.Header, opts)
	if err := sigma.RunTextPayloadDebugHooks(ctx, opts, model.Provider, sigma.APIOpenAICompletions, model.ID, body, httpReq.Header); err != nil {
		return nil, err
	}
	return httpReq, nil
}

func (p *VertexProvider) addProviderHeaders(req *http.Request, provider sigma.ProviderID, opts sigma.Options, compat completionsCompat) {
	options := providerOptions(opts, provider)
	if organization, ok := stringOption(options, providerOptionOrganization); ok {
		req.Header.Set("OpenAI-Organization", organization)
	}
	if project, ok := stringOption(options, providerOptionProject); ok {
		req.Header.Set("OpenAI-Project", project)
	}
	if opts.SessionID != "" && compat.supportsSessionAffinity {
		if header, ok := stringOption(options, providerOptionSessionHeader); ok {
			req.Header.Set(header, opts.SessionID)
		} else if header, ok := stringOption(options, providerOptionSessionHeaderGo); ok {
			req.Header.Set(header, opts.SessionID)
		} else if opts.CacheRetention.CacheEnabled() {
			req.Header.Set("session_id", opts.SessionID)
			req.Header.Set("x-client-request-id", opts.SessionID)
			req.Header.Set("x-session-affinity", opts.SessionID)
		}
	}
}

func (p *VertexProvider) requestConfig(model sigma.Model, opts sigma.Options) (vertexRequestConfig, error) {
	config := vertexRequestConfig{
		ProjectID:      p.config.ProjectID,
		Location:       p.config.Location,
		APIVersion:     p.config.APIVersion,
		CredentialMode: p.config.CredentialMode,
		BaseURL:        p.baseURL,
	}
	config.applyMetadata(model.ProviderMetadata)
	config.applyOptions(providerOptions(opts, model.Provider))
	if config.APIVersion == "" {
		config.APIVersion = defaultVertexOpenAIAPIVersion
	}
	if !vertexai.ValidateCredentialMode(vertexai.CredentialMode(config.CredentialMode)) {
		return vertexRequestConfig{}, invalidVertexOptions(model, fmt.Sprintf("google vertex: unsupported credential mode %q", config.CredentialMode), nil)
	}
	return config, nil
}

func (c *vertexRequestConfig) applyMetadata(metadata map[string]any) {
	if value := metadataString(metadata, "baseURL", ""); value != "" && !strings.Contains(value, "{location}") {
		c.BaseURL = value
	}
	c.ProjectID = metadataString(metadata, vertexMetadataProjectID, c.ProjectID)
	c.Location = metadataString(metadata, vertexMetadataLocation, c.Location)
	c.Location = metadataString(metadata, vertexMetadataRegion, c.Location)
	c.APIVersion = metadataString(metadata, vertexMetadataAPIVersion, c.APIVersion)
	if mode := metadataString(metadata, vertexMetadataCredentialMode, ""); mode != "" {
		c.CredentialMode = VertexCredentialMode(mode)
	}
}

func (c *vertexRequestConfig) applyOptions(options map[string]any) {
	if value, ok := stringOption(options, providerOptionBaseURL); ok {
		c.BaseURL = value
	} else if value, ok := stringOption(options, providerOptionBaseURLCamel); ok {
		c.BaseURL = value
	}
	c.ProjectID = optionString(options, vertexOptionProjectID, c.ProjectID)
	c.ProjectID = optionString(options, vertexOptionProjectIDGo, c.ProjectID)
	c.Location = optionString(options, vertexOptionLocation, c.Location)
	c.Location = optionString(options, vertexOptionRegion, c.Location)
	c.APIVersion = optionString(options, vertexOptionAPIVersion, c.APIVersion)
	c.APIVersion = optionString(options, vertexOptionAPIVersionGo, c.APIVersion)
	if mode := optionString(options, vertexOptionCredentialMode, ""); mode != "" {
		c.CredentialMode = VertexCredentialMode(mode)
	} else if mode := optionString(options, vertexOptionCredentialModeGo, ""); mode != "" {
		c.CredentialMode = VertexCredentialMode(mode)
	}
}

func (p *VertexProvider) endpoint(model sigma.Model, opts sigma.Options, config vertexRequestConfig) (string, error) {
	options := providerOptions(opts, model.Provider)
	if endpoint, ok := stringOption(options, providerOptionEndpoint); ok {
		return endpoint, nil
	}
	if strings.TrimSpace(config.ProjectID) == "" {
		return "", invalidVertexOptions(model, "google vertex: project ID is required", nil)
	}
	if strings.TrimSpace(config.Location) == "" {
		return "", invalidVertexOptions(model, "google vertex: location is required", nil)
	}
	baseURL, err := vertexai.BaseURL(config.vertexConfig())
	if err != nil {
		return "", invalidVertexOptions(model, err.Error(), err)
	}
	return baseURL + "/" + vertexai.ProjectLocation(config.vertexConfig()) + "/endpoints/openapi/chat/completions", nil
}

func invalidVertexOptions(model sigma.Model, message string, err error) error {
	return fmt.Errorf("vertex openai config: %w", vertexai.InvalidOptions(model, message, err))
}

func (p *VertexProvider) baseURLForModel(model sigma.Model, opts sigma.Options) string {
	config, err := p.requestConfig(model, opts)
	if err != nil {
		return ""
	}
	baseURL, err := vertexai.BaseURL(config.vertexConfig())
	if err != nil {
		return ""
	}
	return baseURL
}

func (c vertexRequestConfig) vertexConfig() vertexai.Config {
	return vertexai.Config{
		ProjectID:      c.ProjectID,
		Location:       c.Location,
		APIVersion:     c.APIVersion,
		CredentialMode: vertexai.CredentialMode(c.CredentialMode),
		BaseURL:        c.BaseURL,
	}
}

func optionString(options map[string]any, key string, fallback string) string {
	if value, ok := stringOption(options, key); ok {
		return value
	}
	return fallback
}

func metadataString(metadata map[string]any, key string, fallback string) string {
	value, ok := metadata[key]
	if !ok {
		return fallback
	}
	text, ok := value.(string)
	if !ok || text == "" {
		return fallback
	}
	return text
}

func (p *VertexProvider) httpClient(opts sigma.Options) *http.Client {
	if opts.HTTPClient != nil {
		return opts.HTTPClient
	}
	if p != nil && p.client != nil {
		return p.client
	}
	return http.DefaultClient
}

// resolveAuth selects the credential source using caller configuration, then applies
// auth defaults before validating the final routing and credential mode.
func (p *VertexProvider) resolveAuth(ctx context.Context, model sigma.Model, opts sigma.Options) (sigma.Options, sigma.Credential, vertexRequestConfig, error) {
	config, err := p.requestConfig(model, opts)
	if err != nil {
		return opts, sigma.Credential{}, config, err
	}
	opts, credential, err := vertexai.ResolveAuth(ctx, model, opts, vertexai.CredentialMode(config.CredentialMode), p.tokenProvider)
	if err != nil {
		return opts, credential, config, fmt.Errorf("vertex openai auth: %w", err)
	}
	config, err = p.requestConfig(model, opts)
	if err != nil {
		return opts, credential, config, fmt.Errorf("vertex openai auth: %w", err)
	}
	err = vertexai.ValidateCredential(model, credential, vertexai.CredentialMode(config.CredentialMode))
	if err != nil {
		return opts, credential, config, fmt.Errorf("vertex openai auth: %w", err)
	}
	return opts, credential, config, nil
}
