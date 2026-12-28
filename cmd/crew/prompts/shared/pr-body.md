This is the PR's body on record, each line quoted with `> `:

{{BODY}}

Before you return, read it again. A change to the branch can make something in it untrue: what it says the change does, its risk, how to revert it, or what the checks show. When something in it is no longer true, give the PR a new body that is. Otherwise leave it alone, unless a comment or a finding asks for a change to it.

To change it, return the PR's whole new body, as `pr_body` below. Start from this one, without the `> ` before each line, and check every claim you change against the code or the data. crew records it in place of this one, and the next hand-over writes it to the PR. The user's collaborators read it too, so don't mention the ledger, task files or agents.

When its Risk section opens with a risk tier and the look it asks for, such as "Medium risk: read the diff.", keep that sentence as it is, first in the section: the task's tier decides it, not you. Where crew wrote that sentence, it refuses a new body that doesn't open the section with one. It also refuses:

- a blank body: leave `pr_body` out when nothing changes;
- the body already on record;
- unless `crew config PR_CONVENTIONS --task {{TASK}}` says `repo`, one with an `## Evidence` section, since crew adds that list itself;
- one that's too long for GitHub with what crew adds to it: GitHub takes {{MAX_LENGTH}} characters.

The PR's title, the line at its top that says Claude posted it, and the Evidence list crew adds at its end aren't in that body, so a new one can't change them. In a project whose `PR_CONVENTIONS` is `repo`, crew adds no such list: any evidence is in the body, and a new one can change it.
