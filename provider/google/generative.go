// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package google

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/baseurl"
	"github.com/wintermi/sigma/internal/headerutil"
	"github.com/wintermi/sigma/internal/sse"
	"github.com/wintermi/sigma/internal/streamlifecycle"
)

const DefaultBaseURL = "https://generativelanguage.googleapis.com/v1beta"

// PayloadHook can inspect or mutate the Google request payload before it is encoded.
type PayloadHook func(context.Context, sigma.Model, sigma.Request, sigma.Options, map[string]any) error

// ResponseHook can inspect the Google HTTP response before status handling or stream parsing.
type ResponseHook func(context.Context, sigma.Model, sigma.Options, *http.Response) error

// Provider adapts the Google Generative AI streamGenerateContent API to sigma.
type Provider struct {
	// configuredBaseURL, set with WithBaseURL, replaces built-in model
	// endpoints; fallbackBaseURL, set with WithDefaultBaseURL, serves models
	// whose metadata names none.
	configuredBaseURL string
	fallbackBaseURL   string
	client            *http.Client
	headers           map[string]string
	payloadHooks      []PayloadHook
	responseHooks     []ResponseHook
}

// ProviderOption configures a Provider.
type ProviderOption func(*Provider)

// NewProvider constructs a Google Generative AI provider.
func NewProvider(opts ...ProviderOption) *Provider {
	provider := &Provider{fallbackBaseURL: DefaultBaseURL}
	for _, opt := range opts {
		if opt != nil {
			opt(provider)
		}
	}
	return provider
}

// WithBaseURL configures the provider base URL, for example an httptest server
// URL or a proxy. It replaces the base URL in built-in model metadata; a
// request's base_url provider option still takes precedence.
func WithBaseURL(baseURL string) ProviderOption {
	return func(provider *Provider) {
		provider.configuredBaseURL = strings.TrimRight(baseURL, "/")
	}
}

// WithDefaultBaseURL configures the base URL for models whose metadata names
// none. Provider packages use it for their default endpoint; use WithBaseURL
// to send every model's requests to another URL.
func WithDefaultBaseURL(baseURL string) ProviderOption {
	return func(provider *Provider) {
		provider.fallbackBaseURL = strings.TrimRight(baseURL, "/")
	}
}

// WithHTTPClient configures the provider fallback HTTP client.
func WithHTTPClient(client *http.Client) ProviderOption {
	return func(provider *Provider) {
		provider.client = client
	}
}

// WithHeader configures a provider default request header.
func WithHeader(key, value string) ProviderOption {
	return WithHeaders(map[string]string{key: value})
}

// WithHeaders configures provider default request headers.
func WithHeaders(headers map[string]string) ProviderOption {
	return func(provider *Provider) {
		provider.headers = headerutil.Merge(provider.headers, headers)
	}
}

// WithPayloadHook adds a request payload hook.
func WithPayloadHook(hook PayloadHook) ProviderOption {
	return func(provider *Provider) {
		if hook != nil {
			provider.payloadHooks = append(provider.payloadHooks, hook)
		}
	}
}

// WithResponseHook adds an HTTP response hook.
func WithResponseHook(hook ResponseHook) ProviderOption {
	return func(provider *Provider) {
		if hook != nil {
			provider.responseHooks = append(provider.responseHooks, hook)
		}
	}
}

// Register adds a Google Generative AI text provider to registry.
func Register(registry *sigma.Registry, providerID sigma.ProviderID, opts ...ProviderOption) error {
	if registry == nil {
		return &sigma.Error{Code: sigma.ErrorUnsupported, Message: "registry is required"}
	}
	return registry.RegisterTextProvider(providerID, NewProvider(opts...))
}

// RegisterDefault adds a Google Generative AI text provider to sigma's default registry.
func RegisterDefault(providerID sigma.ProviderID, opts ...ProviderOption) error {
	return sigma.RegisterDefaultTextProvider(providerID, NewProvider(opts...))
}

// API reports the Google Generative AI API surface.
func (p *Provider) API() sigma.API {
	return sigma.APIGoogleGenerativeAI
}

// Stream sends req to streamGenerateContent and emits sigma events as SSE chunks arrive.
func (p *Provider) Stream(ctx context.Context, model sigma.Model, req sigma.Request, opts sigma.Options) *sigma.Stream {
	ctx, stream, writer, cleanup := streamlifecycle.NewTextStream(ctx, model, opts)
	go func() {
		defer cleanup()
		p.run(ctx, writer, model, req, opts)
	}()
	return stream
}

func (p *Provider) run(ctx context.Context, writer sigma.StreamWriter, model sigma.Model, req sigma.Request, opts sigma.Options) {
	final := sigma.AssistantMessage{
		Model:    model.ID,
		Provider: model.Provider,
	}

	resp, err := p.do(ctx, model, req, opts)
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

	final, err = parseGenerativeStream(ctx, body, writer, model)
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

func (p *Provider) do(ctx context.Context, model sigma.Model, req sigma.Request, opts sigma.Options) (*http.Response, error) {
	return sigma.DoHTTPWithRetry(
		ctx,
		p.httpClient(opts),
		opts,
		func(ctx context.Context) (*http.Request, error) {
			return p.newRequest(ctx, model, req, opts)
		},
		func(resp *http.Response) *sigma.ProviderError {
			return responseError(resp, model)
		},
		func(resp *http.Response) error {
			for _, hook := range p.responseHooks {
				if err := hook(ctx, model, opts, resp); err != nil {
					return err
				}
			}
			return nil
		},
		sigma.TextResponseDebugHTTPHook(ctx, opts, model.Provider, sigma.APIGoogleGenerativeAI, model.ID),
	)
}

func (p *Provider) newRequest(ctx context.Context, model sigma.Model, req sigma.Request, opts sigma.Options) (*http.Request, error) {
	opts, credential, err := resolveRequestAuth(ctx, model, opts)
	if err != nil {
		return nil, err
	}
	payload, err := generativePayload(model, req, opts)
	if err != nil {
		return nil, err
	}
	for _, hook := range p.payloadHooks {
		if err := hook(ctx, model, req, opts, payload); err != nil {
			return nil, err
		}
	}
	if err := validateSingleCandidate(model, payload); err != nil {
		return nil, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("google generative ai: encode request: %w", err)
	}

	endpoint, err := p.endpoint(model, opts)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("User-Agent", "sigma/google-generative-ai")

	for key, value := range p.headers {
		httpReq.Header.Set(key, value)
	}
	for key, value := range googleModelHeaders(model) {
		httpReq.Header.Set(key, value)
	}
	applyAuthHeader(httpReq, credential)
	for key, value := range opts.Headers {
		httpReq.Header.Set(key, value)
	}
	sigma.ApplySuppressedHeaders(httpReq.Header, opts)
	if err := sigma.RunTextPayloadDebugHooks(ctx, opts, model.Provider, sigma.APIGoogleGenerativeAI, model.ID, body, httpReq.Header); err != nil {
		return nil, err
	}
	return httpReq, nil
}

func resolveRequestAuth(ctx context.Context, model sigma.Model, opts sigma.Options) (sigma.Options, sigma.Credential, error) {
	if opts.AuthResolver == nil {
		return sigma.Options{}, sigma.Credential{}, &sigma.Error{
			Code:     sigma.ErrorUnsupported,
			Message:  "google generative ai: auth resolver is required",
			Provider: model.Provider,
			Model:    model.ID,
		}
	}
	resolved, credential, err := sigma.ResolveAuthForRequest(ctx, model, opts)
	if err != nil {
		return sigma.Options{}, sigma.Credential{}, fmt.Errorf("google generative ai: resolve auth: %w", err)
	}
	return resolved, credential, nil
}

func applyAuthHeader(req *http.Request, credential sigma.Credential) {
	if credential.Value == "" {
		return
	}
	if credential.Type == sigma.CredentialTypeOAuthToken {
		req.Header.Set("Authorization", "Bearer "+credential.Value)
		return
	}
	req.Header.Set("X-Goog-Api-Key", credential.Value)
}

func (p *Provider) endpoint(model sigma.Model, opts sigma.Options) (string, error) {
	options := providerOptions(opts, model.Provider)
	if endpoint, ok := stringOption(options, providerOptionEndpoint); ok {
		return endpoint, nil
	}

	baseURL := p.baseURLForModel(model, opts)
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("google generative ai: invalid base URL %q", baseURL)
	}
	endpoint := baseURL + "/" + modelPath(model.ID) + ":streamGenerateContent"
	separator := "?"
	if strings.Contains(endpoint, "?") {
		separator = "&"
	}
	return endpoint + separator + "alt=sse", nil
}

func (p *Provider) baseURLForModel(model sigma.Model, opts sigma.Options) string {
	return p.baseURLFor(model.Provider, model.ProviderMetadata, opts)
}

// baseURLFor resolves the base URL for a model of provider whose metadata is
// metadata, in baseurl.Sources precedence.
func (p *Provider) baseURLFor(provider sigma.ProviderID, metadata map[string]any, opts sigma.Options) string {
	options := providerOptions(opts, provider)
	request, ok := stringOption(options, providerOptionBaseURL)
	if !ok {
		request, _ = stringOption(options, providerOptionBaseURLCamel)
	}
	catalog := modelMetadataBaseURL(metadata)
	return baseurl.Resolve(baseurl.Sources{
		Request:    request,
		Configured: p.configuredBaseURL,
		Catalog:    catalog,
		Fallback:   p.fallback(),
	})
}

// fallback returns the provider's default base URL.
func (p *Provider) fallback() string {
	if p.fallbackBaseURL == "" {
		return DefaultBaseURL
	}
	return p.fallbackBaseURL
}

func googleModelHeaders(model sigma.Model) map[string]string {
	raw := model.ProviderMetadata["headers"]
	var headers map[string]string
	switch values := raw.(type) {
	case map[string]string:
		headers = values
	case map[string]any:
		headers = make(map[string]string, len(values))
		for key, value := range values {
			text, ok := value.(string)
			if !ok {
				continue
			}
			headers[key] = text
		}
	default:
		return nil
	}
	if len(headers) == 0 {
		return nil
	}
	copied := make(map[string]string, len(headers))
	for key, value := range headers {
		if unsafeGoogleMetadataHeader(key) {
			continue
		}
		copied[key] = value
	}
	return headerutil.Merge(nil, copied)
}

func unsafeGoogleMetadataHeader(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "authorization", "proxy-authorization", "x-goog-api-key":
		return true
	default:
		return false
	}
}

func modelMetadataBaseURL(metadata map[string]any) string {
	value, ok := metadata["baseURL"]
	if !ok {
		return ""
	}
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(text)
}

func (p *Provider) httpClient(opts sigma.Options) *http.Client {
	if opts.HTTPClient != nil {
		return opts.HTTPClient
	}
	if p.client != nil {
		return p.client
	}
	return http.DefaultClient
}

func modelPath(model sigma.ModelID) string {
	id := strings.TrimLeft(string(model), "/")
	if strings.HasPrefix(id, "models/") {
		return "models/" + url.PathEscape(strings.TrimPrefix(id, "models/"))
	}
	return "models/" + url.PathEscape(id)
}

func responseError(resp *http.Response, model sigma.Model) *sigma.ProviderError {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return sigma.NewProviderError(
		model.Provider,
		sigma.APIGoogleGenerativeAI,
		model.ID,
		resp.StatusCode,
		requestID(resp.Header),
		sigma.RetryAfter(resp.Header),
		body,
		contextOverflowCause(body),
	)
}

func requestID(header http.Header) string {
	for _, key := range []string{"x-request-id", "x-goog-request-id", "request-id"} {
		if value := header.Get(key); value != "" {
			return value
		}
	}
	return ""
}

func contextOverflowCause(body []byte) error {
	text := strings.ToLower(string(body))
	if strings.Contains(text, "context") && (strings.Contains(text, "too long") || strings.Contains(text, "maximum") || strings.Contains(text, "exceed")) {
		return sigma.ErrContextOverflow
	}
	return nil
}

func contextError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return &sigma.Error{Code: sigma.ErrorAborted, Message: ctxErr.Error(), Err: ctxErr}
	}
	return &sigma.Error{Code: sigma.ErrorAborted, Message: err.Error(), Err: err}
}
