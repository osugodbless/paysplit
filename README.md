# PaySplit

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
