package main

// crew codex: one turn of an automated review by Codex, always read-only. It's
// the only way crew runs Codex.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// codexStallLimit is how long Codex may go without writing an event before crew
// stops it. Tests shorten it.
var codexStallLimit = 15 * time.Minute

// exitCodexStalled is crew codex's exit code when it stopped a stalled Codex.
const exitCodexStalled = 124

// codexReadOnly goes on every call: Codex reviews and never changes anything.
var codexReadOnly = []string{"-c", `sandbox_mode="read-only"`, "-c", `approval_policy="never"`}

func init() {
	addCommand("codex", cmdCodex)
	addHelp(helpEntry{
		section: helpTasks,
		order:   280,
		usage:   `crew codex ROOT PROMPT_FILE OUT_PREFIX`,
		text: `A read-only Codex review in ROOT: its reply in
OUT_PREFIX.md, events in OUT_PREFIX.events.jsonl,
what it cost in OUT_PREFIX.cost; exits 124 when
Codex stalls`,
	})
}

// crew codex ROOT PROMPT_FILE OUT_PREFIX
//
// Runs `codex exec` in ROOT with the prompt in PROMPT_FILE, in a new session
// each time. Codex's final message goes to OUT_PREFIX.md and its events to
// OUT_PREFIX.events.jsonl. What the run cost, however it ended, goes to
// OUT_PREFIX.cost and to stdout. It exits with Codex's status, or 124 when
// Codex wrote no event for codexStallLimit and was stopped.
func cmdCodex(c *Crew, args []string) error {
	if len(args) != 3 {
		return usage("crew codex ROOT PROMPT_FILE OUT_PREFIX")
	}
	root, prompt, out := args[0], args[1], args[2]
	if !isDir(root) {
		return fail("no such directory: %s", root)
	}
	if !isFile(prompt) {
		return fail("no such prompt file: %s", prompt)
	}
	// Codex runs in root, so make the paths absolute while they still mean what
	// the caller meant.
	for _, p := range []*string{&root, &prompt, &out} {
		*p, _ = filepath.Abs(*p)
	}
	project, err := c.defaultProject()
	if err != nil {
		return err
	}
	settings := c.Settings
	if project != "" {
		if settings, err = c.projectSettings(project); err != nil {
			return err
		}
	}

	call := codexCall{root: root, prompt: prompt, out: out, model: settings["CODEX_MODEL"], effort: settings["CODEX_MODEL_EFFORT"]}
	run, err := c.tools.runCodex(context.Background(), call)
	if err != nil {
		return err
	}
	// The review is Codex's report and status: a cost that can't be kept
	// mustn't change them.
	if err := os.WriteFile(out+".cost", []byte(run.cost.String()+"\n"), 0o644); err != nil {
		warn("can't keep what the run cost: %v", err)
	}
	if run.failed != "" {
		warn("%s", run.failed)
	}
	fmt.Printf("final message: %s\ncost: %s\n", call.message(), run.cost)
	if run.status != 0 {
		return exitQuietly(run.status)
	}
	return nil
}

// codexCall is what one run of Codex starts from.
type codexCall struct {
	root          string // where it reads
	prompt        string // the file on its stdin
	out           string // what the files it leaves start with: <out>.md, its final message, and <out>.events.jsonl
	schema        string // the file with the JSON Schema its final message is held to, or "" for none
	model, effort string
	temp          string // where it keeps temporary files, its Codex home among them: "" for the system's
	// leavesNothing: what a run that exits by itself leaves in its process group ends
	// too. It's for a caller that says the group has ended; crew codex says no such thing.
	leavesNothing bool
}

func (call codexCall) message() string { return call.out + ".md" }
func (call codexCall) events() string  { return call.out + ".events.jsonl" }

func (call codexCall) args() []string {
	args := append([]string{"exec"}, codexReadOnly...)
	args = append(args, "-m", call.model, "-c", fmt.Sprintf("model_reasoning_effort=%q", call.effort),
		"--skip-git-repo-check", "--json", "-o", call.message())
	if call.schema != "" {
		args = append(args, "--output-schema", call.schema)
	}
	return append(args, "-C", call.root, "-")
}

// codexRun is how a run of Codex ended.
type codexRun struct {
	status int    // its exit status, or exitCodexStalled
	failed string // why its status isn't 0
	cost   runCost
}

// runCodex runs Codex as call has it, in a home made for the run. It stops Codex
// when codexStallLimit passes without an event, and once ctx is done. Its error
// is for a run crew couldn't make. A run that ended badly is no error: its
// codexRun says why.
func (t tools) runCodex(ctx context.Context, call codexCall) (codexRun, error) {
	began := time.Now()
	home, err := newReviewCodexHome(call.temp)
	if err != nil {
		return codexRun{}, err
	}
	defer home.remove()
	status, stalled, err := t.waitForCodex(ctx, call, home)
	if err != nil {
		return codexRun{}, err
	}
	run := codexRun{status: status, cost: runCost{took: time.Since(began), tokens: codexTokens(call.events()),
		models: []string{call.model}, efforts: []string{call.effort}}}
	switch {
	case stalled:
		run.status = exitCodexStalled
		run.failed = fmt.Sprintf("Codex wrote nothing for %s and was stopped", codexStallLimit)
	case status != 0:
		run.failed = fmt.Sprintf("codex exited with status %d; see %s", status, call.events())
	}
	return run, nil
}

// waitForCodex starts Codex and waits until it exits, for runCodex, and returns
// its exit status and whether it stalled.
func (t tools) waitForCodex(ctx context.Context, call codexCall, home reviewCodexHome) (status int, stalled bool, err error) {
	in, err := os.Open(call.prompt)
	if err != nil {
		return 0, false, err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(call.out), 0o755); err != nil {
		return 0, false, err
	}
	log, err := os.Create(call.events())
	if err != nil {
		return 0, false, err
	}
	defer log.Close()

	wrote := make(chan struct{}, 1)
	cmd := exec.Command("codex", call.args()...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = call.root, in, notifyingWriter{log, wrote}, os.Stderr
	// Codex isn't part of the Claude Code session that runs crew: a claude that
	// Codex ran would otherwise take itself for a nested session and refuse.
	cmd.Env = home.environ("CLAUDECODE")
	if call.temp != "" {
		// crew clear-files finds what Codex left running by this value (stopProcessesUsing).
		cmd.Env = append(cmd.Env, "TMPDIR="+call.temp) // over crew's own: exec takes a name's last value
	}
	l := codexLimit
	l.leavesNothing = call.leavesNothing
	proc, err := t.start(cmd, l)
	if err != nil {
		return 0, false, fail("can't run codex: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- proc.wait() }()
	quiet := time.NewTimer(codexStallLimit)
	defer quiet.Stop()
	stop := ctx.Done()
	for {
		select {
		case <-stop:
			stop = nil // so it's stopped once, while crew waits for it to exit
			proc.kill()
		case <-wrote:
			quiet.Reset(codexStallLimit)
		case <-quiet.C:
			stalled = true
			proc.kill()
		case err := <-done:
			status, err := exitStatus(err)
			return status, stalled, err
		}
	}
}

// codexUsage is the usage Codex reports for a turn. Its input includes the
// tokens it read from cache.
type codexUsage struct {
	Input     int `json:"input_tokens"`
	CacheRead int `json:"cached_input_tokens"`
	Output    int `json:"output_tokens"`
}

func (u codexUsage) total() int { return u.Input + u.Output }

func (u codexUsage) add(v codexUsage) codexUsage {
	return codexUsage{u.Input + v.Input, u.CacheRead + v.CacheRead, u.Output + v.Output}
}

func (u codexUsage) String() string {
	return fmt.Sprintf("%s input including %s cache read, %s output", thousands(u.Input), thousands(u.CacheRead), thousands(u.Output))
}

// codexTokens is the usage of every turn in a Codex events file, or nil when
// none reported any. Codex reports usage only when a turn completes, so a run
// it was stopped in reports none.
func codexTokens(events string) tokenUsage {
	b, _ := os.ReadFile(events)
	var sum codexUsage
	turns := 0
	for _, line := range strings.Split(string(b), "\n") {
		var e struct {
			Type  string
			Usage *codexUsage
		}
		if json.Unmarshal([]byte(line), &e) != nil || e.Type != "turn.completed" || e.Usage == nil {
			continue
		}
		sum = sum.add(*e.Usage)
		turns++
	}
	if turns == 0 {
		return nil
	}
	return sum
}

// exitCoder is a command's failed exit: the *exec.ExitError of a real tool, or
// what a test's fake returns.
type exitCoder interface{ ExitCode() int }

// exitStatus is the status a finished command exited with, given what Wait
// returned: 1 for one ended by a signal, which has no status of its own, at its
// limit or not.
func exitStatus(err error) (int, error) {
	var exit exitCoder
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, new(timedOut)):
		return 1, nil
	case !errors.As(err, &exit):
		return 0, err
	case exit.ExitCode() < 0:
		return 1, nil
	}
	return exit.ExitCode(), nil
}

// notifyingWriter writes to w and signals each write on wrote, without waiting
// for anyone to take the signal.
type notifyingWriter struct {
	w     io.Writer
	wrote chan struct{}
}

func (n notifyingWriter) Write(p []byte) (int, error) {
	select {
	case n.wrote <- struct{}{}:
	default:
	}
	return n.w.Write(p)
}

// codexSignedIn: Codex is signed in the way a review runs it, so a review can run.
// It uses a review's home, not the user's, so it checks the sign-in as that home
// sees it, through the link to auth.json.
func (t tools) codexSignedIn() bool {
	home, err := newReviewCodexHome("")
	if err != nil {
		return false
	}
	defer home.remove()
	cmd := exec.Command("codex", "login", "status")
	cmd.Env = home.environ()
	return t.run(cmd, askLimit) == nil
}

// reviewCodexHome is the Codex home a review runs in: the user's own with no
// MCP server in it, so a server that can't start never stalls a review. Codex
// merges its config layers and `-c` can't empty a table, so crew leaves the
// servers out of the config it hands Codex. It also leaves out the `projects`
// trust entries, so a repo's own `.codex/config.toml` isn't loaded, and
// everything else in the user's home (plugins, skills, memories), since a
// plugin can declare servers too. The sign-in, the global instructions and the
// rest of the config, the model provider's among it, are the user's, so Codex
// reviews with their taste as the Claude reviewer does. A system-wide or
// admin-managed Codex config (/etc/codex, MDM) isn't covered: Codex loads it
// whatever the home.
type reviewCodexHome struct {
	dir, real string
}

// newReviewCodexHome makes a reviewCodexHome in temp, or in the system's temp directory
// when that's "".
func newReviewCodexHome(temp string) (reviewCodexHome, error) {
	real := os.Getenv("CODEX_HOME")
	if real == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return reviewCodexHome{}, err
		}
		real = filepath.Join(user, ".codex")
	}
	dir, err := os.MkdirTemp(temp, "crew-codex-home-")
	if err != nil {
		return reviewCodexHome{}, err
	}
	home := reviewCodexHome{dir, real}
	if err := home.fill(); err != nil {
		home.remove()
		return reviewCodexHome{}, fmt.Errorf("can't set up a Codex home for the review: %w", err)
	}
	return home, nil
}

// fill writes the filtered config, and links the sign-in and the global
// instructions the user has. A user with no config.toml gets an empty one.
func (h reviewCodexHome) fill() error {
	config, err := os.ReadFile(filepath.Join(h.real, "config.toml"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.WriteFile(filepath.Join(h.dir, "config.toml"), withoutMCPServers(string(config)), 0o600); err != nil {
		return err
	}
	// Both instruction files go in under their own names, so Codex chooses
	// between them as it does in the user's home: AGENTS.override.md if there is
	// one, else AGENTS.md. It follows symlinks to them.
	for _, name := range []string{"auth.json", "AGENTS.override.md", "AGENTS.md"} {
		if !isFile(filepath.Join(h.real, name)) {
			continue
		}
		if err := os.Symlink(filepath.Join(h.real, name), filepath.Join(h.dir, name)); err != nil {
			return err
		}
	}
	return nil
}

// environ is crew's environment, without the named variables, with this home
// as the Codex home.
func (h reviewCodexHome) environ(without ...string) []string {
	return append(envWithout(os.Environ(), slices.Concat(without, []string{"CODEX_HOME"})...), "CODEX_HOME="+h.dir)
}

// remove deletes the home, after saving the sign-in.
func (h reviewCodexHome) remove() {
	h.saveSignIn()
	os.RemoveAll(h.dir)
}

// saveSignIn puts a refreshed token back in the user's home. Codex may replace
// the link to auth.json with a file of its own when it refreshes the token, and
// the old token may stop working. It's best effort: a token that can't be saved
// leaves the user to run `codex login` again.
func (h reviewCodexHome) saveSignIn() {
	mine := filepath.Join(h.dir, "auth.json")
	if info, err := os.Lstat(mine); err != nil || !info.Mode().IsRegular() {
		return
	}
	if b, err := os.ReadFile(mine); err == nil {
		os.WriteFile(filepath.Join(h.real, "auth.json"), b, 0o600)
	}
}

// withoutMCPServers is a Codex config without its `mcp_servers` and `projects`
// tables and keys. It reads TOML only as far as it needs to: it splits the file
// into statements (a table header, or a key with its value, which may run over
// lines), and names each one by its first key. A key is only looked for before
// the first table, where Codex users write it.
func withoutMCPServers(config string) []byte {
	var kept, statement []string
	root, dropping := true, false
	var scan tomlScan
	for _, line := range strings.Split(config, "\n") {
		if text := strings.TrimSpace(line); len(statement) == 0 && (text == "" || strings.HasPrefix(text, "#")) {
			if !dropping {
				kept = append(kept, line)
			}
			continue
		}
		statement = append(statement, line)
		if scan.line(line); scan.unfinished() {
			continue
		}
		text := strings.Join(statement, "\n")
		statement, scan = nil, tomlScan{}
		drop := dropping
		if strings.HasPrefix(strings.TrimSpace(text), "[") {
			root = false
			dropping = isDroppedName(firstKey(text))
			drop = dropping
		} else if root && isDroppedName(firstKey(text)) {
			drop = true
		}
		if !drop {
			kept = append(kept, text)
		}
	}
	if len(statement) > 0 && !dropping {
		kept = append(kept, statement...)
	}
	return []byte(strings.Join(kept, "\n"))
}

// tomlScan follows a statement over its lines: the brackets and braces it has
// open, and the multi-line string it's in, if any. Brackets inside strings and
// comments don't count.
type tomlScan struct {
	depth int
	multi string // `"""` or `'''` while inside a multi-line string
}

func (t *tomlScan) unfinished() bool { return t.depth > 0 || t.multi != "" }

func (t *tomlScan) line(line string) {
	for i := 0; i < len(line); i++ {
		rest := line[i:]
		switch {
		case t.multi != "":
			if t.multi == `"""` && line[i] == '\\' {
				i++
			} else if strings.HasPrefix(rest, t.multi) {
				// The string's own last one or two characters may be quotes too.
				t.multi = ""
				i += 2
				for extra := 0; extra < 2 && i+1 < len(line) && line[i+1] == rest[0]; extra++ {
					i++
				}
			}
		case line[i] == '#':
			return
		case strings.HasPrefix(rest, `"""`), strings.HasPrefix(rest, `'''`):
			t.multi = rest[:3]
			i += 2
		case line[i] == '"' || line[i] == '\'':
			i += quotedLength(rest) - 1
		case line[i] == '[' || line[i] == '{':
			t.depth++
		case line[i] == ']' || line[i] == '}':
			t.depth--
		}
	}
}

// quotedLength is the length of the one-line string rest starts with, or all of
// rest when the string isn't closed.
func quotedLength(rest string) int {
	for i := 1; i < len(rest); i++ {
		switch {
		case rest[0] == '"' && rest[i] == '\\':
			i++
		case rest[i] == rest[0]:
			return i + 1
		}
	}
	return len(rest)
}

// firstKey is the first part of the key a statement sets or the table it opens,
// without its quotes or escapes: `mcp_servers` in `["mcp_servers".x] # a comment`.
func firstKey(statement string) string {
	text := strings.TrimLeft(strings.TrimSpace(statement), "[ \t")
	if text != "" && (text[0] == '"' || text[0] == '\'') {
		quoted := text[:quotedLength(text)]
		if len(quoted) < 2 || quoted[len(quoted)-1] != text[0] {
			return quoted // not closed: a broken config, which Codex will refuse
		}
		if text[0] == '"' {
			if decoded, err := strconv.Unquote(quoted); err == nil {
				return decoded
			}
		}
		return quoted[1 : len(quoted)-1]
	}
	end := strings.IndexAny(text, ". =\t]#")
	if end < 0 {
		return text
	}
	return text[:end]
}

// isDroppedName: a key is one of the names withoutMCPServers leaves out.
func isDroppedName(key string) bool {
	return key == "mcp_servers" || key == "projects"
}
