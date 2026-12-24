package main

// The live view of a task's calls: what the running call does, as it does it,
// and what the task waits on between calls. It only reads, so it works whether
// or not a driver runs the task. No command opens it yet:
// plans/worker-state-machine.md says when crew attach will.

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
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

	place    taskPlace
	call     Record     // the call it follows; its ID is "" before the first
	said     callOutput // what that call has written
	logRead  int64      // how much of drive.log it has read
	shown    callTranscript
	problems []string // why it couldn't read all there is, at the latest beat

	width, height int
	lines         []string // the transcript's, and where the task stands
	top           int      // the first line on the screen
	atEnd         bool     // it stays at the end as lines come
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
		m.width, m.height = max(1, msg.Width), msg.Height
		m.layOut()
	case tea.MouseWheelMsg:
		switch msg.Button {
		case tea.MouseWheelUp:
			m.scroll(-wheelStep)
		case tea.MouseWheelDown:
			m.scroll(wheelStep)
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
// lines. It opens on the task's last call.
//
// The records say what order the calls come in, but not when crew's lines came.
// So those go before a call that starts, and otherwise after what the calls did.
func (m *attachView) read() {
	m.problems = nil
	defer m.layOut()
	place, err := m.d.current()
	if err != nil {
		m.problem(err)
		return
	}
	m.place = place
	calls := slices.DeleteFunc(inOrder(place.records), func(r Record) bool { return r.Called() == nil })
	from := slices.IndexFunc(calls, func(r Record) bool { return r.ID == m.call.ID })
	if from < 0 {
		from = max(0, len(calls)-1)
	}
	for _, call := range calls[from:] {
		if call.ID != m.call.ID {
			// On opening, the lines so far may be about the wait since the last
			// call, so they go before it only when it's running.
			if m.call.ID != "" || place.open != nil {
				m.readCrewsLines()
			}
			m.call, m.said = call, callOutput{}
			m.shown.newCall(m.heading())
		}
		m.readCall()
	}
	m.readCrewsLines()
}

// readCall adds what the call has done since the last read. A call that has
// written nothing yet has no output file.
func (m *attachView) readCall() {
	events, err := m.said.next(m.d.agent, m.d.spec(m.call))
	if !errors.Is(err, fs.ErrNotExist) {
		m.problem(err)
	}
	for _, e := range events {
		m.shown.tell(e)
	}
}

// readCrewsLines adds the whole lines crew has written in drive.log since the
// last read.
func (m *attachView) readCrewsLines() {
	f, err := os.Open(m.d.driveLog())
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		m.problem(err)
		return
	}
	defer f.Close()
	if _, err = f.Seek(m.logRead, io.SeekStart); err != nil {
		m.problem(err)
		return
	}
	b, err := io.ReadAll(f)
	m.problem(err)
	whole := b[:bytes.LastIndexByte(b, '\n')+1]
	m.logRead += int64(len(whole))
	m.shown.crewSaid(string(whole))
}

func (m *attachView) problem(err error) {
	if err != nil {
		m.problems = append(m.problems, "crew couldn't read all there is to show: "+err.Error())
	}
}

// heading says which call the lines under it are from, and where its output is
// when that's not here.
func (m *attachView) heading() string {
	called := m.call.Called()
	heading := fmt.Sprintf("Call %s: the %s, for %s, at %s", m.call.ID, called.Role, m.stepOf(called), m.call.At.Local().Format(logTime))
	if called.Host != m.d.Host {
		heading += fmt.Sprintf(". It ran on %s, and what it wrote is there", called.Host)
	}
	return heading
}

// stepOf names the step the call was made in.
func (m *attachView) stepOf(called *Called) string {
	for _, r := range m.place.records {
		if r.ID == called.Step && r.Stepped() != nil {
			return r.Stepped().Step
		}
	}
	return "a step no longer on record"
}

// topLine says which step the task is in, how long its call has run, and the
// context and cost so far. The agent gives those only as each turn ends, so it
// says as of when they are.
func (m *attachView) topLine() string {
	if m.place.step == nil {
		return m.d.task.ID()
	}
	top := m.d.task.ID() + " · " + m.place.step.Name() + " · "
	called := m.call.Called()
	if called == nil {
		return top + "no call yet"
	}
	if m.place.open == nil {
		end, _ := endOf(m.place.records, m.call.ID)
		ended := end.CallEnded()
		return top + "last call ran for " + ranFor(m.call.At, cmp.Or(ended.LastActive, end.At)) + spent(ended.Usage, "")
	}
	top += "call has run for " + ranFor(m.call.At, m.now())
	if m.said.last != nil {
		return top + spent(spentAlone(m.place.records, called.Session, m.said.last.Usage), " as of the end of its last turn")
	}
	if last, ok := contextFrom(m.place.records, called.Session); ok {
		return top + fmt.Sprintf(" · %s as of %s, when its session's last call ended · its cost comes when its first turn ends",
			contextOf(last.CallEnded().Usage), last.At.Local().Format(logTime))
	}
	return top + " · its context and cost come when its first turn ends"
}

// ranFor is how long a call that started at start ran, or has run: "12m4s".
func ranFor(start, end time.Time) string {
	return max(0, end.Sub(start)).Truncate(time.Second).String()
}

// spent is a call's context and cost, for the top line, and as of when.
func spent(u agent.Usage, asOf string) string {
	if u.Total().Tokens() == 0 {
		return " · it reported no context or cost"
	}
	return " · " + contextOf(u) + " · " + formatDollars(u.Total().Dollars) + asOf
}

func contextOf(u agent.Usage) string {
	return fmt.Sprintf("%dk tokens of context", (u.Context+500)/1000)
}

// standing says how the last call ended and what the task waits on, or nothing
// while a call runs.
func (m *attachView) standing() string {
	if m.place.step == nil || m.place.open != nil {
		return ""
	}
	if m.call.Called() == nil {
		return m.waitsOn()
	}
	end, _ := endOf(m.place.records, m.call.ID)
	how := "its call returned"
	if ended := end.CallEnded(); ended.Outcome != callReturned {
		how = howItEnded(*ended)
	}
	return fmt.Sprintf("At %s, %s.\n%s", m.stepOf(m.call.Called()), strings.TrimRight(how, ".\n"), m.waitsOn())
}

// waitsOn is what has to happen for the task to go on.
func (m *attachView) waitsOn() string {
	records, step := m.place.records, m.place.step
	if q, waits := questionOf(records, m.place.at); waits {
		if _, answer := answerTo(records, q.ID); answer == nil {
			return fmt.Sprintf("It waits on the %s to answer: %s", q.Question().For, q.Question().Text)
		}
	}
	switch step.(type) {
	case worker.Delivered, worker.Abandoned:
		return "The task has ended."
	case worker.WithUser:
		return "It waits on the user, who has its work to review."
	case worker.SplitChosen:
		return "It waits on the lead to open its pieces as tasks and abandon it."
	case worker.Stopped:
		return "It waits on the user, who stopped it, to release it."
	case worker.Caller:
		if m.place.kept != nil {
			return "Crew has still to do what that return asks for. Its last line above says what that waits on."
		}
		if why := m.d.mayCall(); why != nil {
			return "No call can start for " + step.Name() + ": " + why.Error() + "."
		}
	}
	return "Crew goes on from " + step.Name() + ". If something holds it up, its last line above says what."
}

// layOut draws the lines for the screen's width, and keeps the screen where it
// was, or at the end.
func (m *attachView) layOut() {
	m.lines = m.shown.lines(m.width)
	for _, said := range append([]string{m.standing()}, m.problems...) {
		if said != "" {
			m.lines = append(m.lines, "")
			m.lines = append(m.lines, (&entry{text: printable(said), style: boldText}).lines(m.width)...)
		}
	}
	m.scroll(0)
	if m.atEnd {
		m.scroll(len(m.lines))
	}
}

// scroll moves the screen by that many lines, and not past either end.
func (m *attachView) scroll(by int) {
	last := max(0, len(m.lines)-m.bodyHeight())
	m.top = min(max(0, m.top+by), last)
	if by != 0 {
		m.atEnd = m.top == last
	}
}

// head is the top line, on as many screen lines as it takes.
func (m *attachView) head() []string {
	return strings.Split(ansi.Wrap(m.topLine(), m.width, ""), "\n")
}

// bodyHeight is how many lines are on the screen between the head and the bar.
func (m *attachView) bodyHeight() int { return max(1, m.height-len(m.head())-1) }

func (m *attachView) View() tea.View {
	var screen []string
	for _, line := range m.head() {
		screen = append(screen, boldText.Render(line))
	}
	body := make([]string, m.bodyHeight())
	copy(body, m.lines[m.top:])
	screen = append(append(screen, body...), cutWithEllipsis("↑↓ scroll · end newest · q quit", m.width))
	v := tea.NewView(strings.Join(screen, "\n"))
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}
