package main

// How crew status words what a line says twice: in full for the plain text,
// and as the live view shows it in its columns. Beside a PR's number, the
// live view shows facts about the PR on GitHub as marks. In its notes, it
// words only what's the user's to act on, shows where the line stands as a
// sign, and leaves the rest to the strip under the report, which words the
// cursor's notes in full, and each piece of background work in a line.

import (
	"fmt"
	"image/color"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
)

// wording is something a status line says: text is its full words, as the
// plain text prints them, and live is what the live view shows in its place.
// An empty live shows nothing there, leaving the words to the strip.
type wording struct{ text, live string }

// same is words that read the same in the plain text and the live view.
func same(s string) wording { return wording{s, s} }

// looks are how the live view shows each kind of line's head. They use only
// what any terminal shows, on a dark background or a light one: bold, faint,
// italic and underline. The tree is upright: tasks plain, goals bold, project
// headings bold and underlined, group labels faint. Summaries are italic:
// faint when they ask nothing of the user, bold when something's wrong.
var looks = map[lineKind]lipgloss.Style{
	lineTask:    lipgloss.NewStyle(),
	lineGoal:    lipgloss.NewStyle().Bold(true),
	lineProject: lipgloss.NewStyle().Bold(true).Underline(true),
	lineGroup:   lipgloss.NewStyle().Faint(true),
	lineQuiet:   lipgloss.NewStyle().Faint(true).Italic(true),
	lineWaiting: lipgloss.NewStyle().Italic(true),
	lineWarning: lipgloss.NewStyle().Bold(true).Italic(true),
}

// liveHead is the line's head as the live view shows it, in its kind's look.
func (l statusLine) liveHead() string { return looks[l.kind].Render(l.head) }

// usersWords is how the live view shows what's the user's to act on.
var usersWords = lipgloss.NewStyle().Bold(true)

// forUser is a note on something that's the user's to act on: the live view
// says it in a word or two, in bold.
func forUser(text, words string) wording { return wording{text, usersWords.Render(words)} }

// standing is a note on where a line stands that asks nothing of the user: the
// live view shows its sign.
func standing(text string, s sign) wording { return wording{text, s.String()} }

// shorterWords are the live view's words for a status, a call or a goal lead's
// state that has a shorter one saying as much, by the plain text's.
var shorterWords = map[string]string{
	string(AddressingFeedback): "feedback",
	idleOnUnnamedWork:          "idle, bg work",
	callUnseenHere:             "call unseen",
}

// shortened is s as the plain text words it, and as the live view does: in
// its shorter words, if it has some.
func shortened(s string) wording {
	if short, ok := shorterWords[s]; ok {
		return wording{s, short}
	}
	return same(s)
}

// stripOnly is a note the live view leaves to the strip: what the PR's marks
// already show, and details that ask nothing of the user.
func stripOnly(text string) wording { return wording{text: text} }

// texts are the full words of each of fields.
func texts(fields []wording) []string {
	var out []string
	for _, f := range fields {
		out = append(out, f.text)
	}
	return out
}

// joinNotes is a line's notes as one field: the text has every note's words,
// and the live view each word or sign once. A note with no words, such as a
// line's notes joined already when it has none, adds nothing.
func joinNotes(notes []wording) wording {
	var words, lives []string
	for _, n := range notes {
		if n.text != "" {
			words = append(words, n.text)
		}
		if n.live != "" && !slices.Contains(lives, n.live) {
			lives = append(lives, n.live)
		}
	}
	return wording{strings.Join(words, "  "), strings.Join(lives, " ")}
}

// lasted is how long something has gone on, as a person needs it: "<1m", then
// "4m", "3h" or "2d".
func lasted(d time.Duration) string {
	if d < time.Minute {
		return "<1m"
	}
	return roughly(d)
}

// ago is how long ago something happened, as a person needs it: "just now"
// within the minute, then "4m ago", "3h ago" or "2d ago".
func ago(d time.Duration) string {
	if d < time.Minute {
		return "just now"
	}
	return roughly(d) + " ago"
}

// questionsNote is a note on a task's open questions, which are the user's to
// answer, or on why crew can't read them, which is the user's to fix. It's
// empty when there's neither.
func questionsNote(t Task) wording {
	open, err := t.OpenQuestions()
	switch n := len(open); {
	case err != nil:
		return forUser("questions: "+err.Error(), "questions?")
	case n > 0:
		return forUser(fmt.Sprintf("%d open question(s)", n), plural(n, "question"))
	}
	return wording{}
}

// dismissalNote is a note on a spike whose report is the user's to read
// before a lead dismisses it, or on why crew can't tell whether one was
// dismissed, which is the user's to fix. It's empty when there's neither. Its
// crew dismiss names the spike as c.taskArg does, since another project can
// have a spike of the same number.
func dismissalNote(c *Crew, t Task) wording {
	awaits, err := t.AwaitsDismissal()
	switch {
	case err != nil:
		return forUser(err.Error(), "dismissed?")
	case awaits:
		return forUser("report to read, then crew dismiss "+c.taskArg(t), "to read")
	}
	return wording{}
}

// capNote is a note on a goal whose max_in_flight crew can't read.
func capNote(err error) wording { return forUser(err.Error(), "max_in_flight?") }

// plural is "1 thing" or "n things".
func plural(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}

// sign is a short symbol the live view shows in a color. Its symbol alone
// tells it from every other sign, so the view reads the same without color.
type sign struct {
	symbol string
	color  color.Color
}

func (s sign) String() string { return lipgloss.NewStyle().Foreground(s.color).Render(s.symbol) }

// The marks for a PR's checks, one for each state crew sync records (ciState),
// and one for a PR crew hasn't read yet. Only passing has a tick.
var (
	ciPassingMark   = sign{"CI✓", lipgloss.Green}
	ciFailingMark   = sign{"CI✗", lipgloss.Red}
	ciRunningMark   = sign{"CI⧗", lipgloss.Yellow}
	ciCancelledMark = sign{"CI⊘", lipgloss.BrightBlack}
	ciNoneMark      = sign{"CI-", lipgloss.BrightBlack}
	ciUnknownMark   = sign{"CI?", lipgloss.BrightBlack}
)

// The marks for the rest of what GitHub says of a PR.
var (
	mergedMark           = sign{"⋈", lipgloss.Magenta}
	closedMark           = sign{"⊗", lipgloss.BrightBlack}
	draftMark            = sign{"◌", lipgloss.BrightBlack}
	conflictsMark        = sign{"↯", lipgloss.Red}
	checkingMark         = sign{"↯?", lipgloss.Yellow} // GitHub is still working out whether it conflicts
	behindMark           = sign{"⇣", lipgloss.Yellow}
	approvedMark         = sign{"✦", lipgloss.Green}
	changesRequestedMark = sign{"✎", lipgloss.Red}
	reviewRequiredMark   = sign{"⦿", lipgloss.Yellow}
	blockedMark          = sign{"⊖", lipgloss.Red} // by a branch rule none of the others names
)

// The signs for where a line stands, in its notes.
var (
	underWaySign         = sign{"⧗", lipgloss.Yellow}  // something else is at work on it: its worker, crew tick or a review
	waitingSign          = sign{"⋯", lipgloss.Blue}    // it waits on other tasks
	goAheadSign          = sign{"»", lipgloss.Green}   // its go-ahead is met, so crew tick dispatches it
	mustMoveSign         = sign{"↻", lipgloss.Cyan}    // its branch or its PR has to move to another base
	learningSign         = sign{"⌕", lipgloss.Blue}    // a spike that informs it is still finding out
	pausedSign           = sign{"ǁ", lipgloss.Magenta} // a pause stopped its worker
	goalFullSign         = sign{"▮", lipgloss.Yellow}  // its goal has as many tasks in flight as it allows
	noSecurityReviewSign = sign{"⚷", lipgloss.Red}     // it's high risk and its security review hasn't run
	lastSyncSign         = sign{"◷", lipgloss.Yellow}  // GitHub couldn't be read, so its merge check goes by the last sync
)

// The signs the live view marks a line with, at the screen's left edge, for
// what it asks of the user.
var (
	readSign   = sign{"¶", lipgloss.Cyan}    // a spike's report to read, before a lead dismisses it
	reviewSign = sign{"○", lipgloss.Blue}    // a PR to review that can't merge yet
	mergeSign  = sign{"●", lipgloss.Green}   // a PR that can merge now
	answerSign = sign{"?", lipgloss.Magenta} // something to answer
)

var asksSigns = map[ask]sign{asksRead: readSign, asksReview: reviewSign, asksMerge: mergeSign, asksAnswer: answerSign}

// prMarks are the facts about a PR the live view shows beside its number: its
// checks, then whether it merged or closed, or else what GitHub says stands in
// its way and whether it's approved.
func prMarks(pr gitHubPR) string {
	if pr.State == "" {
		return ciUnknownMark.String()
	}
	marks := []sign{ciMark(pr)}
	switch pr.State {
	case "MERGED":
		marks = append(marks, mergedMark)
	case "CLOSED":
		marks = append(marks, closedMark)
	default:
		marks = append(marks, openPRMarks(pr)...)
	}
	var out []string
	for _, m := range marks {
		out = append(out, m.String())
	}
	return strings.Join(out, " ")
}

// ciMark is the mark for the checks of a PR crew has read.
func ciMark(pr gitHubPR) sign {
	switch pr.CI {
	case ciPassing:
		return ciPassingMark
	case ciFailing:
		return ciFailingMark
	case ciRunning:
		return ciRunningMark
	case ciCancelled:
		return ciCancelledMark
	}
	return ciNoneMark
}

// openPRMarks are what GitHub says of an open PR besides its checks. GitHub
// blocks a PR for most of what's here too, so the blocked mark shows only when
// nothing else explains it.
func openPRMarks(pr gitHubPR) []sign {
	var marks []sign
	for _, m := range []struct {
		holds bool
		mark  sign
	}{
		{pr.Draft, draftMark},
		{pr.Mergeable == conflicting, conflictsMark},
		{pr.Mergeable == mergeableUnknown, checkingMark},
		{pr.MergeState == "BEHIND", behindMark},
		{pr.ReviewDecision == "CHANGES_REQUESTED", changesRequestedMark},
		{pr.ReviewDecision == "REVIEW_REQUIRED", reviewRequiredMark},
	} {
		if m.holds {
			marks = append(marks, m.mark)
		}
	}
	checksInTheWay := pr.CI != ciPassing && pr.CI != ""
	if len(marks) == 0 && !checksInTheWay && pr.MergeState == "BLOCKED" {
		marks = append(marks, blockedMark)
	}
	if pr.ReviewDecision == "APPROVED" {
		marks = append(marks, approvedMark)
	}
	return marks
}
