package main

// What crew status shows, worked out into a report before anything is printed,
// so every view of it (the plain text, cmd_status.go) groups the same tasks the
// same way.

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// statusReport is everything crew status shows.
type statusReport struct {
	ReadOnlyOn string // the machine that runs the crew, when it isn't this one
	// Tick is what status says of the service that runs crew tick, when this
	// machine runs the crew: nothing while it's well (tickRead.health).
	Tick       wording
	Workers    slots // the tasks with a call running, across the crew, against MAX_WORKERS
	WorkersErr error
	// CallsUnseen is how many tasks have a call open that only another machine can
	// see, so Workers doesn't count them.
	CallsUnseen  int
	NoneDispatch bool // every project has reached its MAX_WORKERS
	// LeadsErr: claude agents couldn't list the goal leads.
	LeadsErr error
	Projects []projectReport
}

// allPaused: every project the report holds is paused. Only a project held in
// full says whether it's paused, and the live view holds them all in full.
func (r statusReport) allPaused() bool {
	return len(r.Projects) > 0 && !slices.ContainsFunc(r.Projects, func(p projectReport) bool { return !p.Paused })
}

// others is how much a report holds of the projects out of its scope.
type others int

const (
	// othersWaiting: only what waits on the user in each, which the plain
	// text gives a line under elsewhereHeading.
	othersWaiting others = iota
	// othersInFull: their goals and tasks too, which the live view lists
	// folded, for the user to open.
	othersInFull
)

// projectReport is one project. Every project has its Name and Waiting; the rest
// is set only for a project the report holds in full: one in scope, or one
// Folded.
type projectReport struct {
	Name            string
	Waiting         waitingOnUser
	InScope         bool // status was asked for it: its counts sit above every project, and it starts open
	Folded          bool // out of scope, but held in full: the live view lists it closed
	Paused          bool
	HeldUntilResume bool  // by a usage limit with no lift time (usageLimits)
	LimitsErr       error // why crew can't tell whether a usage limit holds it, if it can't
	Workers         slots // against this project's MAX_WORKERS
	WorkersErr      error
	HeldUp          string // what keeps its work from origin or GitHub, as crew tick last found it (holdUp)
	Goals           []goalReport
	Rows            []taskRow // the tasks outside a goal, folded drafts included
	OpenProposals   int
	ToReview        []Task // the PRs waiting on the user, cheapest look first (toReview)
	ToRead          []Task // the spikes whose reports wait on the user (toRead)
}

// waitingOnUser counts what waits on the user in a project: tasks with open
// questions, PRs to review, spikes to read or dismiss, and memory
// suggestions.
type waitingOnUser struct {
	Questions, PRs, Spikes, MemorySuggestions int
	QuestionsUnread                           error // why a task's questions couldn't be read, if one's couldn't
	SpikesUnread                              error // why crew can't tell whether a spike was dismissed, if it can't
	MemoryUnread                              error // why the suggestions couldn't be counted, if they couldn't
}

// uncounted: crew couldn't count some of what waits, and says why instead.
func (w waitingOnUser) uncounted() bool {
	return w.QuestionsUnread != nil || w.SpikesUnread != nil || w.MemoryUnread != nil
}

// waitingOf is one task's share of what waits on the user: 1 in Questions when
// it has any open question, or why crew can't read its questions, 1 in PRs
// when its PR is waiting, and 1 in Spikes when it's a done or reported spike
// no lead has dismissed, so a project's sum counts tasks. Once the work on a
// task has ended, its questions and PR wait on no one.
func waitingOf(t Task) waitingOnUser {
	var w waitingOnUser
	if t.Status().WorkEnded() {
		awaits, err := t.AwaitsDismissal()
		w.SpikesUnread = err
		if awaits {
			w.Spikes = 1
		}
		return w
	}
	open, err := t.OpenQuestions()
	w.QuestionsUnread = err
	if len(open) > 0 {
		w.Questions = 1
	}
	if t.Status() == PROpen {
		w.PRs = 1
	}
	return w
}

// ask is what a line asks of the user. They go from least to most pressing, so
// the greatest of several is the one to show.
type ask int

const (
	asksNothing ask = iota
	asksRead        // a spike's report to read, before a lead dismisses it
	asksReview      // a PR to review that can't merge yet
	asksMerge       // a PR that can merge now
	asksAnswer      // a question, or memory suggestions
)

// asks is what the row's task asks of the user: what the text counts as
// waiting on them (waitingOf). What crew couldn't count is the user's to fix, so
// it asks for an answer.
func (r taskRow) asks() ask {
	w := waitingOf(r.Task)
	switch {
	case w.Questions > 0 || w.uncounted():
		return asksAnswer
	case w.PRs > 0 && r.Merge.now():
		return asksMerge
	case w.PRs > 0:
		return asksReview
	case w.Spikes > 0:
		return asksRead
	}
	return asksNothing
}

// asks is what the project asks of the user besides its tasks: memory
// suggestions to read, or to find out why they couldn't be counted.
func (p projectReport) asks() ask {
	if p.Waiting.MemorySuggestions > 0 || p.Waiting.MemoryUnread != nil {
		return asksAnswer
	}
	return asksNothing
}

// waitsOnUser: the task has an open question, a PR to review, or a report to
// read before a lead dismisses it.
func waitsOnUser(t Task) bool {
	return waitingOf(t) != waitingOnUser{}
}

// String words what's waiting: "5 task(s) with open questions, 2 PR(s)
// awaiting review, 1 spike(s) to read or dismiss, 2 memory suggestion(s)". It's empty
// when nothing is.
func (w waitingOnUser) String() string {
	var parts []string
	if w.Questions > 0 {
		parts = append(parts, fmt.Sprintf("%d task(s) with open questions", w.Questions))
	}
	if w.QuestionsUnread != nil {
		parts = append(parts, "questions not counted: "+w.QuestionsUnread.Error())
	}
	if w.PRs > 0 {
		parts = append(parts, fmt.Sprintf("%d PR(s) awaiting review", w.PRs))
	}
	if w.Spikes > 0 {
		parts = append(parts, fmt.Sprintf("%d spike(s) to read or dismiss", w.Spikes))
	}
	if w.SpikesUnread != nil {
		parts = append(parts, "spikes not counted: "+w.SpikesUnread.Error())
	}
	if w.MemoryUnread != nil {
		parts = append(parts, "memory suggestions not counted: "+w.MemoryUnread.Error())
	} else if w.MemorySuggestions > 0 {
		parts = append(parts, fmt.Sprintf("%d memory suggestion(s)", w.MemorySuggestions))
	}
	return strings.Join(parts, ", ")
}

// goalReport is one goal and its tasks, in groups.
type goalReport struct {
	Goal Goal
	// Lead is the goal lead as claude agents lists it, zero when it isn't listed,
	// or one in the state "not listed yet" before the first listing and "unknown"
	// when the listing failed.
	Lead          Agent
	Merged, Total int   // of the goal's tasks that can still merge
	InFlight      slots // against the goal's max_in_flight
	CapErr        error
	Groups        []taskGroup // only the groups that have tasks, in groupKind order
}

// taskGroup is a goal's tasks that stand in the same place.
type taskGroup struct {
	Kind groupKind
	Rows []taskRow
}

// groupKind is where a goal's tasks stand, one kind per group.
type groupKind int

const (
	groupInFlight groupKind = iota
	groupNext               // a running goal's ready tasks, numbered in dispatch order
	groupReady              // the ready tasks of a goal that isn't running
	groupWaiting            // ready tasks waiting on other tasks
	groupParked             // drafts with open questions
	groupPlanning           // the other drafts
	groupFinished           // merged, done or abandoned: listed with --done, and a done or reported spike until it's dismissed
)

// taskRow is one task, with the tasks stacked on it.
type taskRow struct {
	Task   Task
	Number int // its place in a numbered group, 0 for none
	Call   taskCall
	// PR is its PR as GitHub answered, or as crew sync last recorded it.
	PR gitHubPR
	// Merge says whether a pr-open task's PR can merge now; nil for any other task.
	Merge *mergeCheck
	Notes []wording
	// WaitedOnElsewhere: a task in another project waits on it (waitedBy).
	WaitedOnElsewhere bool
	Kids              []taskRow // the tasks stacked on it
	// Folded: a draft outside a goal that the plain text counts, with its whole
	// stack, rather than lists (folds).
	Folded bool
}

// stack is the row's task and every task stacked on it.
func (r taskRow) stack() []Task {
	tasks := []Task{r.Task}
	for _, k := range r.Kids {
		tasks = append(tasks, k.stack()...)
	}
	return tasks
}

// alwaysListed: the task, or one stacked on it, has open questions, or questions
// crew can't read, which wait on the user, or is waited on from another project,
// which only its row shows.
func (r taskRow) alwaysListed() bool {
	if r.Task.MayHaveOpenQuestions() || r.WaitedOnElsewhere {
		return true
	}
	return slices.ContainsFunc(r.Kids, taskRow.alwaysListed)
}

// buildReport works out what crew status shows: the projects in scope in full,
// and the others as much as o says. The projects in scope come first, in the
// order given, then the rest. doneToo adds finished goals and tasks. reads are
// what it's built from besides the ledger. It runs no gh, claude or git itself,
// so a report can be built again from the same reads.
func buildReport(c *Crew, inScope []string, o others, doneToo bool, reads statusReads) statusReport {
	var r statusReport
	if holder := c.holder(); holder != c.Host {
		r.ReadOnlyOn = cmp.Or(holder, "no machine")
	} else if reads.tick != nil {
		r.Tick = reads.tick.health()
	}
	if len(inScope) == 0 {
		return r
	}
	s := statusView{Crew: c, doneToo: doneToo, reads: reads, elsewhere: r.ReadOnlyOn != ""}
	s.waitedBy = s.waitedFromElsewhere()
	if l := reads.sessions; l != nil {
		r.LeadsErr = l.err
	}
	s.calls = c.taskCalls()
	s.running = s.calls.count(callAtWork)
	r.Workers, r.WorkersErr = workerSlots(c.Settings, s.running)
	r.CallsUnseen = s.calls.count(callUnseen)
	r.NoneDispatch = s.noProjectDispatches()
	for _, p := range inScope {
		pr := s.project(p)
		pr.InScope = true
		r.Projects = append(r.Projects, pr)
	}
	for _, p := range c.projects("") {
		switch {
		case slices.Contains(inScope, p):
		case o == othersInFull:
			pr := s.project(p)
			pr.Folded = true
			r.Projects = append(r.Projects, pr)
		default:
			r.Projects = append(r.Projects, projectReport{Name: p, Waiting: s.waiting(p, s.tasks(p))})
		}
	}
	return r
}

// statusReads are what a report is built from besides the ledger, each as last
// read. The goal leads and the branches are nil until they've first been read, and
// the report says so rather than guess.
type statusReads struct {
	prs      prReads      // every project's PRs as GitHub answered (readPRs)
	sessions *sessionList // the sessions claude agents listed (listSessions)
	branches branchReads  // what git said of the tasks' branches (readBranches)
	tick     *tickRead    // what the tick's service said (readTickService)
}

// tickRead is what the service that runs crew tick said, or why it couldn't
// be read.
type tickRead struct {
	service tickService
	err     error
}

// health is what status says of the tick's service: nothing while it's well,
// else that it's stopped or failing, or that it couldn't be read. The live
// view's bar says nothing of a read that failed, as of one that hangs.
func (t tickRead) health() wording {
	if t.err != nil {
		return stripOnly("couldn't read the tick: " + t.err.Error())
	}
	return t.service.health()
}

// branchRead is what git said of a task's branches: why it needs a restack, and
// why its PR needs a retarget, when it does. Git's answer holds only for the
// place in its stack the task had when git was asked. refused is why git
// refused crew's push of the restack, when that holds it up (refusedRestack).
// onlyHere is what the task's branch holds that origin lacks.
type branchRead struct {
	restack, retarget, refused string
	on                         stackPlace
	onlyHere                   localWork
}

// restackNote says the restack the task needs, and what holds it up when git
// refuses crew's push of it: "restack stuck (020-parent moved): push refused:
// <git's words>".
func (b branchRead) restackNote() wording {
	if b.refused != "" {
		return standing("restack stuck ("+b.restack+"): push refused: "+b.refused, mustMoveSign)
	}
	return standing("needs restack: "+b.restack, mustMoveSign)
}

// stackPlace is where a task sits in its stack, as the ledger says: its base,
// and the status of the task it's stacked on, if any. A parent that merges
// changes why the task needs a restack, before git has anything new to say.
type stackPlace struct {
	base   string
	parent Status
}

// placeOf is where t sits in its stack now.
func (idx Branches) placeOf(t Task) stackPlace {
	p, _ := idx.parentOf(t)
	return stackPlace{t.Base(), p.Status()}
}

// branchReads are what git said of the branches of each task in flight, by the
// task's file.
type branchReads map[string]branchRead

// readBranches asks git about the branches of the tasks in flight in the
// projects, in each project's clone here. It asks origin nothing. A project with
// no clone here has nothing to say.
func (c *Crew) readBranches(projects []string) branchReads {
	reads := branchReads{}
	for _, name := range projects {
		repo := ""
		if p, err := c.loadProject(name); err == nil {
			repo = p.Repo()
		}
		idx := c.branches(name)
		for _, t := range c.tasks(name) {
			if !t.Status().InFlight() {
				continue
			}
			b := branchRead{on: idx.placeOf(t)}
			if repo != "" {
				b.restack, b.retarget = idx.restackReason(t, repo), idx.retargetReason(t, repo)
				if run, refused := refusedRestack(t, repo); b.restack != "" && refused {
					b.refused = refusal(run.said)
				}
				b.onlyHere = workOnlyHere(repo, t, t.Branch())
			}
			reads[t.Path] = b
		}
	}
	return reads
}

// statusView builds a report. The fields from branches on belong to the project
// it's on: project sets them afresh for each one, and the methods that work out
// rows, notes and caps read them.
type statusView struct {
	*Crew
	doneToo bool
	calls   taskCalls
	running int         // the calls running across the crew, counted once
	reads   statusReads // project picks out its own PRs as prs
	// elsewhere: another machine runs the crew, so what's only on that one can't be known.
	elsewhere bool
	// waitedBy are notes on tasks, by file, naming the tasks in other projects
	// that wait on them (waitedFromElsewhere).
	waitedBy map[string][]wording

	branches Branches
	settings Settings          // the project's, or the crew's when they can't be read (settingsOf)
	kids     map[string][]Task // a task's file → the tasks stacked on it
	spikes   map[string][]Task // a task's ID → the spikes that inform it
	deps     *dependencies     // what the project's tasks wait on
	caps     map[string]capOf  // a goal's ID → its tasks in flight against its max_in_flight
	prs      map[string]prRead // the project's PRs as its tasks name them → what GitHub answered when crew last asked; a PR missing wasn't asked for
}

// capOf keeps what status has worked out for a goal's cap, error and all, so
// it's worked out once.
type capOf struct {
	slots
	err error
}

func (s *statusView) shown(status string) bool {
	return s.doneToo || (status != "merged" && status != "done" && status != "abandoned")
}

// noProjectDispatches: every project, shown or not, has reached its MAX_WORKERS.
// A project can set its own, higher or lower than the crew's.
func (s *statusView) noProjectDispatches() bool {
	for _, p := range s.projects("") {
		if w, err := workerSlots(s.settingsOf(p), s.running); err != nil || !w.full() {
			return false
		}
	}
	return true
}

// settingsOf is a project's settings, or the crew's when they can't be read.
func (s *statusView) settingsOf(project string) Settings {
	if ps, err := s.projectSettings(project); err == nil {
		return ps
	}
	return s.Settings
}

// waiting is what waits on the user in a project, from its tasks.
func (s *statusView) waiting(project string, tasks []Task) waitingOnUser {
	memory, err := s.memorySuggestions(project)
	w := waitingOnUser{MemorySuggestions: openItems(memory), MemoryUnread: err}
	for _, t := range tasks {
		tw := waitingOf(t)
		w.Questions += tw.Questions
		w.PRs += tw.PRs
		w.Spikes += tw.Spikes
		w.QuestionsUnread = cmp.Or(w.QuestionsUnread, tw.QuestionsUnread)
		w.SpikesUnread = cmp.Or(w.SpikesUnread, tw.SpikesUnread)
	}
	return w
}

// project works out one project in full: whether it's paused, held or full, its
// goals and tasks, and what waits on the user.
func (s *statusView) project(name string) projectReport {
	tasks := s.tasks(name)
	r := projectReport{Name: name, Waiting: s.waiting(name, tasks)}
	r.HeldUntilResume, _, r.LimitsErr = usageLimits(name, tasks)
	s.branches = s.Crew.branches(name)
	s.settings, s.prs = s.settingsOf(name), s.reads.prs[name]
	if p, err := s.ledgerProject(name); err == nil {
		r.Paused = p.Paused()
	}
	if !s.elsewhere {
		r.HeldUp = s.holdUp(name)
	}
	// A project's own MAX_WORKERS may not be the crew's.
	r.Workers, r.WorkersErr = workerSlots(s.settings, s.running)
	s.kids, s.caps = map[string][]Task{}, map[string]capOf{}
	s.deps = newDependencies(s.Crew, s.branches)
	s.spikes = map[string][]Task{}
	for _, t := range tasks {
		if d := t.Get("informs"); d != "" {
			s.spikes[d] = append(s.spikes[d], t)
		}
	}
	var goals []Goal
	shownGoals := map[string]bool{}
	for _, g := range s.goals(name) {
		if s.shown(g.Get("status")) {
			goals = append(goals, g)
			shownGoals[g.ID()] = true
		}
	}
	var roots []Task
	goalRoots := map[string][]Task{}
	for _, t := range tasks {
		// A finished task waits on the user only as a done spike no lead has
		// dismissed (waitingOf), so that's the one --done doesn't hide.
		if !s.shown(string(t.Status())) && !waitsOnUser(t) {
			continue
		}
		if p, ok := s.branches.liveParent(t); ok && !p.Status().Finished() && !leavesStack(t, p) {
			s.kids[p.Path] = append(s.kids[p.Path], t)
		} else if g := t.Goal(); g != "" && shownGoals[g] {
			goalRoots[g] = append(goalRoots[g], t)
		} else {
			roots = append(roots, t)
		}
	}
	for _, g := range goals {
		r.Goals = append(r.Goals, s.goal(g, goalRoots[g.ID()]))
	}
	for _, t := range roots {
		row := s.row(t)
		row.Folded = s.folds(t)
		r.Rows = append(r.Rows, row)
	}
	for _, f := range s.files("proposals", name) {
		if (Doc{Path: f}).Get("status") == "open" {
			r.OpenProposals++
		}
	}
	r.ToReview, r.ToRead = toReview(tasks), toRead(tasks)
	return r
}

// toRead are the spikes whose reports wait on the user: each is theirs to read
// with a lead, who dismisses the spike after.
func toRead(tasks []Task) []Task {
	var spikes []Task
	for _, t := range tasks {
		if waitingOf(t).Spikes > 0 {
			spikes = append(spikes, t)
		}
	}
	return spikes
}

// toReview are the PRs waiting on the user, cheapest look first, so the ones
// that need only the evidence can be cleared, and what's stacked on them freed,
// before those that need the diff read.
func toReview(tasks []Task) []Task {
	var open []Task
	for _, t := range tasks {
		if t.Status() == PROpen {
			open = append(open, t)
		}
	}
	slices.SortStableFunc(open, func(a, b Task) int {
		return cmp.Or(cmp.Compare(a.Risk().order(), b.Risk().order()), cmp.Compare(atoiOr0(a.PRNumber()), atoiOr0(b.PRNumber())))
	})
	return open
}

// goal works out one goal: its lead, how many of its tasks have merged out of
// those that can (spikes and abandoned tasks never will), its tasks in flight
// against its max_in_flight, and its tasks in groups.
func (s *statusView) goal(g Goal, tasks []Task) goalReport {
	r := goalReport{Goal: g, Lead: s.lead(g.LeadJob())}
	for _, t := range s.goalTasks(g) {
		if rules, err := t.rules(); err == nil && !rules.pr {
			continue // a spike's PR is never merged
		}
		if t.Status() == Abandoned {
			continue // it can no longer merge
		}
		r.Total++
		if t.Status() == Merged {
			r.Merged++
		}
	}
	r.InFlight, r.CapErr = s.goalCap(g)
	r.Groups = s.goalGroups(g, tasks)
	return r
}

// lead is a goal lead's job as claude agents lists it, or the zero Agent when it
// isn't. Before the sessions are first listed, or when listing them failed, it
// says so, rather than show the lead as gone.
func (s *statusView) lead(job string) Agent {
	if job == "" {
		return Agent{}
	}
	if s.reads.sessions == nil {
		return Agent{ID: job, State: "not listed yet"}
	}
	if s.reads.sessions.err != nil {
		return Agent{ID: job, State: "unknown"}
	}
	if a := s.reads.sessions.agents.find(job); a != nil {
		return *a
	}
	return Agent{}
}

// goalGroups puts a goal's tasks in groups, by where they stand: in flight; the
// ready ones that can go, in the order crew tick dispatches them (numbered, for a
// running goal); the ready ones waiting on other tasks; the drafts parked on
// questions for the user; and the drafts still being planned.
func (s *statusView) goalGroups(g Goal, tasks []Task) []taskGroup {
	byKind := map[groupKind][]Task{}
	for _, t := range tasks {
		var k groupKind
		switch st := t.Status(); {
		case st.InFlight():
			k = groupInFlight
		case st == Ready && s.waits(t):
			k = groupWaiting
		case st == Ready && g.Status() == GoalRunning:
			k = groupNext
		case st == Ready:
			k = groupReady
		case st == Draft && t.MayHaveOpenQuestions():
			k = groupParked
		case st == Draft:
			k = groupPlanning
		default: // merged, done, reported or abandoned
			k = groupFinished
		}
		byKind[k] = append(byKind[k], t)
	}
	var groups []taskGroup
	for k := groupInFlight; k <= groupFinished; k++ {
		ts := byKind[k]
		if len(ts) == 0 {
			continue
		}
		if k == groupNext || k == groupReady || k == groupWaiting {
			sortForDispatch(ts)
		}
		group := taskGroup{Kind: k}
		for i, t := range ts {
			row := s.row(t)
			if k == groupNext {
				row.Number = i + 1
			}
			group.Rows = append(group.Rows, row)
		}
		if k == groupWaiting {
			group.Rows = s.inRunOrder(group.Rows)
		}
		groups = append(groups, group)
	}
	return groups
}

// inRunOrder puts rows in the order their tasks can run: each after every row
// holding a task that one of its own waits for, directly or through other rows,
// and otherwise in the order given. When two rows wait for each other, the one
// whose top task waits for the other's goes second. Rows whose top tasks wait
// for each other too keep the order given among themselves.
func (s *statusView) inRunOrder(rows []taskRow) []taskRow {
	rowOf := map[string]int{} // a task's file → the row holding it
	for i, r := range rows {
		for _, t := range r.stack() {
			rowOf[t.Path] = i
		}
	}
	waits := s.rowWaits(rows, rowOf, taskRow.stack)
	tops := s.rowWaits(rows, rowOf, func(r taskRow) []Task { return []Task{r.Task} })
	// goesAfter: row i goes after row j.
	goesAfter := func(i, j int) bool {
		if waits[i][j] != waits[j][i] {
			return waits[i][j]
		}
		return waits[i][j] && tops[i][j] && !tops[j][i]
	}
	listed := make([]bool, len(rows))
	free := func(i int) bool {
		for j := range rows {
			if !listed[j] && goesAfter(i, j) {
				return false
			}
		}
		return !listed[i]
	}
	ordered := make([]taskRow, 0, len(rows))
	for range rows {
		// Some row is always free, since going after never comes back round:
		// through the closure, rows in a loop all wait for each other, so none
		// of them waits one way, and the same holds for their top tasks.
		i := 0
		for !free(i) {
			i++
		}
		listed[i] = true
		ordered = append(ordered, rows[i])
	}
	return ordered
}

// rowWaits[i][j] says row i waits for row j, directly or through other rows:
// that a task of row i's tasks waits for one that row j holds.
func (s *statusView) rowWaits(rows []taskRow, rowOf map[string]int, tasks func(taskRow) []Task) [][]bool {
	waits := make([][]bool, len(rows))
	for i, r := range rows {
		waits[i] = make([]bool, len(rows))
		for _, t := range tasks(r) {
			for dep := range s.deps.ahead(t) {
				if j, ok := rowOf[dep]; ok && j != i {
					waits[i][j] = true
				}
			}
		}
	}
	for k := range rows {
		for i := range rows {
			for j := range rows {
				waits[i][j] = waits[i][j] || waits[i][k] && waits[k][j]
			}
		}
	}
	return waits
}

// waitedOnElsewhere: a task in another project waits on t, so status lists t
// wherever it would only count it.
func (s *statusView) waitedOnElsewhere(t Task) bool {
	return len(s.waitedBy[t.Path]) > 0
}

// row works out one task's row, then the rows of the tasks stacked on it.
func (s *statusView) row(t Task) taskRow {
	r := taskRow{Task: t, Call: s.calls[t.Path], Notes: s.notes(t), WaitedOnElsewhere: s.waitedOnElsewhere(t)}
	r.PR, _ = s.prOf(t)
	r.Merge = s.mergeCheck(t, r.Call)
	for _, k := range s.kids[t.Path] {
		r.Kids = append(r.Kids, s.row(k))
	}
	return r
}

// lookNote says what look a PR waiting on the user needs: its tier and the
// tier's look, or in the live view its tier. A high-risk task still waiting for
// its security review, or whose records crew can't read, has only its tier:
// its merge check says what's missing, or why it can't tell.
func lookNote(t Task) wording {
	tier := t.Risk().Label()
	if awaits, err := t.AwaitsSecurityReview(); awaits || err != nil {
		return forUser(tier, tier)
	}
	return forUser(tier+": "+t.Risk().Look(), tier)
}

// leavesStack: a ready task whose parent is in flight is listed on its own, so
// that its goal's next or waiting group shows whether it can go yet. Its row
// says "on <parent>".
func leavesStack(t, parent Task) bool {
	return t.Status() == Ready && parent.Status().InFlight()
}

// folds: a draft outside a goal, and every draft stacked on it, has no open
// question, nothing still to learn (no open item, and no spike it awaits) and no
// task in another project waiting on it, so the plain text counts the stack in
// one line rather than listing it. A draft whose items or questions can't be
// read doesn't fold, so its row can say why. It doesn't ask learning: that also
// names the spikes with nothing left to tell the draft, which a row still shows.
func (s *statusView) folds(t Task) bool {
	if t.Status() != Draft || t.MayHaveOpenQuestions() || s.waitedOnElsewhere(t) || s.awaitsSpike(t) {
		return false
	}
	if items, err := t.StillToLearn(); err != nil || openItems(items) > 0 {
		return false
	}
	for _, k := range s.kids[t.Path] {
		if !s.folds(k) {
			return false
		}
	}
	return true
}

// awaitsSpike: a spike that informs the draft has no conclusion yet and isn't
// abandoned, so it may still have something to tell the draft.
func (s *statusView) awaitsSpike(t Task) bool {
	for _, sp := range s.spikes[t.ID()] {
		if !sp.Status().WorkEnded() {
			return true
		}
	}
	return false
}

// waits: the task waits on other tasks, or crew can't tell whether it does.
func (s *statusView) waits(t Task) bool {
	deps, err := s.deps.waitsOn(t)
	return err != nil || len(deps) > 0
}

// goalCap is the goal's tasks in flight against its max_in_flight. The goal's
// row and its tasks' rows can ask, so the answer is kept.
func (s *statusView) goalCap(g Goal) (slots, error) {
	if c, ok := s.caps[g.ID()]; ok {
		return c.slots, c.err
	}
	sl, err := s.goalSlots(s.settings, g)
	s.caps[g.ID()] = capOf{sl, err}
	return sl, err
}

// goalDispatches: crew tick dispatches the task for its goal, now or once the
// goal starts.
func (s *statusView) goalDispatches(t Task) bool {
	g, ok := s.taskGoal(t)
	return ok && (g.Status() == GoalRunning || g.Status() == GoalDraft)
}

// notes are what a task's row says after its merge check: its PR's state,
// the step it's in, what it waits for or on, and what its worker last said it's
// doing. A pr-open task's merge check already says what stands in its PR's way,
// so its notes give only the look it needs.
func (s *statusView) notes(t Task) []wording {
	st := t.Status()
	var notes []wording
	if st == PROpen {
		notes = append(notes, lookNote(t))
	} else {
		notes = append(notes, s.prNotes(t)...)
	}
	if l := s.learning(t); l.text != "" {
		notes = append(notes, l)
	}
	// informs holds the draft's full ID, as crew new writes it: NNN-<name>.
	if d := t.Get("informs"); d != "" {
		n, _, _ := strings.Cut(d, "-")
		q, err := onQuestionOf(t)
		if err != nil {
			notes = append(notes, forUser("informs "+n+"; "+err.Error(), "item?"))
		} else {
			notes = append(notes, stripOnly("informs "+n+q))
		}
	}
	if d := dismissalNote(s.Crew, t); d != (wording{}) {
		notes = append(notes, d)
	}
	if t.Get("interrupted") != "" {
		notes = append(notes, standing("interrupted by a pause", pausedSign))
	}
	if t.AutomatedReviewOff() {
		notes = append(notes, stripOnly("automated review off"))
	}
	if st == Ready && (t.Goal() != "" || t.Get("go_ahead") != "") {
		// crew tick dispatches these in priority order; the rest go by hand.
		if n, err := t.Priority(); err != nil {
			notes = append(notes, forUser("priority ?", "priority?"))
		} else if n != 0 {
			notes = append(notes, stripOnly(fmt.Sprintf("priority %d", n)))
		}
	}
	if p, ok := s.branches.liveParent(t); ok && leavesStack(t, p) {
		notes = append(notes, stripOnly("on "+taskNumber(p)))
	}
	if st.BeforeDispatch() {
		if next, err := s.deps.next(t); err != nil {
			notes = append(notes, forUser(err.Error(), "waits?"))
		} else if len(next) > 0 {
			notes = append(notes, afterNote(t, next))
		}
	}
	// crew tick dispatches a goal's ready tasks, and others on a go-ahead, so
	// someone has to run crew dispatch for the rest. A goal that's done or
	// abandoned isn't listed without --done, but its cap still holds its tasks,
	// so their rows say what its line would.
	if st == Ready && !s.goalDispatches(t) {
		if g, ok := s.taskGoal(t); ok && !s.shown(g.Get("status")) {
			if c, err := s.goalCap(g); err != nil {
				notes = append(notes, capNote(err))
			} else if c.full() {
				notes = append(notes, standing("goal "+g.ID()+" full", goalFullSign))
			}
		}
		notes = append(notes, goAheadNotes(t)...)
	}
	return slices.Concat(stepNote(t), s.outsideNotes(t), notes, s.waitedBy[t.Path], nowNote(t))
}

// outsideNotes say what the task waits on outside this machine, and which of its
// commits are only here. While its driver is at work in a step crew runs itself, the
// task isn't waiting. On a machine that doesn't run the crew, they say nothing.
func (s *statusView) outsideNotes(t Task) []wording {
	if s.elsewhere {
		return nil
	}
	var notes []wording
	if w := s.waitsOutside(t); w != (outsideWait{}) && !s.crewWorksOn(t) {
		notes = append(notes, same(w.String()))
	}
	if w := s.reads.branches[t.Path].onlyHere; w.commits > 0 {
		notes = append(notes, same(w.String()))
	}
	return notes
}

// crewWorksOn says whether t's driver is at work now in a step that makes no call, or may
// be when crew can't tell. In a step that makes calls, a call at work is open on record;
// a driver there with none open tries again what the task waits on.
func (s *statusView) crewWorksOn(t Task) bool {
	if _, calls := t.stepStatus().step.(worker.Caller); calls {
		return false
	}
	runs, err := s.driverRuns(t)
	return err != nil || runs
}

// waitedFromElsewhere are notes on tasks, by file, naming the tasks in other
// projects that wait on them. A waiting task's row is in its own project's
// status, so these notes tell a reader of the other project about it. They're
// built once for the whole report, since a wait can come from any project.
//
// A task waits on another until it's dispatched: through depends_on while that
// task isn't delivered ("p/010 waits on it"), and through its go-ahead while
// that isn't met ("go-ahead for p/011 once it's merged").
func (s *statusView) waitedFromElsewhere() map[string][]wording {
	notes := map[string][]wording{}
	add := func(on Task, note string) {
		notes[on.Path] = append(notes[on.Path], stripOnly(note))
	}
	for _, w := range s.tasks("") {
		if !w.Status().BeforeDispatch() {
			continue
		}
		here := taskProjectDir(w)
		for _, dep := range dependencyNames(w.Get("depends_on")) {
			if p, _ := w.splitEntry(dep); p == here {
				continue
			}
			f, _, _ := s.waitedOn(w, dep)
			if on := (Task{Doc{Path: f}}); f != "" && !on.Status().Delivered() {
				add(on, namedFrom(on, w, taskNumber(w))+" waits on it")
			}
		}
		// A go-ahead crew can't read says so on its own task's row (goAheadNotes).
		if g, err := w.GoAhead(); err == nil && g != nil {
			for _, a := range g.After {
				if taskProjectDir(a) == here {
					continue
				}
				if reached, err := g.reached(a); err == nil && !reached {
					add(a, "go-ahead for "+namedFrom(a, w, taskNumber(w))+" once it's "+string(g.Status))
				}
			}
		}
	}
	return notes
}

// goAheadNotes say whether crew tick dispatches a ready task that no goal will:
// on a go-ahead, saying what it waits for, or else by hand.
func goAheadNotes(t Task) []wording {
	byHand := forUser("dispatch by hand", "dispatch")
	g, err := t.GoAhead()
	switch {
	case err != nil:
		return []wording{forUser(err.Error(), "go_ahead?"), byHand}
	case g == nil:
		return []wording{byHand}
	}
	var abandoned, toCome []Task
	for _, a := range g.After {
		reached, err := g.reached(a)
		switch {
		case a.Status() == Abandoned:
			abandoned = append(abandoned, a)
		case err != nil:
			return []wording{forUser("can't tell whether the go-ahead on "+namedFrom(t, a, taskNumber(a))+" is met: "+err.Error(), "go-ahead?")}
		case !reached:
			toCome = append(toCome, a)
		}
	}
	names := func(ts []Task) string { return andList(namesFrom(t, ts, taskNumber)) }
	switch {
	case len(abandoned) > 0:
		return []wording{stripOnly("go-ahead never met: " + names(abandoned) + " abandoned"), byHand}
	case len(toCome) == 0:
		return []wording{standing("go-ahead met: "+names(g.After)+" reached "+string(g.Status), goAheadSign)}
	}
	verb := " is "
	if len(toCome) > 1 {
		verb = " are "
	}
	return []wording{standing("go-ahead once "+names(toCome)+verb+string(g.Status), waitingSign)}
}

// prNotes is what a task that isn't pr-open says of its PR and its branch: the
// PR's state as crew sync last read it, which the live view's PR marks show, a
// restack or retarget it needs, and its open questions. A pr-open task's merge
// check says these instead.
func (s *statusView) prNotes(t Task) []wording {
	var notes []wording
	if prs := t.Get("pr_state"); prs != "" {
		notes = append(notes, stripOnly("("+prs+")"))
	}
	if t.Status().InFlight() {
		b, read := s.branchesOf(t)
		if !read {
			notes = append(notes, stripOnly("branches not read yet"))
		}
		if b.restack != "" {
			notes = append(notes, b.restackNote())
		}
		if b.retarget != "" {
			notes = append(notes, standing(b.retarget, mustMoveSign))
		}
	}
	if q := questionsNote(t); q != (wording{}) {
		notes = append(notes, q)
	}
	return notes
}

// branchesOf is what git last said of t's branches, and false when that no
// longer holds: before the first read, for a task that went in flight since the
// last one, and for one whose place in its stack has changed since. Git is only
// asked about a stacked task or one whose PR is off its base; for any other,
// there's nothing to wait for.
func (s *statusView) branchesOf(t Task) (branchRead, bool) {
	if _, stacked := s.branches.parentOf(t); !stacked && !s.branches.prOffBase(t) {
		return branchRead{}, true
	}
	b, read := s.reads.branches[t.Path]
	return b, read && b.on == s.branches.placeOf(t)
}

// learning is what a draft is still learning: how many of its still-to-learn
// items are open, and the spikes that inform it, with their status and the
// question each answers if crew kept it: "2 to learn; 041 done on "Does it
// page?", 042 working". When its items can't be read, it says why in place of
// their count, and that's the user's to fix. It's empty when there's nothing to
// say.
func (s *statusView) learning(t Task) wording {
	if t.Status() != Draft {
		return wording{}
	}
	var parts []string
	items, unread := t.StillToLearn()
	if unread != nil {
		parts = append(parts, "to learn: "+unread.Error())
	} else if n := openItems(items); n > 0 {
		parts = append(parts, fmt.Sprintf("%d to learn", n))
	}
	var spikes []string
	for _, sp := range s.spikes[t.ID()] {
		spike := taskNumber(sp) + " " + string(sp.Status())
		if i, ok := answeredBy(items, sp); ok {
			spike += onQuestion(i)
		}
		spikes = append(spikes, spike)
	}
	if len(spikes) > 0 {
		parts = append(parts, strings.Join(spikes, ", "))
	}
	text := strings.Join(parts, "; ")
	switch {
	case text == "":
		return wording{}
	case unread != nil:
		return forUser(text, "to learn?")
	}
	return standing(text, learningSign)
}

// questionWidth is as much of the question a spike answers as crew status
// shows: an item can run long, and a draft's row can name several spikes.
const questionWidth = 40

// onQuestion is how crew status names the item a spike answers, after the
// spike: ` on "<its text>"`, cut to questionWidth.
func onQuestion(i Item) string {
	return ` on "` + cutWithEllipsis(i.ToLearn().Text, questionWidth) + `"`
}

// onQuestionOf is onQuestion of the item spike answers, or "" when it answers
// none: it informs no draft, or crew opened it before it kept that tie. It reads
// the draft's records; a draft's own row, which has its items, uses onQuestion.
func onQuestionOf(spike Task) (string, error) {
	i, ok, err := spike.Answers()
	if err != nil || !ok {
		return "", err
	}
	return onQuestion(i), nil
}

// dependencies are what tasks wait on, as crew dispatch sees them (pendingDeps).
// A task's row, its group and the tasks that wait on it all ask, so each answer
// is kept.
type dependencies struct {
	*Crew             // for pendingDeps
	branches Branches // the index pendingDeps reads
	pending  map[string]depsOf
	aheadOf  map[string]map[string]bool // a task's file → ahead
}

// depsOf is what a task waits on, error and all.
type depsOf struct {
	deps []pendingDep
	err  error
}

func newDependencies(c *Crew, idx Branches) *dependencies {
	return &dependencies{Crew: c, branches: idx, pending: map[string]depsOf{}, aheadOf: map[string]map[string]bool{}}
}

// waitsOn are the tasks t waits on.
func (d *dependencies) waitsOn(t Task) ([]pendingDep, error) {
	if p, ok := d.pending[t.Path]; ok {
		return p.deps, p.err
	}
	deps, err := d.pendingDeps(d.branches, t)
	d.pending[t.Path] = depsOf{deps, err}
	return deps, err
}

// next are the tasks t waits on next. It leaves out one that another of them
// waits for too, since that one has to go first. An abandoned task is always
// named, since it will never be delivered, and so are tasks that wait for each
// other in a loop, since none of them goes first. It's empty only when t waits
// on nothing. The error is waitsOn's, returned with what it found.
func (d *dependencies) next(t Task) ([]pendingDep, error) {
	deps, err := d.waitsOn(t)
	waits := map[string]map[string]bool{} // a dependency's file → what it waits for
	for _, dep := range deps {
		waits[dep.Path] = d.ahead(dep.Task)
	}
	var next []pendingDep
	for _, e := range deps {
		waitedFor := slices.ContainsFunc(deps, func(f pendingDep) bool {
			return waits[f.Path][e.Path] && !waits[e.Path][f.Path] // and not in a loop
		})
		if e.Status() == Abandoned || !waitedFor {
			next = append(next, e)
		}
	}
	return next, err
}

// ahead are the tasks that stand between t and its dispatch, by file: those it
// waits on, and theirs in turn. It's empty for a task that's been dispatched
// already, or never will be.
func (d *dependencies) ahead(t Task) map[string]bool {
	if a, ok := d.aheadOf[t.Path]; ok {
		return a
	}
	ahead, seen := map[string]bool{}, map[string]bool{}
	var visit func(t Task)
	visit = func(t Task) {
		// A task that's been dispatched, or never will be, holds nothing up.
		if seen[t.Path] || !t.Status().BeforeDispatch() {
			return
		}
		seen[t.Path] = true
		deps, _ := d.waitsOn(t)
		for _, dep := range deps {
			ahead[dep.Path] = true
			visit(dep.Task)
		}
	}
	visit(t)
	d.aheadOf[t.Path] = ahead
	return ahead
}

const afterNamed = 4 // how many tasks "after" names before it only counts them

// afterNote is a note on the tasks t waits on (after). An abandoned one will
// never merge, so it's the user's to act on.
func afterNote(t Task, deps []pendingDep) wording {
	if slices.ContainsFunc(deps, func(d pendingDep) bool { return d.Status() == Abandoned }) {
		return forUser(after(t, deps), "dep abandoned")
	}
	return standing(after(t, deps), waitingSign)
}

// after names the tasks t waits on by number, with the project of one in
// another (namedFrom), saying so when it's only the hand-over of one. It counts
// them when there are more than a few, still naming those to hand over, and
// any abandoned one, which will never merge.
func after(t Task, deps []pendingDep) string {
	var all, handOver, abandoned []string
	for _, d := range deps {
		n := namedFrom(t, d.Task, taskNumber(d.Task))
		switch {
		case d.untilHandOver:
			n += "'s hand-over"
			handOver = append(handOver, n)
		case d.Status() == Abandoned:
			abandoned = append(abandoned, n)
			n += " (abandoned)"
		}
		all = append(all, n)
	}
	if len(deps) <= afterNamed {
		return "after " + strings.Join(all, ", ")
	}
	note := fmt.Sprintf("after %d tasks", len(deps))
	if len(handOver) > 0 {
		note += ", including " + strings.Join(handOver, ", ")
	}
	if len(abandoned) > 0 {
		note += ", " + strings.Join(abandoned, ", ") + " abandoned"
	}
	return note
}

// taskNumber is the NNN a task's ID starts with, or its whole ID when it has none.
func taskNumber(t Task) string {
	if _, ok := fileNumber(t.Path); !ok {
		return t.ID()
	}
	n, _, _ := strings.Cut(t.ID(), "-")
	return n
}
