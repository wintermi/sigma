// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime"
	"sort"
	"strings"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/base64data"
	"github.com/wintermi/sigma/internal/jsonutil"
	"github.com/wintermi/sigma/internal/providertext"
	"github.com/wintermi/sigma/internal/toolschema"
	"github.com/wintermi/sigma/internal/transform"
)

const (
	providerOptionRegion                       = "region"
	providerOptionModelID                      = "model_id"
	providerOptionModelIDGo                    = "modelID"
	providerOptionInferenceProfileARN          = "inference_profile_arn"
	providerOptionInferenceProfileARNGo        = "inferenceProfileARN"
	providerOptionEndpoint                     = "endpoint"
	providerOptionCredentialSource             = "credential_source"
	providerOptionCredentialSourceGo           = "credentialSource"
	providerOptionAdditionalModelRequestFields = "additional_model_request_fields"
	providerOptionAdditionalModelRequestGo     = "additionalModelRequestFields"
	providerOptionAdditionalResponsePaths      = "additional_model_response_field_paths"
	providerOptionAdditionalResponsePathsGo    = "additionalModelResponseFieldPaths"
	providerOptionRequestMetadata              = "request_metadata"
	providerOptionRequestMetadataGo            = "requestMetadata"
	providerOptionStopSequences                = "stop_sequences"
	providerOptionStopSequencesGo              = "stopSequences"
	providerOptionTopP                         = "top_p"
	providerOptionTopPGo                       = "topP"
	providerOptionToolChoice                   = "tool_choice"
	providerOptionToolChoiceGo                 = "toolChoice"
	providerOptionThinkingDisplay              = "thinking_display"
	providerOptionThinkingDisplayGo            = "thinkingDisplay"
	providerOptionInterleavedThinking          = "interleaved_thinking"
	providerOptionInterleavedThinkingGo        = "interleavedThinking"
	bedrockResponseFormatToolName              = "__sigma_json_response"
	bedrockFieldType                           = "type"
)

const (
	converseBlockText       = "text"
	converseBlockImage      = "image"
	converseBlockToolUse    = "tool_use"
	converseBlockToolResult = "tool_result"
	converseBlockReasoning  = "reasoning"
	converseBlockCachePoint = "cache_point"
)

// ConverseStreamClient is the narrow fakeable Bedrock runtime seam.
type ConverseStreamClient interface {
	ConverseStream(context.Context, ConverseRequest) (ConverseStream, error)
}

// ConverseRequest is the provider-owned request shape sent through the client seam.
type ConverseRequest struct {
	ModelID                           string                   `json:"modelId"`
	System                            []ConverseContentBlock   `json:"system,omitempty"`
	Messages                          []ConverseMessage        `json:"messages,omitempty"`
	InferenceConfig                   *ConverseInferenceConfig `json:"inferenceConfig,omitempty"`
	Tools                             []ConverseTool           `json:"tools,omitempty"`
	ToolChoice                        *sigma.BedrockToolChoice `json:"toolChoice,omitempty"`
	AdditionalModelRequestFields      map[string]any           `json:"additionalModelRequestFields,omitempty"`
	AdditionalModelResponseFieldPaths []string                 `json:"additionalModelResponseFieldPaths,omitempty"`
	RequestMetadata                   map[string]string        `json:"requestMetadata,omitempty"`
}

// ConverseMessage is a Bedrock Converse message without AWS SDK types.
type ConverseMessage struct {
	Role    string                 `json:"role"`
	Content []ConverseContentBlock `json:"content"`
}

// ConverseContentBlock is a provider-owned Converse content block.
type ConverseContentBlock struct {
	Type       string                   `json:"type"`
	Text       string                   `json:"text,omitempty"`
	Image      *ConverseImageBlock      `json:"image,omitempty"`
	ToolUse    *ConverseToolUseBlock    `json:"toolUse,omitempty"`
	ToolResult *ConverseToolResultBlock `json:"toolResult,omitempty"`
	Reasoning  *ConverseReasoningBlock  `json:"reasoning,omitempty"`
	CachePoint *ConverseCachePointBlock `json:"cachePoint,omitempty"`
}

// ConverseImageBlock carries inline image bytes as base64 text.
type ConverseImageBlock struct {
	Format string `json:"format"`
	Data   string `json:"data"`
}

// ConverseToolUseBlock carries an assistant tool request.
type ConverseToolUseBlock struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Input any    `json:"input,omitempty"`
}

// ConverseToolResultBlock carries a user tool result.
type ConverseToolResultBlock struct {
	ToolUseID string                      `json:"toolUseId"`
	Content   []ConverseToolResultContent `json:"content,omitempty"`
	Status    string                      `json:"status,omitempty"`
}

// ConverseToolResultContent carries one tool-result content item.
type ConverseToolResultContent struct {
	Type  string              `json:"type"`
	Text  string              `json:"text,omitempty"`
	Image *ConverseImageBlock `json:"image,omitempty"`
}

// ConverseReasoningBlock carries replayed reasoning content.
type ConverseReasoningBlock struct {
	Text              string `json:"text,omitempty"`
	Signature         string `json:"signature,omitempty"`
	ProviderSignature string `json:"providerSignature,omitempty"`
	Redacted          bool   `json:"redacted,omitempty"`
}

// ConverseCachePointBlock carries Bedrock prompt cache marker options.
type ConverseCachePointBlock struct {
	TTL string `json:"ttl,omitempty"`
}

// ConverseInferenceConfig carries portable Converse inference parameters.
type ConverseInferenceConfig struct {
	MaxTokens     *int     `json:"maxTokens,omitempty"`
	Temperature   *float64 `json:"temperature,omitempty"`
	TopP          *float64 `json:"topP,omitempty"`
	StopSequences []string `json:"stopSequences,omitempty"`
}

// ConverseTool carries a function tool spec.
type ConverseTool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputSchema any    `json:"inputSchema,omitempty"`
	Strict      bool   `json:"strict,omitempty"`
}

func conversePayload(model sigma.Model, req sigma.Request, opts sigma.Options, config Config) (ConverseRequest, error) {
	if err := validateCapabilities(model, req, opts); err != nil {
		return ConverseRequest{}, err
	}

	transformed, err := transform.Transform(transform.Input{
		TargetModel: model,
		Request:     req,
		// Bedrock models without input metadata, such as custom inference
		// profiles, keep their images; only declared text-only models get
		// placeholders.
		Policy: transform.Policy{AllowUnsupportedImages: len(model.SupportedInputs) == 0},
		Compatibility: transform.Compatibility{
			ConvertDeveloperRole:    true,
			DropUnansweredToolCalls: true,
			NormalizeToolCallID:     transform.SafeToolCallIDNormalizer(64),
		},
	})
	if err != nil {
		return ConverseRequest{}, err
	}

	transformed.Messages = transform.GroupToolResults(transformed.Messages)
	isClaude := isClaudeBedrockModel(model)
	messages, err := converseMessages(isClaude, supportsBedrockReasoningReplay(model), transformed)
	if err != nil {
		return ConverseRequest{}, err
	}
	payload := ConverseRequest{
		ModelID:                           bedrockModelID(config, model),
		Messages:                          messages,
		InferenceConfig:                   inferenceConfig(opts, model.Provider),
		AdditionalModelRequestFields:      additionalModelRequestFields(opts, model.Provider),
		RequestMetadata:                   requestMetadata(opts, model.Provider),
		AdditionalModelResponseFieldPaths: responseFieldPaths(opts, model.Provider),
	}
	if payload.ModelID == "" {
		return ConverseRequest{}, unsupportedError(model, "bedrock converse stream: model id is required")
	}
	if payload.InferenceConfig != nil && claudeRejectsTemperature(model) {
		payload.InferenceConfig.Temperature = nil
	}
	// Bedrock caps Claude output at 4096 tokens unless maxTokens is sent.
	if opts.MaxTokens == nil && model.MaxOutputTokens > 0 && isClaude {
		if payload.InferenceConfig == nil {
			payload.InferenceConfig = &ConverseInferenceConfig{}
		}
		maxTokens := model.MaxOutputTokens
		payload.InferenceConfig.MaxTokens = &maxTokens
	}
	if transformed.SystemPrompt != "" {
		payload.System = append(payload.System, ConverseContentBlock{Type: converseBlockText, Text: providertext.Clean(transformed.SystemPrompt)})
	}
	if cachePointsEnabled(model, opts.CacheRetention) {
		cachePoint := cachePointBlock(opts.CacheRetention)
		if len(payload.System) > 0 {
			payload.System = append(payload.System, cachePoint)
		}
		if len(payload.Messages) > 0 {
			last := len(payload.Messages) - 1
			if payload.Messages[last].Role == "user" {
				payload.Messages[last].Content = append(payload.Messages[last].Content, cachePoint)
			}
		}
	}
	tools := transformed.Tools
	toolChoice := bedrockToolChoice(opts, model.Provider)
	tools, toolChoice, err = addBedrockResponseFormatTool(model, tools, toolChoice, opts)
	if err != nil {
		return ConverseRequest{}, err
	}
	if len(tools) > 0 && (toolChoice == nil || toolChoice.Type != sigma.BedrockToolChoiceNone) {
		tools, err := converseTools(model, tools)
		if err != nil {
			return ConverseRequest{}, err
		}
		payload.Tools = tools
		payload.ToolChoice = toolChoice
	} else {
		// Bedrock rejects tool history without a toolConfig and has no "none"
		// tool choice, so with none the replayed tools are still declared,
		// without a choice.
		payload.Tools = replayToolSpecs(transformed.Messages)
	}
	// Claude rejects thinking when tool_choice forces a tool, and structured
	// output depends on forcing the synthetic tool, so it takes precedence.
	if isClaude && responseFormatToolForced(payload.ToolChoice) {
		return payload, nil
	}
	if thinkingFields := bedrockThinkingFields(model, opts, config, &payload); len(thinkingFields) > 0 {
		if payload.AdditionalModelRequestFields == nil {
			payload.AdditionalModelRequestFields = make(map[string]any)
		}
		for key, value := range thinkingFields {
			if key == "anthropic_beta" {
				value = mergeAnthropicBetas(payload.AdditionalModelRequestFields[key], value)
			}
			payload.AdditionalModelRequestFields[key] = value
		}
		if isClaude && claudeThinkingEnabled(thinkingFields) {
			omitClaudeThinkingSampling(payload.InferenceConfig)
		}
	}
	return payload, nil
}

// claudeRejectsTemperature reports Claude models that reject temperature at
// any setting. A model's own AnthropicMessagesCompat decides; otherwise the
// direct Anthropic catalog row for the same Claude model does, as Bedrock
// serves the same model.
func claudeRejectsTemperature(model sigma.Model) bool {
	if compat := model.AnthropicMessagesCompat; compat != nil && compat.SupportsTemperature != sigma.AnthropicCompatDefault {
		return compat.SupportsTemperature == sigma.AnthropicCompatUnsupported
	}
	id, ok := directClaudeModelID(model.ID)
	if !ok {
		return false
	}
	direct, ok := sigma.GetModel(sigma.ProviderAnthropic, id)
	return ok && direct.AnthropicMessagesCompat != nil &&
		direct.AnthropicMessagesCompat.SupportsTemperature == sigma.AnthropicCompatUnsupported
}

// directClaudeModelID returns the Anthropic API ID of a Bedrock Claude model
// ID, without its inference profile prefix or version suffix:
// "us.anthropic.claude-opus-4-6-v1" is "claude-opus-4-6".
func directClaudeModelID(bedrockID sigma.ModelID) (sigma.ModelID, bool) {
	_, id, ok := strings.Cut(string(bedrockID), "anthropic.")
	if !ok || !strings.HasPrefix(id, "claude-") {
		return "", false
	}
	id = strings.TrimSuffix(id, ":0")
	id = strings.TrimSuffix(id, "-v1")
	return sigma.ModelID(id), true
}

// claudeThinkingMinTopP is the lowest top_p Claude accepts while thinking.
const claudeThinkingMinTopP = 0.95

// omitClaudeThinkingSampling removes the sampling settings Claude rejects
// while thinking: any temperature, and a top_p below claudeThinkingMinTopP.
func omitClaudeThinkingSampling(config *ConverseInferenceConfig) {
	if config == nil {
		return
	}
	config.Temperature = nil
	if config.TopP != nil && *config.TopP < claudeThinkingMinTopP {
		config.TopP = nil
	}
}

// claudeThinkingEnabled reports whether Claude thinking fields turn thinking on.
func claudeThinkingEnabled(fields map[string]any) bool {
	thinking, ok := fields["thinking"].(map[string]any)
	if !ok {
		return false
	}
	kind, _ := thinking[bedrockFieldType].(string)
	return kind == "enabled" || kind == "adaptive"
}

func validateCapabilities(model sigma.Model, req sigma.Request, opts sigma.Options) error {
	toolChoice := bedrockToolChoice(opts, model.Provider)
	responseFormatRequested := opts.BedrockOptions != nil && opts.BedrockOptions.ResponseFormat != nil
	if (len(req.Tools) > 0 || responseFormatRequested) && !model.SupportsTools && (toolChoice == nil || toolChoice.Type != sigma.BedrockToolChoiceNone) {
		return unsupportedError(model, "target model does not support tools")
	}
	if opts.ThinkingBudgetTokens != nil && !model.SupportsThinking {
		return unsupportedError(model, "target model does not support thinking options")
	}
	if opts.ReasoningLevel != "" && opts.ReasoningLevel != sigma.ThinkingLevelOff && !model.SupportsThinking {
		return unsupportedError(model, "target model does not support thinking options")
	}
	// Images for a model without image input are replaced with placeholder
	// text by the transform rather than rejected.
	return validateNova2LiteThinking(model, opts)
}

func validateNova2LiteThinking(model sigma.Model, opts sigma.Options) error {
	if !isNova2LiteBedrockModel(model) {
		return nil
	}
	if opts.ThinkingBudgetTokens != nil {
		return unsupportedError(model, "Nova 2 Lite requires a reasoning level instead of a thinking token budget")
	}
	if opts.ReasoningLevel == "" || opts.ReasoningLevel == sigma.ThinkingLevelOff {
		return nil
	}
	if !model.SupportsThinkingLevel(opts.ReasoningLevel) {
		return unsupportedError(model, fmt.Sprintf("Nova 2 Lite does not support reasoning level %q", opts.ReasoningLevel))
	}
	if opts.ReasoningLevel != sigma.ThinkingLevelHigh {
		return nil
	}
	if opts.MaxTokens != nil || opts.Temperature != nil || (opts.BedrockOptions != nil && opts.BedrockOptions.TopP != nil) {
		return unsupportedError(model, "Nova 2 Lite high reasoning cannot be combined with max tokens, temperature, or top-p")
	}
	return nil
}

func addBedrockResponseFormatTool(model sigma.Model, tools []sigma.Tool, toolChoice *sigma.BedrockToolChoice, opts sigma.Options) ([]sigma.Tool, *sigma.BedrockToolChoice, error) {
	if opts.BedrockOptions == nil || opts.BedrockOptions.ResponseFormat == nil {
		return tools, toolChoice, nil
	}
	for _, tool := range tools {
		if tool.Name == bedrockResponseFormatToolName {
			return nil, nil, &sigma.Error{
				Code:     sigma.ErrorInvalidOptions,
				Message:  "bedrock response format synthetic tool name is already in use",
				Provider: model.Provider,
				Model:    model.ID,
				Err:      sigma.ErrInvalidOptions,
			}
		}
	}
	if toolChoice != nil && (toolChoice.Type != sigma.BedrockToolChoiceTool || toolChoice.Name != bedrockResponseFormatToolName) {
		return nil, nil, &sigma.Error{
			Code:     sigma.ErrorInvalidOptions,
			Message:  "bedrock response format cannot be combined with another tool choice",
			Provider: model.Provider,
			Model:    model.ID,
			Err:      sigma.ErrInvalidOptions,
		}
	}
	schema, err := bedrockResponseFormatSchema(opts.BedrockOptions.ResponseFormat)
	if err != nil {
		return nil, nil, &sigma.Error{
			Code:     sigma.ErrorInvalidOptions,
			Message:  fmt.Sprintf("bedrock response format schema is invalid: %v", err),
			Provider: model.Provider,
			Model:    model.ID,
			Err:      sigma.ErrInvalidOptions,
		}
	}
	synthetic := sigma.Tool{
		Name:        bedrockResponseFormatToolName,
		Description: "Return structured JSON response",
		InputSchema: schema,
	}
	out := make([]sigma.Tool, 0, len(tools)+1)
	out = append(out, synthetic)
	out = append(out, tools...)
	return out, &sigma.BedrockToolChoice{Type: sigma.BedrockToolChoiceTool, Name: bedrockResponseFormatToolName}, nil
}

// mergeAnthropicBetas keeps caller-supplied betas, such as the 1M context
// beta, ahead of the thinking betas instead of replacing them.
func mergeAnthropicBetas(existing any, added any) []string {
	var merged []string
	seen := make(map[string]bool)
	appendBetas := func(value any) {
		var betas []string
		switch typed := value.(type) {
		case []string:
			betas = typed
		case []any:
			for _, item := range typed {
				if beta, ok := item.(string); ok {
					betas = append(betas, beta)
				}
			}
		case string:
			betas = []string{typed}
		}
		for _, beta := range betas {
			if beta != "" && !seen[beta] {
				seen[beta] = true
				merged = append(merged, beta)
			}
		}
	}
	appendBetas(existing)
	appendBetas(added)
	return merged
}

func responseFormatToolForced(choice *sigma.BedrockToolChoice) bool {
	return choice != nil && choice.Type == sigma.BedrockToolChoiceTool && choice.Name == bedrockResponseFormatToolName
}

func bedrockResponseFormatSchema(value any) (any, error) {
	converted, err := jsonValue(value)
	if err != nil {
		return nil, err
	}
	format, ok := converted.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected JSON object")
	}
	if nested, ok := format["json_schema"].(map[string]any); ok {
		if schema, ok := nested["schema"]; ok {
			return schema, nil
		}
		return map[string]any{"type": "object"}, nil
	}
	if kind, _ := format["type"].(string); kind == "json_schema" {
		if schema, ok := format["schema"]; ok {
			return schema, nil
		}
		return map[string]any{"type": "object"}, nil
	}
	return format, nil
}

func unsupportedError(model sigma.Model, message string) error {
	return &sigma.Error{
		Code:     sigma.ErrorUnsupported,
		Message:  message,
		Provider: model.Provider,
		Model:    model.ID,
	}
}

func converseMessages(isClaude bool, supportsReplay bool, req sigma.Request) ([]ConverseMessage, error) {
	messages := make([]ConverseMessage, 0, len(req.Messages))
	for index := 0; index < len(req.Messages); index++ {
		message := req.Messages[index]
		if message.Role == sigma.RoleTool {
			converted, next, err := converseToolResults(isClaude, req.Messages, index)
			if err != nil {
				return nil, err
			}
			messages = appendConverseMessage(messages, converted)
			index = next - 1
			continue
		}
		converted, err := converseMessage(isClaude, supportsReplay, message)
		if err != nil {
			return nil, err
		}
		// Bedrock rejects messages with empty content arrays, so drop replayed
		// assistant turns whose blocks were all blank (for example aborted
		// requests).
		if message.Role == sigma.RoleAssistant && len(converted.Content) == 0 {
			continue
		}
		messages = appendConverseMessage(messages, converted)
	}
	return messages, nil
}

// appendConverseMessage appends message, merging it into the last message when
// both have the same role. Converse requires user and assistant turns to
// alternate, and a dropped empty turn, or a user message after tool results,
// would otherwise leave two turns of one role in a row.
func appendConverseMessage(messages []ConverseMessage, message ConverseMessage) []ConverseMessage {
	last := len(messages) - 1
	if last < 0 || messages[last].Role != message.Role {
		return append(messages, message)
	}
	earlier := messages[last].Content
	lead := 0
	if message.Role == "assistant" && (len(earlier) == 0 || earlier[0].Reasoning == nil) {
		for lead < len(message.Content) && message.Content[lead].Reasoning != nil {
			lead++
		}
	}
	// Claude with thinking enabled rejects an assistant turn that does not
	// start with reasoning, so when only the later turn starts with it, its
	// leading reasoning moves to the front. Everything else keeps its order.
	merged := make([]ConverseContentBlock, 0, len(earlier)+len(message.Content))
	merged = append(merged, message.Content[:lead]...)
	merged = append(merged, earlier...)
	merged = append(merged, message.Content[lead:]...)
	messages[last].Content = merged
	return messages
}

func converseMessage(isClaude bool, supportsReplay bool, message sigma.Message) (ConverseMessage, error) {
	switch message.Role {
	case sigma.RoleUser, sigma.RoleDeveloper:
		content, err := converseInputContent(message.Content)
		return ConverseMessage{Role: "user", Content: content}, err
	case sigma.RoleAssistant:
		content, err := converseAssistantContent(isClaude, supportsReplay, message.Content)
		return ConverseMessage{Role: "assistant", Content: content}, err
	case sigma.RoleTool:
		converted, _, err := converseToolResults(isClaude, []sigma.Message{message}, 0)
		return converted, err
	default:
		return ConverseMessage{}, fmt.Errorf("bedrock converse stream: unsupported message role %q", message.Role)
	}
}

func converseToolResults(isClaude bool, messages []sigma.Message, start int) (ConverseMessage, int, error) {
	content := []ConverseContentBlock{}
	var errorImages []ConverseContentBlock
	index := start
	for index < len(messages) && messages[index].Role == sigma.RoleTool {
		message := messages[index]
		// Claude rejects error tool results containing anything but text, so
		// for Claude their images follow the turn's tool results.
		split, hasErrorImages := transform.SplitErrorToolResultImages(message)
		hasErrorImages = hasErrorImages && isClaude
		if hasErrorImages {
			message.Content = split.Content
		}
		block, err := converseToolResult(message)
		if err != nil {
			return ConverseMessage{}, index, err
		}
		content = append(content, block)
		if hasErrorImages {
			images, err := converseInputContent(append([]sigma.ContentBlock{sigma.Text(split.Caption)}, split.Images...))
			if err != nil {
				return ConverseMessage{}, index, err
			}
			errorImages = append(errorImages, images...)
		}
		index++
	}
	return ConverseMessage{Role: "user", Content: append(content, errorImages...)}, index, nil
}

func converseToolResult(message sigma.Message) (ConverseContentBlock, error) {
	content, err := converseToolResultContent(message.Content)
	if err != nil {
		return ConverseContentBlock{}, err
	}
	return ConverseContentBlock{
		Type: converseBlockToolResult,
		ToolResult: &ConverseToolResultBlock{
			ToolUseID: message.ToolCallID,
			Content:   content,
			Status:    toolResultStatus(message.IsError),
		},
	}, nil
}

func converseToolResultContent(blocks []sigma.ContentBlock) ([]ConverseToolResultContent, error) {
	content := make([]ConverseToolResultContent, 0, len(blocks))
	for _, block := range blocks {
		switch block.Type {
		case sigma.ContentBlockText:
			// Bedrock rejects blank text blocks, so skip them here and fall
			// back to the placeholder below when nothing else remains.
			text := providertext.Clean(block.Text)
			if strings.TrimSpace(text) == "" {
				continue
			}
			content = append(content, ConverseToolResultContent{Type: converseBlockText, Text: text})
		case sigma.ContentBlockImage:
			image, err := converseImage(block)
			if err != nil {
				return nil, err
			}
			content = append(content, ConverseToolResultContent{Type: converseBlockImage, Image: image})
		default:
			return nil, fmt.Errorf("bedrock converse stream: unsupported tool result content block %q", block.Type)
		}
	}
	if len(content) == 0 {
		return []ConverseToolResultContent{{Type: converseBlockText, Text: emptyTextPlaceholder}}, nil
	}
	return content, nil
}

// emptyTextPlaceholder replaces required Bedrock text content whose replayed
// blocks were all blank, because Converse rejects blank text blocks.
const emptyTextPlaceholder = "<empty>"

func converseInputContent(blocks []sigma.ContentBlock) ([]ConverseContentBlock, error) {
	content := make([]ConverseContentBlock, 0, len(blocks))
	for _, block := range blocks {
		switch block.Type {
		case sigma.ContentBlockText:
			// Bedrock rejects blank text blocks, so skip them here and fall
			// back to the placeholder below when nothing else remains.
			text := providertext.Clean(block.Text)
			if strings.TrimSpace(text) == "" {
				continue
			}
			content = append(content, ConverseContentBlock{Type: converseBlockText, Text: text})
		case sigma.ContentBlockImage:
			image, err := converseImage(block)
			if err != nil {
				return nil, err
			}
			content = append(content, ConverseContentBlock{Type: converseBlockImage, Image: image})
		default:
			return nil, fmt.Errorf("bedrock converse stream: unsupported user content block %q", block.Type)
		}
	}
	if len(content) == 0 {
		return []ConverseContentBlock{{Type: converseBlockText, Text: emptyTextPlaceholder}}, nil
	}
	return content, nil
}

func converseAssistantContent(isClaude bool, supportsReplay bool, blocks []sigma.ContentBlock) ([]ConverseContentBlock, error) {
	content := make([]ConverseContentBlock, 0, len(blocks))
	for _, block := range blocks {
		switch block.Type {
		case sigma.ContentBlockText:
			// Bedrock rejects blank text blocks, so skip blank replay text.
			text := providertext.Clean(block.Text)
			if strings.TrimSpace(text) == "" {
				continue
			}
			content = append(content, ConverseContentBlock{Type: converseBlockText, Text: text})
		case sigma.ContentBlockThinking:
			if !supportsReplay {
				continue
			}
			thinkingText := providertext.Clean(block.ThinkingText)
			// Claude streams signed thinking without text when its display is
			// omitted, and requires the signed block back before the tool use
			// that followed it.
			signedClaude := isClaude && strings.TrimSpace(block.Signature) != ""
			if strings.TrimSpace(thinkingText) == "" && !block.Redacted && !signedClaude {
				continue
			}
			signature := block.Signature
			if !block.Redacted {
				if !isClaude {
					signature = ""
				} else if strings.TrimSpace(signature) == "" {
					content = append(content, ConverseContentBlock{Type: converseBlockText, Text: thinkingText})
					continue
				}
			}
			providerSignature := firstNonEmpty(block.ProviderSignature, block.Signature)
			if block.Redacted {
				if providerSignature == "" {
					continue
				}
				if strings.ContainsAny(providerSignature, "\r\n") || base64data.Validate(providerSignature) != nil {
					redactedContent, err := decodeBedrockBlob(providerSignature)
					if err != nil || len(redactedContent) == 0 {
						continue
					}
					providerSignature = base64.StdEncoding.EncodeToString(redactedContent)
				}
			}
			reasoning := &ConverseReasoningBlock{
				Text:              thinkingText,
				Signature:         signature,
				ProviderSignature: providerSignature,
				Redacted:          block.Redacted,
			}
			content = append(content, ConverseContentBlock{Type: converseBlockReasoning, Reasoning: reasoning})
		case sigma.ContentBlockToolCall:
			input, err := jsonValue(block.ToolArguments)
			if err != nil {
				return nil, fmt.Errorf("bedrock converse stream: tool %q input: %w", block.ToolName, err)
			}
			if input == nil {
				input = map[string]any{}
			}
			input = sanitizeBedrockDocument(input)
			content = append(content, ConverseContentBlock{
				Type: converseBlockToolUse,
				ToolUse: &ConverseToolUseBlock{
					ID:    block.ToolCallID,
					Name:  block.ToolName,
					Input: input,
				},
			})
		default:
			return nil, fmt.Errorf("bedrock converse stream: unsupported assistant content block %q", block.Type)
		}
	}
	return content, nil
}

func sanitizeBedrockDocument(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		delete(typed, "")
		for key, nested := range typed {
			typed[key] = sanitizeBedrockDocument(nested)
		}
	case []any:
		for index, nested := range typed {
			typed[index] = sanitizeBedrockDocument(nested)
		}
	}
	return value
}

func converseImage(block sigma.ContentBlock) (*ConverseImageBlock, error) {
	if block.ImageSource != "base64" {
		return nil, fmt.Errorf("bedrock converse stream: unsupported image source %q", block.ImageSource)
	}
	if block.Data == "" {
		return nil, fmt.Errorf("bedrock converse stream: image data is required")
	}
	if err := base64data.Validate(block.Data); err != nil {
		return nil, fmt.Errorf("bedrock converse stream: image data must be base64: %w", err)
	}
	format := imageFormat(block.MIMEType)
	if format == "" {
		return nil, fmt.Errorf("bedrock converse stream: unsupported image MIME type %q", block.MIMEType)
	}
	return &ConverseImageBlock{Format: format, Data: block.Data}, nil
}

func decodeBedrockBlob(value string) ([]byte, error) {
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err == nil {
		return decoded, nil
	}
	decoded, rawErr := base64.RawStdEncoding.DecodeString(value)
	if rawErr == nil {
		return decoded, nil
	}
	return nil, err
}

func converseTools(model sigma.Model, tools []sigma.Tool) ([]ConverseTool, error) {
	supportsStrict := bedrockSupportsStrictTools(model)
	isClaude := isClaudeBedrockModel(model)
	converted := make([]ConverseTool, 0, len(tools))
	for _, tool := range tools {
		if tool.ProviderDefinedType != "" {
			return nil, unsupportedError(model, fmt.Sprintf("provider-defined tool %q is not supported by bedrock converse stream", tool.ProviderDefinedType))
		}
		strict := supportsStrict && toolschema.Enabled(tool.ProviderMetadata)
		schema, err := converseToolSchema(tool, strict, isClaude)
		if err != nil {
			return nil, err
		}
		converted = append(converted, ConverseTool{
			Name:        tool.Name,
			Description: tool.Description,
			InputSchema: schema,
			Strict:      strict,
		})
	}
	return converted, nil
}

func converseToolSchema(tool sigma.Tool, strict bool, isClaude bool) (any, error) {
	if strict {
		var unsupported toolschema.UnsupportedKeyword
		if isClaude {
			unsupported = bedrockClaudeStrictUnsupportedKeyword
		}
		schema, err := toolschema.MakeStrictWith(tool.InputSchema, unsupported)
		if err != nil {
			return nil, fmt.Errorf("bedrock converse stream: tool %q strict schema: %w", tool.Name, err)
		}
		return schema, nil
	}
	schema, err := jsonValue(tool.InputSchema)
	if err != nil {
		return nil, fmt.Errorf("bedrock converse stream: tool %q schema: %w", tool.Name, err)
	}
	if schema == nil {
		return map[string]any{"type": "object"}, nil
	}
	return schema, nil
}

func supportsBedrockReasoningReplay(model sigma.Model) bool {
	if value, ok := model.ProviderMetadata["supportsReasoningReplay"].(bool); ok {
		return value
	}
	return true
}

func bedrockSupportsStrictTools(model sigma.Model) bool {
	if value, ok := model.ProviderMetadata["supportsStrictTools"].(bool); ok {
		return value
	}
	if value, ok := model.ProviderMetadata["supportsStrictMode"].(bool); ok {
		return value
	}
	if compat := model.AnthropicMessagesCompat; compat != nil && compat.SupportsStrictTools != sigma.AnthropicCompatDefault {
		return compat.SupportsStrictTools == sigma.AnthropicCompatSupported
	}
	id, ok := directClaudeModelID(model.ID)
	if !ok {
		return false
	}
	direct, ok := sigma.GetModel(sigma.ProviderAnthropic, id)
	return ok && direct.AnthropicMessagesCompat != nil &&
		direct.AnthropicMessagesCompat.SupportsStrictTools == sigma.AnthropicCompatSupported
}

func bedrockClaudeStrictUnsupportedKeyword(key string, value any) bool {
	switch key {
	case "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf",
		"maxItems", "uniqueItems", "minContains", "maxContains", "minProperties", "maxProperties":
		return true
	case "minItems":
		number, ok := value.(json.Number)
		return !ok || (number.String() != "0" && number.String() != "1")
	case "format":
		format, _ := value.(string)
		switch format {
		case "date-time", "time", "date", "duration", "email", "hostname", "uri", "ipv4", "ipv6", "uuid":
			return false
		}
		return true
	}
	return false
}

func replayToolSpecs(messages []sigma.Message) []ConverseTool {
	names := make(map[string]struct{})
	for _, message := range messages {
		switch message.Role {
		case sigma.RoleAssistant:
			for _, block := range message.Content {
				if block.Type == sigma.ContentBlockToolCall && block.ToolName != "" {
					names[block.ToolName] = struct{}{}
				}
			}
		case sigma.RoleTool:
			if message.ToolName != "" {
				names[message.ToolName] = struct{}{}
			}
		case sigma.RoleUser, sigma.RoleDeveloper:
			continue
		}
	}
	if len(names) == 0 {
		return nil
	}
	sorted := make([]string, 0, len(names))
	for name := range names {
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)

	tools := make([]ConverseTool, 0, len(sorted))
	for _, name := range sorted {
		tools = append(tools, ConverseTool{
			Name:        name,
			Description: name,
			InputSchema: map[string]any{"type": "object"},
		})
	}
	return tools
}

func bedrockModelID(config Config, model sigma.Model) string {
	if config.InferenceProfileARN != "" {
		return config.InferenceProfileARN
	}
	if config.ModelID != "" {
		return config.ModelID
	}
	return string(model.ID)
}

func inferenceConfig(opts sigma.Options, provider sigma.ProviderID) *ConverseInferenceConfig {
	config := &ConverseInferenceConfig{}
	if opts.MaxTokens != nil {
		config.MaxTokens = opts.MaxTokens
	}
	if opts.Temperature != nil {
		config.Temperature = opts.Temperature
	}
	if opts.BedrockOptions != nil && opts.BedrockOptions.TopP != nil {
		config.TopP = opts.BedrockOptions.TopP
	}
	options := providerOptions(opts, provider)
	if values, ok := stringSliceOption(options, providerOptionStopSequences); ok {
		config.StopSequences = values
	} else if values, ok := stringSliceOption(options, providerOptionStopSequencesGo); ok {
		config.StopSequences = values
	}
	if topP, ok := float64Option(options, providerOptionTopP); ok && config.TopP == nil {
		config.TopP = &topP
	} else if topP, ok := float64Option(options, providerOptionTopPGo); ok && config.TopP == nil {
		config.TopP = &topP
	}
	if opts.BedrockOptions != nil && len(opts.BedrockOptions.StopSequences) > 0 {
		config.StopSequences = append([]string(nil), opts.BedrockOptions.StopSequences...)
	}
	if config.MaxTokens == nil && config.Temperature == nil && config.TopP == nil && len(config.StopSequences) == 0 {
		return nil
	}
	return config
}

func additionalModelRequestFields(opts sigma.Options, provider sigma.ProviderID) map[string]any {
	options := providerOptions(opts, provider)
	fields := mapOption(options, providerOptionAdditionalModelRequestFields)
	if len(fields) == 0 {
		fields = mapOption(options, providerOptionAdditionalModelRequestGo)
	}
	copied := copyAnyMap(fields)
	if opts.BedrockOptions != nil && len(opts.BedrockOptions.AdditionalModelRequestFields) > 0 {
		if copied == nil {
			copied = make(map[string]any, len(opts.BedrockOptions.AdditionalModelRequestFields))
		}
		for key, value := range opts.BedrockOptions.AdditionalModelRequestFields {
			copied[key] = value
		}
	}
	if len(copied) == 0 {
		return nil
	}
	return copied
}

func responseFieldPaths(opts sigma.Options, provider sigma.ProviderID) []string {
	if opts.BedrockOptions != nil && len(opts.BedrockOptions.AdditionalModelResponseFieldPaths) > 0 {
		return append([]string(nil), opts.BedrockOptions.AdditionalModelResponseFieldPaths...)
	}
	options := providerOptions(opts, provider)
	if values := stringSlice(options[providerOptionAdditionalResponsePaths]); len(values) > 0 {
		return values
	}
	return stringSlice(options[providerOptionAdditionalResponsePathsGo])
}

func requestMetadata(opts sigma.Options, provider sigma.ProviderID) map[string]string {
	converted := make(map[string]string)
	for key, value := range opts.Metadata {
		if text, ok := value.(string); ok {
			converted[key] = text
		}
	}
	options := providerOptions(opts, provider)
	for key, value := range stringMapOption(options, providerOptionRequestMetadata) {
		converted[key] = value
	}
	for key, value := range stringMapOption(options, providerOptionRequestMetadataGo) {
		converted[key] = value
	}
	if opts.BedrockOptions != nil {
		for key, value := range opts.BedrockOptions.RequestMetadata {
			converted[key] = value
		}
	}
	if len(converted) == 0 {
		return nil
	}
	return converted
}

func bedrockToolChoice(opts sigma.Options, provider sigma.ProviderID) *sigma.BedrockToolChoice {
	if opts.BedrockOptions != nil && opts.BedrockOptions.ToolChoice != nil {
		toolChoice := *opts.BedrockOptions.ToolChoice
		return &toolChoice
	}
	options := providerOptions(opts, provider)
	if choice, ok := stringOption(options, providerOptionToolChoice); ok {
		return stringToolChoice(choice)
	}
	if choice, ok := stringOption(options, providerOptionToolChoiceGo); ok {
		return stringToolChoice(choice)
	}
	if choice := mapToolChoice(mapOption(options, providerOptionToolChoice)); choice != nil {
		return choice
	}
	if choice := mapToolChoice(mapOption(options, providerOptionToolChoiceGo)); choice != nil {
		return choice
	}
	if opts.ToolChoice != "" {
		return &sigma.BedrockToolChoice{Type: sigma.BedrockToolChoiceType(opts.ToolChoice)}
	}
	return nil
}

func stringToolChoice(choice string) *sigma.BedrockToolChoice {
	return &sigma.BedrockToolChoice{Type: sigma.BedrockToolChoiceType(choice)}
}

func mapToolChoice(values map[string]any) *sigma.BedrockToolChoice {
	if len(values) == 0 {
		return nil
	}
	choice := sigma.BedrockToolChoice{}
	if text, ok := values["type"].(string); ok {
		choice.Type = sigma.BedrockToolChoiceType(text)
	}
	if text, ok := values["name"].(string); ok {
		choice.Name = text
	}
	if choice.Type == "" && choice.Name == "" {
		return nil
	}
	return &choice
}

func bedrockThinkingFields(model sigma.Model, opts sigma.Options, config Config, payload *ConverseRequest) map[string]any {
	if !model.SupportsThinking {
		return nil
	}
	if !isClaudeBedrockModel(model) && !isNova2LiteBedrockModel(model) && !isOpenAIGPTBedrockModel(model) {
		if opts.ThinkingBudgetTokens != nil {
			return map[string]any{
				"thinking": map[string]any{
					"type":          "enabled",
					"budget_tokens": *opts.ThinkingBudgetTokens,
				},
			}
		}
		level := opts.ReasoningLevel
		if level == "" {
			level = sigma.ThinkingLevelOff
		}
		if !model.SupportsThinkingLevel(level) {
			return nil
		}
		if effort := model.ThinkingLevelMap[level]; effort != "" {
			return map[string]any{"reasoning_effort": effort}
		}
		return nil
	}
	if opts.ThinkingBudgetTokens == nil && (opts.ReasoningLevel == "" || opts.ReasoningLevel == sigma.ThinkingLevelOff) {
		return nil
	}
	if isNova2LiteBedrockModel(model) {
		effort, _ := model.ProviderThinkingLevel(opts.ReasoningLevel)
		return map[string]any{
			"reasoningConfig": map[string]any{
				bedrockFieldType:     "enabled",
				"maxReasoningEffort": effort,
			},
		}
	}
	if fields, ok := bedrockOpenAIReasoningFields(model, opts.ReasoningLevel); ok {
		return fields
	}

	display := bedrockThinkingDisplay(model, opts, config)
	// Adaptive models reject budget thinking, so a positive budget still selects
	// adaptive thinking; a zero or negative budget falls through to disabled.
	if supportsAdaptiveThinking(model) && (opts.ThinkingBudgetTokens == nil || *opts.ThinkingBudgetTokens > 0) {
		thinking := map[string]any{"type": "adaptive"}
		if display != "" {
			thinking["display"] = display
		}
		fields := map[string]any{
			"thinking":      thinking,
			"output_config": map[string]any{"effort": bedrockThinkingEffort(model, opts.ReasoningLevel)},
		}
		// Replayed signed thinking is bound to the system prompt and tools it was
		// created with; drop stale blocks instead of failing the replay. GovCloud
		// rejects the field, as it does display.
		if supportsThinkingBlockBinding(model) && !isGovCloudBedrockTarget(model, config) {
			thinking["block_binding"] = map[string]any{"prefix_mismatch_behavior": "drop_block"}
			fields["anthropic_beta"] = []string{"thinking-binding-controls-2026-08-01"}
		}
		return fields
	}

	budget := bedrockThinkingBudget(opts)
	maxTokens := model.MaxOutputTokens
	if maxTokens <= 0 {
		maxTokens = 1024
	}
	if opts.MaxTokens != nil {
		maxTokens = *opts.MaxTokens
	}
	interleaved := bedrockInterleavedThinking(opts, model.Provider)
	// Only interleaved tool use permits a budget larger than the output cap.
	// Otherwise reserve output space, matching the direct Messages adapter.
	if !interleaved || len(payload.Tools) == 0 {
		budget = min(budget, maxTokens-1024)
	}
	if budget < 1024 {
		return map[string]any{"thinking": map[string]any{bedrockFieldType: "disabled"}}
	}
	if opts.MaxTokens == nil {
		if payload.InferenceConfig == nil {
			payload.InferenceConfig = &ConverseInferenceConfig{}
		}
		payload.InferenceConfig.MaxTokens = &maxTokens
	}
	thinking := map[string]any{
		"type":          "enabled",
		"budget_tokens": budget,
	}
	if display != "" {
		thinking["display"] = display
	}
	fields := map[string]any{"thinking": thinking}
	if interleaved {
		fields["anthropic_beta"] = []string{"interleaved-thinking-2025-05-14"}
	}
	return fields
}

func isOpenAIGPTBedrockModel(model sigma.Model) bool {
	for _, candidate := range modelMatchCandidates(model) {
		if strings.Contains(candidate, "gpt-") {
			return true
		}
	}
	return false
}

// bedrockOpenAIReasoningFields maps a thinking level for OpenAI models, which
// take a reasoning effort rather than a thinking budget. gpt-oss uses a flat
// reasoning_effort limited to low through high; other GPT models use a nested
// reasoning.effort. Bedrock rejects minimal, so it is sent as low.
func bedrockOpenAIReasoningFields(model sigma.Model, level sigma.ThinkingLevel) (map[string]any, bool) {
	gpt, gptOSS := false, false
	for _, candidate := range modelMatchCandidates(model) {
		gpt = gpt || strings.Contains(candidate, "gpt-")
		gptOSS = gptOSS || strings.Contains(candidate, "gpt-oss")
	}
	if !gpt {
		return nil, false
	}
	if level == "" || level == sigma.ThinkingLevelOff {
		return nil, true
	}
	effort := string(level)
	if level == sigma.ThinkingLevelMinimal {
		effort = "low"
	}
	if gptOSS {
		if level == sigma.ThinkingLevelXHigh || level == sigma.ThinkingLevelMax {
			effort = "high"
		}
		return map[string]any{"reasoning_effort": effort}, true
	}
	if mapped := model.ThinkingLevelMap[level]; mapped != "" {
		effort = mapped
	}
	return map[string]any{"reasoning": map[string]any{"effort": effort}}, true
}

func bedrockThinkingDisplay(model sigma.Model, opts sigma.Options, config Config) string {
	if isGovCloudBedrockTarget(model, config) {
		return ""
	}
	if opts.BedrockOptions != nil && opts.BedrockOptions.ThinkingDisplay != "" {
		return string(opts.BedrockOptions.ThinkingDisplay)
	}
	options := providerOptions(opts, model.Provider)
	if value, ok := stringOption(options, providerOptionThinkingDisplay); ok {
		return value
	}
	if value, ok := stringOption(options, providerOptionThinkingDisplayGo); ok {
		return value
	}
	return string(sigma.BedrockThinkingDisplaySummarized)
}

func bedrockThinkingEffort(model sigma.Model, level sigma.ThinkingLevel) string {
	if level == sigma.ThinkingLevelXHigh {
		// Only native families accept xhigh; others use an explicit mapping or high.
		if supportsNativeXHighEffort(model) {
			return "xhigh"
		}
		if value := model.ThinkingLevelMap[level]; value != "" {
			return value
		}
		return "high"
	}
	// Levels without an effort of their own, such as minimal, use the mapping below.
	if level != "" {
		if value, ok := model.ProviderThinkingLevel(level); ok && validBedrockClaudeEffort(value) {
			return value
		}
	}
	switch level {
	case sigma.ThinkingLevelMinimal, sigma.ThinkingLevelLow:
		return "low"
	case sigma.ThinkingLevelMedium:
		return "medium"
	case sigma.ThinkingLevelHigh, sigma.ThinkingLevelXHigh:
		return "high"
	default:
		return "high"
	}
}

func validBedrockClaudeEffort(effort string) bool {
	switch effort {
	case "low", "medium", "high", "xhigh", "max":
		return true
	default:
		return false
	}
}

func bedrockThinkingBudget(opts sigma.Options) int {
	if opts.ThinkingBudgetTokens != nil {
		return *opts.ThinkingBudgetTokens
	}
	switch opts.ReasoningLevel {
	case sigma.ThinkingLevelMinimal:
		return 1024
	case sigma.ThinkingLevelLow:
		return 2048
	case sigma.ThinkingLevelMedium:
		return 8192
	case sigma.ThinkingLevelHigh, sigma.ThinkingLevelXHigh, sigma.ThinkingLevelMax:
		return 16384
	default:
		return 1024
	}
}

func bedrockInterleavedThinking(opts sigma.Options, provider sigma.ProviderID) bool {
	if opts.BedrockOptions != nil && opts.BedrockOptions.InterleavedThinking != nil {
		return *opts.BedrockOptions.InterleavedThinking
	}
	options := providerOptions(opts, provider)
	if value, ok := boolOption(options, providerOptionInterleavedThinking); ok {
		return value
	}
	if value, ok := boolOption(options, providerOptionInterleavedThinkingGo); ok {
		return value
	}
	return true
}

func cachePointsEnabled(model sigma.Model, retention sigma.CacheRetention) bool {
	if retention == "" || retention == sigma.CacheRetentionNone {
		return false
	}
	return supportsPromptCaching(model)
}

func cachePointBlock(retention sigma.CacheRetention) ConverseContentBlock {
	block := ConverseContentBlock{
		Type:       converseBlockCachePoint,
		CachePoint: &ConverseCachePointBlock{},
	}
	if retention == sigma.CacheRetentionLong || retention == sigma.CacheRetentionPersistent {
		block.CachePoint.TTL = "1h"
	}
	return block
}

func isClaudeBedrockModel(model sigma.Model) bool {
	for _, candidate := range modelMatchCandidates(model) {
		if strings.Contains(candidate, "anthropic.claude") ||
			strings.Contains(candidate, "anthropic/claude") ||
			strings.Contains(candidate, "claude") {
			return true
		}
	}
	return false
}

func isNova2LiteBedrockModel(model sigma.Model) bool {
	for _, candidate := range modelMatchCandidates(model) {
		if strings.Contains(candidate, "amazon.nova-2-lite") || strings.Contains(candidate, "amazon-nova-2-lite") {
			return true
		}
	}
	return false
}

func supportsPromptCaching(model sigma.Model) bool {
	candidates := modelMatchCandidates(model)
	hasClaude := false
	for _, candidate := range candidates {
		if strings.Contains(candidate, "claude") {
			hasClaude = true
			break
		}
	}
	if !hasClaude {
		return false
	}
	for _, candidate := range candidates {
		// Claude 5-family patterns must not match claude-3-5-* model IDs, so
		// match the family names explicitly instead of a bare "-5".
		if strings.Contains(candidate, "-4-") ||
			strings.Contains(candidate, "claude-5") ||
			strings.Contains(candidate, "sonnet-5") ||
			strings.Contains(candidate, "opus-5") ||
			strings.Contains(candidate, "haiku-5") ||
			strings.Contains(candidate, "fable-5") ||
			strings.Contains(candidate, "claude-3-7-sonnet") ||
			strings.Contains(candidate, "claude-3-5-haiku") {
			return true
		}
	}
	return false
}

func supportsAdaptiveThinking(model sigma.Model) bool {
	for _, candidate := range modelMatchCandidates(model) {
		if strings.Contains(candidate, "opus-4-6") ||
			strings.Contains(candidate, "opus-4-7") ||
			strings.Contains(candidate, "opus-4-8") ||
			strings.Contains(candidate, "sonnet-4-6") ||
			strings.Contains(candidate, "claude-5") ||
			strings.Contains(candidate, "sonnet-5") ||
			strings.Contains(candidate, "haiku-5") ||
			strings.Contains(candidate, "opus-5") ||
			strings.Contains(candidate, "fable-5") {
			return true
		}
	}
	return false
}

// supportsThinkingBlockBinding reports Claude families that accept
// thinking.block_binding; Opus 4.6 and Sonnet 4.6 reject it.
func supportsThinkingBlockBinding(model sigma.Model) bool {
	for _, candidate := range modelMatchCandidates(model) {
		if strings.Contains(candidate, "opus-4-7") ||
			strings.Contains(candidate, "opus-4-8") ||
			strings.Contains(candidate, "opus-5") ||
			strings.Contains(candidate, "sonnet-5") ||
			strings.Contains(candidate, "haiku-5") ||
			strings.Contains(candidate, "fable-5") {
			return true
		}
	}
	return false
}

func supportsNativeXHighEffort(model sigma.Model) bool {
	for _, candidate := range modelMatchCandidates(model) {
		if strings.Contains(candidate, "opus-4-7") ||
			strings.Contains(candidate, "opus-4-8") ||
			strings.Contains(candidate, "opus-5") ||
			strings.Contains(candidate, "sonnet-5") ||
			strings.Contains(candidate, "haiku-5") ||
			strings.Contains(candidate, "fable-5") {
			return true
		}
	}
	return false
}

func isGovCloudBedrockTarget(model sigma.Model, config Config) bool {
	if strings.HasPrefix(strings.ToLower(config.Region), "us-gov-") {
		return true
	}
	id := strings.ToLower(string(model.ID))
	return strings.HasPrefix(id, "us-gov.") || strings.HasPrefix(id, "arn:aws-us-gov:")
}

func modelMatchCandidates(model sigma.Model) []string {
	values := []string{string(model.ID)}
	if model.Name != "" {
		values = append(values, model.Name)
	}
	candidates := make([]string, 0, len(values)*2)
	for _, value := range values {
		lower := strings.ToLower(value)
		candidates = append(candidates, lower, normalizeModelCandidate(lower))
	}
	return candidates
}

var modelCandidateReplacer = strings.NewReplacer(" ", "-", "_", "-", ".", "-", ":", "-")

func normalizeModelCandidate(value string) string {
	return modelCandidateReplacer.Replace(value)
}

func stringMapOption(options map[string]any, key string) map[string]string {
	if len(options) == 0 {
		return nil
	}
	switch values := options[key].(type) {
	case map[string]string:
		return copyStringMap(values)
	case map[string]any:
		converted := make(map[string]string, len(values))
		for key, value := range values {
			if text, ok := value.(string); ok {
				converted[key] = text
			}
		}
		return converted
	default:
		return nil
	}
}

func providerOptions(opts sigma.Options, provider sigma.ProviderID) map[string]any {
	if len(opts.ProviderOptions) == 0 {
		return nil
	}
	if values := opts.ProviderOptions[provider]; len(values) > 0 {
		return values
	}
	return opts.ProviderOptions[sigma.ProviderAmazonBedrock]
}

func toolResultStatus(isError bool) string {
	if isError {
		return "error"
	}
	return "success"
}

func imageFormat(mimeType string) string {
	mediaType, _, err := mime.ParseMediaType(mimeType)
	if err != nil {
		mediaType = mimeType
	}
	switch strings.ToLower(mediaType) {
	case "image/png":
		return "png"
	case "image/jpeg", "image/jpg":
		return "jpeg"
	case "image/gif":
		return "gif"
	case "image/webp":
		return "webp"
	default:
		return ""
	}
}

func jsonValue(value any) (any, error) {
	switch v := value.(type) {
	case nil:
		return nil, nil
	case json.RawMessage:
		var out any
		if err := jsonutil.Decode(v, &out); err != nil {
			return nil, err
		}
		return out, nil
	case []byte:
		var out any
		if err := jsonutil.Decode(v, &out); err != nil {
			return nil, err
		}
		return out, nil
	case sigma.Schema:
		return jsonValue(map[string]any(v))
	default:
		// Arguments decoded from a provider response only need a copy.
		if cloned, ok := jsonutil.NormalizeValue(value); ok {
			return cloned, nil
		}
		data, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		var out any
		if err := jsonutil.Decode(data, &out); err != nil {
			return nil, err
		}
		return out, nil
	}
}

func mapOption(options map[string]any, key string) map[string]any {
	if len(options) == 0 {
		return nil
	}
	value, _ := options[key].(map[string]any)
	return value
}

func stringOption(options map[string]any, key string) (string, bool) {
	if len(options) == 0 {
		return "", false
	}
	value, ok := options[key].(string)
	return value, ok && value != ""
}

func boolOption(options map[string]any, key string) (bool, bool) {
	if len(options) == 0 {
		return false, false
	}
	value, ok := options[key].(bool)
	return value, ok
}

func float64Option(options map[string]any, key string) (float64, bool) {
	if len(options) == 0 {
		return 0, false
	}
	switch value := options[key].(type) {
	case float64:
		return value, true
	case float32:
		return float64(value), true
	case int:
		return float64(value), true
	default:
		return 0, false
	}
}

func stringSliceOption(options map[string]any, key string) ([]string, bool) {
	if len(options) == 0 {
		return nil, false
	}
	values := stringSlice(options[key])
	return values, len(values) > 0
}

func stringSlice(value any) []string {
	switch v := value.(type) {
	case []string:
		return append([]string(nil), v...)
	case []any:
		values := make([]string, 0, len(v))
		for _, item := range v {
			if text, ok := item.(string); ok {
				values = append(values, text)
			}
		}
		return values
	default:
		return nil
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

func copyStringMap(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	copied := make(map[string]string, len(values))
	for key, value := range values {
		copied[key] = value
	}
	return copied
}
