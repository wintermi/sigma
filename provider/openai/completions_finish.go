// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"errors"
	"strings"

	"github.com/wintermi/sigma"
)

// finish resolves the stream once, preserving partial output on read errors.
func (c completionsCompat) finish(p *completionStreamParser, sawDone bool, streamErr error) (sigma.StopReason, error) {
	reason := p.finishReason
	if reason == "" {
		reason = sigma.StopReasonEndTurn
		if len(p.toolCalls) > 0 {
			reason = sigma.StopReasonToolCalls
		}
	}
	switch {
	case streamErr != nil:
		return reason, streamErr
	case p.finishReason == "" && (c.supportsFinishReason || !sawDone):
		return reason, errors.New("openai completions: stream ended without finish_reason")
	case reason == sigma.StopReasonUnknown:
		return reason, nativeFinishReasonError(p.model, p.rawFinishReason, p.nativeReason)
	case p.sawLegacyCall:
		return reason, completionsStreamProviderError(p.model, &streamError{Message: "Unsupported legacy function call"})
	case p.hasIncompleteToolCall():
		return sigma.StopReasonError, completionsStreamProviderError(p.model, &streamError{Message: "Incomplete tool call identity"})
	case reason == sigma.StopReasonToolCalls:
		return p.toolFinishReason()
	case reason == sigma.StopReasonEndTurn && c.classifyEmptyStop != nil && p.nativeReason != "" && len(p.toolCalls) == 0 && !p.hasVisibleText():
		return c.classifyEmptyStop(p.model, p.nativeReason)
	default:
		return reason, nil
	}
}

func (p *completionStreamParser) hasVisibleText() bool {
	return p.text != nil && strings.TrimSpace(p.text.String()) != ""
}

func (p *completionStreamParser) hasIncompleteToolCall() bool {
	for _, call := range p.toolCalls {
		if strings.TrimSpace(call.Name()) == "" || strings.TrimSpace(call.ID()) == "" {
			return true
		}
	}
	return false
}

// Some compatible servers end a plain answer with tool_calls. Recover only
// when the stream contains visible text and no invocation data.
func (p *completionStreamParser) toolFinishReason() (sigma.StopReason, error) {
	if len(p.toolCalls) == 0 {
		if p.rawFinishReason == "tool_calls" && p.hasVisibleText() {
			return sigma.StopReasonEndTurn, nil
		}
		return sigma.StopReasonError, completionsStreamProviderError(p.model, &streamError{Message: "Tool call finish reason without a supported tool call"})
	}
	return sigma.StopReasonToolCalls, nil
}

func stopReason(reason string) sigma.StopReason {
	switch reason {
	case "stop", "end":
		return sigma.StopReasonEndTurn
	case "length":
		return sigma.StopReasonMaxTokens
	case "tool_calls", "function_call":
		return sigma.StopReasonToolCalls
	case "content_filter":
		return sigma.StopReasonContentFilter
	default:
		return sigma.StopReasonUnknown
	}
}

// openRouterEmptyStop classifies the upstream reason when OpenRouter reports
// a normal stop without visible output. Unknown native reasons stay successful.
func openRouterEmptyStop(model sigma.Model, native string) (sigma.StopReason, error) {
	reason := strings.ToLower(native)
	switch reason {
	case "safety", "recitation", "language", "blocklist", "prohibited_content", "spii",
		"image_safety", "image_prohibited_content", "image_recitation", "refusal",
		"guardrail_intervened", "content_filter":
		return sigma.StopReasonContentFilter, nil
	case "length", "max_tokens":
		return sigma.StopReasonMaxTokens, nil
	case "model_context_window_exceeded":
		return sigma.StopReasonError, nativeFinishReasonError(model, reason, native)
	case "malformed_response", "malformed_function_call", "unexpected_tool_call",
		"too_many_tool_calls", "missing_thought_signature", "other", "finish_reason_unspecified",
		"image_other", "no_image", "error", "insufficient_system_resource":
		return sigma.StopReasonError, completionsStreamProviderError(model, &streamError{
			Message: "Provider returned an empty response (native_finish_reason: " + native + ")",
		})
	default:
		return sigma.StopReasonEndTurn, nil
	}
}

func providerFinishReasonError(model sigma.Model, reason string) error {
	switch reason {
	case "network_error", "model_context_window_exceeded":
		return finishReasonError(model, reason)
	default:
		return nil
	}
}

func finishReasonError(model sigma.Model, reason string) error {
	return nativeFinishReasonError(model, reason, "")
}

// nativeFinishReasonError appends a differing native finish reason to the
// message, keeping the "Provider finish_reason:" prefix classification matches.
func nativeFinishReasonError(model sigma.Model, reason string, nativeReason string) error {
	message := "Provider finish_reason: " + reason
	if nativeReason != "" && nativeReason != reason {
		message += " (native_finish_reason: " + nativeReason + ")"
	}
	return completionsStreamProviderError(model, &streamError{
		Message: message,
		Type:    reason,
		Code:    reason,
	})
}
