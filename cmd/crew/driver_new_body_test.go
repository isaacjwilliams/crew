package main

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A returnsBody is a task with an open PR, at a step whose call can give the PR a new
// body. turn is that call's turn: it does the step's work and returns body with it.
type returnsBody struct {
	f    testCrew
	task Task
	turn func(body string) string
	// gathers is whether the call gathers evidence, so it's made only when some isn't kept.
	gathers bool
	// then are the turns of the calls between that one and the hand-over.
	then []func() string
}

// returningBodies are the ways a call comes to return a new body.
var returningBodies = map[string]func(t *testing.T) returnsBody{
	"a comment asks for it": func(t *testing.T) returnsBody {
		f, task, _ := withUserTask(t)
		commented(t, task, 1, convo("5", "Say how many rows a page has."))
		return returnsBody{f: f, task: task, turn: func(body string) string {
			return returning(worker.Answered{Replies: repliesTo("5"), PRBody: body})
		}}
	},
	"a comment's change": func(t *testing.T) returnsBody {
		f, task, wt := withUserTask(t)
		commented(t, task, 1, convo("5", "Make a page 100 rows."))
		return returnsBody{f: f, task: task, turn: func(body string) string {
			wt.commit("Page by 100", "page.go", "package a\n")
			return returning(worker.Answered{Replies: repliesTo("5"), PRBody: body})
		}}
	},
	"a red-CI fix": func(t *testing.T) returnsBody {
		f, task, wt, red := redTask(t)
		return returnsBody{f: f, task: task, turn: func(body string) string {
			fix := shortSHA(wt.commit("Page by 100", "page.go", "package a\n"))
			return returning(worker.CIExplained{Commits: []worker.RedCommit{unsortedOn(red, fix)}, PRBody: body})
		}}
	},
	"a review fix": func(t *testing.T) returnsBody {
		f, task, wt := addressingTask(t, nil, Finding{Reviewer: reviewerClaude, Severity: SeverityNitpick, Title: "Pages are small"})
		return returnsBody{f: f, task: task, turn: func(body string) string {
			r := withOutcomes(agrees(SeverityNitpick, OutcomeFixed, inCommits(wt.commit("Page by 100", "page.go", "package a\n"))))
			r.PRBody = body
			return returning(r)
		}}
	},
	"a security fix": func(t *testing.T) returnsBody {
		f, task, wt := securityTask(t)
		add(t, task, Record{Payload: &SecurityFindings{Findings: []string{"a.go:1: a page has no limit"}}})
		f.enter(t, task, worker.AddressingSecurity{})
		return returnsBody{f: f, task: task, turn: func(body string) string {
			fix := worker.Commit(wt.commit("Page by 100", "page.go", "package a\n"))
			return returning(worker.SecurityAddressed{
				Addressed: worker.Addressed{Taken: []worker.Taken{{Finding: 1, Commit: fix}}, Declined: []worker.Declined{}},
				PRBody:    body,
			})
		}}
	},
	"a settled merge of the base": func(t *testing.T) returnsBody {
		nothingLeftRunning(t)
		f, task, _ := withUserTask(t)
		conflictingBase(t, f)
		conflictRound(t, task, 1, "main")
		return returnsBody{f: f, task: task, turn: f.settlesWithBody(t, task)}
	},
	"a settled restack": func(t *testing.T) returnsBody {
		f, task := baseCheckedTask(t, true)
		squashedDifferently(t, f)
		f.enter(t, task, worker.WithUser{})
		return returnsBody{f: f, task: task, turn: f.settlesWithBody(t, task)}
	},
	"an evidence run": func(t *testing.T) returnsBody {
		f, task, wt := gatheringTask(t)
		f.set(t, task, "auto_review", "no") // so the hand-over is next
		return returnsBody{f: f, task: task, gathers: true, turn: func(body string) string {
			return returning(worker.Gathered{Evidence: checked(wt.git("rev-parse", "HEAD")), PRBody: body})
		}}
	},
}

// keepsItsEvidence gives the task evidence for each criterion on its branch as it is
// now, and has the judge keep all of it whatever changes, so no call gathers it again.
func (f testCrew) keepsItsEvidence(t *testing.T, task Task) {
	t.Helper()
	for _, e := range recorded(evidenceOn(gitRepo{t, f.worktree()}.git("rev-parse", "HEAD"))) {
		add(t, task, Record{Payload: &e})
	}
	f.unlock()
	f.judging(map[string]string{"It pages.": skipped, "It sorts.": skipped, "User check: it looks right.": skipped})
}

// The new body a call returns is on the PR once the task is handed over, also when all
// its evidence is kept, so that no call gathers it on the way.
func TestTheNextHandOverWritesTheNewBody(t *testing.T) {
	for way, comesToIt := range returningBodies {
		t.Run(way, func(t *testing.T) {
			s := comesToIt(t)
			if !s.gathers {
				s.f.keepsItsEvidence(t, s.task)
			}
			s.handsOverNewBody(t, takingTurns(t, func() string { return s.turn(newBody) }))
		})
	}
}

// An evidence run on the way to the hand-over leaves the new body as it was returned.
func TestAnEvidenceRunKeepsTheNewBody(t *testing.T) {
	s := returningBodies["a comment's change"](t)
	s.handsOverNewBody(t, takingTurns(t, func() string { return s.turn(newBody) }, gathersHere(gitRepo{t, s.f.worktree()})))
}

// handsOverNewBody drives the task with turns until it's handed over, and checks that the
// PR has newBody.
func (s returnsBody) handsOverNewBody(t *testing.T, turns *watchedAgent) {
	t.Helper()
	s.f.driveTurns(t, s.task, turns)
	if at := lastStep(t, s.task); at != "with-user" {
		t.Errorf("the task is at %s, want it handed over", at)
	}
	if got, want := s.f.fakes.gh.PRs[0].Body, attribution+"\n\n"+newBody+"\n"; !strings.HasPrefix(got, want) {
		t.Errorf("the PR's body is\n%s\nwant it to start\n%s", got, want)
	}
}

// refusedFor has the task's call return body, and gives why crew refused it. The refused
// call puts no body on record.
func (s returnsBody) refusedFor(t *testing.T, body string) string {
	t.Helper()
	before := len(recordsAfter(t, s.task, 0))
	s.f.driveTurns(t, s.task, takingTurns(t, func() string { return s.turn(body) }))
	for _, r := range recordsAfter(t, s.task, before) {
		if r.PRBody() != nil {
			t.Errorf("crew recorded the refused body, %.80q", r.PRBody().Text)
		}
	}
	return strings.Join(s.refusals(t), "\n")
}

// Every step that can return a new body has it checked. TestCheckNewBody has each reason
// to refuse one.
func TestANewBodyIsCheckedWhicheverStepReturnsIt(t *testing.T) {
	for way, comesToIt := range returningBodies {
		t.Run(way, func(t *testing.T) {
			if got, want := comesToIt(t).refusedFor(t, " \n"), "the PR's new body (pr_body) is blank: give the whole body, or leave it out"; got != want {
				t.Errorf("crew refused a blank body for %q, want %q", got, want)
			}
		})
	}
}

// A PR that isn't open yet has no body to replace.
func TestAnEvidenceRunGivesNoNewBodyBeforeThePR(t *testing.T) {
	s := returningBodies["an evidence run"](t)
	s.f.set(t, s.task, "pr", "")
	if got, want := s.refusedFor(t, newBody), "it gives the PR a new body (pr_body), but the PR isn't open yet: the step that opens it writes one"; got != want {
		t.Errorf("crew refused the return for %q, want %q", got, want)
	}
}

// A new body has to change the one on record, and leave out an Evidence section of
// its own; a heading in a fenced block is an example, not a section. The tier may
// have changed since the call was told of it, so crew takes a body that gives the
// old one. A project that follows its repo's PR conventions has no tier in its PRs,
// and may have an Evidence section of its own.
func TestCheckNewBody(t *testing.T) {
	const (
		same     = "the PR's new body (pr_body) is the one already on record, so it fixes nothing: change it, or settle what it was for without one"
		blank    = "the PR's new body (pr_body) is blank: give the whole body, or leave it out"
		evidence = "\n\n## Evidence\n\n- Ran it.\n"
	)
	withRisk := PRBody{Text: "Pages.\n\n## Risk\n\nLow risk: approve from the evidence.", TierLine: RiskLow.PRLine()}
	lowRisk := "Pages, 50 at a time.\n\n## Risk\n\nLow risk: approve from the evidence."
	for name, c := range map[string]struct {
		conventions string
		on          PRBody
		body, why   string
	}{
		"the tier it was told": {"crew", withRisk, lowRisk, ""},
		"no tier in its Risk section": {"crew", withRisk, "High risk: read the diff; security review ran.\n\n## Risk\n\nNone.",
			`the PR's new body (pr_body) leaves out crew's sentence on the task's risk tier: open its Risk section with "High risk: read the diff; security review ran."`},
		"no tier, where crew wrote none":               {"crew", PRBody{Text: bodyOnRecord}, newBody, ""},
		"blank":                                        {"crew", withRisk, " \n", blank},
		"the one on record, but for crew's line":       {"crew", PRBody{Text: bodyOnRecord}, attributed(bodyOnRecord), same},
		"an Evidence section":                          {"crew", withRisk, lowRisk + evidence, "the PR's new body (pr_body) has an ## Evidence section of its own: leave it out, since crew hand-over adds the Evidence list from the recorded evidence"},
		"an Evidence section, with CRLF lines":         {"crew", withRisk, strings.ReplaceAll(lowRisk+evidence, "\n", "\r\n"), "the PR's new body (pr_body) has an ## Evidence section of its own: leave it out, since crew hand-over adds the Evidence list from the recorded evidence"},
		"an Evidence heading in a fenced block":        {"crew", withRisk, lowRisk + "\n\n```\n## Evidence\n```", ""},
		"the repo's conventions":                       {"repo", PRBody{Text: bodyOnRecord}, newBody + evidence, ""},
		"the repo's conventions, blank":                {"repo", PRBody{Text: bodyOnRecord}, " \n", blank},
		"the repo's conventions, the one on record":    {"repo", PRBody{Text: bodyOnRecord}, bodyOnRecord, same},
		"no body on record, as from an old crew's PRs": {"crew", PRBody{}, newBody, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.setting(t, "PR_CONVENTIONS="+c.conventions)
			task := f.task(t, "pr: "+testPR, "risk: high") // raised since the body was written
			var records []Record
			if c.on.Text != "" {
				records = []Record{{Payload: &c.on}}
			}
			var whys []string
			if c.why != "" {
				whys = []string{c.why}
			}
			wantRefusal(t, driver{Crew: f.Crew, task: task}.checkNewBody(records, c.body), whys...)
		})
	}
}

// The length crew judges is that of the body the next hand-over sends GitHub: with the
// evidence returned beside it, and what no review has read once the call's work is in.
// That's the task's own work alone: a restack's new base may bring commits too.
func TestANewBodyMayBeAsLongAsGitHubTakes(t *testing.T) {
	for name, c := range map[string]struct {
		way, conventions string
		holds            string // what crew adds to the body, besides its own line
		reviewed         bool   // whether a review had read the branch as it was
	}{
		"evidence returned beside it":    {way: "an evidence run", conventions: "crew", holds: "go test -run Page: ok"},
		"a fix no review has read":       {way: "a review fix", conventions: "crew", holds: "[nitpick] Pages are small"},
		"a restack a review came before": {way: "a settled restack", conventions: "crew", reviewed: true},
		"the repo's own PR conventions":  {way: "an evidence run", conventions: "repo"},
	} {
		t.Run(name, func(t *testing.T) {
			s := returningBodies[c.way](t)
			s.f.setting(t, "PR_CONVENTIONS="+c.conventions)
			if !s.gathers {
				s.f.keepsItsEvidence(t, s.task)
			}
			if c.reviewed {
				ranReviews(t, s.task, gitRepo{t, s.f.worktree()}, 1)
				s.then = append(s.then, replies(returning(verdict(false))))
			}
			// The first refusal says how long the PR's body would be, so the call then knows
			// the longest that fits. It tries one character more before it returns that.
			var result string
			var fits int
			returns := func(length int) string {
				return strings.Replace(result, "BODY", strings.Repeat("é", length), 1)
			}
			turns := append([]func() string{
				func() string { result = s.turn("BODY"); return returns(65536) },
				func() string { fits = 2*65536 - s.lengthRefused(t); return returns(fits + 1) },
				func() string { return returns(fits) },
			}, s.then...)
			s.f.driveTurns(t, s.task, takingTurns(t, turns...))
			if got := s.lengthRefused(t); got != 65537 {
				t.Errorf("crew measured the PR's body at %d characters with one more than fits, want 65537", got)
			}
			body := s.f.fakes.gh.PRs[0].Body
			if got := utf8.RuneCountInString(body); got != 65536 {
				t.Errorf("the longest body GitHub takes leaves the PR's at %d characters, want 65536", got)
			}
			if !strings.Contains(body, c.holds) {
				t.Errorf("the PR's body lacks %q", c.holds)
			}
		})
	}
}

// refusals are why crew refused each of the task's returns, in order.
func (s returnsBody) refusals(t *testing.T) (whys []string) {
	t.Helper()
	for _, r := range recordsAfter(t, s.task, 0) {
		if end := r.CallEnded(); end != nil && end.Outcome == callRefused {
			whys = append(whys, end.Why)
		}
	}
	return whys
}

// lengthRefused is how long crew said the PR's body would be when it last refused one.
func (s returnsBody) lengthRefused(t *testing.T) (length int) {
	t.Helper()
	refusals := s.refusals(t)
	const says = "with what crew adds to it, the PR's new body (pr_body) makes a body %d characters long, and GitHub takes 65536: shorten it, or ask a question when the recorded evidence leaves it too little room"
	if len(refusals) == 0 {
		t.Fatal("crew refused no body")
	}
	last := refusals[len(refusals)-1]
	if _, err := fmt.Sscanf(last, says, &length); err != nil {
		t.Fatalf("crew refused the body for %q, want it to say %q", last, says)
	}
	return length
}

// With no body on record, the call is told what to start a new one from.
func TestPRBodyToldWithNoneOnRecord(t *testing.T) {
	told, err := prBodyTold(newTestCrew(t, "git").task(t, "pr: "+testPR))
	if err != nil {
		t.Fatal(err)
	}
	if want := "The PR has no body on record. Start a new one from the PR's own on GitHub, without the parts named at the end of this section."; !strings.Contains(told, want) {
		t.Errorf("the call is told %q, want it to hold %q", told, want)
	}
}

// Each step that can return a new body is given the one on record, and what crew refuses.
func TestAStepThatCanReturnANewBodyIsToldOfTheOldOne(t *testing.T) {
	f, task, _ := addressingTask(t, nil, everyKind...)
	add(t, task, Record{Payload: &PRBody{Text: attributed("Adds paging.\n\nLow risk.")}})
	for _, step := range []worker.Caller{worker.Answering{}, worker.FixingCI{}, worker.AddressingReview{}, worker.AddressingSecurity{}, worker.Resolving{}, worker.ResolvingRestack{}, worker.GatheringEvidence{}} {
		prompt := f.stepPrompt(t, task, step)
		for _, want := range []string{"\n\n> Adds paging.\n> \n> Low risk.\n\n", "takes 65536 characters"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("%s's prompt lacks %q", step.Name(), want)
			}
		}
	}
}
