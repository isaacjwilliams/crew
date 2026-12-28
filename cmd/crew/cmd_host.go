package main

// Which machine runs the crew (crew host), and the person's own crew (crew setup).

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func init() {
	addCommand("host", cmdHost)
	addHelp(helpEntry{
		section: helpSetup,
		order:   70,
		usage:   `crew host`,
		text:    `Which machine runs the crew, and this one's name`,
	})
	addHelp(helpEntry{
		section: helpSetup,
		order:   80,
		usage:   `crew host up [--take]`,
		text: `Run the crew on this machine: install, claim the
lease (--take: from another machine), clone missing
projects, enable the services`,
	})
	addHelp(helpEntry{
		section: helpSetup,
		order:   90,
		usage:   `crew host down [--force]`,
		text: `Hand over: stop the crew here and release the lease
(refused while a task has commits here that the next host
wouldn't get from origin, a spike's aside, or evidence
that its repo doesn't have)`,
	})
}

func cmdHost(c *Crew, args []string) error {
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "":
		if holder := c.holder(); holder != "" {
			fmt.Printf("crew runs on %s (since %s)\n", holder, c.leaseSince())
		} else {
			fmt.Println("no machine runs the crew")
		}
		fmt.Println("this machine: " + c.Host)
		return nil
	case "up":
		take := false
		for _, a := range args {
			if a != "--take" {
				return usage("crew host up [--take]")
			}
			take = true
		}
		return c.hostUp(take)
	case "down":
		force := false
		for _, a := range args {
			if a != "--force" {
				return usage("crew host down [--force]")
			}
			force = true
		}
		return c.hostDown(force)
	}
	return usage("crew host [up [--take] | down [--force]]")
}

// hostUp runs the crew on this machine: it installs, claims the lease, clones the
// projects this machine has no clone of, and enables the services.
func (c *Crew) hostUp(take bool) error {
	if !gitOK(c.Home, "remote", "get-url", "origin") {
		return fail("the home has no origin to claim the lease through")
	}
	if err := c.runSelf(os.Stdout, "install"); err != nil {
		return err
	}
	say("Claiming the lease for %s", c.Host)
	if err := c.claimLease(take); err != nil {
		return err
	}
	note("crew runs on %s", c.Host)
	c.cloneMissingProjects()
	c.trustWorkRoot()
	c.tools.enableServices()
	note("enabled %s", strings.Join(crewServices, " "))
	c.runSelf(os.Stdout, "doctor")
	return nil
}

// trustWorkRoot has the person accept Claude Code's trust dialog for WORK_ROOT, if
// they haven't yet. Workers start there in background sessions, which can't show
// the dialog. crew install has made the folder by now. crew waits for claude
// however the person leaves it, Ctrl+C or a closed terminal included, so host up
// always goes on to enable the services and run crew doctor. Doctor flags the
// folder if it still isn't trusted, as it does when there's no terminal to ask on.
func (c *Crew) trustWorkRoot() {
	home, _ := os.UserHomeDir()
	root := c.Settings["WORK_ROOT"]
	if trusted(home, root) || !isTerminal(os.Stdin) {
		return
	}
	say("Trusting %s, where workers run", tilde(home, root))
	note("Claude Code will ask whether you trust this folder. Accept, then type /exit.")
	cmd := c.claude()
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = root, os.Stdin, os.Stdout, os.Stderr
	// Ctrl+C and a closed terminal signal crew as well as claude. While claude runs
	// they're claude's: crew lends them, so they end only claude, as git does around
	// an editor. Ignoring them instead would make claude ignore them too.
	defer lendSignals(os.Interrupt, syscall.SIGHUP)()
	c.tools.runAtTerminal(cmd)
}

// runSelf runs another crew command in a process of its own, with its output to w.
func (c *Crew) runSelf(w io.Writer, args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, w, os.Stderr
	return quietly(cmd.Run())
}

// claimLease claims the lease for this machine by pushing the host file. A
// rejected push means another machine moved first: this claim is dropped and
// origin looked at again. Without take, a lease another machine holds is refused.
func (c *Crew) claimLease(take bool) error {
	if err := c.takeLock(); err != nil {
		return err
	}
	defer c.unlock()
	claimed := false
	for range 5 {
		if gitRun(c.Home, "pull", "-q", "--ff-only") != nil {
			return fail("the home has ledger commits origin hasn't and origin has commits it hasn't; settle that first (git -C %s status)", c.Home)
		}
		if holder := c.holder(); holder != "" && holder != c.Host && !take {
			return fail("crew runs on %s (since %s); crew host up --take moves it here", holder, c.leaseSince())
		}
		if err := os.WriteFile(c.path("host"), []byte(c.Host+"\n"), 0o644); err != nil {
			return err
		}
		if c.commitHost("host: " + c.Host) {
			claimed = true
			break
		}
		gitOK(c.Home, "reset", "-q", "--hard", "@{u}")
	}
	if !claimed {
		return fail("couldn't push the lease to origin")
	}
	os.Remove(c.leaseLost())
	return nil
}

// commitHost commits the host file and pushes it in the foreground: a lease counts
// only once origin has it. A rejected push is expected when another machine moved
// first, so git's message is left out; the caller says what failed. Like
// pushLedger, it doesn't push with -u.
func (c *Crew) commitHost(msg string) bool {
	gitOK(c.Home, "add", "--", "host")
	if !gitOK(c.Home, "diff", "--cached", "--quiet", "--", "host") {
		gitOK(c.Home, "commit", "-qm", msg, "--", "host")
	}
	return gitOK(c.Home, "push", "-q", "origin", "HEAD")
}

// cloneMissingProjects clones each registered project this machine has no clone
// of, into $WORK_ROOT/<p>/repo, and records it as this machine's.
func (c *Crew) cloneMissingProjects() {
	envs, _ := filepath.Glob(c.path("projects", "*", "project.env"))
	for _, env := range envs {
		pd := filepath.Dir(env)
		if isFile(filepath.Join(pd, "local.env")) {
			continue
		}
		p := filepath.Base(pd)
		s := c.Settings.clone()
		readEnvFile(env, s)
		remote := s["REMOTE"]
		if remote == "" {
			warn("%s has no REMOTE in project.env; run 'crew project add' in a clone of it", p)
			continue
		}
		clone := filepath.Join(c.Settings["WORK_ROOT"], p, "repo")
		if !isDir(filepath.Join(clone, ".git")) {
			os.MkdirAll(filepath.Dir(clone), 0o755)
			if gitRun(".", "clone", "-q", remote, clone) != nil {
				warn("couldn't clone %s for %s", remote, p)
				continue
			}
		}
		if c.runSelf(io.Discard, "project", "add", clone) != nil {
			warn("couldn't register %s for %s", clone, p)
		}
		note("%s: this machine's clone is %s", p, clone)
	}
}

// stopCrewJobs stops every background session crew started on this machine,
// as listed in as.
func (c *Crew) stopCrewJobs(as Agents) {
	for _, a := range as {
		if strings.HasPrefix(a.Name, "crew-") && a.open() && !c.stopJob(a.ID) {
			warn("background session %s didn't stop", a.ID)
		}
	}
}

// hostDown hands over: it stops the crew here and releases the lease, unless a
// worktree has work origin doesn't have. It keeps the lease if a task's driver or call
// won't stop.
func (c *Crew) hostDown(force bool) error {
	if err := c.lock(); err != nil {
		return err
	}
	err := c.refuseUnpushed(force)
	c.unlock() // the drivers take it to record how their calls ended, and pushNow may to rebase
	if err != nil {
		return err
	}
	// Sessions left running here would carry on beside the next host's. So before it
	// changes anything, crew makes sure that it can list them.
	if _, err := c.listAgents(); err != nil {
		return fail("not handing over, since crew can't stop its sessions here: %v", err)
	}
	c.tools.disableServices() // first, so no tick starts another driver
	const goOn = "crew still runs here, with its services off: run crew host down again, or crew host up to go on here"
	if err := c.quitDrivers(); err != nil {
		return fail("%v\n%s", err, goOn)
	}
	if !c.pushNow(os.Stderr) {
		warn("couldn't push every ledger commit before handing over")
	}
	if err := c.takeLock(); err != nil {
		return fail("%v\n%s", err, goOn)
	}
	// Another command may have started a session or a driver since, and a call that ended
	// may have left commits. With the lock held nothing starts, nor once the lease is gone.
	as, err := c.listAgents()
	if err != nil {
		return fail("crew can't stop its sessions here: %v\n%s", err, goOn)
	}
	c.stopCrewJobs(as)
	if err := errors.Join(c.refuseAtWork(), c.refuseUnpushed(force)); err != nil {
		return fail("%v\n%s", err, goOn)
	}
	if err := os.WriteFile(c.path("host"), nil, 0o644); err != nil {
		return fail("%v\n%s", err, goOn)
	}
	if !c.commitHost("host: none (" + c.Host + " stepped down)") {
		// This home has given up the lease by now, so crew host down would refuse here.
		return fail("couldn't push the handover to origin\ncrew still runs here as far as origin knows, with its services off: run crew host up to go on here")
	}
	fmt.Println("crew runs on no machine now; crew host up starts it on the next one")
	return nil
}

// refuseUnpushed fails, unless force, if a task has commits here that the next host wouldn't
// get from origin, a spike's aside, or if a project's evidence clone has commits its repo
// lacks. It goes by origin's branches, and the evidence repo's, as last fetched.
func (c *Crew) refuseUnpushed(force bool) error {
	if force {
		return nil
	}
	refused := false
	for _, name := range c.projects("") {
		p, err := c.ledgerProject(name)
		if err != nil {
			return fail("crew can't tell whether %s has work origin doesn't: %v", name, err)
		}
		if unsent, err := unsentEvidence(evidenceClone(p)); err != nil {
			fmt.Fprintf(os.Stderr, "  %s's evidence: %v\n", name, err)
			refused = true
		} else if unsent {
			fmt.Fprintf(os.Stderr, "  %s's evidence: its repo lacks commits that %s has (crew evidence --push sends them)\n", name, evidenceClone(p))
			refused = true
		}
		idx := c.branches(name)
		for _, t := range c.tasks(name) {
			if why := unpushedWork(p, t, cmp.Or(idx.effectiveBase(t), p.DefaultBranch())); why != "" {
				fmt.Fprintf(os.Stderr, "  %s: %s\n", t.ID(), why)
				refused = true
			}
		}
	}
	if refused {
		return fail("this machine has work origin doesn't; push it, or use --force to leave it behind")
	}
	return nil
}

// unpushedWork says what the next host wouldn't get of t's work here, or nothing. base is the
// branch t belongs on now. The next host takes the task's branch from origin's branch of that
// name, so work that only another of origin's branches holds counts too. crew never pushes a
// spike's branch, or that of a task that's over.
func unpushedWork(p *Project, t Task, base string) string {
	if t.Status().Finished() || t.Kind() == KindSpike || t.Branch() == "" {
		return ""
	}
	if why := workOffBranch(p, t, base); why != "" {
		return why
	}
	here, there, err := tips(p.Repo(), t.Branch())
	if err != nil {
		return "" // the branch isn't here
	}
	if deletedOnOrigin(t, there) {
		records, err := t.Records()
		if err == nil && originHeld(p.Repo(), records, here) {
			return ""
		}
		return fmt.Sprintf("its branch is gone from origin, and nothing on record shows that origin held it at %s", shortSHA(here))
	}
	// A branch origin never had holds work once it has a commit of its own.
	from := cmp.Or(there, startOn(t, base, p.Repo()))
	lacks, err := git(p.Repo(), "rev-list", "--count", here, "^"+from)
	switch {
	case err != nil:
		return "crew can't tell what origin lacks of its branch: " + err.Error()
	case lacks == "0":
		return ""
	case there == "":
		return "its branch was never pushed"
	}
	return lacks + " commit(s) not pushed"
}

// workOffBranch says what t's worktree has checked out that neither t's branch, here or on
// origin, nor its base holds, or nothing. A restack that was stopped partway leaves such
// commits: git rebases with no branch checked out, from the base on.
func workOffBranch(p *Project, t Task, base string) string {
	wt := p.worktreeOf(t)
	if wt == "" {
		return ""
	}
	// Any of the three may be missing: --ignore-missing leaves that one out.
	lacks, err := git(wt, "rev-list", "--count", "--ignore-missing", "HEAD", "--not",
		"refs/heads/"+t.Branch(), "refs/remotes/origin/"+t.Branch(), "refs/remotes/origin/"+base)
	switch {
	case err != nil:
		return "crew can't tell what its worktree has checked out: " + err.Error()
	case lacks == "0":
		return ""
	}
	return lacks + " commit(s) in its worktree that aren't on its branch"
}

func init() {
	addCommand("setup", cmdSetup)
	addHelp(helpEntry{
		section: helpSetup,
		order:   10,
		usage:   `crew setup [--name NAME]`,
		text: `Once, in a fresh clone of the public crew repo: make
your private repo (NAME, default crew) its origin,
with the public one as upstream, and run the crew here`,
	})
}

// crew setup [--name NAME] turns a fresh clone of the public crew repo into a
// person's own crew: a private GitHub repo becomes origin, the public one
// upstream, which can never be pushed to, so a ledger can't reach it. Then it
// writes their settings file and runs the crew on this machine. Once per person;
// another machine clones the private repo.
func cmdSetup(c *Crew, args []string) error {
	name := "crew"
	for len(args) > 0 {
		if args[0] != "--name" || len(args) < 2 {
			return usage("crew setup [--name NAME]")
		}
		name, args = args[1], args[2:]
	}
	if err := c.tools.need("gh"); err != nil {
		return err
	}
	if exists(c.path("config/crew.env")) {
		return fail("%s is set up already (config/crew.env exists)", c.Home)
	}
	public, err := git(c.Home, "remote", "get-url", "origin")
	if err != nil {
		return fail("%s has no origin; clone the public crew repo and run crew setup in it", c.Home)
	}
	login, err := c.ghLogin()
	if err != nil {
		return fail("gh isn't signed in; run 'gh auth login' first")
	}
	say("Making %s/%s, your private crew repo", login, name)
	gitOK(c.Home, "remote", "rename", "origin", "upstream")
	// Not a URL, so any push to upstream fails.
	gitOK(c.Home, "remote", "set-url", "--push", "upstream", "DISABLED")
	create := exec.Command("gh", "repo", "create", login+"/"+name, "--private", "--source", ".", "--remote", "origin")
	create.Dir, create.Stderr = c.Home, os.Stderr
	if c.tools.run(create, ghLimit) != nil {
		gitOK(c.Home, "remote", "rename", "upstream", "origin")
		gitOK(c.Home, "config", "--unset", "remote.origin.pushurl")
		return fail("couldn't create %s/%s; if you have a repo by that name, pick another with crew setup --name NAME", login, name)
	}
	origin, _ := git(c.Home, "remote", "get-url", "origin")
	note("origin: %s; upstream: %s (never pushed to)", origin, public)
	tmpl, err := os.ReadFile(c.path("templates/crew.env"))
	if err != nil {
		return err
	}
	if err := os.WriteFile(c.path("config/crew.env"), tmpl, 0o644); err != nil {
		return err
	}
	gitOK(c.Home, "add", "--", "config/crew.env")
	gitOK(c.Home, "commit", "-qm", "crew: set up for "+login, "--", "config/crew.env")
	if gitRun(c.Home, "push", "-q", "-u", "origin", "HEAD") != nil {
		return fail("couldn't push to origin. Push with 'git -C %s push -u origin HEAD', then run crew host up", c.Home)
	}
	if err := c.hostUp(false); err != nil {
		return err
	}
	say("Your crew is set up. Next:")
	fmt.Print(`  With ~/.local/bin on your PATH, run lead. The first time, it asks you to
  trust its folder. Once it has answered your first message, it offers to add
  your first repo.
  See SETUP.md for the full walkthrough.
`)
	return nil
}
