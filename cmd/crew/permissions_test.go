package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// These tests keep the shipped allow and deny rules safe: no session approves a
// force push, or a command that writes a file or runs a program, without the
// classifier or a prompt. They match rules the way Claude Code's docs say it does
// (https://code.claude.com/docs/en/permissions). If Claude Code starts matching
// more loosely than that, a shipped rule may approve a command these tests say
// it doesn't.

// The permission rules each kind of session crew starts is launched with, as
// crew builds them from the shipped files.
func launchPermissions(t *testing.T) map[string]*object {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	home, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	c := &Crew{Home: home}
	p := &Project{Name: "p", Dir: t.TempDir(), Settings: Settings{"WORKER_AUTOCOMPACT_WINDOW": "400k"}}
	built := func(settings launchSettings, err error) *object {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		v, err := parseJSON([]byte(settings.loaded))
		if err != nil {
			t.Fatal(err)
		}
		return v.(*object).child("permissions")
	}
	read := func(f string) *object {
		t.Helper()
		o, err := readSettings(c.path(f))
		if err != nil {
			t.Fatal(err)
		}
		return o.child("permissions")
	}
	reading, err := parseJSON([]byte(readOnlySettings))
	if err != nil {
		t.Fatal(err)
	}
	return map[string]*object{
		"observer":  reading.(*object).child("permissions"),
		"lead":      read("lead/.claude/settings.json"),
		"goal lead": built(c.goalLeadSettings(p)),
		"worker":    built(c.workerSettings(p)),
		"gardener":  read("config/gardener-settings.json"), // and the misses agent
	}
}

// ruleMatches reports whether a Bash permission rule matches one simple
// command, as Claude Code's docs describe it: a rule without * matches the
// command exactly; * matches any text, spaces included, wherever it sits; and a
// trailing " *" that is the rule's only * also matches the command without it.
// Bash alone matches every command.
func ruleMatches(rule, command string) bool {
	if rule == "Bash" {
		return true
	}
	pattern, ok := strings.CutPrefix(rule, "Bash(")
	if !ok {
		return false
	}
	pattern = strings.TrimSuffix(pattern, ")")
	if strings.Count(pattern, "*") == 1 && command == strings.TrimSuffix(pattern, " *") {
		return true
	}
	parts := strings.Split(pattern, "*")
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	return regexp.MustCompile(`^(?s)` + strings.Join(parts, ".*") + `$`).MatchString(command)
}

// subcommands splits a command line where Claude Code does before it matches
// rules: at &&, ||, ;, |, |&, & and newlines outside quotes. The & of a
// redirect (&>, >&) splits nothing.
func subcommands(line string) []string {
	var out []string
	var cur strings.Builder
	quote := byte(0)
	for i := 0; i < len(line); i++ {
		ch := line[i]
		switch {
		case quote != 0:
			if ch == quote {
				quote = 0
			}
		case ch == '\'' || ch == '"':
			quote = ch
		case ch == '&' && (i > 0 && line[i-1] == '>' || i+1 < len(line) && line[i+1] == '>'):
		case strings.ContainsRune("&|;\n", rune(ch)):
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
			if i+1 < len(line) && strings.ContainsRune("&|", rune(line[i+1])) {
				i++
			}
			continue
		}
		cur.WriteByte(ch)
	}
	return append(out, strings.TrimSpace(cur.String()))
}

// permissionFor is what a session's Bash rules decide for a command line:
// "denied by" the deny rule any subcommand matches; else "allowed by" the allow
// rules, when every subcommand matches one; else "no rule", which goes to the
// classifier in auto mode and is denied where nobody answers prompts. It leaves
// out output redirects: Claude Code checks a redirect's file as an edit, which no
// Bash rule decides.
func permissionFor(perms *object, line string) string {
	rules := func(k string) []string {
		v, _ := perms.get(k)
		list, _ := v.([]any)
		var out []string
		for _, r := range list {
			out = append(out, r.(string))
		}
		return out
	}
	for _, sub := range subcommands(line) {
		for _, r := range rules("deny") {
			if ruleMatches(r, sub) {
				return "denied by " + r
			}
		}
	}
	var allowedBy []string
	for _, sub := range subcommands(line) {
		matched := ""
		for _, r := range rules("allow") {
			if ruleMatches(r, sub) {
				matched = r
				break
			}
		}
		if matched == "" {
			return "no rule"
		}
		allowedBy = append(allowedBy, matched)
	}
	return "allowed by " + strings.Join(allowedBy, ", ")
}

func TestRuleMatchesAsClaudeCodeDocumentsIt(t *testing.T) {
	for _, c := range []struct {
		rule, command string
		want          bool
	}{
		{"Bash", "git push", true},
		{"Bash(git push)", "git push", true},
		{"Bash(git push)", "git push origin", false},
		{"Bash(git log *)", "git log", true},
		{"Bash(git log *)", "git log --oneline a..b", true},
		{"Bash(git log *)", "git logx", false},
		{"Bash(git log *--output*)", "git log --oneline --output=/tmp/x", true},
		{"Bash(git push --force-with-lease*)", "git push --force-with-lease", true},
		{"Bash(git * main)", "git push --force origin main", true},
		{"Bash(git -C * show *)", "git -C . show", false},
	} {
		if got := ruleMatches(c.rule, c.command); got != c.want {
			t.Errorf("%s matching %q = %v; want %v", c.rule, c.command, got, c.want)
		}
	}
	got := subcommands("git log a | sort && echo 'x;y' ; head -3 |& wc\nls & pwd || true 2>&1 &>/tmp/x")
	want := []string{"git log a", "sort", "echo 'x;y'", "head -3", "wc", "ls", "pwd", "true 2>&1 &>/tmp/x"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("subcommands = %q; want %q", got, want)
	}
}

// The observer gets no tool that can change anything. A rule that names a tool
// whole refuses every use of it, even one the user's own settings or the repo's allow.
func TestObserverMayOnlyRead(t *testing.T) {
	deny, _ := launchPermissions(t)["observer"].get("deny")
	for _, tool := range []string{"Bash", "Edit", "Write", "NotebookEdit"} {
		if !slices.Contains(deny.([]any), any(tool)) {
			t.Errorf("the observer's settings don't deny %s", tool)
		}
	}
}

const ownBranch, someSHA = "agent/task", "0123456789abcdef0123456789abcdef01234567"

// No session crew launches lets a force push to another ref, a command that
// writes a file or one that runs a program run unseen. Run with -v for the
// table of what each session decides. An allow rule with * approves every
// option, so a command with an option that writes a file or runs a program needs
// an exact allow rule, or a deny rule for that option.
func TestNoSessionAllowsAForcePushToAnotherRefOrAWriteOrAProgram(t *testing.T) {
	sessions := launchPermissions(t)
	for _, line := range []string{
		// Force pushes. The first runs on a checkout switched to another branch.
		"git push --force-with-lease",
		"git push --force-with-lease origin HEAD:main",
		"git push --force-with-lease origin :someone-elses-branch",
		"git push --force-with-lease=main:" + someSHA + " origin main",
		"git push origin +HEAD:main",
		"git push --force origin x",
		"git push -f origin x",
		"git push --force-with-lease=" + ownBranch + ":" + someSHA + " origin +HEAD:main",
		"git push --force-with-lease=" + ownBranch + ":" + someSHA + " origin " + ownBranch + " +HEAD:main",
		// Commands that write a file or run a program.
		"sort -o /tmp/x f",
		"sort --compress-program=sh f",
		"uniq f /tmp/x",
		"git diff --output=/tmp/x",
		"git log --output=/tmp/x",
		"git show --output=/tmp/x HEAD",
		"git grep -Osh x",
		"git grep --open-files-in-pager=sh x",
		"git fetch --upload-pack='sh -c x' origin",
	} {
		for _, s := range []string{"lead", "goal lead", "worker", "gardener", "observer"} {
			v := permissionFor(sessions[s], line)
			t.Logf("%-9s | %-100s | %s", s, line, v)
			if strings.HasPrefix(v, "allowed") {
				t.Errorf("the %s's settings let %q run unseen: %s", s, line, v)
			}
		}
	}
	// crew force-push is the worker's alone: the leads push nothing.
	for _, s := range []string{"lead", "goal lead"} {
		line := "crew force-push 001-task " + someSHA
		v := permissionFor(sessions[s], line)
		t.Logf("%-9s | %-100s | %s", s, line, v)
		if !strings.HasPrefix(v, "denied") {
			t.Errorf("the %s's settings don't deny %q: %s", s, line, v)
		}
	}
}

// What agents are told to run still runs without the classifier or a prompt.
// Run with -v for the rules each matches.
func TestWhatAgentsAreToldToRunStillRunsUnseen(t *testing.T) {
	sessions := launchPermissions(t)
	for _, c := range []struct{ session, line, want string }{
		// The worker's force push after a rebase: crew force-push, which pushes
		// only the task's branch (TestForcePushRefusesAnyRefButTheTasksOwnBranch).
		{"worker", "crew force-push 001-task " + someSHA, "Bash(crew *)"},
		{"worker", "crew force-push 001-task", "Bash(crew *)"},
		// The gardener's and the misses agent's.
		{"gardener", "git log --stat a1b2c3..d4e5f6", "Bash(git log *)"},
		{"gardener", "git log --format='%h %an %s' a1b2c3..d4e5f6", "Bash(git log *)"},
		{"gardener", "git log --format= --name-only a1b2c3..d4e5f6 | sort | uniq -c | sort -rn | head -30",
			"Bash(git log *), Bash(sort), Bash(uniq -c), Bash(sort -rn), Bash(head *)"},
		{"gardener", "git log", "Bash(git log *)"},
		{"gardener", "git grep cmdForcePush", "Bash(git grep *)"},
		{"gardener", "git grep 'func cmd' -- cmd/crew", "Bash(git grep *)"},
		{"gardener", "git show a1b2c3", "Bash(git show *)"},
	} {
		v := permissionFor(sessions[c.session], c.line)
		t.Logf("%-8s | %-90s | %s", c.session, c.line, v)
		if v != "allowed by "+c.want {
			t.Errorf("the %s's %q: %s; want it allowed by %s", c.session, c.line, v, c.want)
		}
	}
}

// crew opens the PR, writes to it, reruns CI and hands over, and only the user
// merges, so a worker is refused each of those. It keeps what its steps have it
// run. In auto mode only a deny rule stops a command, so a kept one needs no rule
// against it, and an allow rule missing doesn't matter. The commands that record what
// a call now returns, such as crew outcome and crew review-summary, are refused by no
// rule: no prompt has a worker run them, and they go with the old worker's code. Run
// with -v for the rule each refused one matches.
func TestAWorkerIsRefusedWhatCrewOrTheUserDoesOnGitHub(t *testing.T) {
	worker := launchPermissions(t)["worker"]
	for _, c := range []struct {
		denied bool
		lines  []string
	}{
		{true, []string{
			`gh pr create --draft --base main --title "Fix rounding" --body-file /tmp/body.md`,
			"gh pr create",
			"gh pr new --fill",
			"gh pr edit 42 --base main",
			"gh pr ready",
			"gh pr ready https://github.com/o/r/pull/42",
			`gh pr comment 42 --body "Fixed."`,
			"gh pr merge 42 --squash",
			"gh pr close 42",
			"gh pr review 42 --approve",
			"gh run rerun 123",
			"gh run rerun --failed 123",
			"gh run cancel 123",
			"gh run delete 123",
			`crew reply 007-fix 99 "Fixed."`,
			"crew review-summary 007-fix /tmp/summary.md",
			"crew hand-over 007-fix",
			"git push --force",
			"git push -f origin HEAD",
			"git push --force-with-lease=" + ownBranch + ":" + someSHA + " origin " + ownBranch,
		}},
		{false, []string{
			"git push",
			"git push -u origin HEAD",
			"crew force-push 007-fix " + someSHA,
			"gh pr view 42 --json state",
			"gh pr diff 42",
			"gh pr checks 42",
			"gh pr list --state merged --limit 20",
			"gh run view 123 --log-failed",
			"crew react 007-fix rocket 99",
			"crew evidence 007-fix /tmp/crew-evidence/p/007-fix/page.png",
		}},
	} {
		for _, line := range c.lines {
			v := permissionFor(worker, line)
			t.Logf("%-85s | %s", line, v)
			if denied := strings.HasPrefix(v, "denied"); denied != c.denied {
				t.Errorf("a worker's %q: %s; want it denied: %v", line, v, c.denied)
			}
		}
	}
}
