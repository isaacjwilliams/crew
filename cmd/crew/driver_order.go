package main

import "slices"

// Some records are ordered by what each says it comes after (Record.After): the
// driver's own, the notes that wait for one of its calls, the automated reviews
// it counts in a pass, and the security reviews that settle what it found. So
// their order doesn't rest on clocks: a task may move here from a machine whose
// clock is fast, or this machine's clock may be set back, and a record on file is
// then timed later than the ones that come after it.

// isDrivers says whether the record is of a kind only the driver writes: the steps
// a task enters, the calls made there, what its security reviews found and what it
// decided of evidence from before a change.
func (r Record) isDrivers() bool {
	return r.Stepped() != nil || r.Called() != nil || r.CallEnded() != nil || r.SecurityFindings() != nil || r.EvidenceJudged() != nil
}

// isOrdered says whether the record is one of the ordered ones, whichever command
// wrote it.
func (r Record) isOrdered() bool {
	return r.isDrivers() || r.FollowedUp().holdsNote() || r.AutomatedReview() != nil || r.SecurityReview() != nil
}

// setAfter gives added back with After set on each ordered record: the latest
// of those on file and of those added before it.
func setAfter(onFile, added []Record) []Record {
	all := slices.Clone(onFile)
	for _, r := range added {
		if r.isOrdered() {
			r.After = latest(all)
		}
		all = append(all, r)
	}
	return all[len(onFile):]
}

// latest are the IDs of the ordered records that no other says it comes after.
// There's one, or several once git has merged two clones that both added some,
// or where reviews were recorded before they said what they came after.
func latest(records []Record) []string {
	hasLater := map[string]bool{}
	for _, r := range records {
		for _, id := range r.After {
			hasLater[id] = true
		}
	}
	var ids []string
	for _, r := range records {
		if r.isOrdered() && !hasLater[r.ID] {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

// inOrder are the ordered records, each behind those it comes after. Where
// that leaves the order open, as between two clones' records, the earlier time
// comes first, and on a tie the earlier line. A record that comes after all the
// others goes last and leaves their order as it was, whatever its time.
func inOrder(records []Record) []Record {
	waiting := slices.DeleteFunc(slices.Clone(records), func(r Record) bool { return !r.isOrdered() })
	slices.SortStableFunc(waiting, func(a, b Record) int { return a.At.Compare(b.At) })
	placed := map[string]bool{}
	isNext := func(r Record) bool {
		return !slices.ContainsFunc(r.After, func(id string) bool { return !placed[id] })
	}
	var ordered []Record
	for len(waiting) > 0 {
		next := max(slices.IndexFunc(waiting, isNext), 0) // none is next only in a circle, which crew never writes
		placed[waiting[next].ID] = true
		ordered = append(ordered, waiting[next])
		waiting = slices.Delete(waiting, next, next+1)
	}
	return ordered
}

// lastDriverRecord is the last of the ordered records that is picks, if there is
// one.
func lastDriverRecord(records []Record, is func(Record) bool) (last Record, ok bool) {
	for _, r := range slices.Backward(inOrder(records)) {
		if is(r) {
			return r, true
		}
	}
	return Record{}, false
}
