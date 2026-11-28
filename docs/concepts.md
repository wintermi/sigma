# Core concepts

This guide introduces the main `sigma` concepts and how they fit together:
models and providers, requests, streaming, tools, images, reasoning, errors,
and persistence. Each section links to the detailed guide for that area.

`sigma` follows Go conventions throughout:

- `context.Context` controls cancellation and deadlines.
- Plain structs and explicit `error` returns describe results and failures.
- Tool parameters are JSON Schema-compatible values.
- Provider implementations are registered through a `Registry`; model metadata
  alone is not enough to make a request runnable.

See also the runnable [examples](../examples/README.md), the
[provider parity matrix](provider-parity.md), and the
[capability map](capability-map.md).

Code snippets are short fragments unless they include a `package main`
declaration. For complete runnable programs, use the linked examples.

## Concept map

| Concept | `sigma` API | Notes |
| --- | --- | --- |
| Conversation | `sigma.Request` plus your persisted `[]sigma.Message` | `Request` carries `SystemPrompt`, `Messages`, and `Tools`. Persist messages explicitly, or JSON-serialize `Request` with `MarshalRequest`. |
| Tool | `sigma.Tool` | `InputSchema` is a `sigma.Schema` or any JSON-marshable object. |
| Providers | `client.Registry().ListProviders()` | Provider entries show text, image, and embedding API registrations. |
| Model lookup | `sigma.GetModel(provider, id)` or `client.GetModel(provider, id)` | Returns `(sigma.Model, bool)`. |
| Model listing | `sigma.Models(filters...)` or `client.Models(filters...)` | Each filter is a `sigma.ModelFilter`, a `func(sigma.Model) bool` that keeps the models it accepts. |
| Image input support | `model.SupportsImages()` or `model.SupportsInput(sigma.ContentBlockImage)` | Models with no explicit input metadata are treated as text-only. |
| Reasoning support | `model.SupportsReasoning()` | `ThinkingLevels` and `ThinkingLevelMap` expose finer metadata. |
| Streaming | `client.Stream(ctx, model, req, opts...)` | The package-level helper is `sigma.StreamModel`, because `sigma.Stream` is the stream type. |
| Completion | `client.Complete(ctx, model, req, opts...)` | Returns `(sigma.AssistantMessage, error)`. |
| Text-only completion | `client.CompleteText(ctx, model, prompt, opts...)` | Errors if the assistant produced tool calls or thinking blocks. |
| Reasoning level | `sigma.WithReasoningLevel(...)` | An ordinary option on `Stream`, `Complete`, and `CompleteText`. |
| Tool-call validation | `sigma.ValidateToolCall(tools, call)` | Returns the decoded arguments and an `error`; use `sigma.ToolErrorMessage` for retry messages. |
| Image models | `sigma.GetImageModel(provider, id)`, `sigma.ImageModels()` | Image models are listed separately from text models. |
| Image generation | `client.GenerateImages(ctx, model, sigma.ImageRequest, opts...)` | Separate from text streaming and completion. |
| Deterministic tests | `sigmatest.NewFauxProvider` and `sigmatest.Registry` | Scripted responses with no network calls. See [Testing](testing.md). |
| Custom endpoints | `sigma.OpenAICompatibleModel` with `BaseURL`, or `openai.WithBaseURL(...)` | Use a custom registry plus `sigma.WithRegistry` for isolated local endpoints or routers. |
| Credentials | `sigma.WithAPIKey`, `sigma.WithAuthResolver`, `sigma.EnvironmentAuthResolver` | Request API keys override client and default credential resolution. |
| Cancellation | `context.Context` | Use `context.WithCancel`, `context.WithTimeout`, or `context.WithDeadline`. |
| Stop reasons | `sigma.StopReason...` constants | For example `StopReasonEndTurn`, `StopReasonMaxTokens`, `StopReasonToolCalls`, `StopReasonError`, and `StopReasonAborted`. |
| Request and response inspection | `WithTextPayloadDebugHook`, `WithTextResponseDebugHook`, and image and embedding counterparts | Hooks receive redacted copies; changing them does not change the request. See [Security](security.md). |

## Provider coverage

`sigma` is explicit about which providers run out of the box:

- Built-in text adapters cover OpenAI-compatible Chat Completions, OpenAI
  Responses, Azure OpenAI Responses, OpenAI Codex Responses, Anthropic
  Messages, Google Generative AI, Google Vertex, Mistral Conversations, Amazon
  Bedrock Converse Stream, and Radius gateway Messages.
- Image generation has OpenRouter, OpenAI Images, Google Gemini API, and Google
  Vertex adapters. See [Images](images.md) for supported operations.
- Provider packages such as DeepSeek, Groq, Cerebras, xAI, Together, GitHub
  Copilot, Fireworks, OpenCode Zen, OpenCode Go, Kimi, MiniMax, Moonshot, Qwen,
  Xiaomi, Cloudflare, Vercel, and Hugging Face wrap the shared adapters with
  provider defaults. Generated model coverage and fixture coverage vary by
  provider. See the [provider guide](providers.md) for credential and endpoint
  configuration, and [provider-parity.md](provider-parity.md) for feature
  readiness.

## Model lookup

```go
package main

import (
	"fmt"
	"log"

	"github.com/wintermi/sigma"
)

func main() {
	model, ok := sigma.GetModel(sigma.ProviderOpenAI, "gpt-4o-mini")
	if !ok {
		log.Fatal("model is not registered")
	}
	fmt.Println(model.Name, model.API)
}
```

For runtime calls, make sure the relevant provider package has been registered
on the registry used by your client. Generated model metadata and provider
implementations are separate concerns.

To inspect provider registrations:

```go
for _, provider := range client.Registry().ListProviders() {
	fmt.Println(provider.ID, provider.TextAPI, provider.ImageAPI)
}
```

## Custom OpenAI-compatible models

Use an isolated registry when adding local endpoints, provider routers, or
application-specific model metadata:

```go
registry := sigma.NewRegistry()
providerID := sigma.ProviderID("ollama")

_ = openai.Register(registry, providerID)
model := sigma.OpenAICompatibleModel(sigma.OpenAICompatibleModelConfig{
	ID:              "llama3.2",
	Provider:        providerID,
	BaseURL:         "http://localhost:11434/v1",
	ContextWindow:   131072,
	MaxOutputTokens: 8192,
	SupportedInputs: []sigma.ContentBlockType{sigma.ContentBlockText},
})
_ = sigma.RegisterModel(registry, model)

client := sigma.NewClient(sigma.WithRegistry(registry))
```

For vLLM, LM Studio, or custom proxies, keep the same pattern and change the
provider ID, base URL, model ID, headers, and compatibility overrides to match
the endpoint. This does not mutate generated built-in metadata or the package
default registry. See [Custom models](custom-models.md).

## Streaming

`Client.Stream` returns a single-consumer `*sigma.Stream`. Read events from
`stream.Events()`, then inspect `stream.Err()` and `stream.Final()`, or use
`sigma.Collect` when you only need the final message.

```go
func streamText(ctx context.Context, client *sigma.Client, model sigma.Model) (sigma.AssistantMessage, error) {
	stream := client.Stream(ctx, model, sigma.Request{
		Messages: []sigma.Message{sigma.UserText("Explain Sigma briefly.")},
	})
	defer stream.Close()

	for event := range stream.Events() {
		switch event.Kind {
		case sigma.EventKindTextDelta:
			fmt.Print(event.DeltaText)
		case sigma.EventKindToolCallDelta:
			if event.PartialToolCall != nil {
				fmt.Print(event.PartialToolCall.ArgumentsDelta)
			}
		}
	}

	if err := stream.Err(); err != nil {
		return sigma.AssistantMessage{}, err
	}
	final, ok := stream.Final()
	if !ok {
		return sigma.AssistantMessage{}, fmt.Errorf("stream ended without final message")
	}
	return final, nil
}
```

Events may be interleaved across text, thinking, and tool-call blocks. Use
`event.ContentIndex` when assembling UI state instead of assuming contiguous
block sequences. See [Streaming](streaming.md).

## Completion

```go
func complete(ctx context.Context, client *sigma.Client, model sigma.Model) (sigma.AssistantMessage, error) {
	return client.Complete(ctx, model, sigma.Request{
		Messages: []sigma.Message{sigma.UserText("Write one sentence.")},
	})
}
```

For simple prompt and response calls, use `CompleteText`:

```go
text, err := client.CompleteText(ctx, model, "Write one sentence.")
```

`CompleteText` deliberately returns an error if the assistant response contains
non-text content such as thinking blocks or tool calls. Use `Complete` when you
need the full assistant message.

## Tools and validation

Tools use JSON Schema-compatible parameter definitions:

```go
func weatherTool() sigma.Tool {
	return sigma.Tool{
		Name:        "weather",
		Description: "Look up current weather for a city.",
		InputSchema: sigma.Schema{
			"type": "object",
			"properties": map[string]any{
				"city": map[string]any{
					"type": "string",
				},
				"units": map[string]any{
					"type": "string",
					"enum": []any{"celsius", "fahrenheit"},
				},
			},
			"required":             []any{"city"},
			"additionalProperties": false,
		},
	}
}
```

When the model emits a tool call, validate before executing:

```go
args, err := sigma.ValidateToolCall(tools, call)
if err != nil {
	messages = append(messages, sigma.ToolError(call.ID, sigma.ToolErrorMessage(call, err)))
	return messages
}
result, err := runTool(call.Name, args)
if err != nil {
	messages = append(messages, sigma.ToolError(call.ID, err.Error()))
	return messages
}
messages = append(messages, sigma.ToolResult(call.ID, result))
```

`ValidateToolCall` returns a decoded copy of the arguments. It supports common
JSON Schema keywords such as `type`, `properties`, `required`, `enum`, `items`,
`additionalProperties`, numeric bounds, string length bounds, and composed
schemas using `anyOf`, `oneOf`, and `allOf`, plus string `pattern` constraints
and `not`. It also resolves local JSON Pointer `$ref` values (including recursive
schemas), evaluates `if`/`then`/`else`, and validates supported string formats.
External references are rejected locally and unknown formats remain annotations.
See [tool validation](tools.md#tool-loop) for the canonical supported vocabulary
and validation behavior.

## Image input

For chat and completion requests, image input is ordinary message content:

```go
final, err := client.Complete(ctx, model, sigma.Request{
	Messages: []sigma.Message{
		sigma.UserContent(
			sigma.Text("What is in this image?"),
			sigma.ImageBase64("image/png", base64Image),
		),
	},
})
```

Check capability with:

```go
if model.SupportsImages() {
	fmt.Println("model accepts image content")
}
```

Check model metadata and the [provider parity matrix](provider-parity.md) before
relying on image input. For a model whose metadata does not declare image input,
each run of images in user and tool messages is replaced with a short note
saying an image was omitted, so a conversation containing images can continue
on a text-only model.

## Image generation

Image generation uses a separate model type and request type:

```go
imageModel, ok := sigma.GetImageModel(sigma.ProviderOpenRouter, "google/gemini-2.5-flash-image")
if !ok {
	return fmt.Errorf("image model is not registered")
}

images, err := client.GenerateImages(ctx, imageModel, sigma.ImageRequest{
	Inputs: []sigma.ImageInput{
		sigma.ImageText("Generate a red circle."),
	},
	Size:     string(sigma.ImageSize1024x1024),
	Quality:  string(sigma.ImageQualityLow),
	MIMEType: "image/png",
	Count:    1,
})
if err != nil {
	return err
}
for _, image := range images.Images {
	fmt.Println(image.MIMEType)
}
```

OpenRouter, OpenAI Images, Google Gemini API, and Google Vertex have image
adapters, with different supported operations. Treat
[provider-parity.md](provider-parity.md) as the source of truth before relying
on image workflows.

## Thinking and reasoning

Provider-neutral reasoning levels are ordinary request options:

```go
final, err := client.Complete(ctx, model, req, sigma.WithReasoningLevel(sigma.ThinkingLevelMedium))
```

A thinking token budget and provider-specific controls are options too:

```go
final, err := client.Complete(
	ctx,
	model,
	req,
	sigma.WithThinkingBudgetTokens(8192),
	sigma.WithOpenAIOptions(sigma.OpenAIOptions{
		ReasoningEffort:  sigma.ThinkingLevelMedium,
		ReasoningSummary: "detailed",
	}),
)
```

Thinking content appears as `sigma.ContentBlockThinking` in final messages and
as `EventKindThinkingStart`, `EventKindThinkingDelta`, and
`EventKindThinkingEnd` while streaming. See [Reasoning](reasoning.md).

## Provider options and compatibility flags

General request options are functions:

```go
final, err := client.Complete(
	ctx,
	model,
	req,
	sigma.WithAPIKey(apiKey),
	sigma.WithMaxTokens(1024),
	sigma.WithTemperature(0.2),
	sigma.WithHeader("X-Request-ID", requestID),
	sigma.WithSessionID("session-123"),
	sigma.WithCacheRetention(sigma.CacheRetentionShort),
)
```

Advanced provider-specific values can be carried through `ProviderOptions`:

```go
final, err := client.Complete(
	ctx,
	model,
	req,
	sigma.WithProviderOption(sigma.ProviderOpenRouter, "routing", map[string]any{
		"order": []string{"anthropic", "openai"},
	}),
)
```

OpenRouter routing applies only to requests sent to OpenRouter, including custom
provider IDs whose base URL is OpenRouter; other providers never receive it.

For OpenAI-compatible custom endpoints, compatibility is model metadata:

```go
model := sigma.Model{
	ID:              "llama3.2",
	Provider:        sigma.ProviderCustom,
	API:             sigma.APIOpenAICompletions,
	Name:            "llama3.2",
	SupportedInputs: []sigma.ContentBlockType{sigma.ContentBlockText},
	SupportsTools:   true,
	OpenAICompletionsCompat: &sigma.OpenAICompletionsCompat{
		SupportsStore:                    sigma.OpenAICompatUnsupported,
		SupportsDeveloperRole:            sigma.OpenAICompatUnsupported,
		SupportsStreamingUsage:           sigma.OpenAICompatUnsupported,
		SupportsStrictTools:              sigma.OpenAICompatUnsupported,
		ReasoningFormat:                  sigma.OpenAICompletionsReasoningUnsupported,
		MaxTokensField:                   sigma.OpenAICompletionsMaxTokens,
		CacheControlFormat:               sigma.OpenAICompletionsCacheControlUnsupported,
		RequiresToolResultName:           sigma.OpenAICompatSupported,
		RequiresAssistantAfterToolResult: sigma.OpenAICompatUnsupported,
	},
}
```

Base URLs are provider adapter options:

```go
registry := sigma.NewRegistry()
if err := openai.Register(registry, sigma.ProviderCustom, openai.WithBaseURL("http://localhost:11434/v1")); err != nil {
	return err
}
if err := registry.RegisterModel(model); err != nil {
	return err
}
client := sigma.NewClient(sigma.WithRegistry(registry))
```

## Errors, stop reasons, and cancellation

Stream failures appear as error events and final assistant messages, and
`sigma` also returns typed errors:

- `client.Complete` returns `(sigma.AssistantMessage, error)`.
- `sigma.Collect` returns the final assistant message even when a stream ends
  with an error event.
- Stream terminal errors may be `*sigma.GenerationError`, which carries the
  final assistant message.
- Use `errors.Is` with sentinel errors such as `sigma.ErrAborted`,
  `sigma.ErrNoProvider`, `sigma.ErrModelNotFound`, `sigma.ErrToolValidation`,
  `sigma.ErrProviderResponse`, and `sigma.ErrInvalidOptions`.
- Use `errors.As` for structured errors such as `*sigma.Error`,
  `*sigma.ProviderError`, `*sigma.GenerationError`, and
  `*sigma.ToolValidationError`.
- Stop reasons are `sigma.StopReason...` constants, such as `StopReasonEndTurn`,
  `StopReasonMaxTokens`, `StopReasonToolCalls`, `StopReasonError`, and
  `StopReasonAborted`.

Cancellation uses `context.Context`:

```go
ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
defer cancel()

final, err := client.Complete(ctx, model, req)
if err != nil {
	if errors.Is(err, sigma.ErrAborted) || errors.Is(err, context.DeadlineExceeded) {
		fmt.Println("request was canceled")
	}

	var generationErr *sigma.GenerationError
	if errors.As(err, &generationErr) {
		if partial, ok := generationErr.FinalMessage(); ok {
			fmt.Println("partial stop reason:", partial.StopReason)
		}
	}
	return final, err
}
```

See [Errors](errors.md) and [Cancellation](cancellation.md).

## Custom models

- `sigma.OpenAICompatibleModel` can carry a custom base URL, headers, costs,
  context window, token limits, input support, reasoning support, and Chat
  Completions compatibility overrides.
- Provider adapters own the HTTP implementation. Register `openai.Provider` on
  the same registry as the custom model metadata.
- Request and client options own credentials, retries, timeouts, and
  per-request overrides. Per-request headers override model headers, and
  resolved credentials override both.
- Plain `sigma.Model` values can still be built manually by setting
  `API: sigma.APIOpenAICompletions`.
- Register both the provider implementation and the model metadata on the same
  `Registry`.

See [examples/custom-model](../examples/custom-model/main.go) for a runnable
OpenAI-compatible local endpoint example.

## Conversation serialization

`Request`, `Message`, and `AssistantMessage` are JSON-serializable, but
`AssistantMessage` and `Message` are distinct types. Persist the conversation as
messages, and convert assistant results before appending them.

```go
func assistantMessage(final sigma.AssistantMessage, api sigma.API) sigma.Message {
	return sigma.Message{
		Role:                  sigma.RoleAssistant,
		Content:               final.Content,
		Provider:              final.Provider,
		API:                   api,
		Model:                 final.Model,
		StopReason:            final.StopReason,
		ProviderThinkingLevel: final.ProviderThinkingLevel,
	}
}

req := sigma.Request{
	SystemPrompt: "You are a helpful assistant.",
	Messages:     []sigma.Message{sigma.UserText("What is Go?")},
	Tools:        []sigma.Tool{weatherTool()},
}

final, err := client.Complete(ctx, model, req)
if err != nil {
	return err
}
req.Messages = append(req.Messages, assistantMessage(final, model.API))

data, err := json.MarshalIndent(req, "", "  ")
if err != nil {
	return err
}

var restored sigma.Request
if err := json.Unmarshal(data, &restored); err != nil {
	return err
}
restored.Messages = append(restored.Messages, sigma.UserText("Tell me more."))
```

For cross-provider replay, keep provider and model provenance on assistant
messages and adapt the request with `sigma.TransformRequestForModel` or messages
with `sigma.TransformMessagesForModel`. The returned `sigma.HandoffReport`
records capability losses and repairs; callers still own execution and
orchestration. See [Request persistence](persistence.md).

## Credentials and OAuth

`sigma` keeps credential handling explicit:

- Use `sigma.WithAPIKey` for request-scoped static keys.
- Use `sigma.WithAuthResolver` or `sigma.WithProviderAuthResolver` to inject
  credential lookup.
- `sigma.EnvironmentAuthResolver` reads static API keys from environment
  variables based on model metadata and common provider names.
- Provider packages expose opt-in OAuth login and refresh helpers where
  supported. A caller-supplied `sigma.CredentialStore` can participate in
  provider auth resolution; durable persistence remains an application
  responsibility.

See [Providers](providers.md) and [Security](security.md).

## Design choices

`sigma` deliberately leaves some behavior to the caller:

- OAuth login and credential persistence never happen implicitly during model
  dispatch.
- Dispatch never performs live provider or model discovery; built-in metadata
  is generated, and dynamic sources and refreshes are registered and called
  explicitly.
- Cross-provider handoff adapts requests and reports capability losses, while
  applications own execution, retries, and orchestration.
- Debug hooks receive redacted copies of payloads and responses; changing a
  copy does not change the provider request.
