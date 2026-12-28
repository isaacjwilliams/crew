This is the PR's body on record, each line quoted with `> `:

{{BODY}}

To change it, return the PR's whole new body, as `pr_body` below. Start from this one, without the `> ` before each line, and check every claim you change against the code or the data. crew records it in place of this one, and the next hand-over writes it to the PR. The user's collaborators read it too, so don't mention the ledger, task files or agents.

When its Risk section opens with a risk tier and the look it asks for, such as "Medium risk: read the diff.", keep that sentence as it is, first in the section: the task's tier decides it, not you. Where crew wrote that sentence, it refuses a new body that doesn't open the section with one. It also refuses the body already on record and, unless `crew config PR_CONVENTIONS --task {{TASK}}` says `repo`, one with an `## Evidence` section, since crew adds that list itself.

The PR's title, the line at its top that says Claude posted it, and the Evidence list at its end aren't in that body, so a new one can't change them.
