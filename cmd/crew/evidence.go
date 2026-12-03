package main

// A task's acceptance criteria and the evidence for them, as its ## Evidence
// and its PR body give it, with the security review a high-risk task records
// there.

import (
	"fmt"
	"iter"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// AcceptanceCriteria is the first line of each of the task's criteria: the
// top-level "- " items under ## Acceptance criteria, in order. Nested items and
// the lines that continue an item aren't criteria of their own.
func (t Task) AcceptanceCriteria() []string {
	var criteria []string
	for _, l := range strings.Split(t.Section("## Acceptance criteria"), "\n") {
		if item, ok := strings.CutPrefix(l, "- "); ok {
			criteria = append(criteria, item)
		}
	}
	return criteria
}

// Evidence is what one place the user reads, the task's ## Evidence or its PR
// body's, shows for each acceptance criterion, by its number.
type Evidence map[int]EvidenceItem

// EvidenceItem is one criterion's evidence: the commit it names as the one it
// ran on, or "" when it names none, and what it says after that.
type EvidenceItem struct {
	Commit, Text string
}

// evidenceCommit finds the commit an evidence item names, as "(on <sha>)".
var evidenceCommit = regexp.MustCompile(`\(on ([0-9a-f]{7,40})\)`)

// itemNumber is the criterion number a "<n>. …" line starts with, and the rest
// of the line after "<n>.", or 0 when it starts none.
func itemNumber(line string) (int, string) {
	num, rest, _ := strings.Cut(line, ".")
	if n, err := strconv.Atoi(num); err == nil && n > 0 {
		return n, rest
	}
	return 0, ""
}

// evidenceItem is the item whose numbered line goes on with rest, with the
// lines under it: the commit named by the first "(on <sha>)" in rest, and as
// Text what follows that, the lines under it included. The line up to there is
// the criterion's words, not evidence; with no "(on <sha>)" the whole line is.
func evidenceItem(rest, under string) EvidenceItem {
	m := evidenceCommit.FindStringSubmatchIndex(rest)
	if m == nil {
		return EvidenceItem{Text: under}
	}
	afterSHA, shaStart, shaEnd := m[1], m[2], m[3]
	return EvidenceItem{Commit: rest[shaStart:shaEnd], Text: rest[afterSHA:] + "\n" + under}
}

// Within is the items for the first n criteria: one numbered past them is no
// criterion's evidence. It's nil when e is.
func (e Evidence) Within(n int) Evidence {
	w := maps.Clone(e)
	maps.DeleteFunc(w, func(i int, _ EvidenceItem) bool { return i > n })
	return w
}

// Gaps is the numbers of the first n criteria that have no item.
func (e Evidence) Gaps(n int) []int {
	var gaps []int
	for i := 1; i <= n; i++ {
		if _, ok := e[i]; !ok {
			gaps = append(gaps, i)
		}
	}
	return gaps
}

// Unnamed is the numbers of the criteria whose item names no commit, in order.
func (e Evidence) Unnamed() []int {
	var unnamed []int
	for _, n := range slices.Sorted(maps.Keys(e)) {
		if e[n].Commit == "" {
			unnamed = append(unnamed, n)
		}
	}
	return unnamed
}

// Naming is the items that name one of the commits marked true, as
// "<n> (on <sha>)", in order, or "" when there are none.
func (e Evidence) Naming(commits map[string]bool) string {
	var items []string
	for _, n := range slices.Sorted(maps.Keys(e)) {
		if commits[e[n].Commit] {
			items = append(items, fmt.Sprintf("%d (on %s)", n, e[n].Commit))
		}
	}
	return strings.Join(items, ", ")
}

// NotRun is the items, other than the user's checks, whose words say their
// check wasn't run, each as "<n> ('<the words>')", in order, or "" when there
// are none.
func (e Evidence) NotRun(userChecks map[int]bool) string {
	var items []string
	for _, n := range slices.Sorted(maps.Keys(e)) {
		if sign := notRunSign(e[n].Text); sign != "" && !userChecks[n] {
			items = append(items, fmt.Sprintf("%d ('%s')", n, sign))
		}
	}
	return strings.Join(items, ", ")
}

// notRunWords are the words with which evidence leaves its check undone, or
// to someone else: "Not done. To try: …", "Only the user can check this", "I
// can't run a real session", "Live check for Isaac". Tuned on every entry of
// the ledgers' merged tasks: none that ran its check uses them. They are broad
// on purpose, a capitalized word counting as a name: a false match refuses the
// hand-over and names the words, so the worker can reword what it ran, while a
// missed one would reach the user unchecked.
var notRunWords = regexp.MustCompile(`(?i)\b(` +
	`to try|not done|not run|(was|is)n['’]t run|no \w+ was possible|` +
	`(can['’]t|cannot|couldn['’]t|could not) (run|check|make (this|that|the) check)|` +
	`(couldn['’]t|could not) be (run|read|checked)|` +
	`(user|lead) check|check for ` + someone + `|` +
	`only ` + someone + ` can (run|check|make|try)|` +
	`for ` + someone + ` (only|to (try|check|run))` +
	`)\b`)

// someone is who a check can be left to: the user, the lead, "you" in a PR
// body, or someone named, which is any capitalized word.
const someone = `(the user|the lead|you|(?-i:[A-Z])\w*)`

// inlineCode is a code span, such as `go test ./...`.
var inlineCode = regexp.MustCompile("`[^`]*`")

// notRunSign is the first of the notRunWords in text's prose, or "". What's
// in fenced blocks and code spans is output and commands, not what the worker
// says about the check. The prose is read as single-spaced words, so a phrase
// wrapped onto an indented line still matches.
func notRunSign(text string) string {
	var prose []string
	for l, fenced := range markdownLines(text) {
		if !fenced {
			prose = append(prose, strings.Fields(inlineCode.ReplaceAllString(l, ""))...)
		}
	}
	return notRunWords.FindString(strings.Join(prose, " "))
}

// Evidence is the task's evidence: for criterion n, a "### n. …" entry under
// ## Evidence (evidenceEntries), whose heading names the commit it ran on.
func (t Task) Evidence() Evidence {
	e := Evidence{}
	for _, entry := range t.evidenceEntries() {
		if n, rest := itemNumber(strings.TrimPrefix(entry.heading, "### ")); n > 0 {
			e[n] = evidenceItem(rest, entry.body())
		}
	}
	return e
}

// PREvidence is the evidence in a PR's body: for criterion n, a top-level
// "n. …" item under its ## Evidence that names the commit it ran on, as
// templates/pr-body.md has them, and the lines under it, up to the next item.
func PREvidence(body string) Evidence {
	e := Evidence{}
	evidence := section(splitLines(strings.ReplaceAll(body, "\r", "")), evidenceHeading)
	for _, entry := range splitEntries(evidence, func(l string) bool { n, _ := itemNumber(l); return n > 0 }) {
		n, rest := itemNumber(entry.heading)
		e[n] = evidenceItem(rest, entry.body())
	}
	return e
}

// evidenceEntry is an entry of evidence: the line it starts on, such as
// "### 1. the criterion (on <sha>)", and the lines under it.
type evidenceEntry struct {
	heading string
	lines   []string
}

func (e evidenceEntry) body() string { return strings.Join(e.lines, "\n") }

// splitEntries splits text into entries, each from an unfenced line that starts
// one up to the next. A line inside a fenced block is output, never a start.
func splitEntries(text string, starts func(string) bool) []evidenceEntry {
	var entries []evidenceEntry
	for l, fenced := range markdownLines(text) {
		if starts(l) && !fenced {
			entries = append(entries, evidenceEntry{heading: strings.TrimRight(l, " \t")})
		} else if len(entries) > 0 {
			last := &entries[len(entries)-1]
			last.lines = append(last.lines, l)
		}
	}
	return entries
}

// evidenceEntries is each "### " entry under ## Evidence that has something
// under it, with the blank lines between its paragraphs kept.
func (t Task) evidenceEntries() []evidenceEntry {
	evidence := strings.Join(uncommented(sectionLines(t.lines(), evidenceHeading)), "\n")
	entries := splitEntries(evidence, func(l string) bool { return strings.HasPrefix(l, "### ") })
	for i, e := range entries {
		lines := trimBlankEnd(e.lines)
		for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
			lines = lines[1:]
		}
		entries[i].lines = lines
	}
	return slices.DeleteFunc(entries, func(e evidenceEntry) bool { return len(e.lines) == 0 })
}

// markdownLines yields each line of text, and whether it's inside a fenced
// block: after the line that opens one, up to and including the line that
// closes it. A fence may be indented, as one in a list item is.
func markdownLines(text string) iter.Seq2[string, bool] {
	return func(yield func(string, bool) bool) {
		fence := "" // the fence the line is inside, or "" outside one
		for _, l := range strings.Split(text, "\n") {
			inFence := fence != ""
			code := strings.TrimLeft(l, " \t")
			if !inFence {
				fence = fenceOpening(code)
			} else if strings.HasPrefix(code, fence) && strings.Trim(code, fence[:1]+" ") == "" {
				fence = ""
			}
			if !yield(l, inFence) {
				return
			}
		}
	}
}

// fenceOpening is the run of three or more backticks or tildes that opens a
// fenced block on line l, or "". A line of the same character at least as long
// closes it.
func fenceOpening(l string) string {
	for _, c := range "`~" {
		run := l[:len(l)-len(strings.TrimLeft(l, string(c)))]
		if len(run) >= 3 {
			return run
		}
	}
	return ""
}

const (
	// evidenceHeading heads the section where a task's worker shows that the
	// change works.
	evidenceHeading = "## Evidence"
	// securityReview heads the entry under ## Evidence that records a high-risk
	// task's security review: what it found and what the worker did about it.
	securityReview = "### Security review"
)

// SecurityReviewed: ## Evidence has a securityReview entry with something under
// it, which a high-risk task needs before its hand-over. The entry isn't
// numbered, so it's no criterion's evidence.
func (t Task) SecurityReviewed() bool {
	_, ok := t.securityReviewEntry()
	return ok
}

// securityReviewEntry is the last securityReview entry under ## Evidence with
// something under it, if there is one.
func (t Task) securityReviewEntry() (entry evidenceEntry, ok bool) {
	for _, e := range t.evidenceEntries() {
		if e.heading == securityReview {
			entry, ok = e, true
		}
	}
	return entry, ok
}

// AwaitsSecurityReview: the task is high risk and its security review isn't
// recorded yet.
func (t Task) AwaitsSecurityReview() bool { return t.Risk() == RiskHigh && !t.SecurityReviewed() }
