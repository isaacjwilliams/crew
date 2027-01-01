package main

// Making tasks and readying them (crew new, crew ready), the checks a build's
// hand-over passes, and where a task's branch and PR stand against its base.

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A branch name the lead picks. It also names the task's ID, its worktree and
// (with Worktrunk) the per-worktree databases, so it's short and filesystem-safe.
var branchName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func init() {
	addCommand("new", cmdNew)
	addHelp(helpEntry{
		section: helpTasks,
		order:   10,
		usage:   `crew new "<title>" [--kind KIND] [--informs TASK --answers ITEM] [--fixes TASK] [--branch NAME] [--on TASK] [--goal GOAL] [--project P]`,
		text: `Create a draft task; prints its path. KIND is build
(the default); fix, for a defect live in production;
refine, for any other change to existing work; or
spike, which tries a path and reports instead of
making a PR. --informs ties a spike to the draft
TASK it informs, and --answers to the item still
to learn, ITEM, that it answers (crew show TASK
lists them); --fixes ties a fix to the merged TASK
that introduced the defect, or unknown.
NAME is the branch without BRANCH_PREFIX (default:
from title). --on stacks it on TASK's unmerged
branch; --goal makes it one of GOAL's tasks`,
	})
}

// crew new "<title>" [--kind KIND] [--informs TASK --answers ITEM] [--fixes TASK] [--branch NAME] [--on TASK] [--goal GOAL] [--project P]
func cmdNew(c *Crew, args []string) error {
	_, err := c.newTask(args, true)
	return err
}

// newTask makes a draft task, prints its path when show is set, and returns it.
func (c *Crew) newTask(args []string, show bool) (Task, error) {
	const use = `crew new "<title>" [--kind KIND] [--informs TASK --answers ITEM] [--fixes TASK] [--branch NAME] [--on TASK] [--goal GOAL] [--project P]`
	var proj, name, on, goal, kindArg, informs, answers, fixes string
	title, err := parseText(args, map[string]*string{"--project": &proj, "--branch": &name, "--on": &on, "--goal": &goal,
		"--kind": &kindArg, "--informs": &informs, "--answers": &answers, "--fixes": &fixes}, use)
	if err != nil {
		return Task{}, err
	}
	if title == "" {
		return Task{}, usage(use)
	}
	kind := KindBuild
	if kindArg != "" {
		kind = Kind(kindArg)
	}
	rules, ok := kind.rules()
	if !ok {
		return Task{}, fail("--kind must be %s, not '%s'", kindNames(), kindArg)
	}
	links := map[string]string{"informs": informs, "fixes": fixes}
	for key, value := range links {
		if value != "" && key != rules.link {
			return Task{}, fail("a %s task doesn't take --%s", kind, key)
		}
	}
	// --answers on its own: whether the draft has the item, open, is checked
	// once the draft is found, under the lock.
	switch {
	case answers != "" && rules.linkTo != Draft:
		return Task{}, fail("a %s task doesn't take --answers", kind)
	case answers != "" && links[rules.link] == "":
		return Task{}, fail("--answers names an item still to learn of the draft the spike informs: name the draft with --%s", rules.link)
	}
	if name != "" && (!branchName.MatchString(name) || len(name) > 40) {
		return Task{}, fail("--branch '%s': use a few lowercase words joined by hyphens, at most 40 characters, without the prefix (e.g. fix-invoice-rounding)", name)
	}
	if proj, err = c.oneProject(proj); err != nil {
		return Task{}, err
	}
	p, err := c.loadProject(proj)
	if err != nil {
		return Task{}, err
	}
	if err := c.lock(); err != nil {
		return Task{}, err
	}

	base := p.DefaultBranch()
	var parent Task
	var gid string
	if goal != "" {
		f, matches := c.resolveIn(goal, c.files("goals", proj))
		if f == "" {
			return Task{}, ambiguousFail(goal, matches, "--goal '%s' doesn't match exactly one goal in %s", goal, proj)
		}
		g := Goal{Doc{Path: f}}
		if st := g.Status(); st != GoalDraft && st != GoalRunning {
			return Task{}, fail("goal %s is '%s'; only a draft or running goal takes new tasks", g.ID(), st)
		}
		gid = g.ID()
	}
	if on != "" {
		f, matches := c.resolveIn(on, c.files("tasks", proj))
		if f == "" {
			return Task{}, ambiguousFail(on, matches, "--on '%s' doesn't match exactly one task in %s", on, proj)
		}
		parent = Task{Doc{Path: f}}
		if st := parent.Status(); st.Finished() {
			return Task{}, fail("%s is '%s', so it has no open branch to stack on", parent.ID(), st)
		}
		if err := stackRefusal(kind, parent, parent.Kind()); err != nil {
			return Task{}, err
		}
		base = parent.Branch()
	}
	link := links[rules.link]
	if link != "" {
		if link, err = c.resolveLink(proj, rules, link); err != nil {
			return Task{}, err
		}
	}
	// A task that informs a draft answers one of its items still to learn. The
	// SpikeOpened record that says which joins the draft's records.
	var draft Task
	var draftRecords []Record
	if rules.linkTo == Draft && link != "" {
		draft = Task{Doc{Path: filepath.Join(p.Dir, "tasks", link+".md")}}
		if draftRecords, err = itemToAnswer(kind, draft, answers); err != nil {
			return Task{}, err
		}
	}

	n := c.nextNumber("tasks", proj)
	s := name
	if s == "" {
		s = strings.TrimSuffix(cut(slugify(title), 40), "-")
	}
	if s == "" {
		s = fmt.Sprintf("task-%d", n)
	}
	id := fmt.Sprintf("%03d-%s", n, s)
	branch := p.Settings["BRANCH_PREFIX"] + s
	if c.branchTaken(p, branch) {
		branch = fmt.Sprintf("%s-%d", branch, n)
	}
	if !gitOK(".", "check-ref-format", "--branch", branch) {
		return Task{}, fail("'%s' isn't a valid branch name; check BRANCH_PREFIX", branch)
	}
	t := Task{Doc{Path: filepath.Join(p.Dir, "tasks", id+".md")}}
	if err := c.fromTemplate("task.md", t.Path, map[string]string{
		"ID": id, "TITLE": strings.ReplaceAll(title, `"`, "'"), "PROJECT": proj, "KIND": string(kind), "BASE": base, "BRANCH": branch,
		"PRE_PR_REVIEW": p.Settings["PRE_PR_REVIEW"], "PR_MODE": p.Settings["PR_MODE"], "NOW": now(),
	}); err != nil {
		return Task{}, err
	}
	msg := "created as a " + string(kind)
	if link != "" {
		t.Set(rules.link, link)
		msg += ", " + rules.link + " " + link
	}
	if answers != "" {
		r := newRecord("crew new", draftRecords)
		r.Payload = &SpikeOpened{Item: answers, Spike: id}
		if err := draft.AddRecords(r); err != nil {
			// A spike without its record would read as one opened before crew
			// kept the tie, so it goes too.
			return Task{}, errors.Join(err, os.Remove(t.Path))
		}
		msg += " (item " + answers + ")"
	}
	if parent.Path != "" {
		t.Set("depends_on", parent.ID())
		msg += ", stacked on " + parent.ID()
	}
	if gid != "" {
		t.Set("goal", gid)
		msg += ", for goal " + gid
	}
	t.Log(msg)
	c.commit("new " + proj + "/" + id)
	if show {
		fmt.Println(t.Path)
	}
	return t, nil
}

// itemToAnswer reads the records of the draft a new task of kind informs, and
// checks that item, the draft's item still to learn that the task answers, is
// named and open. It returns the records, which the task's SpikeOpened record
// joins.
func itemToAnswer(kind Kind, draft Task, item string) ([]Record, error) {
	if item == "" {
		return nil, fail("a %s that informs a draft answers one of its items still to learn: name it with --answers ITEM "+
			"(crew show %s lists them, and crew to-learn %s \"<item>\" adds one)", kind, draft.ID(), draft.ID())
	}
	records, err := draft.Records()
	if err != nil {
		return nil, fail("can't read what %s still has to learn: %v", draft.ID(), err)
	}
	return records, openItemRefusal(draft, learnItems(records), item)
}

// resolveLink is what a task of a kind with rules r records as its link: the ID
// of the one task in proj that value names, which must have the status r.linkTo,
// or "unknown" where r takes that. A fix's "12" is recorded as "012-<slug>".
func (c *Crew) resolveLink(proj string, r kindRules, value string) (string, error) {
	takes := fmt.Sprintf("a %s task in %s", r.linkTo, proj)
	if r.linkUnknown {
		takes += ", or unknown"
	}
	if value == "" {
		return "", mustBe(r.link, takes, value)
	}
	if r.linkUnknown && value == "unknown" {
		return value, nil
	}
	f, matches := c.resolveIn(value, c.files("tasks", proj))
	if f == "" {
		return "", ambiguousFail(value, matches, "%s must be %s; '%s' doesn't match exactly one task", r.link, takes, value)
	}
	linked := Task{Doc{Path: f}}
	if st := linked.Status(); st != r.linkTo {
		return "", fail("%s must be %s; %s is '%s'", r.link, takes, linked.ID(), st)
	}
	return linked.ID(), nil
}

// ambiguousFail lists the matches of an ambiguous argument, if there are any,
// then fails with the message.
func ambiguousFail(arg string, matches []string, format string, a ...any) error {
	if len(matches) > 1 {
		fmt.Fprintln(os.Stderr, "crew: "+ambiguous(arg, matches))
	}
	return fail(format, a...)
}

// fromTemplate writes templates/<name> to path, with each {{KEY}} replaced.
func (c *Crew) fromTemplate(name, path string, vals map[string]string) error {
	b, err := os.ReadFile(c.path("templates", name))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(fillIn(string(b), vals)+"\n"), 0o644)
}

// fillIn is text with each {{KEY}} replaced by its value, and no line breaks at
// its end. A {{KEY}} inside a value stays as it is.
func fillIn(text string, vals map[string]string) string {
	var pairs []string
	for k, v := range vals {
		pairs = append(pairs, "{{"+k+"}}", v)
	}
	return strings.NewReplacer(pairs...).Replace(strings.TrimRight(text, "\n"))
}

// nextNumber is one more than the highest NNN- among a project's tasks or goals.
func (c *Crew) nextNumber(kind, proj string) int {
	max := 0
	for _, f := range c.files(kind, proj) {
		if n, ok := fileNumber(f); ok && n > max {
			max = n
		}
	}
	return max + 1
}

// branchTaken: the branch is in the repo, on origin, or another task's.
func (c *Crew) branchTaken(p *Project, branch string) bool {
	if gitOK(p.Repo(), "show-ref", "--verify", "--quiet", "refs/heads/"+branch) ||
		gitOK(p.Repo(), "show-ref", "--verify", "--quiet", "refs/remotes/origin/"+branch) {
		return true
	}
	for _, t := range c.tasks(p.Name) {
		if t.Branch() == branch {
			return true
		}
	}
	return false
}

func init() {
	addCommand("ready", cmdReady)
	addHelp(helpEntry{
		section: helpTasks,
		order:   20,
		usage:   `crew ready TASK`,
		text: `Check the brief is complete for its kind, with
nothing open still to learn, and mark it
ready. A build needs a Goal, Acceptance criteria,
a Size and a risk tier, and nothing under
Structure, Plan or Constraints and conventions. A
fix also needs fixes and missed_by`,
	})
}

// crew ready TASK: the brief is complete, so the task can be dispatched.
func cmdReady(c *Crew, args []string) error {
	if len(args) == 0 {
		return usage("crew ready TASK")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	rules, err := t.rules()
	if err != nil {
		return fail("%v", err)
	}
	// Before the sections it misses, which an old brief's rewrite fills in.
	if err := t.DesignInBrief(); err != nil {
		return fail("%v", err)
	}
	var missing []string
	for _, h := range rules.brief {
		if t.Section(h) == "" {
			missing = append(missing, strings.TrimPrefix(h, "## "))
		}
	}
	if len(missing) > 0 {
		return fail("brief is incomplete, fill in: %s", strings.Join(missing, " "))
	}
	// A build's worker shows evidence for each criterion by its number, so each
	// is a "- " item, with any detail indented under it. Every kind's brief is
	// written the same way.
	for _, l := range strings.Split(t.Section("## Acceptance criteria"), "\n") {
		if !strings.HasPrefix(l, "- ") && !strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "\t") {
			return fail("write each acceptance criterion as a '- ' item, any detail indented under it; this line isn't one: %s", l)
		}
	}
	// Under the lock, so a crew to-learn can't add an item between this count
	// and the status it decides.
	if err := c.lock(); err != nil {
		return err
	}
	items, err := t.StillToLearn()
	if err != nil {
		return fail("can't read what %s still has to learn: %v", t.ID(), err)
	}
	if n := openItems(items); n > 0 {
		return fail("%d item(s) still to learn are open: answer each, with a spike where it needs trying (crew new --kind spike --informs %s --answers ITEM), then settle it with crew learned %s ITEM ANSWER", n, t.ID(), t.ID())
	}
	if rules.pr && !t.Risk().Valid() {
		return fail("set its risk: crew set %s risk low|medium|high", t.ID())
	}
	for _, key := range rules.keys {
		if _, err := c.checkValue(t.Project(), key, t.Get(key)); err != nil {
			return fail("%v: crew set %s %s <value>", err, t.ID(), key)
		}
	}
	if st := t.Status(); !st.BeforeDispatch() {
		return fail("task is '%s', not draft", st)
	}
	if err := t.SetStatus(Ready, "crew ready"); err != nil {
		return err
	}
	t.Touch()
	c.commit("ready " + t.ID())
	fmt.Println("ready: " + t.ID())
	return nil
}

// checkReadyForUser checks a build is ready for the user: the evidence recorded
// shows every acceptance criterion holding on the code they would merge
// (checkEvidence), a high-risk task has a security review (which a branch that
// touches a sensitive path needs), no security finding is still to be dealt
// with, and automated review has run, while it's on for the task. What a step
// can settle it refuses with a handOverRefusal; any other error is a plain one.
// It may raise the task's risk. Call it with the ledger lock held.
func (c *Crew) checkReadyForUser(p *Project, t Task) error {
	if t.PR() == "" && t.Get("pr_mode") != "none" {
		return refuse("RefusedNoPR", worker.HandingOver.RefusedNoPR,
			"task has no PR")
	}
	if err := checkEvidence(t, p.Repo()); err != nil {
		return err
	}
	// A raise stands even when the hand-over is refused below: the branch
	// touches a sensitive path whatever happens next.
	raised, err := raiseRisk(t, p, true)
	if err != nil {
		return fail("%v", err)
	}
	if raised != "" {
		c.printf("%s\n", raised)
		c.commit("raise risk " + t.ID())
	}
	records, err := t.Records()
	if err != nil {
		return fail("can't tell whether this task's security findings are dealt with: %v", err)
	}
	if _, open := openSecurityFindings(records); open {
		return refuse("RefusedSecurity", worker.HandingOver.RefusedSecurity,
			"nothing on record says what was done about what its security review found")
	}
	awaitsSecurity, err := t.AwaitsSecurityReview()
	if err != nil {
		return fail("can't tell whether this task's security review is recorded: %v", err)
	}
	if awaitsSecurity {
		return refuse("RefusedSecurity", worker.HandingOver.RefusedSecurity,
			"no security review recorded, and the task is high risk")
	}
	awaits, err := t.AwaitsAutomatedReview(p.Settings["AUTO_REVIEWS"])
	if err != nil {
		return fail("can't tell whether automated review has run for this task: %v", err)
	}
	if awaits {
		return refuse(moveRefusedNoReview, worker.HandingOver.RefusedNoReview,
			"automated review hasn't run for this task")
	}
	return nil
}

// A handOverRefusal is a hand-over crew's checks refused: why, which the step
// that settles it is told, and the move that takes the driver to that step.
type handOverRefusal struct {
	why  string
	next stepMove
}

func (r handOverRefusal) Error() string { return r.why }

// refuse refuses a hand-over for why. enter is the move the driver makes for the
// refusal, stored under the name move.
func refuse[S worker.Step](move string, enter func(from worker.HandingOver, why string) S, why string) error {
	return handOverRefusal{why, stepMove{move, enter(worker.HandingOver{}, why)}}
}

// prBodyEdit is a body for the driver to write to a PR: the body on record,
// and, unless the project follows its repo's own PR conventions, the commits no
// automated review has read (unreadIn) and the Evidence list from the evidence
// records (handOverBody). Each hand-over writes it again, so both follow the
// newest records and the branch as it is.
type prBodyEdit struct {
	url, body string
}

// prBodyFor is the edit that writes the task's whole PR body to its PR. It
// comes once nothing else refuses: the list then has an item for every criterion,
// and evidence from the branch as it is now. It refuses a body that has no room for
// that list.
func prBodyFor(p *Project, t Task, records []Record, unread unreadWork) (prBodyEdit, error) {
	body, ok := handOverBody(unread, p, t, records)
	if !ok {
		return prBodyEdit{}, refuse("RefusedNoText", worker.HandingOver.RefusedNoText, "no PR body recorded")
	}
	if fit := evidenceFitIn(p, t, records, unread); fit.tooLong() {
		return prBodyEdit{}, refuseEvidence(fit.why())
	}
	return prBodyEdit{t.PR(), body}, nil
}

// readTaskPRs reads the PRs crew places a task by (noteBases), before crew takes
// the lock, so a slow network doesn't hold up other crew commands: the task's
// own and its parent's, as GitHub has them now (the parent's may have merged
// since crew sync looked), each nil when there's none to read. When it can't
// read the parent's, it returns the task's own beside the error, for a caller
// that can go on without the parent's. Fetch origin after it, so a merge GitHub
// reported is in the refs a rebase is planned from.
func (c *Crew) readTaskPRs(p *Project, t Task) (*gitHubPR, *gitHubPR, error) {
	var onGitHub, parentOnGitHub *gitHubPR
	if t.PR() != "" {
		read, err := p.readPR(t.PR(), ghLimit)
		if err != nil {
			return nil, nil, fail("couldn't read the PR: gh pr view %s failed", t.PR())
		}
		onGitHub = &read
	}
	if parent, ok := c.branches(p.Name).parentOf(t); ok && parent.Status().InFlight() && parent.PR() != "" {
		read, err := p.readPR(parent.PR(), ghLimit)
		if err != nil {
			return onGitHub, nil, fail("couldn't read %s's PR: gh pr view %s failed", parent.ID(), parent.PR())
		}
		parentOnGitHub = &read
	}
	return onGitHub, parentOnGitHub, nil
}

// noteBases records what onGitHub and parentOnGitHub say, as crew sync would,
// and where t's branch starts on its parent's now.
// crew sync may not have looked since the worker opened or moved its PR, since
// the parent merged, or since a rebase moved the branch off base_sha. Call it
// with the lock held.
func (c *Crew) noteBases(p *Project, t Task, onGitHub, parentOnGitHub *gitHubPR) error {
	parent, stacked := c.branches(p.Name).parentOf(t)
	changed := onGitHub != nil && onGitHub.record(t)
	if stacked && parentOnGitHub != nil {
		recorded := parentOnGitHub.record(parent)
		merged, err := parentOnGitHub.noteMerge(parent, byCrewDrive)
		if err != nil {
			return fail("%s merged, but crew can't record it: %v", parent.ID(), err)
		}
		changed = changed || recorded || merged
	}
	if stacked {
		moved, err := noteBaseSHA(t, parent, p.Repo())
		if err != nil {
			return fail("%s: can't record base_sha: %v", t.ID(), err)
		}
		changed = changed || moved
	}
	if changed {
		c.commit("sync " + p.Name + "/" + t.ID())
	}
	return nil
}

// offBase is how a task's branch or PR is off the task's base. The zero offBase
// is a task with nothing to move. At most one of abandoned, rebase and astray is
// set, and it's settled before the retarget, which may be due beside a rebase or
// astray.
type offBase struct {
	abandoned string // the task it's stacked on (abandonedParent), when that was abandoned: the branch has nowhere to move
	rebase    rebase // what moves the branch, when that's what is due
	retarget  bool   // the PR has to move (retargetReason)
	astray    bool   // no rebase is due, but the branch doesn't start on its base (startsOnBase): it holds commits the base lacks
}

// offBase says how t's branch or PR is off t's base, from the ledger, and from
// git as last fetched. A stacked task's branch belongs on its parent's latest
// commit, or on what the parent merged into, and every task's PR targets its
// base.
func (c *Crew) offBase(p *Project, t Task) (offBase, error) {
	idx, repo := c.branches(p.Name), p.Repo()
	parent, stacked := idx.parentOf(t)
	if gone, ok := idx.abandonedParent(t); ok {
		return offBase{abandoned: gone.ID()}, nil
	}
	off := offBase{retarget: idx.retargetReason(t, repo) != ""}
	if !stacked {
		off.astray = !startsOnBase(t, repo)
		return off, nil
	}
	var err error
	off.rebase, err = idx.rebaseFor(t, parent, repo)
	// The branch can hold its parent's latest commit and commits the parent lacks:
	// an old parent's, once the task moved to that one's own base, or commits the
	// parent's branch has since dropped.
	off.astray = err == nil && off.rebase.reason == "" && idx.restackTarget(t, repo) != "" && !startsOnBase(t, repo)
	return off, err
}

// staleReview says why r, an automated review of the task, didn't read its
// branch's own commits as they are now, or nothing: it read from another fork
// point than the branch has on its base now, or up to a commit the branch no
// longer holds. A rebase after the review does both. Commits after the review
// don't make it stale: fixes for its fix-later and nitpick findings come after
// it. A review recorded without a range (crew migrate's, from a Range line it
// couldn't read), or a branch with no fork point on origin's base, isn't
// judged.
func staleReview(t Task, r AutomatedReview, repo string) string {
	branch := "refs/heads/" + t.Branch()
	if r.Fork == "" {
		return ""
	}
	fork, _ := git(repo, "merge-base", "refs/remotes/origin/"+t.Base(), branch)
	if fork == "" {
		return ""
	}
	if read, _ := git(repo, "rev-parse", "--verify", "--quiet", r.Fork+"^{commit}"); read == "" || read != fork {
		return fmt.Sprintf("it read from %s, and your branch now leaves origin/%s at %s", cut(r.Fork, 12), t.Base(), cut(fork, 12))
	}
	if !gitOK(repo, "merge-base", "--is-ancestor", r.Head, branch) {
		return fmt.Sprintf("your branch no longer holds %s, where it ended", cut(r.Head, 12))
	}
	return ""
}

// checkEvidence refuses evidence that can't reach the user. It decides from the
// evidence recorded through crew (recordedEvidence) alone, and refuses:
//   - an acceptance criterion with no evidence recorded;
//   - evidence recorded as not run, unless it's a user check (userChecks);
//   - evidence whose check failed;
//   - evidence whose check the user asked to run again (EvidenceOverruled);
//   - evidence that ran on other work than the branch has now. A restack, or a
//     merge of the base that git made on its own, keeps evidence current
//     (branchWork.unchangedSince), and so does crew's judge when it keeps the
//     evidence for the work the branch has now (evidenceStanding).
//
// Until crew migrate, a project's records can't be read, so it refuses first,
// with a message that names crew migrate, rather than take there to be no
// evidence.
func checkEvidence(t Task, repo string) error {
	n := len(t.AcceptanceCriteria())
	if n == 0 {
		return refuse(moveRefusedCriteria, worker.HandingOver.RefusedCriteria,
			"## Acceptance criteria has no '- ' items to show evidence for")
	}
	records, err := t.Records()
	if err != nil {
		return fail("can't read the evidence recorded for this task: %v", err)
	}
	userChecked, _ := userChecks(t.AcceptanceCriteria(), records)
	// Only the evidence's commit goes into recorded: Gaps and Naming need no more.
	recorded := Evidence{}
	flawed := map[flaw][]int{}
	evidence := recordedEvidence(records)
	for _, c := range slices.Sorted(maps.Keys(evidence)) {
		if c > n {
			continue // a criterion the brief no longer has
		}
		recorded[c] = EvidenceItem{Commit: evidence[c].Evidence().Commit}
		_, userCheck := userChecked[c]
		if f := flawIn(evidence[c], userCheck, records); f != "" {
			flawed[f] = append(flawed[f], c)
		}
	}
	if gaps := recorded.Gaps(n); len(gaps) > 0 {
		return refuseEvidence(fmt.Sprintf("no evidence recorded for acceptance criteria %s of %d", numberList(gaps), n))
	}
	if criteria := flawed[flawNotRun]; len(criteria) > 0 {
		return refuseEvidence(fmt.Sprintf("evidence for acceptance criteria %s is recorded as not run", numberList(criteria)))
	}
	if criteria := flawed[flawFailed]; len(criteria) > 0 {
		return refuseEvidence(fmt.Sprintf("the newest evidence for acceptance criteria %s says the check failed", numberList(criteria)))
	}
	if criteria := flawed[flawOverruled]; len(criteria) > 0 {
		return refuseEvidence(fmt.Sprintf("the user asked for the checks of acceptance criteria %s to run again", numberList(criteria)))
	}
	work, err := ownWork(t, repo)
	if err != nil {
		return fail("couldn't check the evidence: %v", err)
	}
	// A criterion's evidence is stale when it doesn't count for the branch's work
	// at either tip: the user may merge either one. When the branch here has the
	// work and only origin lacks it, a push is all that's missing.
	standing := newEvidenceStanding(t, repo, records)
	var stale []int
	staleHere := false
	for _, c := range slices.Sorted(maps.Keys(recorded)) {
		isStale := false
		for _, w := range work {
			holds, err := standing.holdsFor(evidence[c], w)
			if err != nil {
				return fail("couldn't check the evidence: %v", err)
			}
			isStale = isStale || !holds
			staleHere = staleHere || !holds && w.here()
		}
		if isStale {
			stale = append(stale, c)
		}
	}
	items := recorded.Naming(stale)
	// Not a handOverRefusal: a push settles it, not a step, and the driver pushes
	// the branch before it hands over.
	if items != "" && !staleHere && slices.ContainsFunc(work, branchWork.here) {
		return fail("evidence for acceptance criteria %s ran on work the branch on origin doesn't have yet", items)
	}
	if items != "" {
		return refuseEvidence(fmt.Sprintf("evidence for acceptance criteria %s ran on other work than the branch has now, here and on origin", items))
	}
	return nil
}

// refuseEvidence refuses a hand-over whose evidence has to be gathered again.
func refuseEvidence(why string) error {
	return refuse(moveRefusedEvidence, worker.HandingOver.RefusedEvidence, why)
}

// numberList is the numbers ns, comma-separated.
func numberList(ns []int) string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ", ")
}
