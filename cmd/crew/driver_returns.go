package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A stepMove is a move the driver makes: the name its method in package worker
// is stored under (worker.CheckMoveFrom), and the step it enters.
type stepMove struct {
	name string
	to   worker.Step
}

// returned is what crew takes from a call's return: the question it asks or,
// with none, the move its result leads to with the records the result becomes,
// and the work its step does with the result before that move.
type returned struct {
	question string
	// next is the move the result leads to, and what the result puts on record
	// with it. It's asked for as the move is made, under the ledger lock, since some
	// steps' moves depend on the task too, and so do AddressingReview's records: an
	// outcome's record names its finding's. When it fails, nothing goes on record.
	// It must only read: crew also calls it before the step's work, to measure a new
	// body (checkNewBodyFits).
	next    func(driver) (stepMove, []Payload, error)
	asks    *resultQuestion // in place of next, for a result that has crew ask a question
	prBody  string          // the new body its result gives the open PR, or "" for none
	onto    worker.Commit   // the base's commit a settled restack moved the branch onto, or ""
	commits []worker.Commit // every commit its result names
	// stepCheck is the step's own check of the result, nil when it has none or crew
	// can't read the return. Its records are the task's, with this call's end as
	// the last. Its error is every reason to refuse the return.
	stepCheck func(d driver, records []Record) error
	// work is the step's own work with the result, given the end of the call that
	// returned it. It's nil when the step has none. It may need origin or GitHub
	// (driver.branchOnOrigin, driver.gh), and fails with a wait when it can't reach
	// them: the move is then made later, from the result on record, by a driver
	// that does the work again. When it can't go on without a person, it fails with
	// needsAnswer.
	work func(driver, CallEnded) error
}

// needsAnswer is why a step's work can't go on: crew has to ask question first. The
// call's end goes on record with the move that asks it. Once it's answered, current
// finds that end again (entryBeforeOpeningQuestions), and the work is done from it
// with no new call.
type needsAnswer struct{ question Question }

func (n needsAnswer) Error() string { return n.question.Text }

// resultQuestion is the question crew makes from a result, the move that waits on
// it, given the ID of the question's record, and what else the result puts on
// record with that move, if anything. payloads is asked for as next is, so it
// must only read too.
type resultQuestion struct {
	make     func(driver) (Question, error)
	move     func(question string) stepMove
	payloads func(driver) ([]Payload, error)
}

// leaves is the way out of the step that asks the question.
func (asks resultQuestion) leaves(d driver) wayOut {
	if asks.payloads == nil {
		return asking(asks.move)
	}
	return func(question string) (stepMove, []Payload, error) {
		payloads, err := asks.payloads(d)
		return asks.move(question), payloads, err
	}
}

// leaves is the way out of the step that the result leads to. The new body it gives the
// PR, if any, goes on record with the move.
func (got returned) leaves(d driver) wayOut {
	out := func(string) (stepMove, []Payload, error) { return got.next(d) }
	if got.asks != nil {
		out = got.asks.leaves(d)
	}
	if got.prBody == "" {
		return out
	}
	return func(question string) (stepMove, []Payload, error) {
		move, payloads, err := out(question)
		if err != nil {
			return stepMove{}, nil, err
		}
		records, err := d.task.Records()
		if err != nil {
			return stepMove{}, nil, err
		}
		return move, append(payloads, recordedPRBody(records).replacedBy(got.prBody)), nil
	}
}

// do does the work of step with the result of the call that ended, when it has
// some: a question leaves it for later. It gives back what the task now leaves the
// step with: the result's move, or the question the work needs answered first.
func (got returned) do(d driver, step worker.Caller, ended CallEnded) (returned, error) {
	if got.work == nil || got.question != "" {
		return got, nil
	}
	err := got.work(d, ended)
	if needs, asks := errors.AsType[needsAnswer](err); asks {
		got.asks = &resultQuestion{
			make: func(driver) (Question, error) { return needs.question, nil },
			move: askedAt(step),
		}
		return got, nil
	}
	return got, err
}

// A reading decodes a step's return, or says why it isn't one.
type reading func(json.RawMessage) (returned, error)

// readingOf is how the driver reads what step's call returns, or nil for a
// step it can't run yet. Each step is added here with its own checks, the
// records its result becomes and its prompt (stepPrompt). Tests swap it, to stop
// at a step or to choose its move.
var readingOf = func(step worker.Step) reading {
	switch s := step.(type) {
	case worker.Implementing:
		return readChecked(func(r worker.Implemented) stepMove { return stepMove{"Implemented", s.Implemented(r)} }, checkImplemented)
	case worker.Exhaling:
		return readChecked(func(r worker.Exhaled) stepMove { return stepMove{"Exhaled", s.Exhaled(r)} }, checkExhaled)
	case worker.ProposingSplit:
		return readResult(checkSplitPlan, func(got *returned, r worker.SplitPlan) {
			got.asks = &resultQuestion{
				make: func(d driver) (Question, error) { return splitQuestion(d, r) },
				move: func(question string) stepMove { return stepMove{"Proposed", s.Proposed(r, question)} },
			}
		})
	case worker.Observing:
		return readChecked(func(r worker.Observed) stepMove {
			if len(r.Findings) > 0 {
				return stepMove{"Found", s.Found(r)}
			}
			return stepMove{"Nothing", s.Nothing(r)}
		}, func(_ driver, _ []Record, r worker.Observed) error { return checkFindings(r.Findings) })
	case worker.AddressingObserver:
		return readChecked(func(r worker.Addressed) stepMove { return stepMove{"Addressed", s.Addressed(r)} },
			func(d driver, records []Record, r worker.Addressed) error {
				return checkAddressed(d, records, observersFindings(records), r)
			})
	case worker.SecurityReviewing:
		return readSecurityReviewed(s)
	case worker.AddressingSecurity:
		return readSecurityAddressed(s)
	case worker.GatheringEvidence:
		return readGathered(s)
	case worker.FixingEvidence:
		return readFixed(s)
	case worker.OpeningPR:
		return readPRText(s)
	case worker.Reviewing:
		// The report makes no move of its own: finishReviewer keeps it.
		return readResult(checkReport, func(*returned, worker.Report) {})
	case worker.AddressingReview:
		return readReviewAddressed(s)
	case worker.Answering:
		return readResult(checkAnswered, func(got *returned, r worker.Answered) {
			got.prBody = r.PRBody
			decisions := func(d driver) ([]Payload, error) {
				records, err := d.task.Records()
				if err != nil {
					return nil, err
				}
				payloads, err := userDecisions(d.task, records, r.Decided)
				for _, n := range r.CheckAgain {
					payloads = append(payloads, &EvidenceOverruled{Evidence: recordedEvidence(records)[n].ID})
				}
				return payloads, err
			}
			if r.SplitChosen != "" {
				got.asks = &resultQuestion{
					make:     func(d driver) (Question, error) { return takenQuestion(d, r.SplitChosen) },
					move:     func(string) stepMove { return stepMove{"SplitChosen", s.SplitChosen(r)} },
					payloads: decisions,
				}
			} else {
				got.next = func(d driver) (stepMove, []Payload, error) {
					decided, err := decisions(d)
					return stepMove{"Answered", s.Answered(r)}, decided, err
				}
			}
			got.work = func(d driver, _ CallEnded) error {
				if r.SplitChosen != "" {
					// The lead opens the pieces from origin's copy of the branch.
					if err := d.branchOnOrigin(); err != nil {
						return err
					}
				}
				return d.postReplies(r)
			}
		})
	case worker.FixingCI:
		return readResult(checkCIExplained, func(got *returned, r worker.CIExplained) {
			got.prBody = r.PRBody
			got.next = func(driver) (stepMove, []Payload, error) { return stepMove{"Explained", s.Explained(r)}, nil, nil }
			got.work = func(d driver, _ CallEnded) error { return d.settleRedCI(r) }
		})
	case worker.Resolving:
		return readResolved(s.Conflict, s.Resolved, s.ResolvedAfterReview)
	case worker.ResolvingRestack:
		return readResolved(s.Conflict, s.Resolved, s.ResolvedAfterReview)
	case worker.JudgingResolution:
		return readJudged(s)
	case worker.Trying:
		return readResult(checkConcluded, func(got *returned, r worker.Concluded) {
			got.next = func(d driver) (stepMove, []Payload, error) {
				return stepMove{moveConcluded, s.Concluded(r, reportsTo(d.task))}, []Payload{&Concluded{Conclusion: oneLine(r.Conclusion)}}, nil
			}
		})
	}
	return nil
}

// readAs reads a return whose result is an R, and makes next's move from it.
func readAs[R any](next func(R) stepMove) reading { return readChecked(next, nil) }

// readChecked is readAs for a step with a check of its own (returned.stepCheck).
func readChecked[R any](next func(R) stepMove, check func(driver, []Record, R) error) reading {
	return readResult(check, func(got *returned, r R) {
		got.next = func(driver) (stepMove, []Payload, error) { return next(r), nil, nil }
	})
}

// readResult reads a return whose result is an R, with the step's own check of
// it, if any. take sets what the result leads to: a move, as readChecked's
// does, or a question. A return it refuses still gives the commits it names,
// so they're checked too.
func readResult[R any](check func(driver, []Record, R) error, take func(got *returned, r R)) reading {
	return func(b json.RawMessage) (returned, error) {
		ret, err := worker.ParseReturn[R](b)
		got := returned{question: strings.TrimSpace(ret.Question), commits: ret.Commits()}
		if err == nil && ret.Result != nil {
			take(&got, *ret.Result)
			if check != nil {
				got.stepCheck = func(d driver, records []Record) error { return check(d, records, *ret.Result) }
			}
		}
		return got, err
	}
}

// A stepResult is a result that one of a step's calls returned and crew took, the
// record of the call's end that holds it, and the ordered records before that one.
type stepResult[R any] struct {
	result R
	end    Record
	before []Record
}

// resultsOf are the results of step's calls, oldest first. A return that asked a
// question holds none.
func resultsOf[R any](records []Record, step worker.Step) []stepResult[R] {
	calls := callsOfStep(records, step)
	ordered := inOrder(records)
	var results []stepResult[R]
	for i, r := range ordered {
		e := r.CallEnded()
		if e == nil || !calls[e.Call] || e.Outcome != callReturned {
			continue
		}
		if ret, err := worker.ParseReturn[R](e.Result); err == nil && ret.Result != nil {
			results = append(results, stepResult[R]{*ret.Result, r, ordered[:i]})
		}
	}
	return results
}

// lastResult is what the last of step's calls to return a result gave, and the
// ordered records before that return, or false when none has.
func lastResult[R any](records []Record, step worker.Step) (result R, before []Record, ok bool) {
	results := resultsOf[R](records, step)
	if len(results) == 0 {
		return result, nil, false
	}
	last := results[len(results)-1]
	return last.result, last.before, true
}

// end says how the call spec started ended, from its last return (nil when no
// turn ended) and crash (why its process didn't exit of its own accord, nil if
// it did), and what crew takes from its return: a return it refuses still gives
// the commits it names, for check. The first that holds:
//   - no turn ended: the call died;
//   - the agent couldn't resume the call's session: that. A fresh call has none
//     to resume, so there it's the agent's error like any other;
//   - the last turn ended at a usage limit or in the agent's error: that,
//     whatever the process did next;
//   - the process didn't exit of its own accord: it died too, since a later
//     turn might have replaced the last return;
//   - otherwise crew takes the return, or refuses it.
//
// Where the agent gave no reason, the reason names the call's output.
func (read reading) end(last *agent.Return, crash error, spec agent.Spec) (CallEnded, returned) {
	ended := CallEnded{Exited: crash == nil}
	see := seeOutput(spec)
	if last == nil {
		why := "it exited before a turn ended"
		if crash != nil {
			why += ": " + crash.Error()
		}
		ended.Outcome, ended.Why = callDied, why+see
		return ended, returned{}
	}
	ended.Turns, ended.Usage = last.Turns, last.Usage
	limit, limited := errors.AsType[agent.UsageLimit](last.Err)
	switch {
	case limited:
		ended.Outcome, ended.Until = callUsageLimited, limit.Until
	case spec.Resume && errors.Is(last.Err, agent.ErrCannotResume):
		ended.Outcome, ended.Why = callCannotResume, last.Err.Error()
	case last.Err != nil && !errors.Is(last.Err, agent.ErrNoResult):
		ended.Outcome, ended.Why = callFailed, cmp.Or(last.Err.Error(), "the agent gave no reason"+see)
	case crash != nil:
		ended.Outcome = callDied
		ended.Why = "it didn't exit of its own accord after a turn ended: " + crash.Error() + see
	default:
		got, err := read.take(*last)
		if err != nil {
			ended.Outcome, ended.Why = callRefused, err.Error()
			return ended, got
		}
		ended.Outcome, ended.Result = callReturned, last.Result
		return ended, got
	}
	return ended, returned{}
}

// take is what crew takes from a call's return, read as its step's. Its error
// says why crew refuses the return: in the agent's own words, when its turn
// ended with no result that meets the schema. A return it refuses may still
// name commits, and check checks those too.
func (read reading) take(ret agent.Return) (returned, error) {
	if ret.Err == nil {
		return read(ret.Result)
	}
	if ret.Message == "" {
		return returned{}, ret.Err
	}
	return returned{}, fmt.Errorf("%w: %s", ret.Err, ret.Message)
}

// check is how a call ended, once crew has checked its return's work: nothing
// the call did is left uncommitted, the worktree is on the task's branch, and
// that branch here holds every commit the result names, and its head hasn't moved
// if the step changes no code. Then come the step's own checks
// (returned.stepCheck), and those of the new body it gives the PR. Whether origin has
// the commits decides nothing, so origin out of reach refuses no return. A return that
// fails a check is refused, with every reason at once: take's first, if it refused it
// too. Only the new body's length waits until all else holds, since it goes by what the
// return puts on record. check fails with a wait when nothing's wrong so far and the
// step's own checks need GitHub, out of reach.
func (d driver) check(p taskPlace, call Record, ended CallEnded, got returned) (CallEnded, error) {
	head, err := branchHead(d.task)
	ended.Head = head
	if err != nil {
		err = fmt.Errorf("crew couldn't read the branch's head: %w", err)
	}
	wt, branch := d.task.Worktree(), d.task.Branch()
	if !worksInCopy(*call.Called()) { // one that does can't put the worktree right
		err = errors.Join(err, clean(wt), onBranch(wt, branch))
	}
	for i, commit := range got.commits {
		// A split's pieces may each take a part of one commit.
		if slices.Contains(got.commits[:i], commit) {
			continue
		}
		err = errors.Join(err, branchHas(wt, branch, commit))
	}
	if _, ok := p.step.(worker.ChangesNoCode); ok {
		err = errors.Join(err, headStayed(call.Called().Head, head))
	}
	if got.stepCheck != nil {
		err = errors.Join(err, got.stepCheck(d, append(slices.Clip(p.records), Record{Payload: &ended})))
	}
	if got.prBody != "" {
		if err = errors.Join(err, d.checkNewBody(p.records, got.prBody)); err == nil {
			err = d.checkNewBodyFits(p.records, ended, got)
		}
	}
	if w, waits := onlyWaits(err); waits {
		return ended, w
	}
	return refuseReturn(ended, faultsIn(err)), nil
}

// refuseReturn is ended, refused for every reason in err, after any it was refused for
// already. With no err, it's ended as it was.
func refuseReturn(ended CallEnded, err error) CallEnded {
	if err == nil {
		return ended
	}
	if ended.Outcome == callRefused {
		err = errors.Join(errors.New(ended.Why), err)
	}
	ended.Outcome, ended.Why, ended.Result = callRefused, err.Error(), nil
	return ended
}

// branchHead is the head of t's branch here, in full. It fails once crew cleanup
// has emptied t's worktree key: git given no directory reads whatever repo crew
// runs in.
func branchHead(t Task) (string, error) {
	if t.Worktree() == "" {
		return "", fmt.Errorf("%s has no worktree", t.ID())
	}
	return git(t.Worktree(), "rev-parse", "--verify", "refs/heads/"+t.Branch())
}

// clean checks that the worktree wt has no uncommitted changes.
func clean(wt string) error {
	out, err := uncommitted(wt)
	if err != nil {
		return fmt.Errorf("crew couldn't check that the worktree is clean: %w", err)
	}
	if out != "" {
		return errors.New("the worktree has uncommitted changes")
	}
	return nil
}

// onBranch checks that the worktree wt has the task's branch checked out, so
// the head crew records is the branch's.
func onBranch(wt, branch string) error {
	on, unread := checkedOut(wt)
	return wrongBranch(branch, on, unread)
}

// wrongBranch is why a worktree that checkedOut read as on, or couldn't read,
// isn't on branch. It's nil when it is.
func wrongBranch(branch, on string, unread error) error {
	if unread != nil {
		return fmt.Errorf("crew couldn't check that the worktree is on the task's branch: %w", unread)
	}
	if on != branch {
		return fmt.Errorf("the worktree isn't on the task's branch, %s", branch)
	}
	return nil
}

// checkedOut is the branch the worktree wt has checked out, or "" for a
// detached HEAD, which symbolic-ref exits with status 1 for.
func checkedOut(wt string) (string, error) {
	head, err := git(wt, "symbolic-ref", "--quiet", "HEAD")
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
		return "", nil
	}
	return strings.TrimPrefix(head, "refs/heads/"), err
}

// detached says whether the worktree wt is on no branch, as a restack that crew was
// stopped in may leave it.
func detached(wt string) bool {
	on, unread := checkedOut(wt)
	return unread == nil && on == ""
}

// branchHas checks that commit is a full SHA, and that the task's branch, in
// the worktree wt's repo, holds it. A name like HEAD is a commit to git too,
// but which one depends on where git looks. Both git commands answer no with
// exit status 1: rev-parse for a commit git doesn't know, merge-base for one
// the branch doesn't hold.
func branchHas(wt, branch string, commit worker.Commit) error {
	if !fullSHA.MatchString(string(commit)) {
		return fmt.Errorf("it names %q as a commit, which isn't a full SHA", commit)
	}
	_, err := git(wt, "rev-parse", "--verify", "--quiet", string(commit)+"^{commit}")
	if err == nil {
		_, err = git(wt, "merge-base", "--is-ancestor", string(commit), "refs/heads/"+branch)
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
		return fmt.Errorf("it names commit %s, which isn't on the task's branch", commit)
	}
	if err != nil {
		return fmt.Errorf("crew couldn't check that the task's branch holds commit %s: %w", commit, err)
	}
	return nil
}
