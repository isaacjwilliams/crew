package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// stackRepo is a clone whose origin, as last fetched, has main and the branches
// named, all at its one commit, which every local branch named also holds.
func stackRepo(t *testing.T, branches ...string) string {
	t.Helper()
	repo := t.TempDir()
	runIn(t, repo, "git", "init", "-q", "-b", "main")
	runIn(t, repo, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init")
	runIn(t, repo, "git", "update-ref", "refs/remotes/origin/main", "HEAD")
	for _, b := range branches {
		runIn(t, repo, "git", "branch", b)
		runIn(t, repo, "git", "update-ref", "refs/remotes/origin/"+b, "HEAD")
	}
	return repo
}

// stackTask writes a task file in project p of a ledger at dir, from front matter
// lines.
func stackTask(t *testing.T, dir, name string, fields ...string) Task {
	t.Helper()
	p := filepath.Join(dir, "projects", "p", "tasks", name+".md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\nid: " + name + "\n" + strings.Join(fields, "\n") + "\n---\n# " + name + "\n\n## Log\n"
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return Task{Doc{Path: p}}
}

func TestRetargetReason(t *testing.T) {
	repo := stackRepo(t, "agent/parent")
	pr := []string{"status: pr-open", "pr: https://github.com/o/r/pull/7", "pr_state: open"}
	for _, c := range []struct {
		name   string
		fields []string
		want   string
	}{
		{"a stacked task whose PR targets another branch", slices.Concat(pr, []string{"base: agent/parent", "pr_base: main"}), "PR targets main, not agent/parent"},
		{"an unstacked task whose PR targets another branch", slices.Concat(pr, []string{"base: main", "pr_base: agent/gone"}), "PR targets agent/gone, not main"},
		{"a PR that targets the task's base", slices.Concat(pr, []string{"base: agent/parent", "pr_base: agent/parent"}), ""},
		{"a PR whose base crew sync hasn't read", slices.Concat(pr, []string{"base: agent/parent", "pr_base:"}), ""},
		{"a base that isn't on origin yet", slices.Concat(pr, []string{"base: agent/new", "pr_base: main"}), ""},
		{"no PR", []string{"status: working", "pr:", "base: agent/parent", "pr_base: main"}, ""},
		{"a PR closed unmerged", []string{"status: pr-open", "pr: https://github.com/o/r/pull/7", "pr_state: closed", "base: agent/parent", "pr_base: main"}, ""},
		{"a task that isn't in flight", []string{"status: merged", "pr: https://github.com/o/r/pull/7", "pr_state: merged", "base: agent/parent", "pr_base: main"}, ""},
	} {
		task := stackTask(t, t.TempDir(), "001-a", c.fields...)
		if got := (Branches{}).retargetReason(task, repo); got != c.want {
			t.Errorf("%s: retargetReason = %q, want %q", c.name, got, c.want)
		}
	}
}

// A parent's pushed branch that crew can't read asks for no rebase: there's nothing here
// to rebase onto.
func TestRestackReasonOfAParentCrewCantRead(t *testing.T) {
	const pushed = "refs/remotes/origin/agent/parent"
	for name, damage := range map[string]func(g gitRepo){
		"origin has no such branch": func(g gitRepo) { g.git("update-ref", "-d", pushed) },
		"it's at a commit the clone lacks": func(g gitRepo) {
			ref := filepath.Join(g.repo, ".git", filepath.FromSlash(pushed))
			if err := os.WriteFile(ref, []byte(strings.Repeat("1", 40)+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			g, dir := gitRepo{t, stackRepo(t, "agent/parent", "agent/child")}, t.TempDir()
			stackTask(t, dir, "001-parent", "status: pr-open", "base: main", "branch: agent/parent")
			child := stackTask(t, dir, "002-child", "status: pr-open", "base: agent/parent", "branch: agent/child")
			g.git("update-ref", pushed, g.commit("more"))
			if got := (&Crew{Home: dir}).branches("p").restackReason(child, g.repo); got != "001-parent moved" {
				t.Fatalf("with the parent's branch moved, restackReason = %q", got)
			}
			damage(g)
			if got := (&Crew{Home: dir}).branches("p").restackReason(child, g.repo); got != "" {
				t.Errorf("restackReason = %q, want nothing", got)
			}
		})
	}
}

// A retarget and a rebase are separate questions: a task can need both, and a
// parent that only needs a retarget doesn't hold back its child's rebase.
func TestRetargetIsNotARestack(t *testing.T) {
	repo := stackRepo(t, "agent/grand", "agent/parent", "agent/child")
	dir := t.TempDir()
	stackTask(t, dir, "001-grand", "status: pr-open", "base: main", "branch: agent/grand")
	parent := stackTask(t, dir, "002-parent", "status: pr-open", "base: agent/grand", "branch: agent/parent",
		"pr: https://github.com/o/r/pull/2", "pr_state: open", "pr_base: main")
	child := stackTask(t, dir, "003-child", "status: pr-open", "base: agent/parent", "branch: agent/child",
		"pr: https://github.com/o/r/pull/3", "pr_state: open", "pr_base: agent/grand")
	idx := (&Crew{Home: dir}).branches("p")

	if got := idx.retargetReason(parent, repo); got != "PR targets main, not agent/grand" {
		t.Fatalf("parent's retargetReason = %q", got)
	}
	if got := idx.restackReason(parent, repo); got != "" {
		t.Errorf("a retarget alone is no rebase, but restackReason = %q", got)
	}
	if idx.parentNeedsRestack(child, repo) {
		t.Error("a parent that only needs a retarget holds back its child")
	}

	// The parent's branch moves: the child needs a rebase and a retarget.
	runIn(t, repo, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "more")
	runIn(t, repo, "git", "update-ref", "refs/remotes/origin/agent/parent", "HEAD")
	if got := idx.restackReason(child, repo); got != "002-parent moved" {
		t.Errorf("child's restackReason = %q, want 002-parent moved", got)
	}
	if got := idx.retargetReason(child, repo); got != "PR targets agent/grand, not agent/parent" {
		t.Errorf("child's retargetReason = %q", got)
	}
}

// A restack's push names where origin has the branch as its lease, so the push
// fails if anyone moved it since; a branch origin doesn't have gets no lease.
func TestRebasePushLeasesOriginsBranch(t *testing.T) {
	repo := stackRepo(t, "agent/parent", "agent/child")
	first := gitOut(t, repo, "rev-parse", "HEAD")
	dir := t.TempDir()
	parent := stackTask(t, dir, "001-parent", "status: pr-open", "base: main", "branch: agent/parent")
	child := stackTask(t, dir, "002-child", "status: working", "base: agent/parent", "branch: agent/child", "base_sha: "+first)
	runIn(t, repo, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "more")
	runIn(t, repo, "git", "update-ref", "refs/remotes/origin/agent/parent", "HEAD")
	idx := (&Crew{Home: dir}).branches("p")

	r, err := idx.rebaseFor(child, parent, repo)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := r.push(), "crew force-push 002-child "+first; got != want {
		t.Errorf("push = %q; want %q", got, want)
	}
	runIn(t, repo, "git", "update-ref", "-d", "refs/remotes/origin/agent/child")
	if r, err = idx.rebaseFor(child, parent, repo); err != nil {
		t.Fatal(err)
	}
	if got, want := r.push(), "crew force-push 002-child"; got != want {
		t.Errorf("push for a branch origin doesn't have = %q; want %q", got, want)
	}
}

// Once a parent merges, a PR belongs on what the parent merged into. GitHub moves
// it there itself when it deletes the parent's branch, and a clone that fetched
// without pruning still has that branch: no retarget back to it.
func TestRetargetAfterAParentMerged(t *testing.T) {
	repo := stackRepo(t, "agent/parent", "agent/child")
	dir := t.TempDir()
	stackTask(t, dir, "001-parent", "status: merged", "base: main", "branch: agent/parent")
	child := stackTask(t, dir, "002-child", "status: pr-open", "base: agent/parent", "branch: agent/child",
		"pr: https://github.com/o/r/pull/2", "pr_state: open", "pr_base: main")
	idx := (&Crew{Home: dir}).branches("p")
	if got := idx.retargetReason(child, repo); got != "" {
		t.Errorf("a PR GitHub moved to main is told to go back: %q", got)
	}
	child.Set("pr_base", "agent/parent")
	if got := idx.retargetReason(child, repo); got != "PR targets agent/parent, not main" {
		t.Errorf("a PR still on the merged parent's branch: retargetReason = %q", got)
	}
}

// A retarget alone suits a branch that needs no rebase: for an unstacked task,
// one that starts on its base. One moved off an abandoned parent still holds
// that parent's commits.
func TestOnBase(t *testing.T) {
	repo := stackRepo(t, "agent/gone")
	runIn(t, repo, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "the parent's work")
	runIn(t, repo, "git", "update-ref", "refs/remotes/origin/agent/gone", "HEAD")
	gone := gitOut(t, repo, "rev-parse", "HEAD")
	start := gitOut(t, repo, "rev-parse", "refs/remotes/origin/main")
	dir := t.TempDir()
	idx := (&Crew{Home: dir}).branches("p")
	for _, c := range []struct {
		name, baseSHA string
		want          bool
	}{
		{"a branch that starts on its base", start, true},
		{"a branch that still holds an abandoned parent's commits", gone, false},
		{"a task with no base_sha", "", false},
	} {
		task := stackTask(t, dir, "001-a", "status: pr-open", "base: main", "base_sha: "+c.baseSHA)
		if got := idx.onBase(task, repo); got != c.want {
			t.Errorf("%s: onBase = %v, want %v", c.name, got, c.want)
		}
	}
}

// parentAndChild is a repo where agent/parent has two commits over main, and
// agent/child has one of its own over those. The parent has then merged into
// origin's main, squashed or with a merge commit.
type parentAndChild struct {
	gitRepo
	start    string // where the parent left main
	parent   string // the parent's last commit
	child    string // the child's own commit, on the parent
	squashed string // main with the parent squash-merged
	merged   string // main with the parent merged by a merge commit
}

func newParentAndChild(t *testing.T) parentAndChild {
	t.Helper()
	r := parentAndChild{gitRepo: gitRepo{t, stackRepo(t)}}
	r.start = r.git("rev-parse", "HEAD")
	r.git("checkout", "-q", "--detach")
	r.commit("parent's first", "parent1", "first\n")
	r.parent = r.commit("parent's second", "parent2", "second\n")
	r.git("update-ref", "refs/heads/agent/parent", r.parent)
	r.git("update-ref", "refs/remotes/origin/agent/parent", r.parent)
	r.child = r.commit("child's", "child", "child\n")
	r.git("checkout", "-q", r.start)
	r.squashed = r.commit("the parent, squashed", "parent1", "first\n", "parent2", "second\n")
	r.git("checkout", "-q", r.start)
	r.git("merge", "-q", "--no-ff", "-m", "Merge the parent", r.parent)
	r.merged = r.git("rev-parse", "HEAD")
	return r
}

// childOn is the child's own commit, made again on the commit onto.
func (r parentAndChild) childOn(onto string) string {
	r.t.Helper()
	r.git("checkout", "-q", onto)
	return r.commit("child's", "child", "child\n")
}

// A branch has been moved onto its base when it starts there and has left its
// old parent's commits, however the parent merged. Until then there's nothing
// to record, or a rebase would no longer know which commits to leave behind.
func TestRestackedOnto(t *testing.T) {
	r := newParentAndChild(t)
	r.git("checkout", "-q", r.child)
	r.git("merge", "-q", "-m", "Merge main", r.squashed)
	mainMergedIn := r.git("rev-parse", "HEAD")
	const unstacked, onParent = "main", "agent/parent"
	for _, c := range []struct {
		name                        string
		base, baseSHA, branch, main string
		parent                      Status
		want                        string
	}{
		{"unstacked, with no base_sha", unstacked, "", r.childOn(r.start), r.start, Merged, r.start},
		{"unstacked, and moved off base_sha", unstacked, r.parent, r.childOn(r.squashed), r.squashed, Merged, r.squashed},
		{"unstacked, and still holding base_sha", unstacked, r.parent, r.child, r.squashed, Merged, ""},
		{"on a parent that hasn't merged", onParent, r.parent, r.childOn(r.squashed), r.squashed, PROpen, ""},
		{"still on a squash-merged parent", onParent, r.parent, r.child, r.squashed, Merged, ""},
		{"moved onto a squash merge", onParent, r.parent, r.childOn(r.squashed), r.squashed, Merged, r.squashed},
		{"moved onto a squash merge, base_sha noted since", onParent, r.start, r.childOn(r.squashed), r.squashed, Merged, r.squashed},
		{"main merged in after a squash merge", onParent, r.parent, mainMergedIn, r.squashed, Merged, ""},
		{"still on a parent merged by a merge commit", onParent, r.parent, r.child, r.merged, Merged, ""},
		{"on a parent merged by a fast-forward", onParent, r.parent, r.child, r.parent, Merged, r.parent},
		{"moved onto a merge commit", onParent, r.parent, r.childOn(r.merged), r.merged, Merged, r.merged},
	} {
		t.Run(c.name, func(t *testing.T) {
			r.git("update-ref", "refs/heads/agent/child", c.branch)
			r.git("update-ref", "refs/remotes/origin/main", c.main)
			dir := t.TempDir()
			stackTask(t, dir, "001-parent", "status: "+string(c.parent), "base: main", "branch: agent/parent")
			child := stackTask(t, dir, "002-child", "status: working", "base: "+c.base, "branch: agent/child", "base_sha: "+c.baseSHA)
			if got := (&Crew{Home: dir}).branches("p").restackedOnto(child, r.repo); got != c.want {
				t.Errorf("restackedOnto = %q, want %q", got, c.want)
			}
		})
	}
}

// childMoved is a ledger where the child is based on base, and its commits start
// after its parent's. parent is that parent's status and base. agent/other is
// another task's branch, at the commit other on origin.
func (r parentAndChild) childMoved(parent Status, parentBase, base, other string, fields ...string) (Branches, Task) {
	r.t.Helper()
	r.git("update-ref", "refs/heads/agent/child", r.child)
	r.git("update-ref", "refs/remotes/origin/main", r.start)
	r.git("update-ref", "refs/remotes/origin/agent/other", other)
	dir := r.t.TempDir()
	stackTask(r.t, dir, "001-parent", "status: "+string(parent), "base: "+parentBase, "branch: agent/parent")
	stackTask(r.t, dir, "002-other", "status: pr-open", "base: main", "branch: agent/other")
	child := stackTask(r.t, dir, "003-child", append(fields, "status: pr-open", "base: "+base, "branch: agent/child", "base_sha: "+r.parent)...)
	return (&Crew{Home: dir}).branches("p"), child
}

// A PR can follow its task to a base where only the task's own commits would show.
func TestPRCanFollow(t *testing.T) {
	r := newParentAndChild(t)
	r.git("checkout", "-q", r.parent)
	parentAndMore := r.commit("another's, on the parent", "other", "other\n")
	for _, c := range []struct {
		name, base, other string
		want              bool
	}{
		{"to its parent", "agent/parent", r.start, true},
		{"to a branch that holds the old parent's commits", "agent/other", r.parent, true},
		{"to a branch the old parent's commits would show on", "agent/other", r.start, false},
		{"to a branch with commits the task's lacks", "agent/other", parentAndMore, false},
	} {
		idx, child := r.childMoved(PROpen, "main", c.base, c.other)
		if got := idx.prCanFollow(child, r.repo); got != c.want {
			t.Errorf("%s: prCanFollow = %v, want %v", c.name, got, c.want)
		}
	}
}

// A base holds a merged parent's work however the parent was merged, and
// whatever came after. A base from before the merge doesn't.
func TestHoldsParentsWork(t *testing.T) {
	r := newParentAndChild(t)
	r.git("checkout", "-q", r.squashed)
	movedOn := r.commit("main moves on", "main", "main\n")
	r.git("checkout", "-q", r.start)
	partly := r.commit("the parent's first alone", "parent1", "first\n")
	for _, c := range []struct {
		name, onto string
		want       bool
	}{
		{"before the merge", r.start, false},
		{"with part of the parent's work", partly, false},
		{"a squash merge", r.squashed, true},
		{"a merge commit", r.merged, true},
		{"moved on since a squash merge", movedOn, true},
	} {
		if got := (rebase{onto: c.onto, baseSHA: r.parent}).holdsParentsWork(r.repo); got != c.want {
			t.Errorf("%s: holdsParentsWork = %v, want %v", c.name, got, c.want)
		}
	}
}

// A first hand-over's automated review covers the branch when it read from the
// fork point the branch has on its base now, up to a commit the branch still
// holds. A branch with no fork point on origin's base can't be judged.
func TestStaleReview(t *testing.T) {
	g := gitRepo{t, stackRepo(t)}
	fork := g.git("rev-parse", "HEAD")
	g.git("checkout", "-q", "-b", "agent/t")
	reviewed := g.commit("own work", "own", "own work\n")
	g.commit("a nitpick fixed after the review", "own", "own work, tidied\n")
	g.git("checkout", "-q", "main")
	moved := g.commit("main moves on", "other", "other\n")
	dir := t.TempDir()
	for _, c := range []struct {
		name, base, fork, head string
		stale                  bool
	}{
		{"a review from the fork point, up to an earlier commit of the branch", "main", fork, reviewed, false},
		{"a review from another fork point", "main", moved, reviewed, true},
		{"a review up to a commit the branch no longer holds", "main", fork, moved, true},
		{"a base that isn't on origin", "gone", moved, reviewed, false},
	} {
		task := stackTask(t, dir, "001-t", "branch: agent/t", "base: "+c.base)
		if got := staleReview(task, AutomatedReview{Number: 1, From: c.fork, Fork: c.fork, Head: c.head}, g.repo); (got != "") != c.stale {
			t.Errorf("%s: staleReview = %q, want stale %v", c.name, got, c.stale)
		}
	}
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git(dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

// gitRepo drives a stackRepo the way a worker does, committing as a test user.
type gitRepo struct {
	t    *testing.T
	repo string
}

func (g gitRepo) git(args ...string) string {
	g.t.Helper()
	return gitOut(g.t, g.repo, append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
}

// commit writes the files named, each with its text, and commits them all.
func (g gitRepo) commit(msg string, files ...string) string {
	g.t.Helper()
	g.write(files...)
	g.git("commit", "-q", "--allow-empty", "-m", msg)
	return g.git("rev-parse", "HEAD")
}

// shortSHAOf is the short SHA of the branch's commit called subject.
func (g gitRepo) shortSHAOf(subject string) string {
	g.t.Helper()
	return shortSHA(g.git("log", "-1", "--format=%H", "--grep=^"+subject+"$"))
}

// amend writes the files named, each with its text, into the last commit.
func (g gitRepo) amend(files ...string) string {
	g.t.Helper()
	g.write(files...)
	g.git("commit", "-q", "--amend", "--no-edit")
	return g.git("rev-parse", "HEAD")
}

func (g gitRepo) write(files ...string) {
	g.t.Helper()
	for i := 0; i < len(files); i += 2 {
		if err := os.WriteFile(filepath.Join(g.repo, files[i]), []byte(files[i+1]), 0o644); err != nil {
			g.t.Fatal(err)
		}
		g.git("add", files[i])
	}
}

// merge merges rev into a new branch from the commit at. It resolves a conflict
// with resolve, git arguments, then commits whatever is in the work tree.
func (g gitRepo) merge(name, at, rev string, resolve ...string) string {
	g.t.Helper()
	g.git("checkout", "-q", "-b", name, at)
	if err := exec.Command("git", "-C", g.repo, "-c", "user.name=t", "-c", "user.email=t@t", "merge", "-q", "--no-edit", rev).Run(); err != nil {
		if len(resolve) == 0 {
			g.t.Fatalf("merging %s into %s: %v", rev, name, err)
		}
		g.git(resolve...)
		g.git("add", "-A")
		g.git("commit", "-q", "--no-edit")
	}
	return g.git("rev-parse", "HEAD")
}

// Evidence is current when the branch's own work, replayed onto where the branch
// starts now, gives exactly the branch's tree: a restack or a merge of the base
// that git made on its own keeps it, and nothing else does.
func TestUnchangedSince(t *testing.T) {
	g := gitRepo{t, stackRepo(t)}
	start := g.commit("start", "shared", "one\ntwo\nthree\nfour\n", "gone", "base's\n")
	g.git("checkout", "-q", "-b", "agent/t")
	first := g.commit("own work", "own", "own work\n", "shared", "one\ntwo\nTHREE\nfour\n")
	g.git("rm", "-q", "gone")
	evidence := g.commit("delete gone")
	g.git("checkout", "-q", "main")
	baseFile := g.commit("main adds a file", "base", "from main\n")
	nearby := g.commit("main changes a line near the branch's", "shared", "ONE\ntwo\nthree\nfour\n")
	modified := g.commit("main changes the file the branch deletes", "gone", "main's\n")
	sameLine := g.commit("main changes the branch's line", "shared", "ONE\ntwo\nthree!\nfour\n")
	g.git("update-ref", "refs/remotes/origin/main", "HEAD")

	clean := g.merge("clean", evidence, baseFile)
	g.merge("edited", evidence, baseFile)
	edited := g.amend("own", "edited in the merge\n")
	resolved := g.merge("resolved", evidence, sameLine, "checkout", "--ours", "shared")
	keptBase := g.merge("kept-base", evidence, modified, "checkout", "--theirs", "gone")
	g.git("checkout", "-q", "-b", "restacked", evidence)
	g.git("rebase", "-q", nearby)
	restacked := g.git("rev-parse", "HEAD")
	g.git("checkout", "-q", "-b", "whitespace", evidence)
	whitespace := g.amend("own", "own  work\n")
	g.git("checkout", "-q", "-b", "more", evidence)
	more := g.commit("more own work", "own", "more\n")

	task := stackTask(t, t.TempDir(), "001-t", "base: main", "branch: agent/t", "base_sha: "+start)
	then, err := workIn(task, g.repo, evidence)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, tip string
		want      bool
	}{
		{"the commit the evidence ran on", evidence, true},
		{"a merge of the base git made on its own", clean, true},
		{"a restack onto a base that changed a nearby line", restacked, true},
		{"a merge edited before it was committed", edited, false},
		{"a merge whose conflict was resolved", resolved, false},
		{"a merge that kept the base's copy of a file the branch deletes", keptBase, false},
		{"an amend that only changes whitespace", whitespace, false},
		{"a commit added since", more, false},
		{"a commit dropped since", first, false},
	} {
		w, err := workIn(task, g.repo, c.tip)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got, err := w.unchangedSince(g.repo, then); got != c.want || err != nil {
			t.Errorf("%s: unchangedSince = %v, %v; want %v", c.name, got, err, c.want)
		}
	}
	if _, err := workIn(task, g.repo, "0123abc"); err == nil || !strings.Contains(err.Error(), "0123abc isn't a commit in") {
		t.Errorf("a commit that isn't there: workIn error = %v", err)
	}
}

// A clone holds its own commits, and nothing holds one it lacks, not even itself.
func TestHolds(t *testing.T) {
	g := gitRepo{t, stackRepo(t)}
	first := g.git("rev-parse", "HEAD")
	second := g.commit("second")
	lacked := strings.Repeat("1", 40)
	for name, c := range map[string]struct {
		tip, commit string
		want        bool
	}{
		"an earlier commit":               {second, first, true},
		"a later commit":                  {first, second, false},
		"itself":                          {second, second, true},
		"a commit the clone lacks":        {second, lacked, false},
		"a tip the clone lacks":           {lacked, first, false},
		"a commit the clone lacks itself": {lacked, lacked, false},
		"a branch origin lacks":           {"", first, false},
	} {
		if got := holds(g.repo, c.tip, c.commit); got != c.want {
			t.Errorf("%s: holds = %v, want %v", name, got, c.want)
		}
	}
}

// Without a merge base, the work starts at the cut on record. Without that either,
// workIn says what's missing.
func TestWorkInWithoutAMergeBase(t *testing.T) {
	g := gitRepo{t, stackRepo(t, "agent/t")}
	cut := g.git("rev-parse", "HEAD")
	g.git("checkout", "-q", "--orphan", "unrelated")
	g.commit("another history")
	g.git("update-ref", "refs/remotes/origin/unrelated", "HEAD")
	lacked := strings.Repeat("1", 40)
	for name, c := range map[string]struct {
		base, baseSHA, commit string
		since, fails          string
	}{
		"a base that's gone, with a cut":      {base: "gone", baseSHA: cut, commit: "agent/t", since: cut},
		"another history, with a cut":         {base: "unrelated", baseSHA: cut, commit: "agent/t", since: cut},
		"a base that's gone":                  {base: "gone", commit: "agent/t", fails: "origin/gone is gone, and no base_sha says where agent/t starts"},
		"another history":                     {base: "unrelated", commit: "agent/t", fails: "agent/t has no merge base with origin/unrelated"},
		"a cut the clone lacks":               {base: "unrelated", baseSHA: lacked, commit: "agent/t", fails: "agent/t has no merge base with origin/unrelated"},
		"a commit and a base the clone lacks": {base: "gone", baseSHA: cut, commit: lacked, fails: lacked + " isn't a commit in " + g.repo},
	} {
		t.Run(name, func(t *testing.T) {
			task := stackTask(t, t.TempDir(), "001-t", "base: "+c.base, "branch: agent/t", "base_sha: "+c.baseSHA)
			var said string
			work, err := workIn(task, g.repo, c.commit)
			if err != nil {
				said = err.Error()
			}
			if work.since != c.since || said != c.fails {
				t.Errorf("workIn starts at %q, and fails with %q; want %q and %q", work.since, said, c.since, c.fails)
			}
		})
	}
}

// Where the work conflicts with what it's replayed onto, the tree has each side and what
// both started from.
func TestReplayOnto(t *testing.T) {
	g := gitRepo{t, stackRepo(t)}
	start := g.commit("start", "shared", "started\n")
	g.git("checkout", "-q", "-b", "agent/t")
	tip := g.commit("own work", "shared", "the task's\n", "own", "own work\n")
	g.git("checkout", "-q", "main")
	apart := g.commit("main adds a file", "base", "from main\n")
	sameLine := g.commit("main changes the branch's line", "shared", "the base's\n")
	for name, c := range map[string]struct {
		onto, shared string // shared is the file both sides may change
		conflicted   bool
		said         string
	}{
		"apart from the work": {onto: apart, shared: "the task's"},
		"in the work's way": {onto: sameLine, conflicted: true,
			shared: "<<<<<<< " + sameLine + "\nthe base's\n||||||| " + start + "\nstarted\n=======\nthe task's\n>>>>>>> " + tip,
			said:   "shared\n\nAuto-merging shared\nCONFLICT (content): Merge conflict in shared"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := branchWork{since: start, tip: tip}.replayOnto(g.repo, c.onto)
			if err != nil {
				t.Fatal(err)
			}
			if got.conflicted != c.conflicted || got.said != c.said {
				t.Errorf("conflicted: %t, and git said %q; want %t and %q", got.conflicted, got.said, c.conflicted, c.said)
			}
			if shared := g.git("show", got.tree+":shared"); shared != c.shared {
				t.Errorf("the file both changed holds\n%s\nwant\n%s", shared, c.shared)
			}
			if own := g.git("show", got.tree+":own"); own != "own work" {
				t.Errorf("the task's own file holds %q", own)
			}
		})
	}
}

// A parent rebased with changes of its own leaves the child's evidence on its
// old cut. noteBaseSHA keeps that cut, so the evidence still checks out once
// the child is restacked.
func TestEvidenceFromBeforeAParentWasRebased(t *testing.T) {
	g := gitRepo{t, stackRepo(t)}
	g.git("checkout", "-q", "-b", "agent/parent")
	oldParent := g.commit("parent's work", "parent", "first draft\n")
	g.git("update-ref", "refs/remotes/origin/agent/parent", "HEAD")
	g.git("checkout", "-q", "-b", "agent/child")
	evidence := g.commit("child's work", "child", "child\n")
	dir := t.TempDir()
	parent := stackTask(t, dir, "001-parent", "base: main", "branch: agent/parent")
	child := stackTask(t, dir, "002-child", "base: agent/parent", "branch: agent/child", "base_sha: "+oldParent)

	// Review changes the parent's work, and the parent is rebased onto a newer main.
	g.git("checkout", "-q", "main")
	g.commit("main moves", "base", "from main\n")
	g.git("update-ref", "refs/remotes/origin/main", "HEAD")
	g.git("checkout", "-q", "-b", "rebased-parent")
	newParent := g.commit("parent's work", "parent", "reviewed\n")
	g.git("update-ref", "refs/remotes/origin/agent/parent", "HEAD")
	g.git("checkout", "-q", "agent/child")
	g.git("rebase", "-q", "--onto", newParent, oldParent)

	if moved, err := noteBaseSHA(child, parent, g.repo); !moved || err != nil {
		t.Fatalf("noteBaseSHA = %v, %v; want it to move base_sha after the restack", moved, err)
	}
	if got := child.Get("earlier_base_shas"); got != oldParent {
		t.Fatalf("earlier_base_shas = %q, want the cut it moved from, %s", got, oldParent)
	}
	then, err := workIn(child, g.repo, evidence)
	if err != nil {
		t.Fatal(err)
	}
	if then.since != oldParent {
		t.Errorf("the evidence's work starts at %s, want the old cut %s", then.since, oldParent)
	}
	now, err := workIn(child, g.repo, "refs/heads/agent/child")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := now.unchangedSince(g.repo, then); !got || err != nil {
		t.Errorf("a restack onto a reworked parent: unchangedSince = %v, %v; want true", got, err)
	}
}

// moveBaseSHA records the commit it's given, with the cut it moves from at the
// front of the earlier ones.
func TestMoveBaseSHARecordsTheCommitAndKeepsTheOldCut(t *testing.T) {
	dir := t.TempDir()
	task := stackTask(t, dir, "002-child", "base: agent/parent", "base_sha: aaa", "earlier_base_shas: bbb")

	if err := moveBaseSHA(task, "ccc"); err != nil {
		t.Fatal(err)
	}

	if got := task.Get("base_sha"); got != "ccc" {
		t.Errorf("base_sha = %q, want the commit moved to, ccc", got)
	}
	if got := task.Get("earlier_base_shas"); got != "aaa bbb" {
		t.Errorf("earlier_base_shas = %q, want the old cut in front, %q", got, "aaa bbb")
	}
}

// A write that fails reports the failure and leaves both keys as they were.
func TestMoveBaseSHAFailsWhenItCantWriteAndChangesNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes wherever it likes")
	}
	task := stackTask(t, t.TempDir(), "002-child", "base: agent/parent", "base_sha: aaa", "earlier_base_shas: bbb")
	tasks := filepath.Dir(task.Path)
	if err := os.Chmod(tasks, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(tasks, 0o755) })

	if err := moveBaseSHA(task, "ccc"); err == nil {
		t.Error("moveBaseSHA reported success though the write failed")
	}
	if got := task.Get("base_sha"); got != "aaa" {
		t.Errorf("base_sha = %q, want it left at aaa", got)
	}
	if got := task.Get("earlier_base_shas"); got != "bbb" {
		t.Errorf("earlier_base_shas = %q, want it left at bbb", got)
	}
}
