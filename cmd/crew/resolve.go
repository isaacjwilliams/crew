package main

import (
	"cmp"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// files lists the ledger files of a kind (tasks, goals or proposals) in a project,
// or in every project when project is empty. They're ordered by project, then by
// number, so 1000-… comes after 999-….
func (c *Crew) files(kind, project string) []string {
	if project == "" {
		project = "*"
	}
	matches, _ := filepath.Glob(c.path("projects", project, kind, "*.md"))
	var files []string
	for _, m := range matches {
		if fi, err := os.Lstat(m); err == nil && fi.Mode().IsRegular() {
			files = append(files, m)
		}
	}
	slices.SortFunc(files, func(a, b string) int {
		na, _ := fileNumber(a)
		nb, _ := fileNumber(b)
		return cmp.Or(cmp.Compare(filepath.Dir(a), filepath.Dir(b)), cmp.Compare(na, nb), cmp.Compare(a, b))
	})
	return files
}

// fileNumber is the NNN of a file named NNN-….md, if it has one.
func fileNumber(f string) (int, bool) {
	lead, _, _ := strings.Cut(filepath.Base(f), "-")
	n, err := strconv.Atoi(lead)
	return n, err == nil && allDigits.MatchString(lead)
}

func (c *Crew) tasks(project string) []Task {
	var ts []Task
	for _, f := range c.files("tasks", project) {
		ts = append(ts, Task{Doc{f}})
	}
	return ts
}

func (c *Crew) goals(project string) []Goal {
	var gs []Goal
	for _, f := range c.files("goals", project) {
		gs = append(gs, Goal{Doc{f}})
	}
	return gs
}

var allDigits = regexp.MustCompile(`^[0-9]+$`)

// resolveIn picks the file arg names: a path to it, its exact ID, or what
// namedBy takes. When more than one matches, it returns them all and no file.
func resolveIn(arg string, files []string) (string, []string) {
	if fi, err := os.Stat(arg); err == nil {
		for _, f := range files {
			if ff, err := os.Stat(f); err == nil && os.SameFile(fi, ff) {
				return f, nil
			}
		}
	}
	var matches []string
	add := func(match func(f string) bool) {
		for _, f := range files {
			if match(f) {
				matches = append(matches, f)
			}
		}
	}
	isID := func(f string) bool { return (Doc{f}).ID() == arg }
	if slices.ContainsFunc(files, isID) {
		// Every project numbers its own tasks, so two projects can share an ID.
		add(isID)
	} else {
		add(func(f string) bool { return (Doc{f}).namedBy(arg) })
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return "", matches
}

// namedBy is whether arg names the file, on the command line or in a jump in
// crew status's live view: "#<pr>" the number of its pr, a number its own (7
// and 007 are both 007-…), and anything else a part of its ID, whatever the
// case. Digits alone are always a number, never part of an ID.
func (d Doc) namedBy(arg string) bool {
	if want, ok := strings.CutPrefix(arg, "#"); ok {
		pr := d.Get("pr")
		_, num := splitLast(pr)
		return pr != "" && sameNumber(want, num)
	}
	if allDigits.MatchString(arg) {
		n, ok := fileNumber(d.Path)
		return ok && sameNumber(arg, strconv.Itoa(n))
	}
	return strings.Contains(strings.ToLower(d.ID()), strings.ToLower(arg))
}

// sameNumber is whether a and b are the same whole number, so 007 is 7.
func sameNumber(a, b string) bool {
	x, errA := strconv.Atoi(a)
	y, errB := strconv.Atoi(b)
	return errA == nil && errB == nil && x == y
}

// splitEntry is the project an entry of t's depends_on or go_ahead looks in, and
// the task's name there. An entry <project>/<task>, where project is a
// project's name (its folder has a project.env) and task isn't empty, looks in
// that project; any other entry looks in t's own. So an entry naming a project
// crew doesn't know, or no task, matches nothing, as an own-project entry
// naming no task does. IsLocal keeps a name like .. from leading out of the
// projects folder.
func (t Task) splitEntry(entry string) (project, name string) {
	if p, n, ok := strings.Cut(entry, "/"); ok && n != "" && filepath.IsLocal(p) && exists(filepath.Join(filepath.Dir(t.projectDir()), p, "project.env")) {
		return p, n
	}
	return taskProjectDir(t), entry
}

// waitedOn finds the task an entry of t's depends_on or go_ahead names, as
// resolveIn does, in the project it looked in (splitEntry).
func (c *Crew) waitedOn(t Task, entry string) (f string, matches []string, project string) {
	project, name := t.splitEntry(entry)
	f, matches = resolveIn(name, c.files("tasks", project))
	return f, matches, project
}

// namedFrom names task, by name (its ID or its number), for a reader of
// reader's project: <project>/<name> when task is in another project, so the
// reader knows where to look.
func namedFrom(reader, task Task, name string) string {
	if p := taskProjectDir(task); p != taskProjectDir(reader) {
		return p + "/" + name
	}
	return name
}

// among: one of tasks is the task at path.
func among(tasks []Task, path string) bool {
	return slices.ContainsFunc(tasks, func(t Task) bool { return t.Path == path })
}

// namesFrom names each of tasks as namedFrom does, by name (Task.ID, say).
func namesFrom(reader Task, tasks []Task, name func(Task) string) []string {
	s := make([]string, len(tasks))
	for i, t := range tasks {
		s[i] = namedFrom(reader, t, name(t))
	}
	return s
}

// ambiguous says that arg matches more than one file, and lists them with their
// projects, since two projects can have files of the same name.
func ambiguous(arg string, matches []string) string {
	s := `"` + arg + `" is ambiguous:`
	for _, m := range matches {
		s += "\n  " + filepath.Base(m) + " (" + (Doc{m}).Get("project") + ")"
	}
	return s
}

// resolve finds the file of a task, goal or proposal: a path, or what resolveIn
// takes, looked up in the default project first (defaultProject), then in all
// of them.
func (c *Crew) resolve(kind, arg string) (string, error) {
	return c.resolveInProject(kind, arg, "")
}

// resolveInProject is resolve for a command that was given --project: it looks
// in that project only, and a path has to lead to a file of that project. With
// no project, it's resolve.
func (c *Crew) resolveInProject(kind, arg, project string) (string, error) {
	where := ""
	if project == allProjects {
		return "", fail("--project all names every project; this command takes one")
	}
	if project != "" {
		if _, err := c.oneProject(project); err != nil {
			return "", err
		}
		where = " in project " + project
	}
	if isFile(arg) {
		f, err := c.realPath(arg)
		// A ledger file is two folders below its project's: <project>/<kind>/<file>.
		if err == nil && project != "" && !sameFile(filepath.Dir(filepath.Dir(f)), c.path("projects", project)) {
			err = fail("'%s' isn't%s", arg, where)
		}
		return f, err
	}
	scopes := []string{project}
	if project == "" {
		scopes = c.searchOrder()
	}
	for _, p := range scopes {
		if files := c.files(kind, p); len(files) > 0 {
			f, matches := resolveIn(arg, files)
			if f != "" {
				return f, nil
			}
			if len(matches) > 1 {
				return "", fail("%s", ambiguous(arg, matches))
			}
		}
	}
	return "", fail("no %s matches '%s'%s", strings.TrimSuffix(kind, "s"), arg, where)
}

// freeFiles are the free-form files a user reads, for a project or every project
// when it's empty: those directly inside the home's reports/ and logs/, each
// news/<date>.log, and those directly inside the project's review-eval/.
func (c *Crew) freeFiles(project string) []string {
	if project == "" {
		project = "*"
	}
	globs := []string{c.path("reports", "*"), c.path("logs", "*"), c.path("news", "*.log"), c.path("projects", project, "review-eval", "*")}
	var files []string
	for _, g := range globs {
		matches, _ := filepath.Glob(g)
		for _, m := range matches {
			if fi, err := os.Lstat(m); err == nil && fi.Mode().IsRegular() {
				files = append(files, m)
			}
		}
	}
	return files
}

// resolveName picks the file arg names: one whose name is arg, with or without
// its extension, or else one whose name contains arg. When more than one
// matches, it returns them all and no file. Unlike resolveIn, it knows nothing of
// task numbers or PRs: these files are named freely.
func resolveName(arg string, files []string) (string, []string) {
	var exact, partial []string
	for _, f := range files {
		name := filepath.Base(f)
		switch {
		case name == arg || strings.TrimSuffix(name, filepath.Ext(name)) == arg:
			exact = append(exact, f)
		case strings.Contains(name, arg):
			partial = append(partial, f)
		}
	}
	matches := exact
	if len(matches) == 0 {
		matches = partial
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return "", matches
}

// resolveFile finds a free-form file (freeFiles): a path, or what resolveName
// takes. It looks in the home's folders and those of project, or of the
// default project first, then all of them.
func (c *Crew) resolveFile(arg, project string) (string, error) {
	if isFile(arg) {
		return c.realPath(arg)
	}
	var scopes []string
	if project == "" {
		scopes = c.searchOrder()
	} else {
		p, err := c.scope(project, false)
		if err != nil {
			return "", err
		}
		scopes = []string{p}
	}
	for _, p := range scopes {
		f, matches := resolveName(arg, c.freeFiles(p))
		if f != "" {
			return f, nil
		}
		if len(matches) > 1 {
			s := `"` + arg + `" is ambiguous:`
			for _, m := range matches {
				rel, _ := filepath.Rel(c.Home, m)
				s += "\n  " + rel
			}
			return "", fail("%s", s)
		}
	}
	return "", fail("no file matches '%s'", arg)
}

// realPath is the absolute path a file's path leads to, named under the home
// as crew was given it when it leads into the home. That's how crew lists the
// home's files, so a task named by its path is the same task as the one crew
// lists, even when the home is reached through a symlink.
func (c *Crew) realPath(f string) (string, error) {
	abs, err := filepath.Abs(f)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	home, err := filepath.EvalSymlinks(c.Home)
	if err != nil {
		return real, nil
	}
	if rel, err := filepath.Rel(home, real); err == nil && filepath.IsLocal(rel) {
		return filepath.Join(c.Home, rel), nil
	}
	return real, nil
}

// searchOrder is the scopes a lookup tries in turn: the default project
// (defaultProject), then every project.
func (c *Crew) searchOrder() []string {
	if p, _ := c.defaultProject(); p != "" {
		return []string{p, ""}
	}
	return []string{""}
}

// isProposal says whether f, a file resolve found, is a proposal's: it's in a
// project's proposals directory.
func isProposal(f string) bool { return filepath.Base(filepath.Dir(f)) == "proposals" }

func (c *Crew) resolveTask(arg string) (Task, error) {
	return c.resolveTaskIn(arg, "")
}

// taskArg names t for a crew command run from here: by its ID when that resolves
// back to t, or else by its file's path, quoted for the shell. Another project
// can have a task with the same ID, and it would win as the default project.
func (c *Crew) taskArg(t Task) string {
	if u, err := c.resolveTask(t.ID()); err == nil && sameFile(u.Path, t.Path) {
		return t.ID()
	}
	return "'" + strings.ReplaceAll(t.Path, "'", `'\''`) + "'"
}

// sameFile says whether paths a and b lead to the same file.
func sameFile(a, b string) bool {
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(fa, fb)
}

// resolveTaskIn is resolveTask for a command that was given --project.
func (c *Crew) resolveTaskIn(arg, project string) (Task, error) {
	f, err := c.resolveInProject("tasks", arg, project)
	return Task{Doc{f}}, err
}

func (c *Crew) resolveGoal(arg string) (Goal, error) {
	return c.resolveGoalIn(arg, "")
}

// resolveGoalIn is resolveGoal for a command that was given --project.
func (c *Crew) resolveGoalIn(arg, project string) (Goal, error) {
	f, err := c.resolveInProject("goals", arg, project)
	return Goal{Doc{f}}, err
}
