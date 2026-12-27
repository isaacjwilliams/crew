Judge each finding of the automated review below against the code, as the PR's author, fix or settle it, and return what you made of each.

This is one step of {{TASK}}'s work, and crew runs the others. Do only this step. Where it differs from your profile's "Workflow: automated review" or "When you're blocked", follow this. Everything else in your profile still holds, its ground rules above all.

crew now does some of what your profile asks of you. It has run the reviewers and recorded their findings. It records your outcomes, and the PR's new body when you give one, from what you return, has the evidence gathered again when you've changed the branch, runs another review when one is owed, posts the summary and hands the task over. So don't run the `pr-review` skill, and don't run `crew outcome`, `crew pr-body`, `crew review-summary`, `crew record-evidence`, `crew check-base`, `crew hand-over` or `crew ask`, nor `crew log` or `crew set` on the task. Don't rebase or merge the base in either, even when the branch is behind it: the findings are about the commits the review read. A later step catches the branch up.

An earlier call of this step may have done some of the work, however it ended: it may have been stopped, hit a usage limit or asked a question. So look before you start:

- `git status`, and `git log` from the last commit the review read. Every commit after it was made in this step. Keep them and carry on from them. Your return has to name each one, whichever call made it: in the outcome of the finding it fixed, or in `other_commits`.
- `crew proposals`, for a finding an earlier call has already proposed. Use that proposal, and don't propose the finding again.

# The findings

{{REVIEW_FINDINGS}}

Each finding is as its reviewer wrote it. The word in brackets is the severity the reviewer gave it.

# Judge each finding

You wrote this code, so assume you are tilted toward dismissing criticism of it, and correct for that. The failure mode is a finding you talk yourself out of because you remember why you did it that way. Remembering why is not counter-evidence.

1. Match the findings. The reviewers didn't see each other's reports, so two findings may be about one defect, however differently they're worded or rated. Judge and settle those as one.
2. Check every finding against the code: read the cited paths, trace the callers, run the test if one settles it. Counter-evidence is a cited `file:line`, a passing test, or a fact about the code. If you can't cite something, it isn't counter-evidence.
3. Give your verdict:
   - `agree`: the finding stands. Its severity starts from the highest any reviewer gave the defect. Lower it only with cited evidence that the consequence is smaller than they say. If you can't cite any, keep it.
   - `disagree`: you have counter-evidence. Its severity is `disputed`.
   - `uncertain`: it's plausible, but you can't settle it. Its severity is `uncertain`. It goes to the user, never quietly in your favour.
4. Check its labels. A label only ever comes from a reviewer or from crew: keep or drop those a finding carries, and never add one.
   - `pre-existing`: a reviewer says the failure was there before this PR. Check at the fork point: read the code there (`git show <fork point>:<path>`), and ask whether the same failure happens for the same caller and input. Unchanged lines aren't enough: an old defect the change newly makes reachable is the change's own. The tag looks back to the fork point even when the review read only the newest commits: a defect from an earlier commit of this PR is never pre-existing. When the same failure happens there, and every reviewer who raised the defect tagged it, keep the label. When it happens there but they disagree about the tag, your verdict is `uncertain`. When it doesn't happen there, drop the label.
   - `repeat`: a reviewer says the finding is about the defect of one from an earlier review, which its `Repeats` line names. Check the mark against that finding. Drop it only when cited evidence shows it's wrong: the finding is then new. Never treat a finding with no mark as a repeat.
   - `flipped`: crew gave it to a repeat, held at must fix or should fix, of a finding an earlier review settled as not a defect. The reviews disagree. Drop it only when you drop `repeat` too, or hold the finding at another severity than those two.

`crew show {{TASK}}` lists the earlier reviews, how each finding was settled, and the user's decisions.

# Settle each finding

These stay with the user until they've decided them, so don't change the code for them. Their kind is `left for the user`:

- a `disputed` or `uncertain` finding;
- a repeat, whose mark you keep, of a finding an earlier review left for the user. The findings above say which those are, and give the `still_open_from`. This holds whatever its severity;
- a finding whose `flipped` label you keep, with the `why` `verdict changed since review <N>`. So is any other repeat you hold at must fix or should fix of a finding an earlier review settled as not a defect.

One more kind goes to the user: a finding that raises again what they have already ruled on, in a decision (`crew show {{TASK}}` lists them under Decisions) or in a comment or note of a review round. Leave it for them, with a `why` that names what they said, unless they've since decided this very finding or the one it repeats.

Once the user has decided the finding that another repeats, act on the repeat at the severity you agree, like any other. A repeat of anything else, an earlier fix that didn't hold say, is settled as usual.

The rest turn on two terms:

- A fix is **small** when it keeps the PR within `crew config MAX_PR_LINES --project {{PROJECT}}` (insertions plus deletions in `git diff --shortstat <fork point>..HEAD`; 0 sets no limit), changes no sensitive file the PR doesn't already change (one matching `crew config SENSITIVE_PATHS --project {{PROJECT}}`, which are git pathspecs), and crosses no bound (your profile's "Stay in scope"). Any other fix is **large**.
- To **propose** a finding is to leave it for a task of its own, with `crew propose "<title>" --project {{PROJECT}} --source worker:{{TASK}} --why "<what to do and why, in a paragraph>"`. The why gives the size of the fix and what it touches. For a repeat whose earlier outcome already names a proposal, use that one. The outcome's `why` says what makes the fix large: `its fix would <take the PR past MAX_PR_LINES | change <file>, a sensitive file | cross <the bound>>`.

By the severity you agree:

- **must fix, should fix**: fix it in the PR, whatever the fix's size, one commit per finding or coherent group. In that commit, fix every instance of the finding's class that fails because of this change: the ones the reviewer listed, and any others you find (`git grep`, read the callers), in lines the change adds or in old code it newly reaches. If the fix would cross a bound, don't change the code: leave it for the user, with the `why` `its fix would cross <the bound>`.

  An instance that already failed the same way at the fork point isn't this change's doing. Unless a pre-existing finding covers it, handle it as the pre-existing bullet says, in the same commit when you fix it. When you propose it instead, say so in `left_undone`.

  Only a code change that removes the failure fixes a must fix. A deploy step, a note in the docs or a paragraph in the PR description doesn't. If one of those is the only remedy you see, don't write it in: leave the finding for the user, with the cost as its `why`: what fails, for whom, and for how long.

  Before you fix a finding, look at where it sits. When it's a new hole in the mechanism that an earlier review's fix in this pass added or changed (`git blame` shows whose lines), first ask whether the objective can be met without that mechanism: patching only grows it, and the next review finds the next hole. Say what you decided in `approach`. A plain bug in your fix, which a correction settles, isn't this: fix it and carry on.
- **fix later**: a small fix, make it in the PR, every instance of its class as above. A large one in lines this PR changed, don't change the code: leave it for the user, with the fix's size and what it touches as its `why`. A large one outside those lines, propose it.
- **nitpick**: fix it when its fix is small, or when it's in lines this PR changed and crosses no bound. Otherwise propose it. One about a commit message or the commit history is only `recorded`: the branch isn't rewritten for it.
- **pre-existing**, at any severity: this bullet replaces the ones above. Fix it in the PR when its fix is small, every instance of its class. Propose it when its fix is large.

Fix a finding about the PR's description in the description, not in a commit: return the PR's whole new body, as `pr_body` below. This is the body on record, each line quoted with `> `:

{{PR_BODY}}

When its Risk section opens with a risk tier and the look it asks for, such as "Medium risk: read the diff.", keep that sentence as it is, first in the section: the task's tier decides it, not a finding. Where crew wrote that sentence, it refuses a new body that doesn't open the section with one.

The reviewers also read the PR's title, the line at its top that says Claude posted it, and the Evidence list at its end, which crew writes from the recorded evidence. None of them is in that body, so a new one can't fix them. Leave a finding about one for the user, with a `why` that names the part and says what it should say instead. When `crew config PR_CONVENTIONS --task {{TASK}}` says `repo`, crew adds no Evidence list: any evidence is in the body above, and a new body can fix it.

If you committed fixes, run the project's tests, linters and type checks as AGENTS.md describes. Everything must pass before you return a result. Add commits, and never rewrite those the review read.

{{PUSHING}}

# What to return

Return either a `result` or a `question`, never both. Before you return either, commit everything and stay on the task's branch: crew refuses a return that leaves uncommitted changes in the worktree, or the worktree off the branch. When crew refuses a return, it records nothing from it and tells you every reason, and you return again, in full.

`result`, once every finding is settled:

- `outcomes`: one entry for each finding above, those you matched included. crew refuses a result that leaves one out, gives one twice, or names any other. It records each entry as the finding's verdict and outcome, and decides from them whether another review runs: one does while the pass has a review left and a must fix or should fix was fixed in a commit, unless every such fix was in tests alone (`in_tests`) and the Claude reviewer reported.
  - `finding`: the finding's number in the list above, from 1.
  - `same_as`: on a later finding of a defect you matched, the number of an earlier finding of the defect: its first, say. Leave it out on that first one, and on every finding you matched with none. crew then shows the defect once, naming each reviewer. Findings of one defect get the same verdict and the same outcome, so copy every field from the first, word for word: crew refuses them when a field differs, and names it. Only `flipped`, `pre_existing`, `repeat` and `still_open_from` are each finding's own. When one of them repeats a finding still with the user, that one gives `still_open_from`, and the others are left for the user with a `why`.
  - `verdict`: `agree`, `disagree` or `uncertain`, as above.
  - `severity`: the severity you hold the finding at, which crew acts on in place of the reviewer's. With `agree`, `must fix`, `should fix`, `fix later` or `nitpick`. With `disagree`, always `disputed`. With `uncertain`, always `uncertain`.
  - `flipped`: true when the finding carries the label and you keep it. False when you drop it, or it never had it. crew refuses true on a finding without the label, here and on the next two.
  - `pre_existing`: the same, for the label `pre-existing`.
  - `repeat`: the same, for the label `repeat`. With false on a finding that has it, crew treats the finding as new from then on.
  - `kind`: what became of the finding:
    - `fixed`: in one or more commits, in the PR's description, or both.
    - `proposal`: you proposed it. Only for a fix later, a nitpick, or a finding whose `pre_existing` is true. Findings of one defect share a kind, so a must fix or should fix that only some of them call pre-existing is fixed or left for the user.
    - `recorded`: nothing to do but note it. Only for a nitpick.
    - `left for the user`: they decide. Always for a disputed or uncertain finding.
  - `still_open_from`: on a repeat still with the user, the number the findings above give for it. Leave it out on any other finding, and once the user has decided it.
  - `commits`: with `fixed`, the full SHA of every commit that fixed it. Each has to be on the branch and come after the last commit the review read. Leave it out with any other kind, and when only the PR's description was fixed.
  - `in_tests`: with `commits`, true when all you changed to fix this finding is tests: test files, or the helpers, fixtures and recorded data that only tests use. Leave it out otherwise. It isn't true of a check that ships with the product, one its users run or that runs in production, even when it's called a test or a check, nor of a fix that also changed anything else in the repo, docs included. A commit you share with another finding's fix doesn't matter: go by what fixed this one. crew takes your word for it. A must fix or should fix fixed in tests alone needs no other review, so when they all were, and the Claude reviewer reported, the review is clean and the pass ends with no review of those fixes. crew's summary of the pass on the PR then names their commits, as fixes in tests alone that haven't been reviewed again. crew refuses it without `commits`.
  - `in_description`: with `fixed`, true when the body you give in `pr_body` fixes the finding. Leave it out otherwise. crew refuses a fix with neither this nor `commits`.
  - `instances`: with `fixed`, how many instances of the finding's class you fixed, when it's more than one. Leave it out otherwise. crew shows the count beside the fix.
  - `left_undone`: with `fixed`, what the fix left undone, when it left anything. Leave it out otherwise.
    - `proposal`: the file name of the proposal that covers it. Leave it out when what's left is for the user to decide: crew then counts it as waiting on them.
    - `why`: what's left, or what makes its fix large. Never empty.
  - `proposal`: with the kind `proposal`, the proposal's file name, which ends the path `crew propose` prints. Leave it out with any other kind.
  - `why`: with `proposal`, what makes the fix large. With `left for the user`, why it's left for them, in a few words: always when you agree with the finding, unless you give `still_open_from`. On a disputed or uncertain one, give your counter-evidence or what you couldn't settle. Leave it out with `fixed` and `recorded`. crew shows it to the user.
  - `approach`: on a new hole in the mechanism an earlier fix of this pass added, what you decided about that mechanism. Leave it out otherwise. crew records it with the outcome.
    - `decided`: `kept` or `changed`.
    - `why`: why you kept it, or what you changed it to. Never empty.
- `other_commits`: the commits after the last one the review read that fixed none of the findings: one that a later commit undid, say, or that a check needed. Leave it out when there are none. crew refuses a result while any such commit is in neither an outcome nor here, and lists it.
  - `commit`: the commit's full SHA.
  - `why`: what it's for, or which commit undid it. Never empty.
- `pr_body`: the PR's whole new body, when an outcome has `in_description`. Leave it out otherwise: crew refuses either without the other. Start from the body above, without the `> ` before each line, and check every claim you change against the code. crew records it in place of that one, and the next hand-over writes it to the PR. The user's collaborators read it too, so don't mention the ledger, task files or agents. crew refuses the body already on record and, unless `PR_CONVENTIONS` is `repo`, one with an `## Evidence` section, since crew adds that list itself.
- `diagnosis`: why review didn't settle, when crew says below that this is the last review the pass may run and your fixes for it need one more, as it says there. Leave it out otherwise.

`question`, in place of a result, when you need a decision from the user before you can settle the findings. Say what you found, the options you see and which you recommend. Leave it out when you return a result. crew records the question and stops the task until it's answered, then gives you the answer, and you return an outcome for every finding, those you'd already settled included. Return one for:

- a finding that means the objective or a gate no longer holds;
- a check that fails and that you can't make pass inside your change;
- anything irreversible.

Don't return one for a finding that's the user's to decide, or whose fix would cross a bound: its outcome is `left for the user`, and the user reads it with the PR. Don't return one for a design choice either: those are yours, within the project's rules.
