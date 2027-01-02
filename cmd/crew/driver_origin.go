package main

// What the driver does about origin (plans/worker-state-machine.md, "When
// origin is out of reach"): it keeps the task's work on origin whenever it can,
// and what it can't do there waits, as nobody's failure.

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A wait is why the task can't go on for now: what it waits on, and why. It's
// nobody's failure: the task stays where it is, and the next driver tries
// again.
type wait struct{ on, why string }

func (w wait) Error() string { return w.why }

// What a step's work can wait on that isn't on this machine.
const (
	forOrigin       = "origin"
	forEvidenceRepo = "the evidence repo"
	forGitHub       = "GitHub"
	forCI           = "CI"
)

// outside says whether w is on one of those. Any other wait is on a person, on another
// crew command, or on something else here.
func (w wait) outside() bool {
	return slices.Contains([]string{forOrigin, forEvidenceRepo, forGitHub, forCI}, w.on)
}

// originWait is the wait for what needs the project's origin, which crew couldn't do.
func originWait(why string) wait { return wait{forOrigin, why} }

// evidenceRepoWait is originWait for the project's evidence repo.
func evidenceRepoWait(why string) wait { return wait{forEvidenceRepo, why} }

// gitHubWait is originWait for what needs gh.
func gitHubWait(why string) wait { return wait{forGitHub, why} }

// waitOn is the wait on what a git or gh command needed when it failed, from its output.
func waitOn(on string, out []byte, err error) wait { return wait{on, whatGitSaid(string(out), err)} }

// faultsIn is what err holds besides waits: anything that isn't a wait is wrong
// on this machine. It takes joined errors apart, but not one wrapped with %w, so
// don't wrap a wait together with a fault that way.
func faultsIn(err error) error {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var faults []error
		for _, e := range joined.Unwrap() {
			faults = append(faults, faultsIn(e))
		}
		return errors.Join(faults...)
	}
	if _, waits := errors.AsType[wait](err); waits {
		return nil
	}
	return err
}

// onlyWaits gives back the wait that err is, if it's no more than that. An error
// that holds a fault too is no wait: the next driver would only meet the fault again.
func onlyWaits(err error) (w wait, waits bool) {
	w, waits = errors.AsType[wait](err)
	return w, waits && faultsIn(err) == nil
}

// syncWithOrigin brings the task's branch, when it's the driver's to move, level with
// origin, as far as it can.
// The driver does this before its first step and whenever it exits. In between it does
// it after each step that left something to push (pushNewWork), after it picks up a call,
// and before a call settles a conflict. Whatever stops it, a wait or another error, holds up
// no step: it goes in drive.log, and the next driver tries again.
//
// Until a conflict is settled, only the branch as crew found it goes to origin:
// what a call has made of it since may be a resolution crew refused.
func (d driver) syncWithOrigin() {
	// When current fails, the branch stays as it is, and the driver's first step
	// reports why.
	if p, err := d.current(); err == nil && d.branchIsTheDrivers(p) {
		err := d.syncBranch(unsettledConflict(p.step))
		d.noteWait("the branch isn't level with origin", err)
		d.keepPushTry(err)
	}
}

// pushNewWork syncs with origin when the task's branch has commits that origin lacks, as
// after a step that made some. Otherwise it asks origin nothing. It leaves the push for later:
//   - while a command waits for its answer, since a push can take long. drive pushes once
//     it has answered.
//   - while a restack crew was stopped in is open: the branch here may be the older one, so
//     the driver settles the restack first.
func (d driver) pushNewWork() {
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return // the next step fails on the same
	}
	at, err := d.current()
	if err != nil {
		return // here too
	}
	if _, restacking := openRestack(at.records); restacking || d.inbox.hasOrders() {
		return
	}
	if d.hasWorkToPush(p, at) {
		d.syncWithOrigin()
	}
}

// unsettledConflict is the conflict a task at step has yet to settle, also while a
// question or a stop holds it there. It's nil when there's none.
func unsettledConflict(step worker.Step) *worker.Conflict {
	switch s := step.(type) {
	case worker.Settling:
		c := s.ToSettle()
		return &c
	case worker.Blocked:
		return unsettledConflict(s.Then)
	case worker.Stopped:
		return unsettledConflict(s.Then)
	}
	return nil
}

// branchIsTheDrivers says whether the driver may move the task's branch, here
// or on origin, with the task at p. A spike's stays off origin. Once a task is
// over, its last move made or not, its branch is no longer crew's: GitHub deletes
// a merged PR's branch, and a push would bring it back. Nor is a branch the
// driver's while the last call has no end on record, since what the call started
// may still be working in the worktree: only picking up a call made on another
// host, which works in no worktree here, fast-forwards it then
// (fastForwardForMovedCall).
// While a restack crew was stopped in is open, the branch stays put until the
// worktree is finished and on a branch: crew checks the restack's record first
// (checkStoppedRestack).
func (d driver) branchIsTheDrivers(p taskPlace) bool {
	if p.open != nil || !d.crewsBranch(p) {
		return false
	}
	if _, restacking := openRestack(p.records); !restacking {
		return true
	}
	project, err := d.loadProject(d.task.Project())
	return err == nil && d.hasFinishedWorktree(project, p.records) && !detached(d.task.Worktree())
}

// crewsBranch says whether the task's branch is crew's to move with the task at
// p: it isn't a spike's, nor that of a task that's over.
func (d driver) crewsBranch(p taskPlace) bool {
	_, ongoing := p.step.(worker.Ongoing)
	return ongoing && p.over == nil && d.task.Kind() != KindSpike
}

// fastForwardForMovedCall fast-forwards the branch of a task that moved here to
// origin's, for a call that another host left open at p, and returns the
// head that call left: origin's. It's empty unless the branch here then holds
// that commit, and that commit holds started, the one the call started on. It
// pushes nothing: until the call's end is on record, origin's branch is what
// says what the call did, and the sync after the pick-up does the rest.
func (d driver) fastForwardForMovedCall(p taskPlace, started string) string {
	if !d.crewsBranch(p) {
		return ""
	}
	project, err := d.loadProject(d.task.Project())
	if err == nil {
		err = d.fetch()
	}
	if err == nil {
		err = d.catchUp()
	}
	var here, there string
	if err == nil {
		here, there, err = tips(project.Repo(), d.task.Branch())
	}
	d.noteWait("the branch isn't level with origin", err)
	if err != nil || !holds(project.Repo(), here, there) || !holds(project.Repo(), there, started) {
		return ""
	}
	return there
}

// branchOnOrigin brings the task's branch here and origin's to the same
// commit, after a fetch:
//   - when origin's holds every commit the branch here has (pushed from
//     elsewhere, say), crew fast-forwards the branch here to it;
//   - when origin's is at a commit the branch here never held, someone else
//     pushed it: crew pushes nothing over it, and waits;
//   - otherwise crew pushes, with a lease on origin's branch as the fetch
//     found it, so a push made since is never lost.
//
// A git command that fails is a wait too.
func (d driver) branchOnOrigin() error { return d.syncBranch(nil) }

// syncBranch is branchOnOrigin for a branch that may hold a conflict nobody has
// settled yet: then crew pushes only the work from before it (toPush).
func (d driver) syncBranch(unsettled *worker.Conflict) error {
	if err := d.fetch(); err != nil {
		return err
	}
	if err := d.catchUp(); err != nil {
		return err
	}
	return d.push(unsettled)
}

// fetch brings origin's branches here as they are now, and drops the ones origin
// has deleted. The clone is shared, so a branch it moves or drops can be the
// parent's of any task: crew notes first where they all start.
func (d driver) fetch() error {
	if err := d.noteBaseSHAs(); err != nil {
		return err
	}
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	if err := fetchOrigin(p.Repo(), "--prune"); err != nil {
		return originWait(err.Error())
	}
	return nil
}

// noteBaseSHAs records where the branch of each of the project's stacked tasks
// in flight starts on its parent's (noteStart), from origin's branches as last
// fetched.
func (d driver) noteBaseSHAs() error {
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	defer d.unlock()
	if err := d.lock(); err != nil {
		return err
	}
	idx, changed := d.branches(p.Name), false
	for _, t := range d.tasks(p.Name) {
		if !t.Status().InFlight() {
			continue
		}
		moved, err := idx.noteStart(t, p.Repo())
		if err != nil {
			return fail("%s: can't record base_sha: %v", t.ID(), err)
		}
		changed = changed || moved
	}
	if changed {
		d.commit("sync " + p.Name)
	}
	return nil
}

// tips are the commits a branch is at in the worktree wt's repo: here, and on
// origin as last fetched, empty when origin has no such branch yet.
//
// Another crew command can change the task's branch and worktree while git works.
// So a caller reads them once, at its start, and passes them to tips and to each
// helper that takes them: what was worked out for one branch never goes to
// another.
func tips(wt, branch string) (here, there string, err error) {
	ours, origins := "refs/heads/"+branch, "refs/remotes/origin/"+branch
	at, err := readRefs(wt,
		func(files refFiles) (branchTips, error) { return files.tips(ours, origins) },
		func() (branchTips, error) { return gitTips(wt, ours, origins) })
	if err != nil {
		return "", "", fmt.Errorf("crew can't find the branch %s here: %w", branch, err)
	}
	return at.here, at.there, nil
}

// branchTips is what tips gives, as one value for readRefs to compare.
type branchTips struct{ here, there string }

// tips reads them from the repo's files.
func (f refFiles) tips(ours, origins string) (branchTips, error) {
	here, err := f.commitAt(ours)
	if err != nil {
		return branchTips{}, err
	}
	there, err := f.commitAt(origins)
	if errors.Is(err, fs.ErrNotExist) { // origin has no such branch yet
		err = nil
	}
	return branchTips{here, there}, err
}

// gitTips asks git for them.
func gitTips(wt, ours, origins string) (branchTips, error) {
	at, err := commitsAt(wt, ours, origins)
	if err == nil && at[ours] == "" {
		at[ours], err = git(wt, "rev-parse", "--verify", ours) // for its error, which says what's wrong
	}
	return branchTips{at[ours], at[origins]}, err
}

// commitsAt reads, with one git, the commit each of the refs is at, by the ref's full
// name. A ref that doesn't exist is left out. git also gives the refs under each name,
// such as refs/heads/a/b for refs/heads/a.
func commitsAt(repo string, refs ...string) (map[string]string, error) {
	out, err := git(repo, append([]string{"for-each-ref", "--format=%(refname) %(objectname)"}, refs...)...)
	at := map[string]string{}
	for line := range strings.Lines(out) {
		ref, commit, _ := strings.Cut(strings.TrimSpace(line), " ")
		at[ref] = commit
	}
	return at, err
}

// catchUp fast-forwards the task's branch here to origin's, as last fetched,
// when origin's holds every commit it has and more. With no worktree here, it
// moves the branch in the clone, or makes it there (catchUpInClone).
func (d driver) catchUp() error {
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	wt, branch := p.worktreeOf(d.task), d.task.Branch()
	if wt == "" {
		return p.catchUpInClone(branch)
	}
	here, there, err := tips(wt, branch)
	if err != nil || !ahead(wt, there, here) {
		return err
	}
	return fastForward(wt, branch, there)
}

// catchUpInClone is catchUp for a branch with no worktree on this machine: it
// moves the branch alone, or makes it when it isn't here and origin has it.
func (p *Project) catchUpInClone(branch string) error {
	repo := p.Repo()
	origins := "refs/remotes/origin/" + branch
	if hasBranch(repo, branch) {
		here, there, err := tips(repo, branch)
		if err != nil || !ahead(repo, there, here) {
			return err
		}
	} else if !gitOK(repo, "show-ref", "--verify", "--quiet", origins) {
		return nil
	}
	p.pruneWorktrees() // git moves no branch that a worktree has checked out, even one that's gone
	if out, err := gitCombined(repo, "branch", "--quiet", "--no-track", "--force", branch, origins); err != nil {
		return fmt.Errorf("crew couldn't bring %s level with origin's: %s", branch, whatGitSaid(string(out), err))
	}
	return nil
}

// originHolds says whether origin's copy of the task's branch, as last fetched,
// holds commit. It's false when origin has no such branch.
func (d driver) originHolds(commit string) bool {
	return holds(d.task.Worktree(), "refs/remotes/origin/"+d.task.Branch(), commit)
}

// ahead says whether origin's copy of a branch, at there, holds every commit the
// branch here, at here, has and more. there and here are tips'.
func ahead(wt, there, here string) bool {
	return there != here && holds(wt, there, here)
}

// newestOf is the newest commit of the branch at here in the worktree wt's repo, and
// at there on origin: origin's when that's ahead, else the one here. here and there
// are tips'.
func newestOf(wt, here, there string) worker.Commit {
	if ahead(wt, there, here) {
		return worker.Commit(there)
	}
	return worker.Commit(here)
}

// waitIfDiverged is the wait for a person when the branch here, at here, holds
// commits that origin's, at there, lacks, and origin's is at one the branch here
// never held: crew can't tell how to bring the two together. It's nil when they
// haven't diverged. here and there are tips'.
func waitIfDiverged(wt, branch, here, there string) error {
	// Equal tips get no shortcut: when the clone lacks that commit, git says no, and a
	// person has to look.
	if there == "" || holds(wt, there, here) || held(wt, branch, there) {
		return nil
	}
	if mergePushedHere(wt, branch, there) {
		return personWait(fmt.Sprintf("origin's %s has crew's own merge, %s, and a commit was made on the branch here meanwhile: merge origin/%s into it", branch, there, branch))
	}
	return personWait(fmt.Sprintf("origin's %s is at %s, a commit the branch here never held: someone else pushed it", branch, there))
}

// pushBranch pushes the task's branch when origin's, as last fetched, lacks
// commits it has, unless the two have diverged.
func (d driver) pushBranch() error { return d.push(nil) }

// push moves origin's copy of the task's branch to the commit toPush gives.
func (d driver) push(unsettled *worker.Conflict) error {
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	wt, branch := d.task.Worktree(), d.task.Branch()
	commit, there, err := toPush(p.Repo(), branch, unsettled)
	if err != nil {
		return err
	}
	return d.pushCommit(wt, branch, commit, there)
}

// toPush is the commit origin's copy of a task's branch should hold, and there, the
// one it's at as last fetched. It's the tip of the branch here, and toPush fails when
// the two have diverged. When the two are the same commit, there's nothing to push.
//
// While a conflict is unsettled and a call has moved the branch, it's the commit the
// branch was at when crew came to the conflict. Then crew only adds commits to origin's
// branch: one at a commit they don't build on may be where a person settled the
// conflict, so it stays as it is.
func toPush(repo, branch string, unsettled *worker.Conflict) (commit, there string, err error) {
	here, there, err := tips(repo, branch)
	if err != nil {
		return "", "", err
	}
	if unsettled == nil || here == string(unsettled.Was) {
		return here, there, waitIfDiverged(repo, branch, here, there)
	}
	was := string(unsettled.Was)
	switch {
	case there == "" || holds(repo, was, there):
		return was, there, nil
	case there == here || holds(repo, there, was): // origin has that work already
		return there, there, nil
	}
	return "", "", originWait(fmt.Sprintf("origin's %s is at %s, and the branch was at %s when crew came to the conflict: crew leaves origin's as it is until the conflict is settled", branch, there, was))
}

// hasWorkToPush says whether crew has commits to push of the task at place, going by
// origin's branches as last fetched. It's false when something else is in the way of
// the push, which syncWithOrigin puts in drive.log: someone else pushed the branch, or
// origin no longer has it (deletedOnOrigin).
func (d driver) hasWorkToPush(p *Project, place taskPlace) bool {
	if !d.branchIsTheDrivers(place) {
		return false
	}
	commit, there, err := toPush(p.Repo(), d.task.Branch(), unsettledConflict(place.step))
	return err == nil && !deletedOnOrigin(d.task, there) && !holds(p.Repo(), there, commit)
}

// deletedOnOrigin says whether t's branch, at there on origin, is gone from it since the
// task's PR opened. GitHub deletes a branch when its PR merges. The PR on record is what
// tells it from a branch that was never pushed.
func deletedOnOrigin(t Task, there string) bool { return there == "" && t.PR() != "" }

// refuseIfDeleted holds back a push that would bring back a branch deleted on origin
// (deletedOnOrigin).
func refuseIfDeleted(t Task, there string) error {
	if deletedOnOrigin(t, there) {
		return personWait(fmt.Sprintf("origin no longer has %s, which %s was opened from, so crew doesn't push it again", t.Branch(), t.PR()))
	}
	return nil
}

// pushCommit moves origin's copy of branch, the task's when its caller read it
// and at there as last fetched, to commit, unless it holds commit already. commit
// needn't be on the branch here yet. It pushes nothing once the task is over,
// which it may be since its caller looked: a fetch or a merge can take long.
//
// The push runs in wt, the task's worktree, and waits until that's finished: the
// repo's pre-push hooks check the code they run beside, and may need what the setup
// makes.
func (d driver) pushCommit(wt, branch, commit, there string) error {
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	if holds(p.Repo(), there, commit) {
		return nil
	}
	if err := d.refuseIfOver(); err != nil {
		return err
	}
	records, err := d.task.Records()
	if err != nil {
		return fail("%v", err)
	}
	if !d.hasFinishedWorktree(p, records) {
		return worktreeWait(fmt.Sprintf("%s has commits origin lacks, which wait for the task's worktree: crew pushes only from there, and it isn't here, or its setup hasn't finished", branch))
	}
	var said bytes.Buffer
	err = d.forcePush(p, d.task, wt, branch, commit, there, &said)
	if _, waits := onlyWaits(err); err == nil || waits {
		return err
	}
	// What git said is the reason, and forcePush writes that to said.
	return waitOn(forOrigin, said.Bytes(), err)
}

// fastForward moves the branch checked out in the worktree wt on to commit,
// which holds every commit the branch has, and the worktree with it.
func fastForward(wt, branch, commit string) error {
	if err := onBranch(wt, branch); err != nil {
		return fmt.Errorf("crew can't fast-forward %s to origin's: %w", branch, err)
	}
	if err := moveUp(wt, branch, commit); err != nil {
		return fmt.Errorf("crew couldn't fast-forward %s to origin's: %w", branch, err)
	}
	return nil
}

// moveUp fast-forwards the branch checked out in the worktree wt to commit, and
// fails with git's words when git refuses: the branch has a commit that commit
// lacks, or uncommitted changes are in the way, which stay as they are.
//
// The user's git config can name a merge strategy, or ask to squash or stash.
// git goes by those even with --ff-only, so moveUp turns them off.
func moveUp(wt, branch, commit string) error {
	cmd := exec.Command("git", "-C", wt, "-c", "branch."+branch+".mergeOptions=",
		"merge", "--ff-only", "--quiet", "--no-autostash", "--strategy=ort", commit)
	if out, err := combinedOutputWithin(cmd, gitLimitOf([]string{"merge"})); err != nil {
		return errors.New(whatGitSaid(string(out), err))
	}
	return nil
}

// held says whether the branch, in the worktree wt's repo, holds commit now or
// held it once: whether commit is in the history of its tip, or of a commit its
// reflog says it was at, as before a rebase.
func held(wt, branch, commit string) bool {
	tips := []string{"refs/heads/" + branch}
	if was, err := git(wt, "log", "--walk-reflogs", "--format=%H", "refs/heads/"+branch); err == nil {
		tips = append(tips, strings.Fields(was)...)
	}
	// The commits in commit's history and in no tip's: none when a tip holds it.
	notHeld, err := git(wt, append([]string{"rev-list", "-n1", commit, "--not"}, tips...)...)
	return err == nil && notHeld == ""
}

// mergePushedHere says whether commit, which the branch never held here, is a
// merge that was pushed to origin's copy of it from the worktree wt's repo, as
// crew pushes its merge of the base before the branch here moves to it. git notes
// each push in the reflog of its own copy of origin's branch.
func mergePushedHere(wt, branch, commit string) bool {
	pushes, _ := git(wt, "log", "--walk-reflogs", "--format=%H %gs", "refs/remotes/origin/"+branch)
	return slices.Contains(strings.Split(pushes, "\n"), commit+" update by push") &&
		gitOK(wt, "rev-parse", "--verify", "--quiet", commit+"^2")
}

// evidenceOnOrigin sends the evidence repo every unsent commit in crew's clone of it, so a
// link on the PR opens. Only the steps that put links there wait for that: crew tick sends
// the commits whatever step a task is in (tickEvidence).
func (d driver) evidenceOnOrigin() error {
	p, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return err
	}
	return d.pushEvidence(p, evidencePushTime, evidencePushTime)
}

// gh runs gh in the project's clone, for a step's work that needs GitHub, and
// returns what it printed. A gh that fails is a wait, with what gh said.
func (d driver) gh(args ...string) (string, error) { return d.ghWithStdin("", args...) }

// ghWithStdin is gh with stdin to read. A comment's text goes there: Linux takes no
// single argument past 128 KB.
func (d driver) ghWithStdin(stdin string, args ...string) (string, error) {
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return "", err
	}
	var said bytes.Buffer
	cmd := p.gh(args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stderr = &said
	out, err := p.tools.output(cmd, ghLimitOf(args))
	if err != nil {
		return "", waitOn(forGitHub, said.Bytes(), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// ghList reads every comment at a gh API endpoint that lists them, as
// Project.ghList does, but a gh that fails is a wait.
func (d driver) ghList(endpoint string) ([]ghComment, error) {
	out, err := d.gh("api", endpoint, "--paginate", "--jq", ".[]")
	if err != nil {
		return nil, err
	}
	return commentsIn(endpoint, []byte(out))
}

// driveLog is the file crew's own lines about the task go in.
func (d driver) driveLog() string { return filepath.Join(d.runsDir(d.task), "drive.log") }

// noteWait notes what waits, and why. why is nil when nothing waits.
func (d driver) noteWait(what string, why error) {
	if why != nil {
		d.note(what, why.Error())
	}
}

// note writes what crew left undone, and why, in the task's drive.log, and says
// where it wrote it. drive.log is for people: crew decides nothing from it.
func (d driver) note(what, why string) {
	log := d.driveLog()
	f, err := openLog(log)
	if err == nil {
		_, err = fmt.Fprintf(f, "%s %s: %s\n", time.Now().Format(logTime), what, strings.TrimRight(why, "\n"))
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		d.warn("crew couldn't write to %s: %v", log, err)
	}
	d.printf("%s: %s; %s says why\n", d.task.ID(), what, log)
}
