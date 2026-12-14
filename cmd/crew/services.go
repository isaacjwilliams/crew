package main

// What both systems' services share, so it's tested on Linux: how crew install
// renders a unit or a plist for a home, reading a plist, and what systemd and
// launchd say of the service that runs crew tick.

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// tickService is what this machine's service manager says of the service that
// runs crew tick on a schedule (readTickService). crew host up turns it on, and
// crew host down off.
type tickService struct {
	// off says how it's off, so it won't run the tick, or is "" when it's on.
	off string
	// uninstalled: it's off because its units aren't installed, as crew
	// install --no-services leaves them, so it's off on purpose.
	uninstalled bool
	// next is when it starts the tick next, or zero when the system doesn't
	// say: launchd never does, nor systemd while a run is under way.
	next time.Time
	// ticking: a run it started is under way.
	ticking bool
	// failed is why its last run failed, or nil when it succeeded or none has
	// ended yet. ended is when that run ended, or zero when the system doesn't
	// say: launchd never does.
	failed error
	ended  time.Time
}

// health is what crew status says of the tick's service on the machine that
// runs the crew: nothing while it's on and its runs succeed, while a run is
// under way, or while its units aren't installed; else that it's stopped or
// failing, and how its last run ended. Its live words are the live view's bar's.
func (s tickService) health() wording {
	last := s.lastRun()
	switch {
	case s.uninstalled:
		return wording{}
	case s.off != "":
		text := "tick stopped: " + s.off + " (crew host up turns it on)"
		if last != "" {
			text += "; " + last
		}
		return wording{text, "tick stopped"}
	case s.failed != nil && !s.ticking:
		return wording{"tick failing: " + last, "tick failing"}
	}
	return wording{}
}

// lastRun is how the last run ended, and how long ago when the system says.
func (s tickService) lastRun() string {
	when := ""
	if !s.ended.IsZero() {
		when = " " + ago(time.Since(s.ended))
	}
	switch {
	case s.failed != nil:
		return "its last run failed" + when + ": " + s.failed.Error()
	case when != "":
		return "its last run ended" + when
	}
	return ""
}

// The units systemd runs crew tick with: the timer starts the service.
const (
	tickServiceUnit = "crew-tick.service"
	tickTimerUnit   = "crew-tick.timer"
)

// tickRunProperties are the service's properties systemctl show gives for how
// its last run went (tickRunOf).
const tickRunProperties = "ActiveState,Result,ExecMainStatus,InvocationID"

// tickShow is what readTickService asks systemctl show of the tick's units:
// each unit's Id, then whether the timer is installed and on, and how the service's last run
// went and when it ended (tickServiceOf). systemctl takes one list of
// properties for both units, so each gives them all, and tickServiceOf reads
// from each only what it needs.
var tickShow = []string{"show", tickServiceUnit, tickTimerUnit, "--timestamp=utc",
	"-p", "Id,LoadState,ExecMainExitTimestamp," + tickRunProperties}

// systemdTimestamp is the layout of a time systemctl show --timestamp=utc gives.
const systemdTimestamp = "Mon 2006-01-02 15:04:05 UTC"

// tickRun is what systemd says of crew-tick.service's last run.
type tickRun struct {
	// failed: the run failed, so systemd keeps the unit failed until the next.
	failed bool
	// invocation is the run's ID, which its lines carry in the journal.
	invocation string
	// ended is how it ended, and exited whether that was an exit with a status
	// (whyTickFailed).
	ended  error
	exited bool
}

// tickServiceOf reads what systemctl show says of the tick's units (tickShow),
// a block of Key=value lines for each. The timer ticks while it's active,
// whether or not it's enabled for the next boot: systemctl disable without
// --now leaves it active. Its LoadState is not-found when it isn't installed,
// which turns the tick off on purpose. The service's ActiveState is
// activating while a run is under way, and failed from a failed run until the
// next starts. Each run's start clears how the last one ended. It leaves
// s.failed nil: when run.failed, the caller reads why from the run's journal
// lines (whyTickFailed) and sets it.
func tickServiceOf(show []byte) (s tickService, run tickRun, err error) {
	units := map[string]map[string]string{}
	for _, block := range strings.Split(string(show), "\n\n") {
		p := unitProperties(block)
		units[p["Id"]] = p
	}
	timer, service := units[tickTimerUnit], units[tickServiceUnit]
	if timer == nil || service == nil {
		return s, run, fmt.Errorf("systemctl show said nothing of %s or %s", tickServiceUnit, tickTimerUnit)
	}
	switch {
	case timer["LoadState"] == "not-found":
		s.off, s.uninstalled = tickTimerUnit+" isn't installed", true
	case timer["ActiveState"] != "active":
		s.off = tickTimerUnit + " isn't active"
	}
	s.ticking = slices.Contains([]string{"activating", "active", "deactivating"}, service["ActiveState"])
	s.ended, _ = time.Parse(systemdTimestamp, service["ExecMainExitTimestamp"])
	return s, tickRunOf(service), nil
}

// unitProperties are the Key=value lines systemctl show gives for a unit.
func unitProperties(show string) map[string]string {
	p := map[string]string{}
	for _, line := range strings.Split(show, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			p[k] = v
		}
	}
	return p
}

// tickRunOf reads the service's ActiveState, Result, ExecMainStatus and
// InvocationID, as systemctl show gives them. Result says how the run ended:
// exit-code when crew exited with a status, which ExecMainStatus holds; signal
// or core-dump when a signal killed it, which ExecMainStatus numbers; timeout
// when systemd stopped it at the unit's time limit; else systemd's own reason.
func tickRunOf(service map[string]string) tickRun {
	run := tickRun{failed: service["ActiveState"] == "failed", invocation: service["InvocationID"]}
	status, _ := strconv.Atoi(service["ExecMainStatus"])
	switch service["Result"] {
	case "exit-code":
		run.ended, run.exited = fmt.Errorf("exit status %d", status), true
	case "signal", "core-dump":
		run.ended = fmt.Errorf("signal: %v", syscall.Signal(status))
	case "timeout":
		run.ended = errors.New("systemd stopped it at its time limit")
	default:
		run.ended = errors.New(service["Result"])
	}
	return run
}

// nextTickOf reads systemctl list-timers --output=json for when the tick's
// timer starts its service next: in microseconds since 1970, and null while
// the service runs. It's zero when the timer isn't listed.
func nextTickOf(listTimers []byte) (time.Time, error) {
	var timers []struct {
		Unit string `json:"unit"`
		Next *int64 `json:"next"`
	}
	if err := json.Unmarshal(listTimers, &timers); err != nil {
		return time.Time{}, fmt.Errorf("systemctl list-timers: %w", err)
	}
	for _, t := range timers {
		if t.Unit == tickTimerUnit && t.Next != nil {
			return time.UnixMicro(*t.Next), nil
		}
	}
	return time.Time{}, nil
}

// launchdTickJob is the label of the launchd job that runs crew tick.
const launchdTickJob = "crew-tick"

// tickServiceOfLaunchd reads what launchctl list says of the tick's job: a
// line for each job loaded in the user's domain, with its pid while it runs or
// else -, its last exit status, and its label. A status below zero is the
// signal that ended the run. launchd says nothing of when the run ended, or
// why beyond its status. installed: the job's plist is in place for launchd
// to load; without it, the tick is off on purpose.
func tickServiceOfLaunchd(list []byte, installed bool) tickService {
	for _, line := range strings.Split(string(list), "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[2] != launchdTickJob {
			continue
		}
		s := tickService{ticking: f[0] != "-"}
		switch status, _ := strconv.Atoi(f[1]); {
		case status < 0:
			s.failed = fmt.Errorf("signal: %v", syscall.Signal(-status))
		case status > 0:
			s.failed = fmt.Errorf("exit status %d", status)
		}
		return s
	}
	if !installed {
		return tickService{off: launchdTickJob + " isn't installed", uninstalled: true}
	}
	return tickService{off: "launchd hasn't loaded " + launchdTickJob}
}

// renderUnit is a systemd unit as installed for a crew home other than ~/crew:
// its %h/crew paths name the home, and its commented CREW_HOME line is set.
// systemd expands the rest of %h itself.
func renderUnit(path, crewHome string) []byte {
	return renderLines(path, func(l string) string {
		if strings.HasPrefix(l, "# Environment=CREW_HOME=") {
			return "Environment=CREW_HOME=" + crewHome
		}
		return strings.ReplaceAll(l, "%h/crew", crewHome)
	})
}

// renderPlist is a launchd job as installed. launchd expands nothing, so its
// %h/crew paths name the crew home, and every other %h the user's home. The
// replacer tries %h/crew first, as it's listed first.
func renderPlist(path, crewHome, userHome string) []byte {
	b, _ := os.ReadFile(path)
	return []byte(strings.NewReplacer("%h/crew", xmlEscape(crewHome), "%h", xmlEscape(userHome)).Replace(string(b)))
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// readPlist reads an XML property list whose top value is a dict. A dict comes
// back as a map[string]any, an array as []any, a string as a string, an integer
// as an int, and true and false as bools. It fails on XML that isn't well
// formed, and on anything else.
func readPlist(b []byte) (map[string]any, error) {
	d := xml.NewDecoder(bytes.NewReader(b))
	start, err := nextElement(d)
	if err != nil {
		return nil, err
	}
	if start.Name.Local != "plist" {
		return nil, fmt.Errorf("<%s> where <plist> should be", start.Name.Local)
	}
	v, err := plistValue(d)
	if err != nil {
		return nil, err
	}
	dict, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("the plist holds a %T, not a dict", v)
	}
	if _, err := nextElement(d); err != errEnd {
		return nil, fmt.Errorf("more than one value in <plist>")
	}
	// The rest must be well formed too.
	for {
		if _, err := d.Token(); err == io.EOF {
			return dict, nil
		} else if err != nil {
			return nil, err
		}
	}
}

// errEnd is nextElement's answer at the end of the enclosing element.
var errEnd = errors.New("end of element")

// nextElement is the next start element, past white space, comments and
// declarations; errEnd at an end element.
func nextElement(d *xml.Decoder) (xml.StartElement, error) {
	for {
		tok, err := d.Token()
		if err != nil {
			return xml.StartElement{}, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			return t, nil
		case xml.EndElement:
			return xml.StartElement{}, errEnd
		case xml.CharData:
			if len(bytes.TrimSpace(t)) > 0 {
				return xml.StartElement{}, fmt.Errorf("text %q outside an element", bytes.TrimSpace(t))
			}
		}
	}
}

// plistValue reads the next value of a dict or an array, or errEnd at its end.
func plistValue(d *xml.Decoder) (any, error) {
	start, err := nextElement(d)
	if err != nil {
		return nil, err
	}
	switch start.Name.Local {
	case "dict":
		dict := map[string]any{}
		for {
			key, err := nextElement(d)
			if err == errEnd {
				return dict, nil
			}
			if err != nil {
				return nil, err
			}
			if key.Name.Local != "key" {
				return nil, fmt.Errorf("<%s> where a dict's <key> should be", key.Name.Local)
			}
			var k string
			if err := d.DecodeElement(&k, &key); err != nil {
				return nil, err
			}
			v, err := plistValue(d)
			if err == errEnd {
				return nil, fmt.Errorf("the dict's key %s has no value", k)
			}
			if err != nil {
				return nil, err
			}
			dict[k] = v
		}
	case "array":
		list := []any{}
		for {
			v, err := plistValue(d)
			if err == errEnd {
				return list, nil
			}
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
	case "string", "integer":
		var s string
		if err := d.DecodeElement(&s, &start); err != nil {
			return nil, err
		}
		if start.Name.Local == "string" {
			return s, nil
		}
		return strconv.Atoi(strings.TrimSpace(s))
	case "true", "false":
		return start.Name.Local == "true", d.Skip()
	}
	return nil, fmt.Errorf("<%s> isn't a plist value crew reads", start.Name.Local)
}
