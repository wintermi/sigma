// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package qwen

import (
	"net/http"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/provider/openai"
)

const (
	// DefaultBaseURL is the Qwen Token Plan international (QwenCloud)
	// OpenAI-compatible API base URL. The former
	// token-plan.ap-southeast-1.maas.aliyuncs.com host reaches the same gateway.
	DefaultBaseURL = "https://token-plan.maas.qwencloudapi.com/compatible-mode/v1"
	// DefaultCNBaseURL is the Qwen Token Plan China (Qianwen AI Platform)
	// OpenAI-compatible API base URL. The former
	// token-plan.cn-beijing.maas.aliyuncs.com host reaches the same gateway.
	DefaultCNBaseURL = "https://token-plan.maas.qianwenaiapi.com/compatible-mode/v1"
)

// Provider adapts Qwen Token Plan's OpenAI-compatible Chat Completions endpoint to sigma.
type Provider = openai.Provider

// ProviderOption configures a Provider.
type ProviderOption = openai.ProviderOption

// NewProvider constructs a Qwen Token Plan international provider.
func NewProvider(opts ...ProviderOption) *Provider {
	providerOpts := append([]ProviderOption{openai.WithDefaultBaseURL(DefaultBaseURL)}, opts...)
	return openai.NewProvider(providerOpts...)
}

// NewIndividualProvider constructs a Qwen Token Plan Individual provider.
func NewIndividualProvider(opts ...ProviderOption) *Provider {
	return NewProvider(opts...)
}

// NewCNProvider constructs a Qwen Token Plan China provider.
func NewCNProvider(opts ...ProviderOption) *Provider {
	providerOpts := append([]ProviderOption{openai.WithDefaultBaseURL(DefaultCNBaseURL)}, opts...)
	return openai.NewProvider(providerOpts...)
}

// NewIndividualCNProvider constructs a Qwen Token Plan Individual provider on
// the China endpoint.
func NewIndividualCNProvider(opts ...ProviderOption) *Provider {
	return NewCNProvider(opts...)
}

// WithBaseURL configures the provider base URL, for example an httptest server URL.
func WithBaseURL(baseURL string) ProviderOption {
	return openai.WithBaseURL(baseURL)
}

// WithHTTPClient configures the provider fallback HTTP client.
func WithHTTPClient(client *http.Client) ProviderOption {
	return openai.WithHTTPClient(client)
}

// WithHeader configures a provider default request header.
func WithHeader(key, value string) ProviderOption {
	return openai.WithHeader(key, value)
}

// WithHeaders configures provider default request headers.
func WithHeaders(headers map[string]string) ProviderOption {
	return openai.WithHeaders(headers)
}

// Register adds a Qwen Token Plan international text provider to registry.
func Register(registry *sigma.Registry, opts ...ProviderOption) error {
	if registry == nil {
		return &sigma.Error{Code: sigma.ErrorUnsupported, Message: "registry is required"}
	}
	return registry.RegisterTextProvider(sigma.ProviderQwenTokenPlan, NewProvider(opts...))
}

// RegisterIndividual adds a Qwen Token Plan Individual text provider to registry.
func RegisterIndividual(registry *sigma.Registry, opts ...ProviderOption) error {
	if registry == nil {
		return &sigma.Error{Code: sigma.ErrorUnsupported, Message: "registry is required"}
	}
	return registry.RegisterTextProvider(sigma.ProviderQwenTokenPlanIndividual, NewIndividualProvider(opts...))
}

// RegisterCN adds a Qwen Token Plan China text provider to registry.
func RegisterCN(registry *sigma.Registry, opts ...ProviderOption) error {
	if registry == nil {
		return &sigma.Error{Code: sigma.ErrorUnsupported, Message: "registry is required"}
	}
	return registry.RegisterTextProvider(sigma.ProviderQwenTokenPlanCN, NewCNProvider(opts...))
}

// RegisterIndividualCN adds a Qwen Token Plan Individual China text provider
// to registry.
func RegisterIndividualCN(registry *sigma.Registry, opts ...ProviderOption) error {
	if registry == nil {
		return &sigma.Error{Code: sigma.ErrorUnsupported, Message: "registry is required"}
	}
	return registry.RegisterTextProvider(sigma.ProviderQwenTokenPlanIndividualCN, NewIndividualCNProvider(opts...))
}

// RegisterDefault adds a Qwen Token Plan international text provider to sigma's default registry.
func RegisterDefault(opts ...ProviderOption) error {
	return sigma.RegisterDefaultTextProvider(sigma.ProviderQwenTokenPlan, NewProvider(opts...))
}

// RegisterDefaultIndividual adds a Qwen Token Plan Individual text provider to sigma's default registry.
func RegisterDefaultIndividual(opts ...ProviderOption) error {
	return sigma.RegisterDefaultTextProvider(sigma.ProviderQwenTokenPlanIndividual, NewIndividualProvider(opts...))
}

// RegisterDefaultCN adds a Qwen Token Plan China text provider to sigma's default registry.
func RegisterDefaultCN(opts ...ProviderOption) error {
	return sigma.RegisterDefaultTextProvider(sigma.ProviderQwenTokenPlanCN, NewCNProvider(opts...))
}

// RegisterDefaultIndividualCN adds a Qwen Token Plan Individual China text
// provider to sigma's default registry.
func RegisterDefaultIndividualCN(opts ...ProviderOption) error {
	return sigma.RegisterDefaultTextProvider(sigma.ProviderQwenTokenPlanIndividualCN, NewIndividualCNProvider(opts...))
}
