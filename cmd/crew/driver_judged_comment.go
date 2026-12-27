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
// commits it names. news holds, for the lead, what the PR can't be told: GitHub will
// never take it, or p keeps evidence off its PRs. It's safe to repeat: crew finds the
// comments it posted by their tags.
func (d driver) tellOfJudgings(p *Project) (news []string, err error) {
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
	for _, r := range judgings {
		text := r.EvidenceJudged().comment(d.task.AcceptanceCriteria(), records)
		unsaid := "its project keeps evidence off its PRs"
		if !p.FollowsRepoPRConventions() {
			if unsaid, err = d.postOnce(text, "<!-- crew evidence-judged: "+r.ID+" -->"); err != nil {
				return nil, err
			}
		}
		if unsaid != "" {
			news = append(news, fmt.Sprintf("%s: this isn't on the PR (%s): %s", d.task.ID(), unsaid, oneLine(text)))
		}
	}
	return news, nil
}

// postOnce posts text on the PR with tag, unless a comment there has the tag. never
// is why GitHub will never take it.
func (d driver) postOnce(text, tag string) (never string, err error) {
	onPR, me, err := d.readConversation()
	if err != nil || markedComment(onPR, me, tag) != "" {
		return "", err
	}
	return d.postComment(d.conversation(), "", commentBody(text, tag))
}

// comment is what the PR is told of a judging: the commits the change spans, the
// criteria whose evidence was kept, and those whose checks had to run, each with
// why. criteria are the brief's, by their first lines.
func (j *EvidenceJudged) comment(criteria []string, records []Record) string {
	var from, kept, again []string
	for _, v := range j.Verdicts {
		item := fmt.Sprintf("- **%d.** %s", v.Criterion, inComment(criterionLine(criteria, v.Criterion), 200))
		reason := inComment(v.Reason, 500)
		if v.Evidence != "" {
			commit := recordOf(records, v.Evidence).Evidence().Commit
			if commit != j.Commit && !slices.Contains(from, commit) {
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
		text = append(text, "Checks run on the changed branch:", strings.Join(again, "\n"))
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
