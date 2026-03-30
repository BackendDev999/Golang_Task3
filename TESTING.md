# Testing Strategy

## The Test Pyramid for This Service

The right strategy is not "mock everything" or "run everything end to end." It is a layered pyramid with clear responsibilities.

| Level | What to test | What to mock | Why |
| --- | --- | --- | --- |
| Unit | Domain rules, orchestration decisions, error branching, retry policy decisions, clock-driven behavior | Repository interfaces, external clients, clock | Fast feedback for pure logic |
| Integration | SQL behavior, schema constraints, transaction behavior, HTTP client behavior against a realistic API double | Nothing at the boundary under test | Catches real serialization/protocol/schema bugs |
| E2E | Full HTTP request flow, real DB + background workers + external service wiring | Nothing | Validates production wiring on critical paths |

## What to Test vs What to Mock

### Unit tests

Use mocks when the question is:

- did the use case call the right collaborator?
- did it stop after the first failure?
- did it avoid calling `Update` after a domain validation error?
- did retry policy classify a failure as retryable or permanent?

That is logic, not infrastructure.

### Integration tests

Use real infrastructure when the question is:

- does the SQL actually work?
- do database constraints behave as expected?
- does a transaction really roll back?
- does the HTTP client send the right body and headers?
- does timeout behavior hold up against a real HTTP server?

That is exactly what the current integration suite covers.

## Repository Integration Strategy

`testing/setup/testcontainers.go` and `testing/integration/order_repo_test.go` are designed to validate the database boundary through a real repository implementation, not just exercise happy-path SQL.

### What the setup now guarantees

- MySQL starts behind a real `wait.ForSQL` health check.
- Schema is applied statement-by-statement rather than as a fragile multi-statement string.
- The schema includes meaningful constraints:
  - non-empty `account_id`
  - non-negative totals
  - constrained order status values
  - foreign key from audit logs to orders
- Subtests are isolated with truncation inside a cleanup transaction.

### What the repository integration tests now verify

- `Retrieve` and `Update` are the primary subjects under test
- insert and retrieve round-trip
- update changes only intended columns
- missing rows return `sql.ErrNoRows`
- duplicate primary keys fail
- failed audit log insert causes rollback of the order update
- audit logs persist all expected fields
- concurrent updates respect row locking
- `NULL`, empty strings, and negative totals are rejected
- max-length boundary values and zero totals still work

Direct SQL is still used, but only where it adds value for integration coverage:

- seeding initial rows
- forcing specific schema failures
- verifying final persisted state after repository calls

That is the right coverage for the persistence boundary.

## External API Integration Strategy

`testing/integration/payment_client_test.go` validates the HTTP client boundary using WireMock.

### What the WireMock setup now guarantees

- pinned WireMock image version
- explicit admin health check before tests start
- full reset between subtests, including request journal
- request counting through the admin API

### What the payment client tests now verify

- successful charge response parsing
- permanent `400` failures are not retried
- `500` failures retry up to the configured limit, then fail clearly
- transient failures can recover after retries
- timeout behavior returns a real timeout error
- malformed JSON responses surface decoding errors
- request method, path, headers, body, and idempotency key are correct

That moves the test from `did my mock return JSON?` to `does my real client behave correctly at the HTTP boundary?`

## Retry and Idempotency

Retry tests are only meaningful if the request is safe to replay. The payment client now sends an `Idempotency-Key` header based on `OrderID`, which is the right guardrail for retrying charge attempts.

Without that, retrying after ambiguous failures could double-charge a customer.

## Making Tests Non-Flaky

The design avoids the classic flaky-test traps.

### Database tests

- Each subtest starts from a clean schema state.
- Timeouts are explicit via `context.WithTimeout`.
- Atomicity is proven by observing final database state, not by assuming rollback worked.

### External API tests

- WireMock state is reset between subtests.
- Retry behavior is asserted using request counts, not guesswork.
- Timeout tests use a large enough gap between client timeout and server delay to avoid edge jitter.

### General rule

Do not rely on `time.Sleep` when you can wait on:

- a database condition
- a request count
- a channel signal
- a context deadline

## E2E Tests

The project does not implement full E2E tests, which is reasonable for this assessment. In a production service, the next layer would be a small number of critical-path E2E tests covering:

- create order happy path
- payment failure path
- charged-but-failed recovery path
- outbox publication path

Those tests should be few and expensive, not the bulk of the suite.

## Summary

The testing strategy is:

- unit tests for business logic decisions
- integration tests for real boundaries
- a thin E2E layer for production wiring

Mocks are valuable, but only in the layer where the question is about logic. At the boundary, real infrastructure is the correct tool.
