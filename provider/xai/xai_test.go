// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package xai_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/provider/xai"
)

func TestCompleteSendsGrok45ResponsesRequest(t *testing.T) {
	t.Parallel()

	requests := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captureRequest(t, requests, r)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, xaiResponsesCompletedEvent)
	}))
	t.Cleanup(server.Close)

	model := xaiResponsesTestModel()
	client := xaiResponsesTestClient(t, model, server.URL)
	if _, err := client.Complete(
		context.Background(),
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.WithAPIKey("xai-test-token"),
		sigma.WithSessionID("xai-session"),
		sigma.WithCacheRetention(sigma.CacheRetentionLong),
		sigma.WithReasoningLevel(sigma.ThinkingLevelMedium),
	); err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}

	request := receiveRequest(t, requests)
	if got, want := request.Path, "/responses"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	assertHeader(t, request.Headers, "Authorization", "Bearer xai-test-token")
	assertHeader(t, request.Headers, "session-id", "xai-session")
	assertJSONPath(t, request.Body, []string{"store"}, false)
	assertJSONPath(t, request.Body, []string{"prompt_cache_key"}, "xai-session")
	assertNoJSONPath(t, request.Body, []string{"prompt_cache_retention"})
	assertJSONPath(t, request.Body, []string{"reasoning", "effort"}, "medium")
	assertJSONPath(t, request.Body, []string{"include"}, []any{"reasoning.encrypted_content"})
}

func TestCompleteSendsGrok46XHighResponsesRequest(t *testing.T) {
	t.Parallel()

	requests := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captureRequest(t, requests, r)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, xaiResponsesCompletedEvent)
	}))
	t.Cleanup(server.Close)

	model := generatedXAIResponsesModel(t, "grok-4.6")
	model.ProviderMetadata["baseURL"] = server.URL
	client := xaiResponsesTestClient(t, model, server.URL)
	if _, err := client.Complete(
		context.Background(),
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.WithAPIKey("xai-test-token"),
		sigma.WithSessionID("xai-46-session"),
		sigma.WithCacheRetention(sigma.CacheRetentionLong),
		sigma.WithReasoningLevel(sigma.ThinkingLevelXHigh),
	); err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}

	request := receiveRequest(t, requests)
	if got, want := request.Path, "/responses"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	assertJSONPath(t, request.Body, []string{"model"}, "grok-4.6")
	assertJSONPath(t, request.Body, []string{"store"}, false)
	assertJSONPath(t, request.Body, []string{"prompt_cache_key"}, "xai-46-session")
	assertNoJSONPath(t, request.Body, []string{"prompt_cache_retention"})
	assertJSONPath(t, request.Body, []string{"reasoning", "effort"}, "xhigh")
	assertJSONPath(t, request.Body, []string{"include"}, []any{"reasoning.encrypted_content"})
}

func TestCompleteRejectsUnsupportedGrok46ReasoningBeforeDispatch(t *testing.T) {
	t.Parallel()

	dispatched := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		dispatched <- struct{}{}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, xaiResponsesCompletedEvent)
	}))
	t.Cleanup(server.Close)

	model := generatedXAIResponsesModel(t, "grok-4.6")
	model.ProviderMetadata["baseURL"] = server.URL
	client := xaiResponsesTestClient(t, model, server.URL)
	for _, level := range []sigma.ThinkingLevel{sigma.ThinkingLevelOff, sigma.ThinkingLevelMinimal} {
		_, err := client.Complete(
			context.Background(),
			model,
			sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
			sigma.WithAPIKey("xai-test-token"),
			sigma.WithReasoningLevel(level),
		)
		if !errors.Is(err, sigma.ErrInvalidOptions) {
			t.Fatalf("Complete with reasoning level %q error = %v, want ErrInvalidOptions", level, err)
		}
		select {
		case <-dispatched:
			t.Fatalf("reasoning level %q dispatched a request", level)
		default:
		}
	}
}

func TestCompleteStreamsTextWithXAIDefaults(t *testing.T) {
	t.Parallel()

	requests := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captureRequest(t, requests, r)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"id":"chatcmpl_xai","model":"grok-3","choices":[{"index":0,"delta":{"content":"Hello"},"finish_reason":null}]}`+"\n\n")
		_, _ = io.WriteString(w, `data: {"id":"chatcmpl_xai","model":"grok-3","choices":[{"index":0,"delta":{"content":" Grok"},"finish_reason":null}]}`+"\n\n")
		_, _ = io.WriteString(w, `data: {"id":"chatcmpl_xai","model":"grok-3","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}}`+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)

	model := xaiTestModel()
	client := xaiTestClient(t, model, server.URL, xai.WithHeader("X-Provider", "provider"))
	final, err := client.Complete(
		context.Background(),
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.WithAPIKey("request-key"),
		sigma.WithHeader("X-Custom", "custom"),
		sigma.WithReasoningLevel(sigma.ThinkingLevelHigh),
	)
	if err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}
	if got, want := final.Content[0].Text, "Hello Grok"; got != want {
		t.Fatalf("final text = %q, want %q", got, want)
	}
	if final.Usage == nil || final.Usage.InputTokens != 7 || final.Usage.OutputTokens != 3 {
		t.Fatalf("final usage = %#v, want input/output usage", final.Usage)
	}
	if final.Cost == nil || final.Cost.TotalCost == 0 {
		t.Fatalf("final cost = %#v, want populated cost", final.Cost)
	}

	request := receiveRequest(t, requests)
	if got, want := request.Method, http.MethodPost; got != want {
		t.Fatalf("method = %q, want %q", got, want)
	}
	if got, want := request.Path, "/chat/completions"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	assertHeader(t, request.Headers, "Authorization", "Bearer request-key")
	assertHeader(t, request.Headers, "X-Provider", "provider")
	assertHeader(t, request.Headers, "X-Custom", "custom")
	assertJSONPath(t, request.Body, []string{"stream_options", "include_usage"}, true)
	assertNoJSONPath(t, request.Body, []string{"reasoning_effort"})
}

func TestProviderErrorIsTypedRedactedAndDetectsContextOverflow(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"This model's maximum prompt length is 131072 but the request contains 200000 tokens"}}`)
	}))
	t.Cleanup(server.Close)

	model := xaiTestModel()
	client := xaiTestClient(t, model, server.URL)
	final, err := client.Complete(
		context.Background(),
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.WithAPIKey("xai-secret-key"),
	)
	if err == nil {
		t.Fatal("Complete returned nil error")
	}
	if !errors.Is(err, sigma.ErrProviderResponse) {
		t.Fatalf("error = %v, want ErrProviderResponse", err)
	}
	if !errors.Is(err, sigma.ErrContextOverflow) {
		t.Fatalf("error = %v, want ErrContextOverflow", err)
	}
	if strings.Contains(err.Error(), "xai-secret-key") {
		t.Fatalf("error leaked request API key: %v", err)
	}
	if got, want := final.StopReason, sigma.StopReasonError; got != want {
		t.Fatalf("stop reason = %q, want %q", got, want)
	}
}

func xaiTestClient(t *testing.T, model sigma.Model, baseURL string, opts ...xai.ProviderOption) *sigma.Client {
	t.Helper()

	registry := sigma.NewRegistry()
	providerOpts := append([]xai.ProviderOption{xai.WithBaseURL(baseURL)}, opts...)
	if err := registry.RegisterTextProvider(sigma.ProviderXAI, xai.NewProvider(providerOpts...)); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	if err := registry.RegisterModel(model); err != nil {
		t.Fatalf("RegisterModel returned error: %v", err)
	}
	resolver := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{Type: sigma.CredentialTypeAPIKey, Value: "resolved-key"}, nil
	})
	return sigma.NewClient(sigma.WithRegistry(registry), sigma.WithAuthResolver(resolver))
}

func xaiResponsesTestClient(t *testing.T, model sigma.Model, baseURL string, opts ...xai.ProviderOption) *sigma.Client {
	t.Helper()

	registry := sigma.NewRegistry()
	providerOpts := append([]xai.ProviderOption{xai.WithBaseURL(baseURL)}, opts...)
	if err := xai.RegisterResponses(registry, providerOpts...); err != nil {
		t.Fatalf("RegisterResponses returned error: %v", err)
	}
	if err := registry.RegisterModel(model); err != nil {
		t.Fatalf("RegisterModel returned error: %v", err)
	}
	resolver := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{Type: sigma.CredentialTypeAPIKey, Value: "resolved-key"}, nil
	})
	return sigma.NewClient(sigma.WithRegistry(registry), sigma.WithAuthResolver(resolver))
}

func generatedXAIResponsesModel(t *testing.T, id sigma.ModelID) sigma.Model {
	t.Helper()

	model, ok := sigma.DefaultRegistry().Model(sigma.ProviderXAI, id)
	if !ok {
		t.Fatalf("generated registry missing xAI model %s", id)
	}
	return model
}

func xaiTestModel() sigma.Model {
	return sigma.Model{
		ID:                   "grok-3",
		Provider:             sigma.ProviderXAI,
		API:                  sigma.APIOpenAICompletions,
		SupportedInputs:      []sigma.ContentBlockType{sigma.ContentBlockText},
		SupportsTools:        true,
		SupportsThinking:     true,
		InputCostPerMillion:  3,
		OutputCostPerMillion: 15,
	}
}

func xaiResponsesTestModel() sigma.Model {
	return sigma.Model{
		ID:                           "grok-4.5",
		Provider:                     sigma.ProviderXAI,
		API:                          sigma.APIOpenAIResponses,
		SupportedInputs:              []sigma.ContentBlockType{sigma.ContentBlockText, sigma.ContentBlockImage},
		SupportsTools:                true,
		SupportsThinking:             true,
		ThinkingLevels:               []sigma.ThinkingLevel{sigma.ThinkingLevelLow, sigma.ThinkingLevelMedium, sigma.ThinkingLevelHigh},
		UnsupportedThinkingLevels:    []sigma.ThinkingLevel{sigma.ThinkingLevelOff},
		InputCostPerMillion:          2,
		OutputCostPerMillion:         6,
		CacheReadInputCostPerMillion: 0.5,
		OpenAIResponsesCompat: &sigma.OpenAIResponsesCompat{
			SupportsLongCacheRetention: sigma.OpenAICompatUnsupported,
		},
	}
}

const xaiResponsesCompletedEvent = `data: {"type":"response.completed","response":{"id":"resp_xai","model":"grok-4.5","status":"completed","output":[{"type":"message","id":"msg_xai","role":"assistant","content":[{"type":"output_text","id":"text_xai","text":"ok"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}

`

type capturedRequest struct {
	Method  string
	Path    string
	Headers http.Header
	Body    []byte
}

func captureRequest(t *testing.T, ch chan<- capturedRequest, r *http.Request) {
	t.Helper()

	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("ReadAll request body returned error: %v", err)
	}
	select {
	case ch <- capturedRequest{
		Method:  r.Method,
		Path:    r.URL.Path,
		Headers: r.Header.Clone(),
		Body:    body,
	}:
	case <-time.After(time.Second):
		t.Fatal("timed out capturing request")
	}
}

func receiveRequest(t *testing.T, ch <-chan capturedRequest) capturedRequest {
	t.Helper()

	select {
	case request := <-ch:
		return request
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for request")
		return capturedRequest{}
	}
}

func assertHeader(t *testing.T, headers http.Header, key string, want string) {
	t.Helper()

	if got := headers.Get(key); got != want {
		t.Fatalf("header %s = %q, want %q", key, got, want)
	}
}

func assertNoJSONPath(t *testing.T, data []byte, path []string) {
	t.Helper()

	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("Unmarshal request body returned error: %v", err)
	}
	for _, key := range path {
		object, ok := value.(map[string]any)
		if !ok {
			return
		}
		next, ok := object[key]
		if !ok {
			return
		}
		value = next
	}
	t.Fatalf("json path %v exists with value %#v", path, value)
}

func assertJSONPath(t *testing.T, data []byte, path []string, want any) {
	t.Helper()

	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("Unmarshal request body returned error: %v", err)
	}
	for _, key := range path {
		object, ok := value.(map[string]any)
		if !ok {
			t.Fatalf("json path %v stopped at non-object %#v", path, value)
		}
		next, ok := object[key]
		if !ok {
			t.Fatalf("json path %v missing key %q", path, key)
		}
		value = next
	}
	if !reflect.DeepEqual(value, want) {
		t.Fatalf("json path %v = %#v, want %#v", path, value, want)
	}
}

func TestRejectMismatchedCatalogAPI(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("mismatched adapter reached transport")
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(server.Close)
	catalog := sigma.DefaultRegistry()
	if err := xai.Register(catalog, xai.WithBaseURL(server.URL)); err != nil {
		t.Fatal(err)
	}
	model, ok := catalog.Model(sigma.ProviderXAI, "grok-4.5")
	if !ok || model.API != sigma.APIOpenAIResponses {
		t.Fatal("missing Responses model")
	}
	client := sigma.NewClient(sigma.WithRegistry(catalog))
	for _, selected := range []sigma.Model{model, {Provider: model.Provider, ID: model.ID}} {
		_, err := client.Complete(t.Context(), selected, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}, sigma.WithAPIKey("fixture"))
		if !errors.Is(err, sigma.ErrInvalidOptions) {
			t.Fatalf("unexpected dispatch error %v", err)
		}
	}
	registry := sigma.NewRegistry()
	if err := xai.Register(registry); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterModel(model); err == nil {
		t.Fatal("accepted mismatch with adapter registered first")
	}
}
