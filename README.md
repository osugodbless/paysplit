# PaySplit

## Configuration

The API reads environment variables, plus a `.env` file in the working directory if there is one. Variables already set in the environment take priority. Copy `.env.example` to `.env` and fill it in.

| Variable | Required | Default | Notes |
| --- | --- | --- | --- |
| `DB_URL` | yes | | PostgreSQL connection URL |
| `PAYSTACK_SECRET_KEY` | yes | | Must be a test key (`sk_test_...`). A live key stops startup |
| `APP_HOST` | no | `localhost` | |
| `APP_PORT` | no | `8080` | 1 to 65535 |
| `APP_ENVIRONMENT` | no | `development` | |
| `APP_VERSION` | no | `1.0.0` | |
| `LOG_LEVEL` | no | `info` | `debug`, `info`, `warn` or `error` |
| `CORS_ALLOWED_ORIGINS` | no | none | Comma-separated browser origins allowed to call the API, such as `https://app.example.com`. Exact `scheme://host[:port]` only, no wildcard |
| `MAIL_DRIVER` | no | `log` | `log` logs emails instead of sending; `resend` sends through Resend |
| `RESEND_API_KEY` | with `resend` | | Resend API key (`re_...`) |
| `MAIL_FROM` | with `resend` | | Sender, such as `PaySplit <no-reply@example.com>`. The domain must be verified in Resend |

At startup, every variable is checked. If any are missing or invalid, the API exits and lists all of the problems in one log line. Error messages never include a secret's value.

### Logs

Logs are JSON lines on stdout. Before a line is written, values under keys that look secret are replaced with `[REDACTED]`. Those keys include passwords, tokens, keys, signatures, cookies, authorization headers, database URLs, BVN, NIN, OTP and PIN. Account numbers keep only their last four digits.

Redaction works on keys only. It can't see inside a struct passed with `slog.Any`, a map, or the text of an error message. Log individual fields, and give any type that holds sensitive data a `LogValue` method (see `config.Secret`).

## HTTP API

### Responses

Every response body is a JSON envelope with exactly one key.

Success:

```json
{"data": {"id": "0193f0a2-7c1e-7b55-9d2a-3f4e5a6b7c8d", "email": "ada@example.com"}}
```

Failure:

```json
{"error": {"code": "invalid_input", "message": "one or more fields are invalid", "request_id": "5f0c7a52-0a3e-4f0e-9b8b-8f4b3f2d1c6a", "fields": {"email": "Email address is not valid"}}}
```

- `code` is stable. Clients should switch on it, never on `message`, which may change.
- `request_id` matches the `X-Request-ID` response header and the server logs. A client may send its own `X-Request-ID` (1 to 64 characters from `A-Z a-z 0-9 . _ : -`); anything else is replaced with a new UUID.
- `fields` appears only on validation errors.

Errors map to statuses by kind (`internal/contracts/errors.go`):

| Status | When | Example `code` |
| --- | --- | --- |
| 400 | Invalid fields or a malformed body | `invalid_input`, `malformed_body` |
| 401 | Not signed in, or wrong credentials | `invalid_credentials` |
| 403 | Signed in, but not allowed | `forbidden` |
| 404 | No such resource or route | `not_found`, `user_not_found` |
| 405 | Route exists, method doesn't (`Allow` header lists the methods) | `method_not_allowed` |
| 409 | Clashes with current state | `user_already_exists` |
| 413 | Body over 1 MiB | `body_too_large` |
| 415 | `Content-Type` is not `application/json` | `unsupported_media_type` |
| 422 | Well formed, but a product rule forbids it | `business_rule_violated` |
| 429 | Too many requests | `rate_limited` |
| 500 | Anything unexpected. The detail is logged, never sent | `internal_error` |
| 503 | The request ran out of time (8s), or `/v1/readyz` failed | `timeout`, `not_ready` |

Request bodies must be `Content-Type: application/json`, a single JSON object with no unknown fields, and at most 1 MiB.

### API docs

- **Spec:** [`api/openapi.yaml`](api/openapi.yaml) (and `.json`), OpenAPI 3.1, generated from the `swag` annotations on each handler. Run `make docs` after changing a route or its annotations, and commit the result; never edit `api/` by hand. CI runs `make docs-check` and fails when the committed spec is stale, and a test fails when a served route is undocumented.
- **Postman:** import [`postman/paysplit.postman_collection.json`](postman/paysplit.postman_collection.json) and an environment from `postman/` (`local` sets `baseUrl` to `http://localhost:8080`; fill in `baseUrl` in `production`). In Postman: **Import**, choose the files, then pick the environment at the top right. Each request checks its status and the envelope shape.

### Health checks

Every route, health checks included, is under `/v1/`. The API refuses to start if a module registers a route outside it.

- `GET /v1/healthz`: liveness. `200` whenever the process can serve HTTP; it never checks the database, so a database outage doesn't get the process restarted.
- `GET /v1/readyz`: readiness. `200` when the database answers a ping within 2s, otherwise `503 not_ready`. The reason is logged, not returned.

### Accounts

`POST /v1/auth/signup` registers a user:

```sh
curl -X POST localhost:8080/v1/auth/signup -H 'Content-Type: application/json' -d '{
  "first_name": "Ada", "last_name": "Lovelace", "email": "ada@example.com",
  "password": "correct-horse-battery", "confirm_password": "correct-horse-battery"}'
# 202 {"data":{"message":"Check your email to continue."}}
```

- **Same answer for every valid request:** a new email and a registered one (in any letter case) both get that `202` and take about as long, so the endpoint doesn't reveal which emails have accounts. A new email creates the account and queues a welcome notice. A registered one creates nothing; its owner gets a security alert, at most once a day.
- **Passwords:** 8 characters to 72 bytes (bcrypt reads no more), not one of about 2,000 common passwords (`internal/modules/auth/common_passwords.txt`), and not the email or the part before `@`. Hashed with bcrypt at cost 12.
- **Errors:** invalid fields return `400 invalid_input`, with a message per field in `fields`. Every problem is reported at once.
- **Login:** `POST /v1/login` (email, password) returns the user; an unknown email and a wrong password get the same `401 invalid_credentials`. Sessions come later.

### Middleware

Every request passes through, outermost first: request ID, access log (method, path without the query string, status, bytes, duration, client IP, request ID), panic recovery (500 envelope, stack logged), security headers (`no-store`, `nosniff`, HSTS, deny framing), CORS (only for `CORS_ALLOWED_ORIGINS`, never with credentials) and an 8s deadline on the request context.

Handlers must pass `r.Context()` to every call that does I/O. The deadline only stops work that watches the context.

## Database

PostgreSQL through `pgx/v5` (`internal/platform/database`):

- `OpenDB` opens the pool. Every connection runs in UTC with a 30s `statement_timeout` and a 60s `idle_in_transaction_session_timeout`.
- `UnitOfWork.Do(ctx, fn)` runs `fn` in one transaction. Stores run every query through `database.FromContext(ctx, pool)`, so the same store code works inside and outside a transaction. A `Do` inside another `Do` joins the outer one.
- `Migrator` applies the SQL files in a migrations folder with [golang-migrate](https://github.com/golang-migrate/migrate) (`NNNN_name.up.sql` / `NNNN_name.down.sql`). Every run holds a PostgreSQL advisory lock, so two instances starting together take turns. Each file runs as one transaction. If a file fails, the version is marked dirty and must be fixed by hand.
- The API applies pending migrations from `migrations/` (embedded in the binary) before it serves. A database left dirty by a failed migration stops startup until it is fixed by hand. See `migrations/README.md` for the rules every migration follows.

### Database tests

Database tests use a separate, throwaway PostgreSQL server, never the development database:

```sh
make test-db-up   # postgres:18 on localhost:5433, data in memory
make test         # TEST_DATABASE_URL defaults to that server
make test-db-down
```

Each test calls `dbtest.New(t, migrations)`. That creates a database with a random `paysplit_test_` name, applies the migrations, and drops the database when the test ends, so tests can run in parallel. Without `TEST_DATABASE_URL`, database tests are skipped, which keeps plain `go test` and the pre-commit hook fast. CI sets `REQUIRE_DB_TESTS=1`, so a skip there fails the build. `dbtest` refuses any URL whose host is not on this machine.

## Audit log

Sensitive actions are recorded in `audit.audit_logs` through `contracts.Auditor` (the `audit` module): sensitive user operations, and admin access, settings changes and actions.

```go
err := auditor.Record(ctx, contracts.AuditEvent{
    ActorType:  contracts.ActorUser,
    ActorID:    userID,
    Action:     "wallet.created", // "<module>.<event>", lowercase snake case
    EntityType: "wallet",
    EntityID:   walletID,
    Metadata:   map[string]string{"name": "Rent"},
})
```

- **Filled in by the auditor:** the id, the time (from the injected clock), and the request id, client IP and user agent from the request context. Outside a request, those three are empty.
- **Transactions:** `Record` joins the unit of work in `ctx`, so an action and its audit row commit or roll back together.
- **Actors:** `user` and `admin` always carry an actor id. `system` (jobs, webhooks) and `anonymous` (before sign-in: a failed sign-in, a sign-up) never do; name the area in the action, as in `admin.login_failed`.
- **Append-only:** a database trigger rejects `UPDATE`, `DELETE` and `TRUNCATE`. Rows aren't foreign keys to users, so closing an account keeps its history.
- **Metadata:** at most 20 entries, with lowercase snake case keys. Values are cut to 512 bytes, and a NUL or invalid UTF-8 becomes U+FFFD, so user-entered text can't fail the action. Before storing, a safety net redacts what slips in:
  - A key that names a secret in a common spelling is redacted: `customer_bvn`, `customerbvn`, `otp_code`, `transactionpin`, `cardno`, `access_key`, `new_pwd`, `sms_code`, `reset_code`. `bank_code` and `error_code` are kept.
  - An account-number key (`recipient_account_number`, `destination_account`, `nuban`) is masked to its last four characters. `account_id` and `account_name` are kept.
  - Every number of 10 or more digits (account, BVN, NIN, phone, card; spaces, dashes and a leading `+` allowed) is masked to its last four characters, alone or inside text (`sent to ******6789`). Digits inside a UUID are kept. So is a plain amount of up to 12 digits under a money key (`amount`, `kobo`, `balance`, `salary`, `fee`, `total`, `price`, `cost`, or a word ending in `amount` or `kobo`). Write times as RFC 3339, not Unix numbers.
  - Matching errs toward redacting, so a harmless key that looks secret loses its value. It can't catch every spelling: never put secrets or personal data in metadata on purpose.
- **Client IP and user agent:** the IP is the connection's peer address. Behind a proxy it is the proxy's address, because `X-Forwarded-For` can be forged by any client. The user agent has invalid UTF-8 replaced and is cut to 512 bytes.
- **In tests:** use `fakes.Auditor` to assert which events a module records.

## Notifications

Modules tell users about events through `contracts.Notifier` (the `notify` module):

```go
err := notifier.Notify(ctx, contracts.Notification{
    UserID:   userID,
    Type:     contracts.NotifySalaryReceived,
    EventKey: incomeID.String(), // same user, type and key: notified once
    Data:     map[string]string{"amount_kobo": "50000000"}, // shown as ₦500,000.00
})
```

- **Once per event:** a repeated call with the same user, type and event key is a no-op.
- **Same transaction:** `Notify` joins the unit of work in `ctx`, so the notice and its queued email commit with the event.
- **Mandatory or optional:** welcome, verification result, failed-transfer and security notices always send. Salary received, disbursement receipts and the monthly summary can be switched off; the in-app notice is still kept.
- **Delivery:** a worker sends queued emails from `notify.email_outbox`. It uses `FOR UPDATE SKIP LOCKED` with a two-minute lease and retries with backoff (30s doubling to 1h, 8 attempts). An invalid address or unknown user fails at once.
- **Templates:** the wording per type lives in `internal/modules/notify/templates.go`. Never put identity or account numbers in notification data.
- **Mailers** (`internal/providers/mailer`, chosen by `MAIL_DRIVER`):
  - `log`: logs a masked recipient and the subject instead of sending. Use it locally.
  - `resend`: sends plain text through the Resend API, with the outbox id as the idempotency key so a retried send isn't delivered twice. A 400 response fails the email; a bad key, rate limit or server error is retried, so fixing the key lets queued emails go out.

## Container

```sh
make docker-build   # builds paysplit-api:dev
docker run --rm -p 8080:8080 \
  -e DB_URL='postgres://user:password@host:5432/paysplit?sslmode=require' \
  -e PAYSTACK_SECRET_KEY='sk_test_...' \
  paysplit-api:dev
```

- The image is a static binary on distroless (`static-debian13:nonroot`): about 5 MB, no shell, and it runs as a non-root user. Both base images are pinned by digest.
- The image listens on `0.0.0.0:8080` (`APP_HOST`, `APP_PORT`) with `APP_ENVIRONMENT=production`. Everything else comes from environment variables at run time, so no secrets are baked in. `.dockerignore` is an allowlist, so `.env` never enters the build.
- On start the API applies pending migrations, then serves. On `SIGTERM` or `SIGINT` it stops accepting connections and gives in-flight requests up to 15s to finish.
- With no shell in the image there is no Docker `HEALTHCHECK`. Point the host's health check at `GET /v1/healthz` and its readiness check at `GET /v1/readyz`.

## Checks

Every pull request runs `.github/workflows/ci.yml`:

| Job | What it runs |
| --- | --- |
| Format, vet, test | `gofmt -l`, `go mod verify`, `go mod tidy` diff, `go build`, `go vet`, `go test -race -shuffle=on` |
| golangci-lint | the linters in `.golangci.yml` |
| govulncheck | known vulnerabilities reachable from our code, including the Go standard library |
| Pre-commit hook tests | `scripts/githooks/pre-commit_test.sh` |

Run the same checks locally with `make ci`, or one at a time with `make fmt-check`, `make vet`, `make lint`, `make test`, `make vuln` and `make test-hooks`.

The Go toolchain is pinned by the `toolchain` line in `go.mod`. With the default `GOTOOLCHAIN=auto`, `go` downloads that version on first use. Raise it when govulncheck reports a standard-library fix.

### Pre-commit hook

Install it once per clone:

```sh
make hooks
```

This sets `core.hooksPath` to `scripts/githooks`. On each commit, the hook checks the staged Go files:

1. `gofmt` on the staged content. A file that is badly formatted, or does not parse, blocks the commit.
2. `go vet` on the packages those files belong to.
3. `go test` on the same packages.

It takes well under 2 seconds with a warm build cache. Vet and tests read the working tree, so stage whole files rather than parts of them. CI runs the full suite on every pull request.
