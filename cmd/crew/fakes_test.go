package main

// Go fakes for the claude, gh and wt commands crew runs through tools
// (tools.go). Each answers the command lines crew builds, and prints what the
// real tool would, so a test runs crew's own reading of that output. Git stays
// real: the fakes run it on the test's repos.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakes stands in for claude, gh and wt. crew reads GitHub from several
// goroutines at once (readPRs), so each command is answered under a lock.
type fakes struct {
	mu     sync.Mutex
	claude fakeClaude
	gh     fakeGH
	wt     fakeWT
	slept  time.Duration // the time crew waited on the tools
	misses []string      // command lines no fake knows
}

// newFakes are fakes that fail t, once it ends, if crew ran a command line
// none of them knows.
func newFakes(t *testing.T) *fakes {
	t.Helper()
	f := &fakes{}
	t.Cleanup(func() {
		for _, m := range f.misses {
			t.Errorf("no fake answers %s", m)
		}
	})
	return f
}

func (f *fakes) run(cmd *exec.Cmd) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	stdout, stderr := writerOr(cmd.Stdout), writerOr(cmd.Stderr)
	var known bool
	var err error
	switch cmd.Args[0] {
	case "claude":
		known, err = f.claude.run(cmd.Args[1:], cmd.Dir, stdout)
	case "gh":
		known, err = f.gh.run(cmd.Args[1:], stdout, stderr)
	case "wt":
		known, err = f.wt.run(cmd.Args[1:], stdout, stderr)
	}
	if !known {
		f.misses = append(f.misses, fmt.Sprintf("%q", cmd.Args))
		return fakeExit(127)
	}
	return err
}

func (f *fakes) sleep(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.slept += d
}

func writerOr(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// fakeExit is a tool's non-zero exit.
type fakeExit int

func (e fakeExit) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

// match reads args against a command line, where "*" takes any one argument,
// and gives back what each "*" took.
func match(args []string, pattern ...string) ([]string, bool) {
	if len(args) != len(pattern) {
		return nil, false
	}
	var took []string
	for i, p := range pattern {
		switch {
		case p == "*":
			took = append(took, args[i])
		case p != args[i]:
			return nil, false
		}
	}
	return took, true
}

// fakeClaude is claude's background sessions, as `claude agents --json --all`
// lists them, and what launching one does.
type fakeClaude struct {
	Jobs []fakeJob
	// FailResume makes `--resume … --bg` fail as it does for a session claude
	// can't find.
	FailResume bool
	// LaunchSays, when it's set, is all a `--bg` launch prints, and the launch
	// exits with LaunchExit.
	LaunchSays string
	LaunchExit int
	// A launched session never shows in claude agents (NeverListed), or never
	// writes its prompt to its transcript (NeverPrompted).
	NeverListed, NeverPrompted bool
	Launches                   [][]string // every `--bg` launch's arguments, in order
	fresh                      int        // the fresh sessions launched
}

// fakeJob is a background session.
type fakeJob struct {
	ID, State, Status, SessionID, Name string
	Open                               bool // its process runs: claude agents gives its pid
	Stuck                              bool // `claude stop` leaves its process running
}

func (c *fakeClaude) job(id string) *fakeJob {
	for i := range c.Jobs {
		if c.Jobs[i].ID == id {
			return &c.Jobs[i]
		}
	}
	return nil
}

func (c *fakeClaude) run(args []string, dir string, stdout io.Writer) (bool, error) {
	if _, ok := match(args, "agents", "--json", "--all"); ok {
		return true, json.NewEncoder(stdout).Encode(c.listing())
	}
	if job, ok := match(args, "stop", "*"); ok {
		if j := c.job(job[0]); j != nil && !j.Stuck {
			j.Open, j.State, j.Status = false, "stopped", ""
		}
		return true, nil
	}
	if job, ok := match(args, "rm", "*"); ok {
		c.Jobs = slices.DeleteFunc(c.Jobs, func(j fakeJob) bool { return j.ID == job[0] })
		return true, nil
	}
	if slices.Contains(args, "--bg") {
		return true, c.launch(args, dir, stdout)
	}
	return false, nil
}

// listing is what `claude agents --json --all` prints.
func (c *fakeClaude) listing() []map[string]any {
	l := []map[string]any{}
	for _, j := range c.Jobs {
		e := map[string]any{"id": j.ID, "kind": "background", "state": j.State, "sessionId": j.SessionID, "name": j.Name, "pid": nil}
		if j.Open {
			e["pid"] = 4242
		}
		if j.Status != "" {
			e["status"] = j.Status
		}
		l = append(l, e)
	}
	return l
}

// launch starts a session: the one `--resume` names, in place, or a fresh one.
// Its job ID is the first 8 characters of its session ID, printed in color.
// It writes the prompt to the session's transcript, under the Claude config
// directory, as the real one does.
func (c *fakeClaude) launch(args []string, dir string, stdout io.Writer) error {
	c.Launches = append(c.Launches, args)
	if c.LaunchSays != "" {
		fmt.Fprintln(stdout, c.LaunchSays)
		if c.LaunchExit != 0 {
			return fakeExit(c.LaunchExit)
		}
		return nil
	}
	session, name := flagValue(args, "--resume"), flagValue(args, "--name")
	if session != "" && c.FailResume {
		fmt.Fprintln(stdout, "Error: session not found")
		return fakeExit(1)
	}
	if session == "" {
		c.fresh++
		session = fmt.Sprintf("%08x-fake", c.fresh)
	}
	turn := map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": args[len(args)-1]}}
	if c.NeverPrompted {
		turn = map[string]any{"type": "file-history-snapshot"}
	}
	if err := appendTranscript(session, dir, turn); err != nil {
		return err
	}
	id := session[:min(8, len(session))]
	if !c.NeverListed {
		j := c.job(id)
		if j == nil {
			c.Jobs = append(c.Jobs, fakeJob{ID: id, SessionID: session, Name: name})
			j = &c.Jobs[len(c.Jobs)-1]
		}
		j.State, j.Status, j.Open = "working", "busy", true
	}
	fmt.Fprintf(stdout, "backgrounded · \x1b[36m%s\x1b[39m · fake\n", id)
	return nil
}

// flagValue is the argument after flag, or "".
func flagValue(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

var notPathChar = regexp.MustCompile(`[^A-Za-z0-9]`)

// appendTranscript adds an entry to a session's transcript, making it, as
// Claude Code does, in a folder named for the directory the session runs in.
func appendTranscript(session, dir string, entry any) error {
	path := transcript(session)
	if path == "" {
		path = filepath.Join(claudeTranscripts(), notPathChar.ReplaceAllString(dir, "-"), session+".jsonl")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

// fakeGH is GitHub as gh shows it: the PRs it holds.
type fakeGH struct {
	PRs  []fakePR
	Down bool // GitHub can't be reached
}

// fakePR is a PR with what `gh pr view --json` reports of it.
type fakePR struct {
	URL, Branch    string
	State          string // OPEN, MERGED or CLOSED
	Draft          bool
	ReviewDecision string // APPROVED, CHANGES_REQUESTED, …
	Base           string
	Mergeable      string // MERGEABLE, CONFLICTING or UNKNOWN
}

func (g *fakeGH) run(args []string, stdout, stderr io.Writer) (bool, error) {
	branch, list := match(args, "pr", "list", "--head", "*", "--state", "all", "--json", "url", "--jq", ".[0].url // empty")
	view, viewing := match(args, "pr", "view", "*", "--json", "*")
	if !list && !viewing {
		return false, nil
	}
	if g.Down {
		fmt.Fprintln(stderr, "error connecting to api.github.com")
		return true, fakeExit(1)
	}
	for _, pr := range g.PRs {
		switch {
		case list && pr.Branch == branch[0]:
			fmt.Fprintln(stdout, pr.URL)
			return true, nil
		case viewing && pr.URL == view[0]:
			return true, json.NewEncoder(stdout).Encode(pr.fields(strings.Split(view[1], ",")))
		}
	}
	if viewing {
		fmt.Fprintf(stderr, "no pull requests found for %s\n", view[0])
		return true, fakeExit(1)
	}
	return true, nil
}

// fields is the JSON `gh pr view --json <names>` prints: those fields only.
func (pr fakePR) fields(names []string) map[string]any {
	all := map[string]any{
		"state": pr.State, "isDraft": pr.Draft, "reviewDecision": pr.ReviewDecision, "updatedAt": "2026-09-25T21:31:00Z",
		"baseRefName": pr.Base, "statusCheckRollup": []any{}, "mergeable": pr.Mergeable, "mergeStateStatus": "CLEAN",
	}
	v := map[string]any{}
	for _, n := range names {
		v[n] = all[n]
	}
	return v
}

// fakeWT is Worktrunk's `wt switch` as crew runs it: it makes a real git
// worktree.
type fakeWT struct {
	Unapproved bool // the repo's hooks need approval, which wt can't ask for without a terminal
}

func (w *fakeWT) run(args []string, stdout, stderr io.Writer) (bool, error) {
	var repo, setPath, branch, base string
	if took, ok := match(args, "-C", "*", "switch", "--no-cd", "--format", "json", "--config-set", "*", "*"); ok {
		repo, setPath, branch = took[0], took[1], took[2]
	} else if took, ok := match(args, "-C", "*", "switch", "--no-cd", "--format", "json", "--config-set", "*", "--create", "--base", "*", "*"); ok {
		repo, setPath, base, branch = took[0], took[1], took[2], took[3]
	} else {
		return false, nil
	}
	if w.Unapproved {
		fmt.Fprintln(stderr, "✗ Cannot prompt for approval in non-interactive environment")
		return true, fakeExit(1)
	}
	value, ok := strings.CutPrefix(setPath, "worktree-path=")
	var path string
	if !ok || json.Unmarshal([]byte(value), &path) != nil {
		fmt.Fprintf(stderr, "fake wt: can't read %q\n", setPath)
		return true, fakeExit(1)
	}
	add := []string{"-C", repo, "worktree", "add", "--quiet", path, branch}
	if base != "" {
		add = []string{"-C", repo, "worktree", "add", "--quiet", "--no-track", "-b", branch, path, base}
	}
	if said, err := exec.Command("git", add...).CombinedOutput(); err != nil {
		stderr.Write(said)
		return true, fakeExit(1)
	}
	return true, json.NewEncoder(stdout).Encode(map[string]any{"action": "created", "branch": branch, "path": path})
}
