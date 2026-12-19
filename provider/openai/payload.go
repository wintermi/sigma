// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/base64data"
	"github.com/wintermi/sigma/internal/jsonutil"
	"github.com/wintermi/sigma/internal/providertext"
	"github.com/wintermi/sigma/internal/toolschema"
	"github.com/wintermi/sigma/internal/transform"
)

const (
	openAIPromptCacheKeyMaxLength  = 64
	openAICompletionsAnswerReserve = 1024

	providerOptionBaseURL         = "base_url"
	providerOptionBaseURLCamel    = "baseURL"
	providerOptionEndpoint        = "endpoint"
	providerOptionIncludeUsage    = "include_usage"
	providerOptionIncludeUsageGo  = "includeUsage"
	providerOptionSessionHeader   = "session_id_header"
	providerOptionSessionHeaderGo = "sessionIDHeader"
	providerOptionExtraBody       = "extra_body"
	providerOptionExtraBodyGo     = "extraBody"
	providerOptionOrganization    = "organization"
	providerOptionProject         = "project"
	providerOptionRole            = "role"
)

func chatCompletionsPayload(model sigma.Model, req sigma.Request, opts sigma.Options, compat completionsCompat) (map[string]any, error) {
	cleaned := transform.DropUnansweredToolCalls(transform.ReplaceUnsupportedImages(model, transform.PrepareReplay(model, req)))
	cleaned.Messages = transform.GroupToolResults(cleaned.Messages)
	deferredTools := transform.PlanDeferredTools(cleaned, compat.deferredToolsMode == deferredToolsModeKimi, nil)
	grammarToolInputProperties, err := chatGrammarToolInputProperties(cleaned, opts, compat)
	if err != nil {
		return nil, err
	}
	messages, err := chatMessages(model, cleaned, opts.CacheRetention, compat, deferredTools.Deferred, grammarToolInputProperties)
	if err != nil {
		return nil, err
	}
	if err := validateReasoningLevel(model, opts); err != nil {
		return nil, err
	}
	hasImmediateTools := len(deferredTools.Immediate) > 0
	if err := validateChatToolChoice(model, opts, compat); err != nil {
		return nil, err
	}

	payload := openAIPayloadWithModelSamplingDefaults(model)
	payload["model"] = string(model.ID)
	payload["messages"] = messages
	payload["stream"] = true
	if includeUsage(opts, model.Provider) {
		if compat.supportsStreamingUsage {
			payload["stream_options"] = map[string]any{"include_usage": true}
		}
	}
	if opts.Temperature != nil {
		payload["temperature"] = *opts.Temperature
	}
	if opts.MaxTokens != nil {
		payload[string(compat.maxTokensField)] = *opts.MaxTokens
	}
	if len(opts.Metadata) > 0 {
		payload["metadata"] = copyAnyMap(opts.Metadata)
	}
	addChatPromptCache(payload, opts, compat)
	addReasoning(payload, model, opts, compat)
	addThinkingTokenBudget(payload, model, opts, compat)
	addChatOpenAIOptions(payload, opts, compat)
	if hasImmediateTools {
		tools, err := chatTools(model, deferredTools.Immediate, compat, grammarToolInputProperties)
		if err != nil {
			return nil, err
		}
		payload["tools"] = tools
		if compat.supportsToolStream {
			payload["tool_stream"] = true
		}
	} else if compat.requiresToolsForToolHistory && hasToolHistory(cleaned.Messages) {
		payload["tools"] = []map[string]any{}
	}
	addChatToolChoice(payload, opts)

	addOpenAISamplingParameters(payload, opts)
	for key, value := range extraBody(opts, model.Provider) {
		if key == "store" && !compat.supportsStore {
			continue
		}
		payload[key] = value
	}
	if cacheControl := anthropicCacheControl(opts.CacheRetention, compat.cacheControlFormat); cacheControl != nil {
		addAnthropicCacheControl(payload, cacheControl)
	}
	addRouting(payload, opts, model.Provider, compat)
	if n, supplied := payload["n"]; supplied && !jsonutil.IsOne(n) {
		return nil, &sigma.Error{Code: sigma.ErrorInvalidOptions, Provider: model.Provider, Model: model.ID, Message: "chat completions requires n to be one"}
	}
	return payload, nil
}

func addOpenAISamplingParameters(payload map[string]any, opts sigma.Options) {
	if opts.OpenAIOptions == nil {
		return
	}
	for key, value := range opts.OpenAIOptions.SamplingParameters {
		payload[key] = value
	}
}

func openAIPayloadWithModelSamplingDefaults(model sigma.Model) map[string]any {
	payload := copyAnyMap(modelOpenAISamplingParameters(model))
	if payload == nil {
		payload = make(map[string]any)
	}
	return payload
}

func modelOpenAISamplingParameters(model sigma.Model) map[string]any {
	switch model.API {
	case sigma.APIOpenAICompletions, sigma.APIOpenAIResponses, sigma.APIAzureOpenAIResponses:
		parameters, _ := model.ProviderMetadata[sigma.MetadataOpenAISamplingParameters].(map[string]any)
		return parameters
	default:
		return nil
	}
}

func chatGrammarToolsEnabled(opts sigma.Options, compat completionsCompat) bool {
	if opts.OpenAIOptions != nil && opts.OpenAIOptions.EnableGrammarTools != nil {
		return *opts.OpenAIOptions.EnableGrammarTools
	}
	return compat.supportsGrammarTools
}

func chatGrammarToolInputProperties(req sigma.Request, opts sigma.Options, compat completionsCompat) (map[string]string, error) {
	return grammarToolInputProperties("openai completions", req, chatGrammarToolsEnabled(opts, compat))
}

func validateChatToolChoice(model sigma.Model, opts sigma.Options, compat completionsCompat) error {
	if compat.supportsRequiredToolChoice || opts.OpenAIOptions == nil || opts.OpenAIOptions.ToolChoice == nil {
		return nil
	}
	if !openAIToolChoiceRequired(opts.OpenAIOptions.ToolChoice) {
		return nil
	}
	return &sigma.Error{
		Code:     sigma.ErrorInvalidOptions,
		Message:  "tool choice required is not supported by model metadata",
		Provider: model.Provider,
		Model:    model.ID,
		Err:      sigma.ErrInvalidOptions,
	}
}

func openAIToolChoiceRequired(value any) bool {
	switch choice := value.(type) {
	case string:
		return choice == "required"
	case map[string]any:
		kind, _ := choice[providerToolOptionTypeKey].(string)
		return kind == "required"
	default:
		return false
	}
}

// validateReasoningLevel checks the level that is sent, which a typed
// OpenAIOptions.ReasoningEffort overrides.
func validateReasoningLevel(model sigma.Model, opts sigma.Options) error {
	level := requestedReasoningLevel(opts)
	if level == "" {
		return nil
	}
	if model.SupportsThinkingLevel(level) {
		return nil
	}
	return &sigma.Error{
		Code:     sigma.ErrorInvalidOptions,
		Message:  fmt.Sprintf("thinking level %q is not supported by model metadata", level),
		Provider: model.Provider,
		Model:    model.ID,
		Err:      sigma.ErrInvalidOptions,
	}
}

func addChatPromptCache(payload map[string]any, opts sigma.Options, compat completionsCompat) {
	// Some compatible routes support cache keys but not explicit long retention.
	if compat.cacheControlFormat == sigma.OpenAICompletionsCacheControlAnthropic ||
		(compat.cacheControlFormat == sigma.OpenAICompletionsCacheControlUnsupported && compat.supportsLongCacheRetention) {
		return
	}
	addOpenAIPromptCache(payload, opts, compat)
}

func addOpenAIPromptCache(payload map[string]any, opts sigma.Options, compat completionsCompat) {
	if key := openAIPromptCacheKey(opts); key != "" && compat.supportsPromptCacheKey {
		payload["prompt_cache_key"] = key
	}
	if compat.supportsLongCacheRetention && opts.CacheRetention.CacheLongLived() && (opts.OpenAIOptions == nil || opts.OpenAIOptions.PromptCacheRetention == "") {
		payload["prompt_cache_retention"] = "24h"
	}
}

func openAIPromptCacheKey(opts sigma.Options) string {
	if opts.SessionID == "" || !opts.CacheRetention.CacheEnabled() {
		return ""
	}
	return clampOpenAIPromptCacheKey(opts.SessionID)
}

func clampOpenAIPromptCacheKey(value string) string {
	runes := []rune(value)
	if len(runes) > openAIPromptCacheKeyMaxLength {
		runes = runes[:openAIPromptCacheKeyMaxLength]
	}
	return string(runes)
}

func addChatOpenAIOptions(payload map[string]any, opts sigma.Options, compat completionsCompat) {
	if opts.OpenAIOptions == nil {
		return
	}
	if opts.OpenAIOptions.ResponseFormat != nil {
		payload["response_format"] = chatResponseFormat(opts.OpenAIOptions.ResponseFormat, compat)
	}
	if opts.OpenAIOptions.TopLogprobs > 0 {
		payload["logprobs"] = true
		payload["top_logprobs"] = opts.OpenAIOptions.TopLogprobs
	}
	if opts.OpenAIOptions.ReasoningSummary != "" {
		addReasoningSummary(payload, opts.OpenAIOptions.ReasoningSummary, compat)
	}
	if opts.OpenAIOptions.ServiceTier != "" {
		payload["service_tier"] = opts.OpenAIOptions.ServiceTier
	}
	if opts.OpenAIOptions.PromptCacheRetention != "" &&
		compat.cacheControlFormat != sigma.OpenAICompletionsCacheControlUnsupported &&
		compat.supportsLongCacheRetention {
		payload["prompt_cache_retention"] = opts.OpenAIOptions.PromptCacheRetention
	}
}

func addChatToolChoice(payload map[string]any, opts sigma.Options) {
	if opts.ToolChoice != "" {
		payload["tool_choice"] = string(opts.ToolChoice)
	}
	if opts.OpenAIOptions != nil && opts.OpenAIOptions.ToolChoice != nil {
		payload["tool_choice"] = opts.OpenAIOptions.ToolChoice
	}
}

func chatResponseFormat(value any, compat completionsCompat) any {
	if compat.supportsJSONSchemaResponseFormat {
		return value
	}
	responseFormat, ok := value.(map[string]any)
	if !ok {
		return value
	}
	if formatType, _ := responseFormat[providerToolOptionTypeKey].(string); formatType != "json_schema" {
		return value
	}
	return map[string]any{providerToolOptionTypeKey: "json_object"}
}

func chatMessages(model sigma.Model, req sigma.Request, retention sigma.CacheRetention, compat completionsCompat, deferredTools map[string]sigma.Tool, grammarToolInputProperties map[string]string) ([]map[string]any, error) {
	req.Messages = mapChatToolCallIDs(req.Messages)
	systemPrompt := req.SystemPrompt
	inputMessages := req.Messages
	if compat.foldMidConversationDeveloperMessages {
		var folded []string
		if systemPrompt != "" {
			folded = append(folded, providerText(systemPrompt))
		}
		remaining := make([]sigma.Message, 0, len(req.Messages))
		for _, message := range req.Messages {
			if message.Role == sigma.RoleDeveloper && allTextBlocks(message.Content) {
				if text := textContent(message.Content); text != "" {
					folded = append(folded, text)
				}
				continue
			}
			remaining = append(remaining, message)
		}
		systemPrompt = strings.Join(folded, "\n\n")
		inputMessages = remaining
	}
	messages := make([]map[string]any, 0, len(inputMessages)+1)
	if systemPrompt != "" {
		message := map[string]any{
			"role":    "system",
			"content": providerText(systemPrompt),
		}
		addCacheControl(message, retention, compat)
		messages = append(messages, message)
	}
	toolNames := make(map[string]string)
	loadedDeferredToolNames := make(map[string]struct{})
	for index := 0; index < len(inputMessages); index++ {
		message := inputMessages[index]
		if message.Role == sigma.RoleTool {
			nextIndex, err := appendToolRunMessages(&messages, inputMessages, index, model, retention, compat, toolNames, deferredTools, loadedDeferredToolNames, grammarToolInputProperties)
			if err != nil {
				return nil, err
			}
			index = nextIndex
			continue
		}
		converted, err := chatMessage(model, message, retention, compat, toolNames, grammarToolInputProperties)
		if err != nil {
			return nil, err
		}
		if converted == nil {
			continue
		}
		messages = append(messages, converted)
		if message.Role == sigma.RoleAssistant {
			recordToolNames(toolNames, message.Content)
		}
	}
	return repairMessages(messages, compat), nil
}

func appendToolRunMessages(messages *[]map[string]any, input []sigma.Message, start int, model sigma.Model, retention sigma.CacheRetention, compat completionsCompat, toolNames map[string]string, deferredTools map[string]sigma.Tool, loadedDeferredToolNames map[string]struct{}, grammarToolInputProperties map[string]string) (int, error) {
	var mediaParts []map[string]any
	var tools []sigma.Tool
	index := start
	for ; index < len(input) && input[index].Role == sigma.RoleTool; index++ {
		toolMessage := input[index]
		for _, name := range toolMessage.AddedToolNames {
			tool, ok := deferredTools[name]
			if !ok {
				continue
			}
			if _, loaded := loadedDeferredToolNames[name]; loaded {
				continue
			}
			loadedDeferredToolNames[name] = struct{}{}
			tools = append(tools, tool)
		}
		converted, err := chatMessage(model, toolMessage, retention, compat, toolNames, grammarToolInputProperties)
		if err != nil {
			return start, err
		}
		*messages = append(*messages, converted)
		if model.SupportsImages() {
			parts, err := toolResultImageParts(toolMessage)
			if err != nil {
				return start, err
			}
			mediaParts = append(mediaParts, parts...)
		}
		if !model.SupportsDocuments() {
			if hasDocumentContent(toolMessage.Content) {
				return start, unsupportedDocumentInputError(model, "openai completions")
			}
			continue
		}
		parts, err := toolResultDocumentParts(toolMessage)
		if err != nil {
			return start, err
		}
		mediaParts = append(mediaParts, parts...)
	}
	if len(mediaParts) > 0 {
		*messages = append(*messages, toolResultMediaMessage(mediaParts))
	}
	if len(tools) > 0 {
		converted, err := chatTools(model, tools, compat, grammarToolInputProperties)
		if err != nil {
			return start, err
		}
		*messages = append(*messages, map[string]any{"role": "system", "tools": converted})
	}
	return index - 1, nil
}

func chatMessage(model sigma.Model, message sigma.Message, retention sigma.CacheRetention, compat completionsCompat, toolNames map[string]string, grammarToolInputProperties map[string]string) (map[string]any, error) {
	switch message.Role {
	case sigma.RoleUser, sigma.RoleDeveloper:
		content, err := inputContent(model, message)
		if err != nil {
			return nil, err
		}
		role := string(message.Role)
		if message.Role == sigma.RoleDeveloper && !compat.supportsDeveloperRole {
			role = "system"
		}
		converted := map[string]any{
			"role":    role,
			"content": content,
		}
		addCacheControl(converted, retention, compat)
		return converted, nil
	case sigma.RoleAssistant:
		converted := map[string]any{"role": "assistant"}
		text, reasoningContent, toolCalls, err := assistantContent(message.Content, compat, grammarToolInputProperties)
		if err != nil {
			return nil, err
		}
		reasoningDetails := preservedReasoningDetails(model, message)
		if text != "" {
			converted["content"] = text
		}
		if compat.requiresReasoningContentOnAssistantMessages &&
			(compat.reasoningFormat != sigma.OpenAICompletionsReasoningZAI || sameOpenAICompletionsProvenance(model, message)) {
			// Another model's thinking is not replayed as this model's reasoning.
			if differentOpenAICompletionsProvenance(model, message) {
				reasoningContent = ""
			}
			converted["reasoning_content"] = reasoningContent
		} else if len(reasoningDetails) == 0 && sameOpenAICompletionsProvenance(model, message) {
			if field, reasoning := sourceFieldReasoning(model, message.Content); field != "" {
				converted[field] = reasoning
			}
			if opaque := latestReasoningOpaque(message.Content); opaque != "" {
				converted["reasoning_opaque"] = opaque
			}
		}
		if len(reasoningDetails) > 0 {
			converted["reasoning_details"] = reasoningDetails
		}
		if len(toolCalls) > 0 {
			converted["tool_calls"] = toolCalls
			if text == "" && compat.requiresAssistantContent {
				converted["content"] = ""
			}
		}
		if !assistantHasContent(converted) {
			return nil, nil
		}
		return converted, nil
	case sigma.RoleTool:
		// Some providers reject whitespace-only tool content, so it gets the
		// same placeholder as empty output.
		content := textContent(message.Content)
		if strings.TrimSpace(content) == "" {
			content = ""
		}
		if content == "" && hasImageContent(message.Content) {
			content = "(see attached image)"
		}
		if content == "" && hasDocumentContent(message.Content) {
			content = "(see attached document)"
		}
		if content == "" {
			content = "(no tool output)"
		}
		converted := map[string]any{
			"role":         "tool",
			"tool_call_id": message.ToolCallID,
			"content":      content,
		}
		if compat.requiresToolResultName {
			name := message.ToolName
			if name == "" {
				name = toolNames[message.ToolCallID]
			}
			if name != "" {
				converted["name"] = name
			}
		}
		return converted, nil
	default:
		return nil, fmt.Errorf("openai completions: unsupported message role %q", message.Role)
	}
}

// assistantHasContent reports whether an assistant turn can be replayed.
// Reasoning alone does not count: compatible servers require content or tool
// calls on assistant messages.
func assistantHasContent(message map[string]any) bool {
	if content, ok := message["content"].(string); ok && content != "" {
		return true
	}
	if toolCalls, ok := message["tool_calls"].([]map[string]any); ok && len(toolCalls) > 0 {
		return true
	}
	return false
}

func hasToolHistory(messages []sigma.Message) bool {
	for _, message := range messages {
		if message.Role == sigma.RoleTool {
			return true
		}
		if message.Role != sigma.RoleAssistant {
			continue
		}
		for _, block := range message.Content {
			if block.Type == sigma.ContentBlockToolCall {
				return true
			}
		}
	}
	return false
}

func inputContent(model sigma.Model, message sigma.Message) (any, error) {
	if len(message.Content) == 0 {
		return "", nil
	}
	if len(message.Content) == 1 && message.Content[0].Type == sigma.ContentBlockText {
		return providerText(message.Content[0].Text), nil
	}

	parts := make([]map[string]any, 0, len(message.Content))
	for _, block := range message.Content {
		switch block.Type {
		case sigma.ContentBlockText:
			parts = append(parts, map[string]any{
				providerToolOptionTypeKey: "text",
				"text":                    providerText(block.Text),
			})
		case sigma.ContentBlockImage:
			if message.Role != sigma.RoleUser {
				return nil, fmt.Errorf("openai completions: image content is only supported for user messages")
			}
			url, err := imageURL(block)
			if err != nil {
				return nil, err
			}
			parts = append(parts, map[string]any{
				providerToolOptionTypeKey: "image_url",
				"image_url": map[string]any{
					"url": url,
				},
			})
		case sigma.ContentBlockDocument:
			if !model.SupportsDocuments() {
				return nil, unsupportedDocumentInputError(model, "openai completions")
			}
			file, err := openAIFile(block)
			if err != nil {
				return nil, fmt.Errorf("openai completions: %w", err)
			}
			parts = append(parts, map[string]any{
				providerToolOptionTypeKey: "file",
				"file":                    file,
			})
		default:
			return nil, fmt.Errorf("openai completions: unsupported input content block %q", block.Type)
		}
	}
	return parts, nil
}

func imageURL(block sigma.ContentBlock) (string, error) {
	switch block.ImageSource {
	case "url":
		if block.URL == "" {
			return "", fmt.Errorf("openai completions: image URL is required")
		}
		return block.URL, nil
	case "base64":
		if block.Data == "" {
			return "", fmt.Errorf("openai completions: image data is required")
		}
		mimeType := block.MIMEType
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		if err := base64data.Validate(block.Data); err != nil {
			return "", fmt.Errorf("openai completions: image data must be base64: %w", err)
		}
		return "data:" + mimeType + ";base64," + block.Data, nil
	default:
		return "", fmt.Errorf("openai completions: unsupported image source %q", block.ImageSource)
	}
}

func openAIFile(block sigma.ContentBlock) (map[string]any, error) {
	switch block.DocumentSource {
	case "base64":
		if block.Data == "" {
			return nil, fmt.Errorf("document data is required")
		}
		if err := base64data.Validate(block.Data); err != nil {
			return nil, fmt.Errorf("document data must be base64: %w", err)
		}
		mimeType := block.MIMEType
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		file := map[string]any{
			"file_data": "data:" + mimeType + ";base64," + block.Data,
		}
		if block.Filename != "" {
			file["filename"] = block.Filename
		}
		return file, nil
	case "url":
		if block.URL == "" {
			return nil, fmt.Errorf("document URL is required")
		}
		file := map[string]any{"file_url": block.URL}
		if block.Filename != "" {
			file["filename"] = block.Filename
		}
		return file, nil
	case "file_id":
		if block.FileID == "" {
			return nil, fmt.Errorf("document file id is required")
		}
		file := map[string]any{"file_id": block.FileID}
		if block.Filename != "" {
			file["filename"] = block.Filename
		}
		return file, nil
	default:
		return nil, fmt.Errorf("unsupported document source %q", block.DocumentSource)
	}
}

func unsupportedDocumentInputError(model sigma.Model, provider string) error {
	return &sigma.Error{
		Code:     sigma.ErrorUnsupported,
		Message:  provider + ": document content is not supported by model metadata",
		Provider: model.Provider,
		Model:    model.ID,
	}
}

func assistantContent(blocks []sigma.ContentBlock, compat completionsCompat, grammarToolInputProperties map[string]string) (string, string, []map[string]any, error) {
	var text strings.Builder
	var reasoningContent strings.Builder
	var toolCalls []map[string]any
	for _, block := range blocks {
		switch block.Type {
		case sigma.ContentBlockText:
			text.WriteString(providerText(block.Text))
		case sigma.ContentBlockThinking:
			if block.ThinkingText == "" {
				continue
			}
			if compat.requiresReasoningContentOnAssistantMessages {
				appendContent(&reasoningContent, providerText(block.ThinkingText))
			}
		case sigma.ContentBlockToolCall:
			if property, ok := grammarToolInputProperties[block.ToolName]; ok {
				input, err := grammarToolCallInput("openai completions", block.ToolName, block.ToolArguments, property)
				if err != nil {
					return "", "", nil, err
				}
				toolCalls = append(toolCalls, map[string]any{
					"id":                      block.ToolCallID,
					providerToolOptionTypeKey: "custom",
					"custom": map[string]any{
						"name":  block.ToolName,
						"input": input,
					},
				})
				continue
			}
			arguments, err := toolArgumentsString(block.ToolArguments)
			if err != nil {
				return "", "", nil, err
			}
			toolCalls = append(toolCalls, map[string]any{
				"id":                      block.ToolCallID,
				providerToolOptionTypeKey: "function",
				"function": map[string]any{
					"name":      block.ToolName,
					"arguments": arguments,
				},
			})
		default:
			return "", "", nil, fmt.Errorf("openai completions: unsupported assistant content block %q", block.Type)
		}
	}
	return text.String(), reasoningContent.String(), toolCalls, nil
}

func preservedReasoningDetails(model sigma.Model, message sigma.Message) []any {
	if !sameOpenAICompletionsProvenance(model, message) {
		return nil
	}
	for _, block := range message.Content {
		value, ok := block.ProviderMetadata[orderedReasoningDetailsMetadataKey]
		if !ok {
			continue
		}
		if details := validatedReasoningDetails(value); len(details) > 0 {
			return details
		}
	}
	var legacy []any
	for _, block := range message.Content {
		if block.Type == sigma.ContentBlockToolCall {
			legacy = append(legacy, validatedReasoningDetails(block.ProviderMetadata["reasoning_details"])...)
		}
	}
	return legacy
}

const (
	providerMetadataReasoningField = "reasoning_field"
	reasoningFieldContent          = "reasoning_content"
	reasoningFieldReasoning        = "reasoning"
	reasoningFieldText             = "reasoning_text"
)

func replayableReasoningField(field string) bool {
	return field == reasoningFieldContent || field == reasoningFieldReasoning || field == reasoningFieldText
}

// sourceFieldReasoning returns a model's own thinking and the field it streamed
// in, so thinking models such as Kimi receive their reasoning back where they
// emitted it when a tool loop continues.
func sourceFieldReasoning(model sigma.Model, blocks []sigma.ContentBlock) (string, string) {
	var field string
	var reasoning []string
	for _, block := range blocks {
		if block.Type != sigma.ContentBlockThinking || strings.TrimSpace(block.ThinkingText) == "" {
			continue
		}
		if field == "" {
			field, _ = block.ProviderMetadata[providerMetadataReasoningField].(string)
		}
		reasoning = append(reasoning, providerText(block.ThinkingText))
	}
	if !replayableReasoningField(field) {
		return "", ""
	}
	if model.Provider == sigma.ProviderOpenCodeGo && field == reasoningFieldReasoning {
		field = reasoningFieldContent
	}
	return field, strings.Join(reasoning, "\n")
}

// latestReasoningOpaque returns the GitHub Copilot reasoning_opaque value
// that streaming stored as the provider signature of a thinking block.
func latestReasoningOpaque(blocks []sigma.ContentBlock) string {
	for i := len(blocks) - 1; i >= 0; i-- {
		if blocks[i].Type == sigma.ContentBlockThinking && blocks[i].ProviderSignature != "" {
			return blocks[i].ProviderSignature
		}
	}
	return ""
}

// differentOpenAICompletionsProvenance reports whether message records a
// provider, API, or model that differs from model. Responses replay uses it
// too.
func differentOpenAICompletionsProvenance(model sigma.Model, message sigma.Message) bool {
	return (message.Provider != "" && message.Provider != model.Provider) ||
		(message.API != "" && message.API != model.API) ||
		(message.Model != "" && message.Model != model.ID)
}

func sameOpenAICompletionsProvenance(model sigma.Model, message sigma.Message) bool {
	return message.Provider != "" && message.API != "" && message.Model != "" &&
		message.Provider == model.Provider && message.API == model.API && message.Model == model.ID
}

// mapChatToolCallIDs reserves existing safe IDs before allocating wire IDs.
// Hash the entire source ID, including Responses item IDs, to retain identity.
func mapChatToolCallIDs(messages []sigma.Message) []sigma.Message {
	safe := func(id string) bool {
		if id == "" || len(id) > 40 {
			return false
		}
		for _, r := range id {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			default:
				return false
			}
		}
		return true
	}
	needsMapping := false
	for i := range messages {
		if id := messages[i].ToolCallID; id != "" && !safe(id) {
			needsMapping = true
			break
		}
		for j := range messages[i].Content {
			if id := messages[i].Content[j].ToolCallID; id != "" && !safe(id) {
				needsMapping = true
				break
			}
		}
		if needsMapping {
			break
		}
	}
	if !needsMapping {
		return messages
	}
	mapped := map[string]string{"": ""}
	used := make(map[string]bool)
	reserve := func(id string) {
		if safe(id) {
			mapped[id] = id
			used[id] = true
		}
	}
	for i := range messages {
		reserve(messages[i].ToolCallID)
		for j := range messages[i].Content {
			reserve(messages[i].Content[j].ToolCallID)
		}
	}
	normalize := func(id string) string {
		if result, exists := mapped[id]; exists {
			return result
		}
		var prefix strings.Builder
		for _, r := range id {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
				prefix.WriteRune(r)
			} else {
				prefix.WriteByte('_')
			}
			if prefix.Len() == 23 {
				break
			}
		}
		digest := sha256.Sum256([]byte(id))
		hash := fmt.Sprintf("_%x", digest[:8])
		base := prefix.String()
		candidate := base + hash
		// There are at most len(used) occupied candidates, so this bound suffices.
		for attempt := 1; used[candidate] && attempt <= len(used); attempt++ {
			suffix := fmt.Sprintf("_%d", attempt)
			candidate = base[:min(len(base), 40-len(hash)-len(suffix))] + hash + suffix
		}
		used[candidate] = true
		mapped[id] = candidate
		return candidate
	}
	result := make([]sigma.Message, len(messages))
	for index, message := range messages {
		result[index] = message
		result[index].ToolCallID = normalize(message.ToolCallID)
		result[index].Content = append([]sigma.ContentBlock(nil), message.Content...)
		for blockIndex := range result[index].Content {
			result[index].Content[blockIndex].ToolCallID = normalize(message.Content[blockIndex].ToolCallID)
		}
	}
	return result
}

func appendContent(builder *strings.Builder, text string) {
	text = providerText(text)
	if builder.Len() > 0 {
		builder.WriteByte('\n')
	}
	builder.WriteString(text)
}

func textContent(blocks []sigma.ContentBlock) string {
	var texts []string
	for _, block := range blocks {
		if block.Type == sigma.ContentBlockText {
			texts = append(texts, providerText(block.Text))
		}
	}
	return strings.Join(texts, "\n")
}

func allTextBlocks(blocks []sigma.ContentBlock) bool {
	for _, block := range blocks {
		if block.Type != sigma.ContentBlockText {
			return false
		}
	}
	return true
}

func hasImageContent(blocks []sigma.ContentBlock) bool {
	for _, block := range blocks {
		if block.Type == sigma.ContentBlockImage {
			return true
		}
	}
	return false
}

func hasDocumentContent(blocks []sigma.ContentBlock) bool {
	for _, block := range blocks {
		if block.Type == sigma.ContentBlockDocument {
			return true
		}
	}
	return false
}

func toolResultImageParts(message sigma.Message) ([]map[string]any, error) {
	var parts []map[string]any
	for _, block := range message.Content {
		if block.Type != sigma.ContentBlockImage {
			continue
		}
		url, err := imageURL(block)
		if err != nil {
			return nil, err
		}
		parts = append(parts, map[string]any{
			providerToolOptionTypeKey: "image_url",
			"image_url": map[string]any{
				"url": url,
			},
		})
	}
	return parts, nil
}

func toolResultDocumentParts(message sigma.Message) ([]map[string]any, error) {
	var parts []map[string]any
	for _, block := range message.Content {
		if block.Type != sigma.ContentBlockDocument {
			continue
		}
		file, err := openAIFile(block)
		if err != nil {
			return nil, fmt.Errorf("openai completions: %w", err)
		}
		parts = append(parts, map[string]any{
			providerToolOptionTypeKey: "file",
			"file":                    file,
		})
	}
	return parts, nil
}

func toolResultMediaMessage(mediaParts []map[string]any) map[string]any {
	parts := make([]map[string]any, 0, 1+len(mediaParts))
	parts = append(parts, map[string]any{
		providerToolOptionTypeKey: "text",
		"text":                    "Attached media from tool result:",
	})
	parts = append(parts, mediaParts...)
	return map[string]any{
		"role":    "user",
		"content": parts,
	}
}

func chatTools(model sigma.Model, tools []sigma.Tool, compat completionsCompat, grammarToolInputProperties map[string]string) ([]map[string]any, error) {
	converted := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		if tool.ProviderDefinedType != "" {
			return nil, unsupportedProviderToolError(model, tool)
		}
		if _, ok := grammarToolInputProperties[tool.Name]; ok {
			converted = append(converted, map[string]any{
				providerToolOptionTypeKey: "custom",
				"custom": map[string]any{
					"name":        tool.Name,
					"description": tool.Description,
					"format": map[string]any{
						providerToolOptionTypeKey: "grammar",
						"grammar": map[string]any{
							"syntax":     tool.OpenAIGrammar.Syntax,
							"definition": tool.OpenAIGrammar.Definition,
						},
					},
				},
			})
			continue
		}
		strict, hasStrict := tool.ProviderMetadata["strict"].(bool)
		parameters, err := chatToolParameters(tool, compat.supportsStrictTools && strict)
		if err != nil {
			return nil, err
		}
		function := map[string]any{
			"name":        tool.Name,
			"description": tool.Description,
			"parameters":  parameters,
		}
		if compat.supportsStrictTools && hasStrict {
			function["strict"] = strict
		}
		converted = append(converted, map[string]any{
			providerToolOptionTypeKey: "function",
			"function":                function,
		})
	}
	return converted, nil
}

func chatToolParameters(tool sigma.Tool, strict bool) (any, error) {
	if strict {
		parameters, err := toolschema.MakeStrict(tool.InputSchema)
		if err != nil {
			return nil, fmt.Errorf("openai completions: tool %q strict schema: %w", tool.Name, err)
		}
		return parameters, nil
	}
	parameters, err := jsonValue(tool.InputSchema)
	if err != nil {
		return nil, fmt.Errorf("openai completions: tool %q schema: %w", tool.Name, err)
	}
	if parameters == nil {
		parameters = map[string]any{providerToolOptionTypeKey: "object"}
	}
	return parameters, nil
}

func unsupportedProviderToolError(model sigma.Model, tool sigma.Tool) error {
	return &sigma.Error{
		Code:     sigma.ErrorUnsupported,
		Message:  fmt.Sprintf("provider-defined tool %q is not supported by api %s", tool.ProviderDefinedType, model.API),
		Provider: model.Provider,
		Model:    model.ID,
	}
}

func toolArgumentsString(arguments any) (string, error) {
	text, err := providertext.ToolArgumentsText(arguments)
	if err != nil {
		return "", fmt.Errorf("openai completions: tool arguments: %w", err)
	}
	return text, nil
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

func reasoningEffort(model sigma.Model, opts sigma.Options) string {
	level := requestedReasoningLevel(opts)
	if level == "" || level == sigma.ThinkingLevelOff {
		return ""
	}
	if value, ok := model.ProviderThinkingLevel(level); ok {
		return value
	}
	if model.SupportsReasoning() {
		return string(level)
	}
	return ""
}

// explicitOffEffort returns the effort sent when the caller explicitly turns
// reasoning off on a reasoning model: the model's mapped off value, otherwise
// fallback. It returns "" for any other level.
func explicitOffEffort(model sigma.Model, opts sigma.Options, fallback string) string {
	if requestedReasoningLevel(opts) != sigma.ThinkingLevelOff || !model.SupportsReasoning() {
		return ""
	}
	if value := model.ThinkingLevelMap[sigma.ThinkingLevelOff]; value != "" {
		return value
	}
	return fallback
}

func requestedReasoningLevel(opts sigma.Options) sigma.ThinkingLevel {
	level := opts.ReasoningLevel
	if opts.OpenAIOptions != nil && opts.OpenAIOptions.ReasoningEffort != "" {
		level = opts.OpenAIOptions.ReasoningEffort
	}
	return level
}

func addReasoning(payload map[string]any, model sigma.Model, opts sigma.Options, compat completionsCompat) {
	if compat.reasoningFormat == sigma.OpenAICompletionsReasoningFireworks {
		addFireworksReasoning(payload, model, opts, compat)
		return
	}
	if compat.reasoningFormat == sigma.OpenAICompletionsReasoningDeepSeek {
		addDeepSeekReasoning(payload, model, opts, compat)
		return
	}
	if compat.reasoningFormat == sigma.OpenAICompletionsReasoningStringThinking {
		addStringThinkingReasoning(payload, model, opts)
		return
	}
	if compat.reasoningFormat == sigma.OpenAICompletionsReasoningTogether {
		addTogetherReasoning(payload, model, opts, compat)
		return
	}
	if compat.reasoningFormat == sigma.OpenAICompletionsReasoningBaseten {
		addBasetenReasoning(payload, model, opts, compat)
		return
	}
	if compat.reasoningFormat == sigma.OpenAICompletionsReasoningQwen {
		addQwenReasoning(payload, model, opts, compat)
		return
	}
	if compat.reasoningFormat == sigma.OpenAICompletionsReasoningZAI {
		addZAIReasoning(payload, model, opts, compat)
		return
	}
	if compat.reasoningFormat == sigma.OpenAICompletionsReasoningAntLing {
		addDeepSeekReasoning(payload, model, opts, compat)
		return
	}

	effort := reasoningEffort(model, opts)
	//nolint:exhaustive
	switch compat.reasoningFormat {
	case sigma.OpenAICompletionsReasoningEffort:
		if effort == "" {
			// An explicit Off sends the model's mapped off value; without
			// one, the provider applies its default effort.
			effort = explicitOffEffort(model, opts, "")
		}
		if effort == "" {
			return
		}
		if compat.supportsReasoningEffort {
			payload["reasoning_effort"] = effort
		}
	case sigma.OpenAICompletionsReasoningObject:
		if !compat.supportsReasoningEffort {
			return
		}
		if effort == "" {
			effort = objectReasoningOffEffort(model, opts)
		}
		if effort != "" {
			payload["reasoning"] = map[string]any{"effort": effort}
		}
	}
}

// objectReasoningOffEffort returns the effort for a request without a
// reasoning level: an explicit Off sends the model's mapped off value, or
// "none", since OpenRouter otherwise applies the model's default reasoning;
// an unset level sends the mapped off value if there is one.
func objectReasoningOffEffort(model sigma.Model, opts sigma.Options) string {
	if requestedReasoningLevel(opts) == sigma.ThinkingLevelOff {
		return explicitOffEffort(model, opts, "none")
	}
	return model.ThinkingLevelMap[sigma.ThinkingLevelOff]
}

func addThinkingTokenBudget(payload map[string]any, model sigma.Model, opts sigma.Options, compat completionsCompat) {
	if compat.thinkingTokenBudgetField == sigma.OpenAICompletionsThinkingTokenBudgetDefault ||
		!model.SupportsReasoning() {
		return
	}
	level := requestedReasoningLevel(opts)
	if level == "" || level == sigma.ThinkingLevelOff {
		return
	}
	requestedBudget := 0
	if opts.ThinkingBudgetTokens != nil {
		if *opts.ThinkingBudgetTokens <= 0 {
			return
		}
		requestedBudget = *opts.ThinkingBudgetTokens
	} else {
		requestedBudget = defaultOpenAICompletionsThinkingBudget(level)
	}
	if requestedBudget <= 0 {
		return
	}
	ceiling := model.MaxOutputTokens
	if opts.MaxTokens != nil {
		ceiling = *opts.MaxTokens
	}
	budget := min(requestedBudget, ceiling-openAICompletionsAnswerReserve)
	if budget > 0 {
		payload[string(compat.thinkingTokenBudgetField)] = budget
	}
}

func defaultOpenAICompletionsThinkingBudget(level sigma.ThinkingLevel) int {
	switch level {
	case sigma.ThinkingLevelMinimal:
		return 1024
	case sigma.ThinkingLevelLow:
		return 2048
	case sigma.ThinkingLevelMedium:
		return 8192
	case sigma.ThinkingLevelHigh, sigma.ThinkingLevelXHigh, sigma.ThinkingLevelMax:
		return 16384
	default:
		return 0
	}
}

func addTogetherReasoning(payload map[string]any, model sigma.Model, opts sigma.Options, compat completionsCompat) {
	if !model.SupportsReasoning() {
		return
	}
	effort := reasoningEffort(model, opts)
	payload["reasoning"] = map[string]any{"enabled": effort != ""}
	if effort != "" && compat.supportsReasoningEffort {
		payload["reasoning_effort"] = effort
	}
}

func addBasetenReasoning(payload map[string]any, model sigma.Model, opts sigma.Options, compat completionsCompat) {
	if !model.SupportsReasoning() {
		return
	}
	level := requestedReasoningLevel(opts)
	enabled := level != "" && level != sigma.ThinkingLevelOff
	payload["chat_template_args"] = map[string]any{"enable_thinking": enabled}
	if !compat.supportsReasoningEffort {
		return
	}

	effort := ""
	if enabled {
		effort = reasoningEffort(model, opts)
	} else if off, ok := model.ThinkingLevelMap[sigma.ThinkingLevelOff]; ok {
		effort = off
	}
	if effort != "" {
		payload["reasoning_effort"] = effort
	}
}

func addQwenReasoning(payload map[string]any, model sigma.Model, opts sigma.Options, compat completionsCompat) {
	if !model.SupportsReasoning() {
		return
	}
	effort := reasoningEffort(model, opts)
	payload["enable_thinking"] = effort != ""
	if effort != "" && compat.supportsReasoningEffort {
		payload["reasoning_effort"] = effort
	}
}

func addZAIReasoning(payload map[string]any, model sigma.Model, opts sigma.Options, compat completionsCompat) {
	if !model.SupportsReasoning() {
		return
	}
	state := "disabled"
	level := requestedReasoningLevel(opts)
	if level != "" && level != sigma.ThinkingLevelOff {
		state = "enabled"
	}
	thinking := map[string]any{providerToolOptionTypeKey: state}
	if state == "enabled" {
		thinking["clear_thinking"] = false
	}
	payload["thinking"] = thinking
	if effort := reasoningEffort(model, opts); state == "enabled" && compat.supportsReasoningEffort && effort != "" {
		payload["reasoning_effort"] = effort
	}
}

func addDeepSeekReasoning(payload map[string]any, model sigma.Model, opts sigma.Options, compat completionsCompat) {
	if !model.SupportsReasoning() {
		return
	}
	effort := reasoningEffort(model, opts)
	if effort == "" {
		if !model.SupportsThinkingLevel(sigma.ThinkingLevelOff) {
			return
		}
		payload["thinking"] = map[string]any{providerToolOptionTypeKey: "disabled"}
		return
	}
	payload["thinking"] = map[string]any{providerToolOptionTypeKey: "enabled"}
	if compat.supportsReasoningEffort {
		payload["reasoning_effort"] = effort
	}
}

func addStringThinkingReasoning(payload map[string]any, model sigma.Model, opts sigma.Options) {
	if !model.SupportsReasoning() {
		return
	}
	level := opts.ReasoningLevel
	if opts.OpenAIOptions != nil && opts.OpenAIOptions.ReasoningEffort != "" {
		level = opts.OpenAIOptions.ReasoningEffort
	}
	if level != "" && level != sigma.ThinkingLevelOff {
		if effort, ok := model.ProviderThinkingLevel(level); ok {
			payload["thinking"] = effort
			return
		}
		payload["thinking"] = string(level)
		return
	}
	if off, ok := model.ThinkingLevelMap[sigma.ThinkingLevelOff]; ok {
		payload["thinking"] = off
	}
}

func addFireworksReasoning(payload map[string]any, model sigma.Model, opts sigma.Options, compat completionsCompat) {
	if opts.ThinkingBudgetTokens != nil {
		payload["thinking"] = map[string]any{
			providerToolOptionTypeKey: "enabled",
			"budget_tokens":           *opts.ThinkingBudgetTokens,
		}
		return
	}
	if effort := reasoningEffort(model, opts); effort != "" {
		if compat.supportsReasoningEffort {
			payload["reasoning_effort"] = effort
		}
	}
}

func addReasoningSummary(payload map[string]any, summary string, compat completionsCompat) {
	if summary == "" {
		return
	}
	if compat.reasoningFormat == sigma.OpenAICompletionsReasoningObject {
		reasoning, ok := payload["reasoning"].(map[string]any)
		if !ok {
			reasoning = make(map[string]any)
			payload["reasoning"] = reasoning
		}
		reasoning["summary"] = summary
		return
	}
	if compat.reasoningFormat == sigma.OpenAICompletionsReasoningEffort {
		payload["reasoning_summary"] = summary
	}
}

func includeUsage(opts sigma.Options, provider sigma.ProviderID) bool {
	options := providerOptions(opts, provider)
	if value, ok := boolOption(options, providerOptionIncludeUsage); ok {
		return value
	}
	if value, ok := boolOption(options, providerOptionIncludeUsageGo); ok {
		return value
	}
	return true
}

func extraBody(opts sigma.Options, provider sigma.ProviderID) map[string]any {
	options := providerOptions(opts, provider)
	if value, ok := mapOption(options, providerOptionExtraBody); ok {
		return value
	}
	if value, ok := mapOption(options, providerOptionExtraBodyGo); ok {
		return value
	}
	return nil
}

func providerOptions(opts sigma.Options, provider sigma.ProviderID) map[string]any {
	if len(opts.ProviderOptions) == 0 {
		return nil
	}
	if values := opts.ProviderOptions[provider]; len(values) > 0 {
		return values
	}
	return opts.ProviderOptions[sigma.ProviderOpenAI]
}

func boolOption(options map[string]any, key string) (bool, bool) {
	value, ok := options[key]
	if !ok {
		return false, false
	}
	boolean, ok := value.(bool)
	return boolean, ok
}

func stringOption(options map[string]any, key string) (string, bool) {
	value, ok := options[key]
	if !ok {
		return "", false
	}
	text, ok := value.(string)
	return text, ok && text != ""
}

func mapOption(options map[string]any, key string) (map[string]any, bool) {
	value, ok := options[key]
	if !ok {
		return nil, false
	}
	values, ok := value.(map[string]any)
	return values, ok
}

func addCacheControl(message map[string]any, retention sigma.CacheRetention, compat completionsCompat) {
	if !retention.CacheEnabled() {
		return
	}
	format := compat.cacheControlFormat
	if format == sigma.OpenAICompletionsCacheControlUnsupported {
		return
	}
	if format == sigma.OpenAICompletionsCacheControlAnthropic {
		return
	}
	if !compat.supportsMessageCacheControl {
		return
	}
	cacheType := "ephemeral"
	if retention.CacheLongLived() {
		cacheType = "persistent"
	}
	cacheControl := map[string]any{providerToolOptionTypeKey: cacheType}
	if format == sigma.OpenAICompletionsCacheControlContentPart {
		addContentPartCacheControl(message, cacheControl)
		return
	}
	message["cache_control"] = cacheControl
}

func anthropicCacheControl(retention sigma.CacheRetention, format sigma.OpenAICompletionsCacheControlFormat) map[string]any {
	if !retention.CacheEnabled() || format != sigma.OpenAICompletionsCacheControlAnthropic {
		return nil
	}
	cacheControl := map[string]any{providerToolOptionTypeKey: "ephemeral"}
	if retention.CacheLongLived() {
		cacheControl["ttl"] = "1h"
	}
	return cacheControl
}

func addAnthropicCacheControl(payload map[string]any, cacheControl map[string]any) {
	messages, _ := payload["messages"].([]map[string]any)
	for _, message := range messages {
		role, _ := message["role"].(string)
		if role != "system" && role != "developer" {
			continue
		}
		if addContentPartCacheControl(message, cacheControl) {
			break
		}
	}
	if tools, _ := payload["tools"].([]map[string]any); len(tools) > 0 {
		tools[len(tools)-1]["cache_control"] = cacheControl
	}
	for index := len(messages) - 1; index >= 0; index-- {
		role, _ := messages[index]["role"].(string)
		if role != "user" && role != "assistant" && role != "tool" {
			continue
		}
		if addContentPartCacheControl(messages[index], cacheControl) {
			return
		}
	}
}

func addContentPartCacheControl(message map[string]any, cacheControl map[string]any) bool {
	switch content := message["content"].(type) {
	case string:
		if content == "" {
			return false
		}
		message["content"] = []map[string]any{{
			providerToolOptionTypeKey: providerOptionText,
			providerOptionText:        content,
			"cache_control":           cacheControl,
		}}
		return true
	case []map[string]any:
		if len(content) == 0 {
			return false
		}
		for index := len(content) - 1; index >= 0; index-- {
			if content[index][providerToolOptionTypeKey] != providerOptionText {
				continue
			}
			content[index]["cache_control"] = cacheControl
			return true
		}
	}
	return false
}

func recordToolNames(names map[string]string, blocks []sigma.ContentBlock) {
	for _, block := range blocks {
		if block.Type == sigma.ContentBlockToolCall && block.ToolCallID != "" && block.ToolName != "" {
			names[block.ToolCallID] = block.ToolName
		}
	}
}

func repairMessages(messages []map[string]any, compat completionsCompat) []map[string]any {
	if !compat.requiresAssistantAfterToolResult {
		return messages
	}
	repaired := make([]map[string]any, 0, len(messages)+1)
	for _, message := range messages {
		if role, _ := message["role"].(string); role == "user" || role == "developer" {
			if len(repaired) > 0 && repaired[len(repaired)-1]["role"] == "tool" {
				repaired = append(repaired, map[string]any{
					"role":    "assistant",
					"content": "I have processed the tool results.",
				})
			}
		}
		repaired = append(repaired, message)
	}
	return repaired
}

func addRouting(payload map[string]any, opts sigma.Options, provider sigma.ProviderID, compat completionsCompat) {
	// The provider field is OpenRouter's; other routes reject or misread it.
	if compat.openRouterRouting != nil {
		if routing := mergedRoutingMap(routingMap(compat.openRouterRouting), requestOpenRouterRouting(opts, provider)); len(routing) > 0 {
			payload["provider"] = routing
		}
	}
	if routing := routingMap(compat.vercelAIGatewayRouting); len(routing) > 0 {
		payload["providerOptions"] = map[string]any{"gateway": routing}
	}
}

func mergedRoutingMap(base map[string]any, override map[string]any) map[string]any {
	if len(base) == 0 {
		return override
	}
	merged := copyAnyMap(base)
	for key, value := range override {
		merged[key] = value
	}
	return merged
}

func requestOpenRouterRouting(opts sigma.Options, provider sigma.ProviderID) map[string]any {
	routing := make(map[string]any)
	mergeProviderRouting(routing, providerOptions(opts, provider))
	if provider != sigma.ProviderOpenRouter {
		mergeProviderRouting(routing, providerOptions(opts, sigma.ProviderOpenRouter))
	}
	if len(routing) == 0 {
		return nil
	}
	return routing
}

func mergeProviderRouting(out map[string]any, options map[string]any) {
	if value, ok := mapOption(options, "routing"); ok {
		for key, item := range value {
			out[key] = item
		}
	}
	if value, ok := mapOption(options, "provider"); ok {
		for key, item := range value {
			out[key] = item
		}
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
