package main

// crew guard is the PreToolUse hook that keeps each crew agent's file edits in
// bounds: `crew guard <lead|worker|gardener>` on Edit, Write and NotebookEdit,
// which bin/crew-guard runs for the agents' settings and frontmatter. It reads the
// hook JSON on stdin. Exit 0 allows the call; exit 2 blocks it, and the message on
// stderr goes back to the agent. Whenever it can't work out the path, it blocks.
//
// It checks only the file tools, whose target path is structured input, so no
// shell parsing is involved. Bash isn't checked: shell parsing can never be
// complete. Workers run it in auto mode, the gardener only with its read-only
// allow list, and the agent prompts say what they may do on GitHub.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type guard struct {
	role       string
	home       string   // the crew home; only its state paths take edits
	scratch    []string // directories every role may write in
	projectDir string   // where a worker's session was started: CLAUDE_PROJECT_DIR
}

func cmdGuard(args []string) {
	role := ""
	if len(args) > 0 {
		role = args[0]
	}
	block := func(msg string) {
		fmt.Fprintf(os.Stderr, "Blocked by crew-guard (%s): %s\n", role, msg)
		os.Exit(2)
	}
	if len(args) != 1 || (role != "lead" && role != "worker" && role != "gardener") {
		block("usage: crew-guard <lead|worker|gardener>")
	}
	input, err := io.ReadAll(os.Stdin)
	if err != nil {
		block("can't read the hook's input: " + err.Error())
	}
	tmp := os.Getenv("TMPDIR") // in a worker's call, its task's temp folder (env in agent/claude)
	if tmp == "" {
		tmp = "/tmp"
	}
	userHome, _ := os.UserHomeDir()
	g := guard{
		role:       role,
		home:       crewHome(),
		scratch:    []string{tmp, "/tmp", filepath.Join(userHome, ".claude/jobs"), filepath.Join(userHome, ".claude/plans"), os.Getenv("CLAUDE_JOB_DIR")},
		projectDir: os.Getenv("CLAUDE_PROJECT_DIR"),
	}
	if err := g.check(input); err != nil {
		block(err.Error())
	}
}

// check returns nil when the edit the hook input describes is allowed, and why
// not otherwise.
func (g guard) check(input []byte) error {
	var hook struct {
		Cwd       string `json:"cwd"`
		ToolInput struct {
			FilePath     string `json:"file_path"`
			NotebookPath string `json:"notebook_path"`
		} `json:"tool_input"`
	}
	if err := json.Unmarshal(input, &hook); err != nil {
		return fmt.Errorf("can't read the hook's input as JSON, so this action can't be checked")
	}
	cwd := hook.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	p := hook.ToolInput.FilePath
	if p == "" {
		p = hook.ToolInput.NotebookPath
	}
	if p == "" {
		return nil
	}
	if !filepath.IsAbs(p) {
		p = cwd + "/" + p // not filepath.Join, which would apply a ".." before canonical resolves the link it follows
	}
	path, err := canonical(p)
	if err != nil {
		return fmt.Errorf("can't work out where %s leads (%v), so it can't be checked", p, err)
	}

	home, err := canonical(g.home)
	if err != nil {
		return fmt.Errorf("can't work out where the crew home %s is (%v)", g.home, err)
	}
	// Paths are compared as spelled, so on a case-insensitive volume a home
	// spelled with other case is blocked, never allowed. Lowercasing them would
	// judge a case-sensitive volume wrongly.
	if under(path, home) {
		// Some agents may not edit memory.md, and none may edit the project's
		// launch settings, mcp.json or ledger-format. They're in projects/, a state
		// path, so this comes before the check below, which allows them all.
		// Names are compared ignoring case: on a Mac, Memory.md is the same file.
		if filepath.Dir(filepath.Dir(path)) == filepath.Join(home, "projects") {
			switch strings.ToLower(filepath.Base(path)) {
			case "memory.md":
				// Only the lead writes it, and only on the user's say-so. A goal lead
				// shares the lead's role, so only its prompt keeps it out.
				if g.role != "lead" {
					return fmt.Errorf("%s holds the facts the user approved, and only the lead edits it. Suggest a fact with 'crew remember' instead.", path)
				}
			case "mcp.json", "mcp.local.json":
				// Every lead starts the servers in them without asking, so no agent
				// edits them, the lead included: goal leads share its role.
				return fmt.Errorf("%s gives the project's sessions and every lead their MCP servers, so only the user edits mcp.json. Ask them to make the change.", path)
			case "project.env", "local.env", "worker-settings.json":
				// They set how the project's sessions are launched: their permission
				// mode and the commands they may run unseen. An agent that could edit
				// them could widen its own reach, so none does, the lead included.
				return fmt.Errorf("%s sets how the project's sessions are launched, so only the user edits it. Ask them to make the change.", path)
			case "ledger-format":
				return fmt.Errorf("%s says which records the project's ledger has, and only crew migrate changes it.", path)
			}
		}
		// Records are typed facts crew decides from, and only its commands write them.
		if under(path, filepath.Join(home, "projects")) && strings.HasSuffix(strings.ToLower(path), ".records.jsonl") {
			how := "Add an item still to learn with 'crew to-learn TASK \"<item>\"', and settle one with 'crew learned TASK ITEM \"<answer>\"'. Record a spike's conclusion with 'crew conclude TASK \"<conclusion>\"'."
			if strings.EqualFold(filepath.Base(path), filepath.Base(Doc{Path: suggestionsFile}.RecordsPath())) {
				how = "Suggest a fact with 'crew remember', and settle a suggestion with 'crew keep ID' or 'crew decline ID --why TEXT'."
			}
			return fmt.Errorf("%s holds records only crew commands write. %s", path, how)
		}
		for _, s := range statePaths {
			if under(path, filepath.Join(home, s)) {
				return nil
			}
		}
		return fmt.Errorf("%s is part of crew itself. In the crew home only the ledger takes edits: %s/projects and %s/reports.", path, home, home)
	}
	for _, dir := range g.scratch {
		if dir == "" {
			continue
		}
		if d, err := canonical(dir); err == nil && under(path, d) {
			return nil
		}
	}

	switch g.role {
	case "worker":
		// The session's project dir is where it was launched (its worktree), even if
		// it has since cd'd elsewhere.
		base := g.projectDir
		if base == "" {
			base = cwd
		}
		top, _ := git(base, "rev-parse", "--show-toplevel")
		if top == "" {
			return errors.New("not inside a git worktree; workers only edit files in their own worktree.")
		}
		topDir, err := canonical(top)
		if err != nil {
			return fmt.Errorf("can't work out where the worktree %s is (%v)", top, err)
		}
		if common, _ := git(base, "rev-parse", "--path-format=absolute", "--git-common-dir"); common != "" {
			if main, err := canonical(filepath.Dir(common)); err == nil && main == topDir {
				return fmt.Errorf("this session is running in the main checkout (%s), not a crew worktree. Workers must be started with 'crew dispatch'.", top)
			}
		}
		if under(path, topDir) {
			return nil
		}
		return fmt.Errorf("%s is outside your worktree (%s). Only edit files in your worktree, or the ledger via crew.", path, top)
	case "lead":
		return fmt.Errorf("the lead only writes to the ledger (%s/projects, %s/reports). Put code changes in a task and dispatch it.", home, home)
	default:
		return fmt.Errorf("the gardener only writes to the ledger (%s/projects, %s/reports).", home, home)
	}
}

// under reports whether path is root or inside it. Both must be canonical.
func under(path, root string) bool {
	return path == root || strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/")
}

// canonical returns p as an absolute path with every symlink in it resolved, as
// `realpath -m` does: the part that doesn't exist yet is taken as written. It
// fails when it can't tell where p leads, a symlink loop say.
func canonical(p string) (string, error) {
	if !filepath.IsAbs(p) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		p = wd + "/" + p // not filepath.Join, which would apply a ".." before the link it follows is resolved
	}
	out := "/"
	rest := strings.Split(p, "/")
	links := 0
	for len(rest) > 0 {
		c := rest[0]
		rest = rest[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			out = filepath.Dir(out)
			continue
		}
		next := filepath.Join(out, c)
		fi, err := os.Lstat(next)
		if errors.Is(err, fs.ErrNotExist) {
			out = next
			continue
		}
		if err != nil {
			return "", err
		}
		if fi.Mode()&fs.ModeSymlink == 0 {
			out = next
			continue
		}
		if links++; links > 255 {
			return "", fmt.Errorf("too many symlinks at %s", next)
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(target) {
			out = "/"
		}
		rest = append(strings.Split(target, "/"), rest...)
	}
	return out, nil
}
