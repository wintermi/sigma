// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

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
			itemSchema, mode := rules.itemSchema(i)
			if mode != arrayItemApply {
				break
			}
			if !needsOptionalNullNormalization(item, itemSchema) {
				continue
			}
			if err := context.normalizeOptionalNulls(item, itemSchema, joinIndex(path, i), toolName); err != nil {
				return err
			}
		}
		return nil
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	rawProperties, err := validateRawProperties(schema)
	if err != nil {
		return toolValidationError(toolName, path, "properties object", schema["properties"], "schema is malformed", err)
	}
	rawRequired, err := validateRawRequired(schema)
	if err != nil {
		return toolValidationError(toolName, path, "required string array", schema["required"], "schema is malformed", err)
	}
	if len(rawProperties) == 0 || len(object) == 0 {
		return nil
	}

	var required map[string]struct{}
	for name, rawProp := range rawProperties {
		propertyValue, exists := object[name]
		if !exists {
			continue
		}
		property, _ := subschemaObject(rawProp)
		if propertyValue == nil {
			required = ensureRequiredSet(required, rawRequired)
			omitted, err := context.maybeOmitOptionalNull(object, name, property, required, path, toolName)
			if err != nil {
				return err
			}
			if omitted {
				continue
			}
		}
		if !needsOptionalNullNormalization(propertyValue, property) {
			continue
		}
		if err := context.normalizeOptionalNulls(propertyValue, property, joinPath(path, name), toolName); err != nil {
			return err
		}
	}
	return nil
}

func ensureRequiredSet(required map[string]struct{}, rawRequired []any) map[string]struct{} {
	if required != nil || len(rawRequired) == 0 {
		return required
	}
	required = make(map[string]struct{}, len(rawRequired))
	for _, reqName := range rawRequired {
		if s, ok := reqName.(string); ok {
			required[s] = struct{}{}
		}
	}
	return required
}

func (context *validationContext) maybeOmitOptionalNull(object map[string]any, name string, property map[string]any, required map[string]struct{}, path string, toolName string) (bool, error) {
	if _, isReq := required[name]; isReq {
		return false, nil
	}
	err := context.validateValue(property, nil, joinPath(path, name), toolName)
	if err == nil {
		return false, nil
	}
	if isMalformedSchemaError(err) {
		return false, err
	}
	delete(object, name)
	return true, nil
}

func needsOptionalNullNormalization(value any, schema map[string]any) bool {
	if schema == nil {
		return false
	}
	if _, hasRef := schema["$ref"]; hasRef {
		return true
	}
	switch value.(type) {
	case map[string]any, []any:
		return true
	default:
		return false
	}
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
	context.markActive(key)
	err = context.normalizeOptionalNulls(value, target, path, toolName)
	delete(context.active, key)
	if err != nil || len(schema) == 1 {
		return nil, true, err
	}
	return schemaWithoutReference(schema), false, nil
}
