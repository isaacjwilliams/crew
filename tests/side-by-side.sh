#!/usr/bin/env bash
# Runs a package's Go tests in several processes at once, two for each core. It's
# for go test's -exec, which runs it in place of the package's test binary:
#
#   go test -exec "$PWD/tests/side-by-side.sh" ./...
#
# In one process, the tests that take a little less than half of cmd/crew's time
# still run one at a time. Most of it goes to tests that set something the whole
# process shares, such as an environment variable. The others are too quick to be
# worth marking parallel.
#
# Every process gets the flags go test gives the binary. -timeout's limit is for
# all of them together: a process that starts late gets what's left of it, so a
# test that hangs is named before go test gives up on the package. It has to be in
# whole seconds, as bash counts.
#
# PART=1/2 runs only half of the package's tests, every second one, and PART=2/2
# the others. CI's two Macs each run one half.
#
# With -run or -coverprofile there's one process, as without this script: each
# process here needs a -run of its own, and they'd all write one profile. PART
# changes nothing then.
#
# The output comes once every process has ended. And go test caches no result
# with -exec, so every test runs each time.
#
# CI's Mac runs this too, with bash 3.2 and macOS's own awk and xargs.
set -euo pipefail
binary=$1
shift
part=${PART:-1/1}
unset PART # this script's own tests run it again, on tests of their own
case " $* " in
  *" -test.run="* | *" -test.coverprofile="*) exec "$binary" "$@" ;;
esac

out=$(mktemp -d)
export out
trap 'rm -rf "$out"' EXIT
processes=$(($(getconf _NPROCESSORS_ONLN) * 2))

# When the limit runs out, in seconds since 1970. go test writes 1h2m3s, which
# becomes the sum 1*3600+2*60+3. A limit of 0 is none.
deadline=
for flag; do
  case $flag in
    -test.timeout=0 | -test.timeout=0s) ;;
    -test.timeout=*.* | -test.timeout=*[!0-9]s) # 1m0.5s, or 500ms
      echo "side-by-side.sh: give -timeout in whole seconds, not ${flag#*=}" >&2
      exit 2
      ;;
    -test.timeout=*)
      limit=${flag#*=} limit=${limit/h/*3600+} limit=${limit/m/*60+}
      deadline=$(($(date +%s) + ${limit%s}))
      ;;
  esac
done
export deadline

"$binary" -test.list '^(Test|Fuzz|Example)' |
  awk -v part="${part%/*}" -v parts="${part#*/}" 'NR % parts == part % parts' >"$out/tests"
[ -s "$out/tests" ] || exit 0 # a package with fewer tests than parts

# One line for each batch of tests: a -run pattern that names them. A process runs
# one batch, and the next starts as soon as one ends. With eight batches for each
# process that runs at once, none is left with much to do once the others are
# done. The tests are dealt out in turn, since the slow ones sit together.
awk -v n="$((processes * 8))" '
  { names[NR % n] = names[NR % n] "|" $0 }
  END { for (i in names) print "^(" substr(names[i], 2) ")$" }' "$out/tests" >"$out/patterns"

# Runs the test binary with the time that's left, its output in a file of its own,
# so that it doesn't mix with the others'. Of two limits, the binary takes the last.
run_batch() {
  if [ -n "$deadline" ]; then
    local left=$((deadline - $(date +%s)))
    set -- "$@" "-test.timeout=$((left > 0 ? left : 1))s"
  fi
  "$@" >"$(mktemp "$out/output.XXXXXX")" 2>&1
}
export -f run_batch

# xargs adds one pattern after -test.run for each batch. It's xargs rather than
# bash's &, whose processes ignore the interrupt that some tests send.
status=0
# shellcheck disable=SC2016  # the inner bash expands $@
xargs -n 1 -P "$processes" bash -c 'run_batch "$@"' bash \
  "$binary" "$@" -test.run <"$out/patterns" || status=1
cat "$out"/output.*
exit "$status"
