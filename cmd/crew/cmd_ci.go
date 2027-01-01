package main

// Red CI on an open PR: crew sync records the state of the PR's checks, and crew
// ci-fix sends a red build to the task's worker as a review round. crew's driver
// posts the comment saying why CI was red and what the worker did.
// CI counts only once the worker has handed its PR over (pr-open): before
// that, it's the worker's own business.

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// ciState is the state of the checks on a PR's head commit, as crew sync records
// it in ci_state: running while any check hasn't finished, then failing if one
// failed, cancelled if one was cancelled or went stale, else passing. It's empty
// when the head has no checks.
type ciState string

const (
	ciRunning ciState = "running"
	ciFailing ciState = "failing"
	// Cancelled isn't failing: nothing on the branch needs fixing, so crew ci-fix
	// leaves it alone. Nor is it passing: the checks never finished their work.
	ciCancelled ciState = "cancelled"
	ciPassing   ciState = "passing"
)

// A check on a PR's head commit, as `gh pr view --json statusCheckRollup` lists
// it: a check run (GitHub Actions, or another GitHub App), or a status context
// (the older commit status API, which some CI services still use).
type ciCheck struct {
	Typename   string `json:"__typename"`
	Name       string `json:"name"`       // a check run's
	Status     string `json:"status"`     // a check run's: QUEUED, IN_PROGRESS, COMPLETED, …
	Conclusion string `json:"conclusion"` // a check run's, once it's COMPLETED
	Context    string `json:"context"`    // a status context's name
	State      string `json:"state"`      // a status context's: PENDING, SUCCESS, FAILURE, …
}

func (ch ciCheck) isStatusContext() bool { return ch.Typename == "StatusContext" }

func (ch ciCheck) finished() bool {
	if ch.isStatusContext() {
		return ch.State != "PENDING" && ch.State != "EXPECTED"
	}
	return ch.Status == "COMPLETED"
}

// failed: the check finished red. A cancelled, stale, skipped or neutral one
// didn't.
func (ch ciCheck) failed() bool {
	if ch.isStatusContext() {
		return ch.State == "FAILURE" || ch.State == "ERROR"
	}
	return slices.Contains([]string{"FAILURE", "TIMED_OUT", "STARTUP_FAILURE", "ACTION_REQUIRED"}, ch.Conclusion)
}

// cancelled: a check run that stopped before it gave a verdict, cancelled or
// left stale by GitHub. Status contexts have no such state.
func (ch ciCheck) cancelled() bool {
	return !ch.isStatusContext() && (ch.Conclusion == "CANCELLED" || ch.Conclusion == "STALE")
}

func (ch ciCheck) name() string {
	if ch.isStatusContext() {
		return ch.Context
	}
	return ch.Name
}

// rollup is the state of a head commit's checks, and once they've all finished,
// the names of those that failed.
func rollup(checks []ciCheck) (ciState, []string) {
	if len(checks) == 0 {
		return "", nil
	}
	var failed []string
	cancelled := false
	for _, ch := range checks {
		if !ch.finished() {
			return ciRunning, nil
		}
		if ch.failed() {
			failed = append(failed, ch.name())
		}
		cancelled = cancelled || ch.cancelled()
	}
	switch {
	case len(failed) > 0:
		return ciFailing, failed
	case cancelled:
		return ciCancelled, nil
	}
	return ciPassing, nil
}

// shortSHA is a commit's abbreviated hash, as the task file's CI lines name it.
func shortSHA(sha string) string { return sha[:min(len(sha), 7)] }

func init() {
	addCommand("ci-fix", cmdCIFix)
	addHelp(helpEntry{
		section: helpTasks,
		order:   240,
		usage:   `crew ci-fix TASK`,
		text: `If CI is red on the head of the task's open PR, and
the worker handed it over, send it the failure as a
review round, once a commit; past MAX_CI_FIXES
rounds the branch caused, ask you instead (run
by crew tick)`,
	})
}

// crew ci-fix TASK: when CI went red on the head of a task's open PR after its
// worker handed the PR over, sends the worker the failure as a review round,
// once for each head commit. After MAX_CI_FIXES rounds the branch caused
// (ciFixes), it asks the user instead. Exits 3 when there's nothing to do.
func cmdCIFix(c *Crew, args []string) error {
	if err := c.tools.need("gh"); err != nil {
		return err
	}
	if len(args) != 1 {
		return usage("crew ci-fix TASK")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	_, err = c.ciFix(p, t)
	return err
}

// ciFixDue: CI is red, as far as the last crew sync knows, on a PR whose red CI
// crew sends its worker. It's crew tick's filter, which saves asking GitHub about
// every PR: crew ci-fix reads the checks again, and decides.
func (t Task) ciFixDue() bool {
	return t.Status().CIAndConflictsGoToWorker() && t.Get("ci_state") == string(ciFailing)
}

// redCIReport is how crew ci-fix reported red CI: in a round for the worker, or a
// question for the user. It has neither when there was nothing to report.
type redCIReport struct {
	round    *Round
	question *Question
	fixes    int // the CI rounds the branch caused before this report (ciFixes)
}

// ciFix does crew ci-fix's work for t. It may return with the ledger lock held.
func (c *Crew) ciFix(p *Project, t Task) (redCIReport, error) {
	var none redCIReport
	maxFixes, err := intSetting(p.Settings, "MAX_CI_FIXES")
	if err != nil {
		return none, err
	}
	if t.PR() == "" {
		return none, fail("%s has no PR", t.ID())
	}
	if maxFixes == 0 {
		return none, c.nothingToDo("MAX_CI_FIXES is 0, so crew leaves CI alone")
	}
	// Read the PR afresh: ci_state is only as fresh as the last sync, and crew
	// sync leaves the status of a task whose PR was closed unmerged as it was.
	out, err := p.ghOutput("pr", "view", t.PR(), "--json", "state,headRefOid,statusCheckRollup")
	if err != nil {
		return none, quietly(err)
	}
	var pr struct {
		State             string    `json:"state"`
		HeadRefOid        string    `json:"headRefOid"`
		StatusCheckRollup []ciCheck `json:"statusCheckRollup"`
	}
	if err := json.Unmarshal(out, &pr); err != nil {
		return none, fail("can't read the checks of %s: %v", t.PR(), err)
	}
	if pr.State != "OPEN" {
		return none, c.nothingToDo("PR #%s is %s", t.PRNumber(), strings.ToLower(pr.State))
	}
	head := shortSHA(pr.HeadRefOid)
	state, failed := rollup(pr.StatusCheckRollup)
	if state != ciFailing {
		return none, c.nothingToDo("CI on %s is %s", head, cmp.Or(string(state), "not set up (no checks)"))
	}
	// The task's status is read under the lock, so one abandoned while gh ran
	// isn't sent anything, and two runs can't both report the same head.
	if err := c.lock(); err != nil {
		return none, err
	}
	records, finished, err := c.finishRounds(p, t)
	if err != nil {
		return none, fail("%v", err)
	}
	if feedbackIn(finished) {
		defer c.reportManyRounds(p, t)
	}
	switch st := t.Status(); {
	case st.Finished():
		return none, c.nothingToDo("%s is %s", t.ID(), st)
	case !st.CIAndConflictsGoToWorker():
		return none, c.nothingToDo("%s is %s, and its CI is its worker's own business until the PR is handed over (pr-open)", t.ID(), st)
	}
	if ciReported(records, head) {
		return none, c.nothingToDo("the red CI on %s is reported already", head)
	}
	checks := strings.Join(failed, ", ")
	reported := redCIReport{fixes: ciFixes(records)}
	if reported.fixes < maxFixes {
		added, err := t.addRound("crew ci-fix", Round{PR: t.PRNumber(), RedCI: RedCI{Head: head, Checks: failed}})
		if err != nil {
			return none, fail("%v", err)
		}
		reported.round = added.Round()
		c.printf("round %d recorded: CI failed on %s (%s)\n", reported.round.Number, head, checks)
	} else {
		q := Question{Kind: QuestionRedCI, Asker: "crew", For: "user", Head: head,
			Text: fmt.Sprintf("CI is still red on %s after %d CI rounds the branch caused (MAX_CI_FIXES=%d): %s. Look at it yourself, or tell the worker to try again.", head, reported.fixes, maxFixes, checks)}
		if _, err := t.ask("crew ci-fix", q); err != nil {
			return none, fail("%v", err)
		}
		reported.question = &q
		t.Log(fmt.Sprintf("CI still red on %s after %d CI rounds the branch caused; recorded under Open questions for the user", head, reported.fixes))
		c.printf("CI is still red on %s after %d CI rounds the branch caused (MAX_CI_FIXES=%d); recorded under Open questions\n", head, reported.fixes, maxFixes)
	}
	t.Touch()
	c.commit("ci-fix " + p.Name + "/" + t.ID())
	return reported, nil
}

// nothingToDo ends a command that found nothing to do with exit 3, saying why.
func (c *Crew) nothingToDo(format string, a ...any) error {
	c.printf("nothing to do: "+format+"\n", a...)
	return exitQuietly(3)
}
