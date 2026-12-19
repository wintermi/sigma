// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package anthropic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/baseurl"
	"github.com/wintermi/sigma/internal/headerutil"
	"github.com/wintermi/sigma/internal/sse"
	"github.com/wintermi/sigma/internal/streamlifecycle"
)

const (
	DefaultBaseURL               = "https://api.anthropic.com/v1"
	defaultVersion               = "2023-06-01"
	fineGrainedToolStreamingBeta = "fine-grained-tool-streaming-2025-05-14"
	interleavedThinkingBeta      = "interleaved-thinking-2025-05-14"
	serverSideFallbackBeta       = "server-side-fallback-2026-07-01"
	midConversationEffortBeta    = "mid-conversation-output-config-2026-07-01"
	thinkingBindingControlsBeta  = "thinking-binding-controls-2026-08-01"
	defaultSessionAffinityHeader = "x-session-affinity"
)

var cloudflareAIGatewayBaseURLVariable = regexp.MustCompile(`\{([A-Z_][A-Z0-9_]*)\}`)

const (
	cloudflareAIGatewayAccountIDOption = "cloudflare_ai_gateway_account_id"
	cloudflareAIGatewayIDOption        = "cloudflare_ai_gateway_id"
)

// Provider adapts Anthropic Messages-compatible HTTP APIs to sigma.
type Provider struct {
	// configuredBaseURL, set with WithBaseURL, replaces built-in model
	// endpoints; fallbackBaseURL, set with WithDefaultBaseURL, serves models
	// whose metadata names none.
	configuredBaseURL string
	fallbackBaseURL   string
	client            *http.Client
	headers           map[string]string
	compat            *MessagesCompat
}

// ProviderOption configures a Provider.
type ProviderOption func(*Provider)

// NewProvider constructs an Anthropic Messages-compatible provider.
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
// URL ending in /v1, an Anthropic-compatible endpoint, or a proxy. It replaces
// the base URL in built-in model metadata; a request's base_url provider option
// still takes precedence.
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

// WithMessagesCompat overrides detected Anthropic-compatible endpoint behavior.
func WithMessagesCompat(compat MessagesCompat) ProviderOption {
	return func(provider *Provider) {
		provider.compat = &compat
	}
}

// Register adds an Anthropic Messages-compatible text provider to registry.
func Register(registry *sigma.Registry, providerID sigma.ProviderID, opts ...ProviderOption) error {
	if registry == nil {
		return &sigma.Error{Code: sigma.ErrorUnsupported, Message: "registry is required"}
	}
	return registry.RegisterTextProvider(providerID, NewProvider(opts...))
}

// RegisterDefault adds an Anthropic Messages-compatible text provider to
// sigma's default registry.
func RegisterDefault(providerID sigma.ProviderID, opts ...ProviderOption) error {
	return sigma.RegisterDefaultTextProvider(providerID, NewProvider(opts...))
}

// API reports the Anthropic Messages API surface.
func (p *Provider) API() sigma.API {
	return sigma.APIAnthropicMessages
}

// Stream sends req to a Messages-compatible endpoint and emits sigma events as
// SSE chunks arrive.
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

	opts, credential, err := p.resolveAuth(ctx, model, opts)
	if err != nil {
		_ = writer.Error(ctx, err, final)
		return
	}
	claudeCode := isAnthropicOAuthCredential(model.Provider, credential)
	compat := anthropicMessagesCompat(model, p.baseURLForModel(model, opts), p.compat)
	providerThinkingLevel := ""
	if compat.supportsMidConversationEffort && opts.ReasoningLevel != sigma.ThinkingLevelOff {
		providerThinkingLevel = adaptiveEffort(model, opts)
		final.ProviderThinkingLevel = providerThinkingLevel
	}

	compat.claudeCodeIdentity = claudeCode
	compat.claudeCodeToolNames = claudeCode && claudeCodeToolNamesEnabled(opts)
	payload, err := messagesPayload(model, req, opts, compat)
	if err != nil {
		_ = writer.Error(ctx, err, final)
		return
	}
	baseBeta := anthropicBeta(model, opts, compat, len(req.Tools) > 0)
	session := threadSession(opts, compat)
	threadBeta := baseBeta
	if session != "" {
		threadBeta = strings.Join(appendBetas(appendBetas(nil, baseBeta), messageThreadsBeta), ",")
	}
	thread, settings, err := p.prepareThread(model, opts, session, threadBeta, payload)
	if err != nil {
		_ = writer.Error(ctx, err, final)
		return
	}
	send := func(body map[string]any, beta string) (*http.Response, error) {
		return p.do(ctx, model, req, opts, credential, claudeCode, body, beta)
	}
	body := payload
	beta := baseBeta
	if thread != nil {
		body = thread.body
		beta = threadBeta
	}
	resp, err := send(body, beta)
	if err == nil && thread != nil {
		resp, thread, err = resendRejectedThread(resp, thread, payload, threadBeta, baseBeta, send)
	}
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
	stream := sse.CloseOnContextDone(ctx, resp.Body)
	defer stream.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		providerErr := responseError(resp, model)
		final.StopReason = sigma.StopReasonError
		final.Diagnostics = []sigma.Diagnostic{providerErr.Diagnostic()}
		_ = writer.Error(ctx, providerErr, final)
		return
	}

	final, err = parseMessagesStream(ctx, stream, writer, model, compat, req.Tools, providerThinkingLevel)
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
	if thread != nil {
		recordThreadAnswer(model, req, opts, compat, thread, settings, final)
	}
	_ = writer.Done(ctx, final)
}

// prepareThread returns the thread request for session, or nil when the
// session does not use threads or the caller disabled continuation.
func (p *Provider) prepareThread(model sigma.Model, opts sigma.Options, session string, beta string, payload map[string]any) (*threadRequest, string, error) {
	if session == "" || continuationDisabled(opts, model.Provider) {
		return nil, "", nil
	}
	endpoint, err := p.endpoint(model, opts)
	if err != nil {
		return nil, "", err
	}
	full, err := normalizedPayload(payload)
	if err != nil {
		return nil, "", err
	}
	settings := threadSettings(endpoint, beta, full)
	return prepareThreadRequest(session, settings, full), settings, nil
}

// resendRejectedThread resends a thread request the server rejected because
// of the thread: as a new thread when the old one cannot be continued, or
// without a thread, turning threads off for the session, when the endpoint
// cannot use them. Other responses, including other errors, are returned.
func resendRejectedThread(resp *http.Response, thread *threadRequest, payload map[string]any, threadBeta string, baseBeta string, send func(map[string]any, string) (*http.Response, error)) (*http.Response, *threadRequest, error) {
	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		return resp, thread, nil
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	newThread, withoutThread := threadFallback(resp.StatusCode, data)
	switch {
	case newThread:
		thread = newThreadRequest(thread.session, thread.full)
		resp, err := send(thread.body, threadBeta)
		return resp, thread, err
	case withoutThread:
		turnThreadsOff(thread.session)
		resp, err := send(payload, baseBeta)
		return resp, nil, err
	default:
		resp.Body = io.NopCloser(bytes.NewReader(data))
		return resp, thread, nil
	}
}

// recordThreadAnswer records where the session's next request can continue.
// The answer is converted as the next request will send it, so the prefix
// hash matches when nothing earlier changes. Answers from a fallback model
// are not stored by the server and cannot be continued.
func recordThreadAnswer(model sigma.Model, req sigma.Request, opts sigma.Options, compat messagesCompat, thread *threadRequest, settings string, final sigma.AssistantMessage) {
	if responseModel := final.ResponseModel(); responseModel != "" && responseModel != model.ID {
		return
	}
	next := req
	next.Messages = append(append([]sigma.Message(nil), req.Messages...), sigma.Message{
		Role:                  sigma.RoleAssistant,
		Content:               final.Content,
		Provider:              model.Provider,
		API:                   model.API,
		Model:                 model.ID,
		StopReason:            final.StopReason,
		ProviderThinkingLevel: final.ProviderThinkingLevel,
	})
	payload, err := messagesPayload(model, next, opts, compat)
	if err != nil {
		return
	}
	full, err := normalizedPayload(payload)
	if err != nil {
		return
	}
	// The reply follows the messages that were sent. An empty reply converts
	// to no message, so the thread then continues after the sent messages;
	// placeholder results for trailing tool calls are not part of the prefix.
	messages, _ := full["messages"].([]any)
	sent, _ := thread.full["messages"].([]any)
	prefix := len(sent)
	if prefix > len(messages) {
		return
	}
	if prefix < len(messages) {
		if object, ok := messages[prefix].(map[string]any); ok && object["role"] == "assistant" {
			prefix++
		}
	}
	recordThreadReply(thread, settings, final.ResponseID(), messages[:prefix])
}

func (p *Provider) do(ctx context.Context, model sigma.Model, req sigma.Request, opts sigma.Options, credential sigma.Credential, claudeCode bool, payload map[string]any, beta string) (*http.Response, error) {
	return sigma.DoHTTPWithRetry(
		ctx,
		p.httpClient(opts),
		opts,
		func(ctx context.Context) (*http.Request, error) {
			return p.newRequest(ctx, model, req, opts, credential, claudeCode, payload, beta)
		},
		func(resp *http.Response) *sigma.ProviderError {
			return responseError(resp, model)
		},
		sigma.TextResponseDebugHTTPHook(ctx, opts, model.Provider, sigma.APIAnthropicMessages, model.ID),
	)
}

func (p *Provider) newRequest(ctx context.Context, model sigma.Model, req sigma.Request, opts sigma.Options, credential sigma.Credential, claudeCode bool, payload map[string]any, beta string) (*http.Request, error) {
	baseURL := p.baseURLForModel(model, opts)
	compat := anthropicMessagesCompat(model, baseURL, p.compat)
	compat.claudeCodeIdentity = claudeCode
	compat.claudeCodeToolNames = claudeCode && claudeCodeToolNamesEnabled(opts)
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("anthropic messages: encode request: %w", err)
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
	httpReq.Header.Set("User-Agent", "sigma/anthropic-messages")
	httpReq.Header.Set("Anthropic-Version", anthropicVersion(model.Provider, opts))
	if compat.claudeCodeIdentity {
		httpReq.Header.Set("User-Agent", claudeCodeUserAgent)
		httpReq.Header.Set("X-App", "cli")
	}
	if beta != "" {
		httpReq.Header.Set("Anthropic-Beta", beta)
	}

	applyAuthHeader(httpReq, model.Provider, credential)
	p.addProviderHeaders(httpReq, model.Provider, opts, compat)
	for key, value := range p.headers {
		httpReq.Header.Set(key, value)
	}
	addCopilotDynamicHeaders(httpReq, model, req)
	for key, value := range anthropicModelHeaders(model) {
		if unsafeCredentialHeader(key) {
			continue
		}
		httpReq.Header.Set(key, value)
	}
	// Catalog rows carry an anthropic-version header; an explicit version
	// option outranks it.
	if version, ok := explicitAnthropicVersion(model.Provider, opts); ok {
		httpReq.Header.Set("Anthropic-Version", version)
	}
	for key, value := range opts.Headers {
		httpReq.Header.Set(key, value)
	}
	sigma.ApplySuppressedHeaders(httpReq.Header, opts)
	if err := sigma.RunTextPayloadDebugHooks(ctx, opts, model.Provider, sigma.APIAnthropicMessages, model.ID, body, httpReq.Header); err != nil {
		return nil, err
	}
	return httpReq, nil
}

func (p *Provider) resolveAuth(ctx context.Context, model sigma.Model, opts sigma.Options) (sigma.Options, sigma.Credential, error) {
	if opts.AuthResolver == nil {
		return sigma.Options{}, sigma.Credential{}, &sigma.Error{
			Code:     sigma.ErrorUnsupported,
			Message:  "anthropic messages: auth resolver is required",
			Provider: model.Provider,
			Model:    model.ID,
		}
	}
	resolved, credential, err := sigma.ResolveAuthForRequest(ctx, model, opts)
	if err != nil {
		return sigma.Options{}, sigma.Credential{}, fmt.Errorf("anthropic messages: resolve auth: %w", err)
	}
	return resolved, credential, nil
}

func applyAuthHeader(req *http.Request, provider sigma.ProviderID, credential sigma.Credential) {
	if credential.Value == "" {
		return
	}
	if provider == sigma.ProviderCloudflareAIGateway {
		req.Header.Set("cf-aig-authorization", "Bearer "+credential.Value)
		return
	}
	if provider == sigma.ProviderGitHubCopilot {
		req.Header.Set("Authorization", "Bearer "+credential.Value)
		return
	}
	if provider == sigma.ProviderAnthropic && (credential.Source == anthropicAuthTokenSource || credential.Source == anthropicOAuthTokenSource) {
		req.Header.Set("Authorization", "Bearer "+credential.Value)
		return
	}
	if credential.Type == sigma.CredentialTypeOAuthToken || strings.Contains(credential.Value, anthropicOAuthTokenMark) {
		req.Header.Set("Authorization", "Bearer "+credential.Value)
		return
	}
	req.Header.Set("X-Api-Key", credential.Value)
}

func (p *Provider) addProviderHeaders(req *http.Request, provider sigma.ProviderID, opts sigma.Options, compat messagesCompat) {
	if opts.SessionID == "" || !opts.CacheRetention.CacheEnabled() || !compat.sessionAffinityHeaders {
		return
	}
	options := providerOptions(opts, provider)
	if header, ok := stringOption(options, providerOptionSessionHeader); ok {
		req.Header.Set(header, opts.SessionID)
	} else if header, ok := stringOption(options, providerOptionSessionHeaderGo); ok {
		req.Header.Set(header, opts.SessionID)
	} else {
		req.Header.Set(defaultSessionAffinityHeader, opts.SessionID)
	}
}

func (p *Provider) endpoint(model sigma.Model, opts sigma.Options) (string, error) {
	options := providerOptions(opts, model.Provider)
	if endpoint, ok := stringOption(options, providerOptionEndpoint); ok {
		return endpoint, nil
	}

	baseURL := p.baseURLForModel(model, opts)
	resolved, err := resolveCloudflareAIGatewayBaseURL(model.Provider, baseURL, opts)
	if err != nil {
		return "", err
	}
	baseURL = resolved
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("anthropic messages: invalid base URL %q", baseURL)
	}
	return baseURL + "/messages", nil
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
	catalog, _ := metadata["baseURL"].(string)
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

func addCopilotDynamicHeaders(req *http.Request, model sigma.Model, request sigma.Request) {
	if model.Provider != sigma.ProviderGitHubCopilot {
		return
	}
	req.Header.Set("X-Initiator", copilotInitiator(request.Messages))
	req.Header.Set("Openai-Intent", "conversation-edits")
	if hasCopilotVisionInput(request.Messages) {
		req.Header.Set("Copilot-Vision-Request", "true")
	}
}

func copilotInitiator(messages []sigma.Message) string {
	if len(messages) == 0 || messages[len(messages)-1].Role == sigma.RoleUser {
		return "user"
	}
	return "agent"
}

func hasCopilotVisionInput(messages []sigma.Message) bool {
	for _, message := range messages {
		if message.Role != sigma.RoleUser && message.Role != sigma.RoleTool {
			continue
		}
		for _, block := range message.Content {
			if block.Type == sigma.ContentBlockImage {
				return true
			}
		}
	}
	return false
}

func resolveCloudflareAIGatewayBaseURL(provider sigma.ProviderID, baseURL string, opts sigma.Options) (string, error) {
	if provider != sigma.ProviderCloudflareAIGateway {
		return baseURL, nil
	}
	var missing string
	resolved := cloudflareAIGatewayBaseURLVariable.ReplaceAllStringFunc(baseURL, func(match string) string {
		if missing != "" {
			return match
		}
		name := strings.Trim(match, "{}")
		value := cloudflareAIGatewayBaseURLVariableValue(provider, opts, name)
		if value == "" {
			missing = name
			return match
		}
		return value
	})
	if missing != "" {
		return "", fmt.Errorf("anthropic messages: %s is required for Cloudflare base URL", missing)
	}
	return resolved, nil
}

func cloudflareAIGatewayBaseURLVariableValue(provider sigma.ProviderID, opts sigma.Options, name string) string {
	options := providerOptions(opts, provider)
	switch name {
	case "CLOUDFLARE_ACCOUNT_ID":
		if value, ok := stringOption(options, cloudflareAIGatewayAccountIDOption); ok {
			return value
		}
	case "CLOUDFLARE_GATEWAY_ID":
		if value, ok := stringOption(options, cloudflareAIGatewayIDOption); ok {
			return value
		}
	}
	return os.Getenv(name)
}

func anthropicModelHeaders(model sigma.Model) map[string]string {
	raw := model.ProviderMetadata["headers"]
	switch headers := raw.(type) {
	case map[string]string:
		return headerutil.Merge(nil, headers)
	case map[string]any:
		copied := make(map[string]string, len(headers))
		for key, value := range headers {
			text, ok := value.(string)
			if !ok {
				continue
			}
			copied[key] = text
		}
		return headerutil.Merge(nil, copied)
	default:
		return nil
	}
}

func unsafeCredentialHeader(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "authorization", "proxy-authorization":
		return true
	default:
		return false
	}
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

func claudeCodeToolNamesEnabled(opts sigma.Options) bool {
	if opts.AnthropicOptions != nil && opts.AnthropicOptions.ClaudeCodeToolNames != nil {
		return *opts.AnthropicOptions.ClaudeCodeToolNames
	}
	return true
}

func anthropicVersion(provider sigma.ProviderID, opts sigma.Options) string {
	if version, ok := explicitAnthropicVersion(provider, opts); ok {
		return version
	}
	return defaultVersion
}

func explicitAnthropicVersion(provider sigma.ProviderID, opts sigma.Options) (string, bool) {
	options := providerOptions(opts, provider)
	if version, ok := stringOption(options, providerOptionVersion); ok {
		return version, true
	}
	return stringOption(options, providerOptionVersionGo)
}

func anthropicBeta(model sigma.Model, opts sigma.Options, compat messagesCompat, hasTools bool) string {
	betas := make([]string, 0, 4)
	provider := model.Provider
	if compat.claudeCodeIdentity {
		betas = appendBetas(betas, claudeCodeBetaHeader)
		betas = appendBetas(betas, claudeCodeOAuthBeta)
	}
	options := providerOptions(opts, provider)
	if beta, ok := stringOption(options, providerOptionBeta); ok {
		betas = appendBetas(betas, beta)
	} else if beta, ok := stringOption(options, providerOptionBetaGo); ok {
		betas = appendBetas(betas, beta)
	}
	if hasTools && !compat.eagerToolInputStreaming {
		betas = appendBetas(betas, fineGrainedToolStreamingBeta)
	}
	if anthropicInterleavedThinking(opts) && thinkingRequested(opts) && thinkingFormat(model, compat) != sigma.AnthropicThinkingAdaptive {
		betas = appendBetas(betas, interleavedThinkingBeta)
	}
	if opts.AnthropicOptions != nil && opts.AnthropicOptions.EnableRefusalFallbacks {
		betas = appendBetas(betas, serverSideFallbackBeta)
	}
	if compat.supportsMidConversationEffort && opts.ReasoningLevel != sigma.ThinkingLevelOff {
		betas = appendBetas(betas, midConversationEffortBeta)
		betas = appendBetas(betas, thinkingBindingControlsBeta)
	}
	return strings.Join(betas, ",")
}

func anthropicInterleavedThinking(opts sigma.Options) bool {
	return opts.AnthropicOptions != nil &&
		opts.AnthropicOptions.InterleavedThinking != nil &&
		*opts.AnthropicOptions.InterleavedThinking
}

func appendBetas(betas []string, value string) []string {
	for _, beta := range strings.Split(value, ",") {
		beta = strings.TrimSpace(beta)
		if beta == "" {
			continue
		}
		seen := false
		for _, existing := range betas {
			if existing == beta {
				seen = true
				break
			}
		}
		if !seen {
			betas = append(betas, beta)
		}
	}
	return betas
}

func responseError(resp *http.Response, model sigma.Model) *sigma.ProviderError {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return sigma.NewProviderError(
		model.Provider,
		sigma.APIAnthropicMessages,
		model.ID,
		resp.StatusCode,
		requestID(resp.Header),
		sigma.RetryAfter(resp.Header),
		body,
		contextOverflowCause(body),
	)
}

func requestID(header http.Header) string {
	for _, key := range []string{"request-id", "x-request-id", "anthropic-request-id"} {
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
