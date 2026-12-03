package main

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// The pr-review skill records each automated review and its findings through
// these commands, then writes the review's text in the task file under the
// numbers they print. Each writes one record, refusing a value crew doesn't
// know, and neither touches the task file. The worker records each finding's
// outcome, and the user's decision on one left for them, the same way, with
// crew outcome and crew user-decided, which find the finding through
// reviewRecords below. crew decides from these records alone
// (Task.AutomatedReviews): the text keeps the reviewers' reasoning for people
// and agents to read.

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
one's while none of its findings has an outcome,
to record it again (used by pr-review)`,
	})
}

// crew automated-review TASK N FROM..HEAD --fork SHA --reviewers NAME[,NAME]
// [--failed NAME[,NAME]] --findings K: records review N, which read FROM..HEAD
// of the task's branch and has K findings, and prints the heading its text goes
// under.
//
// N is one past the newest review, or the newest review's own number while
// none of its findings has an outcome recorded: a skill that stopped partway
// through its step 8 runs it again from the start, so that review is recorded
// anew, and the record it replaces no longer counts, nor do its findings.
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
		return fail("give the review's number, one past the newest crew show lists, not '%s'", words[1])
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
	newest, n := newestReview(records), 0
	if newest != nil {
		n = newest.AutomatedReview().Number
	}
	// The worker hasn't acted on any of the newest review's findings, so the
	// skill may record it again.
	anew := newest != nil && !newest.actedOn()
	switch {
	case review.Number == n+1 && newest != nil && !newest.whole():
		// Its findings could no longer be recorded, nor the review recorded again.
		return fail("review %d of %s has %d of its %d findings not recorded yet: record it again as review %d, not review %d",
			n, t.ID(), newest.AutomatedReview().FindingCount-len(newest.findings), newest.AutomatedReview().FindingCount, n, review.Number)
	case review.Number == n+1:
	case anew && review.Number == n:
		// This record takes the old one's place.
		review.Replaces = newest.ID
	case anew:
		return fail("%s's next automated review is %d, or %d again to record it anew, not %d", t.ID(), n+1, n, review.Number)
	default:
		return fail("%s's next automated review is %d, not %d", t.ID(), n+1, review.Number)
	}
	r := newRecord("crew automated-review", records)
	r.Payload = &review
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
	recorded := len(review.findings)
	if recorded == review.AutomatedReview().FindingCount {
		return fail("review %d has all %d of its findings recorded", review.AutomatedReview().Number, recorded)
	}
	f.Review, f.Number = review.ID, recorded+1
	r := newRecord("crew finding", records)
	r.Payload = &f
	if err := t.AddRecords(r); err != nil {
		return fail("%v", err)
	}
	c.commit("finding " + t.ID())
	fmt.Printf("%d.%d\n", review.AutomatedReview().Number, f.Number)
	return nil
}

// newestReview is the review in records with the highest number, with its
// findings, or nil when there's none.
func newestReview(records []Record) *recordedReview {
	reviews := reviewRecords(records)
	if len(reviews) == 0 {
		return nil
	}
	return &reviews[len(reviews)-1]
}

// whole: all the review's findings are recorded.
func (r recordedReview) whole() bool {
	return len(r.findings) >= r.AutomatedReview().FindingCount
}

// actedOn: the worker has recorded an outcome for one of the review's findings.
func (r recordedReview) actedOn() bool {
	return slices.ContainsFunc(r.findings, func(f recordedFinding) bool { return f.outcome != nil })
}

// recordedReviews are the automated reviews in records, in the order of their
// numbers, each with its findings, what the worker did about them and whether
// the user decided them. A review counts once all its findings are recorded:
// the skill records them after the review, and records the review again if it
// stops before it has.
func recordedReviews(records []Record) []AutomatedReview {
	var reviews []AutomatedReview
	for _, rr := range reviewRecords(records) {
		if !rr.whole() {
			continue
		}
		review := *rr.AutomatedReview()
		review.At = rr.At
		for _, f := range rr.findings {
			finding := *f.Finding()
			if f.outcome != nil {
				finding.Outcome, finding.StillOpenFrom = f.outcome.Outcome().Kind, f.outcome.Outcome().StillOpenFrom
			}
			finding.Decided = f.decided != nil
			review.Findings = append(review.Findings, finding)
		}
		reviews = append(reviews, review)
	}
	return reviews
}

// A recordedReview is a review's record, with its findings'.
type recordedReview struct {
	Record
	findings []recordedFinding
}

// A recordedFinding is a finding's record, with its review's number and the
// records of its outcome and the user's decision, when it has them.
type recordedFinding struct {
	Record
	reviewNumber     int
	outcome, decided *Record
}

// reviewRecords pairs each review record in records with its findings', and
// each finding's with its outcome and the user's decision, in the order of
// their numbers: crew migrate records a review from the text after the ones
// recorded since, which may have later numbers. A review recorded
// anew stands in for the one it replaces. A finding's outcome and decision are
// the last ones recorded for it, by when each was made, as lastConclusion reads
// a spike's conclusion; when the last decision is undone, it has none. A merge
// may put a record before the one it names, or a later record first, so each
// kind is read in a pass of its own.
func reviewRecords(records []Record) []recordedReview {
	replaced := map[string]bool{}
	for _, r := range records {
		if r.AutomatedReview() != nil {
			replaced[r.AutomatedReview().Replaces] = true
		}
	}
	var reviews []recordedReview
	at := map[string]int{} // a review record's ID → the review's place in reviews
	for _, r := range records {
		if r.AutomatedReview() != nil && !replaced[r.ID] {
			at[r.ID] = len(reviews)
			reviews = append(reviews, recordedReview{Record: r})
		}
	}
	var findings []*recordedFinding
	byID := map[string]*recordedFinding{} // a finding record's ID → the finding
	for _, r := range records {
		if r.Finding() == nil {
			continue
		}
		if i, ok := at[r.Finding().Review]; ok {
			f := &recordedFinding{Record: r, reviewNumber: reviews[i].AutomatedReview().Number}
			findings = append(findings, f)
			byID[r.ID] = f
		}
	}
	for _, r := range records {
		switch {
		case r.Outcome() != nil:
			if f := byID[r.Outcome().Finding]; f != nil && (f.outcome == nil || !r.At.Before(f.outcome.At)) {
				f.outcome = &r
			}
		case r.UserDecided() != nil:
			if f := byID[r.UserDecided().Finding]; f != nil && (f.decided == nil || !r.At.Before(f.decided.At)) {
				f.decided = &r
			}
		}
	}
	for _, f := range findings {
		if f.decided != nil && f.decided.UserDecided().Undone {
			f.decided = nil
		}
		i := at[f.Finding().Review]
		reviews[i].findings = append(reviews[i].findings, *f)
	}
	slices.SortStableFunc(reviews, func(a, b recordedReview) int {
		return cmp.Compare(a.AutomatedReview().Number, b.AutomatedReview().Number)
	})
	for _, r := range reviews {
		slices.SortStableFunc(r.findings, func(a, b recordedFinding) int {
			return cmp.Compare(a.Finding().Number, b.Finding().Number)
		})
	}
	return reviews
}

// findingRecord is the finding name, "<review>.<finding>", among the reviews
// the task's records hold, with what it has recorded since. It refuses a
// finding of a review that doesn't have all its findings recorded yet: an
// outcome would stop crew automated-review recording that review again.
func findingRecord(t Task, records []Record, name string) (recordedFinding, error) {
	review, finding, _ := strings.Cut(name, ".")
	n, _ := strconv.Atoi(review) // 0 when it isn't a number
	k, _ := strconv.Atoi(finding)
	if n < 1 || k < 1 {
		return recordedFinding{}, fail("give the finding as REVIEW.FINDING, 2.1 say, not '%s'", name)
	}
	for _, r := range reviewRecords(records) {
		if r.AutomatedReview().Number != n {
			continue
		}
		if !r.whole() {
			count := r.AutomatedReview().FindingCount
			return recordedFinding{}, fail("review %d of %s has %d of its %d findings not recorded yet: record the review again with crew automated-review %s %d, then its findings", n, t.ID(), count-len(r.findings), count, t.ID(), n)
		}
		for _, f := range r.findings {
			if f.Finding().Number == k {
				return f, nil
			}
		}
		return recordedFinding{}, fail("review %d of %s has no finding %d recorded: it has %d", n, t.ID(), k, len(r.findings))
	}
	return recordedFinding{}, fail("%s has no automated review %d recorded", t.ID(), n)
}
