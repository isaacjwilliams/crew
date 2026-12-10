package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runIn(t *testing.T, dir string, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

// newWorktree makes a repo's main checkout, sb/main, and a worktree of it,
// sb/wt, like the one crew dispatch makes for a worker.
func newWorktree(t *testing.T, sb string) (main, wt string) {
	t.Helper()
	main, wt = filepath.Join(sb, "main"), filepath.Join(sb, "wt")
	os.MkdirAll(main, 0o755)
	runIn(t, main, "git", "init", "-q")
	runIn(t, main, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init")
	runIn(t, main, "git", "worktree", "add", "-q", "-b", "agent/x", wt)
	return main, wt
}

func hookInput(cwd, path string) []byte {
	b, _ := json.Marshal(map[string]any{"cwd": cwd, "tool_input": map[string]string{"file_path": path}})
	return b
}

// guardSandbox is where the guard's tests edit: a crew home, a repo's main
// checkout and a worker's worktree of it, a scratch directory, a folder outside
// them all, and symlinks between them.
type guardSandbox struct {
	sb, home, main, wt, scratch string
}

func newGuardSandbox(t *testing.T) guardSandbox {
	t.Helper()
	sb := t.TempDir()
	s := guardSandbox{sb: sb, home: filepath.Join(sb, "crew"), scratch: filepath.Join(sb, "tmp")}
	s.main, s.wt = newWorktree(t, sb)
	for _, d := range []string{s.home + "/projects", s.home + "/bin", s.scratch, sb + "/elsewhere"} {
		os.MkdirAll(d, 0o755)
	}
	os.Symlink(filepath.Join(s.home, "bin"), filepath.Join(s.wt, "into-home"))
	os.Symlink(filepath.Join(s.home, "projects"), filepath.Join(sb, "elsewhere", "ledger"))
	os.Symlink("loop", filepath.Join(s.wt, "loop"))
	os.MkdirAll(s.main+"/sub", 0o755)
	os.Symlink(s.main+"/sub", filepath.Join(s.wt, "into-main"))
	return s
}

// edit is a role's edit of path, from cwd, and whether the guard allows it.
type edit struct {
	allow      bool
	role, cwd  string
	path       string
	projectDir string
}

// checkEdits runs each edit past a guard for its role, in the sandbox.
func (s guardSandbox) checkEdits(t *testing.T, edits []edit) {
	t.Helper()
	for _, e := range edits {
		g := guard{role: e.role, home: s.home, scratch: []string{s.scratch}, projectDir: e.projectDir}
		err := g.check(hookInput(e.cwd, e.path))
		if (err == nil) != e.allow {
			t.Errorf("%s in %s editing %s: allowed=%v, want %v (%v)", e.role, e.cwd, e.path, err == nil, e.allow, err)
		}
	}
}

// Contract: guard/G3
func TestGuardBlocksHookInputThatIsntJSON(t *testing.T) {
	if (guard{role: "lead", home: t.TempDir()}).check([]byte("{not json")) == nil {
		t.Error("malformed hook input was allowed")
	}
}

// Contract: guard/G4
func TestGuardChecksFilePathFromTheHooksCwd(t *testing.T) {
	s := newGuardSandbox(t)
	s.checkEdits(t, []edit{{true, "worker", s.wt, "src/rel.ts", ""}})
	if err := (guard{role: "lead", home: s.home}).check([]byte(`{"cwd": "/", "tool_input": {}}`)); err != nil {
		t.Errorf("a tool call without a path was blocked: %v", err)
	}
}

// Contract: guard/G6
func TestGuardJudgesAPathByWhereItLeads(t *testing.T) {
	s := newGuardSandbox(t)
	s.checkEdits(t, []edit{
		// Both ways: out of the worktree into the home, and into the ledger
		// from outside the home.
		{false, "worker", s.wt, s.wt + "/into-home/crew", ""},
		{true, "lead", s.main, s.sb + "/elsewhere/ledger/p/tasks/1.md", ""},
		// A relative path is judged the same way: its ".." applies to where the
		// symlink before it leads, not to the link's own folder.
		{false, "worker", s.wt, "into-home/../bin/crew", ""},
		{false, "worker", s.wt, "into-main/../a", ""},
		{true, "lead", s.sb, "elsewhere/ledger/../projects/p/tasks/1.md", ""},
	})
}

// Contract: guard/G7
func TestGuardBlocksAPathItCantResolve(t *testing.T) {
	s := newGuardSandbox(t)
	s.checkEdits(t, []edit{{false, "worker", s.wt, s.wt + "/loop/a", ""}})
}

// Contract: guard/G8
func TestGuardTakesOnlyLedgerEditsInTheHome(t *testing.T) {
	s := newGuardSandbox(t)
	s.checkEdits(t, []edit{
		{true, "worker", s.wt, s.home + "/projects/p/tasks/001-x.md", ""},
		{true, "lead", s.main, s.home + "/projects/p/tasks/001-x.md", ""},
		{true, "lead", s.main, s.home + "/reports/x.md", ""},
		{true, "gardener", s.wt, s.home + "/projects/p/proposals/x.md", ""},
		{false, "lead", s.main, s.home + "/bin/crew", ""},
		{false, "lead", s.main, s.home, ""},
	})
}

// Contract: guard/G9
func TestGuardLetsOnlyTheLeadEditMemory(t *testing.T) {
	s := newGuardSandbox(t)
	memory := s.home + "/projects/p/memory.md"
	s.checkEdits(t, []edit{
		{false, "worker", s.wt, memory, ""},
		{false, "gardener", s.wt, memory, ""},
		// Contract: guard/G12
		{false, "worker", s.wt, s.home + "/projects/p/Memory.md", ""}, // memory.md, on a Mac
		{true, "lead", s.main, memory, ""},
		{true, "worker", s.wt, s.home + "/projects/p/memory-suggestions.md", ""},
	})

	// A home whose path has glob characters in it guards its memory all the same.
	for _, name := range []string{"crew[1]", "crew[x"} {
		h := filepath.Join(s.sb, name)
		os.MkdirAll(h+"/projects/p", 0o755)
		g := guard{role: "worker", home: h, projectDir: s.wt}
		if g.check(hookInput(s.wt, h+"/projects/p/memory.md")) == nil {
			t.Errorf("a worker's edit of memory.md in the home %s was allowed", h)
		}
	}
}

// Contract: guard/G11
func TestGuardKeepsRecordsForCrewCommands(t *testing.T) {
	s := newGuardSandbox(t)
	// No role edits records or the ledger's format, and the message names the
	// commands that write them.
	for _, role := range []string{"lead", "worker", "gardener"} {
		for _, f := range []string{
			"tasks/001-x.records.jsonl", "goals/001-g.records.jsonl", "memory-suggestions.records.jsonl", "ledger-format",
			// Contract: guard/G12
			"tasks/001-x.Records.JSONL", "Memory-Suggestions.Records.jsonl", // the same files, on a Mac
		} {
			err := (guard{role: role, home: s.home, projectDir: s.wt}).check(hookInput(s.main, s.home+"/projects/p/"+f))
			want := "crew to-learn TASK"
			switch strings.ToLower(f) {
			case "ledger-format":
				want = "only crew migrate changes it"
			case "memory-suggestions.records.jsonl":
				want = "crew keep ID"
			}
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s editing %s: %v; want it blocked, saying %q", role, f, err, want)
			}
		}
	}
}

// Contract: guard/G13
func TestGuardAllowsEditsInScratch(t *testing.T) {
	s := newGuardSandbox(t)
	s.checkEdits(t, []edit{{true, "lead", s.main, s.scratch + "/notes.md", ""}})
}

// Contract: guard/G14
func TestGuardKeepsAWorkerInItsWorktree(t *testing.T) {
	s := newGuardSandbox(t)
	s.checkEdits(t, []edit{
		{true, "worker", s.wt, s.wt + "/src/a.ts", ""},
		{false, "worker", s.wt, s.main + "/src/a.ts", ""},
		{false, "worker", s.wt, s.wt + "/../main/x", ""},
		// The session cd'd into the home: the worktree is still its project dir.
		{true, "worker", s.home, s.wt + "/src/a.ts", s.wt},
	})
}

// Contract: guard/G15
func TestGuardBlocksAWorkerStartedOutsideAWorktree(t *testing.T) {
	s := newGuardSandbox(t)
	s.checkEdits(t, []edit{
		{false, "worker", s.main, s.main + "/a", ""},       // in a repo's main checkout
		{false, "worker", s.sb, s.sb + "/elsewhere/a", ""}, // outside any repo
	})
}

// Contract: guard/G16
func TestGuardBlocksTheLeadAndTheGardenerOutsideTheHome(t *testing.T) {
	s := newGuardSandbox(t)
	s.checkEdits(t, []edit{
		{false, "lead", s.main, s.main + "/a", ""},
		{false, "gardener", s.wt, s.wt + "/a", ""},
	})
}

func TestGuardTellsTheGardenerWhereItMayWrite(t *testing.T) {
	s := newGuardSandbox(t)
	err := (guard{role: "gardener", home: s.home}).check(hookInput(s.wt, s.wt+"/a"))
	if want := "the gardener only writes to the ledger"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("a gardener's edit outside the ledger: %v; want it blocked, saying %q", err, want)
	}
}

// Contract: guard/G19
func TestGuardKeepsTheLaunchSettingsForTheUser(t *testing.T) {
	// The guard names the file by its resolved path, and a Mac's temp folder
	// is behind a symlink.
	sb, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(sb, "crew")
	main, wt := newWorktree(t, sb)
	os.MkdirAll(home+"/projects/p/tasks", 0o755)
	for _, role := range []string{"lead", "worker", "gardener"} {
		for _, f := range []string{
			"project.env", "local.env", "worker-settings.json",
			// Contract: guard/G12
			"Project.ENV", "LOCAL.env", "Worker-Settings.json", // the same files, on a Mac
		} {
			path := home + "/projects/p/" + f
			// The file tools name it as file_path (Edit, Write) or notebook_path
			// (NotebookEdit).
			for _, key := range []string{"file_path", "notebook_path"} {
				input, _ := json.Marshal(map[string]any{"cwd": wt, "tool_input": map[string]string{key: path}})
				err := (guard{role: role, home: home, projectDir: wt}).check(input)
				if want := path + " sets how the project's sessions are launched, so only the user edits it. Ask them to make the change."; err == nil || err.Error() != want {
					t.Errorf("%s editing %s as %s: %v; want it blocked, saying %q", role, f, key, err, want)
				}
			}
		}
		// A file of the same name in a task folder is ledger like any other.
		if err := (guard{role: role, home: home, projectDir: wt}).check(hookInput(main, home+"/projects/p/tasks/project.env")); err != nil {
			t.Errorf("%s editing a task folder's project.env was blocked: %v", role, err)
		}
	}
}

// Contract: guard/G5
func TestGuardChecksNotebookPathAsFilePath(t *testing.T) {
	sb := t.TempDir()
	main, wt := newWorktree(t, sb)
	// No project dir: the session's cwd, the worktree, is where it was started.
	g := guard{role: "worker", home: filepath.Join(sb, "crew")}
	for path, allow := range map[string]bool{
		wt + "/a.ipynb":   true,
		"rel.ipynb":       true,
		main + "/a.ipynb": false,
	} {
		input, _ := json.Marshal(map[string]any{"cwd": wt, "tool_input": map[string]string{"notebook_path": path}})
		if err := g.check(input); (err == nil) != allow {
			t.Errorf("a worker's notebook edit of %s: allowed=%v, want %v (%v)", path, err == nil, allow, err)
		}
	}
}

// Contract: guard/G7
func TestGuardBlocksWhenItCantResolveTheHome(t *testing.T) {
	sb := t.TempDir()
	_, wt := newWorktree(t, sb)
	os.Symlink("loop", filepath.Join(sb, "loop"))
	// The edit is in the worker's own worktree, so only the home stops it.
	g := guard{role: "worker", home: filepath.Join(sb, "loop", "crew"), projectDir: wt}
	err := g.check(hookInput(wt, wt+"/src/a.ts"))
	if err == nil || !strings.Contains(err.Error(), "can't work out where the crew home") {
		t.Errorf("an edit with a home behind a symlink loop: %v; want it blocked for the home", err)
	}
}

// Contract: guard/G6
func TestCanonical(t *testing.T) {
	sb := t.TempDir()
	sb, _ = filepath.EvalSymlinks(sb)
	os.MkdirAll(sb+"/a/b", 0o755)
	os.Symlink(sb+"/a/b", sb+"/link")
	os.Symlink("b", sb+"/a/rel")
	for in, want := range map[string]string{
		sb + "/a/b/c":             sb + "/a/b/c",
		sb + "/link/c":            sb + "/a/b/c",
		sb + "/link/../x":         sb + "/a/x",
		sb + "/a/rel/new/file":    sb + "/a/b/new/file",
		sb + "/missing/../a/rel":  sb + "/a/b",
		sb + "//a/./b/":           sb + "/a/b",
		sb + "/missing/deeper/..": sb + "/missing",
	} {
		if got, err := canonical(in); err != nil || got != want {
			t.Errorf("canonical(%s) = %s, %v; want %s", in, got, err, want)
		}
	}
	// A relative path starts from the working directory, and its ".." still
	// applies to where the link before it leads.
	t.Chdir(sb)
	if got, err := canonical("link/../x"); err != nil || got != sb+"/a/x" {
		t.Errorf("canonical(link/../x) in %s = %s, %v; want %s", sb, got, err, sb+"/a/x")
	}
}
