// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"context"
	stderrors "errors"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/wintermi/sigma/internal/jsonutil"
	"github.com/wintermi/sigma/internal/streamstate"
)

const (
	// StopReasonAborted indicates generation stopped because the stream context was canceled.
	StopReasonAborted StopReason = "aborted"
)

const (
	// ErrorStream indicates a provider stream ended with an error event.
	ErrorStream ErrorCode = "stream"
	// ErrorAborted indicates a stream ended because its context was canceled.
	ErrorAborted ErrorCode = "aborted"
	// ErrorStreamClosed indicates a write was attempted after stream closure.
	ErrorStreamClosed ErrorCode = "stream-closed"
	// ErrorInvalidStreamEvent indicates a writer was asked to emit an invalid event.
	ErrorInvalidStreamEvent ErrorCode = "invalid-stream-event"
)

// streamEventBuffer is intentionally one event. Providers can finish before a
// consumer starts reading, but any second unread event applies backpressure.
const streamEventBuffer = 1

// Stream is a single-consumer stream of ordered provider-neutral events.
//
// Events is single-consumer: callers should have exactly one goroutine receive
// from it, or coordinate their own fan-out. Close lets a consumer stop early.
type Stream struct {
	producer *streamstate.Producer[Event, AssistantMessage]
	partial  *partialAccumulator
}

// StreamWriter is the provider side of a Stream.
type StreamWriter interface {
	// Emit sends a non-terminal event.
	Emit(context.Context, Event) error
	// Done sends the single successful terminal event.
	Done(context.Context, AssistantMessage) error
	// Error sends the single error terminal event.
	Error(context.Context, error, AssistantMessage) error
	// Close closes the stream without emitting another event.
	Close()
}

type streamWriter struct {
	producer *streamstate.Producer[Event, AssistantMessage]
	partial  *partialAccumulator
}

// NewStream constructs a stream and its provider-side writer.
func NewStream(ctx context.Context) (*Stream, StreamWriter) {
	partial := newPartialAccumulator()
	partial.ctx = ctx
	partial.identity = streamstate.TextIdentityFromContext(ctx)
	producer := streamstate.NewProducer[Event, AssistantMessage](ctx, streamEventBuffer, partial.cancelTerminal)
	return &Stream{producer: producer, partial: partial}, &streamWriter{producer: producer, partial: partial}
}

func errorStream(ctx context.Context, err error, final AssistantMessage) *Stream {
	stream, writer := NewStream(ctx)
	_ = writer.Error(ctx, err, final)
	return stream
}

// Events returns the ordered stream events.
func (s *Stream) Events() <-chan Event {
	if s == nil || s.producer == nil {
		ch := make(chan Event)
		close(ch)
		return ch
	}
	return s.producer.Events()
}

// Done closes after Events closes.
func (s *Stream) Done() <-chan struct{} {
	if s == nil || s.producer == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return s.producer.Done()
}

// Err returns the terminal stream error, if any.
func (s *Stream) Err() error {
	if s == nil || s.producer == nil {
		return nil
	}
	return s.producer.Err()
}

// Final returns the terminal assistant message, if the stream recorded one.
func (s *Stream) Final() (AssistantMessage, bool) {
	if s == nil || s.producer == nil {
		return AssistantMessage{}, false
	}
	return s.producer.Final()
}

// Close stops the stream without waiting for a provider terminal event.
func (s *Stream) Close() {
	if s == nil || s.producer == nil {
		return
	}
	s.producer.Close()
}

// skipPartialMessages stops building a partial message and copying tool
// payloads for each event. Complete reads only the terminal event, and the
// per-event snapshot costs work in proportion to the number of blocks.
func (s *Stream) skipPartialMessages() {
	if s != nil && s.partial != nil {
		s.partial.unobserved.Store(true)
	}
}

func (s *Stream) abort(err error) {
	if s == nil || s.producer == nil {
		return
	}
	s.producer.Abort(err)
}

func (w *streamWriter) Emit(ctx context.Context, event Event) error {
	if event.IsTerminal() {
		return &Error{
			Code:    ErrorInvalidStreamEvent,
			Message: "terminal events must be sent with Done or Error",
		}
	}
	if w.partial.unobserved.Load() {
		w.partial.apply(event)
		return mapStreamStateError(w.producer.Emit(ctx, event))
	}
	if event.PartialMessage == nil {
		partial := w.partial.applyAndSnapshot(event)
		partial.StopReason = StopReasonPending
		event.PartialMessage = &partial
	} else {
		w.partial.apply(event)
		if event.PartialMessage.StopReason == "" {
			partial := *event.PartialMessage
			partial.StopReason = StopReasonPending
			event.PartialMessage = &partial
		}
	}
	// Parsers and the accumulator retain their own values. Only the outgoing
	// tool payloads are copied, so consumer mutations cannot change later events
	// or the terminal result, and parsers can keep their decoded argument cache.
	if event.PartialToolCall != nil {
		partial := *event.PartialToolCall
		if partial.ProviderMetadata != nil {
			partial.ProviderMetadata, _ = cloneJSONValue(partial.ProviderMetadata, cloneProviderOptions).(map[string]any)
		}
		event.PartialToolCall = &partial
	}
	if event.ToolCall != nil {
		call := *event.ToolCall
		if call.Arguments != nil {
			call.Arguments = cloneJSONValue(call.Arguments, cloneProviderOptions)
		}
		if call.ProviderMetadata != nil {
			call.ProviderMetadata, _ = cloneJSONValue(call.ProviderMetadata, cloneProviderOptions).(map[string]any)
		}
		event.ToolCall = &call
	}
	if err := mapStreamStateError(w.producer.Emit(ctx, event)); err != nil {
		return err
	}
	return nil
}

func (w *streamWriter) Done(ctx context.Context, final AssistantMessage) error {
	event := finalEvent(EventKindDone, final, "")
	return mapStreamStateError(w.producer.Finish(ctx, streamstate.Terminal[Event, AssistantMessage]{
		Event:    event,
		Final:    final,
		HasFinal: true,
	}))
}

func (w *streamWriter) Error(ctx context.Context, err error, final AssistantMessage) error {
	if final.StopReason == "" {
		final.StopReason = StopReasonError
	}
	// IsContextOverflow and stored transcripts read diagnostics, which several
	// adapters attach only for HTTP status errors, not mid-stream errors.
	if final.StopReason == StopReasonError && len(final.Diagnostics) == 0 {
		var providerErr *ProviderError
		if stderrors.As(err, &providerErr) {
			final.Diagnostics = []Diagnostic{providerErr.Diagnostic()}
		}
	}
	code := ErrorStream
	if final.StopReason == StopReasonAborted {
		code = ErrorAborted
	}
	terminalErr := terminalError(code, err, "stream error")
	if timeoutErr, ok := requestTimeoutTerminal(ctx); ok && final.StopReason == StopReasonAborted {
		final.StopReason = StopReasonError
		terminalErr = timeoutErr
	}
	event := finalEvent(EventKindError, final, terminalErr.Error())
	generationErr := &GenerationError{Final: final, Err: terminalErr}
	return mapStreamStateError(w.producer.Finish(ctx, streamstate.Terminal[Event, AssistantMessage]{
		Event:    event,
		Final:    final,
		HasFinal: true,
		Err:      generationErr,
	}))
}

func (w *streamWriter) Close() {
	w.producer.Close()
}

// Collect consumes stream until it receives a terminal event or ctx is canceled.
func Collect(ctx context.Context, stream *Stream) (AssistantMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	events := stream.Events()
	for {
		select {
		case event, ok := <-events:
			if !ok {
				return closedStreamResult(stream)
			}
			switch event.Kind { //nolint:exhaustive
			case EventKindDone:
				return finalFromEvent(stream, event), nil
			case EventKindError:
				final := finalFromEvent(stream, event)
				return final, errorFromEvent(event, stream.Err())
			}
		case <-ctx.Done():
			stream.abort(ctx.Err())
			return closedStreamResult(stream)
		}
	}
}

type partialEntry struct {
	index int
	block *partialBlock
}

type partialAccumulator struct {
	ctx                   context.Context
	identity              streamstate.TextIdentity
	mu                    sync.Mutex
	blocks                map[int]*partialBlock
	ordered               []partialEntry
	providerThinkingLevel string
	// unobserved is set when only the terminal event will be read, as by
	// Complete, so events need no partial message or payload copies.
	unobserved atomic.Bool
}

type partialBlock struct {
	kind      ContentBlockType
	text      accumulatedText
	thinking  accumulatedText
	image     *ContentBlock
	toolID    string
	toolName  string
	arguments accumulatedText
	argument  any
	hasArg    bool
	// argumentLen is the length of arguments when argument was recorded;
	// parsers refresh decoded partial arguments less often than the text.
	argumentLen int
	hasContent  bool
}

// accumulatedText holds a block's text without re-copying it per event.
// Parsers that send the full text with each delta replace it by reference;
// delta-only events append to a builder, copied from a replaced text once.
type accumulatedText struct {
	builder strings.Builder
	// replaced holds text set by reference while replacing is true.
	replaced  string
	replacing bool
}

func (t *accumulatedText) set(text string) {
	t.builder.Reset()
	t.replaced, t.replacing = text, true
}

func (t *accumulatedText) append(delta string) {
	if t.replacing {
		t.builder.WriteString(t.replaced)
		t.replaced, t.replacing = "", false
	}
	t.builder.WriteString(delta)
}

func (t *accumulatedText) String() string {
	if t.replacing {
		return t.replaced
	}
	return t.builder.String()
}

func newPartialAccumulator() *partialAccumulator {
	return &partialAccumulator{}
}

func (a *partialAccumulator) apply(event Event) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.applyLocked(event)
}

func (a *partialAccumulator) applyAndSnapshot(event Event) AssistantMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.applyLocked(event)
	return a.snapshotLocked(true, false)
}

func (a *partialAccumulator) applyLocked(event Event) {
	if event.PartialMessage != nil && event.PartialMessage.ProviderThinkingLevel != "" {
		a.providerThinkingLevel = event.PartialMessage.ProviderThinkingLevel
	}

	index := eventContentIndex(event)
	switch event.Kind { //nolint:exhaustive
	case EventKindTextStart:
		a.block(index, ContentBlockText)
	case EventKindTextDelta:
		block := a.block(index, ContentBlockText)
		if event.Text != "" {
			block.text.set(event.Text)
		} else {
			block.text.append(event.DeltaText)
		}
		block.hasContent = block.hasContent || block.text.String() != ""
	case EventKindTextEnd:
		block := a.block(index, ContentBlockText)
		if event.Text != "" {
			block.text.set(event.Text)
			block.hasContent = true
		}
	case EventKindThinkingStart:
		a.block(index, ContentBlockThinking)
	case EventKindThinkingDelta:
		block := a.block(index, ContentBlockThinking)
		if event.Thinking != "" {
			block.thinking.set(event.Thinking)
		} else {
			block.thinking.append(event.DeltaText)
		}
		block.hasContent = block.hasContent || block.thinking.String() != ""
	case EventKindThinkingEnd:
		block := a.block(index, ContentBlockThinking)
		if event.Thinking != "" {
			block.thinking.set(event.Thinking)
			block.hasContent = true
		}
	case EventKindToolCallStart, EventKindToolCallDelta:
		block := a.block(index, ContentBlockToolCall)
		block.applyToolPartial(event.PartialToolCall)
	case EventKindToolCallEnd:
		block := a.block(index, ContentBlockToolCall)
		if event.ToolCall != nil {
			block.toolID = event.ToolCall.ID
			block.toolName = event.ToolCall.Name
			block.argument = event.ToolCall.Arguments
			block.hasArg = true
			block.argumentLen = len(block.arguments.String())
			block.hasContent = true
		}
	case EventKindImageStart:
		a.block(index, ContentBlockImage)
	case EventKindImageDelta:
		block := a.block(index, ContentBlockImage)
		if event.PartialImage != nil {
			image := *event.PartialImage
			block.image = &image
			block.hasContent = true
		}
	case EventKindImageEnd:
		block := a.block(index, ContentBlockImage)
		if event.Image != nil {
			image := *event.Image
			block.image = &image
			block.hasContent = true
		}
	}
}

func (a *partialAccumulator) block(index int, kind ContentBlockType) *partialBlock {
	n := len(a.ordered)
	if n > 0 && a.ordered[n-1].index == index {
		return ensurePartialBlockKind(a.ordered[n-1].block, kind)
	}
	if block := a.blocks[index]; block != nil {
		return ensurePartialBlockKind(block, kind)
	}
	pos := n
	if n > 0 && a.ordered[n-1].index > index {
		pos = sort.Search(n, func(i int) bool {
			return a.ordered[i].index >= index
		})
	}
	block := &partialBlock{kind: kind}
	if a.blocks == nil {
		a.blocks = make(map[int]*partialBlock, 2)
	}
	a.blocks[index] = block
	a.ordered = append(a.ordered, partialEntry{})
	if pos < n {
		copy(a.ordered[pos+1:], a.ordered[pos:])
	}
	a.ordered[pos] = partialEntry{index: index, block: block}
	return block
}

func ensurePartialBlockKind(block *partialBlock, kind ContentBlockType) *partialBlock {
	if block.kind == "" {
		block.kind = kind
	}
	return block
}

func (a *partialAccumulator) cancelTerminal(err error) streamstate.Terminal[Event, AssistantMessage] {
	terminalErr := terminalError(ErrorAborted, err, "stream aborted")
	final := a.final()
	final.Provider = ProviderID(a.identity.Provider)
	final.Model = ModelID(a.identity.Model)
	final.StopReason = StopReasonAborted
	if timeoutErr, ok := requestTimeoutTerminal(a.ctx); ok {
		final.StopReason = StopReasonError
		terminalErr = timeoutErr
	}
	return streamstate.Terminal[Event, AssistantMessage]{
		Event:    finalEvent(EventKindError, final, terminalErr.Error()),
		Final:    final,
		HasFinal: true,
		Err:      &GenerationError{Final: final, Err: terminalErr},
	}
}

func (a *partialAccumulator) final() AssistantMessage {
	return a.snapshot(false, true)
}

func (a *partialAccumulator) snapshot(includeStarted bool, decodeArguments bool) AssistantMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.snapshotLocked(includeStarted, decodeArguments)
}

func (a *partialAccumulator) snapshotLocked(includeStarted bool, decodeArguments bool) AssistantMessage {
	if len(a.ordered) == 0 && a.providerThinkingLevel == "" {
		return AssistantMessage{}
	}
	if includeStarted {
		content := make([]ContentBlock, len(a.ordered))
		for i, entry := range a.ordered {
			content[i] = entry.block.contentBlock(decodeArguments)
		}
		return AssistantMessage{Content: content, ProviderThinkingLevel: a.providerThinkingLevel}
	}
	count := 0
	for _, entry := range a.ordered {
		if entry.block.include(false) {
			count++
		}
	}
	if count == 0 && a.providerThinkingLevel == "" {
		return AssistantMessage{}
	}
	content := make([]ContentBlock, 0, count)
	for _, entry := range a.ordered {
		if entry.block.include(false) {
			content = append(content, entry.block.contentBlock(decodeArguments))
		}
	}
	return AssistantMessage{Content: content, ProviderThinkingLevel: a.providerThinkingLevel}
}

func eventContentIndex(event Event) int {
	if event.ContentIndex != nil {
		return *event.ContentIndex
	}
	return 0
}

func (b *partialBlock) applyToolPartial(partial *PartialToolCall) {
	if partial == nil {
		return
	}
	if partial.ID != "" {
		b.toolID = partial.ID
	}
	if partial.Name != "" {
		b.toolName = partial.Name
	}
	if argumentsText, ok := partial.ProviderMetadata["argumentsText"].(string); ok {
		b.arguments.set(argumentsText)
	} else if partial.ArgumentsDelta != "" {
		b.arguments.append(partial.ArgumentsDelta)
	}
	if arguments, ok := partial.ProviderMetadata["arguments"]; ok {
		b.argument = arguments
		b.hasArg = true
		b.argumentLen = len(b.arguments.String())
	}
	b.hasContent = b.hasContent || b.toolID != "" || b.toolName != "" || b.arguments.String() != "" || b.hasArg
}

// include reports whether the block belongs in a snapshot; membership in the
// accumulator already implies the block has started.
func (b *partialBlock) include(includeStarted bool) bool {
	return b != nil && (b.hasContent || includeStarted)
}

func (b *partialBlock) contentBlock(decodeArguments bool) ContentBlock {
	switch b.kind {
	case ContentBlockThinking:
		return Thinking(b.thinking.String(), "")
	case ContentBlockImage:
		if b.image != nil {
			// Deep-clone so consumers mutating the snapshot cannot corrupt
			// the accumulator's copy shared with later snapshots.
			return b.image.Clone()
		}
		return ContentBlock{Type: ContentBlockImage}
	case ContentBlockToolCall:
		return ToolCallBlock(b.toolID, b.toolName, b.toolArguments(decodeArguments))
	default:
		return Text(b.text.String())
	}
}

func (b *partialBlock) toolArguments(decode bool) any {
	arguments := b.arguments.String()
	// Per-event snapshots prefer the accumulated text, an immutable string,
	// over copying decoded arguments on every delta, which is quadratic for
	// long arguments. The terminal snapshot keeps the decoded value unless
	// the text has grown since it was recorded.
	if b.hasArg && (arguments == "" || decode && len(arguments) == b.argumentLen) {
		return cloneJSONValue(b.argument, cloneProviderOptions)
	}
	if arguments == "" {
		return map[string]any{}
	}
	// Per-event snapshots return the accumulated arguments text as-is;
	// decoding it on every delta would re-parse the whole buffer each time.
	// The terminal snapshot decodes once so an aborted stream's final
	// message still carries structured arguments.
	if decode {
		return b.decodeFinalArguments(arguments)
	}
	return arguments
}

// decodeFinalArguments decodes the accumulated arguments text for the
// terminal snapshot, falling back to the text when it does not decode.
func (b *partialBlock) decodeFinalArguments(arguments string) any {
	var decoded any
	if err := decodeUseNumber([]byte(arguments), &decoded); err == nil {
		return decoded
	}
	if !b.hasArg {
		return arguments
	}
	// The parser sent decoded partial values, which can lag the text, so
	// incomplete text is completed as the parser completes it. Text that
	// cannot be completed keeps the last decoded value.
	if completed, _, ok := jsonutil.CompletePartial(arguments); ok {
		var partial any
		if err := decodeUseNumber([]byte(completed), &partial); err == nil {
			return partial
		}
	}
	return cloneJSONValue(b.argument, cloneProviderOptions)
}

func finalEvent(kind EventKind, final AssistantMessage, message string) Event {
	finalCopy := final
	return Event{
		Kind:         kind,
		FinalMessage: &finalCopy,
		Usage:        finalCopy.Usage,
		StopReason:   finalCopy.StopReason,
		Error:        message,
	}
}

func finalFromEvent(stream *Stream, event Event) AssistantMessage {
	if event.FinalMessage != nil {
		return *event.FinalMessage
	}
	if final, ok := stream.Final(); ok {
		return final
	}
	return AssistantMessage{}
}

func closedStreamResult(stream *Stream) (AssistantMessage, error) {
	final, hasFinal := stream.Final()
	if err := stream.Err(); err != nil {
		return final, ensureStreamError(err)
	}
	if hasFinal {
		return final, nil
	}
	return AssistantMessage{}, &Error{
		Code:    ErrorStreamClosed,
		Message: "stream closed before terminal event",
	}
}

func errorFromEvent(event Event, err error) error {
	if err != nil {
		return ensureStreamError(err)
	}
	message := event.Error
	if message == "" {
		message = "stream error"
	}
	code := ErrorStream
	if event.StopReason == StopReasonAborted {
		code = ErrorAborted
	}
	final := AssistantMessage{StopReason: event.StopReason}
	if event.FinalMessage != nil {
		final = *event.FinalMessage
	}
	return &GenerationError{
		Final: final,
		Err:   &Error{Code: code, Message: message},
	}
}

func terminalError(code ErrorCode, err error, fallback string) *Error {
	if err == nil {
		return &Error{Code: code, Message: fallback}
	}
	var streamErr *Error
	if stderrors.As(err, &streamErr) {
		return streamErr
	}
	return &Error{Code: code, Message: err.Error(), Err: err}
}

func ensureStreamError(err error) error {
	var generationErr *GenerationError
	if stderrors.As(err, &generationErr) {
		return generationErr
	}
	var streamErr *Error
	if stderrors.As(err, &streamErr) {
		return streamErr
	}
	return &Error{Code: ErrorStream, Message: err.Error(), Err: err}
}

func mapStreamStateError(err error) error {
	if err == nil {
		return nil
	}
	if stderrors.Is(err, streamstate.ErrClosed) || stderrors.Is(err, streamstate.ErrTerminated) {
		return &Error{Code: ErrorStreamClosed, Message: err.Error()}
	}
	return err
}
