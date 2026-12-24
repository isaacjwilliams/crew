package main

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

// An order is what a command asks of a task's driver, over the socket the driver
// listens on while it runs the task. The command writes it as one JSON line. The
// driver writes back an empty reply at once, to say it has the order, and then
// the reply, once it has carried the order out.
type order struct {
	Do   string `json:"do"`
	Note string `json:"note,omitempty"`
}

// What an order may ask for.
const (
	doStop    = "stop"    // end the running call, and hold the task until a release
	doRelease = "release" // go on from a stop, with the note if there's one
	doNote    = "note"    // give the note to the running call, or else to the next
	doNow     = "now"     // stop the running call, and release the task with the note
)

// An orderReply says what the driver did, or why it did nothing.
type orderReply struct {
	Did     string `json:"did,omitempty"`
	Refused string `json:"refused,omitempty"`
}

// heard is an order the driver has, and where its reply goes.
type heard struct {
	order
	conn net.Conn
}

// answer replies with what the driver did, or err. A command that has left
// misses the reply, but the order was carried out.
func (h heard) answer(did string, err error) {
	defer h.conn.Close()
	reply := orderReply{Did: did}
	if err != nil {
		reply = orderReply{Refused: err.Error()}
	}
	h.conn.SetDeadline(time.Now().Add(driverHearsIn))
	json.NewEncoder(h.conn).Encode(reply)
}

// inbox holds the orders a driver has heard and not yet answered, oldest first.
// A nil inbox has none.
type inbox struct {
	listener net.Listener
	mu       sync.Mutex // guards orders and closed
	orders   []heard
	closed   bool
}

// listen starts to hear orders for t. Call it with t's driver lock held, so a
// socket that's there already is a dead driver's.
func (c *Crew) listen(t Task) (*inbox, error) {
	path := c.driverSocket(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	in := &inbox{listener: listener}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return // the inbox has closed
			}
			go in.receive(conn)
		}
	}()
	return in, nil
}

// maxSocketPath is the longest path a socket may have on a Mac. Linux takes a few
// bytes more.
const maxSocketPath = 103

// driverSocket is the path of the socket t's driver listens on: beside its log,
// or under a short name in the temporary directory when that's too long.
func (c *Crew) driverSocket(t Task) string {
	path := c.path("runs", t.Project(), t.ID(), "drive.sock")
	if len(path) <= maxSocketPath {
		return path
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("crew-%.8x.sock", sha256.Sum256([]byte(path))))
}

// receive takes the order conn brings, and tells the command so. An order that
// comes as the driver exits, or whose command has given up, is dropped untold,
// so the command knows nobody has it.
func (in *inbox) receive(conn net.Conn) {
	conn.SetDeadline(time.Now().Add(driverHearsIn))
	h := heard{conn: conn}
	err := json.NewDecoder(conn).Decode(&h.order)
	in.mu.Lock()
	defer in.mu.Unlock()
	if err != nil || in.closed || json.NewEncoder(conn).Encode(orderReply{}) != nil {
		conn.Close()
		return
	}
	in.orders = append(in.orders, h)
}

// next takes the oldest order out of the inbox, if there's one.
func (in *inbox) next() (h heard, ok bool) {
	if in == nil {
		return heard{}, false
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if len(in.orders) == 0 {
		return heard{}, false
	}
	h, in.orders = in.orders[0], in.orders[1:]
	return h, true
}

// putBack makes h the inbox's next order again.
func (in *inbox) putBack(h heard) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.orders = append([]heard{h}, in.orders...)
}

// closeIfEmpty stops hearing orders, unless one waits: the driver has yet to
// answer that.
func (in *inbox) closeIfEmpty() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	if len(in.orders) > 0 {
		return false
	}
	in.closed = true
	in.listener.Close()
	return true
}

// driverHearsIn is how long a command tries to reach the driver that runs its
// task, before it says the driver doesn't answer. Tests shorten it.
var driverHearsIn = 5 * time.Second

// errNotHeard is that no driver took the order.
var errNotHeard = errors.New("no driver took the order")

// given is an order t's driver has taken, whose reply is still to come.
type given struct {
	*Crew
	task    Task
	conn    net.Conn
	replies *json.Decoder
}

// give hands o to the driver that listens for t. It fails with errNotHeard when
// the driver doesn't say, by the deadline, that it has the order.
func (c *Crew) give(t Task, o order, deadline time.Time) (given, error) {
	conn, err := net.DialTimeout("unix", c.driverSocket(t), time.Until(deadline))
	if err != nil {
		return given{}, errNotHeard
	}
	g := given{c, t, conn, json.NewDecoder(conn)}
	conn.SetDeadline(deadline)
	if json.NewEncoder(conn).Encode(o) != nil || g.replies.Decode(&orderReply{}) != nil {
		conn.Close()
		return given{}, errNotHeard
	}
	conn.SetDeadline(time.Time{})
	return g, nil
}

// reply waits for what the driver did. The driver first finishes a step of
// crew's own, a push say, or ends the call.
func (g given) reply() (did string, err error) {
	defer g.conn.Close()
	slow := time.AfterFunc(driverHearsIn, func() {
		g.warn("%s's driver has what you asked for, and hasn't done it yet; still waiting", g.task.ID())
	})
	defer slow.Stop()
	var reply orderReply
	if err := g.replies.Decode(&reply); err != nil {
		return "", fail("%s's driver exited before it said what it did: look at where the task is before you try again", g.task.ID())
	}
	if reply.Refused != "" {
		return "", fail("%s", reply.Refused)
	}
	return reply.Did, nil
}
