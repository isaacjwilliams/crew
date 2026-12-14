package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// readUnit reads a systemd unit's Key=value lines, and its Environment= ones as
// Environment.NAME.
func readUnit(t *testing.T, path string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	unit := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(l, "=")
		if !ok || strings.HasPrefix(l, "#") {
			continue
		}
		if k == "Environment" {
			k, v, _ = strings.Cut(v, "=")
			k = "Environment." + k
		}
		unit[k] = v
	}
	return unit
}

// Each launchd job is its systemd unit's twin: the same command, the unit's PATH
// within its own, the same Nice, and the children left running where the unit
// leaves them. It also starts off, names the home, and logs to the home's logs/.
func TestPlistsAgreeWithUnits(t *testing.T) {
	plists, _ := filepath.Glob("../../launchd/*.plist")
	units, _ := filepath.Glob("../../systemd/*.service")
	if len(plists) == 0 || len(plists) != len(units) {
		t.Fatalf("%d plists for %d services", len(plists), len(units))
	}
	for _, f := range plists {
		label := strings.TrimSuffix(filepath.Base(f), ".plist")
		b, _ := os.ReadFile(f)
		job, err := readPlist(b)
		if err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		unit := readUnit(t, "../../systemd/"+label+".service")
		env, _ := job["EnvironmentVariables"].(map[string]any)
		var command []any
		for _, a := range strings.Fields(unit["ExecStart"]) {
			command = append(command, a)
		}
		log := "%h/crew/logs/" + label + ".log"
		var nice any // the unit's Nice, if it has one
		if n, err := strconv.Atoi(unit["Nice"]); err == nil {
			nice = n
		}
		for what, ok := range map[string]bool{
			"Label is the file's name": job["Label"] == label,
			"Disabled":                 job["Disabled"] == true,
			"the unit's command":       reflect.DeepEqual(job["ProgramArguments"], command),
			"CREW_HOME":                env["CREW_HOME"] == "%h/crew",
			"the unit's Nice":          job["Nice"] == nice,
			"AbandonProcessGroup as KillMode=process": (job["AbandonProcessGroup"] == true) == (unit["KillMode"] == "process"),
			"logs in the home's logs/":                job["StandardOutPath"] == log && job["StandardErrorPath"] == log,
		} {
			if !ok {
				t.Errorf("%s: not %s", f, what)
			}
		}
		path, _ := env["PATH"].(string)
		for _, dir := range strings.Split(unit["Environment.PATH"], ":") {
			if !strings.Contains(":"+path+":", ":"+dir+":") {
				t.Errorf("%s: PATH lacks %s, which the unit has", f, dir)
			}
		}
	}
}

// launchd expands nothing, so every %h goes, and a home with a character XML
// escapes still makes a plist.
func TestRenderPlist(t *testing.T) {
	plists, _ := filepath.Glob("../../launchd/*.plist")
	for _, f := range plists {
		out := renderPlist(f, "/Users/a&b/crew home", "/Users/a&b")
		if strings.Contains(string(out), "%h") {
			t.Errorf("%s: %%h left after rendering", f)
		}
		job, err := readPlist(out)
		if err != nil {
			t.Errorf("%s rendered: %v", f, err)
			continue
		}
		env, _ := job["EnvironmentVariables"].(map[string]any)
		args, _ := job["ProgramArguments"].([]any)
		if len(args) == 0 || args[0] != "/Users/a&b/crew home/bin/crew" || env["CREW_HOME"] != "/Users/a&b/crew home" ||
			!strings.HasPrefix(env["PATH"].(string), "/Users/a&b/crew home/bin:/Users/a&b/.local/bin:") {
			t.Errorf("%s rendered: %v, %v", f, args, env)
		}
	}
}

func TestRenderUnit(t *testing.T) {
	out := string(renderUnit("../../systemd/crew-tick.service", "/srv/crew"))
	for _, want := range []string{"\nExecStart=/srv/crew/bin/crew tick\n", "\nEnvironment=CREW_HOME=/srv/crew\n", "Environment=PATH=/srv/crew/bin:%h/.local/bin:"} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered unit lacks %q:\n%s", want, out)
		}
	}
}

func TestReadPlist(t *testing.T) {
	got, err := readPlist([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<!-- a comment -->
<dict>
	<key>Label</key><string>a &amp; b</string>
	<key>On</key><true/>
	<key>Off</key><false/>
	<key>Every</key><integer> 180 </integer>
	<key>Args</key><array><string>x</string><dict/></array>
</dict>
</plist>`))
	want := map[string]any{"Label": "a & b", "On": true, "Off": false, "Every": 180, "Args": []any{"x", map[string]any{}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("readPlist = %v, %v; want %v", got, err, want)
	}
	for _, bad := range []string{
		`<plist><dict><key>A</key><string>x</string></dict>`,             // unclosed
		`<plist><dict><key>A</key></dict></plist>`,                       // a key without a value
		`<plist><dict><string>x</string></dict></plist>`,                 // a value without a key
		`<plist><dict><key>A</key><date>2026</date></dict></plist>`,      // a value crew doesn't read
		`<plist><array/></plist>`,                                        // not a dict
		`<plist><dict/><dict/></plist>`,                                  // two values
		`<plist><!-- a -- b --><dict/></plist>`,                          // -- in a comment
		`<plist><dict><key>N</key><integer>ten</integer></dict></plist>`, // not a number
		`<dict/>`, // no <plist>
	} {
		if _, err := readPlist([]byte(bad)); err == nil {
			t.Errorf("readPlist(%s) succeeded", bad)
		}
	}
}

// timerReport is what systemd said of crew-tick.timer when it was asked, at.
type timerReport struct {
	at         time.Time
	listTimers []byte
}

// tickTimerReports are what this machine's systemd said of crew-tick.timer
// around one of its runs, once a second (testdata/crew-tick-timer.txt).
func tickTimerReports(t *testing.T) []timerReport {
	t.Helper()
	b, err := os.ReadFile("testdata/crew-tick-timer.txt")
	if err != nil {
		t.Fatal(err)
	}
	var reports []timerReport
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.HasPrefix(l, "#") {
			continue
		}
		at, out, _ := strings.Cut(l, " ")
		seconds, nanos, _ := strings.Cut(at, ".")
		s, err := strconv.ParseInt(seconds, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		n, err := strconv.ParseInt(nanos, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		reports = append(reports, timerReport{time.Unix(s, n), []byte(out)})
	}
	return reports
}

// The live view counts down to the time systemd gives for the tick's next run,
// and by default systemd may start it up to a minute after that.
func TestTickTimerRunsOnTime(t *testing.T) {
	if got := readUnit(t, "../../systemd/crew-tick.timer")["AccuracySec"]; got != "1s" {
		t.Errorf("crew-tick.timer's AccuracySec is %q, want 1s", got)
	}
}

func TestNextTickOfReadsWhatSystemdSaid(t *testing.T) {
	reports := tickTimerReports(t)
	waiting, running, after := reports[0], reports[5], reports[12]
	cases := []struct {
		name       string
		listTimers []byte
		want       time.Time
	}{
		{"before its run", waiting.listTimers, time.UnixMicro(1796244478892578)},
		{"while its service runs", running.listTimers, time.Time{}},
		{"once its service has run", after.listTimers, time.UnixMicro(1796244659655468)},
		{"not listed", []byte("[]\n"), time.Time{}},
		{"only another timer listed", []byte(`[{"next":1796244478892578,"unit":"crew-gardener.timer"}]`), time.Time{}},
	}
	for _, tc := range cases {
		got, err := nextTickOf(tc.listTimers)
		if err != nil || !got.Equal(tc.want) {
			t.Errorf("%s: nextTickOf gives %v, %v; want %v", tc.name, got, err, tc.want)
		}
	}
	if _, err := nextTickOf([]byte("NEXT LEFT LAST PASSED UNIT ACTIVATES\n")); err == nil ||
		!strings.HasPrefix(err.Error(), "systemctl list-timers: ") {
		t.Errorf("on a table where JSON should be, nextTickOf's error is %v, want one naming systemctl list-timers", err)
	}
}

// What systemctl show says of the tick's service after its run failed, as
// systemd 262 says it, gives how the run ended and the ID its journal lines
// carry. Once a run succeeded, or none ran, the service isn't failed.
func TestTickRunOfReadsHowTheLastRunEnded(t *testing.T) {
	cases := []struct {
		name, show string
		want       tickRun
		ended      string
	}{
		{"exited with a status", "ActiveState=failed\nInvocationID=85c2d8ac8bcb4d1cb3688d3ecacaf3df\nResult=exit-code\nExecMainStatus=1\n",
			tickRun{failed: true, invocation: "85c2d8ac8bcb4d1cb3688d3ecacaf3df", exited: true}, "exit status 1"},
		{"killed", "ActiveState=failed\nInvocationID=1ab3ed2040e24291ad0c69f7f1abfcaa\nResult=signal\nExecMainStatus=9\n",
			tickRun{failed: true, invocation: "1ab3ed2040e24291ad0c69f7f1abfcaa"}, "signal: killed"},
		{"dumped core", "ActiveState=failed\nInvocationID=1ab3ed2040e24291ad0c69f7f1abfcaa\nResult=core-dump\nExecMainStatus=11\n",
			tickRun{failed: true, invocation: "1ab3ed2040e24291ad0c69f7f1abfcaa"}, "signal: segmentation fault"},
		{"timed out", "ActiveState=failed\nInvocationID=1ab3ed2040e24291ad0c69f7f1abfcaa\nResult=timeout\nExecMainStatus=15\n",
			tickRun{failed: true, invocation: "1ab3ed2040e24291ad0c69f7f1abfcaa"}, "systemd stopped it at its time limit"},
		{"succeeded", "ActiveState=inactive\nInvocationID=\nResult=success\nExecMainStatus=0\n",
			tickRun{}, "success"},
	}
	for _, tc := range cases {
		got := tickRunOf(unitProperties(tc.show))
		if got.failed != tc.want.failed || got.invocation != tc.want.invocation || got.exited != tc.want.exited || got.ended.Error() != tc.ended {
			t.Errorf("%s: tickRunOf gives %+v, want %+v ending %q", tc.name, got, tc.want, tc.ended)
		}
	}
}

// When systemctl show leaves out one of the tick's units, as it would if a unit
// went missing between its lines, crew says so rather than judge the tick on
// half of what it needs.
func TestTickServiceOfNeedsBothUnits(t *testing.T) {
	_, _, err := tickServiceOf([]byte("Id=crew-tick.service\nActiveState=inactive\nResult=success\n"))
	if want := "systemctl show said nothing of crew-tick.service or crew-tick.timer"; err == nil || err.Error() != want {
		t.Errorf("tickServiceOf = %v, want %q", err, want)
	}
}

// tickHealthOf is what crew status says of the tick, given what the service
// manager says of it: the line plain status prints, and the live view's bar.
func tickHealthOf(t *testing.T, c *Crew, s tickService) (plain, bar string) {
	t.Helper()
	r := buildReport(c, []string{"p"}, othersWaiting, false, statusReads{tick: &tickRead{service: s}})
	for _, line := range strings.Split(plainText(r), "\n") {
		if strings.HasPrefix(line, "tick ") {
			plain = line
		}
	}
	m := newLiveStatus(tickFeed(r, func() (tickService, error) { return s, nil }))
	settle(m, m.Init())
	return plain, m.tickWords()
}

// What crew status says on a Mac of the tick's job, for each thing launchctl
// list says of it. launchd knows less than systemd: how the last run ended, by
// its status, but not when, nor why in the tick's own words. It says the tick's
// stopped when this machine runs the crew but launchd hasn't loaded the job,
// and failing when its last run did. Otherwise it's quiet, as on Linux.
func TestStatusSaysWhenTheTickJobIsStoppedOrFailing(t *testing.T) {
	others := "PID\tStatus\tLabel\n-\t0\tcrew-gardener\n"
	cases := []struct {
		name, list string
		setUp      func(t *testing.T, c *Crew)
		plain, bar string
	}{
		{"runs succeeding", others + "-\t0\tcrew-tick\n", nil, "", "tick on"},
		{"a run under way", others + "4312\t0\tcrew-tick\n", nil, "", "tick running"},
		{"a run under way, after one that failed", others + "4312\t1\tcrew-tick\n", nil, "", "tick running"},
		{"the last run failed with an exit status", others + "-\t1\tcrew-tick\n", nil,
			"tick failing: its last run failed: exit status 1", "tick failing"},
		{"ended by a signal", others + "-\t-9\tcrew-tick\n", nil,
			"tick failing: its last run failed: signal: killed", "tick failing"},
		{"the lease here, the job not loaded", others, nil,
			"tick stopped: launchd hasn't loaded crew-tick (crew host up turns it on)", "tick stopped"},
		{"off on purpose, the lease elsewhere", others, func(t *testing.T, c *Crew) {
			writeFile(t, c, "laptop\n", "host")
		}, "", "tick disabled"},
		{"every project paused, after a failed run", others + "-\t1\tcrew-tick\n", func(t *testing.T, c *Crew) {
			for _, p := range []string{"p", "q"} {
				writeFile(t, c, "by: crew pause\n", "projects", p, "paused")
			}
		}, "tick failing: its last run failed: exit status 1", "tick failing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := statusLedger(t)
			if tc.setUp != nil {
				tc.setUp(t, c)
			}
			plain, bar := tickHealthOf(t, c, tickServiceOfLaunchd([]byte(tc.list)))
			t.Logf("plain status: %q\nthe bar: %q", plain, bar)
			if plain != tc.plain || bar != tc.bar {
				t.Errorf("plain status says %q and the bar %q, want %q and %q", plain, bar, tc.plain, tc.bar)
			}
		})
	}
}
