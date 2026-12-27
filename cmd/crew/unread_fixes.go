package main

// The fixes no automated review has read, which a hand-over names to the user: those
// made after the last review of the PR, for its findings or for a check that failed.

import (
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// recordsCommits says whether crew keeps the commits made in step on the move out of
// it: it does for the steps whose fixes a hand-over names while no review has read
// them. A fix for red CI or for the user's comments goes to the user without a review
// by design, so FixingCI and Answering aren't among them.
func recordsCommits(step worker.Step) bool {
	switch step.(type) {
	case worker.FixingEvidence, worker.AddressingReview, worker.AddressingSecurity:
		return true
	}
	return false
}

// committedIn are the commits made in the step the task is in, up to head, the
// branch's now: those past the head the step was entered at, oldest first. There are
// none to list when this clone lacks that head, as it can on another host.
func (d driver) committedIn(records []Record, head string) ([]SteppedCommit, error) {
	entered, _, err := stepIn(records)
	if err != nil {
		return nil, err
	}
	since := entered.Stepped().Head
	if !gitOK(d.task.Worktree(), "cat-file", "-e", since+"^{commit}") {
		d.warn("crew can't list the commits made in %s: this clone lacks %s, where it started", entered.Stepped().Step, shortSHA(since))
		return nil, nil
	}
	return d.ownCommits(since, head)
}

// ownCommits are the branch's own commits after since, up to head, oldest first:
// those it doesn't have from its base.
func (d driver) ownCommits(since, head string) ([]SteppedCommit, error) {
	wt := d.task.Worktree()
	out, err := git(wt, "log", "--reverse", "--format=%H%x00%s", since+".."+head)
	if err != nil {
		return nil, fmt.Errorf("crew couldn't list the commits made since %s: %w", since, err)
	}
	var commits []SteppedCommit
	for line := range strings.Lines(out) {
		sha, subject, _ := strings.Cut(strings.TrimRight(line, "\n"), "\x00")
		if !heldByBase(d.task, wt, sha) {
			commits = append(commits, SteppedCommit{sha, subject})
		}
	}
	return commits, nil
}

// An unreadPlace is where a hand-over names the fixes no review has read.
type unreadPlace int

const (
	inPRBody unreadPlace = iota
	inSummary
	inLeadsNews
)

// unreadPlaceFor is that place in p. A project that follows its repo's own PR
// conventions keeps them out of the body, where they'd look foreign. They go in the
// last pass's summary then, or to the lead when the project wants no summary.
func unreadPlaceFor(p *Project) unreadPlace {
	switch {
	case !p.FollowsRepoPRConventions():
		return inPRBody
	case p.PostsReviewSummary():
		return inSummary
	}
	return inLeadsNews
}

// unreadFixes are the fixes made since the PR's last automated review.
type unreadFixes struct {
	review int // the last review's number
	fixes  []unreadFix
	// diagnosis is why review didn't settle, when the last review's pass ran out of
	// budget while still fixing.
	diagnosis string
	// rebased: the branch no longer holds what the review read, or one of the fixes,
	// so their SHAs lead nowhere on the PR.
	rebased bool
}

// An unreadFix is a commit no review has read, and what it was for, if crew knows.
type unreadFix struct {
	SteppedCommit
	purposes []string
}

// unreadIn are the fixes that records say no automated review of t's PR has read. A
// review that no reviewer finished read nothing, so the one before it is the last. A
// PR no review has read has none of these: all of it is unread.
func unreadIn(t Task, records []Record) unreadFixes {
	reviews := map[string]AutomatedReview{} // by the review's record
	fixedFor := map[string][]string{}       // the findings each commit fixed, by its full SHA (branchHas)
	for _, r := range wholeReviews(records) {
		review := r.judged()
		reviews[r.ID] = review
		for _, f := range review.Findings {
			for _, c := range f.Outcome.Commits {
				fixedFor[string(c)] = append(fixedFor[string(c)], f.titleWithSeverity())
			}
		}
	}
	var last AutomatedReview
	var unread unreadFixes
	prevStep := ""    // the step a move left, which made the move's commits
	beforeChecks := 0 // how many fixes there were when checks last failed
	ordered := inOrder(records)
	for i, r := range ordered {
		if review, ok := reviews[r.ID]; ok && !review.noneReported() {
			last, unread, beforeChecks = review, unreadFixes{review: review.Number}, 0
		}
		s := r.Stepped()
		if s == nil {
			continue
		}
		if unread.review > 0 {
			for _, c := range s.Commits {
				unread.fixes = append(unread.fixes, unreadFix{c, whatFor(prevStep, fixedFor[c.Commit])})
			}
		}
		switch s.Move {
		case moveSomeFailed:
			beforeChecks = len(unread.fixes)
		case moveFixedOutsideCode: // its commits left the branch's own work as it was, so there's nothing to read
			unread.fixes = unread.fixes[:beforeChecks]
		case moveOutOfBudget: // the call it ends returned the diagnosis, which is kept nowhere else
			addressed, _, _ := lastResult[worker.ReviewAddressed](ordered[:i], worker.AddressingReview{})
			unread.diagnosis = addressed.Diagnosis
		}
		prevStep = s.Step
	}
	if len(unread.fixes) == 0 {
		return unreadFixes{}
	}
	// With no branch here to look at, as after crew cleanup, nothing says it was rebased.
	if head, err := branchHead(t); err == nil {
		lacks := func(commit string) bool { return !isAncestor(t.Worktree(), commit, head) }
		unread.rebased = lacks(last.Head) ||
			slices.ContainsFunc(unread.fixes, func(f unreadFix) bool { return lacks(f.Commit) })
	}
	return unread
}

// whatFor is what a commit made in the step with this name was for, given the
// findings it fixed.
func whatFor(step string, findings []string) []string {
	switch step {
	case worker.FixingEvidence{}.Name():
		return []string{"for a check that failed"}
	case worker.AddressingSecurity{}.Name():
		return []string{"for the security review"}
	}
	return findings
}

const (
	unreadHeading    = "No automated review read"
	diagnosisHeading = "Why review didn't settle"
)

func (u unreadFixes) any() bool { return len(u.fixes) > 0 }

// intro begins the list of the fixes.
func (u unreadFixes) intro() string {
	these, listed := "these fixes", "they're"
	if len(u.fixes) == 1 {
		these, listed = "this fix", "it's"
	}
	intro := fmt.Sprintf("No automated review has read %s, made after the last one (review %d).", these, u.review)
	if u.rebased {
		intro += fmt.Sprintf(" The branch has been rebased since, so %s listed without a commit ID.", listed)
	}
	return intro
}

// lines name each fix: its commit, unless a rebase has replaced it, and what it was for.
func (u unreadFixes) lines() []string {
	var lines []string
	for _, f := range u.fixes {
		line := f.Subject
		if !u.rebased {
			line = shortSHA(f.Commit) + " " + line
		}
		lines = append(lines, withWhy(line, strings.Join(f.purposes, "; ")))
	}
	return lines
}

// markdown tells of the fixes on the PR and in crew show, which each put a heading
// above it. The diagnosis is quoted, so no Markdown in it changes how the rest reads.
func (u unreadFixes) markdown() string {
	text := u.intro() + "\n\n- " + strings.Join(u.lines(), "\n- ")
	if u.diagnosis != "" {
		text += "\n\n**" + diagnosisHeading + "**\n\n" + blockquote(strings.TrimSpace(u.diagnosis))
	}
	return text
}

// news tells the lead of the fixes, on one line.
func (u unreadFixes) news() string {
	text := u.intro() + " " + strings.Join(u.lines(), "; ") + "."
	if u.diagnosis != "" {
		text += " " + diagnosisHeading + ": " + u.diagnosis
	}
	return oneLine(text)
}

func init() { registerView("## "+unreadHeading, withUnreadFixes) }

// withUnreadFixes shows the fixes no review has read, just before the Log.
func withUnreadFixes(t Task, ls []string) []string {
	records, err := t.Records()
	if err != nil {
		return ls // questionsNote says crew can't read them
	}
	unread := unreadIn(t, records)
	if !unread.any() {
		return ls
	}
	return withRecorded(ls, "## "+unreadHeading, strings.Split(unread.markdown(), "\n"), "")
}
