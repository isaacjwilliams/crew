package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// doctor refuses what it doesn't know before it checks anything, so a
// mistyped --with-agents never ends in "Required checks passed.".
func TestDoctorRefusesAnOptionItDoesntKnow(t *testing.T) {
	f := newTestCrew(t, "git")
	for arg, want := range map[string]string{
		"--with-agent": "'--with-agent' isn't an option here; usage: crew doctor [--with-agents]",
		"agents":       "usage: crew doctor [--with-agents]",
	} {
		printed := watchTerminal(t)
		err := cmdDoctor(f.Crew, []string{arg})
		if out := printed(); out != "" {
			t.Errorf("crew doctor %s printed %q, want nothing", arg, out)
		}
		if err == nil || err.Error() != want {
			t.Errorf("crew doctor %s returned %v, want %q", arg, err, want)
		}
	}
}

// installed gives f's home what crew install, crew project add and Claude
// Code's trust prompt would, so that every required setup check passes.
func installed(t *testing.T, f testCrew) {
	t.Helper()
	onlyOnPath(t, "git", "curl")
	home, _ := os.UserHomeDir()
	writeFile(t, f.Crew, version+"\n", "VERSION")
	for _, name := range linkedCommands {
		writeFile(t, f.Crew, "", "bin", name)
		if err := os.MkdirAll(filepath.Join(home, ".local/bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(f.path("bin", name), filepath.Join(home, ".local/bin", name)); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, f.Crew, "", "bin", "crew-guard")
	if err := os.Chmod(f.path("bin", "crew-guard"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"lead/.claude/settings.json", "config/worker-settings.json", "config/gardener-settings.json"} {
		shipped, err := os.ReadFile(filepath.Join("../..", file))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, f.Crew, string(shipped), file)
	}
	writeFile(t, f.Crew, "{}\n", "lead", ".claude", "settings.local.json")
	writeFile(t, f.Crew, fmt.Sprintln(ledgerFormat), "projects", "p", "ledger-format")
	writeFile(t, f.Crew, "REPO="+f.repo+"\n", "projects", "p", "local.env")
	trust := `{"projects": {"` + f.Settings["WORK_ROOT"] + `": {"hasTrustDialogAccepted": true}}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(trust), 0o644); err != nil {
		t.Fatal(err)
	}
}

// With the flag, doctor checks its setup, then runs each of Claude Code's
// checks, in order, then the check of what each project's workers load. Their
// calls are on Haiku and end with crew, and it prints a line for each check.
// A17's calls are started by crew run again, as their starter. The calls fail
// here, so doctor fails, though its setup passed.
func TestDoctorWithAgentsRunsEachOfClaudeCodesChecks(t *testing.T) {
	f := newTestCrew(t, "git")
	installed(t, f)
	f.fakes.claude.StreamWontStart = errors.New("no Claude Code here")
	starters := recordSteps(t)
	printed := watchTerminal(t)
	if err := f.checkSetup(); err != nil {
		t.Fatalf("the setup checks failed:\n%s", printed())
	}
	setup := printed()

	printed = watchTerminal(t)
	err := cmdDoctor(f.Crew, []string{"--with-agents"})
	out, found := strings.CutPrefix(printed(), setup+"Claude Code, in calls on Haiku (done within 4 minutes)\n")
	if !found {
		t.Fatalf("crew doctor --with-agents printed:\n%s\nwant its setup checks' lines, then the live checks'", out)
	}

	var checks []string
	for _, check := range claudecode.Checks() {
		checks = append(checks, check.Name)
	}
	checks = append(checks, "p: a worker's call loads nothing of yours that crew turns off")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != len(checks)+1 || lines[len(checks)] != "Some of Claude Code's checks failed." {
		t.Fatalf("the live checks printed:\n%s\nwant a line for each of the %d checks, then that some failed", out, len(checks))
	}
	for i, check := range checks {
		if want := "  FAIL " + check + " — "; !strings.HasPrefix(lines[i], want) {
			t.Errorf("line %d is %q, want %q and why", i+1, lines[i], want)
		}
	}
	if exitCode(err) != 1 {
		t.Errorf("crew doctor --with-agents exited %d (%v), want 1", exitCode(err), err)
	}
	if got := starters(); !slices.Equal(got, []string{"doctor --starter A17"}) {
		t.Errorf("crew ran again as %q, want once as A17's starter", got)
	}
	if want := len(checks) - 1; len(f.fakes.claude.Prints) < want {
		t.Errorf("the checks started %d calls in doctor, want one for each of the %d checks but A17", len(f.fakes.claude.Prints), want)
	}
	for i, args := range f.fakes.claude.Prints {
		// A21's call asks for a model no agent has, which Claude Code refuses
		// before it runs one.
		if model := args[slices.Index(args, "--model")+1]; model != "haiku" && model != agent.UnknownModel {
			t.Errorf("a call ran on %q: %q", model, args)
		}
		if l := f.fakes.claude.PrintLimits[i]; l != (limit{endsWithCrew: true}) {
			t.Errorf("a call ran with the limit %+v, want one that ends it with crew", l)
		}
	}
}

// As A17's starter, crew starts the call its input describes as A17's check
// does, through crew's runner, with a limit that lets it outlive crew, and says
// it has.
func TestDoctorsStarterStartsA17sCallToOutliveIt(t *testing.T) {
	f := newTestCrew(t, "git")
	dir := t.TempDir()
	t.Chdir(dir)
	spec, err := json.Marshal(agent.Spec{Prompt: "go on", Output: filepath.Join(dir, "call.jsonl"),
		Group: proc.Group{Name: "crew-test-starter", Dir: dir}})
	if err != nil {
		t.Fatal(err)
	}
	stdin, in, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	in.Write(spec)
	in.Close()
	was := os.Stdin
	os.Stdin = stdin
	t.Cleanup(func() { os.Stdin = was; stdin.Close() })

	printed := watchTerminal(t)
	err = cmdDoctor(f.Crew, []string{"--starter", "A17"})
	if out := printed(); err != nil || out != "started\n" {
		t.Fatalf("the starter printed %q and returned %v, want it to say it started the call", out, err)
	}
	if len(f.fakes.claude.Prints) != 1 {
		t.Fatalf("the starter started %d calls, want 1", len(f.fakes.claude.Prints))
	}
	if args := f.fakes.claude.Prints[0]; !slices.Contains(args, "Bash(./await *)") {
		t.Errorf("the call ran %q, want it allowed A17's command", args)
	}
	if l := f.fakes.claude.PrintLimits[0]; l != (limit{}) {
		t.Errorf("the call ran with the limit %v, ending with crew: %t; want neither, so it outlives the starter", l, l.endsWithCrew)
	}
}

// Plain doctor starts no call. It prints and exits as its setup checks do, and
// then reminds you of the live checks unless they last all passed with the
// versions of Claude Code and crew installed now.
func TestPlainDoctorRemindsOfTheLiveChecksUntilTheyPassOnTheseVersions(t *testing.T) {
	never := "Claude Code's checks have never all passed on this machine.\n"
	otherClaude := "Claude Code's checks last all passed on 2.1.300, not on 2.1.333.\n"
	otherCrew := "Claude Code's checks last all passed with crew 0.40.0, not with 0.41.0.\n"
	run := "Run crew doctor --with-agents to check, in calls on Haiku, what crew relies on it for.\n"
	for _, tc := range []struct {
		name     string
		passed   checkedVersions
		reminder string
	}{
		{"never run", checkedVersions{}, never + run},
		{"passed on these versions", checkedVersions{"2.1.333", "0.41.0"}, ""},
		{"passed on another Claude Code", checkedVersions{"2.1.300", "0.41.0"}, otherClaude + run},
		{"passed with another crew", checkedVersions{"2.1.333", "0.40.0"}, otherCrew + run},
		{"passed on another of each", checkedVersions{"2.1.300", "0.40.0"}, otherClaude + otherCrew + run},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.fakes.claude.Version = "2.1.333"
			writeFile(t, f.Crew, "0.41.0\n", "VERSION")
			if tc.passed != (checkedVersions{}) {
				if err := f.changeLiveRecord(func(r *liveRecord) { r.Passed = tc.passed }); err != nil {
					t.Fatal(err)
				}
			}
			printed := watchTerminal(t)
			setupErr := f.checkSetup()
			setup := printed()

			printed = watchTerminal(t)
			err := cmdDoctor(f.Crew, nil)
			out := printed()

			if out != setup+tc.reminder {
				t.Errorf("crew doctor printed:\n%s\nwant its setup checks' lines, then:\n%s", out, tc.reminder)
			}
			if exitCode(err) != exitCode(setupErr) {
				t.Errorf("crew doctor exited %d, want %d as its setup checks do", exitCode(err), exitCode(setupErr))
			}
			if len(f.fakes.claude.Prints) > 0 {
				t.Errorf("crew doctor ran claude: %q", f.fakes.claude.Prints)
			}
		})
	}
}

// Only a run in which every live check passed quiets the reminder: a run with
// a failure leaves it as it was.
func TestTheLiveChecksRememberOnlyVersionsTheyAllPassedOn(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.claude.Version = "2.1.333"
	writeFile(t, f.Crew, "0.41.0\n", "VERSION")

	printed := watchTerminal(t)
	f.checkAgents(t.Context(), []liveCheck{passingCheck, failingCheck})
	printed()
	if got := readLiveRecord().Passed; got != (checkedVersions{}) {
		t.Errorf("a run with a failure kept %+v, want nothing", got)
	}

	printed = watchTerminal(t)
	f.checkAgents(t.Context(), []liveCheck{passingCheck})
	printed()
	if got, want := readLiveRecord().Passed, (checkedVersions{Claude: "2.1.333", Crew: "0.41.0"}); got != want {
		t.Errorf("a run that passed kept %+v, want %+v", got, want)
	}
}

// doctor checks what each service crew host up turned on can find, and only
// those, as the system's service manager reports them.
func TestDoctorChecksTheServicesTurnedOn(t *testing.T) {
	f := newTestCrew(t, "git")
	on := crewServices[0]
	f.fakes.services.enabled = []string{on}
	printed := watchTerminal(t)
	f.checkSetup()
	out := printed()
	for _, s := range crewServices {
		service, _, _ := f.servicePath(s)
		if checked := strings.Contains(out, service+" finds git"); checked != (s == on) {
			t.Errorf("doctor checked %s's tools: %v, want %v; it printed:\n%s", s, checked, s == on, out)
		}
	}
}

// With the flag, doctor fails when its setup does, though every live check
// passed.
func TestDoctorWithAgentsFailsWhenItsSetupFails(t *testing.T) {
	f := newTestCrew(t, "git")
	printed := watchTerminal(t)
	err := f.doctorWithAgents([]liveCheck{passingCheck})
	out := printed()
	if !strings.Contains(out, "Some required checks failed.\n") || !strings.HasSuffix(out, "Claude Code's checks passed.\n") {
		t.Fatalf("doctor printed:\n%s\nwant its setup to fail and the live checks to pass", out)
	}
	if exitCode(err) != 1 {
		t.Errorf("it exited %d (%v), want 1", exitCode(err), err)
	}
}

// Doctor asks each project's origin, evidence repo and gh whether they answer, and fails
// naming the project, which of them, and what was said. It leaves every ref as it was.
func TestDoctorChecksWhatTheWorkGoesThrough(t *testing.T) {
	const (
		push         = " answers a fetch and a dry run of a push (a rule or hook there can still refuse a real one)"
		origin       = "p: origin" + push
		evidenceRepo = "p: the evidence repo" + push
		gh           = "p: gh reaches its repo"
	)
	for name, c := range map[string]struct {
		does  func(t *testing.T, f testCrew, evidence string)
		fails string // the check that fails, if one does
		says  string
	}{
		"all answer": {does: func(*testing.T, testCrew, string) {}},
		"origin gone": {func(t *testing.T, f testCrew, _ string) {
			cutOff(gitRepo{t, f.repo})
		}, origin, "does not appear to be a git repository"},
		"read-only access": {func(t *testing.T, f testCrew, _ string) {
			refuses := filepath.Join(t.TempDir(), "receive-pack")
			writeScript(t, refuses, "echo 'Write access to repository not granted.' >&2\nexit 1")
			gitRepo{t, f.repo}.git("config", "remote.origin.receivepack", refuses)
		}, origin, "Write access to repository not granted."},
		"the evidence repo gone": {func(t *testing.T, _ testCrew, evidence string) {
			if err := os.Rename(evidence, evidence+".gone"); err != nil {
				t.Fatal(err)
			}
		}, evidenceRepo, "does not appear to be a git repository"},
		"gh refused": {func(_ *testing.T, f testCrew, _ string) { f.fakes.gh.Down = true }, gh, "error connecting"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			installed(t, f)
			evidence, _ := f.evidenceRepo(t)
			f.setting(t, "EVIDENCE_REPO="+evidence)
			refs := func() string {
				return gitRepo{t, f.origin}.git("for-each-ref") + gitRepo{t, f.repo}.git("for-each-ref")
			}
			before, evidenceBefore := refs(), gitRepo{t, evidence}.git("for-each-ref")
			c.does(t, f, evidence)

			printed := watchTerminal(t)
			err := cmdDoctor(f.Crew, nil)
			out := printed()

			for _, check := range []string{origin, evidenceRepo, gh} {
				want := "  ok   " + check + "\n"
				if check == c.fails {
					want = "  FAIL " + check + " — "
				}
				if !strings.Contains(out, want) {
					t.Errorf("doctor printed\n%s\nwant %q", out, want)
				}
			}
			if !strings.Contains(out, c.says) {
				t.Errorf("doctor printed\n%s\nwant what was said: %q", out, c.says)
			}
			if failed := exitCode(err) == 1; failed != (c.fails != "") {
				t.Errorf("doctor ended with %v", err)
			}
			if refs() != before {
				t.Errorf("the refs are\n%s\nwant them as they were:\n%s", refs(), before)
			}
			if _, err := os.Stat(evidence); err == nil {
				if now := (gitRepo{t, evidence}).git("for-each-ref"); now != evidenceBefore {
					t.Errorf("the evidence repo's refs are\n%s\nwant them as they were:\n%s", now, evidenceBefore)
				}
			}
		})
	}
}
