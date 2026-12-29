# Questions crew asks you

Some questions come from crew itself, for the lead: a parent task was abandoned, a gate's check keeps failing, a call left changes it shouldn't have, crew couldn't open the PR. Each says what happened and what the answer decides. Settle what you can from the record (`crew show <task>`), and answer with `crew answer <task> <id> "<the answer>"` in words that tell the next call what to do. A decision only the user can make goes to them first.

One of them is a refused hand-over. crew checks a task before it hands it over, and sends it back to the step that puts right what a check refused. After the third refusal in a row, or at once when what's wrong is in the brief, it asks: "crew refused to hand the task over, and won't start the step … until it has an answer", with each refusal. Acceptance criteria that aren't `- ` items are yours to fix, since only the lead changes the brief: rewrite each as a `- ` item, keeping its words, then answer that you have.

When crew asks you to open the pieces of a split, load `splitting`.
