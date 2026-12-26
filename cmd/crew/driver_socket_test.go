package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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

func (d driver) mustGive(t *testing.T, do string) givenOrder {
	t.Helper()
	g, err := d.give(order{do}, time.Now().Add(10*time.Second))
	if err != nil {
		t.Fatalf("%s: %v", do, err)
	}
	return g
}

// wantNext checks that do is the oldest order in the inbox. It calls closeIfEmpty
// for its wait: an order just given may not be in the inbox yet. An inbox that
// closes had no order coming, which fails the test.
func (in *inbox) wantNext(t *testing.T, do string) {
	t.Helper()
	if in.closeIfEmpty() {
		t.Fatalf("the driver has no order, want %q", do)
	}
	if o, _ := in.next(); o.Do != do {
		t.Fatalf("the driver's next order is %q, want %q", o.Do, do)
	}
}

func wantReply(t *testing.T, g givenOrder, wantDid, wantErr string) {
	t.Helper()
	did, err := g.reply()
	said := ""
	if err != nil {
		said = err.Error()
	}
	if did != wantDid || said != wantErr {
		t.Errorf("the reply is %q and the error\n%q, want %q and\n%q", did, said, wantDid, wantErr)
	}
}

// shortWait shortens wait for the rest of the test.
func shortWait(t *testing.T, wait *time.Duration) {
	before := *wait
	*wait = 20 * time.Millisecond
	t.Cleanup(func() { *wait = before })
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
	if _, err := d.give(order{"anything"}, time.Now().Add(10*time.Second)); err != errNotTaken {
		t.Errorf("give fails with %v, want %v", err, errNotTaken)
	}
}

func TestAStuckDriverDropsAnOrderItsCommandGaveUpOn(t *testing.T) {
	d := socketDriver(t, t.TempDir())
	path, err := d.socket()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(d.runsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if _, err := d.give(order{"late"}, time.Now().Add(20*time.Millisecond)); err != errNotTaken {
		t.Fatalf("give fails with %v, want %v", err, errNotTaken)
	}

	// The driver wakes up, and finds the order the command left.
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	in := newInbox(listener)
	in.receive(conn)
	if o, ok := in.next(); ok {
		t.Errorf("the driver would do %q", o.Do)
	}
}

// Each command's patience is set by how the last one fared, so that most give up
// at about the moment the driver says it has their order.
func TestAnOrderGivenUpOnAsItsTakenIsNeverDone(t *testing.T) {
	d := socketDriver(t, t.TempDir())
	in := d.mustListen(t)
	const step = 5 * time.Microsecond
	patience := time.Duration(0)
	taken, gaveUp := 0, 0
	for i := range 2000 {
		do := fmt.Sprint("order ", i)
		g, err := d.give(order{do}, time.Now().Add(patience))
		if err != nil {
			gaveUp++
			patience += step
			continue
		}
		taken++
		patience -= step
		in.wantNext(t, do)
		in.answerNext("did it", nil)
		wantReply(t, g, "did it", "")
	}
	if !in.closeIfEmpty() {
		t.Error("the driver would do an order whose command gave up")
	}
	if taken == 0 || gaveUp == 0 {
		t.Errorf("%d orders were taken and %d given up on, want some of each", taken, gaveUp)
	}
}

// halfGiven is an order the driver says it has, whose command has yet to say that
// it knows.
func halfGiven(t *testing.T, in *inbox) (command net.Conn, lines *json.Decoder) {
	t.Helper()
	command, conn := net.Pipe()
	t.Cleanup(func() { command.Close() })
	go in.receive(conn)
	json.NewEncoder(command).Encode(order{"half given"})
	lines = json.NewDecoder(command)
	if err := lines.Decode(&orderReply{}); err != nil {
		t.Fatalf("the driver doesn't say it has the order: %v", err)
	}
	return command, lines
}

func TestAnExitingDriverWaitsForAnOrderItSaidItHas(t *testing.T) {
	in := socketDriver(t, t.TempDir()).mustListen(t)
	command, _ := halfGiven(t, in)
	closed := make(chan bool, 1)
	go func() { closed <- in.closeIfEmpty() }()
	select {
	case <-closed:
		t.Fatal("the driver didn't wait for the order's command")
	case <-time.After(20 * time.Millisecond):
	}
	json.NewEncoder(command).Encode(order{})
	if <-closed {
		t.Error("the driver exits with an order to answer")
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
	json.NewEncoder(command).Encode(order{"too late"})
	if err := json.NewDecoder(command).Decode(&orderReply{}); err == nil {
		t.Error("the driver says it has the order")
	}
}

func TestADriverTellsACommandThatWasTooSlowThatItDidNothing(t *testing.T) {
	in := socketDriver(t, t.TempDir()).mustListen(t)
	shortWait(t, &driverHearsIn)
	_, lines := halfGiven(t, in)
	var reply orderReply
	if err := lines.Decode(&reply); err != nil {
		t.Fatal(err)
	}
	if want := "the driver did nothing: it didn't hear in time that you knew it had your order"; reply.Refused != want {
		t.Errorf("the driver says %q, want %q", reply.Refused, want)
	}
	if !in.closeIfEmpty() {
		t.Error("the driver would do the order")
	}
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

func TestACommandSaysWhenItWaitsLongForTheReply(t *testing.T) {
	d := socketDriver(t, t.TempDir())
	d.inProcess = true // keeps the warnings
	in := d.mustListen(t)
	g := d.mustGive(t, "anything")
	in.wantNext(t, "anything")
	shortWait(t, &longReply)
	time.AfterFunc(300*time.Millisecond, func() { in.answerNext("did it", nil) })
	wantReply(t, g, "did it", "")
	want := []string{d.task.ID() + "'s driver has what you asked for, and hasn't done it yet; still waiting"}
	if !slices.Equal(d.warnings, want) {
		t.Errorf("the command warns %q, want %q", d.warnings, want)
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

func TestADriverListensWhereADeadOneDid(t *testing.T) {
	d := socketDriver(t, t.TempDir())
	dead := d.mustListen(t)
	dead.listener.(*net.UnixListener).SetUnlinkOnClose(false) // a dead driver leaves its socket
	dead.listener.Close()

	in := d.mustListen(t)
	d.mustGive(t, "anything")
	in.wantNext(t, "anything")
}
