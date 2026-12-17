package worker

import (
	"slices"
	"testing"
)

func TestParseReturnRefusals(t *testing.T) {
	for name, c := range map[string]struct{ ret, refusal string }{
		"a field the result doesn't have": {`{"result":{"findings":[],"why":"x"}}`, `it isn't what the step asks for: json: unknown field "why"`},
		"both":                            {`{"result":{"findings":[]},"question":"Which?"}`, "it holds both a result and a question"},
		"neither":                         {`{}`, "it holds neither a result nor a question"},
		"a blank question":                {`{"question":" "}`, "it holds neither a result nor a question"},
	} {
		if _, err := ParseReturn[Observed]([]byte(c.ret)); err == nil || err.Error() != c.refusal {
			t.Errorf("%s: ParseReturn says %v, want %s", name, err, c.refusal)
		}
	}
}

// Answered nests its commits deepest: in a list, in a list of pieces, behind a
// pointer.
func TestCommitsAreEveryCommitAResultNames(t *testing.T) {
	pieces := SplitPlan{Pieces: []Piece{{Title: "not a commit", Commits: []Commit{"a", "b"}}, {Commits: []Commit{"c"}}}}
	for name, c := range map[string]struct{ got, want []Commit }{
		"behind a pointer":   {Return[Answered]{Result: &Answered{Split: &pieces}}.Commits(), []Commit{"a", "b", "c"}},
		"a nil pointer":      {Return[Answered]{Result: &Answered{}}.Commits(), nil},
		"in several fields":  {Return[Reviewed]{Result: &Reviewed{From: "a", Head: "b", Fork: "c"}}.Commits(), []Commit{"a", "b", "c"}},
		"a question instead": {Return[Reviewed]{Question: "Which?"}.Commits(), nil},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s: the result names %q, want %q", name, c.got, c.want)
		}
	}
}
