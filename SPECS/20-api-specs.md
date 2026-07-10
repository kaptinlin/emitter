# API and Dispatch Contracts

## Overview

`emitter` is an in-process pub/sub primitive. The root module owns synchronous dispatch, topic matching, listener ordering, cancellation, panic recovery, and typed helper contracts. The `pool/` sibling module owns bounded fire-and-forget asynchronous submission.

The public surface stays small because every exported symbol is a long-term promise.

## Concept Model

### Emitter

- **Definition**: The concrete owner of topic routing, listener registration, synchronous emission, and closed lifecycle.
- **Construction**: Callers construct it with `New()`.
- **Invariants**: The zero value is not usable; all public methods are safe for concurrent use after construction.
- **Excludes**: Runtime reconfiguration, async dispatch knobs, broker behavior, retries, replay, transports, and generic bus state.

### Event

- **Definition**: A callback-local view delivered to a listener for one emission.
- **Includes**: The emitted topic, the emitted payload, and `Stop()` for current-emission short-circuiting.
- **Excludes**: Cross-goroutine control, listener-retained lifecycle, or a public stopped-state query.
- **Invariants**: The emitter does not mutate the payload. `Stop()` affects only the remaining listeners in the current emission and should be called before the listener returns.

### Listener Snapshot

- **Definition**: The ordered listener set captured for a single emission before listener callbacks run.
- **Invariants**: Exact and wildcard membership is captured under one registry read boundary. Registering or cancelling listeners inside a listener affects later emissions, not the current snapshot. Sorting and callbacks happen after releasing registry and route locks; the merged snapshot is ordered by priority, then registration order.

### Route Lifecycle

- **Definition**: One exact or wildcard pattern route owns its current listener set.
- **Invariants**: `On`, `Subscription.Cancel`, and `Once` cleanup share the emitter-owned membership boundary. Removing the final listener removes the route. Route removal compares identity, so a stale subscription cannot remove a replacement route registered with the same pattern.

### Once Listener

- **Definition**: A listener registered with `Once()` that may execute at most one time across matching emissions.
- **Invariants**: Consumption happens before listener invocation. Success, returned error, recovered panic, concurrent emission, and same-topic reentrant emission all observe at-most-once behavior.
- **Typed mismatch**: A `Subscribe[T]` payload mismatch does not consume a `Once()` listener.

### Pool

- **Definition**: A bounded asynchronous submitter over an `Emitter` in the `pool/` sibling module.
- **Includes**: Worker limit, queue limit, non-blocking submission, close lifecycle, queue-full error, closed error, and instance logger configuration.
- **Excludes**: Futures, result channels, retries, metrics, tracing, hooks, exposed `pond` types, and root-module async configuration.

## Contracts

### Root Constructor

`New()` has no options. Empty root constructor options are forbidden because they create a public promise without behavior. Listener options remain because `WithPriority`, `Once`, and typed payload filtering have concrete dispatch semantics.

### Emit Failure Semantics

- `Emit(nil, topic, payload)` returns `ErrNilContext`.
- Invalid topics return errors wrapping `ErrInvalidTopicName`.
- Emitting after `Close()` returns `ErrEmitterClosed`.
- Listener errors are joined with `errors.Join`.
- Listener panics are recovered as `*PanicError` and match `ErrListenerPanic`.
- Context cancellation during dispatch joins `ctx.Err()` and skips remaining listeners.

### Typed Helpers

`Subscribe[T]` and `Publish[T]` keep the emitter untyped while giving caller-side type checks. A payload whose dynamic type does not match `T` returns an error wrapping `ErrPayloadType`, does not invoke the typed callback, and does not consume `Once()`.

### Pool Submission Semantics

- `Submit(nil, ...)` returns `emitter.ErrNilContext`.
- A nil emitter returns `emitter.ErrNilEmitter` before the job is accepted.
- Already-canceled contexts return `ctx.Err()` before enqueue.
- Live saturation returns `ErrPoolFull`.
- Submission after `Close()` returns `ErrPoolClosed`.
- `Close()` is idempotent and waits for accepted work.
- Every successful `Submit` is part of the accepted set drained by `Close`, including submissions racing with shutdown.
- Listener errors remain asynchronous and are logged through the pool's configured logger.

### Pool Logger Configuration

`pool.New(maxWorkers, maxQueue, pool.WithLogger(logger))` configures listener-error logging for one pool. Passing nil to `WithLogger` keeps the default logger. Runtime logger setters are forbidden.

### Topic Matching

`*` matches exactly one segment. `**` matches zero or more segments. Valid repeated or interior `**` patterns are part of the grammar. Matching must not recurse with input depth. Matcher rewrites require differential agreement with the independent test oracle, structured fuzz coverage, and representative benchmark evidence.

### Verification

`task fix` owns source formatting and module-file updates. `task verify` is a read-only gate across the root and pool modules: it detects formatting and module drift without rewriting the working tree, and dependency resolution runs in module-readonly mode.

## Forbidden

- Do not add empty option surfaces or placeholder extension points.
- Do not move async dispatch into the root module.
- Do not expose internal types such as `bucket`, `event`, `wildEntry`, `listenerItem`, or the concrete subscription struct.
- Do not make `Event.Stop()` atomic or cross-goroutine-safe unless the Event lifecycle contract is deliberately redesigned.
- Do not replace wildcard routing with trie or index structures without benchmark evidence.
- Do not add pool futures, result channels, retries, hooks, metrics, tracing, status APIs, or `pond` escape hatches.
- Do not add tests that only mirror this spec's prose when behavior tests already prove the contract.

## Acceptance Criteria

- `task test` and `task lint` pass across the root and pool modules.
- `task test-fuzz` passes when topic grammar or matching code changes.
- Public error contracts are tested with `errors.Is` or `errors.As`, not string matching.
- Public dispatch contracts are tested through `Emitter`, not only through internal buckets.
- README, CLAUDE/AGENTS, examples, and package docs describe the same public surface.
- `task verify` leaves clean and pre-dirty working trees byte-for-byte unchanged.
