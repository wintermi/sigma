// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package embeddingwire

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"strconv"
	"strings"
)

// PayloadDimensions reads dimension controls directly from an in-memory request
// payload map, avoiding re-decoding the serialized HTTP request body. When any
// node along path is a custom Go type that cannot be inspected directly, it
// returns handled=false so the caller can fall back to RequestDimensions.
func PayloadDimensions(payload map[string]any, path ...string) ([]int, bool, error) {
	var dimensions []int
	handled, err := payloadDimensionsAt(payload, path, &dimensions)
	if err != nil || !handled {
		return nil, handled, err
	}
	return dimensions, true, nil
}

func payloadDimensionsAt(value any, path []string, dst *[]int) (bool, error) {
	if len(path) == 0 {
		dim, handled, err := parsePayloadDimension(value)
		if err != nil || !handled {
			return handled, err
		}
		*dst = append(*dst, dim)
		return true, nil
	}
	if path[0] == "*" {
		switch items := value.(type) {
		case []map[string]any:
			if len(items) == 0 {
				return true, fmt.Errorf("embedding dimension controls require a nonempty request array")
			}
			for _, item := range items {
				handled, err := payloadDimensionsAt(item, path[1:], dst)
				if err != nil || !handled {
					return handled, err
				}
			}
			return true, nil
		case []any:
			if len(items) == 0 {
				return true, fmt.Errorf("embedding dimension controls require a nonempty request array")
			}
			for _, item := range items {
				handled, err := payloadDimensionsAt(item, path[1:], dst)
				if err != nil || !handled {
					return handled, err
				}
			}
			return true, nil
		case nil, bool, string, int, int64, float64, json.Number, map[string]any:
			return true, fmt.Errorf("embedding dimension controls require a nonempty request array")
		default:
			return false, nil
		}
	}
	switch object := value.(type) {
	case map[string]any:
		if object == nil {
			return true, fmt.Errorf("invalid embedding dimension container for %s", path[0])
		}
		nested, exists := object[path[0]]
		if !exists {
			*dst = append(*dst, 0)
			return true, nil
		}
		return payloadDimensionsAt(nested, path[1:], dst)
	case nil, bool, string, int, int64, float64, json.Number, []any, []map[string]any:
		return true, fmt.Errorf("invalid embedding dimension container for %s", path[0])
	default:
		return false, nil
	}
}

func parsePayloadDimension(value any) (int, bool, error) {
	switch typed := value.(type) {
	case int:
		if typed <= 0 {
			return 0, true, fmt.Errorf("embedding dimension must be a positive integer")
		}
		return typed, true, nil
	case int64:
		if typed <= 0 || typed > int64(math.MaxInt) {
			return 0, true, fmt.Errorf("embedding dimension must be a positive integer")
		}
		return int(typed), true, nil
	case int32:
		if typed <= 0 {
			return 0, true, fmt.Errorf("embedding dimension must be a positive integer")
		}
		return int(typed), true, nil
	case uint:
		if typed == 0 || typed > uint(math.MaxInt) {
			return 0, true, fmt.Errorf("embedding dimension must be a positive integer")
		}
		return int(typed), true, nil
	case uint64:
		if typed == 0 || typed > uint64(math.MaxInt) {
			return 0, true, fmt.Errorf("embedding dimension must be a positive integer")
		}
		return int(typed), true, nil
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || typed <= 0 || math.Trunc(typed) != typed || typed > float64(math.MaxInt) {
			return 0, true, fmt.Errorf("embedding dimension must be a positive integer")
		}
		dim := int(typed)
		if float64(dim) != typed {
			return 0, true, fmt.Errorf("embedding dimension must be a positive integer")
		}
		return dim, true, nil
	case json.Number:
		dim, err := parseDimensionNumber(typed)
		return dim, true, err
	case nil, bool, string, map[string]any, []any, []map[string]any:
		return 0, true, fmt.Errorf("embedding dimension must be a positive integer")
	default:
		return 0, false, nil
	}
}

// RequestDimensions reads dimension controls from the final serialized request.
// An asterisk in path selects each element of an array (batch embedding inputs).
// Zero represents an omitted dimension; explicit null and nonintegral controls fail.
func RequestDimensions(req *http.Request, path ...string) ([]int, error) {
	body, err := req.GetBody()
	if err != nil {
		return nil, fmt.Errorf("read embedding request dimensions: %w", err)
	}
	defer body.Close()
	decoder := json.NewDecoder(body)
	decoder.UseNumber()
	var dimensions []int
	if err := dimensionsIn(decoder, path, &dimensions); err != nil {
		return nil, err
	}
	return dimensions, nil
}

// skipJSONValue consumes a JSON value token-by-token without buffering the
// skipped bytes or building Go structures, while preserving json.Decoder syntax
// validation.
func skipJSONValue(decoder *json.Decoder) error {
	tok, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	if delim != '{' && delim != '[' {
		return fmt.Errorf("unexpected JSON delimiter %q", delim)
	}
	depth := 1
	for depth > 0 {
		tok, err := decoder.Token()
		if err != nil {
			return err
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
	}
	return nil
}

// dimensionsIn reads the value at path from the decoder's next value. Only
// the containers along path are walked; everything else, such as the batch's
// input text, is skipped rather than decoded, as bodies can be megabytes and
// are read again on every attempt.
func dimensionsIn(decoder *json.Decoder, path []string, dst *[]int) error {
	if len(path) == 0 {
		var value any
		if err := decoder.Decode(&value); err != nil {
			return fmt.Errorf("decode embedding request dimensions: %w", err)
		}
		dims, err := dimensionsAt(value, nil)
		if err != nil {
			return err
		}
		*dst = append(*dst, dims...)
		return nil
	}
	token, err := decoder.Token()
	if err != nil {
		return fmt.Errorf("decode embedding request dimensions: %w", err)
	}
	if path[0] == "*" {
		if token != json.Delim('[') || !decoder.More() {
			return fmt.Errorf("embedding dimension controls require a nonempty request array")
		}
		for decoder.More() {
			if err := dimensionsIn(decoder, path[1:], dst); err != nil {
				return err
			}
		}
		return closeContainer(decoder)
	}
	if token != json.Delim('{') {
		return fmt.Errorf("invalid embedding dimension container for %s", path[0])
	}
	// A missing control reads as zero. With duplicate valid keys the last
	// one counts, as it does when the object is decoded whole.
	baseLen := len(*dst)
	found := false
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return fmt.Errorf("decode embedding request dimensions: %w", err)
		}
		if key != path[0] {
			if err := skipJSONValue(decoder); err != nil {
				return fmt.Errorf("decode embedding request dimensions: %w", err)
			}
			continue
		}
		*dst = (*dst)[:baseLen]
		if err := dimensionsIn(decoder, path[1:], dst); err != nil {
			return err
		}
		found = true
	}
	if !found {
		*dst = append(*dst, 0)
	}
	return closeContainer(decoder)
}

// closeContainer consumes the closing delimiter of the current object or
// array.
func closeContainer(decoder *json.Decoder) error {
	if _, err := decoder.Token(); err != nil {
		return fmt.Errorf("decode embedding request dimensions: %w", err)
	}
	return nil
}

func parseDimensionNumber(number json.Number) (int, error) {
	raw := string(number)
	if !strings.ContainsAny(raw, ".eE") {
		value, err := strconv.Atoi(raw)
		if err == nil && value > 0 {
			return value, nil
		}
		return 0, fmt.Errorf("embedding dimension must be a positive integer")
	}
	dimension, ok := new(big.Rat).SetString(raw)
	if !ok || !dimension.IsInt() || !dimension.Num().IsInt64() || dimension.Sign() <= 0 || dimension.Num().Int64() > int64(math.MaxInt) {
		return 0, fmt.Errorf("embedding dimension must be a positive integer")
	}
	return int(dimension.Num().Int64()), nil
}

func dimensionsAt(value any, path []string) ([]int, error) {
	if len(path) == 0 {
		number, ok := value.(json.Number)
		if !ok {
			return nil, fmt.Errorf("embedding dimension must be a positive integer")
		}
		dim, err := parseDimensionNumber(number)
		if err != nil {
			return nil, err
		}
		return []int{dim}, nil
	}
	if path[0] == "*" {
		items, ok := value.([]any)
		if !ok || len(items) == 0 {
			return nil, fmt.Errorf("embedding dimension controls require a nonempty request array")
		}
		var dimensions []int
		for _, item := range items {
			dimension, err := dimensionsAt(item, path[1:])
			if err != nil {
				return nil, err
			}
			dimensions = append(dimensions, dimension...)
		}
		return dimensions, nil
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("invalid embedding dimension container for %s", path[0])
	}
	nested, exists := object[path[0]]
	if !exists {
		return []int{0}, nil
	}
	return dimensionsAt(nested, path[1:])
}

// ValidateDimensions requires nonempty, consistently sized vectors and honors
// dimensions sent on the request. A single expectation applies to every vector.
func ValidateDimensions(lengths, expected []int) error {
	if len(expected) > 1 && len(expected) != len(lengths) {
		return fmt.Errorf("embedding dimension expectation count does not match response")
	}
	for i, length := range lengths {
		if length == 0 {
			return fmt.Errorf("embedding vector %d is empty", i)
		}
		if length != lengths[0] {
			return fmt.Errorf("embedding vector %d has dimension %d, want %d", i, length, lengths[0])
		}
		want := 0
		if len(expected) == 1 {
			want = expected[0]
		} else if len(expected) > 1 {
			want = expected[i]
		}
		if want > 0 && length != want {
			return fmt.Errorf("embedding vector %d has dimension %d, requested %d", i, length, want)
		}
	}
	return nil
}
