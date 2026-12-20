# PaySplit

A Go backend API that splits a user's salary into wallets and beneficiary transfers by rules. Payments run on Paystack in test mode only. No real money moves, ever.

---

## How It Works

A user signs up, verifies their identity (BVN or NIN), and gets a dedicated salary account at Paystack. They create wallets, save beneficiaries' bank accounts, and set rules: a fixed amount or a percentage of each salary, in priority order. When a salary lands, Paystack sends a signed webhook; PaySplit confirms it with Paystack, records it, splits it by the rules into wallets at once, and queues a bank transfer for each beneficiary share. Every kobo is tracked in a double-entry ledger, and every transfer is confirmed with Paystack before it is settled.

- [Architecture](docs/architecture.md): modules, the money flow, invariants and background workers
- [Tool choices](docs/tool-choices.md): why each tool was chosen, assumptions and known limits
- [Paystack endpoints](docs/integrations/paystack-endpoints.md) and [Dojah endpoints](docs/integrations/dojah-endpoints.md) the API uses

---

## Quick Start

You need Go (the version in `go.mod`; `go` downloads it on first use), Docker, and a free Paystack account for its test secret key.

```bash
# 1. Configure: copy the example, then in .env set
#    DB_USER, DB_PASSWORD, DB_NAME  letters and digits; Docker creates this database on first start
#    PAYSTACK_SECRET_KEY            your Paystack test key (sk_test_...)
cp .env.example .env

# 2. Start PostgreSQL and wait until it accepts connections
docker compose up -d --wait db

# 3. Build and run the API. It applies the database migrations before it serves
make run

# 4. In another terminal, check it
curl localhost:8080/v1/healthz

# 5. Sign up (emails are stored in lowercase, so use lowercase in step 6)
curl -s localhost:8080/v1/auth/signup -H 'Content-Type: application/json' \
  -d '{"first_name":"Ada","last_name":"Lovelace","email":"ada@example.com","password":"correct-horse-battery","confirm_password":"correct-horse-battery"}'

# 6. Mark the email verified (no email is sent while MAIL_DRIVER=log)
make db-terminal
#    then at the psql prompt:
#    UPDATE auth.users SET email_verified_at = now() WHERE email = 'ada@example.com';

# 7. Log in: the answer's data.access_token goes in "Authorization: Bearer <token>"
curl -s localhost:8080/v1/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"ada@example.com","password":"correct-horse-battery"}'
```

The database user and name are created only on the volume's first start; to change them later, run `docker compose down -v` (this deletes the local data) and start again. The API is at `http://localhost:8080`, with Swagger UI at `http://localhost:8080/v1/docs/`. While `MAIL_DRIVER=log`, no email is sent: the log records the masked recipient, the subject and an idempotency key, never the content, which is why step 6 marks the address verified by hand. `LOCAL_DB_URL=<url> scripts/curl-examples.sh customer` walks a longer customer flow (sign-up, email verification, profile, a wallet, a draft rule, a preview and the dashboard, plus identity verification when `BVN` is set) with its own `ada+<time>@example.com` address. It never prints tokens, so use steps 5 to 7 when you need one to call the API yourself. It needs `LOCAL_DB_URL` set to your database URL written out in full (for example `postgresql://paysplit:secret@localhost:5432/paysplit?sslmode=disable`, not the `${...}` form in `.env`), and `curl`, `jq` and `psql` installed (see [curl](#curl)). Or send real emails with `MAIL_DRIVER=resend`.

To go further:

- **Walk the main flows** with `scripts/curl-examples.sh` (see [curl](#curl)) or the [Postman collection](#postman).
- **Verify identity** locally by setting the three `DOJAH_*` variables to Dojah sandbox keys and `KYC_IDENTITY_HASH_KEY` to the output of `openssl rand -hex 32`, setting the profile's country (`PATCH /v1/me` with `{"phone": "08031234567", "country": "NG"}`; without a country verification answers `422 profile_incomplete`, and the phone is needed later to open the salary account), then sending `{"method": "bvn", "number": "22222222222"}` (the Dojah sandbox BVN) to `POST /v1/kyc/identity`. The profile's first and last name are compared with the record for that number; if they don't match, the status becomes `action_required`. Without them, identity verification is off, and money features stay closed.
- **Receive webhooks** by setting `PAYSTACK_WEBHOOK_SECRET` and pointing Paystack's test webhook URL at a public address for `/v1/webhooks/paystack`.
- **Create an admin**: `make admin`, then `./bin/paysplit-admin create-admin -email admin@example.com -first-name Ada -last-name Admin -phone 08031234567 < password.txt` (the password is the file's first line).

---

## Configuration

The API reads environment variables from `.env` in the directory it runs from (`.env.example` has defaults). Environment variables take priority over `.env` values.

| Variable | Required | Default | Notes |
|---|---|---|---|
| `DB_URL` | yes | | PostgreSQL connection URL |
| `PAYSTACK_SECRET_KEY` | yes | | Must be a test key (`sk_test_...`). A live key stops startup |
| `APP_HOST` | no | `localhost` | |
| `APP_PORT` | no | `8080` | 1 to 65535 |
| `APP_ENVIRONMENT` | no | `development` | |
| `APP_VERSION` | no | `1.0.0` | |
| `LOG_LEVEL` | no | `info` | `debug`, `info`, `warn` or `error` |
| `CORS_ALLOWED_ORIGINS` | no | none | Comma-separated browser origins, e.g. `https://app.example.com` |
| `TRUSTED_PROXY_HOPS` | no | `0` | Proxies in front of the API that append to `X-Forwarded-For`, 0 to 3. Set `3` on Render (verified 2026-12-20: Cloudflare, Render's load balancer and a local proxy each append) so rate limits, audit records and logs see each caller's address instead of a proxy's. Leave `0` with no proxy in front. Never set more than the proxies that append, or clients could choose their own address; see [Checking the proxy count](#checking-the-proxy-count) |
| `PAYSTACK_WEBHOOK_SECRET` | no | | Webhook signing secret (`whsec_...`). Unset: all webhooks refused with 401 |
| `DOJAH_APP_ID` | no | | Dojah app ID. Set the three Dojah variables together, or none to turn identity verification off |
| `DOJAH_SECRET_KEY` | with Dojah | | Dojah secret key; use sandbox keys |
| `DOJAH_BASE_URL` | with Dojah | | `https://sandbox.dojah.io` for sandbox. https, no path |
| `KYC_IDENTITY_HASH_KEY` | no | none: identity submission is off | 64 hex characters; generate with `openssl rand -hex 32`. Keys the hash that stops one BVN/NIN being verified on two accounts |
| `KYC_REQUIRE_LIVENESS` | no | `false` | Keep `false`. `true` makes approval wait for a liveness check after the BVN/NIN check, but the API has no way yet to receive a liveness result, so users would never be approved |
| `MAIL_DRIVER` | no | `log` | `log` logs emails instead of sending; `resend` sends through Resend |
| `RESEND_API_KEY` | with `resend` | | Resend API key (`re_...`) |
| `MAIL_FROM` | with `resend` | | Sender, e.g. `PaySplit <no-reply@example.com>`. Domain must be verified in Resend |

The API reads only `DB_URL` for the database. In `.env.example`, `DB_URL` is built from `DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASSWORD` and `DB_NAME`, which `docker compose` also uses to create the local database. Those references are filled in from `.env` itself, so to point the API elsewhere, set `DB_URL` directly. `docker compose` needs them set even for the test database (`make test-db-up`).

At startup, every variable is checked. If any are missing or invalid, the API exits and lists all problems in one log line. Error messages never include a secret's value.

**Logs** are JSON lines on stdout. Before a line is written, values under secret keys are replaced with `[REDACTED]`. Keys are compared in lowercase with everything but letters and digits removed. Any key containing `password`, `passwd`, `secret`, `token` or `privatekey` is redacted, as are these exact keys: `authorization`, `proxy_authorization`, `cookie`, `set_cookie`, `api_key`, `x_api_key`, `signature`, `x_paystack_signature`, `dsn`, `db_url`, `database_url`, `bvn`, `nin`, `otp`, `pin`, `cvv`, `card_number` and `pan`. A key that only ends in one of the exact names, such as `resend_api_key`, isn't caught, so name secret fields with one of the matching words. Account numbers (`account_number`, `nuban` and similar) keep only their last four digits.

### Checking the proxy count

Each proxy in front of the API appends the address it received the request from to `X-Forwarded-For`. The API reads the `TRUSTED_PROXY_HOPS`-th entry from the right, but only when the connection comes from a loopback or private address (the nearest proxy); otherwise, or when the header has fewer entries than the value, it uses the connection's own address. The access log line is written at `info` level, so check with `LOG_LEVEL` at `info` or `debug`.

To find the right value, or recheck it after a hosting change, always start from `0` and go up one at a time, never past `3`:

1. Set `TRUSTED_PROXY_HOPS` and redeploy.
2. Send a request with a forged header: `curl -s https://<your-host>/v1/healthz -H 'X-Forwarded-For: 6.6.6.6'`.
3. Find that request's `http request` line in the API logs and read `remote_ip`:
   - your own public address: keep this value;
   - `6.6.6.6`: the value is past your address, so clients could forge theirs. Set `0`;
   - anything else (a loopback, private or proxy address, for example Cloudflare's `172.64.0.0/13`): add 1 and repeat. If `3` still doesn't show your address, set `0`.

---

## API Documentation

### OpenAPI / Swagger UI

- **Spec:** [`api/openapi.yaml`](api/openapi.yaml) (and `.json`), Swagger 2.0 (OpenAPI 2.0).
- **Swagger UI:** Available at `GET /v1/docs/`
- **Raw spec:** `GET /v1/docs/openapi.json` (host and schemes stripped so "Try it out" uses the serving host)
- **Generate/update:** `make docs` (after changing a route or its annotations)
- **CI check:** `make docs-check` fails when the committed spec is stale
- **Spec matches the routes:** a gate test fails when a served route isn't documented, a documented route isn't served, or a rate-limited route doesn't document its 429

### Postman

- In Postman, choose **Import**, then select [`postman/paysplit.postman_collection.json`](postman/paysplit.postman_collection.json) and the two environment files next to it: `local` (`baseUrl` `http://localhost:8080`) and `production` (set `baseUrl`). Pick the environment in the top right
- Folders follow the flow: Health, Auth, Profile, KYC, Wallets, Beneficiaries, Rules, Salary, Splits, Dashboard, Transactions, Webhooks, Notifications, Admin. Log in (or Admin log in) first: it saves the tokens the other requests use, and list requests save the ids that later requests need
- Each request has a description and saved examples, and its tests check the envelope and that the status is one the spec documents
- A gate test keeps the collection honest: every documented route has a request, each request's expected statuses equal the spec's, examples are well-formed envelopes with documented statuses, every `{{variable}}` is defined, and nothing secret-looking is committed

### curl

[`scripts/curl-examples.sh`](scripts/curl-examples.sh) walks the main flows against a running API, checking each status and never printing tokens (needs `curl` and `jq`):

```sh
scripts/curl-examples.sh health
scripts/curl-examples.sh customer   # sign up, profile, wallet, rule, preview, then (with BVN) verification and the salary account
scripts/curl-examples.sh admin      # needs ADMIN_EMAIL and ADMIN_PASSWORD (make an admin with paysplit-admin create-admin)
scripts/curl-examples.sh all        # customer, then admin on that customer
```

With `MAIL_DRIVER=log` no email is sent, so for local runs set `LOCAL_DB_URL` to your local database and the script marks the new address verified there. Otherwise it asks for the code from the email. `BVN` and `BANK_CODE` with `ACCOUNT_NUMBER` turn on the steps that call the sandboxes:

- `BVN=22222222222` is the Dojah sandbox test BVN.
- In Paystack test mode, bank `057` account `0000000000` resolves, but Paystack refuses to make it a transfer recipient, so saving the beneficiary answers `422 recipient_refused`. Bank `057` account `1000000001` ("QA TEST") is accepted as a recipient.
- Test mode allows only 3 account lookups a day at real bank codes like `057`. After that, the lookup and saving a beneficiary answer `503 provider_unavailable` until the next day. Test bank code `001` looks up without limit, but Paystack won't make it a transfer recipient.
- A test pay-in is charged at once, but stays `processing` until Paystack's `charge.success` webhook reaches the API. That needs a public URL set on the Paystack dashboard, which `localhost` isn't.

With `MAIL_DRIVER=resend` the signup email really goes out: set `EMAIL` to an inbox you can read, and paste the code when the script asks.

### Responses

Every response body is a JSON envelope with exactly one key:

**Success:**
```json
{"data": {"id": "0193f0a2-7c1e-7b55-9d2a-3f4e5a6b7c8d", "email": "ada@example.com"}}
```

**Failure:**
```json
{"error": {"code": "invalid_input", "message": "one or more fields are invalid", "request_id": "5f0c7a52-0a3e-4f0e-9b8b-8f4b3f2d1c6a", "fields": {"email": "Email address is not valid"}}}
```

- `code` is stable. Clients should switch on it, never on `message`, which may change.
- `request_id` matches the `X-Request-ID` response header and the server logs.
- `fields` appears only on validation errors.

### Status Code Map

| Status | When | Example `code` |
|---|---|---|
| 400 | Invalid fields or a malformed body | `invalid_input`, `malformed_body` |
| 401 | Not signed in, or wrong credentials | `invalid_credentials` |
| 403 | Signed in, but not allowed | `forbidden`, `admin_required`, `customer_required` |
| 404 | No such resource or route | `not_found`, `user_not_found` |
| 405 | Route exists, method doesn't (`Allow` header lists the methods) | `method_not_allowed` |
| 409 | Clashes with current state | `user_already_exists` |
| 413 | Body over 1 MiB | `body_too_large` |
| 415 | `Content-Type` is not `application/json` | `unsupported_media_type` |
| 422 | Well formed, but a product rule forbids it | `business_rule_violated` |
| 429 | Too many requests | `rate_limited` |
| 500 | Anything unexpected. The detail is logged, never sent | `internal_error` |
| 503 | The request ran out of time (8s), a service PaySplit depends on can't answer right now, or `/v1/readyz` failed | `timeout`, `provider_unavailable`, `not_ready` |

Request bodies must be `Content-Type: application/json`, a single JSON object with no unknown fields, and at most 1 MiB.

---

## Health Checks

Every route, health checks included, is under `/v1/`. The API refuses to start if a module registers a route outside it.

- `GET /v1/healthz`: liveness. `200` whenever the process can serve HTTP; it never checks the database, so a database outage doesn't get the process restarted.
- `GET /v1/readyz`: readiness. `200` when the database answers a ping within 2s, otherwise `503 not_ready`. The reason is logged, not returned.

---

## Core Features

### Authentication & Accounts

- **Signup:** `POST /v1/auth/signup` — registers a user and sends email verification
- **Login:** `POST /v1/auth/login` — returns access and refresh tokens
- **Email verification:** 6-digit codes, 15-minute expiry, rate-limited resends
- **Password reset/change:** Forgot and reset flows with codes
- **Sessions:** Access tokens last 15 minutes; refresh tokens last 30 days with rotation
- **Rate limits:** Public auth routes limited per IP and per email using token buckets

### Profile & Onboarding

- PATCH `/v1/me` — update country, phone, salary day
- Country `NG` (Nigeria) is supported for phone number formatting
- `salary_day` (1-31) is the expected salary day; `next_salary_date` shows the next such date
- Onboarding steps: `email`, `profile`, `kyc`, `salary_account` with `next_step` and `complete`

#### Re-authentication

Sensitive changes need the current password in the same request:

- changing a phone or country that is already set (`PATCH /v1/me` and `PATCH /v1/admin/me`) needs `current_password`. Setting them the first time, and changing names or the salary day, don't
- changing the password (`POST /v1/auth/password/change`) already asks for `current_password`

A wrong password counts toward the sign-in lockout just as a failed login does. Five wrong passwords in a row, from any of these routes, lock sign-in and sensitive changes for 15 minutes; the owner gets a security alert, and requests get `429 too_many_password_attempts` until the lockout ends. A right password resets the count. Each wrong password is audited as `auth.reauth_failed`.

#### Closing an account

- `GET /v1/me/closure` lists what keeps the account open, in this order: `money_left` (money still held in the salary account, wallets or payouts in progress), `transfers_pending` (beneficiary transfers not yet settled) and `salary_unsplit` (salary no split has taken). `can_close` is true when the list is empty
- `POST /v1/me/close` with `current_password` closes it. A wrong password counts toward the sign-in lockout, as above. If anything is left the answer is `422 account_not_empty` and nothing changes
- Wallets can't be withdrawn from, so an account that still holds money is closed by support

Closing ends every session and code, pauses the active split rules and closes the salary account; the owner gets a security alert. Every record is kept: transactions, splits, transfers, receipts, statements and the audit trail. A closed account can't sign in (`403 account_closed`, which only the right password learns), refresh a session or reset its password, gets no split reminders, and its email stays taken.

The other modules close what they hold first, under their own locks, and only then are the checks run, all in one transaction. A salary payment or split that is under way either finishes first and blocks the closure, or arrives after it on a closed account.

#### Closing and reopening an account as support

- `GET /v1/admin/users/{id}/closure` shows whether a customer's account is closed, since when, and what it still holds
- `POST /v1/admin/users/{id}/close` closes it whatever it holds. Money in the salary account, wallets and payouts stays where it is, frozen, and transfers already on their way still settle. Everything else happens as when users close their own
- `POST /v1/admin/users/{id}/reopen` reopens a closed account: the user can sign in again and the money is theirs to use, and Run Now can split salary that arrived while it was closed. Split rules stay paused for the user to resume. If the bank hadn't deactivated the salary account yet it comes back as it was; otherwise it shows `failed` with next step `retry`, and opening it again gives a new account number on the same balance
- Both need a `reason` (1 to 500 characters, kept in the audit log) and the admin's `current_password`, which counts toward the admin's own sign-in lockout. The customer gets a security alert. Closing a closed account or reopening an open one is `409`; admin accounts are `404`

### Identity Verification (KYC)

- `GET /v1/kyc/status` — check verification status
- `POST /v1/kyc/identity` — submit BVN or NIN
- Supported statuses: `not_started`, `in_progress`, `pending_review`, `action_required`, `approved`, `rejected`, `reverification_required`
- Only `approved` users may take restricted financial actions
- Verification limits per tier: tier 0 (unverified) moves nothing; tier 1 (approved) up to ₦1,000,000 per transaction and ₦5,000,000 per day

### Salary Account

- Dedicated virtual account at Paystack for salary collection
- Auto-provisioned after identity verification is approved
- `POST /v1/salary-account` — open on demand or retry a failure
- Salary payments arrive as Paystack `charge.success` webhook events
- One income per payment reference (`salary:incoming_reference`)
- When the user's account closes, the salary account closes too and keeps its number for the records. A background worker deactivates it at Paystack (`DELETE /dedicated_account/{id}`) within a minute, retrying with a growing wait up to an hour; a refusal is kept and audited as `salary_account.deactivation_refused` for a person to look at. Salary that still arrives before then is recorded but not split

### Wallets

- Create, view, edit, and delete wallets with categories and optional target amounts
- `target_progress` shows balance over target in basis points (capped at 10000)
- `recent_activity` — 10 newest ledger entries
- At most 20 wallets per user
- Delete refused for wallets with balance or in-use split rules/transfers

### Beneficiaries

- Save and manage external beneficiaries with bank account details
- `bank_code` must resolve from `GET /v1/banks`
- Account numbers masked (`******6789`) in responses and audit records
- At most 100 beneficiaries per user
- One live beneficiary per bank account
- Delete hides beneficiary but keeps row for past transfers
- The account is checked with Paystack before it is saved: one the bank can't find is `422 account_not_resolved`, and one Paystack resolves but won't send transfers to is `422 recipient_refused`. Nothing is saved either way, and Paystack's reason for a refusal is logged for operators, never shown to the user
- When Paystack is rate limiting or failing, listing banks, looking up an account and saving a beneficiary answer `503 provider_unavailable`: try again later. Background work (transfers, verification) retries on its own instead

### Split Rules

- Fixed amount or percentage allocation to wallets or beneficiaries
- Priority 1 (highest) through 10 (lowest); equal priorities: older rule first
- One rule per wallet or beneficiary; at most 50 rules per user
- Percentage rules: `basis_points` of the original confirmed salary (e.g. `2500` is 25%)
- Percentage calculation base does not reduce after higher-priority rule executes
- Draft rules never run; creating one doesn't need identity verification
- Lifecycle: draft → `POST /v1/rules/{id}/activate` → active ⇄ `pause` / `resume` → paused. Activating and resuming need identity verification (`403 kyc_required`) and the rule's wallet or beneficiary still there (`422 rule_destination_deleted`). Pausing never needs verification. Repeating a move changes nothing; any other move is `409 rule_status_conflict`
- `DELETE /v1/rules/{id}` — removes a rule in any status; it stops running and frees its destination for a new rule. The row and audit trail stay for splits that ran it
- An active rule blocks deleting its wallet or beneficiary (`422 wallet_in_use` / `beneficiary_in_use`); pause or delete the rule first
- Wallet and beneficiary details carry `split_rule`: the rule that pays them (status, method, amount or basis points, priority), or `null`. Open or change it under `/v1/rules/{id}`; with no rule, `GET /v1/rules/destination` starts a new one with the destination chosen
- `GET /v1/rules?status=active` — filter by `draft`, `active` or `paused`; leave it out for all
- `PATCH /v1/rules/{id}/priority` — move a rule; within a priority the older rule still runs first
- `POST /v1/rules/preview` — try your rules on a salary amount (`include_drafts` adds drafts; paused rules are left out). Nothing is saved:

```sh
curl -X POST localhost:8080/v1/rules/preview -H 'Authorization: Bearer <access_token>' \
  -H 'Content-Type: application/json' -d '{"amount": 50000001, "include_drafts": true}'
```

How a split shares out a salary (the preview and the split run use the same engine):

- Rules run in priority order. Percentages are of the whole salary and round down to the kobo; the kobo left over stays in the salary account.
- A rule gets all it asks for or nothing. One asking for more than is left is `skipped_insufficient_funds`, and later rules still run. A percentage that rounds to 0 kobo is `skipped_zero_amount`.
- Allocations never add up to more than the salary.

### Salary Splits

- A confirmed salary pay-in is split by your active rules as soon as it is recorded. Without identity verification or an active rule it stays in the salary account, unsplit
- Each pay-in is split at most once, however often the webhook is delivered
- A split spends only that pay-in: salary left over from earlier months is never swept into it
- Wallets are paid at once. A beneficiary's share moves to your payout hold, money on its way to the bank, until its transfer settles; a transfer that is not sent returns it to the salary account
- Whatever isn't allocated stays in the salary account
- Status: `pending` while a transfer is waiting, `successful` when every rule was paid, `partially_completed` when some were and others were skipped or failed, `failed` when none were
- Each split records every rule as it was (name, destination, method, amount, priority), so history survives later edits and deletes

#### Split History

- `GET /v1/splits` lists your splits newest first, 20 a page (`limit` 1 to 100, pass `next_before` as `before` for the next page). Each shows when it ran, the salary, what it could spend, the totals to wallets and beneficiaries, the remainder, its status and its items counted by status
- `GET /v1/splits/{id}` shows every rule as it ran: destination, method, amount or basis points, priority, requested and actual amounts, status, and why a rule was skipped or a payout failed
- Each beneficiary item carries its payout's latest attempt (`transfer`): status, attempt number and reference, so a payout still in flight shows where it is
- The record keeps the names and amounts it ran with, so editing or deleting a rule, wallet or beneficiary later doesn't change it

#### Run Now

Salary that arrived before you were verified or had an active rule waits, unsplit, until you split it by hand:

- `GET /v1/splits/run-now` lists waiting salary payments, oldest first (at most 12), each with what splitting it alone would do now: every active rule in order, what it asks for and what it would get
- `POST /v1/splits/run-now` with `{"income_id": "..."}` splits one payment, or with `{"all": true}` splits all of them oldest first, up to 12 per call, each against what the ones before it left. With `all`, the splits succeed or fail together
- Each payment gets its own split, recorded with trigger `manual`. The result lists every item as `successful`, `pending`, `failed` or `skipped`, with counts
- A payment is never split twice: one that already has a split gets `409 income_already_split`, and nothing left gets `422 nothing_to_split`. What a split doesn't take stays in the salary account and is never split again
- Needs an `Idempotency-Key`, so a double click returns the first result

### Beneficiary Transfers

- Each beneficiary share a split holds is queued as a transfer in the same transaction, and a background worker sends it through Paystack (`POST /transfer`, test mode) within a few seconds
- Before sending, the worker checks that you are still verified and within your limits: ₦1,000,000 per transfer and ₦5,000,000 per day, the day running from midnight in Lagos. Transfers that may still pay out count toward the day
- A transfer that is refused, by a limit or by Paystack, sends nothing: its money goes back from the payout hold to the salary account, the split item is marked `failed` with the reason (`kyc_required`, `transaction_limit`, `daily_limit` or `rejected`), and the split's totals and status follow
- An accepted transfer stays held until Paystack reports the outcome. A request whose outcome is unclear, such as a timeout, is never sent again blindly: the money stays held and the transfer is not retried until its outcome is confirmed
- A reconciler checks every transfer whose outcome is still open with Paystack (`GET /transfer/verify/{reference}`), every 30 seconds in the background or at once through `POST /v1/admin/transfers/reconcile` (admins only):
  - a final status settles the transfer as an event would; one still in progress is checked again later, waiting longer each time up to an hour
  - a transfer Paystack has no record of 10 minutes after it was sent never arrived: that attempt is marked `failed` with `not_sent` and the payout is sent again under a new reference, after a short wait. After 3 attempts the money goes back to the salary account and the item is `failed` with `not_sent`
  - where Paystack's amount or status disagrees with ours, nothing changes: the mismatch is recorded, logged and returned for a person to look at
- Paystack's `transfer.success`, `transfer.failed` and `transfer.reversed` events settle a transfer. Each event is checked with Paystack (`GET /transfer/verify/{reference}`) and the status Paystack reports then is what counts:
  - paid: the money leaves the payout hold for good and the split item is `successful`
  - failed: the money goes back to the salary account and the item is `failed` with `provider_failed`
  - reversed, before or after it was paid: the money goes back to the salary account and the item is `failed` with `reversed`
- A transfer only moves forward, so a repeated or late event never undoes a newer outcome
- Every attempt has its own reference, and a split item never has more than one live transfer

### Split and Transfer Notifications

Each notice lands in your inbox (`GET /v1/notifications`) and is emailed:

- **Your salary was split:** what went to wallets and beneficiaries and what stays in the salary account, once per split
- **Some split rules were skipped:** the rules there wasn't enough salary left for, once per split
- **Transfer sent:** a receipt for each beneficiary payout that settles as paid
- **Transfer failed:** a payout that was refused, failed or reversed, with the reason, once its money is back in the salary account
- **Sending a transfer again:** a payout that never reached the bank and is being sent again, with the attempt number

A notice is written in the same transaction as the change it reports and is keyed by the split, item or attempt, so repeated webhooks or reconciler passes never send it twice. Notices carry amounts and beneficiary names, never account numbers. Transfer receipts are optional email; the others are always sent.

### Scheduled Notices

- **Your salary split is coming up:** the day before your salary day, if you have an active split rule. A salary day the month doesn't have (say the 31st in April) falls on its last day
- **Your monthly summary:** early on the 1st, what arrived in your salary account last month and what was split, if anything moved

Dates are in Lagos time. A background sender sends them every 15 minutes, 100 users at a time; admins can run a batch at once with `POST /v1/admin/notices/run` (audited as `notices.sent`). Progress is saved with each batch, so a run that stops resumes where it left off, and each user gets each notice once however often it runs.

### Notification Preferences

`GET /v1/notifications/preferences` lists every notice and whether it is emailed. `PUT /v1/notifications/preferences` switches email on or off for the notices it names; the rest keep their setting:

```json
{ "preferences": [ { "type": "monthly_summary", "email": false } ] }
```

- Optional, emailed until you switch them off: `salary_received`, `disbursement_receipt`, `split_reminder`, `monthly_summary`
- Mandatory, always emailed: security, account and service notices, failed transfers and split results. Switching one off is refused with `422 notification_mandatory`, and nothing in that request is applied
- Every notice still appears in your inbox, and preferences never change how money moves

### Dashboard & Transaction History

- Dashboard summary: salary account, balance, received amount, allocated amount, Wallet balances, remaining salary, next expected salary/split date, verification prompts
- Transaction detail view with receipts for supported completed transactions
- Download account statements in CSV or PDF

#### Dashboard

- `GET /v1/dashboard` summarises your money in one read: the salary account (details and balance), every wallet and their total, the salary left, and the five newest transactions
- Totals cover one calendar month in Lagos time, this month unless you pass `month=YYYY-MM`; the response labels the period (`December 2026`, first and last day)
- `salary_received` counts only salary that arrived. Wallet allocations and beneficiary transfers move money you already received and are never counted as income
- `total_allocated` is wallet allocations plus beneficiary transfers Paystack confirmed. Transfers still waiting are shown apart in `pending_transfers` (from any month) and never counted as allocated; failed and reversed ones are not counted
- `expected.salary_date` comes from the salary day on your profile, and `expected.split_date` is the same day once you are verified, have an active salary account and an active rule (salary is split as it arrives). Both are estimates, not confirmed payments
- `run_now.available` is true when salary waits to be split and Run Now can split it: you are verified, have an active rule and money in the salary account
- `prompts` lists the steps still to take, most important first: complete your profile, verify your identity, open the salary account, set your salary day, create a split rule, or use Run Now
- Balances, totals and wallets are read in one read-only snapshot of the database, so they describe the same moment

#### Transaction History

- `GET /v1/transactions` lists every money movement newest first, 20 a page (`limit` 1 to 100, pass `next_before` as `before` for the next page): salary received, wallet allocations and beneficiary transfers
- Each row shows its reference, description, type, category, source, destination, time, amount in kobo and status
- A beneficiary transfer is `pending` while it settles, `retrying` while one that never reached the bank is sent again (its reference becomes the new attempt's), then `successful`, `failed` or `reversed`. Failed and reversed transfers stay listed
- Filters combine: `type`, `status`, `destination_id` (a wallet or beneficiary), `from` and `to` (dates in Lagos time, both inclusive) and `search` (part of a reference or description, ignoring case)
- Each row is written in the same transaction as the movement it reports and is keyed by its source, so a repeated Paystack event never adds a row, and a status only moves forward (a paid transfer can only become reversed)
- Movements from before this history existed aren't listed

#### Statements

- `GET /v1/statements?from=YYYY-MM-DD&to=YYYY-MM-DD&format=csv` downloads your transactions for a period as a CSV file (`format=pdf` for a PDF), oldest first. Days are in Lagos time and both are included; without them the statement covers this month up to today. A statement covers at most 366 days and 5,000 transactions (422 `statement_too_large` beyond that)
- Columns: `date`, `time`, `reference`, `type`, `status`, `description`, `category`, `source`, `destination`, `amount_kobo`, `amount_ngn`, `provider_reference`, `rule`, `failure_reason`, `journal_id`. Failed and reversed transactions are listed with their reason
- The last lines have type `total`: salary received, allocated to wallets, sent to beneficiaries and total allocated, counting only what succeeded, then transfers still waiting, which are not counted. For a calendar month these totals equal the dashboard's
- Before the file is made, every successful line is matched to its own credit in the ledger journal it names; if any line disagrees with the ledger, no statement is issued (500)
- Names and descriptions come from users, so a cell that a spreadsheet would run as a formula (starting with `=`, `+`, `-` or `@`) is prefixed with `'`
- `format=pdf` gives the same statement as an A4 landscape PDF (`paysplit-statement-<from>-to-<to>.pdf`): date and time, full reference, type, description, wallet or beneficiary, status and amount in naira, with failed and reversed lines marked, then the same totals as the CSV. It passes the same ledger check, and the same statement always produces the same file

#### Transaction Detail and Receipts

- `GET /v1/transactions/{id}` shows one transaction: everything in its list row, plus the split run and rule it came from, Paystack's reference (the transfer code for a transfer, the payment id for salary), the fee (always 0) and, when it failed or was reversed, why and what happens next
- A transfer whose outcome Paystack hasn't confirmed (a timeout, an unknown answer) stays `pending` or `retrying`. It is never shown as failed until Paystack says so
- `GET /v1/transactions/{id}/receipt` returns the receipt of a successful transaction, as JSON: references, type, description, amount and fee in kobo, source, destination, when it happened and completed, and the ledger journal that moved it
- Each receipt is checked against that journal when it is issued: the journal must credit the receipt's amount to the wallet, salary or payout account it names. A receipt that doesn't match the ledger is never issued (500)
- Pending, retrying, failed and reversed transactions have no receipt (422 `receipt_unavailable`). Another user's transaction, or a malformed id, is 404 `transaction_not_found`

### Admin Accounts

- Admin users created with `make admin` CLI or Docker entrypoint
- Admin routes separate from customer routes; admin token required for most endpoints
- The two never mix: a customer session on an admin route gets `403 admin_required`, and an admin session on a customer route (`/v1/me`, wallets, rules, verification, salary account and the rest) gets `403 customer_required` before anything runs
- Admin can view users, salary transactions, Wallets, Beneficiaries, split rules and execution outcomes
- Admin can initiate salary pay-ins to verified users' salary accounts

#### Platform totals and customers

- `GET /v1/admin/stats` counts customers (closed accounts included, admins never), how many passed identity verification and how many haven't, how many accounts are closed, and totals the salary paid in from confirmed receipts (kobo)
- `GET /v1/admin/users` lists customers newest first. `search` matches the email, first name, last name or full name, ignoring case; pass `next_before` back as `before` for the next page (`limit` 1 to 100, default 20). Each customer shows `verified` and `payin`: whether they can receive a test pay-in and, if not, why (`payin_kyc_required` or `payin_no_salary_account`), decided by the same rule the pay-in uses
- `GET /v1/admin/users/{id}` shows one customer: profile with the phone masked, verification status and limits, salary account, pay-in eligibility and when the account was closed. Admin accounts are `404`

#### Customer configuration and splits

- `GET /v1/admin/users/{id}/configuration` shows how a customer has set up their salary: wallets with balances, beneficiaries with only the last four digits of each account number, and every split rule they have had with its destination, method, value, priority and status. Deleted rules come after the live ones with `deleted_at` set; a rule whose wallet or beneficiary is gone has a null destination name
- `GET /v1/admin/users/{id}/splits` pages the customer's split runs, newest first, with where the money went and how many rules succeeded, are pending, failed or were skipped (`before`, `limit` 1 to 100). Open a run's `income_id` under `/v1/admin/salary-transactions/{id}` for each rule as it ran, with skip and failure reasons

#### Salary transactions

- `GET /v1/admin/salary-transactions` lists every confirmed salary receipt, newest first, with its customer, amount (kobo), reference, paid and recorded times, and a summary of the split that took it (`split` is null while unsplit). Filter by `user_id`, the day paid (`from` and `to`, Lagos time, both inclusive), split `status` (`unsplit` or `split`), or `search` part of the reference; page with `before` and `limit`
- `GET /v1/admin/salary-transactions/{id}` adds the Paystack transaction id and channel, and the split in full: every rule in the order it ran with its method, value, priority, what it asked for and got, and its status (`successful`, `pending`, `failed` or `skipped`) with the reason. Rules and destinations show as they were when the split ran, so later edits and deletions don't change the record

### Reconciliation

Once a day, and whenever an admin asks, a reconciliation run checks the ledger and recent transfers after the fact. The database already refuses an unbalanced journal or an edited entry when it is written; this finds anything that got past it, and anything Paystack describes differently:

- every journal's entries sum to zero, and there are at least two
- every account's cached balance equals the sum of its entries
- every entry's running balance equals the sum of its account's entries up to it
- every transfer settled in the last 7 days that reached Paystack is described the same way there (`GET /transfer/verify`, up to 1,000 a run): a paid transfer Paystack reversed or has no record of, a failed one it paid, or a different amount is a finding. If Paystack can't answer for one transfer, the check fails and keeps its earlier findings

```sh
# The newest 10 runs and every open finding.
curl localhost:8080/v1/admin/reconciliation -H 'Authorization: Bearer <admin_access_token>'

# Run every check now (409 reconciliation_running if one is already running).
curl -X POST localhost:8080/v1/admin/reconciliation/run -H 'Authorization: Bearer <admin_access_token>'
```

- A run is `clean`, `findings`, or `failed` when a check couldn't finish. A failed check's open findings are kept, not cleared
- Each disagreement is one finding, with `expected` (what the records say) and `actual` (what was found), in kobo. It stays open across runs until a run no longer finds it, then it is resolved
- Every new and cleared finding is in the audit log (`reconciliation.mismatch_found`, `reconciliation.mismatch_cleared`), and so is every run (`reconciliation.ran`): `system` for the daily run, the admin for one they started
- One run at a time across every API instance. A run left running by a stopped process gives way after an hour, and a failed daily run is tried again an hour later

### Test Salary Pay-ins

Admins can send a test salary payment to a customer, to run the real pay-in flow end to end. Paystack test mode only; no real money moves.

```sh
# Review the user: verification, salary account, active split rules.
curl localhost:8080/v1/admin/users/<user_id>/payin-eligibility -H 'Authorization: Bearer <admin_access_token>'

# ₦500,000.00 to their salary account.
curl -X POST localhost:8080/v1/admin/payins -H 'Authorization: Bearer <admin_access_token>' \
  -H 'Content-Type: application/json' -H "Idempotency-Key: $(uuidgen)" \
  -d '{"user_id": "<user_id>", "amount": 50000000}'

# Follow it until it is confirmed.
curl localhost:8080/v1/admin/payins/<payin_id> -H 'Authorization: Bearer <admin_access_token>'
```

- Only for a user who passed identity verification and has an active salary account (`422 payin_kyc_required` or `payin_no_salary_account`). The review endpoint says which, before anything is sent.
- The pay-in is a Paystack test bank charge for the user's Paystack customer, the owner of their salary account. Amount is kobo, ₦100.00 to ₦10,000,000.00.
- It starts `processing`. It becomes `confirmed` only after Paystack's `charge.success` reaches `POST /v1/webhooks/paystack`, the payment is verified with Paystack and the salary account records the income, the same path as a real salary. The webhook URL set on the Paystack dashboard must reach this server.
- A charge Paystack refuses or declines is `failed`, with a reason. Opening a `processing` pay-in checks it with Paystack first.
- Once confirmed, `split` shows the run the income started: its status, the salary it split (`base`), what went to wallets and beneficiaries, the `remainder` left in the salary account, and how many rules succeeded, are pending, failed or were skipped. It is `null` until the income is split. The run stays `pending` while a beneficiary transfer is unconfirmed, and is never `successful` before Paystack confirms it.
- `GET /v1/admin/payins/{id}` also returns `split_items`: every rule in the order it ran, with what it asked for (`requested`), what was left for it (`available`), what it got (`actual`), its status, and the skip or failure reason.
- Every pay-in is audited (`payin.initiated`, then `salary.received` once confirmed). At most 10 starts a minute per IP.

### Idempotency

Every POST that moves money takes an `Idempotency-Key` header (1 to 255 visible ASCII characters, new for each operation).

- Same key, same method, path and body (first request finished): stored status and body, with `Idempotent-Replayed: true`. The work doesn't run again.
- Same key while first request is still running: `409 idempotency_in_progress` with `Retry-After: 1`
- Same key, different request: `422 idempotency_key_reused`
- No key or malformed one: `400 idempotency_key_required`
- Keys belong to the signed-in user, so two users can use the same key
- Keys expire 24 hours after first use; a background worker deletes them

---

## Database

PostgreSQL through `pgx/v5` (`internal/platform/database`):

- `OpenDB` opens the pool. Every connection runs in UTC with a 30s `statement_timeout` and a 60s `idle_in_transaction_session_timeout`.
- `UnitOfWork.Do(ctx, fn)` runs `fn` in one transaction. Stores run every query through `database.FromContext(ctx, pool)`, so the same store code works inside and outside a transaction. A `Do` inside another `Do` joins the outer one.
- `Migrator` applies the SQL files in the `migrations/` folder with [golang-migrate](https://github.com/golang-migrate/migrate) (`000001_name.up.sql` / `000001_name.down.sql`). Every run holds a PostgreSQL advisory lock, so two instances starting together take turns. Each file runs as one transaction. If a file fails, the version is marked dirty and must be fixed by hand.
- The API applies pending migrations from `migrations/` (embedded in the binary) before it serves. A database left dirty by a failed migration stops startup until it is fixed by hand. A build older than the database (for example a `bin/paysplit-admin` built before the latest migration) stops with "the database is at migration N, newer than this build's latest": rebuild it from the current code (`make admin`) and run it again. See `migrations/README.md` for the rules every migration follows.

### Database Tests

Database tests use a separate, throwaway PostgreSQL server, never the development database:

```bash
make test-db-up   # postgres:18 on localhost:5433, data in memory
make test         # TEST_DATABASE_URL defaults to that server
make test-db-down
```

Each test calls `dbtest.New(t, migrations)`. That creates a database with a random `paysplit_test_` name, applies the migrations, and drops the database when the test ends, so tests can run in parallel. Without `TEST_DATABASE_URL`, database tests are skipped.

### End-to-End Scenarios

`test/e2e` runs the whole API with the same module wiring as production, through `app.NewHarness`, with a stub identity provider, the log mailer and a fast password hash, against its own test database and the fake Paystack provider. Webhooks are signed with HMAC-SHA512 and checked by the real verifier. `make test-e2e` runs only these. `make test` and CI run them with everything else.

| Scenario | What must hold |
|---|---|
| Duplicate webhooks | A salary event delivered 8 times at once and again later is recorded and split once. Repeated `transfer.success` and a late contradicting `transfer.failed` settle a transfer once. An unsigned webhook is refused and never stored |
| Timeout then verify | A transfer whose reply was lost is found at Paystack and never sent twice. One that never arrived waits out the 10-minute grace period, then goes again once under a new reference |
| Concurrent Run Now | 12 simultaneous requests for one waiting salary split it once. The same key sent at once gives one run |
| Insufficient funds | A rule that doesn't fit is skipped whole (`insufficient_funds`); later rules that fit are still paid |
| Reversal | A paid transfer reversed later returns its money to the salary account and shows as reversed |
| Identity gate | An unverified customer can't open a salary account, activate a rule or open Run Now. An admin pay-in is refused. Unknown fields like `status` or `role` are rejected. A mismatched or already used BVN doesn't verify |
| Rounding | 33.33%, 33.33% and 33.34% on 1, 7, 9,999 ... 99,999,999 kobo: each share is rounded down, zero shares are skipped, and every kobo is either allocated or left in the salary account. Rules over 100% are refused |

After every passing scenario the suite checks that every journal sums to zero, no account is overdrawn, no salary is split twice and no split item has two transfers in flight. It then runs a reconciliation, which must come back clean.

---

## Container

```bash
make docker-build   # builds paysplit-api:dev
docker run --rm -p 8080:8080 \
  -e DB_URL='postgres://user:password@host:5432/paysplit?sslmode=require' \
  -e PAYSTACK_SECRET_KEY='sk_test_...' \
  paysplit-api:dev
```

- The image holds two static binaries (about 52 MB together) on distroless (`static-debian13:nonroot`): no shell, runs as non-root
- The image listens on `0.0.0.0:8080` (`APP_HOST`, `APP_PORT`) with `APP_ENVIRONMENT=production`
- No secrets are baked in; all config comes from environment variables at run time
- The image also holds the admin CLI at `/paysplit-admin`
- On start the API applies pending migrations, then serves. On `SIGTERM` or `SIGINT` it stops accepting connections and gives in-flight requests up to 15s to finish
- Point the host's health check at `GET /v1/healthz` and its readiness check at `GET /v1/readyz`

---

## CI / Checks

Every pull request runs `.github/workflows/ci.yml`:

| Job | What it runs |
|---|---|
| Format, vet, test | `gofmt -l`, `go mod verify`, `go mod tidy` diff, `make docs-check` (spec is current), `go build`, `go vet`, `go test -race -shuffle=on` |
| golangci-lint | the linters in `.golangci.yml` |
| govulncheck | known vulnerabilities reachable from our code, including the Go standard library |
| Pre-commit hook tests | `scripts/githooks/pre-commit_test.sh` |

Run most of them locally with `make ci` (needs [golangci-lint](https://golangci-lint.run) installed, `make test-db-up` first, and your changes under `api/`, `cmd/` and `internal/` committed, since `docs-check` fails on uncommitted files there; CI also verifies and tidies modules, builds every package, and runs tests shuffled with database tests required), or one at a time with `make fmt-check`, `make vet`, `make lint`, `make test`, `make vuln` and `make test-hooks`.

The Go toolchain is pinned by the `toolchain` line in `go.mod`. With the default `GOTOOLCHAIN=auto`, `go` downloads that version on first use. Raise it when govulncheck reports a standard-library fix, and bump the pinned `golang` image in the `Dockerfile` to the same version, since the image builds with that toolchain only.

### Pre-commit hook

Install it once per clone:

```bash
make hooks
```

This sets `core.hooksPath` to `scripts/githooks`. On each commit, the hook checks the staged Go files:

1. `gofmt` on the staged content. A file that is badly formatted, or does not parse, blocks the commit.
2. `go vet` on the packages those files belong to.
3. `go test` on the same packages.

With a warm build cache it takes a few seconds. Database tests are skipped unless your shell exports `TEST_DATABASE_URL`; with it, a commit touching packages with database tests can take 30 seconds or more. Vet and tests read the working tree, so stage whole files rather than parts of them. CI runs the full suite on every pull request.

---

## Project Structure

```
paysplit/
├── cmd/
│   ├── api/              # The API server
│   └── paysplit-admin/   # Operator CLI (create-admin)
├── internal/
│   ├── app/              # Composition root: wiring, routes, workers, flow tests
│   ├── contracts/        # Interfaces, DTOs and sentinel errors shared by modules
│   ├── platform/         # Infrastructure: config, database, httpx, ratelimit, validator, logx, clock, crypto, money
│   ├── modules/          # One module per concern: auth, kyc, ledger, wallet, beneficiary, salary, rules,
│   │                     # splits, transfers, webhooks, payins, idempotency, notify, reporting, audit,
│   │                     # reconciliation, admin
│   └── providers/        # Adapters: paystack, dojah, mailer
├── migrations/           # Numbered SQL migrations, embedded in the binaries
├── api/                  # Generated OpenAPI spec (make docs) and the Go file that embeds it
├── postman/              # Postman collection and environments
├── docs/                 # Architecture, tool choices, provider endpoints
├── test/                 # Hand-written fakes and end-to-end scenarios
├── scripts/              # curl examples and git hooks
├── Makefile              # Build, test, docs and check targets (make help)
├── compose.yaml          # Local PostgreSQL (db) and a throwaway one for tests (db-test); its api service isn't wired to .env yet
└── Dockerfile            # Multi-stage build onto distroless
```
