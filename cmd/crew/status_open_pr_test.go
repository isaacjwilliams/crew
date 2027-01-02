package main

import (
	"bytes"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// wherever sets the variables that say where the live view runs, the
// developer's own aside: each of these and nothing else is set, to its value.
// go test inherits the shell's environment, which may be in Rex or over SSH.
func wherever(t *testing.T, set ...string) {
	t.Helper()
	for _, k := range []string{"REX_BLOCK", "SSH_CONNECTION", "SSH_TTY", "TMUX", "GH_BROWSER", "BROWSER"} {
		t.Setenv(k, "")
	}
	for _, kv := range set {
		if kv == "" {
			continue
		}
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
}

// atDesk is a desktop session: no Rex, no SSH, no tmux, and no browser the
// user chose.
func atDesk(t *testing.T) { t.Helper(); wherever(t) }

// The environments o tells apart, by what sets them.
var (
	inRex      = []string{"REX_BLOCK=b1"}
	overSSH    = []string{"SSH_CONNECTION=100.64.0.2 50000 100.64.0.1 22", "SSH_TTY=/dev/pts/3"}
	inTmuxPane = []string{"TMUX=/tmp/tmux-1000/default,1234,0"}
)

const realPR = "https://github.com/isaacjwilliams/crew/pull/264"

// openingCrew is a crew whose gh knows realPR, with nothing but the fakes.
func openingCrew(t *testing.T) *Crew {
	t.Helper()
	f := newFakes(t)
	f.gh.PRs = []fakePR{{URL: realPR, State: "OPEN"}}
	return &Crew{tools: tools{toolset: f}}
}

// o gets the PR to the computer the user is at: gh at a desk, Rex in a Rex
// pane, and over SSH nothing that could start a browser on this machine.
// Under tmux, the session says whether it was last attached over SSH, and the
// pane's own variables say only when it keeps no SSH_CONNECTION.
func TestOpenPRGoesByWhereTheViewRuns(t *testing.T) {
	const client = "100.64.0.2 50000 100.64.0.1 22"
	for _, tc := range []struct {
		name string
		env  []string
		tmux fakeTmux
		ran  []string
		want prOpening
	}{
		{name: "at a desk", ran: []string{"gh pr view " + realPR + " --web"}, want: prOpening{by: openedByGh}},
		{name: "in Rex", env: inRex, ran: []string{"gh config get browser", "rex open --autostart=false " + realPR},
			want: prOpening{by: openedByRex}},
		{name: "in Rex under tmux", env: slices.Concat(inRex, inTmuxPane), ran: []string{"gh config get browser", "rex open --autostart=false " + realPR},
			want: prOpening{by: openedByRex, underTmux: true}},
		{name: "over SSH", env: overSSH[:1], ran: []string{"gh config get browser"}, want: prOpening{by: notOpened}},
		{name: "over SSH with only a tty", env: overSSH[1:], ran: []string{"gh config get browser"}, want: prOpening{by: notOpened}},
		{name: "in tmux started over SSH", env: slices.Concat(overSSH, inTmuxPane), tmux: fakeTmux{SSHConnection: client},
			ran: []string{"tmux show-environment SSH_CONNECTION", "gh config get browser"}, want: prOpening{by: notOpened, underTmux: true}},
		{name: "in tmux started here, attached over SSH", env: inTmuxPane, tmux: fakeTmux{SSHConnection: client},
			ran: []string{"tmux show-environment SSH_CONNECTION", "gh config get browser"}, want: prOpening{by: notOpened, underTmux: true}},
		{name: "in tmux at a desk", env: inTmuxPane,
			ran: []string{"tmux show-environment SSH_CONNECTION", "gh pr view " + realPR + " --web"}, want: prOpening{by: openedByGh}},
		{name: "in tmux started over SSH, attached here since", env: slices.Concat(overSSH, inTmuxPane),
			ran: []string{"tmux show-environment SSH_CONNECTION", "gh pr view " + realPR + " --web"}, want: prOpening{by: openedByGh}},
		{name: "in tmux started over SSH, keeping no SSH_CONNECTION", env: slices.Concat(overSSH, inTmuxPane), tmux: fakeTmux{KeepsNone: true},
			ran: []string{"tmux show-environment SSH_CONNECTION", "gh config get browser"}, want: prOpening{by: notOpened, underTmux: true}},
		{name: "in tmux started here, keeping no SSH_CONNECTION", env: inTmuxPane, tmux: fakeTmux{KeepsNone: true},
			ran: []string{"tmux show-environment SSH_CONNECTION", "gh pr view " + realPR + " --web"}, want: prOpening{by: openedByGh}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wherever(t, tc.env...)
			c := openingCrew(t)
			fakesOf(c).tmux = tc.tmux
			got := c.openPR(realPR)
			if got != tc.want {
				t.Errorf("o went %+v, want %+v", got, tc.want)
			}
			if ran := fakesOf(c).ran; !slices.Equal(ran, tc.ran) {
				t.Errorf("o ran %q, want %q", ran, tc.ran)
			}
		})
	}
}

// A browser the user chose, in any of the places gh looks, opens the PR in
// Rex and over SSH alike.
func TestOpenPRGoesToTheBrowserTheUserChose(t *testing.T) {
	for _, where := range []struct {
		name string
		env  []string
	}{{"in Rex", inRex}, {"over SSH", overSSH}} {
		for _, chosen := range []struct {
			name, env, config string
		}{{"GH_BROWSER", "GH_BROWSER=firefox", ""}, {"gh's config", "", "firefox"}, {"BROWSER", "BROWSER=firefox", ""}} {
			t.Run(where.name+" with "+chosen.name, func(t *testing.T) {
				wherever(t, append(slices.Clone(where.env), chosen.env)...)
				c := openingCrew(t)
				fakesOf(c).gh.Browser = chosen.config
				if got := c.openPR(realPR); got != (prOpening{by: openedByGh}) {
					t.Errorf("o went %+v, want it opened by gh", got)
				}
				if opened := fakesOf(c).gh.Opened; !slices.Equal(opened, []string{realPR}) {
					t.Errorf("gh opened %q, want %s", opened, realPR)
				}
				if ran := fakesOf(c).ran; slices.ContainsFunc(ran, func(r string) bool { return strings.HasPrefix(r, "rex") }) {
					t.Errorf("o ran %q, want no rex", ran)
				}
			})
		}
	}
}

// longURLView is the live view of actionsLedger's p, with the cursor on a task
// whose PR is realPR, opening PRs as o does, where env says.
func longURLView(t *testing.T, env ...string) (*liveStatus, *Crew) {
	t.Helper()
	wherever(t, env...)
	c := actionsLedger(t)
	reportTask(t, c, "p", "020-long-url", false, "status: pr-open", "base: main", "branch: agent/long-url", "pr: "+realPR)
	m := liveOn(liveReport(c, "p"))
	m.feed.openPR = c.openPR
	openAll(m)
	goTo(t, m, "020-long-url")
	return m, c
}

// In a Rex pane, o says Rex opened the PR, with its URL.
func TestLiveStatusSaysRexOpenedThePR(t *testing.T) {
	m, _ := longURLView(t, inRex...)
	settle(m, press(m, "o"))
	if want := "opened 020-long-url's PR through Rex: " + realPR; m.said != want {
		t.Errorf("o in Rex says %q, want %q", m.said, want)
	}
}

// Where Rex can't open the PR, the view says why in a line, then shows the URL
// as it does over SSH when the terminal says nothing.
func TestLiveStatusSaysWhyRexCouldntOpenThePR(t *testing.T) {
	waitForAnswers(t, 10*time.Millisecond)
	for _, tc := range []struct {
		name   string
		rex    fakeRex
		reason string
	}{
		{"no rex here", fakeRex{Missing: true}, `exec: "rex": executable file not found in $PATH`},
		{"no server", fakeRex{Fails: "Error: connecting to Rex server: probing https://127.0.0.1:1: connection refused\n" +
			"probing http://127.0.0.1:1: connection refused\n"},
			"connecting to Rex server: probing https://127.0.0.1:1: connection refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, c := longURLView(t, inRex...)
			fakesOf(c).rex = tc.rex
			settle(m, press(m, "o"))
			want := "Rex couldn't open 020-long-url's PR: " + tc.reason +
				". Your terminal didn't say it can copy to the clipboard, so here's its URL:"
			if m.said != want || m.saidURL != realPR {
				t.Errorf("the view says %q then %q, want %q then %s", m.said, m.saidURL, want, realPR)
			}
		})
	}
}

// waitForAnswers has o wait as long as d for the terminal's answers: a moment
// for a test whose terminal never answers, and longer than the test can take
// for one whose answer must settle the question.
func waitForAnswers(t *testing.T, d time.Duration) {
	notParallel(t)
	was := answerWait
	answerWait = d
	t.Cleanup(func() { answerWait = was })
}

// Under tmux, over SSH, o shows the URL and never says it copied it: tmux may
// not pass a copy on to the terminal. It asks the terminal nothing.
func TestLiveStatusShowsThePRUnderTmux(t *testing.T) {
	m, c := longURLView(t, inTmuxPane...)
	fakesOf(c).tmux.SSHConnection = "100.64.0.2 50000 100.64.0.1 22"
	settle(m, press(m, "o"))
	want := "can't open 020-long-url's PR in a browser over SSH. Under tmux, crew can't tell whether a copy would reach your clipboard, so here's its URL:"
	if m.said != want || m.saidURL != realPR {
		t.Errorf("o under tmux says %q then %q, want %q then %s", m.said, m.saidURL, want, realPR)
	}
	if m.copying != nil {
		t.Error("o under tmux waits on the terminal to copy")
	}
}

// askedToCopy is longURLView over SSH once o has asked the terminal whether it
// can copy to the clipboard: it waits on the answer.
func askedToCopy(t *testing.T) *liveStatus {
	t.Helper()
	m, _ := longURLView(t, overSSH...)
	m.Update(press(m, "o")())
	if m.copying == nil {
		t.Fatal("o over SSH waits on no answer from the terminal")
	}
	return m
}

// What a terminal's answers to o's questions decode to: DA1 listing 52 among
// others, and XTGETTCAP's Ms, as kitty's terminfo has it.
var (
	da1Lists52 = uv.PrimaryDeviceAttributesEvent{62, 4, 22, 52}
	msHeard    = tea.CapabilityMsg{Content: "Ms=\x1b]52;%p1%s;%p2%s\x1b\\"}
)

// Over SSH, o copies the PR's URL when the terminal says it can copy to the
// clipboard, in its DA1 or in an XTGETTCAP answer for Ms, and says it copied it.
func TestLiveStatusCopiesThePRWhenTheTerminalSaysItCan(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer tea.Msg
	}{
		{"DA1 lists 52", da1Lists52},
		{"XTGETTCAP has Ms", msHeard},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := askedToCopy(t)
			_, cmd := m.Update(tc.answer)
			if cmd == nil || !reflect.DeepEqual(cmd(), tea.SetClipboard(realPR)()) {
				t.Errorf("o copies nothing, want %s", realPR)
			}
			if want := "can't open 020-long-url's PR in a browser over SSH. Copied its URL to your clipboard instead:"; m.said != want || m.saidURL != realPR {
				t.Errorf("the view says %q then %q, want %q then %s", m.said, m.saidURL, want, realPR)
			}
		})
	}
}

// Over SSH, o shows the PR's URL when the terminal doesn't say it can copy to
// the clipboard: its DA1 doesn't list 52, or it doesn't answer in time. An
// answer that comes later changes nothing.
func TestLiveStatusShowsThePRWhenTheTerminalDoesntSay(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answers func(waitingOn *prCopy) []tea.Msg
	}{
		{"DA1 without 52", func(*prCopy) []tea.Msg { return []tea.Msg{uv.PrimaryDeviceAttributesEvent{62, 4, 22}} }},
		{"no answer in time", func(c *prCopy) []tea.Msg { return []tea.Msg{terminalSilent{c}} }},
		{"DA1 with 52, too late", func(c *prCopy) []tea.Msg { return []tea.Msg{terminalSilent{c}, da1Lists52} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := askedToCopy(t)
			for _, answer := range tc.answers(m.copying) {
				if _, cmd := m.Update(answer); cmd != nil {
					t.Errorf("o does something after %T, want it to copy nothing", answer)
				}
			}
			if want := "can't open 020-long-url's PR in a browser over SSH. Your terminal didn't say it can copy to the clipboard, so here's its URL:"; m.said != want || m.saidURL != realPR {
				t.Errorf("the view says %q then %q, want %q then %s", m.said, m.saidURL, want, realPR)
			}
		})
	}
}

// answeredView is the live view in a program on a terminal the test answers
// for: it starts none of the view's jobs, and tells the test once it has o's
// PR to copy or show.
type answeredView struct {
	*liveStatus
	opened chan<- struct{}
}

func (a answeredView) Init() tea.Cmd { return nil }

func (a answeredView) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, cmd := a.liveStatus.Update(msg)
	if _, ok := msg.(prOpened); ok {
		close(a.opened)
	}
	return a, cmd
}

// screenOut is what a program writes to its terminal, read while it runs.
type screenOut struct {
	mu  sync.Mutex
	out bytes.Buffer
}

func (s *screenOut) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.out.Write(b)
}

func (s *screenOut) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.out.String()
}

// waitFor waits until the program has written each of seqs, which it does at
// its next frame.
func (s *screenOut) waitFor(t *testing.T, seqs ...string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		wrote := s.String()
		if !slices.ContainsFunc(seqs, func(seq string) bool { return !strings.Contains(wrote, seq) }) {
			return
		}
	}
	t.Fatalf("the program never wrote each of %q:\n%q", seqs, s.String())
}

// Over SSH, in a program, o asks the terminal whether it can copy to the
// clipboard, and copies the PR's URL with OSC 52 when the terminal's answer,
// as it sends it, says so.
func TestLiveStatusCopiesThePROverSSHWhenTheTerminalSaysItCan(t *testing.T) {
	waitForAnswers(t, time.Minute)
	for _, tc := range []struct{ name, answer string }{
		{"DA1 lists 52", "\x1b[?62;4;22;52c"},
		{"XTGETTCAP has Ms", "\x1bP1+r4d73=1b5d35323b25703125733b25703225731b5c\x1b\\"}, // Ms=\E]52;%p1%s;%p2%s\E\
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := longURLView(t, overSSH...)
			opened := make(chan struct{})
			keys, typed := io.Pipe()
			t.Cleanup(func() { keys.Close(); typed.Close() })
			var out screenOut
			p := tea.NewProgram(answeredView{m, opened}, tea.WithInput(keys), tea.WithOutput(&out), tea.WithWindowSize(80, 24),
				tea.WithEnvironment([]string{"TERM=xterm-256color"}))
			ran := make(chan error)
			go func() { _, err := p.Run(); ran <- err }()

			io.WriteString(typed, "o")
			select {
			case <-opened:
			case <-time.After(10 * time.Second):
				t.Fatal("o never had the PR to copy")
			}
			io.WriteString(typed, tc.answer)
			out.waitFor(t, ansi.RequestTermcap("Ms")+ansi.RequestPrimaryDeviceAttributes, ansi.SetSystemClipboard(realPR))
			io.WriteString(typed, "q")
			if err := <-ran; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The URL o shows takes a line of its own, whole, on a screen 80 columns wide,
// however few rows it has: the words before it are cut short instead.
func TestLiveStatusShowsThePRsURLWhole(t *testing.T) {
	waitForAnswers(t, 10*time.Millisecond)
	const width = 80
	for _, height := range []int{24, 4} {
		t.Run(fmt.Sprint(height, " rows"), func(t *testing.T) {
			m, _ := longURLView(t, overSSH...)
			m.Update(tea.WindowSizeMsg{Width: width, Height: height})
			settle(m, press(m, "o"))
			shows := terminal(t, drawnWithoutColour(t, m, width, height), width, height)
			if !slices.Contains(shows, realPR) {
				t.Errorf("no line of the screen is the URL, %s, whole:\n%s", realPR, strings.Join(shows, "\n"))
			}
		})
	}
}
