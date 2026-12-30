package worker

// Each move returns the one step it enters. Where a result can lead two ways
// there are two moves, and the driver, not this package, picks one from the
// result and the records: the comment beside a move says when it's made. A
// move out of a step that makes a call takes the call's result, and is made
// only on a result that passes crew's checks for that step
// (plans/worker-state-machine.md, "The steps"). An argument the step it
// enters doesn't keep is for the driver: a refusal's why goes on the stepped
// record, and an answer or a note into the next call's prompt.
//
// Two outside moves enter the machine from ready, when crew dispatch's checks
// pass: dispatch starts Implementing, or Trying for a spike, each in a new
// worker session. A third, migrate, entered it once for each task that was in
// flight before the machine: crew migrate put it on the step its work was at.

// Abandon: the lead abandons the task.
func (ongoing) Abandon() Abandoned { return Abandoned{} }

// Merged: GitHub says the PR merged, or the lead marks a task with no PR merged.
func (withPR) Merged() Delivered { return Delivered{} }

// RiskRaised: the task's risk was raised to high before its first hand-over, with
// no PR open, and the task had skipped the exhale or the observer, which a
// high-risk task doesn't. It drops any review owed: the ones that opening the PR
// leads to read the whole branch.
func (raisable) RiskRaised() Exhaling { return Exhaling{} }

func (Implementing) Implemented(Implemented) Exhaling { return Exhaling{} }

func (Exhaling) Exhaled(Exhaled) CheckingSize { return CheckingSize{} }
func (Exhaling) Skipped() CheckingSize        { return CheckingSize{} } // PRE_PR_REVIEW is no

func (CheckingSize) Under() Observing     { return Observing{} }      // the size is within MAX_PR_LINES, or a split question is answered already
func (CheckingSize) Over() ProposingSplit { return ProposingSplit{} } // the size is past MAX_PR_LINES
func (CheckingSize) Skipped() Observing   { return Observing{} }      // MAX_PR_LINES is 0

// Proposed waits on crew's question, whose text gives the plan.
func (ProposingSplit) Proposed(_ SplitPlan, question string) SizeQuestion {
	return SizeQuestion{Question: question}
}

func (SizeQuestion) Split() SplitChosen      { return SplitChosen{} } // the answer's choice is ChoseSplit
func (SizeQuestion) ReviewAnyway() Observing { return Observing{} }   // the answer's choice is ChoseReview

func (Observing) Found(Observed) AddressingObserver  { return AddressingObserver{} } // the return holds findings
func (Observing) Nothing(Observed) SecurityReviewing { return SecurityReviewing{} }  // it holds none
func (Observing) Skipped() SecurityReviewing         { return SecurityReviewing{} }  // PRE_PR_REVIEW is no

func (AddressingObserver) Addressed(Addressed) SecurityReviewing { return SecurityReviewing{} }

// The return holds findings, or the last review's are still open.
func (s SecurityReviewing) Found(SecurityReviewed) AddressingSecurity {
	return AddressingSecurity{ReviewOwed: s.ReviewOwed}
}

// The return holds no finding.
func (s SecurityReviewing) Nothing(SecurityReviewed) GatheringEvidence {
	return GatheringEvidence{ReviewOwed: s.ReviewOwed}
}

// No finding is open, and the risk isn't high or a review is on record already.
func (s SecurityReviewing) Skipped() GatheringEvidence {
	return GatheringEvidence{ReviewOwed: s.ReviewOwed}
}

// The branch's own work changed while the task was at the step, as for
// GatheringEvidence.Committed. The review reads the new work.
func (SecurityReviewing) Committed() SecurityReviewing { return SecurityReviewing{ReviewOwed: true} }

// The step changed the branch's own work: the fix is owed a review, as a
// FixingEvidence fix is.
func (AddressingSecurity) Addressed(SecurityAddressed) GatheringEvidence {
	return GatheringEvidence{ReviewOwed: true}
}

// Every finding was declined, and the branch's own work is as it was, so the step
// adds no review to any owed already.
func (a AddressingSecurity) AllDeclined(SecurityAddressed) GatheringEvidence {
	return GatheringEvidence{ReviewOwed: a.ReviewOwed}
}

// SecurityOwed: a finding of the security review is still open, whether or not
// there's a PR. Or the task is high risk with no security review, and no PR is
// open yet: once it is, the hand-over asks for the review (RefusedSecurity).
func (g GatheringEvidence) SecurityOwed() SecurityReviewing {
	return SecurityReviewing{ReviewOwed: g.ReviewOwed}
}
func (OpeningPR) SecurityOwed() SecurityReviewing { return SecurityReviewing{} }

// The branch's own work changed after the call wrote the PR's text, while the PR
// waited to open. The checks the new work could affect run on it, then a new call
// writes the text. The new work is owed a review, as for
// GatheringEvidence.Committed.
func (OpeningPR) WorkChanged() GatheringEvidence { return GatheringEvidence{ReviewOwed: true} }

// Every criterion's check held, there's no PR yet, and pr_mode isn't none,
// whatever ReviewOwed says: any review that opening the PR leads to reads the
// whole branch.
func (GatheringEvidence) AllHeld(Gathered) OpeningPR { return OpeningPR{} }

// Every check held, the PR is open, a review is owed (ReviewOwed), and the
// pass has reviews left: AUTO_REVIEWS less the reviews since its start, and at
// least 1 in a pass the user or the judge asked for. A fix after a clean pass
// costs one review more, since the budget is counted from the pass's start.
func (GatheringEvidence) AllHeldForReview(_ Gathered, review int) Reviewing {
	return Reviewing{Review: review}
}

// Every check held, and no review runs: with pr_mode none there's no PR to
// review, and with the PR open no review is owed or the pass has none left.
func (GatheringEvidence) AllHeldNoPR(Gathered) HandingOver { return HandingOver{} }

// Some criterion's check didn't hold. The fix keeps any review owed.
func (g GatheringEvidence) SomeFailed(Gathered) FixingEvidence {
	return FixingEvidence{ReviewOwed: g.ReviewOwed}
}

// The branch's own work changed while the task was at the step: its call
// committed, though the step changes no code, or someone did while a question was
// open. The checks the new work could affect run on it, and it's owed a review as
// a FixingEvidence fix is.
func (GatheringEvidence) Committed() GatheringEvidence { return GatheringEvidence{ReviewOwed: true} }

// Every fix goes back to have the checks it could affect run again, so a review
// only reads a head whose checks hold. A fix that changed the branch's own work
// is owed a review.
func (FixingEvidence) Fixed(Fixed) GatheringEvidence { return GatheringEvidence{ReviewOwed: true} }

// The fix left the branch's own work as it was (a service restarted, say),
// whether or not it committed: it has nothing for a review to read, so it owes
// none of its own.
func (f FixingEvidence) FixedOutsideCode(Fixed) GatheringEvidence {
	return GatheringEvidence{ReviewOwed: f.ReviewOwed}
}

// The PR's body has no room for the evidence as the PR shows it. TextOnly stays on
// the step it comes back to.
func (o OpeningPR) EvidenceTooLong() ShorteningEvidence { return ShorteningEvidence{Then: o} }

// Shortened: what the PR says of the evidence now fits its body.
func (s ShorteningEvidence) Shortened(EvidenceShortened) WritesBody { return s.Then }

// Fits: the evidence fits already, with no call. Its criteria changed while the lead
// had a question, say.
func (s ShorteningEvidence) Fits() WritesBody { return s.Then }

func (OpeningPR) Opened(PRText) Reviewing     { return Reviewing{Review: 1} } // AUTO_REVIEWS is above 0: a pass starts
func (OpeningPR) NoReview(PRText) HandingOver { return HandingOver{} }        // AUTO_REVIEWS is 0

// With TextOnly, the text was all the hand-over lacked. It starts no pass: only
// the user can ask for a review past the budget.
func (OpeningPR) TextRecorded(PRText) HandingOver { return HandingOver{} }

// A pass's three endings are the moves into HandingOver that name them.
func (s Reviewing) Found(Reviewed) AddressingReview { return AddressingReview{Review: s.Review} } // the review holds findings
func (Reviewing) Clean(Reviewed) HandingOver        { return HandingOver{} }                      // no findings, and the Claude reviewer reported
func (Reviewing) Incomplete(Reviewed) HandingOver   { return HandingOver{} }                      // no findings, and the Claude reviewer failed after its rerun

// The review is clean: nothing was fixed at must or should fix, except in tests
// alone or in the PR's description.
func (AddressingReview) Clean(ReviewAddressed) HandingOver { return HandingOver{} }

// What was fixed at must or should fix needs another review, and the pass has
// reviews left.
func (s AddressingReview) ReviewAgain(ReviewAddressed) Reviewing {
	return Reviewing{Review: s.Review + 1}
}

// What was fixed at must or should fix needs another review, and the pass has none
// left. The return holds the diagnosis of why review didn't settle.
func (AddressingReview) OutOfBudget(ReviewAddressed) HandingOver { return HandingOver{} }

// The Claude reviewer failed, and nothing was fixed at must or should fix:
// another review would run the same reviewer on the same head.
func (AddressingReview) Incomplete(ReviewAddressed) HandingOver { return HandingOver{} }

// crew hand-over's checks pass.
func (HandingOver) HandedOver() WithUser { return WithUser{} }

// crew hand-over's refusals, by what settles them: the task has no PR; its PR
// has no text recorded; the evidence is missing, wasn't run, says its check
// failed, or is older than the branch's own work; no automated review is recorded
// while AUTO_REVIEWS is above 0; the task is high risk, and has no security review;
// or, whatever its risk, a security finding hasn't been dealt with.
func (HandingOver) RefusedNoPR(why string) OpeningPR             { return OpeningPR{} }
func (HandingOver) RefusedNoText(why string) OpeningPR           { return OpeningPR{TextOnly: true} }
func (HandingOver) RefusedEvidence(why string) GatheringEvidence { return GatheringEvidence{} }
func (HandingOver) RefusedNoReview(why string) Reviewing         { return Reviewing{Review: 1} }
func (HandingOver) RefusedSecurity(why string) SecurityReviewing { return SecurityReviewing{} }

// The brief has no criteria crew can check evidence against. Only the lead
// changes the brief, so crew asks the lead before the step's call.
func (HandingOver) RefusedCriteria(why string) GatheringEvidence { return GatheringEvidence{} }

// The PR's body has no room for the evidence as the PR shows it: more was gathered, or
// more commits that no review read are named above it.
func (h HandingOver) EvidenceTooLong(why string) ShorteningEvidence {
	return ShorteningEvidence{Then: h}
}

// WithUser's moves are all outside moves, from GitHub, git or the ledger.
func (WithUser) Conflict() MergingBase                { return MergingBase{} }              // the PR conflicts with its base, and the task isn't stacked
func (WithUser) CIRed() FixingCI                      { return FixingCI{} }                 // the PR's checks are red
func (WithUser) Comments() Answering                  { return Answering{} }                // a review round
func (WithUser) ReviewAsked() Reviewing               { return Reviewing{Review: 1} }       // the user asks for a review: a pass starts
func (WithUser) ParentMoved(target string) Restacking { return Restacking{Target: target} } // the parent's branch moved or merged
func (WithUser) BaseChanged(base string) Retargeting  { return Retargeting{Base: base} }    // the task's base differs from the PR's

func (MergingBase) Clean() HandingOver { return HandingOver{} } // the branch holds its base, here and on origin

// crew couldn't merge the base itself, over a conflict or uncommitted changes in
// its way, say: the stepped record's why says which. What settles it may change
// the branch's own work, so the evidence is gathered again.
func (MergingBase) Conflicted(c Conflict) Resolving {
	return Resolving{Conflict: c, Then: GatheringEvidence{}}
}

func (FixingCI) Explained(CIExplained) HandingOver { return HandingOver{} }
func (Answering) Answered(Answered) HandingOver    { return HandingOver{} }
func (Answering) SplitChosen(Answered) SplitChosen { return SplitChosen{} } // a comment chose the pieces proposed on the PR

// Clean and Retargeted leave no call anything to do here: crew moved the branch or
// the PR, or had nowhere to move it. The hand-over's base check settles the rest.
func (Restacking) Clean() HandingOver       { return HandingOver{} }
func (Retargeting) Retargeted() HandingOver { return HandingOver{} }

// Conflicted is every rebase crew can't make itself, not only one with conflicts.
func (Restacking) Conflicted(c Conflict) ResolvingRestack { return ResolvingRestack{Conflict: c} }

// A resolution goes straight on when no automated review has read the
// branch, when it goes back to Reviewing, which reads it anyway, or when the
// branch holds only what git makes of the task's work by itself. Otherwise
// JudgingResolution judges it first.
func (r Resolving) Resolved(Resolved) BaseChecked { return r.Then }
func (r Resolving) ResolvedAfterReview(Resolved) JudgingResolution {
	return JudgingResolution{Conflict: r.Conflict, Then: r.Then}
}
func (ResolvingRestack) Resolved(Resolved) HandingOver { return HandingOver{} }
func (r ResolvingRestack) ResolvedAfterReview(Resolved) JudgingResolution {
	return JudgingResolution{Conflict: r.Conflict, Then: HandingOver{}}
}

// The resolution needs no review: the task goes on to where it was going.
func (j JudgingResolution) NoReview(ResolutionJudged) BaseChecked { return j.Then }

// A review has to read the branch: the resolution needs one, the branch's own
// work changed while it was judged, or this machine lacks the commits to judge it
// by, so there's no verdict. A pass starts, which runs at least one review, as
// WithUser.ReviewAsked's does. The resolution changed the branch's own work, so
// the checks it could affect run first, and AllHeldForReview sends the task to the
// review once they hold.
func (JudgingResolution) NeedsReview(ResolutionJudged) GatheringEvidence {
	return GatheringEvidence{ReviewOwed: true}
}

// The question is answered: the step it was asked from runs its call again,
// with the question and the answer in its prompt.
func (b Blocked) Answered(answer string) Caller { return b.Then }

// The question is answered: the step it was asked from checks the base again as
// it starts. The answer's text changes nothing, so the lead sets the base
// (crew set <task> base) before answering.
func (b BaseQuestion) Answered() BaseChecked { return b.Then }

// The user releases the task: the step's call runs again, resuming its
// session.
func (s Stopped) Released() Caller { return s.Then }

// The return has a conclusion, and origin has no branch for the spike. reader is
// who the report waits on: the goal lead for a goal's spike, else the user.
func (Trying) Concluded(_ Concluded, reader string) WithReader { return WithReader{Reader: reader} }

// The reader is through with the report (crew dismiss).
func (WithReader) Dismissed() Delivered { return Delivered{} }

// Asked stops a step on a question: one its call returned in place of a
// result, or crew's own once too many of its calls were refused or failed, or
// after a refused hand-over the lead has to settle.
// The answer resumes that same step. Only a step that makes a call can ask.
// question is the ID of the question's record.
func Asked[S Caller](s S, question string) Blocked { return Blocked{Question: question, Then: s} }

// Conflicted sends a step whose base check, as it starts, found a move of the
// branch that crew can't make itself to Resolving, which comes back to it once
// the head is on the base. The stepped record's why says what stopped crew: a
// rebase that conflicts, say. Only a step that checks its base can find one.
func Conflicted[S BaseChecked](s S, c Conflict) Resolving { return Resolving{Conflict: c, Then: s} }

// AskedBase stops a step whose base check, as it starts, found the task's
// parent abandoned: only the lead can say what its base is now. question is the
// ID of the question's record.
func AskedBase[S BaseChecked](s S, question string) BaseQuestion {
	return BaseQuestion{Question: question, Then: s}
}

// Stop holds a step at its call, the one running or the next it would start,
// until the user releases it. Only a step that makes a call can be stopped.
func Stop[S Caller](s S) Stopped { return Stopped{Then: s} }
