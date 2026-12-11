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
