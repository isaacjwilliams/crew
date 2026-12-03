package main

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

func init() {
	addCommand("migrate", cmdMigrate)
	addHelp(helpEntry{
		section: helpSetup,
		order:   30,
		usage:   `crew migrate`,
		text: `Bring each project's ledger to this crew's format,
moving what crew reads from task files (questions,
decisions, user checks, …) into records, and
dismissing the spikes already done; crew upgrade
runs it`,
	})
}

// crew migrate brings each project's ledger to the format this crew reads
// (ledgerFormat), once, after an upgrade that changes it. Until then crew
// refuses to decide from the project's records.
//
// Format 1 moves still-to-learn items from checkboxes in the task file into
// records: each item becomes a to_learn record and, once ticked, a learned
// record with its answer. The section keeps any line that wasn't part of an
// item, under the template's comment.
//
// Format 2 moves memory suggestions from checkboxes in memory-suggestions.md
// into records: each becomes a suggested record and, once ticked, a kept or
// declined record. The file keeps any line that wasn't a suggestion, under the
// head crew remember writes.
//
// Format 3 records each spike's conclusion, as crew read it from the spike's
// report before, in a concluded record. It leaves the report as it is.
//
// Format 4 opens a question record for each item under Open questions, as
// crew counted them before, and ties the item to it with its marker
// (migrateQuestions).
//
// Format 5 records each task's status history from its Log, a status record
// for each change of status, at its line's time. It leaves the Log as it is.
//
// Format 6 moves the items under a task's Decisions into decided records, and
// its user checks into user_check records: the criteria its brief started
// "User check:", and those a decision of the user's named (migrateDecisions).
//
// Format 7 dismisses each spike that's done already, so crew status, which
// now keeps a done spike until a lead dismisses it, doesn't bring back the
// ones read before (migrateDoneSpike).
//
// Format 8 records each task's nudges and followups from its Log, a record
// for each, at its line's time (migrateNudges). It leaves the Log as it is.
//
// Format 9 records the automated reviews, findings, outcomes and the user's
// decisions on findings that a task's ## Automated reviews holds only as
// text (migrateReviews). It leaves the text as it is.
//
// Format 10 records each task's evidence and security review from the prose
// under its ## Evidence, as crew hand-over reads them there (migrateEvidence).
// It leaves the prose as it is.
func cmdMigrate(c *Crew, args []string) error {
	if len(args) != 0 {
		return usage("crew migrate")
	}
	if err := c.lock(); err != nil {
		return err
	}
	// Committed however the run ends, so what it moved before a project stopped
	// it, or before an earlier run was cut short, isn't left out of the ledger.
	// crew upgrade, which runs it, needs a clean home to run again. Each write
	// leaves its file whole, so a second run carries on from where this one
	// stopped.
	defer c.commit("migrate the ledger to format " + fmt.Sprint(ledgerFormat))
	template, err := Task{Doc{c.path("templates", "task.md")}}.read()
	if err != nil {
		return err
	}
	learnComment, decisionsComment := sectionLines(template, learnHeading), sectionLines(template, decisionsHeading)
	migrated := 0
	for _, p := range c.projects("") {
		pdir := c.path("projects", p)
		have, err := projectLedgerFormat(pdir)
		if err != nil {
			return fail("%v", err)
		}
		if have > ledgerFormat {
			return fail("%v", checkLedgerFormat(pdir))
		}
		if have == ledgerFormat {
			continue
		}
		if have < 1 {
			items := 0
			for _, t := range c.tasks(p) {
				n, err := migrateStillToLearn(t, learnComment)
				if err != nil {
					return fail("%s: %v", t.ID(), err)
				}
				items += n
			}
			fmt.Printf("%s: moved %d item(s) still to learn into records\n", p, items)
		}
		if have < 2 {
			n, err := migrateMemorySuggestions(c.suggestionsDoc(p), p)
			if err != nil {
				return fail("%s: %v", p, err)
			}
			fmt.Printf("%s: moved %d memory suggestion(s) into records\n", p, n)
		}
		if have < 3 {
			conclusions := 0
			for _, t := range c.tasks(p) {
				moved, err := migrateSpikeConclusion(t)
				if err != nil {
					return fail("%s: %v", t.ID(), err)
				}
				if moved {
					conclusions++
				}
			}
			fmt.Printf("%s: recorded %d spike conclusion(s) from their reports\n", p, conclusions)
		}
		if have < 4 {
			now := time.Now().Truncate(time.Second)
			questions := 0
			for _, t := range c.tasks(p) {
				n, err := migrateQuestions(t, now)
				if err != nil {
					return fail("%s: %v", t.ID(), err)
				}
				questions += n
			}
			fmt.Printf("%s: moved %d question(s) into records\n", p, questions)
		}
		if have < 5 {
			histories := 0
			for _, t := range c.tasks(p) {
				recorded, err := migrateStatusHistory(t)
				if err != nil {
					return fail("%s: %v", t.ID(), err)
				}
				if recorded {
					histories++
				}
			}
			fmt.Printf("%s: recorded the status history of %d task(s) from their Logs\n", p, histories)
		}
		if have < 6 {
			decisions, checks := 0, 0
			for _, t := range c.tasks(p) {
				d, u, err := migrateDecisions(t, decisionsComment)
				if err != nil {
					return fail("%s: %v", t.ID(), err)
				}
				decisions, checks = decisions+d, checks+u
			}
			fmt.Printf("%s: moved %d decision(s) and %d user check(s) into records\n", p, decisions, checks)
		}
		if have < 7 {
			spikes := 0
			for _, t := range c.tasks(p) {
				dismissed, err := migrateDoneSpike(t)
				if err != nil {
					return fail("%s: %v", t.ID(), err)
				}
				if dismissed {
					spikes++
				}
			}
			fmt.Printf("%s: dismissed %d spike(s) done already\n", p, spikes)
		}
		if have < 8 {
			histories := 0
			for _, t := range c.tasks(p) {
				recorded, err := migrateNudges(t)
				if err != nil {
					return fail("%s: %v", t.ID(), err)
				}
				if recorded {
					histories++
				}
			}
			fmt.Printf("%s: recorded the nudges and followups of %d task(s) from their Logs\n", p, histories)
		}
		if have < 9 {
			now := time.Now().Truncate(time.Second)
			var reviews, findings, outcomes, decisions int
			for _, t := range c.tasks(p) {
				added, err := migrateReviews(t, now)
				if err != nil {
					return fail("%s: %v", t.ID(), err)
				}
				for _, r := range added {
					switch {
					case r.AutomatedReview() != nil:
						reviews++
					case r.Finding() != nil:
						findings++
					case r.Outcome() != nil:
						outcomes++
					case r.UserDecided() != nil:
						decisions++
					}
				}
			}
			fmt.Printf("%s: recorded %d automated review(s), %d finding(s), %d outcome(s) and %d decision(s) of the user's from the task files\n",
				p, reviews, findings, outcomes, decisions)
		}
		if have < 10 {
			// The evidence is recorded on the commits the clone has, so with no
			// clone, or one git can't read, the project stays unmigrated until
			// it has one that git can.
			project, err := c.loadProject(p)
			if err != nil {
				return err
			}
			if err := checkClone(project.Repo()); err != nil {
				return fail("%s: %v", p, err)
			}
			var moved evidenceMoved
			for _, t := range c.tasks(p) {
				m, err := migrateEvidence(t, project.Repo())
				if err != nil {
					return fail("%s: %v", t.ID(), err)
				}
				moved = moved.add(m)
			}
			fmt.Printf("%s: recorded the evidence of %d criterion(s) and %d security review(s) from ## Evidence\n", p, moved.criteria, moved.reviews)
			if moved.notInClone > 0 {
				fmt.Printf("%s: left %d evidence entries as prose only: the commits they name aren't in %s\n", p, moved.notInClone, project.Repo())
			}
		}
		if err := writeLedgerFormat(pdir); err != nil {
			return err
		}
		migrated++
	}
	if migrated == 0 {
		fmt.Println("Every project's ledger is already migrated.")
	}
	return nil
}

// migrateStillToLearn moves the checkboxes under the task's Still to learn into
// records, and gives the section the template's comment, keeping any line that
// wasn't part of an item. It says how many items it moved.
//
// It writes the task's records in one go, and only then changes its file. A run
// stopped in between leaves both, so a task that has records crew migrate wrote
// has had its items moved already, and a second run only changes its file.
func migrateStillToLearn(t Task, comment []string) (int, error) {
	ls, err := t.read()
	if err != nil || !slices.Contains(ls, learnHeading) {
		return 0, err
	}
	items, rest := checkboxes(sectionLines(ls, learnHeading))
	var records []Record
	if len(items) > 0 {
		if records, err = t.readRecords(); err != nil {
			return 0, err
		}
	}
	if slices.ContainsFunc(records, func(r Record) bool { return r.By == "crew migrate" }) {
		items = nil
	}
	var moved []Record
	for _, i := range items {
		r := newRecord("crew migrate", records)
		r.Payload = &ToLearn{Text: i.text}
		records, moved = append(records, r), append(moved, r)
		if !i.ticked {
			continue
		}
		a := newRecord("crew migrate", records)
		a.Payload = &Learned{Item: r.ID, Answer: i.answer}
		records, moved = append(records, a), append(moved, a)
	}
	if len(moved) > 0 {
		if err := t.AddRecords(moved...); err != nil {
			return 0, err
		}
	}
	body := trimBlankEnd(comment)
	if len(rest) > 0 {
		body = slices.Concat(body, []string{""}, rest)
	}
	return len(items), t.ReplaceSection(learnHeading, strings.Join(body, "\n"))
}

// A checkbox is a still-to-learn item as a task file kept it before records.
type checkbox struct {
	text, answer string
	ticked       bool
}

// noAnswer settles a ticked item that had no answer written down.
const noAnswer = "Ticked in the task file, with no answer written."

// checkboxes splits a Still to learn section, as task files kept it before
// records, into its items and the lines that weren't part of one, without
// their comments. An item is a "- [ ]" or "- [x]" line. A ticked item's answer
// is the lines indented under it or, with none, what follows its first "? ":
// the lead wrote some answers on the item's own line, "Does it page? Yes: …".
// An open item has no answer, so any lines under it are kept.
func checkboxes(section []string) (items []checkbox, rest []string) {
	plain := uncommented(section)
	for i := 0; i < len(plain); i++ {
		line := strings.TrimRight(plain[i], " \t")
		text, ok := checklistItem(line)
		if !ok || strings.TrimSpace(text) == "" {
			if strings.TrimSpace(line) != "" {
				rest = append(rest, line)
			}
			continue
		}
		item := checkbox{text: strings.TrimSpace(text), ticked: !strings.HasPrefix(line, "- [ ]")}
		if !item.ticked {
			items = append(items, item)
			continue
		}
		var under []string
		for i+1 < len(plain) && (strings.TrimSpace(plain[i+1]) == "" || strings.HasPrefix(plain[i+1], " ") || strings.HasPrefix(plain[i+1], "\t")) {
			i++
			under = append(under, strings.TrimRight(plain[i], " \t"))
		}
		item.answer = answerFrom(trimBlankEnd(under))
		if item.answer == "" {
			question, answer, ok := strings.Cut(item.text, "? ")
			if ok {
				item.text, item.answer = question+"?", strings.TrimSpace(answer)
			} else {
				item.answer = noAnswer
			}
		}
		items = append(items, item)
	}
	return items, rest
}

// answerFrom is the answer the lines under a ticked item give: the lines
// without the indent they share, and a lone list item without its "- ".
func answerFrom(under []string) string {
	out := dedent(under)
	if len(out) == 1 {
		return strings.TrimPrefix(out[0], "- ")
	}
	return strings.Join(out, "\n")
}

// dedent is lines without the indent they share.
func dedent(lines []string) []string {
	indent := -1
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if n := len(l) - len(strings.TrimLeft(l, " \t")); indent < 0 || n < indent {
			indent = n
		}
	}
	var out []string
	for _, l := range lines {
		if len(l) >= indent && indent >= 0 {
			l = l[indent:]
		}
		out = append(out, l)
	}
	return out
}

// migrateMemorySuggestions moves the suggestions in a project's
// memory-suggestions.md into records, and gives the file the head crew remember
// writes, keeping any line that wasn't a suggestion. It says how many it moved.
//
// Like migrateStillToLearn, it writes the records in one go before it changes
// the file, so a run stopped in between is safe to run again: when crew migrate
// has written records already, it only rewrites the file.
func migrateMemorySuggestions(d Doc, project string) (int, error) {
	ls, err := d.read()
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	// Every checkbox line is a suggestion, as crew counted them before records,
	// read as it stands: crew remember wrote its text as given, "<!--" and all.
	var found []oldSuggestion
	others := slices.Clone(ls) // the file with its suggestions blanked out
	for i, l := range ls {
		l = strings.TrimRight(l, " \t")
		if _, ok := checklistItem(l); !ok {
			continue
		}
		o, err := readOldSuggestion(l)
		if err != nil {
			return 0, fmt.Errorf("%s:%d: %v", suggestionsFile, i+1, err)
		}
		found, others[i] = append(found, o), ""
	}
	// The other lines are kept, except the heading and comments. A comment is
	// looked for without the suggestions, so one's "<!--" can't hide a line.
	var rest []string
	for i, l := range uncommented(others) {
		if t := strings.TrimSpace(l); t != "" && t != "# Memory suggestions: "+project {
			rest = append(rest, ls[i])
		}
	}
	records, err := d.readRecords()
	if err != nil {
		return 0, err
	}
	if slices.ContainsFunc(records, func(r Record) bool { return r.By == "crew migrate" }) {
		found = nil
	}
	var moved []Record
	for _, o := range found {
		r := newRecord("crew migrate", records)
		r.At, r.Payload = o.made, &o.Suggested
		records, moved = append(records, r), append(moved, r)
		if !o.kept && o.declined == "" {
			continue
		}
		settled := newRecord("crew migrate", records)
		if o.kept {
			settled.Payload = &Kept{Suggestion: r.ID}
		} else {
			settled.Payload = &Declined{Suggestion: r.ID, Reason: o.declined}
		}
		records, moved = append(records, settled), append(moved, settled)
	}
	if len(moved) > 0 {
		if err := d.AddRecords(moved...); err != nil {
			return 0, err
		}
	}
	body := suggestionsHead(project)
	if len(rest) > 0 {
		body += "\n" + strings.Join(rest, "\n") + "\n"
	}
	return len(found), replaceFile(d.Path, []byte(body))
}

// An oldSuggestion is a suggestion as memory-suggestions.md kept it before
// records: "- [ ] **<fact>** <why>. (<source>, <date>)", as crew remember wrote
// it, which the lead ticked "- [x]" with " → kept" or " → declined: <reason>"
// after it.
type oldSuggestion struct {
	Suggested
	made     time.Time // the date on the line
	kept     bool
	declined string // the reason, for one declined
}

var oldSuggestionLine = regexp.MustCompile(`^- \[([ xX])\] \*\*(.+?)\*\* (.+?)\. \(([^(),]+), (\d{4}-\d{2}-\d{2})\)(?: → (?:(kept)|declined: (.+)))?$`)

// readOldSuggestion reads a suggestion's line from before records.
func readOldSuggestion(line string) (oldSuggestion, error) {
	m := oldSuggestionLine.FindStringSubmatch(line)
	if m == nil {
		return oldSuggestion{}, fmt.Errorf("not a suggestion crew can read: %s", line)
	}
	o := oldSuggestion{Suggested: Suggested{Fact: m[2], Why: m[3], Source: m[4]}, kept: m[6] != "", declined: m[7]}
	if ticked := m[1] != " "; ticked != (o.kept || o.declined != "") {
		return o, fmt.Errorf("a ticked suggestion, and only a ticked one, ends \"→ kept\" or \"→ declined: <reason>\": %s", line)
	}
	var err error
	if o.made, err = time.ParseInLocation("2006-01-02", m[5], time.Local); err != nil {
		return o, fmt.Errorf("%v: %s", err, line)
	}
	return o, nil
}

// migrateSpikeConclusion records a spike's conclusion as crew read it before
// records (reportConclusion), and says whether it did. It leaves a spike that
// has a conclusion recorded already, by a run cut short or by crew conclude, and
// never changes the task file.
func migrateSpikeConclusion(t Task) (bool, error) {
	if t.Kind() != KindSpike {
		return false, nil
	}
	conclusion := reportConclusion(t)
	if conclusion == "" {
		return false, nil
	}
	records, err := t.readRecords()
	if err != nil {
		return false, err
	}
	if _, ok := newest(records, concluded); ok {
		return false, nil
	}
	r := newRecord("crew migrate", records)
	r.Payload = &Concluded{Conclusion: conclusion}
	return true, t.AddRecords(r)
}

// migrateDoneSpike dismisses a spike that was done before crew kept done spikes
// in status, as crew dismiss would, and says whether it did. It leaves a spike
// that was dismissed already, by a run cut short, and never changes the task
// file.
func migrateDoneSpike(t Task) (bool, error) {
	if t.Kind() != KindSpike || t.Status() != Done {
		return false, nil
	}
	records, err := t.readRecords()
	if err != nil {
		return false, err
	}
	if _, ok := dismissal(records); ok {
		return false, nil
	}
	r := newRecord("crew migrate", records)
	r.Payload = &Dismissed{}
	return true, t.AddRecords(r)
}

// migrateNudges records the task's nudges and followups from its Log
// (nudgeInLog), and says whether it recorded any.
//
// Each record goes where its line is among the changes of status. The Log's
// n-th change of status (statusHistoryInLog) is the n-th status record:
// format 5 made those records from the same lines, and since then SetStatus
// writes a record and a line for each change. A line's own time could put
// its record on the wrong side of one: it has only the minute, and no time
// zone, while a status record has its second, in the zone it was made in.
// Between two changes, the records keep their lines' order: a clock set back
// between two lines mustn't swap them.
//
// It writes them all in one go, so a task with a nudged or followed_up record
// has them already, and a second run leaves it as it is: until the migration
// ends, crew nudge and crew followup refuse to write one.
func migrateNudges(t Task) (bool, error) {
	ls, err := t.read()
	if err != nil {
		return false, err
	}
	records, err := t.readRecords()
	if err != nil || slices.ContainsFunc(records, func(r Record) bool { return r.Nudged() != nil || r.FollowedUp() != nil }) {
		return false, err
	}
	statuses := statusHistory(records)
	log := logEntries(ls)
	var added []Record
	var last time.Time // where the record before this one went
	for i, e := range log {
		p := nudgeInLog(e.msg)
		if p == nil {
			continue
		}
		r := newRecord("crew migrate", records)
		// A followup's line may give a change of status of its own, made by
		// the time the line was written.
		at := afterStatuses(e.at, statuses, len(statusHistoryInLog(log[:i+1])))
		if at.Before(last) {
			at = last
		}
		r.At, r.Payload, last = at, p, at
		records, added = append(records, r), append(added, r)
	}
	if len(added) == 0 {
		return false, nil
	}
	return true, t.AddRecords(added...)
}

// evidenceMoved counts what migrateEvidence recorded: criteria's evidence and
// security reviews, and the evidence entries it left as prose only because the
// commit they name isn't in the project's clone.
type evidenceMoved struct{ criteria, reviews, notInClone int }

func (m evidenceMoved) add(o evidenceMoved) evidenceMoved {
	return evidenceMoved{m.criteria + o.criteria, m.reviews + o.reviews, m.notInClone + o.notInClone}
}

// checkClone fails unless repo is the top of a git work tree that git can
// read, so that migrateEvidence looks for commits in the clone itself. git
// looks for a repository from repo upwards, so a clone that has lost its .git
// inside another work tree would be read as that one.
func checkClone(repo string) error {
	top, err := git(repo, "rev-parse", "--show-toplevel")
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return fail("%s isn't a git clone that git can read: %s", repo, strings.TrimSpace(string(exit.Stderr)))
	}
	if err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(repo)
	if err != nil {
		return err
	}
	if top != real {
		return fail("%s isn't a git clone: git takes it as part of %s", repo, top)
	}
	return nil
}

// migrateEvidence records the task's evidence and security review as crew
// hand-over reads them from the prose under ## Evidence, and never changes the
// task file.
//
// Each acceptance criterion's evidence is the last entry for it that has
// something under it (Task.Evidence). It's recorded on the commit its heading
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
	// Task.Evidence reads a file it can't read as empty, so a task whose file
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
	evidence := t.Evidence().Within(len(t.AcceptanceCriteria()))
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
	if review, ok := t.securityReviewEntry(); ok && !reviewed {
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

// afterStatuses is the time at, moved if need be so that it sorts after the
// first n status records and before the rest. When the n-th and the next were
// made in the same second, nothing sorts between them, and it goes after both.
func afterStatuses(at time.Time, statuses []Record, n int) time.Time {
	n = min(n, len(statuses))
	if n < len(statuses) && !at.Before(statuses[n].At) {
		at = statuses[n].At.Add(-time.Second)
	}
	if n > 0 && at.Before(statuses[n-1].At) {
		at = statuses[n-1].At
	}
	return at
}

// nudgeInLog is the record of a nudge or a followup that a Log line written
// before crew recorded them gives, as crew read the line then, or nil for any
// other line.
func nudgeInLog(msg string) Payload {
	if head, ok := strings.CutPrefix(msg, nudgedAt); ok {
		return &Nudged{Head: head, Resumed: true}
	}
	if head, ok := strings.CutPrefix(msg, nudgeStalledAgain); ok {
		return &Nudged{Head: strings.TrimSuffix(head, nudgeForLead)}
	}
	if strings.HasPrefix(msg, nudgeWorktreeMissing) {
		return &Nudged{}
	}
	if strings.HasPrefix(msg, "followup (") {
		return &FollowedUp{}
	}
	return nil
}

// reportConclusion is a spike's conclusion as crew read it before records: the
// first line of its ## Report, after "Answer:", or nothing when the report
// doesn't start with one.
func reportConclusion(t Task) string {
	first, _, _ := strings.Cut(t.Section("## Report"), "\n")
	conclusion, ok := strings.CutPrefix(first, "Answer:")
	if !ok {
		return ""
	}
	return strings.TrimSpace(conclusion)
}

// migrateStatusHistory records the task's status history from its Log
// (statusHistoryInLog): a status record for each change, at the time its line
// gives. It says whether it recorded any.
//
// It writes them all in one go, so a task with a status record has its
// history already, and a second run leaves it as it is.
func migrateStatusHistory(t Task) (bool, error) {
	ls, err := t.read()
	if err != nil {
		return false, err
	}
	changes := statusHistoryInLog(logEntries(ls))
	if len(changes) == 0 {
		return false, nil
	}
	// Records would refuse: the project's ledger-format is older until the
	// migration ends.
	records, err := t.readRecords()
	if err != nil || slices.ContainsFunc(records, func(r Record) bool { return r.StatusChanged() != nil }) {
		return false, err
	}
	var history []Record
	for _, e := range changes {
		s, _ := e.status()
		r := newRecord("crew migrate", records)
		r.At, r.Payload = e.at, &StatusChanged{To: s}
		records, history = append(records, r), append(history, r)
	}
	return true, t.AddRecords(history...)
}

// statusHistoryInLog is each change of status the Log gives, as status lines.
// Before v0.20.0, crew dispatch, crew followup and crew sync changed a status
// without writing a status line, so each of their own lines gives the status
// its command set (setByCommand). Since then each writes a status line just
// before its own, so the change is made by the time its own line is read. A
// status the same as the one before it isn't a change.
func statusHistoryInLog(log []logEntry) []logEntry {
	var changes []logEntry
	var status Status    // the task's status before the entry
	roundUnsent := false // a review round recorded since the last followup
	for _, e := range log {
		to, ok := e.status()
		if !ok {
			to = setByCommand(e, status, roundUnsent)
		}
		if to != "" && to != status {
			changes = append(changes, logEntry{at: e.at, msg: statusLogged + string(to)})
			status = to
		}
		switch {
		case strings.HasPrefix(e.msg, "review round "):
			roundUnsent = true
		case strings.HasPrefix(e.msg, "followup ("):
			roundUnsent = false
		}
	}
	return changes
}

// status is the status the entry changed the task to, when SetStatus wrote it.
// A message that only starts like one, with no status after it, isn't one.
// Only the migration reads it: crew decides from status records.
func (e logEntry) status() (Status, bool) {
	s, ok := strings.CutPrefix(e.msg, statusLogged)
	return Status(s), ok && slices.Contains(taskStatuses, Status(s))
}

// setByCommand is the status set by the command that wrote e, or "" when e
// isn't a line of dispatch, followup or sync or the command left the status
// as it was. A followup sends any review round not yet sent, which moves the
// task to addressing-feedback; otherwise its note hands a task that waits on
// you back to the worker.
func setByCommand(e logEntry, status Status, roundUnsent bool) Status {
	switch {
	case strings.HasPrefix(e.msg, "dispatched"):
		return Working
	case e.msg == "PR merged":
		return Merged
	case !strings.HasPrefix(e.msg, "followup ("):
		return ""
	case roundUnsent:
		return AddressingFeedback
	case strings.Contains(e.msg, " — note: ") && !status.WorkersTurn():
		return Working
	}
	return ""
}

// migrateQuestions gives the task's questions records, as crew read them from
// the task file before it kept them, and says how many questions it opened
// for items. Each item gets its question's marker, written with
// questions_routed. It writes the file first and the records after, so if a
// run stops in between, the next one opens a question for each marker that
// names no record, with the marker's ID.
func migrateQuestions(t Task, now time.Time) (int, error) {
	ls, err := t.read()
	if err != nil {
		return 0, err
	}
	records, err := t.readRecords()
	if err != nil {
		return 0, err
	}
	questions := items(records, kindQuestion)
	olds := oldQuestions(ls)
	log := t.LogEntries()
	m := newQuestionMigration(now, records, olds)
	opened := m.openItems(t, log, olds, questions)
	m.settleRemoved(questions, olds)
	m.handOn(log, questions)
	marked := m.keepRouted(t, ls, withMarkers(ls, olds))
	if err := t.writeLines(marked); err != nil {
		return 0, err
	}
	if len(m.moved) == 0 {
		return 0, nil
	}
	return opened, t.AddRecords(m.moved...)
}

// A questionMigration is the records crew migrate builds for one task's
// questions, at the time now unless a record says when.
type questionMigration struct {
	now      time.Time
	records  []Record // the task's records, and those built so far
	moved    []Record // the records built so far
	reserved []Record // one for each ID a marker gives, so no new record takes it
	logOnly  []string // the questions opened for a "For the user:" line with none to hand on
}

func newQuestionMigration(now time.Time, records []Record, olds []oldQuestion) *questionMigration {
	m := &questionMigration{now: now, records: records}
	for _, o := range olds {
		if o.id != "" {
			m.reserved = append(m.reserved, Record{ID: o.id})
		}
	}
	return m
}

// next is a new record, at the time at.
func (m *questionMigration) next(at time.Time) Record {
	r := newRecord("crew migrate", slices.Concat(m.records, m.reserved))
	r.At = at
	return r
}

// add keeps a record built, and gives its ID.
func (m *questionMigration) add(r Record) string {
	m.records, m.moved = append(m.records, r), append(m.moved, r)
	return r.ID
}

// built says whether the record id is one the migration built.
func (m *questionMigration) built(id string) bool {
	return slices.ContainsFunc(m.moved, func(r Record) bool { return r.ID == id })
}

func (m *questionMigration) settle(id, why string) {
	r := m.next(m.now)
	r.Payload = &Answered{Question: id, Text: why}
	m.add(r)
}

// openItems opens a question, of the kind its words say, for each item under
// Open questions that has none, and sets the item's id to its ID, or to the
// ID its marker gives when it has one. A ticked item's
// question is settled. It says how many it opened.
//
// A question crew put to the user is opened at the time of the Log line crew
// wrote with it. One the Log tells of whose item is gone is opened too, and
// settled as removed, so its wait still counts.
func (m *questionMigration) openItems(t Task, log []logEntry, olds []oldQuestion, questions []Item) int {
	asks := userAsks(log, questions)
	opened := 0
	for i, o := range olds {
		if j := slices.IndexFunc(questions, func(q Item) bool { return q.ID == o.id }); j >= 0 {
			if o.ticked && questions[j].Open() {
				m.settle(o.id, itemTicked)
			}
			continue
		}
		q := oldQuestionAsked(t, o.text)
		r := m.next(m.now)
		if k := slices.IndexFunc(asks, func(a userAsk) bool { return a.q.Kind == q.Kind && a.q.Head == q.Head }); k >= 0 {
			r.At = asks[k].at
			asks = slices.Delete(asks, k, k+1)
		}
		r.Payload = q
		if o.id != "" {
			r.ID = o.id
		}
		olds[i].id = m.add(r)
		opened++
		if o.ticked {
			m.settle(r.ID, itemTicked)
		}
	}
	for _, a := range asks {
		r := m.next(a.at)
		r.Payload = &a.q
		m.settle(m.add(r), itemRemoved)
	}
	return opened
}

// settleRemoved settles each open question whose item was removed by hand.
func (m *questionMigration) settleRemoved(questions []Item, olds []oldQuestion) {
	for _, q := range questions {
		if q.Open() && !slices.ContainsFunc(olds, func(o oldQuestion) bool { return o.id == q.ID }) {
			m.settle(q.ID, itemRemoved)
		}
	}
}

// handOn hands a question on to the user for each "For the user:" Log line
// that crew hand-on didn't write, at the line's time.
func (m *questionMigration) handOn(log []logEntry, questions []Item) {
	for _, h := range unrecordedHandOns(log, questions) {
		id := m.handOnTarget(h.at)
		// A lead's note for the user, with no question it could be about, put
		// something to them all the same: it gets a question of its own, put
		// to the goal lead in the note's words, and settled once it's handed
		// on, since no item under Open questions waits on it.
		own := id == ""
		if own {
			r := m.next(h.at)
			r.Payload = &Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: h.why}
			id = m.add(r)
			m.logOnly = append(m.logOnly, id)
		}
		r := m.next(h.at)
		r.Payload = &HandedOn{Question: id, Why: h.why}
		m.add(r)
		if own {
			m.settle(id, putInTheLogOnly)
		}
	}
}

// keepRouted keeps questions_routed saying what it said before the markers.
// It's a checksum of the items crew goal followup last sent the goal lead,
// and the markers change their words. When it matched the items, it's
// rewritten to match the marked ones, and each question it covered is
// recorded as sent. When it didn't match, it's left alone, so they're still
// sent.
func (m *questionMigration) keepRouted(t Task, ls, marked []string) []string {
	before, after := workerQuestions(ls), workerQuestions(marked)
	if before.text == "" || before.sum() != t.Get("questions_routed") {
		return marked
	}
	for _, r := range routedRecords("crew migrate", m.records, after.ids) {
		r.At = m.now
		m.add(r)
	}
	return setKey(marked, "questions_routed", after.sum())
}

// The answers crew migrate settles a question with, when the task file said it
// was settled.
const (
	itemTicked      = "Its item was ticked in the task file."
	itemRemoved     = "Its item was removed from the task file."
	putInTheLogOnly = "It was put to the user only in the Log, with no item for it."
)

// An oldQuestion is an item under Open questions, as crew counted them before
// it kept question records.
type oldQuestion struct {
	line   int    // the index of its first line in the file
	text   string // its words, without its marker
	ticked bool
	id     string // its question's, from its marker, if it has one
}

// oldQuestions are the items under Open questions, outside comments, each with
// the indented lines under it.
func oldQuestions(ls []string) []oldQuestion {
	start := slices.Index(ls, questionsHeading)
	if start < 0 {
		return nil
	}
	end := start + 1
	for end < len(ls) && !strings.HasPrefix(ls[end], "## ") {
		end++
	}
	plain := uncommented(ls[start+1 : end])
	var olds []oldQuestion
	for i := 0; i < len(plain); i++ {
		line := strings.TrimRight(plain[i], " \t")
		first, ok := checklistItem(line)
		if !ok {
			continue
		}
		if first = strings.TrimSpace(questionMarkerEnd.ReplaceAllString(first, "")); first == "" {
			continue
		}
		// The marker is read from the line as written: an item whose words
		// open a comment has it inside the comment.
		o := oldQuestion{line: start + 1 + i, ticked: !strings.HasPrefix(line, "- [ ]"),
			id: markedQuestion(strings.TrimRight(ls[start+1+i], " \t"))}
		body := itemBody(plain[i+1:])
		o.text = strings.Join(append([]string{first}, body...), "\n")
		olds = append(olds, o)
		i += len(body)
	}
	return olds
}

// itemBody is the rest of an item's words: the indented lines that follow its
// first, blank lines between them included, without the indent they share.
// A line is blank when it holds only spaces of any kind: a carriage return,
// say.
func itemBody(ls []string) []string {
	n := 0
	indent := -1
	for i, l := range ls {
		l = strings.TrimRightFunc(l, unicode.IsSpace)
		words := strings.TrimLeft(l, " \t")
		if l == "" {
			continue
		}
		if words == l {
			break
		}
		n = i + 1
		if d := len(l) - len(words); indent < 0 || d < indent {
			indent = d
		}
	}
	body := make([]string, n)
	for i, l := range ls[:n] {
		if l = strings.TrimRightFunc(l, unicode.IsSpace); l != "" {
			body[i] = l[indent:]
		}
	}
	return body
}

// The words crew wrote before it kept question records, which only the
// migration reads, to tell what each item and Log line was. crew still writes
// some of them, for people, and may reword them: once a project is migrated,
// its questions are records, and the migration never reads it again.
const (
	ciStillRedOn       = "CI is still red on "              // starts crew ci-fix's red CI item
	nudgeQuestionStart = "Its worker's turn ended mid-task" // starts crew nudge's item for the lead
	// recordedForTheUser ends the Log line crew feedback and crew ci-fix wrote
	// when they put a question to the user: a collaborator's PR comment, or red
	// CI past MAX_CI_FIXES.
	recordedForTheUser = "recorded under Open questions for the user"
	// handedOnToTheUser starts the Log line a goal lead wrote, with its why,
	// when it left a question for the user; crew hand-on writes it since.
	handedOnToTheUser = "For the user: "
)

// oldQuestionAsked is the question an item's words say it is, as crew wrote
// them before it kept question records: a collaborator's comment starts with
// their @login, crew ci-fix's with ciStillRedOn, and crew nudge's with
// nudgeQuestionStart. Any other is a lead's on a draft, parking it, or else
// the worker's.
func oldQuestionAsked(t Task, text string) *Question {
	q := Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: text}
	first, _, _ := strings.Cut(text, "\n")
	login, _, _ := strings.Cut(first, " ")
	head, redCI := ciHead(first, ciStillRedOn)
	inGoal := t.Goal() != ""
	switch {
	case len(login) > 1 && login[0] == '@':
		q.Kind, q.Asker = QuestionCollaborator, login
	case redCI:
		q.Kind, q.Asker, q.Head = QuestionRedCI, "crew", head
	case strings.HasPrefix(text, nudgeQuestionStart):
		q.Kind, q.Asker, q.For = QuestionNudge, "crew", "lead"
	case t.Status() == Draft:
		q.Kind, q.Asker = QuestionParked, "lead"
		if inGoal {
			q.Asker = "goal-lead"
		}
	case inGoal:
		q.For = "goal-lead"
	}
	return &q
}

// A userAsk is a question crew put to the user, as the Log line crew feedback
// or crew ci-fix wrote with it tells it: a collaborator's comment, or red CI on
// a head.
type userAsk struct {
	at time.Time
	q  Question
}

// unknownCollaborator asks a collaborator's question whose item is gone: the
// Log doesn't name who commented. GitHub shows an account it can't name as
// @ghost too.
const unknownCollaborator = "@ghost"

// userAsks are the questions crew put to the user that the Log tells of,
// oldest first, leaving out those the records stand for.
func userAsks(log []logEntry, questions []Item) []userAsk {
	var asks []userAsk
	for _, e := range log {
		what, ok := strings.CutSuffix(e.msg, " "+recordedForTheUser)
		if !ok {
			continue
		}
		if n, ok := strings.CutSuffix(what, " collaborator comment(s)"); ok {
			k, _ := strconv.Atoi(n)
			for range k {
				asks = append(asks, userAsk{e.at, Question{Kind: QuestionCollaborator, Asker: unknownCollaborator, For: "user", Text: e.msg}})
			}
		} else if head, ok := strings.CutPrefix(what, "CI still red on "); ok {
			head, _, _ = strings.Cut(head, " ")
			asks = append(asks, userAsk{e.at, Question{Kind: QuestionRedCI, Asker: "crew", For: "user", Head: head, Text: e.msg}})
		}
	}
	for _, q := range questions {
		if i := slices.IndexFunc(asks, func(a userAsk) bool {
			return a.q.Kind == q.Question().Kind && a.q.Head == q.Question().Head && loggedWith(q.Record, a.at)
		}); i >= 0 {
			asks = slices.Delete(asks, i, i+1)
		}
	}
	return asks
}

// loggedWith says whether a Log line written at the time at could be the one
// crew wrote with the record r: it writes the record, then the line, in the
// record's minute or the next.
func loggedWith(r Record, at time.Time) bool {
	logged := asLogged(r.At)
	return at.Equal(logged) || at.Equal(logged.Add(time.Minute))
}

// A handOn is a "For the user:" Log line: a goal lead left a question for the
// user, saying why.
type handOn struct {
	at  time.Time
	why string
}

// unrecordedHandOns are the "For the user:" Log lines that no handed_on record
// stands for: crew hand-on writes both, but before it a goal lead logged only
// the line.
func unrecordedHandOns(log []logEntry, questions []Item) []handOn {
	var recorded []Record
	for _, q := range questions {
		recorded = append(recorded, handOns(q)...)
	}
	var out []handOn
	for _, e := range log {
		why, ok := strings.CutPrefix(e.msg, strings.TrimSpace(handedOnToTheUser))
		if !ok {
			continue
		}
		why = cmp.Or(strings.TrimSpace(why), "The Log gives no reason.")
		if i := slices.IndexFunc(recorded, func(h Record) bool { return h.HandedOn().Why == why && loggedWith(h, e.at) }); i >= 0 {
			recorded = slices.Delete(recorded, i, i+1)
			continue
		}
		out = append(out, handOn{e.at, why})
	}
	return out
}

// handOns are the records that handed the question q on to the user.
func handOns(q Item) []Record {
	var out []Record
	for _, r := range q.FollowUps {
		if r.HandedOn() != nil {
			out = append(out, r)
		}
	}
	return out
}

// handOnTarget is the question a "For the user:" line written at the time at
// handed on, as near as the records say, or "" when there's none. A goal lead
// hands on a question it was asked, so it's one of the questions it was asked
// by then: the first still waiting on it then, or else the last.
func (m *questionMigration) handOnTarget(at time.Time) string {
	asked := m.askedOfTheGoalLead(at)
	if i := slices.IndexFunc(asked, func(q Item) bool { return m.waitedAt(q, at) }); i >= 0 {
		return asked[i].ID
	}
	if len(asked) == 0 {
		return ""
	}
	return asked[len(asked)-1].ID
}

// askedOfTheGoalLead are the questions for the goal lead asked by the time at,
// oldest first. Those the migration opened for items were asked before crew
// kept records, so they come before the recorded ones.
func (m *questionMigration) askedOfTheGoalLead(at time.Time) []Item {
	var unrecorded, recorded []Item
	for _, q := range items(m.records, kindQuestion) {
		switch {
		case q.Question().For != "goal-lead" || slices.Contains(m.logOnly, q.ID):
		case m.built(q.ID):
			unrecorded = append(unrecorded, q)
		case !asLogged(q.At).After(at):
			recorded = append(recorded, q)
		}
	}
	return append(unrecorded, recorded...)
}

// waitedAt says whether the question still waited on the goal lead at the time
// at, a Log line's: it was never handed on, and nobody had settled it by then.
// A settle the migration built doesn't count: it says only that the item was
// ticked or removed by now, not when. A question handed on at any time
// doesn't count either: the migration's own hand-ons are for earlier lines,
// and one crew hand-on recorded later has a line of its own.
func (m *questionMigration) waitedAt(q Item, at time.Time) bool {
	return len(handOns(q)) == 0 && !slices.ContainsFunc(q.Settled(), func(r Record) bool {
		return !m.built(r.ID) && !asLogged(r.At).After(at)
	})
}

// withMarkers is the task file's lines with each item's question's marker at
// the end of its first line.
func withMarkers(ls []string, olds []oldQuestion) []string {
	out := slices.Clone(ls)
	for _, o := range olds {
		if markedQuestion(strings.TrimRight(out[o.line], " \t")) != o.id {
			out[o.line] = strings.TrimRight(out[o.line], " \t") + questionMarker(o.id)
		}
	}
	return out
}

// migrateDecisions moves the items under the task's Decisions into decided
// records, and its user checks into user_check records. It gives the section
// the template's comment, keeping any line that wasn't part of an item, and
// leaves the criteria as they are. It says how many decisions and user checks
// it moved. It refuses a task with a user check on a criterion whose first line
// another criterion shares, and writes nothing for it (tellApart).
//
// It writes the records in one go before it changes the file, so a run
// stopped in between is safe to run again: when crew migrate has written
// either kind of record for the task already, it writes none and only
// rewrites the file, and says it moved none.
func migrateDecisions(t Task, comment []string) (decisions, checks int, err error) {
	ls, err := t.read()
	if err != nil {
		return 0, 0, err
	}
	// A task's created dates only what has no date of its own, so a task
	// without one still migrates when nothing needs it. What needs it has the
	// zero time, below.
	created, createdErr := time.Parse(time.RFC3339, t.Get("created"))
	found, rest := oldDecisions(sectionLines(ls, decisionsHeading), created)
	var moved []Record
	criteria := t.AcceptanceCriteria()
	userCheck := func(n int, at time.Time, why string) error {
		if err := tellApart(criteria, n); err != nil {
			return fmt.Errorf("%v, and run crew migrate again", err)
		}
		moved = append(moved, Record{At: at, Payload: &UserCheck{Criterion: criteria[n-1], Why: why}})
		checks++
		return nil
	}
	for _, d := range found {
		moved = append(moved, Record{At: d.made, Payload: &d.Decided})
		decisions++
		if n := userCheckNamed(d); n >= 1 && n <= len(criteria) {
			if err := userCheck(n, d.made, d.Text); err != nil {
				return 0, 0, err
			}
		}
	}
	for i, c := range criteria {
		if strings.HasPrefix(c, "User check:") {
			if err := userCheck(i+1, created, `The brief started it "User check:".`); err != nil {
				return 0, 0, err
			}
		}
	}
	if createdErr != nil && slices.ContainsFunc(moved, func(r Record) bool { return r.At.IsZero() }) {
		return 0, 0, fmt.Errorf("its created isn't a time, to date a decision or user check that has no date by: %v", createdErr)
	}
	var records []Record
	if len(moved) > 0 {
		if records, err = t.readRecords(); err != nil {
			return 0, 0, err
		}
	}
	if slices.ContainsFunc(records, func(r Record) bool {
		return r.By == "crew migrate" && (r.Decided() != nil || r.UserCheck() != nil)
	}) {
		moved, decisions, checks = nil, 0, 0 // moved on an earlier run
	}
	for i, m := range moved {
		r := newRecord("crew migrate", records)
		r.At, r.Payload = m.At, m.Payload
		moved[i], records = r, append(records, r)
	}
	if len(moved) > 0 {
		if err := t.AddRecords(moved...); err != nil {
			return 0, 0, err
		}
	}
	if !slices.Contains(ls, decisionsHeading) {
		return decisions, checks, nil
	}
	body := trimBlankEnd(comment)
	if len(rest) > 0 {
		body = slices.Concat(body, []string{""}, rest)
	}
	return decisions, checks, t.ReplaceSection(decisionsHeading, strings.Join(body, "\n"))
}

// An oldDecision is a decision as a task's Decisions section kept it before
// records: a "- " item, with any lines indented under it.
type oldDecision struct {
	Decided
	made time.Time // the date at its start, or the task's created without one
}

// callWho is who a mark of whose call a decision was can name.
const callWho = `(user|lead|worker)`

var (
	// decisionDate is the date a decision's item starts with, and what parts
	// it from the text: "2026-11-24 — ", "2026-11-24 10:00: ".
	decisionDate = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})(?: \d{2}:\d{2})?(?:\s*(?:—|–|-|:)\s*|\s+|$)`)
	// callMark says whose call a decision was, in brackets: "(user)", or a
	// variant, "(user chose this option)", "(worker, round 1)".
	callMark      = `\(` + callWho + `(?:[ ,;:][^()]*)?\)`
	callAtStart   = regexp.MustCompile(`^` + callMark)
	callAtLineEnd = regexp.MustCompile(callMark + `\.?$`)
	// exactCall is a mark that's exactly "(user)", "(lead)" or "(worker)": the
	// text loses it, while a variant stays in the text, since its words say more.
	exactCall      = `\(` + callWho + `\)`
	exactCallStart = regexp.MustCompile(`^` + exactCall + `(?:\s*(?:—|–|-|:)\s*|\s+)`)
	exactCallEnd   = regexp.MustCompile(`\s*` + exactCall + `$`)
	// userCheckDecision is a decision of the user's that made a criterion
	// theirs to check: "Criterion 5 is a user check: …".
	userCheckDecision = regexp.MustCompile(`(?i)\bcriterion (\d+) is a user check\b`)
)

// oldDecisions splits a Decisions section, as task files kept it before
// records, into its decisions and the lines that weren't part of one, without
// their comments.
func oldDecisions(section []string, created time.Time) (found []oldDecision, rest []string) {
	items, rest := listItems(uncommented(section))
	for _, item := range items {
		found = append(found, oldDecisionFrom(item, created))
	}
	return found, rest
}

// listItems splits lines into their "- " items, each with the indented lines
// under it, and the other lines that aren't blank. It trims the space at each
// line's end.
func listItems(lines []string) (items [][]string, rest []string) {
	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], " \t")
		if !strings.HasPrefix(line, "- ") {
			if line != "" {
				rest = append(rest, line)
			}
			continue
		}
		item := []string{line}
		for ; i+1 < len(lines); i++ {
			l := strings.TrimRight(lines[i+1], " \t")
			if l != "" && strings.TrimLeft(l, " \t") == l {
				break // a line at the margin ends the item
			}
			item = append(item, l)
		}
		items = append(items, trimBlankEnd(item))
	}
	return items, rest
}

// oldDecisionFrom is the decision an item under Decisions held. Its text is
// the item's, without the date it starts with, and without a mark of whose
// call it was that's exactly "(user)", "(lead)" or "(worker)" at its start or
// end. Without a date, the task's created dates it.
func oldDecisionFrom(item []string, created time.Time) oldDecision {
	first, under := strings.TrimPrefix(item[0], "- "), item[1:]
	d := oldDecision{made: created}
	if m := decisionDate.FindStringSubmatch(first); m != nil {
		if day, err := time.ParseInLocation("2006-01-02", m[1], time.Local); err == nil {
			d.made, first = day, first[len(m[0]):]
		}
	}
	d.Call = callOf(append([]string{first}, under...))
	lines := append([]string{exactCallStart.ReplaceAllString(first, "")}, dedent(under)...)
	lines[len(lines)-1] = exactCallEnd.ReplaceAllString(lines[len(lines)-1], "")
	if d.Text = strings.TrimSpace(strings.Join(lines, "\n")); d.Text == "" {
		d.Text = strings.TrimSpace(strings.TrimPrefix(item[0], "- ")) // the item was only a date or a mark
	}
	return d
}

// callOf is whose call a decision's lines say it was, from its marks: one at
// the start of its text, and one at the end of any line. A mark of the user's
// makes it the user's call, wherever it is; otherwise the last mark says. With
// no mark, it's "": whose call it was isn't known.
func callOf(lines []string) string {
	var marks []string
	if m := callAtStart.FindStringSubmatch(lines[0]); m != nil {
		marks = append(marks, m[1])
	}
	for _, l := range lines {
		if m := callAtLineEnd.FindStringSubmatch(l); m != nil {
			marks = append(marks, m[1])
		}
	}
	if slices.Contains(marks, "user") {
		return "user"
	}
	if len(marks) == 0 {
		return ""
	}
	return marks[len(marks)-1]
}

// userCheckNamed is the number of the criterion a decision of the user's made
// theirs to check, or 0.
func userCheckNamed(d oldDecision) int {
	m := userCheckDecision.FindStringSubmatch(d.Text)
	if m == nil || d.Call != "user" {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// workerAsks are a task's open questions from its worker, as crew goal
// followup sent them to the goal lead before routed records: questions_routed
// summed them, and keepRouted keeps that sum true while the migration marks
// the items.
type workerAsks struct {
	text string   // the items' first lines without comments, which questions_routed sums
	ids  []string // the IDs in the items' question markers; an item written before crew ask has none
}

// sum is the checksum questions_routed keeps of the questions sent.
func (w workerAsks) sum() string { return fmt.Sprint(cksum([]byte(w.text + "\n"))) }

// workerQuestions are the open questions from its worker in a task file's
// lines: the unchecked items under Open questions, leaving out the two kinds
// crew records there for the user: collaborators' PR comments from crew
// feedback ("@login …"), and crew ci-fix's question once CI is still red past
// MAX_CI_FIXES.
func workerQuestions(ls []string) workerAsks {
	var w workerAsks
	var qs []string
	written := sectionLines(ls, questionsHeading)
	for i, l := range uncommented(written) {
		_, redCI := ciLineHead(l, ciStillRedOn)
		if !strings.HasPrefix(l, "- [ ]") || strings.HasPrefix(l, "- [ ] @") || redCI {
			continue
		}
		qs = append(qs, l)
		// The marker ends the item's first line, so when the item's words open
		// a comment, uncommented drops the marker too: read it from the line as
		// written, which uncommented keeps at the same index, and which may
		// start with a comment.
		if id := markedQuestion(strings.TrimRight(written[i], " \t")); id != "" {
			w.ids = append(w.ids, id)
		}
	}
	w.text = strings.Join(qs, "\n")
	return w
}

// cksum is the POSIX cksum of b, the CRC crew has always recorded in
// questions_routed.
func cksum(b []byte) uint32 {
	var crc uint32
	add := func(c byte) {
		crc ^= uint32(c) << 24
		for range 8 {
			if crc&0x80000000 != 0 {
				crc = crc<<1 ^ 0x04C11DB7
			} else {
				crc <<= 1
			}
		}
	}
	for _, c := range b {
		add(c)
	}
	for n := len(b); n > 0; n >>= 8 {
		add(byte(n))
	}
	return ^crc
}
