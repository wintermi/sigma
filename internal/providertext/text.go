// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package providertext

import (
	"encoding/json"
	"strings"
)

// Clean removes invalid UTF-8 before provider JSON encoding.
func Clean(text string) string {
	return strings.ToValidUTF8(text, "")
}

// ToolArgumentsText serializes tool-call arguments for provider payloads:
// nil becomes an empty JSON object and pre-serialized strings pass through.
func ToolArgumentsText(arguments any) (string, error) {
	if arguments == nil {
		return "{}", nil
	}
	if text, ok := arguments.(string); ok {
		return text, nil
	}
	data, err := json.Marshal(arguments)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// ResponsesStoredKey records whether the originating request stored response items.
const ResponsesStoredKey = "responses_stored"

// ResponsesStored uses the caller's fallback only for records that predate
// storage tracking. Malformed values never establish storage.
func ResponsesStored(metadata map[string]any, legacyDefault bool) bool {
	value, exists := metadata[ResponsesStoredKey]
	if !exists {
		return legacyDefault
	}
	stored, _ := value.(bool)
	return stored
}

// HasResponsesItem reports whether a block carries a tracked Responses
// reference, including an unstored item retained only for history.
func HasResponsesItem(metadata map[string]any) bool {
	_, tracked := metadata[ResponsesStoredKey].(bool)
	return tracked && ResponsesItemID(metadata) != ""
}

// ResponsesItemID returns the provider item identifier, preferring id when
// both supported metadata keys are present.
func ResponsesItemID(metadata map[string]any) string {
	if id, ok := metadata["id"].(string); ok && id != "" {
		return id
	}
	id, _ := metadata["item_id"].(string)
	return id
}
