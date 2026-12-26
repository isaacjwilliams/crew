package main

import "slices"

// Some records are ordered by what each says it comes after (Record.After): the
// driver's own, of the steps a task enters, the calls it makes and what a
// security review found, and the automated reviews it counts in a pass. So their
// order doesn't rest on clocks: a task may move here from a machine whose clock
// is fast, or this machine's clock may be set back, and a record on file is then
// timed later than the ones that come after it.

// isOrdered says whether the record is of one of those kinds, whichever command
// wrote it.
func (r Record) isOrdered() bool {
	return r.Stepped() != nil || r.Called() != nil || r.CallEnded() != nil || r.AutomatedReview() != nil || r.SecurityFindings() != nil
}

// saysAfter says whether After is set on the record as it's written. A security
// review isn't ordered, but it names the findings it settles.
func (r Record) saysAfter() bool { return r.isOrdered() || r.SecurityReview() != nil }

// setAfter gives added back with After set, from the records on file and those
// added before each: on an ordered record, the latest of them, and on a security
// review, the last security findings, if there are any, and the reviews that
// already settle them, which it replaces.
func setAfter(onFile, added []Record) []Record {
	all := slices.Clone(onFile)
	for _, r := range added {
		if r.isOrdered() {
			r.After = latest(all)
		} else if found, ok := lastSecurityFindings(all); ok && r.SecurityReview() != nil {
			r.After = []string{found.ID}
			for _, earlier := range all {
				if found.settledBy(earlier) {
					r.After = append(r.After, earlier.ID)
				}
			}
		}
		all = append(all, r)
	}
	return all[len(onFile):]
}

// latest are the IDs of the ordered records that no other of them says it comes
// after. There's one, or several once git has merged two clones that both added
// some, or where reviews were recorded before they said what they came after.
func latest(records []Record) []string {
	hasLater := map[string]bool{}
	for _, r := range records {
		if !r.isOrdered() {
			continue
		}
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
