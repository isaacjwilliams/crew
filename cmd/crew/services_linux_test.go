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
func TestTheKernelsClocksSayWhenTheMachineBootedAndHowLongItSlept(t *testing.T) {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		t.Fatal(err)
	}
	up, err := strconv.ParseFloat(strings.Fields(string(b))[0], 64)
	if err != nil {
		t.Fatal(err)
	}
	wantBooted := time.Now().Add(-time.Duration(up * float64(time.Second)))
	booted, slept := lastWoke(), sleptSinceWoke()
	if d := booted.Sub(wantBooted).Abs(); d > time.Second {
		t.Errorf("lastWoke says the machine booted at %v, %v from /proc/uptime's %v", booted, d, wantBooted)
	}
	if slept < 0 || slept > time.Since(booted) {
		t.Errorf("sleptSinceWoke says the machine has slept %v of the %v since it booted", slept, time.Since(booted))
	}
}
