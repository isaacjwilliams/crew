package main

// A task's acceptance criteria, and the evidence for them by criterion: the
// commit each names, which crew hand-over checks against the branch. The
// evidence recorded through crew is read in record_evidence.go, and the
// prose a task's ## Evidence held before records only by crew migrate
// (migrate_evidence.go).

import (
	"fmt"
	"iter"
	"maps"
	"regexp"
	"strconv"
	"strings"
)

// AcceptanceCriteria is the first line of each of the task's criteria.
func (t Task) AcceptanceCriteria() []string {
	criteria := t.CriteriaInFull()
	for i, c := range criteria {
		criteria[i], _, _ = strings.Cut(c, "\n")
	}
	return criteria
}

// CriteriaInFull is each of the task's criteria: the top-level "- " items under
// ## Acceptance criteria, in order, each with the lines that continue it. Nested
// items are among those lines: they aren't criteria of their own.
func (t Task) CriteriaInFull() []string {
	var criteria []string
	for _, l := range strings.Split(t.Section("## Acceptance criteria"), "\n") {
		if item, ok := strings.CutPrefix(l, "- "); ok {
			criteria = append(criteria, item)
		} else if last := len(criteria) - 1; last >= 0 {
			criteria[last] += "\n" + l
		}
	}
	for i, c := range criteria {
		criteria[i] = strings.TrimRight(c, "\n")
	}
	return criteria
}

// Evidence is what one place shows for each acceptance criterion, by its
// number: the evidence recorded through crew, or the prose under a task's
// ## Evidence that crew migrate reads.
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

// Naming is the items of criteria, as "<n> (on <sha>)", or "" when there are
// none. Records hold the full SHA, so it's cut to 12 characters, as crew show
// prints it.
func (e Evidence) Naming(criteria []int) string {
	var items []string
	for _, n := range criteria {
		items = append(items, fmt.Sprintf("%d (on %s)", n, cut(e[n].Commit, 12)))
	}
	return strings.Join(items, ", ")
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

// markdownLines yields each line of text, and whether it's inside a fenced
// block: after the line that opens one, up to and including the line that
// closes it. A fence may be indented, as one in a list item is, and a line may
// end in CRLF.
func markdownLines(text string) iter.Seq2[string, bool] {
	return func(yield func(string, bool) bool) {
		fence := "" // the fence the line is inside, or "" outside one
		for _, l := range strings.Split(text, "\n") {
			inFence := fence != ""
			code := strings.TrimLeft(strings.TrimSuffix(l, "\r"), " \t")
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

// endsInFence says whether text leaves a fenced block open, so whatever follows it
// is in the block too.
func endsInFence(text string) (open bool) {
	for _, open = range markdownLines(text + "\n") {
	}
	return open
}

// hasHeading says whether text has heading on a line of its own, outside a fenced
// block.
func hasHeading(text, heading string) bool {
	for l, fenced := range markdownLines(text) {
		if !fenced && isHeading(l, heading) {
			return true
		}
	}
	return false
}

// isHeading says whether l is heading, whatever space ends the line.
func isHeading(l, heading string) bool { return strings.TrimRight(l, " \t\r") == heading }

// fenceOpening is the run of three or more backticks or tildes that opens a
// fenced block on line l, or "". A line of the same character at least as long
// closes it. Backticks with more after them on the line are a code span's.
func fenceOpening(l string) string {
	for _, c := range "`~" {
		run := l[:len(l)-len(strings.TrimLeft(l, string(c)))]
		if len(run) >= 3 && !(c == '`' && strings.Contains(l[len(run):], "`")) {
			return run
		}
	}
	return ""
}

const (
	// evidenceHeading heads the section that shows a task's change works: in
	// crew show, which prints its records there, and at the end of its PR body,
	// where crew hand-over writes them.
	evidenceHeading = "## Evidence"
	// securityReview heads the entry under ## Evidence where crew show prints a
	// high-risk task's security review: what it found and what the worker did
	// about it.
	securityReview = "### Security review"
)
