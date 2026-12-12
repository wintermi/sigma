# Changelog

All notable changes to this project will be documented in this file.

The project follows semantic versioning and Go module semantic import
versioning. From `v1.0.0`, breaking changes to the stable API require a new
major version; see [Versioning and compatibility](README.md#versioning-and-compatibility).
Releases before `v1.0.0` could change public APIs, with breaking changes called
out in release notes.

## [1.4.0] - Unreleased

See [release notes](docs/release-notes-v1.4.0.md).

## [1.3.0] - 2026-12-13

See the [upgrade notes](docs/release-notes-v1.3.0.md#upgrade-notes).

### Added

- The December 12 catalog adds 58 text entries, including GPT-6.3 Astra,
  new Bedrock profiles, regional Qwen and Xiaomi plan models, and 17 non-Spot
  [Fireworks models and routers](docs/providers.md#fireworks-ai). OpenRouter
  gains three image routes, including Nano Banana 2.1 and 3.
- `githubcopilot.Register` and `cloudflare.RegisterAIGateway` each support
  Chat Completions, Responses, and Anthropic Messages in one registry.
- Custom text adapters can declare additional supported APIs with
  `AdditionalTextAPIs() []sigma.API`. The primary API stays visible through
  `ProviderInfo.TextAPI`.

### Changed

- Removed 16 text and seven image routes from the built-in catalog. See
  [the list of removed IDs](docs/release-notes-v1.3.0.md#check-saved-model-ids)
  before upgrading. Updated pricing, token limits, and reasoning levels for
  affected models.
- Text and deferred requests return `ErrInvalidOptions` before dispatch when
  the requested API conflicts with the registered model or the adapter cannot
  serve that model's API.
- Anthropic OAuth rejects ambiguous client tool names before dispatch.
  Declarations and forced choices use consistent casing, streamed calls
  restore the caller's spelling, and provider-defined names stay intact.
- Stream state, SSE framing, Bedrock EventStream decoding, Codex WebSocket
  framing, and provider stream parsers reduce per-event allocations, lock
  contention, and redundant JSON copying.
- Request preparation, option and registry lookups, handoff transforms,
  payload building, Anthropic thread continuations, and scalar cloning remove
  redundant deep copies and reflection, and reuse the zero-allocation base64
  validator across persistence, images, and providers.
- Tool-call validation, coercion, and strict schema derivation avoid redundant
  JSON round-trips, reflection, and sorting.
- Embedding vector math, batching, caching, and wire dimension parsing reduce
  allocations, and `SplitRetrievalText` bounds memory to the active chunk
  window instead of the full document length.
- Redaction, debug hooks, and error classification avoid per-key replacers,
  double redaction, eager error formatting, and duplicate scans.

### Fixed

- OpenCode Go sends Qwen3.7 Plus and Qwen3.8 Max to Messages and MiniMax
  M3.1 Flash to Chat Completions. OpenCode Go `iceman-contributor-free` and
  OpenCode Zen `iceman-free` use Responses.
- Responses replay respects the original and current storage settings.
  Deferred polls retain storage changes. Unstored or unverified reasoning
  IDs no longer become references just because a deferred request defaults
  to storage.
- Chat Completions preserves visible answers with a stray `tool_calls` finish.
  It ignores empty legacy placeholders and rejects incomplete calls, conflicting
  identities, and unsupported legacy invocations.
- Empty OpenRouter stops distinguish filtering, output limits, context
  overflow, and generation failures.
- Replayed tool results match the correct turn even when delayed or when a
  later call reuses an ID. Google preserves parallel call order on routes
  without IDs. Anthropic stream indexes match retained content blocks.
- Request persistence writes byte-backed tool schemas as JSON objects,
  rejects invalid raw schemas, and retains valid reasoning references and
  hosted-result metadata.
- Tool validation, coercion, and strict normalization use the schema for
  each tuple position. Coercion bounds recursive array wrapping.
- Partial thinking-level maps preserve explicitly listed extended and custom
  levels. Qwen models with toggle controls honor explicit off settings and
  bound supported thinking budgets.
- OpenAI image streams require a final image and preserve it across later
  updates. Partial previews alone cannot complete a request.
- Embedding batch recovery retains cache hits and discards vectors from
  failed attempts. Successful batches require exactly one vector per input.

## [1.2.0] - 2026-12-04

See [release notes](docs/release-notes-v1.2.0.md).

### Added

- The catalog adds 29 models: OpenCode Go `beam-contributor`, `glm-5.4`, `hy4-flash`, `minimax-m4`, and `step-5`; OpenCode Zen `kimi-k3.1-pro` and `seaglass-alpha-free`; Moonshot and Moonshot CN `kimi-k3`, `kimi-k3.1-pro`, and `kimi-k3.1-pro-highspeed`; MiniMax and MiniMax CN `MiniMax-M4`; Z.ai and Z.ai Coding CN `glm-5.4`; Xiaomi `mimo-v2.6-pro-ultraspeed`; Google and Vertex AI `gemini-robotics-er-2-preview`; and OpenAI `chat-latest`, `gpt-5.6-cyber`, `gpt-6-cyber`, `gpt-6-astra-healthcare`, `gpt-6.1-sol-healthcare`, `gpt-6.2-astra-healthcare`, `gpt-6.2-sol-healthcare`, `gpt-daybreak-blue-latest`, and `gpt-daybreak-red-latest`.

### Changed

- The catalog drops models their providers have retired or no longer serve: OpenCode Go `beam-free`, `hy4-flash-free`, `kimi-k2.7-code`, and `step-5-preview`; OpenCode Zen `beam-free` and `kimi-k2.7-code`; and Qwen Token Plan and Qwen Token Plan CN `MiniMax-M2.5`, `glm-5`, and `kimi-k2.5`. Every request to OpenCode Go `beam-free` returns `410 ModelDeprecated`, naming `beam-contributor` as the replacement; OpenCode Go `hy4-flash` and `step-5` replace the other retired Go rows.
- Gemini API and Vertex AI streams account usage once, when the stream ends, rather than on every chunk that reports it. Gemini reports usage on most chunks, and each accounting re-encoded the raw usage, so a 400-chunk response now streams in about a third less time with 42% fewer allocations.
- Gemini API and Vertex AI copy tool schemas directly instead of encoding and decoding each one as JSON on every request. Building a request with 20 tools takes about 110 µs, down from 180 µs, with 40% fewer allocations.
- Server-sent event streams reuse one line buffer instead of allocating a new one for each line, so parsing a stream takes about a sixth less time and a third less memory. Every provider that streams over server-sent events benefits.
- Anthropic, Gemini API, Vertex AI, and Radius stream events, and streamed tool-call arguments, are decoded without first copying the JSON text. Together with the line buffer change, a 400-chunk Gemini response streams with 19% less memory.

### Fixed

- The surface probe's `go` route skips logprobs for `beam-contributor`, which OpenCode Go rejects for that model: `'logprobs' only supports false with this model`. Every run reported the case as inconclusive.
- OpenCode Zen Gemini 3.6, 3.7, and 3.8 Flash cost $0.75 input, $3.75 output, and $0.075 cached input per million tokens, as on Google. The rows had twice those rates, so cost estimates were twice the billed amount. OpenCode Zen `glm-5.3` costs $0.56, $1.76, and $0.104, `deepseek-v4.1-flash` costs $0.12, $0.48, and $0.0024, and `deepseek-v4-pro` output costs $3.48 rather than $3.84.
- DeepSeek `deepseek-flash` matches DeepSeek V4.1 Flash, which the alias now serves: $0.30 input, $1.20 output, and $0.006 cached input per million tokens, a 1,000,000-token context, a 384,000-token output limit, and the `low` reasoning level. The row kept the previous model's half-price rates.
- Mistral `ministral-3b-latest` and `ministral-8b-latest` match Ministral 3, which the aliases now serve: $0.10 and $0.15 per million input and output tokens, and 131,072-token and 262,144-token contexts.
- Z.ai `glm-5-turbo` costs $1.20 input, $4.00 output, and $0.24 cached input per million tokens. The row had no price, so cost estimates were zero.
- Catalog prices match the providers' current rates for Amazon Bedrock Qwen3 Coder 480B, Qwen3 Coder Next, Qwen3 Next 80B, Qwen3 VL 235B, and Voxtral Small; Cerebras `gpt-oss-120b`; Cloudflare AI Gateway GLM-4.7 Flash and `gpt-5.1` cached input; and Hugging Face Qwen3 Coder 480B and Kimi K2.6. Cached input rates are added for Bedrock Nova 2 Lite, Cerebras `gpt-oss-120b`, Cloudflare Workers AI Gemma 4 26B, and Together Qwen3.7 Max, and cache write rates for OpenCode Zen and OpenCode Go Kimi K3 and OpenCode Go Kimi K3.1 Pro.
- Context windows and output limits match the providers' current values for Amazon Bedrock Nova, MiniMax M2.1, Devstral 2, Mistral Large 3, Voxtral, Kimi K2 Thinking and K2.5, `gpt-oss` `1:0` versions, Qwen3 32B, Qwen3 Coder Next, Qwen3 Next, Qwen3 VL, GLM-4.7, and GLM-5; Cerebras `gpt-oss-120b`; Fireworks Anthropic DeepSeek V4.1 Flash and MiniMax M3.1 Flash; Mistral Small; OpenCode Go `hy4-preview`; Qwen Token Plan Individual CN Qwen3.7 Max and Qwen3.8 Max; and Z.ai GLM-4.7 and `glm-5-turbo`.
- Gemini API `gemini-3.1-pro-preview`, `gemini-3.1-pro-preview-customtools`, and `gemini-pro-latest` accept the `medium` thinking level, as on Vertex AI. DeepSeek V4 models on the Qwen Token Plans accept `low`. OpenCode Zen `kimi-k3` accepts `low` and `high` as well as `max`. OpenCode Zen Gemini 3.7 and 3.8 Flash reject `minimal`, which they do not support.

- Claude models with adaptive thinking send the `minimal` reasoning level as effort `low`, on Anthropic Messages and Amazon Bedrock. It was sent as effort `minimal`, which Claude rejects with a 400: a level the model's metadata leaves unmapped was sent as its own name, and Bedrock and OpenCode catalog rows map `minimal` to itself. A mapped effort is now used only when it is one Claude accepts (`low`, `medium`, `high`, `xhigh`, or `max`).
- Gemini API and Vertex AI responses that end with the `MALFORMED_RESPONSE` finish reason are classified as transient and retryable. Gemini reports a generation it did not complete this way and a new attempt succeeds, but the error was classified as a non-retryable provider error.
- Gemini API and Vertex AI replay thought signatures written in URL-safe base64, as some Gemini-compatible hosts return them. Only standard base64 was accepted, so such signatures were dropped and Gemini 3 and later answered the next turn after a tool call with `400 INVALID_ARGUMENT`.
- Groq no longer receives strict tool schemas, including custom provider IDs pointed at `api.groq.com`. Groq checks generated tool arguments against the schema without constraining them, so the strict schema, which makes every optional property required, turned a call that left out an optional argument into a 400 `missing properties` error. Tools marked strict are sent to Groq with their original schema. Set `OpenAICompletionsCompat.SupportsStrictTools` to send strict tools anyway.
- OpenAI Chat Completions keeps `reasoning_details` text entries that carry a signature but no text, such as the final signature chunk of Claude's thinking through OpenRouter. They were dropped as malformed, so the replayed reasoning had no signature and the next turn's thinking could not be verified. The signature now joins the entry it signs.
- Gemini API and Vertex AI turn thinking off for Gemini 3 Pro and Flash models whose IDs carry a prefix, such as `models/gemini-3-pro-preview` or `vendor-gemini-3.1-flash-lite`, with their lowest thinking level, as for unprefixed IDs. Only IDs starting with `gemini-3` were recognized, so prefixed ones were sent `thinkingBudget: 0`, which Gemini 3 Pro rejects because it cannot turn thinking off.
- Conversations with an image an OpenAI Responses model generated through the `image_generation` tool can continue. The image is part of the assistant turn, and the next request on the same model failed with "image content is only supported for user messages", on a text-only model with "target model does not support image content", and on other providers with an unsupported assistant content error; `MarshalRequest` and `UnmarshalRequest` also rejected the turn. Persistence now accepts images in assistant messages, and replay sends each generated image as the text `(generated image omitted)`, since no provider accepts images in assistant input.
- OpenAI Responses deferred requests (`SubmitDeferred`) are stored by default, as OpenAI requires for background requests. They were sent with `store: false`, the Responses default sigma uses, so OpenAI rejected every deferred request that did not set the `store` provider option. An explicit `store` option still decides.
- OpenCode Go's request body limit, `Upstream request failed: … decoded body exceeds 50331648 bytes`, is classified as context overflow, so `IsContextOverflow` reports it and callers compact the conversation. It was classified as an invalid request, or, without an error type, as transient and retried, though only a smaller request can succeed.
- Gateway errors reporting `upstream SSE stream failed`, such as an `upstream_error` relayed in a Responses `response.failed` event, are classified as transient and retryable. They were classified as unknown and not retried.
- Google's 429 `RESOURCE_EXHAUSTED` errors are classified as rate limiting and retryable, except a per-day quota, named by a `PerDay` quota ID in the error details, which is a quota error and not retried. Gemini's per-minute limit message says "You exceeded your current quota, please check your plan and billing details", so it was classified as a billing failure and not retried, and routing with `RoutePolicy.Fallback` gave up when no other candidate was left.
- Error bodies whose `error` is the message itself, such as xAI's `{"error":"Incorrect API key provided: …"}` and Ollama's `{"error":"prompt too long; …"}`, set `ProviderError.ProviderMessage` instead of `ProviderCode`. The whole message was taken as the code and the message left empty, so classification saw only the first 2 KiB of the body. A single word, as OAuth sends (`{"error":"invalid_grant"}`), is still the code. So is a phrase beside a separate `message`, as NestJS and Express send (`{"error":"Bad Request","message":"…"}`).
- Invalid API key errors that arrive as HTTP 400, Gemini's "API key not valid. Please pass a valid API key." and OpenAI's and xAI's "Incorrect API key provided", are classified as authentication errors. They were classified as invalid requests.
- HTTP 402 Payment Required errors, including a `402` error code relayed without a status, are classified as billing errors. OpenRouter's "This request requires more credits" was classified as a generic provider error.
- Anthropic Messages sends `<empty>` as the content of an error tool result that has no content or only blank text, as Amazon Bedrock already does. Anthropic rejects an `is_error` tool result with empty content, and as the result stays in the conversation, every later request failed too.
- Amazon Bedrock no longer sends `temperature` to Claude models that reject it at any setting, such as Claude Opus 4.7 and later and Claude Sonnet 5, also when thinking is off. Requests that set a temperature failed with a 400. Bedrock follows the direct Anthropic catalog row for the same model, or the model's own `AnthropicMessagesCompat.SupportsTemperature` when set.
- Amazon Bedrock merges consecutive messages of one role into a single turn, as Converse requires user and assistant turns to alternate. A developer message before a user message, a user message after tool results, or two assistant turns around a dropped blank one were sent as separate turns of the same role, which Converse rejects with a `ValidationException`. When only the later of two merged assistant turns starts with reasoning, that reasoning moves to the front, as Claude with thinking enabled requires a turn to start with it; all other blocks keep their order.
- Amazon Bedrock reports unavailable credentials for an explicit `AWS_PROFILE` that gets its credentials from SSO, a `credential_process`, or an assumed role, naming the setting, instead of continuing to the container, web identity, and EC2 instance credentials. On EC2, ECS, or EKS, requests were signed as the instance or task role rather than the profile's identity, which the AWS SDKs never do. Sigma does not resolve those profile sources; use an auth resolver or request static credentials. A profile that names no credential source still continues the chain.
- Amazon Bedrock uses the `region` of the `AWS_PROFILE` profile, or the default profile, in the shared config file when no request, ARN, `AWS_REGION`, `AWS_DEFAULT_REGION`, endpoint, or regional inference profile region is set, as the AWS SDKs do. A profile's region was ignored, so such setups failed with "region is required" unless the model ID named a regional inference profile.
- Amazon Bedrock skips the EC2 instance metadata service for one minute after two lookups in a row get no answer at all. An HTTP error, such as throttling, is not remembered, so the next request asks again. Outside EC2, each lookup ends only at its timeouts, so every request that found no other credentials waited about two seconds before failing.
- Radius sends the requested thinking level as `reasoning`, and no `reasoning` when thinking is off, as the gateway's message protocol expects; the gateway maps the level with its own catalog. Sigma sent the value the gateway catalog maps the level to, such as `thorough` for `high`, and the literal `off`, so the gateway received values outside the levels it accepts.
- Gemini image results with no image return a provider error alongside the result, with the `error` stop reason, unless a safety stop or token limit explains the missing image. A text-only refusal ending in `STOP`, or a finish reason such as `OTHER` or `MALFORMED_RESPONSE`, returned a nil error, so callers treated a failed generation as a success.
- OpenAI image generation returns a provider error alongside the result, with the `error` stop reason, when a non-streaming response has no images, such as `data: []`. It returned `end-turn` and a nil error.
- OpenRouter image generation returns a provider error alongside the result, with the `error` stop reason, when a response has no image and no content filter or token limit explains it, as when the model answers `stop` with only a refusal in text. It returned a nil error.
- Gemini 3 and later models on Google and Vertex honor strict tool metadata: a strict tool is sent with the derived strict schema, and the request uses the `VALIDATED` function calling mode, so Gemini validates the calls. Strict metadata was ignored, so the tool was sent with its original schema and calls were not validated. A boolean `supportsStrictTools` in the model's `ProviderMetadata` overrides the version check.
- OpenRouter flags an empty `stop` as a failed turn only when its `native_finish_reason` is a known upstream failure: one of Gemini's failure reasons, such as `MALFORMED_RESPONSE`, `MALFORMED_FUNCTION_CALL`, `OTHER`, or `SAFETY`, Anthropic's `refusal` or `model_context_window_exceeded`, Bedrock's `guardrail_intervened`, DeepSeek's `insufficient_system_resource`, or a generic `content_filter`, `max_tokens`, `length`, or `error`. Any native reason missing from a list of clean stops was flagged, so a legitimately empty turn with a provider-specific clean reason failed with a retried "Provider returned an empty response" error.
- Gemini 4 Argon and Gemini 4 Carbon on Google, Vertex, GitHub Copilot, and OpenCode, and Gemini 4 Argon on OpenCode Go, cost $4 input, $20 output, and $0.20 cached input per million tokens. The rows had half those rates, so cost estimates were half the billed amount.
- Mistral `mistral-large-latest` matches `mistral-large-4`, which the alias now serves: 1,048,576-token context, low to high thinking, and $0.70 input, $2.10 output, and $0.07 cached input per million tokens. The row kept the previous model's 262,144-token context, no thinking, and $0.50 and $1.50 rates.
- Bare Bedrock Claude model IDs, such as `anthropic.claude-opus-4-8` and `anthropic.claude-sonnet-5`, carry AWS's 10% in-region premium over the `global.` profile, as the geographic profiles and the Claude 4.6 bare IDs already did. Twelve rows had the global rate, so cost estimates for requests to those IDs were 10% low.
- Anthropic Messages sends the `anthropic_version` provider option as the `anthropic-version` header for catalog models. The catalog's own `anthropic-version` header was applied after the option and replaced it. Request headers still take precedence.
- OpenAI Responses streams keep every part of a multi-part reasoning summary while streaming, separated by a blank line whether or not the part arrived as deltas. Each part's `reasoning_summary_text.done` event replaced the thinking accumulated so far, so until the reasoning item completed, thinking snapshots, and the partial message of a stream that ended early, held only the latest part.
- OpenAI Chat Completions and Responses validate the reasoning level they send, which a typed `OpenAIOptions.ReasoningEffort` overrides. Only `ReasoningLevel` was checked, so an unsupported typed effort reached the provider and failed with a 400 instead of a local invalid-options error, and a supported typed effort was rejected when `ReasoningLevel` named an unsupported level.
- Google and Vertex Gemini usage records `toolUsePromptTokenCount`, the prompt tokens added by tools such as Google Search grounding, as `Usage.ToolUseInputTokens`. They were counted only in `TotalTokens`.
- Google and Vertex Gemini requests with tools send the provider-neutral `required` tool choice as Gemini's `ANY` mode, and return a local invalid-options error for a tool choice Gemini has no mode for. Both were dropped, so the request ran in the default mode and the model could answer without calling a tool.
- Vertex Gemini image requests that use an API key without a project route through Vertex express mode, as Vertex Gemini text requests do. They failed with a missing-project error. Express mode serves only Gemini models, so Vertex Imagen and embedding requests still require a project.
- The Qwen Token Plan catalogs, team and individual, international and China, add Qwen4 Max (`qwen4-max`), with text and image input, a 1M-token context, a 262,144-token output limit, and low, high, and xhigh reasoning effort.
- The Ant Ling catalog adds Ling-3.0-flash, Ling-3.0-flash-VL, and Ling-3.2-flash, which the provider currently serves alongside Ling-3.1-flash. The VL and 3.2 models accept image input.
- The Together catalog drops `openai/gpt-oss-120b`, which Together removes from serverless inference on December 9, 2026. Together recommends `zai-org/GLM-5.3-Flash` as the replacement.
- Bedrock `amazon.nova-2-lite-v1:0` has a 1M-token context and a 65,535-token output limit, per the AWS model card. The row had 128,000 and 4,096, so request estimates understated the model's room and clamped output to 4,096 tokens.
- Hugging Face `Qwen/Qwen3-Coder-480B-A35B-Instruct` has a 65,536-token output limit. The row had 66,536, a typo.
- Together `Qwen/Qwen3.6-Plus` and `Qwen/Qwen3.7-Max` have 65,536- and 131,072-token output limits. Both rows had 500,000, more than either model can produce.
- xAI `grok-4.5` cached input costs $0.30 per million tokens below 200K prompt tokens. The row had $0.50, so cached-input cost estimates were too high.
- Cloudflare Workers AI `@cf/mistralai/mistral-small-3.1-24b-instruct` accepts image input, which Cloudflare documents for the model. The row listed text only, so images were replaced with placeholder text before reaching the model.
- Vercel AI Gateway `zai/glm-5.1` accepts text only, as Z.ai documents GLM-5.1. The row listed image input, so images were sent to the model instead of being replaced with placeholder text.
- Groq gpt-oss rows carry the rates on Groq's model pages: $0.33 input, $0.71 output, and $0.17 cached input per million tokens for `openai/gpt-oss-120b`, and $0.17, $0.36, and $0.09 for `openai/gpt-oss-20b` and `openai/gpt-oss-safeguard-20b`. The rows had lower rates, so cost estimates were low.
- The OpenAI image catalog drops `gpt-image-1.5`, which OpenAI shut down on December 1, 2026. The images guide said the retirement was still to come.
- The OpenAI image catalog drops `gpt-image-1`, which OpenAI shut down on October 23, 2026, and the surface probe's OpenAI image cases use `gpt-image-2` instead.

## [1.1.0] - 2026-11-29

See [release notes](docs/release-notes-v1.1.0.md).

### Added

- OpenCode Go `longcat-2.5`, the replacement OpenCode names for the retired LongCat models. It has `longcat-2.5-free`'s text and image input, 1M-token context, 262,144-token output limit, and minimal to high thinking, and is priced like `longcat-2.0` ($0.30 input, $1.20 output, $0.006 cached input per million tokens) until OpenCode's price is confirmed.
- `Usage.Clone` returns a copy of usage, including its `Raw` provider payload, that shares no mutable state with the original.
- `openai.WithDefaultBaseURL`, `anthropic.WithDefaultBaseURL`, and `google.WithDefaultBaseURL` set a provider's base URL for models whose metadata names none, without replacing built-in models' endpoints. Provider packages use them for their default endpoints.
- `ThinkingLevelMax` names the `max` reasoning level, above `ThinkingLevelXHigh`, that some catalog models offer. It equals `ThinkingLevel("max")`, so existing code keeps working.

### Changed

- `NewEmbeddingEmbedder` and `NewInMemoryRetrievalIndex` given a nil `*Client` use the default registry, as other nil-client calls do. Each copied the whole model catalog when built and then used that copy, so embedding providers and models registered or refreshed on the default registry afterwards were reported as not registered.
- Base64 image and document data in requests is checked by scanning its characters instead of decoding it, about four times faster with no allocation. Every image in a conversation's history is checked again on each turn; a 4 MiB image took about 3 ms and now takes under 1 ms.
- Streamed tool-call arguments that are still open are completed before decoding, instead of after a decode that could only fail and a second repair pass. Streaming a 256 KiB tool call costs about a third less CPU and memory.
- `ValidateToolCall` and `ValidateToolCallWithOptions` summarize the offending value only for the error they return. Every union branch a value failed encoded and redacted the whole value for an error that was then discarded, so an optional string, which fails its `null` branch, cost about 60 ms and 30 MB per 1 MiB argument; it now costs under 2 ms.
- `RefreshTextModels`, `RestoreTextModels`, `RefreshImageModels`, and `RefreshEmbeddingModels` called on a nil `*Client` update the default registry, which the package-level functions and the request methods on a nil `*Client`, such as `Stream` and `Embed`, read. They refreshed a copy of it that was then discarded, so the call fetched models but changed nothing.
- Amazon Bedrock's default `CredentialSourceAuto` uses request-scoped static credentials (`WithRequestStaticCredentials`) ahead of the auth resolver, as a request API key wins over the client's resolver. A client auth resolver used to win over them; set no request static credentials to keep using it.
- Google Vertex AI providers (`google-vertex`, `google-vertex-openai`, and `google-vertex-anthropic`) read only `GOOGLE_CLOUD_API_KEY` from the environment, no longer `GOOGLE_API_KEY`. `GOOGLE_API_KEY` is the Gemini API key convention, and as an environment key it was used ahead of a configured `google.WithVertexTokenProvider`, so a Gemini key in the environment sent every Vertex request with that key, which Vertex rejects, and ADC was never used. Set `GOOGLE_CLOUD_API_KEY` for Vertex API-key auth; the Gemini API provider still reads `GOOGLE_API_KEY`.
- The catalog drops OpenCode Go `longcat-2.0` and `longcat-2.5-free`, and OpenCode Zen `longcat-2.5-free`, which OpenCode has retired: every request to them returns `410 ModelDeprecated`, naming `longcat-2.5` as the replacement.
- Amazon Bedrock caches shared-profile credentials selected by an explicit `AWS_PROFILE`, as it already did for the rest of the default credential chain, instead of reading and parsing the credentials and config files on every request. The cache is keyed by the files' modification times and sizes, so keys rewritten by tools such as aws-vault apply on the next request. The default profile was cached for up to 15 minutes regardless of file changes and now follows the same rule.
- `docs/typescript-concepts.md` is replaced by [docs/concepts.md](docs/concepts.md), a Go-only core concepts guide covering models, providers, requests, streaming, tools, images, reasoning, errors, and persistence. It also corrects the list of image generation adapters and the thinking budget example. Links to the old path no longer resolve.
- `docs/source-capability-map.md` is renamed to [docs/capability-map.md](docs/capability-map.md), and the README documentation index now links it. Links to the old path no longer resolve.

### Fixed

- Base64 image and document data with padding in the middle, such as two encoded values joined together, is rejected wherever the padding falls. It was accepted when the padding ended exactly at a 1 KiB boundary of the data, so the request went to the provider with data it would reject.
- An aborted stream's final message carries the tool-call arguments the stream received. Past 1 KiB, parsers refresh decoded partial arguments only after the text grows by an eighth, and the final message used the last refreshed value, so a long tool call could end up to an eighth short. Arguments the stream was still sending are completed as the provider parsers complete them.
- OpenAI Responses and Codex requests without a reasoning level no longer replay earlier turns' efforts as `configuration_update` items on models that take mid-conversation effort changes. Each item sets the effort from its position on, so the reply ran at the last recorded effort rather than the provider default.
- Request errors that mention a limit near the word "context", such as "Invalid 'context_management.edits[0]': exceeds maximum", are no longer classified as context overflow, which steered callers into compaction instead of reporting the invalid request. Overflow wording now has to name the context window, length, size, or limit, written with a space, underscore, or hyphen, together with "exceed", "greater than", "longer than", or "larger than", as Anthropic's "input length and `max_tokens` exceed context limit" does.
- Errors without an HTTP status that report a timeout or a terminated connection, such as a gateway's "upstream timeout", "request timeout", or a bare "terminated" relayed mid-stream, are classified as transient and retried; the words used otherwise, as in "timeout must be at most 600s" or "terminated by content policy", are not. Only "timed out", "gateway timeout", and "upstream request timeout" were recognized. With a status or a provider error code of its own, that still decides, so a `400` such as "timeout must be a positive integer" stays an invalid request.
- Tool-call validation treats a `$ref` that names no schema, through a missing key, an array element that is not there, or a value that is not a schema, as rejecting the value rather than as a malformed schema. Such a reference in one branch of an `anyOf` or `oneOf` no longer fails every call through the union, so schemas with a dangling definition, as some MCP servers publish, accept calls another branch matches, including through `CoercePrimitives`, and when no branch matches the call reports the usual union violation and drops a null for an optional property as omitted; in an `if` it selects `else`, and in a `not` it passes. Used directly, it fails validation with the reason "reference names no schema" instead of "schema is malformed". A reference that cannot be followed at all, such as an array index with a leading zero, a bad `~` escape, or a non-local URI, is still a malformed schema.
- Tool-call validation treats a null for an optional property as omitted when the property is reached through a `$ref`, as it already did for schemas written inline. Schemas with a root `$ref`, as zod emits for a named schema, or with properties that refer to nested models, as Pydantic emits, rejected such calls with a type error.
- A stored OAuth credential that another request changed or deleted during a refresh no longer lets the request fall back to an environment API key, billed to a different account. When the refresh found no OAuth credential left in the store, the resolver reported it unavailable and `ChainAuthResolver` moved on to the environment; it now stops there, as it does for any failed stored OAuth credential. `CredentialStore` now documents what `ModifyCredential` returns: the credential written, or the one left in place when the modify function declines, so a credential another request refreshed first is used.
- Amazon Bedrock no longer sends `temperature` to Claude while thinking is enabled, nor a `BedrockOptions.TopP` below 0.95; Claude rejects both while thinking. The direct Anthropic Messages adapter already left temperature out.
- Amazon Bedrock replays Claude's signed thinking blocks that have no text, as `BedrockThinkingDisplayOmitted` produces. They were dropped, so the replayed assistant turn began with its tool use and Claude rejected the next request in a tool loop.
- OpenAI Codex WebSocket sessions keep their `previous_response_id` continuation after a text reply. OpenAI's text parts carry no ID, so a replayed reply's parts are numbered by its position in the conversation, but the continuation baseline numbered the reply as the first message, and a reply to anything but the opening message never matched its replay. The baseline now numbers the reply, and allocates its IDs across the whole history, as the next request will, counting the system prompt Codex sends as a leading developer message. A reply cut off by the output limit also replays as `incomplete`, which the baseline recorded as `completed`. Either mismatch ended the continuation, so each turn resent the whole history.
- OpenAI Responses omits the item ID of a grammar tool call replayed to a different model of the same provider, as it does for function calls. The ID pairs with the earlier model's reasoning, which is not replayed, so after switching models mid-session the `custom_tool_call` was sent with an ID OpenAI's reasoning-pairing validation can reject.
- OpenRouter `openai/gpt-4o-mini` requests no longer carry routing preferences or cache markers the catalog row picked up from generator test values. Every request sent `provider` preferences restricting quantizations to `fp16` and `int8`, capping prices, and sorting by latency, and with caching enabled each message carried `cache_control`, which OpenRouter's non-Anthropic routes do not use. The row now routes and caches like the other OpenRouter OpenAI models.
- OpenAI Codex WebSocket sessions keep their `previous_response_id` continuation when `max_output_tokens` changes between turns. OpenAI applies the new limit to the continued response, but any change ended the continuation, so with `WithAutomaticMaxTokensForContext`, which lowers the limit as the context grows, long sessions resent their whole history on every turn.
- Built-in Claude models resolve `ANTHROPIC_AUTH_TOKEN`, then `ANTHROPIC_OAUTH_TOKEN`, then `ANTHROPIC_API_KEY` from the environment, as documented. Their catalog metadata named only `ANTHROPIC_API_KEY`, and model metadata is checked before the provider defaults, so an API key in the environment took precedence over a configured gateway or OAuth token for every catalog model.
- Replaying a conversation keeps the result of a tool call whose ID an earlier failed or aborted turn also used. The calls of a failed turn are dropped along with their results, but the results were matched by ID across the whole conversation, so with providers that reuse call IDs across turns, such as Kimi's `functions.<name>:<index>`, a later successful call lost its real result and was answered with a synthetic "No result provided" error. Only the tool results that follow the failed turn are now dropped, including on OpenAI Responses and Codex, which drop failed turns separately.
- Amazon Bedrock signs requests with `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, and `AWS_SESSION_TOKEN` from the environment. Catalog Bedrock models listed those variables as their environment API keys, so `EnvironmentAuthResolver` returned the access key ID alone and the request was sent with `Authorization: Bearer <access key ID>`, which Bedrock rejects. Bedrock models now list `AWS_BEARER_TOKEN_BEDROCK`, their actual API key, and the Bedrock credential chain reads the signing variables, honouring `AWS_PROFILE` as before.
- OpenAI Codex WebSocket requests check a continuation without copying or re-encoding the conversation. Before sending each turn, the history was deep-copied and JSON-encoded several times, so the delay before the request grew with the length of the session.
- `EmbedBatch` asks an `EmbeddingBatchConfig.Cache` for each input once. A batch split by input or byte limits, or by a retry, looked up every miss again at each level, doubling cache round-trips and repeating `cache_lookup` trace events. Each input is also hashed once for its cache key rather than at every level.
- `StoredCredentialAuthResolver` without a `Registry`, and request methods called on a nil `*Client` (`Stream`, `Complete`, `Embed`, `EmbedBatch`, `GenerateImages`, `StreamImages`, and the deferred-response methods), read the default registry directly, as the package-level functions do. Each call copied the whole model catalog first, about 6,800 allocations per request.
- `EmbedBatch` merges the results of split batches in one pass. Each group's results were appended to a fresh copy of everything gathered so far, so models that take one input per request, such as Amazon Titan Text Embeddings V2, Nova, and Vertex `gemini-embedding-001`, made work quadratic in the number of inputs.
- OpenAI Chat Completions streams merge OpenRouter `reasoning_details` text and summary deltas in a builder. Each delta copied the whole reasoning text merged so far, so long reasoning traces cost memory and CPU quadratic in their length.
- Radius streams append text, thinking, and tool-argument deltas instead of copying everything streamed so far on each delta, which made long replies cost memory and CPU quadratic in their length.
- Streaming tool-call arguments no longer re-parse the whole argument text on every delta up to 16 KiB. Deltas are often a few bytes, so a single 16 KiB tool call, such as a file written through a tool, cost about 0.4 s of CPU and 450 MB of allocation. `PartialToolCall.ProviderMetadata["arguments"]` is now decoded on every delta up to 1 KiB and, beyond that, each time the text grows by an eighth; `argumentsText` and the final arguments are unchanged.
- A provider package's `WithBaseURL` now applies to built-in text, embedding, and image models. The model's catalog base URL always won, so `deepseek.WithBaseURL(proxy)`, `opencode.WithBaseURL(proxy)`, and every other wrapper, as well as `openai`, `anthropic`, and `google` `WithBaseURL`, still sent built-in models' requests, with the caller's credential, to the public provider host. A configured base URL now replaces built-in metadata endpoints; a custom `OpenAICompatibleModel`'s own `BaseURL` and a request's `base_url` provider option still win, and without `WithBaseURL` built-in models keep their catalog endpoints.
- OpenAI Codex WebSocket requests retry once on a new connection when a cached connection fails before the response starts, as it does when the server closed the socket while it was idle. Such a request fell back to SSE, and the fallback kept the session on SSE and dropped its `previous_response_id` continuation.
- Anthropic message threads continue correctly after an empty reply, such as a bare `end_turn` after tool results. The empty reply converts to no message, so it was recorded against the earlier assistant turn, and the next request resent the previous user turn, leaving two consecutive user turns on the server's thread.
- Amazon Bedrock embeddings through an inference profile ARN use the request format of the model the profile serves. The format was chosen from the ARN, which names no model family, so Cohere models were sent Titan's payload and rejected, and Titan Text Embeddings V2 silently dropped the requested `Dimensions` and returned full-size vectors.
- Amazon Bedrock requests with `ToolChoice` none keep a `toolConfig` when the history has tool turns, declaring the replayed tools without a tool choice. Bedrock rejects tool history without a `toolConfig` and has no none choice, so ending a tool loop with a forced text answer failed with a validation error.
- Mistral Conversations joins a user or developer message's text blocks with a newline. They were concatenated with nothing between them, so words merged at every block boundary, such as an attached file followed by a question.
- Google Gemini API and Vertex Imagen responses without images no longer report success. Predictions that carry only `raiFilteredReason` end with `StopReasonContentFilter` and the reasons in `ProviderMetadata["raiFilteredReasons"]`, and a response with no predictions, which Imagen returns when every image was filtered, fails with a `*ProviderError`. Both returned an end-turn result with zero images and no error.
- Google Vertex, Vertex Claude, and Vertex OpenAI-compatible requests whose token refresh or credential lookup fails on a lost connection, such as a reset or timeout reaching the token endpoint, are classified as transient and retryable. Every Vertex auth error was classified as an invalid request, so a brief network failure was never retried.
- OpenAI Responses, Azure, and Codex grammar (custom) tool input streams in time and memory proportional to its size. Each `custom_tool_call_input.delta` rebuilt and re-scanned the whole input so far, so a multi-megabyte input, such as a large patch, took seconds of CPU and gigabytes of allocation to stream.
- Streams keep their partial message in memory proportional to its size. Each event that carried the block's full text, as text, thinking, and tool-call argument deltas from most adapters do, copied that text into the stream's accumulator, so long responses and tool arguments allocated quadratically while streaming.
- Anthropic Messages no longer asks models that cannot turn thinking off, such as the Kimi Coding K3, K3-256K, and K3.1 Pro rows, to disable thinking. Every request without a thinking level sent `thinking: {"type": "disabled"}` to these always-thinking models, and `ThinkingLevelOff` is now rejected with `ErrInvalidOptions` for them, as it already was for mid-conversation effort models and is for unsupported levels on Bedrock and Mistral.
- Baseten requests with a session ID and caching send the `session_id`, `x-client-request-id`, and `x-session-affinity` headers. Baseten's prompt cache is per replica, and without them a session's requests spread across replicas and mostly missed the cache.
- OpenAI Chat Completions sends tools marked strict as strict to DeepSeek, Groq, Hugging Face, Z.ai and Z.ai Coding CN, Ant Ling, Cloudflare Workers AI, Xiaomi and its token plans, and the Qwen Token Plan providers, which accept strict function tools, including custom provider IDs pointed at those providers' hosts. A strict tool was sent to them without `strict` or a strict schema, so its arguments were not constrained and the caller was not told. Tools without the strict marker are unchanged.
- Google Vertex image responses over 64 MiB fail with the typed "response exceeds 64 MiB limit" `*ProviderError`, as the Gemini API, OpenAI, and OpenRouter image paths do. The body was cut at the limit and failed with a misleading JSON decode error.
- Amazon Bedrock errors raised mid-stream report the exception's message instead of its raw JSON payload, so `ProviderError.ProviderMessage` reads `Input is too long for requested model.` rather than `{"message":"Input is too long for requested model."}`.
- `TransformRequestForModel` and `TransformMessagesForModel` copy each message's `Usage`, including its `Raw` map, so editing the result no longer changes the caller's request. The usage was shared despite the promise not to mutate the input.
- `MarshalRequest` and `ValidateRequest` accept a tool result with empty text, as `ToolResult(id, "")` builds for a tool that returned nothing. Every adapter sends such results, but persistence rejected them as an empty text block, so a conversation that ran could not be saved.
- `EmbedBatch` progress and trace events for the parts of a split oversized input report the caller's input index. They reported the part number, so the parts of input 1 appeared as inputs 0 and 1, and a caller tracking progress per input marked the wrong items. Returned vectors were already mapped correctly.
- A parallel `EmbedBatch` cancelled while a batch waits for a free request slot returns an aborted error, so `errors.Is(err, sigma.ErrAborted)` holds as it does for sequential batches. It returned the bare `context.Canceled`.
- Ant Ling Chat Completions requests ask for streaming usage with `stream_options.include_usage`. Without it, streamed responses could report zero usage and cost.
- Cloudflare AI Gateway Anthropic Messages requests with a session ID and caching send the session-affinity header, as its Chat Completions route does. Without it a session's requests could reach different upstream routes and miss the prompt cache.
- Radius `RestoreTextModels` rejects a cached catalog whose model base URLs are not on the configured gateway's origin, as a live catalog refresh does. A snapshot taken from another gateway, after the gateway URL changed or from a tampered store, was restored as stored, so model requests sent the current Radius credential to the old host.
- Amazon Bedrock takes the region from an explicit endpoint, set with `WithEndpoint` or the `endpoint` provider option, when no ARN, request option, or environment variable supplies one, and recognizes `bedrock-runtime-fips` and `amazonaws.com.cn` hosts. Such requests failed with "region is required". Default endpoints for China regions, as an `aws-cn` ARN supplies, now use `amazonaws.com.cn`.
- Vercel AI Gateway replays unsigned thinking, which its non-Anthropic models such as `openai/gpt-5.5` and `zai/glm-5.1` return, as thinking. It was replayed as visible text in the model's earlier turn. Claude models on the gateway sign their thinking and Anthropic rejects an empty signature, so their unsigned thinking is still replayed as text.
- Google Vertex requests for the `us` and `eu` multi-region locations go to `aiplatform.us.rep.googleapis.com` and `aiplatform.eu.rep.googleapis.com`. They were sent to `us-aiplatform.googleapis.com` and `eu-aiplatform.googleapis.com`, hosts that do not exist, for Gemini, Claude, OpenAI-compatible, image, and embedding requests.
- xAI Grok 4.5 offers the `xhigh` thinking level, which xAI supports for it. Requests at `xhigh` were rejected before sending.
- Azure OpenAI Responses reads its configuration from the environment: `AZURE_OPENAI_BASE_URL` or `AZURE_OPENAI_RESOURCE_NAME` supplies a missing endpoint, `AZURE_OPENAI_API_VERSION` a missing API version, and `AZURE_OPENAI_DEPLOYMENT_NAME_MAP` replaces a named model's deployment. Built-in Azure models without an explicit endpoint failed with "endpoint is required" even when the environment named the resource.
- `ValidateToolCallWithOptions` with `CoercePrimitives` no longer overflows the stack, crashing the process, when a single value is sent for an array whose items refer back to the same array schema. Each wrapped item was wrapped again against that schema without end; a value is now wrapped at most once per items schema, and the unwrappable value fails validation. Array-of-array schemas and values deeper in a recursive tree are still wrapped.
- `NewGitHubCopilotOAuthTokenProvider` now uses `GitHubCopilotOAuthTokenProviderOptions.EnterpriseDomain`. It ignored the option, so credentials saved without a domain refreshed against public `api.github.com`, sending the GitHub Enterprise OAuth token there, and requests went to the public Copilot API. A configured domain now takes precedence over the credentials' domain for refresh and request routing, as it already did for `ProviderAuth`, and is normalized to its lowercase host as login stores it, so a URL such as `https://GHE.example.com/` also works.
- GitHub Copilot `ProviderAuth` normalizes `GitHubCopilotOAuthTokenProviderOptions.EnterpriseDomain` to its lowercase host before using it for a stored credential that has no domain. The configured value was used as given, so a URL such as `https://GHE.example.com/` built a base URL like `https://copilot-api.https://GHE.example.com`, failed the trusted-host check, and was copied into the credential metadata.
- GitHub Copilot `ProviderAuth` routes requests with a stored credential to the configured `EnterpriseDomain` when one is set, as refresh already did. Requests kept the stored credential's domain, so after a deployment moved to another enterprise domain, requests and refreshes went to different hosts until the next refresh rewrote the credential. A refresh against public GitHub now also removes an earlier enterprise domain from the stored credential, which was kept and would have routed requests back to the old host if the setting was later removed.
- HTTP retries no longer retry a successful response that carries `x-should-retry: true`. The header was honoured on 2xx responses, so a finished generation was discarded and requested again, and billed again, up to `MaxRetries` times. As in the OpenAI and Anthropic SDKs, the header now only applies to error responses.
- OpenRouter image generation now returns a `*ProviderError` with `StopReasonError` when a 200 response reports a failed generation: no choices, an error inside the choice, or `finish_reason: "error"`. Each of these returned no images and a nil error, so callers treated the failure as a successful empty generation and did not retry. The `finish_reason: "error"` failure is classified as retryable, as it is for text streams.
- Google Generative AI and Vertex errors reported mid-stream are classified by their HTTP status. Google sends the status as a numeric `code` next to a gRPC status name such as `RESOURCE_EXHAUSTED`; the name replaced the code and was not recognised, so throttling (429), unavailability (503), and deadline (504) errors were classified `unknown` and not retried. The `ProviderError` now carries the code as its `StatusCode`.
- Error classification matches Anthropic's `request_too_large` code only as a whole identifier. Longer identifiers that contain it, such as `plugin_request_too_large`, were classified as context overflow, sending unrelated request errors into compaction and retry.
- ChatGPT subscription usage limits, `subscription_sharing_usage_limit_exceeded` and `subscription_sharing_workplace_individual_usage_limit_exceeded`, are classified as quota errors and are not retryable. They arrive as 429s and were classified as retryable rate limits, although the shared limit resets after hours and a workspace limit only when an admin raises it.
- Error classification retries more relayed throttling and gateway failures that arrive without an HTTP status: OpenAI's `slow_down` code and "rate increased too quickly" wording (Codex and Qwen) as rate limits, and "upstream provider returned an error", "Gateway Timeout", Envoy's "upstream request timeout", and Anthropic's `"api_error"` embedded in relayed text as transient errors. They were classified `unknown` or `provider` and not retried. Relay wrappers such as "provider returned an error" no longer hide the error they wrap, so a wrapped context-overflow message is classified as context overflow.
- Google Generative AI and Vertex send an `xhigh` thinking level as `thinkingLevel: "XHIGH"`. Requests at `xhigh` failed before sending with `google thinking level "xhigh" is not supported`, including on the OpenCode Gemini 4 Hydrogen and Neon rows, which map it.
- Anthropic Messages keeps a tool schema's root Draft 7 or 2020-12 `$schema` when it sends a non-strict tool. The dialect was dropped, so Anthropic read Draft 7 keywords such as tuple-form `items` as JSON Schema 2020-12 and rejected the tool with a 400. Other dialects are still dropped.
- OpenAI Chat Completions streams read OpenRouter's `native_finish_reason`. On OpenRouter, by provider ID or an `openrouter.ai` base URL, a `stop` with no visible output (text or tool calls; reasoning does not count) whose native reason is not a clean stop now fails with a retryable "Provider returned an empty response" error; OpenRouter reports upstream failures such as Gemini's `MALFORMED_RESPONSE` after streamed reasoning as `stop`, so these turns ended successfully with only a thinking block. A native reason that differs from `finish_reason` is recorded as `ProviderMetadata["native_finish_reason"]` and appended to finish-reason errors.
- OpenAI Chat Completions keeps GitHub Copilot's `reasoning_opaque` reasoning state and sends it back to the same model with its reasoning text. It was dropped, so Copilot models on Chat Completions lost their reasoning state between turns. The latest value is stored as the thinking block's `ProviderSignature`, and a value that arrives without reasoning text now opens a thinking block to carry it.
- OpenAI Responses, Azure, Codex, and GitHub Copilot replay earlier assistant messages, function calls, and custom tool calls with the status OpenAI returned them with: `"completed"`, or `"incomplete"` for a turn cut off by the output limit, failed, or aborted. Without it, a Codex WebSocket reconnect that resends the whole history no longer matched the items OpenAI kept, and from GPT-6.2 on OpenAI dropped the following reasoning as `prefix_mismatch`, losing the reasoning and prompt-cache hits.
- OpenAI Codex GPT-6 models send the conversation's first reasoning effort as `reasoning.effort`, and only later changes as `configuration_update` items. Codex always sent `medium` with the requested effort as a trailing update, and the Codex backend can reason less that way than at the effort sent as `reasoning.effort`, so the selected thinking level was not fully applied. OpenAI Responses and Azure keep the fixed `medium`.
- The Cloudflare Workers AI GPT OSS 120B and 20B, Granite 4.0 H Micro, and Llama 3.3 70B Instruct FP8 Fast rows send an empty string as the content of an assistant turn that has only tool calls. These models reject a turn without string content, so replaying a tool call failed. The catalog source now carries `requiresAssistantContent`.
- `ValidateToolCallWithOptions` with `CoercePrimitives` wraps a single value sent for an array inside `anyOf` or `oneOf`, such as Pydantic's `Optional[List[str]]`, as it already did for a bare array. The union skipped the array branch because its pre-check never considered wrapping, so the call failed with an anyOf or oneOf violation.
- Tool validation accepts the boolean schemas `true` and `false` as property, `patternProperties`, `items`, tuple item, `anyOf`/`oneOf`/`allOf` branch, `not`, `if`/`then`/`else`, and `$ref` target subschemas: every value matches `true` and none matches `false`. They were rejected as "schema is malformed", and because properties are parsed eagerly, a boolean property schema failed every call to the tool, even when the call omitted that property.
- Radius device-code login polls at least one second apart, like the other device-code logins, and accepts an `interval` of 0. A tiny interval from the gateway made it poll in a tight loop, and 0 failed the login as an invalid interval.
- GitHub Copilot device-code login stops enabling unconfigured catalog models after 15 seconds. That best-effort step ran without a deadline, so a stalled Copilot request kept `LoginGitHubCopilotDeviceCode` from returning credentials it had already obtained.
- `ReasoningBudgetForContext` and `WithReasoningBudgetForContext` reserve the high thinking budget for the `max` level, as they do for `xhigh`, when the model maps it to a provider value rather than a token count. They reserved no thinking budget at `max` and did not raise the visible output cap, on about 200 catalog models.
- Tool validation percent-decodes `$ref` fragments before resolving them, as URI fragments require, so a reference such as `#/$defs/My%20Type` resolves. It was reported as a malformed schema. A reference that does not decode, or whose decoded form names nothing, such as one to a key that literally contains `%20`, is still resolved as written.
- Tool validation treats a null sent for an optional property as omitted when the property schema only nests a `$ref`, such as an array whose `items` is a reference. Any nested `$ref` disabled this, so the call failed with a type error that the same schema without the reference did not produce. A property that is itself a `$ref` is still left to validation.
- Radius usage keeps the gateway's `reasoning` and `cacheWrite1h` counts as `Usage.ThinkingTokens` and `Usage.LongCacheWriteInputTokens`. Both were dropped, so thinking tokens went unreported and 1-hour cache writes were priced at the 5-minute rate.
- Google Generative AI and Vertex streams drop unsigned empty text parts instead of emitting them as empty text blocks, which persistence treats as invalid. Gemini 4 Neon on Vertex sends one after a function call with finish reason `STOP`, so its tool-call finals no longer end with an empty text block or emit `text_start` and `text_end` events for it.

## [1.0.0] - 2026-11-22

See [release notes](docs/release-notes-v1.0.0.md).

### Added

- The catalog adds 52 OpenCode and Fireworks models: 22 OpenCode Zen and 10 OpenCode Go models served by OpenCode's live model lists, including Claude 5.5, Gemini 4, GPT-6.1 and 6.2, Muse, Mistral Large 4, Qwen 4 Max, and free preview models; 7 Fireworks Chat Completions models and routers for GLM 5.3 and Kimi K3 and K3.1 Pro; and 13 Fireworks Anthropic-compatible models and routers for DeepSeek V4.1 Flash, MiniMax M3.1 Flash, Muse Spark Open, and Qwen3.8. New Fireworks Anthropic-compatible models use adaptive thinking.
- Anthropic Messages supports message threads (beta), opt-in per model with `AnthropicMessagesCompat.SupportsMessageThreads`. With a session ID and caching, the server keeps the conversation and each later turn sends only its new messages when nothing earlier changed; rejected continuations are resent as a new thread or without threads, the `disable_continuation` provider option skips threading for a request, and `sigma.CleanupSessionResources` releases a session's thread state.
- GPT-6 models on OpenAI Responses and Codex now take the reasoning level as a `configuration_update` input item with a fixed `reasoning.effort` of `medium`, replaying each earlier turn's effort before it, so changing the thinking level mid-conversation keeps the prompt cache. `OpenAIResponsesCompat.SupportsMidConversationEffort` enables this for other models; the effort is recorded on the final message's `ProviderThinkingLevel`.
- OpenAI Responses, Azure, and Codex finals now report replayed reasoning that the API withheld from the model as `ProviderMetadata["input_transformations"]`, listing each removed item's `id` and `reason`, such as `prefix_mismatch` after an edit of earlier input. `turn_boundary` removals, which earlier models report for every previous turn, are left out.
- MiniMax (global and CN) and OpenCode Go add MiniMax-M3.1-Flash with adaptive effort thinking from low to max, and Kimi Coding adds Kimi K3.1 Pro, K3.1 Pro Highspeed, and K3-256K, with OpenCode Go adding Kimi K3.1 Pro, all with Kimi K3's request settings and their low, high, and max effort levels.
- Qwen Token Plan adds the Individual plan on the China endpoint (`ProviderQwenTokenPlanIndividualCN`, `qwen.RegisterIndividualCN`, `QWEN_TOKEN_PLAN_INDIVIDUAL_CN_API_KEY`) and lists each plan's current text models: Team routes gain DeepSeek V4 and V4.1 Flash, GLM-5 to 5.3, Kimi K2.5 to K2.7 Code, MiniMax-M2.5, and Qwen3.6 to 3.8 models alongside Qwen3.7 and 3.8 Max, and Individual routes gain DeepSeek V4.1 Flash, GLM-5.3, and Qwen3.8 Flash.
- The GitHub Copilot catalog adds Claude Sonnet 5.5, Claude Haiku 5.5, Gemini 4 Argon, and Gemini 4 Carbon, with pricing and reasoning levels from their direct-provider rows, and removes GPT-5.4 and GPT-5.5, which Copilot has retired.
- OpenAI Codex and Azure OpenAI Responses catalogs now include GPT-6.1 Sol, GPT-6.1 Terra, GPT-6.2 Astra, and GPT-6.2 Sol, with the pricing, long-context tiers, and reasoning levels of the direct OpenAI rows. Codex rows use Codex's context windows (272K for GPT-6.2 Astra, 500K for the others); Azure rows use 1.05M like the other Azure GPT-6 rows.
- The November 22 catalog review adds 75 text models through existing
  adapters, built from the models.dev snapshot with thinking and compatibility
  metadata copied from each model's closest reviewed sibling. It adds Claude
  Sonnet 5.5, Haiku 5.5, and Fable 5.2 on Anthropic, with their Bedrock and
  Vertex routes; Bedrock Claude Opus 5.5, Fable 5.1, and the regional Opus 5
  profiles; GPT-6.1 Sol and Terra and GPT-6.2 Astra and Sol on OpenAI; the
  GPT-6 generation on Bedrock; Gemini 4 Argon, Carbon, Hydrogen, and Neon on
  Gemini and Vertex, plus Gemini Pro (latest); DeepSeek Flash; Mistral Large 4;
  Qwen3.8 27B on Groq and Cerebras; and five NVIDIA NIM rows. It also corrects
  GPT-5 Pro's output limit, the Gemini Flash and Flash-Lite alias prices, and
  OpenRouter GPT-5.6 Sol's launch-era price. Direct OpenAI rows keep the 272K
  context default.

- The October Vertex catalog review adds 14 text models across the existing
  Claude and OpenAI-compatible MaaS routes, two Gemini image models, and
  Gemini Embedding 001. It refreshes native Gemini long-context pricing,
  Claude output limits, Llama pricing and limits, image aspect ratios, and
  retirement metadata. Default Vertex embedding batches respect Gemini
  Embedding's one-input limit. Default discovery excludes Gemini 3.1 Flash Lite
  Image and the three older text embedding IDs absent from the reviewed
  inventory; these exclusions do not declare provider retirement. These
  catalog changes add no adapters or live-validation claims.

- The September registry review adds 50 text models, GPT Image 1.5 and 2, and
  Gemini Embedding 2 through existing adapters. It refreshes 18 text entries,
  including provider-specific prices and long-context tiers, and removes 167
  text entries, three OpenRouter image previews, and direct Gemini Text Embedding
  004. Default discovery excludes IDs removed from the comparison inventory
  as well as confirmed direct-provider shutdowns.

- GPT-6 Astra is now available in the direct OpenAI and OpenAI Codex catalogs
  through their existing Responses routes, with text/image input, function
  tools, low through maximum reasoning, and message-anchored deferred tools.
  Both rows use a conservative 272K context default and 128K output limit,
  with cache pricing and higher-input cost tiers; Codex costs are
  API-equivalent estimates. Direct OpenAI also enables explicit prompt-cache
  controls. Catalog inclusion does not guarantee account access.

- Responses models can now opt out of automatic `max_output_tokens` through
  `OpenAIResponsesCompat.SupportsMaxOutputTokens`. Unspecified capability keeps
  existing behavior; explicit sampling and body overrides remain available,
  while Codex continues omitting the field unconditionally.
- Generated OpenRouter image metadata now includes Seedream 5.0 Lite and Pro,
  Qwen Image 3 and 3 Pro, Meta Muse Image, Grok Imagine Image 2.0, and four
  Recraft V4 Styles variants through the existing image adapter. Models without
  independently verified pricing retain zero-cost estimates.
- Z.ai and Z.ai Coding CN now include GLM-5.2 Highspeed and GLM-5.3 with
  million-token context limits and model-specific reasoning aliases. GLM-5.2
  receives API-equivalent estimated pricing, and both Coding Plan routes now
  apply the same evidence-backed estimates to GLM-5.1 and GLM-5V-Turbo. Z.ai
  Coding CN also adds the text-and-image GLM-4.6V model with Z.ai reasoning,
  streamed tools, and its required `max_tokens` field, while models without
  matching price evidence retain zero-cost estimates and default requests
  remain unchanged.
- Direct DeepSeek V4 Pro estimates use documented peak rates. The September
  registry review removes direct V4 Flash and V4 Flash Vision Exp discovery;
  custom vision metadata remains supported by the Chat Completions adapter.
- Direct Anthropic Claude Fable 5 requests can now opt into
  catalog-declared server-side refusal fallbacks through
  `AnthropicOptions.EnableRefusalFallbacks`. Defaults remain unchanged, while
  declared fallback responses report usage and estimated cost against the
  returned model's generated pricing.
- Direct Anthropic Claude Opus 5 now preserves the exact provider-native
  thinking effort on partial and terminal assistant messages and replays it
  for matching prior turns. Omitted reasoning defaults to `high`; explicit
  thinking off is rejected locally, and other Anthropic-compatible routes
  remain unchanged.
- `WithToolChoice` now provides provider-neutral automatic or disabled tool
  selection across built-in text providers while retaining provider-specific
  controls for required and named-tool selection.
- Text stream events now expose `StopReasonPending` on in-progress
  `PartialMessage` snapshots, including an empty snapshot on the initial start
  event, while terminal messages retain their existing stop reasons.
- Existing strict function-tool opt-ins now derive provider-compatible closed
  schemas for supported OpenAI-compatible Chat Completions, Responses, and
  Mistral Conversations routes, plus capability-gated Anthropic Messages
  models. Local validation also treats provider-emitted `null` placeholders
  for optional non-nullable arguments as omitted without mutating caller-owned
  schemas or arguments.
- Provider OAuth descriptors and registry auth summaries now identify known
  subscription-backed flows, allowing applications to distinguish them from
  generic OAuth sign-in without changing credential resolution or dispatch.
- GitHub Copilot OAuth callers can now discover the authenticated account's
  available model IDs and use the returned snapshot as a `Client.Models`
  filter without changing Sigma's curated catalog or enabling model policies.
- `IsRecoverableMaxTokens` now lets callers detect max-token completions that
  ended below the original requested or model output limit before any
  context-based clamping, without automatically replaying the request.
- Reviewed OpenAI Responses and Codex Responses models now load deferred client
  tools through native, message-anchored `additional_tools` items, while older
  capable models retain the existing client tool-search replay fallback.
- Text, image, and embedding requests can now require a minimum remaining OAuth
  lifetime before dispatch, triggering an early serialized refresh for stored
  credentials and Sigma's built-in caller-owned token providers without
  shortening provider refresh windows or changing omitted-option behavior.
- OpenAI-compatible Chat Completions, Responses, and Azure Responses requests
  now accept arbitrary request-scoped sampling parameters through
  `OpenAIOptions.SamplingParameters`; sampling values override typed request
  fields, while provider `extra_body` values retain final precedence.
- Caller-registered OpenAI-compatible models can now declare default arbitrary
  sampling parameters through `OpenAICompatibleModelConfig.SamplingParameters`
  or `MetadataOpenAISamplingParameters`. Sigma's core and typed request fields
  override model defaults, request-scoped sampling values override matching
  keys, and provider `extra_body` values retain final precedence.
- Direct OpenAI Responses requests can now be submitted for background
  execution through explicit provider-neutral submit, fetch, and cancel
  methods. JSON-serializable handles retain exact provider, API, model, and
  response ID provenance; each fetch performs one status check, while terminal
  responses reuse Sigma's existing content, tool, usage, cost, and incomplete
  response conversion. Existing streaming and completion requests are
  unchanged.
- Custom OpenAI-compatible Chat Completions models can now select
  `thinking_token_budget`, `thinking_budget`, or `thinking_budget_tokens`
  through `OpenAICompletionsCompat.ThinkingTokenBudgetField`, reusing Sigma's
  existing explicit reasoning-budget options while reserving 1,024 tokens for
  visible output. `SupportsThinkingTokenBudget` remains a backward-compatible
  alias for `thinking_token_budget`, and the explicit selector takes precedence.
- `cmd/sigma-evals-runner` now applies an independent, configurable timeout to
  each case/model/repetition run so one stalled provider call is recorded as an
  operational failure without cancelling later evaluations; the existing
  overall command timeout remains the hard invocation limit.
- Repository-internal Sigma evaluation harnesses can now execute bounded,
  caller-owned text tool loops while retaining complete usage and trace
  artifacts. The opt-in live runner adds a deterministic tool-call round-trip
  case that requires a matching successful call, result, and final answer.
- `cmd/sigma-surface-probe` now has an opt-in Vertex Anthropic Claude route
  over the existing `streamRawPredict` adapter. It defaults to the built-in
  Claude Sonnet 4.6 model, validates explicit model IDs locally, and reuses
  explicit Vertex project, location, API-key, or OAuth credential inputs
  without adding live provider calls to CI.
- `cmd/sigma-surface-probe -images` now has opt-in Google Gemini API and Vertex
  AI routes for Gemini image generation through `generateContent`. The probes
  reuse generated image models, validate explicit selections locally, isolate
  each case with its own timeout, and require actual image data for success
  while remaining outside deterministic CI. Generated Google image metadata
  now replaces retired Imagen 4 rows with Gemini 3.1 Flash Image for direct and
  Vertex routes, and the Vertex image adapter accepts Gemini inline-image
  responses while retaining Imagen `predict` compatibility for caller-defined
  models.
- Persisted tool-result messages can now carry optional `Usage` describing
  caller-owned tool execution. The metadata survives replay and handoff while
  remaining excluded from provider payloads, request-token estimates, model
  turn cost accounting, and evaluation usage totals.
- OpenAI-compatible Chat Completions models can now opt out of terminal
  `finish_reason` support through `OpenAICompletionsCompat`, accepting an
  explicit `[DONE]` marker while continuing to reject unmarked stream EOF.
- Qwen Token Plan Individual is now available as a distinct subscription route
  with eight curated models, including DeepSeek V4 Pro 0813, the shared
  international credential and endpoint, and model-specific Qwen thinking
  controls.
- Baseten now has a first-class OpenAI-compatible Chat Completions route with
  focused GLM 5.2 and Kimi K2.6 metadata, `BASETEN_API_KEY` discovery, and
  model-specific chat-template thinking controls.
- Generated direct xAI metadata now includes Grok 4.6 through OpenAI Responses
  with text and image input, function tools, 500k-token limits, tiered pricing,
  and low through `xhigh` reasoning levels.

### Changed

- The catalog drops the Vertex `gemini-flash-latest` and `gemini-flash-lite-latest` aliases, which Vertex now answers with 404 in the global location and no longer lists among its models. Use `gemini-3.8-flash` and `gemini-3.5-flash-lite`, which the aliases resolved to. The Gemini API rows with the same IDs are unchanged.
- The surface probe's `json_schema` case and its `json_schema_more_tokens` repair now check the reply against the requested schema, failing on prose, fences, missing, extra, or non-string fields, truncated output, and trailing JSON, so an upstream that accepts `response_format` but ignores the schema is no longer reported as `ok`.
- The surface probe's default overall `-timeout` is 30 minutes instead of 10, so a full OpenCode Go run no longer fails its later cases with `context deadline exceeded`.
- The catalog drops the deprecated Gemini API `gemini-3.5-flash` and `gemini-3.7-flash` rows, which Google now answers with Gemini 3.6 and 3.8 Flash, and replaces the deprecated Z.ai Coding Plan `glm-5.2-highspeed` row with `glm-5.3-highspeed`. Vertex Gemini 4 Neon and the Copilot Claude Opus 4.8 and Sonnet 4.6 rows are kept after review.
- The catalog drops 129 text models that their providers have retired or no longer serve, checked against provider deprecation pages and live model lists as of November 22, 2026. They span OpenAI, Azure OpenAI, Vertex, Mistral, Fireworks, OpenCode Zen and Go, NVIDIA, Together, Baseten, Cloudflare, Groq, MiniMax, GitHub Copilot, Ant Ling, and Xiaomi. Ling-3.1-flash, MiMo-V2.6-Flash, and MiMo-V2.6-Pro replace the retired Ant Ling and Xiaomi models, and the surface probe's NVIDIA default moves to Nemotron 3.5 Super VL.
- The surface probe sends requests with each model's catalog row instead of synthetic route defaults, so cases follow the row's API, inputs, thinking levels, limits, and compatibility settings. The Fireworks live model-metadata lookup is removed, the Codex route uses the `openai-codex` provider, and the xAI route registers Responses or Chat Completions to match each row.
- The surface probe now checks only models in sigma's built-in catalog. Routes no longer query the provider's live `/models` list, and `-models` rejects IDs that are not catalog rows for the route's provider before any request is sent.
- The GitHub Copilot catalog review adds Claude Fable 5.2, Gemini 4 Hydrogen and Neon, GPT-6.1 Sol and Terra, GPT-6.2 Astra and Sol, and MAI Code 2 and 2 Flash, and removes the retired Claude Opus 4.7, Gemini 3.5 to 3.7 Flash, GPT-5 Mini, GPT-5.4 Mini, Kimi K2.7 Code, and MAI-Code-1-Flash-Picker rows. New rows take Copilot's limits, prices, and reasoning levels from the models.dev snapshot and their request settings from the closest Copilot sibling.
- Generated Bedrock gpt-oss (including safeguard and versioned IDs) and GPT-5.4
  through 5.6 rows now advertise reasoning, and the GPT-5.x rows accept `xhigh`,
  matching the reference catalog. Reasoning levels on these models were
  previously rejected locally.
- Provider-authored numeric tool arguments now use `json.Number` throughout
  streaming, cancellation, persistence, validation, and replay; typed token
  counters and costs are unchanged.
- External embedding caches require a non-secret `CacheNamespace` and honor
  version 3 keys including the configuration digest. Older entries remain stored
  but are bypassed; regenerating embeddings may incur provider costs.
- Chat Completions and Google/Vertex text generation enforce a single alternative
  after effective payload overrides and hooks.
- `mise run go:build` compiles all packages with CGO disabled, produces no binary
  artifact, and runs in `mise run ci`. Cleaning remains an explicit task.

- Regenerated the OpenCode Zen and Go catalogues to the current 63- and
  27-model sets. The refresh adds newer Claude, Gemini, GPT, Grok, DeepSeek,
  GLM, Kimi, Qwen, Muse, and related models, reconciles route, capability,
  thinking-level, pricing, cache-pricing, and token-limit metadata, and removes
  ten models no longer present in the advertised catalogues.
- OpenCode live surface probes now use generated route metadata for known
  models and classify provider `RegionError` responses as upstream availability
  failures, including workspace-level China-hosting opt-in requirements.
- Kimi and Kimi Coding requests now use the Sigma-owned `sigma/kimi-coding`
  default user agent from the shared provider wrapper instead of duplicated
  model-catalog headers. Explicit provider, model, and request header overrides
  retain their existing precedence.

### Fixed

- OpenCode Go DeepSeek V4.1 Flash sends JSON schema response formats unchanged instead of downgrading them to JSON object mode; a live probe confirmed OpenCode Go accepts `json_schema` for the model.
- The surface probe's `go` route skips cases that OpenCode Go rejects for specific models: logprobs for Beam Free and DeepSeek V4.1 Flash, JSON object and JSON schema output for Iceman Contributor Free, required tool choice for the Muse Spark 1.2 and 1.3 contributor models, and the scalar thinking controls for Qwen3.7 Plus.
- Surface-probe `-handoff` and `-images` runs also stop sending requests once the overall `-timeout` passes, reporting remaining handoff sources, handoff replays, and image cases as `skipped` with attempt `overall_deadline`. Handoff runs skip credential resolution after the deadline.
- Once the overall `-timeout` passes, the surface probe sends no further requests and reports each remaining case, and any case the deadline cut short, as `skipped` with attempt `overall_deadline` instead of an `upstream_availability` failure. Repair attempts stop, and later routes skip credential resolution.
- The surface probe also skips the raw scalar thinking cases for OpenCode Go Hy4, which accepts only a thinking object. sigma turns its thinking off with `reasoning_effort`, which the probe still tests.
- The surface probe skips the raw `thinking: "none"` and `thinking: false` cases for models that use the DeepSeek reasoning format, such as DeepSeek, Kimi K2.6, MiMo, and Ling 3.1 Flash. Those models accept only the thinking object sigma sends, and upstream rejections of the scalar forms said nothing about sigma.
- Surface-probe Zen and Go runs choose cases by the API OpenCode routes each model to. Models served through Anthropic Messages, OpenAI Responses, or Gemini no longer receive raw Chat Completions fields such as `response_format`, `logprobs`, and `reasoning_effort`, which those APIs reject.
- Fireworks Kimi K3.1 Pro and the Kimi K3 Fast router accept the `off` thinking level, matching Kimi K3. A live surface probe showed Fireworks accepts disabled thinking for both.
- The catalog leaves out Fireworks Spot models. Spot requests for GLM 5.3 and Kimi K3 fail with a 403 or 404 for accounts without Spot access, under both the documented `models/<model>-spot` IDs and the `routers/` IDs.
- The surface probe no longer sends a disabled-thinking request to Fireworks models whose catalog metadata marks thinking off as unsupported, so thinking-only models such as GLM 5.3 no longer report an inconclusive `thinking_object_disabled` case.
- The Mistral Medium 3.5 catalog row uses Mistral's documented API ID, `mistral-medium-3-5`, instead of `mistral-medium-3.5`, and the Mistral adapter's reasoning-mode fallback matches the corrected ID.
- Anthropic, OpenAI Codex, and Radius browser logins now shut their callback server down gracefully, so the browser receives the full success page. Login completes from inside the callback handler and closed the server immediately, which could drop the page mid-response and show the user a connection error after a successful login.
- OpenCode Zen and Go requests now use OpenCode's protocol-specific endpoints under `https://opencode.ai/inference`: `/openai/v1` for Chat Completions and Responses, `/anthropic/v1` for Anthropic Messages, and `/google/v1beta` for Gemini, with the same paths under `/inference/go` for OpenCode Go. `opencode.ZenBaseURL` and `GoBaseURL` now name the `/inference` OpenAI-compatible bases. Every protocol was sent to the older shared `/zen/v1` and `/zen/go/v1` bases, which OpenCode no longer documents.
- Qwen Token Plan providers now default to the current QwenCloud (`token-plan.maas.qwencloudapi.com`) and Qianwen AI Platform (`token-plan.maas.qianwenaiapi.com`) gateways, and read per-plan keys first: `QWEN_TOKEN_PLAN_TEAM_API_KEY`, `QWEN_TOKEN_PLAN_INDIVIDUAL_API_KEY`, and `QWEN_TOKEN_PLAN_TEAM_CN_API_KEY`, falling back to the shared `QWEN_TOKEN_PLAN_API_KEY` and `QWEN_TOKEN_PLAN_CN_API_KEY`. Team and Individual plans issue different keys, so one shared variable could serve only one of them; the former `*.maas.aliyuncs.com` hosts reach the same gateways and keep working.
- Azure OpenAI Responses GPT-5.4, GPT-5.4 Pro, GPT-5.5, GPT-5.5 Pro, and GPT-5.6 Luna, Sol, and Terra now carry the long-context price tier above 272K input tokens that their OpenAI rows have. Without it, cost estimates for long Azure prompts used the base price.
- Images in user and tool messages sent to a model without image input are now replaced with a placeholder note on every built-in adapter except Radius. Anthropic, Google, Bedrock, and Mistral rejected the whole request, and OpenAI dropped the images silently, so a conversation that once contained a screenshot could never move to a text-only model.
- Streaming long tool arguments no longer copies the whole decoded argument value on every delta. Beyond 16 KiB, `PartialToolCall.ProviderMetadata["arguments"]` is attached only to the deltas where the amortized decode refreshed it (`argumentsText` stays current on every delta), and tool-call blocks in non-terminal `PartialMessage` snapshots carry the accumulated argument text instead of a decoded copy. Each delta deep-copied the arguments twice, so total work grew quadratically with argument size.
- `ValidateToolCall` now enforces `minItems`, `maxItems`, `uniqueItems`, `prefixItems`, `minProperties`, `maxProperties`, `exclusiveMinimum`, `exclusiveMaximum` (numeric and draft-04 boolean forms), and `multipleOf`, comparing numbers exactly. These keywords were ignored, so arguments such as an empty array for `minItems: 1` passed validation and reached the tool.
- `ValidateRequest`, `MarshalRequest`, and `UnmarshalRequest` now accept a tool call ID that a later assistant turn reuses, and match its tool results to the newer call. Any reuse anywhere in the history was rejected, so a transcript from a provider that reuses IDs across turns could not be persisted at all. Duplicate IDs within one assistant message are still rejected.
- Server-sent event streams that begin with a UTF-8 byte order mark no longer lose their first event, and the context-aware stream body returns `io.EOF` unwrapped at the end of the body. The mark became part of the first field name, and the wrapped `io.EOF` made `io.ReadAll` report an error at a normal end of stream.
- `MaxTokensForContext`, `ReasoningBudgetForContext`, and automatic max-token clamping now keep 15% of the estimated input (at least 4,096 tokens) free in the context window while that still leaves 32,768 output tokens, and otherwise keep the fixed 4,096-token margin with output capped at 32,768. The fixed margin alone let OpenRouter, which counts input up to 12% higher, reject large prompts for exceeding the context window.
- `OpenAICompletionsCompat.RequiresAssistantContent` sends `content: ""` on assistant turns that contain only tool calls, and `SupportsPromptCacheKey` set to unsupported on `OpenAICompletionsCompat` or `OpenAIResponsesCompat` omits `prompt_cache_key`. Servers that reject a missing assistant content or an unknown `prompt_cache_key` had no way to be accommodated.
- Custom Gemini and Vertex models before Gemini 3 without a thinking-level mapping now send `thinkingBudget` for a reasoning level (the Gemini 2.5 Pro, Flash, and Flash-Lite budgets, or `-1` for dynamic thinking) instead of `thinkingLevel`, which those models reject. Gemini versions are also detected in prefixed IDs such as `vendor-gemini-4-argon`, so those models send the tool call IDs Gemini 3 and later require.
- `anthropic.WithMessagesCompat(anthropic.MessagesCompat{AdaptiveThinking: true})` now selects adaptive thinking for models whose metadata names no thinking format. The detected budget default always took precedence, so the override had no effect and adaptive-only routers rejected the budget thinking request.
- OpenRouter reasoning models without an `off` thinking-level mapping now send `reasoning.effort: "none"` for an explicit `ThinkingLevelOff`. Nothing was sent, so OpenRouter applied the model's default reasoning and billed reasoning tokens although thinking was turned off.
- Azure OpenAI Responses requests with `CacheRetentionLong` no longer send `prompt_cache_retention` unless the model's `OpenAIResponsesCompat.SupportsLongCacheRetention` is explicitly supported. Azure does not document the field, so deployments that reject it failed long-retention requests; explicit `prompt_cache_options` support and caller-supplied cache directives are unchanged.
- Z.ai-format Chat Completions requests now send `reasoning_effort` only when the model declares support for it, as the GLM-5.2 and GLM-5.3 rows do. GLM-4.6V, GLM-4.7, GLM-5 Turbo, and custom Z.ai models received it alongside `thinking.type` although they do not accept it.
- Radius finals now report the gateway's `responseModel` through `AssistantMessage.ResponseModel()`. It was ignored, so for virtual models such as `cheap` the physical model that answered was unknown.
- Anthropic subscription requests now identify as Claude Code 2.1.322 instead of 2.1.280.
- `sigma.Options` and `sigma.AuthResolution` now redact their API key, header values, and provider environment values when formatted with `%v`, `%+v`, `%#v`, or `%s`, and the Codex WebSocket error for a malformed proxy URL no longer quotes the URL. Logging either struct printed the API key, and a proxy password in `HTTPS_PROXY` appeared in the error.
- Anthropic browser login now bounds its authorization-code exchange to 30 seconds, and Kimi Coding device login polls for 15 minutes when the device authorization response omits `expires_in` instead of failing with "missing fields". A token endpoint that never answered hung the Anthropic login, which has no other deadline.
- Device-code logins for GitHub Copilot, Kimi Coding, and xAI now wait at least one second between token polls, xAI adopts the interval sent with `slow_down` instead of always adding five seconds, and GitHub Copilot waits one interval before its first poll. A zero or tiny server interval made polling a tight loop, xAI could keep polling early, and Copilot's immediate first poll always returned `authorization_pending`.
- `CredentialStore` now documents that a `ModifyCredential` implementation must complete the write of a credential returned by its callback even if the context has been canceled. Sigma refreshes stored OAuth tokens inside that callback, so a store that abandoned the write on cancellation lost a rotated refresh token.
- OAuth token providers for Anthropic, OpenAI Codex, GitHub Copilot, Kimi, Radius, and xAI now return an `OnRefresh` failure as an error that `errors.Is` and `errors.As` can reach, still without quoting it, and retry the save on the next `Token` call. The cause was discarded, and later calls used the refreshed credentials without saving them, so a process that exited before another refresh left only the already-rotated refresh token in the store.
- Bedrock's default credential chain no longer uses `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` when `AWS_PROFILE` is set explicitly, matching the AWS SDKs. A profile without static keys, such as an SSO, `credential_process`, or `role_arn` profile, fell back to the ambient keys and signed requests as a different identity; it now continues to the container, web identity, and instance sources.
- `LoginGitHubCopilotDeviceCode` now enables the policy of built-in GitHub Copilot catalog models that the account offers but has not configured, such as Claude and Grok models. Those models were listed as available after login but failed until enabled through `EnableGitHubCopilotModels`. Enablement is best effort and does not fail the login.
- Anthropic, OpenAI Codex, and Radius browser logins now cancel the context passed to `OnManualCode` when the browser callback completes first, as OpenRouter already did. The prompt kept running, so a caller reading stdin swallowed the next line the user typed.
- Radius browser login no longer panics when the redirect URI's path is `/` or contains characters that are not valid in a `ServeMux` pattern, such as a space or braces. The callback path was registered as a pattern beside a `/` fallback, so these paths panicked after the listener had opened; the callback server now compares the request path directly.
- GitHub Copilot now re-validates a stored or supplied account base URL before sending the bearer token to it. The URL must be an `https` origin on a GitHub Copilot, GHE.com, or enterprise host, with no port, userinfo, or path; otherwise it is derived again from the token. An enterprise domain that includes a port now matches its hosts. Credentials stored before `proxy-ep` validation, or edited in a credential store, kept sending the token to any host until the next refresh.
- OAuth tokens are now refreshed five minutes before they expire instead of one minute, for stored credentials and the Anthropic, Codex, GitHub Copilot, Kimi, Radius, and xAI token providers. A host clock running more than a minute fast, or a retry started in the last minute, sent an expired bearer token and got a 401. An explicit `RefreshBefore` still overrides the default.
- Anthropic browser login now fails when the IPv6 loopback callback port cannot be claimed for any reason other than the host having no IPv6 loopback. Only `EADDRINUSE` stopped it before, and on Windows the in-use error is a Winsock code that never matched, so login listened on IPv4 alone while another process could receive the callback on `[::1]`.
- Mistral Conversations requests now send `store: false` unless the `store` provider option is set. The Conversations API keeps conversations server-side by default, so every transcript sent through sigma was retained by Mistral although sigma resends the full history each turn and never reuses a stored conversation.
- `TransformRequestForModel` and `TransformMessagesForModel` now drop thinking recorded by a different provider, API, or model, or replayed to a target without reasoning support, and report each block as `HandoffChangeThinkingDropped` with a `DroppedThinkingBlocks` count. They converted it to `<thinking>`-tagged text, which the target read as part of its own visible replies. `HandoffChangeThinkingConverted`, `HandoffReport.ConvertedThinkingBlocks`, and `WithHandoffThinkingDelimiters` are deprecated and no longer used.
- Direct OpenAI GPT-5.4, GPT-5.4 mini, GPT-5.4 pro, and GPT-5.5 now declare all tools in the top-level tool list instead of loading deferred tools through `additional_tools` or tool search. These models put dynamically loaded tools in a namespace and reject replayed calls without it, so switching to them after another model had called tools failed with "Missing namespace for function_call".
- GitHub Copilot now reports reasoning tokens from the top-level `usage.reasoning_tokens` when `completion_tokens_details` omits them, sends `reasoning_effort` for Gemini 3.5 to 3.8 Flash and Kimi K3 with their supported levels, and sends `strict: true` for opted-in tools on its Claude models. Reasoning tokens were always zero, the thinking level was never sent to those models, and strict tools were never sent on Copilot Claude.
- Bedrock Claude requests with reasoning now keep `anthropic_beta` values supplied through `BedrockOptions.AdditionalModelRequestFields`, adding the interleaved-thinking or thinking-binding beta after them. The thinking beta replaced the caller's list, so a beta such as `context-1m-2025-08-07` was silently dropped and long prompts failed.
- Chat Completions requests to DeepSeek, Together, Cerebras, Z.ai, and Cloudflare Workers AI now send `stream_options.include_usage`. These hosts only report usage on a stream when asked, so final messages had no usage or cost.
- Whitespace-only tool output, such as a command that prints only `\r\n`, is now treated as empty: Chat Completions and Responses send the `(no tool output)` or image placeholder, and Gemini sends an empty result. It was sent as is, and some providers reject whitespace-only tool content with a 400.
- Bedrock Claude turns that stop with `model_context_window_exceeded` now fail with a context-overflow `ProviderError`, so `ClassifyError` and `IsContextOverflow` report overflow, as on direct Anthropic Messages. The stop reason was unrecognized and returned an unclassified "unhandled stop reason" error.
- Gemini and Vertex Gemini turns that finish with `CONTINUATION` now end with `StopReasonMaxTokens` instead of a provider error. The reason reports that the per-request token limit was reached before the answer was complete, so the truncated turn was valid output.
- Cached Codex WebSocket connections are now reused for at most 45 minutes instead of 55. A long reasoning response started on a 54-minute-old connection could still be cut off by the backend's 60-minute limit mid-stream, after which the turn failed without an SSE fallback.
- OpenAI Codex requests now send `max_output_tokens` when `MaxTokens` is set, raised to the 16-token minimum, unless the model sets `OpenAIResponsesCompat.SupportsMaxOutputTokens` to unsupported; explicit sampling and body overrides apply as on other Responses routes. The field was always deleted, so caller output caps were ignored on Codex.
- OpenAI Codex requests now send the system prompt as a leading `developer` input message instead of top-level `instructions`, and no longer fill in a default `You are a helpful assistant.` instruction. From GPT-6.2 on, the Codex backend appends `instructions` after the input, so the system prompt was never served from the prompt cache.
- Strict tool schemas now reject nodes with no `type`, `anyOf`, or `enum`, such as `items: {}` or a bare `const`, before dispatch. Strict modes reject untyped nodes, so these tools were sent and the request failed with a 400.
- Anthropic Messages strict tools now reject, before dispatch, the schema keywords Claude's strict mode does not accept: numeric bounds, `multipleOf`, `maxItems`, `uniqueItems`, contains and property-count bounds, `minItems` other than 0 or 1, and unsupported `format` values. They were sent with `strict: true`, and Claude rejected the whole request with a 400.
- OpenCode Zen Claude Opus 5, Opus 5.5, and Fable 5.1 now use mid-conversation effort, which sends `thinking.block_binding` with `drop_block`. OpenCode forwards both to Claude, and without `drop_block` replayed thinking was rejected with a persistent 400 once the system prompt, tools, or history changed.
- Claude Sonnet 5 on Anthropic, Vertex, GitHub Copilot, Cloudflare AI Gateway, and Vercel AI Gateway, Opus 4.7 and 4.8 on Anthropic and Vertex, and Vertex Opus 5, Opus 5.5, Sonnet 5.5, and Haiku 5.5 now mark temperature unsupported. These Messages rows lacked the marker, so a request with `Temperature` and no thinking sent it and Anthropic rejected the request.
- `IsContextOverflow` no longer reports overflow for an HTTP 429 without a structured code whose message mentions tokens, such as "Too many tokens, please wait before trying again." `ClassifyError` already treats that response as rate limited, so callers compacted their context for a throttled request.
- OpenCode `FreeUsageLimitError` and `GoUsageLimitError` responses are now classified as quota and are not retryable. The classifier compared the lowercased code against `freeusage_limit_error` and `gousage_limit_error`, which never matched, so these 429s were rate limited unless their message happened to mention a usage limit.
- Zhipu and Z.ai error code `1308`, the plan usage cap, is now classified as quota and is not retryable. It arrives as an HTTP 429 with a Chinese message that matched no quota wording, so it was rate limited and retried although the cap resets after hours.
- Provider errors with a numeric `code` and no textual code, type, or status, such as `{"error":{"code":504,"message":"Gateway error"}}`, now keep that code as `ProviderCode`, and an HTTP status sent as the code classifies the error when it arrived without one. The number was decoded as a float and dropped, so these mid-stream gateway errors were unknown and not retryable. Textual codes, types, and statuses such as Google's `INTERNAL` still take precedence.
- `ClassifyError` now treats more mid-stream gateway and transport failures as retryable: "timed out", network and connection errors, "connection reset by peer", relayed `ECONNRESET`, `EPIPE`, `ECONNABORTED`, `ECONNREFUSED`, and `ETIMEDOUT` codes, HTTP/2 stream failures, "stream disconnected before completion", "cut short after the reply had begun", "ended the response before it was complete", "connection to the provider was reset", "reported a failure while generating the response", "repeat the request later", ChatGPT subscription-sharing outages, and the Codex WebSocket connection limit. Standalone `5xx` and Cloudflare `52x` statuses in message text are transient and `429` is rate limited when nothing else matches. These errors arrive without an HTTP status, so they were unknown and not retryable.
- OpenAI Responses, Azure, and other Responses routes now request `reasoning.encrypted_content` for reasoning models when no reasoning level is set. Those models still reason at the provider's default effort, but the reasoning came back without encrypted content under `store: false`, so it was dropped on the next turn while its tokens were billed. An explicit `ThinkingLevelOff` and models without reasoning metadata still send no `include`.
- Bedrock Claude requests with `BedrockOptions.ResponseFormat` (and `WithStructuredOutput`) no longer send thinking. The response format forces its synthetic tool, and Claude rejects thinking with a forced `tool_choice`, so every structured-output request with a reasoning level failed with a 400.
- OpenAI Responses deferred submit, fetch, and cancel now read at most 64 MiB of the response body and return a provider response error when it is larger. The body was decoded with no size limit, so a misbehaving endpoint or proxy could make the client read without bound.
- Radius catalog refreshes now reject a catalog whose `baseUrl` is not on the gateway's scheme, host, and port. Any http(s) URL was accepted, and model requests then sent the Radius credential to that host, including over plain HTTP; a different path on the gateway origin is still allowed.
- GitHub Copilot now uses a token's `proxy-ep` host only when it lies under `githubcopilot.com`, `ghe.com`, or the configured enterprise domain. The host was taken from the token without validation and every request carried the token there as a bearer credential; other hosts, including values with ports, paths, or userinfo, now fall back to the enterprise or individual endpoint.
- HTTP redirects no longer send provider credential headers to another origin. Go strips only `Authorization` and cookies on cross-host redirects, so `x-api-key`, `x-goog-api-key`, Azure `api-key`, and `cf-aig-authorization` followed a redirect to any host, including over HTTPS-to-HTTP downgrades. Cross-origin redirects now keep only `Accept`, `Accept-Encoding`, `Accept-Language`, and `User-Agent`; downgrades to plain HTTP and cross-origin redirects that would resend the request body fail. Same-origin redirects and caller `CheckRedirect` policies are unchanged.
- The OpenAI Codex catalog no longer lists `gpt-5.5` or `gpt-5.3-codex-spark`, which the Codex backend rejects for ChatGPT accounts, so callers picking them from the registry failed at request time. The surface probe's default Codex model is now `gpt-5.6-terra`. Direct OpenAI and other routes keep these models.
- `Model.SupportsThinkingLevel` no longer reports `xhigh` and `max` as supported on thinking models without a `ThinkingLevelMap` or `ThinkingLevels`, such as GPT-5, o3, and Claude Sonnet 4.5. These levels already required an explicit map entry when a map was present, but models with no map accepted them, so callers could request levels the model does not offer. Claude Sonnet 4.6 rows now map `max`, and Sonnet 5 rows map `xhigh` and `max`, keeping the levels those models support.
- The Anthropic browser OAuth login now also listens on `[::1]` at its callback port and treats a port already held there as unavailable. It listened only on `127.0.0.1` while redirecting to `localhost`, so a local process listening on `[::1]` at the same port could receive the callback, and because Anthropic uses the PKCE verifier as the state, redeem the login.
- Bedrock ECS container and EC2 instance metadata credential requests now connect directly instead of through `HTTP_PROXY` when no custom HTTP client is configured. Go bypasses environment proxies only for loopback hosts, so on proxied hosts the IMDS session token, the container authorization token, and the returned AWS credentials crossed the proxy, and a forward proxy could answer with its own credentials.
- Direct Anthropic budget thinking now uses default budgets of 8,192 tokens for `medium` and 16,384 for `high` and `xhigh`, matching Bedrock Claude and `MaxTokensForContext` estimates. It sent half those budgets (4,096 and 8,192) for `medium` and `high`, so the same reasoning level thought less on the direct API than on Bedrock. Explicit budgets and model-mapped values are unchanged.
- Responses replay now gives an assistant message a generated `msg_` ID when its reasoning item is not replayed or the message was recorded by a different provider, API, or model, as tool items already did. The original ID was always sent, which OpenAI can reject as a message provided without its required reasoning item.
- OpenAI Responses, Azure, and xAI Responses requests with a session ID and caching enabled now send the `session-id` affinity header instead of `session_id`. OpenAI documents `session-id`, and proxies such as nginx drop header names containing underscores, which lost session affinity and prompt-cache hits.
- `ClassifyError` now classifies Anthropic `api_error` provider codes, which arrive as mid-stream error events without an HTTP status, as transient and retryable, along with gateway failures reported as "connection closed", "stream was interrupted", `upstream_stream_read_error`, "service is temporarily unavailable", "returned an empty response", and similar text, and treats `rate_limit` and `ratelimit` wording as rate limiting. These errors were classified as unknown and not retryable.
- HTTP retries now default to a 60-second `DefaultMaxRetryDelay` and exponential backoff from a 500ms `DefaultRetryBaseDelay`, doubling up to 8 seconds with up to 25% jitter. The previous 2-second cap failed typical `Retry-After: 5` rate-limit responses immediately with `ErrRetryAfterExceedsMaxDelay`, and the 100ms linear backoff retried overloaded providers too quickly to recover.
- OpenAI-compatible text and image requests now skip empty model-metadata header values. Every OpenRouter catalog row carries empty `HTTP-Referer` and `X-Title` placeholders, which were applied after provider headers, so an app attribution configured with `openrouter.WithHeader` was replaced by an empty header.
- OpenRouter requests made with the caller's own provider key (BYOK) now report `Cost.ProviderReportedCost` as OpenRouter's fee plus the upstream inference cost from `cost_details`, and report no provider cost when those details are incomplete. The fee alone was reported, often $0, and `is_byok` and `cost_details` were dropped from `Usage.Raw`.
- `ValidateToolCall` now treats a `null` in an optional property whose schema rejects null as omission for every tool, not only strict tools, and `CoercePrimitives` wraps a single value sent for an `array` property in a one-item array. Calls such as `{"limit": null}` against an optional integer or `{"paths": "a.txt"}` against a string array previously failed validation.
- Bedrock now takes the request region from any Bedrock ARN used as the model ID, including system inference profile, provisioned, imported, and foundation model ARNs and ARNs supplied through the `model_id` provider option. Only application inference profile ARNs were recognised, so other ARNs used `AWS_REGION` or failed with "region is required". An explicitly configured region still takes precedence.
- Mistral Conversations no longer rejects requests whose history contains thinking when the target model has no thinking support. A capability check ran before the replay transform and returned `ErrorUnsupported` for any thinking block, including thinking from other models that the transform drops.
- Google Gemini and Vertex tool schemas now send string and number `const` values as single-value `enum`s in `parametersJsonSchema`. Gemini ignores `const` there, so models could emit any value for a constant parameter or discriminator, and `ValidateToolCall` then rejected the call.
- Anthropic Messages tool schemas are now sent as a root object schema keeping `properties`, `required`, `additionalProperties`, `$defs`, and `definitions`. Schemas with a root `anyOf`, `oneOf`, or `allOf`, or without a root `type`, were forwarded unchanged and Anthropic rejected the whole request with a 400. Strict tools are unchanged.
- Anthropic models with mid-conversation effort (Claude Opus 5, Opus 5.5, and Fable 5.1) now send a fixed top-level `output_config.effort` of `low` instead of `high`. Organizations that cap effort reject requests containing any level above the cap, so every request failed under a cap below `high`; the per-message effort markers still carry the requested level.
- Mistral adjustable-reasoning models (Mistral Small 2603 and Medium 3.5) now send `reasoning_effort: "none"`, or the model's mapped off value, for an explicit `ThinkingLevelOff`. Off previously sent nothing, leaving the model at its default effort. An unset level is unchanged.
- Direct Claude Opus 5 now accepts `ThinkingLevelOff`: it sends `thinking: {type: "disabled"}` with no top-level effort, effort markers, or mid-conversation effort beta. Off was rejected locally on every mid-conversation effort model; models that cannot disable thinking, such as Opus 5.5 and Fable 5.1, still reject it from metadata.
- An explicit `ThinkingLevelOff` on OpenAI Responses and Azure reasoning models now sends `reasoning.effort` with the model's mapped off value, or `none`, and Chat Completions `reasoning_effort` routes send a mapped off value such as OpenCode Go's `none`. Off previously sent no reasoning field, so the model reasoned at its default effort. GitHub Copilot Responses still omits it, and an unset level still keeps the provider default.
- Replayed thinking from a different provider, API, or model is now dropped instead of sent as text. Anthropic, Bedrock, and Mistral received it inside `<thinking>` tags and Gemini as bare text, and Chat Completions routes that require `reasoning_content`, such as DeepSeek, received it as the target model's own reasoning; those routes now send an empty `reasoning_content`. Text and tool calls are kept, and the opt-in handoff helpers are unchanged.
- OpenAI Responses, Azure, Codex, and GitHub Copilot Responses function tools without strict metadata now send `strict: false`. The Responses API treats an omitted `strict` as `true`, so non-strict tools ran in strict mode on a schema that was not made strict-compatible, and models filled optional properties with empty or invented values.
- Bedrock adaptive-thinking Claude models (Opus 4.6 and later, Sonnet 4.6 and later, and the Claude 5 family) now always send adaptive thinking with an effort when thinking is requested. An explicit `ThinkingBudgetTokens` previously sent `thinking.type: enabled` with `budget_tokens`, which these models reject, and dropped thinking block binding. A zero or negative budget still disables thinking.
- Google Gemini and Vertex text streams that finish with `OTHER`, `FINISH_REASON_UNSPECIFIED`, or an unrecognised finish reason now return a non-retryable `ProviderError` wrapping `ErrProviderResponse` with `StopReasonError`, instead of a successful `unknown` stop, keeping partial output, usage, and the raw finish reason. Image generation still reports unrecognised reasons as `unknown`.
- OpenAI Chat Completions streams that finish with an unrecognised `finish_reason`, such as DeepSeek's `insufficient_system_resource`, now return a typed provider error naming the reason instead of a successful `unknown` stop, keeping the partial output, later usage, and raw `finish_reason` metadata on the final message. `stop`, `end`, `length`, `tool_calls`, `function_call`, and `content_filter` are unchanged.
- Codex Responses streams that end with `response.done` now honour the response status: `failed` and `cancelled` responses return errors (provider errors when the response carries one), and `incomplete` responses are handled like `response.incomplete`, so only `max_output_tokens` finishes with `StopReasonMaxTokens`. Previously every `response.done` finished as a successful turn, and over WebSocket the failed response became the next turn's `previous_response_id`.
- Bedrock Claude requests with `CacheRetentionLong` or `CacheRetentionPersistent` now send cache points with `ttl: "1h"`, the Converse wire value, instead of the enum name `ONE_HOUR`, and Converse usage counts `cacheDetails` entries with `ttl: "1h"` as one-hour cache writes, so `LongCacheWriteInputTokens` and one-hour cache write cost are no longer zero.
- GitHub Copilot business, enterprise, and data-residency accounts are routed to the endpoint in their token's `proxy-ep` field for Chat Completions, Responses, and Anthropic Messages models, whether the token comes from a stored credential or `GitHubCopilotOAuthTokenProvider`; requests previously always went to the individual endpoint. `OAuthAuth.BaseURL` lets stored OAuth descriptors supply such a per-credential endpoint.
- A stored OAuth credential whose refresh fails, whose refreshed token misses `WithOAuthMinimumValidity`, or whose token derivation fails now fails the request instead of falling back to environment API keys or default provider callbacks. The error still wraps `ErrCredentialUnavailable` where it did before.
- Xiaomi MiMo API-billing and token-plan models send only the `thinking` on/off toggle instead of also sending `reasoning_effort`, which MiMo rejects for values such as `minimal`, and accept only the `off` and `high` reasoning levels.
- Anthropic Messages and Bedrock Claude requests move the images of error tool results (`IsError`) after all of the turn's tool results, captioned with the tool call, and leave a text placeholder in the result, because both APIs reject error tool results containing images. Successful tool results and other Bedrock models keep images in place.
- OpenAI Responses, Azure, and Codex requests no longer send `reasoning.budget_tokens`, which the Responses API does not accept, when `ThinkingBudgetTokens` is set (for example by `WithReasoningBudgetForContext`); a budget without a reasoning level no longer enables reasoning or the encrypted-reasoning include.
- `ValidateToolCallWithOptions` with `CoercePrimitives` skips union branches whose own or property type, enum, or const cannot match even after coercion before coercing their nested values, so arguments for recursive discriminated `anyOf`/`oneOf` schemas that fail validation no longer take time doubling with each nesting level.
- Final messages for provider errors raised mid-stream (for example an OpenAI Responses `response.failed` with `context_length_exceeded` or an Anthropic `model_context_window_exceeded` stop) now carry the provider diagnostic, so `IsContextOverflow(final, 0)` agrees with `ClassifyError`.
- Stream partial snapshots accumulate delta-only text, thinking, and tool-argument events (as sent by Radius and custom `NewStream` providers) without re-copying the block on every event.
- Streaming long tool-call arguments is no longer quadratic: decoded partial arguments are refreshed on every delta up to 16 KiB and then each time the text grows by an eighth, so a 256 KiB argument streamed in 32-byte deltas parses in about 0.1 s instead of 13 s.
- `ValidateToolCall` checks each object property's type, enum, and const before validating nested values, so recursive discriminated `anyOf`/`oneOf` schemas validate in time linear in argument depth instead of doubling with each nesting level.
- Bedrock Claude requests without `MaxTokens` send the model's output limit as `inferenceConfig.maxTokens`, so plain and adaptive-thinking responses are no longer cut off at Bedrock's 4,096-token default.
- Direct OpenAI Chat Completions requests (the `openai` provider or `api.openai.com`) send `max_completion_tokens` instead of `max_tokens`, which OpenAI reasoning models reject.
- Gemini models before Gemini 3 (direct and Vertex) keep all function responses for one assistant turn in a single user turn when a tool result contains images; the image turn now follows the whole run of tool results instead of splitting it.
- The retrieval splitter finds separator positions with a binary search, so splitting a large document is no longer quadratic in its length.
- `SplitRetrievalText`, `SplitRetrievalDocuments`, and `InMemoryRetrievalIndex.AddDocuments` no longer panic or emit overlapping byte ranges for text containing invalid UTF-8.
- OpenCode models routed to Responses, Anthropic Messages, or Gemini now replay their own history recorded with the catalog `Model.API`, keeping encrypted reasoning, signatures, and tool item IDs instead of treating the turn as foreign.
- OpenAI Responses replay omits a `function_call` or `custom_tool_call` item ID when the reasoning item before it is not replayed, avoiding the "function_call was provided without its required reasoning item" rejection for reasoning without encrypted content and for history from another OpenAI-family provider.
- Bedrock throttling (`429` with `X-Amzn-Errortype: ThrottlingException` and "Too many tokens, please wait") and rate-limit or gateway-timeout bodies that mention "context" are no longer classified as context overflow, so they stay retryable and `errors.Is(err, sigma.ErrContextOverflow)` is false for them.
- Provider adapters no longer send empty tool-schema objects such as `"properties":{}` or `"items":{}` as `null` when the schema is built from `map[string]any` values, and typed schema containers such as `map[string]sigma.Schema` are copied instead of shared with the caller.
- The eval runner no longer requires a Go module when `-artifact-dir` or `SIGMA_EVAL_ARTIFACT_DIR` names the artifact directory; only the default `.eval/` location needs the module root.
- `sigma-surface-probe -handoff` now applies `-case-timeout` to each source context and target replay, so one stalled route no longer consumes the whole run.
- The `sigma-surface-probe` README now describes when `no_working_attempt` is actually emitted (image probes without the required output and failed handoff model discovery) and notes that failed text repairs keep their original classification.
- `sigma-surface-probe` image probes now retry HTTP 5xx and connection-reset failures, as the README describes, instead of only retrying responses without an image.
- Embedding vector utilities now return `ErrEmbeddingVectorNonFinite` for vectors containing NaN or infinity, instead of producing NaN scores and unstable rankings.
- `Client.Embed` now rejects provider responses whose vector count differs from the input count, rather than returning misaligned vectors.
- `sigmatest` faux image and embedding providers now fail with "no scripted response queued" when their script queue is empty, as the text faux provider does, instead of returning an empty success.
- Google Gemini image requests now map `1024x1536` and `1536x1024` sizes to the `2:3` and `3:2` aspect ratios instead of dropping them.
- OpenAI image edits with several uploaded images now send them as `image[]` multipart parts, as the edits endpoint and the OpenAI SDKs expect, instead of repeating `image`.
- OpenAI and Google image generation now return a typed `ProviderError` when a successful response exceeds 64 MiB, instead of truncating it into a misleading JSON decode error.
- Radius requests now send the gateway's transcript context: the system prompt and tools travel in a leading `system` message with `toolsAdded`, replacing the pre-0.86 `context.systemPrompt` and `context.tools` fields.
- Radius requests now forward `Options.ToolChoice` as `options.toolChoice` instead of dropping it.
- Bedrock streams now surface `:message-type: error` event-stream frames as provider errors, using their `:error-code` and `:error-message` headers, instead of ignoring them.
- Bedrock Converse tool specs now omit `description` when a tool has none, rather than sending an empty string that fails the API's minimum-length check.
- Vertex Anthropic requests now send the `anthropic-beta` header computed for direct Anthropic requests (provider `anthropic_beta`, tool streaming, interleaved thinking, refusal fallbacks, and mid-conversation effort betas).
- Kimi Coding OAuth refresh now retries transport errors, 429, and 5xx responses up to three times with 1s, 2s, and 4s backoff. Rejected refresh tokens still fail immediately.
- GitHub Copilot device login now adopts the `interval` that GitHub returns with `slow_down`, rather than always adding five seconds.
- Bedrock now rejects a plain-HTTP `AWS_CONTAINER_CREDENTIALS_FULL_URI` that targets a host other than loopback or the ECS/EKS credential addresses, so the container authorization token is not sent in clear text to an arbitrary host.
- `StoredCredential`, the provider OAuth credential structs, Bedrock `StaticCredentials`, and `openai.AzureAccessToken` now print redacted descriptions under `fmt` verbs instead of exposing tokens and keys.
- Bedrock's default credential chain now prefers an explicitly set `AWS_PROFILE` with static keys over ambient `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`.
- `EnvironmentAuthResolver` now accepts `GEMINI_API_KEY` for the Gemini API provider, after `GOOGLE_API_KEY` and `GOOGLE_CLOUD_API_KEY`.
- Tool-call validation now checks object properties in sorted order, so when several properties are invalid or malformed, the same error is reported on every run.
- Tool-argument coercion from a JSON number to a string now keeps the exact decimal digits instead of rounding through `float64`, so `9007199254740993` no longer becomes `9007199254740992`.
- OpenRouter requests for non-Anthropic models no longer attach message-level `cache_control` (including the unsupported `"persistent"` type); OpenRouter caches those models automatically.
- Chat Completions compat detection now matches `x.ai` and `z.ai` base URLs by domain, so look-alike hosts such as `fox.ai` or `fizz.ai` no longer pick up xAI or Z.ai settings.
- Chat Completions history no longer replays assistant turns that hold only reasoning, which DeepSeek and other compatible servers rejected for missing `content`.
- Chat Completions tool results now join text blocks with newlines and send `(no tool output)` instead of an empty string when a result has no content.
- Chat Completions streaming now resolves tool-call deltas by index and then by id, so index-less named calls no longer merge into one and calls whose index and id arrive on different deltas no longer split in two.
- Native Vertex Gemini text requests that use an API key without a project now route through Vertex express mode instead of failing with a missing-project error.
- Replay thinking from other models to Google and Vertex Gemini as plain text
  instead of wrapping it in `<thinking>` tags, which Gemini imitates in its
  visible output.
- Treat the Gemini `TOO_MANY_TOOL_CALLS` finish reason as a typed error, like
  `MALFORMED_FUNCTION_CALL` and `UNEXPECTED_TOOL_CALL`, instead of a successful
  `unknown` stop carrying partial tool calls.
- Classify Cerebras's bodyless HTTP 400 as a context overflow, which is how
  Cerebras reports an oversized prompt. Other bodyless 400 responses remain
  invalid requests, and HTTP 413 keeps its split-recoverable overflow class.
- Honor the `x-should-retry` response header in HTTP retries and accept
  fractional `Retry-After` and `Retry-After-Ms` values, which previously fell
  back to the base delay. Document that 408 and 409 are retried and that a zero
  `WithMaxRetryDelay` retries without backoff.
- Deliver the synthesized cancellation terminal event to consumers that range
  over `Events` even when an unread event still fills the buffer, so the channel
  no longer closes without a `done` or `error` event.
- Report an elapsed `WithTimeout` on text streams as a transient, retryable
  `StopReasonError` that matches `context.DeadlineExceeded`, instead of a user
  abort. Caller cancellation and caller deadlines still end as aborted.
- Retire cached Codex WebSocket connections after 55 minutes instead of reusing
  them until the backend's 60-minute limit closes them mid-request.
- Honor `CacheRetentionNone` for Codex session affinity: requests no longer send
  session headers or a prompt cache key, or reuse a cached WebSocket
  continuation, when caching is turned off.
- Send Codex `reasoning.effort` for an explicit `ThinkingLevelOff`, using the
  model's off value or `none`, instead of omitting reasoning and letting Codex
  apply its default effort.
- Report Claude Code 2.1.280 in the Anthropic OAuth identity `User-Agent`
  instead of the outdated 2.1.75.
- Estimate text at 3.5 characters per token instead of 4, so context-based output
  limits from `MaxTokensForContext` and related helpers leave room for denser
  tokenizers and avoid context-limit failures.
- Default generated Azure OpenAI Responses rows to `api-version=v1`. Requests use
  the `/openai/v1/responses` path, whose published API accepts only `v1` or
  `preview`; the previous `2025-04-01-preview` default belongs to the legacy
  route. `azure.WithAPIVersion` still overrides it.
- Redact credentials from provider error bodies that `sigma-surface-probe`
  reports for model discovery and Fireworks capability lookups. These raw bodies
  previously reached stdout, stderr, and handoff output unredacted.
- Return `ErrInvalidOptions` before dispatch when an `EmbedBatch` input exceeds
  the batch byte limit and `SplitOversized` is not set, instead of silently
  splitting it and returning an averaged synthetic vector.
- Apply `EmbeddingRequest.Dimensions` to Bedrock Nova, Titan image, and
  variable-size Cohere embeddings, and send Nova queries with the
  `GENERIC_RETRIEVAL` purpose. Nova previously always returned 3072-dimension
  index embeddings, which dimension-checked retrieval indexes rejected.
- Stop the retrieval splitter emitting one-rune-shifted fragments and
  whitespace-only chunks when a separator falls near the start of a window,
  which made `AddDocuments` fail on ordinary Markdown such as a leading heading.
- Set `Cost` on Radius final messages from catalog pricing, and replay Radius
  text signatures (`textSignature`) and tool-call thought signatures
  (`thoughtSignature`), which were dropped. Gemini-backed Radius tool loops need
  the thought signatures on replay.
- Price Responses `service_tier: "fast"` like priority processing. GPT-6 Fast
  mode responses were costed at the standard rate, under-reporting cost by half.
- Advertise image input on 14 Mistral rows (current Large, Medium, Small,
  Ministral, Magistral Medium, and Devstral Small models) and the two Bedrock
  Ministral 3 rows, matching the reference catalog. Images sent to these models
  were previously rejected locally.
- Correct catalog pricing from the reference catalog. Direct MiniMax-M3 (global
  and CN) uses its 0.3/1.2 base rate with the 512K long-context tier and a 1M
  context window and 512K output limit instead of always charging the
  long-context rate. 27 Mistral rows gain their cached-input rate instead of
  costing cached tokens at zero. 28 geographic and in-region Bedrock Claude
  profiles carry AWS's 10% regional premium.
- Import models.dev long-context price tiers in the catalog refresh, filling
  rates a tier omits from the base price. Refreshed rows previously kept stale
  tiers beside updated base rates, and new rows had none. Rows whose source
  lists no tiers keep their curated tiers.
- Add the missing long-context price tiers to 20 text rows: direct Gemini 2.5
  Pro and 3.1 Pro, xAI Grok 4.3 and 4.5, OpenCode and OpenCode Go Grok, GPT,
  Gemini, MiniMax M3, and Qwen 3.7 Plus rows, OpenRouter GPT-5.6, Vercel AI
  Gateway GPT-5.4 and 5.5, and GitHub Copilot GPT-5.4 and 5.5. Long prompts on
  these routes were costed at the base rate, about half the real price.
- Fail a request with an error wrapping `ErrCredentialUnavailable` when a
  refreshed OAuth token still expires within an explicit
  `WithOAuthMinimumValidity`, for stored credentials and the built-in token
  providers. Such requests previously dispatched the shorter-lived token. The
  rotated token is still persisted.
- Ignore OAuth browser-login callback requests that do not carry the login's
  state for Anthropic, Codex, and Radius. Stray, stale, cross-site, non-GET, and
  code-less requests receive an error page while the login keeps waiting; only a
  state-matching `error` ends it. Codex now also reports such provider errors as
  authorization failures.
- Fall back when OAuth browser-login callback ports are unavailable. Anthropic
  login tries a free loopback port after 53692, then pasted input alone, and
  Codex login completes with `OnManualCode` input when port 1455 is taken,
  instead of both failing with `address already in use`.
- Accept common generated tool schemas in `ValidateToolCall`: ECMAScript
  `\uXXXX` pattern escapes are translated, lookaround and backreference patterns
  are treated as annotations, array-form tuple `items` and `additionalItems` are
  validated by position, and `patternProperties` keys are validated and no
  longer rejected by `additionalProperties: false`. Invalid regexes and
  malformed schemas are still rejected.
- Repair invalid escapes and raw control characters in final streamed tool-call
  arguments for every adapter, not only Anthropic, so arguments such as
  `{"pattern":"\d+"}` decode to objects instead of raw strings. Truncated
  arguments are not completed.
- Send Mistral tool-result images as `image_url` chunks in a user entry after the
  consecutive function results, instead of inlining base64 data as result text.
  Failed tool results are prefixed with `[tool error]`, and empty results send
  `(no tool output)`.
- Return a typed provider error for unrecognised Anthropic stop reasons instead
  of a successful `unknown` stop, matching the Bedrock, Responses, and Chat
  Completions adapters. `model_context_window_exceeded` is a context overflow.
- Fail Anthropic streams with a typed provider error when a server-side model
  fallback arrives after output, instead of merging the refusing and fallback
  models' text into one successful turn. A fallback before any output is still
  skipped.
- Replay same-model Chat Completions reasoning in the field it streamed in
  (`reasoning_content`, `reasoning`, or `reasoning_text`), so thinking tool loops
  on Moonshot Kimi and similar models keep the reasoning those providers require.
  Thinking blocks record the source field in `ProviderMetadata`.
- Apply OpenRouter `routing`/`provider` options only to requests sent to
  OpenRouter. A client-wide OpenRouter routing default no longer adds a
  `provider` field to Groq, OpenAI, and other Chat Completions requests.
- Send `reasoning_effort` for gpt-oss on Groq, Cerebras, Cloudflare Workers AI,
  and Together. Requested levels were silently dropped because these rows
  resolved to an unsupported format, or, for Together, carried the unknown
  format `openai`. Catalog validation now rejects unknown reasoning formats.
- Send reasoning effort to OpenAI models on Bedrock Converse: gpt-oss receives
  `reasoning_effort` clamped to low through high, other GPT models nested
  `reasoning.effort`, with `minimal` sent as low. Reasoning levels were
  previously dropped, and a thinking budget sent an Anthropic `thinking` block
  that GPT models do not accept.
- Send Bedrock Claude adaptive thinking with `thinking.block_binding`
  (`drop_block`) and the `thinking-binding-controls-2026-08-01` beta for Opus 4.7
  and later, Sonnet 5, Haiku 5, and Fable 5 outside GovCloud, so replaying signed
  thinking after a system prompt or tool change no longer fails with an invalid
  signature.
- Send `xhigh` adaptive effort only to Claude families that accept it (Opus 4.7
  and later, Sonnet 5, Haiku 5, and Fable 5) or where metadata maps `xhigh`, on
  both Anthropic and Bedrock. Sonnet 4.6 and similar rows previously sent an
  unsupported `xhigh` and now send `high`. Bedrock also applies adaptive thinking
  to Haiku 5 models.
- Request the lowest supported Gemini thinking level when thinking is turned off
  on a model whose metadata marks `off` unsupported. Gemini 3.7 and 3.8 Flash now
  receive `LOW` instead of an unsupported `MINIMAL`, and Gemini 2.5 Pro its
  minimal budget instead of a rejected zero budget.
- Fall back from Codex WebSocket to SSE only for connection failures before any
  output, or a connection-limit or missing-continuation error that survives its
  retry. Provider error frames, failed responses, and authentication or payload
  errors are now returned directly instead of being resent over SSE and making
  SSE sticky for the session.
- Keep the code and message of Responses stream `error` events that use OpenAI's
  top-level `code` and `message` fields, over SSE and Codex WebSocket, so they
  return typed provider errors with overflow and retry classification instead of
  a generic stream error.
- Classify a Mistral `stop_reason: "error"` as a transient, retryable server
  error. Unknown Mistral stop reasons no longer report the event type as their
  provider code.
- Classify stream failures from their message when no typed cause applies, so
  HTTP/2 stream resets (`INTERNAL_ERROR`) and GOAWAY closures while reading a
  response body are transient and retryable instead of non-retryable provider
  errors.
- Recognize more context-overflow messages: z.ai CN "Prompt exceeds max length",
  DashScope/Qwen "Range of input length should be", DS4 "configured context
  size", and generic "too many tokens". Rate-limit wording such as Bedrock
  throttling remains excluded.
- Classify temporary provider capacity errors as transient and retryable:
  `server_busy`, "servers are currently busy", "Selected model is at capacity",
  and Azure "currently experiencing high demand" peak-load rejections, including
  those reported under a generic invalid-request code.
- Request only image output from image-only OpenRouter models. Generated
  OpenRouter image metadata now records `outputModalities`, and requests send
  `modalities: ["image"]` unless the model also produces text, so FLUX,
  Recraft, Seedream, and similar models are no longer rejected. Models without
  that metadata and explicit `modalities` options are unchanged.
- Correct GPT-5.6 Luna, Terra, and Sol pricing on Azure (now matching direct
  OpenAI) and Bedrock (the 1.1x in-region rate), giving the Bedrock rows their
  1.05M context window and 272K long-context tier. Bedrock
  `au.anthropic.claude-opus-4-6-v1` now uses Opus 4.6 pricing instead of the
  older Opus rate. Luna estimates on these routes were previously 5x too high.
- Replay Responses reasoning items only when OpenAI can resolve them: with
  same-model encrypted content, or by provider item ID when the request sets the
  `store` provider option. Unsigned or fabricated reasoning items previously
  failed `store: false` follow-up turns; saved blocks are unchanged.
- Keep Responses output items separate when a server omits `output_index`, as
  llama.cpp does. Items take sequential slots in the order they are added, and
  later events follow their `item_id` or the current item, so parallel tool calls
  no longer swap identities and arguments. A tool call that reuses another call's
  output index now fails with a typed provider error.
- Send Anthropic deferred-tool `tool_reference` blocks as the content of the
  loading `tool_result`, with the original tool output as sibling blocks after
  every tool result. References were previously top-level user content and could
  receive the conversation cache marker.
- Ignore empty Chat Completions `content` deltas instead of starting an empty
  text block. Streams that open with `{"content":""}` no longer return tool-only
  turns that persistence rejects or place thinking after the answer.
- Classify context-overflow messages reported under generic invalid-request
  codes, such as Anthropic `prompt is too long` and Bedrock `Input is too long`,
  as context overflow. `IsContextOverflow` now agrees with `ClassifyError`,
  including overflow the provider adapter already detected; other
  invalid-request errors are unchanged.
- Complete and persist a started OAuth refresh when the caller cancels. Stored
  credential refresh and the Codex, Anthropic, GitHub Copilot, Kimi, xAI, and
  Radius token providers now run the refresh request and persistence callback
  detached from caller cancellation with a 15-second timeout, so a rotated
  refresh token is no longer discarded. Cancellation before or during the
  ownership wait still returns promptly without refreshing.
- Send OpenAI Codex requests to the ChatGPT Codex Responses endpoint. Base URLs
  ending in the backend root, `/codex`, or `/codex/responses` all resolve to
  `/codex/responses`, so generated Codex models no longer post to
  `/backend-api/responses`. Explicit `endpoint` provider options are unchanged.
- Preserve signed empty Google text parts as separate blocks after thinking or
  tool calls, retaining each signature for exact-provenance Gemini/Vertex replay.
- Preserve authentication and transient network classifications through stream
  error wrapping, restoring retry/fallback advice without automatic replay.
- Validate embedding dimensions against the final request payload and across
  batch/cache results. Malformed successes retain typed errors and attempt
  metadata, with no returned vectors, retries, or cache writes from that response.
- Retain provider/model identity in cancellation-generated text finals, including
  cancellation before the first event and independent collector cancellation.
- Correct the image comparison example to use a registered model ID.

- Make Bedrock reasoning replay model-aware: omit non-Claude signatures and
  convert unsigned Claude thinking to text while preserving signed and redacted
  blocks. Reconcile manual Claude thinking budgets with output caps, disabling
  thinking when no valid budget fits and retaining the interleaved tool-use
  exception.
- Keep Anthropic server-tool invocation counts out of token totals and preserve
  accumulated raw usage across sparse streaming updates, including unknown
  fields, explicit zero/null values, and independent usage snapshots.
- Correct the stored-auth client example to pass the registry through
  `WithRegistry`.

- Preserve supplied Responses cache-write usage in normalized and raw accounting,
  deduct cache reads and writes from ordinary input, and apply existing pricing
  and tier adjustments across streaming and deferred results, Azure, and Codex.
- Keep distinct adjacent reasoning blocks separate when IDs, formats, signatures,
  or supplied indexes conflict. Compatible fragments still merge, missing identity
  fields may be filled, and encrypted entries remain discrete and ordered.
- Accept OpenRouter image response bodies up to 64 MiB, with typed, safe overflow
  errors retaining HTTP status and request ID and no retry after body consumption.
- Apply schema container keywords to the actual value without inferring a type;
  preserve explicit types, nested opt-in coercion, full-schema validation, exact
  numbers, strict nullable semantics, and caller-owned data.
- Require exact nonempty provider/API/model provenance for modern and legacy
  reasoning replay. Stored histories remain readable and unchanged; incompatible
  reasoning is omitted while ordinary text, tool calls, and results are retained.
- Reconcile Azure, Codex, and Xiaomi provider documentation with registration
  helpers, generated metadata, auth paths, and Xiaomi regional token-plan routes.

- Responses replay generates distinct item IDs for parallel tool calls and
  reasoning blocks, and preserves call/result associations when tool IDs require
  normalization. Native IDs are reserved before synthetic IDs are allocated.
- Responses text, reasoning, function, and custom-tool signatures replay only
  with matching nonempty provider/API/model provenance; stored history remains
  unchanged across OpenAI, Azure, and Codex routes.
- OpenAI, Gemini, Vertex, and Bedrock embedding adapters accept successful
  response bodies up to 256 MiB. Larger bodies return explicit typed provider
  errors with attempt metadata, without retries, partial vectors, or cache writes.
- Native Vertex text, image, and embedding routes and OpenAI/Anthropic MaaS
  adapters apply rich auth routing, headers, and provider options before building
  each attempt, retaining caller precedence and credential-mode behavior.

- Sign Bedrock SigV4 requests with a double-encoded canonical path so model
  IDs containing `:` and inference-profile ARNs no longer fail with
  `SignatureDoesNotMatch`. Bearer-token requests are unchanged.
- Treat partial `ThinkingLevelMap` entries on reasoning models as overrides:
  unmapped levels through `high` remain supported and use the level text, while
  `xhigh` and `max` still require an entry. Generated GPT-5.x rows accept low
  through high again, and levels their providers reject are listed in
  `UnsupportedThinkingLevels`.
- Apply the Claude Code identity only to Anthropic subscription tokens, so
  GitHub Copilot and Kimi Coding OAuth credentials on Anthropic Messages routes
  no longer receive Claude Code system prompts, betas, or client headers.

- Redact recognized credentials in synchronous transport, authentication, request,
  and body-read errors while preserving error chains and HTTP attempt metadata.
- Preserve every Responses output-text and refusal part in one text block per
  output item across streaming, terminal, and deferred results.
- Reject malformed embedding vectors across built-in adapters as typed provider
  errors, with no partial vectors or batch-cache writes.
- Make OAuth ownership waits cancelable across Codex, Anthropic, GitHub Copilot,
  Kimi, xAI, and Radius without duplicating refresh work.
- Preserve valid optional null tool arguments and omit only non-nullable strict
  placeholders; derive nullability from combined schema constraints.

- Codex WebSocket handshake, proxy, and session diagnostics redact recognized
  credentials and bound retained error previews, including after SSE fallback.
- Shared content, option, metadata, and credential copies preserve nil lists as
  `null` and non-nil empty lists as `[]`, while retaining deep isolation.
- Tool validation compares numbers exactly inside objects and arrays for
  `const`, `enum`, and composed constraints, including `not`.
- OpenAI tool-schema conversion and Codex WebSocket requests and continuation
  caches preserve exact schema numbers without rounding large integers or
  incorrectly reusing changed schemas.
- OpenAI embedding responses require one explicitly indexed result per input.
  Malformed successful responses return typed provider errors with attempt
  metadata and no partial vectors; valid reordered results remain supported.
- Content cloning and provider replay preserve empty tool-argument objects,
  including nested objects and objects in arrays, without changing explicit nulls.
- Tool validation enforces supported constraints without a repeated type,
  including reference siblings and composed branches. Opt-in coercion retains
  the original root through local references and recursive structures. Previously
  accepted out-of-range arguments may now fail validation.
- Chat Completions keeps distinct tool-call identities through one request-local
  mapping shared by function calls, custom calls, and results. Transformed wire
  IDs may change; safe IDs and stored history remain unchanged.
- Tool repair matches results across developer instructions, emits missing
  results before held instructions, and applies role conversion and compatibility
  bridges afterward. Public handoff reports retain source and final output indices.
- Shared SSE parsing ignores frames without data while preserving explicit empty
  data events and errors for malformed JSON-bearing events.
- The comparison guide now reflects supported local references, string formats,
  and conditionals and links to the canonical tool-validation documentation.

- Internal evaluation comparisons now exclude independently failed or skipped
  tests while retaining threshold-only scores, and preserve submitted runs that
  fail before harness dispatch in totals and diagnostics. Threshold failures
  are reported during cleanup without counting as CLI operational failures.
  Numeric tool arguments retain exact JSON values for judges. The provider
  parity guide now reflects existing direct OpenAI background response support.
- Client-default provider-neutral tool choices now survive request-option
  merging, including disabled tools, while request and provider-specific
  overrides retain precedence.
- Incremental tool events now isolate nested arguments and metadata from
  provider state and final results. Exact JSON numbers and empty argument
  objects survive copying, including aborted finals.
- Bedrock one-hour cache writes now retain their duration breakdown for cost
  estimates. Missing completion reasons return transient stream errors with
  partial output and usage instead of reporting successful completion.
- Codex WebSocket proxy exclusions now match parent domains, wildcard lists,
  explicit ports, and IPv6 literals while rejecting malformed entries.
- Provider and comparison guides now describe the existing Bedrock credential
  chain, Google image adapters, and redacted debug hooks accurately.

- Internal evaluation comparisons now pair real Go subtests by explicit case ID
  and validate operational telemetry before judging. Missing per-turn usage stays
  unavailable instead of appearing as zero or a complete subtotal. Evaluation
  artifact schema v2 records immutable inputs and judged outputs, named judgments,
  effective prompts/tools, and allowlisted controls before provider adjustments;
  existing artifacts are unchanged and public Sigma APIs are unaffected.
- Auth cancellation and timeout regression tests now await resolver completion
  before reading counters, removing an intermittent race-detector failure.

- Google Vertex file-read surface probes now supply an explicit filename and
  request only the tool call, removing ambiguity about the required path and
  avoiding a request to answer before a tool result is available.

- Anthropic, Google, and Bedrock replay preserve exact tool-argument numbers,
  including large integers, decimals, and exponent spellings after persistence.
- Anthropic hosted search, fetch, and code-execution results now persist with
  ordered, provenance-checked replay metadata. Previously discarded results
  cannot be recovered from old histories.
- Failed and aborted assistant turns retain only nonblank visible text during
  non-Responses request preparation; associated calls, results, reasoning, and
  deferred-tool markers are removed. Responses continues omitting whole failed
  turns. Stored history and returned partial finals are unchanged.
- Google and Vertex text prompt blocking now completes as content filtering.
  Malformed or unexpected tool-call finish reasons now emit errors and return
  non-retryable provider failures while preserving partial output and usage.
- Anthropic omits blank text and empty messages after text cleaning, retains
  signed thinking and empty tool results, and rejects all-empty requests locally.

- Google and OpenAI Chat Completions now use opaque random synthetic tool-call
  IDs that remain distinct across turns and concurrent streams, including custom
  tools and shared Vertex text parsing. Existing invalid histories are not migrated.
- Google text, images, and embeddings, plus OpenRouter images, apply rich auth
  routing, headers, and payload defaults before constructing each request attempt.
  Retries refresh these defaults while preserving caller overrides.
- OpenAI and OpenRouter inline image errors redact structured messages, codes,
  and error-type metadata as well as the returned Go error.
- Direct Google and Vertex Gemini images preserve candidate terminal reasons and
  prompt feedback, retain partial output, and reject empty malformed responses.
- Oversized embedding batches average weighted coordinates in float64 to avoid
  overflow from finite float32 inputs, without normalizing the result.

- The surface probe now offers an explicit `-json-text` workaround that requests
  JSON through plain-text output and validates the completed probe answer locally.
  It preserves provider errors and reports a separate case without claiming
  provider-enforced JSON support.

- xAI JSON-object surface-probe failures now receive same-prompt instruction,
  schema, and plain-text diagnostic comparisons, plus three JSON-object value
  variants using a string, number, and alternate boolean. The original safety rejection
  and each failed request ID remain visible; successful controls do not claim
  an unsupported repair or token-budget correction.

- Closing a Bedrock text stream now cancels pending credential/request work and
  releases idle or blocked transports. AWS credential/config file overrides
  replace their corresponding default paths; requests no longer fall back to
  an overridden home-directory file. The provider guide now documents the
  existing default chain, caching, and resolver-only configuration.
- Tool validation compares numeric bounds, integers, enums, and constants
  without floating-point rounding. Decimal-string coercion preserves precision;
  numerically invalid arguments previously accepted through rounding now fail.
- Content, model, option, and credential copies now isolate typed JSON-compatible
  containers while retaining concrete types and caller-owned opaque Go objects.
- Tool-stream accumulation avoids rebuilding argument prefixes when accumulated
  text is already available. Weighted embedding combination uses wider arithmetic
  and exact weight totals to avoid overflow from finite inputs.

- Deferred Responses use per-attempt auth-derived routes and payload defaults,
  retain successful-attempt conversion metadata, and honor timeouts through body decoding.
- Streaming parsers isolate alternative index zero; Radius premature EOF retains
  partial content and receives transient retry advice.
- Embedding caches validate before lookup, apply options once, honor cancellation,
  and isolate effective configurations. Retrieval insertions commit atomically
  after normalization and dimensionality validation.
- Signed empty assistant text survives persistence while unsigned empty text
  remains invalid. The embedding guide now covers all existing adapter families.

- OpenCode Zen/Go now map caller session IDs to `x-opencode-session` across
  routed APIs independently of caching, preserving explicit header overrides
  and suppression. Surface probes supply stable per-case IDs across turns,
  retries, and repairs, and classify `MissingSessionID` as a request-shape error.
- Surface probes now preserve recognized safety rejections as inconclusive
  failures and record later successful variants as diagnostic controls, without
  inferring token-budget repairs or emitting recommendations for those cases.
- Credential redaction now handles LF/CRLF whitespace around JSON field colons
  in truncated diagnostics, retaining escape handling and UTF-8-safe previews.
- Explicit `base_url` and `baseURL` request options now consistently override
  auth-derived routing defaults under either spelling.
- OpenAI image streams now require a generation or edit completion event;
  incomplete image and Chat Completions streams report transient/retryable
  advice while preserving available output and usage. Retry execution is unchanged.
- Canceled in-memory credential modifications and deletions now leave provider
  lock waits promptly without interrupting an active refresh or its stored result.
- Provider constructor and model-metadata headers now use deterministic,
  case-insensitive merging across affected adapters, preserving later overrides,
  caller maps, existing precedence, and final suppression.

- Codex WebSocket reuse now requires matching provider, endpoint, and final
  handshake headers, isolating continuation state when routing or credentials
  change and safely handling concurrent connections.
- Codex WebSocket, OpenAI image, and embedding requests now apply resolved auth
  configuration before constructing requests. Header overrides merge without
  regard to case, with deterministic duplicate handling and explicit caller
  configuration retaining precedence.
- Text and image cancellation now closes streams promptly when terminal delivery
  is blocked while preserving accepted results. Closing OpenAI image streams or
  the image-generation fallback cancels their underlying work and stalled reads.
- Anthropic Messages requires start and stop markers plus a nonempty stop reason
  before accepting completion, preserving partials and transient classification
  for incomplete streams without adding retries.
- Diagnostic redaction now covers truncated JSON credential strings, including
  escaped and multiline values, while retaining bounded UTF-8-safe previews.

- Automatic long-cache requests for Responses models marked
  `SupportsExplicitPromptCacheMode` now use `prompt_cache_options.ttl: "30m"`
  instead of legacy `prompt_cache_retention: "24h"`. Explicit request sampling
  or body cache fields suppress automatic long-cache directives, including
  explicit nulls, while legacy models and existing no-cache behavior retain
  their current contracts.
- GitHub Copilot Claude Fable 5 now uses its Anthropic-compatible Messages
  route so selected reasoning levels are transmitted through adaptive thinking
  controls while preserving existing authentication, headers, capabilities,
  pricing, and limits.
- Generated OpenRouter text metadata now distinguishes optional and mandatory
  reasoning and exposes only the supported effort levels for the curated Claude
  Sonnet 5, DeepSeek V4 Pro, Gemini 3.5 Flash, GPT-5.2 Codex, and GPT-5.6
  routes. Optional routes explicitly disable omitted reasoning with
  `reasoning.effort: "none"`; mandatory routes preserve provider defaults and
  reject explicit off or unsupported efforts locally.
- OpenAI, Azure, and Codex Responses history replay now omits failed or
  aborted assistant turns and their associated tool results, preventing
  incomplete reasoning or tool-call items from reaching later requests while
  preserving caller-owned partial finals and valid history.
- Explicit GitHub Copilot model-policy enablement now retries HTTP 429
  responses up to twice within a five-second budget, honoring provider retry
  delays and context cancellation while preserving caller-invoked policy
  changes and independent per-model results.
- Z.ai-format OpenAI-compatible Chat Completions requests now preserve
  same-provider/API/model assistant reasoning as `reasoning_content` and send
  `clear_thinking: false` whenever reasoning is enabled. Explicit replay
  compatibility overrides remain authoritative, while disabled reasoning and
  other formats retain their existing payloads.
- OpenAI-compatible Chat Completions requests now preserve explicitly supplied
  typed `tool_choice` values even when no tool definitions are emitted,
  including requests whose tools are fully deferred. Omitted choices remain
  absent, declared-tool behavior is unchanged, provider-specific typed choices
  override provider-neutral choices, and low-level payload overrides keep final
  precedence.
- OpenAI-compatible Chat Completions streams now preserve validated encrypted,
  signed-text, and summary `reasoning_details` in provider order, coalescing
  consecutive compatible streamed text and summary fragments into complete logical
  entries before assistant-content persistence and exact same-provider/API/
  model replay. Later fragments fill missing identity and format metadata
  without replacing prior values; invalid persisted entries are omitted
  without losing valid siblings, legacy tool-call metadata remains replayable
  only with exact nonempty source provenance,
  and requests without stored details are unchanged.
- OpenAI, Azure, and Codex Responses streams now preserve non-empty assistant
  message phases in opaque content metadata. Recognized `commentary` and
  `final_answer` phases retain their original item boundaries on exact
  provider/API/model replay, while unknown or incompatible phases remain
  diagnostic-only and normalized stop reasons are unchanged.
- OpenAI-compatible Chat Completions streams now preserve the first
  provider-issued ID and name for indexed function and grammar tool calls when
  later continuation deltas conflict, while still accepting a late first
  provider ID after a synthetic stream start.
- Google Generative AI and Vertex streams no longer convert explicit
  max-token, provider-error, or unknown finish reasons into successful tool-call
  stops merely because the response also contains a function call. Tool calls,
  usage, cost, and raw finish-reason diagnostics remain available.
- Amazon Bedrock Converse Stream now preserves scalar base64
  `redactedContent` reasoning across split stream deltas and subsequent replay,
  while omitting invalid persisted blobs instead of sending malformed history.
- Xiaomi's direct and regional Token Plan catalogs no longer advertise the
  retired `mimo-v2-flash`, `mimo-v2-omni`, or `mimo-v2-pro` model IDs, while
  retaining the supported V2.5 lineup.
- Baseten GLM 5.2 metadata now advertises text and image inputs, allowing
  image-bearing tool results to remain available through the shared
  OpenAI-compatible Chat Completions request path.
- OpenAI-compatible Chat Completions usage now recognizes top-level
  `cached_tokens` as a cache-read fallback, keeping compatible Kimi and
  Moonshot cache hits out of ordinary input-token and cost accounting while
  preserving existing nested and legacy-field precedence.
- OpenAI Responses-compatible and Azure OpenAI Responses requests now clamp
  typed `max_output_tokens` values below 16 to the accepted request minimum,
  while low-level request overrides retain precedence and Codex continues
  omitting the unsupported field.
- Anthropic Messages refusal stops now retain non-empty structured
  `stop_details` in opaque assistant provider metadata while preserving
  content-filter normalization and the raw provider stop reason.
- Google Generative AI and Vertex replay now retain blank text and thinking
  parts only when they carry a valid same-provider/API/model thought signature,
  omitting whitespace-only or unusably signed blanks without changing nonblank
  content or caller-owned history.
- Runtime text, image, and embedding model sources now publish overlapping
  refresh results in latest-started order, preventing slower superseded
  refreshes or text catalog restores from overwriting newer registry state.
- OpenRouter Anthropic-routed Chat Completions now place the final conversation
  prompt-cache marker on the latest non-empty tool result instead of the
  preceding assistant or user message, while retaining the bounded system and
  tool-definition markers.
- Direct DeepSeek V4 Flash and its OpenCode Zen and Go routes now
  expose their supported low reasoning effort while preserving the existing
  high and `xhigh`-to-`max` mappings; other routed DeepSeek models retain their
  independently reviewed level support.
- OpenAI, Azure, and Codex Responses now normalize incomplete terminals as
  max-token or content-filter stops only for recognized reasons. Missing and
  unknown reasons return typed provider errors while preserving partial output,
  usage, status, and raw incomplete diagnostics.
- Provider failures reporting an exhausted upstream request buffer now classify
  as transient and retryable, allowing caller-owned policies to retry the same
  model without automatic post-body request replay.
- Provider-wrapped DNS lookup failures, connection and socket/WebSocket
  closures, reset-before-headers and HTTP/2 no-response failures, explicit
  provider retry guidance, `ResourceExhausted` capacity failures, and known
  premature-stream diagnostics now classify as transient and retryable when
  structured status or type evidence is unavailable. Existing auth, billing,
  quota, rate-limit, context-overflow, and cancellation precedence is
  unchanged, and Sigma does not automatically replay post-body failures.
- Opt-in pre-body HTTP retries now treat `408 Request Timeout` and `409 Conflict`
  as transient alongside `429` and `5xx` responses. Exhausted or disabled
  retries retain same-request retry advice, structured provider code and message
  precedence is unchanged, and Sigma does not automatically replay post-body
  failures.
- Codex Responses SSE and WebSocket streams now accept `response.done` as a
  successful terminal signal and retain explicit `end_turn` values in opaque
  assistant provider metadata without changing normalized stop reasons.
- OpenAI Responses and Codex Responses tool-call namespaces now survive
  streaming and compatible replay through provider metadata without leaking
  them into incompatible provider, API, or model histories.
- Google Generative AI and native Vertex Gemini 3 requests now preserve
  normalized tool-call IDs on replayed function calls and matching tool
  results, while older Vertex Gemini requests continue omitting unsupported
  IDs.
- Amazon Bedrock Converse Stream replay now removes empty object-member names
  from outbound tool inputs, avoiding provider rejection while preserving
  caller-owned and provider-emitted tool arguments.
- Amazon Bedrock Converse Stream service exceptions now retain the requested
  model and AWS request ID in typed provider errors and assistant diagnostics
  without changing retry classification.
- Qwen Token Plan now exposes the generally available Qwen3.8 Max model instead
  of its retired preview ID while preserving native `reasoning_effort` controls
  across the international and China regional routes; Qwen3.7 Max remains
  toggle-only.
- Fireworks GLM 5.2 and GLM 5.2 Fast requests now use session affinity for
  automatic prompt caching without sending unsupported long-cache retention.
- Anthropic Messages streams now emit non-empty text and thinking carried by
  content-block start events as ordered initial deltas, preserving complete
  incremental output alongside signatures and citations.

## [0.7.0] - 2026-08-02

See [release notes](docs/release-notes-v0.7.0.md).

### Added

- A repository-internal Go evaluation framework now provides generic harnesses
  and judges, a sequential Sigma text harness, paired baseline/candidate
  summaries, private JSONL artifacts, and an opt-in smoke runner under
  `cmd/sigma-evals-runner` for direct OpenAI Responses, OpenCode Go, Fireworks,
  and native Vertex Gemini models. The sequential suite covers factual recall,
  arithmetic, exact formatting, JSON extraction, and multi-turn recall without
  adding a public API or live calls to deterministic CI, and prints compact
  per-run score, usage, latency, cost, and output results through a direct
  `go run` task. The runner can filter cases and compare a baseline with one or
  more candidate models across repeated paired runs, reporting pass-rate lift
  and candidate-minus-baseline token, latency, and cost deltas.
- Text streams and completions now accept `WithRequestHTTPClient` for an
  opt-in HTTP/SSE client override on an individual call.
- Anthropic Messages now resolves `ANTHROPIC_AUTH_TOKEN` bearer credentials,
  then `ANTHROPIC_OAUTH_TOKEN`, then `ANTHROPIC_API_KEY` through the existing
  environment credential resolver.
- Generated Claude Opus 5 metadata now covers direct Anthropic, the global
  Amazon Bedrock inference-profile route, and GitHub Copilot's Anthropic
  Messages route with reviewed adaptive-thinking, limit, and pricing metadata.
- Mistral Conversations now supports typed named-function tool selection.
- Mistral Conversations now supports server-executed web search, premium web
  search, and document-library tools, preserving returned source references
  and citations.
- Mistral Conversations now preserves existing boolean per-tool strict JSON
  Schema settings when serializing function tools.
- xAI now exposes first-class OpenAI Responses provider registration helpers.
- xAI now supports caller-configured device-code OAuth login, token refresh,
  in-memory credential resolution, and opt-in provider-auth registration while
  applications retain OAuth client registration and token persistence ownership.
- Generated Kimi Coding metadata now includes K3 and Kimi For Coding HighSpeed
  with reviewed context, output, image-input, tool, reasoning, and estimated
  cost metadata.
- Kimi Coding now supports opt-in subscription device-code OAuth login, token
  refresh, in-memory credential resolution, and provider-auth registration
  while applications retain token persistence ownership.
- OpenRouter now supports opt-in browser PKCE login that returns a permanent
  API key and can store it through a caller-supplied CredentialStore for the
  existing text and image routes.
- OpenRouter browser PKCE login now supports a caller-managed pasted redirect
  URL or authorization-code fallback for browsers running on another machine.
- Generated OpenRouter image metadata now includes Krea 2 Large, Medium, and
  Medium Turbo, MAI-Image 2.5 Pro, and Auto Router Beta through the existing
  image adapter.
- Generated OpenCode Go metadata now routes Grok 4.5 through OpenAI Responses
  and Kimi K3 through Chat Completions, with reviewed text/image, tool,
  reasoning, limit, and pricing metadata.
- Radius gateway now has a first-class API-key-authenticated text provider that
  refreshes gateway-owned model metadata at runtime and supports native
  streaming, replay, usage, and response IDs without adding a static catalog.
- Radius gateway now supports opt-in caller-configured browser and device-code
  OAuth login, token refresh, stored-provider auth, and OAuth-authenticated
  runtime catalog refresh while applications retain client registration and
  token persistence ownership.
- Radius gateway now supports opt-in caller-owned runtime catalog snapshots and
  explicit offline model restoration while normal catalog refreshes remain
  network-backed.
- Qwen Token Plan now has first-class OpenAI-compatible Chat Completions
  provider registration helpers for international and China regions, with
  focused Qwen3.7 Max and Qwen3.8 Max Preview metadata.
- OpenAI Responses and Chat Completions now support grammar-constrained custom
  tools with typed Lark or regex definitions. Reviewed capability metadata and
  explicit caller opt-in or opt-out control native custom-tool serialization;
  replay, tool results, and streamed custom input retain Sigma's existing
  tool-call surface.
- `cmd/sigma-surface-probe` now has an opt-in native Vertex Gemini text route
  with catalog-backed model selection, explicit project/location routing,
  externally supplied OAuth access tokens or API keys, and capability-gated
  image, function-tool, and thinking diagnostics.
- Gemini 2.5 reasoning levels now serialize as model-family token budgets for
  direct Google and native Vertex requests. Generated metadata marks disabled
  thinking unsupported on Gemini 2.5 Pro and keeps the Vertex probe from
  sending unsupported disabled-thinking cases.

### Changed

- Package-level model lookup, routing, generation, image, and embedding helpers
  now share the live default registry without cloning the full catalog per call;
  public `DefaultRegistry` and `NewClient` isolation remain unchanged. Registry
  reads also avoid write-locking lazy initialization.
- `Client.EmbedBatch` now applies `MaxParallelBatches` to configured limit
  groups and retry-generated splits through bounded workers, canceling sibling
  work on fatal errors while preserving input-ordered vectors.
- Reviewed direct OpenAI GPT-5.6 Responses models now translate explicit
  `CacheRetentionNone` requests into explicit prompt-cache mode, preventing
  implicit cache writes while leaving default and unsupported-model payloads
  unchanged.
- OpenAI Responses routes now retain non-empty raw terminal response status in
  assistant provider metadata without changing normalized stop reasons or
  provider error behavior.
- OpenAI-compatible Chat Completions routes now retain non-empty raw terminal
  `finish_reason` values in assistant provider metadata without changing
  normalized stop reasons or provider error behavior.
- Anthropic Messages, Google Gemini and Vertex AI, and Amazon Bedrock Converse
  streams now retain non-empty raw terminal reasons under their wire-native
  assistant provider metadata keys without changing normalized stop reasons or
  provider error behavior.
- The native Vertex Gemini text catalog now includes Gemini 3.6 Flash and
  Gemini 3.5 Flash-Lite, removes retired or superseded Gemini 1.5, 2.0, dated
  2.5 Flash-Lite preview, and 3 Pro Preview rows, and enables medium thinking
  for both Gemini 3.1 Pro Preview endpoints.
- Native Vertex Flash and Flash-Lite latest aliases no longer advertise named
  thinking levels rejected by those endpoints. Surface-probe repairs now keep
  the original failure classification when minimal text succeeds and report
  that availability evidence separately.
- `cmd/sigma-surface-probe` now gives each primary case and repair attempt an
  independent timeout within the overall run deadline, classifies deadline and
  rate-limit failures as upstream availability, and separates logprob support
  from output-budget repair evidence. Fireworks Kimi K3 discovery reuses its
  generated registry metadata.
- Codex request-affinity headers now clamp session IDs to 64 characters,
  OpenRouter cache affinity uses its `x-session-id` header, and unrecognised
  Bedrock terminal stop reasons now return typed provider errors.
- Generated xAI Grok 4.5 metadata now routes through OpenAI Responses with
  low, medium, and high reasoning levels. Long-lived prompt-cache retention is
  omitted for this route while cache keys and session affinity remain available.
- Kimi Coding K3 now supports low, high, and max adaptive-thinking efforts;
  the stale `k2p7` catalog row is no longer included. Current estimated rates
  and empty-signature replay compatibility remain available where supported.
- Generated Fireworks metadata now includes verified standard-serverless input,
  cached-input, and output rates for its curated Chat Completions and Messages
  routes. Deterministic coverage also locks the Messages route's cache-affinity
  header and unsupported tool-field behavior.
- Generated Fireworks metadata now includes NVIDIA Nemotron 3 Ultra NVFP4 on
  the existing Chat Completions and Anthropic-compatible Messages routes with
  its serverless limits, tool and reasoning support, and standard pricing.
- Fireworks Kimi K3 now uses its native Chat Completions reasoning effort,
  required reasoning replay, cache-affinity headers, long-cache suppression,
  and metadata-gated deferred client-tool loading.
- Premature OpenAI Responses and Anthropic Messages stream endings now classify
  as transient, retryable failures while preserving partial final messages;
  applications continue to own post-body request retries.

### Fixed

- Google Generative AI, Mistral Conversations, and Amazon Bedrock Converse
  Stream now reject clean transport endings that omit their required terminal
  marker, preserving partial finals and classifying the failure as transient
  and retryable.
- Codex WebSocket session cleanup now removes connections, continuation state,
  SSE fallback markers, debug stats, and expiry timers. Orphaned diagnostic and
  fallback state expires after the existing five-minute idle window.
- Mistral Conversations now fails safely when an explicit error or unrecognized
  terminal stop reason is returned, while retaining the raw terminal value in
  assistant provider metadata and sanitized diagnostics.
- Sessionless Codex WebSocket handshakes now use monotonic UUIDv7 request IDs,
  and built-in GPT-5.6 Codex metadata reports its 272K context limit so
  impossible long-context budgets and price tiers are not selected.
- Cached Codex WebSocket connections and continuation state are now isolated
  by authenticated account when callers reuse a session ID.
- Cached Codex WebSocket continuations rejected before output now retry once
  with the full request context. Repeated rejections retain the existing SSE
  fallback behavior.

## [0.6.0] - 2026-07-15

See [release notes](docs/release-notes-v0.6.0.md).

### Added

- OpenAI Responses-style streams now preserve final reasoning content and
  multi-part summary boundaries, emit block-end events as output items complete,
  and use a non-empty placeholder when replaying empty tool results.
- Deterministic regression coverage now protects Responses partial tool
  arguments, Google tool-call signature replay, and Bedrock replay content
  sanitization and rejection boundaries.
- Metadata-marked Anthropic Messages and OpenAI/Codex Responses models can now
  defer client-defined function schemas until an annotated tool result, using
  native tool references or client tool-search records while unmarked routes
  keep eager tool payloads.
- Deterministic routing decisions now ship as pure helpers: `ClassifyRequest`
  scores requests into route tiers with weighted rule-based signals,
  `RoutePolicy.Select` picks the first usable tier candidate with escalation
  and exclusions, and `RoutePolicy.Fallback` turns classified upstream errors
  into retry, fallback, or abort advice, including larger-context candidate
  selection on context overflow. Sigma only decides; callers execute requests
  and own health tracking.
- Provider-neutral document/PDF request content blocks now support base64,
  URL, and provider file-ID sources, with initial OpenAI Responses, OpenAI Chat
  Completions, and Anthropic Messages payload support.
- Azure OpenAI Responses now has a first-class provider wrapper with
  provider-scoped registration and request option helpers for endpoint,
  deployment, API version, credential source, and caller-supplied Microsoft
  Entra token credentials while preserving the lower-level OpenAI adapter APIs.
- Ant Ling now has a first-class OpenAI-compatible Chat Completions provider
  wrapper, including base URL defaults, bearer auth, generated Ling/Ring
  metadata reuse, Ant Ling reasoning-object compatibility, and deterministic
  registration/request coverage.
- Z.ai and Z.ai Coding CN now have first-class OpenAI-compatible Chat
  Completions provider wrappers, including base URL defaults, bearer auth, API-key
  discovery, and deterministic registration/request coverage.
- Generated Z.ai and Z.ai Coding CN metadata now includes `glm-5.2` with
  provider-specific reasoning-effort mapping, `tool_stream` support, and
  GLM-family model metadata.
- Generated Amazon Bedrock metadata now includes current Claude regional
  inference profiles across AU, EU, Global, Japan, and US routes, plus
  GPT-OSS, DeepSeek R1, and Llama 4 direct models with reviewed capabilities,
  limits, prices, cache rates, and credential defaults.
- Generated Amazon Bedrock metadata now includes direct GPT-5.6 Luna, Sol, and
  Terra Converse Stream rows with text/image and tool capabilities, reviewed
  limits, and input, output, cache-read, and cache-write pricing.
- Generated Cloudflare Workers AI metadata now includes Kimi K2.7 Code and
  GLM 5.2 with reviewed reasoning, tool, image, pricing, and session-affinity
  compatibility.
- Xiaomi now has a first-class OpenAI-compatible provider wrapper for the
  API-billing route and regional token-plan routes, including generated
  metadata, regional API-key discovery, and deterministic registration/request
  coverage for `mimo-v2.5-pro-ultraspeed` and the token-plan MiMo rows.
- Kimi and Kimi Coding now have first-class Anthropic-compatible provider
  wrappers and generated metadata for `kimi-for-coding`, `k2p7`, and
  `kimi-k2-thinking`, including `KIMI_API_KEY` discovery, Kimi CLI request
  headers, adaptive thinking metadata, and session-affinity support.
- GitHub Copilot now has stdlib-only device-code OAuth login, Copilot token
  refresh helpers, an in-memory OAuth token provider that also implements
  Sigma's auth resolver interface, and explicit opt-in helpers for enabling
  Copilot model policies while keeping credential persistence caller-owned.
- Generated GitHub Copilot metadata now includes `claude-fable-5` on the Chat
  Completions route with text/image, tool, reasoning, pricing, and context
  metadata plus conservative request compatibility flags.
- Generated GitHub Copilot metadata now includes `kimi-k2.7-code` on Chat
  Completions and `mai-code-1-flash-picker` on Responses, with reviewed input,
  tool, reasoning, context, pricing, and compatibility metadata.
- Generated OpenCode Go metadata now includes `glm-5.2` and `qwen3.7-plus`,
  with their Chat Completions and Messages routes, capability and pricing
  metadata, and GLM `max_tokens`/reasoning-level compatibility.
- Generated OpenCode Zen metadata now includes GPT-5.6 Luna, Sol, and Terra
  on Responses plus DeepSeek V4 Pro, GLM-5.2, Grok 4.5, Hy3 Free, Kimi K2.7
  Code, MiniMax-M3, Nemotron 3 Ultra Free, and North Mini Code Free on Chat
  Completions, with reviewed routing, capabilities, limits, pricing, and
  compatibility metadata. Cached Zen Responses requests preserve the client
  request ID while omitting `session_id` unless callers explicitly provide
  session headers.
- OpenAI Codex OAuth login results can now be written into caller-supplied
  `sigma.CredentialStore` implementations with
  `openai.StoreCodexOAuthCredentials`, giving store-backed Codex Responses auth
  the same serialized refresh path as other stored OAuth credentials while
  keeping concrete disk or keychain storage caller-owned.
- OpenAI Codex Responses WebSocket transport now honors standard HTTP(S) proxy
  environment variables with `NO_PROXY` exclusions by tunneling through
  HTTP/HTTPS `CONNECT` proxies while preserving the existing SSE fallback.
- OpenAI Codex Responses WebSocket transport now has a Codex-specific connect
  timeout plus session-cache debug stats for created/reused connections,
  full/delta context requests, previous response IDs, WebSocket failures, and
  SSE fallback activation.
- Text request transport options now fail locally before provider dispatch when
  callers pass an unknown transport or request HTTP/WebSocket transport for a
  built-in streaming API that does not support it.
- `sigma.CleanupSessionResources` and `sigma.RegisterSessionResourceCleanup`
  now provide a provider-neutral way to release cached session resources, with
  OpenAI Codex Responses WebSocket sessions registered automatically while the
  provider-specific cleanup helpers remain available.
- Anthropic Messages usage now preserves long prompt-cache write tokens
  separately and prices those writes at the provider's long-cache input
  multiplier while keeping total cache-write tokens unchanged.
- Text-generation usage now carries provider/model identity, provider raw usage
  payloads, normalized tool-use input tokens, and provider-reported cost when
  available, while keeping Sigma's model-metadata cost estimate separate.
- `CostForUsage` now applies validated request-wide model pricing tiers when
  combined input and prompt-cache usage crosses a model-specific threshold.
  Generated high-context GPT metadata now carries the reviewed tiered rates.
- Runtime hardening now covers SSE parsing tolerance for colonless fields and
  CR-only line endings, realistic deterministic fake-provider stream lifecycles
  with partial-message snapshots, best-effort decoded partial tool-call
  argument metadata, 64-bit-safe persisted tool arguments, stricter null
  coercion, image request validation, explicit handoff output coordinates,
  OpenAI-compatible cache-hit usage fallbacks, local/custom streaming-usage
  defaults, `finish_reason: "end"` mapping, request-scoped provider auth
  precedence, and non-negative cache-cost catalog validation.
- Persisted assistant messages can now carry optional usage metadata, and
  `EstimateRequestTokens` plus related helpers provide deterministic
  approximate request token estimates anchored on the latest successful
  provider-reported usage when available.
- `MaxTokensForContext` and `WithMaxTokensForContext` now provide opt-in
  context-aware max-output-token budgeting from model metadata and
  deterministic request estimates without changing provider dispatch defaults.
- `WithAutomaticMaxTokensForContext` now lets callers opt in to dispatch-time
  max-output-token clamping from client defaults or per-request options, with
  request options able to disable a client default and existing validation
  still catching invalid explicit token caps.
- `ReasoningBudgetForContext` and `WithReasoningBudgetForContext` now provide
  opt-in planning for visible output caps and hidden thinking budgets using
  model/context metadata and deterministic request estimates without changing
  provider dispatch defaults.
- Mistral Conversations now maps cache-enabled `sigma.WithSessionID` requests
  to both `prompt_cache_key` and `x-affinity`, and streamed Mistral cached
  prompt tokens now populate `Usage.CacheReadInputTokens` instead of ordinary
  input tokens.
- Mistral Conversations now accepts URL-backed `sigma.ImageURL` chat inputs for
  image-capable models and replays image-bearing tool results as schema-valid
  string references, while preserving existing base64 image input behavior.
- `EnvironmentAuthResolver` now exposes non-secret environment credential
  discovery helpers for ordered candidate variable names and configured
  variable names, with broader built-in API-key defaults for OpenAI-compatible
  provider IDs that previously relied only on generated model metadata.
- Sigma now exposes opt-in credential stores and provider auth descriptors for
  stored API-key and OAuth flows. `CredentialStore`,
  `InMemoryCredentialStore`, registered `ProviderAuth` descriptors, and
  `WithStoredProviderAuth` let applications resolve stored credentials,
  serialize OAuth refreshes, and apply descriptor-provided provider
  configuration for request routing without changing default environment-based
  credential behavior.
- Request options now support final outgoing header suppression across text,
  image, and embedding calls, letting callers remove provider/default
  compatibility headers without adding a generic environment override surface
  or changing credential resolution.
- Cloudflare AI Gateway and Amazon Bedrock now expose provider-specific
  request configuration helpers for AI Gateway account/gateway placeholder
  resolution, Bedrock request regions, and Bedrock request-scoped static AWS
  credentials while preserving existing environment fallbacks.
- Generated Amazon Bedrock metadata now includes focused EU Anthropic Claude
  regional rows for Fable 5, Haiku 4.5, Opus 4.5/4.6/4.7/4.8, and Sonnet 4.6,
  reusing the existing EU runtime endpoint fallback for `eu.` inference-profile
  model IDs.
- Generated Amazon Bedrock metadata now also includes curated non-regional
  Gemma 3, Llama 3.1/3.3/4, Nemotron 3, GPT-5.4/5.5, Palmyra X4/X5, and Grok
  4.3 Converse Stream rows with reviewed input, tool, limit, and pricing data.
  Nova 2 Lite now maps supported provider-neutral reasoning levels to its
  Bedrock reasoning configuration and rejects incompatible local options before
  dispatch.
- Generated Claude metadata now includes focused current Sonnet 5 and Fable 5
  rows across existing Anthropic-compatible routes, including direct
  Anthropic, direct Amazon Bedrock, Cloudflare AI Gateway, Vercel AI Gateway,
  OpenCode Zen, and GitHub Copilot Sonnet 5 coverage while leaving broader
  catalog expansion to the reviewed refresh workflow.
- Generated direct OpenAI Responses metadata now includes GPT-5.6 Luna, Sol,
  and Terra with text/image, tool, and reasoning capabilities; cache-write
  pricing; and 272,000-token high-context price tiers.
- Generated Azure OpenAI Responses and OpenAI Codex Responses metadata now
  includes GPT-5.6 Luna, Sol, and Terra with their route-specific context
  limits, reasoning mappings, pricing, and Codex high-context price tiers.
- Generated direct-provider metadata now includes Cerebras Gemma 4 31B, xAI
  Grok 4.5, and NVIDIA NIM MiniMax M3 and GLM 5.2 with their reviewed
  capabilities, limits, pricing, and existing provider compatibility defaults.
- Generated Google Vertex AI metadata now includes Gemini 3.1 Flash Lite,
  Gemini 3.5 Flash, and the Flash/Flash-Lite latest aliases with reviewed
  capabilities, limits, pricing, and existing native routing defaults.
- Cloudflare Workers AI now has a first-class OpenAI-compatible Chat
  Completions wrapper for direct Workers AI routes, including request-scoped
  account placeholder resolution, normal bearer-token auth, generated metadata,
  and deterministic registration/request coverage.
- Vercel AI Gateway now has a first-class Anthropic-compatible Messages
  provider wrapper, including base URL defaults, API-key discovery through
  existing metadata, generated gateway model metadata reuse, and deterministic
  registration/request coverage.
- DeepSeek, Groq, Cerebras, and Together now have first-class
  OpenAI-compatible Chat Completions provider wrappers, including base URL
  defaults, bearer auth, generated metadata reuse, and deterministic
  registration, request, error, and cancellation coverage.
- Hugging Face Router now has a first-class OpenAI-compatible Chat Completions
  provider wrapper, including base URL defaults, bearer auth, `HF_TOKEN`
  discovery, focused generated metadata, and deterministic registration,
  request, error, and cancellation coverage.
- OpenRouter now has a first-class OpenAI-compatible Chat Completions provider
  wrapper, including base URL defaults, bearer auth, `OPENROUTER_API_KEY`
  discovery, generated text metadata reuse, OpenRouter reasoning/routing
  compatibility, and deterministic registration, request, error, and
  cancellation coverage.
- Generated OpenRouter image metadata now includes focused current Gemini image
  and GPT Image routed rows while keeping broad OpenRouter text expansion
  deferred to the catalog refresh workflow.
- Generated OpenRouter text metadata now includes curated Claude Sonnet 5,
  GPT-5.2 Codex, GPT-5.6 Luna/Sol/Terra, Gemini 3.5 Flash, and DeepSeek V4 Pro
  routes with reviewed compatibility, reasoning, pricing, and capability
  metadata. Broader catalog expansion remains deferred to the catalog refresh
  workflow.
- Generated Fireworks metadata now includes focused GLM 5.2
  OpenAI-compatible rows plus additional Anthropic-compatible Messages rows for
  DeepSeek V4, GLM 5.1, GPT OSS, MiniMax, Qwen, and Kimi router variants while
  keeping live Fireworks validation outside deterministic CI.
- NVIDIA NIM now has first-class OpenAI-compatible Chat Completions and
  Embeddings provider wrappers, including base URL defaults, bearer auth,
  generated text and embedding metadata, embedding input-type mapping,
  streaming-usage request defaults, an opt-in live surface-probe route, and
  deterministic registration/request coverage. The generated text catalog now
  also includes direct NIM rows for `openai/gpt-oss-120b` and
  `nvidia/nemotron-3-ultra-550b-a55b`, plus opt-in live `/models` validation
  for reviewing direct NIM catalog availability while normal generation remains
  offline.
- `cmd/sigma-generate-models -diff-catalog` now compares the checked-in
  catalog with a validated candidate catalog and reports added, removed,
  changed, and unchanged text, image, and embedding rows without writing
  generated files.
- `cmd/sigma-generate-models -refresh-catalog` now writes a validated
  review-only candidate catalog from an explicit `models.dev` snapshot path or
  opt-in network source, preserving the checked-in catalog and generated Go
  files until maintainers review the deterministic diff.
- Registries can now accept provider-scoped runtime text model sources through
  `RegisterTextModelSource`, and `Registry.RefreshTextModels` /
  `Client.RefreshTextModels` refresh app-owned dynamic model listings while
  preserving Sigma's curated built-in catalog as the offline default.
- Registries can now accept provider-scoped runtime image model sources through
  `RegisterImageModelSource`, and `Registry.RefreshImageModels` /
  `Client.RefreshImageModels` refresh app-owned dynamic image model listings
  while preserving Sigma's curated built-in image catalog as the offline
  default.
- Registries can now accept provider-scoped runtime embedding model sources
  through `RegisterEmbeddingModelSource`, and
  `Registry.RefreshEmbeddingModels` / `Client.RefreshEmbeddingModels` refresh
  app-owned dynamic embedding model listings while preserving Sigma's curated
  built-in embedding catalog as the offline default.
- Moonshot AI and Moonshot AI CN now have first-class OpenAI-compatible Chat
  Completions provider wrappers, generated Kimi K2.7 Code CN and HighSpeed
  metadata, and metadata-driven omission of disabled-thinking payloads for
  K2.7 Code routes that reject explicit thinking-off requests.
- `cmd/sigma-surface-probe` now has an opt-in cross-provider handoff diagnostic
  that builds small tool-call contexts and replays them pairwise across selected
  live routes without adding live provider calls to CI.
- `cmd/sigma-surface-probe -structured-output` now runs focused
  OpenAI-compatible JSON object and strict JSON Schema capability probes,
  emitting reviewable hints for supported schema output, JSON-object fallback,
  and prompt-only JSON fallback without updating generated metadata.
- `cmd/sigma-surface-probe -images` now runs focused OpenAI image diagnostics
  for generation, multipart edits, reference-only JSON edits, variations,
  streaming partial images, and Responses image-generation tool output without
  adding live provider calls to CI.
- `sigma.WithStructuredOutput`, `sigma.WithJSONOutput`,
  `sigma.WithJSONSchemaOutput`, and `sigma.WithTopLogprobs` now provide
  provider-neutral request controls that map onto existing OpenAI-compatible,
  Anthropic Messages, and Bedrock Converse structured-output paths with local
  validation for unsupported APIs.
- `sigma.TransformRequestForModel` and `sigma.TransformMessagesForModel` now
  expose opt-in cross-provider handoff helpers that adapt replayed messages for
  a target model, including thinking-to-text conversion, unsupported-image
  replacement options, tool-history repair, unanswered tool-call cleanup, and
  explicit capability-loss reports.
- Handoff and replay normalization now preserve ordinary tool-result-to-assistant
  loops, bridge only tool-result-to-user transitions for OpenAI-compatible
  targets that require it, synthesize explicit error tool results for missing
  tool outputs, preserve provider-native thinking only for exact-model replay,
  and normalize replayed tool-call IDs for stricter Anthropic and Bedrock
  targets.
- Assistant messages and content blocks now expose provider-neutral source and
  citation accessors, letting callers read normalized URLs, URIs, titles,
  offsets, cited text, and copied provider metadata without scraping opaque
  provider metadata maps directly.
- Assistant messages now expose a provider-neutral `ResponseID` accessor over
  existing text-generation response metadata, letting callers read provider
  response IDs without scraping opaque provider metadata maps directly.
- Assistant messages now expose a provider-neutral `ResponseModel` accessor
  over existing text-generation response metadata, letting callers read routed
  provider model IDs without scraping opaque provider metadata maps directly.
- `sigma.ValidateToolCall` now strictly evaluates `anyOf`, `oneOf`, `allOf`,
  `pattern`, and `not` in tool input schemas, including nested property, array
  item, and additional property schemas, so invalid composed or constrained
  tool arguments are rejected before tool execution.
- `sigma.ValidateToolCall` now also resolves local JSON Pointer `$ref` values,
  including recursive definitions, evaluates `if`/`then`/`else`, and strictly
  validates common date, time, email, URI, UUID, hostname, and IP formats
  without adding dependencies or fetching external schemas.
- `sigma.ValidateToolCallWithOptions` now lets callers opt into primitive tool
  argument coercion on decoded argument copies before strict validation, while
  leaving `ValidateToolCall` strict by default.
- Deterministic provider tests now cover Google stream `thoughtSignature`
  replay on signature-only chunks and OpenAI-compatible Chat Completions replay
  omission of prior private thinking blocks when `reasoning_content` is not
  required.
- OpenAI-compatible Chat Completions streams now preserve provider
  `reasoning_details` metadata on tool-call blocks and replay it with
  assistant tool-call history.
- Deterministic request-conversion tests now lock OpenAI Responses replay IDs,
  OpenAI-compatible Chat Completions request-shape guardrails, routed stream
  model metadata, and Google legacy tool-schema sanitization without changing
  provider APIs.

### Changed

- OpenRouter image-generation registration helpers now use explicit image names:
  `openrouter.RegisterImages`, `openrouter.RegisterImagesDefault`, and
  `openrouter.NewImagesProvider`, leaving `openrouter.Register` and
  `openrouter.NewProvider` for the text Chat Completions provider.

### Fixed

- GitHub Copilot `mai-code-1-flash-picker` now routes through the Responses
  endpoint instead of Chat Completions.
- Stored Cloudflare API-key credentials now fill missing account and gateway
  routing values from the matching environment variables while preserving
  stored and request-scoped values.

- OpenAI Codex Responses WebSocket transport now retries once when the backend
  reports a connection limit before output begins; a repeated limit response or
  any other pre-output failure retains the existing SSE fallback.
- OpenAI Codex Responses WebSocket reads now reject frames and fragmented
  messages larger than 16 MiB before oversized payload allocation, and canceled
  writes now close promptly without making `Close` wait behind blocked I/O.
- Canceling the context passed to `Collect` or `CollectImages` now aborts a live
  stream even when its creation context remains active, preserving partial text
  or images in the aborted final result while leaving intentional `Close`
  behavior unchanged.
- Shared HTTP retries now close retryable response bodies without reading them,
  and oversized numeric retry delays saturate so configured maximum-delay checks
  reject them. Amazon Bedrock Converse errors now read at most 4 KiB before
  closing the response body.
- Amazon Bedrock Converse now treats bare API-key credentials as bearer tokens,
  so request-scoped and stored API keys no longer fail as incomplete SigV4
  credentials. API-key credentials with AWS access-key metadata remain signed.
- Oversized-input embedding reconstruction now rejects split or cached vectors
  whose dimensions differ, rather than returning a partial weighted average.
- Dynamic text, image, and embedding model refreshes now detect source
  replacement during an in-flight fetch and return a conflict without applying
  stale models; cloned registries preserve the source revision sequence.
- Registry model copies now deep-copy nested provider metadata containers, and
  opt-in primitive tool-argument coercion now preserves already-valid `anyOf`
  and `oneOf` values instead of coercing them toward the first matching branch.
- Amazon Bedrock SigV4 signing now canonicalizes the escaped wire path for
  model IDs with encoded slash segments, so inference-profile ARNs sign
  consistently across Converse Stream and Bedrock embeddings.
- Anthropic Messages prompt-cache markers are now bounded to the system prompt,
  final cacheable user-side block, and final tool definition, avoiding
  API-rejected payloads when cache-enabled agent loops include multiple user
  turns, tool results, or tools.
- Anthropic Messages now clamps thinking budgets inside `max_tokens`, falls
  back from reasoning levels to budget thinking for non-adaptive Claude routes,
  appends split thinking signatures, forwards only supported `metadata.user_id`,
  and degrades unsupported long-cache retention to normal ephemeral caching.
- Google Gemini and Vertex streams now classify malformed or unexpected
  function-call finish reasons as provider errors, Google replay omits empty
  assistant/model blocks, and Gemini image generation rejects unsupported
  multi-image requests locally instead of sending `numberOfImages`.
- Bedrock Converse now appends split reasoning signatures, replays redacted
  reasoning with `redactedContent`, classifies event-stream exception types
  such as throttling, resolves stdlib default-chain credentials from profiles,
  ECS, web identity, and IMDS, and recognizes Claude 5-family thinking/cache
  compatibility.
- Built-in Anthropic Messages routes now use versioned base URLs for Anthropic,
  Vercel AI Gateway, GitHub Copilot, and Cloudflare AI Gateway metadata and
  wrapper defaults, so Sigma dispatches to `/v1/messages`-shaped endpoints
  instead of provider-root `/messages` paths.
- Mistral Conversations no longer emits Chat Completions-only request fields on
  `/v1/conversations`: image chunks use `image_url`, function results omit
  `name` and `is_error`, native Magistral `prompt_mode` is top-level, and typed
  named-tool choices are rejected locally because Conversations only accepts
  `auto`, `none`, `any`, or `required`.
- OpenAI Responses streams now require a terminal provider response event before
  treating EOF as success, preserve partial content on premature EOF errors, and
  finalize terminal incomplete responses as max-token stops with usage intact.
- OpenAI and Azure OpenAI Responses no longer send cache-affinity
  `sigma.WithSessionID` values as `previous_response_id`; callers can still pass
  real `resp_*` continuation IDs through explicit provider options.
- OpenAI-compatible Chat Completions streams now surface provider
  `finish_reason` values of `network_error` and `model_context_window_exceeded`
  as errors instead of successful unknown stops, preserving context-overflow
  classification for the latter.
- OpenAI-compatible Chat Completions streams now use the first non-empty
  reasoning alias from each delta and require a terminal `finish_reason` before
  treating stream EOF as a successful completion.
- OpenAI-compatible Chat Completions streams now keep index-less tool-call
  deltas separated by provider ID, buffer encrypted `reasoning_details` until
  finalization, stop replaying provider-private thinking as visible assistant
  text by default, and avoid direct OpenAI message-level `cache_control`.
- Azure OpenAI Responses endpoint normalization now preserves conventional
  `/openai/v1` endpoint values without appending duplicate path segments.
- GitHub Copilot OAuth refresh now honors the stored credential enterprise
  domain before falling back to provider options.
- Shared diagnostic redaction now treats Google API-key headers and Cloudflare
  AI Gateway auth headers as credential-bearing headers, so debug hooks redact
  those values even when they do not match known token patterns.
- Core text and image stream cancellation now records aborted final results
  before closing, so `Collect`, `Complete`, and `CollectImages` preserve
  partial outputs with typed aborted errors and canceled abandoned streams close
  without waiting for callers to drain events.

### Reviewed

- Reviewed Sigma's primary surfaces (client/registry dispatch, Request shapes,
  streaming events with block lifecycle and partial tool calls, Usage/Cost with
  provider identity and long-cache splits, auth and OAuth helpers, persistence,
  internal message transforms, embeddings/retrieval, image generation, model
  metadata, and provider adapters) for matching capabilities. Identified
  user-visible gaps (durable credential storage with atomic modify semantics,
  runtime/dynamic model list refresh for custom sources, and public
  cross-provider handoff with message adaptation plus explicit capability-loss
  reporting) that align with items already tracked in TODO.md. The public
  handoff slice now ships as opt-in helpers, and runtime text model refresh now
  supports app-owned sources; durable credential storage and non-text/live
  model discovery remain deferred.

## [0.5.0] - 2026-06-13

See [release notes](docs/release-notes-v0.5.0.md).

### Added

- Bedrock Converse Stream now derives the runtime region from application
  inference profile ARNs on the model or request/provider options before AWS
  region environment fallbacks, while preserving explicit region overrides.
- Bedrock Converse Stream now accepts a request-scoped bearer token through
  typed Bedrock options, taking precedence over auth resolvers and environment
  credential fallbacks.
- Mistral Conversations now has typed tool-choice controls for automatic,
  required, disabled, and any-tool selection while preserving raw provider
  options for advanced request fields.
- The model metadata generator now has an opt-in deterministic catalog summary
  report covering source count, text/image/embedding totals, text
  tool/reasoning counts, and provider/API buckets, with embedding generation
  included in deterministic-render coverage.
- Generated OpenRouter image metadata now includes the MAI Image 2.5 and
  Riverflow 2.5 routed rows, keeping broad OpenRouter text expansion deferred
  to the catalog refresh workflow.
- Generated Anthropic metadata now includes Claude Fable 5 with adaptive
  thinking metadata, xhigh thinking-level mapping, image input support, current
  limits, and pricing.
- Fireworks now exposes a separate Anthropic-compatible provider registration
  path and generated metadata for `accounts/fireworks/models/kimi-k2p6` under
  the `fireworks-anthropic` provider ID. Kimi K2.7 Code is also available on
  both the OpenAI-compatible `fireworks` route and the Anthropic-compatible
  `fireworks-anthropic` route as `accounts/fireworks/models/kimi-k2p7-code`.
- Anthropic Messages now has typed options for native `output_format` payloads
  and `disable_parallel_tool_use` tool-choice controls.
- Bedrock Converse Stream now supports typed structured-output requests by
  synthesizing a schema tool and returning the structured tool arguments as
  assistant text while preserving real tool calls.
- Anthropic Messages now omits the disabled-thinking payload for models whose
  compatibility metadata marks disabled thinking as unsupported, and generated
  Claude Fable 5 metadata now sets that flag because the model rejects explicit
  `thinking: disabled` requests.
- OpenAI-compatible Z.ai reasoning requests now send `thinking` objects with
  enabled or disabled types instead of the legacy `enable_thinking` toggle.
- Generated Moonshot AI and Moonshot AI CN metadata now uses the DeepSeek-style
  thinking format and streaming-usage support so thinking-off requests
  explicitly disable reasoning and streamed usage can be requested.
- OpenAI-compatible Moonshot routes are now detected from the provider ID or
  `api.moonshot.*` host, applying the Moonshot `max_tokens`,
  developer-role, store, strict-tool, and DeepSeek-style thinking request
  shape even for caller-registered models.
- Generated Moonshot AI metadata now includes the direct Kimi K2.7 Code row
  with text/image input, reasoning, tool support, current limits, pricing, and
  `MOONSHOT_API_KEY` discovery.
- MiniMax and MiniMax CN now have a first-class Anthropic-compatible provider
  wrapper, and generated direct MiniMax metadata now targets the
  `/anthropic/v1` base URL used by Sigma's Messages adapter.
- GitHub Copilot now has a first-class compatible provider wrapper for Chat
  Completions, Responses, and Anthropic Messages routes, including Copilot base
  URL defaults, dynamic request headers, bearer auth, and
  `COPILOT_GITHUB_TOKEN` environment credential discovery.
- Cloudflare AI Gateway now has first-class compatible provider wrappers for
  OpenAI-compatible and Anthropic-compatible text routes, including
  environment-backed account/gateway base URL placeholders and
  `cf-aig-authorization` gateway auth.
- OpenCode Zen and OpenCode Go Chat Completions now send explicit `max_tokens`
  instead of `max_completion_tokens`, matching the OpenCode request shape.
- Generated OpenCode Go metadata now uses `reasoning_effort` requests for Kimi
  K2.6 and Kimi K2.7 Code, avoiding rejected disabled `thinking` objects for
  thinking-off/default requests.
- Generated Azure GPT-5.4 and GPT-5.5 context windows now match the
  1,050,000-token Azure Foundry deployments, and OpenAI/Azure GPT-5 Pro max
  output tokens are corrected to 128,000.
- Bedrock Converse Stream now replaces blank required user and tool-result text
  with an `<empty>` placeholder and drops blank replayed assistant text blocks,
  which Bedrock would otherwise reject.
- Bedrock provider errors now link the AWS data-retention documentation when a
  model rejects the configured data retention mode.
- Provider error classification now recognizes additional context-overflow
  messages from OpenAI-compatible routes, OpenRouter, Together, Copilot, Kimi,
  MiniMax, and local OpenAI-compatible endpoints. `sigma.IsContextOverflow`
  can also identify final assistant messages that report provider diagnostics
  or caller-supplied context-window usage consistent with overflow.
- Anthropic Messages now has stdlib-only browser callback OAuth login for
  Claude Pro/Max subscriptions, token refresh helpers, and an in-memory OAuth
  token provider, with credential persistence remaining caller-owned.
- Anthropic Messages now sends the Claude Code identity required by Anthropic
  OAuth tokens: identity beta headers, a leading Claude Code system block, and
  canonical Claude Code tool-name casing with streamed tool names restored to
  the caller's original casing.

## [0.4.0] - 2026-06-08

See [release notes](docs/release-notes-v0.4.0.md).

### Added

- OpenCode Go DeepSeek V4 Flash Chat Completions requests now downgrade
  strict JSON Schema response formats to JSON object mode, avoiding provider
  rejection while preserving JSON-mode generation.
- OpenAI Responses requests now default to `store: false`, include encrypted
  reasoning replay metadata when reasoning is enabled, and default reasoning
  summaries to `auto` while preserving explicit caller overrides.
- OpenAI-compatible Chat Completions replay now omits empty assistant history
  turns and can opt specific compatibility routes into empty `tools: []`
  payloads when prior tool-call history requires the tools field.
- Provider replay now drops abandoned local assistant tool-call blocks when a
  new user or developer turn arrives before the corresponding tool result,
  while preserving answered tool-call history and hosted provider tool
  metadata.
- Google Vertex AI routing remains an explicit provider contract: callers pass
  project/location through `VertexConfig` or provider options and supply
  ADC/OAuth tokens with `WithVertexTokenProvider`, while ambient routing and
  built-in ADC discovery remain deferred.
- Vertex AI now has first-class non-Gemini provider registrations for
  OpenAI-compatible MaaS routes and Anthropic Claude `streamRawPredict` routes,
  including shared Vertex project/location routing, API-key or OAuth token auth,
  placeholder credential fallback, and representative generated metadata.
- Anthropic Messages now has typed Sigma options for tool choice, thinking
  display, and explicit interleaved-thinking beta opt-in while preserving raw
  provider options for advanced fields.
- Mistral Conversations now supports base64 image input and image-bearing tool
  results for direct Pixtral models, with generated Pixtral metadata advertising
  text and image input support.
- Bedrock Converse Stream now derives the runtime endpoint and
  `eu-central-1` region for built-in EU regional inference-profile rows when no
  explicit region, endpoint, or AWS region environment variable is configured.
- Google Gemini API and Vertex AI now have preview image generation adapters
  for Imagen and Gemini image output using Sigma's provider-neutral
  `ImageProvider` surface.
- Google Gemini API, Google Vertex AI, and Amazon Bedrock now have preview
  embedding adapters using Sigma's provider-neutral `EmbeddingProvider`
  surface, with representative generated model metadata.
- Bedrock embeddings use `InvokeModel` through the existing stdlib Bedrock
  region, endpoint, credential, retry, debug, and SigV4 paths for Titan,
  Cohere, and Nova text embedding request shapes.
- Anthropic Messages streaming now preserves hosted server-tool metadata,
  citation deltas, context-management metadata, container metadata, and
  thinking-token usage details for provider-neutral replay and diagnostics.
- Google Gemini API and Vertex AI streaming now preserve grounding metadata and
  normalized source entries from grounded responses.
- Bedrock Converse Stream now synthesizes placeholder tool specs from replayed
  assistant/tool history when the current request has no active tools, avoiding
  provider rejection of otherwise valid tool-use history.
- Anthropic Messages, Google Gemini API/Vertex AI, Mistral Conversations, and
  Bedrock Converse request builders now strip invalid UTF-8 from replayed text
  before provider JSON encoding, matching the existing OpenAI-compatible text
  cleanup behavior.

## [0.3.0] - 2026-06-05

See [release notes](docs/release-notes-v0.3.0.md).

### Added

- Generated image metadata now includes the OpenRouter-routed Grok Imagine
  image-quality model, marked with xAI routing metadata and `OPENROUTER_API_KEY`
  credential discovery.
- Generated text and image metadata has been refreshed with curated current
  rows for the supported Sigma provider IDs, including broader OpenAI,
  Anthropic, Google, Vertex AI, Mistral, Bedrock, OpenCode, and metadata-only
  OpenAI-compatible model coverage.
- Generated text metadata now includes focused metadata-only rows for Azure
  OpenAI Responses, OpenAI Codex Responses, Cloudflare AI Gateway,
  Cloudflare Workers AI, NVIDIA NIM, Z.ai, Ant Ling, Moonshot AI, MiniMax,
  Vercel AI Gateway, and expanded GitHub Copilot routes where existing Sigma
  adapters can carry the API shape.
- OpenAI-compatible Chat Completions reasoning metadata now supports Together,
  Qwen, Z.ai, and Ant Ling request formats, including Z.ai `tool_stream`
  payloads for tool-enabled requests.
- OpenCode Zen and OpenCode Go generated metadata now includes the promoted
  DeepSeek V4 Flash and MiniMax M3 routed rows, stricter unsupported thinking
  levels for known OpenCode reasoning models, adaptive Anthropic thinking
  metadata for selected Claude routes, and temperature suppression for
  OpenCode Claude models that reject temperature.
- Generated OpenRouter image metadata now includes the stable Gemini image route
  and additional current image-generation routes while keeping broad OpenRouter
  text expansion deferred to the catalog refresh workflow.
- OpenAI Chat Completions, Responses, and Codex Responses now derive bounded
  `prompt_cache_key` values from `sigma.WithSessionID` when prompt caching is
  enabled, and map long-lived cache retention to OpenAI's `24h` retention where
  supported.
- OpenAI-compatible Chat Completions and direct OpenAI Responses now emit
  session-affinity headers from `sigma.WithSessionID` when prompt caching is
  enabled, while preserving explicit caller header overrides.
- OpenAI-compatible Chat Completions replay now normalizes prior Responses-style
  `call_id|item_id` tool-call identifiers before sending Chat Completions
  history.
- OpenAI Responses replay now omits stale function-call item IDs when carrying
  same-provider history across different OpenAI Responses models.
- OpenAI-compatible Chat Completions can carry image tool results forward as a
  single batched follow-up user image message after consecutive tool results
  for image-capable models, while preserving the ordinary text or placeholder
  tool-result messages.
- OpenAI Responses now emits explicit automatic image detail on user image
  inputs and image-capable `function_call_output` image parts.
- OpenAI Images now supports reference-image edits through
  `ImageRequest.Inputs`, explicit `ImageOperationVariation` requests for
  `dall-e-2`, and `ImageRequest.Mask` for edit masks.
- OpenAI Images edits can send URL and file-ID image references through JSON
  request bodies when no binary image upload is required.
- Image providers can expose streaming through `Client.StreamImages`, and the
  OpenAI Images adapter can request partial image events with `stream` and
  `partial_images` while still supporting `GenerateImages`.
- OpenAI Responses image-generation tool output is parsed into assistant image
  content blocks, including partial image events during streaming.
- OpenAI-compatible stream parsing now recognizes Chat Completions
  `reasoning_text` deltas and Responses/Codex refusal and reasoning-text
  events.
- OpenAI-compatible Chat Completions and Responses now normalize invalid UTF-8
  text at request, replay, and stream boundaries before provider dispatch or
  final message persistence.
- OpenAI-compatible GitHub Copilot routes now add dynamic initiator, intent,
  and vision request headers while preserving explicit caller header overrides.
- OpenAI-compatible Cloudflare AI Gateway routes now resolve environment-backed
  base URL placeholders and send API keys through Cloudflare's gateway auth
  header without broad catalog promotion.
- OpenAI Codex Responses now has stdlib-only browser callback and device-code
  OAuth login, token refresh helpers, and an in-memory OAuth token provider that
  callers can wrap with their own credential persistence.
- OpenAI Codex Responses now sends Codex backend request headers for OAuth
  account routing, Responses SSE beta access, originator identity, and
  session-scoped request IDs, and aligns Codex payloads with ChatGPT backend
  requirements for required instructions, disabled storage, and unsupported
  output-token caps and response replay IDs.
- OpenAI Codex Responses now supports stdlib-only direct WebSocket transport
  with session caching, delta replay, cleanup helpers, and SSE fallback before
  stream output starts.
- OpenAI Responses and Codex Responses usage accounting now reports cached
  input tokens as cache reads instead of ordinary input tokens.
- OpenAI Responses and Codex Responses cost reporting now accounts for
  request/response service-tier pricing multipliers for `flex` and `priority`
  tiers.
- `cmd/sigma-surface-probe` can run opt-in live OpenAI Responses probes with
  `OPENAI_API_KEY` and OpenAI Codex Responses probes with browser callback
  OAuth, device-code OAuth, or caller-supplied Codex OAuth tokens, defaulting
  Codex live probes to the latest ChatGPT-supported Codex fallback.
- Provider execution errors now expose typed `sigma.ClassifyError` results with
  stable auth, quota, billing, context-overflow, rate-limit, transient,
  invalid-request, provider, and unknown classes plus retry-after hints.
- Google Generative AI and Vertex AI now honor concrete model-scoped `baseURL`
  and `headers` metadata with request/provider options retaining higher
  precedence, while Vertex ignores generated `{location}` base URL templates.
- Google Vertex AI auto credential mode now treats placeholder API-key values
  as unavailable so configured OAuth/ADC token providers can be used instead.
- Google replay now normalizes tool-call IDs for Google-hosted model families
  that require explicit function IDs, and omits empty function-response IDs for
  native Gemini requests.
- Sigma now exposes a provider-neutral vector embeddings API with embedding
  model discovery, request-scoped embedding options, redacted embedding debug
  hooks, OpenAI `/v1/embeddings` support, and generated metadata for
  `text-embedding-3-small` and `text-embedding-3-large`.
- Embedding results now include typed SDK-level attempt metadata for provider,
  API, model, retry attempt, status code, request ID, and per-attempt latency.
- `sigma.OpenAICompatibleEmbeddingModel` now constructs metadata for caller-
  registered OpenAI-compatible embedding endpoints without hand-written model
  metadata maps.
- `openai.RegisterLocalEmbeddings` now registers an explicit local
  OpenAI-compatible embeddings provider/model pair with Ollama-friendly
  defaults and normalized `/v1` base URLs.
- Embedding model metadata now exposes supported dimension ranges alongside
  default dimensions, max input tokens, and input-token pricing.
- Embedding batches can now use `Client.EmbedBatch` for duplicate input reuse,
  retry-aware batch splitting, optional oversized-input splitting, progress
  callbacks, and aggregate status/request/usage/cost summaries while preserving
  the existing provider-neutral embedding contracts.
- `Client.EmbedBatch` now honors model and request-level embedding batch limits,
  supports cross-call embedding caches keyed by provider/model/dimensions and
  SHA-256 input hashes, uses safer UTF-8-aware split boundaries for oversized
  inputs, and records structured batch trace events for caller aggregation.
- Embedding error classification now marks context-overflow, request-too-large,
  and local tokenizer EOF failures as split-recoverable without treating them as
  same-request retries.
- Embedding requests now support provider-neutral query/document intent via
  `EmbeddingInputType`, `EmbeddingQuery`, and `EmbeddingDocuments`, with
  explicit newline normalization through `NormalizeEmbeddingNewlines`.
- `sigma.NewEmbeddingEmbedder` now wraps a client and embedding model with
  small query/document embedding helpers while preserving Sigma's explicit
  newline-normalization policy.
- Embedding vector utilities now provide deterministic dot product, cosine
  similarity, normalization, weighted vector combination, and cosine-ranking
  helpers with typed errors for numeric edge cases.
- Embedding retrieval primitives now include `RetrievalDocument`,
  `RetrievalChunk`, deterministic character-based splitting, metadata-copying
  document splitting, and `RetrievalResult` values that do not expose stored
  vectors.
- `InMemoryRetrievalIndex` now provides a compact in-memory retrieval helper
  that embeds documents with `EmbeddingInputTypeDocument`, embeds searches with
  `EmbeddingInputTypeQuery`, routes provider work through `Client.EmbedBatch`,
  stores normalized vectors internally, and returns stable cosine-ranked
  results.

### Compatibility

- The direct xAI/Grok provider remains a preview Chat Completions adapter.
  Grok image generation is represented through OpenRouter image metadata rather
  than a direct xAI image provider.
- Anthropic-style OpenAI-compatible cache markers continue to use their
  endpoint-specific `cache_control` format rather than OpenAI-native prompt
  cache fields.

### Known limitations

- Default registry entries are metadata-only; applications must import provider
  packages and call their `Register` functions before runtime dispatch.
- OpenAI image generation remains preview. Live image validation is
  credential-gated and outside deterministic CI.
- Preview providers are not part of the first release gate and may change before
  `v1.0.0`.
- OAuth disk and keychain persistence is caller-owned. OpenAI Codex Responses
  includes browser callback login, device-code login, refresh helpers, and a
  helper for writing login results to caller-supplied credential stores.
- Anthropic Claude Code OAuth identity headers and Claude Code tool-name
  canonicalization are deferred with the broader OAuth/provider-specific
  compatibility work.
- WebSocket transport is currently implemented only for OpenAI Codex Responses;
  unsupported transport choices for other routes should fail locally before
  network calls.
- Proxy-aware Codex WebSocket dialing remains deferred; proxy-constrained
  environments should use SSE fallback.
- Token usage and cost reporting come from provider usage data and model
  metadata; tokenizer-based token estimates are deferred.
- Built-in embeddings now include representative OpenAI, Google Gemini API,
  Google Vertex AI, and Amazon Bedrock text embedding models. External vector
  stores, tokenizer-aware chunking and estimates, provider-selection fallback,
  broad provider promotion, and live embedding probes remain deferred.
- Built-in model metadata is still refreshed through the curated checked-in
  catalog; automated `models.dev`/provider-catalog ingestion is deferred until
  it can preserve deterministic review and fixtures.
- Mistral Conversations built-in connectors, append/restart, URL/file image
  references, and broad catalog expansion remain deferred until their request
  shapes are covered by deterministic fixtures.
- Full AWS SDK-equivalent Bedrock credential-chain behavior, including SSO,
  broader regional alias expansion beyond focused EU Anthropic inference-profile
  metadata, and live Bedrock CI coverage remain deferred.
- Broader Fireworks catalog expansion remains deferred beyond the built-in Fire
  Pass route and the verified Kimi K2.6 and Kimi K2.7 Code rows.
- Live Google Gemini API and Vertex AI validation remains deferred; deterministic
  fixtures are the release evidence for the Google preview adapters.
- The Go package targets server/CLI use; browser-specific behavior is out of
  scope for this release.
- Agent runtime orchestration and cross-provider context handoff with
  capability-loss reporting are deferred to later integration work; this release
  exposes only provider-neutral primitives.
- DeepSeek, Groq, Cerebras, Together, GitHub Copilot, Cloudflare, NVIDIA, Ant
  Ling, Moonshot AI, MiniMax, and Kimi are not yet first-class provider rows;
  generated metadata and routing may exist, but independent provider-quality
  claims still need fixtures.
- Future xAI/Grok catalog refreshes and provider-specific Grok
  request semantics beyond the preview Chat Completions adapter remain
  deferred until they have deterministic coverage.
- No live provider calls are required or expected for release validation.
  Live OpenCode, Fireworks, and xAI/Grok probing is available through
  `cmd/sigma-surface-probe`, but it is credential-gated and outside the
  deterministic release gate.

## [0.2.0] - 2026-05-31

See [release notes](docs/release-notes-v0.2.0.md).

### Added

- OpenAI Images generation adapter in `provider/openai`, with
  `RegisterImages`, `RegisterImagesDefault`, request-scoped auth, custom
  headers, retry/timeout handling, debug hooks, typed provider errors, and
  deterministic `httptest` coverage.
- OpenAI Images request payload support for prompt, model override, count, size,
  quality, output MIME type, and `extra_body` provider options.
- OpenAI Images response mapping for base64 image data, URL outputs, token
  usage, revised prompts, and provider metadata.
- OpenAI-specific request options for Chat Completions `tool_choice`,
  Responses/Codex `prompt_cache_retention`, Responses/Codex
  `parallel_tool_calls`, and Responses/Codex text verbosity.
- OpenAI-specific typed request options for structured output and Chat
  Completions token logprobs, with local validation for unsupported API
  families.
- OpenAI Responses replay now preserves or synthesizes bounded provider item
  IDs for prior assistant text, reasoning, and function-call items.
- OpenAI Responses tool-result replay can keep image blocks inside
  `function_call_output` for image-capable models.
- OpenAI-compatible Chat Completions compatibility metadata now supports
  Anthropic-style cache markers, opt-in `tool_stream` payloads, and
  model-specific suppression of explicit `reasoning_effort`.
- OpenAI-compatible Chat Completions now maps OpenRouter reasoning requests to
  nested `reasoning.effort`, supports request-scoped OpenRouter routing
  overrides, and exposes expanded OpenRouter routing metadata.
- OpenAI-compatible Chat Completions and OpenRouter Images now account for
  provider-reported prompt cache writes separately from cache reads.
- xAI/Grok now has a first-class preview provider package in `provider/xai`,
  reusing the OpenAI-compatible Chat Completions adapter with xAI defaults,
  `XAI_API_KEY` credential fallback, and deterministic streaming, tools, error,
  redaction, cancellation, and context-overflow coverage.
- Generated xAI/Grok text metadata now includes curated Grok 3, Grok 4.20,
  Grok 4.3, Grok Build, and Grok Code routes with xAI compatibility metadata.
- Anthropic Messages compatibility metadata for Anthropic-compatible endpoints,
  including eager tool input streaming, cache/session-affinity support, empty
  thinking-signature replay, and budget/adaptive thinking formats.
- Anthropic Messages now sends explicit disabled thinking for reasoning-capable
  models, supports adaptive thinking `output_config.effort`, omits temperature
  while thinking is enabled, groups consecutive tool results, emits block-end
  events at `content_block_stop`, repairs malformed stream JSON and streamed
  tool-call arguments when possible, stops cleanly at `message_stop`, reports
  truncated streams, and preserves stream-start usage when later deltas are
  partial.
- Provider parity and image-generation docs now mark `openai-images` as a
  generation-only preview adapter instead of metadata-only.
- OpenCode Zen and OpenCode Go metadata now cover the promoted
  OpenAI-compatible `kimi-k2.6` and `grok-build-0.1` gaps, with deterministic
  payload fixtures for Kimi thinking and Grok Build reasoning-effort
  suppression.
- OpenCode Zen and OpenCode Go now have a routed preview provider that
  dispatches selected model families to Google Generative AI, Anthropic
  Messages, OpenAI Responses, or OpenAI-compatible Chat Completions based on
  model metadata, with deterministic route tests and curated metadata hints.
- `cmd/sigma-surface-probe` can run opt-in live OpenCode Zen/Go surface probes,
  including repair variants that distinguish Sigma request-shape issues,
  provider capability limits, and upstream availability failures.
- `cmd/sigma-surface-probe` can also run opt-in live Fireworks probes for both
  the OpenAI-compatible Fire Pass route and the Anthropic-compatible Messages
  route, using `FIREWORKS_API_KEY`.
- `cmd/sigma-surface-probe` can run opt-in live xAI/Grok surface probes over
  the OpenAI-compatible Chat Completions route, using `XAI_API_KEY`.
- OpenAI Responses now normalizes Chat Completions-style function
  `tool_choice` objects to the Responses function-choice shape.
- OpenAI-compatible Chat Completions stream metadata now accumulates streamed
  `logprobs` chunks instead of keeping only the latest chunk.
- Generated text metadata now includes representative metadata-only entries for
  every exposed non-custom provider ID, aligned with current compatibility
  metadata and generated base URL/header handling.
- Google Generative AI and Vertex AI now expose typed Google request controls
  for tool choice and explicit disabled thinking, with deterministic validation
  for unsupported tool-choice values.
- Google payload conversion now replays thought signatures only when they come
  from the same provider/API/model and are valid Google base64 signatures,
  sends JSON Schema tools through `parametersJsonSchema` by default, and keeps
  a legacy sanitized `parameters` escape hatch for compatible endpoints.
- Google tool-result replay now groups consecutive function responses and can
  carry image tool results for image-capable models, nesting images for Gemini
  3+ and using a sidecar image turn for older Gemini routes.
- Google stream parsing now synthesizes stable tool-call IDs when responses omit
  or duplicate IDs, maps additional Google safety finish reasons, and separates
  cached prompt tokens from ordinary input tokens while counting thinking tokens
  as billable output.
- Native Anthropic metadata now includes current Claude Haiku, Sonnet, and Opus
  Messages rows, including adaptive-thinking metadata for supported models.
- Mistral Conversations now supports provider-neutral reasoning controls,
  streamed thinking chunks, `x-affinity` session reuse through
  `sigma.WithSessionID`, and stable replay of cross-provider tool-call IDs.
- Generated Mistral metadata now includes representative adjustable-reasoning
  and native Magistral Conversations rows.
- Amazon Bedrock Converse Stream now has typed `sigma.BedrockOptions` for tool
  choice, thinking display, interleaved thinking, stop sequences, top-p,
  request metadata, additional model request fields, and response field paths.
- Amazon Bedrock Converse Stream now maps provider-neutral reasoning levels to
  Claude adaptive or fixed-budget thinking payloads, supports cache-point TTLs,
  groups consecutive tool results, preserves image tool-result content, applies
  request headers before SigV4 signing, reads region fallback from AWS region
  environment variables, and uses Sigma's shared HTTP retry and response-debug
  hooks.
- Release docs now record the deferred model-registry generation plan, including
  future `models.dev` ingestion, source precedence, refresh reports, and the
  deterministic catalog review gate.

## [0.1.0] - 2026-05-29

See [release notes](docs/release-notes-v0.1.0.md).

### Added

- The repository is licensed under the MIT License.
- Root `sigma` package API for provider-neutral model metadata, requests,
  messages, content blocks, tools, usage, cost, images, streams, diagnostics,
  persistence, retries, credentials, and typed errors.
- `Client`, package-level helpers, and `Registry` APIs for isolated model and
  provider registration.
- Deterministic `sigmatest` providers for text and image tests without live
  network calls.
- Text completion and streaming contracts with ordered events, final assistant
  messages, cancellation handling, provider errors, tool-call deltas, thinking
  blocks, usage, and cost accounting.
- Context-aware SSE reads and shared stream lifecycle helpers in `internal/sse`
  and `internal/streamlifecycle`.
- Provider-defined tools alongside JSON-schema function tools (for example
  Anthropic web search, web fetch, and code execution).
- JSON persistence helpers for request replay, with validation for unknown
  persisted request fields.
- OpenAI-compatible Chat Completions first-release coverage, including
  custom/local endpoints, compatibility metadata, streaming text, image input,
  tools, usage, errors, redaction, and cancellation fixtures.
- Anthropic Messages first-release coverage, including Anthropic-compatible
  routing, streaming text, image input, thinking, tools, cache markers, usage,
  errors, and deterministic fixtures.
- Preview adapters for OpenAI Responses, Azure OpenAI Responses, OpenAI Codex
  Responses, Fireworks AI Chat Completions, OpenCode Zen and OpenCode Go Chat
  Completions, Google Generative AI, Google Vertex AI, Mistral Conversations,
  Amazon Bedrock Converse Stream, and OpenRouter image generation.
- Fireworks reasoning effort and thinking-budget controls over the shared
  OpenAI-compatible Chat Completions path.
- Amazon Bedrock Converse Stream over stdlib HTTP with SigV4 signing and
  EventStream parsing, without an AWS SDK dependency.
- Generated model metadata from a curated checked-in catalog, plus local
  generation tooling.
- Security tests and redaction helpers for provider errors, request/response
  debug hooks, credential formatting, persistence boundaries, and synthetic
  secret fixtures.
- Documentation for release scope, providers, streaming, tools, images, reasoning,
  errors, custom models, testing, persistence, design inspiration, provider
  parity, security, and generated metadata.
