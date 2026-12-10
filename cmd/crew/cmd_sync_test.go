package main

import (
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// The URL of the task's PR on the fake GitHub.
const testPR = "https://github.com/o/r/pull/12"

// sync runs crew sync on project p and gives back what it printed.
func (f testCrew) sync(t *testing.T) string {
	t.Helper()
	said := watchTerminal(t)
	err := cmdSync(f.Crew, []string{"--project", "p"})
	out := said()
	f.unlock()
	if err != nil {
		t.Fatalf("sync failed: %v\n%s", err, out)
	}
	return out
}

// syncInBackground starts crew sync on project p, and gives back a func that
// waits for it to end, with what it returned.
func (f testCrew) syncInBackground(t *testing.T) func() error {
	done := make(chan error, 1)
	go func() {
		said := watchTerminal(t)
		err := cmdSync(f.Crew, []string{"--project", "p", "--quiet"})
		said()
		done <- err
	}()
	return func() error {
		err := <-done
		f.unlock()
		return err
	}
}

// prOpen is the task's PR, open and approved, waiting to merge into main.
func prOpen() fakePR {
	return fakePR{URL: testPR, Branch: testBranch, State: "OPEN", ReviewDecision: "APPROVED", Base: "main", Mergeable: "MERGEABLE"}
}

func TestSyncMarksAMergedPRsTaskMerged(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t, "status: pr-open", "pr: "+testPR)
	merged := prOpen()
	merged.State = "MERGED"
	f.fakes.gh.PRs = []fakePR{merged}
	out := f.sync(t)
	if want := "001-task: merged (run 'crew cleanup 001-task')"; !strings.Contains(out, want) {
		t.Errorf("sync said %q, want %q", out, want)
	}
	if task.Status() != Merged || task.Get("pr_state") != "merged" || lastLog(task) != "PR merged" {
		t.Errorf("the task is %s, its PR %q, its Log ending %q; want merged, merged and PR merged", task.Status(), task.Get("pr_state"), lastLog(task))
	}
}

// Before crew migrate, sync leaves a merge it can't record for the sync after
// the migration, which notes it once.
func TestSyncLeavesAMergeItCantRecordUntilTheMigration(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t, "status: pr-open", "pr: "+testPR)
	merged := prOpen()
	merged.State = "MERGED"
	f.fakes.gh.PRs = []fakePR{merged}
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	said := watchTerminal(t)
	err := cmdSync(f.Crew, []string{"--project", "p"})
	f.unlock()
	if out := said(); err == nil || !strings.Contains(out, "001-task: merged, but crew can't record it: ") || !strings.Contains(out, "run crew migrate") {
		t.Errorf("sync before crew migrate = %v, saying %q; want it to fail, naming crew migrate", err, out)
	}
	if task.Status() != PROpen || lastLog(task) == "PR merged" {
		t.Errorf("the task is %s, its Log ending %q; want it left pr-open", task.Status(), lastLog(task))
	}

	if err := writeLedgerFormat(task.projectDir()); err != nil {
		t.Fatal(err)
	}
	f.sync(t)
	f.sync(t)
	history, err := task.StatusHistory()
	if err != nil || len(history) != 1 || history[0].StatusChanged().To != Merged || history[0].By != "crew sync" {
		t.Errorf("status history %+v, %v; want merged by crew sync, once", history, err)
	}
}

func TestSyncRecordsAnOpenPRsState(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t, "status: pr-open", "pr: "+testPR)
	f.fakes.gh.PRs = []fakePR{prOpen()}
	f.sync(t)
	for key, want := range map[string]string{
		"status": "pr-open", "pr_state": "open, approved", "pr_base": "main", "ci_state": "", "mergeable": "", "merge_state": "clean",
	} {
		if got := task.Get(key); got != want {
			t.Errorf("%s is %q, want %q", key, got, want)
		}
	}
}

func TestSyncFindsAMissingPRByItsBranch(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	f.fakes.gh.PRs = []fakePR{prOpen()}
	out := f.sync(t)
	if want := "001-task: found PR " + testPR; !strings.Contains(out, want) {
		t.Errorf("sync said %q, want %q", out, want)
	}
	if task.PR() != testPR || task.Get("pr_state") != "open, approved" {
		t.Errorf("the task's PR is %q, %q; want %s, open, approved", task.PR(), task.Get("pr_state"), testPR)
	}
}

// A PR found by the task's branch goes only into a task still on that branch:
// it may have moved to another while GitHub answered.
func TestSyncRecordsAPRFoundByItsBranchOnlyWhileTheTaskIsOnIt(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	f.fakes.gh.PRs = []fakePR{prOpen()}
	f.whileRuns([]string{"gh", "pr", "list"}, func() {
		if err := task.Set("branch", "agent/other"); err != nil {
			t.Error(err)
		}
	})
	f.sync(t)
	if task.PR() != "" || task.Get("pr_state") != "" {
		t.Errorf("the task, moved to agent/other while GitHub found %s by its old branch, has PR %q (%q); want none", testPR, task.PR(), task.Get("pr_state"))
	}
}

func TestSyncSaysWhenGitHubCantBeRead(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t, "status: pr-open", "pr: "+testPR)
	f.fakes.gh.Down = true
	out := f.sync(t)
	if want := "001-task: couldn't read " + testPR; !strings.Contains(out, want) {
		t.Errorf("sync said %q, want %q", out, want)
	}
	if task.Status() != PROpen || task.Get("pr_state") != "" {
		t.Errorf("the task is %s with its PR %q, want pr-open and nothing recorded", task.Status(), task.Get("pr_state"))
	}
}

// A gh that never answers is stopped at its limit, and sync goes on as when gh
// fails, saying which call it stopped.
func TestSyncStopsAGitHubReadThatNeverAnswers(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t, "status: pr-open", "pr: "+testPR)
	shorten(t, &ghLimit, 50*time.Millisecond)
	f.fakes.hang("gh", "pr", "view")
	out := f.sync(t)
	for _, want := range []string{"crew: stopped 'gh pr view " + testPR, "it ran past its 50ms limit\n", "001-task: couldn't read " + testPR} {
		if !strings.Contains(out, want) {
			t.Errorf("sync said %q, want %q", out, want)
		}
	}
	if task.Status() != PROpen || task.Get("pr_state") != "" {
		t.Errorf("the task is %s with its PR %q, want pr-open and nothing recorded", task.Status(), task.Get("pr_state"))
	}
}

// A git fetch from a remote that never answers is stopped at its limit, with
// the helper it started for http, and sync goes on from the refs as last
// fetched.
func TestSyncStopsAFetchThatNeverAnswers(t *testing.T) {
	psPath, err := exec.LookPath("ps") // before only git is on PATH
	if err != nil {
		t.Fatal(err)
	}
	f := newTestCrew(t, "git")
	f.task(t)
	url := "http://" + silentServer(t) + "/r.git"
	runIn(t, f.repo, "git", "remote", "set-url", "origin", url)
	shorten(t, &gitReadLimit, time.Second)

	started := time.Now()
	out := f.sync(t)
	t.Logf("sync took %s", time.Since(started).Round(time.Millisecond))
	for _, want := range []string{"crew: stopped 'git fetch --quiet origin': it ran past its 1s limit\n", "p: git fetch failed; using the refs as last fetched\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("sync said\n%s\nwant it to say %q", out, want)
		}
	}
	ps, err := exec.Command(psPath, "-eo", "pid,stat,args").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(ps), "\n") {
		if f := strings.Fields(line); strings.Contains(line, url) && len(f) > 1 && !strings.HasPrefix(f[1], "Z") {
			t.Errorf("the fetch left a process running: %s", line)
		}
	}
}

// silentServer listens on a local port, takes each connection and never
// answers it. It gives back its address.
func silentServer(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var held []net.Conn
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, conn)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		l.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range held {
			conn.Close()
		}
	})
	return l.Addr().String()
}

// A child stacked on the task needs a restack once the task's branch moves on
// origin. Sync says so, and leaves the child's branch and base_sha as they are.
func TestSyncReportsAStackedChildWhoseParentMoved(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	g := gitRepo{t, f.repo}
	parentTip := g.git("rev-parse", "origin/"+testBranch)
	g.git("checkout", "-q", "-b", "agent/child", "origin/"+testBranch)
	childTip := g.commit("child's work", "child.txt", "child\n")
	child := reportTask(t, f.Crew, "p", "002-child", false, "project: p", "status: working", "base: "+testBranch, "branch: agent/child", "base_sha: "+parentTip)
	if out := f.sync(t); strings.Contains(out, "restack") {
		t.Errorf("sync said %q before the parent moved, want no restack", out)
	}
	f.pushFromElsewhere(t, testBranch, "parent.txt", "more\n")
	out := f.sync(t)
	if want := "002-child: needs a restack, 001-task moved"; !strings.Contains(out, want) {
		t.Errorf("sync said %q, want %q", out, want)
	}
	if child.Get("base_sha") != parentTip || g.git("rev-parse", "agent/child") != childTip {
		t.Errorf("the child's base_sha is %s and its tip %s, want %s and %s as they were", child.Get("base_sha"), g.git("rev-parse", "agent/child"), parentTip, childTip)
	}
}

// While a restack of that child is open, the restack records its base_sha
// itself once origin has it, so sync leaves base_sha alone even after the
// branch here moved onto the parent's new tip.
func TestSyncLeavesBaseSHAToAnOpenRestack(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	g := gitRepo{t, f.repo}
	parentTip := g.git("rev-parse", "origin/"+testBranch)
	g.git("checkout", "-q", "-b", "agent/child", "origin/"+testBranch)
	childTip := g.commit("child's work", "child.txt", "child\n")
	child := reportTask(t, f.Crew, "p", "002-child", false, "project: p", "status: pr-open", "base: "+testBranch, "branch: agent/child", "base_sha: "+parentTip)
	f.pushFromElsewhere(t, testBranch, "parent.txt", "more\n")
	g.git("fetch", "-q", "origin")
	onto := g.git("rev-parse", "origin/"+testBranch)
	if _, err := addRestackRecord(child, &Restack{Reason: "001-task moved", Branch: "agent/child", From: childTip, Base: testBranch, Cut: parentTip, Onto: onto, NewBase: testBranch}); err != nil {
		t.Fatal(err)
	}
	g.git("rebase", "-q", "--onto", onto, parentTip, "agent/child")

	f.sync(t)
	if got := child.Get("base_sha"); got != parentTip {
		t.Errorf("the child's base_sha is %s, want %s as the restack found it", got, parentTip)
	}
}

// A restack of that child that begins while sync fetches is open by the time
// sync records what it fetched, so sync leaves base_sha to it too.
func TestSyncLeavesBaseSHAToARestackThatBeganWhileItFetched(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	g := gitRepo{t, f.repo}
	parentTip := g.git("rev-parse", "origin/"+testBranch)
	g.git("checkout", "-q", "-b", "agent/child", "origin/"+testBranch)
	childTip := g.commit("child's work", "child.txt", "child\n")
	child := reportTask(t, f.Crew, "p", "002-child", false, "project: p", "status: pr-open", "base: "+testBranch, "branch: agent/child", "base_sha: "+parentTip)
	f.pushFromElsewhere(t, testBranch, "parent.txt", "more\n")
	g.git("fetch", "-q", "origin")
	onto := g.git("rev-parse", "origin/"+testBranch)
	started, release := holdFetch(t, f)
	synced := f.syncInBackground(t)

	started()
	other := f.another()
	if err := other.lock(); err != nil {
		t.Fatal(err)
	}
	if _, err := addRestackRecord(child, &Restack{Reason: "001-task moved", Branch: "agent/child", From: childTip, Base: testBranch, Cut: parentTip, Onto: onto, NewBase: testBranch}); err != nil {
		t.Fatal(err)
	}
	other.unlock()
	g.git("rebase", "-q", "--onto", onto, parentTip, "agent/child")
	release()
	if err := synced(); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if got := child.Get("base_sha"); got != parentTip {
		t.Errorf("the child's base_sha is %s, want %s as the restack found it", got, parentTip)
	}
}

// Before crew migrate, sync can't tell whether that child has been handed
// over, so it can't say whether crew restack or the child's worker moves it.
func TestSyncBeforeMigrateSaysItCantTellWhoMovesAStackedChild(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	g := gitRepo{t, f.repo}
	parentTip := g.git("rev-parse", "origin/"+testBranch)
	g.git("checkout", "-q", "-b", "agent/child", "origin/"+testBranch)
	g.commit("child's work", "child.txt", "child\n")
	reportTask(t, f.Crew, "p", "002-child", false, "project: p", "status: addressing-feedback", "base: "+testBranch, "branch: agent/child", "base_sha: "+parentTip)
	f.pushFromElsewhere(t, testBranch, "parent.txt", "more\n")
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	out := f.sync(t)
	if want := "002-child: needs a restack, 001-task moved (crew can't tell who moves it: p's ledger isn't migrated to this crew's records yet: run crew migrate)"; !strings.Contains(out, want) {
		t.Errorf("sync said %q, want %q", out, want)
	}
}

// A task handed over before its branch touched a sensitive path is raised to
// high risk once someone else pushes that change: sync fetches to see it.
func TestSyncRaisesTheRiskOfAChangeToASensitivePath(t *testing.T) {
	f := newTestCrew(t, "git")
	f.setting(t, "SENSITIVE_PATHS=config/auth.yml")
	task := f.task(t, "status: pr-open", "pr: "+testPR, "risk: low")
	f.fakes.gh.PRs = []fakePR{prOpen()}
	f.pushFromElsewhere(t, testBranch, "config/auth.yml", "secret: x\n")
	out := f.sync(t)
	if want := "001-task: risk → high: touches config/auth.yml"; !strings.Contains(out, want) {
		t.Errorf("sync said %q, want %q", out, want)
	}
	if task.Risk() != RiskHigh || lastLog(task) != "risk → high: touches config/auth.yml" {
		t.Errorf("the task's risk is %q and its Log ends %q, want high and the raise", task.Risk(), lastLog(task))
	}
}

// Before crew migrate, a raise can't tell whether a task that makes no PR has
// handed over, so it says the pre-PR passes are back on only if it hasn't.
func TestSyncRaiseBeforeMigrateSaysItCantTellWhetherThePrePRPassesAreBehind(t *testing.T) {
	f := newTestCrew(t, "git")
	f.setting(t, "SENSITIVE_PATHS=config/auth.yml")
	task := f.task(t, "risk: low", "pre_pr_review: no", "pr_mode: none")
	f.pushFromElsewhere(t, testBranch, "config/auth.yml", "secret: x\n")
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	f.sync(t)
	want := "risk → high: touches config/auth.yml; pre-PR passes back on unless it has handed over, which crew can't tell: p's ledger isn't migrated to this crew's records yet: run crew migrate"
	if task.Risk() != RiskHigh || lastLog(task) != want {
		t.Errorf("the task's risk is %q and its Log ends %q, want high and %q", task.Risk(), lastLog(task), want)
	}
}

// While crew sync waits on GitHub, another crew command takes the ledger lock
// at once, and what it writes stays.
func TestNoCrewCommandWaitsOnSyncsCallsToGitHub(t *testing.T) {
	for _, c := range []struct {
		name  string
		pr    string // the task's PR as recorded
		while []string
	}{
		{"while GitHub finds the PR by its branch", "", []string{"pr", "list"}},
		{"while GitHub reads the PR", testPR, []string{"pr", "view"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t, "status: pr-open", "pr: "+c.pr)
			merged := prOpen()
			merged.State = "MERGED"
			f.fakes.gh.PRs = []fakePR{merged}
			var landed func()
			f.whileRuns(append([]string{"gh"}, c.while...), func() { landed = f.logMeanwhile(t, task) })
			f.sync(t)
			if landed == nil {
				t.Fatalf("sync never ran gh %s", strings.Join(c.while, " "))
			}
			landed()
			if task.Status() != Merged {
				t.Errorf("the task is %s after sync, want merged", task.Status())
			}
		})
	}
}

// While crew sync fetches the project's origin, another crew command takes
// the ledger lock at once.
func TestNoCrewCommandWaitsOnSyncsFetch(t *testing.T) {
	f := newTestCrew(t, "git")
	f.setting(t, "SENSITIVE_PATHS=config/auth.yml")
	task := f.task(t, "status: pr-open", "pr: "+testPR, "risk: low")
	f.fakes.gh.PRs = []fakePR{prOpen()}
	f.pushFromElsewhere(t, testBranch, "config/auth.yml", "secret: x\n")
	started, release := holdFetch(t, f)
	synced := f.syncInBackground(t)
	started()
	landed := f.logMeanwhile(t, task)
	release()
	if err := synced(); err != nil {
		t.Fatalf("sync: %v", err)
	}
	landed()
	if task.Risk() != RiskHigh {
		t.Errorf("the task's risk is %q after sync, want it raised to high from what it fetched", task.Risk())
	}
}

// What GitHub said of a task's PR goes only into a task sync still asks about,
// whose PR, and what crew recorded of it, are as they were when sync asked: the
// ledger may change while sync waits for GitHub's answer.
func TestSyncRecordsWhatGitHubSaidOnlyIfTheTaskIsAsItAsked(t *testing.T) {
	const otherPR = "https://github.com/o/r/pull/13"
	for _, c := range []struct {
		name      string
		pr        string // the task's PR as recorded when sync asks GitHub
		meanwhile []string
		while     []string
		status    Status
		wantPR    string
	}{
		{"abandoned", testPR, []string{"status: abandoned"}, []string{"pr", "view"}, Abandoned, testPR},
		{"set back to ready", testPR, []string{"status: ready"}, []string{"pr", "view"}, Ready, testPR},
		{"given another PR", testPR, []string{"pr: " + otherPR}, []string{"pr", "view"}, PROpen, otherPR},
		{"retargeted", testPR, []string{"pr_base: release/next"}, []string{"pr", "view"}, PROpen, testPR},
		{"given a PR while GitHub found one by its branch", "", []string{"pr: " + otherPR}, []string{"pr", "list"}, PROpen, otherPR},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.setting(t, "SENSITIVE_PATHS=config/auth.yml")
			task := f.task(t, "status: pr-open", "pr: "+c.pr, "risk: low")
			f.pushFromElsewhere(t, testBranch, "config/auth.yml", "secret: x\n")
			merged := prOpen()
			merged.State = "MERGED"
			f.fakes.gh.PRs = []fakePR{merged}
			f.whileRuns(append([]string{"gh"}, c.while...), func() {
				for _, field := range c.meanwhile {
					k, v, _ := strings.Cut(field, ": ")
					if err := task.Set(k, v); err != nil {
						t.Error(err)
					}
				}
			})
			f.sync(t)
			if task.Status() != c.status || task.PR() != c.wantPR || task.Get("pr_state") != "" || lastLog(task) == "PR merged" {
				t.Errorf("after sync the task is %s, its PR %q (%q), its Log ending %q; want %s, %s, nothing recorded of the merge", task.Status(), task.PR(), task.Get("pr_state"), lastLog(task), c.status, c.wantPR)
			}
			if raised := task.Risk() == RiskHigh; raised != c.status.InFlight() {
				t.Errorf("after sync the task's risk is %q; want it raised only while the task is in flight", task.Risk())
			}
		})
	}
}
