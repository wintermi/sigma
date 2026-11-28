// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package jsonutil

import (
	"encoding/json"
	"unicode/utf8"
)

// CloneDecoded deep-copies a value that is already in the form Decode
// produces: map[string]any, []any, valid UTF-8 strings, valid json.Number
// values, bools, and nil. It returns exactly what encoding the value and
// decoding it again would, including nil for nil maps and slices, without
// the encoding. It reports false for any other value, such as float64 or a
// struct, which callers must still encode to normalize.
func CloneDecoded(value any) (any, bool) {
	switch v := value.(type) {
	case nil:
		return nil, true
	case map[string]any:
		if v == nil {
			return nil, true
		}
		out := make(map[string]any, len(v))
		for key, item := range v {
			if !utf8.ValidString(key) {
				return nil, false
			}
			cloned, ok := CloneDecoded(item)
			if !ok {
				return nil, false
			}
			out[key] = cloned
		}
		return out, true
	case []any:
		if v == nil {
			return nil, true
		}
		out := make([]any, len(v))
		for i, item := range v {
			cloned, ok := CloneDecoded(item)
			if !ok {
				return nil, false
			}
			out[i] = cloned
		}
		return out, true
	case string:
		return v, utf8.ValidString(v)
	case json.Number:
		return v, validNumber(v)
	case bool:
		return v, true
	default:
		return nil, false
	}
}

// validNumber reports whether n is a JSON number literal, as encoding a
// json.Number requires: a valid JSON value that starts with a minus sign or
// digit and ends with a digit can only be a number.
func validNumber(n json.Number) bool {
	return len(n) > 0 && (n[0] == '-' || isDigit(n[0])) && isDigit(n[len(n)-1]) && json.Valid([]byte(n))
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}
