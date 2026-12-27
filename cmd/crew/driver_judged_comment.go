package main

// The PR comment that says which criteria's evidence crew kept after the branch
// changed, and which checks ran again.

import (
	"fmt"
	"slices"
	"strings"
)

// tellOfJudgings has the PR hold a comment for each time crew judged the task's
// evidence since the last hand-over. Each stays as posted, since it's about the
// commits it names. news says which ones GitHub will never take, for the lead.
// It's safe to repeat: crew finds the comments it posted by their tags.
func (d driver) tellOfJudgings() (news []string, err error) {
	if d.task.PR() == "" {
		return nil, nil
	}
	records, err := d.task.Records()
	if err != nil {
		return nil, err
	}
	var judgings []Record // oldest first
	for _, r := range inOrder(records) {
		switch {
		case handsOver(r):
			judgings = nil
		case r.EvidenceJudged() != nil:
			judgings = append(judgings, r)
		}
	}
	if len(judgings) == 0 {
		return nil, nil
	}
	onPR, me, err := d.readConversation()
	if err != nil {
		return nil, err
	}
	for _, r := range judgings {
		tag := "<!-- crew evidence-judged: " + r.ID + " -->"
		if markedComment(onPR, me, tag) != "" {
			continue
		}
		text := r.EvidenceJudged().comment(d.task.AcceptanceCriteria(), records)
		never, err := d.postComment(d.conversation(), "", commentBody(text, tag))
		if err != nil {
			return nil, err
		}
		if never != "" {
			d.note("crew gave up on saying on the PR which evidence it kept", never)
			news = append(news, fmt.Sprintf("%s: crew kept evidence from before a change to the branch, or ran its checks again, and couldn't say so on the PR: %s.", d.task.ID(), never))
		}
	}
	return news, nil
}

// comment is what the PR is told of a judging: the commits the change spans, the
// criteria whose evidence was kept, and those whose checks run again, each with
// why. criteria are the brief's, by their first lines.
func (j *EvidenceJudged) comment(criteria []string, records []Record) string {
	var from, kept, again []string
	for _, v := range j.Verdicts {
		words := "(a criterion the brief no longer has)"
		if v.Criterion <= len(criteria) {
			words = inComment(criteria[v.Criterion-1], 200)
		}
		item := fmt.Sprintf("- **%d.** %s", v.Criterion, words)
		reason := inComment(v.Reason, 500)
		if v.Evidence != "" {
			commit := recordOf(records, v.Evidence).Evidence().Commit
			if !slices.Contains(from, commit) {
				from = append(from, commit)
			}
			reason = "Checked on " + commit + ". " + reason
		}
		item += "\n  " + reason
		if v.Kept {
			kept = append(kept, item)
		} else {
			again = append(again, item)
		}
	}
	text := []string{fmt.Sprintf("**Evidence after a change to the branch**, from %s to %s.", strings.Join(from, " and "), j.Commit)}
	if len(kept) > 0 {
		text = append(text, "Kept without running the check again, since the change can't affect what it showed:", strings.Join(kept, "\n"))
	}
	if len(again) > 0 {
		text = append(text, "Run again:", strings.Join(again, "\n"))
	}
	if len(kept) > 0 {
		text = append(text, "To have a kept check run again, say so in a comment.")
	}
	return strings.Join(text, "\n\n")
}

// inComment is text on one line of a comment, at most n characters of it, that
// notifies nobody and hides nothing.
func inComment(text string, n int) string {
	text = oneLine(text)
	if short := cut(text, n); short != text {
		text = short + "…"
	}
	return strings.NewReplacer("@", "@\u200b", "<!--", "&lt;!--").Replace(text)
}
