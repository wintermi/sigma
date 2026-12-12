# Tools

Tools are provider-neutral JSON Schema-compatible definitions passed on
`sigma.Request.Tools`. Models request tools by returning assistant
`ContentBlockToolCall` blocks.

```go
tools := []sigma.Tool{{
	Name:        "weather",
	Description: "Look up current weather for a city.",
	InputSchema: sigma.Schema{
		"type": "object",
		"properties": map[string]any{
			"city": map[string]any{"type": "string"},
			"units": map[string]any{
				"type": "string",
				"enum": []any{"celsius", "fahrenheit"},
			},
		},
		"required":             []any{"city"},
		"additionalProperties": false,
	},
}}
```


## Numeric Arguments

Provider-authored JSON numbers in `ToolCall.Arguments`, `ContentBlock.ToolArguments`,
and decoded partial argument metadata use `json.Number`. This preserves large
integers, decimals, and exponent spellings through streaming, cancellation,
persistence, validation, and replay. Migrate assertions against `float64` to
`json.Number`; choose a conversion explicitly when executing a tool:

```go
number, ok := args["record_id"].(json.Number)
if !ok {
	return fmt.Errorf("record_id must be a JSON number")
}
recordID, err := number.Int64()
if err != nil {
	return fmt.Errorf("record_id must fit int64: %w", err)
}
```

Use `number.String()` or a decimal/big-number representation when the destination
requires more precision. `Float64()` is available when rounding is acceptable.
Typed usage counters and cost fields are unchanged. Malformed or incomplete
arguments retain the existing raw-text or conservative partial-object fallback.

## Provider-Defined Tools

Some providers expose server-side tools that the provider executes itself.
Declare those with the provider helper packages:

```go
tools := []sigma.Tool{
	openai.Tools.WebSearch(openai.WithSearchContextSize("low")),
	anthropic.Tools.CodeExecution(),
	google.Tools.GoogleSearch(google.WithWebSearch()),
}
```

Provider-defined tools are declaration-only in Sigma. Sigma serializes them to
native provider payloads, but it does not auto-execute or replay them through
the local tool loop below. OpenAI Responses, Anthropic Messages, Google
Generative AI, and Mistral Conversations support provider-defined tool
declarations. Mistral supports server-executed web search, premium web search,
and document-library tools. OpenAI Chat Completions and Bedrock Converse return
a `*sigma.Error` with the `sigma.ErrorUnsupported` code if a provider-defined
tool is supplied.

Anthropic captures hosted web-search, web-fetch, and code-execution result blocks
in `ContentBlock.ProviderMetadata["anthropic_hosted_replay"]`. This includes bash
and text-editor execution variants, encrypted content, errors, empty results,
and unknown fields within these supported blocks. Save final content intact and
record the source provider, API, and model on the containing assistant message.
Replay places results immediately after their original anchor, even if a blank
text anchor is omitted, and preserves server-call IDs and passthrough fields.
Mismatched or missing provenance omits hosted calls and results; malformed
compatible associations fail locally with `ErrorInvalidRequest`. Results already
discarded by older versions cannot be recovered.

## Replaying tool results

Use the final call ID when returning a result. Chat Completions, Anthropic,
Google, and Bedrock group delayed results with the matching assistant turn
before dispatch. A real result that arrives after an intervening message
still answers the call. If a later turn reuses an ID, the result answers the
most recent preceding call. Google keeps parallel results in call order when
the route omits IDs.

Sigma supplies synthetic results only for unanswered successful calls.
Failed or aborted calls lose their results and deferred-tool markers.
Non-Responses routes keep nonblank visible text from those turns. Responses
omits the entire failed turn. The handoff helpers apply the same repair rules
without changing saved history.

Developer instructions between calls and results retain their order after
the exchange. Sigma converts unsupported developer roles and inserts an
assistant bridge when required. Handoff reports include the original source
indices and the final positions of inserted messages.

Content copies and replay preserve empty argument objects and lists, including
nested containers. Nil Go slices retain `null`, while non-nil empty slices retain
`[]`; this also applies to ordinary lists in provider options, metadata, and
credentials. Existing byte-slice and raw-JSON conventions are unchanged.
Explicit `null` values remain `null`; histories already changed
by earlier versions are not migrated. Chat Completions preserves safe nonempty
tool-call IDs up to 40 characters and maps other IDs consistently across function
calls, custom calls, and results using a readable prefix and a hash of the complete
source ID. These transformed wire IDs may differ from earlier releases; stored
history is unchanged.

## Tool Loop

```text
Request{Messages, Tools}
  -> model returns AssistantMessage with StopReasonToolCalls
  -> app validates each ToolCall
  -> app runs local tool
  -> app appends ToolResult or ToolError
  -> next Client.Complete or Client.Stream call
```

Sigma validates and serializes the provider-neutral shapes. Your application
owns tool execution, authorization, side effects, retries, and result redaction.

## Validating Calls

Use `sigma.ValidateToolCall` before running a model-emitted call:

```go
for _, call := range calls {
	args, err := sigma.ValidateToolCall(tools, call)
	if err != nil {
		messages = append(messages, sigma.ToolError(call.ID, sigma.ToolErrorMessage(call, err)))
		continue
	}
	result, err := runTool(call.Name, args)
	if err != nil {
		messages = append(messages, sigma.ToolError(call.ID, err.Error()))
		continue
	}
	messages = append(messages, sigma.ToolResult(call.ID, result))
}
```

`ValidateToolCall` supports the common subset providers emit for tool schemas:
`type`, `properties`, `patternProperties`, `required`, `enum`, `items`
(including array-form tuple items with `additionalItems`), `prefixItems`,
`additionalProperties`, `minItems`, `maxItems`, `uniqueItems`,
`minProperties`, `maxProperties`, `minimum`, `maximum`, `exclusiveMinimum`,
`exclusiveMaximum` (numeric, or the draft-04 boolean form), `multipleOf`,
`minLength`, `maxLength`, `pattern`, `not`, `anyOf`, `oneOf`, `allOf`,
`const`, and `if`/`then`/`else`. Numeric bounds and `multipleOf` compare exact
decimal values.
It resolves local JSON Pointer `$ref` values, including `$defs`/`definitions`
and recursive schemas. Patterns run on Go's RE2 engine with ECMAScript `\uXXXX`
escapes translated; lookaround and backreferences, which RE2 cannot express, are
treated as annotations rather than failing validation.
It strictly evaluates `date`, `time`, `date-time`, `email`, `uri`, `uuid`,
`hostname`, `ipv4`, and `ipv6` formats; unknown formats remain annotations.
External, file, and network references are rejected locally. Other unsupported
JSON Schema keywords remain outside Sigma's validation contract.

When a generator emits both `prefixItems` and array-form `items`, Sigma uses
`prefixItems` for positions and `additionalItems` for the remaining elements.
The redundant `items` array must contain schema objects or booleans.

Supported constraints apply to the value's type even when a schema branch does
not repeat `type`. Only an explicit `type` restricts primitive types:
`properties`, `required`, and `additionalProperties` constrain object values,
and `items` constrains array values without requiring a container type. For
example, `anyOf` allowing a string or array alongside numeric `items` accepts a
string or an array of numbers, but rejects invalid array elements. Nested
coercion follows the actual container; explicit primitive coercion remains
opt-in. Optional-null normalization also respects these semantics.
This includes numeric bounds and string length, pattern, and
format constraints in `$ref` siblings and composed schemas. Previously accepted
out-of-range arguments may therefore fail validation. Exact numeric comparisons
remain lossless, including numbers nested in objects and arrays compared by
`const`, `enum`, and composed constraints such as `not`. Equivalent spellings
such as `1`, `1.0`, and `1e0` compare equally; object key membership and array
order remain significant. Opt-in primitive coercion resolves local references
against the original schema root, including nested unions and recursive
structures, preserves already-valid union values, and validates the result
against the complete schema. Coercion follows up to 256 nested `$ref` entries
on a single path to bound recursive array wrapping. References in sibling
elements count independently.
Coercion does not mutate caller-owned schemas or arguments.

Models often send `null` for an optional property they mean to omit. For every
tool, `ValidateToolCall` treats a `null` in an optional property whose schema
rejects null as omission, so `{"limit": null}` against an optional integer
validates without `limit`; nullable properties keep their explicit `null`, and
required properties still fail. With `CoercePrimitives`, a single value sent for
an `array` property becomes a one-item array, so `{"paths": "a.txt"}` becomes
`{"paths": ["a.txt"]}`.

## Strict Tool Schemas

For routes that already support strict function tools, opt in with boolean
provider metadata:

```go
tool := sigma.Tool{
	Name: "weather",
	InputSchema: sigma.Schema{
		"type": "object",
		"properties": map[string]any{
			"city":  map[string]any{"type": "string"},
			"units": map[string]any{"type": "string"},
		},
		"required": []any{"city"},
	},
	ProviderMetadata: map[string]any{"strict": true},
}
```

Sigma sends a derived schema copy with closed objects and every property
required. Originally optional non-nullable properties become nullable on the
wire, and `ValidateToolCall` maps provider-emitted `null` placeholders for
those properties back to omission, as it does for every tool. The original
schema and arguments are not mutated.

Nullability respects the intersection of `type`, `enum`, `const`, and supported
`anyOf` constraints; an unconstrained property accepts null. Local normalization
uses validation against the original property schema and propagates malformed
schema errors. Valid explicit nulls, required properties, reference guards, and
caller-owned schemas and arguments are preserved. For example, an optional
`type: ["string", "null"]` property with `enum: ["x"]` treats a provider-emitted
null as omission, while an optional `{}` property retains it.

Strict derivation is available on strict-capable OpenAI-compatible Chat
Completions models, Responses routes, Mistral Conversations, Gemini 3 and later
models on Google and Vertex, and capability-gated Anthropic Messages models. Built-in direct Anthropic models advertise
support; custom models and compatible endpoints can use
`AnthropicMessagesCompat.SupportsStrictTools` or
`anthropic.MessagesCompat.StrictTools`. Strict derivation rejects schemas that
cannot be converted safely, including references, composed object or array
unions, tuples, conditionals, pattern properties, schema-valued additional
properties, and nodes with no `type`, `anyOf`, or `enum` (such as `{}` or a bare
`const`), before provider dispatch. Anthropic Messages also rejects the
keywords Claude's strict mode does not accept: `minimum`, `maximum`,
`exclusiveMinimum`, `exclusiveMaximum`, `multipleOf`, `maxItems`, `uniqueItems`,
`minContains`, `maxContains`, `minProperties`, `maxProperties`, `minItems` other
than 0 or 1, and `format` values other than `date-time`, `time`, `date`,
`duration`, `email`, `hostname`, `uri`, `ipv4`, `ipv6`, and `uuid`. Omitted or
false strict metadata preserves the original schema, and other provider routes
remain unchanged.
Responses routes send `strict: false` for those tools, because the Responses
API treats an omitted `strict` as `true`.

On Gemini, a request with a strict tool also sets the `VALIDATED` function
calling mode, in which Gemini validates calls with constrained decoding and the
model can still answer in text. A `none` or `any` tool choice, or a caller
`toolConfig` or `functionCallingConfig` provider option, takes precedence. A
boolean `supportsStrictTools` in the model's `ProviderMetadata` overrides the
version check, as for a Gemini model served under an ID without its version.
The `parameters` tool schema format cannot express the nullable types a strict
schema uses, so with it strict metadata is ignored.

## Streaming Tool Calls

Tool calls can stream as `toolcall_delta` events. The arguments are not
guaranteed to be valid JSON until the final `toolcall_end` event or final
assistant message.

```go
case sigma.EventKindToolCallDelta:
	if event.PartialToolCall != nil {
		arguments[eventIndex(event)] += event.PartialToolCall.ArgumentsDelta
	}
case sigma.EventKindToolCallEnd:
	call := *event.ToolCall
```

Use `ContentIndex` to track interleaved tool calls.

## Persisting Tool Results

Append the assistant turn first, then one `sigma.ToolResult` or
`sigma.ToolError` per executed call. See [request validation](persistence.md#validation)
for the rules on IDs, raw schemas, and empty results.

## Provider Coverage

Tool support varies. OpenAI-compatible, OpenAI Responses, Anthropic, Mistral,
Google, and Bedrock paths have fixture coverage, but not every provider supports
strict schemas, partial JSON, or provider signatures. Check
[provider parity](provider-parity.md) before relying on provider-specific tool
behavior.

Anthropic Messages rejects root `anyOf`, `oneOf`, and `allOf` in tool schemas,
so non-strict Anthropic tools are sent as a root object schema with only
`properties`, `required`, `additionalProperties`, `$defs`, and `definitions`.
Other root keywords, such as a root `description`, are omitted.

Gemini ignores `const` in `parametersJsonSchema`, so Google and Vertex send
string and number `const` values as single-value `enum`s. Literal data such as
`default` and `examples` is left unchanged.

The runnable [tools example](../examples/tools/main.go) demonstrates validation,
tool errors, and retry through the next model turn.
