# Answers

## Q1: How do you trace domain operations without passing context?

The domain must stay pure. That means:

- no `context.Context`
- no `trace.Span`
- no OpenTelemetry imports
- no observability-specific abstractions

There are two correct approaches.

### Approach 1: Wrap-and-observe in the application layer

The application layer starts a span around the domain call.

```go
ctx, span := tracer.Start(ctx, "domain.Order.Complete")
defer span.End()

if err := order.Complete(); err != nil {
	span.RecordError(err)
	span.SetStatus(codes.Error, "ErrInvalidStatusTransition")
	return err
}
```

**Why this is good:**

- simple
- explicit
- no domain changes
- fits most services

**Tradeoff:** if many use cases call the same domain method, each caller must wrap it.

### Approach 2: Domain events

The domain returns plain events:

```go
type DomainEvent struct {
	Name       string
	Attributes map[string]any
	OccurredAt time.Time
}
```

The application layer then translates those events into traces, logs, metrics, audit rows, or outbox messages.

**Why this is good:**

- still keeps the domain pure
- supports multiple observers from one business signal
- works well for audit-heavy or event-driven systems

**Tradeoff:** more complexity and broader return contracts.

### Recommendation

Use **wrap-and-observe** by default. Move to **domain events** when the same state transition needs to feed multiple downstream concerns.

## Q2: Mock vs real — specific examples

### Example where mocking is the right choice

You are testing this orchestration rule:

- retrieve order
- call `Complete()`
- if `Complete()` fails, do **not** call `repo.Update`

That is a pure logic decision. A mock repository is correct because the test is about branching and call ordering, not about SQL.

### Example where mocking hides a real bug

A mock repository happily returns success:

```go
mockRepo.On("Update", mock.Anything, mock.Anything).Return(nil)
```

But the real SQL uses the wrong column name while the schema now uses `account_id`.

The unit test passes.

Production fails.

Only a real integration test against the current schema can catch that mismatch.

### Example where you need both

Suppose `TransferOrder`:

1. updates the order
2. inserts an audit log
3. should roll back both if step 2 fails

You want:

- a **unit test** to prove the orchestration returns the right error
- an **integration test** to prove the transaction actually rolls back in MySQL

That is the pattern throughout this assessment: mocks for logic, real infrastructure for boundaries.

## Q3: "Order was charged but shows as failed" — debugging workflow

This is an observability triage problem.

### Logs that matter

You want logs that show:

- charge attempt started
- charge provider response received
- order status update attempted
- order status update failed or succeeded
- final response returned to caller

All of those logs must share `trace_id`.

### Traces that matter

The trace should clearly show:

- use case span
- payment dependency span
- repository update span

The likely pattern is:

1. payment span succeeds
2. repository update span fails
3. outer use case span ends with error

That immediately narrows the problem to "charged externally, failed locally."

### Metrics that matter

The strongest metrics are:

- `orders_charged_but_failed_total`
- `payment_attempts_total{status="success"}`
- `orders_created_total{status="success"}`
- repository failure and latency metrics

If successful charges rise while successful order completions lag behind, you have a reconciliation problem.

### Alerts

You want at least:

1. direct inconsistency alert on `orders_charged_but_failed_total`
2. divergence alert between successful charges and successful order completions
3. latency/error alert on the repository update path

### Root-cause expectation

This usually means one of:

- missing local transaction boundary
- missing outbox or saga compensation
- idempotency/retry issue after payment success
- persistence failure after a successful external side effect

## Q4: How do you test the outbox pattern end to end without flaky timing?

Do **not** test it with `time.Sleep`.

That is the wrong tool because it either:

- makes the test slow on the happy path, or
- makes it flaky on slow CI machines

### Correct strategy

Use a deterministic completion signal.

Examples:

- worker writes to a test-only `processed` channel
- worker exposes a hook callback in tests
- test polls for a specific database state with a bounded context timeout

### What the test should prove

1. aggregate row and outbox row are written in the same DB transaction
2. worker reads the outbox row
3. worker publishes the message
4. worker marks the row processed
5. test observes completion through a deterministic signal, not a sleep

### Why this is non-flaky

- explicit timeout bounds the test
- deterministic condition ends the wait early
- no assumption about how fast the machine is

That is the same philosophy used in the integration tests in this repo: reset state, wait on concrete conditions, and use request counts or database state instead of arbitrary sleeps.

## Q5: Why does the time-dependent test fail, and how do you fix it?

The failure happens because `time.Now()` is called twice:

```go
order.CreatedAt = time.Now()
assert.Equal(t, time.Now(), order.CreatedAt)
```

Those two values are never truly the same moment. On top of that, Go `time.Time` values may carry a monotonic clock component, so equality is even stricter than many people expect.

### The correct fix

Inject a clock:

```go
type Clock interface {
	Now() time.Time
}
```

Use:

- `RealClock` in production
- `FixedClock` in tests

Then the code under test becomes deterministic:

```go
fixed := time.Date(2025, 6, 15, 12, 0, 0, 0, time.UTC)
clock := FixedClock{FixedTime: fixed}
```

Now assertions compare against a value fully controlled by the test.

### Why this matters beyond business code

The same abstraction is useful in observability wrappers too. If you want deterministic timing assertions around decorators, a clock interface is the cleanest tool.
