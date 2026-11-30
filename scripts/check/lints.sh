#!/usr/bin/env bash
# The check's lints step, at the repository root: shellcheck over every tracked shell script and
# file task, a parse of every tracked Python script, lint-context, lint-references, and
# scripts/lint-secrets.sh, which needs no key. Every lint runs even when one fails, and the step
# fails if any does; a lint missing from PATH fails it too.
# See architecture/standards/go-elemental/principles/release-and-ci.md
set -u
cd "$(dirname "$0")/../.." || exit
fail=0
run_lint() {
  if ! command -v "$1" >/dev/null; then
    echo "FAIL: $1 is not on PATH; run mise install" >&2
    fail=1
  elif ! "$@"; then
    fail=1
  fi
}
echo "check: shellcheck"
mapfile -t scripts < <(git ls-files '*.sh' mise-tasks .agent/mise-tasks)
run_lint shellcheck "${scripts[@]}"
echo "check: python"
mapfile -t pythons < <(git ls-files '*.py')
run_lint python3 -I -c 'import ast, sys
for path in sys.argv[1:]:
    with open(path, encoding="utf-8") as f:
        ast.parse(f.read(), path)' "${pythons[@]}"
echo "check: lint-context"
run_lint lint-context
echo "check: lint-references"
run_lint lint-references
echo "check: lint-secrets"
scripts/lint-secrets.sh || fail=1
exit "$fail"
