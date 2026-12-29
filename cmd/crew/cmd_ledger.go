package main

// The commands that read and write ledger files directly.

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

// The settings crew config lists, in order.
var configKeys = []string{"MAX_WORKERS", "GOAL_MAX_IN_FLIGHT", "BRANCH_PREFIX", "WORK_ROOT", "WORKER_PERMISSION_MODE",
	"WORKER_AUTOCOMPACT_WINDOW", "LEAD_PERMISSION_MODE", "PRE_PR_REVIEW", "PR_MODE", "REPLY_TO_THREADS", "PR_CONVENTIONS", "MAX_REVIEW_ROUNDS", "MAX_CI_FIXES", "AUTO_REVIEWS", "REVIEW_SUMMARY",
	"MAX_PR_LINES", "CODEX_REVIEW", "CODEX_MODEL", "CODEX_MODEL_EFFORT",
	"SENSITIVE_PATHS", "WORKTREE_COPY", "WORKTREE_TOOL", "EVIDENCE_REPO", "GARDENER_LOOKBACK", "GARDENER_MAX_TURNS", "REMOTE", "REPO", "DEFAULT_BRANCH"}

func init() {
	addCommand("config", cmdConfig)
	addHelp(helpEntry{
		section: helpSetup,
		order:   140,
		usage:   `crew config [KEY] [--project P|--task T]`,
		text: `Show effective config, with the project's
overrides, and with --task, the task's
AUTO_REVIEWS. The comments in config/defaults.env
say what each setting does; yours go in
config/crew.env or projects/<p>/project.env.
projects/<p>/worker-settings.json adds to that
project's worker permission rules (it can't remove
a deny rule or change a shipped value). No agent
may edit crew.env, project.env or
worker-settings.json: the user does`,
	})
}

// crew config [KEY] [--project P|--task T]: the effective settings, with the
// overrides of P or the default project (defaultProject), or of T's project,
// with the AUTO_REVIEWS and PRE_PR_REVIEW T's worker reads (the settings a task
// can change).
func cmdConfig(c *Crew, args []string) error {
	key, name, task := "", "", ""
	for len(args) > 0 {
		switch {
		case args[0] == "--project" && len(args) > 1:
			name, args = args[1], args[2:]
		case args[0] == "--task" && len(args) > 1:
			task, args = args[1], args[2:]
		default:
			key, args = args[0], args[1:]
		}
	}
	var t Task
	if task != "" {
		var err error
		if t, err = c.resolveTask(task); err != nil {
			return err
		}
		name = t.Project()
	}
	settings := c.Settings
	name, err := c.scope(name, false)
	if err != nil {
		return err
	}
	if name != "" {
		p, err := c.loadProject(name)
		if err != nil {
			return err
		}
		settings = p.Settings
	}
	if task != "" {
		settings = settings.clone()
		settings["AUTO_REVIEWS"] = t.AutoReviews(settings["AUTO_REVIEWS"])
		settings["PRE_PR_REVIEW"] = t.PrePRReview()
	}
	value := func(k string) string {
		switch k {
		case "CREW_HOME":
			return c.Home
		case "PROJECT":
			return name
		}
		if v, ok := settings[k]; ok {
			return v
		}
		return os.Getenv(k)
	}
	if key != "" {
		fmt.Println(value(key))
		return nil
	}
	fmt.Println("CREW_HOME=" + c.Home)
	if name != "" {
		fmt.Println("PROJECT=" + name)
	}
	for _, k := range configKeys {
		fmt.Printf("%s=%s\n", k, value(k))
	}
	return nil
}

func init() {
	addCommand("list", cmdList)
	addCommand("ls", cmdList)
	addHelp(helpEntry{
		section: helpTasks,
		order:   380,
		usage:   `crew list [--all|--project P] [--status S]`,
		text:    `Compact task list`,
	})
}

// crew list [--all|--project P] [--status S]
func cmdList(c *Crew, args []string) error {
	all, proj, want := false, "", ""
	for len(args) > 0 {
		switch {
		case args[0] == "--all":
			all = true
		case args[0] == "--project" && len(args) > 1:
			proj, args = args[1], args[1:]
		case args[0] == "--status" && len(args) > 1:
			want, args = args[1], args[1:]
		default:
			return usage("crew list [--all|--project P] [--status S]")
		}
		args = args[1:]
	}
	scope, err := c.scope(proj, all)
	if err != nil {
		return err
	}
	for _, t := range c.tasks(scope) {
		st, err := t.readStatus()
		if err != nil {
			warn("%s: %v", t.ID(), err)
		}
		if want != "" && string(st) != want {
			continue
		}
		fmt.Printf("%-14s %-34s %-20s %s\n", cut(t.Project(), 14), cut(t.ID(), 34), st, t.Get("title"))
	}
	return nil
}

// cut is s cut to n characters.
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// A showKind is a kind of ledger file crew show prints and crew path names: its
// type word, the argument after it, if any, whether it takes --project, how to
// find the file, and how crew show prints it, when not as it is on disk. find
// takes both the argument and --project, and each kind uses what it needs.
type showKind struct {
	word, arg string
	project   bool
	find      func(c *Crew, arg, project string) (string, error)
	show      func(path string) (string, error)
}

// showKinds are the kinds crew show takes. The first, task, is what an argument
// with no type word names, as for every command that takes TASK. A type word wins
// over a task whose ID is that word: crew show task goal reaches the task.
var showKinds = []showKind{
	{word: "task", arg: "TASK", find: ledgerKind("tasks"), show: shownTask},
	{word: "proposal", arg: "PROPOSAL", find: ledgerKind("proposals"), show: shownDoc},
	{word: "goal", arg: "GOAL", find: ledgerKind("goals"), show: shownDoc},
	{word: "memory", project: true, find: projectFile("memory.md")},
	{word: "memory-suggestions", project: true, find: projectFile(suggestionsFile), show: shownSuggestions},
	{word: "file", arg: "NAME", find: func(c *Crew, arg, _ string) (string, error) { return c.resolveFile(arg) }},
}

// ledgerKind finds a task, goal or proposal, as resolve does.
func ledgerKind(kind string) func(*Crew, string, string) (string, error) {
	return func(c *Crew, arg, _ string) (string, error) { return c.resolve(kind, arg) }
}

// projectFile finds the project's file of that name, in the project crew memory
// would pick.
func projectFile(name string) func(*Crew, string, string) (string, error) {
	return func(c *Crew, _, project string) (string, error) {
		p, err := c.oneProject(project)
		if err != nil {
			return "", err
		}
		f := c.path("projects", p, name)
		if !isFile(f) {
			return "", fail("%s has no %s yet", p, name)
		}
		return f, nil
	}
}

// synopsis is how to name a file of this kind to crew show or crew path (cmd).
func (k showKind) synopsis(cmd string) string {
	s := "crew " + cmd + " " + k.word
	if k.arg != "" {
		s += " " + k.arg
	}
	if k.project {
		s += " [--project P]"
	}
	return s
}

func init() {
	addCommand("show", cmdShow)
	addHelp(helpEntry{
		section: helpReading,
		order:   10,
		usage:   `crew show [task] TASK`,
		text: `Print a task: a short header, then what it
says and what crew recorded of it, without
HTML comments or empty sections`,
	})
	addHelp(helpEntry{
		section: helpReading,
		order:   20,
		usage:   `crew show proposal PROPOSAL`,
		text:    `Print a proposal, the same way`,
	})
	addHelp(helpEntry{
		section: helpReading,
		order:   30,
		usage:   `crew show goal GOAL`,
		text:    `Print a goal, the same way`,
	})
	addHelp(helpEntry{
		section: helpReading,
		order:   40,
		usage:   `crew show memory [--project P]`,
		text:    `Print the project's memory.md as it is on disk`,
	})
	addHelp(helpEntry{
		section: helpReading,
		order:   50,
		usage:   `crew show memory-suggestions [--project P]`,
		text: `Print the project's memory suggestions, each with
its ID and whether it was kept or declined, and why`,
	})
	addHelp(helpEntry{
		section: helpReading,
		order:   60,
		usage:   `crew show file NAME`,
		text: `Print a file in the home's reports/ or logs/, or a
news/<date>.log, by its name or a unique part of it`,
	})
}

// crew show [TYPE] ARG: a task, goal or proposal without what only its file
// needs (shown.go), or another ledger file as it is on disk.
func cmdShow(c *Crew, args []string) error {
	k, path, err := c.ledgerFile("show", args)
	if err != nil {
		return err
	}
	if k.show != nil {
		out, err := k.show(path)
		fmt.Print(out)
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(os.Stdout, f)
	return err
}

func init() {
	addCommand("path", cmdPath)
	addHelp(helpEntry{
		section: helpReading,
		order:   70,
		usage:   `crew path ...`,
		text:    `Print the path of the file crew show reads`,
	})
}

// crew path [TYPE] ARG: the path of the file crew show reads.
func cmdPath(c *Crew, args []string) error {
	_, path, err := c.ledgerFile("path", args)
	if err != nil {
		return err
	}
	fmt.Println(path)
	return nil
}

// ledgerFile is the file args name for crew show or crew path (cmd), and its
// kind: a type word from showKinds and what follows it, or a task.
func (c *Crew) ledgerFile(cmd string, args []string) (showKind, string, error) {
	if len(args) == 0 {
		var words []string
		for _, k := range showKinds {
			words = append(words, k.word)
		}
		return showKind{}, "", usage("crew " + cmd + " [" + strings.Join(words, "|") + "] … (see 'crew help')")
	}
	k := showKinds[0] // task
	if i := slices.IndexFunc(showKinds, func(kind showKind) bool { return kind.word == args[0] }); i >= 0 {
		k, args = showKinds[i], args[1:]
	}
	var project string
	flags := map[string]*string{}
	if k.project {
		flags["--project"] = &project
	}
	arg, err := parseText(args, flags, k.synopsis(cmd))
	if err != nil {
		return showKind{}, "", err
	}
	if given, takes := arg != "", k.arg != ""; given != takes {
		return showKind{}, "", usage(k.synopsis(cmd))
	}
	path, err := k.find(c, arg, project)
	return k, path, err
}

func init() {
	addCommand("find", cmdFind)
	addHelp(helpEntry{
		section: helpTasks,
		order:   390,
		usage:   `crew find TASK`,
		text:    `Print the resolved task id`,
	})
}

func cmdFind(c *Crew, args []string) error {
	if len(args) == 0 {
		return usage("crew find TASK")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	fmt.Println(t.ID())
	return nil
}

func init() {
	addCommand("get", cmdGet)
	addHelp(helpEntry{
		section: helpTasks,
		order:   400,
		usage:   `crew get TASK KEY`,
		text:    `Read a front-matter field`,
	})
}

func cmdGet(c *Crew, args []string) error {
	if len(args) == 0 {
		return usage("crew get TASK KEY")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	if len(args) < 2 || args[1] == "" {
		return fail("key required")
	}
	if s := t.stepStatus(); args[1] == "status" && s.driven {
		if s.err != nil {
			return fail("%s: %v", t.ID(), s.err)
		}
		fmt.Println(s.status)
		return nil
	}
	if v, ok := t.Lookup(args[1]); ok {
		fmt.Println(v)
	}
	return nil
}

func init() {
	addCommand("set", cmdSet)
	addHelp(helpEntry{
		section: helpTasks,
		order:   410,
		usage:   `crew set TASK KEY VALUE... [--project P]`,
		text: `Write a front-matter field (not status pr-open:
crew hand-over sets that). TASK can be a
proposal's file; an accepted one keeps its task.
go_ahead "OTHER... STATUS": crew tick dispatches
the ready TASK once each OTHER is pr-open, merged
or done.
In go_ahead and depends_on, a task in another
project is PROJECT/TASK. effort (low, medium,
high, xhigh or max) is what the task's worker
runs at; empty means your own setting`,
	})
}

// crew set TASK KEY VALUE... [--project P]: TASK can also be a proposal's file,
// by its path, since resolve finds a proposal by ID only when asked for
// proposals. Each kind runs its own checks.
func cmdSet(c *Crew, args []string) error {
	const use = "crew set TASK KEY VALUE... [--project P]"
	project, args, err := takeProject(args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return usage(use)
	}
	f, err := c.resolveInProject("tasks", args[0], project)
	if err != nil {
		return err
	}
	if len(args) < 2 || args[1] == "" {
		return fail("key required")
	}
	// Trimmed once, so the checks see what Lookup will read back.
	key, value := args[1], strings.TrimSpace(strings.Join(args[2:], " "))
	// Checked with the lock held, so the task can't change between the checks
	// and the write: a go-ahead is only for a task that is ready.
	if err := c.lock(); err != nil {
		return err
	}
	d := Doc{f}
	if isProposal(f) {
		err = Proposal{d}.CheckSet(key, value)
	} else {
		value, err = c.checkTaskSet(Task{d}, key, value)
	}
	if err != nil {
		return err
	}
	switch {
	case key == "status" && isProposal(f): // a proposal has no go-ahead to end
		err = d.setStatus(value)
	case key == "status":
		err = Task{d}.SetStatus(Status(value), "crew set")
	case key == "base":
		err = c.giveBase(Task{d}, "crew set", value)
	default:
		err = d.Set(key, value)
	}
	if err != nil {
		return err
	}
	// A lead hears the statuses crew's sessions set; crew tick reports its own.
	if key == "status" && !isProposal(f) && inWorkerOrGoalLead() {
		c.recordNews(taskProjectDir(Task{d}), d.ID()+": "+statusLogged+value)
	}
	d.Touch()
	c.commit("set " + d.ID() + " " + key)
	return nil
}

// checkTaskSet is the value crew set records for a task's key, or a refusal.
func (c *Crew) checkTaskSet(t Task, key, value string) (string, error) {
	// crew new ties a spike to its draft's item with a record in the draft's
	// records, which can't be taken back. So the draft can't change after.
	if r, ok := linkRules(key); ok && r.linkTo == Draft {
		return "", fail("a %s's %s is set when crew new opens it, with the item still to learn it answers, so it can't change: "+
			"open another with crew new --kind %s --%s DRAFT --answers ITEM", r.kind, key, r.kind, key)
	}
	// An empty value clears the key. crew ready refuses a task whose kind needs
	// one it cleared.
	if value != "" {
		var err error
		if value, err = c.checkValue(t.Project(), key, value); err != nil {
			return "", err
		}
	}
	if key == "status" && t.stepStatus().driven {
		return value, checkSetDriven(t, Status(value))
	}
	// done means a spike's conclusion is recorded, which crew hand-over checks.
	if key == "status" && Status(value) == Done {
		return "", fail("only crew hand-over sets done, once the spike's conclusion is recorded: crew hand-over %s", t.ID())
	}
	if key == "status" && Status(value) == Reported {
		return "", fail("nobody sets reported: a spike is reported once its driver has its conclusion, until crew dismiss %s", t.ID())
	}
	if key == "status" && Status(value) == PROpen {
		return "", fail("use crew hand-over %s: it checks the evidence, the risk tier and the security review before the PR goes to the user", t.ID())
	}
	if err := c.checkStacks(t, key, value); err != nil {
		return "", err
	}
	if key == "go_ahead" && value != "" {
		return c.checkGoAhead(t, value)
	}
	if key == "depends_on" {
		return c.withoutDelivered(t, value), nil
	}
	return value, nil
}

// checkSetDriven refuses a status crew set can't give t, a driven task.
func checkSetDriven(t Task, s Status) error {
	records, err := t.Records()
	if err != nil {
		return err
	}
	takes, refusal := takenByHand(t, records)
	if slices.Contains(takes, s) {
		return nil
	}
	return refusal
}

// takenByHand are the statuses crew set can give t, a driven task, and the refusal
// of any other. crew set abandons such a task, and takes an abandon back until the
// driver has made the last move for it. It also marks as merged a task that's with
// the user and has no PR for crew sync to see merged.
func takenByHand(t Task, records []Record) (takes []Status, refusal error) {
	id, now, stepGives := t.ID(), statusFromRecords(records).status, statusOfStep(records)
	// The driver's last move puts the task in a step whose own status is a finished one.
	lastMoveMade := stepGives.status.Finished()
	noPR := t.PR() == "" && t.Get("pr_mode") == "none"
	only := fmt.Sprintf("%s's step makes it '%s', so crew set can only abandon it", id, now)
	abandon := []Status{Abandoned}
	switch {
	case now == Abandoned && stepGives.err != nil:
		return abandon, fail("%s was abandoned, and crew can't tell which status to take it back to: %v", id, stepGives.err)
	case now == Abandoned && !lastMoveMade:
		return []Status{Abandoned, stepGives.status},
			fail("%s was '%s' when it was abandoned, so that's the only status crew set can take it back to", id, stepGives.status)
	case now.Finished():
		return nil, fail("%s is %s, and that's final: open another task for more work on it, with crew new", id, now)
	case stepGives.err != nil:
		return abandon, fail("crew set can only abandon %s: %v", id, stepGives.err)
	case now == PROpen && noPR:
		return []Status{Abandoned, Merged}, fail("%s or, as it has no PR, mark it merged", only)
	case now == Reported:
		return abandon, fail("%s; crew dismiss %s marks it done", only, id)
	case t.Kind() == KindSpike:
		return abandon, fail("%s", only)
	case noPR:
		return abandon, fail("%s; once it's with the user, crew set can mark it merged", only)
	}
	return abandon, fail("%s; crew sync marks it merged once its PR is", only)
}

// withoutDelivered is a depends_on value without its merged tasks and done
// spikes, in its own project or another (waitedOn), which hold nothing back. An
// entry that doesn't name exactly one task stays, for crew dispatch to refuse.
// Stacking reads base, never depends_on, so dropping a merged parent doesn't
// unstack the task.
func (c *Crew) withoutDelivered(t Task, value string) string {
	names := dependencyNames(value)
	var kept []string
	for _, name := range names {
		f, _, _ := c.waitedOn(t, name)
		delivered := f != "" && (Task{Doc{f}}).Status().Delivered()
		if !delivered {
			kept = append(kept, name)
		}
	}
	if len(kept) == len(names) {
		return value // nothing dropped: leave the writer's own format alone
	}
	return strings.Join(kept, " ")
}

// checkGoAhead is the go_ahead crew set records for a ready task outside a
// goal: value names other tasks, in its project or another (waitedOn), and a
// status, and is recorded with those tasks' IDs, named from the task's project
// (namedFrom). It refuses a wait that could never end: a status one of the
// other tasks' kind never reaches, or an abandoned task.
func (c *Crew) checkGoAhead(t Task, value string) (string, error) {
	if g := t.Goal(); g != "" {
		return "", fail("%s is one of goal %s's tasks, which crew tick dispatches while the goal runs; a go-ahead is for a task outside a goal", t.ID(), g)
	}
	if st := t.Status(); st != Ready {
		return "", fail("%s is '%s'; a go-ahead is for a ready task", t.ID(), st)
	}
	fields := strings.Fields(value)
	if len(fields) < 2 {
		return "", mustBe("go_ahead", "one or more tasks, then the status to wait for", value)
	}
	var after []Task
	for _, arg := range fields[:len(fields)-1] {
		f, matches, project := c.waitedOn(t, arg)
		if f == "" {
			return "", ambiguousFail(arg, matches, "go_ahead: '%s' doesn't match exactly one task in %s", arg, project)
		}
		a := Task{Doc{f}}
		switch {
		case a.Path == t.Path:
			return "", fail("a go-ahead waits on other tasks, not %s itself", t.ID())
		case a.Status() == Abandoned:
			return "", fail("%s is abandoned, so a go-ahead waiting on it would never be met", namedFrom(t, a, a.ID()))
		}
		if !among(after, a.Path) {
			after = append(after, a)
		}
	}
	g, err := newGoAhead(t, after, Status(fields[len(fields)-1]))
	if err != nil {
		return "", fail("%v", err)
	}
	return g.String(), nil
}

// checkStacks refuses a base or kind that would put a task in a stack its kind
// can't take part in (stackRefusal), as crew new --on does.
func (c *Crew) checkStacks(t Task, key, value string) error {
	if key != "base" && key != "kind" {
		return nil
	}
	idx := c.branches(taskProjectDir(t))
	if key == "base" {
		if parent, ok := idx.parentWith(t, value); ok {
			return stackRefusal(t.Kind(), parent, parent.Kind())
		}
		return nil
	}
	if parent, ok := idx.parentOf(t); ok {
		if err := stackRefusal(Kind(value), parent, parent.Kind()); err != nil {
			return err
		}
	}
	for _, child := range idx.childrenOf(t) {
		if err := stackRefusal(child.Kind(), t, Kind(value)); err != nil {
			return err
		}
	}
	return nil
}

// checkValue is the value crew set records for key, or a refusal that says what
// the key takes. A key that links to another task (fixes) names it, so it's
// resolved as crew new resolves it, and recorded as that task's ID. Keys
// crew doesn't check take any value. crew ready checks the keys a task's kind
// needs with it too.
func (c *Crew) checkValue(proj, key, value string) (string, error) {
	var ok bool
	var takes string
	switch key {
	case "priority":
		_, ok = parsePriority(value)
		takes = "a whole number"
	case "risk":
		ok = Risk(value).Valid()
		takes = orList(risks)
	case "kind":
		ok = Kind(value).Valid()
		takes = kindNames()
	case "missed_by":
		ok = slices.Contains(missedBy, value)
		takes = orList(missedBy)
	case "model":
		ok = slices.Contains(models, value)
		takes = orList(models)
	case "effort":
		ok = slices.Contains(efforts, value)
		takes = orList(efforts)
	case "auto_review":
		ok = value == autoReviewOff
		takes = autoReviewOff
	default:
		if r, ok := linkRules(key); ok {
			return c.resolveLink(proj, r, value)
		}
		return value, nil
	}
	if !ok {
		return "", mustBe(key, takes, value)
	}
	return value, nil
}

// mustBe refuses a value for key, saying what it takes.
func mustBe(key, takes, value string) error {
	if value == "" {
		return fail("%s must be %s", key, takes)
	}
	return fail("%s must be %s, not '%s'", key, takes, value)
}

func init() {
	addCommand("log", cmdLog)
	addHelp(helpEntry{
		section: helpTasks,
		order:   420,
		usage:   `crew log TASK MESSAGE... [--project P]`,
		text:    `Append to the task's Log`,
	})
}

// crew log TASK MESSAGE... [--project P]
func cmdLog(c *Crew, args []string) error {
	const use = "crew log TASK MESSAGE... [--project P]"
	project, args, err := takeProject(args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return usage(use)
	}
	t, err := c.resolveTaskIn(args[0], project)
	if err != nil {
		return err
	}
	msg := strings.Join(args[1:], " ")
	if msg == "" {
		return fail("message required")
	}
	if err := c.lock(); err != nil {
		return err
	}
	if err := t.Log(msg); err != nil {
		return err
	}
	t.Touch()
	c.commit("log " + t.ID())
	return nil
}

func init() {
	addCommand("commit", cmdCommit)
	addHelp(helpEntry{
		section: helpTasks,
		order:   440,
		usage:   `crew commit [MESSAGE] [--project P]`,
		text: `Commit pending ledger edits, every project's
(--project is accepted and ignored)`,
	})
	addHelp(helpEntry{
		section: helpTasks,
		order:   450,
		usage:   `crew commit --hook`,
		text: `The same for one file, from an agent's PostToolUse
hook JSON on stdin (always exits 0)`,
	})
}

// crew commit [MESSAGE] [--project P] | crew commit --hook
func cmdCommit(c *Crew, args []string) error {
	// Agents tend to give every ledger command --project. crew commit always
	// commits the whole ledger, so it only keeps the flag out of MESSAGE.
	_, args, err := takeProject(args)
	if err != nil {
		return err
	}
	if len(args) > 0 && args[0] == "--hook" {
		// A hook must never fail the tool call, and lock can refuse (on another
		// machine, say).
		c.commitHook(os.Stdin)
		return nil
	}
	if err := c.lock(); err != nil {
		return err
	}
	msg := strings.Join(args, " ")
	if msg == "" {
		msg = "manual edits"
	}
	c.commit(msg)
	fmt.Println("ledger committed")
	return nil
}

// commitHook is a PostToolUse hook, after an agent's Edit, Write or Bash call:
// whatever the call changed in the ledger is committed (and so pushed) at once,
// as crew's own changes are. Agents often edit the ledger with a script run
// through Bash, so the hook asks git what changed rather than reading a path
// from the hook JSON on in. A call that changed nothing costs one git status,
// about 4 ms on a home with a few hundred task files, so it can run after every
// Bash call.
func (c *Crew) commitHook(in io.Reader) {
	io.Copy(io.Discard, in)
	if len(c.ledgerChanges()) == 0 {
		return
	}
	if c.lock() != nil {
		return
	}
	switch changed := c.ledgerChanges(); len(changed) {
	case 0: // a crew command committed them meanwhile
	case 1:
		c.commit("edit " + changed[0])
	default:
		c.commit(fmt.Sprintf("edit %d files", len(changed)))
	}
}

// ledgerChanges lists the files under the state paths that differ from the
// last commit, relative to the home.
func (c *Crew) ledgerChanges() []string {
	out, err := git(c.Home, append([]string{"status", "--porcelain", "-z", "-uall", "--no-renames", "--"}, statePaths...)...)
	if err != nil {
		return nil
	}
	var changed []string
	for _, entry := range strings.Split(out, "\x00") {
		if len(entry) > 3 {
			changed = append(changed, entry[3:])
		}
	}
	return changed
}
