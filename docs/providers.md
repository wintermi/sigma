# Providers

Register a provider on the same registry as its models. Start with
`sigma.DefaultRegistry()` for a copy of the built-in catalog or
`sigma.NewRegistry()` for an empty registry. Import and register each adapter
your application needs.

```go
registry := sigma.DefaultRegistry()
if err := openai.RegisterResponses(registry, sigma.ProviderOpenAI); err != nil {
	return err
}
client := sigma.NewClient(sigma.WithRegistry(registry))
model, ok := client.GetModel(sigma.ProviderOpenAI, "gpt-4o-mini")
if !ok {
	return fmt.Errorf("model is missing from the catalog")
}
```

## Matching models to adapters

A registry holds one text adapter per provider ID. Its `API()` method and
`ProviderInfo.TextAPI` report the primary API. An adapter can declare additional
routes at registration with `AdditionalTextAPIs() []sigma.API`.

| Provider | How to select a route |
| --- | --- |
| [GitHub Copilot](#github-copilot) | `githubcopilot.Register` routes Chat Completions, Responses, and Anthropic Messages by model API. |
| [Cloudflare AI Gateway](#cloudflare-ai-gateway) | `cloudflare.RegisterAIGateway` supports the same three APIs. Workers AI uses a separate registration. |
| [OpenCode](#opencode-zen-and-go) | Register models as Chat Completions and select the wire protocol with `ProviderMetadata["opencodeAPI"]`. |
| Single-API adapters | Match the adapter to the model. For example, use `xai.RegisterResponses` for `grok-4.5`. Use separate registries for different adapters sharing one provider ID. |

Pass the registered model or just its provider and ID. Leaving `Model.API`
empty tells the client to load the registered model. If you specify a different
API, or the adapter cannot serve the registered API, streaming and deferred
requests fail with `ErrInvalidOptions` before dispatch. Deferred requests also
require a provider that implements `DeferredTextProvider`.

Built-in models carry their provider's endpoint. A provider package's
`WithBaseURL`, such as `deepseek.WithBaseURL` or `opencode.WithBaseURL`, replaces
that endpoint for every model the provider serves, so a proxy or gateway
receives built-in models' requests and their credentials. A custom
`OpenAICompatibleModel`'s own `BaseURL` and a request's `base_url` provider
option still take precedence.

## Request Flow

`CompleteText` calls `Complete`, which collects a `Stream` into an
`AssistantMessage`. Use `Complete` directly when the model may return tool
calls or thinking blocks. See [streaming](streaming.md) for event handling.

[Images](images.md) and [embeddings](embeddings.md) each have their own
models and adapters. You can register them alongside a text adapter.

## Credentials

Provider adapters receive credentials through `sigma.Options.AuthResolver`.
Application code can provide credentials in four ways:

- `sigma.WithAPIKey("...")` for a single request.
- `sigma.WithAuthResolver(...)` on a client.
- `sigma.WithProviderAuthResolver(provider, ...)` for one provider.
- Environment variables through `sigma.EnvironmentAuthResolver`, which is part
  of the default credential chain.

Use `EnvironmentAuthResolver.EnvVars` to show the ordered environment variables
Sigma would check for a model, or `ConfiguredEnvVars` to show which of those
names are currently set without exposing secret values:

```go
resolver := sigma.EnvironmentAuthResolver{}
names := resolver.EnvVars(model)
configured := resolver.ConfiguredEnvVars(model)
_, _ = names, configured
```

Do not put credentials in `Request`, `ProviderMetadata`, tool arguments, or
persisted JSON. See [Security](security.md) for redaction behavior.

### Resolved request configuration

Resolvers implementing `AuthResolutionResolver` can return an `AuthResolution`
containing credentials and request defaults. Codex SSE and WebSocket requests,
OpenAI images and embeddings, Google and native Vertex text/images/embeddings,
Vertex OpenAI/Anthropic MaaS text, and OpenRouter images apply those defaults
before constructing their endpoint, payload, and headers. Credentials resolve once per request or
connection attempt; retries and SSE fallback have their own attempt lifecycle.
Explicit Codex token providers retain precedence over the general resolver.
Google and OpenRouter image HTTP retries start from the original caller options,
so refreshed auth-derived endpoints and headers replace the previous attempt's
defaults. Google and Vertex text, images, and embeddings, including Vertex MaaS
text routes, follow the same retry behavior. HTTP-client selection remains unchanged; callers still own embedding-cache namespace isolation.

Explicit caller configuration overrides auth-derived defaults. A caller-supplied
`base_url` or `baseURL` blocks auth defaults under either spelling, including
defaults in `AuthResolution.ProviderOptions`; explicit endpoint precedence is
unchanged. Header names merge without regard to case across provider constructors,
model metadata, client defaults, and request options. Later options win and retain
their supplied spelling. Within one map, duplicate case
variants are processed in lexical order, with the last variant winning.
Auth-derived headers fill only absent caller names. Caller maps are copied,
and each adapter retains its existing provider/model/request precedence and final
header suppression.

Codex cached WebSocket connections require matching provider, effective URL,
and final handshake headers for reuse. Changing routing, credentials, or account
headers starts a fresh connection and continuation state. Busy connections remain
owned by their active request, with overlaps using separate connections.
A request falls back to SSE, and the session prefers SSE afterward, only when the
WebSocket connection fails before any output, or when a connection-limit or
missing-continuation error persists after its single retry. Provider errors,
authentication failures, and payload errors are returned without an SSE resend.
OpenAI tool-schema conversion preserves exact JSON numbers. Codex WebSocket
requests and continuation copies retain those values, including integers beyond
the exact range of `float64`; changing a schema invalidates continuation reuse.

`InMemoryCredentialStore` serializes modifications and deletions per provider.
Cancellation or a deadline interrupts a wait for ownership without running the
waiting modifier or deleting credentials. An active modifier retains ownership
until its callback returns and keeps its existing commit behavior, including
persisting a successful refresh rotation. Callbacks must honor their own contexts;
operations for other providers remain independent.

The Codex, Anthropic, GitHub Copilot, Kimi, xAI, and Radius in-memory token
providers serialize credential inspection, refresh, replacement, and persistence
callbacks. A context canceled before or during the ownership wait returns
promptly without starting refresh work or changing credentials. Once a refresh
starts, the refresh request and its persistence callback ignore caller
cancellation and are bounded by a 15-second timeout, because the provider may
already have rotated the refresh token; stored-credential refresh through
`StoredCredentialAuthResolver` follows the same rule. Successful waiters reuse
refreshed credentials under the existing validity rules; callback failure and
credential-rotation semantics are unchanged.

### Request-scoped OAuth lifetime

Long-running streams and tool workflows can require an OAuth credential to
retain a minimum lifetime before dispatch. The request minimum only lengthens a
provider's existing refresh window; omitting it, or setting it to zero, keeps
the current refresh timing. Credentials without a known expiry are unchanged.

```go
client := sigma.NewClient(
	sigma.WithCredentialStore(store),
	sigma.WithStoredProviderAuth(),
	sigma.WithDefaultOptions(
		sigma.WithOAuthMinimumValidity(5*time.Minute),
	),
)

_, _ = client.Complete(ctx, model, request,
	sigma.WithOAuthMinimumValidity(30*time.Minute),
)
_, _ = client.GenerateImages(ctx, imageModel, imageRequest,
	sigma.WithImageOAuthMinimumValidity(15*time.Minute),
)
_, _ = client.Embed(ctx, embeddingModel, embeddingRequest,
	sigma.WithEmbeddingOAuthMinimumValidity(10*time.Minute),
)
```

Stored OAuth credentials use the registered provider refresh function and
persist the rotation through the caller-supplied credential store. Sigma's
built-in Anthropic, OpenAI Codex, GitHub Copilot, Kimi Coding, Radius, and xAI
in-memory OAuth token providers honor the same option and continue reporting
rotations through their existing callbacks. Negative durations fail locally
before provider dispatch. If a refreshed token still expires within an explicit
minimum, the rotation is persisted and the request fails with an error wrapping
`ErrCredentialUnavailable` rather than dispatching a shorter-lived token; choose
a minimum within the provider's token lifetime. A stored OAuth credential owns
its provider: when its refresh or token derivation fails, the request fails
instead of falling back to environment API keys or default provider callbacks.

## Setup Snippets

Each snippet shows an independent registration. When starting with an empty
registry, also [register your model](custom-models.md) before calling it.

### OpenAI Chat Completions

```go
registry := sigma.NewRegistry()
if err := openai.Register(registry, sigma.ProviderOpenAI); err != nil {
	return err
}
```

Use `OPENAI_API_KEY` for OpenAI. This adapter serves `APIOpenAICompletions`
models, including [compatible routers and local endpoints](custom-models.md).
Preserve the provider, API, and model on assistant messages to
[replay reasoning details](persistence.md#chat-completions-reasoning).

### OpenAI Responses

```go
registry := sigma.DefaultRegistry()
if err := openai.RegisterResponses(registry, sigma.ProviderOpenAI); err != nil {
	return err
}
```

Use `OPENAI_API_KEY` and an `APIOpenAIResponses` model. Responses supports
streaming, reasoning summaries, tool calls, image input, and usage reporting.
For background work on direct OpenAI, see
[deferred requests](streaming.md#deferred-requests) and the
[reasoning replay rules](persistence.md#responses-reasoning).

Sigma retains cache reads and writes in raw usage and deducts them from
ordinary input tokens, with a minimum of zero. Provider totals stay intact.
The same accounting applies to Azure, Codex, and deferred results.

### Azure OpenAI Responses

```go
registry := sigma.NewRegistry()
_ = azure.Register(registry)
```

Environment: `AZURE_OPENAI_API_KEY` for API-key auth. Microsoft Entra auth uses
`azure.WithTokenCredential` with a caller-supplied token source.
`AZURE_OPENAI_BASE_URL`, or `AZURE_OPENAI_RESOURCE_NAME` for
`https://<name>.openai.azure.com`, supplies the endpoint when model metadata, the
provider, and the request name none, and `AZURE_OPENAI_API_VERSION` supplies a
missing API version. `AZURE_OPENAI_DEPLOYMENT_NAME_MAP`, a list of
`model=deployment` pairs separated by commas, replaces a named model's
deployment. Request options still take precedence.

Generated models use `ProviderAzureOpenAIResponses`. Model metadata should
include `AzureOpenAIResponsesConfig`, or requests should
set endpoint, deployment, API version, and credential source with the Azure
option helpers. Use `openai.RegisterAzureResponses` when registering a custom
provider ID instead of the built-in Azure OpenAI Responses provider ID.
Requests use Azure's `/openai/v1/responses` path, whose `api-version` accepts
`v1` (the generated default) or `preview`; dated versions such as
`2025-04-01-preview` belong to the legacy route.

### OpenAI-Compatible Sampling Parameters

OpenAI-compatible Chat Completions, Responses, and Azure Responses requests can
send provider-supported sampling fields without adding them to Sigma's
provider-neutral option surface:

```go
sampling := sigma.WithOpenAIOptions(sigma.OpenAIOptions{
	SamplingParameters: map[string]any{
		"top_p": 0.95,
		"top_k": 40,
		"seed":  0,
	},
})
```

Sampling parameters are applied after typed request fields, so they can
override values such as `temperature`. Provider `extra_body` values are applied
after sampling parameters and retain final precedence. Sigma does not validate
arbitrary parameter names or values; the upstream provider owns that contract.
Non-empty sampling parameters are rejected for Codex Responses and non-OpenAI
APIs.

### OpenAI Codex Responses

```go
registry := sigma.NewRegistry()
_ = openai.RegisterCodexResponses(registry, sigma.ProviderOpenAICodex)
```

Generated Codex models use `ProviderOpenAICodex`. Codex Responses accepts OAuth
credentials through `openai.WithCodexResponsesOAuthTokenProvider` or the general
auth resolver, including stored provider auth. An explicit token provider takes
precedence. Use
`openai.LoginOpenAICodexBrowser`, `openai.LoginOpenAICodexDeviceCode`,
`openai.RefreshOpenAICodexToken`, and `openai.NewCodexOAuthTokenProvider` for
stdlib-only login and refresh. Codex browser login listens on port 1455, which
the Codex CLI also uses; when that port is taken and `OnManualCode` is set, login
completes with the pasted redirect URL or code.

Store-backed applications can persist a login result through a caller-owned
credential store and let Sigma's stored-auth resolver handle refresh
serialization:

```go
store := sigma.NewInMemoryCredentialStore()
credentials, _ := openai.LoginOpenAICodexDeviceCode(ctx, openai.CodexDeviceCodeLoginOptions{})
_, _ = openai.StoreCodexOAuthCredentials(ctx, store, sigma.ProviderOpenAICodex, credentials)
_ = openai.RegisterCodexProviderAuth(registry, sigma.ProviderOpenAICodex, openai.CodexOAuthTokenProviderOptions{})
client := sigma.NewClient(sigma.WithRegistry(registry), sigma.WithCredentialStore(store), sigma.WithStoredProviderAuth())
```

Concrete disk, keychain, or encrypted credential storage remains caller-owned.
Codex image input should use HTTPS image URLs; ChatGPT Codex rejects base64
image payloads.

Codex WebSocket proxy exclusions accept bare parent domains, leading-dot and
`*.` forms for roots and descendants, and `*` anywhere in a `NO_PROXY` list.
Matching respects DNS-label boundaries and optional ports; IPv4 and IPv6
literals match exact addresses, including bracketed IPv6 with a port. Invalid
entries and CIDR ranges do not match. Proxy-variable precedence and SSE fallback
are unchanged.

### GitHub Copilot

```go
registry := sigma.DefaultRegistry()
if err := githubcopilot.Register(registry); err != nil {
	log.Fatal(err)
}
client := sigma.NewClient(sigma.WithRegistry(registry))
```

Environment: `COPILOT_GITHUB_TOKEN`.

`githubcopilot.Register` and `RegisterDefault` route each model to Chat
Completions, Responses or Anthropic Messages using its registered API.
One client can use all three routes. An explicit `WithBaseURL`, HTTP client
or header configuration applies to all three. To restrict a registry to one
route, use `RegisterResponses`, `RegisterAnthropic` or register `NewProvider`
directly for Chat Completions.

The wrapper applies the Copilot base URL, the
Copilot dynamic initiator/intent/vision headers, static model headers from
metadata, and bearer-token auth. Stored Copilot OAuth credentials and
`GitHubCopilotOAuthTokenProvider` route business, enterprise, and data-residency
accounts to the host in the token's `proxy-ep` field instead of the individual
endpoint; an explicit request `base_url` provider option still wins. Because the
token is sent to that host, only hosts under `githubcopilot.com`, `ghe.com`, or
the configured enterprise domain are used; any other `proxy-ep` value falls back
to the enterprise or individual endpoint.

The catalog keeps `claude-opus-4.8` and `claude-sonnet-4.6` because Copilot
still serves them on annual Copilot Pro and Pro+ plans. GitHub has retired them
for other plans, where requests for them fail.

### Cloudflare AI Gateway

```go
registry := sigma.DefaultRegistry()
if err := cloudflare.RegisterAIGateway(registry); err != nil {
	log.Fatal(err)
}
client := sigma.NewClient(sigma.WithRegistry(registry))
```

Environment: `CLOUDFLARE_API_KEY`, `CLOUDFLARE_ACCOUNT_ID`, and
`CLOUDFLARE_GATEWAY_ID`.

`cloudflare.RegisterAIGateway` and `RegisterDefaultAIGateway` route each model
to Chat Completions, Responses or Anthropic Messages using its registered API.
The wrapper resolves account and gateway placeholders in the model's endpoint
and sends API keys with Cloudflare's `cf-aig-authorization` header. An explicit
`WithBaseURL` replaces the catalog endpoint for all three routes.

Use `RegisterAIGatewayResponses` or `RegisterAIGatewayAnthropic` to restrict a
registry to one of those protocols. For Chat Completions alone, register
`NewAIGatewayProvider` directly.

Direct Cloudflare Workers AI Chat Completions routes use the same package with
normal bearer-token auth:

```go
registry := sigma.DefaultRegistry()
_ = cloudflare.RegisterWorkersAI(registry)
client := sigma.NewClient(sigma.WithRegistry(registry))
```

Environment: `CLOUDFLARE_API_KEY` and `CLOUDFLARE_ACCOUNT_ID`.

Use `cloudflare.WithWorkersAIAccountID` for request-scoped account placeholder
resolution when the process environment should not provide the account ID.

### Vercel AI Gateway

```go
registry := sigma.DefaultRegistry()
_ = vercel.Register(registry)
client := sigma.NewClient(sigma.WithRegistry(registry))
```

Environment: `AI_GATEWAY_API_KEY`.

The Vercel AI Gateway wrapper uses Sigma's shared Anthropic-compatible Messages
adapter with the direct Vercel AI Gateway base URL. Built-in metadata is
available under `ProviderVercelAIGateway` for curated gateway text routes,
including adaptive thinking and temperature compatibility metadata where
required by the route.

### Hugging Face Router

```go
registry := sigma.DefaultRegistry()
_ = huggingface.Register(registry)
client := sigma.NewClient(sigma.WithRegistry(registry))
```

Environment: `HF_TOKEN`.

`provider/huggingface` is a thin wrapper over Sigma's shared
OpenAI-compatible Chat Completions adapter with the Hugging Face Router base
URL. Built-in metadata is intentionally focused on a small reviewed set of
router text routes; broad router catalog expansion stays in the reviewed
catalog workflow.

### Anthropic Messages

```go
registry := sigma.NewRegistry()
_ = anthropic.Register(registry, sigma.ProviderAnthropic)
```

Environment: `ANTHROPIC_AUTH_TOKEN` (sent as a bearer token), then
`ANTHROPIC_OAUTH_TOKEN`, then `ANTHROPIC_API_KEY`.

For Claude Pro/Max OAuth, use `anthropic.LoginAnthropicBrowser`,
`anthropic.RefreshAnthropicToken`, and `anthropic.NewAnthropicOAuthTokenProvider`.
Your application stores the credentials. Browser login tries
`http://localhost:53692/callback`, then a free loopback port. If neither is
available, use `OnManualCode` to complete login.

With an Anthropic OAuth token, the adapter sends the required identity headers
and system block. Known client tool names use canonical casing in declarations
and forced tool choices. For example, `read` becomes `Read` on the wire and
returns as `read` in streamed calls. Avoid declaring both spellings as client
tools. Sigma rejects ambiguous names before dispatch. Provider-defined tools
keep their declared names, including in typed and raw `tool_choice` options.

Message threads (beta) are opt-in: set
`AnthropicMessagesCompat.SupportsMessageThreads` on a model to have Anthropic
keep the conversation on the server. With a session ID and caching, the first
request creates a thread, and each later request whose earlier messages, system
prompt, tools, and request settings are unchanged continues it, sending only the
new messages. Any change starts a new thread. A rejected continuation is resent
as a new thread, and an endpoint that does not support threads gets the full
request and threads stay off for that session. Set the `disable_continuation`
provider option to `true` for requests that must not continue or replace the
session's thread, such as cache warming, and call
`sigma.CleanupSessionResources` when a session ends to release its thread
state. Gateways that drop the `thread` field would lose the conversation, so
enable this only for endpoints that support it.

This adapter also handles Anthropic-compatible endpoints used by some Kimi,
Fireworks, and Xiaomi routes. Compatibility varies by endpoint; check
[provider parity](provider-parity.md).

Server-tool invocation counts, such as `web_search_requests`, remain in
`Usage.Raw.server_tool_use`; they are not token counts and do not contribute to
`Usage.ToolUseInputTokens` or total tokens. Raw usage accumulates supplied fields
across streaming updates, retaining earlier metadata when later updates omit it.
Explicit zero or null values replace earlier raw values, and nested objects merge
by supplied key. Previously emitted usage snapshots remain unchanged.

### Kimi and Kimi Coding

```go
registry := sigma.DefaultRegistry()
_ = kimi.Register(registry)
_ = kimi.RegisterCoding(registry)
client := sigma.NewClient(sigma.WithRegistry(registry))
```

Environment: `KIMI_API_KEY`.

The Kimi wrappers use Sigma's shared Anthropic-compatible Messages adapter with
the Kimi endpoint base URL and Kimi CLI request header defaults. Built-in
metadata is available under `ProviderKimi` for the canonical `kimi-for-coding`
route. `ProviderKimiCoding` carries the expanded coding model family with
`k3`, `k3-256k`, `k3.1-pro`, `k3.1-pro-highspeed`, `kimi-for-coding`, and
`kimi-for-coding-highspeed`,
including adaptive thinking, session-affinity, tool-use, and image-input
metadata where supported by the model. K3 supports `low`, `high`, and `max`
adaptive-thinking efforts.

Kimi Coding subscriptions can authenticate with device-code OAuth instead of
an API key. Use `kimi.LoginKimiCodingDeviceCode`,
`kimi.RefreshKimiCodingToken`, and `kimi.NewKimiCodingOAuthTokenProvider` for
login, refresh, and request-time token resolution. Register
`kimi.RegisterAuth` when resolving a caller-owned stored credential. OAuth
registration is opt-in, `KIMI_API_KEY` remains the API-key fallback, and token
persistence remains owned by the application.

```go
credentials, _ := kimi.LoginKimiCodingDeviceCode(ctx, kimi.KimiCodingDeviceCodeLoginOptions{
	OnDeviceCode: func(info kimi.KimiCodingDeviceCodeInfo) {
		// Show info.UserCode and info.VerificationURI to the user.
	},
})
auth := kimi.NewKimiCodingOAuthTokenProvider(credentials, kimi.KimiCodingOAuthTokenProviderOptions{})
client := sigma.NewClient(
	sigma.WithRegistry(registry),
	sigma.WithDefaultOptions(sigma.WithProviderAuthResolver(sigma.ProviderKimiCoding, auth)),
)
```

### Fireworks AI

```go
registry := sigma.DefaultRegistry()
_ = fireworks.Register(registry)
_ = fireworks.RegisterAnthropic(registry)
client := sigma.NewClient(sigma.WithRegistry(registry))
```

Environment: `FIREWORKS_API_KEY`.

Choose the provider that matches the model's API. Use the full model or router
ID, including the `accounts/fireworks/models/` or `accounts/fireworks/routers/`
prefix. The catalog excludes Spot routes.

- `fireworks.Register` serves GLM 5.3 and Kimi K3 and K3.1 Pro through Chat
  Completions. Routers include GLM Flex, US variants of both families, and
  `accounts/fireworks/routers/kimi-k3p1-pro-ultrafast`. Use
  `sigma.WithReasoningLevel` for `reasoning_effort`.
- `fireworks.RegisterAnthropic` serves DeepSeek, Ember, HY4, Inkling, Kimi
  aliases, MiniMax, Muse, Nemotron, Qwen, and Ultramarine through Messages. Select
  `sigma.ProviderFireworksAnthropic` for `accounts/fireworks/models/qwen4-max`
  or `accounts/fireworks/routers/deepseek-v4p1-flash-1017-flex`.

Fireworks lists [Nemotron 3 Ultra NVFP4](https://fireworks.ai/models/fireworks/nemotron-3-ultra-nvfp4)
for on-demand deployment only. [Register a copy](custom-models.md) of the
catalog entry with the model ID supplied for your deployment. Check its billing terms
before using the catalog's token rates for estimates.

### Baseten

```go
registry := sigma.DefaultRegistry()
_ = baseten.Register(registry)
client := sigma.NewClient(sigma.WithRegistry(registry))
```

Environment: `BASETEN_API_KEY`.

The Baseten wrapper uses Sigma's shared OpenAI-compatible Chat Completions
adapter with the direct model API base URL. `zai-org/GLM-5.2` accepts text and
image input and maps off, high, and max to a thinking toggle and reasoning
effort. `openai/gpt-oss-120b` accepts text input and sends `reasoning_effort`
without a separate thinking toggle. Both models support tools.

### NVIDIA NIM

```go
registry := sigma.DefaultRegistry()
_ = nvidia.Register(registry)
_ = nvidia.RegisterEmbeddings(registry)
client := sigma.NewClient(sigma.WithRegistry(registry))
```

Environment: `NVIDIA_API_KEY`.

The NVIDIA NIM wrapper uses Sigma's shared OpenAI-compatible Chat Completions
and Embeddings adapters with the direct NIM base URL. Built-in text metadata is
available under `ProviderNVIDIA`, and built-in embedding metadata includes
`nvidia/nv-embedqa-e5-v5`. The embedding wrapper maps
`sigma.EmbeddingInputTypeQuery` to NVIDIA `input_type: "query"` and
`sigma.EmbeddingInputTypeDocument` to `input_type: "passage"` unless callers
set `EmbeddingRequest.ProviderMetadata["input_type"]` explicitly.

### Moonshot AI

```go
registry := sigma.DefaultRegistry()
_ = moonshot.Register(registry)
_ = moonshot.RegisterCN(registry)
client := sigma.NewClient(sigma.WithRegistry(registry))
```

Environment: `MOONSHOT_API_KEY`.

The Moonshot wrappers use Sigma's shared OpenAI-compatible Chat Completions
adapter with direct Moonshot AI and Moonshot AI CN base URL defaults. Built-in
metadata includes direct Kimi K2 and K3 rows such as `kimi-k2.7-code`,
`kimi-k2.7-code-highspeed`, `kimi-k3`, and `kimi-k3.1-pro`, including image
input, tool use, DeepSeek-style thinking controls, streaming usage, and K2.7
compatibility metadata that omits explicit disabled-thinking payloads by
default.

### Qwen Token Plan

```go
registry := sigma.DefaultRegistry()
_ = qwen.Register(registry)
_ = qwen.RegisterIndividual(registry)
_ = qwen.RegisterCN(registry)
_ = qwen.RegisterIndividualCN(registry)
client := sigma.NewClient(sigma.WithRegistry(registry))
```

Environment: `QWEN_TOKEN_PLAN_TEAM_API_KEY` for `ProviderQwenTokenPlan`,
`QWEN_TOKEN_PLAN_INDIVIDUAL_API_KEY` for `ProviderQwenTokenPlanIndividual`, and
`QWEN_TOKEN_PLAN_TEAM_CN_API_KEY` for `ProviderQwenTokenPlanCN`, and
`QWEN_TOKEN_PLAN_INDIVIDUAL_CN_API_KEY` for `ProviderQwenTokenPlanIndividualCN`. Each falls back
to the regional variable the plans used to share, `QWEN_TOKEN_PLAN_API_KEY` or
`QWEN_TOKEN_PLAN_CN_API_KEY`. Requests go to the QwenCloud
(`token-plan.maas.qwencloudapi.com`) and Qianwen AI Platform
(`token-plan.maas.qianwenaiapi.com`) gateways; the former
`*.maas.aliyuncs.com` hosts reach the same gateways.

The Qwen Token Plan wrappers use Sigma's shared OpenAI-compatible Chat
Completions adapter with Team and Individual plans on the international and
China endpoints. Both plans include DeepSeek V4, GLM-5.2 and 5.3, and selected
Qwen models through Qwen4 Max. Team also includes GLM-5.4, Kimi K2.6,
Kimi K2.7 Code, and Kimi K3.1 Pro. Check the model on the selected plan for
input types, tool support, and token limits.

On Qwen3.8 Max and Flash, `ThinkingLevelOff` disables thinking with
`enable_thinking: false`. On Qwen3.6 Flash and Plus and Qwen3.7 Max and
Plus, an enabled reasoning level and `WithThinkingBudgetTokens` set
`thinking_budget` within the output limit. Models that send
`reasoning_effort` omit the budget field.

### Xiaomi MiMo

```go
registry := sigma.DefaultRegistry()
_ = xiaomi.Register(registry)
_ = xiaomi.RegisterTokenPlanAMS(registry)
client := sigma.NewClient(sigma.WithRegistry(registry))
```

Environment: `XIAOMI_API_KEY` for `ProviderXiaomi`,
`XIAOMI_TOKEN_PLAN_CN_API_KEY` for `ProviderXiaomiTokenPlanCN`,
`XIAOMI_TOKEN_PLAN_AMS_API_KEY` for `ProviderXiaomiTokenPlanAMS`, and
`XIAOMI_TOKEN_PLAN_SGP_API_KEY` for `ProviderXiaomiTokenPlanSGP`.

The Xiaomi wrapper uses Sigma's shared OpenAI-compatible Chat Completions
adapter for the API-billing and regional token-plan `/v1` routes. Built-in
metadata includes `mimo-v2.6-flash`, `mimo-v2.6-pro`, and
`mimo-v2.6-pro-ultraspeed` for API billing and all three token-plan regions.
All three models accept text and image input. Use `RegisterTokenPlanCN`,
`RegisterTokenPlanAMS`, or `RegisterTokenPlanSGP` for the respective region.
MiMo documents only a thinking on/off toggle, so these models accept the `off`
and `high` reasoning levels and send `thinking.type` without
`reasoning_effort`.

### Google Generative AI

```go
registry := sigma.NewRegistry()
_ = google.Register(registry, sigma.ProviderGoogle)
```

Environment: `GOOGLE_API_KEY`, `GOOGLE_CLOUD_API_KEY`, or `GEMINI_API_KEY`, checked in that order.

The Gemini API adapter supports text, image input, streaming, tools, thinking
metadata, and usage in fixture-tested paths.

### Google Vertex AI

The generated catalog includes 13 native Gemini text models, three Gemini image
models, and one embedding model under `google-vertex`. Separate registrations
provide 14 Claude models under `google-vertex-anthropic` and seven
OpenAI-compatible MaaS models under `google-vertex-openai`, including Llama,
GPT-OSS, Grok, and GLM. Use `anthropic.RegisterVertex` or `openai.RegisterVertex`
for those text routes; native text registration does not register MaaS adapters.
Catalog presence does not guarantee account access or availability in every
region. In particular, select `global` for GLM-5.2.

Gemini Pro rows include long-context cost tiers, while newer Claude rows use
flat global endpoint estimates. Regional Claude prices can differ. See
[Vertex pricing](https://cloud.google.com/gemini-enterprise-agent-platform/generative-ai/pricing)
and [model lifecycle dates](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/model-versions).
Deprecated entries remain selectable until their scheduled retirement; Sigma
does not automatically migrate a caller to another model.

GPT-OSS supports named reasoning effort. Grok and GLM MaaS models preserve
provider-default reasoning and reject named levels locally. GLM's Vertex-specific
`chat_template_kwargs.enable_thinking` switch can be supplied explicitly through
provider `extra_body`; the direct Z.ai `thinking` shape does not apply. See
[Vertex thinking controls](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/maas/capabilities/thinking).

```go
registry := sigma.NewRegistry()
_ = google.RegisterVertex(registry, sigma.ProviderGoogleVertex,
	google.WithVertexConfig(google.VertexConfig{
		ProjectID: "my-project",
		Location:  "us-central1",
	}),
)
```

Applications commonly resolve routing from `GOOGLE_CLOUD_PROJECT` and
`GOOGLE_CLOUD_LOCATION` or `GOOGLE_CLOUD_REGION`, then pass it through
`VertexConfig` or provider options. API-key auth reads `GOOGLE_CLOUD_API_KEY`;
`GOOGLE_API_KEY`, the Gemini API key, is not read for Vertex. ADC/OAuth auth
should be supplied with `google.WithVertexTokenProvider`. Native Gemini text requests that use an API
key without a project use Vertex express mode, which routes to
`https://aiplatform.googleapis.com/v1/publishers/google/models/{model}`.
Gemini image requests use express mode the same way. Express mode serves only
Gemini models, so Imagen and embedding requests still require a project.
OAuth credentials still require a project and location.

Rich auth resolutions can also supply missing routing, headers, and provider
options. Each attempt resolves before endpoint and payload construction, with
caller options taking precedence. The requested credential mode selects the
credential source, and the merged mode validates the selected credential without
a second resolution. Token mode with a configured token provider bypasses the
general resolver; automatic mode retains its unavailable/placeholder-key fallback.
These rules also apply to native image/embedding and OpenAI/Anthropic MaaS routes.

### Mistral Conversations

```go
registry := sigma.NewRegistry()
_ = mistral.Register(registry, sigma.ProviderMistral)
```

Environment: `MISTRAL_API_KEY`.

The current adapter covers streaming text, streamed thinking chunks, function
tools, request-scoped `x-affinity` session reuse through `sigma.WithSessionID`,
base64 image input, image-bearing tool results, and replay of cross-provider
tool-call IDs. URL/file image references, built-in connectors, append, and
restart are not implemented. Requests send `store: false`, because sigma resends
the full history each turn and the Conversations API otherwise keeps every
conversation server-side; set the `store` provider option to `true` to keep
them.

### Amazon Bedrock Converse Stream

```go
registry := sigma.NewRegistry()
_ = bedrock.Register(registry, sigma.ProviderAmazonBedrock,
	bedrock.WithRegion("us-east-1"),
)
```

The Bedrock adapter uses stdlib HTTP, SigV4 signing, and EventStream parsing; it
does not import the AWS SDK. Configure the region with `bedrock.WithRegion` or
provider options; if neither is set and the model ID sent is a Bedrock ARN, such
as an inference profile, provisioned, or imported model ARN, the ARN's region is
used; otherwise it falls back to `AWS_REGION`, then `AWS_DEFAULT_REGION`, then
the region an explicit Bedrock endpoint or an `eu.` inference profile ID names,
and then the `region` of the `AWS_PROFILE` profile (or `default`) in the shared
config file. Bedrock first accepts a request-scoped bearer token, then
uses the configured credential source. The default `CredentialSourceAuto`
source uses request-scoped static credentials when they are set, as a request
API key wins over the client's resolver; otherwise it tries the auth resolver
before the built-in default chain, and resolver failures other than
unavailable credentials stop resolution. Bedrock models name
`AWS_BEARER_TOKEN_BEDROCK` as their environment API key, so the resolver's
environment layer reads it. The default chain
checks request-scoped static credentials,
`AWS_BEARER_TOKEN_BEDROCK`, static AWS environment credentials
(`AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, and optional `AWS_SESSION_TOKEN`),
shared profiles, ECS credentials, web identity, and IMDS, in that order.
Unless a custom HTTP client is configured, ECS and IMDS requests connect
directly and ignore `HTTP_PROXY`, so metadata tokens and credentials never pass
through a proxy.
A configured ECS or web
identity source reports fetch failures instead of falling through to IMDS.
As in the AWS SDKs, `AWS_CONTAINER_CREDENTIALS_FULL_URI` may use HTTPS to any
host, but plain HTTP only to loopback or the ECS and EKS container credential
addresses.

Shared profile lookup uses `AWS_PROFILE` (or `default`). When `AWS_PROFILE` is
set explicitly, the static AWS environment credentials are not used: a profile
with static keys supplies them. A profile that gets its credentials from SSO, a
`credential_process`, or an assumed role (`role_arn`, `source_profile`,
`credential_source`, or `web_identity_token_file`) reports unavailable
credentials naming that setting, because sigma does not resolve those sources
and any other source would sign as a different identity; use an auth resolver
or request static credentials for such profiles. A profile that names no
credential source continues to the container, web identity, and instance
sources, as in the AWS SDKs.
`AWS_SHARED_CREDENTIALS_FILE` and `AWS_CONFIG_FILE` each replace their respective
home-directory default; the effective credentials file is checked before the
effective config file. Missing files or profiles continue to remaining sources,
without consulting an overridden default file.

Profile and metadata-service credentials are cached against the credential
environment: credentials without an expiry are cached for 15 minutes, and
expiring credentials are cached until five minutes before expiry. A subsequent
request resolves them again. When the instance metadata service gives no
credentials, it is skipped for one minute for the same credential environment,
so hosts outside EC2 do not wait for its timeouts on every request. The cache
key includes each shared credential and config file's modification time and
size, so edits to a profile file apply on the next request. Environment
and request-scoped static credentials are checked before the cache.

Use `bedrock.WithCredentialSource(bedrock.CredentialSourceAuthResolver)` and an
explicit resolver to avoid built-in file and metadata-service discovery.
AWS SDK integration and SSO remain unsupported. OAuth persistence remains
caller-owned.

Tests can inject `ConverseStreamClient` and `CredentialDetector` fakes, or use
`bedrock.WithEndpoint` with an `httptest.Server`.

Use `sigma.WithBedrockOptions` for Bedrock-specific request controls such as
tool choice, thinking display, interleaved thinking, stop sequences, top-p,
request metadata, additional model request fields, and response field paths.
Request headers from `sigma.WithHeader` and `sigma.WithHeaders` are applied
before SigV4 signing; `authorization`, `host`, and `x-amz-*` headers remain
owned by the adapter.

Claude requests without `MaxTokens` send the model's output limit as
`inferenceConfig.maxTokens`; Bedrock otherwise caps Claude output at 4,096
tokens. Other model families keep Bedrock's default.

Manual Claude thinking reserves 1,024 tokens for output within the effective
`MaxTokens` cap and clamps the thinking budget to the remaining space. If fewer
than 1,024 thinking tokens fit, thinking is disabled. With no supplied cap,
enabled manual thinking sends the model's output limit, falling back to 1,024.
Interleaved thinking with tools in the final request may exceed the output cap;
its thinking budget must still be at least 1,024. Adaptive-thinking Claude
models ignore a positive `ThinkingBudgetTokens` and use adaptive thinking with
the reasoning level's effort; a zero or negative budget disables thinking.
Adaptive thinking and non-Claude reasoning retain their existing controls, except that OpenAI models take a
reasoning effort instead of a thinking budget: gpt-oss receives a flat
`reasoning_effort` limited to low through high, other GPT models a nested
`reasoning.effort`, and `minimal` is sent as low. Generated Bedrock gpt-oss and
GPT-5.x rows advertise reasoning; GPT-5.x rows also accept `xhigh`.

Replayed non-Claude reasoning omits signatures. Claude thinking without a valid
nonblank signature is sent as ordinary text; signed and redacted blocks retain
their existing replay behavior. These conversions do not alter stored histories.

Bedrock usage retains the one-hour cache-write subset from `cacheDetails` in
`Usage.LongCacheWriteInputTokens`, so long-retention writes use the existing
long-duration cost formula. Total cache writes and raw usage remain available;
missing duration details do not infer a one-hour subset. Custom Converse clients
can populate `ConverseUsage.LongCacheWriteInputTokens` directly.

### OpenRouter Chat Completions

```go
registry := sigma.NewRegistry()
_ = openrouter.Register(registry)
```

Environment: `OPENROUTER_API_KEY`.

OpenRouter text generation uses the shared OpenAI-compatible Chat Completions
adapter with OpenRouter base URL defaults, generated model metadata, prompt
cache markers, nested reasoning requests, and request-scoped routing options.
For Anthropic-routed models, the final conversation cache marker advances to
the latest non-empty tool result after a tool call; empty results are skipped,
and the system-prompt and final tool-definition markers remain bounded.

### OpenRouter Images

```go
registry := sigma.NewRegistry()
_ = openrouter.RegisterImages(registry)
```

Environment: `OPENROUTER_API_KEY`.

OpenRouter image generation is non-streaming and uses image-capable Chat
Completions responses. OpenAI Images uses the dedicated OpenAI Images adapter
for generation, edits, variations, and streaming partial image events.

### OpenCode Zen and Go

OpenCode serves each protocol from its own endpoint under
`https://opencode.ai/inference` (`/inference/go` for OpenCode Go):
`/openai/v1` for Chat Completions and Responses, `/anthropic/v1` for Anthropic
Messages, and `/google/v1beta` for Gemini. Built-in models carry the endpoint for
the protocol they are routed through. `opencode.WithBaseURL` with a URL in that
layout derives the sibling endpoints; any other URL, such as a proxy, is used for
every protocol.

For custom models, set `Model.API` to `sigma.APIOpenAICompletions` to
match the OpenCode adapter. Set `ProviderMetadata["opencodeAPI"]` to the
wire protocol as a **string**. For example, this registration sends requests
through Anthropic Messages.

```go
registry := sigma.NewRegistry()
if err := opencode.RegisterZen(registry); err != nil {
	return err
}
model := sigma.Model{
	ID:              "claude-opus-4-7",
	Provider:        sigma.ProviderOpenCode,
	API:             sigma.APIOpenAICompletions,
	SupportedInputs: []sigma.ContentBlockType{sigma.ContentBlockText},
	ProviderMetadata: map[string]any{
		"opencodeAPI": string(sigma.APIAnthropicMessages),
	},
}
if err := registry.RegisterModel(model); err != nil {
	return err
}
client := sigma.NewClient(sigma.WithRegistry(registry))
```

For Responses or Google Generative AI, use `string(sigma.APIOpenAIResponses)`
or `string(sigma.APIGoogleGenerativeAI)`. Omit the metadata key for Chat
Completions. Pass the registered model to the client, or pass only its provider
and ID so the client loads the routing metadata. `WithMetadataOnly` defers the
adapter compatibility check until dispatch.

The OpenCode wrapper maps `sigma.WithSessionID(conversationID)` to
`x-opencode-session` across Chat Completions, Responses, Anthropic Messages,
and Google Generative AI routes. Use a stable ID within a conversation and a
distinct ID for each new conversation. OpenCode Go requires this header for
routing and prompt-cache affinity.

Session routing remains enabled when `CacheRetentionNone` is selected.
Explicit provider, model, and request session headers keep their normal
precedence, and `WithSuppressedHeader` can remove the final header. The wrapper
does not generate IDs when callers omit `WithSessionID`.

## Provider Options

Use root options for common behavior:

- `sigma.WithTimeout`
- `sigma.WithMaxRetries`
- `sigma.WithMaxRetryDelay`
- `sigma.WithHeader` and `sigma.WithHeaders`
- `sigma.WithSessionID`
- `sigma.WithProviderOption` and `sigma.WithProviderOptions`

Provider-specific helper functions are thin wrappers over `ProviderOptions`.
Prefer helpers when they exist because they document the expected key names.

## Current Coverage

The authoritative implementation status is the
[provider parity matrix](provider-parity.md). Do not assume a provider ID is
runnable just because metadata exists.
