// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openrouter_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/provider/openrouter"
)

func TestGenerateImagesRoutesImagesOnlyModelsToImagesEndpoint(t *testing.T) {
	t.Parallel()

	for _, id := range []sigma.ModelID{
		"black-forest-labs/flux.2-pro",
		"bytedance-seed/seedream-5-0-pro",
		"recraft/recraft-v4.1",
		"openai/gpt-image-2",
	} {
		t.Run(string(id), func(t *testing.T) {
			t.Parallel()

			catalogModel, ok := sigma.GetImageModel(sigma.ProviderOpenRouter, id)
			if !ok {
				t.Fatalf("missing generated OpenRouter image model %s", id)
			}

			requests := make(chan capturedRequest, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				captureRequest(t, requests, r)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{
					"created": 1790885807,
					"data": [
						{"b64_json": "ZmFrZS1wbmc=", "media_type": "image/png"},
						{"b64_json": "data:image/webp;base64,ZmFrZS13ZWJw"}
					],
					"usage": {
						"prompt_tokens": 12,
						"completion_tokens": 4175,
						"total_tokens": 4187,
						"cost": 0.041
					}
				}`)
			}))
			t.Cleanup(server.Close)

			registry := sigma.NewRegistry()
			if err := registry.RegisterImageProvider(sigma.ProviderOpenRouter, openrouter.NewImagesProvider(openrouter.WithImagesBaseURL(server.URL))); err != nil {
				t.Fatal(err)
			}
			model := catalogModel
			model.ProviderMetadata = cloneMetadataWithoutBaseURL(model.ProviderMetadata)
			if err := registry.RegisterImageModel(model); err != nil {
				t.Fatal(err)
			}
			client := sigma.NewClient(sigma.WithRegistry(registry))

			result, err := client.GenerateImages(
				context.Background(),
				model,
				sigma.ImageRequest{
					Prompt: "Generate a dog",
					Inputs: []sigma.ImageInput{
						sigma.ImageText("Warm lighting"),
						sigma.ImageData("image/jpeg", "aW5wdXQ="),
					},
					Size: "2K",
				},
				sigma.WithImageAPIKey("key"),
				sigma.WithImageProviderOptions(sigma.ProviderOpenRouter, map[string]any{
					"image_config": map[string]any{"aspect_ratio": "16:9"},
					"provider":     map[string]any{"data_collection": "deny"},
				}),
			)
			if err != nil {
				t.Fatalf("GenerateImages returned error: %v", err)
			}
			if result.StopReason != sigma.StopReasonEndTurn {
				t.Fatalf("stop reason = %q, want end-turn", result.StopReason)
			}
			wantImages := []sigma.ImageInput{
				sigma.ImageOutputData("image/png", "ZmFrZS1wbmc="),
				sigma.ImageOutputData("image/webp", "ZmFrZS13ZWJw"),
			}
			if !reflect.DeepEqual(result.Images, wantImages) {
				t.Fatalf("images = %#v, want %#v", result.Images, wantImages)
			}
			if result.Usage == nil || result.Usage.InputTokens != 12 || result.Usage.OutputTokens != 4175 || result.Usage.TotalTokens != 4187 {
				t.Fatalf("usage = %#v, want 12/4175/4187", result.Usage)
			}
			if result.Usage.ImageOutputTokens != nil {
				t.Fatalf("ImageOutputTokens = %v, want nil when provider omits split", result.Usage.ImageOutputTokens)
			}
			if result.Cost == nil || result.Cost.ProviderReportedCost == nil || math.Abs(*result.Cost.ProviderReportedCost-0.041) > 1e-12 {
				t.Fatalf("cost = %#v, want provider reported cost 0.041", result.Cost)
			}

			req := receiveRequest(t, requests)
			if req.Path != "/images" {
				t.Fatalf("request path = %q, want /images", req.Path)
			}
			var payload map[string]any
			if err := json.Unmarshal(req.Body, &payload); err != nil {
				t.Fatal(err)
			}
			if got := payload["model"]; got != string(id) {
				t.Fatalf("model = %v, want %s", got, id)
			}
			if got := payload["prompt"]; got != "Generate a dog\n\nWarm lighting" {
				t.Fatalf("prompt = %q, want joined prompt", got)
			}
			if got := payload["response_format"]; got != "b64_json" {
				t.Fatalf("response_format = %v, want b64_json", got)
			}
			if got := payload["aspect_ratio"]; got != "16:9" {
				t.Fatalf("aspect_ratio = %v, want 16:9", got)
			}
			if got := payload["resolution"]; got != "2K" {
				t.Fatalf("resolution = %v, want 2K", got)
			}
			refs, ok := payload["input_references"].([]any)
			if !ok || len(refs) != 1 {
				t.Fatalf("input_references = %#v, want 1 reference", payload["input_references"])
			}
			if _, hasMessages := payload["messages"]; hasMessages {
				t.Fatalf("/images payload unexpectedly included messages: %#v", payload)
			}
		})
	}
}

func TestGenerateImagesDualEndpointModelUsesChatCompletions(t *testing.T) {
	t.Parallel()

	requests := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captureRequest(t, requests, r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"images":[{"type":"image_url","image_url":{"url":"data:image/png;base64,aW1hZ2U="}}]}}]}`)
	}))
	t.Cleanup(server.Close)

	model := openRouterImageModel()
	model.ID = "custom/dual-endpoint"
	model.ProviderMetadata = map[string]any{
		"endpoints": []string{"/api/v1/images", "/api/v1/chat/completions"},
	}
	registry := sigma.NewRegistry()
	if err := registry.RegisterImageProvider(sigma.ProviderOpenRouter, openrouter.NewImagesProvider(openrouter.WithImagesBaseURL(server.URL))); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterImageModel(model); err != nil {
		t.Fatal(err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))
	if _, err := client.GenerateImages(context.Background(), model, sigma.ImageRequest{Prompt: "a cat"}, sigma.WithImageAPIKey("key")); err != nil {
		t.Fatalf("GenerateImages returned error: %v", err)
	}
	if got := receiveRequest(t, requests).Path; got != "/chat/completions" {
		t.Fatalf("request path = %q, want /chat/completions when both endpoints are listed", got)
	}
}

func TestGenerateImagesEndpointErrorsAndMissingMediaType(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		body        string
		wantMessage string
	}{
		{
			name:        "empty data array",
			body:        `{"data":[]}`,
			wantMessage: "Provider returned no images",
		},
		{
			name:        "missing media type rejects whole response",
			body:        `{"created":1,"data":[{"b64_json":"ZmFrZS1wbmc=","media_type":"image/png"},{"b64_json":"ZmFrZS1wbmc="}]}`,
			wantMessage: "Provider returned an image without a media type",
		},
		{
			name:        "inline error body",
			body:        `{"error":{"code":422,"message":"Resolution not supported"},"usage":{"prompt_tokens":5,"completion_tokens":0,"cost":0}}`,
			wantMessage: "Resolution not supported",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tt.body)
			}))
			t.Cleanup(server.Close)

			model := openRouterImageModel()
			model.ID = "black-forest-labs/flux.2-pro"
			model.ProviderMetadata = map[string]any{"endpoints": []string{"/api/v1/images"}}

			registry := sigma.NewRegistry()
			if err := registry.RegisterImageProvider(sigma.ProviderOpenRouter, openrouter.NewImagesProvider(openrouter.WithImagesBaseURL(server.URL))); err != nil {
				t.Fatal(err)
			}
			if err := registry.RegisterImageModel(model); err != nil {
				t.Fatal(err)
			}
			client := sigma.NewClient(sigma.WithRegistry(registry))
			result, err := client.GenerateImages(context.Background(), model, sigma.ImageRequest{Prompt: "a compass"}, sigma.WithImageAPIKey("key"))
			if !errors.Is(err, sigma.ErrProviderResponse) {
				t.Fatalf("error = %v, want ErrProviderResponse", err)
			}
			if result.StopReason != sigma.StopReasonError {
				t.Fatalf("stop reason = %q, want error", result.StopReason)
			}
			if len(result.Images) != 0 {
				t.Fatalf("images = %#v, want empty on failure", result.Images)
			}
			var providerErr *sigma.ProviderError
			if !errors.As(err, &providerErr) || providerErr.ProviderMessage != tt.wantMessage {
				t.Fatalf("provider error = %#v, want message %q", providerErr, tt.wantMessage)
			}
		})
	}
}

func TestGenerateImagesEndpointRequiresTextPrompt(t *testing.T) {
	t.Parallel()

	var called bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	t.Cleanup(server.Close)

	model := openRouterImageModel()
	model.ID = "black-forest-labs/flux.2-pro"
	model.ProviderMetadata = map[string]any{"endpoints": []string{"/api/v1/images"}}

	registry := sigma.NewRegistry()
	if err := registry.RegisterImageProvider(sigma.ProviderOpenRouter, openrouter.NewImagesProvider(openrouter.WithImagesBaseURL(server.URL))); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterImageModel(model); err != nil {
		t.Fatal(err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))
	_, err := client.GenerateImages(
		context.Background(),
		model,
		sigma.ImageRequest{Inputs: []sigma.ImageInput{sigma.ImageData("image/png", "aW1hZ2U=")}},
		sigma.WithImageAPIKey("key"),
	)
	if err == nil || !strings.Contains(err.Error(), "text prompt is required") {
		t.Fatalf("error = %v, want text prompt is required", err)
	}
	if called {
		t.Fatal("server was called without a text prompt")
	}
}

func TestGenerateImagesAccountsImageOutputPricingAndReportedCost(t *testing.T) {
	t.Parallel()

	t.Run("split image_tokens priced at ImageOutputCostPerMillion", func(t *testing.T) {
		t.Parallel()

		catalogModel, ok := sigma.GetImageModel(sigma.ProviderOpenRouter, "google/gemini-3-pro-image")
		if !ok {
			t.Fatal("missing google/gemini-3-pro-image in catalog")
		}
		if catalogModel.ImageOutputCostPerMillion != 120 {
			t.Fatalf("ImageOutputCostPerMillion = %v, want 120", catalogModel.ImageOutputCostPerMillion)
		}

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"id": "gen-split-1",
				"choices": [{
					"finish_reason": "stop",
					"message": {
						"content": null,
						"images": [{"type": "image_url", "image_url": {"url": "data:image/png;base64,aW1hZ2U="}}]
					}
				}],
				"usage": {
					"prompt_tokens": 15,
					"completion_tokens": 2290,
					"completion_tokens_details": {"reasoning_tokens": 1000, "image_tokens": 1120}
				}
			}`)
		}))
		t.Cleanup(server.Close)

		registry := sigma.NewRegistry()
		if err := registry.RegisterImageProvider(sigma.ProviderOpenRouter, openrouter.NewImagesProvider(openrouter.WithImagesBaseURL(server.URL))); err != nil {
			t.Fatal(err)
		}
		model := catalogModel
		model.ProviderMetadata = cloneMetadataWithoutBaseURL(model.ProviderMetadata)
		if err := registry.RegisterImageModel(model); err != nil {
			t.Fatal(err)
		}
		client := sigma.NewClient(sigma.WithRegistry(registry))

		result, err := client.GenerateImages(context.Background(), model, sigma.ImageRequest{Prompt: "a compass"}, sigma.WithImageAPIKey("key"))
		if err != nil {
			t.Fatalf("GenerateImages returned error: %v", err)
		}
		if result.Usage == nil || result.Usage.ImageOutputTokens == nil || *result.Usage.ImageOutputTokens != 1120 {
			t.Fatalf("usage = %#v, want ImageOutputTokens=1120", result.Usage)
		}
		wantOutput := (1120*120 + 1170*12) / 1_000_000.0
		if result.Cost == nil || math.Abs(result.Cost.OutputCost-wantOutput) > 1e-12 {
			t.Fatalf("cost = %#v, want OutputCost %.12f", result.Cost, wantOutput)
		}
		if result.Cost.ProviderReportedCost != nil {
			t.Fatalf("ProviderReportedCost = %v, want nil when omitted", result.Cost.ProviderReportedCost)
		}
	})

	t.Run("preserves reported zero cost on finish_reason error", func(t *testing.T) {
		t.Parallel()

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"id": "gen-err-zero",
				"usage": {
					"prompt_tokens": 12,
					"completion_tokens": 556,
					"cost": 0,
					"is_byok": false
				},
				"choices": [{
					"finish_reason": "error",
					"message": {"role": "assistant", "content": null}
				}]
			}`)
		}))
		t.Cleanup(server.Close)

		client := openRouterTestClient(t, server.URL)
		result, err := client.GenerateImages(context.Background(), openRouterImageModel(), sigma.ImageRequest{Prompt: "a compass"})
		if !errors.Is(err, sigma.ErrProviderResponse) {
			t.Fatalf("error = %v, want ErrProviderResponse", err)
		}
		if result.ResponseID != "gen-err-zero" {
			t.Fatalf("ResponseID = %q, want gen-err-zero", result.ResponseID)
		}
		if result.Cost == nil || result.Cost.ProviderReportedCost == nil || *result.Cost.ProviderReportedCost != 0 {
			t.Fatalf("cost = %#v, want ProviderReportedCost == 0", result.Cost)
		}
	})
}

func TestGenerateImagesUsesEffectiveRequestModelForRoutingAndPricing(t *testing.T) {
	t.Parallel()

	t.Run("Flux model overridden with Gemini routes to chat completions and uses Gemini pricing", func(t *testing.T) {
		t.Parallel()

		fluxModel, ok := sigma.GetImageModel(sigma.ProviderOpenRouter, "black-forest-labs/flux.2-pro")
		if !ok {
			t.Fatal("missing black-forest-labs/flux.2-pro in catalog")
		}

		requests := make(chan capturedRequest, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captureRequest(t, requests, r)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"id": "gen-override-1",
				"choices": [{
					"finish_reason": "stop",
					"message": {
						"content": null,
						"images": [{"type": "image_url", "image_url": {"url": "data:image/png;base64,aW1hZ2U="}}]
					}
				}],
				"usage": {
					"prompt_tokens": 15,
					"completion_tokens": 2290,
					"completion_tokens_details": {"image_tokens": 1120}
				}
			}`)
		}))
		t.Cleanup(server.Close)

		registry := sigma.NewRegistry()
		if err := registry.RegisterImageProvider(sigma.ProviderOpenRouter, openrouter.NewImagesProvider(openrouter.WithImagesBaseURL(server.URL))); err != nil {
			t.Fatal(err)
		}
		if err := registry.RegisterImageModel(fluxModel); err != nil {
			t.Fatal(err)
		}
		client := sigma.NewClient(sigma.WithRegistry(registry))

		result, err := client.GenerateImages(
			context.Background(),
			fluxModel,
			sigma.ImageRequest{
				Model:  "google/gemini-3-pro-image",
				Prompt: "a lighthouse",
			},
			sigma.WithImageAPIKey("key"),
		)
		if err != nil {
			t.Fatalf("GenerateImages returned error: %v", err)
		}
		req := receiveRequest(t, requests)
		if req.Path != "/chat/completions" {
			t.Fatalf("request path = %q, want /chat/completions for overridden Gemini model", req.Path)
		}
		if result.Model != "google/gemini-3-pro-image" {
			t.Fatalf("result.Model = %q, want google/gemini-3-pro-image", result.Model)
		}
		if result.Usage == nil || result.Usage.Model != "google/gemini-3-pro-image" {
			t.Fatalf("usage = %#v, want usage.Model google/gemini-3-pro-image", result.Usage)
		}
		wantOutput := (1120*120 + 1170*12) / 1_000_000.0
		if result.Cost == nil || math.Abs(result.Cost.OutputCost-wantOutput) > 1e-12 {
			t.Fatalf("cost = %#v, want Gemini OutputCost %.12f", result.Cost, wantOutput)
		}
	})

	t.Run("Gemini model overridden with Flux routes to /images without inheriting Gemini pricing", func(t *testing.T) {
		t.Parallel()

		geminiModel, ok := sigma.GetImageModel(sigma.ProviderOpenRouter, "google/gemini-3-pro-image")
		if !ok {
			t.Fatal("missing google/gemini-3-pro-image in catalog")
		}

		requests := make(chan capturedRequest, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captureRequest(t, requests, r)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"created": 1790885807,
				"data": [{"b64_json": "ZmFrZS1wbmc=", "media_type": "image/png"}],
				"usage": {"prompt_tokens": 10, "completion_tokens": 1000, "total_tokens": 1010}
			}`)
		}))
		t.Cleanup(server.Close)

		registry := sigma.NewRegistry()
		if err := registry.RegisterImageProvider(sigma.ProviderOpenRouter, openrouter.NewImagesProvider(openrouter.WithImagesBaseURL(server.URL))); err != nil {
			t.Fatal(err)
		}
		if err := registry.RegisterImageModel(geminiModel); err != nil {
			t.Fatal(err)
		}
		client := sigma.NewClient(sigma.WithRegistry(registry))

		result, err := client.GenerateImages(
			context.Background(),
			geminiModel,
			sigma.ImageRequest{
				Model:  "black-forest-labs/flux.2-pro",
				Prompt: "a lighthouse",
			},
			sigma.WithImageAPIKey("key"),
		)
		if err != nil {
			t.Fatalf("GenerateImages returned error: %v", err)
		}
		req := receiveRequest(t, requests)
		if req.Path != "/images" {
			t.Fatalf("request path = %q, want /images for overridden Flux model", req.Path)
		}
		if result.Model != "black-forest-labs/flux.2-pro" {
			t.Fatalf("result.Model = %q, want black-forest-labs/flux.2-pro", result.Model)
		}
		if result.Cost == nil || result.Cost.TotalCost != 0 {
			t.Fatalf("cost = %#v, want zero estimated cost for Flux instead of Gemini rates", result.Cost)
		}
	})

	t.Run("failed generation on overridden model stamps effective model ID", func(t *testing.T) {
		t.Parallel()

		fluxModel, ok := sigma.GetImageModel(sigma.ProviderOpenRouter, "black-forest-labs/flux.2-pro")
		if !ok {
			t.Fatal("missing black-forest-labs/flux.2-pro in catalog")
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"id": "gen-override-err",
				"error": {"code": 400, "message": "Content blocked"},
				"usage": {"prompt_tokens": 10, "completion_tokens": 0, "cost": 0}
			}`)
		}))
		t.Cleanup(server.Close)

		registry := sigma.NewRegistry()
		if err := registry.RegisterImageProvider(sigma.ProviderOpenRouter, openrouter.NewImagesProvider(openrouter.WithImagesBaseURL(server.URL))); err != nil {
			t.Fatal(err)
		}
		if err := registry.RegisterImageModel(fluxModel); err != nil {
			t.Fatal(err)
		}
		client := sigma.NewClient(sigma.WithRegistry(registry))

		result, err := client.GenerateImages(
			context.Background(),
			fluxModel,
			sigma.ImageRequest{
				Model:  "google/gemini-3-pro-image",
				Prompt: "a lighthouse",
			},
			sigma.WithImageAPIKey("key"),
		)
		if !errors.Is(err, sigma.ErrProviderResponse) {
			t.Fatalf("error = %v, want ErrProviderResponse", err)
		}
		if result.Model != "google/gemini-3-pro-image" {
			t.Fatalf("result.Model = %q, want effective google/gemini-3-pro-image", result.Model)
		}
		if result.Usage == nil || result.Usage.Model != "google/gemini-3-pro-image" {
			t.Fatalf("usage = %#v, want effective google/gemini-3-pro-image", result.Usage)
		}
	})
}

func TestGenerateImagesEndpointForwardsCountAndQuality(t *testing.T) {
	t.Parallel()

	requests := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captureRequest(t, requests, r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{
			"created": 1790885807,
			"data": [
				{"b64_json": "ZmFrZS1wbmc=", "media_type": "image/png"},
				{"b64_json": "ZmFrZS1wbmc=", "media_type": "image/png"}
			]
		}`)
	}))
	t.Cleanup(server.Close)

	model, ok := sigma.GetImageModel(sigma.ProviderOpenRouter, "openai/gpt-image-2")
	if !ok {
		t.Fatal("missing openai/gpt-image-2 in catalog")
	}
	registry := sigma.NewRegistry()
	if err := registry.RegisterImageProvider(sigma.ProviderOpenRouter, openrouter.NewImagesProvider(openrouter.WithImagesBaseURL(server.URL))); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterImageModel(model); err != nil {
		t.Fatal(err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))
	if _, err := client.GenerateImages(
		context.Background(),
		model,
		sigma.ImageRequest{
			Prompt:  "a storefront at dusk",
			Quality: string(sigma.ImageQualityHigh),
			Count:   2,
		},
		sigma.WithImageAPIKey("key"),
	); err != nil {
		t.Fatalf("GenerateImages returned error: %v", err)
	}

	req := receiveRequest(t, requests)
	if req.Path != "/images" {
		t.Fatalf("path = %q, want /images", req.Path)
	}
	var payload map[string]any
	if err := json.Unmarshal(req.Body, &payload); err != nil {
		t.Fatal(err)
	}
	if got := payload["n"]; got != float64(2) {
		t.Fatalf("n = %#v, want 2", got)
	}
	if got := payload["quality"]; got != "high" {
		t.Fatalf("quality = %#v, want \"high\"", got)
	}

	t.Run("provider option count accepts json.Number and ignores fractional floats", func(t *testing.T) {
		t.Parallel()

		for _, tt := range []struct {
			name  string
			opt   any
			wantN any
		}{
			{name: "json.Number", opt: json.Number("3"), wantN: float64(3)},
			{name: "whole float64", opt: float64(4), wantN: float64(4)},
			{name: "fractional float64 ignored", opt: 2.7, wantN: nil},
			{name: "NaN ignored", opt: math.NaN(), wantN: nil},
		} {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				reqs := make(chan capturedRequest, 1)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					captureRequest(t, reqs, r)
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"created":1,"data":[{"b64_json":"ZmFrZS1wbmc=","media_type":"image/png"}]}`)
				}))
				t.Cleanup(srv.Close)

				reg := sigma.NewRegistry()
				if err := reg.RegisterImageProvider(sigma.ProviderOpenRouter, openrouter.NewImagesProvider(openrouter.WithImagesBaseURL(srv.URL))); err != nil {
					t.Fatal(err)
				}
				if err := reg.RegisterImageModel(model); err != nil {
					t.Fatal(err)
				}
				c := sigma.NewClient(sigma.WithRegistry(reg))
				if _, err := c.GenerateImages(
					context.Background(),
					model,
					sigma.ImageRequest{Prompt: "a storefront"},
					sigma.WithImageAPIKey("key"),
					sigma.WithImageProviderOption(sigma.ProviderOpenRouter, "n", tt.opt),
				); err != nil {
					t.Fatalf("GenerateImages returned error: %v", err)
				}
				var body map[string]any
				if err := json.Unmarshal(receiveRequest(t, reqs).Body, &body); err != nil {
					t.Fatal(err)
				}
				if got := body["n"]; got != tt.wantN {
					t.Fatalf("n = %#v, want %#v", got, tt.wantN)
				}
			})
		}
	})
}

func TestGenerateAndStreamImagesResolveClientRegistryOverrides(t *testing.T) {
	t.Parallel()

	t.Run("custom /images model in client registry routes to /images and uses custom pricing", func(t *testing.T) {
		t.Parallel()

		for _, streamMode := range []bool{false, true} {
			name := "generate"
			if streamMode {
				name = "stream"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				requests := make(chan capturedRequest, 1)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					captureRequest(t, requests, r)
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{
						"created": 1790885807,
						"data": [{"b64_json": "ZmFrZS1wbmc=", "media_type": "image/png"}],
						"usage": {"prompt_tokens": 1000, "completion_tokens": 2000, "total_tokens": 3000}
					}`)
				}))
				t.Cleanup(server.Close)

				baseModel, ok := sigma.GetImageModel(sigma.ProviderOpenRouter, "google/gemini-3-pro-image")
				if !ok {
					t.Fatal("missing google/gemini-3-pro-image in catalog")
				}
				baseModel.ProviderMetadata = cloneMetadataWithoutBaseURL(baseModel.ProviderMetadata)

				customModel := openRouterImageModel()
				customModel.ID = "custom/images-only-model"
				customModel.InputCostPerMillion = 10
				customModel.OutputCostPerMillion = 50
				customModel.ProviderMetadata = map[string]any{
					"endpoints": []string{"/api/v1/images"},
				}

				registry := sigma.NewRegistry()
				if err := registry.RegisterImageProvider(sigma.ProviderOpenRouter, openrouter.NewImagesProvider(openrouter.WithImagesBaseURL(server.URL))); err != nil {
					t.Fatal(err)
				}
				if err := registry.RegisterImageModel(baseModel); err != nil {
					t.Fatal(err)
				}
				if err := registry.RegisterImageModel(customModel); err != nil {
					t.Fatal(err)
				}
				client := sigma.NewClient(sigma.WithRegistry(registry))
				req := sigma.ImageRequest{Model: customModel.ID, Prompt: "a lantern"}

				var (
					result sigma.AssistantImages
					err    error
				)
				if streamMode {
					result, err = sigma.CollectImages(context.Background(), client.StreamImages(context.Background(), baseModel, req, sigma.WithImageAPIKey("key")))
				} else {
					result, err = client.GenerateImages(context.Background(), baseModel, req, sigma.WithImageAPIKey("key"))
				}
				if err != nil {
					t.Fatalf("call returned error: %v", err)
				}
				if got := receiveRequest(t, requests).Path; got != "/images" {
					t.Fatalf("request path = %q, want /images", got)
				}
				if result.Model != customModel.ID {
					t.Fatalf("result.Model = %q, want %q", result.Model, customModel.ID)
				}
				if result.Usage == nil || result.Usage.Model != customModel.ID {
					t.Fatalf("usage = %#v, want model %q", result.Usage, customModel.ID)
				}
				wantTotal := 0.01 + 0.10 // 1000 * $10/M + 2000 * $50/M
				if result.Cost == nil || math.Abs(result.Cost.TotalCost-wantTotal) > 1e-12 {
					t.Fatalf("cost = %#v, want total %.6f", result.Cost, wantTotal)
				}
			})
		}
	})

	t.Run("built-in model rate override in client registry takes precedence over catalog", func(t *testing.T) {
		t.Parallel()

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"id": "gen-override-rate",
				"model": "google/gemini-3-pro-image",
				"choices": [{
					"finish_reason": "stop",
					"message": {
						"content": null,
						"images": [{"type": "image_url", "image_url": {"url": "data:image/png;base64,aW1hZ2U="}}]
					}
				}],
				"usage": {
					"prompt_tokens": 1000,
					"completion_tokens": 1000,
					"total_tokens": 2000,
					"completion_tokens_details": {"image_tokens": 1000}
				}
			}`)
		}))
		t.Cleanup(server.Close)

		fluxModel, ok := sigma.GetImageModel(sigma.ProviderOpenRouter, "black-forest-labs/flux.2-pro")
		if !ok {
			t.Fatal("missing black-forest-labs/flux.2-pro in catalog")
		}
		geminiOverride, ok := sigma.GetImageModel(sigma.ProviderOpenRouter, "google/gemini-3-pro-image")
		if !ok {
			t.Fatal("missing google/gemini-3-pro-image in catalog")
		}
		geminiOverride.ProviderMetadata = cloneMetadataWithoutBaseURL(geminiOverride.ProviderMetadata)
		geminiOverride.InputCostPerMillion = 5
		geminiOverride.ImageOutputCostPerMillion = 200

		registry := sigma.NewRegistry()
		if err := registry.RegisterImageProvider(sigma.ProviderOpenRouter, openrouter.NewImagesProvider(openrouter.WithImagesBaseURL(server.URL))); err != nil {
			t.Fatal(err)
		}
		if err := registry.RegisterImageModel(fluxModel); err != nil {
			t.Fatal(err)
		}
		if err := registry.RegisterImageModel(geminiOverride); err != nil {
			t.Fatal(err)
		}
		client := sigma.NewClient(sigma.WithRegistry(registry))

		result, err := client.GenerateImages(
			context.Background(),
			fluxModel,
			sigma.ImageRequest{Model: geminiOverride.ID, Prompt: "a mountain"},
			sigma.WithImageAPIKey("key"),
		)
		if err != nil {
			t.Fatalf("GenerateImages returned error: %v", err)
		}
		// 1000 * $5/M + 1000 * $200/M = 0.005 + 0.200 = 0.205 (catalog would be 0.002 + 0.120 = 0.122).
		wantTotal := 0.205
		if result.Cost == nil || math.Abs(result.Cost.TotalCost-wantTotal) > 1e-12 {
			t.Fatalf("cost = %#v, want client override total %.6f", result.Cost, wantTotal)
		}
	})
}

func TestGenerateImagesAccountsRoutedServingModelPricing(t *testing.T) {
	t.Parallel()

	t.Run("openrouter/auto routed to catalog image model bills against serving model", func(t *testing.T) {
		t.Parallel()

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"id": "gen-auto-routed",
				"model": "google/gemini-3-pro-image",
				"choices": [{
					"finish_reason": "stop",
					"message": {
						"content": null,
						"images": [{"type": "image_url", "image_url": {"url": "data:image/png;base64,aW1hZ2U="}}]
					}
				}],
				"usage": {
					"prompt_tokens": 500,
					"completion_tokens": 1100,
					"total_tokens": 1600,
					"completion_tokens_details": {"image_tokens": 1000}
				}
			}`)
		}))
		t.Cleanup(server.Close)

		autoModel := openRouterImageModel()
		autoModel.ID = "openrouter/auto"

		registry := sigma.NewRegistry()
		if err := registry.RegisterImageProvider(sigma.ProviderOpenRouter, openrouter.NewImagesProvider(openrouter.WithImagesBaseURL(server.URL))); err != nil {
			t.Fatal(err)
		}
		if err := registry.RegisterImageModel(autoModel); err != nil {
			t.Fatal(err)
		}
		client := sigma.NewClient(sigma.WithRegistry(registry))

		result, err := client.GenerateImages(
			context.Background(),
			autoModel,
			sigma.ImageRequest{Prompt: "a compass"},
			sigma.WithImageAPIKey("key"),
		)
		if err != nil {
			t.Fatalf("GenerateImages returned error: %v", err)
		}
		if result.Model != "google/gemini-3-pro-image" {
			t.Fatalf("result.Model = %q, want google/gemini-3-pro-image", result.Model)
		}
		if result.Usage == nil || result.Usage.Model != "google/gemini-3-pro-image" {
			t.Fatalf("usage = %#v, want model google/gemini-3-pro-image", result.Usage)
		}
		// 500 * $2/M + 100 * $12/M + 1000 * $120/M = 0.001 + 0.0012 + 0.12 = 0.1222
		wantTotal := 0.1222
		if result.Cost == nil || math.Abs(result.Cost.TotalCost-wantTotal) > 1e-12 {
			t.Fatalf("cost = %#v, want total %.6f", result.Cost, wantTotal)
		}
	})

	t.Run("unregistered reported snapshot ID retains requested model rates", func(t *testing.T) {
		t.Parallel()

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"id": "gen-snapshot-routed",
				"model": "google/gemini-3-pro-image-20261201",
				"choices": [{
					"finish_reason": "stop",
					"message": {
						"content": null,
						"images": [{"type": "image_url", "image_url": {"url": "data:image/png;base64,aW1hZ2U="}}]
					}
				}],
				"usage": {
					"prompt_tokens": 500,
					"completion_tokens": 1000,
					"total_tokens": 1500,
					"completion_tokens_details": {"image_tokens": 1000}
				}
			}`)
		}))
		t.Cleanup(server.Close)

		geminiModel, ok := sigma.GetImageModel(sigma.ProviderOpenRouter, "google/gemini-3-pro-image")
		if !ok {
			t.Fatal("missing google/gemini-3-pro-image in catalog")
		}
		geminiModel.ProviderMetadata = cloneMetadataWithoutBaseURL(geminiModel.ProviderMetadata)

		registry := sigma.NewRegistry()
		if err := registry.RegisterImageProvider(sigma.ProviderOpenRouter, openrouter.NewImagesProvider(openrouter.WithImagesBaseURL(server.URL))); err != nil {
			t.Fatal(err)
		}
		if err := registry.RegisterImageModel(geminiModel); err != nil {
			t.Fatal(err)
		}
		client := sigma.NewClient(sigma.WithRegistry(registry))

		result, err := client.GenerateImages(
			context.Background(),
			geminiModel,
			sigma.ImageRequest{Prompt: "a lighthouse"},
			sigma.WithImageAPIKey("key"),
		)
		if err != nil {
			t.Fatalf("GenerateImages returned error: %v", err)
		}
		if result.Model != "google/gemini-3-pro-image-20261201" {
			t.Fatalf("result.Model = %q, want google/gemini-3-pro-image-20261201", result.Model)
		}
		if result.Usage == nil || result.Usage.Model != "google/gemini-3-pro-image-20261201" {
			t.Fatalf("usage = %#v, want model google/gemini-3-pro-image-20261201", result.Usage)
		}
		// 500 * $2/M + 1000 * $120/M = 0.001 + 0.12 = 0.121
		wantTotal := 0.121
		if result.Cost == nil || math.Abs(result.Cost.TotalCost-wantTotal) > 1e-12 {
			t.Fatalf("cost = %#v, want fallback total %.6f", result.Cost, wantTotal)
		}
	})
}
