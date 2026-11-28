// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/wintermi/sigma/internal/redact"
	"github.com/wintermi/sigma/internal/safehttp"
)

const (
	// DefaultMaxRetries is the default number of retries after the first HTTP
	// request attempt.
	DefaultMaxRetries = 0
	// DefaultRetryBaseDelay is the first retry delay when a provider does not
	// return Retry-After. It doubles on each retry up to 8 seconds, less up to
	// 25% random jitter.
	DefaultRetryBaseDelay = 500 * time.Millisecond
	// DefaultMaxRetryDelay caps retry waits, including Retry-After.
	DefaultMaxRetryDelay = 60 * time.Second
	maxRetryBackoff      = 8 * time.Second
	maxDuration          = time.Duration(1<<63 - 1)
)

// HTTPResponseHook inspects a response before retry status handling. The
// response body has not been consumed.
type HTTPResponseHook func(*http.Response) error

// HTTPAttempt records provider-neutral facts about one HTTP request attempt.
type HTTPAttempt struct {
	Attempt    int
	StatusCode int
	RequestID  string
	Latency    time.Duration
}

type retryPolicy struct {
	maxRetries    int
	baseDelay     time.Duration
	maxRetryDelay time.Duration
}

// ContextWithRequestTimeout applies Options.Timeout to ctx. The returned cancel
// function must be called when the provider request is complete.
func ContextWithRequestTimeout(ctx context.Context, opts Options) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Timeout == nil || *opts.Timeout == 0 {
		return ctx, func() {}
	}
	return context.WithTimeoutCause(ctx, *opts.Timeout, errRequestTimeout)
}

// errRequestTimeout is the cause of a context ended by Options.Timeout, which
// distinguishes sigma's own deadline from caller cancellation.
var errRequestTimeout = errors.New("request timeout exceeded")

// requestTimeoutTerminal reports whether ctx ended because Options.Timeout
// elapsed, and if so returns the transient error a stream should end with.
func requestTimeoutTerminal(ctx context.Context) (*Error, bool) {
	if ctx == nil || !errors.Is(context.Cause(ctx), errRequestTimeout) {
		return nil, false
	}
	return &Error{Code: ErrorStream, Message: errRequestTimeout.Error(), Err: errors.Join(errRequestTimeout, context.DeadlineExceeded)}, true
}

// DoHTTPWithRetry sends a request with sigma's shared HTTP retry policy.
//
// The returned response body belongs to the caller and has not been consumed by
// the retry helper. Bodies from retry attempts are closed before the
// next request attempt.
func DoHTTPWithRetry(
	ctx context.Context,
	client *http.Client,
	opts Options,
	newRequest func(context.Context) (*http.Request, error),
	providerError func(*http.Response) *ProviderError,
	hooks ...HTTPResponseHook,
) (*http.Response, error) {
	resp, _, err := DoHTTPWithRetryAttempts(ctx, client, opts, newRequest, providerError, hooks...)
	return resp, err
}

// DoHTTPWithRetryAttempts sends a request with sigma's shared HTTP retry policy
// and returns metadata for every attempted HTTP request.
func DoHTTPWithRetryAttempts(
	ctx context.Context,
	client *http.Client,
	opts Options,
	newRequest func(context.Context) (*http.Request, error),
	providerError func(*http.Response) *ProviderError,
	hooks ...HTTPResponseHook,
) (_ *http.Response, _ []HTTPAttempt, resultErr error) {
	defer func() { resultErr = redact.Error(resultErr) }()
	if ctx == nil {
		ctx = context.Background()
	}
	// Redirects must not carry provider credential headers to another origin.
	client = safehttp.Client(client)
	policy := retryPolicyFromOptions(opts)
	attempts := policy.attempts()

	httpAttempts := make([]HTTPAttempt, 0, attempts)
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, httpAttempts, err
		}
		httpReq, err := newRequest(ctx)
		if err != nil {
			return nil, httpAttempts, err
		}
		started := time.Now()
		resp, err := client.Do(httpReq)
		latency := time.Since(started)
		if err != nil {
			httpAttempts = append(httpAttempts, HTTPAttempt{
				Attempt: attempt,
				Latency: latency,
			})
			if isContextError(ctx, err) || !RetryableNetworkError(err) || attempt+1 == attempts {
				return nil, httpAttempts, err
			}
			lastErr = err
			if err := policy.wait(ctx, attempt, 0); err != nil {
				return nil, httpAttempts, err
			}
			continue
		}
		httpAttempts = append(httpAttempts, HTTPAttempt{
			Attempt:    attempt,
			StatusCode: resp.StatusCode,
			RequestID:  requestIDFromHeaders(resp.Header),
			Latency:    latency,
		})

		if err := runResponseHooks(resp, hooks); err != nil {
			_ = resp.Body.Close()
			return nil, httpAttempts, err
		}
		if !shouldRetryResponse(resp) || attempt+1 == attempts {
			return resp, httpAttempts, nil
		}

		retryAfter := RetryAfter(resp.Header)
		if policy.retryAfterExceedsCap(retryAfter) {
			err := retryAfterCapError(resp, providerError, retryAfter, policy.maxRetryDelay)
			_ = resp.Body.Close()
			return nil, httpAttempts, err
		}
		closeRetryBody(resp.Body)
		if err := policy.wait(ctx, attempt, retryAfter); err != nil {
			return nil, httpAttempts, err
		}
	}
	return nil, httpAttempts, lastErr
}

// RetryableStatusCode reports whether status is safe for pre-body-consumption
// HTTP retries.
func RetryableStatusCode(status int) bool {
	return status == http.StatusRequestTimeout ||
		status == http.StatusConflict ||
		status == http.StatusTooManyRequests ||
		status >= http.StatusInternalServerError
}

// RetryableNetworkError reports whether err represents a transient network
// failure that occurred before an HTTP response body was returned.
func RetryableNetworkError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}

	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return true
		}
		type temporary interface {
			Temporary() bool
		}
		if temp, ok := netErr.(temporary); ok && temp.Temporary() {
			return true
		}
	}
	return false
}

// shouldRetryResponse applies a provider's x-should-retry directive before the
// status-based policy, as the OpenAI and Anthropic SDKs do. Like those SDKs, it
// never retries a successful response.
func shouldRetryResponse(resp *http.Response) bool {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(resp.Header.Get("x-should-retry"))) {
	case "true":
		return true
	case "false":
		return false
	default:
		return RetryableStatusCode(resp.StatusCode)
	}
}

// RetryAfter returns the duration requested by a Retry-After header.
func RetryAfter(header http.Header) time.Duration {
	if header == nil {
		return 0
	}
	if delay := parseRetryAfterMillis(header.Get("Retry-After-Ms")); delay > 0 {
		return delay
	}
	return ParseRetryAfter(header.Get("Retry-After"), time.Now())
}

// ParseRetryAfter parses Retry-After seconds or HTTP-date values relative to now.
func ParseRetryAfter(value string, now time.Time) time.Duration {
	if value == "" {
		return 0
	}
	if delay, ok := parsePositiveDuration(value, time.Second); ok {
		return delay
	}
	if when, err := http.ParseTime(value); err == nil {
		delay := when.Sub(now)
		if delay > 0 {
			return delay
		}
	}
	return 0
}

func parseRetryAfterMillis(value string) time.Duration {
	if value == "" {
		return 0
	}
	delay, ok := parsePositiveDuration(value, time.Millisecond)
	if !ok {
		return 0
	}
	return delay
}

func parsePositiveDuration(value string, unit time.Duration) (time.Duration, bool) {
	if whole, fraction, ok := strings.Cut(value, "."); ok {
		return parseFractionalDuration(whole, fraction, unit)
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return 0, false
		}
	}
	amount, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			return maxDuration, true
		}
		return 0, false
	}
	if amount == 0 {
		return 0, true
	}
	maxAmount := int64(maxDuration / unit)
	if amount > maxAmount {
		return maxDuration, true
	}
	return time.Duration(amount) * unit, true
}

// parseFractionalDuration parses a decimal delay such as "1.5", which
// providers send in Retry-After and Retry-After-Ms headers.
func parseFractionalDuration(whole string, fraction string, unit time.Duration) (time.Duration, bool) {
	if whole == "" && fraction == "" {
		return 0, false
	}
	for _, char := range whole + fraction {
		if char < '0' || char > '9' {
			return 0, false
		}
	}
	amount, err := strconv.ParseFloat(whole+"."+fraction+"0", 64)
	if err != nil {
		return 0, false
	}
	delay := amount * float64(unit)
	if delay >= float64(maxDuration) {
		return maxDuration, true
	}
	return time.Duration(delay), true
}

func retryPolicyFromOptions(opts Options) retryPolicy {
	policy := retryPolicy{
		maxRetries:    DefaultMaxRetries,
		baseDelay:     DefaultRetryBaseDelay,
		maxRetryDelay: DefaultMaxRetryDelay,
	}
	if opts.MaxRetries != nil {
		policy.maxRetries = *opts.MaxRetries
	}
	if opts.MaxRetryDelay != nil {
		policy.maxRetryDelay = *opts.MaxRetryDelay
	}
	return policy
}

func (p retryPolicy) attempts() int {
	if p.maxRetries < 0 {
		return 1
	}
	return p.maxRetries + 1
}

func (p retryPolicy) delay(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		return retryAfter
	}
	delay := p.baseDelay
	for range attempt {
		if delay >= maxRetryBackoff {
			break
		}
		delay *= 2
	}
	delay = min(delay, maxRetryBackoff)
	// Jitter spreads retries from concurrent clients hitting the same limit.
	delay -= time.Duration(rand.Float64() * 0.25 * float64(delay)) //nolint:gosec // Jitter needs no cryptographic randomness.
	if p.maxRetryDelay < delay {
		delay = p.maxRetryDelay
	}
	return delay
}

func (p retryPolicy) retryAfterExceedsCap(retryAfter time.Duration) bool {
	return retryAfter > 0 && retryAfter > p.maxRetryDelay
}

func (p retryPolicy) wait(ctx context.Context, attempt int, retryAfter time.Duration) error {
	delay := p.delay(attempt, retryAfter)
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func runResponseHooks(resp *http.Response, hooks []HTTPResponseHook) error {
	for _, hook := range hooks {
		if hook == nil {
			continue
		}
		if err := hook(resp); err != nil {
			return err
		}
	}
	return nil
}

func retryAfterCapError(resp *http.Response, providerError func(*http.Response) *ProviderError, retryAfter, maxRetryDelay time.Duration) error {
	if providerError == nil {
		return &ProviderError{
			StatusCode:    resp.StatusCode,
			RetryAfter:    retryAfter,
			MaxRetryDelay: maxRetryDelay,
			Err:           ErrRetryAfterExceedsMaxDelay,
		}
	}
	err := providerError(resp)
	if err == nil {
		return ErrRetryAfterExceedsMaxDelay
	}
	err.RetryAfter = retryAfter
	err.MaxRetryDelay = maxRetryDelay
	err.Err = ErrRetryAfterExceedsMaxDelay
	return err
}

func closeRetryBody(body io.ReadCloser) {
	if body == nil {
		return
	}
	_ = body.Close()
}

func isContextError(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		(ctx != nil && ctx.Err() != nil)
}
