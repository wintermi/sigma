// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package jsonutil

import (
	"encoding/json"
	"math"
	"strconv"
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

// NormalizeValue converts common Go JSON-shaped values (including
// []map[string]any, []string, integers, and standard decimal float64s) into
// the exact isolated form json.Marshal followed by Decode produces, without
// encoding or decoding. It returns false for any other value so callers can
// fall back to json.Marshal and Decode.
func NormalizeValue(value any) (any, bool) {
	switch v := value.(type) {
	case nil:
		return nil, true
	case map[string]any:
		return normalizeMap(v)
	case []any:
		if v == nil {
			return nil, true
		}
		out := make([]any, len(v))
		for i, item := range v {
			cloned, ok := NormalizeValue(item)
			if !ok {
				return nil, false
			}
			out[i] = cloned
		}
		return out, true
	case []map[string]any:
		if v == nil {
			return nil, true
		}
		out := make([]any, len(v))
		for i, item := range v {
			cloned, ok := normalizeMap(item)
			if !ok {
				return nil, false
			}
			out[i] = cloned
		}
		return out, true
	case []string:
		if v == nil {
			return nil, true
		}
		out := make([]any, len(v))
		for i, item := range v {
			if !utf8.ValidString(item) {
				return nil, false
			}
			out[i] = item
		}
		return out, true
	case string:
		return v, utf8.ValidString(v)
	case json.Number:
		return v, validNumber(v)
	case bool:
		return v, true
	case int:
		return json.Number(strconv.Itoa(v)), true
	case int64:
		return json.Number(strconv.FormatInt(v, 10)), true
	case int32:
		return json.Number(strconv.FormatInt(int64(v), 10)), true
	case int16:
		return json.Number(strconv.FormatInt(int64(v), 10)), true
	case int8:
		return json.Number(strconv.FormatInt(int64(v), 10)), true
	case uint:
		return json.Number(strconv.FormatUint(uint64(v), 10)), true
	case uint64:
		return json.Number(strconv.FormatUint(v, 10)), true
	case uint32:
		return json.Number(strconv.FormatUint(uint64(v), 10)), true
	case uint16:
		return json.Number(strconv.FormatUint(uint64(v), 10)), true
	case uint8:
		return json.Number(strconv.FormatUint(uint64(v), 10)), true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, false
		}
		abs := math.Abs(v)
		if v == 0 || (abs >= 1e-6 && abs < 1e21) {
			return json.Number(strconv.FormatFloat(v, 'f', -1, 64)), true
		}
		return nil, false
	default:
		return nil, false
	}
}

func normalizeMap(v map[string]any) (any, bool) {
	if v == nil {
		return nil, true
	}
	out := make(map[string]any, len(v))
	for key, item := range v {
		if !utf8.ValidString(key) {
			return nil, false
		}
		cloned, ok := NormalizeValue(item)
		if !ok {
			return nil, false
		}
		out[key] = cloned
	}
	return out, true
}

// validNumber reports whether n is a valid RFC 8259 JSON number literal
// without allocating a byte copy.
func validNumber(n json.Number) bool {
	s := string(n)
	i := 0
	if len(s) == 0 {
		return false
	}
	if s[i] == '-' {
		i++
		if i == len(s) {
			return false
		}
	}
	if s[i] == '0' {
		i++
	} else if s[i] >= '1' && s[i] <= '9' {
		i++
		for i < len(s) && isDigit(s[i]) {
			i++
		}
	} else {
		return false
	}
	if i < len(s) && s[i] == '.' {
		i++
		if i == len(s) || !isDigit(s[i]) {
			return false
		}
		for i < len(s) && isDigit(s[i]) {
			i++
		}
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		if i == len(s) || !isDigit(s[i]) {
			return false
		}
		for i < len(s) && isDigit(s[i]) {
			i++
		}
	}
	return i == len(s)
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}
