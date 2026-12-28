# Agent crew: setup and usage

Eight Claude Code agents, a ledger that holds all coordination state outside the repo, and a small CLI (`crew`) that ties them together. You work in two places: **GitHub**, where you review and merge, and **the lead**, which you talk to about everything else, at a terminal.

Everything lives in one private git repo of yours, your **crew home**, cloned to `~/crew`: the crew's code, your settings, and the ledger. It's a copy of the public crew repo, [isaacjwilliams/crew](https://github.com/isaacjwilliams/crew), and pulls new versions from it. Any machine with a clone can run the crew, one at a time.

```
          you ──── talk ────▶  lead  (a session in ~/crew/lead, for every project)
           │                    │  writes briefs, dispatches, routes feedback
           │                    │  └─ brief-reviewer pass on each brief
           │                    ▼
           │           ~/crew   (your crew home: crew, config, and the ledger; pushed to your private repo)
           │                    │  crew dispatch / crew followup
           │                    ▼
           │      implementer workers   (background sessions, one per task,
           │                    │         each in ~/agent-work/<project>/<task>)
           │                    │  ├─ tests that pin old behaviour first, a /simplify pass once checks pass
           │                    │  ├─ casual-observer pass before the PR (both off when pre_pr_review is no, unless the task is high risk)
           │                    │  ├─ evidence for each criterion, push branch, open draft PR
           │                    ▼  └─ automated review of the PR, fixes, a summary comment
           └── review/merge ── GitHub PRs
                                   ▲
       gardener (weekly timer) ────┘ reads merged commits → proposals in the ledger
       misses (with the gardener)    your comments on merged PRs → proposals in the ledger
       crew tick (every 3 minutes)   your PR comments → the worker; collaborators' → you;
                                     restacks, cleanups; a goal's ready tasks → workers
       goal lead (one per goal)      plans every item of a goal you started, without you
```

**How the lead talks to the right worker.** Every task file records its worker's session name, job ID, and session ID. "Address my comments on #42" becomes: find the task whose `pr` is #42, append your new comments to it as a review round, then resume *that* session in *that* worktree. The lead never has to remember anything. If the session no longer exists, a fresh worker picks up from the task file and the branch.

**What your collaborators see:** branches pushed under your `BRANCH_PREFIX` (a worker pushes after every commit, so a repo whose CI runs on every push runs it on those branches too), draft PRs, one comment per PR summing up its automated review, 👀 and 🚀 reactions to your own review comments, and (optionally) one-line replies to them, all under your GitHub account. Nothing else: no labels, no other comments, no files in the repo. `crew project add` only adds two lines to `.git/info/exclude`, which is local to your clone.

---

## 1. Requirements

- **Linux** on x86_64 or aarch64, or **macOS 13 Ventura or later** on Apple silicon or Intel (Claude Code needs 13; crew's own binary runs on 12). Linux is the reference; see [On a Mac](#on-a-mac) for what differs there.
- **Packages:** on CachyOS, `sudo pacman -S --needed git github-cli curl`; on a Mac, with [Homebrew](https://brew.sh), `brew install git gh` (macOS comes with curl). crew needs git 2.40 or later, which `crew doctor` checks. Any shell will do. If you use fish, crew installs tab completion for it.
- **systemd 254 or later, on Linux**, with a user manager crew can reach (`systemctl --user status` shows it), for the gardener and the misses agent, and for `crew status`'s summaries of background commands. Without it, `crew gardener` fails with systemd-run's reason, and the view shows the commands themselves.
- **No Go.** `crew` is one binary, which `~/crew/bin/crew` downloads from the release for your home's version the first time it runs, into `~/crew/bin/release/`.
- **Claude Code 2.1.354 or later**: run `claude update`. By Claude Code's changelog, an older `claude -p --json-schema` returns no structured output when `--agent` names an agent with a `tools` list. The observer and the reviewer have one, so their reviews would come back empty.
- **GitHub CLI signed in**: run `gh auth login`. Workers push and open PRs as you.
- **git credentials that work without a prompt**, for your crew home's remote and each project's: an ssh-agent that holds your key, or an HTTPS remote with a credential helper (`gh auth setup-git`). Over ssh, trust each remote's host key first, by connecting to it once (`ssh -T git@github.com` for GitHub). crew's `git` calls never stop to ask git's or ssh's questions (a password, a passphrase, a new host key): one that needs an answer fails at once, with git's own error (`terminal prompts disabled`) or ssh's (`Permission denied`, `Host key verification failed`). ssh keeps from asking in a window only from OpenSSH 8.4; with an older one, a call that asks waits out its time limit. So does a commit that gpg opens a window to sign.
- **CI on each project's pull requests**, GitHub Actions or another service, that runs the project's checks. When a stacked task's parent moves, crew rebases the task's branch and pushes it itself, running none of the project's checks first: CI is what checks the result, and red CI goes back to the worker (unless `MAX_CI_FIXES` is 0: see [red CI](#red-ci)). A project without CI isn't supported.
- **Codex** is optional: with it, automated review gets a second reviewer. See [Codex in automated review](#codex-in-automated-review).
- **A plan with auto mode** (Pro, Max, or Team) is recommended. The lead and workers use it by default, so they aren't stopped for every new shell command. See `WORKER_PERMISSION_MODE` and `LEAD_PERMISSION_MODE` below.

## 2. Install

### Your first machine

Everyone, you or a colleague, starts from the public repo and gets a private crew of their own. Clone it to `~/crew` and set it up:

```sh
git clone https://github.com/isaacjwilliams/crew ~/crew
~/crew/bin/crew setup
```

`crew setup` makes a private GitHub repo, `<you>/crew` (`--name` for another name, if you have a `crew` already), and turns the clone into yours: the private repo becomes `origin`, where your ledger is pushed, and the public one `upstream`, where new versions come from. Pushing to `upstream` is disabled, so your ledger can never reach the public repo. It writes your settings file, `config/crew.env`, from `templates/crew.env`, then runs `crew host up`, which puts this machine's files in place with `crew install` (below) and runs the crew here: it claims the lease and enables the timers. Before it enables them, it opens Claude Code in `~/agent-work`, where workers run, for you to trust that folder: accept the trust dialog, then type `/exit`. It does this once, and only when it has a terminal.

Then make sure `~/.local/bin` is on your `PATH` (`crew install` says what to add if it isn't), and run `lead`. The first time, it asks you to trust its own folder. Once it has answered your first message, it offers to add your first repo.

### Another machine of yours

Clone your private repo, not the public one: `git clone <your private repo> ~/crew`. Then:

- to have it run the crew, from now on: `~/crew/bin/crew host up --take`. Like `crew setup`, it has you trust `~/agent-work` on this machine first. Use this when the first machine is down. For a planned move, run `crew host down` on the old machine first, then `crew host up` (no `--take`) here. See [Which machine runs the crew](#which-machine-runs-the-crew);
- to only read it, the ledger and the lead's briefs, say: `~/crew/bin/crew install`. That installs the agents, the links and the fish completions and leaves the timers off, and `crew status` there shows what the other machine is doing.

### What `crew install` does

| Installed to | What |
|---|---|
| `~/.claude/agents/{lead,implementer,casual-observer,brief-reviewer,reviewer,gardener,misses,goal-lead}.md` | Agent profiles (user-level, so they're project-agnostic and not in any repo) |
| `~/.local/bin/crew`, `~/.local/bin/lead` | Links to the home's `bin/crew` and `bin/lead`, so the two commands are on your `PATH` |
| `~/.config/fish/completions/{crew,lead}.fish`, `~/.config/fish/completions/crew/` | Tab completion in fish, including task IDs |
| Linux: `~/.config/systemd/user/crew-gardener.{service,timer}`<br>Mac: `~/Library/LaunchAgents/crew-gardener.plist` | Weekly gardener and misses agent |
| Linux: `~/.config/systemd/user/crew-tick.{service,timer}`<br>Mac: `~/Library/LaunchAgents/crew-tick.plist` | `crew tick` every 3 minutes |

These are the crew's **services**: systemd user units on Linux, launchd jobs on a Mac. `crew install` leaves them off; `crew host up` turns them on for the machine that runs the crew, and `crew host down` turns them off again.

It also sets `env.CREW_HOME` in `~/.claude/settings.json`, so the agents' hooks find the home, and asks whether to load `CLAUDE.md` and `AGENTS.md` together (see section 4). For a home somewhere other than `~/crew`, it points the links and systemd units at it. launchd expands nothing, so on a Mac it always writes the home and your home directory into the jobs it installs.

To upgrade, run `crew upgrade` on the machine that runs the crew. It moves your home to the public repo's newest release: its newest `v<version>` tag, not whatever is on its main branch. It downloads that release's binary first, and if the release's binaries aren't up yet, it says so and changes nothing. It refuses a home with uncommitted changes to crew's own files or your settings. Uncommitted changes in the ledger, which a crew command leaves when it stops before its commit, don't stop it: it commits them first.

Then it shows the two versions and the workers and goal leads that are working now, and asks `Upgrade now? [y/N]`. Without a terminal (when a lead runs it, say) it can't ask, so it stops there: `crew upgrade --yes` goes ahead. `--yes` also answers yes to the new version's `crew install` questions. Once you say yes, it pauses every project (see [Pausing](#pausing)): sessions that are mid-turn get up to `WRAP_UP_SECONDS` (3 minutes) to note where they are, and are stopped after that. If one won't stop, the upgrade names it, lifts the pause and stops, with nothing merged. Then it merges the release into your home, installs it with the new version's `crew install`, brings your ledger to the new version's format with its `crew migrate`, lifts the pause, pushes, removes the old version's binary, and says which version you're on. A project you paused yourself stays paused. If a project is resumed or added during the wait, or an idle session starts working, it stops before merging and lifts the pause; run it again. If the install or the migration fails, the crew stays paused until `crew upgrade`, run again, finishes it; a release your home has already merged is installed without pausing anything. Workers and goal leads pick up the new version's instructions and settings on their own: the next time crew has something for one whose instructions or settings changed, it starts it fresh, and it carries on from its task or goal file; one whose didn't change keeps its conversation. A `lead` you have open tells you, on your next message, when it should be restarted to get them. Start a new `lead` then, not `lead -c`: a continued conversation keeps the instructions it started with, and isn't told so. Your ledger and settings are paths the public repo never has, so they never conflict. If an edit you made to crew's own files does, `crew upgrade` stops with the merge in progress and says how to finish or undo it; the crew stays paused until you do.

Some releases change how the ledger keeps a fact. `crew migrate` moves each project's ledger to the new format and commits it, and `crew upgrade` runs it for you. Until a project is migrated, crew refuses what rests on that fact rather than guess: `crew ready` refuses every draft, `crew status` says `run crew migrate` on each draft's row, `crew stats` and `crew costs` refuse, `crew feedback`, `crew send-back`, `crew review`, `crew ci-fix` and `crew catch-up` refuse, so new review rounds wait until it's migrated while `crew tick` goes on with its other steps, `crew ci-summary` refuses before it posts, so a worker answering red CI waits too, the misses run of `crew gardener` fails without moving on, and `crew doctor` names the project. `crew migrate` also puts each task in flight on the step its work was at, and the crew goes on from there with a fresh session. A task that was at work after its hand-over may have been on a note you or a lead sent it, which crew doesn't send again: `crew migrate` names each such task. Send any note that came since the hand-over again with `crew followup`. Its Log has those `crew followup` sent, but not one sent with SendMessage or typed in its session. A task whose old session is running but hasn't told crew its ID stops `crew migrate`, which says so: stop that session in `claude agents`, or wait a moment, then run it again. A task whose old session is still in the middle of a turn waits until that ends, or until you stop it in `claude agents`; `drive.log` says so. An upgrade from a release before 0.29.0 is the exception to `crew upgrade` running it: that version's `crew upgrade` doesn't run `crew migrate`, so run it once yourself afterwards. When `crew migrate` finds a review round in a task file that it can't read or record, a heading typed by hand say, it names the file and the round, and records every other task's rounds; that project stays unmigrated until you fix the file and run `crew migrate` again. When an upgrade ran it, the crew stays paused, as it does whenever the migration fails: fix the file, then run `crew upgrade` again.

**Releases** are made in the public repo. Pushing a tag `v<version>` that matches its `VERSION` file runs a GitHub Actions workflow. It waits for the tests that every pull request gets (the Go ones on macOS too) to pass on the tagged commit: it reuses the run that pushing that commit to `main` started, and runs them itself only when there's no such run. One failure doesn't count: a macOS job that never got a runner, which ran no tests. The release goes on without it and says so in a warning. A macOS job that ran and failed counts, even if a rerun then gets no runner, as does any Linux job that failed or got no runner. If the run didn't pass, the release fails, naming it: rerun the run's failed jobs, then the release's. Once they've passed, it builds the binaries for Linux and macOS and publishes them as that tag's release, titled `crew <version>`, with the tag's message as the release notes. The tag must be annotated (`git tag -a`); the workflow refuses a lightweight one. A private home that pushes a tag builds nothing. If you run a fork of crew for others, change the release URL in `bin/crew` to your fork's.

Re-running `crew install` on its own is safe, and it's how changes to the agents, links, completions and services reach a machine.

- Files that changed are replaced; files the home no longer ships are removed.
- Anything replaced or removed is backed up to `~/.local/share/agent-crew/backups/<timestamp>/`.
- It changes nothing tracked in the home: your config, tasks and proposals stay as they are. It does write the lead's per-machine settings, `lead/.claude/settings.local.json`, which git ignores.
- `crew doctor` shows the home's version (its `VERSION` file), and checks that the binary in use is that version.

Options:

| Option | Effect |
|---|---|
| `--yes` | Non-interactive |
| `--no-fish`, `--no-services` | Skip those parts: the fish completions, or the crew's services (systemd units, or launchd jobs on a Mac) |
| `--skip-agents-md-setting` | Don't ask about loading `AGENTS.md` |

`crew` and `lead` are found through `~/.local/bin`, so it has to be on your `PATH`. If it isn't, install and `crew doctor` say what to add to your shell's startup file: `fish_add_path ~/.local/bin` in fish, or `export PATH="$HOME/.local/bin:$PATH"` in bash or zsh.

### On a Mac

The crew runs the same way on a Mac, with these differences. [MAC-CHECKS.md](MAC-CHECKS.md) says what to check the first time you run it on one.

- **The services are launchd jobs** (LaunchAgents), not systemd units: `crew-tick` and `crew-gardener`, in `~/Library/LaunchAgents/`. `launchctl print gui/$(id -u)/crew-tick` shows one. They write their output to `~/crew/logs/crew-tick.log` and `crew-gardener.log`.
- **They run only while you're logged in, and not while the Mac sleeps.** macOS has no `enable-linger`. Ticks missed during sleep become one when it wakes, and a gardener run missed then happens on waking.
- **A job's `PATH`** lists the usual places for crew's tools: the home's `bin`, `~/.local/bin`, mise's shims, Homebrew's (`/opt/homebrew/bin`, `/usr/local/bin`) and the system's. launchd has no drop-ins like `systemctl --user edit`, and `crew install` replaces an installed plist, so to add a directory, edit the job's plist in your home (`~/crew/launchd/crew-tick.plist`, say), commit it, and run `crew install`. `crew upgrade` merges your edit like any other; if a release changes the same line, it stops on the conflict for you to resolve.
- **The machine's name** is its Local hostname (System Settings → General → Sharing), which doesn't change with the network.
- **A path in another letter case** (`~/Crew/projects/…` for `~/crew`) names the same file on a Mac's usual disk, but the write guard compares paths as written, so it blocks an agent's edit to the ledger spelled that way. It never allows an edit it should block.

### Which machine runs the crew

One machine runs the crew at a time: it dispatches workers, runs the timers, and pushes the ledger to your private repo as it changes. Other machines with a clone of the home can read it (`crew status`) but change nothing.

```sh
crew host               # which machine runs the crew, since when, and this machine's name
crew host up            # run it here: crew install, claim the lease, clone missing projects, enable the timers
crew host up --take     # take it over from another machine, say one that's down
crew host down          # hand over: stop the crew here and release the lease
```

`crew host down` refuses while a worker's branch has commits it hasn't pushed, so nothing is left behind; `--force` hands over anyway. If a worker's call won't stop, it names the task and keeps the lease, with the services off: run it again, or `crew host up` to go on here. A machine whose lease was taken stops at its next `crew tick`: it stops its workers, turns its timers off, and keeps anything origin didn't get on a branch `lost/<host>-<time>` in the home. The machine's name is `CREW_HOST`, or when that isn't set, `hostname -s` on Linux and `scutil --get LocalHostName` on a Mac (the Local hostname in System Settings → General → Sharing, which doesn't change with the network).

## 3. First-time configuration

1. **Edit your settings file**, `~/crew/config/crew.env`, which `crew setup` made from `templates/crew.env`, then commit and push it (`git -C ~/crew commit -am "My settings" && git -C ~/crew push`). Anything you set there overrides `config/defaults.env`, which lists every setting with its default; leave that file as it is. Worth a look:
   - `BRANCH_PREFIX` (default `agent/`): change it, to `isaac/` say, if you want your own prefix on the branches that land on the shared remote.
   - Check `MAX_WORKERS` (concurrent sessions) and `GOAL_MAX_IN_FLIGHT` (how many of a goal's tasks may be dispatched but unmerged at once, open PRs included). A goal can set its own; see [Goals](#goals). Start low; raise them once the loop feels trustworthy.
   - If the app needs untracked files like `.env.local` to run tests, list them in `WORKTREE_COPY`.
2. **Trust two folders once.** Background sessions check workspace trust before starting, and so does the lead. `crew host up` (which `crew setup` runs) has you trust `~/agent-work`, and the first `lead` asks you to trust its own folder. If setup ran without a terminal, `crew doctor` flags `~/agent-work`; trust it yourself:
   ```sh
   cd ~/agent-work && claude     # accept, then /exit
   ```
3. **Register your repo.** Ask the lead to add it, as the first `lead` offers to, or do it yourself:
   ```sh
   cd ~/code/webapp
   crew project add
   crew doctor
   ```
   `crew project add` records the repo's remote and default branch in `~/crew/projects/<owner>-<repo>/project.env`, where any setting can be overridden for that project. Your clone's path goes in `local.env` beside it, which isn't committed: each machine has its own clone. `crew doctor` checks versions, `gh` auth, agent files, the `crew` and `lead` links, trust, the AGENTS.md setting, that each enabled service can find the tools `crew` needs, and that each project's ledger is in this crew's format.

   `crew doctor --with-agents` also checks what crew relies on Claude Code for, such as resuming a session, running hooks and skills, and leaving nothing running. It runs about two dozen checks at once, each in a short call or two to Claude Code on Haiku, in a scratch folder it removes, and prints a line for each. That costs a few cents at list prices, usually takes about half a minute, and is done with them within 2 minutes: a check that hangs fails as timed out. With a check that hangs, a run takes close to 2 minutes, about as long as the lead's Bash tool waits for a command by default, so run it from a terminal. Any check that fails makes `crew doctor` fail, and its line says why; offline, or at your usage limit, they all fail with nothing wrong. Plain `crew doctor`, which `crew host up` runs, makes no call: it ends with a reminder to run them until they've all passed on the versions of Claude Code and crew installed now, so it comes back after you upgrade either. Once they have, crew keeps those versions in `~/.local/share/agent-crew/claude-checks-passed`. Claude Code keeps each call's transcript under `~/.claude/projects`, in folders with `crew-call` in their names, which you can delete.
4. **If the repo uses [Worktrunk](https://worktrunk.dev)** for per-worktree setup (databases, services, dependency installs), see [Repos that use Worktrunk](#repos-that-use-worktrunk) below.
5. **Optional:** add branch protection on the default branch, if the repo's owner allows it. The agents are told never to merge or push there, but branch protection is the only thing that makes it impossible (see section 8).

### Repos that use Worktrunk

By default `crew dispatch` creates task worktrees with plain `git worktree add`, which runs none of the repo's Worktrunk hooks. To have it use `wt` instead:

1. Add this to `~/crew/projects/<owner>-<repo>/project.env`:
   ```bash
   WORKTREE_TOOL="worktrunk"
   ```
   `crew dispatch` then runs `wt switch --create`, so the repo's `pre-start` hooks run before the worker starts. `crew cleanup` runs `wt remove`, so its `pre-remove` hooks tear the resources down. Worktrees still live in `~/agent-work/<project>/<task>`, and `wt list` and `wt switch <branch>` work on them as usual.
2. **Approve the hooks once**, from the repo: `wt config approvals add`. `crew` never approves hooks for you. If a hook is new or has changed since you approved it, `crew dispatch` stops with a message and starts no worker.
3. **Put setup that the worker needs in `pre-start` hooks**, not `post-start`. `post-start` hooks run in the background, so the worker could start before they finish.

Hook output goes to `~/crew/logs/worktree-<project>-<task>.log`, not your terminal. Setup hooks can take minutes, and `crew dispatch` waits for them. The lead knows to allow for that, and `crew` doesn't hold the ledger lock meanwhile, so running workers aren't blocked. The gardener's checkout always uses plain git; it only reads code.

### Worker settings for one project

To give one project's workers extra settings, such as `allow` rules for its test runner or `env` variables, put them in `~/crew/projects/<owner>-<repo>/worker-settings.json`. For example:

```json
{
  "permissions": {
    "allow": ["Bash(bin/rspec *)", "Bash(bin/rails *)"]
  }
}
```

`crew` adds this file to `config/worker-settings.json` for that project's workers. It can only add: lists are appended and new keys added, but it can't change a value the shipped file sets or remove a `deny` rule. It can't change `CREW_PROJECT` or `CREW_HOME` in `env` either: crew sets those for every worker.

### MCP servers for one project

An MCP server you need for one project, such as its tracker, goes in `~/crew/projects/<owner>-<repo>/mcp.json`, not in your user settings or the repo's `.mcp.json`. That project's workers, goal leads and project lead get it, and so does a lead for every project; no session for another project does. The file is shaped like a `.mcp.json`. For Trello's own server:

```json
{"mcpServers": {"trello": {"type": "http", "url": "https://mcp.trello.com/v1"}}}
```

- **Sign in once.** A server like Trello's signs in with OAuth. Start `lead --project <project>`, run `/mcp`, and sign in to it there. Claude Code keeps the login, and the project's background workers use it.
- **Keys stay out of the file.** A local server that takes an API key gets it from a setting: put the key in the project's `local.env` (`TRELLO_TOKEN="…"`, never committed) and write `${TRELLO_TOKEN}` where it goes in `mcp.json`. Any of the project's settings works, but only the `${NAME}` form, and only crew's settings files, not your shell's environment. Put the value itself in `local.env`: a `$VAR` there would come from the environment of whatever runs crew, which differs between the timer and your shell.
- **crew writes what sessions load.** From `mcp.json`, crew writes `mcp.local.json` beside it, with the values filled in, and `~/crew/lead/.mcp.json` with every project's servers. Both are git-ignored, readable only by you, and rewritten each time, so don't edit them. Each server is named `<project>_<server>`, so its tools are `mcp__<project>_trello__…`; use that name in permission rules and in the project's `AGENTS.md`.
- **Edits take effect** at the next `crew tick` (within minutes, with the timer on), the next `lead`, or now with `crew mcp sync`, which also reports a problem such as an unset `${NAME}`. A running session keeps what it started with; the next driver crew starts for a task gives its calls the rewritten file.
- **Only you edit it.** Every lead starts these servers without asking you, so `crew-guard` stops every agent, the lead included, from editing `mcp.json` or `mcp.local.json`. An agent that thinks a server should change asks you.
- **A broken `mcp.json`** stops the project's dispatches, with an error naming the file and the setting, until you fix it. Other projects carry on, and `crew doctor` reports it.

### What crew's sessions load of yours

Without a word from crew, a lead, goal lead or worker would load everything your own sessions load. Every plugin, skill, MCP server and connector takes room in each request it makes, mostly for tools the role never calls. So the sessions crew starts, from `lead`, `crew dispatch` and the rest, go without the parts of your setup that their role doesn't use:

- the plugins your `~/.claude/settings.json` enables;
- your skills in `~/.claude/skills`, your command files in `~/.claude/commands`, and the skills synced from claude.ai;
- the skills Claude Code ships that the role doesn't use (workers keep `simplify` and `security-review`, leads keep the artifact skills);
- your user-scope MCP servers (in `~/.claude.json`);
- your claude.ai connectors;
- the Artifact tool, for goal leads and workers. Leads keep it.

What a session gets from crew or from the repo stays: crew's own skills and agents, the repo's agents, skills, plugins and servers, and the project's `mcp.json` servers. Claude Code turns things off by name, so anything of yours that shares a name with one of these stays too. crew turns things off only in the settings it starts each session with, so nothing under `~/.claude` changes and your own sessions load what they always did. That includes a `claude` you start in `~/crew/lead` yourself: it loads all of your setup.

To keep something of yours for one project's sessions, name it in `KEEP_LOADED` in `~/crew/projects/<owner>-<repo>/project.env`: a plugin by its id or name, a skill or a server by its name, or `claude.ai` for all the connectors (crew can't turn them off one by one). For a project whose workers test payments in a browser:

```sh
KEEP_LOADED="stripe@claude-plugins-official chrome-devtools"
```

Its workers and goal leads keep them, and so does its project lead and a lead for every project. A session that's running keeps what it started with. When you edit the list, the next time crew sends a worker or goal lead something it starts a fresh session, and a lead tells you to start a new one. A change to your own setup starts nothing fresh: a skill you install may stay on in a session that's already running, and is off in the next one crew starts. In the same way, when crew, the project or its repo gains a skill, plugin or server that shares a name with one of yours, a session that's already running may keep it off. The next one crew starts has it.

## 4. AGENTS.md: how project conventions reach every agent

You don't have to wire anything. Claude Code 2.1.277 and later reads `AGENTS.md` automatically, and every crew agent but the lead runs inside the repo or one of its worktrees:

| Agent | Where it runs, so where AGENTS.md comes from |
|---|---|
| lead | `~/crew/lead`, outside every repo: it reads `AGENTS.md` itself, in its `crew checkout` copy |
| brief reviewer | a subagent of the lead: it reads `AGENTS.md` at the task's base through `git -C` |
| workers | their worktree, which contains the committed `AGENTS.md` |
| casual observer | as a subagent, which loads the same project instructions |
| gardener | a detached checkout of the default branch |

Subdirectory `AGENTS.md` files load when an agent reads files there.

The catch is **precedence**. By default Claude reads `AGENTS.md` only when there is no `CLAUDE.md`, `.claude/CLAUDE.md`, or `CLAUDE.local.md` in the working directory or above it. If the repo has both files, only `CLAUDE.md` loads. `crew install` offers to switch this to `claude-md-and-agents-md`, which loads both. You can also change it in any session with `/config` → **Project instructions**. It's stored in `~/.claude/settings.json` under `pluginConfigs."agents-md@builtin"`.

Two details:
- Creating a `CLAUDE.local.md` in the repo also stops `AGENTS.md` from loading under the default setting.
- To confirm what loaded, run `/memory` in a lead session and look for the `AGENTS.md` path.

**Crew is a coding standard of its own.** Its agents bring their own rules for how to work: a PR meets one objective with nothing else in the diff, tests sit at the narrowest layer, the claims in a PR's description are checked against the code, and automated review reads the diff before you do, unless you've turned it off. If you don't like that standard, don't use crew.

**Your files add your taste on top. Put it in your user-level files, not the shared AGENTS.md.** `~/.claude/CLAUDE.md` and `~/.claude/rules/*.md` load alongside `AGENTS.md` in every project and every agent. Use them for the conventions you distil from your review comments ("prefer X over Y", "new data fetching goes through Z"), which you'd otherwise repeat on every PR. Crew works without them. Where one of them gives an order against crew's process ("squash your commits before pushing", say), a worker follows crew's.

**Facts about one project that aren't conventions go in its project memory.** That's settled decisions that outlive the task that made them ("dashboard columns are unlimited") and private working facts your collaborators shouldn't see ("PR screenshots go in Dropbox"). It lives in the ledger, in `~/crew/projects/<project>/memory.md`, and every crew agent working on the project loads all of it when its session starts, except the casual observer, which is meant to know little. Agents suggest facts with `crew remember`; you approve them. The lead raises each suggestion with you and, if you keep it, moves it into `memory.md`, then settles it with `crew keep`, or with `crew decline` and your reason if you don't. `crew status` counts the ones waiting. To add a fact yourself, tell the lead "remember that …". `crew memory` prints a project's memory, and `crew show memory-suggestions` every suggestion, with whether it was kept or declined and why. Where it disagrees with the code, the code wins, and the agent suggests a correction. Claude Code's own auto memory ranks below both.

## 5. Daily use

### Start work: talk to the lead

```sh
lead            # new session; waits for you
lead "<request>" # the same, starting on your request
lead --project isaac-webapp   # a lead for one project, from any directory
lead -c         # continue the most recent lead conversation
lead -r         # pick an earlier conversation to continue
```

**One project or all of them.** Run `lead` in a project's repo, or name the project with `--project`, and the lead works on that project: `crew status`, `crew list`, `crew proposals` and new tasks are that project's, and a task number like 7 means that project's task 7. A status report still mentions what is open in the other projects, in a line each. To reach another project's task or goal, give `crew set`, `crew log`, `crew goal note` or `crew reply` its `--project P`. Run `lead` anywhere else, or with `--project all`, and it covers every project you've registered; say which one you mean when more than one could fit, and the lead asks otherwise. `lead` passes the choice to the session as `CREW_PROJECT`, which `crew` reads; give `lead -c` the same `--project` as the conversation you continue.

The lead runs in `~/crew/lead`, whose settings make the session the lead, so `cd ~/crew/lead && claude` is a lead too, for every project. It reads each project's code in its own copy, `~/agent-work/<project>/_lead`, which `crew checkout` keeps on the default branch, and reads the project's `AGENTS.md` there itself, since it isn't loaded for a session outside the repo. For the same reason it doesn't get a repo's own MCP servers (`.mcp.json`); that repo's workers do. It also gets the servers each project declares for crew in its `mcp.json` (see [MCP servers for one project](#mcp-servers-for-one-project)): a lead for one project only that project's, and a lead for every project all of them.

**One conversation or many.** The lead keeps nothing important in its conversation. It opens a draft task as soon as you agree on a goal and writes each decision into it as you agree it, so any lead session can pick up where another left off ("let's continue 007"). Keep one long conversation if you like: Claude Code compacts it when it fills up, and after a compaction the lead rereads the task files rather than trusting its summary. Start a fresh `lead` when:

- you've just run `crew install`. A continued conversation keeps the instructions it started with until it's next compacted, so it won't know about changes to `lead.md`;
- `lead -c` opens the wrong conversation. It takes the most recent one in `~/crew/lead`. Use `lead -r` to choose.

A lead session is named `lead`, or `lead-<project>` for one project. If one is already running, Claude Code gives the new one a variant of that name.

**Several at once.** At your desk, run a lead per thread of work, each in its own terminal tab: one investigating a bug while another shapes a brief and a third settles brief-review findings. They share the ledger, so each sees what the others recorded. Each lead rereads a task file before changing it, and leaves alone a draft you haven't named in its conversation, since another lead may be shaping it. `MAX_WORKERS` counts across every lead and project, so raise it in `config/crew.env` if it holds back work you're ready to review.

A typical exchange:

> **you:** Saved searches should remember the filter panel state.
> **lead:** *(greps and reads the search module)* Filters live in `FilterPanel` local state and never reach `SearchQuery`, which saved searches store as JSON. Objective: a saved search reopens with the filters it was saved with. Gates: one saved with filters set reopens with exactly those; one saved before the change still opens. One question: should those older ones open with the panel cleared or with defaults?
> **you:** Defaults. Go.
> **lead:** Brief written as `007-saved-search-filters` and dispatched as worker `3f9c21aa`. It'll appear in agent view with a PR link once the draft is up.

The lead writes the brief in `~/crew/projects/<project>/tasks/007-saved-search-filters.md`. You can read or edit it any time; it's what the worker works from.

For anything bigger than this example, the lead shows you a summary before you say go. Its Goal quotes how you described the problem, then states the objective: one outcome a single task can reach. Then come the gates that will show it's met, the facts a worker would most likely miss, and an estimate of the PR's size. It also says the simplest design that would pass all the gates together and about how big that is, so you see what they cost before you approve them. A gate measures the outcome ("p95 under 50ms"), never a way to it ("results are cached"). Each gate says what to observe to check it, never what new test to write: the worker chooses its tests from your project's testing rules and its reviewers. The brief says nothing about how to build it: that's the worker's call, held to your project's rules (`AGENTS.md`, your `~/.claude/CLAUDE.md`) and checked by automated review before you see the PR. While you read it, the brief-reviewer agent reads the brief cold, with the code but without the conversation. It checks that the objective is still your problem, not a design an earlier attempt chose. It checks that each gate measures it, that no gate keeps part of the problem in place, and that a wrong result couldn't pass them all. It also says what design the gates together leave, and what facts or traps a worker would need. It never proposes a design: when it finds a cheap wrong way to pass, its remedy is a sharper measure, not a gate on the method. When it finishes, the lead tells you what it raised and how each point was settled. If you say go before then, the lead dispatches once the review is in, unless it raises something for you to decide. The lead splits a task past `MAX_PR_LINES`, or one holding two concerns, into smaller tasks before it shows you the summary, and the brief reviewer checks the estimate against the code: a task it finds too big comes back as a finding with a proposed split. The worker checks the real size again before it opens a PR. Check the objective and its gates hardest: they're what the worker builds to. Since the design is the worker's, it judges review findings about the design like any other: it fixes the ones that are right, asks you about one whose fix would break a gate, go out of scope or go against a project rule, and lists the ones it declines, each with its reason, which the lead passes on with the PR.

### Rewriting briefs that still have a plan

Briefs once said how to build the change, under Structure, Plan and Constraints and conventions. Now they don't, so `crew ready` refuses a brief with anything under those sections, and `crew dispatch` refuses a task that was marked ready with one, whether you or `crew tick` runs it. A spike keeps its Plan. To bring your unfinished briefs over, start a new `lead` (not `lead -c`, which keeps the old instructions) and send it this:

> Briefs now set an objective and the gates that show it's met, and leave the design to the worker. Rewrite every unfinished brief that still says how, so `crew ready` takes it again:
>
> 1. Find them: every task in every project that is draft or ready, isn't a spike, and has anything under `## Structure`, `## Plan` or `## Constraints and conventions`.
> 2. Set each ready one back to draft first (`crew set <task> status draft`), so nothing dispatches it half rewritten.
> 3. Rewrite each to the brief standard in your `lead.md`. Check the old brief's facts against the code as it is now: some will have moved on. Keep the Goal's quote, and restate the objective under it. Turn what each old section was for into a gate under Acceptance criteria (something that must hold, such as "started runs never move"), a fact under Context (where code lives, a trap, a decision of mine) or a line under Out of scope (something not to touch). Drop what only said how: the structure, the steps, names for new code, conventions the project's rules already state. Rewrite any acceptance criterion that only one design could pass as what that design was for. Move the size estimate from Structure's `Size:` line to a `## Size` section after Acceptance criteria, as `About <n> lines: <areas>`. Then delete the Structure, Plan and Constraints and conventions sections, headings and all: the template keeps a Plan heading only for spikes. If `crew ready` would still want something, a risk tier say, propose it.
> 4. Show me each brief's before and after: the old sections beside the new objective, gates, facts and size. Mark nothing ready until I've said go for it, then run `crew ready` on each one I approve.

### Watch the workers

```sh
claude agents   # agent view
```

Each worker is a row named `crew-<project>-<task>`. You'll see:

- live state;
- **Needs input** when a worker has a question or a permission prompt;
- a `#123` link once its PR exists.

Keys: `Space` peeks and lets you reply without leaving the list, `Enter` attaches, `←` detaches. Talking to a worker directly here is fine: it records what you decide or ask for with `crew decide`, so the lead sees it too.

From any terminal, `crew attach '#123'` opens crew's view of a task's calls as they run. Steer the task with the view's keys, or with these commands:

```sh
crew followup '#123' --note "Mind the locale."   # the worker's call takes the note in as it runs, or its next call does
crew followup '#123' --now --note "Tests first." # stops the worker's call, and runs its step again with the note
crew stop '#123'                                 # stops the call, with everything it started, and holds the task
crew release '#123' "Go on with the API."        # has a stopped task go on at once; the note is optional
```

A note sent while another agent's call runs, a reviewer's say, waits for the worker's next call, with `--now` too. On a stopped task, `--now` also has the task go on.

### Let `crew tick` keep things moving

`crew tick` does everything that needs no decision from you, across all your projects, or one with `crew tick --project P`:

- syncs PR states from GitHub;
- records your new review comments as a round and resumes the task's worker with it as soon as the worker is free: not mid-turn, and not holding a prompt open. A worker that ended its turn on a question for you is free; your answer is what it's waiting for. A worker idle for over an hour with 100k tokens of context or more is replaced by a fresh one instead, which costs less than resuming it: its prompt cache has expired, so a resume would pay to cache that whole context again. The task's Log says so, with how long it was idle and how big its context was;
- records collaborators' comments under the task's Open questions, for you;
- marks a task `needs-input` once its worker is idle and an Open question waits on you;
- nudges a worker whose turn ended while its task still says it's being worked on, with no question asked, once its transcript has been quiet for 8 minutes: it resumes the worker once to carry on. A worker waiting on background work it started, a command such as a long test run or a background subagent, isn't nudged however long it runs: `crew status` shows it as `idle, 1 bg task` (or however many run) and names each in its notes, so you can judge the wait yourself. A subagent counts until the notice that it finished reaches the worker, and the 8 minutes run from that notice. If the worker stalls again with no new commit and no change of status, or its worktree isn't on this machine, the tick asks the lead under the task's Open questions instead. `crew nudge TASK` does the same by hand. Once the worker moves on after such a question (a new commit, a change of status, or a `crew followup` to it, which is your answer), the next tick checks the question off, with what settled it, and a task waiting only on it goes back to the status it had before `needs-input`; `crew settle TASK` does that by hand;
- restacks stacked tasks whose parent moved or merged, bottom-up, never sending the same restack twice, and points a PR at its task's base when it targets another branch: by itself when there's nothing to rebase, trying again each tick while GitHub refuses, and otherwise in the restack. crew rebases and pushes a restack itself, with no session, so the task keeps its worker. Only a restack that needs judgment (the rebase conflicts or would drop a merge commit's change, or the worktree holds uncommitted changes or is off its branch) runs in a session of its own on Sonnet: it costs far less than resuming the worker's long conversation. When the branch here and on GitHub disagree, the restack waits for you to bring the two together, and the task's `drive.log` says so;
- cleans up merged tasks and done spikes;
- for a task whose records give it a step, starts its driver when it has something to do, and leaves the resuming, nudging and restacking above to it. The driver (`crew drive TASK`) runs the task's calls to Claude one at a time, and carries on after the tick has ended. What it did, and why it stopped, is in `~/crew/runs/<project>/<task>/drive.log`. When a task waiting on you can't move to its base by itself, because its parent was abandoned, say, the tick says why. No command gives a task its first step yet, so for now no task has one;
- gives a fresh worker to a task in progress that moved here from another machine, since its old session stayed there;
- for a goal you started (below): dispatches its ready tasks as the caps allow, passes its goal lead your notes, its workers' questions and its spikes' reports, and closes the goal once every task is finished (merged, done or abandoned).

A tick has 30 minutes. One still running then is stopped with its steps, says which, and exits 1, and the next tick starts on time. A tick also fails when its sync can't sync a whole project, one with no clone on this machine or whose fetch fails: it does the rest of its work, then exits 1, naming each project and why. One task whose PR it can't read, or whose merge it can't record, fails nothing: it warns, and the next tick tries again. `crew status` says when the timer's tick is failing (see [Check status](#check-status)). It starts a model session only when it resumes a worker or a goal lead. `crew host up` turns its timer on, on the machine that runs the crew. On Linux, to keep the timers running while you're logged out, and to read what a tick did:

```sh
loginctl enable-linger $USER     # once per machine
journalctl --user -u crew-tick   # one line per thing it did
```

On a Mac the jobs run only while you're logged in (see [On a Mac](#on-a-mac)), and a tick's lines go to its log: `tail -f ~/crew/logs/crew-tick.log`.

The lead runs `crew tick` whenever you ask how things are going, not when it starts. So without the timer, review rounds and restacks go out only when you ask for status or run `crew tick` yourself.

Whatever a tick does, and whatever it holds back, it says so with a line: a round waiting for a busy worker, a restack waiting for the one below it, a dispatch held by a cap or a dependency, a paused project's work. Your lead hears those lines with your next message, along with what workers did meanwhile (a PR handed over to you, a question for you), so it knows what crew did since you last spoke without running `crew tick` or being asked. It hears each line once, and something held back once until the reason changes. A new session starts with what happens from then on. A lead for one project hears only that project; a lead for every project (a plain `lead`) hears every project, with each line's project before it. The lines stay on the machine that runs the crew for 30 days, in `~/crew/news/`: a file a day, and `held-back`.

### Hand the crew a goal

For a batch of work you'd rather not plan item by item (a list, or a column on your tracker), give the lead a goal:

> **you:** Work through the Season column on the board. Leave anything about payments alone.
> **lead:** *(writes the goal file, quoting you)* Goal `001-season-column`: every card in Season, nothing touching payments. Start it?
> **you:** Go.

The lead runs `crew goal new` and `crew goal start`. A **goal lead** then does the lead's intake for every item on its own, in a background session named `crew-<project>-goal-<goal>`: a brief to the usual standard, a brief review, the findings settled, and `crew ready`. `crew tick` dispatches the ready tasks as `MAX_WORKERS` and the goal's `max_in_flight` allow. You see the work as PRs, and review them as usual.

- **How far a goal runs ahead of you** is its `max_in_flight`: how many of its tasks may be dispatched and unmerged at once, each task of a stack included. Once it's reached, the goal's other ready tasks wait until one merges, so a goal that took a wrong turn has only a few PRs to undo. It's `GOAL_MAX_IN_FLIGHT` (3) unless you give the goal its own, when you start it ("at most 2 at a time") or later with `crew goal cap GOAL N`.
- **Putting a task next** ("do the standings card next") is its `priority`, a whole number: higher goes first, and a task without one is 0. Ask the lead, which runs `crew set TASK priority N` with N above the other ready tasks'. `crew tick` dispatches the ready tasks of every running goal, and those whose go-ahead is met, highest priority first, then by project and ID, so the next free worker goes to the task you put next. It doesn't get round a cap or a dependency: while its goal is at `max_in_flight`, or it waits on another task, the tasks after it go ahead. `crew status` shows the priority of a ready task that `crew tick` dispatches (a goal's, or one with a go-ahead) beside it when it isn't 0, and lists a running goal's ready tasks in the order they'll go.

- **Parked items** are the decisions the goal lead leaves to you: anything irreversible (a migration, a public API change, a new dependency), anything outside the goal as you wrote it, an unclear item, or a brief-review finding it can't settle. Each stays a draft task with its question, which the goal lead asks with `crew ask`, and the rest of the goal carries on. The lead tells you about them; your answer goes back with `crew goal note`.
- **Workers' questions** go to the goal lead first. Ones it shouldn't answer reach you through the lead, like any worker question.
- **What the gates cost.** Nobody approves a goal's briefs, so with each of its PRs the lead tells you the simplest design that would pass its gates, as the goal lead judged it, and its size. The worker's brief doesn't carry it.
- **Telling the goal lead something** ("pick up the cards added since", "use the new layout") is `crew goal note GOAL "…"`, usually through the lead. It reopens a finished goal too.
- **Stopping a goal** is `crew goal abandon GOAL`. Its tasks stay as they are.
- The items come from where your Goal says. For a tracker, the goal lead reads it with the tools its session has (your connectors, the repo's MCP servers, or the project's own `mcp.json` servers) and changes nothing there. How to reach a project's tracker belongs in that repo's `AGENTS.md` or in the goal itself.

`crew status` lists each goal with its tasks under it, grouped by where they stand:

```
  task                                   status   worker           PR     model   effort  notes
  goal 002-do-next-column                running  idle                                    4 of 37 task(s) merged, 3/3 in flight: full
    in flight
      146-passthrough-run-sources        pr-open                   #2303                  can merge  with you, 3h
      147-remove-course-leader-board     pr-open                   #2305                  can merge  with you, 1d
      149-historical-stage-topology      working  call running 6m  #2309  sonnet          reviewing, review 1, 40m
    next, in dispatch order
      1  174-authorize-cable-channel     ready                                            priority 2
      2  164-course-standings-export     ready                                            priority 1
      3  150-todo-doc-triage             ready
      4  151-recaptcha-assessment        ready
      5  153-drop-stale-replica          ready
      … (5 more)
    waiting on other tasks
         158-division-results            ready                                            priority 2  after 146
         160-retire-course-leader-board  ready                                            after 11 tasks
        └ 165-remove-leader-board-css    ready
    parked
         154-final-invoice-on-cancel     draft                                            1 open question(s)
```

Each task and goal sits in a row under the headings: its ID, then its status, its worker's call (its lead's state, on a goal's row), its PR, the model and effort it runs its worker on, and its notes. Each column is as wide as its widest value. `next` is the order `crew tick` will dispatch them in: the first 5, and any later one with a question for you in its stack, or that a task in another project waits on. A goal that isn't running yet lists them under `ready`, unnumbered. `waiting on other tasks` lists them in the order they can run: each after the tasks it waits for, and otherwise in dispatch order. A task waiting on others names the ones it waits for next (`after 146, 149`, or `after 11 tasks`). It leaves out one that another of those, or the task it's stacked on, waits for too: a task waiting on 170 and 242, where 242 waits on 170, says `after 242`. An abandoned one is always named, since it will never merge. `parked` lists the drafts with a question for you, and `planning` the ones the goal lead is still working on. `full` on a goal's line means it's at its `max_in_flight`: its other ready tasks wait until enough of its tasks merge or are abandoned to bring it under. The `workers running` line says `full` when no project has a worker slot free, and each project without one says `workers full` on its own line, with its own limit. A cap set to something that isn't a whole number shows as `?`, with what's wrong on the project's or goal's line, or on the rows of a done or abandoned goal's ready tasks. The goal file, `projects/<project>/goals/NNN-<slug>.md`, records your words, the goal lead's list of items and their tasks, and your notes.

### Check status

Ask the lead "what's going on?", or from a shell:

```sh
crew status        # the project whose repo you're in, or all of them elsewhere (--project P, --all)
crew tick          # sync with GitHub and do whatever needs no decision (see below)
```

On the machine that runs the crew, status also says when the tick that the service runs isn't working, from what systemd or launchd says of it. `tick stopped` means the service is off here even though this machine holds the lease and its units are installed: the timer isn't active, after a `systemctl --user stop crew-tick.timer`, say, or launchd hasn't loaded the job. `crew host up` turns it back on. `tick failing` means its last run failed, with why: what the tick said as it failed, or how it ended (`exit status 1`, `signal: killed`, `systemd stopped it at its time limit`). On Linux it also says when that run ended: `tick failing: its last run failed 3m ago: couldn't sync p: git fetch failed`. A Mac says how the run ended, but not when or why: launchd doesn't keep either. While the runs succeed, or one is under way, it says nothing. It says nothing where the service is off on purpose: on a machine that doesn't run the crew, or one whose tick units aren't installed (`crew install --no-services`). Nor does it say anything of a tick you run yourself, which the service doesn't run. When the service manager doesn't answer, status says `couldn't read the tick` and goes on without it, still within 5 seconds.

A dispatched task's notes say which step it's in and how long it's been there: `implementing, 2h`, `reviewing, review 1, 40m`, `with you, 3h` once its PR is yours to review, or `stopped by you, 5m`. Its `worker` column says what the call it's making is up to:

- `call running 6m`: its worker is at work, and has been for that long. These are what `workers running` counts against `MAX_WORKERS`.
- `idle, 1 bg task`: its worker ended its turn, and the call waits on what it left running, which the notes name. It isn't counted.
- `call can't be seen from this machine`: the call was made on another machine, so only `crew status` there can tell whether it's running. The `workers running` line says how many there are.
- nothing: it has no call running, between two calls or while it waits on you, say.

A task's notes also say what its worker last said it's doing, in its own words, and how long ago: `now: waiting for CI on dda4dd9 (about 20 min), then checking gate 2 (4m ago)`. Workers record a line with `crew now` as they go, in at most 120 characters, and a line from before the task's status last changed isn't shown. The live view shows it only in the strip. It's the worker's best effort, so crew decides nothing from it. `crew show TASK` lists every line, under `## Now`.

In a terminal, `crew status` stays open and keeps itself up to date. It shows the same lines as the text, as a tree: ↑↓ move (through a card taller than the screen first, then through words too long for the strip), and bring the highlight back when the wheel took it off the screen, ← closes the line you're on (or goes up to the one it's under), → opens it, and enter or space does either. The mouse wheel only scrolls the screen, so the highlight can go off it; clicking a line highlights it without moving the screen (except up to the report's end, when the new strip would leave room empty under the last line), and clicking its ▸ or ▾ opens or closes it. A refresh leaves the screen where it is. With the mouse on, hold Shift (Option in iTerm2) to select text. It opens on the project you asked for, or on every project with `--all` or outside a project's repo. Each other project starts closed, as one line that counts what's open there, in the words of the text's line for it under `in other projects`, and opens to its goals and tasks like any other. Drafts with nothing to ask, and a running goal's next tasks after the fifth, start closed. At the screen's left edge, a mark shows what a line asks of you: `?` a question or memory suggestions to read, `●` (green) a PR that can merge, `○` (blue) a PR awaiting review that can't merge yet, and `¶` (cyan) a done spike's report to read. A closed line shows the most pressing mark of the lines under it, so a closed project is marked whenever something in it waits on you. The marks read the same without colour. Each line takes one line of the screen. Each kind of line has a look of its own: a project heading is bold and underlined, a goal bold and a task plain; what waits on you, such as the PRs awaiting review, is in italics, and a warning, such as `read-only`, in bold italics. Group labels and the counts that ask nothing of you (drafts, open proposals, workers running) are faint. The columns fit the terminal, with their headings kept at the top: a value too long for its column, or a line too long for the screen, is cut short with `…`. A few words are shorter than the text's: `feedback` for `addressing-feedback`, and `idle, bg work` for a goal lead idle on background work crew can't name, and `call unseen` for a call that only another machine can see. Beside a PR's number, marks show its checks (`CI✓` passing, `CI✗` failing, in red, `CI⧗` running, `CI⊘` cancelled, `CI-` none, `CI?` not read yet) and what GitHub says of it, such as `◌` for a draft. The notes say in words only what's yours to act on, such as `can merge`, the risk tier or `1 question`, and show the rest as a sign. A strip at the bottom words in full whatever the line you're on cut short, then its notes, as the text does. Under them, each piece of background work its call or goal lead waits on gets one line, cut to fit: its description, or, for a goal lead's command started with none, a few words from Haiku on what it does. The command's first line stands in until they're in, and for good when Haiku can't be reached or, on Linux, when your systemd can't run the call (see [Requirements](#1-requirements)). The view asks Haiku once for each such command while it's open, with no tools, no MCP servers and none of your customizations (CLAUDE.md, plugins, hooks), and ends any call still running when it closes. Plain `crew status` never asks. On a terminal too narrow for the columns, each task and goal shows as a card instead: its ID, then each field on a line of its own, such as `status: working`. It builds the report again every 3 seconds, so a change to the ledger shows within seconds. It lists the goal leads, checks the branches for restacks and reads the tick's service every 15 seconds, reads your PRs on GitHub every 30 seconds and, on a machine that doesn't run the crew, pulls the ledger every minute; `r` does all of them now. `t` runs `crew tick` now, the same tick the timer runs, for every project. The bar says `tick running` until it ends, and then the view reads everything again, as `r` does. When the tick fails, the view says why above the bar. While another tick runs, the timer's or one `t` started, `t` starts none and says so. Quitting the view or closing its terminal doesn't stop the tick. What it prints, warnings included, never shows in the view: it goes where the timer's ticks write, `journalctl --user -u crew-tick` on Linux, where systemd runs it, and `~/crew/logs/crew-tick.log` on a Mac (`crew show file crew-tick.log`), under a line saying when you ran it. `s` opens what `crew show` prints for the task you're on in your pager (`$PAGER`, or `less` when it's unset), and quitting the pager brings you back to the view as you left it. `o` gets the PR of the task you're on to the computer you're at, and says above the bar what it did. A browser you chose (`GH_BROWSER`, `gh config set browser` or `BROWSER`) opens it with `gh pr view --web`, wherever the view runs, and so does your desktop's browser when the view runs on the computer in front of you. In a Rex pane, `rex open` opens it on the computer the Rex client runs on. Over SSH, with no Rex, a browser would start on the server, so `o` starts none: it copies the PR's URL to your clipboard when your terminal says it can take a copy (OSC 52), and otherwise shows the URL above the bar, whole on a line of its own, for you to select. Under tmux it shows the URL rather than copy it, since crew can't tell whether tmux passes a copy on to your terminal. When Rex can't open the PR, the view gives Rex's reason, then copies or shows the URL as it would over SSH. `o` on a task without a PR, or `s` or `o` on a line that isn't a task, does nothing, and the view says why above the bar until your next key. It says why there too when the pager, `gh` or `rex` fails. `/` jumps to a task: type its number (`7` or `007`), part of its ID (in any case), or `#` and its PR's number (`#123`) on the bar, or paste it there, then enter, or esc to leave it. The cursor goes to the first task after it that matches, in any project in the view, and every closed line above that task opens so it's on show; nothing else opens or closes. Above the bar, the view says which of how many tasks match (`2 of 5 tasks that match "next"`), and `n` goes to the next one, round to the first after the last. While you type, every key goes into the query, so `q` doesn't quit; a jump that matches nothing says so and leaves the view as it was. Finished tasks are in the view, and so are found, only with `--done`. The bar at the bottom says when `crew tick` runs next, counting down (`tick in 2:35`), then `tick due` until it starts and `tick running` until it ends. It says `tick stopped` or `tick failing` instead when status does, above. It says `tick paused` when every project is paused, and `tick disabled` when the tick's service is off on this machine on purpose: it doesn't run the crew, after `crew host down`, say, or the tick's units aren't installed. On a Mac it says `tick on` while the tick's job is loaded, since launchd doesn't say when a job runs next. Then it offers the keys for the line you're on: `s show` on a task, `o open PR` on a task with a PR, and on every line `? keys` and `q quit`. `?` lists every key the view takes and what it does, over the view, and `?`, `q` or `esc` closes the list. q quits. `crew status --plain`, or `crew status` piped or run by a script, prints the text and exits.


Outside a goal, a ready task says `dispatch by hand`, unless it has a go-ahead: `crew tick` dispatches a goal's tasks and those whose go-ahead is met, so you or the lead run `crew dispatch` for the rest. A go-ahead waits for another task: tell the lead "dispatch 222 once 221 is pr-open", and it records `crew set 222 go_ahead "221 pr-open"`. The task then says `go-ahead once 221 is pr-open`, and the first `crew tick` after 221 gets there dispatches 222, as `MAX_WORKERS` and its dependencies allow, and the lead hears it did. A go-ahead can wait for `pr-open`, `merged` or `done`, and for several tasks at once: `crew set 222 go_ahead "221 223 merged"` is met once both have merged. One waiting on a task that's since been abandoned is never met, and says so, unless the task was split: then `crew split` made it wait for every piece. It's withdrawn with `crew set 222 go_ahead`, and ends when 222 leaves `ready`. A task can wait on one in another project, named with its project: `crew set 222 go_ahead "isaac-webapp/003 merged"`, or `crew set 222 depends_on isaac-webapp/003`. Each project's status shows its half of the wait: 222's row says `go-ahead once isaac-webapp/003 is merged`, and 003's row, in its own project, says `go-ahead for <project>/222 once it's merged`. Drafts with nothing to ask or learn are counted in one line (`crew list --project <project> --status draft` lists them); a draft with open questions is listed, since it waits on you, and so is one with something still to learn, with its spikes (see [Spikes](#spikes-try-a-path-before-planning-on-it)), and one a task in another project waits on. `--done` adds merged and abandoned tasks, and the done spikes the lead has dismissed.

`crew show <task>`, `crew show goal <id>` and `crew show proposal <id>` print what the file says and what crew recorded of it, without HTML comments or empty sections, and with the front matter cut to the fields you'd act on. `crew path` takes the same words and prints the file's path, for when you want all of it.

### How much of your time it took

```sh
crew stats         # tasks merged in the last 30 days (--since YYYY-MM-DD; --project P, --all)
```

One row for each merged task:

- **kind**: build, fix or refine.
- **review rounds** and **comments**: the rounds of feedback you sent, and the comments in them. A round that only reports red CI or a conflict with the base isn't counted.
- **PR waited on you**: from each time the task went to `pr-open` until its status next changed, when you sent a round or the PR merged. While a question about the PR waits on you, a collaborator's comment or red CI say, the time counts as the question's, not the PR's.
- **questions waited on you**: from each time it went to `needs-input` until it left it. In a goal's task, from when the goal lead left a worker's question for you, or a collaborator's comment or red CI came to you directly.
- **automated reviews** and **clean after**: how many reviews ran, and the one that first came back clean (the Claude reviewer reported, and nothing was fixed at must fix or should fix, except in the PR's description or in what the worker recorded as tests alone), or `never`.
- **findings fixed**, **set aside** and **left for you**: what the worker did with the reviews' findings. Set aside means it judged one not a defect: a split it settled that way, or one it disputed, which is left for you as well. A finding that later reviews repeat while it waits for your decision counts once, in each column, and a finding left for you still counts there once you've decided it.
- **later fixes** and **reverts**: the fix tasks that merged naming this task in `fixes`, and the reverts of its PR, whenever they came.

Then the totals, and the median waits.

**By risk tier** groups the same tasks by `risk`: low, medium, high, then those with no risk tier. For each tier it gives how many merged, the median of their review rounds, their comments per task, and the later fixes and reverts since the date that trace to tasks of that tier. A low-risk PR should need only a look at its evidence, so when low-risk PRs drew more comments per task than medium ones, the report says so: the tiers the lead sets, or the `SENSITIVE_PATHS` that raise them, may be off. Read those PRs' comments for what they had in common.

**Later fixes and reverts** lists each fix that merged and each revert made since the date, with the task it traces to and that task's tier, however long before the date that task merged. The last line counts those fixes by `missed_by`:

```
Later fixes and reverts since 2026-11-05:
  051-round-totals fixes 012-invoice-totals (low risk), missed by tests
  revert of #35 → 029-export (medium risk)
  missed by: tests 1
```

A fix traces to its task through `fixes`, or to an unknown task when that's `unknown`. A revert is a commit on the default branch whose message says `This reverts commit <sha>`, as `git revert` and GitHub's revert button write, where that commit is a PR's merge commit (`Merge pull request #35 from …`) or squash commit (`… (#35)`). It traces to the task whose `pr` is that PR, or to an unknown task when none is. Undoing a revert, by reverting it or the PR that made it, isn't counted, and each commit counts as reverted once.

It reads the ledger, and for reverts the default branch in the project's clone, which it fetches first. It changes nothing else, so it works on any machine; without the project's clone, or with a shallow one, it reports the rest and says `reverts: not checked`.

### What each step cost

```sh
crew costs         # the last 7 days (--from YYYY-MM-DD, --to YYYY-MM-DD; both days included; --project P for one project)
```

What each step of crew's process cost over those days, at Anthropic's API rates, read from this machine's Claude Code transcripts for every project, and what each step costs a task. With `--project P` it counts only what belongs to P: its tasks, goal leads and gardener, and the sessions of leads started for P alone (`crew lead --project P`, named `lead-P`) and their agents. It then says how much it left out because it's no one project's: leads for every project, lead sessions with no project in their name, and sessions outside crew. A brief review counts toward its task's project, whichever lead ran it. A bare `crew costs` always reports every project, even where `CREW_PROJECT` or the repo you're in names one. Run it on the weeks before and after a change to see whether a step got cheaper.

```
                                                      median
  step                         total  share  tasks  per task
  Brief review                   $97   5.8%     57     $0.74
  Worker sessions             $1,016    61%     73     $8.93
  Exhale                        $104   6.2%     45     $1.60
  …
  Lead sessions                 $160   9.6%
  Lead's agents                  $33     2%
  …
  All                         $1,675   100%     73       $13
```

- **Steps**: a task's brief review, its worker's own sessions, then the agents the worker started, each its own step: `/simplify`'s are the exhale, the casual-observer is the pre-PR review, `/security-review`'s are the security review, the reviewer is the automated review, and any other agent is named by its type (`general-purpose`, say). Then what's no task's: the lead's sessions and the agents it started (other than brief reviews), the goal leads' the same way, the gardener's sessions (the misses agent's too), and the Claude Code sessions in any other folder, your own among them.
- **total** and **share**: what was spent in those days, counted when each message was sent, and its part of all spend.
- **median per task** and **tasks**: what a task that merged or was done in those days (a spike, from when it reported) spent on the step, all of it, whenever it was sent, and how many tasks that is: the tasks that ran the step. A brief review counts toward its task, whichever lead ran it. The All row's median is of what each task spent in all. A step that's no task's has no median.

Below the table it says which tasks the medians count, and how many it left out. A median counts a task only when this machine's transcripts hold all of its spend, and `crew costs` can tell two ways they might not:

- **Claude Code deleted its older sessions.** Claude Code deletes a session once it has been idle for `cleanupPeriodDays` (30 by default), so the transcripts are complete from when the oldest session it would delete was last written. It keeps a session started or last continued in Claude Desktop or Cowork at any age, and an agent's transcript goes with its session, so those don't date the transcripts. A task begun before then is left out.
- **Another machine ran the crew while the task was under way**, as the `host` file's history shows. That machine's sessions stay on it, so the task is left out.

It can't see any other way spend goes missing. A brief review run by a lead on a machine that doesn't hold the lease is in that machine's transcripts, so its task's medians miss it. A task with a message at a model there's no rate for is left out too, and so is one with nothing spent in this machine's transcripts: its sessions are somewhere else.

Then it says from when the transcripts are complete, if the range starts earlier, gives the tokens of any model it has no rate for, which it doesn't price, and the rates it used. Codex isn't counted. It changes nothing, and reads only this machine's transcripts: run it where the crew runs.

### What a worker's PR looks like

Each PR is short and has the same shape, so you can tell at a glance whether to merge it, look at its evidence, or read the code closely: the objective it meets, in a sentence, then **Risk** (what could break, for whom, and how far it reaches), **How to revert** (and anything a revert alone doesn't undo), Notes for reviewers only when there's a trade-off or an open question, and **Evidence** last. A stacked PR first names the PR it's stacked on. The template is `templates/pr-body.md` in your crew home.

The worker writes all of the body but its Evidence, and records it with `crew pr-body <task> <file>`, which also adds crew's attribution line (below) to the top of that file, for the worker to open the PR with. Each `crew hand-over` then writes the whole body to the PR: the worker's part, and the Evidence list crew builds from the evidence records. So the list always shows the evidence as it's recorded now, and an edit you make to the body on GitHub lasts only until the next hand-over: ask the worker for a change instead. crew never reads the body back, so nothing written there changes what hand-over decides.

#### The attribution line

Crew posts under your GitHub account, so your collaborators can't otherwise tell what you wrote from what an agent did. Every comment crew posts (replies, the automated-review and CI summaries) and every PR body begins with the line "Posted by Claude through crew", with crew's logo and a link to its public repo. It replaces Claude Code's "Generated with Claude Code" line on PR bodies: crew takes that line out of each one. crew's line is added under a repo's own PR conventions too.

#### A repo with PR conventions of its own

When you contribute to a repo whose maintainers have their own way of writing PRs, crew's shape reads as foreign there: a Risk section addressed to you, an Evidence list after the footer. Set `PR_CONVENTIONS="repo"` in the project's `project.env`, and its workers write each PR's title and body the way the repo's own PRs are written. They learn how from the repo: its PR template, its contributing docs, its `AGENTS.md`, and its recent merged PRs. They report the checks they ran where those PRs report theirs, and address nothing to you. `crew pr-body` takes whatever body they write, and each `crew hand-over` writes it to the PR as recorded, with no Evidence list, under the attribution line. Hand-over still refuses until the evidence, any security review and automated review are recorded, just as it does under crew's own conventions: the evidence stays in the task for you, and leaves the PR alone.

A body is written for the setting it was recorded under. When you change `PR_CONVENTIONS` for a project with PRs open, send each of their workers back to record its body again (`crew followup <task> --note "…"`): until it does, the next hand-over writes the old body in the new setting's shape, an Evidence list added to a repo-shaped body that has its own, or none after a crew-shaped one.

**Evidence** shows that the change meets the objective, rather than saying so: for each gate (acceptance criterion), the command the worker ran and its output, or, where only a look would show it, what it saw and how. A check only you can make, a live smoke test say, is listed with what to try when it's a user check: you agreed it's yours, at brief time or since (see [Decisions and user checks](#decisions-and-user-checks)). A worker that can't run any other check asks you instead, and `crew hand-over` refuses evidence recorded as not run for one. Each item names the commit it ran on, from the evidence the worker records through crew (below). The worker can't hand the PR over to you (`pr-open`) until every criterion has evidence recorded, each from a commit that holds the branch's own work as it is now: `crew hand-over` checks where the evidence ran, though it doesn't judge what it shows. So after any fix, the worker runs all of it again. A restack, or a merge of the base without conflicts, leaves the branch's own work as it was, and its evidence stands. It's the only way into `pr-open` (`crew set` refuses it), so the same checks run each time the PR comes back to you, after a review round or a restack.

The worker records the evidence through crew, as records beside the task file. `crew record-evidence <task> <n> --on <sha> --ran "<what ran and what it showed>"` records criterion n's evidence, from a commit of the task's branch; `--not-run "<why, and what to try>"` records a check that didn't run instead, such as a user check. It refuses a criterion the brief doesn't have, a commit that isn't on the branch or holds none of its own work (the fork point, say), and empty text. `crew record-security-review <task> "<what it found, and what was done about each>"` records a high-risk task's security review, and refuses empty text. The last record for each criterion stands, and the last security review. `crew show <task>` gives them under `## Evidence`, above anything typed there. Hand-over, the merge check and `crew status` decide from these records alone: what's typed under `## Evidence` is for people, and changes nothing. When you upgrade to the version that decides from them, `crew upgrade` runs `crew migrate`, which records every task's evidence and security review from the `## Evidence` entries that hand-over read before, and leaves the entries as they are. It reads the commits the evidence names in each project's clone, so a project with no clone on the machine that runs the crew, or one git can't read, stops it until the project has one that git can: `crew host up` clones each project this machine has never had, and for a clone that has moved or gone, `crew project add` in the clone you have now registers it. If that migration fails, the crew stays paused. Until you've run `crew migrate`, hand-over refuses every task, naming `crew migrate`, and the merge check and `crew status` say they can't tell whether a high-risk task's security review is recorded, and why. A worker you resume before then stops on the first of these commands that refuses: it doesn't migrate the ledger itself.

### Screenshots in PRs

A screenshot never goes on the task branch, where it would sit in your repo's history. Give a project an evidence repo instead: a GitHub repo of its own (private is fine), with at least one commit on its default branch, that the people who review the project's PRs can read. Then name it in `projects/<project>/project.env`, as a remote URL this machine can push to:

```bash
EVIDENCE_REPO="git@github.com:your-org/pr_evidence.git"
```

A worker publishes its screenshots, and any other file a reviewer should open, with `crew evidence <task> <file>...`, after saving them in `/tmp/crew-evidence/<project>/<task>/`. crew publishes nothing from anywhere else, a symlink that leads elsewhere included, and only for a task in flight. It commits them under a folder named for the task on the repo's default branch, pushes, and prints a Markdown line for each, which the worker puts in the PR's Evidence, or in the body it writes when the project follows its repo's PR conventions:

```
![search-filters.png](https://github.com/your-org/pr_evidence/blob/<commit>/012-saved-search-filters/search-filters.png?raw=true)
[query-plan.txt](https://github.com/your-org/pr_evidence/blob/<commit>/012-saved-search-filters/query-plan.txt)
```

An image shows on the PR, for anyone who can read the evidence repo; another file is a link. Each link names the commit, so publishing a file again under the same name doesn't change what an earlier PR shows. crew keeps its clone of the repo in `~/agent-work/<project>/_evidence`, and never deletes or rewrites anything in the repo, so links in merged PRs keep working. Without `EVIDENCE_REPO`, workers describe their screenshots in the PR instead.

### Risk tiers: what look each PR needs

Every task has a risk tier, which says how closely you need to look at its PR. The lead sets it at intake, from what meeting the objective will touch, and names it in the summary it shows you:

| Tier | The look it needs | When |
|---|---|---|
| `low` | approve from the evidence | the change adds no structure: docs, copy, tests, a fix inside existing code |
| `medium` | read the diff | the change adds or changes structure |
| `high` | read the diff; security review ran | the change touches a sensitive path, or does something irreversible: a migration, a public API, a new dependency, a change to a design principle |

A high-risk task's worker also runs Claude Code's `/security-review` before handing the PR over, and records what it found beside the rest of its evidence. Under crew's PR conventions, each PR's Risk section opens with its tier and look.

**The worker's model and automated review.** The lead makes more choices at intake, and names them in its summary. A task runs its worker on Sonnet (`model: sonnet`) unless the worker has to design structure, that is, decide what to add or change in the code's shape (a new command, file or data shape). Fixes and changes inside existing code, tests, docs, copy, and bumps or renames the gates spell out run on Sonnet; work that adds or changes structure runs on Claude Code's default model. The risk tier doesn't decide it. Goal leads apply the same rule. A task whose gates check everything a reviewer would can have its automated review turned off (`auto_review: no`) and its worker's pre-PR passes (`/simplify` and the casual observer) too (`pre_pr_review: no`); a high-risk task runs them whatever it says. `crew status` shows the model in the task's model column, and `automated review off` in its notes; the pre-PR passes show only in the lead's summary and the task's `pre_pr_review`. Changing a task's model after dispatch takes effect the next time crew has something for its worker: it starts the worker fresh on the new model, and says so.

**The worker's effort.** A task can also name the effort its worker runs at (`crew set <task> effort medium`; `low`, `medium`, `high`, `xhigh` or `max`). Without one, a worker runs at your own setting. It works as the model does: `crew status` shows it in the task's effort column, and changing or clearing it starts the worker fresh at its next followup. A restack session runs at your own setting, and the worker that follows it at the task's effort.

**Sensitive paths.** List the paths where a change always needs your close look, in the project's `projects/<project>/project.env`, as git pathspecs:

```sh
SENSITIVE_PATHS="db/migrate config/credentials :(glob)app/**/auth*"
```

When a task's branch changes a file that matches one, crew raises its tier to `high` and logs which file: when the worker hands over, and at every `crew sync` after that, so a fix made in a review round counts too. Crew never lowers a tier. A raise also turns the task's automated review back on if the lead turned it off, and says so in the same log line, and the worker's hand-over then waits for a review (as every hand-over does while automated review is on); a task raised before its worker has opened its PR or handed over gets its pre-PR passes back too, if the lead turned them off, and the log line says so; the worker's model stays as it was. A task raised after its hand-over says `not yet: no security review yet` in `crew status`, and `(no security review yet)` on its `awaiting review in` line, until its worker has run one; the lead sends the worker back to run it. If crew can't check, for a pathspec git rejects say, the hand-over is refused until you fix `SENSITIVE_PATHS`.

**In `crew status`**, each open PR's row says whether it can merge, and the look it needs:

```
  task               status   worker  PR   model   effort  notes
  041-season-export  pr-open          #41                  can merge  with you, 3h  low: approve from the evidence
  038-season-admin   pr-open          #38  sonnet          not yet: CI running; draft  with you, 5m  medium: read the diff
```

`can merge` means GitHub has the PR open, ready, clean against its base, its checks passing, no changes requested and nothing its branch rules still want, and crew has nothing more to do on it: its worker has no call running, its automated review is recorded, it needs no restack and has no open question. Otherwise `not yet:` names what stands in the way, what's likely to clear soonest first. `can merge, 2 finding(s) left for you` counts what the worker's newest automated review left for you to decide and you haven't yet; they don't stop a merge. Once you decide one, through the lead or in a PR comment, the worker records it and the count drops. Status reads each PR from GitHub as it runs; when it can't, it goes by the last `crew sync` and says `(couldn't read GitHub; as of the last sync)`, which the live view's notes show as `◷`. On a machine that doesn't run the crew, no PR says `can merge`: it says `not yet: worker can't be seen from this machine`, since the ledger there may not have the worker's newest call yet. A PR merged or closed on GitHub that sync hasn't caught up with says `merged on GitHub` or `closed on GitHub`.

Above the projects, under the workers line, each project's PRs awaiting review are listed, cheapest look first, then by number, followed by its memory suggestions and open proposals:

```
awaiting review in isaac-webapp: #41 low, #38 medium, #35 high
memory suggestions in isaac-webapp: 2  (crew show memory-suggestions --project isaac-webapp)
open proposals in isaac-webapp: 3  (crew proposals --project isaac-webapp)
```

Clear the ones that need only the evidence first, which also frees whatever is stacked on them. A task marked ready before tiers existed shows `no risk tier: read the diff` and comes last.

### Automated review, before yours

Once a worker opens its PR, it reviews it before you do. Its `pr-review` skill (shipped in the crew home, so the crew's sessions load it and your other Claude Code sessions don't) has an independent reviewer agent read the PR cold, with only your words about the change: your request as the task's Goal quotes it, your decisions (those recorded as your call, with `crew decide`), the PR text and the commit messages. Before it judges the tests, a reviewer reads your project's testing guide, if it has one, and the guides it links that apply to them; the record names what each one read. A reviewer names each finding's kind of defect and every place it occurs, so one fix covers them all. The worker then checks each finding against the code. It fixes the ones it agrees must or should be fixed, and leaves the ones it disputes or can't settle for you. It also makes every other small fix in the PR, so you needn't send the PR back for one: suggested improvements and nitpicks, in lines the PR changed or not, and defects that were already there when the PR's branch was made. A fix is small when it keeps the PR within `MAX_PR_LINES`, changes no sensitive file the PR didn't already, and stays within the brief and your project's rules. A large suggested improvement to lines the PR changed is left for you with its size, and a nitpick in those lines is fixed unless it goes beyond the brief or your project's rules. Any other large one is written up as a proposal, saying why it's large. Nitpicks about commit messages and history are only recorded. A must-fix finding is closed only by a code change, never by a deploy step or a note in the PR; when that's the only remedy, it's left for you with its cost. Then it reviews again, until a review comes back clean or `AUTO_REVIEWS` reviews have run (3 by default; none for a task whose automated review the lead turned off). The first review reads the whole PR; each later one reads only the commits since the last finished review, or the whole PR again after a rebase. A later reviewer also gets the earlier reviews' findings and what became of them, but only after it has written its own, so its first read stays fresh. It doesn't raise again what an earlier review set aside unless it has new evidence. When reviews disagree anyway, a finding one review set aside and the next says should be fixed, the worker leaves it for you rather than settle it. Every finding and what became of it is recorded in the task file, under `## Automated reviews`, with what each reviewer's run cost: its tokens, as the reviewer's model reports them, how long it took, and the model and effort it ran at. The skill also records each review and its findings' severities through crew (`crew automated-review`, `crew finding`), and the worker each finding's outcome and your decision on one (`crew outcome`, `crew user-decided`), as records beside the task file, which refuse a value crew doesn't know; until you run `crew migrate`, they write the text alone.

**When it's too big to settle.** A PR too big for one review rarely comes back clean: each round of fixes brings new findings. So a worker checks its branch's size once, when its checks first pass and before it opens a PR: past `MAX_PR_LINES` (1000 lines added plus removed by default), it doesn't open one. And when the last of `AUTO_REVIEWS` reviews still needed fixes, the review didn't converge: the worker ends the pass but doesn't mark the PR ready, and doesn't review again until you say so. A review that doesn't settle is a sign of something wrong, so its question opens with what the findings have in common, whether the brief or the design is the cause, and a way out of it. Your lead checks that against the review record before it passes the question on. When the branch is too big, or holds two concerns, it proposes smaller pieces to replace the branch, each with the commits and files it carries over, and asks you: split as proposed, review it anyway (at the end of a pass, another pass), or take it as it is. Otherwise it asks only the last two, or whether to take the way out. In a goal, the goal lead answers, unless the cause is a gate, objective or Out of scope line, or an earlier pass of the task didn't converge either: then it hands the question to you. So it runs another pass on its own at most once for a task. When it takes a split, it opens the pieces as tasks. It records its own diagnosis in the task's Log, and your lead passes that on with the PR. Whoever opens them records the split with `crew split`, which puts the pieces where the old task was in every wait (see [Stacked tasks](#stacked-tasks)).

Last, the worker posts one comment on the PR saying what automated review fixed, what it left for later, and what it left for you. A project can turn that comment off with `REVIEW_SUMMARY="no"`, for a repo whose maintainers would rather not see it: the reviews run just the same, and the worker's report and the task's log say what the pass found. Then it hands the PR over: the task turns `pr-open` once every acceptance criterion has evidence from the branch as it is now, a high-risk task has its security review, and automated review has run (unless `AUTO_REVIEWS` is 0 for the task). With `PR_MODE=ready` the PR stays a draft until that hand-over succeeds, and is marked ready right after it. The lead's report of the PR repeats what was left for you.

`crew show <task>` lists the reviews recorded through crew at the top of `## Automated reviews`: each with the commits it read and its reviewers, and under it each finding with its severity, what the worker did about it and your decision on it. Below that, the reviews' text keeps the reviewers' reasoning as the worker wrote it. crew decides only from what it recorded: editing the text changes nothing it does.

**Another pass, after your review.** Once the worker has made the changes you asked for, you can have automated review check them: comment `crew review` on the PR (the whole comment, in any case), or ask the lead, which runs `crew review <task>`. Either way the request joins your review comments as a line in a review round, so it waits for a busy worker like any round. The worker addresses the round's comments first, then runs a new pass: up to `AUTO_REVIEWS` more reviews, at least one even when `AUTO_REVIEWS` is 0, each reading the commits since the last finished review, or the whole PR again after a rebase. The reviewers get your review comments as part of what you asked for. The pass ends with a new summary comment of its own, and the earlier ones stay as they were. With `REVIEW_SUMMARY="no"`, the worker's report answers you instead, and when it replies to your comments (`REPLY_TO_THREADS`), so does a reply to your `crew review` comment. Only your own `crew review` counts: a collaborator's goes under Open questions, like their other comments.

### Codex in automated review

If you use OpenAI's Codex, each automated review can run it alongside the reviewer agent, so two reviewers from different model families read the PR. To turn it on for every project:

1. Install the [Codex CLI](https://github.com/openai/codex) and sign in: `codex login`.
2. Add `CODEX_REVIEW=yes` to `config/crew.env`. A project can still turn it off with `CODEX_REVIEW=no` in its `project.env`.
3. Run `crew doctor`. With Codex on, it requires `codex` installed, signed in and on the crew's services' `PATH`, since a signed-out Codex would otherwise leave every review to the reviewer agent alone.

Codex gets exactly what the reviewer agent gets, your words and the change, and the two don't see each other's work until both have reported. Then they answer each other's findings for up to `AUTO_REVIEW_REBUTTALS` rounds (2 by default): each confirms, refutes, withdraws or changes the severity of what the other raised. The worker referees. It may add evidence from the code to a round, and it decides each finding at the end, from the highest severity a reviewer still holds. When one reviewer still refutes a finding, the worker settles it rather than leaving it for you: it fixes it, or sets it aside with evidence that the refuter is right, and the PR comment lists what it set aside.

Codex runs read-only, with approvals off, on every call (`crew codex`), and with none of the MCP servers your Codex config declares, so one that can't start never stalls a review (a server declared in a system-wide Codex config still starts). Each review runs in a temporary Codex home: your `~/.codex/config.toml` without its `mcp_servers` and `projects` entries, and your sign-in. Your model provider settings still apply. Two things don't carry over: a sign-in kept in the OS keyring (`cli_auth_credentials_store` of `keyring` or `auto`), which Codex files under the home's path, and relative file paths in the config, which should be absolute. Your global Codex instructions (`AGENTS.override.md` or `AGENTS.md` in your Codex home) reach a review, as your `~/.claude/CLAUDE.md` reaches the Claude reviewer. Your skills, memories and plugins don't, and nor does a repo's own `.codex/config.toml`. A `deny` rule in workers' settings catches them running `codex` directly. It reviews with `CODEX_MODEL` at `CODEX_MODEL_EFFORT`. If Codex fails or stalls, the review carries on with the reviewer agent alone, and the record and the PR comment say Codex didn't report. Settings are read at each review, so a change applies to the next one, even on a task that's already running.

### Review and send feedback

Review in GitHub as you normally would: submit a review, or leave a PR comment. With the tick timer on (below), that's all: within a few minutes `crew tick` records your comments as "Round N" in the task and resumes the worker that wrote the PR, as soon as it's idle. Without the timer, tell the lead "I reviewed #42", or run `crew tick` yourself. These commands each record a round by hand, and the last two start its work at once on a task that's handed over. A stopped task's round waits for its `crew release`:

```sh
crew feedback '#42'    # YOUR new comments → "Round N"; collaborators' → Open questions, for you
crew review '#42'      # asks for another pass of automated review, as a round of its own
crew send-back '#42' "Keep the cutover dates."   # your words, as a round with your new comments
```

You can also send a worker back through the lead: tell it what the worker should change, that it should act on a collaborator's comment, or what you decide about a finding automated review left for you. The lead passes your words on with `crew send-back`, as a note in a review round beside any PR comments you've made since the last round, and the worker is sent it like any round. A note counts as one of your comments: toward `MAX_REVIEW_ROUNDS`, and in `crew stats` and the misses agent. It isn't on GitHub, so the worker answers it in its report, not with a reply. An answer to a worker's question isn't a send-back: the lead passes that on as before.

When the worker picks up a round, it reacts 👀 to each of your comments in it, and then 🚀 to each one it's about to change code for. A comment it answers without a change, a question say, keeps only its 👀. A `crew review` comment gets 👀 when it's picked up and 🚀 when its pass starts.

The worker makes the changes as new commits (no force-push), pushes, replies to each of your comments with what it did (set `REPLY_TO_THREADS=no` to turn this off), and marks the task `pr-open` again. An inline comment gets a reply in its thread; a conversation comment or review summary gets a PR comment that quotes it.

`crew show <task>` lists the rounds crew recorded at the top of `## Review rounds`: each with its number and time, and whether it holds your feedback or only crew's report of red CI or a conflict, and under it what it reports, each of your comments, quoted, and each request for another pass. Under red CI, it lists what the worker said, oldest first, about whether its branch caused it, and says whether the round counts toward `MAX_CI_FIXES`. Below that, the rounds' text stays as it was written, for the worker to tick.

Collaborators' comments (people with write access; not bots) aren't sent to the worker. `crew feedback` lists them under the task's Open questions, `crew tick` marks the task `needs-input`, and the lead asks you what to do about each one: have the worker act on it, reply yourself (or have the lead post your reply), or leave it. Comments from anyone else are ignored. crew keeps a record of every question: the ones it opens itself, a collaborator's comment, red CI or a stalled worker, and the ones agents ask with `crew ask`. The first line of a question's item ends with `(question <id>)`, naming its record. `crew show <task>` gives, under each, who asked it, when, and who it waits on or what settled it. Agents settle questions with `crew answer`, and a goal lead leaves one for you with `crew hand-on`. crew goes by these records alone: ticking or typing an item under Open questions by hand settles or opens nothing.

### Red CI

Workers run the project's checks before they push, but a PR can still go red on CI: a job that only runs there, another platform, a different environment. Once a worker has handed its PR to you (`pr-open`), `crew tick` notices when every check on the PR's latest commit has finished and one failed, and sends the worker the failure as a review round of its own, once for each commit. You don't have to ask. Red CI before the hand-over is the worker's own business, and crew leaves it alone.

The worker finds out why. If its branch caused the failure, it fixes it and pushes. If not (a flaky test, a problem with the CI service, the base branch already red), it changes no code and reruns the failed jobs once. If it can't rerun them, or they fail again, it hands the PR back to you without a question: its comment says CI needs someone to rerun it or to fix the base, and the task's row in `crew status` shows the red CI. Either way it posts one comment on the PR saying which checks failed, why, and what it did, so your collaborators can see why the extra commits are there. In a round that also has your comments, it fixes CI first.

A task gets `MAX_CI_FIXES` of these rounds that its branch caused (2 by default). A round counts unless the worker's latest word on it is that its branch didn't cause it: the worker can change its word, and the last one stands. After that, red CI on a new commit waits on you instead: the task turns `needs-input`, with the question under Open questions; look into it yourself, or tell the worker to try again. `MAX_CI_FIXES=0` turns this off, and then red CI on a branch crew pushed itself, in a restack, reaches no worker: it's yours to see on the PR. Rounds that only report red CI don't count toward `MAX_REVIEW_ROUNDS`.

**CI other than GitHub Actions.** Workers read GitHub Actions logs and rerun its failed jobs with `gh run`, which their settings allow. For any other CI, say in the project's `AGENTS.md` or its crew memory how to read the logs and rerun failed jobs, and allow those commands in `projects/<project>/worker-settings.json`. Without that, a worker reproduces the failure locally from the CI config in the repo, and leaves the rerun to you.

### Conflicts with the base

As you merge PRs, another open PR that touches the same files can stop merging cleanly: GitHub shows it as conflicting. Once a worker has handed its PR to you (`pr-open`), `crew tick` notices and sends the worker a review round of its own saying so, once for each commit of the base branch. You don't have to ask. The worker merges the base branch into its own, resolves the conflicts, runs the checks and pushes. It doesn't rebase or force-push, so the commits you may have reviewed stay as they were, and the merge commit shows how it was resolved. It posts no comment. If a conflict means the objective or a gate no longer fits, the worker asks you.

Before the hand-over, a conflict is the worker's own business: it rebases onto the base when it conflicts. A stacked task's conflicts are handled by a restack instead (see "Stacked tasks"). Rounds that only report a conflict don't count toward `MAX_REVIEW_ROUNDS`.

### Pausing

To stop work on a project without losing any (when your usage is running low, say), tell the lead, or run:

```sh
crew pause --project <p>      # --all for every project; without either, the lead's or this repo's project
crew resume --project <p>     # let it go on
```

While a project is paused, nothing starts a session for it: `crew tick` sends its workers and goal leads nothing and dispatches none of its tasks (it still records your comments, red CI and conflicts), the gardener skips it, and `crew dispatch`, `crew followup`, `crew release`, `crew nudge` and `crew goal start` refuse. Workers and goal leads that are mid-turn are told to note in their Log where they are and end their turn; any still mid-turn after `WRAP_UP_SECONDS` (3 minutes) are stopped, unless you resume first. Idle ones are left alone. `crew pause` returns once they've all stopped. If one won't stop, it names it and fails. `crew pause --force` stops every worker and goal lead of the project at once, busy or idle, with no time to wrap up, even one still running for a finished task. Your own `lead` keeps working either way. `crew status` marks the project paused, and the tasks whose sessions a pause interrupted.

A task that a driver runs has a call to Claude for each step rather than a session. A pause tells the call that runs to end its turn, and ends it if it's still going after `WRAP_UP_SECONDS`, or at once with `--force`. The call runs again after `crew resume`, and `crew status` doesn't mark the task as interrupted.

Nothing is lost: worktrees, branches and conversations stay. When crew stops a session, it also ends what that session left running in the background in its worktree, such as a dev server or a Codex review, as cleanup does; `--force` does that for sessions that had already closed, too. A background subagent the session started may still run on: Claude Code carries those over to the session's next process. After `crew resume`, the next tick tells each interrupted worker and goal lead to carry on from its Log.

A usage limit can hold a project too. When a worker reaches one and Claude Code doesn't say when it lifts, crew starts no more workers for that project, and its line in `crew status` says `held for a usage limit with no lift time (crew resume --project <p>)`. Once you have usage again, run `crew resume --project <p>` to lift the hold.

### After merging

`crew tick` notices the merge and cleans up. By hand:

```sh
crew sync && crew cleanup --merged     # or just tell the lead
```

This stops the worker and removes its agent-view row, ends any background process still running in the task's worktree (a dev server the worker started, say; your own terminals there are left alone), then removes the worktree and its local branch. The task file stays in the ledger as history.

### Stacked tasks

When one piece of work builds on another that isn't merged yet, the second task can be stacked on the first: its branch starts from the first task's branch, and its PR targets that branch, so each PR shows only its own diff. A task needs the tasks its `depends_on` names and the one it's stacked on: it's on that one, and comes after the rest. Dispatch waits for a task it needs to merge, or, for one below it in its stack, only to hand over. Ask the lead to stack it, or:

```sh
crew new "Season admin screens" --branch season-admin --on 044   # based on 044's branch, depends_on 044
crew dispatch 045        # works once 044 has handed over its PR; 044 needn't be merged
crew status              # a stack is listed bottom first, each task under its parent; a ready one whose
                         #   parent is dispatched but unmerged is listed on its own, "on <parent>"
```

```
  044-separate-season-management     pr-open        #311   (open)
    └ 045-season-admin               pr-open        #312   (draft)
      └ 046-season-picker            working        -
```

- **Trying a stack locally.** The top task's branch contains everything below it. Its worktree is `crew get 046 worktree`, or check out `crew get 046 branch` yourself.
- **When a lower PR changes** (a review round on 044, say), `crew sync` reports `045-…: needs a restack, 044-… moved`. `crew tick` then restacks 045 once its worker is idle: crew rebases 045's own commits onto 044's new tip and force-pushes its branch with a lease, and CI on 045's PR checks the result. Other crew commands don't wait on the push, and if crew is stopped partway (the machine shut down, say), the next tick finishes the restack without pushing it twice. When git refuses the push (a pre-push hook, or GitHub down), each later tick tries again, onto wherever 044 is by then, and 045's `drive.log` (below) says what git said. When the rebase conflicts or would drop a merge commit's change, or 045's worktree holds uncommitted changes or is off its branch, crew starts a session on Sonnet to do it instead, and tells it which. When 045's branch here and on GitHub disagree, the restack waits for you to bring the two together, and `drive.log` says so. Once that's pushed, 046 is next. `crew restack 045` starts 045's driver to do it now, once 045 is `pr-open`, and returns while the driver works: what it did is in `~/crew/runs/<project>/<task>/drive.log`. When there's nothing to restack, or it has to wait, it says why. If 044 moves or merges while 045's worker is still on its first run, 045's own worker rebases instead: it checks with `crew check-base` before each costly step (its reviews and its evidence), so they read the branch it will hand over, and `crew hand-over` won't let it hand over until its branch holds 044's latest commit. Both give it the commands, so it carries on without a question or a restack from you. Restacks go bottom-up, and the same restack is never made twice.
- **When you merge the bottom PR**, `crew sync` reports `needs a restack, 044-… merged`, and `crew tick` rebases 045 onto the default branch, cutting away 044's original commits (which a squash merge replaced), retargets the PR, and records the new base, with a session only where a restack needs one. Wait for that before you review or merge 045: until then its PR still shows 044's commits. Merge bottom-up.
- **When the task below is split** into smaller ones, the lead records it with `crew split 044 047 048`, naming the pieces in the order they build on each other. It puts the pieces where 044 was, in every project: each piece needs what 044 needed, its parent included; a task that needed 044 needs every piece; 045, which was on 044, is on the last piece, 048, and `crew tick` restacks it and retargets its PR once 048's branch is on GitHub, as when a lower PR changes; and a go-ahead on 044 waits for every piece. The lead links the pieces to each other itself, and stacks the first on 044's parent with `crew new --on`. A task not yet dispatched can stay its own first piece: `crew split 044 044 047`. `crew show 044` then lists the pieces under `## Split into`.
- **Moving a task onto another task's branch** is `crew set 045 base <branch>`. Once that branch is on GitHub, `crew sync` reports `045-…: PR targets <old branch>, not <branch>`, and `crew tick` retargets 045's PR, with a rebase if its branch needs one. That goes for `main` too, when its parent was abandoned. When neither the new base nor the one it had is another task's branch (`main` to `release`, say), and nobody has moved 045's branch since you gave it the new one, crew only retargets the PR, and only if the branch starts on the new base. If it doesn't, `crew restack 045` says moving it takes judgment, and its worker needs a note from you.
- **A restack force-pushes the task's branch.** If you have it checked out somewhere, reset to the pushed branch rather than pulling.
- **Let GitHub delete merged branches** ("Automatically delete head branches" in the repo settings) if you can: GitHub then retargets the next PR to the default branch itself. Don't delete an unmerged branch that has PRs stacked on it; GitHub closes them.
- **A goal's `max_in_flight`** counts every task of a stack, as `MAX_WORKERS` counts every task with a call running.
- To stack a task that already exists, set its base to the parent's branch: `crew set 046 base $(crew get 045 branch)`. Leave `depends_on` as it is.

### Decisions and user checks

crew keeps a task's decisions as records beside its task file, each with its date and whose call it was: `crew decide 040 user "Keep the old export for a release"` (or `lead`, or `worker`). The leads and workers record theirs this way, and yours when you tell them. So does your agreement that a criterion is yours to check, a live smoke test say: `crew user-check 040 3 "Only a real terminal shows it"`, at brief time or later. A user check follows its criterion when the criteria are renumbered, and covers none once the criterion's first line changes, until it's recorded again. Each criterion needs a first line of its own for this, so `crew user-check` refuses one with the same first line as another.

`crew show 040` lists the decisions under `## Decisions` and marks each user check under its criterion. `crew user-decisions 040` prints the ones recorded as your call: they're what the automated review gives its reviewer as your decisions. A line typed under Decisions, or a criterion starting `User check:`, decides nothing: `crew show` lists typed lines apart, as text crew doesn't count. `crew migrate` moved the ones your task files held into records once; until it has run in a project, `crew hand-over` and these commands refuse and say to run it.

### Spikes: try a path before planning on it

Some objectives rest on something nobody has checked: whether an API pages, whether a query can be fast enough at all. Rather than guess, the lead adds each question as an item still to learn (`crew to-learn 040 "Does the API page by cursor?"`), and `crew ready` refuses the draft until every item is settled (`crew learned 040 <item> "<answer>"`). crew keeps the items as records beside the task file, and `crew show 040` lists them under `## Still to learn`, each with its answer; a checkbox typed into the file isn't an item. A **spike** answers one by trying it: its worker tries the path on a branch nobody merges, never pushes it, writes a report in its task file, and records its conclusion in a line with `crew conclude`. It opens no PR, so there's nothing for you to review.

```sh
crew new "Try cursor paging" --kind spike --informs 040 --answers <item>   # 040's item it answers
crew ready 041 && crew dispatch 041     # a spike's brief needs Goal, Plan (what to try, a time box)
                                        #   and Acceptance criteria (what would answer it); no Size or risk
crew status                             # 040's row: '2 to learn; 041 working on "Does the API page by cursor?", 042 draft on "…"'
```

- **The lead asks you first**, as for any task, but runs no brief review on a spike: it adds nothing anyone merges. Several spikes can answer one question, one per approach.
- **Each spike names the item it answers**, and `crew new` refuses a spike for a draft without one, or with an item the draft doesn't have or has settled. crew keeps the tie, so `crew status` says which question each spike answers, cut to 40 characters, on the draft's row, the spike's own row and the spikes-to-read line; `crew show 040` lists each item's spikes under it; and a goal lead is sent the item with the spike's report. Spikes opened before crew kept the tie show no question.
- **When a spike reports**, its worker runs `crew hand-over`, which checks its conclusion is recorded and nothing is left uncommitted, and sets it `done`. `crew tick` then removes its worktree and local branch. Read the conclusion and the report with `crew show 041`, or ask the lead, which settles the question with the spikes' conclusions side by side and finishes the brief from them.
- **A done spike waits for you** in `crew status`, like a PR to review, until a lead dismisses it: its project's `spikes to read or dismiss in` line names it, with the question it answers, and its row says `report to read, then crew dismiss 041-try-cursor-paging`. Once the lead has talked the report over with you, or a lead has used it to settle the draft's item, it runs `crew dismiss 041-try-cursor-paging`, and the spike leaves status like any finished task. Nothing else dismisses one.
- **In a goal**, the goal lead opens and readies spikes without parking, and `crew tick` dispatches them like its other tasks and sends the goal lead each report once. A running spike counts toward the goal's `max_in_flight`, and a done one doesn't.
- **A spike stays out of stacks**: its branch never reaches GitHub, so it can't be stacked, and nothing can stack on it: `crew new --on` and `crew set … base` refuse either. A task that `depends_on` a spike waits until it's done.

### Fixes: trace a defect to where it came from

A **fix** is only for a defect live in production: released or deployed, and affecting users now. A bug in unreleased work, one found in review, or polish is a **refine**, which works just like a build. Keeping them apart means each fix marks a defect that got past every check, and its brief says which:

```sh
crew new "Round invoice totals to the cent" --kind fix --fixes 012   # 012 is the merged task that introduced it
crew set 050 missed_by tests            # the check that should have caught it
crew ready 050                          # refuses a fix without fixes and missed_by
```

- **`fixes`** is the merged task whose change introduced the defect, or `unknown` when it predates the ledger or can't be traced (the brief says why). The lead finds it from the code's history.
- **`missed_by`** is one of `brief-review`, `tests`, `pre-pr-review`, `security-review`, `automated-review`, `ci` or `user-review`.
- **The worker proves the defect first**: it commits a test that reproduces it and fails, before the fix commit, which makes it pass. The PR's evidence shows both runs, so you can see the test failed before the fix.

### The Contract: what each component promises

A component's **Contract** lists what it promises whoever uses it, one **obligation** at a time, and ties each obligation to the tests that prove it. It's the convention of [IMP](https://impatientprogramming.org/rules) and of [exhale](https://github.com/tools4imps/exhale-ruby), whose tools read the same files. `crew contract` checks that a repo keeps its Contract. Run it anywhere in a git repo: it needs no crew home and writes nothing, so CI and a collaborator's clone can run it too.

- **Where it lives**: `contract/<component>/README.md`, at the top of the repo, a directory for each component. A component's name is lowercase letters, digits and dashes (`guard`). The rest of the README, such as a paragraph on what the component is for, is yours: the check reads only the obligations.
- **An obligation** is a list line: a dash at the start of the line, the obligation's ID in bold, then a plain sentence about behaviour. The ID is capital letters, then digits, and is unique within its component. The obligation below is named `guard/G7`:

  ```markdown
  - **G7** A path or home it can't resolve blocks the edit.
  ```

- **A tag** is a line that holds only a comment naming one obligation, in a test of any language whose comments start with `//` or `#`. Put it above the test that proves the obligation. A test that proves several gets one line for each. When only some cases of a test prove it, put the tag on those cases, inside the test, so the list doesn't name the whole test for it. When the proof is a check that tests run against each implementation, like the agent Contract's checks in `cmd/crew/agent/contract.go`, put the tag above the check.

  ```go
  // Contract: guard/G7
  func TestGuardBlocksWhatItCantResolve(t *testing.T) {
  ```

  ```sh
  # Contract: guard/G7
  check 'an edit through a symlink loop is blocked'
  ```

- **What it reads**: the whole repo, wherever in it you run the check. It reads the files git tracks and the new ones git doesn't ignore, so a tag in a test you haven't committed yet counts, and one in an ignored file (a build output, a test sandbox, a vendored dependency) doesn't. Markdown files (`.md`, `.markdown`) hold no tags: a `# Contract: …` line there is a heading.
- **What it says**: each obligation with what it promises and the tests tagged for it, then how many have a test, then each problem as `<file>:<line>: <what's wrong>`. It names a test by its tag's file and line. In Go it adds the function the tag is for: the one whose doc comment holds the tag, or `in` and the function for a tag on a case within it. It exits 1 when there's a problem:
  - an obligation with no tag;
  - a tag that names an obligation or a component that doesn't exist;
  - a line meant as an obligation that isn't in its form. Any list item in a component's README that starts in bold is meant as one, so `* **G7** …`, `1. **G7** …`, `- __G7__ …`, `- **g7** …` and `- **G7**: …` are each a problem, never skipped;
  - a line meant as a tag that isn't in its form. Any comment line that starts with `Contract:`, in any case, is meant as one, so `// Contract: Guard/G7` and `# Contract: guard/G7, guard/G8` are each a problem;
  - two obligations with the same ID in one component;
  - a directory in `contract/` with no `README.md`, or with a name that isn't lowercase.
- **What isn't a problem**: a repo with no `contract/` at all, and code that no component's Contract mentions. A Contract grows where work happens, a component at a time, never all up front.
- **Tags are a floor.** The check counts tags, not what the tagged tests cover: a tag above a test that proves half an obligation counts the obligation as kept. Nor does it check that a tagged file is a test: a tag above the code that keeps the promise counts too, and the list shows where it is. Mutation testing, such as [flinch](https://github.com/tools4imps/flinch), is what shows those gaps.

```console
$ crew contract
guard/G7 A path or home it can't resolve blocks the edit.
  cmd/crew/guard_test.go:120 TestGuardBlocksWhatItCantResolve
  tests/guard.sh:84
guard/G12 The names in G9 to G11 match whatever their case.
  cmd/crew/guard_test.go:151 in TestGuardLetsOnlyTheLeadEditMemory
guard/G13 Every role may write in the scratch directories.
  no test
2 of 3 obligations have a test.
contract/guard/README.md:19: guard/G13 has no test tagged for it
crew: the Contract isn't kept: 1 problem
```

## 6. The casual observer on its own

Workers run it automatically before opening a PR. You can also use it anywhere:

- **In any Claude Code session:** `@"casual-observer (agent)" review this branch against origin/main`
- **On a collaborator's PR:** `claude --worktree "#123"`, then ask it to have the casual-observer review the change.

It runs on Sonnet at medium effort on purpose: a smaller model with a narrow context budget is a good stand-in for a teammate skimming the PR. Change `model:` in `~/.claude/agents/casual-observer.md` if you prefer.

## 7. The gardener

Run it by hand a few times before scheduling it, so you can tune how picky it is:

```sh
crew gardener --project isaac-webapp   # reviews commits merged since the last run (first run: 14 days), and the open proposals
crew proposals                          # or ask the lead to summarize them
crew promote 2026-09-29-extract-retry   # turns a proposal into a draft task; the lead then runs intake
```

Proposals live in `~/crew/projects/<project>/proposals/`. The gardener writes at most three per run and skips anything already proposed, accepted, rejected or obsolete. Each run, even one with no new commits, it also reads every open proposal, yours included, against the code and the ledger, and closes each one that's done or superseded as `obsolete`, with the evidence in its Log line: `crew proposals --any-status` lists them, and `crew set <file> status open` reopens one. Two proposals that ask for the same thing both stay open: it names the older in the newer's `duplicate_of`, and `crew proposals` shows the pair for you and the lead to keep one. It starts no session when there are no new commits and no open proposals. It also groups the open nits (small polish with no change of behaviour, often a worker's follow-up) that share an area and a kind into a cleanup proposal, a PR's worth of work under `MAX_PR_LINES`, which names each nit in its `nits` line. A nit is grouped only once, and one with no sibling stays as it is. Promoting the cleanup takes up its nits too: each still open or deferred is accepted for the same task, and `crew promote` lists the ones it took up. One already accepted, rejected or obsolete is left as it was, and the task's Context says to leave its change out.

The same command then runs the misses agent. It reads the tasks merged since its last run where you commented on the PR after automated review had been through it (first run: from the last commit before those 14 days, as for the gardener), sorts each comment as a miss or not, and proposes a fix at the source for the misses: the repo's AGENTS.md, a lint rule, your `~/.claude/CLAUDE.md`, crew's review rubric, worker instructions or brief review instructions, at most three per run. A miss includes you overruling a call crew could have made itself, taking in a finding left for later say, but not a change of mind. Taking in a finding the brief stood in the way of is your own call only when you approved the brief and it's what a gate measures: a check line that dictates a test, or anything in a goal lead's brief, is a miss of the brief review. A proposal for your `CLAUDE.md` or one of crew's files starts `Target: <file>`: it's a change for you to make by hand, not a task, and once you've made it the lead marks the proposal accepted. When no merged task has such a comment, it starts no session.

`crew host up` schedules it (weekly, Monday 06:00). To pause it, `systemctl --user disable --now crew-gardener.timer`, or on a Mac `launchctl bootout gui/$(id -u)/crew-gardener && launchctl disable gui/$(id -u)/crew-gardener`; the next `crew host up` turns it on again.

```sh
journalctl --user -u crew-gardener    # run history; full logs in ~/crew/logs/
tail ~/crew/logs/crew-gardener.log    # on a Mac
```

If your `origin` uses SSH with a passphrase-protected key, the Linux timer won't have your ssh-agent. (A Mac's jobs run in your login session, so they should reach it. [MAC-CHECKS.md](MAC-CHECKS.md) says how to check.) The gardener then warns and reviews your last-fetched `origin/<default>`. Either live with that, or use an HTTPS remote with `gh auth setup-git`.

Proposals aren't only the gardener's. They hold any idea worth keeping that isn't ready to be a task, so it doesn't sit in `crew status` as a draft. Tell the lead "keep this for later: …" and it writes one down; workers do the same with the follow-ups they find. When you ask for one of those follow-ups in the worker's PR, it closes the proposal once the work is done. `crew proposals` shows who wrote each one and, when it's set, what would make it worth acting on; `crew show proposal <id>` prints one. The lead mentions an open proposal when you start a task it touches.

```sh
crew propose "Give each tax jurisdiction a PricingStrategy" --project isaac-webapp --source user \
  --why "Tax inclusion, currency and receipt fields all vary by place; a strategy would keep each place's rules in one class." \
  --revisit-when "a second pricing rule beyond the tax rate varies by place"
```

## 8. Safety model

The crew enforces **where agents edit files** mechanically. For shell commands it gives the lead and workers the same trust as your own sessions in auto mode, and it relies on **instructions** for what they do on GitHub.

| Rule | Enforced by |
|---|---|
| Workers only change files in their own worktree (plus the ledger, temp dirs and tool caches) | `crew-guard` blocks Edit/Write anywhere else, for the worker and any subagent it spawns (the hook is in both `implementer.md` and `worker-settings.json`). Shell commands aren't confined: the implementer's instructions set the same limit, and auto mode's classifier stops risky commands |
| The gardener and the misses agent don't change your code | They run only the read-only commands in `gardener-settings.json` (they may also read task files and memory suggestions with `crew show task` and `crew show memory-suggestions`, and suggest project memory with `crew remember`); anything else is denied without a prompt. `crew-guard` keeps the gardener's edits to the ledger |
| Only you change a project's MCP servers | `crew-guard` blocks every agent's Edit/Write of a project's `mcp.json` and `mcp.local.json`, the lead's included: every lead starts those servers without asking |
| Only you change how a project's sessions are launched | `crew-guard` blocks every agent's Edit/Write of a project's `project.env`, `local.env` and `worker-settings.json`, the lead's included: they set the sessions' permission mode and the commands they may run unseen |
| Only the lead writes a project's memory, when you approve | `crew-guard` blocks workers' and the gardener's Edit/Write of `memory.md`; they suggest with `crew remember`. A goal lead shares the lead's guard role, so for it this is an instruction |
| The lead only edits the ledger | `crew-guard` on Edit/Write, for the lead and its subagents. Its shell commands run in auto mode (`LEAD_PERMISSION_MODE`) |
| On GitHub, workers only push their own branch (and force-push it after a rebase with `crew force-push`, which pushes only the task's branch, only while origin has it at the commit named), open PRs, edit them, post an automated-review summary on each for every pass of automated review, mark it ready after its first hand-over, and publish evidence files for their own task to the project's evidence repo with `crew evidence` | The implementer's instructions, in a bold "On GitHub, you may do exactly this" section. `deny` rules in `config/worker-settings.json` catch `gh pr merge/close/review` and `git push --force`/`-f`/`--force-with-lease` |
| Workers publish only what they saved as evidence | `crew evidence` takes files only from `/tmp/crew-evidence/<project>/<task>/`, symlinks resolved, and only for a task in flight. A worker that copies a file there can still publish it |
| Codex only reads when it reviews | `crew codex` runs Codex every time with the read-only sandbox and approvals off, and none of the MCP servers your Codex config declares, fixed in code. A `deny` rule in `config/worker-settings.json` catches workers running `codex` directly |
| Nobody but you merges, approves, or closes PRs | Agent instructions and those `deny` rules. Branch protection, if you can turn it on, makes it impossible |
| Goal leads only edit the ledger, and never dispatch | `crew-guard` on Edit/Write, as for the lead. Their dispatches go through `crew tick`, which runs `crew dispatch` |
| Your review capacity isn't exceeded | `crew dispatch` enforces `MAX_WORKERS`, and a goal's `max_in_flight` for its tasks, for the lead and for `crew tick` alike |

The GitHub rules are instructions, not mechanical limits. Parsing shell commands to enforce them can't be made complete, so the crew doesn't try. The `deny` rules catch honest mistakes, not an agent that is trying to get around them. Every GitHub action happens under your account, so treat the crew like a junior teammate with your credentials.

Nothing runs in Claude Code's sandbox, and the network isn't restricted. Workers can reach any host and the local services your tests use (Postgres, Redis, docker). The sandbox was tried and dropped: on Linux it blocks `localhost`, which broke test suites that need a local database. See "Bash: no sandbox" in `ARCHITECTURE.md`.

## 9. Configuration reference (`config/crew.env`)

Set these in `config/crew.env`; the defaults below come from `config/defaults.env`.

| Key | Default | Meaning |
|---|---|---|
| `MAX_WORKERS` | 3 | Tasks with a call running at once, across every project. Only `crew dispatch` checks it, so a review round or another call of a task already under way may go past it |
| `GOAL_MAX_IN_FLIGHT` | 3 | A goal's dispatched, unmerged tasks, including open PRs and each task of a stack, for a goal that doesn't set its own `max_in_flight` |
| `BRANCH_PREFIX` | `agent/` | Prefix for task branches |
| `WORK_ROOT` | `~/agent-work` | Where worktrees live |
| `WORKER_PERMISSION_MODE` | `auto` | `auto`, `acceptEdits`, or `default` |
| `WORKER_AUTOCOMPACT_WINDOW` | `400k` | How full a worker's conversation gets before Claude Code compacts it: 100k to 1M tokens, or `auto` for Claude Code's default (about 967k on a 1M model). Applies to workers started after you change it |
| `LEAD_PERMISSION_MODE` | `auto` | For `lead` and goal leads: `auto`, `acceptEdits`, or `default` |
| `PRE_PR_REVIEW` | `yes` | Default for new tasks: the worker's `/simplify` and casual-observer passes before the PR (`no` skips both, unless the task is high risk) |
| `PR_MODE` | `draft` | Default for new tasks: `draft`, `ready` (a draft until its first hand-over, then marked ready), or `none` (push only) |
| `REPLY_TO_THREADS` | `yes` | Workers reply to your review comments: in the thread, or quoting a conversation comment or review summary |
| `PR_CONVENTIONS` | `crew` | Whose conventions a project's PRs follow: `crew`'s (see [What a worker's PR looks like](#what-a-workers-pr-looks-like)), or `repo` for the repo's own, with no Evidence list added (see [A repo with PR conventions of its own](#a-repo-with-pr-conventions-of-its-own)). Set per project |
| `MAX_REVIEW_ROUNDS` | 4 | After this many rounds of your review, crew warns, and your lead tells you what's behind them (the brief or the design) and a way out; rounds that only report red CI or a conflict don't count |
| `MAX_CI_FIXES` | 2 | How many times a worker is sent red CI on its PR that its branch caused; past it, the task waits on you. `0` turns CI handling off |
| `AUTO_REVIEWS` | 3 | Most automated reviews a worker runs on its PR before it's yours; `0` turns automated review off. Often set per project, and the lead can turn it off for a task (`auto_review: no`) |
| `REVIEW_SUMMARY` | `yes` | Whether each pass of automated review ends with a summary comment on the PR; with `no`, the reviews run just the same and the PR gets no comment for them. Set per project |
| `MAX_PR_LINES` | 1000 | Lines added plus removed past which the lead splits a task at intake, and a worker asks whether to split its branch, before it opens a PR or when its automated review doesn't settle. The gardener keeps each cleanup proposal under it. `0` sets no limit for any of them |
| `CODEX_REVIEW` | `no` | `yes` adds Codex to automated review, beside the reviewer agent (see [Codex in automated review](#codex-in-automated-review)) |
| `CODEX_MODEL` | `gpt-6-astra` | The model Codex reviews with |
| `CODEX_MODEL_EFFORT` | `xhigh` | Codex's reasoning effort (`model_reasoning_effort`) |
| `AUTO_REVIEW_REBUTTALS` | 2 | Rounds between Codex and the reviewer agent in each review: `0`, `1` or `2`. With 1, a refutation made in round 1 can't be answered: round 1 is when each first sees the other's findings, so the answer would come in round 2 |
| `SENSITIVE_PATHS` | empty | Git pathspecs, space-separated: a task whose branch changes a matching file becomes high risk (see [Risk tiers](#risk-tiers-what-look-each-pr-needs)). Set per project |
| `EVIDENCE_REPO` | empty | A GitHub repo, as a git remote URL like `REMOTE`, that workers publish screenshots and other evidence to, to show them in their PRs (see [Screenshots in PRs](#screenshots-in-prs)). Set per project |
| `KEEP_LOADED` | empty | Plugins, skills and MCP servers of yours that a project's sessions keep, space-separated, and `claude.ai` for your connectors (see [What crew's sessions load of yours](#what-crews-sessions-load-of-yours)). Set per project |
| `WORKTREE_COPY` | empty | Gitignored files copied into each new worktree |
| `WORKTREE_TOOL` | `git` | How task worktrees are created and removed: `git` or `worktrunk` (runs the repo's `wt` hooks). Usually set per project |
| `GARDENER_LOOKBACK` | `14 days ago` | First-run range for a project |
| `GARDENER_MAX_TURNS` | 400 | Turn limit for a gardener run, and for the misses agent's, 1 or more: the gardener reads every open proposal each week |
| `WRAP_UP_SECONDS` | 180 | How long `crew pause` and `crew upgrade` give workers and goal leads mid-turn to note where they are and end their turn, before they stop them. Crew-wide: `config/crew.env` only |

Per-project overrides go in `projects/<project>/project.env`. `crew config` shows the effective values, and `crew config --task <task>` those a task's worker gets. Per-project additions to the worker settings go in `projects/<project>/worker-settings.json`.

Permission rules for each kind of session are in `lead/.claude/settings.json` (the lead and goal leads), `config/worker-settings.json`, and `config/gardener-settings.json`. Add `allow` rules there if a worker keeps stopping for a command you're happy to allow, such as your test runner under `default` mode.

To change agent behaviour, edit `~/.claude/agents/*.md`; running sessions pick up changes within seconds.

**MCP servers.** Workers and goal leads get every MCP server configured for the repo they run in: its `.mcp.json`, plus your local-scope servers. A browser or an error tracker set up for one project is there for that project's crew and no other, with nothing to change in the crew. The lead doesn't run in a repo, so it gets none of a repo's own servers. Servers that a project's lead should have too, such as its tracker, go in the project's `mcp.json` (see [MCP servers for one project](#mcp-servers-for-one-project)). Their calls go through auto mode's classifier like shell commands. Your user-scope servers and claude.ai connectors reach a project's sessions only when its `KEEP_LOADED` names them (see [What crew's sessions load of yours](#what-crews-sessions-load-of-yours)). To keep one project's workers off a server of the repo's, add a `deny` rule such as `"mcp__sentry"` to `projects/<project>/worker-settings.json`, or `"mcp__*"` for all of them.

## 10. Troubleshooting

- **A command says crew runs on another machine.** This machine doesn't hold the lease, so it only reads. Run `crew host` to see who does, and `crew host up --take` to move the crew here.
- **`crew upgrade` stopped on a conflict.** An edit you made to crew's own files (an agent prompt, say) conflicts with the new version. Resolve the files it lists, `git -C ~/crew commit`, and run `crew upgrade` again, which lifts the pause; or `git -C ~/crew merge --abort` to stay on the old version, and `crew resume --project <p>` for each project it names (not `--all`, which would lift your own pauses too). The crew stays paused until you do one or the other. While the merge is open, git won't take the crew's ledger commits: each change stays in the files, `crew` warns, and the next commit after the merge takes it. Don't leave it open long.
- **A task can't go back to `pr-open` after an upgrade.** Every move to `pr-open` goes through `crew hand-over`, which checks the task each time. A task dispatched before your home had `crew hand-over` has no evidence, so its next return, after a review round, a restack or a question you answered, is refused until its worker records evidence for each acceptance criterion; the lead resumes it with a note saying so. A task whose acceptance criteria aren't `- ` items is refused too, and that one is the lead's to fix: it rewrites them as `- ` items, keeping their words, and hands over again. A task with a PR and no recorded automated review is refused too, while `AUTO_REVIEWS` is above 0 for it, even one opened while it was 0: its worker runs a pass, or the lead lets a task that isn't high risk through with `crew set <task> auto_review no`. Until then the task stays where it was, and its PR on GitHub is unchanged.
- **`crew tick` says it stood down.** Another machine took the lease. This one's timers are off and its workers stopped, unless it warns that it couldn't list them: then stop them in `claude agents`. If it says it kept work on a `lost/…` branch, those are ledger changes origin never got: compare them with `git -C ~/crew log -p lost/…` and copy over what matters on the machine that runs the crew.

- **`crew dispatch` says it couldn't start the worker.** It prints Claude Code's own output.
  - A trust error means `~/agent-work` hasn't been trusted yet; run `claude` once there.
  - A message about being inside another Claude Code session shouldn't happen, because `crew` strips `CLAUDECODE` before launching. If you see it, run the dispatch from a plain shell, outside Claude Code, to confirm.
- **Workers keep sitting in Needs input.** They're waiting on permission prompts. Use `WORKER_PERMISSION_MODE=auto`, or add `allow` rules to `worker-settings.json`.
- **`crew dispatch` says `wt` couldn't create the worktree.** It shows the end of the hook log, or says that `wt` ran past its 15 minutes and was stopped; the full output is in `~/crew/logs/worktree-<project>-<task>.log`. If the hooks need approval, run `wt config approvals add` in the repo. If a hook failed partway, fix the cause, remove the half-made worktree with `wt remove ~/agent-work/<project>/<task>`, and dispatch again. `crew dispatch` refuses to reuse a worktree it never finished setting up.
- **`crew dispatch` says `wt` put the branch somewhere else.** The branch already has a worktree outside `~/agent-work` (see `wt list`). Remove that worktree, or dispatch a task with a different branch.
- **`crew cleanup` (or the tick's news) says a worktree stays because a worker is still running.** Cleanup stops a task's worker before removing its worktree, and that worker's process didn't close within 10 seconds. The worktree stays, and the next tick tries again. To finish it now, stop the session in `claude agents`, then run `crew cleanup TASK`.
- **`crew cleanup` says a worktree stays because the task's driver is still running, or a call it started.** The driver ends the call itself once it sees that the task was merged or abandoned. The next tick then cleans up a merged task. For an abandoned one, run `crew cleanup TASK` again. `--force` doesn't override this.
- **A goal lead shows as `blocked`** in `crew status` or agent view. Its session needs you, most likely for a permission prompt (a tracker's MCP tool, say). Answer it with `claude attach <job>`. To stop that prompt coming back, add an `allow` rule for the tool to `lead/.claude/settings.json`.
- **`crew tick` says a goal's input waits for its goal lead.** The goal lead is mid-turn, often while it works through the goal's items at the start. Your note is recorded under the goal's Decisions; the tick sends it once that turn ends.
- **`crew` says a task has no `base_sha`.** The task was dispatched before `crew` recorded one, and its parent's branch is already gone from `origin`, so `crew sync` couldn't work it out. Find the last commit of the parent's in the task's branch (`git log` in its worktree) and run `crew set TASK base_sha <sha>`.
- **`crew` says a task's branch looks restacked already.** The worker rebased but didn't record the new base. If the PR and branch look right, run the `crew set TASK base …` it suggests.
- **`crew followup` refuses without a note, or with `--fresh`.** It only sends a note. `crew tick` sends a task's review rounds, and crew chooses when a worker starts a fresh session.
- **`crew goal note` or `crew tick` says a job is still running, so crew sent it nothing.** `crew` resumes a session, or starts a fresh one in its place, only once its process has closed: resuming it while it's open would start a copy, and a fresh session would work beside it in the same worktree. That includes a change of model, effort or settings, the worker after a restack, and a worker idle for over an hour with a big context. Either the job had just started a turn, perhaps on input sent a moment before, or it was idle but didn't close when `crew` stopped it. A review round, a restack or a goal note stays in the ledger, and `crew tick` sends it once the process closes. If `claude agents` shows the job idle and it stays open, stop it there, then run the command again.
- **`crew tick` says Claude Code started a copy of the session.** Claude Code couldn't continue the session in place; its `note:` line says why. `crew` resumes only a session whose process it has closed, so the process opened again in between. `crew` records the copy, so later followups continue from it; close the old session in `claude agents`.
- **`crew goal start` or `crew tick` says it can't confirm a job started.** The job didn't report its session within 30 seconds. Look it up in `claude agents`. If it's running, find its session ID there and record it under the key the message names.
- **The lead or a worker ignores a change you just installed.** A resumed lead (`lead -c`) keeps the agent instructions it started with until it's compacted: start a fresh `lead`, or run `/compact` in it. A worker's running call keeps what it started with too. Its next driver sees the change, and starts a fresh session.
- **A worker's context keeps growing over review rounds.** Each of the worker's calls continues the same conversation, so it carries the earlier rounds, unless the worker has been idle for over an hour with 100k tokens of context or more: then it starts a fresh one. Claude Code compacts a worker once it reaches `WORKER_AUTOCOMPACT_WINDOW` (400k tokens by default), and the worker then rereads its task file.
- **`crew doctor` says a settings file doesn't run crew-guard.** The `hooks` block of `lead/.claude/settings.json` or `config/worker-settings.json` in your home has gone, perhaps in an edit or a merge. Restore it from git (`git -C ~/crew diff`). Until then the guard still covers the lead and workers themselves, but not the subagents they spawn.
- **A timer's log says `'gh' is required but not installed`** (or `claude`). A service doesn't read your shell config, so it only has the `PATH` set in its unit (or, on a Mac, its plist). The units already look in mise's shims (`~/.local/share/mise/shims`). Run `crew doctor` to see what it can't find, then add that directory with `systemctl --user edit crew-tick.service`:

  ```ini
  [Service]
  Environment=PATH=%h/crew/bin:/path/to/the/tool:%h/.local/bin:/usr/local/bin:/usr/bin:/bin
  ```

  `crew install` never touches that drop-in. On a Mac, add the directory to `PATH` in the job's plist in your home instead (`~/crew/launchd/crew-tick.plist`), commit it and run `crew install`; `crew doctor` names the file.
- **The agents don't seem to follow AGENTS.md.** See section 4: usually a `CLAUDE.md` or `CLAUDE.local.md` is taking precedence.
- **Hooks don't seem to fire.** Run `claude --debug`. The guard blocks any edit whose path it can't work out, and blocks every edit when `bin/crew` can't get its binary.
- **`crew` says it couldn't download crew `<version>`.** `bin/crew` fetches the binary for your home's `VERSION` from that version's release the first time it runs. Check that the machine is online and that the release exists on GitHub with a binary for your machine (`uname -s`, `uname -m`). After a `crew upgrade`, the binary is already there.
- **`crew` says a settings file has an unexpected line**, naming the file and line. crew reads `config/crew.env`, `project.env` and `local.env` as `KEY=value` lines (quotes, `$VAR`, `${VAR}` and a trailing `# comment` are fine) without running them, so anything else, like `$(…)` or `export`, is refused. Rewrite that line as a plain value.
- **`crew` says it couldn't list the sessions with `claude agents`, or couldn't read what it listed.** Without the listing, crew can't tell which sessions are running, so it touches none: `crew nudge`, `crew goal followup`, `crew goal done`, `crew goal abandon` and `crew host down` refuse, `crew cleanup` leaves the worktree, `crew goal note` records what it was given for the tick to send, and `crew tick` records your comments, red CI and conflicts, and dispatches, but sends goal leads nothing and cleans nothing up. `crew status` shows each goal lead's state as unknown, and says why. Run `claude agents --json --all` to see what fails. `claude agents --json` is part of a research-preview feature: if its output format changed, the fix goes in `listAgents` in `cmd/crew/sessions.go`.
- **A command says `crew: stopped '<call>': it ran past its <limit> limit`.** Every `git`, `claude`, `gh`, `wt` and `codex` call crew makes has a time limit fit to what it does, from 30 seconds for `claude agents` and a minute for a git call that runs no hook, to an hour for a Codex review. A git call that can run one of your repo's hooks, such as a commit, a push or a worktree's post-checkout, has 15 minutes (`cmd/crew/calls.go` lists them). Only the `claude` you answer at the terminal, in `crew lead` and `crew host up`'s trust prompt, has none. crew stopped the call and went on as it does when that call fails: usually the network or the service was down, and the next run works. `crew status` gives GitHub 4 seconds, then shows your PRs as the last sync recorded them. If it happens every time, run the call by hand to see where it waits. A `claude --bg` that's stopped may have started its session all the same, so crew starts no other in its place: look for it as the entry above on a job crew can't confirm says.
- **`crew tick` says it ran past its 30m limit, so crew stopped it**, naming the steps and calls it stopped. The next tick runs as usual. If it happens tick after tick, run the step it names by hand (`crew sync --all`, say) to see where it waits.
- **Something looks wrong in the ledger.** It's a git repo: `git -C ~/crew log -p`.

## 11. What was and wasn't verified

**Verified:**
- The agent files pass `claude plugin validate`, and every CLI flag `crew` uses was checked against `claude --help` on 2.1.283. That check caught `--add-dir` being variadic, so it is never placed right before a prompt.
- `crew` passes `go vet` for Linux and macOS and its Go unit tests (front matter, settings files, the guard's table, resolution, statuses against `LEDGER.md`, each launchd job against its systemd unit, and reading `ps` and `lsof` output), which CI also runs on macOS; `bin/crew`, `bin/crew-guard` and the test suites pass shellcheck.
- A separate reviewer agent audited the bundle. The bugs it found were fixed and added to the regression suites below.
- `crew guard`: the write-guard allow/block table for worker, lead and gardener paths, including through the hook in the lead and worker settings files. Checks that no settings file turns the sandbox on, that the lead and workers default to auto mode, that they have no tool allowlist hiding MCP servers, and that the worker's `allow`/`deny` rules match its instructions.
- `crew`: end-to-end checks in a crew home made from a copy of the repo, against scratch git repos, with stub `claude`, `gh` and `wt` binaries. They cover:
  - branch names chosen with `--branch` (validated, prefixed, made unique), ready checks, dispatch, and dependency gating;
  - worker-side updates from inside a worktree;
  - feedback rounds, which skip the worker's own replies and comments in unsubmitted reviews, and put collaborators' comments under Open questions instead;
  - requests for another pass of automated review: your `crew review` comment and `crew review`, each a line in a round, and one summary comment per pass;
  - `crew tick`: recording a round while the worker is busy and sending it once it's free, with any rounds before it, including to a worker that asked you a question, marking a task waiting on you, restacking once and only once, cleaning up merged tasks, and never running twice at once;
  - followup: refusing while a worker is busy, continuing one that ended its turn on a question, never resending an old round, resuming, and falling back to a fresh worker;
  - replies: to thread roots, quoting conversation comments and review summaries, and refusing comments from other PRs; sync, cleanup (ending a background process left running in the worktree, and only that), the gardener, and promoting proposals;
  - `crew evidence`: refusing without `EVIDENCE_REPO`, publishing a task's files in one commit under its folder and printing links pinned to it, and two tasks publishing at once;
  - `WORKTREE_TOOL=worktrunk`: dispatch and cleanup through `wt`, stopping on unapproved hooks, the ledger unlocked while hooks run;
  - project memory: suggestions written and counted in `crew status`, the memory printed with its header, and the SessionStart hook's output for each kind of session, and its exit 0 whatever it's given;
  - per-project worker settings: merged in, and unable to override a shipped value or drop a `deny` rule;
  - each worker, goal lead and gardener getting its own project and the home in its settings' `env`, whatever project the command that started it was for;
  - per-project MCP servers: workers and goal leads started with the project's `mcp.local.json`, filled in from `local.env`, git-ignored and private, and resumed without flags after it's rebuilt; a broken `mcp.json` stopping only its project's dispatches;
  - goals: starting a goal lead in its own checkout, tasks joining a goal, `crew tick` dispatching a goal's ready tasks (holding one back for a cap, saying why, a goal's `max_in_flight` among them, counting every task of a stack), sending the goal lead your notes and its workers' questions only once, and closing, reopening and abandoning a goal;
  - stacked tasks: `--on`, dispatch once the parent has handed over, sync reporting a moved or merged parent, `crew restack` through a real squash merge and rebases of a three-task stack, and a PR that targets a branch other than its task's base retargeted, by itself or with a rebase, and tried again when GitHub refused it;
  - the home: settings layered from `defaults.env`, `crew.env` and `project.env`, the ledger pushed to a bare origin in the background (rebased over commits from elsewhere), agents' own edits committed by the hook, `crew checkout`, and tasks that moved here getting their worktrees back and fresh workers.
- Checks of a machine and its home, in fake `HOME`s: `crew install` (a fresh install, an unchanged re-run, an installed agent edited in place, a stray file where a link goes, new and dropped files, the fish files an older install shipped, skipped components, a home outside `~/crew`); the lease between two machines (claims, `--take`, a lost lease, the old machine standing down, a handover that has to rebase); `lead`, run in bash through its link: its project scope, and the MCP servers it syncs, then switches off for one project; `crew setup` against a fake public repo; `crew upgrade` to a release tag, a release whose binary isn't up yet, its confirmation, the pause it makes and lifts, and a conflict; and `bin/crew` downloading a missing binary, failing to, and fetching another version.
- The fish completions were checked with fish 3.7.

**Not covered by the tests:** how Claude Code and the other tools crew relies on behave in a live session, and on a Mac anything beyond `go test` (the shell suites run only on Linux). What crew assumes of each is under "Assumptions about outside tools" in `ARCHITECTURE.md`, a place to start when something doesn't work as this guide says. Before handing a worker real backlog work, try a tiny, low-stakes task (a typo or a log message) through the whole loop, including one review round.

## 12. Uninstall

```sh
crew host down                       # releases the lease and turns the services off; if it refuses
                                     # over unpushed work, push it, or use --force to drop it
rm ~/.claude/agents/{lead,implementer,casual-observer,brief-reviewer,reviewer,gardener,misses,goal-lead}.md
rm ~/.local/bin/{crew,lead} ~/.config/fish/completions/{crew,lead}.fish
rm -r ~/.config/fish/completions/crew
rm ~/.config/systemd/user/crew-{gardener,tick}.{service,timer}
rm ~/Library/LaunchAgents/crew-{tick,gardener}.plist      # on a Mac, instead
# Remove env.CREW_HOME from ~/.claude/settings.json.
# ~/crew and ~/agent-work hold your history and any unmerged work: remove them deliberately.
# Your private repo on GitHub keeps the ledger until you delete it.
```
