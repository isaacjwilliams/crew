package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// homeOrigin gives the test's home an origin of its own, and pushes the home there.
func (f testCrew) homeOrigin(t *testing.T) (origin string) {
	t.Helper()
	origin = t.TempDir()
	runIn(t, origin, "git", "init", "-q", "--bare")
	home := gitRepo{t, f.Home}
	home.git("remote", "add", "origin", origin)
	home.git("push", "-q", "-u", "origin", "HEAD")
	return origin
}

// ledgerOrigin gives the test's home an origin with a commit the home lacks,
// pushed from another clone, and the home a commit origin lacks.
func (f testCrew) ledgerOrigin(t *testing.T) {
	t.Helper()
	origin, home := f.homeOrigin(t), gitRepo{t, f.Home}
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	runIn(t, t.TempDir(), "git", "clone", "-q", origin, elsewhere)
	other := gitRepo{t, elsewhere}
	if err := os.WriteFile(filepath.Join(elsewhere, "from-elsewhere"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	other.git("add", "from-elsewhere")
	other.git("commit", "-qm", "from elsewhere")
	other.git("push", "-q", "origin", "HEAD")
	if err := os.WriteFile(filepath.Join(f.Home, "from-here"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	home.git("add", "from-here")
	home.git("commit", "-qm", "from here")
}

// uncommittable is what keeps the ledger from being committed, by name: what
// breaks the home so, and the reason, in git's words or crew's, that a caller
// which can't go on without the commit gets.
var uncommittable = map[string]struct {
	breaks func(t *testing.T, f testCrew)
	why    string
}{
	"git refuses the commit": {
		breaks: func(t *testing.T, f testCrew) {
			gitHook(t, f.Home, "pre-commit", "echo 'no commits today' >&2; exit 1")
		},
		why: "git commit: exit status 1: no commits today",
	},
	"git can't stage the ledger": {
		breaks: func(t *testing.T, f testCrew) { writeFile(t, f.Crew, "", ".git", "index.lock") },
		why:    "index.lock': File exists.",
	},
	"the home is inside another repo": {
		breaks: func(t *testing.T, f testCrew) {
			if err := os.RemoveAll(filepath.Join(f.Home, ".git")); err != nil {
				t.Fatal(err)
			}
			runIn(t, filepath.Dir(f.Home), "git", "init", "-q")
		},
		why: "isn't its own git repo: git takes it as part of ",
	},
	"git can't read the home's repo": {
		breaks: func(t *testing.T, f testCrew) { writeFile(t, f.Crew, "[broken\n", ".git", "config") },
		why:    "isn't a git repo that git can read: fatal: bad config line 1 in file ",
	},
}

// uncommittableHome is a home with a change to its ledger that breaks keeps
// from being committed.
func uncommittableHome(t *testing.T, breaks func(*testing.T, testCrew)) testCrew {
	t.Helper()
	f := newTestCrew(t, "git")
	f.inProcess = true
	writeFile(t, f.Crew, "changed\n", "projects", "p", "memory.md")
	breaks(t, f)
	return f
}

func TestCommitWarnsWhenTheLedgerIsntCommitted(t *testing.T) {
	for name, want := range map[string]string{
		"git refuses the commit":          "ledger commit failed (continuing)",
		"the home is inside another repo": "HOME is not its own git repo; not committing",
	} {
		t.Run(name, func(t *testing.T) {
			f := uncommittableHome(t, uncommittable[name].breaks)
			f.commit("change the memory")
			if want := []string{strings.Replace(want, "HOME", f.Home, 1)}; !slices.Equal(f.warnings, want) {
				t.Errorf("warned %q, want %q", f.warnings, want)
			}
		})
	}
}

func TestCommitLedgerSaysWhyTheLedgerIsntCommitted(t *testing.T) {
	for name, c := range uncommittable {
		t.Run(name, func(t *testing.T) {
			f := uncommittableHome(t, c.breaks)
			if err := f.commitLedger("change the memory"); err == nil || !strings.Contains(err.Error(), c.why) {
				t.Errorf("commitLedger = %v, want it to say %q", err, c.why)
			}
			if len(f.warnings) > 0 {
				t.Errorf("commitLedger warned %q, which is its caller's to say", f.warnings)
			}
		})
	}
}

func TestCommitLedgerLeavesNothingStagedWhenGitRefusesTheCommit(t *testing.T) {
	f := uncommittableHome(t, uncommittable["git refuses the commit"].breaks)
	if err := f.commitLedger("change the memory"); err == nil {
		t.Fatal("commitLedger committed, despite the hook")
	}
	if staged, err := git(f.Home, "diff", "--cached", "--name-only"); staged != "" || err != nil {
		t.Errorf("commitLedger left %q staged, %v, want nothing", staged, err)
	}
}

// A home with no repo of its own may sit inside another one, whose hooks and filters
// aren't crew's to run: a hanging one would keep every other crew command from the ledger.
func TestCommitLedgerRunsNothingOfARepoTheHomeIsInside(t *testing.T) {
	for name, place := range map[string]func(t *testing.T, outer string) (home string){
		"directly": func(t *testing.T, outer string) string { return filepath.Join(outer, "home") },
		"through a symlink": func(t *testing.T, outer string) string {
			link := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(filepath.Join(outer, "home"), link); err != nil {
				t.Fatal(err)
			}
			return link
		},
		"with a colon in its path": func(t *testing.T, outer string) string { return filepath.Join(outer, "a:b", "home") },
	} {
		t.Run(name, func(t *testing.T) {
			outer, ran := t.TempDir(), filepath.Join(t.TempDir(), "ran")
			repo := gitRepo{t, outer}
			repo.git("init", "-q")
			memories := []string{
				filepath.Join(outer, "home", "projects", "memory.md"),
				filepath.Join(outer, "a:b", "home", "projects", "memory.md"),
			}
			writeMemories := func(text string) {
				for _, memory := range memories {
					if err := os.MkdirAll(filepath.Dir(memory), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(memory, []byte(text), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			writeMemories("one\n")
			repo.git("add", ".")
			repo.git("commit", "-qm", "one")
			writeMemories("two\n") // as long as before, so git has to filter it to compare
			if err := os.WriteFile(filepath.Join(outer, ".git", "info", "attributes"), []byte("* filter=logs\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			repo.git("config", "filter.logs.clean", "echo filter >>'"+ran+"'; cat")
			gitHook(t, outer, "fsmonitor", "echo fsmonitor >>'"+ran+"'")
			repo.git("config", "core.fsmonitor", filepath.Join(outer, ".git", "hooks", "fsmonitor"))
			f := newTestCrew(t, "git")
			f.Home = place(t, outer)
			if err := f.commitLedger("change the memory"); !errors.Is(err, errHomeRepo) {
				t.Errorf("commitLedger = %v, want it to refuse the home", err)
			}
			if what, err := os.ReadFile(ran); err == nil {
				t.Errorf("the outer repo's own commands ran: %q", what)
			}
		})
	}
}

// touchTracked changes the time of a tracked file in the ledger and nothing else, so
// git reads the file again and has its new time to write in the index.
func touchTracked(t *testing.T, f testCrew) {
	t.Helper()
	if err := os.Chtimes(f.path("projects", "p", "project.env"), time.Time{}, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
}

// git add writes the index, and runs the home's post-index-change hook when it does. The
// check before it leaves both to git add.
func TestNoneStagedLeavesTheIndexAlone(t *testing.T) {
	f := newTestCrew(t, "git")
	touchTracked(t, f)
	gitHook(t, f.Home, "post-index-change", ">hook-ran")
	if _, ok, err := f.noneStaged([]string{"projects"}); !ok || err != nil {
		t.Errorf("noneStaged = %v, %v, want it to find nothing staged", ok, err)
	}
	if exists(f.path("hook-ran")) {
		t.Error("noneStaged wrote the index")
	}
}

// crew holds the ledger lock while it waits, so it waits only once for something of the
// home's own that hangs, though two gits may run it.
func TestCommitLedgerWaitsOnceForWhatHangsInTheHome(t *testing.T) {
	hangs := "echo ran >>ran; exec " + sleepPath + " 600"
	for name, setUp := range map[string]func(t *testing.T, f testCrew){
		"its fsmonitor hook": func(t *testing.T, f testCrew) {
			gitHook(t, f.Home, "fsmonitor", hangs)
			gitRepo{t, f.Home}.git("config", "core.fsmonitor", f.path(".git", "hooks", "fsmonitor"))
		},
		"its clean filter": func(t *testing.T, f testCrew) {
			writeFile(t, f.Crew, "* filter=hangs\n", ".git", "info", "attributes")
			gitRepo{t, f.Home}.git("config", "filter.hangs.clean", hangs)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := uncommittableHome(t, func(t *testing.T, f testCrew) {
				touchTracked(t, f)
				setUp(t, f)
			})
			shorten(t, &gitHookLimit, time.Second)
			if err := f.commitLedger("change the memory"); !errors.As(err, new(timedOut)) {
				t.Errorf("commitLedger = %v, want a git that timed out", err)
			}
			if got, err := os.ReadFile(f.path("ran")); string(got) != "ran\n" {
				t.Errorf("what hangs logged %q, %v, want it run once", got, err)
			}
		})
	}
}

// A home with nothing new in its ledger gets no commit and no warning, even when its
// hook would hang, and a file staged by hand outside the ledger stays staged.
func TestCommitLedgerMakesNoCommitWhenNothingChanged(t *testing.T) {
	f := newTestCrew(t, "git")
	f.inProcess = true
	home := gitRepo{t, f.Home}
	before := home.git("rev-parse", "HEAD")
	writeFile(t, f.Crew, "by hand\n", "notes")
	home.git("add", "notes")
	gitHook(t, f.Home, "pre-commit", "exec "+sleepPath+" 600")
	shorten(t, &gitHookLimit, time.Second)
	said := watchTerminal(t)
	err := f.commitLedger("nothing")
	if printed := said(); err != nil || printed != "" || len(f.warnings) > 0 {
		t.Errorf("commitLedger = %v, printed %q and warned %q; want none of them", err, printed, f.warnings)
	}
	if got := home.git("rev-parse", "HEAD"); got != before {
		t.Errorf("commitLedger committed %s, though nothing changed", got)
	}
	if got := home.git("status", "--porcelain"); got != "A  notes" {
		t.Errorf("commitLedger left the home at %q, want only notes still staged", got)
	}
}

// A crew stopped between staging and committing leaves a change to the ledger
// staged. The next commit takes it, and nothing staged outside the ledger.
func TestCommitLedgerCommitsWhatACrewLeftStaged(t *testing.T) {
	f := newTestCrew(t, "git")
	home := gitRepo{t, f.Home}
	writeFile(t, f.Crew, "left staged\n", "projects", "p", "memory.md")
	writeFile(t, f.Crew, "by hand\n", "notes")
	home.git("add", "projects", "notes")
	if err := f.commitLedger("what was left"); err != nil {
		t.Fatal(err)
	}
	if got, want := home.git("show", "--name-only", "--format=%s", "HEAD"), "what was left\n\nprojects/p/memory.md"; got != want {
		t.Errorf("commitLedger committed\n%s\nwant\n%s", got, want)
	}
	if got := home.git("status", "--porcelain"); got != "A  notes" {
		t.Errorf("commitLedger left the home at %q, want only notes still staged", got)
	}
}

// A change left staged and then undone stages something, yet leaves nothing to commit,
// so the home's hook, which could take long, doesn't run.
func TestCommitLedgerMakesNoCommitWhenAStagedChangeWasUndone(t *testing.T) {
	f := newTestCrew(t, "git")
	home := gitRepo{t, f.Home}
	before := home.git("rev-parse", "HEAD")
	writeFile(t, f.Crew, "left staged\n", "projects", "p", "memory.md")
	home.git("add", "projects")
	if err := os.Remove(f.path("projects", "p", "memory.md")); err != nil {
		t.Fatal(err)
	}
	gitHook(t, f.Home, "pre-commit", ">hook-ran")
	if err := f.commitLedger("nothing"); err != nil {
		t.Errorf("commitLedger = %v, want no error when nothing changed", err)
	}
	if exists(f.path("hook-ran")) {
		t.Error("the home's pre-commit hook ran, though there was nothing to commit")
	}
	if got := home.git("rev-parse", "HEAD"); got != before {
		t.Errorf("commitLedger committed %s, though nothing changed", got)
	}
}

// git status lists a file whose line endings changed as modified, but when git converts
// them back, as the home's config may ask, git add has nothing to stage.
func TestCommitLedgerMakesNoCommitWhenGitConvertsAnEditBack(t *testing.T) {
	f := newTestCrew(t, "git")
	home := gitRepo{t, f.Home}
	home.git("config", "core.autocrlf", "input")
	writeFile(t, f.Crew, "one\ntwo\n", "projects", "p", "memory.md")
	if err := f.commitLedger("the memory"); err != nil {
		t.Fatal(err)
	}
	before := home.git("rev-parse", "HEAD")
	writeFile(t, f.Crew, "one\r\ntwo\r\n", "projects", "p", "memory.md")
	gitHook(t, f.Home, "pre-commit", ">hook-ran")
	if err := f.commitLedger("nothing"); err != nil {
		t.Errorf("commitLedger = %v, want no error when nothing changed", err)
	}
	if exists(f.path("hook-ran")) {
		t.Error("the home's pre-commit hook ran, though there was nothing to commit")
	}
	if got := home.git("rev-parse", "HEAD"); got != before {
		t.Errorf("commitLedger committed %s, though nothing changed", got)
	}
}

func TestCommitLedgerMakesTheHomesFirstCommit(t *testing.T) {
	f := newTestCrew(t, "git")
	if err := os.RemoveAll(f.path(".git")); err != nil {
		t.Fatal(err)
	}
	runIn(t, f.Home, "git", "init", "-q")
	if err := f.commitLedger("the first"); err != nil {
		t.Fatal(err)
	}
	if got := (gitRepo{t, f.Home}).git("log", "--format=%s"); got != "the first" {
		t.Errorf("the home's commits are %q, want the first alone", got)
	}
}

// git may fail after it has committed, when a post-commit hook runs too long. A
// command that only warns says the commit failed, as for any other failure.
func TestCommitWarnsWhenGitFailsAfterItCommits(t *testing.T) {
	f := newTestCrew(t, "git")
	f.inProcess = true
	writeFile(t, f.Crew, "changed\n", "projects", "p", "memory.md")
	gitHook(t, f.Home, "post-commit", "kill -9 $PPID") // ends git itself, as crew's time limit would
	f.commit("change the memory")
	if got := (gitRepo{t, f.Home}).git("log", "-1", "--format=%s"); got != "change the memory" {
		t.Fatalf("the home's last commit is %q, want git to have made this one before it failed", got)
	}
	if want := []string{"ledger commit failed (continuing)"}; !slices.Equal(f.warnings, want) {
		t.Errorf("warned %q, want %q", f.warnings, want)
	}
}

// A caller undoes its write when there's no commit, so commitLedger's error says when
// git made one and then failed, the home's first commit included.
func TestCommitLedgerSaysWhenGitFailedAfterTheCommit(t *testing.T) {
	for name, prepare := range map[string]func(*testing.T, testCrew){
		"a home with commits": func(*testing.T, testCrew) {},
		"a home with none": func(t *testing.T, f testCrew) {
			if err := os.RemoveAll(f.path(".git")); err != nil {
				t.Fatal(err)
			}
			runIn(t, f.Home, "git", "init", "-q")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := uncommittableHome(t, func(t *testing.T, f testCrew) {
				prepare(t, f)
				gitHook(t, f.Home, "post-commit", "kill -9 $PPID")
			})
			err := f.commitLedger("change the memory")
			if _, made := errors.AsType[failedAfterCommit](err); !made {
				t.Errorf("commitLedger = %v, want a failedAfterCommit", err)
			}
		})
	}
}

// crew unstages the ledger after any commit that failed, one git made included, and the
// home's post-index-change hook hears of it.
func TestCommitLedgerUnstagesWhenGitFailedAfterTheCommit(t *testing.T) {
	f := uncommittableHome(t, func(t *testing.T, f testCrew) {
		gitHook(t, f.Home, "post-index-change", "echo index >>hooks-ran")
		gitHook(t, f.Home, "post-commit", "echo post-commit >>hooks-ran; kill -9 $PPID")
	})
	err := f.commitLedger("change the memory")
	if _, made := errors.AsType[failedAfterCommit](err); !made {
		t.Fatalf("commitLedger = %v, want a failedAfterCommit", err)
	}
	ran, err := os.ReadFile(f.path("hooks-ran"))
	if err != nil {
		t.Fatal(err)
	}
	if _, after, _ := strings.Cut(string(ran), "post-commit\n"); after != "index\n" {
		t.Errorf("after git failed, the home's hooks logged %q, want the index written once", after)
	}
}

// A git that failed, in a home whose HEAD can't be read after it, isn't taken to have
// committed.
func TestCommitLedgerTakesNoCommitAsMadeWhenItCantReadHEAD(t *testing.T) {
	for name, breaks := range map[string]string{
		"a config git can't read": "echo '[broken' >.git/config",
		"an empty branch":         "for ref in .git/refs/heads/*; do : >$ref; done",
	} {
		t.Run(name, func(t *testing.T) {
			f := uncommittableHome(t, func(t *testing.T, f testCrew) {
				gitHook(t, f.Home, "pre-commit", breaks+"; exit 1")
			})
			err := f.commitLedger("change the memory")
			if _, made := errors.AsType[failedAfterCommit](err); err == nil || made {
				t.Errorf("commitLedger = %v (commit taken as made: %v), want only that git failed", err, made)
			}
		})
	}
}

// crew commits the ledger on every change it makes, so each git a commit starts
// counts. The first commit also asks whether the home has an origin. The second only
// checks the home and reads its HEAD, in one git, then adds and commits.
func TestHowManyGitsALedgerCommitStarts(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "changed\n", "projects", "p", "memory.md")
	if err := f.commitLedger("change the memory"); err != nil {
		t.Fatal(err)
	}
	calls := logCalls(t, f.fakes)
	writeFile(t, f.Crew, "changed again\n", "projects", "p", "memory.md")
	if err := f.commitLedger("change the memory again"); err != nil {
		t.Fatal(err)
	}
	if got := calls.next(t); len(got) != 3 {
		t.Errorf("a Crew's second commit started %d gits, want 3:\n%s", len(got), strings.Join(got, "\n"))
	}
}

// holdEachFetch holds each fetch from the home's origin, and each look at its refs,
// until the test lets it go: the nth's started waits until it has begun, or crew has ended
// (done), and reports which; release lets it go.
func holdEachFetch(t *testing.T, home string) (started func(n int, done <-chan struct{}) bool, release func(n int)) {
	t.Helper()
	dir := t.TempDir()
	// git runs the upload-pack it's given on origin's side of a fetch.
	uploadPack := filepath.Join(t.TempDir(), "upload-pack")
	script := `#!/bin/sh
n=1; while [ -e "` + dir + `/started-$n" ]; do n=$((n + 1)); done
: >"` + dir + `/started-$n"
while [ ! -e "` + dir + `/release-$n" ]; do /bin/sleep 0.02; done
exec git upload-pack "$@"
`
	if err := os.WriteFile(uploadPack, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	gitRepo{t, home}.git("config", "remote.origin.uploadpack", uploadPack)
	release = func(n int) { os.WriteFile(filepath.Join(dir, "release-"+strconv.Itoa(n)), nil, 0o644) }
	t.Cleanup(func() {
		for n := 1; n <= 10; n++ {
			release(n)
		}
	})
	started = func(n int, done <-chan struct{}) bool {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if isFile(filepath.Join(dir, "started-"+strconv.Itoa(n))) {
				return true
			}
			select {
			case <-done:
				return false
			default:
			}
		}
		t.Fatalf("fetch %d never began, and crew never ended", n)
		return false
	}
	return started, release
}

// While the ledger's push takes in origin's commits, another crew command
// takes the ledger lock at once whenever the push waits on origin, and the
// commits those commands make meanwhile are in the ledger the push ends with,
// along with origin's and this machine's own.
func TestNoCrewCommandWaitsOnTheLedgerPushsFetches(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.task(t)
	f.ledgerOrigin(t)
	started, release := holdEachFetch(t, f.Home)
	done := make(chan struct{})
	var adopted bool
	go func() {
		defer close(done)
		adopted = f.adoptOriginCommits(io.Discard)
	}()
	var landed []func()
	for n := 1; started(n, done); n++ {
		landed = append(landed, f.logMeanwhile(t, task))
		release(n)
	}
	if !adopted {
		t.Fatal("the push couldn't take in origin's commits")
	}
	for _, l := range landed {
		l()
	}
	f.adoptedWithMore(t, len(landed))
}

// adoptedWithMore fails t unless the ledger holds origin's commit and this
// machine's (ledgerOrigin), with nothing left uncommitted, and n more commits
// on top: the ones other crew commands made while the push ran.
func (f testCrew) adoptedWithMore(t *testing.T, n int) {
	t.Helper()
	home := gitRepo{t, f.Home}
	for _, file := range []string{"from-elsewhere", "from-here"} {
		if !isFile(filepath.Join(f.Home, file)) {
			t.Errorf("the ledger lost the commit of %s", file)
		}
	}
	if got := home.git("status", "--porcelain", "--untracked-files=no"); got != "" {
		t.Errorf("the ledger has changes left uncommitted:\n%s", got)
	}
	if got := home.git("rev-list", "--count", "@{u}..HEAD"); got != strconv.Itoa(n+1) {
		t.Errorf("the ledger is %s commit(s) ahead of origin, want this machine's and the %d that other crew commands made while the push ran", got, n)
	}
}

// holdRebase holds the ledger's rebase onto origin until the test lets it
// go, as it checks out origin's commit from elsewhere (ledgerOrigin). It
// gives back a func that waits until the rebase has started, and one that
// lets it go.
func holdRebase(t *testing.T, home string) (started, release func()) {
	t.Helper()
	hold, started, release := shellHold(t, "the ledger never rebased onto origin")
	// git runs a file's smudge filter as it checks the file out.
	smudge := filepath.Join(t.TempDir(), "smudge")
	if err := os.WriteFile(smudge, []byte("#!/bin/sh\n"+hold+"\nexec cat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	g := gitRepo{t, home}
	g.git("config", "filter.hold.smudge", smudge)
	attributes := filepath.Join(home, g.git("rev-parse", "--git-path", "info/attributes"))
	if err := os.MkdirAll(filepath.Dir(attributes), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(attributes, []byte("from-elsewhere filter=hold\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return started, release
}

// A ledger commit another crew command tries to make while the push rebases
// the ledger onto origin waits for the rebase to end, then lands on top of it.
func TestALedgerCommitTriedWhileThePushRebasesLandsAfterIt(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	f.ledgerOrigin(t)
	started, release := holdRebase(t, f.Home)
	adopted := make(chan bool, 1)
	go func() { adopted <- f.adoptOriginCommits(io.Discard) }()
	started()

	// The other command really waits for the lock, and lets the rebase go
	// once it has begun to.
	fakes := newFakes(t)
	fakes.onSleep = func(d time.Duration) {
		release()
		time.Sleep(d)
	}
	other := &Crew{Home: f.Home, Settings: f.Settings, Host: f.Host, tools: tools{toolset: fakes}}
	const line = "logged while the push rebased"
	err := cmdLog(other, []string{task.ID(), line})
	other.unlock()
	if err != nil || fakes.slept == 0 {
		t.Fatalf("crew log while the push rebased = %v, after %v waiting for the ledger lock; want it to wait for the rebase, then log", err, fakes.slept)
	}
	if !<-adopted {
		t.Fatal("the push couldn't take in origin's commits")
	}
	if !logged(task, line) {
		t.Errorf("the task's Log lost %q, which crew logged once the rebase ended", line)
	}
	f.adoptedWithMore(t, 1)
}
