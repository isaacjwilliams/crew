package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// Other processes work in a task's worktree and clone while crew runs: the agent, the
// user, other crew commands. Whatever they have just done there, crew's next read of the
// branch, of origin's copy of it and of what's checked out is what a git started then
// says. The changes are made in order, each on top of the ones before it.
func TestCrewReadsABranchAsANewGitDoes(t *testing.T) {
	at := t.TempDir()
	clone := gitRepo{t, filepath.Join(at, "clone")}
	wt := gitRepo{t, filepath.Join(at, "wt")}
	makeClone := func(files string) {
		if err := os.Mkdir(clone.repo, 0o755); err != nil {
			t.Fatal(err)
		}
		clone.git("init", "-q", "-b", "main", "--ref-format="+files)
		clone.commit("init")
		clone.git("worktree", "add", "-q", "-b", testBranch, wt.repo)
	}
	removeClone := func() {
		for _, dir := range []string{clone.repo, wt.repo} {
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
		}
	}
	// gitFile is a file of the clone's own .git folder, which the worktree shares.
	gitFile := func(name string) string { return filepath.Join(clone.repo, ".git", filepath.FromSlash(name)) }
	writeTo := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(gitFile(name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const ours, origins = "refs/heads/" + testBranch, "refs/remotes/origin/" + testBranch
	makeClone("files")
	first := clone.git("rev-parse", "HEAD")
	config, err := os.ReadFile(gitFile("config"))
	if err != nil {
		t.Fatal(err)
	}

	elsewhere, more := filepath.Join(at, "elsewhere"), "" // for the clone that keeps its refs in another folder
	for _, c := range []struct {
		change string
		make   func()
	}{
		{"nothing yet", func() {}},
		{"a commit in the worktree", func() { wt.commit("work") }},
		{"a push", func() { clone.git("update-ref", origins, ours) }},
		{"the refs packed", func() { clone.git("pack-refs", "--all") }},
		{"a commit once they're packed", func() { wt.commit("more") }},
		{"origin's moved once it's packed", func() { clone.git("update-ref", origins, first) }},
		{"the refs packed again", func() { clone.git("pack-refs", "--all") }},
		{"origin's gone", func() { clone.git("update-ref", "-d", origins) }},
		{"another branch checked out", func() { wt.git("checkout", "-q", "-b", "other") }},
		{"the branch gone", func() { clone.git("branch", "-q", "-D", testBranch) }},
		{"another branch named under it", func() { clone.git("branch", testBranch+"/more", first) }},
		{"the branch made again", func() {
			clone.git("branch", "-q", "-D", testBranch+"/more")
			wt.git("checkout", "-q", "-b", testBranch)
		}},
		{"no branch checked out", func() { wt.git("checkout", "-q", "--detach") }},
		{"a branch with no commit yet", func() { wt.git("symbolic-ref", "HEAD", "refs/heads/unborn") }},
		{"a branch that stands for another", func() {
			wt.git("checkout", "-q", testBranch)
			clone.git("symbolic-ref", "refs/heads/alias", ours)
			wt.git("symbolic-ref", "HEAD", "refs/heads/alias")
			clone.git("symbolic-ref", origins, "refs/heads/main")
		}},
		{"a ref git can't read", func() { writeTo(ours, "junk\n") }},
		{"an empty ref", func() { writeTo(ours, "") }},
		{"refs of zeros", func() {
			writeTo(ours, strings.Repeat("0", 40)+"\n")
			writeTo(origins, strings.Repeat("0", 40)+"\n")
		}},
		{"a commit the clone lacks", func() { writeTo(ours, strings.Repeat("1", 40)+"\n") }},
		{"a HEAD git can't read", func() {
			writeTo(ours, first+"\n")
			writeTo("HEAD", "junk\n")
		}},
		{"a HEAD it can read again", func() { writeTo("HEAD", "ref: refs/heads/main\n") }},
		{"a HEAD on a branch git allows no such name", func() { writeTo("HEAD", "ref: refs/heads/a..b\n") }},
		{"a HEAD that's a link to a branch", func() {
			writeTo("refs/heads/main", first+"\n") // out of packed-refs, for the link to lead there
			if err := errors.Join(os.Remove(gitFile("HEAD")), os.Symlink("refs/heads/main", gitFile("HEAD"))); err != nil {
				t.Fatal(err)
			}
		}},
		{"a config git can't read", func() { writeTo("config", "[core\n") }},
		{"a config it can read again", func() { writeTo("config", string(config)) }},
		{"a clone with no objects", func() {
			if err := os.Rename(gitFile("objects"), gitFile("moved")); err != nil {
				t.Fatal(err)
			}
		}},
		{"its objects again", func() {
			if err := os.Rename(gitFile("moved"), gitFile("objects")); err != nil {
				t.Fatal(err)
			}
		}},
		{"the clone gone", removeClone},
		{"another clone in its place", func() {
			makeClone("files")
			wt.commit("another's")
		}},
		{"a clone that keeps its refs another way", func() {
			removeClone()
			makeClone("reftable")
			wt.commit("another's")
		}},
		{"a commit there", func() { wt.commit("more") }},
		// git's files for the refs stay where they were, as they were.
		{"a clone that keeps its refs in another folder", func() {
			removeClone()
			makeClone("files")
			more = clone.commit("more")
			if err := os.CopyFS(elsewhere, os.DirFS(gitFile(""))); err != nil {
				t.Fatal(err)
			}
			clone.git("config", "core.repositoryFormatVersion", "1")
			clone.git("config", "extensions.refStorage", "files://"+elsewhere)
		}},
		{"the branch moved in that folder", func() {
			if err := os.WriteFile(filepath.Join(elsewhere, filepath.FromSlash(ours)), []byte(more+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		c.make()
		for _, repo := range []string{clone.repo, wt.repo} {
			if got, want := whereCrewReads(t, repo), whereGitSays(repo); got != want {
				t.Errorf("after %s, crew reads in %s:\n%s\nwant what git says:\n%s", c.change, filepath.Base(repo), got, want)
			}
		}
	}
}

// whereCrewReads is what crew reads in repo of testBranch, of origin's copy of it and of
// the branch checked out. Each is read twice, since crew may take a repo it has read
// before another way.
func whereCrewReads(t *testing.T, repo string) string {
	t.Helper()
	task := stackTask(t, t.TempDir(), testTask, "branch: "+testBranch, "worktree: "+repo)
	read := func() string {
		head, headErr := branchHead(task)
		here, there, tipsErr := tips(repo, testBranch)
		on, onErr := checkedOut(repo)
		return fmt.Sprintf("head %q, %v\ntips %q, %q, %v\non %q, %v", head, headErr, here, there, tipsErr, on, onErr)
	}
	before := read()
	if again := read(); again != before {
		t.Errorf("crew reads in %s:\n%s\nand then, with nothing changed:\n%s", filepath.Base(repo), before, again)
	}
	return before
}

// whereGitSays is what whereCrewReads should give, from a new git for each.
func whereGitSays(repo string) string {
	ask := func(args ...string) (string, error) {
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).Output()
		return strings.TrimSpace(string(out)), err
	}
	head, headErr := ask("rev-parse", "--verify", "refs/heads/"+testBranch)
	there, _ := ask("for-each-ref", "--format=%(objectname)", "refs/remotes/origin/"+testBranch)
	// What crew says of a branch it can't find, or of one for-each-ref leaves out.
	tips := fmt.Sprintf("%q, %q, <nil>", head, there)
	if headErr != nil {
		tips = fmt.Sprintf(`"", "", crew can't find the branch %s here: %v`, testBranch, headErr)
	}
	on, onErr := ask("symbolic-ref", "--quiet", "HEAD")
	if onErr != nil && onErr.Error() == "exit status 1" { // a detached HEAD
		onErr = nil
	}
	return fmt.Sprintf("head %q, %v\ntips %s\non %q, %v", head, headErr, tips, strings.TrimPrefix(on, "refs/heads/"), onErr)
}

// A task's branch is read only in its own worktree: with none, git would read whatever
// repo crew runs in.
func TestBranchHeadOfATaskWithNoWorktree(t *testing.T) {
	task := stackTask(t, t.TempDir(), testTask, "branch: "+testBranch, "worktree:")
	if head, err := branchHead(task); head != "" || fmt.Sprint(err) != testTask+" has no worktree" {
		t.Errorf("branchHead = %q, %v", head, err)
	}
}

// One crew process reads many branches at once, as crew status does, while others commit
// to them and pack them. Each read gives the branch asked about, in the repo asked about,
// and never a commit older than the branch was at when the read began.
func TestReadsOfBranchesThatMove(t *testing.T) {
	const moves = 12
	var work sync.WaitGroup
	for range 3 {
		g := gitRepo{t, stackRepo(t)}
		// Each branch goes through commits of its own, all made before the first read.
		branches := map[string][]string{"a": nil, "b": nil}
		for name := range branches {
			for range moves {
				branches[name] = append(branches[name], g.commit(name))
			}
			g.git("update-ref", "refs/heads/"+name, branches[name][0])
		}
		for name, commits := range branches {
			var reached atomic.Int64 // which of them the branch is at, or past
			work.Go(func() {
				for i, commit := range commits {
					if i%4 == 3 {
						gitOK(g.repo, "pack-refs", "--all") // it gives up when the other branch's has the lock
					}
					if err := exec.Command("git", "-C", g.repo, "update-ref", "refs/heads/"+name, commit).Run(); err != nil {
						t.Errorf("moving %s: %v", name, err)
					}
					reached.Store(int64(i))
				}
			})
			for range 2 {
				work.Go(func() {
					for before := int64(0); before < moves-1; {
						before = reached.Load()
						here, _, err := tips(g.repo, name)
						if !slices.Contains(commits[before:], here) {
							t.Errorf("crew read %s at %s (%v), when it had reached %s", name, cmp.Or(here, "nothing"), err, commits[before])
							return
						}
					}
				})
			}
		}
	}
	work.Wait()
}
