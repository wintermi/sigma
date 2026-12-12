// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// A sibling schema can wrap an array element before a recursive reference
// visits it. Each visit then has a new path, so the path guard alone cannot
// bound the stack. Count only references active on the current coercion path.
const maxCoercionReferences = 256

var errCoercionDepth = fmt.Errorf("%w: coercion reference depth limit", ErrToolValidation)

// Retrying sibling branches after reaching the depth limit can make the
// search exponential. Only ordinary branch mismatches allow another attempt.
func isTerminalCoercionError(err error) bool {
	return errors.Is(err, errCoercionDepth) || isMalformedSchemaError(err)
}

// schemaPosition is where coercion stands in the schema: location is the JSON
// Pointer of the schema being applied, and wraps lists the locations of the
// items schemas the current value has been wrapped against on its way there.
type schemaPosition struct {
	location   string
	wraps      []string
	fromSingle bool // The value was not an array before applying references and branches.
}

// child is the position of a subschema applied to a child value, which has
// not been wrapped.
func (at schemaPosition) child(tokens ...string) schemaPosition {
	location := at.location
	for _, token := range tokens {
		location += "/" + jsonPointerTokenEscaper.Replace(token)
	}
	return schemaPosition{location: location}
}

// branch is the position of a subschema applied to the same value, which
// keeps the wraps made on its way.
func (at schemaPosition) branch(keyword string, index int) schemaPosition {
	at.location += "/" + keyword + "/" + strconv.Itoa(index)
	return at
}

// canWrap reports whether a single value may become a one-item array of the
// array schema at this position. A value already wrapped against the same
// items schema would be wrapped forever, as with a recursive array schema.
func (at schemaPosition) canWrap(schema map[string]any) bool {
	rules, err := arrayItemSchemas(schema, "", "")
	if err != nil {
		return true
	} // Leave malformed schemas to the full walk.
	_, pointer, mode := rules.item(0)
	return mode != arrayItemApply || !slices.Contains(at.wraps, at.location+pointer)
}

var jsonPointerTokenEscaper = strings.NewReplacer("~", "~0", "/", "~1")

// coerceValue coerces value against the schema at position at.
func (context *validationContext) coerceValue(schema map[string]any, value any, path string, toolName string, at schemaPosition) (any, error) {
	if _, array := value.([]any); !array {
		at.fromSingle = true
	}
	if reference, exists := schema["$ref"]; exists {
		target, ref, err := context.followReference(reference, path, toolName)
		if err != nil {
			return nil, err
		}
		key := referenceGuardKey(ref, path)
		if _, active := context.coercing[key]; active {
			return nil, toolValidationError(toolName, path, "non-cyclic local JSON Pointer reference", ref, "schema is malformed", nil)
		}
		if len(context.coercing) >= maxCoercionReferences {
			return nil, toolValidationError(toolName, path, "bounded reference nesting", ref, "coercion exceeded the reference depth limit", errCoercionDepth)
		}
		context.coercing[key] = struct{}{}
		targetPosition := at
		targetPosition.location = ref
		value, err = context.coerceValue(target, value, path, toolName, targetPosition)
		delete(context.coercing, key)
		if err != nil {
			return nil, err
		}
		schema = schemaWithoutReference(schema)
	}
	if coerced, changed, err := context.coerceAllOf(schema, value, path, toolName, at); err != nil {
		return nil, err
	} else if changed {
		value = coerced
	}
	if coerced, changed, err := context.coerceAnyOf(schema, value, path, toolName, at); err != nil {
		return nil, err
	} else if changed {
		value = coerced
	}
	if coerced, changed, err := context.coerceOneOf(schema, value, path, toolName, at); err != nil {
		return nil, err
	} else if changed {
		value = coerced
	}

	types, err := schemaTypes(schema)
	if err != nil {
		return nil, toolValidationError(toolName, path, "valid schema type", schema["type"], "schema is malformed", err)
	}
	if len(types) > 1 && valueMatchesAnyType(value, types) {
		return context.coerceNestedValue(schema, value, path, toolName, at)
	}
	if len(types) > 0 && !valueMatchesAnyType(value, types) {
		changed := false
		for _, typ := range types {
			var coerced any
			coerced, changed = coercePrimitiveByType(value, typ)
			if changed {
				value = coerced
				break
			}
		}
		// A single value sent for an array becomes a one-item array.
		if !changed && value != nil && slices.Contains(types, "array") {
			return context.coerceWrappedValue(schema, value, path, toolName, at)
		}
	}
	return context.coerceNestedValue(schema, value, path, toolName, at)
}

// coerceWrappedValue wraps value into a one-item array and coerces it, the
// array's element, against the items schema, unless at says the wrap would
// repeat; the value is then left for validation to reject.
func (context *validationContext) coerceWrappedValue(schema map[string]any, value any, path string, toolName string, at schemaPosition) (any, error) {
	rules, err := arrayItemSchemas(schema, path, toolName)
	if err != nil {
		return nil, err
	}
	items, pointer, mode := rules.item(0)
	if mode != arrayItemApply {
		return []any{value}, nil
	}
	key := at.location + pointer
	if slices.Contains(at.wraps, key) {
		if at.fromSingle {
			return []any{value}, nil
		}
		return value, nil
	}
	element, err := context.coerceValue(items, value, path+"[0]", toolName, schemaPosition{location: key, wraps: append(slices.Clip(at.wraps), key)})
	if err != nil {
		return nil, err
	}
	return []any{element}, nil
}

func (context *validationContext) coerceAllOf(schema map[string]any, value any, path string, toolName string, at schemaPosition) (any, bool, error) {
	branches, ok, err := schemaBranches(schema, "allOf")
	if err != nil {
		return nil, false, toolValidationError(toolName, path, "allOf schema array", schema["allOf"], "schema is malformed", err)
	}
	if !ok {
		return value, false, nil
	}
	coerced := value
	changed := false
	for index, branch := range branches {
		next, err := context.coerceValue(branch, coerced, path, toolName, at.branch("allOf", index))
		if err != nil {
			return nil, false, err
		}
		if !reflect.DeepEqual(next, coerced) {
			changed = true
		}
		coerced = next
	}
	return coerced, changed, nil
}

func (context *validationContext) coerceAnyOf(schema map[string]any, value any, path string, toolName string, at schemaPosition) (any, bool, error) {
	branches, ok, err := schemaBranches(schema, "anyOf")
	if err != nil {
		return nil, false, toolValidationError(toolName, path, "anyOf schema array", schema["anyOf"], "schema is malformed", err)
	}
	if !ok {
		return value, false, nil
	}
	if err := context.validateAnyOf(schema, value, path, toolName); err == nil {
		return value, false, nil
	} else if isMalformedSchemaError(err) {
		return nil, false, err
	}
	for index, branch := range branches {
		if !coercedShallowMayMatch(branch, value, at.branch("anyOf", index)) {
			continue
		}
		candidate := cloneJSONValue(value, cloneContent)
		coerced, err := context.coerceValue(branch, candidate, path, toolName, at.branch("anyOf", index))
		if err != nil {
			if isTerminalCoercionError(err) {
				return nil, false, err
			}
			continue
		}
		if err := context.validateValue(branch, coerced, path, toolName); err == nil {
			return coerced, !reflect.DeepEqual(coerced, value), nil
		} else if isMalformedSchemaError(err) {
			return nil, false, err
		}
	}
	return value, false, nil
}

func (context *validationContext) coerceOneOf(schema map[string]any, value any, path string, toolName string, at schemaPosition) (any, bool, error) {
	branches, ok, err := schemaBranches(schema, "oneOf")
	if err != nil {
		return nil, false, toolValidationError(toolName, path, "oneOf schema array", schema["oneOf"], "schema is malformed", err)
	}
	if !ok {
		return value, false, nil
	}
	if err := context.validateOneOf(schema, value, path, toolName); err == nil {
		return value, false, nil
	} else if isMalformedSchemaError(err) {
		return nil, false, err
	}
	for index, branch := range branches {
		if !coercedShallowMayMatch(branch, value, at.branch("oneOf", index)) {
			continue
		}
		candidate := cloneJSONValue(value, cloneContent)
		coerced, err := context.coerceValue(branch, candidate, path, toolName, at.branch("oneOf", index))
		if err != nil {
			if isTerminalCoercionError(err) {
				return nil, false, err
			}
			continue
		}
		if err := context.validateValue(branch, coerced, path, toolName); err == nil {
			return coerced, !reflect.DeepEqual(coerced, value), nil
		} else if isMalformedSchemaError(err) {
			return nil, false, err
		}
	}
	return value, false, nil
}

func (context *validationContext) coerceNestedValue(schema map[string]any, value any, path string, toolName string, at schemaPosition) (any, error) {
	switch container := value.(type) {
	case map[string]any:
		if err := context.coerceObject(schema, container, path, toolName, at); err != nil {
			return nil, err
		}
	case []any:
		// A reference or branch may have wrapped the same value already.
		// Apply sibling item rules with its wrap history, as for a direct wrap.
		if at.fromSingle && len(container) == 1 {
			return context.coerceWrappedValue(schema, container[0], path, toolName, at)
		}
		if err := context.coerceArray(schema, container, path, toolName, at); err != nil {
			return nil, err
		}
	}
	return value, nil
}

func (context *validationContext) coerceObject(schema map[string]any, object map[string]any, path string, toolName string, at schemaPosition) error {
	properties, err := schemaProperties(schema)
	if err != nil {
		return toolValidationError(toolName, path, "properties object", schema["properties"], "schema is malformed", err)
	}
	for _, name := range slices.Sorted(maps.Keys(properties)) {
		value, ok := object[name]
		if !ok {
			continue
		}
		coerced, err := context.coerceValue(properties[name], value, joinPath(path, name), toolName, at.child("properties", name))
		if err != nil {
			return err
		}
		object[name] = coerced
	}

	raw, declared := schema["additionalProperties"]
	if !declared {
		return nil
	}
	additionalSchema, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	for _, name := range sortedKeys(object) {
		if _, ok := properties[name]; ok {
			continue
		}
		coerced, err := context.coerceValue(additionalSchema, object[name], joinPath(path, name), toolName, at.child("additionalProperties"))
		if err != nil {
			return err
		}
		object[name] = coerced
	}
	return nil
}

func (context *validationContext) coerceArray(schema map[string]any, array []any, path string, toolName string, at schemaPosition) error {
	rules, err := arrayItemSchemas(schema, path, toolName)
	if err != nil {
		return err
	}
	for i, item := range array {
		itemSchema, pointer, mode := rules.item(i)
		if mode != arrayItemApply {
			break
		}
		coerced, err := context.coerceValue(itemSchema, item, fmt.Sprintf("%s[%d]", path, i), toolName, schemaPosition{location: at.location + pointer})
		if err != nil {
			return err
		}
		array[i] = coerced
	}
	return nil
}

func coercePrimitiveByType(value any, typ string) (any, bool) {
	// null is never coerced into another type; enforcing this here covers
	// every current and future primitive coercer.
	if value == nil {
		return value, false
	}
	switch typ {
	case "number":
		return coerceNumber(value, false)
	case "integer":
		return coerceNumber(value, true)
	case "boolean":
		return coerceBoolean(value)
	case "string":
		return coerceString(value)
	case "null":
		return coerceNull(value)
	default:
		return value, false
	}
}

func coerceNumber(value any, integer bool) (any, bool) {
	switch v := value.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return value, false
		}
		if number, ok := parseDecimal(trimmed, true); ok {
			if integer && !number.integer() {
				return value, false
			}
			return json.Number(number.String()), true
		}
		number, err := strconv.ParseFloat(trimmed, 64)
		if err != nil || math.IsInf(number, 0) || math.IsNaN(number) {
			return value, false
		}
		if integer && math.Trunc(number) != number {
			return value, false
		}
		return json.Number(formatNumber(number)), true
	case bool:
		if v {
			return json.Number("1"), true
		}
		return json.Number("0"), true
	default:
		return value, false
	}
}

func coerceBoolean(value any) (any, bool) {
	switch v := value.(type) {
	case string:
		switch v {
		case "true":
			return true, true
		case "false":
			return false, true
		default:
			return value, false
		}
	default:
		number, ok := numberFloat(value)
		if !ok {
			return value, false
		}
		switch number {
		case 1:
			return true, true
		case 0:
			return false, true
		default:
			return value, false
		}
	}
}

func coerceString(value any) (any, bool) {
	switch v := value.(type) {
	case string:
		return value, false
	case bool:
		if v {
			return "true", true
		}
		return "false", true
	case json.Number:
		if number, ok := exactNumber(v); ok {
			return number.String(), true
		}
		return value, false
	default:
		if number, ok := numberFloat(value); ok {
			return formatNumber(number), true
		}
		return value, false
	}
}

func coerceNull(value any) (any, bool) {
	switch v := value.(type) {
	case string:
		if v == "" {
			return nil, true
		}
	case bool:
		if !v {
			return nil, true
		}
	default:
		if number, ok := numberFloat(value); ok && number == 0 {
			return nil, true
		}
	}
	return value, false
}

// coercedShallowMayMatch reports whether coercion could make value pass the
// type, enum, and const of schema and of its properties. Union coercion skips
// branches that fail it, such as one with the wrong discriminator, before
// coercing their nested values; recursive unions otherwise cost 2^depth.
// Schemas it cannot judge cheaply are assumed to match.
func coercedShallowMayMatch(schema map[string]any, value any, at schemaPosition) bool {
	if !coercedPrimitiveMayMatch(schema, value, at) {
		return false
	}
	object, ok := value.(map[string]any)
	if !ok {
		return true
	}
	properties, err := schemaProperties(schema)
	if err != nil {
		return true
	}
	for name, property := range properties {
		if propertyValue, ok := object[name]; ok && !coercedPrimitiveMayMatch(property, propertyValue, at.child("properties", name)) {
			return false
		}
	}
	return true
}

func coercedPrimitiveMayMatch(schema map[string]any, value any, at schemaPosition) bool {
	for _, keyword := range []string{"$ref", "allOf", "anyOf", "oneOf"} {
		if _, ok := schema[keyword]; ok {
			return true
		}
	}
	types, err := schemaTypes(schema)
	if err != nil {
		return true
	}
	if len(types) > 0 && !valueMatchesAnyType(value, types) {
		coerced := false
		for _, typ := range types {
			if next, changed := coercePrimitiveByType(value, typ); changed {
				value, coerced = next, true
				break
			}
		}
		// coerceValue wraps a single value sent for an array, by the same rule.
		if !coerced && value != nil && slices.Contains(types, "array") && at.canWrap(schema) {
			value, coerced = []any{value}, true
		}
		if !coerced {
			return false
		}
	}
	for _, err := range []error{validateEnum(schema, value, "", ""), validateConst(schema, value, "", "")} {
		if err != nil && !isMalformedSchemaError(err) {
			return false
		}
	}
	return true
}
