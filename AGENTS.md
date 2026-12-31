# AGENTS.md

## Project

HTTP service for checking phone numbers against advertisers' customer
databases before SMS campaigns.

Stack: Go, PostgreSQL, pgx, goose, Docker Compose, k6.

## Engineering principles

- Keep it simple. Code should be understandable at 3 AM.
- Follow the Google Go Style Guide and idiomatic Go conventions.
- Prioritize correctness, readability and maintainability.
- Prefer explicit behavior and straightforward control flow.
- Avoid unnecessary abstractions, dependencies and architectural layers.
- Do not design for hypothetical future requirements.
- Measure before optimizing.

## Architecture

Modular monolith with manual dependency injection in `cmd/server`.

- `internal/domain` — business entities, rules and invariants.
- `internal/checks` — check creation and result retrieval.
- `internal/processing` — dispatcher, workers, finalization and cleanup.
- `internal/api` — HTTP handlers, request and response models.
- `internal/postgres` — persistence, SQL and transaction implementation.
- `internal/advertiser` — advertiser integration adapter.
- `internal/transaction` — shared transaction manager contract.
- `internal/config` — application configuration.

The domain depends only on the standard library.
Application packages orchestrate business scenarios without depending
on infrastructure implementations.
Define small interfaces on the consumer side.

## Implementation

- Keep business rules in Go, separate from infrastructure.
- Use readable, parameterized SQL.
- Manage transactions through `transaction.Manager` and `context.Context`.
- Never perform external calls inside database transactions.
- Pass time explicitly to domain methods.
- Pass only required configuration to each component.
- Avoid global mutable state and generic utility packages.
- Use standard Go errors, `errors.Is`, `errors.As` and `%w`.
- Log errors once, where they are handled.
- Use structured logging with `slog`.
- Never log phone numbers, public check UUIDs, credentials or secrets.

## Business invariants

- Check each unique phone once per advertiser within a check.
- Offers belonging to the same advertiser share the same result.
- Advertiser quotas are shared across all service instances.
- Reserve tasks and consume quotas atomically.
- Never reserve a task twice or overwrite a terminal status.
- Never interpret a missing or failed result as a new customer.
- Isolate slow and failing advertisers from healthy ones.

## Testing

Follow TDD: Red → Green → Refactor.

- Write a failing test before implementing new behavior.
- Keep each test focused on one observable behavior.
- Prefer readable, deterministic tests with explicit setup.
- Test behavior, not SQL text, internal calls or implementation details.
- Use table-driven tests when they improve readability.
- Avoid arbitrary sleeps and excessive mocking.
- Unit-test business rules in isolation.
- Integration-test critical scenarios against real PostgreSQL.
- Use `testing`, `testify/require` and `testify/assert`.
- Do not chase coverage percentages.

## Change discipline

- Keep changes focused on the requested task.
- Follow existing project conventions.
- Do not refactor unrelated code.
- Remove obsolete code when replacing an implementation.
- Update relevant tests when behavior changes.
- Discuss significant architectural changes before implementing them.

## Commands

- `make test-unit` — run unit tests.
- `make test-integration` — run integration tests.
- `make test` — run unit and integration tests.
- `make lint` — run static analysis.
- `make load-test PROFILE=baseline` — run load tests.

Run relevant tests and lint after changes.
Do not run load tests unless explicitly requested or required by the task.
