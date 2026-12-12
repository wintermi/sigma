// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"

	"github.com/wintermi/sigma/internal/jsonutil"
)

// contentBlockJSONKeys is derived from ContentBlock's json struct tags so the
// known-key set cannot drift when fields are added to the struct.
var contentBlockJSONKeys = contentBlockKnownJSONKeys()

func contentBlockKnownJSONKeys() map[string]struct{} {
	blockType := reflect.TypeFor[ContentBlock]()
	keys := make(map[string]struct{}, blockType.NumField())
	for field := range blockType.Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = field.Name
		}
		keys[name] = struct{}{}
	}
	return keys
}

// isKnownContentBlockKey matches encoding/json field resolution: an exact tag
// match or a case-insensitive fallback both bind to the struct field.
func isKnownContentBlockKey(key string) bool {
	if _, known := contentBlockJSONKeys[key]; known {
		return true
	}
	for known := range contentBlockJSONKeys {
		if strings.EqualFold(known, key) {
			return true
		}
	}
	return false
}

func (b ContentBlock) MarshalJSON() ([]byte, error) {
	type contentBlockJSON ContentBlock
	data, err := json.Marshal(contentBlockJSON(b))
	if err != nil {
		return nil, err
	}
	if len(b.ExtraFields) == 0 {
		return data, nil
	}

	var extras map[string]any
	for key, value := range b.ExtraFields {
		if isKnownContentBlockKey(key) {
			continue
		}
		if extras == nil {
			extras = make(map[string]any, len(b.ExtraFields))
		}
		extras[key] = value
	}
	if len(extras) == 0 {
		return data, nil
	}
	extraBytes, err := json.Marshal(extras)
	if err != nil {
		return nil, err
	}
	if len(data) == 2 {
		return extraBytes, nil
	}
	merged := make([]byte, 0, len(data)+len(extraBytes)-1)
	merged = append(merged, data[:len(data)-1]...)
	merged = append(merged, ',')
	merged = append(merged, extraBytes[1:]...)
	return merged, nil
}

func (b *ContentBlock) UnmarshalJSON(data []byte) error {
	if b == nil {
		return errors.New("sigma: nil ContentBlock")
	}
	type contentBlockJSON ContentBlock
	var decoded contentBlockJSON
	if err := decodeStrictUseNumber(data, &decoded); err == nil {
		*b = ContentBlock(decoded)
		return nil
	} else if !strings.HasPrefix(err.Error(), "json: unknown field ") {
		return err
	}

	decoded = contentBlockJSON{}
	if err := decodeUseNumber(data, &decoded); err != nil {
		return err
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	var extras map[string]any
	for key, raw := range fields {
		if isKnownContentBlockKey(key) {
			continue
		}
		var value any
		if err := decodeUseNumber(raw, &value); err != nil {
			return err
		}
		if extras == nil {
			extras = make(map[string]any)
		}
		extras[key] = value
	}

	*b = ContentBlock(decoded)
	b.ExtraFields = extras
	return nil
}

func (c *ToolCall) UnmarshalJSON(data []byte) error {
	if c == nil {
		return errors.New("sigma: nil ToolCall")
	}
	type toolCallJSON ToolCall
	var decoded toolCallJSON
	if err := decodeUseNumber(data, &decoded); err != nil {
		return err
	}
	*c = ToolCall(decoded)
	return nil
}

// decodeUseNumber decodes a single JSON value with number precision preserved,
// rejecting trailing data.
func decodeUseNumber(data []byte, out any) error {
	return jsonutil.Decode(data, out)
}

// decodeStrictUseNumber decodes like decodeUseNumber but also rejects unknown
// struct fields.
func decodeStrictUseNumber(data []byte, out any) error {
	return jsonutil.DecodeStrict(data, out) //nolint:wrapcheck // Preserves encoding/json decode errors directly.
}
