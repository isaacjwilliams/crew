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
// numbers they print. The worker records each finding's outcome, and the
// user's decision on one left for them, the same way, then writes the Outcome
// line they print. Each writes one record, refusing a value crew doesn't know,
// and none touches the task file. Nothing decides from the records yet: crew
// still reads the text (Task.AutomatedReviews).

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
// recorded, each with its findings and what the worker did about them: the
// same reviews Task.AutomatedReviews reads from the text. Only the tests read
// them for now, to show the records agree with the text; crew decides from
// them once it stops reading the text.
func recordedReviews(records []Record) []AutomatedReview {
	var reviews []AutomatedReview
	for _, rr := range reviewRecords(records) {
		review := *rr.AutomatedReview
		review.At = rr.At
		for _, f := range rr.findings {
			finding := *f.Finding
			if f.outcome != nil {
				finding.Outcome, finding.StillOpenFrom = f.outcome.Outcome.Kind, f.outcome.Outcome.StillOpenFrom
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
// each finding's with its outcome and the user's decision. A review recorded
// anew stands in for the one it replaces. A finding's outcome and decision are
// the last ones recorded for it, by when each was made, as lastConclusion reads
// a spike's conclusion; when the last decision is undone, it has none. A merge
// may put a record before the one it names, or a later record first, so each
// kind is read in a pass of its own.
func reviewRecords(records []Record) []recordedReview {
	replaced := map[string]bool{}
	for _, r := range records {
		if r.AutomatedReview != nil {
			replaced[r.AutomatedReview.Replaces] = true
		}
	}
	var reviews []recordedReview
	at := map[string]int{} // a review record's ID → the review's place in reviews
	for _, r := range records {
		if r.AutomatedReview != nil && !replaced[r.ID] {
			at[r.ID] = len(reviews)
			reviews = append(reviews, recordedReview{Record: r})
		}
	}
	var findings []*recordedFinding
	byID := map[string]*recordedFinding{} // a finding record's ID → the finding
	for _, r := range records {
		if r.Finding == nil {
			continue
		}
		if i, ok := at[r.Finding.Review]; ok {
			f := &recordedFinding{Record: r, reviewNumber: reviews[i].AutomatedReview.Number}
			findings = append(findings, f)
			byID[r.ID] = f
		}
	}
	for _, r := range records {
		switch {
		case r.Outcome != nil:
			if f := byID[r.Outcome.Finding]; f != nil && (f.outcome == nil || !r.At.Before(f.outcome.At)) {
				f.outcome = &r
			}
		case r.UserDecided != nil:
			if f := byID[r.UserDecided.Finding]; f != nil && (f.decided == nil || !r.At.Before(f.decided.At)) {
				f.decided = &r
			}
		}
	}
	for _, f := range findings {
		if f.decided != nil && f.decided.UserDecided.Undone {
			f.decided = nil
		}
		i := at[f.Finding.Review]
		reviews[i].findings = append(reviews[i].findings, *f)
	}
	return reviews
}

// FindingOutcome records what the worker did about a finding, in the words it
// writes on the finding's Outcome line (Text). Kind and StillOpenFrom are what
// crew decides from: the kind the words start with and, for a repeat of one an
// earlier review left for the user, that review, read once by outcomeKind when
// crew outcome records them.
type FindingOutcome struct {
	Finding       string  `json:"finding"` // the finding record's ID
	Kind          Outcome `json:"kind"`
	StillOpenFrom int     `json:"still_open_from,omitempty"`
	Text          string  `json:"text"`
}

// UserDecided records the user's decision on a finding left for them or, when
// Undone, takes back one recorded on the wrong finding.
type UserDecided struct {
	Finding  string `json:"finding"` // the finding record's ID
	Decision string `json:"decision,omitempty"`
	Undone   bool   `json:"undone,omitempty"`
}

// crew outcome TASK REVIEW.FINDING "<outcome>": records what the worker did
// about the finding, in the words it writes on the finding's Outcome line, and
// prints that line. Recording it again in other words replaces it: the last
// outcome stands.
func cmdOutcome(c *Crew, args []string) error {
	const use = `crew outcome TASK REVIEW.FINDING "<outcome>"`
	words, err := parseArgs(args, nil, nil, use)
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
	o, err := parseOutcome(oneLine(words[2]))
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
	f, err := findingRecord(t, records, words[1])
	if err != nil {
		return err
	}
	// The same words as the outcome that stands only print its line again.
	switch {
	case o.StillOpenFrom >= f.reviewNumber:
		return fail("finding %s can only be still open from a review before %d", words[1], f.reviewNumber)
	case f.outcome == nil || f.outcome.Outcome.Text != o.Text:
		o.Finding = f.ID
		r := newRecord("crew outcome", records)
		r.Outcome = &o
		if err := t.AddRecords(r); err != nil {
			return fail("%v", err)
		}
		c.commit("outcome " + t.ID())
		f.outcome = &r
	}
	fmt.Println(f.line())
	return nil
}

// parseOutcome reads an outcome as the worker words it (outcomeKind), refusing
// one that doesn't start with a kind crew knows, a repeat that doesn't number
// the review it's still open from, and the user's decision, which crew
// user-decided records.
func parseOutcome(text string) (FindingOutcome, error) {
	o := FindingOutcome{Text: text}
	o.Kind, o.StillOpenFrom = outcomeKind(text)
	switch {
	case o.Kind == OutcomeOpen || o.Kind == OutcomeOther: // empty, or words crew doesn't know
		kinds := make([]string, len(outcomes))
		for i, kind := range outcomes {
			kinds[i] = "'" + string(kind) + "'"
		}
		return o, fail("'%s' doesn't start with an outcome crew knows: start it with %s", text, orList(kinds))
	case strings.HasPrefix(text, stillOpenFromReview) && o.StillOpenFrom < 1:
		return o, fail("'%s' needs the number of the review it's still open from", text)
	case strings.Contains(text, decidedByTheUser):
		return o, fail("record the user's decision with crew user-decided once the outcome is recorded, not in the outcome")
	}
	return o, nil
}

// crew user-decided TASK REVIEW.FINDING "<decision>": records the user's
// decision on a finding left for them, and prints the finding's Outcome line
// with it. Recording it again in other words replaces it: the last decision
// stands. With --undo and no decision, it takes back the one recorded on the
// finding, and prints the line without it.
func cmdUserDecided(c *Crew, args []string) error {
	const use = `crew user-decided TASK REVIEW.FINDING "<the user's decision>" | crew user-decided --undo TASK REVIEW.FINDING`
	var undo bool
	words, err := parseArgs(args, nil, map[string]*bool{"--undo": &undo}, use)
	if err != nil {
		return err
	}
	// An undo records no decision: the finding then has none.
	decision := ""
	switch {
	case undo && len(words) == 2:
	case !undo && len(words) == 3 && oneLine(words[2]) != "":
		decision = oneLine(words[2])
	default:
		return usage(use)
	}
	t, err := c.resolveTask(words[0])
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
	f, err := findingRecord(t, records, words[1])
	if err != nil {
		return err
	}
	// The decision that stands, empty when there's none (as an undo's is):
	// the same again only prints the line.
	stands := ""
	if f.decided != nil {
		stands = f.decided.UserDecided.Decision
	}
	switch {
	case f.outcome == nil:
		return fail("finding %s has no outcome recorded: record the one on its Outcome line first, with crew outcome %s %s \"<outcome>\"", words[1], t.ID(), words[1])
	case decision != stands:
		r := newRecord("crew user-decided", records)
		r.UserDecided = &UserDecided{Finding: f.ID, Decision: decision, Undone: undo}
		if err := t.AddRecords(r); err != nil {
			return fail("%v", err)
		}
		c.commit("user-decided " + t.ID())
		f.decided = &r
		if undo {
			f.decided = nil
		}
	}
	fmt.Println(f.line())
	return nil
}

// findingRecord is the finding name, "<review>.<finding>", among the reviews
// the task's records hold, with what it has recorded since.
func findingRecord(t Task, records []Record, name string) (recordedFinding, error) {
	review, finding, _ := strings.Cut(name, ".")
	n, _ := strconv.Atoi(review) // 0 when it isn't a number
	k, _ := strconv.Atoi(finding)
	if n < 1 || k < 1 {
		return recordedFinding{}, fail("give the finding as REVIEW.FINDING, 2.1 say, not '%s'", name)
	}
	for _, r := range reviewRecords(records) {
		if r.AutomatedReview.Number != n {
			continue
		}
		for _, f := range r.findings {
			if f.Finding.Number == k {
				return f, nil
			}
		}
		return recordedFinding{}, fail("review %d of %s has no finding %d recorded: it has %d", n, t.ID(), k, len(r.findings))
	}
	return recordedFinding{}, fail("%s has no automated review %d recorded: a review written before crew recorded reviews takes its outcomes in the task file alone", t.ID(), n)
}

// line is the finding's Outcome line as its records give it: the outcome, then
// the user's decision.
func (f recordedFinding) line() string {
	line := "- Outcome: " + f.outcome.Outcome.Text
	if f.decided != nil {
		line += decidedByTheUser + ": " + f.decided.UserDecided.Decision
	}
	return line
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

// check says what's missing from an outcome record or wrong with it. Its text
// starts with its kind, and only a finding left for the user is still open
// from an earlier review.
func (o FindingOutcome) check() error {
	switch {
	case o.Finding == "":
		return errors.New("an outcome record needs its finding")
	case !slices.Contains(outcomes, o.Kind):
		return fmt.Errorf("'%s' isn't an outcome crew knows: give one of %s", o.Kind, orList(outcomes))
	case !strings.HasPrefix(o.Text, string(o.Kind)):
		return fmt.Errorf("an outcome record's text starts with its kind, '%s'", o.Kind)
	case o.StillOpenFrom < 0:
		return errors.New("an outcome record can't be still open from before the first review")
	case o.StillOpenFrom > 0 && o.Kind != OutcomeLeftForUser:
		return errors.New("only a finding left for the user is still open from an earlier review")
	}
	return nil
}

// check says what's missing from a user_decided record.
func (d UserDecided) check() error {
	switch {
	case d.Finding == "":
		return errors.New("a user_decided record needs its finding")
	case d.Undone && d.Decision != "":
		return errors.New("an undone user_decided record has no decision")
	case !d.Undone && strings.TrimSpace(d.Decision) == "":
		return errors.New("a user_decided record needs the user's decision, or undone")
	}
	return nil
}
