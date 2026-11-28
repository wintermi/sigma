// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/toolschema"
	"github.com/wintermi/sigma/internal/transform"
)

const (
	responsesMinOutputTokens           = 16
	providerOptionStore                = "store"
	providerOptionPreviousID           = "previous_response_id"
	providerOptionPreviousIDGo         = "previousResponseID"
	providerOptionInclude              = "include"
	providerOptionText                 = "text"
	providerOptionToolChoice           = "tool_choice"
	providerOptionToolChoiceGo         = "toolChoice"
	providerOptionTruncation           = "truncation"
	providerOptionPromptCacheKey       = "prompt_cache_key"
	providerOptionPromptCacheRetention = "prompt_cache_retention"
	providerOptionPromptCacheOptions   = "prompt_cache_options"
)

type responsesDeferredToolsMode int

const (
	responsesDeferredToolsNone responsesDeferredToolsMode = iota
	responsesDeferredToolsSearch
	responsesDeferredToolsAdditional
)

func responsesPayload(model sigma.Model, req sigma.Request, opts sigma.Options) (map[string]any, error) {
	if err := validateReasoningLevel(model, opts, completionsCompat{}); err != nil {
		return nil, err
	}
	cleaned := transform.DropUnansweredToolCalls(transform.ReplaceUnsupportedImages(model, transform.PrepareReplay(model, filterFailedResponsesTurns(req))))
	deferredToolsMode := responsesDeferredToolsModeForModel(model)
	deferredTools := transform.PlanDeferredTools(cleaned, deferredToolsMode != responsesDeferredToolsNone, nil)
	grammarToolInputProperties, err := responsesGrammarToolInputProperties(model, cleaned, opts)
	if err != nil {
		return nil, err
	}
	input, err := responsesInput(model, cleaned, deferredToolsMode, deferredTools.Deferred, grammarToolInputProperties, responsesStoresItems(model, opts))
	if err != nil {
		return nil, err
	}
	// The requested effort follows the conversation, and each earlier turn of
	// this model is preceded by the effort it ran with, so the input grows as
	// a stable prefix and a change of thinking level keeps the prompt cache.
	// On the Codex backend, medium with a later higher update can reason less
	// than the same effort sent as reasoning.effort, so the conversation's
	// first effort is the request effort instead of the fixed medium. Only a
	// request that carries an effort has one to pin.
	var baselineEffort string
	if effort := responsesConfigurationUpdateEffort(model, opts); effort != "" {
		input = append(input, configurationUpdateItem(effort))
		if model.API == sigma.APIOpenAICodexResponses {
			input, baselineEffort = pinInitialConfigurationEffort(input)
		}
	}

	payload := openAIPayloadWithModelSamplingDefaults(model)
	payload["model"] = string(model.ID)
	payload["input"] = input
	payload["store"] = false
	payload["stream"] = true
	if cleaned.SystemPrompt != "" {
		payload["instructions"] = providerText(cleaned.SystemPrompt)
	}
	if opts.Temperature != nil {
		payload["temperature"] = *opts.Temperature
	}
	if opts.MaxTokens != nil && responsesSupportsMaxOutputTokens(model) {
		payload["max_output_tokens"] = max(*opts.MaxTokens, responsesMinOutputTokens)
	}
	if len(opts.Metadata) > 0 {
		payload["metadata"] = copyAnyMap(opts.Metadata)
	}
	addResponsesOpenAIPromptCache(payload, model, opts)
	if opts.OpenAIOptions != nil && opts.OpenAIOptions.ServiceTier != "" {
		payload["service_tier"] = opts.OpenAIOptions.ServiceTier
	}
	if opts.ToolChoice != "" {
		payload["tool_choice"] = string(opts.ToolChoice)
	}
	if err := addResponsesOpenAIOptions(payload, model, opts); err != nil {
		return nil, err
	}
	addResponsesReasoning(payload, model, opts)
	if reasoning, ok := payload["reasoning"].(map[string]any); ok && baselineEffort != "" {
		reasoning["effort"] = baselineEffort
	}
	addResponsesReasoningInclude(payload, model, opts)
	if len(deferredTools.Immediate) > 0 {
		tools, err := responsesTools(deferredTools.Immediate, false, grammarToolInputProperties)
		if err != nil {
			return nil, err
		}
		payload["tools"] = tools
	}
	addResponsesPreviousResponseID(payload, model.Provider, opts)
	addResponsesProviderOptions(payload, model.Provider, opts)
	return payload, nil
}

func filterFailedResponsesTurns(req sigma.Request) sigma.Request {
	failedToolCallIDs := make(map[string]struct{})
	for _, message := range req.Messages {
		if message.Role != sigma.RoleAssistant ||
			(message.StopReason != sigma.StopReasonError && message.StopReason != sigma.StopReasonAborted) {
			continue
		}
		for _, block := range message.Content {
			if block.Type == sigma.ContentBlockToolCall && block.ToolCallID != "" {
				failedToolCallIDs[block.ToolCallID] = struct{}{}
			}
		}
	}

	filtered := make([]sigma.Message, 0, len(req.Messages))
	for _, message := range req.Messages {
		if message.Role == sigma.RoleAssistant &&
			(message.StopReason == sigma.StopReasonError || message.StopReason == sigma.StopReasonAborted) {
			continue
		}
		if message.Role == sigma.RoleTool {
			if _, failed := failedToolCallIDs[message.ToolCallID]; failed {
				continue
			}
		}
		filtered = append(filtered, message)
	}
	req.Messages = filtered
	return req
}

func responsesGrammarToolsEnabled(model sigma.Model, opts sigma.Options) bool {
	if opts.OpenAIOptions != nil && opts.OpenAIOptions.EnableGrammarTools != nil {
		return *opts.OpenAIOptions.EnableGrammarTools
	}
	return model.OpenAIResponsesCompat != nil && model.OpenAIResponsesCompat.SupportsGrammarTools
}

func responsesGrammarToolInputProperties(model sigma.Model, req sigma.Request, opts sigma.Options) (map[string]string, error) {
	return grammarToolInputProperties("openai responses", req, responsesGrammarToolsEnabled(model, opts))
}

func grammarToolInputProperties(api string, req sigma.Request, enabled bool) (map[string]string, error) {
	if !enabled {
		return nil, nil
	}
	properties := make(map[string]string)
	for _, tool := range req.Tools {
		if tool.OpenAIGrammar == nil {
			continue
		}
		property, err := grammarToolInputProperty(api, tool)
		if err != nil {
			return nil, err
		}
		properties[tool.Name] = property
	}
	return properties, nil
}

func grammarToolInputProperty(api string, tool sigma.Tool) (string, error) {
	if tool.ProviderDefinedType != "" {
		return "", fmt.Errorf("%s: grammar tool %q cannot combine a grammar with a provider-defined type", api, tool.Name)
	}
	grammar := tool.OpenAIGrammar
	if grammar == nil {
		return "", fmt.Errorf("%s: grammar tool %q grammar is required", api, tool.Name)
	}
	if grammar.Syntax != sigma.OpenAIGrammarLark && grammar.Syntax != sigma.OpenAIGrammarRegex {
		return "", fmt.Errorf("%s: grammar tool %q syntax must be lark or regex", api, tool.Name)
	}
	if strings.TrimSpace(grammar.Definition) == "" {
		return "", fmt.Errorf("%s: grammar tool %q definition is required", api, tool.Name)
	}
	value, err := jsonValue(tool.InputSchema)
	if err != nil {
		return "", fmt.Errorf("%s: grammar tool %q schema: %w", api, tool.Name, err)
	}
	schema := anyMap(value)
	if schema == nil || schema[providerToolOptionTypeKey] != "object" {
		return "", fmt.Errorf("%s: grammar tool %q schema must be an object", api, tool.Name)
	}
	required, ok := schema["required"].([]any)
	if !ok || len(required) != 1 {
		return "", fmt.Errorf("%s: grammar tool %q schema must require exactly one string property", api, tool.Name)
	}
	property, ok := required[0].(string)
	if !ok || property == "" {
		return "", fmt.Errorf("%s: grammar tool %q schema must require exactly one string property", api, tool.Name)
	}
	properties := anyMap(schema["properties"])
	propertySchema := anyMap(properties[property])
	if propertySchema == nil || propertySchema[providerToolOptionTypeKey] != "string" {
		return "", fmt.Errorf("%s: grammar tool %q schema must require exactly one string property", api, tool.Name)
	}
	return property, nil
}

func responsesDeferredToolsModeForModel(model sigma.Model) responsesDeferredToolsMode {
	if model.OpenAICodexResponses != nil {
		if model.OpenAICodexResponses.SupportsAdditionalTools {
			return responsesDeferredToolsAdditional
		}
		if model.OpenAICodexResponses.SupportsToolSearch {
			return responsesDeferredToolsSearch
		}
		return responsesDeferredToolsNone
	}
	if model.OpenAIResponsesCompat != nil && model.OpenAIResponsesCompat.SupportsAdditionalTools {
		return responsesDeferredToolsAdditional
	}
	if model.OpenAIResponsesCompat != nil && model.OpenAIResponsesCompat.SupportsToolSearch {
		return responsesDeferredToolsSearch
	}
	return responsesDeferredToolsNone
}

func addResponsesOpenAIPromptCache(payload map[string]any, model sigma.Model, opts sigma.Options) {
	if opts.CacheRetention == sigma.CacheRetentionNone &&
		responsesSupportsExplicitPromptCacheMode(model) &&
		!responsesHasExplicitPromptCacheDirective(model.Provider, opts) {
		payload[providerOptionPromptCacheOptions] = map[string]any{"mode": "explicit"}
	}
	if key := openAIPromptCacheKey(opts); key != "" &&
		(model.OpenAIResponsesCompat == nil || model.OpenAIResponsesCompat.SupportsPromptCacheKey != sigma.OpenAICompatUnsupported) {
		payload["prompt_cache_key"] = key
	}
	if opts.CacheRetention.CacheLongLived() &&
		!responsesHasExplicitLongCacheDirective(model.Provider, opts) &&
		responsesSupportsLongCacheRetention(model) {
		if responsesSupportsExplicitPromptCacheMode(model) {
			payload[providerOptionPromptCacheOptions] = map[string]any{"ttl": "30m"}
		} else if responsesAcceptsPromptCacheRetention(model) {
			payload[providerOptionPromptCacheRetention] = "24h"
		}
	}
}

func responsesHasExplicitLongCacheDirective(provider sigma.ProviderID, opts sigma.Options) bool {
	var sampling map[string]any
	if opts.OpenAIOptions != nil {
		if opts.OpenAIOptions.PromptCacheRetention != "" {
			return true
		}
		sampling = opts.OpenAIOptions.SamplingParameters
	}
	extra := extraBody(opts, provider)
	for _, key := range []string{providerOptionPromptCacheRetention, providerOptionPromptCacheOptions} {
		if _, ok := sampling[key]; ok {
			return true
		}
		if _, ok := extra[key]; ok {
			return true
		}
	}
	return false
}

func responsesSupportsExplicitPromptCacheMode(model sigma.Model) bool {
	return model.OpenAIResponsesCompat != nil && model.OpenAIResponsesCompat.SupportsExplicitPromptCacheMode
}

func responsesHasExplicitPromptCacheDirective(provider sigma.ProviderID, opts sigma.Options) bool {
	if opts.OpenAIOptions != nil && opts.OpenAIOptions.PromptCacheRetention != "" {
		return true
	}
	options := providerOptions(opts, provider)
	if _, ok := options[providerOptionPromptCacheKey]; ok {
		return true
	}
	extra := extraBody(opts, provider)
	for _, key := range []string{
		providerOptionPromptCacheKey,
		providerOptionPromptCacheRetention,
		providerOptionPromptCacheOptions,
	} {
		if _, ok := extra[key]; ok {
			return true
		}
	}
	return false
}

func responsesSupportsLongCacheRetention(model sigma.Model) bool {
	return model.OpenAIResponsesCompat == nil ||
		model.OpenAIResponsesCompat.SupportsLongCacheRetention != sigma.OpenAICompatUnsupported
}

// responsesAcceptsPromptCacheRetention reports whether the legacy
// prompt_cache_retention field may be sent. Azure does not document it, so
// Azure deployments get it only when their metadata opts in.
func responsesAcceptsPromptCacheRetention(model sigma.Model) bool {
	if model.API != sigma.APIAzureOpenAIResponses {
		return true
	}
	return model.OpenAIResponsesCompat != nil &&
		model.OpenAIResponsesCompat.SupportsLongCacheRetention == sigma.OpenAICompatSupported
}

func responsesSupportsMaxOutputTokens(model sigma.Model) bool {
	return model.OpenAIResponsesCompat == nil ||
		model.OpenAIResponsesCompat.SupportsMaxOutputTokens != sigma.OpenAICompatUnsupported
}

// responsesStoresItems reports whether the request asks the provider to store
// response items, letting replay reference them by ID. Codex never stores.
func responsesStoresItems(model sigma.Model, opts sigma.Options) bool {
	if model.API == sigma.APIOpenAICodexResponses {
		return false
	}
	stored, ok := boolOption(providerOptions(opts, model.Provider), providerOptionStore)
	return ok && stored
}

func responsesInput(model sigma.Model, req sigma.Request, deferredToolsMode responsesDeferredToolsMode, deferredTools map[string]sigma.Tool, grammarToolInputProperties map[string]string, storedItems bool) ([]map[string]any, error) {
	items := make([]map[string]any, 0, len(req.Messages)+1)
	loadedToolNames := make(map[string]struct{})
	ids := newResponsesIDs(req.Messages)
	toolNamesByCallID := responsesToolNamesByCallID(req.Messages, ids)
	effortUpdates := model.OpenAIResponsesCompat != nil && model.OpenAIResponsesCompat.SupportsMidConversationEffort
	for index, message := range req.Messages {
		converted, err := responsesMessage(model, message, index, ids, deferredToolsMode, deferredTools, loadedToolNames, toolNamesByCallID, grammarToolInputProperties, storedItems)
		if err != nil {
			return nil, err
		}
		if effortUpdates && len(converted) > 0 && message.Role == sigma.RoleAssistant && message.ProviderThinkingLevel != "" &&
			message.Provider == model.Provider && message.API == model.API && message.Model == model.ID {
			items = append(items, configurationUpdateItem(message.ProviderThinkingLevel))
		}
		items = append(items, converted...)
	}
	return items, nil
}

func responsesToolNamesByCallID(messages []sigma.Message, ids *responsesIDs) map[string]string {
	names := make(map[string]string)
	for _, message := range messages {
		if message.Role != sigma.RoleAssistant {
			continue
		}
		for _, block := range message.Content {
			if block.Type != sigma.ContentBlockToolCall || block.ToolName == "" {
				continue
			}
			raw := firstNonEmpty(block.ToolCallID, providerMetadataString(block.ProviderMetadata, "call_id"))
			if raw == "" {
				continue
			}
			names[raw] = block.ToolName
			names[ids.callID(raw)] = block.ToolName
		}
	}
	return names
}

func responsesMessage(model sigma.Model, message sigma.Message, messageIndex int, ids *responsesIDs, deferredToolsMode responsesDeferredToolsMode, deferredTools map[string]sigma.Tool, loadedToolNames map[string]struct{}, toolNamesByCallID map[string]string, grammarToolInputProperties map[string]string, storedItems bool) ([]map[string]any, error) {
	switch message.Role {
	case sigma.RoleUser, sigma.RoleDeveloper:
		content, err := responsesInputContent(model, message)
		if err != nil {
			return nil, err
		}
		return []map[string]any{{
			providerOptionRole: string(message.Role),
			"content":          content,
		}}, nil
	case sigma.RoleAssistant:
		return responsesAssistantItems(model, message, messageIndex, ids, deferredTools, grammarToolInputProperties, storedItems)
	case sigma.RoleTool:
		output, err := responsesToolOutput(model, message)
		if err != nil {
			return nil, err
		}
		deferredItems, err := responsesDeferredToolItems(message, ids, deferredToolsMode, deferredTools, loadedToolNames, grammarToolInputProperties)
		if err != nil {
			return nil, err
		}
		items := make([]map[string]any, 1, 1+len(deferredItems))
		toolName := firstNonEmpty(message.ToolName, toolNamesByCallID[message.ToolCallID], toolNamesByCallID[ids.callID(message.ToolCallID)])
		outputType := "function_call_output"
		if _, ok := grammarToolInputProperties[toolName]; ok {
			outputType = "custom_tool_call_output"
		}
		items[0] = map[string]any{
			providerToolOptionTypeKey: outputType,
			"call_id":                 ids.callID(message.ToolCallID),
			"output":                  output,
		}
		return append(items, deferredItems...), nil
	default:
		return nil, fmt.Errorf("openai responses: unsupported message role %q", message.Role)
	}
}

func responsesInputContent(model sigma.Model, message sigma.Message) ([]map[string]any, error) {
	if len(message.Content) == 0 {
		return []map[string]any{{providerToolOptionTypeKey: "input_text", providerOptionText: ""}}, nil
	}
	parts := make([]map[string]any, 0, len(message.Content))
	for _, block := range message.Content {
		switch block.Type {
		case sigma.ContentBlockText:
			parts = append(parts, map[string]any{
				providerToolOptionTypeKey: "input_text",
				providerOptionText:        providerText(block.Text),
			})
		case sigma.ContentBlockImage:
			if message.Role != sigma.RoleUser {
				return nil, fmt.Errorf("openai responses: image content is only supported for user messages")
			}
			url, err := imageURL(block)
			if err != nil {
				return nil, err
			}
			parts = append(parts, map[string]any{
				"detail":                  "auto",
				providerToolOptionTypeKey: "input_image",
				"image_url":               url,
			})
		case sigma.ContentBlockDocument:
			if !model.SupportsDocuments() {
				return nil, unsupportedDocumentInputError(model, "openai responses")
			}
			file, err := responsesInputFile(block)
			if err != nil {
				return nil, err
			}
			parts = append(parts, file)
		default:
			return nil, fmt.Errorf("openai responses: unsupported input content block %q", block.Type)
		}
	}
	return parts, nil
}

func responsesInputFile(block sigma.ContentBlock) (map[string]any, error) {
	file, err := openAIFile(block)
	if err != nil {
		return nil, fmt.Errorf("openai responses: %w", err)
	}
	file[providerToolOptionTypeKey] = "input_file"
	return file, nil
}

func responsesAssistantItems(model sigma.Model, message sigma.Message, messageIndex int, ids *responsesIDs, deferredTools map[string]sigma.Tool, grammarToolInputProperties map[string]string, storedItems bool) ([]map[string]any, error) {
	omitToolItemID := sameProviderDifferentModel(model, message)
	// An item ID paired with a reasoning item that is not replayed fails
	// OpenAI's reasoning-pairing validation, so the ID is omitted with it.
	reasoningDropped := false
	replaySignatures := message.Provider != "" && message.API != "" && message.Model != "" &&
		message.Provider == model.Provider && message.API == model.API && message.Model == model.ID
	var items []map[string]any
	var content []map[string]any
	var messageID string
	var messagePhase string
	messageOrdinal := 0
	contentOrdinal := 0
	flushMessage := func() {
		if len(content) == 0 {
			return
		}
		item := map[string]any{
			providerToolOptionTypeKey: "message",
			providerOptionRole:        "assistant",
			"content":                 content,
			"status":                  responsesReplayedItemStatus,
		}
		// A message ID from another model, or from a turn whose reasoning is
		// not replayed, is replaced so it is not paired with missing reasoning.
		if reasoningDropped || differentOpenAICompletionsProvenance(model, message) {
			messageID = ""
		}
		item["id"] = ids.itemID("msg", messageID, fmt.Sprintf("msg_sigma_%d_%d", messageIndex, messageOrdinal))
		if messagePhase != "" {
			item["phase"] = messagePhase
		}
		items = append(items, item)
		content = nil
		messageID = ""
		messagePhase = ""
		messageOrdinal++
	}

	for blockIndex, block := range message.Content {
		switch block.Type {
		case sigma.ContentBlockText:
			phase := replayableResponsesPhase(model, message, block)
			if phase != "" {
				flushMessage()
				messagePhase = phase
			}
			messageID = firstNonEmpty(messageID, providerID(block.ProviderMetadata))
			part := map[string]any{
				providerToolOptionTypeKey: "output_text",
				providerOptionText:        providerText(block.Text),
			}
			part["id"] = responsesBoundedID(
				providerOptionText,
				providerContentID(block.ProviderMetadata),
				fmt.Sprintf("text_sigma_%d_%d", messageIndex, contentOrdinal),
			)
			if replaySignatures && block.Signature != "" {
				part["signature"] = block.Signature
			}
			content = append(content, part)
			contentOrdinal++
			if phase != "" {
				flushMessage()
			}
		case sigma.ContentBlockThinking:
			flushMessage()
			// A reasoning item resolves only through its encrypted content, or
			// through its provider ID when the provider stores response items.
			encrypted := replaySignatures && block.ProviderSignature != ""
			stored := storedItems && replaySignatures && providerID(block.ProviderMetadata) != ""
			if !encrypted && !stored {
				reasoningDropped = true
				continue
			}
			reasoningDropped = false
			item := map[string]any{
				providerToolOptionTypeKey: "reasoning",
				"summary": []map[string]any{{
					providerToolOptionTypeKey: "summary_text",
					providerOptionText:        providerText(block.ThinkingText),
				}},
			}
			item["id"] = ids.itemID("rs", providerID(block.ProviderMetadata), fmt.Sprintf("rs_sigma_%d_%d", messageIndex, blockIndex))
			if replaySignatures && block.Signature != "" {
				item["signature"] = block.Signature
			}
			if replaySignatures && block.ProviderSignature != "" {
				item["encrypted_content"] = block.ProviderSignature
			}
			items = append(items, item)
		case sigma.ContentBlockToolCall:
			flushMessage()
			namespace := replayableResponsesNamespace(model, message, block, deferredTools)
			if property, ok := grammarToolInputProperties[block.ToolName]; ok {
				input, err := grammarToolCallInput("openai responses", block.ToolName, block.ToolArguments, property)
				if err != nil {
					return nil, err
				}
				callID, itemID := ids.toolIDs(block, "ctc", fmt.Sprintf("ctc_sigma_%d_%d", messageIndex, blockIndex))
				item := map[string]any{
					providerToolOptionTypeKey: "custom_tool_call",
					"call_id":                 callID,
					"name":                    block.ToolName,
					"input":                   input,
					"status":                  responsesReplayedItemStatus,
				}
				if !reasoningDropped {
					item["id"] = itemID
				}
				if replaySignatures && block.ProviderSignature != "" {
					item["encrypted_content"] = block.ProviderSignature
				}
				if namespace != "" {
					item["namespace"] = namespace
				}
				items = append(items, item)
				continue
			}
			arguments, err := toolArgumentsString(block.ToolArguments)
			if err != nil {
				return nil, err
			}
			callID, itemID := ids.toolIDs(block, "fc", fmt.Sprintf("fc_sigma_%d_%d", messageIndex, blockIndex))
			item := map[string]any{
				providerToolOptionTypeKey: "function_call",
				"call_id":                 callID,
				"name":                    block.ToolName,
				"arguments":               arguments,
				"status":                  responsesReplayedItemStatus,
			}
			if !omitToolItemID && !reasoningDropped {
				item["id"] = itemID
			}
			if replaySignatures && block.ProviderSignature != "" {
				item["encrypted_content"] = block.ProviderSignature
			}
			if namespace != "" {
				item["namespace"] = namespace
			}
			items = append(items, item)
		default:
			return nil, fmt.Errorf("openai responses: unsupported assistant content block %q", block.Type)
		}
	}
	flushMessage()
	return items, nil
}

// responsesReplayedItemStatus is the status OpenAI returns on finished
// messages and tool calls, replayed unchanged so a resent history matches the
// items the server kept. Over the Codex WebSocket the server keeps the previous
// response's items; after an idle close the whole history is resent, and a
// call without its status no longer matches, so from GPT-6.2 on OpenAI drops
// the reasoning that follows it as prefix_mismatch. Failed turns are not
// replayed, so a replayed item is always complete.
const responsesReplayedItemStatus = "completed"

func sameProviderDifferentModel(model sigma.Model, message sigma.Message) bool {
	return message.Provider == model.Provider &&
		message.API == model.API &&
		message.Model != "" &&
		message.Model != model.ID
}

func replayableResponsesPhase(model sigma.Model, message sigma.Message, block sigma.ContentBlock) string {
	if message.Provider != model.Provider || message.API != model.API || message.Model != model.ID {
		return ""
	}
	phase := providerMetadataString(block.ProviderMetadata, "phase")
	if phase == "commentary" || phase == "final_answer" {
		return phase
	}
	return ""
}

func replayableResponsesNamespace(model sigma.Model, message sigma.Message, block sigma.ContentBlock, deferredTools map[string]sigma.Tool) string {
	if message.Provider != model.Provider || message.API != model.API {
		return ""
	}
	if message.Model != model.ID {
		if _, ok := deferredTools[block.ToolName]; !ok {
			return ""
		}
	}
	return providerMetadataString(block.ProviderMetadata, "namespace")
}

func responsesTools(tools []sigma.Tool, deferLoading bool, grammarToolInputProperties map[string]string) ([]map[string]any, error) {
	converted := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		if tool.ProviderDefinedType != "" {
			convertedTool := map[string]any{
				providerToolOptionTypeKey: tool.ProviderDefinedType,
			}
			for key, value := range tool.ProviderDefinedOptions {
				convertedTool[key] = value
			}
			converted = append(converted, convertedTool)
			continue
		}
		if _, ok := grammarToolInputProperties[tool.Name]; ok {
			grammar := tool.OpenAIGrammar
			convertedTool := map[string]any{
				providerToolOptionTypeKey: "custom",
				"name":                    tool.Name,
				"description":             tool.Description,
				"format": map[string]any{
					providerToolOptionTypeKey: "grammar",
					"syntax":                  string(grammar.Syntax),
					"definition":              grammar.Definition,
				},
			}
			if deferLoading {
				convertedTool["defer_loading"] = true
			}
			converted = append(converted, convertedTool)
			continue
		}
		// The Responses API treats an omitted strict as true, which makes
		// optional properties required, so non-strict tools send false.
		strict, _ := tool.ProviderMetadata["strict"].(bool)
		parameters, err := responsesToolParameters(tool, strict)
		if err != nil {
			return nil, err
		}
		convertedTool := map[string]any{
			providerToolOptionTypeKey: "function",
			"name":                    tool.Name,
			"description":             tool.Description,
			"parameters":              parameters,
			"strict":                  strict,
		}
		if deferLoading {
			convertedTool["defer_loading"] = true
		}
		converted = append(converted, convertedTool)
	}
	return converted, nil
}

func responsesToolParameters(tool sigma.Tool, strict bool) (any, error) {
	if strict {
		parameters, err := toolschema.MakeStrict(tool.InputSchema)
		if err != nil {
			return nil, fmt.Errorf("openai responses: tool %q strict schema: %w", tool.Name, err)
		}
		return parameters, nil
	}
	parameters, err := jsonValue(tool.InputSchema)
	if err != nil {
		return nil, fmt.Errorf("openai responses: tool %q schema: %w", tool.Name, err)
	}
	if parameters == nil {
		parameters = map[string]any{providerToolOptionTypeKey: "object"}
	}
	return parameters, nil
}

func responsesDeferredToolItems(message sigma.Message, ids *responsesIDs, mode responsesDeferredToolsMode, deferredTools map[string]sigma.Tool, loadedToolNames map[string]struct{}, grammarToolInputProperties map[string]string) ([]map[string]any, error) {
	if len(deferredTools) == 0 {
		return nil, nil
	}
	tools := make([]sigma.Tool, 0, len(message.AddedToolNames))
	names := make([]string, 0, len(message.AddedToolNames))
	for _, name := range message.AddedToolNames {
		tool, ok := deferredTools[name]
		if !ok {
			continue
		}
		if _, loaded := loadedToolNames[name]; loaded {
			continue
		}
		loadedToolNames[name] = struct{}{}
		tools = append(tools, tool)
		names = append(names, tool.Name)
	}
	if len(tools) == 0 {
		return nil, nil
	}
	converted, err := responsesTools(tools, mode == responsesDeferredToolsSearch, grammarToolInputProperties)
	if err != nil {
		return nil, err
	}
	if mode == responsesDeferredToolsAdditional {
		return []map[string]any{{
			providerToolOptionTypeKey: "additional_tools",
			providerOptionRole:        "developer",
			"tools":                   converted,
		}}, nil
	}
	callID := uniqueResponsesID(responsesToolSearchCallID(ids.callID(message.ToolCallID), names), ids.usedCalls)
	return []map[string]any{
		{
			providerToolOptionTypeKey: "tool_search_call",
			"call_id":                 callID,
			"execution":               "client",
			"status":                  "completed",
			"arguments":               map[string]any{"query": strings.Join(names, " "), "limit": len(names)},
		},
		{
			providerToolOptionTypeKey: "tool_search_output",
			"call_id":                 callID,
			"execution":               "client",
			"status":                  "completed",
			"tools":                   converted,
		},
	}, nil
}

func responsesToolSearchCallID(toolCallID string, names []string) string {
	sum := sha256.Sum256([]byte(toolCallID + ":" + strings.Join(names, ",")))
	return "fc_sigma_tool_load_" + hex.EncodeToString(sum[:])[:16]
}

func addResponsesReasoning(payload map[string]any, model sigma.Model, opts sigma.Options) {
	// With configuration_update items carrying the effort, including Off as
	// "none", the top-level effort is part of the cached prompt and stays fixed.
	if responsesConfigurationUpdateEffort(model, opts) != "" {
		summary := "auto"
		if opts.OpenAIOptions != nil && opts.OpenAIOptions.ReasoningSummary != "" {
			summary = opts.OpenAIOptions.ReasoningSummary
		}
		payload["reasoning"] = map[string]any{"effort": configurationUpdateRequestEffort, "summary": summary}
		return
	}
	// Responses models apply their own default effort when reasoning is
	// omitted, so an explicit Off is sent as the model's off value, or "none".
	// GitHub Copilot does not accept an off effort.
	if model.Provider != sigma.ProviderGitHubCopilot {
		if effort := explicitOffEffort(model, opts, "none"); effort != "" {
			payload["reasoning"] = map[string]any{"effort": effort}
			return
		}
	}
	reasoning := make(map[string]any)
	if effort := reasoningEffort(model, opts); effort != "" {
		reasoning["effort"] = effort
	}

	if opts.OpenAIOptions != nil && opts.OpenAIOptions.ReasoningSummary != "" {
		reasoning["summary"] = opts.OpenAIOptions.ReasoningSummary
	} else if len(reasoning) > 0 {
		reasoning["summary"] = "auto"
	}
	if len(reasoning) > 0 {
		payload["reasoning"] = reasoning
	}
}

// configurationUpdateRequestEffort is the fixed reasoning.effort sent when
// configuration_update items carry the requested effort.
const configurationUpdateRequestEffort = "medium"

// responsesConfigurationUpdateEffort returns the effort to send as a
// configuration_update item, or "" to send it as reasoning.effort.
func responsesConfigurationUpdateEffort(model sigma.Model, opts sigma.Options) string {
	if model.OpenAIResponsesCompat == nil || !model.OpenAIResponsesCompat.SupportsMidConversationEffort {
		return ""
	}
	if requestedReasoningLevel(opts) == sigma.ThinkingLevelOff {
		return explicitOffEffort(model, opts, "none")
	}
	return reasoningEffort(model, opts)
}

// pinInitialConfigurationEffort removes the first configuration_update item,
// returning its effort as the request effort, and every later item that
// repeats the effort before it, so only effort changes remain as items.
func pinInitialConfigurationEffort(input []map[string]any) ([]map[string]any, string) {
	var baseline, previous string
	pinned := input[:0:0]
	for _, item := range input {
		if item[providerToolOptionTypeKey] != "configuration_update" {
			pinned = append(pinned, item)
			continue
		}
		effort, _ := item["reasoning"].(map[string]any)["effort"].(string)
		if effort == previous {
			continue
		}
		previous = effort
		if baseline == "" {
			baseline = effort
			continue
		}
		pinned = append(pinned, item)
	}
	return pinned, baseline
}

// configurationUpdateItem carries a reasoning effort as an input item.
func configurationUpdateItem(effort string) map[string]any {
	return map[string]any{providerToolOptionTypeKey: "configuration_update", "reasoning": map[string]any{"effort": effort}}
}

func addResponsesReasoningInclude(payload map[string]any, model sigma.Model, opts sigma.Options) {
	if !responsesReasoningEnabled(model, opts) || responsesIncludeConfigured(model.Provider, opts) {
		return
	}
	payload["include"] = []string{"reasoning.encrypted_content"}
}

// responsesReasoningEnabled ignores ThinkingBudgetTokens: the Responses API
// has no reasoning token budget, only effort. An unset level on a reasoning
// model still reasons at the provider's default effort, so its encrypted
// reasoning is requested too; without it the reasoning cannot be replayed.
func responsesReasoningEnabled(model sigma.Model, opts sigma.Options) bool {
	if requestedReasoningLevel(opts) == "" {
		return model.SupportsReasoning()
	}
	return reasoningEffort(model, opts) != ""
}

func responsesIncludeConfigured(provider sigma.ProviderID, opts sigma.Options) bool {
	options := providerOptions(opts, provider)
	_, ok := options[providerOptionInclude]
	return ok
}

func addResponsesOpenAIOptions(payload map[string]any, model sigma.Model, opts sigma.Options) error {
	if opts.OpenAIOptions == nil {
		return nil
	}
	if opts.OpenAIOptions.TopLogprobs > 0 {
		return &sigma.Error{
			Code:     sigma.ErrorInvalidOptions,
			Message:  "openai logprobs are only supported by openai-completions",
			Provider: model.Provider,
			Model:    model.ID,
		}
	}
	if opts.OpenAIOptions.ToolChoice != nil {
		setResponsesToolChoice(payload, opts.OpenAIOptions.ToolChoice)
	}
	if opts.OpenAIOptions.ResponseFormat != nil {
		text, _ := payload[providerOptionText].(map[string]any)
		if text == nil {
			text = make(map[string]any)
			payload[providerOptionText] = text
		}
		text["format"] = responsesTextFormat(opts.OpenAIOptions.ResponseFormat)
	}
	if opts.OpenAIOptions.PromptCacheRetention != "" && responsesSupportsLongCacheRetention(model) {
		payload["prompt_cache_retention"] = opts.OpenAIOptions.PromptCacheRetention
	}
	if opts.OpenAIOptions.ParallelToolCalls != nil {
		payload["parallel_tool_calls"] = *opts.OpenAIOptions.ParallelToolCalls
	}
	if opts.OpenAIOptions.TextVerbosity != "" {
		text, _ := payload[providerOptionText].(map[string]any)
		if text == nil {
			text = make(map[string]any)
			payload[providerOptionText] = text
		}
		text["verbosity"] = opts.OpenAIOptions.TextVerbosity
	}
	return nil
}

func responsesTextFormat(value any) any {
	responseFormat := anyMap(value)
	if responseFormat == nil {
		return value
	}
	if formatType, _ := responseFormat[providerToolOptionTypeKey].(string); formatType != "json_schema" {
		return copyAnyMap(responseFormat)
	}
	jsonSchema := anyMap(responseFormat["json_schema"])
	if jsonSchema == nil {
		return copyAnyMap(responseFormat)
	}
	textFormat := map[string]any{providerToolOptionTypeKey: "json_schema"}
	for key, value := range jsonSchema {
		textFormat[key] = value
	}
	return textFormat
}

func anyMap(value any) map[string]any {
	switch v := value.(type) {
	case map[string]any:
		return v
	case sigma.Schema:
		return map[string]any(v)
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil
	}
	return out
}

func addResponsesPreviousResponseID(payload map[string]any, provider sigma.ProviderID, opts sigma.Options) {
	options := providerOptions(opts, provider)
	if previous, ok := stringOption(options, providerOptionPreviousID); ok {
		payload["previous_response_id"] = previous
		return
	}
	if previous, ok := stringOption(options, providerOptionPreviousIDGo); ok {
		payload["previous_response_id"] = previous
		return
	}
}

func addResponsesProviderOptions(payload map[string]any, provider sigma.ProviderID, opts sigma.Options) {
	options := providerOptions(opts, provider)
	if value, ok := boolOption(options, providerOptionStore); ok {
		payload["store"] = value
	}
	if value, ok := options[providerOptionInclude]; ok {
		payload["include"] = value
	}
	if value, ok := options[providerOptionText]; ok {
		setResponsesText(payload, value)
	}
	if value, ok := options[providerOptionToolChoice]; ok {
		setResponsesToolChoice(payload, value)
	} else if value, ok := options[providerOptionToolChoiceGo]; ok {
		setResponsesToolChoice(payload, value)
	}
	if value, ok := stringOption(options, providerOptionTruncation); ok {
		payload["truncation"] = value
	}
	if value, ok := stringOption(options, providerOptionPromptCacheKey); ok {
		payload["prompt_cache_key"] = value
	}
	addOpenAISamplingParameters(payload, opts)
	for key, value := range extraBody(opts, provider) {
		payload[key] = value
	}
}

func setResponsesText(payload map[string]any, value any) {
	text, ok := value.(map[string]any)
	if !ok {
		payload[providerOptionText] = value
		return
	}
	current, _ := payload[providerOptionText].(map[string]any)
	if current == nil {
		payload[providerOptionText] = text
		return
	}
	for key, nested := range text {
		current[key] = nested
	}
}

func setResponsesToolChoice(payload map[string]any, value any) {
	choice, ok := value.(map[string]any)
	if !ok {
		payload["tool_choice"] = value
		return
	}
	if choiceType, _ := choice[providerToolOptionTypeKey].(string); choiceType != "function" {
		payload["tool_choice"] = value
		return
	}
	if _, ok := choice["name"]; ok {
		payload["tool_choice"] = value
		return
	}
	function, _ := choice["function"].(map[string]any)
	name, _ := function["name"].(string)
	if name == "" {
		payload["tool_choice"] = value
		return
	}
	normalized := make(map[string]any, len(choice))
	for key, nested := range choice {
		if key == "function" {
			continue
		}
		normalized[key] = nested
	}
	normalized["name"] = name
	payload["tool_choice"] = normalized
}

func responsesToolOutput(model sigma.Model, message sigma.Message) (any, error) {
	var parts []map[string]any
	var text strings.Builder
	var hasImage bool
	for _, block := range message.Content {
		switch block.Type {
		case sigma.ContentBlockText:
			if text.Len() > 0 {
				text.WriteByte('\n')
			}
			text.WriteString(providerText(block.Text))
		case sigma.ContentBlockImage:
			hasImage = true
			if !model.SupportsImages() {
				continue
			}
			url, err := imageURL(block)
			if err != nil {
				return nil, err
			}
			parts = append(parts, map[string]any{
				"detail":                  "auto",
				providerToolOptionTypeKey: "input_image",
				"image_url":               url,
			})
		case sigma.ContentBlockDocument:
			if !model.SupportsDocuments() {
				return nil, unsupportedDocumentInputError(model, "openai responses")
			}
			file, err := responsesInputFile(block)
			if err != nil {
				return nil, err
			}
			parts = append(parts, file)
		default:
			return nil, fmt.Errorf("openai responses: unsupported tool result content block %q", block.Type)
		}
	}
	// Whitespace-only output counts as empty; some providers reject it.
	hasText := strings.TrimSpace(text.String()) != ""
	if len(parts) == 0 {
		if hasText {
			return text.String(), nil
		}
		if hasImage {
			return "(see attached image)", nil
		}
		return "(no tool output)", nil
	}
	if hasText {
		parts = append([]map[string]any{{
			providerToolOptionTypeKey: "input_text",
			providerOptionText:        text.String(),
		}}, parts...)
	}
	return parts, nil
}

func grammarToolCallInput(api string, toolName string, arguments any, property string) (string, error) {
	argumentsText, err := toolArgumentsString(arguments)
	if err != nil {
		return "", fmt.Errorf("%s: grammar tool %q arguments: %w", api, toolName, err)
	}
	var values map[string]any
	if err := json.Unmarshal([]byte(argumentsText), &values); err != nil {
		return "", fmt.Errorf("%s: grammar tool %q arguments must be a JSON object: %w", api, toolName, err)
	}
	input, ok := values[property].(string)
	if !ok {
		return "", fmt.Errorf("%s: grammar tool %q arguments must contain string property %q", api, toolName, property)
	}
	return input, nil
}

func providerID(metadata map[string]any) string {
	if id := providerMetadataString(metadata, "id"); id != "" {
		return id
	}
	return providerMetadataString(metadata, "item_id")
}

func providerContentID(metadata map[string]any) string {
	if id, ok := stringOption(metadata, "content_id"); ok {
		return id
	}
	return ""
}

func providerMetadataString(metadata map[string]any, key string) string {
	value, _ := stringOption(metadata, key)
	return value
}

func responsesBoundedID(prefix string, raw string, fallback string) string {
	if validResponsesCallID(raw) {
		return raw
	}
	id := sanitizeResponsesID(firstNonEmpty(raw, fallback))
	if id == "" {
		id = sanitizeResponsesID(fallback)
	}
	if id == "" {
		id = prefix + "_sigma"
	}
	if len(id) <= 64 {
		return id
	}
	hash := sha256.Sum256([]byte(firstNonEmpty(raw, fallback)))
	suffix := hex.EncodeToString(hash[:])[:16]
	trimmed := strings.TrimRight(id, "_-")
	maxPrefix := 64 - len(suffix) - 1
	if len(trimmed) > maxPrefix {
		trimmed = trimmed[:maxPrefix]
	}
	if trimmed == "" {
		trimmed = prefix
	}
	return trimmed + "_" + suffix
}

func sanitizeResponsesID(id string) string {
	var b strings.Builder
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r)
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '_' || r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_-")
}
