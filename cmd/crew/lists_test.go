package main

import (
	"strings"
	"testing"
)

func TestOrList(t *testing.T) {
	for want, items := range map[string][]string{"": nil, "low": {"low"}, "low or high": {"low", "high"}, "low, medium or high": {"low", "medium", "high"}} {
		if got := orList(items); got != want {
			t.Errorf("orList(%q) = %q, want %q", items, got, want)
		}
		if got, want := andList(items), strings.Replace(want, " or ", " and ", 1); got != want {
			t.Errorf("andList(%q) = %q, want %q", items, got, want)
		}
	}
}
