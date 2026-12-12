// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/wintermi/sigma/internal/embeddingwire"
)

// EmbeddingOption configures a single embedding provider request.
type EmbeddingOption func(*Options)

// EmbeddingBatchPhase identifies a resilient embedding batch progress stage.
type EmbeddingBatchPhase string

const (
	EmbeddingBatchPhaseCacheHit     EmbeddingBatchPhase = "cache_hit"
	EmbeddingBatchPhaseCacheLookup  EmbeddingBatchPhase = "cache_lookup"
	EmbeddingBatchPhaseCacheStore   EmbeddingBatchPhase = "cache_store"
	EmbeddingBatchPhaseBatchStart   EmbeddingBatchPhase = "batch_start"
	EmbeddingBatchPhaseBatchSuccess EmbeddingBatchPhase = "batch_success"
	EmbeddingBatchPhaseBatchError   EmbeddingBatchPhase = "batch_error"
	EmbeddingBatchPhaseLimitSplit   EmbeddingBatchPhase = "limit_split"
	EmbeddingBatchPhaseSplit        EmbeddingBatchPhase = "split"
)

// EmbeddingBatchProgress reports progress from EmbedBatch.
type EmbeddingBatchProgress struct {
	Phase        EmbeddingBatchPhase
	Attempt      int
	BatchSize    int
	InputIndexes []int
	SplitPart    int
	SplitTotal   int
	Err          error
}

// EmbeddingCacheKey identifies one cacheable embedding input without exposing
// the raw input text.
type EmbeddingCacheKey struct {
	Version             int
	Namespace           string
	ConfigurationSHA256 string
	Provider            ProviderID
	API                 EmbeddingAPI
	Model               ModelID
	Dimensions          int
	InputType           EmbeddingInputType
	InputSHA256         string
}

// EmbeddingCache stores embeddings for reuse across EmbedBatch calls.
// Implementations must honor every key field. Version 3 keys bypass entries written before dimension validation.
//
// When EmbeddingBatchConfig.MaxParallelBatches is greater than zero, Get and Set
// may be called concurrently from multiple goroutines, so implementations must be
// safe for concurrent use.
type EmbeddingCache interface {
	Get(EmbeddingCacheKey) (Embedding, bool, error)
	Set(EmbeddingCacheKey, Embedding) error
}

// EmbeddingSplitPolicy configures oversized embedding input splitting.
type EmbeddingSplitPolicy struct {
	PreferNewline    bool
	PreferWhitespace bool
}

// EmbeddingBatchConfig configures resilient embedding batch behaviour.
type EmbeddingBatchConfig struct {
	ReuseDuplicateInputs bool
	MaxRetries           int
	MaxParallelBatches   int
	MaxBatchInputs       int
	MaxBatchBytes        int
	SplitOversized       bool
	Cache                EmbeddingCache
	// CacheNamespace is a required non-secret identity when Cache is configured.
	// Callers must distinguish opaque endpoints, tenants, transports, and provider
	// configuration that Sigma cannot inspect; change the namespace when these change.
	CacheNamespace string
	SplitPolicy    EmbeddingSplitPolicy
	// Progress receives batch progress callbacks. When MaxParallelBatches is
	// greater than zero it may be called concurrently from multiple goroutines,
	// so it must be safe for concurrent use.
	Progress func(EmbeddingBatchProgress) error
}

// EmbeddingBatchTraceEvent reports structured, redacted EmbedBatch execution
// metadata. It never includes raw input text.
type EmbeddingBatchTraceEvent struct {
	Phase            EmbeddingBatchPhase
	Attempt          int
	BatchSize        int
	BatchBytes       int
	InputIndexes     []int
	MaxBatchInputs   int
	MaxBatchBytes    int
	CacheKey         EmbeddingCacheKey
	CacheHit         bool
	SplitPart        int
	SplitTotal       int
	SplitReason      string
	ErrorClass       ErrorClass
	ErrorMessage     string
	StatusCode       int
	ProviderCode     string
	RequestID        string
	Retryable        bool
	SplitRecoverable bool
	ProviderAttempts []EmbeddingAttempt
}

// EmbeddingBatchSummary reports aggregate provider work from EmbedBatch.
type EmbeddingBatchSummary struct {
	RequestCount      int
	TotalRequestCount int
	ErrorCount        int
	VectorCount       int
	StatusBuckets     map[int]int
	RequestIDs        []string
	Attempts          []EmbeddingAttempt
	Trace             []EmbeddingBatchTraceEvent
	Usage             *Usage
	Cost              *Cost
}

// EmbeddingBatchResult is ordered embedding output plus batch metadata.
type EmbeddingBatchResult struct {
	Embeddings Embeddings
	Reused     []bool
	Summary    EmbeddingBatchSummary
}

type embeddingBatchJob struct {
	text    string
	indexes []int
	// inputIndexes, set on the parts of a split input, names the caller's
	// inputs in progress and trace events; indexes then orders the parts.
	inputIndexes []int
	// key caches the job's cache key once hasKey is set, so each input is
	// hashed once however many batch levels it passes through.
	key    EmbeddingCacheKey
	hasKey bool
	// cacheChecked records that the external cache missed this job, so limit
	// and retry splits of a batch do not ask it again.
	cacheChecked bool
}

// cacheKey returns the job's cache key, computing it on first use.
func (job *embeddingBatchJob) cacheKey(b *embeddingBatcher) EmbeddingCacheKey {
	if !job.hasKey {
		job.key, job.hasKey = b.cacheKey(job.text), true
	}
	return job.key
}

// reportedIndexes returns the caller's input indexes the job covers.
func (job embeddingBatchJob) reportedIndexes() []int {
	if job.inputIndexes != nil {
		return job.inputIndexes
	}
	return job.indexes
}

type embeddingBatchWork func() ([]Embedding, error)

type embeddingBatcher struct {
	ctx                 context.Context
	model               EmbeddingModel
	req                 EmbeddingRequest
	config              EmbeddingBatchConfig
	opts                Options
	provider            EmbeddingProvider
	configurationSHA256 string

	cache   map[string]Embedding
	cacheMu sync.Mutex
	sem     chan struct{}
	workers chan struct{}
	cancel  context.CancelFunc

	errMu    sync.Mutex
	firstErr error

	mu         sync.Mutex
	summary    EmbeddingBatchSummary
	dimensions int
}

// WithEmbeddingAPIKey configures a request-scoped embedding API key override.
func WithEmbeddingAPIKey(apiKey string) EmbeddingOption {
	return embeddingOptionFromOption(WithAPIKey(apiKey))
}

// WithEmbeddingOAuthMinimumValidity requires an OAuth credential to retain at
// least the requested lifetime before embedding dispatch.
func WithEmbeddingOAuthMinimumValidity(minimumValidity time.Duration) EmbeddingOption {
	return embeddingOptionFromOption(WithOAuthMinimumValidity(minimumValidity))
}

// WithEmbeddingHTTPClient configures the HTTP client exposed to embedding providers.
func WithEmbeddingHTTPClient(httpClient *http.Client) EmbeddingOption {
	return func(options *Options) {
		options.HTTPClient = httpClient
	}
}

// WithEmbeddingAuthResolver configures a request-scoped credential resolver.
func WithEmbeddingAuthResolver(resolver AuthResolver) EmbeddingOption {
	return func(options *Options) {
		options.AuthResolver = resolver
	}
}

// WithEmbeddingHeader adds or replaces an embedding request header.
func WithEmbeddingHeader(key, value string) EmbeddingOption {
	return embeddingOptionFromOption(WithHeader(key, value))
}

// WithEmbeddingHeaders adds or replaces embedding request headers.
func WithEmbeddingHeaders(headers map[string]string) EmbeddingOption {
	return embeddingOptionFromOption(WithHeaders(headers))
}

// WithEmbeddingSuppressedHeader removes a final outgoing embedding request header.
func WithEmbeddingSuppressedHeader(key string) EmbeddingOption {
	return embeddingOptionFromOption(WithSuppressedHeader(key))
}

// WithEmbeddingSuppressedHeaders removes final outgoing embedding request headers.
func WithEmbeddingSuppressedHeaders(keys ...string) EmbeddingOption {
	return embeddingOptionFromOption(WithSuppressedHeaders(keys...))
}

// WithEmbeddingTimeout configures the per-request embedding provider timeout.
func WithEmbeddingTimeout(timeout time.Duration) EmbeddingOption {
	return embeddingOptionFromOption(WithTimeout(timeout))
}

// WithEmbeddingMaxRetries configures the maximum embedding provider retry attempts.
func WithEmbeddingMaxRetries(maxRetries int) EmbeddingOption {
	return embeddingOptionFromOption(WithMaxRetries(maxRetries))
}

// WithEmbeddingMaxRetryDelay configures the maximum delay between embedding provider retries.
func WithEmbeddingMaxRetryDelay(maxRetryDelay time.Duration) EmbeddingOption {
	return embeddingOptionFromOption(WithMaxRetryDelay(maxRetryDelay))
}

// WithEmbeddingMetadata adds or replaces provider-neutral embedding request metadata.
func WithEmbeddingMetadata(metadata map[string]any) EmbeddingOption {
	return embeddingOptionFromOption(WithMetadata(metadata))
}

// WithEmbeddingMetadataValue adds or replaces one provider-neutral embedding metadata value.
func WithEmbeddingMetadataValue(key string, value any) EmbeddingOption {
	return embeddingOptionFromOption(WithMetadataValue(key, value))
}

// WithEmbeddingProviderOptions adds or replaces advanced provider-specific embedding values.
func WithEmbeddingProviderOptions(provider ProviderID, values map[string]any) EmbeddingOption {
	return embeddingOptionFromOption(WithProviderOptions(provider, values))
}

// WithEmbeddingProviderOption adds or replaces one advanced provider-specific embedding value.
func WithEmbeddingProviderOption(provider ProviderID, key string, value any) EmbeddingOption {
	return embeddingOptionFromOption(WithProviderOption(provider, key, value))
}

// WithEmbeddingProviderAuthResolver configures a provider-specific embedding credential callback.
func WithEmbeddingProviderAuthResolver(provider ProviderID, resolver AuthResolver) EmbeddingOption {
	return embeddingOptionFromOption(WithProviderAuthResolver(provider, resolver))
}

// EmbeddingQuery builds an embedding request for one search-query input.
func EmbeddingQuery(text string) EmbeddingRequest {
	return EmbeddingRequest{
		Inputs:    []string{text},
		InputType: EmbeddingInputTypeQuery,
	}
}

// EmbeddingDocuments builds an embedding request for document inputs.
func EmbeddingDocuments(texts []string) EmbeddingRequest {
	return EmbeddingRequest{
		Inputs:    append([]string(nil), texts...),
		InputType: EmbeddingInputTypeDocument,
	}
}

// NormalizeEmbeddingNewlines returns a copy of inputs with newlines replaced by spaces.
func NormalizeEmbeddingNewlines(inputs []string) []string {
	if inputs == nil {
		return nil
	}
	normalized := make([]string, len(inputs))
	for i, input := range inputs {
		normalized[i] = strings.ReplaceAll(input, "\n", " ")
	}
	return normalized
}

// Embed calls the registered embedding provider for model.
func (c *Client) Embed(ctx context.Context, model EmbeddingModel, req EmbeddingRequest, opts ...EmbeddingOption) (Embeddings, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c == nil {
		c = defaultClient()
	}
	model, provider, options, err := c.prepareEmbedding(model, req, opts)
	if err != nil {
		return Embeddings{Model: model.ID, Provider: model.Provider}, err
	}
	return dispatchEmbedding(ctx, provider, model, req, options)
}

// prepareEmbedding validates before either cache lookup or provider dispatch.
func (c *Client) prepareEmbedding(model EmbeddingModel, req EmbeddingRequest, opts []EmbeddingOption) (EmbeddingModel, EmbeddingProvider, Options, error) {
	if err := ValidateModelRef(ModelRef{Provider: model.Provider, ID: model.ID}); err != nil {
		return model, nil, Options{}, err
	}

	registered, ok := c.GetEmbeddingModel(model.Provider, model.ID)
	if !ok {
		return model, nil, Options{}, embeddingModelNotFoundError(model.Provider, model.ID)
	}
	if model.API == "" {
		model = registered
	}

	provider, ok := c.registry.EmbeddingProvider(model.Provider)
	if !ok {
		return model, nil, Options{}, embeddingProviderNotFoundError(model.Provider, model.ID)
	}

	options := c.embeddingRequestOptions(opts)
	if err := validateEmbeddingOptions(model, req, options); err != nil {
		return model, nil, Options{}, err
	}
	return model, provider, options, nil
}

func dispatchEmbedding(ctx context.Context, provider EmbeddingProvider, model EmbeddingModel, req EmbeddingRequest, options Options) (Embeddings, error) {
	if err := ctx.Err(); err != nil {
		return Embeddings{Model: model.ID, Provider: model.Provider}, embeddingAbortedError(err)
	}

	embeddings, err := provider.Embed(ctx, model, req, options)
	embeddings = finalEmbeddings(model, embeddings)
	if err == nil && len(embeddings.Vectors) != len(req.Inputs) {
		err = &Error{Code: ErrorProviderResponse, Message: fmt.Sprintf("embedding provider returned %d vectors for %d inputs", len(embeddings.Vectors), len(req.Inputs))}
		embeddings.Vectors = nil
	}
	if err == nil {
		if dimensionErr := validateEmbeddingDimensions(embeddings.Vectors, 0); dimensionErr != nil {
			embeddings.Vectors = nil
			err = dimensionErr
		}
	}
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return embeddings, embeddingAbortedError(err)
		}
		return embeddings, fmt.Errorf("embedding provider: %w", err)
	}
	return embeddings, nil
}

// Embed calls the registered embedding provider using the default registry.
func Embed(ctx context.Context, model EmbeddingModel, req EmbeddingRequest, opts ...EmbeddingOption) (Embeddings, error) {
	return defaultClient().Embed(ctx, model, req, opts...)
}

// EmbedBatch embeds req.Inputs with duplicate reuse and retry-aware batch splitting.
func (c *Client) EmbedBatch(ctx context.Context, model EmbeddingModel, req EmbeddingRequest, config EmbeddingBatchConfig, opts ...EmbeddingOption) (EmbeddingBatchResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c == nil {
		c = defaultClient()
	}
	if config.MaxRetries < 0 {
		return EmbeddingBatchResult{Embeddings: Embeddings{Model: model.ID, Provider: model.Provider}}, invalidEmbeddingOptionsError(model, "embedding batch max retries must be non-negative")
	}
	if config.MaxParallelBatches < 0 {
		return EmbeddingBatchResult{Embeddings: Embeddings{Model: model.ID, Provider: model.Provider}}, invalidEmbeddingOptionsError(model, "embedding batch max parallel batches must be non-negative")
	}
	if config.MaxBatchInputs < 0 {
		return EmbeddingBatchResult{Embeddings: Embeddings{Model: model.ID, Provider: model.Provider}}, invalidEmbeddingOptionsError(model, "embedding batch max inputs must be non-negative")
	}
	if config.MaxBatchBytes < 0 {
		return EmbeddingBatchResult{Embeddings: Embeddings{Model: model.ID, Provider: model.Provider}}, invalidEmbeddingOptionsError(model, "embedding batch max bytes must be non-negative")
	}
	if config.Cache != nil && strings.TrimSpace(config.CacheNamespace) == "" {
		return EmbeddingBatchResult{}, invalidEmbeddingOptionsError(model, "embedding cache namespace is required")
	}
	model, provider, options, err := c.prepareEmbedding(model, req, opts)
	if err != nil {
		return EmbeddingBatchResult{Embeddings: Embeddings{Model: model.ID, Provider: model.Provider}}, err
	}
	if err := ctx.Err(); err != nil {
		return EmbeddingBatchResult{}, embeddingAbortedError(err)
	}
	batcher := &embeddingBatcher{ctx: ctx, model: model, req: req, config: config, opts: options, provider: provider}
	if config.Cache != nil {
		digest, err := embeddingConfigurationSHA256(model, req, options, config)
		if err != nil {
			return EmbeddingBatchResult{}, err
		}
		batcher.configurationSHA256 = digest
	}

	if config.ReuseDuplicateInputs {
		batcher.cache = make(map[string]Embedding)
	}
	if config.MaxParallelBatches > 0 {
		batcher.ctx, batcher.cancel = context.WithCancel(ctx)
		defer batcher.cancel()
		batcher.sem = make(chan struct{}, config.MaxParallelBatches)
		batcher.workers = make(chan struct{}, config.MaxParallelBatches-1)
	}

	jobs, reused, err := batcher.jobs(req.Inputs)
	if err == nil {
		err = batcher.rejectUnsplitOversizedJobs(jobs)
	}
	if err != nil {
		return EmbeddingBatchResult{
			Embeddings: Embeddings{Model: model.ID, Provider: model.Provider},
			Reused:     reused,
			Summary:    batcher.batchSummary(),
		}, err
	}
	vectors, err := batcher.embedJobs(jobs, 0)
	vectors = orderEmbeddingsByIndex(vectors)
	if err == nil {
		err = validateEmbeddingBatchIndexes(vectors, len(req.Inputs))
		if err == nil {
			err = validateEmbeddingDimensions(vectors, 0)
		}
		if err != nil {
			vectors = nil
		}
	}
	result := EmbeddingBatchResult{
		Embeddings: Embeddings{
			Model:    model.ID,
			Provider: model.Provider,
			Vectors:  vectors,
		},
		Reused:  reused,
		Summary: batcher.batchSummary(),
	}
	result.Embeddings = finalEmbeddings(model, result.Embeddings)
	if result.Summary.Usage != nil {
		usage := *result.Summary.Usage
		result.Embeddings.Usage = &usage
	}
	if result.Summary.Cost != nil {
		cost := *result.Summary.Cost
		result.Embeddings.Cost = &cost
	}
	result.Embeddings.Attempts = append([]EmbeddingAttempt(nil), result.Summary.Attempts...)
	if err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, embeddingAbortedError(err)
	}
	return result, nil
}

// EmbedBatch embeds req.Inputs using the default registry.
func EmbedBatch(ctx context.Context, model EmbeddingModel, req EmbeddingRequest, config EmbeddingBatchConfig, opts ...EmbeddingOption) (EmbeddingBatchResult, error) {
	return defaultClient().EmbedBatch(ctx, model, req, config, opts...)
}

// GetEmbeddingModel returns an embedding model by provider and model id.
func (c *Client) GetEmbeddingModel(provider ProviderID, id ModelID) (EmbeddingModel, bool) {
	if c == nil || c.registry == nil {
		return EmbeddingModel{}, false
	}
	return c.registry.EmbeddingModel(provider, id)
}

// EmbeddingModels returns embedding models from the client registry.
func (c *Client) EmbeddingModels() []EmbeddingModel {
	if c == nil || c.registry == nil {
		return nil
	}
	return c.registry.ListEmbeddingModels()
}

// RefreshEmbeddingModels refreshes runtime embedding model sources on the client's registry.
func (c *Client) RefreshEmbeddingModels(ctx context.Context, providers ...ProviderID) error {
	if c == nil {
		c = defaultClient()
	}
	if c.registry == nil {
		return registryError("registry is required")
	}
	return c.registry.RefreshEmbeddingModels(ctx, providers...)
}

// GetEmbeddingModel returns an embedding model from the default registry.
func GetEmbeddingModel(provider ProviderID, id ModelID) (EmbeddingModel, bool) {
	return defaultClient().GetEmbeddingModel(provider, id)
}

// EmbeddingModels returns embedding models from the default registry.
func EmbeddingModels() []EmbeddingModel {
	return defaultClient().EmbeddingModels()
}

func (b *embeddingBatcher) jobs(inputs []string) ([]embeddingBatchJob, []bool, error) {
	reused := make([]bool, len(inputs))
	if !b.config.ReuseDuplicateInputs {
		jobs := make([]embeddingBatchJob, 0, len(inputs))
		for index, input := range inputs {
			jobs = append(jobs, embeddingBatchJob{text: input, indexes: []int{index}})
		}
		return jobs, reused, nil
	}

	byText := make(map[string]int, len(inputs))
	jobs := make([]embeddingBatchJob, 0, len(inputs))
	for index, input := range inputs {
		if existing, ok := byText[input]; ok {
			jobs[existing].indexes = append(jobs[existing].indexes, index)
			reused[index] = true
			if b.config.Progress != nil {
				if err := b.progress(EmbeddingBatchProgress{
					Phase:        EmbeddingBatchPhaseCacheHit,
					InputIndexes: []int{index},
				}); err != nil {
					return nil, reused, err
				}
			}
			continue
		}
		byText[input] = len(jobs)
		jobs = append(jobs, embeddingBatchJob{text: input, indexes: []int{index}})
	}
	return jobs, reused, nil
}

func (b *embeddingBatcher) embedJobs(jobs []embeddingBatchJob, attempt int) ([]Embedding, error) {
	if len(jobs) == 0 {
		return nil, nil
	}
	cached, jobs, err := b.resolveCachedJobs(jobs)
	if err != nil {
		return nil, err
	}
	if len(jobs) == 0 {
		return cached, nil
	}
	if len(jobs) == 1 && b.jobExceedsMaxBatchBytes(jobs[0]) {
		vectors, err := b.embedOversizedSingleton(jobs[0], attempt, "max_batch_bytes")
		if err != nil {
			return nil, err
		}
		return appendEmbeddingSlices(cached, vectors), nil
	}
	if groups, ok := b.splitJobsByLimits(jobs); ok {
		vectors, err := b.embedLimitSplitBatches(groups, attempt)
		if err != nil {
			return nil, err
		}
		return appendEmbeddingSlices(cached, vectors), nil
	}

	embeddings, err := b.callProvider(jobs, attempt)
	if err == nil {
		jobVectors, err := embeddingsForJobs(jobs, embeddings)
		if err != nil {
			return nil, err
		}
		b.addResult(embeddings)
		if err := b.storeCache(jobs, jobVectors); err != nil {
			return nil, err
		}
		return appendEmbeddingSlices(cached, expandJobEmbeddings(jobs, jobVectors)), nil
	}

	b.addError(embeddings)
	classification := ClassifyError(err)
	indexes := indexesForJobs(jobs)
	if b.config.Progress != nil {
		if err := b.progress(EmbeddingBatchProgress{
			Phase:        EmbeddingBatchPhaseBatchError,
			Attempt:      attempt,
			BatchSize:    len(jobs),
			InputIndexes: indexes,
			Err:          err,
		}); err != nil {
			return nil, err
		}
	}
	b.addTrace(EmbeddingBatchTraceEvent{
		Phase:            EmbeddingBatchPhaseBatchError,
		Attempt:          attempt,
		BatchSize:        len(jobs),
		BatchBytes:       batchBytes(jobs),
		InputIndexes:     indexes,
		ErrorClass:       classification.Class,
		ErrorMessage:     classification.Message,
		StatusCode:       classification.StatusCode,
		ProviderCode:     classification.ProviderCode,
		RequestID:        classification.RequestID,
		Retryable:        classification.RetryHint.Retryable,
		SplitRecoverable: classification.SplitRecoverable,
		ProviderAttempts: embeddings.Attempts,
	})
	if attempt >= b.config.MaxRetries {
		return nil, err
	}
	if len(jobs) > 1 {
		if !classification.RetryHint.Retryable && !classification.SplitRecoverable {
			return nil, err
		}
		vectors, err := b.embedSplitBatches(jobs, attempt+1)
		if err != nil {
			return nil, err
		}
		return appendEmbeddingSlices(cached, vectors), nil
	}
	if !b.config.SplitOversized || !classification.SplitRecoverable {
		return nil, err
	}
	vectors, err := b.embedOversizedSingleton(jobs[0], attempt+1, "provider_error")
	if err != nil {
		return nil, err
	}
	return appendEmbeddingSlices(cached, vectors), nil
}

func (b *embeddingBatcher) callProvider(jobs []embeddingBatchJob, attempt int) (Embeddings, error) {
	if b.sem != nil {
		select {
		case b.sem <- struct{}{}:
			defer func() { <-b.sem }()
		case <-b.ctx.Done():
			return Embeddings{}, embeddingAbortedError(b.ctx.Err())
		}
	}
	req := b.req
	req.Inputs = inputsForJobs(jobs)
	indexes := indexesForJobs(jobs)
	totalBytes := batchBytes(jobs)
	if b.config.Progress != nil {
		if err := b.progress(EmbeddingBatchProgress{
			Phase:        EmbeddingBatchPhaseBatchStart,
			Attempt:      attempt,
			BatchSize:    len(jobs),
			InputIndexes: indexes,
		}); err != nil {
			return Embeddings{}, err
		}
	}
	b.addTrace(EmbeddingBatchTraceEvent{
		Phase:        EmbeddingBatchPhaseBatchStart,
		Attempt:      attempt,
		BatchSize:    len(jobs),
		BatchBytes:   totalBytes,
		InputIndexes: indexes,
	})
	embeddings, err := dispatchEmbedding(b.ctx, b.provider, b.model, req, b.opts)
	if err != nil {
		return embeddings, err
	}
	if b.config.Progress != nil {
		if err := b.progress(EmbeddingBatchProgress{
			Phase:        EmbeddingBatchPhaseBatchSuccess,
			Attempt:      attempt,
			BatchSize:    len(jobs),
			InputIndexes: indexes,
		}); err != nil {
			return Embeddings{}, err
		}
	}
	b.addTrace(EmbeddingBatchTraceEvent{
		Phase:            EmbeddingBatchPhaseBatchSuccess,
		Attempt:          attempt,
		BatchSize:        len(jobs),
		BatchBytes:       totalBytes,
		InputIndexes:     indexes,
		ProviderAttempts: embeddings.Attempts,
	})
	return embeddings, nil
}

func (b *embeddingBatcher) embedSplitBatches(jobs []embeddingBatchJob, attempt int) ([]Embedding, error) {
	mid := len(jobs) / 2
	left := jobs[:mid]
	right := jobs[mid:]
	return b.runEmbeddingWork([]embeddingBatchWork{
		func() ([]Embedding, error) { return b.embedJobs(left, attempt) },
		func() ([]Embedding, error) { return b.embedJobs(right, attempt) },
	})
}

func (b *embeddingBatcher) runEmbeddingWork(work []embeddingBatchWork) ([]Embedding, error) {
	if len(work) == 0 {
		return nil, nil
	}
	if b.cancel == nil {
		results := make([][]Embedding, 0, len(work))
		for _, run := range work {
			vectors, err := run()
			if err != nil {
				return nil, err
			}
			results = append(results, vectors)
		}
		return concatEmbeddings(results), nil
	}

	results := make([][]Embedding, len(work))
	errs := make([]error, len(work))
	next := 0
	var nextMu sync.Mutex
	nextWork := func() (int, bool) {
		nextMu.Lock()
		defer nextMu.Unlock()
		if next >= len(work) || b.ctx.Err() != nil {
			return 0, false
		}
		index := next
		next++
		return index, true
	}
	runWorker := func() {
		for {
			index, ok := nextWork()
			if !ok {
				return
			}
			results[index], errs[index] = work[index]()
			if errs[index] != nil {
				b.cancelWithError(errs[index])
				return
			}
		}
	}

	var workers sync.WaitGroup
spawnWorkers:
	for range len(work) - 1 {
		select {
		case b.workers <- struct{}{}:
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer func() { <-b.workers }()
				runWorker()
			}()
		default:
			break spawnWorkers
		}
	}
	runWorker()
	workers.Wait()

	for _, err := range errs {
		if err != nil {
			return nil, b.recordedEmbeddingBatchError(err)
		}
	}
	if err := b.ctx.Err(); err != nil {
		return nil, b.recordedEmbeddingBatchError(embeddingAbortedError(err))
	}
	return concatEmbeddings(results), nil
}

// concatEmbeddings joins the results of work items in order. It sizes the
// output once: appending each result to the last copy would make batches
// split into one group per input quadratic.
func concatEmbeddings(results [][]Embedding) []Embedding {
	total := 0
	for _, vectors := range results {
		total += len(vectors)
	}
	out := make([]Embedding, 0, total)
	for _, vectors := range results {
		out = append(out, vectors...)
	}
	return out
}

func (b *embeddingBatcher) cancelWithError(err error) {
	if err == nil {
		return
	}
	b.errMu.Lock()
	if b.firstErr == nil || (embeddingBatchCancellationError(b.firstErr) && !embeddingBatchCancellationError(err)) {
		b.firstErr = err
	}
	b.errMu.Unlock()
	b.cancel()
}

func (b *embeddingBatcher) recordedEmbeddingBatchError(fallback error) error {
	b.errMu.Lock()
	defer b.errMu.Unlock()
	if b.firstErr != nil {
		return b.firstErr
	}
	return fallback
}

func embeddingBatchCancellationError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (b *embeddingBatcher) embedOversizedSingleton(job embeddingBatchJob, attempt int, reason string) ([]Embedding, error) {
	parts := b.splitEmbeddingInput(job.text)
	if len(parts) < 2 {
		return nil, invalidEmbeddingOptionsError(b.model, "embedding input cannot be split further")
	}
	reported := job.reportedIndexes()
	partJobs := make([]embeddingBatchJob, 0, len(parts))
	for i, part := range parts {
		if b.config.Progress != nil {
			if err := b.progress(EmbeddingBatchProgress{
				Phase:        EmbeddingBatchPhaseSplit,
				Attempt:      attempt,
				BatchSize:    1,
				InputIndexes: reported,
				SplitPart:    i + 1,
				SplitTotal:   len(parts),
			}); err != nil {
				return nil, err
			}
		}
		partJobs = append(partJobs, embeddingBatchJob{text: part, indexes: []int{i}, inputIndexes: reported})
		b.addTrace(EmbeddingBatchTraceEvent{
			Phase:        EmbeddingBatchPhaseSplit,
			Attempt:      attempt,
			BatchSize:    1,
			BatchBytes:   len(part),
			InputIndexes: reported,
			SplitPart:    i + 1,
			SplitTotal:   len(parts),
			SplitReason:  reason,
		})
	}
	partVectors, err := b.embedJobs(partJobs, attempt)
	if err != nil {
		return nil, err
	}
	partVectors = orderEmbeddingsByIndex(partVectors)
	weights := make([]int, 0, len(parts))
	for _, part := range parts {
		weights = append(weights, utf8.RuneCountInString(part))
	}
	vector, err := weightedAverageEmbedding(partVectors, weights)
	if err != nil {
		return nil, err
	}
	out := make([]Embedding, 0, len(job.indexes))
	for _, index := range job.indexes {
		out = append(out, Embedding{Index: index, Vector: append([]float32(nil), vector...)})
	}
	return out, nil
}

func (b *embeddingBatcher) progress(progress EmbeddingBatchProgress) error {
	if b.config.Progress == nil {
		return nil
	}
	progress.InputIndexes = append([]int(nil), progress.InputIndexes...)
	return b.config.Progress(progress)
}

func (b *embeddingBatcher) addTrace(event EmbeddingBatchTraceEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	event.InputIndexes = append([]int(nil), event.InputIndexes...)
	event.ProviderAttempts = append([]EmbeddingAttempt(nil), event.ProviderAttempts...)
	b.summary.Trace = append(b.summary.Trace, event)
}

func (b *embeddingBatcher) splitJobsByLimits(jobs []embeddingBatchJob) ([][]embeddingBatchJob, bool) {
	maxInputs := b.maxBatchInputs()
	maxBytes := b.maxBatchBytes()
	if maxInputs == 0 && maxBytes == 0 {
		return nil, false
	}

	var groups [][]embeddingBatchJob
	var current []embeddingBatchJob
	currentBytes := 0
	for _, job := range jobs {
		jobBytes := len(job.text)
		overInputs := maxInputs > 0 && len(current) > 0 && len(current)+1 > maxInputs
		overBytes := maxBytes > 0 && len(current) > 0 && currentBytes+jobBytes > maxBytes
		if overInputs || overBytes {
			groups = append(groups, current)
			current = nil
			currentBytes = 0
		}
		current = append(current, job)
		currentBytes += jobBytes
	}
	if len(current) > 0 {
		groups = append(groups, current)
	}
	if len(groups) < 2 {
		return nil, false
	}
	b.addTrace(EmbeddingBatchTraceEvent{
		Phase:          EmbeddingBatchPhaseLimitSplit,
		BatchSize:      len(jobs),
		BatchBytes:     batchBytes(jobs),
		InputIndexes:   indexesForJobs(jobs),
		MaxBatchInputs: maxInputs,
		MaxBatchBytes:  maxBytes,
		SplitTotal:     len(groups),
		SplitReason:    "batch_limits",
	})
	return groups, true
}

func (b *embeddingBatcher) embedLimitSplitBatches(groups [][]embeddingBatchJob, attempt int) ([]Embedding, error) {
	work := make([]embeddingBatchWork, 0, len(groups))
	for i, group := range groups {
		i := i
		group := group
		work = append(work, func() ([]Embedding, error) {
			b.addTrace(EmbeddingBatchTraceEvent{
				Phase:          EmbeddingBatchPhaseLimitSplit,
				Attempt:        attempt,
				BatchSize:      len(group),
				BatchBytes:     batchBytes(group),
				InputIndexes:   indexesForJobs(group),
				MaxBatchInputs: b.maxBatchInputs(),
				MaxBatchBytes:  b.maxBatchBytes(),
				SplitPart:      i + 1,
				SplitTotal:     len(groups),
				SplitReason:    "batch_limits",
			})
			return b.embedJobs(group, attempt)
		})
	}
	return b.runEmbeddingWork(work)
}

// rejectUnsplitOversizedJobs fails before dispatch when an input exceeds the
// batch byte limit and the caller has not opted into splitting, which would
// average part vectors into a lossy synthetic embedding.
func (b *embeddingBatcher) rejectUnsplitOversizedJobs(jobs []embeddingBatchJob) error {
	if b.config.SplitOversized {
		return nil
	}
	for _, job := range jobs {
		if b.jobExceedsMaxBatchBytes(job) {
			return invalidEmbeddingOptionsError(b.model, fmt.Sprintf(
				"embedding input %d exceeds the %d-byte batch limit; enable SplitOversized to split and average it",
				job.reportedIndexes()[0], b.maxBatchBytes()))
		}
	}
	return nil
}

func (b *embeddingBatcher) jobExceedsMaxBatchBytes(job embeddingBatchJob) bool {
	maxBytes := b.maxBatchBytes()
	return maxBytes > 0 && len(job.text) > maxBytes
}

func (b *embeddingBatcher) maxBatchInputs() int {
	if b.config.MaxBatchInputs > 0 {
		return b.config.MaxBatchInputs
	}
	return b.model.MaxBatchInputs
}

func (b *embeddingBatcher) maxBatchBytes() int {
	if b.config.MaxBatchBytes > 0 {
		return b.config.MaxBatchBytes
	}
	return b.model.MaxBatchBytes
}

func (b *embeddingBatcher) resolveCachedJobs(jobs []embeddingBatchJob) ([]Embedding, []embeddingBatchJob, error) {
	if err := b.ctx.Err(); err != nil {
		return nil, nil, embeddingAbortedError(err)
	}
	if b.cache == nil && b.config.Cache == nil {
		return nil, jobs, nil
	}

	cached := make([]Embedding, 0, len(jobs))
	misses := make([]embeddingBatchJob, 0, len(jobs))
	for _, job := range jobs {
		if err := b.ctx.Err(); err != nil {
			return nil, nil, embeddingAbortedError(err)
		}
		if embedding, ok := b.cacheLoad(job.text); ok {
			if err := b.checkVectorDimension(len(embedding.Vector)); err != nil {
				return nil, nil, err
			}
			b.addCacheTrace(EmbeddingBatchPhaseCacheHit, job, job.cacheKey(b), true)
			cached = append(cached, expandCachedEmbedding(job, embedding)...)
			continue
		}
		if b.config.Cache == nil || job.cacheChecked {
			misses = append(misses, job)
			continue
		}
		key := job.cacheKey(b)
		b.addCacheTrace(EmbeddingBatchPhaseCacheLookup, job, key, false)
		embedding, ok, err := b.config.Cache.Get(key)
		if err != nil {
			return nil, nil, fmt.Errorf("embedding batch cache get: %w", err)
		}
		if ok {
			if err := b.checkVectorDimension(len(embedding.Vector)); err != nil {
				return nil, nil, err
			}
			b.cacheStoreLocal(job.text, embedding)
			b.addCacheTrace(EmbeddingBatchPhaseCacheHit, job, key, true)
			cached = append(cached, expandCachedEmbedding(job, embedding)...)
			continue
		}
		job.cacheChecked = true
		misses = append(misses, job)
	}
	if err := b.ctx.Err(); err != nil {
		return nil, nil, embeddingAbortedError(err)
	}
	return cached, misses, nil
}

func (b *embeddingBatcher) storeCache(jobs []embeddingBatchJob, embeddings []Embedding) error {
	if err := b.checkDimensions(embeddings); err != nil {
		return err
	}
	if b.cache == nil && b.config.Cache == nil {
		return nil
	}
	for i, job := range jobs {
		if err := b.ctx.Err(); err != nil {
			return embeddingAbortedError(err)
		}
		// The local and external caches each get their own copy: the vectors
		// themselves go to the caller.
		b.cacheStoreLocal(job.text, embeddings[i])
		if b.config.Cache != nil {
			key := job.cacheKey(b)
			if err := b.config.Cache.Set(key, cloneCachedEmbedding(embeddings[i])); err != nil {
				return fmt.Errorf("embedding batch cache set: %w", err)
			}
			b.addCacheTrace(EmbeddingBatchPhaseCacheStore, job, key, false)
		}
	}
	return nil
}

// cacheLoad reads from the in-process dedup cache under cacheMu. The cache is
// shared across the goroutines that embedSplitBatches launches when
// MaxParallelBatches is set, so all map access must be serialized.
func (b *embeddingBatcher) cacheLoad(text string) (Embedding, bool) {
	if b.cache == nil {
		return Embedding{}, false
	}
	b.cacheMu.Lock()
	if len(b.cache) == 0 {
		b.cacheMu.Unlock()
		return Embedding{}, false
	}
	embedding, ok := b.cache[text]
	b.cacheMu.Unlock()
	return embedding, ok
}

// cacheStoreLocal writes to the in-process dedup cache under cacheMu. It is a
// no-op when the in-process cache is disabled.
func (b *embeddingBatcher) cacheStoreLocal(text string, embedding Embedding) {
	if b.cache == nil {
		return
	}
	cloned := cloneCachedEmbedding(embedding)
	b.cacheMu.Lock()
	b.cache[text] = cloned
	b.cacheMu.Unlock()
}

func (b *embeddingBatcher) cacheKey(text string) EmbeddingCacheKey {
	var sum [sha256.Size]byte
	var chunk [256]byte
	if len(text) <= len(chunk) {
		n := copy(chunk[:], text)
		sum = sha256.Sum256(chunk[:n])
	} else {
		hasher := sha256.New()
		for i := 0; i < len(text); i += len(chunk) {
			n := copy(chunk[:], text[i:])
			_, _ = hasher.Write(chunk[:n])
		}
		hasher.Sum(sum[:0])
	}
	var encoded [sha256.Size * 2]byte
	hex.Encode(encoded[:], sum[:])
	return EmbeddingCacheKey{
		Version: 3, Namespace: b.config.CacheNamespace, ConfigurationSHA256: b.configurationSHA256,
		Provider:    b.model.Provider,
		API:         b.model.API,
		Model:       b.model.ID,
		Dimensions:  b.req.Dimensions,
		InputType:   b.req.InputType,
		InputSHA256: string(encoded[:]),
	}
}

func (b *embeddingBatcher) addCacheTrace(phase EmbeddingBatchPhase, job embeddingBatchJob, key EmbeddingCacheKey, hit bool) {
	b.addTrace(EmbeddingBatchTraceEvent{
		Phase:        phase,
		BatchSize:    1,
		BatchBytes:   len(job.text),
		InputIndexes: job.reportedIndexes(),
		CacheKey:     key,
		CacheHit:     hit,
	})
}

func expandCachedEmbedding(job embeddingBatchJob, embedding Embedding) []Embedding {
	out := make([]Embedding, 0, len(job.indexes))
	for _, index := range job.indexes {
		out = append(out, Embedding{Index: index, Vector: append([]float32(nil), embedding.Vector...)})
	}
	return out
}

func cloneCachedEmbedding(embedding Embedding) Embedding {
	return Embedding{Index: 0, Vector: append([]float32(nil), embedding.Vector...)}
}

func (b *embeddingBatcher) addResult(embeddings Embeddings) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.summary.RequestCount++
	b.addAttemptsLocked(embeddings.Attempts, 1)
	b.summary.VectorCount += len(embeddings.Vectors)
	if embeddings.Usage != nil {
		if b.summary.Usage == nil {
			b.summary.Usage = &Usage{}
		}
		b.summary.Usage.InputTokens += embeddings.Usage.InputTokens
		b.summary.Usage.OutputTokens += embeddings.Usage.OutputTokens
		b.summary.Usage.TotalTokens += embeddings.Usage.TotalTokens
		b.summary.Usage.ThinkingTokens += embeddings.Usage.ThinkingTokens
		b.summary.Usage.CacheReadInputTokens += embeddings.Usage.CacheReadInputTokens
		b.summary.Usage.CacheWriteInputTokens += embeddings.Usage.CacheWriteInputTokens
	}
	if embeddings.Cost != nil {
		if b.summary.Cost == nil {
			b.summary.Cost = &Cost{Currency: embeddings.Cost.Currency}
		}
		b.summary.Cost.InputCost += embeddings.Cost.InputCost
		b.summary.Cost.OutputCost += embeddings.Cost.OutputCost
		b.summary.Cost.CacheReadInputCost += embeddings.Cost.CacheReadInputCost
		b.summary.Cost.CacheWriteInputCost += embeddings.Cost.CacheWriteInputCost
		b.summary.Cost.TotalCost += embeddings.Cost.TotalCost
		if b.summary.Cost.Currency == "" {
			b.summary.Cost.Currency = embeddings.Cost.Currency
		}
	}
}

func (b *embeddingBatcher) addError(embeddings Embeddings) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.addAttemptsLocked(embeddings.Attempts, 1)
	b.summary.ErrorCount++
}

func (b *embeddingBatcher) addAttemptsLocked(attempts []EmbeddingAttempt, fallbackCount int) {
	if len(attempts) == 0 {
		b.summary.TotalRequestCount += fallbackCount
		return
	}
	b.summary.TotalRequestCount += len(attempts)
	b.summary.Attempts = append(b.summary.Attempts, attempts...)
	for _, attempt := range attempts {
		if attempt.StatusCode != 0 {
			if b.summary.StatusBuckets == nil {
				b.summary.StatusBuckets = make(map[int]int)
			}
			b.summary.StatusBuckets[attempt.StatusCode]++
		}
		if attempt.RequestID != "" {
			b.summary.RequestIDs = append(b.summary.RequestIDs, attempt.RequestID)
		}
	}
}

// batchSummary transfers ownership of the accumulated summary out of the
// short-lived batcher without deep-cloning its trace history.
func (b *embeddingBatcher) batchSummary() EmbeddingBatchSummary {
	b.mu.Lock()
	summary := b.summary
	b.summary = EmbeddingBatchSummary{}
	b.mu.Unlock()
	return summary
}

func inputsForJobs(jobs []embeddingBatchJob) []string {
	out := make([]string, 0, len(jobs))
	for _, job := range jobs {
		out = append(out, job.text)
	}
	return out
}

func batchBytes(jobs []embeddingBatchJob) int {
	total := 0
	for _, job := range jobs {
		total += len(job.text)
	}
	return total
}

// indexesForJobs returns the caller's input indexes the jobs cover, for
// progress and trace events.
func indexesForJobs(jobs []embeddingBatchJob) []int {
	total := 0
	for _, job := range jobs {
		total += len(job.reportedIndexes())
	}
	if total == 0 {
		return nil
	}
	out := make([]int, 0, total)
	for _, job := range jobs {
		out = append(out, job.reportedIndexes()...)
	}
	return out
}

func validateEmbeddingDimensions(vectors []Embedding, expected int) error {
	if len(vectors) == 0 {
		return nil
	}
	lengths := make([]int, len(vectors))
	for i, vector := range vectors {
		lengths[i] = len(vector.Vector)
	}
	if err := embeddingwire.ValidateDimensions(lengths, []int{expected}); err != nil {
		return &Error{Code: ErrorProviderResponse, Message: err.Error(), Err: ErrEmbeddingVectorDimensionMismatch}
	}
	return nil
}

// checkVectorDimension validates a single cached vector length without
// allocating intermediate slices.
func (b *embeddingBatcher) checkVectorDimension(length int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if length == 0 {
		return &Error{Code: ErrorProviderResponse, Message: "embedding vector 0 is empty", Err: ErrEmbeddingVectorDimensionMismatch}
	}
	if b.dimensions > 0 && length != b.dimensions {
		return &Error{
			Code:    ErrorProviderResponse,
			Message: fmt.Sprintf("embedding vector 0 has dimension %d, requested %d", length, b.dimensions),
			Err:     ErrEmbeddingVectorDimensionMismatch,
		}
	}
	b.dimensions = length
	return nil
}

// checkDimensions keeps independently dispatched batches and cache hits compatible.
// Earlier valid batches may already have written their cache entries.
func (b *embeddingBatcher) checkDimensions(vectors []Embedding) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := validateEmbeddingDimensions(vectors, b.dimensions); err != nil {
		return err
	}
	if len(vectors) > 0 {
		b.dimensions = len(vectors[0].Vector)
	}
	return nil
}

func embeddingsForJobs(jobs []embeddingBatchJob, embeddings Embeddings) ([]Embedding, error) {
	if len(embeddings.Vectors) != len(jobs) {
		return nil, fmt.Errorf("embedding provider returned %d vectors for %d inputs", len(embeddings.Vectors), len(jobs))
	}
	ordered := make([]Embedding, len(jobs))
	seen := make([]bool, len(jobs))
	for _, embedding := range embeddings.Vectors {
		if embedding.Index < 0 || embedding.Index >= len(jobs) {
			return nil, fmt.Errorf("embedding provider returned vector index %d for %d inputs", embedding.Index, len(jobs))
		}
		ordered[embedding.Index] = Embedding{
			Index:  embedding.Index,
			Vector: append([]float32(nil), embedding.Vector...),
		}
		seen[embedding.Index] = true
	}
	for i, ok := range seen {
		if !ok {
			return nil, fmt.Errorf("embedding provider did not return vector index %d", i)
		}
	}
	return ordered, nil
}

// expandJobEmbeddings gives each input index of a job its vector. The first
// index takes the job's vector, which embeddingsForJobs already copied from
// the provider; duplicate inputs get copies so no two results share memory.
func expandJobEmbeddings(jobs []embeddingBatchJob, embeddings []Embedding) []Embedding {
	out := make([]Embedding, 0, len(jobs))
	for i, job := range jobs {
		for n, index := range job.indexes {
			vector := embeddings[i].Vector
			if n > 0 {
				vector = append([]float32(nil), vector...)
			}
			out = append(out, Embedding{Index: index, Vector: vector})
		}
	}
	return out
}

func appendEmbeddingSlices(left, right []Embedding) []Embedding {
	out := make([]Embedding, 0, len(left)+len(right))
	out = append(out, left...)
	out = append(out, right...)
	return out
}

func validateEmbeddingBatchIndexes(vectors []Embedding, inputs int) error {
	if len(vectors) != inputs {
		return &Error{Code: ErrorProviderResponse, Message: fmt.Sprintf("embedding batch returned %d vectors for %d inputs", len(vectors), inputs)}
	}
	for i, vector := range vectors {
		if vector.Index != i {
			return &Error{Code: ErrorProviderResponse, Message: fmt.Sprintf("embedding batch missing or duplicate index %d", i)}
		}
	}
	return nil
}

func orderEmbeddingsByIndex(embeddings []Embedding) []Embedding {
	orderedAlready := true
	for i := 1; i < len(embeddings); i++ {
		if embeddings[i-1].Index > embeddings[i].Index {
			orderedAlready = false
			break
		}
	}
	if orderedAlready {
		return embeddings
	}
	ordered := append([]Embedding(nil), embeddings...)
	slices.SortStableFunc(ordered, func(a, b Embedding) int {
		return cmp.Compare(a.Index, b.Index)
	})
	return ordered
}

func (b *embeddingBatcher) splitEmbeddingInput(text string) []string {
	if utf8.ValidString(text) {
		splitByte, ok := b.splitByteOffsetUTF8(text)
		if !ok {
			return nil
		}
		return []string{text[:splitByte], text[splitByte:]}
	}
	runes := []rune(text)
	if len(runes) < 2 {
		return nil
	}
	mid := b.splitIndex(runes)
	return []string{string(runes[:mid]), string(runes[mid:])}
}

func (b *embeddingBatcher) splitByteOffsetUTF8(text string) (int, bool) {
	runeCount := utf8.RuneCountInString(text)
	if runeCount < 2 {
		return 0, false
	}
	mid := runeCount / 2
	preferNewline := b.config.SplitPolicy.PreferNewline
	preferWhitespace := b.config.SplitPolicy.PreferWhitespace
	if !preferNewline && !preferWhitespace {
		preferNewline = true
		preferWhitespace = true
	}

	midByte := 0
	bestNewlineDist := runeCount + 1
	bestNewlineByte := -1
	bestSpaceDist := runeCount + 1
	bestSpaceByte := -1

	runeIndex := 0
	for byteOffset, r := range text {
		endByte := byteOffset + utf8.RuneLen(r)
		splitPos := runeIndex + 1
		if splitPos == mid {
			midByte = endByte
		}
		if endByte < len(text) {
			dist := mid - splitPos
			if dist < 0 {
				dist = -dist
			}
			// Left-to-right scan visits mid-dist before mid+dist, so strictly
			// smaller distance preserves nearestSplitRune's left-first tie break.
			if preferNewline && r == '\n' && dist < bestNewlineDist {
				bestNewlineDist = dist
				bestNewlineByte = endByte
			}
			if preferWhitespace && unicode.IsSpace(r) && dist < bestSpaceDist {
				bestSpaceDist = dist
				bestSpaceByte = endByte
			}
		}
		runeIndex++
	}
	if bestNewlineByte > 0 {
		return bestNewlineByte, true
	}
	if bestSpaceByte > 0 {
		return bestSpaceByte, true
	}
	return midByte, true
}

func (b *embeddingBatcher) splitIndex(runes []rune) int {
	mid := len(runes) / 2
	preferNewline := b.config.SplitPolicy.PreferNewline
	preferWhitespace := b.config.SplitPolicy.PreferWhitespace
	if !preferNewline && !preferWhitespace {
		preferNewline = true
		preferWhitespace = true
	}
	if preferNewline {
		if index, ok := nearestSplitRune(runes, mid, func(r rune) bool { return r == '\n' }); ok {
			return index
		}
	}
	if preferWhitespace {
		if index, ok := nearestSplitRune(runes, mid, unicode.IsSpace); ok {
			return index
		}
	}
	return mid
}

func nearestSplitRune(runes []rune, mid int, match func(rune) bool) (int, bool) {
	for offset := 0; offset < len(runes); offset++ {
		left := mid - offset
		if left > 0 && left < len(runes) && match(runes[left-1]) {
			return left, true
		}
		right := mid + offset
		if right > 0 && right < len(runes) && match(runes[right-1]) {
			return right, true
		}
	}
	return 0, false
}

func weightedAverageEmbedding(vectors []Embedding, weights []int) ([]float32, error) {
	if len(vectors) == 0 {
		return nil, nil
	}
	dimensions := len(vectors[0].Vector)
	out := make([]float32, dimensions)
	sums := make([]float64, dimensions)
	totalWeight := 0
	for i, embedding := range vectors {
		if len(embedding.Vector) != dimensions {
			return nil, ErrEmbeddingVectorDimensionMismatch
		}
		weight := 1
		if i < len(weights) && weights[i] > 0 {
			weight = weights[i]
		}
		totalWeight += weight
		for j := range sums {
			sums[j] += float64(embedding.Vector[j]) * float64(weight)
		}
	}
	if totalWeight == 0 {
		return out, nil
	}
	for i := range out {
		out[i] = float32(sums[i] / float64(totalWeight))
	}
	return out, nil
}

func (c *Client) embeddingRequestOptions(opts []EmbeddingOption) Options {
	options := Options{
		HTTPClient: c.httpClient,
		Headers:    copyStringStringMap(c.defaultHeaders),
	}
	options = mergeOptions(options, c.defaultOptions)
	defaultCallbacks := options.ProviderAuthResolvers
	options.ProviderAuthResolvers = nil
	options = applyEmbeddingOptions(options, opts)
	requestCallbacks := options.ProviderAuthResolvers
	options.ProviderAuthResolvers = mergeProviderAuthResolvers(defaultCallbacks, requestCallbacks)
	clientResolver := c.clientAuthResolver()
	if options.AuthResolver != nil {
		clientResolver = options.AuthResolver
	}
	options.AuthResolver = ChainAuthResolver{
		Client:                   clientResolver,
		ProviderCallbacks:        requestCallbacks,
		DefaultProviderCallbacks: defaultCallbacks,
	}
	return options
}

func applyEmbeddingOptions(options Options, opts []EmbeddingOption) Options {
	for _, opt := range opts {
		if opt != nil {
			opt(&options)
		}
	}
	return options
}

func embeddingOptionFromOption(opt Option) EmbeddingOption {
	return func(options *Options) {
		if opt != nil {
			opt(options)
		}
	}
}

func validateEmbeddingOptions(model EmbeddingModel, req EmbeddingRequest, options Options) error {
	if len(req.Inputs) == 0 {
		return invalidEmbeddingOptionsError(model, "embedding inputs are required")
	}
	for _, input := range req.Inputs {
		if strings.TrimSpace(input) == "" {
			return invalidEmbeddingOptionsError(model, "embedding inputs must not be empty")
		}
	}
	if req.Dimensions < 0 {
		return invalidEmbeddingOptionsError(model, "embedding dimensions must be non-negative")
	}
	if req.InputType != "" && req.InputType != EmbeddingInputTypeQuery && req.InputType != EmbeddingInputTypeDocument {
		return invalidEmbeddingOptionsError(model, "embedding input type must be query or document")
	}
	if options.Timeout != nil && *options.Timeout < 0 {
		return invalidEmbeddingOptionsError(model, "timeout must be non-negative")
	}
	if options.MaxRetries != nil && *options.MaxRetries < 0 {
		return invalidEmbeddingOptionsError(model, "max retries must be non-negative")
	}
	if options.MaxRetryDelay != nil && *options.MaxRetryDelay < 0 {
		return invalidEmbeddingOptionsError(model, "max retry delay must be non-negative")
	}
	if options.OAuthMinimumValidity != nil && *options.OAuthMinimumValidity < 0 {
		return invalidEmbeddingOptionsError(model, "oauth minimum validity must be non-negative")
	}
	return nil
}

func invalidEmbeddingOptionsError(model EmbeddingModel, message string) error {
	return &Error{
		Code:     ErrorInvalidOptions,
		Message:  message,
		Provider: model.Provider,
		Model:    model.ID,
	}
}

func embeddingProviderNotFoundError(provider ProviderID, model ModelID) error {
	return &Error{
		Code:     ErrorProviderNotFound,
		Message:  "embedding provider is not registered",
		Provider: provider,
		Model:    model,
	}
}

func embeddingModelNotFoundError(provider ProviderID, model ModelID) error {
	return &Error{
		Code:     ErrorModelNotFound,
		Message:  "embedding model is not registered",
		Provider: provider,
		Model:    model,
	}
}

func embeddingAbortedError(err error) error {
	return &Error{
		Code:    ErrorAborted,
		Message: err.Error(),
		Err:     err,
	}
}

func finalEmbeddings(model EmbeddingModel, embeddings Embeddings) Embeddings {
	if embeddings.Model == "" {
		embeddings.Model = model.ID
	}
	if embeddings.Provider == "" {
		embeddings.Provider = model.Provider
	}
	if embeddings.Usage != nil && embeddings.Cost == nil {
		cost := CostForEmbeddingUsage(model, *embeddings.Usage)
		embeddings.Cost = &cost
	}
	return embeddings
}

// Only JSON request configuration is fingerprinted. Opaque identities belong in
// CacheNamespace; resolver objects, credentials, transports, and callbacks do not.
func embeddingConfigurationSHA256(model EmbeddingModel, req EmbeddingRequest, opts Options, config EmbeddingBatchConfig) (string, error) {
	fingerprint := struct {
		Model            EmbeddingModel
		Dimensions       int
		InputType        EmbeddingInputType
		ProviderMetadata map[string]any
		Metadata         map[string]any
		ProviderOptions  map[string]any
		SplitOversized   bool
		MaxBatchBytes    int
		SplitPolicy      EmbeddingSplitPolicy
	}{model, req.Dimensions, req.InputType, req.ProviderMetadata, opts.Metadata, opts.ProviderOptions[model.Provider], config.SplitOversized, config.MaxBatchBytes, config.SplitPolicy}
	data, err := json.Marshal(fingerprint)
	if err != nil {
		return "", invalidEmbeddingOptionsError(model, "embedding cache configuration must be JSON serializable")
	}
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum), nil
}
