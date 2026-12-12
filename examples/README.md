# Sigma Examples

From the repository root, run `mise run go:test` to compile all examples.
Use the commands below to run an individual example offline. Leave
`SIGMA_EXAMPLE_PROVIDER` and `SIGMA_LOCAL_BASE_URL` unset for local runs.

| Example | Command |
| --- | --- |
| [Chat](chat/main.go) | `mise run go:run ./examples/chat` |
| [Streaming](stream/main.go) | `mise run go:run ./examples/stream` |
| [Tools](tools/main.go) | `mise run go:run ./examples/tools` |
| [Images](images/main.go) | `mise run go:run ./examples/images` |
| [Cancellation](cancel/main.go) | `mise run go:run ./examples/cancel` |
| [Custom model](custom-model/main.go) | `mise run go:run ./examples/custom-model` |

## Live Text Provider

[Chat](chat/main.go) uses a scripted provider by default. Its live mode
registers a custom Chat Completions model in an isolated registry. The
[README example](../README.md#call-a-provider) uses the built-in Responses
model with the same ID.

Set `OPENAI_API_KEY` in the environment. Use `SIGMA_EXAMPLE_MODEL` to override
the default model, `gpt-4o-mini`.

```sh
SIGMA_EXAMPLE_PROVIDER=openai mise run go:run ./examples/chat
```

## Live Fireworks Firepass Demo

[Fireworks](fireworks/main.go) calls the live API. Set `FIREWORKS_API_KEY`
before running it.

```sh
mise run go:run ./examples/fireworks
```

## Local OpenAI-Compatible Endpoint

`examples/custom-model` registers a custom OpenAI-compatible model and exits
without making a network call unless `SIGMA_LOCAL_BASE_URL` is set.

```sh
SIGMA_LOCAL_BASE_URL=http://localhost:11434/v1 SIGMA_LOCAL_MODEL=llama3.2 mise run go:run ./examples/custom-model
SIGMA_LOCAL_BASE_URL=http://localhost:1234/v1 SIGMA_LOCAL_MODEL=local-model mise run go:run ./examples/custom-model
```

If the server requires authentication, set `SIGMA_LOCAL_API_KEY`.

Set `SIGMA_LOCAL_PRESET` to `ollama`, `vllm`, `lmstudio`, or `generic` to select
a compatibility profile. See [custom models](../docs/custom-models.md) for
the available overrides.
