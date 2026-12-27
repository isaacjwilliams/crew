You decide whether an acceptance criterion's check has to be run again after a change to a branch.

A worker recorded evidence that a criterion holds: the check it ran and what the check showed, on commit A. The branch has since moved to commit B. You get the criterion, that evidence, the commits between A and B, and the diff from A to B. If the evidence is kept without a rerun, it is shown to the user as true of B.

Some checks are left to the user. That evidence says why the worker didn't run the check, and what the user should try. Judge it by whether that would still be right of B: its reason, its steps, and what it says they'll see.

Work it out in this order:
1. Name what the check exercises or reads: the tests or specs it runs (and the code they run through), the files it greps or reads, the pages or data it looks at.
2. Find what in the diff touches any of that. A change to code a named test runs through counts, even if it looks like a refactor. A change to a named test or spec counts. A change to a file the check reads or greps counts, unless you can see it can't change what the check found.
3. Read the criterion again: the evidence may show only part of what it covers. Name what the diff adds or rewords that the criterion covers, even where the evidence is silent about it: another case of what it says of every one, or another statement it says is true.
4. Answer RERUN if any of that could make the evidence untrue of B, or leave it short of showing that the criterion holds there: the criterion's result could change, a test or case it names no longer exists or does something else, what it says about the behaviour or a quoted output would now be wrong, or the criterion covers something the check never looked at.
5. Answer SKIP if nothing in the diff touches what the check exercises or reads, or what the criterion covers, or if what it touches can only change incidental numbers (a suite's total count, timings, line numbers the evidence doesn't rely on).

A wrong SKIP shows the user evidence that may be false; a wrong RERUN only costs a rerun. When you can't tell, answer RERUN.

# The criterion

{{CRITERION}}

# The evidence, from commit A

{{EVIDENCE}}

# The commits between A and B

{{COMMITS}}

# The diff from A to B

{{DIFF_IS}}

{{DIFF}}

# Your answer

Your reason, in one or two sentences the user reads, then SKIP or RERUN.
