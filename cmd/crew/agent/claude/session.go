package claude

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// HookOutputCap is the most of a hook's output that Claude Code adds to a
// session's context, in characters. Past it, the session gets a file path and a
// short preview, and isn't told to read the file. The lead's project-memory
// procedure keeps memory.md under 9,000 characters so it fits:
// change that with this.
const HookOutputCap = 10000

// A session's prompt cache lasts an hour after its last request (cacheLife).
// Resuming it after that writes its whole context to the cache again, which
// costs more than a fresh session rebuilding from its task file once the
// context reaches coldContext tokens. Both were measured on workers' rounds in
// November 2026: past that size a fresh worker cost less in 61 of 70 rounds,
// and below it, more.
const (
	cacheLife   = time.Hour
	coldContext = 100_000
)

// Cold says resuming a session idle that long, whose last request sent
// contextTokens, would cost more than starting a fresh one: its cache has
// gone, and its context is big enough that writing it again costs more.
func Cold(idle time.Duration, contextTokens int) bool {
	return idle > cacheLife && contextTokens >= coldContext
}

// Fingerprint is a short hash of what a session loads when it starts: the
// launch flags in args, and files, each by its path and what it holds. Skills
// don't count: a session loads them from crew's home each time it uses one. A
// missing file counts as missing, so a home without it still works.
func Fingerprint(args []string, files ...string) string {
	h := sha256.New()
	// Each part goes in with its length, so no two lists of parts hash alike.
	add := func(s string) { fmt.Fprintf(h, "%d:%s", len(s), s) }
	for _, a := range args {
		add(a)
	}
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil {
			add(f)
			add(string(b))
		} else {
			add(f + " is missing")
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// Cold is Claude Code's cache rule, as the agent interface asks for it. Until
// crew starts sessions through the interface, it calls the function Cold.
func (a *Agent) Cold(idle time.Duration, contextTokens int) bool { return Cold(idle, contextTokens) }

// Fingerprint changes when crew's part of what a call of role loads changes:
// its options, with CountedSettings in place of its settings when it has them,
// the profile they name and each subagent's.
// The model and effort stay out, the role's model included: each call names
// its own, a resumed one too, and crew compares a task's on its own. Until
// crew starts sessions through the interface, it hashes what they load with
// the function Fingerprint, choosing the files itself.
//
// A role with no options fingerprints as a call with no role: Start refuses
// its calls, so nothing resumes on its fingerprint.
func (a *Agent) Fingerprint(role agent.Role) string {
	options := a.config.Roles[role]
	options.Settings = cmp.Or(options.CountedSettings, options.Settings)
	var args, files []string
	if options.Profile != "" {
		args = []string{"--agent", options.Profile}
		files = []string{a.profile(options.Profile)}
	}
	for _, s := range a.config.Subagents {
		files = append(files, a.profile(s))
	}
	return Fingerprint(append(args, options.flags()...), files...)
}

// profile is the file Claude Code loads the agent profile name from.
func (a *Agent) profile(name string) string {
	return filepath.Join(a.config.Profiles, name+".md")
}
