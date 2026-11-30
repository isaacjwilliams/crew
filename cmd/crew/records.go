package main

// Records are typed facts about a ledger file, kept beside it in its records
// file: tasks/<id>.records.jsonl beside tasks/<id>.md, and
// memory-suggestions.records.jsonl beside a project's memory-suggestions.md.
// crew decides from them, never from the file's prose. Only crew commands write records, one JSON line
// each, appended under the ledger lock, and none is ever changed: a later fact
// is a new record that names the one it follows. Two clones that each append
// records merge without a conflict, since git's union driver keeps both sides'
// lines (.gitattributes).
//
// Reading is strict: a line crew can't read, such as a field from a newer crew
// or one typed by hand, fails the read, naming the line, so nothing decided
// from records ever rests on part of them.

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A Record holds exactly one payload, one of the pointers below.
type Record struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
	By string    `json:"by"` // the crew command that wrote it

	ToLearn   *ToLearn   `json:"to_learn,omitempty"`
	Learned   *Learned   `json:"learned,omitempty"`
	Suggested *Suggested `json:"suggested,omitempty"`
	Kept      *Kept      `json:"kept,omitempty"`
	Declined  *Declined  `json:"declined,omitempty"`
	Question  *Question  `json:"question,omitempty"`
	HandedOn  *HandedOn  `json:"handed_on,omitempty"`
	Answered  *Answered  `json:"answered,omitempty"`
	Concluded *Concluded `json:"concluded,omitempty"`
	Round     *Round     `json:"round,omitempty"`
}

// ToLearn adds an item to a draft's Still to learn: something its objective or
// gates rest on that nobody has checked yet.
type ToLearn struct {
	Text string `json:"text"`
}

// Learned settles a ToLearn item with its answer.
type Learned struct {
	Item   string `json:"item"` // the ToLearn record's ID
	Answer string `json:"answer"`
}

// Suggested adds a fact suggested for the project's memory.md, which waits on
// the user until Kept or Declined settles it.
type Suggested struct {
	Fact   string `json:"fact"`
	Why    string `json:"why"`
	Source string `json:"source"` // who suggested it, as ledgerSource checks it
}

// Kept settles a suggestion the user kept for memory.md.
type Kept struct {
	Suggestion string `json:"suggestion"` // the Suggested record's ID
}

// Declined settles a suggestion the user turned down, with why.
type Declined struct {
	Suggestion string `json:"suggestion"` // the Suggested record's ID
	Reason     string `json:"reason"`
}

// A Question waits on someone: asked by its asker, of its kind, for the one who
// answers it.
type Question struct {
	Kind  QuestionKind `json:"kind"`
	Asker string       `json:"asker"` // a role (worker, lead, goal-lead or crew), or the collaborator whose comment it is, as @login
	For   string       `json:"for"`   // who answers it: user, lead or goal-lead
	Text  string       `json:"text"`
	Head  string       `json:"head,omitempty"` // red CI's only: the commit CI was red on
}

// QuestionKind says what opened a question.
type QuestionKind string

const (
	QuestionWorker       QuestionKind = "worker"       // a worker needs a decision (crew ask)
	QuestionSplit        QuestionKind = "split"        // a worker proposes smaller pieces for its branch (crew ask --split)
	QuestionParked       QuestionKind = "parked"       // a lead parks a draft for the user (crew ask)
	QuestionCollaborator QuestionKind = "collaborator" // a collaborator commented on the PR (crew feedback)
	QuestionNudge        QuestionKind = "nudge"        // a worker stalled again, or its worktree is gone (crew nudge)
	QuestionRedCI        QuestionKind = "red-ci"       // CI is still red past MAX_CI_FIXES (crew ci-fix)
)

var (
	questionKinds = []QuestionKind{QuestionWorker, QuestionSplit, QuestionParked, QuestionCollaborator, QuestionNudge, QuestionRedCI}
	answerers     = []string{"user", "lead", "goal-lead"}
	// askers are the roles that ask each kind of question; a collaborator asks
	// by their @login.
	askers = map[QuestionKind][]string{
		QuestionWorker: {"worker"},
		QuestionSplit:  {"worker"},
		QuestionParked: {"lead", "goal-lead"},
		QuestionNudge:  {"crew"},
		QuestionRedCI:  {"crew"},
	}
)

// HandedOn leaves a question for the user, saying why: a goal lead hands on a
// worker's question it won't answer itself. The question stays open.
type HandedOn struct {
	Question string `json:"question"` // the Question record's ID
	Why      string `json:"why"`
}

// Answered settles a question, with what settled it.
type Answered struct {
	Question string `json:"question"` // the Question record's ID
	Text     string `json:"text"`
}

// Concluded records a spike's conclusion, its answer to its question, in a
// line. A spike may record a better one before its hand-over, so the last one
// stands.
type Concluded struct {
	Conclusion string `json:"conclusion"`
}

// A Round is a review round crew wrote for the task's worker, with all it
// holds: the user's comments and requests for another automated review (crew
// feedback, crew review), or crew's own report of red CI (crew ci-fix) or of a
// conflict with the base (crew catch-up). Its record's at is the round's time.
// The round's text under ## Review rounds is written from it (Round.text).
type Round struct {
	Number         int           `json:"number"`
	PR             string        `json:"pr"` // the PR's number
	RedCI          *RedCI        `json:"red_ci,omitempty"`
	Conflict       *BaseConflict `json:"conflict,omitempty"`
	Comments       []PRComment   `json:"comments,omitempty"`
	ReviewRequests []string      `json:"review_requests,omitempty"` // where each came from: "comment <id>" or "crew review"
}

// RedCI is a head commit whose checks failed.
type RedCI struct {
	Head   string   `json:"head"` // short SHA
	Checks []string `json:"checks"`
}

// BaseConflict is a PR's conflict with its base branch at a commit of it.
type BaseConflict struct {
	Base string `json:"base"`
	At   string `json:"at"` // the base's commit, short SHA
}

// A PRComment is one of the user's comments on the PR, as a round holds it.
type PRComment struct {
	Kind  commentKind `json:"kind"`
	ID    string      `json:"id"`
	State string      `json:"state,omitempty"` // a review's, in lower case: changes_requested, …
	// An inline comment's place, its file and its line (0 when GitHub gave it
	// none), and the comment whose thread it replies in.
	Path   string `json:"path,omitempty"`
	Line   int    `json:"line,omitempty"`
	Thread string `json:"thread,omitempty"`
	URL    string `json:"url,omitempty"` // an inline or conversation comment's
	Text   string `json:"text"`
}

// newRecord is a record by the command `by`, with an ID no other record in
// records has, made now. The caller sets its payload.
func newRecord(by string, records []Record) Record {
	for {
		b := make([]byte, 4)
		rand.Read(b)
		id := hex.EncodeToString(b)
		if !slices.ContainsFunc(records, func(r Record) bool { return r.ID == id }) {
			return Record{ID: id, At: time.Now().Truncate(time.Second), By: by}
		}
	}
}

// RecordsPath is the records file beside the ledger file.
func (d Doc) RecordsPath() string { return strings.TrimSuffix(d.Path, ".md") + ".records.jsonl" }

// Records are the file's records, oldest first, or none when it has no records
// file. It fails on any line it can't read, naming the line, and when the
// project's ledger isn't in the format this crew reads (ledgerFormat).
func (d Doc) Records() ([]Record, error) {
	if err := checkLedgerFormat(d.projectDir()); err != nil {
		return nil, err
	}
	return d.readRecords()
}

// projectDir is the project the file belongs to: projects/<p>/, which holds
// memory-suggestions.md and the folders of tasks, goals and proposals.
func (d Doc) projectDir() string {
	if filepath.Base(d.Path) == suggestionsFile {
		return filepath.Dir(d.Path)
	}
	return filepath.Dir(filepath.Dir(d.Path))
}

// readRecords are the records in the file, whatever the project's format.
// crew migrate calls it, to add records to a project that isn't in the format
// yet; everything else calls Records.
func (d Doc) readRecords() ([]Record, error) {
	b, err := os.ReadFile(d.RecordsPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	name := filepath.Base(d.RecordsPath())
	var records []Record
	adds := map[string]string{} // what the record with each ID adds, if anything
	for i, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		r, err := parseRecord([]byte(line))
		if _, taken := adds[r.ID]; err == nil && taken {
			err = fmt.Errorf("id %s is already taken by an earlier line", r.ID)
		}
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %v", name, i+1, err)
		}
		adds[r.ID] = r.adds()
		records = append(records, r)
	}
	// Checked once every line is in: a merge may put a record before the one it names.
	for i, r := range records {
		if item, what := r.follows(); what != "" && adds[item] != what {
			verb := "settles"
			if r.HandedOn != nil {
				verb = "hands on"
			}
			return nil, fmt.Errorf("%s:%d: it %s %s, which no line adds as %s", name, i+1, verb, item, what)
		}
	}
	return records, nil
}

// The kinds of item records add. Each is also the words an error names it by.
const (
	kindToLearn    = "an item to learn"
	kindSuggestion = "a memory suggestion"
	kindQuestion   = "a question"
)

// adds is the kind of item the record adds for a later record to settle, or ""
// when it adds nothing.
func (r Record) adds() string {
	switch {
	case r.ToLearn != nil:
		return kindToLearn
	case r.Suggested != nil:
		return kindSuggestion
	case r.Question != nil:
		return kindQuestion
	}
	return ""
}

// follows is the ID of the item the record follows up, and that item's kind;
// what is "" for a record that follows up none. A hand-on follows up a question
// without settling it; every other follow-up settles its item.
func (r Record) follows() (item, what string) {
	switch {
	case r.HandedOn != nil:
		return r.HandedOn.Question, kindQuestion
	case r.Learned != nil:
		return r.Learned.Item, kindToLearn
	case r.Kept != nil:
		return r.Kept.Suggestion, kindSuggestion
	case r.Declined != nil:
		return r.Declined.Suggestion, kindSuggestion
	case r.Answered != nil:
		return r.Answered.Question, kindQuestion
	}
	return "", ""
}

// An Item is something a record adds for later records to settle, an item
// still to learn, a memory suggestion or a question, and the records that
// follow it up, oldest first: those that hand a question on to the user, and
// those that settle it. Two clones may each settle it, so it can have more
// than one. It's open until one does.
type Item struct {
	Record
	HandedOn []Record
	Settled  []Record
}

func (i Item) Open() bool { return len(i.Settled) == 0 }

// WaitsOn is who a question waits on: the one it was asked of, until someone
// hands it on to the user.
func (i Item) WaitsOn() string {
	if len(i.HandedOn) > 0 {
		return "user"
	}
	return i.Question.For
}

// items are the items of one kind the records add, in the order they were
// added, each with what settles it. Records from readRecords settle only items
// of the kind they name, which it checks.
func items(records []Record, kind string) []Item {
	var items []Item
	for _, r := range records {
		if r.adds() == kind {
			items = append(items, Item{Record: r})
		}
	}
	for _, r := range records {
		item, _ := r.follows()
		i := slices.IndexFunc(items, func(i Item) bool { return i.ID == item })
		switch {
		case item == "" || i < 0:
		case r.HandedOn != nil:
			items[i].HandedOn = append(items[i].HandedOn, r)
		default:
			items[i].Settled = append(items[i].Settled, r)
		}
	}
	return items
}

// openItems counts the items that are still open.
func openItems(items []Item) int {
	n := 0
	for _, i := range items {
		if i.Open() {
			n++
		}
	}
	return n
}

// parseRecord reads one line of a records file, refusing a field it doesn't
// know, more or less than one payload, and a payload missing what it needs.
func parseRecord(line []byte) (Record, error) {
	var r Record
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, fmt.Errorf("not a record crew can read: %v", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return r, errors.New("not a record crew can read: more than one value on the line")
	}
	return r, r.check()
}

// check says what's missing from a record or wrong with it.
func (r Record) check() error {
	if r.ID == "" || r.At.IsZero() || r.By == "" {
		return errors.New("a record needs an id, an at and a by")
	}
	payloads := 0
	for _, set := range []bool{r.ToLearn != nil, r.Learned != nil, r.Suggested != nil, r.Kept != nil, r.Declined != nil, r.Question != nil, r.HandedOn != nil, r.Answered != nil, r.Concluded != nil, r.Round != nil} {
		if set {
			payloads++
		}
	}
	if payloads != 1 {
		return fmt.Errorf("a record holds exactly one payload, not %d", payloads)
	}
	switch {
	case r.ToLearn != nil && strings.TrimSpace(r.ToLearn.Text) == "":
		return errors.New("a to_learn record needs its text")
	case r.Learned != nil && (r.Learned.Item == "" || strings.TrimSpace(r.Learned.Answer) == ""):
		return errors.New("a learned record needs its item and its answer")
	case r.Suggested != nil && (strings.TrimSpace(r.Suggested.Fact) == "" || strings.TrimSpace(r.Suggested.Why) == "" || r.Suggested.Source == ""):
		return errors.New("a suggested record needs its fact, its why and its source")
	case r.Kept != nil && r.Kept.Suggestion == "":
		return errors.New("a kept record needs its suggestion")
	case r.Declined != nil && (r.Declined.Suggestion == "" || strings.TrimSpace(r.Declined.Reason) == ""):
		return errors.New("a declined record needs its suggestion and its reason")
	case r.Concluded != nil && strings.TrimSpace(r.Concluded.Conclusion) == "":
		return errors.New("a concluded record needs its conclusion")
	case r.Question != nil:
		return r.Question.check()
	case r.HandedOn != nil && (r.HandedOn.Question == "" || strings.TrimSpace(r.HandedOn.Why) == ""):
		return errors.New("a handed_on record needs its question and its why")
	case r.Answered != nil && (r.Answered.Question == "" || strings.TrimSpace(r.Answered.Text) == ""):
		return errors.New("an answered record needs its question and its text")
	case r.Round != nil:
		return r.Round.check()
	}
	return nil
}

// check says what's missing from a round or wrong with it.
func (r Round) check() error {
	switch {
	case r.Number < 1:
		return errors.New("a round needs its number")
	case len(r.Comments)+len(r.ReviewRequests) == 0 && r.RedCI == nil && r.Conflict == nil:
		return errors.New("a round holds comments, review requests, red CI or a conflict")
	case r.RedCI != nil && (r.RedCI.Head == "" || len(r.RedCI.Checks) == 0):
		return errors.New("a round's red CI needs its head and its checks")
	case r.Conflict != nil && (r.Conflict.Base == "" || r.Conflict.At == ""):
		return errors.New("a round's conflict needs its base and its commit")
	}
	for _, cm := range r.Comments {
		switch {
		case !slices.Contains(commentKinds, cm.Kind):
			return fmt.Errorf("a round's comment is one of %v, not %q", commentKinds, cm.Kind)
		case cm.ID == "":
			return errors.New("a round's comment needs its id")
		case cm.Kind == inlineComment && cm.Path == "":
			return errors.New("a round's inline comment needs its path")
		}
	}
	return nil
}

// check says what's missing from a question or wrong with it. A collaborator's
// comment is asked by its @login, and the rest by the roles askers gives; only
// red CI names the commit it was red on.
func (q Question) check() error {
	switch {
	case !slices.Contains(questionKinds, q.Kind):
		return fmt.Errorf("a question's kind is one of %v, not %q", questionKinds, q.Kind)
	case q.Kind == QuestionCollaborator && (len(q.Asker) < 2 || q.Asker[0] != '@'):
		return fmt.Errorf("a collaborator's question is asked by an @login, not %q", q.Asker)
	case q.Kind != QuestionCollaborator && !slices.Contains(askers[q.Kind], q.Asker):
		return fmt.Errorf("a %s question is asked by %s, not %q", q.Kind, strings.Join(askers[q.Kind], " or "), q.Asker)
	case !slices.Contains(answerers, q.For):
		return fmt.Errorf("a question is for one of %v, not %q", answerers, q.For)
	case strings.TrimSpace(q.Text) == "":
		return errors.New("a question needs its text")
	case (q.Kind == QuestionRedCI) != (q.Head != ""):
		return errors.New("a question names the head it's about if, and only if, it's about red CI")
	}
	return nil
}

// AddRecords adds records after the file's records, in one write, so a reader
// never sees some of them without the rest. The caller holds the ledger lock and
// commits.
func (d Doc) AddRecords(rs ...Record) error {
	lines, err := os.ReadFile(d.RecordsPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, r := range rs {
		if err := r.check(); err != nil {
			return err
		}
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		lines = append(append(lines, b...), '\n')
	}
	return replaceFile(d.RecordsPath(), lines)
}

// ledgerFormat is the format of the ledger this crew reads, which a project
// records in its ledger-format file. Format 1 keeps still-to-learn items in
// records, and format 2 memory suggestions; before, they were checkboxes in the
// task file and in memory-suggestions.md, which crew migrate moves into records.
// Format 3 keeps spikes' conclusions in records too; crew migrate records each
// spike's from its report. Format 4 keeps review rounds in records; crew
// migrate records each from its task file. crew project add writes the file
// for a new project.
const ledgerFormat = 4

func ledgerFormatPath(projectDir string) string { return filepath.Join(projectDir, "ledger-format") }

// projectLedgerFormat is the format the project's ledger is in: 0 before its
// first crew migrate.
func projectLedgerFormat(projectDir string) (int, error) {
	b, err := os.ReadFile(ledgerFormatPath(projectDir))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, fmt.Errorf("%s holds %q, not a format number", ledgerFormatPath(projectDir), strings.TrimSpace(string(b)))
	}
	return n, nil
}

// errNotMigrated is why crew can't read a project's records before crew migrate.
var errNotMigrated = errors.New("isn't migrated to this crew's records yet: run crew migrate")

// checkLedgerFormat fails unless the project's ledger is in ledgerFormat: before
// crew migrate, its records are missing what the task files still hold.
func checkLedgerFormat(projectDir string) error {
	have, err := projectLedgerFormat(projectDir)
	if err != nil {
		return err
	}
	project := filepath.Base(projectDir)
	switch {
	case have < ledgerFormat:
		return fmt.Errorf("%s's ledger %w", project, errNotMigrated)
	case have > ledgerFormat:
		return fmt.Errorf("%s's ledger is from a newer crew: run crew upgrade", project)
	}
	return nil
}

// writeLedgerFormat records that the project's ledger is in ledgerFormat.
func writeLedgerFormat(projectDir string) error {
	return replaceFile(ledgerFormatPath(projectDir), []byte(strconv.Itoa(ledgerFormat)+"\n"))
}
