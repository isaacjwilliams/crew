package main

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// splitTask runs crew split, and gives back the ledger lock it took.
func splitTask(t *testing.T, c *Crew, args ...string) {
	t.Helper()
	err := cmdSplit(c, args)
	c.unlock()
	if err != nil {
		t.Fatalf("crew split %s: %v", strings.Join(args, " "), err)
	}
}

// taskOnMain is a task in p with the status and keys, based on main, on a
// branch of its own.
func taskOnMain(t *testing.T, c *Crew, id string, st Status, keys ...string) Task {
	t.Helper()
	return reportTask(t, c, "p", id, false, append([]string{"project: p", "status: " + string(st), "base: main", "branch: agent/" + id}, keys...)...)
}

// heldByTick is what crew tick says of each ready task it holds back in p.
func heldByTick(f testCrew) []string {
	news := &tickNews{c: f.Crew}
	f.dispatchReady("p", news)
	var held []string
	for _, h := range news.held {
		held = append(held, h.text)
	}
	return held
}

// A task that depends on a split task waits on every piece in its place, with
// its other waits kept, and is dispatched once all of them are delivered.
func TestADependentOfASplitTaskWaitsOnEveryPiece(t *testing.T) {
	for _, tc := range []struct {
		name    string
		project string     // the split task's
		status  Status     // the split task's
		splits  [][]string // each crew split run, its arguments in order
		pieces  []string   // the pieces 020-after waits on, in the order its depends_on names them
	}{
		{"a dispatched task", "p", PROpen, [][]string{{"010-big", "011-a", "012-b"}}, []string{"011-a", "012-b"}},
		{"a piece split again", "p", PROpen, [][]string{{"010-big", "011-a", "012-b"}, {"012-b", "013-c", "014-d"}}, []string{"011-a", "013-c", "014-d"}},
		{"a task that stays its own first piece", "p", Ready, [][]string{{"010-big", "010-big", "011-a"}}, []string{"010-big", "011-a"}},
		{"a task split twice, staying its own first piece", "p", Ready, [][]string{{"010-big", "010-big", "011-a"}, {"010-big", "010-big", "012-b"}}, []string{"010-big", "012-b", "011-a"}},
		{"a task in another project", "q", PROpen, [][]string{{"010-big", "011-a", "012-b"}}, []string{"011-a", "012-b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			steps := recordSteps(t)
			writeFile(t, f.Crew, "", "projects", "q", "project.env")
			writeFile(t, f.Crew, "---\nid: 001-g\nstatus: running\n---\n# g\n\n## Log\n", "projects", "p", "goals", "001-g.md")
			// fromP is how p names a task of the split task's project: q/011-a, or
			// 011-a in p.
			fromP := func(name string) string {
				if tc.project == "p" {
					return name
				}
				return tc.project + "/" + name
			}
			tasks := map[string]Task{"010-big": reportTask(t, f.Crew, tc.project, "010-big", false, "status: "+string(tc.status), "base: main", "branch: agent/big")}
			for _, piece := range []string{"011-a", "012-b", "013-c", "014-d"} {
				tasks[piece] = reportTask(t, f.Crew, tc.project, piece, false, "status: draft", "base: main", "branch: agent/"+piece)
			}
			other := reportTask(t, f.Crew, "p", "005-other", false, "status: working")
			waiting := reportTask(t, f.Crew, "p", "020-after", false, "project: p", "status: ready", "goal: 001-g", "base: main", "branch: agent/after", "depends_on: 005-other "+fromP("010-big"))
			for _, args := range tc.splits {
				splitTask(t, f.Crew, append([]string{tasks[args[0]].Path}, args[1:]...)...)
			}

			var entries, numbers []string // how 020-after's depends_on and tick's news name the pieces
			for _, p := range tc.pieces {
				n, _, _ := strings.Cut(p, "-")
				entries, numbers = append(entries, fromP(p)), append(numbers, fromP(n))
			}
			if got, want := waiting.Get("depends_on"), "005-other "+strings.Join(entries, " "); got != want {
				t.Fatalf("020-after depends on %q, want %q", got, want)
			}
			held := func(after ...string) {
				t.Helper()
				if got, want := heldByTick(f), []string{"020-after: dispatch waits: it comes after " + strings.Join(after, ", ")}; !slices.Equal(got, want) {
					t.Errorf("tick held back %q, want %q", got, want)
				}
			}
			merge := func(task Task) {
				t.Helper()
				if err := task.SetStatus(Merged, "crew sync"); err != nil {
					t.Fatal(err)
				}
			}
			held(append([]string{"005"}, numbers...)...)
			last := len(tc.pieces) - 1
			for _, p := range tc.pieces[:last] {
				merge(tasks[p])
			}
			held("005", numbers[last])
			merge(tasks[tc.pieces[last]])
			held("005")

			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			err = f.dispatchChecks(p, waiting, byHand)
			var refused *exitError
			if want := "020-after depends on 005-other, which is 'working' (must be merged or done)"; !errors.As(err, &refused) || refused.code != exitNotYet || refused.msg != want {
				t.Errorf("dispatch with every piece merged = %v, want it held back: %s", err, want)
			}
			merge(other)
			if got := heldByTick(f); len(got) != 0 {
				t.Errorf("tick held back %q once everything merged, want nothing", got)
			}
			if got, want := steps(), []string{"dispatch " + waiting.Path + " --tick"}; !slices.Equal(got, want) {
				t.Errorf("tick ran the steps %q, want %q", got, want)
			}
		})
	}
}

// A ready task stacked on a split task is on the last piece, and needs every
// piece where it needed the task, with its other waits kept: tick holds it back
// until the last piece's hand-over, as for any parent, and dispatch then starts
// its branch from that piece's.
func TestATaskStackedOnASplitTaskIsDispatchedFromTheLastPiece(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "---\nid: 001-g\nstatus: running\n---\n# g\n\n## Log\n", "projects", "p", "goals", "001-g.md")
	last := f.task(t) // its branch is on origin
	taskOnMain(t, f.Crew, "005-other", Merged)
	taskOnMain(t, f.Crew, "010-big", PROpen)
	first := taskOnMain(t, f.Crew, "011-a", Working)
	// Stacked with crew set base, it names 010-big only there.
	child := reportTask(t, f.Crew, "p", "020-child", false, "project: p", "status: ready", "goal: 001-g", "base: agent/010-big", "branch: agent/020-child", "depends_on: 005-other")
	splitTask(t, f.Crew, "010-big", "011-a", testTask)

	if got, want := child.Get("depends_on")+", base "+child.Base(), "005-other 011-a "+testTask+", base "+testBranch; got != want {
		t.Fatalf("020-child depends on %s; want %s", got, want)
	}
	if err := first.SetStatus(Merged, "crew sync"); err != nil {
		t.Fatal(err)
	}
	if got, want := heldByTick(f), []string{"020-child: dispatch waits: it comes after 001's hand-over"}; !slices.Equal(got, want) {
		t.Errorf("tick held back %q, want %q", got, want)
	}
	if err := last.SetStatus(PROpen, "crew hand-over"); err != nil {
		t.Fatal(err)
	}
	err := cmdDispatch(f.Crew, []string{"020-child"})
	f.unlock()
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	tip := gitRepo{t, f.origin}.git("rev-parse", testBranch)
	start := gitRepo{t, filepath.Join(f.work, "p", "020-child")}.git("rev-parse", "HEAD")
	if start != tip || child.Get("base_sha") != tip {
		t.Errorf("020-child's worktree starts at %s with base_sha %s; want both at %s's tip, %s", start, child.Get("base_sha"), testBranch, tip)
	}
}

// splitParent splits handedOverOnAParent's parent into 002-a and 003-b, whose
// branch, agent/b, is on origin with work of its own.
func splitParent(t *testing.T, f testCrew) {
	t.Helper()
	gitRepo{t, f.repo}.git("push", "-q", "origin", "main:refs/heads/agent/b")
	f.pushFromElsewhere(t, "agent/b", "b.go", "package a // the last piece's work\n")
	reportTask(t, f.Crew, "p", "002-a", false, "project: p", "status: draft", "base: main", "branch: agent/a")
	reportTask(t, f.Crew, "p", "003-b", false, "project: p", "status: working", "base: main", "branch: agent/b")
	splitTask(t, f.Crew, parentTask, "002-a", "003-b")
}

// A task with a PR, stacked on a split task, is restacked onto the last piece
// by tick, and its PR retargeted to that piece's branch.
func TestATaskStackedOnASplitTaskIsRestackedOntoTheLastPiece(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	splitParent(t, f)
	if task.Base() != "agent/b" {
		t.Fatalf("the task's base is %q, want the last piece's branch, agent/b", task.Base())
	}

	gitRepo{t, f.repo}.git("fetch", "-q", "origin") // as crew sync does first
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	as, err := f.listAgents()
	if err != nil {
		t.Fatal(err)
	}
	steps := recordSteps(t)
	f.tickTask(p, f.branches("p"), task, as, false, &tickNews{c: f.Crew})
	if got, want := steps(), []string{"restack " + task.Path}; !slices.Equal(got, want) {
		t.Fatalf("tick ran the steps %q, want %q", got, want)
	}
	if err := f.restack(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	origin := gitRepo{t, f.origin}
	if own := origin.git("rev-list", "--count", "agent/b.."+testBranch); !gitOK(f.origin, "merge-base", "--is-ancestor", "agent/b", testBranch) || own != "2" {
		t.Errorf("origin's %s holds %s commits past agent/b, or doesn't hold it; want it on agent/b with its own 2", testBranch, own)
	}
	if pr := f.fakes.gh.PRs[0]; pr.Base != "agent/b" {
		t.Errorf("the PR targets %s, want agent/b", pr.Base)
	}
}

// Before its first hand-over, a task stacked on a split task is told to move
// onto the last piece, and once it has, nothing is left to move.
func TestCheckBaseMovesATaskStackedOnASplitTaskOntoTheLastPiece(t *testing.T) {
	f := newTestCrew(t, "git")
	g := gitRepo{t, f.repo}
	g.git("push", "-q", "origin", "main:refs/heads/"+parentBranch)
	f.pushFromElsewhere(t, parentBranch, "parent.go", "package a // the parent's\n")
	g.git("fetch", "-q", "origin")
	parentTip := g.git("rev-parse", "origin/"+parentBranch)
	reportTask(t, f.Crew, "p", parentTask, false, "project: p", "status: pr-open", "base: main", "branch: "+parentBranch)
	f.task(t, "base: "+parentBranch, "base_sha: "+parentTip)
	wt := gitRepo{t, f.worktree()}
	wt.git("merge", "-q", "--ff-only", parentTip)
	wt.commit("page", "page.go", "package a // pages\n")
	wt.git("push", "-q", "origin", "HEAD:"+testBranch)
	splitParent(t, f)
	checkBase := func() error {
		err := cmdCheckBase(f.Crew, []string{testTask})
		f.unlock()
		return err
	}

	err := checkBase()
	onto := gitRepo{t, f.origin}.git("rev-parse", "agent/b")
	rebase := "git rebase --onto " + onto + " " + parentTip
	if err == nil || !strings.Contains(err.Error(), rebase) {
		t.Fatalf("check-base = %v, want it to give %q", err, rebase)
	}
	wt.git("fetch", "-q", "origin")
	wt.git("rebase", "-q", "--onto", onto, parentTip)
	wt.git("push", "-q", "--force", "origin", "HEAD:"+testBranch)
	if err := checkBase(); err != nil {
		t.Errorf("check-base once on agent/b = %v, want nothing to move", err)
	}
}

// A go-ahead on a split task waits for every piece: tick dispatches the task
// once each has reached the status the go-ahead names, in whatever order.
func TestAGoAheadOnASplitTaskWaitsForEveryPiece(t *testing.T) {
	f := newTestCrew(t, "git")
	steps := recordSteps(t)
	taskOnMain(t, f.Crew, "010-big", Working)
	first := taskOnMain(t, f.Crew, "011-a", Working)
	last := taskOnMain(t, f.Crew, "012-b", Working)
	waiting := taskOnMain(t, f.Crew, "020-after", Ready, "go_ahead: 010-big pr-open")
	splitTask(t, f.Crew, "010-big", "011-a", "012-b")

	if got, want := waiting.Get("go_ahead"), "011-a 012-b pr-open"; got != want {
		t.Fatalf("020-after's go-ahead is %q, want %q", got, want)
	}
	if err := last.SetStatus(PROpen, "crew hand-over"); err != nil {
		t.Fatal(err)
	}
	heldByTick(f)
	if got := steps(); len(got) != 0 {
		t.Errorf("with only the last piece pr-open, tick ran the steps %q, want none", got)
	}
	if err := first.SetStatus(PROpen, "crew hand-over"); err != nil {
		t.Fatal(err)
	}
	heldByTick(f)
	if got, want := steps(), []string{"dispatch " + waiting.Path + " --tick"}; !slices.Equal(got, want) {
		t.Errorf("with both pieces pr-open, tick ran the steps %q, want %q", got, want)
	}
}

// Each piece needs what the split task needed, its stack parent included,
// whatever the pieces' links to each other, and leaving out what's merged and
// the pieces themselves. Dispatch holds a piece back until each is merged, or,
// when it's below the piece in its stack, has handed over: here the parent,
// 001-task, has handed over and 005-other is still working.
func TestThePiecesNeedWhatTheSplitTaskNeeded(t *testing.T) {
	for _, tc := range []struct {
		name          string
		first, second []string            // the pieces' own keys
		dependsOn     map[string]string   // each piece's depends_on after the split
		pending       map[string][]string // what dispatch holds each piece back for
	}{
		{"stacked on another piece",
			[]string{"base: " + testBranch, "depends_on: 001-task"}, []string{"base: agent/011-a", "depends_on: 011-a"},
			map[string]string{"011-a": "001-task 005-other", "012-b": "011-a 001-task 005-other"},
			map[string][]string{"011-a": {"005-other"}, "012-b": {"011-a's hand-over", "005-other"}}},
		{"depending on another piece",
			[]string{"base: main"}, []string{"base: main", "depends_on: 011-a"},
			map[string]string{"011-a": "001-task 005-other", "012-b": "011-a 001-task 005-other"},
			map[string][]string{"011-a": {"001-task", "005-other"}, "012-b": {"011-a", "001-task", "005-other"}}},
		{"neither",
			[]string{"base: main"}, []string{"base: main"},
			map[string]string{"011-a": "001-task 005-other", "012-b": "001-task 005-other"},
			map[string][]string{"011-a": {"001-task", "005-other"}, "012-b": {"001-task", "005-other"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			parent := f.task(t)
			if err := parent.SetStatus(PROpen, "crew hand-over"); err != nil {
				t.Fatal(err)
			}
			taskOnMain(t, f.Crew, "005-other", Working)
			taskOnMain(t, f.Crew, "006-merged", Merged)
			// Stacked with crew set base, it names its parent only there. It
			// needed 011-a before 011-a became one of its pieces.
			reportTask(t, f.Crew, "p", "010-big", false, "project: p", "status: working", "base: "+testBranch, "branch: agent/big", "depends_on: 005-other 006-merged 011-a")
			pieces := map[string]Task{
				"011-a": reportTask(t, f.Crew, "p", "011-a", false, append([]string{"project: p", "status: ready", "branch: agent/011-a"}, tc.first...)...),
				"012-b": reportTask(t, f.Crew, "p", "012-b", false, append([]string{"project: p", "status: ready", "branch: agent/012-b"}, tc.second...)...),
			}
			splitTask(t, f.Crew, "010-big", "011-a", "012-b")

			for id, piece := range pieces {
				if got := piece.Get("depends_on"); got != tc.dependsOn[id] {
					t.Errorf("%s depends on %q, want %q", id, got, tc.dependsOn[id])
				}
				deps, err := f.pendingDeps(f.branches("p"), piece)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, d := range deps {
					if d.untilHandOver {
						got = append(got, d.ID()+"'s hand-over")
					} else {
						got = append(got, d.ID())
					}
				}
				if !slices.Equal(got, tc.pending[id]) {
					t.Errorf("dispatch holds %s back for %q, want %q", id, got, tc.pending[id])
				}
			}
		})
	}
}

// crew status names the pieces where it would have named the split task, in
// both projects, and says nothing of the split task being abandoned.
func TestStatusNamesThePiecesOfASplitTask(t *testing.T) {
	c, waitedOn := crossProjectLedger(t)
	reportTask(t, c, "q", "002-a", false, "status: draft", "base: main", "branch: agent/a")
	reportTask(t, c, "q", "003-b", false, "status: draft", "base: main", "branch: agent/b")
	splitTask(t, c, waitedOn.Path, "002-a", "003-b")
	if err := waitedOn.SetStatus(Abandoned, "crew abandon"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		project, id string
		want        []string
	}{
		{"p", "010-after", []string{"after q/002, q/003", "dispatch by hand"}},
		{"p", "011-go-ahead", []string{"go-ahead once q/002 and q/003 are merged"}},
		{"q", "002-a", []string{"p/010 waits on it", "go-ahead for p/011 once it's merged"}},
		{"q", "003-b", []string{"p/010 waits on it", "go-ahead for p/011 once it's merged"}},
	} {
		if got := notesOn(t, c, tc.project, tc.id); !slices.Equal(got, tc.want) {
			t.Errorf("%s/%s notes = %q, want %q", tc.project, tc.id, got, tc.want)
		}
	}
}

// crew split refuses pieces that can't take the task's place, and then changes
// nothing: no task's waits, and no split record.
func TestSplitRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"one piece", []string{"010-big", "011-a"}, "usage: crew split TASK PIECE PIECE..."},
		{"a delivered task", []string{"013-merged", "011-a", "012-b"}, "013-merged is merged already, so there's nothing left to split"},
		{"a piece named twice", []string{"010-big", "011-a", "11"}, "011-a is named twice"},
		{"the task after the first piece", []string{"010-big", "011-a", "010-big"}, "010-big can only be its own first piece"},
		{"a dispatched task as its own piece", []string{"010-big", "010-big", "011-a"}, "010-big is 'working': only a task not yet dispatched stays as its own first piece"},
		{"a finished piece", []string{"010-big", "011-a", "014-gone"}, "014-gone is 'abandoned'; a piece is a task still to do"},
		{"a piece in no task", []string{"010-big", "011-a", "099"}, "no task matches '099' in project p"},
		{"a task whose waits crew can't read", []string{"017-unread", "011-a", "012-b"}, "017-unread depends on '099', which doesn't match exactly one task in p"},
		{"a task on it whose records crew can't read", []string{"018-below", "011-a", "012-b"}, "019-on-it.records.jsonl:1: not a record crew can read: invalid character 'o' in literal null (expecting 'u')"},
		{"a go-ahead a piece can't meet", []string{"010-big", "011-a", "015-spike"}, "020-after's go-ahead can't wait for 010-big's pieces: a go-ahead can wait for 015-spike to be done, not 'pr-open'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			big := taskOnMain(t, f.Crew, "010-big", Working, "depends_on: 016-open")
			taskOnMain(t, f.Crew, "011-a", Draft)
			taskOnMain(t, f.Crew, "012-b", Draft)
			taskOnMain(t, f.Crew, "013-merged", Merged)
			taskOnMain(t, f.Crew, "014-gone", Abandoned)
			taskOnMain(t, f.Crew, "015-spike", Draft, "kind: spike")
			taskOnMain(t, f.Crew, "016-open", Working)
			taskOnMain(t, f.Crew, "017-unread", Working, "depends_on: 099")
			taskOnMain(t, f.Crew, "018-below", Working)
			unread := reportTask(t, f.Crew, "p", "019-on-it", false, "project: p", "status: working", "base: agent/018-below", "branch: agent/019-on-it")
			writeFile(t, f.Crew, "not json\n", "projects", "p", "tasks", unread.ID()+".records.jsonl")
			waiting := taskOnMain(t, f.Crew, "020-after", Ready, "go_ahead: 010-big pr-open")
			before := contents(t, waiting.Doc)

			err := cmdSplit(f.Crew, tc.args)
			f.unlock()
			if err == nil || err.Error() != tc.want {
				t.Errorf("split = %v, want %q", err, tc.want)
			}
			if after := contents(t, waiting.Doc); after != before {
				t.Errorf("the refused split changed 020-after to\n%s\nfrom\n%s", after, before)
			}
			if records, err := big.Records(); err != nil || len(records) != 0 {
				t.Errorf("010-big's records = %+v, %v; want none", records, err)
			}
		})
	}
}

// The split record names the pieces, and each task whose waits moved says so
// in its Log.
func TestSplitRecordsThePiecesAndLogsEachMove(t *testing.T) {
	f := newTestCrew(t, "git")
	big := taskOnMain(t, f.Crew, "010-big", Working)
	taskOnMain(t, f.Crew, "011-a", Draft)
	taskOnMain(t, f.Crew, "012-b", Draft)
	waiting := taskOnMain(t, f.Crew, "020-after", Ready, "depends_on: 10")
	splitTask(t, f.Crew, "010-big", "011-a", "012-b")

	records, err := big.Records()
	if err != nil || len(records) != 1 || records[0].Split() == nil || !slices.Equal(records[0].Split().Pieces, []string{"011-a", "012-b"}) || records[0].By != "crew split" {
		t.Errorf("010-big's records = %+v, %v; want one split into 011-a and 012-b, by crew split", records, err)
	}
	for task, want := range map[Task]string{
		big:     "split into 011-a, 012-b",
		waiting: "depends_on: 10 → 011-a 012-b (010-big was split)",
	} {
		if log := contents(t, task.Doc); !strings.Contains(log, " — "+want+"\n") {
			t.Errorf("%s's Log doesn't say %q:\n%s", task.ID(), want, log)
		}
	}
}
