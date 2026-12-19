// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package anthropic

import (
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/base64data"
	"github.com/wintermi/sigma/internal/jsonutil"
	"github.com/wintermi/sigma/internal/providertext"
	"github.com/wintermi/sigma/internal/toolschema"
	"github.com/wintermi/sigma/internal/transform"
)

const (
	providerOptionBaseURL           = "base_url"
	providerOptionBaseURLCamel      = "baseURL"
	providerOptionEndpoint          = "endpoint"
	providerOptionVersion           = "anthropic_version"
	providerOptionVersionGo         = "anthropicVersion"
	providerOptionBeta              = "anthropic_beta"
	providerOptionBetaGo            = "anthropicBeta"
	providerOptionExtraBody         = "extra_body"
	providerOptionExtraBodyGo       = "extraBody"
	providerOptionOutputFormat      = "output_format"
	providerOptionSessionHeader     = "session_id_header"
	providerOptionSessionHeaderGo   = "sessionIDHeader"
	providerOptionToolChoice        = "tool_choice"
	providerOptionToolChoiceGo      = "toolChoice"
	providerOptionThinkingDisplay   = "thinking_display"
	providerOptionThinkingDisplayGo = "thinkingDisplay"
	defaultThinkingDisplay          = "summarized"
)

func messagesPayload(model sigma.Model, req sigma.Request, opts sigma.Options, compat messagesCompat) (map[string]any, error) {
	if opts.ReasoningLevel == sigma.ThinkingLevelOff {
		// Some models, such as Kimi K3, cannot disable thinking.
		if !model.SupportsThinkingLevel(sigma.ThinkingLevelOff) {
			return nil, &sigma.Error{
				Code:     sigma.ErrorInvalidOptions,
				Message:  fmt.Sprintf("thinking level %q is not supported by model metadata", opts.ReasoningLevel),
				Provider: model.Provider,
				Model:    model.ID,
				Err:      sigma.ErrInvalidOptions,
			}
		}
		// Off disables thinking, and effort cannot change between messages
		// while thinking is disabled, so no effort markers are sent.
		compat.supportsMidConversationEffort = false
	}
	transformed, err := transform.Transform(transform.Input{
		TargetModel: model,
		Request:     req,
		Compatibility: transform.Compatibility{
			ConvertDeveloperRole:    true,
			DropUnansweredToolCalls: true,
			NormalizeToolCallID:     transform.SafeToolCallIDNormalizer(64),
		},
	})
	if err != nil {
		return nil, err
	}

	normalizeToolName := func(name string) string { return name }
	if compat.claudeCodeToolNames {
		normalizeToolName = toClaudeCodeToolName
	}
	transformed.Messages = transform.GroupToolResults(transformed.Messages)
	deferredTools := transform.PlanDeferredTools(transformed, compat.supportsToolReferences, normalizeToolName)
	clientToolNames := make(map[string]struct{})
	for _, tool := range transformed.Tools {
		if name := normalizeToolName(tool.Name); tool.ProviderDefinedType == "" && name != "" {
			if _, exists := clientToolNames[name]; exists && compat.claudeCodeToolNames {
				return nil, invalidRequestErrorf("duplicate OAuth tool name %q", name)
			}
			clientToolNames[name] = struct{}{}
		}
	}
	if len(clientToolNames) > 0 && len(clientToolNames) == len(deferredTools.Deferred) {
		deferredTools.Immediate = append([]sigma.Tool(nil), transformed.Tools...)
		deferredTools.Deferred = nil
	}

	activeEffort := midConversationEffort(model, opts, compat)
	messages, err := anthropicMessages(model, transformed, opts.CacheRetention, compat, deferredTools.Deferred, normalizeToolName, activeEffort)
	if err != nil {
		return nil, err
	}

	maxTokens := model.MaxOutputTokens
	if maxTokens <= 0 {
		maxTokens = 1024
	}
	if opts.MaxTokens != nil {
		maxTokens = *opts.MaxTokens
	}
	payload := map[string]any{
		"model":      string(model.ID),
		"messages":   messages,
		"max_tokens": maxTokens,
		"stream":     true,
	}
	if compat.claudeCodeIdentity {
		payload["system"] = claudeCodeSystem(transformed.SystemPrompt, opts.CacheRetention, compat)
	} else if transformed.SystemPrompt != "" {
		payload["system"] = anthropicSystem(transformed.SystemPrompt, opts.CacheRetention, compat)
	}
	thinkingEnabled := addThinking(payload, model, opts, compat, maxTokens)
	if opts.Temperature != nil && !thinkingEnabled && compat.supportsTemperature {
		payload["temperature"] = *opts.Temperature
	}
	if userID, ok := stringOption(opts.Metadata, "user_id"); ok {
		payload["metadata"] = map[string]any{"user_id": userID}
	}
	if len(transformed.Tools) > 0 {
		tools, err := anthropicTools(transformed.Tools, opts.CacheRetention, compat, deferredTools.Deferred, normalizeToolName)
		if err != nil {
			return nil, err
		}
		payload["tools"] = tools
	}
	normalizeChoiceName := func(name string) string {
		normalized := normalizeToolName(name)
		if _, client := clientToolNames[normalized]; !client || normalized == name {
			return name
		}
		for _, tool := range transformed.Tools {
			if tool.ProviderDefinedType != "" && tool.Name == name {
				return name
			}
		}
		return normalized
	}
	if err := addProviderOptions(payload, model.Provider, opts, len(transformed.Tools) > 0, normalizeChoiceName); err != nil {
		return nil, err
	}
	if opts.AnthropicOptions != nil && opts.AnthropicOptions.EnableRefusalFallbacks {
		fallbacks := make([]map[string]any, 0, len(model.AnthropicMessagesCompat.AllowedFallbackModels))
		for _, fallback := range model.AnthropicMessagesCompat.AllowedFallbackModels {
			fallbacks = append(fallbacks, map[string]any{"model": string(fallback.Model)})
		}
		payload["fallbacks"] = fallbacks
	}
	return payload, nil
}

func anthropicSystem(prompt string, retention sigma.CacheRetention, compat messagesCompat) any {
	prompt = providertext.Clean(prompt)
	if cacheControl(retention, compat) == nil {
		return prompt
	}
	block := map[string]any{
		"type": "text", //nolint:goconst
		"text": prompt,
	}
	addCacheControl(block, retention, compat)
	return []map[string]any{block}
}

// claudeCodeSystem builds the system blocks for Anthropic OAuth requests,
// which must start with the Claude Code identity block ahead of any caller
// system prompt.
func claudeCodeSystem(prompt string, retention sigma.CacheRetention, compat messagesCompat) []map[string]any {
	identity := map[string]any{
		"type": "text",
		"text": claudeCodeIdentityPrompt,
	}
	addCacheControl(identity, retention, compat)
	blocks := []map[string]any{identity}
	if prompt != "" {
		callerPrompt := map[string]any{
			"type": "text",
			"text": providertext.Clean(prompt),
		}
		addCacheControl(callerPrompt, retention, compat)
		blocks = append(blocks, callerPrompt)
	}
	return blocks
}

func anthropicMessages(model sigma.Model, req sigma.Request, retention sigma.CacheRetention, compat messagesCompat, deferredTools map[string]sigma.Tool, normalizeToolName func(string) string, activeEffort string) ([]map[string]any, error) {
	messages := make([]map[string]any, 0, len(req.Messages))
	loadedToolNames := make(map[string]struct{})
	for index := 0; index < len(req.Messages); index++ {
		message := req.Messages[index]
		if message.Role == sigma.RoleTool {
			converted, next, err := anthropicToolResultsMessage(model, req.Messages, index, deferredTools, loadedToolNames, normalizeToolName)
			if err != nil {
				return nil, err
			}
			messages = append(messages, converted)
			index = next - 1
			continue
		}
		converted, err := anthropicMessage(model, message, compat)
		if err != nil {
			return nil, err
		}
		if converted == nil {
			continue
		}
		if effort, ok := replayedMidConversationEffort(model, message, compat); ok {
			messages = append(messages, anthropicEffortMessage(effort))
		}
		messages = append(messages, converted)
	}
	if len(messages) == 0 {
		return nil, invalidRequestErrorf("request has no serializable messages")
	}
	addCacheControlToLastUserMessage(messages, retention, compat)
	if activeEffort != "" {
		messages = append(messages, anthropicEffortMessage(activeEffort))
	}
	return messages, nil
}

func midConversationEffort(model sigma.Model, opts sigma.Options, compat messagesCompat) string {
	if !compat.supportsMidConversationEffort {
		return ""
	}
	return adaptiveEffort(model, opts)
}

func replayedMidConversationEffort(model sigma.Model, message sigma.Message, compat messagesCompat) (string, bool) {
	if !compat.supportsMidConversationEffort ||
		message.Role != sigma.RoleAssistant ||
		message.Provider != model.Provider ||
		message.API != model.API ||
		message.Model != model.ID ||
		!validAnthropicEffort(message.ProviderThinkingLevel) {
		return "", false
	}
	return message.ProviderThinkingLevel, true
}

func validAnthropicEffort(effort string) bool {
	switch effort {
	case "low", "medium", "high", "xhigh", "max":
		return true
	default:
		return false
	}
}

func anthropicEffortMessage(effort string) map[string]any {
	return map[string]any{
		"role":    "system",
		"content": []map[string]any{},
		"output_config": map[string]any{
			"effort": effort,
		},
	}
}

func anthropicMessage(model sigma.Model, message sigma.Message, compat messagesCompat) (map[string]any, error) {
	switch message.Role {
	case sigma.RoleUser, sigma.RoleDeveloper:
		content, err := anthropicInputContent(model, message.Content, false)
		if err != nil {
			return nil, err
		}
		if len(content) == 0 {
			return nil, nil
		}
		return map[string]any{"role": "user", "content": content}, nil
	case sigma.RoleAssistant:
		content, err := anthropicReplayContent(message, compat)
		if err != nil {
			return nil, err
		}
		if len(content) == 0 {
			return nil, nil
		}
		return map[string]any{"role": "assistant", "content": content}, nil
	case sigma.RoleTool:
		block, err := anthropicToolResultBlock(model, message)
		if err != nil {
			return nil, err
		}
		return map[string]any{"role": "user", "content": []map[string]any{block}}, nil
	default:
		return nil, fmt.Errorf("anthropic messages: unsupported message role %q", message.Role)
	}
}

func anthropicToolResultBlock(model sigma.Model, message sigma.Message) (map[string]any, error) {
	content, err := anthropicToolResultContent(model, message)
	if err != nil {
		return nil, err
	}
	// Anthropic rejects an error result without content, and the turn stays
	// in history, so every later request would fail too.
	if message.IsError && emptyToolResultContent(content) {
		content = emptyErrorToolResultText
	}
	block := map[string]any{
		"type":        "tool_result",
		"tool_use_id": message.ToolCallID,
		"content":     content,
	}
	if message.IsError {
		block["is_error"] = true
	}
	return block, nil
}

// emptyErrorToolResultText stands in for the content of an error tool result
// that has none.
const emptyErrorToolResultText = "<empty>"

func emptyToolResultContent(content any) bool {
	switch typed := content.(type) {
	case string:
		return strings.TrimSpace(typed) == ""
	case []map[string]any:
		return len(typed) == 0
	default:
		return false
	}
}

func anthropicInputContent(model sigma.Model, blocks []sigma.ContentBlock, toolResult bool) ([]map[string]any, error) {
	content := make([]map[string]any, 0, len(blocks))
	for _, block := range blocks {
		switch block.Type {
		case sigma.ContentBlockText:
			text := providertext.Clean(block.Text)
			if strings.TrimSpace(text) == "" {
				continue
			}
			content = append(content, map[string]any{
				"type": "text",
				"text": text,
			})
		case sigma.ContentBlockImage:
			image, err := anthropicImage(block)
			if err != nil {
				return nil, err
			}
			content = append(content, image)
		case sigma.ContentBlockDocument:
			if !model.SupportsDocuments() {
				return nil, unsupportedDocumentInputError(model, "anthropic messages")
			}
			document, err := anthropicDocument(block)
			if err != nil {
				return nil, err
			}
			content = append(content, document)
		default:
			if toolResult {
				return nil, fmt.Errorf("anthropic messages: unsupported tool-result content block %q", block.Type)
			}
			return nil, fmt.Errorf("anthropic messages: unsupported user content block %q", block.Type)
		}
	}
	return content, nil
}

func anthropicToolResultContent(model sigma.Model, message sigma.Message) (any, error) {
	if len(message.Content) == 1 && message.Content[0].Type == sigma.ContentBlockText {
		return providertext.Clean(message.Content[0].Text), nil
	}
	return anthropicInputContent(model, message.Content, true)
}

func anthropicAssistantContent(blocks []sigma.ContentBlock, compat messagesCompat) ([]map[string]any, error) {
	content := make([]map[string]any, 0, len(blocks))
	for _, block := range blocks {
		switch block.Type {
		case sigma.ContentBlockText:
			text := providertext.Clean(block.Text)
			if strings.TrimSpace(text) == "" {
				continue
			}
			content = append(content, map[string]any{
				"type": "text",
				"text": text,
			})
		case sigma.ContentBlockThinking:
			if block.Redacted {
				data := block.ProviderSignature
				if data == "" {
					data = block.Signature
				}
				content = append(content, map[string]any{
					"type": "redacted_thinking",
					"data": data,
				})
				continue
			}
			signature := strings.TrimSpace(block.Signature)
			thinkingText := providertext.Clean(block.ThinkingText)
			if signature == "" && !compat.emptyThinkingSignature {
				if strings.TrimSpace(thinkingText) == "" {
					continue
				}
				content = append(content, map[string]any{
					"type": "text",
					"text": thinkingText,
				})
				continue
			}
			thinking := map[string]any{
				"type":     "thinking",
				"thinking": thinkingText,
			}
			if signature != "" || compat.emptyThinkingSignature {
				thinking["signature"] = signature
			}
			content = append(content, thinking)
		case sigma.ContentBlockToolCall:
			input, err := jsonValue(block.ToolArguments)
			if err != nil {
				return nil, fmt.Errorf("anthropic messages: tool %q input: %w", block.ToolName, err)
			}
			if input == nil {
				input = map[string]any{}
			}
			blockType := "tool_use"
			if providerMetadataString(block.ProviderMetadata, "type") == serverToolUseType {
				blockType = serverToolUseType
			}
			name := block.ToolName
			if compat.claudeCodeToolNames && blockType == "tool_use" {
				name = toClaudeCodeToolName(name)
			}
			content = append(content, map[string]any{
				"type":  blockType,
				"id":    block.ToolCallID,
				"name":  name,
				"input": input,
			})
		default:
			return nil, fmt.Errorf("anthropic messages: unsupported assistant content block %q", block.Type)
		}
	}
	return content, nil
}

func anthropicImage(block sigma.ContentBlock) (map[string]any, error) {
	switch block.ImageSource {
	case "base64":
		if block.Data == "" {
			return nil, fmt.Errorf("anthropic messages: image data is required")
		}
		if err := base64data.Validate(block.Data); err != nil {
			return nil, fmt.Errorf("anthropic messages: image data must be base64: %w", err)
		}
		mimeType := block.MIMEType
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		return map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": mimeType,
				"data":       block.Data,
			},
		}, nil
	case "url":
		if block.URL == "" {
			return nil, fmt.Errorf("anthropic messages: image URL is required")
		}
		return map[string]any{
			"type": "image",
			"source": map[string]any{
				"type": "url",
				"url":  block.URL,
			},
		}, nil
	default:
		return nil, fmt.Errorf("anthropic messages: unsupported image source %q", block.ImageSource)
	}
}

func anthropicDocument(block sigma.ContentBlock) (map[string]any, error) {
	document := map[string]any{
		"type":  "document",
		"title": block.Filename,
	}
	switch block.DocumentSource {
	case "base64":
		if block.Data == "" {
			return nil, fmt.Errorf("anthropic messages: document data is required")
		}
		if err := base64data.Validate(block.Data); err != nil {
			return nil, fmt.Errorf("anthropic messages: document data must be base64: %w", err)
		}
		mimeType := block.MIMEType
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		document["source"] = map[string]any{
			"type":       "base64",
			"media_type": mimeType,
			"data":       block.Data,
		}
	case "url":
		if block.URL == "" {
			return nil, fmt.Errorf("anthropic messages: document URL is required")
		}
		document["source"] = map[string]any{
			"type": "url",
			"url":  block.URL,
		}
	case "file_id":
		if block.FileID == "" {
			return nil, fmt.Errorf("anthropic messages: document file id is required")
		}
		document["source"] = map[string]any{
			"type":    "file",
			"file_id": block.FileID,
		}
	default:
		return nil, fmt.Errorf("anthropic messages: unsupported document source %q", block.DocumentSource)
	}
	return document, nil
}

func unsupportedDocumentInputError(model sigma.Model, provider string) error {
	return &sigma.Error{
		Code:     sigma.ErrorUnsupported,
		Message:  provider + ": document content is not supported by model metadata",
		Provider: model.Provider,
		Model:    model.ID,
	}
}

func anthropicTools(tools []sigma.Tool, retention sigma.CacheRetention, compat messagesCompat, deferredTools map[string]sigma.Tool, normalizeToolName func(string) string) ([]map[string]any, error) {
	converted := make([]map[string]any, 0, len(tools))
	for index, tool := range tools {
		if tool.ProviderDefinedType != "" {
			convertedTool := map[string]any{
				"type": tool.ProviderDefinedType,
				"name": tool.Name,
			}
			for key, value := range tool.ProviderDefinedOptions {
				convertedTool[key] = value
			}
			if compat.cacheControlOnTools && index == len(tools)-1 {
				addCacheControl(convertedTool, retention, compat)
			}
			converted = append(converted, convertedTool)
			continue
		}
		strict := compat.supportsStrictTools && toolschema.Enabled(tool.ProviderMetadata)
		inputSchema, err := anthropicToolInputSchema(tool, strict)
		if err != nil {
			return nil, err
		}
		name := tool.Name
		if compat.claudeCodeToolNames {
			name = toClaudeCodeToolName(name)
		}
		convertedTool := map[string]any{
			"name":         name,
			"description":  tool.Description,
			"input_schema": inputSchema,
		}
		if strict {
			convertedTool["strict"] = true
		}
		if compat.eagerToolInputStreaming {
			convertedTool["eager_input_streaming"] = true
		}
		if _, ok := deferredTools[normalizeToolName(tool.Name)]; ok {
			convertedTool["defer_loading"] = true
		}
		if compat.cacheControlOnTools && index == len(tools)-1 {
			addCacheControl(convertedTool, retention, compat)
		}
		converted = append(converted, convertedTool)
	}
	return converted, nil
}

// anthropicStrictUnsupportedKeyword reports keywords Claude's strict tool use
// rejects with a 400 for the whole request: numeric and size bounds, minItems
// other than 0 or 1, and string formats outside its supported set.
func anthropicStrictUnsupportedKeyword(key string, value any) bool {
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

func anthropicToolInputSchema(tool sigma.Tool, strict bool) (any, error) {
	if strict {
		inputSchema, err := toolschema.MakeStrictWith(tool.InputSchema, anthropicStrictUnsupportedKeyword)
		if err != nil {
			return nil, fmt.Errorf("anthropic messages: tool %q strict schema: %w", tool.Name, err)
		}
		return inputSchema, nil
	}
	inputSchema, err := jsonValue(tool.InputSchema)
	if err != nil {
		return nil, fmt.Errorf("anthropic messages: tool %q schema: %w", tool.Name, err)
	}
	return anthropicObjectSchema(inputSchema), nil
}

// anthropicObjectSchema rebuilds a tool input schema as a root object schema.
// Anthropic rejects root anyOf, oneOf, and allOf with a 400, so other root
// keywords are dropped; shared definitions stay so property $refs resolve, and
// a Draft 7 or 2020-12 dialect stays so nested keywords such as Draft 7 tuple
// items are read correctly.
func anthropicObjectSchema(schema any) map[string]any {
	root, _ := schema.(map[string]any)
	properties, ok := root["properties"]
	if !ok {
		properties = map[string]any{}
	}
	out := map[string]any{"type": "object", "properties": properties}
	for _, key := range []string{"required", "additionalProperties", "$defs", "definitions"} {
		if value, ok := root[key]; ok {
			out[key] = value
		}
	}
	if dialect, ok := root["$schema"].(string); ok && anthropicSupportedSchemaDialect(dialect) {
		out["$schema"] = dialect
	}
	return out
}

// anthropicSupportedSchemaDialect reports a $schema dialect Anthropic reads.
// Other dialects are dropped, as Anthropic-compatible gateways may reject a
// dialect they do not support.
func anthropicSupportedSchemaDialect(dialect string) bool {
	dialect = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(dialect, "https://"), "http://"), "#")
	return dialect == "json-schema.org/draft-07/schema" || dialect == "json-schema.org/draft/2020-12/schema"
}

// anthropicToolResultsMessage converts the run of tool results starting at
// start into one user message and returns the index after the run.
func anthropicToolResultsMessage(model sigma.Model, messages []sigma.Message, start int, deferredTools map[string]sigma.Tool, loadedToolNames map[string]struct{}, normalizeToolName func(string) string) (map[string]any, int, error) {
	blocks := make([]map[string]any, 0, 1)
	var displaced, errorImages []map[string]any
	index := start
	for ; index < len(messages) && messages[index].Role == sigma.RoleTool; index++ {
		message := messages[index]
		// Anthropic rejects error tool results containing anything but text,
		// so their images follow the turn's tool results.
		split, hasErrorImages := transform.SplitErrorToolResultImages(message)
		if hasErrorImages {
			message.Content = split.Content
		}
		block, output, err := anthropicToolResultWithReferences(model, message, deferredTools, loadedToolNames, normalizeToolName)
		if err != nil {
			return nil, index, err
		}
		blocks = append(blocks, block)
		displaced = append(displaced, output...)
		if hasErrorImages {
			images, err := anthropicInputContent(model, append([]sigma.ContentBlock{sigma.Text(split.Caption)}, split.Images...), false)
			if err != nil {
				return nil, index, err
			}
			errorImages = append(errorImages, images...)
		}
	}
	// Output displaced by tool references must follow every tool_result block.
	blocks = append(blocks, displaced...)
	blocks = append(blocks, errorImages...)
	return map[string]any{"role": "user", "content": blocks}, index, nil
}

// anthropicToolResultWithReferences converts a tool result that may load
// deferred tools. Anthropic rejects tool_reference blocks outside tool_result
// content or mixed with ordinary result content, so the references become the
// tool_result content and the original output is returned as sibling blocks.
func anthropicToolResultWithReferences(model sigma.Model, message sigma.Message, deferredTools map[string]sigma.Tool, loadedToolNames map[string]struct{}, normalizeToolName func(string) string) (map[string]any, []map[string]any, error) {
	block, err := anthropicToolResultBlock(model, message)
	if err != nil {
		return nil, nil, err
	}
	references := anthropicToolReferences(message, deferredTools, loadedToolNames, normalizeToolName)
	if len(references) == 0 {
		return block, nil, nil
	}
	var output []map[string]any
	switch content := block["content"].(type) {
	case string:
		if strings.TrimSpace(content) != "" {
			output = []map[string]any{{"type": "text", "text": content}}
		}
	case []map[string]any:
		output = content
	}
	block["content"] = references
	return block, output, nil
}

func anthropicToolReferences(message sigma.Message, deferredTools map[string]sigma.Tool, loadedToolNames map[string]struct{}, normalizeToolName func(string) string) []map[string]any {
	if len(deferredTools) == 0 {
		return nil
	}
	references := make([]map[string]any, 0, len(message.AddedToolNames))
	for _, name := range message.AddedToolNames {
		name = normalizeToolName(name)
		if _, ok := deferredTools[name]; !ok {
			continue
		}
		if _, loaded := loadedToolNames[name]; loaded {
			continue
		}
		loadedToolNames[name] = struct{}{}
		references = append(references, map[string]any{
			"type":      "tool_reference",
			"tool_name": name,
		})
	}
	return references
}

func addThinking(payload map[string]any, model sigma.Model, opts sigma.Options, compat messagesCompat, maxTokens int) bool {
	if !model.SupportsReasoning() {
		return false
	}
	display := thinkingDisplay(opts, model.Provider)
	if compat.supportsMidConversationEffort {
		payload["thinking"] = map[string]any{
			"type":    "adaptive",
			"display": display,
			"block_binding": map[string]any{
				"prefix_mismatch_behavior": "drop_block",
			},
		}
		// Effort markers set the level for every reply, and the top-level effort
		// is part of the cached prompt, so it stays fixed. It is "low" because
		// organizations can cap effort and reject any request above the cap.
		payload["output_config"] = map[string]any{"effort": "low"}
		return true
	}
	if thinkingFormat(model, compat) == sigma.AnthropicThinkingAdaptive && thinkingRequested(opts) {
		payload["thinking"] = map[string]any{
			"type":    "adaptive",
			"display": display,
		}
		payload["output_config"] = map[string]any{
			"effort": adaptiveEffort(model, opts),
		}
		return true
	}
	// The Messages API requires 1024 <= budget_tokens < max_tokens; clamp the
	// budget inside max_tokens and disable thinking when no valid budget fits.
	budget := min(thinkingBudget(model, opts), maxTokens-1024)
	if budget < 1024 {
		// A model that cannot turn thinking off keeps its default.
		if compat.supportsDisabledThinking && model.SupportsThinkingLevel(sigma.ThinkingLevelOff) {
			payload["thinking"] = map[string]any{"type": "disabled"}
		}
		return false
	}
	payload["thinking"] = map[string]any{
		"type":          "enabled",
		"budget_tokens": budget,
		"display":       display,
	}
	return true
}

func thinkingDisplay(opts sigma.Options, provider sigma.ProviderID) string {
	if opts.AnthropicOptions != nil && opts.AnthropicOptions.ThinkingDisplay != "" {
		return string(opts.AnthropicOptions.ThinkingDisplay)
	}
	options := providerOptions(opts, provider)
	if display, ok := stringOption(options, providerOptionThinkingDisplay); ok {
		return display
	}
	if display, ok := stringOption(options, providerOptionThinkingDisplayGo); ok {
		return display
	}
	return defaultThinkingDisplay
}

func thinkingFormat(model sigma.Model, compat messagesCompat) sigma.AnthropicThinkingFormat {
	if compat.thinkingFormat != "" {
		return compat.thinkingFormat
	}
	if compat.adaptiveThinking {
		return sigma.AnthropicThinkingAdaptive
	}
	if model.AnthropicMessagesCompat != nil && model.AnthropicMessagesCompat.ThinkingFormat != "" {
		return model.AnthropicMessagesCompat.ThinkingFormat
	}
	return sigma.AnthropicThinkingBudget
}

func thinkingRequested(opts sigma.Options) bool {
	if opts.AnthropicOptions != nil && opts.AnthropicOptions.ThinkingBudgetTokens != nil {
		return *opts.AnthropicOptions.ThinkingBudgetTokens > 0
	}
	if opts.ThinkingBudgetTokens != nil {
		return *opts.ThinkingBudgetTokens > 0
	}
	return opts.ReasoningLevel != "" && opts.ReasoningLevel != sigma.ThinkingLevelOff
}

func adaptiveEffort(model sigma.Model, opts sigma.Options) string {
	if opts.ReasoningLevel == sigma.ThinkingLevelXHigh {
		// Only native families accept xhigh; others use an explicit mapping or high.
		if value := model.ThinkingLevelMap[opts.ReasoningLevel]; value != "" {
			return value
		}
		if supportsNativeXHighEffort(model) {
			return "xhigh"
		}
		return "high"
	}
	// Levels without an effort of their own, such as minimal, use the mapping below.
	if opts.ReasoningLevel != "" && opts.ReasoningLevel != sigma.ThinkingLevelOff {
		if value, ok := model.ProviderThinkingLevel(opts.ReasoningLevel); ok && validAnthropicEffort(value) {
			return value
		}
	}
	switch opts.ReasoningLevel {
	case sigma.ThinkingLevelMinimal, sigma.ThinkingLevelLow:
		return "low"
	case sigma.ThinkingLevelMedium:
		return "medium"
	case sigma.ThinkingLevelXHigh:
		return "xhigh"
	default:
		return "high"
	}
}

// supportsNativeXHighEffort reports Claude families that accept xhigh effort:
// Opus 4.7 and later, Sonnet 5, Haiku 5, and Fable 5.
func supportsNativeXHighEffort(model sigma.Model) bool {
	for _, candidate := range []string{strings.ToLower(string(model.ID)), strings.ToLower(model.Name)} {
		for _, family := range []string{"opus-4-7", "opus-4-8", "opus-5", "sonnet-5", "haiku-5", "fable-5"} {
			if strings.Contains(candidate, family) {
				return true
			}
		}
	}
	return false
}

func thinkingBudget(model sigma.Model, opts sigma.Options) int {
	if opts.AnthropicOptions != nil && opts.AnthropicOptions.ThinkingBudgetTokens != nil {
		return *opts.AnthropicOptions.ThinkingBudgetTokens
	}
	if opts.ThinkingBudgetTokens != nil {
		return *opts.ThinkingBudgetTokens
	}
	if opts.ReasoningLevel == "" || opts.ReasoningLevel == sigma.ThinkingLevelOff {
		return 0
	}
	if value, ok := model.ProviderThinkingLevel(opts.ReasoningLevel); ok {
		if tokens, err := strconv.Atoi(value); err == nil {
			return tokens
		}
	}
	switch opts.ReasoningLevel {
	case sigma.ThinkingLevelMinimal:
		return 1024
	case sigma.ThinkingLevelLow:
		return 2048
	case sigma.ThinkingLevelMedium:
		return 8192
	case sigma.ThinkingLevelHigh, sigma.ThinkingLevelXHigh, sigma.ThinkingLevelMax:
		// Budget thinking has no level above high, so extended levels use its budget.
		return 16384
	default:
		return 0
	}
}

func addProviderOptions(payload map[string]any, provider sigma.ProviderID, opts sigma.Options, hasTools bool, normalizeToolName func(string) string) error {
	options := providerOptions(opts, provider)
	if opts.AnthropicOptions != nil && opts.AnthropicOptions.OutputFormat != nil {
		payload[providerOptionOutputFormat] = opts.AnthropicOptions.OutputFormat
	}
	if value := anthropicToolChoice(opts, normalizeToolName); value != nil {
		payload["tool_choice"] = value
	} else if value, ok := options[providerOptionToolChoice]; ok {
		payload["tool_choice"] = normalizeRawToolChoice(value, normalizeToolName)
	} else if value, ok := options[providerOptionToolChoiceGo]; ok {
		payload["tool_choice"] = normalizeRawToolChoice(value, normalizeToolName)
	} else if opts.ToolChoice != "" {
		payload["tool_choice"] = map[string]any{"type": string(opts.ToolChoice)}
	}
	if err := addDisableParallelToolUse(payload, provider, opts, hasTools); err != nil {
		return err
	}
	for key, value := range extraBody(opts, provider) {
		payload[key] = value
	}
	return nil
}

func anthropicToolChoice(opts sigma.Options, normalizeToolName func(string) string) map[string]any {
	if opts.AnthropicOptions == nil || opts.AnthropicOptions.ToolChoice == nil {
		return nil
	}
	choice := opts.AnthropicOptions.ToolChoice
	choiceType := choice.Type
	if choiceType == "" && choice.Name != "" {
		choiceType = sigma.AnthropicToolChoiceTool
	}
	if choiceType == "" {
		return nil
	}
	out := map[string]any{"type": string(choiceType)}
	if choiceType == sigma.AnthropicToolChoiceTool && choice.Name != "" {
		out["name"] = normalizeToolName(choice.Name)
	}
	return out
}

func normalizeRawToolChoice(value any, normalizeToolName func(string) string) any {
	choice, ok := value.(map[string]any)
	if !ok {
		return value
	}
	choiceType, _ := choice["type"].(string)
	name, _ := choice["name"].(string)
	if choiceType != string(sigma.AnthropicToolChoiceTool) || name == "" {
		return value
	}
	normalized := normalizeToolName(name)
	if normalized == name {
		return value
	}
	cloned := maps.Clone(choice)
	cloned["name"] = normalized
	return cloned
}

func addDisableParallelToolUse(payload map[string]any, provider sigma.ProviderID, opts sigma.Options, hasTools bool) error {
	if opts.AnthropicOptions == nil || opts.AnthropicOptions.DisableParallelToolUse == nil || !*opts.AnthropicOptions.DisableParallelToolUse {
		return nil
	}
	value, ok := payload["tool_choice"]
	if !ok {
		if hasTools {
			payload["tool_choice"] = map[string]any{
				"type":                      "auto",
				"disable_parallel_tool_use": true,
			}
		}
		return nil
	}
	choice, ok := value.(map[string]any)
	if !ok {
		return &sigma.Error{
			Code:     sigma.ErrorInvalidOptions,
			Message:  "anthropic disable parallel tool use requires a map-shaped tool choice",
			Provider: provider,
			Err:      sigma.ErrInvalidOptions,
		}
	}
	choice["disable_parallel_tool_use"] = true
	return nil
}

func addCacheControlToLast(content []map[string]any, retention sigma.CacheRetention, compat messagesCompat) {
	for i := len(content) - 1; i >= 0; i-- {
		if content[i]["type"] == "thinking" || content[i]["type"] == "redacted_thinking" {
			continue
		}
		addCacheControl(content[i], retention, compat)
		return
	}
}

func addCacheControlToLastUserMessage(messages []map[string]any, retention sigma.CacheRetention, compat messagesCompat) {
	if len(messages) == 0 {
		return
	}
	last := messages[len(messages)-1]
	if last["role"] != "user" {
		return
	}
	content, ok := last["content"].([]map[string]any)
	if !ok {
		return
	}
	addCacheControlToLast(content, retention, compat)
}

func addCacheControl(block map[string]any, retention sigma.CacheRetention, compat messagesCompat) {
	cacheControl := cacheControl(retention, compat)
	if cacheControl == nil {
		return
	}
	block["cache_control"] = cacheControl
}

func cacheControl(retention sigma.CacheRetention, compat messagesCompat) map[string]any {
	if !retention.CacheEnabled() {
		return nil
	}
	control := map[string]any{"type": "ephemeral"}
	if retention.CacheLongLived() {
		if compat.longCacheRetention {
			control["ttl"] = "1h"
		}
	}
	return control
}

func providerOptions(opts sigma.Options, provider sigma.ProviderID) map[string]any {
	if len(opts.ProviderOptions) == 0 {
		return nil
	}
	if values := opts.ProviderOptions[provider]; len(values) > 0 {
		return values
	}
	return opts.ProviderOptions[sigma.ProviderAnthropic]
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

func providerMetadataString(metadata map[string]any, key string) string {
	value, _ := metadata[key].(string)
	return value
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
