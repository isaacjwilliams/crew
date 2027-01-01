package main

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A pr-open task with nothing in its PR's way: synced, reviewed, on main, with a
// clean PR whose checks pass.
var (
	clearTask = map[string]string{
		"status": "pr-open", "risk": "low", "base": "main", "branch": "agent/task",
		"pr": "https://github.com/o/r/pull/7", "pr_state": "open",
	}
	clearBody = "## Open questions\n\n## Evidence\n\n## Log\n"
	reviewed  = testReview{"2026-11-20 10:00", nil, nil}
	clearPR   = gitHubPR{State: "OPEN", Base: "main", CI: ciPassing, MergeState: "CLEAN"}
)

// mergeTask writes a task file in project p of a ledger at dir, from its front
// matter and its body.
func mergeTask(t *testing.T, dir, name string, fields map[string]string, body string) Task {
	t.Helper()
	front := "id: " + name + "\n"
	for _, k := range slices.Sorted(maps.Keys(fields)) {
		front += k + ": " + fields[k] + "\n"
	}
	p := filepath.Join(dir, "projects", "p", "tasks", name+".md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeLedgerFormat(filepath.Join(dir, "projects", "p")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("---\n"+front+"---\n# "+name+"\n\n"+body), 0o644); err != nil {
		t.Fatal(err)
	}
	return Task{Doc{Path: p}}
}

func TestMergeCheck(t *testing.T) {
	repo := stackRepo(t, "agent/task", "agent/parent")
	// Review 2 of a task, after reviewed, with a should-fix finding for each
	// outcome given.
	review2 := func(findings ...testFinding) []testReview {
		r := testReview{"2026-11-20 11:00", nil, nil}
		for i, f := range findings {
			f.Finding = Finding{Severity: SeverityShouldFix, Title: fmt.Sprint("f", i+1)}
			r.findings = append(r.findings, f)
		}
		return []testReview{reviewed, r}
	}
	// Each way an outcome leaves a finding for the user, and each of them as the
	// user decided it.
	var leftForUser, decided []testFinding
	for _, o := range []string{
		"left for the user",
		"left for the user: its fix would cross acceptance criterion 2",
		"left for the user: pre-existing, a day's work; proposal 013-h.md",
		"left for the user: verdict changed since review 1",
		"left for the user: still open from review 1",
		"left for the user: every deploy fails until the migration runs",
		"left for the user: a day's work, all in the parser",
	} {
		leftForUser = append(leftForUser, testFinding{outcome: o})
		decided = append(decided, testFinding{outcome: o, decision: "no change"})
	}
	// A fix that found old instances is fixed, and not left for the user.
	fixed := []testFinding{{outcome: "fixed in abc1234"}, {outcome: "fixed in abc1234; left for the user: also at the fork point, a.go:3"}}
	decisions := "## Decisions\n- 2026-11-20 — Keep the old flag. (user)\n- 2026-11-20 — Automated review 2, finding 1: no change. (user)\n\n"
	comment := &Round{Number: 1, Comments: []UserComment{convo("5", "Rename it.")}}
	answered, withYou := &Stepped{Step: worker.Answering{}.Name(), Move: "Comments", Round: 1}, &Stepped{Step: worker.WithUser{}.Name(), Move: "HandedOver"}
	for _, tc := range []struct {
		name       string
		fields     map[string]string // over clearTask's; an empty value removes the key
		body       string            // in place of clearBody
		reviews    []testReview      // recorded in place of reviewed
		unreviewed bool              // no review recorded
		pr         func(*gitHubPR)   // changes clearPR
		unread     bool              // GitHub didn't answer
		unasked    bool              // GitHub wasn't asked for the PR
		call       taskCall
		elsewhere  bool              // another machine runs the crew
		unbranch   bool              // the branches haven't been read yet
		asks       bool              // the task has an open question
		unformed   bool              // the project's ledger isn't migrated
		settings   map[string]string // over AUTO_REVIEWS=2, DEFAULT_BRANCH=main
		parent     string            // the status of 020-parent, on branch agent/parent
		reparent   string            // 020-parent's status by the time the report is built, after the branches were read
		recorded   string            // a security review recorded through crew
		driven     []Payload         // what's on record since its driver first put it with the user
		want       string
	}{
		{name: "nothing in the way", want: "can merge"},
		{name: "worker busy", call: taskCall{state: callAtWork}, want: "not yet: worker busy"},
		{name: "worker's turn over, with background work running", call: taskCall{state: callIdle}, want: "can merge"},
		{name: "review round not sent", fields: map[string]string{"review_rounds": "2", "last_round_sent": "1"}, want: "not yet: round 2 not sent yet"},
		{name: "a driver's rounds, one not taken up", fields: map[string]string{"review_rounds": "2"}, driven: []Payload{comment, answered, withYou, &Round{Number: 2, RedCI: RedCI{Head: "aaa1111", Checks: []string{"test"}}}}, want: "not yet: round 2 not sent yet"},
		{name: "a driver's rounds, two not taken up", fields: map[string]string{"review_rounds": "3"}, driven: []Payload{comment, answered, withYou, &Round{Number: 2, RedCI: RedCI{Head: "aaa1111", Checks: []string{"test"}}}, &Round{Number: 3, RedCI: RedCI{Head: "aaa1111", Checks: []string{"test"}}}}, want: "not yet: rounds 2 to 3 not sent yet"},
		{name: "GitHub still checking for conflicts", pr: func(p *gitHubPR) { p.Mergeable = mergeableUnknown }, want: "not yet: GitHub still checking for conflicts"},
		{name: "CI running", pr: func(p *gitHubPR) { p.CI = ciRunning }, want: "not yet: CI running"},
		{name: "automated review due", unreviewed: true, want: "not yet: no automated review yet"},
		{name: "automated review off for the task", fields: map[string]string{"auto_review": "no"}, unreviewed: true, want: "can merge"},
		{name: "automated review off for the project", settings: map[string]string{"AUTO_REVIEWS": "0"}, unreviewed: true, want: "can merge"},
		{name: "parent merged, still the base", fields: map[string]string{"base": "agent/parent"}, parent: "merged", want: "not yet: needs restack: 020-parent merged"},
		{name: "parent merged since the branches were read", fields: map[string]string{"base": "agent/parent"}, parent: "pr-open", reparent: "merged", want: "not yet: branches not read yet"},
		{name: "PR targets another branch", pr: func(p *gitHubPR) { p.Base = "agent/old" }, want: "not yet: PR targets agent/old, not main"},
		{name: "stacked on an unmerged task", fields: map[string]string{"base": "agent/parent"}, parent: "pr-open", pr: func(p *gitHubPR) { p.Base = "agent/parent" }, want: "not yet: stacked on 020"},
		{name: "based on another branch", fields: map[string]string{"base": "release"}, pr: func(p *gitHubPR) { p.Base = "release" }, want: "not yet: based on release, not main"},
		{name: "conflicts", pr: func(p *gitHubPR) { p.Mergeable = conflicting }, want: "not yet: conflicts with main"},
		{name: "behind its base, which the branch rules want it up to date with", pr: func(p *gitHubPR) { p.MergeState = "BEHIND" }, want: "not yet: behind main"},
		{name: "CI failing", pr: func(p *gitHubPR) { p.CI = ciFailing }, want: "not yet: CI failing"},
		{name: "CI cancelled", pr: func(p *gitHubPR) { p.CI = ciCancelled }, want: "not yet: CI cancelled"},
		{name: "no checks", pr: func(p *gitHubPR) { p.CI = "" }, want: "can merge"},
		{name: "draft", pr: func(p *gitHubPR) { p.Draft = true }, want: "not yet: draft"},
		{name: "changes requested", pr: func(p *gitHubPR) { p.ReviewDecision = "CHANGES_REQUESTED" }, want: "not yet: changes requested"},
		{name: "high risk without its security review", fields: map[string]string{"risk": "high"}, want: "not yet: no security review yet"},
		{name: "high risk with its security review", fields: map[string]string{"risk": "high"}, recorded: "Nothing found.", want: "can merge"},
		{name: "open question", asks: true, want: "not yet: 1 open question(s)"},
		{name: "a question typed into the file by hand", body: "## Open questions\n- [ ] Which way?\n\n## Log\n", want: "can merge"},
		{name: "ledger not migrated, so its questions and reviews can't be read", unformed: true, want: "not yet: questions: p's ledger isn't migrated to this crew's records yet: run crew migrate; automated reviews: p's ledger isn't migrated to this crew's records yet: run crew migrate"},
		{name: "ledger not migrated, so a high-risk task's security review can't be read", unformed: true, fields: map[string]string{"risk": "high"}, recorded: "Nothing found.", want: "not yet: questions: p's ledger isn't migrated to this crew's records yet: run crew migrate; automated reviews: p's ledger isn't migrated to this crew's records yet: run crew migrate; security review: p's ledger isn't migrated to this crew's records yet: run crew migrate"},
		// Until crew migrate, the merge check asks the user to look rather than count none.
		{name: "ledger not migrated, with findings left for the user", unformed: true, reviews: review2(leftForUser...), want: "not yet: questions: p's ledger isn't migrated to this crew's records yet: run crew migrate; automated reviews: p's ledger isn't migrated to this crew's records yet: run crew migrate"},
		{name: "review required", pr: func(p *gitHubPR) { p.ReviewDecision, p.MergeState = "REVIEW_REQUIRED", "BLOCKED" }, want: "not yet: review required"},
		{name: "blocked on GitHub for a reason crew can't name", pr: func(p *gitHubPR) { p.MergeState = "BLOCKED" }, want: "not yet: blocked by a branch rule on GitHub"},
		{name: "blocked on GitHub, with a reason crew names", pr: func(p *gitHubPR) { p.CI, p.MergeState = ciRunning, "BLOCKED" }, want: "not yet: CI running"},
		{name: "GitHub unread, changes requested when last synced", unread: true, fields: map[string]string{"pr_state": "open, changes requested"}, want: "not yet: changes requested (couldn't read GitHub; as of the last sync)"},
		{name: "a call open on another machine", call: taskCall{state: callUnseen}, want: "not yet: worker can't be seen from this machine"},
		{name: "another machine runs the crew, with no call open in the ledger here", elsewhere: true, want: "not yet: worker can't be seen from this machine"},
		{name: "another machine runs the crew, and GitHub blocks the PR for a reason crew can't name", elsewhere: true, pr: func(p *gitHubPR) { p.MergeState = "BLOCKED" }, want: "not yet: blocked by a branch rule on GitHub; worker can't be seen from this machine"},
		{name: "branches not read yet", unbranch: true, fields: map[string]string{"base": "agent/parent"}, parent: "pr-open", pr: func(p *gitHubPR) { p.Base = "agent/parent" }, want: "not yet: branches not read yet; stacked on 020"},
		{name: "branches not read yet, with nothing for git to say", unbranch: true, want: "can merge"},
		{name: "several, soonest to clear first", call: taskCall{state: callAtWork}, pr: func(p *gitHubPR) { p.Draft, p.CI = true, ciFailing }, want: "not yet: worker busy; CI failing; draft"},
		{name: "findings left for the user", reviews: review2(slices.Concat(leftForUser, fixed)...), want: "can merge, 7 finding(s) left for you"},
		{name: "findings left for the user, some decided", reviews: review2(slices.Concat(leftForUser, decided, fixed)...), want: "can merge, 7 finding(s) left for you"},
		{name: "every finding left for the user decided", reviews: review2(slices.Concat(decided, fixed)...), want: "can merge"},
		{name: "a finding decided under Decisions, with no decision recorded on it", body: decisions + "## Log\n", reviews: review2(leftForUser[:2]...), want: "can merge, 2 finding(s) left for you"},
		{name: "findings left for the user, and in the way", reviews: review2(leftForUser...), pr: func(p *gitHubPR) { p.Draft = true }, want: "not yet: draft"},
		{name: "merged on GitHub", pr: func(p *gitHubPR) { p.State, p.Draft = "MERGED", true }, want: "merged on GitHub"},
		{name: "closed on GitHub", pr: func(p *gitHubPR) { p.State = "CLOSED" }, want: "closed on GitHub"},
		{name: "GitHub unread, clear when last synced", unread: true, want: "can merge (couldn't read GitHub; as of the last sync)"},
		{name: "GitHub unread, mergeable unknown when last synced", unread: true, fields: map[string]string{"mergeable": "unknown"}, want: "not yet: GitHub still checking for conflicts (couldn't read GitHub; as of the last sync)"},
		{name: "GitHub unread, draft and failing when last synced", unread: true, fields: map[string]string{"pr_state": "draft, approved", "ci_state": "failing"}, want: "not yet: CI failing; draft (couldn't read GitHub; as of the last sync)"},
		{name: "GitHub unread, behind when last synced", unread: true, fields: map[string]string{"merge_state": "behind"}, want: "not yet: behind main (couldn't read GitHub; as of the last sync)"},
		{name: "GitHub unread, blocked when last synced", unread: true, fields: map[string]string{"merge_state": "blocked"}, want: "not yet: blocked by a branch rule on GitHub (couldn't read GitHub; as of the last sync)"},
		{name: "GitHub unread, never synced", unread: true, fields: map[string]string{"pr_state": ""}, want: "not yet: couldn't read the PR on GitHub, and crew sync hasn't recorded it yet"},
		{name: "GitHub not asked for the PR yet", unasked: true, want: "not yet: PR not read on GitHub yet"},
		{name: "no PR", fields: map[string]string{"pr": ""}, want: "not yet: no PR"},
		{name: "not pr-open", fields: map[string]string{"status": "working"}, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			fields := maps.Clone(clearTask)
			for k, v := range tc.fields {
				if v == "" {
					delete(fields, k)
				} else {
					fields[k] = v
				}
			}
			body := cmp.Or(tc.body, clearBody)
			task := mergeTask(t, dir, "021-task", fields, body)
			switch {
			case tc.reviews != nil:
				recordReviews(t, task, tc.reviews...)
			case !tc.unreviewed:
				recordReviews(t, task, reviewed)
			}
			if tc.recorded != "" {
				r := newRecord("crew record-security-review", nil)
				r.Payload = &SecurityReview{Findings: tc.recorded}
				if err := task.AddRecords(r); err != nil {
					t.Fatal(err)
				}
			}
			if tc.driven != nil {
				for _, p := range append([]Payload{withYou}, tc.driven...) {
					add(t, task, Record{Payload: p})
				}
			}
			if tc.asks {
				opened(t, task, Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: "Which way?"})
			}
			if tc.unformed {
				os.Remove(ledgerFormatPath(filepath.Join(dir, "projects", "p")))
			}
			if tc.parent != "" {
				mergeTask(t, dir, "020-parent", map[string]string{"status": tc.parent, "base": "main", "branch": "agent/parent"}, "## Log\n")
			}
			settings := Settings{"AUTO_REVIEWS": "2", "DEFAULT_BRANCH": "main"}
			maps.Copy(settings, tc.settings)
			pr := clearPR
			if tc.pr != nil {
				tc.pr(&pr)
			}
			c := &Crew{Home: dir}
			writeFile(t, c, "REPO="+repo+"\n", "projects", "p", "project.env")
			if tc.elsewhere {
				writeFile(t, c, "laptop\n", "host")
			}
			reads := statusReads{branches: c.readBranches([]string{"p"})}
			if tc.reparent != "" {
				mergeTask(t, dir, "020-parent", map[string]string{"status": tc.reparent, "base": "main", "branch": "agent/parent"}, "## Log\n")
			}
			if tc.unbranch {
				reads.branches = nil
			}
			s := &statusView{Crew: c, reads: reads, settings: settings, prs: map[string]prRead{}}
			s.branches = s.Crew.branches("p")
			switch {
			case tc.unread:
				s.prs[task.PR()] = prRead{err: errors.New("gh: no answer")}
			case !tc.unasked:
				s.prs[task.PR()] = prRead{pr: pr}
			}
			got := ""
			if m := s.mergeCheck(task, tc.call); m != nil {
				got = m.wording().text
			}
			if got != tc.want {
				t.Errorf("merge check = %q, want %q", got, tc.want)
			}
		})
	}
}

// syncedPR reads back what record wrote.
func TestSyncedPRReadsBackWhatSyncRecorded(t *testing.T) {
	for _, pr := range []gitHubPR{
		{State: "OPEN", ReviewDecision: "APPROVED", UpdatedAt: "2026-11-20T10:00:00Z", Base: "main", CI: ciPassing, MergeState: "CLEAN"},
		{State: "OPEN", Draft: true, ReviewDecision: "CHANGES_REQUESTED", Base: "agent/parent", CI: ciRunning, Mergeable: mergeableUnknown, MergeState: "BLOCKED"},
		{State: "OPEN", CI: ciFailing, Mergeable: conflicting, MergeState: "DIRTY"},
		{State: "OPEN", CI: ciPassing, MergeState: "BEHIND"},
		{State: "MERGED"},
	} {
		task := mergeTask(t, t.TempDir(), "001-task", map[string]string{"status": "pr-open"}, "## Log\n")
		pr.record(task)
		if got := syncedPR(task); got != pr {
			t.Errorf("recorded %+v, read back %+v", pr, got)
		}
	}
	if got := syncedPR(mergeTask(t, t.TempDir(), "001-task", nil, "## Log\n")); got.State != "" {
		t.Errorf("a task never synced reads back as %+v, want no state", got)
	}
}
