// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sse

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	defaultMaxLineBytes  = 16 << 20
	defaultMaxEventBytes = 16 << 20
	// maxRetainedLineBytes bounds the line buffer kept between lines, so one
	// very long line does not hold its buffer for the rest of the stream.
	maxRetainedLineBytes = 64 << 10
)

var (
	// ErrStop lets a handler stop parsing without treating the stop as failure.
	ErrStop = errors.New("sse: stop parsing")
	// ErrMalformedLine is retained for compatibility; colonless field lines are
	// accepted by Parse and ignored unless they name a supported SSE field.
	ErrMalformedLine = errors.New("sse: malformed line")
	// ErrLineTooLarge reports a line exceeding the configured line limit.
	ErrLineTooLarge = errors.New("sse: line too large")
	// ErrEventTooLarge reports an event frame exceeding the configured event limit.
	ErrEventTooLarge = errors.New("sse: event too large")
)

// Line records one parsed event-stream line without its line ending.
type Line struct {
	Number  int
	Raw     string
	Field   string
	Value   string
	Comment bool
}

// Event is a provider-neutral Server-Sent Event frame.
type Event struct {
	Event string
	Data  string
	ID    string
	Done  bool
	Lines []Line
}

// Handler receives parsed events. Return ErrStop to end parsing successfully.
type Handler func(Event) error

// Option configures Parse.
type Option func(*config)

type config struct {
	maxLineBytes  int
	maxEventBytes int
}

// WithMaxLineBytes sets the maximum line size accepted by Parse.
func WithMaxLineBytes(n int) Option {
	return func(cfg *config) {
		cfg.maxLineBytes = n
	}
}

// WithMaxEventBytes sets the maximum accumulated event frame size accepted by Parse.
func WithMaxEventBytes(n int) Option {
	return func(cfg *config) {
		cfg.maxEventBytes = n
	}
}

// Parse reads an SSE stream from r and calls handle for each completed event.
//
// Parse understands comments, data, event, and id fields. Repeated data fields
// are joined with "\n". Provider-specific JSON decoding belongs in callers.
// Parse enforces default line and event size limits; use WithMaxLineBytes and
// WithMaxEventBytes when a provider needs tighter bounds. Context cancellation
// is returned once ctx is canceled or the underlying reader returns that error.
func Parse(ctx context.Context, r io.Reader, handle Handler, opts ...Option) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if handle == nil {
		return errors.New("sse: nil handler")
	}

	cfg := config{
		maxLineBytes:  defaultMaxLineBytes,
		maxEventBytes: defaultMaxEventBytes,
	}
	for _, opt := range opts {
		opt(&cfg)
	}

	buffered := bufio.NewReader(r)
	// The event stream format ignores one leading UTF-8 byte order mark;
	// left in place it would hide the first field name.
	if bom, err := buffered.Peek(len(utf8BOM)); err == nil && string(bom) == utf8BOM {
		_, _ = buffered.Discard(len(utf8BOM))
	}
	reader := &lineReader{reader: buffered}
	builder := eventBuilder{}
	lineNumber := 0

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		line, err := reader.next(cfg.maxLineBytes)
		if err != nil {
			if errors.Is(err, io.EOF) {
				_, err := dispatchFrame(ctx, &builder, handle)
				return err
			}
			return err
		}
		lineNumber++

		if len(line) == 0 {
			stop, err := dispatchFrame(ctx, &builder, handle)
			if err != nil {
				return err
			}
			if stop {
				return nil
			}
			continue
		}

		if err := builder.add(lineNumber, line, cfg.maxEventBytes); err != nil {
			return err
		}
	}
}

const utf8BOM = "\xef\xbb\xbf"

func dispatchFrame(ctx context.Context, builder *eventBuilder, handle Handler) (bool, error) {
	if err := dispatch(ctx, builder, handle); err != nil {
		if errors.Is(err, ErrStop) {
			return true, nil
		}
		return false, err
	}
	return false, nil
}

const lineSlabSize = 64

type eventBuilder struct {
	event     string
	id        string
	firstData string
	extraData []string
	lines     []Line
	slab      []Line
	hasData   bool
	size      int
}

func (b *eventBuilder) appendLine(line Line) {
	if b.lines == nil {
		if len(b.slab) == 0 {
			b.slab = make([]Line, lineSlabSize)
		}
		b.lines = b.slab[:0:len(b.slab)]
	}
	b.lines = append(b.lines, line)
}

func (b *eventBuilder) add(number int, raw []byte, maxEventBytes int) error {
	if maxEventBytes > 0 && b.size+len(raw) > maxEventBytes {
		return ErrEventTooLarge
	}
	b.size += len(raw)

	line := string(raw)
	if strings.HasPrefix(line, ":") {
		b.appendLine(Line{
			Number:  number,
			Raw:     line,
			Value:   strings.TrimPrefix(line, ":"),
			Comment: true,
		})
		return nil
	}

	field, value, ok := strings.Cut(line, ":")
	if !ok {
		field = line
		value = ""
	} else {
		value = strings.TrimPrefix(value, " ")
	}

	b.appendLine(Line{
		Number: number,
		Raw:    line,
		Field:  field,
		Value:  value,
	})

	switch field {
	case "data":
		if !b.hasData {
			b.firstData = value
			b.hasData = true
		} else {
			if len(b.extraData) == 0 {
				b.extraData = append(b.extraData, b.firstData)
			}
			b.extraData = append(b.extraData, value)
		}
	case "event":
		b.event = value
	case "id":
		b.id = value
	}

	return nil
}

func (b *eventBuilder) eventFrame() (Event, bool) {
	if !b.hasData {
		return Event{}, false
	}

	data := b.firstData
	if len(b.extraData) > 0 {
		data = strings.Join(b.extraData, "\n")
	}
	lines := b.lines
	if n := len(lines); n > 0 {
		// Cap-bound the subslice so callers appending to Event.Lines cannot
		// overwrite subsequent events carved from the same slab.
		lines = lines[:n:n]
		if n <= len(b.slab) && &lines[0] == &b.slab[0] {
			b.slab = b.slab[n:]
		}
	}
	return Event{
		Event: b.event,
		Data:  data,
		ID:    b.id,
		Done:  strings.TrimSpace(data) == "[DONE]",
		Lines: lines,
	}, true
}

func (b *eventBuilder) reset() {
	if !b.hasData && len(b.lines) > 0 {
		clear(b.lines)
	}
	if len(b.extraData) > 0 {
		clear(b.extraData)
		b.extraData = b.extraData[:0]
	}
	b.event = ""
	b.id = ""
	b.firstData = ""
	b.lines = nil
	b.hasData = false
	b.size = 0
}

// LineError describes a parse failure at a specific stream line.
type LineError struct {
	Line int
	Raw  string
	Err  error
}

func (e *LineError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("sse: line %d: %v", e.Line, e.Err)
}

func (e *LineError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func dispatch(ctx context.Context, builder *eventBuilder, handle Handler) error {
	event, ok := builder.eventFrame()
	builder.reset()
	if !ok {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := handle(event); err != nil {
		return err
	}
	return nil
}

// lineReader splits a stream into lines terminated by '\n', "\r\n", or a bare
// '\r', returning line content without the terminator.
type lineReader struct {
	reader *bufio.Reader
	skipLF bool
	// line is reused by next, so a returned line is valid only until the
	// following call.
	line []byte
}

// next returns the next line, scanning the buffered window in bulk rather than
// byte-at-a-time. A bare '\r' completes the line immediately — the possible
// '\n' half of a CRLF split across reads is consumed lazily on the following
// call — so a CR-terminated event is dispatched even while the stream idles.
func (r *lineReader) next(maxLineBytes int) ([]byte, error) {
	for {
		window, err := r.peekWindow()
		if err != nil {
			return nil, fmt.Errorf("sse: read line: %w", err)
		}
		if r.skipLF {
			r.skipLF = false
			if window[0] == '\n' {
				_, _ = r.reader.Discard(1)
				continue
			}
		}
		terminator := findLineTerminator(window)
		if terminator >= 0 {
			if maxLineBytes > 0 && terminator > maxLineBytes {
				return nil, ErrLineTooLarge
			}
			discard := r.lineDiscard(window, terminator)
			_, _ = r.reader.Discard(discard)
			return window[:terminator], nil
		}
		return r.nextMultiWindow(window, maxLineBytes)
	}
}

func (r *lineReader) nextMultiWindow(firstWindow []byte, maxLineBytes int) ([]byte, error) {
	line := r.line[:0]
	line = append(line, firstWindow...)
	if maxLineBytes > 0 && len(line) > maxLineBytes {
		r.retainLine(line)
		return nil, ErrLineTooLarge
	}
	_, _ = r.reader.Discard(len(firstWindow))

	for {
		window, err := r.peekWindow()
		if err != nil {
			r.retainLine(line)
			if errors.Is(err, io.EOF) {
				return line, nil
			}
			return nil, fmt.Errorf("sse: read line: %w", err)
		}
		terminator := findLineTerminator(window)
		if terminator < 0 {
			line = append(line, window...)
			if maxLineBytes > 0 && len(line) > maxLineBytes {
				r.retainLine(line)
				return nil, ErrLineTooLarge
			}
			_, _ = r.reader.Discard(len(window))
			continue
		}
		line = append(line, window[:terminator]...)
		if maxLineBytes > 0 && len(line) > maxLineBytes {
			r.retainLine(line)
			return nil, ErrLineTooLarge
		}
		discard := r.lineDiscard(window, terminator)
		_, _ = r.reader.Discard(discard)
		r.retainLine(line)
		return line, nil
	}
}

func (r *lineReader) retainLine(line []byte) {
	if cap(line) <= maxRetainedLineBytes {
		r.line = line
	} else {
		r.line = nil
	}
}

func (r *lineReader) lineDiscard(window []byte, terminator int) int {
	discard := terminator + 1
	if window[terminator] == '\r' {
		if terminator+1 < len(window) {
			if window[terminator+1] == '\n' {
				discard++
			}
		} else {
			r.skipLF = true
		}
	}
	return discard
}

func findLineTerminator(window []byte) int {
	nl := bytes.IndexByte(window, '\n')
	if nl >= 0 {
		if cr := bytes.IndexByte(window[:nl], '\r'); cr >= 0 {
			return cr
		}
		return nl
	}
	return bytes.IndexByte(window, '\r')
}

// peekWindow returns the buffered bytes, blocking only when the buffer is
// empty and more input is needed.
func (r *lineReader) peekWindow() ([]byte, error) {
	buffered := r.reader.Buffered()
	if buffered == 0 {
		if _, err := r.reader.Peek(1); err != nil {
			return nil, fmt.Errorf("sse: peek line: %w", err)
		}
		buffered = r.reader.Buffered()
	}
	window, err := r.reader.Peek(buffered)
	if err != nil {
		return nil, fmt.Errorf("sse: peek buffered line: %w", err)
	}
	return window, nil
}
