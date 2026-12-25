package main

// The live view of a task's calls: what the running call does, as it does it,
// and what the task waits on between calls. It only reads, so it works whether
// or not a driver runs the task. No command opens it yet:
// plans/worker-state-machine.md says when crew attach will.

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
	return runView(newAttachView(c, t, a), opts...)
}

// attachView is the live view of a task's calls. Each beat reads what's new and
// adds it to the transcript.
type attachView struct {
	// d knows where the task is and where its calls write. The view only asks it:
	// it takes no driver lock and makes no move.
	d   driver
	now func() time.Time

	opened       bool // whether it has shown where the task is
	place        taskPlace
	last         Record     // the task's last call; its ID is "" before the first
	call         Record     // the call it follows: the last, once it has read those before
	output       callOutput // what it has read of that call's output
	logOffset    int        // how much of drive.log it has read
	transcript   callTranscript
	problems     []string // why it couldn't read all there is, at the latest beat
	lastProblems []string // and at the one before

	width, height int
	head          []string        // the top line, on as many screen lines as it takes
	lines         []string        // the transcript's
	top           int             // the first line on the screen
	atEnd         bool            // it stays at the end as lines come
	scrolledTo    transcriptPlace // where the first line was when last scrolled
}

func newAttachView(c *Crew, t Task, a agent.Agent) *attachView {
	m := &attachView{d: driver{Crew: c, task: t, agent: a}, now: time.Now, width: 80, height: 24, atEnd: true}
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
	case tea.KeyPressMsg:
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
		case "q", "ctrl+c":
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
// Crew's new lines go before a call that starts, and otherwise after what the
// calls did. As the view opens, which side of the last call they go on is told
// by when crew wrote them (firstMinuteAfter).
func (m *attachView) read() {
	m.lastProblems, m.problems = m.problems, nil
	defer m.layOut()
	place, err := m.d.current()
	if err != nil {
		m.problem(err)
		return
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
			lines := m.newCrewsLines()
			if !m.opened {
				lines = linesBefore(lines, m.firstMinuteAfter(call))
			}
			m.tellCrewsLines(lines)
			m.call, m.output = call, callOutput{}
			m.transcript.newCall(m.heading())
		}
		if !m.readCall() {
			break
		}
	}
	m.tellCrewsLines(m.newCrewsLines())
	m.transcript.stands(m.standing())
	m.opened = true
}

// follows is whether the call is the one the view follows.
func (m *attachView) follows(call Record) bool { return call.ID == m.call.ID }

// startOver empties the transcript, for the view to open afresh. What it can't
// read is then told again.
func (m *attachView) startOver() {
	m.call, m.output, m.logOffset = Record{}, callOutput{}, 0
	m.transcript, m.lastProblems = callTranscript{}, nil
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

// newCrewsLines are the whole lines crew has written in drive.log that aren't
// told yet. The file stays small: crew writes a line there now and then.
func (m *attachView) newCrewsLines() string {
	b, err := os.ReadFile(m.d.driveLog())
	m.problem(err)
	b = b[min(m.logOffset, len(b)):]
	return string(b[:bytes.LastIndexByte(b, '\n')+1])
}

// tellCrewsLines adds the first of the new lines, or all of them.
func (m *attachView) tellCrewsLines(lines string) {
	m.logOffset += len(lines)
	m.transcript.crewSaid(lines)
}

// firstMinuteAfter is the first minute whose lines in drive.log go after what
// the call did. The file tells no more than the minute. In the minute a call
// starts, crew writes on its way to the call, and is then held up by it. When
// the call ended in that minute too, what crew wrote may be about the wait since.
//
// It reads the records again, once drive.log has been read: crew records a
// call's end before it writes about the wait, so this finds the end behind any
// such line.
func (m *attachView) firstMinuteAfter(call Record) time.Time {
	records, err := m.d.task.Records()
	m.problem(err)
	started := call.At.Truncate(time.Minute)
	if end, ended := endOf(records, call.ID); ended && end.At.Truncate(time.Minute).Equal(started) {
		return started
	}
	return started.Add(time.Minute)
}

// linesBefore are drive.log's lines up to the first that crew wrote in that
// minute or later. A line with no time of its own goes with the one before it.
func linesBefore(lines string, minute time.Time) string {
	end := 0
	for line := range strings.Lines(lines) {
		wrote, err := time.ParseInLocation(logTime, line[:min(len(logTime), len(line))], time.Local)
		if err == nil && !wrote.Before(minute) {
			break
		}
		end += len(line)
	}
	return lines[:end]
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
	asked, waits := questionOf(m.place.records, m.place.at)
	if !waits {
		return Item{}, false
	}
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
	// the driver isn't in it, and its last line may be about something else.
	if m.logOffset > 0 {
		goesOn += " Its last line above may say what holds it up."
	}
	return goesOn
}

// layOut draws the top line and the lines for the screen's width, and keeps the
// screen where it was, or at the end.
func (m *attachView) layOut() {
	// An entry wraps its text to the width.
	m.head = (&entry{text: m.topLine(), style: boldText}).lines(m.width)
	m.lines = m.transcript.lines(m.width)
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

// bodyHeight is how many lines are on the screen between the head and the bar.
func (m *attachView) bodyHeight() int { return max(1, m.height-len(m.head)-1) }

func (m *attachView) View() tea.View {
	body := make([]string, m.bodyHeight())
	copy(body, m.lines[m.top:])
	screen := slices.Concat(m.head, body, []string{cutWithEllipsis("↑↓ scroll · end newest · q quit", m.width)})
	v := tea.NewView(strings.Join(screen, "\n"))
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}
