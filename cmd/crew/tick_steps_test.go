package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// gitHubFails has GitHub answer every gh call but those whose command line
// holds words.
func (f testCrew) gitHubFails(words string) {
	f.fakes.onRun = func(args []string) {
		if args[0] == "gh" {
			down := strings.Contains(strings.Join(args, " "), words)
			f.fakes.change(func() { f.fakes.gh.Down = down })
		}
	}
}

// gitHubHangs has gh never answer the command that begins with words.
func (f testCrew) gitHubHangs(t *testing.T, words ...string) {
	shorten(t, &ghLimit, 100*time.Millisecond)
	shorten(t, &ghPagesLimit, 100*time.Millisecond)
	f.fakes.hang(append([]string{"gh"}, words...)...)
}

// What gh asks GitHub for, in the calls only one step makes.
const (
	syncReads    = "state,isDraft,reviewDecision,updatedAt,baseRefName,statusCheckRollup,mergeable,mergeStateStatus,mergeCommit"
	ciFixReads   = "state,headRefOid,statusCheckRollup"
	catchUpReads = "state,mergeable,baseRefName"
	reviewsRead  = "repos/{owner}/{repo}/pulls/12/reviews"
)

// What a tick says of each of its steps, for whoever ran it and for the leads,
// for each way the step can end: what it printed, its news, its own error, and
// the ledger commits that were made.
func TestTickSaysWhatEachStepDid(t *testing.T) {
	const tooMany = "001-task has had 1 rounds of review (MAX_REVIEW_ROUNDS=0); consider whether the brief or the design needs a rethink\n"
	const noRound1 = "crew: 001-task has review round 5 recorded, but no round 1\n"
	roundsOutOfOrder := func(t *testing.T, h *roundsHistory) {
		add(t, h.task, Record{Payload: &Round{Number: 5, PR: "12", ReviewRequests: []string{"crew review"}}})
	}
	theirs := func(id int, text string) fakeComment {
		cm := userComment(id, text)
		cm.Login, cm.Collaborator = "them", true
		return cm
	}
	conflicts := func(h *roundsHistory) { h.pr.Mergeable = "CONFLICTING" }
	for name, c := range map[string]struct {
		given          func(t *testing.T, h *roundsHistory)
		stdout, stderr string
		news           string // when it isn't stdout
		fails          string
		commits        string
	}{
		"sync records a merge": {
			given:   func(t *testing.T, h *roundsHistory) { h.pr.State, h.pr.MergeCommit = "MERGED", "aaa1111" },
			stdout:  "001-task: merged; worktree cleaned up\n",
			commits: "sync p\ncleanup",
		},
		"sync can't read a PR": {
			given:  func(t *testing.T, h *roundsHistory) { h.gitHubFails(syncReads) },
			stderr: "crew: 001-task: couldn't read " + testPR + "\n",
		},
		"sync can't fetch origin": {
			given:   func(t *testing.T, h *roundsHistory) { cutOff(gitRepo{t, h.repo}) },
			stderr:  "crew: couldn't sync p: git fetch failed\n",
			fails:   "couldn't sync p: git fetch failed",
			commits: "sync p",
		},
		"GitHub doesn't answer sync": {
			given: func(t *testing.T, h *roundsHistory) {
				h.gitHubHangs(t, "pr", "view", testPR, "--json", syncReads)
			},
			stderr: "crew: stopped 'gh pr view https://github.com/o/r/pull/12 --json state,isDr…': it ran past its 100ms limit\n" +
				"crew: GitHub didn't answer within 100ms, so crew asks it for no more PRs until the next sync\n" +
				"crew: 001-task: couldn't read " + testPR + "\n",
		},
		"origin doesn't answer sync": {
			given: func(t *testing.T, h *roundsHistory) {
				shorten(t, &gitLsRemoteLimit, 300*time.Millisecond)
				gitRepo{t, h.repo}.git("remote", "set-url", "origin", "http://"+silentServer(t)+"/r.git")
			},
			stderr: "crew: stopped 'git ls-remote origin HEAD': it ran past its 300ms limit\n" +
				"crew: couldn't sync p: git fetch failed\n",
			fails:   "couldn't sync p: git fetch failed",
			commits: "sync p",
		},
		"mcp sync refuses a project's mcp.json": {
			given: func(t *testing.T, h *roundsHistory) {
				writeFile(t, h.Crew, "{}", "projects", "p", "mcp.json")
			},
			stderr:  `crew: HOME/projects/p/mcp.json must be a JSON object with an "mcpServers" object` + "\n",
			commits: "sync p",
		},
		"feedback has nothing new": {
			given:   func(*testing.T, *roundsHistory) {},
			commits: "sync p",
		},
		"feedback records a round": {
			given: func(t *testing.T, h *roundsHistory) {
				h.fakes.gh.Comments = []fakeComment{userComment(100, "Not this way.")}
			},
			stdout:  "001-task: review round 1 recorded\n",
			commits: "sync p\nfeedback p/001-task",
		},
		"feedback records a round past the limit": {
			given: func(t *testing.T, h *roundsHistory) {
				h.setting(t, "MAX_REVIEW_ROUNDS=0")
				h.fakes.gh.Comments = []fakeComment{userComment(100, "Not this way.")}
			},
			stdout:  "001-task: review round 1 recorded\n",
			stderr:  "crew: " + tooMany,
			news:    tooMany + "001-task: review round 1 recorded\n",
			commits: "sync p\nfeedback p/001-task",
		},
		"feedback writes a stopped run's round": {
			given: func(t *testing.T, h *roundsHistory) {
				h.fakes.gh.Comments = []fakeComment{userComment(100, "Not this way.")}
				h.stopAfterRecord(t, "feedback", testTask)
			},
			stdout:  "001-task: review round 1 recorded\n",
			commits: "sync p\nreview rounds p/001-task\nfeedback p/001-task",
		},
		"feedback has a round and a collaborator's questions": {
			given: func(t *testing.T, h *roundsHistory) {
				h.fakes.gh.Comments = []fakeComment{userComment(100, "Not this way."), theirs(101, "Why?"), theirs(102, "And this?")}
			},
			stdout:  "001-task: review round 1 recorded\n001-task: 2 comment(s) from collaborators, for you\n",
			commits: "sync p\nfeedback p/001-task",
		},
		"feedback writes a stopped run's question": {
			given: func(t *testing.T, h *roundsHistory) {
				h.fakes.gh.Comments = []fakeComment{theirs(101, "Why?")}
				h.stopAfterRecord(t, "feedback", testTask)
			},
			stdout:  "001-task: 1 comment(s) from collaborators, for you\n",
			commits: "sync p\nfeedback p/001-task",
		},
		"feedback refuses": {
			given:   roundsOutOfOrder,
			stderr:  noRound1,
			commits: "sync p",
		},
		"GitHub fails feedback": {
			given:   func(t *testing.T, h *roundsHistory) { h.gitHubFails(reviewsRead) },
			stderr:  "error connecting to api.github.com\n",
			commits: "sync p",
		},
		"GitHub doesn't answer feedback": {
			given: func(t *testing.T, h *roundsHistory) { h.gitHubHangs(t, "api", reviewsRead) },
			stderr: "crew: stopped 'gh api repos/{owner}/{repo}/pulls/12/reviews --paginate --j…': it ran past its 100ms limit\n" +
				"crew: timed out after 100ms\n",
			commits: "sync p",
		},
		"ci-fix records a round": {
			given:   func(t *testing.T, h *roundsHistory) { h.ciFails("aaaa111", "test") },
			stdout:  "001-task: CI round 1 recorded: red on aaaa111\n",
			commits: "sync p\nci-fix p/001-task",
		},
		"ci-fix asks the user": {
			given: func(t *testing.T, h *roundsHistory) {
				h.ciFails("aaaa111", "test")
				h.mustRun(t, "ci-fix", testTask)
				h.ciFails("bbbb222", "test")
			},
			stdout:  "001-task: CI still red after 1 CI rounds the branch caused, for you\n",
			commits: "sync p\nci-fix p/001-task",
		},
		"ci-fix has reported it already": {
			given: func(t *testing.T, h *roundsHistory) {
				h.ciFails("aaaa111", "test")
				h.mustRun(t, "ci-fix", testTask)
			},
			commits: "sync p",
		},
		"ci-fix refuses": {
			given: func(t *testing.T, h *roundsHistory) {
				h.ciFails("aaaa111", "test")
				h.setting(t, "MAX_CI_FIXES=some")
			},
			stderr:  "crew: MAX_CI_FIXES must be a whole number, not 'some'\n",
			commits: "sync p",
		},
		"GitHub fails ci-fix": {
			given: func(t *testing.T, h *roundsHistory) {
				h.ciFails("aaaa111", "test")
				h.gitHubFails(ciFixReads)
			},
			stderr:  "error connecting to api.github.com\n",
			commits: "sync p",
		},
		"GitHub doesn't answer ci-fix": {
			given: func(t *testing.T, h *roundsHistory) {
				h.ciFails("aaaa111", "test")
				h.gitHubHangs(t, "pr", "view", testPR, "--json", ciFixReads)
			},
			stderr: "crew: stopped 'gh pr view https://github.com/o/r/pull/12 --json state,head…': it ran past its 100ms limit\n" +
				"crew: timed out after 100ms\n",
			commits: "sync p",
		},
		"catch-up records a round": {
			given:   func(t *testing.T, h *roundsHistory) { conflicts(h) },
			stdout:  "001-task: catch-up round 1 recorded: conflicts with main\n",
			commits: "sync p\ncatch-up p/001-task",
		},
		"catch-up has reported it already": {
			given: func(t *testing.T, h *roundsHistory) {
				conflicts(h)
				h.mustRun(t, "catch-up", testTask)
			},
			commits: "sync p",
		},
		"catch-up refuses": {
			given: func(t *testing.T, h *roundsHistory) {
				conflicts(h)
				h.pr.Base = "gone"
				h.set(t, h.task, "base", "gone")
			},
			stderr:  "crew: origin has no branch gone\n",
			commits: "sync p",
		},
		"GitHub fails catch-up": {
			given: func(t *testing.T, h *roundsHistory) {
				conflicts(h)
				h.gitHubFails(catchUpReads)
			},
			stderr:  "error connecting to api.github.com\n",
			commits: "sync p",
		},
		"GitHub doesn't answer catch-up": {
			given: func(t *testing.T, h *roundsHistory) {
				conflicts(h)
				h.gitHubHangs(t, "pr", "view", testPR, "--json", catchUpReads)
			},
			stderr: "crew: stopped 'gh pr view https://github.com/o/r/pull/12 --json state,merg…': it ran past its 100ms limit\n" +
				"crew: timed out after 100ms\n",
			commits: "sync p",
		},
		"origin doesn't answer catch-up": {
			given: func(t *testing.T, h *roundsHistory) {
				conflicts(h)
				shorten(t, &gitLsRemoteLimit, 300*time.Millisecond)
				// The call catch-up makes just before it asks origin.
				h.whileRuns([]string{"gh", "pr", "view", testPR, "--json", catchUpReads}, func() {
					gitRepo{t, h.repo}.git("remote", "set-url", "origin", "http://"+silentServer(t)+"/r.git")
				})
			},
			stderr: "crew: stopped 'git ls-remote origin refs/heads/main': it ran past its 300ms limit\n" +
				"crew: can't read main on origin: timed out after 300ms\n",
			commits: "sync p",
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newRoundsHistory(t)
			if err := os.Mkdir(h.path("lead"), 0o755); err != nil { // for mcp sync
				t.Fatal(err)
			}
			c.given(t, h)
			ledger := gitRepo{t, h.Home}
			from := ledger.git("rev-parse", "HEAD")

			said := watchStreams(t)
			var err error
			news := h.newsOfDoing(func() { _, err = h.tickEnded(t) })
			stdout, stderr := said()

			fails := ""
			if err != nil {
				fails = err.Error()
			}
			for _, got := range []struct{ what, is, want string }{
				{"printed", stdout, c.stdout},
				{"said on stderr", strings.ReplaceAll(stderr, h.Home, "HOME"), c.stderr},
				{"told the leads", strings.Join(news, "\n"), strings.TrimSuffix(cmp.Or(c.news, c.stdout), "\n")},
				{"failed with", fails, c.fails},
				{"committed", ledger.git("log", "--reverse", "--format=%s", from+".."), c.commits},
			} {
				if got.is != got.want {
					t.Errorf("the tick %s\n%s\nwant\n%s", got.what, got.is, got.want)
				}
			}
		})
	}
}

// troubledTasks is a home with two tasks with open PRs, 001-task and 002-other. Each
// PR has a comment of the user's, red CI and a conflict with main, so a tick records
// three rounds on each. 003-ready waits to be dispatched.
func troubledTasks(t *testing.T) (f testCrew, first Task) {
	t.Helper()
	h := newRoundsHistory(t)
	h.setting(t, "MAX_WORKERS=5")
	if err := os.Mkdir(h.path("lead"), 0o755); err != nil { // for mcp sync
		t.Fatal(err)
	}
	h.ciFails("aaaa111", "test")
	h.pr.Mergeable = "CONFLICTING"
	other := *h.pr
	other.URL, other.Branch = "https://github.com/o/r/pull/13", "agent/other"
	h.fakes.gh.PRs = append(h.fakes.gh.PRs, other)
	h.fakes.gh.Comments = []fakeComment{userComment(100, "Not this way.")}
	reportTask(t, h.Crew, "p", "002-other", false, "project: p", "status: pr-open", "base: main", "branch: "+other.Branch, "pr: "+other.URL)
	for _, task := range h.tasks("p") { // as an earlier sync left them
		h.set(t, task, "ci_state", string(ciFailing))
		h.set(t, task, "mergeable", conflicting)
	}
	reportTask(t, h.Crew, "p", "003-ready", false, "project: p", "status: ready", "go_ahead: 004-done merged")
	reportTask(t, h.Crew, "p", "004-done", false, "project: p", "status: merged")
	return h.testCrew, h.task
}

// A step that refuses, fails or crashes stops nothing else: the tick goes on to the
// task's other steps, the other task's, and the dispatch, each of which needs the ledger
// lock. Only a sync that ends badly fails the tick, at its end.
func TestAStepThatEndsBadlyStopsNothingElse(t *testing.T) {
	// A write to the ledger, or to an mcp file, that the step named makes ends this way.
	// It holds the ledger lock then, unless it's mcp sync, which takes none.
	writeBy := func(step string, ends func() error) func(*testing.T, testCrew, Task) {
		return func(t *testing.T, _ testCrew, _ Task) {
			t.Cleanup(func() { rename = os.Rename })
			rename = func(from, to string) error {
				if in := stepCalled.Load(); in != nil && *in == step {
					return ends()
				}
				return os.Rename(from, to)
			}
		}
	}
	fails := func() error { return errors.New("disk full") }
	crashes := func() error { panic("a bug") }
	const feedback, ciFix, catchUp = "review round %d recorded", "CI round %d recorded: red on aaaa111", "catch-up round %d recorded: conflicts with main"
	all := []string{feedback, ciFix, catchUp}
	for name, c := range map[string]struct {
		given      func(t *testing.T, f testCrew, first Task)
		first      []string // what the tick records on the first task
		says       string
		tickFailed string
	}{
		"sync crashes":     {writeBy("crew sync", crashes), all, "crew: crew sync crashed: a bug\n", "crew sync crashed: a bug"},
		"mcp sync fails":   {writeBy("crew mcp sync", fails), all, "crew: disk full\n", ""},
		"mcp sync crashes": {writeBy("crew mcp sync", crashes), all, "crew: crew mcp sync crashed: a bug\n", ""},
		"feedback refuses": {func(t *testing.T, f testCrew, first Task) {
			add(t, first, Record{Payload: &Round{Number: 5, PR: "12", ReviewRequests: []string{"crew review"}}})
		}, nil, "crew: 001-task has review round 5 recorded, but no round 1\n", ""},
		"feedback fails":   {writeBy("crew feedback p/001-task", fails), []string{ciFix, catchUp}, "disk full\n", ""},
		"feedback crashes": {writeBy("crew feedback p/001-task", crashes), []string{ciFix, catchUp}, "crew: crew feedback p/001-task crashed: a bug\n", ""},
		"ci-fix refuses": {func(t *testing.T, f testCrew, first Task) {
			// Written once feedback is through, so ci-fix is the first to meet it.
			f.whileRuns([]string{"gh", "pr", "view", testPR, "--json", ciFixReads}, func() {
				add(t, first, Record{Payload: &Round{Number: 5, PR: "12", ReviewRequests: []string{"crew review"}}})
			})
		}, []string{feedback}, "crew: 001-task has review round 5 recorded, but no round 2\n", ""},
		"ci-fix fails":   {writeBy("crew ci-fix p/001-task", fails), []string{feedback, catchUp}, "disk full\n", ""},
		"ci-fix crashes": {writeBy("crew ci-fix p/001-task", crashes), []string{feedback, catchUp}, "crew: crew ci-fix p/001-task crashed: a bug\n", ""},
		"catch-up refuses": {func(t *testing.T, f testCrew, first Task) {
			f.fakes.gh.PRs[0].Base = "gone"
			f.set(t, first, "base", "gone")
		}, []string{feedback, ciFix}, "crew: origin has no branch gone\n", ""},
		"catch-up fails":   {writeBy("crew catch-up p/001-task", fails), []string{feedback, ciFix}, "disk full\n", ""},
		"catch-up crashes": {writeBy("crew catch-up p/001-task", crashes), []string{feedback, ciFix}, "crew: crew catch-up p/001-task crashed: a bug\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			f, first := troubledTasks(t)
			c.given(t, f, first)
			recordSteps(t)
			said := watchStreams(t)
			err := cmdTick(f.Crew, nil)
			stdout, stderr := said()

			var want strings.Builder
			for _, on := range []struct {
				task     string
				recorded []string
			}{{"001-task", c.first}, {"002-other", all}} {
				for i, line := range on.recorded {
					fmt.Fprintf(&want, on.task+": "+line+"\n", i+1)
				}
			}
			want.WriteString("003-ready: dispatched on its go-ahead: 004-done reached merged\n")
			if stdout != want.String() {
				t.Errorf("the tick said\n%s\nwant\n%s", stdout, want.String())
			}
			if !strings.Contains(stderr, c.says) {
				t.Errorf("the tick said on stderr\n%s\nwant it to say %q", stderr, c.says)
			}
			failed := ""
			if err != nil {
				failed = err.Error()
			}
			if failed != c.tickFailed {
				t.Errorf("the tick failed with %q, want %q", failed, c.tickFailed)
			}
		})
	}
}

// While a tick's steps wait on GitHub and origin, and so between two of them, another
// crew command takes the ledger lock at once.
func TestNoCrewCommandWaitsOnATicksSteps(t *testing.T) {
	f, _ := troubledTasks(t)
	recordSteps(t)
	takesLock := func(while string) {
		lock, err := flock(f.path(".crew.lock"), 0, time.Sleep)
		if err != nil {
			t.Errorf("another command can't take the ledger lock while the tick runs %s: %v", while, err)
			return
		}
		lock.Close()
	}
	var waited []string // the steps, by the calls they made
	catchingUp := make(chan func())
	f.fakes.onRun = func(args []string) {
		step := stepCalled.Load()
		if step == nil || args[0] != "gh" {
			return
		}
		takesLock(*step + ": " + strings.Join(args, " "))
		waited = append(waited, *step)
		if *step == "crew catch-up p/001-task" { // next it asks origin for main
			started, release := holdFetch(t, f)
			catchingUp <- func() {
				started()
				takesLock(*step + ": git ls-remote")
				release()
			}
		}
	}
	ticked := make(chan error, 1)
	go func() { ticked <- cmdTick(f.Crew, nil) }()
	select {
	case whileItAsksOrigin := <-catchingUp:
		whileItAsksOrigin()
	case err := <-ticked:
		t.Fatalf("the tick ended before it asked for 001-task's catch-up: %v", err)
	}
	if err := <-ticked; err != nil {
		t.Fatal(err)
	}
	want := []string{"crew sync", "crew feedback p/001-task", "crew ci-fix p/001-task", "crew catch-up p/001-task",
		"crew feedback p/002-other", "crew ci-fix p/002-other", "crew catch-up p/002-other"}
	if got := slices.Compact(waited); !slices.Equal(got, want) {
		t.Errorf("the steps that asked GitHub are %q, want %q", got, want)
	}
}
