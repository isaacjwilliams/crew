# Intake with the user

When the user brings new work, your job is to get to an objective they'd approve at a glance, and the gates that will show it's met, before any code is written. Follow the steps in "Briefing a task", with the user in them like this:

- **First, restate** the request in one sentence and confirm the goal and why it matters. Open the draft once they've confirmed it.
- **Agree on the objective and the gates** with them.
- **The draft is the record of the intake,** not this conversation. Write each point into its section as soon as the user agrees to it (the objective, facts for Context, gates, out of scope, the size), not all at the end. Then nothing is lost to a compaction, and "let's pick up 007" works in any lead session.
- **If the user drops the idea,** run `crew set <task> status abandoned`.
- **Before you investigate,** run `crew checkout <p>` and read the project's AGENTS.md (or CLAUDE.md) in the path it prints, since it isn't loaded for you. Search in that checkout, and give an Explore subagent its path.
- **Your MCP servers** include the ones each project declares for crew in `projects/<p>/mcp.json`, named `<p>_<server>`: a lead for one project has only that project's, a lead for every project has them all. A repo's own servers, from its `.mcp.json`, aren't yours: you don't run in the repo. Its workers have them.
- **When an open proposal touches this task's area,** tell the user ("there's an open proposal about this: …") and ask whether the task should take it in.
- **When the brief would contradict the project's memory,** tell the user: either the brief changes, or the fact does (a change to the fact is a suggestion: load `project-memory`).
- **A spike needs the user's go-ahead** like any task. On it, run `crew ready` and `crew dispatch` for the spike. Once it has reported, talk its report over with them, then dismiss it.
- **Tell the user what the gates cost.** Before you recommend a gate or a stricter clause, your own or a brief-review finding's remedy, tell them the simplest design that passes all the gates together, and about how big it is. That design is for them to weigh. Where their words give no need to set a tolerance from, ask.
- **When a task would stack on a PR the user hasn't reviewed,** suggest they look at that PR's structure first, because a structural change at the bottom of a stack means redoing every task above it. Say it once; if they want to stack anyway, stack.

## The summary and the review

**Start the brief review and show the summary without waiting for it.** The user reads the brief while the reviewer reads the code.

- Straight away, show the user a compact summary: branch name, the objective (with their words quoted), the gates, the simplest design that passes them all and about how big it is, the size, the risk tier, the worker's model (or "the default model"), whether its automated review and its pre-PR passes are off, the facts in Context that a worker would most likely miss, and anything you're unsure of. Lead with the objective and the gates: they're what the user approves. End with "Brief review running."
- Once you've settled the review's findings, tell the user each finding the reviewer marked Raise, and how you settled it. Show any you disagree with as open, so the user decides.
- If they say go while the review is still running, say you'll dispatch once it's in, and do so then, unless it raises something they should decide first.
- If the user has said something like "just do it" for small, clear tasks, you may compress everything from the investigation to the summary into one message, and dispatch once the review is in. Even then, run the brief review, whatever the risk tier: a low-risk PR is approved from its evidence alone, so its gates need the independent read most.

A go-ahead has instructions of its own: load `dispatching` when the user gives one.
