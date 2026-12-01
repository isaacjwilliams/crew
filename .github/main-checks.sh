#!/usr/bin/env bash
# The release's first job: did crew's suites pass on the tagged commit when it
# was pushed to main? Usage: .github/main-checks.sh <commit>
#
# It finds the test run (test.yml) that the push to main started on the commit
# and waits for it to finish. Then it writes one line to $GITHUB_OUTPUT:
#   passed=true   the run succeeded, or all it lacked was a Mac (suites-passed.sh),
#                 so the release needn't run the suites again;
#   passed=false  there's no run to reuse (none, or only cancelled ones), so
#                 the release runs the suites itself.
# When the run didn't pass, it fails, naming the run, and nothing is published.
set -euo pipefail
commit=$1
poll_seconds=${POLL_SECONDS:-30}

# Prints "<status> <id> <url> <conclusion>" for the newest test run on the commit
# that a push to main started and that wasn't cancelled, or nothing. GitHub
# filters the runs, and gives each one's latest attempt. There's usually one
# run; pushing the same commit to main again would start another. The
# conclusion goes last because it's empty until the run finishes.
main_run() {
  gh run list --repo "$GITHUB_REPOSITORY" --workflow test.yml --branch main --event push --commit "$commit" \
    --json databaseId,status,conclusion,url --jq '
    [.[] | select(.conclusion != "cancelled")] | max_by(.databaseId) // empty
    | "\(.status) \(.databaseId) \(.url) \(.conclusion)"'
}

while :; do
  run=$(main_run)
  # Main never ran the suites on a commit that changes only projects/ or
  # reports/, or one that isn't on main. Running them here costs only time.
  if [[ -z $run ]]; then
    echo "No test run from a push to main on $commit to reuse: the release runs crew's suites itself."
    echo passed=false >>"$GITHUB_OUTPUT"
    exit 0
  fi
  read -r status id url conclusion <<<"$run"
  [[ $status == completed ]] && break
  echo "Waiting for $url to finish (it's $status)."
  sleep "$poll_seconds"
done

# A run that didn't succeed may still have passed, if all it lacked was a Mac.
if [[ $conclusion != success ]] && ! "$(dirname "$0")/suites-passed.sh" "$id"; then
  echo "::error::main's test run on $commit ended in $conclusion: $url. Rerun its failed jobs, then, once it passes, rerun this release's."
  exit 1
fi
echo "Reusing $url, which passed."
echo passed=true >>"$GITHUB_OUTPUT"
