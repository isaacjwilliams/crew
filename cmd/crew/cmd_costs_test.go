package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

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

// toolUseBlock is a tool call in an assistant message.
func toolUseBlock(id, name, input string) string {
	return fmt.Sprintf(`{"type":"tool_use","id":%q,"name":%q,"input":%s}`, id, name, input)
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

	ts, err := scanTranscripts(dir, map[string]owner{"-crew-lead": {step: stepLead}})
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
	var atLimit, long claudeUsage
	atLimit.Input, atLimit.Output, atLimit.CacheRead, atLimit.CacheWrite = 20_000, 1_000_000, 40_000, 40_000
	atLimit.CacheWriteKept.OneHour = 20_000
	overLimit := atLimit
	overLimit.CacheWrite++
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
		// Haiku charges more for a prompt over 100,000 tokens, cached ones
		// included. atLimit's is exactly that many, so it pays the usual price,
		// and overLimit's is one more.
		{"claude-haiku-5-5", atLimit, 0.002 + 0.5 + 0.0004 + 0.0025 + 0.004},
		{"claude-haiku-5-5", overLimit, 0.01 + 2.5 + 0.002 + 0.012500625 + 0.02},
		{"claude-haiku-5-5", long, 0.5 + 2.5 + 0.05 + 0.625 + 1},
	} {
		r, _ := rateOf(c.model, c.usage)
		if got := r.dollars(c.usage); fmt.Sprintf("%.5f", got) != fmt.Sprintf("%.5f", c.want) {
			t.Errorf("%s, %s: $%v; want $%v", c.model, c.usage, got, c.want)
		}
	}

	at := costsDay(t, "2026-11-18 10:00")
	charges := []*charge{
		{owner{step: stepLead}, &message{"claude-opus-5-5", at, long}},
		{owner{step: stepLead}, &message{"claude-haiku-5-5", at, long}},
		{owner{step: stepLead}, &message{"claude-mystery-1", at, long}},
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

// A subagent is charged to its step: in a task's worktree, /simplify's and
// /security-review's agents to theirs, crew's review agents to theirs, even
// when the worker starts them straight after a skill's, and the worker's own
// to a step named by the agent, whatever it was asked to do, and all of them
// to the task. A brief review is its own step, charged to the task whose file
// it was given, whoever ran it, and a lead's or goal lead's other agents are
// charged to a step for them and to no task.
func TestCostsChargeEachAgentToItsStep(t *testing.T) {
	dir := t.TempDir()
	at := costsDay(t, "2026-11-18 10:00")
	opus := "claude-opus-5-5"
	task := "-work-p-001-a"
	// Each message's output tokens say which session it's from.
	writeTranscript(t, dir, task+"/main.jsonl",
		assistantLine("m1", opus, at, 1, toolUseBlock("t1", "Agent", `{"subagent_type":"general-purpose","description":"Review the diff"}`)),
		assistantLine("m2", opus, at, 1, toolUseBlock("t2", "Skill", `{"skill":"simplify"}`)),
		assistantLine("m3", opus, at, 1, toolUseBlock("t3", "Bash", `{"command":"git diff"}`)),
		assistantLine("m4", opus, at, 1, toolUseBlock("simplify-1", "Agent", `{}`)),
		assistantLine("m4", opus, at, 1, toolUseBlock("simplify-2", "Agent", `{}`)),
		assistantLine("m4", opus, at, 1, toolUseBlock("observer", "Agent", `{}`)),
		assistantLine("m4", opus, at, 1, toolUseBlock("test-review", "Agent", `{}`)),
		assistantLine("m5", opus, at, 1, toolUseBlock("t5", "Read", `{}`)),
		assistantLine("m6", opus, at, 1, toolUseBlock("own-2", "Agent", `{}`)),
		assistantLine("m7", opus, at, 1, toolUseBlock("t7", "Skill", `{"skill":"security-review"}`)),
		assistantLine("m8", opus, at, 1, toolUseBlock("security-1", "Task", `{}`)),
		// A skill that starts no agents leaves its window open: the transcript
		// doesn't say where its turn ends. The worker's next built-in agent is
		// charged to the skill, which is a known mischarge.
		assistantLine("m9", opus, at, 1, toolUseBlock("t9", "Skill", `{"skill":"simplify"}`)),
		assistantLine("m10", opus, at, 1, toolUseBlock("t10", "Read", `{}`)),
		assistantLine("m11", opus, at, 1, toolUseBlock("own-3", "Agent", `{}`)),
	)
	subagent := func(folder, id, agentType, toolUseID, prompt string, output int) {
		path := folder + "/main/subagents/agent-" + id
		if agentType != "" {
			builtIn := agentType == "general-purpose" || agentType == "Explore"
			writeTranscript(t, dir, path+".meta.json", fmt.Sprintf(`{"agentType":%q,"isBuiltIn":%t,"description":"Review it","toolUseId":%q}`, agentType, builtIn, toolUseID))
		}
		writeTranscript(t, dir, path+".jsonl",
			fmt.Sprintf(`{"type":"user","timestamp":"2026-11-18T10:00:00Z","message":{"role":"user","content":%q}}`+"\n", prompt),
			assistantLine(folder+"/"+id, opus, at, output, `{"type":"text"}`))
	}
	subagent(task, "own-1", "general-purpose", "t1", "Review the diff for bugs.", 10)
	subagent(task, "simplify-1", "general-purpose", "simplify-1", "Look for reuse.", 11)
	subagent(task, "simplify-2", "Explore", "simplify-2", "Look for waste.", 12)
	subagent(task, "own-2", "general-purpose", "own-2", "Find the callers.", 13)
	subagent(task, "own-3", "general-purpose", "own-3", "Find the tests.", 24)
	subagent(task, "security-1", "general-purpose", "security-1", "Check for injection.", 14)
	subagent(task, "observer", "casual-observer", "observer", "Base origin/main.", 15)
	subagent(task, "test-review", "test-review", "test-review", "Review the tests.", 19)
	subagent(task, "reviewer", "reviewer", "t10", "Scope: the PR.", 16)
	subagent(task, "explore", "Explore", "t11", "Find it.", 17)
	subagent(task, "unrecorded", "", "", "Do it.", 18)
	subagent("-crew-lead", "brief", "brief-reviewer", "t12", "/home/u/crew/projects/p/tasks/001-a.md", 20)
	subagent("-crew-lead", "helper", "general-purpose", "t13", "Look at /home/u/crew/projects/p/tasks/001-a.md.", 21)
	subagent("-work-p-_goal-g", "helper", "Explore", "t16", "Look around.", 25)
	subagent("-work-p-_goal-g", "plan", "plan-reviewer", "t14", "Review /home/v/crew/projects/p/tasks/002-b.md.", 22)
	subagent("-home-u-Code-elsewhere", "reviewer", "reviewer", "t15", "Review it.", 23)
	subagent("-crew-lead", "unnamed-brief", "brief-reviewer", "t17", "Review the brief I pasted.", 26)

	ts, err := scanTranscripts(dir, map[string]owner{
		task:              {stepWorker, "p/001-a", "p"},
		"-crew-lead":      {step: stepLead},
		"-work-p-_goal-g": {step: stepGoalLead, project: "p"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[int]owner{}
	for _, c := range ts.charges {
		got[c.usage.Output] = c.owner
	}
	for output, want := range map[int]owner{
		1:  {stepWorker, "p/001-a", "p"},
		10: {"general-purpose", "p/001-a", "p"},
		11: {stepExhale, "p/001-a", "p"},
		12: {stepExhale, "p/001-a", "p"},
		13: {"general-purpose", "p/001-a", "p"},
		14: {stepSecurityReview, "p/001-a", "p"},
		15: {stepPrePRReview, "p/001-a", "p"},
		16: {stepAutomatedReview, "p/001-a", "p"},
		17: {"Explore", "p/001-a", "p"},
		18: {"unnamed agent", "p/001-a", "p"},
		19: {"test-review", "p/001-a", "p"},
		20: {stepBriefReview, "p/001-a", "p"},
		21: {step: stepLeadAgents},
		22: {stepBriefReview, "p/002-b", "p"},
		23: {step: stepOther},
		24: {stepExhale, "p/001-a", "p"},
		25: {step: stepGoalLeadAgents, project: "p"},
		26: {step: stepBriefReview},
	} {
		if got[output] != want {
			t.Errorf("the message with %d output tokens is charged to %+v; want %+v", output, got[output], want)
		}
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
	ts, err := scanTranscripts(dir, map[string]owner{"-crew-lead": {step: stepLead}})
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
	if ts, err = scanTranscripts(dir, map[string]owner{"-crew-lead": {step: stepLead}}); err != nil {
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
// to its first step, the merge crew sync saw, and the driver's last move. With
// a step on record, finishOf reads its history as it does a real task's.
func ranOnTheMachine(t *testing.T, task Task, created, merged time.Time) {
	t.Helper()
	c := testCrew{}
	recordStatus(t, task, Draft, created)
	recordStatus(t, task, Ready, created)
	c.movedAt(t, task, created, "dispatch", worker.Implementing{})
	recordStatus(t, task, Merged, merged)
	c.movedAt(t, task, merged.Add(10*time.Second), "Merged", worker.Delivered{})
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

// migratedFinish is a task created and merged at the local times given, as
// "YYYY-MM-DD HH:MM", before crew recorded changes of status: its merge is the
// one crew migrate read from its Log.
func migratedFinish(t *testing.T, id, created, merged string) Task {
	t.Helper()
	task := taskFile(t, id, "---\nstatus: merged\ncreated: "+costsDay(t, created).Format(time.RFC3339)+
		"\n---\n## Log\n- "+merged+" — PR merged\n")
	migrateFromText(t, task)
	return task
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

// A step's median counts all a task spent on it, before the range too, over
// the tasks that merged or were done in the range and ran the step. A brief
// review counts toward its task, whichever lead ran it, and a step a task
// didn't run leaves it out of that step's median only.
func TestCostsMedianOverTasksThatFinishedInTheRange(t *testing.T) {
	dir := t.TempDir()
	text := `{"type":"text"}`
	at := func(s string) time.Time { return costsDay(t, s) }
	// a spent $20 before the range and $20 in it, ran /simplify for $3 and had a
	// brief review from the lead for $1: $44 in all. b spent $60 and had a brief
	// review from a goal lead for $2: $62. Both brief reviews were before the
	// range, so their step has a median but nothing spent in it.
	writeTranscript(t, dir, "-work-p-a/s.jsonl",
		dollarsLine("a1", at("2026-11-12 09:00"), 20, text),
		dollarsLine("a2", at("2026-11-17 09:00"), 20, toolUseBlock("t1", "Skill", `{"skill":"simplify"}`)),
		dollarsLine("a3", at("2026-11-17 09:05"), 0, toolUseBlock("simplify-1", "Agent", `{}`)))
	writeTranscript(t, dir, "-work-p-a/s/subagents/agent-simplify-1.meta.json", `{"agentType":"general-purpose","isBuiltIn":true,"toolUseId":"simplify-1"}`)
	writeTranscript(t, dir, "-work-p-a/s/subagents/agent-simplify-1.jsonl", dollarsLine("a4", at("2026-11-17 09:06"), 3, text))
	writeTranscript(t, dir, "-work-p-b/s.jsonl", dollarsLine("b1", at("2026-11-20 09:00"), 60, text))
	brief := func(folder, task, id string, sent time.Time, dollars float64) {
		path := folder + "/s/subagents/agent-" + id
		writeTranscript(t, dir, path+".meta.json", `{"agentType":"brief-reviewer","isBuiltIn":false}`)
		writeTranscript(t, dir, path+".jsonl",
			fmt.Sprintf(`{"type":"user","message":{"role":"user","content":"/home/u/crew/projects/p/tasks/%s.md"}}`+"\n", task),
			dollarsLine(id, sent, dollars, text))
	}
	writeTranscript(t, dir, "-crew-lead/s.jsonl", dollarsLine("lead", at("2026-11-18 09:00"), 5, text))
	brief("-crew-lead", "a", "brief-a", at("2026-11-10 09:00"), 1)
	writeTranscript(t, dir, "-work-p-_goal-g/s.jsonl")
	brief("-work-p-_goal-g", "b", "brief-b", at("2026-11-14 09:00"), 2)
	// Tasks that finished outside the range, or haven't, count in the totals only.
	writeTranscript(t, dir, "-work-p-before/s.jsonl", dollarsLine("before", at("2026-11-15 09:00"), 100, text))
	writeTranscript(t, dir, "-work-p-after/s.jsonl", dollarsLine("after", at("2026-11-20 09:00"), 100, text))
	writeTranscript(t, dir, "-work-p-open/s.jsonl", dollarsLine("open", at("2026-11-20 09:00"), 100, text))
	tasks := map[string]Task{
		"p/a":      finishedTask(t, "a", "2026-11-10 08:00", "2026-11-18 12:00"),
		"p/b":      finishedTask(t, "b", "2026-11-14 09:00", "2026-11-22 23:59"),
		"p/before": finishedTask(t, "before", "2026-11-10 09:00", "2026-11-15 23:59"),
		"p/after":  finishedTask(t, "after", "2026-11-14 09:00", "2026-11-23 00:00"),
		"p/open":   taskFile(t, "open", "---\nstatus: pr-open\ncreated: 2026-11-15T09:00:00Z\n---\n## Log\n"),
	}
	owners := map[string]owner{"-crew-lead": {step: stepLead}, "-work-p-_goal-g": {step: stepGoalLead}}
	for id := range tasks {
		owners["-work-"+strings.Replace(id, "/", "-", 1)] = owner{stepWorker, id, "p"}
	}
	ts, err := scanTranscripts(dir, owners)
	if err != nil {
		t.Fatal(err)
	}
	ts.completeFrom = at("2026-11-01 09:00") // the sessions were written just now

	var out strings.Builder
	costs(t, ts, tasks, nil, at("2026-11-16 00:00"), at("2026-11-22 00:00")).print(&out)
	want := `Spend from 2026-11-16 to 2026-11-22, at API rates, from this machine's transcripts:

                                          median
  step             total  share  tasks  per task
  Brief review     $0.00     0%      2     $1.50
  Worker sessions   $280    97%      2       $50
  Exhale           $3.00     1%      1     $3.00

  Lead sessions    $5.00   1.7%

  All               $288   100%      2       $53

A step's median is over the tasks that merged or were done in the range and ran that step. It counts all a task spent, before the range too.
It counts only tasks this machine's transcripts hold whole: those begun since 2026-11-01 09:00, from when they're complete, and not under way while another machine ran the crew.

Anthropic's API rates`
	if got := out.String(); !strings.HasPrefix(got, want) {
		t.Errorf("report:\n%s\nwant it to start:\n%s", got, want)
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
			ts, err := scanTranscripts(dir, map[string]owner{
				"-crew-lead":    {step: stepLead},
				"-work-p-whole": {stepWorker, "p/whole", "p"},
				"-work-p-early": {stepWorker, "p/early", "p"},
			})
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
				"  All                $40   100%      1       $10\n",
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
	spent := func(task string, dollars float64) *charge {
		return &charge{owner{stepWorker, task, "p"}, &message{"claude-opus-5-5", at("2026-11-18 09:00"), claudeUsage{Output: int(dollars * 50_000)}}}
	}
	tasks := map[string]Task{
		"p/whole":      finishedTask(t, "whole", "2026-11-13 10:00", "2026-11-18 12:00"),
		"p/moved":      finishedTask(t, "moved", "2026-11-10 10:00", "2026-11-18 12:00"),
		"p/also-moved": finishedTask(t, "also-moved", "2026-11-10 08:00", "2026-11-19 12:00"),
		"p/desk":       finishedTask(t, "desk", "2026-11-13 08:00", "2026-11-20 12:00"),
	}
	ts := transcripts{completeFrom: at("2026-11-01 09:00"), charges: []*charge{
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
		"  All               $100   100%      1       $10\n",
		"Left out: 3 under way while desk or laptop ran the crew.\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report doesn't say %q:\n%s", want, out.String())
		}
	}
}

// A task with a message at a model there's no rate for has a cost nobody
// knows, and one with nothing spent in the transcripts ran somewhere else, so
// each is left out of every median, and counted.
func TestCostsLeaveOutTasksWhoseCostIsUnknown(t *testing.T) {
	at := func(s string) time.Time { return costsDay(t, s) }
	spent := func(task, model string) *charge {
		return &charge{owner{stepWorker, task, "p"}, &message{model, at("2026-11-18 09:00"), claudeUsage{Output: 500_000}}}
	}
	tasks := map[string]Task{
		"p/rated":   finishedTask(t, "rated", "2026-11-13 10:00", "2026-11-18 12:00"),
		"p/unrated": finishedTask(t, "unrated", "2026-11-13 10:00", "2026-11-18 12:00"),
		"p/unspent": finishedTask(t, "unspent", "2026-11-13 10:00", "2026-11-18 12:00"),
	}
	ts := transcripts{completeFrom: at("2026-11-01 09:00"), charges: []*charge{
		spent("p/rated", "claude-opus-5-5"), spent("p/unrated", "claude-opus-5-5"), spent("p/unrated", "claude-mystery-1"),
	}}
	var out strings.Builder
	costs(t, ts, tasks, nil, at("2026-11-16 00:00"), at("2026-11-22 00:00")).print(&out)
	for _, want := range []string{
		"  All                $20   100%      1       $10\n",
		"Left out: 1 with a message there's no rate for and 1 with nothing spent in this machine's transcripts.\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report doesn't say %q:\n%s", want, out.String())
		}
	}
}

// Here, in New York, a task merged at 06:30, and a laptop in Los Angeles took
// over at 04:00 its time, 07:00 here. A merge crew recorded has its zone, so
// the task finished before the laptop took over. One crew migrate read from
// the Log has only the clock time of the machine that wrote it: if the laptop
// wrote it, the task finished at 06:30 there, after the laptop took over.
func TestCostsTimeAFinishAroundAnotherMachinesTenureByItsClock(t *testing.T) {
	local := time.Local
	time.Local = time.FixedZone("EST", -5*60*60)
	t.Cleanup(func() { time.Local = local })
	at := func(s string) time.Time { return costsDay(t, s) }
	elsewhere := []tenure{{holder: "laptop", from: time.Date(2026, 11, 18, 4, 0, 0, 0, time.FixedZone("PST", -8*60*60))}}
	for _, c := range []struct {
		name    string
		task    Task
		leftOut bool
	}{
		{"recorded", finishedTask(t, "west", "2026-11-13 10:00", "2026-11-18 06:30"), false},
		{"migrated", migratedFinish(t, "west", "2026-11-13 10:00", "2026-11-18 06:30"), true},
	} {
		ts := transcripts{completeFrom: at("2026-11-01 09:00"), charges: []*charge{
			{owner{stepWorker, "p/west", "p"}, &message{"claude-opus-5-5", at("2026-11-17 09:00"), claudeUsage{Output: 500_000}}},
		}}
		var out strings.Builder
		costs(t, ts, map[string]Task{"p/west": c.task}, elsewhere, at("2026-11-16 00:00"), at("2026-11-22 00:00")).print(&out)
		if got := strings.Contains(out.String(), "Left out: 1 under way while laptop ran the crew.\n"); got != c.leftOut {
			t.Errorf("%s: report leaves the task out = %v, want %v:\n%s", c.name, got, c.leftOut, out.String())
		}
	}
}

// Here, in New York, a task merged at 10:00 before crew recorded changes of
// status, and a laptop in New York took over at 12:00: the task finished
// before then, on either clock.
func TestCostsKeepATaskThatFinishedBeforeAnotherMachineTookOver(t *testing.T) {
	local := time.Local
	time.Local = time.FixedZone("EST", -5*60*60)
	t.Cleanup(func() { time.Local = local })
	at := func(s string) time.Time { return costsDay(t, s) }
	tasks := map[string]Task{"p/a": migratedFinish(t, "a", "2026-11-13 10:00", "2026-11-18 10:00")}
	ts := transcripts{completeFrom: at("2026-11-01 09:00"), charges: []*charge{
		{owner{stepWorker, "p/a", "p"}, &message{"claude-opus-5-5", at("2026-11-17 09:00"), claudeUsage{Output: 500_000}}},
	}}
	elsewhere := []tenure{{holder: "laptop", from: at("2026-11-18 12:00")}}
	var out strings.Builder
	costs(t, ts, tasks, elsewhere, at("2026-11-16 00:00"), at("2026-11-22 00:00")).print(&out)
	if strings.Contains(out.String(), "Left out") {
		t.Errorf("report leaves out a task that finished before the laptop took over:\n%s", out.String())
	}
}

// Before crew migrate, costs can't tell when a merged task finished, so it
// refuses rather than leave the task out unsaid. The task has no step on record,
// since a driven one's history is read without the migration.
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
	// Every session was last written before the tasks began.
	filepath.WalkDir(transcripts, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			os.Chtimes(path, at("2026-11-01 09:00"), at("2026-11-01 09:00"))
		}
		return nil
	})
	return f, []string{"--from", "2026-11-16", "--to", "2026-11-22"}
}

// crew costs --project P reports P's spend alone and says how much it left out
// as no project's. The rules that decide whose spend each message is are tested
// where they're kept: transcriptOwners, scanTranscripts and costsIn.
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
func TestTranscriptOwnersBelongToTheirProject(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	writeFile(t, f.Crew, "---\nstatus: working\n---\n", "projects", "p", "goals", "001-g.md")
	owners, _, err := f.transcriptOwners()
	if err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]owner{
		transcriptFolder(filepath.Join(f.work, "p", "_gardener")):   {step: stepGardener, project: "p"},
		transcriptFolder(filepath.Join(f.work, "p", "_goal-001-g")): {step: stepGoalLead, project: "p"},
		transcriptFolder(filepath.Join(f.work, "p", testTask)):      {stepWorker, "p/" + testTask, "p"},
		transcriptFolder(f.path("lead")):                            {step: stepLead},
	} {
		if got := owners[folder]; got != want {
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

	ts, err := scanTranscripts(dir, map[string]owner{"-crew-lead": {step: stepLead}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[int]string{}
	for _, c := range ts.charges {
		got[c.usage.Output] = c.project
	}
	want := map[int]string{1: "p", 2: "", 3: "", 4: "p", 5: "q", 6: "p", 7: ""}
	if !maps.Equal(got, want) {
		t.Errorf("the project of each message, by its output tokens, is %v; want %v", got, want)
	}
}

// With a project, costsIn counts what belongs to it and the tasks of it,
// leaves another project's spend out unmentioned, and totals the spend that's
// no project's apart from what it counts, priced as the rows are, with the
// tokens it couldn't price.
func TestCostsInForAProjectCountsItsSpendAndTotalsWhatBelongsToNone(t *testing.T) {
	at := costsDay(t, "2026-11-18 10:00")
	sent := func(project, task, model string, output int) *charge {
		return &charge{owner{step: stepWorker, task: task, project: project}, &message{model, at, claudeUsage{Output: output}}}
	}
	ts := transcripts{completeFrom: costsDay(t, "2026-11-01 09:00"), charges: []*charge{
		sent("p", "p/a", "claude-opus-5-5", 500_000),   // $10
		sent("q", "q/b", "claude-opus-5-5", 1_500_000), // $30, another project's
		sent("", "", "claude-opus-5-5", 250_000),       // $5, no project's
		sent("", "", "claude-mystery-1", 4_000),        // no project's, no rate
		// no project's, $0.50: a long prompt's price
		{owner{step: stepOther}, &message{"claude-haiku-5-5", at, claudeUsage{Input: 1_000_000}}},
	}}
	tasks := map[string]Task{
		"p/a": finishedTask(t, "a", "2026-11-10 08:00", "2026-11-18 12:00"),
		"q/b": finishedTask(t, "b", "2026-11-10 08:00", "2026-11-18 12:00"),
	}
	r, err := costsIn(ts, tasks, nil, "p", costsDay(t, "2026-11-16 00:00"), costsDay(t, "2026-11-22 00:00"))
	if err != nil {
		t.Fatal(err)
	}
	if r.total != 10 || r.noProject != 5.5 || r.noProjectUnpriced["claude-mystery-1"] != 4_000 || len(r.taskTotals) != 1 {
		t.Errorf("total %v, left out %v and unpriced %v, %d tasks; want 10, 5.5, 4000 of claude-mystery-1 and 1",
			r.total, r.noProject, r.noProjectUnpriced, len(r.taskTotals))
	}
	var out strings.Builder
	r.print(&out)
	for _, want := range []string{
		"$5.50, from leads for every project",
		"Not priced there, as there's no rate for it: claude-mystery-1, 4,000 tokens.",
		"claude-haiku-5-5, for a prompt over 100,000 tokens:", // listed, though only the spend left out used the model
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report doesn't say %q:\n%s", want, out.String())
		}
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
