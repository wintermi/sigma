# Release notes: sigma v1.1.0

This is the maintainer-facing release note for `sigma` v1.1.0. For the
itemized change list see [CHANGELOG.md](../CHANGELOG.md); for the validation
commands and pre-tag checklist see [RELEASING.md](../RELEASING.md).

## Release summary

`sigma` v1.1.0 is the first minor release on the v1 stable API. It makes no
breaking change to the API defined in [Versioning and
compatibility](../README.md#versioning-and-compatibility).

The release stops credentials from reaching hosts and accounts they were not
meant for, corrects authentication and routing on Amazon Bedrock, Google
Vertex, GitHub Copilot, and Azure, keeps OpenAI Codex WebSocket continuations
alive across turns, lets tool validation accept the schemas MCP servers, zod,
and Pydantic publish, classifies more relayed failures correctly, and removes
quadratic costs from streaming, tool validation, and embedding batches. Read
the [upgrade notes](#upgrade-notes) before moving from v1.0.0.

### Credential safety and routing

- A provider package's `WithBaseURL` now applies to built-in text, embedding,
  and image models. Built-in models kept their catalog endpoint, so requests
  went to the public provider host with the caller's credential.
  `openai.WithDefaultBaseURL`, `anthropic.WithDefaultBaseURL`, and
  `google.WithDefaultBaseURL` set an endpoint only for models that name none.
- GitHub Copilot uses the configured `EnterpriseDomain` for refresh and request
  routing, normalized to its lowercase host, so a GitHub Enterprise token is no
  longer sent to public `api.github.com`.
- Radius `RestoreTextModels` rejects a cached catalog whose base URLs are not on
  the configured gateway's origin.
- A stored OAuth credential changed or deleted during a refresh no longer lets
  the request fall back to an environment API key billed to another account.
- Built-in Claude models resolve `ANTHROPIC_AUTH_TOKEN`, then
  `ANTHROPIC_OAUTH_TOKEN`, then `ANTHROPIC_API_KEY`, as documented, so an API
  key no longer overrides a configured gateway or OAuth token.
- Google Vertex providers read only `GOOGLE_CLOUD_API_KEY`, so a Gemini API key
  in the environment no longer overrides ADC.

### Amazon Bedrock

- Requests are signed with `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, and
  `AWS_SESSION_TOKEN` instead of sending the access key ID as a bearer token.
  Catalog models list `AWS_BEARER_TOKEN_BEDROCK` as their API key.
- Request static credentials win over a client auth resolver, and
  shared-profile credentials are cached until the credentials or config file
  changes.
- The region is taken from an explicit endpoint, and FIPS and China hosts are
  recognized.
- Claude with thinking no longer receives `temperature` or a `TopP` below 0.95,
  signed thinking blocks without text are replayed, and `ToolChoice` none keeps
  a `toolConfig` when the history has tool turns.
- Embeddings through an inference profile ARN use the request format of the
  model the profile serves.
- Mid-stream errors report the exception's message, not its raw JSON.

### OpenAI Responses and Codex

- Codex WebSocket sessions keep their `previous_response_id` continuation after
  a text reply and when `max_output_tokens` changes, retry once on a new
  connection when a cached one fails, and check continuations without copying
  the conversation.
- Earlier assistant messages and tool calls replay with the status OpenAI
  returned, so GPT-6.2 no longer drops the following reasoning as
  `prefix_mismatch`.
- Codex GPT-6 models send the first reasoning effort as `reasoning.effort`, and
  requests without a reasoning level no longer replay earlier turns' efforts.
- Grammar tool calls replayed to another model omit their item ID, and grammar
  tool input streams in linear time.

### Google

- Vertex `us` and `eu` multi-region requests go to the
  `aiplatform.{us,eu}.rep.googleapis.com` hosts.
- `xhigh` is sent as `thinkingLevel: "XHIGH"`.
- Mid-stream errors are classified by their HTTP status code, and Vertex auth
  failures on a lost connection are retried.
- Imagen responses without images report a content filter or a
  `*ProviderError`, and Vertex image responses over 64 MiB fail with the typed
  size error.
- Streams drop unsigned empty text parts.

### Other providers

- Azure OpenAI Responses reads its endpoint, API version, and deployment map
  from the environment.
- OpenRouter treats an empty `stop` with a failed `native_finish_reason` as a
  retryable error, reports failed image generations as errors, and no longer
  sends test routing preferences for `openai/gpt-4o-mini`.
- Strict tools are sent as strict to DeepSeek, Groq, Hugging Face, Z.ai, Ant
  Ling, Cloudflare Workers AI, Xiaomi, and the Qwen Token Plan providers.
- GitHub Copilot Chat Completions keeps `reasoning_opaque` reasoning state.
- Baseten and Cloudflare AI Gateway Anthropic Messages send session-affinity
  headers, and Ant Ling streams report usage.
- Anthropic Messages no longer asks always-thinking models to disable thinking,
  keeps a Draft 7 or 2020-12 `$schema` on non-strict tools, and continues
  message threads after an empty reply.
- Mistral joins text blocks with a newline, Vercel AI Gateway replays unsigned
  thinking as thinking, Cloudflare Workers AI tool-call turns carry empty
  content, and xAI Grok 4.5 offers `xhigh`.
- Radius reports thinking and 1-hour cache-write tokens, and Radius and GitHub
  Copilot device-code logins no longer spin or stall.

### Tools and validation

- A `$ref` that names no schema rejects the value instead of failing the whole
  schema, so a dangling definition in one union branch no longer breaks every
  call.
- A null for an optional property is treated as omitted when the property is
  reached through or nests a `$ref`.
- Boolean schemas `true` and `false` are accepted as subschemas, and `$ref`
  fragments are percent-decoded.
- `CoercePrimitives` wraps a single value for an array inside `anyOf` or
  `oneOf`, and no longer overflows the stack on recursive array schemas.
- Persistence accepts tool results with empty text, and replay keeps results
  whose call ID an earlier failed turn reused.

### Errors and retries

- Context-overflow classification requires overflow wording that names the
  context window, and `request_too_large` matches only as a whole identifier.
- Relayed timeouts, terminated connections, throttling, and gateway failures
  without an HTTP status are retried.
- ChatGPT subscription usage limits are quota errors and are not retried.
- `x-should-retry: true` no longer retries a successful response.

### Performance

- Streams accumulate text, thinking, and tool arguments in linear time and
  memory, and decode partial tool arguments less often past 1 KiB.
- Tool validation summarizes the offending value only for the error it returns.
- Base64 image and document data is checked by scanning instead of decoding.
- Request methods on a nil `*Client` no longer copy the model catalog.
- `EmbedBatch` looks up each input in the cache once and merges split batches
  in one pass.

### Default registry and embeddings

- Model refreshes on a nil `*Client` update the default registry, and
  `NewEmbeddingEmbedder` and `NewInMemoryRetrievalIndex` with a nil client use
  it.
- `EmbedBatch` progress for split inputs reports the caller's input index, and
  a parallel batch cancelled while waiting returns `ErrAborted`.

### Catalog and documentation

- OpenCode Go adds `longcat-2.5`, and the retired OpenCode `longcat-2.0` and
  `longcat-2.5-free` rows are removed.
- `docs/concepts.md` replaces `docs/typescript-concepts.md`, and
  `docs/source-capability-map.md` is renamed to `docs/capability-map.md`.

## Added

- `ThinkingLevelMax` for the `max` reasoning level, which
  `ReasoningBudgetForContext` budgets like `xhigh`.
- `Usage.Clone`.
- `openai.WithDefaultBaseURL`, `anthropic.WithDefaultBaseURL`, and
  `google.WithDefaultBaseURL`.
- OpenCode Go `longcat-2.5`.

## Compatibility

### Upgrade notes

- Built-in models now follow a configured provider `WithBaseURL`. Drop the
  option if built-in models should keep their catalog endpoints; on `openai`,
  `anthropic`, and `google`, `WithDefaultBaseURL` sets an endpoint only for
  models without one.
- Google Vertex API-key auth from the environment must set
  `GOOGLE_CLOUD_API_KEY`; `GOOGLE_API_KEY` is read only by the Gemini API
  provider.
- Amazon Bedrock request static credentials (`WithRequestStaticCredentials`)
  now win over a client auth resolver. Set no request static credentials to
  keep using the resolver.
- GitHub Copilot's configured `EnterpriseDomain` now takes precedence over a
  stored credential's domain.
- `ThinkingLevelOff` fails with `ErrInvalidOptions` on Anthropic Messages models
  that cannot turn thinking off, such as the Kimi Coding K3 rows.
- Callers that name OpenCode `longcat-2.0` or `longcat-2.5-free` must move to
  `longcat-2.5`.
- ChatGPT subscription usage limits are no longer retried, and request errors
  that only mention a limit near "context" are no longer context overflow.
- `PartialToolCall.ProviderMetadata["arguments"]` is refreshed on every delta up
  to 1 KiB and then each time the text grows by an eighth.
- Links to `docs/typescript-concepts.md` and `docs/source-capability-map.md` no
  longer resolve.

### Serialization boundary

- Histories written by v1.0.0 remain loadable without migration.
- `MarshalRequest` and `ValidateRequest` now accept tool results with empty
  text.

### Provider behavior

- Strict tools now constrain arguments on the providers listed above that
  accept strict function tools. Tools without the strict marker are unchanged.
- OpenCode Go `longcat-2.5` is priced like `longcat-2.0` until OpenCode
  confirms its price.

## Deferred work

- Confirm OpenCode's price for `longcat-2.5`.
- Deferred work continues to be tracked in [TODO.md](../TODO.md).

## Validation status

Validated on 2026-11-29 with:

- `mise run go:generate` with no generated metadata drift.
- `mise run ci`.
- `git diff --check`.
