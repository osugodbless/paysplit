# Migrations

SQL migrations, applied in order by [golang-migrate](https://github.com/golang-migrate/migrate) when the API starts, under a PostgreSQL advisory lock.

## Rules

- **Read `PRODUCT.md` first.** Tables, columns, constraints and limits come from the product rules. Cite the sections a migration implements in its pull request.
- **Name files `NNNNNN_name.up.sql` and `NNNNNN_name.down.sql`**: six digits, lowercase snake_case name. Every up file has a down file, and versions run 000001, 000002, ... with no gaps.
- **One migration per module, in foreign-key order.** A module's tables live in its own migration.
- **IDs are generated in Go** (`github.com/google/uuid`). ID columns are `uuid PRIMARY KEY` with no default. Never use `gen_random_uuid()` or `uuid_generate_*`.
- **Money is `bigint` kobo.** Never `numeric`, `float` or `money`.
- **Never edit a migration merged to `main`.** Add a new one.
- **Each file runs as one transaction**, so `CREATE INDEX CONCURRENTLY` cannot be used.

`migrations_test.go` enforces the naming, pairing, ordering and ID rules.
