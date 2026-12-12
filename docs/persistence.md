# Request persistence

Sigma request persistence uses the public `sigma.Request` JSON shape. Store a
request with `sigma.MarshalRequest`, load it with `sigma.UnmarshalRequest`, and
pass the decoded value to `Client.Complete` or `Client.Stream`.

```go
data, err := sigma.MarshalRequest(req)
if err != nil {
	return err
}

req, err = sigma.UnmarshalRequest(data)
if err != nil {
	return err
}

final, err := client.Complete(ctx, model, req)
```

The JSON field names on `Request`, `Message`, `ContentBlock`, and `Tool` are
part of the [stable API](../README.md#versioning-and-compatibility).
`MarshalRequest` writes the request directly, without a version envelope.

## Validation

Both helpers validate the conversation. `UnmarshalRequest` also rejects unknown
struct fields. Provider metadata, tool arguments, and schema objects remain
open to additional keys.

- Use supported roles and content types. Only assistant messages carry
  assistant provenance and stop reasons. Use a recognized stop reason.
- Use `base64` or `url` for [image input](images.md#image-input).
- Give each tool call a unique ID within its assistant message. A tool result
  must match an earlier call. If a later turn reuses an ID, the result belongs
  to the most recent preceding call with that ID.
- An empty assistant text block needs a `Signature`, a `ProviderSignature`,
  or Anthropic hosted-result metadata. Tool results can contain empty text.
- Tool schemas supplied as `[]byte`, `json.RawMessage`, or `*json.RawMessage`
  must encode JSON objects. Sigma writes the object directly. A quoted object,
  an array, or `null` fails validation.

Provider-authored tool arguments use `json.Number`, including partial or
canceled output. Persistence keeps their exact JSON spelling. See
[numeric tool arguments](tools.md#numeric-arguments) for conversion guidance.

## Responses reasoning

Saving a thinking block and sending it back to the provider are separate
steps. Preserve the assistant's provider, API, and model along with the whole
block. Sigma reads the item ID from `ProviderMetadata["id"]`, falling back
to `item_id`. Sigma records the original storage decision in
`ProviderMetadata["responses_stored"]`. This flag and the ID can preserve a
block without a summary even when a routed model records its catalog API.
Older OpenAI and Azure Responses histories can retain these blocks with
just the ID and source fields.

Replay requires matching provider, API, and model. Sigma can replay
encrypted content even if the original request disabled storage. Without
encrypted content, the provider must be able to look up the exact item ID.
An ID that needs rewriting cannot be used for this lookup.

| Original `responses_stored` metadata | When can Sigma replay by ID alone? |
| --- | --- |
| `true` | The new request enables storage, including the default for deferred submissions. |
| `false` or malformed | Never. Enabling storage later cannot store an earlier item. |
| Missing from an older history | The new request explicitly sets `store: true`. The deferred default alone is insufficient. |

Sigma omits unresolved items from the outgoing request and leaves saved
history intact. For [deferred requests](streaming.md#deferred-requests), keep
the latest handle so a poll reporting `store: false` carries forward even when
later responses omit the field.

## Chat Completions reasoning

Sigma replays reasoning details only when the source provider, API, and model
are present and match the target. Valid `openai_reasoning_details` take
precedence over legacy tool-call `reasoning_details`. Without details, same-model
replay uses the field recorded in `ProviderMetadata["reasoning_field"]`.
Histories without source fields still retain ordinary text, calls, and results.

## Tool replay

Responses request serialization reserves existing native item IDs before
allocating distinct synthetic IDs for messages, reasoning, and tool calls.
A deterministic request-local mapping preserves call/result associations when
wire IDs require normalization, including grammar and deferred tools. Persist
and match the original history IDs; normalized wire IDs are not a migration of
the conversation.

Anthropic hosted-tool results use an `anthropic_hosted_replay` entry inside a
preceding block's `ProviderMetadata`. Preserve the entire content block and its
metadata, including ordered `results_after` entries and source provider/API/model.
Compatible replay validates these associations locally; incompatible or missing
provenance omits hosted calls and results. Old histories remain readable, but
results discarded before this metadata was captured cannot be reconstructed.

Persistence retains failed and aborted messages as saved. At provider dispatch,
non-Responses adapters keep only their nonblank visible text and remove their
reasoning, tool calls, associated results, and deferred-tool markers. Responses
omits the whole failed turn. Neither path changes the stored request. Anthropic
also omits blank text after cleaning, including foreign signature-only blocks;
valid signed thinking and empty tool results remain serializable.

## Appending assistant turns

Convert the final `AssistantMessage` into a `Message`. Use the registered
model's API and the final tool-call IDs, which may differ from early deltas.

```go
history = append(history, sigma.Message{
	Role:                  sigma.RoleAssistant,
	Content:               final.Content,
	Provider:              final.Provider,
	API:                   model.API,
	Model:                 final.Model,
	StopReason:            final.StopReason,
	ProviderThinkingLevel: final.ProviderThinkingLevel,
	Usage:                 final.Usage,
})
```

For tool loops, append the assistant message first, then append one
`sigma.ToolResult` or `sigma.ToolError` for each tool call you executed. See
[Tools](tools.md).

When a caller-owned tool execution has its own token usage, attach it to the
tool-result message before persisting it:

```go
result := sigma.ToolResult(call.ID, output)
result.Usage = &sigma.Usage{
	InputTokens:  toolInputTokens,
	OutputTokens: toolOutputTokens,
	Provider:     toolProvider,
	Model:        toolModel,
}
history = append(history, result)
```

Tool-result usage is execution-local metadata. Sigma preserves it through
persistence and model handoff but does not send it to providers or include it
in request-token estimates, model-turn cost accounting, or evaluation usage
totals. It is distinct from `Usage.ToolUseInputTokens`, which records
provider-reported tool or connector input tokens on an assistant turn.

For canceled streams, only persist the aborted assistant message if the partial
content was visible to the user or needed for a later continue request. See
[Cancellation](cancellation.md).

Persisting assistant usage is optional. When present on the latest successful
assistant message, `sigma.EstimateRequestTokens` uses it as an anchor and only
estimates messages that follow it. Tool-result usage is preserved but never
used as an anchor. Usage on user and developer messages is rejected by
`ValidateRequest`.

## Storage concerns

Persisted requests can become large. Base64 image blocks expand binary data and
should usually be stored out-of-band with only a stable reference in your
application data, unless the provider requires inline image bytes for replay.

Do not store credentials in persisted requests. API keys, OAuth access tokens,
session cookies, and Authorization headers belong in an `AuthResolver`, request
options, or your application's secret store. `MarshalRequest` only covers
conversation context and tool definitions; it does not include client options or
credential callbacks.

Apply your own redaction policy before storing user messages, tool results, and
provider metadata. Tool outputs often contain secrets from external systems, and
provider metadata may include opaque continuation handles or signatures. Those
values can be necessary for provider continuity, but they should be treated as
sensitive application data.

This package does not implement a database layer and does not encrypt persisted
data. Choose storage, retention, redaction, access control, and encryption at
the application boundary.
