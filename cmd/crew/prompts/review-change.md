# Review a change

Adversarially review `{{FROM}}..HEAD` in `{{ROOT}}`. Use the scope exactly as given: don't widen it or reconstruct it. You are reviewing work produced by another AI agent. Be direct and specific. Do not soften findings, and do not manufacture findings to appear thorough.

Follow the rubric at `{{RUBRIC}}` and the briefing at `{{BRIEFING}}`. Follow the rubric exactly, including its `Derived intent vs. stated intent` section: derive intent from the code and tests before you read the stated intent in the briefing. Commit messages are stated intent too, so don't read them until you have written your derived intent: list the range's commits with `git --no-optional-locks log --format=%H {{FROM}}..HEAD`, which shows no messages.

Use `git --no-optional-locks` for git status and diff. Change nothing. What you read is a copy of the branch, made for this review and thrown away after it. It holds only what's committed. It has no remote, and nothing the project installs or builds, so the project's tests may not run there. When something can't run, review by reading: the change's author and CI run the tests.
{{EARLIER}}
# What to return

{{RETURN}}
