package main

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// socketDriver is a driver whose task's home is under dir.
func socketDriver(t *testing.T, dir string) driver {
	t.Helper()
	f := newTestCrewIn(t, dir, "git")
	return driver{Crew: f.Crew, task: f.task(t)}
}

func (d driver) mustListen(t *testing.T) *inbox {
	t.Helper()
	in, err := d.listen()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.listener.Close() })
	return in
}

// listenOnly listens where the task's driver does, and takes no orders.
func (d driver) listenOnly(t *testing.T) net.Listener {
	t.Helper()
	path, err := d.driverSocket(d.task)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(d.runsDir(d.task), 0o755); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	return listener
}

func (d driver) mustGive(t *testing.T, do string, note ...string) givenOrder {
	t.Helper()
	g, err := d.give(d.task, order{Do: do, Note: strings.Join(note, "")}, time.Now().Add(10*time.Second))
	if err != nil {
		t.Fatalf("%s: %v", do, err)
	}
	return g
}

// wantNext checks that do is the oldest order in the inbox.
func (in *inbox) wantNext(t *testing.T, do string) {
	t.Helper()
	if o, ok := in.next(); !ok || o.Do != do {
		t.Fatalf("the driver's next order is %q (%v), want %q", o.Do, ok, do)
	}
}

func wantReply(t *testing.T, g givenOrder, wantDid, wantErr string) {
	t.Helper()
	did, err := g.reply(0)
	said := ""
	if err != nil {
		said = err.Error()
	}
	if did != wantDid || said != wantErr {
		t.Errorf("the reply is %q and the error\n%q, want %q and\n%q", did, said, wantDid, wantErr)
	}
}

func TestADriverAnswersEachOrderInTurn(t *testing.T) {
	d := socketDriver(t, t.TempDir())
	in := d.mustListen(t)
	// Each command knows the driver has its order before the driver acts on any.
	first := d.mustGive(t, "first")
	in.wantNext(t, "first")
	second := d.mustGive(t, "second")

	in.answerNext("did the first", nil)
	wantReply(t, first, "did the first", "")
	in.wantNext(t, "second")
	in.answerNext("", errors.New("the second can't be done"))
	wantReply(t, second, "", "the second can't be done")
}

func TestNoDriverTakesAnOrderWhenNoneListens(t *testing.T) {
	d := socketDriver(t, t.TempDir())
	if _, err := d.give(d.task, order{Do: "anything"}, time.Now().Add(10*time.Second)); err != errNotTaken {
		t.Errorf("give fails with %v, want %v", err, errNotTaken)
	}
}

func TestAStuckDriverDoesntTakeAnOrder(t *testing.T) {
	d := socketDriver(t, t.TempDir())
	d.listenOnly(t)
	if _, err := d.give(d.task, order{Do: "anything"}, time.Now().Add(20*time.Millisecond)); err != errNotTaken {
		t.Errorf("give fails with %v, want %v", err, errNotTaken)
	}
}

func TestADriverThatWakesUpDropsAnOrderItsCommandGaveUpOn(t *testing.T) {
	d := socketDriver(t, t.TempDir())
	listener := d.listenOnly(t)
	command, err := net.Dial("unix", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	json.NewEncoder(command).Encode(order{Do: "late"})
	command.Close()

	in := newInbox(listener)
	in.receive(conn)
	if o, ok := in.next(); ok {
		t.Errorf("the driver would do %q", o.Do)
	}
}

// halfGiven is the order do, which the driver says it has and whose command has yet to
// say that it knows.
func halfGiven(t *testing.T, in *inbox, do string) (command net.Conn, lines *json.Decoder) {
	t.Helper()
	command, conn := net.Pipe()
	t.Cleanup(func() { command.Close() })
	go in.receive(conn)
	json.NewEncoder(command).Encode(order{Do: do})
	lines = json.NewDecoder(command)
	if err := lines.Decode(&orderReply{}); err != nil {
		t.Fatalf("the driver doesn't say it has the order: %v", err)
	}
	return command, lines
}

func TestADriverDropsAnOrderGivenUpOnAsItsTaken(t *testing.T) {
	in := socketDriver(t, t.TempDir()).mustListen(t)
	command, _ := halfGiven(t, in, doStop)
	command.Close()
	if !in.closeIfEmpty() {
		t.Error("the driver would do the order")
	}
}

func TestACommandThatCantSayItKnowsGivesUp(t *testing.T) {
	command, conn := net.Pipe()
	go func() {
		json.NewDecoder(conn).Decode(&order{})
		json.NewEncoder(conn).Encode(orderReply{}) // the driver has it
		conn.Close()
	}()
	if handOverOrder(order{Do: "anything"}, command, json.NewDecoder(command)) == nil {
		t.Error("the command takes its order for taken")
	}
}

func TestADriverWaitsForAnOrderItSaidItHas(t *testing.T) {
	for name, goesOn := range map[string]func(*inbox) bool{
		"before it exits":      (*inbox).closeIfEmpty,
		"before its next call": func(in *inbox) bool { return !in.hasOrders() },
	} {
		t.Run(name, func(t *testing.T) {
			in := socketDriver(t, t.TempDir()).mustListen(t)
			synctest.Test(t, func(t *testing.T) {
				command, _ := halfGiven(t, in, doStop)
				went := make(chan bool, 1)
				go func() { went <- goesOn(in) }()
				synctest.Wait()
				if len(went) > 0 {
					t.Fatal("the driver didn't wait for the order's command")
				}
				json.NewEncoder(command).Encode(order{})
				if <-went {
					t.Error("the driver goes on with an order to answer")
				}
			})
		})
	}
}

// With another order in its inbox, a driver that looks for one that ends its call still
// waits for one it said it has.
func TestADriverFindsAnOrderThatEndsItsCallBehindAnother(t *testing.T) {
	for _, do := range []string{doStop, doPause, doQuit} {
		t.Run(do, func(t *testing.T) {
			d := socketDriver(t, t.TempDir())
			in := d.mustListen(t)
			d.mustGive(t, doRelease)
			if in.holdsEnd(false) {
				t.Error("the driver takes a release for an order that ends its call")
			}
			synctest.Test(t, func(t *testing.T) {
				command, _ := halfGiven(t, in, do)
				looked := make(chan bool, 1)
				go func() { looked <- in.holdsEnd(false) }()
				synctest.Wait()
				if len(looked) > 0 {
					t.Fatal("the driver didn't wait for the order's command")
				}
				json.NewEncoder(command).Encode(order{})
				if !<-looked {
					t.Error("the driver doesn't find the order behind the release")
				}
			})
		})
	}
}

// Only an order to quit whose command knows it was taken has the driver start nothing
// more. It still does once it's answered.
func TestADriverIsToldToQuitOnceTheOrderIsConfirmed(t *testing.T) {
	in := socketDriver(t, t.TempDir()).mustListen(t)
	command, _ := halfGiven(t, in, doQuit)
	command.Close()
	if in.hasOrders() || in.toldToQuit() { // hasOrders waits for the handover's end
		t.Error("the driver would quit for a command that gave up")
	}
	command, lines := halfGiven(t, in, doQuit)
	json.NewEncoder(command).Encode(order{})
	if !in.hasOrders() || !in.toldToQuit() {
		t.Error("the driver doesn't know it's told to quit")
	}
	go in.answerNext("done", nil)
	if err := lines.Decode(&orderReply{}); err != nil {
		t.Fatal(err)
	}
	if !in.toldToQuit() {
		t.Error("the driver forgets the order to quit once it's answered")
	}
}

// To a driver that looks for a stop, a note now is one only while the worker's call runs,
// and stays one once its note is on record. Only that order's note is taken out then.
func TestADriverTakesANoteNowForAStopOfTheWorkersCall(t *testing.T) {
	d := socketDriver(t, t.TempDir())
	in := d.mustListen(t)
	d.mustGive(t, doNow, "first")
	in.wantNext(t, doNow) // it's in the inbox, ahead of the second
	d.mustGive(t, doNow, "second")
	in.noteRecorded()
	if !in.holdsEnd(true) {
		t.Error("the driver doesn't take a note now for a stop of the worker's call")
	}
	if in.holdsEnd(false) {
		t.Error("the driver takes a note now for a stop of a side call")
	}
	for _, want := range []string{"", "second"} {
		in.wantNext(t, doNow)
		if o, _ := in.next(); o.Note != want {
			t.Errorf("the order's note is %q, want %q", o.Note, want)
		}
		in.answerNext("", nil)
	}
}

// An order wakes a driver that sleeps, once: its next sleep lasts its time, even with
// the order unanswered.
func TestAnOrderWakesASleepingDriverOnce(t *testing.T) {
	d := socketDriver(t, t.TempDir())
	in := d.mustListen(t)
	woke := make(chan struct{})
	go func() { in.sleepUntilOrdered(time.Hour); close(woke) }()
	d.mustGive(t, doStop)
	select {
	case <-woke:
	case <-time.After(10 * time.Second):
		t.Fatal("the driver sleeps on")
	}

	const nap = 20 * time.Millisecond
	start := time.Now()
	in.sleepUntilOrdered(nap)
	if slept := time.Since(start); slept < nap {
		t.Errorf("the driver slept %s, want %s", slept, nap)
	}
}

func TestAnExitedDriverTakesNoOrder(t *testing.T) {
	in := socketDriver(t, t.TempDir()).mustListen(t)
	if !in.closeIfEmpty() {
		t.Fatal("the driver can't exit, though it has no order")
	}
	// The order reached the driver just before it stopped listening.
	command, conn := net.Pipe()
	defer command.Close()
	go in.receive(conn)
	json.NewEncoder(command).Encode(order{Do: "too late"})
	if err := json.NewDecoder(command).Decode(&orderReply{}); err == nil {
		t.Error("the driver says it has the order")
	}
}

func TestADriverTellsACommandThatWasTooSlowThatItDidNothing(t *testing.T) {
	in := socketDriver(t, t.TempDir()).mustListen(t)
	synctest.Test(t, func(t *testing.T) {
		_, lines := halfGiven(t, in, doStop)
		var reply orderReply
		if err := lines.Decode(&reply); err != nil {
			t.Fatal(err)
		}
		if want := "the driver did nothing, since your command took too long to answer it: try again"; reply.Refused != want {
			t.Errorf("the driver says %q, want %q", reply.Refused, want)
		}
		if !in.closeIfEmpty() {
			t.Error("the driver would do the order")
		}
	})
}

func TestACommandCantTellWhatADriverDidThatExitedWithItsOrder(t *testing.T) {
	d := socketDriver(t, t.TempDir())
	in := d.mustListen(t)
	g := d.mustGive(t, "anything")
	in.wantNext(t, "anything")
	o, _ := in.next()
	o.conn.Close() // as the driver's exit does
	wantReply(t, g, "", "crew can't tell what was done: "+d.task.ID()+"'s driver exited before it said. Look at where the task is before you try again")
}

// Code that runs the command in-process hears nothing of the wait: by the time it
// could, the wait is over.
func TestACommandSaysWhenItWaitsLongForTheReply(t *testing.T) {
	d := socketDriver(t, t.TempDir())
	for inProcess, want := range map[bool]string{
		false: d.task.ID() + "'s driver has what you asked for, and hasn't done it yet; still waiting\n",
		true:  "",
	} {
		d.inProcess = inProcess
		printed := printedBy(t, func() {
			synctest.Test(t, func(t *testing.T) {
				command, conn := net.Pipe()
				time.AfterFunc(longReply+time.Second, func() { takenOrder{conn: conn}.reply("did it", nil) })
				wantReply(t, givenOrder{d.Crew, d.task, command, json.NewDecoder(command)}, "did it", "")
			})
		})
		if printed != want || len(d.warnings) != 0 {
			t.Errorf("with inProcess %v, the command prints %q and warns %q, want %q and no warning", inProcess, printed, d.warnings, want)
		}
	}
}

// A command that gives a driver a limit takes a reply that comes within it, and fails once
// it's up.
func TestACommandWaitsNoLongerThanItsLimitForTheReply(t *testing.T) {
	d := socketDriver(t, t.TempDir())
	d.inProcess = true // or it says that it waits long
	for answersAfter, want := range map[time.Duration]string{
		2*time.Minute - time.Second: "",
		2*time.Minute + time.Second: d.task.ID() + "'s driver hasn't done what it was told to within 2 minutes: it's stuck, or still busy with something else",
	} {
		synctest.Test(t, func(t *testing.T) {
			command, conn := net.Pipe()
			time.AfterFunc(answersAfter, func() { takenOrder{conn: conn}.reply("did it", nil) })
			_, err := givenOrder{d.Crew, d.task, command, json.NewDecoder(command)}.reply(2 * time.Minute)
			if err == nil && want != "" || err != nil && err.Error() != want {
				t.Errorf("a reply after %s gives %v, want %q", answersAfter, err, want)
			}
		})
	}
}

func TestAnOrderReachesTheDriverOfAHomeWithALongPath(t *testing.T) {
	dir := t.TempDir()
	d := socketDriver(t, filepath.Join(dir, strings.Repeat("h", maxSocketPath)))
	t.Setenv("TMPDIR", t.TempDir())
	in := d.mustListen(t)

	// The command has another TMPDIR, and a CREW_HOME that leads to the same home.
	t.Setenv("TMPDIR", t.TempDir())
	link := filepath.Join(dir, "home")
	if err := os.Symlink(d.Home, link); err != nil {
		t.Fatal(err)
	}
	command := driver{Crew: &Crew{Home: link}, task: d.task}
	g := command.mustGive(t, "anything")
	in.wantNext(t, "anything")
	in.answerNext("did it", nil)
	wantReply(t, g, "did it", "")
}

func TestACommandGivesNoOrderToAnotherUsersSocket(t *testing.T) {
	d := socketDriver(t, t.TempDir())
	in := d.mustListen(t)
	before := userID
	t.Cleanup(func() { userID = before })
	userID = func() int { return before() + 1 } // so the socket is another user's

	if _, err := d.give(d.task, order{Do: "anything"}, time.Now().Add(10*time.Second)); err != errNotTaken {
		t.Errorf("give fails with %v, want %v", err, errNotTaken)
	}
	if !in.closeIfEmpty() {
		t.Error("the order reached the socket")
	}
}

func TestADriverListensWhereADeadOneDid(t *testing.T) {
	d := socketDriver(t, t.TempDir())
	dead := d.mustListen(t)
	dead.listener.(*net.UnixListener).SetUnlinkOnClose(false) // a dead driver leaves its socket
	dead.listener.Close()

	in := d.mustListen(t)
	d.mustGive(t, "anything")
	in.wantNext(t, "anything")
}
