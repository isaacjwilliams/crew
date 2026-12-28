<!-- The automated-review summary on a worker's PR, one for each pass of automated review. crew
     writes it at the hand-over. To write one for `crew review-summary <task> <file>`, fill it in
     from this pass's reviews in the task file's Automated reviews record alone. Leave out this
     comment, the <…> placeholders and any section that would be empty. One line per finding: a
     reader should take it in at a glance.
     It's for the user's collaborators too, so it never mentions the ledger, tasks, proposals or
     agents. Each finding is listed by its outcome. One whose outcome is "withdrawn in round <n>"
     or "recorded" isn't listed. A finding repeated in this pass is one line, from the latest
     outcome that settled it: a repeat that was withdrawn, or is still open from a review of this
     pass, settled nothing.
     A fixed finding goes under "Fixed", whatever its severity and wherever its code is. One whose
     outcome is "proposal …" was left for later, and its line says why its fix is large, as the
     outcome does: under "Already on <base branch>" when its severity is pre-existing, and under
     "Left for later" otherwise. Old instances a fixed finding's outcome also proposes aren't
     listed. What it leaves for the user is: the finding goes under "Left for you" too, with why.

     crew's own summary comes from the same records (reviewPass.summary,
     cmd/crew/pass_summary.go): change it with these rules. It takes only outcomes recorded with
     the author's verdict, and crew writes no summary of a pass that has any other. So it has no
     "Set aside", since an author can't give "not a defect" or "withdrawn", and it shows the
     author's severity beside the reviewer's where the author changed it. It also names both
     reviewers of a finding that each of them raised. It never says a pass that ran after a
     hand-over ran before the PR was ready: with no earlier summary to follow, that one opens
     "<N> automated reviews ran on this PR." When another pass followed, it says how that one ended in place of what this one
     left unread: "Review didn't settle after 3 reviews. Review 4 ran since. It came back clean."
     It never says the PR isn't ready yet: the PR has been handed over by the time the summary is
     read. When the last review came back clean, or only Codex finished it, it counts the commits no
     review has read, leaving out those made for red CI or for comments: "The last came back clean;
     2 commits haven't been reviewed as they are now." The PR's description lists those commits, so
     the summary points there: "The PR's description says what automated review may not have read."
     When must-fix or should-fix findings of that clean review were fixed in tests alone, it names
     those fixes' commits before that: "Fixes made in tests alone for must fix or should fix
     findings (abc1234) haven't been reviewed again." After a rebase it leaves the commits out,
     since those IDs are gone from the branch.
     On a PR that follows its repo's own conventions, the summary ends with the list
     itself, under "What automated review may not have read".

     <N> counts every review in this pass, including one whose reviewers failed. When the record
     has a "Summary posted" line before this pass's reviews, open instead of the line below with
     "<N> more automated reviews of this PR ran since the last summary." ("1 more automated review
     …" for one). Otherwise, when the pass didn't converge, the PR isn't ready for the user, so
     open with "<N> automated reviews ran on this PR."
     The sentences after it say who reviewed, from the Reviewers and Rounds lines:
     - the Claude reviewer only: "Each was by a Claude reviewer." ("It was by …" after a single review)
     - with Codex: "Each was by a Claude reviewer and Codex."
     - when some review's Rounds line is above 0, add "They answered each other's findings in reviews 1
       and 2." (name those reviews; "in each" when every review had a round)
     - for a reviewer that didn't report in some review, add "Codex didn't report in review 2, so the
       Claude reviewer did that one alone." or "The Claude reviewer didn't report in review 2, so Codex
       did that one alone." (name each review; "in any of them" when it never reported)
     - for a review before the last that no reviewer reported in, add "No reviewer reported in
       review 1." (name each review; the line on how the last ended tells of the last)
     The next says what they read. The PR's first review reads all of it. Each later one reads only
     the commits since the last finished review (one the Claude reviewer reported in), or the whole
     PR again when it can't (after a rebase, say).
     A Range line that says "since review <N>" read the new commits; one that says "since <base
     branch>" read the whole PR:
     - all the whole PR: "Each read the whole PR." ("It read the whole PR." after a single review)
     - all the new commits: "Each read only the commits since the last finished review." ("It read
       only the commits since review 2." after a single review, naming the review on its Range line)
     - some of each: "Reviews 1 and 3 read the whole PR, and the others only the commits since the
       last finished review." (name the reviews that read the whole PR)
     The line after that says how the last review ended. When more than one fits, the first wins:
     - clean, with fix-later or nitpick fixes committed for it: "The last came back clean; the <n> small
       improvements made after it haven't been reviewed again." ("It came back clean; …" after a
       single review; "the small improvement made after it hasn't …" for one)
     - clean: "The last came back clean." ("It came back clean." after a single review)
     - it didn't converge (the limit ran out with must-fix or should-fix fixes made for the last
       review): "Review didn't settle after <N> reviews, so this PR isn't ready yet." When the
       pass proposes a split, add "Proposed instead:", then the proposed pieces, one line each:
       what each smaller PR would cover. Call them "smaller PRs", never "tasks". Otherwise add
       "The latest fixes haven't been reviewed again."
     - no reviewer reported in any review: "None could finish, so this PR hasn't had an automated review."
     - only Codex reported in it: "The Claude reviewer couldn't finish the last, so only Codex has seen the latest fixes."
     - no reviewer reported in it: "The last couldn't finish, so the latest fixes haven't been reviewed again." -->
## Automated review

<N> automated reviews ran before this PR was ready for you. <Who reviewed, from the list above.> <What they read, from the list above.> <How the last one ended, from the list above.>

- <only after "Proposed instead:", one line per smaller PR: what it would cover>

**Fixed**
- [<severity>] <what was wrong, in a line> (<short sha>, or "PR description")

**Set aside**
- <the finding, in a line> — <one reviewer raised it, the other refuted it, and the evidence sided with the refuter, in a few words>

**Left for later**
- <what could be better, in a line> — <why its fix is large, in a few words>

**Already on <base branch>**
- [<severity>] <the finding, in a line> — <why its fix is large, in a few words>

**Left for you**
- <the finding, in a line> — <why it's left: disputed, with the evidence in a few words / couldn't be settled / its fix would break an acceptance criterion or a project rule, or go out of scope, and which / only a deploy window would close it, and what that costs in a few words / too big a fix for this PR, and its size in a few words / reviews disagreed about it / still open from an earlier review>
