// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/providertext"
	"github.com/wintermi/sigma/internal/redact"
)

// maxDeferredResponseBytes caps a retrieved deferred response, matching the
// limit on image responses, which also carry base64 image data.
const maxDeferredResponseBytes = 64 << 20

const (
	deferredGrammarToolPropertiesKey = "grammar_tool_input_properties"
	deferredRequestServiceTierKey    = "request_service_tier"
)

var _ sigma.DeferredTextProvider = (*ResponsesProvider)(nil)

// SubmitDeferred starts a direct OpenAI Responses background request. The
// request defaults to storage unless the store provider option overrides it.
func (p *ResponsesProvider) SubmitDeferred(ctx context.Context, model sigma.Model, req sigma.Request, opts sigma.Options) (_ sigma.DeferredResponse, resultErr error) {
	defer func() { resultErr = redact.Error(resultErr) }()
	if err := validateDirectOpenAIDeferredModel(model); err != nil {
		return sigma.DeferredResponse{}, err
	}
	ctx, cancel := sigma.ContextWithRequestTimeout(ctx, opts)
	defer cancel()
	var handle sigma.DeferredResponseHandle
	resolved := opts
	resp, err := p.doDeferred(ctx, model, opts, func(ctx context.Context) (*http.Request, error) {
		attempt, credential, err := p.base.resolveAuth(ctx, model, opts)
		if err != nil {
			return nil, err
		}
		payload, _, err := responsesPayloadWithReplay(model, req, attempt, true)
		if err != nil {
			return nil, err
		}
		payload["background"] = true
		payload["stream"] = false
		handle, err = deferredHandle(model, "", req, attempt, payload)
		if err != nil {
			return nil, err
		}
		body, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("openai responses: encode deferred request: %w", err)
		}
		endpoint, err := p.endpoint(model, attempt)
		if err != nil {
			return nil, err
		}
		resolved = attempt
		return p.newDeferredRequest(ctx, model, attempt, credential, http.MethodPost, endpoint, body)
	})
	if err != nil {
		return sigma.DeferredResponse{}, err
	}
	return p.decodeDeferredResponse(ctx, resp, model, handle, resolved)
}

// FetchDeferred retrieves one direct OpenAI Responses lifecycle observation.
func (p *ResponsesProvider) FetchDeferred(ctx context.Context, model sigma.Model, handle sigma.DeferredResponseHandle, opts sigma.Options) (_ sigma.DeferredResponse, resultErr error) {
	defer func() { resultErr = redact.Error(resultErr) }()
	if err := validateDirectOpenAIDeferredModel(model); err != nil {
		return sigma.DeferredResponse{}, err
	}
	if err := validateDirectOpenAIDeferredHandle(model, handle); err != nil {
		return sigma.DeferredResponse{}, err
	}
	ctx, cancel := sigma.ContextWithRequestTimeout(ctx, opts)
	defer cancel()
	resolved := opts
	resp, err := p.doDeferred(ctx, model, opts, func(ctx context.Context) (*http.Request, error) {
		attempt, credential, err := p.base.resolveAuth(ctx, model, opts)
		if err != nil {
			return nil, err
		}
		endpoint, err := p.deferredEndpoint(model, handle.ID, "", attempt)
		if err != nil {
			return nil, err
		}
		resolved = attempt
		return p.newDeferredRequest(ctx, model, attempt, credential, http.MethodGet, endpoint, nil)
	})
	if err != nil {
		return sigma.DeferredResponse{}, err
	}
	return p.decodeDeferredResponse(ctx, resp, model, handle, resolved)
}

// CancelDeferred cancels one direct OpenAI Responses background request.
func (p *ResponsesProvider) CancelDeferred(ctx context.Context, model sigma.Model, handle sigma.DeferredResponseHandle, opts sigma.Options) (_ sigma.DeferredResponse, resultErr error) {
	defer func() { resultErr = redact.Error(resultErr) }()
	if err := validateDirectOpenAIDeferredModel(model); err != nil {
		return sigma.DeferredResponse{}, err
	}
	if err := validateDirectOpenAIDeferredHandle(model, handle); err != nil {
		return sigma.DeferredResponse{}, err
	}
	ctx, cancel := sigma.ContextWithRequestTimeout(ctx, opts)
	defer cancel()
	resolved := opts
	resp, err := p.doDeferred(ctx, model, opts, func(ctx context.Context) (*http.Request, error) {
		attempt, credential, err := p.base.resolveAuth(ctx, model, opts)
		if err != nil {
			return nil, err
		}
		endpoint, err := p.deferredEndpoint(model, handle.ID, "cancel", attempt)
		if err != nil {
			return nil, err
		}
		resolved = attempt
		return p.newDeferredRequest(ctx, model, attempt, credential, http.MethodPost, endpoint, nil)
	})
	if err != nil {
		return sigma.DeferredResponse{}, err
	}
	return p.decodeDeferredResponse(ctx, resp, model, handle, resolved)
}

func (p *ResponsesProvider) doDeferred(
	ctx context.Context,
	model sigma.Model,
	opts sigma.Options,
	request func(context.Context) (*http.Request, error),
) (*http.Response, error) {
	return sigma.DoHTTPWithRetry(
		ctx,
		p.base.httpClient(opts),
		opts,
		request,
		func(resp *http.Response) *sigma.ProviderError {
			return responsesResponseError(resp, model)
		},
		sigma.TextResponseDebugHTTPHook(ctx, opts, model.Provider, sigma.APIOpenAIResponses, model.ID),
	)
}

func (p *ResponsesProvider) newDeferredRequest(
	ctx context.Context,
	model sigma.Model,
	opts sigma.Options,
	credential sigma.Credential,
	method string,
	endpoint string,
	body []byte,
) (*http.Request, error) {
	httpReq, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", "sigma/openai-responses")
	if len(body) > 0 {
		httpReq.Header.Set("Content-Type", "application/json")
	}

	p.base.addAuthCredentialHeader(httpReq, model, credential)
	p.addProviderHeaders(httpReq, model, opts)
	for key, value := range p.base.headers {
		httpReq.Header.Set(key, value)
	}
	addOpenAICompatibleModelHeaders(httpReq, model)
	for key, value := range opts.Headers {
		httpReq.Header.Set(key, value)
	}
	sigma.ApplySuppressedHeaders(httpReq.Header, opts)
	if len(body) > 0 {
		if err := sigma.RunTextPayloadDebugHooks(ctx, opts, model.Provider, sigma.APIOpenAIResponses, model.ID, body, httpReq.Header); err != nil {
			return nil, err
		}
	}
	return httpReq, nil
}

func (p *ResponsesProvider) deferredEndpoint(model sigma.Model, responseID string, action string, opts sigma.Options) (string, error) {
	endpoint, err := p.endpoint(model, opts)
	if err != nil {
		return "", err
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("openai responses: invalid endpoint %q", endpoint)
	}
	path := strings.TrimSuffix(parsed.Path, "/") + "/" + responseID
	rawPath := strings.TrimSuffix(parsed.EscapedPath(), "/") + "/" + url.PathEscape(responseID)
	if action != "" {
		path += "/" + action
		rawPath += "/" + url.PathEscape(action)
	}
	parsed.Path = path
	parsed.RawPath = rawPath
	return parsed.String(), nil
}

func (p *ResponsesProvider) decodeDeferredResponse(
	ctx context.Context,
	resp *http.Response,
	model sigma.Model,
	handle sigma.DeferredResponseHandle,
	opts sigma.Options,
) (sigma.DeferredResponse, error) {
	deferred := sigma.DeferredResponse{Handle: handle}
	if resp == nil {
		return deferred, deferredProviderResponseError(model, "provider returned no HTTP response")
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return deferred, responsesResponseError(resp, model)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDeferredResponseBytes+1))
	if err != nil {
		return deferred, fmt.Errorf("openai responses: read deferred response: %w", err)
	}
	if len(body) > maxDeferredResponseBytes {
		return deferred, deferredProviderResponseError(model, "deferred response exceeds 64 MiB")
	}
	var response responsesResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return deferred, fmt.Errorf("openai responses: decode deferred response: %w", err)
	}
	if response.ID == "" {
		return deferred, deferredProviderResponseError(model, "response ID is missing")
	}
	if handle.ID != "" && response.ID != handle.ID {
		return deferred, deferredProviderResponseError(model, "response ID does not match the deferred handle")
	}
	if handle.ID == "" {
		handle.Provider = model.Provider
		handle.Model = model.ID
		handle.API = model.API
		handle.ID = response.ID
		deferred.Handle = handle
	}
	if response.Store != nil && !*response.Store {
		// A later poll may omit store. Keep the downgrade on the returned
		// handle without modifying metadata owned by the caller.
		metadata := make(map[string]any, len(handle.ProviderMetadata)+1)
		maps.Copy(metadata, handle.ProviderMetadata)
		metadata[providertext.ResponsesStoredKey] = false
		deferred.Handle.ProviderMetadata = metadata
	}

	status, ok := normalizeDeferredResponseStatus(response.Status)
	if !ok {
		return deferred, deferredProviderResponseError(model, fmt.Sprintf("unsupported response status %q", response.Status))
	}
	deferred.Status = status
	if status == sigma.DeferredResponseQueued || status == sigma.DeferredResponseInProgress || status == sigma.DeferredResponseCancelled {
		return deferred, nil
	}

	streamOptions := deferredResponsesStreamOptions(deferred.Handle, opts)
	message, err := parseResponsesObject(ctx, response, model, streamOptions)
	if err != nil {
		message.StopReason = sigma.StopReasonError
	}
	deferred.Message = &message
	return deferred, err
}

func deferredHandle(model sigma.Model, responseID string, req sigma.Request, opts sigma.Options, payload map[string]any) (sigma.DeferredResponseHandle, error) {
	properties, err := responsesGrammarToolInputProperties(model, req, opts)
	if err != nil {
		return sigma.DeferredResponseHandle{}, err
	}
	metadata := map[string]any{providertext.ResponsesStoredKey: payload[providerOptionStore]}
	if len(properties) > 0 {
		copied := make(map[string]string, len(properties))
		for name, property := range properties {
			copied[name] = property
		}
		metadata[deferredGrammarToolPropertiesKey] = copied
	}
	if serviceTier, _ := payload["service_tier"].(string); serviceTier != "" {
		metadata[deferredRequestServiceTierKey] = serviceTier
	}
	return sigma.DeferredResponseHandle{
		Provider:         model.Provider,
		Model:            model.ID,
		API:              model.API,
		ID:               responseID,
		ProviderMetadata: metadata,
	}, nil
}

func deferredResponsesStreamOptions(handle sigma.DeferredResponseHandle, opts sigma.Options) responsesStreamOptions {
	options := responsesStreamOptions{
		storedItems:           providertext.ResponsesStored(handle.ProviderMetadata, true),
		requestServiceTier:    openAIRequestServiceTier(opts),
		applyServiceTierCosts: true,
	}
	if value, ok := handle.ProviderMetadata[deferredRequestServiceTierKey].(string); ok {
		options.requestServiceTier = value
	}
	options.grammarToolInputProperties = deferredGrammarToolProperties(handle.ProviderMetadata[deferredGrammarToolPropertiesKey])
	return options
}

func deferredGrammarToolProperties(value any) map[string]string {
	switch properties := value.(type) {
	case map[string]string:
		copied := make(map[string]string, len(properties))
		for name, property := range properties {
			copied[name] = property
		}
		return copied
	case map[string]any:
		copied := make(map[string]string, len(properties))
		for name, value := range properties {
			property, ok := value.(string)
			if ok {
				copied[name] = property
			}
		}
		return copied
	default:
		return nil
	}
}

func normalizeDeferredResponseStatus(status string) (sigma.DeferredResponseStatus, bool) {
	switch status {
	case "queued":
		return sigma.DeferredResponseQueued, true
	case "in_progress":
		return sigma.DeferredResponseInProgress, true
	case "completed":
		return sigma.DeferredResponseCompleted, true
	case "incomplete":
		return sigma.DeferredResponseIncomplete, true
	case "failed":
		return sigma.DeferredResponseFailed, true
	case "cancelled":
		return sigma.DeferredResponseCancelled, true
	default:
		return "", false
	}
}

func validateDirectOpenAIDeferredModel(model sigma.Model) error {
	if model.Provider == sigma.ProviderOpenAI && model.API == sigma.APIOpenAIResponses {
		return nil
	}
	return &sigma.Error{
		Code:     sigma.ErrorUnsupported,
		Message:  "deferred responses require a direct OpenAI Responses model",
		Provider: model.Provider,
		Model:    model.ID,
	}
}

func validateDirectOpenAIDeferredHandle(model sigma.Model, handle sigma.DeferredResponseHandle) error {
	if handle.Provider == model.Provider && handle.Model == model.ID && handle.API == model.API && handle.ID != "" {
		return nil
	}
	return &sigma.Error{
		Code:     sigma.ErrorInvalidOptions,
		Message:  "deferred response handle does not match the direct OpenAI Responses model",
		Provider: model.Provider,
		Model:    model.ID,
		Err:      sigma.ErrInvalidOptions,
	}
}

func deferredProviderResponseError(model sigma.Model, message string) error {
	return &sigma.Error{
		Code:     sigma.ErrorProviderResponse,
		Message:  "openai responses: " + message,
		Provider: model.Provider,
		Model:    model.ID,
		Err:      sigma.ErrProviderResponse,
	}
}
