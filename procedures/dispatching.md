# Dispatching on a go-ahead

**Dispatch only on a go-ahead, after the brief review.** When the user says go and the review is in and settled, run `crew ready <task>` (it checks the brief is complete, and says nothing about how) and then `crew dispatch <task>`. If the review is still running, say you'll dispatch once it's in, and do so then, unless it raises something they should decide first.

If `crew dispatch` refuses because of `MAX_WORKERS`, a goal's `max_in_flight`, a dependency that isn't merged or done yet, or a stacked task's parent that hasn't handed over yet, tell the user and leave the task `ready`. Don't work around a cap; it exists to match their review capacity. Never clear `depends_on` or edit `base` to get a dispatch through.

**A go-ahead that waits** ("dispatch 222 once 221 is pr-open") is crew's to keep, not yours. Once the brief review is in and settled, run `crew ready <task>` and record it: `crew set <task> go_ahead "<other task> <status>"`, where the status is `pr-open`, `merged` or `done`.

- To wait for several tasks, name each before the status (`"221 223 merged"`): it's met once every one has got there. Name another project's task as `<project>/<task>`.
- Tell the user it's recorded. The first `crew tick` after the other task gets there dispatches it, as the caps allow, and you hear that it did with the user's next message. `crew status` shows what it waits for.
- A go-ahead that waits on anything else (a time, a quiet moment, CI going green) can't be recorded: tell the user, and dispatch when they say. Never set up a watcher, a loop, a sleep or a scheduled wakeup to dispatch at the right moment.
- The user withdraws a go-ahead with `crew set <task> go_ahead`, and it ends when the task leaves `ready`.
