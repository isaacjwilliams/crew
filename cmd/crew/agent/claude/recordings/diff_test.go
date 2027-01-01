package recordings

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// What differs sets aside hides no other change to the command line: a change
// to any argument, the session's and the scratch directory's included, is
// seen.
func TestDiffersSeesAChangeToAnyArgument(t *testing.T) {
	for dir, recorded := range Every(t, claudeRecordings) {
		for i, r := range recorded {
			for j := range r.Args {
				changed := r.Sent
				changed.Args = slices.Clone(r.Args)
				changed.Args[j] += "x"
				if differs(i+1, r.Sent, changed) == "" {
					t.Errorf("%s call %d: a change to argument %d (%q) went unseen", dir, i+1, j, r.Args[j])
				}
			}
		}
	}
}

// What differs sets aside hides no other change to stdin: a change to any of
// its lines is seen, and so is a dropped final newline.
func TestDiffersSeesAChangeToAnyStdinLine(t *testing.T) {
	for dir, recorded := range Every(t, claudeRecordings) {
		for i, r := range recorded {
			unended := r.Sent
			unended.Stdin = bytes.TrimSuffix(r.Stdin, []byte("\n"))
			if differs(i+1, r.Sent, unended) == "" {
				t.Errorf("%s call %d: a dropped final newline went unseen", dir, i+1)
			}
			lines := bytes.SplitAfter(r.Stdin, []byte("\n"))
			for j := range lines {
				changed := r.Sent
				changed.Stdin = slices.Concat(slices.Concat(lines[:j]...), []byte(" "), slices.Concat(lines[j:]...))
				if differs(i+1, r.Sent, changed) == "" {
					t.Errorf("%s call %d: a change to stdin line %d went unseen", dir, i+1, j+1)
				}
			}
		}
	}
}

// differs quotes each difference in what crew sends a call, and only that,
// where a long value shows only where it changed.
func TestDiffersShowsEachDifferenceAndNothingElse(t *testing.T) {
	sentWith := func(args []string, stdin ...string) Sent {
		return Sent{Session: "0000-session", Scratch: "/scratch-dir", Args: args, Stdin: []byte(strings.Join(stdin, ""))}
	}
	schema := `{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"string"},"c":{"type":"string"}}}`
	longer := strings.Replace(schema, `"c":{"type":"string"}`, `"c":{"type":"string"},"d":{"type":"integer"}`, 1)
	retyped := strings.Replace(schema, `"object"`, `"array"`, 1)
	line := func(content, uuid string) string {
		return `{"type":"user","message":{"role":"user","content":"` + content + `"}` + uuid + "}\n"
	}
	id := `,"uuid":"c3b0a0ad-9d4c-4b4e-8f6c-0d1a3f2b1e11"`
	base := sentWith([]string{"-p", "--model", "haiku", "--session-id", "0000-session", "--json-schema", schema, "--setting-sources", "project"}, line("p", ""), line("more", id))
	base.Files = map[string]string{".claude/agents/implementer.md": "---\nname: implementer\n---\n\nRemember PELICAN.\n"}
	with := func(change func(*Sent)) Sent {
		now := base
		now.Args = slices.Clone(base.Args)
		change(&now)
		return now
	}
	for _, tc := range []struct {
		name string
		now  Sent
		want string
	}{
		{"nothing", base, ""},
		{"a flag added", with(func(s *Sent) { s.Args = append(s.Args, "--debug") }),
			"crew's command line for call 2 differs from the recording\n  added: --debug"},
		{"a flag dropped", with(func(s *Sent) { s.Args = slices.Delete(s.Args, 7, 9) }),
			"crew's command line for call 2 differs from the recording\n  dropped: --setting-sources project"},
		{"a field added to the schema", with(func(s *Sent) { s.Args[6] = longer }),
			"crew's command line for call 2 differs from the recording\n  changed --json-schema:\n" +
				`    recorded: "…c\":{\"type\":\"string\"}}}"` + "\n" +
				`         now: "…c\":{\"type\":\"string\"},\"d\":{\"type\":\"integer\"}}}"`},
		{"the schema's type changed", with(func(s *Sent) { s.Args[6] = retyped }),
			"crew's command line for call 2 differs from the recording\n  changed --json-schema:\n" +
				`    recorded: "{\"type\":\"object\",\"properties\":{\"a\":…"` + "\n" +
				`         now: "{\"type\":\"array\",\"properties\":{\"a\":…"`},
		{"a changed prompt", with(func(s *Sent) { s.Stdin = []byte(line("q", "") + line("more", id)) }),
			"crew's messages to claude in call 2 differ from the recording\n  changed:\n" +
				`    recorded: "{\"type\":\"user\",\"message\":{\"role\":\"user\",\"content\":\"p\"}}\n"` + "\n" +
				`         now: "{\"type\":\"user\",\"message\":{\"role\":\"user\",\"content\":\"q\"}}\n"`},
		{"a message never sent", with(func(s *Sent) { s.Stdin = []byte(line("p", "")) }),
			"crew's messages to claude in call 2 differ from the recording\n  not sent: " + strconv.Quote(line("more", `,"uuid":"<id>"`))},
		{"a changed file", with(func(s *Sent) {
			s.Files = map[string]string{".claude/agents/implementer.md": "---\nname: implementer\n---\n\nRemember OTTER.\n"}
		}),
			"the files crew gave claude to load in call 2 differ from the recording\n  changed:\n" +
				`    recorded: ".claude/agents/implementer.md: Remember PELICAN."` + "\n" +
				`         now: ".claude/agents/implementer.md: Remember OTTER."`},
		{"a file not given", with(func(s *Sent) { s.Files = nil }),
			"the files crew gave claude to load in call 2 differ from the recording\n  gone: " +
				`".claude/agents/implementer.md: ---" ".claude/agents/implementer.md: name: implementer" ".claude/agents/implementer.md: ---" ".claude/agents/implementer.md: " ".claude/agents/implementer.md: Remember PELICAN."`},
	} {
		if got := differs(2, base, tc.now); got != tc.want {
			t.Errorf("%s:\ngot:\n%s\nwant:\n%s", tc.name, got, tc.want)
		}
	}
}
