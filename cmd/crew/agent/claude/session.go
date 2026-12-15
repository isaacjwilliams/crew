package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"time"
)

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

// Fingerprint is a short hash of what a session loads when it starts: args,
// its launch flags, and files, each by its path and what it holds. Skills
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
