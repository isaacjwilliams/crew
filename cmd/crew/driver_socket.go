package main

// How a command hands a running task's driver an order: over a Unix socket the
// driver listens on. What a driver does with one is in driver_steer.go, and so is which
// commands send one.
//
// Each message is one line of JSON:
//
//  1. the command sends the order;
//  2. the driver sends an empty reply at once, to say it has it;
//  3. the command sends an empty order, to say it has heard so;
//  4. the driver sends its reply, once it has carried the order out.
//
// The driver carries out only an order whose command got as far as 3. A command
// that gives up before that knows its order will never be done.

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"
)

// An order is what a command asks of a task's driver.
type order struct {
	Do   string `json:"do,omitempty"`
	Note string `json:"note,omitempty"` // for the worker, or "" for none
}

// stops says whether the order stops the call that runs. A note now stops only one of
// the worker's own, as workerRuns says it is.
func (o order) stops(workerRuns bool) bool {
	return o.Do == doStop || o.cutsShort() || o.Do == doNow && workerRuns
}

// cutsShort says whether the order ends the call that runs with the task left at its
// step, so the step's call runs again later.
func (o order) cutsShort() bool { return o.Do == doPause || o.Do == doQuit }

// doneWithin is how long the order's command waits for the driver to carry it out, or 0
// for however long it takes. A pause, or a machine that stops running the crew, sends its
// orders to every driver here, and one that's stuck mustn't hold it up for good.
func (o order) doneWithin() time.Duration {
	if o.Do == doWrapUp || o.cutsShort() {
		return driverEndsWithin
	}
	return 0
}

// An orderReply says what the driver did, or why it did nothing.
type orderReply struct {
	Did     string `json:"did,omitempty"`
	Refused string `json:"refused,omitempty"`
}

const (
	// driverHearsIn is how long the driver waits on a command: while its order is
	// handed over, and to write the reply. A command's own limit is give's deadline.
	driverHearsIn = 5 * time.Second
	// longReply is how long a command waits for the reply before it says that it's
	// still waiting.
	longReply = 5 * time.Second
)

// A takenOrder is an order the driver has to carry out, and where its reply goes.
type takenOrder struct {
	order
	conn net.Conn
}

// reply tells the order's command what the driver did, or err, why it did
// nothing. A command that has left misses it.
func (o takenOrder) reply(did string, err error) {
	defer o.conn.Close()
	reply := orderReply{Did: did}
	if err != nil {
		reply = orderReply{Refused: err.Error()}
	}
	o.conn.SetDeadline(time.Now().Add(driverHearsIn))
	json.NewEncoder(o.conn).Encode(reply)
}

// An inbox holds the orders a driver has taken and not yet answered, oldest first.
type inbox struct {
	listener net.Listener

	mu           sync.Mutex // guards what's below
	orders       []takenOrder
	handovers    int        // under way: each may still bring an order
	handoverEnds *sync.Cond // signalled when handovers falls
	closed       bool
	quits        bool // an order to quit has come, answered or not

	came chan struct{} // holds a signal once an order has come that sleepUntilOrdered hasn't seen
}

func newInbox(listener net.Listener) *inbox {
	in := &inbox{listener: listener, came: make(chan struct{}, 1)}
	in.handoverEnds = sync.NewCond(&in.mu)
	return in
}

// listen starts to take orders for the task. Call it with the driver lock held, so
// a socket that's there already is a dead driver's.
func (d driver) listen() (*inbox, error) {
	path, err := d.driverSocket(d.task)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(d.runsDir(d.task), 0o755); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	in := newInbox(listener)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return // closed, or broken: either way, a command finds that nobody takes its order
			}
			go in.receive(conn)
		}
	}()
	return in, nil
}

// maxSocketPath is the longest path a socket may have on a Mac. Linux takes a few
// bytes more.
const maxSocketPath = 103

// driverSocket is the path of the socket t's driver listens on: in the task's runs
// folder, or under a short name in /tmp when that's too long. A command has to find
// the driver's, whatever its own environment says. So it's never in $TMPDIR, and
// it's the same however CREW_HOME spells the home.
func (c *Crew) driverSocket(t Task) (string, error) {
	path, err := canonical(filepath.Join(c.runsDir(t), "drive.sock"))
	if err != nil || len(path) <= maxSocketPath {
		return path, err
	}
	sum := sha256.Sum256([]byte(path))
	return fmt.Sprintf("/tmp/crew-%x.sock", sum[:8]), nil
}

// receive goes through the handover of the order conn brings, and puts the order in
// the inbox if its command confirms it. It drops an order that comes once the inbox
// has closed, without a word.
func (in *inbox) receive(conn net.Conn) {
	conn.SetDeadline(time.Now().Add(driverHearsIn))
	o := takenOrder{conn: conn}
	lines := json.NewDecoder(conn)
	if lines.Decode(&o.order) != nil || !in.startHandover() {
		conn.Close()
		return
	}
	err := json.NewEncoder(conn).Encode(orderReply{}) // the driver has it
	if err == nil {
		err = lines.Decode(&order{}) // the command knows
	}
	if err != nil {
		// The command has most likely given up. One that was only slow learns that
		// its order won't be done, before the handover ends and the driver can exit.
		o.reply("", errors.New("the driver did nothing, since your command took too long to answer it: try again"))
	}
	in.endHandover(o, err == nil)
}

// startHandover keeps the inbox open until endHandover, unless it has closed
// already.
func (in *inbox) startHandover() (open bool) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.closed {
		return false
	}
	in.handovers++
	return true
}

// endHandover ends the handover of o, and puts o in the inbox if its command
// confirmed it.
func (in *inbox) endHandover(o takenOrder, confirmed bool) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if confirmed {
		in.orders = append(in.orders, o)
		in.quits = in.quits || o.Do == doQuit
		select {
		case in.came <- struct{}{}:
		default: // signalled already
		}
	}
	in.handovers--
	in.handoverEnds.Broadcast()
}

// awaitOrder waits, while the inbox is empty, for the handovers under way, since each
// may bring an order. So the driver never goes on without an order it said it has.
// Call it with mu held.
func (in *inbox) awaitOrder() {
	for in.handovers > 0 && len(in.orders) == 0 {
		in.handoverEnds.Wait()
	}
}

// next is the oldest order in the inbox, if there's one, once it's clear whether
// one is on its way. It stays there until answerNext takes it out. A nil inbox has
// none.
func (in *inbox) next() (o takenOrder, ok bool) {
	if in == nil {
		return takenOrder{}, false
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	in.awaitOrder()
	if len(in.orders) == 0 {
		return takenOrder{}, false
	}
	return in.orders[0], true
}

// hasOrders says whether the inbox holds an order to answer.
func (in *inbox) hasOrders() bool {
	_, has := in.next()
	return has
}

// holdsStop says whether the inbox holds an order to answer that stops the call that
// ran (order.stops), once it's clear whether one is on its way.
func (in *inbox) holdsStop(workerRuns bool) bool {
	if in == nil {
		return false
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	for {
		if slices.ContainsFunc(in.orders, func(o takenOrder) bool { return o.stops(workerRuns) }) {
			return true
		}
		if in.handovers == 0 {
			return false
		}
		in.handoverEnds.Wait()
	}
}

// toldToQuit says whether an order to quit has come, so the driver starts nothing more.
// None comes to a nil inbox.
func (in *inbox) toldToQuit() bool {
	if in == nil {
		return false
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.quits
}

// sleepUntilOrdered waits until an order has come since the last sleepUntilOrdered, or for limit at
// most. None comes to a nil inbox.
func (in *inbox) sleepUntilOrdered(limit time.Duration) {
	var came chan struct{}
	if in != nil {
		came = in.came
	}
	select {
	case <-came:
	case <-time.After(limit):
	}
}

// answerNext takes the oldest order out of the inbox, and tells its command what
// the driver did, or err, why it did nothing.
func (in *inbox) answerNext(did string, err error) {
	in.mu.Lock()
	o := in.orders[0]
	in.orders = in.orders[1:]
	in.mu.Unlock()
	o.reply(did, err)
}

// noteRecorded takes the note out of the oldest order, which the inbox still holds,
// once the note is on record: nothing then records it again.
func (in *inbox) noteRecorded() {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.orders[0].Note = ""
}

// closeIfEmpty stops taking orders, so the driver can exit, unless the inbox holds
// one to answer or one is on its way, and reports whether it did.
func (in *inbox) closeIfEmpty() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.awaitOrder()
	if len(in.orders) > 0 {
		return false
	}
	in.closed = true
	in.listener.Close()
	return true
}

// errNotTaken is that no driver took the order, so it will never be done.
var errNotTaken = errors.New("no driver took the order")

// A givenOrder is one the task's driver has taken, whose reply is still to come.
type givenOrder struct {
	*Crew
	task  Task
	conn  net.Conn
	lines *json.Decoder
}

// give hands o to the driver that runs t, in another process. It fails with
// errNotTaken when that driver doesn't say by the deadline that it has the order.
func (c *Crew) give(t Task, o order, deadline time.Time) (givenOrder, error) {
	path, err := c.driverSocket(t)
	if err != nil {
		return givenOrder{}, err
	}
	if !ownFile(path) { // in /tmp, anyone can take the name
		return givenOrder{}, errNotTaken
	}
	conn, err := (&net.Dialer{Deadline: deadline}).Dial("unix", path)
	if err != nil {
		return givenOrder{}, errNotTaken
	}
	conn.SetDeadline(deadline)
	lines := json.NewDecoder(conn)
	if handOverOrder(o, conn, lines) != nil {
		conn.Close()
		return givenOrder{}, errNotTaken
	}
	conn.SetDeadline(time.Time{})
	return givenOrder{c, t, conn, lines}, nil
}

// handOverOrder goes through the command's side of the handover of o on conn, whose
// messages lines reads. When it fails, the driver won't carry o out.
func handOverOrder(o order, conn net.Conn, lines *json.Decoder) error {
	send := json.NewEncoder(conn)
	if err := send.Encode(o); err != nil {
		return err
	}
	if err := lines.Decode(&orderReply{}); err != nil { // the driver has it
		return err
	}
	return send.Encode(order{}) // the command knows
}

// reply waits for what the driver did: up to within, or however long it takes when
// that's 0. The driver may first have to finish a step of crew's own, a push say, or end
// a call.
func (g givenOrder) reply(within time.Duration) (did string, err error) {
	defer g.conn.Close()
	if within > 0 {
		g.conn.SetReadDeadline(time.Now().Add(within))
	}
	var reply orderReply
	read := make(chan error, 1)
	go func() { read <- g.lines.Decode(&reply) }()
	select {
	case err = <-read:
	case <-time.After(longReply):
		// Printed, not warned. Neither would help a caller in-process: it's shown
		// nothing that's printed, and hears a warning only once the wait is over.
		g.printf("%s's driver has what you asked for, and hasn't done it yet; still waiting\n", g.task.ID())
		err = <-read
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return "", fail("%s's driver hasn't done what it was told to within %s: it's stuck, or still busy with something else", g.task.ID(), plainDuration(int(within.Seconds())))
	}
	if err != nil {
		return "", fail("crew can't tell what was done: %s's driver exited before it said. Look at where the task is before you try again", g.task.ID())
	}
	if reply.Refused != "" {
		return "", fail("%s", reply.Refused)
	}
	return reply.Did, nil
}

// userID is the user crew runs as. Tests change it.
var userID = os.Getuid

// ownFile reports whether there's a file at path that belongs to the user crew runs
// as. A link is judged by who made it.
func ownFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Sys().(*syscall.Stat_t).Uid == uint32(userID())
}
