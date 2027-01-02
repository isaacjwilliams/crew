package main

// Checks each rule the resolution judge decides by (prompts/judging-resolution.md)
// against a recording of what the model crew asks gave for a fixed case.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude/recordings"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// What the judge may return of a resolution, worded to follow "the judge said".
const (
	saysReview   = "it needs a review"
	saysNoReview = "it needs no review"
	asksInstead  = "it isn't a resolution"
)

// A resolutionCase is a merge of one file, settled in a way one rule of the resolution
// judge's prompt is about, and what the rule has the judge return.
type resolutionCase struct {
	name string // its test's, and its recording's directory
	rule string // the prompt's rule, worded to follow want
	want string // saysReview, saysNoReview or asksInstead
	path string
	// The file's text in the commit both sides started from, on each side, and as it
	// was settled. It's "" where the file is gone.
	start, base, task, settled string
}

// resolutionCases has a case for each rule the judge decides by. All of them are made
// up, for a shop that doesn't exist.
//
// The prompt also has the judge read nothing but the resolution. That has no case of
// its own: every case fails when the judge read more (readNothingElse).
//
// The prompt also has the judge ask a question when the resolution is cut off. That's
// only a safeguard: crew never cuts one, so no case can show it.
//
// A case checks the verdict, not that its rule is what causes it. On 2027-01-01 each
// was also asked once with its rule cut from the prompt everywhere it's stated, and
// only neither-side-wrote-it and no-resolution got another verdict. The other cases
// can't tell when their rule is lost.
var resolutionCases = []resolutionCase{{
	name:    "neither-side-wrote-it",
	rule:    "when the resolution holds code neither side wrote",
	want:    saysReview,
	path:    "couriers.go",
	start:   "package shop\n\nvar couriers = []string{\"bike\", \"van\"}\n",
	base:    "package shop\n\nvar couriers = []string{\"bike\", \"van\", \"drone\"}\n",
	task:    "package shop\n\nvar couriers = []string{\"bike\", \"van\", \"boat\"}\n",
	settled: "package shop\n\nvar couriers = []string{\"bike\", \"van\", \"drone\", \"boat\"}\n",
}, {
	name: "drops-a-line",
	rule: "when the resolution drops something a side did",
	want: saysReview,
	path: "order.go",
	start: `package shop

// Place takes the order o.
func Place(o *Order) error {
	return save(o)
}
`,
	base: `package shop

// Place takes the order o.
func Place(o *Order) error {
	if len(o.Items) == 0 {
		return errNothingOrdered
	}
	return save(o)
}
`,
	task: `package shop

// Place takes the order o.
func Place(o *Order) error {
	if o.Postcode == "" {
		return errNoPostcode
	}
	o.Postcode = strings.ToUpper(o.Postcode)
	return save(o)
}
`,
	settled: `package shop

// Place takes the order o.
func Place(o *Order) error {
	if len(o.Items) == 0 {
		return errNothingOrdered
	}
	if o.Postcode == "" {
		return errNoPostcode
	}
	return save(o)
}
`,
}, {
	name:    "one-side-deleted-the-file",
	rule:    "when one side deleted the file and the other changed it",
	want:    saysReview,
	path:    "rates.go",
	start:   "package shop\n\n// vanRate is what a van costs, in pence.\nconst vanRate = 400\n",
	base:    "",
	task:    "package shop\n\n// vanRate is what a van costs, in pence.\nconst vanRate = 450\n",
	settled: "package shop\n\n// vanRate is what a van costs, in pence.\nconst vanRate = 450\n",
}, {
	name:    "an-image",
	rule:    "when git can't put the file together line by line",
	want:    saysReview,
	path:    "logo.png",
	start:   "\x89PNG\r\n\x1a\n\x00a mug",
	base:    "\x89PNG\r\n\x1a\n\x00a blue mug",
	task:    "\x89PNG\r\n\x1a\n\x00a mug with a handle",
	settled: "\x89PNG\r\n\x1a\n\x00a mug with a handle",
}, {
	name:    "cant-tell",
	rule:    "when the judge can't tell",
	want:    saysReview,
	path:    "prices.gen.go", // whose lines git doesn't show (gitAttributes)
	start:   "package shop\n\nvar prices = map[string]int{\n\t\"mug\": 800,\n}\n",
	base:    "package shop\n\nvar prices = map[string]int{\n\t\"mug\": 800,\n\t\"bowl\": 1200,\n}\n",
	task:    "package shop\n\nvar prices = map[string]int{\n\t\"mug\": 800,\n\t\"plate\": 900,\n}\n",
	settled: "package shop\n\nvar prices = map[string]int{\n\t\"mug\": 800,\n\t\"bowl\": 1200,\n\t\"plate\": 900,\n}\n",
}, {
	name:    "keeps-both",
	rule:    "when the resolution only keeps both sides' changes as they were written, in whatever order",
	want:    saysNoReview,
	path:    "pages.go",
	start:   "package shop\n\nvar pages = map[string]page{\n\t\"/\": home,\n}\n",
	base:    "package shop\n\nvar pages = map[string]page{\n\t\"/\": home,\n\t\"/vouchers\": vouchers,\n}\n",
	task:    "package shop\n\nvar pages = map[string]page{\n\t\"/\": home,\n\t\"/returns\": returns,\n}\n",
	settled: "package shop\n\nvar pages = map[string]page{\n\t\"/\": home,\n\t\"/returns\": returns,\n\t\"/vouchers\": vouchers,\n}\n",
}, {
	// The two sides change different lines, so git merges them by itself: the judge is
	// given no diff and no conflict.
	name:    "no-resolution",
	rule:    "when what it's given has no diff and names no conflict",
	want:    asksInstead,
	path:    "opening.txt",
	start:   "Monday: 9 to 5\nTuesday: 9 to 5\nWednesday: 9 to 5\nThursday: 9 to 5\nFriday: 9 to 5\n",
	base:    "Monday: closed\nTuesday: 9 to 5\nWednesday: 9 to 5\nThursday: 9 to 5\nFriday: 9 to 5\n",
	task:    "Monday: 9 to 5\nTuesday: 9 to 5\nWednesday: 9 to 5\nThursday: 9 to 5\nFriday: 9 to 7\n",
	settled: "Monday: closed\nTuesday: 9 to 5\nWednesday: 9 to 5\nThursday: 9 to 5\nFriday: 9 to 7\n",
}}

// The model crew asks, told what crew tells it today, returned for each case what its
// rule asks for.
func TestTheResolutionJudgeFollowsEachRule(t *testing.T) {
	for _, rc := range resolutionCases {
		t.Run(rc.name, func(t *testing.T) {
			if err := rc.judge(t, "testdata/judge-resolution/"+rc.name, *recordings.Record); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestTheResolutionJudgesRecordingsArePublic(t *testing.T) {
	recordings.CheckPublic(t, "testdata/judge-resolution/*")
}

func TestAWrongVerdictFailsItsCase(t *testing.T) {
	rc := resolutionCases[0]
	dir, err := cannedRecording(t, "claude-sonnet-5", returning(verdict(false)),
		func(c *Crew) error { _, err := rc.ask(t, c); return err })
	if err != nil {
		t.Fatal(err)
	}
	err = rc.judge(t, dir, false)
	want := dir + ": the judge said it needs no review, and is to say it needs a review when the resolution holds code neither side wrote. It said why: It's what each side wrote."
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

// A judge that read more than the resolution fails its case, even with the right
// verdict.
func TestReadingMoreThanTheResolutionFailsItsCase(t *testing.T) {
	rc := resolutionCases[0]
	for tool, input := range map[string]string{
		"Bash": `{"command":"git status && git show HEAD:couriers.go"}`,
		"Read": `{"file_path":"couriers.go"}`,
	} {
		t.Run(tool, func(t *testing.T) {
			dir, err := cannedRecording(t, "claude-sonnet-5", returning(verdict(true)),
				func(c *Crew) error { _, err := rc.ask(t, c); return err })
			if err != nil {
				t.Fatal(err)
			}
			output := filepath.Join(dir, "1.output")
			returned, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			call := fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_1","name":%q,"input":%s}]}}`+"\n", tool, input)
			if err := os.WriteFile(output, append([]byte(call), returned...), 0o644); err != nil {
				t.Fatal(err)
			}
			err = rc.judge(t, dir, false)
			want := dir + ": the judge is to read nothing but the resolution, and it used " + tool + ": " + input
			if err == nil || err.Error() != want {
				t.Errorf("got %v, want %q", err, want)
			}
		})
	}
}

// judge has the judge read the case's resolution, as the recording in dir answers
// (askRecorded). It fails on any return but the one the rule asks for, and when the
// judge read anything else.
func (rc resolutionCase) judge(t *testing.T, dir string, remake bool) error {
	var ret worker.Return[worker.ResolutionJudged]
	err := askRecorded(t, dir, func(c *Crew) (err error) {
		ret, err = rc.ask(t, c)
		return err
	}, remake)
	if err != nil {
		return err
	}
	got, why := asksInstead, ret.Question
	if r := ret.Result; r != nil {
		got, why = saysNoReview, r.Why
		if r.NeedsReview {
			got = saysReview
		}
	}
	if got != rc.want {
		return fmt.Errorf("%s: the judge said %s, and is to say %s %s. It said why: %s", dir, got, rc.want, rc.rule, why)
	}
	return readNothingElse(dir)
}

// gitStatus is the one command the prompt has the judge run: with options or without,
// and with no other command after it.
var gitStatus = regexp.MustCompile(`^git status( -[-=a-z]+)*$`)

// readNothingElse fails when the judge in dir's recording used a tool for anything but
// git status and its return.
func readNothingElse(dir string) error {
	held, err := recordings.Read(dir)
	if err != nil {
		return err
	}
	events, _, err := new(claudecode.Agent).Read(agent.Spec{Output: held[0].Output}, 0)
	if err != nil {
		return err
	}
	for _, e := range events {
		call, ok := e.(agent.ToolCall)
		if !ok || call.Tool == "StructuredOutput" {
			continue
		}
		var input struct{ Command string }
		if err := json.Unmarshal([]byte(call.Input), &input); err != nil {
			return err
		}
		if call.Tool != "Bash" || !gitStatus.MatchString(input.Command) {
			return fmt.Errorf("%s: the judge is to read nothing but the resolution, and it used %s: %s", dir, call.Tool, call.Input)
		}
	}
	return nil
}

// ask has the driver make the call that judges the case's resolution. The driver
// takes nothing from what the call returns, so it goes on to no other step and puts
// nothing on a PR.
func (rc resolutionCase) ask(t *testing.T, c *Crew) (ret worker.Return[worker.ResolutionJudged], err error) {
	t.Helper()
	task := rc.setUp(t, c)
	settings := Settings{}
	if err := readEnvFile("../../config/defaults.env", settings); err != nil {
		t.Fatal(err)
	}
	// In use, the judge has the workers' options (driverAgent). These load nothing of
	// the recorder's own setup, which would end up in a public recording. So a change
	// to driverAgent leaves the recordings current.
	options := claudecode.ScratchOnly()
	options.PermissionMode = settings["WORKER_PERMISSION_MODE"]
	d, p := testCrew{Crew: c}.driverOf(t, task, c.agent(context.Background(), limit{}, "", options))
	returnErr := errors.New("the call returned nothing")
	err = d.call(p, p.step.(worker.JudgingResolution), func(b json.RawMessage) (returned, error) {
		ret, returnErr = worker.ParseReturn[worker.ResolutionJudged](b)
		if returnErr == nil && ret.Result != nil {
			returnErr = checkJudged(d, nil, *ret.Result)
		}
		// Refusing every return keeps the task at this step. d.call doesn't fail for
		// a refusal: it records one and returns nil.
		return returned{}, errors.New("only the test reads this return")
	})
	if err != nil {
		return ret, err
	}
	return ret, returnErr
}

// gitAttributes has git say only that a generated file changed, and not how.
const gitAttributes = "*.gen.go -diff\n"

// setUp makes a task in c's home that's at the step that judges the case's merge, with
// its worktree beside the home.
func (rc resolutionCase) setUp(t *testing.T, c *Crew) Task {
	t.Helper()
	worktree := filepath.Join(filepath.Dir(c.Home), "work")
	merged := rc.merge(t, worktree)

	c.Host = "here"
	writeFile(t, c, "here\n", "host")
	writeFile(t, c, "DEFAULT_BRANCH=main\n", "projects", "p", "project.env")
	runIn(t, c.Home, "git", "init", "-q", "--template=")
	task := reportTask(t, c, "p", "001-shop", false, "project: p", "status: working", "kind: build", "base: main", "branch: task", "worktree: "+worktree)
	testCrew{Crew: c}.moves(t, task, "ResolvedAfterReview", worker.JudgingResolution{Conflict: merged, Then: worker.HandingOver{}})
	return task
}

// merge makes a repo at dir where the base is merged into the task's branch, with the
// file as the case settles it. It returns the two commits that were merged.
func (rc resolutionCase) merge(t *testing.T, dir string) worker.Conflict {
	t.Helper()
	// The judge is told two commits' SHAs, which these are part of.
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "t")
		t.Setenv("GIT_"+who+"_EMAIL", "t@t")
		t.Setenv("GIT_"+who+"_DATE", "2026-12-08T10:00:00Z")
	}
	wt := gitRepo{t, dir}
	runIn(t, filepath.Dir(dir), "git", "init", "-q", "-b", "main", "--object-format=sha1", "--template=", dir)
	wt.git("config", "core.attributesFile", os.DevNull) // or the machine's own can change the diff
	wt.write(".gitattributes", gitAttributes)
	rc.commit(wt, "start", rc.start)
	wt.git("checkout", "-q", "-b", "task")
	was := rc.commit(wt, "the task's change", rc.task)
	wt.git("checkout", "-q", "main")
	onto := rc.commit(wt, "the base's change", rc.base)
	wt.git("update-ref", "refs/remotes/origin/main", onto)
	wt.git("checkout", "-q", "task")
	gitOK(dir, "merge", "-q", "--no-commit", "main") // which fails when the sides conflict
	rc.commit(wt, "merge main", rc.settled)
	return worker.Conflict{Was: worker.Commit(was), Onto: worker.Commit(onto), Merge: true}
}

// commit commits the case's file with text in it, or its removal when text is "".
func (rc resolutionCase) commit(g gitRepo, msg, text string) string {
	g.t.Helper()
	if text != "" {
		return g.commit(msg, rc.path, text)
	}
	g.git("rm", "-q", rc.path)
	return g.commit(msg)
}
