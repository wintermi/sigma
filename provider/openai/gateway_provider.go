// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"context"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/provider/anthropic"
)

type gatewayProvider struct {
	chat      *Provider
	responses *ResponsesProvider
	messages  *anthropic.Provider
}

// NewGatewayProvider routes Chat Completions, Responses and Anthropic Messages
// using the registered model API. An explicit base URL applies to all routes.
func NewGatewayProvider(openAIBaseURL, messagesBaseURL string, opts ...ProviderOption) sigma.TextProvider {
	chat := NewProvider(append([]ProviderOption{WithDefaultBaseURL(openAIBaseURL)}, opts...)...)
	return &gatewayProvider{
		chat:      chat,
		responses: &ResponsesProvider{base: chat},
		messages: anthropic.NewProvider(
			anthropic.WithDefaultBaseURL(messagesBaseURL),
			anthropic.WithBaseURL(chat.configuredBaseURL),
			anthropic.WithHTTPClient(chat.client),
			anthropic.WithHeaders(chat.headers),
		),
	}
}

func (p *gatewayProvider) API() sigma.API { return p.chat.API() }

func (p *gatewayProvider) AdditionalTextAPIs() []sigma.API {
	return []sigma.API{p.responses.API(), p.messages.API()}
}

func (p *gatewayProvider) Stream(ctx context.Context, model sigma.Model, req sigma.Request, opts sigma.Options) *sigma.Stream {
	switch model.API {
	case sigma.APIOpenAICompletions:
		return p.chat.Stream(ctx, model, req, opts)
	case sigma.APIOpenAIResponses:
		return p.responses.Stream(ctx, model, req, opts)
	case sigma.APIAnthropicMessages:
		return p.messages.Stream(ctx, model, req, opts)
	default:
		stream, writer := sigma.NewStream(ctx)
		err := &sigma.Error{Code: sigma.ErrorInvalidOptions, Message: "unsupported gateway model API", Provider: model.Provider, Model: model.ID}
		_ = writer.Error(ctx, err, sigma.AssistantMessage{Provider: model.Provider, Model: model.ID})
		return stream
	}
}
