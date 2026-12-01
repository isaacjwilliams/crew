package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// The pr-review skill records each automated review and its findings through
// these commands, then writes the review's text in the task file under the
// numbers they print. Each writes one record, refusing a value crew doesn't
// know, and neither touches the task file. Nothing decides from the records
// yet: crew still reads the text (Task.AutomatedReviews).

func init() {
	addCommand("automated-review", cmdAutomatedReview)
	addHelp(helpEntry{
		section: helpTasks,
		order:   190,
		usage: `crew automated-review TASK N FROM..HEAD --fork SHA --reviewers claude[,codex]
    [--failed NAME[,NAME]] --findings K`,
		text: `Record automated review N of the task's PR: the
commits it read on the task's branch, the reviewers
that ran it and those that failed, and how many
findings it has; prints the heading its text goes
under. N is the next review's number, or the last
recorded one's, to record it again (used by
pr-review)`,
	})
}

// crew automated-review TASK N FROM..HEAD --fork SHA --reviewers NAME[,NAME]
// [--failed NAME[,NAME]] --findings K: records review N, which read FROM..HEAD
// of the task's branch and has K findings, and prints the heading its text goes
// under.
//
// N is one past the newest review, or the newest recorded review's own number
// while the text doesn't have it: a skill that stopped before writing the text
// runs its step 8 again from the start, so that review is recorded anew, and
// the record it replaces no longer counts, nor do its findings.
func cmdAutomatedReview(c *Crew, args []string) error {
	const use = "crew automated-review TASK N FROM..HEAD --fork SHA --reviewers claude[,codex] [--failed NAME[,NAME]] --findings K"
	var fork, ran, failed, count string
	words, err := parseArgs(args, map[string]*string{"--fork": &fork, "--reviewers": &ran, "--failed": &failed, "--findings": &count}, nil, use)
	if err != nil {
		return err
	}
	if len(words) != 3 || fork == "" || ran == "" || count == "" {
		return usage(use)
	}
	t, err := c.resolveTask(words[0])
	if err != nil {
		return err
	}
	review := AutomatedReview{Reviewers: reviewerNames(ran), Failed: reviewerNames(failed)}
	if review.Number, err = strconv.Atoi(words[1]); err != nil || review.Number < 1 {
		return fail("give the review's number, one past the last in the task file, not '%s'", words[1])
	}
	if review.FindingCount, err = strconv.Atoi(count); err != nil || review.FindingCount < 0 {
		return fail("give how many findings the review records, not '%s'", count)
	}
	from, head, ok := strings.Cut(words[2], "..")
	if !ok {
		return fail("give the commits the review read as FROM..HEAD, not '%s'", words[2])
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	if review.From, review.Fork, review.Head, err = branchRange(p.Repo(), t.Branch(), from, fork, head); err != nil {
		return err
	}
	if err := c.lock(); err != nil {
		return err
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	// Reviews recorded before crew kept records are numbered in the text alone.
	newest := t.NewestReview()
	// A recorded review the text doesn't have yet is one the skill stopped
	// before writing: it may record that review again.
	unwritten := newestReview(records)
	if unwritten != nil && unwritten.AutomatedReview.Number <= newest {
		unwritten = nil
	}
	if unwritten != nil {
		newest = unwritten.AutomatedReview.Number
	}
	switch {
	case review.Number == newest+1:
	case unwritten != nil && review.Number == newest:
		// This record takes the old one's place.
		review.Replaces = unwritten.ID
	case unwritten != nil:
		return fail("%s's next automated review is %d, or %d again to record it anew, not %d", t.ID(), newest+1, newest, review.Number)
	default:
		return fail("%s's next automated review is %d, not %d", t.ID(), newest+1, review.Number)
	}
	r := newRecord("crew automated-review", records)
	r.AutomatedReview = &review
	if err := t.AddRecords(r); err != nil {
		return fail("%v", err)
	}
	c.commit("automated-review " + t.ID())
	fmt.Printf("### Automated review %d — %s\n", review.Number, r.At.Local().Format(logTime))
	return nil
}

// reviewerNames reads a list of reviewers, "claude,codex".
func reviewerNames(list string) []string {
	if list == "" {
		return nil
	}
	return strings.Split(list, ",")
}

// branchRange resolves a review's range and fork point in repo to full commit
// IDs, refusing any it can't resolve, and a range that isn't commits of branch:
// fork comes first, then from, then head, which branch holds, with at least
// one commit from from to head.
func branchRange(repo, branch, from, fork, head string) (fromID, forkID, headID string, err error) {
	ids := map[string]string{}
	for _, rev := range []string{from, fork, head} {
		id, _ := git(repo, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
		if id == "" {
			return "", "", "", fail("crew can't find a commit '%s' in %s", rev, repo)
		}
		ids[rev] = id
	}
	ref := "refs/heads/" + branch
	if !gitOK(repo, "rev-parse", "--verify", "--quiet", ref) {
		return "", "", "", fail("crew can't find the task's branch %s in %s", branch, repo)
	}
	switch {
	case !gitOK(repo, "merge-base", "--is-ancestor", ids[head], ref):
		return "", "", "", fail("%s isn't on %s", head, branch)
	case ids[from] == ids[head]:
		return "", "", "", fail("%s..%s holds no commits", from, head)
	case !gitOK(repo, "merge-base", "--is-ancestor", ids[from], ids[head]):
		return "", "", "", fail("%s doesn't come before %s on %s", from, head, branch)
	case !gitOK(repo, "merge-base", "--is-ancestor", ids[fork], ids[from]):
		return "", "", "", fail("the fork point %s doesn't come before %s on %s", fork, from, branch)
	}
	return ids[from], ids[fork], ids[head], nil
}

func init() {
	addCommand("finding", cmdFinding)
	addHelp(helpEntry{
		section: helpTasks,
		order:   200,
		usage:   `crew finding TASK SEVERITY "<title>" [--split | --flipped] [--pre-existing]`,
		text: `Record the next finding of the task's newest
automated review, at its agreed severity; prints
its number, REVIEW.FINDING (used by pr-review)`,
	})
}

// crew finding TASK SEVERITY "<title>" [--split | --flipped] [--pre-existing]:
// records the next finding of the task's newest recorded review, at the
// severity the review agreed on, and prints its number, REVIEW.FINDING.
func cmdFinding(c *Crew, args []string) error {
	const use = `crew finding TASK SEVERITY "<title>" [--split | --flipped] [--pre-existing]`
	var f Finding
	words, err := parseArgs(args, nil, map[string]*bool{"--split": &f.Split, "--flipped": &f.Flipped, "--pre-existing": &f.PreExisting}, use)
	if err != nil {
		return err
	}
	if len(words) != 3 {
		return usage(use)
	}
	t, err := c.resolveTask(words[0])
	if err != nil {
		return err
	}
	f.Severity, f.Title = Severity(words[1]), oneLine(words[2])
	if err := c.lock(); err != nil {
		return err
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	review := newestReview(records)
	if review == nil {
		return fail("%s has no automated review recorded: crew automated-review records one first", t.ID())
	}
	recorded := 0
	for _, r := range records {
		if r.Finding != nil && r.Finding.Review == review.ID {
			recorded++
		}
	}
	if recorded == review.AutomatedReview.FindingCount {
		return fail("review %d has all %d of its findings recorded", review.AutomatedReview.Number, recorded)
	}
	f.Review, f.Number = review.ID, recorded+1
	r := newRecord("crew finding", records)
	r.Finding = &f
	if err := t.AddRecords(r); err != nil {
		return fail("%v", err)
	}
	c.commit("finding " + t.ID())
	fmt.Printf("%d.%d\n", review.AutomatedReview.Number, f.Number)
	return nil
}

// newestReview is the last automated review record in records, or nil.
func newestReview(records []Record) *Record {
	for i := len(records) - 1; i >= 0; i-- {
		if records[i].AutomatedReview != nil {
			return &records[i]
		}
	}
	return nil
}

// recordedReviews are the automated reviews in records, in the order they were
// recorded, each with its findings: the same reviews Task.AutomatedReviews
// reads from the text, without the worker's outcomes, which aren't recorded
// yet. Only the tests read them for now, to show the records agree with the
// text; crew decides from them once it stops reading the text. A review
// recorded anew stands in for the one it replaces. A merge may put a record before the one it
// names, so each kind is read in a pass of its own.
func recordedReviews(records []Record) []AutomatedReview {
	replaced := map[string]bool{}
	for _, r := range records {
		if r.AutomatedReview != nil {
			replaced[r.AutomatedReview.Replaces] = true
		}
	}
	var reviews []AutomatedReview
	at := map[string]int{} // a review record's ID → the review's place in reviews
	for _, r := range records {
		if r.AutomatedReview != nil && !replaced[r.ID] {
			at[r.ID] = len(reviews)
			review := *r.AutomatedReview
			review.At = r.At
			reviews = append(reviews, review)
		}
	}
	for _, r := range records {
		if r.Finding == nil {
			continue
		}
		if i, ok := at[r.Finding.Review]; ok {
			reviews[i].Findings = append(reviews[i].Findings, *r.Finding)
		}
	}
	return reviews
}

// check says what's missing from a review record or wrong with it.
func (r AutomatedReview) check() error {
	switch {
	case r.Number < 1 || r.From == "" || r.Fork == "" || r.Head == "":
		return errors.New("an automated_review record needs its number and the commits it read")
	case len(r.Reviewers) == 0:
		return errors.New("an automated_review record needs the reviewers that ran it")
	case r.FindingCount < 0:
		return errors.New("an automated_review record can't have fewer than no findings")
	}
	for _, name := range slices.Concat(r.Reviewers, r.Failed) {
		if !slices.Contains(reviewers, name) {
			return fmt.Errorf("'%s' isn't a reviewer crew knows: give %s", name, orList(reviewers))
		}
	}
	for _, name := range r.Failed {
		if !slices.Contains(r.Reviewers, name) {
			return fmt.Errorf("'%s' failed but isn't among the reviewers that ran it (%s)", name, strings.Join(r.Reviewers, ", "))
		}
	}
	return nil
}

// check says what's missing from a finding record or wrong with it. Its labels
// go only with a severity a reviewer holds it at. Flipped goes alone, since a
// flipped finding's severity line names only its severity now and before
// (SKILL.md step 7 puts its other labels on its Verdict line).
func (f Finding) check() error {
	switch {
	case f.Review == "" || f.Number < 1 || f.Title == "":
		return errors.New("a finding record needs its review, its number and its title")
	case !slices.Contains(severities, f.Severity):
		return fmt.Errorf("'%s' isn't a severity crew knows: give one of %s", f.Severity, orList(severities))
	case (f.Split || f.Flipped || f.PreExisting) && !f.Severity.held():
		return fmt.Errorf("a %s finding isn't held at a severity, so it can't be split, flipped or pre-existing", f.Severity)
	case f.Flipped && (f.Split || f.PreExisting):
		return errors.New("a flipped finding's split or pre-existing label goes on its Verdict line, not its severity")
	case f.Flipped && !f.mustOrShouldFix():
		return fmt.Errorf("only a finding held at must fix or should fix is flipped, not one at %s", f.Severity)
	}
	return nil
}
