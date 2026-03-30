# Logging Strategy

## Where Should Logging Happen?

### Q1: Which option maintains Clean Architecture?

**Option C, the decorator pattern, is the correct default for operational logging.**

Operational logging is cross-cutting behavior:

- start/finish logs
- error logs
- duration logs
- panic logs
- trace correlation fields

In the current implementation, that means concise structured events such as:

- `use_case.start`
- `use_case.error`
- `use_case.complete`
- `use_case.panic`

It does not dump full request or response payloads.

Those concerns should live at the boundary, not inside the business orchestration itself.

That is why the implementation uses `LoggingUseCaseDecorator` in `observability/logging.go`.

### Why not log directly in the use case?

If the use case logs its own start/completion/error events:

- the orchestration code becomes noisy
- tests must care about log side effects
- business code becomes coupled to logging shape

That is the wrong tradeoff for routine operational logs.

### When is logging in the use case acceptable?

When the log is **business-significant**, not merely operational.

Examples:

- `order transferred from account A to account B`
- `refund issued for order X`
- `payment captured for order Y`

Those are closer to audit signals than infrastructure signals. Even then, the cleaner design is usually to emit a domain event and let an observer translate it into logs, traces, metrics, or audit records.

## Business Logs vs Operational Logs

### Operational logs

These answer: **how is the system behaving?**

Examples:

- use case started
- use case failed
- request timed out
- dependency call retried
- panic occurred in application layer

These belong in decorators, middleware, and infrastructure code.

### Business logs

These answer: **what did the business do?**

Examples:

- order created
- order transferred
- payment captured
- refund issued

These may originate from the application layer because they represent business facts, not engineering diagnostics.

### The practical rule

If deleting the log line changes only observability, it is operational.

If deleting the log line changes the business record or audit trail, it is business-significant.

## PII Redaction Strategy

The logging implementation uses three layers of protection.

### 1. Field-name redaction at the handler boundary

`RedactingHandler` redacts based on exact sensitive keys and common key fragments such as:

- `password`
- `secret`
- `token`
- `authorization`
- `email`
- `phone`
- `card`
- `ssn`

This catches the most common structured logging mistakes before the record is emitted.

### 2. Value-derived masking

The handler also masks obviously sensitive strings even if the key is not perfect:

- email addresses
- card-like numbers that pass a Luhn check
- bearer tokens

This is a defense-in-depth layer. It is not a substitute for disciplined logging, but it catches common mistakes.

### 3. Type-based redaction with `slog.LogValuer`

Sensitive domain types can redact themselves regardless of the field name:

```go
type (
	Email string
	Phone string
)