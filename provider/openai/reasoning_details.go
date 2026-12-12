// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

const orderedReasoningDetailsMetadataKey = "openai_reasoning_details"

func parseReasoningDetails(raw json.RawMessage) ([]any, error) {
	var details []any
	if err := json.Unmarshal(raw, &details); err != nil {
		return nil, fmt.Errorf("openai completions: decode reasoning_details: %w", err)
	}
	// json.Unmarshal already produced freshly owned JSON-shaped maps with
	// float64 numbers, so validate and normalize them in place.
	valid := make([]any, 0, len(details))
	for _, detail := range details {
		candidate, ok := detail.(map[string]any)
		if !ok || candidate == nil {
			continue
		}
		completeSignatureOnlyText(candidate)
		if !validReasoningDetail(candidate) {
			continue
		}
		valid = append(valid, candidate)
	}
	if len(valid) == 0 {
		return nil, nil
	}
	return valid, nil
}

func validatedReasoningDetails(value any) []any {
	switch details := value.(type) {
	case []any:
		return filterReasoningDetails(details)
	case []map[string]any:
		items := make([]any, len(details))
		for index, detail := range details {
			items[index] = detail
		}
		return filterReasoningDetails(items)
	default:
		return nil
	}
}

func filterReasoningDetails(details []any) []any {
	valid := make([]any, 0, len(details))
	for _, detail := range details {
		candidate, ok := cloneReasoningDetailMap(detail)
		if !ok {
			raw, err := json.Marshal(detail)
			if err != nil {
				continue
			}
			if err := json.Unmarshal(raw, &candidate); err != nil || candidate == nil {
				continue
			}
		}
		completeSignatureOnlyText(candidate)
		if !validReasoningDetail(candidate) {
			continue
		}
		valid = append(valid, candidate)
	}
	if len(valid) == 0 {
		return nil
	}
	return valid
}

// cloneReasoningDetailMap deep-clones standard JSON-decoded maps without
// round-tripping through encoding/json. It returns false for any non-JSON Go
// type so callers fall back to json.Marshal/Unmarshal for exact normalization.
func cloneReasoningDetailMap(detail any) (map[string]any, bool) {
	m, ok := detail.(map[string]any)
	if !ok || m == nil {
		return nil, false
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		cloned, ok := cloneReasoningJSONValue(v)
		if !ok {
			return nil, false
		}
		out[k] = cloned
	}
	return out, true
}

func cloneReasoningJSONValue(value any) (any, bool) {
	switch typed := value.(type) {
	case nil, bool, string:
		return typed, true
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return nil, false
		}
		return typed, true
	case map[string]any:
		if typed == nil {
			return nil, true
		}
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			cloned, ok := cloneReasoningJSONValue(v)
			if !ok {
				return nil, false
			}
			out[k] = cloned
		}
		return out, true
	case []any:
		if typed == nil {
			return nil, true
		}
		out := make([]any, len(typed))
		for i, item := range typed {
			cloned, ok := cloneReasoningJSONValue(item)
			if !ok {
				return nil, false
			}
			out[i] = cloned
		}
		return out, true
	default:
		return nil, false
	}
}

// reasoningDetails merges streamed reasoning details. While deltas extend the
// last detail's text or summary, that string is kept in a builder rather than
// the detail, so a long reasoning trace is not copied on every delta.
type reasoningDetails struct {
	items []any
	// openItem, when set, is the last item, whose openKey field is held in
	// open.
	openItem map[string]any
	openKey  string
	open     strings.Builder
}

func (r *reasoningDetails) add(detail any) {
	next, ok := detail.(map[string]any)
	if !ok || len(r.items) == 0 {
		r.push(detail)
		return
	}
	current, ok := r.items[len(r.items)-1].(map[string]any)
	if !ok || current["type"] != next["type"] || reasoningIdentityConflicts(current, next) {
		r.push(detail)
		return
	}
	var key string
	switch next["type"] {
	case "reasoning.text":
		key = "text"
	case "reasoning.summary":
		key = "summary"
	default:
		r.push(detail)
		return
	}
	nextText, ok := next[key].(string)
	if !ok {
		r.push(detail)
		return
	}
	if r.openItem == nil {
		currentText, ok := current[key].(string)
		if !ok {
			r.push(detail)
			return
		}
		r.open.WriteString(currentText)
		r.openItem, r.openKey = current, key
	}
	r.open.WriteString(nextText)
	fillMissingReasoningDetailString(current, next, "signature")
	fillMissingReasoningDetailString(current, next, "id")
	fillMissingReasoningDetailString(current, next, "format")
	fillMissingReasoningDetailValue(current, next, "index")
}

func (r *reasoningDetails) push(detail any) {
	r.close()
	r.items = append(r.items, detail)
}

// close writes the open text or summary back to the last item.
func (r *reasoningDetails) close() {
	if r.openItem == nil {
		return
	}
	r.openItem[r.openKey] = r.open.String()
	r.openItem, r.openKey = nil, ""
	r.open = strings.Builder{}
}

// all returns the merged details.
func (r *reasoningDetails) all() []any {
	r.close()
	return r.items
}

// Inputs have been validated and normalized by parseReasoningDetails.
func reasoningIdentityConflicts(current, next map[string]any) bool {
	for _, key := range []string{"id", "format", "signature"} {
		left, _ := current[key].(string)
		right, _ := next[key].(string)
		if left != "" && right != "" && left != right {
			return true
		}
	}
	left, leftOK := current["index"].(float64)
	right, rightOK := next["index"].(float64)
	return leftOK && rightOK && left != right
}

func fillMissingReasoningDetailString(target, source map[string]any, key string) {
	if value, _ := target[key].(string); value != "" {
		return
	}
	if value, _ := source[key].(string); value != "" {
		target[key] = value
	}
}

func fillMissingReasoningDetailValue(target, source map[string]any, key string) {
	if value, ok := target[key]; ok && value != nil {
		return
	}
	if value, ok := source[key]; ok && value != nil {
		target[key] = value
	}
}

// completeSignatureOnlyText gives a signed reasoning.text detail without text,
// such as Claude's final signature delta through OpenRouter, empty text so the
// signature merges into the detail it signs instead of being dropped.
func completeSignatureOnlyText(detail map[string]any) {
	if detail["type"] != "reasoning.text" || detail["text"] != nil {
		return
	}
	if signature, _ := detail["signature"].(string); signature != "" {
		detail["text"] = ""
	}
}

func validReasoningDetail(detail map[string]any) bool {
	if !optionalNilOrString(detail, "id") || !optionalString(detail, "format") || !optionalNumber(detail, "index") {
		return false
	}
	detailType, _ := detail["type"].(string)
	switch detailType {
	case "reasoning.summary":
		_, ok := detail["summary"].(string)
		return ok
	case "reasoning.encrypted":
		_, ok := detail["data"].(string)
		return ok
	case "reasoning.text":
		if _, ok := detail["text"].(string); !ok {
			return false
		}
		return optionalNilOrString(detail, "signature")
	default:
		return false
	}
}

func optionalNilOrString(values map[string]any, key string) bool {
	value, ok := values[key]
	if !ok || value == nil {
		return true
	}
	_, ok = value.(string)
	return ok
}

func optionalString(values map[string]any, key string) bool {
	value, ok := values[key]
	if !ok {
		return true
	}
	_, ok = value.(string)
	return ok
}

func optionalNumber(values map[string]any, key string) bool {
	value, ok := values[key]
	if !ok {
		return true
	}
	_, ok = value.(float64)
	return ok
}
