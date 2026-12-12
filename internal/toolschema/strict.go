// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

// Package toolschema provides provider-facing JSON Schema transformations for
// model tools.
package toolschema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"reflect"
	"sort"
	"strconv"
)

var unsupportedStrictSchemaKeys = [...]string{
	"$ref",
	"$defs",
	"definitions",
	"allOf",
	"oneOf",
	"patternProperties",
	"dependentSchemas",
	"dependencies",
	"unevaluatedProperties",
	"propertyNames",
	"contains",
	"prefixItems",
	"not",
	"if",
	"then",
	"else",
}

var unsupportedStrictSchemaKeyIndex = func() map[string]int {
	index := make(map[string]int, len(unsupportedStrictSchemaKeys))
	for i, key := range unsupportedStrictSchemaKeys {
		index[key] = i
	}
	return index
}()

// Enabled reports whether provider metadata explicitly enables strict tools.
func Enabled(metadata map[string]any) bool {
	strict, _ := metadata["strict"].(bool)
	return strict
}

// UnsupportedKeyword reports whether a provider's strict mode rejects a schema
// keyword with the given value.
type UnsupportedKeyword func(key string, value any) bool

// MakeStrict returns a provider-compatible strict copy of a tool schema.
func MakeStrict(input any) (map[string]any, error) {
	return MakeStrictWith(input, nil)
}

// MakeStrictWith is MakeStrict with extra keywords rejected by unsupported,
// checked on every schema node.
func MakeStrictWith(input any, unsupported UnsupportedKeyword) (map[string]any, error) {
	var root map[string]any
	if input == nil {
		root = map[string]any{"type": "object"}
	} else {
		decoded, err := decode(input)
		if err != nil {
			return nil, err
		}
		var ok bool
		root, ok = decoded.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("root schema must be an object")
		}
	}
	if err := makeNodeStrict(root, unsupported); err != nil {
		return nil, err
	}
	if root["type"] != "object" {
		return nil, fmt.Errorf("root schema must have type object")
	}
	return root, nil
}

func decode(input any) (any, error) {
	var data []byte
	switch value := input.(type) {
	case json.RawMessage:
		data = value
	case []byte:
		data = value
	default:
		if cloned, ok := normalizeStrictValue(value, 0); ok {
			return cloned, nil
		}
		var err error
		data, err = json.Marshal(value)
		if err != nil {
			return nil, err
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return nil, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("multiple JSON values")
		}
		return nil, err
	}
	return decoded, nil
}

const maxNormalizeDepth = 1000

func normalizeStrictValue(value any, depth int) (any, bool) {
	if depth > maxNormalizeDepth {
		return nil, false
	}
	switch v := value.(type) {
	case nil, bool, string:
		return v, true
	case json.Number:
		if isValidJSONNumber(string(v)) {
			return v, true
		}
		return nil, false
	case int:
		return json.Number(strconv.FormatInt(int64(v), 10)), true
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
		return normalizeStrictFloat(v)
	case map[string]any:
		if v == nil {
			return nil, true
		}
		out := make(map[string]any, len(v))
		for key, item := range v {
			normalized, ok := normalizeStrictValue(item, depth+1)
			if !ok {
				return nil, false
			}
			out[key] = normalized
		}
		return out, true
	case []any:
		if v == nil {
			return nil, true
		}
		out := make([]any, len(v))
		for i, item := range v {
			normalized, ok := normalizeStrictValue(item, depth+1)
			if !ok {
				return nil, false
			}
			out[i] = normalized
		}
		return out, true
	case []string:
		if v == nil {
			return nil, true
		}
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = item
		}
		return out, true
	}
	return normalizeStrictReflected(value, depth)
}

func normalizeStrictFloat(v float64) (any, bool) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil, false
	}
	abs := math.Abs(v)
	if abs == 0 || (abs >= 1e-6 && abs < 1e21) {
		return json.Number(strconv.FormatFloat(v, 'f', -1, 64)), true
	}
	return nil, false
}

func normalizeStrictReflected(value any, depth int) (any, bool) {
	if _, marshaler := value.(json.Marshaler); marshaler {
		return nil, false
	}
	rv := reflect.ValueOf(value)
	if rv.Kind() != reflect.Map || rv.Type().Key().Kind() != reflect.String || rv.Type().Elem().Kind() != reflect.Interface {
		return nil, false
	}
	if rv.IsNil() {
		return nil, true
	}
	out := make(map[string]any, rv.Len())
	iter := rv.MapRange()
	for iter.Next() {
		normalized, ok := normalizeStrictValue(iter.Value().Interface(), depth+1)
		if !ok {
			return nil, false
		}
		out[iter.Key().String()] = normalized
	}
	return out, true
}

func isValidJSONNumber(text string) bool {
	n := len(text)
	if n == 0 {
		return false
	}
	i := 0
	if text[i] == '-' {
		i++
		if i >= n {
			return false
		}
	}
	if text[i] == '0' {
		i++
	} else if text[i] >= '1' && text[i] <= '9' {
		for i < n && text[i] >= '0' && text[i] <= '9' {
			i++
		}
	} else {
		return false
	}
	if i < n && text[i] == '.' {
		i++
		start := i
		for i < n && text[i] >= '0' && text[i] <= '9' {
			i++
		}
		if i == start {
			return false
		}
	}
	if i < n && (text[i] == 'e' || text[i] == 'E') {
		i++
		if i < n && (text[i] == '+' || text[i] == '-') {
			i++
		}
		start := i
		for i < n && text[i] >= '0' && text[i] <= '9' {
			i++
		}
		if i == start {
			return false
		}
	}
	return i == n
}

func makeNodeStrict(schema map[string]any, unsupported UnsupportedKeyword) error {
	bestUnsupportedIdx := len(unsupportedStrictSchemaKeys)
	var badExtraKey string
	var badExtraVal any
	hasBadExtra := false

	for key, val := range schema {
		if idx, ok := unsupportedStrictSchemaKeyIndex[key]; ok && idx < bestUnsupportedIdx {
			bestUnsupportedIdx = idx
		}
		if unsupported != nil && (!hasBadExtra || key < badExtraKey) && unsupported(key, val) {
			badExtraKey = key
			badExtraVal = val
			hasBadExtra = true
		}
	}
	if bestUnsupportedIdx < len(unsupportedStrictSchemaKeys) {
		return fmt.Errorf("%s schemas are unsupported", unsupportedStrictSchemaKeys[bestUnsupportedIdx])
	}
	if hasBadExtra {
		return fmt.Errorf("%s keyword with value %v is unsupported", badExtraKey, badExtraVal)
	}
	// Strict modes reject nodes without a type; an enum counts as typed, a
	// bare const does not.
	_, hasType := schema["type"]
	_, hasAnyOf := schema["anyOf"]
	_, hasEnum := schema["enum"]
	if !hasType && !hasAnyOf && !hasEnum {
		return fmt.Errorf("schemas without a type are unsupported")
	}
	if err := makeAnyOfStrict(schema, unsupported); err != nil {
		return err
	}
	if err := makeItemsStrict(schema, unsupported); err != nil {
		return err
	}

	typeName, _ := schema["type"].(string)
	if hasStructuredTypeUnion(schema["type"]) {
		return fmt.Errorf("object and array type unions are unsupported")
	}
	if _, exists := schema["properties"]; exists && typeName != "object" {
		return fmt.Errorf("properties require type object")
	}
	if typeName != "object" {
		return nil
	}
	return makeObjectStrict(schema, unsupported)
}

func makeAnyOfStrict(schema map[string]any, unsupported UnsupportedKeyword) error {
	raw, exists := schema["anyOf"]
	if !exists {
		return nil
	}
	variants, ok := raw.([]any)
	if !ok || len(variants) == 0 {
		return fmt.Errorf("anyOf must contain at least one schema")
	}
	for _, rawVariant := range variants {
		variant, ok := rawVariant.(map[string]any)
		if !ok {
			return fmt.Errorf("boolean schemas are unsupported")
		}
		if isStructured(variant) {
			return fmt.Errorf("object and array unions are unsupported")
		}
		if err := makeNodeStrict(variant, unsupported); err != nil {
			return err
		}
	}
	return nil
}

func makeItemsStrict(schema map[string]any, unsupported UnsupportedKeyword) error {
	raw, exists := schema["items"]
	if !exists {
		return nil
	}
	if _, tuple := raw.([]any); tuple {
		return fmt.Errorf("tuple schemas are unsupported")
	}
	items, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("boolean schemas are unsupported")
	}
	return makeNodeStrict(items, unsupported)
}

func makeObjectStrict(schema map[string]any, unsupported UnsupportedKeyword) error {
	if additional, exists := schema["additionalProperties"]; exists && additional != false {
		return fmt.Errorf("schema-valued or true additionalProperties is unsupported")
	}
	properties := map[string]any{}
	if raw, exists := schema["properties"]; exists {
		var ok bool
		properties, ok = raw.(map[string]any)
		if !ok {
			return fmt.Errorf("object properties must be a schema map")
		}
	}
	rawRequired, hasRequired := schema["required"]
	required, err := requiredSet(rawRequired, hasRequired)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(properties))
	for name := range properties {
		names = append(names, name)
	}
	sort.Strings(names)
	for name := range required {
		if _, exists := properties[name]; !exists {
			return fmt.Errorf("required contains unknown property %q", name)
		}
	}
	for _, name := range names {
		property, ok := properties[name].(map[string]any)
		if !ok {
			return fmt.Errorf("property %q must be a schema object", name)
		}
		if err := makeNodeStrict(property, unsupported); err != nil {
			return fmt.Errorf("property %q: %w", name, err)
		}
		if !required[name] && !allowsNull(property) {
			properties[name] = map[string]any{
				"anyOf": []any{property, map[string]any{"type": "null"}},
			}
		}
	}
	schema["properties"] = properties
	schema["required"] = names
	schema["additionalProperties"] = false
	return nil
}

func requiredSet(raw any, exists bool) (map[string]bool, error) {
	if !exists {
		return nil, nil
	}
	values, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("object required must be a string array")
	}
	result := make(map[string]bool, len(values))
	for _, value := range values {
		name, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("object required must be a string array")
		}
		result[name] = true
	}
	return result, nil
}

func allowsNull(schema map[string]any) bool {
	if raw, exists := schema["type"]; exists {
		accepts := raw == "null"
		if types, ok := raw.([]any); ok {
			for _, value := range types {
				if value == "null" {
					accepts = true
					break
				}
			}
		}
		if !accepts {
			return false
		}
	}
	if value, exists := schema["const"]; exists && value != nil {
		return false
	}
	if raw, exists := schema["enum"]; exists {
		accepts := false
		if values, ok := raw.([]any); ok {
			for _, value := range values {
				if value == nil {
					accepts = true
					break
				}
			}
		}
		if !accepts {
			return false
		}
	}
	if raw, exists := schema["anyOf"]; exists {
		accepts := false
		if variants, ok := raw.([]any); ok {
			for _, raw := range variants {
				if variant, ok := raw.(map[string]any); ok && allowsNull(variant) {
					accepts = true
					break
				}
			}
		}
		if !accepts {
			return false
		}
	}
	return true
}

func isStructured(schema map[string]any) bool {
	if _, exists := schema["properties"]; exists {
		return true
	}
	if _, exists := schema["items"]; exists {
		return true
	}
	if value, ok := schema["type"].(string); ok {
		return value == "object" || value == "array"
	}
	return hasStructuredTypeUnion(schema["type"])
}

func hasStructuredTypeUnion(raw any) bool {
	values, ok := raw.([]any)
	if !ok {
		return false
	}
	for _, value := range values {
		if value == "object" || value == "array" {
			return true
		}
	}
	return false
}
