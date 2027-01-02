# Setting up crew

This gets you from nothing to a crew with its first project, and covers upgrading, moving and removing it. For everything after that, ask your lead, run `crew help`, or read the comment on a setting in `config/defaults.env`.

## What crew may do on your machine and in your repos

crew is a lead you talk to, workers that build tasks and open PRs, and a `crew` command that keeps track of them. It all lives in one private git repo of yours, your **crew home** (`~/crew`): crew's code, your settings and the ledger of tasks.

- **In your repos,** workers push branches under your `BRANCH_PREFIX` after every commit, so CI that runs on every push runs on them. crew opens draft PRs, comments on them about its reviews, CI failures, conflicts and rechecked evidence, reacts 👀 and 🚀 to your review comments and, if you like, replies to them, all as your GitHub account. It also marks PRs ready if you set `PR_MODE="ready"`, edits and retargets them, force-pushes its own branches with a lease (after a rebase, say), reruns failed CI jobs, and publishes screenshots to `EVIDENCE_REPO` when you set one. It adds no labels and no files. `crew project add` adds two lines to `.git/info/exclude`.
- **Only you merge.** Agents' instructions say so, and settings rules catch slips such as `gh pr merge`. Branch protection is the only thing that makes it impossible.
- **On your machine,** a guard stops agents' file edits outside their place: a worker's worktree, or for the lead, the ledger. Shell commands aren't confined that way: they run in auto mode, like yours. There's no sandbox, and the network isn't restricted.
- **On your disk,** a task's temporary files go in a folder of its own in `~/.cache/crew/`, and what it saves as evidence in `/tmp/crew-evidence`. When your home directory's path is longer than about 30 characters, the first is `/var/tmp/crew-<number>-<hash>` instead, which leaves room for the sockets tools make there. They can reach many gigabytes. Once a task is merged or abandoned, or its spike dismissed, `crew tick` ends what its calls left running there and deletes both. It tells you about anything it can't delete.
- **Beyond the guard and `deny` rules,** what agents do on GitHub rests on their instructions, so treat the crew like a junior teammate with your credentials.
- **Services** run `crew tick` every 3 minutes and a weekly gardener, which reads merged work and suggests follow-ups. Both start Claude sessions, which use your plan.

## Requirements

- **Linux** on x86_64 or aarch64, or **macOS 13 or later**. See [On a Mac](#on-a-mac).
- **git 2.40 or later, the GitHub CLI and curl:** `sudo pacman -S --needed git github-cli curl` on CachyOS, or `brew install git gh` on a Mac. Tab completion is installed if you use fish.
- **On Linux, systemd 254 or later,** with a user manager crew can reach (`systemctl --user status` shows it).
- **Claude Code 2.1.354 or later:** run `claude update`. A plan with auto mode (Pro, Max or Team) is recommended.
- **The GitHub CLI signed in:** `gh auth login`.
- **git credentials that never prompt,** for your crew home's remote and each project's: an ssh-agent holding your key, or HTTPS with `gh auth setup-git`. Over ssh, connect once first to trust the host key (`ssh -T git@github.com`). Nor may commit signing open a window. The services on Linux don't get your shell's ssh-agent, so use HTTPS if your key has a passphrase.
- **CI on each project's pull requests** that runs the project's checks. A project without CI isn't supported.

You don't need Go: `~/crew/bin/crew` downloads its binary on first run.

## Install

Everyone starts from the public repo and gets a private crew of their own:

```sh
git clone https://github.com/isaacjwilliams/crew ~/crew
~/crew/bin/crew setup
```

`crew setup` makes a private GitHub repo, `<you>/crew` (`--name` for another name), as your clone's `origin`. The public repo becomes `upstream`, with pushing disabled, so your ledger can't reach it. Setup then installs crew's files on this machine: agent profiles in `~/.claude/agents/`, `crew` and `lead` links in `~/.local/bin`, fish completions, and the services. It also sets `env.CREW_HOME` in `~/.claude/settings.json`.

Along the way it asks two things:

- whether to load `CLAUDE.md` and `AGENTS.md` together, which matters if a repo has both (see below);
- to trust `~/agent-work`, where workers run: accept the dialog, then type `/exit`.

Then make sure `~/.local/bin` is on your `PATH` (install says what to add if it isn't): `fish_add_path ~/.local/bin` in fish, or `export PATH="$HOME/.local/bin:$PATH"` in bash or zsh.

On Linux, so the services keep running when you're logged out, run this once:

```sh
loginctl enable-linger $USER
```

### On a Mac

- The services are LaunchAgents, `crew-tick` and `crew-gardener`, logging to `~/crew/logs/`.
- They run only while you're logged in, and not while the Mac sleeps. Ticks missed during sleep become one when it wakes, and a missed gardener run happens on waking. There's no `enable-linger`.
- To add a directory to a service's `PATH`, edit its plist in your home (`~/crew/launchd/`), commit it and run `crew install`.

[MAC-CHECKS.md](MAC-CHECKS.md) says what to check the first time you run crew on a Mac.

## Your first project

1. **Set your settings** in `~/crew/config/crew.env`, then commit and push them:
   ```sh
   git -C ~/crew commit -am "My settings" && git -C ~/crew push
   ```
   `BRANCH_PREFIX` (default `agent/`) is worth a look, since your collaborators see it, and so is `MAX_WORKERS` (default 3). Start low.
2. **Run `lead`.** The first time, it asks you to trust its folder. After your first message it offers to add a repo. Or do it yourself, from your clone:
   ```sh
   cd ~/code/webapp
   crew project add
   crew doctor
   ```
   Project settings go in `~/crew/projects/<owner>-<repo>/project.env`. Files a test run needs but git ignores, such as `.env.local`, go in `WORKTREE_COPY` there. A repo that sets up each worktree with [Worktrunk](https://worktrunk.dev) wants `WORKTREE_TOOL="worktrunk"`; the setting's comment says how.
3. **Fix what `crew doctor` flags.** If it flags `~/agent-work` (setup had no terminal to ask on), run `claude` there, accept, then `/exit`. Then run `crew doctor --with-agents` from a terminal: it checks, in short Haiku calls costing about 10 cents, that your Claude Code does what crew relies on, and that each project's workers load nothing of yours that crew turns off.
4. **Check how agents will see your conventions.** They read the repo's `AGENTS.md`. By default Claude Code skips it when there's also a `CLAUDE.md` or `CLAUDE.local.md`; `/config` → Project instructions → `claude-md-and-agents-md` loads both. Your own taste goes in `~/.claude/CLAUDE.md`. Where it disagrees with crew's process, workers follow crew's.
5. **Optionally, on GitHub,** protect the default branch, and turn on "Automatically delete head branches". Don't delete by hand an unmerged branch that other PRs are stacked on: GitHub closes them.

Before real backlog work, try one tiny task through the whole loop, including a review round.

## Upgrading

On the machine that runs the crew:

```sh
crew upgrade
```

It moves your home to the public repo's newest release, asking first (`--yes` skips the question, where there's no terminal). It pauses the crew, merges the release, installs it, brings your ledger up to date, resumes and pushes. (An upgrade from a release before 0.29.0 doesn't bring the ledger up to date: run `crew migrate` once afterwards.) It refuses a home with uncommitted edits to crew's files or your settings. If an edit of yours conflicts with the release, it stops and says how to finish or undo the merge. Then start a new `lead`, not `lead -c`, which keeps the old instructions. Read the release's notes for anything more to do.

## Moving to another machine

One machine runs the crew at a time. Others can read it (`crew status`) but change nothing. On the new machine, meet the requirements above, then clone your private repo, not the public one:

```sh
git clone <your private repo> ~/crew
crew host down               # on the old machine first
~/crew/bin/crew host up      # on the new one
```

If the old machine is unavailable, use `~/crew/bin/crew host up --take` on the new one instead. To only read the crew from a machine, run `~/crew/bin/crew install` there.

`crew host down` refuses while the old machine holds work that the next one couldn't get, and says which. `host up` clones projects the new machine lacks. Then run `crew doctor`, and `loginctl enable-linger $USER` on Linux.

Once the new machine runs the crew, delete the temporary files of unfinished tasks on the old one, where `crew tick` no longer does:

```sh
chmod -R u+rwX ~/.cache/crew; rm -rf ~/.cache/crew
```

If your home directory's path there is long, they're in the `/var/tmp/crew-<number>-<hash>` folders instead: run the same two commands on each of those.

## Uninstalling

On the machine that runs the crew:

```sh
crew host down          # releases the lease and turns the services off; push what it names, or --force to drop it
```

Then on each machine:

```sh
rm ~/.claude/agents/{lead,implementer,casual-observer,brief-reviewer,reviewer,gardener,misses,goal-lead}.md
rm ~/.local/bin/{crew,lead} ~/.config/fish/completions/{crew,lead}.fish
rm -r ~/.config/fish/completions/crew
chmod -R u+rwX ~/.cache/crew; rm -rf ~/.cache/crew      # the temporary files of tasks that haven't ended
rm ~/.config/systemd/user/crew-{gardener,tick}.{service,timer}
rm ~/Library/LaunchAgents/crew-{tick,gardener}.plist      # on a Mac, instead
```

If your home directory's path is long, the temporary files are in `/var/tmp/crew-<number>-<hash>` folders instead: run the same `chmod` and `rm` on each of those. Then remove `env.CREW_HOME` from `~/.claude/settings.json`. `~/crew` and `~/agent-work` hold your history and any unmerged work, so remove them deliberately. Your private GitHub repo keeps the ledger until you delete it.
