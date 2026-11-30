package main

import "testing"

// Under a fake, claude is the fake's to answer, and git is still the real one.
func TestToolsLookUpGitForRealUnderAFake(t *testing.T) {
	f := newTestCrew(t, "git")
	if v, ok := f.tools.version("git"); !ok || v == "" {
		t.Errorf("version(git) = %q, %v; want the installed git's version", v, ok)
	}
	if v, ok := f.tools.version("claude"); !ok || v != "2.1.300" {
		t.Errorf("version(claude) = %q, %v; want the fake's 2.1.300", v, ok)
	}
	if err := f.tools.need("curl"); err == nil {
		t.Error("need(curl) found curl, but only git is on PATH")
	}
}
