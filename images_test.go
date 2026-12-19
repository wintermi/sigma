// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"context"
	"errors"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/sigmatest"
)

func TestGenerateImagesWithFauxProvider(t *testing.T) {
	t.Parallel()

	expected := sigma.AssistantImages{
		Images: []sigma.ImageInput{
			sigma.ImageOutputData("image/png", "aW1hZ2U="),
		},
		ResponseID: "img_test",
		StopReason: sigma.StopReasonEndTurn,
		Errors: []sigma.ImageError{{
			Code:    "warning",
			Message: "kept for response preservation",
		}},
		Usage:    &sigma.Usage{InputTokens: 8, OutputTokens: 1, TotalTokens: 9},
		Model:    sigmatest.ImageModelID,
		Provider: sigmatest.ProviderID,
	}
	script := sigmatest.ImageScript{
		Response: expected,
	}
	provider := sigmatest.NewFauxImageProvider(script, script)
	registry, err := sigmatest.ImageRegistry(provider)
	if err != nil {
		t.Fatalf("ImageRegistry returned error: %v", err)
	}
	client := sigma.NewClient(
		sigma.WithRegistry(registry),
		sigma.WithDefaultHeader("x-default", "default"),
		sigma.WithDefaultOptions(sigma.WithOAuthMinimumValidity(30*time.Minute)),
	)

	req := sigma.ImageRequest{
		Prompt:   "draw a square",
		Size:     string(sigma.ImageSize1024x1024),
		Quality:  string(sigma.ImageQualityMedium),
		MIMEType: "image/png",
		Count:    1,
	}
	if _, err := client.GenerateImages(context.Background(), sigmatest.ImageModel(), req); err != nil {
		t.Fatalf("GenerateImages with client defaults returned error: %v", err)
	}
	defaultCapture, ok := provider.LastRequest()
	if !ok {
		t.Fatal("LastRequest returned no default request")
	}
	if defaultCapture.Options.OAuthMinimumValidity == nil || *defaultCapture.Options.OAuthMinimumValidity != 30*time.Minute {
		t.Fatalf("default OAuth minimum validity = %v, want 30m", defaultCapture.Options.OAuthMinimumValidity)
	}

	got, err := client.GenerateImages(
		context.Background(),
		sigmatest.ImageModel(),
		req,
		sigma.WithImageHeader("x-call", "call"),
		sigma.WithImageMetadataValue("trace", "enabled"),
		sigma.WithImageProviderOption(sigmatest.ProviderID, "payloadHook", "test-hook"),
		sigma.WithImageOAuthMinimumValidity(10*time.Minute),
	)
	if err != nil {
		t.Fatalf("GenerateImages returned error: %v", err)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("response = %#v, want %#v", got, expected)
	}

	capture, ok := provider.LastRequest()
	if !ok {
		t.Fatal("LastRequest returned no request")
	}
	if got, want := capture.Request.Quality, string(sigma.ImageQualityMedium); got != want {
		t.Fatalf("captured quality = %q, want %q", got, want)
	}
	if got, want := capture.Options.Headers["x-default"], "default"; got != want {
		t.Fatalf("default header = %q, want %q", got, want)
	}
	if got, want := capture.Options.Headers["x-call"], "call"; got != want {
		t.Fatalf("call header = %q, want %q", got, want)
	}
	if got, want := capture.Options.Metadata["trace"], "enabled"; got != want {
		t.Fatalf("metadata trace = %v, want %v", got, want)
	}
	if got, want := capture.Options.ProviderOptions[sigmatest.ProviderID]["payloadHook"], "test-hook"; got != want {
		t.Fatalf("provider option = %v, want %v", got, want)
	}
	if capture.Options.OAuthMinimumValidity == nil || *capture.Options.OAuthMinimumValidity != 10*time.Minute {
		t.Fatalf("OAuth minimum validity = %v, want 10m", capture.Options.OAuthMinimumValidity)
	}
}

func TestGenerateImagesRejectsNegativeOAuthMinimumValidityBeforeDispatch(t *testing.T) {
	t.Parallel()

	provider := sigmatest.NewFauxImageProvider()
	registry, err := sigmatest.ImageRegistry(provider)
	if err != nil {
		t.Fatalf("ImageRegistry returned error: %v", err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))

	_, err = client.GenerateImages(
		context.Background(),
		sigmatest.ImageModel(),
		sigma.ImageRequest{Prompt: "draw a square"},
		sigma.WithImageOAuthMinimumValidity(-time.Second),
	)
	if !errors.Is(err, sigma.ErrInvalidOptions) {
		t.Fatalf("GenerateImages error = %v, want ErrInvalidOptions", err)
	}
	if got := len(provider.Requests()); got != 0 {
		t.Fatalf("provider request count = %d, want 0", got)
	}
}

func TestGenerateImagesMissingImageProvider(t *testing.T) {
	t.Parallel()

	registry, err := sigmatest.Registry(sigmatest.NewFauxProvider())
	if err != nil {
		t.Fatalf("Registry returned error: %v", err)
	}
	if err := registry.RegisterImageModel(sigmatest.ImageModel(), sigma.WithMetadataOnly()); err != nil {
		t.Fatalf("RegisterImageModel returned error: %v", err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))

	response, err := client.GenerateImages(context.Background(), sigmatest.ImageModel(), sigma.ImageRequest{})
	if err == nil {
		t.Fatal("GenerateImages returned nil error")
	}
	if !errors.Is(err, sigma.ErrNoProvider) {
		t.Fatalf("error = %v, want ErrNoProvider", err)
	}
	var sigmaErr *sigma.Error
	if !errors.As(err, &sigmaErr) {
		t.Fatalf("error type = %T, want *sigma.Error", err)
	}
	if got, want := sigmaErr.Code, sigma.ErrorProviderNotFound; got != want {
		t.Fatalf("error code = %q, want %q", got, want)
	}
	if got, want := response.StopReason, sigma.StopReasonError; got != want {
		t.Fatalf("stop reason = %q, want %q", got, want)
	}
}

func TestGenerateImagesCancellation(t *testing.T) {
	t.Parallel()

	provider := sigmatest.NewFauxImageProvider(sigmatest.ImageScript{WaitForCancel: true})
	registry, err := sigmatest.ImageRegistry(provider)
	if err != nil {
		t.Fatalf("ImageRegistry returned error: %v", err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))
	ctx, cancel := context.WithCancel(context.Background())
	timer := time.AfterFunc(10*time.Millisecond, cancel)
	defer timer.Stop()

	response, err := client.GenerateImages(ctx, sigmatest.ImageModel(), sigma.ImageRequest{Prompt: "draw a square"})
	if err == nil {
		t.Fatal("GenerateImages returned nil error")
	}
	if !errors.Is(err, sigma.ErrAborted) {
		t.Fatalf("error = %v, want ErrAborted", err)
	}
	if got, want := response.StopReason, sigma.StopReasonAborted; got != want {
		t.Fatalf("stop reason = %q, want %q", got, want)
	}
	if got, want := response.Model, sigmatest.ImageModelID; got != want {
		t.Fatalf("model = %q, want %q", got, want)
	}
}

func TestGenerateImagesValidatesRequestBeforeProviderDispatch(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		req  sigma.ImageRequest
		want string
	}{
		{
			name: "unsupported operation",
			req:  sigma.ImageRequest{Operation: "upscale", Prompt: "draw"},
			want: "unsupported image operation",
		},
		{
			name: "negative count",
			req:  sigma.ImageRequest{Prompt: "draw", Count: -1},
			want: "count must be non-negative",
		},
		{
			name: "missing prompt and inputs",
			req:  sigma.ImageRequest{},
			want: "prompt or inputs are required",
		},
		{
			name: "empty text input",
			req:  sigma.ImageRequest{Inputs: []sigma.ImageInput{{Type: "text"}}},
			want: "text is required",
		},
		{
			name: "invalid base64 image input",
			req:  sigma.ImageRequest{Inputs: []sigma.ImageInput{{Type: "image", MIMEType: "image/png", Source: "base64", Data: "not base64"}}},
			want: "base64 image data is invalid",
		},
		{
			name: "empty image url",
			req:  sigma.ImageRequest{Inputs: []sigma.ImageInput{{Type: "image", MIMEType: "image/png", Source: "url"}}},
			want: "image URL is required",
		},
		{
			name: "text mask",
			req: sigma.ImageRequest{
				Prompt: "draw",
				Mask:   &sigma.ImageInput{Type: "text", Text: "not an image"},
			},
			want: "mask must be an image input",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			provider := sigmatest.NewFauxImageProvider(sigmatest.ImageScript{
				Response: sigma.AssistantImages{Images: []sigma.ImageInput{sigma.ImageOutputData("image/png", "aW1hZ2U=")}},
			})
			registry, err := sigmatest.ImageRegistry(provider)
			if err != nil {
				t.Fatalf("ImageRegistry returned error: %v", err)
			}
			client := sigma.NewClient(sigma.WithRegistry(registry))

			_, err = client.GenerateImages(context.Background(), sigmatest.ImageModel(), tt.req)
			if err == nil {
				t.Fatal("GenerateImages returned nil error")
			}
			var sigmaErr *sigma.Error
			if !errors.As(err, &sigmaErr) {
				t.Fatalf("error type = %T, want *sigma.Error", err)
			}
			if got, want := sigmaErr.Code, sigma.ErrorInvalidRequest; got != want {
				t.Fatalf("error code = %q, want %q", got, want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
			if got := len(provider.Requests()); got != 0 {
				t.Fatalf("provider request count = %d, want 0", got)
			}
		})
	}
}

func TestCollectImagesWithCanceledContextReturnsPartialFinalImages(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	stream, writer := sigma.NewImageStream(ctx)
	image := sigma.ImageOutputData("image/png", "aW1hZ2U=")
	if err := writer.Emit(context.Background(), sigma.ImageEvent{
		Kind:  sigma.ImageEventKindImage,
		Image: &image,
	}); err != nil {
		t.Fatalf("Emit returned error: %v", err)
	}
	cancel()

	final, err := sigma.CollectImages(ctx, stream)
	if err == nil {
		t.Fatal("CollectImages returned nil error")
	}
	if !errors.Is(err, sigma.ErrAborted) {
		t.Fatalf("CollectImages error = %v, want ErrAborted", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("CollectImages error = %v, want context.Canceled", err)
	}
	if got, want := final.StopReason, sigma.StopReasonAborted; got != want {
		t.Fatalf("stop reason = %q, want %q", got, want)
	}
	if got, want := len(final.Images), 1; got != want {
		t.Fatalf("image count = %d, want %d", got, want)
	}
	if got, want := final.Images[0].Data, "aW1hZ2U="; got != want {
		t.Fatalf("image data = %q, want %q", got, want)
	}
}

func TestCollectImagesCollectorCancellationAbortsLiveStream(t *testing.T) {
	t.Parallel()

	stream, writer := sigma.NewImageStream(context.Background())
	image := sigma.ImageOutputData("image/png", "aW1hZ2U=")
	if err := writer.Emit(context.Background(), sigma.ImageEvent{
		Kind:  sigma.ImageEventKindImage,
		Image: &image,
	}); err != nil {
		t.Fatalf("Emit returned error: %v", err)
	}
	collectorCtx, cancel := context.WithCancel(context.Background())
	cancel()

	final, err := sigma.CollectImages(collectorCtx, stream)
	if !errors.Is(err, sigma.ErrAborted) {
		t.Fatalf("CollectImages error = %v, want ErrAborted", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("CollectImages error = %v, want context.Canceled", err)
	}
	if got, want := final.StopReason, sigma.StopReasonAborted; got != want {
		t.Fatalf("stop reason = %q, want %q", got, want)
	}
	if got, want := len(final.Images), 1; got != want {
		t.Fatalf("image count = %d, want %d", got, want)
	}
	if got, want := final.Images[0].Data, "aW1hZ2U="; got != want {
		t.Fatalf("image data = %q, want %q", got, want)
	}
}

func TestGenerateImagesAcceptsURLInputWithoutMIMEType(t *testing.T) {
	t.Parallel()

	provider := sigmatest.NewFauxImageProvider(sigmatest.ImageScript{
		Response: sigma.AssistantImages{Images: []sigma.ImageInput{sigma.ImageOutputData("image/png", "aW1hZ2U=")}},
	})
	registry, err := sigmatest.ImageRegistry(provider)
	if err != nil {
		t.Fatalf("ImageRegistry returned error: %v", err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))

	// Providers construct URL outputs without a MIME type, so feeding a
	// generated image back as an edit input must pass validation.
	req := sigma.ImageRequest{
		Operation: sigma.ImageOperationEdit,
		Prompt:    "add a red border",
		Inputs:    []sigma.ImageInput{sigma.ImageOutputURL("", "https://example.test/generated.png")},
	}
	if _, err := client.GenerateImages(context.Background(), sigmatest.ImageModel(), req); err != nil {
		t.Fatalf("GenerateImages returned error: %v", err)
	}
	if got := len(provider.Requests()); got != 1 {
		t.Fatalf("provider request count = %d, want 1", got)
	}
}

func TestImageStreamCancellationPreservesAcceptedTerminal(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"parent", "collector", "close", "canceled-close"} {
		for _, failure := range []bool{false, true} {
			name := mode + "/success"
			if failure {
				name = mode + "/error"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				stream, writer := sigma.NewImageStream(ctx)
				defer stream.Close()
				if err := writer.Emit(ctx, sigma.ImageEvent{Kind: sigma.ImageEventKindStart}); err != nil {
					t.Fatal(err)
				}
				final := sigma.AssistantImages{Model: "accepted", StopReason: sigma.StopReasonEndTurn}
				var terminalErr error
				if failure {
					terminalErr = errors.New("accepted failure")
					final.StopReason = sigma.StopReasonError
				}
				finished := make(chan error, 1)
				go func() {
					if failure {
						finished <- writer.Error(context.Background(), terminalErr, final)
					} else {
						finished <- writer.Done(context.Background(), final)
					}
				}()
				deadline := time.Now().Add(2 * time.Second)
				for {
					if _, ok := stream.Final(); ok {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("terminal was never accepted")
					}
					runtime.Gosched()
				}
				collectCtx := context.Background()
				switch mode {
				case "parent":
					cancel()
				case "collector":
					var stop context.CancelFunc
					collectCtx, stop = context.WithCancel(collectCtx)
					stop()
				case "close":
					stream.Close()
				case "canceled-close":
					cancel()
					stream.Close()
				}
				if mode != "collector" {
					select {
					case <-stream.Done():
					case <-time.After(2 * time.Second):
						t.Fatal("abandoned stream did not close")
					}
					if _, open := <-stream.Events(); !open {
						t.Fatal("queued event was discarded")
					}
					select {
					case _, open := <-stream.Events():
						if open {
							t.Fatal("undeliverable terminal was delivered")
						}
					default:
						t.Fatal("Events not closed before Done")
					}
				}
				got, err := sigma.CollectImages(collectCtx, stream)
				if !reflect.DeepEqual(got, final) || !errors.Is(err, terminalErr) {
					t.Fatalf("result changed: got %#v, %v; want %#v, %v", got, err, final, terminalErr)
				}
				select {
				case <-stream.Done():
				case <-time.After(2 * time.Second):
					t.Fatal("stream did not close")
				}
				// Cancellation may retain a buffered event in the closed channel.
			drained:
				for {
					select {
					case _, open := <-stream.Events():
						if !open {
							break drained
						}
					default:
						t.Fatal("Events not closed after Done")
					}
				}
				select {
				case writeErr := <-finished:
					if mode != "collector" {
						var closedErr *sigma.Error
						if !errors.As(writeErr, &closedErr) || closedErr.Code != sigma.ErrorStreamClosed {
							t.Fatalf("abandoned writer error = %v", writeErr)
						}
					}
				case <-time.After(2 * time.Second):
					t.Fatal("terminal writer blocked")
				}
				stable, ok := stream.Final()
				if !ok || !reflect.DeepEqual(stable, final) || !errors.Is(stream.Err(), terminalErr) {
					t.Fatal("accepted state changed after closure")
				}
			})
		}
	}
}

type cancelableImageProvider struct {
	started chan struct{}
	stopped chan struct{}
}

func (*cancelableImageProvider) API() sigma.ImageAPI { return sigmatest.ImageAPI }
func (p *cancelableImageProvider) Generate(ctx context.Context, _ sigma.ImageModel, _ sigma.ImageRequest, _ sigma.Options) (sigma.AssistantImages, error) {
	close(p.started)
	<-ctx.Done()
	close(p.stopped)
	return sigma.AssistantImages{}, ctx.Err()
}

func TestImageStreamFallbackCancellation(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"close", "parent", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			provider := &cancelableImageProvider{started: make(chan struct{}), stopped: make(chan struct{})}
			registry := sigma.NewRegistry()
			model := sigmatest.ImageModel()
			if err := registry.RegisterImageProvider(model.Provider, provider); err != nil {
				t.Fatal(err)
			}
			if err := registry.RegisterImageModel(model); err != nil {
				t.Fatal(err)
			}
			client := sigma.NewClient(sigma.WithRegistry(registry))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var opts []sigma.ImageOption
			if mode == "timeout" {
				opts = append(opts, sigma.WithImageTimeout(200*time.Millisecond))
			}
			stream := client.StreamImages(ctx, model, sigma.ImageRequest{Prompt: "test"}, opts...)
			defer stream.Close()
			select {
			case <-provider.started:
			case <-time.After(2 * time.Second):
				t.Fatal("provider did not start")
			}
			switch mode {
			case "close":
				stream.Close()
				stream.Close()
			case "parent":
				cancel()
			}
			select {
			case <-provider.stopped:
			case <-time.After(2 * time.Second):
				t.Fatal("provider was not canceled")
			}
			if mode == "close" {
				if stream.Err() != nil {
					t.Fatal("Close synthesized an aborted result")
				}
			} else {
				final, err := sigma.CollectImages(context.Background(), stream)
				if final.StopReason != sigma.StopReasonAborted || !errors.Is(err, sigma.ErrAborted) {
					t.Fatalf("cancellation result = %#v, %v", final, err)
				}
			}
		})
	}
}

type recordingStreamingImageProvider struct {
	models []sigma.ImageModel
}

func (*recordingStreamingImageProvider) API() sigma.ImageAPI { return sigmatest.ImageAPI }

func (p *recordingStreamingImageProvider) Generate(_ context.Context, model sigma.ImageModel, _ sigma.ImageRequest, _ sigma.Options) (sigma.AssistantImages, error) {
	p.models = append(p.models, model)
	return sigma.AssistantImages{
		Images:     []sigma.ImageInput{sigma.ImageOutputData("image/png", "aW1hZ2U=")},
		StopReason: sigma.StopReasonEndTurn,
		Model:      model.ID,
		Provider:   model.Provider,
	}, nil
}

func (p *recordingStreamingImageProvider) StreamImages(ctx context.Context, model sigma.ImageModel, _ sigma.ImageRequest, _ sigma.Options) *sigma.ImageStream {
	p.models = append(p.models, model)
	stream, writer := sigma.NewImageStream(ctx)
	go func() {
		_ = writer.Done(ctx, sigma.AssistantImages{
			Images:     []sigma.ImageInput{sigma.ImageOutputData("image/png", "aW1hZ2U=")},
			StopReason: sigma.StopReasonEndTurn,
			Model:      model.ID,
			Provider:   model.Provider,
		})
	}()
	return stream
}

func TestClientResolvesImageRequestModelOverrideFromClientRegistry(t *testing.T) {
	t.Parallel()

	base := sigmatest.ImageModel()
	override := base
	override.ID = "custom-image-override"
	override.OutputCostPerMillion = 77
	override.ProviderMetadata = map[string]any{"custom": true}

	provider := &recordingStreamingImageProvider{}
	registry := sigma.NewRegistry()
	if err := registry.RegisterImageProvider(base.Provider, provider); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterImageModel(base); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterImageModel(override); err != nil {
		t.Fatal(err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))

	req := sigma.ImageRequest{Model: override.ID, Prompt: "draw a square"}
	genResult, err := client.GenerateImages(context.Background(), base, req)
	if err != nil {
		t.Fatalf("GenerateImages returned error: %v", err)
	}
	if genResult.Model != override.ID {
		t.Fatalf("GenerateImages model = %q, want %q", genResult.Model, override.ID)
	}

	streamResult, err := sigma.CollectImages(context.Background(), client.StreamImages(context.Background(), base, req))
	if err != nil {
		t.Fatalf("StreamImages returned error: %v", err)
	}
	if streamResult.Model != override.ID {
		t.Fatalf("StreamImages model = %q, want %q", streamResult.Model, override.ID)
	}

	// Unregistered override IDs leave the base model intact for provider fallback.
	if _, err := client.GenerateImages(context.Background(), base, sigma.ImageRequest{Model: "unregistered-override", Prompt: "draw"}); err != nil {
		t.Fatalf("GenerateImages unregistered override returned error: %v", err)
	}

	if len(provider.models) != 3 {
		t.Fatalf("recorded models = %d, want 3", len(provider.models))
	}
	for i, label := range []string{"GenerateImages", "StreamImages"} {
		got := provider.models[i]
		if got.ID != override.ID || got.OutputCostPerMillion != 77 || got.ProviderMetadata["custom"] != true {
			t.Fatalf("%s received model = %#v, want registered override %#v", label, got, override)
		}
	}
	if provider.models[2].ID != base.ID {
		t.Fatalf("unregistered override received model ID = %q, want base %q", provider.models[2].ID, base.ID)
	}
}
