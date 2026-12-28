package main

// crew evidence publishes a task's screenshots and other evidence to its
// project's evidence repo (EVIDENCE_REPO), so its PR can link to them. Workers
// can't write outside their worktree, so crew keeps the clone, one per project,
// and is the only one that pushes to it. Nothing there is ever deleted or
// rewritten: links in merged PRs must keep working.

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func init() {
	addCommand("evidence", cmdEvidence)
	addHelp(helpEntry{
		section: helpTasks,
		order:   270,
		usage:   `crew evidence TASK FILE...`,
		text: `Publish screenshots and other files to the task's
folder in the project's EVIDENCE_REPO, in one
commit, and print a Markdown link to each, pinned
to that commit, for the PR. Each file must be in
/tmp/crew-evidence/PROJECT/TASK/, and the task in
flight. While the repo is out of reach, crew keeps
the commit and sends it later (used by workers)`,
	})
	addHelp(helpEntry{
		section: helpTasks,
		order:   271,
		usage:   `crew evidence --push [--project P]`,
		text: `Send the evidence repo the commits it hasn't got yet
(crew tick does this)`,
	})
}

// evidenceTemp holds the folder workers save evidence in,
// crew-evidence/<project>/<task>/, as implementer.md tells them. It's /tmp on
// every machine, never $TMPDIR, which a caller could point anywhere. It's a var
// so that tests/lib.sh can build crew with a sandbox of its own
// (-X main.evidenceTemp=...), and Go tests set it.
var evidenceTemp = "/tmp"

// evidenceDir is the folder under temp a worker saves the task's evidence in.
// It names the project too: two projects can each have a task 001-fix-login.
func evidenceDir(temp string, t Task) string {
	return filepath.Join(temp, "crew-evidence", t.Project(), t.ID())
}

// fromEvidenceDir reports whether file leads into the task's evidence folder,
// with every symlink resolved. Only the temp folder itself is resolved as the
// root (/tmp is a symlink on a Mac), so a crew-evidence, project or task folder
// that is itself a symlink leads elsewhere and is refused.
func fromEvidenceDir(file string, t Task) bool {
	temp, err := canonical(evidenceTemp)
	if err != nil {
		return false
	}
	path, err := canonical(file)
	return err == nil && under(path, evidenceDir(temp, t))
}

// crew evidence TASK FILE...: only files in the task's evidence folder, and only
// for a task in flight, so a worker publishes only what it saved as evidence.
func cmdEvidence(c *Crew, args []string) error {
	if len(args) > 0 && args[0] == "--push" {
		return c.pushProjectsEvidence(args[1:])
	}
	if len(args) < 2 {
		return usage("crew evidence TASK FILE...")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	if t.Worktree() == "" {
		return fail("%s has no worktree, so it isn't in flight and has no evidence to publish", t.ID())
	}
	files, names := args[1:], []string{}
	for _, f := range files {
		if !isFile(f) {
			return fail("%s isn't a file", f)
		}
		if !fromEvidenceDir(f, t) {
			return fail("%s leads outside %s/: crew evidence publishes only the files saved there", f, evidenceDir(evidenceTemp, t))
		}
		name := filepath.Base(f)
		if slices.Contains(names, name) {
			return fail("two of the files are named %s; each goes in %s/ under its own name", name, t.ID())
		}
		names = append(names, name)
	}
	p, err := c.ledgerProject(t.Project())
	if err != nil {
		return err
	}
	remote := p.EvidenceRepo()
	if remote == "" {
		return fail("%s has no evidence repo: set EVIDENCE_REPO in its project.env", t.Project())
	}

	held, unreached := c.reachEvidenceRepo(p.Name, remote, evidenceClone(p))
	if held != nil {
		defer held.Close()
	}
	if _, waits := onlyWaits(unreached); unreached != nil && !waits {
		return unreached
	}
	sha, err := c.commitEvidence(p, t.ID(), files, names)
	if err != nil {
		return err
	}

	owner, repo := ownerAndRepo(remote)
	for _, name := range names {
		link := fmt.Sprintf("https://github.com/%s/%s/blob/%s/%s/%s", owner, repo, sha, t.ID(), url.PathEscape(name))
		if isImage(name) {
			// GitHub shows a blob page, not the image, unless asked for the raw file.
			// Not a raw.githubusercontent.com link: those carry a token that expires.
			fmt.Printf("![%s](%s?raw=true)\n", name, link)
		} else {
			fmt.Printf("[%s](%s)\n", name, link)
		}
	}

	// Only now, so a repo that never answers can't keep the links from the worker.
	switch {
	case held == nil:
		unreached = c.pushEvidence(p, evidenceRemoteWait)
	case unreached == nil:
		unreached = c.sendEvidence(p.Name, evidenceClone(p))
	}
	if unreached != nil {
		warn("the evidence repo %s doesn't have every file yet, and crew sends them once it can. Until then their links don't open: %v", remote, unreached)
	}
	return nil
}

// pushProjectsEvidence is crew evidence --push [--project P].
func (c *Crew) pushProjectsEvidence(args []string) error {
	project := ""
	if len(args) == 2 && args[0] == "--project" {
		project = args[1]
	} else if len(args) > 0 {
		return usage("crew evidence --push [--project P]")
	}
	scope, err := c.scope(project, false)
	if err != nil {
		return err
	}
	var failed error
	for _, name := range c.projects(scope) {
		p, err := c.ledgerProject(name)
		if err == nil {
			err = c.pushEvidence(p, evidenceRemoteWait)
		}
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("%s's evidence isn't all in its repo yet: %w", name, err))
		}
	}
	if failed != nil {
		return fail("%v", failed)
	}
	return nil
}

// evidenceRemoteWait is how long crew evidence waits for a command that talks to the
// evidence repo already. That one may be waiting for a repo that never answers.
const evidenceRemoteWait = 10 * time.Second

// reachEvidenceRepo brings clone level with remote, and makes it when there's none. With a
// clone here, it fails with a wait when remote is out of reach: the clone will do. held is
// the remote lock, for the push that follows, or nil when another command has kept it.
func (c *Crew) reachEvidenceRepo(project, remote, clone string) (held *os.File, err error) {
	if !clonesRepo(clone, remote) {
		held, err := c.evidenceRemoteLock(project, 2*time.Minute)
		if err != nil {
			return nil, fail("couldn't clone the evidence repo %s: %v; try again", remote, err)
		}
		if !clonesRepo(clone, remote) { // no other command made it meanwhile
			if err := c.cloneEvidence(project, remote, clone); err != nil {
				return held, err
			}
			return held, findDefaultBranch(clone)
		}
		held.Close()
	}
	held, err = c.evidenceRemoteLock(project, evidenceRemoteWait)
	if err != nil {
		return nil, err
	}
	if err := fetchOrigin(clone, "--prune"); err != nil {
		return held, originWait(err.Error())
	}
	return held, findDefaultBranch(clone)
}

// commitEvidence copies files into dir/ of p's evidence clone, each under its name in
// names, in one commit. It returns the commit that has them, which is what links pin to.
// It starts from the evidence repo's default branch as last fetched, or, while the repo
// lacks commits of the clone's, from those.
func (c *Crew) commitEvidence(p *Project, dir string, files, names []string) (string, error) {
	lock, err := c.evidenceLock(p.Name)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	clone := evidenceClone(p)
	branch := defaultBranch(clone)
	from := "origin/" + branch
	if !gitOK(clone, "rev-parse", "-q", "--verify", from) {
		return "", fail("the evidence repo %s has no commit on %s yet; push a first commit to it", p.EvidenceRepo(), branch)
	}
	if evidenceToPush(clone) {
		from = "HEAD"
	}
	if !gitOK(clone, "reset", "-q", "--hard", from) || !gitOK(clone, "clean", "-qfdx") {
		return "", fail("couldn't reset %s to %s", clone, from)
	}

	os.MkdirAll(filepath.Join(clone, dir), 0o755)
	paths := []string{"add", "-f", "--"}
	for i, f := range files {
		data, err := os.ReadFile(f)
		if err == nil {
			err = os.WriteFile(filepath.Join(clone, dir, names[i]), data, 0o644)
		}
		if err != nil {
			return "", err
		}
		paths = append(paths, dir+"/"+names[i])
	}
	// Each file by name, and -f: git skips a file an ignore rule matches when
	// it adds a folder, which would leave a link to a file never published.
	if !gitOK(clone, paths...) {
		return "", fail("couldn't add the evidence in %s", clone)
	}
	// Files exactly like the ones there already need no commit: the last one has them.
	if !gitOK(clone, "diff", "--cached", "--quiet") &&
		!gitTo(os.Stderr, clone, "commit", "-qm", dir+": "+strings.Join(names, ", ")) {
		return "", fail("couldn't commit the evidence in %s", clone)
	}
	return git(clone, "rev-parse", "HEAD")
}

func isImage(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
		return true
	}
	return false
}
