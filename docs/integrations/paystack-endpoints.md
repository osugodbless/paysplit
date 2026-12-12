# Paystack endpoints

PaySplit calls only the Paystack endpoints listed here, in test mode only. The client in `internal/providers/paystack` keeps the same list as an allowlist and refuses anything else, and `TestAllowlistMatchesDocs` fails when the two drift apart.

Each endpoint's method, path and parameters come from the Paystack MCP (`get_paystack_operation`). Response shapes come from the response examples in [PaystackOSS/doc-code-snippets](https://github.com/PaystackOSS/doc-code-snippets/tree/main/src/api), the snippet source the Paystack MCP points to, and from test-mode calls made through the MCP.

| Method | Path | MCP operation | Why PaySplit needs it | Side effects in test mode | Called from | Approved |
| --- | --- | --- | --- | --- | --- | --- |
| GET | /bank | `bank_list` | List Nigerian banks that accept transfers, so a user can pick a beneficiary's bank | None (read only) | `paystack.Client.ListBanks` | 2026-12-12 |
| GET | /bank/resolve | `bank_resolveAccountNumber` | Confirm the account name behind an account number before a beneficiary is saved | None (read only) | `paystack.Client.ResolveAccount` | 2026-12-12 |
| POST | /customer | `customer_create` | Register the user as a Paystack customer, the owner of their salary account | Creates a customer on the test integration; the same email returns the existing customer | `paystack.Client.OpenDedicatedAccount` | 2026-12-12 |
| POST | /dedicated_account | `dedicatedAccount_create` | Open the user's dedicated virtual account, where their salary is paid | Assigns a test-bank account number to the customer; asking again for the same customer returns the same account. No money moves | `paystack.Client.OpenDedicatedAccount` | 2026-12-12 |
| POST | /transferrecipient | `transferrecipient_create` | Register a beneficiary's account as a transfer recipient so transfers can be sent to it | Creates a transfer recipient on the test integration; a duplicate account number returns the existing recipient | `paystack.Client.CreateRecipient` | 2026-12-12 |

Also approved on 2026-12-12 but not called, because the two calls above already return the existing customer and account on a retry: `GET /dedicated_account` (`dedicatedAccount_list`, filtered by customer) and `GET /dedicated_account/available_providers` (`dedicatedAccount_availableProviders`). Add them to the table and the allowlist before calling them.

## Response shapes

Every response is `{"status": bool, "message": string, "data": ...}`. On failure `status` is `false` and the body also carries `type` and `code`, for example `{"status": false, "message": "Could not resolve account name. Check parameters or try again.", "type": "validation_error", "code": "invalid_bank_code"}` (seen from `GET /bank/resolve` in test mode).

- `GET /bank`: `data` is a list of banks (`name`, `code`, `type`, `active`, `is_deleted`, `supports_transfer`, `currency`, ...). With `use_cursor=true`, `meta.next` is the cursor for the next page and is `null` on the last.
- `GET /bank/resolve`: `data` is `{"account_number", "account_name"}`.
- `POST /customer`: `data` holds `id` (integer), `customer_code` (`CUS_...`), `email`, `first_name`, `last_name` and `phone`.
- `POST /dedicated_account`: `data` holds `id` (integer), `account_number`, `account_name`, `active`, `assigned`, `currency`, `bank` (`name`, `id`, `slug`) and `customer` (`id`, `customer_code`, ...).
- `POST /transferrecipient`: `data` holds `recipient_code`, `name`, `active`, `currency` and `details` (`account_number`, `account_name`, `bank_code`, `bank_name`).

## Dedicated accounts in test mode

Checked through the MCP on 2026-12-12. `GET /dedicated_account/available_providers` lists `wema-bank` and `titan-paystack`, but in test mode both are refused (`"titan-paystack is not available in test mode"`). Test mode takes `preferred_bank: "test-bank"`, which assigns a "Test Bank" account named `TEST-MANAGED-ACCOUNT`. These test account numbers are pooled and can be shared by several customers, so PaySplit ties a pay-in to a user by the Paystack customer, never by the account number.

## Webhooks

Paystack posts events to `POST /v1/webhooks/paystack`. The scheme and event names come from the snippet source the Paystack MCP points to: [verifying-signature](https://github.com/PaystackOSS/doc-code-snippets/tree/main/src/doc/payments/webhooks/verifying-signature) and the [event payloads](https://github.com/PaystackOSS/doc-code-snippets/tree/main/src/doc/payments/webhooks/events). Recorded 2026-12-12.

- Header `paystack-signature: t=<unix seconds>,v1=<key id>:<hex>`. There may be several `v1` entries (one per active secret).
- The signature is HMAC-SHA512, keyed with the endpoint's webhook secret (`whsec_...`, `PAYSTACK_WEBHOOK_SECRET`), over `t`, a `.`, and the raw body bytes. It is 128 hex characters and is compared in constant time.
- `t` must be within 300 seconds of now, so a captured request can't be replayed later.
- The body is `{"event": "<name>", "data": {...}}`. Answer 200 quickly; Paystack retries anything else.

Events PaySplit expects (handlers are registered by the modules that own them):

| Event | Meaning |
| --- | --- |
| `charge.success` | A payment arrived, including a transfer into a dedicated account |
| `dedicatedaccount.assign.success` | A dedicated account was assigned to a customer |
| `dedicatedaccount.assign.failed` | Assigning a dedicated account failed |
| `transfer.success` | A transfer reached the recipient |
| `transfer.failed` | A transfer failed |
| `transfer.reversed` | A transfer was reversed |

An event with no handler is stored and marked ignored.
