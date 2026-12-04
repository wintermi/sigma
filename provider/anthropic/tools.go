// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package anthropic

import "github.com/wintermi/sigma"

const providerToolOptionTypeKey = "type"

// Tools provides factories for Anthropic server-side provider-defined tools.
var Tools = struct {
	WebSearch     func(opts ...WebSearchOption) sigma.Tool
	WebFetch      func(opts ...WebFetchOption) sigma.Tool
	CodeExecution func() sigma.Tool
}{
	WebSearch:     webSearchTool,
	WebFetch:      webFetchTool,
	CodeExecution: codeExecutionTool,
}

// WebSearchOption configures Anthropic web search.
type WebSearchOption func(*webSearchConfig)

type webSearchConfig struct {
	maxUses        int
	allowedDomains []string
	blockedDomains []string
	userLocation   *WebSearchLocation
}

// WebSearchLocation configures approximate user location for search. Empty
// fields are omitted.
type WebSearchLocation struct {
	City     string
	Region   string
	Country  string
	Timezone string
}

// WithMaxUses caps the number of searches in one request. Values below 1 are
// not sent.
func WithMaxUses(maxUses int) WebSearchOption {
	return func(config *webSearchConfig) { config.maxUses = maxUses }
}

// WithAllowedDomains limits search results to domains.
func WithAllowedDomains(domains ...string) WebSearchOption {
	return func(config *webSearchConfig) { config.allowedDomains = domains }
}

// WithBlockedDomains excludes domains from search results.
func WithBlockedDomains(domains ...string) WebSearchOption {
	return func(config *webSearchConfig) { config.blockedDomains = domains }
}

// WithWebSearchUserLocation sends an approximate user location so results
// can be localised.
func WithWebSearchUserLocation(location WebSearchLocation) WebSearchOption {
	return func(config *webSearchConfig) { config.userLocation = &location }
}

func webSearchTool(opts ...WebSearchOption) sigma.Tool {
	config := webSearchConfig{}
	for _, opt := range opts {
		opt(&config)
	}
	return providerTool("web_search", "web_search_20250305", webSearchOptions(config))
}

func webSearchOptions(config webSearchConfig) map[string]any {
	options := make(map[string]any)
	if config.maxUses > 0 {
		options["max_uses"] = config.maxUses
	}
	if len(config.allowedDomains) > 0 {
		options["allowed_domains"] = config.allowedDomains
	}
	if len(config.blockedDomains) > 0 {
		options["blocked_domains"] = config.blockedDomains
	}
	if config.userLocation != nil {
		location := map[string]any{providerToolOptionTypeKey: "approximate"}
		if config.userLocation.City != "" {
			location["city"] = config.userLocation.City
		}
		if config.userLocation.Region != "" {
			location["region"] = config.userLocation.Region
		}
		if config.userLocation.Country != "" {
			location["country"] = config.userLocation.Country
		}
		if config.userLocation.Timezone != "" {
			location["timezone"] = config.userLocation.Timezone
		}
		options["user_location"] = location
	}
	return options
}

// WebFetchOption configures Anthropic web fetch.
type WebFetchOption func(*webFetchConfig)

type webFetchConfig struct {
	maxUses          int
	allowedDomains   []string
	blockedDomains   []string
	citations        *WebFetchCitations
	maxContentTokens int
}

// WebFetchCitations configures citations for fetched content.
type WebFetchCitations struct {
	Enabled bool
}

// WithWebFetchMaxUses caps the number of fetches in one request. Values below
// 1 are not sent.
func WithWebFetchMaxUses(maxUses int) WebFetchOption {
	return func(config *webFetchConfig) { config.maxUses = maxUses }
}

// WithWebFetchAllowedDomains limits fetches to domains.
func WithWebFetchAllowedDomains(domains ...string) WebFetchOption {
	return func(config *webFetchConfig) { config.allowedDomains = domains }
}

// WithWebFetchBlockedDomains blocks fetches from domains.
func WithWebFetchBlockedDomains(domains ...string) WebFetchOption {
	return func(config *webFetchConfig) { config.blockedDomains = domains }
}

// WithCitations enables or disables citations for fetched content.
func WithCitations(enabled bool) WebFetchOption {
	return func(config *webFetchConfig) { config.citations = &WebFetchCitations{Enabled: enabled} }
}

// WithMaxContentTokens caps the tokens of fetched content added to the
// context. Values below 1 are not sent.
func WithMaxContentTokens(tokens int) WebFetchOption {
	return func(config *webFetchConfig) { config.maxContentTokens = tokens }
}

func webFetchTool(opts ...WebFetchOption) sigma.Tool {
	config := webFetchConfig{}
	for _, opt := range opts {
		opt(&config)
	}
	options := make(map[string]any)
	if config.maxUses > 0 {
		options["max_uses"] = config.maxUses
	}
	if len(config.allowedDomains) > 0 {
		options["allowed_domains"] = config.allowedDomains
	}
	if len(config.blockedDomains) > 0 {
		options["blocked_domains"] = config.blockedDomains
	}
	if config.citations != nil {
		options["citations"] = map[string]any{"enabled": config.citations.Enabled}
	}
	if config.maxContentTokens > 0 {
		options["max_content_tokens"] = config.maxContentTokens
	}
	return providerTool("web_fetch", "web_fetch_20260209", options)
}

func codeExecutionTool() sigma.Tool {
	return providerTool("code_execution", "code_execution_20260120", nil)
}

func providerTool(name string, providerType string, options map[string]any) sigma.Tool {
	if len(options) == 0 {
		options = nil
	}
	return sigma.Tool{
		Name:                   name,
		ProviderDefinedType:    providerType,
		ProviderDefinedOptions: options,
	}
}
