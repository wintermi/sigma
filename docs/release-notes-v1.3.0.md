# Sigma v1.3.0 release notes

**Released 2026-12-13.** This update refreshes the built-in model catalog, lets a
single Copilot or Cloudflare AI Gateway client use several text APIs, and
reduces allocations across streaming, tool validation, payload building,
redaction, and embeddings/retrieval. It also changes how Sigma validates model
routes, replays saved conversations, and handles incomplete provider output.
See the [changelog](../CHANGELOG.md) for the full list.

## Upgrade notes

### Check saved model IDs

The December 12 catalog contains 694 text, 52 image, and eight embedding
models. If your configuration pins any of the following IDs, choose a
replacement from the same provider before upgrading.

| Provider | Removed IDs |
| --- | --- |
| OpenAI | `gpt-5`, `gpt-5-mini`, `gpt-5-nano`, `gpt-5-pro`, `o3`, `o3-pro` |
| Anthropic | `claude-sonnet-4-5`, `claude-sonnet-4-5-20250929` |
| Vertex AI Anthropic | `claude-sonnet-4-5` |
| OpenCode Zen | `claude-sonnet-4-5`, `flint-40b-free`, `gpt-5-nano`, `seaglass-alpha-free`, `tidepool-alpha-free` |
| OpenCode Go | `hy3`, `hy4-preview` |
| OpenRouter images | `microsoft/mai-image-2.5`, `microsoft/mai-image-2.5-pro`, `openai/gpt-5-image`, `openai/gpt-5-image-mini`, `openai/gpt-image-1`, `openai/gpt-image-1-mini`, `x-ai/grok-imagine-image-quality` |

If you persist entire OpenCode model definitions, reload them from the
registry. On OpenCode Go, `qwen3.7-plus` and `qwen3.8-max` now use Messages,
`minimax-m3.1-flash` uses Chat Completions, and `iceman-contributor-free` uses
Responses. On OpenCode Zen, `iceman-free` uses Responses.

### Check model registration

Use [`githubcopilot.Register`](providers.md#github-copilot) or
[`cloudflare.RegisterAIGateway`](providers.md#cloudflare-ai-gateway) to route
Chat Completions, Responses, and Anthropic Messages by model API. Existing
single-protocol registrations remain available. Direct Workers AI is unchanged.

If you see `ErrInvalidOptions` before a request reaches the provider, compare
the model's API with the registered adapter. Pass the model returned by
`client.GetModel` or supply only its provider and ID. Custom OpenCode models
use [`opencodeAPI` metadata](providers.md#opencode-zen-and-go) to select the
wire protocol. See [matching models to adapters](providers.md#matching-models-to-adapters).

### Keep replay metadata with the conversation

The [request JSON format](../README.md#versioning-and-compatibility) still
uses the same fields. Keep the assistant's provider, API, model, and content
blocks when saving a turn. For background requests, save the latest handle
returned by each poll.

- [Responses](persistence.md#responses-reasoning) can replay encrypted
  reasoning without storage. If older history has only an ID and no
  storage flag, replay by ID requires an explicit `store: true`. Use this
  option only if the original item was stored.
- [Tool results](tools.md#replaying-tool-results) belong to the nearest
  preceding call with their ID. Repair duplicate IDs within a single
  assistant message. Later turns may reuse an ID.
- Supply [raw tool schemas](persistence.md#validation) as JSON objects.
  Remove any extra layer of quoting or base64 encoding before saving.
- With [Anthropic OAuth](providers.md#anthropic-messages), rename client tools
  whose names map to the same canonical spelling.

### Handle provider results

| If your application uses | What to check |
| --- | --- |
| [Chat Completions](streaming.md#chat-completions-finish-reasons) | A visible answer with a stray `tool_calls` finish returns `StopReasonEndTurn`. Inspect actual calls before running tools. Empty tool finishes and incomplete calls return errors. |
| [OpenRouter](streaming.md#chat-completions-finish-reasons) | Handle `StopReasonContentFilter` and `StopReasonMaxTokens` separately. On context overflow, choose a model with a larger context window. Malformed generation still receives transient retry advice. |
| [Image streaming](images.md#streaming-and-cancellation) | Display previews separately from final images. Check for an error even if a completion event arrived. |
| [Embeddings](embeddings.md#batch-processing) | Check the batch error before using vectors. Recovery reuses cached inputs and validates the final count and indexes. |
| [Reasoning](reasoning.md#model-metadata) | Use `SupportsThinkingLevel` to check extended levels. A partial map can coexist with explicit `ThinkingLevels`. |

## Validation status

Validated on 2026-12-13 with `mise run ci` and `mise run go:generate`, with no
generated metadata drift. See [deferred work](../TODO.md) for items outside
this release.
