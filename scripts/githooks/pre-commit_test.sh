#!/usr/bin/env bash
# Tests for scripts/githooks/pre-commit. Each case builds a throwaway git
# repo with a tiny Go module, stages something and runs the hook against it.
# Run with `make test-hooks`.
set -euo pipefail

hook="$(cd "$(dirname "$0")" && pwd)/pre-commit"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

passed=0
failed=0

new_repo() {
	local dir="$tmp/$1"
	mkdir -p "$dir"
	cd "$dir"
	git init -q
	git config user.email hook@test.invalid
	git config user.name hook-test
	printf 'module example.com/hooktest\n\ngo 1.22\n' >go.mod
	mkdir -p good other
	printf 'package good\n\nfunc Add(a, b int) int { return a + b }\n' >good/good.go
	printf 'package good\n\nimport "testing"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal("bad")\n\t}\n}\n' >good/good_test.go
	# A package with a failing test that is committed but never staged again.
	printf 'package other\n' >other/other.go
	printf 'package other\n\nimport "testing"\n\nfunc TestBroken(t *testing.T) { t.Fatal("broken") }\n' >other/other_test.go
	git add -A
	git -c core.hooksPath=/dev/null commit -q -m init
}

# expect <name> <pass|fail> [pattern the hook output must contain]
expect() {
	local name=$1 want=$2 pattern=${3:-}
	local out code=0
	out=$("$hook" 2>&1) || code=$?
	local got=pass
	[ "$code" -ne 0 ] && got=fail
	if [ "$got" != "$want" ]; then
		echo "FAIL $name: hook ${got}ed, want $want"
		echo "$out" | sed 's/^/    /'
		failed=$((failed + 1))
		return
	fi
	if [ -n "$pattern" ] && ! grep -q -- "$pattern" <<<"$out"; then
		echo "FAIL $name: output lacks '$pattern'"
		echo "$out" | sed 's/^/    /'
		failed=$((failed + 1))
		return
	fi
	echo "ok   $name"
	passed=$((passed + 1))
}

new_repo no-go
echo notes >README.md
git add README.md
expect "no Go files staged passes" pass

new_repo good
printf 'package good\n\nfunc Sub(a, b int) int { return a - b }\n' >good/sub.go
git add good/sub.go
start=$(date +%s%N)
expect "formatted change with passing tests passes" pass
elapsed_ms=$((($(date +%s%N) - start) / 1000000))
echo "     (took ${elapsed_ms}ms)"

new_repo badfmt
printf 'package good\nfunc Sub(a,b int) int {return a-b}\n' >good/sub.go
git add good/sub.go
expect "badly formatted file is blocked" fail "good/sub.go"

new_repo staged-not-tree
printf 'package good\nfunc Sub(a,b int) int {return a-b}\n' >good/sub.go
git add good/sub.go
gofmt -w good/sub.go # fixed in the working tree only
expect "unformatted staged content is blocked even if the tree is fixed" fail "good/sub.go"

new_repo syntax
printf 'package good\n\nfunc Sub(a, b int) int { return a - \n' >good/sub.go
git add good/sub.go
expect "file that does not parse is blocked" fail "good/sub.go"

new_repo vet
printf 'package good\n\nimport "fmt"\n\nfunc Say() string { return fmt.Sprintf("%%d", "x") }\n' >good/say.go
git add good/say.go
expect "go vet failure is blocked" fail "go vet failed"

new_repo test
printf 'package good\n\nimport "testing"\n\nfunc TestNope(t *testing.T) { t.Fatal("nope") }\n' >good/nope_test.go
git add good/nope_test.go
expect "failing test in a touched package is blocked" fail "tests failed"

new_repo untouched
printf 'package good\n\nfunc Mul(a, b int) int { return a * b }\n' >good/mul.go
git add good/mul.go
expect "failing test in an untouched package is not run" pass

new_repo delete
git rm -q good/good_test.go
expect "deleting a file passes" pass

new_repo delete-pkg
git rm -q -r good
expect "deleting a whole package passes" pass

echo
echo "$passed passed, $failed failed"
[ "$failed" -eq 0 ]
