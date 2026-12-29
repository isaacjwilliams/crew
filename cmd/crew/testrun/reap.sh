#!/bin/sh
# reap.sh RUN OWNER
#
# Waits until process RUN, a run of tests, has gone. Then it kills every process
# that has CREW_TEST_RUN_RUN=1 in its environment. If OWNER, the process that
# started RUN, goes first, it kills RUN too. An OWNER of 1 is no owner: RUN had
# already lost it.
#
# What a run starts inherits the variable, and keeps it even if it outlives its
# parent, or moves to another session, systemd scope or directory. Only a
# process started with a cleared environment escapes. So RUN sets the variable
# after it starts this script.
#
# RUN is in the variable's name so that a run inside a run, a test program under
# tests/lint.sh say, keeps both marks.

trap '' HUP INT TERM # what stops a run mustn't stop this too
run=$1 owner=$2
while kill -0 "$run" 2>/dev/null; do
  if [ "$owner" != 1 ] && ! kill -0 "$owner" 2>/dev/null; then
    kill -KILL "$run" 2>/dev/null
  fi
  sleep 1
done

# A process started while this looks can be missed, so look until none is left.
for _ in 1 2 3 4 5; do
  if [ -r /proc/self/environ ]; then
    pids=$(grep -lsxz "CREW_TEST_RUN_$run=1" /proc/[0-9]*/environ | cut -d/ -f3)
  else # a Mac: ps -E writes each process's environment after its arguments
    # A process may name the mark in its arguments without having it, so list
    # the processes again without their environments, and look only past that.
    pids=$({
      ps -Aww -E -o pid=,command=
      echo arguments
      ps -Aww -o pid=,command=
    } | awk -v var=" CREW_TEST_RUN_$run=1 " '
      $0 == "arguments" { second = 1; next }
      !second { all[$1] = $0; next }
      $1 in all && index(all[$1], $0) == 1 &&
        index(substr(all[$1], length($0) + 1) " ", var) { print $1 }')
  fi
  [ -n "$pids" ] || break
  # shellcheck disable=SC2086 # a word for each pid
  kill -KILL $pids 2>/dev/null
  sleep 0.1
done
