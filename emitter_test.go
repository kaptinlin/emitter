package emitter

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/stretchr/testify/require"
)

func mustOn(t *testing.T, e *Emitter, pattern string, listener Listener, opts ...ListenerOption) Subscription {
	t.Helper()
	sub, err := e.On(pattern, listener, opts...)
	require.NoError(t, err)
	return sub
}

func TestEmitterBasicEmit(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var got string
	_, err := e.On("user.created", func(_ context.Context, ev Event) error {
		got = ev.Topic()
		return nil
	})
	require.NoError(t, err)

	require.NoError(t, e.Emit(context.Background(), "user.created", nil))
	require.Equal(t, "user.created", got)
}

func TestEmitterPayload(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var got any
	_, err := e.On("data", func(_ context.Context, ev Event) error {
		got = ev.Payload()
		return nil
	})
	require.NoError(t, err)

	require.NoError(t, e.Emit(context.Background(), "data", 42))
	require.Equal(t, 42, got)
}

func TestEmitterNoListener(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	require.NoError(t, e.Emit(context.Background(), "missing", nil))
}

func TestEmitNilContextRejected(t *testing.T) {
	t.Parallel()

	t.Run("without listener", func(t *testing.T) {
		t.Parallel()

		e := New()
		defer e.Close()

		var ctx context.Context
		require.ErrorIs(t, e.Emit(ctx, "evt", nil), ErrNilContext)
	})

	t.Run("with listener", func(t *testing.T) {
		t.Parallel()

		e := New()
		defer e.Close()

		var fired bool
		mustOn(t, e, "evt", func(context.Context, Event) error {
			fired = true
			return nil
		})

		var ctx context.Context
		require.ErrorIs(t, e.Emit(ctx, "evt", nil), ErrNilContext)
		require.False(t, fired)
	})
}

func TestOnNilListenerRejected(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	_, err := e.On("ok", nil)
	require.ErrorIs(t, err, ErrNilListener)
}

func TestOnInvalidPattern(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	for _, bad := range []string{"", "user.", ".user", "user..created", "用户"} {
		_, err := e.On(bad, func(context.Context, Event) error { return nil })
		require.ErrorIsf(t, err, ErrInvalidTopicName, "pattern %q should be invalid", bad)
		require.ErrorContains(t, err, `pattern "`+bad+`": emitter: invalid topic name`)
	}
}

func TestOnIgnoresNilListenerOption(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var called bool
	require.NotPanics(t, func() {
		_, err := e.On("evt", func(context.Context, Event) error {
			called = true
			return nil
		}, nil)
		require.NoError(t, err)
	})

	require.NoError(t, e.Emit(context.Background(), "evt", nil))
	require.True(t, called)
}

func TestEmitInvalidTopic(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	for _, bad := range []string{"", ".x", "x..y"} {
		require.ErrorIsf(t, e.Emit(context.Background(), bad, nil), ErrInvalidTopicName,
			"topic %q should be rejected", bad)
	}
}

func TestEmitWildcardTopicRejected(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	err := e.Emit(context.Background(), "user.*", nil)
	require.ErrorIs(t, err, ErrInvalidTopicName)
	require.ErrorContains(t, err, `emit topic "user.*" must not contain wildcards: emitter: invalid topic name`)

	err = e.Emit(context.Background(), "**", nil)
	require.ErrorIs(t, err, ErrInvalidTopicName)
	require.ErrorContains(t, err, `emit topic "**" must not contain wildcards: emitter: invalid topic name`)
}

func TestEmitterClosed(t *testing.T) {
	t.Parallel()
	e := New()
	e.Close()

	require.ErrorIs(t, e.Emit(context.Background(), "x", nil), ErrEmitterClosed)
	_, err := e.On("x", func(context.Context, Event) error { return nil })
	require.ErrorIs(t, err, ErrEmitterClosed)
}

func TestOnReturnsClosedWhenCloseWinsRegistrationRace(t *testing.T) {
	t.Parallel()
	e := New()

	checked := make(chan struct{})
	release := make(chan struct{})
	errCh := make(chan error, 1)

	go func() {
		_, err := e.On("evt", func(context.Context, Event) error {
			return nil
		}, ListenerOption(func(*listenerOpts) {
			close(checked)
			<-release
		}))
		errCh <- err
	}()

	<-checked
	e.Close()
	close(release)

	require.ErrorIs(t, <-errCh, ErrEmitterClosed)
}

func TestEmitterCloseIdempotent(t *testing.T) {
	t.Parallel()
	e := New()
	e.Close()
	e.Close()
	e.Close()
}

func TestWildcardSubscriptionSingle(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var got []string
	_, err := e.On("user.*", func(_ context.Context, ev Event) error {
		got = append(got, ev.Topic())
		return nil
	})
	require.NoError(t, err)

	require.NoError(t, e.Emit(context.Background(), "user.created", nil))
	require.NoError(t, e.Emit(context.Background(), "user.deleted", nil))
	require.NoError(t, e.Emit(context.Background(), "order.created", nil)) // not matched
	if diff := cmp.Diff([]string{"user.created", "user.deleted"}, got); diff != "" {
		t.Errorf("matched topics mismatch (-want +got):\n%s", diff)
	}
}

func TestWildcardPatternDeliversAllListeners(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var got []string
	mustOn(t, e, "user.*", func(context.Context, Event) error {
		got = append(got, "first")
		return nil
	})
	mustOn(t, e, "user.*", func(context.Context, Event) error {
		got = append(got, "second")
		return nil
	})

	require.NoError(t, e.Emit(context.Background(), "user.created", nil))
	if diff := cmp.Diff([]string{"first", "second"}, got); diff != "" {
		t.Errorf("listener order mismatch (-want +got):\n%s", diff)
	}
}

func TestWildcardSubscriptionMulti(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var count atomic.Int32
	_, err := e.On("user.**", func(_ context.Context, _ Event) error {
		count.Add(1)
		return nil
	})
	require.NoError(t, err)

	require.NoError(t, e.Emit(context.Background(), "user", nil))
	require.NoError(t, e.Emit(context.Background(), "user.created", nil))
	require.NoError(t, e.Emit(context.Background(), "user.a.b.c", nil))
	require.Equal(t, int32(3), count.Load())
}

func TestInteriorMultiWildcardSkipsNonMatchingSuffix(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var hits int
	mustOn(t, e, "user.**.v2", func(context.Context, Event) error {
		hits++
		return nil
	})

	require.NoError(t, e.Emit(context.Background(), "user.profile.v3", nil))
	require.Zero(t, hits)
}

func TestExactAndWildcardBothFire(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var seen []string
	mustOn(t, e, "user.created", func(_ context.Context, _ Event) error {
		seen = append(seen, "exact")
		return nil
	})
	mustOn(t, e, "user.*", func(_ context.Context, _ Event) error {
		seen = append(seen, "wild")
		return nil
	})
	mustOn(t, e, "**", func(_ context.Context, _ Event) error {
		seen = append(seen, "all")
		return nil
	})

	require.NoError(t, e.Emit(context.Background(), "user.created", nil))
	if diff := cmp.Diff([]string{"exact", "wild", "all"}, seen, cmpopts.SortSlices(func(a, b string) bool {
		return a < b
	})); diff != "" {
		t.Errorf("listeners mismatch (-want +got):\n%s", diff)
	}
}

func TestExactAndWildcardListenersSharePriorityOrder(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var order []string
	mustOn(t, e, "evt", func(context.Context, Event) error {
		order = append(order, "exact-low")
		return nil
	}, WithPriority(Low))
	mustOn(t, e, "**", func(context.Context, Event) error {
		order = append(order, "wild-high")
		return nil
	}, WithPriority(High))

	require.NoError(t, e.Emit(context.Background(), "evt", nil))
	if diff := cmp.Diff([]string{"wild-high", "exact-low"}, order); diff != "" {
		t.Errorf("listener order mismatch (-want +got):\n%s", diff)
	}
}

func TestExactAndWildcardListenersShareRegistrationOrder(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var order []string
	mustOn(t, e, "**", func(context.Context, Event) error {
		order = append(order, "wild")
		return nil
	})
	mustOn(t, e, "evt", func(context.Context, Event) error {
		order = append(order, "exact")
		return nil
	})

	require.NoError(t, e.Emit(context.Background(), "evt", nil))
	if diff := cmp.Diff([]string{"wild", "exact"}, order); diff != "" {
		t.Errorf("listener order mismatch (-want +got):\n%s", diff)
	}
}

func TestStopHaltsRemainingListeners(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	// Higher priority runs first; it stops, lower priority must not fire.
	var firedHigh, firedLow bool
	mustOn(t, e, "evt", func(_ context.Context, ev Event) error {
		firedHigh = true
		ev.Stop()
		return nil
	}, WithPriority(High))
	mustOn(t, e, "evt", func(_ context.Context, _ Event) error {
		firedLow = true
		return nil
	}, WithPriority(Low))

	require.NoError(t, e.Emit(context.Background(), "evt", nil))
	require.True(t, firedHigh)
	require.False(t, firedLow)
}

func TestStopBlocksWildcardAfterExact(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var wildHit bool
	mustOn(t, e, "evt", func(_ context.Context, ev Event) error {
		ev.Stop()
		return nil
	})
	mustOn(t, e, "**", func(_ context.Context, _ Event) error {
		wildHit = true
		return nil
	})

	require.NoError(t, e.Emit(context.Background(), "evt", nil))
	require.False(t, wildHit, "wildcard listener should not fire after Stop")
}

func TestStopWithErrorHaltsRemainingListeners(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	wantErr := errors.New("stop failed")
	var firedLow bool
	mustOn(t, e, "evt", func(_ context.Context, ev Event) error {
		ev.Stop()
		return wantErr
	}, WithPriority(High))
	mustOn(t, e, "evt", func(context.Context, Event) error {
		firedLow = true
		return nil
	}, WithPriority(Low))

	err := e.Emit(context.Background(), "evt", nil)
	require.ErrorIs(t, err, wantErr)
	require.False(t, firedLow)
}

func TestListenerErrorsJoined(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	errA := errors.New("a failed")
	errB := errors.New("b failed")
	mustOn(t, e, "evt", func(context.Context, Event) error { return errA })
	mustOn(t, e, "evt", func(context.Context, Event) error { return errB })

	err := e.Emit(context.Background(), "evt", nil)
	require.Error(t, err)
	require.ErrorIs(t, err, errA)
	require.ErrorIs(t, err, errB)
}

func TestPanicRecovered(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	mustOn(t, e, "evt", func(context.Context, Event) error {
		panic("boom")
	})

	err := e.Emit(context.Background(), "evt", nil)
	require.ErrorIs(t, err, ErrListenerPanic)

	var pe *PanicError
	require.ErrorAs(t, err, &pe)
	require.Equal(t, "boom", pe.Value)
}

func TestPanicWithErrorChainsCause(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	cause := errors.New("inner cause")
	mustOn(t, e, "evt", func(context.Context, Event) error {
		panic(cause)
	})

	err := e.Emit(context.Background(), "evt", nil)
	require.ErrorIs(t, err, ErrListenerPanic)
	require.ErrorIs(t, err, cause)
}

func TestContextCancelStopsDispatch(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	ctx, cancel := context.WithCancel(context.Background())
	var ranAfterCancel bool

	mustOn(t, e, "evt", func(_ context.Context, _ Event) error {
		cancel()
		return nil
	}, WithPriority(High))
	mustOn(t, e, "evt", func(_ context.Context, _ Event) error {
		ranAfterCancel = true
		return nil
	}, WithPriority(Low))

	err := e.Emit(ctx, "evt", nil)
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, ranAfterCancel)
}

func TestContextCanceledByLastListenerIsReturned(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	ctx, cancel := context.WithCancel(context.Background())
	mustOn(t, e, "evt", func(context.Context, Event) error {
		cancel()
		return nil
	})

	require.ErrorIs(t, e.Emit(ctx, "evt", nil), context.Canceled)
}

func TestContextCancelAndStopReturnsContextError(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	ctx, cancel := context.WithCancel(context.Background())
	var ranAfterStop bool
	mustOn(t, e, "evt", func(_ context.Context, ev Event) error {
		cancel()
		ev.Stop()
		return nil
	}, WithPriority(High))
	mustOn(t, e, "evt", func(context.Context, Event) error {
		ranAfterStop = true
		return nil
	}, WithPriority(Low))

	require.ErrorIs(t, e.Emit(ctx, "evt", nil), context.Canceled)
	require.False(t, ranAfterStop)
}

func TestContextCanceledBeforeDispatchSkipsListeners(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var fired bool
	mustOn(t, e, "evt", func(context.Context, Event) error {
		fired = true
		return nil
	})

	err := e.Emit(ctx, "evt", nil)
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, fired)
}

func TestCloseDuringEmitDoesNotInterruptSnapshot(t *testing.T) {
	t.Parallel()
	e := New()

	var order []string
	mustOn(t, e, "evt", func(context.Context, Event) error {
		order = append(order, "first")
		e.Close()
		return nil
	}, WithPriority(High))
	mustOn(t, e, "evt", func(context.Context, Event) error {
		order = append(order, "second")
		return nil
	}, WithPriority(Low))

	require.NoError(t, e.Emit(context.Background(), "evt", nil))
	if diff := cmp.Diff([]string{"first", "second"}, order); diff != "" {
		t.Errorf("listener order mismatch (-want +got):\n%s", diff)
	}
	require.ErrorIs(t, e.Emit(context.Background(), "evt", nil), ErrEmitterClosed)
}

func TestMatchingListenersLinearizesMembershipMutation(t *testing.T) {
	e := New()
	defer e.Close()
	exact := mustOn(t, e, "user.created", func(context.Context, Event) error { return nil })
	target := mustOn(t, e, "user.*", func(context.Context, Event) error { return nil })
	mustOn(t, e, "**", func(context.Context, Event) error { return nil })
	exactRoute := exact.(*subscription).route

	exactRoute.mu.Lock()
	started := make(chan struct{})
	done := make(chan []dispatchItem, 1)
	go func() {
		close(started)
		done <- e.matchingListeners("user.created")
	}()
	<-started

	readerLocked := false
	for range 10_000 {
		select {
		case <-done:
			exactRoute.mu.Unlock()
			t.Fatal("matchingListeners returned without joining the membership boundary")
		default:
		}
		if !e.registryMu.TryLock() {
			readerLocked = true
			break
		}
		e.registryMu.Unlock()
		runtime.Gosched()
	}
	if !readerLocked {
		exactRoute.mu.Unlock()
		t.Fatal("matchingListeners did not acquire the membership read lock")
	}

	cancelled := make(chan struct{})
	go func() {
		target.Cancel()
		close(cancelled)
	}()
	exactRoute.mu.Unlock()

	require.Len(t, <-done, 3, "snapshot-before-mutation must include every original route")
	<-cancelled
	require.Len(t, e.matchingListeners("user.created"), 2, "mutation-before-snapshot must exclude the cancelled route")
}

func TestEmitSnapshotsExactAndWildcardRoutesTogether(t *testing.T) {
	t.Parallel()

	e := New()
	defer e.Close()
	var (
		order  []string
		target Subscription
	)
	mustOn(t, e, "user.created", func(context.Context, Event) error {
		order = append(order, "exact")
		target.Cancel()
		return nil
	}, WithPriority(Highest))
	target = mustOn(t, e, "user.*", func(context.Context, Event) error {
		order = append(order, "single")
		return nil
	}, WithPriority(High))
	mustOn(t, e, "**", func(context.Context, Event) error {
		order = append(order, "multi")
		return nil
	}, WithPriority(Low))

	require.NoError(t, e.Emit(context.Background(), "user.created", nil))
	require.Equal(t, []string{"exact", "single", "multi"}, order)

	order = nil
	require.NoError(t, e.Emit(context.Background(), "user.created", nil))
	require.Equal(t, []string{"exact", "multi"}, order)
}

func TestRegisterDuringEmitAffectsNextSnapshot(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		pattern string
		topic   string
	}{
		{name: "exact", pattern: "evt", topic: "evt"},
		{name: "wildcard", pattern: "user.*", topic: "user.created"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			e := New()
			defer e.Close()

			var order []string
			mustOn(t, e, tc.pattern, func(context.Context, Event) error {
				order = append(order, "first")
				mustOn(t, e, tc.pattern, func(context.Context, Event) error {
					order = append(order, "late")
					return nil
				})
				return nil
			})
			mustOn(t, e, tc.pattern, func(context.Context, Event) error {
				order = append(order, "second")
				return nil
			})

			require.NoError(t, e.Emit(context.Background(), tc.topic, nil))
			if diff := cmp.Diff([]string{"first", "second"}, order); diff != "" {
				t.Fatalf("first emit order mismatch (-want +got):\n%s", diff)
			}

			order = nil
			require.NoError(t, e.Emit(context.Background(), tc.topic, nil))
			if diff := cmp.Diff([]string{"first", "second", "late"}, order); diff != "" {
				t.Fatalf("second emit order mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCancelDuringEmitAffectsNextSnapshot(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		pattern string
		topic   string
	}{
		{name: "exact", pattern: "evt", topic: "evt"},
		{name: "wildcard", pattern: "user.*", topic: "user.created"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			e := New()
			defer e.Close()

			var (
				order  []string
				target Subscription
			)
			mustOn(t, e, tc.pattern, func(context.Context, Event) error {
				order = append(order, "first")
				target.Cancel()
				return nil
			})
			target = mustOn(t, e, tc.pattern, func(context.Context, Event) error {
				order = append(order, "target")
				return nil
			})

			require.NoError(t, e.Emit(context.Background(), tc.topic, nil))
			if diff := cmp.Diff([]string{"first", "target"}, order); diff != "" {
				t.Fatalf("first emit order mismatch (-want +got):\n%s", diff)
			}

			order = nil
			require.NoError(t, e.Emit(context.Background(), tc.topic, nil))
			if diff := cmp.Diff([]string{"first"}, order); diff != "" {
				t.Fatalf("second emit order mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSubscriptionCancelRemovesListener(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var hits int
	sub, err := e.On("evt", func(context.Context, Event) error {
		hits++
		return nil
	})
	require.NoError(t, err)

	require.NoError(t, e.Emit(context.Background(), "evt", nil))
	sub.Cancel()
	require.NoError(t, e.Emit(context.Background(), "evt", nil))
	require.Equal(t, 1, hits)
}

func TestCancelLastListenerRemovesRoute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		pattern string
	}{
		{name: "exact", pattern: "evt"},
		{name: "wildcard", pattern: "user.*"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := New()
			defer e.Close()
			sub := mustOn(t, e, tt.pattern, func(context.Context, Event) error { return nil })

			sub.Cancel()

			exact, wildcard := routeCounts(e)
			require.Zero(t, exact)
			require.Zero(t, wildcard)
		})
	}
}

func TestOnceLastListenerRemovesRoute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		pattern string
		topic   string
	}{
		{name: "exact", pattern: "evt", topic: "evt"},
		{name: "wildcard", pattern: "user.*", topic: "user.created"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := New()
			defer e.Close()
			mustOn(t, e, tt.pattern, func(context.Context, Event) error { return nil }, Once())

			require.NoError(t, e.Emit(context.Background(), tt.topic, nil))

			exact, wildcard := routeCounts(e)
			require.Zero(t, exact)
			require.Zero(t, wildcard)
		})
	}
}

func TestOnceFailureRemovesLastRoute(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("listener failed")
	tests := []struct {
		name    string
		pattern string
		topic   string
		listen  Listener
		wantErr error
	}{
		{
			name:    "exact error",
			pattern: "evt",
			topic:   "evt",
			listen:  func(context.Context, Event) error { return wantErr },
			wantErr: wantErr,
		},
		{
			name:    "wildcard error",
			pattern: "user.*",
			topic:   "user.created",
			listen:  func(context.Context, Event) error { return wantErr },
			wantErr: wantErr,
		},
		{
			name:    "exact panic",
			pattern: "evt",
			topic:   "evt",
			listen:  func(context.Context, Event) error { panic("listener failed") },
			wantErr: ErrListenerPanic,
		},
		{
			name:    "wildcard panic",
			pattern: "user.*",
			topic:   "user.created",
			listen:  func(context.Context, Event) error { panic("listener failed") },
			wantErr: ErrListenerPanic,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := New()
			defer e.Close()
			mustOn(t, e, tt.pattern, tt.listen, Once())

			require.ErrorIs(t, e.Emit(context.Background(), tt.topic, nil), tt.wantErr)

			exact, wildcard := routeCounts(e)
			require.Zero(t, exact)
			require.Zero(t, wildcard)
		})
	}
}

func TestCancelLastListenerConcurrentWithReplacement(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		pattern string
		topic   string
	}{
		{name: "exact", pattern: "evt", topic: "evt"},
		{name: "wildcard", pattern: "user.*", topic: "user.created"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := New()
			defer e.Close()
			for range 100 {
				old := mustOn(t, e, tt.pattern, func(context.Context, Event) error { return nil })

				start := make(chan struct{})
				result := make(chan Subscription, 1)
				errCh := make(chan error, 1)
				var wg sync.WaitGroup
				wg.Go(func() {
					<-start
					sub, err := e.On(tt.pattern, func(context.Context, Event) error { return nil })
					if err != nil {
						errCh <- err
						return
					}
					result <- sub
				})
				wg.Go(func() {
					<-start
					old.Cancel()
				})
				close(start)
				wg.Wait()

				select {
				case err := <-errCh:
					t.Fatal(err)
				default:
				}
				replacement := <-result
				require.NoError(t, e.Emit(context.Background(), tt.topic, nil))
				replacement.Cancel()
			}
		})
	}
}

func routeCounts(e *Emitter) (exact, wildcard int) {
	e.exact.Range(func(any, any) bool {
		exact++
		return true
	})
	if routes := e.wildcard.Load(); routes != nil {
		wildcard = len(*routes)
	}
	return exact, wildcard
}

func TestSubscriptionCancelIdempotent(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	sub, err := e.On("evt", func(context.Context, Event) error { return nil })
	require.NoError(t, err)
	sub.Cancel()
	sub.Cancel() // must be safe
}

func TestWildcardSubscriptionCancel(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var hits int
	sub, err := e.On("user.*", func(context.Context, Event) error {
		hits++
		return nil
	})
	require.NoError(t, err)

	require.NoError(t, e.Emit(context.Background(), "user.created", nil))
	sub.Cancel()
	require.NoError(t, e.Emit(context.Background(), "user.created", nil))
	require.Equal(t, 1, hits)
}

func TestSubscriptionTopic(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	sub, err := e.On("user.*", func(context.Context, Event) error { return nil })
	require.NoError(t, err)
	require.Equal(t, "user.*", sub.Topic())
}

func TestConcurrentEmitAndCancelSafe(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var wg sync.WaitGroup
	subs := make([]Subscription, 0, 32)
	for range 32 {
		s, err := e.On("evt", func(context.Context, Event) error { return nil })
		require.NoError(t, err)
		subs = append(subs, s)
	}

	for range 32 {
		wg.Go(func() {
			for range 100 {
				if err := e.Emit(context.Background(), "evt", nil); err != nil {
					t.Errorf("Emit() error = %v", err)
				}
			}
		})
	}
	for _, s := range subs {
		wg.Go(s.Cancel)
	}
	wg.Wait()
}

func TestPriorityOrdering(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var order []string
	mustOn(t, e, "evt", func(context.Context, Event) error {
		order = append(order, "low")
		return nil
	}, WithPriority(Low))
	mustOn(t, e, "evt", func(context.Context, Event) error {
		order = append(order, "highest")
		return nil
	}, WithPriority(Highest))
	mustOn(t, e, "evt", func(context.Context, Event) error {
		order = append(order, "normal")
		return nil
	})
	mustOn(t, e, "evt", func(context.Context, Event) error {
		order = append(order, "high")
		return nil
	}, WithPriority(High))

	require.NoError(t, e.Emit(context.Background(), "evt", nil))
	if diff := cmp.Diff([]string{"highest", "high", "normal", "low"}, order); diff != "" {
		t.Errorf("priority order mismatch (-want +got):\n%s", diff)
	}
}

func TestEqualPriorityRegistrationOrder(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var order []int
	for i := range 5 {
		_, err := e.On("evt", func(context.Context, Event) error {
			order = append(order, i)
			return nil
		})
		require.NoError(t, err)
	}

	require.NoError(t, e.Emit(context.Background(), "evt", nil))
	if diff := cmp.Diff([]int{0, 1, 2, 3, 4}, order); diff != "" {
		t.Errorf("registration order mismatch (-want +got):\n%s", diff)
	}
}

func TestOnceFiresExactlyOnce(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var count int
	_, err := e.On("evt", func(context.Context, Event) error {
		count++
		return nil
	}, Once())
	require.NoError(t, err)

	for range 5 {
		require.NoError(t, e.Emit(context.Background(), "evt", nil))
	}
	require.Equal(t, 1, count)
}

func TestOnceListenerRemovedAfterError(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	wantErr := errors.New("once failed")
	var calls atomic.Int32
	mustOn(t, e, "evt", func(context.Context, Event) error {
		calls.Add(1)
		return wantErr
	}, Once())

	require.ErrorIs(t, e.Emit(context.Background(), "evt", nil), wantErr)
	require.NoError(t, e.Emit(context.Background(), "evt", nil))
	require.Equal(t, int32(1), calls.Load())
}

func TestOnceListenerRemovedAfterPanic(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var calls atomic.Int32
	mustOn(t, e, "evt", func(context.Context, Event) error {
		calls.Add(1)
		panic("once failed")
	}, Once())

	require.ErrorIs(t, e.Emit(context.Background(), "evt", nil), ErrListenerPanic)
	require.NoError(t, e.Emit(context.Background(), "evt", nil))
	require.Equal(t, int32(1), calls.Load())
}

func TestOnceListenerDoesNotReenterItself(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var calls int
	mustOn(t, e, "evt", func(ctx context.Context, _ Event) error {
		calls++
		if calls == 1 {
			return e.Emit(ctx, "evt", nil)
		}
		return nil
	}, Once())

	require.NoError(t, e.Emit(context.Background(), "evt", nil))
	require.Equal(t, 1, calls)
}

func TestOnceWildcardFiresOnceAcrossMatchingTopics(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var got []string
	mustOn(t, e, "user.*", func(_ context.Context, ev Event) error {
		got = append(got, ev.Topic())
		return nil
	}, Once())

	require.NoError(t, e.Emit(context.Background(), "user.created", nil))
	require.NoError(t, e.Emit(context.Background(), "user.deleted", nil))
	if diff := cmp.Diff([]string{"user.created"}, got); diff != "" {
		t.Errorf("fired topics mismatch (-want +got):\n%s", diff)
	}
}

func TestOnceConcurrentFiresAtMostOnce(t *testing.T) {
	t.Parallel()
	e := New()
	defer e.Close()

	var fired atomic.Int32
	_, err := e.On("evt", func(context.Context, Event) error {
		fired.Add(1)
		return nil
	}, Once())
	require.NoError(t, err)

	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if err := e.Emit(context.Background(), "evt", nil); err != nil {
				t.Errorf("Emit() error = %v", err)
			}
		})
	}
	wg.Wait()
	require.Equal(t, int32(1), fired.Load())
}
