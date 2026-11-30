package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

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
// Format 4 moves questions into records: each item under Open questions that
// has none becomes a question, settled when it's ticked, and each "For the
// user:" Log line a hand-on. The items stay, each with its question's marker.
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
	comment := sectionLines(template, learnHeading)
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
				n, err := migrateStillToLearn(t, comment)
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
			questions := 0
			for _, t := range c.tasks(p) {
				n, err := migrateQuestions(t, time.Now().Truncate(time.Second))
				if err != nil {
					return fail("%s: %v", t.ID(), err)
				}
				questions += n
			}
			fmt.Printf("%s: moved %d question(s) into records\n", p, questions)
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
		r.ToLearn = &ToLearn{Text: i.text}
		records, moved = append(records, r), append(moved, r)
		if !i.ticked {
			continue
		}
		a := newRecord("crew migrate", records)
		a.Learned = &Learned{Item: r.ID, Answer: i.answer}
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
	indent := -1
	for _, l := range under {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if n := len(l) - len(strings.TrimLeft(l, " \t")); indent < 0 || n < indent {
			indent = n
		}
	}
	var out []string
	for _, l := range under {
		if len(l) >= indent && indent >= 0 {
			l = l[indent:]
		}
		out = append(out, l)
	}
	if len(out) == 1 {
		return strings.TrimPrefix(out[0], "- ")
	}
	return strings.Join(out, "\n")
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
		r.At, r.Suggested = o.made, &o.Suggested
		records, moved = append(records, r), append(moved, r)
		if !o.kept && o.declined == "" {
			continue
		}
		settled := newRecord("crew migrate", records)
		if o.kept {
			settled.Kept = &Kept{Suggestion: r.ID}
		} else {
			settled.Declined = &Declined{Suggestion: r.ID, Reason: o.declined}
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
	if _, ok := lastConclusion(records); ok {
		return false, nil
	}
	r := newRecord("crew migrate", records)
	r.Concluded = &Concluded{Conclusion: conclusion}
	return true, t.AddRecords(r)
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

// migrateQuestions gives the task's questions records, as crew read them from
// the task file before it kept them, and says how many questions it opened:
//   - each item under Open questions that has no question becomes one, of the
//     kind its words say, settled when the item is ticked;
//   - a question whose item was ticked or removed by hand is settled;
//   - each "For the user:" Log line that crew hand-on didn't write hands a
//     question on to the user, at the line's time.
//
// Each item gets its question's marker, in the same write as questions_routed.
// The file is written before the records, so a run stopped in between left
// markers that name no record yet, and a second run opens those questions with
// the IDs their markers give.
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
	olds := oldQuestions(ls, questions)
	sent := oldWorkerQuestions(t)
	log := t.LogEntries()
	times := oldQuestionTimes(log, olds)
	var moved []Record
	add := func(r Record) string {
		records, moved = append(records, r), append(moved, r)
		return r.ID
	}
	settle := func(id, why string) {
		r := newRecord("crew migrate", records)
		r.At, r.Answered = now, &Answered{Question: id, Text: why}
		add(r)
	}
	opened := 0
	for i, o := range olds {
		if o.recorded {
			if o.ticked && questionOpen(questions, o.id) {
				settle(o.id, itemTicked)
			}
			continue
		}
		r := newRecord("crew migrate", records)
		r.ID, r.At, r.Question = cmp.Or(o.id, r.ID), cmp.Or(times[i], now), oldQuestionAsked(t, o.text)
		olds[i].id, opened = add(r), opened+1
		if o.ticked {
			settle(r.ID, itemTicked)
		}
	}
	for _, q := range questions {
		if q.Open() && !slices.ContainsFunc(olds, func(o oldQuestion) bool { return o.id == q.ID }) {
			settle(q.ID, itemRemoved)
		}
	}
	routed := routedAfterMigrating(t, sent, records)
	for _, h := range unrecordedHandOns(log, questions) {
		id := handOnTarget(items(records, kindQuestion))
		// A lead's note for the user, on a task with no question, put
		// something to them all the same: it gets a question of its own.
		own := id == ""
		if own {
			r := newRecord("crew migrate", records)
			r.At, r.Question = h.at, oldQuestionAsked(t, h.why)
			id = add(r)
		}
		r := newRecord("crew migrate", records)
		r.At, r.HandedOn = h.at, &HandedOn{Question: id, Why: h.why}
		add(r)
		if own {
			settle(id, putInTheLogOnly)
		}
	}
	if err := t.writeLines(withMarkers(t, ls, olds, routed)); err != nil {
		return 0, err
	}
	if len(moved) == 0 {
		return 0, nil
	}
	return opened, t.AddRecords(moved...)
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
	line     int    // the index of its first line in the file
	text     string // its words, without its marker
	ticked   bool
	id       string // its question's, from its marker, if it has one
	recorded bool   // its marker names a question in the records
}

// oldQuestions are the items under Open questions, outside comments, each with
// the indented lines under it.
func oldQuestions(ls []string, questions []Item) []oldQuestion {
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
		first = strings.TrimSpace(questionMarkerEnd.ReplaceAllString(first, ""))
		if !ok || first == "" {
			continue
		}
		o := oldQuestion{line: start + 1 + i, ticked: !strings.HasPrefix(line, "- [ ]"), id: itemQuestion(line)}
		o.recorded = o.id != "" && slices.ContainsFunc(questions, func(q Item) bool { return q.ID == o.id })
		text := []string{first}
		for i+1 < len(plain) && strings.TrimSpace(plain[i+1]) != "" && strings.TrimLeft(plain[i+1], " \t") != plain[i+1] {
			i++
			text = append(text, strings.TrimSpace(plain[i]))
		}
		o.text = strings.Join(text, "\n")
		olds = append(olds, o)
	}
	return olds
}

// questionOpen: the question id is in questions, and open.
func questionOpen(questions []Item, id string) bool {
	return slices.ContainsFunc(questions, func(q Item) bool { return q.ID == id && q.Open() })
}

// oldQuestionAsked is the question an item's words say it is, as crew wrote
// them before it kept question records: a collaborator's comment starts with
// their @login, crew ci-fix's with ciStillRedOn, and crew nudge's with
// nudgeQuestionStart. Any other is a lead's on a draft, parking it, or else
// the worker's.
func oldQuestionAsked(t Task, text string) *Question {
	q := Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: text}
	login, _, _ := strings.Cut(text, " ")
	head, redCI := strings.CutPrefix(text, ciStillRedOn)
	inGoal := t.Goal() != ""
	switch {
	case len(login) > 1 && login[0] == '@':
		q.Kind, q.Asker = QuestionCollaborator, login
	case redCI:
		head, _, _ = strings.Cut(head, " ")
		q.Kind, q.Asker, q.Head = QuestionRedCI, "crew", strings.TrimSuffix(head, ":")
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

// oldQuestionTimes are when crew opened the items it wrote, as its Log says:
// collaborators' comments at the line crew feedback logged with them, in
// order, and red CI at crew ci-fix's line for its head. An item the Log says
// nothing of has the zero time.
func oldQuestionTimes(log []logEntry, olds []oldQuestion) []time.Time {
	var comments []time.Time // one for each comment crew feedback recorded
	redCI := map[string]time.Time{}
	for _, e := range log {
		what, ok := strings.CutSuffix(e.msg, " "+recordedForTheUser)
		if !ok {
			continue
		}
		if n, ok := strings.CutSuffix(what, " collaborator comment(s)"); ok {
			k, _ := strconv.Atoi(n)
			for range k {
				comments = append(comments, e.at)
			}
		} else if head, ok := strings.CutPrefix(what, "CI still red on "); ok {
			head, _, _ = strings.Cut(head, " ")
			redCI[head] = e.at
		}
	}
	times := make([]time.Time, len(olds))
	for i, o := range olds {
		switch head, redCIItem := strings.CutPrefix(o.text, ciStillRedOn); {
		case strings.HasPrefix(o.text, "@") && len(comments) > 0:
			times[i], comments = comments[0], comments[1:]
		case redCIItem:
			head, _, _ = strings.Cut(head, " ")
			times[i] = redCI[strings.TrimSuffix(head, ":")]
		}
	}
	return times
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
	recorded := map[string]int{}
	for _, q := range questions {
		for _, h := range q.HandedOn {
			recorded[h.HandedOn.Why]++
		}
	}
	var out []handOn
	for _, e := range log {
		why, ok := strings.CutPrefix(e.msg, strings.TrimSpace(handedOnToTheUser))
		if !ok {
			continue
		}
		why = cmp.Or(strings.TrimSpace(why), "The Log gives no reason.")
		if recorded[why] > 0 {
			recorded[why]--
			continue
		}
		out = append(out, handOn{e.at, why})
	}
	return out
}

// handOnTarget is the question a "For the user:" line handed on, as near as
// the task file says: the oldest open one that waits on a lead, or else the
// newest, or "" when there's none.
func handOnTarget(questions []Item) string {
	if i := slices.IndexFunc(questions, func(q Item) bool { return q.Open() && q.WaitsOn() != "user" }); i >= 0 {
		return questions[i].ID
	}
	if len(questions) == 0 {
		return ""
	}
	return questions[len(questions)-1].ID
}

// oldWorkerQuestions are a task's unchecked items under Open questions but for
// collaborators' comments and red CI: what crew sent a goal lead before it
// kept question records, whose checksum it kept in questions_routed.
func oldWorkerQuestions(t Task) string {
	var qs []string
	for _, l := range strings.Split(t.Section(questionsHeading), "\n") {
		_, redCI := ciLineHead(l, ciStillRedOn)
		if strings.HasPrefix(l, "- [ ]") && !strings.HasPrefix(l, "- [ ] @") && !redCI {
			qs = append(qs, l)
		}
	}
	return strings.Join(qs, "\n")
}

// routedAfterMigrating is the questions_routed of a goal's task still to
// finish once its questions are records, given the items crew sent its goal
// lead before (sent): the newest question when it had sent them all, so none
// is sent again, and "" when it hadn't, so they're all sent. Any other task's
// stays as it is, since crew sends its goal lead nothing, and so does a value
// that names a question, which an earlier run wrote.
func routedAfterMigrating(t Task, sent string, records []Record) string {
	routed := t.Get("questions_routed")
	names := func(r Record) bool { return r.ID == routed && r.Question != nil }
	if t.Goal() == "" || t.Status().Finished() || slices.ContainsFunc(records, names) {
		return routed
	}
	if sent != "" && fmt.Sprint(cksum([]byte(sent+"\n"))) != routed {
		return ""
	}
	questions := items(records, kindQuestion)
	if len(questions) == 0 {
		return ""
	}
	return questions[len(questions)-1].ID
}

// withMarkers is the task file's lines with each item's question's marker at
// the end of its first line, and questions_routed set to routed.
func withMarkers(t Task, ls []string, olds []oldQuestion, routed string) []string {
	out := slices.Clone(ls)
	for _, o := range olds {
		if itemQuestion(out[o.line]) != o.id {
			out[o.line] = strings.TrimRight(out[o.line], " \t") + questionMarker(o.id)
		}
	}
	if routed != t.Get("questions_routed") {
		out = withKey(out, "questions_routed", routed)
	}
	return out
}

// cksum is the POSIX cksum of b, the CRC crew kept in questions_routed before
// it kept question records.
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
