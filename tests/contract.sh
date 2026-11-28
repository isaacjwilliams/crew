#!/usr/bin/env bash
# The repo keeps its Contract: crew contract, built from this checkout, run on it.
. "$(dirname "$0")/lib.sh"   # builds this checkout's crew into $RELEASES
cd "$REPO_DIR" || exit 2

out=$("$RELEASES/v$(cat VERSION)/$ASSET" contract 2>&1); rc=$?
check "crew contract passes (exit $rc):"$'\n'"$out" '[[ $rc == 0 ]]'

summary contract
