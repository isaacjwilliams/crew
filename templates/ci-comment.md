<!-- Why CI was red on a worker's PR, and what was done about it.
     - One comment for each commit a review round's "CI failed on <sha>" line reports.
     - Fill it in when you're done with that line: CI is green again, or it's waiting on a person.
       Post it with `crew ci-summary <task> <sha> <file>`, adding `--not-the-branch` before <task>
       when your branch didn't cause it.
     - Leave out this comment and the <…> placeholders. Keep each part to a sentence or two.
     - It's for the user's collaborators too: never mention the ledger, tasks, review rounds or agents.

     "What was done" is one of these:
     - Your branch caused it: "Fixed in <short sha>: <what changed, in a line>."
     - It didn't, and a rerun of the failed jobs passed: "Nothing in this PR caused it. A rerun of
       <check> passed."
     - It didn't, and the rerun failed again: "Nothing in this PR caused it. A rerun of
       <check> failed again, so it's waiting on a person."
     - It didn't, and the rerun is still going: "Nothing in this PR caused it. A rerun of
       <check> is still going."
     - It didn't, and the rerun was cancelled or is held for approval: "Nothing in this PR caused it.
       A rerun of <check> didn't finish, so it's waiting on a person."
     - It didn't, and it couldn't be rerun from here: "Nothing in this PR caused it. Someone needs to
       rerun <check>, <check>."
     - It didn't, and the branch has moved on from that commit: "Nothing in this PR caused it. The
       branch has newer commits since, and CI runs on those."
     - It didn't: the base branch fails the same way: "Nothing in this PR caused it: <base> fails the
       same way, so it needs a fix there." -->
## CI was red

**What failed:** <check>, <check> on <short sha>.

**Why:** <the cause, in a sentence or two: what the log showed>

**What was done:** <from the list above>
