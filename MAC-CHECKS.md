# Checks for crew on a Mac

Nobody has run crew on a Mac. This is what crew assumes about macOS and hasn't seen there, each with how to check it, for the first day you have a Mac in front of you. The sections go in an order that works as one sitting. A few need a second machine, a night asleep or a model session, and say so. If a check fails, that's a bug: tell your lead what you ran and what it printed. Delete the entries that pass.

## Before you start

You need a Mac on macOS 13 or later, [Homebrew](https://brew.sh), `brew install git gh`, Claude Code logged in (`claude`), `gh auth login`, and a clone of your private crew repo in `~/crew` (see [Another machine of yours](SETUP.md#another-machine-of-yours)). Commands below use `~/crew/bin/crew`; plain `crew` works once `~/.local/bin` is on your `PATH`.

Some commands ask launchd about crew's two jobs, `crew-tick` and `crew-gardener`. `gui/$(id -u)` is your login session's domain.

## Installing

### The binary downloads and runs

crew assumes a downloaded binary runs without a Gatekeeper prompt, since Go signs darwin/arm64 binaries ad hoc and `curl` sets no quarantine attribute. It also assumes the POSIX `sh` launcher works, called directly or through its link.

Do this before anything else has run `~/crew/bin/crew`, so the download happens here. Go needn't be installed.

```sh
uname -sm
~/crew/bin/crew install
~/.local/bin/crew version
f=~/crew/bin/release/crew-$(cat ~/crew/VERSION)
xattr "$f"
codesign -dv "$f"
```

**Pass:** `uname -sm` prints `Darwin arm64` or `Darwin x86_64`. No dialog appears. `crew version` prints what `~/crew/VERSION` says. `xattr` lists no `com.apple.quarantine`. On Apple silicon, `codesign` shows `Signature=adhoc`; on Intel, an unsigned binary is fine as long as it ran.

### The jobs stay off after `crew install`

A plist in `~/Library/LaunchAgents/` loads at the next login unless it says `Disabled`, which crew's do. Run this on a Mac that doesn't run the crew yet: after `crew install`, log out and back in, then:

```sh
ls ~/Library/LaunchAgents/crew-*.plist
launchctl print gui/$(id -u)/crew-tick
launchctl print gui/$(id -u)/crew-gardener
```

**Pass:** both plists are there, and both `launchctl print` commands fail (the jobs aren't loaded).

### Fish completions, if you use fish

`crew install` assumes fish reads `~/.config/fish/` on a Mac as on Linux. In a new fish shell, type `crew ` and press Tab.

**Pass:** it offers crew's commands.

## Running the crew

`crew host up` here moves the crew to this Mac. If another machine runs it, add `--take`; that machine stands down at its next tick (see [Failover](#failover-with-a-linux-machine), which you can check at the same time).

### Turning the jobs on

crew turns a job on with `launchctl enable`, which it assumes wins over the plist's `Disabled`, then `bootstrap`.

```sh
~/crew/bin/crew host up
launchctl print gui/$(id -u)/crew-tick
launchctl print gui/$(id -u)/crew-gardener
launchctl print-disabled gui/$(id -u) | grep crew
```

Then run `~/crew/bin/crew host up` again, and after that `~/crew/bin/crew host down && ~/crew/bin/crew host up`. The second checks that bootstrapping a loaded job counts as done, the third that launchd can bootstrap a job just after a bootout (crew retries for a few seconds).

**Pass:** no run warns `couldn't turn on` or `couldn't turn off`. Both `print` commands succeed, and `print-disabled` shows neither job as disabled.

### The machine's name

crew names a Mac by `scutil --get LocalHostName`, since the hostname can change with the network.

```sh
scutil --get LocalHostName
~/crew/bin/crew host
```

Then join another network (a phone's hotspot, say) and run both again.

**Pass:** `crew host` says `this machine:` with the name `scutil` prints, before and after, and still says the crew runs on that name.

### Requirements and `crew doctor`

Apple's git is older than the 2.40 crew needs, so Homebrew's has to come first on `PATH`, in your shell and in the jobs. crew also assumes macOS comes with `curl`.

```sh
sw_vers -productVersion
command -v curl git
~/crew/bin/crew doctor
```

**Pass:** the version is 13 or later, `curl` is `/usr/bin/curl`, and `crew doctor` ends `Required checks passed.` Among its lines, git passes the 2.40 check, and under `Enabled services` both `crew-tick` and `crew-gardener` find every tool.

### A tick reaches GitHub and the Keychain

A job reads no shell config, only the `PATH` in its plist. crew assumes a LaunchAgent in the `gui` domain reaches the login Keychain and ssh-agent while you're logged in, so `claude`, `gh` and `git` work from a tick without a prompt.

About 10 minutes after `crew host up`:

```sh
launchctl print gui/$(id -u)/crew-tick | grep -E 'runs =|last exit code'
cat ~/crew/logs/crew-tick.log
git -C ~/crew status -sb
```

**Pass:** `runs` is 3 or more (one every 3 minutes), the last exit code is 0, no Keychain dialog appeared, the log has no authentication errors, and `git status` doesn't say `ahead`. A tick with nothing to do writes nothing to the log.

### Ledger pushes in the background

A command that changes the ledger pushes it from a process of its own (`setsid`). For a project you can pause for a moment:

```sh
~/crew/bin/crew pause --project <project>
~/crew/bin/crew resume --project <project>
sleep 10
git -C ~/crew fetch -q && git -C ~/crew status -sb
```

**Pass:** `git status` doesn't say `ahead`.

### What a tick starts outlives it

Both jobs end when their command does. crew assumes `AbandonProcessGroup` in `crew-tick`'s plist then leaves running the Claude Code daemon a tick started, and the workers it resumed. This one runs a worker.

1. Have a task whose PR waits on you (`pr-open`), then restart the Mac and log in, so no Claude Code daemon is running. Don't start `claude` yourself.
2. Leave a review comment on the PR, and wait for `~/crew/bin/crew status` to show the task as `addressing-feedback`.
3. Wait until `launchctl print gui/$(id -u)/crew-tick | grep 'state ='` says `not running`.
4. Run `claude agents`.

**Pass:** the worker is still listed after the tick ended, and finishes the round: its commit or reply appears on the PR.

### The gardener job

The gardener fetches each project's repo, over SSH if that's its remote, and starts `claude`. Starting it by hand costs a model session when there are new commits to read.

```sh
launchctl kickstart gui/$(id -u)/crew-gardener
tail -f ~/crew/logs/crew-gardener.log
```

**Pass:** no dialog appears, and the log has no `fetch failed; using local origin/` warning and no authentication error. With an SSH remote whose key has a passphrase, this is what shows the job reaches your ssh-agent.

### Changing a job's plist reloads it

launchd never rereads a plist, so `crew install` boots out a loaded job whose plist changed and bootstraps it again, from a shell in a session of its own.

1. In `~/crew/launchd/crew-tick.plist`, add `:/tmp/crew-path-check` to the end of `PATH`, and commit it: `git -C ~/crew commit -am "Check a plist reload"`.
2. Run `~/crew/bin/crew install`, then `launchctl print gui/$(id -u)/crew-tick | grep crew-path-check`.
3. Undo it: `git -C ~/crew revert --no-edit HEAD && ~/crew/bin/crew install`.

**Pass:** install doesn't warn `couldn't load`, step 2 shows the new directory, and after step 3 the job is still loaded without it.

### Sleep, logout and missed runs

[On a Mac](SETUP.md#on-a-mac) says the jobs run only while you're logged in and not while the Mac sleeps, that ticks missed during sleep become one on waking, and that a missed gardener run happens on waking.

**Sleep.** Note `runs =` from `launchctl print gui/$(id -u)/crew-tick`, put the Mac to sleep for 15 minutes or more, wake it, and look again at once and after 3 minutes.

**Pass:** ticks carry on: `runs` has gone up within 3 minutes of waking, and not by one for each 3 minutes asleep. Say too whether it went up at once. Apple's `man launchd.plist` says a `StartInterval` run missed during sleep is skipped, not run on waking; if that's what you see, crew's wording is wrong.

**The gardener's missed run.** In `~/crew/launchd/crew-gardener.plist`, set `Weekday` (1 is Monday), `Hour` and `Minute` to a few minutes from now, commit and `crew install` as above, sleep the Mac past that time, and wake it. Revert afterwards. This may cost a model session.

**Pass:** `launchctl print gui/$(id -u)/crew-gardener | grep 'runs ='` has gone up by one soon after waking.

**Logout.** Log out, leave a review comment on a `pr-open` task's PR from your phone, wait 10 minutes, and check the PR. Then log in.

**Pass:** no 👀 reaction while you're logged out, and one within a few minutes of logging in: the jobs load again at login, and run only then.

### Pausing the gardener

```sh
launchctl bootout gui/$(id -u)/crew-gardener && launchctl disable gui/$(id -u)/crew-gardener
launchctl print gui/$(id -u)/crew-gardener
```

Log out and in, run the `print` again, then `~/crew/bin/crew host up`.

**Pass:** `print` fails both before and after the login, and succeeds after `host up`.

### Turning the jobs off

```sh
~/crew/bin/crew host down
```

Then log out and in.

**Pass:** `launchctl print` fails for `crew-tick` and `crew-gardener`, before and after the login. Run `~/crew/bin/crew host up` to carry on.

## Using it

### The live view

crew tells a terminal from a pipe by asking for its settings (`TIOCGETA` on a Mac). launchd doesn't say when a job runs next.

In a terminal, with the jobs on, run `~/crew/bin/crew status`; then `~/crew/bin/crew status | cat`; then hold Option and drag over the view, in iTerm2.

**Pass:** in the terminal the live view opens, and its bottom bar says `tick on` (`tick disabled` after `crew host down`). Piped, it prints plain text and exits. Option-drag selects text. Note which key does it in Terminal.app, if you use that.

### The write guard on a Mac's disk

crew assumes the usual APFS volume ignores case, so the guard blocks a path to the home spelled in other case, and matches `Memory.md` as `memory.md`. Its scratch directories (`/tmp`, and `$TMPDIR` under `/private/var/folders/`) are links on a Mac, which it follows. The paths needn't exist:

```sh
ls ~/CREW
ask() { printf '{"tool_input":{"file_path":"%s"}}' "$2" | ~/crew/bin/crew-guard "$1"; echo "exit $?"; }
ask lead "$HOME/crew/projects/x/note.md"
ask lead "$HOME/Crew/projects/x/note.md"
ask worker "$HOME/crew/projects/x/Memory.md"
ask lead "${TMPDIR}x"
ask lead /tmp/x
```

**Pass:** `ls` lists the home. The exit codes are, in order, 0, 2, 2, 0, 0.

### Ending what's left in a worktree

On a Mac, `crew cleanup` finds processes with `/bin/ps` and `/usr/sbin/lsof`. It assumes `ps` shows `??` for no terminal and a state starting `Z` for a zombie, and `lsof` writes `p<pid>` and `n<directory>` lines and lists what it can even when it exits 1.

```sh
/bin/ps -A -o pid=,ppid=,tty=,stat= | head -20
/usr/sbin/lsof -nP -a -d cwd -F pn > /tmp/lsof-cwd.txt; echo "exit $?"
head -20 /tmp/lsof-cwd.txt
```

**Pass:** each `ps` line has four columns, with `??` or a terminal's name third. `lsof` prints a `p` line for each process and an `n` line with an absolute path under it, even if it exits 1. Put real lines from both in `samplePs` and `sampleLsof` in `cmd/crew/proc_test.go`, which were written from the man pages, and run `go test ./...`.

Then the whole of it, on a task whose worktree you can lose (`--force` removes it even unfinished):

1. In a terminal: `cd` into its worktree, `~/agent-work/<project>/<task>`, and run `perl -MPOSIX -e 'fork and exit; POSIX::setsid(); exec "sleep", "601"'`. That's a process without a terminal, like a dev server a worker left.
2. In a second terminal, `cd` there too and run `sleep 602`.
3. In a third, outside the worktree: `~/crew/bin/crew cleanup <task> --force`, then `pgrep -fl 'sleep 60'`.

**Pass:** `sleep 601` is gone, and `sleep 602` still runs.

## Failover with a Linux machine

This needs both machines, and goes both ways. How it should go is under [Hosting and failover](ARCHITECTURE.md#hosting-and-failover) in `ARCHITECTURE.md`. If crew's multi-machine design has changed since (item 12 in `plans/review-findings.md`), check against what that says now.

1. On the machine that runs the crew, have one task in `pr-open` and one `working`, with its branch pushed. Disconnect it from the network.
2. On the other, run `~/crew/bin/crew host up --take`, and wait for a tick.
3. Reconnect the first, and wait for its tick.
4. Do it again in the other direction.

**Pass:** each time, the new machine gives the `working` task a fresh worker in a worktree made from its pushed branch, and the old one stands down. When the Mac is the one standing down, it does so inside `crew-tick`, whose last step boots that job out and ends the tick, so check that nothing was left undone:

```sh
tail ~/crew/logs/crew-tick.log
ls ~/crew/.crew-lease-lost
launchctl print gui/$(id -u)/crew-tick
launchctl print gui/$(id -u)/crew-gardener
git -C ~/crew status -sb
```

The log ends `stood down: crew sessions stopped, home reset to origin, services disabled`, `.crew-lease-lost` doesn't exist, both `print` commands fail, and the home is level with origin with nothing modified.

## Once the worker state machine's Mac code lands

[The worker state machine](plans/worker-state-machine.md) sketches how crew will find a call's processes on a Mac. These check what that rests on. They can be run before the code exists; what they decide applies once it does.

### The length of a socket's path

The design assumes a Mac limits a Unix socket's path to 104 bytes, so a longer one needs a short name under `$TMPDIR`.

```sh
python3 - <<'EOF'
import os, socket
for n in (103, 105):
    path = "/tmp/" + "s" * (n - 5)
    try:
        socket.socket(socket.AF_UNIX).bind(path)
        print(n, "binds")
        os.unlink(path)
    except OSError as e:
        print(n, e)
EOF
```

**Pass:** 103 binds, and 105 is refused as too long.

### Finding a call's processes (L11 and L16)

The design finds what a `claude -p` call started in three ways:

- by the working directory of `claude` itself, which it assumes stays the worktree whatever its Bash tool `cd`s to (L11);
- by a `CREW_CALL` variable that every process it starts inherits, and that `ps -E` shows (L16, the marker);
- by its process group, which those processes stay in unless they make their own (L16, the group).

You need `bash`, `perl`, `python3`, `lsof`, `ps`, `pgrep`, and `claude` logged in. It starts one real Haiku session: about a minute, and under a cent. Save this as `l11-l16.sh` and run `bash l11-l16.sh`:

```bash
#!/bin/bash
set -e
PS_ENV=${PS_ENV:--E}
D=$(mktemp -d /tmp/l11-l16.XXXX); cd "$D"; git init -q
cat > mcp.py <<'EOF'
import json, sys
for line in sys.stdin:
    m = json.loads(line)
    if "id" not in m:
        continue
    r = {"initialize": {"protocolVersion": m.get("params", {}).get("protocolVersion", "2025-06-18"),
                        "capabilities": {"tools": {}}, "serverInfo": {"name": "spike", "version": "0"}},
         "tools/list": {"tools": [{"name": "ping", "description": "Answers pong.",
                                   "inputSchema": {"type": "object", "properties": {}}}]},
         "tools/call": {"content": [{"type": "text", "text": "pong"}]}}.get(m.get("method"), {})
    print(json.dumps({"jsonrpc": "2.0", "id": m["id"], "result": r}), flush=True)
EOF
printf '{"mcpServers":{"spike":{"command":"python3","args":["-I","%s/mcp.py"]}}}' "$D" > mcp.json
mkfifo in
sleep 600 > in & holder=$!
CREW_CALL=crew-call-l16 perl -MPOSIX -e 'POSIX::setsid(); exec @ARGV' \
  claude -p --input-format stream-json --output-format stream-json --verbose --model haiku \
  --setting-sources project --strict-mcp-config --mcp-config "$D/mcp.json" --permission-mode auto \
  < in > run.jsonl 2> run.err &
cat > prompt.txt <<'EOF'
Do these in order, each with its own tool call, and don't stop to explain.
1) Call the spike MCP server's ping tool.
2) With Bash run: cd / && pwd
3) With Bash, in the foreground, run: perl -MPOSIX -e 'exit if fork; POSIX::setsid(); chdir "/"; exec "sh", "-c", "tail -f /dev/null; true", "l16-setsid"'
4) With Bash and run_in_background set to true, run: sh -c 'tail -f /dev/null; true' l16-bg
5) With Bash, in the foreground, run: sh -c 'tail -f /dev/null; true' l16-fg
EOF
python3 -c 'import json; print(json.dumps({"type": "user", "message": {"role": "user", "content": open("prompt.txt").read()}}))' > in
until pgrep -f '^sh -c tail -f /dev/null; true l16-fg' >/dev/null; do sleep 1; done; sleep 2
C=$(pgrep -f 'claude -p --input-format stream-json' | head -1)
echo "== L11: the claude process's working directory (step 2 cd'd to /)"
lsof -a -p "$C" -d cwd -Fn 2>/dev/null | sed -n 's/^n//p'
echo "== L16: claude's process group is $(ps -o pgid= -p "$C" | tr -d ' ')"
for p in $(pgrep -f 'claude -p --input-format stream-json|mcp.py|tail -f /dev/null'); do
  args=$(ps -o command= -p "$p" | cut -c1-60)
  case $args in *pgrep*) continue;; esac
  marker=no; ps $PS_ENV -o command= -p "$p" | grep -q 'CREW_CALL=crew-call-l16' && marker=yes
  printf '%-7s pgid=%-7s marker=%-4s %s\n' "$p" "$(ps -o pgid= -p "$p" | tr -d ' ')" "$marker" "$args"
done
for p in $(pgrep -f 'claude -p --input-format stream-json|mcp.py|tail -f /dev/null'); do
  ps $PS_ENV -o command= -p "$p" | grep -q 'CREW_CALL=crew-call-l16' && kill "$p"
done
kill "$holder"; echo "cleaned up; the run is in $D"
```

What answers each:

- **L11 passes** if the line under "L11" is the temp directory (`/private/tmp/l11-l16.XXXX`), not `/`, though step 2 of the prompt ran `cd /`. It fails if it prints `/`.
- **L16's marker passes** if every line says `marker=yes`: `claude`, `mcp.py`, and the `sh` and `tail` of `l16-fg`, `l16-bg` and `l16-setsid`. A `marker=no` means a stop can't find that process by the marker, leaving only the working-directory look.
- **L16's group passes** only if the `l16-fg` and `l16-bg` lines show `claude`'s pgid. Expect it to fail: on Linux, Claude Code gave every Bash command a session and group of its own, so only `claude` and `mcp.py` shared the group. The marker then covers it. Without the marker, the working-directory look finds what stayed in the worktree, but not the `setsid` process in `/`.
- If the script waits more than a minute without printing, `run.jsonl` in its temp directory (`ls -d /tmp/l11-l16.*`) shows what the agent did instead. Stop it with Ctrl-C, then `pkill -f l16-` and `pkill -f 'claude -p --input-format stream-json'`.
