package main

// Proposals: crew propose, crew proposals, crew promote. A proposal is an idea
// worth keeping that isn't a task yet, from the gardener or anyone else.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func init() {
	addCommand("propose", cmdPropose)
	addHelp(helpEntry{
		section: helpReview,
		order:   40,
		usage: `crew propose "<title>" [--why TEXT] [--revisit-when TEXT] [--source S]
             [--project P]`,
		text: `Write down an idea worth keeping as a proposal;
prints its path. S is lead (the default), user,
gardener, misses or worker:TASK`,
	})
}

// crew propose "<title>" [--why TEXT] [--revisit-when TEXT] [--source S] [--project P]
func cmdPropose(c *Crew, args []string) error {
	const use = `crew propose "<title>" [--why TEXT] [--revisit-when TEXT] [--source S] [--project P]`
	var proj, why, revisitWhen string
	source := "lead"
	title, err := parseText(args, map[string]*string{"--project": &proj, "--why": &why, "--revisit-when": &revisitWhen, "--source": &source}, use)
	if err != nil {
		return err
	}
	if title == "" {
		return usage(use)
	}
	// 33 characters, so the ID with its date fits crew proposals' column.
	slug := strings.TrimSuffix(cut(slugify(title), 33), "-")
	if slug == "" {
		return fail("the title needs a letter or a digit, to name the proposal's file")
	}
	if proj, err = c.oneProject(proj); err != nil {
		return err
	}
	p, err := c.loadProject(proj)
	if err != nil {
		return err
	}
	if source, err = c.ledgerSource(source, proj); err != nil {
		return err
	}
	if err := c.lock(); err != nil {
		return err
	}

	id := time.Now().Format("2006-01-02") + "-" + slug
	pr := Proposal{Doc{Path: filepath.Join(p.Dir, "proposals", id+".md")}}
	if isFile(pr.Path) {
		return fail("there's already a proposal %s; add to it, or give this one another title", id)
	}
	if err := c.fromTemplate("proposal.md", pr.Path, map[string]string{
		"ID": id, "TITLE": strings.ReplaceAll(title, `"`, "'"), "PROJECT": proj, "SOURCE": source, "NOW": now(),
	}); err != nil {
		return err
	}
	if revisitWhen != "" {
		pr.Set("revisit_when", revisitWhen)
	}
	if why != "" {
		pr.ReplaceSection("## Why it matters", why+"\n")
	}
	pr.Log("proposed by " + pr.Author())
	c.commit("propose " + proj + "/" + id)
	fmt.Println(pr.Path)
	return nil
}

// ledgerSource checks the --source of what an agent suggests to the ledger: user,
// lead, gardener, misses, or worker:<task>, which it returns with the task's
// full ID. The agents that suggest (lead, implementer, gardener,
// misses) give these words too: change them together.
func (c *Crew) ledgerSource(s, proj string) (string, error) {
	switch s {
	case "gardener", "misses", "user", "lead":
		return s, nil
	}
	task, ok := strings.CutPrefix(s, "worker:")
	if !ok {
		return "", fail("--source '%s': use user, lead, gardener, misses or worker:<task>", s)
	}
	f, matches := c.resolveIn(task, c.files("tasks", proj))
	if f == "" {
		return "", ambiguousFail(task, matches, "--source '%s' doesn't match exactly one task in %s", s, proj)
	}
	return "worker:" + (Doc{Path: f}).ID(), nil
}

func init() {
	addCommand("proposals", cmdProposals)
	addHelp(helpEntry{
		section: helpReview,
		order:   50,
		usage:   `crew proposals [--any-status] [--all|--project P]`,
		text: `List open proposals (--any-status: every one),
with who wrote each, when to revisit it and the
proposal it repeats`,
	})
}

// crew proposals [--any-status] [--all|--project P]
func cmdProposals(c *Crew, args []string) error {
	anyStatus, all, p := false, false, ""
	for len(args) > 0 {
		switch {
		case args[0] == "--any-status":
			anyStatus, args = true, args[1:]
		case args[0] == "--all":
			all, args = true, args[1:]
		case args[0] == "--project" && len(args) > 1:
			p, args = args[1], args[2:]
		default:
			return usage("crew proposals [--any-status] [--all|--project P]")
		}
	}
	p, err := c.scope(p, all)
	if err != nil {
		return err
	}
	n := 0
	for _, f := range c.files("proposals", p) {
		d := Doc{Path: f}
		st := d.Get("status")
		if !anyStatus && st != "open" {
			continue
		}
		fmt.Printf("%-44s %-9s %-3s %-11s %s\n", d.ID(), st, d.Get("size"), cut(d.Get("source"), 11), d.Get("title"))
		if r := d.Get("revisit_when"); r != "" {
			fmt.Printf("%45srevisit when: %s\n", "", r)
		}
		// The pair is the lead's to settle, so it shows while this one is listed,
		// with how the other stands.
		if dup, ok := (Proposal{d}).DuplicateOf(); ok {
			st := "no such proposal"
			if isFile(dup.Path) {
				st = dup.Get("status")
			}
			fmt.Printf("%45sduplicate of: %s (%s)\n", "", dup.ID(), st)
		}
		n++
	}
	if n == 0 {
		if anyStatus {
			fmt.Fprintln(os.Stderr, "No proposals.")
		} else {
			fmt.Fprintln(os.Stderr, "No open proposals.")
		}
	}
	return nil
}

func init() {
	addCommand("promote", cmdPromote)
	addHelp(helpEntry{
		section: helpReview,
		order:   60,
		usage:   `crew promote PROPOSAL [--branch NAME]`,
		text: `Turn a proposal into a draft task; a cleanup
proposal takes up its nits with it`,
	})
}

// crew promote PROPOSAL [--branch NAME]: a proposal becomes a draft task. A
// cleanup proposal's open and deferred nits are accepted for the task with it.
func cmdPromote(c *Crew, args []string) error {
	const use = "crew promote PROPOSAL [--branch NAME]"
	if len(args) == 0 {
		return usage(use)
	}
	f, err := c.resolve("proposals", args[0])
	if err != nil {
		return err
	}
	pr := Proposal{Doc{Path: f}}
	var branch []string
	for args = args[1:]; len(args) > 0; args = args[2:] {
		if args[0] != "--branch" || len(args) < 2 {
			return usage(use)
		}
		branch = []string{"--branch", args[1]}
	}
	if !pr.promotable() {
		return fail("proposal is '%s' (task: %s); only open or deferred proposals can be promoted", pr.Get("status"), pr.Get("task"))
	}
	// Read the nits before anything is written, so a cleanup naming one that
	// isn't there is refused with nothing changed.
	nits, err := pr.Nits()
	if err != nil {
		return err
	}
	proj := pr.Get("project")
	if proj == "" || !isDir(c.path("projects", proj)) {
		proj = filepath.Base(filepath.Dir(filepath.Dir(f)))
	}
	t, err := c.newTask(append([]string{pr.Get("title"), "--project", proj}, branch...), false)
	if err != nil {
		return err
	}
	if err := c.lock(); err != nil {
		return err
	}
	err = pr.accept(t.ID(), "promoted to task "+t.ID())
	if err != nil {
		err = fmt.Errorf("%s: %w", pr.ID(), err)
	}
	took, left, nerr := pr.takeUp(nits, t.ID())
	context := pr.TaskContext()
	if len(left) > 0 {
		context += "\nNot taken up, as they were settled already: " + strings.Join(left, ", ") + ". Leave their changes out.\n"
	}
	err = errors.Join(err, nerr, t.ReplaceSection("## Context", context))
	c.commit("promote " + pr.ID() + " → " + t.ID())
	if err != nil {
		return fail("promoted %s to task %s, but these writes failed (the rest are committed):\n%v", pr.ID(), t.ID(), err)
	}
	if len(took) > 0 {
		fmt.Fprintf(os.Stderr, "Took up its nits: %s.\n", strings.Join(took, ", "))
	}
	if len(left) > 0 {
		fmt.Fprintf(os.Stderr, "Left as they were: %s.\n", strings.Join(left, ", "))
	}
	fmt.Println(t.Path)
	return nil
}
