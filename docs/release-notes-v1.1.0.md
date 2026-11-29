# Release notes: sigma v1.1.0

This is the maintainer-facing development note for the next `sigma` tag. Add
the v1.1.0 summary and scope as changes land. For the itemized change list see
[CHANGELOG.md](../CHANGELOG.md); for the validation commands and pre-tag
checklist see [RELEASING.md](../RELEASING.md).

## Release summary

`sigma` v1.1.0 is open for development. As a minor release it may add features
and change behavior, but it must not break the stable API defined in
[Versioning and compatibility](../README.md#versioning-and-compatibility).

## Added

- Nothing yet.

## Compatibility

- Google Vertex AI providers no longer read `GOOGLE_API_KEY`, the Gemini API
  key. Applications that authenticate Vertex with an API key from the
  environment must set `GOOGLE_CLOUD_API_KEY`. ADC through
  `google.WithVertexTokenProvider` is no longer overridden by a Gemini key in
  the environment.
- Amazon Bedrock's default credential source uses request-scoped static
  credentials (`WithRequestStaticCredentials`) ahead of a client auth resolver.
  Applications that set both and relied on the resolver winning should stop
  setting request static credentials.

## Deferred work

- Deferred work continues to be tracked in [TODO.md](../TODO.md).

## Validation status

Validate this release with the process in [RELEASING.md](../RELEASING.md),
including the local CI-equivalent `mise run ci` gate before tagging.
