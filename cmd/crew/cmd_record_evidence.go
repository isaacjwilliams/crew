package main

// A worker records what shows each of its task's acceptance criteria holds, and
// a high-risk task's security review, through crew: crew record-evidence and
// crew record-security-review write them as records. record_evidence.go,
// record_security_review.go and record_pr_body.go read them back.
//
// crew evidence, apart from these, publishes the screenshots and other files
// the evidence links to.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

func init() {
	addCommand("record-evidence", cmdRecordEvidence)
	addHelp(helpEntry{
		section: helpTasks,
		order:   273,
		usage:   `crew record-evidence TASK N --on SHA (--ran "<text>" | --not-run "<text>")`,
		text: `Record what shows acceptance criterion N holds,
on commit SHA of the task's branch: what ran and
what it showed, or why the check couldn't run and
what to try. The last one recorded for N stands:
crew show prints it, and crew hand-over reads it`,
	})
}

// crew record-evidence TASK N --on SHA (--ran "<what ran and what it showed>" |
// --not-run "<why it couldn't run, and what to try>"): records what shows the
// task's acceptance criterion N holds, on a commit of the task's branch. A
// later record for N replaces it.
func cmdRecordEvidence(c *Crew, args []string) error {
	const use = `crew record-evidence TASK N --on SHA (--ran "<what ran and what it showed>" | --not-run "<why it couldn't run, and what to try>")`
	if len(args) < 2 {
		return usage(use)
	}
	var on, ran, notRun string
	if rest, err := parseText(args[2:], map[string]*string{"--on": &on, "--ran": &ran, "--not-run": &notRun}, use); err != nil {
		return err
	} else if rest != "" {
		return usage(use)
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	criteria := len(t.AcceptanceCriteria())
	if criteria == 0 {
		return fail("%s's ## Acceptance criteria has no '- ' items to record evidence for", t.ID())
	}
	n, err := strconv.Atoi(args[1])
	if err != nil || n < 1 || n > criteria {
		return fail("%s has acceptance criteria 1 to %d, not %s: give the number of the one this evidence shows", t.ID(), criteria, args[1])
	}
	// Whether the check ran is which flag is given; an empty text after it
	// states nothing.
	saysRan, saysNotRun := slices.Contains(args[2:], "--ran"), slices.Contains(args[2:], "--not-run")
	shows := strings.TrimSpace(ran + notRun)
	switch {
	case saysRan == saysNotRun:
		return fail(`say whether the check ran: --ran "<what ran and what it showed>", or --not-run "<why it couldn't run, and what to try>"`)
	case shows == "" && saysRan:
		return fail("--ran is empty: say what ran and what it showed")
	case shows == "":
		return fail("--not-run is empty: say why the check couldn't run, and what to try")
	case on == "":
		return fail("name the commit the check ran on, with --on <sha>")
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	// The worker names the commit from its worktree, so HEAD means its HEAD.
	checkout := p.Repo()
	if wt := t.Worktree(); wt != "" && isDir(wt) {
		checkout = wt
	}
	sha, err := branchCommit(t, checkout, on)
	if err != nil {
		return err
	}
	if err := c.lock(); err != nil {
		return err
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	r := newRecord("crew record-evidence", records)
	r.Payload = &CriterionEvidence{Criterion: n, Commit: sha, Ran: saysRan, Shows: shows}
	if err := t.AddRecords(r); err != nil {
		return err
	}
	c.commit("record-evidence " + t.ID())
	fmt.Printf("recorded criterion %d's evidence, on %s\n", n, cut(sha, 12))
	return nil
}

// branchCommit is the full SHA of the commit on names in checkout, which must
// be on the task's branch, here or on origin, and hold some of the task's own
// work: evidence shows the work the user would merge, and a commit the branch
// only has from its base shows none of it.
func branchCommit(t Task, checkout, on string) (string, error) {
	sha, _ := git(checkout, "rev-parse", "--verify", "--quiet", on+"^{commit}")
	if sha == "" {
		return "", fail("%s isn't a commit in %s", on, checkout)
	}
	branch := t.Branch()
	if branch == "" {
		return "", fail("the task has no branch yet, so %s can't be on it", on)
	}
	onBranch := slices.ContainsFunc([]string{"refs/heads/" + branch, "refs/remotes/origin/" + branch}, func(ref string) bool {
		return gitOK(checkout, "merge-base", "--is-ancestor", sha, ref)
	})
	if !onBranch {
		return "", fail("%s isn't on the task's branch %s, here or on origin: record the evidence on a commit of the branch", on, branch)
	}
	if heldByBase(t, checkout, sha) {
		return "", fail("%s holds none of the task's own work, only what its branch has from %s: record the evidence on a commit of the branch's own", on, t.Base())
	}
	return sha, nil
}

// heldByBase says whether the task's branch has commit sha only from its base.
func heldByBase(t Task, checkout, sha string) bool {
	return slices.ContainsFunc(basesOf(t), func(base string) bool { return gitOK(checkout, "merge-base", "--is-ancestor", sha, base) })
}

// basesOf are the commits the task's own work comes after: its base, and each commit
// crew recorded it starting from: base_sha, and the earlier_base_shas a restack moved
// it from, which a rebased parent no longer has.
func basesOf(t Task) []string {
	return append([]string{"refs/remotes/origin/" + t.Base()}, strings.Fields(t.Get("base_sha")+" "+t.Get("earlier_base_shas"))...)
}

func init() {
	addCommand("record-security-review", cmdRecordSecurityReview)
	addHelp(helpEntry{
		section: helpTasks,
		order:   276,
		usage:   `crew record-security-review TASK "<findings>"`,
		text: `Record a high-risk task's security review: what it
found, and what was done about each finding. The
last one recorded stands: crew show prints it, and
crew hand-over, the merge check and crew status
read it`,
	})
}

// crew record-security-review TASK "<what it found, and what was done about
// each>": records a high-risk task's /security-review. A later record replaces
// it.
func cmdRecordSecurityReview(c *Crew, args []string) error {
	if len(args) != 2 {
		return usage(`crew record-security-review TASK "<what it found, and what was done about each>"`)
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	findings := strings.TrimSpace(args[1])
	if findings == "" {
		return fail("say what the security review found, and what was done about each finding (or that it found nothing)")
	}
	if err := c.lock(); err != nil {
		return err
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	r := newRecord("crew record-security-review", records)
	r.Payload = &SecurityReview{Findings: findings}
	if err := t.AddRecords(r); err != nil {
		return err
	}
	c.commit("record-security-review " + t.ID())
	fmt.Printf("recorded %s's security review\n", t.ID())
	return nil
}
