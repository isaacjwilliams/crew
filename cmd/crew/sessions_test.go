package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

// A session's turn has ended when its transcript, found under
// CLAUDE_CONFIG_DIR, ends with a turn_duration entry; a prompt or a reply after
// it means the next turn is running.
func TestTurnEndedReadsTheSessionTranscript(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	transcript := filepath.Join(dir, "projects", "-home-me-work", "s1.jsonl")
	os.MkdirAll(filepath.Dir(transcript), 0o755)
	ended := `{"type":"assistant"}` + "\n" + `{"type":"system","subtype":"turn_duration"}` + "\n\n"
	for _, c := range []struct {
		name, transcript string
		want             bool
	}{
		{"turn_duration last", ended, true},
		{"a prompt after it", ended + `{"type":"user"}` + "\n", false},
		{"a reply with no turn_duration", `{"type":"assistant"}` + "\n", false},
	} {
		os.WriteFile(transcript, []byte(c.transcript), 0o644)
		if got := turnEnded("s1"); got != c.want {
			t.Errorf("%s: turnEnded = %v; want %v", c.name, got, c.want)
		}
	}
	if turnEnded("no-such-session") {
		t.Error("turnEnded is true for a session with no transcript")
	}
}

// listingCrew is a crew whose claude agents lists jobs, with each session's
// transcript under CLAUDE_CONFIG_DIR.
func listingCrew(t *testing.T, jobs []fakeJob, transcripts map[string]string) *Crew {
	t.Helper()
	onlyOnPath(t, "git")
	config := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	dir := filepath.Join(config, "projects", "-home-me-work")
	os.MkdirAll(dir, 0o755)
	for session, content := range transcripts {
		os.WriteFile(filepath.Join(dir, session+".jsonl"), []byte(content), 0o644)
	}
	fakes := newFakes(t)
	fakes.claude.Jobs = jobs
	return &Crew{Home: t.TempDir(), tools: tools{toolset: fakes}}
}

// listed is what claude agents lists to c, failing the test if it can't list.
func listed(t *testing.T, c *Crew) Agents {
	t.Helper()
	as, err := c.listAgents()
	if err != nil {
		t.Fatal(err)
	}
	return as
}

// claude agents can list a job as working after its turn has ended: a shell it
// started keeps it working, and the state can stay working once its process has
// exited.
func TestAWorkingJobWhoseTurnEnded(t *testing.T) {
	ended := `{"type":"system","subtype":"turn_duration"}` + "\n"
	as := listed(t, listingCrew(t, []fakeJob{
		{ID: "live", State: "working", Open: true, Status: "busy", SessionID: "live-s"},
		{ID: "gone", State: "working", SessionID: "gone-s"},
	}, map[string]string{"live-s": ended, "gone-s": ended}))
	if as.jobBusy("live") || as.jobState("live") != "idle, background task running" {
		t.Errorf("with its process running: busy %v, state %q", as.jobBusy("live"), as.jobState("live"))
	}
	if as.jobBusy("gone") || as.jobState("gone") != "idle" {
		t.Errorf("with its process gone: busy %v, state %q", as.jobBusy("gone"), as.jobState("gone"))
	}
}

// claude runs in crew's own environment, but for what a session crew was
// started from sets for itself, with this home's bin/ first on PATH.
func TestClaudeRunsInCrewsEnvironmentWithoutItsSessions(t *testing.T) {
	c := &Crew{Home: t.TempDir()}
	inALeadsSession(t)
	checkClaudesEnv(t, c, c.claude("agents").Env)
}

// inALeadsSession gives t the environment of a command that a lead's Claude
// Code session runs.
func inALeadsSession(t *testing.T) {
	t.Helper()
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("CREW_PROJECT", "p")
	t.Setenv("CREW_LEAD_FINGERPRINT", "started")
	t.Setenv("CREW_LEAD_INSTRUCTIONS", "started")
}

// checkClaudesEnv fails t unless env is crew's own without what a lead's
// session sets for itself, and with c's bin/ first on PATH. env may hold more.
func checkClaudesEnv(t *testing.T, c *Crew, env []string) {
	t.Helper()
	dropped := []string{"CLAUDECODE", "CREW_PROJECT", "CREW_LEAD_FINGERPRINT", "CREW_LEAD_INSTRUCTIONS"}
	for _, e := range env {
		if name, _, _ := strings.Cut(e, "="); slices.Contains(dropped, name) {
			t.Errorf("claude's environment holds %s, want it dropped", e)
		}
	}
	for _, e := range os.Environ() {
		name, value, _ := strings.Cut(e, "=")
		if slices.Contains(dropped, name) {
			continue
		}
		if name == "PATH" {
			e = "PATH=" + c.path("bin") + string(os.PathListSeparator) + value
		}
		if !slices.Contains(env, e) {
			t.Errorf("claude's environment has no %s", e)
		}
	}
}

// Stopping jobs waits about 10 seconds in all for their processes to close,
// then gives up on those still open.
func TestStopJobsGivesUpAfterTenSeconds(t *testing.T) {
	onlyOnPath(t, "git")
	fakes := newFakes(t)
	fakes.claude.Jobs = []fakeJob{
		{ID: "stops", State: "done", Status: "idle", SessionID: "stops-s", Open: true},
		{ID: "stuck", State: "done", Status: "idle", SessionID: "stuck-s", Open: true, Stuck: true},
	}
	c := &Crew{Home: t.TempDir(), tools: tools{toolset: fakes}}
	if open := c.stopJobs([]string{"stops", "stuck"}); !slices.Equal(open, []string{"stuck"}) {
		t.Errorf("stopJobs left %q open, want stuck alone", open)
	}
	if fakes.slept != 10*time.Second {
		t.Errorf("stopJobs waited %v, want 10s", fakes.slept)
	}
}

func TestAWorkerWithoutAModelOrEffortLaunchesAsBefore(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := &Crew{Home: t.TempDir()}
	if err := os.MkdirAll(c.path("config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.path("config/worker-settings.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := &Project{Name: "p", Dir: t.TempDir(), Settings: Settings{"WORKER_PERMISSION_MODE": "auto", "WORKER_AUTOCOMPACT_WINDOW": "400k"}}
	unset, err := c.launchWorker(p, "", "")
	if err != nil {
		t.Fatal(err)
	}
	sonnet, err := c.launchWorker(p, "sonnet", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(unset.flags, "--model") || unset.model != "" {
		t.Errorf("a worker without a model got one: %q, model %q", unset.flags, unset.model)
	}
	// The model and effort are recorded and compared on their own, so they change neither.
	if !slices.Equal(sonnet.flags, unset.flags) || sonnet.fingerprint != unset.fingerprint || sonnet.model != "sonnet" || sonnet.effort != "medium" {
		t.Errorf("a model or effort changed the flags or fingerprint: %q %s, want %q %s", sonnet.flags, sonnet.fingerprint, unset.flags, unset.fingerprint)
	}
}

// reply is a transcript entry of an assistant reply written at at, whose
// request sent tokens of context: a few as input and cache write, the rest
// read from cache. Its message ID is the time.
func reply(at time.Time, tokens int, more string) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,%s"message":{"id":"msg_%d","model":"claude-opus-5-5","usage":{"input_tokens":2,"cache_creation_input_tokens":1000,"cache_read_input_tokens":%d,"output_tokens":500}}}`,
		at.Format(time.RFC3339Nano), more, at.Unix(), tokens-1002) + "\n"
}

// coldResume asks Claude Code's cache rule about the transcript's last
// request, and says why it's cold: how long ago it was, and how big. When the
// transcript can't say, the session resumes.
func TestColdResumeSaysWhyTheLastRequestIsCold(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	path := filepath.Join("projects", "-home-me-work", "s1.jsonl")
	at := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name   string
		idle   time.Duration
		tokens int
		want   string
	}{
		{"cold, with a big context", 9 * time.Hour, 143_201, "idle 9h, with 143k tokens of context"},
		{"recent, with a big context", 5 * time.Minute, 143_201, ""},
	} {
		writeTranscript(t, dir, path, `{"type":"user"}`+"\n", reply(at, c.tokens, ""), `{"type":"user"}`+"\n")
		if got := coldResume("s1", at.Add(c.idle)); got != c.want {
			t.Errorf("%s: coldResume = %q; want %q", c.name, got, c.want)
		}
	}
	if got := coldResume("no-such-session", at.Add(9*time.Hour)); got != "" {
		t.Errorf("a session with no transcript: coldResume = %q; want it to resume", got)
	}
	writeTranscript(t, dir, path, `{"type":"user"}`+"\n", `{"type":"system","subtype":"turn_duration"}`+"\n")
	if got := coldResume("s1", at.Add(9*time.Hour)); got != "" {
		t.Errorf("a transcript with no request: coldResume = %q; want it to resume", got)
	}
}

// The last request is the session's own last reply, by its timestamp, with
// its fullest usage. Entries written after it, a copy of it with its counts
// zeroed, the session's subagents' requests and Claude Code's own messages
// don't move it.
func TestLastRequestIsTheSessionsOwnLastReply(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s1.jsonl")
	at := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	later := at.Add(3 * time.Hour)
	own := reply(at.Add(-time.Second), 120_000, "") + reply(at, 143_201, "")
	for _, c := range []struct{ name, transcript string }{
		{"its last reply ends the transcript", own},
		{"entries written after it", own + `{"type":"user"}` + "\n" + fmt.Sprintf(`{"type":"last-prompt","timestamp":%q}`, later.Format(time.RFC3339)) + "\n\n"},
		{"a subagent's reply after it", own + reply(later, 20_000, `"isSidechain":true,`)},
		{"an API error after it", own + fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"model":"<synthetic>","usage":{"input_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":0}}}`, later.Format(time.RFC3339)) + "\n"},
		{"a copy of it with its counts zeroed", own + fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"id":"msg_%d","model":"claude-opus-5-5","usage":{"input_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":0}}}`, later.Format(time.RFC3339), at.Unix()) + "\n"},
	} {
		writeTranscript(t, dir, "s1.jsonl", c.transcript)
		gotAt, tokens, ok := lastRequest(path)
		if !ok || !gotAt.Equal(at) || tokens != 143_201 {
			t.Errorf("%s: lastRequest = %v, %d, %v; want %v, 143201, true", c.name, gotAt, tokens, ok, at)
		}
	}
	writeTranscript(t, dir, "s1.jsonl", `{"type":"user"}`+"\n")
	if _, _, ok := lastRequest(path); ok {
		t.Error("lastRequest found a request in a transcript without one")
	}
	// A reply cut off as it was written may be a later request than the one
	// before it. Claude Code writes its type after its message.
	for _, cut := range []string{
		`{"parentUuid":"p1","isSidechain":false,"message":{"id":"msg_1","model":"claude-opus-5-5","usage":{"input_tokens":2,`,
		`{"type":"assistant","timestamp":`,
		"{not json",
	} {
		writeTranscript(t, dir, "s1.jsonl", own+cut+"\n")
		if _, _, ok := lastRequest(path); ok {
			t.Errorf("lastRequest gave the last reply it could read, though a line after it doesn't read: %s", cut)
		}
	}
}

// labelsOf are the labels of pieces of background work, in order.
func labelsOf(pieces []backgroundPiece) []string {
	var out []string
	for _, p := range pieces {
		out = append(out, p.label())
	}
	return out
}

// commandsOnly are pieces of background work started by these commands,
// with no description.
func commandsOnly(commands ...string) []backgroundPiece {
	var pieces []backgroundPiece
	for _, c := range commands {
		pieces = append(pieces, backgroundPiece{command: c})
	}
	return pieces
}

// bashCall is a Bash call and its result as a transcript holds them: one run in
// the background (more is `"run_in_background":true,`) or moved there at its
// timeout, with the background task ID id.
func bashCall(id, input, more string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_%s","name":"Bash","input":{%s%s}}]}}
{"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_%s","type":"tool_result","content":"Command running in background with ID: %s."}]},"toolUseResult":{"stdout":"","backgroundTaskId":%q}}
`, id, more, input, id, id, id)
}

// background is a Bash call run in the background, described.
func background(id, description string) string {
	return bashCall(id, fmt.Sprintf(`"command":"bin/%s","description":%q`, id, description), `"run_in_background":true,`)
}

// notice is the task notification Claude Code queues when background task id
// finishes with status.
func notice(id, status string) string {
	return queued(fmt.Sprintf(`<task-id>%s</task-id>\n<status>%s</status>`, id, status))
}

// queued is a task notification with body, as Claude Code queues it.
func queued(body string) string {
	return `{"type":"queue-operation","operation":"enqueue","content":"<task-notification>\n` + body + `\n</task-notification>"}` + "\n"
}

// taskStop is a TaskStop call that stopped background task id, and its result.
func taskStop(id string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_stop_%s","name":"TaskStop","input":{"task_id":%q}}]}}
{"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_stop_%s","type":"tool_result","content":"stopped"}]},"toolUseResult":{"message":"Successfully stopped task: %s","task_id":%q,"task_type":"local_bash"}}
`, id, id, id, id, id)
}

const turnEnd = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Waiting."}]}}
{"type":"system","subtype":"turn_duration"}
`

// A transcript names each background command still running, by its
// description, or its command without one; a finished or stopped one, or one
// lost with the session's last process, isn't named. When a line doesn't
// read, a start can't be named, or a notice has no task ID or gives one of
// its commands a status crew doesn't know, it names none.
func TestBackgroundCommandsNamesTheOnesStillRunning(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s1.jsonl")
	server, checks := background("b1", "bin/rails server"), background("b2", "Run the clone checks")
	for _, c := range []struct {
		name, transcript string
		want             []string
	}{
		{"one running", server + turnEnd, []string{"bin/rails server"}},
		{"two running, in the order they started", server + checks + turnEnd, []string{"bin/rails server", "Run the clone checks"}},
		{"one started and finished", checks + turnEnd + notice("b2", "completed") + turnEnd, nil},
		{"one of two finished", server + checks + notice("b2", "failed") + turnEnd, []string{"bin/rails server"}},
		{"one killed", checks + notice("b2", "killed") + turnEnd, nil},
		{"one lost with the session's last process", server + checks + notice("b1", "stopped") + turnEnd, []string{"Run the clone checks"}},
		{"one that finished before its start was written", server + notice("b2", "failed") + checks + turnEnd, []string{"bin/rails server"}},
		{"one stopped with TaskStop, which sends no notice", server + taskStop("b1") + turnEnd, nil},
		{"one moved to the background at its timeout", bashCall("b3", `"command":"bin/rake db:restore","description":"Restore the backup"`, "") + turnEnd, []string{"Restore the backup"}},
		{"one with no description", bashCall("b4", `"command":"npm run dev"`, `"run_in_background":true,`) + turnEnd, []string{"npm run dev"}},
		{"a subagent's notice and a monitor's event", checks + notice("a17", "completed") +
			queued(`<task-id>m1</task-id>\n<event>ready</event>`) + turnEnd, []string{"Run the clone checks"}},
		{"nothing in the background", turnEnd, nil},
		{"a subagent's own background command", strings.ReplaceAll(server, `{"type":`, `{"isSidechain":true,"type":`) + turnEnd, nil},
		{"a line that doesn't read", server + `{"type":"assistant","mess` + "\n" + turnEnd, nil},
		{"a start whose call isn't in the transcript", checks + strings.SplitAfter(server, "\n")[1] + turnEnd, nil},
		{"a start with neither a description nor a command", checks + bashCall("b5", `"timeout":600000`, `"run_in_background":true,`) + turnEnd, nil},
		{"a notice with no task ID", server + queued(`<status>completed</status>`) + turnEnd, nil},
		{"a notice of its own with a status crew doesn't know", server + checks + notice("b1", "paused") + turnEnd, nil},
		{"a notice of its own, before its start, with a status crew doesn't know", notice("b1", "paused") + server + checks + turnEnd, nil},
		{"a notice of its own with no status", server + checks + queued(`<task-id>b1</task-id>`) + turnEnd, nil},
	} {
		os.WriteFile(path, []byte(c.transcript), 0o644)
		if got := readBackground(path); !slices.Equal(labelsOf(got.running), c.want) || got.unsure {
			t.Errorf("%s: readBackground = %+v; want %q", c.name, got, c.want)
		}
	}
	if got := readBackground(filepath.Join(dir, "none.jsonl")); got.waiting() {
		t.Errorf("with no transcript: readBackground = %+v; want nothing", got)
	}
}

// A transcript keeps each piece's description and its command apart, so the
// live view can tell a command that came with no description.
func TestBackgroundCommandsKeepTheDescriptionAndTheCommandApart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s1.jsonl")
	os.WriteFile(path, []byte(background("b1", "Serve the app")+undescribed("b2", "npm run dev")+reviewLaunched+turnEnd), 0o644)
	want := []backgroundPiece{{description: "Serve the app", command: "bin/b1"}, {command: "npm run dev"},
		{description: "Pre-PR readability review"}}
	if got := readBackground(path).running; !slices.Equal(got, want) {
		t.Errorf("readBackground names %+v, want %+v", got, want)
	}
}

// Lines copied from real transcripts, trimmed to the fields crew reads and a
// little more. A launch is the Agent call and the result that says it's
// running in the background.
const (
	// 001-project-memory, session cbe54d07: a casual-observer launched, then
	// finished.
	reviewLaunched = `{"isSidechain":false,"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_01FxpaT5seqmYetHrJVDrfBw","name":"Agent","input":{"subagent_type":"casual-observer","description":"Pre-PR readability review","prompt":"Review the change origin/main...HEAD in this repository"}}]}}
{"isSidechain":false,"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_01FxpaT5seqmYetHrJVDrfBw","type":"tool_result","content":[{"type":"text","text":"Async agent launched successfully."}]}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"a1ec01f3f781d94df","description":"Pre-PR readability review","resolvedModel":"claude-sonnet-5-5","canReadOutputFile":true,"canContinueAgent":true}}
`
	reviewFinished = `{"type":"queue-operation","operation":"enqueue","content":"<task-notification>\n<task-id>a1ec01f3f781d94df</task-id>\n<tool-use-id>toolu_01FxpaT5seqmYetHrJVDrfBw</tool-use-id>\n<status>completed</status>\n<summary>Agent \"Pre-PR readability review\" finished</summary>\n<note>A task-notification fires each time this agent stops with no live background children of its own. The user can send it another message and resume it, so the same task-id may notify more than once.</note>\n<result>This agent's report was delivered to you as a message from \"a1ec01f3f781d94df\" (its SubagentHandback call). Read it there; it is not repeated here.\n</result>\n</task-notification>"}
`

	// 090-handover-needs-review, session 326045b7: a reviewer that stopped
	// with background work of its own still running, which Claude Code queued
	// and then attached, and later finished.
	coldReviewLaunched = `{"isSidechain":false,"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_01PFCqiu9ULsx8Ew3ebFfKyj","name":"Agent","input":{"description":"Review PR 85 cold","subagent_type":"reviewer","prompt":"Review 60e64e57..HEAD"}}]}}
{"isSidechain":false,"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_01PFCqiu9ULsx8Ew3ebFfKyj","type":"tool_result","content":[{"type":"text","text":"Async agent launched successfully."}]}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"ac591b17c448fc1f9","description":"Review PR 85 cold","resolvedModel":"claude-opus-5-5","canReadOutputFile":true,"canContinueAgent":true}}
`
	coldReviewWaitingNotice = `<task-notification>\n<task-id>ac591b17c448fc1f9</task-id>\n<tool-use-id>toolu_01PFCqiu9ULsx8Ew3ebFfKyj</tool-use-id>\n<status>completed</status>\n<summary>Agent \"Review PR 85 cold\" is waiting on its own background work</summary>\n<note>This agent stopped with background work of its own still running. It may resume on its own when that work completes or reports, and the same task-id notifies again if it does; the result below may be interim.</note>\n<usage><subagent_tokens>66102</subagent_tokens><tool_uses>27</tool_uses><duration_ms>492472</duration_ms></usage>\n</task-notification>`
	coldReviewWaiting       = `{"type":"queue-operation","operation":"enqueue","content":"` + coldReviewWaitingNotice + `"}
{"isSidechain":false,"type":"attachment","uuid":"dc660bca-2558-4968-86d7-da2164e2edbb","attachment":{"type":"queued_command","prompt":"` + coldReviewWaitingNotice + `"}}
`
	coldReviewFinished = `{"type":"queue-operation","operation":"enqueue","content":"<task-notification>\n<task-id>ac591b17c448fc1f9</task-id>\n<status>completed</status>\n<summary>Agent \"Review PR 85 cold\" finished</summary>\n<usage><subagent_tokens>66645</subagent_tokens><tool_uses>27</tool_uses><duration_ms>792093</duration_ms></usage>\n</task-notification>"}
`

	// goal-002-do-next-column-done-by-thanksgiving (rolemodel), session
	// 6d286ff7: a fork launched, finished, resumed by SendMessage, and finished
	// again.
	intakeLaunched = `{"isSidechain":false,"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_01AkjJrjdMifnPGQTVAj1tfT","name":"Agent","input":{"description":"Intake: todo.md triage","subagent_type":"fork","prompt":"You are a fork of the goal lead."}}]}}
{"isSidechain":false,"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_01AkjJrjdMifnPGQTVAj1tfT","type":"tool_result","content":[{"type":"text","text":"Async agent launched successfully."}]}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"a8fe0aadd4b3cbf2c","description":"Intake: todo.md triage","resolvedModel":"claude-opus-5-5","canReadOutputFile":true,"canContinueAgent":true}}
`
	intakeFinished = `{"type":"queue-operation","operation":"enqueue","content":"<task-notification>\n<task-id>a8fe0aadd4b3cbf2c</task-id>\n<tool-use-id>toolu_01AkjJrjdMifnPGQTVAj1tfT</tool-use-id>\n<status>completed</status>\n<summary>Agent \"Intake: todo.md triage\" finished</summary>\n<result>Task 150 (todo.md triage): intake is done, nothing parked, ready for plan review.</result>\n<usage><subagent_tokens>161894</subagent_tokens><tool_uses>27</tool_uses><duration_ms>322965</duration_ms></usage>\n</task-notification>"}
`
	intakeResumed = `{"isSidechain":false,"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_01QetyR3RER2nV79RKyvMq1P","name":"SendMessage","input":{"to":"a8fe0aadd4b3cbf2c","summary":"Revise 150 brief per plan review","message":"Plan review of 150 came back. Revise the brief."}}]}}
{"isSidechain":false,"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_01QetyR3RER2nV79RKyvMq1P","type":"tool_result","content":[{"type":"text","text":"{\"success\":true,\"message\":\"Resuming agent a8fe0aa\",\"resumedAgentId\":\"a8fe0aadd4b3cbf2c\"}"}]}]},"toolUseResult":{"success":true,"message":"Resuming agent a8fe0aa","resumedAgentId":"a8fe0aadd4b3cbf2c","revivedAgentId":"a8fe0aadd4b3cbf2c","pin":{"id":"a8fe0aadd4b3cbf2c","name":"a8fe0aadd4b3cbf2c","ref":"8dad60"}}}
`
	intakeFinishedAgain = `{"type":"queue-operation","operation":"enqueue","content":"<task-notification>\n<task-id>a8fe0aadd4b3cbf2c</task-id>\n<tool-use-id>toolu_01QetyR3RER2nV79RKyvMq1P</tool-use-id>\n<status>completed</status>\n<summary>Agent \"Intake: todo.md triage\" finished</summary>\n<result>I revised the 150 brief for all three plan-review findings; nothing is parked.</result>\n<usage><subagent_tokens>180439</subagent_tokens><tool_uses>5</tool_uses><duration_ms>154645</duration_ms></usage>\n</task-notification>"}
`

	// goal-001-part-1-of-the-next-version-design-review, session 41011811: a
	// session resumed after its last process exited, whose first line is the
	// notice that two plan reviews it had launched were lost with it.
	plansLost = `{"type":"queue-operation","operation":"enqueue","content":"<task-notification>\n<task-id>a35b83294842636f9</task-id>\n<task-id>a50c093c6ef7ecd93</task-id>\n<status>failed</status>\n<summary>2 background agents didn't finish before the previous session ended: \"Plan review 038\" (a35b83294842636f9), \"Plan review 039\" (a50c093c6ef7ecd93).</summary>\n<note>They were running when the previous Claude Code process exited and did not complete. Their in-process state was lost. Check each agent's worktree/output for partial work before assuming the tasks landed.</note>\n</task-notification>"}
`
	plansLaunched = `{"isSidechain":false,"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_017WQKqg9qttYZU7wrEkszwb","name":"Agent","input":{"description":"Plan review 038","subagent_type":"plan-reviewer","prompt":"tasks/038.md"}}]}}
{"isSidechain":false,"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_017WQKqg9qttYZU7wrEkszwb","type":"tool_result","content":[{"type":"text","text":"Async agent launched successfully."}]}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"a35b83294842636f9","description":"Plan review 038"}}
{"isSidechain":false,"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_01M5N9DuCyhUQwJFhaq6Nmtn","name":"Agent","input":{"description":"Plan review 039","subagent_type":"plan-reviewer","prompt":"tasks/039.md"}}]}}
{"isSidechain":false,"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_01M5N9DuCyhUQwJFhaq6Nmtn","type":"tool_result","content":[{"type":"text","text":"Async agent launched successfully."}]}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"a50c093c6ef7ecd93","description":"Plan review 039"}}
`

	// crew's lead, session 5f162254: a subagent the lead stopped.
	classifyLaunched = `{"isSidechain":false,"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_01DzoNeJqcgKDu4ohincBY9V","name":"Agent","input":{"description":"Classify test-review outcomes","subagent_type":"general-purpose","model":"sonnet","prompt":"Classify what each review run contributed."}}]}}
{"isSidechain":false,"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_01DzoNeJqcgKDu4ohincBY9V","type":"tool_result","content":[{"type":"text","text":"Async agent launched successfully."}]}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"a6b5761e87eb89cb6","description":"Classify test-review outcomes"}}
`
	classifyStopped = `{"type":"queue-operation","operation":"enqueue","content":"<task-notification>\n<task-id>a6b5761e87eb89cb6</task-id>\n<tool-use-id>toolu_01DzoNeJqcgKDu4ohincBY9V</tool-use-id>\n<status>killed</status>\n<summary>Agent \"Classify test-review outcomes\" was stopped by Claude</summary>\n</task-notification>"}
`
)

// delivered is a queued line's task notification as Claude Code delivers it, a
// prompt of its own on the line with uuid.
func delivered(queuedLine, uuid string) string {
	var l struct{ Content string }
	json.Unmarshal([]byte(queuedLine), &l)
	b, _ := json.Marshal(map[string]any{"type": "user", "uuid": uuid, "message": map[string]any{"role": "user", "content": l.Content}})
	return string(b) + "\n"
}

// reviewWorkingAgain is the notice Claude Code queues when another agent, by,
// sends the finished review a message, which starts it again;
// reviewFinishedElsewhere, the one it queues when that run finishes, whose
// result goes to the other agent. They're from Claude Code 2.1.328's source:
// no transcript here holds one.
func reviewWorkingAgain(by string) string {
	return queued(`<task-id>a1ec01f3f781d94df</task-id>\n<summary>Agent \"Pre-PR readability review\" is working again: another agent (` + by + `) sent it a message after it had stopped</summary>`)
}

var reviewFinishedElsewhere = queued(`<task-id>a1ec01f3f781d94df</task-id>\n<summary>Agent \"Pre-PR readability review\" finished</summary>`)

// A transcript names each background subagent still running by its Agent
// call's description, from its launch, or its resume by SendMessage, to its
// next notice that its run ended: it finished, failed, was stopped, was lost
// with the session's last process, or now reports to another agent. A notice
// is read once however many times it's written, but the same notice sent
// again is read again. A notice that it waits on its own background work
// doesn't end it, and one that it's working again starts another run. When
// crew can't tell whether a subagent it launched still runs, it's unsure; when
// it can't follow a command, it's unsure only while a subagent runs.
func TestReadBackgroundFollowsBackgroundSubagents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s1.jsonl")
	server := background("b1", "bin/rails server")
	unknownNotice := func(status, summary string) string {
		return queued(`<task-id>a1ec01f3f781d94df</task-id>\n<status>` + status + `</status>\n<summary>` + summary + `</summary>`)
	}
	for _, c := range []struct {
		name, transcript string
		want             []string
		unsure           bool
	}{
		{"launched", reviewLaunched + turnEnd, []string{"Pre-PR readability review"}, false},
		{"launched and finished", reviewLaunched + turnEnd + reviewFinished + turnEnd, nil, false},
		{"finished, delivered as a prompt", reviewLaunched + turnEnd + delivered(reviewFinished, "u1") + turnEnd, nil, false},
		{"finished, then working again, delivered with no uuid", reviewLaunched + turnEnd + delivered(reviewFinished, "") +
			delivered(reviewWorkingAgain("lead"), "") + turnEnd, nil, true},
		{"finished, queued and delivered with no uuid", reviewLaunched + reviewFinished + delivered(reviewFinished, "") + turnEnd, nil, false},
		{"beside a command", server + reviewLaunched + turnEnd, []string{"bin/rails server", "Pre-PR readability review"}, false},
		{"waiting on its own background work", coldReviewLaunched + turnEnd + coldReviewWaiting + turnEnd, []string{"Review PR 85 cold"}, false},
		{"waiting on its own background work, then finished", coldReviewLaunched + turnEnd + coldReviewWaiting + turnEnd + coldReviewFinished + turnEnd, nil, false},
		{"finished, then resumed by SendMessage", intakeLaunched + intakeFinished + intakeResumed + turnEnd, []string{"Intake: todo.md triage"}, false},
		{"resumed and finished again", intakeLaunched + intakeFinished + intakeResumed + intakeFinishedAgain + turnEnd, nil, false},
		{"stopped", classifyLaunched + classifyStopped + turnEnd, nil, false},
		{"two lost with the last process, noticed before their launch", plansLost + plansLaunched + turnEnd, nil, false},
		{"one of two lost", plansLaunched + strings.ReplaceAll(plansLost, `<task-id>a50c093c6ef7ecd93</task-id>\n`, "") + turnEnd, []string{"Plan review 039"}, false},
		{"resumed after a notice written twice", intakeLaunched + intakeFinished + delivered(intakeFinished, "u1") + intakeResumed + turnEnd, []string{"Intake: todo.md triage"}, false},
		{"a line that doesn't read after a launch", reviewLaunched + `{"type":"user","mess` + "\n" + reviewFinished + turnEnd, nil, true},
		{"stopped at its turn limit", reviewLaunched + unknownNotice("completed", `Agent \"Pre-PR readability review\" stopped at its 40-turn limit (partial result)`) + turnEnd, nil, false},
		{"failed", reviewLaunched + unknownNotice("failed", `Agent \"Pre-PR readability review\" failed: Unknown error`) + turnEnd, nil, false},
		{"stopped with no reason", reviewLaunched + unknownNotice("killed", `Agent \"Pre-PR readability review\" was stopped`) + turnEnd, nil, false},
		{"stopped with a reason", reviewLaunched + unknownNotice("killed", `Agent \"Pre-PR readability review\" was stopped: out of memory`) + turnEnd, nil, false},
		{"handed to another agent", reviewLaunched + unknownNotice("", `Agent \"Pre-PR readability review\" was resumed by another agent and now reports to it; its completion will not be delivered here.`) + turnEnd, nil, false},
		{"waiting, then handed to another agent", reviewLaunched + unknownNotice("", `Agent \"Pre-PR readability review\", which was waiting on its own background work, was resumed by another agent (lead) and now reports to that agent.`) + turnEnd, nil, false},
		{"finished, then working again", reviewLaunched + reviewFinished + reviewWorkingAgain("lead") + turnEnd, []string{"Pre-PR readability review"}, false},
		{"working again for two agents in turn, finishing each time", reviewLaunched + reviewFinished +
			reviewWorkingAgain("lead") + reviewFinishedElsewhere + delivered(reviewFinishedElsewhere, "u1") +
			reviewWorkingAgain("reviewer") + reviewFinishedElsewhere + delivered(reviewFinishedElsewhere, "u2") + turnEnd, nil, false},
		{"working again for one agent twice", reviewLaunched + reviewFinished +
			reviewWorkingAgain("lead") + reviewFinishedElsewhere + reviewWorkingAgain("lead") + turnEnd, []string{"Pre-PR readability review"}, false},
		{"a notice's delivery written twice", reviewLaunched + reviewFinished + delivered(reviewFinished, "u1") + delivered(reviewFinished, "u1") +
			reviewWorkingAgain("lead") + turnEnd, []string{"Pre-PR readability review"}, false},
		{"restarted with the session", reviewLaunched + unknownNotice("", `Background agent \"Pre-PR readability review\" was restarted after the previous session ended`) + turnEnd, []string{"Pre-PR readability review"}, false},
		{"finished before the session ended", reviewLaunched + unknownNotice("completed", `Background agent \"Pre-PR readability review\" finished before the previous session ended, but its result was never reported`) + turnEnd, nil, false},
		{"lost with the session", reviewLaunched + unknownNotice("stopped", `Background agent \"Pre-PR readability review\" didn't finish before the previous session ended`) + turnEnd, nil, false},
		{"a notice of it with a summary crew doesn't know", reviewLaunched + unknownNotice("completed", `Agent \"Pre-PR readability review\" handed back`) + turnEnd, nil, true},
		{"a launch with no description", strings.ReplaceAll(reviewLaunched, `"description":"Pre-PR readability review",`, "") + turnEnd, nil, true},
		{"a resume of a subagent it didn't launch", intakeResumed + turnEnd, nil, true},
		{"a notice with no task ID, beside a launch", reviewLaunched + queued(`<status>completed</status>`) + turnEnd, nil, true},
		{"a notice with no task ID, after a finish", reviewLaunched + reviewFinished + queued(`<status>completed</status>`) + turnEnd, nil, false},
		{"a command's notice of a status crew doesn't know, beside a launch", reviewLaunched + server + notice("b1", "paused") + turnEnd, nil, true},
		{"a command's notice of a status crew doesn't know, after a finish", reviewLaunched + reviewFinished + server + notice("b1", "paused") + turnEnd, nil, false},
		{"a subagent's own subagent", strings.ReplaceAll(reviewLaunched, `"isSidechain":false`, `"isSidechain":true`) + turnEnd, nil, false},
		{"a notice of a subagent it didn't launch", unknownNotice("completed", `Agent \"Pre-PR readability review\" handed back`) + turnEnd, nil, false},
	} {
		os.WriteFile(path, []byte(c.transcript), 0o644)
		if got := readBackground(path); !slices.Equal(labelsOf(got.running), c.want) || got.unsure != c.unsure {
			t.Errorf("%s: readBackground = %+v; want %q, unsure %v", c.name, got, c.want, c.unsure)
		}
	}
}

// A job whose turn ended while a background command or subagent it started
// still runs shows as idle with how many are running, on a task's row or a
// goal's, and isn't
// busy: it isn't counted against MAX_WORKERS. One that can't be read so
// shows as it did before: with no process, listed as anything but working, or
// with no transcript.
func TestAJobWaitingOnItsBackgroundWork(t *testing.T) {
	waiting := background("b1", "bin/rails server") + turnEnd
	busy := func(id string) fakeJob {
		return fakeJob{ID: id, State: "working", Open: true, Status: "busy", SessionID: id + "-s"}
	}
	c := listingCrew(t, []fakeJob{
		busy("waits"), busy("two"),
		{ID: "gone", State: "working", SessionID: "gone-s"},
		{ID: "done", State: "done", Open: true, Status: "idle", SessionID: "done-s"},
		{ID: "asks", State: "blocked", Open: true, Status: "busy", SessionID: "asks-s"},
		busy("mid"), busy("shell"), busy("none"), busy("agent"), busy("unnamed"),
	}, map[string]string{
		"waits-s": waiting, "two-s": background("b1", "bin/rails server") + background("b2", "npm run dev") + turnEnd,
		"gone-s": waiting, "done-s": waiting, "asks-s": waiting,
		"mid-s":     waiting + `{"type":"user","message":{"role":"user","content":"New input"}}` + "\n",
		"shell-s":   `{"type":"system","subtype":"turn_duration"}` + "\n",
		"agent-s":   reviewLaunched + background("b2", "npm run dev") + turnEnd,
		"unnamed-s": strings.ReplaceAll(reviewLaunched, `"description":"Pre-PR readability review",`, "") + turnEnd,
	})
	as := listed(t, c)
	for job, want := range map[string]string{
		"waits": "idle, 1 bg task", "two": "idle, 2 bg tasks",
		"gone": "idle", "done": "done", "asks": "blocked", "mid": "working", "shell": "idle, background task running", "none": "working",
		"agent": "idle, 2 bg tasks", "unnamed": "idle, background task running",
	} {
		if got := as.jobState(job); got != want {
			t.Errorf("%s: state %q; want %q", job, got, want)
		}
	}
	if as.jobBusy("waits") || !as.jobBusy("mid") || !as.jobBusy("none") {
		t.Errorf("busy: waiting %v, mid-turn %v, with no transcript %v; want false, true, true", as.jobBusy("waits"), as.jobBusy("mid"), as.jobBusy("none"))
	}
	if got := goalFields(goalReport{Goal: Goal{docWith(t, "---\nstatus: running\n---\n")}, Lead: *as.find("waits")})[workerField].text; got != "idle, 1 bg task" {
		t.Errorf("a goal lead waiting on its background command shows as %q", got)
	}
	if got, want := texts(backgroundNotes(as.find("agent").Background.running)), []string{"in the background: Pre-PR readability review", "in the background: npm run dev"}; !slices.Equal(got, want) {
		t.Errorf("a job waiting on a subagent and a command has the notes %q; want %q", got, want)
	}
	for _, job := range []string{"gone", "done", "asks", "shell"} {
		if b := as.find(job).Background; b.waiting() {
			t.Errorf("%s: Background = %+v; want none", job, b)
		}
	}
}

// A field whose type changes in a later Claude Code loses only that field.
func TestAgentsReadEachFieldOnItsOwn(t *testing.T) {
	as := listed(t, listingCrew(t, []fakeJob{
		{ID: "a1", State: "working", Open: true, Status: "busy", SessionID: "a1-s", Name: "crew-x"},
		{ID: "b2", State: "blocked", SessionID: "b2-s", Fields: map[string]any{"pid": "4243", "waitingFor": map[string]any{"tool": "Bash"}}},
	}, nil))
	if len(as) != 2 || !as.jobBusy("a1") || as.jobBusy("b2") || !as.find("b2").open() || as.jobState("b2") != "blocked" {
		t.Errorf("agents = %+v", as)
	}
}

func TestAgentFilesAreTheAgentsOwnEverySubagentsAndItsProcedures(t *testing.T) {
	c := &Crew{Home: t.TempDir()}
	os.Mkdir(c.path("agents"), 0o755)
	for _, a := range []string{"lead", "goal-lead", "implementer", "gardener", "reviewer", "casual-observer"} {
		os.WriteFile(c.path("agents", a+".md"), []byte(a), 0o644)
	}
	writeFile(t, c, "# Goals", "procedures/goals.md")
	writeFile(t, c, "# Splitting", "procedures/shared/splitting.md")
	t.Setenv("HOME", t.TempDir())
	installed := installedAgents()
	want := []string{installed + "/implementer.md", installed + "/casual-observer.md", installed + "/reviewer.md"}
	if got := c.agentFiles("implementer"); !slices.Equal(got, want) {
		t.Errorf("agentFiles(implementer) = %v, want %v", got, want)
	}
	shared := c.path("procedures/shared/splitting.md")
	want = []string{installed + "/goal-lead.md", installed + "/casual-observer.md", installed + "/reviewer.md", shared}
	if got := c.agentFiles("goal-lead"); !slices.Equal(got, want) {
		t.Errorf("agentFiles(goal-lead) = %v, want %v", got, want)
	}
	want = []string{installed + "/lead.md", installed + "/casual-observer.md", installed + "/reviewer.md", shared, c.path("procedures/goals.md")}
	if got := c.agentFiles("lead"); !slices.Equal(got, want) {
		t.Errorf("agentFiles(lead) = %v, want %v", got, want)
	}
}

// Claude Code's agent, given the installed profiles and the home's subagents,
// fingerprints an implementer as a worker's launcher does, so the fingerprints
// tasks record still match once workers start through it. The implementer's
// settings turn off what a worker's do of yours, and neither fingerprint counts it.
func TestClaudeCodesFingerprintOfAnImplementerIsAWorkersLaunchers(t *testing.T) {
	c := &Crew{Home: t.TempDir()}
	fakeYourSetup(t)
	os.Mkdir(c.path("agents"), 0o755)
	os.MkdirAll(installedAgents(), 0o755)
	for _, a := range []string{"lead", "goal-lead", "implementer", "gardener", "reviewer", "casual-observer"} {
		os.WriteFile(c.path("agents", a+".md"), []byte(a), 0o644)
		os.WriteFile(filepath.Join(installedAgents(), a+".md"), []byte("You are the "+a+"."), 0o644)
	}
	os.Mkdir(c.path("config"), 0o755)
	os.WriteFile(c.path("config/worker-settings.json"), []byte("{}"), 0o644)
	p := &Project{Name: "p", Dir: t.TempDir(), Settings: Settings{"WORKER_PERMISSION_MODE": "auto", "WORKER_AUTOCOMPACT_WINDOW": "400k"}}
	launcher, err := c.launchWorker(p, "", "")
	if err != nil {
		t.Fatal(err)
	}
	settings, err := c.workerSettings(p)
	if err != nil {
		t.Fatal(err)
	}
	implementer := claudecode.Options{Profile: "implementer", PermissionMode: "auto", Autocompact: "400k",
		Settings: settings.loaded, CountedSettings: settings.counted}
	if !slices.Contains(launcher.flags, implementer.Settings) {
		t.Errorf("a worker's launcher starts it with %q, want the settings Claude Code gives an implementer, %s", launcher.flags, implementer.Settings)
	}
	claudeCode := claudecode.New(claudecode.Config{Roles: map[agent.Role]claudecode.Options{agent.Implementer: implementer},
		Profiles: installedAgents(), Subagents: c.subagents()})
	if got := claudeCode.Fingerprint(agent.Implementer); got != launcher.fingerprint {
		t.Errorf("Claude Code's fingerprint of an implementer = %s, a worker's launcher's = %s", got, launcher.fingerprint)
	}
}

// A driver's calls run with a worker's settings, and the driver tells its call to wrap
// up at a pause itself, then drops what the call returns. If the pause hook stopped the
// call first, crew would take its half-done work as the step's result.
func TestWorkerSettingsHaveNoPauseHook(t *testing.T) {
	c := &Crew{Home: t.TempDir()}
	writeFile(t, c, "{}", "config/worker-settings.json")
	p := &Project{Name: "p", Dir: t.TempDir(), Settings: Settings{"WORKER_AUTOCOMPACT_WINDOW": "400k"}}
	settings, err := c.workerSettings(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(settings.loaded, "pause --hook") {
		t.Errorf("a worker's settings run crew pause --hook: %s", settings.loaded)
	}
}

func TestSessionRolesAreTheAgentsTheLeadMayNotRunAsSubagents(t *testing.T) {
	settings, err := readSettings("../../lead/.claude/settings.json")
	if err != nil {
		t.Fatal(err)
	}
	// The settings deny some of Claude Code's own agents too; only crew's count here.
	var denied []string
	for _, rule := range settings.child("permissions").vals["deny"].([]any) {
		name, ok := strings.CutPrefix(rule.(string), "Agent(")
		name = strings.TrimSuffix(name, ")")
		if ok && isFile(filepath.Join("../../agents", name+".md")) {
			denied = append(denied, name)
		}
	}
	slices.Sort(denied)
	roles := slices.Sorted(slices.Values(sessionRoles))
	if !slices.Equal(denied, roles) {
		t.Errorf("the lead's settings deny the agents %v; sessionRoles is %v", denied, roles)
	}
}

// A clean restack works in the worktree without the ledger lock, so while
// one is open no session starts or resumes there.
func TestNoSessionStartsWhileARestackIsOpen(t *testing.T) {
	for name, resume := range map[string]bool{"a resume": true, "a fresh session": false} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.workers("done", false)
			task := f.task(t)
			f.resumable(t, task)
			tip := gitRepo{t, f.worktree()}.git("rev-parse", "HEAD")
			if _, err := addRestackRecord(task, &Restack{Reason: "parent moved", Branch: testBranch, From: tip, Base: "main", Cut: tip, Onto: tip, NewBase: "main"}); err != nil {
				t.Fatal(err)
			}
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			start, err := f.launchWorker(p, task.Model(), task.Effort())
			if err != nil {
				t.Fatal(err)
			}

			_, err = f.launchSession(start, task.Doc, f.worktree(), "carry on", resume)
			if want := "crew is making 001-task's restack, or was stopped in it, so it started no session; try again once the restack is through: 'crew restack 001-task --finish' finishes one crew was stopped in"; err == nil || err.Error() != want {
				t.Errorf("launchSession said %v, want %q", err, want)
			}
			f.sessionsLeftAlone(t)
		})
	}
}

// The default project's task would win a bare ID, so the command names this one by path.
func TestTheCommandThatFinishesARestackNamesItsOwnProjectsTask(t *testing.T) {
	f := newTestCrew(t, "git")
	reportTask(t, f.Crew, "p", testTask, false, "project: p")
	theirs := reportTask(t, f.Crew, "q", testTask, false, "project: q")
	if _, err := addRestackRecord(theirs, &Restack{Reason: "parent moved", Branch: testBranch, From: "a", Base: "main", Cut: "b", Onto: "c", NewBase: "main"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CREW_PROJECT", "p")
	if err, want := f.refuseWhileRestacking(theirs.Doc), "'crew restack '"+theirs.Path+"' --finish' finishes"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the refusal is %v, want %q in it", err, want)
	}
}

// When claude agents can't list the sessions, crew can't tell whether the
// session it would resume, or start afresh beside, still has its process open,
// so it starts nothing. Nor does it take that for a resume that failed, and
// start a fresh session instead.
func TestRelaunchStartsNothingWhileClaudeCantListTheSessions(t *testing.T) {
	for _, b := range brokenListings {
		for name, fresh := range map[string]bool{"a resume": false, "a fresh session": true} {
			t.Run(b.name+", "+name, func(t *testing.T) {
				f := newTestCrew(t, "git")
				f.workers("done", false)
				task := f.task(t)
				f.resumable(t, task)
				p, err := f.loadProject("p")
				if err != nil {
					t.Fatal(err)
				}
				start, err := f.launchWorker(p, task.Model(), task.Effort())
				if err != nil {
					t.Fatal(err)
				}
				b.breaks(f.fakes)

				_, err = f.relaunch(start, task.Doc, f.worktree(), "carry on", "start over", fresh)
				if want := "crew sent session w1-session nothing, since it can't tell whether its process is still open: " + b.says; err == nil || err.Error() != want {
					t.Errorf("relaunch said %v, want %q", err, want)
				}
				f.sessionsLeftAlone(t)
			})
		}
	}
}

// A claude --bg that never returns is stopped at its limit, alone, so the
// daemon it may have started lives on. It may have started the session too, so
// relaunch starts no fresh one in its place: one launch in all.
func TestRelaunchStartsNoOtherSessionAfterALaunchThatNeverReturns(t *testing.T) {
	f := newTestCrew(t, "git")
	f.workers("done", false)
	task := f.task(t)
	f.resumable(t, task)
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	start, err := f.launchWorker(p, task.Model(), task.Effort())
	if err != nil {
		t.Fatal(err)
	}
	shorten(t, &launchLimit, 50*time.Millisecond)
	f.fakes.hang("claude", "--resume")

	said := watchTerminal(t)
	began := time.Now()
	_, err = f.relaunch(start, task.Doc, f.worktree(), "carry on", "start over", false)
	finishedNear(t, time.Since(began), launchLimit)
	out := said()
	t.Logf("relaunch said:\n%s%v", out, err)
	want := "claude --bg timed out after 50ms, so it may have started a session that crew couldn't record; look for it in 'claude agents' before starting another, and record it with 'crew set'"
	if !errors.As(err, new(unrecordedSession)) || err.Error() != want {
		t.Errorf("relaunch said %v, want %q", err, want)
	}
	if !strings.Contains(out, "crew: stopped 'claude --resume w1-session --bg") {
		t.Errorf("relaunch said\n%s\nwant it to name the launch it stopped", out)
	}
	launches := 0
	for _, cmd := range f.fakes.ran {
		if strings.Contains(cmd, " --bg ") {
			launches++
		}
	}
	if launches != 1 {
		t.Errorf("crew ran claude --bg %d times, want once: %q", launches, f.fakes.ran)
	}
	f.fakes.leftWhatTheyStarted(t)
}

// The calls to the background-session daemon, and a launch, are stopped alone:
// claude may start the daemon in the call's group, and it must outlive the
// call. A fresh session in place of an idle one makes each of them: it lists
// the sessions, stops the idle one, launches, and removes the one it replaced.
func TestTheDaemonsCallsAreStoppedAlone(t *testing.T) {
	for _, call := range [][]string{{"claude", "agents"}, {"claude", "stop"}, {"claude", "--name"}, {"claude", "rm"}} {
		t.Run(strings.Join(call, " "), func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.fakes.claude.Jobs = []fakeJob{{ID: "w1", State: "idle", SessionID: "w1-session", Open: true}}
			task := f.task(t)
			f.resumable(t, task)
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			start, err := f.launchWorker(p, task.Model(), task.Effort())
			if err != nil {
				t.Fatal(err)
			}
			shorten(t, &daemonLimit, 50*time.Millisecond)
			shorten(t, &launchLimit, 50*time.Millisecond)
			f.fakes.hang(call...)

			runInProcess(f.Crew, func(op *Crew) (launch, error) {
				return op.relaunch(start, task.Doc, f.worktree(), "carry on", "start over", true)
			})
			f.fakes.leftWhatTheyStarted(t)
		})
	}
}

// When claude agents fails once a fresh session has started, crew can't see the
// session, nor tell whether someone is using the job it replaces: it leaves
// that job in agent view, warning of both.
func TestAFreshSessionLeavesTheJobItReplacesWhileClaudeCantListTheSessions(t *testing.T) {
	f := newTestCrew(t, "git")
	f.workers("done", false)
	task := f.task(t)
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	start, err := f.launchWorker(p, task.Model(), task.Effort())
	if err != nil {
		t.Fatal(err)
	}
	f.fakes.claude.LaunchBreaksListing = true

	l, warnings, err := runInProcess(f.Crew, func(op *Crew) (launch, error) {
		return op.relaunch(start, task.Doc, f.worktree(), "carry on", "start over", true)
	})
	if err != nil {
		t.Fatal(err)
	}
	failing := brokenListings[0].says
	want := []string{
		"crew couldn't see job " + l.job + " while it waited for it to start: " + failing,
		"job " + l.job + " hasn't reported its session after 30s, so crew can't confirm it started or record its session; check 'claude agents', then record its session as worker_session in " + task.Path,
		"job w1, which job " + l.job + " replaces, stays in agent view, since crew can't tell whether someone is using it: " + failing,
	}
	if !slices.Equal(warnings, want) {
		t.Errorf("relaunch warned %q, want %q", warnings, want)
	}
	for _, cmd := range f.fakes.ran {
		if cmd == "claude stop w1" || cmd == "claude rm w1" {
			t.Errorf("crew ran %s", cmd)
		}
	}
}
