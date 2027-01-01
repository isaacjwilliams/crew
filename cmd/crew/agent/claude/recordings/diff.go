package recordings

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// FirstDifference says how what crew sent a call this run (now) differs from what
// its recording holds, for the first call that differs: "" when none does.
// now holds a call for each of recorded's, in the same order.
func FirstDifference(recorded, now []Call) string {
	for i := range recorded {
		if d := differs(i+1, recorded[i].Sent, now[i].Sent); d != "" {
			return d
		}
	}
	return ""
}

// ids are what differs on every run in a stdin line: a message's uuid and an
// interrupt's request_id.
var ids = regexp.MustCompile(`"(uuid|request_id)":"([0-9a-f-]{36})"`)

// IDOf is the id a stdin line carries, or nil when it has none.
func IDOf(line []byte) []byte {
	if m := ids.FindSubmatch(line); m != nil {
		return m[2]
	}
	return nil
}

// differs says how what crew sent call n differs from what it sent the
// recorded one: a block each for its command line, its messages and the files
// it was given to load, for each that differs, and "" when none does. It sets
// aside only what differs on every run: the session ID, the scratch directory
// and the stdin lines' ids. (The group name never reaches claude's command
// line.)
func differs(n int, recorded, now Sent) string {
	args := func(r Sent) []string {
		var out []string
		for _, a := range r.Args {
			a = strings.ReplaceAll(a, r.Session, "<session>")
			out = append(out, strings.ReplaceAll(a, r.Scratch, "<scratch>"))
		}
		return out
	}
	messages := func(r Sent) []string {
		lines := strings.SplitAfter(ids.ReplaceAllString(string(r.Stdin), `"$1":"<id>"`), "\n")
		return slices.DeleteFunc(lines, func(l string) bool { return l == "" })
	}
	var blocks []string
	if d := listDiffers(args(recorded), args(now), "dropped"); d != "" {
		blocks = append(blocks, fmt.Sprintf("crew's command line for call %d differs from the recording%s", n, d))
	}
	if d := listDiffers(messages(recorded), messages(now), "not sent"); d != "" {
		blocks = append(blocks, fmt.Sprintf("crew's messages to claude in call %d differ from the recording%s", n, d))
	}
	if d := listDiffers(fileLines(recorded.Files), fileLines(now.Files), "gone"); d != "" {
		blocks = append(blocks, fmt.Sprintf("the files crew gave claude to load in call %d differ from the recording%s", n, d))
	}
	return strings.Join(blocks, "\n")
}

// fileLines are each line of files, sorted by path, each led by its file's
// path.
func fileLines(files map[string]string) []string {
	var lines []string
	for _, path := range slices.Sorted(maps.Keys(files)) {
		for line := range strings.Lines(files[path]) {
			lines = append(lines, path+": "+strings.TrimSuffix(line, "\n"))
		}
	}
	return lines
}

// listDiffers lists, a line each and indented, what was added to a list of
// strings since it was recorded, what was dropped (as gone says), and what
// changed. It is "" when they're the same.
func listDiffers(recorded, now []string, gone string) string {
	var b strings.Builder
	for _, e := range edits(recorded, now) {
		changes := min(len(e.recorded), len(e.now))
		for i := range changes {
			was, is := where(e.recorded[i], e.now[i])
			fmt.Fprintf(&b, "\n  changed%s:\n    recorded: %s\n         now: %s", after(now, e.at+i), was, is)
		}
		if dropped := e.recorded[changes:]; len(dropped) > 0 {
			fmt.Fprintf(&b, "\n  %s: %s", gone, quoted(dropped))
		}
		if added := e.now[changes:]; len(added) > 0 {
			fmt.Fprintf(&b, "\n  added: %s", quoted(added))
		}
	}
	return b.String()
}

// An edit is what changed in one place of a list: the items recorded held
// there, and the items it holds now, which start at index at.
type edit struct {
	at            int
	recorded, now []string
}

// edits are the places where now differs from recorded, keeping the longest
// run of items the two share.
func edits(recorded, now []string) []edit {
	// shared[i][j] is the length of the longest common subsequence of
	// recorded[i:] and now[j:].
	shared := make([][]int, len(recorded)+1)
	for i := range shared {
		shared[i] = make([]int, len(now)+1)
	}
	for i := len(recorded) - 1; i >= 0; i-- {
		for j := len(now) - 1; j >= 0; j-- {
			if recorded[i] == now[j] {
				shared[i][j] = shared[i+1][j+1] + 1
			} else {
				shared[i][j] = max(shared[i+1][j], shared[i][j+1])
			}
		}
	}
	var out []edit
	var current *edit
	for i, j := 0, 0; i < len(recorded) || j < len(now); {
		switch {
		case i < len(recorded) && j < len(now) && recorded[i] == now[j]:
			current = nil
			i, j = i+1, j+1
			continue
		case current == nil:
			out = append(out, edit{at: j})
			current = &out[len(out)-1]
		}
		if j < len(now) && (i == len(recorded) || shared[i][j+1] >= shared[i+1][j]) {
			current.now = append(current.now, now[j])
			j++
		} else {
			current.recorded = append(current.recorded, recorded[i])
			i++
		}
	}
	return out
}

// after names the flag a changed argument is the value of, as " --flag", or
// "" when it's no value.
func after(now []string, i int) string {
	if i > 0 && strings.HasPrefix(now[i-1], "-") && !strings.HasPrefix(now[i], "-") {
		return " " + now[i-1]
	}
	return ""
}

// shown is how much of a value a change shows beside the first and last
// characters that differ, and where is how it shows the difference between
// two values: both quoted, and for a long value only what differs, with some
// of what's around it.
const shown = 20

func where(recorded, now string) (string, string) {
	if len(recorded) <= 4*shown && len(now) <= 4*shown {
		return strconv.Quote(recorded), strconv.Quote(now)
	}
	start := 0
	for start < min(len(recorded), len(now)) && recorded[start] == now[start] {
		start++
	}
	end := 0
	for end < min(len(recorded), len(now))-start && recorded[len(recorded)-1-end] == now[len(now)-1-end] {
		end++
	}
	around := func(s string) string {
		from, to := max(0, start-shown), min(len(s), len(s)-end+shown)
		part := s[from:to]
		if from > 0 {
			part = "…" + part
		}
		if to < len(s) {
			part += "…"
		}
		return strconv.Quote(part)
	}
	return around(recorded), around(now)
}

// quoted is items, quoted when they aren't plain words and numbers, on a line.
func quoted(items []string) string {
	var out []string
	for _, s := range items {
		if plain.MatchString(s) {
			out = append(out, s)
		} else {
			out = append(out, strconv.Quote(s))
		}
	}
	return strings.Join(out, " ")
}

var plain = regexp.MustCompile(`^[\w./:=@%+,-]+$`)
