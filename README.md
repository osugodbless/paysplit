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

At startup, every variable is checked. If any are missing or invalid, the API exits and lists all of the problems in one log line. Error messages never include a secret's value.

### Logs

Logs are JSON lines on stdout. Before a line is written, values under keys that look secret are replaced with `[REDACTED]`. Those keys include passwords, tokens, keys, signatures, cookies, authorization headers, database URLs, BVN, NIN, OTP and PIN. Account numbers keep only their last four digits.

Redaction works on keys only. It can't see inside a struct passed with `slog.Any`, a map, or the text of an error message. Log individual fields, and give any type that holds sensitive data a `LogValue` method (see `config.Secret`).

## Database

PostgreSQL through `pgx/v5` (`internal/platform/database`):

- `OpenDB` opens the pool. Every connection runs in UTC with a 30s `statement_timeout` and a 60s `idle_in_transaction_session_timeout`.
- `UnitOfWork.Do(ctx, fn)` runs `fn` in one transaction. Stores run every query through `database.FromContext(ctx, pool)`, so the same store code works inside and outside a transaction. A `Do` inside another `Do` joins the outer one.
- `Migrator` applies the SQL files in a migrations folder with [golang-migrate](https://github.com/golang-migrate/migrate) (`NNNN_name.up.sql` / `NNNN_name.down.sql`). Every run holds a PostgreSQL advisory lock, so two instances starting together take turns. Each file runs as one transaction. If a file fails, the version is marked dirty and must be fixed by hand.

### Database tests

Database tests use a separate, throwaway PostgreSQL server, never the development database:

```sh
make test-db-up   # postgres:18 on localhost:5433, data in memory
make test         # TEST_DATABASE_URL defaults to that server
make test-db-down
```

Each test calls `dbtest.New(t, migrations)`. That creates a database with a random `paysplit_test_` name, applies the migrations, and drops the database when the test ends, so tests can run in parallel. Without `TEST_DATABASE_URL`, database tests are skipped, which keeps plain `go test` and the pre-commit hook fast. CI sets `REQUIRE_DB_TESTS=1`, so a skip there fails the build. `dbtest` refuses any URL whose host is not on this machine.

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
