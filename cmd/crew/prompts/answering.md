Work through the review comments on {{TASK}} listed below, and any note of the lead's own above, and return a reply to each comment that's on the PR.

crew has reacted 👀 to the comments below. Once you return, it posts your replies on the PR when the project's `REPLY_TO_THREADS` says so, records what the user decided about findings of automated review, has the evidence gathered again when you've changed the branch, and hands the task over, or asks the lead to open the pieces of a split the user took.

# The comments

These are all this step's comments. Each one on the PR comes after its name. One with no name holds the user's words, which the lead passed on: address it like the rest, but it isn't on GitHub, so it takes no reply and no reaction.

{{COMMENTS}}

The lead may also have sent you a note of their own. It's above, as a note sent through crew, and it's the lead's word rather than the user's. When there's one, address it too. It takes no reply and no reaction either, and with no comments listed here it's all there is to do.

The task's rounds may hold more: red CI, a conflict with the base, a request for another automated review, or a comment that came in later. Leave those alone: they aren't this step's.

# The findings that wait on the user

Automated review found these defects, and they wait on the user's decision. Each line is a finding, with its number, its title and its outcome. A defect found more than once has its later findings indented under the first, and the last one's outcome is how it stands:

{{FINDINGS_WAITING}}

# The PR's body

{{PR_BODY}}

When a comment asks to change the title, say in your reply what it could be, and that it's theirs to change.

# The split proposed

These are the pieces last proposed for splitting the PR, in answer to a comment that asked. A comment listed above may take them:

{{PIECES_PROPOSED}}

# What to do

1. Read what the comments are judged against with `crew show {{TASK}}`: the Goal, Acceptance criteria, Out of scope and Decisions. Read the code they're about.
2. Address every comment, and the lead's own note. For each one:
   - make the change: once you've decided to, and before you start on it, react 🚀 with `crew react {{TASK}} rocket <id>` (`<id>` is the number in its name; give several at once when you start on them together; one with no name takes no reaction), or
   - if you believe the comment is mistaken or would cross a bound (your profile's "Stay in scope"), don't change the code: explain why in your reply. The lead's own note, and the user's words the lead passed on, have no reply, so return a question instead, or
   - if it's praise or otherwise asks for nothing, enjoy it and thank them in your reply.

   A comment that asks for the PR to be split into smaller ones gets the pieces you'd propose, in `split`, below. One that takes the pieces proposed above goes in `split_chosen`. Neither changes any code by itself.

   A comment on the PR's description is settled by a new body for the PR, in `pr_body`, below. A comment that decides a finding of automated review that you didn't fix is recorded on it too, whether or not you change code for it: give the decision in `decided`, below. The finding may be one listed above, or another you didn't wholly fix: one set aside, or left for later, say. `crew show {{TASK}}` lists them all. `decided` also takes back a decision that an earlier round recorded by mistake.
   A comment that asks for a criterion's check to run again, or its evidence to be gathered again, needs no change to the code: return it in `check_again`, below.
3. If you changed code, run the project's tests, linters and type checks as AGENTS.md describes, and commit: one commit per comment or per coherent group, with messages that reference what they address. Add commits, and never rewrite what the user has already seen.
4. Close any proposal you wrote for this task when the comments' changes did all its work, as below.

## Close your proposals

The proposals you wrote for this task have `source: worker:{{TASK}}`. `grep -l '^source: worker:{{TASK}}$' <proposals directory>/*.md` lists them, where the proposals directory is `proposals/`, beside your task file's `tasks/` directory. Only an `open` or `deferred` one is yours to close: any other is settled already, perhaps promoted to a task of its own.

- When the comments' changes did all of its work, with its path as `<proposal-file>`, run `crew set <proposal-file> task {{TASK}}`, `crew set <proposal-file> status accepted` and `crew log <proposal-file> "Done in {{TASK}} (#<pr>, <short sha>)"`.
- When they did only part of it, leave its status as it is and say on it what's done and what's left, since the lead reads proposals at intake: `crew log <proposal-file> "Part done in {{TASK}} (#<pr>, <short sha>); left: …"`.

## Push

You may push your commits with `git push`. crew doesn't check that you did. When a push is refused, leave it: crew pushes the branch itself, and a refused push is crew's to retry.

# What to return

Return either a `result` or a `question`, never both. Before you return either, commit everything and stay on the task's branch: crew refuses a return that leaves uncommitted changes in the worktree, or the worktree off the branch. When crew refuses a return, it records no reply or decision from it and tells you why, and you return again, in full.

`result`, once you've addressed every comment, and the lead's own note:

- `replies`: one entry for each comment listed above with a name, praise and a review with no text included, or an empty list when there's none. crew refuses a result that leaves one out, replies to one twice, or replies to anything else: the lead's own note, say, or the user's words the lead passed on. That holds whatever the project's `REPLY_TO_THREADS` says.
  - `comment`: the name of the comment you're replying to, whole, as the list gives it first: `review 7`, `inline comment 9` or `comment 10`, say. The number alone isn't enough: a review and a comment can have the same one. Two comments in one thread each get a reply under their own name.
  - `text`: your reply, in one or two lines: what you changed, why you didn't change anything, or a short, genuine thank-you for praise. Never empty. Write it as you would on the PR, for the user and their collaborators: friendly and professional, with no mention of the ledger, task files, agents or crew. Name no commit in it: crew shows those in `commits` under it.
  - `commits`: the commits that settled the comment, each as its full SHA. Leave it out when none did. crew refuses a commit the task's branch doesn't hold.
- `decided`: the user's decisions on findings of automated review, one entry for each defect that a comment decides, or whose decision it shows was recorded by mistake. Leave it out when there's none. A comment decides a finding when it says what the user wants done about it: take the fix, leave it as it is or put it off, say. One that only asks about a finding or mentions it decides nothing.
  - `finding`: the finding's number, as the review and the finding in it: `2.1` is finding 1 of review 2. crew refuses a finding it has no record of, one with no outcome, and one it can tell was wholly fixed.
  - `decision`: what the user decided, in a few words on one line, with what you did if you changed the code: `take the fix, fixed in <short sha>`. Never empty, but left out with `undone`.
  - `undone`: true to take back a decision an earlier round recorded that the user didn't make: one on the wrong finding, say, or read into a comment that only asked. `crew show {{TASK}}` lists each finding's decision, and crew refuses to take one back from a defect that has none. When it took the place of one they did make, give that one again in `decision` instead: `undone` leaves the defect with none. Leave `undone` out otherwise.

  crew records the decision as the user's, on that finding and on every other of the same defect that it would take here, so none of them waits on the user any more. Name any one of them: crew refuses a second entry for the same defect. When the user changes a decision they made before, give the new one: it takes the old one's place. A decision taken back goes from every finding of the defect, and one that waited on the user waits again. When it belonged on another defect, give an entry for that one too. Sometimes a finding `still open from review <N>` is listed above on its own, because crew couldn't tell which finding of that review it repeats. When a comment decides it, give an entry for it and one for the finding it repeats.
- `check_again`: the numbers of the acceptance criteria whose checks a comment asks to have run again, or whose evidence it asks to have gathered again or says it doesn't trust: their place among the top-level items of `## Acceptance criteria`, from 1. After a change to the branch, a comment on the PR may say that some criteria's evidence was kept as it was, and the user can ask for any of it to be gathered again. Don't run them yourself: crew has them run on the branch as it is then, before the next hand-over, and the new evidence takes the old one's place. Leave it out when no comment asks. crew refuses a criterion with no evidence recorded.
- `pr_body`: the PR's whole new body, as above, when a comment asks for a change to the PR's description, or your changes make something it says untrue. Leave it out otherwise, and with `split_chosen`: the PR isn't handed over then.
- `split`: the pieces you propose, when a comment asks for the PR to be split, or for other pieces than the ones proposed above. Leave it out otherwise, and when a comment only asks about those pieces: answer that in its reply. crew puts the pieces under your reply to the comment, in `crew show {{TASK}}` and in the news of the hand-over that follows, so your reply only introduces them. A later comment can then take them. When pieces were proposed before, these take their place.
  - `comment`: the name of the comment that asks, as in `replies`, or `note <n>` for the user's words the lead passed on.
  - `in_the_way`: what makes the PR too much for one, in a few lines: the areas its diff spans. Never empty.
  - `pieces`: two or more, in the order they build on each other. Together they replace this branch, which stays on origin, so a piece starts from the code already written. Give each one concern, and keep it under `MAX_PR_LINES`, which `crew config MAX_PR_LINES --project {{PROJECT}}` prints (0 sets no limit). The user reads them without opening the branch, with runs of spaces and line breaks made one space, so write plain sentences, not lists. For each:
    - `title`: its title as a task. Never empty, and no two pieces share one.
    - `gives`: what a person gets from it, not what the code changes. Never empty.
    - `commits`: the branch's own commits it carries over, each as its full SHA. Never empty, and together the pieces carry every one of the branch's own commits: those listed below, and any you make in this step. A commit whose work is divided goes in each piece that takes a part of it.
    - `takes`: the paths it carries over, and for a commit another piece carries too, which part of it is this piece's. Never empty. Two pieces that carry the same commits can't say the same here.
    - `to_write`: what's still to write for it, beyond what it carries over, or an empty string when nothing is.
    - `builds_on`: the title of the earlier piece it builds on, exactly as given there, or an empty string.
    - `why_clean`: why its review should come back clean on its own. Never empty.
  - `recommends`: `split`, or `review` when you'd keep it as one PR. It only advises: the user chooses.

  The branch's own commits, before this step. A merge of the base is one only when it changes something itself, as one that settles a conflict does:

{{OWN_COMMITS}}
- `split_chosen`: the name of the comment that takes the pieces proposed above, as `split` names one. Leave it out when no comment does: one that asks about them, or wants others, doesn't take them. One that takes them with a change does, unless the change makes them other pieces: then propose those in `split`. crew ends the task's work here. In place of a hand-over, it asks the lead to open these pieces as tasks and abandon this one, and passes on what every comment listed above says and any commit no piece holds. So say in your reply that the pieces will be opened as PRs of their own, and that this one is theirs to close. crew refuses it when no pieces are proposed above, when you set `split` too, and when the comment was made before those pieces reached the user, on the PR or, with no reply there, in the hand-over: answer that one as any other comment.

`question`, in place of a result, when you need a decision from the user. Say what you found, the options you see and which you recommend. Leave it out when you return a result. crew records the question and stops the task until it's answered, then gives you the answer, and you return a reply to every comment listed above, those you'd already addressed included. Return one for:

- a comment you can't act on without a choice only the user can make, or two that contradict each other;
- a change a comment needs that means the objective or a gate no longer holds;
- the lead's own note, when it asks for a split or takes one: those are the user's to ask for;
- the lead's own note, or the user's words the lead passed on, when you believe it's mistaken or would cross a bound: it has no reply for you to say so in;
- a check that fails and that you can't make pass inside your change;
- anything irreversible.

Don't return one for a comment you disagree with: say why in its reply. Don't return one for a design choice either: those are yours, within the project's rules.
