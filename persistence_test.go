// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/transform"
	"github.com/wintermi/sigma/sigmatest"
)

func TestRequestPersistenceRoundTripCoversReplayContent(t *testing.T) {
	t.Parallel()

	req := persistedReplayRequest()

	data, err := sigma.MarshalRequest(req)
	if err != nil {
		t.Fatalf("MarshalRequest returned error: %v", err)
	}

	roundTripped, err := sigma.UnmarshalRequest(data)
	if err != nil {
		t.Fatalf("UnmarshalRequest returned error: %v", err)
	}

	after, err := sigma.MarshalRequest(roundTripped)
	if err != nil {
		t.Fatalf("MarshalRequest after round trip returned error: %v", err)
	}
	assertSameJSON(t, after, data)

	thinking := roundTripped.Messages[1].Content[0]
	if got, want := thinking.ProviderSignature, "opaque-thinking-signature"; got != want {
		t.Fatalf("thinking provider signature = %q, want %q", got, want)
	}
	toolCall := roundTripped.Messages[1].Content[2]
	if got, want := toolCall.ProviderSignature, "opaque-tool-signature"; got != want {
		t.Fatalf("tool-call provider signature = %q, want %q", got, want)
	}
	if roundTripped.Messages[1].Usage == nil || roundTripped.Messages[1].Usage.Total() != 123 {
		t.Fatalf("assistant usage after round trip = %#v, want total usage 123", roundTripped.Messages[1].Usage)
	}
	if got, want := roundTripped.Messages[2].AddedToolNames, []string{"forecast"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("tool additions after round trip = %#v, want %#v", got, want)
	}
	if got, want := roundTripped.Messages[1].ProviderThinkingLevel, "high"; got != want {
		t.Fatalf("assistant provider thinking level = %q, want %q", got, want)
	}
	toolUsage := roundTripped.Messages[2].Usage
	if toolUsage == nil {
		t.Fatal("tool usage after round trip was nil")
	}
	if got, want := toolUsage.Total(), 17; got != want {
		t.Fatalf("tool usage total after round trip = %d, want %d", got, want)
	}
	if got, want := toolUsage.Provider, sigma.ProviderOpenAI; got != want {
		t.Fatalf("tool usage provider after round trip = %q, want %q", got, want)
	}
	if got, want := toolUsage.Model, sigma.ModelID("tool-model"); got != want {
		t.Fatalf("tool usage model after round trip = %q, want %q", got, want)
	}
	if got, want := toolUsage.Raw["nested"].(map[string]any)["cached"], true; got != want {
		t.Fatalf("tool raw usage after round trip = %v, want %v", got, want)
	}
}

// OpenAI Responses image generation streams the image into the assistant turn,
// so a conversation holding that turn must persist and restore.
func TestRequestPersistenceRoundTripsGeneratedImages(t *testing.T) {
	t.Parallel()

	req := sigma.Request{Messages: []sigma.Message{
		sigma.UserText("draw a cat"),
		{
			Role: sigma.RoleAssistant, Provider: sigma.ProviderOpenAI, API: sigma.APIOpenAIResponses, Model: "gpt-test",
			Content: []sigma.ContentBlock{sigma.Text("Here it is."), sigma.ImageBase64("image/png", "ZmluYWw=")},
		},
	}}
	data, err := sigma.MarshalRequest(req)
	if err != nil {
		t.Fatalf("MarshalRequest returned error: %v", err)
	}
	restored, err := sigma.UnmarshalRequest(data)
	if err != nil {
		t.Fatalf("UnmarshalRequest returned error: %v", err)
	}
	if !reflect.DeepEqual(restored.Messages[1].Content, req.Messages[1].Content) {
		t.Fatalf("restored content = %#v, want %#v", restored.Messages[1].Content, req.Messages[1].Content)
	}
}

func TestValidateRequestAcceptsUsageOnAssistantAndToolMessages(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		req  sigma.Request
	}{
		{
			name: "assistant",
			req: sigma.Request{Messages: []sigma.Message{{
				Role:    sigma.RoleAssistant,
				Content: []sigma.ContentBlock{sigma.Text("done")},
				Usage:   &sigma.Usage{TotalTokens: 3},
			}}},
		},
		{
			name: "tool result",
			req:  sigma.Request{Messages: toolUsageMessages(&sigma.Usage{TotalTokens: 5})},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if err := sigma.ValidateRequest(tt.req); err != nil {
				t.Fatalf("ValidateRequest returned error: %v", err)
			}
		})
	}
}

func TestRequestPersistenceRejectsInvalidReplayState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		req       sigma.Request
		errorText string
	}{
		{
			name:      "missing role",
			req:       sigma.Request{Messages: []sigma.Message{{Content: []sigma.ContentBlock{sigma.Text("hello")}}}},
			errorText: "role is required",
		},
		{
			name: "invalid content block",
			req: sigma.Request{Messages: []sigma.Message{{
				Role:    sigma.RoleUser,
				Content: []sigma.ContentBlock{{Type: sigma.ContentBlockText}},
			}}},
			errorText: "text block is empty",
		},
		{
			name:      "orphaned tool result",
			req:       sigma.Request{Messages: []sigma.Message{sigma.ToolResult("call_missing", "weather")}},
			errorText: "no preceding assistant tool call",
		},
		{
			name: "tool additions on a user message",
			req: sigma.Request{Messages: []sigma.Message{{
				Role:           sigma.RoleUser,
				Content:        []sigma.ContentBlock{sigma.Text("hello")},
				AddedToolNames: []string{"late_lookup"},
			}}},
			errorText: "tool result fields require role",
		},
		{
			name: "provider thinking level on a user message",
			req: sigma.Request{Messages: []sigma.Message{{
				Role:                  sigma.RoleUser,
				Content:               []sigma.ContentBlock{sigma.Text("hello")},
				ProviderThinkingLevel: "high",
			}}},
			errorText: "assistant metadata requires role",
		},
		{
			name: "duplicate tool call id in one turn",
			req: sigma.Request{Messages: []sigma.Message{
				{
					Role: sigma.RoleAssistant,
					Content: []sigma.ContentBlock{
						sigma.ToolCallBlock("call_1", "weather", map[string]any{"city": "Melbourne"}),
						sigma.ToolCallBlock("call_1", "lookup", map[string]any{"query": "Melbourne"}),
					},
				},
			}},
			errorText: "duplicate tool call id",
		},
		{
			name: "unsupported image data",
			req: sigma.Request{Messages: []sigma.Message{{
				Role:    sigma.RoleUser,
				Content: []sigma.ContentBlock{{Type: sigma.ContentBlockImage, MIMEType: "image/png", ImageSource: "file", Data: "/tmp/image.png"}},
			}}},
			errorText: "unsupported image source",
		},
		{
			name: "missing document MIME type",
			req: sigma.Request{Messages: []sigma.Message{{
				Role:    sigma.RoleUser,
				Content: []sigma.ContentBlock{sigma.DocumentBase64("", "input.pdf", "JVBERi0xLjQ=")},
			}}},
			errorText: "document MIME type is required",
		},
		{
			name: "missing document filename",
			req: sigma.Request{Messages: []sigma.Message{{
				Role:    sigma.RoleUser,
				Content: []sigma.ContentBlock{sigma.DocumentBase64("application/pdf", "", "JVBERi0xLjQ=")},
			}}},
			errorText: "document filename is required",
		},
		{
			name: "invalid document source",
			req: sigma.Request{Messages: []sigma.Message{{
				Role:    sigma.RoleUser,
				Content: []sigma.ContentBlock{{Type: sigma.ContentBlockDocument, MIMEType: "application/pdf", DocumentSource: "file", Filename: "input.pdf", Data: "/tmp/input.pdf"}},
			}}},
			errorText: "unsupported document source",
		},
		{
			name: "invalid base64 document data",
			req: sigma.Request{Messages: []sigma.Message{{
				Role:    sigma.RoleUser,
				Content: []sigma.ContentBlock{sigma.DocumentBase64("application/pdf", "input.pdf", "not base64")},
			}}},
			errorText: "base64 document data is invalid",
		},
		{
			name: "assistant document block",
			req: sigma.Request{Messages: []sigma.Message{{
				Role:    sigma.RoleAssistant,
				Content: []sigma.ContentBlock{sigma.DocumentBase64("application/pdf", "input.pdf", "JVBERi0xLjQ=")},
			}}},
			errorText: `role "assistant" cannot contain "document" blocks`,
		},
		{
			name: "inconsistent assistant metadata",
			req: sigma.Request{Messages: []sigma.Message{{
				Role:    sigma.RoleAssistant,
				API:     sigma.APIAnthropicMessages,
				Content: []sigma.ContentBlock{sigma.Text("hello")},
			}}},
			errorText: "requires provider metadata",
		},
		{
			name: "usage on user message",
			req: sigma.Request{Messages: []sigma.Message{{
				Role:    sigma.RoleUser,
				Content: []sigma.ContentBlock{sigma.Text("hello")},
				Usage:   &sigma.Usage{InputTokens: 1},
			}}},
			errorText: "usage requires role",
		},
		{
			name: "usage on developer message",
			req: sigma.Request{Messages: []sigma.Message{{
				Role:    sigma.RoleDeveloper,
				Content: []sigma.ContentBlock{sigma.Text("hello")},
				Usage:   &sigma.Usage{InputTokens: 1},
			}}},
			errorText: "usage requires role",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			before, marshalErr := json.Marshal(tt.req)
			if marshalErr != nil {
				t.Fatalf("json.Marshal before validation returned error: %v", marshalErr)
			}
			err := sigma.ValidateRequest(tt.req)
			if err == nil {
				t.Fatal("ValidateRequest returned nil error")
			}
			assertInvalidRequestError(t, err, tt.errorText)
			after, marshalErr := json.Marshal(tt.req)
			if marshalErr != nil {
				t.Fatalf("json.Marshal after validation returned error: %v", marshalErr)
			}
			if string(after) != string(before) {
				t.Fatalf("ValidateRequest mutated caller request:\nbefore: %s\nafter:  %s", before, after)
			}
		})
	}
}

func TestUnmarshalRequestRejectsUnknownFields(t *testing.T) {
	t.Parallel()

	_, err := sigma.UnmarshalRequest([]byte(`{"messages":[],"schemaVersion":1}`))
	if err == nil {
		t.Fatal("UnmarshalRequest returned nil error")
	}
	assertInvalidRequestError(t, err, "unknown field")
}

func TestUnmarshalRequestRoundTripsContentBlockExtraFields(t *testing.T) {
	t.Parallel()

	input := `{"messages":[{"role":"user","content":[{"type":"text","text":"hello","unexpected":true}]}]}`
	req, err := sigma.UnmarshalRequest([]byte(input))
	if err != nil {
		t.Fatalf("UnmarshalRequest returned error: %v", err)
	}
	block := req.Messages[0].Content[0]
	if got, want := block.ExtraFields["unexpected"], true; got != want {
		t.Fatalf("extra field = %v, want %v", got, want)
	}

	data, err := sigma.MarshalRequest(req)
	if err != nil {
		t.Fatalf("MarshalRequest returned error: %v", err)
	}
	if !strings.Contains(string(data), `"unexpected":true`) {
		t.Fatalf("marshaled request lost extra field: %s", data)
	}
}

func TestPersistedRequestCanBeUsedForCompletion(t *testing.T) {
	t.Parallel()

	provider := sigmatest.NewFauxProvider(sigmatest.Script{
		Final: sigma.AssistantMessage{
			Content:    []sigma.ContentBlock{sigma.Text("It is 18 C.")},
			StopReason: sigma.StopReasonEndTurn,
		},
	})
	registry, err := sigmatest.Registry(provider)
	if err != nil {
		t.Fatalf("sigmatest.Registry returned error: %v", err)
	}

	req := sigma.Request{
		Messages: []sigma.Message{
			sigma.UserText("What is the weather?"),
			{
				Role:    sigma.RoleAssistant,
				Content: []sigma.ContentBlock{sigma.ToolCallBlock("call_weather", "weather", map[string]any{"city": "Melbourne"})},
			},
			{
				Role:       sigma.RoleTool,
				ToolCallID: "call_weather",
				Content: []sigma.ContentBlock{
					sigma.Text("18 C"),
					sigma.DocumentFileID("application/pdf", "forecast.pdf", "file_forecast"),
				},
			},
			sigma.UserText("Summarize it."),
		},
		Tools: []sigma.Tool{{
			Name:        "weather",
			Description: "Looks up weather.",
			InputSchema: sigma.Schema{"type": "object"},
		}},
	}
	data, err := sigma.MarshalRequest(req)
	if err != nil {
		t.Fatalf("MarshalRequest returned error: %v", err)
	}
	replayed, err := sigma.UnmarshalRequest(data)
	if err != nil {
		t.Fatalf("UnmarshalRequest returned error: %v", err)
	}

	client := sigma.NewClient(sigma.WithRegistry(registry))
	final, err := client.Complete(context.Background(), sigmatest.TextModel(), replayed)
	if err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}
	if got, want := final.Content[0].Text, "It is 18 C."; got != want {
		t.Fatalf("completion text = %q, want %q", got, want)
	}

	capture, ok := provider.LastRequest()
	if !ok {
		t.Fatal("faux provider did not capture request")
	}
	if got, want := len(capture.Request.Messages), len(req.Messages); got != want {
		t.Fatalf("captured message count = %d, want %d", got, want)
	}
}

func TestCrossProviderReplayAfterJSONRoundTrip(t *testing.T) {
	t.Parallel()

	source := sigma.Request{
		Messages: []sigma.Message{
			sigma.UserText("Check the forecast."),
			{
				Role:                  sigma.RoleAssistant,
				Provider:              sigma.ProviderAnthropic,
				API:                   sigma.APIAnthropicMessages,
				Model:                 "claude-sonnet",
				ProviderThinkingLevel: "high",
				Content: []sigma.ContentBlock{
					{
						Type:              sigma.ContentBlockThinking,
						ThinkingText:      "Need the weather tool.",
						Signature:         "anthropic-signature",
						ProviderSignature: "opaque-provider-signature",
					},
					sigma.Text("I will check."),
					sigma.ToolCallBlock("call_weather", "weather", map[string]any{"city": "Melbourne"}),
				},
				StopReason: sigma.StopReasonToolCalls,
			},
			sigma.ToolResult("call_weather", "18 C"),
			sigma.UserText("Now answer."),
		},
		Tools: []sigma.Tool{{
			Name:        "weather",
			Description: "Looks up weather.",
			InputSchema: sigma.Schema{"type": "object"},
		}},
	}

	data, err := sigma.MarshalRequest(source)
	if err != nil {
		t.Fatalf("MarshalRequest returned error: %v", err)
	}
	replayed, err := sigma.UnmarshalRequest(data)
	if err != nil {
		t.Fatalf("UnmarshalRequest returned error: %v", err)
	}
	if got, want := replayed.Messages[1].Content[0].ProviderSignature, "opaque-provider-signature"; got != want {
		t.Fatalf("provider signature after JSON round trip = %q, want %q", got, want)
	}

	target := sigma.Model{
		ID:            "gpt-fixture",
		Provider:      sigma.ProviderOpenAI,
		API:           sigma.APIOpenAIResponses,
		SupportsTools: true,
	}
	transformed, err := transform.Transform(transform.Input{
		TargetModel: target,
		Request:     replayed,
		Compatibility: transform.Compatibility{
			RequireToolResultName: true,
		},
	})
	if err != nil {
		t.Fatalf("Transform returned error: %v", err)
	}
	if got, want := transformed.Messages[1].Content[0].Type, sigma.ContentBlockText; got != want {
		t.Fatalf("foreign thinking block type = %q, want %q", got, want)
	}

	provider := &apiFauxProvider{
		FauxProvider: sigmatest.NewFauxProvider(sigmatest.Script{
			Final: sigma.AssistantMessage{Content: []sigma.ContentBlock{sigma.Text("It is 18 C.")}},
		}),
		api: sigma.APIOpenAIResponses,
	}
	registry := sigma.NewRegistry()
	if err := registry.RegisterTextProvider(sigma.ProviderOpenAI, provider); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	if err := registry.RegisterModel(target); err != nil {
		t.Fatalf("RegisterModel returned error: %v", err)
	}

	client := sigma.NewClient(sigma.WithRegistry(registry))
	if _, err := client.Complete(context.Background(), target, transformed); err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}
	capture, ok := provider.LastRequest()
	if !ok {
		t.Fatal("faux provider did not capture transformed request")
	}
	if got, want := capture.Request.Messages[2].ToolName, "weather"; got != want {
		t.Fatalf("transformed tool result name = %q, want %q", got, want)
	}
}

func persistedReplayRequest() sigma.Request {
	toolCall := sigma.ToolCallBlock("call_weather", "weather", map[string]any{
		"city": "Melbourne",
		"days": json.Number("1"),
	})
	toolCall.ProviderSignature = "opaque-tool-signature"
	toolResult := sigma.ToolResult("call_weather", "18 C")
	toolResult.AddedToolNames = []string{"forecast"}
	toolResult.Usage = &sigma.Usage{
		InputTokens:  11,
		OutputTokens: 6,
		Provider:     sigma.ProviderOpenAI,
		Model:        "tool-model",
		Raw: map[string]any{
			"nested": map[string]any{"cached": true},
		},
	}

	return sigma.Request{
		SystemPrompt: "Be concise.",
		Messages: []sigma.Message{
			sigma.UserContent(
				sigma.Text("What is the weather?"),
				sigma.ImageBase64("image/png", "aGVsbG8="),
				sigma.ImageURL("image/jpeg", "https://example.test/input.jpg"),
				sigma.DocumentBase64("application/pdf", "forecast.pdf", "JVBERi0xLjQ="),
			),
			{
				Role:                  sigma.RoleAssistant,
				Provider:              sigma.ProviderAnthropic,
				API:                   sigma.APIAnthropicMessages,
				Model:                 "claude-sonnet",
				ProviderThinkingLevel: "high",
				Content: []sigma.ContentBlock{
					{
						Type:              sigma.ContentBlockThinking,
						ThinkingText:      "Need current weather.",
						Signature:         "thinking-signature",
						ProviderSignature: "opaque-thinking-signature",
					},
					sigma.Text("I will check."),
					toolCall,
				},
				StopReason: sigma.StopReasonToolCalls,
				Usage:      &sigma.Usage{InputTokens: 100, OutputTokens: 23},
			},
			toolResult,
			{
				Role:       sigma.RoleAssistant,
				Content:    []sigma.ContentBlock{sigma.Text("Partial answer")},
				StopReason: sigma.StopReasonAborted,
			},
			{
				Role:       sigma.RoleAssistant,
				Content:    []sigma.ContentBlock{sigma.Text("Provider failed after partial output.")},
				StopReason: sigma.StopReasonError,
			},
		},
		Tools: []sigma.Tool{{
			Name:        "weather",
			Description: "Looks up current weather.",
			InputSchema: sigma.Schema{"type": "object"},
		}},
	}
}

func toolUsageMessages(usage *sigma.Usage) []sigma.Message {
	result := sigma.ToolResult("call_tool", "result")
	result.ToolName = "tool"
	result.Usage = usage
	return []sigma.Message{
		{
			Role:    sigma.RoleAssistant,
			Content: []sigma.ContentBlock{sigma.ToolCallBlock("call_tool", "tool", map[string]any{})},
		},
		result,
	}
}

func assertInvalidRequestError(t *testing.T, err error, wantText string) {
	t.Helper()

	var sigmaErr *sigma.Error
	if !errors.As(err, &sigmaErr) {
		t.Fatalf("error type = %T, want *sigma.Error", err)
	}
	if got, want := sigmaErr.Code, sigma.ErrorInvalidRequest; got != want {
		t.Fatalf("error code = %q, want %q", got, want)
	}
	if !strings.Contains(err.Error(), wantText) {
		t.Fatalf("error = %q, want substring %q", err.Error(), wantText)
	}
}

type apiFauxProvider struct {
	*sigmatest.FauxProvider
	api sigma.API
}

func (p *apiFauxProvider) API() sigma.API {
	return p.api
}

// Some providers reuse tool call IDs across turns, and their transcripts must
// still persist; results match the most recent call with the ID.
func TestValidateRequestAllowsToolCallIDsReusedAcrossTurns(t *testing.T) {
	t.Parallel()
	req := sigma.Request{Messages: []sigma.Message{
		{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.ToolCallBlock("call_1", "weather", map[string]any{"city": "Melbourne"})}},
		{Role: sigma.RoleTool, ToolCallID: "call_1", ToolName: "weather", Content: []sigma.ContentBlock{sigma.Text("sunny")}},
		{Role: sigma.RoleAssistant, Content: []sigma.ContentBlock{sigma.ToolCallBlock("call_1", "lookup", map[string]any{"query": "Melbourne"})}},
		{Role: sigma.RoleTool, ToolCallID: "call_1", ToolName: "lookup", Content: []sigma.ContentBlock{sigma.Text("a city")}},
	}}
	if err := sigma.ValidateRequest(req); err != nil {
		t.Fatalf("ValidateRequest returned error: %v", err)
	}
	data, err := sigma.MarshalRequest(req)
	if err != nil {
		t.Fatalf("MarshalRequest returned error: %v", err)
	}
	if _, err := sigma.UnmarshalRequest(data); err != nil {
		t.Fatalf("UnmarshalRequest returned error: %v", err)
	}
}

func TestPersistReasoningItemWithoutSummary(t *testing.T) {
	t.Parallel()
	block := sigma.Thinking("", "")
	block.ProviderMetadata = map[string]any{"id": "rs_1"}
	req := sigma.Request{Messages: []sigma.Message{{Role: sigma.RoleAssistant, Provider: sigma.ProviderOpenAI, API: sigma.APIOpenAIResponses, Model: "test", Content: []sigma.ContentBlock{block}}}}
	data, err := sigma.MarshalRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := sigma.UnmarshalRequest(data)
	if err != nil || saved.Messages[0].Content[0].ProviderMetadata["id"] != "rs_1" {
		t.Fatalf("lost reasoning item: %s, %v", data, err)
	}
	req.Messages[0].API = sigma.APIOpenAICompletions
	if err := sigma.ValidateRequest(req); err == nil {
		t.Fatal("accepted empty thinking for a different API")
	}
	for _, metadata := range []map[string]any{
		{"id": "rs_1", "responses_stored": "false"},
		{"responses_stored": true},
	} {
		req.Messages[0].Content[0].ProviderMetadata = metadata
		if err := sigma.ValidateRequest(req); err == nil {
			t.Fatalf("accepted incomplete routed reference %v", metadata)
		}
	}
	req.Messages[0].API = sigma.APIAzureOpenAIResponses
	block.ProviderMetadata = map[string]any{"item_id": "rs_2"}
	req.Messages[0].Content[0] = block
	if err := sigma.ValidateRequest(req); err != nil {
		t.Fatal(err)
	}
	for _, metadata := range []map[string]any{{"item_id": 42}, {"item_id": ""}, {"other": "rs_1"}} {
		req.Messages[0].Content[0].ProviderMetadata = metadata
		if err := sigma.ValidateRequest(req); err == nil {
			t.Fatalf("accepted empty thinking with metadata %v", metadata)
		}
	}
}

func TestMarshalRequestRejectsNonObjectByteSchemas(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{`null`, `"{\"type\":\"object\"}"`, `[]`, `true`} {
		t.Run(raw, func(t *testing.T) {
			t.Parallel()
			ptr := json.RawMessage(raw)
			for _, schema := range []any{[]byte(raw), json.RawMessage(raw), &ptr} {
				req := sigma.Request{Tools: []sigma.Tool{{Name: "read", InputSchema: schema}}}
				if _, err := sigma.ValidateToolCall(req.Tools, sigma.ToolCall{Name: "read", Arguments: `{}`}); !errors.Is(err, sigma.ErrToolValidation) {
					t.Fatalf("expected invalid %T schema before persistence, got %v", schema, err)
				}
				_, err := sigma.MarshalRequest(req)
				assertInvalidRequestError(t, err, "schema must be a JSON object")
			}
		})
	}
	t.Run("nil pointer raw message", func(t *testing.T) {
		t.Parallel()
		var ptr *json.RawMessage
		_, err := sigma.MarshalRequest(sigma.Request{Tools: []sigma.Tool{{Name: "read", InputSchema: ptr}}})
		assertInvalidRequestError(t, err, "schema must be a JSON object")
	})
	t.Run("malformed pointer raw message", func(t *testing.T) {
		t.Parallel()
		ptr := json.RawMessage(`{invalid`)
		_, err := sigma.MarshalRequest(sigma.Request{Tools: []sigma.Tool{{Name: "read", InputSchema: &ptr}}})
		assertInvalidRequestError(t, err, "tool 0 input schema")
	})
}

func TestByteSchemasSurviveRequestPersistence(t *testing.T) {
	t.Parallel()
	schema := []byte(`{"type":"object","properties":{"key":{"const":9007199254740993}},"required":["key"]}`)
	req := sigma.Request{Tools: []sigma.Tool{{Name: "read", InputSchema: schema}, {Name: "write", InputSchema: schema}}}
	data, err := sigma.MarshalRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := sigma.UnmarshalRequest(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range req.Tools {
		if _, ok := tool.InputSchema.([]byte); !ok {
			t.Fatal("marshal changed caller's schema")
		}
		if _, err := sigma.ValidateToolCall(saved.Tools, sigma.ToolCall{Name: tool.Name, Arguments: `{"key":9007199254740993}`}); err != nil {
			t.Fatal(err)
		}
		if _, err := sigma.ValidateToolCall(saved.Tools, sigma.ToolCall{Name: tool.Name, Arguments: `{}`}); err == nil {
			t.Fatal("lost required key")
		}
	}
}
