# Paystack endpoints

PaySplit calls only the Paystack endpoints listed here, in test mode only. The client in `internal/providers/paystack` keeps the same list as an allowlist and refuses anything else, and `TestAllowlistMatchesDocs` fails when the two drift apart.

| Method | Path | MCP operation | Why PaySplit needs it | Side effects in test mode | Called from | Approved |
| --- | --- | --- | --- | --- | --- | --- |
| GET | /bank | `bank_list` | List Nigerian banks that accept transfers, so a user can pick a beneficiary's bank | None (read only) | `paystack.Client.ListBanks` | 2026-12-12 |
| GET | /bank/resolve | `bank_resolveAccountNumber` | Confirm the account name behind an account number before a beneficiary is saved | None (read only) | `paystack.Client.ResolveAccount` | 2026-12-12 |
| POST | /charge | `charge_create` | Start an admin test pay-in: a test-mode bank charge for the user's Paystack customer, so the real `charge.success` event, verify and income flow runs | Starts a test bank charge for the customer with that email (Paystack answers `send_otp`); no money moves | `paystack.Client.ChargeTestPayin` | 2026-12-12 |
| POST | /charge/submit_otp | `charge_submitOtp` | Finish the admin test pay-in charge with Paystack's test OTP | Completes the test charge, which then succeeds and sends `charge.success`; no money moves | `paystack.Client.ChargeTestPayin` | 2026-12-12 |
| POST | /customer | `customer_create` | Register the user as a Paystack customer, the owner of their salary account | Creates a customer on the test integration; the same email returns the existing customer | `paystack.Client.OpenDedicatedAccount` | 2026-12-12 |
| POST | /dedicated_account | `dedicatedAccount_create` | Open the user's dedicated virtual account, where their salary is paid | Assigns a test-bank account number to the customer; asking again for the same customer returns the same account. No money moves | `paystack.Client.OpenDedicatedAccount` | 2026-12-12 |
| DELETE | /dedicated_account/{id} | `dedicatedAccount_deactivate` | Deactivate a closed account's salary account, so no more salary can be paid into it | Unassigns the test dedicated account from the customer; no money moves | `paystack.Client.DeactivateDedicatedAccount` | 2026-12-14 |
| GET | /transaction/verify/{reference} | `transaction_verify` | Confirm a payment from a `charge.success` event before its income is recorded: status, amount, currency and customer come from this call, never from the event body | None (read only) | `paystack.Client.VerifyTransaction` | 2026-12-12 |
| POST | /transfer | `transfer_initiate` | Send a beneficiary's share of a salary split from the integration balance to the beneficiary's transfer recipient | Creates a test transfer from the test balance; no real money moves. Paystack then sends `transfer.success`, `transfer.failed` or `transfer.reversed` | `paystack.Client.InitiateTransfer` | 2026-12-13 |
| GET | /transfer/verify/{reference} | `transfer_verify` | Confirm a transfer's outcome before its money is settled: a `transfer.success`, `transfer.failed` or `transfer.reversed` event only says to look, and the status, amount and transfer code come from this call | None (read only) | `paystack.Client.VerifyTransfer` | 2026-12-13 |
| POST | /transferrecipient | `transferrecipient_create` | Register a beneficiary's account as a transfer recipient so transfers can be sent to it | Creates a transfer recipient on the test integration; a duplicate account number returns the existing recipient | `paystack.Client.CreateRecipient` | 2026-12-12 |

Also approved on 2026-12-12 but not called, because the two calls above already return the existing customer and account on a retry: `GET /dedicated_account` (`dedicatedAccount_list`, filtered by customer) and `GET /dedicated_account/available_providers` (`dedicatedAccount_availableProviders`). Add them to the table and the allowlist before calling them.

## Response shapes

Every response is `{"status": bool, "message": string, "data": ...}`. On failure `status` is `false` and the body also carries `type` and `code`, for example `{"status": false, "message": "Could not resolve account name. Check parameters or try again.", "type": "validation_error", "code": "invalid_bank_code"}` (seen from `GET /bank/resolve` in test mode).

- `GET /bank`: `data` is a list of banks (`name`, `code`, `type`, `active`, `is_deleted`, `supports_transfer`, `currency`, ...). With `use_cursor=true`, `meta.next` is the cursor for the next page and is `null` on the last.
- `GET /bank/resolve`: `data` is `{"account_number", "account_name"}`.
- `POST /charge` and `POST /charge/submit_otp`: `data` holds `reference`, `status` and, while more input is needed, `display_text`. Checked in test mode on 2026-12-12 with bank code `057`, account `0000000000` and birthday `1995-12-23`: the charge answered `send_otp`, the first `submit_otp` with `123456` answered `send_otp` again ("enter the token ... to conclude payment"), and the second answered `success` with the full transaction (`channel` `bank`, `paid_at` set). The transaction's customer was the existing customer with that email, the same `customer_code` the dedicated account belongs to.
- `POST /customer`: `data` holds `id` (integer), `customer_code` (`CUS_...`), `email`, `first_name`, `last_name` and `phone`.
- `POST /dedicated_account`: `data` holds `id` (integer), `account_number`, `account_name`, `active`, `assigned`, `currency`, `bank` (`name`, `id`, `slug`) and `customer` (`id`, `customer_code`, ...).
- `DELETE /dedicated_account/{id}`: `id` is the integer `id` from `POST /dedicated_account`. `data` is the dedicated account with `assigned: false` (`active` stays `true`), and `message` is `Managed Account Successfully Unassigned`.
- `GET /transaction/verify/{reference}`: `data` is the transaction, the same object a `charge.success` event carries: `id` (integer), `status` (`success` once paid), `reference`, `amount` (kobo), `currency`, `channel`, `paid_at`, and `customer` with `customer_code`. An unknown reference is `{"status": false, "message": "Transaction reference not found.", "type": "validation_error", "code": "transaction_not_found"}` (seen in test mode). Checked in test mode on 2026-12-12 against an unpaid USSD charge: `status` was `abandoned`, `paid_at` `null`, `channel` `ussd`, and `customer.customer_code` was set, so every field PaySplit reads is where the `charge.success` sample puts it.
- `POST /transfer`: the body is `source` (`balance`), `amount` (kobo), `recipient` (`RCP_...`), `reference` (unique per attempt), `reason` and `currency` (`NGN`). The MCP lists `source` and `currency`; the other fields come from the snippet it points to ([transfers/initiate](https://github.com/PaystackOSS/doc-code-snippets/tree/main/src/api/transfers/initiate)). A queued transfer answers `"Transfer has been queued"` with `data` holding `reference`, `transfer_code` (`TRF_...`), `status`, `amount` and `currency`. A refused request is a 4xx with `status` false, for example `{"status": false, "message": "Recipient specified is invalid", "type": "validation_error", "code": "invalid_transfer_recipient"}`.
- `GET /transfer/verify/{reference}`: `data` is the transfer: `reference`, `transfer_code`, `status`, `amount` (kobo), `currency`, `reason` and `recipient` (an object with `recipient_code` and `details`), as in the [transfers/verify sample](https://github.com/PaystackOSS/doc-code-snippets/tree/main/src/api/transfers/verify). An unknown reference is a 404 `{"status": false, "message": "Transfer not found"}`.
- `POST /transferrecipient`: `data` holds `recipient_code`, `name`, `active`, `currency` and `details` (`account_number`, `account_name`, `bank_code`, `bank_name`).

## Dedicated accounts in test mode

Checked through the MCP on 2026-12-12. `GET /dedicated_account/available_providers` lists `wema-bank` and `titan-paystack`, but in test mode both are refused (`"titan-paystack is not available in test mode"`). Test mode takes `preferred_bank: "test-bank"`, which assigns a "Test Bank" account named `TEST-MANAGED-ACCOUNT`. These test account numbers are pooled and can be shared by several customers, so PaySplit ties a pay-in to a user by the Paystack customer, never by the account number.

Checked through the MCP on 2026-12-14: after `DELETE /dedicated_account/{id}`, a new `POST /dedicated_account` for the same customer assigns a new account, with a new `id` and account number. The old one stays unassigned. So an account that is reopened gets a new salary account number.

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

### Salary pay-ins

The salary module handles `charge.success`. It reads only `data.reference` from the event, then calls `GET /transaction/verify/{reference}` and records an income only when Paystack reports `status` `success` in `NGN` for a customer code that belongs to an active salary account. PaySplit creates Paystack customers only for salary accounts, so every confirmed payment to one of them counts as salary. The reference is unique per income, so a repeated event, or the same payment under another event id, never records a second income.

### Beneficiary transfers

The transfers module handles `transfer.success`, `transfer.failed` and `transfer.reversed`. The event bodies carry `data.reference` (PaySplit's reference for the attempt), `data.transfer_code`, `data.status` and `data.amount`, per the event samples above. PaySplit reads only `data.reference` from the event, then calls `GET /transfer/verify/{reference}` and settles the transfer by the status Paystack reports now, so a late or repeated event never undoes a newer outcome. A reference PaySplit didn't send is ignored.
