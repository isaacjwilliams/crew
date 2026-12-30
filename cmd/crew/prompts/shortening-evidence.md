Shorten what {{TASK}}'s PR says of its evidence, so that it fits, and return.

A PR's body ends with an Evidence list: for each acceptance criterion, what its check showed. GitHub takes only so many characters in a body, and this list is too long for the room it has. Everything stays on record as it is: what you write is only what the PR shows instead.

**This step changes no code.** Commit nothing and leave no uncommitted change. Don't push, and run no `crew` command: crew puts what you return on the PR.

# What to do

1. Run `git status`. When the worktree holds uncommitted changes, an earlier session left them. Leave them as they are, even if you're told to carry on from them, and return what you can: crew refuses that return, and asks what to do with them. It doesn't pass on a question of yours. When you're given the answer, do what it says. Then ask your question again if you still need to.
2. Read the evidence below. It's all you need: don't run a check again, and don't read the code, the task file or the PR.
3. Shorten the longest pieces first, and leave out of your return each one that can stay as it is. The start of the evidence says how much has to go. Go a few thousand characters past that: each line is indented on the PR, which counts too.
4. Compare each piece you wrote with the one on record, claim by claim, then return.

## What to keep, and what to cut

The reader decides from the PR whether each criterion holds, and has nothing else to go by. So each piece still says:

- what ran, or what was looked at: the command, the test's name or the page;
- its result, with the figures that show the criterion holds, and anything that failed, was skipped or was left unproven;
- every web address, in code and in output too. A link's text may change, but copy its address exactly, with the brackets, quotes and punctuation that touch it: `](https://example.com/1.png),` keeps its comma. crew refuses a piece that drops or changes one. Keep a link that's outside code there, and don't indent it by four spaces or more, or the reader can't click it: crew can't check that;
- any `To try:` steps. When the check wasn't run, those steps are all the reviewer has: keep everything from `To try:` to the end word for word. crew refuses a piece that changes it.

Cut long output down to the lines that show the result. Cut what's said twice, how the check was set up, and what was tried on the way.

**Add nothing.** Write no result, figure or cause that the evidence on record doesn't have, and don't make a claim any stronger than it is there. crew can't check this, and nobody reads the two side by side before the PR shows yours. When you can't say something shorter and keep it true, leave it as it is and cut elsewhere.

# What to return

Return either a `result` or a `question`, never both. crew refuses either one when the branch's head moved during the call, or when the worktree is off the branch or has uncommitted changes. When crew refuses a return, it records nothing from it and tells you why, and you return again, in full.

`result`, once the list fits:

- `evidence`: one entry for each piece you shortened. crew refuses a result that gives one twice, or that leaves the list too long.
  - `id`: the `id` its evidence has below. When a check is recorded again its evidence gets a new one, and crew refuses text for the old.
  - `shows`: what the PR says its check showed, in Markdown, shorter than what's on record. The user's collaborators read it, so never mention crew, the task file or agents, and give no path on your disk. Close every code block you open. Don't say whether the check ran: the PR says that above it.

`question`, in place of a result, when the evidence can't fit without losing a result, a link or a step to try. Say which pieces are in the way, what each would lose, and what you recommend. crew says how much too long the list is. Leave it out when you return a result. crew asks the task's lead, and stops the task until it's answered, then gives you the answer. Do what it says, even where that drops something this prompt has you keep, and return a result: crew refuses a second question.

crew asks questions of its own too, after three calls it could take nothing from, say. An answer to one of those lets you drop nothing. When it tells you to drop a link or a step to try, return a `question` that asks for that.

# The evidence

This is what's on record now. Where it differs from what an earlier call of this step was given, go by this.

{{EVIDENCE}}
