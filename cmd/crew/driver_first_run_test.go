package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// implemented is an implementing call's return.
func implemented(r worker.Implemented) string {
	b, err := json.Marshal(worker.Return[worker.Implemented]{Result: &r})
	if err != nil {
		panic(err)
	}
	return string(b)
}

// commits makes one commit for each message, and gives them as a result names
// them.
func (g gitRepo) commits(msgs ...string) []worker.Commit {
	var made []worker.Commit
	for _, msg := range msgs {
		made = append(made, worker.Commit(g.commit(msg)))
	}
	return made
}

// An implementing call's return has to name the branch's head, say which commit
// pins the change's behaviour or why none does, and on a fix name a test commit
// before the fix. Each case gives the return, and the reasons crew refuses it.
func TestDriverRefusesAnImplementingReturn(t *testing.T) {
	const noProof = "the task is a fix, and it doesn't name the commit whose test fails on the defect and the one that fixes it (proven)"
	notBefore := func(what string, commit worker.Commit, change string, at worker.Commit) string {
		return "its " + what + " commit, " + string(commit) + ", isn't one of the branch's own commits before " + change + ", " + string(at)
	}
	for name, c := range map[string]struct {
		kind Kind
		ret  func(wt gitRepo) (worker.Implemented, []string)
	}{
		"a head that isn't the branch's": {KindBuild, func(wt gitRepo) (worker.Implemented, []string) {
			made := wt.commits("change", "more")
			return worker.Implemented{Head: made[0], NoPin: "all new"},
				[]string{"it gives " + string(made[0]) + " as the branch's head, which is " + string(made[1])}
		}},
		"no word on a pin": {KindBuild, func(wt gitRepo) (worker.Implemented, []string) {
			return worker.Implemented{Head: wt.commits("change")[0], NoPin: " "},
				[]string{"it gives neither a commit that pins behaviour (pinned) nor why there's none (no_pin)"}
		}},
		"a pin, and why there's none": {KindBuild, func(wt gitRepo) (worker.Implemented, []string) {
			made := wt.commits("pin", "change")
			return worker.Implemented{Head: made[1], Pinned: &worker.Pinned{Commit: made[0], What: "paging"}, NoPin: "all new"},
				[]string{"it gives both a commit that pins behaviour (pinned) and why there's none (no_pin)"}
		}},
		"a pin with nothing after it, that says nothing": {KindBuild, func(wt gitRepo) (worker.Implemented, []string) {
			head := wt.commits("change", "pin")[1]
			return worker.Implemented{Head: head, Pinned: &worker.Pinned{Commit: head}},
				[]string{notBefore("pin", head, "the change", head), "it doesn't say what its pin commit pins"}
		}},
		"a pin of the base's": {KindBuild, func(wt gitRepo) (worker.Implemented, []string) {
			base := worker.Commit(wt.git("rev-parse", "origin/main"))
			head := wt.commits("change")[0]
			return worker.Implemented{Head: head, Pinned: &worker.Pinned{Commit: base, What: "paging"}},
				[]string{notBefore("pin", base, "the change", head)}
		}},
		"a fix with no proof": {KindFix, func(wt gitRepo) (worker.Implemented, []string) {
			return worker.Implemented{Head: wt.commits("fix")[0], NoPin: "the failing test"}, []string{noProof}
		}},
		"a fix whose test came after it": {KindFix, func(wt gitRepo) (worker.Implemented, []string) {
			made := wt.commits("fix", "test")
			return worker.Implemented{Head: made[1], NoPin: "the failing test", Proven: &worker.Proven{Test: made[1], Fix: made[0]}},
				[]string{notBefore("test", made[1], "its fix commit", made[0])}
		}},
		"a fix whose test is in the same commit": {KindFix, func(wt gitRepo) (worker.Implemented, []string) {
			head := wt.commits("fix and test")[0]
			return worker.Implemented{Head: head, NoPin: "the failing test", Proven: &worker.Proven{Test: head, Fix: head}},
				[]string{notBefore("test", head, "its fix commit", head)}
		}},
		"a fix whose pin came after it": {KindFix, func(wt gitRepo) (worker.Implemented, []string) {
			made := wt.commits("test", "fix", "pin", "more")
			return worker.Implemented{Head: made[3], Pinned: &worker.Pinned{Commit: made[2], What: "paging"}, Proven: &worker.Proven{Test: made[0], Fix: made[1]}},
				[]string{notBefore("pin", made[2], "the change", made[1])}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Implementing{}, "kind: "+string(c.kind))
			ret, why := c.ret(gitRepo{t, task.Worktree()})
			f.wantRefused(t, task, worker.Implementing{}, agenttest.Returns(implemented(ret)), strings.Join(why, "\n"))
		})
	}
}
