package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// said is what a command says of an order: what was done, or why nothing was.
func said(did string, err error) string {
	if err != nil {
		return "refused: " + err.Error()
	}
	return did
}

func wantReply(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("the command says\n%q\nwant\n%q", got, want)
	}
}

// An order that comes as the driver exits is left alone, so its command finds no
// driver running and does it itself.
func TestADriverTakesNoOrderOnceItExits(t *testing.T) {
	in := &inbox{closed: true}
	command, conn := net.Pipe()
	defer command.Close()
	go in.receive(conn)
	if err := json.NewEncoder(command).Encode(order{Do: doStop}); err != nil {
		t.Fatal(err)
	}
	if err := json.NewDecoder(command).Decode(&orderReply{}); err == nil {
		t.Error("the driver says it has the order")
	}
}

// A command whose driver exits with its order in hand can't say what was done.
func TestACommandSaysWhenItsDriverExitsBeforeItReplies(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	d := driver{Crew: f.Crew, task: task}
	in, err := d.listen()
	if err != nil {
		t.Fatal(err)
	}
	g, err := d.give(order{Do: doStop}, time.Now().Add(10*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	h, _ := in.next()
	h.conn.Close()
	in.listener.Close()
	wantReply(t, said(g.reply()), "refused: "+task.ID()+"'s driver exited before it said what it did: look at where the task is before you try again")
}

// A home whose path is too long for a socket's still gets one.
func TestDriverSocketFitsALongHome(t *testing.T) {
	task := newTestCrew(t, "git").task(t)
	one := driver{Crew: &Crew{Home: "/" + strings.Repeat("h", 200)}, task: task}.socket()
	other := driver{Crew: &Crew{Home: "/" + strings.Repeat("i", 200)}, task: task}.socket()
	if len(one) > maxSocketPath || one == other || filepath.Dir(one) != filepath.Clean(os.TempDir()) {
		t.Errorf("two homes' sockets are %s and %s, want a short path each in the temporary directory", one, other)
	}
}
