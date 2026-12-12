// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package qwen_test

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
	"github.com/wintermi/sigma/provider/qwen"
)

type capturedRequest struct {
	Method  string
	Path    string
	Headers http.Header
	Body    []byte
}

func TestRegistersReportOpenAICompletionsAPI(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		provider sigma.ProviderID
		register func(*sigma.Registry) error
	}{
		{name: "international", provider: sigma.ProviderQwenTokenPlan, register: func(registry *sigma.Registry) error {
			return qwen.Register(registry)
		}},
		{name: "individual", provider: sigma.ProviderQwenTokenPlanIndividual, register: func(registry *sigma.Registry) error {
			return qwen.RegisterIndividual(registry)
		}},
		{name: "china", provider: sigma.ProviderQwenTokenPlanCN, register: func(registry *sigma.Registry) error {
			return qwen.RegisterCN(registry)
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			registry := sigma.NewRegistry()
			if err := tt.register(registry); err != nil {
				t.Fatalf("register returned error: %v", err)
			}
			if err := registry.RegisterModel(qwenTestModel(tt.provider)); err != nil {
				t.Fatalf("RegisterModel returned error: %v", err)
			}

			providers := registry.ListProviders()
			if got, want := providers[0].ID, tt.provider; got != want {
				t.Fatalf("provider ID = %q, want %q", got, want)
			}
			if got, want := providers[0].TextAPI, sigma.APIOpenAICompletions; got != want {
				t.Fatalf("provider API = %q, want %q", got, want)
			}
		})
	}
}

func TestCompleteUsesConfiguredOpenAICompatibleBaseURL(t *testing.T) {
	t.Parallel()

	requests := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captureRequest(t, requests, r)
		writeCompleted(t, w)
	}))
	t.Cleanup(server.Close)

	model := qwenTestModel(sigma.ProviderQwenTokenPlanIndividual)
	registry := sigma.NewRegistry()
	if err := qwen.RegisterIndividual(registry, qwen.WithBaseURL(server.URL+"/v1")); err != nil {
		t.Fatalf("RegisterIndividual returned error: %v", err)
	}
	if err := registry.RegisterModel(model); err != nil {
		t.Fatalf("RegisterModel returned error: %v", err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))

	final, err := client.Complete(
		context.Background(),
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.WithAPIKey("request-key"),
	)
	if err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}
	if got, want := final.Content[0].Text, "ok"; got != want {
		t.Fatalf("final text = %q, want %q", got, want)
	}

	request := receiveRequest(t, requests)
	if got, want := request.Method, http.MethodPost; got != want {
		t.Fatalf("method = %q, want %q", got, want)
	}
	if got, want := request.Path, "/v1/chat/completions"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	if got, want := request.Headers.Get("Authorization"), "Bearer request-key"; got != want {
		t.Fatalf("Authorization header = %q, want %q", got, want)
	}
}

func TestCompleteUsesRegionalDefaultBaseURLs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		provider sigma.ProviderID
		baseURL  string
		register func(*sigma.Registry, *http.Client) error
	}{
		{
			name:     "international",
			provider: sigma.ProviderQwenTokenPlan,
			baseURL:  qwen.DefaultBaseURL,
			register: func(registry *sigma.Registry, client *http.Client) error {
				return qwen.Register(registry, qwen.WithHTTPClient(client))
			},
		},
		{
			name:     "individual",
			provider: sigma.ProviderQwenTokenPlanIndividual,
			baseURL:  qwen.DefaultBaseURL,
			register: func(registry *sigma.Registry, client *http.Client) error {
				return qwen.RegisterIndividual(registry, qwen.WithHTTPClient(client))
			},
		},
		{
			name:     "china",
			provider: sigma.ProviderQwenTokenPlanCN,
			baseURL:  qwen.DefaultCNBaseURL,
			register: func(registry *sigma.Registry, client *http.Client) error {
				return qwen.RegisterCN(registry, qwen.WithHTTPClient(client))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var request *http.Request
			httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				request = r.Clone(r.Context())
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(completedStream)),
					Request:    r,
				}, nil
			})}
			registry := sigma.NewRegistry()
			if err := tt.register(registry, httpClient); err != nil {
				t.Fatalf("register returned error: %v", err)
			}
			model := qwenTestModel(tt.provider)
			if err := registry.RegisterModel(model); err != nil {
				t.Fatalf("RegisterModel returned error: %v", err)
			}

			final, err := sigma.NewClient(sigma.WithRegistry(registry)).Complete(
				context.Background(),
				model,
				sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
				sigma.WithAPIKey("request-key"),
			)
			if err != nil {
				t.Fatalf("Complete returned error: %v", err)
			}
			if got, want := final.Content[0].Text, "ok"; got != want {
				t.Fatalf("final text = %q, want %q", got, want)
			}
			if request == nil {
				t.Fatal("provider did not send a request")
			}
			if got, want := request.URL.String(), tt.baseURL+"/chat/completions"; got != want {
				t.Fatalf("request URL = %q, want %q", got, want)
			}
			if got, want := request.Header.Get("Authorization"), "Bearer request-key"; got != want {
				t.Fatalf("Authorization header = %q, want %q", got, want)
			}
		})
	}
}

func TestRegistersCatalogTokenPlanModels(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		provider sigma.ProviderID
		modelIDs []sigma.ModelID
		register func(*sigma.Registry) error
	}{
		{name: "international", provider: sigma.ProviderQwenTokenPlan, modelIDs: []sigma.ModelID{"qwen3.7-max", "qwen3.8-max"}, register: func(registry *sigma.Registry) error {
			return qwen.Register(registry)
		}},
		{name: "individual", provider: sigma.ProviderQwenTokenPlanIndividual, modelIDs: []sigma.ModelID{
			"deepseek-v4-flash-0731",
			"deepseek-v4-pro",
			"deepseek-v4-pro-0813",
			"glm-5.2",
			"qwen3.6-flash",
			"qwen3.7-max",
			"qwen3.7-plus",
			"qwen3.8-max",
		}, register: func(registry *sigma.Registry) error {
			return qwen.RegisterIndividual(registry)
		}},
		{name: "china", provider: sigma.ProviderQwenTokenPlanCN, modelIDs: []sigma.ModelID{"qwen3.7-max", "qwen3.8-max"}, register: func(registry *sigma.Registry) error {
			return qwen.RegisterCN(registry)
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			for _, modelID := range tt.modelIDs {
				model, ok := sigma.DefaultRegistry().Model(tt.provider, modelID)
				if !ok {
					t.Fatalf("default registry missing %s model %q", tt.provider, modelID)
				}
				registry := sigma.NewRegistry()
				if err := tt.register(registry); err != nil {
					t.Fatalf("register returned error: %v", err)
				}
				if err := registry.RegisterModel(model); err != nil {
					t.Fatalf("RegisterModel(%s, %s) returned error: %v", tt.provider, modelID, err)
				}
			}
		})
	}
}

func TestCompleteUsesQwenThinkingControls(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		provider   sigma.ProviderID
		modelID    sigma.ModelID
		level      sigma.ThinkingLevel
		wantEffort string
		register   func(*sigma.Registry) error
	}{
		{name: "explicit off", provider: sigma.ProviderQwenTokenPlan, modelID: "qwen3.8-max", level: sigma.ThinkingLevelOff, register: func(r *sigma.Registry) error { return qwen.Register(r) }},
		{name: "omitted level", provider: sigma.ProviderQwenTokenPlan, modelID: "qwen3.8-max", register: func(r *sigma.Registry) error { return qwen.Register(r) }},
		{name: "flash budget", provider: sigma.ProviderQwenTokenPlanIndividual, modelID: "qwen3.6-flash", level: sigma.ThinkingLevelMedium, register: func(r *sigma.Registry) error { return qwen.RegisterIndividual(r) }},
		{
			name:       "international qwen3.8 sends effort",
			provider:   sigma.ProviderQwenTokenPlan,
			modelID:    "qwen3.8-max",
			level:      sigma.ThinkingLevelXHigh,
			wantEffort: "xhigh",
			register: func(registry *sigma.Registry) error {
				return qwen.Register(registry)
			},
		},
		{
			name:       "china qwen3.8 sends effort",
			provider:   sigma.ProviderQwenTokenPlanCN,
			modelID:    "qwen3.8-max",
			level:      sigma.ThinkingLevelXHigh,
			wantEffort: "xhigh",
			register: func(registry *sigma.Registry) error {
				return qwen.RegisterCN(registry)
			},
		},
		{
			name:       "individual qwen3.8 sends effort",
			provider:   sigma.ProviderQwenTokenPlanIndividual,
			modelID:    "qwen3.8-max",
			level:      sigma.ThinkingLevelXHigh,
			wantEffort: "xhigh",
			register: func(registry *sigma.Registry) error {
				return qwen.RegisterIndividual(registry)
			},
		},
		{
			name:       "individual glm5.2 sends high effort",
			provider:   sigma.ProviderQwenTokenPlanIndividual,
			modelID:    "glm-5.2",
			level:      sigma.ThinkingLevelHigh,
			wantEffort: "high",
			register: func(registry *sigma.Registry) error {
				return qwen.RegisterIndividual(registry)
			},
		},
		{
			name:       "individual deepseek v4 pro 0813 sends high effort",
			provider:   sigma.ProviderQwenTokenPlanIndividual,
			modelID:    "deepseek-v4-pro-0813",
			level:      sigma.ThinkingLevelHigh,
			wantEffort: "high",
			register: func(registry *sigma.Registry) error {
				return qwen.RegisterIndividual(registry)
			},
		},
		{
			name:       "individual deepseek v4 pro 0813 sends max effort",
			provider:   sigma.ProviderQwenTokenPlanIndividual,
			modelID:    "deepseek-v4-pro-0813",
			level:      sigma.ThinkingLevel("max"),
			wantEffort: "max",
			register: func(registry *sigma.Registry) error {
				return qwen.RegisterIndividual(registry)
			},
		},
		{
			name:     "international qwen3.7 remains toggle only",
			provider: sigma.ProviderQwenTokenPlan,
			modelID:  "qwen3.7-max",
			level:    sigma.ThinkingLevelHigh,
			register: func(registry *sigma.Registry) error {
				return qwen.Register(registry)
			},
		},
		{
			name:     "china qwen3.7 remains toggle only",
			provider: sigma.ProviderQwenTokenPlanCN,
			modelID:  "qwen3.7-max",
			level:    sigma.ThinkingLevelHigh,
			register: func(registry *sigma.Registry) error {
				return qwen.RegisterCN(registry)
			},
		},
		{
			name:     "individual qwen3.7 remains toggle only",
			provider: sigma.ProviderQwenTokenPlanIndividual,
			modelID:  "qwen3.7-max",
			level:    sigma.ThinkingLevelHigh,
			register: func(registry *sigma.Registry) error {
				return qwen.RegisterIndividual(registry)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			requests := make(chan capturedRequest, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				captureRequest(t, requests, r)
				writeCompleted(t, w)
			}))
			t.Cleanup(server.Close)

			model, ok := sigma.DefaultRegistry().Model(tt.provider, tt.modelID)
			if !ok {
				t.Fatalf("default registry missing %s model %q", tt.provider, tt.modelID)
			}
			registry := sigma.NewRegistry()
			if err := tt.register(registry); err != nil {
				t.Fatalf("register returned error: %v", err)
			}
			if err := registry.RegisterModel(model); err != nil {
				t.Fatalf("RegisterModel returned error: %v", err)
			}

			if _, err := sigma.NewClient(sigma.WithRegistry(registry)).Complete(
				context.Background(),
				model,
				sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
				sigma.WithAPIKey("request-key"),
				sigma.WithReasoningLevel(tt.level),
				sigma.WithThinkingBudgetTokens(8192), sigma.WithMaxTokens(4096),
				sigma.WithProviderOption(tt.provider, "baseURL", server.URL+"/v1"),
			); err != nil {
				t.Fatalf("Complete returned error: %v", err)
			}

			var body map[string]any
			if err := json.Unmarshal(receiveRequest(t, requests).Body, &body); err != nil {
				t.Fatalf("decode request body: %v", err)
			}
			enabled := tt.level != "" && tt.level != sigma.ThinkingLevelOff
			if got := body["enable_thinking"]; got != enabled {
				t.Fatalf("enable_thinking = %#v, want %t", got, enabled)
			}
			if enabled && tt.wantEffort == "" {
				if body["thinking_budget"] != float64(3072) {
					t.Fatalf("expected bounded budget: %v", body)
				}
			} else if _, ok := body["thinking_budget"]; ok {
				t.Fatalf("unexpected budget: %v", body)
			}
			if tt.wantEffort == "" {
				if _, ok := body["reasoning_effort"]; ok {
					t.Fatalf("reasoning_effort = %#v, want absent", body["reasoning_effort"])
				}
			} else if got := body["reasoning_effort"]; got != tt.wantEffort {
				t.Fatalf("reasoning_effort = %#v, want %q", got, tt.wantEffort)
			}
			if _, ok := body["thinking"]; ok {
				t.Fatalf("thinking = %#v, want absent", body["thinking"])
			}
		})
	}
}

func TestRegistersRejectNilRegistry(t *testing.T) {
	t.Parallel()

	for _, register := range []func(*sigma.Registry) error{
		func(registry *sigma.Registry) error { return qwen.Register(registry) },
		func(registry *sigma.Registry) error { return qwen.RegisterIndividual(registry) },
		func(registry *sigma.Registry) error { return qwen.RegisterCN(registry) },
	} {
		if err := register(nil); err == nil {
			t.Fatal("register returned nil error")
		}
	}
}

func qwenTestModel(provider sigma.ProviderID) sigma.Model {
	return sigma.Model{
		ID:               "qwen3.7-max",
		Provider:         provider,
		API:              sigma.APIOpenAICompletions,
		Name:             "Qwen3.7 Max",
		SupportedInputs:  []sigma.ContentBlockType{sigma.ContentBlockText},
		SupportsTools:    true,
		SupportsThinking: true,
	}
}

func captureRequest(t *testing.T, requests chan<- capturedRequest, r *http.Request) {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("read request body: %v", err)
	}

	requests <- capturedRequest{
		Method:  r.Method,
		Path:    r.URL.Path,
		Headers: r.Header.Clone(),
		Body:    body,
	}
}

func receiveRequest(t *testing.T, requests <-chan capturedRequest) capturedRequest {
	t.Helper()

	select {
	case request := <-requests:
		return request
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for request")
		return capturedRequest{}
	}
}

func writeCompleted(t *testing.T, w http.ResponseWriter) {
	t.Helper()

	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, completedStream)
}

const completedStream = `data: {"id":"chatcmpl_test","model":"qwen3.7-max","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":null}]}

data: {"id":"chatcmpl_test","model":"qwen3.7-max","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: [DONE]

`

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}
