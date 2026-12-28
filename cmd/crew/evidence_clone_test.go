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
	if commit, _, _ := strings.Cut(link, ":"); !holds(remote, "main", commit) {
		t.Errorf("the evidence repo's main lacks %s, the commit a link names", commit)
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
		t.Setenv("GIT_CONFIG_KEY_0", "url.http://"+silentServer(t)+"/.insteadOf")
		t.Setenv("GIT_CONFIG_VALUE_0", e.remote)
		t.Setenv("GIT_CONFIG_COUNT", "1")
		return func() { t.Setenv("GIT_CONFIG_COUNT", "0") }
	}
	repoHangsOnAPush = func(t *testing.T, e evidenceTest) func() {
		was := evidenceTalkTime
		t.Cleanup(func() { evidenceTalkTime = was })
		evidenceTalkTime = 2 * time.Second
		hook := filepath.Join(e.remote, "hooks", "pre-receive")
		writeScript(t, hook, "sleep 60")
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
			fresh := filepath.Join(t.TempDir(), "fresh.git")
			runIn(t, e.work, "git", "init", "-q", "--bare", "-b", "main", fresh)
			seed := gitRepo{t, filepath.Join(t.TempDir(), "seed")}
			runIn(t, e.work, "git", "clone", "-q", fresh, seed.repo)
			seed.commit("fresh's first")
			seed.git("push", "-q", "origin", "HEAD:main")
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
