# Tracing Design

## Trace Context Propagation Strategy

### Q1: Which option for use cases? Why?

**Option A, `context.Context`, is the correct propagation mechanism for use cases.**

In Go, request-scoped metadata already belongs in `context.Context`: deadlines, cancellation, auth, and trace context all travel through the same API. OpenTelemetry also stores the active span in context, so introducing a separate `TraceContext` parameter would duplicate the platform convention and pollute every signature.

The implementation uses **Option A plus a decorator**:

- The outer `TracedUseCaseDecorator` owns span lifecycle.
- The inner use case stays focused on orchestration.
- The use case can still read the current span from `ctx` when it needs to add domain-relevant attributes or events.

This is the right split for Clean Architecture: the dependency is on the Go standard context contract, not on a custom tracing abstraction.

### Why not Option B?

- It leaks tracing into every function signature.
- Every intermediate call must forward a tracing-specific parameter even if it does not care about it.
- It solves a problem `context.Context` already solves.

### Why not Option C alone?

Option C is necessary for span lifecycle management, but insufficient by itself. The decorator can start and finish spans, yet the use case still needs access to the active span if it wants to annotate business-relevant milestones. That is why the practical answer is:

**Option A for propagation, Option C for lifecycle.**

## Current Tracing Rules

The implementation in `observability/tracing.go` follows these rules:

- Span names are low-cardinality: `usecase.CreateOrder`, `repo.order.update`.
- IDs are attributes, not part of span names.
- Identifiers used in traces are non-PII internal IDs. Sensitive data should be redacted or hashed in production.
- Success spans are left `Unset`; only errors set status to `Error`.
- Errors are recorded with `RecordError`, and `error.type` is added as a span attribute.
- Panics are recorded, marked as panics, and then re-panicked so the process behavior remains correct.

> That last point matters: observability code must not hide faults.

## Q2: Which option for domain methods? Why?

**None of the options that inject tracing into the domain are acceptable.**

The domain layer must stay pure:

- no `context.Context`
- no `trace.Span`
- no infrastructure imports
- no OpenTelemetry types

The domain should express business state transitions, not observability concerns.

```go
func (o *Order) Complete() error {
	if o.Status != OrderStatusConfirmed {
		return ErrInvalidStatusTransition
	}
	o.Status = OrderStatusCompleted
	return nil
}
```

Tracing must happen around the domain method, not inside it.

## Q3: Which option for repository methods?

**Option A again: use `context.Context`.**

Repository methods already need context for deadlines and cancellation, so trace propagation comes for free. The repository implementation should not manually create spans inside every method body; the cleaner approach is a `TracedRepository` decorator that wraps the repository boundary.

That keeps persistence logic focused on SQL/data access while still producing child spans for repository work.

## Q4: How do you trace a domain method without passing context to it?

There are two clean approaches.

### Approach 1: Wrap-and-observe

The application layer creates a span immediately around the domain call.

```go
ctx, span := tracer.Start(ctx, "domain.Order.Complete")
defer span.End()

if err := order.Complete(); err != nil {
	span.RecordError(err)
	span.SetStatus(codes.Error, "ErrInvalidStatusTransition")
	return err
}
```

This is usually the default choice because it is simple and explicit.

### Approach 2: Domain events

The domain emits plain data, and the application layer translates that into trace events.

```go
type DomainEvent struct {
	Name       string
	Attributes map[string]any
	OccurredAt time.Time
}
```

That is what `RecordDomainEvents` in `observability/tracing.go` supports. It converts pure domain data into trace events, sorts attributes for deterministic output, and can preserve an explicit event timestamp.

### Recommendation

- Use **wrap-and-observe** for most services.
- Use **domain events** when multiple observers need the same signal: tracing, audit, metrics, analytics, or an outbox.

## Implementation Notes

### `TracedUseCaseDecorator`

Responsibilities:

- start a use-case span
- tag it with low-cardinality metadata such as `app.layer` and `app.use_case`
- record errors and panics consistently
- pass the enriched context to the inner use case

### `TracedRepository`

Responsibilities:

- create child spans for repository operations
- keep entity names low-cardinality
- attach entity IDs as trace attributes, not metric labels
- record errors and panics consistently

### `RecordDomainEvents`

Responsibilities:

- translate pure domain events into trace events
- keep the domain free of OpenTelemetry imports
- allow richer event attributes than `map[string]string`

## Summary

The design choice is:

- `context.Context` for propagation
- decorators for span lifecycle
- pure domain methods
- domain events only as plain data

That combination is the cleanest fit for Go, Clean Architecture, and current OpenTelemetry guidance.
