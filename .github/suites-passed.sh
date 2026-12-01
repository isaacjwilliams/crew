#!/usr/bin/env bash
# Did crew's suites pass in a workflow run, well enough to release?
# Usage: .github/suites-passed.sh <run id> [<job name prefix>]
#
# They did when every job of test.yml succeeded. One exception: a macOS job that
# never got a runner doesn't count against them. It ran no tests, and GitHub
# often has no Mac free. It exits 0 when they did, warning if it made that
# exception, and 1 when they didn't.
#
# The prefix picks out test.yml's jobs in a run that has others. A workflow that
# calls test.yml names them "<calling job> / <job>".
set -euo pipefail
run=$1 prefix=${2:-}

# GitHub gives a job that never got a runner the runner ID 0. This lists the
# jobs of the run's latest attempt, those carried over from earlier ones too.
verdict=$(PREFIX=$prefix gh api "repos/$GITHUB_REPOSITORY/actions/runs/$run/jobs" --jq '
  [.jobs[] | select(.name | startswith(env.PREFIX))] as $jobs
  | ($jobs | map(select(.conclusion != "success"))) as $unsuccessful
  # A run in which nothing succeeded, one with no jobs included, passed nothing.
  | if ($jobs | any(.conclusion == "success") | not) then "failed"
    elif $unsuccessful == [] then "passed"
    elif $unsuccessful | all(.name == env.PREFIX + "macos" and .runner_id == 0) then "passed-without-macos"
    else "failed" end')

case $verdict in
  passed) ;;
  passed-without-macos) echo "::warning::The macOS job never got a runner, so the Go tests didn't run on a Mac. Every other suite passed." ;;
  *) exit 1 ;;
esac
