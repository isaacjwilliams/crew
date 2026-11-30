package main

import (
	"fmt"
	"testing"
)

// crew ask works out from the task who asks and who it waits on: a worker's
// question and split proposal wait on the goal lead in a goal and on the user
// outside one, and a draft's question parks it for the user.
func TestAskedOnWorksOutWhoAsksAndWhoItWaitsOn(t *testing.T) {
	for _, c := range []struct {
		status, goal string
		split        bool
		want         string
	}{
		{"working", "002-g", false, "worker worker goal-lead"},
		{"working", "002-g", true, "split worker goal-lead"},
		{"needs-input", "", false, "worker worker user"},
		{"pr-open", "", true, "split worker user"},
		{"draft", "002-g", false, "parked goal-lead user"},
		{"draft", "", false, "parked lead user"},
	} {
		task := learnTask(t, fmt.Sprintf("---\nid: 1\nstatus: %s\ngoal: %s\n---\n## Open questions\n\n## Log\n", c.status, c.goal))
		q, err := askedOn(task, c.split)
		if err != nil {
			t.Errorf("askedOn(%s, goal %q, split %v) = %v", c.status, c.goal, c.split, err)
			continue
		}
		if got := fmt.Sprintf("%s %s %s", q.Kind, q.Asker, q.For); got != c.want {
			t.Errorf("askedOn(%s, goal %q, split %v) = %s, want %s", c.status, c.goal, c.split, got, c.want)
		}
	}
}

func TestAskedOnRefusesAFinishedTaskAndASplitOnADraft(t *testing.T) {
	for _, c := range []struct {
		status string
		split  bool
		want   string
	}{
		{"merged", false, "001-a is 'merged': a question is asked on a draft, to park it, or by the worker of a task in flight"},
		{"ready", false, "001-a is 'ready': a question is asked on a draft, to park it, or by the worker of a task in flight"},
		{"draft", true, "001-a is a draft: only a worker proposes to split its branch"},
	} {
		task := learnTask(t, "---\nid: 1\nstatus: "+c.status+"\n---\n## Open questions\n\n## Log\n")
		if _, err := askedOn(task, c.split); err == nil || err.Error() != c.want {
			t.Errorf("askedOn(%s, split %v) = %v, want %q", c.status, c.split, err, c.want)
		}
	}
}
