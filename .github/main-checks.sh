#!/usr/bin/env bash
# The release's first job: did crew's suites pass on the tagged commit when it
# was pushed to main? Usage: .github/main-checks.sh <commit>
#
# It finds the test run (test.yml) that the push to main started on the commit
# and waits for it to finish. Then it writes one line to $GITHUB_OUTPUT:
#   passed=true   the run passed, so the release needn't run the suites again;
#   passed=false  there's no run to reuse (none, or only cancelled ones), so
#                 the release runs the suites itself.
# When the run failed, it fails too, naming the run, and nothing is published.
set -euo pipefail
commit=$1
poll_seconds=${POLL_SECONDS:-30}

# Prints "<status> <conclusion> <url>" for main's newest test run on the commit
# that wasn't cancelled, or nothing. The release's own run is on the same
# commit and was started by a push too, so the path and the branch are what
# tell main's run apart. A run's status and conclusion are its latest attempt's.
main_run() {
  gh api "repos/$GITHUB_REPOSITORY/actions/runs?head_sha=$commit&per_page=100" --jq '
    [.workflow_runs[]
     | select(.path == ".github/workflows/test.yml" and .event == "push"
              and .head_branch == "main" and .conclusion != "cancelled")]
    | max_by(.id) // empty
    | "\(.status) \(.conclusion) \(.html_url)"'
}

while :; do
  run=$(main_run)
  if [[ -z $run ]]; then
    echo "No test run from a push to main on $commit to reuse: the release runs crew's suites itself."
    echo passed=false >>"$GITHUB_OUTPUT"
    exit 0
  fi
  read -r status conclusion url <<<"$run"
  [[ $status == completed ]] && break
  echo "Waiting for $url to finish (it's $status)."
  sleep "$poll_seconds"
done

if [[ $conclusion != success ]]; then
  echo "::error::main's test run on $commit ended in $conclusion: $url. Rerun its failed jobs, then, once it passes, rerun this release's."
  exit 1
fi
echo "Reusing $url, which passed."
echo passed=true >>"$GITHUB_OUTPUT"
