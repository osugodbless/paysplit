# Dojah endpoints

PaySplit calls only the Dojah endpoints listed here, against the Dojah sandbox. The client in `internal/providers/dojah` keeps the same list as an allowlist and refuses anything else, and `TestAllowlistMatchesDocs` fails when the two drift apart.

Each endpoint's method and path come from the `dojah` skill. Parameters and response shapes come from Dojah's API reference, checked against the sandbox, where the skill is out of date. Headers come from Dojah's [authentication page](https://docs.dojah.io/api-reference/get-started/authentication.md), which corrects the skill: every call sends `Authorization: <secret key>` raw, with no `Bearer` prefix (which Dojah refuses with 401), and `AppId: <app id>`. The sandbox is `https://sandbox.dojah.io`; production is `https://api.dojah.io`.

| Method | Path | Why PaySplit needs it | Side effects in the sandbox | Called from | Approved |
| --- | --- | --- | --- | --- | --- |
| GET | /api/v1/kyc/bvn | BVN Validate: check that the user's names match the record for a BVN, to verify a Nigerian user's identity | None (read only) | `dojah.Client.VerifyIdentity` | 2026-12-12 |
| GET | /api/v1/kyc/nin | Look up the names registered to a NIN, to compare them with the user's, to verify a Nigerian user's identity | None (read only) | `dojah.Client.VerifyIdentity` | 2026-12-12 |

`POST /api/v1/kyc/liveness` is not approved yet; liveness is off until it is.

## Requests and response shapes

- `GET /api/v1/kyc/bvn?bvn=<11 digits>&first_name=<name>&last_name=<name>` ([Validate BVN](https://docs.dojah.io/api-reference/individual-verification/nigeria/validate-bvn.md)): Dojah no longer sells the basic BVN lookup, and this path now validates instead. The response holds no names, only whether each one matched: `{"entity": {"bvn": {"value": "2*****89012", "status": true}, "first_name": {"confidence_value": 100, "status": true}, "last_name": {"confidence_value": 100, "status": true}}}`. PaySplit uses `status`. An unknown BVN is 400 `{"error": "BVN not found"}`. Sandbox test BVN: `22222222222`.
- `GET /api/v1/kyc/nin?nin=<11 digits>` ([Lookup NIN](https://docs.dojah.io/api-reference/individual-verification/nigeria/lookup-nin.md)): `{"entity": {"first_name", "middle_name", "last_name", ...}}`. PaySplit compares the names with the user's, ignoring case and spacing and allowing first and last to be swapped or the first name to match the middle name, then discards the whole record. Sandbox test NIN: `70123456789`.
- Errors: 400 a refused or unknown number, 401 bad credentials or a `Bearer` prefix, 402 an empty Dojah wallet, 404 no record, 424 upstream unavailable, 429 rate limited, 5xx a server error. 400 and 404 mean no record; the rest may pass on retry.

PaySplit keeps no field from either response: only whether the names matched.
