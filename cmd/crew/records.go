package main

// Records are typed facts about a ledger file, kept beside it in its records
// file: tasks/<id>.records.jsonl beside tasks/<id>.md, and
// memory-suggestions.records.jsonl beside a project's memory-suggestions.md.
// crew decides from the records of every kind it reads, never from the file's
// prose. A new kind can be recorded before crew reads it, so its writers can
// land before its readers. Only crew commands write records, one JSON line
// each, appended under the ledger lock, and none is ever changed: a later fact
// is a new record that names the one it follows. Two clones that each append
// records merge without a conflict, since git's union driver keeps both sides'
// lines (.gitattributes).
//
// Reading is strict: a line crew can't read, such as a field from a newer crew
// or one typed by hand, fails the read, naming the line, so nothing decided
// from records ever rests on part of them. The one thing let through is a step
// or a move this crew doesn't have, in a stepped record that's otherwise whole:
// the machine changes, and its old records don't. Whoever needs the step itself
// loads it, and says when crew can't (stepIn). Writing refuses both.

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A Record holds exactly one payload, of one of the kinds crew knows. Each
// kind has a file of its own, record_<kind>.go, which registers its payload
// (registerPayload) and gives what it needs (check) and what it adds, follows
// up or names (adder, follower, namer). A record is written as one JSON
// object: its id, at and by, and after if it has one, then its payload under
// the kind's key.
type Record struct {
	ID      string
	At      time.Time
	By      string   // the crew command that wrote it
	After   []string // for an ordered record, the IDs of the ones it comes after: AddRecords sets it
	Payload Payload
}

// A Payload is what a record says. Each kind's is a struct, used by pointer.
type Payload interface {
	// check says what's missing from the payload or wrong with it.
	check() error
}

// A writeChecker is a payload crew refuses to write in some cases where it still
// reads one on file: what it names may be gone since.
type writeChecker interface {
	// checkWrite says what's wrong with writing the payload, once check has
	// passed it.
	checkWrite() error
}

// The payload types by the key each is written under, and the keys by type.
// Only registerPayload changes them, from a kind's init.
var (
	payloadTypes = map[string]reflect.Type{}
	payloadKeys  = map[reflect.Type]string{}
)

// registerPayload makes p's type a kind of record crew reads and writes, under
// key. A key or a type registered twice is a mistake in crew, so it panics.
func registerPayload(key string, p Payload) {
	t := reflect.TypeOf(p)
	if _, taken := payloadTypes[key]; taken || payloadKeys[t] != "" {
		panic(fmt.Sprintf("records: %s (%s) is registered twice", key, t))
	}
	payloadTypes[key], payloadKeys[t] = t, key
}

// An adder is a payload that adds an item for later records to follow up.
type adder interface {
	// adds is the kind of item it adds: kindQuestion, say.
	adds() string
}

// A namer is a payload that names an earlier record: the item it follows up,
// or another it names, such as a finding's review.
type namer interface {
	// names is the record it names; its id is "" when it names none.
	names() link
}

// A crossChecker is a payload that's checked against the records it names, as
// well as alone: a finding that repeats another must name one of an earlier
// review, say.
type crossChecker interface {
	// checkAmong says what's wrong with the payload among the records, by
	// ID, once readRecords has checked every record's name.
	checkAmong(byID map[string]Record) error
}

// A link is the record a payload names: its ID, the kind of item it adds, and
// how an error says the payload names it ("hands on", "names").
type link struct {
	id, kind, verb string
}

// A follower is a payload that follows up the item it names: it either leaves
// it open or settles it.
type follower interface {
	namer
	settles() bool
	// lines say, under the item, what the record did to it and when: a
	// first line, and any more that go on from it.
	lines(r Record) []string
}

// MarshalJSON writes the record as one object: its id, at and by, and after if
// it has one, then its payload under its kind's key.
func (r Record) MarshalJSON() ([]byte, error) {
	key, ok := payloadKeys[reflect.TypeOf(r.Payload)]
	if !ok {
		return nil, fmt.Errorf("%T isn't a kind of record crew knows", r.Payload)
	}
	head, err := json.Marshal(recordHead{r.ID, r.At, r.By, r.After})
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(r.Payload)
	if err != nil {
		return nil, err
	}
	return fmt.Appendf(head[:len(head)-1], ",%q:%s}", key, payload), nil
}

// recordHead is what every record has, whatever its kind.
type recordHead struct {
	ID    string    `json:"id"`
	At    time.Time `json:"at"`
	By    string    `json:"by"`
	After []string  `json:"after,omitempty"`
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
// project's ledger isn't in the format this crew reads (ledgerFormat). A caller
// passes that failure on, by refusing or by showing it on the task's row; it
// never counts the records it could read.
func (d Doc) Records() ([]Record, error) {
	if err := d.checkFormat(); err != nil {
		return nil, err
	}
	if d.snapshot != nil {
		records, err := d.snapshot.records.of(d.RecordsPath(), d.readRecords)
		return slices.Clone(records), err // a caller may change its own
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
	return d.parseRecords(b)
}

// parseRecords are the records in b, what the file's records file holds.
func (d Doc) parseRecords(b []byte) ([]Record, error) {
	name := filepath.Base(d.RecordsPath())
	var records []Record
	adds := map[string]string{} // what the record with each ID adds, if anything
	for i, line := range bytes.Split(bytes.TrimSuffix(b, []byte("\n")), []byte("\n")) {
		r, err := parseRecord(line)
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
		if l := r.names(); l.id != "" && adds[l.id] != l.kind {
			return nil, fmt.Errorf("%s:%d: it %s %s, which no line adds as %s", name, i+1, l.verb, l.id, l.kind)
		}
		for _, id := range r.After {
			if _, ok := adds[id]; !ok {
				return nil, fmt.Errorf("%s:%d: it comes after %s, which no line holds", name, i+1, id)
			}
		}
	}
	byID := map[string]Record{}
	for _, r := range records {
		byID[r.ID] = r
	}
	for i, r := range records {
		if c, ok := r.Payload.(crossChecker); ok {
			if err := c.checkAmong(byID); err != nil {
				return nil, fmt.Errorf("%s:%d: %v", name, i+1, err)
			}
		}
	}
	return records, nil
}

// adds is the kind of item the record adds for later records to follow up, or
// "" when it adds none. Each kind of item is also the words an error names it
// by: kindQuestion is "a question".
func (r Record) adds() string {
	if a, ok := r.Payload.(adder); ok {
		return a.adds()
	}
	return ""
}

// names is the record this one names, if any: the item it follows up, or
// another, such as a finding's review. readRecords checks each name.
func (r Record) names() link {
	if n, ok := r.Payload.(namer); ok {
		return n.names()
	}
	return link{}
}

// An Item is something a record adds for later records to follow up, such as
// an item still to learn, a memory suggestion or a question, with the records
// that followed it up, oldest first. Some leave it open, such as a question
// handed on to the user, and the rest settle it. Two clones may each settle it,
// so it can have more than one. It's open until one does.
type Item struct {
	Record
	FollowUps []Record
}

// Settled are the records that settled the item, oldest first.
func (i Item) Settled() []Record {
	var settled []Record
	for _, r := range i.FollowUps {
		if r.Payload.(follower).settles() {
			settled = append(settled, r)
		}
	}
	return settled
}

func (i Item) Open() bool { return len(i.Settled()) == 0 }

// followUpLines say under the item what each record that followed it up did,
// oldest first, as a list.
func (i Item) followUpLines() []string {
	var out []string
	for _, r := range i.FollowUps {
		ls := r.Payload.(follower).lines(r)
		out = append(out, "  - "+ls[0])
		for _, l := range ls[1:] {
			out = append(out, strings.TrimRight("    "+l, " "))
		}
	}
	return out
}

// recordOf is the record with the ID id, which another of records names:
// readRecords refuses one that names a record they don't hold.
func recordOf(records []Record, id string) Record {
	return records[slices.IndexFunc(records, func(r Record) bool { return r.ID == id })]
}

// items are the items of one kind the records add, in the order they were
// added, each with what followed it up. Records from readRecords follow up only
// items of the kind they name, which it checks.
func items(records []Record, kind string) []Item {
	var items []Item
	for _, r := range records {
		if r.adds() == kind {
			items = append(items, Item{Record: r})
		}
	}
	for _, r := range records {
		if _, ok := r.Payload.(follower); !ok {
			continue
		}
		id := r.names().id
		if i := slices.IndexFunc(items, func(i Item) bool { return i.ID == id }); i >= 0 {
			items[i].FollowUps = append(items[i].FollowUps, r)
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
// encoding/json can't decode into the Payload interface, so decodeRecord reads
// the object one field at a time. It refuses what a struct with a field for
// each kind refused, in the same order, and records_test.go pins each message.
func parseRecord(line []byte) (Record, error) {
	if !json.Valid(line) { // quicker than the decoder, which says what's wrong
		if err := json.NewDecoder(bytes.NewReader(line)).Decode(new(json.RawMessage)); err != nil {
			return Record{}, fmt.Errorf("not a record crew can read: %v", err)
		}
		// The first value is fine, so it's what follows that isn't.
		return Record{}, errors.New("not a record crew can read: more than one value on the line")
	}
	r, payloads, err := decodeRecord(line)
	if err != nil {
		return r, fmt.Errorf("not a record crew can read: %v", err)
	}
	switch ps := slices.Collect(maps.Values(payloads)); {
	case len(ps) == 1:
		r.Payload = ps[0]
	case len(ps) > 1 && r.hasHead(): // check names a missing head first
		return r, payloadCount(len(ps))
	}
	return r, r.check()
}

// decodeRecord is the record a JSON object holds, but for its payload, and
// the payloads it holds, by key. It reads the object's fields in the order
// they're written, so of two faults it names the first, and refuses a field it
// doesn't know, in the record or in a payload.
func decodeRecord(object []byte) (r Record, payloads map[string]Payload, err error) {
	dec := json.NewDecoder(bytes.NewReader(object))
	dec.DisallowUnknownFields()
	if t, _ := dec.Token(); t != json.Delim('{') {
		return r, nil, errors.New("a record is a JSON object")
	}
	payloads = map[string]Payload{}
	for dec.More() {
		t, _ := dec.Token() // parseRecord has read the object, so each key is a string
		switch key := t.(string); key {
		case "id":
			err = dec.Decode(&r.ID)
		case "at":
			err = dec.Decode(&r.At)
		case "by":
			err = dec.Decode(&r.By)
		case "after":
			err = dec.Decode(&r.After)
		default:
			kind, ok := payloadTypes[key]
			if !ok {
				return r, nil, fmt.Errorf("json: unknown field %q", key)
			}
			p := reflect.New(kind) // points to the payload's own pointer, which a null leaves nil
			err = dec.Decode(p.Interface())
			if p.Elem().IsNil() {
				delete(payloads, key) // a later null clears it, as it would a field
			} else {
				payloads[key] = p.Elem().Interface().(Payload)
			}
		}
		if err != nil {
			return r, nil, err
		}
	}
	return r, payloads, nil
}

// check says what's missing from a record or wrong with it.
func (r Record) check() error {
	switch {
	case !r.hasHead():
		return errors.New("a record needs an id, an at and a by")
	case r.Payload == nil:
		return payloadCount(0)
	}
	return r.Payload.check()
}

func (r Record) hasHead() bool { return r.ID != "" && !r.At.IsZero() && r.By != "" }

func payloadCount(n int) error { return fmt.Errorf("a record holds exactly one payload, not %d", n) }

// AddRecords adds records after the file's records, in one write, so a reader
// never sees some of them without the rest. It has each ordered record say which
// ones it comes after (isOrdered). The caller holds the ledger lock and commits.
func (d Doc) AddRecords(rs ...Record) error {
	if slices.ContainsFunc(rs, Record.isOrdered) {
		records, err := d.readRecords()
		if err != nil {
			return err
		}
		rs = setAfter(records, rs)
	}
	lines, err := os.ReadFile(d.RecordsPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, r := range rs {
		if err := r.check(); err != nil {
			return err
		}
		if w, ok := r.Payload.(writeChecker); ok {
			if err := w.checkWrite(); err != nil {
				return err
			}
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
// spike's from its report. Format 4 keeps questions in records; crew migrate
// opens one for each item under Open questions. Format 5 keeps each task's
// status history in records; crew migrate records it from the task's Log.
// Format 6 keeps decisions and user checks in records; crew migrate moves them
// from the task files. Format 7 keeps a done spike in crew status until a lead
// dismisses it; crew migrate dismisses each spike that was done already.
// Format 8 keeps crew nudge's nudges and crew followup's followups in records;
// crew migrate records them from the task's Log. Format 9 keeps automated
// reviews, their findings, outcomes and the user's decisions on them in records
// alone; crew migrate records those the task files hold only as text. Format 10
// keeps evidence and security reviews in records; crew migrate records them from
// the prose under each task's ## Evidence. Format 11 keeps review rounds in
// records; crew migrate records those the task files hold only as text. Format
// 12 keeps the worker's word on red CI in records; crew migrate records it from
// the round lines an older crew marked. Format 13 has the worker state machine
// run every task in flight; crew migrate records the step each one is on. crew
// project add writes the file for a new project.
const ledgerFormat = 13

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

// checkFormat is checkLedgerFormat on the project the file belongs to.
func (d Doc) checkFormat() error {
	dir := d.projectDir()
	if d.snapshot == nil {
		return checkLedgerFormat(dir)
	}
	_, err := d.snapshot.formats.of(ledgerFormatPath(dir), func() (struct{}, error) { return struct{}{}, checkLedgerFormat(dir) })
	return err
}

// writeLedgerFormat records that the project's ledger is in ledgerFormat.
func writeLedgerFormat(projectDir string) error {
	return replaceFile(ledgerFormatPath(projectDir), []byte(strconv.Itoa(ledgerFormat)+"\n"))
}
