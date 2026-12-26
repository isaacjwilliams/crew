package main

// How a command hands a running task's driver an order: over a Unix socket the
// driver listens on. No driver listens yet, and no command sends one:
// plans/worker-state-machine.md says when they will.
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
	"sync"
	"time"
)

// An order is what a command asks of a task's driver.
type order struct {
	Do string `json:"do,omitempty"`
}

// An orderReply says what the driver did, or why it did nothing.
type orderReply struct {
	Did     string `json:"did,omitempty"`
	Refused string `json:"refused,omitempty"`
}

// driverHearsIn is how long the driver and a command each wait for the other
// while an order is handed over. It's also how long a command waits for what the
// driver did before it says that it's still waiting. Tests shorten it.
var driverHearsIn = 5 * time.Second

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

	mu       sync.Mutex // guards what's below
	orders   []takenOrder
	offered  int        // orders the driver said it has, whose commands haven't confirmed yet
	confirms *sync.Cond // signalled when offered falls
	closed   bool
}

func newInbox(listener net.Listener) *inbox {
	in := &inbox{listener: listener}
	in.confirms = sync.NewCond(&in.mu)
	return in
}

// listen starts to take orders for the task. Call it with the driver lock held, so
// a socket that's there already is a dead driver's.
func (d driver) listen() (*inbox, error) {
	path, err := d.socket()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(d.runsDir(), 0o755); err != nil {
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

// socket is the path of the socket the task's driver listens on: in the task's
// runs folder, or under a short name in /tmp when that's too long. A command has
// to find the driver's, whatever its own environment says. So it's never in
// $TMPDIR, and it's the same however CREW_HOME spells the home.
func (d driver) socket() (string, error) {
	path, err := canonical(filepath.Join(d.runsDir(), "drive.sock"))
	if err != nil || len(path) <= maxSocketPath {
		return path, err
	}
	return fmt.Sprintf("/tmp/crew-%.8x.sock", sha256.Sum256([]byte(path))), nil
}

// receive takes the order conn brings, once its command knows the driver has it.
// It drops an order that comes once the inbox has closed, without a word.
func (in *inbox) receive(conn net.Conn) {
	conn.SetDeadline(time.Now().Add(driverHearsIn))
	o := takenOrder{conn: conn}
	lines := json.NewDecoder(conn)
	if lines.Decode(&o.order) != nil || !in.offer() {
		conn.Close()
		return
	}
	err := json.NewEncoder(conn).Encode(orderReply{})
	if err == nil {
		err = lines.Decode(&order{})
	}
	if err != nil {
		// The command has most likely given up. One that was only slow learns that
		// its order won't be done.
		o.reply("", errors.New("the driver did nothing: it didn't hear in time that you knew it had your order"))
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if err == nil {
		in.orders = append(in.orders, o)
	}
	in.offered--
	in.confirms.Broadcast()
}

// offer reports whether the driver still takes orders. If so, the inbox stays open
// until the command of the one it's asked about has confirmed it, or given up.
func (in *inbox) offer() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	if !in.closed {
		in.offered++
	}
	return !in.closed
}

// next is the oldest order in the inbox, if there's one. It stays there until
// answerNext takes it out.
func (in *inbox) next() (o takenOrder, ok bool) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if len(in.orders) == 0 {
		return takenOrder{}, false
	}
	return in.orders[0], true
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

// closeIfEmpty stops taking orders, so the driver can exit, and reports whether it
// did. It doesn't while the driver has an order to answer. It first waits for the
// command of any order that's being handed over.
func (in *inbox) closeIfEmpty() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	for in.offered > 0 && len(in.orders) == 0 {
		in.confirms.Wait()
	}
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
	driver
	conn  net.Conn
	lines *json.Decoder
}

// give hands o to the driver that runs d's task, in another process. It fails with
// errNotTaken when that driver doesn't say by the deadline that it has the order.
func (d driver) give(o order, deadline time.Time) (givenOrder, error) {
	path, err := d.socket()
	if err != nil {
		return givenOrder{}, err
	}
	conn, err := (&net.Dialer{Deadline: deadline}).Dial("unix", path)
	if err != nil {
		return givenOrder{}, errNotTaken
	}
	g := givenOrder{d, conn, json.NewDecoder(conn)}
	conn.SetDeadline(deadline)
	send := json.NewEncoder(conn)
	if send.Encode(o) != nil || g.lines.Decode(&orderReply{}) != nil || send.Encode(order{}) != nil {
		conn.Close()
		return givenOrder{}, errNotTaken
	}
	conn.SetDeadline(time.Time{})
	return g, nil
}

// reply waits for what the driver did, however long it takes: the driver may
// first have to finish a step of crew's own, a push say, or end a call.
func (g givenOrder) reply() (did string, err error) {
	defer g.conn.Close()
	var reply orderReply
	read := make(chan error, 1)
	go func() { read <- g.lines.Decode(&reply) }()
	select {
	case err = <-read:
	case <-time.After(driverHearsIn):
		g.warn("%s's driver has what you asked for, and hasn't done it yet; still waiting", g.task.ID())
		err = <-read
	}
	if err != nil {
		return "", fail("crew can't tell what was done: %s's driver exited before it said. Look at where the task is before you try again", g.task.ID())
	}
	if reply.Refused != "" {
		return "", fail("%s", reply.Refused)
	}
	return reply.Did, nil
}
