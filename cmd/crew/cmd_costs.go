package main

// crew costs: what each step of crew's process cost over a range of days,
// priced at API rates, read from this machine's Claude Code transcripts.

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// The steps a message is charged to, besides the review steps review_runs.go
// names. A subagent a worker starts for itself is a step of its own, named by
// its agent: "general-purpose", say, or a repo's own "test-review".
const (
	stepWorker   = "Worker sessions"
	stepLead     = "Lead sessions"
	stepGoalLead = "Goal-lead sessions"
	stepGardener = "Gardener"
	// The agents a lead or goal lead starts, apart from brief reviews.
	stepLeadAgents     = "Lead's agents"
	stepGoalLeadAgents = "Goal leads' agents"
	stepOther          = "Other Claude Code sessions"
)

// The report lists the steps of a task in the order it meets them, then the
// agents its worker started, then the spend that's no task's.
var (
	taskSteps   = []string{stepBriefReview, stepWorker, stepExhale, stepPrePRReview, stepSecurityReview, stepAutomatedReview}
	sharedSteps = []string{stepLead, stepLeadAgents, stepGoalLead, stepGoalLeadAgents, stepGardener, stepOther}
)

var (
	// The agents crew has a worker start, by their step.
	agentSteps = map[string]string{"casual-observer": stepPrePRReview, "reviewer": stepAutomatedReview}
	// The step of a lead's or goal lead's agents, by the step of their session.
	leadAgentSteps = map[string]string{stepLead: stepLeadAgents, stepGoalLead: stepGoalLeadAgents}
	// The skills whose agents are a step, by the skill's name.
	skillSteps = map[string]string{"simplify": stepExhale, "security-review": stepSecurityReview}
)

// rate is a model's API price, in dollars per million tokens. A cache write
// kept for five minutes costs 1.25 times input, and one kept for an hour twice.
type rate struct{ input, output, cacheRead float64 }

// modelRates is what a model charges: its usual rate, and for a model that
// charges more for a long prompt, the rate of a message whose prompt is over
// longPrompt tokens.
type modelRates struct {
	usual rate
	long  *rate
}

// apiRates are Anthropic's API prices on the date ratesDate, from
// https://platform.claude.com/docs/en/about-claude/pricing. A model missing
// here is reported unpriced, which is the sign to add it.
var apiRates = map[string]modelRates{
	"claude-opus-5-6":   {usual: rate{4, 20, 0.20}},
	"claude-opus-5-5":   {usual: rate{4, 20, 0.20}},
	"claude-opus-4-8":   {usual: rate{5, 25, 0.50}},
	"claude-sonnet-5-6": {usual: rate{2, 10, 0.10}},
	"claude-sonnet-5-5": {usual: rate{2, 10, 0.10}},
	"claude-haiku-5-5":  {usual: rate{0.10, 0.50, 0.01}, long: &rate{0.50, 2.50, 0.05}},
	"claude-fable-5-2":  {usual: rate{8, 40, 0.20}},
}

const (
	longPrompt = 100_000
	ratesDate  = "2026-12-31"
)

// rateOf is the price of a message with usage u from the model. ok is false
// when there's none for the model.
func rateOf(model string, u claudeUsage) (r rate, ok bool) {
	m, ok := apiRates[model]
	if m.long != nil && u.prompt() > longPrompt {
		return *m.long, true
	}
	return m.usual, ok
}

func (r rate) String() string { return fmt.Sprintf("%g, %g, %g", r.input, r.output, r.cacheRead) }

// dollars is what usage u cost at rate r.
func (r rate) dollars(u claudeUsage) float64 {
	oneHour := float64(u.CacheWriteKept.OneHour)
	fiveMinutes := float64(u.CacheWrite) - oneHour
	return (float64(u.Input)*r.input + fiveMinutes*r.input*1.25 + oneHour*r.input*2 +
		float64(u.CacheRead)*r.cacheRead + float64(u.Output)*r.output) / 1e6
}

func init() {
	addCommand("costs", cmdCosts)
	addHelp(helpEntry{
		section: helpTasks,
		order:   320,
		usage:   `crew costs [--project P] [--from YYYY-MM-DD] [--to YYYY-MM-DD]`,
		text: `What each step of crew's process cost from the
first day to the last, both included (default
the last 7 days), at API rates: its total, its
share of all spend, and its median per task
over the tasks that finished then. Reads this
machine's Claude Code transcripts, for every
project, or only P's, with how much spend
that's no one project's it left out. Claude Code
deletes old transcripts (cleanupPeriodDays)`,
	})
}

// crew costs [--project P] [--from YYYY-MM-DD] [--to YYYY-MM-DD]
//
// Prints what each step cost from the first day to the last, both included and
// in local time (the last 7 days by default), and its median per task over the
// tasks that finished then. With --project, only the spend that belongs to that
// project: unlike other commands, a bare crew costs never takes a default
// project, so it always reports every project. It only reads, so it needs no
// lock and runs on any machine, from the transcripts that machine has.
func cmdCosts(c *Crew, args []string) error {
	project := "" // every project, and CREW_PROJECT or the repo's don't narrow it
	y, m, d := time.Now().Date()
	to := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	from := to.AddDate(0, 0, -6)
	for len(args) > 1 && (args[0] == "--from" || args[0] == "--to" || args[0] == "--project") {
		if args[0] == "--project" {
			var err error
			if project, err = c.scope(args[1], false); err != nil {
				return err
			}
			args = args[2:]
			continue
		}
		day, err := time.ParseInLocation("2006-01-02", args[1], time.Local)
		if err != nil {
			return fail("%s takes a date, YYYY-MM-DD, not '%s'", args[0], args[1])
		}
		if args[0] == "--from" {
			from = day
		} else {
			to = day
		}
		args = args[2:]
	}
	if len(args) > 0 {
		return usage("crew costs [--project P] [--from YYYY-MM-DD] [--to YYYY-MM-DD]")
	}
	if to.Before(from) {
		return fail("--to %s is before --from %s", to.Format("2006-01-02"), from.Format("2006-01-02"))
	}
	owners, tasks, err := c.transcriptOwners()
	if err != nil {
		return err
	}
	ts, err := scanTranscripts(claudeTranscripts(), owners)
	if err != nil {
		return err
	}
	elsewhere, err := c.tenuresElsewhere()
	if err != nil {
		return err
	}
	if ts.unread > 0 {
		warn("%d transcript lines didn't read, and aren't counted: a session may be writing them", ts.unread)
	}
	r, err := costsIn(ts, tasks, elsewhere, project, from, to)
	if err != nil {
		return fail("%v", err)
	}
	r.print(os.Stdout)
	return nil
}

// owner is who a transcript folder's sessions are charged to: a step, for a
// task's worktree the task, as "<project>/<task ID>", and the project the spend
// belongs to, or "" when it belongs to no one project.
type owner struct{ step, task, project string }

// transcriptOwners is the owner of each folder Claude Code keeps crew's
// transcripts in, and every task in the ledger, by the name its owner gives it.
// A folder not listed is no part of crew's.
func (c *Crew) transcriptOwners() (map[string]owner, map[string]Task, error) {
	projects, err := c.ledgerProjects("")
	if err != nil {
		return nil, nil, err
	}
	// A lead's sessions belong to a project by their titles (leadProject).
	owners := map[string]owner{transcriptFolder(c.path("lead")): {step: stepLead}}
	tasks := map[string]Task{}
	for _, p := range projects {
		owners[transcriptFolder(gardenerCheckout(p))] = owner{step: stepGardener, project: p.Name}
		for _, g := range c.goals(p.Name) {
			owners[transcriptFolder(goalCheckout(p, g))] = owner{step: stepGoalLead, project: p.Name}
		}
		for _, t := range c.tasks(p.Name) {
			id := p.Name + "/" + t.ID()
			tasks[id] = t
			owners[transcriptFolder(p.taskWorktree(t))] = owner{step: stepWorker, task: id, project: p.Name}
		}
	}
	return owners, tasks, nil
}

// transcriptFolder is the folder Claude Code keeps the transcripts of sessions
// started in dir in: dir with every character but a letter or digit made "-".
// A name over 200 characters is cut there, and a hash of the whole path
// follows, so two long paths with the same start stay apart.
func transcriptFolder(dir string) string {
	const longest = 200
	units := utf16.Encode([]rune(dir)) // Claude Code counts and hashes UTF-16 units
	name := make([]byte, len(units))
	var hash int32
	for i, u := range units {
		name[i] = '-'
		if u < 0x80 && isLetterOrDigit(byte(u)) {
			name[i] = byte(u)
		}
		hash = hash*31 + int32(u)
	}
	if len(name) <= longest {
		return string(name)
	}
	return fmt.Sprintf("%s-%s", name[:longest], strconv.FormatInt(abs(int64(hash)), 36))
}

func isLetterOrDigit(b byte) bool {
	return 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9'
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// A charge is one API message, and the step and task it's charged to.
type charge struct {
	owner
	*message
}

// transcripts is what this machine's transcripts hold: each message, charged
// once, and the time from which they hold every message.
type transcripts struct {
	charges []*charge
	// completeFrom is when the oldest session Claude Code deletes by age was
	// last written (sessionWritten). It deletes a session, its subagents'
	// transcripts with it, once the session's own transcript has gone unwritten
	// for cleanupPeriodDays, so every message sent since then is here. With no
	// such session, it's when the scan ran: there's no telling.
	completeFrom time.Time
	unread       int // the lines that didn't read
}

// scanTranscripts charges every message in the transcripts under dir, each
// once, to the owner of its folder in owners.
func scanTranscripts(dir string, owners map[string]owner) (transcripts, error) {
	s := costScan{transcripts: transcripts{completeFrom: time.Now()}}
	folders, err := os.ReadDir(dir)
	if err != nil {
		return transcripts{}, err
	}
	for _, f := range folders {
		if !f.IsDir() {
			continue
		}
		o, ok := owners[f.Name()]
		if !ok {
			o = owner{step: stepOther}
		}
		if err := s.folder(filepath.Join(dir, f.Name()), o); err != nil {
			return transcripts{}, err
		}
	}
	return s.transcripts, nil
}

// costScan is the transcripts read so far, with their messages, so a message
// Claude Code wrote more than once counts once.
type costScan struct {
	transcripts
	messages messages
}

// folder charges the sessions in a transcript folder to its owner o: its main
// sessions, then their subagents. In a worker's folder, each subagent is
// charged to its own step (subagentStep), which needs the main sessions read
// first: they show which Agent calls a skill made.
func (s *costScan) folder(dir string, o owner) error {
	skillAgents := map[string]string{}  // the step of each Agent call a skill made, by the call's ID
	sessionOwners := map[string]owner{} // who each main session is charged to, by its ID
	mains, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	for _, path := range mains {
		so := o
		if o.step == stepLead {
			var err error
			if so.project, err = leadProject(path); err != nil {
				return err
			}
		}
		sessionOwners[strings.TrimSuffix(filepath.Base(path), ".jsonl")] = so
		var run skillRun
		err := s.read(path, func(l transcriptLine) {
			s.charge(so, l)
			if o.step == stepWorker {
				for _, u := range l.toolUses() {
					run.follow(u, skillAgents)
				}
			}
		})
		if err != nil {
			return err
		}
		if err := s.sessionWritten(path); err != nil {
			return err
		}
	}
	agents, _ := filepath.Glob(filepath.Join(dir, "*", "subagents", "agent-*.jsonl"))
	for _, path := range agents {
		// A subagent's transcript is at <session ID>/subagents/agent-<id>.jsonl.
		sessionID := filepath.Base(filepath.Dir(filepath.Dir(path)))
		so, ok := sessionOwners[sessionID]
		if !ok {
			so = o // its session's own transcript is gone
		}
		ao, err := subagentOwner(path, so, skillAgents)
		if err != nil {
			return err
		}
		if err := s.read(path, func(l transcriptLine) { s.charge(ao, l) }); err != nil {
			return err
		}
	}
	return nil
}

// leadProject is the project a lead's session at path belongs to: the one in
// its name, "lead-<project>", which crew lead gives a lead for one project. A
// lead for every project is named "lead", and a session with no name is no
// project's. A session renamed later keeps its first name.
func leadProject(path string) (string, error) {
	var title string
	_, err := scanLines(path, `"type":"custom-title"`, func(l transcriptLine) bool {
		title = l.CustomTitle
		return l.Type != "custom-title" // keep reading past a line that only mentions one; stop at the first title
	})
	project, named := strings.CutPrefix(title, leadNamePrefix)
	if !named {
		project = ""
	}
	return project, err
}

// charge charges the message on line l to o, unless it was charged already.
func (s *costScan) charge(o owner, l transcriptLine) {
	if m, isNew := s.messages.add(l); isNew {
		s.charges = append(s.charges, &charge{o, m})
	}
}

// read calls f with each assistant line of the transcript at path, in order.
func (s *costScan) read(path string, f func(transcriptLine)) error {
	unread, err := scanLines(path, `"type":"assistant"`, func(l transcriptLine) bool {
		if l.Type == "assistant" {
			f(l)
		}
		return true
	})
	s.unread += unread
	return err
}

// sessionWritten takes the transcripts to be complete only from when the
// session at path was last written, if Claude Code deletes it by age: if it
// ran only from the command line. Claude Code keeps a session started or last
// continued in Claude Desktop or Cowork at any age, and an empty transcript
// too, so those don't count.
func (s *costScan) sessionWritten(path string) error {
	ran := false // whether every line that says how the session ran says the command line
	_, err := scanLines(path, `"entrypoint":`, func(l transcriptLine) bool {
		ran = l.Entrypoint == "cli" || l.Entrypoint == "sdk-cli"
		return ran
	})
	if err != nil || !ran {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.ModTime().Before(s.completeFrom) {
		s.completeFrom = info.ModTime()
	}
	return nil
}

// A tool call of the model's: its ID, the tool, and what it was given.
type toolUse struct {
	ID, Name string
	Input    json.RawMessage
}

// toolUses is the tool calls an assistant line holds.
func (l transcriptLine) toolUses() []toolUse {
	if !bytes.Contains(l.Message.Content, []byte(`"tool_use"`)) {
		return nil // most lines are text or thinking: no need to decode them
	}
	var blocks []struct {
		Type string
		toolUse
	}
	json.Unmarshal(l.Message.Content, &blocks)
	var uses []toolUse
	for _, b := range blocks {
		if b.Type == "tool_use" {
			uses = append(uses, b.toolUse)
		}
	}
	return uses
}

// skillRun picks out, in a worker's session, the Agent calls that may be a
// skill's. A Skill call to /simplify or /security-review opens a window. It
// stays open until the first Agent call, then for as long as Agent calls come
// one after another, and closes at the next other tool call: a skill starts
// its agents together. Agents the worker starts in that window are no skill's;
// subagentStep tells them apart, as a skill starts only built-in agents.
//
// For example, in the calls Skill(simplify), Agent, Agent, Bash, Agent, the
// first two Agent calls are simplify's. The Bash call closes the window, so
// the last one is the worker's own.
type skillRun struct {
	step          string // the step of the skill whose window is open, or ""
	agentsStarted bool   // an Agent call has come since the Skill call
}

// follow takes the session's next tool call, u, and records in agents the
// step of an Agent call made while a skill's window is open.
func (r *skillRun) follow(u toolUse, agents map[string]string) {
	switch {
	case u.Name == "Skill":
		var in struct{ Skill string }
		json.Unmarshal(u.Input, &in)
		r.step, r.agentsStarted = skillSteps[in.Skill], false
	case (u.Name == "Agent" || u.Name == "Task") && r.step != "":
		agents[u.ID], r.agentsStarted = r.step, true
	case r.agentsStarted:
		r.step = "" // any other tool call, after the skill's agents, closes the window
	}
}

// subagentOwner is who the subagent whose transcript is at path is charged to,
// when it ran in a folder owned by o: its step (subagentStep), and o's task and
// project. A brief review is charged to the task whose file its prompt names
// instead, with that task's project, wherever it ran: a lead or a goal lead
// gives it the file's path and nothing else.
func subagentOwner(path string, o owner, skillAgents map[string]string) (owner, error) {
	step := subagentStep(path, o.step, skillAgents)
	if step != stepBriefReview {
		return owner{step: step, task: o.task, project: o.project}, nil
	}
	prompt, err := firstPrompt(path)
	if err != nil {
		return owner{}, err
	}
	if m := briefTask.FindStringSubmatch(prompt); m != nil {
		return owner{step: step, task: m[1] + "/" + m[2], project: m[1]}, nil
	}
	return owner{step: step, project: o.project}, nil
}

// briefTask is the task file a brief reviewer's prompt names, under whichever
// home it ran in: ".../projects/<project>/tasks/<task ID>.md".
var briefTask = regexp.MustCompile(`/projects/([^/\s]+)/tasks/([^/\s]+)\.md`)

// firstPrompt is the text of the first prompt in the transcript at path. Claude
// Code writes tool results and its own notices as user lines too, but only a
// prompt as plain text.
func firstPrompt(path string) (string, error) {
	var prompt string
	_, err := scanLines(path, `"type":"user"`, func(l transcriptLine) bool {
		return l.Type != "user" || json.Unmarshal(l.Message.Content, &prompt) != nil
	})
	return prompt, err
}

// subagentStep is the step the subagent whose transcript is at path is charged
// to, when it ran in a folder charged to folderStep. A brief review is its own
// step, wherever it ran. In a worker's folder, a built-in agent started in a
// skill's window is charged to the skill's step (any other kind is the
// worker's own), one crew has the worker start to that step, and any other to
// a step named by its agent. A lead's or goal lead's other agents are charged
// to a step for them, and any other folder's to the folder's step.
func subagentStep(path, folderStep string, skillAgents map[string]string) string {
	meta := subagentOf(path)
	switch {
	// plan-reviewer is the brief reviewer's name before 2026-11-17. Drop it
	// after 2026-12-17, when Claude Code's 30-day cleanup has removed those
	// transcripts.
	case meta.AgentType == "brief-reviewer" || meta.AgentType == "plan-reviewer":
		return stepBriefReview
	case folderStep != stepWorker:
		return cmp.Or(leadAgentSteps[folderStep], folderStep)
	case meta.IsBuiltIn && skillAgents[meta.ToolUseID] != "":
		return skillAgents[meta.ToolUseID]
	case agentSteps[meta.AgentType] != "":
		return agentSteps[meta.AgentType]
	}
	return cmp.Or(meta.AgentType, "unnamed agent")
}

// subagentMeta is what Claude Code records of a subagent beside its
// transcript: its agent, whether that's one of Claude Code's own, and the tool
// call that started it.
type subagentMeta struct {
	AgentType, ToolUseID string
	IsBuiltIn            bool
}

// subagentOf is the subagent whose transcript is at path, or nothing when
// Claude Code recorded nothing of it.
func subagentOf(path string) subagentMeta {
	var meta subagentMeta
	if b, err := os.ReadFile(strings.TrimSuffix(path, ".jsonl") + ".meta.json"); err == nil {
		json.Unmarshal(b, &meta)
	}
	return meta
}

// costReport is what the steps cost over a range of days, and what they cost
// each task that finished in it.
type costReport struct {
	project      string    // the project the report is of, or "" for every project
	from, to     time.Time // the first and last day
	completeFrom time.Time // from when this machine's transcripts hold every message
	steps        map[string]float64
	total        float64
	unpriced     map[string]int // the tokens sent in the range of each model there's no rate for
	rated        []string       // the models priced, for the rates the report gives
	// What each task the medians count cost in each step it ran, and in all.
	perTask    map[string][]float64
	taskTotals []float64
	leftOut    leftOut
	// With a project: the spend in the range that belongs to no one project,
	// which the report doesn't count, and the tokens of it with no rate.
	noProject         float64
	noProjectUnpriced map[string]int // the tokens of each model there's no rate for
}

// leftOut is the tasks that finished in the range but that the medians leave
// out, by why.
type leftOut struct {
	begunEarly int      // begun before the transcripts are complete
	underWay   int      // under way while another machine ran the crew
	machines   []string // those other machines
	unrated    int      // with a message there's no rate for
	unspent    int      // with nothing spent in the transcripts: its sessions are somewhere else
}

// costsIn is the report on the transcripts from the first day to the last,
// both included. Its totals count what was sent in the range. Its medians count
// all that each of the wholeTasks spent, whenever it was sent. For a project,
// the report counts only what belongs to it, and its tasks.
func costsIn(ts transcripts, tasks map[string]Task, elsewhere []tenure, project string, from, to time.Time) (costReport, error) {
	end := to.AddDate(0, 0, 1)
	r := costReport{project: project, from: from, to: to, completeFrom: ts.completeFrom,
		steps: map[string]float64{}, unpriced: map[string]int{}, noProjectUnpriced: map[string]int{}, perTask: map[string][]float64{}}
	if project != "" {
		own := map[string]Task{}
		for id, t := range tasks {
			if strings.HasPrefix(id, project+"/") {
				own[id] = t
			}
		}
		tasks = own
	}
	for _, c := range ts.charges {
		if c.at.Before(from) || !c.at.Before(end) {
			continue
		}
		if project != "" && c.project != project {
			// Another project's spend is ignored. Only spend that's no
			// project's is reported, as left out.
			if c.project == "" {
				if cost, ok := r.price(c); ok {
					r.noProject += cost
				} else {
					r.noProjectUnpriced[c.model] += c.usage.total()
				}
			}
			continue
		}
		if cost, ok := r.price(c); ok {
			r.steps[c.step] += cost
			r.total += cost
		} else {
			r.unpriced[c.model] += c.usage.total()
		}
	}
	whole, leftOut, err := wholeTasks(tasks, elsewhere, ts.completeFrom, from, end)
	if err != nil {
		return costReport{}, err
	}
	for _, c := range ts.charges {
		if spend := whole[c.task]; spend != nil {
			if cost, ok := r.price(c); ok {
				spend.steps[c.step] += cost
			} else {
				spend.unrated = true
			}
		}
	}
	for _, spend := range whole {
		switch {
		case spend.unrated:
			leftOut.unrated++
		case len(spend.steps) == 0:
			leftOut.unspent++
		default:
			total := 0.0
			for step, cost := range spend.steps {
				r.perTask[step] = append(r.perTask[step], cost)
				total += cost
			}
			r.taskTotals = append(r.taskTotals, total)
		}
	}
	r.leftOut = leftOut
	slices.Sort(r.rated)
	return r, nil
}

// price is what a message cost, at its model's rate, which the report then
// lists. ok is false when there's no rate for the model.
func (r *costReport) price(c *charge) (cost float64, ok bool) {
	rt, ok := rateOf(c.model, c.usage)
	if !ok {
		return 0, false
	}
	if !slices.Contains(r.rated, c.model) {
		r.rated = append(r.rated, c.model)
	}
	return rt.dollars(c.usage), true
}

// taskSpend is what a task cost, by step, and whether a message of its has no
// rate, which leaves its cost unknown.
type taskSpend struct {
	steps   map[string]float64
	unrated bool
}

// wholeTasks are the tasks that finished (finishOf) from one time to another
// whose spend this machine's transcripts hold whole, by task ID
// ("<project>/<task>"), each with nothing spent yet, and how many it left out.
// A task begun before the transcripts are complete may have lost sessions to
// Claude Code's age cleanup, and one under way while another machine ran the
// crew has sessions there. Spend that goes missing any other way, such as a
// brief review a lead ran off the host, it can't see.
func wholeTasks(tasks map[string]Task, elsewhere []tenure, completeFrom, from, to time.Time) (map[string]*taskSpend, leftOut, error) {
	whole, left := map[string]*taskSpend{}, leftOut{}
	for id, t := range tasks {
		finish, err := finishOf(t)
		if err != nil {
			return nil, leftOut{}, fmt.Errorf("%s: %w", id, err)
		}
		if finish.At.Before(from) || !finish.At.Before(to) {
			continue
		}
		// A task with no created date is zero, so it counts as begun early.
		created, _ := time.Parse(time.RFC3339, t.Get("created"))
		// The machines that ran the crew while the task was under way.
		var during []string
		for _, e := range elsewhere {
			if e.during(created, latestFinish(finish, e)) {
				during = append(during, e.holder)
			}
		}
		switch {
		case created.Before(completeFrom):
			left.begunEarly++
		case len(during) > 0:
			left.underWay++
			left.machines = append(left.machines, during...)
		default:
			whole[id] = &taskSpend{steps: map[string]float64{}}
		}
	}
	return whole, left, nil
}

// latestFinish is the latest a task's finish can be, as another machine's
// tenure sees it. A finish crew recorded when it happened has its zone. One
// crew migrate read from the Log (its records are by "crew migrate") has only
// the clock time of the machine that held the lease, read on the migrating
// machine's clock. If the other machine wrote it, it's the same clock time in
// that machine's zone, which its tenure's start carries.
func latestFinish(finish Record, other tenure) time.Time {
	at := finish.At
	if finish.By != "crew migrate" {
		return at
	}
	y, mo, d := at.Date()
	there := time.Date(y, mo, d, at.Hour(), at.Minute(), 0, 0, other.from.Location())
	if there.After(at) {
		return there
	}
	return at
}

// finishOf is the change of status that finished the task, or a zero Record if
// it isn't finished: its last to merged or done. A spike a driver ran, the only
// task that's ever reported, finished when it reported: dismissing its report
// takes no work. One that was done before a driver took it on had finished by
// then.
func finishOf(t Task) (Record, error) {
	if st := t.Status(); !st.Delivered() && st != Reported {
		return Record{}, nil
	}
	changes, err := t.StatusHistory()
	if err != nil {
		return Record{}, err
	}
	// The first, since a spike set back to reported after an abandon reports
	// nothing new.
	reported := slices.IndexFunc(changes, func(r Record) bool { return r.StatusChanged().To == Reported })
	switch {
	case reported < 0:
		finish, _ := lastChange(changes, Status.Delivered)
		return finish, nil
	case reported > 0 && changes[reported-1].StatusChanged().To == Done:
		return changes[reported-1], nil
	}
	return changes[reported], nil
}

// print writes the report: a row for each step, with its total, its share of
// all spend and its median per task, then which tasks the medians count, how
// far back the data goes, what wasn't priced and the rates used.
func (r costReport) print(w io.Writer) {
	fmt.Fprintf(w, "Spend from %s to %s, at API rates, from this machine's transcripts:\n\n",
		r.from.Format("2006-01-02"), r.to.Format("2006-01-02"))
	if r.project != "" {
		fmt.Fprintf(w, "Only project %s's: its tasks, goal leads and gardener, and the sessions of leads started for it alone and their agents.\n\n", r.project)
	}
	// A step has a row when something was spent on it in the range, or it has
	// a median.
	var agents []string
	for _, name := range slices.Concat(slices.Collect(maps.Keys(r.steps)), slices.Collect(maps.Keys(r.perTask))) {
		if !slices.Contains(taskSteps, name) && !slices.Contains(sharedSteps, name) && !slices.Contains(agents, name) {
			agents = append(agents, name)
		}
	}
	slices.Sort(agents)
	// A row's median, and how many tasks it's over, show only when there are any.
	row := func(name string, total float64, perTask []float64) []string {
		cells := []string{name, formatDollars(total), r.share(total)}
		if len(perTask) > 0 {
			cells = append(cells, strconv.Itoa(len(perTask)), formatDollars(median(perTask)))
		}
		return cells
	}
	var rows [][]string
	for _, group := range [][]string{slices.Concat(taskSteps, agents), sharedSteps} {
		var groupRows [][]string
		for _, name := range group {
			total, spent := r.steps[name]
			if perTask := r.perTask[name]; spent || len(perTask) > 0 {
				groupRows = append(groupRows, row(name, total, perTask))
			}
		}
		if len(rows) > 0 && len(groupRows) > 0 {
			rows = append(rows, nil)
		}
		rows = append(rows, groupRows...)
	}
	rows = append(rows, nil, row("All", r.total, r.taskTotals))
	printTable(w, [][2]string{{"", "step"}, {"", "total"}, {"", "share"}, {"", "tasks"}, {"median", "per task"}}, rows)

	if r.project != "" {
		fmt.Fprintf(w, "\nLeft out, as it's no one project's: %s, from leads for every project, lead sessions with no project in their name, and sessions outside crew.", formatDollars(r.noProject))
		fmt.Fprintln(w)
		for _, model := range slices.Sorted(maps.Keys(r.noProjectUnpriced)) {
			fmt.Fprintf(w, "Not priced there, as there's no rate for it: %s, %s tokens.\n", model, thousands(r.noProjectUnpriced[model]))
		}
	}
	fmt.Fprintln(w, "\nA step's median is over the tasks that merged or were done in the range and ran that step. It counts all a task spent, before the range too.")
	fmt.Fprintf(w, "It counts only tasks this machine's transcripts hold whole: those begun since %s, from when they're complete, and not under way while another machine ran the crew.",
		r.completeFrom.Local().Format(logTime))
	if left := r.leftOut.reasons(); len(left) > 0 {
		fmt.Fprintf(w, " Left out: %s.", andList(left))
	}
	fmt.Fprintln(w)
	if r.from.Before(r.completeFrom) {
		fmt.Fprintf(w, "\nThis machine's transcripts are complete only from %s: older sessions may have been deleted.\n", r.completeFrom.Local().Format(logTime))
	}
	for _, model := range slices.Sorted(maps.Keys(r.unpriced)) {
		fmt.Fprintf(w, "Not priced, as there's no rate for it: %s, %s tokens.\n", model, thousands(r.unpriced[model]))
	}
	fmt.Fprintf(w, "\nAnthropic's API rates of %s, in dollars per million tokens of input, output and cache reads:\n", ratesDate)
	for _, model := range r.rated {
		m := apiRates[model]
		fmt.Fprintf(w, "  %s: %s\n", model, m.usual)
		if m.long != nil {
			fmt.Fprintf(w, "  %s, for a prompt over %s tokens: %s\n", model, thousands(longPrompt), m.long)
		}
	}
	fmt.Fprintln(w, "A cache write costs 1.25 times input when it's kept for five minutes, and twice input for an hour.")
}

// reasons says how many tasks were left out for each reason there is.
func (l leftOut) reasons() []string {
	var reasons []string
	if l.begunEarly > 0 {
		reasons = append(reasons, fmt.Sprintf("%d begun before then", l.begunEarly))
	}
	if l.underWay > 0 {
		reasons = append(reasons, fmt.Sprintf("%d under way while %s ran the crew", l.underWay, orList(slices.Compact(slices.Sorted(slices.Values(l.machines))))))
	}
	if l.unrated > 0 {
		reasons = append(reasons, fmt.Sprintf("%d with a message there's no rate for", l.unrated))
	}
	if l.unspent > 0 {
		reasons = append(reasons, fmt.Sprintf("%d with nothing spent in this machine's transcripts", l.unspent))
	}
	return reasons
}

// share is the part of all spend that dollars is, as a person needs it: "61%",
// or "5.8%" under 10%.
func (r costReport) share(dollars float64) string {
	if r.total == 0 {
		return "-"
	}
	percent := 100 * dollars / r.total
	if percent < 10 {
		return decimal(percent) + "%"
	}
	return strconv.Itoa(int(math.Round(percent))) + "%"
}

// formatDollars is an amount as a person needs it: "$1,675", or "$4.27" under $10.
func formatDollars(x float64) string {
	if x < 10 {
		return fmt.Sprintf("$%.2f", x)
	}
	return "$" + thousands(int(math.Round(x)))
}
