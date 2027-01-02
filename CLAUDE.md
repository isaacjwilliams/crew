# agent-crew

Source for a personal Claude Code agent setup: eight agent profiles (lead, goal-lead, implementer, casual-observer, brief-reviewer, reviewer, gardener, misses), the `crew` CLI (Go, in `cmd/crew/`) with its write guard, the `lead` command, fish completions, systemd units and their launchd twins for a Mac, and the lead's settings in `lead/`. This checkout becomes the public repo once the user publishes it. A person's *crew home* (`~/crew`) is a private copy of it, made by `crew setup`, which adds their ledger and pulls new versions from here with `crew upgrade`. Development happens here; a home only takes changes from upstream.

Read the [design principles](ARCHITECTURE.md#design-principles) before any structural change. `ARCHITECTURE.md` says what crew is and holds those principles, and nothing else; the code, its comments and its tests say the rest. `SETUP.md` is the setup guide; `tests/README.md` explains the test harness.

## What crew is for

crew is built around its user's review queue: they never face more PRs than they chose to, and each one meets an objective they approved.

**A change that weakens any of the [design principles](ARCHITECTURE.md#design-principles) in `ARCHITECTURE.md` needs the user's say first. Raise it before writing the code.**

The README's pitch rests on these principles in particular:

- review capacity caps the work (5);
- the objective is approved before code (4);
- only the user merges (6);
- nothing coordination-related touches the shared repo (1);
- a plain-text ledger in a private repo (2);
- one machine at a time (8);
- plain words (9);
- small and quiet (10).

## Safety rules for working in this repo

- **Edit sources here, never the installed copies or a live home**: `~/.claude/agents/`, `~/crew/`, `~/.local/bin/`, `~/.config/fish/`, `~/.config/systemd/user/`, `~/Library/LaunchAgents/`.
- **Don't run `crew setup`, `crew install`, `crew host …` or `crew upgrade` against the real HOME unless the user asks.** They change the live setup on this machine, its GitHub repos or its lease. The tests run them under a fake HOME, which is fine.
- **Never push this repo, or create GitHub repos,** unless the user asks: nothing here is public until they publish it.
- **Don't touch `~/crew` or `~/agent-work`.** They hold live task state and unmerged work.
- **Don't run this checkout's `bin/crew` outside the tests.** It would take this checkout as its home (or the real `~/crew`, when `CREW_HOME` is set) and write a ledger there. Exercise the Go code through the tests (`tests/run.sh`, `go test ./...`).
- **Never push a tag or create a release** unless the user asks: a pushed `v*` tag publishes a release that every home upgrades to.
- **Never start real model sessions** (`claude -p`, `claude --bg`, `claude --agent …`) to test changes. The shell suites use stubs in `tests/stubs/`; Go tests use the fakes in `cmd/crew/fakes_test.go`. `claude plugin validate` is fine: it's static. The one exception is recording real Claude Code for tests to replay:
  - **What records what:**
    - `go test ./cmd/crew/agent/claude -record` records `agent/claude`'s cases, on Haiku. One recording may run a Sonnet subagent under a Haiku main call, to record a subagent's usage per model.
    - `go test ./cmd/crew -run '^TestTheEvidenceJudgeFollowsEachRule$' -record` records the evidence judge's decision on a case for each rule of its prompt, on the model crew asks (Sonnet).
  - **When:** each case is declared in the test that checks its recording. Without `-record`, a recording that's missing, or that no longer holds what crew sends, fails its test with the command that records it; with it, only those are recorded. No test or suite passes `-record`.
  - **The judge's cases:** whoever changes what crew sends the judge, its prompt say, records its cases again, once. If a fresh recording gets the wrong decision, change the prompt; don't record again hoping for a different answer.
  - **Forcing it:** to record a current recording again on purpose (after a new Claude Code, a changed step trigger or a changed profile in `agents/`), delete its directory under the package's `testdata` and run the command its test then gives. Recording several cases at once can take longer than `go test`'s 10-minute `-timeout`.

## Verify every change

```bash
tests/run.sh            # must pass before a change is done
```

Developing crew needs Go (see `go.mod`); running it doesn't. `tests/run.sh lint` runs `gofmt`, `go vet` (for Linux and macOS) and `go test ./...`.

CI runs every suite on each pull request and push to `main` (see `tests/README.md`), but its runner has neither claude nor fish, so lint skips their checks there: run `tests/run.sh` yourself too.

- Add or update a test for every bug fix and behaviour change, and put it at the narrowest layer that exercises the code responsible. Make sure the new test fails without the change it covers.
  - **One owner:** each behaviour has one test that owns it, with one clear reason to fail. Don't test it again at another layer, and don't repeat a matrix of cases at the unit and the end-to-end layer.
  - **Go tests by default:** branches and edge cases (front matter, settings files, the guard's table, stacks, and a command's decisions too) are focused Go tests. A command that runs `claude`, `gh`, `wt`, `codex`, `rex` or `tmux` is tested with the seam's fakes (`cmd/crew/fakes_test.go`, `newTestCrew`), on real git in a temp repo. A focused test may use real supporting objects, such as a real git repo or ledger file. No Go test puts a stub tool on `PATH`.
  - **A shell check only for what genuinely can't be tested with Go.** No kind of check is known to need shell. Each new shell check has a comment above it that says why Go can't show it. Needing crew as a process isn't by itself a reason: a Go test can start its own test binary again, in a mode that `TestMain` (`main_test.go`) gives it, as `tickAsCrew` does for `crew tick`. Another command needs a mode of its own, with any fakes it uses. The suites still hold checks of these kinds, but new ones go in Go:
    - A command's new behaviour is tested in Go.
    - A check that prompts, settings and code agree is a Go test.
    - A check of the guard run as a hook is a Go test, unless that comment shows what Go couldn't do.
  - **A regression test runs the production path** through the component that caused the defect, never a stub of the behaviour under regression. The fakes stand in for outside tools, never for crew's own code that caused the bug. It asserts the changed output, state or side effect, not only that the code ran.
  - **An existing shell check, in any suite, that covers behaviour you change:** delete it if a Go test, one you add for this change included, shows the same thing and no later check relies on it. (`crew-e2e.sh` is one long script, so a later check can rely on what an earlier one set up.) Otherwise update the check in place so it stays true, and put your new branches and edge cases in Go without repeating what it asserts. When you delete a check with a `Contract:` tag, tag the Go test with that obligation. Leave checks of behaviour you don't change to item 17 of `plans/review-findings.md`.
- The guard's Contract, `contract/guard/README.md`, lists what `crew guard` promises, one obligation a line. A test that proves an obligation has a `// Contract: guard/G7` or `# Contract: guard/G7` line above it. When you change what the guard promises, change its obligation and the tests tagged for it together. `tests/run.sh contract` runs `crew contract` on the checkout, and fails on an obligation with no test or a tag that names none.
- After changing an agent file, `claude plugin validate agents` must pass. It runs as part of `tests/run.sh lint`.
- For changes that depend on live Claude Code behaviour (background sessions, resume, hooks firing, AGENTS.md loading), tell the user a live smoke test is needed. List exactly what to try.

## Conventions

- **Shipped code** is Go, on the standard library, Charm's bubbletea, lipgloss and bubbles for the live views, and invopop/jsonschema for the worker steps' schemas (`worker.Schema`), plus three `sh` files in `bin/` (the launcher `crew`, the hook forwarder `crew-guard` and the `lead` shim) and the fish completions.
  - Runtime dependencies are git, gh, claude and curl (the launcher fetches the binary with it). Go is needed only to develop crew, never to run it. Don't add other Go modules, Python or Node. invopop/jsonschema brings four indirect ones (`bahlo/generic-list-go`, `buger/jsonparser`, `pb33f/ordered-map/v2` and `go.yaml.in/yaml/v4`); only `worker.Schema` imports it.
  - `gofmt` and `go vet` are the Go lint. Keep shellcheck clean at `-S warning` for `bin/` and `tests/`.
  - Linux is the reference, and crew runs on macOS too. Code that runs a system's own tools goes in a `_linux.go` file with a `_darwin.go` beside it; the parsing and choices around it go in a neutral file, so `go test` on Linux covers them. The shell suites are Linux-only; CI runs `go test` on macOS.
  - **Services** are `systemd/` units on Linux and `launchd/` plists on a Mac, one plist per `.service`. `services_linux.go` and `services_darwin.go` define the same functions and are the only places crew runs `systemctl` or `launchctl` for its services (`cmd/crew/proc` runs `systemd-run` and `systemctl` for a group's scope); callers never branch on the system. A change to a unit needs the same change to its plist: `services_test.go` checks that they agree.
  - Binaries are never committed. A release's workflow builds them (`.github/workflows/release.yml`), and `bin/crew` downloads the one for the home's `VERSION` into the gitignored `bin/release/`.
  - A command returns its refusal as an error: `fail` (exit 1), `notYet` (exit 4, a dispatch that only has to wait; `crew cleanup` also exits 4 (`exitNotYet`) for a task it leaves, which tick reads) or `exitQuietly(code)`. `warn` is for what doesn't stop it.
- **Operations:** a command that other crew code calls directly (`crew status`'s live view, or `crew tick`) is an operation. Follow the comment at the top of `cmd/crew/operation.go`: on its path, report through `c.warn` and `c.printf`, never `warn` or `fmt.Print`, and return what happened as a value.
- **`crew tick`** only does what other `crew` commands do, a step at a time, so a step that refuses, fails or crashes skips itself and not the rest. Give it new duties as `crew` commands first.
  - It calls `crew sync`, `mcp sync`, `feedback`, `ci-fix` and `catch-up` as operations (`callStep`). It tells of the rounds and questions that `feedback`, `ci-fix` and `catch-up` return, and shows only the warnings and errors of `sync` and `mcp sync`. Add a new step this way.
  - `crew cleanup`, `dispatch`, `goal followup` and `goal done` still run as processes of their own (`step`).
  - It starts two it doesn't wait for: `crew drive` (`startDriver`) and `crew evidence --push` (`tickEvidence`).
- **`crew`** has one `cmd…` function per subcommand. A new subcommand goes in a file of its own, `cmd/crew/cmd_<name>.go`, with its tests in `cmd_<name>_test.go`, so two branches that each add one change no line in common. It also needs:
  - an `init` just above its function that adds it with `addCommand` and its `crew help` entry with `addHelp`. The entry's `section` and `order` place it: a section lists its entries by `order`, then by usage. Existing entries are 10 apart, so give it an `order` between those of the two entries it goes between;
  - its fish completions, in a file of its own, `fish/completions/crew/<name>.fish`, even when it completes nothing: fish offers those files' names as crew's commands.
- **Records, not wording:** crew decides from typed records that its own commands wrote. It never decides from the words in a ledger file, whoever wrote them: an agent, a person or crew itself.
  - **A new fact crew needs** is a record that a crew command writes (see "A new record kind" below). Don't read it from a line in a file, don't add a front-matter key to task files, and don't write a copy of a recorded fact into one.
  - **Text crew may still handle:** it may count the parts of a brief without reading what they say (`## Goal` holds something, each criterion is a `- ` item), write lines for people that it never reads back, and pass text on, a brief into a prompt say, without deciding anything from it.
  - **The exceptions still open.** Don't copy them:
    - crew decides from front-matter keys, which agents can edit, `status` above all. The proposal "Task files hold only context: retire front matter and crew's copies of recorded facts" is to end that.
    - `Task.ReviewRuns` (`review_runs.go`) reads review steps' counts from Log lines. Only its test calls it.
    - `questions.go` and `askOnce` (`cmd_feedback.go`) find a question's item under Open questions by the `(question <id>)` ending it: to tick or annotate it, and to see whether it still needs writing.
    - `userChecks` (`record_user_check.go`) finds the criterion a user check covers by the words of the criterion's first line.
    - `crew migrate` reads old prose on purpose, to turn it into records.
- **Ledger files:**
  - Front matter stays flat `key: value` (there's no YAML parser).
  - `## Log` stays the last section of task files.
  - A status is a value of `Status` in `task_status.go` or `GoalStatus` in `goal.go`; `crew help` says what each means, from the map beside its list.
  - **A new record kind** gets files of its own and changes no shared list, so two branches that each add one merge cleanly (see the comments at the top of `records.go`). It needs:
    - `cmd/crew/record_<kind>.go`, holding:
      - its payload type, whose doc comment says what the kind means and which command writes it;
      - an `init` that registers it with `registerPayload`, and its `crew show` section with `registerView` if it has one;
      - its `check`, and the `adds`, `names`, `settles` and `lines` methods its link to an item needs;
      - its accessor, `func (r Record) <Kind>() *<Kind>`, for the code that decides from it;
    - `cmd/crew/record_<kind>_test.go`, asserting each of its refusals with its full message.

    No doc lists the kinds one by one, so it needs no line in one.
  - **A new migration step** needs no doc line: no doc lists the ledger formats one by one. Its function's comment says what it moves, and how a second run carries on after one is cut short.
- **Settings files** (`*.env`) are shell-style but parsed, not sourced (`env.go`): `KEY=value`, quotes, `$VAR`, `${VAR}` and a trailing `# comment`. Anything else is an error naming the file and line. Keep `config/defaults.env` and `templates/crew.env` within that.
- **Safety boundaries**:
  - The lead, goal lead and implementer have no `tools:` allowlist, only `disallowedTools`, so they get whatever MCP servers their session has. Workers and goal leads run in the repo, so that's its `.mcp.json`. The lead runs in `lead/`, so it never gets a repo's servers. Every session gets your user-scope servers, and a project's sessions get the servers its `projects/<p>/mcp.json` declares (`cmd_mcp.go`): its workers and goal leads through `--mcp-config`, every lead through `lead/.mcp.json`, minus the other projects' for a lead on one project. Every lead starts those servers without asking, so the guard blocks every role, the lead's included, from editing a project's `mcp.json` or `mcp.local.json`; keep it that way. Never add project-specific tools to an agent file. Because they can spawn subagents, their guard hook (`bin/crew-guard`) lives in `lead/.claude/settings.json` and `config/worker-settings.json` as well as the frontmatter; keep both. Goal leads run with the lead's settings minus `agent`.
  - `crew guard` only checks Edit/Write paths, and blocks whenever it can't work out where a path leads. Don't add shell-command parsing back: it can't be made complete. Bash is governed by the permission mode (the lead and workers run in `auto`, like the user's own sessions), the `allow`/`deny` rules in `config/*-settings.json`, and the agent prompts.
  - No Claude Code sandbox. The user dropped it: on Linux it blocks `localhost`, so test suites that need a local database broke, and exempting them left little of it. Don't add it back unless the user asks. Leave the network open.
  - A project's `projects/<p>/worker-settings.json` is merged add-only (`workerSettings`): it may widen lists like `allow`, never override a value the shipped file sets or drop a `deny` rule. Keep it that way.
- **Stacks** are derived, not declared: a task is stacked when its `base` is another task's `branch` (`parentOf`). Don't add a second marker.
  - Whether a restack is needed is computed from git (`restackReason`), never stored. `crew sync` reports it and never restacks; `crew tick` and `crew restack` start the task's driver, which makes it, and never makes the last one again (`wasLastBaseMove`, by its `stepped` records).
  - For a rebase, the driver rebases the task's commits in its worktree, moves the branch here and records `base` and `base_sha` (`rebaseHere`), then pushes it with a lease and retargets the PR, with no session (`putOnBase`). The task stays at its restack step until origin has the branch. It lets go of the ledger lock while it pushes and while GitHub retargets the PR, so its `restack` record, written before the rebase starts, says what it's doing: no dispatch or call starts in the worktree while it's open (`refuseWhileRestacking`, `mayCall`), and the task's next driver finishes a restack crew was stopped in (`settleRestack`), as `crew restack --finish` does when a person runs it (`finishCutShort`). A `rebased` record holds the commit the rebase made, written before any branch moves to it: a branch has the rebase only if it holds that commit (`takeRebase`), whatever its history looks like. When git refuses the push, the task's `drive.log` says what git said, and each later tick's driver tries it again. One thing works in a task's worktree, or edits its PR, at a time (`worktreeLock`): a driver doing its work there, a restack, a cleanup, a hand-over or a dispatch. CI on the PR checks the rebased branch.
  - A session starts only where judgment is needed: the rebase conflicts or would drop a merge commit's change, or the worktree holds uncommitted changes or isn't on its branch. It's a call on Sonnet in a session of its own (`ResolvingRestack`), told what it faces; it never resumes the worker's conversation. Once it returns, crew pushes the branch, records its base and retargets the PR. When the branch here and origin's disagree, no session starts: the step waits for a person (`waitIfDiverged`). Only `crew` writes `base_sha`.
  - A retarget with nothing to rebase the driver makes itself, with `gh pr edit --base` and no session. One GitHub refuses waits, and each later tick's driver tries it again.
- **Worktrees** are created and removed only in `worktreeCreate`/`worktreeRemove` (`worktree.go`), for both `WORKTREE_TOOL` values (`git`, `worktrunk`). Never pass `--yes` to `wt`: unapproved repo hooks must stop the dispatch.
  - What workers may do on GitHub is spelled out in `implementer.md` ("On GitHub, you may do exactly this"). Keep it, the `allow`/`deny` rules in `worker-settings.json` and their tests in agreement.
- **The leads' instructions** are a core, `agents/lead.md` or `agents/goal-lead.md`, and a file in `procedures/` for each piece of work, which they print with `crew procedure`.
  - The core holds what applies with nothing to set it off: the hard rules, how to talk to the user, and the table that says which procedure to load when. What applies only to one piece of work goes in its procedure.
  - A procedure goal leads use goes in `procedures/shared/`, and any other in `procedures/` itself. A new one needs a row in the table of each core that uses it; `TestProfileTablesNameEachProcedureAndPrintWhole` checks the tables against the files.
  - What a brief must hold and what a gate may say goes only in `procedures/shared/brief-standard.md`, which the brief reviewer loads too.
- **Agent profiles** stay project-agnostic.
  - Project conventions belong in each target repo's `AGENTS.md`; the user's personal taste belongs in their `~/.claude/CLAUDE.md`.
  - Frontmatter field names are exact and camelCase (`disallowedTools`, `initialPrompt`, …). Unknown fields are silently ignored, so check the subagent docs.
- **`crew install`** must stay safe to re-run.
  - It changes nothing tracked in the home (it writes the gitignored `lead/.claude/settings.local.json`), and backs up anything it replaces or removes to `~/.local/share/agent-crew/backups/`.
  - It discovers what to ship from the source dirs, so a new file under `agents/`, `fish/`, `systemd/` or `launchd/` is installed automatically, and one you delete is removed on the next run.
- **Ledger commits** (`commit`) take only the state paths (`statePaths`), never the home's code or config.
- **`--add-dir` and `--mcp-config` are variadic** in the Claude CLI. Never place either immediately before a positional prompt.

## When behaviour changes

- **Versions and releases:** `VERSION` holds crew's semantic version. It stays 0.x until the user calls it stable.
  - A release is the annotated tag `v<version>` pushed to the public repo, its message the release notes: the release workflow checks it matches `VERSION`, waits for the suites to pass on the tagged commit (reusing `main`'s `test` run on it, or running them itself when there's none; a macOS job that never got a runner doesn't count) and publishes the binaries. Homes upgrade only to releases (`crew upgrade` takes the newest tag), so a change reaches users when the user tags it, not when it lands on `main`.
  - Bump `VERSION` for each release that changes something users get: the patch number for a fix, the minor for a new command, changed behaviour, or anything an upgrade needs them to do. A change that doesn't affect users, a docs tweak say, needs no release.
  - A version bump is a PR of its own, never part of a feature PR, so the user chooses which merged changes go into each version and every release tag lands on a bump's merge commit. When the user asks for a release, the lead opens the bump PR as a task.
  - When the bump PR merges, the lead writes the release notes from `.github/release-notes.md`, for the people who run crew: what changed for them, and anything to do before or after upgrading. It checks every claim against the changes the tag will release (`git log <last tag>..<merge sha>`, and the diff), where `<merge sha>` is the full SHA of the bump PR's merge commit. It writes the notes to a file.
  - Then the lead shows the user the notes, so they can read them before tagging, and gives them the commands to run in their clone: `git fetch origin`, `git tag -a v<version> <merge sha> -F <notes file>`, `git push origin v<version>`. When their clone is on another machine, they save the notes there first. Only the user pushes the tag.
- **Mac assumptions:** when a change adds or relies on something about macOS that nobody has checked on a real Mac, add it to `MAC-CHECKS.md`, with how to check it on one and what passing looks like; when it alters what an entry there runs or expects, update the entry. Passing `go test` on CI's Mac doesn't show how launchd, the Keychain or a Mac's own tools behave.
- Update **`plans/review-findings.md`** when your change finishes one of its items: set its state there, in the same PR. "Keeping the list true" in that file says how a spike's item, which has no PR, is marked.
- When you change one side of an agreement between files, one no compiler sees (wording one file writes and another matches, a field one writes and another reads), change every other side too. Keep a new one with a Go test, or a comment at each side naming the others.
- `SETUP.md` covers only setup, upgrading, moving, uninstalling and what crew may do. Explain anything else in `crew help` or a setting's comment.
- A new status, kind, risk tier or `missed_by` check gets its meaning in the map beside its list, and a new proposal status or `crew set` key a row in `help_words.go`, so `crew help` says what it means.
- Claude Code changes quickly. Before relying on a flag, a frontmatter field or a JSON shape, check https://code.claude.com/docs (for example `sub-agents`, `cli-reference`, `agent-view`, `memory`) or `claude --help`. What a change newly assumes of an outside tool goes in a short comment beside the code that relies on it; drop the comment when crew no longer does.
