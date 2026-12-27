package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// leadsHear has two leads and a lead on another project prompted before do and
// twice after it, and gives back what the leads hear with the first prompt
// after, without its header and times. It checks that both hear the same, that
// neither hears it again, and that the lead on another project hears nothing.
func (f testCrew) leadsHear(t *testing.T, do func()) []string {
	t.Helper()
	told := func(session, project string) (news []string) {
		msg := f.leadNews(session, project, false, 10000)
		if msg == "" {
			return nil
		}
		for _, line := range strings.Split(strings.TrimSpace(msg), "\n")[1:] {
			news = append(news, line[len("- "+logTime+" "):])
		}
		return news
	}
	leads := []string{"lead-1", "lead-2"}
	for _, lead := range leads {
		told(lead, "p")
	}
	told("elsewhere", "q")
	do()
	heard := told(leads[0], "p")
	if other := told(leads[1], "p"); !slices.Equal(other, heard) {
		t.Errorf("one lead heard %q, and another %q", heard, other)
	}
	for _, lead := range leads {
		if again := told(lead, "p"); again != nil {
			t.Errorf("%s's second prompt was told %q, want nothing", lead, again)
		}
	}
	if elsewhere := told("elsewhere", "q"); elsewhere != nil {
		t.Errorf("a lead on another project heard %q, want nothing", elsewhere)
	}
	return heard
}

// wantHeard checks what leads heard.
func wantHeard(t *testing.T, heard []string, want ...string) {
	t.Helper()
	if !slices.Equal(heard, want) {
		t.Errorf("the leads heard\n%s\nwant\n%s", strings.Join(heard, "\n"), strings.Join(want, "\n"))
	}
}

const handedOverWithPR = testTask + ": handed over (pr-open), " + testPR

// Each hand-over is news, a task's first and any after a round.
func TestLeadsHearOfEachHandOver(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	for _, handOver := range []string{"the first", "one after a round"} {
		heard := f.leadsHear(t, func() {
			if moved := f.handedOver(t, task); moved.Move != moveHandedOver {
				t.Fatalf("%s made the move %s: %s; want %s", handOver, moved.Move, moved.Why, moveHandedOver)
			}
		})
		wantHeard(t, heard, handedOverWithPR)
	}
}

// A handed-over task that crew moved to its base with no call has no new work
// to look at, so leads hear what moved, and why.
func TestLeadsHearWhatMovedToTheBase(t *testing.T) {
	for name, c := range map[string]struct {
		moves func(t *testing.T, f testCrew, task Task)
		made  []string
		want  string
	}{
		"the branch": {func(t *testing.T, f testCrew, _ Task) { parentGetsCommits(t, f) },
			[]string{moveParentMoved, "Clean", moveHandedOver}, "branch moved onto " + parentBranch + " (" + parentTask + " moved)"},
		"the PR": {func(t *testing.T, f testCrew, task Task) { f.prTargets(t, task, "main") },
			[]string{moveBaseChanged, "Retargeted", moveHandedOver}, "PR retargeted to " + parentBranch + " (PR targets main, not " + parentBranch + ")"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.moves(t, task, moveHandedOver, worker.WithUser{})
			c.moves(t, f, task)
			heard := f.leadsHear(t, func() { f.followed(t, task, worker.WithUser{}, c.made...) })
			wantHeard(t, heard, testTask+": "+c.want+", "+task.PR())
		})
	}
}

// The base can move again before crew makes the move, so leads hear why the branch
// moved, which may not be why the task left the user.
func TestLeadsHearWhyTheBranchMovedInTheEnd(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	parentGetsCommits(t, f)
	step := worker.Restacking{Target: gitRepo{t, f.origin}.git("rev-parse", parentBranch)}
	data, err := worker.Data(step)
	if err != nil {
		t.Fatal(err)
	}
	add(t, task, Record{Payload: &Stepped{Step: step.Name(), Move: moveParentMoved, Data: data, Why: parentTask + " moved"}})
	parentSquashMerged(t, f)
	heard := f.leadsHear(t, func() { f.followed(t, task, step, "Clean", moveHandedOver) })
	wantHeard(t, heard, testTask+": branch moved onto main ("+parentTask+" merged), "+task.PR())
}

// A move to the base that took a call has work to look at, so it's told as a
// hand-over.
func TestLeadsHearOfAHandOverAfterACallMovedTheBranch(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	f.moves(t, task, moveHandedOver, worker.WithUser{})
	f.moves(t, task, moveParentMoved, worker.Restacking{Target: sha})
	returnedCall(t, task, worker.GatheringEvidence{}, worker.Return[worker.Gathered]{Result: &worker.Gathered{Evidence: checked(sha)}})
	wantHeard(t, f.leadsHear(t, func() { f.handedOver(t, task) }), handedOverWithPR)
}

// Leads hear of a task left waiting on an answer, and who is to give it.
func TestLeadsHearWhoATaskWaitsOn(t *testing.T) {
	for name, c := range map[string]struct {
		// ready gets a task ready to ask, and gives back what has it ask.
		ready func(t *testing.T, goal string) (testCrew, func())
		about string
		// Who answers outside a goal. In one, the goal lead does.
		outside string
	}{
		"a base question": {ready: func(t *testing.T, goal string) (testCrew, func()) {
			f, task := baseCheckedTask(t, true)
			f.set(t, task, "goal", goal)
			if err := f.parent().SetStatus(Abandoned, "test"); err != nil {
				t.Fatal(err)
			}
			f.enter(t, task, worker.Observing{})
			return f, func() { f.driveOn(t, task) }
		}, about: "abandoned parent", outside: "lead"},
		"a size question": {ready: func(t *testing.T, goal string) (testCrew, func()) {
			f, task, made := proposingOn(t, "goal: "+goal)
			return f, func() { f.driveTurns(t, task, takingTurns(t, replies(returning(splitInTwo(made))))) }
		}, about: "split proposal", outside: "user"},
		"a chosen split": {ready: func(t *testing.T, goal string) (testCrew, func()) {
			f, task, q := proposed(t, "goal: "+goal)
			answerSplit(t, f, q, "--split")
			return f, func() { f.driveTurns(t, task, takingTurns(t)) }
		}, about: "chosen split", outside: "lead"},
		"a refused hand-over": {ready: func(t *testing.T, goal string) (testCrew, func()) {
			f, task, _ := prTask(t)
			f.set(t, task, "goal", goal)
			brief := strings.ReplaceAll(contents(t, task.Doc), "\n- ", "\n")
			if err := os.WriteFile(task.Path, []byte(brief), 0o644); err != nil {
				t.Fatal(err)
			}
			return f, func() { f.handedOver(t, task) }
		}, about: "refused hand-over", outside: "lead"},
		"a worker's question": {ready: func(t *testing.T, goal string) (testCrew, func()) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Observing{}, "goal: "+goal)
			return f, func() { f.driveWith(task, watched(t, agenttest.Returns(asks))) }
		}, about: "question", outside: "user"},
	} {
		for _, on := range []struct {
			where, goal, who string
		}{{"outside a goal", "", c.outside}, {"in a goal", "004-dates", "goal lead"}} {
			t.Run(name+" "+on.where, func(t *testing.T) {
				f, ask := c.ready(t, on.goal)
				wantHeard(t, f.leadsHear(t, ask), testTask+": waits on the "+on.who+" ("+c.about+")")
			})
		}
	}
}

// Through a whole run, from its first step, the hand-over alone is news. A
// task's first says how many findings were declined, and where to read why.
func TestARunsOnlyNewsIsItsHandOver(t *testing.T) {
	f, task, _ := evidenceCrew(t)
	wt := gitRepo{t, task.Worktree()}
	f.enter(t, task, worker.Implementing{})
	if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
		t.Fatal(err)
	}
	heard := f.leadsHear(t, func() {
		f.driveTurns(t, task, takingTurns(t,
			func() string {
				return returning(worker.Implemented{Purpose: "paging", Head: wt.commits("change")[0], NoPin: "all new"})
			},
			replies(exhaled(0, 0, "")),
			replies(foundTwo), fixing(wt),
			replies(foundTwo), replies(returning(worker.Addressed{Taken: []worker.Taken{}, Declined: []worker.Declined{{Finding: 1, Why: "It holds."}, {Finding: 2, Why: "It holds."}}})),
			func() string { return gathers(checked(wt.git("rev-parse", "HEAD")))() }))
	})
	wantMoves(t, task, "Implemented", "Exhaled", "Under", "Found", "Addressed", "Found", "AllDeclined", "AllHeldNoPR", moveHandedOver)
	wantHeard(t, heard, testTask+": handed over (pr-open); findings declined: 1 from the casual observer, 2 from the security review (`crew show "+testTask+"` gives the reasons)")

	later := f.leadsHear(t, func() { f.handedOver(t, task) })
	wantHeard(t, later, testTask+": handed over (pr-open)")
}

// A driver stopped as it hands a task over loses no news. Before the move is on
// record, the next driver hands over and tells of it; after, a tick does, with
// no driver. Neither tells it again.
func TestAStopLosesNoNews(t *testing.T) {
	for name, landed := range map[string]bool{"before the move is on record": false, "after the move is on record": true} {
		t.Run(name, func(t *testing.T) {
			f, task, sha := prTask(t)
			f.recordAll(t, task, sha)
			f.enter(t, task, worker.HandingOver{})
			heard := f.leadsHear(t, func() {
				t.Cleanup(func() { rename = os.Rename })
				rename = func(old, new string) error {
					b, _ := os.ReadFile(old)
					if new != task.RecordsPath() || !strings.Contains(string(b), `"move":"`+moveHandedOver+`"`) {
						return os.Rename(old, new)
					}
					if landed {
						os.Rename(old, new)
					}
					runtime.Goexit()
					return nil
				}
				f.driveUntilDead(task, watched(t))
				rename = os.Rename
				if early := f.newsSince(time.Time{}); len(early) != 0 {
					t.Fatalf("the stopped driver told %v, want it stopped before", early)
				}
				if !landed {
					if err := f.driveWith(task, watched(t)); err != nil {
						t.Fatal(err)
					}
				}
				f.tick(t)
				f.tick(t)
			})
			wantHeard(t, heard, handedOverWithPR)
			if owed, _ := filepath.Glob(f.path("news", "owed", "*")); len(owed) != 0 {
				t.Errorf("the news %v is still owed", owed)
			}
		})
	}
}

// A move crew couldn't commit isn't news.
func TestAMoveThatIsntCommittedIsntNews(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(asks))
	a.during = func() { uncommittable["git refuses the commit"].breaks(t, f) }
	wantHeard(t, f.leadsHear(t, func() { f.driveWith(task, a) }))
	if owed, _ := filepath.Glob(f.path("news", "owed", "*")); len(owed) != 0 {
		t.Errorf("the news %v is still owed", owed)
	}
}

// News that can't be written waits for a tick.
func TestNewsThatCantBeWrittenIsToldLater(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	// A directory in the place of the day's file, so the write fails.
	today := f.path("news", time.Now().Format(newsDay)+".log")
	if err := os.MkdirAll(today, 0o755); err != nil {
		t.Fatal(err)
	}
	heard := f.leadsHear(t, func() {
		f.handedOver(t, task)
		if err := os.Remove(today); err != nil {
			t.Fatal(err)
		}
		f.tellAllOwedNews()
	})
	wantHeard(t, heard, handedOverWithPR)
}
