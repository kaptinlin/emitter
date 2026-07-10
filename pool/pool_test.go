package pool_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kaptinlin/emitter"
	"github.com/kaptinlin/emitter/pool"
)

func mustOn(t *testing.T, e *emitter.Emitter, pattern string, listener emitter.Listener) emitter.Subscription {
	t.Helper()
	sub, err := e.On(pattern, listener)
	require.NoError(t, err)
	return sub
}

func TestPoolDispatchesAsync(t *testing.T) {
	t.Parallel()
	p := pool.New(4, 16)
	defer p.Close()

	e := emitter.New()
	defer e.Close()

	done := make(chan struct{})
	mustOn(t, e, "evt", func(context.Context, emitter.Event) error {
		close(done)
		return nil
	})

	require.NoError(t, p.Submit(t.Context(), e, "evt", nil))

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("listener did not run within 1s")
	}
}

func TestPoolNewClampsInvalidLimits(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		maxWorkers int
		maxQueue   int
	}{
		{name: "zero values", maxWorkers: 0, maxQueue: 0},
		{name: "negative workers", maxWorkers: -1, maxQueue: 4},
		{name: "negative queue", maxWorkers: 4, maxQueue: -1},
		{name: "negative values", maxWorkers: -1, maxQueue: -1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			p := pool.New(tc.maxWorkers, tc.maxQueue)
			defer p.Close()

			e := emitter.New()
			defer e.Close()

			done := make(chan struct{})
			mustOn(t, e, "evt", func(context.Context, emitter.Event) error {
				close(done)
				return nil
			})

			require.NoError(t, p.Submit(t.Context(), e, "evt", nil))
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("listener did not run within 1s")
			}
		})
	}
}

func TestPoolSubmitAfterCloseReturnsErrPoolClosed(t *testing.T) {
	t.Parallel()
	p := pool.New(1, 1)
	p.Close()

	e := emitter.New()
	defer e.Close()

	require.ErrorIs(t, p.Submit(t.Context(), e, "evt", nil), pool.ErrPoolClosed)
}

func TestPoolCloseIdempotent(t *testing.T) {
	t.Parallel()
	p := pool.New(1, 1)

	p.Close()
	p.Close()
	p.Close()
}

func TestPoolFullReturnsErrPoolFull(t *testing.T) {
	t.Parallel()
	// 1 worker, queue cap 1; the worker will block while we saturate the queue.
	p := pool.New(1, 1)
	defer p.Close()

	e := emitter.New()
	defer e.Close()

	hold := make(chan struct{})
	mustOn(t, e, "evt", func(context.Context, emitter.Event) error {
		<-hold
		return nil
	})

	ctx := t.Context()
	// First submit occupies the worker; second fills the queue.
	require.NoError(t, p.Submit(ctx, e, "evt", nil))
	require.NoError(t, p.Submit(ctx, e, "evt", nil))

	// Subsequent submits while both worker & queue are full must error.
	gotFull := false
	for range 16 {
		if err := p.Submit(ctx, e, "evt", nil); err != nil {
			require.ErrorIs(t, err, pool.ErrPoolFull)
			gotFull = true
			break
		}
	}
	require.True(t, gotFull, "expected ErrPoolFull while pool saturated")

	close(hold)
}

func TestPoolCloseWaitsForInFlight(t *testing.T) {
	t.Parallel()
	p := pool.New(2, 8)

	e := emitter.New()
	defer e.Close()

	var fired atomic.Int32
	release := make(chan struct{})
	mustOn(t, e, "evt", func(context.Context, emitter.Event) error {
		<-release
		fired.Add(1)
		return nil
	})

	for range 4 {
		require.NoError(t, p.Submit(t.Context(), e, "evt", nil))
	}
	close(release)
	p.Close()
	require.Equal(t, int32(4), fired.Load())
}

func TestPoolConcurrentSubmitAndCloseDrainsAcceptedJobs(t *testing.T) {
	const (
		iterations = 100
		submitters = 64
	)

	e := emitter.New()
	defer e.Close()
	var completed atomic.Int64
	mustOn(t, e, "evt", func(context.Context, emitter.Event) error {
		completed.Add(1)
		return nil
	})

	var accepted atomic.Int64
	unexpected := make(chan error, iterations*submitters)
	panics := make(chan any, iterations*submitters)
	for range iterations {
		p := pool.New(4, submitters)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range submitters {
			wg.Go(func() {
				defer func() {
					if value := recover(); value != nil {
						panics <- value
					}
				}()
				<-start
				err := p.Submit(t.Context(), e, "evt", nil)
				switch {
				case err == nil:
					accepted.Add(1)
				case errors.Is(err, pool.ErrPoolClosed):
				default:
					unexpected <- err
				}
			})
		}
		wg.Go(func() {
			<-start
			p.Close()
		})
		close(start)
		wg.Wait()
		p.Close()
	}

	close(unexpected)
	for err := range unexpected {
		t.Errorf("Submit() unexpected error: %v", err)
	}
	close(panics)
	for value := range panics {
		t.Errorf("Submit() panic: %v", value)
	}
	require.Equal(t, accepted.Load(), completed.Load())
}

func TestPoolSubmitRejectsNilContext(t *testing.T) {
	t.Parallel()
	p := pool.New(1, 1)
	defer p.Close()

	e := emitter.New()
	defer e.Close()

	var ctx context.Context
	require.ErrorIs(t, p.Submit(ctx, e, "evt", nil), emitter.ErrNilContext)
}

func TestPoolSubmitRejectsNilEmitterBeforeEnqueue(t *testing.T) {
	t.Parallel()

	records := make(chan capturedLogRecord, 1)
	p := pool.New(1, 1, pool.WithLogger(slog.New(captureLogHandler{records: records})))
	defer p.Close()

	err := p.Submit(t.Context(), nil, "evt", nil)
	require.ErrorIs(t, err, emitter.ErrNilEmitter)
	p.Close()
	select {
	case record := <-records:
		t.Fatalf("nil emitter produced async log record: %#v", record)
	default:
	}
}

func TestPoolSubmitRejectsCanceledContextBeforeEnqueue(t *testing.T) {
	t.Parallel()
	p := pool.New(1, 1)
	defer p.Close()

	e := emitter.New()
	defer e.Close()

	var fired atomic.Bool
	mustOn(t, e, "evt", func(context.Context, emitter.Event) error {
		fired.Store(true)
		return nil
	})

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	require.ErrorIs(t, p.Submit(ctx, e, "evt", nil), context.Canceled)
	require.False(t, fired.Load())
}

func TestPoolSwallowsListenerErrors(t *testing.T) {
	t.Parallel()
	// Listener errors are logged via slog, not surfaced to the submitter.
	p := pool.New(1, 4)
	defer p.Close()

	e := emitter.New()
	defer e.Close()

	var ran sync.WaitGroup
	ran.Add(1)
	mustOn(t, e, "evt", func(context.Context, emitter.Event) error {
		defer ran.Done()
		return errSentinel
	})

	require.NoError(t, p.Submit(t.Context(), e, "evt", nil))
	ran.Wait()
}

func TestPoolLogsListenerErrorsWithConfiguredLogger(t *testing.T) {
	t.Parallel()

	records := make(chan capturedLogRecord, 1)
	p := pool.New(1, 4, pool.WithLogger(slog.New(captureLogHandler{records: records})))
	defer p.Close()

	e := emitter.New()
	defer e.Close()

	mustOn(t, e, "evt", func(context.Context, emitter.Event) error {
		return errSentinel
	})

	require.NoError(t, p.Submit(t.Context(), e, "evt", nil))

	select {
	case record := <-records:
		require.Equal(t, slog.LevelError, record.level)
		require.Equal(t, "emitter/pool: emit failed", record.message)
		require.Equal(t, "evt", record.attrs["topic"])
		gotErr, ok := record.attrs["err"].(error)
		require.True(t, ok, "log err attr should be an error")
		require.ErrorIs(t, gotErr, errSentinel)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for listener error log")
	}
}

var errSentinel = errSentinelType("listener said no")

type errSentinelType string

func (e errSentinelType) Error() string { return string(e) }

type capturedLogRecord struct {
	level   slog.Level
	message string
	attrs   map[string]any
}

type captureLogHandler struct {
	records chan<- capturedLogRecord
}

func (h captureLogHandler) Enabled(context.Context, slog.Level) bool { return true }

//nolint:gocritic // slog.Handler requires slog.Record by value.
func (h captureLogHandler) Handle(_ context.Context, record slog.Record) error {
	attrs := make(map[string]any, record.NumAttrs())
	record.Attrs(func(attr slog.Attr) bool {
		attrs[attr.Key] = attr.Value.Any()
		return true
	})
	h.records <- capturedLogRecord{
		level:   record.Level,
		message: record.Message,
		attrs:   attrs,
	}
	return nil
}

func (h captureLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h captureLogHandler) WithGroup(string) slog.Handler { return h }
