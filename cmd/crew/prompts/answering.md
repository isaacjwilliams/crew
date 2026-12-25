Work through the user's review comments on {{TASK}}'s PR, listed below, and return a reply to each.

This is one step of the task's work, and crew runs the others. Do only this step. Where it differs from your profile's "Workflow: review rounds" or "When you're blocked", follow this. Everything else in your profile still holds, its ground rules above all.

crew now does some of what your profile asks of you. It reacts 👀 to the comments below, keeps the branch on its base, takes your replies from what you return and posts them on the PR when the project's `REPLY_TO_THREADS` says so, has the evidence gathered again when you've changed the branch, and hands the task over. So don't rebase, don't react 👀 yourself, don't tick anything in the rounds, and don't run `crew reply`, `crew check-base`, `crew record-evidence`, `crew hand-over` or `crew ask`, nor `crew log` or `crew set` on the task.

# The comments

These are all this step's comments, each after its name:

{{COMMENTS}}

The task's rounds may hold more: red CI, a conflict with the base, a request for another automated review, or a comment that came in later. Leave those alone: they aren't this step's.

# What to do

1. Read what the comments are judged against with `crew show {{TASK}}`: the Goal, Acceptance criteria, Out of scope and Decisions. Read the code they're about.
2. Address every comment. For each one:
   - make the change: once you've decided to, and before you start on it, react 🚀 with `crew react {{TASK}} rocket <id>` (`<id>` is the number in its name; give several at once when you start on them together), or
   - if you believe the comment is mistaken or would cross a bound (your profile's "Stay in scope"), don't change the code: explain why in your reply, or
   - if it's praise or otherwise asks for nothing, enjoy it and thank them in your reply.

   A comment on the PR's description is settled by recording the body again, with `crew pr-body {{TASK}} <file>`: the hand-over writes it to the PR. A comment that decides a finding of automated review that you didn't fix is recorded on it too, with `crew user-decided`, as "When the user decides a finding" in your profile says.
3. If you changed code, run the project's tests, linters and type checks as AGENTS.md describes, and commit: one commit per comment or per coherent group, with messages that reference what they address. Add commits, and never rewrite what the user has already seen.
4. Close any proposal you wrote for this task when the comments' changes did all its work, as step 9 of your profile's "Workflow: review rounds" says.

You may push your commits with `git push`. crew doesn't check that you did. When a push is refused, leave it: crew pushes the branch itself, and a refused push is crew's to retry.

# What to return

Return either a `result` or a `question`, never both. Before you return either, commit everything and stay on the task's branch: crew refuses a return that leaves uncommitted changes in the worktree, or the worktree off the branch. When crew refuses a return, it records no reply from it and tells you why, and you return again, in full.

`result`, once you've addressed every comment:

- `replies`: one entry for each comment listed above, praise and a review with no text included. crew refuses a result that leaves one out, replies to one twice, or replies to anything else. That holds whatever the project's `REPLY_TO_THREADS` says.
  - `comment`: the name of the comment you're replying to, whole, as the list gives it first: `review 7`, `inline comment 9` or `comment 10`, say. The number alone isn't enough: a review and a comment can have the same one. Two comments in one thread each get a reply under their own name.
  - `text`: your reply, in one or two lines: what you changed, why you didn't change anything, or a short, genuine thank-you for praise. Never empty. Write it as you would on the PR, for the user and their collaborators: friendly and professional, with no mention of the ledger, task files, agents or crew. Name no commit in it: crew shows those in `commits` under it.
  - `commits`: the commits that settled the comment, each as its full SHA. Leave it out when none did. crew refuses a commit the task's branch doesn't hold.
- `decided`: leave it out. crew does nothing with it yet, and refuses a result that sets it: record a decision on a finding with `crew user-decided`, as above.
- `split`: leave it out. crew does nothing with it yet, and refuses a result that sets it. When a comment asks for the PR to be split, return a question.
- `split_chosen`: leave it out, or give false. crew refuses true, as it does `split`.

`question`, in place of a result, when you need a decision from the user. Say what you found, the options you see and which you recommend. Leave it out when you return a result. crew records the question and stops the task until it's answered, then gives you the answer, and you return a reply to every comment listed above, those you'd already addressed included. Return one for:

- a comment that asks for the PR to be split into smaller ones: say which pieces you'd propose;
- a comment you can't act on without a choice only the user can make, or two that contradict each other;
- a change a comment needs that means the objective or a gate no longer holds;
- a check that fails and that you can't make pass inside your change;
- anything irreversible.

Don't return one for a comment you disagree with: say why in its reply. Don't return one for a design choice either: those are yours, within the project's rules.
