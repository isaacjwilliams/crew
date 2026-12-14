package main

// How the live view's o gets a PR to the computer the user is at.
//
// A browser the user chose wins everywhere: gh opens the PR in it. Otherwise
// crew looks at where the view runs. In a Rex pane, Rex opens the PR on the
// computer its client runs on. Over SSH, a browser would start on the machine
// crew runs on, not in front of the user, so crew starts none: the view copies
// the PR's URL to the user's clipboard with OSC 52 when the terminal says it
// can, and shows the URL when it doesn't. So does a Rex pane where Rex couldn't
// open the PR. At a desk, with neither Rex nor SSH, gh opens the PR in the
// browser, as it always has.

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// prOpener is what o opened a PR with: gh, in a browser on this machine; Rex,
// on the computer its client runs on; or nothing, over SSH, where crew starts
// no browser and the view copies or shows the URL.
type prOpener int

const (
	openedByGh prOpener = iota
	openedByRex
	notOpened
)

// prOpening is how the feed's openPR went: what it opened the PR with, and
// why that couldn't, if it couldn't. underTmux says the view runs in tmux,
// which passes a copy to the clipboard on to the user's terminal only when it's
// set to, so the view can't tell whether a copy would reach it. It's set only
// where the view may copy: when gh didn't open the PR.
type prOpening struct {
	by        prOpener
	err       error
	underTmux bool
}

// openPR gets the PR at url to the computer the user is at, as far as a
// command can: with gh, in a browser the user chose or one at their desk, or
// with Rex in a Rex pane. Otherwise it opens nothing, and the view copies or
// shows the URL.
func (c *Crew) openPR(url string) prOpening {
	inRex, underTmux := os.Getenv("REX_BLOCK") != "", os.Getenv("TMUX") != ""
	// At a desk gh opens the PR as it always has, with no question asked of
	// gh's settings first.
	atDesk := !inRex && !c.overSSH(underTmux)
	if atDesk || c.browserChosen() {
		return prOpening{by: openedByGh, err: c.browsePR(url)}
	}
	if inRex {
		return prOpening{by: openedByRex, err: c.rexOpen(url), underTmux: underTmux}
	}
	return prOpening{by: notOpened, underTmux: underTmux}
}

// overSSH: the view runs in a shell OpenSSH started, or in a tmux session last
// attached from one. Under tmux, the session's environment says: tmux keeps
// the SSH_CONNECTION of the client that attached last there. A pane's own
// variables are those of the shell that started the session, however it's
// been attached since, so they decide only when tmux keeps none.
func (c *Crew) overSSH(underTmux bool) bool {
	if underTmux {
		// It prints SSH_CONNECTION=<value>, or -SSH_CONNECTION when the
		// client that attached last had none, and fails when the session
		// keeps no SSH_CONNECTION at all.
		out, err := c.tools.output(exec.Command("tmux", "show-environment", "SSH_CONNECTION"), askLimit)
		if err == nil {
			return strings.HasPrefix(string(out), "SSH_CONNECTION=")
		}
	}
	return os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != ""
}

// browserChosen: the user named the browser gh opens, in any of the places gh
// looks.
func (c *Crew) browserChosen() bool {
	if os.Getenv("GH_BROWSER") != "" || os.Getenv("BROWSER") != "" {
		return true
	}
	out, _ := c.tools.output(exec.Command("gh", "config", "get", "browser"), askLimit)
	return strings.TrimSpace(string(out)) != ""
}

// browsePR opens a PR in the browser with gh.
func (c *Crew) browsePR(url string) error {
	return runOffScreen(c.tools, exec.Command("gh", "pr", "view", url, "--web"), browseLimit)
}

// rexOpen has Rex open url on the computer its client runs on. It never starts
// a Rex server here: one that isn't running has no client to open it on.
func (c *Crew) rexOpen(url string) error {
	return runOffScreen(c.tools, exec.Command("rex", "open", "--autostart=false", url), rexOpenLimit)
}

// answerWait is how long o waits for the terminal to say whether it can copy
// to the clipboard, before it shows the URL instead.
var answerWait = 500 * time.Millisecond

// prCopy is a PR o waits to copy to the clipboard, or show, once the terminal
// answers, with why it couldn't open the PR.
type prCopy struct {
	taskID, url, cantOpen string
}

// terminalSilent: the terminal didn't answer o's question about copy in time.
type terminalSilent struct{ copy *prCopy }

// opened words how o went. When nothing opened the PR, it shows the URL under
// tmux, and otherwise asks the terminal whether it can copy to the clipboard.
func (m *liveStatus) opened(msg prOpened) tea.Cmd {
	id, url := msg.taskID, msg.url
	switch {
	case msg.by == openedByGh:
		m.saidGh(msg)
		return nil
	case msg.by == openedByRex && msg.err == nil:
		m.say("opened " + id + "'s PR through Rex: " + url)
		return nil
	}
	// Nothing opened the PR: the view runs over SSH, or Rex failed.
	cantOpen := "can't open " + id + "'s PR in a browser over SSH"
	if msg.err != nil {
		// rex says why on its first line, after "Error: ", and then the detail.
		why, _, _ := strings.Cut(strings.TrimSpace(msg.err.Error()), "\n")
		cantOpen = "Rex couldn't open " + id + "'s PR: " + strings.TrimPrefix(why, "Error: ")
	}
	if msg.underTmux {
		m.sayWithURL(cantOpen+". Under tmux, crew can't tell whether a copy would reach your clipboard, so here's its URL:", url)
		return nil
	}
	return m.askToCopy(&prCopy{id, url, cantOpen})
}

// saidGh words how gh went.
func (m *liveStatus) saidGh(msg prOpened) {
	switch {
	case errors.As(msg.err, new(timedOut)):
		// gh may have opened the browser before it stopped answering.
		m.say("gh " + msg.err.Error() + " opening " + msg.taskID + "'s PR, which your browser may show: " + msg.url)
	case msg.err != nil:
		m.say("couldn't open " + msg.taskID + "'s PR: " + msg.err.Error())
	default:
		m.say("opened " + msg.taskID + "'s PR in your browser: " + msg.url)
	}
}

// askToCopy asks the terminal whether it can copy to the clipboard, with OSC
// 52, before it copies c's URL or shows it. No terminal has to say: some list
// 52 in their Primary Device Attributes, some answer XTGETTCAP for Ms with the
// sequence. Every terminal answers DA1, and answers in turn, so DA1 asked last
// says there's no other answer coming. One that doesn't answer in time gets
// the URL shown.
func (m *liveStatus) askToCopy(c *prCopy) tea.Cmd {
	m.copying = c
	return tea.Batch(
		tea.Raw(ansi.RequestTermcap("Ms")+ansi.RequestPrimaryDeviceAttributes),
		tea.Tick(answerWait, func(time.Time) tea.Msg { return terminalSilent{c} }),
	)
}

// heard handles the terminal's answers to askToCopy: an XTGETTCAP answer for
// Ms, DA1, or none in time. The first that settles it copies or shows the URL;
// m.copying is nil from then on, so the rest change nothing.
func (m *liveStatus) heard(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.CapabilityMsg:
		if name, _, _ := strings.Cut(msg.Content, "="); name == "Ms" {
			return m.answered(true)
		}
		// Another capability: DA1 still follows.
	case uv.PrimaryDeviceAttributesEvent:
		return m.answered(slices.Contains(msg, 52))
	case terminalSilent:
		if msg.copy == m.copying {
			return m.answered(false)
		}
		// The wait for an earlier o, whose question is settled.
	}
	return nil
}

// answered copies the URL o waits on to the clipboard when the terminal can
// copy, and shows it when it can't, and says which and why.
func (m *liveStatus) answered(canCopy bool) tea.Cmd {
	c := m.copying
	if c == nil {
		return nil // an answer to o's question that came after it was settled
	}
	m.copying = nil
	if canCopy {
		m.sayWithURL(c.cantOpen+". Copied its URL to your clipboard instead:", c.url)
		return tea.SetClipboard(c.url)
	}
	m.sayWithURL(c.cantOpen+". Your terminal didn't say it can copy to the clipboard, so here's its URL:", c.url)
	return nil
}
