# Metrics Design

## Metrics for Order Processing

The implementation separates **business metrics** from **operational metrics**.

### Business metrics

```text
orders_created_total{status, customer_tier}
payment_attempts_total{status, method}
order_transfers_total{status}
orders_charged_but_failed_total
```

These answer product and reliability questions such as:

- are orders being created successfully?
- are payment failures rising?
- are transfers failing?
- are we charging customers without completing the order?

### Operational metrics

```text
use_case_executions_total{use_case, status}
repository_operations_total{operation, status}
use_case_in_flight{use_case}
order_processing_duration_seconds{use_case}
repo_operation_duration_seconds{operation}
external_call_duration_seconds{dependency, method, outcome}
orders_pending_count
bulk_processing_active_workers
```

These answer engineering questions such as:

- which use case is failing?
- are repository writes slow?
- how many use cases are in flight?
- is a dependency causing latency or retries?

## Q1: Where do you instrument?

Instrument at the **boundary layer**, not inside domain logic.

### Use case boundary

Use a decorator for:

- duration
- execution counts
- failure counts
- in-flight requests
- exemplar attachment

That is what `MetricsUseCaseDecorator` now does.

### Repository boundary

Use a repository decorator for:

- latency
- operation counts
- failure counts

That is what `MetricsRepository` now does.

### Infrastructure layer

Use direct instrumentation for:

- queue depth
- worker pool size
- connection pool state
- external dependency call latency

## Bucket Strategy

Bucket choice should match the latency domain being measured.

### `order_processing_duration_seconds`

Buckets span low milliseconds to 10 seconds:

- fast happy-path requests are captured in the left buckets
- slower workflows and retries still fit in the right tail
- the histogram stays useful for p50, p95, and p99

### `repo_operation_duration_seconds`

Repository work usually sits in the low-millisecond to low-second range, so the buckets are tighter and start smaller than the use-case histogram.

### `external_call_duration_seconds`

External calls need a wider tail because network and third-party latency are less predictable than in-process code.

The main rule is: **pick buckets around expected SLO boundaries**, not arbitrary round numbers.

## Q2: Cardinality explosion — why and how to fix?

### The failure mode

This is wrong:

```go
orderDuration.WithLabelValues(orderID, accountID, productID).Observe(duration)
```

It creates a separate time series for every unique ID combination. That is how Prometheus memory usage explodes and dashboards become unusable.

### The fix

Use bounded labels:

```go
orderDuration.WithLabelValues(customerTier, operation).Observe(duration)
```

Good labels are things like:

- `status`
- `customer_tier`
- `use_case`
- `operation`
- `dependency`

Bad labels are things like:

- `order_id`
- `account_id`
- `product_id`
- `session_id`
- `email`

### Where do the IDs go?

Into traces and logs, not metric labels.

Metrics answer:

- how often?
- how slow?
- how many?

Traces answer:

- which exact order?
- which account?
- which dependency call?

## Q3: How do you correlate metrics with traces?

### Exemplars

The implementation attaches a `trace_id` exemplar to histogram observations when a trace is present and the Prometheus observer supports exemplars.

That gives the ideal operational path:

1. see a slow bucket in a dashboard
2. click the exemplar
3. jump directly to the trace for that latency sample

### Consistent naming

The same low-cardinality names should appear across signals:

- metric label: `use_case="CreateOrder"`
- trace span: `usecase.CreateOrder`
- log field: `use_case="CreateOrder"`

### Error correlation

When a request fails:

- metrics show rate or latency change
- traces show execution path and failing span
- logs show error message, error type, and stack for panics

That combination is much stronger than any one signal alone.

## Current Implementation Notes

### `MetricSet`

The collectors are grouped under `MetricSet`, with `DefaultMetrics` bound to the default Prometheus registerer. This is cleaner than scattering unrelated global registrations across the package and still keeps the API easy to use.

### `MetricsUseCaseDecorator`

It now records:

- business counter
- generic operational execution counter
- in-flight gauge
- histogram latency
- panic outcome

It also supports a `Clock` so timing behavior can be deterministic in tests.

### `MetricsRepository`

It records both:

- `repository_operations_total`
- `repo_operation_duration_seconds`

and marks success, failure, or panic separately.

## Clock Abstraction

The `Clock` interface exists so code that depends on time can be deterministic in tests:

```go
type Clock interface {
	Now() time.Time
}
```

`RealClock` is for production, `FixedClock` is for tests.

This matters both for business code and for observability wrappers that measure durations during unit tests.

## Summary

The design choice is:

- decorators for boundary instrumentation
- separate business and operational metrics
- bounded labels only
- exemplars for trace correlation
- explicit clock abstraction for deterministic tests

That is the right shape for Prometheus in a real order-processing service.
