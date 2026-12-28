<!-- Why CI was red on a worker's PR, and what was done about it.
     - One comment for each commit a review round's "CI failed on <sha>" line reports.
     - crew writes it once that line is settled: CI is green again, or it's waiting on a person.
       Anyone else posts one with `crew ci-summary <task> <sha> <file>`, adding `--not-the-branch`
       before <task> when the branch didn't cause it.
     - Leave out this comment and the <…> placeholders. Keep each part to a sentence or two.
     - It's for the user's collaborators too: never mention the ledger, tasks, review rounds or agents.

     "What was done" is one of these:
     - The branch caused it: "Fixed in <short sha>: <what changed, in a line>."
     - It didn't, and a rerun of the failed jobs passed: "Nothing in this PR caused it. A rerun of
       <check> passed."
     - It didn't, and the rerun failed again: "Nothing in this PR caused it. A rerun of
       <check> failed again, so it's waiting on a person."
     - It didn't, and the rerun was cancelled or is held for approval: "Nothing in this PR caused it.
       A rerun of <check> didn't finish, so it's waiting on a person."
     - It didn't, and it couldn't be rerun from here: "Nothing in this PR caused it. Someone needs to
       rerun <check>, <check>."
     - It didn't, and the branch has moved on from that commit: "Nothing in this PR caused it. The
       branch has newer commits since, and CI runs on those." If you reran it before that, say first
       how the rerun went.
     - It didn't: the base branch fails the same way: "Nothing in this PR caused it: <base> fails the
       same way, so it may need a fix there." If you reran it, say then how the rerun went. -->
## CI was red

**What failed:** <check>, <check> on <short sha>.

**Why:** <the cause, in a sentence or two: what the log showed>

**What was done:** <from the list above>
