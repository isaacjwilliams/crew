Read this change as your profile says, and return what you found.

- The base ref is `origin/{{BASE}}`. Read the change with `git diff origin/{{BASE}}...HEAD`, and its commits with `git log origin/{{BASE}}..HEAD`.
- What the change is for: {{PURPOSE}}

That's all you're told, on purpose: the need to dig is what you're here to find. You're in a clone of the branch, made for this read and thrown away after it. You can run git commands that read, and nothing that changes a file.

# What to return

Where your profile's "Output" gives another format, follow this. Return either a `result` or a `question`, never both.

`result`, once you've read the change:

- `findings`: each thing you found, as a string of its own, most costly first and 10 at most. The author gets them as a numbered list and nothing else of yours, so each one stands on its own: its severity, the file and line, what you had to dig for, why it wasn't obvious, and what you suggest. A likely bug you happened to notice is a finding too: say it's unverified. None is empty: crew refuses the return if one is. Return an empty list when you found nothing wrong: crew then moves the change on, and nobody is asked to do anything about it. So leave out your verdict and what reads well.

`question`, in place of a result, when you can't read the change at all: `origin/{{BASE}}` isn't there, say, or the diff is empty. Say what you ran and what it showed. Leave it out when you return a result. crew stops the change until the question is answered. Don't return one about something in the change you don't understand: that's a finding.
