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
	"net/mail"
	"net/netip"
	"net/url"
	"reflect"
	"regexp"
	"regexp/syntax"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/wintermi/sigma/internal/redact"
)

// ValidateModelRef validates the minimum fields needed to identify a model.
func ValidateModelRef(ref ModelRef) error {
	if ref.Provider == "" {
		return &Error{Code: ErrorUnsupported, Message: "provider is required"}
	}
	if ref.ID == "" {
		return &Error{Code: ErrorUnsupported, Message: "model id is required"}
	}
	return nil
}

// ToolValidationError reports a tool-call argument or tool schema validation
// failure. Actual is a short, redacted summary safe for logs and tool-result
// retry messages.
type ToolValidationError struct {
	ToolName string
	Path     string
	Expected string
	Actual   string
	Reason   string
	Err      error

	// actual is summarized into Actual only for errors returned to callers:
	// union branches build and discard errors for whole values, and the
	// summary encodes and redacts the value.
	actual        any
	pendingActual bool
}

// ToolValidationOptions configures local tool-call validation.
type ToolValidationOptions struct {
	// CoercePrimitives converts common model-emitted primitive mismatches on the
	// decoded argument copy before strict schema validation.
	CoercePrimitives bool
}

func (e *ToolValidationError) Error() string {
	if e == nil {
		return ""
	}
	parts := []string{"tool validation failed"}
	if e.ToolName != "" {
		parts = append(parts, "tool="+e.ToolName)
	}
	if e.Path != "" {
		parts = append(parts, "path="+e.Path)
	}
	if e.Expected != "" {
		parts = append(parts, "expected="+e.Expected)
	}
	if e.Actual != "" {
		parts = append(parts, "actual="+e.Actual)
	}
	if e.Reason != "" {
		parts = append(parts, "reason="+e.Reason)
	}
	if e.Err != nil && !errors.Is(e.Err, ErrToolValidation) {
		parts = append(parts, "cause="+e.Err.Error())
	}
	return redact.String(strings.Join(parts, " "))
}

// Unwrap returns the underlying validation cause.
func (e *ToolValidationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Is supports errors.Is(err, ErrToolValidation).
func (e *ToolValidationError) Is(target error) bool {
	return target == ErrToolValidation
}

// ValidateToolCall validates a model-emitted tool call against the matching
// tool's JSON Schema-compatible InputSchema. It returns a decoded copy of the
// arguments on success and never mutates the supplied tool schema or call
// arguments.
func ValidateToolCall(tools []Tool, call ToolCall) (map[string]any, error) {
	return ValidateToolCallWithOptions(tools, call, ToolValidationOptions{})
}

// ValidateToolCallWithOptions validates a model-emitted tool call against the
// matching tool's JSON Schema-compatible InputSchema. It returns a decoded copy
// of the arguments on success and never mutates the supplied tool schema or
// call arguments.
func ValidateToolCallWithOptions(tools []Tool, call ToolCall, options ToolValidationOptions) (map[string]any, error) {
	args, err := validateToolCall(tools, call, options)
	if err != nil {
		summarizeValidationError(err)
		return nil, err
	}
	return args, nil
}

func validateToolCall(tools []Tool, call ToolCall, options ToolValidationOptions) (map[string]any, error) {
	tool, ok := findTool(tools, call.Name)
	if !ok {
		return nil, toolValidationError(call.Name, "$", "registered tool name", call.Name, "tool is not registered", nil)
	}

	schema, err := decodeSchema(tool.InputSchema)
	if err != nil {
		return nil, toolValidationError(call.Name, "$", "valid JSON Schema object", tool.InputSchema, "schema is malformed", err)
	}

	args, err := decodeToolArguments(call.Arguments)
	if err != nil {
		return nil, toolValidationError(call.Name, "$", "JSON object arguments", call.Arguments, "arguments are malformed", err)
	}
	// Models often send null for an optional property they mean to omit, so a
	// null the property schema rejects is treated as omission.
	nullContext := validationContext{root: schema, active: make(map[string]struct{})}
	if err := nullContext.normalizeOptionalNulls(args, schema, "$", call.Name); err != nil {
		return nil, err
	}

	if options.CoercePrimitives {
		context := validationContext{root: schema, active: make(map[string]struct{}), coercing: make(map[string]struct{})}
		coerced, err := context.coerceValue(schema, args, "$", call.Name, schemaPosition{location: "#"})
		if err != nil {
			return nil, err
		}
		if coercedArgs, ok := coerced.(map[string]any); ok {
			args = coercedArgs
		}
	}

	if err := validateValueWithRoot(schema, args, "$", call.Name); err != nil {
		return nil, err
	}
	return args, nil
}

// ToolErrorMessage converts a tool validation failure into text suitable for a
// ToolError result, so the model can retry with corrected arguments.
func ToolErrorMessage(call ToolCall, err error) string {
	if err == nil {
		return ""
	}
	toolName := call.Name
	if toolName == "" {
		toolName = "unknown"
	}
	return redact.String("Tool call " + toolName + " has invalid arguments: " + err.Error())
}

func findTool(tools []Tool, name string) (Tool, bool) {
	for _, tool := range tools {
		if tool.Name == name {
			return tool, true
		}
	}
	return Tool{}, false
}

func decodeSchema(input any) (map[string]any, error) {
	if input == nil {
		return map[string]any{"type": "object"}, nil
	}

	value, err := decodeJSONValue(input)
	if err != nil {
		return nil, err
	}
	schema, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("schema must be a JSON object")
	}
	return schema, nil
}

func decodeToolArguments(input any) (map[string]any, error) {
	if input == nil {
		return map[string]any{}, nil
	}

	value, err := decodeJSONValue(input)
	if err != nil {
		return nil, err
	}
	args, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("arguments must be a JSON object")
	}
	return args, nil
}

func decodeJSONValue(input any) (any, error) {
	var data []byte
	switch v := input.(type) {
	case json.RawMessage:
		data = v
	case []byte:
		data = v
	case string:
		data = []byte(v)
	default:
		var err error
		data, err = json.Marshal(v)
		if err != nil {
			return nil, err
		}
	}
	var value any
	if err := decodeUseNumber(data, &value); err != nil {
		return nil, err
	}
	return value, nil
}

type validationContext struct {
	root   map[string]any
	active map[string]struct{}
	// Branch validation during coercion must not share the coercion cycle guard.
	coercing map[string]struct{}
}

func validateValueWithRoot(schema map[string]any, value any, path string, toolName string) error {
	context := validationContext{root: schema, active: make(map[string]struct{})}
	return context.validateValue(schema, value, path, toolName)
}

func (context *validationContext) validateValue(schema map[string]any, value any, path string, toolName string) error {
	remaining, handled, err := context.validateReference(schema, value, path, toolName)
	if err != nil {
		return err
	}
	if handled {
		return nil
	}
	schema = remaining

	types, err := schemaTypes(schema)
	if err != nil {
		return toolValidationError(toolName, path, "valid schema type", schema["type"], "schema is malformed", err)
	}
	if len(types) > 0 && !valueMatchesAnyType(value, types) {
		return toolValidationError(toolName, path, strings.Join(types, " or "), value, "wrong primitive type", nil)
	}

	if err := validateEnum(schema, value, path, toolName); err != nil {
		return err
	}
	if err := validateConst(schema, value, path, toolName); err != nil {
		return err
	}

	switch typed := value.(type) {
	case map[string]any:
		if err := context.validateObject(schema, typed, path, toolName); err != nil {
			return err
		}
	case []any:
		if err := context.validateArray(schema, typed, path, toolName); err != nil {
			return err
		}
	case string:
		if err := validateString(schema, typed, path, toolName); err != nil {
			return err
		}
	default:
		if isJSONNumber(value) {
			if err := validateNumber(schema, value, path, toolName); err != nil {
				return err
			}
		}
	}

	return context.validateComposedSchemas(schema, value, path, toolName)
}

func (context *validationContext) validateReference(schema map[string]any, value any, path string, toolName string) (map[string]any, bool, error) {
	reference, ok := schema["$ref"]
	if !ok {
		return schema, false, nil
	}
	target, ref, err := context.followReference(reference, path, toolName)
	if err != nil {
		return nil, false, err
	}
	key := referenceGuardKey(ref, path)
	if _, active := context.active[key]; active {
		return nil, false, toolValidationError(toolName, path, "non-cyclic local JSON Pointer reference", ref, "schema is malformed", nil)
	}
	context.active[key] = struct{}{}
	err = context.validateValue(target, value, path, toolName)
	delete(context.active, key)
	if err != nil {
		return nil, false, err
	}
	if len(schema) == 1 {
		return nil, true, nil
	}
	return schemaWithoutReference(schema), false, nil
}

// followReference resolves the $ref value reference at path to its target
// schema. A reference that names no schema rejects the value, as any failed
// subschema does; a reference that cannot be followed at all is a malformed
// schema.
func (context *validationContext) followReference(reference any, path string, toolName string) (map[string]any, string, error) {
	ref, ok := reference.(string)
	if !ok {
		return nil, "", toolValidationError(toolName, path, "local JSON Pointer reference", reference, "schema is malformed", nil)
	}
	target, err := context.resolveReference(ref)
	if errors.Is(err, errReferenceNotFound) {
		return nil, "", toolValidationError(toolName, path, "local JSON Pointer reference naming a schema", ref, "reference names no schema", err)
	}
	if err != nil {
		return nil, "", toolValidationError(toolName, path, "resolvable local JSON Pointer reference", ref, "schema is malformed", err)
	}
	return target, ref, nil
}

// referenceGuardKey identifies following ref at path, so a walk can stop a
// cycle of references that consumes none of the value.
func referenceGuardKey(ref string, path string) string {
	return ref + "\x00" + path
}

func (context *validationContext) validateComposedSchemas(schema map[string]any, value any, path string, toolName string) error {
	if err := context.validateAllOf(schema, value, path, toolName); err != nil {
		return err
	}
	if err := context.validateAnyOf(schema, value, path, toolName); err != nil {
		return err
	}
	if err := context.validateOneOf(schema, value, path, toolName); err != nil {
		return err
	}
	if err := context.validateNot(schema, value, path, toolName); err != nil {
		return err
	}
	return context.validateConditional(schema, value, path, toolName)
}

func (context *validationContext) validateAllOf(schema map[string]any, value any, path string, toolName string) error {
	branches, ok, err := schemaBranches(schema, "allOf")
	if err != nil {
		return toolValidationError(toolName, path, "allOf schema array", schema["allOf"], "schema is malformed", err)
	}
	if !ok {
		return nil
	}
	for _, branch := range branches {
		if err := context.validateValue(branch, value, path, toolName); err != nil {
			return err
		}
	}
	return nil
}

func (context *validationContext) validateAnyOf(schema map[string]any, value any, path string, toolName string) error {
	branches, ok, err := schemaBranches(schema, "anyOf")
	if err != nil {
		return toolValidationError(toolName, path, "anyOf schema array", schema["anyOf"], "schema is malformed", err)
	}
	if !ok {
		return nil
	}
	matches := 0
	for _, branch := range branches {
		err := context.validateValue(branch, value, path, toolName)
		if err == nil {
			matches++
			continue
		}
		if isMalformedSchemaError(err) {
			return err
		}
	}
	if matches > 0 {
		return nil
	}
	return toolValidationError(toolName, path, "at least one matching schema", value, "anyOf violation", nil)
}

func (context *validationContext) validateOneOf(schema map[string]any, value any, path string, toolName string) error {
	branches, ok, err := schemaBranches(schema, "oneOf")
	if err != nil {
		return toolValidationError(toolName, path, "oneOf schema array", schema["oneOf"], "schema is malformed", err)
	}
	if !ok {
		return nil
	}
	matches := 0
	for _, branch := range branches {
		err := context.validateValue(branch, value, path, toolName)
		if err == nil {
			matches++
			continue
		}
		if isMalformedSchemaError(err) {
			return err
		}
	}
	if matches != 1 {
		return toolValidationError(toolName, path, "exactly one matching schema", value, "oneOf violation", nil)
	}
	return nil
}

func schemaBranches(schema map[string]any, keyword string) ([]map[string]any, bool, error) {
	raw, ok := schema[keyword]
	if !ok {
		return nil, false, nil
	}
	values, ok := raw.([]any)
	if !ok {
		return nil, true, fmt.Errorf("%s must be an array", keyword)
	}
	if len(values) == 0 {
		return nil, true, fmt.Errorf("%s must contain at least one schema", keyword)
	}
	branches := make([]map[string]any, 0, len(values))
	for index, value := range values {
		branch, ok := subschemaObject(value)
		if !ok {
			return nil, true, fmt.Errorf("%s[%d] must be a schema object", keyword, index)
		}
		branches = append(branches, branch)
	}
	return branches, true, nil
}

// subschemaObject returns a subschema as a schema object. JSON Schema also
// allows the boolean schemas true, which every value matches, and false, which
// no value matches; they become {} and {"not": {}}.
func subschemaObject(value any) (map[string]any, bool) {
	switch typed := value.(type) {
	case map[string]any:
		return typed, true
	case bool:
		if typed {
			return map[string]any{}, true
		}
		return map[string]any{"not": map[string]any{}}, true
	default:
		return nil, false
	}
}

func (context *validationContext) validateNot(schema map[string]any, value any, path string, toolName string) error {
	raw, ok := schema["not"]
	if !ok {
		return nil
	}
	branch, ok := subschemaObject(raw)
	if !ok {
		return toolValidationError(toolName, path, "not schema object", raw, "schema is malformed", nil)
	}
	err := context.validateValue(branch, value, path, toolName)
	if err == nil {
		return toolValidationError(toolName, path, "value not matching schema", value, "not violation", nil)
	}
	if isMalformedSchemaError(err) {
		return err
	}
	return nil
}

func (context *validationContext) validateConditional(schema map[string]any, value any, path string, toolName string) error {
	rawIf, ok := schema["if"]
	if !ok {
		return nil
	}
	ifSchema, ok := subschemaObject(rawIf)
	if !ok {
		return toolValidationError(toolName, path, "if schema object", rawIf, "schema is malformed", nil)
	}

	branch := "else"
	if err := context.validateValue(ifSchema, value, path, toolName); err == nil {
		branch = "then"
	} else if isMalformedSchemaError(err) {
		return err
	}
	rawSelected, ok := schema[branch]
	if !ok {
		return nil
	}
	selected, ok := subschemaObject(rawSelected)
	if !ok {
		return toolValidationError(toolName, path, branch+" schema object", rawSelected, "schema is malformed", nil)
	}
	return context.validateValue(selected, value, path, toolName)
}

func (context *validationContext) resolveReference(ref string) (map[string]any, error) {
	if ref == "#" {
		return context.root, nil
	}
	if !strings.HasPrefix(ref, "#/") {
		return nil, fmt.Errorf("only local JSON Pointer references are supported")
	}
	// A $ref is a URI fragment, so its JSON Pointer is percent-decoded first.
	// A pointer that does not decode, or whose decoded form names nothing, is
	// resolved as written, as keys with a literal % were before decoding.
	pointer := strings.TrimPrefix(ref, "#/")
	if decoded, err := url.PathUnescape(pointer); err == nil && decoded != pointer {
		if target, err := context.resolvePointer(decoded); err == nil {
			return target, nil
		}
	}
	return context.resolvePointer(pointer)
}

// resolvePointer resolves a JSON Pointer, without its leading "#/", against
// the root schema.
func (context *validationContext) resolvePointer(pointer string) (map[string]any, error) {
	var current any = context.root
	for _, token := range strings.Split(pointer, "/") {
		decoded, err := unescapeJSONPointerToken(token)
		if err != nil {
			return nil, err
		}
		switch value := current.(type) {
		case map[string]any:
			var ok bool
			current, ok = value[decoded]
			if !ok {
				return nil, errReferenceNotFound
			}
		case []any:
			index, err := jsonPointerIndex(decoded, len(value))
			if err != nil {
				return nil, err
			}
			current = value[index]
		default:
			return nil, errReferenceNotFound
		}
	}

	target, ok := subschemaObject(current)
	if !ok {
		return nil, fmt.Errorf("reference target must be a schema object: %w", errReferenceNotFound)
	}
	return target, nil
}

func unescapeJSONPointerToken(token string) (string, error) {
	var builder strings.Builder
	for index := 0; index < len(token); index++ {
		if token[index] != '~' {
			builder.WriteByte(token[index])
			continue
		}
		if index+1 >= len(token) {
			return "", fmt.Errorf("invalid JSON Pointer escape")
		}
		index++
		switch token[index] {
		case '0':
			builder.WriteByte('~')
		case '1':
			builder.WriteByte('/')
		default:
			return "", fmt.Errorf("invalid JSON Pointer escape")
		}
	}
	return builder.String(), nil
}

func jsonPointerIndex(token string, length int) (int, error) {
	if token == "" || (len(token) > 1 && token[0] == '0') {
		return 0, fmt.Errorf("invalid JSON Pointer array index")
	}
	index, err := strconv.Atoi(token)
	if err != nil || index < 0 || index >= length {
		return 0, errReferenceNotFound
	}
	return index, nil
}

func schemaWithoutReference(schema map[string]any) map[string]any {
	copy := make(map[string]any, len(schema)-1)
	for key, value := range schema {
		if key != "$ref" {
			copy[key] = value
		}
	}
	return copy
}

func isMalformedSchemaError(err error) bool {
	var validationErr *ToolValidationError
	return errors.As(err, &validationErr) && validationErr.Reason == "schema is malformed"
}

// errReferenceNotFound reports a local $ref whose pointer names no schema: a
// missing key, an array element that is not there, or a value that is not a
// schema. A malformed pointer is a schema fault instead.
var errReferenceNotFound = errors.New("reference does not resolve")

func schemaTypes(schema map[string]any) ([]string, error) {
	raw, ok := schema["type"]
	if !ok {
		return nil, nil
	}
	switch v := raw.(type) {
	case string:
		if !supportedType(v) {
			return nil, fmt.Errorf("unsupported type %q", v)
		}
		return []string{v}, nil
	case []any:
		types := make([]string, 0, len(v))
		for _, item := range v {
			typ, ok := item.(string)
			if !ok || !supportedType(typ) {
				return nil, fmt.Errorf("type array must contain supported strings")
			}
			types = append(types, typ)
		}
		return types, nil
	default:
		return nil, fmt.Errorf("type must be a string or string array")
	}
}

func supportedType(typ string) bool {
	switch typ {
	case "object", "array", "string", "number", "integer", "boolean", "null":
		return true
	default:
		return false
	}
}

func valueMatchesAnyType(value any, types []string) bool {
	for _, typ := range types {
		if valueMatchesType(value, typ) {
			return true
		}
	}
	return false
}

func valueMatchesType(value any, typ string) bool {
	switch typ {
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "number":
		return isJSONNumber(value)
	case "integer":
		return isJSONInteger(value)
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "null":
		return value == nil
	default:
		return false
	}
}

func validateEnum(schema map[string]any, value any, path string, toolName string) error {
	raw, ok := schema["enum"]
	if !ok {
		return nil
	}
	values, ok := raw.([]any)
	if !ok {
		return toolValidationError(toolName, path, "enum array", raw, "schema is malformed", nil)
	}
	for _, allowed := range values {
		if jsonEqual(allowed, value) {
			return nil
		}
	}
	return toolValidationError(toolName, path, "one of "+summaryList(values), value, "enum violation", nil)
}

func validateConst(schema map[string]any, value any, path string, toolName string) error {
	constant, ok := schema["const"]
	if !ok || jsonEqual(constant, value) {
		return nil
	}
	return toolValidationError(toolName, path, "constant "+summarizeValue(constant), value, "const violation", nil)
}

func (context *validationContext) validateObject(schema map[string]any, object map[string]any, path string, toolName string) error {
	if err := validateCountBound(schema, "minProperties", len(object), object, path, toolName); err != nil {
		return err
	}
	if err := validateCountBound(schema, "maxProperties", len(object), object, path, toolName); err != nil {
		return err
	}
	properties, err := schemaProperties(schema)
	if err != nil {
		return toolValidationError(toolName, path, "properties object", schema["properties"], "schema is malformed", err)
	}

	required, err := schemaRequired(schema)
	if err != nil {
		return toolValidationError(toolName, path, "required string array", schema["required"], "schema is malformed", err)
	}
	for _, name := range required {
		if _, ok := object[name]; !ok {
			return toolValidationError(toolName, joinPath(path, name), "required property", "missing", "missing required field", nil)
		}
	}

	names := slices.Sorted(maps.Keys(properties))
	// Check every property's own type, enum, and const before descending into
	// any of them, so a union branch with the wrong discriminator fails without
	// validating its nested values. Recursive unions otherwise cost 2^depth.
	for _, name := range names {
		value, ok := object[name]
		if !ok {
			continue
		}
		if err := validateShallow(properties[name], value, joinPath(path, name), toolName); err != nil {
			return err
		}
	}
	for _, name := range names {
		value, ok := object[name]
		if !ok {
			continue
		}
		if err := context.validateValue(properties[name], value, joinPath(path, name), toolName); err != nil {
			return err
		}
	}

	patterns, err := schemaPatternProperties(schema)
	if err != nil {
		return toolValidationError(toolName, path, "patternProperties object", schema["patternProperties"], "schema is malformed", err)
	}
	for _, name := range sortedKeys(object) {
		for _, pattern := range patterns {
			if !pattern.re.MatchString(name) {
				continue
			}
			if err := context.validateValue(pattern.schema, object[name], joinPath(path, name), toolName); err != nil {
				return err
			}
		}
	}

	return context.validateAdditionalProperties(schema, properties, patterns, object, path, toolName)
}

// validateShallow applies the non-recursive checks validateValue starts with.
// Referenced and malformed schemas are left to the full validation pass.
func validateShallow(schema map[string]any, value any, path string, toolName string) error {
	if _, ok := schema["$ref"]; ok {
		return nil
	}
	if types, err := schemaTypes(schema); err == nil && len(types) > 0 && !valueMatchesAnyType(value, types) {
		return toolValidationError(toolName, path, strings.Join(types, " or "), value, "wrong primitive type", nil)
	}
	if err := validateEnum(schema, value, path, toolName); err != nil {
		return err
	}
	return validateConst(schema, value, path, toolName)
}

type schemaPatternProperty struct {
	re     *regexp.Regexp
	schema map[string]any
}

// schemaPatternProperties returns the patternProperties sigma can evaluate.
// Patterns using constructs RE2 lacks are skipped like unsupported keywords.
func schemaPatternProperties(schema map[string]any) ([]schemaPatternProperty, error) {
	raw, ok := schema["patternProperties"]
	if !ok {
		return nil, nil
	}
	rawPatterns, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("patternProperties must be an object")
	}
	patterns := make([]schemaPatternProperty, 0, len(rawPatterns))
	for _, pattern := range sortedKeys(rawPatterns) {
		patternSchema, ok := subschemaObject(rawPatterns[pattern])
		if !ok {
			return nil, fmt.Errorf("patternProperties %q schema must be an object", pattern)
		}
		re, err := compileSchemaPattern(pattern)
		if err != nil {
			return nil, fmt.Errorf("patternProperties %q: %w", pattern, err)
		}
		if re != nil {
			patterns = append(patterns, schemaPatternProperty{re: re, schema: patternSchema})
		}
	}
	return patterns, nil
}

func schemaProperties(schema map[string]any) (map[string]map[string]any, error) {
	raw, ok := schema["properties"]
	if !ok {
		return nil, nil
	}
	rawProperties, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("properties must be an object")
	}
	properties := make(map[string]map[string]any, len(rawProperties))
	for _, name := range sortedKeys(rawProperties) {
		propertySchema, ok := subschemaObject(rawProperties[name])
		if !ok {
			return nil, fmt.Errorf("property %q schema must be an object", name)
		}
		properties[name] = propertySchema
	}
	return properties, nil
}

func schemaRequired(schema map[string]any) ([]string, error) {
	raw, ok := schema["required"]
	if !ok {
		return nil, nil
	}
	values, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("required must be an array")
	}
	required := make([]string, 0, len(values))
	for _, value := range values {
		name, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("required entries must be strings")
		}
		required = append(required, name)
	}
	return required, nil
}

func (context *validationContext) validateAdditionalProperties(schema map[string]any, properties map[string]map[string]any, patterns []schemaPatternProperty, object map[string]any, path string, toolName string) error {
	raw, declared := schema["additionalProperties"]
	if !declared {
		return nil
	}
	declaredProperty := func(name string) bool {
		if _, ok := properties[name]; ok {
			return true
		}
		for _, pattern := range patterns {
			if pattern.re.MatchString(name) {
				return true
			}
		}
		return false
	}

	switch v := raw.(type) {
	case bool:
		if v {
			return nil
		}
		for _, name := range sortedKeys(object) {
			if !declaredProperty(name) {
				return toolValidationError(toolName, joinPath(path, name), "declared property", object[name], "additional property is not allowed", nil)
			}
		}
		return nil
	case map[string]any:
		for _, name := range sortedKeys(object) {
			if declaredProperty(name) {
				continue
			}
			if err := context.validateValue(v, object[name], joinPath(path, name), toolName); err != nil {
				return err
			}
		}
		return nil
	default:
		return toolValidationError(toolName, path, "boolean or schema object", raw, "schema is malformed", nil)
	}
}

func (context *validationContext) validateArray(schema map[string]any, array []any, path string, toolName string) error {
	if err := validateCountBound(schema, "minItems", len(array), array, path, toolName); err != nil {
		return err
	}
	if err := validateCountBound(schema, "maxItems", len(array), array, path, toolName); err != nil {
		return err
	}
	if err := validateUniqueItems(schema, array, path, toolName); err != nil {
		return err
	}
	rules, err := arrayItemSchemas(schema, path, toolName)
	if err != nil {
		return err
	}
	for i, item := range array {
		itemSchema, _, mode := rules.item(i)
		if mode == arrayItemAllowRest {
			break
		}
		itemPath := fmt.Sprintf("%s[%d]", path, i)
		if mode == arrayItemRejectRest {
			return toolValidationError(toolName, itemPath, fmt.Sprintf("at most %d items", len(rules.prefix)), item, "additional item is not allowed", nil)
		}
		if err := context.validateValue(itemSchema, item, itemPath, toolName); err != nil {
			return err
		}
	}
	return nil
}

type arrayItemMode uint8

const (
	arrayItemAllowRest arrayItemMode = iota
	arrayItemRejectRest
	arrayItemApply
)

type arraySchemas struct {
	prefix             []map[string]any
	prefixKey, tailKey string
	tail               map[string]any
	tailMode           arrayItemMode
}

// arrayItemSchemas resolves both tuple dialects before any element is
// normalized, coerced or validated. A missing tail permits arbitrary items.
func arrayItemSchemas(schema map[string]any, path, toolName string) (arraySchemas, error) {
	rules := arraySchemas{tailKey: "items"}
	var prefix []any
	if raw, exists := schema["prefixItems"]; exists {
		var ok bool
		prefix, ok = raw.([]any)
		if !ok {
			return arraySchemas{}, toolValidationError(toolName, path, "prefixItems schema array", raw, "schema is malformed", nil)
		}
		rules.prefixKey = "prefixItems"
	}
	if tuple, ok := schema["items"].([]any); ok && len(tuple) > 0 {
		rules.tailKey = "additionalItems"
		if rules.prefixKey == "" {
			prefix, rules.prefixKey = tuple, "items"
		} else {
			// Mixed drafts use prefixItems for positions. Only tolerate a
			// redundant items array when its entries are schema values.
			for _, raw := range tuple {
				if _, ok := subschemaObject(raw); !ok {
					return arraySchemas{}, toolValidationError(toolName, path, "items schema object", raw, "schema is malformed", nil)
				}
			}
		}
	}
	rules.prefix = make([]map[string]any, len(prefix))
	for i, raw := range prefix {
		item, ok := subschemaObject(raw)
		if !ok {
			return arraySchemas{}, toolValidationError(toolName, path, rules.prefixKey+" schema object", raw, "schema is malformed", nil)
		}
		rules.prefix[i] = item
	}
	raw, exists := schema[rules.tailKey]
	switch {
	case !exists || raw == true:
		rules.tailMode = arrayItemAllowRest
	case rules.prefixKey != "" && raw == false:
		rules.tailMode = arrayItemRejectRest
	default:
		item, ok := subschemaObject(raw)
		if !ok {
			return arraySchemas{}, toolValidationError(toolName, path, rules.tailKey+" schema object", raw, "schema is malformed", nil)
		}
		rules.tail = item
		rules.tailMode = arrayItemApply
	}
	return rules, nil
}

// item returns the schema and relative JSON Pointer to apply, or a decision
// for all remaining items.
func (rules arraySchemas) item(index int) (map[string]any, string, arrayItemMode) {
	if index < len(rules.prefix) {
		return rules.prefix[index], "/" + rules.prefixKey + "/" + strconv.Itoa(index), arrayItemApply
	}
	return rules.tail, "/" + rules.tailKey, rules.tailMode
}

func validateString(schema map[string]any, text string, path string, toolName string) error {
	if err := validateStringBound(schema, "minLength", text, path, toolName); err != nil {
		return err
	}
	if err := validateStringBound(schema, "maxLength", text, path, toolName); err != nil {
		return err
	}
	if err := validateStringPattern(schema, text, path, toolName); err != nil {
		return err
	}
	return validateStringFormat(schema, text, path, toolName)
}

func validateStringFormat(schema map[string]any, text string, path string, toolName string) error {
	raw, ok := schema["format"]
	if !ok {
		return nil
	}
	format, ok := raw.(string)
	if !ok {
		return toolValidationError(toolName, path, "format string", raw, "schema is malformed", nil)
	}
	if format == "" {
		return nil
	}
	if err := validateFormat(format, text); err != nil {
		return toolValidationError(toolName, path, "valid "+format, text, "format violation", nil)
	}
	return nil
}

func validateFormat(format string, text string) error {
	switch format {
	case "date":
		_, err := time.Parse("2006-01-02", text)
		return formatParseError("date", err)
	case "time":
		_, err := time.Parse("15:04:05Z07:00", text)
		return formatParseError("time", err)
	case "date-time":
		_, err := time.Parse(time.RFC3339, text)
		return formatParseError("date-time", err)
	case "email":
		address, err := mail.ParseAddress(text)
		if err != nil || address.Address != text {
			return fmt.Errorf("invalid email")
		}
		return nil
	case "uri":
		parsed, err := url.ParseRequestURI(text)
		if err != nil || parsed.Scheme == "" {
			return fmt.Errorf("invalid URI")
		}
		return nil
	case "uuid":
		if !uuidPattern.MatchString(text) {
			return fmt.Errorf("invalid UUID")
		}
		return nil
	case "hostname":
		if !validHostname(text) {
			return fmt.Errorf("invalid hostname")
		}
		return nil
	case "ipv4", "ipv6":
		address, err := netip.ParseAddr(text)
		if err != nil || (format == "ipv4" && !address.Is4()) || (format == "ipv6" && !address.Is6()) {
			return fmt.Errorf("invalid IP address")
		}
		return nil
	default:
		return nil
	}
}

func formatParseError(format string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("parse %s: %w", format, err)
}

var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func validHostname(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	host = strings.TrimSuffix(host, ".")
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, character := range label {
			if (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') && (character < '0' || character > '9') && character != '-' {
				return false
			}
		}
	}
	return true
}

func validateStringBound(schema map[string]any, keyword string, text string, path string, toolName string) error {
	raw, ok := schema[keyword]
	if !ok {
		return nil
	}
	limit, err := nonNegativeInt(raw)
	if err != nil {
		return toolValidationError(toolName, path, keyword+" integer", raw, "schema is malformed", err)
	}
	length := utf8.RuneCountInString(text)
	if keyword == "minLength" && length < limit {
		return toolValidationError(toolName, path, "length >= "+strconv.Itoa(limit), text, "string is too short", nil)
	}
	if keyword == "maxLength" && length > limit {
		return toolValidationError(toolName, path, "length <= "+strconv.Itoa(limit), text, "string is too long", nil)
	}
	return nil
}

// validateCountBound checks minItems, maxItems, minProperties, or
// maxProperties against count.
func validateCountBound(schema map[string]any, keyword string, count int, value any, path string, toolName string) error {
	raw, ok := schema[keyword]
	if !ok {
		return nil
	}
	limit, err := nonNegativeInt(raw)
	if err != nil {
		return toolValidationError(toolName, path, keyword+" integer", raw, "schema is malformed", err)
	}
	noun := "items"
	if strings.HasSuffix(keyword, "Properties") {
		noun = "properties"
	}
	if strings.HasPrefix(keyword, "min") && count < limit {
		return toolValidationError(toolName, path, fmt.Sprintf("at least %d %s", limit, noun), value, "too few "+noun, nil)
	}
	if strings.HasPrefix(keyword, "max") && count > limit {
		return toolValidationError(toolName, path, fmt.Sprintf("at most %d %s", limit, noun), value, "too many "+noun, nil)
	}
	return nil
}

func validateUniqueItems(schema map[string]any, array []any, path string, toolName string) error {
	raw, ok := schema["uniqueItems"]
	if !ok {
		return nil
	}
	unique, ok := raw.(bool)
	if !ok {
		return toolValidationError(toolName, path, "uniqueItems boolean", raw, "schema is malformed", nil)
	}
	if !unique {
		return nil
	}
	// Items are grouped by a canonical key, confirmed with jsonEqual, rather
	// than compared pairwise. As the pairwise check did, the error names the
	// first duplicate of the earliest item that has one.
	groups := make(map[string][][]int)
	for index, item := range array {
		key := uniqueItemKey(item)
		matched := false
		for g, group := range groups[key] {
			if jsonEqual(array[group[0]], item) {
				groups[key][g] = append(group, index)
				matched = true
				break
			}
		}
		if !matched {
			groups[key] = append(groups[key], []int{index})
		}
	}
	first, duplicate := len(array), -1
	for _, keyed := range groups {
		for _, group := range keyed {
			if len(group) > 1 && group[0] < first {
				first, duplicate = group[0], group[1]
			}
		}
	}
	if duplicate >= 0 {
		return toolValidationError(toolName, fmt.Sprintf("%s[%d]", path, duplicate), "unique items", array[duplicate], "duplicate array item", nil)
	}
	return nil
}

// uniqueItemKey returns a key that is equal for any two values jsonEqual
// treats as equal: numbers by their normalized decimal value, and objects by
// their sorted keys. Values of other Go types share a coarse key by type.
func uniqueItemKey(value any) string {
	var key strings.Builder
	writeUniqueItemKey(&key, value)
	return key.String()
}

func writeUniqueItemKey(key *strings.Builder, value any) {
	if number, ok := exactNumber(value); ok {
		fmt.Fprintf(key, "n%d:%s:%s;", number.sign, number.digits, number.exponent.String())
		return
	}
	switch value := value.(type) {
	case nil:
		key.WriteString("z;")
	case bool:
		fmt.Fprintf(key, "b%t;", value)
	case string:
		key.WriteString("s")
		key.WriteString(strconv.Quote(value))
		key.WriteString(";")
	case map[string]any:
		key.WriteString("{")
		for _, name := range sortedKeys(value) {
			key.WriteString(strconv.Quote(name))
			key.WriteString(":")
			writeUniqueItemKey(key, value[name])
		}
		key.WriteString("}")
	case []any:
		key.WriteString("[")
		for _, item := range value {
			writeUniqueItemKey(key, item)
		}
		key.WriteString("]")
	default:
		fmt.Fprintf(key, "?%T;", value)
	}
}

func validateStringPattern(schema map[string]any, text string, path string, toolName string) error {
	raw, ok := schema["pattern"]
	if !ok {
		return nil
	}
	pattern, ok := raw.(string)
	if !ok {
		return toolValidationError(toolName, path, "pattern string", raw, "schema is malformed", nil)
	}
	re, err := compileSchemaPattern(pattern)
	if err != nil {
		return toolValidationError(toolName, path, "valid regex pattern", raw, "schema is malformed", err)
	}
	if re == nil {
		return nil
	}
	if !re.MatchString(text) {
		return toolValidationError(toolName, path, "match pattern "+pattern, text, "pattern violation", nil)
	}
	return nil
}

// maxCachedSchemaPatterns bounds schemaPatternCache in case tool schemas are
// generated; patterns beyond it are compiled on each use.
const maxCachedSchemaPatterns = 1024

type compiledSchemaPattern struct {
	re  *regexp.Regexp
	err error
}

// schemaPatternCache holds compiled schema patterns by source. Validation
// checks a pattern once per string value on every pass, so without it an
// array of strings compiled the same pattern once per item.
var schemaPatternCache = struct {
	sync.RWMutex
	patterns map[string]compiledSchemaPattern
}{patterns: make(map[string]compiledSchemaPattern)}

// compileSchemaPattern compiles an ECMAScript schema pattern with Go's RE2
// engine, translating \uXXXX escapes. Constructs RE2 cannot express, such as
// lookaround or backreferences, return a nil regexp so callers treat the
// pattern as an annotation; other compile errors mean the pattern is malformed.
func compileSchemaPattern(pattern string) (*regexp.Regexp, error) {
	schemaPatternCache.RLock()
	cached, ok := schemaPatternCache.patterns[pattern]
	schemaPatternCache.RUnlock()
	if ok {
		return cached.re, cached.err
	}
	re, err := compileSchemaPatternSource(pattern)
	schemaPatternCache.Lock()
	if len(schemaPatternCache.patterns) < maxCachedSchemaPatterns {
		schemaPatternCache.patterns[pattern] = compiledSchemaPattern{re: re, err: err}
	}
	schemaPatternCache.Unlock()
	return re, err
}

func compileSchemaPatternSource(pattern string) (*regexp.Regexp, error) {
	var translated strings.Builder
	for i := 0; i < len(pattern); i++ {
		if pattern[i] != '\\' || i+1 >= len(pattern) {
			translated.WriteByte(pattern[i])
			continue
		}
		if pattern[i+1] == 'u' && i+6 <= len(pattern) && isHexDigits(pattern[i+2:i+6]) {
			translated.WriteString(`\x{` + pattern[i+2:i+6] + `}`)
			i += 5
			continue
		}
		translated.WriteString(pattern[i : i+2])
		i++
	}
	re, err := regexp.Compile(translated.String())
	var syntaxErr *syntax.Error
	if errors.As(err, &syntaxErr) && (syntaxErr.Code == syntax.ErrInvalidPerlOp || syntaxErr.Code == syntax.ErrInvalidEscape) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("compile pattern: %w", err)
	}
	return re, nil
}

func isHexDigits(text string) bool {
	for _, r := range text {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}

func validateNumber(schema map[string]any, value any, path string, toolName string) error {
	number, ok := exactNumber(value)
	if !ok {
		return nil
	}
	for _, bound := range []struct {
		key, op, message string
		direction        int
	}{
		{"minimum", ">= ", "number is below minimum", -1},
		{"maximum", "<= ", "number is above maximum", 1},
	} {
		raw, exists := schema[bound.key]
		if !exists {
			continue
		}
		limit, ok := exactNumber(raw)
		if !ok {
			return toolValidationError(toolName, path, "numeric "+bound.key, raw, "schema is malformed", fmt.Errorf("value must be numeric"))
		}
		if number.compare(limit) == bound.direction {
			return toolValidationError(toolName, path, bound.op+limit.String(), value, bound.message, nil)
		}
		// Draft-04 spells an exclusive bound as a boolean beside it.
		if exclusive, _ := schema["exclusive"+strings.ToUpper(bound.key[:1])+bound.key[1:]].(bool); exclusive && number.compare(limit) == 0 {
			return toolValidationError(toolName, path, strings.Trim(bound.op, "= ")+" "+limit.String(), value, bound.message, nil)
		}
	}
	for _, bound := range []struct {
		key, op, message string
		direction        int
	}{
		{"exclusiveMinimum", "> ", "number is not above exclusive minimum", -1},
		{"exclusiveMaximum", "< ", "number is not below exclusive maximum", 1},
	} {
		raw, exists := schema[bound.key]
		if !exists {
			continue
		}
		if _, draft4 := raw.(bool); draft4 {
			continue
		}
		limit, ok := exactNumber(raw)
		if !ok {
			return toolValidationError(toolName, path, "numeric "+bound.key, raw, "schema is malformed", fmt.Errorf("value must be numeric"))
		}
		if order := number.compare(limit); order == bound.direction || order == 0 {
			return toolValidationError(toolName, path, bound.op+limit.String(), value, bound.message, nil)
		}
	}
	return validateMultipleOf(schema, number, value, path, toolName)
}

// validateMultipleOf checks multipleOf exactly in decimal. Numbers whose
// exponents are too large to expand safely are not checked.
func validateMultipleOf(schema map[string]any, number decimalNumber, value any, path string, toolName string) error {
	raw, exists := schema["multipleOf"]
	if !exists {
		return nil
	}
	divisor, ok := exactNumber(raw)
	if !ok || divisor.sign <= 0 {
		return toolValidationError(toolName, path, "positive numeric multipleOf", raw, "schema is malformed", nil)
	}
	quotient, ok := number.rat()
	if !ok {
		return nil
	}
	denominator, ok := divisor.rat()
	if !ok {
		return nil
	}
	quotient.Quo(quotient, denominator)
	if !quotient.IsInt() {
		return toolValidationError(toolName, path, "multiple of "+divisor.String(), value, "number is not a multiple", nil)
	}
	return nil
}

func isJSONNumber(value any) bool {
	_, ok := exactNumber(value)
	return ok
}

func isJSONInteger(value any) bool {
	number, ok := exactNumber(value)
	return ok && number.integer()
}

func numberFloat(value any) (float64, bool) {
	switch v := value.(type) {
	case json.Number:
		number, err := v.Float64()
		return number, err == nil
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int8:
		return float64(v), true
	case int16:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint:
		return float64(v), true
	case uint8:
		return float64(v), true
	case uint16:
		return float64(v), true
	case uint32:
		return float64(v), true
	case uint64:
		return float64(v), true
	default:
		return 0, false
	}
}

func nonNegativeInt(value any) (int, error) {
	number, ok := numberFloat(value)
	if !ok || math.Trunc(number) != number || number < 0 {
		return 0, fmt.Errorf("value must be a non-negative integer")
	}
	return int(number), nil
}

func jsonEqual(left any, right any) bool {
	leftNumber, leftIsNumber := exactNumber(left)
	rightNumber, rightIsNumber := exactNumber(right)
	if leftIsNumber || rightIsNumber {
		return leftIsNumber && rightIsNumber && leftNumber.compare(rightNumber) == 0
	}
	switch left := left.(type) {
	case map[string]any:
		right, ok := right.(map[string]any)
		if !ok || len(left) != len(right) {
			return false
		}
		for key, value := range left {
			other, exists := right[key]
			if !exists || !jsonEqual(value, other) {
				return false
			}
		}
		return true
	case []any:
		right, ok := right.([]any)
		if !ok || len(left) != len(right) {
			return false
		}
		for i, value := range left {
			if !jsonEqual(value, right[i]) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(left, right)
}

func sortedKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func joinPath(base string, field string) string {
	if base == "" || base == "$" {
		return "$." + field
	}
	return base + "." + field
}

func toolValidationError(toolName string, path string, expected string, actual any, reason string, err error) *ToolValidationError {
	if err == nil {
		err = ErrToolValidation
	}
	return &ToolValidationError{
		ToolName: toolName,
		Path:     path,
		Expected: expected,
		Reason:   reason,
		Err:      err,

		actual:        actual,
		pendingActual: true,
	}
}

// summarizeValidationError fills Actual on the validation errors in err's
// chain and drops the values they hold.
func summarizeValidationError(err error) {
	for ; err != nil; err = errors.Unwrap(err) {
		if validationErr, ok := err.(*ToolValidationError); ok && validationErr.pendingActual {
			validationErr.Actual = summarizeValue(validationErr.actual)
			validationErr.actual, validationErr.pendingActual = nil, false
		}
	}
}

func summarizeValue(value any) string {
	if text, ok := value.(string); ok && text == "missing" {
		return "missing"
	}
	data, err := json.Marshal(value)
	if err != nil {
		return redact.String(fmt.Sprintf("%T", value))
	}
	return redact.Preview(string(data), 160)
}

func summaryList(values []any) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, summarizeValue(value))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func formatNumber(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}
