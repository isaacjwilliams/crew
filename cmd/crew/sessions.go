package main

// Background sessions: what `claude agents --json --all` says about them, and
// running claude itself.

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

// Agent is one entry of `claude agents --json --all`.
type Agent struct {
	ID, State, Status, SessionID, Name string
	WaitingFor                         string // the prompt it's waiting on, if any
	PID                                bool   // whether it has a process: pid isn't null
	// TurnEnded: the session's transcript says its last turn has ended, though its
	// state is still working (see busy), with its process running or not.
	TurnEnded bool
	// Background is the background work its turn waits on, when its turn ended
	// with its process running (readBackground).
	Background backgroundWork
}

type Agents []Agent

// claude is the claude CLI, run in its own environment (claudeEnv). Don't sandbox
// sessions by wrapping this command: claude --bg hands a goal lead to Claude
// Code's daemon, which the wrapper wouldn't cover.
func (c *Crew) claude(args ...string) *exec.Cmd {
	cmd := exec.Command("claude", args...)
	cmd.Env = c.claudeEnv(os.Environ())
	return cmd
}

// claudeEnv is the environment claude runs in, made from base, which holds
// crew's own: outside any parent Claude Code session's (so it can be launched
// from inside one), with this home's bin/ first on PATH and without the
// caller's CREW_PROJECT, CREW_LEAD_FINGERPRINT or CREW_LEAD_INSTRUCTIONS. A
// session's own project goes in its settings instead (sessionSettings), and only
// crew lead sets the other two.
func (c *Crew) claudeEnv(base []string) []string {
	env := envWithout(base, "CLAUDECODE", "PATH", "CREW_PROJECT", "CREW_LEAD_FINGERPRINT", "CREW_LEAD_INSTRUCTIONS")
	return append(env, "PATH="+c.path("bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// envWithout is env without the named variables.
func envWithout(env []string, names ...string) []string {
	kept := []string{}
	for _, e := range env {
		name, _, _ := strings.Cut(e, "=")
		if !slices.Contains(names, name) {
			kept = append(kept, e)
		}
	}
	return kept
}

// listAgents is what `claude agents --json --all` lists. When it fails, or
// lists what crew can't read, the error is the caller's to handle: an empty
// listing would read as nothing running. Each field is read on its own, as a
// string or not at all, so a field whose type changes in a later Claude Code
// loses only that field, not every entry. claude agents is a research preview,
// so of all crew reads, its states are the likeliest to change.
func (c *Crew) listAgents() (Agents, error) {
	out, err := c.tools.output(c.claude("agents", "--json", "--all"), daemonLimit)
	if err != nil {
		return Agents{}, fail("couldn't list the sessions with claude agents: %v", err)
	}
	var entries []map[string]json.RawMessage
	if json.Unmarshal(out, &entries) != nil {
		return Agents{}, fail("couldn't read what claude agents listed")
	}
	text := func(e map[string]json.RawMessage, k string) string {
		var s string
		json.Unmarshal(e[k], &s)
		return s
	}
	as := make(Agents, 0, len(entries))
	for _, e := range entries {
		a := Agent{ID: text(e, "id"), State: text(e, "state"), Status: text(e, "status"), SessionID: text(e, "sessionId"),
			Name: text(e, "name"), WaitingFor: text(e, "waitingFor"), PID: len(e["pid"]) > 0 && string(e["pid"]) != "null"}
		// Read whether or not its process runs: a job whose process exited can
		// still read working, and its transcript says whether the turn ended.
		if a.State == "working" && a.SessionID != "" {
			path := transcript(a.SessionID)
			a.TurnEnded = turnEnded(path)
			if a.TurnEnded && a.open() {
				a.Background = c.background(path)
			}
		}
		as = append(as, a)
	}
	return as, nil
}

// sessionList is the sessions claude agents listed, or why it couldn't, for a caller
// that reads one listing more than once.
type sessionList struct {
	agents Agents
	err    error
}

func (c *Crew) listSessions() *sessionList {
	as, err := c.listAgents()
	return &sessionList{as, err}
}

// claudeConfigDir is where Claude Code keeps your settings, skills and
// transcripts: CLAUDE_CONFIG_DIR, or ~/.claude.
func claudeConfigDir() string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

// claudeGlobalConfig is Claude Code's own config file, which holds your
// user-scope MCP servers: .claude.json in CLAUDE_CONFIG_DIR, or in your home
// beside ~/.claude.
func claudeGlobalConfig() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(cmp.Or(os.Getenv("CLAUDE_CONFIG_DIR"), home), ".claude.json")
}

// claudeTranscripts is where Claude Code keeps its sessions' transcripts, one
// directory per working directory.
func claudeTranscripts() string {
	return filepath.Join(claudeConfigDir(), "projects")
}

// transcript is the path of a session's transcript, or "" when there's none.
// The file stays after the session's process exits.
func transcript(session string) string {
	if session == "" {
		return ""
	}
	matches, _ := filepath.Glob(filepath.Join(claudeTranscripts(), "*", session+".jsonl"))
	if len(matches) == 0 {
		return ""
	}
	return matches[0]
}

// turnEnded reads the session's transcript at path: Claude Code writes a
// turn_duration entry when a turn ends, and a prompt or a reply once the next one
// starts. It's false when there's no transcript to read (reading the path "" fails).
//
// It reads from the end, where the answer is: a long session's transcript is many
// megabytes, and the live view asks about every working session every few seconds.
func turnEnded(path string) bool {
	ended := false
	err := linesFromEnd(path, func(line []byte) bool {
		if len(bytes.TrimSpace(line)) == 0 {
			return true
		}
		var e struct{ Type, Subtype string }
		if json.Unmarshal(line, &e) != nil {
			return false
		}
		switch {
		case e.Subtype == "turn_duration":
			ended = true
			return false
		case e.Type == "user" || e.Type == "assistant":
			return false
		}
		return true
	})
	return err == nil && ended
}

// linesFromEnd calls f with each line of the file at path, the last one first, until f
// returns false. It reads no more of the file than that takes, a piece at a time.
func linesFromEnd(path string, f func(line []byte) bool) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	var rest []byte // what was read and not yet given to f: the end of a line, or more
	pieceSize := int64(64 << 10)
	for start := info.Size(); start > 0; pieceSize *= 2 {
		piece := make([]byte, min(pieceSize, start))
		start -= int64(len(piece))
		if _, err := file.ReadAt(piece, start); err != nil {
			return err
		}
		rest = append(piece, rest...)
		for i := bytes.LastIndexByte(rest, '\n'); i >= 0; i = bytes.LastIndexByte(rest, '\n') {
			if !f(rest[i+1:]) {
				return nil
			}
			rest = rest[:i]
		}
	}
	f(rest) // the first line
	return nil
}

// backgroundWork is what a session's transcript says its ended turn waits on:
// the background commands and subagents it started that still run.
type backgroundWork struct {
	// running is each piece still running, in the order it started.
	running []backgroundPiece
	// unsure: crew can't name what runs, and a background subagent may be
	// among it.
	unsure bool
}

// backgroundPiece is a piece of background work as the call that started it
// names it: a command by its Bash call's description and its command, and a
// subagent by its Agent call's description.
type backgroundPiece struct{ description, command string }

// label names the piece: by its description, or its command without one.
func (p backgroundPiece) label() string { return cmp.Or(p.description, p.command) }

// waiting: the session may still be waiting on background work it started.
func (w backgroundWork) waiting() bool { return len(w.running) > 0 || w.unsure }

// background is readBackground, which reads a whole transcript, kept while the file
// stays as it is when c has a snapshot.
func (c *Crew) background(path string) backgroundWork {
	if c.snapshot == nil {
		work, _ := readBackground(path)
		return work
	}
	work, _ := c.snapshot.background.of(path, func() (backgroundWork, error) { return readBackground(path) })
	return work
}

// readBackground is what the session's transcript at path says its turn waits
// on in the background: as much as it can say, when reading the transcript fails.
func readBackground(path string) (backgroundWork, error) {
	log, err := scanBackground(path)
	return log.work(), err
}

// backgroundLog is what a transcript records of the background work its
// session started: each piece's starts, the notices about them, and the
// TaskStops.
type backgroundLog struct {
	pieces  map[string]*piece // by task ID
	started []*piece          // in the order they started
	notices []taskNotice      // each once, in the order written
	stopped []string          // the task IDs TaskStop stopped
	// unreadable: there's no transcript, or a line of it doesn't read.
	unreadable bool
	// unnamedCommand, unnamedSubagent: a command's start, or a subagent's
	// start or resume, can't be named.
	unnamedCommand, unnamedSubagent bool
	subagentStarted                 bool
}

// piece is a piece of background work as the transcript follows it: a command
// or a subagent.
type piece struct {
	backgroundPiece
	subagent bool
	starts   int // a subagent starts again each time SendMessage resumes it
}

// scanBackground reads the transcript at path for its session's background
// work. Subagents' own lines don't count.
//
// A command starts with a Bash result that has a backgroundTaskId, whether it
// ran in the background or was moved there at its timeout. A subagent starts
// with an Agent result whose status is async_launched, and again with each
// SendMessage result that resumes it.
func scanBackground(path string) (backgroundLog, error) {
	type call struct {
		tool string
		backgroundPiece
	}
	calls := map[string]call{} // by tool_use ID
	log := backgroundLog{pieces: map[string]*piece{}}
	start := func(id string, named backgroundPiece, subagent bool) {
		log.pieces[id] = &piece{backgroundPiece: named, subagent: subagent, starts: 1}
		log.started = append(log.started, log.pieces[id])
	}
	// A notice is read once however many times it's written. Its delivery
	// copies the queued notice of the same text, if one is waiting; otherwise
	// it's a notice of its own, since a subagent can send the same text again.
	// A delivery with no uuid that copies nothing can't be told from one
	// written again, so it leaves the transcript unreadable.
	waiting := map[string]int{}    // queued notices not yet delivered, by text
	delivered := map[string]bool{} // the deliveries read, by their lines' uuid
	untold := false
	unread, err := scanLines(path, "", func(l transcriptLine) bool {
		if l.IsSidechain {
			return true
		}
		if text := l.taskNotification(); text != "" {
			switch {
			case l.Type == "queue-operation":
				waiting[text]++
				log.notices = append(log.notices, readNotice(text))
			case l.UUID != "" && delivered[l.UUID]: // a delivery written again
			case waiting[text] > 0:
				waiting[text]--
				delivered[l.UUID] = true
			case l.UUID == "":
				untold = true
			default:
				delivered[l.UUID] = true
				log.notices = append(log.notices, readNotice(text))
			}
		}
		switch l.Type {
		case "assistant": // tool calls, kept for the results that answer them
			for _, u := range l.toolUses() {
				var in struct{ Command, Description string }
				json.Unmarshal(u.Input, &in)
				calls[u.ID] = call{u.Name, backgroundPiece{in.Description, in.Command}}
			}
		case "user": // a tool's result: a start, a resume, or a TaskStop
			var result struct {
				BackgroundTaskID string `json:"backgroundTaskId"`
				Status           string
				AgentID          string `json:"agentId"`
				ResumedAgentID   string `json:"resumedAgentId"`
				TaskID           string `json:"task_id"`
			}
			json.Unmarshal(l.ToolUseResult, &result)
			c := calls[l.toolResultID()]
			switch {
			case result.BackgroundTaskID != "":
				log.unnamedCommand = log.unnamedCommand || c.tool != "Bash" || c.label() == ""
				start(result.BackgroundTaskID, c.backgroundPiece, false)
			case result.Status == "async_launched":
				log.subagentStarted = true
				log.unnamedSubagent = log.unnamedSubagent || c.tool != "Agent" || c.label() == "" || result.AgentID == ""
				start(result.AgentID, c.backgroundPiece, true)
			case result.ResumedAgentID != "":
				log.subagentStarted = true
				if p := log.pieces[result.ResumedAgentID]; p != nil && p.subagent {
					p.starts++
				} else {
					log.unnamedSubagent = true
				}
			case result.TaskID != "" && c.tool == "TaskStop":
				log.stopped = append(log.stopped, result.TaskID)
			}
		}
		return true
	})
	log.unreadable = err != nil || unread > 0 || untold
	return log, err
}

// work is the background work log shows still running: each piece that has
// started more runs than have ended.
//
// A command's run ends with its notice, which has a final status, or with a
// TaskStop, which writes none. A subagent's notice says in its summary whether
// its run ended, goes on, or started again. The log is read as a whole, since
// Claude Code can write the notice of a command that fails at once before its
// start. A notice crew can't match to a start, by task ID, is about none.
//
// When crew can't follow a command (its start can't be named, a notice of it
// has an unknown status, or a notice has no task ID), it names nothing, and
// is unsure only if a subagent still runs. When it can't follow a subagent
// (a line doesn't read, a start or resume can't be named, or a notice of it
// is in a shape crew doesn't know), it's unsure.
func (log backgroundLog) work() backgroundWork {
	if log.unreadable {
		return backgroundWork{unsure: log.subagentStarted}
	}
	followsCommands, followsSubagents := !log.unnamedCommand, !log.unnamedSubagent
	runs := map[*piece]int{}
	for _, p := range log.started {
		runs[p] = p.starts
	}
	for _, n := range log.notices {
		followsCommands = followsCommands && len(n.ids) > 0
		for _, id := range n.ids {
			p := log.pieces[id]
			if p == nil {
				continue // a monitor's, or a foreground subagent's
			}
			change, ok := n.change(p.subagent)
			switch {
			case ok:
				runs[p] += change
			case p.subagent:
				followsSubagents = false
			default:
				followsCommands = false
			}
		}
	}
	for _, id := range log.stopped {
		if p := log.pieces[id]; p != nil && !p.subagent { // a stopped subagent sends a notice
			runs[p]--
		}
	}
	var w backgroundWork
	subagentRuns := false
	for _, p := range log.started {
		if runs[p] > 0 {
			w.running = append(w.running, p.backgroundPiece)
			subagentRuns = subagentRuns || p.subagent
		}
	}
	if !followsSubagents || !followsCommands {
		return backgroundWork{unsure: !followsSubagents || subagentRuns}
	}
	return w
}

// taskNotice is a task notification: the background work it's about (a
// notice of work lost with the session's last process names each piece), its
// status and its summary.
type taskNotice struct {
	ids             []string
	status, summary string
}

func readNotice(text string) taskNotice {
	return taskNotice{tagTexts(text, "task-id"), tagText(text, "status"), tagText(text, "summary")}
}

// A command's notice has a final status once its run has ended: stopped is
// one that was lost with the session's last process.
var finalStatuses = []string{"completed", "failed", "killed", "stopped"}

// A subagent's notice says what became of its run only in its summary: its
// status is completed both when it finished and when it stopped with
// background work of its own still running. These are the summaries Claude
// Code 2.1.328 writes, from its notices' source. A run handed to another agent
// ends here, since its notice goes to that agent.
var (
	subagentRunEnded = regexp.MustCompile(`^Agent ".*" (finished|stopped at its \d+-turn limit|failed: |was stopped|was resumed by another agent and now reports to it)` +
		`|^Agent ".*", which was waiting on its own background work, was resumed by another agent ` +
		`|^Background agent ".*" (finished before|didn't finish before|was stopped by a restart of the container and couldn't|from the previous session couldn't|was checkpointed for the background fork)` +
		`|^\d+ background agents? didn't finish before the previous session ended: `)
	subagentRunGoesOn = regexp.MustCompile(`^Agent ".*" is waiting on its own background work$` +
		`|^Background agent ".*" was restarted after the previous session ended$`)
	subagentRunAgain = regexp.MustCompile(`^Agent ".*" is working again: `)
)

// change is how n changes the runs of a piece of background work it's about,
// a subagent or a command: -1 when it ends one, 1 when it starts one again,
// and 0 when one goes on. ok: crew knows n's shape for that piece.
func (n taskNotice) change(subagent bool) (change int, ok bool) {
	switch {
	case !subagent && slices.Contains(finalStatuses, n.status):
		return -1, true
	case !subagent:
		return 0, false
	case subagentRunGoesOn.MatchString(n.summary):
		return 0, true
	case subagentRunAgain.MatchString(n.summary):
		return 1, true
	case subagentRunEnded.MatchString(n.summary):
		return -1, true
	}
	return 0, false
}

// taskNotification is the task notification a line holds, or "". Claude Code
// writes a notice as it queues it (a queue-operation), and again as it
// delivers it: as an attachment during a turn, or as a prompt that starts one.
// A delivery's line can be written more than once, under the same uuid.
func (l transcriptLine) taskNotification() string {
	var text string
	switch l.Type {
	case "queue-operation":
		if l.Operation == "enqueue" {
			json.Unmarshal(l.Content, &text)
		}
	case "attachment":
		var a struct{ Prompt json.RawMessage }
		json.Unmarshal(l.Attachment, &a)
		json.Unmarshal(a.Prompt, &text)
	case "user":
		// A prompt is a string. Most user lines hold a tool's result, an
		// array, which decoding as a string would read in full before failing.
		if c := l.Message.Content; len(c) > 0 && c[0] == '"' {
			json.Unmarshal(c, &text)
		}
	}
	if !strings.HasPrefix(text, "<task-notification>") {
		return ""
	}
	return text
}

// toolResultID is the ID of the tool call whose result a user line holds, or
// "" when it holds none.
func (l transcriptLine) toolResultID() string {
	var blocks []struct {
		Type      string
		ToolUseID string `json:"tool_use_id"`
	}
	json.Unmarshal(l.Message.Content, &blocks)
	for _, b := range blocks {
		if b.Type == "tool_result" {
			return b.ToolUseID
		}
	}
	return ""
}

// tagText is the text inside the first <tag>…</tag> in s, or "".
func tagText(s, tag string) string {
	if texts := tagTexts(s, tag); len(texts) > 0 {
		return texts[0]
	}
	return ""
}

// tagTexts is the text inside each <tag>…</tag> in s.
func tagTexts(s, tag string) []string {
	var texts []string
	for {
		_, after, ok := strings.Cut(s, "<"+tag+">")
		text, rest, closed := strings.Cut(after, "</"+tag+">")
		if !ok || !closed {
			return texts
		}
		texts, s = append(texts, text), rest
	}
}

func (as Agents) find(job string) *Agent {
	if job == "" {
		return nil
	}
	for i := range as {
		if as[i].ID == job {
			return &as[i]
		}
	}
	return nil
}

// busy: a turn is running, or the live process holds an open prompt, such as a
// permission dialog (status waiting). Anything else can take a followup, a
// blocked session too: it ended its turn on a question for the user, and the
// answer is what the followup sends. A background shell the session started,
// such as a dev server, keeps its state working after the turn ends, and so can a
// process that has exited, so the turn counts as running only until its
// transcript says it ended.
func (a Agent) busy() bool {
	return (a.State == "working" && !a.TurnEnded) || a.Status == "waiting"
}

// quietFor is how long it has been since the session's transcript last changed,
// and false when there's no transcript to read.
func (a Agent) quietFor() (time.Duration, bool) {
	info, err := os.Stat(transcript(a.SessionID))
	if err != nil {
		return 0, false
	}
	return time.Since(info.ModTime()), true
}

// transcriptSize is how many bytes a session's transcript holds, or 0 when it
// has none.
func transcriptSize(session string) int64 {
	info, err := os.Stat(transcript(session))
	if err != nil {
		return 0
	}
	return info.Size()
}

// turnStartedAfter: the session's transcript has a prompt or a reply past its
// first `from` bytes, or there's no transcript to read, as a session just started
// may not have. Other entries don't count: a resume writes metadata first.
func (a Agent) turnStartedAfter(from int64) bool {
	f, err := os.Open(transcript(a.SessionID))
	if err != nil {
		return true
	}
	defer f.Close()
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return true
	}
	b, _ := io.ReadAll(f)
	for _, l := range strings.Split(string(b), "\n") {
		var e struct{ Type string }
		if json.Unmarshal([]byte(l), &e) == nil && (e.Type == "user" || e.Type == "assistant") {
			return true
		}
	}
	return false
}

// coldResume says why resuming a session at now would cost more than starting
// it fresh, by Claude Code's cache rule, claudecode.Cold: how long it has been
// idle, and how big its context is. It's "" when resuming costs less, and when
// the session's transcript can't say: there's none, no request in it, or a
// line in it that doesn't read.
func coldResume(session string, now time.Time) string {
	at, tokens, ok := lastRequest(transcript(session))
	if !ok {
		return ""
	}
	idle := now.Sub(at)
	if !claudecode.Cold(idle, tokens) {
		return ""
	}
	return fmt.Sprintf("idle %s, with %s", roughly(idle), contextSize(tokens))
}

// contextSize is a context of that many tokens, in words.
func contextSize(tokens int) string {
	return fmt.Sprintf("%dk tokens of context", (tokens+500)/1000)
}

// lastRequest finds the session's own last request in the transcript at path:
// when its reply was written, and its context, the tokens it sent (input,
// cache write and cache read). It goes by the reply's timestamp, not the
// file's: a session writes other entries long after its last request. A
// subagent's requests don't count: they're in transcripts of their own, or
// marked isSidechain. messages.add (cmd_review_cost.go) keeps each reply once,
// with its fullest usage, and skips Claude Code's own messages, which have none.
// Any line that doesn't read, wherever it is, gives no answer: it may be a
// reply cut off as it was written. It reads every line to find those, since
// Claude Code writes a reply's type near the end of its line.
func lastRequest(path string) (at time.Time, tokens int, ok bool) {
	var ms messages
	unread, err := scanLines(path, "", func(l transcriptLine) bool {
		if l.Type == "assistant" && !l.IsSidechain {
			ms.add(l)
		}
		return true
	})
	if err != nil || unread > 0 || len(ms.all) == 0 {
		return time.Time{}, 0, false
	}
	last := ms.all[len(ms.all)-1]
	return last.at, last.usage.Input + last.usage.CacheWrite + last.usage.CacheRead, true
}

// open: its process is running.
func (a Agent) open() bool { return a.PID }

// stateText says what an agent is doing, for status lines: its state, and the
// prompt it's waiting on or how many pieces of background work, if any. It's
// short enough for crew status's worker column, whose row names each piece in
// its notes instead (backgroundNotes). Nothing for the zero Agent, a job that
// isn't listed.
func (a Agent) stateText() string {
	switch {
	case len(a.Background.running) > 0:
		return a.Background.idleText()
	case a.TurnEnded && a.open(): // with background work crew can't name
		return idleOnUnnamedWork
	case a.TurnEnded:
		return "idle"
	case a.WaitingFor != "":
		return a.State + " (" + a.WaitingFor + ")"
	}
	return a.State
}

// idleText says that a turn has ended, and how much background work it left
// running.
func (w backgroundWork) idleText() string {
	if len(w.running) == 0 {
		return "idle"
	}
	return "idle, " + plural(len(w.running), "bg task")
}

// idleOnUnnamedWork is the state of an agent whose turn ended on background
// work crew can't name.
const idleOnUnnamedWork = "idle, background task running"

// jobState is a job's stateText. Nothing for a job that isn't listed.
func (as Agents) jobState(job string) string {
	if a := as.find(job); a != nil {
		return a.stateText()
	}
	return ""
}

// jobBusy: the job is listed, and busy.
func (as Agents) jobBusy(job string) bool {
	a := as.find(job)
	return a != nil && a.busy()
}

// jobOpen: the job is listed, and its process is running.
func (as Agents) jobOpen(job string) bool {
	a := as.find(job)
	return a != nil && a.open()
}

// sessionOpen: a job of the session is listed, and its process is running.
func (as Agents) sessionOpen(session string) bool {
	return slices.ContainsFunc(as, func(a Agent) bool { return a.SessionID == session && a.open() })
}

// jobListed: claude agents on this machine knows the job.
func (as Agents) jobListed(job string) bool { return as.find(job) != nil }

// stopJob runs `claude stop` and waits up to 10 seconds for the job's process to
// close. Its conversation is saved, and background shells it started, such as a
// dev server, keep running for its next process. It reports whether the process
// closed.
func (c *Crew) stopJob(job string) bool { return len(c.stopJobs([]string{job})) == 0 }

// stopJobs stops several jobs as stopJob does, all at once, so the wait is 10
// seconds in all rather than for each. It returns the jobs still open: a job is
// stopped once claude agents lists it closed, or not at all.
func (c *Crew) stopJobs(jobs []string) []string {
	for _, job := range jobs {
		c.tools.run(c.claude("stop", job), daemonLimit)
	}
	open := slices.Clone(jobs)
	for range 20 {
		if as, err := c.listAgents(); err == nil {
			open = slices.DeleteFunc(open, func(job string) bool { a := as.find(job); return a == nil || !a.open() })
		}
		if len(open) == 0 {
			break
		}
		c.tools.sleep(500 * time.Millisecond)
	}
	return open
}

// closeSession stops a session's process, if as lists it open and idle, before
// launchSession starts another for its file. Resuming a session whose process is
// open starts a copy of it ("already running in the background"), and a fresh
// session would work beside it. A background session keeps its process open for
// about an hour after its turn ends. It returns the job whose process stays open,
// and then nothing should be launched in its place.
func (c *Crew) closeSession(as Agents, session string) (open string) {
	for _, a := range as {
		if a.SessionID != session || !a.open() {
			continue
		}
		if a.busy() {
			return a.ID // mid-turn, so it isn't stopped
		}
		if !c.stopJob(a.ID) {
			return a.ID // idle, but it didn't close
		}
	}
	return ""
}

// removeSession takes a session out of agent view, stopping it first if as
// lists it open: `claude rm` isn't documented to end a process that's still
// open. It fails only if the process won't close. With no terminal, `claude
// rm` doesn't ask for confirmation, and it leaves the worktree in place.
func (c *Crew) removeSession(as Agents, job string) bool {
	a := as.find(job)
	if a == nil {
		return true
	}
	if a.open() && !c.stopJob(job) {
		return false
	}
	if c.tools.run(c.claude("rm", job), daemonLimit) != nil {
		c.warn("couldn't remove job %s from agent view; delete it in claude agents", job)
	}
	return true
}

// A launcher starts or resumes the session a ledger file records: a task's
// worker, or a goal's goal lead. launchWorker and launchGoalLead build one, and
// are the only places a worker's or goal lead's launch flags are chosen;
// launchSession builds the command line around them. A driven task's worker has no
// launcher: driverAgent chooses what its calls run with.
type launcher struct {
	p      *Project
	prefix string   // of the file's keys for the session: worker_name, lead_session, …
	flags  []string // a fresh session's launch flags, but for its name, MCP config and model
	// model is the model a fresh session runs on, or "" for the default. It's
	// kept out of the fingerprint, so a restart can say which of them changed.
	model string
	// effort is the effort level a fresh session runs at, or "" for the user's
	// own setting. Like model, it stays out of the fingerprint, so changedSince
	// can say which of them changed.
	effort string
	// fingerprint is a hash of crew's and the project's part of what a fresh
	// session loads now: its flags, with its settings as countedSettings has
	// them, and its agent files.
	fingerprint string
}

// newLauncher is the launcher of agent's sessions for project p, whose keys
// start with prefix, with these settings and these launch flags besides the agent.
func (c *Crew) newLauncher(p *Project, prefix, agent string, settings launchSettings, flags ...string) launcher {
	flags, fingerprint := settings.flagsAndFingerprint(append([]string{"--agent", agent}, flags...), c.agentFiles(agent))
	return launcher{p: p, prefix: prefix, flags: flags, fingerprint: fingerprint}
}

// sessionRoles are the agents that run as sessions of their own. Every other
// agent is a subagent, which a session may run. The lead's settings deny each of
// them as a subagent, and a test checks the two lists agree.
var sessionRoles = []string{"lead", "goal-lead", "implementer", "gardener", "misses"}

// agentFiles are the files a session of agent loads its instructions from: the
// installed copies (installedAgents) of its own agent file and of every
// subagent's that the home ships, and for a lead or goal lead, the procedures it
// uses. Which subagents it runs is said only in its instructions, so they all
// count. The installed copies are what Claude Code loads, so an agent the home
// has but crew install hasn't copied yet doesn't count until it has. A session
// reads the home's own procedures as it needs them, and they count because it goes
// on following the text it read.
func (c *Crew) agentFiles(agent string) []string {
	files := []string{filepath.Join(installedAgents(), agent+".md")}
	for _, name := range c.subagents() {
		files = append(files, filepath.Join(installedAgents(), name+".md"))
	}
	return append(files, c.procedures(agent)...)
}

// subagents names the agents the home ships that run only as subagents: every
// one but sessionRoles.
func (c *Crew) subagents() []string {
	shipped, _ := filepath.Glob(c.path("agents", "*.md"))
	var names []string
	for _, f := range shipped {
		if name := strings.TrimSuffix(filepath.Base(f), ".md"); !slices.Contains(sessionRoles, name) {
			names = append(names, name)
		}
	}
	return names
}

// A started (or resumed) background session.
type launch struct {
	job, session string
	mode         string   // "resume", "fresh", or "fresh: <why>" when crew chose it
	by           launcher // what started it
}

// record notes the session in d, the ledger file it was launched for: its job
// and session, and for a fresh session, the fingerprint of what it loaded and
// the model and effort it runs with. A file whose sessions never had a model or
// effort, a goal's say, gets no key for it. It's the only place a session's keys
// are set.
func (l launch) record(d Doc) {
	d.Set(l.by.prefix+"_job", l.job)
	d.Set(l.by.prefix+"_session", l.session)
	if l.mode != "resume" {
		d.Set(l.by.prefix+"_fingerprint", l.by.fingerprint)
		// An unset model or effort clears one the file records, but adds no empty key.
		setUnlessNew := func(key, value string) {
			if _, ok := d.Lookup(key); ok || value != "" {
				d.Set(key, value)
			}
		}
		setUnlessNew(l.by.prefix+"_model", l.by.model)
		setUnlessNew(l.by.prefix+"_effort", l.by.effort)
	}
}

// notStarted is launchSession's error when claude started no session, so
// starting a fresh one instead is safe. It says why, with what claude said.
type notStarted struct{ why string }

func (e notStarted) Error() string { return e.why }

// unrecordedSession is launchSession's error when claude started a session, or
// may have, but crew can't tell which: it says why. The session runs
// unrecorded, so crew mustn't start another, and followup's caller can tell it
// from a refusal.
type unrecordedSession struct{ why string }

func (e unrecordedSession) Error() string { return e.why }

var (
	ansiCode = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
	jobID    = regexp.MustCompile(`^[[:alnum:]_-]+$`)
)

// launchSession starts a background session for a ledger file in wt, or resumes
// the one it records as <prefix>_session, and confirms it started. A fresh
// session gets the launcher's flags, model and effort, the file's <prefix>_name
// and the ledger as an extra directory. A resume passes only the session and
// the prompt: a background session keeps the options it was started with
// (agent, model, effort, permission mode, settings, --add-dir), and passing any
// launch flag again makes Claude Code start a copy under a new session instead
// of continuing this one. A fresh session takes the one it replaces out of agent
// view once it has started. Both refresh the project's MCP config first
// (refreshMCPConfig), and close the recorded session's process (closeSession).
func (c *Crew) launchSession(start launcher, d Doc, wt, prompt string, resume bool) (launch, error) {
	if err := c.refuseWhileRestacking(d); err != nil {
		return launch{}, err
	}
	mcp, err := c.refreshMCPConfig(start.p)
	if err != nil {
		return launch{}, err
	}
	session := d.Get(start.prefix + "_session")
	// This refusal isn't notStarted, so relaunch doesn't start a fresh one either:
	// what the ledger keeps for the session (a round, goal notes) waits for a later tick.
	if err := c.closeRecorded(session, resume); err != nil {
		return launch{}, err
	}
	var cmd *exec.Cmd
	if resume {
		cmd = c.claude("--resume", session, "--bg", prompt)
	} else {
		// --add-dir takes more than one value, so it must never be the last flag
		// before the prompt. The MCP flags go first: see refreshMCPConfig.
		// --model and --effort take one value each, so they're safe before the prompt.
		var options []string
		if start.model != "" {
			options = append(options, "--model", start.model)
		}
		if start.effort != "" {
			options = append(options, "--effort", start.effort)
		}
		cmd = c.claude(slices.Concat([]string{"--name", d.Get(start.prefix + "_name"), "--add-dir", c.Home, "--bg"}, mcp, start.flags, options, []string{prompt})...)
	}
	cmd.Dir = wt
	before := transcriptSize(session)
	raw, err := c.tools.combinedOutput(cmd, launchLimit)
	// A launch stopped at its limit may have started a session all the same.
	if errors.As(err, new(timedOut)) {
		return launch{}, unrecordedSession{fmt.Sprintf("claude --bg %v, so it may have started a session that crew couldn't record; look for it in 'claude agents' before starting another, and record it with 'crew set'", err)}
	}
	// The job ID can come wrapped in color codes, which would never match `claude agents`.
	out := ansiCode.ReplaceAllString(string(raw), "")
	job := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "backgrounded") {
			if f := strings.Fields(l); len(f) >= 3 {
				job = f[2]
			}
			break
		}
	}
	if job == "" {
		if out = strings.TrimSpace(out); out == "" {
			return launch{}, notStarted{"claude said nothing"}
		}
		return launch{}, notStarted{"claude said:\n" + out}
	}
	// A session did start, so don't fall back to starting another one.
	if !jobID.MatchString(job) {
		return launch{}, unrecordedSession{"claude started a session but crew can't read its job ID from this output; find it in 'claude agents' and record it with 'crew set':\n" + strings.TrimRight(out, "\n")}
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.ToLower(l), "note:") {
			c.warn("claude says: %s", l)
		}
	}
	started, ok := c.waitForLaunch(job, session, before)
	switch {
	case !ok:
		return launch{}, notStarted{fmt.Sprintf("claude started job %s, but it failed straight away (see 'claude agents')", job)}
	case started == "":
		c.warn("job %s hasn't reported its session after 30s, so crew can't confirm it started or record its session; check 'claude agents', then record its session as %s_session in %s", job, start.prefix, d.Path)
	case resume && started != session:
		// closeSession left no process open, but one can open again before the
		// resume reaches it, and then Claude Code starts a copy.
		c.warn("claude started a copy of session %s as %s; later followups resume the copy", session, started)
	}
	// A fresh session replaces the one the file records, so take that one out of
	// agent view, unless someone is using it. Then an upgrade that starts every
	// worker fresh leaves no stopped copy of each behind.
	if replaced := d.Get(start.prefix + "_job"); !resume && replaced != "" {
		// The new job runs already, so a failed listing only leaves the old one.
		if as, err := c.listAgents(); err != nil {
			c.warn("job %s, which job %s replaces, stays in agent view, since crew can't tell whether someone is using it: %v", replaced, job, err)
		} else if !as.jobBusy(replaced) {
			c.removeSession(as, replaced)
		}
	}
	l := launch{job: job, session: started, mode: "fresh", by: start}
	if resume {
		l.mode = "resume"
		// A resume that never reported its session continues the recorded one.
		if started == "" {
			l.session = session
		}
	}
	return l, nil
}

// refuseWhileRestacking refuses to start work in the worktree of d's task while a
// clean restack of it is open. That works there, and pushes, without the ledger
// lock, so work started meanwhile would be on a detached HEAD.
func (c *Crew) refuseWhileRestacking(d Doc) error {
	if d.restacking() {
		return fail("crew is making %s's restack, or was stopped in it, so it started no session; try again once the restack is through: 'crew restack %s --finish' finishes one crew was stopped in", d.ID(), c.taskArg(Task{d}))
	}
	return nil
}

// closeRecorded closes the process of session, the one a ledger file records, or
// refuses when it can't: it's in the middle of a turn, say. A process that's still
// open would make Claude Code start a copy of the session it resumes, and would work
// beside fresh work in the same directory. A file with no session has none to close.
func (c *Crew) closeRecorded(session string, resume bool) error {
	if session == "" {
		return nil
	}
	as, err := c.listAgents()
	if err != nil {
		return fail("crew sent session %s nothing, since it can't tell whether its process is still open: %v", session, err)
	}
	job := c.closeSession(as, session)
	if job == "" {
		return nil
	}
	clash := "a fresh session started now would work beside it"
	if resume {
		clash = "resuming its session now would start a copy of it"
	}
	return fail("job %s is still running, so crew sent it nothing: %s. Stop it in claude agents, then try again", job, clash)
}

// waitForLaunch waits for a job's process to report its session and take its
// prompt, and returns that session. A job's ID is the first 8 characters of its
// session ID. A process that has just started can report a new session ID for a
// moment, before it loads the one it resumes, so only one that starts with the job
// ID counts. A resumed process also shows a moment before it writes its prompt to
// the transcript, and reads as idle until then; returning sooner would let the next
// command take it for idle too. `before` is the size of `recorded`'s transcript at
// the launch, so only a prompt past it counts there; any other session's transcript
// is read from the start. A resume of a session that can't be found ends in failed:
// then ok is false. A listing that fails says nothing of the job, so the wait
// goes on; when the last one fails, crew warns that it couldn't see the job.
func (c *Crew) waitForLaunch(job, recorded string, before int64) (session string, ok bool) {
	var as Agents
	var listErr error
	for range 60 {
		as, listErr = c.listAgents()
		if a := as.find(job); a != nil {
			if a.State == "failed" {
				return "", false
			}
			if a.open() && strings.HasPrefix(a.SessionID, job) {
				session = a.SessionID
				from := int64(0)
				if session == recorded {
					from = before
				}
				if a.turnStartedAfter(from) {
					return session, true
				}
			}
		}
		c.tools.sleep(500 * time.Millisecond)
	}
	// After 30 seconds: nothing if it never reported its session, and otherwise its
	// session, though it hasn't written its prompt yet: it's slow, not failed.
	if listErr != nil {
		c.warn("crew couldn't see job %s while it waited for it to start: %v", job, listErr)
	}
	return session, true
}

// relaunch resumes the session a file records as <prefix>_session, or starts a
// fresh one when it records none, when fresh is set, when the resume fails, or
// when the session would run on another model or effort or on old instructions
// or settings (changedSince). A fresh session gets freshPrompt and then prompt.
func (c *Crew) relaunch(start launcher, d Doc, wt, prompt, freshPrompt string, fresh bool) (launch, error) {
	session := d.Get(start.prefix + "_session")
	resume, why := !fresh && session != "", ""
	if resume {
		why = start.changedSince(d)
		resume = why == ""
	}
	if resume {
		l, err := c.launchSession(start, d, wt, prompt, true)
		if !errors.As(err, new(notStarted)) {
			return l, err
		}
		c.warn("couldn't resume session %s, so crew tried a fresh one instead; %v", session, err)
	}
	l, err := c.launchSession(start, d, wt, freshPrompt+"\n"+prompt, false)
	if errors.As(err, new(notStarted)) {
		return l, fail("could not start a session; %v", err)
	}
	if why != "" {
		l.mode = "fresh: " + why
	}
	return l, err
}

// changedSince says what start would launch differently from the session d
// records, or "" when nothing: its model and effort, from the recorded
// <prefix>_model and <prefix>_effort (a session recorded before crew kept
// efforts has none, which is no effort), and its instructions or settings, from
// the recorded <prefix>_fingerprint. A session recorded before crew kept
// fingerprints has none, so it counts as changed.
func (start launcher) changedSince(d Doc) string {
	var changed []string
	if was := d.Get(start.prefix + "_model"); was != start.model {
		changed = append(changed, fmt.Sprintf("its model changed from %s to %s", orDefault(was), orDefault(start.model)))
	}
	if was := d.Get(start.prefix + "_effort"); was != start.effort {
		changed = append(changed, fmt.Sprintf("its effort changed from %s to %s", orDefault(was), orDefault(start.effort)))
	}
	if d.Get(start.prefix+"_fingerprint") != start.fingerprint {
		changed = append(changed, "its instructions or settings changed")
	}
	return strings.Join(changed, ", and ")
}

// orDefault names a launcher's model or effort in a sentence.
func orDefault(value string) string {
	if value == "" {
		return "the default"
	}
	return value
}

var autocompactWindow = regexp.MustCompile(`^(auto|[0-9]+[kKmM]?)$`)

// readSettings is the settings file f, which must hold a JSON object.
func readSettings(f string) (*object, error) {
	b, err := os.ReadFile(f)
	if err != nil {
		return nil, err
	}
	v, err := parseJSON(b)
	o, ok := v.(*object)
	if err != nil || !ok {
		return nil, fail("%s isn't a JSON object of settings", f)
	}
	return o, nil
}

// sessionSettings is the --settings value of a session crew starts for project
// p: settings, with CREW_PROJECT and CREW_HOME set in its env, so the session's
// crew commands and hooks work on p in this home. It changes the settings it's
// given, and runs last, so a project's own worker-settings.json can't change
// these. Every session crew starts for a project gets them this way, and never
// through the environment crew runs claude with: a background session gets the
// environment of Claude Code's daemon, which serves every project at once.
// CREW_LEAD_FINGERPRINT is set empty for the same reason: a daemon a lead's own
// shell started would hand every session the lead's (see crew lead --hook). PATH
// needs no setting: a background session gets the PATH of the command that
// dispatched it, which claudeEnv sets, so it finds crew.
func (c *Crew) sessionSettings(settings *object, p *Project) string {
	env := settings.child("env")
	env.set("CREW_PROJECT", p.Name)
	env.set("CREW_HOME", c.Home)
	env.set("CREW_LEAD_FINGERPRINT", "")
	return encodeJSON(settings, false)
}

// inWorkerOrGoalLead: this runs in a worker's or a goal lead's session. Which
// session crew runs in shows in CREW_LEAD_FINGERPRINT:
//
//	empty        a worker or goal lead (sessionSettings sets it so)
//	a value      crew lead's session: the fingerprint of what it loaded
//	unset        a session crew didn't start (a plain claude)
func inWorkerOrGoalLead() bool {
	fp, set := os.LookupEnv("CREW_LEAD_FINGERPRINT")
	return set && fp == ""
}

// addPauseHook adds the PostToolUse hook that runs crew pause --hook after every
// tool call, for goal leads. It's added here, not listed in a settings file, so
// the user's own leads (crew lead) never get it. Nor does a driver's call: its
// driver tells it to wrap up, and if this hook stopped the call first, crew would
// take its half-done work as the step's result. Nor does the gardener: it has no
// file to note where it stopped, and garden would take its early end for a finished
// review.
func addPauseHook(settings *object) {
	run := newObject()
	run.set("type", "command")
	run.set("command", `"${CREW_HOME:-$HOME/crew}/bin/crew" pause --hook`)
	entry := newObject()
	entry.set("matcher", "*")
	entry.set("hooks", []any{run})
	hooks := settings.child("hooks")
	after, _ := hooks.vals["PostToolUse"].([]any)
	hooks.set("PostToolUse", append(after, entry))
}

// leanSessionSettings are the settings a session of role starts with for
// project p: settings, with what the role doesn't use of yours turned off and
// the environment sessionSettings adds.
func (c *Crew) leanSessionSettings(settings *object, role string, p *Project) launchSettings {
	return newLaunchSettings(settings, role, c.keepLoaded(p), func(s *object) string { return c.sessionSettings(s, p) })
}

// workerSettings are the settings workers run with:
// config/worker-settings.json, plus the project's projects/<p>/worker-settings.json
// when it has one (allow rules or env for that project's test commands, say), made
// lean by leanSessionSettings. The project file can only add: objects are merged and
// arrays appended, but any value the shipped file sets wins, so a project can't drop
// a deny rule. It also checks WORKER_AUTOCOMPACT_WINDOW, so a bad value stops a
// dispatch before its worktree exists.
func (c *Crew) workerSettings(p *Project) (launchSettings, error) {
	if w := p.Settings["WORKER_AUTOCOMPACT_WINDOW"]; !autocompactWindow.MatchString(w) {
		return launchSettings{}, fail("WORKER_AUTOCOMPACT_WINDOW must be auto or a token count like 400k, not '%s'", w)
	}
	settings, err := readSettings(c.path("config/worker-settings.json"))
	if err != nil {
		return launchSettings{}, err
	}
	if extra := filepath.Join(p.Dir, "worker-settings.json"); isFile(extra) {
		more, err := readSettings(extra)
		if err != nil {
			return launchSettings{}, err
		}
		settings = addOnly(settings, more).(*object)
	}
	return c.leanSessionSettings(settings, "implementer", p), nil
}

// goalLeadSettings are the settings goal leads run with: the lead's settings,
// lead/.claude/settings.json, all but their "agent", with the pause hook, as
// leanSessionSettings. The lead's session takes its agent from that file, a goal
// lead from --agent. Not the lead's settings.local.json: a goal lead works in its
// own checkout.
func (c *Crew) goalLeadSettings(p *Project) (launchSettings, error) {
	lead, err := readSettings(c.path("lead/.claude/settings.json"))
	if err != nil {
		return launchSettings{}, err
	}
	lead.del("agent")
	addPauseHook(lead)
	return c.leanSessionSettings(lead, "goal-lead", p), nil
}

// launchWorker is the launcher of project p's workers that run on model at
// effort, or on the defaults when they're "". It fails when their settings do
// (workerSettings).
func (c *Crew) launchWorker(p *Project, model, effort string) (launcher, error) {
	settings, err := c.workerSettings(p)
	if err != nil {
		return launcher{}, err
	}
	l := c.newLauncher(p, "worker", "implementer", settings, "--permission-mode", p.Settings["WORKER_PERMISSION_MODE"],
		"--autocompact", p.Settings["WORKER_AUTOCOMPACT_WINDOW"])
	l.model, l.effort = model, effort
	return l, nil
}
