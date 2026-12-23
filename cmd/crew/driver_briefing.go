package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// reviewBriefing is what t's reviewers read before the change, as step 3 of the
// pr-review skill has it: the commits r names, then, last, the change's stated
// intent. A reviewer stops at that heading until it has read the code, so no
// "#" or "##" heading comes after it. The intent is in the user's own words and
// the change's. The rest of the task file is the lead's or the worker's, and
// stays out, so a reviewer doesn't take on their view of the change. The PR's
// body goes in whole, though, as the next hand-over writes it, and its Evidence
// list, where it has one, names the acceptance criteria. It's all from the
// ledger and git, so a review never waits on GitHub. It says the working tree
// is clean, which is for its caller to check.
//
// tests/guard.sh reads the first line and the headings from this source, to
// check they're the skill's: keep each on a line of its own, unindented.
func reviewBriefing(p *Project, t Task, r reviewRange) (string, error) {
	scope, err := reviewScope(t, r)
	if err != nil {
		return "", fail("crew can't count the commits %s's review reads: %v", t.ID(), err)
	}
	intent, err := statedIntent(p, t, r)
	if err != nil {
		return "", err
	}
	return `Code review

## Scope

` + scope + `

## How to verify

Look in the repo's AGENTS.md (or CLAUDE.md), at the review root, for the test, lint and run commands.

## Hard constraints

None recorded.

## Stated intent

` + intent + "\n", nil
}

// reviewScope says where the reviewers read, the change under review and which
// of its commits are new to them.
func reviewScope(t Task, r reviewRange) (string, error) {
	commits := func(from string) (string, error) {
		out, err := git(t.Worktree(), "rev-list", "--count", from+".."+r.Head)
		if err != nil {
			return "", err
		}
		n, err := strconv.Atoi(out)
		return plural(n, "commit"), err
	}
	change, err := commits(r.Fork)
	if err != nil {
		return "", err
	}
	newCommits := "this review reads the whole change, so they are the change."
	if r.SinceReview > 0 {
		n, err := commits(r.From)
		if err != nil {
			return "", err
		}
		newCommits = fmt.Sprintf("`%s..HEAD`, %s since the head of review %d.", r.From, n, r.SinceReview)
	}
	return fmt.Sprintf("- The review root: `%s`\n"+
		"- The change: `%s..HEAD`, %s from the fork point `%s` on `%s` to HEAD, `%s`.\n"+
		"- The new commits: %s\n"+
		"- The working tree is clean, so only the commits are in scope.",
		t.Worktree(), r.Fork, change, r.Fork, t.Base(), r.Head, newCommits), nil
}

// statedIntent is what the user and the change say it's for, each part under a
// heading of its own: the user's request, their decisions, their review
// comments, the PR's text and the new commits' messages. Where the user made no
// decision or comment, there's no such part. Any other part that's missing is
// said to be.
func statedIntent(p *Project, t Task, r reviewRange) (string, error) {
	records, err := t.Records()
	if err != nil {
		return "", fail("%v", err)
	}
	decisions, err := t.UserDecisions()
	if err != nil {
		return "", fail("%v", err)
	}
	rounds, err := t.ReviewRounds()
	if err != nil {
		return "", fail("%v", err)
	}
	messages, err := git(t.Worktree(), "log", "--no-show-signature", "--format=----- %H%n%B", r.From+".."+r.Head)
	if err != nil {
		return "", fail("crew can't read the messages of the commits %s's review reads: %v", t.ID(), err)
	}

	request := userRequest(t)
	if request == "" {
		request = "Not recorded: the task quotes no words of the user's."
	}
	parts := []string{"### The user's request\n\n" + request}
	if len(decisions) > 0 {
		parts = append(parts, "### The user's decisions\n\n"+strings.Join(decisionLines(decisions), "\n"))
	}
	if comments := userComments(rounds); comments != "" {
		parts = append(parts, "### The user's review comments\n\n"+comments)
	}
	title, ok := prTitle(records)
	if ok {
		title = "Title: " + title
	} else {
		title = "The PR's title isn't recorded."
	}
	body, ok := prBody(p, t, records)
	if !ok {
		body = "The PR's body isn't recorded."
	}
	parts = append(parts,
		"### Pull request\n\nFrom crew's records, which may differ from what GitHub shows.\n\n"+title+"\n\n"+strings.TrimSpace(body),
		"### Commits\n\n"+messages)
	return demoteHeadings(strings.Join(parts, "\n\n")), nil
}

// userRequest is the user's words that t's Goal quotes, as written: each quoted
// (">") block, without the lead's words between them. It's "" when the Goal
// quotes none.
func userRequest(t Task) string {
	var quotes strings.Builder
	quoting := false
	// Section would drop blank lines and HTML comments from the user's words.
	for _, l := range sectionLines(t.lines(), "## Goal") {
		quoted := strings.HasPrefix(l, ">")
		if quoted {
			quotes.WriteString(l + "\n")
		} else if quoting {
			quotes.WriteString("\n") // a blank line keeps two blocks apart
		}
		quoting = quoted
	}
	return strings.TrimSpace(quotes.String())
}

// userComments are the user's comments in rounds, quoted under a heading for
// each round that has any. It's "" when none does.
func userComments(rounds []ReviewRound) string {
	var out []string
	for _, r := range rounds {
		var quotes []string
		for _, cm := range r.Comments {
			if cm.Text != "" { // a review may only approve
				quotes = append(quotes, blockquote(cm.Text))
			}
		}
		if len(quotes) > 0 {
			out = append(out, fmt.Sprintf("#### Round %d\n\n%s", r.Number, strings.Join(quotes, "\n\n")))
		}
	}
	return strings.Join(out, "\n\n")
}

// prTitle is the title of the task's PR, which only the return of the call that
// wrote the PR's text holds. It's false when there's no such call on record, as
// for a PR a worker opened itself.
func prTitle(records []Record) (string, bool) {
	steps := map[string]bool{}
	for _, r := range records {
		if s := r.Stepped(); s != nil && s.Step == (worker.OpeningPR{}).Name() {
			steps[r.ID] = true
		}
	}
	calls := callsOn(records, func(c *Called) bool { return steps[c.Step] })
	ended, ok := lastDriverRecord(records, func(r Record) bool {
		e := r.CallEnded()
		return e != nil && calls[e.Call] && e.Outcome == callReturned
	})
	if !ok {
		return "", false
	}
	ret, err := worker.ParseReturn[worker.PRText](ended.CallEnded().Result)
	if err != nil || ret.Result == nil { // the call asked a question instead
		return "", false
	}
	return ret.Result.Title, true
}

// topHeading is a Markdown heading of the first or second level, up to its text.
var topHeading = regexp.MustCompile(`(?m)^( {0,3})##?([ \t]|$)`)

// demoteHeadings makes each "#" or "##" heading in text a "####" one, so none
// starts a section of the briefing. A line in a code block that looks like one
// changes too: nothing there is run, and no unclosed block can hide a heading.
// One quoted with ">" stays, since it starts no section.
func demoteHeadings(text string) string {
	return topHeading.ReplaceAllString(text, "$1####$2")
}
