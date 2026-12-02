package main

import (
	"strings"
	"testing"
)

func TestProposalAuthor(t *testing.T) {
	for source, want := range map[string]string{
		"gardener": "the gardener", "misses": "the misses agent", "user": "the user", "lead": "a lead",
		"worker:007-saved-filters": "the worker on 007-saved-filters", "": "", "bob": "",
	} {
		pr := Proposal{docWith(t, "---\nsource: "+source+"\n---\n## Log\n")}
		if got := pr.Author(); got != want {
			t.Errorf("Author for source %q = %q, want %q", source, got, want)
		}
	}
}

func TestProposalTaskContext(t *testing.T) {
	short := Proposal{docWith(t, "---\nsource: user\nrevisit_when: a second rule varies by place\n---\n# T\n\n"+
		"## Evidence\n<!-- bullets -->\n\n## Why it matters\nRules vary by place.\n\n## Proposal\n<!-- target -->\n\n## First step\n\n## Log\n")}
	want := "From proposal `001-a.md` (" + short.Path + "), written by the user. Run normal intake: confirm the objective and its gates with the user.\n" +
		"\nRevisit when: a second rule varies by place\n" +
		"\nWhy it matters:\nRules vary by place.\n"
	if got := short.TaskContext(); got != want {
		t.Errorf("a short proposal's context:\n%s\nwant:\n%s", got, want)
	}

	full := Proposal{docWith(t, "---\nid: 1\n---\n# T\n\n## Why it matters\nw\n\n## Proposal\np\n\n## First step\nf\n\n## Log\n")}
	want = "From proposal `001-a.md` (" + full.Path + "). Run normal intake: confirm the objective and its gates with the user.\n" +
		"\nWhy it matters:\nw\n\nProposal:\np\n\nFirst step:\nf\n"
	if got := full.TaskContext(); got != want {
		t.Errorf("a proposal without a source:\n%s\nwant:\n%s", got, want)
	}
}

func TestProposalCheckSetKeepsAnAcceptedProposalOnItsTask(t *testing.T) {
	for _, c := range []struct {
		status, task, key, value string
		refused                  bool
	}{
		{"accepted", "047-a", "task", "048-b", true},
		{"accepted", "047-a", "task", "", true},
		{"accepted", "047-a", "status", "open", true},
		{"accepted", "047-a", "task", "047-a", false},
		{"accepted", "047-a", "status", "accepted", false},
		{"accepted", "047-a", "size", "S", false},
		{"accepted", "", "status", "open", false},
		{"open", "047-a", "task", "048-b", false},
		{"open", "", "status", "accepted", false},
	} {
		pr := Proposal{docWith(t, "---\nstatus: "+c.status+"\ntask: "+c.task+"\n---\n## Log\n")}
		err := pr.CheckSet(c.key, c.value)
		if (err != nil) != c.refused {
			t.Errorf("CheckSet(%s, %q) on a proposal %s for task %q = %v, want refused %v", c.key, c.value, c.status, c.task, err, c.refused)
		}
		if err != nil && !strings.Contains(err.Error(), "accepted for task 047-a,") {
			t.Errorf("the refusal doesn't name the task: %v", err)
		}
	}
}
