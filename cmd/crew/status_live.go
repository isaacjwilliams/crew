package main

// crew status's live view: the lines the plain text prints (reportLines), in a
// terminal, built again every few seconds, with folds the user opens and closes.
// Each line takes one screen line, cut short with … when it's too long. Task and
// goal lines are a table with its headings pinned at the top, or cards on a
// screen too narrow for it (status_table.go). Their notes are short there
// (status_wording.go), so a strip at the bottom words in full the cursor's
// line's notes and whatever its line cut, then gives a line to each piece of
// background work it waits on, named by a summary when it came with no
// description (background_summary.go).

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
)

// How often the live view builds its report from the ledger and what it last
// read, and how often it reads again: the sessions claude agents lists, the
// tasks' branches in git, the PRs on GitHub, the tick's service and, on a
// machine that doesn't run the crew, the ledger. A build starts no process, so
// it's cheap to run often. A beat every second starts whichever is due.
const (
	buildEvery        = 3 * time.Second
	listSessionsEvery = 15 * time.Second
	readBranchesEvery = 15 * time.Second
	readGitHubEvery   = 30 * time.Second
	readTickEvery     = 15 * time.Second
	pullLedgerEvery   = time.Minute
	beatEvery         = time.Second
	// Once the tick's time has come, its service is read more often, so the
	// bar soon shows the run, then the next one's time.
	readDueTickEvery = 2 * time.Second
)

// statusFeed is what crew status runs: pulling the ledger, listing the
// sessions, reading the tasks' branches, reading GitHub for the open PRs,
// reading the tick's service, and building a report from those reads. The
// live view runs each in the background, on its own, so one that hangs holds
// back none of the others. It also summarizes the background commands that
// came with no description, for its strip, opens a PR, for the o key, and runs
// crew tick, for the t key.
type statusFeed struct {
	pullLedger   func()
	listSessions func() *sessionList
	readBranches func() branchReads
	readPRs      func() prReads
	readTick     func() *tickRead
	// build's error says the shared settings couldn't be read again, so the
	// report went by the ones crew started with.
	build func(statusReads) (statusReport, error)
	// summarize is a few words on what a command does, or "" when none can
	// be had or ctx stops the call.
	summarize func(ctx context.Context, command string) string
	// openPR gets a PR to the computer the user is at, as far as a command
	// can, and says how it went (status_open_pr.go).
	openPR func(url string) prOpening
	// tick runs crew tick and returns once it ends (status_tick.go).
	tick func() error
}

// feedOf is crew status's feed for the scope it takes, one project or "" for
// all of them, holding as much of the others as o says. It reads GitHub and
// the branches for every project it holds in full: with othersInFull, that's
// all of them. Each read and build asks which projects those are, as they may
// change while the view is open. The view builds a report and reads the rest at once,
// so each has snapshots of its own.
func feedOf(c *Crew, scope string, o others, doneToo bool) statusFeed {
	forReport, forSessions, forBranches, forPRs := c.snapshots(), c.snapshots(), c.snapshots(), c.snapshots()
	readFor := func() []string {
		if o == othersInFull {
			return c.projects("")
		}
		return c.projects(scope)
	}
	return statusFeed{
		// No one waits on the live view's pull, so it has a pull's own limit
		// (it may run hooks): a pull slower than plain crew status allows
		// still lands.
		pullLedger:   func() { c.catchUpLedger(gitHookLimit) },
		listSessions: func() *sessionList { return forSessions().listSessions() },
		readBranches: func() branchReads { return forBranches().readBranches(readFor()) },
		readPRs:      func() prReads { return forPRs().readPRs(readFor()) },
		readTick: func() *tickRead {
			s, err := c.readTickService()
			return &tickRead{s, err}
		},
		summarize: c.commandSummary,
		build: func(reads statusReads) (statusReport, error) {
			// The shared settings are read again for each report, so a change
			// to crew.env shows while the view is open.
			now := forReport()
			s, err := sharedSettings(c.Home)
			if err == nil {
				now.Settings = s
			}
			return buildReport(now, c.projects(scope), o, doneToo, reads), err
		},
		openPR: c.openPR,
		tick:   c.runTick,
	}
}

// runOffScreen runs cmd with limit l and nothing it writes reaching the
// terminal, which the live view draws on. When cmd fails, what it wrote on
// stderr says why; when it's stopped at its limit, timedOut does. Its stderr is
// a file, which crew doesn't copy: gh may start a browser that keeps it open
// long after gh ends, and nothing waits for that.
func runOffScreen(t tools, cmd *exec.Cmd, l limit) error {
	stderr, err := os.CreateTemp("", "crew-stderr-")
	if err != nil {
		return err
	}
	defer os.Remove(stderr.Name())
	defer stderr.Close()
	cmd.Stdout, cmd.Stderr = nil, stderr // nil is /dev/null
	err = t.run(cmd, l)
	if err == nil || errors.As(err, new(timedOut)) {
		return err
	}
	said, _ := os.ReadFile(stderr.Name())
	return errors.New(cmp.Or(strings.TrimSpace(string(said)), err.Error()))
}

// watchStatus runs the live view until the user quits, and returns once any
// summary call still running has ended. Its beat comes from outside the view,
// so a beat with nothing due gives no command, and tests can beat it on their
// own clock without waiting a real second. Tests also give it options, for a
// program with no terminal.
func watchStatus(feed statusFeed, opts ...tea.ProgramOption) error {
	m := newLiveStatus(feed)
	defer m.summarizer.stop()
	return runView(m, opts...)
}

// runView runs a live view until the user quits, and sends it a beat every
// beatEvery.
func runView(m tea.Model, opts ...tea.ProgramOption) error {
	// The view has the terminal: a read it runs that times out shows only as
	// that read failing.
	defer quietStops()()
	// bubbletea takes Ctrl-C and TERM to quit the view, and restores the
	// terminal. The command then returns, and crew ends the view's calls as it
	// exits after any command.
	defer lendSignals(syscall.SIGINT, syscall.SIGTERM)()
	p := tea.NewProgram(m, opts...)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		t := time.NewTicker(beatEvery)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				p.Send(beat{})
			case <-stop:
				return
			}
		}
	}()
	_, err := p.Run()
	return err
}

// job is one of the view's background jobs: building the report, or one of the
// reads it's built from. It runs once at a time, at most every so often,
// unless it's asked for sooner.
type job struct {
	every   time.Duration
	running bool
	last    time.Time // when it last started; zero before the first time
	asked   bool      // wanted before its time (see ask)
}

// ask has the job start as soon as it isn't running: once it's done, if it is.
func (j *job) ask() { j.asked = true }

// starts says whether the job starts now, and marks it running if it does.
// One that's asked for while it runs starts once it's done.
func (j *job) starts(now time.Time) bool {
	if j.running || (!j.asked && now.Sub(j.last) < j.every) {
		return false
	}
	j.running, j.last, j.asked = true, now, false
	return true
}

// overdue: it's still running when it would have started again.
func (j job) overdue(now time.Time) bool { return j.running && now.Sub(j.last) >= j.every }

// liveStatus is the live view: the latest report's lines, which of them are on
// show, and the line the cursor is on.
type liveStatus struct {
	feed statusFeed
	now  func() time.Time
	// handOver gives the terminal to a program until it ends, then sends the
	// view what the callback makes of how it ended: tea.ExecProcess, or a
	// stand-in in a test.
	handOver func(*exec.Cmd, tea.ExecCallback) tea.Cmd
	// reads is what the reports are built from besides the ledger. Each is nil
	// before its first read ends, so the first reports say what isn't read
	// yet, until the read that ends builds another.
	reads statusReads

	building, listingSessions, readingBranches, readingGitHub, readingTick, pulling job

	lines   []statusLine // the latest report's; nil before the first
	builtAt time.Time
	// allPaused: every project in the latest report is paused. show sets it.
	allPaused bool
	// tickHealth is the bar's words for the tick's service in the latest
	// report: that it's stopped or failing, or nothing. show sets it.
	tickHealth string
	// runningTick: the tick t started is running.
	runningTick bool
	// settingsErr is why the latest report went by the settings crew started
	// with: the shared settings couldn't be read again.
	settingsErr error
	// summaries are the summaries of the background commands that came with
	// no description, by the command. Each is asked for once, the first time
	// a report has its command, and is "" until it's in, and for good when
	// none could be had.
	summaries map[string]string
	// summarizer asks for them, in calls that end when the view does.
	summarizer *summarizer
	// open is whether the user left a line open, by its key. A line the user
	// hasn't opened or closed is open unless the plain text folds it.
	open   map[string]bool
	shown  []shownLine // every line not under a closed one, in order
	cursor int         // the line it's on, in shown
	top    int         // how many screen lines of shown are above the screen
	// stripTop is how many lines of the strip's words the user scrolled above
	// it, on words too long for it; stripOf is the key of the line they're
	// about.
	stripTop int
	stripOf  string
	// said is what the view says of the last key, above the bar: what it did,
	// why it did nothing, or what went wrong. The next key the view takes
	// clears it; keys pressed over the legend leave it.
	said string
	// saidURL is a URL the view shows after said, on a line of its own, for
	// the user to select. When room is short, said is cut and the URL isn't.
	saidURL string
	// copying is the PR o waits to copy or show, while the terminal says
	// whether it can copy to the clipboard: nil when o waits on nothing.
	copying *prCopy
	// legendOpen is whether the legend of the view's keys covers the screen,
	// and legendTop how many of its lines are scrolled above it.
	legendOpen bool
	legendTop  int
	// typing is whether the user is typing a query after /, and typed what
	// they've typed of it. lastQuery is the last one they ran, which n runs
	// again (status_jump.go).
	typing    bool
	typed     string
	lastQuery string
	// table is the report's columns fitted to the screen, and inColumns whether
	// they fit; when they don't, each task and goal is a card. headings are
	// the table's, pinned at the top of the screen: none for cards.
	table         table
	inColumns     bool
	headings      []string
	width, height int
}

// shownLine is a line on show, with how deep it is in the tree, and how the
// screen draws it: on one line, or on more as a card.
type shownLine struct {
	statusLine
	depth int
	open  bool
	// marked is what the line is marked as asking of the user: its own ask,
	// and when it's closed, the most that any line hidden under it asks too.
	marked ask
	drawn  []string
}

// The messages the view's jobs and its beat send it.
type (
	beat           struct{}
	ledgerPulled   struct{}
	sessionsListed struct{ sessions *sessionList }
	branchesRead   struct{ branches branchReads }
	prsRead        struct{ reads prReads }
	tickReadEnded  struct{ read *tickRead }
	reportBuilt    struct {
		report      statusReport
		settingsErr error
	}
	summarized struct{ command, summary string }
	// pagerEnded: the user quit the pager showing a task, or the pager
	// failed, as err says.
	pagerEnded struct {
		taskID string
		pager  string
		err    error
	}
	// prOpened: how o went with the PR at url.
	prOpened struct {
		taskID, url string
		prOpening
	}
)

func newLiveStatus(feed statusFeed) *liveStatus {
	return &liveStatus{
		feed: feed, now: time.Now, handOver: tea.ExecProcess,
		building: job{every: buildEvery}, listingSessions: job{every: listSessionsEvery},
		readingBranches: job{every: readBranchesEvery}, readingGitHub: job{every: readGitHubEvery},
		readingTick: job{every: readTickEvery}, pulling: job{every: pullLedgerEvery},
		open: map[string]bool{}, summaries: map[string]string{}, summarizer: newSummarizer(feed.summarize),
		width: 80, height: 24,
	}
}

func (m *liveStatus) Init() tea.Cmd { return m.startDue() }

// startDue starts, in the background, each job that's due and not running.
func (m *liveStatus) startDue() tea.Cmd {
	now, feed := m.now(), m.feed
	var cmds []tea.Cmd
	if m.pulling.starts(now) {
		cmds = append(cmds, func() tea.Msg { feed.pullLedger(); return ledgerPulled{} })
	}
	if m.listingSessions.starts(now) {
		cmds = append(cmds, func() tea.Msg { return sessionsListed{feed.listSessions()} })
	}
	if m.readingBranches.starts(now) {
		cmds = append(cmds, func() tea.Msg { return branchesRead{feed.readBranches()} })
	}
	if m.readingGitHub.starts(now) {
		cmds = append(cmds, func() tea.Msg { return prsRead{feed.readPRs()} })
	}
	if m.readingTick.starts(now) {
		cmds = append(cmds, func() tea.Msg { return tickReadEnded{feed.readTick()} })
	}
	if m.building.starts(now) {
		reads := m.reads
		cmds = append(cmds, func() tea.Msg {
			r, err := feed.build(reads)
			return reportBuilt{r, err}
		})
	}
	return tea.Batch(cmds...)
}

// summarizeNew asks, each on its own, for a summary of every background
// command on lines that came with no description and hasn't been asked about,
// so one that hangs holds back nothing else.
func (m *liveStatus) summarizeNew(lines []statusLine) tea.Cmd {
	var cmds []tea.Cmd
	for _, l := range lines {
		for _, p := range l.background {
			if p.description != "" || p.command == "" {
				continue // its call named it already, or there's nothing to summarize
			}
			if _, asked := m.summaries[p.command]; asked {
				continue
			}
			m.summaries[p.command] = ""
			summarizer, command := m.summarizer, p.command
			cmds = append(cmds, func() tea.Msg { return summarized{command, summarizer.commandSummary(command)} })
		}
		cmds = append(cmds, m.summarizeNew(l.kids))
	}
	return tea.Batch(cmds...)
}

// readEnded marks a pull or a read done, and asks for a build to show what it
// brought in.
func (m *liveStatus) readEnded(j *job) tea.Cmd {
	j.running = false
	m.building.ask()
	return m.startDue()
}

// Update starts a build as soon as a pull or a read ends, so what it brought in
// shows at once; the beat starts each job again when it's due.
func (m *liveStatus) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.layOut()
		m.scroll()
	case beat:
		m.readingTick.every = m.tickReadEvery()
		return m, m.startDue()
	case ledgerPulled:
		return m, m.readEnded(&m.pulling)
	case sessionsListed:
		m.reads.sessions = msg.sessions
		return m, m.readEnded(&m.listingSessions)
	case branchesRead:
		m.reads.branches = msg.branches
		return m, m.readEnded(&m.readingBranches)
	case prsRead:
		m.reads.prs = msg.reads
		return m, m.readEnded(&m.readingGitHub)
	case tickReadEnded:
		m.reads.tick = msg.read
		return m, m.readEnded(&m.readingTick)
	case reportBuilt:
		m.building.running = false
		m.settingsErr = msg.settingsErr
		m.show(msg.report, m.building.last)
		return m, tea.Batch(m.startDue(), m.summarizeNew(m.lines))
	case summarized:
		m.summaries[msg.command] = msg.summary
	case pagerEnded:
		// Back from the pager, the view carries on as it was, and says why
		// if the pager failed.
		if msg.err != nil {
			m.say("couldn't show " + msg.taskID + ": " + pagerFailure(msg.pager, msg.err))
		}
	case tickRan:
		return m, m.afterTick(msg.err)
	case prOpened:
		return m, m.opened(msg)
	case tea.CapabilityMsg, uv.PrimaryDeviceAttributesEvent, terminalSilent:
		return m, m.heard(msg)
	case tea.KeyPressMsg:
		// What the view says lasts until the next key, but the keys pressed
		// over the legend leave it to be read once the legend closes.
		if !m.legendOpen {
			m.clearSaid()
		}
		return m, m.press(msg)
	case tea.PasteMsg:
		m.pasteIntoQuery(msg.Content)
	case tea.MouseWheelMsg:
		switch msg.Button {
		case tea.MouseWheelUp:
			m.wheel(-1)
		case tea.MouseWheelDown:
			m.wheel(1)
		}
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft && !m.legendOpen {
			m.click(msg.X, msg.Y)
		}
	}
	return m, nil
}

// show puts a new report on screen, with the cursor on the line it was on, or
// as near to where it was as there's a line, when that one's gone. The screen
// doesn't move: the first line on it that's still in the report stays at the
// same screen line, as far as the report's end allows, wherever the cursor is.
func (m *liveStatus) show(r statusReport, at time.Time) {
	m.allPaused = r.allPaused()
	m.tickHealth = r.Tick.live
	m.showLines(reportLines(r), at)
}

// showLines is show for a report that's already lines, so a test can change
// the lines on show and put them back.
func (m *liveStatus) showLines(lines []statusLine, at time.Time) {
	var key string
	if l, ok := m.current(); ok {
		key = l.key
	}
	onScreen := m.rows()
	m.lines, m.builtAt = lines, at
	m.layOut()
	i := m.indexOf(key)
	if i < 0 {
		i = m.cursor
	}
	m.setCursor(i)
	// Put the first old row that's still in the report back at its screen line,
	// and the screen no further than the report's end.
	for _, row := range onScreen {
		if j := m.indexOf(row.key); j >= 0 {
			m.top = m.drawnHeight(0, j) - row.at
			break
		}
	}
	m.top = max(0, min(m.top, m.lastTop()))
}

// screenRow is a line on the screen, with the screen line it starts on,
// counted from the top of the screen: negative when it starts above it.
type screenRow struct {
	key string
	at  int
}

// rows are the lines on the screen, in order.
func (m *liveStatus) rows() []screenRow {
	var rows []screenRow
	start, bottom := 0, m.top+m.bodyHeight()
	for _, l := range m.shown {
		end := start + len(l.drawn)
		if end > m.top && start < bottom {
			rows = append(rows, screenRow{l.key, start - m.top})
		}
		start = end
	}
	return rows
}

// lastTop is the top of the last screenful: the screen that ends with the
// report's last line, or at 0 when the report fits.
func (m *liveStatus) lastTop() int {
	return max(0, m.drawnHeight(0, len(m.shown))-m.bodyHeight())
}

// indexOf is where the line with this key is in shown, or -1.
func (m *liveStatus) indexOf(key string) int {
	return slices.IndexFunc(m.shown, func(l shownLine) bool { return l.key == key })
}

// toggle opens the line the cursor is on, or closes it.
func (m *liveStatus) toggle() {
	if l, ok := m.current(); ok {
		m.setOpen(!l.open)
	}
}

// refresh lists the sessions, reads the branches, GitHub and the tick's service,
// and pulls the ledger, now. A read or pull under way may have started before
// what the user wants to see, so another follows it. Each builds when it ends.
func (m *liveStatus) refresh() tea.Cmd {
	m.listingSessions.ask()
	m.readingBranches.ask()
	m.readingGitHub.ask()
	m.readingTick.ask()
	m.pulling.ask()
	return m.startDue()
}

// showTask opens what crew show prints for the cursor's task in the user's
// pager, which has the terminal until the user quits it. The pager is $PAGER,
// or less when that's unset or empty. It runs through sh, as git runs it,
// since PAGER often holds arguments (less -R). press runs it only on a task's
// line.
func (m *liveStatus) showTask() tea.Cmd {
	l, _ := m.current()
	id := l.task.ID()
	text, err := shownTask(l.task.Path)
	if err != nil {
		m.say("couldn't show " + id + ": " + err.Error())
		return nil
	}
	// The pager reads the text on stdin. handOver gives it the terminal on
	// stdout and stderr, as git does: some pagers (more, vim -) read the
	// user's keys from stderr.
	command := cmp.Or(os.Getenv("PAGER"), "less")
	pager := exec.Command("sh", "-c", command)
	pager.Stdin = strings.NewReader(text)
	return m.handOver(pager, func(err error) tea.Msg { return pagerEnded{id, command, err} })
}

// openPR gets the cursor's task's PR to the computer the user is at, in the
// background, and the view says how. press runs it only on the line of a task
// with a PR.
func (m *liveStatus) openPR() tea.Cmd {
	l, _ := m.current()
	id, url, open := l.task.ID(), l.task.PR(), m.feed.openPR
	return func() tea.Msg { return prOpened{id, url, open(url)} }
}

// pagerFailure says what went wrong with the pager command, in a line. What
// the pager wrote is behind the view, on the terminal's main screen.
func pagerFailure(command string, err error) string {
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 127 {
		return command + ": command not found" // sh's exit code when it can't find the command
	}
	return command + ": " + err.Error()
}

// say puts words in the lines above the bar. A cursor's line on the screen
// stays on it, though the words take room; one the wheel took off the screen
// stays off it, so the screen stays where the user put it.
func (m *liveStatus) say(words string) { m.sayWithURL(words, "") }

// sayWithURL says words, then shows url after them, on lines of its own.
func (m *liveStatus) sayWithURL(words, url string) {
	onScreen := m.shows(m.cursorSpan())
	m.said, m.saidURL = words, url
	if onScreen {
		m.scroll()
	} else {
		m.top = min(m.top, m.lastTop())
	}
}

// clearSaid takes the words above the bar away. The screen stays where it is,
// unless that would leave room empty under the report's last line.
func (m *liveStatus) clearSaid() {
	m.said, m.saidURL = "", ""
	m.top = min(m.top, m.lastTop())
}

func (m *liveStatus) current() (shownLine, bool) {
	if m.cursor < 0 || m.cursor >= len(m.shown) {
		return shownLine{}, false
	}
	return m.shown[m.cursor], true
}

func (m *liveStatus) moveTo(i int) {
	m.setCursor(i)
	m.scroll()
}

// setCursor puts the cursor on line i. The strip starts at the top of another
// line's words, and keeps its place in the same line's from one report to the
// next.
func (m *liveStatus) setCursor(i int) {
	m.cursor = max(0, min(i, len(m.shown)-1))
	if l, _ := m.current(); l.key != m.stripOf {
		m.stripTop, m.stripOf = 0, l.key
	}
}

// setOpen opens or closes the line the cursor is on, if it has lines under it,
// and keeps the cursor's line on the screen.
func (m *liveStatus) setOpen(open bool) {
	if m.fold(open) {
		m.scroll()
	}
}

// fold opens or closes the line the cursor is on, if it has lines under it,
// and says whether it did. The screen stays where it is.
func (m *liveStatus) fold(open bool) bool {
	l, ok := m.current()
	if !ok || len(l.kids) == 0 {
		return false
	}
	m.open[l.key] = open
	m.layOut()
	return true
}

// closeOrUp closes the line the cursor is on or, when it's closed already or
// has nothing under it, goes up to the line it's under.
func (m *liveStatus) closeOrUp() {
	l, ok := m.current()
	if !ok {
		return
	}
	if l.open {
		m.setOpen(false)
	} else if i := m.above(m.cursor); i >= 0 {
		m.moveTo(i)
	}
}

// above is where the line that the line at i is under is on show, or -1 for a
// line at the top.
func (m *liveStatus) above(i int) int {
	for j := i - 1; j >= 0; j-- {
		if m.shown[j].depth < m.shown[i].depth {
			return j
		}
	}
	return -1
}

// layOut works out which lines are on show, every one not under a closed one,
// and draws them for the screen.
func (m *liveStatus) layOut() {
	m.shown = m.shown[:0]
	var add func(lines []statusLine, depth int)
	add = func(lines []statusLine, depth int) {
		for _, l := range lines {
			open := m.isOpen(l)
			marked := l.asks
			if !open {
				marked = l.asksInAll()
			}
			m.shown = append(m.shown, shownLine{statusLine: l, depth: depth, open: open, marked: marked})
			if open {
				add(l.kids, depth+1)
			}
		}
	}
	add(m.lines, 0)
	m.table, m.inColumns = measure(m.lines, indentWidth, true).fit(m.treeWidth())
	m.headings = nil
	if m.inColumns && slices.ContainsFunc(m.lines, statusLine.hasRows) {
		m.headings = []string{m.table.row(strings.Repeat(" ", indentWidth(1)), headings())}
	}
	for i, l := range m.shown {
		m.shown[i].drawn = m.draw(l)
	}
}

// draw is how the screen shows a line beside its mark: a task or a goal as a
// row of the table or as a card, and any other line on one line, cut to fit.
func (m *liveStatus) draw(l shownLine) []string {
	switch {
	case !l.hasFields():
		return []string{cutWithEllipsis(l.indent()+l.liveHead(), m.treeWidth())}
	case m.inColumns:
		return []string{m.table.row(l.indent(), l.statusLine)}
	}
	return card(l.indent(), l.statusLine, m.treeWidth())
}

// cuts are the values draw cuts short on l's line, in full. A card cuts only its
// head.
func (m *liveStatus) cuts(l shownLine) []string {
	width := m.treeWidth()
	switch {
	case l.hasFields() && m.inColumns:
		return m.table.cuts(l.indent(), l.statusLine)
	case l.hasFields() && lipgloss.Width(cardHead(l.indent(), l.statusLine, width)) > width,
		!l.hasFields() && lipgloss.Width(l.indent()+l.head) > width:
		return []string{l.head}
	}
	return nil
}

// treeWidth is the room the lines get beside their marks.
func (m *liveStatus) treeWidth() int { return max(0, m.width-markWidth) }

// isOpen is whether the lines under l are on show: as the user left it, or
// unless the plain text folds it. A line with nothing under it is never open.
func (m *liveStatus) isOpen(l statusLine) bool {
	open, ok := m.open[l.key]
	if !ok {
		open = !l.folded
	}
	return open && len(l.kids) > 0
}

// bodyHeight is how many screen lines the report's lines get: the screen less
// the headings, the strip, what the view says and the bar under them. It's at
// least 1, so a short screen still shows the cursor's line.
func (m *liveStatus) bodyHeight() int {
	return max(1, m.height-1-len(m.headings)-len(m.strip())-len(m.saying()))
}

// spareRows is how many screen lines are left beside the headings, a line of
// the report and the bar. What the view says takes as many of them as it
// needs, and the strip the rest.
func (m *liveStatus) spareRows() int { return m.height - len(m.headings) - 2 }

// saying is the lines above the bar that say what the view said, wrapped to
// the screen, then its URL: none when it has nothing to say. They take no more
// than the spare rows, so the cursor's line and the bar stay on the screen.
// The words give way first, their last line cut short with … when more
// follow, so the URL stays whole.
func (m *liveStatus) saying() []string {
	room := m.spareRows()
	if m.said == "" || room < 1 {
		return nil
	}
	wrapped := func(s string) []string { return strings.Split(lipgloss.Wrap(s, max(1, m.width-1), ""), "\n") }
	if m.saidURL == "" {
		return firstRows(wrapped(m.said), room)
	}
	url := wrapped(m.saidURL)
	if room <= len(url) {
		return firstRows(url, room)
	}
	return append(firstRows(wrapped(m.said), room-len(url)), url...)
}

// strip is what it words of the cursor's line, between the report's lines and
// the bar. It leaves the report's lines at least one screen line. Words too long
// for it show from wordsTop, the last line cut short with … while more follow.
func (m *liveStatus) strip() []string {
	room := m.stripRoom()
	if room <= 0 {
		return nil
	}
	return firstRows(m.stripWords()[m.wordsTop():], room)
}

// firstRows are as many of lines as fit in room, the last cut short with …
// when more follow. The lines are wrapped a cell short of the screen, so …
// fits after any of them.
func firstRows(lines []string, room int) []string {
	if len(lines) > room {
		lines = lines[:room]
		lines[room-1] += "…"
	}
	return lines
}

// stripRoom is how many screen lines the strip may take: the spare rows what
// the view says leaves.
func (m *liveStatus) stripRoom() int { return m.spareRows() - len(m.saying()) }

// stripWords are the strip's lines for the cursor's line: each value the line
// cuts short, in full, then the line's notes, wrapped together; then a line
// for each piece of background work it waits on, cut short however long its
// words. They fit a cell short of the screen, so … fits after any of them. A
// line with none of these gets one empty line.
func (m *liveStatus) stripWords() []string {
	var words []string
	var background []backgroundPiece
	if l, ok := m.current(); ok {
		words = m.cuts(l)
		if l.hasFields() && l.fields[notesField].text != "" {
			words = append(words, l.fields[notesField].text)
		}
		background = l.background
	}
	width := max(1, m.width-1)
	var lines []string
	if len(words) > 0 {
		lines = strings.Split(lipgloss.Wrap(strings.Join(words, "  "), width, ""), "\n")
	}
	for _, p := range background {
		lines = append(lines, cutWithEllipsis(backgroundNote(headline(m.wordsFor(p))), width))
	}
	if len(lines) == 0 {
		return []string{""}
	}
	return lines
}

// wordsFor are the words the strip names a piece of background work by: its
// description, or else its command's summary once it's in, or else its
// command.
func (m *liveStatus) wordsFor(p backgroundPiece) string {
	return cmp.Or(p.description, m.summaries[p.command], p.command)
}

// headline is the first line of s that has words on it, as oneLine words it,
// and … after it when more lines with words follow.
func headline(s string) string {
	var first string
	for l := range strings.Lines(s) {
		switch l = oneLine(l); {
		case l == "":
		case first == "":
			first = l
		default:
			return first + " …"
		}
	}
	return first
}

// wordsTop is how many lines of the strip's words are above the strip: as many
// as the user scrolled, but no more than the strip needs to show the rest, and
// none when there's no strip.
func (m *liveStatus) wordsTop() int {
	if m.stripRoom() <= 0 {
		return 0
	}
	return max(0, min(m.stripTop, len(m.stripWords())-m.stripRoom()))
}

// drawnHeight is how many screen lines the shown lines from i to j take.
func (m *liveStatus) drawnHeight(i, j int) int {
	n := 0
	for _, l := range m.shown[i:j] {
		n += len(l.drawn)
	}
	return n
}

// cursorSpan is the screen lines the cursor's line takes, from start up to
// end, counted from the first shown line.
func (m *liveStatus) cursorSpan() (start, end int) {
	if m.cursor >= len(m.shown) {
		return 0, 0
	}
	start = m.drawnHeight(0, m.cursor)
	return start, start + len(m.shown[m.cursor].drawn)
}

// lineAt is the shown line that takes screen line n, counted from the first
// shown line.
func (m *liveStatus) lineAt(n int) int {
	for i, l := range m.shown {
		if n < len(l.drawn) {
			return i
		}
		n -= len(l.drawn)
	}
	return len(m.shown) - 1
}

// step moves the cursor one line up or down, and shows it. If none of the
// cursor's line is on the screen (the wheel took it off, or a click left its
// strip over it), that's all it does. Otherwise, going down, it first scrolls through a
// line taller than the screen, then through words too long for the strip; going
// up, it scrolls back through them the other way round.
func (m *liveStatus) step(by int) {
	start, end := m.cursorSpan()
	switch {
	case !m.shows(start, end):
		m.moveTo(m.cursor + by)
		return
	case by > 0 && end > m.top+m.bodyHeight():
		m.top++
	case by > 0 && m.stripRoom() > 0 && m.wordsTop()+m.stripRoom() < len(m.stripWords()):
		m.stripTop = m.wordsTop() + 1
	case by < 0 && m.wordsTop() > 0:
		m.stripTop = m.wordsTop() - 1
	case by < 0 && start < m.top:
		m.top--
	default:
		m.moveTo(m.cursor + by)
		return
	}
	m.scroll()
}

// page moves the screen a screenful up or down, and the cursor to the line on
// the screen line just past the old screen's edge, so every line shows on one
// screen or the next. The new screen starts or ends at that edge, as tall as
// the strip of the cursor's new line leaves it, so the cursor moves first.
func (m *liveStatus) page(by int) {
	edge := m.top + m.bodyHeight()
	if by < 0 {
		edge = m.top - 1
	}
	m.setCursor(m.lineAt(edge))
	if by < 0 {
		m.top = edge + 1 - m.bodyHeight()
	} else {
		m.top = edge
	}
	m.scroll()
}

// wheelStep is how many screen lines a turn of the mouse wheel scrolls.
const wheelStep = 3

// wheel scrolls the screen a turn up or down (by is -1 or 1), and not past
// either end. A turn is wheelStep lines, or the whole screen when that's less,
// so no line goes by unseen. The cursor and the strip stay as they are, even
// when the cursor's line goes off the screen. Over the legend, it scrolls the
// legend a line.
func (m *liveStatus) wheel(by int) {
	if m.legendOpen {
		m.scrollLegend(by)
		return
	}
	m.top = max(0, min(m.top+by*min(wheelStep, m.bodyHeight()), m.lastTop()))
}

// click puts the cursor on the line drawn at column x of screen line y, and
// opens or closes it when x is on its marker. Anything else on the screen,
// the headings, the strip, the bar and the room below the last line, is not
// a line, and does nothing. The screen stays where it is, whatever the new
// line's strip covers, except that it moves up to the report's end when a
// shorter strip or a folded line would leave room empty under the last line.
func (m *liveStatus) click(x, y int) {
	n := m.top + y - len(m.headings) // the screen line y, counted from the first shown line
	if y < len(m.headings) || y >= len(m.headings)+m.bodyHeight() || n >= m.drawnHeight(0, len(m.shown)) {
		return
	}
	i := m.lineAt(n)
	m.setCursor(i)
	// Only a line's first row has its marker.
	if n == m.drawnHeight(0, i) && x == m.markerColumn() {
		m.fold(!m.shown[i].open)
	}
	m.top = min(m.top, m.lastTop())
}

// markerColumn is the screen column of the cursor's line's fold marker, or -1
// when the line has none or the screen is too narrow to show it. It isn't
// always at the line's depth: a card leaves out the indent's spaces when it's
// short of room.
func (m *liveStatus) markerColumn() int {
	l := m.shown[m.cursor]
	if len(l.kids) == 0 {
		return -1
	}
	before, _, found := strings.Cut(l.drawn[0], l.marker())
	column := markWidth + lipgloss.Width(before)
	if !found || column >= m.width {
		return -1
	}
	return column
}

// shows is whether any of the screen lines from start to end, counted from the
// first shown line, is on the screen.
func (m *liveStatus) shows(start, end int) bool {
	return end > m.top && start < m.top+m.bodyHeight()
}

// scroll moves the screen as little as keeps the cursor's line on it: all of
// it when it fits, and otherwise as much as fits, the screen not leaving it.
// The screen never leaves room empty at the bottom while lines are above it.
func (m *liveStatus) scroll() {
	body := m.bodyHeight()
	m.top = max(0, min(m.top, m.lastTop()))
	// A cursor's line that fits stays all on screen: the screen starts between
	// end-body and start. One taller than the screen fills it: the screen
	// starts between start and end-body.
	start, end := m.cursorSpan()
	low, high := min(start, end-body), max(start, end-body)
	m.top = min(max(m.top, low), high)
}

// highlight shows the cursor's line reversed across the screen. A colored part
// of the line ends by resetting every style (lipgloss writes \x1b[m), which ends
// the reverse too, so it turns the reverse back on after each.
func highlight(line string, width int) string {
	const reset, reverse = "\x1b[m", "\x1b[7m"
	return lipgloss.NewStyle().Reverse(true).Width(width).Render(strings.ReplaceAll(line, reset, reset+reverse))
}

// View is the report, or the legend while it's open.
func (m *liveStatus) View() tea.View {
	screen := m.report()
	if m.legendOpen {
		screen = m.legend()
	}
	v := tea.NewView(strings.Join(screen, "\n"))
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

// report is the headings, the lines on show from the top, the strip, what the
// view says and the bar.
// Each line on show has its mark at the left edge. The cursor's line is
// highlighted across the screen, all of a card.
func (m *liveStatus) report() []string {
	body := m.bodyHeight()
	var screen []string
	for _, line := range m.headings {
		screen = append(screen, fit(noMark+line, m.width))
	}
	n := 0 // how many screen lines of shown come before this one
	for i, l := range m.shown {
		for j, line := range l.drawn {
			if n >= m.top && n < m.top+body {
				mark := noMark
				if j == 0 {
					mark = l.mark()
				}
				line = fit(mark+line, m.width)
				if i == m.cursor {
					line = highlight(line, m.width)
				}
				screen = append(screen, line)
			}
			n++
		}
	}
	for len(screen) < len(m.headings)+body {
		screen = append(screen, "")
	}
	screen = append(screen, m.strip()...)
	screen = append(screen, m.saying()...)
	return append(screen, fit(m.bar(), m.width))
}

// mark is what the screen shows at its left edge, beside the first of a
// line's drawn lines: the sign for what it's marked as asking of the user, or
// nothing.
func (l shownLine) mark() string {
	if s, ok := asksSigns[l.marked]; ok {
		return s.String() + " "
	}
	return noMark
}

// noMark is the room a mark takes, beside every other screen line, and
// markWidth is how many cells that is: a sign is one cell wide, then a space.
const (
	noMark    = "  "
	markWidth = 2
)

// indent is what goes before the line's head: two spaces for each level
// it's under, and a marker for whether it's open, closed, or has nothing under
// it.
func (l shownLine) indent() string {
	return strings.Repeat("  ", l.depth) + l.marker() + " "
}

// marker is ▾ for an open line, ▸ for a closed one, and a space for one with
// nothing under it.
func (l shownLine) marker() string {
	switch {
	case len(l.kids) == 0:
		return " "
	case l.open:
		return "▾"
	}
	return "▸"
}

// indentWidth is how wide a line's indent is at a depth: two spaces a level,
// then the fold marker and a space (shownLine.indent).
func indentWidth(depth int) int { return 2*depth + 2 }

// bar is the line at the bottom: how fresh the report is, when crew tick runs
// next, and the keys the cursor's line takes. While the user types a query,
// it's what they've typed so far, and the keys that end it.
func (m *liveStatus) bar() string {
	if m.typing {
		return m.barOf("jump to: "+m.typed, "enter jump  esc cancel")
	}
	state := "loading…"
	if m.lines != nil {
		state = "updated " + m.builtAt.Format("15:04:05")
	}
	if tick := m.tickWords(); tick != "" {
		state += ", " + tick
	}
	if m.readingGitHub.running {
		state += ", reading GitHub…"
	}
	if m.settingsErr != nil {
		state += ", on the settings crew started with: " + m.settingsErr.Error()
	}
	return m.barOf(state, m.barKeys())
}

// barOf lays out the bar: what it says, then its keys at the end. The keys show
// whole: what comes before them is cut short to leave them room.
func (m *liveStatus) barOf(says, keys string) string {
	keys = "   " + keys
	return cutWithEllipsis(says, max(0, m.width-lipgloss.Width(keys))) + keys
}

// tickWords is what the bar says of crew tick: that the tick t started is
// running, or that the service that runs it is stopped or failing, or how long
// until it runs the tick, counted in whole seconds rounded up, or why there's
// no time to count down to. Nothing of the service before the view has read
// it, when it couldn't, or while a read hangs, since what it last said may no
// longer hold. Each case below wins over the ones after it.
func (m *liveStatus) tickWords() string {
	read := m.reads.tick
	if m.runningTick {
		return "tick running"
	}
	if read == nil || read.err != nil || m.readingTick.overdue(m.now()) {
		return ""
	}
	t := read.service
	switch {
	case m.tickHealth != "": // stopped or failing, where this machine runs the crew
		return m.tickHealth
	case t.off != "": // another machine runs the crew, none does, or its units aren't installed
		return "tick disabled"
	case m.allPaused:
		return "tick paused"
	case t.ticking:
		return "tick running"
	case t.next.IsZero(): // launchd never says when a job runs next, and crew doesn't ask after a failed run
		return "tick on"
	}
	left := t.next.Sub(m.now())
	if left <= 0 {
		return "tick due"
	}
	seconds := int((left + time.Second - 1) / time.Second)
	return fmt.Sprintf("tick in %d:%02d", seconds/60, seconds%60)
}

// tickReadEvery is how often the view reads the tick's service now: every
// readDueTickEvery from the time it last gave until it gives the next, which it
// does once the run has ended, and every readTickEvery otherwise. A failing
// tick gives no time, so the view learns how its next run went within
// readTickEvery of its end.
func (m *liveStatus) tickReadEvery() time.Duration {
	if read := m.reads.tick; read != nil && read.err == nil {
		t := read.service
		if t.ticking || (!t.next.IsZero() && !m.now().Before(t.next)) {
			return readDueTickEvery
		}
	}
	return readTickEvery
}

// fit cuts a line to the screen's width: the bar, or a line indented past the
// width of a very narrow screen.
func fit(line string, width int) string {
	return lipgloss.NewStyle().MaxWidth(width).Render(line)
}
