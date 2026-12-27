package main

// How the user steers a task from its live view: a key for each thing the driver
// can be asked to do, a yes or no before a stop, an entry to type a note in, and
// what came of it. The driver's work runs outside the view's key handling, so the
// view reads on while a command waits for its answer.

import (
	"errors"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// steering is what the user asks of a task's driver from its live view, one
// command at a time.
type steering struct {
	d driver // the task, and what steer needs to reach its driver

	asksStop bool       // whether it asks for a yes before a stop
	note     *noteEntry // the note the user is typing, if any
	waiting  string     // while a command waits for its answer, the line that says so: "Stopping X…"
	said     []string   // what came of the last command, until the next key
	draft    string     // the note of a command that failed without it, for the next entry to start from
}

// A noteEntry is where the user types a note.
type noteEntry struct {
	do   string // doNote or doNow
	text textarea.Model
}

// steered is what came of an order the view gave.
type steered struct {
	order    order
	did      string
	warnings []string
	err      error
}

// paste takes pasted text into the note the user is typing, if any.
func (s *steering) paste(msg tea.PasteMsg) tea.Cmd {
	if s.note == nil {
		return nil
	}
	return s.typeNote(msg)
}

// press takes a key, and says whether it was for steering. While it asks for a yes
// or takes a note, every key is.
func (s *steering) press(msg tea.KeyPressMsg) (cmd tea.Cmd, taken bool) {
	s.said = nil
	pressed := msg.String()
	switch {
	case s.asksStop:
		s.asksStop = false
		if pressed == "y" {
			return s.send(order{Do: doStop}), true
		}
		return nil, true
	case s.note != nil:
		return s.typeNote(msg), true
	case s.waiting != "":
		return nil, false
	}
	switch pressed {
	case "s":
		s.asksStop = true
	case "r":
		return s.send(order{Do: doRelease}), true
	case "n":
		s.openNote(doNote)
	case "N":
		s.openNote(doNow)
	default:
		return nil, false
	}
	return nil, true
}

// openNote opens an entry for a note. It starts from the last note if that wasn't sent
// after all, so the user needn't type it again.
func (s *steering) openNote(do string) {
	text := textarea.New()
	text.Prompt, text.ShowLineNumbers = "", false
	text.DynamicHeight, text.MaxHeight = true, 0 // as high as its text, until fit cuts it to its room
	text.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("alt+enter", "shift+enter", "ctrl+j"))
	// These two run a clipboard program. The terminal's own paste comes as a PasteMsg.
	text.KeyMap.Paste.SetEnabled(false)
	text.KeyMap.CopySelection.SetEnabled(false)
	// In the terminal's own colours, with a cursor that doesn't blink.
	text.SetStyles(textarea.Styles{Focused: textarea.StyleState{Selection: lipgloss.NewStyle().Reverse(true)}})
	text.SetValue(s.draft)
	text.Focus()
	s.draft = ""
	s.note = &noteEntry{do, text}
}

// typeNote takes a key or a paste into the note. Enter sends the note, unless
// it's blank, and esc drops it.
func (s *steering) typeNote(msg tea.Msg) tea.Cmd {
	if pressed, ok := msg.(tea.KeyPressMsg); ok {
		switch pressed.String() {
		case "esc":
			s.note = nil
			return nil
		case "enter":
			o := order{Do: s.note.do, Note: s.note.text.Value()}
			s.note = nil
			if strings.TrimSpace(o.Note) == "" {
				return nil
			}
			return s.send(o)
		}
	}
	var cmd tea.Cmd
	s.note.text, cmd = s.note.text.Update(msg)
	return cmd
}

// fit sizes the entry to the screen's width and to room lines at most. A longer note
// scrolls to its cursor.
func (n *noteEntry) fit(width, room int) {
	n.text.SetWidth(width) // which makes it as high as its whole text
	n.text.SetHeight(min(n.text.Height(), room))
}

// send has o carried out, by the task's driver when one runs. What came of it is
// a steered message, which may take a while.
func (s *steering) send(o order) tea.Cmd {
	id := s.d.task.ID()
	switch o.Do {
	case doStop:
		s.waiting = "Stopping " + id + "…"
	case doRelease:
		s.waiting = "Releasing " + id + "…"
	default:
		s.waiting = "Sending the note to " + id + "'s worker…"
	}
	d := s.d
	return func() tea.Msg {
		did, warnings, err := runInProcess(d.Crew, func(c *Crew) (string, error) { return c.steer(d.task, d.agent, o) })
		return steered{o, did, warnings, err}
	}
}

// answered takes what came of the order it waited for.
func (s *steering) answered(a steered) {
	cameOfIt := a.did
	if a.err != nil {
		cameOfIt = a.err.Error()
		_, mayStand := errors.AsType[noteMayStand](a.err)
		if a.order.Note != "" && !mayStand { // a stop or a release that fails leaves the draft there is
			s.draft = a.order.Note
		}
	}
	s.waiting, s.said = "", append([]string{cameOfIt}, a.warnings...)
}

// lines are what steering has on the screen, in room lines at most: what it asks,
// the note being typed, what it waits for, or what came of the last command.
func (s *steering) lines(width, room int) []string {
	id := s.d.task.ID()
	say := func(texts ...string) (lines []string) {
		for _, text := range texts {
			lines = append(lines, (&entry{text: text, style: boldText}).lines(max(1, width-1))...) // a cell for firstRows' …
		}
		return firstRows(lines, max(1, room))
	}
	switch {
	case s.asksStop:
		return say("Stop " + id + "? The call that runs is ended, and the task waits until you release it.")
	case s.note != nil:
		title := "A note to " + id + "'s worker:"
		if s.note.do == doNow {
			title = "A note to " + id + "'s worker now, which stops the call it's in:"
		}
		lines := say(title)
		s.note.fit(width, room-len(lines))
		return append(lines, strings.Split(s.note.text.View(), "\n")...)
	case s.waiting != "":
		return say(s.waiting)
	}
	return say(s.said...)
}

// takesAll is whether every key is steering's, so the view's own do nothing.
func (s *steering) takesAll() bool { return s.asksStop || s.note != nil }

// keys names the keys steering takes, for the view's bar.
func (s *steering) keys() []string {
	switch {
	case s.asksStop:
		return []string{"y stop", "any other key cancels"}
	case s.note != nil:
		return []string{"enter send", "alt+enter new line", "esc cancel"}
	case s.waiting != "":
		return nil
	}
	return []string{"s stop", "r release", "n note", "N note now"}
}
