# Tool choices

The rule throughout: the Go standard library first, and an outside module only where writing it ourselves would be slower, riskier or worse. The whole module list is eight direct dependencies, plus the `swag` documentation tool.

## Language and runtime

| Choice | Why | Instead of |
|---|---|---|
| **Go** (toolchain pinned in `go.mod`) | One static binary, strong standard library for HTTP, crypto and JSON, cheap goroutines for the background workers, and a race detector that `make test` and CI run | Node or Python: a runtime and dependency tree to ship, weaker types around money |
| **`net/http` and `ServeMux`** | Method and path patterns (`POST /v1/rules/{id}/activate`) cover every route; middleware is plain `func(http.Handler) http.Handler` | A web framework or router: more API to learn, nothing we need |
| **`log/slog`** | Structured JSON logs in the standard library. A `ReplaceAttr` function on the standard JSON handler redacts keys on a fixed list (see the README's Configuration section) and masks account numbers before a line is written | A logging library |
| **Hand-written config loader** | About 400 lines read every variable, validate it, and report every problem at once without printing a secret | A config library |
| **Hand-written validator** | A few checks (`v.Check(cond, field, msg)`) give field-level 400 errors, and services can use it, not only handlers | A struct-tag validation library and its reflection |

## Database

| Choice | Why | Instead of |
|---|---|---|
| **PostgreSQL** | Transactions, row locks, `CHECK` constraints, partial unique indexes and triggers enforce the money rules in the database itself, not only in code | A document store, or SQLite (no concurrent writers) |
| **`jackc/pgx/v5`** with `pgxpool` | The most used PostgreSQL driver for Go, faster than `database/sql` + `lib/pq`, native types, and `pgconn.PgError` codes for mapping constraint violations | `database/sql` with `lib/pq` |
| **`jackc/pgerrcode`** | Named constants for PostgreSQL error codes, so stores compare codes (`UniqueViolation`) instead of matching error text | Hard-coded strings |
| **Plain SQL, no ORM** | Every query is visible, parameterized and reviewable; money queries need explicit locks and ordering | An ORM or query builder |
| **`golang-migrate/migrate/v4`** (only the pgx/v5 driver and the embedded-files source) | Numbered up/down SQL files, an advisory lock so two instances don't migrate at once, and dirty-state detection. Migrations are embedded in the binary and run at startup | Hand-rolled migrations, or a separate migration step that can be forgotten |
| **`google/uuid`, version 7** | IDs are made in the application, so a service knows an id before it inserts. V7 is time-ordered, which keeps indexes compact and gives "newest first" cheaply | Database-side `gen_random_uuid()`, serial ids (guessable) |

## Security

| Choice | Why | Instead of |
|---|---|---|
| **`golang.org/x/crypto/bcrypt`** (cost 12) | The standard slow password hash, maintained by the Go team | Rolling our own, or a plain hash |
| **Opaque session tokens** | 32 random bytes, stored only as a SHA-256 hash. A token can be revoked at once, and refresh tokens rotate: reusing an old one revokes the whole login, except a retry within 30 seconds by a client that lost the previous answer | JWTs, which can't be revoked before they expire and need a library |
| **HMAC-SHA512 webhook check** (`crypto/hmac`) | Paystack's signing scheme, checked on the raw body in constant time before anything is parsed or stored | Trusting the payload |
| **In-memory token buckets** for rate limits | Simple and fast, per IP and per email on the routes attackers target | Redis: another service to run for one instance |

## API documentation

| Choice | Why | Instead of |
|---|---|---|
| **`swaggo/swag`** (a Go tool, pinned in `go.mod`) | The OpenAPI spec is generated from annotations next to each handler, so it changes in the same commit as the code. `make docs-check` fails CI if the spec is stale | A hand-written spec that drifts |
| **`swaggo/http-swagger/v2`** | Serves Swagger UI at `/v1/docs/` from the embedded spec | Hosting the UI separately |
| **Postman collection** | A ready-to-run client with saved examples; a test checks it matches the spec's routes | Only the spec |

## Other dependencies

| Choice | Why | Instead of |
|---|---|---|
| **`joho/godotenv`** | The binaries load `.env` themselves (make doesn't read it), so real environment variables win over it | Writing a `.env` parser |
| **`go-pdf/fpdf`** (core fonts only) | PDF statements without a headless browser or C libraries | wkhtmltopdf or Chrome: large, not static |

## Services

| Choice | Why |
|---|---|
| **Paystack** (test mode) | Nigerian payments: dedicated virtual accounts to receive salary, transfers to any Nigerian bank, signed webhooks, and a test mode with test banks |
| **Dojah** (sandbox) | BVN and NIN checks for Nigerian identity verification |
| **Resend** | Transactional email with a simple HTTPS API. For local work, `MAIL_DRIVER=log` sends nothing and logs the masked recipient, the subject and an idempotency key, never the content |
| **Docker, distroless image** | Two static binaries (about 52 MB together, 18 MB compressed) on `distroless/static`, running as non-root, with no shell to attack |
| **Render** | Hosts the container with HTTPS and a public URL for Paystack's webhooks |

## Testing

| Choice | Why |
|---|---|
| **Standard `testing`, table-driven** | No assertion library: failures read as plain Go, and cases are rows in a table |
| **Hand-written fakes** (`test/fakes`) | Each fake implements a contract and behaves like the provider, so module tests run without the network and without mocking frameworks |
| **Real PostgreSQL in tests** | Store, flow and end-to-end tests run against a throwaway database per test, so constraints, triggers and locks are tested, not faked |
| **golangci-lint, govulncheck, race detector** | Run in CI on every pull request |

## Assumptions

- **Currency and country.** Everything is in naira (kobo) and Nigerian banks. Salary dates and daily limits use Lagos time (UTC+1, no daylight saving).
- **One salary account per user**, at Paystack. A salary is any payment into it, confirmed by Paystack's `charge.success` webhook.
- **Test mode only.** The API refuses to start with a live Paystack key. No real money moves.
- **Percentages are of the whole salary**, not of what is left after earlier rules, and round down to the kobo. What isn't allocated stays in the salary account.
- **Identity verification gates money.** Unverified users can sign up and draft rules, but can't open a salary account, activate rules or receive splits.

## Known limits

- **Paystack test mode.** Only 3 bank-account lookups a day at real bank codes; after that, lookups and saving beneficiaries answer `503 provider_unavailable` until the next day. Some test accounts resolve but can't be transfer recipients (`422 recipient_refused`). See the README's Beneficiaries section for accounts that work.
- **Going live needs more work.** Paystack requires customer identification before assigning dedicated accounts to financial-services businesses in live mode. That step isn't built.
- **Rate limits are per instance.** Counters are in memory, so with several instances each counts on its own, and a restart resets them.
- **Workers run inside the API.** On a host that puts idle instances to sleep (such as a free Render instance), background work (sending transfers, emails, notices, reconciliation) pauses until the next request wakes the instance.
- **Behind a proxy**, the client address is right only if `TRUSTED_PROXY_HOPS` matches the number of proxies that append to `X-Forwarded-For`. The README explains how to check it.
- **Email.** Resend sends only from a verified domain; without one, it delivers only to the account owner's own address.
- **No user interface.** PaySplit is an API; Swagger UI, Postman and `scripts/curl-examples.sh` are the ways to drive it.
