# Embeddings

Use `Client.Embed` to turn text into vectors for search, clustering, or
classification. Use [`Client.EmbedBatch`](#batch-processing) for large input
sets, caching, or recovery from oversized requests. Both methods take an
`EmbeddingModel` and an `EmbeddingRequest`.

## Basic Usage

```go
registry := sigma.DefaultRegistry()
if err := openai.RegisterEmbeddings(registry, sigma.ProviderOpenAI); err != nil {
	return err
}

client := sigma.NewClient(sigma.WithRegistry(registry))
model, ok := client.GetEmbeddingModel(sigma.ProviderOpenAI, "text-embedding-3-small")
if !ok {
	return fmt.Errorf("embedding model is not registered")
}

result, err := client.Embed(ctx, model, sigma.EmbeddingRequest{
	Inputs: []string{
		"Sigma supports streaming text generation.",
		"Embeddings turn text into vectors.",
	},
	Dimensions: 512,
}, sigma.WithEmbeddingAPIKey(os.Getenv("OPENAI_API_KEY")))
if err != nil {
	return err
}

for _, embedding := range result.Vectors {
	fmt.Println(embedding.Index, len(embedding.Vector))
}
```

## Model Discovery

Embedding models use `EmbeddingModel` metadata and can be discovered from a
client or from the default registry:

```go
models := client.EmbeddingModels()
model, ok := sigma.GetEmbeddingModel(sigma.ProviderOpenAI, "text-embedding-3-large")
```

Registration is separate from discovery. Register the
[matching adapter](#current-scope) once on the same registry as the model.

`EmbeddingModel` records routing metadata for dimensions, input limits, batch
limits, and cost. `DefaultDimensions` is the provider default, `MinDimensions`
and `MaxDimensions` describe the supported reduction range when known,
`MaxInputTokens` records the provider input limit, `MaxBatchInputs` and
`MaxBatchBytes` describe known provider batch caps, and
`InputCostPerMillion` plus `CostCurrency` drive deterministic embedding cost
calculation.

### Google and Vertex models

| Route | Model | Default dimensions | Input limit |
| --- | --- | --- | --- |
| Google Gemini API | `gemini-embedding-2` | 3,072 | 8,192 tokens |
| Vertex `predict` | `gemini-embedding-001` | 3,072 | 2,048 tokens, one input per request |

Direct Gemini Embedding 2 lists a range of 128–3,072 dimensions for text.
[Vertex](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/embeddings/get-text-embeddings)
uses a different protocol for Embedding 2, so the `predict` adapter lists
Embedding 001. The catalog omits `text-embedding-004` on both routes and
`text-embedding-005` and `text-multilingual-embedding-002` on Vertex.

When changing models, rebuild the affected vector index. Vectors from
different models are incompatible, even at the same dimension. Sigma leaves
existing caches and stored vectors untouched.

## Dimensions

`EmbeddingRequest.Dimensions` requests a smaller embedding vector when the
provider and model support dimensionality reduction. Leave it at zero to use the
model default recorded in `EmbeddingModel.DefaultDimensions`.

Sigma validates that dimensions are non-negative. Dimension ranges are model
metadata for discovery and routing; providers may still reject unsupported
dimensions.

A successful `Embed` call returns one vector per input. See
[response validation](#response-validation) for size and dimension checks.

## Query And Document Intent

Use `EmbeddingQuery` and `EmbeddingDocuments` when your application needs to
distinguish search queries from indexed documents:

```go
query := sigma.EmbeddingQuery("streaming support")
documents := sigma.EmbeddingDocuments([]string{
	"Sigma streams text responses.",
	"Sigma generates vector embeddings.",
})
```

The helpers set `EmbeddingRequest.InputType` to `query` or `document` and clone
document input slices. Providers that support task-specific embedding modes can
use the field; OpenAI's `/v1/embeddings` adapter intentionally ignores it
because that endpoint does not accept a separate query/document field.

Sigma does not silently alter input text. If you want newline normalization,
apply it explicitly before embedding:

```go
req := sigma.EmbeddingDocuments(
	sigma.NormalizeEmbeddingNewlines(rawDocuments),
)
```

## Attempt Metadata

Embedding responses include SDK-level attempt metadata when the provider can
report it:

```go
for _, attempt := range result.Attempts {
	fmt.Println(attempt.Provider, attempt.API, attempt.Model)
	fmt.Println(attempt.Attempt, attempt.StatusCode, attempt.RequestID, attempt.Latency)
}
```

`EmbeddingAttempt` records provider, API, model, zero-based retry attempt,
status code, request ID, and per-attempt latency. These are SDK transport facts,
not provider-specific response payload fields.

## Response validation

`EmbeddingRequest.Inputs` accepts multiple non-empty text strings. Returned
vectors include the provider-reported index so callers can match vectors back to
their inputs.

The OpenAI adapter requires exactly one result per input with an explicit,
non-null, unique index in the input range. Valid out-of-order responses are sorted
into input order. Missing results or invalid indexes produce a `ProviderError`
even for HTTP 200, preserving request and attempt metadata while returning no
partial vectors. Its body preview is bounded and redacted.

OpenAI-compatible, Gemini, Vertex, and Bedrock Titan, Nova, and Cohere responses
must supply nonempty arrays of numeric elements that convert to finite float32
values. Missing or null vectors, null or nonnumeric elements, and float32
overflow are malformed success responses. Zero-valued vectors remain valid.
Failures retain HTTP status, request ID, model identity, and attempt metadata;
`EmbedBatch` does not cache their vectors.

Every successful response must contain consistently sized, nonempty vectors.
When the final request payload supplies a dimension, each vector must match it.
Validation uses the payload of the HTTP attempt that supplies the response,
after provider options, request metadata, and auth-derived configuration are
applied. Controls must be positive integers: OpenAI `dimensions`, Gemini/Vertex
`outputDimensionality`, Titan `dimensions` or `outputEmbeddingLength`, Nova
`embeddingDimension`, and Cohere `output_dimension`. Malformed controls fail
locally. If no dimension is sent, Sigma infers consistency from the response;
it does not impose catalog defaults. On Bedrock, `EmbeddingRequest.Dimensions`
fills the Titan, Nova, and variable-size Cohere dimension controls when no
provider option sets them, and Nova queries use the `GENERIC_RETRIEVAL` purpose.

Dimension failures in successful HTTP responses return typed provider errors
with status, request ID, and attempt metadata, with no vectors, retries, batch
splitting, or cache writes from that response. Shared batch checks also reject
incompatible dimensions from custom providers, split batches, and cache hits
before cache writes and before returning merged results. A dimension failure
terminates the batch; valid entries written by earlier independent batches
remain stored.

OpenAI, Gemini, Vertex, and Bedrock adapters bound successful response bodies at
256 MiB, allowing large batches that exceed 16 MiB. A body beyond this bound
returns an explicit, non-retryable `ProviderError` with HTTP and attempt metadata,
without partial vectors or cache writes. Reduce `MaxBatchInputs` when a batch
exceeds the response bound; Sigma does not automatically repeat or split that
successful HTTP request. Error-body reads retain their smaller bounds.

Provider usage maps prompt tokens to `Usage.InputTokens`. When model pricing is
available, Sigma calculates `Cost.InputCost` and `Cost.TotalCost` from input
tokens and `EmbeddingModel.InputCostPerMillion`.

## Batch processing

For larger batches, `Client.EmbedBatch` keeps the same provider-neutral model
and request shape while adding duplicate input reuse, retry-aware batch
splitting, optional oversized-input splitting, progress callbacks, and aggregate
usage/cost summaries:

```go
result, err := client.EmbedBatch(ctx, model, sigma.EmbeddingRequest{
	Inputs: []string{"alpha", "beta", "alpha"},
}, sigma.EmbeddingBatchConfig{
	ReuseDuplicateInputs: true,
	MaxBatchInputs:       256,
	Cache:                cache,
	CacheNamespace:       "search-production-tenant-a",
	MaxRetries:           2,
	SplitOversized:       true,
	Progress: func(progress sigma.EmbeddingBatchProgress) error {
		return nil
	},
})
if err != nil {
	return err
}

for _, embedding := range result.Embeddings.Vectors {
	fmt.Println(embedding.Index, len(embedding.Vector))
}
```

After a failed provider call, recovery keeps cached vectors and retries or
splits only the inputs that still need work. Vectors from the failed
response are discarded. Before returning a successful batch, Sigma checks
for exactly one vector at each input index. Extra, missing, or duplicate
results fail validation.

`MaxRetries` controls batch-level split attempts after the underlying provider
call returns. It does not replace `WithEmbeddingMaxRetries`, which still
controls HTTP retry behaviour inside provider adapters.

`MaxBatchInputs` and `MaxBatchBytes` split provider-bound work before dispatch.
When left at zero, Sigma uses the selected `EmbeddingModel` limits when known.
A single input larger than the byte limit is split and averaged only when
`SplitOversized` is set; otherwise `EmbedBatch` returns `ErrInvalidOptions`
before any provider call.
Byte limits count UTF-8 input bytes, not JSON payload bytes. Token-budget
estimates remain caller-owned because provider tokenizers vary.

Batches run one at a time unless `MaxParallelBatches` is greater than zero,
which suits provider rate limits. For bulk indexing, set it to the number of
concurrent provider requests your rate limit allows. This matters most for
models that take one input per request, such as Amazon Bedrock Titan Text
Embeddings V2 and Nova Multimodal Embeddings, and Vertex AI
`gemini-embedding-001`: there every input is its own round trip, so indexing
thousands of chunks one batch at a time takes thousands of sequential requests.
The first failed batch cancels the rest. With parallel batches, `Cache` and
`Progress` may be called from several goroutines at once and must be safe for
concurrent use.

### Caching

Set `Cache` and a non-empty, non-secret `CacheNamespace` to reuse embeddings
across separate `EmbedBatch` calls. A configured cache with a blank namespace
returns `ErrInvalidOptions`. `ReuseDuplicateInputs` alone needs no namespace.

Version 3 `EmbeddingCacheKey` values include `Version`, `Namespace`, and
`ConfigurationSHA256`, alongside provider, API, model, dimensions, input type,
and the per-input SHA-256 hash. The configuration digest covers the effective
model, request dimensions and input type, request provider metadata, effective
metadata and target-provider options, and oversized-input split settings.
Map insertion order does not affect the digest. Raw inputs and fingerprint
configuration are never included in keys or traces.

Cache implementations must compare **every key field**. Old persisted entries
are bypassed, including version 2 entries written before dimension validation.
Sigma does not scan, rewrite, or delete old cache contents. Subsequent requests
may regenerate embeddings and incur provider costs. HTTP clients, callbacks, and
credential resolvers are not fingerprinted. Callers own namespace isolation for
opaque endpoints, tenants, custom transports, and provider configuration that
Sigma cannot inspect, including auth-derived configuration. Change the namespace
when any of those identities change; never use credentials as the namespace.

Model registration, provider registration, inputs, and effective options are
validated before cache lookup. Option functions run once per batch operation.
Cache hits honor cancellation without requiring authentication or provider calls.
The cache interface has no context argument, so a blocking cache implementation
must arrange its own I/O bounds; Sigma checks cancellation between lookups.

### Splitting oversized inputs

Oversized singleton recovery uses `EmbeddingSplitPolicy` to choose safer split
points. The zero-value policy prefers a nearby newline, then nearby whitespace,
then a UTF-8-safe rune midpoint.

Subdivision vectors are averaged using their rune counts as weights. Weighted
products, sums, and division use float64 before converting the final coordinates
to float32, preserving finite averages for large finite inputs and mixed signs.
The batching result is not normalized; `CombineEmbeddingVectors` remains a
separate utility that normalizes its output.

### Batch summary

`EmbeddingBatchSummary` keeps aggregate batch telemetry: successful provider
result count, total request attempts, error count, vector count, status buckets,
request IDs, attempts, trace events, usage, and cost. `Trace` records redacted
batch execution events such as cache lookup/store, planned limit splits,
provider attempts, and oversized-input splits without raw input text.

## Vector Utilities

Sigma includes deterministic helpers for the small amount of vector math that
callers commonly need around embeddings:

```go
scores, err := sigma.RankEmbeddingsByCosine(queryVector, result.Vectors)
if err != nil {
	return err
}
for _, score := range scores {
	fmt.Println(score.Embedding.Index, score.Score)
}
```

`DotProduct`, `CosineSimilarity`, `NormalizeEmbeddingVector`,
`CombineEmbeddingVectors`, and `RankEmbeddingsByCosine` return typed sentinel
errors for mismatched dimensions, zero-norm vectors, weight mismatches, zero
total weight, and vectors containing NaN or infinity
(`ErrEmbeddingVectorNonFinite`). These helpers are deterministic numeric utilities; they do
not perform vector-store persistence or provider token estimation.

## Retrieval Primitives

Sigma includes compact in-memory retrieval helpers for applications that need
small local search flows without adopting an external vector database:

```go
index := sigma.NewInMemoryRetrievalIndex(client, model, sigma.InMemoryRetrievalIndexConfig{
	Splitter: sigma.RetrievalSplitterConfig{
		ChunkSize:    1000,
		ChunkOverlap: 200,
	},
})

err := index.AddDocuments(ctx, []sigma.RetrievalDocument{
	{ID: "intro", Text: "Sigma generates vector embeddings."},
})
if err != nil {
	return err
}

results, err := index.Search(ctx, "embedding support", 3)
if err != nil {
	return err
}
for _, result := range results {
	fmt.Println(result.Chunk.ID, result.Score)
}
```

`SplitRetrievalText` and `SplitRetrievalDocuments` provide deterministic
character-based splitting with rune-safe byte offsets, overlap, separator
preference, and metadata copying. Chunks shorter than the overlap are not
overlapped, and whitespace-only chunks are omitted. `InMemoryRetrievalIndex` embeds chunks as
`EmbeddingInputTypeDocument`, embeds searches as `EmbeddingInputTypeQuery`,
routes provider work through `Client.EmbedBatch`, stores normalized vectors
internally, and returns `RetrievalResult` values without exposing stored
vectors. Insertions validate and normalize the entire batch before changing the
index. Configured dimensions are enforced; otherwise the first successful
insertion establishes dimensions for later insertions. Failed or canceled
insertions leave existing items and inferred dimensions unchanged. The index
retains its existing caller-owned synchronization contract.

## Current Scope

Embedding adapters cover OpenAI-compatible `/v1/embeddings`, Google Gemini,
Google Vertex AI, and Amazon Bedrock. Register the route you use with
`openai.RegisterEmbeddings`, `google.RegisterEmbeddings`,
`google.RegisterVertexEmbeddings`, or `bedrock.RegisterEmbeddings` respectively.
Generated metadata includes representative models for these routes;
`sigma.OpenAICompatibleEmbeddingModel` supports caller-registered compatible
endpoints. See the [release contract](../RELEASING.md) for support criteria.

External vector stores, tokenizer-aware chunking and estimates, and
provider-selection fallback remain outside this surface.
