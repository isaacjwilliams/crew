# Checks for crew on a Mac

Nobody has run crew on a Mac. This is what crew assumes about macOS and hasn't seen there, each with how to check it, for the first day you have a Mac in front of you. It's for whoever maintains crew, so "your lead" below is one that works on crew's repo. The sections go in an order that works as one sitting. A few need a second machine, putting the Mac to sleep or a model session, and say so. If a check fails, that's a bug: tell your lead what you ran and what it printed. Tell it what passed too, so it can delete those entries in crew's own repo: an edit in your home can stop a later `crew upgrade`.

## Before you start

You need a Mac on macOS 13 or later, [Homebrew](https://brew.sh), `brew install git gh`, Claude Code logged in (`claude`), `gh auth login`, and your private crew repo cloned into `~/crew` (`git clone <your private repo> ~/crew`). Run nothing from the clone yet. Commands below use `~/crew/bin/crew`; plain `crew` works once `~/.local/bin` is on your `PATH`.

Later checks also need a project of your crew's with its repo cloned on this Mac, and tasks on it: one whose PR waits on you (`pr-open`), one `working`, and one whose worktree you can lose. Some need its remote to be SSH to show everything.

Some commands ask launchd about crew's two jobs, `crew-tick` and `crew-gardener`. `gui/$(id -u)` is your login session's domain.

## Installing

### The binary downloads and runs

crew assumes a downloaded binary runs without a Gatekeeper prompt, since Go signs darwin/arm64 binaries ad hoc and `curl` sets no quarantine attribute. It also assumes the POSIX `sh` launcher works, called directly or through its link.

This is the first run of `~/crew/bin/crew`, so the download happens here. Go needn't be installed.

```sh
uname -sm
~/crew/bin/crew install
~/.local/bin/crew version
f=~/crew/bin/release/crew-$(cat ~/crew/VERSION)
xattr "$f"
codesign -dv "$f"
```

**Pass:** `uname -sm` prints `Darwin arm64` or `Darwin x86_64`. No dialog appears. `crew version` prints what `~/crew/VERSION` says. `xattr` lists no `com.apple.quarantine`. On Apple silicon, `codesign` shows `Signature=adhoc`; on Intel, an unsigned binary is fine as long as it ran. crew as a whole needs macOS 13, but its binary alone should run on 12: if you have such a Mac, `crew version` works there.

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

Running `crew host up` here moves the crew to this Mac. To check [failover](#failover-with-a-linux-machine) in the same go, do its step 1 first. The `host up` below is then its step 2.

### Turning the jobs on

crew turns a job on with `launchctl enable`, which it assumes wins over the plist's `Disabled`, then `bootstrap`. It turns one off with `launchctl disable`, then `bootout`. It asks whether a job is loaded with `launchctl print gui/<uid>/<job>`, as `crew doctor` and `crew install` ask too. It runs each `launchctl` command in a session of its own, and assumes that they all work as they do from your shell.

```sh
~/crew/bin/crew host up    # add --take if another machine runs the crew
launchctl print gui/$(id -u)/crew-tick
launchctl print gui/$(id -u)/crew-gardener
launchctl print-disabled gui/$(id -u) | grep crew
```

Then run `~/crew/bin/crew host up` again, and after that `~/crew/bin/crew host down && ~/crew/bin/crew host up`. The second run checks that bootstrapping a loaded job counts as done. The third checks that launchd can bootstrap a job just after a bootout (crew retries for a few seconds).

**Pass:** no run warns `couldn't turn on` or `couldn't turn off`. Both `print` commands succeed, and `print-disabled` shows neither job as disabled.

### The machine's name

crew names a Mac by `scutil --get LocalHostName`, since the hostname can change with the network.

```sh
scutil --get LocalHostName
~/crew/bin/crew host
```

Then join another network (a phone's hotspot, say) and run both again.

**Pass:** `crew host` says `this machine:` with the name `scutil` prints, which is the Local hostname in System Settings → General → Sharing, before and after, and still says the crew runs on that name.

### Requirements and `crew doctor`

Apple's git is older than the 2.40 crew needs, so Homebrew's has to come first on `PATH`, in your shell and in the jobs. crew also assumes macOS comes with `curl`.

```sh
sw_vers -productVersion
command -v curl git
~/crew/bin/crew doctor
~/crew/bin/crew doctor --with-agents
```

**Pass:** the version is 13 or later, `curl` is `/usr/bin/curl`, and `crew doctor` prints `Required checks passed.` Among its lines, git passes the 2.40 check, and under `Enabled services` both `crew-tick` and `crew-gardener` find every tool. Both have to be listed there: a job missing from that list is one crew asked launchd about and was told isn't loaded.

`crew doctor --with-agents` ends `Claude Code's checks passed.`, with every line under `Claude Code, in calls on Haiku` ok. If "ending a call's group leaves nothing it started running" or "ending the group ends an MCP server the call started" fails, crew can't find a call's processes on a Mac: see [Finding a call's processes](#finding-a-calls-processes-l11-and-l16).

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

A command that changes the ledger pushes it from a process of its own (`setsid`). Each tick pushes too, so take the tick out while you check. Wait until `launchctl print gui/$(id -u)/crew-tick | grep 'state ='` says `not running`, then, with a project you can pause for a moment:

```sh
launchctl bootout gui/$(id -u)/crew-tick
~/crew/bin/crew pause --project <project>
~/crew/bin/crew resume --project <project>
sleep 10
git -C ~/crew fetch -q && git -C ~/crew status -sb
~/crew/bin/crew host up    # puts the tick back
```

**Pass:** `git status` doesn't say `ahead`.

### The gardener job

The gardener fetches each project's repo, over SSH if that's its remote, and starts `claude`. Starting it by hand costs a model session when there are new commits to read.

```sh
launchctl kickstart gui/$(id -u)/crew-gardener
tail -f ~/crew/logs/crew-gardener.log
```

**Pass:** no dialog appears, and the log has no `fetch failed; using local origin/` warning and no authentication error. With an SSH remote whose key has a passphrase, this is what shows the job reaches your ssh-agent.

### Changing a job's plist reloads it

launchd never rereads a plist, so `crew install` boots out a loaded job whose plist changed and bootstraps it again, from a shell in a session of its own.

1. In `~/crew/launchd/crew-tick.plist`, add `:/tmp/crew-path-check` to the end of `PATH`, and commit that file alone: `git -C ~/crew commit -m "Check a plist reload" launchd/crew-tick.plist`.
2. Run `~/crew/bin/crew install`, then `launchctl print gui/$(id -u)/crew-tick | grep crew-path-check`.
3. Undo it by naming that commit, since crew commits to the home too: `git -C ~/crew revert --no-edit "$(git -C ~/crew log -1 --format=%H -- launchd/crew-tick.plist)" && ~/crew/bin/crew install`.

**Pass:** install doesn't warn `couldn't load`, step 2 shows the new directory, and after step 3 the job is still loaded without it.

### Sleep and missed runs

[On a Mac](SETUP.md#on-a-mac) says ticks missed while the Mac sleeps become one on waking, and a missed gardener run happens on waking. One sleep checks both; the gardener's run may cost a model session.

1. In `~/crew/launchd/crew-gardener.plist`, set `Weekday` (1 is Monday), `Hour` and `Minute` to a few minutes from now. Then `git -C ~/crew commit -m "Check a missed run" launchd/crew-gardener.plist && ~/crew/bin/crew install`.
2. Note `runs =` from `launchctl print gui/$(id -u)/crew-tick` and `.../crew-gardener`.
3. Put the Mac to sleep for 15 minutes or more, past the gardener's time. Wake it, and look again at once and after 3 minutes.
4. Undo it: `git -C ~/crew revert --no-edit "$(git -C ~/crew log -1 --format=%H -- launchd/crew-gardener.plist)" && ~/crew/bin/crew install`.

**Pass:** at once after waking, each job's `runs` has gone up by one. **Fail:** a job doesn't run again, even after 3 minutes.

The tick may do something in between: run only at its next 3-minute mark. Apple's `man launchd.plist` says a `StartInterval` run missed during sleep is skipped. Ticks work then, but what [On a Mac](SETUP.md#on-a-mac) and the comment in `launchd/crew-tick.plist` say is wrong: tell your lead.

### A tick that runs long

crew stops a tick itself after 30 minutes, with its steps, so the next one starts on time. It assumes launchd skips a 3-minute run while the last one is still going, rather than starting a second beside it or queueing one. Apple's `man launchd.plist` says so for `StartInterval`. This takes about 20 minutes, and starts no session.

1. In `~/crew/launchd/crew-tick.plist`, replace the two `<string>`s under `ProgramArguments` with three: `/bin/sh`, `-c` and `date >> /tmp/crew-tick-check.log; sleep 400`. Then `git -C ~/crew commit -m "Check a long tick" launchd/crew-tick.plist && ~/crew/bin/crew install`.
2. Wait 20 minutes, then `cat /tmp/crew-tick-check.log`.
3. Undo it: `git -C ~/crew revert --no-edit "$(git -C ~/crew log -1 --format=%H -- launchd/crew-tick.plist)" && ~/crew/bin/crew install`, then `rm /tmp/crew-tick-check.log`.

**Pass:** the times are about 9 minutes apart: each run of almost 7 minutes holds back the next two. **Fail:** they're 3 minutes apart, so runs overlap, or about 7, so launchd queued a run and started it as the last one ended. Ticks still work either way: a second tick finds the first's lock and says `another crew tick is running`. But what `launchd/crew-tick.plist` says is wrong: tell your lead.

### A logout, a restart, and what a tick starts

This checks that the jobs run only while you're logged in and come back at login, and that a paused gardener stays paused. It also checks what outlives a tick: both jobs end when their command does, and crew assumes `AbandonProcessGroup` in `crew-tick`'s plist then leaves running the drivers a tick started (`crew drive`), and the Claude Code daemon that a goal lead's background session runs in.

1. Have a task whose PR waits on you (`pr-open`).
2. Pause the gardener, as `crew help` says: `launchctl bootout gui/$(id -u)/crew-gardener && launchctl disable gui/$(id -u)/crew-gardener`, then `launchctl print gui/$(id -u)/crew-gardener`.
3. Log out, leave a review comment on the PR from your phone, and wait 10 minutes. Look for a 👀 reaction.
4. Restart the Mac from the login window, so no Claude Code daemon is running, and log in. Don't start `claude` yourself.
5. Wait for `~/crew/bin/crew status` to show the task as `addressing-feedback`, then until `launchctl print gui/$(id -u)/crew-tick | grep 'state ='` says `not running`. Run `pgrep -fl 'crew.* drive '`.
6. Run `launchctl print gui/$(id -u)/crew-gardener`, then `~/crew/bin/crew host up`, then the `print` again.

**Pass:**

- The jobs run only while you're logged in, and come back at login: no 👀 in step 3, and one within a few minutes of step 4.
- What a tick starts outlives it: in step 5 the task's driver is still listed, and it finishes the round, with its commit or reply on the PR.
- A paused gardener stays paused: its `print` fails in step 2 and at the start of step 6, and succeeds after `host up`.

### Turning the jobs off

```sh
~/crew/bin/crew host down
~/crew/bin/crew status    # q to quit
```

Then log out and in.

**Pass:** the live view's bottom bar says `tick disabled`, and `launchctl print` fails for `crew-tick` and `crew-gardener`, before and after the login. Run `~/crew/bin/crew host up` to carry on.

## Using it

### The live view

crew tells a terminal from a pipe by asking for its settings (`TIOCGETA` on a Mac).

1. In a terminal, with the jobs on, run `~/crew/bin/crew status`.
2. With the mouse on, hold Option and drag over the view, in iTerm2.
3. Quit, and run `~/crew/bin/crew status | cat`.
4. Open the live view in a new terminal window, press `t`, and close the window while the bar says `tick running`. In another window, run `lsof ~/crew/.crew-tick.lock` at once, and again once it has had a minute or two. Then `tail ~/crew/logs/crew-tick.log`.

**Pass:** in the terminal the live view opens, and its bottom bar says `tick on` (no countdown, since launchd doesn't say when a job runs next). Option-drag selects text. Piped, it prints plain text and exits. Note which key selects in Terminal.app, if you use that. On a Mac crew runs `t`'s tick itself, in a session of its own, so the closed window doesn't stop it: the first `lsof` lists a `crew` process, the second lists none, and the log has a line `crew tick, run from crew status at <the time>`, with whatever the tick printed after it.

### `crew status` says how the tick's job is doing

`crew status` reads the tick's job from `launchctl list`, whose columns its man page documents. crew assumes it prints a header line, then a line for each loaded job: its PID while it runs or else `-`, its last exit status, and its label, apart by tabs. It assumes a negative status is the signal that ended the run, and that a job that isn't loaded isn't listed. It also assumes `launchctl list` over ssh lists the jobs your login on the Mac's screen loaded, so status reads the same there. This takes about 15 minutes, with the jobs on and you logged in on the Mac's screen, and starts no session. Step 4 needs Remote Login on (System Settings, General, Sharing).

1. Run `launchctl list | head -1; launchctl list | grep crew-tick`.
2. In `~/crew/launchd/crew-tick.plist`, replace the two `<string>`s under `ProgramArguments` with three: `/bin/sh`, `-c` and `exit 3`. Then `git -C ~/crew commit -m "Check a failing tick" launchd/crew-tick.plist && ~/crew/bin/crew install`. Run `launchctl kickstart gui/$(id -u)/crew-tick`, wait a few seconds, then run `launchctl list | grep crew-tick` and `~/crew/bin/crew status --plain | grep '^tick'`.
3. Make the third `<string>` `kill -9 $$`, commit and install as in step 2, then kickstart and read both again.
4. Log in over ssh as yourself (`ssh localhost` will do), and read both again there. Then `exit`.
5. Undo steps 2 and 3, naming their commits, since crew commits to the home too: `git -C ~/crew revert --no-edit $(git -C ~/crew log -2 --format=%H -- launchd/crew-tick.plist) && ~/crew/bin/crew install`. Then `launchctl bootout gui/$(id -u)/crew-tick`, and read both again.
6. Run `mv ~/Library/LaunchAgents/crew-tick.plist /tmp/`, as if `crew install --no-services` had left it out, and read status again.
7. Run `~/crew/bin/crew host up` to put the job back.

**Pass:** step 1 prints `PID	Status	Label`, then `-	0	crew-tick` (a number in place of `-` while a tick runs). Step 2 prints `-	3	crew-tick`, then `tick failing: its last run failed: exit status 3`. Step 3 prints `-	-9	crew-tick`, then `tick failing: its last run failed: signal: killed`. Step 4 prints what step 3 did, over ssh. Step 5 prints no `crew-tick` line from `launchctl list`, then `tick stopped: launchd hasn't loaded crew-tick (crew host up turns it on)`. Step 6 prints no `tick` line. **Fail:** anything else: status calls a working tick broken, or misses a broken one. Tell your lead what `launchctl list` printed, and whether over ssh.

### `o` over SSH from Terminal.app

Over SSH, outside tmux, `o` in the live view asks the terminal whether it can copy to the clipboard: an XTGETTCAP question for `Ms`, then DA1. crew assumes a terminal that doesn't know XTGETTCAP ignores it. bubbletea's docs warn that Terminal.app answers it wrongly, in a way that breaks a program's output.

1. Open Terminal.app and SSH into a machine that runs crew, outside tmux. The Mac itself will do: turn on Remote Login (System Settings, General, Sharing) and run `ssh localhost`.
2. Run `crew status`, move to a task with a PR, and press `o`.
3. Press ↓, then ↑.

**Pass:** no stray characters appear, and the view's lines stay where they were. Above the bar, the view says it can't open the PR in a browser over SSH, and either that it copied the URL (⌘V pastes it) or that your terminal didn't say it can copy, with the URL whole on a line of its own. The arrow keys move as before.

### The write guard on a Mac's disk

crew assumes the usual APFS volume ignores case, so the guard blocks a path to the home spelled in other case, and matches `Memory.md` as `memory.md`. Its scratch directories (`/tmp`, and `$TMPDIR` under `/private/var/folders/`) are links on a Mac, which it follows. Exit 0 allows an edit and 2 blocks it. The paths needn't exist:

```sh
ls ~/CREW
ask() { printf '{"tool_input":{"file_path":"%s"}}' "$2" | ~/crew/bin/crew-guard "$1"; echo "exit $?"; }
ask lead "$HOME/crew/projects/x/note.md"      # 0: the lead writes the ledger
ask lead "$HOME/Crew/projects/x/note.md"      # 2: the home, in other case
ask worker "$HOME/crew/projects/x/Memory.md"  # 2: memory.md is the lead's
ask lead "${TMPDIR}x"                         # 0: scratch
ask lead /tmp/x                               # 0: scratch
```

**Pass:** `ls` lists the home, and each `ask` prints the exit code beside it.

### Ending what's left in a worktree

On a Mac, `crew cleanup` and a process group find processes with `/bin/ps` and `/usr/sbin/lsof`. They assume `ps` shows `??` for no terminal and a state starting `Z` for a zombie, and `lsof` writes `p<pid>` and `n<directory>` lines and lists what it can even when it exits 1. Each has 10 seconds to answer: past that, crew gives up on the listing, leaves running what it couldn't list, and says so. A group reads each process's environment from the sysctl `kern.procargs2`; the tests on real processes in CI's macOS job check that layout.

```sh
time /bin/ps -A -o pid=,ppid=,pgid=,tty=,stat= | head -20
time /usr/sbin/lsof -nP -a -d cwd -F pn > /tmp/lsof-cwd.txt; echo "exit $?"
head -20 /tmp/lsof-cwd.txt
```

**Pass:** each `ps` line has five columns, with `??` or a terminal's name fourth. `lsof` prints a `p` line for each process and an `n` line with an absolute path under it, even if it exits 1. Each takes well under 10 seconds.

The test samples `samplePs` and `sampleLsof` in `cmd/crew/proc/proc_test.go` were written from the man pages. Send your lead a few real lines of each to replace them.

Then the whole of it, on a task whose worktree you can lose (`--force` removes it even unfinished):

1. In a terminal: `cd` into its worktree, `~/agent-work/<project>/<task>`, and run `perl -MPOSIX -e 'fork and exit; POSIX::setsid(); exec "sleep", "601"'`. That's a process without a terminal, like a dev server a worker left.
2. In a second terminal, `cd` there too and run `sleep 602`.
3. In a third, outside the worktree: `~/crew/bin/crew cleanup <task> --force`, then `pgrep -fl 'sleep 60'`.

**Pass:** `sleep 601` is gone, and `sleep 602` still runs.

## Failover with a Linux machine

This needs both machines, and goes both ways. The old machine refuses every change once it learns another holds the lease, and its next tick stands down: it ends its calls and sessions, saves anything origin doesn't have on a separate branch, resets the home, and then turns its timers off.

1. On the machine that runs the crew, have one task in `pr-open` and one `working`, with its branch pushed. Disconnect it from the network.
2. On the other, run `~/crew/bin/crew host up --take`, and wait for a tick.
3. Reconnect the first, and wait for its tick.
4. Do it again in the other direction.

**Pass:** each time, the new machine makes the `working` task a worktree from its pushed branch, where its driver's next call starts a fresh session, and the old one stands down. When the Mac is the one standing down, it does so inside `crew-tick`, whose last step boots that job out and ends the tick, so check that nothing was left undone:

```sh
tail ~/crew/logs/crew-tick.log
ls ~/crew/.crew-lease-lost
launchctl print gui/$(id -u)/crew-tick
launchctl print gui/$(id -u)/crew-gardener
git -C ~/crew status -sb
```

The log says `crew sessions stopped` and ends `stood down: home reset to origin, services disabled`, `.crew-lease-lost` doesn't exist, both `print` commands fail, and the home is level with origin with nothing modified.

## Where a call keeps its temporary files

crew gives each call of a task `~/.cache/crew/<number>-<hash>` for its temporary files, in `TMPDIR` and `CLAUDE_CODE_TMPDIR`. It assumes that on a Mac too, Claude Code goes by the second and `mktemp` by the first. (When the home directory's path is longer than about 30 characters, the folder is `/var/tmp/crew-<number>-<hash>`: look there instead.) While a worker runs, with its task's number for `<number>`:

```sh
ls -d ~/.cache/crew/<number>-*/*
ls -d /tmp/claude-$(id -u)/*<number>*
```

It passes when the first lists a `claude-<uid>` folder, and the second nothing for a call that started after you upgraded. Once the task has merged and `crew tick` has run, its folder is gone.

Then run this. It passes when the path starts with the home directory. If it starts with `/var/folders/`, a Mac's `mktemp` ignores `TMPDIR` unless it's given a path, and what steps are told in `cmd/crew/prompts/shared/temp-files.md` is wrong on a Mac:

```sh
mkdir -p ~/.cache/crew && TMPDIR=~/.cache/crew mktemp
```

## What finding a call's processes rests on

These check what crew rests on to find a call's processes on a Mac (`cmd/crew/proc/group_darwin.go`), and to listen for a driver's orders. They're L11, L16 and the socket path limit in [the worker state machine](plans/worker-state-machine.md): have your lead write what you find there when it deletes this entry.

### The length of a socket's path

crew assumes a Mac limits a Unix socket's path to 104 bytes, so a driver whose socket's path would be longer listens on a short name in `/tmp` instead (`driverSocket`). Go, which crew is written in, keeps one of those bytes for a closing zero, so its limit is 103.

```sh
python3 - <<'EOF'
import os, socket
for n in (103, 104):
    path = "/tmp/" + "s" * (n - 5)
    try:
        socket.socket(socket.AF_UNIX).bind(path)
        print(n, "binds")
        os.unlink(path)
    except OSError as e:
        print(n, e)
EOF
```

**Pass:** 103 binds, and 104 is refused as too long.

### Finding a call's processes (L11 and L16)

crew finds what a `claude -p` call started in three ways:

- by the working directory of `claude` itself, which it assumes stays the worktree whatever its Bash tool `cd`s to (L11);
- by a `CREW_CALL` variable that every process it starts inherits, and that `ps -E` shows (L16, the marker);
- by its process group, which those processes stay in unless they make their own (L16, the group).

You need `bash`, `perl`, `python3`, `lsof`, `ps`, `pgrep`, and `claude` logged in. It starts one real Haiku session: about a minute, and under a cent. Save this as `l11-l16.sh` and run `bash l11-l16.sh`.

The script finds processes by their command lines, across the whole machine. Before you start, check that `pgrep -fl 'claude -p --input-format stream-json|mcp.py|tail -f /dev/null'` prints nothing: whatever it lists would end up in the results.

It starts `claude` with the marker set, in a process group of its own, and holds its input open through a named pipe. A small MCP server shows whether MCP servers get the marker too. The prompt then has the agent leave `tail` processes behind in three ways, each under an `sh` named `l16-…` (the `; true` keeps that `sh` alive). `PS_ENV` is the `ps` option that shows environments, `-E` on a Mac, so leave it alone.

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
- If the script waits more than a minute without printing, `run.jsonl` in its temp directory (`ls -d /tmp/l11-l16.*`) shows what the agent did instead. Stop it with Ctrl-C, then `pkill -f l16-` and `pkill -f 'mcp-config /tmp/l11-l16'`, which ends the script's `claude` and no other. Then kill any `tail` that `pgrep -fl 'tail -f /dev/null'` still lists.

### A test run's processes end with it

This one needs Go, and a clone of crew's repo. crew assumes that the sysctl `kern.procargs2` gives each of your processes' arguments and then its environment, which is how `cmd/crew/testrun` finds what a test run started.

```sh
cd <your clone of crew's repo>
go test -count=1 ./cmd/crew/testrun ./cmd/crew/proc
```

**Pass:** `ok` for both. A failure that says something `is still running` means its environment wasn't read. One that says `a process the run didn't mark as its own was ended`, or that `WithEnv` found more than one process, means something other than an entry was taken for one.
