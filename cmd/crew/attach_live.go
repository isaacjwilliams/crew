package main

// The live view of a task's calls: what the running call does, as it does it,
// and what the task waits on between calls. Watching only reads, so it works
// whether or not a driver runs the task. The view's keys steer the task too
// (attach_steering.go). No command opens it yet: plans/worker-state-machine.md
// says when crew attach will.

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// watchCalls shows t's calls until the user quits. a made them. Tests give it
// options, for a program with no terminal.
func (c *Crew) watchCalls(t Task, a agent.Agent, opts ...tea.ProgramOption) error {
	m := newAttachView(c, t, a)
	err := runView(m, opts...)
	if waiting := m.steering.waiting; waiting != "" {
		c.warn("the view closed before crew said what came of %q. Look at where the task is before you try again", waiting)
	}
	return err
}

// attachView is the live view of a task's calls. Each beat reads what's new and
// adds it to the transcript.
type attachView struct {
	// d knows where the task is and where its calls write. The view only asks it:
	// steering reaches the task's driver with a Crew of its own.
	d        driver
	now      func() time.Time
	steering steering

	opened       bool // whether it has shown where the task is
	place        taskPlace
	last         Record     // the task's last call; its ID is "" before the first
	call         Record     // the call it follows: the last, once it has read those before
	output       callOutput // what it has read of that call's output
	logOffset    int        // how much of drive.log it has read
	lastNote     string     // the last thing crew wrote there: a line that starts with its time, and any after it
	notedAt      time.Time  // when that was, by the file: its line gives only the minute, in local time
	transcript   callTranscript
	answers      []string // what came of each command, which is on no file to read again
	problems     []string // why it couldn't read all there is, at the latest beat
	lastProblems []string // and at the one before

	width, height int
	head          []string        // the top line, on as many screen lines as it takes
	lines         []string        // the transcript's
	foot          []string        // what steering says, above the bar
	top           int             // the first line on the screen
	atEnd         bool            // it stays at the end as lines come
	scrolledTo    transcriptPlace // where the first line was when last scrolled
}

func newAttachView(c *Crew, t Task, a agent.Agent) *attachView {
	d := driver{Crew: c, task: t, agent: a}
	m := &attachView{d: d, now: time.Now, steering: steering{d: d}, width: 80, height: 24, atEnd: true}
	m.read()
	return m
}

func (m *attachView) Init() tea.Cmd { return nil }

func (m *attachView) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case beat:
		m.read()
	case tea.WindowSizeMsg:
		width := max(1, msg.Width)
		m.top = m.transcript.lineOf(m.scrolledTo, width)
		m.width, m.height = width, msg.Height
		m.layOut()
	case tea.MouseWheelMsg:
		switch msg.Button {
		case tea.MouseWheelUp:
			m.scroll(-min(wheelStep, m.bodyHeight()))
		case tea.MouseWheelDown:
			m.scroll(min(wheelStep, m.bodyHeight()))
		}
	case steered:
		m.atEnd = true // the user waits for the answer, wherever they've scrolled to
		m.read(m.steering.answered(msg)...)
	case tea.PasteMsg:
		cmd := m.steering.paste(msg)
		m.layOut()
		return m, cmd
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		cmd, taken := m.steering.press(msg)
		m.layOut() // steering may take more lines now, or fewer
		if taken {
			return m, cmd
		}
		switch msg.String() {
		case "up", "k":
			m.scroll(-1)
		case "down", "j":
			m.scroll(1)
		case "pgup":
			m.scroll(-m.bodyHeight())
		case "pgdown":
			m.scroll(m.bodyHeight())
		case "home", "g":
			m.scroll(-len(m.lines))
		case "end", "G":
			m.scroll(len(m.lines))
		case "q":
			return m, tea.Quit
		}
	}
	return m, nil
}

// read adds what's new since the last read to the transcript: the rest of what
// the call it follows wrote, then each later call in turn, and crew's own
// lines. It opens on the task's last call. When the call it follows goes off the
// record, it opens afresh: the driver puts the records back when it can't commit
// them. While it can't read a call's output, it goes on to no later call.
//
// Crew's new lines go before a call it hasn't shown yet, and otherwise after what
// the calls did. So as the view opens, all that crew wrote before is above the
// last call, even what it wrote since that call.
//
// answer is what came of a command, if one has just ended. It goes after what the
// calls did until then, and before where the task stands.
func (m *attachView) read(answer ...string) {
	m.lastProblems, m.problems = m.problems, nil
	read := m.readCalls()
	m.transcript.crewSaid(answer...)
	m.answers = append(m.answers, answer...)
	if read {
		m.transcript.stands(m.standing())
	}
	m.layOut()
}

// readCalls adds what the calls and crew have written, and says whether it could read
// the task's records, which say what the calls are.
func (m *attachView) readCalls() bool {
	place, err := m.d.current()
	if err != nil {
		m.problem(err)
		return false
	}
	m.place = place
	calls := slices.DeleteFunc(inOrder(place.records), func(r Record) bool { return r.Called() == nil })
	m.last = Record{}
	if len(calls) > 0 {
		m.last = calls[len(calls)-1]
	}
	if m.call.ID != "" && !slices.ContainsFunc(calls, m.follows) {
		m.startOver()
	}
	for _, call := range m.toRead(calls) {
		if !m.follows(call) {
			m.tellCrewsLines()
			m.call, m.output = call, callOutput{}
			m.transcript.newCall(m.heading())
		}
		if !m.readCall() {
			break
		}
	}
	m.tellCrewsLines()
	m.opened = true
	return true
}

// follows is whether the call is the one the view follows.
func (m *attachView) follows(call Record) bool { return call.ID == m.call.ID }

// startOver empties the transcript, for the view to open afresh. What it can't
// read is then told again, and what came of the user's commands stays, at the top.
func (m *attachView) startOver() {
	m.call, m.output, m.logOffset = Record{}, callOutput{}, 0
	m.transcript, m.lastProblems = callTranscript{}, nil
	m.transcript.crewSaid(m.answers...)
	m.opened, m.atEnd = false, true
}

// toRead are the calls that may have something new to show: only the last as
// the view opens, and from then on the one it follows and each later one.
func (m *attachView) toRead(calls []Record) []Record {
	if !m.opened {
		return calls[max(0, len(calls)-1):]
	}
	// It follows none until the task's first call, and then they're all new.
	return calls[max(0, slices.IndexFunc(calls, m.follows)):]
}

// readCall adds what the call has done since the last read, and says whether it
// could read it.
func (m *attachView) readCall() bool {
	events, err := m.output.readEvents(m.d.agent, m.d.specToRead(m.place.records, m.call))
	for _, e := range events {
		m.transcript.tell(e)
	}
	return !m.problem(err)
}

// tellCrewsLines adds the whole lines crew has written in drive.log since it was
// last read. The file stays small: crew writes a line there now and then.
func (m *attachView) tellCrewsLines() {
	if log, err := os.Stat(m.d.driveLog()); err == nil { // before the read, so no note seems newer than it is
		m.notedAt = log.ModTime()
	}
	b, err := os.ReadFile(m.d.driveLog())
	m.problem(err)
	b = b[min(m.logOffset, len(b)):]
	lines := string(b[:bytes.LastIndexByte(b, '\n')+1])
	for line := range strings.Lines(lines) {
		if _, err := time.Parse(logTime, line[:min(len(logTime), len(line))]); err == nil {
			m.lastNote = ""
		}
		m.lastNote += line
	}
	m.logOffset += len(lines)
	m.transcript.crewSaid(lines)
}

// problem says whether err is one, and tells it once for as long as it lasts. A
// file that isn't there is no problem: nothing has been written to it yet.
func (m *attachView) problem(err error) bool {
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return false
	}
	why := "crew couldn't read all there is to show: " + err.Error()
	if !slices.Contains(m.lastProblems, why) && !slices.Contains(m.problems, why) {
		m.transcript.add("", entry{text: why, style: boldText})
	}
	m.problems = append(m.problems, why)
	return true
}

// heading says which call the lines under it are from, and where its output is
// when that's not here.
func (m *attachView) heading() string {
	called := m.call.Called()
	heading := fmt.Sprintf("Call %s: the %s, for %s, at %s", m.call.ID, roleName(string(called.Role)), stepOf(m.place.records, m.call).Step, m.call.At.Local().Format(logTime))
	if called.Host != m.d.Host {
		heading += fmt.Sprintf(". It ran on %s, and what it wrote is there", called.Host)
	}
	return heading
}

// topLine says which step the task is in, how long its call has run, and the
// context and cost so far. The agent gives those only as each turn ends, so it
// says as of when they are. A call with no end on record counts as running: the
// view can't tell when its driver has died.
func (m *attachView) topLine() string {
	if m.place.step == nil {
		return m.d.task.ID()
	}
	top := m.d.task.ID() + " · " + m.place.step.Name() + " · "
	called := m.last.Called()
	if called == nil {
		return top + "no call yet"
	}
	if m.place.open == nil {
		end := m.lastEnd()
		return top + "last call ran for " + ranFor(m.last.At, end.lastActive()) + usageText(end.CallEnded().Usage, "")
	}
	top += "call has run for " + ranFor(m.last.At, m.now())
	if called.Host != m.d.Host || !m.follows(m.last) {
		return top // its context and cost are in its output, which is on that host or not read yet
	}
	if m.output.last != nil {
		return top + usageText(spentAlone(m.place.records, called.Session, m.output.last.Usage), " as of the end of its last turn")
	}
	if last, ok := lastContextReport(m.place.records, called.Session); ok {
		return top + fmt.Sprintf(" · %s as of %s, when its session's last call ended · its cost comes when its first turn ends",
			contextSize(last.CallEnded().Usage.Context), last.lastActive().Local().Format(logTime))
	}
	return top + " · its context and cost come when its first turn ends"
}

// lastEnd is the end of the last call. There is one whenever a call was made
// and none is open.
func (m *attachView) lastEnd() Record {
	end, _ := endOf(m.place.records, m.last.ID)
	return end
}

// ranFor is how long a call that started at start ran, or has run: "12m4s".
func ranFor(start, end time.Time) string {
	return max(0, end.Sub(start)).Truncate(time.Second).String()
}

// usageText is a call's context and cost, for the top line, and as of when.
func usageText(u agent.Usage, asOf string) string {
	if u.Total().Tokens() == 0 {
		return " · it reported no context or cost"
	}
	return " · " + contextSize(u.Context) + " · " + formatDollars(u.Total().Dollars) + asOf
}

// standing says how the last call ended and what the task waits on, or nothing
// while a call runs.
func (m *attachView) standing() string {
	if m.place.step == nil || m.place.open != nil {
		return ""
	}
	if m.last.Called() == nil {
		return m.waitsOn()
	}
	how := "its call returned"
	if ended := m.lastEnd().CallEnded(); ended.Outcome != callReturned {
		how = howItEnded(*ended)
	}
	return fmt.Sprintf("At %s, %s.\n%s", stepOf(m.place.records, m.last).Step, strings.TrimRight(how, ".\n"), m.waitsOn())
}

// waitsOn is what has to happen for the task to go on.
func (m *attachView) waitsOn() string {
	if over := m.place.over; over != nil {
		return "The task has ended: " + over.why + "."
	}
	if q, ok := m.openQuestion(); ok {
		return fmt.Sprintf("It waits on the %s to answer: %s", roleName(q.WaitsOn()), q.Question().Text)
	}
	switch step := m.place.step.(type) {
	case worker.Delivered, worker.Abandoned:
		return "The task has ended."
	case worker.WithUser:
		return "It waits on the user, who has its work to review."
	case worker.WithReader:
		return "It waits on the " + roleName(step.Reader) + ", who has its report to read."
	case worker.SplitChosen:
		return "It waits on the " + roleName(m.whoOpensPieces()) + " to open its pieces as tasks and abandon it."
	case worker.Stopped:
		return "It waits on the user, who stopped it, to release it."
	}
	return m.crewGoesOn()
}

// openQuestion is the question the task's step waits on, while it has no answer.
func (m *attachView) openQuestion() (Item, bool) {
	asked, _ := questionOf(m.place.records, m.place.entry) // with no ID when it waits on none, so none matches
	questions := items(m.place.records, kindQuestion)
	i := slices.IndexFunc(questions, func(q Item) bool { return q.ID == asked.ID && q.Open() })
	if i < 0 {
		return Item{}, false
	}
	return questions[i], true
}

// whoOpensPieces is who the pieces of a chosen split wait on. The step doesn't
// name the question that asks for them, so it's the latest of that kind, which
// the lead may have handed on.
func (m *attachView) whoOpensPieces() string {
	asked := ofKind(items(m.place.records, kindQuestion), QuestionOpenPieces)
	if len(asked) == 0 {
		return leadOf(m.d.task)
	}
	return asked[len(asked)-1].WaitsOn()
}

// crewGoesOn says which step crew goes on from by itself, or what its next call
// waits for.
func (m *attachView) crewGoesOn() string {
	step := m.place.step
	goesOn := "Crew goes on from " + step.Name()
	if _, calls := step.(worker.Caller); calls {
		if m.place.kept != nil {
			goesOn += ", to do what that return asks for"
		} else if why := m.d.mayCall(); why != nil { // with no ledger lock: the next beat asks again
			return "The next call, for " + step.Name() + ", waits: " + why.Error() + "."
		}
	}
	goesOn += "."
	// Only drive.log tells what holds crew up, and not always: a fault that stops
	// the driver isn't in it, and its last note may be about something else. A
	// wait noted before the last call ended is over.
	if m.lastNote != "" && !m.notedAt.Before(m.lastEnd().At) {
		goesOn += " Its last note may say what holds it up: " + strings.TrimSpace(m.lastNote)
	}
	return goesOn
}

// layOut draws the top line, the lines and what steering says for the screen's
// width, and keeps the screen where it was, or at the end.
func (m *attachView) layOut() {
	// An entry wraps its text to the width.
	m.head = (&entry{text: m.topLine(), style: boldText}).lines(m.width)
	m.lines = m.transcript.lines(m.width)
	m.foot = m.steering.lines(m.width, m.height/2) // half the screen at most, so the transcript stays in view
	if m.atEnd {
		m.top = len(m.lines)
	}
	m.scroll(0)
}

// scroll moves the screen by that many lines, and keeps it within the
// transcript. Only a move of the user's sets the place the screen keeps: set
// again at each new width, it would drift.
func (m *attachView) scroll(by int) {
	last := max(0, len(m.lines)-m.bodyHeight())
	m.top = min(max(0, m.top+by), last)
	if by != 0 {
		m.atEnd = m.top == last
		m.scrolledTo = m.transcript.placeOf(m.top, m.width)
	}
}

// bodyHeight is how many of the transcript's lines are on the screen.
func (m *attachView) bodyHeight() int { return max(1, m.height-len(m.head)-len(m.foot)-1) }

// bar names the keys that do something now.
func (m *attachView) bar() string {
	keys := m.steering.keys()
	if !m.steering.takesAll() {
		keys = slices.Concat([]string{"↑↓ scroll", "end newest"}, keys, []string{"q quit"})
	}
	return cutWithEllipsis(strings.Join(keys, " · "), m.width)
}

func (m *attachView) View() tea.View {
	body := make([]string, m.bodyHeight())
	copy(body, m.lines[m.top:])
	screen := slices.Concat(m.head, body, m.foot, []string{m.bar()})
	v := tea.NewView(strings.Join(screen, "\n"))
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}
