package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// costsDay is the local time at "YYYY-MM-DD HH:MM".
func costsDay(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.ParseInLocation(logTime, s, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// assistantLine is a transcript's line for one content block of an assistant
// message, in the shape Claude Code writes it in a session run by claude: the
// message's ID, model and usage, and the block. A million output tokens of
// Opus cost $20.
func assistantLine(id, model string, at time.Time, output int, block string) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"entrypoint":"cli","message":{"id":%q,"model":%q,"content":[%s],`+
		`"usage":{"input_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":%d}}}`+"\n",
		at.Format(time.RFC3339Nano), id, model, block, output)
}

// writeTranscript writes lines to path under dir, making its folders.
func writeTranscript(t *testing.T, dir, path string, lines ...string) {
	t.Helper()
	p := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Join(lines, "")), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Each message counts once, however many times and in however many sessions
// Claude Code wrote it, with its fullest usage, and only when it was sent in
// the range: from midnight on the first day to midnight after the last.
func TestCostsCountEachMessageInTheRangeOnce(t *testing.T) {
	dir := t.TempDir()
	from, to := costsDay(t, "2026-11-16 00:00"), costsDay(t, "2026-11-22 00:00")
	opus := "claude-opus-5-5"
	writeTranscript(t, dir, "-crew-lead/s1.jsonl",
		`{"type":"user","timestamp":"2026-11-18T10:00:00Z","message":{"role":"user","content":"Go."}}`+"\n",
		assistantLine("msg_1", opus, costsDay(t, "2026-11-18 10:00"), 400_000, `{"type":"thinking"}`),
		assistantLine("msg_1", opus, costsDay(t, "2026-11-18 10:00"), 1_000_000, `{"type":"text"}`),
		assistantLine("msg_2", "<synthetic>", costsDay(t, "2026-11-18 10:01"), 1_000_000, `{"type":"text"}`),
		assistantLine("msg_3", opus, from.Add(-time.Second), 1_000_000, `{"type":"text"}`),
		assistantLine("msg_4", opus, from, 1_000_000, `{"type":"text"}`),
		assistantLine("msg_5", opus, to.AddDate(0, 0, 1).Add(-time.Second), 1_000_000, `{"type":"text"}`),
		assistantLine("msg_6", opus, to.AddDate(0, 0, 1), 1_000_000, `{"type":"text"}`),
		`{"type":"assistant","message":{"id":"msg_7","usa`)
	// A resumed session starts with the messages it resumed, which may have
	// their counts zeroed.
	writeTranscript(t, dir, "-crew-lead/s2.jsonl",
		assistantLine("msg_1", opus, costsDay(t, "2026-11-18 10:00"), 0, `{"type":"text"}`))

	ts, err := scanTranscripts(dir, spendOwners{folders: map[string]owner{"-crew-lead": {step: stepLead}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(ts.charges) != 5 || ts.unread != 1 {
		t.Errorf("got %d charges and %d lines unread; want msg_1 and msg_3 to msg_6 charged, and the cut-off line unread", len(ts.charges), ts.unread)
	}
	r := costs(t, ts, nil, nil, from, to)
	if r.total != 60 || r.steps[stepLead] != 60 {
		t.Errorf("total = $%v, lead = $%v; want $60 for msg_1, msg_4 and msg_5", r.total, r.steps[stepLead])
	}
}

// Each message is priced at its model's rates, a cache write at its bucket's,
// and a model there's no rate for is reported with its tokens, not priced.
func TestCostsPriceEachMessageAtItsModelsRates(t *testing.T) {
	var short, long claudeUsage
	short.Input, short.Output, short.CacheRead, short.CacheWrite = 20_000, 1_000_000, 40_000, 40_000
	short.CacheWriteKept.OneHour = 20_000
	long.Input, long.Output, long.CacheRead, long.CacheWrite = 1_000_000, 1_000_000, 1_000_000, 2_000_000
	long.CacheWriteKept.OneHour = 1_000_000
	for _, c := range []struct {
		model string
		usage claudeUsage
		want  float64
	}{
		// input + output + cache read + 1.25 × input for a 5-minute write + 2 × input for a 1-hour one
		{"claude-opus-5-6", long, 4 + 20 + 0.2 + 5 + 8},
		{"claude-opus-5-5", long, 4 + 20 + 0.2 + 5 + 8},
		{"claude-opus-4-8", long, 5 + 25 + 0.5 + 6.25 + 10},
		{"claude-sonnet-5-6", long, 2 + 10 + 0.1 + 2.5 + 4},
		{"claude-sonnet-5-5", long, 2 + 10 + 0.1 + 2.5 + 4},
		{"claude-fable-5-2", long, 8 + 40 + 0.2 + 10 + 16},
		// Haiku charges more for a prompt over 100,000 tokens, and short's is that many.
		{"claude-haiku-5-5", short, 0.002 + 0.5 + 0.0004 + 0.0025 + 0.004},
		{"claude-haiku-5-5", long, 0.5 + 2.5 + 0.05 + 0.625 + 1},
	} {
		r, _ := rateOf(c.model, c.usage)
		if got := r.dollars(c.usage); fmt.Sprintf("%.5f", got) != fmt.Sprintf("%.5f", c.want) {
			t.Errorf("%s, %s: $%v; want $%v", c.model, c.usage, got, c.want)
		}
	}

	at := costsDay(t, "2026-11-18 10:00")
	var charges []charge
	for _, model := range []string{"claude-opus-5-5", "claude-haiku-5-5", "claude-mystery-1"} {
		charges = append(charges, (&message{model, at, long}).charge(owner{step: stepLead}))
	}
	r := costs(t, transcripts{charges: charges}, nil, nil, costsDay(t, "2026-11-16 00:00"), costsDay(t, "2026-11-22 00:00"))
	var out strings.Builder
	r.print(&out)
	for _, want := range []string{
		"Lead sessions    $42   100%",
		"Not priced, as there's no rate for it: claude-mystery-1, 5,000,000 tokens.",
		"  claude-haiku-5-5: 0.1, 0.5, 0.01\n  claude-haiku-5-5, for a prompt over 100,000 tokens: 0.5, 2.5, 0.05\n  claude-opus-5-5: 4, 20, 0.2\nA cache write",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report doesn't say %q:\n%s", want, out.String())
		}
	}
}

// An agent a session starts is charged with its session, except that a brief
// review is its own step, charged to the task whose file it was given, whoever
// ran it, and a lead's or goal lead's other agents are charged to a step for them
// and to no task.
func TestCostsChargeEachAgentToItsStep(t *testing.T) {
	dir := t.TempDir()
	at := costsDay(t, "2026-11-18 10:00")
	opus := "claude-opus-5-5"
	// Each message's output tokens say which agent it's from.
	subagent := func(folder, id, agentType, prompt string, output int) {
		path := folder + "/main/subagents/agent-" + id
		writeTranscript(t, dir, path+".meta.json", fmt.Sprintf(`{"agentType":%q}`, agentType))
		writeTranscript(t, dir, path+".jsonl",
			fmt.Sprintf(`{"type":"user","timestamp":"2026-11-18T10:00:00Z","message":{"role":"user","content":%q}}`+"\n", prompt),
			assistantLine(folder+"/"+id, opus, at, output, `{"type":"text"}`))
	}
	subagent("-work-p-001-a", "helper", "general-purpose", "Find the callers.", 10)
	subagent("-crew-lead", "brief", "brief-reviewer", "/home/u/crew/projects/p/tasks/001-a.md", 20)
	subagent("-crew-lead", "helper", "general-purpose", "Look at /home/u/crew/projects/p/tasks/001-a.md.", 21)
	subagent("-crew-lead", "unnamed-brief", "brief-reviewer", "Review the brief I pasted.", 22)
	subagent("-work-p-_goal-g", "brief", "brief-reviewer", "Review /home/v/crew/projects/p/tasks/002-b.md.", 30)
	subagent("-work-p-_goal-g", "helper", "Explore", "Look around.", 31)
	subagent("-home-u-Code-elsewhere", "reviewer", "reviewer", "Review it.", 40)

	ts, err := scanTranscripts(dir, spendOwners{folders: map[string]owner{
		"-work-p-001-a":   {stepWorktree, "p/001-a", "p"},
		"-crew-lead":      {step: stepLead},
		"-work-p-_goal-g": {step: stepGoalLead, project: "p"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[int]owner{}
	for _, c := range ts.charges {
		got[c.tokens] = c.owner
	}
	want := map[int]owner{
		10: {stepWorktree, "p/001-a", "p"},
		20: {stepBriefReview, "p/001-a", "p"},
		21: {step: stepLeadAgents},
		22: {step: stepBriefReview},
		30: {stepBriefReview, "p/002-b", "p"},
		31: {step: stepGoalLeadAgents, project: "p"},
		40: {step: stepOther},
	}
	if !maps.Equal(got, want) {
		t.Errorf("the messages, by their output tokens, are charged to %+v; want %+v", got, want)
	}
}

// The transcripts are complete from when the oldest session Claude Code
// deletes by age was last written: it deletes a session once its transcript
// has gone unwritten for a while, so any session that's gone was last written
// before then. A session still running may hold older messages, and its
// subagents' transcripts go with it, however old. Claude Code keeps an empty
// transcript, and a session started or last continued in Claude Desktop, at
// any age.
func TestCostsAreCompleteFromTheOldestSessionsLastWrite(t *testing.T) {
	dir := t.TempDir()
	opus := "claude-opus-5-5"
	text := `{"type":"text"}`
	writeTranscript(t, dir, "-crew-lead/empty.jsonl")
	writeTranscript(t, dir, "-crew-lead/oldest.jsonl", assistantLine("msg_1", opus, costsDay(t, "2026-10-22 09:00"), 1, text))
	writeTranscript(t, dir, "-crew-lead/running.jsonl", assistantLine("msg_2", opus, costsDay(t, "2026-10-20 09:00"), 1, text))
	writeTranscript(t, dir, "-crew-lead/running/subagents/agent-a.jsonl", assistantLine("msg_3", opus, costsDay(t, "2026-10-01 09:00"), 1, text))
	writeTranscript(t, dir, "-crew-lead/desktop.jsonl",
		assistantLine("msg_4", opus, costsDay(t, "2026-09-30 09:00"), 1, text),
		strings.Replace(assistantLine("msg_5", opus, costsDay(t, "2026-10-01 09:00"), 1, text), `"cli"`, `"claude-desktop"`, 1))
	desktopPrompt := `{"type":"user","timestamp":"2026-10-01T09:00:00Z","entrypoint":"claude-desktop","message":{"role":"user","content":"Go on."}}` + "\n"
	writeTranscript(t, dir, "-crew-lead/started-in-desktop.jsonl", desktopPrompt,
		assistantLine("msg_6", opus, costsDay(t, "2026-10-01 10:00"), 1, text))
	writeTranscript(t, dir, "-crew-lead/continued-in-desktop.jsonl",
		assistantLine("msg_7", opus, costsDay(t, "2026-09-30 10:00"), 1, text), desktopPrompt)
	for path, at := range map[string]string{
		"empty.jsonl":                     "2026-09-18 09:00",
		"oldest.jsonl":                    "2026-10-22 17:00",
		"running.jsonl":                   "2026-11-23 09:00",
		"running/subagents/agent-a.jsonl": "2026-10-01 09:00",
		"desktop.jsonl":                   "2026-10-01 09:00",
		"started-in-desktop.jsonl":        "2026-10-01 10:00",
		"continued-in-desktop.jsonl":      "2026-10-01 09:00",
	} {
		if err := os.Chtimes(filepath.Join(dir, "-crew-lead", path), time.Time{}, costsDay(t, at)); err != nil {
			t.Fatal(err)
		}
	}
	ts, err := scanTranscripts(dir, spendOwners{folders: map[string]owner{"-crew-lead": {step: stepLead}}})
	if err != nil {
		t.Fatal(err)
	}
	if want := costsDay(t, "2026-10-22 17:00"); !ts.completeFrom.Equal(want) {
		t.Errorf("complete from %v; want %v, when oldest.jsonl was last written", ts.completeFrom, want)
	}

	// With no session to date them by, the transcripts are complete only from
	// when they were read.
	began := time.Now()
	if err := os.Remove(filepath.Join(dir, "-crew-lead", "oldest.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "-crew-lead", "running.jsonl")); err != nil {
		t.Fatal(err)
	}
	if ts, err = scanTranscripts(dir, spendOwners{folders: map[string]owner{"-crew-lead": {step: stepLead}}}); err != nil {
		t.Fatal(err)
	}
	if ts.completeFrom.Before(began) {
		t.Errorf("complete from %v, with no session to date them by; want no earlier than when they were read, %v", ts.completeFrom, began)
	}
}

// A range that starts before the transcripts are complete says from when they
// are, so a short total isn't taken for a cheap week; one that starts after
// doesn't.
func TestCostsSayFromWhenTheTranscriptsAreComplete(t *testing.T) {
	ts := transcripts{completeFrom: costsDay(t, "2026-11-10 09:00")}
	for _, c := range []struct {
		from string
		want bool
	}{{"2026-11-09", true}, {"2026-11-11", false}} {
		var out strings.Builder
		costs(t, ts, nil, nil, costsDay(t, c.from+" 00:00"), costsDay(t, "2026-11-15 00:00")).print(&out)
		const note = "This machine's transcripts are complete only from 2026-11-10 09:00: older sessions may have been deleted.\n"
		if got := strings.Contains(out.String(), note); got != c.want {
			t.Errorf("from %s: report says the transcripts are incomplete = %v; want %v:\n%s", c.from, got, c.want, out.String())
		}
	}
}

// finishedTask is a task that was created and merged at the local times given,
// as "YYYY-MM-DD HH:MM", with the records a task on the machine has of it.
func finishedTask(t *testing.T, id, created, merged string) Task {
	t.Helper()
	task := taskFile(t, id, "---\nstatus: merged\ncreated: "+costsDay(t, created).Format(time.RFC3339)+"\n---\n## Log\n")
	ranOnTheMachine(t, task, costsDay(t, created), costsDay(t, merged))
	return task
}

// ranOnTheMachine gives a task the records the machine leaves of one that was
// created and merged at those times: the lead's draft and ready, its dispatch
// to its first step, its calls, the merge crew sync saw, and the driver's last
// move.
func ranOnTheMachine(t *testing.T, task Task, created, merged time.Time, calls ...machineCall) {
	t.Helper()
	c := testCrew{}
	recordStatus(t, task, Draft, created)
	recordStatus(t, task, Ready, created)
	c.movedAt(t, task, created, "dispatch", worker.Implementing{})
	ran(t, task, calls...)
	recordStatus(t, task, Merged, merged)
	c.movedAt(t, task, merged.Add(10*time.Second), "Merged", worker.Delivered{})
}

// machineCall is a call one of a task's steps made, which took ten minutes.
type machineCall struct {
	began   string
	step    worker.Step
	session string
	dollars map[string]float64 // what it spent, by model
	result  any                // what it returned
}

// called is a call that returned nothing worth a look.
func called(began string, step worker.Step, session string, dollars map[string]float64) machineCall {
	return machineCall{began: began, step: step, session: session, dollars: dollars, result: struct{}{}}
}

// returning is the call, having returned that result.
func (c machineCall) returning(result any) machineCall {
	c.result = map[string]any{"result": result}
	return c
}

// ran records that the task's steps made the calls, as the driver does.
func ran(t *testing.T, task Task, calls ...machineCall) {
	t.Helper()
	for _, c := range calls {
		began := costsDay(t, c.began)
		stepped := add(t, task, Record{At: began, Payload: &Stepped{Step: c.step.Name(), Move: "dispatch"}})
		called := add(t, task, Record{At: began, Payload: &Called{Step: stepped.ID, Session: c.session, Host: "here"}})
		usage := agent.Usage{Models: map[string]agent.Spend{}}
		for model, dollars := range c.dollars {
			usage.Models[model] = agent.Spend{Output: int(dollars * 50_000), Dollars: dollars}
		}
		result, err := json.Marshal(c.result)
		if err != nil {
			t.Fatal(err)
		}
		add(t, task, Record{At: began.Add(10 * time.Minute),
			Payload: &CallEnded{Call: called.ID, Outcome: callReturned, Usage: usage, Exited: true, Result: result}})
	}
}

// A driven spike finished when it reported. Neither its dismissal nor an abandon
// taken back moves that, or the finish of one that was done before a driver took
// it on.
func TestADrivenSpikeFinishedWhenItReported(t *testing.T) {
	trying := movedAt(t, "09:00", "dispatch", worker.Trying{})
	done := timed(t, "09:30", "crew hand-over", &StatusChanged{To: Done})
	reports := movedAt(t, "10:00", "Concluded", worker.WithReader{Reader: "user"})
	abandoned := timed(t, "10:30", "crew set", &StatusChanged{To: Abandoned})
	takenBack := timed(t, "10:40", "crew set", &StatusChanged{To: Reported})
	dismissed := movedAt(t, "11:00", moveDismissed, worker.Delivered{})
	for name, c := range map[string]struct {
		records []Record
		want    string
	}{
		"still at work":                      {[]Record{trying}, ""},
		"its report waits":                   {[]Record{trying, reports}, "10:00"},
		"dismissed":                          {[]Record{trying, reports, dismissed}, "10:00"},
		"an abandon taken back":              {[]Record{trying, reports, abandoned, takenBack}, "10:00"},
		"done before, its report waits":      {[]Record{done, reports}, "09:30"},
		"done before, and dismissed":         {[]Record{done, reports, dismissed}, "09:30"},
		"done before, an abandon taken back": {[]Record{done, reports, abandoned, takenBack, dismissed}, "09:30"},
	} {
		task := learnTask(t, "---\nkind: spike\nstatus: done\n---\n## Log\n")
		if err := task.AddRecords(c.records...); err != nil {
			t.Fatal(err)
		}
		if finish, err := finishOf(task); err != nil || finish.ID != c.want {
			t.Errorf("%s: it finished at %q (%v), want %q", name, finish.ID, err, c.want)
		}
	}
}

// costs is the report costsIn gives, failing the test if it can't read a
// task's status history.
func costs(t *testing.T, ts transcripts, tasks map[string]Task, elsewhere []tenure, from, to time.Time) costReport {
	t.Helper()
	r, err := costsIn(ts, tasks, elsewhere, "", from, to)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// dollarsLine is an assistant line from a session run by claude whose message
// cost the dollars given at Opus's rates.
func dollarsLine(id string, at time.Time, dollars float64, block string) string {
	return assistantLine(id, "claude-opus-5-5", at, int(dollars*50_000), block)
}

// A step costs what its calls' records hold, whatever the transcripts of those
// calls and their agents add up to. All else in the transcripts counts too: a
// session a person ran in a task's folder, or went on with after its call, and the
// old sessions of tasks crew dispatched before it ran tasks in steps, which no
// step's row counts, even for one that has made calls since. A median counts all a
// task spent, before the range too, over the tasks that merged in the range and
// ran the step.
func TestCostsReportWhatEachStepsCallsSpent(t *testing.T) {
	f := newTestCrew(t, "git")
	const opus, sonnet = "claude-opus-5-5", "claude-sonnet-5-5"
	at := func(s string) time.Time { return costsDay(t, s) }
	text := `{"type":"text"}`
	if err := writeLedgerFormat(f.path("projects", "p")); err != nil {
		t.Fatal(err)
	}
	// task is a task of p's, with its folder of transcripts.
	task := func(id string, status Status) (Task, string) {
		writeFile(t, f.Crew, fmt.Sprintf("---\nstatus: %s\ncreated: %s\n---\n## Log\n", status, at("2026-11-10 08:00").Format(time.RFC3339)),
			"projects", "p", "tasks", id+".md")
		return Task{Doc{Path: f.path("projects", "p", "tasks", id+".md")}}, transcriptFolder(filepath.Join(f.work, "p", id))
	}
	spend := func(path, id, sent string, dollars float64) {
		writeTranscript(t, claudeTranscripts(), path, dollarsLine(id, at(sent), dollars, text))
	}
	brief := func(folder, task string, dollars float64) {
		path := folder + "/s/subagents/agent-" + task
		writeTranscript(t, claudeTranscripts(), path+".meta.json", `{"agentType":"brief-reviewer"}`)
		writeTranscript(t, claudeTranscripts(), path+".jsonl",
			fmt.Sprintf(`{"type":"user","message":{"role":"user","content":"/home/u/crew/projects/p/tasks/%s.md"}}`+"\n", task),
			dollarsLine(task, at("2026-11-10 09:00"), dollars, text))
	}
	writeFile(t, f.Crew, "---\nstatus: working\n---\n", "projects", "p", "goals", "001-g.md")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	lead, goalLead := transcriptFolder(f.path("lead")), transcriptFolder(goalCheckout(p, f.goals("p")[0]))
	spend(lead+"/s.jsonl", "lead", "2026-11-18 09:00", 5)

	// Its worker's session was resumed twice, the last time with an agent on Sonnet,
	// and the transcripts of its calls are here too. The second call reported no
	// spend, so the third's record holds what both spent.
	a, folder := task("001-a", Merged)
	brief(lead, "001-a", 1)
	ranOnTheMachine(t, a, at("2026-11-10 08:00"), at("2026-11-18 12:00"),
		called("2026-11-12 09:00", worker.Implementing{}, "w", map[string]float64{opus: 20}),
		called("2026-11-17 09:00", worker.Observing{}, "o", map[string]float64{sonnet: 3}),
		called("2026-11-17 09:30", worker.Exhaling{}, "w", nil),
		called("2026-11-17 10:00", worker.AddressingObserver{}, "w", map[string]float64{opus: 20, sonnet: 2}))
	writeTranscript(t, claudeTranscripts(), folder+"/w.jsonl",
		dollarsLine("a1", at("2026-11-12 09:05"), 20, text),
		dollarsLine("a0", at("2026-11-17 09:35"), 5, text),
		dollarsLine("a2", at("2026-11-17 10:05"), 15, text),
		dollarsLine("a3", at("2026-11-18 13:00"), 1, text)) // a person went on with it
	spend(folder+"/w/subagents/agent-a.jsonl", "a4", "2026-11-17 10:06", 2)
	spend(folder+"/o.jsonl", "a5", "2026-11-17 09:05", 3)
	spend(folder+"/person.jsonl", "a6", "2026-11-18 10:00", 4)

	// This one's transcripts are on another machine.
	b, _ := task("002-b", Merged)
	brief(goalLead, "002-b", 2)
	ranOnTheMachine(t, b, at("2026-11-10 08:00"), at("2026-11-22 23:59"),
		called("2026-11-20 09:00", worker.Implementing{}, "b", map[string]float64{opus: 60}))

	// Tasks that finished outside the range, or haven't, count in the totals only.
	before, _ := task("003-before", Merged)
	ranOnTheMachine(t, before, at("2026-11-10 08:00"), at("2026-11-15 23:59"),
		called("2026-11-15 09:00", worker.Implementing{}, "before", map[string]float64{opus: 100}))
	after, _ := task("004-after", Merged)
	ranOnTheMachine(t, after, at("2026-11-10 08:00"), at("2026-11-23 00:00"),
		called("2026-11-20 09:00", worker.Implementing{}, "after", map[string]float64{opus: 100}))
	open, _ := task("005-open", Working)
	ran(t, open, called("2026-11-20 09:00", worker.Implementing{}, "open", map[string]float64{opus: 100}))

	// One merged before crew ran tasks in steps, and crew migrate put the other on
	// one, where it has made a call since.
	old, folder := task("006-old", Merged)
	recordStatus(t, old, Working, at("2026-11-10 08:00"))
	recordStatus(t, old, Merged, at("2026-11-17 12:00"))
	spend(folder+"/old.jsonl", "old", "2026-11-16 09:00", 30)
	migrated, folder := task("007-migrated", Merged)
	recordStatus(t, migrated, PROpen, at("2026-11-10 08:00"))
	f.movedAt(t, migrated, at("2026-11-17 08:00"), moveMigrated, worker.WithUser{})
	ran(t, migrated, called("2026-11-18 09:00", worker.Answering{}, "new", map[string]float64{opus: 10}))
	recordStatus(t, migrated, Merged, at("2026-11-19 12:00"))
	writeTranscript(t, claudeTranscripts(), folder+"/old.jsonl", dollarsLine("migrated", at("2026-11-16 09:00"), 15, text))
	spend(folder+"/new.jsonl", "answering", "2026-11-18 09:05", 10)

	writtenBeforeTheTasks(t, claudeTranscripts())
	got := crewPrints(t, f.Crew, "costs", "--from", "2026-11-16", "--to", "2026-11-22")
	want := `Spend from 2026-11-16 to 2026-11-22, at API rates:

                                                   median
  step                      total  share  tasks  per task
  Brief review              $0.00     0%      2     $1.50
  Implementing               $260    74%      2       $40
  Observing                 $3.00   0.9%      1     $3.00
  Addressing observer         $22   6.3%      1       $22
  Other worktree sessions   $5.00   1.4%      1     $5.00
  Tasks begun before steps    $55    16%

  Lead sessions             $5.00   1.4%

  All                        $350   100%      2       $57

A step's cost is what its calls' records hold, in Claude Code's own dollars, from every machine that ran the crew. It counts on the day the call ended.
A call with no spend on record, and every other row, is priced from this machine's transcripts at the rates below.
Tasks begun before steps is all that was spent in the worktrees of 2 tasks crew dispatched before it recorded each call's step. No step's row counts it.

A step's median is over the tasks that merged or were done in the range and ran that step. It counts all a task spent, before the range too.
It counts only tasks this machine's transcripts hold whole: those begun since 2026-11-01 09:00, from when they're complete, and not under way while another machine ran the crew. Left out: 2 begun before crew recorded its steps.

Anthropic's API rates`
	if !strings.HasPrefix(got, want) {
		t.Errorf("report:\n%s\nwant it to start:\n%s", got, want)
	}
}

// A session's spend counts once, per model, though the agent reports the
// session's totals and a call stopped partway is in none of them: that one's is
// read from its transcript. Every call's transcript is here, and holds $1.
func TestCostsCountAResumedSessionOnce(t *testing.T) {
	nothingLeftRunning(t)
	const opus, sonnet = "claude-opus-5-5", "claude-sonnet-5-5"
	looked := func(result string) agenttest.Outcome { return agenttest.ReturnsAfterSubagent(sonnet, "looked", result) }
	for name, c := range map[string]struct {
		step     worker.Step
		outcomes []agenttest.Outcome
		returned []string // what each call that exited of its own accord returned, by turn
		stopped  float64  // the dollars of the call that didn't, in its transcript
	}{
		"a worker's, its second call stopped partway": {worker.AddressingObserver{},
			[]agenttest.Outcome{looked(foundOne), agenttest.Exits(), agenttest.Returns(asks)}, []string{foundOne, "", asks}, 1},
		"a worker's, its second call killed once it returned": {worker.AddressingObserver{},
			[]agenttest.Outcome{looked(foundOne), agenttest.ReturnsThenDies(foundNone), agenttest.Returns(asks)}, []string{foundOne, "", asks}, 1},
		"a side session's, its first call refused": {worker.SecurityReviewing{},
			[]agenttest.Outcome{looked(foundAndAsks), agenttest.Returns(asks)}, []string{foundAndAsks, asks}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, c.step, "risk: high", "model: "+opus)
			a := watched(t, c.outcomes...)
			for range c.outcomes {
				if f.driveWith(task, a) == nil { // the task waits on its question
					break
				}
			}
			if len(a.started) != len(c.outcomes) {
				t.Fatalf("%d calls ran, want %d", len(a.started), len(c.outcomes))
			}
			aMinuteApart(t, task)

			want := map[string]float64{opus: c.stopped, sonnet: agenttest.Spent(0, len("looked")).Dollars}
			for i, result := range c.returned {
				if result != "" {
					want[opus] += agenttest.Spent(len(a.started[i].Prompt), len(result)).Dollars
				}
			}
			records, err := task.Records()
			if err != nil {
				t.Fatal(err)
			}
			var lines []string
			for i, call := range stepCalls(records) {
				lines = append(lines, dollarsLine(fmt.Sprint("m", i), call.began.Add(time.Second), 1, `{"type":"text"}`))
			}
			folder := transcriptFolder(f.worktree())
			writeTranscript(t, claudeTranscripts(), folder+"/"+a.started[0].Session+".jsonl", lines...)

			owners, err := f.spendOwners()
			if err != nil {
				t.Fatal(err)
			}
			ts, err := scanTranscripts(claudeTranscripts(), owners)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]float64{}
			for _, charge := range ts.charges {
				if charge.step != stepRow(c.step.Name()) {
					t.Errorf("$%f is charged to %s", charge.dollars, charge.step)
				}
				got[charge.model] += charge.dollars
			}
			if !maps.EqualFunc(got, want, func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }) {
				t.Errorf("the session cost %v, want %v", got, want)
			}
		})
	}
}

// aMinuteApart moves the task's records a minute apart, in their order, as if
// its calls had taken a while.
func aMinuteApart(t *testing.T, task Task) {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	begun := time.Now().Add(-time.Hour).Truncate(time.Second)
	for i := range records {
		records[i].At = begun.Add(time.Duration(i) * time.Minute)
	}
	if err := os.Remove(task.RecordsPath()); err != nil {
		t.Fatal(err)
	}
	if err := task.AddRecords(records...); err != nil {
		t.Fatal(err)
	}
}

// A task whose spend this machine's transcripts may not hold whole is left out
// of every median, and counted. Claude Code deletes a session once it has gone
// unwritten for a while, so the transcripts are complete from when the oldest
// session it would delete was last written, and a task begun before then may
// have lost sessions. An agent's transcript goes with its session, and Claude
// Code keeps an empty transcript, and a session started or last continued in
// Claude Desktop, at any age, so none of those may date the transcripts
// earlier: each case here would let the early task in if it did.
func TestCostsLeaveOutTasksBegunBeforeTheTranscriptsAreComplete(t *testing.T) {
	text := `{"type":"text"}`
	desktopPrompt := `{"type":"user","entrypoint":"claude-desktop","message":{"role":"user","content":"Go on."}}` + "\n"
	for _, c := range []struct {
		name  string
		older map[string][]string // transcripts last written 2026-11-05, by path
	}{
		{"its earlier sessions were deleted by age", nil},
		{"an agent's transcript is older than its session", map[string][]string{
			"-crew-lead/oldest/subagents/agent-a.jsonl": {dollarsLine("agent", costsDay(t, "2026-11-05 09:00"), 1, text)},
		}},
		{"a session started in Claude Desktop", map[string][]string{
			"-crew-lead/desktop.jsonl": {desktopPrompt, dollarsLine("desktop", costsDay(t, "2026-11-05 09:00"), 1, text)},
		}},
		{"a session last continued in Claude Desktop", map[string][]string{
			"-crew-lead/desktop.jsonl": {dollarsLine("desktop", costsDay(t, "2026-11-05 09:00"), 1, text), desktopPrompt},
		}},
		{"an empty transcript", map[string][]string{"-crew-lead/empty.jsonl": nil}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			written := map[string]string{
				"-crew-lead/oldest.jsonl": "2026-11-10 09:00",
				"-work-p-whole/s.jsonl":   "2026-11-18 09:00",
				"-work-p-early/s.jsonl":   "2026-11-18 09:00",
			}
			writeTranscript(t, dir, "-crew-lead/oldest.jsonl", dollarsLine("lead", costsDay(t, "2026-11-10 09:00"), 1, text))
			writeTranscript(t, dir, "-work-p-whole/s.jsonl", dollarsLine("whole", costsDay(t, "2026-11-18 09:00"), 10, text))
			writeTranscript(t, dir, "-work-p-early/s.jsonl", dollarsLine("early", costsDay(t, "2026-11-18 09:00"), 30, text))
			for path, lines := range c.older {
				writeTranscript(t, dir, path, lines...)
				written[path] = "2026-11-05 09:00"
			}
			for path, at := range written {
				if err := os.Chtimes(filepath.Join(dir, path), time.Time{}, costsDay(t, at)); err != nil {
					t.Fatal(err)
				}
			}
			ts, err := scanTranscripts(dir, spendOwners{folders: map[string]owner{
				"-crew-lead":    {step: stepLead},
				"-work-p-whole": {stepWorktree, "p/whole", "p"},
				"-work-p-early": {stepWorktree, "p/early", "p"},
			}})
			if err != nil {
				t.Fatal(err)
			}
			tasks := map[string]Task{
				"p/whole": finishedTask(t, "whole", "2026-11-10 09:00", "2026-11-18 12:00"),
				"p/early": finishedTask(t, "early", "2026-11-09 12:00", "2026-11-18 12:00"),
			}
			var out strings.Builder
			costs(t, ts, tasks, nil, costsDay(t, "2026-11-16 00:00"), costsDay(t, "2026-11-22 00:00")).print(&out)
			for _, want := range []string{
				"  All                        $40   100%      1       $10\n",
				"those begun since 2026-11-10 09:00, from when they're complete, and not under way while another machine ran the crew. Left out: 1 begun before then.\n",
			} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("report doesn't say %q:\n%s", want, out.String())
				}
			}
		})
	}
}

// Another machine's sessions stay on it, so a task under way while another
// machine ran the crew is left out of every median, and the report names the
// machine. One whose time doesn't touch another machine's stays in.
func TestCostsLeaveOutTasksUnderWayWhileAnotherMachineRanTheCrew(t *testing.T) {
	at := func(s string) time.Time { return costsDay(t, s) }
	spent := func(task string, dollars float64) charge {
		return (&message{"claude-opus-5-5", at("2026-11-18 09:00"), claudeUsage{Output: int(dollars * 50_000)}}).charge(owner{stepWorktree, task, "p"})
	}
	tasks := map[string]Task{
		"p/whole":      finishedTask(t, "whole", "2026-11-13 10:00", "2026-11-18 12:00"),
		"p/moved":      finishedTask(t, "moved", "2026-11-10 10:00", "2026-11-18 12:00"),
		"p/also-moved": finishedTask(t, "also-moved", "2026-11-10 08:00", "2026-11-19 12:00"),
		"p/desk":       finishedTask(t, "desk", "2026-11-13 08:00", "2026-11-20 12:00"),
	}
	ts := transcripts{completeFrom: at("2026-11-01 09:00"), charges: []charge{
		spent("p/whole", 10), spent("p/moved", 30), spent("p/also-moved", 30), spent("p/desk", 30),
	}}
	elsewhere := []tenure{
		{"laptop", at("2026-11-10 09:30"), at("2026-11-10 12:00")},
		{"desk", at("2026-11-12 09:00"), at("2026-11-13 09:00")},
		{holder: "laptop", from: at("2026-11-25 09:00")},
	}
	var out strings.Builder
	costs(t, ts, tasks, elsewhere, at("2026-11-16 00:00"), at("2026-11-22 00:00")).print(&out)
	for _, want := range []string{
		"  All                       $100   100%      1       $10\n",
		"Left out: 3 under way while desk or laptop ran the crew.\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report doesn't say %q:\n%s", want, out.String())
		}
	}
}

// A task with a message at a model there's no rate for has a cost nobody
// knows, and one with no spend on record or in the transcripts ran somewhere
// else, so each is left out of every median, and counted.
func TestCostsLeaveOutTasksWhoseCostIsUnknown(t *testing.T) {
	at := func(s string) time.Time { return costsDay(t, s) }
	spent := func(task, model string) charge {
		return (&message{model, at("2026-11-18 09:00"), claudeUsage{Output: 500_000}}).charge(owner{stepWorktree, task, "p"})
	}
	tasks := map[string]Task{
		"p/rated":   finishedTask(t, "rated", "2026-11-13 10:00", "2026-11-18 12:00"),
		"p/unrated": finishedTask(t, "unrated", "2026-11-13 10:00", "2026-11-18 12:00"),
		"p/unspent": finishedTask(t, "unspent", "2026-11-13 10:00", "2026-11-18 12:00"),
	}
	ts := transcripts{completeFrom: at("2026-11-01 09:00"), charges: []charge{
		spent("p/rated", "claude-opus-5-5"), spent("p/unrated", "claude-opus-5-5"), spent("p/unrated", "claude-mystery-1"),
	}}
	var out strings.Builder
	costs(t, ts, tasks, nil, at("2026-11-16 00:00"), at("2026-11-22 00:00")).print(&out)
	for _, want := range []string{
		"  All                        $20   100%      1       $10\n",
		"Left out: 1 with a message there's no rate for and 1 with no spend on record or in this machine's transcripts.\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report doesn't say %q:\n%s", want, out.String())
		}
	}
}

// Before crew migrate, costs can't tell when a merged task finished, so it
// refuses rather than leave the task out unsaid.
func TestCostsRefuseBeforeCrewMigrate(t *testing.T) {
	task := taskFile(t, "a", "---\nstatus: merged\n---\n## Log\n")
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	_, err := costsIn(transcripts{}, map[string]Task{"p/a": task}, nil, "", costsDay(t, "2026-11-16 00:00"), costsDay(t, "2026-11-22 00:00"))
	if want := "p/a: p's ledger isn't migrated to this crew's records yet: run crew migrate"; err == nil || err.Error() != want {
		t.Errorf("costs before crew migrate = %v, want %q", err, want)
	}
}

// The expected folders come from the encoder in Claude Code 2.1.328 itself.
func TestTranscriptFolderCutsAndHashesWhatPassesTwoHundredCharacters(t *testing.T) {
	at200 := "/" + strings.Repeat("a/", 99) + "b"
	at201 := "/" + strings.Repeat("a/", 100)
	withUTF16Pairs := "/" + strings.Repeat("ab/", 70) + "é😀"
	for _, tc := range []struct{ name, dir, want string }{
		{"short", "/home/isaac/crew.x", "-home-isaac-crew-x"},
		{"200 characters", at200, strings.NewReplacer("/", "-").Replace(at200)},
		{"201 characters", at201, strings.NewReplacer("/", "-").Replace(at201)[:200] + "-f6id5z"},
		{"astral characters count as two", withUTF16Pairs, strings.NewReplacer("/", "-").Replace(withUTF16Pairs[:len(withUTF16Pairs)-len("é😀")])[:200] + "-1lfpmr"},
	} {
		if got := transcriptFolder(tc.dir); got != tc.want {
			t.Errorf("%s: transcriptFolder = %q; want %q", tc.name, got, tc.want)
		}
	}
}

// costsFixture is two projects, p and q, each with a task that merged on
// 2026-11-18, and the sessions that spent $1 to $30 on them, at Opus's rates:
//
//	p's worker $10, and a brief review of p's task from the lead for all projects $1
//	q's worker $30, and a brief review of q's task from p's lead $2
//	p's lead (named lead-p, then renamed) $5, and its general-purpose agent $3
//	the lead for all projects $7, an untitled lead session $4, a session outside crew $11
//
// It returns the crew home, with the range the spend is in as arguments to
// crew costs.
func costsFixture(t *testing.T) (testCrew, []string) {
	t.Helper()
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "REPO="+f.repo+"\nWORK_ROOT="+f.work+"\nDEFAULT_BRANCH=main\nWORKTREE_TOOL=git\n", "projects", "q", "project.env")
	at := func(s string) time.Time { return costsDay(t, s) }
	sent := at("2026-11-18 09:00")
	text := `{"type":"text"}`
	transcripts := claudeTranscripts()
	for project, task := range map[string]string{"p": "001-a", "q": "001-b"} {
		if err := writeLedgerFormat(f.path("projects", project)); err != nil {
			t.Fatal(err)
		}
		writeFile(t, f.Crew, "---\nstatus: merged\ncreated: "+at("2026-11-10 08:00").Format(time.RFC3339)+"\n---\n## Log\n",
			"projects", project, "tasks", task+".md")
		ranOnTheMachine(t, Task{Doc{Path: f.path("projects", project, "tasks", task+".md")}}, at("2026-11-10 08:00"), at("2026-11-18 12:00"))
	}
	workers := map[string]float64{"p": 10, "q": 30}
	for project, task := range map[string]string{"p": "001-a", "q": "001-b"} {
		writeTranscript(t, transcripts, transcriptFolder(filepath.Join(f.work, project, task))+"/s.jsonl",
			dollarsLine("worker-"+project, sent, workers[project], text))
	}
	lead := transcriptFolder(f.path("lead"))
	title := func(name string) string { return `{"type":"custom-title","customTitle":"` + name + `"}` + "\n" }
	writeTranscript(t, transcripts, lead+"/p-lead.jsonl", title("lead-p"), title("renamed"), dollarsLine("p-lead", sent, 5, text))
	writeTranscript(t, transcripts, lead+"/all-leads.jsonl", title("lead"), dollarsLine("all-leads", sent, 7, text))
	writeTranscript(t, transcripts, lead+"/untitled.jsonl", dollarsLine("untitled", sent, 4, text))
	subagent := func(session, id, agentType, prompt string, dollars float64) {
		path := lead + "/" + session + "/subagents/agent-" + id
		writeTranscript(t, transcripts, path+".meta.json", fmt.Sprintf(`{"agentType":%q}`, agentType))
		writeTranscript(t, transcripts, path+".jsonl",
			fmt.Sprintf(`{"type":"user","message":{"role":"user","content":%q}}`+"\n", prompt),
			dollarsLine(id, sent, dollars, text))
	}
	subagent("p-lead", "helper", "general-purpose", "Find it.", 3)
	subagent("all-leads", "brief-p", "brief-reviewer", "/home/u/crew/projects/p/tasks/001-a.md", 1)
	subagent("p-lead", "brief-q", "brief-reviewer", "/home/u/crew/projects/q/tasks/001-b.md", 2)
	writeTranscript(t, transcripts, "-home-u-elsewhere/s.jsonl", dollarsLine("elsewhere", sent, 11, text))
	writtenBeforeTheTasks(t, transcripts)
	return f, []string{"--from", "2026-11-16", "--to", "2026-11-22"}
}

// writtenBeforeTheTasks has every session under dir last written before the
// fixtures' tasks began, so the transcripts hold all of them.
func writtenBeforeTheTasks(t *testing.T, dir string) {
	t.Helper()
	at := costsDay(t, "2026-11-01 09:00")
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			os.Chtimes(path, at, at)
		}
		return nil
	})
}

// crew costs --project P reports P's spend alone and says how much it left out
// as no project's. The rules that decide whose spend each message is are tested
// where they're kept: spendOwners, scanTranscripts and costsIn.
func TestCostsForAProjectReportsItsSpendAndWhatItLeftOut(t *testing.T) {
	c, dates := costsFixture(t)
	got := crewPrints(t, c.Crew, append([]string{"costs", "--project", "p"}, dates...)...)
	for _, want := range []string{
		"Only project p's:",
		`All +\$19 +100% +1 +\$11\n`,
		`Left out, as it's no one project's: \$22,`,
	} {
		if !regexp.MustCompile(want).MatchString(got) {
			t.Errorf("report:\n%s\nwant it to match %s", got, want)
		}
	}
}

// The folders of a project's gardener, goal leads and tasks are
// owned by it, and the lead's folder by no project: a lead's sessions belong to
// a project by their names.
func TestTranscriptFoldersBelongToTheirProject(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	writeFile(t, f.Crew, "---\nstatus: working\n---\n", "projects", "p", "goals", "001-g.md")
	owners, err := f.spendOwners()
	if err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]owner{
		transcriptFolder(filepath.Join(f.work, "p", "_gardener")):   {step: stepGardener, project: "p"},
		transcriptFolder(filepath.Join(f.work, "p", "_goal-001-g")): {step: stepGoalLead, project: "p"},
		transcriptFolder(filepath.Join(f.work, "p", testTask)):      {stepUnrecorded, "p/" + testTask, "p"},
		transcriptFolder(f.path("lead")):                            {step: stepLead},
	} {
		if got := owners.folders[folder]; got != want {
			t.Errorf("%s is owned by %+v; want %+v", folder, got, want)
		}
	}
}

// A lead's session belongs to the project in its first name, "lead-<project>",
// and its agents with it. A lead for every project, a session with no name and
// one outside crew belong to none. A brief review belongs to its task's
// project, wherever it ran, and to its session's when its prompt names no task.
func TestCostsChargeALeadsSpendToTheProjectInItsName(t *testing.T) {
	dir := t.TempDir()
	at := costsDay(t, "2026-11-18 10:00")
	text := `{"type":"text"}`
	title := func(name string) string { return `{"type":"custom-title","customTitle":"` + name + `"}` + "\n" }
	// Each message's output tokens say which session it's from.
	writeTranscript(t, dir, "-crew-lead/p.jsonl", title("lead-p"), title("renamed"), assistantLine("m1", "claude-opus-5-5", at, 1, text))
	writeTranscript(t, dir, "-crew-lead/all.jsonl", title("lead"), assistantLine("m2", "claude-opus-5-5", at, 2, text))
	writeTranscript(t, dir, "-crew-lead/untitled.jsonl", assistantLine("m3", "claude-opus-5-5", at, 3, text))
	subagent := func(id, agentType, prompt string, output int) {
		path := "-crew-lead/p/subagents/agent-" + id
		writeTranscript(t, dir, path+".meta.json", fmt.Sprintf(`{"agentType":%q}`, agentType))
		writeTranscript(t, dir, path+".jsonl",
			fmt.Sprintf(`{"type":"user","message":{"role":"user","content":%q}}`+"\n", prompt),
			assistantLine(id, "claude-opus-5-5", at, output, text))
	}
	subagent("helper", "general-purpose", "Find it.", 4)
	subagent("brief-q", "brief-reviewer", "/home/u/crew/projects/q/tasks/001-b.md", 5)
	subagent("brief-none", "brief-reviewer", "Review the brief I pasted.", 6)
	writeTranscript(t, dir, "-elsewhere/s.jsonl", assistantLine("m7", "claude-opus-5-5", at, 7, text))

	ts, err := scanTranscripts(dir, spendOwners{folders: map[string]owner{"-crew-lead": {step: stepLead}}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[int]string{}
	for _, c := range ts.charges {
		got[c.tokens] = c.project
	}
	want := map[int]string{1: "p", 2: "", 3: "", 4: "p", 5: "q", 6: "p", 7: ""}
	if !maps.Equal(got, want) {
		t.Errorf("the project of each message, by its output tokens, is %v; want %v", got, want)
	}
}

// With a project, costsIn counts what belongs to it and the tasks of it,
// leaves another project's spend out unmentioned, and totals the spend that's
// no project's apart from what it counts, with the tokens it couldn't price.
func TestCostsInForAProjectCountsItsSpendAndTotalsWhatBelongsToNone(t *testing.T) {
	at := costsDay(t, "2026-11-18 10:00")
	sent := func(project, task, model string, output int) charge {
		return (&message{model, at, claudeUsage{Output: output}}).charge(owner{stepWorktree, task, project})
	}
	ts := transcripts{completeFrom: costsDay(t, "2026-11-01 09:00"), charges: []charge{
		sent("p", "p/a", "claude-opus-5-5", 500_000),   // $10
		sent("q", "q/b", "claude-opus-5-5", 1_500_000), // $30, another project's
		sent("", "", "claude-opus-5-5", 250_000),       // $5, no project's
		sent("", "", "claude-mystery-1", 4_000),        // no project's, no rate
	}}
	tasks := map[string]Task{
		"p/a": finishedTask(t, "a", "2026-11-10 08:00", "2026-11-18 12:00"),
		"q/b": finishedTask(t, "b", "2026-11-10 08:00", "2026-11-18 12:00"),
	}
	r, err := costsIn(ts, tasks, nil, "p", costsDay(t, "2026-11-16 00:00"), costsDay(t, "2026-11-22 00:00"))
	if err != nil {
		t.Fatal(err)
	}
	if r.total != 10 || r.noProject != 5 || r.noProjectUnpriced["claude-mystery-1"] != 4_000 || len(r.taskTotals) != 1 {
		t.Errorf("total %v, left out %v and unpriced %v, %d tasks; want 10, 5, 4000 of claude-mystery-1 and 1",
			r.total, r.noProject, r.noProjectUnpriced, len(r.taskTotals))
	}
	var out strings.Builder
	r.print(&out)
	if want := "$5.00, from leads for every project"; !strings.Contains(out.String(), want) ||
		!strings.Contains(out.String(), "Not priced there, as there's no rate for it: claude-mystery-1, 4,000 tokens.") {
		t.Errorf("report:\n%s\nwant it to say %q and how many tokens it couldn't price", out.String(), want)
	}
}

// Without --project, crew costs reports every project, whatever project
// CREW_PROJECT names or the directory it runs in belongs to: those only default
// the commands that work on one project.
func TestCostsWithoutAProjectCountEveryProjectWherever(t *testing.T) {
	c, dates := costsFixture(t)
	t.Setenv("CREW_PROJECT", "")
	everywhere := crewPrints(t, c.Crew, append([]string{"costs"}, dates...)...)
	if !regexp.MustCompile(`All +\$73 `).MatchString(everywhere) || strings.Contains(everywhere, "Left out, as it's no one project's") {
		t.Fatalf("a bare crew costs doesn't report all $73 of spend:\n%s", everywhere)
	}
	t.Setenv("CREW_PROJECT", "p")
	if got := crewPrints(t, c.Crew, append([]string{"costs"}, dates...)...); got != everywhere {
		t.Errorf("with CREW_PROJECT set, the report is:\n%s\nwant:\n%s", got, everywhere)
	}
	t.Setenv("CREW_PROJECT", "")
	// A repo with no origin is named for its directory, so this one is project p's.
	repo := filepath.Join(t.TempDir(), "p")
	runIn(t, filepath.Dir(repo), "git", "init", "-q", repo)
	if project, ok := c.projectFromDir(repo); !ok || project != "p" {
		t.Fatalf("the repo at %s is project %q, %v; the check needs it to be p's", repo, project, ok)
	}
	t.Chdir(repo)
	if got := crewPrints(t, c.Crew, append([]string{"costs"}, dates...)...); got != everywhere {
		t.Errorf("run in a project's repo, the report is:\n%s\nwant:\n%s", got, everywhere)
	}
}

// The spend that's no step's of a task has a row for each who spent it, read
// from the transcripts: the brief reviews, whose median is per task, and the
// lead's, the goal leads', the gardener's and everyone else's sessions.
func TestCostsChargeTheSpendOutsideATasksSteps(t *testing.T) {
	c, dates := costsFixture(t)
	writeFile(t, c.Crew, "---\nstatus: working\n---\n", "projects", "p", "goals", "001-g.md")
	p, err := c.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	sent, text := costsDay(t, "2026-11-19 09:00"), `{"type":"text"}`
	gardener, goalLead := transcriptFolder(gardenerCheckout(p)), transcriptFolder(goalCheckout(p, c.goals("p")[0]))
	writeTranscript(t, claudeTranscripts(), gardener+"/s.jsonl", dollarsLine("gardener", sent, 6, text))
	writeTranscript(t, claudeTranscripts(), goalLead+"/s.jsonl", dollarsLine("goal-lead", sent, 8, text))
	writeTranscript(t, claudeTranscripts(), goalLead+"/s/subagents/agent-a.jsonl", dollarsLine("goal-agent", sent, 9, text))

	got := crewPrints(t, c.Crew, append([]string{"costs"}, dates...)...)
	rows := map[string]bool{}
	for line := range strings.Lines(got) {
		rows[strings.Join(strings.Fields(line), " ")] = true
	}
	for _, want := range []string{
		"Brief review $3.00 3.1% 2 $1.50",
		"Lead sessions $16 17%",
		"Lead's agents $3.00 3.1%",
		"Goal-lead sessions $8.00 8.3%",
		"Goal leads' agents $9.00 9.4%",
		"Gardener $6.00 6.3%",
		"Other Claude Code sessions $11 11%",
		"All $96 100% 2 $22",
	} {
		if !rows[want] {
			t.Errorf("no row says %q:\n%s", want, got)
		}
	}
}

func TestCostsRefuseAnUnknownProject(t *testing.T) {
	c, _ := costsFixture(t)
	if _, err := runCrew(t, c.Crew, "costs", "--project", "nope"); err == nil || !strings.Contains(err.Error(), "unknown project 'nope'") {
		t.Errorf("crew costs --project nope: %v; want it to name the unknown project", err)
	}
}
