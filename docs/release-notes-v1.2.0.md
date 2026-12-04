# Release notes: sigma v1.2.0

This is the maintainer-facing release note for `sigma` v1.2.0. For the
itemized change list see [CHANGELOG.md](../CHANGELOG.md); for the validation
commands and pre-tag checklist see [RELEASING.md](../RELEASING.md).

## Release summary

`sigma` v1.2.0 is the second minor release on the v1 stable API. It makes no
breaking change to the API defined in [Versioning and
compatibility](../README.md#versioning-and-compatibility).

The release refreshes the model catalog, stops sending request shapes that
providers reject, keeps more conversations replayable across turns and models,
classifies more provider errors correctly, reports image generations that
return no image as errors, and speeds up Gemini and server-sent event streams.
Read the [upgrade notes](#upgrade-notes) before moving from v1.1.0.

### Catalog

- 29 models are added across OpenCode Go and Zen, Moonshot, MiniMax, Z.ai,
  Xiaomi, Google, Vertex AI, and OpenAI, along with Qwen4 Max on the Qwen Token
  Plans and Ling-3.0-flash, Ling-3.0-flash-VL, and Ling-3.2-flash on Ant Ling.
- Models that providers have retired or no longer serve are removed from
  OpenCode Go and Zen, the Qwen Token Plans, Together, and the OpenAI image
  catalog.
- Prices, context windows, output limits, input modalities, and reasoning
  levels are corrected for rows on Amazon Bedrock, Cerebras, Cloudflare, DeepSeek,
  Fireworks, Groq, Hugging Face, Mistral, OpenCode, the Qwen Token Plans,
  Together, Vercel AI Gateway, xAI, Z.ai, Google, and Vertex AI. Gemini 4 Argon
  and Carbon rows had half the billed rates.

### Request shapes

- Claude models with adaptive thinking send the `minimal` reasoning level as
  effort `low`, on Anthropic Messages and Amazon Bedrock, instead of the
  `minimal` effort Claude rejects.
- Anthropic Messages sends `<empty>` for an error tool result with no content,
  and sends the `anthropic_version` provider option as the `anthropic-version`
  header for catalog models.
- Gemini requests send the `required` tool choice as `ANY` mode, and Gemini 3
  and later send strict tools with the strict schema and `VALIDATED` mode.
  Gemini 3 Pro and Flash IDs with a prefix turn thinking off with their lowest
  thinking level.
- Groq receives tools marked strict with their original schema, as Groq turns
  the strict schema's required optional properties into `missing properties`
  errors.
- OpenAI Chat Completions and Responses validate a typed
  `OpenAIOptions.ReasoningEffort` locally, and Responses deferred requests are
  stored by default, as OpenAI requires for background requests.
- Radius sends the requested thinking level itself as `reasoning`.

### Replay

- Gemini thought signatures in URL-safe base64 are replayed instead of dropped.
- OpenAI Chat Completions keeps `reasoning_details` entries that carry only a
  signature, so Claude thinking through OpenRouter stays verifiable.
- OpenAI Responses streams keep every part of a multi-part reasoning summary.
- Conversations with an image generated through the OpenAI Responses
  `image_generation` tool can continue: persistence accepts images in assistant
  messages, and replay sends each as the text `(generated image omitted)`.

### Amazon Bedrock

- Consecutive messages of one role merge into one turn, as Converse requires.
- `temperature` is not sent to Claude models that reject it at any setting.
- The `region` of the `AWS_PROFILE` or default profile in the shared config
  file is used when nothing else sets a region.
- An explicit `AWS_PROFILE` that gets its credentials from SSO, a
  `credential_process`, or an assumed role reports unavailable credentials
  instead of signing as the EC2, ECS, or EKS instance or task role.
- The EC2 instance metadata service is skipped for one minute after two
  lookups in a row get no answer, so requests outside EC2 no longer wait about
  two seconds each.

### Errors and retries

- Gemini `MALFORMED_RESPONSE` finish reasons, gateway `upstream SSE stream
  failed` errors, and Google per-minute `RESOURCE_EXHAUSTED` errors are
  transient and retried. Per-day Google quotas are quota errors.
- Invalid API key errors that arrive as HTTP 400 are authentication errors, and
  HTTP 402 errors are billing errors.
- OpenCode Go's request body limit is context overflow.
- Error bodies whose `error` is the message itself set
  `ProviderError.ProviderMessage` instead of `ProviderCode`.
- OpenRouter flags an empty `stop` as a failed turn only for a known upstream
  failure reason.

### Images

- Gemini, OpenAI, and OpenRouter image generations that return no image return
  a provider error alongside the result, with the `error` stop reason, unless a
  content filter or token limit explains it.
- Vertex Gemini image requests with an API key and no project use Vertex
  express mode.

### Performance

- Server-sent event streams reuse one line buffer, and Anthropic, Gemini, and
  Radius stream events and streamed tool-call arguments decode without copying
  the JSON text.
- Gemini streams account usage once at the end of the stream, and Gemini
  requests copy tool schemas without a JSON round trip.

## Added

- The catalog models listed in [CHANGELOG.md](../CHANGELOG.md).
- Google and Vertex Gemini usage reports `toolUsePromptTokenCount` as
  `Usage.ToolUseInputTokens`.
- `MarshalRequest` and `UnmarshalRequest` accept images in assistant messages.

## Compatibility

### Upgrade notes

- Callers that name a removed model must move to its replacement: OpenCode Go
  `beam-free` to `beam-contributor`, `hy4-flash-free` to `hy4-flash`, and
  `step-5-preview` to `step-5`; Together `openai/gpt-oss-120b` to
  `zai-org/GLM-5.3-Flash`; and OpenAI `gpt-image-1` and `gpt-image-1.5` to
  `gpt-image-2`. OpenCode `kimi-k2.7-code` and the Qwen Token Plan
  `MiniMax-M2.5`, `glm-5`, and `kimi-k2.5` rows are removed without a named
  replacement.
- An explicit Amazon Bedrock `AWS_PROFILE` that uses SSO, a
  `credential_process`, or an assumed role now fails with unavailable
  credentials. Use an auth resolver or request static credentials.
- Groq no longer receives strict tool schemas. Set
  `OpenAICompletionsCompat.SupportsStrictTools` to send them anyway.
- Gemini requests with a tool choice Gemini has no mode for fail with a local
  invalid-options error, and an unsupported typed OpenAI `ReasoningEffort`
  fails locally instead of with a provider 400.
- Image generations without an image now return a non-nil error alongside the
  result.
- Error classification changes for the errors listed above, so retries,
  `IsContextOverflow`, and routing fallback can act differently on them. Code
  that reads `ProviderError.ProviderCode` for string `error` bodies should read
  `ProviderMessage`.
- Cost estimates change for every row with corrected prices.

### Serialization boundary

- Histories written by v1.1.0 remain loadable without migration.
- Histories with images in assistant messages, which v1.2.0 now writes, cannot
  be loaded by v1.1.0.

### Provider behavior

- Gemini 3 and later validate calls to strict tools. A boolean
  `supportsStrictTools` in the model's `ProviderMetadata` overrides the version
  check.
- OpenAI Responses deferred requests are sent with `store: true` unless the
  `store` provider option says otherwise.

## Deferred work

- Deferred work continues to be tracked in [TODO.md](../TODO.md).

## Validation status

Validated on 2026-12-04 with:

- `mise run go:generate` with no generated metadata drift.
- `mise run ci`.
- `git diff --check`.
