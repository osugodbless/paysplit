# Dojah endpoints

PaySplit calls only the Dojah endpoints listed here, against the Dojah sandbox. The client in `internal/providers/dojah` keeps the same list as an allowlist and refuses anything else, and `TestAllowlistMatchesDocs` fails when the two drift apart.

Each endpoint's method, path, parameters, headers and response shape come from the `dojah` skill. Every call sends `Authorization: Bearer <secret key>` and `AppId: <app id>`.

| Method | Path | Why PaySplit needs it | Side effects in the sandbox | Called from | Approved |
| --- | --- | --- | --- | --- | --- |
| GET | /api/v1/kyc/bvn | Look up the name registered to a BVN, to verify a Nigerian user's identity | None (read only) | `dojah.Client.LookupIdentity` | 2026-12-12 |
| GET | /api/v1/kyc/nin | Look up the name registered to a NIN, to verify a Nigerian user's identity | None (read only) | `dojah.Client.LookupIdentity` | 2026-12-12 |

`POST /api/v1/kyc/liveness` is not approved yet; liveness is off until it is.

## Response shapes

- `GET /api/v1/kyc/bvn?bvn=<11 digits>`: `{"entity": {"bvn", "first_name", "last_name", "middle_name", ...}}`. The sandbox test BVN is `22222222222`.
- `GET /api/v1/kyc/nin?nin=<11 digits>`: `{"entity": {"nin", "first_name", "last_name", "middle_name", ...}}`.
- Errors: `{"status": "error", "message": "...", "code": "..."}`. 400 is a validation error, 401 bad credentials, 404 no record for the number, 429 rate limited, 5xx a server error worth retrying.

PaySplit keeps only the names from a lookup; it discards every other field (phone, date of birth, address) without storing or logging it.
