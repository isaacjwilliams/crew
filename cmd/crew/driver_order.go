package main

import "slices"

// The driver's own records, of the steps a task enters and the calls it makes,
// each say which of them came before (Record.After). So their order doesn't
// rest on clocks: a task may move here from a machine whose clock is fast, or
// this machine's clock may be set back, and a record on file is then timed
// later than the ones that follow it.

// byDriver says whether the record is one of those.
func (r Record) byDriver() bool {
	return r.Stepped() != nil || r.Called() != nil || r.CallEnded() != nil
}

// notFollowed are the IDs of the driver's records that no other comes after:
// the ones its next record follows. There's one, or one from each clone once
// git has merged two that both added some.
func notFollowed(records []Record) []string {
	followed := map[string]bool{}
	for _, r := range records {
		for _, id := range r.After {
			followed[id] = true
		}
	}
	var ids []string
	for _, r := range records {
		if r.byDriver() && !followed[r.ID] {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

// inOrder are the driver's records, each after the ones it follows. Where that
// leaves the order open, as between two clones' records, the earlier time comes
// first, and on a tie the earlier line.
func inOrder(records []Record) []Record {
	var left []Record
	for _, r := range records {
		if r.byDriver() {
			left = append(left, r)
		}
	}
	slices.SortStableFunc(left, func(a, b Record) int { return a.At.Compare(b.At) })
	waiting := map[string]bool{}
	for _, r := range left {
		waiting[r.ID] = true
	}
	var ordered []Record
	for len(left) > 0 {
		next := slices.IndexFunc(left, func(r Record) bool {
			return !slices.ContainsFunc(r.After, func(id string) bool { return waiting[id] })
		})
		next = max(next, 0) // none is free only if the records follow each other in a circle, which crew never writes
		ordered = append(ordered, left[next])
		delete(waiting, left[next].ID)
		left = slices.Delete(left, next, next+1)
	}
	return ordered
}

// lastMade is the last of the driver's records that is picks, if there is one.
func lastMade(records []Record, is func(Record) bool) (last Record, ok bool) {
	for _, r := range slices.Backward(inOrder(records)) {
		if is(r) {
			return r, true
		}
	}
	return Record{}, false
}
