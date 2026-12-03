# Guard

The guard keeps each crew agent's file edits in bounds. It's the PreToolUse hook `crew guard <role>`, which `bin/crew-guard` runs for the agents' settings and frontmatter. It reads the hook's JSON on stdin and decides whether the file tool may write where it's pointed. It checks paths only: Bash is governed by the permission mode and the allow and deny rules, not by the guard.

## Obligations

- **G1** Exit 0 allows the tool call. Exit 2 blocks it, and the reason goes to stderr, which Claude Code hands back to the agent.
- **G2** It takes one argument, the role: `lead`, `worker` or `gardener`. Any other argument, or none, blocks.
- **G3** Hook input that isn't JSON blocks.
- **G4** It checks `tool_input.file_path`, with a relative path taken from the hook's `cwd`. A tool call that names no path is allowed.
- **G5** A `tool_input.notebook_path` is checked as `file_path` is.
- **G6** A path is judged by where it leads: every symlink in it is resolved, and a `..` applies to where the part before it leads. The part that doesn't exist yet is taken as written.
- **G7** When it can't work out where the path or the crew home leads, a symlink loop say, it blocks.
- **G8** In the crew home, only the ledger takes edits: `projects/` and `reports/`. Everything else there, crew's own code and config, is blocked for every role.
- **G9** Only the lead edits a project's `memory.md`. Workers and the gardener are blocked, and told to suggest a fact with `crew remember`.
- **G10** No role edits a project's `mcp.json` or `mcp.local.json`, the lead included. A file of that name deeper in the project, in a task folder say, is ledger like any other.
- **G11** No role edits a `*.records.jsonl` file under `projects/`, or a project's `ledger-format`. The message names the crew commands that write them.
- **G12** The names in G9 to G11 and G19 match whatever their case, since on a Mac `Memory.md` is the same file as `memory.md`.
- **G13** Every role may write in the scratch directories: `$TMPDIR` (or `/tmp` when it's unset), `/tmp`, `~/.claude/jobs`, `~/.claude/plans` and `$CLAUDE_JOB_DIR`.
- **G14** Outside the crew home and the scratch directories, a worker edits only inside the git worktree its session started in: `$CLAUDE_PROJECT_DIR`, or the hook's `cwd` when that's unset. It stays there after the session `cd`s elsewhere.
- **G15** A worker whose session started outside any git repo, or in a repo's main checkout rather than a linked worktree, edits nothing outside the crew home and the scratch directories.
- **G16** Outside the crew home and the scratch directories, the lead and the gardener edit nothing.
- **G17** When the guard can't run, because the launcher can't fetch crew's binary, the binary can't start or the launcher is missing, the hook still exits 2, so the edit is blocked.
- **G18** Every agent that has file tools runs the guard on Edit, Write and NotebookEdit, with the role the guard knows it by. The lead and workers also run it from their settings, so the subagents they spawn are guarded too. No agent runs it on Bash.
- **G19** No role edits a project's launch settings, `project.env`, `local.env` or `worker-settings.json`, the lead included, and the message says the user edits them. A file of that name deeper in the project, in a task folder say, is ledger like any other.

The Go code these obligations speak for is below. The rest is wiring: the launcher `bin/crew` and `bin/crew-guard` keep G17, and `bin/crew-guard`, the agents' frontmatter and the lead's and workers' settings keep G18.

```covers
cmd/crew.cmdGuard
cmd/crew.guard
cmd/crew.under
cmd/crew.canonical
```
