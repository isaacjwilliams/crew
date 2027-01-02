Judge how a conflict on {{TASK}}'s branch was settled: say whether the resolution needs a code review of its own, and return.

An automated review read this branch, and then it had to be brought up to its base. Whatever git couldn't put together by itself was settled by hand, and no review has read that.

**This step changes no code.** Commit nothing and leave no uncommitted change, even when you can see a fix. Don't push, and run no `crew` command: crew records and posts what you return. Should a command take long, give it the time it needs as you start it: Claude Code stops a background command after 30 minutes unless you ask for more with the command's `timeout`, up to 4 hours. Shorten or divide one that needs more.

# What to do

1. Run `git status`. When the worktree holds uncommitted changes, an earlier session left them. Leave them as they are, even if you're told to carry on from them, and return what you can: crew refuses that return, and asks what to do with them. When you're given the answer, do what it says.
2. Read the resolution below. It's all that settling the conflict changed.
   - Read nothing else, with git or otherwise: not the files it names, nor the branch's other changes, which are reviewed elsewhere, nor the task file or the PR. What the resolution doesn't show, you can't tell.
   - When it's cut off, or has no diff and names no conflict, it isn't a resolution. Return a `question` that says so, and skip step 3.
3. Decide whether it needs a review:
   - It needs one when it holds code neither side wrote, or drops or changes something either side did.
   - It doesn't when it only keeps both sides' changes as they were written, in whatever order.
   - When you can't tell, it needs one.
4. Return.

## How to read it

git put the task's work, as it was before, together with the base the branch is on now. Where it couldn't, it left both sides in the file, between markers. `<<<<<<<` opens the base's side and `|||||||` ends it; `=======` opens the task's side and `>>>>>>>` closes it. Between `|||||||` and `=======` is what both sides started from.

The diff goes from there to the settled branch:

- a `-` line that's a marker, or is between `|||||||` and `=======`, had to go;
- any other `-` line is something the resolution dropped, or moved when a `+` line has it again;
- a `+` line that no `-` line has is one neither side wrote;
- a line that neither `-` nor `+` starts is kept as it was.

A file that one side deleted and the other changed has no markers: what git said of it is all that names it. git left the changed file there, so the diff deletes it when the resolution did, and doesn't show it when the resolution kept it. Either way, one side's change was dropped. The same goes for a file git can't put together line by line, an image say.

# What to return

Return either a `result` or a `question`, never both. crew refuses either one when the branch's head moved during the call, or when the worktree is off the branch or has uncommitted changes. When crew refuses a return, it records nothing from it and tells you why, and you return again, in full.

`result`, once you've judged it. crew posts it as a comment on the PR, for the user and their collaborators, who read there how the conflict was settled. So write `conflicts`, `settled` and `why` as you would on the PR, in a sentence or two each, or a short list: never mention crew, the task file or agents, and never give a path on your disk. crew refuses a result that leaves one of the three empty, or when they're longer than {{MAX_VERDICT}} characters together.

- `conflicts`: what conflicted: each file, and what each side did there. When git met no conflict, say so, and what was changed besides.
- `settled`: how each conflict was settled: what was kept of each side, and anything added, changed or dropped.
- `needs_review`: whether the resolution needs a review, as step 3 has it. crew takes your word for it. When it's true, crew has every acceptance criterion's check run again, and once they all hold, an automated review reads the branch's changes, even when the task has none left. When it's false, the task goes on with no review of the resolution, unless the branch changed while you judged it.
- `why`: why it does or doesn't need one: name the lines that decide it.

`question`, in place of a result, when what's below isn't a resolution (step 2). Say what's wrong with it. Leave it out when you return a result. crew records the question and stops the task until it's answered, then gives you the answer, and you judge the resolution again. Don't return one because you can't tell whether it needs a review: that's a result, with `needs_review` true.

# The resolution

{{RESOLUTION}}
