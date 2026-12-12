// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/sigmatest"
)

func TestCredentialFormattingRedactsValue(t *testing.T) {
	t.Parallel()

	credential := sigma.Credential{
		Type:   sigma.CredentialTypeAPIKey,
		Value:  "sk-test-secret",
		Source: "env:OPENAI_API_KEY=sk-test-secret",
		Expiry: time.Date(2026, 5, 25, 0, 0, 0, 0, time.UTC),
		Metadata: map[string]any{
			"tenant": "secret-tenant",
		},
	}

	for _, formatted := range []string{
		credential.String(),
		fmt.Sprint(credential),
		fmt.Sprintf("%+v", credential),
		fmt.Sprintf("%#v", credential),
	} {
		if strings.Contains(formatted, "sk-test-secret") {
			t.Fatalf("formatted credential leaked secret: %q", formatted)
		}
		if !strings.Contains(formatted, "[redacted]") {
			t.Fatalf("formatted credential = %q, want redaction marker", formatted)
		}
	}
}

func TestEnvironmentAuthResolverUsesMetadataBeforeDefaultNames(t *testing.T) {
	clearCredentialEnv(t)
	t.Setenv("CUSTOM_OPENAI_KEY", "metadata-secret")
	t.Setenv("OPENAI_API_KEY", "default-secret")

	model := sigma.Model{
		ID:       "custom-openai",
		Provider: sigma.ProviderOpenAI,
		ProviderMetadata: map[string]any{
			sigma.MetadataAPIKeyEnvVar: "CUSTOM_OPENAI_KEY",
		},
	}

	credential, err := (sigma.EnvironmentAuthResolver{}).Resolve(context.Background(), model, sigma.Options{})
	if err != nil {
		t.Fatalf("Resolve returned error: %v", err)
	}
	if got, want := credential.Value, "metadata-secret"; got != want {
		t.Fatalf("credential value = %q, want %q", got, want)
	}
	if got, want := credential.Source, "env:CUSTOM_OPENAI_KEY"; got != want {
		t.Fatalf("credential source = %q, want %q", got, want)
	}
}

func TestEnvironmentAuthResolverEnvVarsUsesMetadataBeforeDefaultNames(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID:       "custom-openai",
		Provider: sigma.ProviderOpenAI,
		ProviderMetadata: map[string]any{
			sigma.MetadataAPIKeyEnvVar:  "CUSTOM_OPENAI_KEY",
			sigma.MetadataAPIKeyEnvVars: []any{"FALLBACK_OPENAI_KEY", "CUSTOM_OPENAI_KEY", "OPENAI_API_KEY"},
		},
	}

	got := (sigma.EnvironmentAuthResolver{}).EnvVars(model)
	want := []string{"CUSTOM_OPENAI_KEY", "FALLBACK_OPENAI_KEY", "OPENAI_API_KEY"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("EnvVars() = %#v, want %#v", got, want)
	}
}

func TestEnvironmentAuthResolverConfiguredEnvVarsUsesLookupWithoutValues(t *testing.T) {
	t.Parallel()

	model := sigma.Model{
		ID:       "custom-openai",
		Provider: sigma.ProviderOpenAI,
		ProviderMetadata: map[string]any{
			sigma.MetadataAPIKeyEnvVars: []string{"EMPTY_OPENAI_KEY", "CUSTOM_OPENAI_KEY"},
		},
	}
	resolver := sigma.EnvironmentAuthResolver{
		LookupEnv: func(name string) (string, bool) {
			values := map[string]string{
				"EMPTY_OPENAI_KEY":  "",
				"CUSTOM_OPENAI_KEY": "metadata-secret",
				"OPENAI_API_KEY":    "default-secret",
			}
			value, ok := values[name]
			return value, ok
		},
	}

	got := resolver.ConfiguredEnvVars(model)
	want := []string{"CUSTOM_OPENAI_KEY", "OPENAI_API_KEY"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ConfiguredEnvVars() = %#v, want %#v", got, want)
	}
}

// Qwen Token Plan Team and Individual keys differ, so each plan's own
// variable wins over the regional variable both plans used to share.
func TestEnvironmentAuthResolverPrefersQwenPlanKeys(t *testing.T) {
	t.Parallel()
	values := map[string]string{
		"QWEN_TOKEN_PLAN_API_KEY":            "shared",
		"QWEN_TOKEN_PLAN_TEAM_API_KEY":       "team",
		"QWEN_TOKEN_PLAN_INDIVIDUAL_API_KEY": "individual",
	}
	resolver := sigma.EnvironmentAuthResolver{LookupEnv: func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	}}
	for provider, want := range map[sigma.ProviderID]string{
		sigma.ProviderQwenTokenPlan:           "team",
		sigma.ProviderQwenTokenPlanIndividual: "individual",
	} {
		credential, err := resolver.Resolve(context.Background(), sigma.Model{ID: "model", Provider: provider}, sigma.Options{})
		if err != nil || credential.Value != want {
			t.Errorf("%s credential = %q, %v; want %q", provider, credential.Value, err, want)
		}
	}
}

func TestEnvironmentAuthResolverAnthropicCredentialOrder(t *testing.T) {
	t.Parallel()

	resolver := sigma.EnvironmentAuthResolver{
		LookupEnv: func(name string) (string, bool) {
			values := map[string]string{
				"ANTHROPIC_AUTH_TOKEN":  "gateway-token",
				"ANTHROPIC_OAUTH_TOKEN": "sk-ant-oat01-token",
				"ANTHROPIC_API_KEY":     "api-key",
			}
			value, ok := values[name]
			return value, ok
		},
	}

	// Catalog models carry their own credential environment metadata, which
	// takes precedence over the provider defaults; both must keep the order.
	models := sigma.Models(func(model sigma.Model) bool { return model.Provider == sigma.ProviderAnthropic })
	if len(models) == 0 {
		t.Fatal("catalog has no Anthropic models")
	}
	models = append(models, sigma.Model{ID: "claude-test", Provider: sigma.ProviderAnthropic})
	for _, model := range models {
		if got, want := resolver.EnvVars(model), []string{"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_OAUTH_TOKEN", "ANTHROPIC_API_KEY"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: EnvVars() = %#v, want %#v", model.ID, got, want)
		}
		credential, err := resolver.Resolve(context.Background(), model, sigma.Options{})
		if err != nil {
			t.Fatalf("%s: Resolve returned error: %v", model.ID, err)
		}
		if got, want := credential.Source, "env:ANTHROPIC_AUTH_TOKEN"; got != want {
			t.Fatalf("%s: credential source = %q, want %q", model.ID, got, want)
		}
	}
}

func TestEnvironmentAuthResolverCopilotIgnoresGenericGitHubTokens(t *testing.T) {
	t.Parallel()

	resolver := sigma.EnvironmentAuthResolver{
		LookupEnv: func(name string) (string, bool) {
			values := map[string]string{
				"GH_TOKEN":     "gh-token",
				"GITHUB_TOKEN": "github-token",
			}
			value, ok := values[name]
			return value, ok
		},
	}
	model := sigma.Model{ID: "copilot-test", Provider: sigma.ProviderGitHubCopilot}

	if got := resolver.ConfiguredEnvVars(model); len(got) != 0 {
		t.Fatalf("ConfiguredEnvVars() = %#v, want no configured Copilot env vars", got)
	}
	_, err := resolver.Resolve(context.Background(), model, sigma.Options{})
	if err == nil {
		t.Fatal("Resolve returned nil error")
	}
	if !errors.Is(err, sigma.ErrCredentialUnavailable) {
		t.Fatalf("Resolve error = %v, want ErrCredentialUnavailable", err)
	}
}

func TestChainAuthResolverPrecedence(t *testing.T) {
	clearCredentialEnv(t)
	t.Setenv("OPENAI_API_KEY", "env-secret")

	model := sigma.Model{ID: "gpt-test", Provider: sigma.ProviderOpenAI}
	clientResolver := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{
			Type:   sigma.CredentialTypeAPIKey,
			Value:  "client-secret",
			Source: "client:test",
		}, nil
	})
	callbackResolver := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{
			Type:   sigma.CredentialTypeOAuthToken,
			Value:  "callback-secret",
			Source: "provider:test",
		}, nil
	})
	resolver := sigma.ChainAuthResolver{
		Client: clientResolver,
		ProviderCallbacks: map[sigma.ProviderID]sigma.AuthResolver{
			sigma.ProviderOpenAI: callbackResolver,
		},
	}

	credential, err := resolver.Resolve(context.Background(), model, sigma.Options{APIKey: "request-secret"})
	if err != nil {
		t.Fatalf("Resolve(request) returned error: %v", err)
	}
	if got, want := credential.Value, "request-secret"; got != want {
		t.Fatalf("request credential = %q, want %q", got, want)
	}

	credential, err = resolver.Resolve(context.Background(), model, sigma.Options{})
	if err != nil {
		t.Fatalf("Resolve(callback) returned error: %v", err)
	}
	if got, want := credential.Value, "callback-secret"; got != want {
		t.Fatalf("callback credential = %q, want %q", got, want)
	}
}

func TestChainAuthResolverFallsBackToEnvironmentAndCallbacks(t *testing.T) {
	clearCredentialEnv(t)
	t.Setenv("OPENAI_API_KEY", "env-secret")

	model := sigma.Model{ID: "gpt-test", Provider: sigma.ProviderOpenAI}
	missingClient := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{}, sigma.ErrCredentialUnavailable
	})

	credential, err := (sigma.ChainAuthResolver{Client: missingClient}).Resolve(context.Background(), model, sigma.Options{})
	if err != nil {
		t.Fatalf("Resolve(environment) returned error: %v", err)
	}
	if got, want := credential.Value, "env-secret"; got != want {
		t.Fatalf("environment credential = %q, want %q", got, want)
	}

	callback := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{
			Type:   sigma.CredentialTypeOAuthToken,
			Value:  "callback-secret",
			Source: "provider:test",
		}, nil
	})
	credential, err = (sigma.ChainAuthResolver{
		Client: missingClient,
		ProviderCallbacks: map[sigma.ProviderID]sigma.AuthResolver{
			sigma.ProviderOpenAI: callback,
		},
	}).Resolve(context.Background(), model, sigma.Options{})
	if err != nil {
		t.Fatalf("Resolve(callback) returned error: %v", err)
	}
	if got, want := credential.Value, "callback-secret"; got != want {
		t.Fatalf("callback credential = %q, want %q", got, want)
	}
}

func TestCredentialUnavailableErrorIsTypedAndRedacted(t *testing.T) {
	clearCredentialEnv(t)
	t.Setenv("OPENAI_API_KEY", "env-secret")

	model := sigma.Model{ID: "claude-test", Provider: sigma.ProviderAnthropic}
	_, err := (sigma.ChainAuthResolver{}).Resolve(context.Background(), model, sigma.Options{})
	if err == nil {
		t.Fatal("Resolve returned nil error")
	}
	if !errors.Is(err, sigma.ErrCredentialUnavailable) {
		t.Fatalf("error %T does not match ErrCredentialUnavailable", err)
	}
	if strings.Contains(err.Error(), "env-secret") {
		t.Fatalf("error leaked secret: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("error = %q, want checked source", err.Error())
	}
}

func TestEnvironmentAuthResolverPrefersGoogleAPIKeyOverGeminiAPIKey(t *testing.T) {
	clearCredentialEnv(t)
	t.Setenv("GEMINI_API_KEY", "gemini-secret")
	t.Setenv("GOOGLE_API_KEY", "google-secret")

	model := sigma.Model{ID: "model", Provider: sigma.ProviderGoogle}
	credential, err := (sigma.EnvironmentAuthResolver{}).Resolve(context.Background(), model, sigma.Options{})
	if err != nil {
		t.Fatalf("Resolve returned error: %v", err)
	}
	if got, want := credential.Value, "google-secret"; got != want {
		t.Fatalf("credential value = %q, want %q", got, want)
	}
}

func clearCredentialEnv(t *testing.T) {
	t.Helper()

	for _, name := range []string{
		"OPENAI_API_KEY",
		"ANTHROPIC_AUTH_TOKEN",
		"ANTHROPIC_OAUTH_TOKEN",
		"ANTHROPIC_API_KEY",
		"GOOGLE_API_KEY",
		"GOOGLE_CLOUD_API_KEY",
		"GEMINI_API_KEY",
		"MISTRAL_API_KEY",
		"OPENROUTER_API_KEY",
		"CUSTOM_OPENAI_KEY",
		"COPILOT_GITHUB_TOKEN",
		"GH_TOKEN",
		"GITHUB_TOKEN",
		"DEEPSEEK_API_KEY",
		"GROQ_API_KEY",
		"CEREBRAS_API_KEY",
		"TOGETHER_API_KEY",
		"FIREWORKS_API_KEY",
		"OPENCODE_API_KEY",
		"XIAOMI_API_KEY",
		"QWEN_TOKEN_PLAN_API_KEY",
		"QWEN_TOKEN_PLAN_CN_API_KEY",
		"QWEN_TOKEN_PLAN_TEAM_API_KEY",
		"QWEN_TOKEN_PLAN_TEAM_CN_API_KEY",
		"QWEN_TOKEN_PLAN_INDIVIDUAL_API_KEY",
	} {
		t.Setenv(name, "")
	}
}

func TestChainAuthResolverDefaultCallbacksResolveAfterClient(t *testing.T) {
	clearCredentialEnv(t)

	model := sigma.Model{ID: "gpt-test", Provider: sigma.ProviderOpenAI}
	clientResolver := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{
			Type:   sigma.CredentialTypeAPIKey,
			Value:  "client-secret",
			Source: "client:test",
		}, nil
	})
	defaultCallback := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{
			Type:   sigma.CredentialTypeOAuthToken,
			Value:  "default-callback-secret",
			Source: "provider:test",
		}, nil
	})
	resolver := sigma.ChainAuthResolver{
		Client: clientResolver,
		DefaultProviderCallbacks: map[sigma.ProviderID]sigma.AuthResolver{
			sigma.ProviderOpenAI: defaultCallback,
		},
	}

	credential, err := resolver.Resolve(context.Background(), model, sigma.Options{})
	if err != nil {
		t.Fatalf("Resolve returned error: %v", err)
	}
	if got, want := credential.Value, "client-secret"; got != want {
		t.Fatalf("credential = %q, want %q (default callbacks must not outrank the client resolver)", got, want)
	}

	missingClient := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{}, sigma.ErrCredentialUnavailable
	})
	credential, err = (sigma.ChainAuthResolver{
		Client: missingClient,
		DefaultProviderCallbacks: map[sigma.ProviderID]sigma.AuthResolver{
			sigma.ProviderOpenAI: defaultCallback,
		},
	}).Resolve(context.Background(), model, sigma.Options{})
	if err != nil {
		t.Fatalf("Resolve(fallback) returned error: %v", err)
	}
	if got, want := credential.Value, "default-callback-secret"; got != want {
		t.Fatalf("fallback credential = %q, want %q", got, want)
	}
}

func TestClientDefaultProviderCallbackDoesNotOverrideClientResolver(t *testing.T) {
	clearCredentialEnv(t)

	script := sigmatest.Script{
		Final: sigma.AssistantMessage{
			Content:    []sigma.ContentBlock{sigma.Text("ok")},
			StopReason: sigma.StopReasonEndTurn,
		},
	}
	provider := sigmatest.NewFauxProvider(script, script)
	registry, err := sigmatest.Registry(provider)
	if err != nil {
		t.Fatalf("sigmatest.Registry returned error: %v", err)
	}
	callback := sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
		return sigma.Credential{Type: sigma.CredentialTypeOAuthToken, Value: "callback-secret", Source: "provider:test"}, nil
	})
	client := sigma.NewClient(
		sigma.WithRegistry(registry),
		sigma.WithAuthResolver(sigma.AuthResolverFunc(func(context.Context, sigma.Model, sigma.Options) (sigma.Credential, error) {
			return sigma.Credential{Type: sigma.CredentialTypeAPIKey, Value: "client-secret", Source: "client:test"}, nil
		})),
		sigma.WithDefaultOptions(sigma.WithProviderAuthResolver(sigmatest.ProviderID, callback)),
	)

	model := sigmatest.TextModel()
	req := sigma.Request{Messages: []sigma.Message{sigma.UserText("hi")}}
	if _, err := client.Complete(context.Background(), model, req); err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}
	capture, ok := provider.LastRequest()
	if !ok {
		t.Fatal("LastRequest returned no request")
	}
	credential, err := capture.Options.AuthResolver.Resolve(context.Background(), model, capture.Options)
	if err != nil {
		t.Fatalf("Resolve returned error: %v", err)
	}
	if got, want := credential.Value, "client-secret"; got != want {
		t.Fatalf("credential = %q, want %q (client-default callback outranked WithAuthResolver)", got, want)
	}

	// A request-scoped callback still takes precedence over the client resolver.
	if _, err := client.Complete(context.Background(), model, req, sigma.WithProviderAuthResolver(sigmatest.ProviderID, callback)); err != nil {
		t.Fatalf("Complete(request-scoped) returned error: %v", err)
	}
	capture, ok = provider.LastRequest()
	if !ok {
		t.Fatal("LastRequest returned no request")
	}
	credential, err = capture.Options.AuthResolver.Resolve(context.Background(), model, capture.Options)
	if err != nil {
		t.Fatalf("Resolve(request-scoped) returned error: %v", err)
	}
	if got, want := credential.Value, "callback-secret"; got != want {
		t.Fatalf("request-scoped credential = %q, want %q", got, want)
	}
}

// Vertex AI takes Google Cloud API keys or ADC. GOOGLE_API_KEY is the Gemini
// API key convention; read for Vertex it was sent ahead of a configured ADC
// token provider and rejected.
func TestEnvironmentAuthResolverVertexIgnoresGeminiAPIKey(t *testing.T) {
	t.Parallel()

	resolver := sigma.EnvironmentAuthResolver{
		LookupEnv: func(name string) (string, bool) {
			if name == "GOOGLE_API_KEY" {
				return "gemini-key", true
			}
			return "", false
		},
	}
	vertex := func(provider sigma.ProviderID) bool {
		return provider == sigma.ProviderGoogleVertex ||
			provider == sigma.ProviderGoogleVertexOpenAI ||
			provider == sigma.ProviderGoogleVertexAnthropic
	}
	var models []sigma.Model
	registry := sigma.DefaultRegistry()
	for _, model := range registry.ListModels() {
		if vertex(model.Provider) {
			models = append(models, model)
		}
	}
	for _, model := range registry.ListImageModels() {
		if vertex(model.Provider) {
			models = append(models, sigma.Model{ID: model.ID, Provider: model.Provider, ProviderMetadata: model.ProviderMetadata})
		}
	}
	for _, model := range registry.ListEmbeddingModels() {
		if vertex(model.Provider) {
			models = append(models, sigma.Model{ID: model.ID, Provider: model.Provider, ProviderMetadata: model.ProviderMetadata})
		}
	}
	if len(models) == 0 {
		t.Fatal("catalog has no Vertex models")
	}
	for _, provider := range []sigma.ProviderID{sigma.ProviderGoogleVertex, sigma.ProviderGoogleVertexOpenAI, sigma.ProviderGoogleVertexAnthropic} {
		models = append(models, sigma.Model{ID: "model", Provider: provider})
	}
	for _, model := range models {
		if got, want := resolver.EnvVars(model), []string{"GOOGLE_CLOUD_API_KEY"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("%s/%s: EnvVars() = %#v, want %#v", model.Provider, model.ID, got, want)
		}
		if credential, err := resolver.Resolve(context.Background(), model, sigma.Options{}); !errors.Is(err, sigma.ErrCredentialUnavailable) {
			t.Fatalf("%s/%s: Resolve = %q, %v; want credential unavailable", model.Provider, model.ID, credential.Source, err)
		}
	}
}

// Bedrock's environment API key is its bearer token. The AWS signing
// variables are read by the Bedrock credential chain, which signs with them;
// listed as API keys, the access key ID alone was sent as a bearer token.
func TestBedrockCatalogModelsUseBearerTokenEnvironment(t *testing.T) {
	t.Parallel()

	registry := sigma.DefaultRegistry()
	var models []sigma.Model
	for _, model := range registry.ListModels() {
		if model.Provider == sigma.ProviderAmazonBedrock {
			models = append(models, model)
		}
	}
	for _, model := range registry.ListEmbeddingModels() {
		if model.Provider == sigma.ProviderAmazonBedrock {
			models = append(models, sigma.Model{ID: model.ID, Provider: model.Provider, ProviderMetadata: model.ProviderMetadata})
		}
	}
	if len(models) == 0 {
		t.Fatal("catalog has no Bedrock models")
	}
	for _, model := range models {
		if got, want := (sigma.EnvironmentAuthResolver{}).EnvVars(model), []string{"AWS_BEARER_TOKEN_BEDROCK"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: EnvVars() = %#v, want %#v", model.ID, got, want)
		}
	}
}

// EnvironmentAPIKeyAuth falls back to a model's environment API keys, which
// for Bedrock are not the AWS signing variables. Not parallel: it sets the
// environment.
func TestEnvironmentAPIKeyAuthIgnoresAWSSigningVariablesForBedrock(t *testing.T) {
	clearCredentialEnv(t)
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAEXAMPLE")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret")
	t.Setenv("AWS_SESSION_TOKEN", "session")

	model, ok := sigma.DefaultRegistry().Model(sigma.ProviderAmazonBedrock, "anthropic.claude-sonnet-4-5-20250929-v1:0")
	if !ok {
		t.Fatal("catalog Bedrock model not found")
	}
	resolution, ok, err := sigma.ResolveProviderAuth(context.Background(), model, sigma.Options{}, sigma.ProviderAuth{APIKey: sigma.EnvironmentAPIKeyAuth("")}, nil)
	if err != nil {
		t.Fatalf("ResolveProviderAuth returned error: %v", err)
	}
	if ok {
		t.Fatalf("resolved %q from %s, want no API key from the AWS signing variables", resolution.Credential.Value, resolution.Source)
	}
}
