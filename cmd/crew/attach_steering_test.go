package main

import (
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// steeringView is the task's live view, wide enough that nothing it says wraps.
// Calls are made on a.
func (f testCrew) steeringView(task Task, a agent.Agent) *attachView {
	m := newAttachView(f.Crew, task, a)
	m.Update(tea.WindowSizeMsg{Width: 500, Height: 30})
	return m
}

// wantFoot checks what the view says above its bar, but for spaces that end a line.
func wantFoot(t *testing.T, m *attachView, want ...string) {
	t.Helper()
	got := uncoloredLines(m.foot)
	for i := range got {
		got[i] = strings.TrimRight(got[i], " ")
	}
	if !slices.Equal(got, want) {
		t.Errorf("above its bar, the view says\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// wantAnswer checks what the view's transcript tells as crew's, and that the view waits
// for nothing more.
func wantAnswer(t *testing.T, m *attachView, want ...string) {
	t.Helper()
	var got []string
	for _, line := range m.says() {
		if said, crews := strings.CutPrefix(line, "crew: "); crews {
			got = append(got, said)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("crew says\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	wantFoot(t, m)
}

// pressToOrder presses keys, the last of which gives the driver an order, and has the
// view wait for the answer. The function it returns hands the view that answer.
func pressToOrder(t *testing.T, m *attachView, keys ...string) (answer func()) {
	t.Helper()
	msgs := make(chan tea.Msg, 1)
	cmd := press(m, keys...)
	if cmd == nil {
		t.Fatalf("the keys %q give the driver no order", keys)
	}
	inBackground(cmd, msgs)
	return func() { t.Helper(); m.Update(next(t, msgs)) }
}

// holdDriverLock has another driver seem to run the task until the test ends.
func (f testCrew) holdDriverLock(t *testing.T, task Task) {
	t.Helper()
	held, err := f.driverLock(task)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { held.Close() })
}

// typed are the keys that open an entry with key, type text there and send it.
func typed(key, text string) []string {
	return slices.Concat([]string{key}, strings.Split(text, ""), []string{"enter"})
}

func TestTheLiveViewsStopEndsTheCallThatRuns(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	allowGroups(t)
	task := f.taskAt(t, step)
	a := watched(t, agenttest.Holds())
	m := f.steeringView(task, a)
	var answer func()
	a.during = func() {
		runInGroup(t, a.started[0].Group)
		press(m, "s")
		wantFoot(t, m, "Stop "+task.ID()+"? The call that runs is ended, and the task waits until you release it.")
		answer = pressToOrder(t, m, "y")
		wantFoot(t, m, "Stopping "+task.ID()+"…")
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	answer()
	wantAnswer(t, m, stoppedAt(task, step)+endedLeft(t, task))
	wantMoves(t, task, moveStop)
	f.wantStaysStopped(t, task)
}

func TestTheLiveViewsReleaseHasTheDriverGoOn(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	task := f.taskAt(t, step)
	f.steerNow(task, watched(t), doStop)
	m := f.steeringView(task, watched(t))
	// A driver of a stopped task exits, so this one is caught before it has.
	f.holdDriverLock(t, task)
	d, _ := f.driverOf(t, task, watched(t))
	d.inbox = d.mustListen(t)
	answer := pressToOrder(t, m, "r")
	wantFoot(t, m, "Releasing "+task.ID()+"…")
	waitUntil(t, "the driver had the order", d.inbox.hasOrders)
	d.carryOutOrders()
	answer()
	wantAnswer(t, m, task.ID()+" is released, and goes on at "+step.Name())
	wantMoves(t, task, moveStop, moveReleased)
}

// A note reaches the call that runs as it was typed or pasted, spaces and new
// lines included.
func TestTheLiveViewsNoteReachesTheCallThatRuns(t *testing.T) {
	f := newTestCrew(t, "git")
	allowGroups(t)
	watchSoon(t)
	task := f.taskAt(t, worker.AddressingObserver{})
	a := watched(t, agenttest.ReturnsThenAgain(asks, asks, groupEnds()))
	m := f.steeringView(task, a)
	var answer func()
	a.during = func() {
		press(m, "n", " ", "s", "q")
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt})
		m.Update(tea.PasteMsg{Content: "é\n\nN "})
		wantFoot(t, m, "A note to "+task.ID()+"'s worker:", " sq", "é", "", "N")
		answer = pressToOrder(t, m, "enter")
		wantFoot(t, m, "Sending the note to "+task.ID()+"'s worker…")
		a.onceHeld(1, 1, func() { endCallGroup(a.started[0].Group, 0) })
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	answer()
	wantNotes(t, task, "sent to 1", "taken in by 1")
	var notes []string
	for _, r := range recordsAfter(t, task, 0) {
		if n := r.FollowedUp(); n != nil && n.Note != "" {
			notes = append(notes, n.Note)
		}
	}
	if want := []string{" sq\né\n\nN "}; !slices.Equal(notes, want) {
		t.Errorf("the notes on record are %q, want what was typed: %q", notes, want)
	}
}

func TestTheLiveViewsNoteNowStopsTheWorkersCall(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	allowGroups(t)
	watchSoon(t)
	task := f.taskAt(t, step)
	a := watched(t, agenttest.ReturnsThenAgain(asks, asks, groupEnds()), agenttest.Returns(asks))
	m := f.steeringView(task, a)
	var answer func()
	a.during = func() {
		runInGroup(t, a.started[0].Group)
		press(m, "N")
		wantFoot(t, m, "A note to "+task.ID()+"'s worker now, which stops the call it's in:", "")
		press(m, "esc")
		answer = pressToOrder(t, m, typed("N", testNote)...)
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	answer()
	wantAnswer(t, m, task.ID()+" is released, and goes on at "+step.Name()+", with the note")
	wantMade(t, callsMade(t, task, a), []made{
		{"a", callStopped, told(step)},
		{"a", callReturned, noteTold(testNote) + "\n\n" + told(step, stoppedTold)},
	})
}

func TestTheLiveViewSaysThatANoteWaitsForASideCall(t *testing.T) {
	for _, key := range []string{"n", "N"} {
		t.Run(key, func(t *testing.T) {
			f, task := taskToReview(t, "no")
			answered := make(chan struct{})
			// The reviewer works on until the view has its answer.
			a := watched(t, agenttest.ReturnsThenAgain(claudeReports(claudeFound), claudeReports(claudeFound), answered),
				agenttest.EndsWith(limitOver))
			m := f.steeringView(task, a)
			a.during = func() {
				answer := pressToOrder(t, m, typed(key, testNote)...)
				go func() {
					defer close(answered)
					answer()
				}()
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			<-answered
			wantAnswer(t, m, "the note waits for the next call of "+task.ID()+"'s worker: it's at reviewing, whose call isn't the worker's")
			if end := callEnds(t, task)[0]; end.Outcome != callReturned {
				t.Errorf("the reviewer's call ended %q, want %q", end.Outcome, callReturned)
			}
		})
	}
}

// What isn't confirmed or sent changes nothing.
func TestTheLiveViewSendsNothingWithoutAYesOrANote(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	m := f.steeringView(task, agenttest.New())
	before := ledgerFiles(t, task)
	for name, keys := range map[string][]string{
		"a no":                 {"s", "n"},
		"a stop left with esc": {"s", "esc"},
		"a stop left with q":   {"s", "q"},
		"a note left unsent":   {"n", "h", "i", "esc"},
		"a blank note":         typed("N", "  "),
	} {
		if cmd := press(m, keys...); cmd != nil {
			t.Errorf("%s has the view do something", name)
		}
		wantFoot(t, m)
	}
	if after := ledgerFiles(t, task); after != before {
		t.Errorf("the task's files are now\n%s\nwant them as they were:\n%s", after, before)
	}
}

// With no driver running, the view says what the command did itself, or why it
// did nothing.
func TestTheLiveViewSaysWhatCameOfACommand(t *testing.T) {
	for name, c := range map[string]struct {
		step  worker.Step                               // AddressingObserver, if none
		ready func(t *testing.T, f testCrew, task Task) // once the view is open
		keys  []string
		says  []string // TASK stands for the task's ID
	}{
		"it stops the task": {keys: []string{"s", "y"}, says: []string{"TASK is stopped at addressing-observer, with no call running."}},
		"it finds nothing to stop": {step: worker.HandingOver{}, keys: []string{"s", "y"},
			says: []string{"TASK isn't held: it's at handing-over, with no call to hold. The next driver goes on from there."}},
		"it finds nothing to release": {keys: []string{"r"}, says: []string{"TASK isn't stopped: it's at addressing-observer"}},
		"a note waits":                {keys: typed("n", testNote), says: []string{noteWaits}},
		"a driver doesn't answer": {
			ready: func(t *testing.T, f testCrew, task Task) {
				f.holdDriverLock(t, task)
				within := steerWithin
				steerWithin = 50 * time.Millisecond
				t.Cleanup(func() { steerWithin = within })
			},
			keys: []string{"s", "y"},
			says: []string{"a driver runs TASK but doesn't answer, so nothing was done: it's stuck, or only just starting"},
		},
		"its driver exits before it answers": {
			ready: func(t *testing.T, f testCrew, task Task) {
				f.holdDriverLock(t, task)
				in := driver{Crew: f.Crew, task: task}.mustListen(t)
				go func() {
					waitUntil(t, "the driver had the order", in.hasOrders)
					o, _ := in.next()
					o.conn.Close()
				}()
			},
			keys: []string{"s", "y"},
			says: []string{"crew can't tell what was done: TASK's driver exited before it said. Look at where the task is before you try again"},
		},
		"it can't start the next driver": {
			ready: func(t *testing.T, f testCrew, task Task) {
				f.steerNow(task, watched(t), doStop)
				if err := os.MkdirAll(driver{Crew: f.Crew, task: task}.driveLog(), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			keys: []string{"r"},
			says: []string{"TASK is released, and goes on at addressing-observer",
				"couldn't start TASK's driver, so the task waits for the next crew tick: open LOG: is a directory"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			if c.step == nil {
				c.step = worker.AddressingObserver{}
			}
			task := f.taskAt(t, c.step)
			m := f.steeringView(task, watched(t))
			if c.ready != nil {
				c.ready(t, f, task)
			}
			pressToOrder(t, m, c.keys...)()
			var want []string
			for _, says := range c.says {
				want = append(want, strings.NewReplacer("TASK", task.ID(), "LOG", driver{Crew: f.Crew, task: task}.driveLog()).Replace(says))
			}
			wantAnswer(t, m, want...)
		})
	}
}

// What came of a command stays to be read, however long it is and wherever the user had
// scrolled to: the view goes to its end, and scrolls back over the rest.
func TestTheLiveViewKeepsWhatCameOfACommand(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	call := f.startCall(t, task, "s", time.Now())
	f.does(t, call, agent.Said{Text: strings.Repeat("Reading.\n", 20)})
	m := f.steeringView(task, watched(t))
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	press(m, "g")
	f.does(t, call, agent.Said{Text: "The last thing it did."})
	did := strings.Repeat("a long answer ", 40) + "its end"
	m.Update(steered{did: did, warnings: []string{"a warning"}})
	if screen := m.View().Content; !strings.Contains(screen, "its end") || !strings.Contains(screen, "crew: a warning") {
		t.Errorf("the screen shows\n%s\nwant the end of the answer", screen)
	}
	press(m, "k", "g")
	told := strings.Join(strings.Fields(strings.Join(m.says(), " ")), " ")
	if want := "The last thing it did. crew: " + did + " crew: a warning"; !strings.HasSuffix(told, want) {
		t.Errorf("the transcript holds\n%s\nwant it to end with\n%s", told, want)
	}
}

// A note whose command failed needn't be typed again.
func TestTheLiveViewKeepsANoteThatFailed(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	m := f.steeringView(task, watched(t))
	end(t, task, Abandoned)
	pressToOrder(t, m, typed("n", testNote)...)()
	pressToOrder(t, m, "r")() // fails too
	press(m, "n")
	title := "A note to " + task.ID() + "'s worker:"
	wantFoot(t, m, title, testNote)
	press(m, "esc", "n")
	wantFoot(t, m, title, "")
}

// A note that's on record already, or may be, isn't offered to be sent again.
func TestTheLiveViewKeepsNoNoteThatMayBeOnRecord(t *testing.T) {
	for name, answers := range map[string]func(t *testing.T, d driver){
		"its driver fails once the note is on record": func(t *testing.T, d driver) {
			failWrite(t, d.task.RecordsPath(), 3)
			d.carryOutOrders()
			wantNotes(t, d.task, "waits")
		},
		"its driver exits before it answers": func(_ *testing.T, d driver) {
			o, _ := d.inbox.next()
			o.conn.Close()
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			task := f.taskAt(t, worker.AddressingObserver{})
			a := watched(t, agenttest.ReturnsThenAgain(asks, asks, groupEnds()))
			f.leaveAReturnedCall(t, task, a, true)
			runInGroup(t, a.started[0].Group)
			f.holdDriverLock(t, task)
			d, _ := f.driverOf(t, task, a)
			d.inbox = d.mustListen(t)
			m := f.steeringView(task, a)
			answer := pressToOrder(t, m, typed("N", testNote)...)
			waitUntil(t, "the driver had the order", d.inbox.hasOrders)
			answers(t, d)
			answer()
			press(m, "n")
			wantFoot(t, m, "A note to "+task.ID()+"'s worker:", "")
		})
	}
}

// While a command waits for its answer, the view shows what the call does, scrolls
// and closes. It gives no other order.
func TestTheLiveViewReadsOnWhileACommandWaits(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	call := f.startCall(t, task, "s", time.Now())
	m := f.steeringView(task, watched(t))
	if press(m, "s", "y") == nil { // its command never ends
		t.Fatal("the view gives no order")
	}
	f.does(t, call, agent.Said{Text: "Reading."})
	m.Update(beat{})
	wantSays(t, m, "Reading.")
	for _, key := range []string{"s", "r", "n", "N", "k"} {
		if press(m, key) != nil {
			t.Errorf("%s gives another order", key)
		}
	}
	wantFoot(t, m, "Stopping "+task.ID()+"…")
	if !quits(press(m, "q")) {
		t.Error("q doesn't close the view")
	}
}

func TestClosingTheLiveViewSaysWhatACommandStillWaitedFor(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	f.holdDriverLock(t, task)
	in := driver{Crew: f.Crew, task: task}.mustListen(t) // a driver that takes the stop and doesn't answer it
	keys, typing := io.Pipe()
	t.Cleanup(func() { keys.Close(); typing.Close() })
	go io.WriteString(typing, "syq")
	f.inProcess = true // its warnings are kept
	if err := f.watchCalls(task, watched(t), tea.WithInput(keys), tea.WithOutput(io.Discard), tea.WithWindowSize(160, 40)); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the driver had the order", in.hasOrders)
	o, _ := in.next()
	o.conn.Close() // so the command ends before the test does
	want := []string{"the view closed before crew said what came of \"Stopping " + task.ID() + "…\". Look at where the task is before you try again"}
	if !slices.Equal(f.warnings, want) {
		t.Errorf("crew warns %q, want %q", f.warnings, want)
	}
}

// However long the note, the end of it shows, and so do the top line, some of the
// transcript and the bar.
func TestALongNoteLeavesRoomForTheTranscript(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	call := f.startCall(t, task, "s", time.Now())
	f.does(t, call, agent.Said{Text: "Reading."})
	m := f.steeringView(task, watched(t))
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 12})
	press(m, "n")
	m.Update(tea.PasteMsg{Content: strings.Repeat("line\n", 200) + "the end"})
	screen := uncoloredLines(strings.Split(m.View().Content, "\n"))
	for i := range screen {
		screen[i] = strings.TrimSpace(screen[i])
	}
	if len(screen) != 12 || !slices.Contains(screen, "Reading.") || !slices.Contains(screen, "the end") ||
		screen[11] != "enter send · alt+enter new line · esc cancel" {
		t.Errorf("the screen shows\n%s", strings.Join(screen, "\n"))
	}
}

// The cursor is at the draft's end, so that's the part to show.
func TestALongDraftOpensAtItsEnd(t *testing.T) {
	f := newTestCrew(t, "git")
	m := f.steeringView(f.taskAt(t, worker.Implementing{}), watched(t))
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 12})
	m.Update(steered{order: order{Do: doNote, Note: strings.Repeat("line\n", 200) + "the end"}, err: fail("not sent")})
	press(m, "n")
	if screen := m.View().Content; !strings.Contains(screen, "the end") {
		t.Errorf("the screen shows\n%s\nwant the end of the draft", screen)
	}
}
