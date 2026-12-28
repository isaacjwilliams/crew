package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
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
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@t")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@t")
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
		t.Fatalf("crew evidence: %v, and it printed %q; want a link to %s", err, out, name)
	}
	return link[1] + ":" + link[2]
}

// push is crew evidence --push.
func (e evidenceTest) push() error {
	return cmdEvidence(e.another(), []string{"--push", "--project", "p"})
}

// pushedByAnother puts a commit of someone else's on the evidence repo's default branch:
// change makes it, in a clone of theirs.
func (e evidenceTest) pushedByAnother(t *testing.T, change func(theirs gitRepo)) {
	t.Helper()
	theirs := gitRepo{t, filepath.Join(t.TempDir(), "theirs")}
	runIn(t, e.work, "git", "clone", "-q", e.remote, theirs.repo)
	change(theirs)
	theirs.git("commit", "-q", "-m", "theirs")
	theirs.git("push", "-q", "origin", "HEAD:main")
}

// outages are the ways a repo can be out of reach. Each one takes the evidence repo away,
// and gives back how to bring it back.
var outages = map[string]func(t *testing.T, e evidenceTest) func(){
	"refuses": func(t *testing.T, e evidenceTest) func() {
		away := e.remote + ".away"
		if err := os.Rename(e.remote, away); err != nil {
			t.Fatal(err)
		}
		return func() {
			if err := os.Rename(away, e.remote); err != nil {
				t.Fatal(err)
			}
		}
	},
	"never answers": func(t *testing.T, e evidenceTest) func() {
		shorten(t, &gitLsRemoteLimit, 300*time.Millisecond)
		silent := "url.http://" + silentServer(t) + "/.insteadOf"
		e.clone.git("config", silent, e.remote)
		return func() { e.clone.git("config", "--unset", silent) }
	},
}

// While the evidence repo is out of reach, crew evidence still prints a link to each file.
// Once the repo answers, every link opens the file as it was published, whenever that was,
// also when someone else changed the same files in between.
func TestEvidenceLinksOpenOnceTheRepoIsBack(t *testing.T) {
	for name, takeAway := range outages {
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
				if got := gitOut(t, e.remote, "show", link); got != text {
					t.Errorf("the link to %s opens %q, want %q", link, got, text)
				}
				commit, _, _ := strings.Cut(link, ":")
				if !holds(e.remote, "main", commit) {
					t.Errorf("the evidence repo's main lacks %s, so a link to it can stop opening", commit)
				}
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
			bringBack := outages["refuses"](t, e)
			link := e.links(t, "shot.png", "meanwhile")
			bringBack()
			e.pushedByAnother(t, change)
			if err := e.push(); err != nil {
				t.Fatal(err)
			}
			if commit, _, _ := strings.Cut(link, ":"); !holds(e.remote, "main", commit) {
				t.Errorf("the evidence repo's main lacks %s", commit)
			}
		})
	}
}

// Another command that waits for the evidence repo holds up crew evidence for 10 seconds
// before its commit, and 10 more before it gives up on the push. Its commit is left for a
// later push.
func TestEvidencePublishesWhileAnotherCommandWaitsForTheRepo(t *testing.T) {
	e := newEvidenceTest(t)
	other, err := e.evidenceRemoteLock("p", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	link := e.links(t, "shot.png", "PNG")
	if e.fakes.slept > 30*time.Second {
		t.Errorf("crew evidence waited %s, want it to go on without the repo well within a minute", e.fakes.slept)
	}
	other.Close()
	if err := e.push(); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, e.remote, "show", link); got != "PNG" {
		t.Errorf("the link opens %q, want the file", got)
	}
}

// With no clone yet, crew evidence can't publish while the repo is out of reach. It says
// so, and leaves nothing in the way of the next one.
func TestEvidenceWithNoCloneFailsWhileTheRepoIsOutOfReach(t *testing.T) {
	e := newEvidenceTest(t)
	if err := os.RemoveAll(e.clone.repo); err != nil {
		t.Fatal(err)
	}
	bringBack := outages["refuses"](t, e)
	out, err := e.publish(t, "shot.png", "PNG")
	if want := "couldn't clone the evidence repo " + e.remote + ": "; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("crew evidence: %v, want an error that begins %q and says why", err, want)
	}
	if strings.Contains(out, "](") {
		t.Errorf("crew evidence printed a link, though it published nothing: %q", out)
	}
	bringBack()
	if got := gitOut(t, e.remote, "show", e.links(t, "shot.png", "PNG")); got != "PNG" {
		t.Errorf("the next run's link opens %q, want the file", got)
	}
}

// A project whose EVIDENCE_REPO changed gets a new clone, once the old repo has every
// commit of the old one's. Until then crew evidence publishes nothing.
func TestEvidenceKeepsAnOldReposCommits(t *testing.T) {
	e := newEvidenceTest(t)
	bringBack := outages["refuses"](t, e)
	link := e.links(t, "shot.png", "PNG")
	fresh := filepath.Join(t.TempDir(), "fresh.git")
	runIn(t, e.work, "git", "clone", "-q", "--bare", e.clone.repo, fresh)
	runIn(t, fresh, "git", "update-ref", "refs/heads/main", "main~1")
	e.setting(t, "EVIDENCE_REPO="+fresh)

	_, err := e.publish(t, "other.png", "PNG")
	if want := e.clone.repo + " holds evidence that its own repo doesn't have yet"; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("crew evidence: %v, want an error that begins %q", err, want)
	}
	bringBack()
	other := e.links(t, "other.png", "PNG")
	if got := gitOut(t, e.remote, "show", link); got != "PNG" {
		t.Errorf("the old repo's link opens %q, want the file", got)
	}
	if got := gitOut(t, fresh, "show", other); got != "PNG" {
		t.Errorf("the new repo's link opens %q, want the file", got)
	}
	if got := gitOut(t, fresh, "log", "--format=%s", "main"); strings.Contains(got, "shot.png") {
		t.Errorf("the new repo has the old one's commit:\n%s", got)
	}
}

// A tick sends the evidence repo what its clone holds, whatever has become of the task
// it's of, and of the project. It starts no driver for that.
func TestTickPushesTheEvidenceClone(t *testing.T) {
	for name, ready := range map[string]func(t *testing.T, e evidenceTest){
		"with the task merged": func(t *testing.T, e evidenceTest) { end(t, e.task, Merged) },
		"on a paused project":  func(t *testing.T, e evidenceTest) { pause(t, e.testCrew, "p") },
		"with someone else's first": func(t *testing.T, e evidenceTest) {
			e.pushedByAnother(t, func(r gitRepo) { r.write("theirs", "theirs") })
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEvidenceTest(t)
			gitRepo{t, e.task.Worktree()}.git("push", "-q", "origin", testBranch)
			bringBack := outages["refuses"](t, e)
			link := e.links(t, "shot.png", "PNG")
			bringBack()
			ready(t, e)
			if started := e.startsDrivers(t); len(started) > 0 {
				t.Errorf("the tick started the drivers %q", started)
			}
			if commit, _, _ := strings.Cut(link, ":"); !holds(e.remote, "main", commit) {
				t.Error("the evidence repo lacks the commit after a tick")
			}
		})
	}
}

func TestHostDownRefusesForEvidenceItsRepoLacks(t *testing.T) {
	e := newEvidenceTest(t)
	e.links(t, "shot.png", "before")
	if err := e.refuseUnpushed(false); err != nil {
		t.Errorf("host down refuses with %v, want it to go on once the evidence is in its repo", err)
	}
	outages["refuses"](t, e)
	e.links(t, "shot.png", "meanwhile")
	said := watchTerminal(t)
	err := e.refuseUnpushed(false)
	if out, want := said(), "  p's evidence: its repo lacks commits that "+e.clone.repo+" has\n"; err == nil || out != want {
		t.Errorf("host down = %v, and says %q; want it to refuse, saying %q", err, out, want)
	}
}
