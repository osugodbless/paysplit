// Package e2e holds end-to-end scenarios: the whole API, wired as in
// production, against a throwaway test database and the fake payment
// provider. Webhooks are signed and checked exactly as Paystack's are.
// Every scenario ends by checking the money invariants and running a
// reconciliation, which must come back clean.
//
// Run with the test database up:
//
//	make test-db-up
//	TEST_DATABASE_URL='postgres://paysplit_test@localhost:5433/postgres?sslmode=disable' go test ./test/e2e
package e2e
