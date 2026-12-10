#!/usr/bin/env bash
# The repo keeps its Contract: crew contract, built from this checkout, run on it.
# Its list of each obligation and the tests tagged for it goes to the log, pass or
# fail, so a CI run shows what the Contract covers.
. "$(dirname "$0")/lib.sh"   # builds this checkout's crew into $RELEASES
cd "$REPO_DIR" || exit 2

out=$("$RELEASES/v$(cat VERSION)/$ASSET" contract 2>&1); rc=$?
printf '%s\n' "$out"
check "crew contract passes (exit $rc)" '[[ $rc == 0 ]]'

summary contract
