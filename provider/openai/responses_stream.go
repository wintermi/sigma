// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/providertext"
	"github.com/wintermi/sigma/internal/sse"
	"github.com/wintermi/sigma/internal/streamblocks"
)

type responsesEvent struct {
	Type         string               `json:"type"`
	ResponseID   string               `json:"response_id"`
	Model        string               `json:"model"`
	ItemID       string               `json:"item_id"`
	OutputIndex  int                  `json:"-"`
	RawOutput    *int                 `json:"output_index"`
	ContentIndex int                  `json:"content_index"`
	SummaryIndex int                  `json:"summary_index"`
	Delta        string               `json:"delta"`
	Text         string               `json:"text"`
	Refusal      string               `json:"refusal"`
	Input        string               `json:"input"`
	Arguments    string               `json:"arguments"`
	B64JSON      string               `json:"b64_json"`
	PartialImage string               `json:"partial_image_b64"`
	ImageURL     string               `json:"image_url"`
	Item         responsesOutputItem  `json:"item"`
	Part         responsesContentPart `json:"part"`
	Response     responsesResponse    `json:"response"`
	Error        *responsesError      `json:"error"`
	Code         any                  `json:"code"`
	Message      string               `json:"message"`
	Sequence     int                  `json:"sequence_number"`
}

type responsesResponse struct {
	Store             *bool                 `json:"store"`
	ID                string                `json:"id"`
	Model             string                `json:"model"`
	Status            string                `json:"status"`
	EndTurn           *bool                 `json:"end_turn"`
	ServiceTier       string                `json:"service_tier"`
	Output            []responsesOutputItem `json:"output"`
	Usage             *responsesUsage       `json:"usage"`
	Error             *responsesError       `json:"error"`
	IncompleteDetails *incompleteDetails    `json:"incomplete_details"`
	// InputTransformations is decoded leniently: older servers and proxies
	// omit it, and Codex tolerates malformed entries.
	InputTransformations json.RawMessage `json:"input_transformations"`
}

type responsesOutputItem struct {
	ID               string                 `json:"id"`
	Type             string                 `json:"type"`
	Role             string                 `json:"role"`
	Phase            string                 `json:"phase"`
	Status           string                 `json:"status"`
	Content          []responsesContentPart `json:"content"`
	Summary          []responsesSummaryPart `json:"summary"`
	CallID           string                 `json:"call_id"`
	Name             string                 `json:"name"`
	Namespace        string                 `json:"namespace"`
	Input            string                 `json:"input"`
	Arguments        string                 `json:"arguments"`
	Result           string                 `json:"result"`
	B64JSON          string                 `json:"b64_json"`
	ImageURL         string                 `json:"image_url"`
	EncryptedContent string                 `json:"encrypted_content"`
	Signature        string                 `json:"signature"`
}

type responsesContentPart struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Text      string `json:"text"`
	Refusal   string `json:"refusal"`
	Signature string `json:"signature"`
}

type responsesSummaryPart struct {
	Type      string `json:"type"`
	Text      string `json:"text"`
	Signature string `json:"signature"`
}

type responsesUsage struct {
	InputTokens         int                          `json:"input_tokens"`
	OutputTokens        int                          `json:"output_tokens"`
	TotalTokens         int                          `json:"total_tokens"`
	InputTokensDetails  *responsesInputTokenDetails  `json:"input_tokens_details"`
	OutputTokensDetails *responsesOutputTokenDetails `json:"output_tokens_details"`
	Cost                *float64                     `json:"cost"`
	Currency            string                       `json:"currency"`
}

type responsesInputTokenDetails struct {
	CachedTokens     int  `json:"cached_tokens"`
	CacheWriteTokens *int `json:"cache_write_tokens,omitempty"`
}

type responsesOutputTokenDetails struct {
	ReasoningTokens int `json:"reasoning_tokens"`
}

type responsesError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    any    `json:"code"`
}

type incompleteDetails struct {
	Reason string `json:"reason"`
}

const responsesStreamMaxRetainedBuf = 64 << 10

type responsesStreamParser struct {
	buf []byte
	// reasoningRemovals are replayed reasoning items the API withheld from
	// the model, reported in input_transformations.
	reasoningRemovals   []any
	writer              sigma.StreamWriter
	model               sigma.Model
	options             responsesStreamOptions
	final               sigma.AssistantMessage
	started             bool
	nextBlock           int
	text                map[int]*responsesTextState
	messagePhases       map[int]string
	thinking            map[int]*responsesThinkingState
	images              map[int]*responsesImageState
	toolCalls           map[int]*streamblocks.ToolCall
	customToolCalls     map[int]*responsesCustomToolCall
	toolItemIDs         map[int]string
	addedOutputItems    int
	currentOutput       int
	outputItemIndexes   map[string]int
	responseID          string
	providerModel       string
	responseServiceTier string
	terminalStatus      string
	incompleteReason    string
	terminalEndTurn     *bool
	usage               *sigma.Usage
	stopReason          sigma.StopReason
	terminalResponse    bool
}

type responsesStreamOptions struct {
	storedItems                 bool
	requestServiceTier          string
	applyServiceTierCosts       bool
	useCodexServiceTierFallback bool
	codexTerminalSignals        bool
	grammarToolInputProperties  map[string]string
	// providerThinkingLevel is the effort sent as a configuration_update item,
	// recorded on the final message for replay.
	providerThinkingLevel string
}

type responsesCustomToolCall struct {
	property string
	// input accumulates the streamed input; deltas are appended without
	// rebuilding what came before.
	input   strings.Builder
	started bool
	closed  bool
}

type responsesTextState struct {
	streamblocks.Text
	parts     map[int]*strings.Builder
	lastPart  int
	itemID    string
	partID    string
	signature string
	phase     string
}

// assemble retains one public block while ordering independent wire parts.
func (s *responsesTextState) assemble() string {
	indexes := make([]int, 0, len(s.parts))
	for index := range s.parts {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	var text strings.Builder
	for _, index := range indexes {
		text.WriteString(s.parts[index].String())
	}
	if len(indexes) > 0 {
		s.lastPart = indexes[len(indexes)-1]
	} else {
		s.lastPart = -1
	}
	s.Set(text.String())
	return s.String()
}

type responsesThinkingState struct {
	streamblocks.Thinking
	itemID string
	// partStreamed reports that the current summary part arrived as deltas,
	// so its done event repeats text already held.
	partStreamed bool
}

type responsesImageState struct {
	ContentIndex int
	itemID       string
	status       string
	image        sigma.ContentBlock
	Started      bool
	Closed       bool
}

func parseResponsesStream(ctx context.Context, r io.Reader, writer sigma.StreamWriter, model sigma.Model, opts responsesStreamOptions) (sigma.AssistantMessage, error) {
	parser := newResponsesStreamParser(writer, model, opts)
	err := sse.Parse(ctx, r, func(event sse.Event) error {
		if event.Done {
			return sse.ErrStop
		}
		return parser.handleSSEEvent(ctx, event)
	})
	if errors.Is(err, sse.ErrStop) {
		if !parser.terminalResponse {
			return parser.finalize(ctx), fmt.Errorf("openai responses: stream ended before terminal response event")
		}
		return parser.finalize(ctx), nil
	}
	if err != nil {
		return parser.finalize(ctx), err
	}
	if !parser.terminalResponse {
		return parser.finalize(ctx), fmt.Errorf("openai responses: stream ended before terminal response event")
	}
	return parser.finalize(ctx), nil
}

func parseResponsesObject(ctx context.Context, response responsesResponse, model sigma.Model, opts responsesStreamOptions) (sigma.AssistantMessage, error) {
	parser := newResponsesStreamParser(nil, model, opts)
	switch response.Status {
	case "completed":
		parser.terminalResponse = true
		parser.captureTerminalResponse(&response)
		return parser.finalize(ctx), nil
	case "incomplete":
		parser.terminalResponse = true
		parser.captureTerminalResponse(&response)
		final := parser.finalize(ctx)
		if response.Error != nil {
			return final, openAIResponsesStreamProviderError(model, response.Error)
		}
		if parser.stopReason == "" || parser.stopReason == sigma.StopReasonUnknown {
			return final, openAIResponsesIncompleteError(model, parser.incompleteReason)
		}
		return final, nil
	case "failed":
		parser.terminalResponse = true
		parser.terminalStatus = response.Status
		parser.captureResponse(&response)
		final := parser.finalize(ctx)
		if response.Error != nil {
			return final, openAIResponsesStreamProviderError(model, response.Error)
		}
		return final, fmt.Errorf("openai responses: response ended with status %q", response.Status)
	default:
		return parser.finalize(ctx), fmt.Errorf("openai responses: cannot convert status %q", response.Status)
	}
}

func newResponsesStreamParser(writer sigma.StreamWriter, model sigma.Model, opts responsesStreamOptions) *responsesStreamParser {
	return &responsesStreamParser{
		writer:          writer,
		model:           model,
		options:         opts,
		text:            make(map[int]*responsesTextState),
		messagePhases:   make(map[int]string),
		thinking:        make(map[int]*responsesThinkingState),
		images:          make(map[int]*responsesImageState),
		toolCalls:       make(map[int]*streamblocks.ToolCall),
		customToolCalls: make(map[int]*responsesCustomToolCall),
		toolItemIDs:     make(map[int]string),
		final: sigma.AssistantMessage{
			Model:                 model.ID,
			Provider:              model.Provider,
			ProviderThinkingLevel: opts.providerThinkingLevel,
		},
	}
}

func (p *responsesStreamParser) handleSSEEvent(ctx context.Context, event sse.Event) error {
	completed, err := p.handleEventData(ctx, event.Event, event.Data)
	if err != nil {
		return err
	}
	if completed {
		return sse.ErrStop
	}
	return nil
}

func (p *responsesStreamParser) handleEventData(ctx context.Context, eventName string, data string) (bool, error) {
	data = providerText(data)
	var raw []byte
	if len(data) <= responsesStreamMaxRetainedBuf {
		p.buf = append(p.buf[:0], data...)
		raw = p.buf
	} else {
		raw = []byte(data)
	}
	return p.handleEventBytes(ctx, eventName, raw)
}

func (p *responsesStreamParser) handleEventBytes(ctx context.Context, eventName string, data []byte) (bool, error) {
	var parsed responsesEvent
	data = providerTextBytes(data)
	if err := json.Unmarshal(data, &parsed); err != nil {
		return false, fmt.Errorf("openai responses: decode stream event: %w", err)
	}
	if parsed.Type == "" {
		parsed.Type = eventName
	}
	if parsed.Type == "response.done" && p.options.codexTerminalSignals {
		parsed.Type = codexDoneEventType(parsed.Response.Status)
	}
	parsed.OutputIndex = p.outputIndex(&parsed)
	p.captureEventMetadata(&parsed)
	switch parsed.Type {
	case "response.created", "response.in_progress":
		p.captureResponse(&parsed.Response)
		return false, p.emitStart(ctx)
	case "response.completed":
		p.terminalResponse = true
		p.captureTerminalResponse(&parsed.Response)
		return true, p.emitStart(ctx)
	case "response.done":
		// Only Codex ends a stream with response.done; it is mapped above.
		return false, nil
	case "response.incomplete":
		p.terminalResponse = true
		p.captureTerminalResponse(&parsed.Response)
		if parsed.Response.Error != nil {
			return false, openAIResponsesStreamProviderError(p.model, parsed.Response.Error)
		}
		if p.stopReason == "" || p.stopReason == sigma.StopReasonUnknown {
			return false, openAIResponsesIncompleteError(p.model, p.incompleteReason)
		}
		return true, p.emitStart(ctx)
	case "response.failed":
		p.terminalResponse = true
		p.terminalStatus = parsed.Response.Status
		p.captureResponse(&parsed.Response)
		if parsed.Response.Error != nil {
			return false, openAIResponsesStreamProviderError(p.model, parsed.Response.Error)
		}
		return false, fmt.Errorf("openai responses: stream ended with status %q", parsed.Response.Status)
	case "error":
		if parsed.Error != nil {
			return false, openAIResponsesStreamProviderError(p.model, parsed.Error)
		}
		if parsed.Code != nil || parsed.Message != "" {
			return false, openAIResponsesStreamProviderError(p.model, &responsesError{Code: parsed.Code, Message: parsed.Message})
		}
		return false, fmt.Errorf("openai responses: stream error")
	case "response.output_item.added":
		if err := p.emitStart(ctx); err != nil {
			return false, err
		}
		return false, p.handleOutputItemAdded(ctx, &parsed)
	case "response.output_item.done":
		return false, p.finishOutputItem(ctx, parsed.OutputIndex, &parsed.Item)
	case "response.output_text.delta":
		if err := p.emitStart(ctx); err != nil {
			return false, err
		}
		return false, p.emitText(ctx, parsed.OutputIndex, parsed.ContentIndex, parsed.ItemID, "", parsed.Delta)
	case "response.refusal.delta":
		if err := p.emitStart(ctx); err != nil {
			return false, err
		}
		return false, p.emitText(ctx, parsed.OutputIndex, parsed.ContentIndex, parsed.ItemID, "", parsed.Delta)
	case "response.output_text.done":
		p.finishText(parsed.OutputIndex, parsed.ContentIndex, parsed.ItemID, parsed.Text)
		return false, nil
	case "response.refusal.done":
		p.finishText(parsed.OutputIndex, parsed.ContentIndex, parsed.ItemID, parsed.Refusal)
		return false, nil
	case "response.content_part.added", "response.content_part.done":
		if parsed.Part.Type == "output_text" || parsed.Part.Type == "refusal" {
			p.finishText(parsed.OutputIndex, parsed.ContentIndex, parsed.ItemID, firstNonEmpty(parsed.Part.Text, parsed.Part.Refusal))
		}
		return false, nil
	case "response.reasoning_summary_text.delta":
		if err := p.emitStart(ctx); err != nil {
			return false, err
		}
		p.thinkingState(parsed.OutputIndex).partStreamed = true
		return false, p.emitThinking(ctx, parsed.OutputIndex, parsed.ItemID, parsed.Delta)
	case "response.reasoning_text.delta":
		if err := p.emitStart(ctx); err != nil {
			return false, err
		}
		return false, p.emitThinking(ctx, parsed.OutputIndex, parsed.ItemID, parsed.Delta)
	case "response.reasoning_summary_text.done":
		p.finishThinking(parsed.OutputIndex, parsed.ItemID, parsed.Text)
		return false, nil
	case "response.reasoning_summary_part.done":
		state := p.thinking[parsed.OutputIndex]
		if state == nil {
			return false, nil
		}
		state.partStreamed = false
		if !state.Started || state.String() == "" {
			return false, nil
		}
		return false, p.emitThinking(ctx, parsed.OutputIndex, parsed.ItemID, "\n\n")
	case "response.function_call_arguments.delta":
		if err := p.emitStart(ctx); err != nil {
			return false, err
		}
		return false, p.emitToolCall(ctx, parsed.OutputIndex, streamToolCallDelta{
			Function: streamFunctionDelta{
				Arguments: parsed.Delta,
			},
		})
	case "response.function_call_arguments.done":
		state := p.toolCallState(parsed.OutputIndex)
		if parsed.Arguments != "" {
			state.SetArguments(parsed.Arguments)
		}
		return false, nil
	case "response.custom_tool_call_input.delta":
		if err := p.emitStart(ctx); err != nil {
			return false, err
		}
		return false, p.emitCustomToolCallInput(ctx, parsed.OutputIndex, parsed.Delta, false, false)
	case "response.custom_tool_call_input.done":
		input := parsed.Input
		if input == "" {
			if custom := p.customToolCalls[parsed.OutputIndex]; custom != nil {
				input = custom.input.String()
			}
		}
		return false, p.emitCustomToolCallInput(ctx, parsed.OutputIndex, input, true, true)
	case "response.image_generation_call.partial_image":
		if err := p.emitStart(ctx); err != nil {
			return false, err
		}
		return false, p.emitImage(ctx, parsed.OutputIndex, parsed.ItemID, firstNonEmpty(parsed.PartialImage, parsed.B64JSON, parsed.Delta, parsed.ImageURL), true)
	default:
		// The Responses API emits lifecycle, content-part, refusal, and tool
		// progress events that carry no additional public sigma content.
		return false, nil
	}
}

// codexDoneEventType maps a Codex response.done to the terminal event its
// status implies, because Codex sends response.done for failed, cancelled, and
// incomplete responses as well as completed ones.
func codexDoneEventType(status string) string {
	switch status {
	case "failed", "cancelled":
		return "response.failed"
	case "incomplete":
		return "response.incomplete"
	default:
		return "response.completed"
	}
}

func openAIResponsesStreamProviderError(model sigma.Model, err *responsesError) *sigma.ProviderError {
	body, _ := json.Marshal(map[string]any{"error": err})
	cause := sigma.ErrProviderResponse
	if contextOverflowCause(body) != nil {
		cause = sigma.ErrContextOverflow
	}
	api := model.API
	if api == "" {
		api = sigma.APIOpenAIResponses
	}
	return sigma.NewProviderError(
		model.Provider,
		api,
		model.ID,
		0,
		"",
		0,
		body,
		cause,
	)
}

func openAIResponsesIncompleteError(model sigma.Model, reason string) *sigma.ProviderError {
	message := "response incomplete without a provider reason"
	if reason != "" {
		message = "response incomplete: " + reason
	}
	return openAIResponsesStreamProviderError(model, &responsesError{
		Code:    "response_incomplete",
		Message: message,
	})
}

// outputIndex resolves the output slot of an event. Servers such as llama.cpp
// omit output_index: their items take sequential slots in the order they are
// added, matching the terminal output array, and later events belong to the
// item they name or else to the most recently added item.
func (p *responsesStreamParser) outputIndex(event *responsesEvent) int {
	index := p.currentOutput
	itemID := firstNonEmpty(event.ItemID, event.Item.ID)
	switch {
	case event.RawOutput != nil:
		index = *event.RawOutput
	case event.Type == "response.output_item.added":
		index = p.addedOutputItems
	default:
		if mapped, ok := p.outputItemIndexes[itemID]; ok && itemID != "" {
			index = mapped
		}
	}
	if event.Type == "response.output_item.added" {
		p.addedOutputItems++
		p.currentOutput = index
		if itemID != "" {
			if p.outputItemIndexes == nil {
				p.outputItemIndexes = make(map[string]int)
			}
			p.outputItemIndexes[itemID] = index
		}
	}
	return index
}

func (p *responsesStreamParser) captureEventMetadata(event *responsesEvent) {
	if event.ResponseID != "" {
		p.responseID = event.ResponseID
	}
	if event.Model != "" {
		p.providerModel = event.Model
	}
}

func (p *responsesStreamParser) captureResponse(response *responsesResponse) {
	if response.Store != nil && !*response.Store {
		p.options.storedItems = false
	}
	if response.ID != "" {
		p.responseID = response.ID
	}
	if response.Model != "" {
		p.providerModel = response.Model
	}
	if response.ServiceTier != "" {
		p.responseServiceTier = response.ServiceTier
	}
	if response.Usage != nil {
		usage := response.Usage.sigmaUsage()
		usage, _ = sigma.AccountUsage(p.model, usage, sigma.WithRawUsage(*response.Usage))
		p.usage = &usage
	}
	for index := range response.Output {
		p.captureOutputItem(index, &response.Output[index])
	}
	if removals := reasoningRemovals(response.InputTransformations); removals != nil {
		p.reasoningRemovals = removals
	}
}

// reasoningRemovals returns the replayed reasoning items the API removed from
// the input. From GPT-6.2 on, OpenAI removes reasoning that follows an edit of
// earlier input (prefix_mismatch) and reasoning created under another
// organization, end user, or model. turn_boundary removals are left out:
// models before GPT-5.6 report every earlier turn's reasoning that way on
// every request, as their normal behavior.
func reasoningRemovals(raw json.RawMessage) []any {
	if len(raw) == 0 {
		return nil
	}
	var transformations []map[string]any
	if err := json.Unmarshal(raw, &transformations); err != nil {
		return nil
	}
	var removals []any
	for _, transformation := range transformations {
		kind, _ := transformation["type"].(string)
		action, _ := transformation["action"].(string)
		reason, _ := transformation["reason"].(string)
		if kind != "reasoning" || action != "removed" || reason == "turn_boundary" {
			continue
		}
		id, _ := transformation["id"].(string)
		removals = append(removals, map[string]any{"type": kind, "id": id, "action": action, "reason": reason})
	}
	return removals
}

func (p *responsesStreamParser) captureTerminalResponse(response *responsesResponse) {
	p.terminalStatus = response.Status
	p.incompleteReason = ""
	if response.IncompleteDetails != nil && response.IncompleteDetails.Reason != "" {
		p.incompleteReason = response.IncompleteDetails.Reason
		p.stopReason = responsesStopReason(response.IncompleteDetails.Reason)
	}
	if p.options.codexTerminalSignals {
		p.terminalEndTurn = response.EndTurn
	}
	p.captureResponse(response)
}

func (p *responsesStreamParser) captureOutputItem(outputIndex int, item *responsesOutputItem) {
	switch item.Type {
	case "message":
		if item.Phase != "" {
			p.messagePhases[outputIndex] = item.Phase
			if state := p.text[outputIndex]; state != nil {
				state.phase = item.Phase
			}
		}
		if item.Content != nil {
			p.captureMessageContent(outputIndex, item)
		}
	case "reasoning":
		state := p.thinkingState(outputIndex)
		state.itemID = firstNonEmpty(state.itemID, item.ID)
		state.Signature = firstNonEmpty(state.Signature, item.Signature)
		state.ProviderSignature = firstNonEmpty(state.ProviderSignature, item.EncryptedContent)
		summaryParts := make([]string, 0, len(item.Summary))
		for _, part := range item.Summary {
			if part.Text != "" {
				summaryParts = append(summaryParts, part.Text)
			}
			if part.Signature != "" {
				state.Signature = part.Signature
			}
		}
		reasoning := strings.Join(summaryParts, "\n\n")
		if reasoning == "" {
			contentParts := make([]string, 0, len(item.Content))
			for _, part := range item.Content {
				if part.Text != "" {
					contentParts = append(contentParts, part.Text)
				}
				if part.Signature != "" {
					state.Signature = part.Signature
				}
			}
			reasoning = strings.Join(contentParts, "\n\n")
		}
		if reasoning != "" {
			state.Set(providerText(reasoning))
		}
	case "function_call":
		state := p.toolCallState(outputIndex)
		captureResponsesToolNamespace(state, item.Namespace)
		if item.ID != "" {
			p.toolItemIDs[outputIndex] = item.ID
		}
		state.SetID(firstNonEmpty(state.ID(), item.CallID))
		if item.ID != "" {
			if state.ID() == "" {
				state.SetID(item.ID)
			}
		}
		state.SetName(firstNonEmpty(state.Name(), item.Name))
		if item.Arguments != "" {
			state.SetArguments(item.Arguments)
		}
	case "custom_tool_call":
		if !p.configureCustomToolCall(outputIndex, item) {
			return
		}
		custom := p.customToolCalls[outputIndex]
		state := p.toolCallState(outputIndex)
		if item.Input != "" || state.ArgumentsText() == "" {
			custom.input.Reset()
			custom.input.WriteString(item.Input)
			custom.started = true
			state.SetArguments(responsesCustomToolArguments(custom.property, item.Input))
		}
	case "image_generation_call":
		p.finishImage(outputIndex, item.ID, item.Status, firstNonEmpty(item.Result, item.B64JSON, item.ImageURL))
	}
}

func (p *responsesStreamParser) captureMessageContent(outputIndex int, item *responsesOutputItem) {
	matchedCount := 0
	singleIndex := -1
	var singleText string
	var parts map[int]*strings.Builder
	for index, part := range item.Content {
		if part.Type != "output_text" && part.Type != "refusal" {
			continue
		}
		state := p.textState(outputIndex)
		state.itemID = firstNonEmpty(state.itemID, item.ID)
		state.partID = firstNonEmpty(state.partID, part.ID)
		state.signature = firstNonEmpty(state.signature, part.Signature)
		text := providerText(firstNonEmpty(part.Text, part.Refusal))
		matchedCount++
		if matchedCount == 1 {
			singleIndex = index
			singleText = text
			continue
		}
		if parts == nil {
			parts = make(map[int]*strings.Builder, len(item.Content))
			first := &strings.Builder{}
			_, _ = first.WriteString(singleText)
			parts[singleIndex] = first
		}
		b := &strings.Builder{}
		_, _ = b.WriteString(text)
		parts[index] = b
	}
	state := p.text[outputIndex]
	if state == nil {
		return
	}
	switch matchedCount {
	case 0:
		state.parts = nil
		state.lastPart = -1
		state.Set("")
	case 1:
		state.parts = nil
		state.lastPart = singleIndex
		state.Set(singleText)
	default:
		state.parts = parts
		state.assemble()
	}
}

func (p *responsesStreamParser) finishOutputItem(ctx context.Context, outputIndex int, item *responsesOutputItem) error {
	if item.Type == "custom_tool_call" {
		return p.finishCustomToolCall(ctx, outputIndex, item)
	}
	p.captureOutputItem(outputIndex, item)
	return p.emitEndEvents(ctx, &outputIndex)
}

func (p *responsesStreamParser) handleOutputItemAdded(ctx context.Context, event *responsesEvent) error {
	if event.Item.Type == "image_generation_call" {
		p.captureOutputItem(event.OutputIndex, &event.Item)
		return p.emitImage(ctx, event.OutputIndex, event.Item.ID, firstNonEmpty(event.Item.Result, event.Item.B64JSON, event.Item.ImageURL), true)
	}
	if event.Item.Type != "function_call" {
		if event.Item.Type == "custom_tool_call" {
			if !p.configureCustomToolCall(event.OutputIndex, &event.Item) {
				return nil
			}
			return p.emitCustomToolCallInput(ctx, event.OutputIndex, event.Item.Input, false, true)
		}
		p.captureOutputItem(event.OutputIndex, &event.Item)
		return nil
	}
	if existing := p.toolCalls[event.OutputIndex]; existing != nil && existing.ID() != "" &&
		existing.ID() != firstNonEmpty(event.Item.CallID, event.Item.ID) {
		return openAIResponsesStreamProviderError(p.model, &responsesError{
			Code:    "invalid_stream",
			Message: fmt.Sprintf("tool call %q reuses output index %d of tool call %q", firstNonEmpty(event.Item.CallID, event.Item.ID), event.OutputIndex, existing.ID()),
		})
	}
	if event.Item.ID != "" {
		p.toolItemIDs[event.OutputIndex] = event.Item.ID
	}
	state := p.toolCallState(event.OutputIndex)
	captureResponsesToolNamespace(state, event.Item.Namespace)
	delta := streamToolCallDelta{
		ID: event.Item.CallID,
		Function: streamFunctionDelta{
			Name:      event.Item.Name,
			Arguments: event.Item.Arguments,
		},
	}
	if delta.ID == "" {
		delta.ID = event.Item.ID
	}
	return p.emitToolCall(ctx, event.OutputIndex, delta)
}

func (p *responsesStreamParser) configureCustomToolCall(outputIndex int, item *responsesOutputItem) bool {
	property, ok := p.options.grammarToolInputProperties[item.Name]
	if !ok {
		return false
	}
	custom := p.customToolCalls[outputIndex]
	if custom == nil {
		custom = &responsesCustomToolCall{property: property}
		p.customToolCalls[outputIndex] = custom
	}
	if item.ID != "" {
		p.toolItemIDs[outputIndex] = item.ID
	}
	state := p.toolCallState(outputIndex)
	captureResponsesToolNamespace(state, item.Namespace)
	state.SetID(firstNonEmpty(state.ID(), item.CallID, item.ID))
	state.SetName(firstNonEmpty(state.Name(), item.Name))
	return true
}

// emitCustomToolCallInput streams a custom tool call's input as the JSON
// string of its object argument. input is a delta, or with inputIsFull the
// whole input, which must extend what has streamed.
func (p *responsesStreamParser) emitCustomToolCallInput(ctx context.Context, outputIndex int, input string, complete bool, inputIsFull bool) error {
	custom := p.customToolCalls[outputIndex]
	if custom == nil {
		return nil
	}
	if custom.closed {
		if inputIsFull && input == custom.input.String() || !inputIsFull && input == "" {
			return nil
		}
		return fmt.Errorf("openai responses: custom tool input changed after completion")
	}
	delta := input
	if inputIsFull {
		streamed := custom.input.String()
		if !strings.HasPrefix(input, streamed) {
			return fmt.Errorf("openai responses: custom tool input is not monotonic")
		}
		delta = input[len(streamed):]
	}
	argumentsDelta := ""
	if !custom.started {
		property, err := json.Marshal(custom.property)
		if err != nil {
			return fmt.Errorf("openai responses: encode custom tool property: %w", err)
		}
		argumentsDelta = "{" + string(property) + ":\""
		custom.started = true
	}
	if delta != "" {
		encoded, err := json.Marshal(delta)
		if err != nil {
			return fmt.Errorf("openai responses: encode custom tool input: %w", err)
		}
		argumentsDelta += string(encoded[1 : len(encoded)-1])
	}
	if complete {
		argumentsDelta += "\"}"
		custom.closed = true
	}
	custom.input.WriteString(delta)
	if argumentsDelta == "" {
		return nil
	}
	return p.emitToolCall(ctx, outputIndex, streamToolCallDelta{
		Function: streamFunctionDelta{Arguments: argumentsDelta},
	})
}

func (p *responsesStreamParser) finishCustomToolCall(ctx context.Context, outputIndex int, item *responsesOutputItem) error {
	if !p.configureCustomToolCall(outputIndex, item) {
		return p.emitEndEvents(ctx, &outputIndex)
	}
	custom := p.customToolCalls[outputIndex]
	input := custom.input.String()
	if item.Input != "" || input == "" {
		input = item.Input
	}
	if err := p.emitCustomToolCallInput(ctx, outputIndex, input, true, true); err != nil {
		return err
	}
	return p.emitEndEvents(ctx, &outputIndex)
}

func responsesCustomToolArguments(property string, input string) string {
	arguments, _ := json.Marshal(map[string]string{property: input})
	return string(arguments)
}

func (p *responsesStreamParser) emitStart(ctx context.Context) error {
	if p.started {
		return nil
	}
	p.started = true
	return p.writer.Emit(ctx, sigma.Event{Kind: sigma.EventKindStart})
}

func (p *responsesStreamParser) emitText(ctx context.Context, outputIndex int, contentIndex int, itemID string, partID string, delta string) error {
	delta = providerText(delta)
	state := p.textState(outputIndex)
	state.itemID = firstNonEmpty(state.itemID, itemID)
	state.partID = firstNonEmpty(state.partID, partID)
	if !state.Started {
		if err := p.writer.Emit(ctx, sigma.Event{
			Kind:         sigma.EventKindTextStart,
			ContentIndex: intPtr(state.ContentIndex),
		}); err != nil {
			return err
		}
		state.Started = true
	}
	if delta == "" {
		return nil
	}
	var text string
	if state.parts == nil && (state.lastPart < 0 || state.lastPart == contentIndex) {
		state.lastPart = contentIndex
		text = state.Append(delta)
	} else {
		state.ensureParts()
		part := state.parts[contentIndex]
		if part == nil {
			part = &strings.Builder{}
			state.parts[contentIndex] = part
		}
		part.WriteString(delta)
		// In-order deltas append without copying the accumulated message on each token.
		if contentIndex >= state.lastPart {
			state.lastPart = contentIndex
			text = state.Append(delta)
		} else {
			text = state.assemble()
		}
	}
	return p.writer.Emit(ctx, sigma.Event{
		Kind:         sigma.EventKindTextDelta,
		ContentIndex: intPtr(state.ContentIndex),
		DeltaText:    delta,
		Text:         text,
	})
}

func (s *responsesTextState) ensureParts() {
	if s.parts != nil {
		return
	}
	s.parts = make(map[int]*strings.Builder, 2)
	if s.lastPart >= 0 {
		prev := &strings.Builder{}
		prev.WriteString(s.String())
		s.parts[s.lastPart] = prev
	}
}

func (p *responsesStreamParser) emitThinking(ctx context.Context, outputIndex int, itemID string, delta string) error {
	delta = providerText(delta)
	state := p.thinkingState(outputIndex)
	state.itemID = firstNonEmpty(state.itemID, itemID)
	if !state.Started {
		if err := p.writer.Emit(ctx, sigma.Event{
			Kind:         sigma.EventKindThinkingStart,
			ContentIndex: intPtr(state.ContentIndex),
		}); err != nil {
			return err
		}
		state.Started = true
	}
	if delta == "" {
		return nil
	}
	thinking := state.Append(delta)
	return p.writer.Emit(ctx, sigma.Event{
		Kind:         sigma.EventKindThinkingDelta,
		ContentIndex: intPtr(state.ContentIndex),
		DeltaText:    delta,
		Thinking:     thinking,
	})
}

func (p *responsesStreamParser) emitImage(ctx context.Context, outputIndex int, itemID string, value string, partial bool) error {
	state := p.imageState(outputIndex)
	state.itemID = firstNonEmpty(state.itemID, itemID)
	if !state.Started {
		if err := p.writer.Emit(ctx, sigma.Event{
			Kind:         sigma.EventKindImageStart,
			ContentIndex: intPtr(state.ContentIndex),
		}); err != nil {
			return err
		}
		state.Started = true
	}
	if value == "" {
		return nil
	}
	image := responseImageBlock(value)
	image.ProviderMetadata = responsesMetadata(state.itemID, "", "")
	state.image = image
	event := sigma.Event{
		Kind:         sigma.EventKindImageDelta,
		ContentIndex: intPtr(state.ContentIndex),
		PartialImage: &image,
	}
	if !partial {
		event.Kind = sigma.EventKindImageEnd
		event.Image = &image
		state.Closed = true
	}
	return p.writer.Emit(ctx, event)
}

func (p *responsesStreamParser) emitToolCall(ctx context.Context, outputIndex int, delta streamToolCallDelta) error {
	state := p.toolCallState(outputIndex)
	state.SetID(delta.ID)
	state.SetName(delta.Function.Name)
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

func (p *responsesStreamParser) finishText(outputIndex int, contentIndex int, itemID string, text string) {
	state := p.textState(outputIndex)
	state.itemID = firstNonEmpty(state.itemID, itemID)
	cleaned := providerText(text)
	if state.parts == nil && (state.lastPart < 0 || state.lastPart == contentIndex) {
		state.lastPart = contentIndex
		state.Set(cleaned)
		return
	}
	state.ensureParts()
	state.parts[contentIndex] = &strings.Builder{}
	_, _ = state.parts[contentIndex].WriteString(cleaned)
	state.assemble()
}

// finishThinking takes the text of one summary part. It holds only that part,
// so it is appended, and only when the part did not stream as deltas. A
// streamed part ends with the separator its part.done event adds; a part that
// did not stream gets one here.
func (p *responsesStreamParser) finishThinking(outputIndex int, itemID string, text string) {
	state := p.thinkingState(outputIndex)
	state.itemID = firstNonEmpty(state.itemID, itemID)
	if text != "" && !state.partStreamed {
		if previous := state.String(); previous != "" && !strings.HasSuffix(previous, "\n\n") {
			state.Append("\n\n")
		}
		state.Append(providerText(text))
	}
}

func (p *responsesStreamParser) finishImage(outputIndex int, itemID string, status string, value string) {
	state := p.imageState(outputIndex)
	state.itemID = firstNonEmpty(state.itemID, itemID)
	state.status = firstNonEmpty(state.status, status)
	if value != "" {
		image := responseImageBlock(value)
		image.ProviderMetadata = responsesMetadata(state.itemID, "", "")
		if state.status != "" {
			if image.ProviderMetadata == nil {
				image.ProviderMetadata = make(map[string]any)
			}
			image.ProviderMetadata["status"] = state.status
		}
		state.image = image
	}
}

func (p *responsesStreamParser) finalize(ctx context.Context) sigma.AssistantMessage {
	contentByIndex := make(map[int]sigma.ContentBlock)
	for _, state := range p.sortedText() {
		block := sigma.Text(state.String())
		block.Signature = state.signature
		block.ProviderMetadata = responsesMetadata(state.itemID, state.partID, "")
		if state.phase != "" {
			if block.ProviderMetadata == nil {
				block.ProviderMetadata = make(map[string]any)
			}
			block.ProviderMetadata["phase"] = state.phase
		}
		contentByIndex[state.ContentIndex] = block
	}
	for _, state := range p.sortedThinking() {
		block := sigma.Thinking(state.String(), state.Signature)
		block.ProviderSignature = state.ProviderSignature
		block.ProviderMetadata = responsesMetadata(state.itemID, "", "")
		if state.itemID != "" {
			block.ProviderMetadata[providertext.ResponsesStoredKey] = p.options.storedItems
		}
		contentByIndex[state.ContentIndex] = block
	}
	for _, state := range p.sortedImages() {
		block := state.image
		if block.Type == "" {
			block = sigma.ContentBlock{Type: sigma.ContentBlockImage}
		}
		if block.ProviderMetadata == nil {
			block.ProviderMetadata = responsesMetadata(state.itemID, "", "")
		}
		if state.status != "" {
			if block.ProviderMetadata == nil {
				block.ProviderMetadata = make(map[string]any)
			}
			block.ProviderMetadata["status"] = state.status
		}
		contentByIndex[state.ContentIndex] = block
	}
	for _, state := range p.sortedToolCalls() {
		call := state.ToolCall()
		block := sigma.ToolCallBlock(call.ID, call.Name, call.Arguments)
		block.ProviderMetadata = responsesMetadata(p.toolItemID(state), "", state.ID())
		for key, value := range call.ProviderMetadata {
			if block.ProviderMetadata == nil {
				block.ProviderMetadata = make(map[string]any)
			}
			block.ProviderMetadata[key] = value
		}
		contentByIndex[state.ContentIndex] = block
	}
	_ = p.emitEndEvents(ctx, nil)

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
	if p.stopReason != "" {
		p.final.StopReason = p.stopReason
	} else if len(p.toolCalls) > 0 {
		p.final.StopReason = sigma.StopReasonToolCalls
	} else {
		p.final.StopReason = sigma.StopReasonEndTurn
	}
	if p.usage != nil {
		opts := []sigma.UsageAccountingOption{}
		if p.options.applyServiceTierCosts {
			opts = append(opts, sigma.WithEstimatedCostAdjustment(func(cost *sigma.Cost) {
				applyResponsesServiceTierCost(cost, p.model, p.resolvedServiceTier())
			}))
		}
		usage, cost := sigma.AccountUsage(p.model, *p.usage, opts...)
		p.final.Usage = &usage
		p.final.Cost = &cost
	}
	p.final.ProviderMetadata = responseMetadata(p.responseID, p.providerModel, p.terminalStatus, p.incompleteReason, p.terminalEndTurn, p.model.ID)
	if len(p.reasoningRemovals) > 0 {
		if p.final.ProviderMetadata == nil {
			p.final.ProviderMetadata = make(map[string]any)
		}
		p.final.ProviderMetadata["input_transformations"] = p.reasoningRemovals
	}
	return p.final
}

func (p *responsesStreamParser) emitEndEvents(ctx context.Context, outputIndex *int) error {
	if outputIndex != nil {
		return p.emitEndEventsForOutput(ctx, *outputIndex)
	}
	events := make([]struct {
		index int
		emit  func() error
	}, 0, len(p.text)+len(p.thinking)+len(p.images)+len(p.toolCalls))
	for _, state := range p.text {
		state := state
		if state.Started && !state.Closed {
			events = append(events, struct {
				index int
				emit  func() error
			}{index: state.ContentIndex, emit: func() error {
				return p.emitTextEnd(ctx, state)
			}})
		}
	}
	for _, state := range p.thinking {
		state := state
		if state.Started && !state.Closed {
			events = append(events, struct {
				index int
				emit  func() error
			}{index: state.ContentIndex, emit: func() error {
				return p.emitThinkingEnd(ctx, state)
			}})
		}
	}
	for _, state := range p.toolCalls {
		state := state
		if state.Started && !state.Closed {
			events = append(events, struct {
				index int
				emit  func() error
			}{index: state.ContentIndex, emit: func() error {
				return p.emitToolCallEnd(ctx, state)
			}})
		}
	}
	for _, state := range p.images {
		state := state
		if state.Started && !state.Closed {
			events = append(events, struct {
				index int
				emit  func() error
			}{index: state.ContentIndex, emit: func() error {
				return p.emitImageEnd(ctx, state)
			}})
		}
	}
	sort.Slice(events, func(i, j int) bool {
		return events[i].index < events[j].index
	})
	var firstErr error
	for _, event := range events {
		if err := event.emit(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (p *responsesStreamParser) emitEndEventsForOutput(ctx context.Context, index int) error {
	const (
		endKindText uint8 = iota
		endKindThinking
		endKindToolCall
		endKindImage
	)
	type pendingEnd struct {
		contentIndex int
		kind         uint8
	}
	var pending [4]pendingEnd
	count := 0
	textState := p.text[index]
	if textState != nil && textState.Started && !textState.Closed {
		pending[count] = pendingEnd{contentIndex: textState.ContentIndex, kind: endKindText}
		count++
	}
	thinkingState := p.thinking[index]
	if thinkingState != nil && thinkingState.Started && !thinkingState.Closed {
		pending[count] = pendingEnd{contentIndex: thinkingState.ContentIndex, kind: endKindThinking}
		count++
	}
	toolState := p.toolCalls[index]
	if toolState != nil && toolState.Started && !toolState.Closed {
		pending[count] = pendingEnd{contentIndex: toolState.ContentIndex, kind: endKindToolCall}
		count++
	}
	imageState := p.images[index]
	if imageState != nil && imageState.Started && !imageState.Closed {
		pending[count] = pendingEnd{contentIndex: imageState.ContentIndex, kind: endKindImage}
		count++
	}
	if count == 0 {
		return nil
	}
	for i := 1; i < count; i++ {
		for j := i; j > 0 && pending[j].contentIndex < pending[j-1].contentIndex; j-- {
			pending[j], pending[j-1] = pending[j-1], pending[j]
		}
	}
	var firstErr error
	for i := 0; i < count; i++ {
		var err error
		switch pending[i].kind {
		case endKindText:
			err = p.emitTextEnd(ctx, textState)
		case endKindThinking:
			err = p.emitThinkingEnd(ctx, thinkingState)
		case endKindToolCall:
			err = p.emitToolCallEnd(ctx, toolState)
		case endKindImage:
			err = p.emitImageEnd(ctx, imageState)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (p *responsesStreamParser) emitTextEnd(ctx context.Context, state *responsesTextState) error {
	err := p.writer.Emit(ctx, sigma.Event{
		Kind:         sigma.EventKindTextEnd,
		ContentIndex: intPtr(state.ContentIndex),
		Text:         state.String(),
	})
	state.Closed = true
	return err
}

func (p *responsesStreamParser) emitThinkingEnd(ctx context.Context, state *responsesThinkingState) error {
	err := p.writer.Emit(ctx, sigma.Event{
		Kind:         sigma.EventKindThinkingEnd,
		ContentIndex: intPtr(state.ContentIndex),
		Thinking:     state.String(),
	})
	state.Closed = true
	return err
}

func (p *responsesStreamParser) emitToolCallEnd(ctx context.Context, state *streamblocks.ToolCall) error {
	call := state.ToolCall()
	err := p.writer.Emit(ctx, sigma.Event{
		Kind:         sigma.EventKindToolCallEnd,
		ContentIndex: intPtr(state.ContentIndex),
		ToolCall:     &call,
	})
	state.Closed = true
	return err
}

func (p *responsesStreamParser) emitImageEnd(ctx context.Context, state *responsesImageState) error {
	image := state.image
	if image.Type == "" {
		image = sigma.ContentBlock{Type: sigma.ContentBlockImage}
	}
	err := p.writer.Emit(ctx, sigma.Event{
		Kind:         sigma.EventKindImageEnd,
		ContentIndex: intPtr(state.ContentIndex),
		Image:        &image,
	})
	state.Closed = true
	return err
}

func (p *responsesStreamParser) textState(outputIndex int) *responsesTextState {
	state := p.text[outputIndex]
	if state == nil {
		state = &responsesTextState{
			lastPart: -1,
			Text:     streamblocks.Text{ContentIndex: p.nextContentIndex()},
			phase:    p.messagePhases[outputIndex],
		}
		p.text[outputIndex] = state
	}
	return state
}

func (p *responsesStreamParser) thinkingState(outputIndex int) *responsesThinkingState {
	state := p.thinking[outputIndex]
	if state == nil {
		state = &responsesThinkingState{Thinking: streamblocks.Thinking{ContentIndex: p.nextContentIndex()}}
		p.thinking[outputIndex] = state
	}
	return state
}

func (p *responsesStreamParser) toolCallState(outputIndex int) *streamblocks.ToolCall {
	state := p.toolCalls[outputIndex]
	if state == nil {
		state = &streamblocks.ToolCall{ContentIndex: p.nextContentIndex()}
		p.toolCalls[outputIndex] = state
	}
	return state
}

func (p *responsesStreamParser) imageState(outputIndex int) *responsesImageState {
	state := p.images[outputIndex]
	if state == nil {
		state = &responsesImageState{ContentIndex: p.nextContentIndex()}
		p.images[outputIndex] = state
	}
	return state
}

func (p *responsesStreamParser) nextContentIndex() int {
	index := p.nextBlock
	p.nextBlock++
	return index
}

func (p *responsesStreamParser) sortedText() []*responsesTextState {
	states := make([]*responsesTextState, 0, len(p.text))
	for _, state := range p.text {
		states = append(states, state)
	}
	sort.Slice(states, func(i, j int) bool {
		return states[i].ContentIndex < states[j].ContentIndex
	})
	return states
}

func (p *responsesStreamParser) sortedThinking() []*responsesThinkingState {
	states := make([]*responsesThinkingState, 0, len(p.thinking))
	for _, state := range p.thinking {
		states = append(states, state)
	}
	sort.Slice(states, func(i, j int) bool {
		return states[i].ContentIndex < states[j].ContentIndex
	})
	return states
}

func (p *responsesStreamParser) sortedToolCalls() []*streamblocks.ToolCall {
	states := make([]*streamblocks.ToolCall, 0, len(p.toolCalls))
	for _, state := range p.toolCalls {
		states = append(states, state)
	}
	sort.Slice(states, func(i, j int) bool {
		return states[i].ContentIndex < states[j].ContentIndex
	})
	return states
}

func (p *responsesStreamParser) sortedImages() []*responsesImageState {
	states := make([]*responsesImageState, 0, len(p.images))
	for _, state := range p.images {
		states = append(states, state)
	}
	sort.Slice(states, func(i, j int) bool {
		return states[i].ContentIndex < states[j].ContentIndex
	})
	return states
}

func responseImageBlock(value string) sigma.ContentBlock {
	if before, after, ok := strings.Cut(value, ","); ok && strings.Contains(before, "base64") {
		mimeType := strings.TrimPrefix(strings.TrimSuffix(before, ";base64"), "data:")
		return sigma.ImageBase64(mimeType, after)
	}
	if strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://") {
		return sigma.ImageURL("", value)
	}
	return sigma.ImageBase64("image/png", value)
}

func (p *responsesStreamParser) toolItemID(state *streamblocks.ToolCall) string {
	for outputIndex, candidate := range p.toolCalls {
		if candidate == state {
			return p.toolItemIDs[outputIndex]
		}
	}
	return ""
}

func responseMetadata(responseID string, providerModel string, terminalStatus string, incompleteReason string, endTurn *bool, modelID sigma.ModelID) map[string]any {
	metadata := make(map[string]any)
	if responseID != "" {
		metadata["id"] = responseID
	}
	if providerModel != "" && providerModel != string(modelID) {
		metadata["model"] = providerModel
	}
	if terminalStatus != "" {
		metadata["status"] = terminalStatus
	}
	if incompleteReason != "" {
		metadata["incomplete_reason"] = incompleteReason
	}
	if endTurn != nil {
		metadata["end_turn"] = *endTurn
	}
	if len(metadata) == 0 {
		return nil
	}
	return metadata
}

func openAIResponsesStreamOptions(model sigma.Model, req sigma.Request, opts sigma.Options) (responsesStreamOptions, error) {
	return responsesStreamOptionsForRequest(model, req, opts, responsesStreamOptions{
		requestServiceTier:    openAIRequestServiceTier(opts),
		applyServiceTierCosts: true,
	})
}

func codexResponsesStreamOptions(model sigma.Model, req sigma.Request, opts sigma.Options) (responsesStreamOptions, error) {
	return responsesStreamOptionsForRequest(model, req, opts, responsesStreamOptions{
		requestServiceTier:          openAIRequestServiceTier(opts),
		applyServiceTierCosts:       true,
		useCodexServiceTierFallback: true,
		codexTerminalSignals:        true,
	})
}

func responsesStreamOptionsForRequest(model sigma.Model, req sigma.Request, opts sigma.Options, options responsesStreamOptions) (responsesStreamOptions, error) {
	properties, err := responsesGrammarToolInputProperties(model, req, opts)
	if err != nil {
		return responsesStreamOptions{}, err
	}
	options.grammarToolInputProperties = properties
	options.providerThinkingLevel = responsesConfigurationUpdateEffort(model, opts)
	return options, nil
}

func openAIRequestServiceTier(opts sigma.Options) string {
	if opts.OpenAIOptions == nil {
		return ""
	}
	return opts.OpenAIOptions.ServiceTier
}

func (p *responsesStreamParser) resolvedServiceTier() string {
	if p.options.useCodexServiceTierFallback && p.responseServiceTier == "default" {
		switch p.options.requestServiceTier {
		case "flex", "priority":
			return p.options.requestServiceTier
		}
	}
	if p.responseServiceTier != "" {
		return p.responseServiceTier
	}
	return p.options.requestServiceTier
}

func applyResponsesServiceTierCost(cost *sigma.Cost, model sigma.Model, serviceTier string) {
	multiplier := responsesServiceTierCostMultiplier(model, serviceTier)
	if multiplier == 1 {
		return
	}
	cost.InputCost *= multiplier
	cost.OutputCost *= multiplier
	cost.CacheReadInputCost *= multiplier
	cost.CacheWriteInputCost *= multiplier
	cost.TotalCost = cost.InputCost + cost.OutputCost + cost.CacheReadInputCost + cost.CacheWriteInputCost
}

func responsesServiceTierCostMultiplier(model sigma.Model, serviceTier string) float64 {
	switch serviceTier {
	case "flex":
		return 0.5
	case "priority", "fast":
		// GPT-6 responses report Fast mode as "fast", billed as priority.
		if openAIServiceTierModelID(model) == "gpt-5.5" {
			return 2.5
		}
		return 2
	default:
		return 1
	}
}

func openAIServiceTierModelID(model sigma.Model) string {
	if model.OpenAICodexResponses != nil && model.OpenAICodexResponses.Model != "" {
		return model.OpenAICodexResponses.Model
	}
	return string(model.ID)
}

func responsesMetadata(itemID string, partID string, callID string) map[string]any {
	metadata := make(map[string]any)
	if itemID != "" {
		metadata["id"] = itemID
	}
	if partID != "" {
		metadata["content_id"] = partID
	}
	if callID != "" {
		metadata["call_id"] = callID
	}
	if len(metadata) == 0 {
		return nil
	}
	return metadata
}

func captureResponsesToolNamespace(state *streamblocks.ToolCall, namespace string) {
	if namespace == "" {
		return
	}
	if state.ProviderMetadata == nil {
		state.ProviderMetadata = make(map[string]any)
	}
	state.ProviderMetadata["namespace"] = namespace
}

func (u responsesUsage) sigmaUsage() sigma.Usage {
	usage := sigma.Usage{
		InputTokens:  u.InputTokens,
		OutputTokens: u.OutputTokens,
		TotalTokens:  u.TotalTokens,
	}
	if u.InputTokensDetails != nil {
		usage.CacheReadInputTokens = u.InputTokensDetails.CachedTokens
		if u.InputTokensDetails.CacheWriteTokens != nil {
			usage.CacheWriteInputTokens = *u.InputTokensDetails.CacheWriteTokens
		}
		usage.InputTokens = max(0, u.InputTokens-usage.CacheReadInputTokens-usage.CacheWriteInputTokens)
	}
	if u.OutputTokensDetails != nil {
		usage.ThinkingTokens = u.OutputTokensDetails.ReasoningTokens
	}
	return usage
}

func responsesStopReason(reason string) sigma.StopReason {
	switch reason {
	case "max_output_tokens":
		return sigma.StopReasonMaxTokens
	case "content_filter":
		return sigma.StopReasonContentFilter
	default:
		return sigma.StopReasonUnknown
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
