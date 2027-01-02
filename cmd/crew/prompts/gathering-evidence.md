Gather the evidence for {{TASK}}: run the checks of the acceptance criteria listed below on the committed branch, and return what each one showed.

The task may be in its first run, or a fix or a refused hand-over may have sent it back here. Once you return, crew records the evidence, and moves the task on by what it shows.

**This step changes no code.** Commit nothing and leave no uncommitted change, even when a check fails and you can see the fix. Return the check as failed, with what it showed: crew sends the task to a step that fixes it, then has it run again. When a check has to change a tracked file to run, put the file back afterwards.

# What to do

1. Read the task file with `crew show {{TASK}}`: its acceptance criteria above all, and any evidence recorded before. Check the worktree's state with `git status`. When it holds uncommitted changes that aren't yours, an earlier session's included, leave them as they are, even if you're told to carry on from them, and return what you can: crew refuses that return, and asks what to do with them. When you're given the answer, do what it says.
2. For each acceptance criterion listed under "The checks to run", run what shows it holds on your committed branch (what shows it needn't be a test the suite keeps), and keep the command and its output, trimmed to what shows the result. Where only a look shows it, keep what you saw and how (the page, the steps, the tool). Run each check listed, even when its criterion has evidence already: what you return replaces it. The other criteria's evidence still stands, so leave their checks alone, unless crew names one as taking too much room ("Keep it short", below).
3. Return.

## The checks to run

{{CHECKS_DUE}}

## Write it as it will be read

`crew config PR_CONVENTIONS --task {{TASK}}` says where the evidence goes.

- When it says anything but `repo` (`crew` is the default), what you return is published: crew writes it into the PR's body, as its Evidence list, which the user's collaborators read as well as the user. So write it as you would on the PR: never mention the ledger, task files, agents or crew, and never give a path on your disk.
- When it says `repo`, what you return is for the user and the hand-over's checks. The PR reports your checks only in its body: "The PR's body", below, says when to change that.

## Keep it short

GitHub limits how long a PR's body is, so its Evidence list has limited room, about 49,000 characters for all the criteria together. crew refuses a return that would make the list longer than its room. It says by how much, and which criteria take more than an equal share. Then cut what those show, whether or not they're listed above, and return all your evidence again. For one that isn't listed, start from its evidence on record, and run its check again only when the branch has other work than the commit it names.

- Keep, for each criterion: what ran, and its result with the figures that show it; anything that failed, was skipped or stays unproven; every link to a published file, exactly as it is; and every step after `To try:`.
- Cut: output that shows the result again, long listings, and how you set the check up.
- Add nothing, and make no claim stronger than what the check showed.

What you return is all that's kept, so never point to a longer version. If you can't make it fit without losing one of the things to keep, return the shortest evidence that keeps them all. crew asks the lead about it once it has refused enough returns, so don't ask yourself.

## Checks you can't run

Only a user check is left to the user: a criterion that `crew show {{TASK}}` marks `User check, recorded …`. Return it with `ran` false when you can't run it.

Every other check is yours to run, however hard it is to reach. When you can't, try the ways the project's AGENTS.md, docs and memory give (a clone, a dev server, a browser tool, say). If none works, never return it as not run: return a question instead. The check becomes the user's only when they say so. When an answer says that, record it with `crew user-check {{TASK}} <n> "<their words>"`, then return the criterion as a user check.

## Screenshots and other files

Screenshots, and other files a reviewer should open, never go on your branch. Save them in `/tmp/crew-evidence/{{PROJECT}}/{{TASK}}/`: `crew evidence` publishes nothing from anywhere else. crew deletes that folder too once the task has ended, so what has to last is what you publish or describe.

- When `crew config EVIDENCE_REPO` is set, publish them with `crew evidence {{TASK}} <file>...` and put each Markdown line it prints in the evidence it shows, as it is: an image's line shows it on the PR.
- Otherwise, describe in the evidence what each one shows.
- When `PR_CONVENTIONS` is `repo`, the evidence isn't on the PR. If the PR is open already, put each line, or what each file shows, in its new body too, where the repo's PRs show such things.

## The PR's body

Once the PR is open, read its body beside `git diff {{WORK_START}}..HEAD` and what your checks show.

{{PR_BODY}}

# What to return

Return either a `result` or a `question`, never both. crew refuses either one when the branch's head moved during the call, or when the worktree is off the branch or has uncommitted changes. When crew refuses a return, it records nothing from it and tells you why, and you return again, in full.

`result`, once every check has run, whether or not they all held:

- `evidence`: one entry for each criterion listed under "The checks to run", a user check included, and for any other whose evidence you had to cut. crew refuses a result that leaves out a listed one, gives one twice, or is too long for the PR. It records all the entries together. When every check held, the task goes on, to its PR, a review or the hand-over. When any failed, crew sends the task to be fixed.
  - `criterion`: the criterion's number: its place among the top-level items of `## Acceptance criteria`, from 1.
  - `commit`: the commit the check ran on, as its full SHA, from `git rev-parse HEAD`. It has to be on the task's branch, and hold the same work as the branch does now: crew refuses evidence from before a later change, and from a commit that's only its base's. For a user check you can't run, give the branch's head.
  - `held`: true when the check ran and shows the criterion holds, false when it ran and shows it doesn't, or shows it only in part. crew takes your word for it, and hands nothing over while one is false. When `ran` is false, crew doesn't read it: give true.
  - `ran`: true when you ran the check. It's false only for a user check you can't run: crew refuses it for any other criterion.
  - `shows`: when the check ran, what ran and what it showed: the command and its output, or what you saw and how. When it failed, include what the fix will need: the next step starts from this. When it can't run, why you can't run it, then `To try:` and exactly what to try. Never empty.
- `pr_body`: the PR's whole new body, as above, when the PR is open and its body says something that's no longer true. Leave it out otherwise: crew refuses one while the PR isn't open.

`question`, in place of a result, when you need a decision from the user. Say what you found, the options you see and which you recommend. Leave it out when you return a result. crew records the question and stops the task until it's answered, then gives you the answer, and you gather the evidence again. Return one for:

- a check you can't run that isn't a user check, once you've tried the ways above: say what you tried and what stopped each;
- acceptance criteria that aren't `- ` items, so they have no numbers, or that are ambiguous about what would show they hold;
- a gate that doesn't survive contact with the code;
- a check that fails on the base branch too;
- anything irreversible.

Don't return one for a check that failed because of this branch: that's a result.
