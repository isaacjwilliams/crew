# shellcheck shell=bash
# Shared helpers for the test suites. Sourced, not executed.
#
# Every suite runs in a sandbox under tests/.tmp/ (never /tmp: the guard always
# allows writes under /tmp, which would hide write-guard failures), with HOME
# pointed at the sandbox and stub claude/gh/systemctl/curl binaries first on PATH.
# Nothing here touches your real ~/.claude, ~/crew or systemd, or the network.
set -uo pipefail

TESTS_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC2034  # used by the suites that source this file
REPO_DIR=$(dirname "$TESTS_DIR")
PASS=0
FAIL=0

new_sandbox() {  # name -> prints a fresh sandbox dir; removed on exit unless KEEP_TEST_TMP=1
  # Named with $$ (the suite's PID, unchanged inside $(...)) so the EXIT trap can
  # find it even though this usually runs in a command-substitution subshell.
  mkdir -p "$TESTS_DIR/.tmp"
  mktemp -d "$TESTS_DIR/.tmp/${1:-run}.$$.XXXXXX"
}
cleanup_sandboxes() {
  pkill -f "crew-[^ ]* drive $TESTS_DIR/\.tmp/[^/]*\.$$\."   # a driver works on until its task waits on someone
  if [[ ${KEEP_TEST_TMP:-0} == 1 ]]; then echo "  (kept sandboxes in $TESTS_DIR/.tmp)"; return; fi
  rm -rf "$TESTS_DIR/.tmp/"*".$$."*
  rmdir "$TESTS_DIR/.tmp" 2>/dev/null || true
}
trap cleanup_sandboxes EXIT

# Releases the stub curl serves, laid out like GitHub's download URLs:
# $RELEASES/v<version>/crew-<os>-<arch>.
RELEASES=$(new_sandbox releases)
export CREW_TEST_RELEASES=$RELEASES
# The temp folder crew evidence takes files from, /tmp in a release: the tests'
# own, so runs side by side don't share one.
EVIDENCE_TEMP=$(new_sandbox evidence-temp)
# Where a task's temp folder goes when HOME's path is too long for it, as a sandbox's is:
# /var/tmp in a release.
SHORT_TEMP=$(new_sandbox short-temp)
ASSET=crew-$(uname -s)-$(uname -m)
# release_binary VERSION — builds crew stamped with VERSION, as a release would ship it.
release_binary() {
  mkdir -p "$RELEASES/v$1"
  (cd "$REPO_DIR" && CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$1 -X main.evidenceTemp=$EVIDENCE_TEMP -X main.shortTemp=$SHORT_TEMP" -o "$RELEASES/v$1/$ASSET" ./cmd/crew) \
    || { echo "couldn't build crew (is Go installed?)" >&2; exit 2; }
}
release_binary "$(cat "$REPO_DIR/VERSION")"

# isolate_home DIR — fake HOME with a git identity, stubs first on PATH, and no
# leakage of the caller's crew/Claude environment.
isolate_home() {
  # mise's shims (jq, say) look for mise's config and tools under HOME. Keep
  # them on the real ones: under a fake HOME, mise rejects the real config as an
  # untrusted project file, or installs every tool again.
  export MISE_CONFIG_DIR=${MISE_CONFIG_DIR:-${XDG_CONFIG_HOME:-$HOME/.config}/mise}
  export MISE_DATA_DIR=${MISE_DATA_DIR:-${XDG_DATA_HOME:-$HOME/.local/share}/mise}
  export MISE_STATE_DIR=${MISE_STATE_DIR:-${XDG_STATE_HOME:-$HOME/.local/state}/mise}
  export MISE_CACHE_DIR=${MISE_CACHE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/mise}
  # Go's caches stay the real ones too: under a fake HOME, building crew would
  # download its modules again, into files go makes read-only, which the
  # sandbox's cleanup then can't remove.
  if command -v go >/dev/null; then
    export GOPATH=${GOPATH:-$(go env GOPATH)}
    export GOMODCACHE=${GOMODCACHE:-$(go env GOMODCACHE)}
    export GOCACHE=${GOCACHE:-$(go env GOCACHE)}
  fi
  export HOME=$1
  mkdir -p "$HOME"
  # Drop every crew setting but the tests' own (CREW_TEST_*): a worker's session sets several.
  local v
  for v in "${!CREW_@}"; do [[ $v == CREW_TEST_* ]] || unset "$v"; done
  unset CLAUDE_PROJECT_DIR CLAUDE_JOB_DIR CLAUDE_CONFIG_DIR
  export GIT_CONFIG_NOSYSTEM=1
  git config --global user.email test@example.com
  git config --global user.name test
  git config --global init.defaultBranch main
  # No tidying after a push to a local repo: it goes on in the background, and removes objects that a
  # clone by path is copying.
  git config --global receive.autogc false
  export PATH="$TESTS_DIR/stubs:$PATH"
  [[ $(command -v claude) == "$TESTS_DIR/stubs/claude" ]] || { echo "refusing to run: stub claude isn't first on PATH" >&2; exit 2; }
  [[ $(command -v gh) == "$TESTS_DIR/stubs/gh" ]] || { echo "refusing to run: stub gh isn't first on PATH" >&2; exit 2; }
  [[ $(command -v wt) == "$TESTS_DIR/stubs/wt" ]] || { echo "refusing to run: stub wt isn't first on PATH" >&2; exit 2; }
  [[ $(command -v curl) == "$TESTS_DIR/stubs/curl" ]] || { echo "refusing to run: stub curl isn't first on PATH" >&2; exit 2; }
  [[ $(command -v codex) == "$TESTS_DIR/stubs/codex" ]] || { echo "refusing to run: stub codex isn't first on PATH" >&2; exit 2; }
  [[ $(command -v systemd-run) == "$TESTS_DIR/stubs/systemd-run" ]] || { echo "refusing to run: stub systemd-run isn't first on PATH" >&2; exit 2; }
  [[ $(command -v crew) == "$TESTS_DIR/stubs/crew" ]] || { echo "refusing to run: stub crew isn't first on PATH" >&2; exit 2; }
}

# make_home DIR — a crew home, as a clone of this repo would be once it has run:
# the working files of this checkout (uncommitted changes included), committed to
# a new git repo, with the binary for its VERSION in bin/release/.
make_home() {
  local f v
  # Only git can tell this checkout's files from what it ignores and the suites leave.
  [[ -e $REPO_DIR/.git ]] ||
    { echo "refusing to run: $REPO_DIR isn't a git checkout, so make_home can't tell which of its files are crew's (run git init in the copy first)" >&2; exit 2; }
  mkdir -p "$1"
  while IFS= read -r -d '' f; do
    if [[ -e $REPO_DIR/$f ]]; then mkdir -p "$1/$(dirname "$f")"; cp -p "$REPO_DIR/$f" "$1/$f"; fi
  done < <(git -C "$REPO_DIR" ls-files -z --cached --others --exclude-standard)
  git -C "$1" init -q && git -C "$1" add -A && git -C "$1" commit -qm "crew"
  v=$(cat "$1/VERSION"); mkdir -p "$1/bin/release"; cp "$RELEASES/v$v/$ASSET" "$1/bin/release/crew-$v"
}

wait_for() {  # 'bash expression' — waits up to 5 seconds for it to hold
  local _
  for _ in $(seq 1 50); do eval "$1" && return 0; sleep 0.1; done
  return 1
}

# live_view screen-file command [run…] — opens the live view of a crew command on a terminal of 200 by 50,
# run through run… (a wrapper such as tower), drawing to screen-file, and waits for its bar.
# keys types into it, live_view_hangs_up sends its process group the HUP of a closed terminal,
# and live_view_ends waits up to 30 seconds from its start for it to end.
live_view() {
  LIVE_KEYS_FIFO=$(mktemp -u); mkfifo "$LIVE_KEYS_FIFO"
  # The shell script starts leads the view's session and group, and execs crew.
  "${@:3}" timeout 30 script -qec "stty cols 200 rows 50; echo \$\$ >$LIVE_KEYS_FIFO.pid; exec $2" /dev/null \
    <"$LIVE_KEYS_FIFO" >"$1" 2>&1 & LIVE_VIEW=$!
  exec {LIVE_KEYS}>"$LIVE_KEYS_FIFO"
  wait_for "grep -q 'q quit' '$1'"
}
keys() { printf %s "$1" >&"$LIVE_KEYS"; }
live_view_hangs_up() { kill -HUP -- "-$(<"$LIVE_KEYS_FIFO.pid")"; }
live_view_ends() {
  exec {LIVE_KEYS}>&-
  wait "$LIVE_VIEW"
  rm -f "$LIVE_KEYS_FIFO" "$LIVE_KEYS_FIFO.pid"
}

check() {  # description 'bash expression'
  if eval "$2"; then PASS=$((PASS + 1)); else FAIL=$((FAIL + 1)); printf '  FAIL: %s\n' "$1"; fi
}

summary() {  # suite-name
  printf '%s: %d passed, %d failed\n' "$1" "$PASS" "$FAIL"
  ((FAIL == 0))
}
