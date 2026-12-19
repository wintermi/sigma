// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/goldentest"
)

func TestOpenAICompletionsCompatResolvesFinishReasonSupport(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		provider sigma.ProviderID
		compat   *sigma.OpenAICompletionsCompat
		want     bool
	}{
		{name: "custom default", provider: sigma.ProviderCustom, want: true},
		{name: "openai default", provider: sigma.ProviderOpenAI, want: true},
		{
			name:     "explicitly supported",
			provider: sigma.ProviderCustom,
			compat: &sigma.OpenAICompletionsCompat{
				SupportsFinishReason: sigma.OpenAICompatSupported,
			},
			want: true,
		},
		{
			name:     "explicitly unsupported",
			provider: sigma.ProviderCustom,
			compat: &sigma.OpenAICompletionsCompat{
				SupportsFinishReason: sigma.OpenAICompatUnsupported,
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			model := sigma.Model{Provider: tt.provider, OpenAICompletionsCompat: tt.compat}
			got := openAICompletionsCompat(model, "https://custom.example/v1").supportsFinishReason
			if got != tt.want {
				t.Fatalf("supports finish reason = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestModelOpenAISamplingParametersSupportsOnlyCompatibleAPIs(t *testing.T) {
	t.Parallel()

	parameters := map[string]any{"top_p": 0.8}
	tests := []struct {
		api  sigma.API
		want bool
	}{
		{api: sigma.APIOpenAICompletions, want: true},
		{api: sigma.APIOpenAIResponses, want: true},
		{api: sigma.APIAzureOpenAIResponses, want: true},
		{api: sigma.APIOpenAICodexResponses},
		{api: sigma.APIAnthropicMessages},
		{api: sigma.APIGoogleGenerativeAI},
		{api: sigma.APIGoogleVertex},
		{api: sigma.APIMistralConversations},
		{api: sigma.APIBedrockConverseStream},
	}
	for _, tt := range tests {
		t.Run(string(tt.api), func(t *testing.T) {
			t.Parallel()

			model := sigma.Model{
				API: tt.api,
				ProviderMetadata: map[string]any{
					sigma.MetadataOpenAISamplingParameters: parameters,
				},
			}
			got := modelOpenAISamplingParameters(model)
			if (got != nil) != tt.want {
				t.Fatalf("modelOpenAISamplingParameters() = %#v, want present %t", got, tt.want)
			}
		})
	}
}

func TestOpenAICompletionsCompatResolvesZAIReasoningReplay(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		compat sigma.OpenAICompletionsCompat
		want   bool
	}{
		{
			name: "zai reasoning defaults to replay",
			compat: sigma.OpenAICompletionsCompat{
				ReasoningFormat: sigma.OpenAICompletionsReasoningZAI,
			},
			want: true,
		},
		{
			name: "explicit unsupported overrides zai default",
			compat: sigma.OpenAICompletionsCompat{
				ReasoningFormat: sigma.OpenAICompletionsReasoningZAI,
				RequiresReasoningContentOnAssistantMessages: sigma.OpenAICompatUnsupported,
			},
		},
		{
			name: "non zai reasoning retains default",
			compat: sigma.OpenAICompletionsCompat{
				ReasoningFormat: sigma.OpenAICompletionsReasoningEffort,
			},
		},
		{
			name: "explicit supported enables non zai replay",
			compat: sigma.OpenAICompletionsCompat{
				ReasoningFormat: sigma.OpenAICompletionsReasoningEffort,
				RequiresReasoningContentOnAssistantMessages: sigma.OpenAICompatSupported,
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			model := sigma.Model{
				Provider:                sigma.ProviderCustom,
				OpenAICompletionsCompat: &tt.compat,
			}
			got := openAICompletionsCompat(model, "https://custom.example/v1").requiresReasoningContentOnAssistantMessages
			if got != tt.want {
				t.Fatalf("requires reasoning content = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestOpenAICompletionsCompatPayloadFlags(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		compat sigma.OpenAICompletionsCompat
		req    sigma.Request
		opts   sigma.Options
		golden string
	}{
		{
			name: "max completion tokens and streaming usage",
			compat: sigma.OpenAICompletionsCompat{
				SupportsStreamingUsage: sigma.OpenAICompatSupported,
				MaxTokensField:         sigma.OpenAICompletionsMaxCompletionTokens,
			},
			req:    sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
			opts:   sigma.Options{MaxTokens: compatIntPtr(12)},
			golden: "provider/openai/compat/max_completion_tokens.json",
		},
		{
			name: "developer role fallback and content-part cache control",
			compat: sigma.OpenAICompletionsCompat{
				SupportsDeveloperRole: sigma.OpenAICompatUnsupported,
				CacheControlFormat:    sigma.OpenAICompletionsCacheControlContentPart,
			},
			req: sigma.Request{
				SystemPrompt: "policy",
				Messages: []sigma.Message{{
					Role:    sigma.RoleDeveloper,
					Content: []sigma.ContentBlock{sigma.Text("style")},
				}},
			},
			opts:   sigma.Options{CacheRetention: sigma.CacheRetentionEphemeral},
			golden: "provider/openai/compat/developer_role_fallback_cache_content_part.json",
		},
		{
			name: "reasoning object with summary",
			compat: sigma.OpenAICompletionsCompat{
				ReasoningFormat: sigma.OpenAICompletionsReasoningObject,
			},
			req: sigma.Request{Messages: []sigma.Message{sigma.UserText("think")}},
			opts: sigma.Options{
				ReasoningLevel: sigma.ThinkingLevelHigh,
				OpenAIOptions:  &sigma.OpenAIOptions{ReasoningSummary: "auto"},
			},
			golden: "provider/openai/compat/reasoning_object.json",
		},
		{
			name: "strict tools supported",
			compat: sigma.OpenAICompletionsCompat{
				SupportsStrictTools: sigma.OpenAICompatSupported,
			},
			req: sigma.Request{
				Messages: []sigma.Message{sigma.UserText("weather")},
				Tools: []sigma.Tool{{
					Name: "weather",
					InputSchema: sigma.Schema{
						"type": "object",
						"properties": map[string]any{
							"city":  map[string]any{"type": "string"},
							"units": map[string]any{"type": "string"},
						},
						"required": []any{"city"},
					},
					ProviderMetadata: map[string]any{"strict": true},
				}},
			},
			golden: "provider/openai/compat/strict_tools_supported.json",
		},
		{
			name: "anthropic cache control",
			compat: sigma.OpenAICompletionsCompat{
				CacheControlFormat: sigma.OpenAICompletionsCacheControlAnthropic,
			},
			req: sigma.Request{
				SystemPrompt: "policy",
				Messages: []sigma.Message{
					sigma.UserText("first"),
					{
						Role:    sigma.RoleAssistant,
						Content: []sigma.ContentBlock{sigma.Text("answer")},
					},
					sigma.UserText("last"),
				},
				Tools: []sigma.Tool{{
					Name:        "lookup",
					Description: "Lookup records",
					InputSchema: sigma.Schema{"type": "object"},
				}},
			},
			opts:   sigma.Options{CacheRetention: sigma.CacheRetentionLong},
			golden: "provider/openai/compat/anthropic_cache_control.json",
		},
		{
			name: "tool stream supported",
			compat: sigma.OpenAICompletionsCompat{
				SupportsToolStream: sigma.OpenAICompatSupported,
			},
			req: sigma.Request{
				Messages: []sigma.Message{sigma.UserText("weather")},
				Tools: []sigma.Tool{{
					Name:        "weather",
					Description: "Get weather",
					InputSchema: sigma.Schema{"type": "object"},
				}},
			},
			golden: "provider/openai/compat/tool_stream_supported.json",
		},
		{
			name: "store field supported",
			compat: sigma.OpenAICompletionsCompat{
				SupportsStore: sigma.OpenAICompatSupported,
			},
			req: sigma.Request{Messages: []sigma.Message{sigma.UserText("remember")}},
			opts: sigma.Options{ProviderOptions: map[sigma.ProviderID]map[string]any{
				sigma.ProviderCustom: {"extra_body": map[string]any{"store": true}},
			}},
			golden: "provider/openai/compat/store_supported.json",
		},
		{
			name: "routing preferences",
			compat: sigma.OpenAICompletionsCompat{
				OpenRouterRouting: &sigma.OpenRouterRoutingPreference{
					Order:                  []string{"anthropic", "openai"},
					AllowFallbacks:         boolPtr(false),
					RequireParameters:      boolPtr(true),
					DataCollection:         "deny",
					Quantizations:          []string{"fp16", "int8"},
					MaxPrice:               map[string]any{"prompt": 1.5, "completion": "2.5"},
					PreferredMinThroughput: map[string]any{"p50": 40.0},
					PreferredMaxLatency:    3.0,
					Sort:                   map[string]any{"by": "latency", "partition": "model"},
				},
				VercelAIGatewayRouting: &sigma.VercelAIGatewayRoutingPreference{
					Order:  []string{"bedrock", "anthropic"},
					Only:   []string{"bedrock", "anthropic"},
					Models: []string{"anthropic/claude-sonnet-4.6"},
				},
			},
			req:    sigma.Request{Messages: []sigma.Message{sigma.UserText("route")}},
			golden: "provider/openai/compat/routing_preferences.json",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			model := compatTestModel(tt.compat)
			payload, err := chatCompletionsPayload(model, tt.req, tt.opts, openAICompletionsCompat(model, "https://custom.example/v1"))
			if err != nil {
				t.Fatalf("chatCompletionsPayload returned error: %v", err)
			}
			goldentest.AssertJSON(t, payload, tt.golden)
		})
	}
}

func TestOpenAICompletionsStrictToolSchemaRequiresSafeConversion(t *testing.T) {
	t.Parallel()

	schema := sigma.Schema{
		"type":       "object",
		"properties": map[string]any{"value": map[string]any{"$ref": "#/$defs/value"}},
	}
	request := sigma.Request{
		Messages: []sigma.Message{sigma.UserText("lookup")},
		Tools: []sigma.Tool{{
			Name:             "lookup",
			InputSchema:      schema,
			ProviderMetadata: map[string]any{"strict": true},
		}},
	}
	model := compatTestModel(sigma.OpenAICompletionsCompat{SupportsStrictTools: sigma.OpenAICompatSupported})
	_, err := chatCompletionsPayload(model, request, sigma.Options{}, openAICompletionsCompat(model, "https://custom.example/v1"))
	if err == nil {
		t.Fatal("chatCompletionsPayload returned nil error")
	}
	if got := err.Error(); !strings.Contains(got, `tool "lookup" strict schema`) || !strings.Contains(got, "$ref schemas are unsupported") {
		t.Fatalf("chatCompletionsPayload error = %q, want strict tool schema context", got)
	}

	model = compatTestModel(sigma.OpenAICompletionsCompat{SupportsStrictTools: sigma.OpenAICompatUnsupported})
	payload, err := chatCompletionsPayload(model, request, sigma.Options{}, openAICompletionsCompat(model, "https://custom.example/v1"))
	if err != nil {
		t.Fatalf("unsupported strict route returned error: %v", err)
	}
	function := payload["tools"].([]map[string]any)[0]["function"].(map[string]any)
	if _, exists := function["strict"]; exists {
		t.Fatalf("strict = %#v, want omitted", function["strict"])
	}
	if got := function["parameters"]; !reflect.DeepEqual(got, map[string]any(schema)) {
		t.Fatalf("parameters = %#v, want original schema %#v", got, schema)
	}
}

func TestOpenAICompletionsOpenRouterReasoningMetadata(t *testing.T) {
	t.Parallel()

	request := sigma.Request{Messages: []sigma.Message{sigma.UserText("think")}}
	optional := sigma.Model{
		ID:               "router-model",
		Provider:         sigma.ProviderOpenRouter,
		API:              sigma.APIOpenAICompletions,
		SupportsThinking: true,
		ThinkingLevelMap: map[sigma.ThinkingLevel]string{
			sigma.ThinkingLevelLow:    "low",
			sigma.ThinkingLevelMedium: "medium",
			sigma.ThinkingLevelHigh:   "high",
			sigma.ThinkingLevelOff:    "none",
		},
	}
	for _, level := range []sigma.ThinkingLevel{
		sigma.ThinkingLevelLow,
		sigma.ThinkingLevelMedium,
		sigma.ThinkingLevelHigh,
	} {
		payload, err := chatCompletionsPayload(
			optional,
			request,
			sigma.Options{ReasoningLevel: level},
			openAICompletionsCompat(optional, "https://openrouter.ai/api/v1"),
		)
		if err != nil {
			t.Fatalf("chatCompletionsPayload(%q) returned error: %v", level, err)
		}
		reasoning, ok := payload["reasoning"].(map[string]any)
		if !ok {
			t.Fatalf("reasoning(%q) = %#v, want object", level, payload["reasoning"])
		}
		if got, want := reasoning["effort"], string(level); got != want {
			t.Fatalf("reasoning effort(%q) = %v, want %v", level, got, want)
		}
	}

	payload, err := chatCompletionsPayload(
		optional,
		request,
		sigma.Options{},
		openAICompletionsCompat(optional, "https://openrouter.ai/api/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload with off reasoning returned error: %v", err)
	}
	reasoning, ok := payload["reasoning"].(map[string]any)
	if !ok {
		t.Fatalf("off reasoning = %#v, want object", payload["reasoning"])
	}
	if got, want := reasoning["effort"], "none"; got != want {
		t.Fatalf("off reasoning effort = %v, want %v", got, want)
	}

	mandatory := optional
	mandatory.ThinkingLevelMap = map[sigma.ThinkingLevel]string{
		sigma.ThinkingLevelLow:    "low",
		sigma.ThinkingLevelMedium: "medium",
		sigma.ThinkingLevelHigh:   "high",
		sigma.ThinkingLevelXHigh:  "xhigh",
	}
	mandatory.UnsupportedThinkingLevels = []sigma.ThinkingLevel{sigma.ThinkingLevelOff, sigma.ThinkingLevelMinimal}
	payload, err = chatCompletionsPayload(
		mandatory,
		request,
		sigma.Options{},
		openAICompletionsCompat(mandatory, "https://openrouter.ai/api/v1"),
	)
	if err != nil {
		t.Fatalf("mandatory chatCompletionsPayload returned error: %v", err)
	}
	if got := payload["reasoning"]; got != nil {
		t.Fatalf("mandatory default reasoning = %#v, want omitted", got)
	}

	for _, level := range []sigma.ThinkingLevel{sigma.ThinkingLevelOff, sigma.ThinkingLevelMinimal} {
		_, err := chatCompletionsPayload(
			mandatory,
			request,
			sigma.Options{ReasoningLevel: level},
			openAICompletionsCompat(mandatory, "https://openrouter.ai/api/v1"),
		)
		if !errors.Is(err, sigma.ErrInvalidOptions) {
			t.Fatalf("mandatory chatCompletionsPayload(%q) error = %v, want invalid options", level, err)
		}
	}
}

func TestOpenAICompletionsCompatDetectsMoonshotShape(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		provider sigma.ProviderID
		baseURL  string
	}{
		{name: "provider", provider: sigma.ProviderMoonshotAI, baseURL: "https://custom.example/v1"},
		{name: "cn provider", provider: sigma.ProviderMoonshotAICN, baseURL: "https://custom.example/v1"},
		{name: "host", provider: sigma.ProviderCustom, baseURL: "https://api.moonshot.ai/v1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			model := sigma.Model{
				ID:               "kimi-custom",
				Provider:         tt.provider,
				API:              sigma.APIOpenAICompletions,
				SupportsThinking: true,
				SupportsTools:    true,
				ThinkingLevelMap: map[sigma.ThinkingLevel]string{sigma.ThinkingLevelHigh: "high"},
			}
			req := sigma.Request{
				SystemPrompt: "policy",
				Messages: []sigma.Message{{
					Role:    sigma.RoleDeveloper,
					Content: []sigma.ContentBlock{sigma.Text("style")},
				}},
				Tools: []sigma.Tool{{
					Name:             "lookup",
					InputSchema:      sigma.Schema{"type": "object"},
					ProviderMetadata: map[string]any{"strict": true},
				}},
			}
			opts := sigma.Options{
				MaxTokens:      compatIntPtr(99),
				ReasoningLevel: sigma.ThinkingLevelHigh,
				ProviderOptions: map[sigma.ProviderID]map[string]any{
					tt.provider: {"extra_body": map[string]any{"store": true}},
				},
			}
			payload, err := chatCompletionsPayload(model, req, opts, openAICompletionsCompat(model, tt.baseURL))
			if err != nil {
				t.Fatalf("chatCompletionsPayload returned error: %v", err)
			}

			if _, ok := payload["max_completion_tokens"]; ok {
				t.Fatalf("payload used max_completion_tokens: %#v", payload)
			}
			if got, want := payload["max_tokens"], 99; got != want {
				t.Fatalf("max_tokens = %v, want %v", got, want)
			}
			streamOptions, ok := payload["stream_options"].(map[string]any)
			if !ok || streamOptions["include_usage"] != true {
				t.Fatalf("stream_options = %#v, want include_usage true", payload["stream_options"])
			}
			if _, ok := payload["store"]; ok {
				t.Fatalf("store = %#v, want omitted", payload["store"])
			}
			messages := payload["messages"].([]map[string]any)
			if got, want := messages[1]["role"], "system"; got != want {
				t.Fatalf("developer role = %v, want %v", got, want)
			}
			tools := payload["tools"].([]map[string]any)
			function := tools[0]["function"].(map[string]any)
			if _, ok := function["strict"]; ok {
				t.Fatalf("strict = %#v, want omitted", function["strict"])
			}
			thinking := payload["thinking"].(map[string]any)
			if got, want := thinking["type"], "enabled"; got != want {
				t.Fatalf("thinking type = %v, want %v", got, want)
			}
			if _, ok := payload["reasoning_effort"]; ok {
				t.Fatalf("reasoning_effort = %#v, want omitted", payload["reasoning_effort"])
			}

			payload, err = chatCompletionsPayload(model, req, sigma.Options{}, openAICompletionsCompat(model, tt.baseURL))
			if err != nil {
				t.Fatalf("disabled chatCompletionsPayload returned error: %v", err)
			}
			thinking = payload["thinking"].(map[string]any)
			if got, want := thinking["type"], "disabled"; got != want {
				t.Fatalf("disabled thinking type = %v, want %v", got, want)
			}
		})
	}
}

func TestOpenAICompletionsCompatDetectsNVIDIAEndpoint(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		provider sigma.ProviderID
		baseURL  string
	}{
		{name: "provider", provider: sigma.ProviderNVIDIA, baseURL: "https://custom.example/v1"},
		{name: "host", provider: sigma.ProviderCustom, baseURL: "https://integrate.api.nvidia.com/v1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			model := sigma.Model{
				ID:               "nvidia-custom",
				Provider:         tt.provider,
				API:              sigma.APIOpenAICompletions,
				SupportsThinking: true,
				SupportsTools:    true,
			}
			req := sigma.Request{
				SystemPrompt: "policy",
				Messages: []sigma.Message{{
					Role:    sigma.RoleDeveloper,
					Content: []sigma.ContentBlock{sigma.Text("style")},
				}},
				Tools: []sigma.Tool{{
					Name:             "lookup",
					InputSchema:      sigma.Schema{"type": "object"},
					ProviderMetadata: map[string]any{"strict": true},
				}},
			}
			opts := sigma.Options{
				MaxTokens:      compatIntPtr(99),
				ReasoningLevel: sigma.ThinkingLevelHigh,
				ProviderOptions: map[sigma.ProviderID]map[string]any{
					tt.provider: {"extra_body": map[string]any{"store": true}},
				},
			}

			payload, err := chatCompletionsPayload(model, req, opts, openAICompletionsCompat(model, tt.baseURL))
			if err != nil {
				t.Fatalf("chatCompletionsPayload returned error: %v", err)
			}

			if _, ok := payload["max_completion_tokens"]; ok {
				t.Fatalf("payload used max_completion_tokens: %#v", payload)
			}
			if got, want := payload["max_tokens"], 99; got != want {
				t.Fatalf("max_tokens = %v, want %v", got, want)
			}
			streamOptions, ok := payload["stream_options"].(map[string]any)
			if !ok || streamOptions["include_usage"] != true {
				t.Fatalf("stream_options = %#v, want include_usage true", payload["stream_options"])
			}
			if _, ok := payload["store"]; ok {
				t.Fatalf("store = %#v, want omitted", payload["store"])
			}
			messages := payload["messages"].([]map[string]any)
			if got, want := messages[1]["role"], "system"; got != want {
				t.Fatalf("developer role = %v, want %v", got, want)
			}
			tools := payload["tools"].([]map[string]any)
			function := tools[0]["function"].(map[string]any)
			if _, ok := function["strict"]; ok {
				t.Fatalf("strict = %#v, want omitted", function["strict"])
			}
			if _, ok := payload["reasoning_effort"]; ok {
				t.Fatalf("reasoning_effort = %#v, want omitted", payload["reasoning_effort"])
			}
		})
	}
}

func TestOpenAICompletionsCompatOmitsUnsupportedMoonshotDisabledThinking(t *testing.T) {
	t.Parallel()

	kimiCode := sigma.Model{
		ID:                        "kimi-k2.7-code",
		Provider:                  sigma.ProviderMoonshotAI,
		API:                       sigma.APIOpenAICompletions,
		SupportsThinking:          true,
		UnsupportedThinkingLevels: []sigma.ThinkingLevel{sigma.ThinkingLevelOff},
	}
	req := sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}

	payload, err := chatCompletionsPayload(kimiCode, req, sigma.Options{}, openAICompletionsCompat(kimiCode, "https://api.moonshot.ai/v1"))
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	if _, ok := payload["thinking"]; ok {
		t.Fatalf("thinking = %#v, want omitted", payload["thinking"])
	}
	if _, ok := payload["reasoning_effort"]; ok {
		t.Fatalf("reasoning_effort = %#v, want omitted", payload["reasoning_effort"])
	}

	payload, err = chatCompletionsPayload(kimiCode, req, sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh}, openAICompletionsCompat(kimiCode, "https://api.moonshot.ai/v1"))
	if err != nil {
		t.Fatalf("enabled chatCompletionsPayload returned error: %v", err)
	}
	thinking := payload["thinking"].(map[string]any)
	if got, want := thinking["type"], "enabled"; got != want {
		t.Fatalf("thinking type = %v, want %v", got, want)
	}
	if _, ok := payload["reasoning_effort"]; ok {
		t.Fatalf("reasoning_effort = %#v, want omitted", payload["reasoning_effort"])
	}

	kimi26 := kimiCode
	kimi26.ID = "kimi-k2.6"
	kimi26.UnsupportedThinkingLevels = nil
	payload, err = chatCompletionsPayload(kimi26, req, sigma.Options{}, openAICompletionsCompat(kimi26, "https://api.moonshot.cn/v1"))
	if err != nil {
		t.Fatalf("k2.6 chatCompletionsPayload returned error: %v", err)
	}
	thinking = payload["thinking"].(map[string]any)
	if got, want := thinking["type"], "disabled"; got != want {
		t.Fatalf("k2.6 thinking type = %v, want %v", got, want)
	}

	_, err = chatCompletionsPayload(kimiCode, req, sigma.Options{ReasoningLevel: sigma.ThinkingLevelOff}, openAICompletionsCompat(kimiCode, "https://api.moonshot.ai/v1"))
	if err == nil {
		t.Fatal("explicit unsupported off reasoning returned nil error")
	}
	var sigmaErr *sigma.Error
	if !errors.As(err, &sigmaErr) || sigmaErr.Code != sigma.ErrorInvalidOptions {
		t.Fatalf("unsupported off error = %T %[1]v, want invalid options", err)
	}
}

func TestOpenAICompletionsProviderOptionsOverrideOpenRouterRouting(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID:       "router-model",
		Provider: sigma.ProviderOpenRouter,
		API:      sigma.APIOpenAICompletions,
		OpenAICompletionsCompat: &sigma.OpenAICompletionsCompat{
			OpenRouterRouting: &sigma.OpenRouterRoutingPreference{
				Order:          []string{"openai"},
				AllowFallbacks: boolPtr(true),
			},
		},
	}
	payload, err := chatCompletionsPayload(
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("route")}},
		sigma.Options{ProviderOptions: map[sigma.ProviderID]map[string]any{
			sigma.ProviderOpenRouter: {
				"routing": map[string]any{
					"only":            []string{"anthropic"},
					"allow_fallbacks": false,
				},
			},
		}},
		openAICompletionsCompat(model, "https://openrouter.ai/api/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	routing, ok := payload["provider"].(map[string]any)
	if !ok {
		t.Fatalf("provider routing = %#v, want object", payload["provider"])
	}
	if got, want := routing["allow_fallbacks"], false; got != want {
		t.Fatalf("allow_fallbacks = %v, want %v", got, want)
	}
	if _, ok := routing["order"]; !ok {
		t.Fatalf("routing = %#v, want model order preserved", routing)
	}
	if got, ok := routing["only"].([]string); !ok || len(got) != 1 || got[0] != "anthropic" {
		t.Fatalf("only = %#v, want [anthropic]", routing["only"])
	}
}

func TestOpenAICompletionsCompatRepairsToolMessages(t *testing.T) {
	t.Parallel()

	model := compatTestModel(sigma.OpenAICompletionsCompat{
		RequiresToolResultName:           sigma.OpenAICompatSupported,
		RequiresAssistantAfterToolResult: sigma.OpenAICompatSupported,
	})
	req := sigma.Request{Messages: []sigma.Message{
		{
			Role:    sigma.RoleAssistant,
			Content: []sigma.ContentBlock{sigma.ToolCallBlock("call_1", "weather", map[string]any{"city": "Melbourne"})},
		},
		sigma.ToolResult("call_1", "sunny"),
		sigma.UserText("thanks"),
	}}

	payload, err := chatCompletionsPayload(model, req, sigma.Options{}, openAICompletionsCompat(model, "https://custom.example/v1"))
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/repairs_tool_messages.json")
}

func TestOpenAICompletionsCompatDoesNotRepairTrailingToolMessage(t *testing.T) {
	t.Parallel()

	model := compatTestModel(sigma.OpenAICompletionsCompat{
		RequiresAssistantAfterToolResult: sigma.OpenAICompatSupported,
	})
	req := sigma.Request{Messages: []sigma.Message{
		{
			Role:    sigma.RoleAssistant,
			Content: []sigma.ContentBlock{sigma.ToolCallBlock("call_1", "weather", map[string]any{"city": "Melbourne"})},
		},
		sigma.ToolResult("call_1", "sunny"),
	}}

	payload, err := chatCompletionsPayload(model, req, sigma.Options{}, openAICompletionsCompat(model, "https://custom.example/v1"))
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	messages, ok := payload["messages"].([]map[string]any)
	if !ok {
		t.Fatalf("messages = %#v, want message array", payload["messages"])
	}
	if got, want := len(messages), 2; got != want {
		t.Fatalf("message count = %d, want %d", got, want)
	}
	if got, want := messages[1]["role"], "tool"; got != want {
		t.Fatalf("last message role = %v, want %q", got, want)
	}
}

func TestOpenAICompletionsCompatDefaultsAreConservativeForCustomEndpoints(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID:               "local-model",
		Provider:         sigma.ProviderCustom,
		API:              sigma.APIOpenAICompletions,
		SupportsThinking: true,
	}
	req := sigma.Request{
		SystemPrompt: "policy",
		Messages: []sigma.Message{{
			Role:    sigma.RoleDeveloper,
			Content: []sigma.ContentBlock{sigma.Text("style")},
		}},
		Tools: []sigma.Tool{{
			Name:             "tool",
			InputSchema:      sigma.Schema{"type": "object"},
			ProviderMetadata: map[string]any{"strict": true},
		}},
	}
	opts := sigma.Options{
		MaxTokens:      compatIntPtr(9),
		ReasoningLevel: sigma.ThinkingLevelHigh,
		CacheRetention: sigma.CacheRetentionEphemeral,
		ProviderOptions: map[sigma.ProviderID]map[string]any{
			sigma.ProviderCustom: {"extra_body": map[string]any{"store": true}},
		},
	}

	payload, err := chatCompletionsPayload(model, req, opts, openAICompletionsCompat(model, "http://localhost:11434/v1"))
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/custom_endpoint_conservative_defaults.json")
	goldentest.AssertNoJSONPath(t, payload, "reasoning_effort")
	goldentest.AssertNoJSONPath(t, payload, "reasoning")
	goldentest.AssertNoJSONPath(t, payload, "store")
	if streamOptions, ok := payload["stream_options"].(map[string]any); !ok || streamOptions["include_usage"] != true {
		t.Fatalf("stream_options = %#v, want include_usage true", payload["stream_options"])
	}
}

func TestOpenAICompletionsCompatDetectsKnownRoutingEndpoints(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID:       "router-model",
		Provider: sigma.ProviderCustom,
		API:      sigma.APIOpenAICompletions,
	}
	payload, err := chatCompletionsPayload(
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{},
		openAICompletionsCompat(model, "https://openrouter.ai/api/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/detected_openrouter_endpoint.json")
}

func TestOpenAICompletionsCompatDetectsOpenRouterAnthropicCacheControl(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID:       "anthropic/claude-sonnet-4.6",
		Provider: sigma.ProviderOpenRouter,
		API:      sigma.APIOpenAICompletions,
	}
	payload, err := chatCompletionsPayload(
		model,
		sigma.Request{
			SystemPrompt: "policy",
			Messages: []sigma.Message{
				sigma.UserText("hi"),
				{
					Role: sigma.RoleAssistant,
					Content: []sigma.ContentBlock{
						sigma.ToolCallBlock("call_1", "lookup", map[string]any{"id": "first"}),
						sigma.ToolCallBlock("call_2", "lookup", map[string]any{"id": "second"}),
					},
				},
				sigma.ToolResult("call_1", "first result"),
				sigma.ToolResult("call_2", "second result"),
			},
			Tools: []sigma.Tool{{
				Name:        "lookup",
				Description: "Lookup records",
				InputSchema: sigma.Schema{"type": "object"},
			}},
		},
		sigma.Options{CacheRetention: sigma.CacheRetentionEphemeral},
		openAICompletionsCompat(model, "https://openrouter.ai/api/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/detected_openrouter_anthropic_cache.json")
}

func TestAddAnthropicCacheControlUsesLatestEligibleConversationMessage(t *testing.T) {
	t.Parallel()

	cacheControl := map[string]any{"type": "ephemeral"}
	messages := []map[string]any{
		{"role": "user", "content": "request"},
		{"role": "assistant", "content": "working"},
		{"role": "tool", "tool_call_id": "call_1", "name": "lookup", "content": "first result"},
		{"role": "tool", "tool_call_id": "call_2", "name": "lookup", "content": "second result"},
	}
	addAnthropicCacheControl(map[string]any{"messages": messages}, cacheControl)

	for index := 0; index < len(messages)-1; index++ {
		if got, ok := messages[index]["content"].(string); !ok {
			t.Fatalf("message[%d] content = %#v, want unmarked string", index, messages[index]["content"])
		} else if got == "" {
			t.Fatalf("message[%d] content is unexpectedly empty", index)
		}
	}
	want := []map[string]any{{
		"type":          "text",
		"text":          "second result",
		"cache_control": cacheControl,
	}}
	if got := messages[len(messages)-1]["content"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("latest tool result content = %#v, want %#v", got, want)
	}
	if got, want := messages[len(messages)-1]["tool_call_id"], any("call_2"); got != want {
		t.Fatalf("latest tool result ID = %#v, want %#v", got, want)
	}
	if got, want := messages[len(messages)-1]["name"], any("lookup"); got != want {
		t.Fatalf("latest tool result name = %#v, want %#v", got, want)
	}
}

func TestAddAnthropicCacheControlSkipsEmptyToolResult(t *testing.T) {
	t.Parallel()

	cacheControl := map[string]any{"type": "ephemeral"}
	messages := []map[string]any{
		{"role": "assistant", "content": "working"},
		{"role": "tool", "tool_call_id": "call_1", "content": ""},
	}
	addAnthropicCacheControl(map[string]any{"messages": messages}, cacheControl)

	want := []map[string]any{{
		"type":          "text",
		"text":          "working",
		"cache_control": cacheControl,
	}}
	if got := messages[0]["content"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("assistant fallback content = %#v, want %#v", got, want)
	}
	if got, want := messages[1]["content"], any(""); got != want {
		t.Fatalf("empty tool result content = %#v, want %#v", got, want)
	}
}

func TestAnthropicCacheControlRequiresEnabledMatchingFormat(t *testing.T) {
	t.Parallel()

	if got := anthropicCacheControl(sigma.CacheRetentionNone, sigma.OpenAICompletionsCacheControlAnthropic); got != nil {
		t.Fatalf("disabled cache control = %#v, want nil", got)
	}
	if got := anthropicCacheControl(sigma.CacheRetentionEphemeral, sigma.OpenAICompletionsCacheControlMessage); got != nil {
		t.Fatalf("non-Anthropic cache control = %#v, want nil", got)
	}
}

func TestOpenAICompletionsCompatDetectsFireworksEndpoint(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID:               "accounts/fireworks/routers/kimi-k2p6-turbo",
		Provider:         sigma.ProviderFireworks,
		API:              sigma.APIOpenAICompletions,
		SupportsTools:    true,
		SupportsThinking: true,
	}
	payload, err := chatCompletionsPayload(
		model,
		sigma.Request{
			Messages: []sigma.Message{sigma.UserText("hi")},
			Tools: []sigma.Tool{{
				Name:             "weather",
				InputSchema:      sigma.Schema{"type": "object"},
				ProviderMetadata: map[string]any{"strict": true},
			}},
		},
		sigma.Options{},
		openAICompletionsCompat(model, "https://api.fireworks.ai/inference/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/detected_fireworks_endpoint.json")
}

func TestOpenAICompletionsCompatDetectsXAIReasoningUnsupported(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID:               "grok-code-fast-1",
		Provider:         sigma.ProviderXAI,
		API:              sigma.APIOpenAICompletions,
		SupportsThinking: true,
		OpenAICompletionsCompat: &sigma.OpenAICompletionsCompat{
			ReasoningFormat: sigma.OpenAICompletionsReasoningEffort,
		},
	}
	payload, err := chatCompletionsPayload(
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("think")}},
		sigma.Options{ReasoningLevel: sigma.ThinkingLevelMedium},
		openAICompletionsCompat(model, "https://api.x.ai/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/detected_xai_reasoning_unsupported.json")
	goldentest.AssertNoJSONPath(t, payload, "reasoning_effort")
}

func TestOpenAICompletionsCompatDetectsAntLingEndpoint(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID:               "Ring-2.6-1T",
		Provider:         sigma.ProviderCustom,
		API:              sigma.APIOpenAICompletions,
		SupportsThinking: true,
		ThinkingLevelMap: map[sigma.ThinkingLevel]string{
			sigma.ThinkingLevelHigh: "high",
		},
	}
	payload, err := chatCompletionsPayload(
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("think")}},
		sigma.Options{
			MaxTokens:      compatIntPtr(99),
			ReasoningLevel: sigma.ThinkingLevelHigh,
			CacheRetention: sigma.CacheRetentionLong,
			SessionID:      "ant-ling-session",
			OpenAIOptions: &sigma.OpenAIOptions{
				PromptCacheRetention: "24h",
			},
			ProviderOptions: map[sigma.ProviderID]map[string]any{
				sigma.ProviderCustom: {"extra_body": map[string]any{"store": true}},
			},
		},
		openAICompletionsCompat(model, "https://api.ant-ling.com/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	if got, want := payload["max_tokens"], 99; got != want {
		t.Fatalf("max_tokens = %v, want %v", got, want)
	}
	thinking, ok := payload["thinking"].(map[string]any)
	if !ok {
		t.Fatalf("thinking = %#v, want object", payload["thinking"])
	}
	if got, want := thinking["type"], "enabled"; got != want {
		t.Fatalf("thinking type = %v, want %v", got, want)
	}
	goldentest.AssertNoJSONPath(t, payload, "reasoning")
	goldentest.AssertNoJSONPath(t, payload, "max_completion_tokens")
	goldentest.AssertNoJSONPath(t, payload, "reasoning_effort")
	goldentest.AssertNoJSONPath(t, payload, "store")
	goldentest.AssertNoJSONPath(t, payload, "prompt_cache_key")
	goldentest.AssertNoJSONPath(t, payload, "prompt_cache_retention")
}

func TestOpenAICompletionsCompatDetectsOpenCodeEndpoint(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID:       "kimi-k2.6",
		Provider: sigma.ProviderOpenCodeGo,
		API:      sigma.APIOpenAICompletions,
	}
	payload, err := chatCompletionsPayload(
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{MaxTokens: compatIntPtr(12)},
		openAICompletionsCompat(model, "https://opencode.ai/zen/go/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/detected_opencode_go_endpoint.json")
	goldentest.AssertNoJSONPath(t, payload, "store")
}

func TestOpenAICompletionsCompatMapsFireworksReasoning(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID:               "accounts/fireworks/routers/kimi-k2p6-turbo",
		Provider:         sigma.ProviderFireworks,
		API:              sigma.APIOpenAICompletions,
		SupportsThinking: true,
	}

	payload, err := chatCompletionsPayload(
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{ReasoningLevel: sigma.ThinkingLevelMedium},
		openAICompletionsCompat(model, "https://api.fireworks.ai/inference/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/fireworks_reasoning_effort.json")

	budget := 4096
	payload, err = chatCompletionsPayload(
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{
			ReasoningLevel:       sigma.ThinkingLevelHigh,
			ThinkingBudgetTokens: &budget,
		},
		openAICompletionsCompat(model, "https://api.fireworks.ai/inference/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload with budget returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/fireworks_thinking_budget.json")
}

func TestOpenAICompletionsCompatMapsThinkingTokenBudget(t *testing.T) {
	t.Parallel()

	positiveBudget := 2048
	largeBudget := 8192
	zeroBudget := 0
	requestCeiling := 4096
	smallCeiling := 1024
	reasoningModel := sigma.Model{
		SupportsThinking: true,
		MaxOutputTokens:  4096,
	}
	tests := []struct {
		name      string
		model     sigma.Model
		opts      sigma.Options
		compat    completionsCompat
		wantField sigma.OpenAICompletionsThinkingTokenBudgetField
		want      int
	}{
		{
			name:  "explicit budget",
			model: reasoningModel,
			opts: sigma.Options{
				ReasoningLevel:       sigma.ThinkingLevelHigh,
				ThinkingBudgetTokens: &positiveBudget,
			},
			compat:    completionsCompat{thinkingTokenBudgetField: sigma.OpenAICompletionsThinkingTokenBudget},
			wantField: sigma.OpenAICompletionsThinkingTokenBudget,
			want:      2048,
		},
		{
			name:  "thinking budget field",
			model: reasoningModel,
			opts: sigma.Options{
				ReasoningLevel:       sigma.ThinkingLevelHigh,
				ThinkingBudgetTokens: &positiveBudget,
			},
			compat:    completionsCompat{thinkingTokenBudgetField: sigma.OpenAICompletionsThinkingBudget},
			wantField: sigma.OpenAICompletionsThinkingBudget,
			want:      2048,
		},
		{
			name:  "thinking budget tokens field",
			model: reasoningModel,
			opts: sigma.Options{
				ReasoningLevel:       sigma.ThinkingLevelHigh,
				ThinkingBudgetTokens: &positiveBudget,
			},
			compat:    completionsCompat{thinkingTokenBudgetField: sigma.OpenAICompletionsThinkingBudgetTokens},
			wantField: sigma.OpenAICompletionsThinkingBudgetTokens,
			want:      2048,
		},
		{
			name:  "request ceiling",
			model: sigma.Model{SupportsThinking: true, MaxOutputTokens: 16384},
			opts: sigma.Options{
				ReasoningLevel:       sigma.ThinkingLevelHigh,
				ThinkingBudgetTokens: &largeBudget,
				MaxTokens:            &requestCeiling,
			},
			compat:    completionsCompat{thinkingTokenBudgetField: sigma.OpenAICompletionsThinkingTokenBudget},
			wantField: sigma.OpenAICompletionsThinkingTokenBudget,
			want:      3072,
		},
		{
			name:  "model ceiling",
			model: reasoningModel,
			opts: sigma.Options{
				ReasoningLevel:       sigma.ThinkingLevelHigh,
				ThinkingBudgetTokens: &largeBudget,
			},
			compat:    completionsCompat{thinkingTokenBudgetField: sigma.OpenAICompletionsThinkingTokenBudget},
			wantField: sigma.OpenAICompletionsThinkingTokenBudget,
			want:      3072,
		},
		{
			name:  "unsupported compatibility",
			model: reasoningModel,
			opts: sigma.Options{
				ReasoningLevel:       sigma.ThinkingLevelHigh,
				ThinkingBudgetTokens: &positiveBudget,
			},
		},
		{
			name:  "reasoning unset",
			model: reasoningModel,
			opts: sigma.Options{
				ThinkingBudgetTokens: &positiveBudget,
			},
			compat: completionsCompat{thinkingTokenBudgetField: sigma.OpenAICompletionsThinkingTokenBudget},
		},
		{
			name:  "reasoning off",
			model: reasoningModel,
			opts: sigma.Options{
				ReasoningLevel:       sigma.ThinkingLevelOff,
				ThinkingBudgetTokens: &positiveBudget,
			},
			compat: completionsCompat{thinkingTokenBudgetField: sigma.OpenAICompletionsThinkingTokenBudget},
		},
		{
			name:  "model without reasoning",
			model: sigma.Model{MaxOutputTokens: 4096},
			opts: sigma.Options{
				ReasoningLevel:       sigma.ThinkingLevelHigh,
				ThinkingBudgetTokens: &positiveBudget,
			},
			compat: completionsCompat{thinkingTokenBudgetField: sigma.OpenAICompletionsThinkingTokenBudget},
		},
		{
			name:  "zero budget",
			model: reasoningModel,
			opts: sigma.Options{
				ReasoningLevel:       sigma.ThinkingLevelHigh,
				ThinkingBudgetTokens: &zeroBudget,
			},
			compat: completionsCompat{thinkingTokenBudgetField: sigma.OpenAICompletionsThinkingTokenBudget},
		},
		{
			name:  "unknown ceiling",
			model: sigma.Model{SupportsThinking: true},
			opts: sigma.Options{
				ReasoningLevel:       sigma.ThinkingLevelHigh,
				ThinkingBudgetTokens: &positiveBudget,
			},
			compat: completionsCompat{thinkingTokenBudgetField: sigma.OpenAICompletionsThinkingTokenBudget},
		},
		{
			name:  "ceiling cannot preserve answer",
			model: reasoningModel,
			opts: sigma.Options{
				ReasoningLevel:       sigma.ThinkingLevelHigh,
				ThinkingBudgetTokens: &positiveBudget,
				MaxTokens:            &smallCeiling,
			},
			compat: completionsCompat{thinkingTokenBudgetField: sigma.OpenAICompletionsThinkingTokenBudget},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			payload := map[string]any{}
			addThinkingTokenBudget(payload, tt.model, tt.opts, tt.compat)
			if tt.want == 0 {
				if len(payload) != 0 {
					t.Fatalf("thinking budget payload = %#v, want empty", payload)
				}
				return
			}
			got, ok := payload[string(tt.wantField)]
			if !ok || got != tt.want {
				t.Fatalf("%s = %v, present %v; want %d", tt.wantField, got, ok, tt.want)
			}
			if len(payload) != 1 {
				t.Fatalf("thinking budget payload = %#v, want one selected field", payload)
			}
		})
	}
}

func TestOpenAICompletionsCompatResolvesThinkingTokenBudgetField(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		compat sigma.OpenAICompletionsCompat
		want   sigma.OpenAICompletionsThinkingTokenBudgetField
	}{
		{
			name:   "legacy supported alias",
			compat: sigma.OpenAICompletionsCompat{SupportsThinkingTokenBudget: sigma.OpenAICompatSupported},
			want:   sigma.OpenAICompletionsThinkingTokenBudget,
		},
		{
			name:   "legacy unsupported alias",
			compat: sigma.OpenAICompletionsCompat{SupportsThinkingTokenBudget: sigma.OpenAICompatUnsupported},
		},
		{
			name: "explicit field",
			compat: sigma.OpenAICompletionsCompat{
				ThinkingTokenBudgetField: sigma.OpenAICompletionsThinkingBudgetTokens,
			},
			want: sigma.OpenAICompletionsThinkingBudgetTokens,
		},
		{
			name: "explicit field wins over alias",
			compat: sigma.OpenAICompletionsCompat{
				SupportsThinkingTokenBudget: sigma.OpenAICompatUnsupported,
				ThinkingTokenBudgetField:    sigma.OpenAICompletionsThinkingBudget,
			},
			want: sigma.OpenAICompletionsThinkingBudget,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			model := sigma.Model{OpenAICompletionsCompat: &tt.compat}
			got := openAICompletionsCompat(model, "https://example.test/v1").thinkingTokenBudgetField
			if got != tt.want {
				t.Fatalf("thinking token budget field = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestOpenAICompletionsThinkingTokenBudgetOverridePrecedence(t *testing.T) {
	t.Parallel()

	budget := 8192
	maxTokens := 4096
	model := sigma.Model{
		ID:               "local-vllm",
		Provider:         sigma.ProviderCustom,
		API:              sigma.APIOpenAICompletions,
		SupportsThinking: true,
		ThinkingLevels:   []sigma.ThinkingLevel{sigma.ThinkingLevelHigh},
		MaxOutputTokens:  16384,
	}
	payload, err := chatCompletionsPayload(
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("think")}},
		sigma.Options{
			ReasoningLevel:       sigma.ThinkingLevelHigh,
			ThinkingBudgetTokens: &budget,
			MaxTokens:            &maxTokens,
			OpenAIOptions: &sigma.OpenAIOptions{SamplingParameters: map[string]any{
				"thinking_budget": 2048,
			}},
			ProviderOptions: map[sigma.ProviderID]map[string]any{
				sigma.ProviderCustom: {
					"extra_body": map[string]any{"thinking_budget": 512},
				},
			},
		},
		completionsCompat{
			thinkingTokenBudgetField:         sigma.OpenAICompletionsThinkingBudget,
			supportsJSONSchemaResponseFormat: true,
			supportsRequiredToolChoice:       true,
			maxTokensField:                   sigma.OpenAICompletionsMaxTokens,
		},
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	if got, want := payload["thinking_budget"], 512; got != want {
		t.Fatalf("thinking_budget = %v, want raw override %v", got, want)
	}
}

func TestOpenAICompletionsCompatSuppressesReasoningEffort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		format sigma.OpenAICompletionsReasoningFormat
		path   []string
	}{
		{
			name:   "reasoning effort",
			format: sigma.OpenAICompletionsReasoningEffort,
			path:   []string{"reasoning_effort"},
		},
		{
			name:   "reasoning object effort",
			format: sigma.OpenAICompletionsReasoningObject,
			path:   []string{"reasoning"},
		},
		{
			name:   "fireworks reasoning effort",
			format: sigma.OpenAICompletionsReasoningFireworks,
			path:   []string{"reasoning_effort"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			model := sigma.Model{
				ID:               "reasoning-effort-test",
				Provider:         sigma.ProviderCustom,
				API:              sigma.APIOpenAICompletions,
				SupportsThinking: true,
				OpenAICompletionsCompat: &sigma.OpenAICompletionsCompat{
					ReasoningFormat:         tt.format,
					SupportsReasoningEffort: sigma.OpenAICompatUnsupported,
				},
			}
			payload, err := chatCompletionsPayload(
				model,
				sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
				sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh},
				openAICompletionsCompat(model, "https://example.test/v1"),
			)
			if err != nil {
				t.Fatalf("chatCompletionsPayload returned error: %v", err)
			}
			goldentest.AssertNoJSONPath(t, payload, tt.path...)
		})
	}
}

func TestOpenAICompletionsCompatMapsOpenCodeReasoning(t *testing.T) {
	t.Parallel()

	deepSeek := sigma.Model{
		ID:               "deepseek-v4-flash",
		Provider:         sigma.ProviderOpenCodeGo,
		API:              sigma.APIOpenAICompletions,
		SupportsThinking: true,
		ThinkingLevelMap: map[sigma.ThinkingLevel]string{
			sigma.ThinkingLevelHigh:  "high",
			sigma.ThinkingLevelXHigh: "max",
		},
		OpenAICompletionsCompat: &sigma.OpenAICompletionsCompat{
			ReasoningFormat: sigma.OpenAICompletionsReasoningDeepSeek,
		},
	}

	payload, err := chatCompletionsPayload(
		deepSeek,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{},
		openAICompletionsCompat(deepSeek, "https://opencode.ai/zen/go/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload for disabled DeepSeek reasoning returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/opencode_go_deepseek_reasoning_disabled.json")

	payload, err = chatCompletionsPayload(
		deepSeek,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh},
		openAICompletionsCompat(deepSeek, "https://opencode.ai/zen/go/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload for enabled DeepSeek reasoning returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/opencode_go_deepseek_reasoning_enabled.json")

	zenDeepSeekPro, ok := sigma.DefaultRegistry().Model(sigma.ProviderOpenCode, "deepseek-v4-pro")
	if !ok {
		t.Fatal("generated registry missing OpenCode Zen DeepSeek V4 Pro")
	}
	payload, err = chatCompletionsPayload(
		zenDeepSeekPro,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{MaxTokens: compatIntPtr(12)},
		openAICompletionsCompat(zenDeepSeekPro, "https://opencode.ai/zen/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload for disabled OpenCode Zen DeepSeek Pro reasoning returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/opencode_zen_deepseek_pro_reasoning_disabled.json")

	payload, err = chatCompletionsPayload(
		zenDeepSeekPro,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{MaxTokens: compatIntPtr(12), ReasoningLevel: sigma.ThinkingLevelHigh},
		openAICompletionsCompat(zenDeepSeekPro, "https://opencode.ai/zen/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload for enabled OpenCode Zen DeepSeek Pro reasoning returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/opencode_zen_deepseek_pro_reasoning_enabled.json")

	zenKimi := sigma.Model{
		ID:               "kimi-k2.6",
		Provider:         sigma.ProviderOpenCode,
		API:              sigma.APIOpenAICompletions,
		SupportsThinking: true,
		OpenAICompletionsCompat: &sigma.OpenAICompletionsCompat{
			ReasoningFormat:         sigma.OpenAICompletionsReasoningDeepSeek,
			SupportsReasoningEffort: sigma.OpenAICompatUnsupported,
		},
	}

	payload, err = chatCompletionsPayload(
		zenKimi,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{},
		openAICompletionsCompat(zenKimi, "https://opencode.ai/zen/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload for disabled OpenCode Zen Kimi reasoning returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/opencode_zen_kimi_deepseek_reasoning_disabled.json")

	payload, err = chatCompletionsPayload(
		zenKimi,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh},
		openAICompletionsCompat(zenKimi, "https://opencode.ai/zen/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload for enabled OpenCode Zen Kimi reasoning returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/opencode_zen_kimi_deepseek_reasoning_enabled.json")

	goKimi := sigma.Model{
		ID:               "kimi-k2.6",
		Provider:         sigma.ProviderOpenCodeGo,
		API:              sigma.APIOpenAICompletions,
		SupportsThinking: true,
		OpenAICompletionsCompat: &sigma.OpenAICompletionsCompat{
			ReasoningFormat: sigma.OpenAICompletionsReasoningEffort,
		},
	}

	payload, err = chatCompletionsPayload(
		goKimi,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{},
		openAICompletionsCompat(goKimi, "https://opencode.ai/zen/go/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload for default OpenCode Go Kimi reasoning returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/opencode_go_kimi_reasoning_effort_default.json")

	payload, err = chatCompletionsPayload(
		goKimi,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh},
		openAICompletionsCompat(goKimi, "https://opencode.ai/zen/go/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload for enabled OpenCode Go Kimi reasoning returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/opencode_go_kimi_reasoning_effort_enabled.json")

	goKimiCode := sigma.Model{
		ID:               "kimi-k2.7-code",
		Provider:         sigma.ProviderOpenCodeGo,
		API:              sigma.APIOpenAICompletions,
		SupportsThinking: true,
		OpenAICompletionsCompat: &sigma.OpenAICompletionsCompat{
			ReasoningFormat:            sigma.OpenAICompletionsReasoningEffort,
			SupportsRequiredToolChoice: sigma.OpenAICompatUnsupported,
		},
	}

	payload, err = chatCompletionsPayload(
		goKimiCode,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{},
		openAICompletionsCompat(goKimiCode, "https://opencode.ai/zen/go/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload for default OpenCode Go Kimi K2.7 Code reasoning returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/opencode_go_kimi_reasoning_default.json")

	payload, err = chatCompletionsPayload(
		goKimiCode,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh},
		openAICompletionsCompat(goKimiCode, "https://opencode.ai/zen/go/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload for enabled OpenCode Go Kimi K2.7 Code reasoning returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/opencode_go_kimi_reasoning_enabled.json")

	_, err = chatCompletionsPayload(
		goKimiCode,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{OpenAIOptions: &sigma.OpenAIOptions{ToolChoice: "required"}},
		openAICompletionsCompat(goKimiCode, "https://opencode.ai/zen/go/v1"),
	)
	if err == nil {
		t.Fatal("chatCompletionsPayload for unsupported required tool choice returned nil error")
	}
	var sigmaErr *sigma.Error
	if !errors.As(err, &sigmaErr) || sigmaErr.Code != sigma.ErrorInvalidOptions {
		t.Fatalf("unsupported required tool choice error = %T %[1]v, want invalid options", err)
	}

	grokBuild := sigma.Model{
		ID:               "grok-build-0.1",
		Provider:         sigma.ProviderOpenCode,
		API:              sigma.APIOpenAICompletions,
		SupportsThinking: true,
		ThinkingLevelMap: map[sigma.ThinkingLevel]string{
			sigma.ThinkingLevelHigh: "high",
		},
		UnsupportedThinkingLevels: []sigma.ThinkingLevel{
			sigma.ThinkingLevelOff,
			sigma.ThinkingLevelMinimal,
			sigma.ThinkingLevelLow,
			sigma.ThinkingLevelMedium,
		},
		OpenAICompletionsCompat: &sigma.OpenAICompletionsCompat{
			SupportsReasoningEffort: sigma.OpenAICompatUnsupported,
		},
	}

	payload, err = chatCompletionsPayload(
		grokBuild,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh},
		openAICompletionsCompat(grokBuild, "https://opencode.ai/zen/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload for OpenCode Zen Grok Build reasoning returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/opencode_zen_grok_build_reasoning_unsupported.json")

	for _, level := range []sigma.ThinkingLevel{
		sigma.ThinkingLevelOff,
		sigma.ThinkingLevelMedium,
	} {
		_, err = chatCompletionsPayload(
			grokBuild,
			sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
			sigma.Options{ReasoningLevel: level},
			openAICompletionsCompat(grokBuild, "https://opencode.ai/zen/v1"),
		)
		if err == nil {
			t.Fatalf("chatCompletionsPayload for unsupported Grok Build level %q returned nil error", level)
		}
		var sigmaErr *sigma.Error
		if !errors.As(err, &sigmaErr) || sigmaErr.Code != sigma.ErrorInvalidOptions {
			t.Fatalf("unsupported Grok Build level %q error = %T %[2]v, want invalid options", level, err)
		}
	}
}

func TestOpenAICompletionsCompatMapsDirectDeepSeekVisionRequest(t *testing.T) {
	t.Parallel()

	// Custom metadata keeps image payload coverage independent of catalog retirement.
	model := sigma.Model{
		ID:               "custom-deepseek-vision",
		Provider:         sigma.ProviderDeepSeek,
		API:              sigma.APIOpenAICompletions,
		SupportedInputs:  []sigma.ContentBlockType{sigma.ContentBlockText, sigma.ContentBlockImage},
		SupportsThinking: true,
		ThinkingLevelMap: map[sigma.ThinkingLevel]string{sigma.ThinkingLevelLow: "low"},
		OpenAICompletionsCompat: &sigma.OpenAICompletionsCompat{
			ReasoningFormat: sigma.OpenAICompletionsReasoningDeepSeek,
			RequiresReasoningContentOnAssistantMessages: sigma.OpenAICompatSupported,
		},
	}
	payload, err := chatCompletionsPayload(
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserContent(
			sigma.Text("Describe the image."),
			sigma.ImageURL("image/png", "https://example.test/chart.png"),
		)}},
		sigma.Options{ReasoningLevel: sigma.ThinkingLevelLow},
		openAICompletionsCompat(model, "https://api.deepseek.com"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload for direct DeepSeek vision request returned error: %v", err)
	}
	thinking, ok := payload["thinking"].(map[string]any)
	if !ok || thinking["type"] != "enabled" {
		t.Fatalf("thinking = %#v, want enabled object", payload["thinking"])
	}
	if got, want := payload["reasoning_effort"], "low"; got != want {
		t.Fatalf("reasoning_effort = %#v, want %q", got, want)
	}
	messages, ok := payload["messages"].([]map[string]any)
	if !ok || len(messages) != 1 {
		t.Fatalf("messages = %#v, want one user message", payload["messages"])
	}
	parts, ok := messages[0]["content"].([]map[string]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("user content = %#v, want text and image parts", messages[0]["content"])
	}
	if got, want := parts[0]["type"], "text"; got != want {
		t.Fatalf("text part type = %#v, want %q", got, want)
	}
	image, ok := parts[1]["image_url"].(map[string]any)
	if !ok || parts[1]["type"] != "image_url" {
		t.Fatalf("image part = %#v, want image_url part", parts[1])
	}
	if got, want := image["url"], "https://example.test/chart.png"; got != want {
		t.Fatalf("image URL = %#v, want %q", got, want)
	}
}

func TestOpenAICompletionsCompatDowngradesUnsupportedJSONSchemaResponseFormat(t *testing.T) {
	t.Parallel()

	responseFormat := map[string]any{
		"type": "json_schema",
		"json_schema": map[string]any{
			"name":   "answer",
			"strict": true,
			"schema": map[string]any{"type": "object"},
		},
	}
	model := compatTestModel(sigma.OpenAICompletionsCompat{
		SupportsJSONSchemaResponseFormat: sigma.OpenAICompatUnsupported,
	})

	payload, err := chatCompletionsPayload(
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("json")}},
		sigma.Options{OpenAIOptions: &sigma.OpenAIOptions{ResponseFormat: responseFormat}},
		openAICompletionsCompat(model, "https://opencode.ai/zen/go/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}

	got, ok := payload["response_format"].(map[string]any)
	if !ok {
		t.Fatalf("response_format = %#v, want map", payload["response_format"])
	}
	if !reflect.DeepEqual(got, map[string]any{"type": "json_object"}) {
		t.Fatalf("response_format = %#v, want json_object downgrade", got)
	}
	if responseFormat["type"] != "json_schema" || responseFormat["json_schema"] == nil {
		t.Fatalf("original response format was mutated: %#v", responseFormat)
	}
}

func TestOpenAICompletionsCompatPreservesSupportedResponseFormats(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		compat         sigma.OpenAICompletionsCompat
		responseFormat any
		want           any
	}{
		{
			name: "json schema supported by default",
			responseFormat: map[string]any{
				"type": "json_schema",
				"json_schema": map[string]any{
					"name":   "answer",
					"schema": map[string]any{"type": "object"},
				},
			},
			want: map[string]any{
				"type": "json_schema",
				"json_schema": map[string]any{
					"name":   "answer",
					"schema": map[string]any{"type": "object"},
				},
			},
		},
		{
			name: "json object unchanged when json schema unsupported",
			compat: sigma.OpenAICompletionsCompat{
				SupportsJSONSchemaResponseFormat: sigma.OpenAICompatUnsupported,
			},
			responseFormat: map[string]any{"type": "json_object"},
			want:           map[string]any{"type": "json_object"},
		},
		{
			name: "non map response format unchanged",
			compat: sigma.OpenAICompletionsCompat{
				SupportsJSONSchemaResponseFormat: sigma.OpenAICompatUnsupported,
			},
			responseFormat: "opaque",
			want:           "opaque",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			model := compatTestModel(tt.compat)
			payload, err := chatCompletionsPayload(
				model,
				sigma.Request{Messages: []sigma.Message{sigma.UserText("json")}},
				sigma.Options{OpenAIOptions: &sigma.OpenAIOptions{ResponseFormat: tt.responseFormat}},
				openAICompletionsCompat(model, "https://custom.example/v1"),
			)
			if err != nil {
				t.Fatalf("chatCompletionsPayload returned error: %v", err)
			}
			if got := payload["response_format"]; !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("response_format = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestOpenAICompletionsCompatPreservesOpenAIJSONSchemaResponseFormat(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID:       "gpt-test",
		Provider: sigma.ProviderOpenAI,
		API:      sigma.APIOpenAICompletions,
	}
	responseFormat := map[string]any{
		"type": "json_schema",
		"json_schema": map[string]any{
			"name":   "answer",
			"schema": map[string]any{"type": "object"},
		},
	}

	payload, err := chatCompletionsPayload(
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("json")}},
		sigma.Options{OpenAIOptions: &sigma.OpenAIOptions{ResponseFormat: responseFormat}},
		openAICompletionsCompat(model, "https://api.openai.com/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	if got := payload["response_format"]; !reflect.DeepEqual(got, responseFormat) {
		t.Fatalf("response_format = %#v, want %#v", got, responseFormat)
	}
}

func TestOpenAICompletionsCompatReplaysReasoningContent(t *testing.T) {
	t.Parallel()

	model := compatTestModel(sigma.OpenAICompletionsCompat{
		RequiresReasoningContentOnAssistantMessages: sigma.OpenAICompatSupported,
	})
	payload, err := chatCompletionsPayload(
		model,
		sigma.Request{Messages: []sigma.Message{{
			Role: sigma.RoleAssistant,
			Content: []sigma.ContentBlock{
				sigma.Thinking("inspect state", ""),
				sigma.Text("I will call the tool."),
				sigma.ToolCallBlock("call_1", "read", map[string]any{"path": "README.md"}),
			},
		}}},
		sigma.Options{},
		openAICompletionsCompat(model, "https://opencode.ai/zen/go/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	goldentest.AssertJSON(t, payload, "provider/openai/compat/replays_reasoning_content.json")
}

func TestOpenAICompletionsCompatSendsEmptyReasoningContentForOtherModels(t *testing.T) {
	t.Parallel()

	model := compatTestModel(sigma.OpenAICompletionsCompat{
		RequiresReasoningContentOnAssistantMessages: sigma.OpenAICompatSupported,
	})
	for _, tt := range []struct {
		name    string
		message sigma.Message
		want    string
	}{
		{name: "same model", message: sigma.Message{Provider: model.Provider, API: model.API, Model: model.ID}, want: "inspect state"},
		{name: "no provenance", want: "inspect state"},
		{name: "other provider", message: sigma.Message{Provider: sigma.ProviderAnthropic, API: sigma.APIAnthropicMessages, Model: "claude-test"}},
		{name: "other model", message: sigma.Message{Provider: model.Provider, API: model.API, Model: "other-model"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			message := tt.message
			message.Role = sigma.RoleAssistant
			message.Content = []sigma.ContentBlock{sigma.Thinking("inspect state", ""), sigma.Text("done")}
			payload, err := chatCompletionsPayload(
				model,
				sigma.Request{Messages: []sigma.Message{message}},
				sigma.Options{},
				openAICompletionsCompat(model, "https://opencode.ai/zen/go/v1"),
			)
			if err != nil {
				t.Fatalf("chatCompletionsPayload returned error: %v", err)
			}
			assistant := payload["messages"].([]map[string]any)[0]
			if got, ok := assistant["reasoning_content"]; !ok || got != tt.want {
				t.Fatalf("reasoning_content = %#v (present %v), want %q", got, ok, tt.want)
			}
		})
	}
}

func TestOpenAICompletionsCompatKeepsToolsEagerWithoutKimiMarker(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID:            "accounts/fireworks/models/kimi-k3",
		Provider:      sigma.ProviderFireworks,
		API:           sigma.APIOpenAICompletions,
		SupportsTools: true,
	}
	payload, err := chatCompletionsPayload(
		model,
		sigma.Request{
			Tools: []sigma.Tool{
				{Name: "base", InputSchema: sigma.Schema{"type": "object"}},
				{Name: "late", InputSchema: sigma.Schema{"type": "object"}},
			},
			Messages: []sigma.Message{
				{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.ToolCallBlock("call_base", "base", map[string]any{})}},
				{Role: sigma.RoleTool, ToolCallID: "call_base", Content: []sigma.ContentBlock{sigma.Text("result")}, AddedToolNames: []string{"late", "unknown", "late"}},
			},
		},
		sigma.Options{},
		openAICompletionsCompat(model, "https://api.fireworks.ai/inference/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}

	tools, ok := payload["tools"].([]map[string]any)
	if !ok {
		t.Fatalf("root tools = %#v, want tool array", payload["tools"])
	}
	if got, want := len(tools), 2; got != want {
		t.Fatalf("root tool count = %d, want %d", got, want)
	}
	for index, want := range []string{"base", "late"} {
		function, ok := tools[index]["function"].(map[string]any)
		if !ok || function["name"] != want {
			t.Fatalf("root tool[%d] = %#v, want function %q", index, tools[index], want)
		}
	}
	messages, ok := payload["messages"].([]map[string]any)
	if !ok {
		t.Fatalf("messages = %#v, want message array", payload["messages"])
	}
	for _, message := range messages {
		if message["role"] == "system" && message["tools"] != nil {
			t.Fatalf("unexpected deferred tool message: %#v", message)
		}
	}
}

func TestOpenAICompletionsCompatOmitsEmptyAssistantReplay(t *testing.T) {
	t.Parallel()

	model := compatTestModel(sigma.OpenAICompletionsCompat{})
	payload, err := chatCompletionsPayload(
		model,
		sigma.Request{Messages: []sigma.Message{
			sigma.UserText("start"),
			{Role: sigma.RoleAssistant},
			sigma.UserText("continue"),
		}},
		sigma.Options{},
		openAICompletionsCompat(model, "https://custom.example/v1"),
	)
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	messages, ok := payload["messages"].([]map[string]any)
	if !ok {
		t.Fatalf("messages = %#v, want message array", payload["messages"])
	}
	roles := make([]any, len(messages))
	for i, message := range messages {
		roles[i] = message["role"]
	}
	if want := []any{"user", "user"}; !reflect.DeepEqual(roles, want) {
		t.Fatalf("roles = %#v, want %#v", roles, want)
	}
}

func TestOpenAICompletionsCompatRequiresToolsForToolHistory(t *testing.T) {
	t.Parallel()

	req := sigma.Request{Messages: []sigma.Message{
		sigma.UserText("weather"),
		{
			Role:    sigma.RoleAssistant,
			Content: []sigma.ContentBlock{sigma.ToolCallBlock("call_1", "weather", map[string]any{"city": "Melbourne"})},
		},
		sigma.ToolResult("call_1", "sunny"),
		sigma.UserText("summarize"),
	}}

	model := compatTestModel(sigma.OpenAICompletionsCompat{})
	payload, err := chatCompletionsPayload(model, req, sigma.Options{}, openAICompletionsCompat(model, "https://custom.example/v1"))
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	if _, ok := payload["tools"]; ok {
		t.Fatalf("tools = %#v, want absent without compat opt-in", payload["tools"])
	}

	model = compatTestModel(sigma.OpenAICompletionsCompat{
		RequiresToolsForToolHistory: sigma.OpenAICompatSupported,
	})
	payload, err = chatCompletionsPayload(model, req, sigma.Options{}, openAICompletionsCompat(model, "https://custom.example/v1"))
	if err != nil {
		t.Fatalf("chatCompletionsPayload returned error: %v", err)
	}
	tools, ok := payload["tools"].([]map[string]any)
	if !ok {
		t.Fatalf("tools = %#v, want empty tool array", payload["tools"])
	}
	if len(tools) != 0 {
		t.Fatalf("tools length = %d, want 0", len(tools))
	}
}

func compatTestModel(compat sigma.OpenAICompletionsCompat) sigma.Model {
	return sigma.Model{
		ID:                      "compat-model",
		Provider:                sigma.ProviderCustom,
		API:                     sigma.APIOpenAICompletions,
		SupportsThinking:        true,
		SupportsTools:           true,
		OpenAICompletionsCompat: &compat,
	}
}

func compatIntPtr(value int) *int {
	return &value
}

func boolPtr(value bool) *bool {
	return &value
}

func TestOpenAICompletionsCompatStreamingUsageDefaultsByEndpoint(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		provider sigma.ProviderID
		baseURL  string
		want     bool
	}{
		{name: "unknown custom endpoint", provider: sigma.ProviderCustom, baseURL: "https://llm.example.test/v1", want: true},
		{name: "local endpoint", provider: sigma.ProviderCustom, baseURL: "http://localhost:11434/v1", want: true},
		{name: "deepseek", provider: sigma.ProviderDeepSeek, baseURL: "https://api.deepseek.com/v1", want: true},
		{name: "together", provider: sigma.ProviderTogether, baseURL: "https://api.together.ai/v1", want: true},
		{name: "cerebras", provider: sigma.ProviderCerebras, baseURL: "https://api.cerebras.ai/v1", want: true},
		{name: "zai", provider: sigma.ProviderZAI, baseURL: "https://api.z.ai/api/paas/v4", want: true},
		{name: "cloudflare workers ai", provider: sigma.ProviderCloudflareWorkersAI, baseURL: "https://api.cloudflare.com/client/v4/accounts/a/ai/v1", want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			model := sigma.Model{ID: "m", Provider: tt.provider, API: sigma.APIOpenAICompletions}
			compat := openAICompletionsCompat(model, tt.baseURL)
			if got := compat.supportsStreamingUsage; got != tt.want {
				t.Fatalf("supportsStreamingUsage = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestOpenAICompletionsCompatThinkingTokenBudgetDerivesFromReasoningLevel(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID:               "qwen3.7-max",
		Provider:         sigma.ProviderQwenTokenPlan,
		API:              sigma.APIOpenAICompletions,
		SupportsThinking: true,
		MaxOutputTokens:  32768,
		OpenAICompletionsCompat: &sigma.OpenAICompletionsCompat{
			ReasoningFormat:          sigma.OpenAICompletionsReasoningQwen,
			SupportsReasoningEffort:  sigma.OpenAICompatUnsupported,
			ThinkingTokenBudgetField: sigma.OpenAICompletionsThinkingBudget,
		},
	}

	tests := []struct {
		name      string
		level     sigma.ThinkingLevel
		maxTokens *int
		want      int
	}{
		{name: "minimal", level: sigma.ThinkingLevelMinimal, want: 1024},
		{name: "low", level: sigma.ThinkingLevelLow, want: 2048},
		{name: "medium", level: sigma.ThinkingLevelMedium, want: 8192},
		{name: "high", level: sigma.ThinkingLevelHigh, want: 16384},
		{name: "clamped to answer reserve", level: sigma.ThinkingLevelHigh, maxTokens: compatIntPtr(4096), want: 3072},
		{name: "off omits budget", level: sigma.ThinkingLevelOff, want: 0},
	}

	compat := openAICompletionsCompat(model, "https://coding-intl.dashscope.aliyuncs.com/v1")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			payload, err := chatCompletionsPayload(model, sigma.Request{
				Messages: []sigma.Message{sigma.UserText("solve")},
			}, sigma.Options{
				ReasoningLevel: tt.level,
				MaxTokens:      tt.maxTokens,
			}, compat)
			if err != nil {
				t.Fatalf("chatCompletionsPayload returned error: %v", err)
			}
			got, ok := payload["thinking_budget"]
			if tt.want == 0 {
				if ok {
					t.Fatalf("thinking_budget = %v, want absent", got)
				}
				return
			}
			if !ok || got != tt.want {
				t.Fatalf("thinking_budget = %v (present=%v), want %d", got, ok, tt.want)
			}
		})
	}
}

func TestOpenAICompletionsCompatAntLingRejectsUnsupportedThinkingLevel(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID:                        "Ling-3.1-flash",
		Provider:                  sigma.ProviderAntLing,
		API:                       sigma.APIOpenAICompletions,
		SupportsThinking:          true,
		UnsupportedThinkingLevels: []sigma.ThinkingLevel{sigma.ThinkingLevelMedium},
		OpenAICompletionsCompat: &sigma.OpenAICompletionsCompat{
			ReasoningFormat: sigma.OpenAICompletionsReasoningAntLing,
		},
	}
	_, err := chatCompletionsPayload(
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.Options{ReasoningLevel: sigma.ThinkingLevelMedium},
		openAICompletionsCompat(model, "https://api.ant-ling.com/v1"),
	)
	if err == nil {
		t.Fatal("expected unsupported thinking level error for Ant Ling")
	}
}

func TestDeepSeekMidConversationDeveloperMessages(t *testing.T) {
	t.Parallel()

	req := sigma.Request{
		SystemPrompt: "initial system",
		Messages: []sigma.Message{
			sigma.UserText("turn 1"),
			{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.Text("reply 1")}},
			{Role: sigma.RoleDeveloper, Content: []sigma.ContentBlock{sigma.Text("mid-convo update")}},
			sigma.UserText("turn 2"),
		},
	}

	t.Run("deepseek-v4-pro folds developer updates into leading system prompt", func(t *testing.T) {
		t.Parallel()

		model := sigma.Model{ID: "deepseek-v4-pro", Provider: sigma.ProviderDeepSeek, API: sigma.APIOpenAICompletions}
		payload, err := chatCompletionsPayload(model, req, sigma.Options{}, openAICompletionsCompat(model, "https://api.deepseek.com"))
		if err != nil {
			t.Fatalf("chatCompletionsPayload returned error: %v", err)
		}
		messages := payload["messages"].([]map[string]any)
		if len(messages) != 4 {
			t.Fatalf("messages len = %d, want 4 (%#v)", len(messages), messages)
		}
		if messages[0]["role"] != "system" || messages[0]["content"] != "initial system\n\nmid-convo update" {
			t.Fatalf("leading system message = %#v, want folded update", messages[0])
		}
		for i := 1; i < len(messages); i++ {
			if messages[i]["role"] == "system" || messages[i]["role"] == "developer" {
				t.Fatalf("unexpected mid-conversation instruction at index %d: %#v", i, messages[i])
			}
		}
	})

	t.Run("deepseek-flash keeps mid-conversation developer message in place", func(t *testing.T) {
		t.Parallel()

		model := sigma.Model{ID: "deepseek-flash", Provider: sigma.ProviderDeepSeek, API: sigma.APIOpenAICompletions}
		payload, err := chatCompletionsPayload(model, req, sigma.Options{}, openAICompletionsCompat(model, "https://api.deepseek.com"))
		if err != nil {
			t.Fatalf("chatCompletionsPayload returned error: %v", err)
		}
		messages := payload["messages"].([]map[string]any)
		if len(messages) != 5 {
			t.Fatalf("messages len = %d, want 5 (%#v)", len(messages), messages)
		}
		if messages[0]["content"] != "initial system" {
			t.Fatalf("leading system message = %#v, want initial system only", messages[0])
		}
		if messages[3]["role"] != "system" || messages[3]["content"] != "mid-convo update" {
			t.Fatalf("mid-conversation message = %#v, want in-place system update", messages[3])
		}
	})

	t.Run("deepseek-v4-pro does not silently drop unsupported developer blocks", func(t *testing.T) {
		t.Parallel()

		model := sigma.Model{ID: "deepseek-v4-pro", Provider: sigma.ProviderDeepSeek, API: sigma.APIOpenAICompletions}
		badReq := sigma.Request{
			Messages: []sigma.Message{
				{Role: sigma.RoleDeveloper, Content: []sigma.ContentBlock{sigma.ToolCallBlock("c1", "lookup", map[string]any{})}},
				sigma.UserText("hi"),
			},
		}
		if _, err := chatCompletionsPayload(model, badReq, sigma.Options{}, openAICompletionsCompat(model, "https://api.deepseek.com")); err == nil {
			t.Fatal("expected error for unsupported tool-call block inside developer message")
		}
	})
}
