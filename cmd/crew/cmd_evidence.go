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
flight (used by workers)`,
	})
}

// evidenceTemp holds the folder workers save evidence in,
// crew-evidence/<project>/<task>/, as the steps' prompts tell them. It's /tmp on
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

	lock, err := c.evidenceLock(t.Project())
	if err != nil {
		return err
	}
	defer lock.Close()
	sha, err := publishEvidence(remote, evidenceClone(p), t.ID(), files, names)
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
	return nil
}

// evidenceClone is where crew keeps its clone of p's evidence repo: beside the
// project's worktrees and outside every one, so no worker writes to it.
func evidenceClone(p *Project) string { return filepath.Join(p.WorkRoot(), p.Name, "_evidence") }

// evidenceLock takes the lock on project's evidence clone, waiting up to 2
// minutes for it: one command uses the clone at a time. Close the file to let
// it go. It waits through the tools, so a test can act while a command waits
// for the lock.
func (c *Crew) evidenceLock(project string) (*os.File, error) {
	lock, err := flock(c.path(".crew-evidence-"+project+".lock"), 2*time.Minute, c.tools.sleep)
	if errors.Is(err, errLocked) {
		return nil, fail("another crew command has held %s's evidence clone for 2 minutes; try again", project)
	}
	return lock, err
}

// publishEvidence copies files into dir/ of the evidence repo's default branch,
// each under its name in names, in one commit, and pushes it. It returns the
// commit that has them, which is what links pin to. The clone never holds work
// of its own: each publish starts from origin as it is now.
func publishEvidence(remote, clone, dir string, files, names []string) (string, error) {
	// The URL as written, as clone stored it: get-url would apply any insteadOf.
	if url, _ := git(clone, "config", "--get", "remote.origin.url"); url != remote {
		// No clone yet, or one of a repo EVIDENCE_REPO no longer names, whose
		// branches must never reach this one: clone it afresh.
		os.RemoveAll(clone)
		os.MkdirAll(filepath.Dir(clone), 0o755)
		if !gitTo(os.Stderr, ".", "clone", "-q", remote, clone) {
			return "", fail("couldn't clone the evidence repo %s", remote)
		}
	} else if !gitTo(os.Stderr, clone, "fetch", "-q", "--prune", "origin") {
		return "", fail("couldn't fetch the evidence repo %s", remote)
	}
	// Origin names its default branch, which may have changed since the clone.
	// An empty repo has none, which the check below reports; any other repo
	// that doesn't say which it is gets nothing published.
	if !gitOK(clone, "remote", "set-head", "origin", "--auto") {
		if branches, _ := git(clone, "for-each-ref", "refs/remotes/origin"); branches != "" {
			return "", fail("couldn't find the default branch of the evidence repo %s; try again", remote)
		}
	}
	branch := defaultBranch(clone)
	origin := "origin/" + branch
	if !gitOK(clone, "rev-parse", "-q", "--verify", origin) {
		return "", fail("the evidence repo %s has no commit on %s yet; push a first commit to it", remote, branch)
	}
	if !gitOK(clone, "reset", "-q", "--hard", origin) || !gitOK(clone, "clean", "-qfdx") {
		return "", fail("couldn't reset %s to %s", clone, origin)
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
	// Files exactly like the ones there already need no commit: origin's has them.
	if !gitOK(clone, "diff", "--cached", "--quiet") {
		if !gitTo(os.Stderr, clone, "commit", "-qm", dir+": "+strings.Join(names, ", ")) {
			return "", fail("couldn't commit the evidence in %s", clone)
		}
		if err := pushEvidence(clone, branch); err != nil {
			return "", err
		}
	}
	return git(clone, "rev-parse", "HEAD")
}

// pushEvidence pushes the clone's commit to the default branch. When origin has
// moved on (another machine or person published), it rebases onto it and tries
// again, up to five tries in all, like pushLedger. Each task has a folder of its
// own, so the rebase can't conflict.
func pushEvidence(clone, branch string) error {
	for range 5 {
		out, err := gitCombined(clone, "push", "-q", "origin", "HEAD:"+branch)
		if err == nil {
			return nil
		}
		if !pushRejected(string(out)) {
			fmt.Fprint(os.Stderr, string(out))
			return fail("couldn't push the evidence from %s", clone)
		}
		if !gitTo(os.Stderr, clone, "pull", "-q", "--rebase", "origin", branch) {
			gitOK(clone, "rebase", "--abort")
			return fail("couldn't rebase the evidence in %s onto origin's %s", clone, branch)
		}
	}
	return fail("origin kept moving; couldn't push the evidence from %s", clone)
}

func isImage(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
		return true
	}
	return false
}
