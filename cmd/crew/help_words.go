package main

// The sections of crew help that say what the ledger's words mean: its
// statuses, kinds, tiers, checks and keys. A value from one of crew's lists
// gets its meaning from the map beside that list.

import (
	"fmt"
	"slices"

	"charm.land/lipgloss/v2"
)

func init() {
	for _, s := range taskStatuses {
		addWord(helpTaskStatuses, string(s), taskStatusMeans[s])
	}
	addWord(helpTaskStatuses, string(Unknown), "crew can't tell from the task's records")
	// Two rows under the statuses that group them.
	all := append(slices.Clone(taskStatuses), Unknown)
	where := func(holds func(Status) bool) string {
		in := slices.DeleteFunc(slices.Clone(all), func(s Status) bool { return !holds(s) })
		return lipgloss.Wrap(andList(in), 50, "")
	}
	addWord(helpTaskStatuses, "In flight:", where(Status.InFlight))
	addWord(helpTaskStatuses, "Finished:", where(Status.Finished))

	for _, s := range goalStatuses {
		addWord(helpGoalStatuses, string(s), goalStatusMeans[s])
	}

	// Proposal statuses and keys have no list in crew, so nothing checks that
	// these are all of them.
	addWord(helpProposalStatuses, "open", "kept, not acted on")
	addWord(helpProposalStatuses, "deferred", "set aside; can still be promoted")
	addWord(helpProposalStatuses, "accepted", "a task took up its work, or its Target:\nchange is made. To correct a wrong task,\nedit the file")
	addWord(helpProposalStatuses, "rejected", "not wanted; its Log says why")
	addWord(helpProposalStatuses, "obsolete", "done or superseded; reopen it with open")

	for _, k := range kinds {
		addWord(helpKinds, string(k.kind), k.means)
	}

	for _, r := range risks {
		addWord(helpRisks, string(r), fmt.Sprintf("%s.\n%s", r.Look(), riskMeans[r]))
	}

	for _, check := range missedBy {
		addWord(helpMissedBy, check, missedByMeans[check])
	}

	addWord(helpKeys, "status", "a task's: abandoned, or merged when it has no\nPR. A proposal's: one of those above")
	addWord(helpKeys, "kind, missed_by", "as above")
	addWord(helpKeys, "risk", orList(risks))
	addWord(helpKeys, "priority", "a whole number; higher is dispatched first")
	addWord(helpKeys, "model", orList(models)+"; empty is Claude\nCode's default")
	addWord(helpKeys, "effort", orList(efforts)+";\nempty is your own setting")
	addWord(helpKeys, "auto_review", autoReviewOff+" turns automated review off, unless\nthe task is high risk")
	addWord(helpKeys, "pre_pr_review", prePRReviewOff+" skips the simplify pass and casual\nobserver, unless the task is high risk")
	addWord(helpKeys, "pr_mode", "draft, ready or none (no PR)")
	addWord(helpKeys, "fixes", "the merged task that caused a fix's defect,\nor unknown")
	addWord(helpKeys, "depends_on", "IDs of tasks to merge first, or spikes to\nbe done; <project>/<id> in another project")
	addWord(helpKeys, "go_ahead", "see crew set")
	addWord(helpKeys, "base", "the branch the task starts from and its PR\ntargets. Set it to move a stacked task, to\nmain if its parent is abandoned: crew tick\ndoes the rest")
	addWord(helpKeys, "task", "a proposal's: the task that took up its\nwork")
	addWord(helpKeys, "size", "a proposal's: S, M or L")
	addWord(helpKeys, "revisit_when", "a proposal's: when it's worth acting on")
}

// addWord adds a word and what it means to a section of crew help, after the
// ones already there: the count of entries only grows.
func addWord(section helpSection, word, means string) {
	addHelp(helpEntry{section: section, order: len(helpEntries), usage: word, text: means})
}
