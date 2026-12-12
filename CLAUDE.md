# CLAUDE.md (PaySplit)

> The global `~/.claude/CLAUDE.md` also applies to this repo. Where this file conflicts with the global file, this file wins. Where there is no conflict, both apply in full.

## PaySplit project rules

**This section is non-negotiable and must never be removed.**

Everything in this file is specific to this repo (PaySplit backend API, Go). Where it conflicts with the global `CLAUDE.md`, this section wins. Where there is no conflict, the global rules still apply in full.

### Project context

- PaySplit is a Go backend API that splits a user's salary into wallets and beneficiary transfers by rules. Payments run on Paystack in test mode only. No real money moves, ever.
- The plan of record lives in `docs/` (build plan, github.com/osugodbless/paysplit/, schema, PRD and scope summaries). Read the relevant part before starting a task. If the code and the plan disagree, or the plan is silent on something that changes behavior, stop and use the global Confusion protocol.
- Stack: Go, standard library `net/http` (Go 1.22+ `ServeMux` with method patterns), PostgreSQL through `pgx/v5` (`pgxpool`, `pgconn`) with `pgerrcode`, bcrypt from `golang.org/x/crypto/bcrypt`, and `github.com/google/uuid` for IDs. Money is `int64` kobo.
- Scope precedence: the global "do the whole thing" rule means finish the unit you were given completely and correctly. It does not mean widen the unit. Anything you find outside the unit goes into a follow-up note in the PR, not into the same branch. "Never leave a dangling thread" applies to threads inside the unit. Out-of-scope findings are not dangling threads, they are separate work.
- Before starting any task, read `WORK_PLAN.md` and find the task you're on.
When you finish a task, tick it off in `WORK_PLAN.md`.
For product rules (split logic, limits, KYC tiers and others), check `PRODUCT.md`.

### Git workflow: branch, small commits, pull request, human merge

This replaces "commit and push" in the global "After every task" section for this repo. The commit and push still happen, on a branch, followed by a pull request.

1. **Never work on `main`** (or whatever the default branch is). Before any change, `git fetch` and branch from an up-to-date `main`.
2. **Branch name:** `<type>/<short-kebab-topic>`, for example `feat/ledger-post-journal`, `fix/webhook-duplicate-event`, `chore/ci-go-vet`. The type matches the commit type.
3. **One branch, one concern.** If a task has two concerns (for example ledger and wallets), it is two branches and two pull requests. If branch B needs branch A, base B on A and say so in the PR description. Do not start the next branch until the current one is pushed with its PR open, unless the work is stacked on purpose.
4. **Conventional Commits, always.** Format: `<type>(<scope>): <summary>`. Types: `feat`, `fix`, `chore`, `docs`, `test`, `refactor`, `perf`, `build`, `ci`, `style`, `revert`. Scope is the module or directory (`ledger`, `splits`, `paystack`, `platform`, `migrations`, `docs`, `deps`). Summary is imperative, lowercase, no trailing period, 72 characters or fewer. Breaking changes use `!` after the scope and a `BREAKING CHANGE:` footer. Add a body whenever the reason for the change is not obvious from the summary.
5. **Small, atomic commits.** One logical change per commit, and the message must fully describe the diff. If the summary needs the word "and", split the commit. Never mix formatting, refactoring, behavior changes, dependency changes and docs in one commit. Aim for a diff a reviewer can read in a couple of minutes. A large commit needs a stated reason in its body.
6. **Every commit builds and passes the gate tests.** History must be bisectable. A behavior change and its test land in the same commit (this is how the global "tests in the same commit" rule is met with small commits). Migrations, OpenAPI changes, docs and dependency changes get their own commits.
7. **Order commits as the story of the change:** contracts or migrations first, then implementation with tests, then wiring, then docs and OpenAPI.
8. **Open a pull request** after pushing the branch. Use `gh pr create` if available, otherwise print the title and body for Godbless to paste. Open as draft until the gate tests, lint and race tests are green, then mark ready. The PR title follows the same conventional format as a commit.
9. **Stop at the pull request.** Never merge, never enable auto-merge, never approve your own PR, never push to `main`, never force-push, never rewrite pushed history. Review feedback is handled with new commits on the same branch. Godbless reviews and merges.
10. **After Godbless merges,** the next task starts from a fresh `main` and a new branch. Delete a merged local branch only with `git branch -d`.
11. **Parallel sessions and fan-out:** each builder works in its own worktree on its own branch. Tournament variants live on throwaway `scratch/<topic>-<variant>` branches that never get a pull request and are deleted after the critic picks a winner. Only the winner is carried to a proper `<type>/<topic>` branch.

**Pull request body template:**

```
## Summary
One or two sentences: what changed and why.

## Outcome
The measurable outcome or plan section this moves.

## Changes
One bullet per commit.

## Verification
Commands run and results. The three verification passes and what each was.

## Tests and evals
Gate tests, race tests, e2e scenarios added or changed.

## Failure modes
Where this would break, and what covers it.

## Paystack endpoints
Endpoints used, with the approval reference. "None" if none.

## Restart steps
Exact commands, or "nothing to restart".

## Out of scope / follow-ups
Things noticed but deliberately not changed here.
```

### github.com/osugodbless/paysplit/ for this repo (overrides the global services-first layout)

The global "github.com/osugodbless/paysplit/ — services-first" section is adapted as follows. This repo is a modular monolith: one Go binary, one PostgreSQL database, one schema. Do not create `services/` directories, do not split into separately deployed services, and do not reorganize the layout.

- **Existing structure is fixed.** Do not deviate from it, and do not add top-level directories, rename packages or move files without asking first (global Confusion protocol). Layout:
  - `cmd/api`, `cmd/paysplit-admin` for entry points
  - `internal/app` is the composition root and the only package that imports modules and providers
  - `internal/contracts` holds interfaces, DTOs and sentinel errors only
  - `internal/platform` holds shared infrastructure with no business rules
  - `internal/modules/<name>` holds one module per concern, each with `module.go`, `handler.go`, `service.go`, `store.go`, `model.go` and tests
  - `internal/providers/<name>` holds adapters (paystack, dojah, mailer)
  - `migrations/`, `api/openapi.yaml`, `test/`, `docs/`, `scripts/`
- **Module rules.** A module imports only the standard library, `internal/contracts`, `internal/platform/...` and itself. Never another module, never a provider package. Dependencies arrive through `New(Deps)` as interfaces. No globals, no `init()` registration, no service locator. Inject the clock.
- **Table ownership.** A module reads and writes only its own tables, through its own store. No cross-module JOINs. Cross-module atomicity uses the unit of work carried in `context.Context`.
- **Independent tests apply, independent deploy does not.** Every module has its own gate tests and can be tested against fakes of its contracts without the other modules.
- **LLM rules do not apply here.** PaySplit calls no LLM. Do not create `services/llm/` or add any LLM call unless Godbless asks.
- **"Evals" for this repo** means end-to-end scenario suites and property tests under `test/e2e`: duplicate webhooks, timeout then verify, concurrent Run Now, rounding properties, ledger zero-sum. They run before every pull request is marked ready.
- **suggested layout to follow upon feature addition as project grows** 

paysplit/
├── AGENTS.md
├── PRODUCT.md  README.md
├── Makefile                       add targets: migrate, admin, test, test-e2e, arch
├── compose.yaml
├── Dockerfile  .env.example
├── go.mod  go.sum
│
├── cmd/
│   ├── api/
│   │   └── main.go                shrink to: config.Load → app.Build → Start → graceful shutdown
│   └── paysplit-admin/
│       └── main.go                new: migrate up/down, create-admin
│
├── internal/
│   ├── app/                       new: composition root, the ONLY package that imports modules/providers
│   │   ├── app.go                 App struct, Build(cfg), Start, Shutdown
│   │   ├── wire.go                build stores/services, inject contracts into each other
│   │   ├── routes.go              ← cmd/api/routes.go (mounts each module's Routes())
│   │   └── workers.go             transfer retries, webhook reprocessing, scheduled jobs
│   │
│   ├── contracts/                 interfaces + DTOs + sentinel errors, nothing else
│   │   ├── errors.go              keep
│   │   ├── auth.go                ← contracts.go + models.go (AuthService, User DTO)
│   │   ├── kyc.go ledger.go wallet.go beneficiary.go salary.go
│   │   ├── rules.go splits.go transfers.go notify.go audit.go webhooks.go jobs.go
│   │   └── payments.go verification.go mailer.go      ports for the providers
│   │
│   ├── platform/                  shared infrastructure, no business rules
│   │   ├── config/config.go       ← cmd/api/config.go (the admin CLI needs it too)
│   │   ├── database/              keep the name to avoid churn
│   │   │   ├── tx.go              keep: UnitOfWork
│   │   │   ├── pool.go  migrate.go
│   │   │   └── querier.go         Querier interface + FromContext(ctx)
│   │   ├── httpx/
│   │   │   ├── json.go            ← jsonutil/json.go (strict decode)
│   │   │   ├── errors.go          ← jsonutil status helpers + contracts error → HTTP status map
│   │   │   ├── envelope.go
│   │   │   └── middleware.go      ← cmd/api/middleware.go
│   │   ├── validator/validator.go keep as its own package so services can use it, not just handlers
│   │   └── logx/ crypto/ money/ clock/ ratelimit/
│   │
│   ├── modules/
│   │   ├── auth/                  keep: takes the place of account/; owns users, sessions, email_verifications
│   │   │   ├── module.go          keep: Deps, New, Routes(), Service()
│   │   │   ├── handler.go         ← handlers.go
│   │   │   ├── service.go         keep
│   │   │   ├── store.go           ← auth_store.go
│   │   │   ├── model.go           new: row types
│   │   │   └── service_test.go  store_test.go
│   │   │   (routes.go: merge it into module.go, or keep it and give every module one; just be consistent)
│   │   ├── kyc/ ledger/ wallet/ beneficiary/ salary/ rules/
│   │   ├── splits/
│   │   │   └── engine/allocate.go pure: (amount Kobo, rules) → []Allocation, no I/O
│   │   └── transfers/ webhooks/ notify/ audit/ idempotency/ reporting/ admin/ jobs/
│   │
│   └── providers/                 each one implements a contracts port
│       ├── paystack/              client.go transfers.go webhook.go  → contracts.PaymentProvider
│       ├── dojah/                 client.go                          → contracts.VerificationProvider
│       └── mailer/                resend.go smtp.go log.go           → contracts.Mailer
│
├── migrations/                    one file per module, in FK order
│   0001_auth.sql 0002_kyc.sql 0003_ledger.sql 0004_wallet.sql 0005_beneficiary.sql
│   0006_salary.sql 0007_rules.sql 0008_splits.sql 0009_transfers.sql 0010_webhooks.sql
│   0011_idempotency.sql 0012_audit.sql 0013_notify.sql 0014_jobs.sql
├── api/openapi.yaml
├── postman/paysplit.postman_collection.json
├── test/
│   ├── fakes/                     hand-written fakes of contracts
│   └── e2e/                       full flows against a test DB + fake Paystack
├── docs/   tool-choices.md adr/
└── scripts/ demo.sh curl-examples.sh

## Testing
- Write table-driven unit tests with `go test`. No mutation testing, no test-generation
  scripts, no subagents for testing unless a task file explicitly asks.
- Money logic (splits/engine, ledger) must have cases for: zero amount, amounts that
  don't divide evenly (remainder kobo), 100% total, and over-100% rules rejected.


### Dependencies: standard library first

- Use the standard library for everything it can do. The HTTP server is plain `net/http` with `ServeMux`. No web framework, no third-party router, no ORM, no JWT library, no DI framework, no config library, no validator library.
- Approved external modules, and only these: `github.com/jackc/pgx/v5` (including its `pgxpool` and `pgconn` packages), `github.com/jackc/pgerrcode`, `github.com/google/uuid`, `github.com/joho/godotenv`, `github.com/swaggo/http-swagger/v2`, `github.com/swaggo/swag/cmd/swag`, `github.com/alexedwards/scs/v2`, `golang.org/x/crypto/bcrypt`, and `github.com/golang-migrate/migrate/v4` (approved 2026-12-11 for D-1; only its `database/pgx/v5` driver and `source/iofs` source). Everything else needs approval. Pending decisions, not yet approved: `github.com/go-pdf/fpdf` for PDF statements.
- Tests use the standard `testing` package with table-driven tests and hand-written fakes in `test/fakes`. `testify` is used only if Godbless approves it.
- To propose a dependency, stop and report: what it does, why the standard library is not enough, maintenance evidence (stars, last commit, open issues), license, transitive dependencies, and the alternative of writing it yourself. Use the `golang-popular-libraries` and `golang-dependency-management` skills for the research. Wait for a go-ahead.
- Dependency changes are their own commit: `build(deps): ...`. Run `go mod tidy`, `go mod verify` and `govulncheck` before committing.

### Paystack: MCP only, ask before every new endpoint

- Every Paystack endpoint used anywhere (code, tests, docs, scripts) must come from the Paystack MCP. Never guess a path, method, parameter, response shape, header or webhook event name from memory, from training data or from a web search. If the MCP does not provide it, you do not use it.
- Before using an endpoint that is not yet on the approved list, stop and tell Godbless: the endpoint and method as the MCP reports them, why this task needs it, what it does in test mode, any side effects (does it create a customer, a recipient, a transfer, a charge), and which files will call it. Then wait for an explicit go-ahead.
- Approved endpoints are recorded in `docs/integrations/paystack-endpoints.md`: endpoint, method, reason, MCP source reference, date approved, PR. Recording an endpoint is its own commit made in the same branch before the code that uses it.
- The Paystack client keeps an allowlist of approved endpoints. A gate test fails if any code path calls something that is not on the list.
- Test keys only. Never use, request, print or store a live secret key. Refuse to start if the configured key does not look like a test key. Never call Paystack from gate tests; use the fake behind `contracts.PaymentProvider`. Real sandbox calls happen only in explicitly tagged integration tests and manual verification, with Godbless aware.
- If the MCP is unavailable or does not list what you need, report NEEDS_CONTEXT. Do not fall back to memory.
- Webhooks: verify the signature on the raw body before parsing, as the MCP's documentation specifies, and store the event before processing it.
- The same protocol applies to Dojah: use the `dojah` skill as the source, never guess an endpoint, and ask before using a new one.

## API documentation

Every endpoint is documented in the same task that adds or changes it.
A task isn't done until the docs below are updated.

### Pipeline (one direction only)
handler annotations → generated OpenAPI spec → Postman collection

1. **Annotate the handler** (`internal/modules/<module>/handler.go`) using the
   `golang-swagger` skill. Read the skill before writing or changing annotations.
2. **Generate the spec** into `api/` (not `docs/`, which holds github.com/osugodbless/paysplit/ docs):
   run `make docs`. Never hand-edit generated files in `api/`.
3. **Sync Postman** with the Postman MCP: update the PaySplit collection from the
   generated spec, then export it to `postman/paysplit.postman_collection.json`.

### What every endpoint's docs must include
- Summary, description, and the module tag (`auth`, `wallet`, `splits`...)
- Request body/params with field descriptions and a realistic example
- Success response wrapped in our envelope type (`httpx` envelope), with an example
- Every error it can return, mapped from `contracts/errors.go`
  (400 validation, 401, 404, 409, 422 business rule, 500) with an example body
- `BearerAuth` security on protected routes; none on public ones
- Money fields: integer kobo, stated in the description (e.g. `amount: 500000 // ₦5,000.00`)
- `Idempotency-Key` header on every POST that moves money
- Webhook endpoints: document the signature header and that bodies are verified

### Postman collection rules
- One folder per module, in flow order: Auth → KYC → Wallet → Beneficiaries →
  Rules → Salary → Splits → Transfers → Webhooks → Admin
- Use variables, never literal values: `{{baseUrl}}`, `{{accessToken}}`,
  `{{idempotencyKey}}`
- Login/refresh requests save `accessToken` with a test script; every request
  checks its status code and envelope shape
- Each request has a description and at least one saved example (success and the
  main error)
- Examples use fake data only: no real keys, BVNs, NINs, emails or account numbers
- Environments: `local` and `production` with `baseUrl` only; secrets stay
  empty in anything committed

### Before marking a task done
- `make docs` runs without errors and the spec validates
- New or changed routes appear in both `api/` and the exported Postman collection
- `README.md` links to the spec and explains how to import the collection

### Skills: use them

- Before starting any task, check the available skills for a match and use it. Do not re-derive what a skill already encodes. If unsure whether one exists, run `find-skills`. A skill's instructions beat memory.
- Mapping for this repo:

| Work | Skills |
| --- | --- |
| Scoping and planning a feature | `spec`, `plan-eng-review`, `autoplan` |
| Package layout questions (never to restructure) | `golang-project-layout` |
| Naming, style, lint, modern Go | `golang-naming`, `golang-code-style`, `golang-lint`, `golang-modernize` |
| Types and interfaces, patterns, data structures | `golang-structs-interfaces`, `golang-design-patterns`, `golang-data-structures` |
| Dependency injection (constructor injection only, no DI framework) | `golang-dependency-injection` |
| Errors and context | `golang-error-handling`, `golang-context` |
| Workers, schedulers, retries | `golang-concurrency` |
| SQL, transactions, migrations | `golang-database` |
| Security and safety | `golang-security`, `golang-safety`, `cso` |
| Tests and benchmarks | `golang-testing`, `golang-benchmark`, `benchmark`, `golang-stretchr-testify` (only if testify is approved) |
| Performance | `golang-performance` |
| Bugs and incidents | `investigate`, `golang-troubleshooting` |
| Logging and metrics | `golang-observability` |
| CI | `golang-continuous-integration` |
| Dockerfile | `multi-stage-dockerfile` |
| API spec | `golang-swagger` for guidance. `api/openapi.yaml` is hand-written and stays the source of truth. No generator without approval |
| Docs and README | `golang-documentation`, `technical-writing`, `create-readme`, `document-release`, `document-generate` |
| Dependencies | `golang-dependency-management`, `golang-popular-libraries`, `golang-stay-updated` |
| Admin CLI in `cmd/paysplit-admin` | `golang-cli` |
| KYC provider | `dojah` |
| Docker | `multi-stage-dockerfile` |
| Diagrams | `diagram`, `excalidraw-diagram` |
| Review before marking a PR ready | `review`, `health`, `careful`, `guard` |
| After a failure | `skillify`, `learn` |

- Skills that merge, deploy or push to the default branch (`land-and-deploy`, `ship`, `setup-deploy`, `canary`) are not used for those actions. Read what a skill will do before running it. Godbless merges. Deploys need explicit confirmation.
- Skills that do not apply here (frontend, design, iOS, resume, office documents, browser QA, GraphQL, gRPC) are ignored. This repo has no frontend.

### Go engineering standards

- Code is `gofmt` and `goimports` clean, passes `go vet`, and passes the linter configuration in the repo. Run `go test -race ./...` before every push. The pre-commit gate (format check, vet, tests for changed packages) stays under the global 2 second budget.
- `context.Context` is the first parameter of anything that does I/O, and it is propagated, never replaced with `context.Background()` mid-call. Every outbound HTTP client, DB call and server has a timeout.
- Wrap errors with `%w` and add context once, at the boundary that knows it. Sentinel errors live in `internal/contracts`. Detect database errors with `errors.As` into `*pgconn.PgError` and compare `Code` against `pgerrcode` constants (for example unique violation), never by matching error strings. Each store maps database errors to contract sentinel errors, so callers never see pgx types. No panics outside `main`. No ignored errors. No log-and-return of the same error.
- No global mutable state. No `init()` side effects. No goroutine without an owner, a stop condition and a test.
- Money is `int64` kobo. No `float64` anywhere near money. Percentages are integer basis points. Percent amounts round down. Every rounding path has a test, including the case where totals would exceed the base.
- IDs are generated in application code with `github.com/google/uuid`. Never use `gen_random_uuid()` or any database-side default for IDs, in migrations or queries. ID columns are `uuid PRIMARY KEY` with no default, and every INSERT passes the id explicitly. Generate IDs in the service layer, not in the store. Where tests need deterministic IDs, inject a generator function through `Deps`.
- SQL is parameterized, always. Multi-statement money operations run inside the unit of work. Row locks are taken in a consistent order. Never edit a migration that has been merged to `main`; add a new numbered migration. Migrations run only against the local Docker database unless Godbless confirms a target.
- Money invariants that must never break: every ledger journal sums to zero, a user balance never goes negative, ledger rows are immutable, a transfer is never retried without first verifying the earlier attempt, each attempt has its own reference, at most one live transfer exists per split item, and one split run exists per income. A change that touches these gets an adversarial review and a test that fails when the invariant is broken.
- Security: authorization on every protected route, with the user id taken from the session and never from the request body. Validate and bound all input (`http.MaxBytesReader`, strict decoding). Secrets come from environment variables only. Never log secrets, tokens, passwords, BVN, NIN or full account numbers. Compare secrets and signatures in constant time. Sensitive actions write an audit record.
- Every route change updates `api/openapi.yaml` in the same pull request, in its own commit, and keeps the error envelope consistent.
- Docs change with the code: README, `docs/`, OpenAPI and `.env.example` are updated in the same pull request when behavior or configuration changes.

### Environment and secrets

- Never read, print, paste or commit `.env` or any secret. Use `.env.example` for names and safe placeholders. Check `.gitignore` before any commit that touches environment files.
- Local development uses the Docker Postgres. Never run migrations, seeds or tests against a remote or shared database without explicit confirmation.
- Never deploy, change hosting configuration or touch production resources without stating the action and getting confirmation.
- Never run `sudo`. List such commands for Godbless.
- Do not modify files unrelated to the task. Do not reformat files you are not changing.

### Stop and ask when

- The plan is ambiguous or contradicted by the code.
- An endpoint is needed that is not on the approved Paystack list.
- A new dependency, directory, module or contract is needed.
- A change would touch a money invariant, a merged migration test.
- A task is larger than one branch. Propose how to split it first.

### Final report format for this repo

Use the completion statuses from the global file, then list: branch name, pull request link, commits (one line each), checks run with results, Paystack endpoints used, restart commands (or "nothing to restart"), and the next action.
