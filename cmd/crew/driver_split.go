package main

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// checkSplitPlan checks a split plan against the branch here. It has two pieces
// or more, each says all the split question gives, each carries some of the
// branch's own commits, and together they carry all of them. A piece builds
// only on an earlier one, so no two share a title, and two that carry the same
// commits say which part each takes. Whether the parts fit together is for
// whoever answers the question to judge.
func checkSplitPlan(d driver, _ []Record, p worker.SplitPlan) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	wt, branch := d.task.Worktree(), d.task.Branch()
	own, err := ownCommits(d.task)
	if err != nil {
		return fmt.Errorf("crew couldn't list the branch's own commits: %w", err)
	}
	if len(p.Pieces) < 2 {
		refuse("it proposes %s, and a split takes two or more", plural(len(p.Pieces), "piece"))
	}
	if oneLine(p.InTheWay) == "" {
		refuse("it doesn't say what got in the way (in_the_way)")
	}
	for i, piece := range p.Pieces {
		for _, said := range []struct{ field, text string }{
			{"title", piece.Title}, {"gives", piece.Gives}, {"takes", piece.Takes}, {"why_clean", piece.WhyClean},
		} {
			if oneLine(said.text) == "" {
				refuse("piece %d leaves %s empty", i+1, said.field)
			}
		}
		if len(piece.Commits) == 0 {
			refuse("piece %d carries none of the branch's commits", i+1)
		}
		for _, commit := range piece.Commits {
			// driver.check gives the reason for a commit that isn't on the branch.
			if !slices.Contains(own, commit) && branchHas(wt, branch, commit) == nil {
				refuse("piece %d names commit %s, which holds no work of the branch's own", i+1, commit)
			}
		}
		isBase := func(earlier worker.Piece) bool { return oneLine(earlier.Title) == oneLine(piece.BuildsOn) }
		if oneLine(piece.BuildsOn) != "" && !slices.ContainsFunc(p.Pieces[:i], isBase) {
			refuse("piece %d builds on %q, which isn't an earlier piece's title", i+1, oneLine(piece.BuildsOn))
		}
		for e, earlier := range p.Pieces[:i] {
			if oneLine(earlier.Title) == oneLine(piece.Title) {
				refuse("pieces %d and %d have the same title", e+1, i+1)
			}
			if sameCommits(earlier, piece) && oneLine(earlier.Takes) == oneLine(piece.Takes) {
				refuse("pieces %d and %d carry the same commits, and don't tell apart what each takes (takes)", e+1, i+1)
			}
		}
	}
	for _, commit := range own {
		if !slices.ContainsFunc(p.Pieces, func(piece worker.Piece) bool { return slices.Contains(piece.Commits, commit) }) {
			refuse("no piece carries the branch's commit %s", commit)
		}
	}
	return errors.Join(errs...)
}

// ownCommits are the commits of t's branch that hold work of its own, oldest first:
// those its base lacks, less each merge that changes nothing itself.
func ownCommits(t Task) ([]worker.Commit, error) {
	wt := t.Worktree()
	own, err := workIn(t, wt, "HEAD")
	if err != nil {
		return nil, err
	}
	lacked, err := git(wt, "rev-list", "--reverse", "--parents", own.since+".."+own.tip)
	if err != nil {
		return nil, err
	}
	var commits []worker.Commit
	for line := range strings.Lines(lacked) {
		shas := strings.Fields(line) // the commit, then its parents
		sha, isMerge := shas[0], len(shas) > 2
		if isMerge {
			holdsWork, err := mergeHoldsWork(wt, sha)
			if err != nil {
				return nil, err
			}
			if !holdsWork {
				continue
			}
		}
		commits = append(commits, worker.Commit(sha))
	}
	return commits, nil
}

// mergeHoldsWork says whether a merge changes more than git does by merging its
// parents, as one that settles a conflict does.
func mergeHoldsWork(repo, merge string) (bool, error) {
	changes, err := git(repo, "show", "--format=", "--remerge-diff", merge)
	return changes != "", err
}

// ownCommitsTold lists the branch's own commits, for a call to share out among a
// split's pieces: each one's full SHA and subject.
func ownCommitsTold(t Task) (string, error) {
	own, err := ownCommits(t)
	if err != nil {
		return "", fmt.Errorf("crew can't list the branch's own commits: %w", err)
	}
	if len(own) == 0 {
		return "None.", nil
	}
	lines, err := commitLines(t.Worktree(), "%H %s", own)
	return "- " + strings.Join(lines, "\n- "), err
}

// sameCommits says whether two pieces carry the same commits, in any order.
func sameCommits(a, b worker.Piece) bool {
	set := func(p worker.Piece) []worker.Commit { return slices.Compact(slices.Sorted(slices.Values(p.Commits))) }
	return slices.Equal(set(a), set(b))
}

// splitQuestion asks whether to split the branch into p's pieces. Its text has
// all it takes to answer without opening the branch: the branch's size, all the
// plan says, and how to give the choice crew moves the task from.
func splitQuestion(d driver, p worker.SplitPlan) (Question, error) {
	size, err := branchSize(d.task)
	if err != nil {
		return Question{}, fmt.Errorf("crew can't count the lines the branch changes: %w", err)
	}
	text := []string{
		fmt.Sprintf("The branch changes %s, past MAX_PR_LINES. Split it into these %d pieces, or review it as it is?", plural(size, "line"), len(p.Pieces)),
		"What got in the way: " + oneLine(p.InTheWay),
	}
	for i, piece := range p.Pieces {
		commits, err := commitLines(d.task.Worktree(), "%h %s", piece.Commits)
		if err != nil {
			return Question{}, fmt.Errorf("crew can't read the commits of piece %d: %w", i+1, err)
		}
		text = append(text, pieceText(i+1, piece, commits))
	}
	recommends := map[worker.SplitChoice]string{worker.ChoseSplit: "splitting it", worker.ChoseReview: "reviewing it as it is"}
	// The question has no ID until its record is made, so its text can't give it.
	text = append(text, "The worker recommends "+recommends[p.Recommends]+".",
		howToChoose(d.task, "<this question's ID>"))
	q := workersQuestion(d.task)
	q.Kind, q.Text = QuestionSplit, strings.Join(text, "\n")
	return q, nil
}

// pieceText says all a split plan gives about its piece n, with commits, the lines
// that name the piece's commits, when there are any.
func pieceText(n int, piece worker.Piece, commits []string) string {
	text := []string{
		fmt.Sprintf("Piece %d: %s", n, oneLine(piece.Title)),
		"  What a person gets: " + oneLine(piece.Gives),
	}
	if len(commits) > 0 {
		text = append(text, "  Commits:", "    "+strings.Join(commits, "\n    "))
	}
	return strings.Join(append(text,
		"  Takes: "+oneLine(piece.Takes),
		"  Still to write: "+cmp.Or(oneLine(piece.ToWrite), "nothing"),
		"  Builds on: "+cmp.Or(oneLine(piece.BuildsOn), "no other piece"),
		"  Why it should come back clean: "+oneLine(piece.WhyClean),
	), "\n")
}

// commitLines is a line for each of commits, in git log's format.
func commitLines(repo, format string, commits []worker.Commit) ([]string, error) {
	if len(commits) == 0 {
		return nil, nil // git log would list HEAD
	}
	args := []string{"log", "--no-walk=unsorted", "--format=" + format}
	for _, commit := range commits {
		args = append(args, string(commit))
	}
	out, err := git(repo, args...)
	return strings.Split(out, "\n"), err
}

// takeChoice makes next, the move out of s that the answer to its question chose
// (choiceMove): to the observer, or to wait on the lead, whom it asks to open the
// pieces.
func (d driver) takeChoice(records []Record, s worker.SizeQuestion, next stepMove) error {
	_, answer := answerTo(records, s.Question)
	if answer.Choice == worker.ChoseReview {
		// The worker's calls are told what was said with it (choiceTold).
		return d.ownMove(s, next, "")
	}
	q := Question{Kind: QuestionOpenPieces, Asker: "crew", For: leadOf(d.task), Text: "Split as question " + s.Question + " proposes: open its pieces as tasks and abandon this one."}
	if answer.Text != "" {
		q.Text += "\nWhat was said with the choice:\n" + answer.Text
	}
	if err := d.leave(s, nil, &q, asking(func(string) stepMove { return next })); err != nil {
		return fail("%s goes no further: crew couldn't ask the lead to open the pieces: %v", d.task.ID(), err)
	}
	return nil
}

// choiceMove is the move out of s that the answer to its question chose, or nil while
// there's no choice. It goes by the choice the answer records, never by its words.
func choiceMove(records []Record, s worker.SizeQuestion) *stepMove {
	_, answer := answerTo(records, s.Question)
	switch {
	case answer == nil:
		return nil
	case answer.Choice == worker.ChoseReview:
		return &stepMove{moveReviewAnyway, s.ReviewAnyway()}
	case answer.Choice == worker.ChoseSplit:
		return &stepMove{"Split", s.Split()}
	}
	return nil
}

// moveReviewAnyway takes a branch past its size limit on to its review.
const moveReviewAnyway = "ReviewAnyway"

// choiceTold tells a call in the worker's session what was said with the choice
// to review the branch as it is, or is "" when nothing was. The words are those
// of the answer takeChoice moved the task by. Each session is told once. What was
// said is about the work up to the PR, so no call is told once the PR's text is
// written. A task with no PR never writes it, so its hand-over ends this.
func choiceTold(records []Record, session string) string {
	ordered := inOrder(records)
	chosen := slices.IndexFunc(ordered, func(r Record) bool { return r.Stepped() != nil && r.Stepped().Move == moveReviewAnyway })
	if chosen < 0 {
		return ""
	}
	asked, _ := stepBefore(records, ordered[chosen])
	question, _ := questionOf(records, asked)
	_, answer := answerTo(records, question.ID)
	if answer == nil || answer.Text == "" {
		return ""
	}
	since := ordered[chosen:]
	_, _, written := lastResult[worker.PRText](since, worker.OpeningPR{})
	if written || handedOverIn(since) || sessionReturned(since, session) {
		return ""
	}
	return "The branch is past its project's size limit, and the answer was to review it as it is. What was said with that answer:\n" +
		answer.Text + "\n\nDo what it asks of this step, and keep in mind what it asks of a later one."
}

// sessionReturned says whether a call in session returned among records, refused
// or not. One that ended otherwise may not have taken its prompt in.
func sessionReturned(records []Record, session string) bool {
	inSession := callsOn(records, func(c *Called) bool { return c.Session == session })
	return slices.ContainsFunc(records, func(r Record) bool {
		e := r.CallEnded()
		return e != nil && inSession[e.Call] && e.gaveReturn()
	})
}
