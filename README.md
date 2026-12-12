# Sigma

Sigma is a Go library for calling AI models through a common API. Stream text,
run tool loops, save conversations, generate images, or embed text. Register
the providers you use and test the same code offline with `sigmatest`.

## Installation

```sh
go get github.com/wintermi/sigma
```

Import `github.com/wintermi/sigma` as `sigma`. This checkout requires Go 1.27.4
or later.

## Quick Start

### Try it offline

This program prints a scripted answer without credentials or network access.

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/sigmatest"
)

func main() {
	provider := sigmatest.NewFauxProvider(sigmatest.Script{
		Final: sigma.AssistantMessage{
			Content: []sigma.ContentBlock{
				sigma.Text("Sigma provides provider-neutral model calls for Go."),
			},
		},
	})
	registry, err := sigmatest.Registry(provider)
	if err != nil {
		log.Fatal(err)
	}

	client := sigma.NewClient(sigma.WithRegistry(registry))
	text, err := client.CompleteText(
		context.Background(),
		sigmatest.TextModel(),
		"Write one short sentence about Sigma.",
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(text)
}
```

### Call a provider

Set `OPENAI_API_KEY` in your environment. The built-in catalog lists
`gpt-4o-mini` under the Responses API, so register the Responses adapter on
the same registry you use to look up the model.

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/provider/openai"
)

func main() {
	registry := sigma.DefaultRegistry()
	if err := openai.RegisterResponses(registry, sigma.ProviderOpenAI); err != nil {
		log.Fatal(err)
	}

	client := sigma.NewClient(sigma.WithRegistry(registry))
	model, ok := client.GetModel(sigma.ProviderOpenAI, "gpt-4o-mini")
	if !ok {
		log.Fatal("model is missing from the catalog")
	}

	text, err := client.CompleteText(context.Background(), model, "Reply in one sentence.")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(text)
}
```

For another provider, follow the [setup guide](docs/providers.md). To use a
local server or supply your own model metadata, see [custom models](docs/custom-models.md).

## Choosing a client method

| Task | Method | Result |
| --- | --- | --- |
| Get a plain text answer | `CompleteText` | A string. Non-text blocks return an error. |
| Keep tool calls, thinking blocks, or usage | `Complete` | The final `AssistantMessage` |
| Display output as it arrives | `Stream` | A stream of events and a final message |
| Run a background request on a supported route | `SubmitDeferred` | A `DeferredResponse` with a handle for polling or cancellation |
| Generate images | `GenerateImages` or `StreamImages` | Final images or a stream of image events |
| Turn text into vectors | `Embed` or `EmbedBatch` | Indexed vectors for the input texts |

## Streaming

Use the client and model from the previous example. Read `Events` from one
goroutine and check `Err` after the channel closes.

```go
stream := client.Stream(context.Background(), model, sigma.Request{
	Messages: []sigma.Message{sigma.UserText("Explain streaming briefly.")},
})
defer stream.Close()

for event := range stream.Events() {
	if event.Kind == sigma.EventKindTextDelta {
		fmt.Print(event.DeltaText)
	}
}
if err := stream.Err(); err != nil {
	log.Print(err)
}
```

Use `Event.ContentIndex` to track interleaved text, thinking, and tool calls.
After the stream ends, `stream.Final()` returns the assembled message and a
boolean indicating whether one was recorded.

## Documentation

| Topic | Guides |
| --- | --- |
| Get started | [Core concepts](docs/concepts.md) · [Examples](examples/README.md) · [Testing](docs/testing.md) |
| Choose a model | [Providers](docs/providers.md) · [Custom models](docs/custom-models.md) · [Routing](docs/routing.md) |
| Check support | [Capability map](docs/capability-map.md) · [Provider parity](docs/provider-parity.md) · [Model catalog](tools/modeldata/README.md) |
| Build conversations | [Streaming](docs/streaming.md) · [Tools](docs/tools.md) · [Reasoning](docs/reasoning.md) · [Request persistence](docs/persistence.md) |
| Work with images and vectors | [Images](docs/images.md) · [Embeddings](docs/embeddings.md) |
| Handle failures and credentials | [Errors](docs/errors.md) · [Cancellation](docs/cancellation.md) · [Security](docs/security.md) |
| Track changes | [Changelog](CHANGELOG.md) · [v1.2.0 release notes](docs/release-notes-v1.2.0.md) · [Upcoming v1.3.0](docs/release-notes-v1.3.0.md) |

## Versioning and compatibility

Since v1.0.0, Sigma follows semantic versioning and Go module versioning.
The stable API includes exported identifiers in `sigma`, `provider/...`, and
`sigmatest`, plus the request JSON written by `MarshalRequest` and read by
`UnmarshalRequest`. This includes field names on `Request`, `Message`,
`ContentBlock`, and `Tool`.

Breaking changes to this API require a new major version and module path,
such as `github.com/wintermi/sigma/v2`. Deprecated identifiers carry a
`Deprecated:` doc comment and remain available until the next major version.

The model catalog, prices, limits, provider wire behavior, and error messages
can change in any release. The same applies to `internal/...`, `cmd/...`, and
`examples/`. Text generation is the primary supported workflow. Image generation
and some adapters remain in preview. Check [provider parity](docs/provider-parity.md)
for the status of a specific route.

## Development

Run `mise run ci` from the project root to check formatting, lint, build, vet,
tests, and race detection. The suite checks internal Markdown links and compiles
the examples without live credentials. The build checks packages with CGO
disabled and produces no CLI artifact.

See [Releasing](RELEASING.md) for catalog verification and the release
checklist, and [TODO](TODO.md) for deferred work.

Sigma is available under the [MIT License](LICENSE).
