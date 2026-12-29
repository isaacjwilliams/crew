package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// evidenceTest is a task whose project has an evidence repo.
type evidenceTest struct {
	testCrew
	task   Task
	remote string
	clone  gitRepo
}

func newEvidenceTest(t *testing.T) evidenceTest {
	t.Helper()
	f := newTestCrew(t, "git")
	task := f.task(t)
	evidenceIn(t)
	remote, clone := f.evidenceRepo(t)
	f.setting(t, "EVIDENCE_REPO="+remote)
	return evidenceTest{f, task, remote, clone}
}

// publish runs crew evidence on a file called name that holds text. It gives back what it
// printed, and its error.
func (e evidenceTest) publish(t *testing.T, name, text string) (string, error) {
	t.Helper()
	file := saveEvidence(t, e.task, name, text)
	terminal := watchTerminal(t)
	err := cmdEvidence(e.another(), []string{testTask, file})
	return terminal(), err
}

// links publishes a file called name that holds text, and gives back the commit and path
// its printed link names, as git show takes them.
func (e evidenceTest) links(t *testing.T, name, text string) string {
	t.Helper()
	out, err := e.publish(t, name, text)
	link := regexp.MustCompile(`/blob/([0-9a-f]{40})/([^)?]+)`).FindStringSubmatch(out)
	if err != nil || link == nil {
		t.Fatalf("crew evidence = %v, and prints %q; want a link to %s", err, out, name)
	}
	return link[1] + ":" + link[2]
}

// push is crew evidence --push.
func (e evidenceTest) push() error {
	return cmdEvidence(e.another(), []string{"--push", "--project", "p"})
}

// opens checks that link opens a file that holds text, from a commit in the history of
// remote's default branch, where nothing makes it stop opening.
func opens(t *testing.T, remote, link, text string) {
	t.Helper()
	if got := gitOut(t, remote, "show", link); got != text {
		t.Errorf("the link to %s opens %q, want %q", link, got, text)
	}
	if commit, _, _ := strings.Cut(link, ":"); !holds(remote, "HEAD", commit) {
		t.Errorf("the evidence repo's default branch lacks %s, the commit a link names", commit)
	}
}

// pushedByAnother puts a commit of someone else's, theirs, on the evidence repo's default
// branch: change makes it, in a clone of theirs.
func (e evidenceTest) pushedByAnother(t *testing.T, change func(theirs gitRepo)) {
	t.Helper()
	theirs := gitRepo{t, filepath.Join(t.TempDir(), "theirs")}
	runIn(t, e.work, "git", "clone", "-q", e.remote, theirs.repo)
	change(theirs)
	theirs.git("commit", "-q", "-m", "theirs")
	theirs.git("push", "-q", "origin", "HEAD:main")
}

// The ways a repo can be out of reach. Each takes the evidence repo away, and gives back
// how to bring it back.
var (
	repoRefuses = func(t *testing.T, e evidenceTest) func() {
		away := e.remote + ".away"
		if err := os.Rename(e.remote, away); err != nil {
			t.Fatal(err)
		}
		return func() {
			if err := os.Rename(away, e.remote); err != nil {
				t.Fatal(err)
			}
		}
	}
	repoNeverAnswers = func(t *testing.T, e evidenceTest) func() {
		shorten(t, &gitLsRemoteLimit, 300*time.Millisecond)
		t.Setenv("GIT_CONFIG_KEY_3", "url.http://"+silentServer(t)+"/.insteadOf") // after TestMain's three
		t.Setenv("GIT_CONFIG_VALUE_3", e.remote)
		t.Setenv("GIT_CONFIG_COUNT", "4")
		return func() { t.Setenv("GIT_CONFIG_COUNT", "3") }
	}
	repoHangsOnAPush = func(t *testing.T, e evidenceTest) func() {
		was := evidenceTalkTime
		t.Cleanup(func() { evidenceTalkTime = was })
		evidenceTalkTime = 2 * time.Second
		hook := filepath.Join(e.remote, "hooks", "pre-receive")
		writeScript(t, hook, sleepPath+" 60")
		return func() {
			evidenceTalkTime = was
			if err := os.Remove(hook); err != nil {
				t.Fatal(err)
			}
		}
	}
)

// While the evidence repo is out of reach, crew evidence still prints a link to each file.
// Once the repo answers, every link opens the file as it was published, whenever that was,
// also when someone else changed the same files in between.
func TestEvidenceLinksOpenOnceTheRepoIsBack(t *testing.T) {
	for name, takeAway := range map[string]func(*testing.T, evidenceTest) func(){
		"refuses": repoRefuses, "never answers": repoNeverAnswers, "hangs on a push": repoHangsOnAPush,
	} {
		t.Run(name, func(t *testing.T) {
			e := newEvidenceTest(t)
			links := map[string]string{e.links(t, "shot.png", "before"): "before"}
			bringBack := takeAway(t, e)
			links[e.links(t, "shot.png", "meanwhile")] = "meanwhile"
			links[e.links(t, "gone.txt", "meanwhile too")] = "meanwhile too"
			bringBack()
			e.pushedByAnother(t, func(theirs gitRepo) {
				theirs.write(testTask+"/shot.png", "theirs", testTask+"/gone.txt", "theirs")
			})
			if err := e.push(); err != nil {
				t.Fatal(err)
			}
			links[e.links(t, "after.txt", "after")] = "after"
			for link, text := range links {
				opens(t, e.remote, link, text)
			}
			if got := gitOut(t, e.remote, "log", "--format=%s", "--grep=^theirs$", "main"); got != "theirs" {
				t.Error("the evidence repo's main lost the commit someone else pushed")
			}
		})
	}
}

// A file that someone else deleted, or put a folder in place of, while crew published it
// again leaves a merge git can't settle alone. crew's commit still gets to the repo.
func TestEvidenceIsPushedThroughAConflict(t *testing.T) {
	shot := testTask + "/shot.png"
	for name, change := range map[string]func(theirs gitRepo){
		"the file deleted": func(theirs gitRepo) { theirs.git("rm", "-q", shot) },
		"a folder in its place": func(theirs gitRepo) {
			theirs.git("rm", "-q", shot)
			if err := os.MkdirAll(filepath.Join(theirs.repo, shot), 0o755); err != nil {
				theirs.t.Fatal(err)
			}
			theirs.write(shot+"/one.png", "theirs")
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEvidenceTest(t)
			e.links(t, "shot.png", "before")
			bringBack := repoRefuses(t, e)
			link := e.links(t, "shot.png", "meanwhile")
			bringBack()
			e.pushedByAnother(t, change)
			if err := e.push(); err != nil {
				t.Fatal(err)
			}
			opens(t, e.remote, link, "meanwhile")
		})
	}
}

// Someone else's commit can reach the evidence repo between crew's fetch and its push. crew
// merges it in, and tries again.
func TestEvidenceIsSentAgainWhenItsRepoMoved(t *testing.T) {
	e := newEvidenceTest(t)
	bringBack := repoRefuses(t, e)
	link := e.links(t, "shot.png", "PNG")
	bringBack()
	p, err := e.ledgerProject("p")
	if err != nil {
		t.Fatal(err)
	}
	talk, err := e.talkToEvidenceRepo(p, 0, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer talk.end()
	if err := talk.fetch(); err != nil {
		t.Fatal(err)
	}
	e.pushedByAnother(t, func(theirs gitRepo) { theirs.write("theirs.txt", "theirs") })

	if err := talk.send(); err != nil {
		t.Fatal(err)
	}
	opens(t, e.remote, link, "PNG")
	opens(t, e.remote, gitOut(t, e.remote, "log", "--format=%H", "--grep=^theirs$", "main")+":theirs.txt", "theirs")
}

// A commit someone took out of the evidence repo, to remove a secret say, stays out.
func TestEvidenceTakenOutOfTheRepoStaysOut(t *testing.T) {
	for name, takeOut := range map[string]func(t *testing.T, remote, first string){
		"its branch rewritten": func(t *testing.T, remote, first string) {
			gitOut(t, remote, "update-ref", "refs/heads/main", first)
		},
		"another default branch in its place": func(t *testing.T, remote, first string) {
			gitOut(t, remote, "branch", "clean", first)
			gitOut(t, remote, "symbolic-ref", "HEAD", "refs/heads/clean")
			gitOut(t, remote, "branch", "-D", "main")
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEvidenceTest(t)
			first := gitOut(t, e.remote, "rev-parse", "main")
			e.links(t, "secret.png", "secret")
			takeOut(t, e.remote, first)

			opens(t, e.remote, e.links(t, "shot.png", "PNG"), "PNG")
			if got := gitOut(t, e.remote, "log", "--format=%s", "HEAD"); got != testTask+": shot.png\nfirst" {
				t.Errorf("the evidence repo's default branch has the commits\n%s\nwant the one taken out to stay out", got)
			}
		})
	}
}

// Another command that waits for the evidence repo doesn't keep crew evidence from its
// commit, which a later push sends.
func TestEvidencePublishesWhileAnotherCommandWaitsForTheRepo(t *testing.T) {
	e := newEvidenceTest(t)
	p, err := e.ledgerProject("p")
	if err != nil {
		t.Fatal(err)
	}
	other, err := e.talkToEvidenceRepo(p, 0, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	link := e.links(t, "shot.png", "PNG")
	if e.fakes.slept > 15*time.Second {
		t.Errorf("crew evidence waited %s for the other command, want 15 seconds at most", e.fakes.slept)
	}
	other.end()
	if err := e.push(); err != nil {
		t.Fatal(err)
	}
	opens(t, e.remote, link, "PNG")
}

// With no clone yet, crew evidence can't publish while the repo is out of reach. It says
// so, and leaves nothing in the way of the next one.
func TestEvidenceWithNoCloneFailsWhileTheRepoIsOutOfReach(t *testing.T) {
	for name, takeAway := range map[string]func(*testing.T, evidenceTest) func(){
		"refuses": repoRefuses, "never answers": repoNeverAnswers,
	} {
		t.Run(name, func(t *testing.T) {
			e := newEvidenceTest(t)
			if err := os.RemoveAll(e.clone.repo); err != nil {
				t.Fatal(err)
			}
			bringBack := takeAway(t, e)
			out, err := e.publish(t, "shot.png", "PNG")
			if want := "couldn't clone the evidence repo " + e.remote + ": "; err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("crew evidence = %v, want an error that begins %q", err, want)
			}
			if strings.Contains(out, "](") {
				t.Errorf("crew evidence printed a link, though it published nothing: %q", out)
			}
			bringBack()
			opens(t, e.remote, e.links(t, "shot.png", "PNG"), "PNG")
		})
	}
}

// When EVIDENCE_REPO changes, the new repo gets nothing until the old one has every commit
// of its clone, or a person has moved that clone out of the way.
func TestEvidenceKeepsAnOldReposCommits(t *testing.T) {
	for name, gone := range map[string]bool{"the old repo comes back": false, "the old repo is gone for good": true} {
		t.Run(name, func(t *testing.T) {
			e := newEvidenceTest(t)
			bringBack := repoRefuses(t, e)
			link := e.links(t, "shot.png", "PNG")
			fresh, _ := bareRepo(t, "fresh's first", filepath.Join(t.TempDir(), "clone"))
			e.setting(t, "EVIDENCE_REPO="+fresh)

			_, refused := e.publish(t, "other.png", "PNG")
			waits := e.push() // as opening a PR waits
			move := "mv " + e.clone.repo + " " + e.clone.repo + "-old"
			for what, err := range map[string]error{"crew evidence": refused, "its push": waits} {
				if err == nil || !strings.Contains(err.Error(), e.remote) || !strings.Contains(err.Error(), move) {
					t.Errorf("%s = %v, want an error that names the old repo and says to %s", what, err, move)
				}
			}
			if got := gitOut(t, fresh, "log", "--format=%s", "main"); got != "fresh's first" {
				t.Errorf("the new repo has the commits\n%s\nwant only its own", got)
			}

			if gone {
				if err := os.Rename(e.clone.repo, e.clone.repo+"-old"); err != nil { // as move does
					t.Fatal(err)
				}
			} else {
				bringBack()
			}
			opens(t, fresh, e.links(t, "other.png", "PNG"), "PNG")
			if got := gitOut(t, fresh, "log", "--format=%s", "main"); got != testTask+": other.png\nfresh's first" {
				t.Errorf("the new repo has the commits\n%s\nwant its own and the new file's", got)
			}
			if gone {
				if got := gitOut(t, e.clone.repo+"-old", "show", link); got != "PNG" {
					t.Errorf("the clone moved away has %q at the old link, want the file", got)
				}
			} else {
				opens(t, e.remote, link, "PNG")
			}
		})
	}
}

// A tick starts sending the evidence repo what its clone holds, whatever has become of the
// task it's of, and of the project. It starts nothing else for that.
func TestTickSendsEvidence(t *testing.T) {
	for name, ready := range map[string]func(t *testing.T, e evidenceTest){
		"with the task merged": func(t *testing.T, e evidenceTest) { end(t, e.task, Merged) },
		"on a paused project":  func(t *testing.T, e evidenceTest) { pause(t, e.testCrew, "p") },
		"held for a usage limit": func(t *testing.T, e evidenceTest) {
			e.enter(t, e.task, worker.Observing{})
			e.holdAtALimit(t)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEvidenceTest(t)
			gitRepo{t, e.task.Worktree()}.git("push", "-q", "origin", testBranch)
			bringBack := repoRefuses(t, e)
			e.links(t, "shot.png", "PNG")
			bringBack()
			ready(t, e)

			started := recordSteps(t)
			e.tick(t)
			waitUntil(t, "the tick started a process", func() bool { return len(started()) > 0 })
			if got, want := started(), []string{"evidence --push --project p"}; !slices.Equal(got, want) {
				t.Errorf("the tick started %q, want %q", got, want)
			}
		})
	}
}

// While the evidence repo never answers, a due driver starts all the same, and makes its
// call: only opening a PR and handing one over wait for the repo.
func TestAnEvidenceRepoOutOfReachHoldsUpNoCall(t *testing.T) {
	e := newEvidenceTest(t)
	task := e.enter(t, e.task, worker.Observing{})
	repoNeverAnswers(t, e)
	e.links(t, "shot.png", "PNG")

	started := recordSteps(t)
	e.tick(t)
	waitUntil(t, "the tick started the task's driver", func() bool { return slices.Contains(started(), "drive "+task.Path) })
	// With the repo's own limit back, a driver that asked it would wait for longer than this.
	gitLsRemoteLimit.after = 15 * time.Second
	a := watched(t, agenttest.EndsWith(limitOver))
	var called time.Duration
	from := time.Now()
	a.starting = func(agent.Spec) error { called = time.Since(from); return nil }
	if err := e.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	if called == 0 || called > 10*time.Second {
		t.Errorf("the driver's call started after %s (0 is never), want it not to wait for the evidence repo", called)
	}
}

func TestHostDownRefusesForEvidenceItsRepoLacks(t *testing.T) {
	e := newEvidenceTest(t)
	e.links(t, "shot.png", "before")
	if err := e.refuseUnpushed(false); err != nil {
		t.Errorf("host down refuses with %v, want it to go on once the evidence is in its repo", err)
	}
	repoRefuses(t, e)
	e.links(t, "shot.png", "meanwhile")
	said := watchTerminal(t)
	err := e.refuseUnpushed(false)
	if out, want := said(), "  p's evidence: its repo lacks commits that "+e.clone.repo+" has (crew evidence --push sends them)\n"; err == nil || out != want {
		t.Errorf("host down = %v, and says %q; want it to refuse, saying %q", err, out, want)
	}
	if err := e.refuseUnpushed(true); err != nil {
		t.Errorf("host down --force = %v, want it to go on", err)
	}
}
