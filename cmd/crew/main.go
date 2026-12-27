// crew is the CLI for the agent crew: the lead, its workers, the gardener and goal
// leads, coordinated through the ledger in the crew home. Run `crew help` for usage.
//
// bin/crew, a small launcher, runs this binary from bin/release/ with CREW_HOME set.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
)

// version is stamped in at build time: -ldflags "-X main.version=X.Y.Z".
var version = "dev"

// crew version has help but no addCommand: run answers it before it reads
// the crew home.
func init() {
	addHelp(helpEntry{
		section: helpSetup,
		order:   130,
		usage:   `crew version`,
		text:    `Print crew's version`,
	})
}

// commands holds every crew command but version, guard and contract, which
// need no crew home.
//
// Each command's file adds its own with addCommand, from an init beside the
// command's function, so commands added on two branches never touch the same
// line.
var commands = map[string]func(*Crew, []string) error{}

// addCommand makes `crew <name>` run cmd. A name added twice is a mistake that
// would leave one of the two commands unreachable, so it panics.
func addCommand(name string, cmd func(*Crew, []string) error) {
	if _, ok := commands[name]; ok {
		panic("crew: two commands named " + name)
	}
	commands[name] = cmd
}

func main() {
	endOnSignals()
	exit(run(os.Args[1:]))
}

// exit ends crew's calls in flight, then crew, with code. A call still running
// would run on with no limit: one a job of crew status's live view started,
// say, as the view doesn't wait for its jobs. A call in a group that doesn't
// end with crew isn't in flight, and runs on (startInGroup).
func exit(code int) {
	calls.end()
	os.Exit(code)
}

// endingSignals are the signals that end crew: Ctrl-C, a closed terminal, and
// TERM, as systemd and kill send.
var endingSignals = []os.Signal{syscall.SIGINT, syscall.SIGHUP, syscall.SIGTERM}

// ending is the channel crew catches each ending signal on: one for each, so
// lendSignals can stop crew catching one and not the others.
var ending = map[os.Signal]chan os.Signal{}

// endOnSignals has an ending signal end crew's calls in flight, then crew, for
// the rest of crew's life, except while it's lent (lendSignals). A call runs in
// a session of its own, which a signal to crew's process group doesn't reach.
// A signal crew was started ignoring (under nohup, say) it goes on ignoring.
func endOnSignals() {
	var caught []os.Signal
	for _, sig := range endingSignals {
		if signal.Ignored(sig) {
			continue
		}
		c := make(chan os.Signal, 1)
		ending[sig] = c
		signal.Notify(c, sig)
		go func() {
			for range c {
				dieOf(sig.(syscall.Signal))
			}
		}()
		caught = append(caught, sig)
	}
	// A signal no channel catches takes Go's default action, which ends crew
	// without ending its calls. This channel, never read, keeps each one caught
	// while lendSignals moves it from one channel to another.
	if len(caught) > 0 {
		signal.Notify(make(chan os.Signal, 1), caught...)
	}
}

// dieOf ends crew's calls in flight, then has crew die of sig, as it would
// with nothing catching sig, so whatever waits on crew sees which signal ended
// it. Whichever of dieOf and exit reaches calls.end first is how crew ends: the
// other blocks there for good.
func dieOf(sig syscall.Signal) {
	calls.end()
	signal.Reset(sig)
	syscall.Kill(os.Getpid(), sig)
}

// lendSignals leaves sigs to what the caller runs, which catches them itself,
// until giveBack: crew stops catching them on their ending channels, so a sig
// that comes before giveBack doesn't end crew. The ending signals not lent
// still do.
func lendSignals(sigs ...os.Signal) (giveBack func()) {
	var lent []os.Signal
	for _, sig := range sigs {
		if ending[sig] != nil {
			lent = append(lent, sig)
		}
	}
	if len(lent) == 0 {
		return func() {}
	}
	// lentTo takes the lent signals, unread. Stopping it is how giveBack waits
	// until every signal that came while they were lent has been handled,
	// before crew catches them again: signal.Stop returns only once every
	// signal Go has received has gone to the channels that caught it. No test
	// covers this wait: none can hold a signal between Go receiving it and
	// handing it out.
	lentTo := make(chan os.Signal, 1)
	signal.Notify(lentTo, lent...)
	for _, sig := range lent {
		signal.Stop(ending[sig])
	}
	return func() {
		signal.Stop(lentTo)
		for _, sig := range lent {
			signal.Notify(ending[sig], sig)
		}
	}
}

func run(args []string) int {
	name := "help"
	if len(args) > 0 {
		name, args = args[0], args[1:]
	}
	// These run before the home is read: the launcher checks a download with
	// version, the guard must block edits whatever the home's settings say, and
	// contract checks any repo, on a machine with no crew home.
	switch name {
	case "version":
		fmt.Println(version)
		return 0
	case "guard":
		cmdGuard(args)
		return 0
	case "contract":
		return exitCode(cmdContract(args))
	}
	cmd, ok := commands[name]
	if !ok {
		return exitCode(fail("unknown command '%s' (see 'crew help')", name))
	}
	c, err := newCrew()
	if err == nil {
		err = cmd(c, args)
	}
	// `crew <command> --hook` is always a hook's entry point (crew commit --hook
	// after an agent's every edit, crew memory --hook at its session's start), and
	// a hook must never fail what runs it, not even when the home's settings can't
	// be read. So its errors are dropped, unreported. Keep --hook for hooks.
	if len(args) > 0 && args[0] == "--hook" {
		return 0
	}
	return exitCode(err)
}

// exitError ends a command with a code: 1 for a refusal, 4 for one that only has
// to wait (notYet). Its message, if it has one, goes to stderr as "crew: <msg>".
type exitError struct {
	code  int
	msg   string
	cause error // what a %w in msg's format wrapped, if anything
}

func (e *exitError) Error() string { return e.msg }

func (e *exitError) Unwrap() error { return e.cause }

func fail(format string, a ...any) error {
	err := fmt.Errorf(format, a...)
	return &exitError{1, err.Error(), errors.Unwrap(err)}
}

// exitNotYet is the exit code of a refusal that only has to wait, such as a
// dispatch held by a cap, so crew tick can try again later without reporting it
// as a failure.
const exitNotYet = 4

func notYet(format string, a ...any) error {
	return &exitError{code: exitNotYet, msg: fmt.Sprintf(format, a...)}
}

// exitQuietly ends a command with code and no message of its own.
func exitQuietly(code int) error { return &exitError{code: code} }

func usage(text string) error { return fail("usage: %s", text) }

// parseText reads the arguments of a command that takes loose words and flags,
// like crew propose: it sets each flag named in flags to the argument after it,
// and returns the other arguments joined by spaces. An argument that starts with
// "--" but isn't one of flags, or a flag with nothing after it, is a mistake, so
// it fails with use rather than put the argument into the text. So the text can't
// have a word that starts with "--".
func parseText(args []string, flags map[string]*string, use string) (string, error) {
	words, err := parseArgs(args, flags, nil, use)
	return strings.Join(words, " "), err
}

// parseArgs reads the arguments of a command that takes words, flags and
// switches, like crew finding: it sets each flag named in values to the
// argument after it and each switch named in switches to true, and returns the
// other arguments. An argument that starts with "--" but is neither, or a flag
// with nothing after it, fails with use.
func parseArgs(args []string, values map[string]*string, switches map[string]*bool, use string) ([]string, error) {
	var words []string
	for len(args) > 0 {
		if flag := values[args[0]]; flag != nil {
			if len(args) == 1 {
				return nil, fail("%s needs a value; usage: %s", args[0], use)
			}
			*flag, args = args[1], args[2:]
			continue
		}
		if on := switches[args[0]]; on != nil {
			*on, args = true, args[1:]
			continue
		}
		if strings.HasPrefix(args[0], "--") {
			return nil, fail("'%s' isn't an option here; usage: %s", args[0], use)
		}
		words, args = append(words, args[0]), args[1:]
	}
	return words, nil
}

// takeProject takes --project P out of the arguments of a command whose other
// words are free: they're written down, or go to claude (crew lead). So unlike
// parseArgs, it returns every other argument unchanged and in order, one that
// starts with "--" too. project is "" when there's no --project, and the last
// one's when there are several. The word "--project" is reserved, even inside
// the text a command writes down.
func takeProject(args []string) (project string, rest []string, err error) {
	for {
		i := slices.Index(args, "--project")
		switch {
		case i < 0:
			return project, args, nil
		case i == len(args)-1:
			return "", nil, fail("--project needs a project (crew status --all lists them)")
		}
		project, args = args[i+1], slices.Concat(args[:i], args[i+2:])
	}
}

func warn(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "crew: "+format+"\n", a...)
}

// exitCode reports err and returns the code crew exits with.
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	report(err)
	var e *exitError
	if errors.As(err, &e) {
		return e.code
	}
	return 1
}

// report prints an error's message, if it has one, as crew does when it exits.
func report(err error) {
	if msg := err.Error(); msg != "" {
		fmt.Fprintln(os.Stderr, "crew: "+msg)
	}
}
