# Reasoning

Sigma uses "thinking" for provider-neutral reasoning content and exposes
provider-neutral request controls. Provider APIs name this feature differently:
OpenAI calls parts of it reasoning, Anthropic and Bedrock expose thinking, and
Google exposes thinking configuration and thought parts.

## Model Metadata

Check model support before setting reasoning options:

```go
if model.SupportsReasoning() && model.SupportsThinkingLevel(sigma.ThinkingLevelMedium) {
	text, err := client.CompleteText(
		ctx,
		model,
		"Think carefully, then answer briefly.",
		sigma.WithReasoningLevel(sigma.ThinkingLevelMedium),
	)
	_ = text
	_ = err
}
```

Models with `SupportsThinking` support `minimal` through `high` by default.
They also accept `xhigh`, `max`, and custom levels listed in `ThinkingLevels`
or mapped in `ThinkingLevelMap`. A partial map preserves those listed levels.

If the map is empty, a nonempty `ThinkingLevels` list replaces the defaults.
For models without `SupportsThinking`, a nonempty map defines all supported
levels except `off`. Models always accept `off` unless explicitly excluded.
`UnsupportedThinkingLevels` takes precedence over all other settings.

`Model.ProviderThinkingLevel` returns the mapped value for a supported level
or the level name when unmapped. For `off`, it returns an empty string.

## Request Options

Use these root options first:

- `sigma.WithReasoningLevel(level)`
- `sigma.WithThinkingBudgetTokens(tokens)`

Use provider-specific option structs when the provider exposes a stable control
that is not provider-neutral:

- `sigma.WithOpenAIOptions(sigma.OpenAIOptions{ReasoningEffort: ...})`
- `sigma.WithAnthropicOptions(sigma.AnthropicOptions{ThinkingBudgetTokens: ...})`
- `sigma.WithGoogleOptions(sigma.GoogleOptions{ThinkingBudgetTokens: ...})`

Provider packages translate supported controls to their wire formats. OpenAI
Responses, Azure, and Codex requests use effort only and ignore
`WithThinkingBudgetTokens`. An explicit `ThinkingLevelOff` on a reasoning model
sends the model's mapped off effort, or `none` on Responses routes other than
GitHub Copilot; Chat Completions `reasoning_effort` routes send only a mapped off
value. Leaving the level unset keeps the provider's default effort; Responses
reasoning models still request `reasoning.encrypted_content` so that reasoning
can be replayed on the next turn. If a model does not advertise the requested
thinking level, `Client.Stream` returns a local invalid-options error before
dispatch. Turning thinking off on a Google or
Vertex Gemini model whose metadata marks `off` unsupported requests the model's
lowest supported level instead, such as `LOW` for Gemini 3.8 Flash or the minimal
budget for Gemini 2.5 Pro. Anthropic and Bedrock Claude adaptive thinking sends
`xhigh` effort only to Opus 4.7 and later, Sonnet 5, Haiku 5, and Fable 5, or
where metadata maps `xhigh` explicitly; other adaptive models receive `high`.
Bedrock adaptive thinking for those same families, outside GovCloud, also sends
`thinking.block_binding` with `drop_block` and the matching beta, so replayed
signed thinking is dropped rather than rejected after the system prompt or
tools change.

## Streaming Thinking

Thinking can stream independently from text:

```go
thinking := map[int]string{}

for event := range stream.Events() {
	if event.Kind != sigma.EventKindThinkingDelta || event.ContentIndex == nil {
		continue
	}
	thinking[*event.ContentIndex] += event.DeltaText
}
```

## Replaying thinking

Save the entire `ContentBlockThinking`, including signatures, redaction flags,
and provider metadata. Treat these values as sensitive. Record the provider,
API, and model on each assistant turn. [Responses reasoning](persistence.md#responses-reasoning)
and [Chat Completions reasoning](persistence.md#chat-completions-reasoning)
have additional requirements for replaying opaque data.

When the recorded source differs from the target, Sigma drops thinking
blocks and keeps ordinary text and tool calls. Chat Completions routes that
require `reasoning_content` receive an empty field for those turns. The
general history transform treats missing provenance as local to the target,
but this does not establish ownership of provider signatures or reasoning
details. The handoff helpers report dropped blocks as `thinking-dropped`.
`WithHandoffThinkingDelimiters` has no effect.

GPT-6 models on OpenAI Responses and Codex, and other models whose
`OpenAIResponsesCompat.SupportsMidConversationEffort` is set, take the reasoning
level as a `configuration_update` input item instead of `reasoning.effort`,
which stays fixed at `medium`. Each earlier turn of the same model is preceded by
the effort it ran with, recorded as the assistant message's
`ProviderThinkingLevel`, so changing the level mid-conversation keeps the prompt
cache. Codex sends the conversation's first effort as `reasoning.effort` instead
of `medium`, and only later changes as `configuration_update` items, because the
Codex backend can reason less at `medium` with a higher update than at that
effort sent as `reasoning.effort`.

OpenAI Responses, Azure, and Codex can withhold replayed reasoning from the
model: from GPT-6.2 on, reasoning that follows an edit of earlier input, or that
was created under another organization, end user, or model, is removed and
reported. Sigma records those removals on the final message as
`ProviderMetadata["input_transformations"]`, a list of `type`, `id`, `action`,
and `reason` entries. `turn_boundary` removals, which earlier models report for
every previous turn as normal behavior, are left out.

## Display Policy

Sigma does not decide whether thinking should be visible to users. Many
applications hide streamed thinking and only use it for provider continuity,
debugging, or audit views. If you show thinking, keep it separate from final
answer text and make sure persistence rules match your product policy.

## Provider Status

Reasoning support is provider- and model-specific:

- OpenAI Responses has fixture-tested reasoning paths.
- OpenAI Chat Completions-compatible endpoints vary; use
  `OpenAICompletionsCompat` for routers and local models.
- Fireworks Chat Completions maps reasoning levels to `reasoning_effort` and
  thinking budgets to Fireworks' `thinking` object.
- Anthropic, Google, Bedrock, and Mistral have fixture-tested thinking paths.
- Mistral Conversations maps adjustable-reasoning models to
  `completion_args.reasoning_effort` and native Magistral models to
  top-level `prompt_mode`.

See [provider parity](provider-parity.md) for current status.
