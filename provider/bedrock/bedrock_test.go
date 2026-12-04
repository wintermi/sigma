// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/goldentest"
)

func TestRegisterReportsConverseStreamAPI(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	providerID := sigma.ProviderID("bedrock-compatible")
	if err := Register(registry, providerID, WithConverseStreamClient(&fakeConverseClient{}), WithCredentialDetector(fakeCredentialDetector{})); err != nil {
		t.Fatalf("Register returned error: %v", err)
	}
	if err := registry.RegisterModel(bedrockTestModel(providerID)); err != nil {
		t.Fatalf("RegisterModel returned error: %v", err)
	}

	providers := registry.ListProviders()
	if got, want := providers[0].TextAPI, sigma.APIBedrockConverseStream; got != want {
		t.Fatalf("provider API = %q, want %q", got, want)
	}
}

func TestConversePayloadMapsMessagesToolsImagesThinkingAndCache(t *testing.T) {
	t.Parallel()

	imageData := "aGVsbG8="
	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	model.Name = "Claude Sonnet 4.5"
	maxTokens := 256
	temperature := 0.2
	req := sigma.Request{
		SystemPrompt: "You are helpful.",
		Messages: []sigma.Message{
			sigma.UserContent(
				sigma.Text("Describe this"),
				sigma.ImageBase64("image/png", imageData),
			),
			{
				Role: sigma.RoleAssistant,
				Content: []sigma.ContentBlock{
					sigma.Thinking("checking", "sig_123"),
					sigma.Text("I can inspect it."),
					sigma.ToolCallBlock("tool_1", "lookup", map[string]any{"id": "abc"}),
				},
			},
			{
				Role:       sigma.RoleTool,
				ToolCallID: "tool_1",
				Content:    []sigma.ContentBlock{sigma.Text("found")},
			},
		},
		Tools: []sigma.Tool{{
			Name:        "lookup",
			Description: "Look up an item",
			InputSchema: sigma.Schema{
				"type":       "object",
				"properties": map[string]any{"id": map[string]any{"type": "string"}},
				"required":   []any{"id"},
			},
		}},
	}
	payload, err := conversePayload(model, req, sigma.Options{
		MaxTokens:            &maxTokens,
		Temperature:          &temperature,
		CacheRetention:       sigma.CacheRetentionEphemeral,
		ThinkingBudgetTokens: intPtr(1024),
		Metadata:             map[string]any{"trace": "abc", "ignored": 12},
	}, Config{
		ModelID: "anthropic.claude-3-5-sonnet-20240620-v1:0",
	})
	if err != nil {
		t.Fatalf("conversePayload returned error: %v", err)
	}

	goldentest.AssertJSON(t, payload, "provider/bedrock/converse/rich_payload.json")
}

func TestConversePayloadSynthesizesUnansweredToolCallsBeforeUserTurn(t *testing.T) {
	t.Parallel()

	payload, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		sigma.Request{Messages: []sigma.Message{
			{
				Role: sigma.RoleAssistant,
				Content: []sigma.ContentBlock{
					sigma.ToolCallBlock("call_abandoned", "lookup", map[string]any{"query": "weather"}),
				},
			},
			sigma.UserText("Skip the lookup."),
		}},
		sigma.Options{},
		Config{ModelID: "anthropic.claude-3-5-sonnet-20240620-v1:0"},
	)
	if err != nil {
		t.Fatalf("conversePayload returned error: %v", err)
	}

	// The synthetic tool result and the user text share one user turn, as
	// Converse requires roles to alternate.
	if got, want := len(payload.Messages), 2; got != want {
		t.Fatalf("message count = %d, want %d", got, want)
	}
	if got, want := payload.Messages[0].Role, "assistant"; got != want {
		t.Fatalf("assistant role = %q, want %q", got, want)
	}
	toolResult := payload.Messages[1].Content[0].ToolResult
	if got, want := payload.Messages[1].Role, "user"; got != want {
		t.Fatalf("tool result message role = %q, want %q", got, want)
	}
	if got, want := toolResult.ToolUseID, "call_abandoned"; got != want {
		t.Fatalf("synthetic tool id = %q, want %q", got, want)
	}
	if got, want := toolResult.Status, "error"; got != want {
		t.Fatalf("synthetic status = %q, want %q", got, want)
	}
	if got, want := toolResult.Content[0].Text, "No result provided"; got != want {
		t.Fatalf("synthetic text = %q, want %q", got, want)
	}
	if got, want := payload.Messages[1].Content[1].Text, "Skip the lookup."; got != want {
		t.Fatalf("user text = %q, want %q", got, want)
	}
}

func TestConversePayloadNormalizesProviderText(t *testing.T) {
	t.Parallel()

	invalid := invalidProviderText()
	payload, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		sigma.Request{
			SystemPrompt: "system" + invalid,
			Messages: []sigma.Message{
				{Role: sigma.RoleDeveloper, Content: []sigma.ContentBlock{sigma.Text("developer" + invalid)}},
				sigma.UserText("user" + invalid),
				{
					Role: sigma.RoleAssistant,
					Content: []sigma.ContentBlock{
						sigma.Text("assistant" + invalid),
						sigma.Thinking("thinking"+invalid, "sig"),
						sigma.ToolCallBlock("call_invalid", "lookup", map[string]any{"query": "weather"}),
					},
				},
				{Role: sigma.RoleTool, ToolCallID: "call_invalid", ToolName: "lookup", Content: []sigma.ContentBlock{sigma.Text("tool" + invalid)}},
			},
			Tools: []sigma.Tool{{Name: "lookup", InputSchema: sigma.Schema{"type": "object"}}},
		},
		sigma.Options{},
		Config{ModelID: "anthropic.claude-3-5-sonnet-20240620-v1:0"},
	)
	if err != nil {
		t.Fatalf("conversePayload returned error: %v", err)
	}

	if got, want := payload.System[0].Text, "systemclean"; got != want {
		t.Fatalf("system text = %q, want %q", got, want)
	}
	if got, want := payload.Messages[0].Content[0].Text, "developerclean"; got != want {
		t.Fatalf("developer text = %q, want %q", got, want)
	}
	// The developer and user messages share one user turn.
	if got, want := payload.Messages[0].Content[1].Text, "userclean"; got != want {
		t.Fatalf("user text = %q, want %q", got, want)
	}
	if got, want := payload.Messages[1].Content[0].Text, "assistantclean"; got != want {
		t.Fatalf("assistant text = %q, want %q", got, want)
	}
	if got, want := payload.Messages[1].Content[1].Reasoning.Text, "thinkingclean"; got != want {
		t.Fatalf("thinking text = %q, want %q", got, want)
	}
	if got, want := payload.Messages[2].Content[0].ToolResult.Content[0].Text, "toolclean"; got != want {
		t.Fatalf("tool text = %q, want %q", got, want)
	}
}

func TestConversePayloadReplacesBlankTextAndDropsBlankReplayBlocks(t *testing.T) {
	t.Parallel()

	payload, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		sigma.Request{
			Messages: []sigma.Message{
				sigma.UserText("  \t\n"),
				{
					Role: sigma.RoleAssistant,
					Content: []sigma.ContentBlock{
						sigma.Text("   "),
						sigma.Text("kept"),
					},
				},
				{
					Role:    sigma.RoleAssistant,
					Content: []sigma.ContentBlock{sigma.Text("")},
				},
				{
					Role: sigma.RoleAssistant,
					Content: []sigma.ContentBlock{
						sigma.ToolCallBlock("call_blank", "lookup", map[string]any{"query": "weather"}),
					},
				},
				{Role: sigma.RoleTool, ToolCallID: "call_blank", ToolName: "lookup", Content: []sigma.ContentBlock{sigma.Text(" ")}},
			},
			Tools: []sigma.Tool{{Name: "lookup", InputSchema: sigma.Schema{"type": "object"}}},
		},
		sigma.Options{},
		Config{ModelID: "anthropic.claude-3-5-sonnet-20240620-v1:0"},
	)
	if err != nil {
		t.Fatalf("conversePayload returned error: %v", err)
	}

	// The all-blank assistant turn is dropped, and the two assistant turns
	// around it share one turn.
	if got, want := len(payload.Messages), 3; got != want {
		t.Fatalf("messages = %d, want %d (all-blank assistant turn dropped)", got, want)
	}
	if got, want := payload.Messages[0].Content[0].Text, emptyTextPlaceholder; got != want {
		t.Fatalf("blank user text = %q, want placeholder %q", got, want)
	}
	assistant := payload.Messages[1]
	if got, want := len(assistant.Content), 2; got != want {
		t.Fatalf("assistant blocks = %d, want %d (blank text dropped)", got, want)
	}
	if got, want := assistant.Content[0].Text, "kept"; got != want {
		t.Fatalf("assistant text = %q, want %q", got, want)
	}
	if assistant.Content[1].ToolUse == nil {
		t.Fatalf("assistant blocks = %+v, want the text then the tool use", assistant.Content)
	}
	toolResult := payload.Messages[2].Content[0].ToolResult
	if toolResult == nil {
		t.Fatal("tool result block missing")
	}
	if got, want := toolResult.Content[0].Text, emptyTextPlaceholder; got != want {
		t.Fatalf("blank tool result text = %q, want placeholder %q", got, want)
	}
}

func TestConverseReplaySanitizesInvalidUTF8AndRejectsUnsupportedBlocks(t *testing.T) {
	t.Parallel()

	invalidUTF8 := string([]byte{0xff})
	userContent, err := converseInputContent([]sigma.ContentBlock{sigma.Text(invalidUTF8)})
	if err != nil {
		t.Fatalf("converseInputContent returned error: %v", err)
	}
	if got, want := userContent[0].Text, emptyTextPlaceholder; got != want {
		t.Fatalf("invalid UTF-8 user text = %q, want placeholder %q", got, want)
	}

	assistantContent, err := converseAssistantContent(bedrockTestModel(sigma.ProviderAmazonBedrock), []sigma.ContentBlock{sigma.Text(invalidUTF8)})
	if err != nil {
		t.Fatalf("converseAssistantContent returned error: %v", err)
	}
	if got := len(assistantContent); got != 0 {
		t.Fatalf("invalid UTF-8 assistant blocks = %d, want dropped", got)
	}

	toolContent, err := converseToolResultContent([]sigma.ContentBlock{sigma.Text(invalidUTF8)})
	if err != nil {
		t.Fatalf("converseToolResultContent returned error: %v", err)
	}
	if got, want := toolContent[0].Text, emptyTextPlaceholder; got != want {
		t.Fatalf("invalid UTF-8 tool text = %q, want placeholder %q", got, want)
	}

	unsupported := sigma.DocumentBase64("application/pdf", "input.pdf", "JVBERi0xLjQ=")
	for _, tt := range []struct {
		name    string
		convert func([]sigma.ContentBlock) error
		want    string
	}{
		{
			name: "user",
			convert: func(blocks []sigma.ContentBlock) error {
				_, err := converseInputContent(blocks)
				return err
			},
			want: "unsupported user content block",
		},
		{
			name: "assistant",
			convert: func(blocks []sigma.ContentBlock) error {
				_, err := converseAssistantContent(bedrockTestModel(sigma.ProviderAmazonBedrock), blocks)
				return err
			},
			want: "unsupported assistant content block",
		},
		{
			name: "tool result",
			convert: func(blocks []sigma.ContentBlock) error {
				_, err := converseToolResultContent(blocks)
				return err
			},
			want: "unsupported tool result content block",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.convert([]sigma.ContentBlock{unsupported})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("conversion error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestBedrockOptionsOverrideProviderOptionsAndMapToolChoice(t *testing.T) {
	t.Parallel()

	topP := 0.7
	payload, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		sigma.Request{
			Messages: []sigma.Message{sigma.UserText("hi")},
			Tools: []sigma.Tool{{
				Name:        "lookup",
				Description: "Look up records",
				InputSchema: sigma.Schema{"type": "object"},
			}},
		},
		sigma.Options{
			ToolChoice: sigma.ToolChoiceNone,
			BedrockOptions: &sigma.BedrockOptions{
				ToolChoice:                   &sigma.BedrockToolChoice{Type: sigma.BedrockToolChoiceTool, Name: "lookup"},
				TopP:                         &topP,
				StopSequences:                []string{"typed-stop"},
				RequestMetadata:              map[string]string{"trace": "typed"},
				AdditionalModelRequestFields: map[string]any{"field": "typed"},
				AdditionalModelResponseFieldPaths: []string{
					"/stop_sequence",
				},
			},
			ProviderOptions: map[sigma.ProviderID]map[string]any{
				sigma.ProviderAmazonBedrock: {
					providerOptionToolChoice:                   "auto",
					providerOptionTopP:                         0.2,
					providerOptionStopSequences:                []string{"provider-stop"},
					providerOptionRequestMetadata:              map[string]any{"trace": "provider"},
					providerOptionAdditionalModelRequestFields: map[string]any{"field": "provider"},
					providerOptionAdditionalResponsePaths:      []string{"/provider"},
				},
			},
		},
		Config{ModelID: "model"},
	)
	if err != nil {
		t.Fatalf("conversePayload returned error: %v", err)
	}
	if payload.ToolChoice == nil || payload.ToolChoice.Type != sigma.BedrockToolChoiceTool || payload.ToolChoice.Name != "lookup" {
		t.Fatalf("tool choice = %+v, want named lookup", payload.ToolChoice)
	}
	if payload.InferenceConfig == nil || payload.InferenceConfig.TopP == nil || *payload.InferenceConfig.TopP != 0.7 {
		t.Fatalf("top_p = %+v, want 0.7", payload.InferenceConfig)
	}
	if got, want := payload.InferenceConfig.StopSequences, []string{"typed-stop"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("stop sequences = %v, want %v", got, want)
	}
	if got, want := payload.RequestMetadata["trace"], "typed"; got != want {
		t.Fatalf("request metadata trace = %q, want %q", got, want)
	}
	if got, want := payload.AdditionalModelRequestFields["field"], "typed"; got != want {
		t.Fatalf("additional field = %v, want %v", got, want)
	}
	if got, want := payload.AdditionalModelResponseFieldPaths, []string{"/stop_sequence"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("response field paths = %v, want %v", got, want)
	}

	input, err := awsConverseInput(payload)
	if err != nil {
		t.Fatalf("awsConverseInput returned error: %v", err)
	}
	toolConfig := input["toolConfig"].(map[string]any)
	if got, want := toolConfig["toolChoice"], map[string]any{"tool": map[string]any{"name": "lookup"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("tool choice body = %#v, want %#v", got, want)
	}
}

func TestBedrockToolChoiceNoneOmitsToolsBeforeCapabilityCheck(t *testing.T) {
	t.Parallel()

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	model.SupportsTools = false
	payload, err := conversePayload(
		model,
		sigma.Request{
			Messages: []sigma.Message{sigma.UserText("hi")},
			Tools:    []sigma.Tool{{Name: "lookup", InputSchema: sigma.Schema{"type": "object"}}},
		},
		sigma.Options{BedrockOptions: &sigma.BedrockOptions{
			ToolChoice: &sigma.BedrockToolChoice{Type: sigma.BedrockToolChoiceNone},
		}},
		Config{ModelID: "model"},
	)
	if err != nil {
		t.Fatalf("conversePayload returned error: %v", err)
	}
	if len(payload.Tools) != 0 || payload.ToolChoice != nil {
		t.Fatalf("tools = %v choice = %+v, want omitted", payload.Tools, payload.ToolChoice)
	}
}

func TestProviderNeutralBedrockToolChoice(t *testing.T) {
	t.Parallel()

	request := sigma.Request{
		Messages: []sigma.Message{sigma.UserText("Use a tool.")},
		Tools:    []sigma.Tool{{Name: "lookup", InputSchema: sigma.Schema{"type": "object"}}},
	}

	autoPayload, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		request,
		sigma.Options{ToolChoice: sigma.ToolChoiceAuto},
		Config{ModelID: "model"},
	)
	if err != nil {
		t.Fatalf("auto conversePayload returned error: %v", err)
	}
	if len(autoPayload.Tools) != 1 || autoPayload.ToolChoice == nil || autoPayload.ToolChoice.Type != sigma.BedrockToolChoiceAuto {
		t.Fatalf("auto tools = %v choice = %+v, want one tool and auto", autoPayload.Tools, autoPayload.ToolChoice)
	}

	nonePayload, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		request,
		sigma.Options{ToolChoice: sigma.ToolChoiceNone},
		Config{ModelID: "model"},
	)
	if err != nil {
		t.Fatalf("none conversePayload returned error: %v", err)
	}
	if len(nonePayload.Tools) != 0 || nonePayload.ToolChoice != nil {
		t.Fatalf("none tools = %v choice = %+v, want omitted", nonePayload.Tools, nonePayload.ToolChoice)
	}

	replayPayload, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		sigma.Request{Messages: []sigma.Message{
			{
				Role:    sigma.RoleAssistant,
				Content: []sigma.ContentBlock{sigma.ToolCallBlock("tool_a", "lookup", map[string]any{"query": "weather"})},
			},
			{
				Role:       sigma.RoleTool,
				ToolCallID: "tool_a",
				ToolName:   "lookup",
				Content:    []sigma.ContentBlock{sigma.Text("sunny")},
			},
			sigma.UserText("continue"),
		}},
		sigma.Options{ToolChoice: sigma.ToolChoiceNone},
		Config{ModelID: "model"},
	)
	if err != nil {
		t.Fatalf("replay conversePayload returned error: %v", err)
	}
	// Bedrock requires a toolConfig for tool history, so the replayed tools are
	// declared without a tool choice.
	if len(replayPayload.Tools) != 1 || replayPayload.ToolChoice != nil {
		t.Fatalf("replay tools = %v choice = %+v, want the replayed tool without a choice", replayPayload.Tools, replayPayload.ToolChoice)
	}
}

func TestBedrockThinkingPayloadVariants(t *testing.T) {
	t.Parallel()

	disabled := false
	enabled := true
	tests := []struct {
		name   string
		model  sigma.Model
		opts   sigma.Options
		config Config
		want   map[string]any
	}{
		{
			name: "adaptive claude",
			model: func() sigma.Model {
				model := bedrockTestModel(sigma.ProviderAmazonBedrock)
				model.ID = "global.anthropic.claude-opus-4-8-v1"
				model.Name = "Claude Opus 4.8"
				return model
			}(),
			opts: sigma.Options{ReasoningLevel: sigma.ThinkingLevelXHigh},
			want: map[string]any{
				"thinking": map[string]any{
					"type": "adaptive", "display": "summarized",
					"block_binding": map[string]any{"prefix_mismatch_behavior": "drop_block"},
				},
				"output_config":  map[string]any{"effort": "xhigh"},
				"anthropic_beta": []string{"thinking-binding-controls-2026-08-01"},
			},
		},
		{
			name: "adaptive Claude Opus 5 profile",
			model: func() sigma.Model {
				model := bedrockTestModel(sigma.ProviderAmazonBedrock)
				model.ID = "global.anthropic.claude-opus-5"
				model.Name = "Claude Opus 5 (Global)"
				return model
			}(),
			opts: sigma.Options{ReasoningLevel: sigma.ThinkingLevelXHigh},
			want: map[string]any{
				"thinking": map[string]any{
					"type": "adaptive", "display": "summarized",
					"block_binding": map[string]any{"prefix_mismatch_behavior": "drop_block"},
				},
				"output_config":  map[string]any{"effort": "xhigh"},
				"anthropic_beta": []string{"thinking-binding-controls-2026-08-01"},
			},
		},
		{
			name: "adaptive claude ignores explicit budget",
			model: func() sigma.Model {
				model := bedrockTestModel(sigma.ProviderAmazonBedrock)
				model.ID = "global.anthropic.claude-sonnet-5"
				model.Name = "Claude Sonnet 5"
				return model
			}(),
			opts: sigma.Options{
				ReasoningLevel:       sigma.ThinkingLevelMedium,
				ThinkingBudgetTokens: intPtr(8000),
				BedrockOptions:       &sigma.BedrockOptions{InterleavedThinking: &enabled},
			},
			want: map[string]any{
				"thinking": map[string]any{
					"type": "adaptive", "display": "summarized",
					"block_binding": map[string]any{"prefix_mismatch_behavior": "drop_block"},
				},
				"output_config":  map[string]any{"effort": "medium"},
				"anthropic_beta": []string{"thinking-binding-controls-2026-08-01"},
			},
		},
		{
			name: "adaptive claude with zero budget disables thinking",
			model: func() sigma.Model {
				model := bedrockTestModel(sigma.ProviderAmazonBedrock)
				model.ID = "global.anthropic.claude-sonnet-5"
				model.Name = "Claude Sonnet 5"
				return model
			}(),
			opts: sigma.Options{ThinkingBudgetTokens: intPtr(0)},
			want: map[string]any{"thinking": map[string]any{"type": "disabled"}},
		},
		{
			name: "fixed budget claude",
			model: func() sigma.Model {
				model := bedrockTestModel(sigma.ProviderAmazonBedrock)
				model.ID = "us.anthropic.claude-sonnet-4-5-20250929-v1:0"
				model.Name = "Claude Sonnet 4.5"
				return model
			}(),
			opts: sigma.Options{ReasoningLevel: sigma.ThinkingLevelMedium},
			want: map[string]any{
				"thinking":       map[string]any{"type": "enabled", "budget_tokens": 8192, "display": "summarized"},
				"anthropic_beta": []string{"interleaved-thinking-2025-05-14"},
			},
		},
		{
			name: "explicit budget without interleaved beta",
			model: func() sigma.Model {
				model := bedrockTestModel(sigma.ProviderAmazonBedrock)
				model.ID = "us.anthropic.claude-sonnet-4-5-20250929-v1:0"
				model.Name = "Claude Sonnet 4.5"
				return model
			}(),
			opts: sigma.Options{
				ThinkingBudgetTokens: intPtr(4096),
				BedrockOptions:       &sigma.BedrockOptions{InterleavedThinking: &disabled},
			},
			want: map[string]any{
				"thinking": map[string]any{"type": "enabled", "budget_tokens": 4096, "display": "summarized"},
			},
		},
		{
			name: "govcloud omits display",
			model: func() sigma.Model {
				model := bedrockTestModel(sigma.ProviderAmazonBedrock)
				model.ID = "us-gov.anthropic.claude-sonnet-4-5-20250929-v1:0"
				model.Name = "Claude Sonnet 4.5"
				return model
			}(),
			opts:   sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh},
			config: Config{Region: "us-gov-west-1"},
			want: map[string]any{
				"thinking":       map[string]any{"type": "enabled", "budget_tokens": 16384},
				"anthropic_beta": []string{"interleaved-thinking-2025-05-14"},
			},
		},
		{
			name:  "Nova low reasoning",
			model: nova2LiteTestModel(),
			opts:  sigma.Options{ReasoningLevel: sigma.ThinkingLevelLow},
			want: map[string]any{
				"reasoningConfig": map[string]any{"type": "enabled", "maxReasoningEffort": "low"},
			},
		},
		{
			name:  "Nova medium reasoning",
			model: nova2LiteTestModel(),
			opts:  sigma.Options{ReasoningLevel: sigma.ThinkingLevelMedium},
			want: map[string]any{
				"reasoningConfig": map[string]any{"type": "enabled", "maxReasoningEffort": "medium"},
			},
		},
		{
			name:  "Nova high reasoning",
			model: nova2LiteTestModel(),
			opts:  sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh},
			want: map[string]any{
				"reasoningConfig": map[string]any{"type": "enabled", "maxReasoningEffort": "high"},
			},
		},
		{
			name:  "Nova reasoning disabled",
			model: nova2LiteTestModel(),
			opts:  sigma.Options{ReasoningLevel: sigma.ThinkingLevelOff},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tt.model.MaxOutputTokens = 32768
			payload, err := conversePayload(tt.model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}, tt.opts, tt.config)
			if err != nil {
				t.Fatalf("conversePayload returned error: %v", err)
			}
			if !reflect.DeepEqual(payload.AdditionalModelRequestFields, tt.want) {
				t.Fatalf("thinking fields = %#v, want %#v", payload.AdditionalModelRequestFields, tt.want)
			}
		})
	}
}

func TestNova2LiteThinkingValidation(t *testing.T) {
	t.Parallel()

	maxTokens := 1024
	temperature := 0.2
	topP := 0.9
	tests := []struct {
		name string
		opts sigma.Options
	}{
		{name: "token budget", opts: sigma.Options{ThinkingBudgetTokens: intPtr(1024)}},
		{name: "minimal level", opts: sigma.Options{ReasoningLevel: sigma.ThinkingLevelMinimal}},
		{name: "extra high level", opts: sigma.Options{ReasoningLevel: sigma.ThinkingLevelXHigh}},
		{name: "high with max tokens", opts: sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh, MaxTokens: &maxTokens}},
		{name: "high with temperature", opts: sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh, Temperature: &temperature}},
		{name: "high with top p", opts: sigma.Options{ReasoningLevel: sigma.ThinkingLevelHigh, BedrockOptions: &sigma.BedrockOptions{TopP: &topP}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := conversePayload(nova2LiteTestModel(), sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}, tt.opts, Config{})
			if err == nil {
				t.Fatal("conversePayload returned nil error")
			}
			var sigmaErr *sigma.Error
			if !errors.As(err, &sigmaErr) {
				t.Fatalf("error type = %T, want *sigma.Error", err)
			}
			if sigmaErr.Code != sigma.ErrorUnsupported {
				t.Fatalf("error code = %q, want %q", sigmaErr.Code, sigma.ErrorUnsupported)
			}
		})
	}
}

func TestToolResultsGroupAndPreserveImages(t *testing.T) {
	t.Parallel()

	payload, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		sigma.Request{Messages: []sigma.Message{
			{
				Role:       sigma.RoleTool,
				ToolCallID: "tool_a",
				Content:    []sigma.ContentBlock{sigma.Text("alpha")},
			},
			{
				Role:       sigma.RoleTool,
				ToolCallID: "tool_b",
				Content: []sigma.ContentBlock{
					sigma.Text("beta"),
					sigma.ImageBase64("image/png", "aW1hZ2U="),
				},
			},
		}},
		sigma.Options{},
		Config{ModelID: "model"},
	)
	if err != nil {
		t.Fatalf("conversePayload returned error: %v", err)
	}
	if len(payload.Messages) != 1 {
		t.Fatalf("messages = %d, want grouped single message", len(payload.Messages))
	}
	if len(payload.Messages[0].Content) != 2 {
		t.Fatalf("tool result blocks = %d, want 2", len(payload.Messages[0].Content))
	}
	input, err := awsConverseInput(payload)
	if err != nil {
		t.Fatalf("awsConverseInput returned error: %v", err)
	}
	messages := input["messages"].([]map[string]any)
	content := messages[0]["content"].([]map[string]any)
	second := content[1]["toolResult"].(map[string]any)
	resultContent := second["content"].([]map[string]any)
	if len(resultContent) != 2 {
		t.Fatalf("second tool result content = %d, want text and image", len(resultContent))
	}
	if _, ok := resultContent[1]["image"]; !ok {
		t.Fatalf("second tool result image missing: %#v", resultContent[1])
	}
}

// Claude on Bedrock rejects error tool results containing images, so for
// Claude their images follow the turn's tool results; other models keep them.
func TestErrorToolResultImagesFollowToolResultsForClaude(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		modelID       sigma.ModelID
		wantTrailing  bool
		wantImageKept bool
	}{
		{name: "claude", modelID: "anthropic.claude-sonnet-4-5-20250929-v1:0", wantTrailing: true},
		{name: "other model", modelID: "amazon.nova-pro-v1:0", wantImageKept: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			model := bedrockTestModel(sigma.ProviderAmazonBedrock)
			model.ID = tt.modelID
			payload, err := conversePayload(
				model,
				sigma.Request{Messages: []sigma.Message{
					{
						Role:       sigma.RoleTool,
						ToolCallID: "tool_a",
						ToolName:   "screenshot",
						IsError:    true,
						Content:    []sigma.ContentBlock{sigma.Text("render failed"), sigma.ImageBase64("image/png", "aW1hZ2U=")},
					},
					{
						Role:       sigma.RoleTool,
						ToolCallID: "tool_b",
						Content:    []sigma.ContentBlock{sigma.Text("done")},
					},
				}},
				sigma.Options{},
				Config{ModelID: string(tt.modelID)},
			)
			if err != nil {
				t.Fatalf("conversePayload returned error: %v", err)
			}

			content := payload.Messages[0].Content
			var types []string
			for _, block := range content {
				if block.Type != converseBlockCachePoint {
					types = append(types, block.Type)
				}
			}
			errorResult := content[0].ToolResult
			hasImage := false
			for _, block := range errorResult.Content {
				hasImage = hasImage || block.Type == converseBlockImage
			}
			if hasImage != tt.wantImageKept {
				t.Fatalf("error tool result has image = %v, want %v", hasImage, tt.wantImageKept)
			}
			want := []string{converseBlockToolResult, converseBlockToolResult}
			if tt.wantTrailing {
				want = append(want, converseBlockText, converseBlockImage)
			}
			if !reflect.DeepEqual(types, want) {
				t.Fatalf("tool turn block types = %v, want %v", types, want)
			}
			if tt.wantTrailing && !strings.Contains(content[2].Text, "tool_a") {
				t.Fatalf("caption = %q, want it to name tool_a", content[2].Text)
			}
		})
	}
}

// Bedrock's CacheTTL enum values are "5m" and "1h"; the enum member names are
// not accepted on the wire.
func TestCachePointTTLUsesBedrockWireValue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		retention sigma.CacheRetention
		wantTTL   string
	}{
		{name: "short", retention: sigma.CacheRetentionShort, wantTTL: ""},
		{name: "long", retention: sigma.CacheRetentionLong, wantTTL: "1h"},
		{name: "persistent", retention: sigma.CacheRetentionPersistent, wantTTL: "1h"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			model := bedrockTestModel(sigma.ProviderAmazonBedrock)
			model.ID = "anthropic.claude-sonnet-4-5-20250929-v1:0"
			payload, err := conversePayload(
				model,
				sigma.Request{
					SystemPrompt: "Be brief.",
					Messages:     []sigma.Message{sigma.UserText("hello")},
				},
				sigma.Options{CacheRetention: tt.retention},
				Config{ModelID: string(model.ID)},
			)
			if err != nil {
				t.Fatalf("conversePayload returned error: %v", err)
			}

			userContent := payload.Messages[len(payload.Messages)-1].Content
			for name, blocks := range map[string][]ConverseContentBlock{"system": payload.System, "message": userContent} {
				last := blocks[len(blocks)-1]
				if last.Type != converseBlockCachePoint {
					t.Fatalf("%s last block = %q, want cache point", name, last.Type)
				}
				if got, _ := awsCachePoint(last.CachePoint)["ttl"].(string); got != tt.wantTTL {
					t.Fatalf("%s cache point ttl = %q, want %q", name, got, tt.wantTTL)
				}
			}
		})
	}
}

func TestToolCallIDsAreNormalizedForReplay(t *testing.T) {
	t.Parallel()

	payload, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		sigma.Request{Messages: []sigma.Message{
			{
				Role: sigma.RoleAssistant,
				Content: []sigma.ContentBlock{
					sigma.ToolCallBlock("call:prev/with spaces|foreign+item", "lookup", map[string]any{"query": "weather"}),
					sigma.ToolCallBlock("call:prev/with spaces|foreign-item", "lookup", map[string]any{"query": "time"}),
				},
			},
			{
				Role:       sigma.RoleTool,
				ToolCallID: "call:prev/with spaces|foreign+item",
				Content:    []sigma.ContentBlock{sigma.Text("sunny")},
			},
			{
				Role:       sigma.RoleTool,
				ToolCallID: "call:prev/with spaces|foreign-item",
				Content:    []sigma.ContentBlock{sigma.Text("10 AM")},
			},
		}},
		sigma.Options{},
		Config{ModelID: "model"},
	)
	if err != nil {
		t.Fatalf("conversePayload returned error: %v", err)
	}

	firstID := payload.Messages[0].Content[0].ToolUse.ID
	secondID := payload.Messages[0].Content[1].ToolUse.ID
	if firstID == secondID {
		t.Fatalf("normalized tool call IDs collided: %q", firstID)
	}
	if len(firstID) > 64 || len(secondID) > 64 {
		t.Fatalf("normalized IDs too long: %q %q", firstID, secondID)
	}
	toolResults := payload.Messages[1].Content
	if got, want := toolResults[0].ToolResult.ToolUseID, firstID; got != want {
		t.Fatalf("first tool result id = %q, want %q", got, want)
	}
	if got, want := toolResults[1].ToolResult.ToolUseID, secondID; got != want {
		t.Fatalf("second tool result id = %q, want %q", got, want)
	}
}

func TestReplayToolArgumentsDropEmptyKeysOnlyFromBedrockPayload(t *testing.T) {
	t.Parallel()

	toolArguments := map[string]any{
		"":     "drop root",
		"path": "/workspace/file.js",
		"edits": []any{
			map[string]any{"old": "first", "new": "updated first"},
			map[string]any{
				"":    "drop nested",
				"old": "second",
				"new": "updated second",
				"metadata": map[string]any{
					"":     "drop deep",
					"note": nil,
				},
			},
			"unchanged scalar",
			nil,
		},
		"empty": map[string]any{"": "drop only value"},
	}
	originalJSON, err := json.Marshal(toolArguments)
	if err != nil {
		t.Fatalf("encode original tool arguments: %v", err)
	}

	payload, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		sigma.Request{Messages: []sigma.Message{
			{
				Role: sigma.RoleAssistant,
				Content: []sigma.ContentBlock{
					sigma.ToolCallBlock("tool_edit", "edit", toolArguments),
				},
			},
			{
				Role:       sigma.RoleTool,
				ToolCallID: "tool_edit",
				ToolName:   "edit",
				Content:    []sigma.ContentBlock{sigma.Text("done")},
			},
			sigma.UserText("continue"),
		}},
		sigma.Options{},
		Config{ModelID: "model"},
	)
	if err != nil {
		t.Fatalf("conversePayload returned error: %v", err)
	}
	input, err := awsConverseInput(payload)
	if err != nil {
		t.Fatalf("awsConverseInput returned error: %v", err)
	}
	messages := input["messages"].([]map[string]any)
	content := messages[0]["content"].([]map[string]any)
	toolUse := content[0]["toolUse"].(map[string]any)
	wantInput := map[string]any{
		"path": "/workspace/file.js",
		"edits": []any{
			map[string]any{"old": "first", "new": "updated first"},
			map[string]any{
				"old": "second",
				"new": "updated second",
				"metadata": map[string]any{
					"note": nil,
				},
			},
			"unchanged scalar",
			nil,
		},
		"empty": map[string]any{},
	}
	if got := toolUse["input"]; !reflect.DeepEqual(got, wantInput) {
		t.Fatalf("tool input = %#v, want %#v", got, wantInput)
	}
	afterJSON, err := json.Marshal(toolArguments)
	if err != nil {
		t.Fatalf("encode caller tool arguments after conversion: %v", err)
	}
	if !bytes.Equal(afterJSON, originalJSON) {
		t.Fatalf("caller tool arguments mutated: %s, want %s", afterJSON, originalJSON)
	}
}

func TestReplayToolArgumentsRetainMalformedJSONError(t *testing.T) {
	t.Parallel()

	_, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		sigma.Request{Messages: []sigma.Message{
			{
				Role: sigma.RoleAssistant,
				Content: []sigma.ContentBlock{
					sigma.ToolCallBlock("tool_lookup", "lookup", json.RawMessage(`{"query":`)),
				},
			},
			{
				Role:       sigma.RoleTool,
				ToolCallID: "tool_lookup",
				ToolName:   "lookup",
				Content:    []sigma.ContentBlock{sigma.Text("done")},
			},
		}},
		sigma.Options{},
		Config{ModelID: "model"},
	)
	if err == nil {
		t.Fatal("conversePayload returned nil error")
	}
	if !strings.Contains(err.Error(), `tool "lookup" input`) {
		t.Fatalf("conversePayload error = %v, want tool input context", err)
	}
}

func TestReplayToolHistorySynthesizesToolConfigWithoutActiveTools(t *testing.T) {
	t.Parallel()

	payload, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		sigma.Request{Messages: []sigma.Message{
			{
				Role: sigma.RoleAssistant,
				Content: []sigma.ContentBlock{
					sigma.ToolCallBlock("tool_a", "lookup", map[string]any{"query": "weather"}),
				},
			},
			{
				Role:       sigma.RoleTool,
				ToolCallID: "tool_a",
				ToolName:   "lookup",
				Content:    []sigma.ContentBlock{sigma.Text("sunny")},
			},
			sigma.UserText("continue"),
		}},
		sigma.Options{},
		Config{ModelID: "model"},
	)
	if err != nil {
		t.Fatalf("conversePayload returned error: %v", err)
	}
	if got, want := len(payload.Tools), 1; got != want {
		t.Fatalf("replay tools = %d, want %d", got, want)
	}
	if got, want := payload.Tools[0].Name, "lookup"; got != want {
		t.Fatalf("replay tool name = %q, want %q", got, want)
	}
	if payload.ToolChoice != nil {
		t.Fatalf("tool choice = %#v, want nil for synthesized replay tools", payload.ToolChoice)
	}
	input, err := awsConverseInput(payload)
	if err != nil {
		t.Fatalf("awsConverseInput returned error: %v", err)
	}
	toolConfig := input["toolConfig"].(map[string]any)
	tools := toolConfig["tools"].([]map[string]any)
	spec := tools[0]["toolSpec"].(map[string]any)
	if got, want := spec["name"], "lookup"; got != want {
		t.Fatalf("tool spec name = %v, want %v", got, want)
	}
}

func TestConversePayloadInjectsResponseFormatTool(t *testing.T) {
	t.Parallel()

	payload, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		sigma.Request{
			Messages: []sigma.Message{sigma.UserText("return json")},
			Tools: []sigma.Tool{{
				Name:        "lookup",
				Description: "Lookup",
				InputSchema: sigma.Schema{"type": "object"},
			}},
		},
		sigma.Options{BedrockOptions: &sigma.BedrockOptions{
			ResponseFormat: map[string]any{
				"type": "json_schema",
				"json_schema": map[string]any{
					"name":   "answer",
					"schema": map[string]any{"type": "object"},
				},
			},
		}},
		Config{ModelID: "model"},
	)
	if err != nil {
		t.Fatalf("conversePayload returned error: %v", err)
	}
	if got, want := payload.Tools[0].Name, bedrockResponseFormatToolName; got != want {
		t.Fatalf("synthetic tool name = %q, want %q", got, want)
	}
	if got, want := payload.ToolChoice.Name, bedrockResponseFormatToolName; got != want {
		t.Fatalf("tool choice name = %q, want %q", got, want)
	}
	if got, want := payload.Tools[1].Name, "lookup"; got != want {
		t.Fatalf("real tool name = %q, want %q", got, want)
	}
	schema := payload.Tools[0].InputSchema.(map[string]any)
	if got, want := schema["type"], "object"; got != want {
		t.Fatalf("synthetic schema type = %v, want %v", got, want)
	}

	input, err := awsConverseInput(payload)
	if err != nil {
		t.Fatalf("awsConverseInput returned error: %v", err)
	}
	toolConfig := input["toolConfig"].(map[string]any)
	if got, want := toolConfig["toolChoice"], map[string]any{"tool": map[string]any{"name": bedrockResponseFormatToolName}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("tool choice body = %#v, want %#v", got, want)
	}
}

func TestConversePayloadRejectsResponseFormatToolNameConflict(t *testing.T) {
	t.Parallel()

	_, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		sigma.Request{
			Messages: []sigma.Message{sigma.UserText("return json")},
			Tools:    []sigma.Tool{{Name: bedrockResponseFormatToolName, InputSchema: sigma.Schema{"type": "object"}}},
		},
		sigma.Options{BedrockOptions: &sigma.BedrockOptions{ResponseFormat: sigma.Schema{"type": "object"}}},
		Config{ModelID: "model"},
	)
	if err == nil {
		t.Fatal("conversePayload returned nil error")
	}
	var sigmaErr *sigma.Error
	if !errors.As(err, &sigmaErr) {
		t.Fatalf("error type = %T, want *sigma.Error", err)
	}
	if got, want := sigmaErr.Code, sigma.ErrorInvalidOptions; got != want {
		t.Fatalf("error code = %q, want %q", got, want)
	}
}

func TestConversePayloadRejectsResponseFormatToolChoiceConflict(t *testing.T) {
	t.Parallel()

	_, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		sigma.Request{Messages: []sigma.Message{sigma.UserText("return json")}},
		sigma.Options{BedrockOptions: &sigma.BedrockOptions{
			ResponseFormat: sigma.Schema{"type": "object"},
			ToolChoice:     &sigma.BedrockToolChoice{Type: sigma.BedrockToolChoiceTool, Name: "lookup"},
		}},
		Config{ModelID: "model"},
	)
	if err == nil {
		t.Fatal("conversePayload returned nil error")
	}
	var sigmaErr *sigma.Error
	if !errors.As(err, &sigmaErr) {
		t.Fatalf("error type = %T, want *sigma.Error", err)
	}
	if got, want := sigmaErr.Code, sigma.ErrorInvalidOptions; got != want {
		t.Fatalf("error code = %q, want %q", got, want)
	}
}

func TestNoToolHistoryDoesNotSynthesizeToolConfig(t *testing.T) {
	t.Parallel()

	payload, err := conversePayload(
		bedrockTestModel(sigma.ProviderAmazonBedrock),
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hello")}},
		sigma.Options{},
		Config{ModelID: "model"},
	)
	if err != nil {
		t.Fatalf("conversePayload returned error: %v", err)
	}
	if len(payload.Tools) != 0 {
		t.Fatalf("tools = %#v, want none", payload.Tools)
	}
	input, err := awsConverseInput(payload)
	if err != nil {
		t.Fatalf("awsConverseInput returned error: %v", err)
	}
	if _, ok := input["toolConfig"]; ok {
		t.Fatalf("toolConfig = %#v, want absent", input["toolConfig"])
	}
}

func TestAWSConverseInputRejectsMaxTokensOutsideInt32(t *testing.T) {
	t.Parallel()

	maxTokens := math.MaxInt32 + 1
	_, err := awsConverseInput(ConverseRequest{
		ModelID: "bedrock-test-model",
		InferenceConfig: &ConverseInferenceConfig{
			MaxTokens: &maxTokens,
		},
	})
	if err == nil {
		t.Fatal("awsConverseInput returned nil error")
	}
	if !strings.Contains(err.Error(), "exceeds int32 range") {
		t.Fatalf("error = %v, want int32 range error", err)
	}
}

func TestCompleteUsesFakeCredentialDetectorAndClient(t *testing.T) {
	t.Parallel()

	fakeClient := &fakeConverseClient{
		stream: fakeStream(
			ConverseEvent{Kind: ConverseEventMessageStart, Role: "assistant"},
			ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 0, TextDelta: "ok"},
			ConverseEvent{Kind: ConverseEventMessageStop, StopReason: "end_turn"},
			ConverseEvent{Kind: ConverseEventMetadata, Usage: &ConverseUsage{InputTokens: 2, OutputTokens: 1, TotalTokens: 3}},
		),
	}
	providerID := sigma.ProviderID("bedrock-fake")
	model := bedrockTestModel(providerID)
	client := bedrockTestClient(t, providerID, model, fakeClient, fakeCredentialDetector{
		info: CredentialInfo{Source: CredentialSourceDefaultChain, AccessKeyID: "AKIAFAKE"},
	})

	final, err := client.Complete(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}})
	if err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}
	if got, want := final.Content[0].Text, "ok"; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
	if fakeClient.request.ModelID == "" {
		t.Fatal("fake client did not receive request")
	}
	if final.Usage == nil || final.Usage.TotalTokens != 3 {
		t.Fatalf("usage = %+v, want total tokens 3", final.Usage)
	}
	if got, want := final.ProviderMetadata["stopReason"], "end_turn"; got != want {
		t.Fatalf("raw stop reason = %v, want %v", got, want)
	}
}

func TestPrematureConverseStreamReturnsPartialFinal(t *testing.T) {
	t.Parallel()

	fakeClient := &fakeConverseClient{
		stream: fakeStream(
			ConverseEvent{Kind: ConverseEventMessageStart, Role: "assistant"},
			ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 0, TextDelta: "partial"},
		),
	}
	providerID := sigma.ProviderID("bedrock-premature-stream-test")
	model := bedrockTestModel(providerID)
	client := bedrockTestClient(t, providerID, model, fakeClient, fakeCredentialDetector{})

	final, err := client.Complete(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}})
	if err == nil || !strings.Contains(err.Error(), "stream ended before message_stop") {
		t.Fatalf("Complete error = %v, want premature message-stop error", err)
	}
	if len(final.Content) != 1 || final.Content[0].Text != "partial" {
		t.Fatalf("partial final content = %#v, want partial text", final.Content)
	}
	if _, ok := final.ProviderMetadata["stopReason"]; ok {
		t.Fatalf("raw stop reason = %v, want absent", final.ProviderMetadata["stopReason"])
	}
	classification := sigma.ClassifyError(err)
	if classification.Class != sigma.ErrorClassTransient || !classification.RetryHint.Retryable {
		t.Fatalf("classification = %#v, want retryable transient", classification)
	}
}

func TestConverseStreamPreservesUnderlyingCloseError(t *testing.T) {
	t.Parallel()

	streamErr := errors.New("bedrock transport failed")
	stream := fakeStream(ConverseEvent{Kind: ConverseEventMessageStart, Role: "assistant"})
	stream.err = streamErr
	fakeClient := &fakeConverseClient{stream: stream}
	providerID := sigma.ProviderID("bedrock-close-error-test")
	model := bedrockTestModel(providerID)
	client := bedrockTestClient(t, providerID, model, fakeClient, fakeCredentialDetector{})

	_, err := client.Complete(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}})
	if !errors.Is(err, streamErr) {
		t.Fatalf("Complete error = %v, want underlying stream error", err)
	}
}

func TestBedrockContextWindowStopIsContextOverflow(t *testing.T) {
	t.Parallel()

	fakeClient := &fakeConverseClient{
		stream: fakeStream(
			ConverseEvent{Kind: ConverseEventMessageStart, Role: "assistant"},
			ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 0, TextDelta: "partial"},
			ConverseEvent{Kind: ConverseEventMessageStop, StopReason: "model_context_window_exceeded"},
		),
	}
	providerID := sigma.ProviderID("bedrock-context-window-stop-test")
	model := bedrockTestModel(providerID)
	client := bedrockTestClient(t, providerID, model, fakeClient, fakeCredentialDetector{})

	stream := client.Stream(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}})
	_ = collectEvents(t, stream)
	err := stream.Err()
	if !errors.Is(err, sigma.ErrContextOverflow) {
		t.Fatalf("stream error = %v, want context overflow", err)
	}
	if got := sigma.ClassifyError(err).Class; got != sigma.ErrorClassContextOverflow {
		t.Fatalf("class = %q, want context overflow", got)
	}
	final, ok := stream.Final()
	if !ok || !sigma.IsContextOverflow(final, 0) {
		t.Fatalf("final = %#v, want an overflow final", final)
	}
}

func TestUnknownBedrockStopReasonReturnsProviderError(t *testing.T) {
	t.Parallel()

	fakeClient := &fakeConverseClient{
		stream: fakeStream(
			ConverseEvent{Kind: ConverseEventMessageStart, Role: "assistant"},
			ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 0, TextDelta: "partial"},
			ConverseEvent{Kind: ConverseEventMessageStop, StopReason: "service_unavailable"},
		),
	}
	providerID := sigma.ProviderID("bedrock-unknown-stop-test")
	model := bedrockTestModel(providerID)
	client := bedrockTestClient(t, providerID, model, fakeClient, fakeCredentialDetector{})

	stream := client.Stream(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}})
	_ = collectEvents(t, stream)
	err := stream.Err()
	if err == nil {
		t.Fatal("stream error was nil")
	}
	var providerErr *sigma.ProviderError
	if !errors.As(err, &providerErr) {
		t.Fatalf("error type = %T, want *sigma.ProviderError", err)
	}
	if !strings.Contains(providerErr.BodyPreview, "service_unavailable") {
		t.Fatalf("body preview = %q, want raw stop reason", providerErr.BodyPreview)
	}

	final, ok := stream.Final()
	if !ok {
		t.Fatal("stream final was not recorded")
	}
	if got, want := final.StopReason, sigma.StopReasonError; got != want {
		t.Fatalf("stop reason = %q, want %q", got, want)
	}
	if got, want := final.Content[0].Text, "partial"; got != want {
		t.Fatalf("partial text = %q, want %q", got, want)
	}
	if got, want := final.ProviderMetadata["stopReason"], "service_unavailable"; got != want {
		t.Fatalf("raw stop reason = %v, want %v", got, want)
	}
	if len(final.Diagnostics) != 1 || !strings.Contains(final.Diagnostics[0].BodyPreview, "service_unavailable") {
		t.Fatalf("diagnostics = %#v, want raw stop reason", final.Diagnostics)
	}
	classification := sigma.ClassifyError(err)
	if classification.Class != sigma.ErrorClassUnknown || classification.RetryHint.Retryable {
		t.Fatalf("classification = %#v, want non-retryable unknown", classification)
	}
}

func TestCompleteMapsNeutralStructuredOutputToResponseFormatTool(t *testing.T) {
	t.Parallel()

	fakeClient := &fakeConverseClient{}
	providerID := sigma.ProviderID("bedrock-neutral-output-test")
	model := bedrockTestModel(providerID)
	client := bedrockTestClient(t, providerID, model, fakeClient, fakeCredentialDetector{})

	_, err := client.Complete(
		context.Background(),
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("return json")}},
		sigma.WithJSONSchemaOutput("answer", sigma.Schema{"type": "object"}, true),
	)
	if err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}
	if got, want := fakeClient.request.Tools[0].Name, bedrockResponseFormatToolName; got != want {
		t.Fatalf("synthetic tool name = %q, want %q", got, want)
	}
	if got, want := fakeClient.request.ToolChoice.Name, bedrockResponseFormatToolName; got != want {
		t.Fatalf("tool choice name = %q, want %q", got, want)
	}
	schema := fakeClient.request.Tools[0].InputSchema.(map[string]any)
	if got, want := schema["type"], "object"; got != want {
		t.Fatalf("synthetic schema type = %v, want %v", got, want)
	}
}

func TestConverseRejectsProviderDefinedTools(t *testing.T) {
	t.Parallel()

	fakeClient := &fakeConverseClient{}
	providerID := sigma.ProviderID("bedrock-provider-tools-test")
	model := bedrockTestModel(providerID)
	client := bedrockTestClient(t, providerID, model, fakeClient, fakeCredentialDetector{})

	_, err := client.Complete(context.Background(), model, sigma.Request{
		Messages: []sigma.Message{sigma.UserText("Search current docs.")},
		Tools: []sigma.Tool{{
			Name:                "web_search",
			ProviderDefinedType: "web_search_20250305",
		}},
	})
	if err == nil {
		t.Fatal("Complete returned nil error")
	}
	var sigmaErr *sigma.Error
	if !errors.As(err, &sigmaErr) {
		t.Fatalf("error type = %T, want *sigma.Error", err)
	}
	if got, want := sigmaErr.Code, sigma.ErrorUnsupported; got != want {
		t.Fatalf("error code = %q, want %q", got, want)
	}
	if !strings.Contains(err.Error(), "provider-defined tool") {
		t.Fatalf("error = %v, want provider-defined tool message", err)
	}
	if fakeClient.request.ModelID != "" {
		t.Fatalf("unexpected provider request: %#v", fakeClient.request)
	}
}

func TestHTTPConverseStreamClientSignsRequestAndParsesEventStream(t *testing.T) {
	t.Parallel()

	var gotPath string
	var gotAuthorization string
	var gotCustomHeader string
	var gotAmzDate string
	var gotSecurityToken string
	var gotPayload []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		gotAuthorization = r.Header.Get("Authorization")
		gotCustomHeader = r.Header.Get("X-Custom")
		gotAmzDate = r.Header.Get("X-Amz-Date")
		gotSecurityToken = r.Header.Get("X-Amz-Security-Token")
		var err error
		gotPayload, err = io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(bedrockEventStream(
			bedrockEventStreamFrame("messageStart", []byte(`{"role":"assistant"}`)),
			bedrockEventStreamFrame("contentBlockDelta", []byte(`{"contentBlockIndex":0,"delta":{"text":"ok"}}`)),
			bedrockEventStreamFrame("messageStop", []byte(`{"stopReason":"end_turn"}`)),
			bedrockEventStreamFrame("metadata", []byte(`{"usage":{"inputTokens":2,"outputTokens":1,"totalTokens":3}}`)),
		))
	}))
	defer server.Close()

	client, err := newHTTPConverseStreamClient(context.Background(), Config{
		Region:   "us-east-1",
		Endpoint: server.URL,
	}, sigma.Options{Headers: map[string]string{
		"X-Custom":      "custom",
		"Authorization": "evil",
		"X-Amz-Date":    "evil",
	}, SuppressedHeaders: []string{
		"x-custom",
		"authorization",
	}}, CredentialInfo{
		Source:          CredentialSourceAuthResolver,
		AccessKeyID:     "AKIAFAKE",
		SecretAccessKey: "secret",
		SessionToken:    "session",
	})
	if err != nil {
		t.Fatalf("newHTTPConverseStreamClient returned error: %v", err)
	}
	stream, err := client.ConverseStream(context.Background(), ConverseRequest{
		ModelID:  "anthropic.claude-3-5-sonnet-20240620-v1:0",
		Messages: []ConverseMessage{{Role: "user", Content: []ConverseContentBlock{{Type: converseBlockText, Text: "hi"}}}},
	})
	if err != nil {
		t.Fatalf("ConverseStream returned error: %v", err)
	}
	events := readConverseEvents(stream)
	if err := stream.Err(); err != nil {
		t.Fatalf("stream err = %v", err)
	}

	if got, want := gotPath, "/model/anthropic.claude-3-5-sonnet-20240620-v1:0/converse-stream"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	if !strings.HasPrefix(gotAuthorization, "AWS4-HMAC-SHA256 Credential=AKIAFAKE/") {
		t.Fatalf("Authorization = %q, want SigV4 credential", gotAuthorization)
	}
	if gotCustomHeader != "" {
		t.Fatalf("custom header = %q, want absent", gotCustomHeader)
	}
	if gotAmzDate == "evil" {
		t.Fatalf("reserved x-amz-date header was overwritten by caller")
	}
	if got, want := gotSecurityToken, "session"; got != want {
		t.Fatalf("security token = %q, want %q", got, want)
	}
	goldentest.AssertJSON(t, gotPayload, "provider/bedrock/converse/http_payload.json")
	if got, want := eventKindsFromConverse(events), []ConverseEventKind{
		ConverseEventMessageStart,
		ConverseEventContentBlockDelta,
		ConverseEventMessageStop,
		ConverseEventMetadata,
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	if got, want := events[1].TextDelta, "ok"; got != want {
		t.Fatalf("text delta = %q, want %q", got, want)
	}
	if events[3].Usage == nil || events[3].Usage.TotalTokens != 3 {
		t.Fatalf("usage = %+v, want total tokens 3", events[3].Usage)
	}
}

func TestRequestAPIKeyUsesBedrockBearerAuthorization(t *testing.T) {
	clearAWSCredentialEnv(t)

	var gotAuthorization string
	var gotAmzDate string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthorization = r.Header.Get("Authorization")
		gotAmzDate = r.Header.Get("X-Amz-Date")
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(bedrockEventStream(
			bedrockEventStreamFrame("messageStart", []byte(`{"role":"assistant"}`)),
			bedrockEventStreamFrame("contentBlockDelta", []byte(`{"contentBlockIndex":0,"delta":{"text":"ok"}}`)),
			bedrockEventStreamFrame("messageStop", []byte(`{"stopReason":"end_turn"}`)),
		))
	}))
	t.Cleanup(server.Close)

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	client := bedrockTestClient(t, sigma.ProviderAmazonBedrock, model, nil, nil,
		WithRegion("us-east-1"),
		WithEndpoint(server.URL),
	)
	final, err := client.Complete(
		context.Background(),
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		sigma.WithAPIKey("bedrock-api-key"),
	)
	if err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}
	if got, want := final.Content[0].Text, "ok"; got != want {
		t.Fatalf("final text = %q, want %q", got, want)
	}
	if got, want := gotAuthorization, "Bearer bedrock-api-key"; got != want {
		t.Fatalf("Authorization = %q, want %q", got, want)
	}
	if gotAmzDate != "" {
		t.Fatalf("X-Amz-Date = %q, want absent for bearer auth", gotAmzDate)
	}
}

func TestSigV4CanonicalURIEncodesEscapedPathAgain(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name    string
		modelID string
		want    string
	}{
		{
			name:    "plain",
			modelID: "amazon.nova-pro",
			want:    "/model/amazon.nova-pro/converse-stream",
		},
		{
			name:    "versioned",
			modelID: "anthropic.claude-3-5-sonnet-20240620-v1:0",
			want:    "/model/anthropic.claude-3-5-sonnet-20240620-v1%3A0/converse-stream",
		},
		{
			name:    "inference profile ARN",
			modelID: "arn:aws:bedrock:us-east-1:123456789012:application-inference-profile/my-profile",
			want:    "/model/arn%3Aaws%3Abedrock%3Aus-east-1%3A123456789012%3Aapplication-inference-profile%252Fmy-profile/converse-stream",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			u, err := url.Parse(bedrockConverseStreamURL(Config{Region: "us-east-1"}, tt.modelID))
			if err != nil {
				t.Fatalf("parse URL: %v", err)
			}
			if got := sigV4CanonicalURI(u); got != tt.want {
				t.Fatalf("canonical URI = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHTTPConverseStreamClientSignsInferenceProfileARNWithEscapedPath(t *testing.T) {
	t.Parallel()

	const arn = "arn:aws:bedrock:us-east-1:123456789012:application-inference-profile/my-profile"
	requests := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read request body: %v", err)
		}
		wantPath := "/model/" + url.PathEscape(arn) + "/converse-stream"
		if got := r.URL.EscapedPath(); got != wantPath {
			t.Fatalf("escaped path = %q, want %q", got, wantPath)
		}
		assertBedrockSigV4Signature(t, r, body, "/model/arn%3Aaws%3Abedrock%3Aus-east-1%3A123456789012%3Aapplication-inference-profile%252Fmy-profile/converse-stream", "secret", "us-east-1", "bedrock")
		requests <- struct{}{}
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(bedrockEventStream(
			bedrockEventStreamFrame("messageStart", []byte(`{"role":"assistant"}`)),
			bedrockEventStreamFrame("contentBlockDelta", []byte(`{"contentBlockIndex":0,"delta":{"text":"ok"}}`)),
			bedrockEventStreamFrame("messageStop", []byte(`{"stopReason":"end_turn"}`)),
		))
	}))
	defer server.Close()

	client, err := newHTTPConverseStreamClient(context.Background(), Config{
		Region:   "us-east-1",
		Endpoint: server.URL,
	}, sigma.Options{}, CredentialInfo{
		Source:          CredentialSourceStaticCredentials,
		AccessKeyID:     "AKIAFAKE",
		SecretAccessKey: "secret",
	})
	if err != nil {
		t.Fatalf("newHTTPConverseStreamClient returned error: %v", err)
	}
	stream, err := client.ConverseStream(context.Background(), ConverseRequest{
		ModelID:  arn,
		Messages: []ConverseMessage{{Role: "user", Content: []ConverseContentBlock{{Type: converseBlockText, Text: "hi"}}}},
	})
	if err != nil {
		t.Fatalf("ConverseStream returned error: %v", err)
	}
	events := readConverseEvents(stream)
	if err := stream.Err(); err != nil {
		t.Fatalf("stream err = %v", err)
	}
	if got, want := events[1].TextDelta, "ok"; got != want {
		t.Fatalf("text delta = %q, want %q", got, want)
	}
	select {
	case <-requests:
	default:
		t.Fatal("server did not receive request")
	}
}

func TestRequestStaticCredentialsSignHTTPRequests(t *testing.T) {
	var gotAuthorization string
	var gotSecurityToken string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthorization = r.Header.Get("Authorization")
		gotSecurityToken = r.Header.Get("X-Amz-Security-Token")
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(bedrockEventStream(
			bedrockEventStreamFrame("messageStart", []byte(`{"role":"assistant"}`)),
			bedrockEventStreamFrame("contentBlockDelta", []byte(`{"contentBlockIndex":0,"delta":{"text":"ok"}}`)),
			bedrockEventStreamFrame("messageStop", []byte(`{"stopReason":"end_turn"}`)),
			bedrockEventStreamFrame("metadata", []byte(`{"usage":{"inputTokens":2,"outputTokens":1,"totalTokens":3}}`)),
		))
	}))
	defer server.Close()

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	client := bedrockTestClient(t, sigma.ProviderAmazonBedrock, model, nil, nil, WithEndpoint(server.URL))
	final, err := client.Complete(
		context.Background(),
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		WithRequestRegion("us-east-1"),
		WithRequestStaticCredentials(StaticCredentials{
			AccessKeyID:     "AKIAREQUEST",
			SecretAccessKey: "request-secret",
			SessionToken:    "request-session",
		}),
	)
	if err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}
	if got, want := final.Content[0].Text, "ok"; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
	if !strings.HasPrefix(gotAuthorization, "AWS4-HMAC-SHA256 Credential=AKIAREQUEST/") {
		t.Fatalf("Authorization = %q, want request static credential", gotAuthorization)
	}
	if got, want := gotSecurityToken, "request-session"; got != want {
		t.Fatalf("security token = %q, want %q", got, want)
	}
}

func TestEnvironmentAWSKeysSignHTTPRequests(t *testing.T) {
	clearAWSCredentialEnv(t)
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAENV")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "env-secret")
	t.Setenv("AWS_SESSION_TOKEN", "env-session")

	var gotAuthorization, gotSecurityToken string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthorization = r.Header.Get("Authorization")
		gotSecurityToken = r.Header.Get("X-Amz-Security-Token")
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(bedrockEventStream(
			bedrockEventStreamFrame("messageStart", []byte(`{"role":"assistant"}`)),
			bedrockEventStreamFrame("contentBlockDelta", []byte(`{"contentBlockIndex":0,"delta":{"text":"ok"}}`)),
			bedrockEventStreamFrame("messageStop", []byte(`{"stopReason":"end_turn"}`)),
			bedrockEventStreamFrame("metadata", []byte(`{"usage":{"inputTokens":2,"outputTokens":1,"totalTokens":3}}`)),
		))
	}))
	defer server.Close()

	// AWS keys in the environment must sign the request for a catalog Bedrock
	// model, not become a bearer token.
	model := catalogBedrockTestModel(t)
	client := bedrockTestClient(t, sigma.ProviderAmazonBedrock, model, nil, nil, WithEndpoint(server.URL))
	_, err := client.Complete(
		context.Background(),
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}},
		WithRequestRegion("us-east-1"),
	)
	if err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}
	if !strings.HasPrefix(gotAuthorization, "AWS4-HMAC-SHA256 Credential=AKIAENV/") {
		t.Fatalf("Authorization = %q, want SigV4 with the environment access key", gotAuthorization)
	}
	if got, want := gotSecurityToken, "env-session"; got != want {
		t.Fatalf("security token = %q, want %q", got, want)
	}
}

// Request static credentials are explicit for the request, so they win over
// the bearer token a catalog model resolves from the environment.
func TestRequestStaticCredentialsWinOverEnvironmentBearerToken(t *testing.T) {
	clearAWSCredentialEnv(t)
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "env-bearer")

	var gotAuthorization string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthorization = r.Header.Get("Authorization")
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(bedrockEventStream(
			bedrockEventStreamFrame("messageStart", []byte(`{"role":"assistant"}`)),
			bedrockEventStreamFrame("contentBlockDelta", []byte(`{"contentBlockIndex":0,"delta":{"text":"ok"}}`)),
			bedrockEventStreamFrame("messageStop", []byte(`{"stopReason":"end_turn"}`)),
			bedrockEventStreamFrame("metadata", []byte(`{"usage":{"inputTokens":2,"outputTokens":1,"totalTokens":3}}`)),
		))
	}))
	defer server.Close()

	model := catalogBedrockTestModel(t)
	client := bedrockTestClient(t, sigma.ProviderAmazonBedrock, model, nil, nil, WithEndpoint(server.URL))
	for name, opts := range map[string][]sigma.Option{
		"environment bearer token": {WithRequestRegion("us-east-1")},
		"request static credentials": {WithRequestRegion("us-east-1"), WithRequestStaticCredentials(StaticCredentials{
			AccessKeyID: "AKIAREQUEST", SecretAccessKey: "request-secret",
		})},
	} {
		if _, err := client.Complete(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}, opts...); err != nil {
			t.Fatalf("%s: Complete returned error: %v", name, err)
		}
		want := "Bearer env-bearer"
		if name == "request static credentials" {
			want = "AWS4-HMAC-SHA256 Credential=AKIAREQUEST/"
		}
		if !strings.HasPrefix(gotAuthorization, want) {
			t.Fatalf("%s: Authorization = %q, want prefix %q", name, gotAuthorization, want)
		}
	}
}

// catalogBedrockTestModel returns bedrockTestModel with a catalog Bedrock
// model's credential environment metadata.
func catalogBedrockTestModel(t *testing.T) sigma.Model {
	t.Helper()
	catalog, ok := sigma.DefaultRegistry().Model(sigma.ProviderAmazonBedrock, "anthropic.claude-sonnet-4-5-20250929-v1:0")
	if !ok {
		t.Fatal("catalog Bedrock model not found")
	}
	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	model.ProviderMetadata = map[string]any{sigma.MetadataAPIKeyEnvVars: catalog.ProviderMetadata[sigma.MetadataAPIKeyEnvVars]}
	return model
}

func assertBedrockSigV4Signature(t *testing.T, r *http.Request, body []byte, canonicalURI string, secretKey string, region string, service string) {
	t.Helper()

	authorization := r.Header.Get("Authorization")
	if !strings.HasPrefix(authorization, "AWS4-HMAC-SHA256 ") {
		t.Fatalf("Authorization = %q, want SigV4 header", authorization)
	}
	signedHeaders := sigV4AuthorizationParameter(t, authorization, "SignedHeaders")
	signature := sigV4AuthorizationParameter(t, authorization, "Signature")
	if signedHeaders == "" || signature == "" {
		t.Fatalf("Authorization = %q, missing signed headers or signature", authorization)
	}
	amzDate := r.Header.Get("X-Amz-Date")
	if len(amzDate) < len("20060102") {
		t.Fatalf("X-Amz-Date = %q, want SigV4 date", amzDate)
	}
	payloadHash := sha256Hex(body)
	if got := r.Header.Get("X-Amz-Content-Sha256"); got != payloadHash {
		t.Fatalf("X-Amz-Content-Sha256 = %q, want %q", got, payloadHash)
	}

	var canonicalHeaders strings.Builder
	for _, header := range strings.Split(signedHeaders, ";") {
		value := r.Header.Get(header)
		if header == "host" {
			value = r.Host
			if value == "" {
				value = r.URL.Host
			}
		}
		canonicalHeaders.WriteString(header)
		canonicalHeaders.WriteString(":")
		canonicalHeaders.WriteString(strings.TrimSpace(value))
		canonicalHeaders.WriteString("\n")
	}

	canonicalRequest := strings.Join([]string{
		r.Method,
		canonicalURI,
		r.URL.RawQuery,
		canonicalHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")
	dateStamp := amzDate[:len("20060102")]
	credentialScope := dateStamp + "/" + region + "/" + service + "/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + credentialScope + "\n" + sha256Hex([]byte(canonicalRequest))
	signingKey := hmacSHA256(hmacSHA256(hmacSHA256(hmacSHA256(
		[]byte("AWS4"+secretKey), []byte(dateStamp)),
		[]byte(region)),
		[]byte(service)),
		[]byte("aws4_request"))
	wantSignature := hex.EncodeToString(hmacSHA256(signingKey, []byte(stringToSign)))
	if signature != wantSignature {
		t.Fatalf("SigV4 signature = %q, want %q for canonical URI %q", signature, wantSignature, canonicalURI)
	}
}

func sigV4AuthorizationParameter(t *testing.T, authorization string, key string) string {
	t.Helper()

	const prefix = "AWS4-HMAC-SHA256 "
	fields := strings.Split(strings.TrimPrefix(authorization, prefix), ",")
	for _, field := range fields {
		field = strings.TrimSpace(field)
		if value, ok := strings.CutPrefix(field, key+"="); ok {
			return value
		}
	}
	return ""
}

// TestHTTPConverseStreamCloseReleasesBlockedForward is a regression test for a
// goroutine leak: forward() blocked on a bare channel send when the consumer
// stopped draining Events() (e.g. on context cancellation). Closing the stream
// must release the parked sender, not just close the HTTP body.
func TestHTTPConverseStreamCloseReleasesBlockedForward(t *testing.T) {
	// Not parallel: this test inspects the process goroutine count.
	frame := bedrockEventStream(
		bedrockEventStreamFrame("contentBlockDelta", []byte(`{"contentBlockIndex":0,"delta":{"text":"ok"}}`)),
	)
	body := newBlockingReadCloser(frame)

	baseline := runtime.NumGoroutine()
	stream := newHTTPConverseStream(body, "", "")

	// Wait until the decoder has consumed the frame; forward() then parks on the
	// channel send because nothing drains Events().
	select {
	case <-body.drained:
	case <-time.After(2 * time.Second):
		t.Fatal("converse stream never read the event frame")
	}
	// Give forward() a moment to actually reach the blocked send.
	time.Sleep(50 * time.Millisecond)

	stream.Close()

	deadline := time.Now().Add(2 * time.Second)
	for {
		if runtime.NumGoroutine() <= baseline {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("forward goroutine leaked after Close: goroutines=%d baseline=%d",
				runtime.NumGoroutine(), baseline)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// blockingReadCloser returns data once, then blocks subsequent reads until Close.
// It signals drained after the final data byte is handed to the reader so a test
// can know the decoder has the full frame before forward() parks on its send.
type blockingReadCloser struct {
	data      []byte
	off       int
	drained   chan struct{}
	closed    chan struct{}
	drainOnce sync.Once
	closeOnce sync.Once
}

func newBlockingReadCloser(data []byte) *blockingReadCloser {
	return &blockingReadCloser{
		data:    data,
		drained: make(chan struct{}),
		closed:  make(chan struct{}),
	}
}

func (b *blockingReadCloser) Read(p []byte) (int, error) {
	if b.off >= len(b.data) {
		<-b.closed
		return 0, io.EOF
	}
	n := copy(p, b.data[b.off:])
	b.off += n
	if b.off >= len(b.data) {
		b.drainOnce.Do(func() { close(b.drained) })
	}
	return n, nil
}

func (b *blockingReadCloser) Close() error {
	b.closeOnce.Do(func() { close(b.closed) })
	return nil
}

func TestHTTPConverseStreamClientRetriesAndRunsResponseHooks(t *testing.T) {
	t.Parallel()

	var attempts int
	var statuses []int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message":"retry"}`))
			return
		}
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(bedrockEventStream(bedrockEventStreamFrame("messageStop", []byte(`{"stopReason":"end_turn"}`))))
	}))
	defer server.Close()

	client, err := newHTTPConverseStreamClient(context.Background(), Config{
		Region:   "us-east-1",
		Endpoint: server.URL,
	}, sigma.Options{
		MaxRetries:    intPtr(1),
		MaxRetryDelay: durationPtrForTest(0),
		TextResponseDebugHooks: []sigma.TextResponseDebugHook{
			func(_ context.Context, debug sigma.TextResponseDebug) error {
				statuses = append(statuses, debug.StatusCode)
				return nil
			},
		},
	}, CredentialInfo{BearerToken: "bedrock-token"})
	if err != nil {
		t.Fatalf("newHTTPConverseStreamClient returned error: %v", err)
	}
	stream, err := client.ConverseStream(context.Background(), ConverseRequest{ModelID: "model"})
	if err != nil {
		t.Fatalf("ConverseStream returned error: %v", err)
	}
	_ = readConverseEvents(stream)

	if got, want := attempts, 2; got != want {
		t.Fatalf("attempts = %d, want %d", got, want)
	}
	if got, want := statuses, []int{http.StatusTooManyRequests, http.StatusOK}; !reflect.DeepEqual(got, want) {
		t.Fatalf("response hook statuses = %v, want %v", got, want)
	}
}

func TestHTTPConverseStreamClientBoundsAndClosesErrorBody(t *testing.T) {
	t.Parallel()

	body := &countingResponseBody{reader: bytes.NewReader(bytes.Repeat([]byte("x"), 8192))}
	httpClient := &http.Client{Transport: bedrockRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     make(http.Header),
			Body:       body,
			Request:    req,
		}, nil
	})}
	client, err := newHTTPConverseStreamClient(context.Background(), Config{
		Region:   "us-east-1",
		Endpoint: "https://example.test",
	}, sigma.Options{HTTPClient: httpClient}, CredentialInfo{BearerToken: "bedrock-token"})
	if err != nil {
		t.Fatalf("newHTTPConverseStreamClient returned error: %v", err)
	}

	_, err = client.ConverseStream(context.Background(), ConverseRequest{ModelID: "model"})
	if err == nil {
		t.Fatal("ConverseStream returned nil error")
	}
	if got, want := body.read, 4096; got != want {
		t.Fatalf("error body bytes read = %d, want %d", got, want)
	}
	if !body.closed {
		t.Fatal("error response body was not closed")
	}
}

func TestHTTPConverseStreamClientUsesBearerToken(t *testing.T) {
	t.Parallel()

	var gotAuthorization string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthorization = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(bedrockEventStream(bedrockEventStreamFrame("messageStop", []byte(`{"stopReason":"end_turn"}`))))
	}))
	defer server.Close()

	client, err := newHTTPConverseStreamClient(context.Background(), Config{
		Region:   "us-east-1",
		Endpoint: server.URL,
	}, sigma.Options{}, CredentialInfo{BearerToken: "bedrock-token"})
	if err != nil {
		t.Fatalf("newHTTPConverseStreamClient returned error: %v", err)
	}
	stream, err := client.ConverseStream(context.Background(), ConverseRequest{ModelID: "model"})
	if err != nil {
		t.Fatalf("ConverseStream returned error: %v", err)
	}
	_ = readConverseEvents(stream)

	if got, want := gotAuthorization, "Bearer bedrock-token"; got != want {
		t.Fatalf("Authorization = %q, want %q", got, want)
	}
}

func TestHTTPConverseStreamExceptionPreservesResponseMetadata(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		requestID string
	}{
		{name: "request ID", requestID: "req-123"},
		{name: "missing request ID"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tt.requestID != "" {
					w.Header().Set("x-amzn-requestid", tt.requestID)
				}
				w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
				_, _ = w.Write(bedrockEventStream(bedrockEventStreamExceptionFrame(
					"ThrottlingException",
					[]byte(`{"message":"slow down"}`),
				)))
			}))
			t.Cleanup(server.Close)

			model := bedrockTestModel(sigma.ProviderAmazonBedrock)
			model.ID = "model"
			client := bedrockTestClient(
				t,
				sigma.ProviderAmazonBedrock,
				model,
				nil,
				fakeCredentialDetector{info: CredentialInfo{Source: CredentialSourceBearerToken, BearerToken: "bedrock-token"}},
				WithRegion("us-east-1"),
				WithEndpoint(server.URL),
			)

			final, err := client.Complete(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}})
			if !errors.Is(err, sigma.ErrProviderResponse) {
				t.Fatalf("Complete error = %v, want ErrProviderResponse", err)
			}
			var providerErr *sigma.ProviderError
			if !errors.As(err, &providerErr) {
				t.Fatalf("Complete error type = %T, want *sigma.ProviderError", err)
			}
			if got, want := providerErr.Provider, sigma.ProviderAmazonBedrock; got != want {
				t.Fatalf("provider error provider = %q, want %q", got, want)
			}
			if got, want := providerErr.API, sigma.APIBedrockConverseStream; got != want {
				t.Fatalf("provider error API = %q, want %q", got, want)
			}
			if got, want := providerErr.Model, model.ID; got != want {
				t.Fatalf("provider error model = %q, want %q", got, want)
			}
			if got, want := providerErr.RequestID, tt.requestID; got != want {
				t.Fatalf("provider error request ID = %q, want %q", got, want)
			}
			if got, want := providerErr.ProviderCode, "ThrottlingException"; got != want {
				t.Fatalf("provider error code = %q, want %q", got, want)
			}
			if got, want := final.StopReason, sigma.StopReasonError; got != want {
				t.Fatalf("stop reason = %q, want %q", got, want)
			}
			if len(final.Diagnostics) != 1 {
				t.Fatalf("diagnostics = %#v, want one", final.Diagnostics)
			}
			diagnostic := final.Diagnostics[0]
			if got, want := diagnostic.Provider, sigma.ProviderAmazonBedrock; got != want {
				t.Fatalf("diagnostic provider = %q, want %q", got, want)
			}
			if got, want := diagnostic.API, sigma.APIBedrockConverseStream; got != want {
				t.Fatalf("diagnostic API = %q, want %q", got, want)
			}
			if got, want := diagnostic.Model, model.ID; got != want {
				t.Fatalf("diagnostic model = %q, want %q", got, want)
			}
			if got, want := diagnostic.RequestID, tt.requestID; got != want {
				t.Fatalf("diagnostic request ID = %q, want %q", got, want)
			}
			if got, want := diagnostic.ProviderCode, "ThrottlingException"; got != want {
				t.Fatalf("diagnostic provider code = %q, want %q", got, want)
			}
			classification := sigma.ClassifyError(err)
			if classification.Class != sigma.ErrorClassRateLimited || !classification.RetryHint.Retryable {
				t.Fatalf("classification = %#v, want retryable rate limit", classification)
			}
		})
	}
}

type bedrockRoundTripFunc func(*http.Request) (*http.Response, error)

func (f bedrockRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type countingResponseBody struct {
	reader *bytes.Reader
	read   int
	closed bool
}

func (b *countingResponseBody) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	b.read += n
	return n, err
}

func (b *countingResponseBody) Close() error {
	b.closed = true
	return nil
}

func TestEventStreamDecoderReportsMalformedFrame(t *testing.T) {
	t.Parallel()

	stream := newHTTPConverseStream(io.NopCloser(bytes.NewReader([]byte{0, 0, 0, 16})), "", "")
	_ = readConverseEvents(stream)
	if err := stream.Err(); err == nil {
		t.Fatal("stream error = nil, want malformed frame error")
	}
}

func TestConverseEventFromFrameParsesExceptionType(t *testing.T) {
	t.Parallel()

	event, ok := converseEventFromFrame(&eventStreamFrame{
		MessageType:   "exception",
		ExceptionType: "ThrottlingException",
		Payload:       []byte(`{"message":"slow down"}`),
	})
	if !ok {
		t.Fatal("converseEventFromFrame returned ok=false")
	}
	if event.Kind != ConverseEventError {
		t.Fatalf("event kind = %q, want error", event.Kind)
	}
	classification := sigma.ClassifyError(event.Err)
	if got, want := classification.Class, sigma.ErrorClassRateLimited; got != want {
		t.Fatalf("class = %q, want %q", got, want)
	}
	if got, want := classification.ProviderCode, "ThrottlingException"; got != want {
		t.Fatalf("provider code = %q, want %q", got, want)
	}
}

func TestHTTPConverseStreamSurfacesErrorMessageFrames(t *testing.T) {
	t.Parallel()

	headers := appendEventStreamHeader(nil, ":message-type", "error")
	headers = appendEventStreamHeader(headers, ":error-code", "InternalServerException")
	headers = appendEventStreamHeader(headers, ":error-message", "stream failed")
	stream := newHTTPConverseStream(io.NopCloser(bytes.NewReader(bedrockEventStreamFrameWithHeaders(headers, nil))), "", "")
	events := readConverseEvents(stream)

	var errEvent *ConverseEvent
	for i := range events {
		if events[i].Kind == ConverseEventError {
			errEvent = &events[i]
		}
	}
	if errEvent == nil {
		t.Fatalf("events = %#v, want an error event", events)
	}
	classification := sigma.ClassifyError(errEvent.Err)
	if got, want := classification.ProviderCode, "InternalServerException"; got != want {
		t.Fatalf("provider code = %q, want %q", got, want)
	}
	if !strings.Contains(errEvent.Err.Error(), "stream failed") {
		t.Fatalf("error = %v, want the frame's error message", errEvent.Err)
	}
}

func TestHTTPConverseStreamDecodesScalarRedactedReasoning(t *testing.T) {
	t.Parallel()

	want := base64.StdEncoding.EncodeToString([]byte("encrypted reasoning"))
	frame := bedrockEventStreamFrame("contentBlockDelta", []byte(`{"contentBlockIndex":0,"delta":{"reasoningContent":{"redactedContent":"`+want+`"}}}`))
	stream := newHTTPConverseStream(io.NopCloser(bytes.NewReader(frame)), "", "")
	events := readConverseEvents(stream)

	if err := stream.Err(); err != nil {
		t.Fatalf("stream error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("event count = %d, want 1", len(events))
	}
	if got := events[0].RedactedThinking; got != want {
		t.Fatalf("redacted thinking = %q, want %q", got, want)
	}
}

func TestAWSReasoningBlockUsesRedactedContent(t *testing.T) {
	t.Parallel()

	want := base64.StdEncoding.EncodeToString([]byte("opaque"))
	block := awsReasoningBlock(&ConverseReasoningBlock{Redacted: true, ProviderSignature: want})
	reasoning := block["reasoningContent"].(map[string]any)
	if got := reasoning["redactedContent"]; got != want {
		t.Fatalf("redacted content = %v, want %q", got, want)
	}
	if _, ok := reasoning["redactedReasoning"]; ok {
		t.Fatalf("redactedReasoning was sent: %#v", reasoning)
	}
}

func TestAWSContentBlocksReplayRedactedReasoningBeforeToolUse(t *testing.T) {
	t.Parallel()

	want := base64.StdEncoding.EncodeToString([]byte("opaque encrypted reasoning"))
	redacted := sigma.Thinking("", "")
	redacted.Redacted = true
	redacted.ProviderSignature = want
	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	model.Name = "Claude Sonnet 4.5"
	content, err := converseAssistantContent(model, []sigma.ContentBlock{
		redacted,
		sigma.ToolCallBlock("tool-1", "read", map[string]any{"path": "/tmp/a.txt"}),
	})
	if err != nil {
		t.Fatalf("converseAssistantContent returned error: %v", err)
	}
	wire, err := awsContentBlocks(content)
	if err != nil {
		t.Fatalf("awsContentBlocks returned error: %v", err)
	}
	if len(wire) != 2 {
		t.Fatalf("wire block count = %d, want 2", len(wire))
	}
	reasoning := wire[0]["reasoningContent"].(map[string]any)
	if got := reasoning["redactedContent"]; got != want {
		t.Fatalf("redacted content = %v, want %q", got, want)
	}
	tool := wire[1]["toolUse"].(map[string]any)
	if got, want := tool["toolUseId"], "tool-1"; got != want {
		t.Fatalf("tool use ID = %v, want %q", got, want)
	}
}

func TestConverseAssistantContentDropsInvalidRedactedReasoning(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		signature string
	}{
		{name: "empty"},
		{name: "malformed", signature: "not base64"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			redacted := sigma.Thinking("", "")
			redacted.Redacted = true
			redacted.ProviderSignature = tt.signature
			content, err := converseAssistantContent(bedrockTestModel(sigma.ProviderAmazonBedrock), []sigma.ContentBlock{redacted, sigma.Text("answer")})
			if err != nil {
				t.Fatalf("converseAssistantContent returned error: %v", err)
			}
			if len(content) != 1 || content[0].Type != converseBlockText || content[0].Text != "answer" {
				t.Fatalf("content = %#v, want only valid text sibling", content)
			}
		})
	}
}

func TestStreamingCombinesRedactedReasoningWithoutVisibleEvents(t *testing.T) {
	t.Parallel()

	redacted := []byte("opaque encrypted reasoning")
	stream := fakeStream(
		ConverseEvent{Kind: ConverseEventMessageStart, Role: "assistant"},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 0, RedactedThinking: base64.StdEncoding.EncodeToString(redacted[:7])},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 0, RedactedThinking: base64.StdEncoding.EncodeToString(redacted[7:])},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 1, TextDelta: "done"},
		ConverseEvent{Kind: ConverseEventMessageStop, StopReason: "end_turn"},
	)
	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	client := bedrockTestClient(t, model.Provider, model, &fakeConverseClient{stream: stream}, fakeCredentialDetector{})

	sigmaStream := client.Stream(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}})
	events := collectEvents(t, sigmaStream)
	if err := sigmaStream.Err(); err != nil {
		t.Fatalf("stream error = %v", err)
	}
	final, ok := sigmaStream.Final()
	if !ok {
		t.Fatal("stream final was not recorded")
	}
	if got, want := eventKinds(events), []sigma.EventKind{
		sigma.EventKindStart,
		sigma.EventKindTextStart,
		sigma.EventKindTextDelta,
		sigma.EventKindTextEnd,
		sigma.EventKindDone,
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("event kinds = %v, want %v", got, want)
	}
	if len(final.Content) != 2 {
		t.Fatalf("final content count = %d, want 2", len(final.Content))
	}
	thinking := final.Content[0]
	if thinking.Type != sigma.ContentBlockThinking || !thinking.Redacted || thinking.ThinkingText != "" || thinking.Signature != "" {
		t.Fatalf("redacted thinking = %#v, want opaque redacted block", thinking)
	}
	if got, want := thinking.ProviderSignature, base64.StdEncoding.EncodeToString(redacted); got != want {
		t.Fatalf("provider signature = %q, want %q", got, want)
	}
	if got, want := final.Content[1].Text, "done"; got != want {
		t.Fatalf("final text = %q, want %q", got, want)
	}
}

func TestStreamingRejectsMalformedRedactedReasoning(t *testing.T) {
	t.Parallel()

	stream := fakeStream(
		ConverseEvent{Kind: ConverseEventMessageStart, Role: "assistant"},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 0, TextDelta: "partial"},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 1, RedactedThinking: base64.StdEncoding.EncodeToString([]byte("incomplete"))},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 1, RedactedThinking: "not base64"},
	)
	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	client := bedrockTestClient(t, model.Provider, model, &fakeConverseClient{stream: stream}, fakeCredentialDetector{})

	sigmaStream := client.Stream(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}})
	_ = collectEvents(t, sigmaStream)
	if !errors.Is(sigmaStream.Err(), sigma.ErrProviderResponse) {
		t.Fatalf("stream error = %v, want ErrProviderResponse", sigmaStream.Err())
	}
	final, ok := sigmaStream.Final()
	if !ok {
		t.Fatal("stream final was not recorded")
	}
	if len(final.Content) != 1 || final.Content[0].Text != "partial" {
		t.Fatalf("final content = %#v, want retained partial text only", final.Content)
	}
	if len(final.Diagnostics) != 1 {
		t.Fatalf("final diagnostics = %#v, want one provider diagnostic", final.Diagnostics)
	}
}

func TestStreamingMapsThinkingToolCallsUsageAndStopReason(t *testing.T) {
	t.Parallel()

	stream := fakeStream(
		ConverseEvent{Kind: ConverseEventMessageStart, Role: "assistant"},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 0, ThinkingDelta: "plan"},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 0, ThinkingSignature: "si"},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 0, ThinkingSignature: "g"},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 1, TextDelta: "Use "},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 1, TextDelta: "tool"},
		ConverseEvent{Kind: ConverseEventContentBlockStart, ContentBlockIndex: 2, ToolUseID: "tool_1", ToolName: "lookup"},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 2, ToolInputDelta: "{\"id\""},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 2, ToolInputDelta: ":\"abc\"}"},
		ConverseEvent{Kind: ConverseEventMetadata, Usage: &ConverseUsage{InputTokens: 7, OutputTokens: 5, TotalTokens: 12, CacheReadInputTokens: 3, Raw: map[string]any{"inputTokens": float64(7), "cacheReadInputTokens": float64(3)}}},
		ConverseEvent{Kind: ConverseEventMessageStop, StopReason: "tool_use"},
	)
	fakeClient := &fakeConverseClient{stream: stream}
	providerID := sigma.ProviderID("bedrock-stream")
	model := bedrockTestModel(providerID)
	client := bedrockTestClient(t, providerID, model, fakeClient, fakeCredentialDetector{})

	sigmaStream := client.Stream(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}})
	events := collectEvents(t, sigmaStream)
	if err := sigmaStream.Err(); err != nil {
		t.Fatalf("stream error = %v", err)
	}
	final, ok := sigmaStream.Final()
	if !ok {
		t.Fatal("stream final was not recorded")
	}

	if got, want := eventKinds(events), []sigma.EventKind{
		sigma.EventKindStart,
		sigma.EventKindThinkingStart,
		sigma.EventKindThinkingDelta,
		sigma.EventKindTextStart,
		sigma.EventKindTextDelta,
		sigma.EventKindTextDelta,
		sigma.EventKindToolCallStart,
		sigma.EventKindToolCallDelta,
		sigma.EventKindToolCallDelta,
		sigma.EventKindTextEnd,
		sigma.EventKindThinkingEnd,
		sigma.EventKindToolCallEnd,
		sigma.EventKindDone,
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("event kinds = %v, want %v", got, want)
	}
	if got, want := final.StopReason, sigma.StopReasonToolCalls; got != want {
		t.Fatalf("stop reason = %q, want %q", got, want)
	}
	if got, want := final.Content[0].ThinkingText, "plan"; got != want {
		t.Fatalf("thinking = %q, want %q", got, want)
	}
	if got, want := final.Content[0].Signature, "sig"; got != want {
		t.Fatalf("thinking signature = %q, want %q", got, want)
	}
	if got, want := final.Content[1].Text, "Use tool"; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
	args := final.Content[2].ToolArguments.(map[string]any)
	if got, want := args["id"], "abc"; got != want {
		t.Fatalf("tool id = %v, want %v", got, want)
	}
	if final.Usage == nil || final.Usage.CacheReadInputTokens != 3 {
		t.Fatalf("usage = %+v, want cache read tokens 3", final.Usage)
	}
	if got, want := final.Usage.Provider, providerID; got != want {
		t.Fatalf("usage provider = %q, want %q", got, want)
	}
	if got, want := final.Usage.Model, model.ID; got != want {
		t.Fatalf("usage model = %q, want %q", got, want)
	}
	if got, want := final.Usage.Raw["inputTokens"], float64(7); got != want {
		t.Fatalf("raw input tokens = %v, want %v", got, want)
	}
	if events[len(events)-1].Usage == nil || events[len(events)-1].Usage.Raw["inputTokens"] != float64(7) {
		t.Fatalf("terminal usage = %#v, want raw input tokens", events[len(events)-1].Usage)
	}
}

func TestStreamingPreservesEmptyToolArgumentKeys(t *testing.T) {
	t.Parallel()

	stream := fakeStream(
		ConverseEvent{Kind: ConverseEventMessageStart, Role: "assistant"},
		ConverseEvent{Kind: ConverseEventContentBlockStart, ContentBlockIndex: 0, ToolUseID: "tool_edit", ToolName: "edit"},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 0, ToolInputDelta: `{"path":"/workspace/file.js","edits":[{"old":"first","new":"updated first"},{"old":"second","new":"updated second","":""}]}`},
		ConverseEvent{Kind: ConverseEventMessageStop, StopReason: "tool_use"},
	)
	fakeClient := &fakeConverseClient{stream: stream}
	providerID := sigma.ProviderID("bedrock-empty-tool-keys")
	model := bedrockTestModel(providerID)
	client := bedrockTestClient(t, providerID, model, fakeClient, fakeCredentialDetector{})

	sigmaStream := client.Stream(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("use the tool")}})
	events := collectEvents(t, sigmaStream)
	if err := sigmaStream.Err(); err != nil {
		t.Fatalf("stream error = %v", err)
	}
	final, ok := sigmaStream.Final()
	if !ok {
		t.Fatal("stream final was not recorded")
	}
	want := map[string]any{
		"path": "/workspace/file.js",
		"edits": []any{
			map[string]any{"old": "first", "new": "updated first"},
			map[string]any{"old": "second", "new": "updated second", "": ""},
		},
	}
	if got := final.Content[0].ToolArguments; !reflect.DeepEqual(got, want) {
		t.Fatalf("final tool arguments = %#v, want %#v", got, want)
	}
	for _, event := range events {
		if event.Kind != sigma.EventKindToolCallEnd {
			continue
		}
		if event.ToolCall == nil || !reflect.DeepEqual(event.ToolCall.Arguments, want) {
			t.Fatalf("tool-call end = %#v, want arguments %#v", event.ToolCall, want)
		}
		return
	}
	t.Fatal("tool-call end event was not emitted")
}

func TestStreamingResponseFormatToolConvertsToText(t *testing.T) {
	t.Parallel()

	fakeClient := &fakeConverseClient{stream: fakeStream(
		ConverseEvent{Kind: ConverseEventMessageStart, Role: "assistant"},
		ConverseEvent{Kind: ConverseEventContentBlockStart, ContentBlockIndex: 0, ToolUseID: "tool_json", ToolName: bedrockResponseFormatToolName},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 0, ToolInputDelta: `{"answer"`},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 0, ToolInputDelta: `:"ok"}`},
		ConverseEvent{Kind: ConverseEventMessageStop, StopReason: "tool_use"},
	)}
	providerID := sigma.ProviderID("bedrock-response-format-stream")
	model := bedrockTestModel(providerID)
	client := bedrockTestClient(t, providerID, model, fakeClient, fakeCredentialDetector{})

	stream := client.Stream(
		context.Background(),
		model,
		sigma.Request{Messages: []sigma.Message{sigma.UserText("return json")}},
		sigma.WithBedrockOptions(sigma.BedrockOptions{ResponseFormat: sigma.Schema{"type": "object"}}),
	)
	events := collectEvents(t, stream)
	if err := stream.Err(); err != nil {
		t.Fatalf("stream error = %v", err)
	}
	final, ok := stream.Final()
	if !ok {
		t.Fatal("stream final was not recorded")
	}
	if got, want := eventKinds(events), []sigma.EventKind{
		sigma.EventKindStart,
		sigma.EventKindTextStart,
		sigma.EventKindTextDelta,
		sigma.EventKindTextDelta,
		sigma.EventKindTextEnd,
		sigma.EventKindDone,
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("event kinds = %v, want %v", got, want)
	}
	if got, want := final.StopReason, sigma.StopReasonEndTurn; got != want {
		t.Fatalf("stop reason = %q, want %q", got, want)
	}
	if got, want := final.Content[0].Text, `{"answer":"ok"}`; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
}

func TestStreamingResponseFormatPreservesRealToolCalls(t *testing.T) {
	t.Parallel()

	fakeClient := &fakeConverseClient{stream: fakeStream(
		ConverseEvent{Kind: ConverseEventMessageStart, Role: "assistant"},
		ConverseEvent{Kind: ConverseEventContentBlockStart, ContentBlockIndex: 0, ToolUseID: "tool_json", ToolName: bedrockResponseFormatToolName},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 0, ToolInputDelta: `{"answer":"ok"}`},
		ConverseEvent{Kind: ConverseEventContentBlockStart, ContentBlockIndex: 1, ToolUseID: "tool_lookup", ToolName: "lookup"},
		ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 1, ToolInputDelta: `{"id":"abc"}`},
		ConverseEvent{Kind: ConverseEventMessageStop, StopReason: "tool_use"},
	)}
	providerID := sigma.ProviderID("bedrock-response-format-real-tool-stream")
	model := bedrockTestModel(providerID)
	client := bedrockTestClient(t, providerID, model, fakeClient, fakeCredentialDetector{})

	stream := client.Stream(
		context.Background(),
		model,
		sigma.Request{
			Messages: []sigma.Message{sigma.UserText("return json and lookup")},
			Tools:    []sigma.Tool{{Name: "lookup", Description: "Lookup", InputSchema: sigma.Schema{"type": "object"}}},
		},
		sigma.WithBedrockOptions(sigma.BedrockOptions{ResponseFormat: sigma.Schema{"type": "object"}}),
	)
	_ = collectEvents(t, stream)
	if err := stream.Err(); err != nil {
		t.Fatalf("stream error = %v", err)
	}
	final, ok := stream.Final()
	if !ok {
		t.Fatal("stream final was not recorded")
	}
	if got, want := final.StopReason, sigma.StopReasonToolCalls; got != want {
		t.Fatalf("stop reason = %q, want %q", got, want)
	}
	if got, want := final.Content[0].Text, `{"answer":"ok"}`; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
	if got, want := final.Content[1].ToolName, "lookup"; got != want {
		t.Fatalf("tool name = %q, want %q", got, want)
	}
	args := final.Content[1].ToolArguments.(map[string]any)
	if got, want := args["id"], "abc"; got != want {
		t.Fatalf("tool arg id = %v, want %v", got, want)
	}
}

func TestCancellationPreservesPartialConverseContent(t *testing.T) {
	t.Parallel()

	events := make(chan ConverseEvent, 5)
	events <- ConverseEvent{Kind: ConverseEventMessageStart, Role: "assistant"}
	events <- ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 0, ThinkingDelta: "partial plan"}
	events <- ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 1, TextDelta: "partial text"}
	events <- ConverseEvent{Kind: ConverseEventContentBlockStart, ContentBlockIndex: 2, ToolUseID: "tool_partial", ToolName: "lookup"}
	events <- ConverseEvent{Kind: ConverseEventContentBlockDelta, ContentBlockIndex: 2, ToolInputDelta: "{\"city\":\"Melbourne\"}"}

	fakeClient := &fakeConverseClient{stream: &fakeConverseStream{events: events}}
	providerID := sigma.ProviderID("bedrock-cancel")
	model := bedrockTestModel(providerID)
	client := bedrockTestClient(t, providerID, model, fakeClient, fakeCredentialDetector{})

	ctx, cancel := context.WithCancel(context.Background())
	stream := client.Stream(ctx, model, sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}})
	for {
		event := receiveEvent(t, stream)
		if event.Kind == sigma.EventKindToolCallDelta {
			break
		}
	}
	cancel()

	final, err := sigma.Collect(context.Background(), stream)
	if err == nil {
		t.Fatal("Collect returned nil error")
	}
	if !errors.Is(err, sigma.ErrAborted) {
		t.Fatalf("Collect error = %v, want ErrAborted", err)
	}
	if got, want := final.StopReason, sigma.StopReasonAborted; got != want {
		t.Fatalf("stop reason = %q, want %q", got, want)
	}
	if got, want := final.Content[0].ThinkingText, "partial plan"; got != want {
		t.Fatalf("partial thinking = %q, want %q", got, want)
	}
	if got, want := final.Content[1].Text, "partial text"; got != want {
		t.Fatalf("partial text = %q, want %q", got, want)
	}
	if got, want := final.Content[2].ToolCallID, "tool_partial"; got != want {
		t.Fatalf("partial tool id = %q, want %q", got, want)
	}
	args := final.Content[2].ToolArguments.(map[string]any)
	if got, want := args["city"], "Melbourne"; got != want {
		t.Fatalf("partial tool city = %v, want %v", got, want)
	}
}

func TestCredentialErrorsAreTypedAndRedacted(t *testing.T) {
	t.Parallel()

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	resolver := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{
			Type:   sigma.CredentialTypeCloudCredential,
			Value:  "SECRET_ACCESS_KEY_SHOULD_NOT_LEAK",
			Source: "test",
		}, nil
	})

	_, err := (DefaultCredentialDetector{}).Detect(context.Background(), model, sigma.Options{
		AuthResolver: resolver,
	}, Config{CredentialSource: CredentialSourceAuthResolver})
	if err == nil {
		t.Fatal("Detect returned nil error")
	}
	if !errors.Is(err, sigma.ErrCredentialUnavailable) {
		t.Fatalf("error = %v, want ErrCredentialUnavailable", err)
	}
	if strings.Contains(err.Error(), "SECRET_ACCESS_KEY_SHOULD_NOT_LEAK") {
		t.Fatalf("error leaked credential: %v", err)
	}
}

func TestDefaultCredentialDetectorUsesBedrockBearerTokenFromEnvironment(t *testing.T) {
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "bearer-token")
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAIGNORED")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "ignored-secret")

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	info, err := (DefaultCredentialDetector{}).Detect(context.Background(), model, sigma.Options{}, Config{
		Region:           "us-east-1",
		CredentialSource: CredentialSourceDefaultChain,
	})
	if err != nil {
		t.Fatalf("Detect returned error: %v", err)
	}
	if got, want := info.BearerToken, "bearer-token"; got != want {
		t.Fatalf("bearer token = %q, want %q", got, want)
	}
	if info.AccessKeyID != "" || info.SecretAccessKey != "" {
		t.Fatalf("static credentials = %q/%q, want bearer token precedence", info.AccessKeyID, info.SecretAccessKey)
	}
}

func TestDefaultCredentialDetectorUsesBareAPIKeyCredentialAsBearerToken(t *testing.T) {
	t.Parallel()

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	resolver := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{Type: sigma.CredentialTypeAPIKey, Value: "api-key"}, nil
	})
	info, err := (DefaultCredentialDetector{}).Detect(context.Background(), model, sigma.Options{
		AuthResolver: resolver,
	}, Config{CredentialSource: CredentialSourceAuthResolver})
	if err != nil {
		t.Fatalf("Detect returned error: %v", err)
	}
	if got, want := info.BearerToken, "api-key"; got != want {
		t.Fatalf("bearer token = %q, want %q", got, want)
	}
	if info.AccessKeyID != "" || info.SecretAccessKey != "" {
		t.Fatalf("static credentials = %q/%q, want bearer token only", info.AccessKeyID, info.SecretAccessKey)
	}
}

func TestDefaultCredentialDetectorUsesStoredAPIKeyAsBearerToken(t *testing.T) {
	t.Parallel()

	store := sigma.NewInMemoryCredentialStore()
	_, _, err := store.ModifyCredential(context.Background(), sigma.ProviderAmazonBedrock, func(sigma.StoredCredential, bool) (sigma.StoredCredential, bool, error) {
		return sigma.StoredCredential{
			Type:  sigma.CredentialTypeAPIKey,
			Value: "stored-api-key",
		}, true, nil
	})
	if err != nil {
		t.Fatalf("ModifyCredential returned error: %v", err)
	}

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	info, err := (DefaultCredentialDetector{}).Detect(context.Background(), model, sigma.Options{
		AuthResolver: sigma.StoredCredentialAuthResolver{Store: store},
	}, Config{CredentialSource: CredentialSourceAuthResolver})
	if err != nil {
		t.Fatalf("Detect returned error: %v", err)
	}
	if got, want := info.BearerToken, "stored-api-key"; got != want {
		t.Fatalf("bearer token = %q, want %q", got, want)
	}
}

func TestDefaultCredentialDetectorKeepsAPIKeyCredentialWithAWSMetadataAsSigV4(t *testing.T) {
	t.Parallel()

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	resolver := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{
			Type:  sigma.CredentialTypeAPIKey,
			Value: "secret",
			Metadata: map[string]any{
				"accessKeyID": "AKIAEXAMPLE",
			},
		}, nil
	})
	info, err := (DefaultCredentialDetector{}).Detect(context.Background(), model, sigma.Options{
		AuthResolver: resolver,
	}, Config{CredentialSource: CredentialSourceAuthResolver})
	if err != nil {
		t.Fatalf("Detect returned error: %v", err)
	}
	if info.BearerToken != "" {
		t.Fatalf("bearer token = %q, want empty", info.BearerToken)
	}
	if got, want := info.AccessKeyID, "AKIAEXAMPLE"; got != want {
		t.Fatalf("access key ID = %q, want %q", got, want)
	}
	if got, want := info.SecretAccessKey, "secret"; got != want {
		t.Fatalf("secret access key = %q, want %q", got, want)
	}
}

func TestDefaultCredentialDetectorUsesRequestScopedBedrockBearerTokenWithoutEnvironment(t *testing.T) {
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	info, err := (DefaultCredentialDetector{}).Detect(context.Background(), model, sigma.Options{
		BedrockOptions: &sigma.BedrockOptions{BearerToken: "request-token"},
	}, Config{})
	if err != nil {
		t.Fatalf("Detect returned error: %v", err)
	}
	if got, want := info.Source, CredentialSourceBearerToken; got != want {
		t.Fatalf("source = %q, want %q", got, want)
	}
	if got, want := info.BearerToken, "request-token"; got != want {
		t.Fatalf("bearer token = %q, want %q", got, want)
	}
	if info.AccessKeyID != "" || info.SecretAccessKey != "" {
		t.Fatalf("static credentials = %q/%q, want request bearer token only", info.AccessKeyID, info.SecretAccessKey)
	}
}

func TestDefaultCredentialDetectorUsesRequestStaticCredentialsBeforeEnvironment(t *testing.T) {
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "env-token")
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAENV")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "env-secret")

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	info, err := (DefaultCredentialDetector{}).Detect(context.Background(), model, sigma.Options{
		ProviderOptions: map[sigma.ProviderID]map[string]any{
			sigma.ProviderAmazonBedrock: {
				providerOptionRequestStaticCredentials: StaticCredentials{
					AccessKeyID:     "AKIAREQUEST",
					SecretAccessKey: "request-secret",
					SessionToken:    "request-session",
				},
			},
		},
	}, Config{
		Region:           "us-east-1",
		CredentialSource: CredentialSourceDefaultChain,
	})
	if err != nil {
		t.Fatalf("Detect returned error: %v", err)
	}
	if got, want := info.Source, CredentialSourceStaticCredentials; got != want {
		t.Fatalf("source = %q, want %q", got, want)
	}
	if got, want := info.AccessKeyID, "AKIAREQUEST"; got != want {
		t.Fatalf("access key = %q, want %q", got, want)
	}
	if got, want := info.SecretAccessKey, "request-secret"; got != want {
		t.Fatalf("secret key = %q, want %q", got, want)
	}
	if got, want := info.SessionToken, "request-session"; got != want {
		t.Fatalf("session token = %q, want %q", got, want)
	}
	if info.BearerToken != "" {
		t.Fatalf("bearer token = %q, want request static credentials", info.BearerToken)
	}
}

func TestDefaultCredentialDetectorRequestScopedBedrockBearerTokenWins(t *testing.T) {
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "env-token")
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAIGNORED")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "ignored-secret")

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	resolver := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{
			Type:  sigma.CredentialTypeOAuthToken,
			Value: "resolver-token",
		}, nil
	})
	info, err := (DefaultCredentialDetector{}).Detect(context.Background(), model, sigma.Options{
		AuthResolver:   resolver,
		BedrockOptions: &sigma.BedrockOptions{BearerToken: "request-token"},
	}, Config{
		Region:           "us-east-1",
		CredentialSource: CredentialSourceAuto,
	})
	if err != nil {
		t.Fatalf("Detect returned error: %v", err)
	}
	if got, want := info.Source, CredentialSourceBearerToken; got != want {
		t.Fatalf("source = %q, want %q", got, want)
	}
	if got, want := info.BearerToken, "request-token"; got != want {
		t.Fatalf("bearer token = %q, want %q", got, want)
	}
}

// Request static credentials are scoped to the request, so they win over the
// auth resolver, as a request API key wins over the client's resolver.
func TestDefaultCredentialDetectorRequestStaticCredentialsWinOverAuthResolver(t *testing.T) {
	t.Parallel()

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	resolver := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{
			Type:  sigma.CredentialTypeOAuthToken,
			Value: "resolver-token",
		}, nil
	})
	info, err := (DefaultCredentialDetector{}).Detect(context.Background(), model, sigma.Options{
		AuthResolver: resolver,
		ProviderOptions: map[sigma.ProviderID]map[string]any{
			sigma.ProviderAmazonBedrock: {
				providerOptionRequestStaticCredentials: StaticCredentials{
					AccessKeyID:     "AKIAREQUEST",
					SecretAccessKey: "request-secret",
				},
			},
		},
	}, Config{
		Region:           "us-east-1",
		CredentialSource: CredentialSourceAuto,
	})
	if err != nil {
		t.Fatalf("Detect returned error: %v", err)
	}
	if got, want := info.Source, CredentialSourceStaticCredentials; got != want {
		t.Fatalf("source = %q, want %q", got, want)
	}
	if got, want := info.AccessKeyID, "AKIAREQUEST"; got != want {
		t.Fatalf("access key = %q, want %q", got, want)
	}
	if info.BearerToken != "" {
		t.Fatalf("bearer token = %q, want none", info.BearerToken)
	}
}

func TestDefaultCredentialDetectorUsesStaticEnvironmentCredentials(t *testing.T) {
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIASTATIC")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "static-secret")
	t.Setenv("AWS_SESSION_TOKEN", "session-token")

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	info, err := (DefaultCredentialDetector{}).Detect(context.Background(), model, sigma.Options{}, Config{
		Region:           "us-east-1",
		CredentialSource: CredentialSourceDefaultChain,
	})
	if err != nil {
		t.Fatalf("Detect returned error: %v", err)
	}
	if got, want := info.AccessKeyID, "AKIASTATIC"; got != want {
		t.Fatalf("access key = %q, want %q", got, want)
	}
	if got, want := info.SecretAccessKey, "static-secret"; got != want {
		t.Fatalf("secret key = %q, want %q", got, want)
	}
	if got, want := info.SessionToken, "session-token"; got != want {
		t.Fatalf("session token = %q, want %q", got, want)
	}
}

func TestDefaultCredentialDetectorUsesSharedProfileCredentials(t *testing.T) {
	clearAWSCredentialEnv(t)
	t.Setenv("AWS_PROFILE", "dev")
	credentialsFile := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(credentialsFile, []byte(`[dev]
aws_access_key_id = AKIA_PROFILE
aws_secret_access_key = profile-secret
aws_session_token = profile-token
`), 0o600); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credentialsFile)

	info, err := (DefaultCredentialDetector{}).Detect(context.Background(), bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Options{}, Config{
		Region:           "us-east-1",
		CredentialSource: CredentialSourceDefaultChain,
	})
	if err != nil {
		t.Fatalf("Detect returned error: %v", err)
	}
	if got, want := info.AccessKeyID, "AKIA_PROFILE"; got != want {
		t.Fatalf("access key = %q, want %q", got, want)
	}
	if got, want := info.SessionToken, "profile-token"; got != want {
		t.Fatalf("session token = %q, want %q", got, want)
	}
}

func TestDefaultCredentialDetectorPrefersExplicitProfileOverEnvironmentKeys(t *testing.T) {
	clearAWSCredentialEnv(t)
	credentialsFile := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(credentialsFile, []byte(`[dev]
aws_access_key_id = AKIA_PROFILE
aws_secret_access_key = profile-secret
`), 0o600); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credentialsFile)
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIA_ENV")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "env-secret")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")

	for _, tt := range []struct {
		profile string
		want    string
	}{
		{profile: "dev", want: "AKIA_PROFILE"},
		{profile: "", want: "AKIA_ENV"},
		// A profile without static keys, such as SSO, must not fall back to
		// the ambient keys and sign as another identity.
		{profile: "missing"},
	} {
		t.Setenv("AWS_PROFILE", tt.profile)
		info, err := (DefaultCredentialDetector{}).Detect(context.Background(), bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Options{}, Config{
			Region:           "us-east-1",
			CredentialSource: CredentialSourceDefaultChain,
		})
		if tt.want == "" {
			if !errors.Is(err, sigma.ErrCredentialUnavailable) {
				t.Fatalf("AWS_PROFILE=%q: Detect = %+v, %v; want credentials unavailable", tt.profile, info, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("AWS_PROFILE=%q: Detect returned error: %v", tt.profile, err)
		}
		if info.AccessKeyID != tt.want {
			t.Fatalf("AWS_PROFILE=%q: access key = %q, want %q", tt.profile, info.AccessKeyID, tt.want)
		}
	}
}

func TestDefaultCredentialDetectorUsesECSCredentials(t *testing.T) {
	clearAWSCredentialEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"AccessKeyId":"AKIA_ECS","SecretAccessKey":"ecs-secret","Token":"ecs-token"}`)
	}))
	t.Cleanup(server.Close)
	t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", server.URL)

	info, err := (DefaultCredentialDetector{}).Detect(context.Background(), bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Options{}, Config{
		Region:           "us-east-1",
		CredentialSource: CredentialSourceDefaultChain,
	})
	if err != nil {
		t.Fatalf("Detect returned error: %v", err)
	}
	if got, want := info.AccessKeyID, "AKIA_ECS"; got != want {
		t.Fatalf("access key = %q, want %q", got, want)
	}
	if got, want := info.SessionToken, "ecs-token"; got != want {
		t.Fatalf("session token = %q, want %q", got, want)
	}
}

func TestDefaultCredentialDetectorRejectsRemotePlainHTTPContainerURI(t *testing.T) {
	clearAWSCredentialEnv(t)
	t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", "http://credentials.example.invalid/role")

	_, err := (DefaultCredentialDetector{}).Detect(context.Background(), bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Options{}, Config{
		Region:           "us-east-1",
		CredentialSource: CredentialSourceDefaultChain,
	})
	var sigmaErr *sigma.Error
	if !errors.As(err, &sigmaErr) || sigmaErr.Err == nil || !strings.Contains(sigmaErr.Err.Error(), "must be loopback") {
		t.Fatalf("Detect error = %v, want container URI host rejection", err)
	}
}

func TestDefaultCredentialDetectorUsesWebIdentityCredentials(t *testing.T) {
	clearAWSCredentialEnv(t)
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("web-token"), 0o600); err != nil {
		t.Fatalf("WriteFile returned error: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm returned error: %v", err)
		}
		if got, want := r.FormValue("Action"), "AssumeRoleWithWebIdentity"; got != want {
			t.Fatalf("Action = %q, want %q", got, want)
		}
		_, _ = io.WriteString(w, `<AssumeRoleWithWebIdentityResponse><AssumeRoleWithWebIdentityResult><Credentials><AccessKeyId>AKIA_WEB</AccessKeyId><SecretAccessKey>web-secret</SecretAccessKey><SessionToken>web-session</SessionToken></Credentials></AssumeRoleWithWebIdentityResult></AssumeRoleWithWebIdentityResponse>`)
	}))
	t.Cleanup(server.Close)
	t.Setenv("AWS_WEB_IDENTITY_TOKEN_FILE", tokenFile)
	t.Setenv("AWS_ROLE_ARN", "arn:aws:iam::123456789012:role/test")
	t.Setenv("AWS_STS_ENDPOINT", server.URL)

	info, err := (DefaultCredentialDetector{}).Detect(context.Background(), bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Options{}, Config{
		Region:           "us-east-1",
		CredentialSource: CredentialSourceDefaultChain,
	})
	if err != nil {
		t.Fatalf("Detect returned error: %v", err)
	}
	if got, want := info.AccessKeyID, "AKIA_WEB"; got != want {
		t.Fatalf("access key = %q, want %q", got, want)
	}
	if got, want := info.SessionToken, "web-session"; got != want {
		t.Fatalf("session token = %q, want %q", got, want)
	}
}

func TestDefaultCredentialDetectorUsesIMDSCredentials(t *testing.T) {
	clearAWSCredentialEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest/api/token":
			_, _ = io.WriteString(w, "imds-token")
		case "/latest/meta-data/iam/security-credentials/":
			if got, want := r.Header.Get("X-aws-ec2-metadata-token"), "imds-token"; got != want {
				t.Fatalf("metadata token = %q, want %q", got, want)
			}
			_, _ = io.WriteString(w, "role-name")
		case "/latest/meta-data/iam/security-credentials/role-name":
			_, _ = io.WriteString(w, `{"AccessKeyId":"AKIA_IMDS","SecretAccessKey":"imds-secret","Token":"imds-token-value"}`)
		default:
			t.Fatalf("unexpected path %q", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", server.URL)

	info, err := (DefaultCredentialDetector{}).Detect(context.Background(), bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Options{}, Config{
		Region:           "us-east-1",
		CredentialSource: CredentialSourceDefaultChain,
	})
	if err != nil {
		t.Fatalf("Detect returned error: %v", err)
	}
	if got, want := info.AccessKeyID, "AKIA_IMDS"; got != want {
		t.Fatalf("access key = %q, want %q", got, want)
	}
	if got, want := info.SessionToken, "imds-token-value"; got != want {
		t.Fatalf("session token = %q, want %q", got, want)
	}
}

func TestEffectiveConfigUsesRegionEnvironmentFallback(t *testing.T) {
	t.Setenv("AWS_REGION", "ap-southeast-2")
	t.Setenv("AWS_DEFAULT_REGION", "us-west-2")

	config := effectiveConfig(Config{}, bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Options{})
	if got, want := config.Region, "ap-southeast-2"; got != want {
		t.Fatalf("region = %q, want %q", got, want)
	}

	t.Setenv("AWS_REGION", "")
	config = effectiveConfig(Config{}, bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Options{})
	if got, want := config.Region, "us-west-2"; got != want {
		t.Fatalf("region = %q, want %q", got, want)
	}
}

// A region set only in the shared config file, for AWS_PROFILE or the default
// profile, is used when no request or environment region is set, as the AWS
// SDKs use it.
func TestEffectiveConfigUsesSharedProfileRegion(t *testing.T) {
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
	configFile := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(configFile, []byte("[default]\nregion = us-west-2\n\n[profile dev]\nregion = eu-central-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_CONFIG_FILE", configFile)

	for profile, want := range map[string]string{"": "us-west-2", "dev": "eu-central-1", "missing": ""} {
		t.Setenv("AWS_PROFILE", profile)
		config := effectiveConfig(Config{}, bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Options{})
		if config.Region != want {
			t.Fatalf("AWS_PROFILE=%q: region = %q, want %q", profile, config.Region, want)
		}
	}

	// An endpoint or a regional inference profile ID names its own region,
	// which the machine-wide profile region must not override.
	t.Setenv("AWS_PROFILE", "")
	endpointConfig := effectiveConfig(Config{Endpoint: "https://bedrock-runtime.eu-west-1.amazonaws.com"}, bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Options{})
	if endpointConfig.Region != "eu-west-1" {
		t.Fatalf("explicit endpoint region = %q, want eu-west-1", endpointConfig.Region)
	}
	regional := bedrockTestModel(sigma.ProviderAmazonBedrock)
	regional.ID = "eu.anthropic.claude-sonnet-4-5-20250929-v1:0"
	if got := effectiveConfig(Config{}, regional, sigma.Options{}).Region; got != "eu-central-1" {
		t.Fatalf("regional inference profile region = %q, want eu-central-1", got)
	}

	t.Setenv("AWS_PROFILE", "dev")
	t.Setenv("AWS_DEFAULT_REGION", "ap-southeast-2")
	if got := effectiveConfig(Config{}, bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Options{}).Region; got != "ap-southeast-2" {
		t.Fatalf("region = %q, want the environment region ap-southeast-2", got)
	}
}

func TestEffectiveConfigUsesRequestRegionBeforeEnvironment(t *testing.T) {
	t.Setenv("AWS_REGION", "ap-southeast-2")
	t.Setenv("AWS_DEFAULT_REGION", "us-west-2")

	config := effectiveConfig(Config{}, bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Options{
		ProviderOptions: map[sigma.ProviderID]map[string]any{
			sigma.ProviderAmazonBedrock: {
				providerOptionRequestRegion: "eu-west-1",
			},
		},
	})
	if got, want := config.Region, "eu-west-1"; got != want {
		t.Fatalf("region = %q, want %q", got, want)
	}
}

func TestEffectiveConfigUsesModelEndpointForRegionalInferenceProfile(t *testing.T) {
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
	// Keep the shared config file's region out of the fallback.
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "missing"))

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	model.ID = "eu.anthropic.claude-sonnet-4-5-20250929-v1:0"
	model.ProviderMetadata = map[string]any{
		"baseURL": "https://bedrock-runtime.{region}.amazonaws.com",
	}

	config := effectiveConfig(Config{}, model, sigma.Options{})
	if got, want := config.Region, "eu-central-1"; got != want {
		t.Fatalf("region = %q, want %q", got, want)
	}
	if got, want := config.Endpoint, "https://bedrock-runtime.eu-central-1.amazonaws.com"; got != want {
		t.Fatalf("endpoint = %q, want %q", got, want)
	}
}

func TestEffectiveConfigUsesApplicationInferenceProfileARNRegionBeforeEnvironment(t *testing.T) {
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_DEFAULT_REGION", "")
	// Keep the shared config file's region out of the fallback.
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "missing"))

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	model.ID = "arn:aws:bedrock:us-west-2:123456789012:application-inference-profile/abc123"

	config := effectiveConfig(Config{}, model, sigma.Options{
		ProviderOptions: map[sigma.ProviderID]map[string]any{
			sigma.ProviderAmazonBedrock: {
				providerOptionRequestRegion: "eu-west-1",
			},
		},
	})
	if got, want := config.Region, "us-west-2"; got != want {
		t.Fatalf("region = %q, want %q", got, want)
	}
}

func TestEffectiveConfigUsesGovCloudApplicationInferenceProfileARNRegion(t *testing.T) {
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_DEFAULT_REGION", "")
	// Keep the shared config file's region out of the fallback.
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "missing"))

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	model.ID = "arn:aws-us-gov:bedrock:us-gov-west-1:123456789012:application-inference-profile/abc123"

	config := effectiveConfig(Config{}, model, sigma.Options{})
	if got, want := config.Region, "us-gov-west-1"; got != want {
		t.Fatalf("region = %q, want %q", got, want)
	}
}

func TestEffectiveConfigUsesProviderInferenceProfileARNRegionAndModelID(t *testing.T) {
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_DEFAULT_REGION", "")
	// Keep the shared config file's region out of the fallback.
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "missing"))

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	arn := "arn:aws:bedrock:ap-southeast-2:123456789012:application-inference-profile/profile-id"
	config := effectiveConfig(Config{}, model, sigma.Options{
		ProviderOptions: map[sigma.ProviderID]map[string]any{
			sigma.ProviderAmazonBedrock: {
				providerOptionInferenceProfileARN: arn,
			},
		},
	})
	if got, want := config.Region, "ap-southeast-2"; got != want {
		t.Fatalf("region = %q, want %q", got, want)
	}
	if got := config.InferenceProfileARN; got != arn {
		t.Fatalf("inference profile ARN = %q, want %q", got, arn)
	}
	if got := bedrockModelID(config, model); got != arn {
		t.Fatalf("model ID = %q, want %q", got, arn)
	}
}

func TestEffectiveConfigUsesRegionFromAnyBedrockARN(t *testing.T) {
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_DEFAULT_REGION", "")
	// Keep the shared config file's region out of the fallback.
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "missing"))

	for _, tt := range []struct {
		name    string
		modelID sigma.ModelID
		options map[string]any
	}{
		{name: "system inference profile", modelID: "arn:aws:bedrock:eu-west-1:123456789012:inference-profile/eu.anthropic.claude-sonnet-5"},
		{name: "provisioned model", modelID: "arn:aws:bedrock:eu-west-1:123456789012:provisioned-model/abc123"},
		{name: "imported model", modelID: "arn:aws:bedrock:eu-west-1:123456789012:imported-model/abc123"},
		{name: "foundation model", modelID: "arn:aws:bedrock:eu-west-1::foundation-model/anthropic.claude-sonnet-5"},
		{name: "model ID override", modelID: "anthropic.claude-sonnet-5", options: map[string]any{providerOptionModelID: "arn:aws:bedrock:eu-west-1:123456789012:provisioned-model/abc123"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			model := bedrockTestModel(sigma.ProviderAmazonBedrock)
			model.ID = tt.modelID
			opts := sigma.Options{}
			if tt.options != nil {
				opts.ProviderOptions = map[sigma.ProviderID]map[string]any{sigma.ProviderAmazonBedrock: tt.options}
			}
			if got, want := effectiveConfig(Config{}, model, opts).Region, "eu-west-1"; got != want {
				t.Fatalf("region = %q, want %q", got, want)
			}
		})
	}
}

func TestEffectiveConfigKeepsEnvironmentBeforeModelEndpoint(t *testing.T) {
	t.Setenv("AWS_REGION", "us-west-2")
	t.Setenv("AWS_DEFAULT_REGION", "")
	// Keep the shared config file's region out of the fallback.
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "missing"))

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	model.ID = "eu.anthropic.claude-sonnet-4-5-20250929-v1:0"
	model.ProviderMetadata = map[string]any{
		"baseURL": "https://bedrock-runtime.{region}.amazonaws.com",
	}

	config := effectiveConfig(Config{}, model, sigma.Options{})
	if got, want := config.Region, "us-west-2"; got != want {
		t.Fatalf("region = %q, want %q", got, want)
	}
	if got, want := config.Endpoint, ""; got != want {
		t.Fatalf("endpoint = %q, want %q", got, want)
	}
}

func TestEffectiveConfigKeepsExplicitConfigAndOptionsBeforeModelEndpoint(t *testing.T) {
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
	// Keep the shared config file's region out of the fallback.
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "missing"))

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	model.ID = "eu.anthropic.claude-sonnet-4-5-20250929-v1:0"
	model.ProviderMetadata = map[string]any{
		"baseURL": "https://bedrock-runtime.{region}.amazonaws.com",
	}

	config := effectiveConfig(Config{
		Region:   "ap-southeast-2",
		Endpoint: "https://bedrock-vpc.example.com",
	}, model, sigma.Options{})
	if got, want := config.Region, "ap-southeast-2"; got != want {
		t.Fatalf("explicit config region = %q, want %q", got, want)
	}
	if got, want := config.Endpoint, "https://bedrock-vpc.example.com"; got != want {
		t.Fatalf("explicit config endpoint = %q, want %q", got, want)
	}

	config = effectiveConfig(Config{}, model, sigma.Options{
		ProviderOptions: map[sigma.ProviderID]map[string]any{
			sigma.ProviderAmazonBedrock: {
				providerOptionRegion:   "us-east-2",
				providerOptionEndpoint: "https://bedrock-custom.example.com",
			},
		},
	})
	if got, want := config.Region, "us-east-2"; got != want {
		t.Fatalf("provider option region = %q, want %q", got, want)
	}
	if got, want := config.Endpoint, "https://bedrock-custom.example.com"; got != want {
		t.Fatalf("provider option endpoint = %q, want %q", got, want)
	}
}

func TestEffectiveConfigKeepsExplicitRegionBeforeApplicationInferenceProfileARN(t *testing.T) {
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_DEFAULT_REGION", "")
	// Keep the shared config file's region out of the fallback.
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "missing"))

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	model.ID = "arn:aws:bedrock:us-west-2:123456789012:application-inference-profile/abc123"

	config := effectiveConfig(Config{}, model, sigma.Options{
		ProviderOptions: map[sigma.ProviderID]map[string]any{
			sigma.ProviderAmazonBedrock: {
				providerOptionRegion: "eu-west-1",
			},
		},
	})
	if got, want := config.Region, "eu-west-1"; got != want {
		t.Fatalf("provider option region = %q, want %q", got, want)
	}
}

func TestAuthResolverOAuthTokenBecomesBearerToken(t *testing.T) {
	t.Parallel()

	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	resolver := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{
			Type:  sigma.CredentialTypeOAuthToken,
			Value: "resolver-token",
		}, nil
	})

	info, err := (DefaultCredentialDetector{}).Detect(context.Background(), model, sigma.Options{
		AuthResolver: resolver,
	}, Config{CredentialSource: CredentialSourceAuthResolver})
	if err != nil {
		t.Fatalf("Detect returned error: %v", err)
	}
	if got, want := info.BearerToken, "resolver-token"; got != want {
		t.Fatalf("bearer token = %q, want %q", got, want)
	}
}

func TestLiveConverseStreamScaffold(t *testing.T) {
	if os.Getenv("SIGMA_BEDROCK_LIVE") != "1" {
		t.Skip("set SIGMA_BEDROCK_LIVE=1, AWS_REGION, and BEDROCK_MODEL_ID to run")
	}
	region := os.Getenv("AWS_REGION")
	modelID := os.Getenv("BEDROCK_MODEL_ID")
	if region == "" || modelID == "" {
		t.Skip("AWS_REGION and BEDROCK_MODEL_ID are required")
	}

	providerID := sigma.ProviderAmazonBedrock
	model := bedrockTestModel(providerID)
	model.ID = sigma.ModelID(modelID)
	client := bedrockTestClient(t, providerID, model, nil, nil, WithRegion(region), WithModelID(modelID))

	final, err := client.Complete(context.Background(), model, sigma.Request{Messages: []sigma.Message{sigma.UserText("Reply with ok.")}})
	if err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}
	if len(final.Content) == 0 {
		t.Fatal("final content was empty")
	}
}

func bedrockTestClient(t *testing.T, providerID sigma.ProviderID, model sigma.Model, client ConverseStreamClient, detector CredentialDetector, opts ...ProviderOption) *sigma.Client {
	t.Helper()

	registry := sigma.NewRegistry()
	providerOpts := append([]ProviderOption{}, opts...)
	if client != nil {
		providerOpts = append(providerOpts, WithConverseStreamClient(client))
	}
	if detector != nil {
		providerOpts = append(providerOpts, WithCredentialDetector(detector))
	}
	if err := registry.RegisterTextProvider(providerID, NewProvider(providerOpts...)); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	if err := registry.RegisterModel(model); err != nil {
		t.Fatalf("RegisterModel returned error: %v", err)
	}
	return sigma.NewClient(sigma.WithRegistry(registry))
}

func bedrockTestModel(providerID sigma.ProviderID) sigma.Model {
	return sigma.Model{
		ID:                   "bedrock-test-model",
		Provider:             providerID,
		API:                  sigma.APIBedrockConverseStream,
		SupportedInputs:      []sigma.ContentBlockType{sigma.ContentBlockText, sigma.ContentBlockImage},
		SupportsTools:        true,
		SupportsThinking:     true,
		InputCostPerMillion:  1,
		OutputCostPerMillion: 2,
	}
}

func nova2LiteTestModel() sigma.Model {
	model := bedrockTestModel(sigma.ProviderAmazonBedrock)
	model.ID = "amazon.nova-2-lite-v1:0"
	model.Name = "Nova 2 Lite"
	model.ThinkingLevels = []sigma.ThinkingLevel{
		sigma.ThinkingLevelLow,
		sigma.ThinkingLevelMedium,
		sigma.ThinkingLevelHigh,
	}
	return model
}

func invalidProviderText() string {
	return string([]byte{0xff}) + "clean"
}

func clearAWSCredentialEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"AWS_BEARER_TOKEN_BEDROCK",
		"AWS_ACCESS_KEY_ID",
		"AWS_SECRET_ACCESS_KEY",
		"AWS_SESSION_TOKEN",
		"AWS_PROFILE",
		"AWS_SHARED_CREDENTIALS_FILE",
		"AWS_CONFIG_FILE",
		"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI",
		"AWS_CONTAINER_CREDENTIALS_FULL_URI",
		"AWS_CONTAINER_AUTHORIZATION_TOKEN",
		"AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE",
		"AWS_WEB_IDENTITY_TOKEN_FILE",
		"AWS_ROLE_ARN",
		"AWS_ROLE_SESSION_NAME",
		"AWS_STS_ENDPOINT",
		"AWS_EC2_METADATA_SERVICE_ENDPOINT",
		"AWS_EC2_METADATA_DISABLED",
	} {
		t.Setenv(key, "")
	}
}

type fakeCredentialDetector struct {
	info CredentialInfo
	err  error
}

func (d fakeCredentialDetector) Detect(context.Context, sigma.Model, sigma.Options, Config) (CredentialInfo, error) {
	if d.err != nil {
		return CredentialInfo{}, d.err
	}
	if d.info.Source == "" {
		return CredentialInfo{Source: CredentialSourceDefaultChain, AccessKeyID: "AKIAFAKE"}, nil
	}
	return d.info, nil
}

type fakeConverseClient struct {
	request ConverseRequest
	stream  ConverseStream
	err     error
}

func (c *fakeConverseClient) ConverseStream(_ context.Context, req ConverseRequest) (ConverseStream, error) {
	c.request = req
	if c.err != nil {
		return nil, c.err
	}
	if c.stream == nil {
		return fakeStream(ConverseEvent{Kind: ConverseEventMessageStop, StopReason: "end_turn"}), nil
	}
	return c.stream, nil
}

type fakeConverseStream struct {
	events chan ConverseEvent
	err    error
}

func fakeStream(events ...ConverseEvent) *fakeConverseStream {
	ch := make(chan ConverseEvent, len(events))
	for _, event := range events {
		ch <- event
	}
	close(ch)
	return &fakeConverseStream{events: ch}
}

func (s *fakeConverseStream) Events() <-chan ConverseEvent {
	return s.events
}

func (s *fakeConverseStream) Close() error {
	return nil
}

func (s *fakeConverseStream) Err() error {
	return s.err
}

func collectEvents(t *testing.T, stream *sigma.Stream) []sigma.Event {
	t.Helper()

	var events []sigma.Event
	for event := range stream.Events() {
		events = append(events, event)
	}
	return events
}

func receiveEvent(t *testing.T, stream *sigma.Stream) sigma.Event {
	t.Helper()

	select {
	case event, ok := <-stream.Events():
		if !ok {
			t.Fatal("stream closed before event")
		}
		return event
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for event")
		return sigma.Event{}
	}
}

func eventKinds(events []sigma.Event) []sigma.EventKind {
	kinds := make([]sigma.EventKind, len(events))
	for i, event := range events {
		kinds[i] = event.Kind
	}
	return kinds
}

func eventKindsFromConverse(events []ConverseEvent) []ConverseEventKind {
	kinds := make([]ConverseEventKind, len(events))
	for i, event := range events {
		kinds[i] = event.Kind
	}
	return kinds
}

func readConverseEvents(stream ConverseStream) []ConverseEvent {
	var events []ConverseEvent
	for event := range stream.Events() {
		events = append(events, event)
	}
	return events
}

func durationPtrForTest(value time.Duration) *time.Duration {
	return &value
}

func bedrockEventStream(frames ...[]byte) []byte {
	return bytes.Join(frames, nil)
}

func bedrockEventStreamFrame(eventType string, payload []byte) []byte {
	headers := appendEventStreamHeader(nil, ":message-type", "event")
	headers = appendEventStreamHeader(headers, ":event-type", eventType)
	headers = appendEventStreamHeader(headers, ":content-type", "application/json")
	return bedrockEventStreamFrameWithHeaders(headers, payload)
}

func bedrockEventStreamExceptionFrame(exceptionType string, payload []byte) []byte {
	headers := appendEventStreamHeader(nil, ":message-type", "exception")
	headers = appendEventStreamHeader(headers, ":exception-type", exceptionType)
	headers = appendEventStreamHeader(headers, ":content-type", "application/json")
	return bedrockEventStreamFrameWithHeaders(headers, payload)
}

func bedrockEventStreamFrameWithHeaders(headers, payload []byte) []byte {
	totalLen := 12 + len(headers) + len(payload) + 4
	frame := make([]byte, totalLen)
	binary.BigEndian.PutUint32(frame[0:4], uint32(totalLen))
	binary.BigEndian.PutUint32(frame[4:8], uint32(len(headers)))
	binary.BigEndian.PutUint32(frame[8:12], crc32.ChecksumIEEE(frame[0:8]))
	copy(frame[12:], headers)
	copy(frame[12+len(headers):], payload)
	binary.BigEndian.PutUint32(frame[totalLen-4:], crc32.ChecksumIEEE(frame[:totalLen-4]))
	return frame
}

func appendEventStreamHeader(dst []byte, name string, value string) []byte {
	dst = append(dst, byte(len(name)))
	dst = append(dst, name...)
	dst = append(dst, 7)
	dst = binary.BigEndian.AppendUint16(dst, uint16(len(value)))
	dst = append(dst, value...)
	return dst
}

func TestWithDataRetentionHintAppendsDocsLink(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		message string
		body    string
		want    string
	}{
		{
			name:    "appends hint to matching provider message",
			message: "data retention mode 'default' is not available for this model",
			want:    "data retention mode 'default' is not available for this model See " + dataRetentionDocsURL + " for supported data retention modes.",
		},
		{
			name: "matches body preview when message is empty",
			body: `bedrock converse stream: validationException: data retention mode 'default' is not available`,
			want: "See " + dataRetentionDocsURL + " for supported data retention modes.",
		},
		{
			name:    "leaves unrelated errors unchanged",
			message: "model not found",
			want:    "model not found",
		},
		{
			name:    "does not duplicate an existing hint",
			message: "data retention mode rejected. See " + dataRetentionDocsURL + " for supported data retention modes.",
			want:    "data retention mode rejected. See " + dataRetentionDocsURL + " for supported data retention modes.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			providerErr := &sigma.ProviderError{ProviderMessage: tt.message, BodyPreview: tt.body}
			if got := withDataRetentionHint(providerErr).ProviderMessage; got != tt.want {
				t.Fatalf("ProviderMessage = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestProviderErrorAddsDataRetentionHintFromStreamError(t *testing.T) {
	t.Parallel()

	model := sigma.Model{ID: "anthropic.claude-3", Provider: sigma.ProviderAmazonBedrock, API: sigma.APIBedrockConverseStream}
	streamErr := errors.New("bedrock converse stream: validationException: data retention mode 'default' is not available for this model")
	providerErr := providerError(model, streamErr)
	if !strings.Contains(providerErr.ProviderMessage, dataRetentionDocsURL) {
		t.Fatalf("ProviderMessage = %q, want data retention docs link", providerErr.ProviderMessage)
	}
}

func TestSupportsPromptCachingMatchesModelFamilies(t *testing.T) {
	t.Parallel()

	cases := []struct {
		id   string
		want bool
	}{
		{"anthropic.claude-3-5-sonnet-20240620-v1:0", false},
		{"anthropic.claude-3-5-sonnet-20241022-v2:0", false},
		{"anthropic.claude-3-5-haiku-20241022-v1:0", true},
		{"anthropic.claude-3-7-sonnet-20250219-v1:0", true},
		{"anthropic.claude-sonnet-4-5-20250929-v1:0", true},
		{"anthropic.claude-opus-4-1-20250805-v1:0", true},
		{"anthropic.claude-sonnet-5-20260203-v1:0", true},
		{"anthropic.claude-fable-5-20260501-v1:0", true},
		{"amazon.nova-pro-v1:0", false},
	}
	for _, testCase := range cases {
		got := supportsPromptCaching(sigma.Model{ID: sigma.ModelID(testCase.id)})
		if got != testCase.want {
			t.Errorf("supportsPromptCaching(%q) = %v, want %v", testCase.id, got, testCase.want)
		}
	}
}
