# Images

To ask a text model about an image, include `sigma.ImageBase64` or
`sigma.ImageURL` in `sigma.UserContent`. To create an image, choose an
`ImageModel` and pass an `ImageRequest` to `Client.GenerateImages` or
`Client.StreamImages`.

## Image Input

```go
final, err := client.Complete(ctx, model, sigma.Request{
	Messages: []sigma.Message{
		sigma.UserContent(
			sigma.Text("Describe this image."),
			sigma.ImageURL("image/png", "https://example.test/cat.png"),
		),
	},
})
```

Check model metadata before sending images:

```go
if !model.SupportsImages() {
	return fmt.Errorf("%s does not advertise image input", model.ID)
}
```

`sigma.UnmarshalRequest` validates persisted image blocks. Base64 image blocks
must contain valid base64 data and a MIME type. URL image blocks must contain a
URL and a MIME type. Providers may still reject an image that is too large, not
fetchable, or unsupported by the routed model.

## Image Generation

Image generation uses `ImageModel` metadata, an image provider, and
`ImageRequest`:

```go
images, err := client.GenerateImages(ctx, imageModel, sigma.ImageRequest{
	Prompt:   "A simple blue square icon",
	Size:     string(sigma.ImageSize1024x1024),
	Quality:  string(sigma.ImageQualityLow),
	MIMEType: "image/png",
	Count:    1,
})
```

Image provider options mirror text options but use `ImageOption` helpers:

- `sigma.WithImageAPIKey`
- `sigma.WithImageAuthResolver`
- `sigma.WithImageTimeout`
- `sigma.WithImageMaxRetries`
- `sigma.WithImageHeader`
- `sigma.WithImageProviderOption`

`AssistantImages.Images` contains provider-neutral `ImageInput` values. A
generated image can be base64 data (`sigma.ImageOutputData`) or a URL
(`sigma.ImageOutputURL`), depending on the provider response.

OpenAI, Google, and OpenRouter accept successful image response bodies up
to 64 MiB, including base64 data and multiple images. Larger bodies return a
`ProviderError` with the HTTP status and request ID. The diagnostic excludes
image data. Sigma does not retry a consumed response.

## Streaming and cancellation

OpenAI streams need an `image_generation.completed` or `image_edit.completed`
event and at least one final image. No separate start event is required.

| Stream outcome | Result |
| --- | --- |
| Completion and a final image | Success. Later usage or metadata updates preserve completed images. |
| Completion with only previews or no image | A provider response error with any reported usage. |
| EOF or `[DONE]` without completion | A transient error with available completed images, usage, and metadata. |

Previews remain partial events. Sigma never promotes them to final images
or automatically retries a streamed request.

`ImageStream.Close` cancels in-flight OpenAI image requests, including requests
waiting for response headers or stalled response-body reads. The root streaming
fallback also cancels the context passed to `ImageProvider.Generate`; custom
providers must honor that context. Parent cancellation and request timeouts use
the same lifecycle. Normal completion releases timeout and watcher resources.
Repeated calls to `Close` are safe.

Explicit closure does not synthesize an aborted result. Before a terminal result
is accepted, context cancellation preserves available partials with an aborted
stop reason. Once accepted, success or error remains available through `Final`,
`Err`, and `CollectImages`, even if cancellation prevents terminal-event delivery.
See [Cancellation](cancellation.md).

## Authentication

OpenAI image generation, streaming, edits, and variations apply auth-derived
base URLs, endpoints, headers, and provider options before building each request.
Explicit request configuration overrides these defaults, with case-insensitive
header matching. Google Gemini/Imagen and OpenRouter image requests also resolve
rich auth once before building each HTTP attempt, including retries.

## Google and Vertex Gemini Results

The Vertex catalog includes `gemini-2.5-flash-image`, `gemini-3-pro-image`,
`gemini-3.1-flash-image`, `gemini-3.1-flash-lite-image`,
`gemini-nano-banana-2.1`, and `gemini-nano-banana-3`, all through the existing
`generateContent` route with explicit project/location routing.
Generated sizes describe supported aspect ratios. A request `Size` of
`1024x1536` or `1536x1024` maps to Gemini's `2:3` or `3:2` aspect ratio; Imagen
has no such ratios, so those sizes keep the Imagen default. Cost metadata is a baseline
output estimate (1K where applicable), not a resolution-aware quote; larger
outputs and input tokens can add cost. Consult
[Vertex image pricing](https://cloud.google.com/gemini-enterprise-agent-platform/generative-ai/pricing)
when selecting output resolution.

Gemini image results preserve raw candidate reasons in
`ProviderMetadata["finishReasons"]`, in candidate order, and prompt feedback in
`ProviderMetadata["promptFeedback"]`. Returned text and images retain their order,
including partial output. Safety stops map to `content-filter`, token limits to
`max-tokens`, and unrecognized explicit reasons to `unknown`. For multiple
candidates, the aggregate reason uses this priority: `error`, `content-filter`,
`max-tokens`, `unknown`, then `end-turn`.

Safety and token-limit outcomes remain inspectable results without a Go error or
automatic retry. Explicit error reasons return a typed `ProviderError` alongside
the result. Meaningful prompt blocking without candidates produces `content-filter`.
An envelope with neither output nor terminal evidence returns a malformed-response
provider error. A result with no image that would otherwise end with `end-turn`
or `unknown`, such as a text-only refusal, also returns a provider error
alongside the result, with the `error` stop reason. Image output without a
finish reason remains compatible and ends with `end-turn`. These rules apply to direct Google and Vertex Gemini image routes;
Imagen keeps its separate response protocol.

## OpenRouter Images

The `provider/openrouter` adapter sends non-streaming Chat Completions
requests to image-capable models. Set `OPENROUTER_API_KEY` and register it
on the registry that holds the image catalog.

```go
registry := sigma.DefaultRegistry()
if err := openrouter.RegisterImages(registry); err != nil {
	return err
}
client := sigma.NewClient(sigma.WithRegistry(registry))
```

OpenRouter maps `Size`, `Quality`, and provider-specific routing values to
OpenRouter request fields where possible. Support depends on the routed upstream
model. Requests ask for text output only from models whose generated
`ProviderMetadata["outputModalities"]` includes `text`; image-only models
receive `modalities: ["image"]`. Models without that metadata keep
`["image", "text"]`, and the `modalities` provider option overrides both.

The adapter sends requests to Chat Completions. Choose an image model that
supports that endpoint, such as `google/gemini-nano-banana-2.1` or
`google/gemini-nano-banana-3`. The catalog also lists models that require
OpenRouter's dedicated images endpoint. Those models cannot generate images
through this adapter.

A response with no image returns a provider error alongside the result, with
the `error` stop reason, unless its finish reason is `content_filter` or
`length`, which stay results with the `content-filter` or `max-tokens` stop
reason.

## OpenAI Images

`ImageAPIOpenAIImages` uses OpenAI's dedicated image generation, edit, and
variation endpoints.

The catalog lists GPT Image 2 with square (1024×1024), landscape (1536×1024),
and portrait (1024×1536) sizes. Quality prices cover square image output and
exclude input charges. Other dynamic sizes are outside the catalog. When
migrating from GPT Image 1 or 1.5, select a current model explicitly.

```go
registry := sigma.DefaultRegistry()
if err := openai.RegisterImages(registry, sigma.ProviderOpenAI); err != nil {
	return err
}
client := sigma.NewClient(sigma.WithRegistry(registry))
```

Environment: `OPENAI_API_KEY`.

The adapter supports generation through `ImageRequest.Prompt`, edits through
`ImageRequest.Inputs`, edit masks through `ImageRequest.Mask`, explicit
`dall-e-2` variations through `ImageOperationVariation`, and streaming partial
images through `Client.StreamImages`. OpenAI Responses image-generation tool
output is represented as assistant image content in text streams. Such turns
persist with `MarshalRequest`, and when the conversation continues, on any
model, each generated image is replayed as the text `(generated image
omitted)`, because no provider accepts images in assistant input.

A non-streaming response with no images, such as `data: []`, returns a provider
error alongside the result, with the `error` stop reason. Streams keep the
completion rule in [Streaming and cancellation](#streaming-and-cancellation).

## Examples

The [images example](../examples/images/main.go) demonstrates both image input
to a text model and deterministic image generation through `sigmatest`.
