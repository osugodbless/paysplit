#!/usr/bin/env bash
# The main PaySplit flows with curl, one request at a time, against a
# running API. Every response is checked against the status it should have;
# the script stops at the first surprise.
#
#   scripts/curl-examples.sh health      health and readiness
#   scripts/curl-examples.sh customer    sign up, verify, set up and read a salary split
#   scripts/curl-examples.sh admin       admin views, a test pay-in and reconciliation
#   scripts/curl-examples.sh all         customer, then admin on that customer
#
# Needs curl and jq. Settings come from the environment; nothing is printed
# that you didn't pass in, and tokens are never shown.
#
#   BASE_URL           default http://localhost:8080
#   EMAIL, PASSWORD    the customer to sign up (EMAIL defaults to a fresh
#                      ada+<time>@example.com, PASSWORD to correct-horse-battery)
#   VERIFY_CODE        the 6-digit code from the verification email (with
#                      MAIL_DRIVER=resend); asked for when not set
#   LOCAL_DB_URL       local development only: with MAIL_DRIVER=log no email
#                      is sent and the code is stored hashed, so the script
#                      marks the address verified in this database with psql
#                      instead of calling verify-email
#   BVN                a BVN for identity verification (22222222222 in the
#                      Dojah sandbox); without it the flow stops before
#                      verification
#   BANK_CODE, ACCOUNT_NUMBER
#                      an account for a beneficiary; skipped when not set.
#                      In Paystack test mode 057 / 0000000000 resolves, but
#                      Paystack won't make it a transfer recipient, so saving
#                      the beneficiary answers 422 recipient_refused
#
# A test pay-in stays processing until Paystack's charge.success webhook
# reaches the API, which needs a public URL set on the Paystack dashboard.
#   ADMIN_EMAIL, ADMIN_PASSWORD
#                      an admin made with paysplit-admin create-admin
set -euo pipefail

BASE_URL="${BASE_URL:-http://localhost:8080}"
EMAIL="${EMAIL:-ada+$(date +%s)@example.com}"
PASSWORD="${PASSWORD:-correct-horse-battery}"

for tool in curl jq; do
	command -v "$tool" >/dev/null || { echo "needs $tool" >&2; exit 1; }
done

new_key() {
	if command -v uuidgen >/dev/null; then uuidgen; else cat /proc/sys/kernel/random/uuid; fi
}

# call EXPECT METHOD PATH [TOKEN] [BODY] [IDEMPOTENCY_KEY]
# Prints the request and the response's data or error; sets BODY_OUT to the
# whole response body. Exits when the status isn't EXPECT.
call() {
	local expect=$1 method=$2 path=$3 token=${4:-} body=${5:-} key=${6:-}
	local args=(-sS -X "$method" -o /tmp/paysplit-curl.$$ -w '%{http_code}' "$BASE_URL$path")
	[[ -n $token ]] && args+=(-H "Authorization: Bearer $token")
	[[ -n $key ]] && args+=(-H "Idempotency-Key: $key")
	[[ -n $body ]] && args+=(-H 'Content-Type: application/json' -d "$body")
	echo "==> $method $path"
	local status
	status=$(curl "${args[@]}")
	BODY_OUT=$(cat /tmp/paysplit-curl.$$)
	rm -f /tmp/paysplit-curl.$$
	if [[ $(head -c 1 <<<"$BODY_OUT") == "{" ]]; then
		jq -C 'if .data then .data else . end | del(.access_token?, .refresh_token?)' <<<"$BODY_OUT" | head -40
	else
		head -c 300 <<<"$BODY_OUT"; echo
	fi
	echo "<== $status"
	if [[ $status != "$expect" ]]; then
		echo "expected $expect" >&2
		exit 1
	fi
}

data() { jq -r ".data$1" <<<"$BODY_OUT"; }

health() {
	call 200 GET /v1/healthz
	call 200 GET /v1/readyz
}

customer() {
	# Sign up, verify the email, sign in.
	call 202 POST /v1/auth/signup "" "$(jq -nc --arg e "$EMAIL" --arg p "$PASSWORD" \
		'{first_name: "Ada", last_name: "Lovelace", email: $e, password: $p, confirm_password: $p}')"
	if [[ -n ${LOCAL_DB_URL:-} && -z ${VERIFY_CODE:-} ]]; then
		echo "==> marking $EMAIL verified in the local database (no email with MAIL_DRIVER=log)"
		psql "$LOCAL_DB_URL" -q -v ON_ERROR_STOP=1 -v email="$EMAIL" >/dev/null \
			<<<"UPDATE auth.users SET email_verified_at = now() WHERE email = :'email'"
	else
		local code=${VERIFY_CODE:-}
		if [[ -z $code ]]; then
			read -r -p "verification code sent to $EMAIL: " code
		fi
		call 200 POST /v1/auth/verify-email "" "$(jq -nc --arg e "$EMAIL" --arg c "$code" '{email: $e, code: $c}')"
	fi
	call 200 POST /v1/auth/login "" "$(jq -nc --arg e "$EMAIL" --arg p "$PASSWORD" '{email: $e, password: $p}')"
	TOKEN=$(data .access_token)
	CUSTOMER_ID=$(data .user.id)

	# Profile: a phone number and country are needed before verification.
	call 200 PATCH /v1/me "$TOKEN" '{"phone": "08031234567", "country": "NG", "salary_day": 25}'
	call 200 GET /v1/me "$TOKEN"

	# A wallet and a draft rule need no verification.
	call 201 POST /v1/wallets "$TOKEN" '{"name": "Rent", "category": "rent", "target_amount": 50000000}'
	local wallet
	wallet=$(data .id)
	call 201 POST /v1/rules "$TOKEN" "$(jq -nc --arg w "$wallet" \
		'{name: "Rent", destination_type: "wallet", destination_id: $w, method: "percentage", basis_points: 3000, priority: 1}')"
	local rule
	rule=$(data .id)
	call 200 POST /v1/rules/preview "$TOKEN" '{"amount": 50000000, "include_drafts": true}'
	call 200 GET /v1/dashboard "$TOKEN"

	if [[ -z ${BVN:-} ]]; then
		echo "BVN not set: stopping before identity verification"
		return
	fi
	# Identity, then the salary account and the rule can go live.
	call 200 POST /v1/kyc/identity "$TOKEN" "$(jq -nc --arg n "$BVN" '{method: "bvn", number: $n}')"
	call 200 GET /v1/kyc/status "$TOKEN"
	call 200 POST /v1/salary-account "$TOKEN"
	call 200 POST "/v1/rules/$rule/activate" "$TOKEN"

	if [[ -n ${BANK_CODE:-} && -n ${ACCOUNT_NUMBER:-} ]]; then
		local account
		account=$(jq -nc --arg b "$BANK_CODE" --arg a "$ACCOUNT_NUMBER" '{bank_code: $b, account_number: $a}')
		call 200 POST /v1/beneficiaries/resolve "$TOKEN" "$account"
		call 201 POST /v1/beneficiaries "$TOKEN" "$(jq -c '. + {name: "Mum", category: "family"}' <<<"$account")"
	fi

	# Read back what happened to salary that arrived.
	call 200 GET /v1/splits "$TOKEN"
	call 200 GET /v1/transactions "$TOKEN"
	call 200 GET "/v1/statements?format=csv" "$TOKEN"
}

admin() {
	: "${ADMIN_EMAIL:?set ADMIN_EMAIL and ADMIN_PASSWORD}" "${ADMIN_PASSWORD:?set ADMIN_PASSWORD}"
	call 200 POST /v1/admin/auth/login "" "$(jq -nc --arg e "$ADMIN_EMAIL" --arg p "$ADMIN_PASSWORD" '{email: $e, password: $p}')"
	local admin_token
	admin_token=$(data .access_token)
	call 200 GET /v1/admin/stats "$admin_token"
	call 200 GET "/v1/admin/users?limit=5" "$admin_token"
	call 200 GET /v1/admin/salary-transactions "$admin_token"
	call 201 POST /v1/admin/reconciliation/run "$admin_token"
	call 200 GET /v1/admin/reconciliation "$admin_token"

	if [[ -z ${CUSTOMER_ID:-} ]]; then
		return
	fi
	# A test salary pay-in for the customer, if they can take one.
	call 200 GET "/v1/admin/users/$CUSTOMER_ID/payin-eligibility" "$admin_token"
	if [[ $(data .eligible) != true ]]; then
		echo "customer can't take a test pay-in yet: $(data .block.message)"
		return
	fi
	call 201 POST /v1/admin/payins "$admin_token" \
		"$(jq -nc --arg u "$CUSTOMER_ID" '{user_id: $u, amount: 50000000}')" "$(new_key)"
	local payin
	payin=$(data .id)
	call 200 GET "/v1/admin/payins/$payin" "$admin_token"
	call 200 GET "/v1/admin/users/$CUSTOMER_ID/configuration" "$admin_token"
}

case "${1:-}" in
health) health ;;
customer) health; customer ;;
admin) health; admin ;;
all) health; customer; admin ;;
*) sed -n '2,8p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
esac
echo "done"
