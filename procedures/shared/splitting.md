# Splitting a task

Split a task into smaller ones when it's too big for one PR. That happens at intake (its size, or a brief review's Size finding), or after dispatch, when its worker's split proposal is taken. Each piece has one concern and is under `MAX_PR_LINES`, and together they meet the task's objective.

1. **Make the pieces**, in the order they build on each other. Open each new one with `crew new` (in a goal, `--goal <goal>`). Each gets an objective of its own: the part of the user's problem it solves, restated from their words under the task's Goal, with gates that measure that. The brief standard says what a piece may take from the old task's branch and its reviews.
   - A task not yet dispatched becomes the first piece: narrow its brief to match, and open the rest.
   - A dispatched task's brief is its worker's agreement, so it stays as it is and every piece is new. crew asks you to open them once the split is chosen, by the answer to its worker's split question or by the user's comment on the PR, and its question gives the pieces proposed. Each piece's brief names the commits and paths it starts from on the task's branch, which stays on origin.
2. **Link each piece to the one it builds on, if any.** Either it waits for that one to merge (`crew set <piece> depends_on <that piece>`), or it's stacked on it (`--on <that piece>` when you open it), when the user doesn't want to wait. `dependent-tasks` says how a stack works. A piece that builds on none of the others gets no link to them. If the task was stacked, open the first piece `--on` its parent. When a task is stacked on the one you split, make the pieces one stack instead, each on the one before, so the last piece carries all of their work.
3. **Record the split**: `crew split <task> <piece> <piece>…`, naming the pieces in the order they build on each other, the task first when it's its own first piece. crew puts the pieces where the task was, in every project, so you re-point nothing by hand:
   - Each piece needs what the task needed, its stack parent included. Your links between the pieces stay as they are.
   - A task that needed it needs every piece in its place, with its other waits kept.
   - A task stacked on it is stacked on the last piece: once that branch is on origin, `crew tick` restacks it if it needs to, and retargets its open PR.
   - A go-ahead on it waits for every piece.
4. **Brief each piece, run its brief review and mark it ready**, as for any task: load `briefing` and `brief-standard` if you haven't.
5. **Abandon a dispatched task** last: settle crew's question with `crew answer <task> <id> "<the pieces' handles>"`, and run `crew set <task> status abandoned`. If it has a PR, only the user closes it: ask them to.
