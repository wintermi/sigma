// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wintermi/sigma"
)

type testTextProvider struct {
	api sigma.API
}

func (p testTextProvider) API() sigma.API {
	return p.api
}

func (p testTextProvider) Stream(ctx context.Context, model sigma.Model, req sigma.Request, opts sigma.Options) *sigma.Stream {
	stream, writer := sigma.NewStream(ctx)
	go func() {
		_ = writer.Done(ctx, sigma.AssistantMessage{
			Model:      model.ID,
			Provider:   model.Provider,
			StopReason: sigma.StopReasonEndTurn,
		})
	}()
	return stream
}

type multiAPIProvider struct {
	testTextProvider
	apis []sigma.API
}

func (p multiAPIProvider) AdditionalTextAPIs() []sigma.API { return p.apis }

func TestMultiAPIProviderUsesRegisteredRoutes(t *testing.T) {
	t.Parallel()
	registry := sigma.NewRegistry()
	model := sigma.Model{Provider: "gateway", ID: "model", API: sigma.APIOpenAIResponses}
	primary := testTextProvider{api: sigma.APIOpenAICompletions}
	gateway := multiAPIProvider{primary, []sigma.API{model.API}}
	if err := registry.RegisterTextProvider(model.Provider, gateway); err != nil {
		t.Fatal(err)
	}
	gateway.apis[0] = sigma.APIAnthropicMessages
	if err := registry.RegisterModel(model); err != nil {
		t.Fatal(err)
	}
	unsupported := sigma.Model{Provider: model.Provider, ID: "other", API: sigma.APIAnthropicMessages}
	if err := registry.RegisterModel(unsupported); err == nil {
		t.Fatal("accepted undeclared route")
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))
	if _, err := client.Complete(t.Context(), model, sigma.Request{}); err != nil {
		t.Fatal(err)
	}
	override := model
	override.API = primary.API()
	if _, err := client.Complete(t.Context(), override, sigma.Request{}); !errors.Is(err, sigma.ErrInvalidOptions) {
		t.Fatalf("caller changed the registered API: %v", err)
	}
	if err := registry.RegisterTextProvider(model.Provider, primary, sigma.WithOverride()); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Complete(t.Context(), model, sigma.Request{}); !errors.Is(err, sigma.ErrInvalidOptions) {
		t.Fatalf("stale route after replacement: %v", err)
	}
}

type testImageProvider struct {
	api sigma.ImageAPI
}

func (p testImageProvider) API() sigma.ImageAPI {
	return p.api
}

func (p testImageProvider) Generate(context.Context, sigma.ImageModel, sigma.ImageRequest, sigma.Options) (sigma.AssistantImages, error) {
	return sigma.AssistantImages{}, nil
}

type testEmbeddingProvider struct {
	api sigma.EmbeddingAPI
}

func (p testEmbeddingProvider) API() sigma.EmbeddingAPI {
	return p.api
}

func (p testEmbeddingProvider) Embed(context.Context, sigma.EmbeddingModel, sigma.EmbeddingRequest, sigma.Options) (sigma.Embeddings, error) {
	return sigma.Embeddings{}, nil
}

type testTextModelSource struct {
	mu     sync.Mutex
	models []sigma.Model
	err    error
}

type testCachedTextModelSource struct {
	testTextModelSource
	cachedModels []sigma.Model
	cachedErr    error
}

type blockingCachedTextModelSource struct {
	refreshStarted chan struct{}
	releaseRefresh chan struct{}
	refreshModels  []sigma.Model
	cachedModels   []sigma.Model
}

type testImageModelSource struct {
	mu     sync.Mutex
	models []sigma.ImageModel
	err    error
}

type testEmbeddingModelSource struct {
	mu     sync.Mutex
	models []sigma.EmbeddingModel
	err    error
}

func (s *testTextModelSource) TextModels(context.Context) ([]sigma.Model, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.err != nil {
		return nil, s.err
	}
	models := make([]sigma.Model, len(s.models))
	copy(models, s.models)
	return models, nil
}

func (s *testTextModelSource) Set(models ...sigma.Model) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.models = append([]sigma.Model(nil), models...)
}

func (s *testCachedTextModelSource) CachedTextModels(context.Context) ([]sigma.Model, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.cachedErr != nil {
		return nil, s.cachedErr
	}
	models := make([]sigma.Model, len(s.cachedModels))
	copy(models, s.cachedModels)
	return models, nil
}

func (s *testCachedTextModelSource) SetCached(models ...sigma.Model) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.cachedModels = append([]sigma.Model(nil), models...)
}

func (s *testCachedTextModelSource) SetCachedError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.cachedErr = err
}

func (s *blockingCachedTextModelSource) TextModels(context.Context) ([]sigma.Model, error) {
	close(s.refreshStarted)
	<-s.releaseRefresh
	return append([]sigma.Model(nil), s.refreshModels...), nil
}

func (s *blockingCachedTextModelSource) CachedTextModels(context.Context) ([]sigma.Model, error) {
	return append([]sigma.Model(nil), s.cachedModels...), nil
}

func (s *testImageModelSource) ImageModels(context.Context) ([]sigma.ImageModel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.err != nil {
		return nil, s.err
	}
	models := make([]sigma.ImageModel, len(s.models))
	copy(models, s.models)
	return models, nil
}

func (s *testImageModelSource) Set(models ...sigma.ImageModel) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.models = append([]sigma.ImageModel(nil), models...)
}

func (s *testEmbeddingModelSource) EmbeddingModels(context.Context) ([]sigma.EmbeddingModel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.err != nil {
		return nil, s.err
	}
	models := make([]sigma.EmbeddingModel, len(s.models))
	copy(models, s.models)
	return models, nil
}

func (s *testEmbeddingModelSource) Set(models ...sigma.EmbeddingModel) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.models = append([]sigma.EmbeddingModel(nil), models...)
}

func TestRegistryRegistersProvidersAndModelsInOrder(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	openAIText := testTextProvider{api: sigma.APIOpenAIResponses}
	openAIImage := testImageProvider{api: "openai-images"}
	openAIEmbedding := testEmbeddingProvider{api: sigma.EmbeddingAPIOpenAIEmbeddings}
	mistralText := testTextProvider{api: sigma.APIMistralConversations}

	if err := registry.RegisterTextProvider(sigma.ProviderOpenAI, openAIText); err != nil {
		t.Fatalf("RegisterTextProvider(openai) returned error: %v", err)
	}
	if err := registry.RegisterImageProvider(sigma.ProviderOpenAI, openAIImage); err != nil {
		t.Fatalf("RegisterImageProvider(openai) returned error: %v", err)
	}
	if err := registry.RegisterEmbeddingProvider(sigma.ProviderOpenAI, openAIEmbedding); err != nil {
		t.Fatalf("RegisterEmbeddingProvider(openai) returned error: %v", err)
	}
	if err := registry.RegisterTextProvider(sigma.ProviderMistral, mistralText); err != nil {
		t.Fatalf("RegisterTextProvider(mistral) returned error: %v", err)
	}
	if err := registry.RegisterModel(sigma.Model{
		ID:       "gpt-custom",
		Provider: sigma.ProviderOpenAI,
		API:      sigma.APIOpenAIResponses,
	}); err != nil {
		t.Fatalf("RegisterModel(openai) returned error: %v", err)
	}
	if err := registry.RegisterModel(sigma.Model{
		ID:       "mistral-custom",
		Provider: sigma.ProviderMistral,
		API:      sigma.APIMistralConversations,
	}); err != nil {
		t.Fatalf("RegisterModel(mistral) returned error: %v", err)
	}

	providers := registry.ListProviders()
	if got, want := len(providers), 2; got != want {
		t.Fatalf("provider count = %d, want %d", got, want)
	}
	if got, want := providers[0].ID, sigma.ProviderOpenAI; got != want {
		t.Fatalf("first provider = %q, want %q", got, want)
	}
	if got, want := providers[0].ImageAPI, sigma.ImageAPI("openai-images"); got != want {
		t.Fatalf("openai image api = %q, want %q", got, want)
	}
	if got, want := providers[0].EmbeddingAPI, sigma.EmbeddingAPIOpenAIEmbeddings; got != want {
		t.Fatalf("openai embedding api = %q, want %q", got, want)
	}
	if got, want := providers[1].ID, sigma.ProviderMistral; got != want {
		t.Fatalf("second provider = %q, want %q", got, want)
	}

	models := registry.ListModels()
	if got, want := []sigma.ModelID{models[0].ID, models[1].ID}, []sigma.ModelID{"gpt-custom", "mistral-custom"}; got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("model order = %v, want %v", got, want)
	}
}

func TestRegistryTextModelSourceDuplicateHandlingRequiresOverride(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic")
	source := &testTextModelSource{}
	if err := registry.RegisterTextModelSource(provider, source); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}
	if err := registry.RegisterTextModelSource(provider, source); err == nil {
		t.Fatal("duplicate text model source registration returned nil error")
	}
	if err := registry.RegisterTextModelSource(provider, source, sigma.WithOverride()); err != nil {
		t.Fatalf("override text model source registration returned error: %v", err)
	}
}

func TestRegistryRefreshTextModelsReplacesOnlySourceOwnedModels(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic")
	if err := registry.RegisterTextProvider(provider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	if err := registry.RegisterModel(sigma.Model{
		ID:       "manual",
		Provider: provider,
		API:      sigma.APIOpenAICompletions,
		Name:     "Manual",
	}); err != nil {
		t.Fatalf("RegisterModel(manual) returned error: %v", err)
	}
	source := &testTextModelSource{}
	source.Set(
		sigma.Model{ID: "source-old", Provider: provider, API: sigma.APIOpenAICompletions},
		sigma.Model{ID: "source-keep", Provider: provider, API: sigma.APIOpenAICompletions},
	)
	if err := registry.RegisterTextModelSource(provider, source); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}
	if err := registry.RefreshTextModels(context.Background(), provider); err != nil {
		t.Fatalf("first RefreshTextModels returned error: %v", err)
	}

	source.Set(
		sigma.Model{ID: "source-new", Provider: provider, API: sigma.APIOpenAICompletions},
		sigma.Model{ID: "source-keep", Provider: provider, API: sigma.APIOpenAICompletions, Name: "updated"},
	)
	if err := registry.RefreshTextModels(context.Background(), provider); err != nil {
		t.Fatalf("second RefreshTextModels returned error: %v", err)
	}

	models := registry.ListModels()
	got := make([]sigma.ModelID, 0, len(models))
	for _, model := range models {
		got = append(got, model.ID)
	}
	want := []sigma.ModelID{"manual", "source-new", "source-keep"}
	if len(got) != len(want) {
		t.Fatalf("model ids = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("model ids = %v, want %v", got, want)
		}
	}
	if _, ok := registry.Model(provider, "source-old"); ok {
		t.Fatal("stale source-owned model remained registered")
	}
	updated, ok := registry.Model(provider, "source-keep")
	if !ok {
		t.Fatal("updated source model was not registered")
	}
	if got, want := updated.Name, "updated"; got != want {
		t.Fatalf("updated source model name = %q, want %q", got, want)
	}
}

func TestRegistryRefreshTextModelsPreservesCallerOwnedConflicts(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic")
	if err := registry.RegisterTextProvider(provider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	manual := sigma.Model{ID: "manual", Provider: provider, API: sigma.APIOpenAICompletions, Name: "manual"}
	if err := registry.RegisterModel(manual); err != nil {
		t.Fatalf("RegisterModel(manual) returned error: %v", err)
	}
	source := &testTextModelSource{}
	source.Set(sigma.Model{ID: "manual", Provider: provider, API: sigma.APIOpenAICompletions, Name: "source"})
	if err := registry.RegisterTextModelSource(provider, source); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}

	if err := registry.RefreshTextModels(context.Background(), provider); err == nil {
		t.Fatal("RefreshTextModels with caller-owned id conflict returned nil error")
	}
	got, ok := registry.Model(provider, "manual")
	if !ok {
		t.Fatal("caller-owned model was removed after refresh conflict")
	}
	if got.Name != "manual" {
		t.Fatalf("caller-owned model name = %q, want manual", got.Name)
	}
}

func TestRegistryRegisterModelOverrideTakesSourceOwnership(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic")
	if err := registry.RegisterTextProvider(provider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	source := &testTextModelSource{}
	source.Set(sigma.Model{ID: "source", Provider: provider, API: sigma.APIOpenAICompletions, Name: "source"})
	if err := registry.RegisterTextModelSource(provider, source); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}
	if err := registry.RefreshTextModels(context.Background(), provider); err != nil {
		t.Fatalf("RefreshTextModels returned error: %v", err)
	}

	if err := registry.RegisterModel(sigma.Model{
		ID:       "source",
		Provider: provider,
		API:      sigma.APIOpenAICompletions,
		Name:     "manual",
	}, sigma.WithOverride()); err != nil {
		t.Fatalf("RegisterModel override returned error: %v", err)
	}
	if err := registry.RefreshTextModels(context.Background(), provider); err == nil {
		t.Fatal("RefreshTextModels after caller override returned nil conflict")
	}
	got, ok := registry.Model(provider, "source")
	if !ok {
		t.Fatal("caller-overridden source model was removed")
	}
	if got.Name != "manual" {
		t.Fatalf("model name = %q, want manual", got.Name)
	}
}

func TestRegistryRefreshTextModelsValidatesBeforeApplying(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic")
	if err := registry.RegisterTextProvider(provider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	source := &testTextModelSource{}
	source.Set(sigma.Model{ID: "good", Provider: provider, API: sigma.APIOpenAICompletions})
	if err := registry.RegisterTextModelSource(provider, source); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}
	if err := registry.RefreshTextModels(context.Background(), provider); err != nil {
		t.Fatalf("initial RefreshTextModels returned error: %v", err)
	}

	source.Set(
		sigma.Model{ID: "bad-api", Provider: provider, API: sigma.API("wrong-api")},
		sigma.Model{ID: "new", Provider: provider, API: sigma.APIOpenAICompletions},
	)
	if err := registry.RefreshTextModels(context.Background(), provider); err == nil {
		t.Fatal("RefreshTextModels with invalid model returned nil error")
	}
	if _, ok := registry.Model(provider, "good"); !ok {
		t.Fatal("existing source model was removed after failed refresh")
	}
	if _, ok := registry.Model(provider, "new"); ok {
		t.Fatal("new model from failed refresh was registered")
	}
}

func TestRegistryRefreshTextModelsRejectsDuplicateAndWrongProviderModels(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		models []sigma.Model
	}{
		{
			name: "duplicate model",
			models: []sigma.Model{
				{ID: "same", Provider: sigma.ProviderID("dynamic"), API: sigma.APIOpenAICompletions},
				{ID: "same", Provider: sigma.ProviderID("dynamic"), API: sigma.APIOpenAICompletions},
			},
		},
		{
			name: "wrong provider",
			models: []sigma.Model{
				{ID: "other", Provider: sigma.ProviderID("other"), API: sigma.APIOpenAICompletions},
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			registry := sigma.NewRegistry()
			provider := sigma.ProviderID("dynamic")
			if err := registry.RegisterTextProvider(provider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
				t.Fatalf("RegisterTextProvider returned error: %v", err)
			}
			source := &testTextModelSource{}
			source.Set(tt.models...)
			if err := registry.RegisterTextModelSource(provider, source); err != nil {
				t.Fatalf("RegisterTextModelSource returned error: %v", err)
			}
			if err := registry.RefreshTextModels(context.Background(), provider); err == nil {
				t.Fatal("RefreshTextModels returned nil error")
			}
			if got := len(registry.ListModels()); got != 0 {
				t.Fatalf("model count = %d, want 0", got)
			}
		})
	}
}

func TestRegistryRestoreTextModelsSkipsUnsupportedSourcesUnlessRequested(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	cachedProvider := sigma.ProviderID("cached")
	plainProvider := sigma.ProviderID("plain")
	for _, provider := range []sigma.ProviderID{cachedProvider, plainProvider} {
		if err := registry.RegisterTextProvider(provider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
			t.Fatalf("RegisterTextProvider(%s) returned error: %v", provider, err)
		}
	}
	cached := &testCachedTextModelSource{}
	cached.SetCached(sigma.Model{ID: "restored", Provider: cachedProvider, API: sigma.APIOpenAICompletions})
	if err := registry.RegisterTextModelSource(cachedProvider, cached); err != nil {
		t.Fatalf("RegisterTextModelSource(cached) returned error: %v", err)
	}
	if err := registry.RegisterTextModelSource(plainProvider, &testTextModelSource{}); err != nil {
		t.Fatalf("RegisterTextModelSource(plain) returned error: %v", err)
	}

	if err := registry.RestoreTextModels(context.Background()); err != nil {
		t.Fatalf("RestoreTextModels(all) returned error: %v", err)
	}
	if _, ok := registry.Model(cachedProvider, "restored"); !ok {
		t.Fatal("cached source model was not restored")
	}
	if err := registry.RestoreTextModels(context.Background(), plainProvider); err == nil {
		t.Fatal("RestoreTextModels(explicit unsupported source) returned nil")
	}
}

func TestRegistryRestoreTextModelsValidatesAndPreservesExistingModels(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("cached")
	if err := registry.RegisterTextProvider(provider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	source := &testCachedTextModelSource{}
	source.SetCached(sigma.Model{ID: "good", Provider: provider, API: sigma.APIOpenAICompletions})
	if err := registry.RegisterTextModelSource(provider, source); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}
	if err := registry.RestoreTextModels(context.Background(), provider); err != nil {
		t.Fatalf("initial RestoreTextModels returned error: %v", err)
	}

	source.SetCached(
		sigma.Model{ID: "bad-api", Provider: provider, API: sigma.API("wrong-api")},
		sigma.Model{ID: "new", Provider: provider, API: sigma.APIOpenAICompletions},
	)
	if err := registry.RestoreTextModels(context.Background(), provider); err == nil {
		t.Fatal("RestoreTextModels with invalid cached model returned nil")
	}
	if _, ok := registry.Model(provider, "good"); !ok {
		t.Fatal("existing source model was removed after invalid cached restore")
	}
	if _, ok := registry.Model(provider, "new"); ok {
		t.Fatal("new model from invalid cached restore was registered")
	}
}

func TestRegistryRestoreTextModelsPreservesCallerOwnedConflicts(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("cached")
	if err := registry.RegisterTextProvider(provider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	if err := registry.RegisterModel(sigma.Model{ID: "manual", Provider: provider, API: sigma.APIOpenAICompletions, Name: "manual"}); err != nil {
		t.Fatalf("RegisterModel returned error: %v", err)
	}
	source := &testCachedTextModelSource{}
	source.SetCached(sigma.Model{ID: "manual", Provider: provider, API: sigma.APIOpenAICompletions, Name: "cached"})
	if err := registry.RegisterTextModelSource(provider, source); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}

	if err := registry.RestoreTextModels(context.Background(), provider); err == nil {
		t.Fatal("RestoreTextModels with caller-owned conflict returned nil")
	}
	model, ok := registry.Model(provider, "manual")
	if !ok || model.Name != "manual" {
		t.Fatalf("caller-owned model after cached restore conflict = %#v, want manual model", model)
	}
}

func TestRegistryRefreshTextModelsSupportsMetadataOnlySources(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("metadata-only")
	source := &testTextModelSource{}
	source.Set(sigma.Model{ID: "listed", Provider: provider, API: sigma.APIOpenAICompletions})
	if err := registry.RegisterTextModelSource(provider, source, sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}
	if err := registry.RefreshTextModels(context.Background(), provider); err != nil {
		t.Fatalf("RefreshTextModels returned error: %v", err)
	}
	if _, ok := registry.Model(provider, "listed"); !ok {
		t.Fatal("metadata-only source model was not registered")
	}
}

func TestRegistryRefreshTextModelsJoinsErrorsAndAppliesSuccessfulSources(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	goodProvider := sigma.ProviderID("good")
	badProvider := sigma.ProviderID("bad")
	if err := registry.RegisterTextProvider(goodProvider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
		t.Fatalf("RegisterTextProvider(good) returned error: %v", err)
	}
	if err := registry.RegisterTextProvider(badProvider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
		t.Fatalf("RegisterTextProvider(bad) returned error: %v", err)
	}
	good := &testTextModelSource{}
	good.Set(sigma.Model{ID: "fresh", Provider: goodProvider, API: sigma.APIOpenAICompletions})
	bad := &testTextModelSource{err: context.Canceled}
	if err := registry.RegisterTextModelSource(goodProvider, good); err != nil {
		t.Fatalf("RegisterTextModelSource(good) returned error: %v", err)
	}
	if err := registry.RegisterTextModelSource(badProvider, bad); err != nil {
		t.Fatalf("RegisterTextModelSource(bad) returned error: %v", err)
	}

	if err := registry.RefreshTextModels(context.Background()); err == nil {
		t.Fatal("RefreshTextModels returned nil error")
	}
	if _, ok := registry.Model(goodProvider, "fresh"); !ok {
		t.Fatal("successful source was not applied when another source failed")
	}
}

func TestRegistryRefreshTextModelsCancellationLeavesExistingModels(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic")
	if err := registry.RegisterTextProvider(provider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	source := &testTextModelSource{}
	source.Set(sigma.Model{ID: "good", Provider: provider, API: sigma.APIOpenAICompletions})
	if err := registry.RegisterTextModelSource(provider, source); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}
	if err := registry.RefreshTextModels(context.Background(), provider); err != nil {
		t.Fatalf("initial RefreshTextModels returned error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := registry.RegisterTextModelSource(provider, sigma.TextModelSourceFunc(func(ctx context.Context) ([]sigma.Model, error) {
		return nil, ctx.Err()
	}), sigma.WithOverride()); err != nil {
		t.Fatalf("override RegisterTextModelSource returned error: %v", err)
	}
	if err := registry.RefreshTextModels(ctx, provider); err == nil {
		t.Fatal("RefreshTextModels with canceled context returned nil error")
	}
	if _, ok := registry.Model(provider, "good"); !ok {
		t.Fatal("existing source model was removed after canceled refresh")
	}
}

func TestClientRefreshTextModelsUpdatesConfiguredRegistry(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic")
	if err := registry.RegisterTextProvider(provider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	source := &testTextModelSource{}
	source.Set(sigma.Model{ID: "fresh", Provider: provider, API: sigma.APIOpenAICompletions})
	if err := registry.RegisterTextModelSource(provider, source); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}

	client := sigma.NewClient(sigma.WithRegistry(registry))
	if err := client.RefreshTextModels(context.Background(), provider); err != nil {
		t.Fatalf("client RefreshTextModels returned error: %v", err)
	}
	models := client.Models()
	if got, want := len(models), 1; got != want {
		t.Fatalf("client model count = %d, want %d", got, want)
	}
	if got, want := models[0].ID, sigma.ModelID("fresh"); got != want {
		t.Fatalf("client model id = %q, want %q", got, want)
	}
}

func TestRegistryImageModelSourceDuplicateHandlingRequiresOverride(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic-images")
	source := &testImageModelSource{}
	if err := registry.RegisterImageModelSource(provider, source); err != nil {
		t.Fatalf("RegisterImageModelSource returned error: %v", err)
	}
	if err := registry.RegisterImageModelSource(provider, source); err == nil {
		t.Fatal("duplicate image model source registration returned nil error")
	}
	if err := registry.RegisterImageModelSource(provider, source, sigma.WithOverride()); err != nil {
		t.Fatalf("override image model source registration returned error: %v", err)
	}
}

func TestRegistryRefreshImageModelsReplacesOnlySourceOwnedModels(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic-images")
	if err := registry.RegisterImageProvider(provider, testImageProvider{api: sigma.ImageAPIOpenAIImages}); err != nil {
		t.Fatalf("RegisterImageProvider returned error: %v", err)
	}
	if err := registry.RegisterImageModel(sigma.ImageModel{
		ID:       "manual",
		Provider: provider,
		API:      sigma.ImageAPIOpenAIImages,
		Name:     "Manual",
	}); err != nil {
		t.Fatalf("RegisterImageModel(manual) returned error: %v", err)
	}
	source := &testImageModelSource{}
	source.Set(
		sigma.ImageModel{ID: "source-old", Provider: provider, API: sigma.ImageAPIOpenAIImages},
		sigma.ImageModel{ID: "source-keep", Provider: provider, API: sigma.ImageAPIOpenAIImages},
	)
	if err := registry.RegisterImageModelSource(provider, source); err != nil {
		t.Fatalf("RegisterImageModelSource returned error: %v", err)
	}
	if err := registry.RefreshImageModels(context.Background(), provider); err != nil {
		t.Fatalf("first RefreshImageModels returned error: %v", err)
	}

	source.Set(
		sigma.ImageModel{ID: "source-new", Provider: provider, API: sigma.ImageAPIOpenAIImages},
		sigma.ImageModel{ID: "source-keep", Provider: provider, API: sigma.ImageAPIOpenAIImages, Name: "updated"},
	)
	if err := registry.RefreshImageModels(context.Background(), provider); err != nil {
		t.Fatalf("second RefreshImageModels returned error: %v", err)
	}

	models := registry.ListImageModels()
	got := make([]sigma.ModelID, 0, len(models))
	for _, model := range models {
		got = append(got, model.ID)
	}
	want := []sigma.ModelID{"manual", "source-new", "source-keep"}
	if len(got) != len(want) {
		t.Fatalf("image model ids = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("image model ids = %v, want %v", got, want)
		}
	}
	if _, ok := registry.ImageModel(provider, "source-old"); ok {
		t.Fatal("stale source-owned image model remained registered")
	}
	updated, ok := registry.ImageModel(provider, "source-keep")
	if !ok {
		t.Fatal("updated source image model was not registered")
	}
	if got, want := updated.Name, "updated"; got != want {
		t.Fatalf("updated source image model name = %q, want %q", got, want)
	}
}

func TestRegistryRefreshImageModelsPreservesCallerOwnedConflicts(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic-images")
	if err := registry.RegisterImageProvider(provider, testImageProvider{api: sigma.ImageAPIOpenAIImages}); err != nil {
		t.Fatalf("RegisterImageProvider returned error: %v", err)
	}
	manual := sigma.ImageModel{ID: "manual", Provider: provider, API: sigma.ImageAPIOpenAIImages, Name: "manual"}
	if err := registry.RegisterImageModel(manual); err != nil {
		t.Fatalf("RegisterImageModel(manual) returned error: %v", err)
	}
	source := &testImageModelSource{}
	source.Set(sigma.ImageModel{ID: "manual", Provider: provider, API: sigma.ImageAPIOpenAIImages, Name: "source"})
	if err := registry.RegisterImageModelSource(provider, source); err != nil {
		t.Fatalf("RegisterImageModelSource returned error: %v", err)
	}

	if err := registry.RefreshImageModels(context.Background(), provider); err == nil {
		t.Fatal("RefreshImageModels with caller-owned id conflict returned nil error")
	}
	got, ok := registry.ImageModel(provider, "manual")
	if !ok {
		t.Fatal("caller-owned image model was removed after refresh conflict")
	}
	if got.Name != "manual" {
		t.Fatalf("caller-owned image model name = %q, want manual", got.Name)
	}
}

func TestRegistryRegisterImageModelOverrideTakesSourceOwnership(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic-images")
	if err := registry.RegisterImageProvider(provider, testImageProvider{api: sigma.ImageAPIOpenAIImages}); err != nil {
		t.Fatalf("RegisterImageProvider returned error: %v", err)
	}
	source := &testImageModelSource{}
	source.Set(sigma.ImageModel{ID: "source", Provider: provider, API: sigma.ImageAPIOpenAIImages, Name: "source"})
	if err := registry.RegisterImageModelSource(provider, source); err != nil {
		t.Fatalf("RegisterImageModelSource returned error: %v", err)
	}
	if err := registry.RefreshImageModels(context.Background(), provider); err != nil {
		t.Fatalf("RefreshImageModels returned error: %v", err)
	}

	if err := registry.RegisterImageModel(sigma.ImageModel{
		ID:       "source",
		Provider: provider,
		API:      sigma.ImageAPIOpenAIImages,
		Name:     "manual",
	}, sigma.WithOverride()); err != nil {
		t.Fatalf("RegisterImageModel override returned error: %v", err)
	}
	if err := registry.RefreshImageModels(context.Background(), provider); err == nil {
		t.Fatal("RefreshImageModels after caller override returned nil conflict")
	}
	got, ok := registry.ImageModel(provider, "source")
	if !ok {
		t.Fatal("caller-overridden source image model was removed")
	}
	if got.Name != "manual" {
		t.Fatalf("image model name = %q, want manual", got.Name)
	}
}

func TestRegistryRefreshImageModelsValidatesBeforeApplying(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic-images")
	if err := registry.RegisterImageProvider(provider, testImageProvider{api: sigma.ImageAPIOpenAIImages}); err != nil {
		t.Fatalf("RegisterImageProvider returned error: %v", err)
	}
	source := &testImageModelSource{}
	source.Set(sigma.ImageModel{ID: "good", Provider: provider, API: sigma.ImageAPIOpenAIImages})
	if err := registry.RegisterImageModelSource(provider, source); err != nil {
		t.Fatalf("RegisterImageModelSource returned error: %v", err)
	}
	if err := registry.RefreshImageModels(context.Background(), provider); err != nil {
		t.Fatalf("initial RefreshImageModels returned error: %v", err)
	}

	source.Set(
		sigma.ImageModel{ID: "bad-api", Provider: provider, API: sigma.ImageAPIGoogleImages},
		sigma.ImageModel{ID: "new", Provider: provider, API: sigma.ImageAPIOpenAIImages},
	)
	if err := registry.RefreshImageModels(context.Background(), provider); err == nil {
		t.Fatal("RefreshImageModels with invalid image model returned nil error")
	}
	if _, ok := registry.ImageModel(provider, "good"); !ok {
		t.Fatal("existing source image model was removed after failed refresh")
	}
	if _, ok := registry.ImageModel(provider, "new"); ok {
		t.Fatal("new image model from failed refresh was registered")
	}
}

func TestRegistryRefreshImageModelsRejectsDuplicateAndWrongProviderModels(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		models []sigma.ImageModel
	}{
		{
			name: "duplicate image model",
			models: []sigma.ImageModel{
				{ID: "same", Provider: sigma.ProviderID("dynamic-images"), API: sigma.ImageAPIOpenAIImages},
				{ID: "same", Provider: sigma.ProviderID("dynamic-images"), API: sigma.ImageAPIOpenAIImages},
			},
		},
		{
			name: "wrong provider",
			models: []sigma.ImageModel{
				{ID: "other", Provider: sigma.ProviderID("other"), API: sigma.ImageAPIOpenAIImages},
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			registry := sigma.NewRegistry()
			provider := sigma.ProviderID("dynamic-images")
			if err := registry.RegisterImageProvider(provider, testImageProvider{api: sigma.ImageAPIOpenAIImages}); err != nil {
				t.Fatalf("RegisterImageProvider returned error: %v", err)
			}
			source := &testImageModelSource{}
			source.Set(tt.models...)
			if err := registry.RegisterImageModelSource(provider, source); err != nil {
				t.Fatalf("RegisterImageModelSource returned error: %v", err)
			}
			if err := registry.RefreshImageModels(context.Background(), provider); err == nil {
				t.Fatal("RefreshImageModels returned nil error")
			}
			if got := len(registry.ListImageModels()); got != 0 {
				t.Fatalf("image model count = %d, want 0", got)
			}
		})
	}
}

func TestRegistryRefreshImageModelsSupportsMetadataOnlySources(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("metadata-only-images")
	source := &testImageModelSource{}
	source.Set(sigma.ImageModel{ID: "listed", Provider: provider, API: sigma.ImageAPIOpenAIImages})
	if err := registry.RegisterImageModelSource(provider, source, sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("RegisterImageModelSource returned error: %v", err)
	}
	if err := registry.RefreshImageModels(context.Background(), provider); err != nil {
		t.Fatalf("RefreshImageModels returned error: %v", err)
	}
	if _, ok := registry.ImageModel(provider, "listed"); !ok {
		t.Fatal("metadata-only source image model was not registered")
	}
}

func TestRegistryRefreshImageModelsJoinsErrorsAndAppliesSuccessfulSources(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	goodProvider := sigma.ProviderID("good-images")
	badProvider := sigma.ProviderID("bad-images")
	if err := registry.RegisterImageProvider(goodProvider, testImageProvider{api: sigma.ImageAPIOpenAIImages}); err != nil {
		t.Fatalf("RegisterImageProvider(good) returned error: %v", err)
	}
	if err := registry.RegisterImageProvider(badProvider, testImageProvider{api: sigma.ImageAPIOpenAIImages}); err != nil {
		t.Fatalf("RegisterImageProvider(bad) returned error: %v", err)
	}
	good := &testImageModelSource{}
	good.Set(sigma.ImageModel{ID: "fresh", Provider: goodProvider, API: sigma.ImageAPIOpenAIImages})
	bad := &testImageModelSource{err: context.Canceled}
	if err := registry.RegisterImageModelSource(goodProvider, good); err != nil {
		t.Fatalf("RegisterImageModelSource(good) returned error: %v", err)
	}
	if err := registry.RegisterImageModelSource(badProvider, bad); err != nil {
		t.Fatalf("RegisterImageModelSource(bad) returned error: %v", err)
	}

	if err := registry.RefreshImageModels(context.Background()); err == nil {
		t.Fatal("RefreshImageModels returned nil error")
	}
	if _, ok := registry.ImageModel(goodProvider, "fresh"); !ok {
		t.Fatal("successful image source was not applied when another source failed")
	}
}

func TestRegistryRefreshImageModelsCancellationLeavesExistingModels(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic-images")
	if err := registry.RegisterImageProvider(provider, testImageProvider{api: sigma.ImageAPIOpenAIImages}); err != nil {
		t.Fatalf("RegisterImageProvider returned error: %v", err)
	}
	source := &testImageModelSource{}
	source.Set(sigma.ImageModel{ID: "good", Provider: provider, API: sigma.ImageAPIOpenAIImages})
	if err := registry.RegisterImageModelSource(provider, source); err != nil {
		t.Fatalf("RegisterImageModelSource returned error: %v", err)
	}
	if err := registry.RefreshImageModels(context.Background(), provider); err != nil {
		t.Fatalf("initial RefreshImageModels returned error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := registry.RegisterImageModelSource(provider, sigma.ImageModelSourceFunc(func(ctx context.Context) ([]sigma.ImageModel, error) {
		return nil, ctx.Err()
	}), sigma.WithOverride()); err != nil {
		t.Fatalf("override RegisterImageModelSource returned error: %v", err)
	}
	if err := registry.RefreshImageModels(ctx, provider); err == nil {
		t.Fatal("RefreshImageModels with canceled context returned nil error")
	}
	if _, ok := registry.ImageModel(provider, "good"); !ok {
		t.Fatal("existing source image model was removed after canceled refresh")
	}
}

func TestClientRefreshImageModelsUpdatesConfiguredRegistry(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic-images")
	if err := registry.RegisterImageProvider(provider, testImageProvider{api: sigma.ImageAPIOpenAIImages}); err != nil {
		t.Fatalf("RegisterImageProvider returned error: %v", err)
	}
	source := &testImageModelSource{}
	source.Set(sigma.ImageModel{ID: "fresh", Provider: provider, API: sigma.ImageAPIOpenAIImages})
	if err := registry.RegisterImageModelSource(provider, source); err != nil {
		t.Fatalf("RegisterImageModelSource returned error: %v", err)
	}

	client := sigma.NewClient(sigma.WithRegistry(registry))
	if err := client.RefreshImageModels(context.Background(), provider); err != nil {
		t.Fatalf("client RefreshImageModels returned error: %v", err)
	}
	models := client.ImageModels()
	if got, want := len(models), 1; got != want {
		t.Fatalf("client image model count = %d, want %d", got, want)
	}
	if got, want := models[0].ID, sigma.ModelID("fresh"); got != want {
		t.Fatalf("client image model id = %q, want %q", got, want)
	}
}

func TestRegistryEmbeddingModelSourceDuplicateHandlingRequiresOverride(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic-embeddings")
	source := &testEmbeddingModelSource{}
	if err := registry.RegisterEmbeddingModelSource(provider, source); err != nil {
		t.Fatalf("RegisterEmbeddingModelSource returned error: %v", err)
	}
	if err := registry.RegisterEmbeddingModelSource(provider, source); err == nil {
		t.Fatal("duplicate embedding model source registration returned nil error")
	}
	if err := registry.RegisterEmbeddingModelSource(provider, source, sigma.WithOverride()); err != nil {
		t.Fatalf("override embedding model source registration returned error: %v", err)
	}
}

func TestRegistryRefreshEmbeddingModelsReplacesOnlySourceOwnedModels(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic-embeddings")
	if err := registry.RegisterEmbeddingProvider(provider, testEmbeddingProvider{api: sigma.EmbeddingAPIOpenAIEmbeddings}); err != nil {
		t.Fatalf("RegisterEmbeddingProvider returned error: %v", err)
	}
	if err := registry.RegisterEmbeddingModel(sigma.EmbeddingModel{
		ID:       "manual",
		Provider: provider,
		API:      sigma.EmbeddingAPIOpenAIEmbeddings,
		Name:     "Manual",
	}); err != nil {
		t.Fatalf("RegisterEmbeddingModel(manual) returned error: %v", err)
	}
	source := &testEmbeddingModelSource{}
	source.Set(
		sigma.EmbeddingModel{ID: "source-old", Provider: provider, API: sigma.EmbeddingAPIOpenAIEmbeddings},
		sigma.EmbeddingModel{ID: "source-keep", Provider: provider, API: sigma.EmbeddingAPIOpenAIEmbeddings},
	)
	if err := registry.RegisterEmbeddingModelSource(provider, source); err != nil {
		t.Fatalf("RegisterEmbeddingModelSource returned error: %v", err)
	}
	if err := registry.RefreshEmbeddingModels(context.Background(), provider); err != nil {
		t.Fatalf("first RefreshEmbeddingModels returned error: %v", err)
	}

	source.Set(
		sigma.EmbeddingModel{ID: "source-new", Provider: provider, API: sigma.EmbeddingAPIOpenAIEmbeddings},
		sigma.EmbeddingModel{ID: "source-keep", Provider: provider, API: sigma.EmbeddingAPIOpenAIEmbeddings, Name: "updated"},
	)
	if err := registry.RefreshEmbeddingModels(context.Background(), provider); err != nil {
		t.Fatalf("second RefreshEmbeddingModels returned error: %v", err)
	}

	models := registry.ListEmbeddingModels()
	got := make([]sigma.ModelID, 0, len(models))
	for _, model := range models {
		got = append(got, model.ID)
	}
	want := []sigma.ModelID{"manual", "source-new", "source-keep"}
	if len(got) != len(want) {
		t.Fatalf("embedding model ids = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("embedding model ids = %v, want %v", got, want)
		}
	}
	if _, ok := registry.EmbeddingModel(provider, "source-old"); ok {
		t.Fatal("stale source-owned embedding model remained registered")
	}
	updated, ok := registry.EmbeddingModel(provider, "source-keep")
	if !ok {
		t.Fatal("updated source embedding model was not registered")
	}
	if got, want := updated.Name, "updated"; got != want {
		t.Fatalf("updated source embedding model name = %q, want %q", got, want)
	}
}

func TestRegistryRefreshEmbeddingModelsPreservesCallerOwnedConflicts(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic-embeddings")
	if err := registry.RegisterEmbeddingProvider(provider, testEmbeddingProvider{api: sigma.EmbeddingAPIOpenAIEmbeddings}); err != nil {
		t.Fatalf("RegisterEmbeddingProvider returned error: %v", err)
	}
	manual := sigma.EmbeddingModel{ID: "manual", Provider: provider, API: sigma.EmbeddingAPIOpenAIEmbeddings, Name: "manual"}
	if err := registry.RegisterEmbeddingModel(manual); err != nil {
		t.Fatalf("RegisterEmbeddingModel(manual) returned error: %v", err)
	}
	source := &testEmbeddingModelSource{}
	source.Set(sigma.EmbeddingModel{ID: "manual", Provider: provider, API: sigma.EmbeddingAPIOpenAIEmbeddings, Name: "source"})
	if err := registry.RegisterEmbeddingModelSource(provider, source); err != nil {
		t.Fatalf("RegisterEmbeddingModelSource returned error: %v", err)
	}

	if err := registry.RefreshEmbeddingModels(context.Background(), provider); err == nil {
		t.Fatal("RefreshEmbeddingModels with caller-owned id conflict returned nil error")
	}
	got, ok := registry.EmbeddingModel(provider, "manual")
	if !ok {
		t.Fatal("caller-owned embedding model was removed after refresh conflict")
	}
	if got.Name != "manual" {
		t.Fatalf("caller-owned embedding model name = %q, want manual", got.Name)
	}
}

func TestRegistryRegisterEmbeddingModelOverrideTakesSourceOwnership(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic-embeddings")
	if err := registry.RegisterEmbeddingProvider(provider, testEmbeddingProvider{api: sigma.EmbeddingAPIOpenAIEmbeddings}); err != nil {
		t.Fatalf("RegisterEmbeddingProvider returned error: %v", err)
	}
	source := &testEmbeddingModelSource{}
	source.Set(sigma.EmbeddingModel{ID: "source", Provider: provider, API: sigma.EmbeddingAPIOpenAIEmbeddings, Name: "source"})
	if err := registry.RegisterEmbeddingModelSource(provider, source); err != nil {
		t.Fatalf("RegisterEmbeddingModelSource returned error: %v", err)
	}
	if err := registry.RefreshEmbeddingModels(context.Background(), provider); err != nil {
		t.Fatalf("RefreshEmbeddingModels returned error: %v", err)
	}

	if err := registry.RegisterEmbeddingModel(sigma.EmbeddingModel{
		ID:       "source",
		Provider: provider,
		API:      sigma.EmbeddingAPIOpenAIEmbeddings,
		Name:     "manual",
	}, sigma.WithOverride()); err != nil {
		t.Fatalf("RegisterEmbeddingModel override returned error: %v", err)
	}
	if err := registry.RefreshEmbeddingModels(context.Background(), provider); err == nil {
		t.Fatal("RefreshEmbeddingModels after caller override returned nil conflict")
	}
	got, ok := registry.EmbeddingModel(provider, "source")
	if !ok {
		t.Fatal("caller-overridden source embedding model was removed")
	}
	if got.Name != "manual" {
		t.Fatalf("embedding model name = %q, want manual", got.Name)
	}
}

func TestRegistryRefreshEmbeddingModelsValidatesBeforeApplying(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic-embeddings")
	if err := registry.RegisterEmbeddingProvider(provider, testEmbeddingProvider{api: sigma.EmbeddingAPIOpenAIEmbeddings}); err != nil {
		t.Fatalf("RegisterEmbeddingProvider returned error: %v", err)
	}
	source := &testEmbeddingModelSource{}
	source.Set(sigma.EmbeddingModel{ID: "good", Provider: provider, API: sigma.EmbeddingAPIOpenAIEmbeddings})
	if err := registry.RegisterEmbeddingModelSource(provider, source); err != nil {
		t.Fatalf("RegisterEmbeddingModelSource returned error: %v", err)
	}
	if err := registry.RefreshEmbeddingModels(context.Background(), provider); err != nil {
		t.Fatalf("initial RefreshEmbeddingModels returned error: %v", err)
	}

	source.Set(
		sigma.EmbeddingModel{ID: "bad-api", Provider: provider, API: sigma.EmbeddingAPIGoogleEmbeddings},
		sigma.EmbeddingModel{ID: "new", Provider: provider, API: sigma.EmbeddingAPIOpenAIEmbeddings},
	)
	if err := registry.RefreshEmbeddingModels(context.Background(), provider); err == nil {
		t.Fatal("RefreshEmbeddingModels with invalid embedding model returned nil error")
	}
	if _, ok := registry.EmbeddingModel(provider, "good"); !ok {
		t.Fatal("existing source embedding model was removed after failed refresh")
	}
	if _, ok := registry.EmbeddingModel(provider, "new"); ok {
		t.Fatal("new embedding model from failed refresh was registered")
	}
}

func TestRegistryRefreshEmbeddingModelsRejectsDuplicateAndWrongProviderModels(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		models []sigma.EmbeddingModel
	}{
		{
			name: "duplicate embedding model",
			models: []sigma.EmbeddingModel{
				{ID: "same", Provider: sigma.ProviderID("dynamic-embeddings"), API: sigma.EmbeddingAPIOpenAIEmbeddings},
				{ID: "same", Provider: sigma.ProviderID("dynamic-embeddings"), API: sigma.EmbeddingAPIOpenAIEmbeddings},
			},
		},
		{
			name: "wrong provider",
			models: []sigma.EmbeddingModel{
				{ID: "other", Provider: sigma.ProviderID("other"), API: sigma.EmbeddingAPIOpenAIEmbeddings},
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			registry := sigma.NewRegistry()
			provider := sigma.ProviderID("dynamic-embeddings")
			if err := registry.RegisterEmbeddingProvider(provider, testEmbeddingProvider{api: sigma.EmbeddingAPIOpenAIEmbeddings}); err != nil {
				t.Fatalf("RegisterEmbeddingProvider returned error: %v", err)
			}
			source := &testEmbeddingModelSource{}
			source.Set(tt.models...)
			if err := registry.RegisterEmbeddingModelSource(provider, source); err != nil {
				t.Fatalf("RegisterEmbeddingModelSource returned error: %v", err)
			}
			if err := registry.RefreshEmbeddingModels(context.Background(), provider); err == nil {
				t.Fatal("RefreshEmbeddingModels returned nil error")
			}
			if got := len(registry.ListEmbeddingModels()); got != 0 {
				t.Fatalf("embedding model count = %d, want 0", got)
			}
		})
	}
}

func TestRegistryRefreshEmbeddingModelsSupportsMetadataOnlySources(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("metadata-only-embeddings")
	source := &testEmbeddingModelSource{}
	source.Set(sigma.EmbeddingModel{ID: "listed", Provider: provider, API: sigma.EmbeddingAPIOpenAIEmbeddings})
	if err := registry.RegisterEmbeddingModelSource(provider, source, sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("RegisterEmbeddingModelSource returned error: %v", err)
	}
	if err := registry.RefreshEmbeddingModels(context.Background(), provider); err != nil {
		t.Fatalf("RefreshEmbeddingModels returned error: %v", err)
	}
	if _, ok := registry.EmbeddingModel(provider, "listed"); !ok {
		t.Fatal("metadata-only source embedding model was not registered")
	}
}

func TestRegistryRefreshEmbeddingModelsJoinsErrorsAndAppliesSuccessfulSources(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	goodProvider := sigma.ProviderID("good-embeddings")
	badProvider := sigma.ProviderID("bad-embeddings")
	if err := registry.RegisterEmbeddingProvider(goodProvider, testEmbeddingProvider{api: sigma.EmbeddingAPIOpenAIEmbeddings}); err != nil {
		t.Fatalf("RegisterEmbeddingProvider(good) returned error: %v", err)
	}
	if err := registry.RegisterEmbeddingProvider(badProvider, testEmbeddingProvider{api: sigma.EmbeddingAPIOpenAIEmbeddings}); err != nil {
		t.Fatalf("RegisterEmbeddingProvider(bad) returned error: %v", err)
	}
	good := &testEmbeddingModelSource{}
	good.Set(sigma.EmbeddingModel{ID: "fresh", Provider: goodProvider, API: sigma.EmbeddingAPIOpenAIEmbeddings})
	bad := &testEmbeddingModelSource{err: context.Canceled}
	if err := registry.RegisterEmbeddingModelSource(goodProvider, good); err != nil {
		t.Fatalf("RegisterEmbeddingModelSource(good) returned error: %v", err)
	}
	if err := registry.RegisterEmbeddingModelSource(badProvider, bad); err != nil {
		t.Fatalf("RegisterEmbeddingModelSource(bad) returned error: %v", err)
	}

	if err := registry.RefreshEmbeddingModels(context.Background()); err == nil {
		t.Fatal("RefreshEmbeddingModels returned nil error")
	}
	if _, ok := registry.EmbeddingModel(goodProvider, "fresh"); !ok {
		t.Fatal("successful embedding source was not applied when another source failed")
	}
}

func TestRegistryRefreshEmbeddingModelsCancellationLeavesExistingModels(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic-embeddings")
	if err := registry.RegisterEmbeddingProvider(provider, testEmbeddingProvider{api: sigma.EmbeddingAPIOpenAIEmbeddings}); err != nil {
		t.Fatalf("RegisterEmbeddingProvider returned error: %v", err)
	}
	source := &testEmbeddingModelSource{}
	source.Set(sigma.EmbeddingModel{ID: "good", Provider: provider, API: sigma.EmbeddingAPIOpenAIEmbeddings})
	if err := registry.RegisterEmbeddingModelSource(provider, source); err != nil {
		t.Fatalf("RegisterEmbeddingModelSource returned error: %v", err)
	}
	if err := registry.RefreshEmbeddingModels(context.Background(), provider); err != nil {
		t.Fatalf("initial RefreshEmbeddingModels returned error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := registry.RegisterEmbeddingModelSource(provider, sigma.EmbeddingModelSourceFunc(func(ctx context.Context) ([]sigma.EmbeddingModel, error) {
		return nil, ctx.Err()
	}), sigma.WithOverride()); err != nil {
		t.Fatalf("override RegisterEmbeddingModelSource returned error: %v", err)
	}
	if err := registry.RefreshEmbeddingModels(ctx, provider); err == nil {
		t.Fatal("RefreshEmbeddingModels with canceled context returned nil error")
	}
	if _, ok := registry.EmbeddingModel(provider, "good"); !ok {
		t.Fatal("existing source embedding model was removed after canceled refresh")
	}
}

func TestClientRefreshEmbeddingModelsUpdatesConfiguredRegistry(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := sigma.ProviderID("dynamic-embeddings")
	if err := registry.RegisterEmbeddingProvider(provider, testEmbeddingProvider{api: sigma.EmbeddingAPIOpenAIEmbeddings}); err != nil {
		t.Fatalf("RegisterEmbeddingProvider returned error: %v", err)
	}
	source := &testEmbeddingModelSource{}
	source.Set(sigma.EmbeddingModel{ID: "fresh", Provider: provider, API: sigma.EmbeddingAPIOpenAIEmbeddings})
	if err := registry.RegisterEmbeddingModelSource(provider, source); err != nil {
		t.Fatalf("RegisterEmbeddingModelSource returned error: %v", err)
	}

	client := sigma.NewClient(sigma.WithRegistry(registry))
	if err := client.RefreshEmbeddingModels(context.Background(), provider); err != nil {
		t.Fatalf("client RefreshEmbeddingModels returned error: %v", err)
	}
	models := client.EmbeddingModels()
	if got, want := len(models), 1; got != want {
		t.Fatalf("client embedding model count = %d, want %d", got, want)
	}
	if got, want := models[0].ID, sigma.ModelID("fresh"); got != want {
		t.Fatalf("client embedding model id = %q, want %q", got, want)
	}
}

func TestRegistryDuplicateHandlingRequiresOverride(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	provider := testTextProvider{api: sigma.APIOpenAIResponses}
	if err := registry.RegisterTextProvider(sigma.ProviderOpenAI, provider); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	if err := registry.RegisterTextProvider(sigma.ProviderOpenAI, provider); err == nil {
		t.Fatal("duplicate provider registration returned nil error")
	}
	if err := registry.RegisterTextProvider(sigma.ProviderOpenAI, provider, sigma.WithOverride()); err != nil {
		t.Fatalf("override provider registration returned error: %v", err)
	}

	model := sigma.Model{
		ID:       "gpt-custom",
		Provider: sigma.ProviderOpenAI,
		API:      sigma.APIOpenAIResponses,
		Name:     "first",
	}
	if err := registry.RegisterModel(model); err != nil {
		t.Fatalf("RegisterModel returned error: %v", err)
	}
	model.Name = "second"
	if err := registry.RegisterModel(model); err == nil {
		t.Fatal("duplicate model registration returned nil error")
	}
	if err := registry.RegisterModel(model, sigma.WithOverride()); err != nil {
		t.Fatalf("override model registration returned error: %v", err)
	}

	got, ok := registry.Model(sigma.ProviderOpenAI, "gpt-custom")
	if !ok {
		t.Fatal("model was not registered")
	}
	if got.Name != "second" {
		t.Fatalf("model name = %q, want %q", got.Name, "second")
	}
	if got, want := len(registry.ListModels()), 1; got != want {
		t.Fatalf("model count = %d, want %d", got, want)
	}
}

func TestRegistryProviderAuthRegistrationCloneAndSnapshot(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	auth := sigma.ProviderAuth{
		APIKey: sigma.EnvironmentAPIKeyAuth("Test API key", "TEST_API_KEY"),
	}
	if err := registry.RegisterProviderAuth(sigma.ProviderOpenAI, auth); err != nil {
		t.Fatalf("RegisterProviderAuth returned error: %v", err)
	}
	if err := registry.RegisterProviderAuth(sigma.ProviderOpenAI, auth); err == nil {
		t.Fatal("duplicate provider auth registration returned nil error")
	}
	withOAuth := sigma.ProviderAuth{
		APIKey: sigma.EnvironmentAPIKeyAuth("Test API key", "TEST_API_KEY"),
		OAuth:  &sigma.OAuthAuth{Name: "Test OAuth", IsSubscription: true},
	}
	if err := registry.RegisterProviderAuth(sigma.ProviderOpenAI, withOAuth, sigma.WithOverride()); err != nil {
		t.Fatalf("override provider auth registration returned error: %v", err)
	}

	registered, ok := registry.ProviderAuth(sigma.ProviderOpenAI)
	if !ok {
		t.Fatal("provider auth was not registered")
	}
	if registered.APIKey == nil || registered.OAuth == nil {
		t.Fatalf("registered auth = %#v, want api-key and oauth", registered)
	}
	if !registered.OAuth.IsSubscription {
		t.Fatalf("registered oauth subscription = false, want true")
	}
	registered.APIKey.EnvVars[0] = "MUTATED"
	registered.OAuth.IsSubscription = false
	again, ok := registry.ProviderAuth(sigma.ProviderOpenAI)
	if !ok {
		t.Fatal("provider auth was not registered after mutation")
	}
	if got, want := again.APIKey.EnvVars[0], "TEST_API_KEY"; got != want {
		t.Fatalf("provider auth env var = %q, want %q", got, want)
	}
	if !again.OAuth.IsSubscription {
		t.Fatalf("provider auth oauth subscription changed through returned copy")
	}

	clone := registry.Clone()
	if err := clone.RegisterProviderAuth(sigma.ProviderAnthropic, auth); err != nil {
		t.Fatalf("clone RegisterProviderAuth returned error: %v", err)
	}
	if _, ok := registry.ProviderAuth(sigma.ProviderAnthropic); ok {
		t.Fatal("clone provider auth leaked into original registry")
	}

	listed := registry.ListProviderAuths()
	if got, want := len(listed), 1; got != want {
		t.Fatalf("listed provider auth count = %d, want %d", got, want)
	}
	if !listed[0].OAuthSubscription {
		t.Fatalf("listed oauth subscription = false, want true")
	}

	snapshot := registry.Snapshot()
	if got, want := len(snapshot.ProviderAuths), 1; got != want {
		t.Fatalf("snapshot provider auth count = %d, want %d", got, want)
	}
	if got := snapshot.ProviderAuths[0]; got.ID != sigma.ProviderOpenAI || !got.APIKey || !got.OAuth || !got.OAuthSubscription {
		t.Fatalf("snapshot provider auth = %#v, want openai api-key+oauth", got)
	}
}

func TestRegistryValidatesModelProviderAPI(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	model := sigma.Model{
		ID:       "gpt-custom",
		Provider: sigma.ProviderOpenAI,
		API:      sigma.APIOpenAIResponses,
	}
	if err := registry.RegisterModel(model); err == nil {
		t.Fatal("model with missing provider returned nil error")
	}
	if err := registry.RegisterModel(model, sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("metadata-only model registration returned error: %v", err)
	}
	if err := registry.RegisterTextProvider(sigma.ProviderMistral, testTextProvider{api: sigma.APIMistralConversations}); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	if err := registry.RegisterModel(sigma.Model{
		ID:       "wrong-api",
		Provider: sigma.ProviderMistral,
		API:      sigma.APIOpenAIResponses,
	}); err == nil {
		t.Fatal("model with mismatched provider api returned nil error")
	}
}

func TestRegistryAllowsCustomOpenAICompatibleModel(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	providerID := sigma.ProviderID("local-vllm")
	if err := registry.RegisterTextProvider(providerID, testTextProvider{api: sigma.APIOpenAIResponses}); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	if err := registry.RegisterModel(sigma.Model{
		ID:               "acme/llama-4",
		Provider:         providerID,
		API:              sigma.APIOpenAIResponses,
		ContextWindow:    131072,
		SupportsTools:    true,
		DefaultTransport: sigma.TransportSSE,
	}); err != nil {
		t.Fatalf("RegisterModel returned error: %v", err)
	}

	model, ok := registry.Model(providerID, "acme/llama-4")
	if !ok {
		t.Fatal("custom model was not registered")
	}
	if model.API != sigma.APIOpenAIResponses {
		t.Fatalf("custom model api = %q, want %q", model.API, sigma.APIOpenAIResponses)
	}
}

func TestRegistryImageModelRegistration(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	providerID := sigma.ProviderID("image-lab")
	imageAPI := sigma.ImageAPI("openai-images")
	if err := registry.RegisterImageProvider(providerID, testImageProvider{api: imageAPI}); err != nil {
		t.Fatalf("RegisterImageProvider returned error: %v", err)
	}
	if err := registry.RegisterImageModel(sigma.ImageModel{
		ID:               "image-custom",
		Provider:         providerID,
		API:              imageAPI,
		SupportedSizes:   []string{"1024x1024"},
		SupportedFormats: []string{"image/png"},
	}); err != nil {
		t.Fatalf("RegisterImageModel returned error: %v", err)
	}
	if err := registry.RegisterImageModel(sigma.ImageModel{
		ID:       "wrong-image-api",
		Provider: providerID,
		API:      "other-images",
	}); err == nil {
		t.Fatal("image model with mismatched api returned nil error")
	}

	model, ok := registry.ImageModel(providerID, "image-custom")
	if !ok {
		t.Fatal("image model was not registered")
	}
	if got, want := model.SupportedFormats[0], "image/png"; got != want {
		t.Fatalf("image format = %q, want %q", got, want)
	}
}

func TestRegistryEmbeddingModelRegistration(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	providerID := sigma.ProviderID("embedding-lab")
	embeddingAPI := sigma.EmbeddingAPI("openai-embeddings")
	if err := registry.RegisterEmbeddingProvider(providerID, testEmbeddingProvider{api: embeddingAPI}); err != nil {
		t.Fatalf("RegisterEmbeddingProvider returned error: %v", err)
	}
	if err := registry.RegisterEmbeddingModel(sigma.EmbeddingModel{
		ID:                  "embedding-custom",
		Provider:            providerID,
		API:                 embeddingAPI,
		DefaultDimensions:   1536,
		MaxInputTokens:      8192,
		InputCostPerMillion: 0.02,
		CostCurrency:        "USD",
	}); err != nil {
		t.Fatalf("RegisterEmbeddingModel returned error: %v", err)
	}
	if err := registry.RegisterEmbeddingModel(sigma.EmbeddingModel{
		ID:       "wrong-embedding-api",
		Provider: providerID,
		API:      "other-embeddings",
	}); err == nil {
		t.Fatal("embedding model with mismatched api returned nil error")
	}

	model, ok := registry.EmbeddingModel(providerID, "embedding-custom")
	if !ok {
		t.Fatal("embedding model was not registered")
	}
	if got, want := model.DefaultDimensions, 1536; got != want {
		t.Fatalf("default dimensions = %d, want %d", got, want)
	}
	snapshot := registry.Snapshot()
	if got, want := len(snapshot.EmbeddingModels), 1; got != want {
		t.Fatalf("snapshot embedding models = %d, want %d", got, want)
	}
}

func TestRegistryReturnsDefensiveModelCopies(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	model := sigma.Model{
		ID:             "gpt-custom",
		Provider:       sigma.ProviderOpenAI,
		API:            sigma.APIOpenAICompletions,
		ThinkingLevels: []sigma.ThinkingLevel{sigma.ThinkingLevelLow},
		UnsupportedThinkingLevels: []sigma.ThinkingLevel{
			sigma.ThinkingLevelOff,
		},
		CostTiers:        []sigma.ModelCostTier{{InputTokensAbove: 272_000, InputCostPerMillion: 2}},
		ProviderMetadata: nestedProviderMetadata(),
		OpenAIResponsesCompat: &sigma.OpenAIResponsesCompat{
			SupportsMaxOutputTokens: sigma.OpenAICompatUnsupported,
		},
		OpenAICompletionsCompat: &sigma.OpenAICompletionsCompat{
			SupportsGrammarTools: sigma.OpenAICompatSupported,
		},
		AnthropicMessagesCompat: &sigma.AnthropicMessagesCompat{
			AllowedFallbackModels: []sigma.AnthropicFallbackModel{{
				Model:     "claude-fallback",
				CostTiers: []sigma.ModelCostTier{{InputTokensAbove: 1000, InputCostPerMillion: 4}},
			}},
		},
	}
	if err := registry.RegisterModel(model, sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("RegisterModel returned error: %v", err)
	}
	mutateNestedProviderMetadata(model.ProviderMetadata)
	model.CostTiers[0].InputCostPerMillion = 20
	model.OpenAIResponsesCompat.SupportsMaxOutputTokens = sigma.OpenAICompatSupported
	model.OpenAICompletionsCompat.SupportsGrammarTools = sigma.OpenAICompatUnsupported
	model.AnthropicMessagesCompat.AllowedFallbackModels[0].Model = "mutated"
	model.AnthropicMessagesCompat.AllowedFallbackModels[0].CostTiers[0].InputCostPerMillion = 40

	listed := registry.ListModels()
	listed[0].ThinkingLevels[0] = sigma.ThinkingLevelHigh
	listed[0].UnsupportedThinkingLevels[0] = sigma.ThinkingLevelMedium
	listed[0].CostTiers[0].InputCostPerMillion = 20
	listed[0].OpenAIResponsesCompat.SupportsMaxOutputTokens = sigma.OpenAICompatSupported
	listed[0].OpenAICompletionsCompat.SupportsGrammarTools = sigma.OpenAICompatUnsupported
	listed[0].AnthropicMessagesCompat.AllowedFallbackModels[0].Model = "mutated"
	listed[0].AnthropicMessagesCompat.AllowedFallbackModels[0].CostTiers[0].InputCostPerMillion = 40
	listed[0].ProviderMetadata["family"] = "mutated"
	mutateNestedProviderMetadata(listed[0].ProviderMetadata)

	got, ok := registry.Model(sigma.ProviderOpenAI, "gpt-custom")
	if !ok {
		t.Fatal("model was not registered")
	}
	if got.ThinkingLevels[0] != sigma.ThinkingLevelLow {
		t.Fatalf("thinking level = %q, want %q", got.ThinkingLevels[0], sigma.ThinkingLevelLow)
	}
	if got.UnsupportedThinkingLevels[0] != sigma.ThinkingLevelOff {
		t.Fatalf("unsupported thinking level = %q, want %q", got.UnsupportedThinkingLevels[0], sigma.ThinkingLevelOff)
	}
	if got.OpenAICompletionsCompat == nil || got.OpenAICompletionsCompat.SupportsGrammarTools != sigma.OpenAICompatSupported {
		t.Fatalf("grammar tool compatibility = %#v, want supported", got.OpenAICompletionsCompat)
	}
	if fallback := got.AnthropicMessagesCompat.AllowedFallbackModels[0]; fallback.Model != "claude-fallback" || fallback.CostTiers[0].InputCostPerMillion != 4 {
		t.Fatalf("anthropic fallback metadata = %#v, want defensive copy", fallback)
	}
	if got.CostTiers[0].InputCostPerMillion != 2 {
		t.Fatalf("cost tier input rate = %v, want 2", got.CostTiers[0].InputCostPerMillion)
	}
	if got.ProviderMetadata["family"] != "gpt" {
		t.Fatalf("provider metadata family = %q, want %q", got.ProviderMetadata["family"], "gpt")
	}
	if got.OpenAIResponsesCompat.SupportsMaxOutputTokens != sigma.OpenAICompatUnsupported {
		t.Fatalf("Responses output-token compatibility mutated through a copy: %#v", got.OpenAIResponsesCompat)
	}
	assertNestedProviderMetadata(t, got.ProviderMetadata)

	got.ProviderMetadata["family"] = "mutated"
	got.CostTiers[0].InputCostPerMillion = 20
	got.OpenAIResponsesCompat.SupportsMaxOutputTokens = sigma.OpenAICompatSupported
	got.AnthropicMessagesCompat.AllowedFallbackModels[0].CostTiers[0].InputCostPerMillion = 40
	mutateNestedProviderMetadata(got.ProviderMetadata)
	got, ok = registry.Model(sigma.ProviderOpenAI, "gpt-custom")
	if !ok {
		t.Fatal("model was not registered")
	}
	if got.OpenAIResponsesCompat.SupportsMaxOutputTokens != sigma.OpenAICompatUnsupported {
		t.Fatalf("Responses output-token compatibility mutated through a copy: %#v", got.OpenAIResponsesCompat)
	}
	assertNestedProviderMetadata(t, got.ProviderMetadata)

	snapshot := registry.Snapshot()
	snapshot.Models[0].CostTiers[0].InputCostPerMillion = 20
	snapshot.Models[0].OpenAIResponsesCompat.SupportsMaxOutputTokens = sigma.OpenAICompatSupported
	snapshot.Models[0].AnthropicMessagesCompat.AllowedFallbackModels[0].CostTiers[0].InputCostPerMillion = 40
	snapshot.Models[0].ProviderMetadata["family"] = "mutated"
	mutateNestedProviderMetadata(snapshot.Models[0].ProviderMetadata)
	got, ok = registry.Model(sigma.ProviderOpenAI, "gpt-custom")
	if !ok {
		t.Fatal("model was not registered")
	}
	if got.OpenAIResponsesCompat.SupportsMaxOutputTokens != sigma.OpenAICompatUnsupported {
		t.Fatalf("Responses output-token compatibility mutated through a copy: %#v", got.OpenAIResponsesCompat)
	}
	assertNestedProviderMetadata(t, got.ProviderMetadata)

	clone := registry.Clone()
	cloned, ok := clone.Model(sigma.ProviderOpenAI, "gpt-custom")
	if !ok {
		t.Fatal("cloned model was not registered")
	}
	if cloned.OpenAIResponsesCompat.SupportsMaxOutputTokens != sigma.OpenAICompatUnsupported {
		t.Fatalf("cloned Responses compatibility = %#v", cloned.OpenAIResponsesCompat)
	}
	cloned.ProviderMetadata["family"] = "mutated"
	cloned.CostTiers[0].InputCostPerMillion = 20
	cloned.OpenAIResponsesCompat.SupportsMaxOutputTokens = sigma.OpenAICompatSupported
	cloned.OpenAICompletionsCompat.SupportsGrammarTools = sigma.OpenAICompatUnsupported
	cloned.AnthropicMessagesCompat.AllowedFallbackModels[0].CostTiers[0].InputCostPerMillion = 40
	mutateNestedProviderMetadata(cloned.ProviderMetadata)
	got, ok = registry.Model(sigma.ProviderOpenAI, "gpt-custom")
	if !ok {
		t.Fatal("model was not registered")
	}
	if got.CostTiers[0].InputCostPerMillion != 2 {
		t.Fatalf("cloned cost tier input rate leaked into original: %v", got.CostTiers[0].InputCostPerMillion)
	}
	if got.OpenAICompletionsCompat.SupportsGrammarTools != sigma.OpenAICompatSupported {
		t.Fatalf("cloned grammar compatibility leaked into original: %#v", got.OpenAICompletionsCompat)
	}
	if got.AnthropicMessagesCompat.AllowedFallbackModels[0].CostTiers[0].InputCostPerMillion != 4 {
		t.Fatalf("cloned fallback pricing leaked into original: %#v", got.AnthropicMessagesCompat)
	}
	if got.OpenAIResponsesCompat.SupportsMaxOutputTokens != sigma.OpenAICompatUnsupported {
		t.Fatalf("Responses output-token compatibility mutated through a copy: %#v", got.OpenAIResponsesCompat)
	}
	assertNestedProviderMetadata(t, got.ProviderMetadata)
	cloned, ok = clone.Model(sigma.ProviderOpenAI, "gpt-custom")
	if !ok {
		t.Fatal("cloned model was not registered")
	}
	assertNestedProviderMetadata(t, cloned.ProviderMetadata)
}

func TestRegistryReturnsDefensiveImageAndEmbeddingMetadataCopies(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	if err := registry.RegisterImageModel(sigma.ImageModel{
		ID:               "image-custom",
		Provider:         sigma.ProviderOpenAI,
		API:              sigma.ImageAPIOpenAIImages,
		ProviderMetadata: nestedProviderMetadata(),
	}, sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("RegisterImageModel returned error: %v", err)
	}
	if err := registry.RegisterEmbeddingModel(sigma.EmbeddingModel{
		ID:               "embedding-custom",
		Provider:         sigma.ProviderOpenAI,
		API:              sigma.EmbeddingAPIOpenAIEmbeddings,
		ProviderMetadata: nestedProviderMetadata(),
	}, sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("RegisterEmbeddingModel returned error: %v", err)
	}

	images := registry.ListImageModels()
	mutateNestedProviderMetadata(images[0].ProviderMetadata)
	image, ok := registry.ImageModel(sigma.ProviderOpenAI, "image-custom")
	if !ok {
		t.Fatal("image model was not registered")
	}
	assertNestedProviderMetadata(t, image.ProviderMetadata)

	embeddings := registry.ListEmbeddingModels()
	mutateNestedProviderMetadata(embeddings[0].ProviderMetadata)
	embedding, ok := registry.EmbeddingModel(sigma.ProviderOpenAI, "embedding-custom")
	if !ok {
		t.Fatal("embedding model was not registered")
	}
	assertNestedProviderMetadata(t, embedding.ProviderMetadata)
}

func nestedProviderMetadata() map[string]any {
	return map[string]any{
		"family":  "gpt",
		"nested":  map[string]any{"inner": "kept"},
		"items":   []any{map[string]any{"value": "kept"}},
		"strings": []string{"kept"},
		"headers": map[string]string{"x-test": "kept"},
		"schema": sigma.Schema{
			"properties": map[string]any{
				"field": map[string]any{"type": "string"},
			},
		},
	}
}

func mutateNestedProviderMetadata(metadata map[string]any) {
	metadata["nested"].(map[string]any)["inner"] = "mutated"
	metadata["items"].([]any)[0].(map[string]any)["value"] = "mutated"
	metadata["strings"].([]string)[0] = "mutated"
	metadata["headers"].(map[string]string)["x-test"] = "mutated"
	schema := metadata["schema"].(sigma.Schema)
	properties := schema["properties"].(map[string]any)
	properties["field"].(map[string]any)["type"] = "number"
}

func assertNestedProviderMetadata(t *testing.T, metadata map[string]any) {
	t.Helper()

	if got, want := metadata["family"], "gpt"; got != want {
		t.Fatalf("provider metadata family = %q, want %q", got, want)
	}
	if got, want := metadata["nested"].(map[string]any)["inner"], "kept"; got != want {
		t.Fatalf("nested metadata = %q, want %q", got, want)
	}
	if got, want := metadata["items"].([]any)[0].(map[string]any)["value"], "kept"; got != want {
		t.Fatalf("metadata item = %q, want %q", got, want)
	}
	if got, want := metadata["strings"].([]string)[0], "kept"; got != want {
		t.Fatalf("metadata string = %q, want %q", got, want)
	}
	if got, want := metadata["headers"].(map[string]string)["x-test"], "kept"; got != want {
		t.Fatalf("metadata header = %q, want %q", got, want)
	}
	schema := metadata["schema"].(sigma.Schema)
	properties := schema["properties"].(map[string]any)
	if got, want := properties["field"].(map[string]any)["type"], "string"; got != want {
		t.Fatalf("metadata schema type = %q, want %q", got, want)
	}
}

func TestRegistryIsolation(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	if err := registry.RegisterModel(sigma.Model{
		ID:       "custom-only",
		Provider: sigma.ProviderCustom,
		API:      sigma.APIOpenAICompletions,
	}, sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("RegisterModel returned error: %v", err)
	}

	clone := registry.Clone()
	if err := clone.RegisterModel(sigma.Model{
		ID:       "clone-only",
		Provider: sigma.ProviderCustom,
		API:      sigma.APIOpenAICompletions,
	}, sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("clone RegisterModel returned error: %v", err)
	}

	if _, ok := registry.Model(sigma.ProviderCustom, "clone-only"); ok {
		t.Fatal("clone model leaked into original registry")
	}
	if _, ok := sigma.DefaultRegistry().Model(sigma.ProviderCustom, "custom-only"); ok {
		t.Fatal("custom model leaked into default registry")
	}

	client := sigma.New(sigma.WithRegistry(registry))
	if _, ok := client.Registry().Model(sigma.ProviderCustom, "custom-only"); !ok {
		t.Fatal("client did not use configured registry")
	}
}

func TestDefaultRegistryHasBuiltInMetadata(t *testing.T) {
	t.Parallel()

	registry := sigma.DefaultRegistry()
	if _, ok := registry.Model(sigma.ProviderOpenAI, "gpt-4o-mini"); !ok {
		t.Fatal("default registry missing built-in text model metadata")
	}
	if _, ok := registry.ImageModel(sigma.ProviderOpenAI, "gpt-image-2"); !ok {
		t.Fatal("default registry missing built-in image model metadata")
	}
	if _, ok := registry.EmbeddingModel(sigma.ProviderOpenAI, "text-embedding-3-small"); !ok {
		t.Fatal("default registry missing built-in embedding model metadata")
	}

	if err := registry.RegisterModel(sigma.Model{
		ID:       "test-only",
		Provider: sigma.ProviderCustom,
		API:      sigma.APIOpenAICompletions,
	}, sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("RegisterModel returned error: %v", err)
	}
	if _, ok := sigma.DefaultRegistry().Model(sigma.ProviderCustom, "test-only"); ok {
		t.Fatal("mutating default registry clone changed package default registry")
	}
}

func TestZeroValueRegistryReadsAndClone(t *testing.T) {
	t.Parallel()

	registry := new(sigma.Registry)
	if _, ok := registry.TextProvider(sigma.ProviderCustom); ok {
		t.Fatal("zero-value registry unexpectedly returned a text provider")
	}
	if _, ok := registry.ProviderAuth(sigma.ProviderCustom); ok {
		t.Fatal("zero-value registry unexpectedly returned provider auth")
	}
	if _, ok := registry.Model(sigma.ProviderCustom, "missing"); ok {
		t.Fatal("zero-value registry unexpectedly returned a text model")
	}
	if _, ok := registry.ImageModel(sigma.ProviderCustom, "missing"); ok {
		t.Fatal("zero-value registry unexpectedly returned an image model")
	}
	if _, ok := registry.EmbeddingModel(sigma.ProviderCustom, "missing"); ok {
		t.Fatal("zero-value registry unexpectedly returned an embedding model")
	}
	if got := registry.Snapshot(); len(got.Providers)+len(got.Models)+len(got.ImageModels)+len(got.EmbeddingModels) != 0 {
		t.Fatalf("zero-value registry snapshot = %#v, want empty", got)
	}
	clone := registry.Clone()
	if clone == nil || len(clone.ListModels()) != 0 {
		t.Fatalf("zero-value registry clone = %#v, want initialized empty registry", clone)
	}
	if err := registry.RegisterModel(sigma.Model{
		ID:       "zero-value-model",
		Provider: sigma.ProviderCustom,
		API:      sigma.APIOpenAICompletions,
	}, sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("zero-value registry RegisterModel returned error: %v", err)
	}
}

func TestRegistryConcurrentReads(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	if err := registry.RegisterModel(sigma.Model{
		ID:       "gpt-custom",
		Provider: sigma.ProviderOpenAI,
		API:      sigma.APIOpenAIResponses,
	}, sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("RegisterModel returned error: %v", err)
	}

	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				if _, ok := registry.Model(sigma.ProviderOpenAI, "gpt-custom"); !ok {
					t.Error("registered model was not found")
				}
				if got := len(registry.ListModels()); got != 1 {
					t.Errorf("model count = %d, want 1", got)
				}
				_ = registry.Snapshot()
			}
		}()
	}
	wg.Wait()
}

func TestRegistryLatestTextModelRefreshWins(t *testing.T) {
	t.Parallel()

	provider := sigma.ProviderID("latest-text-source")
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	source := sigma.TextModelSourceFunc(func(context.Context) ([]sigma.Model, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
			return []sigma.Model{{ID: "stale", Provider: provider, API: sigma.APIOpenAICompletions}}, nil
		}
		return []sigma.Model{
			{ID: "fresh-first", Provider: provider, API: sigma.APIOpenAICompletions},
			{ID: "fresh-second", Provider: provider, API: sigma.APIOpenAICompletions},
		}, nil
	})

	registry := sigma.NewRegistry()
	if err := registry.RegisterTextProvider(provider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	if err := registry.RegisterModel(sigma.Model{ID: "manual", Provider: provider, API: sigma.APIOpenAICompletions}); err != nil {
		t.Fatalf("RegisterModel returned error: %v", err)
	}
	if err := registry.RegisterTextModelSource(provider, source); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}

	staleErr := make(chan error, 1)
	go func() { staleErr <- registry.RefreshTextModels(context.Background(), provider) }()
	waitForModelRefreshStart(t, started)
	if err := registry.RefreshTextModels(context.Background(), provider); err != nil {
		t.Fatalf("newer RefreshTextModels returned error: %v", err)
	}
	close(release)
	if err := waitForModelRefreshError(t, staleErr); err == nil || !strings.Contains(err.Error(), "superseded by newer refresh") {
		t.Fatalf("older RefreshTextModels error = %v, want superseded conflict", err)
	}

	models := registry.ListModels()
	got := make([]sigma.ModelID, 0, len(models))
	for _, model := range models {
		got = append(got, model.ID)
	}
	want := []sigma.ModelID{"manual", "fresh-first", "fresh-second"}
	if len(got) != len(want) {
		t.Fatalf("model ids = %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("model ids = %v, want %v", got, want)
		}
	}
}

func TestRegistryFailedNewerTextRefreshStillSupersedesOlderRefresh(t *testing.T) {
	t.Parallel()

	provider := sigma.ProviderID("failed-latest-text-source")
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	source := sigma.TextModelSourceFunc(func(context.Context) ([]sigma.Model, error) {
		switch calls.Add(1) {
		case 1:
			return []sigma.Model{{ID: "baseline", Provider: provider, API: sigma.APIOpenAICompletions}}, nil
		case 2:
			close(started)
			<-release
			return []sigma.Model{{ID: "stale", Provider: provider, API: sigma.APIOpenAICompletions}}, nil
		default:
			return nil, context.DeadlineExceeded
		}
	})

	registry := sigma.NewRegistry()
	if err := registry.RegisterTextProvider(provider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	if err := registry.RegisterTextModelSource(provider, source); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}
	if err := registry.RefreshTextModels(context.Background(), provider); err != nil {
		t.Fatalf("initial RefreshTextModels returned error: %v", err)
	}

	staleErr := make(chan error, 1)
	go func() { staleErr <- registry.RefreshTextModels(context.Background(), provider) }()
	waitForModelRefreshStart(t, started)
	if err := registry.RefreshTextModels(context.Background(), provider); err == nil {
		t.Fatal("newer failed RefreshTextModels returned nil error")
	}
	close(release)
	if err := waitForModelRefreshError(t, staleErr); err == nil || !strings.Contains(err.Error(), "superseded by newer refresh") {
		t.Fatalf("older RefreshTextModels error = %v, want superseded conflict", err)
	}
	if _, ok := registry.Model(provider, "baseline"); !ok {
		t.Fatal("baseline model was removed after newer refresh failed")
	}
	if _, ok := registry.Model(provider, "stale"); ok {
		t.Fatal("superseded model was published after newer refresh failed")
	}
}

func TestRegistryTextRestoreSupersedesOlderRefresh(t *testing.T) {
	t.Parallel()

	provider := sigma.ProviderID("refresh-restore-text-source")
	started := make(chan struct{})
	release := make(chan struct{})
	source := &blockingCachedTextModelSource{
		refreshStarted: started,
		releaseRefresh: release,
		refreshModels:  []sigma.Model{{ID: "network", Provider: provider, API: sigma.APIOpenAICompletions}},
		cachedModels:   []sigma.Model{{ID: "cached", Provider: provider, API: sigma.APIOpenAICompletions}},
	}

	registry := sigma.NewRegistry()
	if err := registry.RegisterTextProvider(provider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	if err := registry.RegisterTextModelSource(provider, source); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}

	refreshErr := make(chan error, 1)
	go func() { refreshErr <- registry.RefreshTextModels(context.Background(), provider) }()
	waitForModelRefreshStart(t, started)
	if err := registry.RestoreTextModels(context.Background(), provider); err != nil {
		t.Fatalf("newer RestoreTextModels returned error: %v", err)
	}
	close(release)
	if err := waitForModelRefreshError(t, refreshErr); err == nil || !strings.Contains(err.Error(), "superseded by newer refresh") {
		t.Fatalf("older RefreshTextModels error = %v, want superseded conflict", err)
	}
	if _, ok := registry.Model(provider, "cached"); !ok {
		t.Fatal("cached model was not retained after superseding refresh")
	}
	if _, ok := registry.Model(provider, "network"); ok {
		t.Fatal("superseded network model was published")
	}
}

func TestRegistryRestoreAllDoesNotSupersedeUnsupportedTextSourceRefresh(t *testing.T) {
	t.Parallel()

	provider := sigma.ProviderID("non-cached-refresh-source")
	started := make(chan struct{})
	release := make(chan struct{})
	source := sigma.TextModelSourceFunc(func(context.Context) ([]sigma.Model, error) {
		close(started)
		<-release
		return []sigma.Model{{ID: "network", Provider: provider, API: sigma.APIOpenAICompletions}}, nil
	})

	registry := sigma.NewRegistry()
	if err := registry.RegisterTextProvider(provider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	if err := registry.RegisterTextModelSource(provider, source); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}

	refreshErr := make(chan error, 1)
	go func() { refreshErr <- registry.RefreshTextModels(context.Background(), provider) }()
	waitForModelRefreshStart(t, started)
	if err := registry.RestoreTextModels(context.Background()); err != nil {
		t.Fatalf("RestoreTextModels(all) returned error: %v", err)
	}
	close(release)
	if err := waitForModelRefreshError(t, refreshErr); err != nil {
		t.Fatalf("RefreshTextModels returned error after unsupported restore: %v", err)
	}
	if _, ok := registry.Model(provider, "network"); !ok {
		t.Fatal("unsupported restore superseded the in-flight refresh")
	}
}

func TestRegistryLatestImageModelRefreshWins(t *testing.T) {
	t.Parallel()

	provider := sigma.ProviderID("latest-image-source")
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	source := sigma.ImageModelSourceFunc(func(context.Context) ([]sigma.ImageModel, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
			return []sigma.ImageModel{{ID: "stale", Provider: provider, API: sigma.ImageAPIOpenAIImages}}, nil
		}
		return []sigma.ImageModel{{ID: "fresh", Provider: provider, API: sigma.ImageAPIOpenAIImages}}, nil
	})

	registry := sigma.NewRegistry()
	if err := registry.RegisterImageProvider(provider, testImageProvider{api: sigma.ImageAPIOpenAIImages}); err != nil {
		t.Fatalf("RegisterImageProvider returned error: %v", err)
	}
	if err := registry.RegisterImageModelSource(provider, source); err != nil {
		t.Fatalf("RegisterImageModelSource returned error: %v", err)
	}

	staleErr := make(chan error, 1)
	go func() { staleErr <- registry.RefreshImageModels(context.Background(), provider) }()
	waitForModelRefreshStart(t, started)
	if err := registry.RefreshImageModels(context.Background(), provider); err != nil {
		t.Fatalf("newer RefreshImageModels returned error: %v", err)
	}
	close(release)
	if err := waitForModelRefreshError(t, staleErr); err == nil || !strings.Contains(err.Error(), "superseded by newer refresh") {
		t.Fatalf("older RefreshImageModels error = %v, want superseded conflict", err)
	}
	if _, ok := registry.ImageModel(provider, "fresh"); !ok {
		t.Fatal("newer image model was not published")
	}
	if _, ok := registry.ImageModel(provider, "stale"); ok {
		t.Fatal("superseded image model was published")
	}
}

func TestRegistryLatestEmbeddingModelRefreshWins(t *testing.T) {
	t.Parallel()

	provider := sigma.ProviderID("latest-embedding-source")
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	source := sigma.EmbeddingModelSourceFunc(func(context.Context) ([]sigma.EmbeddingModel, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
			return []sigma.EmbeddingModel{{ID: "stale", Provider: provider, API: sigma.EmbeddingAPIOpenAIEmbeddings}}, nil
		}
		return []sigma.EmbeddingModel{{ID: "fresh", Provider: provider, API: sigma.EmbeddingAPIOpenAIEmbeddings}}, nil
	})

	registry := sigma.NewRegistry()
	if err := registry.RegisterEmbeddingProvider(provider, testEmbeddingProvider{api: sigma.EmbeddingAPIOpenAIEmbeddings}); err != nil {
		t.Fatalf("RegisterEmbeddingProvider returned error: %v", err)
	}
	if err := registry.RegisterEmbeddingModelSource(provider, source); err != nil {
		t.Fatalf("RegisterEmbeddingModelSource returned error: %v", err)
	}

	staleErr := make(chan error, 1)
	go func() { staleErr <- registry.RefreshEmbeddingModels(context.Background(), provider) }()
	waitForModelRefreshStart(t, started)
	if err := registry.RefreshEmbeddingModels(context.Background(), provider); err != nil {
		t.Fatalf("newer RefreshEmbeddingModels returned error: %v", err)
	}
	close(release)
	if err := waitForModelRefreshError(t, staleErr); err == nil || !strings.Contains(err.Error(), "superseded by newer refresh") {
		t.Fatalf("older RefreshEmbeddingModels error = %v, want superseded conflict", err)
	}
	if _, ok := registry.EmbeddingModel(provider, "fresh"); !ok {
		t.Fatal("newer embedding model was not published")
	}
	if _, ok := registry.EmbeddingModel(provider, "stale"); ok {
		t.Fatal("superseded embedding model was published")
	}
}

func TestRegistryProviderSpecificRefreshSupersedesOnlyMatchingAllSourceRefresh(t *testing.T) {
	t.Parallel()

	firstProvider := sigma.ProviderID("all-refresh-first")
	secondProvider := sigma.ProviderID("all-refresh-second")
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	firstSource := sigma.TextModelSourceFunc(func(context.Context) ([]sigma.Model, error) {
		close(firstStarted)
		<-releaseFirst
		return []sigma.Model{{ID: "first-fresh", Provider: firstProvider, API: sigma.APIOpenAICompletions}}, nil
	})
	var secondCalls atomic.Int32
	secondSource := sigma.TextModelSourceFunc(func(context.Context) ([]sigma.Model, error) {
		if secondCalls.Add(1) == 1 {
			return []sigma.Model{{ID: "second-fresh", Provider: secondProvider, API: sigma.APIOpenAICompletions}}, nil
		}
		return []sigma.Model{{ID: "second-stale", Provider: secondProvider, API: sigma.APIOpenAICompletions}}, nil
	})

	registry := sigma.NewRegistry()
	for _, provider := range []sigma.ProviderID{firstProvider, secondProvider} {
		if err := registry.RegisterTextProvider(provider, testTextProvider{api: sigma.APIOpenAICompletions}); err != nil {
			t.Fatalf("RegisterTextProvider(%s) returned error: %v", provider, err)
		}
	}
	if err := registry.RegisterTextModelSource(firstProvider, firstSource); err != nil {
		t.Fatalf("RegisterTextModelSource(first) returned error: %v", err)
	}
	if err := registry.RegisterTextModelSource(secondProvider, secondSource); err != nil {
		t.Fatalf("RegisterTextModelSource(second) returned error: %v", err)
	}

	allErr := make(chan error, 1)
	go func() { allErr <- registry.RefreshTextModels(context.Background()) }()
	waitForModelRefreshStart(t, firstStarted)
	if err := registry.RefreshTextModels(context.Background(), secondProvider); err != nil {
		t.Fatalf("provider-specific RefreshTextModels returned error: %v", err)
	}
	close(releaseFirst)
	if err := waitForModelRefreshError(t, allErr); err == nil || !strings.Contains(err.Error(), "superseded by newer refresh") {
		t.Fatalf("all-source RefreshTextModels error = %v, want superseded conflict", err)
	}
	if _, ok := registry.Model(firstProvider, "first-fresh"); !ok {
		t.Fatal("unrelated provider result was not published")
	}
	if _, ok := registry.Model(secondProvider, "second-fresh"); !ok {
		t.Fatal("provider-specific result was not retained")
	}
	if _, ok := registry.Model(secondProvider, "second-stale"); ok {
		t.Fatal("superseded all-source result was published")
	}
}

func TestRegistryCloneUsesIndependentRefreshGenerations(t *testing.T) {
	t.Parallel()

	provider := sigma.ProviderID("clone-refresh-source")
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	source := sigma.TextModelSourceFunc(func(context.Context) ([]sigma.Model, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
			return []sigma.Model{{ID: "base", Provider: provider, API: sigma.APIOpenAICompletions}}, nil
		}
		return []sigma.Model{{ID: "clone", Provider: provider, API: sigma.APIOpenAICompletions}}, nil
	})

	base := sigma.NewRegistry()
	if err := base.RegisterTextModelSource(provider, source, sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}
	baseErr := make(chan error, 1)
	go func() { baseErr <- base.RefreshTextModels(context.Background(), provider) }()
	waitForModelRefreshStart(t, started)
	clone := base.Clone()
	if err := clone.RefreshTextModels(context.Background(), provider); err != nil {
		t.Fatalf("clone RefreshTextModels returned error: %v", err)
	}
	close(release)
	if err := waitForModelRefreshError(t, baseErr); err != nil {
		t.Fatalf("base RefreshTextModels returned error: %v", err)
	}
	if _, ok := base.Model(provider, "base"); !ok {
		t.Fatal("base registry refresh was superseded by clone refresh")
	}
	if _, ok := clone.Model(provider, "clone"); !ok {
		t.Fatal("clone registry did not publish its independent refresh")
	}
}

func TestZeroValueRegistryTracksRefreshGenerations(t *testing.T) {
	t.Parallel()

	provider := sigma.ProviderID("zero-value-refresh-source")
	var registry sigma.Registry
	if err := registry.RegisterTextModelSource(provider, sigma.TextModelSourceFunc(func(context.Context) ([]sigma.Model, error) {
		return []sigma.Model{{ID: "fresh", Provider: provider, API: sigma.APIOpenAICompletions}}, nil
	}), sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}
	if err := registry.RefreshTextModels(context.Background(), provider); err != nil {
		t.Fatalf("RefreshTextModels returned error: %v", err)
	}
	if _, ok := registry.Model(provider, "fresh"); !ok {
		t.Fatal("zero-value registry did not publish refreshed model")
	}
}

func TestCompleteCollectsTextProviderStream(t *testing.T) {
	t.Parallel()

	registry := sigma.NewRegistry()
	model := sigma.Model{ID: "gpt-custom", Provider: sigma.ProviderOpenAI, API: sigma.APIOpenAIResponses}
	if err := registry.RegisterTextProvider(sigma.ProviderOpenAI, testTextProvider{api: sigma.APIOpenAIResponses}); err != nil {
		t.Fatalf("RegisterTextProvider returned error: %v", err)
	}
	if err := registry.RegisterModel(model); err != nil {
		t.Fatalf("RegisterModel returned error: %v", err)
	}

	client := sigma.NewClient(sigma.WithRegistry(registry))
	final, err := client.Complete(context.Background(), model, sigma.Request{})
	if err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}
	if got, want := final.Model, model.ID; got != want {
		t.Fatalf("final model = %q, want %q", got, want)
	}
}

func TestRegistryRejectsStaleTextModelRefreshAfterSourceReplacement(t *testing.T) {
	t.Parallel()

	provider := sigma.ProviderID("stale-text-source")
	started := make(chan struct{})
	release := make(chan struct{})
	base := sigma.NewRegistry()
	if err := base.RegisterTextModelSource(provider, sigma.TextModelSourceFunc(func(context.Context) ([]sigma.Model, error) {
		close(started)
		<-release
		return []sigma.Model{{ID: "stale", Provider: provider, API: sigma.APIOpenAIResponses}}, nil
	}), sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("RegisterTextModelSource returned error: %v", err)
	}
	registry := base.Clone()
	refreshErr := make(chan error, 1)
	go func() { refreshErr <- registry.RefreshTextModels(context.Background(), provider) }()
	waitForModelRefreshStart(t, started)
	if err := registry.RegisterTextModelSource(provider, sigma.TextModelSourceFunc(func(context.Context) ([]sigma.Model, error) {
		return []sigma.Model{{ID: "fresh", Provider: provider, API: sigma.APIOpenAIResponses}}, nil
	}), sigma.WithMetadataOnly(), sigma.WithOverride()); err != nil {
		t.Fatalf("override RegisterTextModelSource returned error: %v", err)
	}
	close(release)
	if err := <-refreshErr; err == nil || !strings.Contains(err.Error(), "source changed during refresh") {
		t.Fatalf("stale RefreshTextModels error = %v, want source conflict", err)
	}
	if _, ok := registry.Model(provider, "stale"); ok {
		t.Fatal("stale text model was applied")
	}
	if err := registry.RefreshTextModels(context.Background(), provider); err != nil {
		t.Fatalf("replacement RefreshTextModels returned error: %v", err)
	}
	if _, ok := registry.Model(provider, "fresh"); !ok {
		t.Fatal("replacement text model was not applied")
	}
}

func TestRegistryRejectsStaleImageModelRefreshAfterSourceReplacement(t *testing.T) {
	t.Parallel()

	provider := sigma.ProviderID("stale-image-source")
	started := make(chan struct{})
	release := make(chan struct{})
	registry := sigma.NewRegistry()
	if err := registry.RegisterImageModelSource(provider, sigma.ImageModelSourceFunc(func(context.Context) ([]sigma.ImageModel, error) {
		close(started)
		<-release
		return []sigma.ImageModel{{ID: "stale", Provider: provider, API: sigma.ImageAPIOpenAIImages}}, nil
	}), sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("RegisterImageModelSource returned error: %v", err)
	}
	refreshErr := make(chan error, 1)
	go func() { refreshErr <- registry.RefreshImageModels(context.Background(), provider) }()
	waitForModelRefreshStart(t, started)
	if err := registry.RegisterImageModelSource(provider, sigma.ImageModelSourceFunc(func(context.Context) ([]sigma.ImageModel, error) {
		return []sigma.ImageModel{{ID: "fresh", Provider: provider, API: sigma.ImageAPIOpenAIImages}}, nil
	}), sigma.WithMetadataOnly(), sigma.WithOverride()); err != nil {
		t.Fatalf("override RegisterImageModelSource returned error: %v", err)
	}
	close(release)
	if err := <-refreshErr; err == nil || !strings.Contains(err.Error(), "source changed during refresh") {
		t.Fatalf("stale RefreshImageModels error = %v, want source conflict", err)
	}
	if _, ok := registry.ImageModel(provider, "stale"); ok {
		t.Fatal("stale image model was applied")
	}
	if err := registry.RefreshImageModels(context.Background(), provider); err != nil {
		t.Fatalf("replacement RefreshImageModels returned error: %v", err)
	}
	if _, ok := registry.ImageModel(provider, "fresh"); !ok {
		t.Fatal("replacement image model was not applied")
	}
}

func TestRegistryRejectsStaleEmbeddingModelRefreshAfterSourceReplacement(t *testing.T) {
	t.Parallel()

	provider := sigma.ProviderID("stale-embedding-source")
	started := make(chan struct{})
	release := make(chan struct{})
	registry := sigma.NewRegistry()
	if err := registry.RegisterEmbeddingModelSource(provider, sigma.EmbeddingModelSourceFunc(func(context.Context) ([]sigma.EmbeddingModel, error) {
		close(started)
		<-release
		return []sigma.EmbeddingModel{{ID: "stale", Provider: provider, API: sigma.EmbeddingAPIOpenAIEmbeddings}}, nil
	}), sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("RegisterEmbeddingModelSource returned error: %v", err)
	}
	refreshErr := make(chan error, 1)
	go func() { refreshErr <- registry.RefreshEmbeddingModels(context.Background(), provider) }()
	waitForModelRefreshStart(t, started)
	if err := registry.RegisterEmbeddingModelSource(provider, sigma.EmbeddingModelSourceFunc(func(context.Context) ([]sigma.EmbeddingModel, error) {
		return []sigma.EmbeddingModel{{ID: "fresh", Provider: provider, API: sigma.EmbeddingAPIOpenAIEmbeddings}}, nil
	}), sigma.WithMetadataOnly(), sigma.WithOverride()); err != nil {
		t.Fatalf("override RegisterEmbeddingModelSource returned error: %v", err)
	}
	close(release)
	if err := <-refreshErr; err == nil || !strings.Contains(err.Error(), "source changed during refresh") {
		t.Fatalf("stale RefreshEmbeddingModels error = %v, want source conflict", err)
	}
	if _, ok := registry.EmbeddingModel(provider, "stale"); ok {
		t.Fatal("stale embedding model was applied")
	}
	if err := registry.RefreshEmbeddingModels(context.Background(), provider); err != nil {
		t.Fatalf("replacement RefreshEmbeddingModels returned error: %v", err)
	}
	if _, ok := registry.EmbeddingModel(provider, "fresh"); !ok {
		t.Fatal("replacement embedding model was not applied")
	}
}

func waitForModelRefreshStart(t *testing.T, started <-chan struct{}) {
	t.Helper()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("model refresh did not start")
	}
}

func waitForModelRefreshError(t *testing.T, result <-chan error) error {
	t.Helper()

	select {
	case err := <-result:
		return err
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for model refresh")
		return nil
	}
}
