# A task that builds on another, or waits for one

A task can be based on another task's unmerged branch, so its PR targets that branch and shows only its own diff. That's a **stacked** task, on its **parent**. The user reviews and merges a stack from the bottom up, and may hold the whole stack open to try it together.

- **Declare it at intake:** `crew new "<title>" --branch <name> --project <p> --on <parent task>`. That sets `base` to the parent's branch and `depends_on` to the parent. Say in the brief's Context what the parent provides that this task builds on. Stack only when the pieces really build on each other; independent pieces stay on the default branch.
- **A task that shouldn't build on the parent until the user has accepted it isn't stacked:** give it `depends_on` alone, `crew set <task> depends_on <other task>`, which waits for the merge.
- **Dispatch** of a stacked task works once the parent has been handed over for the first time, so the task builds on a parent that has finished its first run. The parent needn't be merged.
- **A wait on another project's task** names it as `<project>/<task>`, in `depends_on` or `go_ahead`: `crew set <task> depends_on isaac-webapp/003`, say. crew holds and releases the task as it does for one in its own project. `crew status` shows the wait in both projects: the waiting task names what it waits on, and the task it waits on names it. A bare name or number always means the task's own project.
- Never clear `depends_on` or edit `base` to get a dispatch through.
- Never delete or ask anyone to delete an unmerged parent branch: GitHub closes the PRs stacked on it.
