package main

// How a split asked for on the PR runs: a comment gets pieces proposed in its answer,
// and a later comment takes them (plans/worker-state-machine.md).

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A splitProposal is the pieces a call of Answering proposed, and the record of the
// call's end that holds them.
type splitProposal struct {
	worker.ProposedSplit
	end Record
}

// newestProposal is the last split a call of Answering proposed, or nil when none has.
func newestProposal(records []Record) *splitProposal {
	for _, returned := range slices.Backward(resultsOf[worker.Answered](records, worker.Answering{})) {
		if split := returned.result.Split; split != nil {
			return &splitProposal{*split, returned.end}
		}
	}
	return nil
}

// firstHandOver is when the task was first handed over with the pieces proposed, or
// zero when it hasn't been. The hand-over's news gives them (proposedNews).
func (p splitProposal) firstHandOver(records []Record) time.Time {
	ordered := inOrder(records)
	proposed := slices.IndexFunc(ordered, func(r Record) bool { return r.ID == p.end.ID })
	for _, r := range ordered[proposed:] {
		if handsOver(r) {
			return r.At
		}
	}
	return time.Time{}
}

// checkSplitAnswers checks what a return does about a split: a proposal answers a
// comment in hand with a plan that holds up, and a choice is a comment's that was made
// once the pieces proposed last had reached the user. Only one of them can be right,
// since pieces proposed now haven't reached anyone.
func checkSplitAnswers(d driver, records []Record, r worker.Answered) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if r.Split != nil && r.SplitChosen != "" {
		refuse("it both proposes a split (split) and takes one (split_chosen)")
	}
	if r.Split != nil {
		if commentInHand(records, r.Split.Comment) == nil {
			refuse("it proposes a split in answer to %q, which isn't the name of a comment listed (comment)", r.Split.Comment)
		}
		errs = append(errs, checkSplitPlan(d, records, r.Split.SplitPlan))
	}
	if r.SplitChosen != "" {
		proposal := newestProposal(records)
		if proposal == nil {
			refuse("split_chosen takes the pieces of a split, and none have been proposed. When a comment asks for a split, propose the pieces in split")
		}
		cm := commentInHand(records, r.SplitChosen)
		if cm == nil {
			refuse("split_chosen is %q, which isn't the name of a comment listed", r.SplitChosen)
		}
		// Whether the comment came after the pieces takes GitHub to say, so it's
		// asked only about a choice that holds up otherwise.
		if errors.Join(errs...) == nil {
			errs = append(errs, d.checkMadeAfter(records, *cm, *proposal))
		}
	}
	return errors.Join(errs...)
}

// checkMadeAfter fails when the comment was made before the pieces reached the user, in
// crew's reply on the PR or, with no reply there, in the hand-over: then it can't be
// about them. It fails with a wait when GitHub can't say.
func (d driver) checkMadeAfter(records []Record, cm commentInRound, p splitProposal) error {
	var onPR prComments
	if d.task.PR() != "" {
		var err error
		if onPR, err = d.readPRComments(); err != nil {
			return err
		}
	}
	reached := p.firstHandOver(records)
	if reply, there := onPR.replyTo(p.Comment); there {
		reached = reply.madeAt()
	}
	made := cm.RecordedAt
	if cm.Kind != passedOn {
		onGitHub, there := onPR.byKey[cm.key()]
		if !there {
			return fmt.Errorf("split_chosen says %s takes the pieces proposed, but it's no longer on the PR", cm.key())
		}
		made = onGitHub.madeAt()
	}
	if reached.IsZero() || !made.After(reached) {
		return fmt.Errorf("split_chosen says %s takes the pieces proposed, but it was made before they reached the user, so it can't be about them. Answer it as any other comment", cm.key())
	}
	return nil
}

// A commentInRound is one of the user's comments, and when its round was recorded:
// all that dates the words a lead passed on, which aren't on GitHub.
type commentInRound struct {
	UserComment
	RecordedAt time.Time
}

// commentInHand is the comment in hand with this key, or nil when none has it.
func commentInHand(records []Record, key string) *commentInRound {
	for _, round := range roundsInHand(records, worker.Answering{}) {
		for _, cm := range round.Comments {
			if cm.key() == key {
				return &commentInRound{cm, round.At}
			}
		}
	}
	return nil
}

// proposalText is how the user reads the pieces of plan, in crew's reply on the PR and
// in crew show. keep picks which of their commits it names.
func proposalText(plan worker.SplitPlan, keep func([]worker.Commit) []worker.Commit) string {
	recommends := map[worker.SplitChoice]string{worker.ChoseSplit: "I'd split it.", worker.ChoseReview: "I'd keep it as one PR."}
	text := []string{"What got in the way: " + oneLine(plan.InTheWay)}
	for i, piece := range plan.Pieces {
		var commits []string
		for _, commit := range keep(piece.Commits) {
			commits = append(commits, string(commit))
		}
		text = append(text, pieceText(i+1, piece, commits))
	}
	return strings.Join(append(text, recommends[plan.Recommends]+" To take these pieces, say so in a comment on this PR, with any change you'd like."), "\n\n")
}

// piecesProposed tells Answering's call the pieces proposed last, which a comment may
// take, and the comment they answered.
func piecesProposed(t Task) (string, error) {
	records, err := t.Records()
	if err != nil {
		return "", err
	}
	p := newestProposal(records)
	if p == nil {
		return "None.", nil
	}
	return "Proposed in answer to `" + p.Comment + "`:\n\n" + proposalText(p.SplitPlan, everyCommit), nil
}

// proposedNews ends the news of a hand-over with the pieces proposed since the one
// before, or is "" when none were. They may have reached the PR too: crew gives up on a
// reply GitHub never takes, and the words a lead passed on get none.
func proposedNews(t Task, records []Record) string {
	p := newestProposal(records)
	// The hand-over this news is of isn't on record yet: one that is came before it.
	if p == nil || !p.firstHandOver(records).IsZero() {
		return ""
	}
	var pieces []string
	for i, piece := range p.Pieces {
		pieces = append(pieces, fmt.Sprintf("%d. %s (%s)", i+1, oneLine(piece.Title), strings.TrimSuffix(oneLine(piece.Gives), ".")))
	}
	return fmt.Sprintf("; the split asked for is proposed as %d pieces: %s. `crew show %s` gives them whole, and the user takes them in a comment on the PR or through you (crew send-back)",
		len(pieces), strings.Join(pieces, ", "), t.ID())
}

// takenQuestion asks the lead to open the pieces proposed last, which the comment
// chosen takes, and to abandon the task. It quotes every comment in hand, that one
// first. The branch may have changed since the pieces were proposed, so it gives each
// piece's commits as the branch has them now, and names the work that no piece holds.
// checkSplitAnswers has seen that both the pieces and the comment are there.
func takenQuestion(d driver, chosen string) (Question, error) {
	records, err := d.task.Records()
	if err != nil {
		return Question{}, err
	}
	p, cm := newestProposal(records), commentInHand(records, chosen)
	commits, err := commitsNow(d.task, *p)
	if err != nil {
		return Question{}, fmt.Errorf("crew can't tell which of the branch's commits the pieces hold: %w", err)
	}

	open := fmt.Sprintf("The user takes these %d pieces in place of the branch. Open each as a task, and abandon this one.", len(p.Pieces))
	if d.task.PR() != "" {
		open += " Its PR, " + d.task.PR() + ", is the user's to close."
	}
	text := []string{open, "What the user said, " + quotedFrom(cm.UserComment)}
	// A change they want to the pieces may be in another comment, such as an inline one
	// beside the review that takes them.
	for _, round := range roundsInHand(records, worker.Answering{}) {
		for _, other := range round.Comments {
			if other.key() != chosen && other.Text != "" {
				text = append(text, "They also said, "+quotedFrom(other))
			}
		}
	}
	for i, piece := range p.Pieces {
		text = append(text, pieceText(i+1, piece, commits.ofPiece[i]))
	}
	if len(commits.inNone) > 0 {
		text = append(text, "The branch also holds work that's in none of the pieces. Give each of these commits to a piece too:\n    "+
			strings.Join(commits.inNone, "\n    ")+
			"\n  Of a merge, that's only what it changed itself: `git show --remerge-diff <commit>`.")
	}
	return Question{Kind: QuestionOpenPieces, Asker: "crew", For: leadOf(d.task), Text: strings.Join(text, "\n")}, nil
}

// quotedFrom is where the user made the comment, then what it says.
func quotedFrom(cm UserComment) string {
	from := "in " + cm.shownName()
	if cm.URL != "" {
		from += ", " + cm.URL
	}
	return from + ":\n" + cmp.Or(blockquote(cm.Text), "(nothing)")
}

// branchCommits are lines that name the branch's commits as it is now: those of
// each piece of a split, and those of its own that no piece holds.
type branchCommits struct {
	ofPiece [][]string
	inNone  []string
}

// commitsNow finds the commits of p's pieces on t's branch now. A rebase since may have
// given one another SHA, and it's found by what it changes. One that's no longer there,
// since a rebase changed or dropped it, is named by its subject alone, or only counted
// when git no longer has it.
func commitsNow(t Task, p splitProposal) (branchCommits, error) {
	wt := t.Worktree()
	var proposedOn []Patch
	if head := p.end.CallEnded().Head; hasCommit(wt, head) {
		var err error
		if proposedOn, err = ownPatches(t, head); err != nil {
			return branchCommits{}, err
		}
	}
	patches, err := ownPatches(t, "HEAD")
	if err != nil {
		return branchCommits{}, err
	}
	now := counterparts(proposedOn, patches)

	var on branchCommits
	var held []worker.Commit
	for _, piece := range p.Pieces {
		var here, gone []worker.Commit
		lost := 0 // commits git no longer has, so nothing names them
		for _, commit := range piece.Commits {
			switch same := now[string(commit)]; {
			case holds(wt, "HEAD", string(commit)):
				here = append(here, commit)
			case same != "":
				here = append(here, worker.Commit(same))
			case hasCommit(wt, string(commit)):
				gone = append(gone, commit)
			default:
				lost++
			}
		}
		lines, err := commitLines(wt, "%h %s", here)
		if err != nil {
			return branchCommits{}, err
		}
		// The format is git's: its %s is the commit's subject.
		subjects, err := commitLines(wt, "(no longer on the branch as it was: %s)", gone)
		if err != nil {
			return branchCommits{}, err
		}
		lines = append(lines, subjects...)
		if lost > 0 {
			lines = append(lines, "("+plural(lost, "commit")+" that git no longer has)")
		}
		on.ofPiece = append(on.ofPiece, lines)
		held = append(held, here...)
	}
	own, err := ownCommits(t)
	if err != nil {
		return branchCommits{}, err
	}
	inNone := slices.DeleteFunc(own, func(c worker.Commit) bool { return slices.Contains(held, c) })
	on.inNone, err = commitLines(wt, "%h %s", inNone)
	return on, err
}
