package main

// Red CI on an open PR: crew sync records the state of the PR's checks, crew
// ci-fix sends a red build to the task's worker as a review round, and crew
// ci-summary posts the worker's comment saying why CI was red and what it did.
// CI counts only once the worker has handed its PR over (pr-open): before
// that, it's the worker's own business.

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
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
	maxFixes, err := intSetting(p.Settings, "MAX_CI_FIXES")
	if err != nil {
		return err
	}
	if t.PR() == "" {
		return fail("%s has no PR", t.ID())
	}
	if maxFixes == 0 {
		return nothingToDo("MAX_CI_FIXES is 0, so crew leaves CI alone")
	}
	// Read the PR afresh: ci_state is only as fresh as the last sync, and crew
	// sync leaves the status of a task whose PR was closed unmerged as it was.
	out, err := p.ghOutput("pr", "view", t.PR(), "--json", "state,headRefOid,statusCheckRollup")
	if err != nil {
		return quietly(err)
	}
	var pr struct {
		State             string    `json:"state"`
		HeadRefOid        string    `json:"headRefOid"`
		StatusCheckRollup []ciCheck `json:"statusCheckRollup"`
	}
	if err := json.Unmarshal(out, &pr); err != nil {
		return fail("can't read the checks of %s: %v", t.PR(), err)
	}
	if pr.State != "OPEN" {
		return nothingToDo("PR #%s is %s", t.PRNumber(), strings.ToLower(pr.State))
	}
	head := shortSHA(pr.HeadRefOid)
	state, failed := rollup(pr.StatusCheckRollup)
	if state != ciFailing {
		return nothingToDo("CI on %s is %s", head, cmp.Or(string(state), "not set up (no checks)"))
	}
	// The task's status is read under the lock, so one abandoned while gh ran
	// isn't sent anything, and two runs can't both report the same head.
	if err := c.lock(); err != nil {
		return err
	}
	records, finished, err := c.finishRounds(p, t)
	if err != nil {
		return fail("%v", err)
	}
	if feedbackIn(finished) {
		defer c.reportManyRounds(p, t)
	}
	switch st := t.Status(); {
	case st.Finished():
		return nothingToDo("%s is %s", t.ID(), st)
	case st != PROpen:
		return nothingToDo("%s is %s, and its CI is its worker's own business until the PR is handed over (pr-open)", t.ID(), st)
	}
	if ciReported(records, head) {
		return nothingToDo("the red CI on %s is reported already", head)
	}
	checks := strings.Join(failed, ", ")
	if fixes := ciFixes(records); fixes < maxFixes {
		added, err := t.addRound("crew ci-fix", Round{PR: t.PRNumber(), RedCI: RedCI{Head: head, Checks: failed}})
		if err != nil {
			return fail("%v", err)
		}
		fmt.Printf("round %d recorded: CI failed on %s (%s); crew tick sends it to the worker\n", added.Round().Number, head, checks)
	} else {
		q := Question{Kind: QuestionRedCI, Asker: "crew", For: "user", Head: head,
			Text: fmt.Sprintf("CI is still red on %s after %d CI rounds the branch caused (MAX_CI_FIXES=%d): %s. Look at it yourself, or tell the worker to try again.", head, fixes, maxFixes, checks)}
		if _, err := t.ask("crew ci-fix", q); err != nil {
			return fail("%v", err)
		}
		t.Log(fmt.Sprintf("CI still red on %s after %d CI rounds the branch caused; recorded under Open questions for the user", head, fixes))
		fmt.Printf("CI is still red on %s after %d CI rounds the branch caused (MAX_CI_FIXES=%d); recorded under Open questions\n", head, fixes, maxFixes)
	}
	t.Touch()
	c.commit("ci-fix " + p.Name + "/" + t.ID())
	return nil
}

// nothingToDo ends a command that found nothing to do with exit 3, saying why.
func nothingToDo(format string, a ...any) error {
	fmt.Printf("nothing to do: "+format+"\n", a...)
	return exitQuietly(3)
}

// ciSummaryMarker tags a worker's comment on why CI was red on head, so crew
// ci-summary can find it again.
func ciSummaryMarker(head string) string {
	return fmt.Sprintf("<!-- crew ci-summary: %s -->", head)
}

func init() {
	addCommand("ci-summary", cmdCISummary)
	addHelp(helpEntry{
		section: helpTasks,
		order:   260,
		usage:   `crew ci-summary [--not-the-branch] TASK SHA FILE`,
		text: `Post FILE on the task's PR as why CI was red on
commit SHA, which crew reported, or edit the one
there; --not-the-branch: the branch didn't cause
it, so its round doesn't count toward
MAX_CI_FIXES (used by workers)`,
	})
}

// crew ci-summary [--not-the-branch] TASK SHA FILE: posts FILE on the task's PR
// as the worker's account of the red CI crew reported on commit SHA: why it was
// red, and what was done. Each commit gets a comment of its own: when this
// GitHub account's comment for SHA is there already, it is edited to FILE.
// --not-the-branch says the branch didn't cause it, so that round doesn't count
// toward MAX_CI_FIXES; without it, the round counts. crew records the worker's
// word (CICause), and its latest word on a head is the one that counts.
func cmdCISummary(c *Crew, args []string) error {
	if err := c.tools.need("gh"); err != nil {
		return err
	}
	branchCaused := true
	var rest []string
	for _, a := range args {
		if a == "--not-the-branch" {
			branchCaused = false
		} else {
			rest = append(rest, a)
		}
	}
	args = rest
	if len(args) != 3 {
		return usage("crew ci-summary [--not-the-branch] TASK SHA FILE")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	// Before crew migrate, the worker's word has no record to go in: refuse
	// before posting, so the worker runs it again once crew migrate has run.
	if err := checkLedgerFormat(t.projectDir()); err != nil {
		return fail("%v", err)
	}
	head := shortSHA(args[1])
	text, err := textForGitHub(args[2])
	if err != nil {
		return err
	}
	if t.PR() == "" {
		return fail("task has no PR")
	}
	switch records, err := t.Records(); {
	case err != nil:
		return fail("can't tell whether crew reported red CI on %s for %s: %v", head, t.ID(), err)
	case !ciReported(records, head):
		return fail("crew reported no red CI on %s for %s, in a review round or a question", head, t.ID())
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	edited, err := c.postCISummary(os.Stderr, p, t, head, text)
	if err != nil {
		return err
	}
	if edited {
		fmt.Printf("updated the CI summary for %s on PR #%s\n", head, t.PRNumber())
	} else {
		fmt.Printf("posted the CI summary for %s on PR #%s\n", head, t.PRNumber())
	}
	return c.recordCISummary(t, head, branchCaused)
}

// postCISummary posts text on t's PR as why CI was red on head, or edits the
// comment that says so already. What gh says of a failure goes to said.
func (c *Crew) postCISummary(said io.Writer, p *Project, t Task, head, text string) (edited bool, err error) {
	me, err := c.ghLogin()
	if err != nil {
		return false, err
	}
	return p.postOrEditComment(said, t.PRNumber(), me, ciSummaryMarker(head), text)
}

// recordCISummary records whether t's branch caused the red CI on head, once
// the summary is posted. It records only what the latest word on head doesn't
// say already, and commits the ledger even then, so after a write that failed, or
// a stop, doing both again edits the same comment and records and commits what's
// missing.
func (c *Crew) recordCISummary(t Task, head string, branchCaused bool) error {
	defer c.unlock()
	if err := c.lock(); err != nil {
		return err
	}
	recorded, err := t.recordCICause(head, branchCaused)
	if err != nil {
		return fail("can't record what %s's worker found: %v", t.ID(), err)
	}
	if recorded {
		t.Touch()
	}
	c.commit("ci-summary " + t.Project() + "/" + t.ID())
	return nil
}
