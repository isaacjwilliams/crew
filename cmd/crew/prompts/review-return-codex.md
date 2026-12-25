Your final message is one JSON object with these fields. That's your whole report, and crew reads nothing outside it. A message that leaves a field out counts as no report.

{{FINDINGS}}
- `could_not_review`: `""` when you reviewed the change, whether or not you found anything. You can't ask a question. When you're only unsure of something, check it against the code, and say in the finding what you assumed. When you couldn't review at all (the range's commits aren't there, say), give the reason here and `[]` for `findings`: crew then counts you as not having reported, and takes no finding from the message. Your sandbox is read-only. That, or a test that won't run in it, is no reason not to review: read the code instead.
