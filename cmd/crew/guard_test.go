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

// Contract: guard/G3
// Contract: guard/G4
// Contract: guard/G6
// Contract: guard/G7
// Contract: guard/G8
// Contract: guard/G9
// Contract: guard/G11
// Contract: guard/G12
// Contract: guard/G13
// Contract: guard/G14
// Contract: guard/G15
// Contract: guard/G16
func TestGuard(t *testing.T) {
	sb := t.TempDir()
	home := filepath.Join(sb, "crew")
	main, wt := newWorktree(t, sb)
	scratch := filepath.Join(sb, "tmp")
	for _, d := range []string{home + "/projects", home + "/bin", scratch, sb + "/elsewhere"} {
		os.MkdirAll(d, 0o755)
	}
	os.Symlink(filepath.Join(home, "bin"), filepath.Join(wt, "into-home"))
	os.Symlink(filepath.Join(home, "projects"), filepath.Join(sb, "elsewhere", "ledger"))
	os.Symlink("loop", filepath.Join(wt, "loop"))
	os.MkdirAll(main+"/sub", 0o755)
	os.Symlink(main+"/sub", filepath.Join(wt, "into-main"))

	cases := []struct {
		allow      bool
		role, cwd  string
		path       string
		projectDir string
	}{
		{true, "worker", wt, wt + "/src/a.ts", ""},
		{true, "worker", wt, "src/rel.ts", ""},
		{false, "worker", wt, main + "/src/a.ts", ""},
		{false, "worker", wt, wt + "/../main/x", ""},
		{true, "worker", wt, home + "/projects/p/tasks/001-x.md", ""},
		{true, "worker", home, wt + "/src/a.ts", wt},
		{false, "worker", main, main + "/a", ""},
		{false, "worker", sb, sb + "/elsewhere/a", ""},
		{false, "lead", main, main + "/a", ""},
		{true, "lead", main, home + "/projects/p/tasks/001-x.md", ""},
		{true, "lead", main, home + "/reports/x.md", ""},
		{false, "lead", main, home + "/bin/crew", ""},
		{false, "lead", main, home, ""},
		{false, "gardener", wt, wt + "/a", ""},
		{true, "gardener", wt, home + "/projects/p/proposals/x.md", ""},
		{false, "worker", wt, home + "/projects/p/memory.md", ""},
		{false, "gardener", wt, home + "/projects/p/memory.md", ""},
		{false, "worker", wt, home + "/projects/p/Memory.md", ""},
		{true, "lead", main, home + "/projects/p/memory.md", ""},
		{true, "worker", wt, home + "/projects/p/memory-suggestions.md", ""},
		{true, "lead", main, scratch + "/notes.md", ""},
		// Judged by where a symlink leads, both ways.
		{false, "worker", wt, wt + "/into-home/crew", ""},
		{true, "lead", main, sb + "/elsewhere/ledger/p/tasks/1.md", ""},
		// A relative path is judged the same way: its ".." applies to where the
		// symlink before it leads, not to the link's own folder.
		{false, "worker", wt, "into-home/../bin/crew", ""},
		{false, "worker", wt, "into-main/../a", ""},
		{true, "lead", sb, "elsewhere/ledger/../projects/p/tasks/1.md", ""},
		// A path that can't be worked out is blocked.
		{false, "worker", wt, wt + "/loop/a", ""},
	}
	for _, c := range cases {
		g := guard{role: c.role, home: home, scratch: []string{scratch}, projectDir: c.projectDir}
		err := g.check(hookInput(c.cwd, c.path))
		if (err == nil) != c.allow {
			t.Errorf("%s in %s editing %s: allowed=%v, want %v (%v)", c.role, c.cwd, c.path, err == nil, c.allow, err)
		}
	}

	// No role edits records or the ledger's format, whatever the case of the name,
	// and the message names the commands that write them.
	for _, role := range []string{"lead", "worker", "gardener"} {
		for _, f := range []string{"tasks/001-x.records.jsonl", "tasks/001-x.Records.JSONL", "goals/001-g.records.jsonl", "memory-suggestions.records.jsonl", "Memory-Suggestions.Records.jsonl", "ledger-format"} {
			err := (guard{role: role, home: home, projectDir: wt}).check(hookInput(main, home+"/projects/p/"+f))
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

	// A gardener blocked outside the ledger is told where it may write.
	err := (guard{role: "gardener", home: home}).check(hookInput(wt, wt+"/a"))
	if want := "the gardener only writes to the ledger"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("a gardener's edit outside the ledger: %v; want it blocked, saying %q", err, want)
	}

	// A home whose path has glob characters in it guards its memory all the same.
	for _, name := range []string{"crew[1]", "crew[x"} {
		h := filepath.Join(sb, name)
		os.MkdirAll(h+"/projects/p", 0o755)
		g := guard{role: "worker", home: h, projectDir: wt}
		if g.check(hookInput(wt, h+"/projects/p/memory.md")) == nil {
			t.Errorf("a worker's edit of memory.md in the home %s was allowed", h)
		}
	}

	g := guard{role: "lead", home: home}
	if g.check([]byte("{not json")) == nil {
		t.Error("malformed hook input was allowed")
	}
	if err := g.check([]byte(`{"cwd": "/", "tool_input": {}}`)); err != nil {
		t.Errorf("a tool call without a path was blocked: %v", err)
	}
}

// Contract: guard/G12
// Contract: guard/G19
func TestGuardKeepsTheLaunchSettingsForTheUser(t *testing.T) {
	// The guard names the file by its resolved path, and a Mac's temp folder
	// is behind a symlink.
	sb, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(sb, "crew")
	main, wt := newWorktree(t, sb)
	os.MkdirAll(home+"/projects/p/tasks", 0o755)
	for _, role := range []string{"lead", "worker", "gardener"} {
		for _, f := range []string{"project.env", "local.env", "worker-settings.json", "Project.ENV", "LOCAL.env", "Worker-Settings.json"} {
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
