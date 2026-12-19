// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/sigmatest"
)

// Request options are built once per request and no longer copied at each
// step, so an option that writes into the maps it is given must still only
// change that request, never the client's defaults or a later request.
func TestRequestOptionWritesDoNotReachClientDefaults(t *testing.T) {
	t.Parallel()

	provider := sigmatest.NewFauxProvider(
		sigmatest.Script{Final: sigma.AssistantMessage{Content: []sigma.ContentBlock{sigma.Text("one")}}},
		sigmatest.Script{Final: sigma.AssistantMessage{Content: []sigma.ContentBlock{sigma.Text("two")}}},
	)
	registry, err := sigmatest.Registry(provider)
	if err != nil {
		t.Fatal(err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry), sigma.WithDefaultOptions(
		sigma.WithMetadataValue("default", true),
		sigma.WithProviderOption(sigmatest.ProviderID, "default", true),
	))
	writeInto := func(options *sigma.Options) {
		options.Metadata["leaked"] = true
		options.ProviderOptions[sigmatest.ProviderID]["leaked"] = true
	}
	req := sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}
	if _, err := client.Complete(context.Background(), sigmatest.TextModel(), req, writeInto); err != nil {
		t.Fatalf("first Complete returned error: %v", err)
	}
	if _, err := client.Complete(context.Background(), sigmatest.TextModel(), req); err != nil {
		t.Fatalf("second Complete returned error: %v", err)
	}
	second, ok := provider.LastRequest()
	if !ok {
		t.Fatal("provider recorded no request")
	}
	if second.Options.Metadata["default"] != true || second.Options.ProviderOptions[sigmatest.ProviderID]["default"] != true {
		t.Fatalf("second request options = %v / %v, want the client defaults", second.Options.Metadata, second.Options.ProviderOptions)
	}
	if _, ok := second.Options.Metadata["leaked"]; ok {
		t.Fatal("a write to the first request's metadata reached the second request")
	}
	if _, ok := second.Options.ProviderOptions[sigmatest.ProviderID]["leaked"]; ok {
		t.Fatal("a write to the first request's provider options reached the second request")
	}
}

type openAIFauxProvider struct {
	*sigmatest.FauxProvider
}

func (openAIFauxProvider) API() sigma.API {
	return sigma.APIOpenAICompletions
}

func TestOpenAIOptionsIsolateToolChoiceAndResponseFormat(t *testing.T) {
	t.Parallel()

	provider := sigmatest.NewFauxProvider(
		sigmatest.Script{Final: sigma.AssistantMessage{Content: []sigma.ContentBlock{sigma.Text("one")}}},
		sigmatest.Script{Final: sigma.AssistantMessage{Content: []sigma.ContentBlock{sigma.Text("two")}}},
	)
	model := sigmatest.TextModel()
	model.API = sigma.APIOpenAICompletions
	registry := sigma.NewRegistry()
	if err := registry.RegisterTextProvider(model.Provider, openAIFauxProvider{provider}); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterModel(model); err != nil {
		t.Fatal(err)
	}
	toolChoice := map[string]any{"type": "function", "function": map[string]any{"name": "lookup"}}
	responseFormat := map[string]any{"type": "json_object"}
	client := sigma.NewClient(sigma.WithRegistry(registry), sigma.WithDefaultOptions(
		sigma.WithOpenAIOptions(sigma.OpenAIOptions{
			ToolChoice:     toolChoice,
			ResponseFormat: responseFormat,
		}),
	))

	// Mutating caller-owned maps after configuring client defaults must not leak.
	toolChoice["function"].(map[string]any)["name"] = "mutated"
	responseFormat["type"] = "mutated"

	req := sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}
	if _, err := client.Complete(context.Background(), model, req, func(options *sigma.Options) {
		options.OpenAIOptions.ToolChoice.(map[string]any)["leaked"] = true
		options.OpenAIOptions.ResponseFormat.(map[string]any)["leaked"] = true
	}); err != nil {
		t.Fatalf("first Complete returned error: %v", err)
	}
	if _, err := client.Complete(context.Background(), model, req); err != nil {
		t.Fatalf("second Complete returned error: %v", err)
	}
	second, ok := provider.LastRequest()
	if !ok {
		t.Fatal("provider recorded no request")
	}
	gotChoice := second.Options.OpenAIOptions.ToolChoice.(map[string]any)
	if gotChoice["function"].(map[string]any)["name"] != "lookup" {
		t.Fatalf("ToolChoice mutated: %#v", gotChoice)
	}
	if _, leaked := gotChoice["leaked"]; leaked {
		t.Fatalf("ToolChoice leaked from first request: %#v", gotChoice)
	}
	gotFormat := second.Options.OpenAIOptions.ResponseFormat.(map[string]any)
	if gotFormat["type"] != "json_object" {
		t.Fatalf("ResponseFormat mutated: %#v", gotFormat)
	}
	if _, leaked := gotFormat["leaked"]; leaked {
		t.Fatalf("ResponseFormat leaked from first request: %#v", gotFormat)
	}
}

func TestOpenAIOptionsPreservesEmptyJSONObjects(t *testing.T) {
	t.Parallel()

	provider := sigmatest.NewFauxProvider(
		sigmatest.Script{Final: sigma.AssistantMessage{Content: []sigma.ContentBlock{sigma.Text("ok")}}},
	)
	model := sigmatest.TextModel()
	model.API = sigma.APIOpenAICompletions
	registry := sigma.NewRegistry()
	if err := registry.RegisterTextProvider(model.Provider, openAIFauxProvider{provider}); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterModel(model); err != nil {
		t.Fatal(err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))
	if _, err := client.Complete(
		context.Background(),
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.WithOpenAIOptions(sigma.OpenAIOptions{
			ToolChoice: map[string]any{"type": "function", "extra": map[string]any{}},
			ResponseFormat: map[string]any{
				"type": "json_schema",
				"json_schema": map[string]any{
					"name": "empty_props",
					"schema": map[string]any{
						"type":       "object",
						"properties": map[string]any{},
					},
				},
			},
		}),
	); err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}

	last, ok := provider.LastRequest()
	if !ok {
		t.Fatal("provider recorded no request")
	}
	encodedFormat, err := json.Marshal(last.Options.OpenAIOptions.ResponseFormat)
	if err != nil {
		t.Fatalf("Marshal ResponseFormat: %v", err)
	}
	if !strings.Contains(string(encodedFormat), `"properties":{}`) {
		t.Fatalf("ResponseFormat = %s, want empty properties object preserved as {}", encodedFormat)
	}
	encodedChoice, err := json.Marshal(last.Options.OpenAIOptions.ToolChoice)
	if err != nil {
		t.Fatalf("Marshal ToolChoice: %v", err)
	}
	if !strings.Contains(string(encodedChoice), `"extra":{}`) {
		t.Fatalf("ToolChoice = %s, want empty object preserved as {}", encodedChoice)
	}
}
