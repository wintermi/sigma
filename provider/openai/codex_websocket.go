// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1" // #nosec G505 -- RFC 6455 requires SHA-1 for Sec-WebSocket-Accept.
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/jsonutil"
	"github.com/wintermi/sigma/internal/redact"
	"github.com/wintermi/sigma/internal/sse"
)

const (
	codexWebSocketIdleTTL               = 5 * time.Minute
	codexWebSocketDefaultConnectTimeout = 15 * time.Second
	codexWebSocketMaxFrameBytes         = 16 << 20
	codexWebSocketMaxMessageBytes       = 16 << 20
	codexWebSocketMaxRetainedReadBytes  = 64 << 10
	codexWebSocketConnectionLimitCode   = "websocket_connection_limit_reached"
	codexWebSocketPreviousResponseCode  = "previous_response_not_found"
	webSocketGUID                       = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

	webSocketOpcodeContinuation = 0x0
	webSocketOpcodeText         = 0x1
	webSocketOpcodeClose        = 0x8
	webSocketOpcodePing         = 0x9
	webSocketOpcodePong         = 0xA
)

type codexWebSocketConnection struct {
	conn      net.Conn
	reader    *bufio.Reader
	headerBuf [14]byte
	readBuf   []byte
	stateMu   sync.Mutex
	writeMu   sync.Mutex
	closed    bool
}

type codexWebSocketSessionEntry struct {
	fingerprint  [sha256.Size]byte
	conn         *codexWebSocketConnection
	createdAt    time.Time
	busy         bool
	idleTimer    *time.Timer
	continuation *codexWebSocketContinuation
}

// codexWebSocketMaxAge retires cached connections before the Codex backend's
// 60-minute connection limit closes them mid-request. It leaves 15 minutes
// for a long reasoning response started on the oldest reused connection.
const codexWebSocketMaxAge = 45 * time.Minute

type codexWebSocketContinuation struct {
	lastRequestBody   map[string]any
	lastResponseID    string
	lastResponseItems []any
}

var codexWebSocketRequestIDs = struct {
	sync.Mutex
	milliseconds uint64
	randA        uint16
	randB        uint64
}{}

// CodexResponsesWebSocketStatsSnapshot reports observable behavior from the
// Codex Responses WebSocket session cache.
type CodexResponsesWebSocketStatsSnapshot struct {
	Requests                int
	ConnectionsCreated      int
	ConnectionsReused       int
	CachedContextRequests   int
	FullContextRequests     int
	DeltaContextRequests    int
	LastInputItems          int
	LastDeltaInputItems     int
	LastPreviousResponseID  string
	WebSocketFailures       int
	SSEFallbacks            int
	WebSocketFallbackActive bool
	LastWebSocketError      string
}

type codexWebSocketSessionStateExpiry struct {
	generation uint64
	timer      *time.Timer
}

var codexWebSocketSessions = struct {
	sync.Mutex
	entries       map[string]map[string]*codexWebSocketSessionEntry
	fallbackState map[string]bool
	stats         map[string]*CodexResponsesWebSocketStatsSnapshot
	stateExpiry   map[string]*codexWebSocketSessionStateExpiry
	nextExpiry    uint64
}{
	entries:       make(map[string]map[string]*codexWebSocketSessionEntry),
	fallbackState: make(map[string]bool),
	stats:         make(map[string]*CodexResponsesWebSocketStatsSnapshot),
	stateExpiry:   make(map[string]*codexWebSocketSessionStateExpiry),
}

func init() {
	sigma.RegisterSessionResourceCleanup(func(sessionID string) error {
		if sessionID == "" {
			CloseCodexResponsesWebSocketSessions()
			return nil
		}
		CloseCodexResponsesWebSocketSession(sessionID)
		return nil
	})
}

// CloseCodexResponsesWebSocketSession closes and forgets all cached Codex
// WebSocket connections and recorded state for a session.
func CloseCodexResponsesWebSocketSession(sessionID string) {
	codexWebSocketSessions.Lock()
	accountEntries := codexWebSocketSessions.entries[sessionID]
	delete(codexWebSocketSessions.entries, sessionID)
	clearCodexWebSocketSessionStateLocked(sessionID)
	codexWebSocketSessions.Unlock()
	for _, entry := range accountEntries {
		closeCodexWebSocketEntry(entry)
	}
}

// CloseCodexResponsesWebSocketSessions closes all cached Codex WebSocket
// sessions and clears their recorded state.
func CloseCodexResponsesWebSocketSessions() {
	codexWebSocketSessions.Lock()
	entries := make([]*codexWebSocketSessionEntry, 0, len(codexWebSocketSessions.entries))
	for _, accountEntries := range codexWebSocketSessions.entries {
		for _, entry := range accountEntries {
			entries = append(entries, entry)
		}
	}
	codexWebSocketSessions.entries = make(map[string]map[string]*codexWebSocketSessionEntry)
	codexWebSocketSessions.fallbackState = make(map[string]bool)
	codexWebSocketSessions.stats = make(map[string]*CodexResponsesWebSocketStatsSnapshot)
	for _, expiry := range codexWebSocketSessions.stateExpiry {
		expiry.timer.Stop()
	}
	codexWebSocketSessions.stateExpiry = make(map[string]*codexWebSocketSessionStateExpiry)
	codexWebSocketSessions.Unlock()
	for _, entry := range entries {
		closeCodexWebSocketEntry(entry)
	}
}

// CodexResponsesWebSocketStats returns a copy of the recorded WebSocket stats
// for sessionID.
func CodexResponsesWebSocketStats(sessionID string) (CodexResponsesWebSocketStatsSnapshot, bool) {
	if sessionID == "" {
		return CodexResponsesWebSocketStatsSnapshot{}, false
	}
	codexWebSocketSessions.Lock()
	stats := codexWebSocketSessions.stats[sessionID]
	if stats == nil {
		codexWebSocketSessions.Unlock()
		return CodexResponsesWebSocketStatsSnapshot{}, false
	}
	out := *stats
	out.WebSocketFallbackActive = codexWebSocketSessions.fallbackState[sessionID]
	codexWebSocketSessions.Unlock()
	return out, true
}

// ResetCodexResponsesWebSocketStats clears recorded WebSocket stats for
// sessionID without closing cached sessions or changing fallback state.
func ResetCodexResponsesWebSocketStats(sessionID string) {
	if sessionID == "" {
		return
	}
	codexWebSocketSessions.Lock()
	delete(codexWebSocketSessions.stats, sessionID)
	codexWebSocketSessions.Unlock()
}

// ResetCodexResponsesWebSocketStatsAll clears all recorded WebSocket stats
// without closing cached sessions or changing fallback state.
func ResetCodexResponsesWebSocketStatsAll() {
	codexWebSocketSessions.Lock()
	codexWebSocketSessions.stats = make(map[string]*CodexResponsesWebSocketStatsSnapshot)
	codexWebSocketSessions.Unlock()
}

func (p *CodexResponsesProvider) runWebSocket(ctx context.Context, writer sigma.StreamWriter, model sigma.Model, req sigma.Request, opts sigma.Options, final sigma.AssistantMessage) {
	if codexWebSocketFallbackActive(opts.SessionID) {
		p.runSSE(ctx, writer, model, req, opts, final)
		return
	}

	retriedConnectionLimit := false
	retriedMissingContinuation := false
	retriedReusedConnection := false
	for {
		parser, err := p.processWebSocket(ctx, writer, model, req, opts)
		if err == nil {
			_ = writer.Done(ctx, parser.finalize(ctx))
			return
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			final.StopReason = sigma.StopReasonAborted
			_ = writer.Error(ctx, contextError(ctx, err), final)
			return
		}
		if (parser == nil || !parser.started) &&
			codexWebSocketPreviousResponseNotFound(err) && !retriedMissingContinuation {
			retriedMissingContinuation = true
			continue
		}
		if (parser == nil || !parser.started) && codexWebSocketConnectionLimitReached(err) && !retriedConnectionLimit {
			retriedConnectionLimit = true
			continue
		}
		// A cached connection the server closed while it was idle is only
		// noticed when a request uses it, so one retry on a new connection
		// comes before falling back to SSE.
		if (parser == nil || !parser.started) && reusedCodexWebSocketFailed(err) && !retriedReusedConnection {
			retriedReusedConnection = true
			continue
		}
		// A connection limit or missing continuation that survives its single
		// retry is tied to the WebSocket session, so SSE can still recover.
		transportFailure := isCodexWebSocketTransportError(err) || codexWebSocketConnectionLimitReached(err) ||
			codexWebSocketPreviousResponseNotFound(err)
		if transportFailure {
			recordCodexWebSocketFailure(opts.SessionID, err)
		}
		if transportFailure && (parser == nil || !parser.started) {
			recordCodexWebSocketFallback(opts.SessionID)
			p.runSSE(ctx, writer, model, req, opts, final)
			return
		}
		if parser != nil && parser.started {
			final = parser.finalize(ctx)
		}
		var providerErr *sigma.ProviderError
		if errors.As(err, &providerErr) {
			final.Diagnostics = []sigma.Diagnostic{providerErr.Diagnostic()}
		}
		final.StopReason = sigma.StopReasonError
		_ = writer.Error(ctx, err, final)
		return
	}
}

// codexWebSocketTransportError marks a WebSocket connection failure. Only these
// justify resending a request over SSE; API, authentication, and payload errors
// would fail the same way. reused marks a failure on a cached connection.
type codexWebSocketTransportError struct {
	err    error
	reused bool
}

func (e codexWebSocketTransportError) Error() string { return e.err.Error() }

func (e codexWebSocketTransportError) Unwrap() error { return e.err }

func isCodexWebSocketTransportError(err error) bool {
	var transportErr codexWebSocketTransportError
	return errors.As(err, &transportErr)
}

func reusedCodexWebSocketFailed(err error) bool {
	var transportErr codexWebSocketTransportError
	return errors.As(err, &transportErr) && transportErr.reused
}

func codexWebSocketConnectionLimitReached(err error) bool {
	var providerErr *sigma.ProviderError
	return errors.As(err, &providerErr) && providerErr.ProviderCode == codexWebSocketConnectionLimitCode
}

func codexWebSocketPreviousResponseNotFound(err error) bool {
	var providerErr *sigma.ProviderError
	return errors.As(err, &providerErr) && providerErr.ProviderCode == codexWebSocketPreviousResponseCode
}

func (p *CodexResponsesProvider) runSSE(ctx context.Context, writer sigma.StreamWriter, model sigma.Model, req sigma.Request, opts sigma.Options, final sigma.AssistantMessage) {
	sseOpts := opts
	sseOpts.Transport = sigma.TransportSSE
	resp, err := p.do(ctx, model, req, sseOpts)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			final.StopReason = sigma.StopReasonAborted
			_ = writer.Error(ctx, contextError(ctx, err), final)
			return
		}
		_ = writer.Error(ctx, err, final)
		return
	}
	defer resp.Body.Close()
	body := sse.CloseOnContextDone(ctx, resp.Body)
	defer body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		providerErr := codexResponsesResponseError(resp, model)
		final.StopReason = sigma.StopReasonError
		final.Diagnostics = []sigma.Diagnostic{providerErr.Diagnostic()}
		_ = writer.Error(ctx, providerErr, final)
		return
	}

	streamOptions, err := codexResponsesStreamOptions(model, req, opts)
	if err != nil {
		_ = writer.Error(ctx, err, final)
		return
	}
	final, err = parseResponsesStream(ctx, body, writer, model, streamOptions)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			final.StopReason = sigma.StopReasonAborted
			_ = writer.Error(ctx, contextError(ctx, err), final)
			return
		}
		final.StopReason = sigma.StopReasonError
		_ = writer.Error(ctx, err, final)
		return
	}
	_ = writer.Done(ctx, final)
}

func (p *CodexResponsesProvider) processWebSocket(ctx context.Context, writer sigma.StreamWriter, model sigma.Model, req sigma.Request, opts sigma.Options) (*responsesStreamParser, error) {
	opts, credential, hasCredential, err := p.resolveRequestAuth(ctx, model, opts)
	if err != nil {
		return nil, err
	}
	body, replay, err := p.requestBodyWithReplay(model, req, opts)
	if err != nil {
		return nil, err
	}
	requestBody, err := decodeCodexWebSocketBody(body)
	if err != nil {
		return nil, err
	}
	endpoint, err := p.endpoint(model, opts)
	if err != nil {
		return nil, err
	}
	wsURL, err := codexWebSocketURL(endpoint)
	if err != nil {
		return nil, err
	}
	requestID, err := codexWebSocketRequestID(opts.SessionID)
	if err != nil {
		return nil, err
	}
	headers, accountID, err := p.codexWebSocketHeaders(ctx, model, opts, requestID, credential, hasCredential)
	if err != nil {
		return nil, err
	}
	acquired, err := acquireCodexWebSocket(ctx, wsURL, headers, opts.SessionID, accountID, codexWebSocketConnectTimeout(opts), codexWebSocketFingerprint(model.Provider, wsURL, headers))
	if err != nil {
		return nil, codexWebSocketTransportError{err: err}
	}
	keepConnection := false
	defer func() { acquired.release(keepConnection) }()
	streamOptions, err := codexResponsesStreamOptions(model, req, opts)
	if err != nil {
		return nil, err
	}
	parser := newResponsesStreamParser(writer, model, streamOptions)

	sendBody := requestBody
	if acquired.entry != nil {
		sendBody = cachedCodexWebSocketRequestBody(acquired.entry, requestBody)
	}
	recordCodexWebSocketRequest(opts.SessionID, acquired.reused, sendBody, acquired.entry != nil)
	wireBody := make(map[string]any, len(sendBody)+1)
	wireBody[providerToolOptionTypeKey] = "response.create"
	for key, value := range sendBody {
		wireBody[key] = value
	}
	wireData, err := json.Marshal(wireBody)
	if err != nil {
		return parser, fmt.Errorf("openai codex responses: encode websocket request: %w", err)
	}
	if err := sigma.RunTextPayloadDebugHooks(ctx, opts, model.Provider, sigma.APIOpenAICodexResponses, model.ID, wireData, headers); err != nil {
		return parser, err
	}
	// Register a single cancellation hook for the full write+read exchange
	// rather than registering and unregistering per WebSocket frame.
	stopCancel := context.AfterFunc(ctx, acquired.conn.Close)
	defer stopCancel()
	if err := acquired.conn.writeFrame(ctx, webSocketOpcodeText, wireData, false); err != nil {
		return parser, codexWebSocketTransportError{err: err, reused: acquired.reused}
	}
	for {
		message, err := acquired.conn.readTextBytes(ctx, codexWebSocketMaxMessageBytes, false)
		if err != nil {
			return parser, codexWebSocketTransportError{err: err, reused: acquired.reused}
		}
		completed, err := parser.handleEventBytes(ctx, "", message)
		if err != nil {
			return parser, err
		}
		if completed {
			break
		}
	}
	final := parser.finalize(ctx)
	if acquired.entry != nil && parser.responseID != "" {
		acquired.entry.continuation = nil
		if items, ok := decodedJSONItems(codexResponsesAssistantInputItems(model, final, replay, streamOptions.grammarToolInputProperties)); ok {
			acquired.entry.continuation = &codexWebSocketContinuation{
				lastRequestBody:   requestBody,
				lastResponseID:    parser.responseID,
				lastResponseItems: items,
			}
		}
		keepConnection = true
	}
	return parser, nil
}

type acquiredCodexWebSocket struct {
	conn    *codexWebSocketConnection
	entry   *codexWebSocketSessionEntry
	reused  bool
	release func(keep bool)
}

// codexWebSocketFingerprint binds continuation state to the effective route and
// authentication without retaining another copy of credential-bearing headers.
func codexWebSocketFingerprint(provider sigma.ProviderID, endpoint string, headers http.Header) [sha256.Size]byte {
	hasher := sha256.New()
	var lenBuf [8]byte
	writePart := func(value string) {
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(value)))
		_, _ = hasher.Write(lenBuf[:])
		_, _ = io.WriteString(hasher, value)
	}
	writePart(string(provider))
	writePart(endpoint)
	if len(headers) > 0 {
		keys := make([]string, 0, len(headers))
		for key := range headers {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(keys)))
		_, _ = hasher.Write(lenBuf[:])
		for _, key := range keys {
			writePart(key)
			values := headers[key]
			binary.BigEndian.PutUint64(lenBuf[:], uint64(len(values)))
			_, _ = hasher.Write(lenBuf[:])
			for _, value := range values {
				writePart(value)
			}
		}
	}
	var sum [sha256.Size]byte
	hasher.Sum(sum[:0])
	return sum
}

func acquireCodexWebSocket(ctx context.Context, wsURL string, headers http.Header, sessionID string, accountID string, connectTimeout time.Duration, fingerprint [sha256.Size]byte) (*acquiredCodexWebSocket, error) {
	if sessionID == "" {
		conn, err := dialCodexWebSocket(ctx, wsURL, headers, connectTimeout)
		if err != nil {
			return nil, err
		}
		return &acquiredCodexWebSocket{
			conn: conn,
			release: func(bool) {
				conn.Close()
			},
		}, nil
	}

	codexWebSocketSessions.Lock()
	accountEntries := codexWebSocketSessions.entries[sessionID]
	if entry := accountEntries[accountID]; entry != nil {
		if entry.idleTimer != nil {
			entry.idleTimer.Stop()
			entry.idleTimer = nil
		}
		if !entry.busy && entry.conn.IsOpen() && entry.fingerprint == fingerprint && time.Since(entry.createdAt) < codexWebSocketMaxAge {
			entry.busy = true
			cancelCodexWebSocketSessionStateExpiryLocked(sessionID)
			codexWebSocketSessions.Unlock()
			return &acquiredCodexWebSocket{
				conn:   entry.conn,
				entry:  entry,
				reused: true,
				release: func(keep bool) {
					releaseCodexWebSocketSession(sessionID, accountID, entry, keep)
				},
			}, nil
		}
		if !entry.busy {
			deleteCodexWebSocketSessionEntryLocked(sessionID, accountID, entry)
			codexWebSocketSessions.Unlock()
			closeCodexWebSocketEntry(entry)
			return acquireCodexWebSocket(ctx, wsURL, headers, sessionID, accountID, connectTimeout, fingerprint)
		}
		codexWebSocketSessions.Unlock()
		conn, err := dialCodexWebSocket(ctx, wsURL, headers, connectTimeout)
		if err != nil {
			return nil, err
		}
		return &acquiredCodexWebSocket{
			conn: conn,
			release: func(bool) {
				conn.Close()
			},
		}, nil
	}
	codexWebSocketSessions.Unlock()

	conn, err := dialCodexWebSocket(ctx, wsURL, headers, connectTimeout)
	if err != nil {
		return nil, err
	}
	entry := &codexWebSocketSessionEntry{conn: conn, busy: true, fingerprint: fingerprint, createdAt: time.Now()}
	codexWebSocketSessions.Lock()
	accountEntries = codexWebSocketSessions.entries[sessionID]
	if accountEntries == nil {
		accountEntries = make(map[string]*codexWebSocketSessionEntry)
		codexWebSocketSessions.entries[sessionID] = accountEntries
	}
	if accountEntries[accountID] != nil {
		codexWebSocketSessions.Unlock()
		return &acquiredCodexWebSocket{conn: conn, release: func(bool) { conn.Close() }}, nil
	}
	accountEntries[accountID] = entry
	cancelCodexWebSocketSessionStateExpiryLocked(sessionID)
	codexWebSocketSessions.Unlock()
	return &acquiredCodexWebSocket{
		conn:  conn,
		entry: entry,
		release: func(keep bool) {
			releaseCodexWebSocketSession(sessionID, accountID, entry, keep)
		},
	}, nil
}

func releaseCodexWebSocketSession(sessionID string, accountID string, entry *codexWebSocketSessionEntry, keep bool) {
	codexWebSocketSessions.Lock()
	defer codexWebSocketSessions.Unlock()
	current := codexWebSocketSessions.entries[sessionID][accountID]
	if current != entry {
		return
	}
	if !keep || !entry.conn.IsOpen() {
		deleteCodexWebSocketSessionEntryLocked(sessionID, accountID, entry)
		closeCodexWebSocketEntryLocked(entry)
		return
	}
	entry.busy = false
	entry.idleTimer = time.AfterFunc(codexWebSocketIdleTTL, func() {
		codexWebSocketSessions.Lock()
		if codexWebSocketSessions.entries[sessionID][accountID] == entry && !entry.busy {
			deleteCodexWebSocketSessionEntryLocked(sessionID, accountID, entry)
			closeCodexWebSocketEntryLocked(entry)
		}
		codexWebSocketSessions.Unlock()
	})
}

func deleteCodexWebSocketSessionEntryLocked(sessionID string, accountID string, entry *codexWebSocketSessionEntry) {
	accountEntries := codexWebSocketSessions.entries[sessionID]
	if accountEntries[accountID] != entry {
		return
	}
	delete(accountEntries, accountID)
	if len(accountEntries) == 0 {
		delete(codexWebSocketSessions.entries, sessionID)
		scheduleCodexWebSocketSessionStateExpiryLocked(sessionID)
	}
}

func closeCodexWebSocketEntry(entry *codexWebSocketSessionEntry) {
	if entry == nil {
		return
	}
	codexWebSocketSessions.Lock()
	closeCodexWebSocketEntryLocked(entry)
	codexWebSocketSessions.Unlock()
}

func closeCodexWebSocketEntryLocked(entry *codexWebSocketSessionEntry) {
	if entry.idleTimer != nil {
		entry.idleTimer.Stop()
		entry.idleTimer = nil
	}
	entry.busy = false
	entry.conn.Close()
}

func codexWebSocketFallbackActive(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	codexWebSocketSessions.Lock()
	active := codexWebSocketSessions.fallbackState[sessionID]
	if active {
		scheduleCodexWebSocketSessionStateExpiryLocked(sessionID)
	}
	codexWebSocketSessions.Unlock()
	return active
}

func recordCodexWebSocketFallback(sessionID string) {
	if sessionID == "" {
		return
	}
	codexWebSocketSessions.Lock()
	codexWebSocketSessions.fallbackState[sessionID] = true
	stats := getCodexWebSocketStatsLocked(sessionID)
	stats.SSEFallbacks++
	stats.WebSocketFallbackActive = true
	scheduleCodexWebSocketSessionStateExpiryLocked(sessionID)
	codexWebSocketSessions.Unlock()
}

func recordCodexWebSocketFailure(sessionID string, err error) {
	if sessionID == "" {
		return
	}
	codexWebSocketSessions.Lock()
	stats := getCodexWebSocketStatsLocked(sessionID)
	stats.WebSocketFailures++
	stats.LastWebSocketError = redact.Preview(err.Error(), 2048)
	stats.WebSocketFallbackActive = codexWebSocketSessions.fallbackState[sessionID]
	scheduleCodexWebSocketSessionStateExpiryLocked(sessionID)
	codexWebSocketSessions.Unlock()
}

func recordCodexWebSocketRequest(sessionID string, reused bool, body map[string]any, cachedContext bool) {
	if sessionID == "" {
		return
	}
	codexWebSocketSessions.Lock()
	stats := getCodexWebSocketStatsLocked(sessionID)
	stats.Requests++
	if reused {
		stats.ConnectionsReused++
	} else {
		stats.ConnectionsCreated++
	}
	if cachedContext {
		stats.CachedContextRequests++
	}
	stats.LastInputItems = lenAnySlice(body["input"])
	if previousResponseID, _ := body["previous_response_id"].(string); previousResponseID != "" {
		stats.DeltaContextRequests++
		stats.LastDeltaInputItems = lenAnySlice(body["input"])
		stats.LastPreviousResponseID = previousResponseID
	} else {
		stats.FullContextRequests++
		stats.LastDeltaInputItems = 0
		stats.LastPreviousResponseID = ""
	}
	stats.WebSocketFallbackActive = codexWebSocketSessions.fallbackState[sessionID]
	scheduleCodexWebSocketSessionStateExpiryLocked(sessionID)
	codexWebSocketSessions.Unlock()
}

func getCodexWebSocketStatsLocked(sessionID string) *CodexResponsesWebSocketStatsSnapshot {
	stats := codexWebSocketSessions.stats[sessionID]
	if stats == nil {
		stats = &CodexResponsesWebSocketStatsSnapshot{}
		codexWebSocketSessions.stats[sessionID] = stats
	}
	return stats
}

func scheduleCodexWebSocketSessionStateExpiryLocked(sessionID string) {
	if sessionID == "" {
		return
	}
	if len(codexWebSocketSessions.entries[sessionID]) > 0 {
		cancelCodexWebSocketSessionStateExpiryLocked(sessionID)
		return
	}
	if codexWebSocketSessions.stats[sessionID] == nil && !codexWebSocketSessions.fallbackState[sessionID] {
		cancelCodexWebSocketSessionStateExpiryLocked(sessionID)
		return
	}
	if expiry := codexWebSocketSessions.stateExpiry[sessionID]; expiry != nil {
		expiry.timer.Stop()
	}
	codexWebSocketSessions.nextExpiry++
	generation := codexWebSocketSessions.nextExpiry
	expiry := &codexWebSocketSessionStateExpiry{generation: generation}
	expiry.timer = time.AfterFunc(codexWebSocketIdleTTL, func() {
		expireCodexWebSocketSessionState(sessionID, generation)
	})
	codexWebSocketSessions.stateExpiry[sessionID] = expiry
}

func cancelCodexWebSocketSessionStateExpiryLocked(sessionID string) {
	expiry := codexWebSocketSessions.stateExpiry[sessionID]
	if expiry == nil {
		return
	}
	expiry.timer.Stop()
	delete(codexWebSocketSessions.stateExpiry, sessionID)
}

func clearCodexWebSocketSessionStateLocked(sessionID string) {
	cancelCodexWebSocketSessionStateExpiryLocked(sessionID)
	delete(codexWebSocketSessions.fallbackState, sessionID)
	delete(codexWebSocketSessions.stats, sessionID)
}

func expireCodexWebSocketSessionState(sessionID string, generation uint64) {
	codexWebSocketSessions.Lock()
	defer codexWebSocketSessions.Unlock()

	expiry := codexWebSocketSessions.stateExpiry[sessionID]
	if expiry == nil || expiry.generation != generation || len(codexWebSocketSessions.entries[sessionID]) > 0 {
		return
	}
	delete(codexWebSocketSessions.stateExpiry, sessionID)
	delete(codexWebSocketSessions.fallbackState, sessionID)
	delete(codexWebSocketSessions.stats, sessionID)
}

func cachedCodexWebSocketRequestBody(entry *codexWebSocketSessionEntry, body map[string]any) map[string]any {
	if entry.continuation == nil {
		return body
	}
	delta, ok := codexWebSocketInputDelta(body, entry.continuation)
	if !ok || entry.continuation.lastResponseID == "" {
		entry.continuation = nil
		return body
	}
	// The input is replaced by the delta, so only the other fields are copied;
	// copying the input first would copy the whole history every turn.
	cached := make(map[string]any, len(body)+1)
	for key, value := range body {
		if key != "input" {
			cached[key] = cloneJSONValue(value)
		}
	}
	cached["previous_response_id"] = entry.continuation.lastResponseID
	cached["input"] = delta
	return cached
}

func codexWebSocketInputDelta(body map[string]any, continuation *codexWebSocketContinuation) ([]any, bool) {
	if !decodedJSONEqual(codexRequestWithoutInput(body), codexRequestWithoutInput(continuation.lastRequestBody)) {
		return nil, false
	}
	current, ok := anySlice(body["input"])
	if !ok {
		return nil, false
	}
	last, ok := anySlice(continuation.lastRequestBody["input"])
	if !ok {
		return nil, false
	}
	baselineLen := len(last) + len(continuation.lastResponseItems)
	if len(current) < baselineLen {
		return nil, false
	}
	if !decodedJSONEqual(current[:len(last)], last) || !decodedJSONEqual(current[len(last):baselineLen], continuation.lastResponseItems) {
		return nil, false
	}
	return current[baselineLen:], true
}

// codexRequestWithoutInput returns the request fields that must match for a
// continuation. It shares their values with body, as it is only compared.
// max_output_tokens may differ: OpenAI applies a changed limit to the
// continued response.
func codexRequestWithoutInput(body map[string]any) map[string]any {
	fields := make(map[string]any, len(body))
	for key, value := range body {
		if key != "input" && key != "previous_response_id" && key != "max_output_tokens" {
			fields[key] = value
		}
	}
	return fields
}

// codexResponsesAssistantInputItems returns the input items the next request
// replays for final, which follows the history replay in that request.
func codexResponsesAssistantInputItems(model sigma.Model, final sigma.AssistantMessage, replay responsesReplay, grammarToolInputProperties map[string]string) []any {
	message := sigma.Message{
		Role:       sigma.RoleAssistant,
		Content:    final.Content,
		Provider:   final.Provider,
		API:        model.API,
		Model:      final.Model,
		StopReason: final.StopReason,
	}
	// Replay IDs are allocated across the whole history, as the next request
	// allocates them, so an ID an earlier message holds is not reused.
	ids := newResponsesIDs(append(slices.Clip(replay.messages), message))
	items, err := responsesAssistantItems(model, message, len(replay.messages), ids, nil, grammarToolInputProperties, responsesStorage{})
	if err != nil {
		return nil
	}
	out := make([]any, 0, len(items))
	for _, item := range items {
		if item["type"] == "function_call_output" {
			continue
		}
		out = append(out, item)
	}
	return out
}

func (p *CodexResponsesProvider) codexWebSocketHeaders(ctx context.Context, model sigma.Model, opts sigma.Options, requestID string, credential sigma.Credential, hasCredential bool) (http.Header, string, error) {
	endpoint, err := p.endpoint(model, opts)
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("OpenAI-Beta", codexResponsesWebSocketBeta)
	req.Header.Set("originator", "sigma")
	req.Header.Set("User-Agent", "sigma/openai-codex-responses")
	if err := p.addAuthHeader(ctx, req, model, opts, credential, hasCredential); err != nil {
		return nil, "", err
	}
	accountID := req.Header.Get("chatgpt-account-id")
	p.addProviderHeaders(req, model.Provider, opts)
	req.Header.Set("session-id", requestID)
	req.Header.Set("x-client-request-id", requestID)
	for key, value := range p.base.headers {
		req.Header.Set(key, value)
	}
	addOpenAICompatibleModelHeaders(req, model)
	for key, value := range opts.Headers {
		req.Header.Set(key, value)
	}
	sigma.ApplySuppressedHeaders(req.Header, opts)
	return req.Header, accountID, nil
}

func codexWebSocketRequestID(sessionID string) (string, error) {
	if sessionID = clampOpenAIPromptCacheKey(sessionID); sessionID != "" {
		return sessionID, nil
	}

	now := time.Now().UnixMilli()
	if now < 0 {
		return "", fmt.Errorf("openai codex responses: invalid websocket request timestamp %d", now)
	}
	milliseconds := uint64(now)
	codexWebSocketRequestIDs.Lock()
	defer codexWebSocketRequestIDs.Unlock()
	if milliseconds > codexWebSocketRequestIDs.milliseconds {
		var random [10]byte
		if _, err := rand.Read(random[:]); err != nil {
			return "", fmt.Errorf("openai codex responses: generate websocket request id: %w", err)
		}
		codexWebSocketRequestIDs.milliseconds = milliseconds
		codexWebSocketRequestIDs.randA = uint16(random[0]&0x0f)<<8 | uint16(random[1])
		codexWebSocketRequestIDs.randB = binary.BigEndian.Uint64(random[2:]) & ((uint64(1) << 62) - 1)
	} else {
		incrementCodexWebSocketRequestID()
	}

	return formatCodexWebSocketRequestID(
		codexWebSocketRequestIDs.milliseconds,
		codexWebSocketRequestIDs.randA,
		codexWebSocketRequestIDs.randB,
	), nil
}

func incrementCodexWebSocketRequestID() {
	const maxRandA = (1 << 12) - 1
	const maxRandB = (uint64(1) << 62) - 1
	if codexWebSocketRequestIDs.randB < maxRandB {
		codexWebSocketRequestIDs.randB++
		return
	}
	codexWebSocketRequestIDs.randB = 0
	if codexWebSocketRequestIDs.randA < maxRandA {
		codexWebSocketRequestIDs.randA++
		return
	}
	codexWebSocketRequestIDs.milliseconds++
	codexWebSocketRequestIDs.randA = 0
}

func formatCodexWebSocketRequestID(milliseconds uint64, randA uint16, randB uint64) string {
	var value [16]byte
	binary.BigEndian.PutUint64(value[:8], milliseconds<<16|uint64(0x7000)|uint64(randA))
	binary.BigEndian.PutUint64(value[8:], uint64(0x8000000000000000)|randB)
	encoded := hex.EncodeToString(value[:])
	return encoded[:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:]
}

func dialCodexWebSocket(ctx context.Context, rawURL string, headers http.Header, connectTimeout time.Duration) (*codexWebSocketConnection, error) {
	connectCtx, cancel := codexWebSocketConnectContext(ctx, connectTimeout)
	defer cancel()

	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("openai codex responses: websocket URL: %w", err)
	}
	if parsed.Scheme != "wss" && parsed.Scheme != "ws" {
		return nil, fmt.Errorf("openai codex responses: unsupported websocket scheme %q", parsed.Scheme)
	}
	host := codexWebSocketHostPort(parsed)
	conn, err := dialCodexWebSocketConn(connectCtx, parsed, host)
	if err != nil {
		return nil, codexWebSocketConnectError(ctx, connectCtx, connectTimeout, err)
	}
	clearDeadline := codexWebSocketConnDeadline(connectCtx, conn)
	defer clearDeadline()

	if parsed.Scheme == "wss" {
		tlsConn := tls.Client(conn, &tls.Config{
			ServerName: parsed.Hostname(),
			MinVersion: tls.VersionTLS12,
		})
		if err := tlsConn.HandshakeContext(connectCtx); err != nil {
			_ = conn.Close()
			err = fmt.Errorf("openai codex responses: websocket tls handshake: %w", err)
			return nil, codexWebSocketConnectError(ctx, connectCtx, connectTimeout, err)
		}
		conn = tlsConn
	}
	ws := &codexWebSocketConnection{conn: conn, reader: bufio.NewReader(conn)}
	if err := ws.handshake(connectCtx, parsed, headers); err != nil {
		ws.Close()
		return nil, codexWebSocketConnectError(ctx, connectCtx, connectTimeout, err)
	}
	return ws, nil
}

func codexWebSocketConnectTimeout(opts sigma.Options) time.Duration {
	if opts.OpenAIOptions == nil || opts.OpenAIOptions.CodexWebSocketConnectTimeout == nil {
		return codexWebSocketDefaultConnectTimeout
	}
	return *opts.OpenAIOptions.CodexWebSocketConnectTimeout
}

func codexWebSocketConnectContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout == 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}

func codexWebSocketConnectError(parent context.Context, connectCtx context.Context, timeout time.Duration, err error) error {
	var netErr net.Error
	if timeout > 0 && parent.Err() == nil && (connectCtx.Err() != nil || errors.As(err, &netErr) && netErr.Timeout()) {
		return fmt.Errorf("openai codex responses: websocket connect timeout after %s", timeout)
	}
	return err
}

func codexWebSocketConnDeadline(ctx context.Context, conn net.Conn) func() {
	deadline, ok := ctx.Deadline()
	if !ok {
		return func() {}
	}
	_ = conn.SetDeadline(deadline)
	return func() {
		_ = conn.SetDeadline(time.Time{})
	}
}

func dialCodexWebSocketConn(ctx context.Context, parsed *url.URL, host string) (net.Conn, error) {
	proxyURL, err := codexWebSocketProxyURL(parsed)
	if err != nil {
		return nil, fmt.Errorf("openai codex responses: websocket proxy: %w", err)
	}
	if proxyURL != nil {
		return dialCodexWebSocketProxy(ctx, proxyURL, host)
	}
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, fmt.Errorf("openai codex responses: websocket dial: %w", err)
	}
	return conn, nil
}

func dialCodexWebSocketProxy(ctx context.Context, proxyURL *url.URL, targetHost string) (net.Conn, error) {
	proxyHost := codexProxyHostPort(proxyURL)
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(ctx, "tcp", proxyHost)
	if err != nil {
		return nil, fmt.Errorf("openai codex responses: websocket proxy dial: %w", err)
	}
	clearDeadline := codexWebSocketConnDeadline(ctx, conn)
	defer clearDeadline()

	if proxyURL.Scheme == "https" {
		tlsConn := tls.Client(conn, &tls.Config{
			ServerName: proxyURL.Hostname(),
			MinVersion: tls.VersionTLS12,
		})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("openai codex responses: websocket proxy tls handshake: %w", err)
		}
		conn = tlsConn
	}
	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Scheme: "http", Host: targetHost},
		Host:   targetHost,
		Header: make(http.Header),
	}
	if proxyURL.User != nil {
		password, _ := proxyURL.User.Password()
		token := base64.StdEncoding.EncodeToString([]byte(proxyURL.User.Username() + ":" + password))
		req.Header.Set("Proxy-Authorization", "Basic "+token)
	}
	if err := req.Write(conn); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("openai codex responses: websocket proxy connect request: %w", err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("openai codex responses: websocket proxy connect response: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = conn.Close()
		return nil, fmt.Errorf("openai codex responses: websocket proxy connect status %d: %s", resp.StatusCode, redact.Preview(strings.TrimSpace(string(body)), 2048))
	}
	return conn, nil
}

func codexWebSocketProxyURL(parsed *url.URL) (*url.URL, error) {
	target := codexWebSocketProxyTarget(parsed)
	if !codexShouldProxy(target) {
		return nil, nil
	}
	proxy := codexProxyEnv(strings.ToUpper(target.Scheme)+"_PROXY", strings.ToLower(target.Scheme)+"_proxy")
	if proxy == "" {
		proxy = codexProxyEnv("ALL_PROXY", "all_proxy")
	}
	if proxy == "" {
		return nil, nil
	}
	if !strings.Contains(proxy, "://") {
		proxy = "http://" + proxy
	}
	// The proxy URL can carry a password, and url.Parse errors quote it, so
	// neither appears in the error.
	proxyURL, err := url.Parse(proxy)
	if err != nil {
		return nil, errors.New("invalid proxy URL: it cannot be parsed")
	}
	if proxyURL.Scheme == "" || proxyURL.Host == "" {
		return nil, errors.New("invalid proxy URL: missing scheme or host")
	}
	if proxyURL.Scheme != "http" && proxyURL.Scheme != "https" {
		return nil, fmt.Errorf("unsupported proxy protocol %q", proxyURL.Scheme)
	}
	return proxyURL, nil
}

func codexWebSocketProxyTarget(parsed *url.URL) *url.URL {
	target := *parsed
	if target.Scheme == "wss" {
		target.Scheme = "https"
	} else {
		target.Scheme = "http"
	}
	return &target
}

func codexShouldProxy(target *url.URL) bool {
	noProxy := strings.ToLower(codexProxyEnv("NO_PROXY", "no_proxy"))
	if noProxy == "" {
		return true
	}
	if strings.TrimSpace(noProxy) == "*" {
		return false
	}
	host := strings.ToLower(target.Hostname())
	port := codexURLPort(target)
	for _, token := range strings.FieldsFunc(noProxy, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' }) {
		if codexNoProxyMatch(host, port, strings.TrimSpace(token)) {
			return false
		}
	}
	return true
}

func codexNoProxyMatch(host, port, token string) bool {
	token = strings.ToLower(strings.TrimSpace(token))
	if token == "*" {
		return true
	}
	tokenHost, tokenPort := codexSplitNoProxyToken(token)
	if tokenHost == "" || tokenPort != "" && tokenPort != port {
		return false
	}
	if address, err := netip.ParseAddr(tokenHost); err == nil {
		target, err := netip.ParseAddr(host)
		return err == nil && target == address
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	if strings.HasPrefix(tokenHost, "*.") {
		tokenHost = strings.TrimPrefix(tokenHost, "*.")
	} else {
		tokenHost = strings.TrimPrefix(tokenHost, ".")
	}
	if !codexNoProxyDomain(tokenHost) {
		return false
	}
	host = strings.ToLower(host)
	return host == tokenHost || strings.HasSuffix(host, "."+tokenHost)
}

func codexSplitNoProxyToken(token string) (string, string) {
	if address, err := netip.ParseAddr(token); err == nil {
		return address.String(), ""
	}
	if strings.HasPrefix(token, "[") && strings.HasSuffix(token, "]") {
		if address, err := netip.ParseAddr(token[1 : len(token)-1]); err == nil && address.Is6() {
			return address.String(), ""
		}
		return "", ""
	}
	if !strings.ContainsAny(token, ":[]") {
		return token, ""
	}
	host, port, err := net.SplitHostPort(token)
	if err != nil {
		return "", ""
	}
	if strings.HasPrefix(token, "[") {
		if address, err := netip.ParseAddr(host); err != nil || !address.Is6() {
			return "", ""
		}
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return "", ""
	}
	return host, port
}

func codexNoProxyDomain(domain string) bool {
	for _, label := range strings.Split(domain, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			switch {
			case char >= 'a' && char <= 'z', char >= '0' && char <= '9', char == '-':
			default:
				return false
			}
		}
	}
	return true
}

func codexProxyEnv(keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return ""
}

func codexWebSocketHostPort(parsed *url.URL) string {
	return net.JoinHostPort(parsed.Hostname(), codexWebSocketPort(parsed))
}

func codexWebSocketPort(parsed *url.URL) string {
	if port := parsed.Port(); port != "" {
		return port
	}
	if parsed.Scheme == "wss" {
		return "443"
	}
	return "80"
}

func codexProxyHostPort(proxyURL *url.URL) string {
	port := proxyURL.Port()
	if port == "" {
		if proxyURL.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return net.JoinHostPort(proxyURL.Hostname(), port)
}

func codexURLPort(parsed *url.URL) string {
	if port := parsed.Port(); port != "" {
		return port
	}
	if parsed.Scheme == "https" || parsed.Scheme == "wss" {
		return "443"
	}
	return "80"
}

func (c *codexWebSocketConnection) handshake(ctx context.Context, parsed *url.URL, headers http.Header) error {
	key, err := randomWebSocketKey()
	if err != nil {
		return err
	}
	requestURL := *parsed
	if parsed.Scheme == "wss" {
		requestURL.Scheme = "https"
	} else {
		requestURL.Scheme = "http"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL.String(), nil)
	if err != nil {
		return err
	}
	req.Host = parsed.Host
	for name, values := range headers {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", key)
	if err := req.Write(c.conn); err != nil {
		return fmt.Errorf("openai codex responses: websocket handshake request: %w", err)
	}
	resp, err := http.ReadResponse(c.reader, req)
	if err != nil {
		return fmt.Errorf("openai codex responses: websocket handshake response: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("openai codex responses: websocket handshake status %d: %s", resp.StatusCode, redact.Preview(strings.TrimSpace(string(body)), 2048))
	}
	if !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") {
		return fmt.Errorf("openai codex responses: websocket handshake missing upgrade")
	}
	if !strings.Contains(strings.ToLower(resp.Header.Get("Connection")), "upgrade") {
		return fmt.Errorf("openai codex responses: websocket handshake missing connection upgrade")
	}
	if got, want := resp.Header.Get("Sec-WebSocket-Accept"), webSocketAccept(key); got != want {
		return fmt.Errorf("openai codex responses: websocket accept mismatch")
	}
	return nil
}

func (c *codexWebSocketConnection) WriteText(ctx context.Context, text string) error {
	return c.writeFrame(ctx, webSocketOpcodeText, []byte(text), true)
}

func (c *codexWebSocketConnection) ReadText(ctx context.Context) (string, error) {
	return c.readText(ctx, codexWebSocketMaxMessageBytes)
}

func (c *codexWebSocketConnection) readText(ctx context.Context, maxMessageBytes int) (string, error) {
	payload, err := c.readTextBytes(ctx, maxMessageBytes, true)
	if err != nil {
		return "", err
	}
	return string(payload), nil
}

func (c *codexWebSocketConnection) readTextBytes(ctx context.Context, maxMessageBytes int, watchCancel bool) ([]byte, error) {
	var message bytes.Buffer
	for {
		opcode, final, payload, err := c.readFrame(ctx, watchCancel, message.Len() == 0)
		if err != nil {
			return nil, err
		}
		switch opcode {
		case webSocketOpcodeText, webSocketOpcodeContinuation:
			remaining := maxMessageBytes - message.Len()
			if remaining < 0 || len(payload) > remaining {
				return nil, fmt.Errorf("openai codex responses: websocket message exceeds %d bytes", maxMessageBytes)
			}
			if final && message.Len() == 0 {
				return payload, nil
			}
			message.Write(payload)
			if final {
				return message.Bytes(), nil
			}
		case webSocketOpcodePing:
			if err := c.writeFrame(ctx, webSocketOpcodePong, payload, watchCancel); err != nil {
				return nil, err
			}
		case webSocketOpcodePong:
			continue
		case webSocketOpcodeClose:
			c.Close()
			return nil, io.EOF
		default:
			return nil, fmt.Errorf("openai codex responses: unsupported websocket frame opcode %d", opcode)
		}
	}
}

func (c *codexWebSocketConnection) readFrame(ctx context.Context, watchCancel bool, reuseBuf bool) (byte, bool, []byte, error) {
	if err := ctx.Err(); err != nil {
		c.Close()
		return 0, false, nil, err
	}
	if watchCancel {
		stopCancel := context.AfterFunc(ctx, c.Close)
		defer stopCancel()
	}

	header := c.headerBuf[:2]
	if _, err := io.ReadFull(c.reader, header); err != nil {
		return 0, false, nil, fmt.Errorf("openai codex responses: websocket read: %w", err)
	}
	final := header[0]&0x80 != 0
	opcode := header[0] & 0x0f
	masked := header[1]&0x80 != 0
	length := uint64(header[1] & 0x7f)
	switch length {
	case 126:
		ext := c.headerBuf[:2]
		if _, err := io.ReadFull(c.reader, ext); err != nil {
			return 0, false, nil, fmt.Errorf("openai codex responses: websocket read length: %w", err)
		}
		length = uint64(binary.BigEndian.Uint16(ext))
	case 127:
		ext := c.headerBuf[:8]
		if _, err := io.ReadFull(c.reader, ext); err != nil {
			return 0, false, nil, fmt.Errorf("openai codex responses: websocket read length: %w", err)
		}
		length = binary.BigEndian.Uint64(ext)
	}
	if length > codexWebSocketMaxFrameBytes {
		return 0, false, nil, fmt.Errorf("openai codex responses: websocket frame exceeds %d bytes", codexWebSocketMaxFrameBytes)
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(c.reader, mask[:]); err != nil {
			return 0, false, nil, fmt.Errorf("openai codex responses: websocket read mask: %w", err)
		}
	}
	n := int(length)
	var payload []byte
	if reuseBuf && n <= codexWebSocketMaxRetainedReadBytes {
		if cap(c.readBuf) < n {
			c.readBuf = make([]byte, n)
		}
		payload = c.readBuf[:n]
	} else {
		payload = make([]byte, n)
	}
	if _, err := io.ReadFull(c.reader, payload); err != nil {
		return 0, false, nil, fmt.Errorf("openai codex responses: websocket read payload: %w", err)
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i&3]
		}
	}
	return opcode, final, payload, nil
}

func (c *codexWebSocketConnection) writeFrame(ctx context.Context, opcode byte, payload []byte, watchCancel bool) error {
	if err := ctx.Err(); err != nil {
		c.Close()
		return err
	}
	if watchCancel {
		stopCancel := context.AfterFunc(ctx, c.Close)
		defer stopCancel()
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if !c.IsOpen() {
		return io.ErrClosedPipe
	}
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return fmt.Errorf("openai codex responses: websocket mask: %w", err)
	}
	length := len(payload)
	headerLen := 2 + 4
	switch {
	case length < 126:
	case length <= 0xffff:
		headerLen += 2
	default:
		headerLen += 8
	}
	frame := make([]byte, headerLen+length)
	frame[0] = 0x80 | opcode
	off := 2
	switch {
	case length < 126:
		frame[1] = 0x80 | byte(length)
	case length <= 0xffff:
		frame[1] = 0x80 | 126
		binary.BigEndian.PutUint16(frame[2:4], uint16(length))
		off = 4
	default:
		frame[1] = 0x80 | 127
		binary.BigEndian.PutUint64(frame[2:10], uint64(length))
		off = 10
	}
	copy(frame[off:off+4], mask[:])
	dst := frame[headerLen:]
	for i, b := range payload {
		dst[i] = b ^ mask[i&3]
	}
	if err := writeCodexWebSocketFrame(c.conn, frame); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("openai codex responses: websocket write: %w", err)
	}
	return nil
}

func writeCodexWebSocketFrame(conn net.Conn, frame []byte) error {
	for len(frame) > 0 {
		written, err := conn.Write(frame)
		if err != nil {
			return fmt.Errorf("write websocket frame: %w", err)
		}
		if written == 0 {
			return io.ErrUnexpectedEOF
		}
		frame = frame[written:]
	}
	return nil
}

func (c *codexWebSocketConnection) IsOpen() bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return !c.closed
}

func (c *codexWebSocketConnection) Close() {
	c.stateMu.Lock()
	if c.closed {
		c.stateMu.Unlock()
		return
	}
	c.closed = true
	conn := c.conn
	c.stateMu.Unlock()
	_ = conn.Close()
}

func codexWebSocketURL(endpoint string) (string, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("openai codex responses: parse websocket endpoint: %w", err)
	}
	switch parsed.Scheme {
	case "https":
		parsed.Scheme = "wss"
	case "http":
		parsed.Scheme = "ws"
	case "wss", "ws":
	default:
		return "", fmt.Errorf("unsupported endpoint scheme %q", parsed.Scheme)
	}
	return parsed.String(), nil
}

func randomWebSocketKey() (string, error) {
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", fmt.Errorf("openai codex responses: websocket key: %w", err)
	}
	return base64.StdEncoding.EncodeToString(key[:]), nil
}

func webSocketAccept(key string) string {
	// #nosec G401 -- RFC 6455 requires SHA-1 for Sec-WebSocket-Accept.
	sum := sha1.Sum([]byte(key + webSocketGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func decodeCodexWebSocketBody(body []byte) (map[string]any, error) {
	var out map[string]any
	if err := jsonutil.Decode(body, &out); err != nil {
		return nil, fmt.Errorf("openai codex responses: decode websocket request: %w", err)
	}
	return out, nil
}

func cloneJSONMap(value map[string]any) map[string]any {
	if value == nil {
		return nil
	}
	out := make(map[string]any, len(value))
	for key, item := range value {
		out[key] = cloneJSONValue(item)
	}
	return out
}

// cloneJSONValue copies decoded JSON containers without converting exact numbers.
func cloneJSONValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		return cloneJSONMap(value)
	case []any:
		if value == nil {
			return []any(nil)
		}
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = cloneJSONValue(item)
		}
		return out
	default:
		return value
	}
}

func anySlice(value any) ([]any, bool) {
	items, ok := value.([]any)
	return items, ok
}

func lenAnySlice(value any) int {
	items, ok := anySlice(value)
	if !ok {
		return 0
	}
	return len(items)
}

// decodedJSONEqual compares values decoded from JSON, as request bodies and
// decodedJSONItems are, without encoding them: continuation checks compare
// the whole history on every turn.
func decodedJSONEqual(a any, b any) bool {
	switch a := a.(type) {
	case nil:
		return b == nil
	case string:
		bStr, ok := b.(string)
		return ok && a == bStr
	case json.Number:
		bNum, ok := b.(json.Number)
		return ok && a == bNum
	case bool:
		bBool, ok := b.(bool)
		return ok && a == bBool
	case float64:
		bFloat, ok := b.(float64)
		return ok && a == bFloat
	case map[string]any:
		bMap, ok := b.(map[string]any)
		if !ok || len(a) != len(bMap) {
			return false
		}
		for key, value := range a {
			other, ok := bMap[key]
			if !ok || !decodedJSONEqual(value, other) {
				return false
			}
		}
		return true
	case []any:
		bSlice, ok := b.([]any)
		if !ok || len(a) != len(bSlice) {
			return false
		}
		for i := range a {
			if !decodedJSONEqual(a[i], bSlice[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(a, b)
	}
}

// decodedJSONItems converts response items built in Go to their decoded JSON
// form once, so continuation checks can compare them with decoded requests.
func decodedJSONItems(items []any) ([]any, bool) {
	data, err := json.Marshal(items)
	if err != nil {
		return nil, false
	}
	var decoded []any
	if err := jsonutil.Decode(data, &decoded); err != nil {
		return nil, false
	}
	return decoded, true
}
