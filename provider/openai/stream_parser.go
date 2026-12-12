// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/sse"
	"github.com/wintermi/sigma/internal/streamblocks"
)

type streamChunk struct {
	ID        string         `json:"id"`
	Model     string         `json:"model"`
	Choices   []streamChoice `json:"choices"`
	Usage     *openAIUsage   `json:"usage"`
	Error     *streamError   `json:"error"`
	Citations []string       `json:"citations"`
}

type streamChoice struct {
	Index        int         `json:"index"`
	Delta        streamDelta `json:"delta"`
	FinishReason *string     `json:"finish_reason"`
	// NativeFinishReason is OpenRouter's upstream finish reason, which it
	// normalizes into FinishReason.
	NativeFinishReason any             `json:"native_finish_reason"`
	Logprobs           json.RawMessage `json:"logprobs"`
	Usage              *openAIUsage    `json:"usage"`
}

type streamDelta struct {
	Role             string                `json:"role"`
	Content          json.RawMessage       `json:"content"`
	ReasoningContent *string               `json:"reasoning_content"`
	Reasoning        *string               `json:"reasoning"`
	ReasoningText    *string               `json:"reasoning_text"`
	ReasoningDetails json.RawMessage       `json:"reasoning_details"`
	ReasoningOpaque  *string               `json:"reasoning_opaque"`
	Thinking         *string               `json:"thinking"`
	ToolCalls        []streamToolCallDelta `json:"tool_calls"`
	FunctionCall     *json.RawMessage      `json:"function_call"`
	Annotations      []streamAnnotation    `json:"annotations"`
}

type streamToolCallDelta struct {
	Index    *int                `json:"index"`
	ID       string              `json:"id"`
	Type     string              `json:"type"`
	Function streamFunctionDelta `json:"function"`
	Custom   streamCustomDelta   `json:"custom"`
}

type streamFunctionDelta struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type streamCustomDelta struct {
	Name  string `json:"name"`
	Input string `json:"input"`
}

type streamError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    any    `json:"code"`
}

type openAIUsage struct {
	PromptTokens            int                 `json:"prompt_tokens"`
	CompletionTokens        int                 `json:"completion_tokens"`
	TotalTokens             int                 `json:"total_tokens"`
	CachedTokens            *int                `json:"cached_tokens,omitempty"`
	PromptCacheHitTokens    *int                `json:"prompt_cache_hit_tokens"`
	PromptTokensDetails     *promptTokenDetails `json:"prompt_tokens_details"`
	CompletionTokensDetails *outputTokenDetails `json:"completion_tokens_details"`
	// ReasoningTokens is GitHub Copilot's top-level reasoning count, used when
	// completion_tokens_details does not report it.
	ReasoningTokens int      `json:"reasoning_tokens"`
	Cost            *float64 `json:"cost"`
	Currency        string   `json:"currency"`
	// OpenRouter BYOK accounting: cost is only OpenRouter's fee when is_byok
	// is true, and cost_details carries the upstream inference cost.
	IsBYOK      *bool          `json:"is_byok,omitempty"`
	CostDetails map[string]any `json:"cost_details,omitempty"`
}

type promptTokenDetails struct {
	CachedTokens     *int `json:"cached_tokens"`
	CacheWriteTokens *int `json:"cache_write_tokens"`
}

type outputTokenDetails struct {
	ReasoningTokens          int `json:"reasoning_tokens"`
	AcceptedPredictionTokens int `json:"accepted_prediction_tokens"`
	RejectedPredictionTokens int `json:"rejected_prediction_tokens"`
}

type streamAnnotation struct {
	Type        string             `json:"type"`
	URLCitation *streamURLCitation `json:"url_citation"`
}

type streamURLCitation struct {
	URL        string `json:"url"`
	Title      string `json:"title"`
	StartIndex int    `json:"start_index"`
	EndIndex   int    `json:"end_index"`
}

type completionStreamParser struct {
	writer           sigma.StreamWriter
	model            sigma.Model
	final            sigma.AssistantMessage
	started          bool
	text             *streamblocks.Text
	thinking         *streamblocks.Thinking
	reasoningField   string
	reasoningOpaque  string
	toolCalls        map[string]*streamblocks.ToolCall
	toolCallAliases  map[string]string
	toolCallIndexes  map[string]int
	providerIDKeys   map[string]struct{}
	customToolCalls  map[*streamblocks.ToolCall]*completionCustomToolCall
	grammarTools     map[string]string
	lastToolCallKey  string
	nextBlock        int
	usage            *sigma.Usage
	finishReason     sigma.StopReason
	rawFinishReason  string
	nativeReason     string
	responseID       string
	providerModel    string
	metadata         map[string]any
	sources          []map[string]any
	reasoningDetails reasoningDetails
	sawFinishReason  bool
	sawLegacyCall    bool
}

type completionCustomToolCall struct {
	closed bool
}

func parseCompletionsStream(ctx context.Context, r io.Reader, writer sigma.StreamWriter, model sigma.Model, grammarTools map[string]string, supportsFinishReason, classifiesEmptyNativeStops bool) (sigma.AssistantMessage, error) {
	parser := completionStreamParser{
		writer:          writer,
		model:           model,
		toolCalls:       make(map[string]*streamblocks.ToolCall),
		toolCallAliases: make(map[string]string),
		toolCallIndexes: make(map[string]int),
		providerIDKeys:  make(map[string]struct{}),
		customToolCalls: make(map[*streamblocks.ToolCall]*completionCustomToolCall),
		grammarTools:    grammarTools,
		final: sigma.AssistantMessage{
			Model:    model.ID,
			Provider: model.Provider,
		},
	}
	sawDone := false
	err := sse.Parse(ctx, r, func(event sse.Event) error {
		if event.Done {
			sawDone = true
			return sse.ErrStop
		}
		return parser.handleEvent(ctx, event)
	})
	if err != nil {
		return parser.finalize(ctx), err
	}
	if !parser.sawFinishReason && (supportsFinishReason || !sawDone) {
		return parser.finalize(ctx), errors.New("openai completions: stream ended without finish_reason")
	}
	if parser.finishReason == sigma.StopReasonUnknown {
		return parser.finalize(ctx), nativeFinishReasonError(model, parser.rawFinishReason, parser.nativeReason)
	}
	final := parser.finalize(ctx)
	if parser.sawLegacyCall {
		return final, completionsStreamProviderError(model, &streamError{Message: "Unsupported legacy function call"})
	}
	if final.StopReason == sigma.StopReasonToolCalls {
		final.StopReason, err = parser.toolFinishReason()
		return final, err
	}
	if classifiesEmptyNativeStops && parser.nativeReason != "" && emptyCompletionStop(final) {
		final.StopReason, err = openRouterEmptyStop(model, parser.nativeReason)
		return final, err
	}
	return final, nil
}

// OpenRouter can report a filter or generation failure as a normal stop.
// Preserve turns that produced visible output or a tool call.
func emptyCompletionStop(final sigma.AssistantMessage) bool {
	if final.StopReason != sigma.StopReasonEndTurn {
		return false
	}
	for _, block := range final.Content {
		if block.Type == sigma.ContentBlockToolCall || block.Type == sigma.ContentBlockText && strings.TrimSpace(block.Text) != "" {
			return false
		}
	}
	return true
}

func (p *completionStreamParser) handleEvent(ctx context.Context, event sse.Event) error {
	var chunk streamChunk
	data := providerText(event.Data)
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return fmt.Errorf("openai completions: decode stream chunk: %w", err)
	}
	if chunk.Error != nil {
		return completionsStreamProviderError(p.model, chunk.Error)
	}
	if chunk.Model != "" {
		p.providerModel = chunk.Model
	}
	if chunk.ID != "" {
		p.responseID = chunk.ID
	}
	for _, citation := range chunk.Citations {
		p.addSource(map[string]any{
			providerToolOptionTypeKey: "url",
			"url":                     citation,
			"id":                      fmt.Sprintf("citation_%d", len(p.sources)),
		})
	}
	if chunk.Usage != nil {
		usage := chunk.Usage.sigmaUsage()
		usage, _ = sigma.AccountUsage(p.model, usage, sigma.WithRawUsage(*chunk.Usage))
		p.usage = &usage
		p.captureCompletionTokenDetails(chunk.Usage.CompletionTokensDetails)
	}
	if len(chunk.Choices) == 0 {
		return nil
	}
	if err := p.emitStart(ctx); err != nil {
		return err
	}
	for _, choice := range chunk.Choices {
		if choice.Index != 0 {
			continue
		}
		if chunk.Usage == nil && choice.Usage != nil {
			usage := choice.Usage.sigmaUsage()
			usage, _ = sigma.AccountUsage(p.model, usage, sigma.WithRawUsage(*choice.Usage))
			p.usage = &usage
			p.captureCompletionTokenDetails(choice.Usage.CompletionTokensDetails)
		}
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			p.rawFinishReason = *choice.FinishReason
			if native, ok := choice.NativeFinishReason.(string); ok && native != "" {
				p.nativeReason = native
			}
			if err := providerFinishReasonError(p.model, *choice.FinishReason); err != nil {
				return err
			}
			p.sawFinishReason = true
			p.finishReason = stopReason(*choice.FinishReason)
		}
		if len(choice.Logprobs) > 0 && !bytes.Equal(bytes.TrimSpace(choice.Logprobs), []byte("null")) {
			var logprobs any
			if err := json.Unmarshal(choice.Logprobs, &logprobs); err == nil && logprobs != nil {
				p.appendLogprobs(logprobs)
			}
		}
		if err := p.handleDelta(ctx, choice.Delta); err != nil {
			return err
		}
	}
	return nil
}

func completionsStreamProviderError(model sigma.Model, err *streamError) *sigma.ProviderError {
	body, _ := json.Marshal(map[string]any{"error": err})
	cause := sigma.ErrProviderResponse
	if contextOverflowCause(body) != nil {
		cause = sigma.ErrContextOverflow
	}
	return sigma.NewProviderError(
		model.Provider,
		sigma.APIOpenAICompletions,
		model.ID,
		0,
		"",
		0,
		body,
		cause,
	)
}

func (p *completionStreamParser) handleDelta(ctx context.Context, delta streamDelta) error {
	if delta.FunctionCall != nil {
		p.sawLegacyCall = true
	}
	if reasoning, field, ok := firstReasoningDelta(delta); ok {
		if p.reasoningField == "" {
			p.reasoningField = field
		}
		if err := p.emitThinking(ctx, reasoning); err != nil {
			return err
		}
	}
	// GitHub Copilot's opaque reasoning state, one value per reasoning segment.
	// Like Copilot's own client, the latest is replayed with the reasoning
	// text; it can arrive without text, so it opens a thinking block to carry
	// it.
	if delta.ReasoningOpaque != nil && *delta.ReasoningOpaque != "" {
		p.reasoningOpaque = *delta.ReasoningOpaque
		if p.thinking == nil {
			if err := p.emitThinking(ctx, ""); err != nil {
				return err
			}
		}
	}
	if len(delta.ReasoningDetails) > 0 && !bytes.Equal(bytes.TrimSpace(delta.ReasoningDetails), []byte("null")) {
		details, err := parseReasoningDetails(delta.ReasoningDetails)
		if err != nil {
			return err
		}
		for _, detail := range details {
			p.reasoningDetails.add(detail)
		}
	}
	if len(delta.Content) > 0 {
		text, ok, err := streamContentText(delta.Content)
		if err != nil {
			return fmt.Errorf("openai completions: decode stream content: %w", err)
		}
		if ok {
			if err := p.emitText(ctx, text); err != nil {
				return err
			}
		}
	}
	for _, annotation := range delta.Annotations {
		if annotation.Type != "url_citation" || annotation.URLCitation == nil {
			continue
		}
		p.addSource(map[string]any{
			providerToolOptionTypeKey: "url",
			"url":                     annotation.URLCitation.URL,
			"title":                   annotation.URLCitation.Title,
			"startIndex":              annotation.URLCitation.StartIndex,
			"endIndex":                annotation.URLCitation.EndIndex,
		})
	}
	for _, toolCall := range delta.ToolCalls {
		key, err := p.toolCallKey(toolCall)
		if err != nil {
			return err
		}
		if err := p.emitToolCall(ctx, key, toolCall); err != nil {
			return err
		}
	}
	return nil
}

// firstReasoningDelta returns the first non-empty reasoning delta and the wire
// field that carried it.
func firstReasoningDelta(delta streamDelta) (string, string, bool) {
	for _, candidate := range []struct {
		field string
		value *string
	}{
		{reasoningFieldContent, delta.ReasoningContent},
		{reasoningFieldReasoning, delta.Reasoning},
		{reasoningFieldText, delta.ReasoningText},
		{"thinking", delta.Thinking},
	} {
		if candidate.value != nil && *candidate.value != "" {
			return *candidate.value, candidate.field, true
		}
	}
	return "", "", false
}

func (p *completionStreamParser) emitStart(ctx context.Context) error {
	if p.started {
		return nil
	}
	p.started = true
	return p.writer.Emit(ctx, sigma.Event{Kind: sigma.EventKindStart})
}

func (p *completionStreamParser) emitText(ctx context.Context, delta string) error {
	delta = providerText(delta)
	if delta == "" {
		return nil
	}
	if p.text == nil {
		p.text = &streamblocks.Text{ContentIndex: p.nextContentIndex()}
		if err := p.writer.Emit(ctx, sigma.Event{
			Kind:         sigma.EventKindTextStart,
			ContentIndex: intPtr(p.text.ContentIndex),
		}); err != nil {
			return err
		}
		p.text.Started = true
	}
	text := p.text.Append(delta)
	return p.writer.Emit(ctx, sigma.Event{
		Kind:         sigma.EventKindTextDelta,
		ContentIndex: intPtr(p.text.ContentIndex),
		DeltaText:    delta,
		Text:         text,
	})
}

func (p *completionStreamParser) emitThinking(ctx context.Context, delta string) error {
	delta = providerText(delta)
	if p.thinking == nil {
		p.thinking = &streamblocks.Thinking{ContentIndex: p.nextContentIndex()}
		if err := p.writer.Emit(ctx, sigma.Event{
			Kind:         sigma.EventKindThinkingStart,
			ContentIndex: intPtr(p.thinking.ContentIndex),
		}); err != nil {
			return err
		}
		p.thinking.Started = true
	}
	if delta == "" {
		return nil
	}
	thinking := p.thinking.Append(delta)
	return p.writer.Emit(ctx, sigma.Event{
		Kind:         sigma.EventKindThinkingDelta,
		ContentIndex: intPtr(p.thinking.ContentIndex),
		DeltaText:    delta,
		Thinking:     thinking,
	})
}

// toolCallKey resolves a delta to its tool call by stream index, then by
// provider id, so a call stays whole when providers send the index and the id
// on different deltas.
func (p *completionStreamParser) toolCallKey(delta streamToolCallDelta) (string, error) {
	var aliases []string
	if delta.Index != nil {
		aliases = append(aliases, fmt.Sprintf("index:%d", *delta.Index))
	}
	if delta.ID != "" {
		aliases = append(aliases, "id:"+delta.ID)
	}
	key := ""
	for _, alias := range aliases {
		if existing := p.toolCallAliases[alias]; existing != "" {
			if key != "" && key != existing {
				return "", p.conflictingToolCall()
			}
			key = existing
		}
	}
	if key == "" {
		// An index-less, id-less delta with no tool name is an argument
		// continuation of the most recent tool call (providers that send the
		// id only on the first delta). Anything else starts a new call.
		if len(aliases) == 0 && delta.Function.Name == "" && delta.Custom.Name == "" && p.lastToolCallKey != "" {
			return p.lastToolCallKey, nil
		}
		key = fmt.Sprintf("call:%d", len(p.toolCalls))
	}
	if delta.Index != nil {
		if index, ok := p.toolCallIndexes[key]; ok && index != *delta.Index {
			return "", p.conflictingToolCall()
		}
		p.toolCallIndexes[key] = *delta.Index
	}
	for _, alias := range aliases {
		p.toolCallAliases[alias] = key
	}
	return key, nil
}

func (p *completionStreamParser) conflictingToolCall() error {
	return completionsStreamProviderError(p.model, &streamError{Message: "Conflicting tool call ID and stream index"})
}

func (p *completionStreamParser) emitToolCall(ctx context.Context, key string, delta streamToolCallDelta) error {
	if delta.Type == "custom" || delta.Custom.Name != "" || delta.Custom.Input != "" {
		return p.emitCustomToolCall(ctx, key, delta)
	}
	state := p.toolCalls[key]
	if state == nil {
		state = &streamblocks.ToolCall{ContentIndex: p.nextContentIndex()}
		p.toolCalls[key] = state
	}
	p.lastToolCallKey = key
	if state.ID() == "" && delta.ID == "" && delta.Function.Name != "" {
		state.SetID("call_" + rand.Text())
	}
	p.setToolCallIdentity(key, state, delta.ID, delta.Function.Name)
	state.AppendArguments(delta.Function.Arguments)

	partial := state.Partial(delta.Function.Arguments, streamblocks.ToolPartialArgumentsText)
	if !state.Started {
		if err := p.writer.Emit(ctx, sigma.Event{
			Kind:            sigma.EventKindToolCallStart,
			ContentIndex:    intPtr(state.ContentIndex),
			PartialToolCall: partial,
		}); err != nil {
			return err
		}
		state.Started = true
	}
	return p.writer.Emit(ctx, sigma.Event{
		Kind:            sigma.EventKindToolCallDelta,
		ContentIndex:    intPtr(state.ContentIndex),
		PartialToolCall: partial,
	})
}

func (p *completionStreamParser) emitCustomToolCall(ctx context.Context, key string, delta streamToolCallDelta) error {
	state := p.toolCalls[key]
	name := delta.Custom.Name
	if state != nil && state.Name() != "" {
		name = state.Name()
	}
	property, ok := p.grammarTools[name]
	if !ok {
		return fmt.Errorf("openai completions: custom tool %q was not requested as a grammar tool", name)
	}
	argumentsDelta := ""
	if state == nil {
		state = &streamblocks.ToolCall{ContentIndex: p.nextContentIndex()}
		p.toolCalls[key] = state
		p.customToolCalls[state] = &completionCustomToolCall{}
		propertyJSON, err := json.Marshal(property)
		if err != nil {
			return fmt.Errorf("openai completions: encode grammar tool property: %w", err)
		}
		argumentsDelta = "{" + string(propertyJSON) + ":\""
		state.AppendArguments(argumentsDelta)
	}
	p.lastToolCallKey = key
	if state.ID() == "" && delta.ID == "" && delta.Custom.Name != "" {
		state.SetID("call_" + rand.Text())
	}
	p.setToolCallIdentity(key, state, delta.ID, name)
	input, err := grammarToolInputDelta(delta.Custom.Input)
	if err != nil {
		return err
	}
	state.AppendArguments(input)
	argumentsDelta += input

	partial := state.Partial(argumentsDelta, streamblocks.ToolPartialArgumentsText)
	if !state.Started {
		if err := p.writer.Emit(ctx, sigma.Event{
			Kind:            sigma.EventKindToolCallStart,
			ContentIndex:    intPtr(state.ContentIndex),
			PartialToolCall: partial,
		}); err != nil {
			return err
		}
		state.Started = true
	}
	return p.writer.Emit(ctx, sigma.Event{
		Kind:            sigma.EventKindToolCallDelta,
		ContentIndex:    intPtr(state.ContentIndex),
		PartialToolCall: partial,
	})
}

func (p *completionStreamParser) setToolCallIdentity(key string, state *streamblocks.ToolCall, id string, name string) {
	if id != "" {
		if _, ok := p.providerIDKeys[key]; !ok {
			state.SetID(id)
			p.providerIDKeys[key] = struct{}{}
		}
	}
	if state.Name() == "" {
		state.SetName(name)
	}
}

func grammarToolInputDelta(input string) (string, error) {
	encoded, err := json.Marshal(input)
	if err != nil {
		return "", fmt.Errorf("openai completions: encode grammar tool input: %w", err)
	}
	return string(encoded[1 : len(encoded)-1]), nil
}

func (p *completionStreamParser) finalize(ctx context.Context) sigma.AssistantMessage {
	contentByIndex := make(map[int]sigma.ContentBlock)
	if p.text != nil {
		contentByIndex[p.text.ContentIndex] = sigma.Text(p.text.String())
		if !p.text.Closed {
			_ = p.writer.Emit(ctx, sigma.Event{
				Kind:         sigma.EventKindTextEnd,
				ContentIndex: intPtr(p.text.ContentIndex),
				Text:         p.text.String(),
			})
			p.text.Closed = true
		}
	}
	if p.thinking != nil {
		thinking := sigma.Thinking(p.thinking.String(), "")
		if replayableReasoningField(p.reasoningField) {
			thinking.ProviderMetadata = map[string]any{providerMetadataReasoningField: p.reasoningField}
		}
		thinking.ProviderSignature = p.reasoningOpaque
		contentByIndex[p.thinking.ContentIndex] = thinking
		if !p.thinking.Closed {
			_ = p.writer.Emit(ctx, sigma.Event{
				Kind:         sigma.EventKindThinkingEnd,
				ContentIndex: intPtr(p.thinking.ContentIndex),
				Thinking:     p.thinking.String(),
			})
			p.thinking.Closed = true
		}
	}
	reasoningDetails := p.reasoningDetails.all()
	idlessDetails, detailsByID := partitionReasoningDetails(reasoningDetails)
	for position, state := range p.sortedToolCalls() {
		if custom := p.customToolCalls[state]; custom != nil && !custom.closed {
			state.AppendArguments("\"}")
			partial := state.Partial("\"}", streamblocks.ToolPartialArgumentsText)
			_ = p.writer.Emit(ctx, sigma.Event{
				Kind:            sigma.EventKindToolCallDelta,
				ContentIndex:    intPtr(state.ContentIndex),
				PartialToolCall: partial,
			})
			custom.closed = true
		}
		details := detailsByID[state.ID()]
		// Details without an id cannot be correlated to a specific call;
		// attach them once, to the first tool call, so replay does not send
		// duplicate copies for every parallel call.
		if position == 0 && len(idlessDetails) > 0 {
			details = append(idlessDetails, details...)
		}
		if len(details) > 0 {
			if state.ProviderMetadata == nil {
				state.ProviderMetadata = make(map[string]any)
			}
			state.ProviderMetadata["reasoning_details"] = validatedReasoningDetails(details)
		}
		call := state.ToolCall()
		block := sigma.ToolCallBlock(call.ID, call.Name, call.Arguments)
		block.ProviderSignature = call.ProviderSignature
		block.ProviderMetadata = call.ProviderMetadata
		contentByIndex[state.ContentIndex] = block
		if !state.Closed {
			_ = p.writer.Emit(ctx, sigma.Event{
				Kind:         sigma.EventKindToolCallEnd,
				ContentIndex: intPtr(state.ContentIndex),
				ToolCall:     &call,
			})
			state.Closed = true
		}
	}

	if len(contentByIndex) > 0 {
		indexes := make([]int, 0, len(contentByIndex))
		for index := range contentByIndex {
			indexes = append(indexes, index)
		}
		sort.Ints(indexes)
		p.final.Content = make([]sigma.ContentBlock, 0, len(indexes))
		for _, index := range indexes {
			p.final.Content = append(p.final.Content, contentByIndex[index])
		}
	}
	if len(reasoningDetails) > 0 && len(p.final.Content) > 0 {
		first := p.final.Content[0].Clone()
		if first.ProviderMetadata == nil {
			first.ProviderMetadata = make(map[string]any)
		}
		first.ProviderMetadata[orderedReasoningDetailsMetadataKey] = validatedReasoningDetails(reasoningDetails)
		p.final.Content[0] = first
	}
	if p.finishReason != "" {
		p.final.StopReason = p.finishReason
	} else if len(p.toolCalls) > 0 {
		p.final.StopReason = sigma.StopReasonToolCalls
	} else {
		p.final.StopReason = sigma.StopReasonEndTurn
	}
	if p.usage != nil {
		usage, cost := sigma.AccountUsage(p.model, *p.usage)
		p.final.Usage = &usage
		p.final.Cost = &cost
	}
	p.final.ProviderMetadata = p.responseMetadata()
	return p.final
}

func partitionReasoningDetails(details []any) (idless []any, byID map[string][]any) {
	for _, detail := range details {
		typed, _ := detail.(map[string]any)
		id, _ := typed["id"].(string)
		if id == "" {
			idless = append(idless, detail)
			continue
		}
		if byID == nil {
			byID = make(map[string][]any)
		}
		byID[id] = append(byID[id], detail)
	}
	return idless, byID
}

func (p *completionStreamParser) nextContentIndex() int {
	index := p.nextBlock
	p.nextBlock++
	return index
}

func (p *completionStreamParser) sortedToolCalls() []*streamblocks.ToolCall {
	states := make([]*streamblocks.ToolCall, 0, len(p.toolCalls))
	for _, state := range p.toolCalls {
		states = append(states, state)
	}
	sort.Slice(states, func(i, j int) bool {
		return states[i].ContentIndex < states[j].ContentIndex
	})
	return states
}

func (u openAIUsage) sigmaUsage() sigma.Usage {
	usage := sigma.Usage{
		InputTokens:  u.PromptTokens,
		OutputTokens: u.CompletionTokens,
		TotalTokens:  u.TotalTokens,
	}
	if u.PromptTokensDetails != nil {
		if u.PromptTokensDetails.CachedTokens != nil {
			usage.CacheReadInputTokens = *u.PromptTokensDetails.CachedTokens
		}
		if u.PromptTokensDetails.CacheWriteTokens != nil {
			usage.CacheWriteInputTokens = *u.PromptTokensDetails.CacheWriteTokens
		}
	}
	if usage.CacheReadInputTokens == 0 && u.PromptCacheHitTokens != nil {
		usage.CacheReadInputTokens = *u.PromptCacheHitTokens
	}
	if usage.CacheReadInputTokens == 0 && u.CachedTokens != nil {
		usage.CacheReadInputTokens = *u.CachedTokens
	}
	if usage.CacheReadInputTokens > 0 || usage.CacheWriteInputTokens > 0 {
		usage.InputTokens = max(0, u.PromptTokens-usage.CacheReadInputTokens-usage.CacheWriteInputTokens)
	}
	if u.CompletionTokensDetails != nil {
		usage.ThinkingTokens = u.CompletionTokensDetails.ReasoningTokens
	}
	if usage.ThinkingTokens == 0 {
		usage.ThinkingTokens = u.ReasoningTokens
	}
	return usage
}

func (p *completionStreamParser) setMetadata(key string, value any) {
	if p.metadata == nil {
		p.metadata = make(map[string]any)
	}
	p.metadata[key] = value
}

func (p *completionStreamParser) appendLogprobs(value any) {
	next, ok := value.(map[string]any)
	if !ok {
		p.setMetadata("logprobs", value)
		return
	}
	if p.metadata == nil {
		p.metadata = make(map[string]any)
	}
	current, _ := p.metadata["logprobs"].(map[string]any)
	if current == nil {
		p.metadata["logprobs"] = copyAnyMap(next)
		return
	}
	for key, nextValue := range next {
		currentSlice, currentOK := current[key].([]any)
		nextSlice, nextOK := nextValue.([]any)
		if currentOK && nextOK {
			current[key] = append(currentSlice, nextSlice...)
			continue
		}
		current[key] = nextValue
	}
}

func (p *completionStreamParser) captureCompletionTokenDetails(details *outputTokenDetails) {
	if details == nil {
		return
	}
	if tokens := details.AcceptedPredictionTokens; tokens > 0 {
		p.setMetadata("acceptedPredictionTokens", tokens)
	}
	if tokens := details.RejectedPredictionTokens; tokens > 0 {
		p.setMetadata("rejectedPredictionTokens", tokens)
	}
}

func (p *completionStreamParser) addSource(source map[string]any) {
	if len(source) == 0 {
		return
	}
	p.sources = append(p.sources, source)
}

func (p *completionStreamParser) responseMetadata() map[string]any {
	size := len(p.metadata)
	if p.responseID != "" {
		size++
	}
	if p.providerModel != "" && p.providerModel != string(p.model.ID) {
		size++
	}
	if p.rawFinishReason != "" {
		size++
	}
	if p.nativeReason != "" && p.nativeReason != p.rawFinishReason {
		size++
	}
	if len(p.sources) > 0 {
		size++
	}
	if size == 0 {
		return nil
	}

	metadata := make(map[string]any, size)
	for key, value := range p.metadata {
		metadata[key] = value
	}
	if p.responseID != "" {
		metadata["id"] = p.responseID
	}
	if p.providerModel != "" && p.providerModel != string(p.model.ID) {
		metadata["model"] = p.providerModel
	}
	if p.rawFinishReason != "" {
		metadata["finish_reason"] = p.rawFinishReason
	}
	if p.nativeReason != "" && p.nativeReason != p.rawFinishReason {
		metadata["native_finish_reason"] = p.nativeReason
	}
	if len(p.sources) > 0 {
		sources := make([]map[string]any, len(p.sources))
		copy(sources, p.sources)
		metadata["sources"] = sources
	}
	return metadata
}

func streamContentText(raw json.RawMessage) (string, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false, nil
	}

	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		return text, true, nil
	}

	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(trimmed, &parts); err != nil {
		return "", false, err
	}

	var builder strings.Builder
	found := false
	for _, part := range parts {
		if part.Type != "" && part.Type != "text" {
			continue
		}
		found = true
		builder.WriteString(part.Text)
	}
	return builder.String(), found, nil
}

// Some compatible servers end a plain answer with tool_calls. Recover only
// when the stream contains visible text and no invocation data.
func (p *completionStreamParser) toolFinishReason() (sigma.StopReason, error) {
	if len(p.toolCalls) == 0 {
		if p.rawFinishReason == "tool_calls" && p.text != nil && strings.TrimSpace(p.text.String()) != "" {
			return sigma.StopReasonEndTurn, nil
		}
		return sigma.StopReasonError, completionsStreamProviderError(p.model, &streamError{Message: "Tool call finish reason without a supported tool call"})
	}
	for _, call := range p.toolCalls {
		if strings.TrimSpace(call.Name()) == "" || strings.TrimSpace(call.ID()) == "" {
			return sigma.StopReasonError, completionsStreamProviderError(p.model, &streamError{Message: "Incomplete tool call identity"})
		}
	}
	return sigma.StopReasonToolCalls, nil
}

func stopReason(reason string) sigma.StopReason {
	switch reason {
	case "stop", "end":
		return sigma.StopReasonEndTurn
	case "length":
		return sigma.StopReasonMaxTokens
	case "tool_calls", "function_call":
		return sigma.StopReasonToolCalls
	case "content_filter":
		return sigma.StopReasonContentFilter
	default:
		return sigma.StopReasonUnknown
	}
}

// openRouterEmptyStop classifies the upstream reason when OpenRouter reports
// a normal stop without visible output. Unknown native reasons stay successful.
func openRouterEmptyStop(model sigma.Model, native string) (sigma.StopReason, error) {
	reason := strings.ToLower(native)
	switch reason {
	case "safety", "recitation", "language", "blocklist", "prohibited_content", "spii",
		"image_safety", "image_prohibited_content", "image_recitation", "refusal",
		"guardrail_intervened", "content_filter":
		return sigma.StopReasonContentFilter, nil
	case "length", "max_tokens":
		return sigma.StopReasonMaxTokens, nil
	case "model_context_window_exceeded":
		return sigma.StopReasonError, nativeFinishReasonError(model, reason, native)
	case "malformed_response", "malformed_function_call", "unexpected_tool_call",
		"too_many_tool_calls", "missing_thought_signature", "other", "finish_reason_unspecified",
		"image_other", "no_image", "error", "insufficient_system_resource":
		return sigma.StopReasonError, completionsStreamProviderError(model, &streamError{
			Message: "Provider returned an empty response (native_finish_reason: " + native + ")",
		})
	default:
		return sigma.StopReasonEndTurn, nil
	}
}

func providerFinishReasonError(model sigma.Model, reason string) error {
	switch reason {
	case "network_error", "model_context_window_exceeded":
		return finishReasonError(model, reason)
	default:
		return nil
	}
}

func finishReasonError(model sigma.Model, reason string) error {
	return nativeFinishReasonError(model, reason, "")
}

// nativeFinishReasonError appends a differing native finish reason to the
// message, keeping the "Provider finish_reason:" prefix classification matches.
func nativeFinishReasonError(model sigma.Model, reason string, nativeReason string) error {
	message := "Provider finish_reason: " + reason
	if nativeReason != "" && nativeReason != reason {
		message += " (native_finish_reason: " + nativeReason + ")"
	}
	return completionsStreamProviderError(model, &streamError{
		Message: message,
		Type:    reason,
		Code:    reason,
	})
}

func intPtr(value int) *int {
	return &value
}
