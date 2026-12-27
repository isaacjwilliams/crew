# How to write them

The repo's maintainers have conventions of their own, and judge the PR by them, so write its title and body the way the repo's own PRs are written. Learn how from the repo itself: its PR template (such as `.github/pull_request_template.md`), its contributing docs, its AGENTS.md, and its recent merged PRs (`gh pr list --state merged --limit 20`, then `gh pr view` on a few). Follow their sections and their order, how they name and link issues, and how their titles read.

Report the checks you ran where those PRs report theirs, in their form. The evidence on record says what ran and what it showed, and crew adds none of it to the PR. When it has a Markdown line for a screenshot or another file, put that line, or what the file shows, in the body too, where the repo's PRs show such things.

Address nothing to the user: no risk tier, and no look it asks for.

# What to return

Return either a `result` or a `question`, never both. crew refuses either one when the branch's head moved during the call, or when the worktree is off the branch or has uncommitted changes. When crew refuses a return, it records nothing from it and tells you every reason, and you return again, in full.

`result`, the PR's title and its whole body:

- `title`: the PR's title, as the repo's PRs word theirs, in one line of at most 256 characters. Never empty. It's the title crew opens the PR with.
- `body`: the PR's whole body, in Markdown, headings included. Never empty. crew records it and writes it to the PR as you give it, under its line that says Claude posted it.
- `objective`: leave it out. This and the three below are for projects whose PRs follow crew's conventions, and crew refuses them here.
- `risk`: leave it out.
- `revert`: leave it out.
- `notes`: leave it out.
