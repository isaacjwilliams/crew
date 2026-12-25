package main

// FixingCI, the step for red CI on a task's PR once it's with the user. crew
// reads the red runs from GitHub before the step's call. The call finds out why
// CI is red, and fixes it when the branch caused it. When the branch didn't,
// crew has GitHub run the failed jobs again, once. Either way, crew then says on
// the PR why CI was red and what was done, once for each red commit.

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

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

// runsOn are the runs on the commit head, a short SHA, that is says yes to.
func runsOn(runs []ciRun, head string, is func(ciRun) bool) []ciRun {
	return slices.DeleteFunc(slices.Clone(runs), func(r ciRun) bool { return !strings.HasPrefix(r.Head, head) || !is(r) })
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

// checkCIExplained checks what a call says of the red CI: why it's red, what was
// done when the branch caused it, and that the branch then has a commit since
// the newest red one. Whether the branch caused it is the agent's to say.
func checkCIExplained(d driver, records []Record, r worker.CIExplained) error {
	red, err := redCITakenUp(records)
	if err != nil {
		return err
	}
	var errs []error
	if strings.TrimSpace(r.Why) == "" {
		errs = append(errs, errors.New("it doesn't say why CI was red (why)"))
	}
	if !r.BranchCaused {
		return errors.Join(errs...)
	}
	if strings.TrimSpace(r.Done) == "" {
		errs = append(errs, errors.New("it says the branch caused the red CI (branch_caused), but not what fixed it (done)"))
	}
	newest := red[len(red)-1].Head
	head, err := branchHead(d.task)
	if err == nil && strings.HasPrefix(head, newest) { // driver.check refuses a head crew couldn't read
		errs = append(errs, fmt.Errorf("it says the branch caused the red CI (branch_caused), but the branch is still at %s, where CI is red: commit the fix", newest))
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
	why, done := strings.TrimSpace(r.Why), strings.TrimSpace(r.Done)
	comments := make([]string, len(red))
	for i, ci := range red {
		if r.BranchCaused {
			comments[i] = ciComment(ci, why, done)
			continue
		}
		rerun, err := d.rerunRedCI(ci.Head)
		if err != nil {
			return err
		}
		what := strings.TrimSpace(rerun + " " + done)
		comments[i] = ciComment(ci, why, notTheBranch+cmp.Or(what, needsRerun))
	}
	me, err := d.ghLogin()
	if err != nil {
		return waitOn(nil, err)
	}
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	var said bytes.Buffer
	p.ghErrs = &said
	for i, ci := range red {
		if _, err := p.postOrEditComment(d.task.PRNumber(), me, ciSummaryMarker(ci.Head), comments[i]); err != nil {
			return waitOn(said.Bytes(), err)
		}
		cause := newCICause(records, ci.Head, r.BranchCaused)
		if cause == nil {
			continue
		}
		err := d.write("cause of red CI on "+ci.Head, func(add func(Payload) Record) error { add(cause); return nil })
		if err != nil {
			return err
		}
	}
	return nil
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
	notTheBranch = "Nothing in this PR caused it. "
	rerunPassed  = "A rerun of the failed jobs passed."
	rerunFailed  = "The rerun failed again, so it's waiting on a person."
	needsRerun   = "It needs someone to rerun it."
)

// rerunRedCI has GitHub run the failed jobs on the red commit head again, and
// says how that went, for the PR. It says nothing when no GitHub Actions run is
// red there. It waits until the rerun has finished: a later driver reads how it
// went. It reruns only a run's first attempt, so no run is rerun twice, whoever
// asked for the rerun, and nothing on a commit the branch has moved on from.
func (d driver) rerunRedCI(head string) (string, error) {
	now, err := branchHead(d.task)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(now, head) {
		return "The branch has newer commits since, and CI runs on those.", nil
	}
	runs, err := d.ciRuns()
	if err != nil {
		return "", err
	}
	firstRed := func(r ciRun) bool { return r.Attempt == 1 && r.failed() }
	var refused error
	if red := runsOn(runs, head, firstRed); len(red) > 0 {
		for _, r := range red {
			_, err := d.gh("run", "rerun", fmt.Sprint(r.ID), "--failed")
			refused = errors.Join(refused, err)
		}
		// What GitHub took is running now. What it didn't is still red on its
		// first attempt.
		if runs, err = d.ciRuns(); err != nil {
			return "", err
		}
	}
	notRerun := len(runsOn(runs, head, firstRed)) > 0
	reran := runsOn(runs, head, func(r ciRun) bool { return r.Attempt > 1 })
	switch {
	case len(runsOn(runs, head, ciRun.going)) > 0:
		return "", wait{"CI", "GitHub Actions is still running jobs on " + head}
	case notRerun && refused == nil:
		return "", wait{"CI", "GitHub Actions hasn't started the rerun on " + head + " yet"}
	case notRerun:
		d.noteWait("GitHub didn't rerun the failed jobs on "+head, refused)
		return needsRerun, nil
	case slices.ContainsFunc(reran, func(r ciRun) bool { return !r.passed() }):
		return rerunFailed, nil
	case len(reran) > 0:
		return rerunPassed, nil
	}
	return "", nil
}
