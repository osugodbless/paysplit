# Paystack endpoints

PaySplit calls only the Paystack endpoints listed here, in test mode only. The client in `internal/providers/paystack` keeps the same list as an allowlist and refuses anything else, and `TestAllowlistMatchesDocs` fails when the two drift apart.

Each endpoint's method, path and parameters come from the Paystack MCP (`get_paystack_operation`). Response shapes come from the response examples in [PaystackOSS/doc-code-snippets](https://github.com/PaystackOSS/doc-code-snippets/tree/main/src/api), the snippet source the Paystack MCP points to, and from test-mode calls made through the MCP.

| Method | Path | MCP operation | Why PaySplit needs it | Side effects in test mode | Called from | Approved |
| --- | --- | --- | --- | --- | --- | --- |
| GET | /bank | `bank_list` | List Nigerian banks that accept transfers, so a user can pick a beneficiary's bank | None (read only) | `paystack.Client.ListBanks` | 2026-12-12 |
| GET | /bank/resolve | `bank_resolveAccountNumber` | Confirm the account name behind an account number before a beneficiary is saved | None (read only) | `paystack.Client.ResolveAccount` | 2026-12-12 |
| POST | /transferrecipient | `transferrecipient_create` | Register a beneficiary's account as a transfer recipient so transfers can be sent to it | Creates a transfer recipient on the test integration; a duplicate account number returns the existing recipient | `paystack.Client.CreateRecipient` | 2026-12-12 |

## Response shapes

Every response is `{"status": bool, "message": string, "data": ...}`. On failure `status` is `false` and the body also carries `type` and `code`, for example `{"status": false, "message": "Could not resolve account name. Check parameters or try again.", "type": "validation_error", "code": "invalid_bank_code"}` (seen from `GET /bank/resolve` in test mode).

- `GET /bank`: `data` is a list of banks (`name`, `code`, `type`, `active`, `is_deleted`, `supports_transfer`, `currency`, ...). With `use_cursor=true`, `meta.next` is the cursor for the next page and is `null` on the last.
- `GET /bank/resolve`: `data` is `{"account_number", "account_name"}`.
- `POST /transferrecipient`: `data` holds `recipient_code`, `name`, `active`, `currency` and `details` (`account_number`, `account_name`, `bank_code`, `bank_name`).
