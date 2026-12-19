// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/wintermi/sigma/internal/redact"
)

// ErrorClass is a stable provider/model execution error category.
type ErrorClass string

const (
	ErrorClassUnknown         ErrorClass = "unknown"
	ErrorClassTransient       ErrorClass = "transient"
	ErrorClassRateLimited     ErrorClass = "rate-limited"
	ErrorClassAuth            ErrorClass = "auth"
	ErrorClassQuota           ErrorClass = "quota"
	ErrorClassBilling         ErrorClass = "billing"
	ErrorClassContextOverflow ErrorClass = "context-overflow"
	ErrorClassInvalidRequest  ErrorClass = "invalid-request"
	ErrorClassProvider        ErrorClass = "provider"
)

// RetryHint describes whether retrying the same request may be useful.
type RetryHint struct {
	Retryable bool
	After     time.Duration
}

// ErrorClassification exposes provider-neutral handling hints for an error.
type ErrorClassification struct {
	Class        ErrorClass
	Provider     ProviderID
	API          API
	Model        ModelID
	StatusCode   int
	ProviderCode string
	Message      string
	RequestID    string
	RetryHint    RetryHint
	// SplitRecoverable reports whether a smaller request may recover from the
	// same error even though retrying the identical request is not useful.
	SplitRecoverable bool
	Err              error
}

// ClassifyError returns stable provider-neutral classification for err.
func ClassifyError(err error) ErrorClassification {
	if err == nil {
		return ErrorClassification{Class: ErrorClassUnknown}
	}

	var providerErr *ProviderError
	if errors.As(err, &providerErr) {
		message := providerErr.ProviderMessage
		if message == "" {
			message = redact.String(err.Error())
		}
		class := classifyProviderError(err, providerErr)
		return ErrorClassification{
			Class:            class,
			Provider:         providerErr.Provider,
			API:              providerErr.API,
			Model:            providerErr.Model,
			StatusCode:       providerErr.StatusCode,
			ProviderCode:     providerErr.ProviderCode,
			Message:          message,
			RequestID:        redact.String(providerErr.RequestID),
			RetryHint:        RetryHint{Retryable: classRetryable(class), After: providerErr.RetryAfter},
			SplitRecoverable: classSplitRecoverable(class),
			Err:              err,
		}
	}

	var sigmaErr *Error
	if errors.As(err, &sigmaErr) {
		message := ""
		if sigmaErr.Message != "" {
			message = redact.String(sigmaErr.Message)
		} else {
			message = redact.String(err.Error())
		}
		class := classifySigmaError(err, sigmaErr)
		return ErrorClassification{
			Class:            class,
			Provider:         sigmaErr.Provider,
			Model:            sigmaErr.Model,
			Message:          message,
			RetryHint:        RetryHint{Retryable: classRetryable(class)},
			SplitRecoverable: classSplitRecoverable(class),
			Err:              err,
		}
	}

	classification := ErrorClassification{
		Class:   ErrorClassUnknown,
		Message: redact.String(err.Error()),
		Err:     err,
	}
	if errors.Is(err, ErrContextOverflow) {
		classification.Class = ErrorClassContextOverflow
		classification.SplitRecoverable = true
		return classification
	}
	if RetryableNetworkError(err) {
		classification.Class = ErrorClassTransient
		classification.RetryHint.Retryable = true
	}
	return classification
}

func classifySigmaError(err error, sigmaErr *Error) ErrorClass {
	if errors.Is(err, ErrContextOverflow) || sigmaErr.Code == ErrorContextOverflow {
		return ErrorClassContextOverflow
	}
	switch sigmaErr.Code {
	case ErrorUnsupported:
		// An auth or setup step that failed on a lost connection, such as a
		// Vertex token refresh, can succeed when retried.
		if RetryableNetworkError(err) {
			return ErrorClassTransient
		}
		return ErrorClassInvalidRequest
	case ErrorInvalidOptions, ErrorProviderNotFound, ErrorModelNotFound, ErrorToolValidation, ErrorInvalidRequest, ErrorInvalidStreamEvent, ErrorStreamClosed:
		return ErrorClassInvalidRequest
	case ErrorProviderResponse:
		return ErrorClassProvider
	case ErrorStream:
		if errors.Is(err, ErrCredentialUnavailable) {
			return ErrorClassAuth
		}
		if errors.Is(err, errRequestTimeout) {
			return ErrorClassTransient
		}
		if RetryableNetworkError(err) {
			return ErrorClassTransient
		}
		if messageIndicatesPrematureProviderStreamTermination(sigmaErr.Message) {
			return ErrorClassTransient
		}
		message := normalizedErrorText(err.Error())
		if class, ok := classForMessage(message); ok {
			return class
		}
		if messageIndicatesRelayedTimeout(message) {
			return ErrorClassTransient
		}
		return ErrorClassProvider
	case ErrorContextOverflow:
		return ErrorClassContextOverflow
	case ErrorAborted, ErrorDebugHook:
		return ErrorClassUnknown
	}
	if errors.Is(err, ErrCredentialUnavailable) {
		return ErrorClassAuth
	}
	return ErrorClassUnknown
}

func classifyProviderError(err error, providerErr *ProviderError) ErrorClass {
	if errors.Is(err, ErrContextOverflow) {
		return ErrorClassContextOverflow
	}
	if errors.Is(err, ErrRetryAfterExceedsMaxDelay) {
		return ErrorClassRateLimited
	}

	code := normalizedErrorText(providerErr.ProviderCode)
	rawMessage := providerErr.ProviderMessage
	if rawMessage == "" {
		rawMessage = providerErr.BodyPreview
	}
	if rawMessage == "" {
		rawMessage = err.Error()
	}
	message := normalizedErrorText(rawMessage)
	status := effectiveErrorStatus(providerErr.StatusCode, code)
	if class, ok := classForCodeAndMessage(code, message); ok {
		// Without a structured code, a 429 is throttling even when its text
		// reads like overflow ("Too many tokens, please wait").
		if class == ErrorClassContextOverflow && codeIsStatusOrEmpty(code) && status == http.StatusTooManyRequests {
			return ErrorClassRateLimited
		}
		// Google sends per-day quotas, which do not clear for hours, under the
		// same RESOURCE_EXHAUSTED status as per-minute limits; only the quota
		// ID in the error details tells them apart.
		if class == ErrorClassRateLimited && code == "resource_exhausted" && googleDailyQuota(providerErr.BodyPreview) {
			return ErrorClassQuota
		}
		return class
	}
	if bodylessCerebrasOverflow(providerErr.Provider, providerErr.StatusCode, providerErr.ProviderCode, providerErr.ProviderMessage, providerErr.BodyPreview) {
		return ErrorClassContextOverflow
	}
	// A provider error code of its own decides; the wording is trusted only
	// for errors that carry neither a status nor such a code.
	if status == 0 && codeIsStatusOrEmpty(code) && messageIndicatesRelayedTimeout(message) {
		return ErrorClassTransient
	}
	if class, ok := classForStatus(status); ok {
		return class
	}
	if providerErr.StatusCode != 0 {
		return ErrorClassProvider
	}
	return ErrorClassUnknown
}

// googleDailyQuota reports a Google quota violation whose quota ID names a
// per-day limit, such as GenerateRequestsPerDayPerProjectPerModel-FreeTier.
func googleDailyQuota(body string) bool {
	return strings.Contains(strings.ToLower(body), "perday")
}

// effectiveErrorStatus returns the HTTP status, or, for errors relayed without
// one, an HTTP status the provider sent as its error code ({"code":504}).
func effectiveErrorStatus(status int, code string) int {
	if status != 0 {
		return status
	}
	return httpStatusCode(code)
}

func httpStatusCode(code string) int {
	value, err := strconv.Atoi(code)
	if err != nil || value < 400 || value > 599 {
		return 0
	}
	return value
}

func codeIsStatusOrEmpty(code string) bool {
	return code == "" || httpStatusCode(code) != 0
}

// classForCodeAndMessage prefers a structured provider code, except that a
// generic invalid-request code defers to a context-overflow or capacity
// message: Anthropic and Bedrock report overflow, and Azure reports peak-load
// rejection, under their generic validation codes.
func classForCodeAndMessage(code string, message string) (ErrorClass, bool) {
	if class, ok := classForProviderCode(code); ok {
		if class == ErrorClassInvalidRequest && messageIndicatesContextOverflow(message) {
			return ErrorClassContextOverflow, true
		}
		if class == ErrorClassInvalidRequest && messageIndicatesCapacity(message) {
			return ErrorClassTransient, true
		}
		return class, true
	}
	return classForMessage(message)
}

func classForProviderCode(code string) (ErrorClass, bool) {
	switch code {
	case "context_length_exceeded", "context-window-exceeded", "context_window_exceeded", "model_context_window_exceeded", "request_too_large":
		return ErrorClassContextOverflow, true
	case "authentication_error", "unauthorized", "unauthenticated", "invalid_api_key", "invalid_api_key_error":
		return ErrorClassAuth, true
	// OpenCode sends FreeUsageLimitError and GoUsageLimitError as 429 error
	// types. 1308 is Zhipu/Z.ai's plan usage cap, a 429 that resets after hours.
	// The subscription_sharing codes are ChatGPT plan limits: the shared limit
	// resets after hours, and a workspace limit only when an admin raises it.
	case "insufficient_quota", "quota_exceeded", "usage_limit_reached", "freeusagelimiterror", "gousagelimiterror", "1308",
		"subscription_sharing_usage_limit_exceeded", "subscription_sharing_workplace_individual_usage_limit_exceeded":
		return ErrorClassQuota, true
	case "billing", "billing_error", "payment_required", "usage_not_included", "out_of_budget":
		return ErrorClassBilling, true
	// slow_down is OpenAI's 429 code when the request rate rises too fast (Codex).
	// resource_exhausted is Google's 429 status for per-minute and per-day
	// limits, whose message also says "check your plan and billing details".
	case "rate_limit_error", "rate_limit_exceeded", "rate_limited", "too_many_requests", "throttlingexception", "slow_down",
		"resource_exhausted":
		return ErrorClassRateLimited, true
	// malformed_response is Gemini's MALFORMED_RESPONSE finish reason, a
	// generation the model did not complete that succeeds on a new attempt.
	case "server_error", "server_busy", "internal_error", "api_error", "malformed_response", "overloaded_error", "service_unavailable", "serviceunavailableexception", "internalserverexception", "modelstreamerrorexception", "network_error", "websocket_connection_limit_reached", "subscription_sharing_usage_unavailable", "subscription_sharing_user_unavailable":
		return ErrorClassTransient, true
	case "invalid_request_error", "invalid_prompt", "validationexception":
		return ErrorClassInvalidRequest, true
	default:
		return "", false
	}
}

// bodylessCerebrasOverflow reports Cerebras's context overflow, which arrives
// as an HTTP 400 with no body.
func bodylessCerebrasOverflow(provider ProviderID, status int, code string, message string, body string) bool {
	return provider == ProviderCerebras && status == http.StatusBadRequest &&
		strings.TrimSpace(code) == "" && strings.TrimSpace(message) == "" && strings.TrimSpace(body) == ""
}

func classForStatus(status int) (ErrorClass, bool) {
	switch {
	case status == 0:
		return "", false
	case status == http.StatusUnauthorized:
		return ErrorClassAuth, true
	case status == http.StatusPaymentRequired:
		return ErrorClassBilling, true
	case status == http.StatusRequestEntityTooLarge:
		return ErrorClassContextOverflow, true
	case status == http.StatusTooManyRequests:
		return ErrorClassRateLimited, true
	case status == http.StatusRequestTimeout || status == http.StatusConflict:
		return ErrorClassTransient, true
	case status >= http.StatusInternalServerError:
		return ErrorClassTransient, true
	case status == http.StatusBadRequest || status == http.StatusForbidden || status == http.StatusUnprocessableEntity:
		return ErrorClassInvalidRequest, true
	default:
		return ErrorClassProvider, true
	}
}

func classForMessage(message string) (ErrorClass, bool) {
	switch {
	case message == "":
		return "", false
	// Checked first: the limit arrives inside a relay wrapper that reads as
	// transient.
	case messageIndicatesRequestBodyLimit(message):
		return ErrorClassContextOverflow, true
	case messageIndicatesAuth(message):
		return ErrorClassAuth, true
	case messageIndicatesBilling(message):
		return ErrorClassBilling, true
	case messageIndicatesQuota(message):
		return ErrorClassQuota, true
	case messageIndicatesRateLimit(message):
		return ErrorClassRateLimited, true
	case messageIndicatesTransient(message):
		return ErrorClassTransient, true
	case messageIndicatesContextOverflowBody(message):
		return ErrorClassContextOverflow, true
	case messageIndicatesRelayedFailure(message):
		return ErrorClassTransient, true
	// Status numbers in text are checked last: a number can also be a limit
	// or count in an otherwise classifiable message.
	case containsStandaloneToken(message, "429", isASCIIAlphanumeric):
		return ErrorClassRateLimited, true
	case containsAnyStandaloneToken(message, retryableStatusTokens, isASCIIAlphanumeric):
		return ErrorClassTransient, true
	default:
		return "", false
	}
}

// retryableStatusTokens are server and Cloudflare origin statuses (520 unknown
// error, 524 timeout, 525 TLS handshake failure) that gateways relay as text.
var retryableStatusTokens = []string{"500", "502", "503", "504", "520", "524", "525"}

// socketErrorTokens are transport error codes that relays report as bare text,
// such as "read ECONNRESET" or "write EPIPE".
var socketErrorTokens = []string{"econnreset", "econnaborted", "econnrefused", "etimedout", "epipe"}

func containsAnyStandaloneToken(message string, tokens []string, isWordByte func(byte) bool) bool {
	for _, token := range tokens {
		if containsStandaloneToken(message, token, isWordByte) {
			return true
		}
	}
	return false
}

// containsStandaloneToken reports whether token occurs in message without a
// word byte immediately before or after it, so "502" does not match "15025".
func containsStandaloneToken(message string, token string, isWordByte func(byte) bool) bool {
	for offset := 0; ; {
		index := strings.Index(message[offset:], token)
		if index < 0 {
			return false
		}
		start := offset + index
		end := start + len(token)
		if (start == 0 || !isWordByte(message[start-1])) && (end == len(message) || !isWordByte(message[end])) {
			return true
		}
		offset = start + 1
	}
}

func isASCIIAlphanumeric(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9'
}

func isIdentifierByte(b byte) bool {
	return isASCIIAlphanumeric(b) || b == '_'
}

func classRetryable(class ErrorClass) bool {
	return class == ErrorClassTransient || class == ErrorClassRateLimited
}

func classSplitRecoverable(class ErrorClass) bool {
	return class == ErrorClassContextOverflow
}

// IsContextOverflow reports whether a final assistant message indicates that a
// request exceeded the model context window.
//
// Error messages are detected from safe provider diagnostics. Usage-based
// detection requires a positive contextWindow supplied by the caller.
func IsContextOverflow(message AssistantMessage, contextWindow int) bool {
	if message.StopReason == StopReasonError {
		for _, diagnostic := range message.Diagnostics {
			if diagnosticClass(diagnostic) == ErrorClassContextOverflow {
				return true
			}
		}
	}
	if contextWindow <= 0 || message.Usage == nil {
		return false
	}
	inputTokens := message.Usage.InputTokens + message.Usage.CacheReadInputTokens
	if message.StopReason == StopReasonEndTurn && inputTokens > contextWindow {
		return true
	}
	return message.StopReason == StopReasonMaxTokens &&
		message.Usage.OutputTokens == 0 &&
		inputTokens*100 >= contextWindow*99
}

// IsRecoverableMaxTokens reports whether a max-token stop ended below the
// caller's intended output limit. Callers should pass the original requested
// or model limit before any context-based clamping.
func IsRecoverableMaxTokens(message AssistantMessage, desiredMaxOutput int) bool {
	return message.StopReason == StopReasonMaxTokens &&
		desiredMaxOutput > 0 &&
		message.Usage != nil &&
		message.Usage.OutputTokens < desiredMaxOutput
}

func diagnosticClass(diagnostic Diagnostic) ErrorClass {
	if diagnostic.Kind == string(ErrorContextOverflow) {
		return ErrorClassContextOverflow
	}
	code := normalizedErrorText(diagnostic.ProviderCode)
	message := normalizedErrorText(firstNonEmpty(
		diagnostic.ProviderMessage,
		diagnostic.BodyPreview,
		diagnostic.UnderlyingMessage,
		diagnostic.Message,
	))
	status := effectiveErrorStatus(diagnostic.StatusCode, code)
	if class, ok := classForCodeAndMessage(code, message); ok {
		// Match ClassifyError: a 429 without a structured code is throttling,
		// and a Google per-day quota is a quota.
		if class == ErrorClassContextOverflow && codeIsStatusOrEmpty(code) && status == http.StatusTooManyRequests {
			return ErrorClassRateLimited
		}
		if class == ErrorClassRateLimited && code == "resource_exhausted" && googleDailyQuota(diagnostic.BodyPreview) {
			return ErrorClassQuota
		}
		return class
	}
	if bodylessCerebrasOverflow(diagnostic.Provider, diagnostic.StatusCode, diagnostic.ProviderCode, diagnostic.ProviderMessage, diagnostic.BodyPreview) {
		return ErrorClassContextOverflow
	}
	if class, ok := classForStatus(status); ok {
		return class
	}
	return ErrorClassUnknown
}

func messageIndicatesAuth(message string) bool {
	return strings.Contains(message, "invalid api key") ||
		// Gemini's 400 INVALID_ARGUMENT and OpenAI's and xAI's 400 wording.
		strings.Contains(message, "api key not valid") ||
		strings.Contains(message, "incorrect api key") ||
		strings.Contains(message, "unauthorized") ||
		strings.Contains(message, "authentication")
}

func messageIndicatesBilling(message string) bool {
	return strings.Contains(message, "usage_not_included") ||
		strings.Contains(message, "payment required") ||
		strings.Contains(message, "billing")
}

func messageIndicatesQuota(message string) bool {
	return strings.Contains(message, "insufficient_quota") ||
		strings.Contains(message, "quota exceeded") ||
		strings.Contains(message, "out of budget") ||
		strings.Contains(message, "available balance") ||
		strings.Contains(message, "monthly usage limit") ||
		strings.Contains(message, "usage limit") ||
		strings.Contains(message, "subscription_sharing_usage_limit_exceeded") ||
		strings.Contains(message, "subscription_sharing_workplace_individual_usage_limit_exceeded")
}

func messageIndicatesRateLimit(message string) bool {
	return strings.Contains(message, "rate limit") ||
		strings.Contains(message, "rate limited") ||
		strings.Contains(message, "rate_limit") ||
		strings.Contains(message, "ratelimit") ||
		strings.Contains(message, "too many requests") ||
		strings.Contains(message, "throttling") ||
		// OpenAI slow_down and Qwen throttling wording.
		strings.Contains(message, "rate increased too quickly") ||
		// Token-rate throttling wording that would otherwise match the generic
		// "too many tokens" context-overflow check when no HTTP 429 status is present.
		strings.Contains(message, "too many tokens, please wait") ||
		strings.Contains(message, "too many tokens per sec") ||
		strings.Contains(message, "too many tokens per min") ||
		strings.Contains(message, "too many tokens per hour") ||
		strings.Contains(message, "too many tokens per day")
}

func messageIndicatesTransient(message string) bool {
	return messageIndicatesCapacity(message) ||
		strings.Contains(message, "overloaded") ||
		strings.Contains(message, "service unavailable") ||
		strings.Contains(message, "server error") ||
		strings.Contains(message, "deadline exceeded") ||
		strings.Contains(message, "internal error") ||
		strings.Contains(message, "gateway timeout") ||
		strings.Contains(message, "upstream request timeout") ||
		strings.Contains(message, "exceeded request buffer limit while retrying upstream") ||
		strings.Contains(message, "upstream connect") ||
		strings.Contains(message, "connection refused") ||
		strings.Contains(message, "connection lost") ||
		strings.Contains(message, "other side closed") ||
		strings.Contains(message, "reset before headers") ||
		strings.Contains(message, "socket hang up") ||
		strings.Contains(message, "socket connection was closed") ||
		strings.Contains(message, "websocket closed") ||
		strings.Contains(message, "websocket error") ||
		strings.Contains(message, "getaddrinfo") ||
		strings.Contains(message, "enotfound") ||
		strings.Contains(message, "eai_again") ||
		strings.Contains(message, "http2 request did not get a response") ||
		strings.Contains(message, "stream error: stream id") ||
		strings.Contains(message, "server sent goaway") ||
		strings.Contains(message, "you can retry your request") ||
		strings.Contains(message, "try your request again") ||
		strings.Contains(message, "please retry your request") ||
		strings.Contains(message, "resourceexhausted") ||
		strings.Contains(message, "service is temporarily unavailable") ||
		strings.Contains(message, "service temporarily unavailable") ||
		strings.Contains(message, "provider is temporarily unavailable") ||
		strings.Contains(message, "provider temporarily unavailable") ||
		strings.Contains(message, "admission ceiling") ||
		strings.Contains(message, "connection closed") ||
		strings.Contains(message, "stream was interrupted") ||
		strings.Contains(message, "upstream_stream_read_error") ||
		strings.Contains(message, "unable to forward upstream") ||
		strings.Contains(message, "upstream request failed") ||
		// A gateway's upstream_error when the upstream response stream fails.
		strings.Contains(message, "upstream sse stream failed") ||
		strings.Contains(message, "provider finish_reason: error") ||
		strings.Contains(message, "returned an empty response") ||
		strings.Contains(message, "stopped before completing the response") ||
		strings.Contains(message, "service is unavailable") ||
		strings.Contains(message, "internal_error") ||
		strings.Contains(message, "server_error") ||
		strings.Contains(message, "network error") ||
		strings.Contains(message, "network_error") ||
		strings.Contains(message, "connection error") ||
		strings.Contains(message, "connection reset") ||
		strings.Contains(message, "fetch failed") ||
		strings.Contains(message, "timed out") ||
		strings.Contains(message, "http2 stream failed") ||
		strings.Contains(message, "http/2 stream failed") ||
		strings.Contains(message, "websocket connection limit reached") ||
		strings.Contains(message, "websocket_connection_limit_reached") ||
		strings.Contains(message, "stream disconnected before completion") ||
		strings.Contains(message, "cut short after the reply had begun") ||
		strings.Contains(message, "ended the response before it was complete") ||
		strings.Contains(message, "connection to the provider was reset") ||
		strings.Contains(message, "reported a failure while generating the response") ||
		strings.Contains(message, "pending stream has been canceled") ||
		strings.Contains(message, "repeat the request later") ||
		strings.Contains(message, "subscription_sharing_usage_unavailable") ||
		strings.Contains(message, "subscription_sharing_user_unavailable") ||
		containsAnyStandaloneToken(message, socketErrorTokens, isIdentifierByte) ||
		messageIndicatesPrematureProviderStreamTermination(message)
}

// messageIndicatesRelayedTimeout reports a timeout or terminated connection a
// gateway relays as bare text. The words alone also appear in settings,
// validation, and policy messages ("timeout must be at most 600s", "response
// terminated by content policy"), so only relayed phrasings count, or a
// message that is nothing but "terminated" after the adapter's prefix.
func messageIndicatesRelayedTimeout(message string) bool {
	return strings.Contains(message, "request timeout") ||
		strings.Contains(message, "upstream timeout") ||
		strings.Contains(message, "timeout while waiting") ||
		message == "terminated" ||
		strings.HasSuffix(message, ": terminated")
}

// messageIndicatesRelayedFailure reports a relay's wrapper for an upstream
// failure. A wrapper says who failed, not why, so it is checked after
// context overflow: wrapped overflow still goes to compaction.
func messageIndicatesRelayedFailure(message string) bool {
	return strings.Contains(message, "provider returned error") ||
		strings.Contains(message, "provider returned an error") ||
		// Anthropic's internal error embedded in relayed text; as a structured
		// code it is matched by classForProviderCode.
		strings.Contains(message, `"api_error"`)
}

// messageIndicatesCapacity reports temporary provider load that clears on retry.
func messageIndicatesCapacity(message string) bool {
	return strings.Contains(message, "server_busy") ||
		strings.Contains(message, "servers are currently busy") ||
		strings.Contains(message, "currently experiencing high demand") ||
		strings.Contains(message, "model is at capacity")
}

func messageIndicatesPrematureProviderStreamTermination(message string) bool {
	return strings.Contains(message, "radius messages: stream ended without a terminal event") ||
		strings.Contains(message, "openai completions: stream ended without finish_reason") ||
		strings.Contains(message, "openai images: stream ended without completion event") ||
		strings.Contains(message, "stream ended before terminal response event") ||
		strings.Contains(message, "stream ended before message_stop") ||
		strings.Contains(message, "anthropic messages: stream ended without a stop reason") ||
		strings.Contains(message, "bedrock converse stream: stream ended without a stop reason") ||
		strings.Contains(message, "stream ended before finish reason") ||
		strings.Contains(message, "stream ended before conversation.response.done")
}

// requestBodyLimitPattern matches OpenCode Go's request body size limit,
// "decoded body exceeds 50331648 bytes", which it relays inside "Upstream
// request failed".
var requestBodyLimitPattern = regexp.MustCompile(`decoded body exceeds \d+ bytes`)

// messageIndicatesRequestBodyLimit reports a request body over the provider's
// size limit, which only a smaller conversation can fix.
func messageIndicatesRequestBodyLimit(message string) bool {
	return strings.Contains(message, "decoded body exceeds ") && requestBodyLimitPattern.MatchString(message)
}

func messageIndicatesContextOverflow(message string) bool {
	if messageIndicatesRequestBodyLimit(message) {
		return true
	}
	if messageIndicatesRateLimit(message) || messageIndicatesTransient(message) {
		return false
	}
	return messageIndicatesContextOverflowBody(message)
}

func messageIndicatesContextOverflowBody(message string) bool {
	return strings.Contains(message, "context_length_exceeded") ||
		strings.Contains(message, "model_context_window_exceeded") ||
		// Anthropic's size error code, not part of a longer identifier.
		containsStandaloneToken(message, "request_too_large", isIdentifierByte) ||
		strings.Contains(message, "request too large") ||
		strings.Contains(message, "maximum prompt length") ||
		strings.Contains(message, "maximum context length") ||
		strings.Contains(message, "maximum allowed input length") ||
		strings.Contains(message, "token limit exceeded") ||
		strings.Contains(message, "exceeded model token limit") ||
		strings.Contains(message, "tokenizer") && strings.Contains(message, "eof") ||
		strings.Contains(message, "tokenizer") && strings.Contains(message, "too large") ||
		// The context window, length, size, or limit, not any limit near the
		// word context ("context_management ... exceeds maximum"). Anthropic
		// reports "input length and max_tokens exceed context limit".
		containsContextLimitPhrase(message) &&
			(strings.Contains(message, "exceed") || strings.Contains(message, "greater than") || strings.Contains(message, "longer than") || strings.Contains(message, "larger than")) ||
		strings.Contains(message, "prompt is too long") ||
		strings.Contains(message, "prompt too long") ||
		strings.Contains(message, "prompt exceeds max length") ||
		strings.Contains(message, "but the configured context size is") ||
		strings.Contains(message, "range of input length should be") ||
		strings.Contains(message, "too many tokens") ||
		strings.Contains(message, "input is too long for requested model") ||
		strings.Contains(message, "input token count") && strings.Contains(message, "exceeds the maximum") ||
		strings.Contains(message, "prompt token count") && strings.Contains(message, "exceeds the limit") ||
		strings.Contains(message, "too large for model with") && strings.Contains(message, "maximum context length") ||
		strings.Contains(message, "reduce the length of the messages")
}

// containsContextLimitPhrase reports "context" followed by window, length,
// size, or limit, joined by a space, underscore, or hyphen.
func containsContextLimitPhrase(message string) bool {
	if !strings.Contains(message, "context") {
		return false
	}
	return strings.Contains(message, "context window") ||
		strings.Contains(message, "context_window") ||
		strings.Contains(message, "context-window") ||
		strings.Contains(message, "context length") ||
		strings.Contains(message, "context_length") ||
		strings.Contains(message, "context-length") ||
		strings.Contains(message, "context size") ||
		strings.Contains(message, "context_size") ||
		strings.Contains(message, "context-size") ||
		strings.Contains(message, "context limit") ||
		strings.Contains(message, "context_limit") ||
		strings.Contains(message, "context-limit")
}

func normalizedErrorText(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
