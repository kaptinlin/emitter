// Package pool provides a bounded asynchronous emit dispatcher for
// [github.com/kaptinlin/emitter].
//
// The core emitter dispatches synchronously. For high-throughput
// fire-and-forget emission, this package offers a concrete [Pool] backed by a
// bounded worker pool with a queue and backpressure. The underlying engine is
// an implementation detail and is not part of the API surface.
//
// Typical usage:
//
//	p := pool.New(64, 1024) // 64 workers, queue cap 1024
//	defer p.Close()
//
//	if err := p.Submit(ctx, e, "user.created", payload); err != nil {
//	    switch {
//	    case errors.Is(err, pool.ErrPoolClosed):
//	        return err
//	    case errors.Is(err, pool.ErrPoolFull):
//	        /* shed load */
//	    }
//	}
//
// Listener errors are logged via [log/slog]. Use [WithLogger] to configure the
// logger for one Pool.
package pool

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/alitto/pond"

	"github.com/kaptinlin/emitter"
)

// ErrPoolFull is returned by [Pool.Submit] when the pool's queue is at capacity
// and the submission cannot be accepted without blocking.
var ErrPoolFull = errors.New("emitter/pool: queue full")

// ErrPoolClosed is returned by [Pool.Submit] after [Pool.Close] has been called.
var ErrPoolClosed = errors.New("emitter/pool: closed")

// Pool is a bounded asynchronous dispatcher over an [emitter.Emitter].
// Concurrency is capped at maxWorkers and pending tasks at maxQueue;
// once both are exhausted, [Pool.Submit] returns [ErrPoolFull].
//
// The zero value of Pool is not usable; always construct via [New].
type Pool struct {
	p           *pond.WorkerPool
	logger      *slog.Logger
	admissionMu sync.Mutex // serializes TrySubmit with close; never held while draining
	closed      bool
	stopOnce    sync.Once
}

// Option configures a [Pool] at construction.
type Option func(*options)

type options struct {
	logger *slog.Logger
}

// WithLogger sets the logger used for asynchronous listener errors.
// Passing nil keeps the default logger.
func WithLogger(logger *slog.Logger) Option {
	return func(o *options) {
		if logger != nil {
			o.logger = logger
		}
	}
}

// New constructs a Pool. maxWorkers caps concurrent dispatch goroutines;
// maxQueue caps pending submissions. Values less than 1 are clamped to 1.
func New(maxWorkers, maxQueue int, opts ...Option) *Pool {
	maxWorkers = max(maxWorkers, 1)
	maxQueue = max(maxQueue, 1)
	cfg := &options{logger: slog.Default()}
	for _, opt := range opts {
		if opt != nil {
			opt(cfg)
		}
	}
	return &Pool{
		p:      pond.New(maxWorkers, maxQueue, pond.Strategy(pond.Eager())),
		logger: cfg.logger,
	}
}

// Submit schedules an asynchronous emit. It returns [emitter.ErrNilContext] or
// [emitter.ErrNilEmitter] for invalid inputs, [ErrPoolFull] if the queue has no
// room, and [ErrPoolClosed] after Close. Listener errors raised during dispatch
// are logged via slog at error level with the topic and error attached; the
// submitter is not blocked on listener completion.
func (pl *Pool) Submit(ctx context.Context, e *emitter.Emitter, topic string, payload any) error {
	if ctx == nil {
		return emitter.ErrNilContext
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if e == nil {
		return emitter.ErrNilEmitter
	}
	pl.admissionMu.Lock()
	defer pl.admissionMu.Unlock()
	if pl.closed {
		return ErrPoolClosed
	}
	if !pl.p.TrySubmit(func() {
		if err := e.Emit(ctx, topic, payload); err != nil {
			pl.logger.ErrorContext(ctx, "emitter/pool: emit failed", "topic", topic, "err", err)
		}
	}) {
		return ErrPoolFull
	}
	return nil
}

// Close stops accepting submissions and waits for in-flight tasks to finish.
// After Close, further [Pool.Submit] calls return [ErrPoolClosed].
func (pl *Pool) Close() {
	pl.stopOnce.Do(func() {
		pl.admissionMu.Lock()
		pl.closed = true
		pl.admissionMu.Unlock()
		pl.p.StopAndWait()
	})
}
