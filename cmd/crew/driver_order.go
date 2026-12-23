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

// afterThoseBefore are the added records, each of the driver's saying which ones
// it comes after: among records, and among the added ones before it.
func afterThoseBefore(records, added []Record) []Record {
	all := slices.Clone(records)
	for _, r := range added {
		if r.byDriver() {
			r.After = notFollowed(all)
		}
		all = append(all, r)
	}
	return all[len(records):]
}

// notFollowed are the IDs of the driver's records that no other comes after.
// There's one, or one from each clone once git has merged two that both added
// some.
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
	byTime := slices.DeleteFunc(slices.Clone(records), func(r Record) bool { return !r.byDriver() })
	slices.SortStableFunc(byTime, func(a, b Record) int { return a.At.Compare(b.At) })
	unplaced := map[string]Record{}
	for _, r := range byTime {
		unplaced[r.ID] = r
	}
	var ordered []Record
	var place func(id string)
	place = func(id string) {
		r, ok := unplaced[id]
		if !ok {
			return
		}
		delete(unplaced, id)
		for _, before := range r.After {
			place(before)
		}
		ordered = append(ordered, r)
	}
	for _, r := range byTime {
		place(r.ID)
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
