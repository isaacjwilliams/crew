#!/usr/bin/env bash
# Did crew's suites pass in a workflow run, well enough to release?
# Usage: .github/suites-passed.sh <run id> [<job name prefix>]
#
# They did when every job of test.yml succeeded. One exception: a macOS job that
# never got a runner doesn't count against them. It ran no tests, and GitHub
# often has no Mac free. A rerun that gets no Mac doesn't undo what an earlier
# attempt's Mac found, so each macOS job is judged by the last attempt in which it
# got a runner. It exits 0 when the suites passed, warning if it made the exception,
# and 1 when they didn't.
#
# The prefix picks out test.yml's jobs in a run that has others. A workflow that
# calls test.yml names them "<calling job> / <job>".
set -euo pipefail
run=$1 prefix=${2:-}
api=repos/$GITHUB_REPOSITORY/actions/runs/$run

# The jobs of every attempt, oldest first. They're asked for one attempt at a
# time: asking for all of them at once (filter=all) gets a server error from
# GitHub for some runs.
attempts=$(gh api "$api" --jq .run_attempt)
jobs=$(for ((attempt = 1; attempt <= attempts; attempt++)); do
  gh api "$api/attempts/$attempt/jobs" --jq '.jobs[]' || exit
done)

# GitHub gives a job that never got a runner the runner ID 0.
verdict=$(jq -rs --arg prefix "$prefix" '
  def on_mac: .name | startswith($prefix + "macos");
  # One result for each job: its latest. For a Mac job, attempts that got no runner
  # are passed over, unless none got one.
  [map(select(.name | startswith($prefix))) | group_by(.name)[]
     | map(select(.runner_id != 0)) as $on_runner
     | if (.[0] | on_mac) and $on_runner != [] then $on_runner else . end
     | last] as $jobs
  | ($jobs | map(select(.conclusion != "success"))) as $unsuccessful
  # A run in which nothing succeeded, one with no jobs included, passed nothing.
  | if ($jobs | any(.conclusion == "success") | not) then "failed"
    elif $unsuccessful == [] then "passed"
    elif $unsuccessful | all(on_mac and .runner_id == 0) then "passed-without-macos"
    else "failed" end' <<<"$jobs")

case $verdict in
  passed) ;;
  passed-without-macos) echo "::warning::A macOS job never got a runner, so some or all of the Go tests didn't run on a Mac. Everything that ran passed." ;;
  *) exit 1 ;;
esac
