package main

// crew costs: what each step of crew's process cost over a range of days, at
// API rates. What a task's calls spent is on record. All other spend is read
// from this machine's Claude Code transcripts.

import (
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

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// The rows spend is charged to, besides those of the steps that make a task's
// calls (callingSteps).
const (
	// What a task's worktree holds besides its steps' calls, such as a session
	// a person started there.
	stepWorktree = "Other worktree sessions"
	// All that's spent in the worktree of a task begun before crew ran tasks in
	// steps (ranOnlyInSteps), and on its later calls: no record says what its
	// earlier sessions were for.
	stepBeforeSteps = "Tasks begun before steps"
	stepLead        = "Lead sessions"
	stepGoalLead    = "Goal-lead sessions"
	stepGardener    = "Gardener"
	// The agents a lead or goal lead starts, apart from brief reviews.
	stepLeadAgents     = "Lead's agents"
	stepGoalLeadAgents = "Goal leads' agents"
	stepOther          = "Other Claude Code sessions"
)

// The report lists a task's rows, then those of the spend that's no task's.
var (
	taskSteps   = slices.Concat([]string{stepBriefReview}, callingSteps, []string{stepWorktree, stepBeforeSteps})
	sharedSteps = []string{stepLead, stepLeadAgents, stepGoalLead, stepGoalLeadAgents, stepGardener, stepOther}
)

// leadAgentSteps are the steps of a lead's and a goal lead's agents, by the step
// of their session.
var leadAgentSteps = map[string]string{stepLead: stepLeadAgents, stepGoalLead: stepGoalLeadAgents}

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
over the tasks that finished then. For every
project, or only P's, with how much spend
that's no one project's it left out. What the
tasks' calls spent is on record, whichever
machine made them. The rest is read from this
machine's Claude Code transcripts, and Claude Code
deletes old ones (cleanupPeriodDays)`,
	})
}

// crew costs [--project P] [--from YYYY-MM-DD] [--to YYYY-MM-DD]
//
// Prints what each step cost from the first day to the last, both included and
// in local time (the last 7 days by default), and its median per task over the
// tasks that finished then. With --project, only the spend that belongs to that
// project: unlike other commands, a bare crew costs never takes a default
// project, so it always reports every project. It only reads, so it needs no
// lock and runs on any machine, from the ledger and the transcripts that
// machine has.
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
	owners, err := c.spendOwners()
	if err != nil {
		return err
	}
	spent, err := scanSpend(claudeTranscripts(), owners)
	if err != nil {
		return err
	}
	elsewhere, err := c.tenuresElsewhere()
	if err != nil {
		return err
	}
	if spent.unread > 0 {
		warn("%d transcript lines didn't read, and aren't counted: a session may be writing them", spent.unread)
	}
	r, err := costsIn(spent, owners.tasks, elsewhere, project, from, to)
	if err != nil {
		return fail("%v", err)
	}
	r.print(os.Stdout)
	return nil
}

// owner is who spend is charged to: a step, its task when it has one, as
// "<project>/<task ID>", and the project it belongs to, or "" when it belongs to
// no one project.
type owner struct{ step, task, project string }

// spendOwners is who crew's spend is charged to, and the tasks in the ledger.
type spendOwners struct {
	// folders has the owner of each folder Claude Code keeps crew's transcripts
	// in. A folder not listed is no part of crew's.
	folders map[string]owner
	// sessions has the calls each session of the tasks' steps ran, oldest first.
	// What one sent is the call's, whatever folder its transcript is in.
	sessions map[string][]ownedCall
	tasks    map[string]Task // by the name their owners give them
}

func (c *Crew) spendOwners() (spendOwners, error) {
	projects, err := c.ledgerProjects("")
	if err != nil {
		return spendOwners{}, err
	}
	// A lead's sessions belong to a project by their titles (leadProject).
	o := spendOwners{map[string]owner{transcriptFolder(c.path("lead")): {step: stepLead}}, map[string][]ownedCall{}, map[string]Task{}}
	for _, p := range projects {
		o.folders[transcriptFolder(gardenerCheckout(p))] = owner{step: stepGardener, project: p.Name}
		for _, g := range c.goals(p.Name) {
			o.folders[transcriptFolder(goalCheckout(p, g))] = owner{step: stepGoalLead, project: p.Name}
		}
		for _, t := range c.tasks(p.Name) {
			records, err := t.Records()
			if err != nil {
				return spendOwners{}, fail("%s/%s: %v", p.Name, t.ID(), err)
			}
			worktree := owner{step: stepWorktree, task: p.Name + "/" + t.ID(), project: p.Name}
			inSteps := ranOnlyInSteps(records)
			if !inSteps {
				worktree.step = stepBeforeSteps
			}
			o.tasks[worktree.task] = t
			o.folders[transcriptFolder(p.taskWorktree(t))] = worktree
			for _, call := range stepCalls(records) {
				by := worktree
				if inSteps {
					by.step = call.step
				}
				o.sessions[call.session] = append(o.sessions[call.session], ownedCall{call, by})
			}
		}
	}
	return o, nil
}

// ownedCall is a call of a task's step, and who it's charged to.
type ownedCall struct {
	stepCall
	by owner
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

// A charge is spend on one model, and the step and task it's charged to: an API
// message's, or all that a call spent on the model.
type charge struct {
	owner
	at    time.Time // when the message was sent, or the call was last active
	model string
	agent.Spend
}

// priced is false when nobody knows what the tokens cost. Tokens always cost
// something, so no dollars for them means no price: message.spend gives none for a
// model crew has no rate for, and a record has none for a model Claude Code can't
// price.
func (c charge) priced() bool { return c.Dollars > 0 || c.Tokens() == 0 }

// spend is what the message cost at its model's rate. A model with no rate leaves
// it no dollars, which charge.priced takes for an unknown price.
func (m *message) spend() agent.Spend {
	r, _ := rateOf(m.model, m.usage)
	return agent.Spend{Input: m.usage.Input, CacheWrite: m.usage.CacheWrite, CacheRead: m.usage.CacheRead,
		Output: m.usage.Output, Dollars: r.dollars(m.usage)}
}

// charge charges the message to o.
func (m *message) charge(o owner) charge { return charge{o, m.at, m.model, m.spend()} }

// spending is the spend on record and in this machine's transcripts, each
// message charged once, and the time from which the transcripts hold every
// message.
type spending struct {
	charges []charge
	// completeFrom is when the oldest session Claude Code deletes by age was
	// last written (sessionWritten). It deletes a session, its subagents'
	// transcripts with it, once the session's own transcript has gone unwritten
	// for cleanupPeriodDays, so every message sent since then is here. With no
	// such session, it's when the scan ran: there's no telling.
	completeFrom time.Time
	unread       int // the lines that didn't read
}

// scanSpend charges what the calls in owners have on record, and every
// message in the transcripts under dir that isn't part of that, each once: to
// the call that sent it, or to the owner of its folder.
func scanSpend(dir string, owners spendOwners) (spending, error) {
	s := costScan{spending: spending{completeFrom: time.Now()}, owners: owners, calls: map[string][]*scannedCall{},
		readIn: map[*message]owner{}, sentBy: map[*message]*scannedCall{}}
	for session, calls := range owners.sessions {
		for _, call := range calls {
			s.calls[session] = append(s.calls[session], &scannedCall{ownedCall: call})
		}
	}
	folders, err := os.ReadDir(dir)
	if err != nil {
		return spending{}, err
	}
	for _, f := range folders {
		if !f.IsDir() {
			continue
		}
		o, ok := owners.folders[f.Name()]
		if !ok {
			o = owner{step: stepOther}
		}
		if err := s.folder(filepath.Join(dir, f.Name()), o); err != nil {
			return spending{}, err
		}
	}
	s.chargeAll()
	return s.spending, nil
}

// costScan is the transcripts read so far, with their messages, so a message
// Claude Code wrote more than once counts once.
type costScan struct {
	spending
	owners   spendOwners
	calls    map[string][]*scannedCall // owners.sessions, with what each call spent
	messages messages
	readIn   map[*message]owner        // the owner of the session each was first read in
	sentBy   map[*message]*scannedCall // the call that sent it, for those a call did
}

// scannedCall is a call and what it spent, as the scan works it out.
type scannedCall struct {
	ownedCall
	// inTranscripts is what the messages it sent cost at crew's rates, as far as
	// this machine's transcripts hold them, and lastSent is when it sent the last.
	inTranscripts agent.Usage
	lastSent      time.Time
	charged       agent.Usage // what the report says it spent (shareSpend)
}

// callAt is the call of the session that was under way at a time, or nil when
// none was: a person may go on with a call's session once it has ended.
func (s *costScan) callAt(session string, at time.Time) *scannedCall {
	for _, call := range slices.Backward(s.calls[session]) {
		if at.Before(call.began) {
			continue
		}
		// A record's time leaves out the part of its second.
		if call.end.ID != "" && !at.Before(call.end.At.Add(time.Second)) {
			return nil
		}
		return call
	}
	return nil
}

// sentMessage counts a message the call sent.
func (c *scannedCall) sentMessage(m *message) {
	if c.inTranscripts.Models == nil {
		c.inTranscripts.Models = map[string]agent.Spend{}
	}
	c.inTranscripts.Models[m.model] = c.inTranscripts.Models[m.model].Plus(m.spend())
	if m.at.After(c.lastSent) {
		c.lastSent = m.at
	}
}

// shareSpend works out what each call of a session is charged, from the calls,
// oldest first, so the session's spend counts once.
//
// An agent reports its session's totals as a call ends, and the call's record
// holds those less what the records before it hold (spentAlone). So when a call's
// own record holds nothing, the next one may hold its spend too. That spend comes
// off the next call, and the call that spent it is charged what its transcript
// says.
func shareSpend(session []*scannedCall) {
	var unsaid []*scannedCall // whose spend the next record may hold too
	for _, call := range session {
		recorded := call.ended().Usage
		if !call.ended().Exited || call.recordsNothing() {
			// A stopped call's record may be short, so its transcript comes first.
			call.charged = call.inTranscripts
			if len(call.inTranscripts.Models) == 0 {
				call.charged = recorded
			}
			if call.mayBeInNextRecord() {
				unsaid = append(unsaid, call)
			}
			continue
		}
		call.charged = recorded
		extra := recorded.Total().Tokens() - call.inTranscripts.Total().Tokens() // not the call's own
		for _, earlier := range unsaid {
			if earlier.isIn(extra) {
				call.charged = without(call.charged, earlier.inTranscripts)
				extra -= earlier.inTranscripts.Total().Tokens()
			}
		}
		unsaid = nil
	}
}

// recordsNothing is whether the call's record says nothing of what it spent, or
// it has none.
func (c *scannedCall) recordsNothing() bool { return c.ended().Usage.Total().Tokens() == 0 }

// mayBeInNextRecord is whether the session's next record may hold what the call
// spent: its own holds nothing, and the call exited, or may have. Nobody knows
// whether one did that another driver ended. The agent's totals leave out a call
// that crew stopped before it exited.
func (c *scannedCall) mayBeInNextRecord() bool {
	return c.recordsNothing() && (c.ended().Exited || c.ended().leftByItsDriver())
}

// isIn is whether the next record does hold what the call spent, when extra of
// the record's tokens aren't the next call's own. It does if the call exited. If
// nobody knows whether it did, the record holds it when extra is nearer to what
// the call sent than to none.
func (c *scannedCall) isIn(extra int) bool {
	return c.ended().Exited || extra > c.inTranscripts.Total().Tokens()/2
}

// without is what a record says was spent, less an earlier call's spend from the
// transcripts. The record has Claude Code's dollars and the transcripts crew's
// rates, and both are list prices, but they can differ a little. So what's left of
// a model may come to no dollars while some tokens remain. It's dropped then, or
// the report would take the model for one with no rate (charge.priced).
func without(recorded, earlier agent.Usage) agent.Usage {
	left := agent.Usage{Models: maps.Clone(recorded.Models)}
	for model, spend := range earlier.Models {
		left.Models[model] = left.Models[model].Minus(spend)
		if left.Models[model].Dollars <= 0 {
			delete(left.Models, model)
		}
	}
	return left
}

// charges are what the call spent, all at the time it was last active, so a call
// counts whole in one range.
func (c *scannedCall) charges() []charge {
	at := c.lastSent
	if c.end.ID != "" {
		at = c.end.lastActive()
	}
	var charges []charge
	for model, spent := range c.charged.Models {
		charges = append(charges, charge{c.by, at, model, spent})
	}
	return charges
}

// chargeAll charges each message once all are read: until then, one may still
// turn up in the session of the call that sent it, or with a fuller usage.
func (s *costScan) chargeAll() {
	for _, m := range s.messages.all {
		if call := s.sentBy[m]; call != nil {
			call.sentMessage(m)
		} else {
			s.charges = append(s.charges, m.charge(s.readIn[m]))
		}
	}
	for _, calls := range s.calls {
		shareSpend(calls)
		for _, call := range calls {
			s.charges = append(s.charges, call.charges()...)
		}
	}
}

// folder reads the sessions in a transcript folder with owner o: its main
// sessions, then their subagents.
func (s *costScan) folder(dir string, o owner) error {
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
		session := strings.TrimSuffix(filepath.Base(path), ".jsonl")
		sessionOwners[session] = so
		if err := s.read(path, session, so); err != nil {
			return err
		}
		if err := s.sessionWritten(path); err != nil {
			return err
		}
	}
	agents, _ := filepath.Glob(filepath.Join(dir, "*", "subagents", "agent-*.jsonl"))
	for _, path := range agents {
		// A subagent's transcript is at <session ID>/subagents/agent-<id>.jsonl.
		session := filepath.Base(filepath.Dir(filepath.Dir(path)))
		so, ok := sessionOwners[session]
		if !ok {
			so = o // its session's own transcript is gone
		}
		ao, err := subagentOwner(path, so)
		if err != nil {
			return err
		}
		if err := s.read(path, session, ao); err != nil {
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

// read takes in each message of the transcript at path, which is the session's or
// its subagent's, with owner o.
func (s *costScan) read(path, session string, o owner) error {
	unread, err := scanLines(path, `"type":"assistant"`, func(l transcriptLine) bool {
		if l.Type != "assistant" {
			return true
		}
		m, isNew := s.messages.add(l)
		if isNew {
			s.readIn[m] = o
		}
		if call := s.callAt(session, l.Timestamp); m != nil && call != nil {
			s.sentBy[m] = call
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

// subagentOwner is who the subagent whose transcript is at path is charged to,
// when its session is charged to o: to o too, unless o is a lead or a goal lead,
// whose agents have a step of their own. A brief review is its own step, wherever
// it ran, charged to the task whose file its prompt names, with that task's
// project: a lead or a goal lead gives it the file's path and nothing else.
func subagentOwner(path string, o owner) (owner, error) {
	if agentType(path) != "brief-reviewer" {
		o.step = cmp.Or(leadAgentSteps[o.step], o.step)
		return o, nil
	}
	prompt, err := firstPrompt(path)
	if err != nil {
		return owner{}, err
	}
	if m := briefTask.FindStringSubmatch(prompt); m != nil {
		return owner{step: stepBriefReview, task: m[1] + "/" + m[2], project: m[1]}, nil
	}
	return owner{step: stepBriefReview, project: o.project}, nil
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

// agentType is the agent of the subagent whose transcript is at path, from what
// Claude Code records beside it, or "" when it recorded nothing.
func agentType(path string) string {
	var meta struct{ AgentType string }
	if b, err := os.ReadFile(strings.TrimSuffix(path, ".jsonl") + ".meta.json"); err == nil {
		json.Unmarshal(b, &meta)
	}
	return meta.AgentType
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
	rated        []string       // the models counted that there's a rate for
	// The tasks whose spend in the range is charged to stepBeforeSteps.
	beforeSteps map[string]bool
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
	beforeSteps int      // begun before crew ran tasks in steps
	begunEarly  int      // begun before the transcripts are complete
	underWay    int      // under way while another machine ran the crew
	machines    []string // those other machines
	unrated     int      // with a message there's no rate for
	unspent     int      // with no spend on record or in the transcripts: it's somewhere else
}

// costsIn is the report on the spend in all from the first day to the last,
// both included. Its totals count what was spent in the range. Its medians count
// all that each of the wholeTasks spent, whenever it was sent. For a project,
// the report counts only what belongs to it, and its tasks.
func costsIn(all spending, tasks map[string]Task, elsewhere []tenure, project string, from, to time.Time) (costReport, error) {
	end := to.AddDate(0, 0, 1)
	r := costReport{project: project, from: from, to: to, completeFrom: all.completeFrom,
		steps: map[string]float64{}, unpriced: map[string]int{}, beforeSteps: map[string]bool{}, noProjectUnpriced: map[string]int{}, perTask: map[string][]float64{}}
	if project != "" {
		own := map[string]Task{}
		for id, t := range tasks {
			if strings.HasPrefix(id, project+"/") {
				own[id] = t
			}
		}
		tasks = own
	}
	for _, c := range all.charges {
		if c.at.Before(from) || !c.at.Before(end) {
			continue
		}
		if project != "" && c.project != project {
			// Another project's spend is ignored. Only spend that's no
			// project's is reported, as left out.
			if c.project == "" {
				r.listRate(c.model)
				if c.priced() {
					r.noProject += c.Dollars
				} else {
					r.noProjectUnpriced[c.model] += c.Tokens()
				}
			}
			continue
		}
		if c.step == stepBeforeSteps {
			r.beforeSteps[c.task] = true
		}
		r.listRate(c.model)
		if c.priced() {
			r.steps[c.step] += c.Dollars
			r.total += c.Dollars
		} else {
			r.unpriced[c.model] += c.Tokens()
		}
	}
	whole, leftOut, err := wholeTasks(tasks, elsewhere, all.completeFrom, from, end)
	if err != nil {
		return costReport{}, err
	}
	for _, c := range all.charges {
		if spend := whole[c.task]; spend != nil {
			r.listRate(c.model)
			if c.priced() {
				spend.steps[c.step] += c.Dollars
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

// listRate has the report give the model's rate, when there's one.
func (r *costReport) listRate(model string) {
	if _, ok := apiRates[model]; ok && !slices.Contains(r.rated, model) {
		r.rated = append(r.rated, model)
	}
}

// taskSpend is what a task cost, by step, and whether a message of its has no
// rate, which leaves its cost unknown.
type taskSpend struct {
	steps   map[string]float64
	unrated bool
}

// wholeTasks are the tasks that finished (finishOf) from one time to another
// whose spend the records and this machine's transcripts hold whole, by task ID
// ("<project>/<task>"), each with nothing spent yet, and how many it left out. A
// task begun before crew ran tasks in steps has spend that's no step's. One begun
// before the transcripts are complete may have lost sessions to Claude Code's age
// cleanup, and one under way while another machine ran the crew has sessions
// there. Spend that goes missing any other way, such as a brief review a lead ran
// off the host, it can't see.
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
		records, err := t.Records()
		if err != nil {
			return nil, leftOut{}, fmt.Errorf("%s: %w", id, err)
		}
		// A task with no created date is zero, so it counts as begun early.
		created, _ := time.Parse(time.RFC3339, t.Get("created"))
		// The machines that ran the crew while the task was under way.
		var during []string
		for _, e := range elsewhere {
			if e.during(created, finish.At) {
				during = append(during, e.holder)
			}
		}
		switch {
		case !ranOnlyInSteps(records):
			left.beforeSteps++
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
	fmt.Fprintf(w, "Spend from %s to %s, at API rates:\n\n",
		r.from.Format("2006-01-02"), r.to.Format("2006-01-02"))
	if r.project != "" {
		fmt.Fprintf(w, "Only project %s's: its tasks, goal leads and gardener, and the sessions of leads started for it alone and their agents.\n\n", r.project)
	}
	used := slices.Concat(slices.Collect(maps.Keys(r.steps)), slices.Collect(maps.Keys(r.perTask)))
	taskRows := slices.Concat(taskSteps, droppedSteps(used))
	// A row's median, and how many tasks it's over, show only when there are any.
	row := func(name string, total float64, perTask []float64) []string {
		cells := []string{name, formatDollars(total), r.share(total)}
		if len(perTask) > 0 {
			cells = append(cells, strconv.Itoa(len(perTask)), formatDollars(median(perTask)))
		}
		return cells
	}
	// A step has a row when something was spent on it in the range, or it has
	// a median.
	var rows [][]string
	for _, group := range [][]string{taskRows, sharedSteps} {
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
	fmt.Fprintf(w, "\n%s, %s and the rows that are no task's cover only this machine: they're priced from its transcripts, at the rates below.\n", stepBriefReview, stepWorktree)
	fmt.Fprintln(w, "The other steps' rows cover every machine that ran the crew: they're what the steps' calls have on record, in Claude Code's own dollars. A call that was stopped, or has no spend on record, is priced from its transcript instead, when this machine has it. A call counts whole, on the day it was last active.")
	if n := len(r.beforeSteps); n > 0 {
		fmt.Fprintf(w, "%s is what was spent in the worktrees of %s begun before crew ran tasks in steps: sessions in this machine's transcripts, and any later calls on record. No step's row counts it.\n", stepBeforeSteps, plural(n, "task"))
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

// droppedSteps are the rows in used of steps this crew no longer has, sorted, each
// once. A task's records may name one, and its spend still needs a row. Spend is
// charged only to a step's row or to one listed in taskSteps or sharedSteps, so a
// row that's in neither list is such a step's.
func droppedSteps(used []string) []string {
	dropped := slices.DeleteFunc(slices.Sorted(slices.Values(used)), func(row string) bool {
		return slices.Contains(taskSteps, row) || slices.Contains(sharedSteps, row)
	})
	return slices.Compact(dropped)
}

// reasons says how many tasks were left out for each reason there is.
func (l leftOut) reasons() []string {
	var reasons []string
	if l.beforeSteps > 0 {
		reasons = append(reasons, fmt.Sprintf("%d begun before crew ran tasks in steps", l.beforeSteps))
	}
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
		reasons = append(reasons, fmt.Sprintf("%d with no spend on record or in this machine's transcripts", l.unspent))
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
