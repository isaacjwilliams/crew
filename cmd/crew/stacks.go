package main

// A task is stacked when its base is another task's branch; that task is its
// parent. Nothing else records the relationship, so it can't disagree with base.
//
// These functions read git only through the project's REPO, whose refs every
// task worktree shares, and never touch its working tree.

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// Branches indexes task files by project and branch, for parentOf.
type Branches map[string]Task

// branches indexes the tasks of a project, or of every project when it's empty.
func (c *Crew) branches(project string) Branches {
	idx := Branches{}
	for _, t := range c.tasks(project) {
		if b := t.Branch(); b != "" {
			idx[taskProjectDir(t)+":"+b] = t
		}
	}
	return idx
}

// taskProjectDir is the name of the project directory a task file is in.
func taskProjectDir(t Task) string { return filepath.Base(filepath.Dir(filepath.Dir(t.Path))) }

// parentOf is the task t is stacked on, if any.
func (idx Branches) parentOf(t Task) (Task, bool) { return idx.parentWith(t, t.Base()) }

// parentWith is the task t would be stacked on with this base, if any.
func (idx Branches) parentWith(t Task, base string) (Task, bool) {
	if base == "" {
		return Task{}, false
	}
	p, ok := idx[taskProjectDir(t)+":"+base]
	if !ok || p.Path == t.Path {
		return Task{}, false
	}
	return p, true
}

// childrenOf are the tasks stacked on t.
func (idx Branches) childrenOf(t Task) []Task {
	var children []Task
	for _, c := range idx {
		if p, ok := idx.parentOf(c); ok && p.Path == t.Path {
			children = append(children, c)
		}
	}
	return children
}

// stackRefusal says why a task of kind child can't be stacked on parent, of kind
// parentKind, or nothing. Only kinds that make a PR take part in stacks: a
// restack pushes the branch, and a task's PR targets its parent's branch on
// origin. A kind crew doesn't know is left to the commands that report it.
func stackRefusal(child Kind, parent Task, parentKind Kind) error {
	if rules, ok := child.rules(); ok && !rules.pr {
		return fail("a %s's branch stays local, so it can't be stacked", child)
	}
	if rules, ok := parentKind.rules(); ok && !rules.pr {
		return fail("a %s's branch is never pushed, so nothing can stack on %s", parentKind, parent.ID())
	}
	return nil
}

// liveParent is the task t is stacked on once crew dispatch has moved it past
// any parents that have merged (effectiveBase): its parent, or the first task
// further down the stack that hasn't merged.
func (idx Branches) liveParent(t Task) (Task, bool) {
	for range 50 {
		p, ok := idx.parentOf(t)
		if !ok || p.Status() != Merged {
			return p, ok
		}
		t = p
	}
	return Task{}, false
}

// below: d is further down t's stack, its parent or a task the parent is
// stacked on, and so on down.
func (idx Branches) below(t, d Task) bool {
	for range 50 {
		p, ok := idx.parentOf(t)
		if !ok {
			return false
		}
		if p.Path == d.Path {
			return true
		}
		t = p
	}
	return false
}

// abandonedParent is the task t is stacked on (liveParent), when that task is
// abandoned: it will never push or merge, so t can't dispatch on it.
func (idx Branches) abandonedParent(t Task) (Task, bool) {
	p, ok := idx.liveParent(t)
	return p, ok && p.Status() == Abandoned
}

// effectiveBase is the branch a task belongs on now: its own base, or, once its
// parent has merged, whatever the parent was based on (the default branch when a
// stack merges bottom-up).
func (idx Branches) effectiveBase(t Task) string {
	for range 50 {
		p, ok := idx.parentOf(t)
		if !ok || p.Status() != Merged {
			break
		}
		t = p
	}
	return t.Base()
}

// restackReason says why a stacked task's branch has to be rebased, or nothing:
// "<parent> merged", "<parent> abandoned", or "<parent> moved" when the parent's
// pushed branch has commits this one lacks. It reads the refs as last fetched.
func (idx Branches) restackReason(t Task, repo string) string {
	p, ok := idx.parentOf(t)
	if !ok {
		return ""
	}
	if !hasBranch(repo, t.Branch()) {
		return ""
	}
	switch p.Status() {
	case Merged:
		return p.ID() + " merged"
	case Abandoned:
		return p.ID() + " abandoned"
	}
	tip, err := commitOf(repo, "refs/remotes/origin/"+p.Branch())
	// Nothing can be rebased onto a commit the clone lacks. isAncestor is false for one too,
	// so hasCommit comes after it, and a branch that's up to date costs one git, not two.
	if err != nil || isAncestor(repo, tip, "refs/heads/"+t.Branch()) || !hasCommit(repo, tip) {
		return ""
	}
	return p.ID() + " moved"
}

// raiseRisk makes a task high risk when its own work (ownWork) changes a file
// that matches one of the project's SENSITIVE_PATHS (git pathspecs), and logs
// the first such file. When the raise turns the task's automated review back on
// (AutomatedReviewOff), the line says so too. It says the same of the pre-PR
// passes (PrePRReviewOff) when the worker may not have reached them, and never
// at its hand-over (handingOver), when they're behind it. It never lowers a
// tier. It returns the line it logged, or nothing, and an error when it couldn't
// look. Call it with the lock held.
func raiseRisk(t Task, p *Project, handingOver bool) (string, error) {
	pathspecs := strings.Fields(p.Settings["SENSITIVE_PATHS"])
	if len(pathspecs) == 0 || t.Risk() == RiskHigh {
		return "", nil
	}
	work, err := ownWork(t, p.Repo())
	if err != nil {
		return "", fmt.Errorf("couldn't check SENSITIVE_PATHS: %w", err)
	}
	var touched []string
	for _, w := range work {
		out, err := git(p.Repo(), append([]string{"diff", "-z", "--name-only", w.since, w.tip, "--"}, pathspecs...)...)
		if err != nil {
			return "", fmt.Errorf("couldn't check SENSITIVE_PATHS (%s): git diff failed; is each one a pathspec?", strings.Join(pathspecs, " "))
		}
		for _, f := range strings.Split(out, "\x00") {
			if f != "" && !slices.Contains(touched, f) {
				touched = append(touched, f)
			}
		}
	}
	if len(touched) == 0 {
		return "", nil
	}
	slices.Sort(touched)
	line := "risk → high: touches " + touched[0]
	if len(touched) > 1 {
		line += fmt.Sprintf(" (+%d more)", len(touched)-1)
	}
	if t.AutomatedReviewOff() && atoiOr0(p.Settings["AUTO_REVIEWS"]) > 0 {
		line += "; automated review back on"
	}
	// The worker may not have reached its pre-PR passes while it has neither
	// opened its PR nor handed over: a task that makes no PR (pr_mode none)
	// never opens one, so only its hand-over tells.
	if t.PrePRReviewOff() && !handingOver && t.PR() == "" {
		switch handedOver, err := t.HandedOver(); {
		case err != nil:
			line += "; pre-PR passes back on unless it has handed over, which crew can't tell: " + err.Error()
		case !handedOver:
			line += "; pre-PR passes back on"
		}
	}
	t.Set("risk", string(RiskHigh))
	t.Touch()
	t.Log(line)
	return line, nil
}

// branchWork is a task's own work in one commit of its branch, tip: what tip
// changes since the commit where that work starts.
type branchWork struct{ since, tip string }

// here says whether the work is the branch's here, rather than on origin.
func (w branchWork) here() bool { return strings.HasPrefix(w.tip, "refs/heads/") }

// ownWork is a task's own work at each tip of its branch: here and on origin, as
// last fetched, since either may have commits the other lacks.
func ownWork(t Task, repo string) ([]branchWork, error) {
	var work []branchWork
	for _, tip := range []string{"refs/heads/" + t.Branch(), "refs/remotes/origin/" + t.Branch()} {
		if !gitOK(repo, "show-ref", "--verify", "--quiet", tip) {
			continue
		}
		w, err := workIn(t, repo, tip)
		if err != nil {
			return nil, err
		}
		work = append(work, w)
	}
	if len(work) == 0 {
		return nil, fmt.Errorf("branch %s isn't here or on origin", t.Branch())
	}
	return work, nil
}

// workIn is the task's own work in commit c, which may be from before a restack:
// it starts where c left origin/<base>, or at the newest cut c contains when
// that's later. The cuts are base_sha and the earlier_base_shas it moved from:
// a rebased parent, or a merged one whose branch is gone, leaves the merge base
// behind the parent's work.
func workIn(t Task, repo, c string) (branchWork, error) {
	base := "refs/remotes/origin/" + t.Base()
	since, err := git(repo, "merge-base", base, c)
	if err != nil {
		if !gitOK(repo, "rev-parse", "--verify", "--quiet", c+"^{commit}") {
			return branchWork{}, fmt.Errorf("%s isn't a commit in %s", c, repo)
		}
		since = ""
	}
	for _, cut := range strings.Fields(t.Get("base_sha") + " " + t.Get("earlier_base_shas")) {
		// With no merge base, since is empty and holds no cut, so any cut c contains is
		// later. A cut at since would change nothing, so git isn't asked about it.
		if cut != since && isAncestor(repo, cut, c) && !isAncestor(repo, cut, since) {
			since = cut
		}
	}
	if since == "" {
		if !gitOK(repo, "rev-parse", "--verify", "--quiet", base+"^{commit}") {
			return branchWork{}, fmt.Errorf("origin/%s is gone, and no base_sha says where %s starts", t.Base(), c)
		}
		return branchWork{}, fmt.Errorf("%s has no merge base with origin/%s", c, t.Base())
	}
	return branchWork{since, c}, nil
}

// unchangedSince: w is the work that was, unchanged. Replayed onto where w
// starts, then's work gives exactly w's tree, so a restack or a merge of the
// base that git made on its own keeps it, and any other change doesn't.
func (w branchWork) unchangedSince(repo string, then branchWork) (bool, error) {
	replayed, err := then.replayOnto(repo, w.since)
	if err != nil || replayed.conflicted {
		return false, err
	}
	tree, err := git(repo, "rev-parse", w.tip+"^{tree}")
	if err != nil {
		return false, fmt.Errorf("git rev-parse %s^{tree} failed in %s", w.tip, repo)
	}
	return replayed.tree == tree, nil
}

// A replay is what git makes of a task's own work, put onto another commit in one
// merge.
type replay struct {
	tree       string // holds conflict markers where git couldn't put the two together
	conflicted bool
	said       string // the files in conflict, and what git says of each
}

// replayOnto replays w's work onto the commit onto. The markers in its tree show
// what each side has, and what both started from.
func (w branchWork) replayOnto(repo, onto string) (replay, error) {
	// git writes the tree on the first line, and exits 1 when the replay
	// conflicts. With nothing on that line, it couldn't replay at all.
	out, err := git(repo, "-c", "merge.conflictStyle=diff3", "merge-tree", "--write-tree", "--name-only", "--merge-base="+w.since, onto, w.tip)
	tree, said, _ := strings.Cut(out, "\n")
	if tree == "" {
		return replay{}, fmt.Errorf("git merge-tree couldn't replay %s onto %s in %s (crew needs git 2.40 or later)", w.tip, onto, repo)
	}
	return replay{tree, err != nil, said}, nil
}

// retargetReason says why a task's open PR has to be pointed at another branch,
// or nothing: "PR targets <pr_base>, not <base>" when the base crew sync last read
// from GitHub isn't the one the task belongs on now (effectiveBase), so a PR that
// GitHub moved itself when a parent merged isn't sent back. It applies to any
// task, stacked or not, and never asks for a rebase: that's restackReason's. It
// stays quiet until origin has the base, as last fetched, since GitHub can't
// target a branch it doesn't have.
func (idx Branches) retargetReason(t Task, repo string) string {
	if !idx.prOffBase(t) {
		return ""
	}
	if !gitOK(repo, "show-ref", "--verify", "--quiet", "refs/remotes/origin/"+idx.effectiveBase(t)) {
		return ""
	}
	return idx.offBaseReason(t, t.Get("pr_base"))
}

// prOffBase: crew sync last saw the task's open PR target a branch other than
// the one the task belongs on now.
func (idx Branches) prOffBase(t Task) bool {
	return t.HasOpenPR() && idx.offBaseReason(t, t.Get("pr_base")) != ""
}

// offBaseReason says "PR targets <prBase>, not <base>" when the task's PR targets
// prBase but the task belongs on another branch now (effectiveBase). It's empty
// when prBase is that branch, or unknown.
func (idx Branches) offBaseReason(t Task, prBase string) string {
	if base := idx.effectiveBase(t); prBase != "" && prBase != base {
		return fmt.Sprintf("PR targets %s, not %s", prBase, base)
	}
	return ""
}

// onBase: the task's branch needs no rebase for its PR to target its base. A
// stacked task's holds its parent's latest commit (restackReason has nothing to
// say), and an unstacked task's starts on its base: base_sha is on origin/<base>.
// An unstacked task moved off an abandoned parent isn't, since it still holds
// that parent's commits.
func (idx Branches) onBase(t Task, repo string) bool {
	if _, stacked := idx.parentOf(t); stacked {
		return idx.restackReason(t, repo) == ""
	}
	return startsOnBase(t, repo)
}

// startsOnBase: base_sha, where the task's own commits start, is on
// origin/<base>, as last fetched.
func startsOnBase(t Task, repo string) bool {
	return isAncestor(repo, t.Get("base_sha"), "refs/remotes/origin/"+t.Base())
}

// isAncestor: commit is one of's commits. It's false when either is empty or isn't in
// the clone. holds asks the same with the two the other way round.
func isAncestor(repo, commit, of string) bool {
	return commit != "" && of != "" && gitOK(repo, "merge-base", "--is-ancestor", commit, of)
}

// holds: tip has commit in its history, or is at it. It's isAncestor, asked of the tip.
func holds(repo, tip, commit string) bool { return isAncestor(repo, commit, tip) }

// lastCommitOf is the last commit of origin/<base>, as last fetched, that t's branch
// has, or empty when origin has no such branch.
func lastCommitOf(t Task, base, repo string) string {
	commit, _ := git(repo, "merge-base", "refs/remotes/origin/"+base, "refs/heads/"+t.Branch())
	return commit
}

// prCanFollow: pointing t's PR at its base would bring only t's own commits
// there. The branch needs no rebase (onBase), and holds no other commits its base
// lacks (startsOnBase), such as an abandoned parent's once the task moved to that
// parent's own base. onBase alone lets a stacked branch with such commits through.
func (idx Branches) prCanFollow(t Task, repo string) bool {
	return idx.onBase(t, repo) && startsOnBase(t, repo)
}

// restackTarget is the commit a stacked task's branch belongs on now: the tip of
// its effective base on origin, as last fetched. Empty if that branch isn't on
// origin.
func (idx Branches) restackTarget(t Task, repo string) string {
	sha, _ := git(repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+idx.effectiveBase(t)+"^{commit}")
	return sha
}

// rebase is what moves a stacked task's branch onto its parent's latest commit,
// or onto the branch the parent merged into, and how a worker is told to run it.
type rebase struct {
	reason  string // why it's needed: restackReason's answer
	onto    string // origin's tip of newBase
	baseSHA string // base_sha: the last of the parent's commits in the branch
	newBase string // the branch the task belongs on now (effectiveBase)
	parent  string // the parent's ID
	task    string // the task's ID
	branch  string // the task's branch
	lease   string // where origin has the branch now; empty when it has none
}

// rebaseFor is t's rebase onto its parent, or why there's none to run. It's the
// zero rebase when t's branch already holds its parent's latest commit.
func (idx Branches) rebaseFor(t, parent Task, repo string) (rebase, error) {
	r := rebase{reason: idx.restackReason(t, repo), newBase: idx.effectiveBase(t), parent: parent.ID(), task: t.ID(), branch: t.Branch()}
	if r.reason == "" {
		return rebase{}, nil
	}
	if r.onto = idx.restackTarget(t, repo); r.onto == "" {
		return rebase{}, fail("origin/%s doesn't exist, so there's nothing to restack %s onto", r.newBase, t.ID())
	}
	if r.baseSHA = t.Get("base_sha"); r.baseSHA == "" {
		return rebase{}, fail("%s has no base_sha (it was dispatched before crew recorded one). Find the last commit of %s's in %s and run 'crew set %s base_sha <sha>'", t.ID(), r.parent, r.branch, t.ID())
	}
	if !gitOK(repo, "merge-base", "--is-ancestor", r.baseSHA, "refs/heads/"+r.branch) {
		return rebase{}, fail("%s no longer contains %s's commits (base_sha %s), so it looks restacked already. If it is, record it with 'crew set %s base %s'", r.branch, r.parent, cut(r.baseSHA, 12), t.ID(), r.newBase)
	}
	// The push's lease is where origin has the branch now, so the push fails if
	// anyone else moved it. A branch that was never pushed gets none, which tells
	// crew force-push it must not exist on origin yet.
	r.lease, _ = git(repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+r.branch+"^{commit}")
	return r, nil
}

// restackedOnto is where t's branch starts on its effective base, when it has
// been moved there and t's base and base_sha don't say so yet: by a call that
// settled a conflict, say. It's empty when there's nothing to record, and while
// t is stacked on a task that hasn't merged, whose branch noteBaseSHA follows.
func (idx Branches) restackedOnto(t Task, repo string) string {
	branch, baseSHA := "refs/heads/"+t.Branch(), t.Get("base_sha")
	parent, stacked := idx.parentOf(t)
	if stacked && parent.Status() != Merged {
		return ""
	}
	start := lastCommitOf(t, idx.effectiveBase(t), repo)
	if start == "" {
		return ""
	}
	leftBaseSHA := !isAncestor(repo, baseSHA, branch)
	if !stacked {
		if leftBaseSHA {
			return start
		}
		return ""
	}
	// The parent merged. The branch is on the merge when it starts on a commit the
	// parent's branch never had, or on the base's last commit, which is the parent's
	// own after a fast-forward. It holds none of the parent's commits then but those
	// the base holds too: a squash or a rebase merge brings none there, a merge commit
	// or a fast-forward all.
	startsOnMerge := !isAncestor(repo, start, baseSHA) || start == idx.restackTarget(t, repo)
	if baseSHA != "" && startsOnMerge && (leftBaseSHA || isAncestor(repo, baseSHA, start)) {
		return start
	}
	return ""
}

// holdsParentsWork says whether onto, origin's tip of the base as last fetched,
// already holds the work of the parent that merged into it, however it was
// merged: merging the parent's last commit into it changes nothing.
func (r rebase) holdsParentsWork(repo string) bool {
	merged, err := git(repo, "merge-tree", "--write-tree", r.onto, r.baseSHA)
	tree, _ := git(repo, "rev-parse", r.onto+"^{tree}")
	return err == nil && merged == tree
}

// steps tells a worker to run the rebase and push the result.
func (r rebase) steps() string {
	return fmt.Sprintf("rebase your branch with `git fetch origin && git rebase --onto %s %s`. %s is origin/%s now; %s is the last of %s's commits in your branch. Push the result with `%s`, exactly as written and as a command on its own.",
		r.onto, r.baseSHA, r.onto, r.newBase, r.baseSHA, r.parent, r.push())
}

// push is the command that pushes the rebased branch over origin's, with the
// lease rebaseFor recorded.
func (r rebase) push() string {
	if r.lease == "" { // origin has no branch yet
		return "crew force-push " + r.task
	}
	return "crew force-push " + r.task + " " + r.lease
}

// afterPush tells the worker of t what to run once it has pushed the rebase,
// when the task or its PR has to move to another branch too. retarget is
// retargetReason's answer for t.
func (r rebase) afterPush(t Task, retarget string) string {
	switch {
	case r.newBase != t.Base(): // The parent merged: the task moves to what it merged into, PR and all.
		pr := ""
		if t.PR() != "" {
			pr = fmt.Sprintf("`gh pr edit --base %s` and ", r.newBase)
		}
		return fmt.Sprintf(" Your base is now %s: after pushing, run %s`crew set %s base %s`.", r.newBase, pr, t.ID(), r.newBase)
	case retarget != "": // The task moved already, and its PR hasn't followed.
		return fmt.Sprintf(" Your PR targets %s, not your base: after pushing, run `gh pr edit --base %s`.", t.Get("pr_base"), r.newBase)
	}
	return ""
}

// movesBeforeHandOver is why crew doesn't restack a task that hasn't been
// handed over: its worker checks its branch and PR with crew check-base before
// each costly step of its first run, and crew hand-over refuses its first
// hand-over while they're off the task's base (refuseOffBase). Both tell the
// worker how to move them.
const movesBeforeHandOver = "its own worker moves its branch and PR before its first hand-over; crew check-base and crew hand-over tell it how"

// parentNeedsRestack: a stack restacks bottom-up, and a parent that is about to
// be rebased would only move this task again.
func (idx Branches) parentNeedsRestack(t Task, repo string) bool {
	p, ok := idx.parentOf(t)
	return ok && p.Status().InFlight() && idx.restackReason(p, repo) != ""
}

// noteBaseSHA moves base_sha, the newest commit of the parent's branch that the
// task's own branch contains: where `git rebase --onto` has to cut. Once the
// parent is squash-merged or rebased, the merge base of the two branches falls
// back to a commit before the parent's work, so the recorded one is kept for as
// long as the task's branch still contains it. It reports whether it moved
// base_sha (moveBaseSHA). Call it with the lock held.
func noteBaseSHA(t, parent Task, repo string) (bool, error) {
	start := startOn(t, parent.Branch(), repo)
	if start == t.Get("base_sha") {
		return false, nil
	}
	return true, moveBaseSHA(t, start)
}

// startOn is where t's own commits start while its branch is built on base: the
// newest commit of origin/<base> it has, or base_sha while the branch still has that
// and origin/<base> has dropped it.
func startOn(t Task, base, repo string) string {
	old := t.Get("base_sha")
	start := lastCommitOf(t, base, repo)
	if start == old {
		return old // nothing moved, so there's no need to ask git about history
	}
	if start == "" || isAncestor(repo, old, "refs/heads/"+t.Branch()) && !isAncestor(repo, old, start) {
		return old
	}
	return start
}

// noteStart is noteBaseSHA for t when it's stacked, except while crew restacks
// it. A restack crew is making, or was stopped in, records base_sha itself, and
// only while base_sha is the one it started from. Call it with the lock held.
func (idx Branches) noteStart(t Task, repo string) (moved bool, err error) {
	parent, stacked := idx.parentOf(t)
	if !stacked || t.restacking() {
		return false, nil
	}
	return noteBaseSHA(t, parent, repo)
}

// moveBaseSHA records to as the task's base_sha, and the one it moves from at
// the front of earlier_base_shas, so evidence from before the move can still
// be checked (workIn). Both keys are written in one step, so a failed write
// leaves both as they were. Call it with the lock held.
func moveBaseSHA(t Task, to string) error {
	ls, err := t.read()
	if err != nil {
		return err
	}
	if old, _ := lookupKey(ls, "base_sha"); old != "" {
		ls = setKey(ls, "earlier_base_shas", earlierBaseSHAs(ls))
	}
	return t.writeLines(setKey(ls, "base_sha", to))
}

// earlierBaseSHAs is what earlier_base_shas holds once base_sha moves, from
// the lines of a task's file: the base_sha it moves from, then the ones
// before it.
func earlierBaseSHAs(ls []string) string {
	old, _ := lookupKey(ls, "base_sha")
	earlier, _ := lookupKey(ls, "earlier_base_shas")
	return strings.TrimSpace(old + " " + earlier)
}

// goalTasks are the tasks that belong to the goal.
func (c *Crew) goalTasks(g Goal) []Task {
	var ts []Task
	for _, t := range c.tasks(g.Project()) {
		if t.Goal() == g.ID() {
			ts = append(ts, t)
		}
	}
	return ts
}

// taskGoal is the goal the task belongs to, if any.
func (c *Crew) taskGoal(t Task) (Goal, bool) {
	g := t.Goal()
	return Goal{c.doc(c.path("projects", t.Project(), "goals", g+".md"))}, g != ""
}
