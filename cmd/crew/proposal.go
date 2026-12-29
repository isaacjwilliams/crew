package main

// A proposal's file: who wrote it, the context of the task it becomes, the nits
// a cleanup proposal takes in, the proposal it repeats, and the changes crew
// set refuses on it.

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

type Proposal struct{ Doc }

// CheckSet refuses a crew set that would take an accepted proposal away from
// the task that took up its work: a new or empty task, or another status. It
// guards against mistakes: a lead who means it edits the front matter by hand.
// Any other key passes, and so does the value a key already has.
func (p Proposal) CheckSet(key, value string) error {
	if (key != "task" && key != "status") || value == p.Get(key) {
		return nil
	}
	task := p.Get("task")
	if p.Get("status") != "accepted" || task == "" {
		return nil
	}
	return fail("proposal %s is accepted for task %s, which took up its work, so crew set won't change its %s. Leave it as it is, and raise it with the lead.", p.ID(), task, key)
}

// Author is who wrote the proposal, from its source, as a sentence names them.
// It's empty for a proposal without a source.
func (p Proposal) Author() string {
	s := p.Get("source")
	if task, ok := strings.CutPrefix(s, "worker:"); ok {
		return "the worker on " + task
	}
	return map[string]string{"gardener": "the gardener", "misses": "the misses agent", "user": "the user", "lead": "a lead"}[s]
}

// TaskContext is the Context of the task the proposal becomes: where it came
// from, then each of its sections that has text. A short proposal may have
// only Why it matters.
func (p Proposal) TaskContext() string {
	var b strings.Builder
	fmt.Fprintf(&b, "From proposal `%s` (%s)", filepath.Base(p.Path), p.Path)
	if a := p.Author(); a != "" {
		fmt.Fprintf(&b, ", written by %s", a)
	}
	b.WriteString(". Run normal intake: confirm the objective and its gates with the user.\n")
	if r := p.Get("revisit_when"); r != "" {
		fmt.Fprintf(&b, "\nRevisit when: %s\n", r)
	}
	for _, h := range []string{"Why it matters", "Proposal", "First step"} {
		if text := p.Section("## " + h); text != "" {
			fmt.Fprintf(&b, "\n%s:\n%s\n", h, text)
		}
	}
	return b.String()
}

// Nits are the proposals a cleanup proposal takes in: its nits key holds their
// IDs, space separated, and each is a proposal beside it. An ordinary proposal
// has none. The gardener writes the key as agents/gardener.md says, and
// TestPromoteTakesUpTheNitsOfACleanupTheGardenerWrites checks the two agree.
func (p Proposal) Nits() ([]Proposal, error) {
	var nits []Proposal
	for _, id := range strings.Fields(p.Get("nits")) {
		nit := Proposal{Doc{Path: filepath.Join(filepath.Dir(p.Path), id+".md")}}
		if strings.ContainsRune(id, '/') || !isFile(nit.Path) {
			return nil, fail("proposal %s names the nit %s, which isn't a proposal beside it: correct its nits line, then promote it again", p.ID(), id)
		}
		if slices.Contains(nits, nit) {
			return nil, fail("proposal %s names the nit %s twice: correct its nits line, then promote it again", p.ID(), id)
		}
		nits = append(nits, nit)
	}
	return nits, nil
}

// DuplicateOf is the proposal the gardener judged this one repeats, which its
// duplicate_of key names: a proposal beside it, which may since have been
// removed. ok is false when the key is empty. The gardener writes the key as
// agents/gardener.md says, and TestProposalReadsWhatTheGardenerWrites checks
// the two agree.
func (p Proposal) DuplicateOf() (dup Proposal, ok bool) {
	id := p.Get("duplicate_of")
	if id == "" {
		return Proposal{}, false
	}
	return Proposal{Doc{Path: filepath.Join(filepath.Dir(p.Path), id+".md")}}, true
}

// promotable is whether the proposal's work is still to be taken up: it's open
// or deferred.
func (p Proposal) promotable() bool {
	st := p.Get("status")
	return st == "open" || st == "deferred"
}

// accept marks the proposal accepted for the task that takes up its work, with
// a Log line saying how. Its status and task are written together, so it's
// never accepted without the task.
func (p Proposal) accept(task, how string) error {
	ls, err := p.read()
	if err != nil {
		return err
	}
	if err := p.writeLines(setKey(setKey(setKey(ls, "status", "accepted"), "task", task), "updated", now())); err != nil {
		return err
	}
	return p.Log(how)
}

// takeUp accepts each of the cleanup's nits still open or deferred for task,
// with a Log line naming the cleanup. It returns the IDs it took up, and those
// it left as they were, each with its status. A nit it can't write doesn't
// stop the others: the error names each one that failed.
func (p Proposal) takeUp(nits []Proposal, task string) (took, left []string, err error) {
	for _, nit := range nits {
		if !nit.promotable() {
			settled := nit.Get("status")
			if t := nit.Get("task"); t != "" {
				settled += " for " + t
			}
			left = append(left, nit.ID()+" ("+settled+")")
			continue
		}
		if werr := nit.accept(task, "taken up in task "+task+", with the cleanup "+p.ID()); werr != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", nit.ID(), werr))
			continue
		}
		took = append(took, nit.ID())
	}
	return took, left, err
}
