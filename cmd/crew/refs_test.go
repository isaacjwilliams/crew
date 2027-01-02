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
	"syscall"
	"testing"
	"time"
)

// Other processes work in a task's worktree and clone while crew runs: the agent, the
// user, other crew commands. Whatever they have just done there, crew's next read of the
// branch, of origin's copy of it and of what's checked out is what a git started then
// says. The changes are made in order, each on top of the ones before it.
func TestCrewReadsABranchAsANewGitDoes(t *testing.T) {
	at := t.TempDir()
	clone := gitRepo{t, filepath.Join(at, "clone")}
	wt := gitRepo{t, filepath.Join(at, "wt")}
	try := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	makeClone := func(files string) {
		try(os.Mkdir(clone.repo, 0o755))
		clone.git("init", "-q", "-b", "main", "--ref-format="+files)
		clone.commit("init")
		clone.git("worktree", "add", "-q", "-b", testBranch, wt.repo)
	}
	removeClone := func() {
		for _, dir := range []string{clone.repo, wt.repo} {
			try(os.RemoveAll(dir))
		}
	}
	// gitFile is a file of the clone's own .git folder, which the worktree shares.
	gitFile := func(name string) string { return filepath.Join(clone.repo, ".git", filepath.FromSlash(name)) }
	writeTo := func(name, text string) {
		t.Helper()
		try(os.WriteFile(gitFile(name), []byte(text), 0o644))
	}
	// fromFiles checks that crew reads from the files alone before a change that should send
	// it back to git. If it asks git anyway, the change shows nothing.
	fromFiles := func() {
		t.Helper()
		for _, repo := range []string{clone.repo, wt.repo} {
			files, err := refFilesOf(repo)
			if last, ok := trustedFiles.Load(repo); !ok || err != nil || last != files {
				t.Errorf("crew asks git about %s, which has nothing wrong: %v", filepath.Base(repo), err)
			}
		}
	}
	const ours, origins = "refs/heads/" + testBranch, "refs/remotes/origin/" + testBranch
	users, machines := useConfigsIn(t, at)
	included := filepath.Join(at, "included")
	makeClone("files")
	first := clone.git("rev-parse", "HEAD")
	config, err := os.ReadFile(gitFile("config"))
	try(err)
	wtsFolder := wt.git("rev-parse", "--absolute-git-dir")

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
			try(os.Remove(gitFile("HEAD")))
			try(os.Symlink("refs/heads/main", gitFile("HEAD")))
		}},
		{"a config git can't read", func() { writeTo("config", "[core\n") }},
		{"a config it can read again", func() { writeTo("config", string(config)) }},
		{"a clone with no objects", func() { try(os.Rename(gitFile("objects"), gitFile("moved"))) }},
		{"its objects again", func() { try(os.Rename(gitFile("moved"), gitFile("objects"))) }},
		{"the clone gone", removeClone},
		{"another clone in its place", func() {
			makeClone("files")
			wt.commit("another's")
		}},
		{"origin's copy there", func() { clone.git("update-ref", origins, ours) }},
		// git refuses each of these repos, whose refs crew could still read.
		{"its objects closed to crew", func() { try(os.Chmod(gitFile("objects"), 0)) }},
		{"its objects open again", func() { try(os.Chmod(gitFile("objects"), 0o755)) }},
		{"junk in packed-refs, with no ref packed", func() { writeTo("packed-refs", "junk\n") }},
		{"the refs packed there", func() {
			try(os.Remove(gitFile("packed-refs")))
			clone.git("pack-refs", "--all")
		}},
		{"packed-refs cut short", func() {
			packed, err := os.ReadFile(gitFile("packed-refs"))
			try(err)
			writeTo("packed-refs", strings.TrimSuffix(string(packed), "\n"))
		}},
		{"packed-refs whole again", func() {
			packed, err := os.ReadFile(gitFile("packed-refs"))
			try(err)
			writeTo("packed-refs", string(packed)+"\n")
		}},
		{"a worktree's .git without the word git wants first", func() {
			try(os.WriteFile(filepath.Join(wt.repo, ".git"), []byte(wtsFolder+"\n"), 0o644))
		}},
		{"the worktree's .git put right", func() {
			try(os.WriteFile(filepath.Join(wt.repo, ".git"), []byte("gitdir: "+wtsFolder+"\n"), 0o644))
		}},
		{"no folder for the refs", func() { try(os.Rename(gitFile("refs"), gitFile("moved"))) }},
		{"the folder again", func() { try(os.Rename(gitFile("moved"), gitFile("refs"))) }},
		// git leaves out the refs in a folder it can't list.
		{"a folder of refs that can't be listed", func() {
			clone.git("update-ref", origins, "refs/heads/main") // out of packed-refs, into the folder
			try(os.Chmod(gitFile("refs/remotes"), 0o100))
		}},
		{"the folder open again", func() { try(os.Chmod(gitFile("refs/remotes"), 0o755)) }},
		{"a config that includes another file", func() { clone.git("config", "include.path", included) }},
		{"junk in the file it includes", func() { try(os.WriteFile(included, []byte("[core\n"), 0o644)) }},
		{"the file it includes put right", func() { try(os.WriteFile(included, nil, 0o644)) }},
		{"an include over two lines", func() {
			name, file := filepath.Split(included)
			writeTo("config", string(config)+"[Include]\n\tpath = "+name+"\\\n"+file+"\n")
		}},
		{"junk in the file it includes", func() { try(os.WriteFile(included, []byte("[core\n"), 0o644)) }},
		{"an include from the environment alone", func() {
			writeTo("config", string(config))
			try(os.WriteFile(included, nil, 0o644))
			t.Setenv("GIT_CONFIG_KEY_3", "include.path") // after TestMain's three
			t.Setenv("GIT_CONFIG_VALUE_3", included)
			t.Setenv("GIT_CONFIG_COUNT", "4")
		}},
		{"junk in the file that one includes", func() { try(os.WriteFile(included, []byte("[core\n"), 0o644)) }},
		{"no include", func() {
			t.Setenv("GIT_CONFIG_COUNT", "3")
			t.Setenv("GIT_CONFIG_KEY_3", "")
		}},
		{"junk in the user's own config", func() {
			fromFiles()
			try(os.WriteFile(users, []byte("[core\n"), 0o644))
		}},
		{"the user's own config put right", func() { try(os.Remove(users)) }},
		{"junk in the machine's config", func() {
			fromFiles()
			try(os.WriteFile(machines, []byte("[core\n"), 0o644))
		}},
		{"the machine's config put right", func() { try(os.Remove(machines)) }},
		{"a clone that keeps its refs another way", func() {
			fromFiles()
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
			try(os.CopyFS(elsewhere, os.DirFS(gitFile(""))))
			clone.git("config", "core.repositoryFormatVersion", "1")
			clone.git("config", "extensions.refStorage", "files://"+elsewhere)
		}},
		{"the branch moved in that folder", func() {
			try(os.WriteFile(filepath.Join(elsewhere, filepath.FromSlash(ours)), []byte(more+"\n"), 0o644))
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

// useConfigsIn has git read the files called users and machines in dir as the user's
// config and the machine's during the test, in place of those of whoever runs it. Neither
// is there until the test writes it.
func useConfigsIn(t *testing.T, dir string) (users, machines string) {
	users, machines = filepath.Join(dir, "users"), filepath.Join(dir, "machines")
	t.Setenv("GIT_CONFIG_GLOBAL", users)
	t.Setenv("GIT_CONFIG_SYSTEM", machines)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "0") // tests/lib.sh sets it
	was := machinesConfig
	t.Cleanup(func() { machinesConfig = was })
	machinesConfig = sync.OnceValues(askForMachinesConfig)
	machinesConfig() // here, as in TestMain, so it's in no test's count of its gits
	return users, machines
}

// Another process may pack a branch between crew's two reads, which takes away the
// branch's own file. crew still gives where the branch is, and not where packed-refs had it.
func TestABranchPackedBetweenTheReads(t *testing.T) {
	g := gitRepo{t, stackRepo(t)}
	g.git("pack-refs", "--all")
	moved := g.commit("more")
	files, ownFile := refFiles{common: filepath.Join(g.repo, ".git")}, filepath.Join(g.repo, ".git", "refs", "heads", "main")
	pack := sync.OnceFunc(func() {
		g.git("pack-refs", "--all")
		if exists(ownFile) {
			t.Error("git left the branch its own file")
		}
	})
	// Whichever read comes first, the branch is packed right after it.
	at, err := ownOrPacked(
		func() (string, error) { defer pack(); return textOf(ownFile) },
		func() (string, error) { defer pack(); return files.packedAt("refs/heads/main") })
	if at != moved || err != nil {
		t.Errorf("crew reads main at %q, %v, want %s", at, err, moved)
	}
}

// packed-refs is read only when it's whole: a header, then a line for each ref in the order
// of their names, and after an annotated tag's one with the commit it's of.
func TestPackedAt(t *testing.T) {
	g := gitRepo{t, stackRepo(t)}
	g.git("tag", "-a", "-m", "A tag", "v1")
	g.git("pack-refs", "--all")
	files, main := refFiles{common: filepath.Join(g.repo, ".git")}, g.git("rev-parse", "main")
	name := filepath.Join(files.common, "packed-refs")
	asGitWrites, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	whole, tagged := string(asGitWrites), "^"+main+"\n"
	if !strings.Contains(whole, tagged) {
		t.Fatalf("git packed no tag's commit: %s", whole)
	}
	header, refs, _ := strings.Cut(whole, "\n")
	first, others, _ := strings.Cut(refs, "\n")
	for what, c := range map[string]struct {
		text    string
		damaged bool
	}{
		"as git writes it":         {whole, false},
		"no header":                {refs, false},
		"a header cut short":       {header[:len(header)/2], true},
		"a header with no end":     {header, true},
		"a header with no space":   {"# pack-refs with:\n" + refs, true},
		"refs out of order":        {header + "\n" + others + first + "\n", true},
		"its last line cut short":  {strings.TrimSuffix(whole, "\n"), true},
		"junk after the refs":      {whole + "junk\n", true},
		"an empty line":            {whole + "\n", true},
		"a second header":          {whole + header + "\n", true},
		"a short SHA":              {whole + main[1:] + " refs/tags/v2\n", true},
		"a SHA with no ref":        {whole + main + "\n", true},
		"a name outside refs":      {whole + main + " tags/v2\n", true},
		"a name with a part empty": {whole + main + " refs/tags//v2\n", true},
		"a zero byte in a name":    {whole + main + " refs/tags/v2\x00\n", true},
		"a tag's commit alone":     {tagged + refs, true},
		"a tag's commit twice":     {whole + tagged + tagged, true},
	} {
		if err := os.WriteFile(name, []byte(c.text), 0o644); err != nil {
			t.Fatal(err)
		}
		at, err := files.packedAt("refs/heads/main")
		if c.damaged && err == nil || !c.damaged && (at != main || err != nil) {
			t.Errorf("%s: crew reads main at %q, %v, want %s, or an error if it's damaged", what, at, err, main)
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
// and never a commit older than the branch was at when the read began. Chance decides what
// overlaps here: TestABranchPackedBetweenTheReads owns the order that reads of one branch need.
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

// crew reads the machine's config, the user's and the repo's own. A setting that names
// another file, as a merge tool's path does, is only a setting. It reads none of them when
// it can't tell where the machine's is.
func TestConfigOf(t *testing.T) {
	at := t.TempDir()
	users, machines := useConfigsIn(t, at)
	program, own := filepath.Join(at, "vim"), filepath.Join(at, "config")
	for name, text := range map[string]string{
		machines: "the machine's",
		users:    "the user's",
		own:      "[mergetool \"vim\"]\n\tpath = " + program,
		program:  "the program",
	} {
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	config, err := configOf(own)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"the machine's", "the user's", "path = " + program} {
		if !strings.Contains(config, text) {
			t.Errorf("the config lacks %q: %s", text, config)
		}
	}
	if strings.Contains(config, "the program") {
		t.Errorf("the config has what the merge tool's file holds: %s", config)
	}
	machinesConfig = func() (string, error) { return "", errors.New("git is too old to say") }
	if config, err := configOf(own); config != "" || err == nil {
		t.Errorf("with the machine's config unknown, the config is %q, %v, want an error", config, err)
	}
}

// A pipe in place of any file crew reads doesn't keep crew waiting: crew leaves it to git,
// which has a time limit.
func TestAPipeInPlaceOfAFileGitKeeps(t *testing.T) {
	for _, file := range []string{".git", ".git/commondir", ".git/HEAD", ".git/refs/heads/main", ".git/packed-refs", ".git/config", "users", "machines"} {
		t.Run(file, func(t *testing.T) {
			repo := stackRepo(t)
			useConfigsIn(t, repo)
			read := func() error {
				files, err := refFilesOf(repo)
				if err == nil {
					_, err = files.commitAt("refs/heads/main")
				}
				return err
			}
			if err := read(); err != nil {
				t.Fatal(err)
			}
			pipe := filepath.Join(repo, filepath.FromSlash(file))
			if err := os.RemoveAll(pipe); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(pipe, 0o600); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- read() }()
			select {
			case err := <-done:
				if err == nil {
					t.Error("crew took the pipe for the file")
				}
			case <-time.After(10 * time.Second):
				t.Error("crew still waits for the pipe after 10 seconds")
			}
		})
	}
}
