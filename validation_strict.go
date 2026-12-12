// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import "fmt"

// normalizeOptionalNulls operates only on decoded copies owned by validation.
func (context *validationContext) normalizeOptionalNulls(value any, schema map[string]any, path string, toolName string) error {
	if schema == nil {
		return nil
	}
	schema, done, err := context.normalizeOptionalNullsThroughReference(value, schema, path, toolName)
	if done || err != nil {
		return err
	}
	if array, ok := value.([]any); ok {
		rules, err := arrayItemSchemas(schema, path, toolName)
		if err != nil {
			return err
		}
		for i, item := range array {
			itemSchema, _, mode := rules.item(i)
			if mode != arrayItemApply {
				break
			}
			if err := context.normalizeOptionalNulls(item, itemSchema, fmt.Sprintf("%s[%d]", path, i), toolName); err != nil {
				return err
			}
		}
		return nil
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	properties, err := schemaProperties(schema)
	if err != nil {
		return toolValidationError(toolName, path, "properties object", schema["properties"], "schema is malformed", err)
	}
	requiredNames, err := schemaRequired(schema)
	if err != nil {
		return toolValidationError(toolName, path, "required string array", schema["required"], "schema is malformed", err)
	}
	required := make(map[string]bool, len(requiredNames))
	for _, name := range requiredNames {
		required[name] = true
	}
	for name, property := range properties {
		propertyValue, exists := object[name]
		if !exists {
			continue
		}
		propertyPath := joinPath(path, name)
		if propertyValue == nil && !required[name] {
			err := context.validateValue(property, nil, propertyPath, toolName)
			if isMalformedSchemaError(err) {
				return err
			}
			if err != nil {
				delete(object, name)
				continue
			}
		}
		if err := context.normalizeOptionalNulls(propertyValue, property, propertyPath, toolName); err != nil {
			return err
		}
	}
	return nil
}

// normalizeOptionalNullsThroughReference normalizes value against the target
// of schema's $ref, if any, and returns the sibling keywords still to apply,
// or done when there are none. The arguments bound the recursion; a cycle of
// references that consumes none of them, and a reference that names no
// schema, are left for validation to reject.
func (context *validationContext) normalizeOptionalNullsThroughReference(value any, schema map[string]any, path string, toolName string) (map[string]any, bool, error) {
	reference, ok := schema["$ref"]
	if !ok {
		return schema, false, nil
	}
	target, ref, err := context.followReference(reference, path, toolName)
	if err != nil {
		if isMalformedSchemaError(err) {
			return nil, true, err
		}
		return nil, true, nil
	}
	key := referenceGuardKey(ref, path)
	if _, active := context.active[key]; active {
		return nil, true, nil
	}
	context.active[key] = struct{}{}
	err = context.normalizeOptionalNulls(value, target, path, toolName)
	delete(context.active, key)
	if err != nil || len(schema) == 1 {
		return nil, true, err
	}
	return schemaWithoutReference(schema), false, nil
}
