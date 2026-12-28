package worker

import (
	"reflect"
	"slices"
	"testing"
)

func TestParseReturnReadsAResultOrAQuestion(t *testing.T) {
	for name, c := range map[string]struct {
		ret  string
		want Return[Observed]
	}{
		"a result":   {`{"result":{"findings":["a typo"]}}`, Return[Observed]{Result: &Observed{Findings: []string{"a typo"}}}},
		"a question": {`{"question":"Which tier?"}`, Return[Observed]{Question: "Which tier?"}},
	} {
		if got, err := ParseReturn[Observed]([]byte(c.ret)); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: ParseReturn = %+v, %v; want %+v", name, got, err, c.want)
		}
	}
}

// A refused return is still read as far as it goes.
func TestParseReturnRefusals(t *testing.T) {
	typo := &Observed{Findings: []string{"a typo"}}
	for name, c := range map[string]struct {
		ret, refusal string
		read         Return[Observed]
	}{
		"a field the result doesn't have": {`{"result":{"why":"x","findings":["a typo"]}}`, `it isn't what the step asks for: json: unknown field "why"`, Return[Observed]{Result: typo}},
		"both":                            {`{"result":{"findings":["a typo"]},"question":"Which?"}`, "it holds both a result and a question", Return[Observed]{Result: typo, Question: "Which?"}},
		"neither":                         {`{}`, "it holds neither a result nor a question", Return[Observed]{}},
		"a blank question":                {`{"question":" "}`, "it holds neither a result nor a question", Return[Observed]{Question: " "}},
	} {
		got, err := ParseReturn[Observed]([]byte(c.ret))
		if err == nil || err.Error() != c.refusal {
			t.Errorf("%s: ParseReturn says %v, want %s", name, err, c.refusal)
		}
		if !reflect.DeepEqual(got, c.read) {
			t.Errorf("%s: ParseReturn read %+v, want %+v", name, got, c.read)
		}
	}
}

// Every result type that names a commit, with each field it names one in.
func TestCommitsAreEveryCommitAResultNames(t *testing.T) {
	pieces := &SplitPlan{Pieces: []Piece{{Title: "Types", Commits: []Commit{"a", "b"}, BuildsOn: ""}, {Title: "Docs", Commits: []Commit{"c"}, BuildsOn: "Types"}}}
	for name, c := range map[string]struct{ got, want []Commit }{
		"Implemented's head":             {Return[Implemented]{Result: &Implemented{Head: "a", Summary: "b"}}.Commits(), []Commit{"a"}},
		"Implemented's pin and proof":    {Return[Implemented]{Result: &Implemented{Head: "a", Pinned: &Pinned{Commit: "b"}, Proven: &Proven{Test: "c", Fix: "d"}}}.Commits(), []Commit{"a", "b", "c", "d"}},
		"Fixed's head":                   {Return[Fixed]{Result: &Fixed{Head: "a", Summary: "b"}}.Commits(), []Commit{"a"}},
		"Resolved's head":                {Return[Resolved]{Result: &Resolved{Head: "a"}}.Commits(), []Commit{"a"}},
		"each evidence's commit":         {Return[Gathered]{Result: &Gathered{Evidence: []Evidence{{Commit: "a", Shows: "b"}, {Commit: "c"}}}}.Commits(), []Commit{"a", "c"}},
		"Reviewed's from, head and fork": {Return[Reviewed]{Result: &Reviewed{From: "a", Head: "b", Fork: "c", Reviewers: []string{"claude"}}}.Commits(), []Commit{"a", "b", "c"}},
		"each piece's commits":           {Return[SplitPlan]{Result: pieces}.Commits(), []Commit{"a", "b", "c"}},
		"each outcome's commits":         {Return[ReviewAddressed]{Result: &ReviewAddressed{Outcomes: []Outcome{{Handling: Handling{Commits: []Commit{"a", "b"}}}, {Handling: Handling{Commits: []Commit{"c"}}}}}}.Commits(), []Commit{"a", "b", "c"}},
		"each other commit":              {Return[ReviewAddressed]{Result: &ReviewAddressed{OtherCommits: []OtherCommit{{Commit: "a", Why: "b"}, {Commit: "c"}}}}.Commits(), []Commit{"a", "c"}},
		"an answer's split's":            {Return[Answered]{Result: &Answered{Split: &ProposedSplit{SplitPlan: *pieces}}}.Commits(), []Commit{"a", "b", "c"}},
		"each reply's commits":           {Return[Answered]{Result: &Answered{Replies: []Reply{{Commits: []Commit{"a", "b"}}, {Commits: []Commit{"c"}}}}}.Commits(), []Commit{"a", "b", "c"}},
		"an answer with no split":        {Return[Answered]{Result: &Answered{Replies: []Reply{{Comment: "a", Text: "b"}}}}.Commits(), nil},
		"a question":                     {Return[Implemented]{Question: "Which?"}.Commits(), nil},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s: the result names %q, want %q", name, c.got, c.want)
		}
	}
}

// Only a message with every field is a report.
func TestParseCodexReportTakesOnlyAWholeReport(t *testing.T) {
	const finding = `{"title":"T","severity":"nitpick","pre_existing":true,"repeats":"1.2","place":"a.go:1","text":"must fix: \"W\""}`
	none := Report{Findings: []ReportedFinding{}}
	for message, want := range map[string]CodexReport{
		`{"findings":[` + finding + `],"could_not_review":""}`: {Report: Report{Findings: []ReportedFinding{
			{Title: "T", Severity: "nitpick", PreExisting: true, Repeats: "1.2", Place: "a.go:1", Text: `must fix: "W"`},
		}}},
		`{"findings":[],"could_not_review":""}`:                      {Report: none},
		`{"findings":[],"could_not_review":"The commits are gone."}`: {Report: none, CouldNotReview: "The commits are gone."},
	} {
		if got, err := ParseCodexReport([]byte(message)); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("ParseCodexReport reads %s as %+v, %v, want %+v", message, got, err, want)
		}
	}
	for name, message := range map[string]string{
		"empty":                    ``,
		"words":                    `No findings.`,
		"cut off":                  `{"findings":[` + finding,
		"no fields":                `{}`,
		"null":                     `null`,
		"no findings field":        `{"could_not_review":""}`,
		"null findings":            `{"findings":null,"could_not_review":""}`,
		"a null finding":           `{"findings":[null],"could_not_review":""}`,
		"no could_not_review":      `{"findings":[]}`,
		"a finding without fields": `{"findings":[{"title":"T","severity":"nitpick"}],"could_not_review":""}`,
		"a field of its own":       `{"findings":[],"could_not_review":"","verdict":"fine"}`,
		"words after it":           `{"findings":[],"could_not_review":""} Nothing else.`,
	} {
		if got, err := ParseCodexReport([]byte(message)); err == nil {
			t.Errorf("%s: ParseCodexReport takes %q as %+v", name, message, got)
		}
	}
}
