package main

// The ledger as one look at it finds it, for crew status, whose live view builds a
// report from every task there is every few seconds.
//
// A Crew from looks has a snapshot, and passes it to each Doc it finds: a file read once
// for that look isn't read for it again. Only what shows the ledger looks through one.
// Whatever acts on the ledger has none, and reads a file each time it needs a value from
// it, which another process may have changed since the last time.

import (
	"maps"
	"os"
	"sync"
	"time"
)

// A ledgerSnapshot is what one look at the ledger, and at the sessions that work on it,
// has read so far.
type ledgerSnapshot struct {
	listings    fileReads[[]string]          // the ledger files in a folder
	formats     fileReads[struct{}]          // whether a project's ledger is in this crew's format: an error says it isn't
	frontMatter fileReads[map[string]string] // a ledger file's
	records     fileReads[[]Record]          // a records file's
	limited     fileReads[bool]              // whether a records file names a usage limit
	background  fileReads[backgroundWork]    // what a session's transcript says still runs
}

// looks gives a crew for each look at the ledger, one after another. Each sees the
// ledger as it is by then, and reads again only the files that changed since the last.
func (c *Crew) looks() func() *Crew {
	last := &ledgerSnapshot{}
	return func() *Crew {
		last = last.next()
		look := *c
		look.snapshot = last
		return &look
	}
}

// next is the snapshot of the look after s's.
func (s *ledgerSnapshot) next() *ledgerSnapshot {
	return &ledgerSnapshot{
		listings:    s.listings.next(),
		formats:     s.formats.next(),
		frontMatter: s.frontMatter.next(),
		records:     s.records.next(),
		limited:     s.limited.next(),
		background:  s.background.next(),
	}
}

// fileReads are one kind of thing a look has read from files, by the file's path.
type fileReads[V any] struct {
	mu     sync.Mutex // the live view draws one look's report while it builds the next
	now    map[string]fileRead[V]
	before map[string]fileRead[V] // what the look before this one read
}

// A fileRead is what crew read from a file, and the file as it was just before.
type fileRead[V any] struct {
	value V
	err   error
	file  os.FileInfo // nil when there was none
	at    time.Time
}

// of is what read makes of the file at path. It calls read once for the look at most,
// and not at all when the file is as the look before this one read it.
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

// next is what the look after this one starts from.
func (r *fileReads[V]) next() fileReads[V] {
	r.mu.Lock()
	defer r.mu.Unlock()
	return fileReads[V]{before: maps.Clone(r.now)}
}
