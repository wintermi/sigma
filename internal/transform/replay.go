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
	if len(req.Messages) == 0 {
		return req
	}
	// Delayed results still belong to a discarded call across unrelated turns.
	// A retained call reusing the ID starts a new exchange.
	var discarded map[string]bool
	var messages []sigma.Message
	ensureCopied := func(index int) {
		if messages != nil {
			return
		}
		messages = make([]sigma.Message, index, len(req.Messages))
		copy(messages, req.Messages[:index])
	}
	for i := range req.Messages {
		message := req.Messages[i]
		if message.Role != sigma.RoleAssistant {
			if message.Role == sigma.RoleTool && discarded[message.ToolCallID] {
				ensureCopied(i)
				continue
			}
			if messages != nil {
				messages = append(messages, message)
			}
			continue
		}
		failed := message.StopReason == sigma.StopReasonError || message.StopReason == sigma.StopReasonAborted
		compatible := message.Provider == model.Provider && message.API == model.API && message.Model == model.ID &&
			model.API == sigma.APIAnthropicMessages && hostedProvenanceMatches(model, message)
		if !failed && len(discarded) > 0 {
			for j := range message.Content {
				block := message.Content[j]
				if block.Type == sigma.ContentBlockToolCall && (compatible || isClientToolCall(block)) {
					delete(discarded, block.ToolCallID)
				}
			}
		}
		// Most turns replay unchanged; they are kept as they are rather than
		// copied, as some providers prepare a request more than once.
		if !failed && replayKeepsContent(message.Content, compatible) {
			if messages != nil {
				messages = append(messages, message)
			}
			continue
		}
		ensureCopied(i)
		content := make([]sigma.ContentBlock, 0, len(message.Content))
		for j := range message.Content {
			block := message.Content[j]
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
	if messages != nil {
		req.Messages = messages
	}
	return req
}

// replayKeepsContent reports whether a turn that did not fail replays all of
// its content unchanged: nothing is replaced unless it is a generated image,
// and nothing is dropped or stripped unless it is a hosted tool call or
// carries a hosted-replay envelope for another target.
func replayKeepsContent(content []sigma.ContentBlock, compatible bool) bool {
	for i := range content {
		block := &content[i]
		if block.Type == sigma.ContentBlockImage {
			return false
		}
		if compatible {
			continue
		}
		if block.Type == sigma.ContentBlockToolCall && !isClientToolCall(*block) {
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
	for i := range message.Content {
		value, ok := message.Content[i].ProviderMetadata["anthropic_hosted_replay"]
		if !ok {
			continue
		}
		if m, isMap := value.(map[string]any); isMap {
			if provider, api, modelID, fastOK := hostedProvenanceFromMap(m); fastOK {
				if provider != model.Provider || api != model.API || modelID != model.ID {
					return false
				}
				continue
			}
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

func hostedProvenanceFromMap(m map[string]any) (sigma.ProviderID, sigma.API, sigma.ModelID, bool) {
	if m == nil {
		return "", "", "", false
	}
	for key := range m {
		if (key != "provider" && strings.EqualFold(key, "provider")) ||
			(key != "api" && strings.EqualFold(key, "api")) ||
			(key != "model" && strings.EqualFold(key, "model")) {
			return "", "", "", false
		}
	}
	provider, ok := optionalStringField(m, "provider")
	if !ok {
		return "", "", "", false
	}
	api, ok := optionalStringField(m, "api")
	if !ok {
		return "", "", "", false
	}
	model, ok := optionalStringField(m, "model")
	if !ok {
		return "", "", "", false
	}
	return sigma.ProviderID(provider), sigma.API(api), sigma.ModelID(model), true
}

func optionalStringField(m map[string]any, key string) (string, bool) {
	val, exists := m[key]
	if !exists || val == nil {
		return "", true
	}
	s, ok := val.(string)
	return s, ok
}
