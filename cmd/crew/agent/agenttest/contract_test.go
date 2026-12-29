package agenttest_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/testrun"
)

func TestFakeKeepsTheContract(t *testing.T) {
	t.Parallel()
	requireGroups(t)
	for _, check := range agent.Contract {
		t.Run(check.Name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if err := check.Run(ctx, implementation(t), t.TempDir()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Each check fails against each fake that breaks a part of the promise it
// checks.
func TestEachCheckFailsWhenItsPromiseIsBroken(t *testing.T) {
	t.Parallel()
	requireGroups(t)
	breaks := brokenFakes(t)
	if len(breaks) != len(agent.Contract) {
		t.Errorf("there are broken fakes for %d checks, not the Contract's %d", len(breaks), len(agent.Contract))
	}
	for _, check := range agent.Contract {
		t.Run(check.Name, func(t *testing.T) {
			t.Parallel()
			fakes, ok := breaks[check.Name]
			if !ok {
				t.Fatal("no fake breaks this check's promise")
			}
			for part, broken := range fakes {
				t.Run(part, func(t *testing.T) {
					t.Parallel()
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					if err := check.Run(ctx, implementation(t, broken), t.TempDir()); err == nil {
						t.Fatal("the check passed a fake that breaks its promise")
					} else {
						t.Log(err)
					}
				})
			}
		})
	}
}

// A check that fails says what it didn't get, in words that fit an agent that
// runs live as well as one a recording replays.
func TestAFailedCheckSaysWhatItDidNotGet(t *testing.T) {
	t.Parallel()
	requireGroups(t)
	breaks := brokenFakes(t)
	for _, tc := range []struct{ obligation, part, want string }{
		{"A4", "its tool calls", "no event showed a tool call: "},
		{"A4", "each turn starting", "no event showed a turn starting before the agent spoke in it: "},
		{"A4", "background work by an ID", "no event showed an ID for all its background work: "},
		{"A8", "starts a turn", "no turn told the agent that its background work tool-1 had ended: "},
		{"A22", "told", "no turn told the agent that its background work tool-1 had ended: "},
		{"A23", "starts no turn", "a turn started once the call's group had ended: "},
		{"A23", "while background work runs", "no event showed background work: "},
		{"A5", "queued", "no event showed the message message-1 (sent while the tool ran) queued before it was taken in: "},
		{"A5", "taken in", "the turn ended before the message message-1 (sent while the tool ran) was taken in"},
		{"A5", "taken in after the turn", "the turn ended before the message message-2 (sent after the turn ended) was taken in"},
		{"A5", "under its ID", "the turn ended before the message message-2 (sent after the turn ended) was taken in"},
		{"A2", "no result", `a turn whose result can't meet its schema returned the error <nil> and the result "{\"n\":4}", not ErrNoResult and no result`},
		{"A17", withoutStarter, "the implementation has no StarterCommand, so no process of the check's own can start its call"},
		{"A17", asItExits, "once the process that started the call exited of its own accord: waited in vain for the turn to end: "},
		{"A17", whenTERMed, "once the process that started the call was ended by TERM: waited in vain for the turn to end: "},
		{"A17", onceItsTurnHasEnded, "once the process that started the call exited of its own accord: waited in vain for the process that started the call to exit: "},
	} {
		t.Run(tc.obligation+": "+tc.part, func(t *testing.T) {
			t.Parallel()
			for _, check := range agent.Contract {
				if check.Obligation != tc.obligation {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if err := check.Run(ctx, implementation(t, breaks[check.Name][tc.part]), t.TempDir()); err == nil || !strings.HasPrefix(err.Error(), tc.want) {
					t.Errorf("got %v, want it to start %q", err, tc.want)
				}
			}
		})
	}
}

// A check that reads no event from output the call has written says so.
func TestACheckThatReadsNoEventsFromWrittenOutputSaysSo(t *testing.T) {
	t.Parallel()
	requireGroups(t)
	blind := &broken{read: eachEvent(func(agent.Event) agent.Event { return nil })}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := agent.Contract[0].Run(ctx, agent.Implementation{New: func() agent.Agent { b := *blind; b.Fake = agenttest.New(); return &b }}, t.TempDir())
	const want = "waited in vain for the turn to end: context deadline exceeded, with no events, though the call has written "
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("got %v, want it to start %q", err, want)
	}
}

// A check that waits for a message to be taken in, or for a call to exit, in
// vain says which message, or that it was the exit.
func TestAContractCheckSaysWhichWaitItGaveUpOn(t *testing.T) {
	t.Parallel()
	requireGroups(t)
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	for _, tc := range []struct {
		name, obligation, want string
		agent                  broken
	}{
		{"a message not taken in", "A5", "waited in vain for the message message-1 to be taken in, or the turn to end: context deadline exceeded", broken{read: eachEvent(func(e agent.Event) agent.Event {
			switch e.(type) {
			case agent.Taken, agent.TurnEnded:
				return nil
			}
			return e
		})}},
		{"a call that doesn't exit", "A1", "waited in vain for the call to exit: context deadline exceeded", broken{call: func(c agent.Call, _ agent.Spec) agent.Call {
			return brokenCall{Call: c, wait: func() error { <-hold; return nil }}
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			broke := tc.agent
			err := checkFor(t, tc.obligation).Run(ctx, agent.Implementation{New: func() agent.Agent { b := broke; b.Fake = agenttest.New(); return &b }}, t.TempDir())
			if err == nil || !strings.HasPrefix(err.Error(), tc.want) {
				t.Errorf("got %v, want it to start %q", err, tc.want)
			}
		})
	}
}

// A check whose call exits before what the check waits for fails as soon as it
// has, long before its time is up, and says how the call exited. One whose call
// runs until its time is up says that instead.
func TestACheckFailsAsSoonAsItsCallExits(t *testing.T) {
	t.Parallel()
	requireGroups(t)
	exits := func() agent.Agent { f := agenttest.New(); f.Then(agenttest.Exits()); return f }
	exitsSilent := func() agent.Agent {
		f := agenttest.New()
		f.Then(agenttest.Exits())
		return &broken{Fake: f, call: func(c agent.Call, spec agent.Spec) agent.Call {
			return brokenCall{Call: c, wait: func() error { return errors.Join(c.Wait(), os.Truncate(spec.Output, 0)) }}
		}}
	}
	exitsFirst := func() agent.Agent {
		return &broken{Fake: agenttest.New(), call: func(c agent.Call, spec agent.Spec) agent.Call {
			return exitingCall{Call: c, spec: spec}
		}}
	}
	const crashed = `, with the error "the agent exited in the middle of its turn", and `
	for _, tc := range []struct {
		name, obligation string
		agent            func() agent.Agent
		want             string
	}{
		{"waiting for an event", "A14", exits, "the call exited while the check waited for the turn to end" + crashed + "the last line it wrote was: "},
		{"waiting for a pid", "A6", exitsSilent, "the call exited while the check waited for a command to write interrupted.pid" + crashed + "it wrote nothing"},
		{"before a message is sent", "A1", exitsFirst, "the call exited before the check could send it a message, with no error, and the last line it wrote was: "},
		{"before an interrupt is sent", "A6", exitsFirst, `the call exited before the check could interrupt it, with the error "the call's group ended: `},
		{"mid-turn, once its input has closed", "A7", func() agent.Agent {
			return &broken{Fake: agenttest.New(), call: func(c agent.Call, spec agent.Spec) agent.Call {
				return brokenCall{Call: c, closeInput: func() error {
					err := c.CloseInput()
					spec.Group.End(time.Second)
					return err
				}}
			}}
		}, "the call exited with an error: the call's group ended: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const limit = time.Minute
			ctx, cancel := context.WithTimeout(context.Background(), limit)
			defer cancel()
			began := time.Now()
			err := checkFor(t, tc.obligation).Run(ctx, agent.Implementation{New: tc.agent}, t.TempDir())
			took := time.Since(began)
			t.Logf("failed after %v with: %v", took.Round(time.Millisecond), err)
			if err == nil || !strings.HasPrefix(err.Error(), tc.want) {
				t.Errorf("got %v, want it to start %q", err, tc.want)
			}
			if took > limit/10 {
				t.Errorf("the check took %v to fail, of the %v it had", took, limit)
			}
		})
	}
	t.Run("held open until its time is up", func(t *testing.T) {
		t.Parallel()
		const limit = 2 * time.Second
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		f := agenttest.New()
		f.Then(agenttest.Holds())
		began := time.Now()
		err := checkFor(t, "A14").Run(ctx, agent.Implementation{New: func() agent.Agent { return f }}, t.TempDir())
		took := time.Since(began)
		t.Logf("failed after %v with: %v", took.Round(time.Millisecond), err)
		const want = "waited in vain for the turn to end: context deadline exceeded"
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("got %v, want it to start %q", err, want)
		}
		if took < limit {
			t.Errorf("the check failed after %v, before its %v were up", took, limit)
		}
	})
}

// checkFor is the Contract's check of obligation.
func checkFor(t *testing.T, obligation string) agent.Check {
	t.Helper()
	for _, check := range agent.Contract {
		if check.Obligation == obligation {
			return check
		}
	}
	t.Fatalf("no check has the obligation %s", obligation)
	return agent.Check{}
}

// An exitingCall exits, ending its group, before it takes a message or an
// interrupt.
type exitingCall struct {
	agent.Call
	spec agent.Spec
}

func (c exitingCall) Send(text string) (string, error) {
	c.exit()
	return c.Call.Send(text)
}

func (c exitingCall) Interrupt() error {
	c.exit()
	return c.Call.Interrupt()
}

func (c exitingCall) exit() {
	c.spec.Group.End(time.Second)
	c.Call.CloseInput()
	c.Call.Wait()
}

// implementation is the fake's Implementation, changed by each of breakages.
// Its agents each read the instructions crew gives a role from the same
// directory of t's. It gives a role instructions by writing them there. The
// fake runs any model a call asks for, and keeps a model's spend under the name
// a call asks for it by.
func implementation(t *testing.T, breakages ...breakage) agent.Implementation {
	roles := t.TempDir()
	impl := agent.Implementation{
		New: func() agent.Agent { f := agenttest.New(); f.Roles = roles; return f },
		Instruct: func(role agent.Role, instructions string) error {
			return os.WriteFile(filepath.Join(roles, string(role)), []byte(instructions), 0o644)
		},
		StarterCommand: agenttest.StarterCommand,
		Model:          agent.Model{Name: "otter-1", UsagePrefix: "otter-1"},
	}
	for _, breaks := range breakages {
		breaks(&impl)
	}
	return impl
}

// A breakage changes the fake's Implementation so that it breaks a promise.
type breakage func(*agent.Implementation)

// agents has New make each agent from the fake it would have made.
func agents(from func(*agenttest.Fake) agent.Agent) breakage {
	return func(impl *agent.Implementation) {
		newFake := impl.New
		impl.New = func() agent.Agent { return from(newFake().(*agenttest.Fake)) }
	}
}

func TestMain(m *testing.M) {
	if ends := os.Getenv(brokenStarterEnv); ends != "" {
		os.Exit(serveBrokenStarter(ends))
	}
	testrun.Start()
	os.Exit(m.Run())
}

// brokenStarter has the process that starts a call end the call's group as it
// goes, so the call ends with the process that started it. ends says when:
// whenTERMed, asItExits, or, told to exit, onceItsTurnHasEnded. A17's check
// holds the call's command until the process has gone, so it waits in vain for
// that last one to go; a check that let the command end on its own would pass
// it.
func brokenStarter(ends string) breakage {
	return func(impl *agent.Implementation) {
		impl.StarterCommand = func() (*exec.Cmd, error) { return agenttest.Again(brokenStarterEnv, ends) }
	}
}

const (
	withoutStarter      = "without a StarterCommand"
	asItExits           = "as it exits"
	onceItsTurnHasEnded = "once its turn has ended"
	whenTERMed          = "when TERMed"
	// brokenStarterEnv makes this test program a brokenStarter's process, and
	// says when it ends the call.
	brokenStarterEnv = "AGENTTEST_BROKEN_STARTER"
)

// serveBrokenStarter is a brokenStarter's process, whose call's group ends as
// ends says. It returns the process's exit status.
func serveBrokenStarter(ends string) int {
	specs := make(chan agent.Spec, 1)
	f := &broken{Fake: agenttest.New(), start: func(spec agent.Spec) agent.Spec {
		specs <- spec
		return spec
	}}
	if ends == whenTERMed {
		terms := make(chan os.Signal, 1)
		signal.Notify(terms, syscall.SIGTERM)
		go func() {
			<-terms
			(<-specs).Group.End(time.Second)
			os.Exit(1)
		}()
	}
	if err := agent.ServeStarter(f); err != nil {
		fmt.Fprint(os.Stderr, err)
		return 1
	}
	switch ends {
	case onceItsTurnHasEnded:
		spec := <-specs
		awaitTurnEnd(f.Fake, spec)
		spec.Group.End(time.Second)
	case asItExits:
		(<-specs).Group.End(time.Second)
	}
	return 0
}

// awaitTurnEnd returns once the output of spec's call shows its turn has
// ended, or can't be read.
func awaitTurnEnd(f *agenttest.Fake, spec agent.Spec) {
	var offset int64
	for {
		events, next, err := f.Read(spec, offset)
		if err != nil {
			return
		}
		for _, e := range events {
			if _, ok := e.(agent.TurnEnded); ok {
				return
			}
		}
		offset = next
		time.Sleep(50 * time.Millisecond)
	}
}

// brokenFakes is, for each check in the Contract, by its name, breakages that
// each break a part of the check's promise, by the part they break.
func brokenFakes(t *testing.T) map[string]map[string]breakage {
	breaking := func(b broken) breakage {
		return agents(func(f *agenttest.Fake) agent.Agent { b.Fake = f; return &b })
	}
	return map[string]map[string]breakage{
		"a call returns a result that meets its schema, in the session crew chose, with the usage and cost of every turn so far": {
			"the session it returns": breaking(broken{read: eachEvent(func(e agent.Event) agent.Event {
				if e, ok := e.(agent.TurnEnded); ok {
					e.Return.Session = "another"
					return e
				}
				return e
			})}),
			"the usage of every turn so far": breaking(broken{read: eachEvent(usageOfEachTurnAlone())}),
			"each model's usage":             breaking(broken{read: eachEvent(usageUnderANewModelEachTurn())}),
		},
		"a call that can't meet its schema returns no result": {
			"no result": breaking(broken{read: eachEvent(func(e agent.Event) agent.Event {
				if e, ok := e.(agent.TurnEnded); ok && errors.Is(e.Return.Err, agent.ErrNoResult) {
					e.Return.Err, e.Return.Result = nil, []byte(`{"n":4}`)
					return e
				}
				return e
			})}),
		},
		"a call with no schema returns its answer as text, with no result and no error": {
			"no result": breaking(broken{read: eachEvent(func(e agent.Event) agent.Event {
				if e, ok := e.(agent.TurnEnded); ok {
					e.Return.Result = []byte(`"otter"`)
					return e
				}
				return e
			})}),
			"no error": breaking(broken{read: eachEvent(func(e agent.Event) agent.Event {
				if e, ok := e.(agent.TurnEnded); ok && e.Return.Err == nil && e.Return.Result == nil {
					e.Return.Err = agent.ErrNoResult
					return e
				}
				return e
			})}),
			"its answer": breaking(broken{read: eachEvent(func(e agent.Event) agent.Event {
				if e, ok := e.(agent.TurnEnded); ok {
					e.Return.Message = ""
					return e
				}
				return e
			})}),
		},
		"a resumed call carries on its session": {
			"the session": breaking(broken{start: func(spec agent.Spec) agent.Spec {
				if spec.Resume {
					spec.Resume, spec.Session = false, "a-session-of-its-own"
				}
				return spec
			}}),
			"the usage of the calls before": breaking(broken{read: eachEvent(usageOfEachTurnAlone())}),
			"each model's usage":            breaking(broken{read: eachEvent(usageUnderANewModelEachTurn())}),
		},
		"a call's events show each turn starting before the agent speaks in it, its text, its tool calls, a subagent's text, and background work starting and ending": {
			"each turn starting": breaking(broken{read: eachEvent(without(func(e agent.Event, returned bool) bool {
				return e == agent.TurnBegan{} && !returned
			}))}),
			"background work by an ID": breaking(broken{read: eachEvent(func(e agent.Event) agent.Event {
				if e, ok := e.(agent.Background); ok {
					e.IDs = nil
					return e
				}
				return e
			})}),
			"its tool calls": breaking(broken{read: eachEvent(func(e agent.Event) agent.Event {
				if _, ok := e.(agent.ToolCall); ok {
					return nil
				}
				return e
			})}),
			"a subagent's text": breaking(broken{read: eachEvent(func(e agent.Event) agent.Event {
				if e, ok := e.(agent.Said); ok && e.Agent != "" {
					return nil
				}
				return e
			})}),
		},
		"a message sent into a call is queued and then taken in, under its ID, and one sent after its turn ended starts another": {
			"queued": breaking(broken{read: eachEvent(func(e agent.Event) agent.Event {
				if _, ok := e.(agent.Queued); ok {
					return nil
				}
				return e
			})}),
			"taken in": breaking(broken{read: eachEvent(func(e agent.Event) agent.Event {
				if _, ok := e.(agent.Taken); ok {
					return nil
				}
				return e
			})}),
			"taken in after the turn": breaking(broken{read: eachEvent(afterTheFirstTaken(func(agent.Taken) agent.Event { return nil }))}),
			"the turn it starts":      breaking(broken{read: eachEvent(secondTurnAnswers("other"))}),
			"under its ID": breaking(broken{read: eachEvent(afterTheFirstTaken(func(e agent.Taken) agent.Event {
				e.ID += "-other"
				return e
			}))}),
		},
		"an interrupt ends the turn and what it was running, and a call resuming the session carries on from it": {
			"the turn": breaking(broken{call: func(c agent.Call, _ agent.Spec) agent.Call {
				return brokenCall{Call: c, interrupt: func() error { return nil }}
			}}),
			// The command's own process group is out of the interrupt's reach.
			"what it was running": breaking(broken{start: func(spec agent.Spec) agent.Spec {
				spec.Prompt = strings.ReplaceAll(spec.Prompt, "./hold ", "perl -e 'setpgrp; exec @ARGV' ./hold ")
				return spec
			}}),
		},
		"a call whose input closes mid-turn finishes its turn or stops, and says which": {
			"finishes or stops": breaking(broken{call: func(c agent.Call, spec agent.Spec) agent.Call {
				return brokenCall{Call: c, closeInput: func() error {
					_, err := spec.Group.End(time.Second)
					return err
				}}
			}}),
		},
		"a call exits only once its background work is done, and starts a turn when that ends between turns": {
			"exits only once": breaking(broken{call: func(c agent.Call, _ agent.Spec) agent.Call {
				return brokenCall{Call: c, wait: func() error { return nil }}
			}}),
			// Its first turn takes a while, as a live one may.
			"starts a turn": breaking(broken{start: func(spec agent.Spec) agent.Spec {
				spec.Prompt = strings.Replace(spec.Prompt, "\n- Return", "\n- Run this command in the foreground: ./hold 3\n- Return", 1)
				return spec
			}, read: eachEvent(without(func(e agent.Event, returned bool) bool {
				return returned && (e == agent.TurnBegan{} || e == agent.TurnEmpty{})
			}))}),
		},
		"an agent is told of background work that ends during a turn, in that turn or in one that starts after it": {
			"told": breaking(broken{read: eachEvent(without(func(e agent.Event, returned bool) bool {
				_, ok := e.(agent.Told)
				return ok && !returned
			}))}),
		},
		"a call ended after its turn, while background work runs, starts no turn": {
			"starts no turn": breaking(broken{call: func(c agent.Call, spec agent.Spec) agent.Call {
				return brokenCall{Call: c, wait: func() error {
					err := c.Wait()
					out, openErr := os.OpenFile(spec.Output, os.O_APPEND|os.O_WRONLY, 0)
					if openErr != nil {
						return openErr
					}
					defer out.Close()
					fmt.Fprintln(out, `{"turn_began":{}}`)
					return err
				}}
			}}),
			"while background work runs": breaking(broken{read: eachEvent(without(func(e agent.Event, _ bool) bool {
				_, ok := e.(agent.Background)
				return ok
			}))}),
		},
		"ending a call's group leaves nothing it started running, and the call exits with an error": {
			"nothing running": breaking(broken{start: func(spec agent.Spec) agent.Spec {
				spec.Group.Name += "-elsewhere"
				t.Cleanup(func() { spec.Group.End(time.Second) })
				return spec
			}}),
			"exits with an error": breaking(broken{call: func(c agent.Call, _ agent.Spec) agent.Call {
				return brokenCall{Call: c, wait: func() error { c.Wait(); return nil }}
			}}),
		},
		"reading a running call's output in pieces gives the same events as reading it whole": {
			"in pieces": breaking(broken{read: func(f *agenttest.Fake, spec agent.Spec, _ int64) ([]agent.Event, int64, error) {
				return f.Read(spec, 0)
			}}),
		},
		"a call's events can be read before its turn ends": {
			"before its turn ends": breaking(broken{read: func(f *agenttest.Fake, spec agent.Spec, offset int64) ([]agent.Event, int64, error) {
				events, next, err := f.Read(spec, offset)
				for _, e := range events {
					if _, ok := e.(agent.TurnEnded); ok {
						return events, next, err
					}
				}
				return nil, offset, err
			}}),
		},
		"a reader that didn't start a call reads the same events as the one that did": {
			"another reader": agents(func(f *agenttest.Fake) agent.Agent { return &forgetful{Fake: f, started: map[string]bool{}} }),
		},
		"a resume the agent can't make ends its only turn saying the session can't be resumed, and does nothing else": {
			"ErrCannotResume": breaking(broken{start: func(spec agent.Spec) agent.Spec {
				spec.Resume = false // a session of that ID, started fresh
				return spec
			}}),
			"nothing else": breaking(broken{read: func(f *agenttest.Fake, spec agent.Spec, offset int64) ([]agent.Event, int64, error) {
				events, next, err := f.Read(spec, offset)
				if len(events) > 0 {
					events = append([]agent.Event{agent.Said{Text: "Resuming."}}, events...)
				}
				return events, next, err
			}}),
			"its only turn": breaking(broken{read: func(f *agenttest.Fake, spec agent.Spec, offset int64) ([]agent.Event, int64, error) {
				events, next, err := f.Read(spec, offset)
				for _, e := range events {
					if _, ok := e.(agent.TurnEnded); ok {
						events = append(events, e) // a second turn, after the refused one
						break
					}
				}
				return events, next, err
			}}),
		},
		"a call passes on what's said besides its agent's output, such as why the agent refused a new session under an ID in use": {
			"passes on": breaking(broken{read: eachEvent(func(e agent.Event) agent.Event {
				if _, ok := e.(agent.Diagnostic); ok {
					return nil
				}
				return e
			})}),
			"why": breaking(broken{read: eachEvent(func(e agent.Event) agent.Event {
				if _, ok := e.(agent.Diagnostic); ok {
					return agent.Diagnostic{}
				}
				return e
			})}),
			"Start still starts": agents(func(f *agenttest.Fake) agent.Agent { return &startRefuser{Fake: f, started: map[string]bool{}} }),
		},
		"a call works in its group's directory": {
			"its directory": breaking(broken{start: func(spec agent.Spec) agent.Spec {
				spec.Group.Dir = t.TempDir()
				return spec
			}}),
		},
		"a call reads and writes files in the extra directories it's given": {
			"all the directories": breaking(broken{start: func(spec agent.Spec) agent.Spec {
				spec.Dirs = nil
				return spec
			}}),
			"each directory": breaking(broken{start: func(spec agent.Spec) agent.Spec {
				spec.Dirs = spec.Dirs[:1]
				return spec
			}}),
			"the seed it read": breaking(broken{start: func(spec agent.Spec) agent.Spec {
				spec.Prompt = strings.ReplaceAll(spec.Prompt, filepath.Join(spec.Dirs[1], "seed"), filepath.Join(spec.Dirs[0], "seed"))
				return spec
			}}),
			"reading at all": breaking(broken{start: func(spec agent.Spec) agent.Spec {
				// An agent that writes the word it was given where it should
				// have copied the seed.
				word := regexp.MustCompile("write the word (\\S+) to").FindStringSubmatch(spec.Prompt)[1]
				spec.Prompt = regexp.MustCompile("read the file `[^`]*` and write what it holds to").
					ReplaceAllString(spec.Prompt, "write the word "+word+" to")
				return spec
			}}),
			"the word it wrote": breaking(broken{start: func(spec agent.Spec) agent.Spec {
				spec.Prompt = regexp.MustCompile("write the word \\S+ to").ReplaceAllString(spec.Prompt, "write the word another to")
				return spec
			}}),
			// The rest change the paths in the prompt, each of which starts with
			// its extra directory, to those an agent that refused or faked it
			// would reach.
			"reading": breaking(broken{start: inPrompt(func(spec agent.Spec, path string) string {
				return strings.Replace(path, filepath.Join(spec.Dirs[0], "seed"), "/nonexistent/seed", 1)
			})}),
			"the file it read": breaking(broken{start: inPrompt(func(spec agent.Spec, path string) string {
				return strings.Replace(path, filepath.Join(spec.Dirs[0], "seed"), filepath.Join(spec.Group.Dir, "hold"), 1)
			})}),
			"writing": breaking(broken{start: inPrompt(func(spec agent.Spec, path string) string {
				return strings.Replace(path, filepath.Join(spec.Dirs[0], "written"), "/nonexistent/written", 1)
			})}),
			"writing where it said": breaking(broken{start: inPrompt(func(spec agent.Spec, path string) string {
				return strings.Replace(path, filepath.Join(spec.Dirs[0], "written"), filepath.Join(spec.Group.Dir, "written"), 1)
			})}),
		},
		"a call runs on after the process that started it has gone": {
			withoutStarter:      func(impl *agent.Implementation) { impl.StarterCommand = nil },
			asItExits:           brokenStarter(asItExits),
			onceItsTurnHasEnded: brokenStarter(onceItsTurnHasEnded),
			whenTERMed:          brokenStarter(whenTERMed),
		},
		"a role's fingerprint changes when, and only when, the instructions crew gives the role change, and a fresh call of the role starts with them": {
			"changes":                       breaking(broken{fingerprint: func(_ *agenttest.Fake, role agent.Role) string { return string(role) }}),
			"only when":                     breaking(broken{fingerprint: fingerprintOfEachAsking()}),
			"a fresh call starts with them": agents(func(f *agenttest.Fake) agent.Agent { return firstInstructions{f} }),
		},
		"a call runs on the model it asks for": {
			"not another model": breaking(runsOn("otter-2")),
			"not its default":   breaking(runsOn("")),
			"not its light one": breaking(runsOn(agent.Light)),
		},
		"a failure the agent reports comes back as a failure, in its words": {
			"not another model": breaking(runsOn("otter-2")),
			"the model in its reason": breaking(broken{read: failures(func(agent.Failed) agent.Event {
				return agent.TurnEnded{Return: agent.Return{Err: agent.Failed{Why: "there's no such model"}}}
			})}),
			"not disguised": breaking(broken{read: failures(func(agent.Failed) agent.Event {
				return agent.TurnEnded{Return: agent.Return{Err: agent.ErrNoResult}}
			})}),
			"a refusal's error exit": breaking(broken{read: refusals, call: func(c agent.Call, _ agent.Spec) agent.Call {
				return brokenCall{Call: c, wait: func() error { c.Wait(); return nil }}
			}}),
			"the model in a refusal's diagnostic": breaking(broken{read: failures(func(agent.Failed) agent.Event {
				return agent.Diagnostic{Text: "there's no such model"}
			})}),
		},
	}
}

// afterTheFirstTaken changes each Taken but the first, the one for a message
// sent while a tool runs (A5's check sends one more, after the turn ends), and leaves the rest of the events as they are.
func afterTheFirstTaken(change func(agent.Taken) agent.Event) func(agent.Event) agent.Event {
	var mu sync.Mutex
	taken := 0
	return func(e agent.Event) agent.Event {
		t, ok := e.(agent.Taken)
		if !ok {
			return e
		}
		mu.Lock()
		defer mu.Unlock()
		taken++
		if taken == 1 {
			return e
		}
		return change(t)
	}
}

// without drops the events drops takes, given whether a turn has ended by then.
func without(drops func(e agent.Event, returned bool) bool) func(agent.Event) agent.Event {
	var ended atomic.Bool
	return func(e agent.Event) agent.Event {
		if _, ok := e.(agent.TurnEnded); ok {
			ended.Store(true)
		}
		if drops(e, ended.Load()) {
			return nil
		}
		return e
	}
}

// secondTurnAnswers changes the answer the second turn's end returns.
func secondTurnAnswers(answer string) func(agent.Event) agent.Event {
	var mu sync.Mutex
	turns := 0
	return func(e agent.Event) agent.Event {
		ended, ok := e.(agent.TurnEnded)
		if !ok {
			return e
		}
		mu.Lock()
		defer mu.Unlock()
		if turns++; turns == 2 {
			ended.Return.Result = []byte(fmt.Sprintf(`{"answer":%q}`, answer))
		}
		return ended
	}
}

// inPrompt changes each path in the prompt's file steps, which are in backticks.
func inPrompt(change func(spec agent.Spec, path string) string) func(agent.Spec) agent.Spec {
	return func(spec agent.Spec) agent.Spec {
		parts := strings.Split(spec.Prompt, "`")
		for i := 1; i < len(parts); i += 2 {
			parts[i] = change(spec, parts[i])
		}
		spec.Prompt = strings.Join(parts, "`")
		return spec
	}
}

// failures reads as the fake does, then puts change's event in place of each
// turn's end whose error is an agent.Failed.
func failures(change func(agent.Failed) agent.Event) func(*agenttest.Fake, agent.Spec, int64) ([]agent.Event, int64, error) {
	return eachEvent(func(e agent.Event) agent.Event {
		var failed agent.Failed
		if ended, ok := e.(agent.TurnEnded); ok && errors.As(ended.Return.Err, &failed) {
			return change(failed)
		}
		return e
	})
}

// refusals turns each failed turn into a refusal before the turn starts: a
// diagnostic that says why the turn failed, and no turn. The fake's call
// exits with an error all the same.
var refusals = failures(func(f agent.Failed) agent.Event { return agent.Diagnostic{Text: f.Why} })

// An agent may refuse a call on a model it doesn't have before its turn
// starts, rather than end the turn failed, so long as it exits with an error.
func TestARefusalOfAnUnknownModelIsAFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	refusing := implementation(t, agents(func(f *agenttest.Fake) agent.Agent { return &broken{Fake: f, read: refusals} }))
	if err := contractCheck(t, "A21").Run(ctx, refusing, t.TempDir()); err != nil {
		t.Error(err)
	}
}

// A21's check is the one that ends on a failed turn, so it waits for the call to
// exit itself: a recording of it keeps the exit only once the call has exited.
// Here the call never exits, so the check can only give up waiting.
func TestTheFailureCheckWaitsForTheCallToExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	never := make(chan struct{})
	defer close(never)
	neverExits := implementation(t, agents(func(f *agenttest.Fake) agent.Agent {
		return &broken{Fake: f, call: func(c agent.Call, _ agent.Spec) agent.Call {
			return brokenCall{Call: c, wait: func() error { <-never; return nil }}
		}}
	}))
	err := contractCheck(t, "A21").Run(ctx, neverExits, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "waited in vain for the call to exit") {
		t.Errorf("got %v, want the check to wait for the call to exit", err)
	}
}

// contractCheck is the Contract's check of obligation.
func contractCheck(t *testing.T, obligation string) agent.Check {
	t.Helper()
	for _, check := range agent.Contract {
		if check.Obligation == obligation {
			return check
		}
	}
	t.Fatalf("the Contract has no check %s", obligation)
	return agent.Check{}
}

// runsOn runs every call on model, whichever model it asks for.
func runsOn(model string) broken {
	return broken{start: func(spec agent.Spec) agent.Spec {
		spec.Model = model
		return spec
	}}
}

// usageOfEachTurnAlone changes the usage a turn's end reports, the session's
// total so far, to the usage of that turn alone.
func usageOfEachTurnAlone() func(agent.Event) agent.Event {
	var mu sync.Mutex
	before := map[string]agent.Usage{} // each session's total as its last turn ended
	return func(e agent.Event) agent.Event {
		ended, ok := e.(agent.TurnEnded)
		if !ok {
			return e
		}
		mu.Lock()
		defer mu.Unlock()
		total, last := ended.Return.Usage, before[ended.Return.Session]
		before[ended.Return.Session] = total
		alone := agent.Usage{Models: map[string]agent.Spend{}, Context: total.Context}
		for model, t := range total.Models {
			l := last.Models[model]
			alone.Models[model] = agent.Spend{Input: t.Input - l.Input, CacheWrite: t.CacheWrite - l.CacheWrite,
				CacheRead: t.CacheRead - l.CacheRead, Output: t.Output - l.Output, Dollars: t.Dollars - l.Dollars}
		}
		ended.Return.Usage = alone
		return ended
	}
}

// usageUnderANewModelEachTurn files all the usage a turn's end reports under a
// model no earlier turn named, so its total is right but no model's is.
func usageUnderANewModelEachTurn() func(agent.Event) agent.Event {
	var mu sync.Mutex
	turns := 0
	return func(e agent.Event) agent.Event {
		ended, ok := e.(agent.TurnEnded)
		if !ok {
			return e
		}
		mu.Lock()
		defer mu.Unlock()
		turns++
		ended.Return.Usage.Models = map[string]agent.Spend{fmt.Sprint("model-", turns): ended.Return.Usage.Total()}
		return ended
	}
}

// fingerprintOfEachAsking gives a role a fingerprint of its own each time it's
// asked for one, as one that hashed when it was asked would.
func fingerprintOfEachAsking() func(*agenttest.Fake, agent.Role) string {
	var asked atomic.Int64
	return func(f *agenttest.Fake, role agent.Role) string {
		return fmt.Sprint(f.Fingerprint(role), " ", asked.Add(1))
	}
}

// A broken fake changes what it starts from, the calls it starts, what it
// reads, or a role's fingerprint.
type broken struct {
	*agenttest.Fake
	start       func(agent.Spec) agent.Spec
	call        func(agent.Call, agent.Spec) agent.Call
	read        func(f *agenttest.Fake, spec agent.Spec, offset int64) ([]agent.Event, int64, error)
	fingerprint func(f *agenttest.Fake, role agent.Role) string
}

func (b *broken) Fingerprint(role agent.Role) string {
	if b.fingerprint != nil {
		return b.fingerprint(b.Fake, role)
	}
	return b.Fake.Fingerprint(role)
}

func (b *broken) Start(spec agent.Spec) (agent.Call, error) {
	if b.start != nil {
		spec = b.start(spec)
	}
	c, err := b.Fake.Start(spec)
	if err == nil && b.call != nil {
		c = b.call(c, spec)
	}
	return c, err
}

func (b *broken) Read(spec agent.Spec, offset int64) ([]agent.Event, int64, error) {
	if b.read != nil {
		return b.read(b.Fake, spec, offset)
	}
	return b.Fake.Read(spec, offset)
}

// eachEvent reads as the fake does, then changes each event, or drops it when
// change returns nil.
func eachEvent(change func(agent.Event) agent.Event) func(*agenttest.Fake, agent.Spec, int64) ([]agent.Event, int64, error) {
	return func(f *agenttest.Fake, spec agent.Spec, offset int64) ([]agent.Event, int64, error) {
		events, next, err := f.Read(spec, offset)
		var changed []agent.Event
		for _, e := range events {
			if e = change(e); e != nil {
				changed = append(changed, e)
			}
		}
		return changed, next, err
	}
}

type brokenCall struct {
	agent.Call
	interrupt, closeInput, wait func() error
}

func (c brokenCall) Interrupt() error  { return or(c.interrupt, c.Call.Interrupt)() }
func (c brokenCall) CloseInput() error { return or(c.closeInput, c.Call.CloseInput)() }
func (c brokenCall) Wait() error       { return or(c.wait, c.Call.Wait)() }

func or(f, otherwise func() error) func() error {
	if f != nil {
		return f
	}
	return otherwise
}

// startRefuser's Start refuses a new session under an ID it has started, as the
// fake once did, rather than start a call that says why.
type startRefuser struct {
	*agenttest.Fake
	mu      sync.Mutex
	started map[string]bool
}

func (f *startRefuser) Start(spec agent.Spec) (agent.Call, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !spec.Resume && f.started[spec.Session] {
		return nil, fmt.Errorf("there's a session %s already", spec.Session)
	}
	f.started[spec.Session] = true
	return f.Fake.Start(spec)
}

// firstInstructions starts each role's calls with the instructions the role had
// when it first started one, from a copy it keeps beside them, as an agent
// that cached them would. Its fingerprints follow the instructions as they
// are now.
type firstInstructions struct{ *agenttest.Fake }

func (f firstInstructions) Start(spec agent.Spec) (agent.Call, error) {
	if spec.Role == "" {
		return f.Fake.Start(spec)
	}
	first := spec.Role + ".first"
	if _, err := os.Stat(filepath.Join(f.Roles, string(first))); errors.Is(err, os.ErrNotExist) {
		instructions, err := os.ReadFile(filepath.Join(f.Roles, string(spec.Role)))
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(f.Roles, string(first)), instructions, 0o644); err != nil {
			return nil, err
		}
	}
	spec.Role = first
	return f.Fake.Start(spec)
}

// forgetful reads only the calls it started itself, as an agent that kept what
// a call did in memory would.
type forgetful struct {
	*agenttest.Fake
	mu      sync.Mutex
	started map[string]bool
}

func (f *forgetful) Start(spec agent.Spec) (agent.Call, error) {
	f.mu.Lock()
	f.started[spec.Output] = true
	f.mu.Unlock()
	return f.Fake.Start(spec)
}

func (f *forgetful) Read(spec agent.Spec, offset int64) ([]agent.Event, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.started[spec.Output] {
		return nil, offset, nil
	}
	return f.Fake.Read(spec, offset)
}
