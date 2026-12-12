// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/wintermi/sigma/internal/providertext"
)

const (
	// ErrorInvalidRequest indicates a persisted request cannot be replayed safely.
	ErrorInvalidRequest ErrorCode = "invalid-request"
)

// MarshalRequest serializes req as the public Request JSON shape.
func MarshalRequest(req Request) ([]byte, error) {
	if err := ValidateRequest(req); err != nil {
		return nil, err
	}
	// Byte schemas are raw JSON. Marshal them without base64 encoding or
	// changing the caller's tool definitions.
	cloned := false
	for i, tool := range req.Tools {
		if schema, ok := tool.InputSchema.([]byte); ok {
			if !cloned {
				req.Tools = slices.Clone(req.Tools)
				cloned = true
			}
			req.Tools[i].InputSchema = json.RawMessage(schema)
		}
	}
	return json.Marshal(req)
}

// UnmarshalRequest decodes Request JSON and validates it for replay.
//
// Unknown struct fields are rejected. ProviderMetadata, ToolArguments, and tool
// schemas remain open JSON maps because providers may need opaque continuation
// data that sigma does not interpret.
func UnmarshalRequest(data []byte) (Request, error) {
	var req Request
	if err := decodeStrictUseNumber(data, &req); err != nil {
		return Request{}, invalidRequestError("decode request: %v", err)
	}
	if err := ValidateRequest(req); err != nil {
		return Request{}, err
	}
	return req, nil
}

// ValidateRequest checks that req is structurally safe to persist and replay.
func ValidateRequest(req Request) error {
	// Raw schemas must survive decoding as objects. A JSON null would become
	// an omitted schema, and a quoted object would be decoded a second time.
	for i, tool := range req.Tools {
		switch tool.InputSchema.(type) {
		case []byte, json.RawMessage, *json.RawMessage:
			if _, err := decodeSchema(tool.InputSchema); err != nil {
				return invalidRequestError("tool %d input schema: %v", i, err)
			}
		}
	}
	toolCalls := make(map[string]string)
	for messageIndex, message := range req.Messages {
		if err := validateMessage(message, messageIndex, toolCalls); err != nil {
			return err
		}
	}
	return nil
}

func validateMessage(message Message, index int, toolCalls map[string]string) error {
	switch message.Role {
	case RoleUser, RoleDeveloper, RoleAssistant, RoleTool:
	default:
		if message.Role == "" {
			return invalidRequestError("message %d: role is required", index)
		}
		return invalidRequestError("message %d: unsupported role %q", index, message.Role)
	}

	if message.Role != RoleTool && (message.ToolCallID != "" || message.ToolName != "" || len(message.AddedToolNames) > 0 || message.IsError) {
		return invalidRequestError("message %d: tool result fields require role %q", index, RoleTool)
	}
	if message.Role != RoleAssistant && (message.Provider != "" || message.API != "" || message.Model != "" || message.StopReason != "" || message.ProviderThinkingLevel != "") {
		return invalidRequestError("message %d: assistant metadata requires role %q", index, RoleAssistant)
	}
	if message.Role != RoleAssistant && message.Role != RoleTool && message.Usage != nil {
		return invalidRequestError("message %d: usage requires role %q or %q", index, RoleAssistant, RoleTool)
	}
	if message.Role == RoleAssistant {
		if err := validateAssistantMetadata(message, index); err != nil {
			return err
		}
	}
	if message.Role == RoleTool {
		if message.ToolCallID == "" {
			return invalidRequestError("message %d: tool result is missing tool call id", index)
		}
		if _, ok := toolCalls[message.ToolCallID]; !ok {
			return invalidRequestError("message %d: tool result %q has no preceding assistant tool call", index, message.ToolCallID)
		}
	}

	hasToolCall := false
	// IDs must be unique within one assistant turn. A later turn may reuse an
	// earlier ID, as some providers do; its results then match the newer call.
	turnCalls := make(map[string]struct{})
	for contentIndex, block := range message.Content {
		if err := validateContentBlock(message, block, index, contentIndex); err != nil {
			return err
		}
		if block.Type != ContentBlockToolCall {
			continue
		}
		hasToolCall = true
		if _, exists := turnCalls[block.ToolCallID]; exists {
			return invalidRequestError("message %d content %d: duplicate tool call id %q", index, contentIndex, block.ToolCallID)
		}
		turnCalls[block.ToolCallID] = struct{}{}
		toolCalls[block.ToolCallID] = block.ToolName
	}
	if message.Role == RoleAssistant && message.StopReason == StopReasonToolCalls && !hasToolCall {
		return invalidRequestError("message %d: stop reason %q requires a tool call", index, StopReasonToolCalls)
	}
	return nil
}

func validateAssistantMetadata(message Message, index int) error {
	if (message.API != "" || message.Model != "") && message.Provider == "" {
		return invalidRequestError("message %d: assistant api or model metadata requires provider metadata", index)
	}
	switch message.StopReason {
	case "", StopReasonEndTurn, StopReasonMaxTokens, StopReasonStopSequence, StopReasonToolCalls, StopReasonContentFilter, StopReasonError, StopReasonUnknown, StopReasonAborted:
		return nil
	default:
		return invalidRequestError("message %d: unsupported assistant stop reason %q", index, message.StopReason)
	}
}

func validateContentBlock(message Message, block ContentBlock, messageIndex int, contentIndex int) error {
	role := message.Role
	if !roleAllowsContentBlock(role, block.Type) {
		if block.Type == "" {
			return invalidRequestError("message %d content %d: content block type is required", messageIndex, contentIndex)
		}
		return invalidRequestError("message %d content %d: role %q cannot contain %q blocks", messageIndex, contentIndex, role, block.Type)
	}
	switch block.Type {
	case ContentBlockText:
		// A tool that succeeded with no output is answered with empty text,
		// as ToolResult builds it.
		if block.Text == "" && role != RoleTool && !hasAssistantReplayData(message, block) {
			return invalidRequestError("message %d content %d: text block is empty", messageIndex, contentIndex)
		}
	case ContentBlockThinking:
		if block.ThinkingText == "" && !hasAssistantReplayData(message, block) {
			return invalidRequestError("message %d content %d: thinking block has no thinking text or signature", messageIndex, contentIndex)
		}
	case ContentBlockImage:
		if err := validateImageBlock(block); err != nil {
			return invalidRequestError("message %d content %d: %v", messageIndex, contentIndex, err)
		}
	case ContentBlockDocument:
		if err := validateDocumentBlock(block); err != nil {
			return invalidRequestError("message %d content %d: %v", messageIndex, contentIndex, err)
		}
	case ContentBlockToolCall:
		if block.ToolCallID == "" {
			return invalidRequestError("message %d content %d: tool call id is required", messageIndex, contentIndex)
		}
		if block.ToolName == "" {
			return invalidRequestError("message %d content %d: tool call name is required", messageIndex, contentIndex)
		}
		if _, err := json.Marshal(block.ToolArguments); err != nil {
			return invalidRequestError("message %d content %d: tool arguments are not JSON serializable: %v", messageIndex, contentIndex, err)
		}
	default:
		return invalidRequestError("message %d content %d: unsupported content block type %q", messageIndex, contentIndex, block.Type)
	}
	return nil
}

// hasAssistantReplayData identifies empty blocks that carry continuation
// data. The destination adapter decides whether that data can be replayed.
func hasAssistantReplayData(message Message, block ContentBlock) bool {
	if message.Role != RoleAssistant {
		return false
	}
	if block.Signature != "" || block.ProviderSignature != "" {
		return true
	}
	switch block.Type {
	case ContentBlockText:
		return block.ProviderMetadata["anthropic_hosted_replay"] != nil
	case ContentBlockThinking:
		if block.Redacted {
			return true
		}
		return hasResponsesReasoningReference(message, block)
	default:
		return false
	}
}

func hasResponsesReasoningReference(message Message, block ContentBlock) bool {
	if message.Provider == "" || message.API == "" || message.Model == "" {
		return false
	}
	// Routed models record the catalog API. A tracked item identifies the
	// wire protocol even when its ID cannot be replayed.
	if providertext.HasResponsesItem(block.ProviderMetadata) {
		return true
	}
	// Older histories have only the direct API and item ID.
	return (message.API == APIOpenAIResponses || message.API == APIAzureOpenAIResponses) &&
		providertext.ResponsesItemID(block.ProviderMetadata) != ""
}

func roleAllowsContentBlock(role Role, blockType ContentBlockType) bool {
	switch role {
	case RoleUser:
		return blockType == ContentBlockText || blockType == ContentBlockImage || blockType == ContentBlockDocument
	case RoleDeveloper:
		return blockType == ContentBlockText
	case RoleAssistant:
		// Images are model output, such as OpenAI Responses image generation.
		return blockType == ContentBlockText || blockType == ContentBlockThinking || blockType == ContentBlockToolCall ||
			blockType == ContentBlockImage
	case RoleTool:
		return blockType == ContentBlockText || blockType == ContentBlockImage || blockType == ContentBlockDocument
	default:
		return false
	}
}

func validateImageBlock(block ContentBlock) error {
	if block.MIMEType == "" {
		return fmt.Errorf("image MIME type is required")
	}
	switch block.ImageSource {
	case "base64":
		if block.Data == "" {
			return fmt.Errorf("base64 image data is required")
		}
		if err := validateBase64(block.Data); err != nil {
			return fmt.Errorf("base64 image data is invalid: %w", err)
		}
	case "url":
		if block.URL == "" {
			return fmt.Errorf("image URL is required")
		}
	default:
		if block.ImageSource == "" {
			return fmt.Errorf("image source is required")
		}
		return fmt.Errorf("unsupported image source %q", block.ImageSource)
	}
	return nil
}

func validateDocumentBlock(block ContentBlock) error {
	if block.MIMEType == "" {
		return fmt.Errorf("document MIME type is required")
	}
	if block.Filename == "" {
		return fmt.Errorf("document filename is required")
	}
	switch block.DocumentSource {
	case "base64":
		if block.Data == "" {
			return fmt.Errorf("base64 document data is required")
		}
		if err := validateBase64(block.Data); err != nil {
			return fmt.Errorf("base64 document data is invalid: %w", err)
		}
	case "url":
		if block.URL == "" {
			return fmt.Errorf("document URL is required")
		}
	case "file_id":
		if block.FileID == "" {
			return fmt.Errorf("document file id is required")
		}
	default:
		if block.DocumentSource == "" {
			return fmt.Errorf("document source is required")
		}
		return fmt.Errorf("unsupported document source %q", block.DocumentSource)
	}
	return nil
}

// validateBase64 checks well-formedness with a streaming decoder so large
// payloads are not materialized just to be discarded.
func validateBase64(data string) error {
	_, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
	if err != nil {
		return fmt.Errorf("validate base64: %w", err)
	}
	return nil
}

func invalidRequestError(format string, args ...any) error {
	return &Error{
		Code:    ErrorInvalidRequest,
		Message: fmt.Sprintf(format, args...),
	}
}
