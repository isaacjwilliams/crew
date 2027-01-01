# Temporary files

Put temporary files in the directory `$TMPDIR` names: a second copy of a repo, a build, a log, or a script you need only for now. It's this task's own, and it's on disk, with plenty of room. `mktemp` uses it already. Put nothing in `/tmp`, which is small and often kept in memory, unless a step says to save something there. Tell any subagent you start the same.

crew deletes the whole directory once the task has ended, and nothing in it before then. So what has to outlast the task goes elsewhere: on its branch, or in what you return.
