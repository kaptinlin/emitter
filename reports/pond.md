# pond v1.9.2: concurrent TrySubmit and StopAndWait race

## Dependency

- Module: `github.com/alitto/pond`
- Version: `v1.9.2`
- Locked by: `pool/go.mod`

## Trigger

Call `(*pond.WorkerPool).TrySubmit` concurrently with
`(*pond.WorkerPool).StopAndWait`. The emitter pool adapter exposed this when
`Pool.Submit` raced with `Pool.Close`.

Relevant dependency paths:

- `$GOMODCACHE/github.com/alitto/pond@v1.9.2/pond.go:228-280`
- `$GOMODCACHE/github.com/alitto/pond@v1.9.2/pond.go:333-379`

## Expected

Concurrent admission and graceful shutdown are race-free. A successful
`TrySubmit` belongs to the set drained by `StopAndWait`; a rejected submission
returns false without touching a WaitGroup after shutdown has begun.

## Actual

The race detector reports `TrySubmit` calling `tasksWaitGroup.Add(1)` while
`StopAndWait` calls `tasksWaitGroup.Wait()`. The stopped flag check occurs
before `Add`, so the operations are not one linearized admission transaction.

Reproduction in this repository:

```sh
cd pool
GOWORK=off go test -race -run '^TestPoolConcurrentSubmitAndCloseDrainsAcceptedJobs$' -count=1 .
```

Before the adapter fix, the command reported a data race between `pond.go:229`
and `pond.go:334`.

## Non-Code Workaround

Callers can serialize the last submission with shutdown so no `TrySubmit` is
in progress when `StopAndWait` starts. The emitter pool adapter now owns this
serialization at its admission boundary; it does not reimplement pond's queue
or worker lifecycle.
