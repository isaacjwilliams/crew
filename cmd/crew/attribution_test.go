package main

import (
	"os"
	"strings"
	"testing"
)

func TestAttributedEndsTextWithTheLineOnce(t *testing.T) {
	want := "Done.\n\n" + attribution + "\n"
	for _, text := range []string{"Done.", "Done.\n\n", want, "Done.\r\n\r\n" + attribution + "\r\n"} {
		if got := attributed(text); got != want {
			t.Errorf("attributed(%q) = %q, want %q", text, got, want)
		}
	}
}

// The line's image is a file of this repo, served from its default branch.
func TestAttributionLogoIsInTheRepo(t *testing.T) {
	path, ok := strings.CutPrefix(logoURL, "https://raw.githubusercontent.com/isaacjwilliams/crew/main/")
	if !ok {
		t.Fatalf("logoURL %q isn't on the public repo's main branch", logoURL)
	}
	if _, err := os.Stat("../../" + path); err != nil {
		t.Error(err)
	}
}
