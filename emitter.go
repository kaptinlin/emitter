package emitter

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// Emitter is an in-memory pub/sub primitive.
// All configuration is fixed at construction; runtime state changes only
// through On / Emit / Subscription.Cancel / Close.
//
// The zero value of Emitter is not usable; always construct via [New].
type Emitter struct {
	closeMu sync.Mutex // serializes On's final closed check with Close
	// registryMu serializes listener membership changes across exact and wildcard routes.
	// Listener callbacks always run after this lock is released.
	registryMu sync.RWMutex

	exact    sync.Map                    // string -> *bucket (exact patterns, O(1) lookup)
	wildcard atomic.Pointer[[]wildEntry] // copy-on-write list of wildcard patterns

	nextID atomic.Uint64
	closed atomic.Bool
}

// wildEntry is a single wildcard registration; pre-split parts cache avoids
// re-splitting the pattern on every emit.
type wildEntry struct {
	pattern string
	parts   []string
	bucket  *bucket
}

// New constructs an Emitter.
func New() *Emitter {
	return &Emitter{}
}

// On registers listener to receive events whose topic matches pattern.
// Returns a Subscription whose Cancel removes the listener.
//
// pattern must satisfy the topic grammar (see package doc) and may contain
// '*' / '**' wildcards for subscription. Returns ErrInvalidTopicName when
// the pattern is malformed, ErrNilListener when listener is nil, and
// ErrEmitterClosed when the emitter has been closed.
func (e *Emitter) On(pattern string, listener Listener, opts ...ListenerOption) (Subscription, error) {
	if listener == nil {
		return nil, ErrNilListener
	}
	if !isValidTopicName(pattern) {
		return nil, fmt.Errorf("pattern %q: %w", pattern, ErrInvalidTopicName)
	}
	if e.closed.Load() {
		return nil, ErrEmitterClosed
	}

	o := &listenerOpts{}
	for _, opt := range opts {
		if opt != nil {
			opt(o)
		}
	}

	e.closeMu.Lock()
	defer e.closeMu.Unlock()
	if e.closed.Load() {
		return nil, ErrEmitterClosed
	}

	item := &listenerItem{
		id:       e.nextID.Add(1),
		listener: listener,
		priority: o.priority,
		once:     o.once,
		filter:   o.filter,
	}

	e.registryMu.Lock()
	defer e.registryMu.Unlock()

	var route *bucket
	if hasWildcard(pattern) {
		route = e.ensureWildcard(pattern)
	} else {
		route = e.ensureExact(pattern)
	}
	route.add(item)

	return &subscription{emitter: e, route: route, pattern: pattern, id: item.id}, nil
}

// Emit dispatches payload to listeners registered on a pattern that matches topic.
// Listeners run synchronously in priority order; their errors are joined.
//
// topic must be a literal name (no wildcards). Returns ErrNilContext for a nil
// context, ErrEmitterClosed if the emitter is closed, and ErrInvalidTopicName
// for malformed names.
// If ctx is cancelled during dispatch, ctx.Err() is included in the joined result
// and remaining listeners are skipped.
func (e *Emitter) Emit(ctx context.Context, topic string, payload any) error {
	if ctx == nil {
		return ErrNilContext
	}
	if e.closed.Load() {
		return ErrEmitterClosed
	}
	if !isValidTopicName(topic) {
		return fmt.Errorf("topic %q: %w", topic, ErrInvalidTopicName)
	}
	if hasWildcard(topic) {
		return fmt.Errorf("emit topic %q must not contain wildcards: %w", topic, ErrInvalidTopicName)
	}

	ev := &event{topic: topic, payload: payload}
	items := e.matchingListeners(topic)
	return errors.Join(triggerItems(ctx, ev, items)...)
}

// Close prevents further emits. Idempotent — calling Close more than once is safe.
//
// In-flight Emit calls are not interrupted; they complete with whatever listeners
// were already snapshotted. Listeners registered before Close continue to be
// reachable through Subscription.Cancel for cleanup.
func (e *Emitter) Close() {
	e.closeMu.Lock()
	e.closed.Store(true)
	e.closeMu.Unlock()
}

func (e *Emitter) matchingListeners(topic string) []dispatchItem {
	e.registryMu.RLock()
	var items []dispatchItem
	if v, ok := e.exact.Load(topic); ok {
		items = append(items, v.(*bucket).snapshot()...)
	}

	cur := e.wildcard.Load()
	if cur != nil && len(*cur) > 0 {
		subjectParts := strings.Split(topic, ".")
		for _, w := range *cur {
			if matchParts(w.parts, subjectParts, 0, 0) {
				items = append(items, w.bucket.snapshot()...)
			}
		}
	}
	e.registryMu.RUnlock()

	if len(items) > 1 {
		slices.SortStableFunc(items, func(a, b dispatchItem) int {
			switch {
			case a.item.priority > b.item.priority:
				return -1
			case a.item.priority < b.item.priority:
				return 1
			case a.item.id < b.item.id:
				return -1
			case a.item.id > b.item.id:
				return 1
			default:
				return 0
			}
		})
	}
	return items
}

func (e *Emitter) ensureExact(pattern string) *bucket {
	if v, ok := e.exact.Load(pattern); ok {
		return v.(*bucket)
	}
	nb := newBucket()
	nb.owner = e
	nb.pattern = pattern
	actual, _ := e.exact.LoadOrStore(pattern, nb)
	return actual.(*bucket)
}

func (e *Emitter) ensureWildcard(pattern string) *bucket {
	cur := e.wildcard.Load()
	if cur != nil {
		for _, w := range *cur {
			if w.pattern == pattern {
				return w.bucket
			}
		}
	}

	nb := newBucket()
	nb.owner = e
	nb.pattern = pattern
	nb.wildcard = true
	var prev []wildEntry
	if cur != nil {
		prev = *cur
	}
	entry := wildEntry{
		pattern: pattern,
		parts:   strings.Split(pattern, "."),
		bucket:  nb,
	}
	next := append(slices.Clone(prev), entry)
	e.wildcard.Store(&next)
	return nb
}

func (e *Emitter) detach(route *bucket, ids ...uint64) {
	e.registryMu.Lock()
	defer e.registryMu.Unlock()

	if !route.removeMany(ids) {
		return
	}
	if !route.wildcard {
		e.exact.CompareAndDelete(route.pattern, route)
		return
	}

	cur := e.wildcard.Load()
	if cur == nil {
		return
	}
	next := slices.DeleteFunc(slices.Clone(*cur), func(entry wildEntry) bool {
		return entry.bucket == route
	})
	e.wildcard.Store(&next)
}
