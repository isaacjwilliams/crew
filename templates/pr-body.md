<!-- The body of a worker's PR. Fill it in from the task file when you open the PR, record it with
     `crew pr-body`, and record it again to keep it true as the branch changes: `crew hand-over`
     writes it to the PR. Leave out this comment and the <…> placeholders.
     It's for the user's collaborators too, so it never mentions the ledger, tasks, agents or crew.
     crew adds the one line that does, saying Claude posted this: don't write it yourself.
     From this alone, a reader should be able to tell whether to merge the PR outright, glance at
     the evidence, or read the code closely. Keep it short: the diff shows what changed.

     - The objective, in a sentence: the outcome this PR reaches, from the task's Goal, and why it
       matters.
     - Risk: first the task's tier and the look it asks for, as one of "Low risk: approve from the
       evidence", "Medium risk: read the diff" or "High risk: read the diff; security review ran".
       Then what could break, for whom, and how far it reaches. When it's small, say so in a line.
     - How to revert: whether reverting the merge is enough, and anything a revert alone doesn't
       undo, such as data written, settings changed or a deploy step.
     - Notes for reviewers: only for a trade-off or an open question. Leave it out otherwise.
     - No Evidence section: `crew hand-over` adds it at the end, an item per gate (acceptance
       criterion) from the evidence recorded with `crew record-evidence`. -->
<The objective, in a sentence.>

## Risk

<Low | Medium | High> risk: <the look>.

<What could break, for whom, and how far it reaches.>

## How to revert

<Revert the merge, plus anything a revert alone doesn't undo.>

## Notes for reviewers

<A trade-off or an open question.>
