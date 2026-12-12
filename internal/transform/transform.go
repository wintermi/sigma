// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package transform

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/wintermi/sigma"
)

const (
	defaultThinkingStartDelimiter = "<thinking>"
	defaultThinkingEndDelimiter   = "</thinking>"
)

// Input describes a provider-neutral request transformation.
type Input struct {
	TargetModel   sigma.Model
	Request       sigma.Request
	Compatibility Compatibility
	Policy        Policy
}

// Compatibility describes target-provider constraints that are not represented
// by generic model metadata.
type Compatibility struct {
	ThinkingAsText                  bool
	AssistantAfterToolResultRepair  bool
	AssistantAfterToolResultMessage sigma.Message
	RequireToolResultName           bool
	ConvertDeveloperRole            bool
	DropUnansweredToolCalls         bool
	NormalizeToolCallID             func(string) string
}

// Policy controls lossless request normalization choices.
type Policy struct {
	ThinkingStartDelimiter string
	ThinkingEndDelimiter   string
	// PlainThinking replays converted thinking as bare text, for models that
	// imitate delimiter tags in their visible output.
	PlainThinking          bool
	AllowUnsupportedImages bool
}

// SafeToolCallIDNormalizer returns a stateful normalizer that preserves a
// stable mapping from original tool-call IDs to provider-safe IDs.
func SafeToolCallIDNormalizer(limit int) func(string) string {
	mapped := make(map[string]string)
	used := make(map[string]string)
	return func(id string) string {
		if id == "" {
			return id
		}
		if normalized := mapped[id]; normalized != "" {
			return normalized
		}
		base := safeToolCallID(id, limit)
		for attempt := 0; ; attempt++ {
			candidate := base
			if attempt > 0 {
				suffix := "_" + strconv.Itoa(attempt)
				candidate = strings.TrimRight(base[:min(len(base), max(1, limit-len(suffix)))], "_") + suffix
			}
			if owner := used[candidate]; owner == "" || owner == id {
				mapped[id] = candidate
				used[candidate] = id
				return candidate
			}
		}
	}
}

func safeToolCallID(id string, limit int) string {
	if len(id) > 0 && len(id) <= limit && isSafeToolCallIDASCII(id) {
		return id
	}
	var out strings.Builder
	out.Grow(min(len(id), limit))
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
		if out.Len() == limit {
			break
		}
	}
	if out.Len() == 0 {
		return "_"
	}
	return out.String()
}

func isSafeToolCallIDASCII(id string) bool {
	for i := range len(id) {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

// Transform returns a transformed copy of input.Request for input.TargetModel.
// It never mutates the caller's request, message content, tool schemas, or
// provider metadata.
func Transform(input Input) (sigma.Request, error) {
	if err := sigma.ValidateModelRef(sigma.ModelRef{Provider: input.TargetModel.Provider, ID: input.TargetModel.ID}); err != nil {
		return sigma.Request{}, err
	}

	input.Request = PrepareReplay(input.TargetModel, input.Request)
	if !input.Policy.AllowUnsupportedImages {
		input.Request = ReplaceUnsupportedImages(input.TargetModel, input.Request)
	}
	if input.Compatibility.DropUnansweredToolCalls {
		input.Request.Messages = dropUnansweredToolCalls(input.Request.Messages)
	}
	policy := input.Policy.withDefaults()
	output := sigma.Request{
		SystemPrompt: input.Request.SystemPrompt,
		Tools:        cloneTools(input.Request.Tools),
	}
	if len(input.Request.Messages) > 0 {
		output.Messages = make([]sigma.Message, 0, len(input.Request.Messages))
	}

	var toolNamesByID map[string]string
	if input.Compatibility.RequireToolResultName {
		toolNamesByID = make(map[string]string)
	}
	for index, message := range input.Request.Messages {
		transformed, err := transformMessage(message, messageContext{
			target:       input.TargetModel,
			compat:       input.Compatibility,
			policy:       policy,
			toolNames:    toolNamesByID,
			messageIndex: index,
		})
		if err != nil {
			return sigma.Request{}, err
		}

		output.Messages = append(output.Messages, transformed)
		if toolNamesByID != nil {
			recordToolCalls(toolNamesByID, transformed)
		}
	}

	if input.Compatibility.AssistantAfterToolResultRepair {
		output.Messages = insertAssistantAfterToolResults(output.Messages, input.Compatibility.AssistantAfterToolResultMessage)
	}

	return output, nil
}

// GroupToolResults moves delayed results next to their calls for protocols
// that require all results before the next turn. Run it after replay repair.
func GroupToolResults(messages []sigma.Message) []sigma.Message {
	if len(messages) < 2 {
		return messages
	}
	var endByCall map[string]int
	var before map[int][]int
	var moved map[int]bool
	for i := range messages {
		message := &messages[i]
		switch message.Role {
		case sigma.RoleUser, sigma.RoleDeveloper:
			continue
		case sigma.RoleAssistant:
			end := i + 1
			for end < len(messages) && messages[end].Role == sigma.RoleTool {
				end++
			}
			for j := range message.Content {
				call := &message.Content[j]
				if isClientToolCall(*call) {
					if endByCall == nil {
						endByCall = make(map[string]int)
					}
					endByCall[call.ToolCallID] = end
				}
			}
		case sigma.RoleTool:
			if end, ok := endByCall[message.ToolCallID]; ok && i >= end {
				if before == nil {
					before = make(map[int][]int)
					moved = make(map[int]bool)
				}
				before[end] = append(before[end], i)
				moved[i] = true
			}
		}
	}
	if len(moved) == 0 {
		return messages
	}
	grouped := make([]sigma.Message, 0, len(messages))
	for i, message := range messages {
		for _, index := range before[i] {
			grouped = append(grouped, messages[index])
		}
		if !moved[i] {
			grouped = append(grouped, message)
		}
	}
	return grouped
}

// DropUnansweredToolCalls returns a copy of req with synthetic error tool
// results inserted for replayed assistant tool calls that have no result.
func DropUnansweredToolCalls(req sigma.Request) sigma.Request {
	return sigma.Request{
		SystemPrompt: req.SystemPrompt,
		Messages:     synthesizeUnansweredToolResults(cloneMessages(req.Messages)),
		Tools:        cloneTools(req.Tools),
	}
}

func dropUnansweredToolCalls(messages []sigma.Message) []sigma.Message {
	return synthesizeUnansweredToolResults(messages)
}

func synthesizeUnansweredToolResults(messages []sigma.Message) []sigma.Message {
	if len(messages) == 0 {
		return nil
	}
	missing := missingToolResultsByTurn(messages)
	if len(missing) == 0 {
		return messages
	}
	repaired := make([]sigma.Message, 0, len(messages))
	var pending, held []sigma.Message
	var hasCalls bool
	insertMissing := func() {
		repaired = append(repaired, pending...)
		repaired = append(repaired, held...)
		held = held[:0]
		pending = nil
		hasCalls = false
	}
	for i, message := range messages {
		switch message.Role {
		case sigma.RoleAssistant:
			insertMissing()
			pending, hasCalls = missing[i]
		case sigma.RoleDeveloper:
			if hasCalls {
				held = append(held, message)
				continue
			}
		case sigma.RoleUser:
			insertMissing()
		case sigma.RoleTool:
			// Keep actual results ahead of held developer messages.
		}
		repaired = append(repaired, message)
	}
	insertMissing()
	return repaired
}

// Walk backwards so a delayed result answers only the nearest preceding call
// with its ID. Keep fully answered turns in the map for developer message ordering.
func missingToolResultsByTurn(messages []sigma.Message) map[int][]sigma.Message {
	var byTurn map[int][]sigma.Message
	var results map[string]bool
	for i := len(messages) - 1; i >= 0; i-- {
		message := &messages[i]
		switch message.Role {
		case sigma.RoleUser, sigma.RoleDeveloper:
			continue
		case sigma.RoleTool:
			if results == nil {
				results = make(map[string]bool)
			}
			results[message.ToolCallID] = true
		case sigma.RoleAssistant:
			var missing []sigma.Message
			var hasCalls bool
			for j := range message.Content {
				call := message.Content[j]
				if !isClientToolCall(call) {
					continue
				}
				hasCalls = true
				if results[call.ToolCallID] {
					delete(results, call.ToolCallID)
				} else {
					missing = append(missing, syntheticToolResult(call))
				}
			}
			if hasCalls {
				if byTurn == nil {
					byTurn = make(map[int][]sigma.Message)
				}
				byTurn[i] = missing
			}
		}
	}
	return byTurn
}

func syntheticToolResult(call sigma.ContentBlock) sigma.Message {
	return sigma.Message{
		Role:       sigma.RoleTool,
		ToolCallID: call.ToolCallID,
		ToolName:   call.ToolName,
		IsError:    true,
		Content:    []sigma.ContentBlock{sigma.Text("No result provided")},
	}
}

func insertAssistantAfterToolResults(messages []sigma.Message, message sigma.Message) []sigma.Message {
	if len(messages) == 0 {
		return nil
	}
	needsRepair := false
	for i := 1; i < len(messages); i++ {
		if (messages[i].Role == sigma.RoleUser || messages[i].Role == sigma.RoleDeveloper) &&
			messages[i-1].Role == sigma.RoleTool {
			needsRepair = true
			break
		}
	}
	if !needsRepair {
		return messages
	}
	repaired := make([]sigma.Message, 0, len(messages)+1)
	for _, current := range messages {
		if (current.Role == sigma.RoleUser || current.Role == sigma.RoleDeveloper) &&
			len(repaired) > 0 &&
			repaired[len(repaired)-1].Role == sigma.RoleTool {
			repaired = append(repaired, repairMessage(message))
		}
		repaired = append(repaired, current)
	}
	return repaired
}

func isClientToolCall(block sigma.ContentBlock) bool {
	if block.Type != sigma.ContentBlockToolCall {
		return false
	}
	metadataType, _ := block.ProviderMetadata["type"].(string)
	return metadataType != "server_tool_use"
}

type messageContext struct {
	target       sigma.Model
	compat       Compatibility
	policy       Policy
	toolNames    map[string]string
	messageIndex int
}

func transformMessage(message sigma.Message, ctx messageContext) (sigma.Message, error) {
	// The content is rebuilt below, cloning each block once, so only the
	// message's other fields are cloned here.
	transformed := message
	transformed.Content = nil
	transformed = cloneMessage(transformed)
	if ctx.compat.ConvertDeveloperRole && transformed.Role == sigma.RoleDeveloper {
		transformed.Role = sigma.RoleUser
	}

	content := make([]sigma.ContentBlock, 0, len(message.Content))
	for _, block := range message.Content {
		if err := validateImageSupport(block, ctx); err != nil {
			return sigma.Message{}, err
		}
		if transformed.Role == sigma.RoleAssistant && block.Type == sigma.ContentBlockThinking {
			_, hostedAnchor := block.ProviderMetadata["anthropic_hosted_replay"]
			if !hostedAnchor && fromDifferentModel(message, ctx.target) {
				// Thinking from another model is dropped: its signatures are only
				// valid for that model, and replayed as text the new model treats it
				// as part of its visible reply and starts writing reasoning there.
				continue
			}
			if !hostedAnchor && shouldConvertThinking(ctx) {
				if strings.TrimSpace(block.ThinkingText) == "" || block.Redacted {
					continue
				}
				content = append(content, sigma.Text(wrapThinking(block.ThinkingText, ctx.policy)))
				continue
			}
		}
		cloned := block.Clone()
		if cloned.Type == sigma.ContentBlockToolCall && isClientToolCall(cloned) && ctx.compat.NormalizeToolCallID != nil {
			cloned.ToolCallID = ctx.compat.NormalizeToolCallID(cloned.ToolCallID)
		}
		content = append(content, cloned)
	}
	transformed.Content = content

	if transformed.Role == sigma.RoleTool && ctx.compat.NormalizeToolCallID != nil {
		transformed.ToolCallID = ctx.compat.NormalizeToolCallID(transformed.ToolCallID)
	}
	if transformed.Role == sigma.RoleTool && ctx.compat.RequireToolResultName && transformed.ToolName == "" {
		toolName, ok := ctx.toolNames[transformed.ToolCallID]
		if !ok {
			return sigma.Message{}, transformError(ctx, "tool result requires a tool name but no matching assistant tool call was found")
		}
		transformed.ToolName = toolName
	}

	return transformed, nil
}

func shouldConvertThinking(ctx messageContext) bool {
	return ctx.compat.ThinkingAsText || !ctx.target.SupportsReasoning()
}

// fromDifferentModel reports whether message records a provider, API, or model
// that differs from target. Messages without provenance are treated as the
// target's own.
func fromDifferentModel(message sigma.Message, target sigma.Model) bool {
	if message.Provider != "" && message.Provider != target.Provider {
		return true
	}
	if message.API != "" && target.API != "" && message.API != target.API {
		return true
	}
	return message.Model != "" && target.ID != "" && message.Model != target.ID
}

func validateImageSupport(block sigma.ContentBlock, ctx messageContext) error {
	if block.Type != sigma.ContentBlockImage || ctx.policy.AllowUnsupportedImages || ctx.target.SupportsImages() {
		return nil
	}
	return transformError(ctx, "target model does not support image content")
}

func wrapThinking(text string, policy Policy) string {
	if policy.PlainThinking {
		return text
	}
	return policy.ThinkingStartDelimiter + "\n" + text + "\n" + policy.ThinkingEndDelimiter
}

func recordToolCalls(toolNamesByID map[string]string, message sigma.Message) {
	if message.Role != sigma.RoleAssistant {
		return
	}
	for _, block := range message.Content {
		if block.Type == sigma.ContentBlockToolCall && block.ToolCallID != "" && block.ToolName != "" {
			toolNamesByID[block.ToolCallID] = block.ToolName
		}
	}
}

func repairMessage(message sigma.Message) sigma.Message {
	if message.Role != "" {
		return cloneMessage(message)
	}
	return sigma.Message{
		Role:    sigma.RoleAssistant,
		Content: []sigma.ContentBlock{sigma.Text("I have processed the tool results.")},
	}
}

func transformError(ctx messageContext, message string) error {
	return &sigma.Error{
		Code:     sigma.ErrorUnsupported,
		Message:  fmt.Sprintf("transform message %d: %s", ctx.messageIndex, message),
		Provider: ctx.target.Provider,
		Model:    ctx.target.ID,
	}
}

func (policy Policy) withDefaults() Policy {
	if policy.ThinkingStartDelimiter == "" {
		policy.ThinkingStartDelimiter = defaultThinkingStartDelimiter
	}
	if policy.ThinkingEndDelimiter == "" {
		policy.ThinkingEndDelimiter = defaultThinkingEndDelimiter
	}
	return policy
}

func cloneMessage(message sigma.Message) sigma.Message {
	message.Content = cloneContentBlocks(message.Content)
	message.AddedToolNames = append([]string(nil), message.AddedToolNames...)
	if message.Usage != nil {
		usage := message.Usage.Clone()
		message.Usage = &usage
	}
	return message
}

func cloneMessages(messages []sigma.Message) []sigma.Message {
	if len(messages) == 0 {
		return nil
	}
	cloned := make([]sigma.Message, len(messages))
	for index, message := range messages {
		cloned[index] = cloneMessage(message)
	}
	return cloned
}

func cloneContentBlocks(blocks []sigma.ContentBlock) []sigma.ContentBlock {
	if len(blocks) == 0 {
		return nil
	}
	cloned := make([]sigma.ContentBlock, len(blocks))
	for index, block := range blocks {
		cloned[index] = block.Clone()
	}
	return cloned
}

func cloneTool(tool sigma.Tool) sigma.Tool {
	tool.InputSchema = cloneAny(tool.InputSchema)
	tool.ProviderDefinedOptions = cloneProviderDefinedOptions(tool.ProviderDefinedOptions)
	tool.ProviderMetadata = cloneStringAnyMap(tool.ProviderMetadata)
	return tool
}

func cloneTools(tools []sigma.Tool) []sigma.Tool {
	if len(tools) == 0 {
		return nil
	}
	cloned := make([]sigma.Tool, len(tools))
	for index, tool := range tools {
		cloned[index] = cloneTool(tool)
	}
	return cloned
}

func cloneStringAnyMap(values map[string]any) map[string]any {
	if len(values) == 0 {
		return nil
	}
	cloned := make(map[string]any, len(values))
	for key, value := range values {
		cloned[key] = cloneAny(value)
	}
	return cloned
}

func cloneProviderDefinedOptions(values map[string]any) map[string]any {
	if values == nil {
		return nil
	}
	cloned := make(map[string]any, len(values))
	for key, value := range values {
		cloned[key] = cloneProviderDefinedOption(value)
	}
	return cloned
}

func cloneProviderDefinedOption(value any) any {
	switch v := value.(type) {
	case nil:
		return nil
	case map[string]any:
		return cloneProviderDefinedOptions(v)
	case sigma.Schema:
		cloned := make(sigma.Schema, len(v))
		for key, value := range v {
			cloned[key] = cloneProviderDefinedOption(value)
		}
		return cloned
	case []any:
		cloned := make([]any, len(v))
		for index, item := range v {
			cloned[index] = cloneProviderDefinedOption(item)
		}
		return cloned
	case []string:
		return append([]string(nil), v...)
	case []byte:
		return append([]byte(nil), v...)
	case json.RawMessage:
		return append(json.RawMessage(nil), v...)
	default:
		return v
	}
}

// cloneAny deep-copies JSON-compatible values. Empty maps stay empty objects
// because tool schemas use {} for "any value" and no-argument properties.
func cloneAny(value any) any {
	switch v := value.(type) {
	case nil, string, bool, json.Number,
		float64, float32,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64:
		return value
	case map[string]any:
		if v == nil {
			return v
		}
		cloned := make(map[string]any, len(v))
		for key, value := range v {
			cloned[key] = cloneAny(value)
		}
		return cloned
	case sigma.Schema:
		cloned := make(sigma.Schema, len(v))
		for key, value := range v {
			cloned[key] = cloneAny(value)
		}
		return cloned
	case []any:
		cloned := make([]any, len(v))
		for index, item := range v {
			cloned[index] = cloneAny(item)
		}
		return cloned
	case []string:
		return append([]string(nil), v...)
	case []byte:
		return append([]byte(nil), v...)
	case json.RawMessage:
		return append(json.RawMessage(nil), v...)
	default:
		return cloneContainer(reflect.ValueOf(value)).Interface()
	}
}

// cloneContainer copies typed maps and slices such as map[string]sigma.Schema.
// Other values, including pointers and callbacks, remain caller-owned.
func cloneContainer(value reflect.Value) reflect.Value {
	switch value.Kind() {
	case reflect.Interface:
		if value.IsNil() {
			return value
		}
		result := reflect.New(value.Type()).Elem()
		result.Set(reflect.ValueOf(cloneAny(value.Elem().Interface())))
		return result
	case reflect.Map:
		if value.IsNil() {
			return value
		}
		result := reflect.MakeMapWithSize(value.Type(), value.Len())
		iter := value.MapRange()
		for iter.Next() {
			result.SetMapIndex(iter.Key(), cloneContainer(iter.Value()))
		}
		return result
	case reflect.Slice:
		if value.IsNil() {
			return value
		}
		result := reflect.MakeSlice(value.Type(), value.Len(), value.Len())
		for i := range value.Len() {
			result.Index(i).Set(cloneContainer(value.Index(i)))
		}
		return result
	default:
		return value
	}
}
