package main

import "testing"

func TestWithoutDelivered(t *testing.T) {
	c := twoProjects(t)
	reportTask(t, c, "p", "001-merged", false, "status: merged")
	reportTask(t, c, "p", "002-done-spike", false, "status: done", "kind: spike")
	reportTask(t, c, "p", "003-abandoned", false, "status: abandoned")
	reportTask(t, c, "p", "004-working", false, "status: working")
	reportTask(t, c, "p", "005-twin-a", false, "status: working")
	reportTask(t, c, "p", "006-twin-b", false, "status: working")
	reportTask(t, c, "q", "001-merged-elsewhere", false, "status: merged")
	reportTask(t, c, "q", "002-working-elsewhere", false, "status: working")
	task := reportTask(t, c, "p", "010-waiting", false, "status: ready")

	for _, tc := range []struct{ name, value, want string }{
		{"drops merged and done, keeping the order of the rest", "004-working 001-merged 003-abandoned 002-done-spike", "004-working 003-abandoned"},
		{"reads short numbers", "4 1 2 3", "4 3"},
		{"reads commas", "004-working, 001-merged,002-done-spike", "004-working"},
		{"reads brackets", "[001-merged 003-abandoned]", "003-abandoned"},
		{"clears a list of only delivered tasks", "1, 2", ""},
		{"keeps a list with nothing to drop as written", "[4, 3]", "[4, 3]"},
		{"keeps an entry that names no task", "nonesuch 1 4", "nonesuch 4"},
		{"keeps an entry that names several tasks", "twin 1", "twin"},
		{"reads only the task's own project", "001-merged-elsewhere 1", "001-merged-elsewhere"},
		{"drops a merged task in another project", "q/1 4", "4"},
		{"keeps a task in another project that isn't delivered", "q/2, q/1", "q/2"},
		{"keeps an entry naming a project that doesn't exist", "nowhere/1, 1", "nowhere/1"},
		{"keeps an empty value", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := c.withoutDelivered(task, tc.value); got != tc.want {
				t.Errorf("withoutDelivered(%q) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
}

func TestCheckGoAheadOnATaskInAnotherProject(t *testing.T) {
	c := twoProjects(t)
	reportTask(t, c, "q", "001-checkout", false, "status: working")
	reportTask(t, c, "q", "002-dropped", false, "status: abandoned")
	waiting := reportTask(t, c, "p", "010-waiting", false, "status: ready")
	for _, tc := range []struct{ name, value, want, refusal string }{
		{"records it with the project", "q/1 merged", "q/001-checkout merged", ""},
		{"refuses a status the task's kind never reaches", "q/1 done", "",
			"a go-ahead can wait for q/001-checkout to be pr-open or merged, not 'done'"},
		{"refuses an abandoned task", "q/2 merged", "",
			"q/002-dropped is abandoned, so a go-ahead waiting on it would never be met"},
		{"refuses a task the project doesn't have", "q/9 merged", "",
			"go_ahead: 'q/9' doesn't match exactly one task in q"},
		{"refuses a project that doesn't exist", "nowhere/1 merged", "",
			"go_ahead: 'nowhere/1' doesn't match exactly one task in p"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := c.checkGoAhead(waiting, tc.value)
			if tc.refusal != "" {
				if err == nil || err.Error() != tc.refusal {
					t.Errorf("checkGoAhead(%q) = %q, %v; want the refusal %q", tc.value, got, err, tc.refusal)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("checkGoAhead(%q) = %q, %v; want %q", tc.value, got, err, tc.want)
			}
		})
	}
}
