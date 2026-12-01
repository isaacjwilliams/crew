package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// UserCheck, a user_check record, is the user's agreement that one of the
// task's criteria is theirs to check, a live smoke test say, so its worker may
// leave it to them: crew hand-over lets its evidence say the check wasn't run.
// crew user-check writes it, and crew migrate wrote one for each criterion a
// brief started "User check:" and each a decision of the user's named.
type UserCheck struct {
	// The criterion's first line, as AcceptanceCriteria gives it, which finds it
	// however the criteria are renumbered.
	Criterion string `json:"criterion"`
	Why       string `json:"why"`
}

func init() {
	registerPayload("user_check", &UserCheck{})
	registerView(criteriaHeading, withUserChecks)
}

func (r Record) UserCheck() *UserCheck { p, _ := r.Payload.(*UserCheck); return p }

func (u *UserCheck) check() error {
	if strings.TrimSpace(u.Criterion) == "" || strings.TrimSpace(u.Why) == "" {
		return errors.New("a user_check record needs its criterion and its why")
	}
	return nil
}

// UserChecks are the numbers of the criteria the user checks themselves, which
// a worker may leave to them: those a user_check record covers. A check whose
// criterion the brief no longer has covers none, until it's recorded again.
func (t Task) UserChecks() (map[int]bool, error) {
	records, err := t.Records()
	if err != nil {
		return nil, err
	}
	covered, _ := userChecks(t.AcceptanceCriteria(), records)
	checks := map[int]bool{}
	for n := range covered {
		checks[n] = true
	}
	return checks, nil
}

// userChecks are the user_check records among records: covered holds each
// under the number of the criterion it covers now, the one whose first line it
// holds, wherever the criteria put it; gone holds those that cover none.
func userChecks(criteria []string, records []Record) (covered map[int][]Record, gone []Record) {
	covered = map[int][]Record{}
	for _, r := range records {
		u := r.UserCheck()
		if u == nil {
			continue
		}
		if n := criterionNumber(criteria, u.Criterion); n > 0 {
			covered[n] = append(covered[n], r)
		} else {
			gone = append(gone, r)
		}
	}
	return covered, gone
}

// tellApart refuses criterion n when another criterion has the same first
// line, since a user check names its criterion by that line.
func tellApart(criteria []string, n int) error {
	if criterionNumber(criteria, criteria[n-1]) != n {
		return fmt.Errorf("another criterion has the same first line as criterion %d, \"%s\": reword one, so a user check can tell them apart", n, criteria[n-1])
	}
	return nil
}

// criterionNumber is the number of the one criterion whose first line is first,
// or 0 when none is, or more than one, so a user check can't tell which.
func criterionNumber(criteria []string, first string) int {
	n := 0
	for i, c := range criteria {
		if c != first {
			continue
		}
		if n > 0 {
			return 0
		}
		n = i + 1
	}
	return n
}

const criteriaHeading = "## Acceptance criteria"

// criterionEnds is where each criterion ends among lines, a section's lines
// with their comments blanked: the index of its "- " line, or of the last of
// the indented lines that continue it, blank lines among them. It finds the
// criteria AcceptanceCriteria does, in the same order.
func criterionEnds(lines []string) []int {
	var ends []int
	open := false // whether an indented line would continue the last criterion
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "- "):
			ends, open = append(ends, i), true
		case strings.TrimSpace(l) == "":
		case open && indented(l):
			ends[len(ends)-1] = i
		default:
			open = false
		}
	}
	return ends
}

func indented(l string) bool { return strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t") }

// withUserChecks is the task file's lines with each recorded user check under
// the criterion it covers, saying when it was recorded and why, and below the
// criteria any that cover none. When crew can't read the records, the section
// says why: until crew migrate, a project's records don't hold its user checks.
func withUserChecks(t Task, ls []string) []string {
	records, unread := t.Records()
	covered, gone := userChecks(t.AcceptanceCriteria(), records)
	start := slices.Index(ls, criteriaHeading)
	if start < 0 || (unread == nil && len(covered)+len(gone) == 0) {
		return ls
	}
	if unread != nil {
		return slices.Insert(ls, start+1, "crew can't read the user checks recorded: "+unread.Error())
	}
	end := start + 1 + len(sectionLines(ls[start:], criteriaHeading))
	section := ls[start+1 : end]
	// uncommented keeps a line for each line, so its indexes are section's.
	criterionAt := map[int]int{}
	for i, e := range criterionEnds(uncommented(section)) {
		criterionAt[e] = i + 1
	}
	out := slices.Clone(ls[:start+1])
	for i, l := range section {
		out = append(out, l)
		for _, r := range covered[criterionAt[i]] {
			out = append(out, "  - User check, recorded "+stamp(r)+": "+r.UserCheck().Why)
		}
	}
	if len(gone) > 0 {
		out = append(trimBlankEnd(out), "")
		for _, r := range gone {
			out = append(out, fmt.Sprintf("The user check recorded %s covers no criterion: no single criterion of the brief has the first line \"%s\".", stamp(r), r.UserCheck().Criterion))
		}
		out = append(out, "")
	}
	return append(out, ls[end:]...)
}
