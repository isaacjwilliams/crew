#!/usr/bin/env bash
# Runs a package's Go tests in several processes at once, two for each core. It's
# for go test's -exec, which runs it in place of the package's test binary:
#
#   go test -exec "$PWD/tests/side-by-side.sh" ./...
#
# In one process, cmd/crew's tests run one at a time: they set environment
# variables, which Go doesn't allow in parallel tests.
#
# Every process gets the flags go test gives the binary, -timeout's limit among
# them. With -run or -coverprofile there's one process, as without this script.
#
# CI's Mac runs this too, with bash 3.2 and macOS's own awk and xargs.
set -euo pipefail
binary=$1
shift
case " $* " in
  *" -test.run="* | *" -test.coverprofile="*) exec "$binary" "$@" ;;
esac

out=$(mktemp -d)
export out
trap 'rm -rf "$out"' EXIT
# Two for each core, since some of the processes end long before others.
processes=$(($(getconf _NPROCESSORS_ONLN) * 2))

"$binary" -test.list '^(Test|Fuzz|Example)' >"$out/tests"

# One line for each process: a -run pattern that names its tests. They're dealt
# out in turn, since the slow ones sit together.
awk -v n="$processes" '
  { names[NR % n] = names[NR % n] "|" $0 }
  END { for (i in names) print "^(" substr(names[i], 2) ")$" }' "$out/tests" >"$out/patterns"

# xargs rather than bash's &, whose processes ignore the interrupt that some
# tests send. Each writes to a file of its own, so their output doesn't mix.
status=0
# shellcheck disable=SC2016  # the inner bash expands these
xargs -n 1 -P "$processes" bash -c '"$@" >"$(mktemp "$out/output.XXXXXX")" 2>&1' run \
  "$binary" "$@" -test.run <"$out/patterns" || status=1
cat "$out"/output.*
exit "$status"
