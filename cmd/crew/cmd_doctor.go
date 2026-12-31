package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// crewVersion is the version of crew's code in this home, which comes with each
// upgrade.
func (c *Crew) crewVersion() string {
	b, err := os.ReadFile(c.path("VERSION"))
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(b))
}

type doctor struct {
	ok bool
}

func (d *doctor) check(desc string, ok bool, hint string) {
	printCheck(desc, ok, hint)
	d.ok = d.ok && ok
}

func printCheck(desc string, ok bool, hint string) {
	if ok {
		fmt.Printf("  ok   %s\n", desc)
		return
	}
	if hint != "" {
		desc += " — " + hint
	}
	fmt.Printf("  FAIL %s\n", desc)
}

func init() {
	addCommand("doctor", cmdDoctor)
	addHelp(helpEntry{
		section: helpSetup,
		order:   120,
		usage:   `crew doctor [--with-agents]`,
		text:    `Check dependencies, versions, trust and settings, and that each project's origin, evidence repo and gh answer; --with-agents also checks, in calls on Haiku, what crew relies on Claude Code for. crew tick runs those by itself after either of them changes version, or a project is added, and crew status says which failed`,
	})
}

// crew doctor [--with-agents]: dependencies, versions, trust and settings, whether each
// project's origin, evidence repo and gh answer, and with --with-agents, the promises
// of the installed Claude Code (liveChecks).
func cmdDoctor(c *Crew, args []string) error {
	const use = "crew doctor [--with-agents]"
	var withAgents bool
	var starter string // hidden: A17's process of its own (serveStarter)
	var fromTick bool  // hidden: the run crew tick starts (runLiveChecksFromTick)
	words, err := parseArgs(args, map[string]*string{"--starter": &starter},
		map[string]*bool{"--with-agents": &withAgents, "--from-tick": &fromTick}, use)
	if err != nil {
		return err
	}
	if len(words) > 0 {
		return usage(use)
	}
	if starter != "" {
		return c.serveStarter(starter)
	}
	if fromTick {
		return c.runLiveChecksFromTick(c.liveChecks())
	}
	if withAgents {
		return c.doctorWithAgents(c.liveChecks())
	}
	setup := c.checkSetup()
	c.remindToCheckAgents()
	return setup
}

// doctorWithAgents checks doctor's setup, then runs the live checks, and fails
// when either fails. Both print their lines; when both fail, it reports the
// setup's failure.
func (c *Crew) doctorWithAgents(checks []liveCheck) error {
	setup := c.checkSetup()
	agents := c.checkAgents(context.Background(), checks)
	if setup != nil {
		return setup
	}
	return agents
}

// checkSetup checks dependencies, versions, trust and settings, and fails when
// a required check does.
func (c *Crew) checkSetup() error {
	d := &doctor{ok: true}
	home, _ := os.UserHomeDir()
	fmt.Printf("crew %s at %s\n", c.crewVersion(), c.Home)
	fmt.Println("Dependencies")
	for _, t := range runtimeTools {
		err := c.tools.need(t)
		d.check(t+" installed", err == nil, "")
	}
	if v, ok := c.tools.version("git"); ok {
		d.check(fmt.Sprintf("git %s >= %s", v, minGit), versionAtLeast(v, minGit), "upgrade git: crew hand-over checks evidence with git merge-tree --merge-base")
	}
	if v, ok := c.tools.version("claude"); ok {
		d.check(fmt.Sprintf("claude %s >= %s", v, minClaude), versionAtLeast(v, minClaude), "run 'claude update'")
	}
	d.check("gh authenticated", c.tools.run(exec.Command("gh", "auth", "status"), ghLimit) == nil, "run 'gh auth login'")
	d.check(fmt.Sprintf("crew's binary is version %s, as VERSION says", version), version == c.crewVersion(), "run crew install, or remove bin/release/ so bin/crew fetches the right one")
	fmt.Println("Agents")
	// The agents this home ships, found as crew install finds them.
	agents, _ := filepath.Glob(c.path("agents", "*.md"))
	for _, f := range agents {
		d.check(strings.TrimSuffix(filepath.Base(f), ".md"), isFile(filepath.Join(installedAgents(), filepath.Base(f))), "run crew install")
	}
	// Your shell finds crew and lead through these links. A session crew starts
	// gets this home's bin/ on its PATH without them (claudeEnv).
	fmt.Println("Commands")
	bin := filepath.Join(home, ".local/bin")
	for _, name := range linkedCommands {
		target, err := os.Readlink(filepath.Join(bin, name))
		d.check("~/.local/bin/"+name+" links to this home", err == nil && target == c.path("bin", name), "run crew install")
	}
	fmt.Println("Crew home")
	d.check(c.Home+" is a git repo", gitOK(c.Home, "rev-parse"), "")
	fi, err := os.Stat(c.path("bin/crew-guard"))
	d.check("crew-guard executable", err == nil && fi.Mode()&0o111 != 0, "")
	// The settings hook is what guards the subagents a lead or worker spawns. An
	// edited settings file keeps its old contents on re-install, so it can be missing.
	for _, s := range []struct{ file, role string }{{"lead/.claude/settings.json", "lead"}, {"config/worker-settings.json", "worker"}} {
		d.check(s.file+" runs crew-guard", c.hookEndsWith(s.file, "PreToolUse", `crew-guard" `+s.role), "restore its hook: git -C "+c.Home+" diff "+s.file)
	}
	// Without it, an agent's own edits to the ledger wait for crew's next commit.
	for _, f := range []string{"lead/.claude/settings.json", "config/worker-settings.json"} {
		d.check(f+" commits ledger edits (crew commit --hook)", c.hookEndsWith(f, "PostToolUse", `bin/crew" commit --hook`), "restore its hook: git -C "+c.Home+" diff "+f)
	}
	// Without it, a lead never hears what crew did, or that crew changed its
	// instructions under it.
	d.check("lead/.claude/settings.json tells the lead what crew did (crew lead --hook)", c.hookEndsWith("lead/.claude/settings.json", "UserPromptSubmit", `bin/crew" lead --hook`), "restore its hook: git -C "+c.Home+" diff lead/.claude/settings.json")
	// Without it, an agent starts without its project's memory.
	for _, f := range []string{"lead/.claude/settings.json", "config/worker-settings.json", "config/gardener-settings.json"} {
		d.check(f+" loads project memory (crew memory --hook)", c.hookEndsWith(f, "SessionStart", `bin/crew" memory --hook`), "restore its hook: git -C "+c.Home+" diff "+f)
	}
	d.check("lead/.claude/settings.local.json written for this machine", isFile(c.path("lead/.claude/settings.local.json")), "run crew install")
	// The tools the services must find: crew's own, and codex once a project
	// reviews with it, since a worker's crew codex runs with a service's PATH.
	serviceTools := runtimeTools
	envs, _ := filepath.Glob(c.path("projects", "*", "project.env"))
	for _, env := range envs {
		pd := filepath.Dir(env)
		p := filepath.Base(pd)
		own := c.Settings.clone()
		if err := readEnvFile(env, own); err != nil {
			d.check(p+": project.env reads", false, err.Error())
		}
		switch tool := own["WORKTREE_TOOL"]; tool {
		case "", "git":
		case "worktrunk":
			err := c.tools.need("wt")
			d.check(p+": wt installed (WORKTREE_TOOL=worktrunk)", err == nil, "install Worktrunk: https://worktrunk.dev")
		default:
			d.check(fmt.Sprintf("%s: WORKTREE_TOOL is git or worktrunk (got '%s')", p, tool), false, "fix "+pd+"/project.env")
		}
		// A missing or signed-out Codex would quietly leave every review to the
		// Claude reviewer alone.
		fixSetting := "fix it in config/crew.env or " + pd + "/project.env"
		switch review := own["CODEX_REVIEW"]; review {
		case "no": // nothing to check
		case "yes":
			if !slices.Contains(serviceTools, "codex") {
				serviceTools = append(slices.Clone(serviceTools), "codex")
			}
			err := c.tools.need("codex")
			d.check(p+": codex installed (CODEX_REVIEW=yes)", err == nil, "install Codex: https://github.com/openai/codex")
			if err == nil {
				d.check(p+": codex signed in", c.tools.codexSignedIn(), "run 'codex login'")
			}
		default:
			d.check(fmt.Sprintf("%s: CODEX_REVIEW is yes or no (got '%s')", p, review), false, fixSetting)
		}
		// Until crew migrate, crew won't decide from the project's records.
		format, hint := checkLedgerFormat(pd), ""
		if format != nil {
			hint = format.Error()
		}
		d.check(p+": ledger in this crew's format", format == nil, hint)
		local := Settings{}
		err := readEnvFile(filepath.Join(pd, "local.env"), local)
		d.check(p+": cloned on this machine (local.env)", err == nil && local["REPO"] != "" && isDir(local["REPO"]), "run 'crew project add' in your clone of it")
		if project, err := c.loadProject(p); err == nil {
			d.checkOutside(project)
		}
		if ws := filepath.Join(pd, "worker-settings.json"); isFile(ws) {
			b, _ := os.ReadFile(ws)
			_, err := parseJSON(b)
			d.check(p+": worker-settings.json is valid JSON", err == nil, "fix it; dispatch refuses to start workers until then")
		}
		if isFile(filepath.Join(pd, "mcp.json")) {
			s, err := c.projectSettings(p)
			if err == nil {
				_, err = c.projectMCPServers(p, s)
			}
			hint := ""
			if err != nil {
				hint = err.Error() + "; dispatch refuses to start workers until it's fixed"
			}
			d.check(p+": mcp.json reads, and every ${NAME} in it is set", err == nil, hint)
		}
	}
	fmt.Println("Trust (workers start in worktrees under WORK_ROOT)")
	root := c.Settings["WORK_ROOT"]
	d.check(root+" trusted", trusted(home, root), "cd "+root+" && claude, accept, /exit")
	// A service runs crew with the PATH it sets, not your shell's, so a tool your
	// shell finds through its config (mise, nvm, ...) can be missing there.
	fmt.Println("Enabled services")
	for _, s := range crewServices {
		if !c.tools.serviceEnabled(s) {
			continue
		}
		service, path, fix := c.servicePath(s)
		for _, t := range serviceTools {
			d.check(service+" finds "+t, onPath(t, path), fix)
		}
	}
	// The checks below are optional: they don't count towards required.
	required := d.ok
	// Optional because doctor sees only the PATH it was run with, which may not be
	// your shell's: crew host up's, say, or a session's.
	fmt.Println("Your shell")
	d.check("~/.local/bin on PATH (optional)", onShellPath(bin), addLocalBinToPath)
	fmt.Println("AGENTS.md loading")
	d.check("Project instructions = claude-md-and-agents-md (optional)", agentsMDOn(home), "only matters for repos that have both CLAUDE.md and AGENTS.md")
	if !required {
		fmt.Println("Some required checks failed.")
		return exitQuietly(1)
	}
	fmt.Println("Required checks passed.")
	return nil
}

// checkOutside checks that what the project's work goes through answers here: its origin,
// its evidence repo when it has one, and gh. It changes nothing on any of them.
func (d *doctor) checkOutside(p *Project) {
	check := func(desc string, err error) {
		var said string
		if err != nil {
			said = oneLine(err.Error())
		}
		d.check(p.Name+": "+desc, err == nil, said)
	}
	takes := func(name, remote string) {
		check(name+" answers a fetch and a dry run of a push (a rule or hook there can still refuse a real one)", takesPushes(p.Repo(), remote))
	}
	takes("origin", "origin")
	if remote := p.EvidenceRepo(); remote != "" {
		takes("the evidence repo", remote)
	}
	_, err := p.ghQuiet("api", "--silent", "repos/{owner}/{repo}")
	check("gh reaches its repo", err)
}

// takesPushes fails, with what git said, unless the remote of dir's repo answers and lets
// the credentials here start a push. The dry run sends nothing, and runs no hook here.
func takesPushes(dir, remote string) error {
	if err := asksRemote(dir, remote); err != nil {
		return err
	}
	if out, err := gitCombined(dir, "push", "--dry-run", "--no-verify", remote, "HEAD:refs/heads/crew-doctor-dry-run"); err != nil {
		return remoteError{said: whatGitSaid(string(out), err), err: err, answered: true}
	}
	return nil
}

// hookEndsWith: one of the settings file's hooks for event runs a command that
// ends with suffix.
func (c *Crew) hookEndsWith(file, event, suffix string) bool {
	var settings struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	b, err := os.ReadFile(c.path(file))
	if err != nil || json.Unmarshal(b, &settings) != nil {
		return false
	}
	for _, group := range settings.Hooks[event] {
		for _, h := range group.Hooks {
			if strings.HasSuffix(h.Command, suffix) {
				return true
			}
		}
	}
	return false
}

// onPath: an executable named tool is in one of path's directories.
func onPath(tool, path string) bool {
	for _, dir := range filepath.SplitList(path) {
		if fi, err := os.Stat(filepath.Join(dir, tool)); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return true
		}
	}
	return false
}

// trusted: Claude Code trusts dir. Trust accepted in a folder covers the folders
// below it, and inside a git repo Claude Code records it for the repo's top level
// (the home, for lead/), so a folder above dir counts too.
func trusted(home, dir string) bool {
	b, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		return false
	}
	var cfg struct {
		Projects map[string]struct {
			HasTrustDialogAccepted bool `json:"hasTrustDialogAccepted"`
		} `json:"projects"`
	}
	if json.Unmarshal(b, &cfg) != nil {
		return false
	}
	for {
		if cfg.Projects[dir].HasTrustDialogAccepted {
			return true
		}
		if dir == "/" || dir == "." || dir == "" {
			return false
		}
		dir = filepath.Dir(dir)
	}
}
