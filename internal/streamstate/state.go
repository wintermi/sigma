// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package streamstate

import (
	"context"
	"errors"
	"sync"
)

var (
	// ErrClosed reports that a stream has already closed.
	ErrClosed = errors.New("stream closed")
	// ErrTerminated reports that a terminal event has already been accepted.
	ErrTerminated = errors.New("stream already terminated")
)

// Terminal is the terminal event and recorded outcome for a stream.
type Terminal[T, F any] struct {
	Event    T
	Final    F
	HasFinal bool
	Err      error
}

// CancelTerminal builds the terminal event used when the stream context ends.
type CancelTerminal[T, F any] func(error) Terminal[T, F]

// Producer serializes event delivery and terminal state for a stream.
type Producer[T, F any] struct {
	ctx    context.Context
	cancel CancelTerminal[T, F]

	events  chan T
	in      chan request[T, F]
	close   chan chan struct{}
	abortCh chan abortRequest
	done    chan struct{}
	closed  chan struct{}
	once    sync.Once

	mu       sync.RWMutex
	final    F
	hasFinal bool
	err      error
}

var replyChanPool = sync.Pool{
	New: func() any {
		return make(chan error, 1)
	},
}

type request[T, F any] struct {
	event    T
	terminal *Terminal[T, F]
	reply    chan error
}

type abortRequest struct {
	err error
	ack chan struct{}
}

// NewProducer constructs a producer with the provided event buffer size.
func NewProducer[T, F any](ctx context.Context, buffer int, cancel CancelTerminal[T, F]) *Producer[T, F] {
	if ctx == nil {
		ctx = context.Background()
	}
	producer := &Producer[T, F]{
		ctx:     ctx,
		cancel:  cancel,
		events:  make(chan T, buffer),
		in:      make(chan request[T, F]),
		close:   make(chan chan struct{}),
		abortCh: make(chan abortRequest),
		done:    make(chan struct{}),
		closed:  make(chan struct{}),
	}
	go producer.run()
	return producer
}

// Abort closes the stream with the configured cancellation terminal state.
func (p *Producer[T, F]) Abort(err error) {
	if err == nil {
		err = context.Canceled
	}
	request := abortRequest{err: err, ack: make(chan struct{})}
	select {
	case p.abortCh <- request:
		<-request.ack
	case <-p.done:
	}
}

// Events returns the event channel.
func (p *Producer[T, F]) Events() <-chan T {
	return p.events
}

// Done closes after the event channel closes.
func (p *Producer[T, F]) Done() <-chan struct{} {
	return p.done
}

// Err returns the terminal error, if any.
func (p *Producer[T, F]) Err() error {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.err
}

// Final returns the terminal final value, if one was recorded.
func (p *Producer[T, F]) Final() (F, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.final, p.hasFinal
}

// Emit sends a non-terminal event.
func (p *Producer[T, F]) Emit(ctx context.Context, event T) error {
	return p.send(ctx, request[T, F]{event: event})
}

// Finish sends a terminal event.
func (p *Producer[T, F]) Finish(ctx context.Context, terminal Terminal[T, F]) error {
	t := terminal
	return p.send(ctx, request[T, F]{
		event:    terminal.Event,
		terminal: &t,
	})
}

// Close closes the stream without emitting another event.
func (p *Producer[T, F]) Close() {
	ack := make(chan struct{})
	select {
	case p.close <- ack:
		<-ack
	case <-p.done:
	}
}

func (p *Producer[T, F]) send(ctx context.Context, req request[T, F]) error {
	if ctx == nil {
		ctx = context.Background()
	}
	reply, ok := replyChanPool.Get().(chan error)
	if !ok || reply == nil {
		reply = make(chan error, 1)
	}
	req.reply = reply

	select {
	case p.in <- req:
	case <-ctx.Done():
		replyChanPool.Put(reply)
		return ctx.Err()
	case <-p.closed:
		replyChanPool.Put(reply)
		return ErrClosed
	case <-p.done:
		replyChanPool.Put(reply)
		return ErrClosed
	}

	select {
	case err := <-reply:
		replyChanPool.Put(reply)
		return err
	case <-ctx.Done():
		// Do not return reply to the pool: run() still holds a reference
		// and will send on it once delivery finishes or aborts.
		return ctx.Err()
	}
}

func (p *Producer[T, F]) run() {
	defer close(p.done)
	defer close(p.events)

	var active request[T, F]
	hasActive := false
	terminated := false

	for {
		if !hasActive && terminated {
			return
		}

		var out chan T
		var event T
		if hasActive {
			out = p.events
			event = active.event
		}

		var in chan request[T, F]
		if !hasActive && !terminated {
			in = p.in
		}

		select {
		case req := <-in:
			if req.terminal != nil {
				p.record(req.terminal.Final, req.terminal.HasFinal, req.terminal.Err)
				p.closeWrites()
				terminated = true
			}
			if p.ctx.Err() == nil {
				select {
				case p.events <- req.event:
					req.reply <- nil
					if req.terminal != nil {
						return
					}
					continue
				default:
				}
			}
			active = req
			hasActive = true

		case out <- event:
			active.reply <- nil
			if active.terminal != nil {
				return
			}
			active = request[T, F]{}
			hasActive = false

		case <-p.ctx.Done():
			p.abort(p.ctx.Err(), active, hasActive)
			return

		case request := <-p.abortCh:
			p.abort(request.err, active, hasActive)
			close(request.ack)
			return

		case ack := <-p.close:
			if err := p.ctx.Err(); err != nil {
				p.abort(err, active, hasActive)
				close(ack)
				return
			}
			p.closeWrites()
			if hasActive {
				active.reply <- ErrClosed
			}
			close(ack)
			return
		}
	}
}

func (p *Producer[T, F]) abort(err error, active request[T, F], hasActive bool) {
	if hasActive && active.terminal != nil {
		// Acceptance commits the outcome even when its event cannot be delivered.
		active.reply <- ErrClosed
		return
	}
	terminal := p.cancel(err)
	p.record(terminal.Final, terminal.HasFinal, terminal.Err)
	p.closeWrites()
	if hasActive {
		active.reply <- ErrClosed
	}
	// The producer is the only sender, so a full buffer holds a stale event a
	// slow consumer has not read; replace it so the consumer still sees the
	// terminal event.
	select {
	case p.events <- terminal.Event:
	default:
		select {
		case <-p.events:
		default:
		}
		select {
		case p.events <- terminal.Event:
		default:
		}
	}
}

func (p *Producer[T, F]) record(final F, hasFinal bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.final = final
	p.hasFinal = hasFinal
	p.err = err
}

func (p *Producer[T, F]) closeWrites() {
	p.once.Do(func() {
		close(p.closed)
	})
}
