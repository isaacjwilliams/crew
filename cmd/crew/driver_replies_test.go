package main

import (
	"fmt"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// commentedPR is withUserTask's, with a round of the user's comments that crew
// feedback read from its PR: a review, two inline comments in one thread, and a
// conversation comment.
func commentedPR(t *testing.T) (testCrew, Task, gitRepo) {
	t.Helper()
	f, task, wt := withUserTask(t)
	if err := task.InsertBefore("## Log", roundsHeading+"\n"); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Hour)
	gh := &f.fakes.gh
	gh.Login = "me"
	gh.Reviews = []fakeComment{{ID: 7, Login: "me", Body: "Nearly there.", At: at, State: "COMMENTED"}}
	gh.Inline = []fakeComment{
		{ID: 9, Login: "me", Body: "Rename it.", At: at, Path: "a.go", Line: 3},
		{ID: 11, Login: "me", Body: "Or drop it.", At: at, Path: "a.go", Line: 3, InReplyTo: 9},
	}
	gh.Comments = []fakeComment{{ID: 10, Login: "me", Body: "Why?", At: at}}
	if err := cmdFeedback(f.Crew, []string{testTask}); err != nil {
		t.Fatal(err)
	}
	return f, task, wt
}

// repliesToAll are replies to each of commentedPR's comments.
func repliesToAll() []worker.Reply {
	return []worker.Reply{
		{Comment: "review 7", Text: "Thanks!"},
		{Comment: "inline comment 9", Text: "Renamed."},
		{Comment: "inline comment 11", Text: "Kept, since it's used."},
		{Comment: "comment 10", Text: "It keeps the pages short."},
	}
}

// replyTo is the one of replies that answers comment, to change.
func replyTo(replies []worker.Reply, comment string) *worker.Reply {
	i := slices.IndexFunc(replies, func(r worker.Reply) bool { return r.Comment == comment })
	return &replies[i]
}

// returningAnswers is a turn that returns repliesToAll.
func returningAnswers() string { return returning(worker.Answered{Replies: repliesToAll()}) }

// allPosted is what posted gives once each of repliesToAll is on the PR, once.
var allPosted = []string{"comment 10 in the conversation", "inline comment 11 in thread 9", "inline comment 9 in thread 9", "review 7 in the conversation"}

// posted are the comments crew replied to on the PR, each with where its reply
// is, sorted.
func (f testCrew) posted() (replies []string) {
	tag := regexp.MustCompile(`<!-- crew reply: (.*) -->`)
	for _, cm := range slices.Concat(f.fakes.gh.Comments, f.fakes.gh.Inline) {
		where := "the conversation"
		if cm.InReplyTo != 0 {
			where = fmt.Sprintf("thread %d", cm.InReplyTo)
		}
		if found := tag.FindStringSubmatch(cm.Body); found != nil {
			replies = append(replies, found[1]+" in "+where)
		}
	}
	slices.Sort(replies)
	return replies
}

func (f testCrew) wantPosted(t *testing.T, want ...string) {
	t.Helper()
	if got := f.posted(); !slices.Equal(got, want) {
		t.Errorf("the PR holds the replies %q, want %q", got, want)
	}
}

// Each reply says which comment it answers, what was done, and in which commits.
func TestAReplyQuotesItsCommentAndNamesItsCommits(t *testing.T) {
	f, task, wt := commentedPR(t)
	replies := repliesToAll()
	head := wt.git("rev-parse", "HEAD")
	replyTo(replies, "inline comment 9").Commits = []worker.Commit{worker.Commit(head)}
	f.driveTurns(t, task, takingTurns(t, func() string { return returning(worker.Answered{Replies: replies}) }))

	f.wantPosted(t, allPosted...)
	reply := func(quote, text, key string) string {
		return attribution + "\n\n> " + quote + "\n\n" + text + "\n\n<!-- crew reply: " + key + " -->\n" + replyMarker
	}
	want := []string{
		reply("[Comment](u9): Rename it.", "Renamed.\n\nChanged in "+head+".", "inline comment 9"),
		reply("[Comment](u11): Or drop it.", "Kept, since it's used.", "inline comment 11"),
		reply("[Review](u7): Nearly there.", "Thanks!", "review 7"),
		reply("[Comment](u10): Why?", "It keeps the pages short.", "comment 10"),
	}
	var got []string
	for _, cm := range slices.Concat(f.fakes.gh.Inline, f.fakes.gh.Comments) {
		if strings.Contains(cm.Body, "<!-- crew reply: ") {
			got = append(got, cm.Body)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("the replies are\n%s\nwant\n%s", strings.Join(got, "\n---\n"), strings.Join(want, "\n---\n"))
	}
}

// A driver that dies as GitHub takes a reply, whichever it is, leaves the next
// one to post the rest, from the same call's return.
func TestAStopWhilePostingPostsNoReplyTwice(t *testing.T) {
	for stop := 1; stop <= len(allPosted); stop++ {
		t.Run(fmt.Sprintf("after %d", stop), func(t *testing.T) {
			f, task, _ := commentedPR(t)
			nothingLeftRunning(t)
			a := takingTurns(t, returningAnswers)
			f.fakes.gh.Posted = func() {
				if len(f.posted()) == stop {
					f.fakes.gh.Posted = nil
					runtime.Goexit()
				}
			}
			f.driveUntilDead(task, a)
			if got := len(f.posted()); got != stop {
				t.Fatalf("the driver died with %d replies posted, want %d", got, stop)
			}

			calls := f.driveTurns(t, task, a)

			f.wantPosted(t, allPosted...)
			if len(calls) != 1 {
				t.Errorf("crew made %d calls, want the one", len(calls))
			}
			wantSteps(t, task, "answering 1", "handing-over", "with-user")
		})
	}
}

// While GitHub takes no reply, or not all of them, the round waits, and the
// replies it doesn't take are posted once it does. A round recorded meanwhile
// waits for a call of its own.
func TestRepliesWaitForGitHub(t *testing.T) {
	for name, c := range map[string]struct {
		outage func(gh *fakeGH)
		posted []string // meanwhile
	}{
		"out of reach": {func(gh *fakeGH) { gh.Down = true }, nil},
		"failing to post one": {func(gh *fakeGH) {
			gh.Refuses = func(body string) string {
				if strings.Contains(body, replyTag("inline comment 9")) {
					return "gh: Bad Gateway (HTTP 502)"
				}
				return ""
			}
		}, []string{allPosted[0], allPosted[1], allPosted[3]}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := commentedPR(t)
			// On the PR already, and in no round until commented records one below.
			f.fakes.gh.Comments = append(f.fakes.gh.Comments, fakeComment{ID: 12, Login: "me", Body: "And this?"})
			a := takingTurns(t, func() string {
				c.outage(&f.fakes.gh)
				return returningAnswers()
			}, replying("12"))

			f.driveTurns(t, task, a)
			f.driveTurns(t, task, a)
			f.wantPosted(t, c.posted...)
			wantSteps(t, task, "answering 1")

			commented(t, task, 2, convo("12", "And this?"))
			f.fakes.gh.Down, f.fakes.gh.Refuses = false, nil
			calls := f.driveTurns(t, task, a)

			f.wantPosted(t, slices.Sorted(slices.Values(append([]string{"comment 12 in the conversation"}, allPosted...)))...)
			if len(calls) != 2 {
				t.Errorf("crew made %d calls, want one for each round", len(calls))
			}
			wantSteps(t, task, "answering 1", "handing-over", "with-user", "answering 2", "handing-over", "with-user")
		})
	}
}

// A reply GitHub will never take is given up, and drive.log says why. The others
// are posted, and the round goes on.
func TestAReplyGitHubNeverTakesHoldsUpNothing(t *testing.T) {
	notNine := []string{allPosted[0], allPosted[1], allPosted[3]}
	for name, c := range map[string]struct {
		refused func(gh *fakeGH, replies []worker.Reply)
		posted  []string
		comment string // the first one given up
		why     string
	}{
		"its comment deleted": {func(gh *fakeGH, _ []worker.Reply) { gh.Comments = nil },
			allPosted[1:], "comment 10", "the comment is no longer on the PR"},
		"its text too long": {func(_ *fakeGH, replies []worker.Reply) {
			replyTo(replies, "inline comment 9").Text = strings.Repeat("界", 65536)
		},
			notNine, "inline comment 9", "characters long, and GitHub takes 65536"},
		"the conversation locked": {func(gh *fakeGH, _ []worker.Reply) {
			gh.Locked = true
			gh.Refuses = func(string) string { return "gh: Forbidden (HTTP 403)" }
		}, nil, "inline comment 9", "the PR's conversation is locked"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := commentedPR(t)
			f.driveTurns(t, task, takingTurns(t, func() string {
				replies := repliesToAll()
				c.refused(&f.fakes.gh, replies)
				return returning(worker.Answered{Replies: replies})
			}))
			f.wantPosted(t, c.posted...)
			wantSteps(t, task, "answering 1", "handing-over", "with-user")
			if log := f.driveLog(t); !strings.Contains(log, "crew gave up on posting the reply to "+c.comment+": ") || !strings.Contains(log, c.why) {
				t.Errorf("drive.log holds\n%s\nwant it to say crew gave up on the reply to %s, since %s", log, c.comment, c.why)
			}
		})
	}
}

// A refusal GitHub may take back leaves the reply waiting, even one with the
// status of a refusal for good.
func TestARefusalThatMayPassLeavesTheReplyWaiting(t *testing.T) {
	for name, c := range map[string]struct {
		said   string
		locked bool
	}{
		"GitHub fails": {"gh: Bad Gateway (HTTP 502)", false},
		"it finds something else wrong with a short reply":    {"gh: Validation Failed (HTTP 422)", false},
		"crew's token can't post":                             {"gh: Resource not accessible by personal access token (HTTP 403)", false},
		"a rate limit, on a locked PR crew can still post on": {"gh: You have exceeded a secondary rate limit. (HTTP 403)", true},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := commentedPR(t)
			f.fakes.gh.Locked = c.locked
			f.fakes.gh.Refuses = func(string) string { return c.said }
			err := driver{Crew: f.Crew, task: task}.postReplies(repliesToAll())
			if err == nil || faultsIn(err) != nil || !strings.Contains(err.Error(), c.said) {
				t.Errorf("posting the replies = %v, want a wait that says %q", err, c.said)
			}
		})
	}
}

// Anyone can put a reply's tag in a comment on a public PR. Only the tag in a
// comment from crew's own account stands for crew's reply.
func TestATagInSomeoneElsesCommentIsNoReply(t *testing.T) {
	f, task, _ := commentedPR(t)
	f.fakes.gh.Comments = append(f.fakes.gh.Comments, fakeComment{ID: 12, Login: "stranger", Body: replyTag("comment 10")})
	if err := (driver{Crew: f.Crew, task: task}).postReplies([]worker.Reply{{Comment: "comment 10", Text: "Done."}}); err != nil {
		t.Fatal(err)
	}
	if last := f.fakes.gh.Comments[len(f.fakes.gh.Comments)-1]; !strings.Contains(last.Body, "Done.") {
		t.Errorf("the PR's last comment is %q, want crew's reply", last.Body)
	}
}

// GitHub takes a reply to a thread only under the comment that opened it. With
// that one deleted, the reply to another goes in the conversation.
func TestAReplyInAThreadWhoseFirstCommentIsGone(t *testing.T) {
	f, task, _ := commentedPR(t)
	f.driveTurns(t, task, takingTurns(t, func() string {
		f.fakes.gh.Inline = f.fakes.gh.Inline[1:]
		return returningAnswers()
	}))
	f.wantPosted(t, allPosted[0], "inline comment 11 in the conversation", allPosted[3])
}

// No reply is on the PR before origin's branch holds the round's commits.
func TestRepliesWaitForTheBranchOnOrigin(t *testing.T) {
	for name, block := range map[string]func(*testing.T, testCrew, gitRepo) (putRight func()){
		"nothing in the way":      nil,
		"origin refuses the push": func(t *testing.T, f testCrew, _ gitRepo) func() { return f.refusePushes(t) },
		"origin can't be reached": func(_ *testing.T, f testCrew, wt gitRepo) func() { cutOff(wt); return func() { f.reconnect(wt) } },
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := commentedPR(t)
			head, putRight := "", func() {}
			a := takingTurns(t, func() string {
				head = wt.commit("Rename it", "b.go", "package a\n")
				if block != nil {
					putRight = block(t, f, wt)
				}
				replies := repliesToAll()
				replyTo(replies, "inline comment 9").Commits = []worker.Commit{worker.Commit(head)}
				return returning(worker.Answered{Replies: replies})
			})
			f.fakes.gh.Posted = func() {
				if there := f.originsBranch(t); there != head {
					t.Errorf("a reply is on the PR with origin's branch at %s, want %s", there, head)
				}
			}
			if block != nil {
				f.driveTurns(t, task, a)
				f.wantPosted(t)
				putRight()
			}
			f.driveTurns(t, task, a)
			f.wantPosted(t, allPosted...)
		})
	}
}

// A reply names only the commits origin's branch holds: one that a rebase took
// off the branch while the reply waited isn't on GitHub.
func TestAReplyLeavesOutACommitOriginLacks(t *testing.T) {
	f, task, wt := commentedPR(t)
	held := wt.git("rev-parse", "HEAD")
	gone := wt.commit("Rename it", "b.go", "package a\n")
	wt.git("reset", "-q", "--hard", held)
	d := driver{Crew: f.Crew, task: task}
	if err := d.postReplies([]worker.Reply{{Comment: "comment 10", Text: "Done.", Commits: []worker.Commit{worker.Commit(gone), worker.Commit(held)}}}); err != nil {
		t.Fatal(err)
	}
	if got, want := f.fakes.gh.Comments[1].Body, "Done.\n\nChanged in "+held+".\n"; !strings.Contains(got, want) {
		t.Errorf("the reply is\n%s\nwant it to hold %q", got, want)
	}
}

// A return crew refuses, for a commit the branch doesn't hold, posts none of its
// replies: only the next return's are on the PR.
func TestARefusedReturnPostsNoReply(t *testing.T) {
	f, task, _ := commentedPR(t)
	missing := strings.Repeat("a", 40)
	calls := f.driveTurns(t, task, takingTurns(t, func() string {
		replies := repliesToAll()
		replyTo(replies, "comment 10").Commits = []worker.Commit{worker.Commit(missing)}
		return returning(worker.Answered{Replies: replies})
	}, func() string {
		f.wantPosted(t)
		return returningAnswers()
	}))
	f.wantPosted(t, allPosted...)
	if want := "it names commit " + missing; len(calls) != 2 || !strings.Contains(calls[1].Prompt, want) {
		t.Errorf("crew made %d calls, want a second one told %q", len(calls), want)
	}
}

func TestRepliesTurnedOffPostNothing(t *testing.T) {
	f, task, _ := commentedPR(t)
	f.setting(t, "REPLY_TO_THREADS=no")
	f.driveTurns(t, task, takingTurns(t, returningAnswers))
	f.wantPosted(t)
	wantSteps(t, task, "answering 1", "handing-over", "with-user")
}

// crew feedback, reading the whole PR again, finds nothing new in crew's replies.
func TestFeedbackReadsNoPostedReply(t *testing.T) {
	f, task, _ := commentedPR(t)
	f.driveTurns(t, task, takingTurns(t, returningAnswers))
	f.wantPosted(t, allPosted...)
	if err := cmdFeedback(f.Crew, []string{testTask, "--since", "1970-01-01T00:00:00Z"}); exitCode(err) != 3 {
		t.Errorf("crew feedback = %v, want exit 3 for nothing new", err)
	}
	rounds, err := task.ReviewRounds()
	if err != nil {
		t.Fatal(err)
	}
	if len(rounds) != 1 {
		t.Errorf("the task holds %d rounds, want only the one the replies answer", len(rounds))
	}
}
