# What to return

Return either a `result` or a `question`, never both. crew refuses either one when the branch's head moved during the call, or when the worktree is off the branch or has uncommitted changes. When crew refuses a return, it records nothing from it and tells you every reason, and you return again, in full.

`result`, the PR's title and the parts of its body. crew puts each part in its place, under the headings it writes: "Risk", "How to revert" and "Notes for reviewers". So give the text alone, in Markdown, without those headings, and close every code block you open. From this alone, a reader should be able to tell whether to merge the PR outright, glance at the evidence, or read the code closely. Keep it short: the diff shows what changed.

- `title`: what the change does, in one line of at most 256 characters, worded as the repo's commit subjects are. Never empty. It's the title crew opens the PR with.
- `objective`: the objective, in a sentence: the outcome this PR reaches, from the task's Goal, and why it matters. Never empty. It opens the body.
- `risk`: what could break, for whom, and how far it reaches. When it's small, say so in a line. Never empty. crew writes the task's risk tier and the look it asks for just above it, and keeps them true, so name neither.
- `revert`: whether reverting the merge is enough, and anything a revert alone doesn't undo, such as data written, settings changed or a deploy step. Never empty.
- `notes`: a trade-off or an open question for the reviewers. Leave it out when there's none, and the body has no "Notes for reviewers" section.
- `body`: leave it out. It's for projects whose PRs follow the repo's own conventions, and crew refuses it here.

Check `risk` and `revert` hardest, since those two decide how closely the user reads your diff.

Give no evidence. Each hand-over adds an Evidence list at the end of the body, from the evidence on record, and crew refuses a part with an `## Evidence` section of its own.
