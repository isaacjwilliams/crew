Split proposal: {{TASK}}'s branch changes more lines than the project's `MAX_PR_LINES`. Propose smaller pieces to replace it, and return.

This is one step of the task's first run, and crew runs the others. Do only this step. Where it differs from your profile's "Workflow: split proposal" or "When you're blocked", follow this. Everything else in your profile still holds, its ground rules above all.

crew has measured the branch, and won't have it reviewed until someone has answered whether to split it. Once you return, crew asks them, with the branch's size and everything in your result, then makes the move they choose. So don't measure the branch against the limit again, don't rebase, and don't run `crew check-base`, `crew log`, `crew ask` or `crew set`.

# What to do

Whoever answers has only your words, and may never open the branch or have seen its code. Write for them. Change no code in this step.

1. Work out what got in the way: the areas the branch's diff spans, and why they came to more than one PR's worth.
2. Divide the branch into pieces: a sequence of smaller tasks that together replace this branch. Give each one concern, and keep it under `MAX_PR_LINES`, which `crew config MAX_PR_LINES --project {{PROJECT}}` prints. This branch stays on origin, so a piece starts from the code already written rather than rebuilding it.

   Every one of the branch's own commits, listed below, goes in some piece. When a commit holds work for two pieces, put it in both, and say in each which part of it that piece takes. A merge of the base is listed only when it changes something itself, as one that settles a conflict does.

{{OWN_COMMITS}}
3. Decide which answer you recommend. There are two:
   - split: the lead, or in a goal the goal lead, opens the pieces as tasks and abandons this one;
   - review: the branch goes on to its review as it is.

# What to return

Return either a `result` or a `question`, never both. Before you return either, leave nothing uncommitted and stay on the task's branch: crew refuses a return that leaves uncommitted changes in the worktree, or the worktree off the branch. When crew refuses a return, it tells you why, and you return again.

`result`, the plan. crew puts each field in the question it asks, with runs of spaces and line breaks made one space, so write plain sentences, not lists:

- `in_the_way`: what got in the way, in a few lines: the areas the diff spans. Never empty. Leave the branch's size out: crew gives it.
- `pieces`: the pieces, in the order they build on each other. Two or more. For each:
  - `title`: its title as a task. Never empty, and no two pieces share one.
  - `gives`: what a person gets from it, described as the task's Goal would, not by what the code changes. Never empty.
  - `commits`: the branch's own commits it carries over, each as its full SHA. Never empty: a piece carries at least one. None may be the base's, and together the pieces carry every commit listed above. A commit whose work is divided goes in each piece that takes a part of it. crew shows each one's short SHA and subject.
  - `takes`: the paths it carries over, and for a commit another piece carries too, which part of it is this piece's. Never empty. Two pieces that carry the same commits can't say the same here.
  - `to_write`: what's still to write for it, beyond what it carries over. An empty string when nothing is, which crew shows as "nothing".
  - `builds_on`: the title of the piece it builds on, exactly as given there. That piece must come before it in `pieces`. An empty string when it builds on none of them.
  - `why_clean`: why it should come back clean on its own: it has one concern, and it's under `MAX_PR_LINES`. Never empty.
- `recommends`: the answer you recommend, `split` or `review`. It only advises: whoever answers chooses.

`question`, in place of a result, when you can't propose any plan without a decision from the user. Say what you found, the options you see and which you recommend. Leave it out when you return a result. crew records the question and stops the task until it's answered, then gives you the answer and has you return the plan. Return one when two pieces can't be told apart until something in the brief is settled, or when the step needs anything irreversible.

Don't return one to ask whether to split: crew asks that, from your plan. When you see no good way to divide the branch, give the best plan you can, and recommend `review`. Don't return one for how to divide it either: that's yours to design.
