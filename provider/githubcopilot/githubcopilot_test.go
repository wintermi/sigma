// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package githubcopilot_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/provider/githubcopilot"
)

func TestCopilotCatalogRoutesByAPI(t *testing.T) {
	t.Parallel()

	requests := make(chan capturedRequest, 1)
	httpClient := githubCopilotOAuthTestClient(func(r *http.Request) *http.Response {
		captureRequest(t, requests, r)
		w := httptest.NewRecorder()
		switch r.URL.Path {
		case "/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n")
		case "/responses":
			writeResponsesCompleted(w)
		case "/v1/messages":
			writeAnthropicCompleted(w)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
		return w.Result()
	})
	registry := sigma.DefaultRegistry()
	if err := githubcopilot.Register(registry, githubcopilot.WithHTTPClient(httpClient), githubcopilot.WithHeader("X-Test", "gateway")); err != nil {
		t.Fatal(err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))
	paths := map[sigma.API]string{sigma.APIOpenAICompletions: "/chat/completions", sigma.APIOpenAIResponses: "/responses", sigma.APIAnthropicMessages: "/v1/messages"}
	for _, model := range registry.ListModels() {
		if model.Provider != sigma.ProviderGitHubCopilot {
			continue
		}
		ref := sigma.Model{ID: model.ID, Provider: model.Provider}
		answer, err := client.CompleteText(t.Context(), ref, "hello", sigma.WithAPIKey("fixture"))
		if err != nil || answer != "ok" {
			t.Fatalf("%s: got %q, %v", model.ID, answer, err)
		}
		req := receiveRequest(t, requests)
		if req.Path != paths[model.API] {
			t.Fatalf("%s: got %s for %s", model.ID, req.Path, model.API)
		}
		assertHeader(t, req.Headers, "Authorization", "Bearer fixture")
		assertHeader(t, req.Headers, "X-Initiator", "user")
		assertHeader(t, req.Headers, "X-Test", "gateway")
	}
}

func TestGeneratedFableUsesAnthropicMessagesWithReasoningAndCopilotHeaders(t *testing.T) {
	t.Parallel()

	requests := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captureRequest(t, requests, r)
		writeAnthropicCompleted(w)
	}))
	t.Cleanup(server.Close)

	registry := sigma.DefaultRegistry()
	model, ok := registry.Model(sigma.ProviderGitHubCopilot, "claude-fable-5")
	if !ok {
		t.Fatal("default registry missing GitHub Copilot Claude Fable 5 model")
	}
	if err := githubcopilot.RegisterAnthropic(registry, githubcopilot.WithAnthropicBaseURL(server.URL+"/v1")); err != nil {
		t.Fatalf("RegisterAnthropic returned error: %v", err)
	}

	client := sigma.NewClient(sigma.WithRegistry(registry))
	if _, err := client.Complete(
		context.Background(),
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserContent(sigma.Text("hi"), sigma.ImageBase64("image/png", "aGk="))}},
		sigma.WithAPIKey("copilot-token"),
		sigma.WithReasoningLevel(sigma.ThinkingLevelXHigh),
		sigma.WithProviderOption(sigma.ProviderGitHubCopilot, "baseURL", server.URL+"/v1"),
	); err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}

	request := receiveRequest(t, requests)
	if got, want := request.Path, "/v1/messages"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	assertHeader(t, request.Headers, "Authorization", "Bearer copilot-token")
	assertHeader(t, request.Headers, "User-Agent", "GitHubCopilotChat/0.35.0")
	assertHeader(t, request.Headers, "X-Initiator", "user")
	assertHeader(t, request.Headers, "Openai-Intent", "conversation-edits")
	assertHeader(t, request.Headers, "Copilot-Vision-Request", "true")

	var payload struct {
		Thinking struct {
			Type string `json:"type"`
		} `json:"thinking"`
		OutputConfig struct {
			Effort string `json:"effort"`
		} `json:"output_config"`
	}
	if err := json.Unmarshal(request.Body, &payload); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	if got, want := payload.Thinking.Type, "adaptive"; got != want {
		t.Fatalf("thinking type = %q, want %q", got, want)
	}
	if got, want := payload.OutputConfig.Effort, "xhigh"; got != want {
		t.Fatalf("output effort = %q, want %q", got, want)
	}
}

func TestResponsesWrapperSendsCopilotHeaders(t *testing.T) {
	t.Parallel()

	requests := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captureRequest(t, requests, r)
		writeResponsesCompleted(w)
	}))
	t.Cleanup(server.Close)

	model := copilotResponsesModel()
	registry := sigma.NewRegistry()
	if err := githubcopilot.RegisterResponses(registry, githubcopilot.WithBaseURL(server.URL)); err != nil {
		t.Fatalf("RegisterResponses returned error: %v", err)
	}
	registerModel(t, registry, model)

	client := sigma.NewClient(sigma.WithRegistry(registry))
	if _, err := client.Complete(
		context.Background(),
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.WithAPIKey("copilot-token"),
	); err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}

	request := receiveRequest(t, requests)
	if got, want := request.Path, "/responses"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	assertHeader(t, request.Headers, "Authorization", "Bearer copilot-token")
	assertHeader(t, request.Headers, "X-Initiator", "user")
	assertHeader(t, request.Headers, "Openai-Intent", "conversation-edits")
}

func TestAnthropicWrapperUsesBearerAuthAndCopilotHeaders(t *testing.T) {
	t.Parallel()

	requests := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captureRequest(t, requests, r)
		writeAnthropicCompleted(w)
	}))
	t.Cleanup(server.Close)

	registry := sigma.DefaultRegistry()
	model, ok := registry.Model(sigma.ProviderGitHubCopilot, "claude-opus-5.5")
	if !ok {
		t.Fatal("default registry missing GitHub Copilot Claude Opus 5.5 model")
	}
	if err := githubcopilot.RegisterAnthropic(registry, githubcopilot.WithAnthropicBaseURL(server.URL+"/v1")); err != nil {
		t.Fatalf("RegisterAnthropic returned error: %v", err)
	}

	client := sigma.NewClient(sigma.WithRegistry(registry))
	if _, err := client.Complete(
		context.Background(),
		model,
		sigma.Request{Messages: []sigma.Message{
			sigma.UserContent(sigma.Text("inspect"), sigma.ImageBase64("image/png", "aGk=")),
		}},
		sigma.WithAPIKey("copilot-token"),
		sigma.WithProviderOption(sigma.ProviderGitHubCopilot, "baseURL", server.URL+"/v1"),
	); err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}

	request := receiveRequest(t, requests)
	if got, want := request.Path, "/v1/messages"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	assertHeader(t, request.Headers, "Authorization", "Bearer copilot-token")
	assertHeader(t, request.Headers, "X-Api-Key", "")
	assertHeader(t, request.Headers, "X-Initiator", "user")
	assertHeader(t, request.Headers, "Openai-Intent", "conversation-edits")
	assertHeader(t, request.Headers, "Copilot-Vision-Request", "true")
}

func TestAnthropicWrapperOAuthCredentialOmitsClaudeCodeIdentity(t *testing.T) {
	t.Parallel()

	requests := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captureRequest(t, requests, r)
		writeAnthropicCompleted(w)
	}))
	t.Cleanup(server.Close)

	registry := sigma.DefaultRegistry()
	model, ok := registry.Model(sigma.ProviderGitHubCopilot, "claude-opus-5.5")
	if !ok {
		t.Fatal("default registry missing GitHub Copilot Claude Opus 5.5 model")
	}
	if err := githubcopilot.RegisterAnthropic(registry, githubcopilot.WithAnthropicBaseURL(server.URL+"/v1")); err != nil {
		t.Fatalf("RegisterAnthropic returned error: %v", err)
	}
	resolver := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{Type: sigma.CredentialTypeOAuthToken, Value: "copilot-oauth-token"}, nil
	})

	client := sigma.NewClient(sigma.WithRegistry(registry), sigma.WithAuthResolver(resolver))
	if _, err := client.Complete(
		context.Background(),
		model,
		sigma.Request{SystemPrompt: "Be brief.", Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.WithProviderOption(sigma.ProviderGitHubCopilot, "baseURL", server.URL+"/v1"),
	); err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}

	request := receiveRequest(t, requests)
	assertHeader(t, request.Headers, "Authorization", "Bearer copilot-oauth-token")
	assertHeader(t, request.Headers, "User-Agent", "GitHubCopilotChat/0.35.0")
	assertHeader(t, request.Headers, "X-App", "")
	if beta := request.Headers.Get("Anthropic-Beta"); strings.Contains(beta, "claude-code") || strings.Contains(beta, "oauth-") {
		t.Fatalf("Anthropic-Beta = %q, want no Claude Code betas", beta)
	}
	if strings.Contains(string(request.Body), "Claude Code") {
		t.Fatalf("request body contains Claude Code identity: %s", request.Body)
	}
}

func copilotResponsesModel() sigma.Model {
	return sigma.Model{
		ID:              "gpt-test",
		Provider:        sigma.ProviderGitHubCopilot,
		API:             sigma.APIOpenAIResponses,
		SupportedInputs: []sigma.ContentBlockType{sigma.ContentBlockText, sigma.ContentBlockImage},
	}
}

func registerModel(t *testing.T, registry *sigma.Registry, model sigma.Model) {
	t.Helper()

	if err := registry.RegisterModel(model); err != nil {
		t.Fatalf("RegisterModel returned error: %v", err)
	}
}

type capturedRequest struct {
	Path    string
	Headers http.Header
	Body    []byte
}

func captureRequest(t *testing.T, ch chan<- capturedRequest, r *http.Request) {
	t.Helper()

	body, _ := io.ReadAll(r.Body)
	ch <- capturedRequest{Path: r.URL.Path, Headers: r.Header.Clone(), Body: body}
}

func receiveRequest(t *testing.T, ch <-chan capturedRequest) capturedRequest {
	t.Helper()

	select {
	case request := <-ch:
		return request
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for request")
		return capturedRequest{}
	}
}

func assertHeader(t *testing.T, headers http.Header, key string, want string) {
	t.Helper()

	if got := headers.Get(key); got != want {
		t.Fatalf("%s header = %q, want %q", key, got, want)
	}
}

func writeResponsesCompleted(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, `data: {"type":"response.completed","response":{"id":"resp_test","model":"gpt-test","status":"completed","output":[{"type":"message","id":"msg_test","role":"assistant","content":[{"type":"output_text","id":"text_test","text":"ok"}]}]}}`+"\n\n")
}

func writeAnthropicCompleted(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, `data: {"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test","content":[]}}`+"\n\n")
	_, _ = io.WriteString(w, `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`+"\n\n")
	_, _ = io.WriteString(w, `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`+"\n\n")
	_, _ = io.WriteString(w, `data: {"type":"content_block_stop","index":0}`+"\n\n")
	_, _ = io.WriteString(w, `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":1,"output_tokens":1}}`+"\n\n")
	_, _ = io.WriteString(w, `data: {"type":"message_stop"}`+"\n\n")
}
