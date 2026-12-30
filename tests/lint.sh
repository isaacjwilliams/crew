#!/usr/bin/env bash
# Static checks. Uses the REAL claude only for `plugin validate` (no model call).
. "$(dirname "$0")/lib.sh"
cd "$REPO_DIR" || exit 2
# Nothing this starts outlives it, or tests/run.sh, however either ends. The
# mark is exported after reap starts, so that it doesn't kill itself. When reap
# doesn't build, "go vet" below says why.
reap=$(new_sandbox reap)/reap
if go build -o "$reap" ./cmd/crew/testrun/reap 2>/dev/null; then
  setsid "$reap" $$ "$PPID" >/dev/null 2>&1 &
fi
export "CREW_TEST_RUN_$$=1"
launchers=(bin/crew bin/crew-guard bin/lead)
scripts=(tests/*.sh tests/stubs/* .github/*.sh)

for f in "${launchers[@]}"; do check "sh -n $f" "sh -n '$f'"; done
for f in "${scripts[@]}"; do check "bash -n $f" "bash -n '$f'"; done
if command -v shellcheck >/dev/null; then
  check "shellcheck" 'shellcheck -S warning -x "${launchers[@]}" "${scripts[@]}"'
else echo "  (skipped shellcheck: not installed)"; fi
unformatted=$(gofmt -l cmd)
check "gofmt (unformatted: ${unformatted//$'\n'/ })" '[[ -z $unformatted ]]'
check "go vet" 'go vet ./...'
check "go vet for macOS" 'GOOS=darwin go vet ./...'
check "go test" 'go test -exec "$TESTS_DIR/side-by-side.sh" ./...'
if command -v fish >/dev/null; then
  check "fish syntax of every file under fish/" "find fish -name '*.fish' -print0 | xargs -0 -n1 fish --no-execute"
else echo "  (skipped fish syntax: fish not installed)"; fi
for f in config/*.json lead/.claude/settings.json; do check "valid JSON $f" "jq -e . '$f' >/dev/null"; done
if command -v claude >/dev/null; then
  check "claude plugin validate agents" 'claude plugin validate agents >/dev/null 2>&1'
else echo "  (skipped agent validation: claude not installed)"; fi
check "executables are executable" '[[ -x bin/crew && -x bin/crew-guard && -x bin/lead ]]'

summary lint
