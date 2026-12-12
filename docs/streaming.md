# Streaming

Text generation is stream-first. `Client.Stream` dispatches to a registered
`TextProvider`, and `Client.Complete` collects that stream into an
`AssistantMessage`.

```go
stream := client.Stream(ctx, model, sigma.Request{
	Messages: []sigma.Message{sigma.UserText("Explain sigma in one sentence.")},
})
defer stream.Close()

for event := range stream.Events() {
	switch event.Kind {
	case sigma.EventKindTextDelta:
		fmt.Print(event.DeltaText)
	case sigma.EventKindThinkingDelta:
		// Usually hidden unless your UI exposes reasoning.
	case sigma.EventKindToolCallDelta:
		// Accumulate by ContentIndex; JSON arguments may be partial.
	case sigma.EventKindDone:
		// Successful terminal event.
	case sigma.EventKindError:
		// Terminal event with Event.Error and a final message.
	}
}
if err := stream.Err(); err != nil {
	return err
}
final, ok := stream.Final()
_ = final
_ = ok
```

`Stream.Events` is single-consumer. If multiple components need events, have one
goroutine read the stream and fan out copies in your application.

Responses, Azure Responses, and Codex SSE/WebSocket routes keep one public text
block per output item. Output-text and refusal parts are assembled in provider
content-index order without separators. Part-completion events update only their
part; complete item and terminal snapshots replace the complete assembled text
once. A terminal event that omits content preserves accumulated text. Final-only
and deferred Responses decoding follow the same rule. Public content indexes,
phases, signatures, stop reasons, and usage retain their existing meanings.

## Event Order

Providers emit provider-neutral events:

- `start`
- `text_start`, `text_delta`, `text_end`
- `thinking_start`, `thinking_delta`, `thinking_end`
- `toolcall_start`, `toolcall_delta`, `toolcall_end`
- `done`
- `error`

Content events may be interleaved. Track state by `Event.ContentIndex` instead
of assuming all text arrives before all tool calls or thinking blocks.

Track a live call by content index. Google, Vertex, and Chat Completions
supply a fallback ID when the provider omits one. A Chat Completions ID
can arrive after the first delta and replace that fallback. Use the final
opaque ID when saving a call or sending its result.

```go
textByIndex := map[int]string{}

for event := range stream.Events() {
	if event.Kind != sigma.EventKindTextDelta || event.ContentIndex == nil {
		continue
	}
	textByIndex[*event.ContentIndex] += event.DeltaText
}
```

Terminal events carry `FinalMessage`. `Stream.Final` returns the same final
assistant message when the provider recorded one.

Incremental `ToolCall` and `PartialToolCall` payloads contain independent copies
of JSON-compatible arguments and metadata, including nested containers and exact
JSON numbers. Mutating these event values does not change later events, provider
state, or successful/aborted final arguments. Empty argument objects remain
objects. Opaque Go objects remain caller-owned; terminal `FinalMessage` and
`Stream.Final` continue to refer to the same recorded result.

Built-in adapters decode partial tool arguments into
`PartialToolCall.ProviderMetadata["arguments"]` on every delta up to 1 KiB of
argument text. Beyond that, the value is decoded again each time the text grows
by an eighth and is attached only to the deltas where it was refreshed, so each
copy reflects the text at that delta; `argumentsText`, `ArgumentsDelta`, and the
final tool-call arguments are always exact. Tool-call blocks in a non-terminal
`PartialMessage` carry the accumulated argument text when the adapter streams
text, rather than a decoded copy.

Every non-terminal event carries `PartialMessage`. Its stop reason defaults to
`StopReasonPending` while generation remains in progress; the initial `start`
event carries an empty pending snapshot before any content blocks arrive. A
provider-supplied non-empty partial stop reason is preserved.

Use partial messages only for live display or transient state. Persist the
terminal `FinalMessage` or `Stream.Final` result, whose stop reason records how
generation actually ended.

## Collecting

Use `sigma.Collect` when the caller does not need incremental events:

```go
final, err := sigma.Collect(ctx, client.Stream(ctx, model, req))
```

`Client.Complete` is the same pattern behind the client API:

```go
final, err := client.Complete(ctx, model, req)
```

`Client.CompleteText` is intentionally stricter. It returns only final text and
errors if the assistant produced thinking blocks, image blocks, or tool calls,
so non-text output is not silently discarded.

## Sources And Citations

Grounded or citation-bearing provider responses may include source metadata on
the final assistant message or citations on individual content blocks. Use the
typed accessors instead of reading provider metadata maps directly:

```go
final, err := client.Complete(ctx, model, req)
if err != nil {
	return err
}

for _, source := range final.Sources() {
	fmt.Println(source.Title, source.URL, source.URI)
}
for _, citation := range final.Citations() {
	fmt.Println(citation.Title, citation.URL, citation.CitedText)
}
```

The returned entries are copied views over provider metadata. Rendering,
ranking, de-duplication, and provider-specific citation policy remain
application-owned.

## Backpressure And Closing

Streams use a small event buffer. Providers can emit one unread event, but a
slow consumer applies backpressure after that. Call `stream.Close()` when a UI
or caller stops reading early.

Terminal acceptance commits the result before event delivery. If parent or
collector cancellation, or explicit closure, interrupts blocked terminal
delivery, `Final` and `Err` keep that accepted outcome. The undeliverable terminal
event is abandoned, already queued events remain readable, and `Events` closes
before `Done`. Collectors return the accepted result even when their context is
canceled. This contract also applies to image streams.

Anthropic Messages requires `message_start`, `message_stop`, and a nonempty
provider stop reason for successful completion, including empty output.
Incomplete streams preserve partial content and usage and classify as transient
stream failures. Sigma does not automatically retry after streamed output.

Bedrock Converse likewise requires `message_stop` and a nonempty recognized
stop reason. A missing reason is checked after trailing metadata is consumed,
preserving received usage and partial output in the error result. Missing
completion evidence is transient with retry advice, without automatic replay;
transport errors and cancellation retain precedence.

Cancellation is controlled by `context.Context`; see [Errors](errors.md) and
[Cancellation](cancellation.md).

Google and Vertex text streams blocked at the prompt level finish with `done`
and `StopReasonContentFilter`, retaining prompt feedback and usage. Candidate
finish reasons `MALFORMED_FUNCTION_CALL` and `UNEXPECTED_TOOL_CALL`, as well as
`OTHER`, `FINISH_REASON_UNSPECIFIED`, and unrecognised reasons, finish with
`error` and `StopReasonError`; `Complete` and `CompleteText` return a
`ProviderError` wrapping `ErrProviderResponse`. These failures are non-retryable
and retain partial output, usage, and the raw finish reason. A stream with no
prompt-block or candidate-terminal evidence still reports premature EOF.

Anthropic hosted-result metadata is available on final content blocks. Incremental
event kinds are unchanged; persist final content to preserve the complete replay
sequence. Anthropic filters blank text when preparing subsequent requests.

## Persistence

[Append the final assistant message](persistence.md#appending-assistant-turns)
to your history before saving the request with `sigma.MarshalRequest`. Keep
signatures and hosted-tool metadata even on empty text blocks.

## Chat Completions finish reasons

A `tool_calls` finish with visible text and no invocation returns
`StopReasonEndTurn`. The original finish reason remains in provider metadata.
An empty tool finish, an incomplete call identity, or a legacy `function_call`
delta carrying a name or arguments returns a provider error. Empty legacy
placeholders are ignored.

When OpenRouter reports a normal stop without text or calls, check the
native reason in `ProviderMetadata["native_finish_reason"]`. Filter and
guardrail stops map to `StopReasonContentFilter`. Output limits map to
`StopReasonMaxTokens`. A context overflow returns an error so
[routing](routing.md) can suggest a model with a larger context window.

## Alternatives and interrupted results

Sigma returns one assistant result. Chat Completions `n` and Google/Vertex
`generationConfig.candidateCount` may be omitted or set to numeric one. Other
supplied values return `ErrInvalidOptions`, including values introduced by raw
overrides or Google payload hooks. Parsers isolate alternative index zero even
if another index arrives first; response-level usage and provider errors remain
visible.

Radius streams that end without a terminal event return the accumulated partial
message and a transient, retryable error. Retrying after response-body delivery
remains the caller's responsibility.

## Deferred requests

For direct OpenAI Responses, call `client.SubmitDeferred(ctx, model, req)`
to start a background request. Save the returned `DeferredResponse.Handle`
intact, including its provider metadata. Use the latest handle for each call.

- `client.FetchDeferred(ctx, handle)` checks the status once. Your application
  chooses the polling interval.
- `client.CancelDeferred(ctx, handle)` requests cancellation. Check the returned
  status because the response may have completed in the meantime.
- When `Message` is present, use it as the final assistant output.

`Options.Timeout` covers authentication, retries, and body decoding for each
operation. Resolve credentials again when resuming a saved handle. The handle
retains conversion, service-tier, and storage metadata without credentials or
auth-derived endpoints. See [Responses reasoning](persistence.md#responses-reasoning)
for the effect of storage on later turns.
