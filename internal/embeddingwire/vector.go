// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

// Package embeddingwire validates provider vectors before conversion.
package embeddingwire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
)

// Decode accepts a nonempty JSON array of numbers representable as finite float32s.
func Decode(raw json.RawMessage) ([]float32, error) {
	if vector, ok := decodeNumberArray(raw); ok {
		return vector, nil
	}
	return decodeJSON(raw)
}

// decodeNumberArray parses the usual vector, an array of JSON numbers, in one
// pass without allocating per element. It reports false for any other input,
// which decodeJSON then accepts or rejects with its error. Numbers are
// checked against the JSON grammar first, as ParseFloat also accepts forms
// such as hex floats and a leading plus sign that JSON does not.
func decodeNumberArray(data []byte) ([]float32, bool) {
	i := skipJSONSpace(data, 0)
	if i >= len(data) || data[i] != '[' {
		return nil, false
	}
	i = skipJSONSpace(data, i+1)
	vector := make([]float32, 0, bytes.Count(data, []byte{','})+1)
	for {
		end := jsonNumberEnd(data, i)
		if end < 0 {
			return nil, false
		}
		value, err := strconv.ParseFloat(string(data[i:end]), 32)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, false
		}
		vector = append(vector, float32(value))
		i = skipJSONSpace(data, end)
		if i >= len(data) {
			return nil, false
		}
		switch data[i] {
		case ',':
			i = skipJSONSpace(data, i+1)
		case ']':
			return vector, skipJSONSpace(data, i+1) == len(data)
		default:
			return nil, false
		}
	}
}

func skipJSONSpace(data []byte, i int) int {
	for i < len(data) && (data[i] == ' ' || data[i] == '\t' || data[i] == '\n' || data[i] == '\r') {
		i++
	}
	return i
}

// jsonNumberEnd returns the index after the JSON number starting at i, or -1.
func jsonNumberEnd(data []byte, i int) int {
	if i < len(data) && data[i] == '-' {
		i++
	}
	switch {
	case i < len(data) && data[i] == '0':
		i++
	case i < len(data) && data[i] >= '1' && data[i] <= '9':
		i = digitsEnd(data, i)
	default:
		return -1
	}
	if i < len(data) && data[i] == '.' {
		end := digitsEnd(data, i+1)
		if end == i+1 {
			return -1
		}
		i = end
	}
	if i < len(data) && (data[i] == 'e' || data[i] == 'E') {
		i++
		if i < len(data) && (data[i] == '+' || data[i] == '-') {
			i++
		}
		end := digitsEnd(data, i)
		if end == i {
			return -1
		}
		i = end
	}
	return i
}

func digitsEnd(data []byte, i int) int {
	for i < len(data) && data[i] >= '0' && data[i] <= '9' {
		i++
	}
	return i
}

func decodeJSON(raw json.RawMessage) ([]float32, error) {
	var elements []json.RawMessage
	if err := json.Unmarshal(raw, &elements); err != nil {
		return nil, fmt.Errorf("invalid embedding vector: %w", err)
	}
	if len(elements) == 0 {
		return nil, fmt.Errorf("embedding vector is missing, null, or empty")
	}
	vector := make([]float32, len(elements))
	for i, element := range elements {
		// Parsing the raw number rejects null, booleans, strings, and compound values.
		value, err := strconv.ParseFloat(string(element), 32)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, fmt.Errorf("embedding element %d is not a finite float32 number", i)
		}
		vector[i] = float32(value)
	}
	return vector, nil
}
