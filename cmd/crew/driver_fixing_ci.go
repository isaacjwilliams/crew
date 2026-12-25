package main

// FixingCI, the step for red CI on a task's PR once it's with the user. crew
// reads the red runs from GitHub before the step's call. The call finds out why
// CI is red, and fixes it when the branch caused it. When the branch didn't,
// crew has GitHub run the failed jobs again, once. Either way, crew then says on
// the PR why CI was red and what was done, once for each red commit.

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A ciRun is a GitHub Actions run, as `gh run list --json` lists it: its latest
// attempt.
type ciRun struct {
	ID         int    `json:"databaseId"`
	Workflow   string `json:"workflowName"`
	Head       string `json:"headSha"`
	Attempt    int    `json:"attempt"`
	Status     string `json:"status"`     // queued, in_progress, waiting, completed, …
	Conclusion string `json:"conclusion"` // empty until it's completed
}

// failed: the run finished red, as one of its checks would.
func (r ciRun) failed() bool { return ciCheck{Conclusion: strings.ToUpper(r.Conclusion)}.failed() }

// passed: the run finished with nothing wrong.
func (r ciRun) passed() bool {
	return slices.Contains([]string{"success", "skipped", "neutral"}, r.Conclusion)
}

// going: the run goes on by itself. One that's waiting needs a person's approval.
func (r ciRun) going() bool { return r.Status != "completed" && r.Status != "waiting" }

// ciRuns are the GitHub Actions runs on the task's branch, newest first. CI that
// runs elsewhere has none.
func (d driver) ciRuns() ([]ciRun, error) {
	out, err := d.gh("run", "list", "--branch", d.task.Branch(), "--limit", "100", "--json", "databaseId,workflowName,headSha,attempt,status,conclusion")
	if err != nil {
		return nil, err
	}
	var runs []ciRun
	if err := json.Unmarshal([]byte(out), &runs); err != nil {
		return nil, fail("crew can't read the CI runs of %s: %v", d.task.Branch(), err)
	}
	return runs, nil
}

// runsOn are the runs on the commit head, a short SHA, that keep says yes to.
func runsOn(runs []ciRun, head string, keep func(ciRun) bool) []ciRun {
	var on []ciRun
	for _, r := range runs {
		if strings.HasPrefix(r.Head, head) && keep(r) {
			on = append(on, r)
		}
	}
	return on
}

// redCITakenUp is the red CI the task came to FixingCI for, oldest first.
func redCITakenUp(records []Record) ([]RedCI, error) {
	after, upTo := takenUp(records, worker.FixingCI{})
	var red []RedCI
	for _, round := range redCIRounds(records) {
		if round.Number > after && round.Number <= upTo {
			red = append(red, round.RedCI)
		}
	}
	if len(red) == 0 {
		return nil, errors.New("no move into fixing-ci names a round of red CI")
	}
	return red, nil
}

// redCITold tells a call which commits CI is red on, with their failed checks
// and GitHub Actions runs. It waits while GitHub is out of reach.
func (d driver) redCITold(records []Record) (string, error) {
	red, err := redCITakenUp(records)
	if err != nil {
		return "", fail("%s goes no further: %v", d.task.ID(), err)
	}
	runs, err := d.ciRuns()
	if err != nil {
		return "", err
	}
	told := "CI is red on:"
	for _, ci := range red {
		told += fmt.Sprintf("\n- %s: %s. ", ci.Head, strings.Join(ci.Checks, ", "))
		var failed []string
		for _, r := range runsOn(runs, ci.Head, ciRun.failed) {
			failed = append(failed, fmt.Sprintf("%d (%s)", r.ID, r.Workflow))
		}
		if len(failed) == 0 {
			told += "No GitHub Actions run on it is red now."
		} else {
			told += "Red GitHub Actions runs: " + strings.Join(failed, ", ") + "."
		}
	}
	return told, nil
}

// checkCIExplained checks what a call says of the red CI: that it explains each
// red commit once, with why CI was red there. Where the branch caused it, it has to
// say what fixed it, and the branch has to have moved on from that commit.
// Whether the branch caused it is the agent's to say.
func checkCIExplained(d driver, records []Record, r worker.CIExplained) error {
	red, err := redCITakenUp(records)
	if err != nil {
		return err
	}
	var heads, explained []string
	for _, ci := range red {
		heads = append(heads, ci.Head)
	}
	for _, c := range r.Commits {
		explained = append(explained, c.Commit)
	}
	if !slices.Equal(slices.Sorted(slices.Values(explained)), slices.Sorted(slices.Values(heads))) {
		return fmt.Errorf("it has to explain the red CI on each of these commits once, and on no other (commits): %s", strings.Join(heads, ", "))
	}
	var errs []error
	for _, c := range r.Commits {
		if strings.TrimSpace(c.Why) == "" {
			errs = append(errs, fmt.Errorf("it doesn't say why CI was red on %s (why)", c.Commit))
		}
		if !c.BranchCaused {
			continue
		}
		if strings.TrimSpace(c.Done) == "" {
			errs = append(errs, fmt.Errorf("it says the branch caused the red CI on %s (branch_caused), but not what fixed it (done)", c.Commit))
		}
		// A branch crew can't read is refused already, by driver.check.
		if head, err := branchHead(d.task); err == nil && strings.HasPrefix(head, c.Commit) {
			errs = append(errs, fmt.Errorf("it says the branch caused the red CI on %s (branch_caused), but the branch is still there: commit the fix", c.Commit))
		}
	}
	return errors.Join(errs...)
}

// settleRedCI is crew's work with what a call says of the red CI: it brings the
// branch level with origin, has the failed jobs run again when the branch didn't
// cause it, and posts and records why CI was red on each commit. Done again after
// a stop, it reruns nothing twice, and edits the comments it posted.
func (d driver) settleRedCI(r worker.CIExplained) error {
	records, err := d.task.Records()
	if err != nil {
		return err
	}
	red, err := redCITakenUp(records)
	if err != nil {
		return err
	}
	// First, so the PR has the fix its comment tells of.
	if err := d.branchOnOrigin(); err != nil {
		return err
	}
	explained := map[string]worker.RedCommit{}
	for _, c := range r.Commits {
		explained[c.Commit] = c
	}
	comments, err := d.redCIComments(records, red, explained)
	if err != nil {
		return err
	}
	me, err := d.ghLogin()
	if err != nil {
		return waitOn(nil, err)
	}
	p, said, err := d.ghProject()
	if err != nil {
		return err
	}
	for i, ci := range red {
		if _, err := p.postOrEditComment(d.task.PRNumber(), me, ciSummaryMarker(ci.Head), comments[i]); err != nil {
			return waitOn(said.Bytes(), err)
		}
		if err := d.recordCause(ci.Head, explained[ci.Head].BranchCaused); err != nil {
			return err
		}
	}
	return nil
}

// recordCause records whether the branch caused the red CI on head, unless the
// latest word on it says so already. It reads that word under the ledger lock,
// since crew ci-summary may have recorded another meanwhile.
func (d driver) recordCause(head string, branchCaused bool) error {
	return d.write("cause of red CI on "+head, func(add func(Payload) Record) error {
		records, err := d.task.Records()
		if err != nil {
			return err
		}
		if cause := newCICause(records, head, branchCaused); cause != nil {
			add(cause)
		}
		return nil
	})
}

// redCIComments are the PR's comments on the red commits, one for each, from what
// a call explained of it. It has GitHub run the failed jobs again for them first,
// and is a wait until every rerun has finished, so nothing is posted before all
// of them can be.
func (d driver) redCIComments(records []Record, red []RedCI, explained map[string]worker.RedCommit) ([]string, error) {
	var comments []string
	for _, ci := range red {
		c := explained[ci.Head]
		what := strings.TrimSpace(c.Done)
		if !c.BranchCaused {
			rerun, err := d.rerunRedCI(records, ci.Head)
			if err != nil {
				return nil, err
			}
			what = notTheBranch + cmp.Or(strings.TrimSpace(rerun+" "+what), needsRerun)
		}
		comments = append(comments, ciComment(ci, strings.TrimSpace(c.Why), what))
	}
	return comments, nil
}

// ciComment is why CI was red on a commit, and what was done, as crew says it on
// the PR, laid out and worded as templates/ci-comment.md has it.
func ciComment(ci RedCI, why, done string) string {
	return fmt.Sprintf("## CI was red\n\n**What failed:** %s on %s.\n\n**Why:** %s\n\n**What was done:** %s\n",
		strings.Join(ci.Checks, ", "), ci.Head, why, done)
}

// What the PR is told was done about red CI the branch didn't cause, in
// templates/ci-comment.md's words.
const (
	notTheBranch    = "Nothing in this PR caused it. "
	rerunPassed     = "A rerun of the failed jobs passed."
	rerunFailed     = "The rerun failed again, so it's waiting on a person."
	rerunUnfinished = "The rerun didn't finish, so it's waiting on a person."
	needsRerun      = "It needs someone to rerun it."
	newerCommits    = "The branch has newer commits since, and CI runs on those."
)

// rerunTries is how many times crew asks GitHub for a rerun it isn't known to have
// taken, before the PR is told it needs a person. GitHub may be failing for a
// while, or may refuse for good, and crew can't always tell which.
const rerunTries = 3

// rerunShows is how long GitHub has to list a rerun it took. When its answer is
// lost, crew asks again only once that has passed with no rerun listed, so it
// doesn't have a run rerun twice.
var rerunShows = 10 * time.Minute

// firstRed: the run is red on its first attempt, so it can have its one rerun.
func (r ciRun) firstRed() bool { return r.Attempt == 1 && r.failed() }

// rerunRedCI has GitHub run the failed jobs on the red commit head again, and
// returns how that went, for the PR (rerunOutcome). Until the reruns have
// finished it returns a wait, and a later driver reads how they went. It reruns
// only a run's first attempt, so no run is rerun twice, whoever asked for the
// rerun, and nothing on a commit the branch has moved on from.
func (d driver) rerunRedCI(records []Record, head string) (string, error) {
	now, err := branchHead(d.task)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(now, head) {
		return newerCommits, nil
	}
	runs, err := d.ciRuns()
	if err != nil {
		return "", err
	}
	var waits error
	for _, r := range runsOn(runs, head, ciRun.firstRed) {
		asks, taken := rerunAsked(records, r.ID)
		switch {
		case taken || len(asks) > 0 && time.Since(asks[len(asks)-1]) < rerunShows:
			waits = errors.Join(waits, wait{"CI", fmt.Sprintf("crew asked GitHub to run the failed jobs of run %d again, and GitHub doesn't list that yet", r.ID)})
		case len(asks) < rerunTries:
			err := d.askForRerun(r.ID)
			if faultsIn(err) != nil {
				return "", err
			}
			waits = errors.Join(waits, err)
		}
	}
	if len(runsOn(runs, head, ciRun.going)) > 0 {
		waits = errors.Join(waits, wait{"CI", "GitHub Actions is still running jobs on " + head})
	}
	if waits != nil {
		return "", waits
	}
	return rerunOutcome(runs, head), nil
}

// askForRerun asks GitHub to run the failed jobs of run again, with the request on
// record before it's sent. What it returns is never nil: the wait for the rerun,
// or to ask again, or why crew couldn't ask or record it.
func (d driver) askForRerun(run int) error {
	record := func(asked *RerunAsked) error {
		return d.write(fmt.Sprintf("rerun of run %d", run), func(add func(Payload) Record) error { add(asked); return nil })
	}
	if err := record(&RerunAsked{Run: run}); err != nil {
		return err
	}
	if _, err := d.gh("run", "rerun", fmt.Sprint(run), "--failed"); faultsIn(err) != nil {
		return err
	} else if err != nil {
		return wait{"CI", fmt.Sprintf("GitHub didn't rerun the failed jobs of run %d: %v", run, err)}
	}
	if err := record(&RerunAsked{Run: run, Taken: true}); err != nil {
		return err
	}
	return wait{"CI", fmt.Sprintf("GitHub Actions is running the failed jobs of run %d again", run)}
}

// rerunOutcome is how the reruns on head went, for the PR, from the runs there,
// none of them still going. It's empty when no run was rerun or needs it, as
// when CI runs elsewhere.
func rerunOutcome(runs []ciRun, head string) string {
	reran := runsOn(runs, head, func(r ciRun) bool { return r.Attempt > 1 })
	switch {
	case len(runsOn(runs, head, ciRun.firstRed)) > 0: // GitHub lists no rerun of it
		return needsRerun
	case slices.ContainsFunc(reran, ciRun.failed):
		return rerunFailed
	case slices.ContainsFunc(reran, func(r ciRun) bool { return !r.passed() }): // cancelled, or held for approval
		return rerunUnfinished
	case len(reran) > 0:
		return rerunPassed
	}
	return ""
}
