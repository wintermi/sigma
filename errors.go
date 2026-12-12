// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/wintermi/sigma/internal/jsonutil"
	"github.com/wintermi/sigma/internal/redact"
)

// ErrorCode identifies a sigma error category.
type ErrorCode string

const (
	// ErrorUnsupported indicates a requested capability is not implemented.
	ErrorUnsupported ErrorCode = "unsupported"
	// ErrorProviderNotFound indicates no provider is registered for a model.
	ErrorProviderNotFound ErrorCode = "provider-not-found"
	// ErrorModelNotFound indicates no model metadata is registered for a model.
	ErrorModelNotFound ErrorCode = "model-not-found"
	// ErrorContextOverflow indicates the provider rejected an oversized context.
	ErrorContextOverflow ErrorCode = "context-overflow"
	// ErrorToolValidation indicates local tool schema or call validation failed.
	ErrorToolValidation ErrorCode = "tool-validation"
	// ErrorProviderResponse indicates a provider returned a failed response.
	ErrorProviderResponse ErrorCode = "provider-response"
)

var (
	// ErrNoProvider indicates no provider is registered for a model.
	ErrNoProvider = errors.New("provider unavailable")
	// ErrModelNotFound indicates no model metadata is registered for a model.
	ErrModelNotFound = errors.New("model not found")
	// ErrCredentialUnavailable indicates no resolver could provide credentials.
	ErrCredentialUnavailable = errors.New("credential unavailable")
	// ErrAborted indicates generation stopped because the request was canceled.
	ErrAborted = errors.New("generation aborted")
	// ErrContextOverflow indicates a request exceeded the provider context limit.
	ErrContextOverflow = errors.New("context overflow")
	// ErrToolValidation indicates a tool definition or tool call failed validation.
	ErrToolValidation = errors.New("tool validation failed")
	// ErrProviderResponse indicates the provider returned an error response.
	ErrProviderResponse = errors.New("provider response error")
	// ErrInvalidOptions indicates request options failed local validation.
	ErrInvalidOptions = errors.New("invalid options")
	// ErrRetryAfterExceedsMaxDelay indicates a provider asked for a retry
	// delay longer than the configured cap.
	ErrRetryAfterExceedsMaxDelay = errors.New("retry-after exceeds max retry delay")
)

// Error is the package error type.
type Error struct {
	Code     ErrorCode
	Message  string
	Provider ProviderID
	Model    ModelID
	Err      error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return redact.String(e.Message)
	}
	if sentinel := sentinelForCode(e.Code); sentinel != nil {
		return sentinel.Error()
	}
	return "sigma error"
}

// Unwrap returns the underlying cause.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Is supports errors.Is with sigma sentinel errors.
func (e *Error) Is(target error) bool {
	if e == nil {
		return false
	}
	if sentinel := sentinelForCode(e.Code); sentinel != nil && target == sentinel {
		return true
	}
	return false
}

// ProviderError reports a failed provider API response without exposing raw payloads.
//
// Provider implementations should map HTTP and provider failures to ProviderError
// and finish text streams with StopReasonError. Request cancellation should map to
// ErrAborted and StopReasonAborted instead of ProviderError.
type ProviderError struct {
	Provider        ProviderID
	API             API
	Model           ModelID
	StatusCode      int
	RequestID       string
	ProviderCode    string
	ProviderMessage string
	RetryAfter      time.Duration
	MaxRetryDelay   time.Duration
	BodyPreview     string
	Err             error
}

// NewProviderError builds a provider response error with a redacted body preview.
func NewProviderError(provider ProviderID, api API, model ModelID, statusCode int, requestID string, retryAfter time.Duration, body []byte, err error) *ProviderError {
	code, message := providerErrorDetails(body)
	providerErr := &ProviderError{
		Provider:        provider,
		API:             api,
		Model:           model,
		StatusCode:      statusCode,
		RequestID:       requestID,
		ProviderCode:    redact.String(code),
		ProviderMessage: redact.String(message),
		RetryAfter:      retryAfter,
		BodyPreview:     redact.Preview(string(body), 2048),
		Err:             err,
	}
	if err == ErrContextOverflow {
		// Adapters flag overflow from loose body text. Keep the cause only when
		// the classifier agrees, so rate limits and gateway timeouts that
		// mention "context" stay retryable.
		providerErr.Err = ErrProviderResponse
		if classifyProviderError(providerErr, providerErr) == ErrorClassContextOverflow {
			providerErr.Err = ErrContextOverflow
		}
	}
	return providerErr
}

func (e *ProviderError) Error() string {
	if e == nil {
		return ""
	}
	var b strings.Builder
	b.Grow(128)
	b.WriteString("provider response error")
	if e.Provider != "" {
		b.WriteString(" provider=")
		b.WriteString(string(e.Provider))
	}
	if e.API != "" {
		b.WriteString(" api=")
		b.WriteString(string(e.API))
	}
	if e.Model != "" {
		b.WriteString(" model=")
		b.WriteString(string(e.Model))
	}
	if e.StatusCode != 0 {
		var statusBuf [24]byte
		b.WriteString(" status=")
		b.Write(strconv.AppendInt(statusBuf[:0], int64(e.StatusCode), 10))
	}
	if e.RequestID != "" {
		b.WriteString(" request_id=")
		b.WriteString(redact.String(e.RequestID))
	}
	if e.ProviderCode != "" {
		b.WriteString(" provider_code=")
		b.WriteString(redact.String(e.ProviderCode))
	}
	if e.ProviderMessage != "" {
		b.WriteString(" provider_message=")
		b.WriteString(redact.String(e.ProviderMessage))
	}
	if e.RetryAfter > 0 {
		b.WriteString(" retry_after=")
		b.WriteString(e.RetryAfter.String())
	}
	if e.MaxRetryDelay > 0 {
		b.WriteString(" max_retry_delay=")
		b.WriteString(e.MaxRetryDelay.String())
	}
	if e.BodyPreview != "" {
		b.WriteString(" body=")
		b.WriteString(redact.Preview(e.BodyPreview, 512))
	}
	if e.Err != nil {
		b.WriteString(" cause=")
		b.WriteString(redact.String(e.Err.Error()))
	}
	return b.String()
}

// String returns the same diagnostic-safe text as Error.
func (e *ProviderError) String() string {
	return e.Error()
}

// Format prevents fmt from printing raw ProviderError fields with struct verbs.
func (e *ProviderError) Format(state fmt.State, verb rune) {
	_, _ = io.WriteString(state, e.Error())
}

// Unwrap returns the underlying provider cause.
func (e *ProviderError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Is supports errors.Is(err, ErrProviderResponse).
func (e *ProviderError) Is(target error) bool {
	return target == ErrProviderResponse
}

// GenerationError carries a final assistant message alongside a terminal error.
type GenerationError struct {
	Final AssistantMessage
	Err   error
}

func (e *GenerationError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		return "generation error"
	}
	return redact.String(e.Err.Error())
}

// String returns the same diagnostic-safe text as Error.
func (e *GenerationError) String() string {
	return e.Error()
}

// Unwrap returns the terminal generation error.
func (e *GenerationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// FinalMessage returns the assistant message recorded at stream termination.
func (e *GenerationError) FinalMessage() (AssistantMessage, bool) {
	if e == nil {
		return AssistantMessage{}, false
	}
	return e.Final, true
}

func providerNotFoundError(provider ProviderID, model ModelID) error {
	return &Error{
		Code:     ErrorProviderNotFound,
		Message:  "text provider is not registered",
		Provider: provider,
		Model:    model,
	}
}

func modelNotFoundError(provider ProviderID, model ModelID) error {
	return &Error{
		Code:     ErrorModelNotFound,
		Message:  "model is not registered",
		Provider: provider,
		Model:    model,
	}
}

func sentinelForCode(code ErrorCode) error {
	switch code {
	case ErrorProviderNotFound:
		return ErrNoProvider
	case ErrorModelNotFound:
		return ErrModelNotFound
	case ErrorAborted:
		return ErrAborted
	case ErrorContextOverflow:
		return ErrContextOverflow
	case ErrorToolValidation:
		return ErrToolValidation
	case ErrorProviderResponse:
		return ErrProviderResponse
	case ErrorDebugHook:
		return ErrDebugHook
	case ErrorInvalidOptions:
		return ErrInvalidOptions
	default:
		return nil
	}
}

func providerErrorDetails(body []byte) (string, string) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", ""
	}
	// Decode numbers as json.Number so numeric codes such as 504 or 1308 are
	// kept rather than dropped as float64.
	var payload map[string]any
	if err := jsonutil.Decode(trimmed, &payload); err != nil {
		return "", ""
	}

	code, message := errorObjectDetails(payload["error"])
	if text, ok := payload["error"].(string); ok && code == "" {
		// A sentence in "error" is the message only when the body has no
		// separate one; NestJS and Express send a status phrase there beside
		// the detail ({"error":"Bad Request","message":"..."}).
		if detail := firstNonEmpty(stringValue(payload["message"]), stringValue(payload["error_description"])); detail != "" {
			code, message = text, detail
		}
	}
	if code == "" {
		code = errorCode(payload)
	}
	if message == "" {
		message = stringValue(payload["message"])
	}
	if message == "" {
		message = stringValue(payload["error_description"])
	}
	return code, message
}

func errorObjectDetails(value any) (string, string) {
	switch typed := value.(type) {
	case map[string]any:
		code := errorCode(typed)
		message := stringValue(typed["message"])
		if message == "" {
			message = stringValue(typed["error_description"])
		}
		return code, message
	case string:
		// OAuth and some gateways send a code ({"error":"invalid_grant"});
		// others, such as xAI and Ollama, send the message itself
		// ({"error":"Incorrect API key provided: ..."}).
		if strings.ContainsFunc(typed, unicode.IsSpace) {
			return "", typed
		}
		return typed, ""
	default:
		return "", ""
	}
}

// errorCode prefers a textual code, type, or status; a numeric code such as
// Google's {"code":500,"status":"INTERNAL"} is used only when no text exists.
func errorCode(object map[string]any) string {
	code := stringValue(object["code"])
	if _, numeric := object["code"].(json.Number); !numeric && code != "" {
		return code
	}
	return firstNonEmpty(stringValue(object["type"]), stringValue(object["status"]), code)
}

func stringValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	default:
		return ""
	}
}
