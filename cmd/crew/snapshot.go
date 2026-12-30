package main

// Snapshots of the ledger, for crew status, whose live view builds a report from every
// task there is every few seconds.
//
// A Crew from snapshots has one, and passes it to each Doc it finds. What a snapshot keeps
// (a ledgerSnapshot's fields) is read from its file once at most. A task file's sections
// aren't kept: a report asks for few of them. Only what shows the ledger reads through a
// snapshot. Whatever acts on the ledger has none, and reads a file each time it needs a
// value from it, which another process may have changed since the last time.

import (
	"maps"
	"os"
	"sync"
	"time"
)

// A ledgerSnapshot is what has been read so far, for one report say, of the ledger and of
// the sessions that work on it.
type ledgerSnapshot struct {
	listings    fileReads[[]string]          // the ledger files in a folder, whose time changes when one is added, removed or replaced
	formats     fileReads[struct{}]          // that a project's ledger is in this crew's format: an error says it isn't, and isn't kept for the next
	frontMatter fileReads[map[string]string] // a ledger file's
	records     fileReads[[]Record]          // a records file's
	limited     fileReads[bool]              // whether a records file names a usage limit
	statuses    fileReads[stepStatus]        // what a records file says of its task's status
	background  fileReads[backgroundWork]    // what a session's transcript says still runs
}

// snapshots gives a crew with a new snapshot at each call. It sees the ledger as it is by
// then, and reads again only the files that changed since the last one. One call at a time:
// the live view never runs two of the same read at once.
func (c *Crew) snapshots() func() *Crew {
	last := &ledgerSnapshot{}
	return func() *Crew {
		last = last.next()
		with := *c
		with.snapshot = last
		return &with
	}
}

// next is the snapshot after s.
func (s *ledgerSnapshot) next() *ledgerSnapshot {
	return &ledgerSnapshot{
		listings:    s.listings.next(),
		formats:     s.formats.next(),
		frontMatter: s.frontMatter.next(),
		records:     s.records.next(),
		limited:     s.limited.next(),
		statuses:    s.statuses.next(),
		background:  s.background.next(),
	}
}

// fileReads are one kind of thing a snapshot keeps from files, by the file's path.
type fileReads[V any] struct {
	// mu is for the live view, which draws one report while it builds the next. The
	// report's tasks read through its snapshot, which the next snapshot starts from.
	mu     sync.Mutex
	now    map[string]fileRead[V]
	before map[string]fileRead[V] // what the snapshot before this one read
}

// A fileRead is what crew read from a file, and the file as it was just before.
type fileRead[V any] struct {
	value V
	err   error
	file  os.FileInfo // nil when there was none
	at    time.Time
}

// of is what read makes of the file at path. It calls read once at most, and not at all
// when the file is as the snapshot before this one read it.
func (r *fileReads[V]) of(path string, read func() (V, error)) (V, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	got, ok := r.now[path]
	if !ok {
		at := time.Now()
		file, _ := os.Stat(path) // nil when it fails, and then read says why
		if got = r.before[path]; !got.holds(file) {
			got = fileRead[V]{file: file, at: at}
			got.value, got.err = read()
		}
		if r.now == nil {
			r.now = map[string]fileRead[V]{}
		}
		r.now[path] = got
	}
	return got.value, got.err
}

// coarseTime is longer than two changes can be apart and leave a file with the same
// time, on any file system a ledger is likely to be on.
const coarseTime = 2 * time.Second

// holds says whether the file, as it is now, still holds what crew read. An agent's tool
// may write in place, and leave the size as it was. So a file that had only just changed
// when crew read it may have changed again since, and look the same.
func (r fileRead[V]) holds(now os.FileInfo) bool {
	return r.err == nil && r.file != nil && now != nil && sameVersion(r.file, now) &&
		r.at.Sub(r.file.ModTime()) > coarseTime
}

// next is what the snapshot after this one starts from.
func (r *fileReads[V]) next() fileReads[V] {
	r.mu.Lock()
	defer r.mu.Unlock()
	return fileReads[V]{before: maps.Clone(r.now)}
}
