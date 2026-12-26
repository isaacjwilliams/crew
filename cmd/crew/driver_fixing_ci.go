package main

// FixingCI, the step for red CI on a task's PR once it's with the user. crew
// reads the branch's runs from GitHub before the step's call. The call finds out
// why CI is red, and fixes it when the branch caused it. When it didn't, crew has
// GitHub run the failed jobs of a GitHub Actions run again, once, and waits for
// them. Other CI crew knows nothing of, so the call reruns that itself, as the
// project's AGENTS.md says. crew then says on the PR why CI was red and what was
// done, once for each red commit.

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A ciRun is a GitHub Actions run, as `gh run list --json` lists it: its latest
// attempt.
type ciRun struct {
	ID         int    `json:"databaseId"`
	Workflow   string `json:"workflowName"` // empty for a workflow an organization's ruleset runs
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

// firstRed: the run is red, and nobody has rerun it.
func (r ciRun) firstRed() bool { return r.Attempt == 1 && r.failed() }

// going: the run goes on by itself. One that's waiting needs a person's approval.
func (r ciRun) going() bool { return r.Status != "completed" && r.Status != "waiting" }

// name is what the PR and a call know the run by: its workflow, or its ID when
// GitHub doesn't name that.
func (r ciRun) name() string { return cmp.Or(r.Workflow, fmt.Sprintf("workflow run %d", r.ID)) }

// String is the run as a call is told of it.
func (r ciRun) String() string {
	return fmt.Sprintf("%d (%s, attempt %d: %s)", r.ID, r.name(), r.Attempt, cmp.Or(r.Conclusion, r.Status))
}

// maxRunsListed is how many of a branch's runs GitHub lists at most.
const maxRunsListed = 1000

// ciRuns are the newest GitHub Actions runs on the task's branch, newest first, up
// to maxRunsListed. CI that runs elsewhere has none.
func (d driver) ciRuns() ([]ciRun, error) { return d.listRuns() }

// ciRunsAt are ciRuns on one commit. It takes the full SHA: gh lists none for a
// short one, which is what a round names its commit by.
func (d driver) ciRunsAt(sha string) ([]ciRun, error) { return d.listRuns("--commit", sha) }

// listRuns lists the branch's runs, narrowed by more of gh run list's flags.
func (d driver) listRuns(narrowed ...string) ([]ciRun, error) {
	list := []string{"run", "list", "--branch", d.task.Branch(), "--limit", strconv.Itoa(maxRunsListed), "--json", "databaseId,workflowName,headSha,attempt,status,conclusion"}
	out, err := d.gh(append(list, narrowed...)...)
	if err != nil {
		return nil, err
	}
	var runs []ciRun
	if err := json.Unmarshal([]byte(out), &runs); err != nil {
		return nil, fail("crew can't read the CI runs of %s: %v", d.task.Branch(), err)
	}
	return runs, nil
}

// runsOn are the runs on the commit head, a short SHA.
func runsOn(runs []ciRun, head string) []ciRun {
	return slices.DeleteFunc(slices.Clone(runs), func(r ciRun) bool { return !strings.HasPrefix(r.Head, head) })
}

// redCIInHand is the red CI the task came to FixingCI for, oldest first.
func redCIInHand(records []Record) []RedCI {
	var red []RedCI
	for _, round := range roundsInHand(records, worker.FixingCI{}) {
		red = append(red, round.RedCI)
	}
	return red
}

// redCITold tells a call which commits CI is red on, with their failed checks
// and GitHub Actions runs. It waits while GitHub is out of reach.
func (d driver) redCITold(records []Record) (string, error) {
	runs, err := d.ciRuns()
	if err != nil {
		return "", err
	}
	told := "CI is red on:"
	for _, ci := range redCIInHand(records) {
		told += fmt.Sprintf("\n- %s: %s. ", ci.Head, strings.Join(ci.Checks, ", "))
		var on []string
		for _, r := range runsOn(runs, ci.Head) {
			on = append(on, r.String())
		}
		switch {
		case len(on) > 0:
			told += "Its GitHub Actions runs: " + strings.Join(on, ", ") + "."
		case len(runs) == maxRunsListed: // it may have older ones
			told += fmt.Sprintf("None of the branch's newest %d GitHub Actions runs is on it.", maxRunsListed)
		default:
			told += "GitHub Actions has no runs on it."
		}
	}
	return told, nil
}

// checkCIExplained checks what a call says of the red CI: that it explains each
// red commit once, with why CI was red there. Where the branch caused it, it has to
// say what fixed it, and the branch has to have moved on from that commit.
// Whether the branch caused it is the agent's to say.
func checkCIExplained(d driver, records []Record, r worker.CIExplained) error {
	var heads, explained []string
	for _, ci := range redCIInHand(records) {
		heads = append(heads, ci.Head)
	}
	for _, c := range r.Commits {
		explained = append(explained, c.Commit)
	}
	if !slices.Equal(slices.Sorted(slices.Values(explained)), slices.Sorted(slices.Values(heads))) {
		return fmt.Errorf("it has to explain the red CI on each of these commits once, and on no other (commits): %s", strings.Join(heads, ", "))
	}
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	for _, c := range r.Commits {
		if strings.TrimSpace(c.Why) == "" {
			refuse("it doesn't say why CI was red on %s (why)", c.Commit)
		}
		if !c.BranchCaused {
			continue
		}
		if c.BaseFails {
			refuse("it says both that the branch caused the red CI on %s (branch_caused) and that the base branch fails the same way (base_fails): only one can be true", c.Commit)
		}
		if strings.TrimSpace(c.Done) == "" {
			refuse("it says the branch caused the red CI on %s (branch_caused), but not what fixed it (done)", c.Commit)
		}
		// A branch crew can't read is refused already, by driver.check.
		if head, err := branchHead(d.task); err == nil && strings.HasPrefix(head, c.Commit) {
			refuse("it says the branch caused the red CI on %s (branch_caused), but the branch is still there: commit the fix", c.Commit)
		}
	}
	return errors.Join(errs...)
}

// settleRedCI is crew's work with what a call says of the red CI: it brings the
// branch level with origin, has GitHub rerun what the branch didn't break, then
// posts and records why CI was red on each commit. It returns a wait until the
// reruns finish, so each driver until then does this again. It asks for no rerun
// twice, and edits the comments it posted before a stop.
func (d driver) settleRedCI(r worker.CIExplained) error {
	records, err := d.task.Records()
	if err != nil {
		return err
	}
	// First, so the PR has the fix its comment tells of.
	if err := d.branchOnOrigin(); err != nil {
		return err
	}
	outcomes, err := d.rerunRedCI(records, r.Commits)
	if err != nil {
		return err
	}
	me, err := d.gh("api", "user", "--jq", ".login")
	if err != nil {
		return err
	}
	conversation := "repos/{owner}/{repo}/issues/" + d.task.PRNumber() + "/comments"
	onPR, err := d.ghList(conversation)
	if err != nil {
		return err
	}
	for _, ci := range redCIInHand(records) {
		// It's there: checkCIExplained refuses a return that leaves a red commit out.
		c := r.Commits[slices.IndexFunc(r.Commits, func(c worker.RedCommit) bool { return c.Commit == ci.Head })]
		posted := markedComment(onPR, me, ciSummaryMarker(ci.Head))
		if err := d.postCIComment(conversation, posted, ci, strings.TrimSpace(c.Why), d.doneAbout(ci, c, outcomes[ci.Head])); err != nil {
			return err
		}
		if err := d.recordCause(ci.Head, c.BranchCaused); err != nil {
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

// postCIComment posts why CI was red on a commit and what was done about it at
// conversation, the endpoint of the PR's comments, or edits the comment that
// says so already: the one with the ID posted, unless that's empty. It gives up
// on one GitHub will never take, and says so in drive.log. Any other failure is
// a wait, which is why this isn't postOrEditComment.
func (d driver) postCIComment(conversation, posted string, ci RedCI, why, done string) error {
	body := commentBody(ciComment(ci, why, done), ciSummaryMarker(ci.Head))
	args := []string{"api", "--silent", conversation}
	if posted != "" {
		args = []string{"api", "--silent", "--method", "PATCH", "repos/{owner}/{repo}/issues/comments/" + posted}
	}
	_, err := d.ghWithStdin(body, append(args, "-F", "body=@-")...)
	if err == nil {
		return nil
	}
	if refused := neverTaken(body, err); refused != "" {
		d.note("crew gave up on saying on the PR why CI was red on "+ci.Head, refused)
		return nil
	}
	return err
}

// ciComment is why CI was red on a commit, and what was done, as crew says it on
// the PR, laid out as templates/ci-comment.md has it.
func ciComment(ci RedCI, why, done string) string {
	return fmt.Sprintf("## CI was red\n\n**What failed:** %s on %s.\n\n**Why:** %s\n\n**What was done:** %s\n",
		strings.Join(ci.Checks, ", "), ci.Head, why, done)
}

// What the PR is told about red CI the branch didn't cause, in
// templates/ci-comment.md's words.
const (
	baseFails       = "Nothing in this PR caused it: %s fails the same way, so it may need a fix there."
	notTheBranch    = "Nothing in this PR caused it."
	newerCommits    = "The branch has newer commits since, and CI runs on those."
	needsRerun      = "Someone needs to rerun %s."
	rerunPassed     = "A rerun of %s passed."
	rerunFailed     = "A rerun of %s failed again, so it's waiting on a person."
	rerunUnfinished = "A rerun of %s didn't finish, so it's waiting on a person."
)

// doneAbout is what was done about the red CI on a commit, for the PR. Where the
// branch caused it, that's what the call says. Where it didn't, crew says the
// outcome, and then what the call adds.
func (d driver) doneAbout(ci RedCI, c worker.RedCommit, outcome ciOutcome) string {
	added := strings.TrimSpace(c.Done)
	if c.BranchCaused {
		return added
	}
	newer := ""
	if outcome.movedOn {
		newer = newerCommits
	}
	done := sentences(rerunsTold(outcome.runs), newer, added)
	if c.BaseFails {
		return sentences(fmt.Sprintf(baseFails, d.task.Base()), done)
	}
	if done == "" { // the red checks aren't GitHub Actions', and the call reran none
		done = fmt.Sprintf(needsRerun, strings.Join(ci.Checks, ", "))
	}
	return sentences(notTheBranch, done)
}

// sentences joins those that say something.
func sentences(all ...string) string {
	return strings.Join(slices.DeleteFunc(all, func(s string) bool { return s == "" }), " ")
}

// A ciOutcome is what came of a red commit the branch didn't break, once none of
// runs is still going.
type ciOutcome struct {
	movedOn bool    // the branch has newer commits
	runs    []ciRun // the commit's; once the branch has moved on, only those crew asked for a rerun of
}

// rerunRedCI has GitHub run the failed jobs again on each red commit the branch
// didn't break, and gives each commit's outcome once all the runs have finished.
// Until then it's a wait. On a commit the branch has moved on from, it asks for
// nothing, and only follows up what crew asked for before. CI that the base branch
// fails too is rerun like the rest: it may be flaky there as well.
func (d driver) rerunRedCI(records []Record, commits []worker.RedCommit) (map[string]ciOutcome, error) {
	now, err := branchHead(d.task)
	if err != nil {
		return nil, err
	}
	outcomes, unfinished := map[string]ciOutcome{}, false
	for _, c := range commits {
		if c.BranchCaused {
			continue
		}
		outcome := ciOutcome{movedOn: !strings.HasPrefix(now, c.Commit)}
		if outcome.movedOn {
			outcome.runs, err = d.runsAskedFor(records, c.Commit)
		} else {
			outcome.runs, err = d.ciRunsAt(now)
		}
		if err != nil {
			return nil, err
		}
		for _, r := range outcome.runs {
			mayYetShow := false
			if r.firstRed() {
				if mayYetShow, err = d.rerunOnce(records, r); err != nil {
					return nil, err
				}
			}
			unfinished = unfinished || r.going() || mayYetShow
		}
		outcomes[c.Commit] = outcome
	}
	if unfinished {
		return nil, wait{"CI", "GitHub hasn't finished the runs on the red commits"}
	}
	return outcomes, nil
}

// runsAskedFor are the runs on commit, a short SHA, that crew has asked GitHub to
// rerun.
func (d driver) runsAskedFor(records []Record, commit string) ([]ciRun, error) {
	head := rerunHead(records, commit)
	if head == "" {
		return nil, nil
	}
	runs, err := d.ciRunsAt(head)
	return slices.DeleteFunc(runs, func(r ciRun) bool {
		asked, _ := rerunOf(records, r.ID)
		return !asked
	}), err
}

// rerunShows is how long GitHub has to list a rerun, from when crew first finds
// that it doesn't.
var rerunShows = 10 * time.Minute

// rerunOnce sees to a red run GitHub lists no rerun of. If crew hasn't asked for one,
// it asks, and never does again. A refused request, or one whose answer was lost, is
// followed up like any other: GitHub has rerunShows to list the rerun, and
// mayYetShow says whether it still may. That time starts when a later driver first
// finds no rerun listed. It can't start at the request's record, which may take long
// to commit before crew asks. But one driver at a time works on a task, so an earlier
// driver's request is over by then.
func (d driver) rerunOnce(records []Record, run ciRun) (mayYetShow bool, err error) {
	record := func(unlisted bool) error {
		return d.write(fmt.Sprintf("rerun of CI run %d", run.ID), func(add func(Payload) Record) error {
			add(&CIRerun{Run: run.ID, Head: run.Head, Unlisted: unlisted})
			return nil
		})
	}
	asked, unlisted := rerunOf(records, run.ID)
	switch {
	case !asked:
		if err := record(false); err != nil {
			return false, err
		}
		_, err := d.gh("run", "rerun", strconv.Itoa(run.ID), "--failed")
		return true, err
	case unlisted.IsZero():
		return true, record(true)
	}
	return time.Since(unlisted) < rerunShows, nil
}

// rerunsTold is how a red commit's GitHub Actions runs stand, for the PR, once
// none is still going: which workflows need a person to rerun them, and how the
// reruns went, whoever asked for them. It's empty when no run is red or was rerun,
// as when CI runs elsewhere. A push and its PR can each run a workflow: it's named
// once, for the run that most needs a person.
func rerunsTold(runs []ciRun) string {
	var told, named []string
	for _, says := range []string{needsRerun, rerunFailed, rerunUnfinished, rerunPassed} {
		var workflows []string
		for _, r := range runs {
			if r.told() == says && !slices.Contains(named, r.name()) {
				workflows, named = append(workflows, r.name()), append(named, r.name())
			}
		}
		if len(workflows) > 0 {
			told = append(told, fmt.Sprintf(says, strings.Join(workflows, ", ")))
		}
	}
	return strings.Join(told, " ")
}

// told is the sentence that tells the PR how the run stands. A first attempt that
// isn't red has none.
func (r ciRun) told() string {
	switch {
	case r.firstRed():
		return needsRerun
	case r.Attempt == 1:
		return ""
	case r.failed():
		return rerunFailed
	case r.passed():
		return rerunPassed
	}
	return rerunUnfinished // cancelled, or held for approval
}
