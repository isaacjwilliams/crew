package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

func init() {
	addCommand("gardener", cmdGardener)
	addHelp(helpEntry{
		section: helpReview,
		order:   20,
		usage:   `crew gardener [--all|--project P]`,
		text: `Run the gardener over newly merged commits, and
the misses agent over your comments on newly
merged PRs`,
	})
}

// crew gardener [--all|--project P]: the gardener over each project's commits
// merged since its last run, and the misses agent over its tasks merged since
// its last run. It exits 1 if any project's run fails.
func cmdGardener(c *Crew, args []string) error {
	for _, tool := range []string{"git", "claude"} {
		if err := c.tools.need(tool); err != nil {
			return err
		}
	}
	if err := c.requireHost(); err != nil {
		return err
	}
	proj, all := "", false
	for len(args) > 0 {
		switch {
		case args[0] == "--all":
			all, args = true, args[1:]
		case args[0] == "--project" && len(args) > 1:
			proj, args = args[1], args[2:]
		default:
			return usage("crew gardener [--all|--project P]")
		}
	}
	if !all {
		var err error
		if proj, err = c.oneProject(proj); err != nil {
			return err
		}
	}
	projects := c.projects(proj)
	os.MkdirAll(c.path("logs"), 0o755)
	failed := false
	for _, name := range projects {
		if err := c.garden(name); err != nil {
			report(err)
			warn("%s: gardener run failed", name)
			failed = true
		}
	}
	if failed {
		return exitQuietly(1)
	}
	return nil
}

// gardenerCheckout is the working directory the gardener and the misses agent
// share: a detached checkout of origin/DEFAULT_BRANCH.
func gardenerCheckout(p *Project) string {
	return filepath.Join(p.WorkRoot(), p.Name, "_gardener")
}

// garden runs the gardener and the misses agent over one project, unless it's
// paused.
func (c *Crew) garden(name string) error {
	p, err := c.loadProject(name)
	if err != nil {
		return err
	}
	if p.Paused() {
		fmt.Printf("%s: paused; skipped\n", name)
		return nil
	}
	wt := gardenerCheckout(p)
	if err := p.detachedCheckout(wt); err != nil {
		return err
	}
	// Each run keeps its own cursor, so one failing doesn't hold back the other.
	failed := false
	for _, run := range []func(*Project, string) error{c.runGardener, c.sortMisses} {
		if err := run(p, wt); err != nil {
			report(err)
			failed = true
		}
	}
	if failed {
		return exitQuietly(1)
	}
	return nil
}

// runGardener runs the gardener in wt, a checkout of the default branch, over
// the project's proposals and the branch's commits since the one in
// gardener.last. The first run's commits start from GARDENER_LOOKBACK. With no
// new commits it still runs while a proposal is open: a task or a plan can make
// one obsolete without a commit.
func (c *Crew) runGardener(p *Project, wt string) error {
	head, _ := git(wt, "rev-parse", "HEAD")
	lastFile := filepath.Join(p.Dir, "gardener.last")
	b, _ := os.ReadFile(lastFile)
	last := strings.TrimRight(string(b), "\n")
	var base string
	if last != "" && gitOK(wt, "merge-base", "--is-ancestor", last, head) {
		base = last
	} else {
		base, _ = git(wt, "rev-list", "-1", "--before="+p.Settings["GARDENER_LOOKBACK"], head)
	}
	rng := head
	if base != "" {
		rng = base + ".." + head
	}
	// The count is 0 when nothing has merged since gardener.last, and when
	// nothing merged in the first run's lookback.
	count, _ := git(wt, "rev-list", "--count", rng)
	isOpen := func(f string) bool { return (Doc{f}).Get("status") == "open" }
	if count == "0" && !slices.ContainsFunc(c.files("proposals", p.Name), isOpen) {
		// A first run records where it stopped, so the next reads from here
		// rather than from the lookback.
		os.WriteFile(lastFile, []byte(head+"\n"), 0o644)
		fmt.Printf("%s: no new commits and no open proposals\n", p.Name)
		return nil
	}
	promptRange, activity, commitNote := "none: no new commits since the last run", "no new commits; reading the proposals", "no new commits"
	if count != "0" {
		promptRange = fmt.Sprintf("%s (%s commits on origin/%s)", rng, count, p.DefaultBranch())
		activity = fmt.Sprintf("reviewing %s commits (%s)", count, rng)
		commitNote = rng
	}
	// A cleanup proposal is a PR's worth of work, and the gardener can't read
	// the setting itself. 0 sets no limit.
	maxLines := p.Settings["MAX_PR_LINES"]
	if maxLines == "0" {
		maxLines = "no limit"
	}
	prompt := fmt.Sprintf("Project: %s\nProposals directory: %s\nTasks directory: %s\nProposal template: %s\nCommit range to review: %s\nMost lines a PR may change: %s\nToday's date: %s\nFollow your process and write proposals only into the proposals directory.",
		p.Name, filepath.Join(p.Dir, "proposals"), filepath.Join(p.Dir, "tasks"), c.path("templates/proposal.md"), promptRange, maxLines, time.Now().Format("2006-01-02"))
	if err := c.runAgent(p, wt, agent.Gardener, activity, prompt); err != nil {
		return err
	}
	return c.advance(lastFile, head, "gardener "+p.Name+" ("+commitNote+")")
}

// sortMisses runs the misses agent over the project's tasks merged after
// missesSince that have the user's comments after an automated review, in wt, a
// checkout of the default branch. The prompt names each task's comments, so the
// agent sorts exactly those. misses.last then holds the newest merge time the
// run read.
func (c *Crew) sortMisses(p *Project, wt string) error {
	lastFile := filepath.Join(p.Dir, "misses.last")
	since, err := missesSince(p, wt, lastFile)
	if err != nil {
		return err
	}
	tasks, newest, err := tasksToSort(c.tasks(p.Name), since, time.Now())
	if err != nil {
		return err
	}
	if len(tasks) == 0 {
		fmt.Printf("%s: no newly merged tasks with your comments after automated review\n", p.Name)
		return nil
	}
	var list strings.Builder
	for _, t := range tasks {
		fmt.Fprintf(&list, "- %s\n", t.task.Path)
		for _, cm := range t.comments {
			fmt.Fprintf(&list, "  - round %d, after automated review %d: %s\n", cm.Round, cm.Review.Number, cm.Comment.name())
		}
	}
	prompt := fmt.Sprintf("Project: %s\nProposals directory: %s\nProposal template: %s\nCrew's review rubric: %s\nCrew's worker instructions: %s\nCrew's brief review instructions: %s\nToday's date: %s\nTasks to read, and the comments to sort in each:\n%sFollow your process and write proposals only into the proposals directory.",
		p.Name, filepath.Join(p.Dir, "proposals"), c.path("templates/proposal.md"), c.path(".claude/skills/pr-review/rubric.md"), c.path("agents/implementer.md"), c.path("agents/brief-reviewer.md"), time.Now().Format("2006-01-02"), list.String())
	if err := c.runAgent(p, wt, agent.Misses, fmt.Sprintf("sorting your comments on %d merged task(s)", len(tasks)), prompt); err != nil {
		return err
	}
	return c.advance(lastFile, newest.Format(time.RFC3339), fmt.Sprintf("misses %s (%d tasks)", p.Name, len(tasks)))
}

// A merged task for the misses agent, and the comments in it to sort: the
// user's comments after an automated review.
type taskToSort struct {
	task     Task
	comments []CommentAfterReview
}

// tasksToSort picks, from tasks, those merged after since that have the
// user's comments after an automated review, and returns them with the newest
// of their merge times. It fails when it can't read a merged task's status
// history or automated reviews, so the run never moves its cursor past a task
// it didn't read.
//
// A merge time is when crew sync recorded the merge, so a task synced late
// still comes after since. It compares merge times to the minute, as the Log
// gave them before status records: so a cursor an older crew set never comes
// before the merge it was set from. Another task merged in now's minute would
// tie with the cursor this run sets, and be skipped, so it leaves those for
// the next run.
func tasksToSort(tasks []Task, since, now time.Time) ([]taskToSort, time.Time, error) {
	thisMinute := now.Truncate(time.Minute)
	var picked []taskToSort
	newest := since
	for _, t := range tasks {
		if t.Status() != Merged {
			continue
		}
		changes, err := t.StatusHistory()
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("%s: %w", t.ID(), err)
		}
		merged := mergedAt(changes).Truncate(time.Minute)
		if !merged.After(since) || !merged.Before(thisMinute) {
			continue
		}
		reviews, err := t.AutomatedReviews()
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("%s: %w", t.ID(), err)
		}
		comments, err := t.CommentsAfterReview(reviews)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("%s: %w", t.ID(), err)
		}
		if len(comments) > 0 {
			picked = append(picked, taskToSort{t, comments})
			if merged.After(newest) {
				newest = merged
			}
		}
	}
	return picked, newest, nil
}

// missesSince is where the misses agent's run starts: the time in lastFile,
// or on the first run the date of the newest commit in wt before
// GARDENER_LOOKBACK. A repo younger than that has none, so the first run reads
// every merged task.
func missesSince(p *Project, wt, lastFile string) (time.Time, error) {
	b, err := os.ReadFile(lastFile)
	if errors.Is(err, os.ErrNotExist) {
		date, _ := git(wt, "log", "-1", "--format=%cI", "--before="+p.Settings["GARDENER_LOOKBACK"], "HEAD")
		since, _ := time.Parse(time.RFC3339, date)
		return since, nil
	} else if err != nil {
		return time.Time{}, err
	}
	since, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	if err != nil {
		return since, fail("%s: '%s' isn't a time", lastFile, strings.TrimSpace(string(b)))
	}
	return since, nil
}

// runAgent runs role once in wt, with config/gardener-settings.json, and
// writes its answer to a log of its own. doing says what the run is for. When
// the run fails, it warns with the agent's exit code, or that the run timed out.
func (c *Crew) runAgent(p *Project, wt string, role agent.Role, doing, prompt string) error {
	settings, err := readSettings(c.path("config/gardener-settings.json"))
	if err != nil {
		return err
	}
	logf := c.path("logs", string(role)+"-"+p.Name+"-"+time.Now().Format("20060102-1504")+".log")
	fmt.Printf("%s: %s — log: %s\n", p.Name, doing, logf)
	log, err := os.Create(logf)
	if err != nil {
		return err
	}
	gardener := c.claudeAgent(sessionLimit, "--permission-mode", "acceptEdits", "--permission-prompts", "none",
		"--max-turns", p.Settings["GARDENER_MAX_TURNS"], "--settings", c.sessionSettings(settings, p))
	answer, runErr := c.answer(context.Background(), gardener, agent.Spec{Role: role, Prompt: prompt,
		Dirs: []string{c.Home}, Group: proc.Group{Dir: wt}})
	if answer != "" {
		fmt.Fprintln(log, answer)
	}
	if runErr != nil {
		fmt.Fprintln(log, runErr)
	}
	log.Close()
	tailTo(os.Stdout, logf, 15)
	var timeout timedOut
	var x exitCoder
	switch {
	case errors.As(runErr, &timeout):
		warn("%s: %s %v; see %s", p.Name, role, timeout, logf)
	case errors.As(runErr, &x):
		warn("%s: %s exited with %d; see %s", p.Name, role, x.ExitCode(), logf)
	case runErr != nil:
		warn("%s: %s didn't finish; see %s", p.Name, role, logf)
	default:
		return nil
	}
	return exitQuietly(1)
}

// advance records a finished run: it writes cursor into file, and commits the
// ledger with msg.
func (c *Crew) advance(file, cursor, msg string) error {
	if err := os.WriteFile(file, []byte(cursor+"\n"), 0o644); err != nil {
		return err
	}
	if err := c.lock(); err != nil {
		return err
	}
	c.commit(msg)
	c.unlock()
	return nil
}
