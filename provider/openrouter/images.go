// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openrouter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/base64data"
	"github.com/wintermi/sigma/internal/headerutil"
	"github.com/wintermi/sigma/internal/redact"
)

const (
	DefaultBaseURL = "https://openrouter.ai/api/v1"

	providerOptionBaseURL       = "base_url"
	providerOptionBaseURLCamel  = "baseURL"
	providerOptionEndpoint      = "endpoint"
	providerOptionImageEndpoint = "image_endpoint"
	providerOptionImageEndCamel = "imageEndpoint"
	providerOptionExtraBody     = "extra_body"
	providerOptionExtraBodyGo   = "extraBody"
)

// ImagesProvider adapts OpenRouter image-capable chat completions to sigma.
type ImagesProvider struct {
	baseURL string
	client  *http.Client
	headers map[string]string
}

// ImagesProviderOption configures an ImagesProvider.
type ImagesProviderOption func(*ImagesProvider)

// NewImagesProvider constructs an OpenRouter image provider.
func NewImagesProvider(opts ...ImagesProviderOption) *ImagesProvider {
	provider := &ImagesProvider{baseURL: DefaultBaseURL}
	for _, opt := range opts {
		if opt != nil {
			opt(provider)
		}
	}
	return provider
}

// WithImagesBaseURL configures the image provider base URL, for example an
// httptest server URL ending in /api/v1.
func WithImagesBaseURL(baseURL string) ImagesProviderOption {
	return func(provider *ImagesProvider) {
		provider.baseURL = strings.TrimRight(baseURL, "/")
	}
}

// WithImagesHTTPClient configures the image provider fallback HTTP client.
func WithImagesHTTPClient(client *http.Client) ImagesProviderOption {
	return func(provider *ImagesProvider) {
		provider.client = client
	}
}

// WithImagesHeader configures an image provider default request header.
func WithImagesHeader(key, value string) ImagesProviderOption {
	return WithImagesHeaders(map[string]string{key: value})
}

// WithImagesHeaders configures image provider default request headers.
func WithImagesHeaders(headers map[string]string) ImagesProviderOption {
	return func(provider *ImagesProvider) {
		provider.headers = headerutil.Merge(provider.headers, headers)
	}
}

// RegisterImages adds an OpenRouter image provider to registry.
func RegisterImages(registry *sigma.Registry, opts ...ImagesProviderOption) error {
	if registry == nil {
		return &sigma.Error{Code: sigma.ErrorUnsupported, Message: "registry is required"}
	}
	return registry.RegisterImageProvider(sigma.ProviderOpenRouter, NewImagesProvider(opts...))
}

// RegisterImagesDefault adds an OpenRouter image provider to sigma's default registry.
func RegisterImagesDefault(opts ...ImagesProviderOption) error {
	return sigma.RegisterDefaultImageProvider(sigma.ProviderOpenRouter, NewImagesProvider(opts...))
}

// API reports the OpenRouter image API surface.
func (p *ImagesProvider) API() sigma.ImageAPI {
	return sigma.ImageAPIOpenRouterImages
}

// Generate sends req to OpenRouter's /images or non-streaming /chat/completions
// image endpoint depending on the model's advertised endpoints and options.
func (p *ImagesProvider) Generate(ctx context.Context, model sigma.ImageModel, req sigma.ImageRequest, opts sigma.Options) (_ sigma.AssistantImages, resultErr error) {
	defer func() { resultErr = redact.Error(resultErr) }()
	ctx, cancel := sigma.ContextWithRequestTimeout(ctx, opts)
	defer cancel()
	model = effectiveImageModel(model, req)

	var isImagesEndpoint bool
	resp, err := sigma.DoHTTPWithRetry(
		ctx,
		p.httpClient(opts),
		opts,
		func(ctx context.Context) (*http.Request, error) {
			httpReq, usesImages, err := p.newRequest(ctx, model, req, opts)
			if err != nil {
				return nil, err
			}
			isImagesEndpoint = usesImages
			return httpReq, nil
		},
		func(resp *http.Response) *sigma.ProviderError {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			return providerError(resp, model, body, nil)
		},
		sigma.ImageResponseDebugHTTPHook(ctx, opts, model.Provider, sigma.ImageAPIOpenRouterImages, model.ID),
	)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return sigma.AssistantImages{Model: model.ID, Provider: model.Provider, StopReason: sigma.StopReasonAborted}, contextError(ctx, err)
		}
		return sigma.AssistantImages{Model: model.ID, Provider: model.Provider, StopReason: sigma.StopReasonError}, err
	}
	defer resp.Body.Close()

	respBody, err := readImageResponse(resp)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return sigma.AssistantImages{Model: model.ID, Provider: model.Provider, StopReason: sigma.StopReasonAborted}, contextError(ctx, err)
		}
		if errors.Is(err, errImageResponseTooLarge) {
			err = providerError(resp, model, nil, err)
		}
		return sigma.AssistantImages{Model: model.ID, Provider: model.Provider, StopReason: sigma.StopReasonError}, err
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return sigma.AssistantImages{Model: model.ID, Provider: model.Provider, StopReason: sigma.StopReasonError}, providerError(resp, model, respBody, nil)
	}

	if isImagesEndpoint {
		return decodeImagesEndpointResponse(respBody, model)
	}
	return decodeResponse(respBody, model)
}

const (
	maxImageResponseBytes    = 64 << 20
	maxPreallocImageResponse = 16 << 20
)

func readImageResponse(resp *http.Response) ([]byte, error) {
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return readBoundedBody(resp.Body, 8<<20, resp.ContentLength)
	}
	body, err := readBoundedBody(resp.Body, maxImageResponseBytes+1, resp.ContentLength)
	if err != nil {
		return nil, err
	}
	if len(body) > maxImageResponseBytes {
		return nil, errImageResponseTooLarge
	}
	return body, nil
}

func readBoundedBody(reader io.Reader, limit int64, contentLength int64) ([]byte, error) {
	var buf bytes.Buffer
	if contentLength > 0 {
		buf.Grow(int(min(contentLength, limit, maxPreallocImageResponse)))
	}
	if _, err := buf.ReadFrom(io.LimitReader(reader, limit)); err != nil {
		return nil, err //nolint:wrapcheck // Preserve underlying transport/context read errors identically to io.ReadAll.
	}
	return buf.Bytes(), nil
}

var errImageResponseTooLarge = errors.New("openrouter images: response exceeds 64 MiB limit")

func (p *ImagesProvider) newRequest(ctx context.Context, model sigma.ImageModel, req sigma.ImageRequest, opts sigma.Options) (*http.Request, bool, error) {
	model = effectiveImageModel(model, req)
	if opts.AuthResolver == nil {
		return nil, false, &sigma.Error{
			Code:     sigma.ErrorUnsupported,
			Message:  "openrouter images: auth resolver is required",
			Provider: model.Provider,
			Model:    model.ID,
		}
	}
	opts, credential, err := sigma.ResolveAuthForRequest(ctx, authModel(model), opts)
	if err != nil {
		return nil, false, fmt.Errorf("openrouter images: resolve auth: %w", err)
	}
	endpoint, isImagesEndpoint, err := p.endpoint(model, opts)
	if err != nil {
		return nil, false, err
	}
	var bodyMap map[string]any
	if isImagesEndpoint {
		bodyMap, err = imagesEndpointPayload(model, req, opts)
	} else {
		bodyMap, err = payload(model, req, opts)
	}
	if err != nil {
		return nil, false, err
	}
	body, err := json.Marshal(bodyMap)
	if err != nil {
		return nil, false, fmt.Errorf("openrouter images: encode request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, false, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", "sigma/openrouter-images")
	if credential.Value != "" {
		httpReq.Header.Set("Authorization", "Bearer "+credential.Value)
	}
	for key, value := range p.headers {
		httpReq.Header.Set(key, value)
	}
	for key, value := range opts.Headers {
		httpReq.Header.Set(key, value)
	}
	sigma.ApplySuppressedHeaders(httpReq.Header, opts)
	if err := sigma.RunImagePayloadDebugHooks(ctx, opts, model.Provider, sigma.ImageAPIOpenRouterImages, model.ID, body, httpReq.Header); err != nil {
		return nil, false, err
	}
	return httpReq, isImagesEndpoint, nil
}

func imagesEndpointPayload(model sigma.ImageModel, req sigma.ImageRequest, opts sigma.Options) (map[string]any, error) {
	var promptParts []string
	if text := strings.TrimSpace(req.Prompt); text != "" {
		promptParts = append(promptParts, text)
	}
	var inputReferences []map[string]any
	for _, input := range req.Inputs {
		switch input.Type {
		case sigma.ImageInputText:
			if text := strings.TrimSpace(input.Text); text != "" {
				promptParts = append(promptParts, text)
			}
		case sigma.ImageInputImage:
			imageURL, err := inputImageURL(input)
			if err != nil {
				return nil, err
			}
			inputReferences = append(inputReferences, map[string]any{
				"type": "image_url",
				"image_url": map[string]any{
					"url": imageURL,
				},
			})
		default:
			return nil, fmt.Errorf("openrouter images: unsupported input type %q", input.Type)
		}
	}
	prompt := strings.TrimSpace(strings.Join(promptParts, "\n\n"))
	if prompt == "" {
		return nil, fmt.Errorf("openrouter images: text prompt is required")
	}

	body := map[string]any{
		"model":           string(modelID(model, req)),
		"prompt":          prompt,
		"response_format": "b64_json",
	}
	options := providerOptions(opts)
	aspectRatio, resolution, quality, count := imagesEndpointParams(req, options)
	if aspectRatio != "" {
		body["aspect_ratio"] = aspectRatio
	}
	if resolution != "" {
		body["resolution"] = resolution
	}
	if quality != "" {
		body["quality"] = quality
	}
	if count > 0 {
		body["n"] = count
	}
	if len(inputReferences) > 0 {
		body["input_references"] = inputReferences
	}
	if len(opts.Metadata) > 0 {
		body["metadata"] = copyAnyMap(opts.Metadata)
	}
	if routing := routing(opts); len(routing) > 0 {
		body["provider"] = routing
	}
	for key, value := range extraBody(opts) {
		body[key] = value
	}
	return body, nil
}

func imagesEndpointParams(req sigma.ImageRequest, options map[string]any) (string, string, string, int) {
	var aspectRatio, resolution string
	if req.Size != "" {
		if mapped := aspectRatioForSize(req.Size); mapped != "" {
			aspectRatio = mapped
		} else {
			resolution = req.Size
		}
	}
	quality := req.Quality
	count := req.Count
	for _, key := range []string{"image_config", "imageConfig"} {
		cfg, ok := mapOption(options, key)
		if !ok {
			continue
		}
		if value, ok := stringOption(cfg, "aspect_ratio"); ok {
			aspectRatio = value
		}
		if value, ok := stringOption(cfg, "resolution"); ok {
			resolution = value
		} else if value, ok := stringOption(cfg, "image_size"); ok {
			resolution = value
		}
		if value, ok := stringOption(cfg, "quality"); ok {
			quality = value
		}
		if value, ok := intOption(cfg, "count"); ok && value > 0 {
			count = value
		}
		if value, ok := intOption(cfg, "n"); ok && value > 0 {
			count = value
		}
	}
	if value, ok := stringOption(options, "aspect_ratio"); ok {
		aspectRatio = value
	} else if value, ok := stringOption(options, "aspectRatio"); ok {
		aspectRatio = value
	}
	if value, ok := stringOption(options, "resolution"); ok {
		resolution = value
	}
	if value, ok := stringOption(options, "quality"); ok {
		quality = value
	}
	if value, ok := intOption(options, "count"); ok && value > 0 {
		count = value
	}
	if value, ok := intOption(options, "n"); ok && value > 0 {
		count = value
	}
	return aspectRatio, resolution, quality, count
}

func intOption(options map[string]any, key string) (int, bool) {
	value, ok := options[key]
	if !ok {
		return 0, false
	}
	switch v := value.(type) {
	case int:
		return v, true
	case int32:
		return int(v), true
	case int64:
		if v < math.MinInt || v > math.MaxInt {
			return 0, false
		}
		return int(v), true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v < float64(math.MinInt) || v >= float64(math.MaxInt) {
			return 0, false
		}
		return int(v), true
	case json.Number:
		n, err := v.Int64()
		if err != nil || n < math.MinInt || n > math.MaxInt {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}

func payload(model sigma.ImageModel, req sigma.ImageRequest, opts sigma.Options) (map[string]any, error) {
	content, err := content(req)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"model": string(modelID(model, req)),
		"messages": []map[string]any{{
			"role":    "user",
			"content": content,
		}},
		"modalities": modalities(model, opts),
		"stream":     false,
	}
	if len(opts.Metadata) > 0 {
		payload["metadata"] = copyAnyMap(opts.Metadata)
	}
	if config := imageConfig(req, providerOptions(opts)); len(config) > 0 {
		payload["image_config"] = config
	}
	if routing := routing(opts); len(routing) > 0 {
		payload["provider"] = routing
	}
	for key, value := range extraBody(opts) {
		payload[key] = value
	}
	return payload, nil
}

func effectiveImageModel(model sigma.ImageModel, req sigma.ImageRequest) sigma.ImageModel {
	if req.Model == "" || req.Model == model.ID {
		return model
	}
	if resolved, ok := sigma.GetImageModel(model.Provider, req.Model); ok {
		return resolved
	}
	return sigma.ImageModel{
		ID:       req.Model,
		Provider: model.Provider,
		API:      model.API,
	}
}

func modelID(model sigma.ImageModel, req sigma.ImageRequest) sigma.ModelID {
	if req.Model != "" {
		return req.Model
	}
	return model.ID
}

func content(req sigma.ImageRequest) (any, error) {
	if len(req.Inputs) == 0 {
		if req.Prompt == "" {
			return nil, fmt.Errorf("openrouter images: prompt or input content is required")
		}
		return req.Prompt, nil
	}
	parts := make([]map[string]any, 0, len(req.Inputs)+1)
	if req.Prompt != "" {
		parts = append(parts, map[string]any{"type": "text", "text": req.Prompt})
	}
	for _, input := range req.Inputs {
		switch input.Type {
		case sigma.ImageInputText:
			if input.Text == "" {
				continue
			}
			parts = append(parts, map[string]any{"type": "text", "text": input.Text})
		case sigma.ImageInputImage:
			imageURL, err := inputImageURL(input)
			if err != nil {
				return nil, err
			}
			parts = append(parts, map[string]any{
				"type": "image_url",
				"image_url": map[string]any{
					"url": imageURL,
				},
			})
		default:
			return nil, fmt.Errorf("openrouter images: unsupported input type %q", input.Type)
		}
	}
	switch len(parts) {
	case 0:
		return nil, fmt.Errorf("openrouter images: prompt or input content is required")
	case 1:
		if text, ok := parts[0]["text"].(string); ok {
			return text, nil
		}
	}
	return parts, nil
}

func inputImageURL(input sigma.ImageInput) (string, error) {
	switch input.Source {
	case sigma.ImageSourceURL:
		if input.URL == "" {
			return "", fmt.Errorf("openrouter images: image URL is required")
		}
		return input.URL, nil
	case sigma.ImageSourceBase64:
		if input.Data == "" {
			return "", fmt.Errorf("openrouter images: image data is required")
		}
		if err := base64data.Validate(input.Data); err != nil {
			return "", fmt.Errorf("openrouter images: image data must be base64: %w", err)
		}
		mimeType := input.MIMEType
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		return "data:" + mimeType + ";base64," + input.Data, nil
	default:
		return "", fmt.Errorf("openrouter images: unsupported image source %q", input.Source)
	}
}

func imageConfig(req sigma.ImageRequest, options map[string]any) map[string]any {
	config := make(map[string]any)
	if req.Size != "" {
		if aspectRatio := aspectRatioForSize(req.Size); aspectRatio != "" {
			config["aspect_ratio"] = aspectRatio
		} else {
			config["image_size"] = req.Size
		}
	}
	if req.Quality != "" {
		config["quality"] = req.Quality
	}
	if req.Count > 0 {
		config["count"] = req.Count
	}
	if value, ok := mapOption(options, "image_config"); ok {
		for key, item := range value {
			config[key] = item
		}
	}
	if value, ok := mapOption(options, "imageConfig"); ok {
		for key, item := range value {
			config[key] = item
		}
	}
	return config
}

func aspectRatioForSize(size string) string {
	switch size {
	case string(sigma.ImageSize1024x1024):
		return "1:1"
	case string(sigma.ImageSize1024x1536):
		return "2:3"
	case string(sigma.ImageSize1536x1024):
		return "3:2"
	default:
		return ""
	}
}

// modalities requests text output only from models that produce it; OpenRouter
// rejects text output for image-only models. Models without catalog output
// modalities keep the image-and-text default.
func modalities(model sigma.ImageModel, opts sigma.Options) []string {
	options := providerOptions(opts)
	if values, ok := stringSliceOption(options, "modalities"); ok && len(values) > 0 {
		return values
	}
	if outputs, ok := stringSliceOption(model.ProviderMetadata, "outputModalities"); ok && !slices.Contains(outputs, "text") {
		return []string{"image"}
	}
	return []string{"image", "text"}
}

func routing(opts sigma.Options) map[string]any {
	options := providerOptions(opts)
	if value, ok := mapOption(options, "provider"); ok {
		return value
	}
	if value, ok := mapOption(options, "routing"); ok {
		return value
	}
	return nil
}

func extraBody(opts sigma.Options) map[string]any {
	options := providerOptions(opts)
	if value, ok := mapOption(options, providerOptionExtraBody); ok {
		return value
	}
	if value, ok := mapOption(options, providerOptionExtraBodyGo); ok {
		return value
	}
	return nil
}

func providerOptions(opts sigma.Options) map[string]any {
	if len(opts.ProviderOptions) == 0 {
		return nil
	}
	if values := opts.ProviderOptions[sigma.ProviderOpenRouter]; len(values) > 0 {
		return values
	}
	return nil
}

func authModel(model sigma.ImageModel) sigma.Model {
	return sigma.Model{
		ID:               model.ID,
		Provider:         model.Provider,
		API:              sigma.API(model.API),
		Name:             model.Name,
		ProviderMetadata: copyAnyMap(model.ProviderMetadata),
	}
}

func (p *ImagesProvider) endpoint(model sigma.ImageModel, opts sigma.Options) (string, bool, error) {
	options := providerOptions(opts)
	if endpoint, ok := stringOption(options, providerOptionEndpoint); ok {
		parsed, err := url.Parse(endpoint)
		isImages := err == nil && isImagesEndpointPath(parsed.Path)
		return endpoint, isImages, nil
	}
	baseURL := p.baseURL
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	if value, ok := stringOption(options, providerOptionBaseURL); ok {
		baseURL = value
	} else if value, ok := stringOption(options, providerOptionBaseURLCamel); ok {
		baseURL = value
	}
	baseURL = strings.TrimRight(baseURL, "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", false, fmt.Errorf("openrouter images: invalid base URL %q", baseURL)
	}
	if usesImagesEndpoint(model, options) {
		return baseURL + "/images", true, nil
	}
	return baseURL + "/chat/completions", false, nil
}

func usesImagesEndpoint(model sigma.ImageModel, options map[string]any) bool {
	if value, ok := stringOption(options, providerOptionImageEndpoint); ok {
		return isImagesEndpointPath(value)
	}
	if value, ok := stringOption(options, providerOptionImageEndCamel); ok {
		return isImagesEndpointPath(value)
	}
	if value, ok := stringOption(model.ProviderMetadata, providerOptionImageEndCamel); ok {
		return isImagesEndpointPath(value)
	}
	if endpoints, ok := stringSliceOption(model.ProviderMetadata, "endpoints"); ok && len(endpoints) > 0 {
		hasImages := false
		hasChat := false
		for _, ep := range endpoints {
			if isImagesEndpointPath(ep) {
				hasImages = true
			}
			if isChatCompletionsEndpointPath(ep) {
				hasChat = true
			}
		}
		return hasImages && !hasChat
	}
	return false
}

func isImagesEndpointPath(path string) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(path), "/")
	return trimmed == "/images" || strings.HasSuffix(trimmed, "/images")
}

func isChatCompletionsEndpointPath(path string) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(path), "/")
	return trimmed == "/chat/completions" || strings.HasSuffix(trimmed, "/chat/completions")
}

func (p *ImagesProvider) httpClient(opts sigma.Options) *http.Client {
	if opts.HTTPClient != nil {
		return opts.HTTPClient
	}
	if p != nil && p.client != nil {
		return p.client
	}
	return http.DefaultClient
}

type chatResponse struct {
	ID       string          `json:"id"`
	Model    string          `json:"model"`
	Provider string          `json:"provider"`
	Choices  []imageChoice   `json:"choices"`
	Usage    json.RawMessage `json:"usage"`
	Error    *responseError  `json:"error"`
}

type imagesEndpointResponse struct {
	Created int64                `json:"created"`
	Model   string               `json:"model"`
	Data    []imagesEndpointItem `json:"data"`
	Usage   json.RawMessage      `json:"usage"`
	Error   *responseError       `json:"error"`
}

type imagesEndpointItem struct {
	B64JSON   string `json:"b64_json"`
	MediaType string `json:"media_type"`
}

type imageChoice struct {
	FinishReason string         `json:"finish_reason"`
	Message      imageMessage   `json:"message"`
	Error        *responseError `json:"error"`
}

type imageMessage struct {
	Content json.RawMessage `json:"content"`
	Images  []imagePart     `json:"images"`
}

type imagePart struct {
	Type     string `json:"type"`
	ImageURL struct {
		URL string `json:"url"`
	} `json:"image_url"`
	ImageURLCamel struct {
		URL string `json:"url"`
	} `json:"imageUrl"`
}

type responseError struct {
	Code    any    `json:"code"`
	Message string `json:"message"`
	Type    string `json:"type"`
}

type openAIUsage struct {
	PromptTokens        int `json:"prompt_tokens"`
	CompletionTokens    int `json:"completion_tokens"`
	TotalTokens         int `json:"total_tokens"`
	PromptTokensDetails struct {
		CachedTokens     int `json:"cached_tokens"`
		CacheWriteTokens int `json:"cache_write_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails struct {
		ReasoningTokens int  `json:"reasoning_tokens"`
		ImageTokens     *int `json:"image_tokens"`
	} `json:"completion_tokens_details"`
}

func decodeImagesEndpointResponse(body []byte, model sigma.ImageModel) (sigma.AssistantImages, error) {
	var decoded imagesEndpointResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return sigma.AssistantImages{Model: model.ID, Provider: model.Provider, StopReason: sigma.StopReasonError}, fmt.Errorf("openrouter images: decode response: %w", err)
	}
	billedModel := accountingImageModel(model, decoded.Model)
	usagePtr, costPtr := accountImageResponseUsage(billedModel, decoded.Usage)
	if decoded.Error != nil {
		return failedGeneration(billedModel, body, *decoded.Error, "", usagePtr, costPtr)
	}
	if len(decoded.Data) == 0 {
		return failedGeneration(billedModel, body, responseError{Message: "Provider returned no images"}, "", usagePtr, costPtr)
	}
	outputs := make([]sigma.ImageInput, 0, len(decoded.Data))
	for _, item := range decoded.Data {
		if item.B64JSON == "" {
			continue
		}
		if mimeType, data, ok := parseDataURL(item.B64JSON); ok {
			outputs = append(outputs, sigma.ImageOutputData(mimeType, data))
			continue
		}
		mediaType := strings.TrimSpace(item.MediaType)
		if mediaType == "" {
			return failedGeneration(billedModel, body, responseError{Message: "Provider returned an image without a media type"}, "", usagePtr, costPtr)
		}
		outputs = append(outputs, sigma.ImageOutputData(mediaType, item.B64JSON))
	}
	if len(outputs) == 0 {
		return failedGeneration(billedModel, body, responseError{Message: "Provider returned no inline image data"}, "", usagePtr, costPtr)
	}
	images := sigma.AssistantImages{
		Images:     outputs,
		StopReason: sigma.StopReasonEndTurn,
		Usage:      usagePtr,
		Cost:       costPtr,
		Model:      billedModel.ID,
		Provider:   billedModel.Provider,
	}
	if decoded.Created > 0 {
		images.ProviderMetadata = map[string]any{"created": decoded.Created}
	}
	return images, nil
}

func decodeResponse(body []byte, model sigma.ImageModel) (sigma.AssistantImages, error) {
	var decoded chatResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return sigma.AssistantImages{Model: model.ID, Provider: model.Provider, StopReason: sigma.StopReasonError}, fmt.Errorf("openrouter images: decode response: %w", err)
	}
	billedModel := accountingImageModel(model, decoded.Model)
	usagePtr, costPtr := accountImageResponseUsage(billedModel, decoded.Usage)
	// OpenRouter reports some failed generations in a 200 response.
	if decoded.Error != nil {
		return failedGeneration(billedModel, body, *decoded.Error, decoded.ID, usagePtr, costPtr)
	}
	if len(decoded.Choices) == 0 {
		return failedGeneration(billedModel, body, responseError{Message: "Provider returned no choices"}, decoded.ID, usagePtr, costPtr)
	}
	if choice := decoded.Choices[0]; choice.Error != nil {
		return failedGeneration(billedModel, body, *choice.Error, decoded.ID, usagePtr, costPtr)
	} else if choice.FinishReason == "error" {
		return failedGeneration(billedModel, body, responseError{Code: "error", Message: "Provider finish_reason: error"}, decoded.ID, usagePtr, costPtr)
	}

	images := sigma.AssistantImages{
		ResponseID: decoded.ID,
		Model:      billedModel.ID,
		Provider:   billedModel.Provider,
		Usage:      usagePtr,
		Cost:       costPtr,
		ProviderMetadata: map[string]any{
			"id": decoded.ID,
		},
	}
	if decoded.Provider != "" {
		images.ProviderMetadata["provider"] = decoded.Provider
	}
	if decoded.Model != "" {
		images.ProviderMetadata["model"] = decoded.Model
	}
	choice := decoded.Choices[0]
	images.StopReason = stopReason(choice.FinishReason)
	content, err := outputContent(choice.Message.Content)
	if err != nil {
		return sigma.AssistantImages{Model: images.Model, Provider: billedModel.Provider, StopReason: sigma.StopReasonError, Usage: usagePtr, Cost: costPtr}, err
	}
	images.Images = append(images.Images, content...)
	for _, image := range choice.Message.Images {
		output, err := outputImage(image)
		if err != nil {
			return sigma.AssistantImages{Model: images.Model, Provider: billedModel.Provider, StopReason: sigma.StopReasonError, Usage: usagePtr, Cost: costPtr}, err
		}
		images.Images = append(images.Images, output)
	}
	if images.StopReason == "" {
		images.StopReason = sigma.StopReasonEndTurn
	}
	// A content filter or token limit explains a missing image. Any other
	// finish, such as stop with only a refusal in text, did not produce the
	// image that was asked for.
	if !hasImage(images.Images) && (images.StopReason == sigma.StopReasonEndTurn || images.StopReason == sigma.StopReasonUnknown) {
		images.StopReason = sigma.StopReasonError
		return images, sigma.NewProviderError(billedModel.Provider, sigma.API(sigma.ImageAPIOpenRouterImages), billedModel.ID, http.StatusOK, "", 0, body, fmt.Errorf("openrouter images: response has no images: %w", sigma.ErrProviderResponse))
	}
	return images, nil
}

func accountingImageModel(requested sigma.ImageModel, reported string) sigma.ImageModel {
	if reported == "" || sigma.ModelID(reported) == requested.ID {
		return requested
	}
	if resolved, ok := sigma.GetImageModel(requested.Provider, sigma.ModelID(reported)); ok {
		return resolved
	}
	requested.ID = sigma.ModelID(reported)
	return requested
}

// failedGeneration reports a generation that failed inside a successful HTTP
// response. Errors reported inside a choice, or synthesized for a missing
// choice, are not in the top-level body fields NewProviderError reads, so
// their code and message are set from failure.
func failedGeneration(model sigma.ImageModel, body []byte, failure responseError, responseID string, usage *sigma.Usage, cost *sigma.Cost) (sigma.AssistantImages, error) {
	code := ""
	if failure.Code != nil {
		code = fmt.Sprint(failure.Code)
	}
	images := sigma.AssistantImages{
		ResponseID: responseID,
		Model:      model.ID,
		Provider:   model.Provider,
		StopReason: sigma.StopReasonError,
		Usage:      usage,
		Cost:       cost,
		Errors: []sigma.ImageError{{
			Code:    redact.String(code),
			Message: redact.String(failure.Message),
			ProviderMetadata: map[string]any{
				"type": redact.String(failure.Type),
			},
		}},
	}
	err := sigma.NewProviderError(model.Provider, sigma.API(sigma.ImageAPIOpenRouterImages), model.ID, http.StatusOK, "", 0, body, nil)
	if err.ProviderCode == "" {
		err.ProviderCode = redact.String(code)
	}
	if err.ProviderMessage == "" {
		err.ProviderMessage = redact.String(failure.Message)
	}
	return images, err
}

func accountImageResponseUsage(model sigma.ImageModel, raw json.RawMessage) (*sigma.Usage, *sigma.Cost) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var decoded openAIUsage
	if err := json.Unmarshal(trimmed, &decoded); err != nil {
		return nil, nil
	}
	var rawMap map[string]any
	_ = json.Unmarshal(trimmed, &rawMap)
	usage, cost := sigma.AccountImageUsage(model, decoded.sigmaUsage(), sigma.WithRawUsage(rawMap))
	return &usage, &cost
}

func hasImage(outputs []sigma.ImageInput) bool {
	for _, output := range outputs {
		if output.Type == sigma.ImageInputImage {
			return true
		}
	}
	return false
}

func outputContent(content json.RawMessage) ([]sigma.ImageInput, error) {
	trimmed := bytes.TrimSpace(content)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return nil, fmt.Errorf("openrouter images: decode output content: %w", err)
		}
		if text == "" {
			return nil, nil
		}
		return []sigma.ImageInput{sigma.ImageText(text)}, nil
	}

	var parts []contentPart
	if err := json.Unmarshal(trimmed, &parts); err != nil {
		return nil, fmt.Errorf("openrouter images: decode output content: %w", err)
	}
	out := make([]sigma.ImageInput, 0, len(parts))
	for _, part := range parts {
		switch part.Type {
		case "text", "output_text":
			if part.Text != "" {
				out = append(out, sigma.ImageText(part.Text))
			}
		case "image_url":
			image, err := outputImage(part.imagePart())
			if err != nil {
				return nil, err
			}
			out = append(out, image)
		default:
			return nil, fmt.Errorf("openrouter images: unsupported output content type %q", part.Type)
		}
	}
	return out, nil
}

type contentPart struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ImageURL struct {
		URL string `json:"url"`
	} `json:"image_url"`
	ImageURLCamel struct {
		URL string `json:"url"`
	} `json:"imageUrl"`
}

func (p contentPart) imagePart() imagePart {
	var out imagePart
	out.Type = p.Type
	out.ImageURL.URL = p.ImageURL.URL
	out.ImageURLCamel.URL = p.ImageURLCamel.URL
	return out
}

func parseDataURL(value string) (string, string, bool) {
	mimeType, data, ok := strings.Cut(value, ";base64,")
	if !ok || !strings.HasPrefix(mimeType, "data:") || data == "" {
		return "", "", false
	}
	mime := strings.TrimSpace(strings.TrimPrefix(mimeType, "data:"))
	if mime == "" {
		return "", "", false
	}
	return mime, data, true
}

func outputImage(part imagePart) (sigma.ImageInput, error) {
	imageURL := part.ImageURL.URL
	if imageURL == "" {
		imageURL = part.ImageURLCamel.URL
	}
	if imageURL == "" {
		return sigma.ImageInput{}, fmt.Errorf("openrouter images: image response is missing URL")
	}
	if mimeType, data, ok := parseDataURL(imageURL); ok {
		return sigma.ImageOutputData(mimeType, data), nil
	}
	return sigma.ImageOutputURL("", imageURL), nil
}

func (u openAIUsage) sigmaUsage() sigma.Usage {
	usage := sigma.Usage{
		InputTokens:           max(0, u.PromptTokens-u.PromptTokensDetails.CachedTokens-u.PromptTokensDetails.CacheWriteTokens),
		OutputTokens:          u.CompletionTokens,
		TotalTokens:           u.TotalTokens,
		CacheReadInputTokens:  u.PromptTokensDetails.CachedTokens,
		CacheWriteInputTokens: u.PromptTokensDetails.CacheWriteTokens,
		ThinkingTokens:        u.CompletionTokensDetails.ReasoningTokens,
	}
	if u.CompletionTokensDetails.ImageTokens != nil && *u.CompletionTokensDetails.ImageTokens >= 0 {
		imageTokens := *u.CompletionTokensDetails.ImageTokens
		usage.ImageOutputTokens = &imageTokens
	}
	return usage
}

func stopReason(reason string) sigma.StopReason {
	switch reason {
	case "", "stop":
		return sigma.StopReasonEndTurn
	case "length":
		return sigma.StopReasonMaxTokens
	case "content_filter":
		return sigma.StopReasonContentFilter
	case "tool_calls":
		return sigma.StopReasonToolCalls
	default:
		return sigma.StopReasonUnknown
	}
}

func providerError(resp *http.Response, model sigma.ImageModel, body []byte, err error) *sigma.ProviderError {
	return sigma.NewProviderError(
		model.Provider,
		sigma.API(sigma.ImageAPIOpenRouterImages),
		model.ID,
		resp.StatusCode,
		requestID(resp.Header),
		sigma.RetryAfter(resp.Header),
		body,
		err,
	)
}

func requestID(headers http.Header) string {
	for _, key := range []string{"x-request-id", "request-id", "openrouter-request-id"} {
		if value := headers.Get(key); value != "" {
			return value
		}
	}
	return ""
}

func contextError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return err
}

func mapOption(options map[string]any, key string) (map[string]any, bool) {
	value, ok := options[key]
	if !ok {
		return nil, false
	}
	values, ok := value.(map[string]any)
	return values, ok
}

func stringOption(options map[string]any, key string) (string, bool) {
	value, ok := options[key]
	if !ok {
		return "", false
	}
	text, ok := value.(string)
	return text, ok && text != ""
}

func stringSliceOption(options map[string]any, key string) ([]string, bool) {
	value, ok := options[key]
	if !ok {
		return nil, false
	}
	switch values := value.(type) {
	case []string:
		return values, true
	case []any:
		out := make([]string, 0, len(values))
		for _, value := range values {
			text, ok := value.(string)
			if !ok || text == "" {
				return nil, false
			}
			out = append(out, text)
		}
		return out, true
	default:
		return nil, false
	}
}

func copyAnyMap(values map[string]any) map[string]any {
	if len(values) == 0 {
		return nil
	}
	copied := make(map[string]any, len(values))
	for key, value := range values {
		copied[key] = value
	}
	return copied
}
