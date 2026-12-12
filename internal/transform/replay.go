// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package transform

import (
	"encoding/json"
	"strings"

	"github.com/wintermi/sigma"
)

// PrepareReplay removes incomplete tool exchanges before normalization or tool
// planning. Visible text from interrupted turns remains useful conversation
// context. Images a model generated are replaced with placeholder text. The
// original history is never changed.
func PrepareReplay(model sigma.Model, req sigma.Request) sigma.Request {
	// Delayed results still belong to a discarded call across unrelated turns.
	// A retained call reusing the ID starts a new exchange.
	var discarded map[string]bool
	messages := make([]sigma.Message, 0, len(req.Messages))
	for _, message := range req.Messages {
		if message.Role != sigma.RoleAssistant {
			if message.Role != sigma.RoleTool || !discarded[message.ToolCallID] {
				messages = append(messages, message)
			}
			continue
		}
		failed := message.StopReason == sigma.StopReasonError || message.StopReason == sigma.StopReasonAborted
		compatible := message.Provider == model.Provider && message.API == model.API && message.Model == model.ID &&
			model.API == sigma.APIAnthropicMessages && hostedProvenanceMatches(model, message)
		if !failed && len(discarded) > 0 {
			for _, block := range message.Content {
				if block.Type == sigma.ContentBlockToolCall && (compatible || isClientToolCall(block)) {
					delete(discarded, block.ToolCallID)
				}
			}
		}
		// Most turns replay unchanged; they are kept as they are rather than
		// copied, as some providers prepare a request more than once.
		if !failed && replayKeepsContent(message.Content, compatible) {
			messages = append(messages, message)
			continue
		}
		content := make([]sigma.ContentBlock, 0, len(message.Content))
		for _, block := range message.Content {
			hosted := block.Type == sigma.ContentBlockToolCall && !isClientToolCall(block)
			if failed || (hosted && !compatible) {
				if block.Type == sigma.ContentBlockToolCall {
					if discarded == nil {
						discarded = make(map[string]bool)
					}
					discarded[block.ToolCallID] = true
				}
				if failed && block.Type == sigma.ContentBlockText && strings.TrimSpace(block.Text) != "" {
					content = append(content, sigma.Text(block.Text))
				}
				continue
			}
			if block.Type == sigma.ContentBlockImage {
				content = append(content, sigma.Text(generatedImagePlaceholder))
				continue
			}
			if _, hosted := block.ProviderMetadata["anthropic_hosted_replay"]; hosted && !compatible {
				block = block.Clone()
				delete(block.ProviderMetadata, "anthropic_hosted_replay")
				if block.Type == sigma.ContentBlockText && block.Text == "" && block.Signature == "" && block.ProviderSignature == "" {
					continue
				}
			}
			content = append(content, block)
		}
		if len(content) == 0 && (failed || len(message.Content) > 0) {
			continue
		}
		message.Content = content
		if failed {
			message.ProviderThinkingLevel = ""
		}
		messages = append(messages, message)
	}
	req.Messages = messages
	return req
}

// replayKeepsContent reports whether a turn that did not fail replays all of
// its content unchanged: nothing is replaced unless it is a generated image,
// and nothing is dropped or stripped unless it is a hosted tool call or
// carries a hosted-replay envelope for another target.
func replayKeepsContent(content []sigma.ContentBlock, compatible bool) bool {
	for _, block := range content {
		if block.Type == sigma.ContentBlockImage {
			return false
		}
	}
	if compatible {
		return true
	}
	for _, block := range content {
		if block.Type == sigma.ContentBlockToolCall && !isClientToolCall(block) {
			return false
		}
		if _, hosted := block.ProviderMetadata["anthropic_hosted_replay"]; hosted {
			return false
		}
	}
	return true
}

// Malformed envelopes with compatible containing-message provenance are left
// for the Anthropic serializer to reject with a local invalid-request error.
func hostedProvenanceMatches(model sigma.Model, message sigma.Message) bool {
	for _, block := range message.Content {
		value, ok := block.ProviderMetadata["anthropic_hosted_replay"]
		if !ok {
			continue
		}
		data, err := json.Marshal(value)
		if err != nil {
			continue
		}
		var source struct {
			Provider sigma.ProviderID
			API      sigma.API
			Model    sigma.ModelID
		}
		if err := json.Unmarshal(data, &source); err != nil || string(data) == "null" {
			continue
		}
		if source.Provider != model.Provider || source.API != model.API || source.Model != model.ID {
			return false
		}
	}
	return true
}
