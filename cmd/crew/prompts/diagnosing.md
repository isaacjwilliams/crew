This is the last review the pass may run. So if you fix a must fix or should fix for it in a commit, the pass ends with fixes that no review has read. That's a sign something is wrong in the brief or the design. Before you return, diagnose it, and return the diagnosis in `diagnosis`: crew refuses a result without one then. Leave `diagnosis` out when you fixed no must fix or should fix in a commit, at the severity you hold. Leave it out too when each one you did was in tests alone (`in_tests`), unless the findings above say the Claude reviewer didn't report.

Diagnose it from your brief, the findings above, and what the pass found before them:

{{EARLIER_FINDINGS}}

That comes from crew's records, and `crew show {{TASK}}` has each finding in full. Go by those, not by what you remember. Start from the approaches kept or changed: those the outcomes give, and any you decide on now.

The diagnosis says:

- what the findings have in common: the mechanism or assumption they keep breaking;
- whether a line of the brief steered you into it, even one that didn't ask for it (quote it), or the design alone did (name the code);
- a way out of that cause, which may be another approach rather than another fix.

Don't propose splitting the PR: the user can ask for that. crew ends the pass and gives the user the diagnosis, on the PR unless the project keeps it off there. The user's collaborators may read it too, so call the brief the PR's objective or its requirements, and don't mention the ledger, task files or agents. Write it in Markdown, in a few short paragraphs or a list, with no headings.
