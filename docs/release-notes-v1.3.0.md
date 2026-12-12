# Release notes: sigma v1.3.0

This is the maintainer-facing development note for the next `sigma` tag. Add
the v1.3.0 summary and scope as changes land. For the itemized change list see
[CHANGELOG.md](../CHANGELOG.md); for the validation commands and pre-tag
checklist see [RELEASING.md](../RELEASING.md).

## Release summary

`sigma` v1.3.0 is open for development. As a minor release it may add features
and change behavior, but it must not break the stable API defined in
[Versioning and compatibility](../README.md#versioning-and-compatibility).

## Added

- GitHub Copilot now routes Chat Completions, Responses and Anthropic
  Messages models through one `githubcopilot.Register` call. The explicit
  single-protocol registrations remain available.

- Cloudflare AI Gateway now selects the model's text protocol through
  `cloudflare.RegisterAIGateway`. Direct Workers AI registration is unchanged.

## Compatibility

- Chat Completions streams that end with `tool_calls` after a visible answer
  with no tool invocation now return `StopReasonEndTurn`. The original finish
  reason remains in provider metadata. Empty tool finishes, incomplete call
  identities and unsupported legacy function calls return a provider error.

- Empty OpenRouter turns with a native filter or guardrail stop now return
  `StopReasonContentFilter` with the native reason in provider metadata.
  Native output limits return `StopReasonMaxTokens`. A native context-window
  overflow now lets routing select a model with a larger context window.
  Malformed generation still receives transient retry advice.

## Deferred work

- Deferred work continues to be tracked in [TODO.md](../TODO.md).

## Validation status

Validate this release with the process in [RELEASING.md](../RELEASING.md),
including the local CI-equivalent `mise run ci` gate before tagging.
