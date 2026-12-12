package main

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The kernel's own count of the time since boot, asleep included, is
// /proc/uptime's first number.
func TestAsleepSinceBoot(t *testing.T) {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		t.Fatal(err)
	}
	up, err := strconv.ParseFloat(strings.Fields(string(b))[0], 64)
	if err != nil {
		t.Fatal(err)
	}
	wantBooted := time.Now().Add(-time.Duration(up * float64(time.Second)))
	booted, asleep := asleepSinceBoot()
	if d := booted.Sub(wantBooted).Abs(); d > time.Second {
		t.Errorf("asleepSinceBoot says the machine booted at %v, %v from /proc/uptime's %v", booted, d, wantBooted)
	}
	if asleep < 0 || asleep > time.Since(booted) {
		t.Errorf("asleepSinceBoot says the machine has slept %v of the %v since it booted", asleep, time.Since(booted))
	}
}
