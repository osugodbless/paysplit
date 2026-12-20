# Architecture

PaySplit is a modular monolith: one API binary (plus an operator CLI built from the same code), one PostgreSQL database, with a schema for each module that owns tables. It receives a user's salary into a Paystack dedicated virtual account, splits it by the user's rules into wallets and bank transfers, and records every kobo in a double-entry ledger. Paystack runs in test mode only.

```mermaid
flowchart LR
    client[Client app] -->|HTTPS /v1| api
    paystack[(Paystack)] -->|signed webhooks| api
    subgraph api[paysplit-api]
        mw[Middleware chain] --> modules[Modules]
        modules --> workers[Background workers]
    end
    modules -->|pgx| db[(PostgreSQL)]
    workers -->|pgx| db
    modules -->|providers| paystack
    modules -->|providers| dojah[(Dojah KYC)]
    workers -->|providers| resend[(Resend email)]
    workers -->|providers| paystack
```

## Layers

| Package | Holds | May import |
|---|---|---|
| `cmd/api`, `cmd/paysplit-admin` | Entry points: load config, build the app, run, shut down | `internal/app`, `internal/contracts`, `internal/platform/...` |
| `internal/app` | The composition root: builds every store, service and provider and passes each module the contracts it needs. Mounts routes and starts workers | everything |
| `internal/contracts` | Interfaces, DTOs and sentinel errors shared between modules. No logic | standard library, `uuid` |
| `internal/platform/...` | Infrastructure with no business rules: config, database (pool, unit of work, migrations), `httpx` (JSON, envelopes, middleware), rate limits, validator, logging, clock, crypto, money | standard library, `contracts`, other platform packages, approved dependencies |
| `internal/modules/<name>` | One concern each: handler, service, store, model, tests | standard library, `contracts`, `platform`, and the approved libraries it needs (`pgx`, `pgerrcode`, `uuid`; `fpdf` in reporting) |
| `internal/providers/<name>` | Adapters to Paystack, Dojah and email, each behind a contract | `contracts`, `platform` |

A module never imports another module, a provider or `internal/app`. Everything it needs arrives through `New(Deps)` as an interface, so every module is tested on its own against fakes (`test/fakes`), and `internal/app` is the only place that knows the concrete types.

## Modules

Each module owns the tables in its PostgreSQL schema and reads or writes no others. No query joins across schemas. When one action spans modules, for example a split that posts ledger entries and queues transfers, the modules share one transaction through the unit of work carried in `context.Context`.

| Module | Owns |
|---|---|
| `auth` | Users, sessions, email verification, password reset, account closure |
| `kyc` | Identity verification (BVN or NIN through Dojah), tiers and limits |
| `ledger` | Double-entry accounts, journals and entries |
| `wallet` | Wallets, each backed by a ledger account |
| `beneficiary` | Saved bank accounts and their Paystack transfer recipients |
| `salary` | The dedicated virtual account and each salary received (one income per payment reference) |
| `rules` | Split rules, their priority and lifecycle |
| `splits` | Split runs and their items; the pure allocation engine in `splits/engine` |
| `transfers` | Beneficiary payouts: the queue, attempts, sending and settling |
| `webhooks` | Stores every Paystack event before processing it |
| `payins` | Admin test pay-ins: a test-mode charge into a user's salary account, confirmed by Paystack's webhook like a real salary |
| `idempotency` | Stored responses for `Idempotency-Key` requests |
| `notify` | The email outbox, in-app notifications and preferences |
| `reporting` | Transaction history, dashboard, statements (CSV and PDF), monthly notices |
| `audit` | The append-only audit log of sensitive actions |
| `reconciliation` | Daily ledger and transfer checks |
| `admin` | Admin views composed from the other modules' contracts; owns no tables |

## A request

Every request passes the same chain, outermost first: request id, client address (behind `TRUSTED_PROXY_HOPS` proxies, the address they forwarded), access log, panic recovery, security headers and CORS, an 8-second timeout, and per-route rate limits. Then the router finds the handler.

Handlers decode strictly (unknown fields are refused, bodies are size-limited), take the user id from the session, never from the body, and call the module's service. Errors are contract sentinel errors; `httpx` maps each kind to one HTTP status and returns the same envelope everywhere: `{"error": {"code", "message", "fields", "request_id"}}`, where `fields` lists per-field validation problems and appears only on validation errors. Only 5xx errors are logged with their cause, and the cause never reaches the client.

Customer routes require a customer session (an admin session gets `403 customer_required`); admin routes require an admin session. A test sweeps every route to prove both.

## Money

Money is `int64` kobo everywhere, percentages are integer basis points, and percentage shares round down. Every movement is a ledger journal whose entries sum to zero, checked by a database trigger. Journals and entries can't be updated or deleted (another trigger), and a user's account can't go negative (a `CHECK`).

Each user has a salary account, a payout hold (money on its way to a bank), and one ledger account per wallet. The system's `external_funding` and `external_payout` accounts are the other side of money arriving from and leaving for the outside world.

```mermaid
sequenceDiagram
    participant P as Paystack
    participant W as webhooks
    participant S as salary
    participant X as splits
    participant L as ledger
    participant T as transfers
    P->>W: charge.success (signed)
    W->>W: verify signature, store event
    W->>S: process event (worker)
    S->>P: verify the transaction
    S->>L: external_funding → salary account
    S->>X: split this income (after it commits, own transaction)
    X->>L: one journal: salary → wallets and payout hold
    X->>T: queue one transfer per beneficiary share
    T->>P: POST /transfer (worker)
    P->>W: transfer.success / failed / reversed
    W->>T: verify with Paystack, settle
    T->>L: payout hold → external_payout, or back to salary
```

1. **Salary in.** Paystack's `charge.success` arrives at `/v1/webhooks/paystack`. The signature is checked on the raw body, and the event is stored before anything else. A worker processes it: it takes only the payment reference from the event and asks Paystack for the transaction, which must be successful, in naira and for a positive amount. Only then is the salary recorded, for the amount Paystack reports, once per payment reference, and credited to the user's salary account.
2. **Split.** Once the income has committed, the salary module tells its listeners, and the split runs in its own transaction: the user's active rules run through the allocation engine in priority order. Wallet shares and beneficiary shares move in one ledger journal: wallets are paid at once, and each beneficiary share goes to the payout hold and is queued as a transfer in the same transaction. A split spends only that income, and each income is split at most once. If the split doesn't run or fails (the user isn't verified, has no active rule, a database error, or the process stops between the two transactions), the income stays in the salary account, unsplit, until the user splits it with Run Now. Money that reaches a closed account is recorded but not split automatically; closing the account also pauses its rules, so after an admin reopens it the user resumes their rules and splits it with Run Now.
3. **Transfer.** A worker sends queued transfers to Paystack within seconds, after checking the user is still verified and within limits. A refusal returns the money to the salary account.
4. **Settle.** `transfer.success`, `transfer.failed` and `transfer.reversed` events are each checked against Paystack's verify endpoint, and only Paystack's answer counts. A paid transfer leaves the hold for good; a failed or reversed one goes back to the salary account. A transfer's status only moves forward, so a repeated or late event can't undo a newer one.
5. **Unclear outcomes.** A transfer whose result is unknown (a timeout) is never resent blindly. The reconciler asks Paystack; one Paystack has no record of after 10 minutes is resent under a new reference, at most 3 attempts; after the third, the money goes back to the salary account and the item fails with `not_sent`.

### Invariants

| Invariant | Enforced by | Proved by |
|---|---|---|
| Every journal sums to zero | Database trigger | Ledger tests, e2e suite after every scenario |
| No user account goes negative | `CHECK` on ledger accounts | Ledger tests, e2e suite |
| Journals and entries never change | Database trigger | Ledger tests |
| One split per income | Unique constraint on the income | Duplicate-webhook and concurrent Run Now scenarios |
| At most one live transfer per split item | Partial unique index | Transfer tests, e2e suite |
| No transfer is resent without verifying the last attempt | Reconciler state machine | Timeout-then-verify scenario |
| Allocations never exceed the salary | `splits/engine` | Rounding scenario, engine tests |

The daily reconciliation rechecks the ledger invariants and the last 7 days of settled transfers against Paystack, and records every mismatch for an admin.

## Background workers

All run as goroutines in the API process, started just before the server begins serving and cancelled when shutdown begins. Several instances can share the database: each claims work with row locks or leases.

| Worker | Every | Does |
|---|---|---|
| Webhook events | 5 s | Processes stored Paystack events. A temporary failure is retried, waiting longer each time up to an hour, for up to 10 attempts; an event the API refuses outright (bad data, a check that failed) is marked failed at once |
| Transfer sender | 5 s | Sends queued transfers |
| Transfer reconciler | 30 s | Asks Paystack about transfers whose outcome is open |
| Email outbox | 5 s | Sends queued emails, with retries |
| Idempotency purge | 10 min | Deletes expired idempotency keys |
| Salary account deactivation | 1 min | Deactivates closed users' accounts at Paystack |
| Monthly notices | 15 min | Monthly summaries and salary-day reminders, in Lagos time |
| Reconciliation | 10 min (runs daily) | Ledger and transfer checks |

## Startup and shutdown

The API reads and validates every setting and exits listing all problems at once. A live Paystack key stops it. It then applies pending migrations (embedded in the binary, under an advisory lock, refusing a dirty or newer database), opens the pool, starts the workers and serves. On `SIGTERM` or `SIGINT` it cancels the workers, stops accepting connections, gives in-flight requests up to 15 seconds, and waits for the workers to finish their current step before exiting.

## Tests

- Unit and store tests in every module, table-driven, with hand-written fakes of the contracts. Store tests run against a throwaway PostgreSQL database per test.
- Flow tests in `internal/app` drive the real router: authorization on every route, audit coverage of sensitive actions, spec and Postman matching the routes.
- `test/e2e` runs the whole app against a fake Paystack for the scenarios that matter most for money: duplicate webhooks, timeouts, concurrent Run Now, insufficient funds, reversals, the identity gate and rounding. After each passing scenario, it checks that every journal sums to zero, no account is overdrawn, no income is split twice and no split item has two transfers in flight, then runs a reconciliation, which must come back clean.
