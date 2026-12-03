package main

// Format 10 of the ledger: crew hand-over decides from evidence records alone,
// so crew migrate records each task's evidence and security review from the
// prose under its ## Evidence, as hand-over read them there before. This is
// the only reader of that prose left.

import (
	"errors"
	"maps"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

// evidenceMoved counts what migrateEvidence recorded: criteria's evidence and
// security reviews, and the evidence entries it left as prose only because the
// commit they name isn't in the project's clone.
type evidenceMoved struct{ criteria, reviews, notInClone int }

func (m evidenceMoved) add(o evidenceMoved) evidenceMoved {
	return evidenceMoved{m.criteria + o.criteria, m.reviews + o.reviews, m.notInClone + o.notInClone}
}

// migrateEvidence records the task's evidence and security review as crew
// hand-over read them from the prose under ## Evidence, and never changes the
// task file.
//
// Each acceptance criterion's evidence is the last entry for it that has
// something under it (proseEvidence). It's recorded on the commit its heading
// names, in full as repo has it, with what follows that as what it shows, and
// as run unless notRunSign reads it as not run. An entry that names no commit
// stays prose only: hand-over refused it, as it refuses a criterion with no
// evidence. So does one whose commit repo doesn't have: hand-over couldn't
// check it either. A repo git can't read fails, so the project stays
// unmigrated until it's mended.
//
// The last ### Security review entry with something under it is the task's
// security review. It's dated at the task's first hand-over, or now for a task
// not handed over yet. A review written after a later raise to high risk gets a
// date from before it was written.
//
// A criterion or a security review that has a record already keeps it, so a
// second run, after one cut short, records nothing twice, and a record a
// worker made through crew stands over the prose.
func migrateEvidence(t Task, repo string) (evidenceMoved, error) {
	var moved evidenceMoved
	// proseEvidence reads a file it can't read as empty, so a task whose file
	// can't be read fails here rather than migrating as if it had no evidence.
	if _, err := t.read(); err != nil {
		return moved, err
	}
	records, err := t.readRecords()
	if err != nil {
		return moved, err
	}
	recorded := recordedEvidence(records)
	var added []Record
	add := func(p Payload, at time.Time) {
		r := newRecord("crew migrate", records)
		if !at.IsZero() {
			r.At = at
		}
		r.Payload = p
		records, added = append(records, r), append(added, r)
	}
	evidence := proseEvidence(t).Within(len(t.AcceptanceCriteria()))
	for _, n := range slices.Sorted(maps.Keys(evidence)) {
		item := evidence[n]
		if _, ok := recorded[n]; ok || item.Commit == "" {
			continue
		}
		commit, err := git(repo, "rev-parse", "--verify", "--quiet", item.Commit+"^{commit}")
		// With --verify --quiet, git exits 1, and says nothing, for a commit
		// repo doesn't have. It says why when it couldn't look: it exits 1
		// for an object store it can't read, too.
		exit, exited := errors.AsType[*exec.ExitError](err)
		switch {
		case exited && exit.ExitCode() == 1 && len(exit.Stderr) == 0:
			moved.notInClone++
			continue
		case exited:
			return moved, fail("can't look up %s in %s: %s", item.Commit, repo, strings.TrimSpace(string(exit.Stderr)))
		case err != nil:
			return moved, err
		}
		add(&CriterionEvidence{Criterion: n, Commit: commit, Ran: notRunSign(item.Text) == "", Shows: strings.TrimSpace(item.Text)}, time.Time{})
		moved.criteria++
	}
	_, reviewed := securityReviewRecord(records)
	if review, ok := proseSecurityReview(t); ok && !reviewed {
		// Zero for a task not handed over yet, which add dates now.
		handedOver := firstChangeIn(statusHistory(records), PROpen)
		add(&SecurityReview{Findings: strings.TrimSpace(review.body())}, handedOver)
		moved.reviews++
	}
	if len(added) == 0 {
		return moved, nil
	}
	return moved, t.AddRecords(added...)
}

// proseEvidence is the evidence typed under the task's ## Evidence: for
// criterion n, a "### n. …" entry (proseEntries), whose heading names the
// commit it ran on.
func proseEvidence(t Task) Evidence {
	e := Evidence{}
	for _, entry := range proseEntries(t) {
		if n, rest := itemNumber(strings.TrimPrefix(entry.heading, "### ")); n > 0 {
			e[n] = evidenceItem(rest, entry.body())
		}
	}
	return e
}

// proseSecurityReview is the last securityReview entry typed under the task's
// ## Evidence with something under it, if there is one.
func proseSecurityReview(t Task) (entry evidenceEntry, ok bool) {
	for _, e := range proseEntries(t) {
		if e.heading == securityReview {
			entry, ok = e, true
		}
	}
	return entry, ok
}

// proseEntries is each "### " entry under the task's ## Evidence that has
// something under it.
func proseEntries(t Task) []evidenceEntry {
	entries := splitEntries(t.Section(evidenceHeading), func(l string) bool { return strings.HasPrefix(l, "### ") })
	return slices.DeleteFunc(entries, func(e evidenceEntry) bool { return len(e.lines) == 0 })
}

// notRunWords are the words with which evidence left its check undone, or to
// someone else: "Not done. To try: …", "Only the user can check this", "I
// can't run a real session", "Live check for Isaac". Tuned on every entry of
// the ledgers' merged tasks: none that ran its check uses them. They are broad
// on purpose, a capitalized word counting as a name: an entry they match is
// recorded as not run, which hand-over refuses unless it's a user check, so
// the worker records what it ran, while a missed one would be recorded as run
// and reach the user unchecked.
var notRunWords = regexp.MustCompile(`(?i)\b(` +
	`to try|not done|not run|(was|is)n['’]t run|no \w+ was possible|` +
	`(can['’]t|cannot|couldn['’]t|could not) (run|check|make (this|that|the) check)|` +
	`(couldn['’]t|could not) be (run|read|checked)|` +
	`(user|lead) check|check for ` + someone + `|` +
	`only ` + someone + ` can (run|check|make|try)|` +
	`for ` + someone + ` (only|to (try|check|run))` +
	`)\b`)

// someone is who a check can be left to: the user, the lead, "you", or
// someone named, which is any capitalized word.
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
