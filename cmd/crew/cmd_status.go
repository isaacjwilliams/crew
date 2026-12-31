package main

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
)

func init() {
	addCommand("status", cmdStatus)
	addHelp(helpEntry{
		section: helpTasks,
		order:   300,
		usage:   `crew status [--done] [--plain] [--all|--project P]`,
		text: `Tasks with their steps and running calls, and what
each one not yet dispatched waits for. A goal's tasks are grouped,
the next ones in dispatch order; stacked tasks are
listed under their parent. An open PR's row says
the look it needs. One that waits on origin, the
evidence repo, GitHub or CI says so, and since
when, as does a project whose work they have held
up for hours. Above the projects come each
one's PRs awaiting review, cheapest look first,
then its spikes to read or dismiss, its memory
suggestions and open proposals. A spike with its
report in stays until a lead dismisses it or it's
abandoned. For one project, it ends with counts
of what's open in the others. In a terminal it
stays open, as a tree you can fold, keeps itself
up to date and opens the PR you're on; ? lists its
keys. --plain prints the text instead. A check of
Claude Code that failed (crew doctor --with-agents)
comes before all of it, until it passes`,
	})
}

// crew status [--done] [--plain] [--all|--project P]: the tasks of one project
// (P, or the default project) or of all of them, with their steps and running calls.
// Stacked tasks are listed under their parent, and a goal's tasks under the
// goal, grouped by where they stand. Each task not yet dispatched says what it
// waits for. Showing one project, the text ends with counts of what's open in
// the others. In a terminal it's a live view (status_live.go), which lists the
// others in full, folded; anywhere else, or with --plain, it prints the text and
// exits. It writes nothing it learns to the ledger.
func cmdStatus(c *Crew, args []string) error {
	all, proj, doneToo, plain := false, "", false, false
	for len(args) > 0 {
		switch {
		case args[0] == "--done":
			doneToo = true
		case args[0] == "--plain":
			plain = true
		case args[0] == "--all":
			all = true
		case args[0] == "--project" && len(args) > 1:
			proj, args = args[1], args[1:]
		default:
			return usage("crew status [--done] [--plain] [--all|--project P]")
		}
		args = args[1:]
	}
	scope, err := c.scope(proj, all)
	if err != nil {
		return err
	}
	if plain || !isTerminal(os.Stdin) || !isTerminal(os.Stdout) {
		feed := feedOf(c, scope, othersWaiting, doneToo)
		// Someone waits on these reads, so they run at once, as the live view
		// runs them, and within statusReadLimit. So the PRs are read without
		// waiting for the pull, and a PR it brings in shows as not read yet.
		var reads statusReads
		var wg sync.WaitGroup
		wg.Go(func() { c.catchUpLedger(statusReadLimit) })
		wg.Go(c.warmStatuses)
		wg.Go(func() { reads.prs = feed.readPRs() })
		wg.Go(func() { reads.sessions = feed.listSessions() })
		wg.Go(func() { reads.branches = feed.readBranches() })
		wg.Go(func() { reads.tick = feed.readTick() })
		wg.Wait()
		r, err := feed.build(reads)
		if err != nil {
			warn("went by the settings crew started with: %v", err)
		}
		printReport(os.Stdout, r)
		return nil
	}
	return watchStatus(feedOf(c, scope, othersInFull, doneToo))
}

// catchUpLedger pulls the ledger, within limit l, when another machine runs
// the crew and pushes it. No crew command changes the ledger here, so this
// needs no lock.
func (c *Crew) catchUpLedger(l limit) {
	if c.holder() != c.Host {
		runWithin(exec.Command("git", "-C", c.Home, "pull", "-q", "--ff-only"), l)
	}
}

// printReport prints a status report as plain text: its lines, each under the
// line it belongs to, with folded lines' kids left out. A blank line comes before
// each top-level line with lines under it but the first: a project, or what waits
// in the others. Task and goal lines are a table, each column as wide as its widest
// value, with its headings at the top of each project.
func printReport(w io.Writer, r statusReport) {
	lines := asPrinted(reportLines(r))
	// Two spaces a level. The live view's indent is two wider, for its fold
	// marker (indentWidth).
	t := measure(lines, func(depth int) int { return 2 * depth }, false)
	for i, l := range lines {
		if len(l.kids) > 0 && i > 0 {
			fmt.Fprintln(w)
		}
		printLine(w, t, l, "")
	}
}

func printLine(w io.Writer, t table, l statusLine, indent string) {
	if !l.hasFields() {
		fmt.Fprintln(w, indent+l.head)
	} else {
		// measure made each column as wide as its widest value, so row cuts
		// nothing.
		fmt.Fprintln(w, t.row(indent, l))
	}
	// A project's line has no indent, and its rows go under the headings.
	if indent == "" && l.hasRows() {
		printLine(w, t, headings(), "  ")
	}
	for _, k := range l.kids {
		printLine(w, t, k, indent+"  ")
	}
}

// statusLine is one line of crew status (a project, a goal, a group of a goal's
// tasks, a task, or a count), with the lines that belong under it, its kids.
type statusLine struct {
	key  string // names the line from one report to the next, so a view can keep its place
	head string // what the line says; for a task or a goal, its ID
	// fields are a task's or a goal's values, one for each of columns, in
	// order; nil for any other line.
	fields []wording
	// background is the background work a task's call or a goal's lead
	// waits on. The plain text names each piece in full in the line's notes,
	// after the rest (asPrinted); the live view's strip words each on a line
	// of its own (stripWords).
	background []backgroundPiece
	kids       []statusLine
	folded     bool // the text shows only this line, which counts its kids
	kind       lineKind
	asks       ask   // what the line itself asks of the user, which the live view marks
	task       *Task // the task the line is about; nil on every other line
}

// lineKind is what a status line is. The live view gives each kind a look of
// its own (looks), so the eye tells them apart at a glance.
type lineKind int

const (
	lineTask    lineKind = iota // a task's row
	lineGoal                    // a goal's row
	lineProject                 // a project's heading
	lineGroup                   // the label of a group of a goal's tasks
	lineQuiet                   // a count that asks nothing of the user, such as workers running or drafts
	lineWaiting                 // what waits on the user: PRs to review, memory suggestions, other projects
	lineWarning                 // something wrong: read-only, nothing dispatches, a count crew can't make
)

func (l statusLine) hasFields() bool { return l.fields != nil }

// asksInAll is the most that l, or any line under it, asks of the user.
func (l statusLine) asksInAll() ask {
	a := l.asks
	for _, k := range l.kids {
		a = max(a, k.asksInAll())
	}
	return a
}

// hasRows is whether a line has task or goal lines anywhere under it, which go
// under the table's headings.
func (l statusLine) hasRows() bool {
	return slices.ContainsFunc(l.kids, func(k statusLine) bool { return k.hasFields() || k.hasRows() })
}

// asPrinted is lines as the plain text prints them: each folded line without
// its kids, so it neither prints nor measures them, and each line's notes
// naming its background work last.
func asPrinted(lines []statusLine) []statusLine {
	var out []statusLine
	for _, l := range lines {
		if l.folded {
			l.kids = nil
		}
		if len(l.background) > 0 {
			// The line's notes are joined already, and may have no words.
			l.fields = slices.Clone(l.fields)
			l.fields[notesField] = joinNotes(append([]wording{l.fields[notesField]}, backgroundNotes(l.background)...))
		}
		l.kids = asPrinted(l.kids)
		out = append(out, l)
	}
	return out
}

func leafLine(key, head string, kind lineKind) statusLine {
	return statusLine{key: key, head: head, kind: kind}
}

// reportLines lays the report out as lines: a header, the counts of the
// projects in scope, the projects themselves, then the others: each folded
// project closed, and what waits on the user in the rest. The live checks that
// failed come before it all, and those nothing has judged after it.
func reportLines(r statusReport) []statusLine {
	lines := failedChecksLines(r.LiveChecks)
	if r.ReadOnlyOn != "" {
		lines = append(lines, leafLine("read-only", "read-only: crew runs on "+r.ReadOnlyOn, lineWarning))
	}
	if r.Tick.text != "" {
		lines = append(lines, leafLine("tick", r.Tick.text, lineWarning))
	}
	if len(r.Projects) == 0 {
		return append(lines, leafLine("no projects", "No projects registered. Run 'crew project add' in a repo.", lineWarning))
	}
	lines = append(lines, workersLine(r))
	if r.LeadsErr != nil {
		lines = append(lines, leafLine("leads", "goal leads: unknown, since crew "+r.LeadsErr.Error(), lineWarning))
	}
	var projects, elsewhere []statusLine
	for _, p := range r.Projects {
		switch {
		case p.InScope:
			lines = append(lines, p.counts()...)
			projects = append(projects, projectLines(p))
		case p.Folded:
			other := projectLines(p)
			other.folded = true
			projects = append(projects, other)
		case p.Waiting != (waitingOnUser{}):
			kind := lineWaiting
			if p.Waiting.uncounted() {
				kind = lineWarning
			}
			elsewhere = append(elsewhere, leafLine("elsewhere "+p.Name, p.waitingIn(), kind))
		}
	}
	lines = append(lines, projects...)
	if len(elsewhere) > 0 {
		lines = append(lines, statusLine{key: "elsewhere", head: elsewhereHeading, kids: elsewhere, kind: lineWaiting})
	}
	return append(lines, unjudgedChecksLines(r.LiveChecks)...)
}

// failedChecksLines are the live checks that failed, each with why under it.
func failedChecksLines(r liveRecord) []statusLine {
	var failed []statusLine
	for _, check := range r.failed() {
		key := "failed check " + check.Name
		l := leafLine(key, check.Name, lineWarning)
		l.kids = []statusLine{leafLine(key+" why", check.Failed, lineTask)}
		failed = append(failed, l)
	}
	return checksGroup("failed checks", "failed: crew doctor --with-agents runs them all again", failed)
}

// unjudgedChecksLines are the live checks that have waited a day for a verdict,
// each with why the last run gave none.
func unjudgedChecksLines(r liveRecord) []statusLine {
	var waiting []statusLine
	for _, check := range r.waitedADay() {
		why := cmp.Or(check.Unjudged, "no run has finished")
		waiting = append(waiting, leafLine("unjudged check "+check.Name, check.Name+" — "+why, lineQuiet))
	}
	return checksGroup("unjudged checks", "have gone a day without a verdict: crew doctor --with-agents runs them all now", waiting)
}

// checksGroup is the line over checks, which counts them and says what became of
// them. There's none when there are no checks.
func checksGroup(key, what string, checks []statusLine) []statusLine {
	if len(checks) == 0 {
		return nil
	}
	head := fmt.Sprintf("%d of Claude Code's checks %s", len(checks), what)
	return []statusLine{{key: key, head: head, kids: checks, kind: lineWarning}}
}

// workersLine counts the tasks with a call running across the crew, and those
// whose call only another machine can see. It says when no project can dispatch.
// It's a warning then, or when crew can't read the limit.
func workersLine(r statusReport) statusLine {
	l := leafLine("workers", "workers running: "+slotsText(r.Workers, r.WorkersErr), lineQuiet)
	if r.CallsUnseen > 0 {
		l.head += fmt.Sprintf(", and %s can't be seen from this machine", plural(r.CallsUnseen, "call"))
	}
	if r.WorkersErr != nil {
		l.kind = lineWarning
	}
	if r.NoneDispatch {
		l.head += ": full, nothing dispatches"
		l.kind = lineWarning
	}
	return l
}

const elsewhereHeading = "in other projects  (crew status --all)"

// waitingIn is the project's name with what waits on the user there: "q: 1
// PR(s) awaiting review".
func (p projectReport) waitingIn() string {
	return p.Name + ": " + p.Waiting.String()
}

// projectLines is one project's goals and tasks under its name. Drafts it can
// fold are counted, and listed only under the count. A project out of scope
// where crew can't count what waits on the user warns, as its line under
// elsewhereHeading would.
func projectLines(p projectReport) statusLine {
	key := "project " + p.Name
	l := leafLine(key, projectLine(p), lineProject)
	if !p.InScope && p.Waiting.uncounted() {
		l.kind = lineWarning
	}
	l.asks = p.asks()
	if len(p.Rows)+len(p.Goals) == 0 {
		l.kids = append(l.kids, leafLine(key+" none", "(no active tasks)", lineQuiet))
	}
	for _, g := range p.Goals {
		l.kids = append(l.kids, goalLines(g))
	}
	rows, folded := p.listed()
	l.kids = append(l.kids, rowsLines(rows, noNumber)...)
	if len(folded) > 0 {
		l.kids = append(l.kids, statusLine{key: key + " drafts", head: draftsLine(folded, p.Name), kids: rowsLines(folded, noNumber), folded: true, kind: lineQuiet})
	}
	return l
}

// projectLine is the project's name, and says when it's paused, held or full. A
// project out of scope has no counts above it, so its line says what waits on
// the user there, as the text's line under elsewhereHeading does. A project
// that can't dispatch, or whose MAX_WORKERS isn't a number, says so with its
// own limit, which may not be the crew's. One whose work is held up on its
// way to origin or GitHub says which tasks, and why.
func projectLine(p projectReport) string {
	line := p.Name
	if !p.InScope && p.Waiting != (waitingOnUser{}) {
		line = p.waitingIn()
	}
	if p.Paused {
		line += "  paused (crew resume --project " + p.Name + ")"
	}
	if p.HeldUntilResume {
		line += "  held for a usage limit with no lift time (crew resume --project " + p.Name + ")"
	}
	if p.LimitsErr != nil {
		line += "  " + oneLine(p.LimitsErr.Error())
	}
	if p.WorkersErr != nil {
		line += "  " + p.WorkersErr.Error()
	} else if p.Workers.full() {
		line += fmt.Sprintf("  workers full (MAX_WORKERS %d here)", p.Workers.limit)
	}
	if p.HeldUp != "" {
		line += "  " + p.HeldUp
	}
	return line
}

// listed splits the project's tasks outside a goal into the rows it lists and
// the folded drafts it counts.
func (p projectReport) listed() (rows, folded []taskRow) {
	for _, row := range p.Rows {
		if row.Folded {
			folded = append(folded, row)
		} else {
			rows = append(rows, row)
		}
	}
	return rows, folded
}

// draftsLine counts folded drafts, with the tasks stacked on them.
func draftsLine(folded []taskRow, project string) string {
	n := 0
	for _, row := range folded {
		n += row.stackSize()
	}
	return fmt.Sprintf("%d draft(s)  (crew list --project %s --status draft)", n, project)
}

// counts are the project's PRs awaiting review, spikes to read, memory
// suggestions and open proposals, each only when there are some, and each
// naming the project, as they sit above every project's tasks. Memory
// suggestions crew can't count say why instead.
func (p projectReport) counts() []statusLine {
	key := "project " + p.Name
	var lines []statusLine
	if len(p.ToReview) > 0 {
		lines = append(lines, leafLine(key+" to review", toReviewLine(p.ToReview, p.Name), lineWaiting))
	}
	if len(p.ToRead) > 0 {
		lines = append(lines, leafLine(key+" to read", toReadLine(p.ToRead, p.Name), lineWaiting))
	}
	if err := p.Waiting.MemoryUnread; err != nil {
		lines = append(lines, leafLine(key+" memory", fmt.Sprintf("memory suggestions in %s: can't count them: %v", p.Name, err), lineWarning))
	} else if n := p.Waiting.MemorySuggestions; n > 0 {
		lines = append(lines, leafLine(key+" memory", fmt.Sprintf("memory suggestions in %s: %d  (crew show memory-suggestions --project %s)", p.Name, n, p.Name), lineWaiting))
	}
	if p.OpenProposals > 0 {
		lines = append(lines, leafLine(key+" proposals", fmt.Sprintf("open proposals in %s: %d  (crew proposals --project %s)", p.Name, p.OpenProposals, p.Name), lineQuiet))
	}
	return lines
}

// stackSize counts the row and every row stacked on it.
func (r taskRow) stackSize() int {
	n := 1
	for _, k := range r.Kids {
		n += k.stackSize()
	}
	return n
}

// toReviewLine words a project's PRs awaiting review, in toReview's order:
// "awaiting review in p: #41 low, #38 medium, #35 high".
func toReviewLine(open []Task, project string) string {
	items := make([]string, len(open))
	for i, t := range open {
		ref := "#" + t.PRNumber()
		if t.PR() == "" {
			ref = taskNumber(t)
		}
		items[i] = ref + " " + t.Risk().Label()
		switch awaits, err := t.AwaitsSecurityReview(); {
		case err != nil:
			items[i] += fmt.Sprintf(" (can't tell whether its security review is recorded: %v)", err)
		case awaits:
			items[i] += " (no security review yet)"
		}
	}
	return "awaiting review in " + project + ": " + strings.Join(items, ", ")
}

// toReadLine words a project's spikes to read, each with the question it
// answers if crew kept it: "spikes to read or dismiss in p: 041 on "Does it
// page?", 042". Each one's row says how to dismiss it.
func toReadLine(toRead []Task, project string) string {
	spikes := make([]string, len(toRead))
	for i, t := range toRead {
		q, err := onQuestionOf(t)
		if err != nil {
			q = " (" + err.Error() + ")"
		}
		spikes[i] = taskNumber(t) + q
	}
	return "spikes to read or dismiss in " + project + ": " + strings.Join(spikes, ", ")
}

// goalLines is a goal's line, with its groups of tasks under it.
func goalLines(g goalReport) statusLine {
	l := statusLine{key: "goal " + g.Goal.Path, head: "goal " + g.Goal.ID(), fields: goalFields(g), background: g.Lead.Background, kind: lineGoal}
	for _, group := range g.Groups {
		l.kids = append(l.kids, groupLines(l.key, group))
	}
	return l
}

// goalFields are what a goal's line says after its ID: its status, its lead's
// state under worker, and in its notes how many of its tasks have merged and
// how many are in flight.
func goalFields(g goalReport) []wording {
	progress := fmt.Sprintf("%d of %d task(s) merged, %s in flight", g.Merged, g.Total, slotsText(g.InFlight, g.CapErr))
	notes := []wording{stripOnly(progress)}
	switch {
	case g.CapErr != nil:
		notes = append(notes, capNote(g.CapErr))
	case g.InFlight.full():
		notes[0] = standing(progress+": full", goalFullSign)
	}
	return []wording{statusField: same(g.Goal.Get("status")), workerField: shortened(g.Lead.stateText()), notesField: joinNotes(notes)}
}

// backgroundNotes name each piece of background work a turn waits on, in
// full: its worker column only counts them. Plain status never asks for a
// summary, so a command with no description is named by its command.
func backgroundNotes(pieces []backgroundPiece) []wording {
	var notes []wording
	for _, p := range pieces {
		notes = append(notes, stripOnly(backgroundNote(p.label())))
	}
	return notes
}

// backgroundNote is a note on a piece of background work, by its words.
func backgroundNote(words string) string { return "in the background: " + words }

// slotsText is "used/limit", with ? for a limit set to something that isn't a
// whole number.
func slotsText(sl slots, err error) string {
	if err != nil {
		return fmt.Sprintf("%d/?", sl.used)
	}
	return fmt.Sprintf("%d/%d", sl.used, sl.limit)
}

const nextShown = 5 // how many of a running goal's next tasks are listed

// heading is what a goal's group is listed under.
func (k groupKind) heading() string {
	switch k {
	case groupInFlight:
		return "in flight"
	case groupNext:
		return "next, in dispatch order"
	case groupReady:
		return "ready"
	case groupWaiting:
		return "waiting on other tasks"
	case groupParked:
		return "parked"
	case groupPlanning:
		return "planning"
	}
	return "finished"
}

// groupLines is a goal's group under its heading. The rows it leaves out are
// counted in a folded line under it.
func groupLines(goalKey string, g taskGroup) statusLine {
	// A goal's ready tasks become its next ones when it starts. It's still one
	// group, so its key stays the same though its heading changes.
	kind := g.Kind
	if kind == groupNext {
		kind = groupReady
	}
	key := goalKey + " group " + kind.heading()
	rows, more := g.listed()
	l := statusLine{key: key, head: g.Kind.heading(), kids: rowsLines(rows, g.numberColumn), kind: lineGroup}
	if len(more) > 0 {
		l.kids = append(l.kids, statusLine{key: key + " more", head: fmt.Sprintf("… (%d more)", len(more)), kids: rowsLines(more, g.numberColumn), folded: true, kind: lineQuiet})
	}
	return l
}

// listed splits a group's rows into those it lists and those it leaves out: of
// a numbered group, it lists only the first few, and any later one that's
// always listed.
func (g taskGroup) listed() (rows, more []taskRow) {
	for _, row := range g.Rows {
		if row.Number > nextShown && !row.alwaysListed() {
			more = append(more, row)
		} else {
			rows = append(rows, row)
		}
	}
	return rows, more
}

// numberColumn is what goes before a row's ID in its group. Rows in flight have
// none. Every other group's rows have a number column three wide, blank when
// they aren't numbered.
func (g taskGroup) numberColumn(row taskRow) string {
	if g.Kind == groupInFlight {
		return ""
	}
	number := ""
	if row.Number > 0 {
		number = fmt.Sprint(row.Number)
	}
	return fmt.Sprintf("%-3s", number)
}

// rowsLines is a line for each row, with the tasks stacked on it under it.
// number is each row's number column.
func rowsLines(rows []taskRow, number func(taskRow) string) []statusLine {
	var lines []statusLine
	for _, row := range rows {
		lines = append(lines, rowLines(row, number(row)))
	}
	return lines
}

// noNumber is the number column of a row outside a goal: there's none.
func noNumber(taskRow) string { return "" }

// rowLines is a task's line, with the tasks stacked on it under it. before is
// what goes before its ID: its group's number column, or └ for a stacked task.
func rowLines(r taskRow, before string) statusLine {
	l := statusLine{key: "task " + r.Task.Path, head: before + r.Task.ID(), fields: rowFields(r), background: r.Call.background,
		kind: lineTask, asks: r.asks(), task: &r.Task}
	for _, k := range r.Kids {
		l.kids = append(l.kids, rowLines(k, "└ "))
	}
	return l
}

// rowFields are what a task's row says after its ID: its status, its worker's
// state, its PR (in the live view with its marks), the model and effort it runs
// with, and in its notes its merge check and the rest.
func rowFields(r taskRow) []wording {
	var pr wording
	if r.Task.PR() != "" {
		number := "#" + r.Task.PRNumber()
		pr = wording{number, number + " " + prMarks(r.PR)}
	}
	var notes []wording
	if r.Merge != nil {
		notes = []wording{r.Merge.wording()}
	}
	notes = append(notes, r.Notes...)
	return []wording{
		statusField: shortened(string(r.Task.Status())),
		workerField: r.Call.wording(),
		prField:     pr,
		modelField:  same(r.Task.Model()),
		effortField: same(r.Task.Effort()),
		notesField:  joinNotes(notes),
	}
}
