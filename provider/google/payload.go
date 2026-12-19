// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package google

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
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
	providerOptionBaseURL                 = "base_url"
	providerOptionBaseURLCamel            = "baseURL"
	providerOptionEndpoint                = "endpoint"
	providerOptionExtraBody               = "extra_body"
	providerOptionExtraBodyGo             = "extraBody"
	providerOptionToolConfig              = "tool_config"
	providerOptionToolConfigGo            = "toolConfig"
	providerOptionFunctionCallingConfig   = "function_calling_config"
	providerOptionFunctionCallingConfigGo = "functionCallingConfig"
	providerOptionIncludeThoughts         = "include_thoughts"
	providerOptionIncludeThoughtsGo       = "includeThoughts"
	providerOptionSafetySettings          = "safety_settings"
	providerOptionSafetySettingsGo        = "safetySettings"
	providerOptionResponseMIMEType        = "response_mime_type"
	providerOptionResponseMIMETypeGo      = "responseMimeType"
	providerOptionResponseSchema          = "response_schema"
	providerOptionResponseSchemaGo        = "responseSchema"
	providerOptionCandidateCount          = "candidate_count"
	providerOptionCandidateCountGo        = "candidateCount"
	providerOptionTopP                    = "top_p"
	providerOptionTopPGo                  = "topP"
	providerOptionTopK                    = "top_k"
	providerOptionTopKGo                  = "topK"
	providerOptionToolSchemaFormat        = "tool_schema_format"
	providerOptionToolSchemaFormatGo      = "toolSchemaFormat"
)

func generativePayload(model sigma.Model, req sigma.Request, opts sigma.Options) (map[string]any, error) {
	transformed, err := transform.Transform(transform.Input{
		TargetModel: model,
		Request:     req,
		Compatibility: transform.Compatibility{
			ConvertDeveloperRole:    true,
			RequireToolResultName:   true,
			DropUnansweredToolCalls: true,
		},
		// Gemini imitates delimiter tags in its visible output.
		Policy: transform.Policy{PlainThinking: true},
	})
	if err != nil {
		return nil, err
	}

	transformed.Messages = transform.GroupToolResults(transformed.Messages)
	contents, err := googleContents(model, transformed)
	if err != nil {
		return nil, err
	}

	payload := map[string]any{
		"contents": contents,
	}
	if transformed.SystemPrompt != "" {
		payload["systemInstruction"] = map[string]any{
			"parts": []map[string]any{{"text": providertext.Clean(transformed.SystemPrompt)}},
		}
	}

	generationConfig, err := googleGenerationConfig(model, opts)
	if err != nil {
		return nil, err
	}
	if len(generationConfig) > 0 {
		payload["generationConfig"] = generationConfig
	}
	strictTools := false
	if len(transformed.Tools) > 0 {
		tools, strict, err := googleTools(model, transformed.Tools, opts)
		if err != nil {
			return nil, err
		}
		payload["tools"] = tools
		strictTools = strict
	}
	if err := addGoogleProviderOptions(payload, model.Provider, opts, len(transformed.Tools) > 0, strictTools); err != nil {
		var sigmaErr *sigma.Error
		if errors.As(err, &sigmaErr) {
			sigmaErr.Provider, sigmaErr.Model = model.Provider, model.ID
		}
		return nil, err
	}
	return payload, nil
}

func googleContents(model sigma.Model, req sigma.Request) ([]map[string]any, error) {
	contents := make([]map[string]any, 0, len(req.Messages))
	ids := newGoogleToolCallIDNormalizer(model)
	// Tool-result image turns wait until the run of tool results ends: one
	// between function responses would split them from their function calls.
	var sidecarParts []map[string]any
	flushSidecars := func() {
		if len(sidecarParts) > 0 {
			contents = append(contents, map[string]any{"role": "user", "parts": sidecarParts})
			sidecarParts = nil
		}
	}
	for i, message := range req.Messages {
		if message.Role != sigma.RoleTool {
			flushSidecars()
		}
		if !ids.emit && message.Role == sigma.RoleAssistant {
			orderParallelToolResults(message.Content, req.Messages[i+1:])
		}
		converted, err := googleContent(model, message, ids)
		if err != nil {
			return nil, err
		}
		if message.Role == sigma.RoleTool && len(converted) > 1 {
			for _, sidecar := range converted[1:] {
				parts, _ := sidecar["parts"].([]map[string]any)
				sidecarParts = append(sidecarParts, parts...)
			}
			converted = converted[:1]
		}
		if len(converted) > 0 && len(contents) > 0 && mergeFunctionResponseContent(contents[len(contents)-1], converted[0]) {
			converted = converted[1:]
		}
		contents = append(contents, converted...)
	}
	flushSidecars()
	return contents, nil
}

// Without IDs, parallel calls to the same function can only be matched by
// position. Reorder the grouped results on the transformed copy before encoding.
func orderParallelToolResults(calls []sigma.ContentBlock, following []sigma.Message) {
	end := 0
	for end < len(following) && following[end].Role == sigma.RoleTool {
		end++
	}
	if end < 2 {
		return
	}
	results := following[:end]
	positions := make(map[string]int, end)
	for i, block := range calls {
		if block.Type == sigma.ContentBlockToolCall && block.ToolCallID != "" {
			positions[block.ToolCallID] = i
		}
	}
	position := func(id string) int {
		if pos, ok := positions[id]; ok {
			return pos
		}
		return len(calls)
	}
	sort.SliceStable(results, func(i, j int) bool {
		return position(results[i].ToolCallID) < position(results[j].ToolCallID)
	})
}

func googleContent(model sigma.Model, message sigma.Message, ids *googleToolCallIDNormalizer) ([]map[string]any, error) {
	switch message.Role {
	case sigma.RoleUser, sigma.RoleDeveloper:
		parts, err := googleInputParts(message.Content)
		if err != nil {
			return nil, err
		}
		return []map[string]any{{"role": "user", "parts": parts}}, nil
	case sigma.RoleAssistant:
		parts, err := googleAssistantParts(model, message, ids)
		if err != nil {
			return nil, err
		}
		if len(parts) == 0 {
			return nil, nil
		}
		return []map[string]any{{"role": "model", "parts": parts}}, nil
	case sigma.RoleTool:
		return googleToolResultContents(model, message, ids)
	default:
		return nil, fmt.Errorf("google generative ai: unsupported message role %q", message.Role)
	}
}

func isFunctionResponseContent(content map[string]any) bool {
	if content["role"] != "user" {
		return false
	}
	parts, ok := content["parts"].([]map[string]any)
	if !ok || len(parts) == 0 {
		return false
	}
	for _, part := range parts {
		if _, ok := part["functionResponse"]; !ok {
			return false
		}
	}
	return true
}

func mergeFunctionResponseContent(target map[string]any, source map[string]any) bool {
	if !isFunctionResponseContent(target) || !isFunctionResponseContent(source) {
		return false
	}
	targetParts, ok := target["parts"].([]map[string]any)
	if !ok {
		return false
	}
	sourceParts, ok := source["parts"].([]map[string]any)
	if !ok {
		return false
	}
	target["parts"] = append(targetParts, sourceParts...)
	return true
}

func googleInputParts(blocks []sigma.ContentBlock) ([]map[string]any, error) {
	if len(blocks) == 0 {
		return []map[string]any{{"text": ""}}, nil
	}
	parts := make([]map[string]any, 0, len(blocks))
	for _, block := range blocks {
		switch block.Type {
		case sigma.ContentBlockText:
			parts = append(parts, map[string]any{"text": providertext.Clean(block.Text)})
		case sigma.ContentBlockImage:
			image, err := googleImage(block)
			if err != nil {
				return nil, err
			}
			parts = append(parts, image)
		default:
			return nil, fmt.Errorf("google generative ai: unsupported user content block %q", block.Type)
		}
	}
	return parts, nil
}

func googleAssistantParts(model sigma.Model, message sigma.Message, ids *googleToolCallIDNormalizer) ([]map[string]any, error) {
	parts := make([]map[string]any, 0, len(message.Content))
	for _, block := range message.Content {
		switch block.Type {
		case sigma.ContentBlockText:
			text := providertext.Clean(block.Text)
			signature := replayThoughtSignature(model, message, block.ProviderSignature)
			if strings.TrimSpace(text) == "" && signature == "" {
				continue
			}
			part := map[string]any{"text": text}
			addThoughtSignature(part, signature)
			parts = append(parts, part)
		case sigma.ContentBlockThinking:
			thinking := providertext.Clean(block.ThinkingText)
			signature := replayThoughtSignature(model, message, block.ProviderSignature)
			if strings.TrimSpace(thinking) == "" && signature == "" {
				continue
			}
			part := map[string]any{
				"text":    thinking,
				"thought": true,
			}
			addThoughtSignature(part, signature)
			parts = append(parts, part)
		case sigma.ContentBlockToolCall:
			args, err := jsonValue(block.ToolArguments)
			if err != nil {
				return nil, fmt.Errorf("google generative ai: tool %q args: %w", block.ToolName, err)
			}
			if args == nil {
				args = map[string]any{}
			}
			call := map[string]any{
				"name": block.ToolName,
				"args": args,
			}
			if id := ids.normalize(block.ToolCallID); id != "" {
				call["id"] = id
			}
			part := map[string]any{"functionCall": call}
			addThoughtSignature(part, replayThoughtSignature(model, message, block.ProviderSignature))
			parts = append(parts, part)
		default:
			return nil, fmt.Errorf("google generative ai: unsupported assistant content block %q", block.Type)
		}
	}
	return parts, nil
}

func googleToolResultContents(model sigma.Model, message sigma.Message, ids *googleToolCallIDNormalizer) ([]map[string]any, error) {
	text, images, err := googleToolResultContent(message.Content)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(text) == "" {
		text = ""
	}
	response := map[string]any{"output": text}
	if message.IsError {
		response = map[string]any{"error": text}
	}
	if text == "" && len(images) > 0 {
		if message.IsError {
			response["error"] = "(see attached image)"
		} else {
			response["output"] = "(see attached image)"
		}
	}
	functionResponse := map[string]any{
		"name":     message.ToolName,
		"response": response,
	}
	if id := ids.normalize(message.ToolCallID); id != "" {
		functionResponse["id"] = id
	}
	multimodal := len(images) > 0 && supportsGoogleMultimodalFunctionResponse(model.ID)
	if multimodal {
		functionResponse["parts"] = images
	}
	part := map[string]any{"functionResponse": functionResponse}
	contents := []map[string]any{{"role": "user", "parts": []map[string]any{part}}}
	if len(images) > 0 && !multimodal {
		sidecar := make([]map[string]any, 0, 1+len(images))
		sidecar = append(sidecar, map[string]any{"text": "Tool result image:"})
		sidecar = append(sidecar, images...)
		contents = append(contents, map[string]any{"role": "user", "parts": sidecar})
	}
	return contents, nil
}

func googleToolResultContent(blocks []sigma.ContentBlock) (string, []map[string]any, error) {
	var text string
	var builder strings.Builder
	var images []map[string]any
	for _, block := range blocks {
		switch block.Type {
		case sigma.ContentBlockText:
			cleaned := providertext.Clean(block.Text)
			if builder.Len() == 0 && text == "" {
				text = cleaned
				continue
			}
			if builder.Len() == 0 {
				builder.WriteString(text)
			}
			if builder.Len() > 0 {
				builder.WriteByte('\n')
			}
			builder.WriteString(cleaned)
		case sigma.ContentBlockImage:
			image, err := googleImage(block)
			if err != nil {
				return "", nil, err
			}
			images = append(images, image)
		default:
			return "", nil, fmt.Errorf("google generative ai: unsupported tool result content block %q", block.Type)
		}
	}
	if builder.Len() > 0 {
		return builder.String(), images, nil
	}
	return text, images, nil
}

func googleImage(block sigma.ContentBlock) (map[string]any, error) {
	switch block.ImageSource {
	case "base64":
		if block.Data == "" {
			return nil, fmt.Errorf("google generative ai: image data is required")
		}
		if err := base64data.Validate(block.Data); err != nil {
			return nil, fmt.Errorf("google generative ai: image data must be base64: %w", err)
		}
		mimeType := block.MIMEType
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		return map[string]any{
			"inlineData": map[string]any{
				"mimeType": mimeType,
				"data":     block.Data,
			},
		}, nil
	case "url":
		if block.URL == "" {
			return nil, fmt.Errorf("google generative ai: image URL is required")
		}
		fileData := map[string]any{
			"fileUri": block.URL,
		}
		part := map[string]any{
			"fileData": fileData,
		}
		if block.MIMEType != "" {
			fileData["mimeType"] = block.MIMEType
		}
		return part, nil
	default:
		return nil, fmt.Errorf("google generative ai: unsupported image source %q", block.ImageSource)
	}
}

// googleTools converts tools to Gemini declarations. It also reports whether
// any declaration uses a strict schema, which needs the VALIDATED mode.
func googleTools(model sigma.Model, tools []sigma.Tool, opts sigma.Options) ([]map[string]any, bool, error) {
	declarations := make([]map[string]any, 0, len(tools))
	providerTools := make([]map[string]any, 0, len(tools))
	useParameters, err := googleUseLegacyToolParameters(model.Provider, opts)
	if err != nil {
		return nil, false, err
	}
	// The OpenAPI parameters format cannot express the nullable types a
	// strict schema uses.
	supportsStrict := !useParameters && googleSupportsStrictTools(model)
	anyStrict := false
	for _, tool := range tools {
		if tool.ProviderDefinedType != "" {
			providerTools = append(providerTools, googleProviderTool(tool))
			continue
		}
		var parameters any
		if supportsStrict && toolschema.Enabled(tool.ProviderMetadata) {
			parameters, err = toolschema.MakeStrict(tool.InputSchema)
			if err != nil {
				return nil, false, fmt.Errorf("google generative ai: tool %q strict schema: %w", tool.Name, err)
			}
			anyStrict = true
		} else {
			parameters, err = jsonValue(tool.InputSchema)
			if err != nil {
				return nil, false, fmt.Errorf("google generative ai: tool %q schema: %w", tool.Name, err)
			}
		}
		if parameters == nil {
			parameters = map[string]any{"type": "object"}
		}
		declaration := map[string]any{
			"name":        tool.Name,
			"description": tool.Description,
		}
		if useParameters {
			declaration["parameters"] = sanitizeForOpenAPI(parameters)
		} else {
			declaration["parametersJsonSchema"] = rewriteConstAsEnum(parameters, false)
		}
		declarations = append(declarations, declaration)
	}
	converted := make([]map[string]any, 0, 1+len(providerTools))
	if len(declarations) > 0 {
		converted = append(converted, map[string]any{"functionDeclarations": declarations})
	}
	converted = append(converted, providerTools...)
	return converted, anyStrict, nil
}

// googleSupportsStrictTools reports whether model checks function calls
// against their declarations in the VALIDATED mode, as Gemini 3 and later do.
// A boolean supportsStrictTools (or supportsStrictMode) in the model's
// provider metadata overrides the version check, as for a Gemini model served
// under an ID without its version.
func googleSupportsStrictTools(model sigma.Model) bool {
	if value, ok := model.ProviderMetadata["supportsStrictTools"].(bool); ok {
		return value
	}
	if value, ok := model.ProviderMetadata["supportsStrictMode"].(bool); ok {
		return value
	}
	major, ok := geminiMajorVersion(model.ID)
	return ok && major >= 3
}

// usesGoogleThinkingLevel reports an explicit catalog/metadata thinking format
// override ("level" vs "budget") when declared on model.
func usesGoogleThinkingLevel(model sigma.Model) (bool, bool) {
	format, _ := model.ProviderMetadata["thinkingConfig"].(string)
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "level":
		return true, true
	case "budget":
		return false, true
	default:
		return false, false
	}
}

func googleUseLegacyToolParameters(provider sigma.ProviderID, opts sigma.Options) (bool, error) {
	options := providerOptions(opts, provider)
	value, _ := stringOption(options, providerOptionToolSchemaFormat)
	if value == "" {
		value, _ = stringOption(options, providerOptionToolSchemaFormatGo)
	}
	switch value {
	case "", "parameters_json_schema", "parametersJsonSchema":
		return false, nil
	case "parameters":
		return true, nil
	default:
		return false, &sigma.Error{
			Code:     sigma.ErrorInvalidOptions,
			Message:  fmt.Sprintf("google tool schema format %q is not supported", value),
			Provider: provider,
			Err:      sigma.ErrInvalidOptions,
		}
	}
}

func googleProviderTool(tool sigma.Tool) map[string]any {
	toolType := strings.TrimPrefix(tool.ProviderDefinedType, "google.")
	key := snakeToCamel(toolType)
	converted := make(map[string]any, len(tool.ProviderDefinedOptions))
	for optionKey, value := range tool.ProviderDefinedOptions {
		converted[optionKey] = value
	}
	return map[string]any{key: converted}
}

func snakeToCamel(value string) string {
	parts := strings.Split(value, "_")
	for index := 1; index < len(parts); index++ {
		if parts[index] == "" {
			continue
		}
		parts[index] = strings.ToUpper(parts[index][:1]) + parts[index][1:]
	}
	return strings.Join(parts, "")
}

func googleGenerationConfig(model sigma.Model, opts sigma.Options) (map[string]any, error) {
	config := make(map[string]any)
	if opts.Temperature != nil {
		config["temperature"] = *opts.Temperature
	}
	if opts.MaxTokens != nil {
		config["maxOutputTokens"] = *opts.MaxTokens
	}
	addGenerationConfigProviderOptions(config, model.Provider, opts)
	thinking, err := googleThinkingConfig(model, opts)
	if err != nil {
		return nil, err
	}
	if len(thinking) > 0 {
		config["thinkingConfig"] = thinking
	}
	return config, nil
}

func googleThinkingConfig(model sigma.Model, opts sigma.Options) (map[string]any, error) {
	thinking := make(map[string]any)
	options := providerOptions(opts, model.Provider)

	if include, ok := boolOption(options, providerOptionIncludeThoughts); ok {
		thinking["includeThoughts"] = include
	} else if include, ok := boolOption(options, providerOptionIncludeThoughtsGo); ok {
		thinking["includeThoughts"] = include
	}

	if opts.GoogleOptions != nil && opts.GoogleOptions.ThinkingBudgetTokens != nil {
		thinking["thinkingBudget"] = *opts.GoogleOptions.ThinkingBudgetTokens
		if _, ok := thinking["includeThoughts"]; !ok {
			thinking["includeThoughts"] = true
		}
		return thinking, nil
	}
	if googleThinkingDisabled(opts) {
		return googleDisabledThinkingConfig(model), nil
	}
	if opts.ThinkingBudgetTokens != nil {
		thinking["thinkingBudget"] = *opts.ThinkingBudgetTokens
		if _, ok := thinking["includeThoughts"]; !ok {
			thinking["includeThoughts"] = true
		}
		return thinking, nil
	}
	if opts.ReasoningLevel == "" || opts.ReasoningLevel == sigma.ThinkingLevelOff {
		return thinking, nil
	}
	value, ok := model.ProviderThinkingLevel(opts.ReasoningLevel)
	if !ok {
		return nil, &sigma.Error{
			Code:     sigma.ErrorInvalidOptions,
			Message:  fmt.Sprintf("thinking level %q is not supported by model metadata", opts.ReasoningLevel),
			Provider: model.Provider,
			Model:    model.ID,
			Err:      sigma.ErrInvalidOptions,
		}
	}
	if budget, ok := legacyGeminiThinkingBudget(model, opts.ReasoningLevel); ok {
		thinking["thinkingBudget"] = budget
	} else if tokens, err := strconv.Atoi(value); err == nil {
		thinking["thinkingBudget"] = tokens
	} else {
		level, ok := googleThinkingLevel(value)
		if !ok {
			return nil, &sigma.Error{
				Code:     sigma.ErrorInvalidOptions,
				Message:  fmt.Sprintf("google thinking level %q is not supported", value),
				Provider: model.Provider,
				Model:    model.ID,
				Err:      sigma.ErrInvalidOptions,
			}
		}
		thinking["thinkingLevel"] = level
	}
	if _, ok := thinking["includeThoughts"]; !ok {
		thinking["includeThoughts"] = true
	}
	return thinking, nil
}

// legacyGeminiThinkingBudget returns a thinking budget for a level on a
// model before Gemini 3 without its own level mapping. Those models take
// thinkingBudget and reject thinkingLevel; unknown ones get -1, dynamic.
func legacyGeminiThinkingBudget(model sigma.Model, level sigma.ThinkingLevel) (int, bool) {
	usesLevel, hasFormat := usesGoogleThinkingLevel(model)
	if hasFormat && usesLevel {
		return 0, false
	}
	if _, mapped := model.ThinkingLevelMap[level]; mapped {
		return 0, false
	}
	if !hasFormat {
		major, ok := geminiMajorVersion(model.ID)
		if !ok || major >= 3 {
			return 0, false
		}
	}
	id := strings.ToLower(string(model.ID))
	var budgets map[sigma.ThinkingLevel]int
	switch {
	case strings.Contains(id, "2.5-pro"):
		budgets = map[sigma.ThinkingLevel]int{sigma.ThinkingLevelMinimal: 128, sigma.ThinkingLevelLow: 2048, sigma.ThinkingLevelMedium: 8192, sigma.ThinkingLevelHigh: 32768}
	case strings.Contains(id, "2.5-flash-lite"):
		budgets = map[sigma.ThinkingLevel]int{sigma.ThinkingLevelMinimal: 512, sigma.ThinkingLevelLow: 2048, sigma.ThinkingLevelMedium: 8192, sigma.ThinkingLevelHigh: 24576}
	case strings.Contains(id, "2.5-flash"):
		budgets = map[sigma.ThinkingLevel]int{sigma.ThinkingLevelMinimal: 128, sigma.ThinkingLevelLow: 2048, sigma.ThinkingLevelMedium: 8192, sigma.ThinkingLevelHigh: 24576}
	}
	budgetLevel := level
	if budgetLevel == sigma.ThinkingLevelXHigh || budgetLevel == sigma.ThinkingLevelMax {
		// Token budgets top out at high, so extended levels clamp to high.
		budgetLevel = sigma.ThinkingLevelHigh
	}
	if budget, ok := budgets[budgetLevel]; ok {
		return budget, true
	}
	return -1, true
}

func googleThinkingDisabled(opts sigma.Options) bool {
	if opts.GoogleOptions != nil && opts.GoogleOptions.DisableThinking != nil {
		return *opts.GoogleOptions.DisableThinking
	}
	return opts.ReasoningLevel == sigma.ThinkingLevelOff
}

func googleDisabledThinkingConfig(model sigma.Model) map[string]any {
	usesLevel, hasFormat := usesGoogleThinkingLevel(model)
	if !model.SupportsThinkingLevel(sigma.ThinkingLevelOff) {
		// The model cannot turn thinking off, so request its lowest supported
		// level encoded in the model's declared or inferred thinkingConfig format.
		if cfg := googleLowestSupportedThinkingConfig(model, usesLevel, hasFormat); cfg != nil {
			return cfg
		}
	} else if offValue := model.ThinkingLevelMap[sigma.ThinkingLevelOff]; offValue != "" {
		if cfg := encodeGoogleThinkingValue(model, sigma.ThinkingLevelOff, offValue, usesLevel, hasFormat); cfg != nil {
			return cfg
		}
	}
	if hasFormat {
		if !usesLevel {
			return map[string]any{"thinkingBudget": 0}
		}
		if isGemini3ProModel(model.ID) {
			return map[string]any{"thinkingLevel": "LOW"}
		}
		return map[string]any{"thinkingLevel": "MINIMAL"}
	}
	switch {
	case isGemini3ProModel(model.ID):
		return map[string]any{"thinkingLevel": "LOW"}
	case isGemini3FlashModel(model.ID), isGemma4Model(model.ID):
		return map[string]any{"thinkingLevel": "MINIMAL"}
	default:
		return map[string]any{"thinkingBudget": 0}
	}
}

func googleLowestSupportedThinkingConfig(model sigma.Model, usesLevel bool, hasFormat bool) map[string]any {
	for _, level := range []sigma.ThinkingLevel{sigma.ThinkingLevelMinimal, sigma.ThinkingLevelLow, sigma.ThinkingLevelMedium, sigma.ThinkingLevelHigh} {
		value, ok := model.ProviderThinkingLevel(level)
		if !ok {
			continue
		}
		if cfg := encodeGoogleThinkingValue(model, level, value, usesLevel, hasFormat); cfg != nil {
			return cfg
		}
	}
	return nil
}

func encodeGoogleThinkingValue(model sigma.Model, level sigma.ThinkingLevel, value string, usesLevel bool, hasFormat bool) map[string]any {
	if hasFormat && !usesLevel {
		if tokens, err := strconv.Atoi(value); err == nil {
			return map[string]any{"thinkingBudget": tokens}
		}
		if budget, ok := legacyGeminiThinkingBudget(model, level); ok {
			return map[string]any{"thinkingBudget": budget}
		}
		return nil
	}
	if !hasFormat {
		if budget, ok := legacyGeminiThinkingBudget(model, level); ok {
			return map[string]any{"thinkingBudget": budget}
		}
	}
	if tokens, err := strconv.Atoi(value); err == nil {
		return map[string]any{"thinkingBudget": tokens}
	}
	if thinkingLevel, ok := googleThinkingLevel(value); ok {
		return map[string]any{"thinkingLevel": thinkingLevel}
	}
	return nil
}

func googleThinkingLevel(value string) (string, bool) {
	switch strings.ToUpper(strings.ReplaceAll(value, "-", "_")) {
	case "MINIMAL":
		return "MINIMAL", true
	case "LOW":
		return "LOW", true
	case "MEDIUM":
		return "MEDIUM", true
	case "HIGH":
		return "HIGH", true
	case "XHIGH":
		return "XHIGH", true
	default:
		return "", false
	}
}

func addGenerationConfigProviderOptions(config map[string]any, provider sigma.ProviderID, opts sigma.Options) {
	options := providerOptions(opts, provider)
	copyOption(config, options, providerOptionResponseMIMEType, "responseMimeType")
	copyOption(config, options, providerOptionResponseMIMETypeGo, "responseMimeType")
	copyOption(config, options, providerOptionResponseSchema, "responseSchema")
	copyOption(config, options, providerOptionResponseSchemaGo, "responseSchema")
	copyOption(config, options, providerOptionCandidateCount, "candidateCount")
	copyOption(config, options, providerOptionCandidateCountGo, "candidateCount")
	copyOption(config, options, providerOptionTopP, "topP")
	copyOption(config, options, providerOptionTopPGo, "topP")
	copyOption(config, options, providerOptionTopK, "topK")
	copyOption(config, options, providerOptionTopKGo, "topK")
}

func addGoogleProviderOptions(payload map[string]any, provider sigma.ProviderID, opts sigma.Options, hasTools, strictTools bool) error {
	options := providerOptions(opts, provider)
	value, ok, err := googleToolConfig(options, opts, hasTools, strictTools)
	if err != nil {
		return err
	}
	if ok {
		payload["toolConfig"] = value
	}
	if value, ok := options[providerOptionSafetySettings]; ok {
		payload["safetySettings"] = value
	} else if value, ok := options[providerOptionSafetySettingsGo]; ok {
		payload["safetySettings"] = value
	}
	for key, value := range extraBody(opts, provider) {
		payload[key] = value
	}
	return nil
}

func googleToolConfig(options map[string]any, opts sigma.Options, hasTools, strictTools bool) (any, bool, error) {
	if value, ok := options[providerOptionToolConfig]; ok {
		return value, true, nil
	}
	if value, ok := options[providerOptionToolConfigGo]; ok {
		return value, true, nil
	}
	if value, ok := options[providerOptionFunctionCallingConfig]; ok {
		return map[string]any{"functionCallingConfig": value}, true, nil
	}
	if value, ok := options[providerOptionFunctionCallingConfigGo]; ok {
		return map[string]any{"functionCallingConfig": value}, true, nil
	}
	if !hasTools {
		return nil, false, nil
	}
	choice := string(opts.ToolChoice)
	if opts.GoogleOptions != nil && opts.GoogleOptions.ToolChoice != "" {
		choice = opts.GoogleOptions.ToolChoice
	}
	// Gemini validates calls with constrained decoding in the VALIDATED mode,
	// which lets the model answer in text as AUTO does. NONE and ANY are
	// kept, as they forbid or require a call.
	if choice == "" {
		if strictTools {
			return map[string]any{"functionCallingConfig": map[string]any{"mode": "VALIDATED"}}, true, nil
		}
		return nil, false, nil
	}
	mode, err := googleToolChoiceMode(choice)
	if err != nil {
		return nil, false, err
	}
	if strictTools && mode == "AUTO" {
		mode = "VALIDATED"
	}
	return map[string]any{"functionCallingConfig": map[string]any{"mode": mode}}, true, nil
}

func googleToolChoiceMode(choice string) (string, error) {
	switch strings.ToLower(choice) {
	case "auto":
		return "AUTO", nil
	case "none":
		return "NONE", nil
	// required is the provider-neutral name for a forced call, which is
	// Gemini's ANY mode.
	case "any", "required":
		return "ANY", nil
	default:
		return "", &sigma.Error{
			Code:    sigma.ErrorInvalidOptions,
			Message: fmt.Sprintf("google tool choice %q is not supported", choice),
			Err:     sigma.ErrInvalidOptions,
		}
	}
}

func addThoughtSignature(part map[string]any, signature string) {
	if signature != "" {
		part["thoughtSignature"] = signature
	}
}

func replayThoughtSignature(model sigma.Model, message sigma.Message, signature string) string {
	if message.Provider != model.Provider || message.API != model.API || message.Model != model.ID {
		return ""
	}
	if !validThoughtSignature(signature) {
		return ""
	}
	return signature
}

// validThoughtSignature reports whether signature is padded base64. Google
// reads signatures as proto bytes, which accept the standard and URL-safe
// alphabets, and some Gemini-compatible hosts return URL-safe signatures.
func validThoughtSignature(signature string) bool {
	if signature == "" || len(signature)%4 != 0 {
		return false
	}
	return base64data.Validate(signature) == nil || base64data.ValidateURL(signature) == nil
}

func sanitizeForOpenAPI(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, nested := range v {
			if isJSONSchemaMetaDeclaration(key) {
				delete(v, key)
				continue
			}
			v[key] = sanitizeForOpenAPI(nested)
		}
		return v
	case []any:
		for index, nested := range v {
			v[index] = sanitizeForOpenAPI(nested)
		}
		return v
	default:
		return value
	}
}

// rewriteConstAsEnum rewrites string and number const values as single-value
// enums, which Gemini honors in parametersJsonSchema while ignoring const. It
// recurses only into subschema keywords and name maps such as properties, so
// literal data such as default and examples is left alone. isNameMap marks a
// map whose keys are names rather than schema keywords.
func rewriteConstAsEnum(value any, isNameMap bool) any {
	switch v := value.(type) {
	case []any:
		for index, nested := range v {
			v[index] = rewriteConstAsEnum(nested, false)
		}
		return v
	case map[string]any:
		for key, nested := range v {
			switch {
			case isNameMap || jsonSchemaSubschemaKeyword(key):
				v[key] = rewriteConstAsEnum(nested, false)
			case jsonSchemaNameMapKeyword(key):
				v[key] = rewriteConstAsEnum(nested, true)
			}
		}
		if isNameMap {
			return v
		}
		if constant, ok := v["const"]; ok {
			if _, hasEnum := v["enum"]; !hasEnum {
				switch constant.(type) {
				case string, json.Number, float64, int, int64:
					delete(v, "const")
					v["enum"] = []any{constant}
				}
			}
		}
		return v
	default:
		return value
	}
}

func jsonSchemaNameMapKeyword(key string) bool {
	switch key {
	case "properties", "patternProperties", "$defs", "definitions", "dependentSchemas", "dependencies":
		return true
	default:
		return false
	}
}

func jsonSchemaSubschemaKeyword(key string) bool {
	switch key {
	case "additionalProperties", "unevaluatedProperties", "propertyNames", "items", "prefixItems",
		"additionalItems", "unevaluatedItems", "contains", "allOf", "anyOf", "oneOf", "not",
		"if", "then", "else", "contentSchema":
		return true
	default:
		return false
	}
}

func isJSONSchemaMetaDeclaration(key string) bool {
	switch key {
	case "$schema", "$id", "$anchor", "$dynamicAnchor", "$vocabulary", "$comment", "$defs", "definitions":
		return true
	default:
		return false
	}
}

func supportsGoogleMultimodalFunctionResponse(modelID sigma.ModelID) bool {
	major, ok := geminiMajorVersion(modelID)
	if !ok {
		return true
	}
	return major >= 3
}

type googleToolCallIDNormalizer struct {
	emit     bool
	required bool
	ids      map[string]string
	used     map[string]string
}

func newGoogleToolCallIDNormalizer(model sigma.Model) *googleToolCallIDNormalizer {
	required := requiresGoogleToolCallID(model)
	return &googleToolCallIDNormalizer{
		emit:     model.API != sigma.APIGoogleVertex || required,
		required: required,
		ids:      make(map[string]string),
		used:     make(map[string]string),
	}
}

func (n *googleToolCallIDNormalizer) normalize(id string) string {
	if !n.emit {
		return ""
	}
	if id == "" {
		return ""
	}
	if !n.required {
		return id
	}
	if normalized := n.ids[id]; normalized != "" {
		return normalized
	}
	base := googleSafeToolCallID(id)
	for attempt := 0; ; attempt++ {
		candidate := base
		if attempt > 0 {
			suffix := "_" + strconv.Itoa(attempt)
			candidate = strings.TrimRight(base[:min(len(base), max(1, 64-len(suffix)))], "_") + suffix
		}
		if owner := n.used[candidate]; owner == "" || owner == id {
			n.ids[id] = candidate
			n.used[candidate] = id
			return candidate
		}
	}
}

func googleSafeToolCallID(id string) string {
	var out strings.Builder
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '_',
			r == '-':
			out.WriteRune(r)
		default:
			out.WriteByte('_')
		}
		if out.Len() == 64 {
			break
		}
	}
	if out.Len() == 0 {
		return "_"
	}
	return out.String()
}

func requiresGoogleToolCallID(model sigma.Model) bool {
	if value, ok := model.ProviderMetadata["requiresToolCallId"].(bool); ok {
		return value
	}
	id := strings.ToLower(string(model.ID))
	if strings.HasPrefix(id, "claude-") || strings.HasPrefix(id, "gpt-oss-") {
		return true
	}
	major, ok := geminiMajorVersion(model.ID)
	return ok && major >= 3
}

// geminiVersionPattern finds the Gemini major version anywhere in an ID, as
// some hosts prefix it, such as "vendor-gemini-4-argon".
var geminiVersionPattern = regexp.MustCompile(`gemini(?:-live)?-(\d+)`)

func geminiMajorVersion(modelID sigma.ModelID) (int, bool) {
	match := geminiVersionPattern.FindStringSubmatch(strings.ToLower(string(modelID)))
	if match == nil {
		return 0, false
	}
	major, err := strconv.Atoi(match[1])
	if err != nil {
		return 0, false
	}
	return major, true
}

// gemini3ProPattern and gemini3FlashPattern match Gemini 3 IDs with or
// without a minor version, anywhere in the ID, as geminiVersionPattern does.
var (
	gemini3ProPattern   = regexp.MustCompile(`gemini-3(?:\.\d+)?-pro`)
	gemini3FlashPattern = regexp.MustCompile(`gemini-3(?:\.\d+)?-flash`)
)

func isGemini3ProModel(modelID sigma.ModelID) bool {
	return gemini3ProPattern.MatchString(strings.ToLower(string(modelID)))
}

func isGemini3FlashModel(modelID sigma.ModelID) bool {
	return gemini3FlashPattern.MatchString(strings.ToLower(string(modelID)))
}

func isGemma4Model(modelID sigma.ModelID) bool {
	id := strings.ToLower(string(modelID))
	return strings.Contains(id, "gemma-4") || strings.Contains(id, "gemma4")
}

func providerOptions(opts sigma.Options, provider sigma.ProviderID) map[string]any {
	if len(opts.ProviderOptions) == 0 {
		return nil
	}
	if values := opts.ProviderOptions[provider]; len(values) > 0 {
		return values
	}
	return opts.ProviderOptions[sigma.ProviderGoogle]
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
		// The fast copy path below only recognizes the unnamed map type.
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

func copyOption(target map[string]any, source map[string]any, sourceKey string, targetKey string) {
	if value, ok := source[sourceKey]; ok {
		target[targetKey] = value
	}
}

func validateSingleCandidate(model sigma.Model, payload map[string]any) error {
	config, supplied := payload["generationConfig"]
	if !supplied {
		return nil
	}
	if fields, ok := config.(map[string]any); ok && fields != nil {
		count, hasCount := fields["candidateCount"]
		if !hasCount {
			return nil
		}
		if valid, handled := fastSingleCandidate(count); handled {
			if valid {
				return nil
			}
			return &sigma.Error{Code: sigma.ErrorInvalidOptions, Provider: model.Provider, Model: model.ID, Message: "google generationConfig requires candidateCount to be one"}
		}
	}
	data, err := json.Marshal(config)
	var fields map[string]any
	if err == nil {
		err = jsonutil.Decode(data, &fields)
	}
	if err == nil {
		count, supplied := fields["candidateCount"]
		if !supplied || jsonutil.IsOne(count) {
			return nil
		}
	}
	return &sigma.Error{Code: sigma.ErrorInvalidOptions, Provider: model.Provider, Model: model.ID, Message: "google generationConfig requires candidateCount to be one"}
}

func fastSingleCandidate(count any) (valid bool, handled bool) {
	switch typed := count.(type) {
	case int:
		return typed == 1, true
	case int64:
		return typed == 1, true
	case int32:
		return typed == 1, true
	case uint:
		return typed == 1, true
	case uint64:
		return typed == 1, true
	case float64:
		return typed == 1, true
	case json.Number:
		return jsonutil.IsOne(typed), true
	case nil, bool, string, map[string]any, []any:
		return false, true
	default:
		return false, false
	}
}
