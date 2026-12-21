package agenttest_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
)

func TestFakeKeepsTheContract(t *testing.T) {
	t.Parallel()
	requireGroups(t)
	for _, check := range agent.Contract {
		t.Run(check.Name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if err := check.Run(ctx, fake(newFake), t.TempDir()); err != nil {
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
					if err := check.Run(ctx, fake(broken), t.TempDir()); err == nil {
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
		{"A2", "no result", `a turn whose result can't meet its schema returned the error <nil> and the result "{\"n\":4}", not ErrNoResult and no result`},
	} {
		t.Run(tc.obligation+": "+tc.part, func(t *testing.T) {
			t.Parallel()
			for _, check := range agent.Contract {
				if check.Obligation != tc.obligation {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if err := check.Run(ctx, fake(breaks[check.Name][tc.part]), t.TempDir()); err == nil || !strings.HasPrefix(err.Error(), tc.want) {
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
	err := agent.Contract[0].Run(ctx, fake(func() agent.Agent { b := *blind; b.Fake = agenttest.New(); return &b }), t.TempDir())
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
			var check *agent.Check
			for i := range agent.Contract {
				if agent.Contract[i].Obligation == tc.obligation {
					check = &agent.Contract[i]
				}
			}
			if check == nil {
				t.Fatalf("no check has the obligation %s", tc.obligation)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			broke := tc.agent
			err := check.Run(ctx, fake(func() agent.Agent { b := broke; b.Fake = agenttest.New(); return &b }), t.TempDir())
			if err == nil || !strings.HasPrefix(err.Error(), tc.want) {
				t.Errorf("got %v, want it to start %q", err, tc.want)
			}
		})
	}
}

func newFake() agent.Agent { return agenttest.New() }

// fake is the implementation whose agents newAgent makes: the fake, or a
// broken copy of it. The fake runs any model a call asks for, and
// keeps a model's spend under the name a call asks for it by.
func fake(newAgent func() agent.Agent) agent.Implementation {
	return agent.Implementation{New: newAgent, Model: agent.Model{Name: "otter-1", InUsage: "otter-1"}}
}

// brokenFakes makes, for each check in the Contract, by its name, fakes that
// each break a part of the check's promise, by the part they break.
func brokenFakes(t *testing.T) map[string]map[string]func() agent.Agent {
	breaking := func(b broken) func() agent.Agent {
		return func() agent.Agent { b.Fake = agenttest.New(); return &b }
	}
	return map[string]map[string]func() agent.Agent{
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
		"a call's events show its text, its tool calls, a subagent's text, and background work starting and ending": {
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
		"a message sent into a running call is taken in": {
			"taken in": breaking(broken{read: eachEvent(func(e agent.Event) agent.Event {
				if _, ok := e.(agent.Taken); ok {
					return nil
				}
				return e
			})}),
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
		"a call exits only once its background work is done": {
			"exits only once": breaking(broken{call: func(c agent.Call, _ agent.Spec) agent.Call {
				return brokenCall{Call: c, wait: func() error { return nil }}
			}}),
		},
		"ending a call's group leaves nothing it started running": {
			"nothing running": breaking(broken{start: func(spec agent.Spec) agent.Spec {
				spec.Group.Name += "-elsewhere"
				t.Cleanup(func() { spec.Group.End(time.Second) })
				return spec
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
			"another reader": func() agent.Agent { return &forgetful{Fake: agenttest.New(), started: map[string]bool{}} },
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
			"Start still starts": func() agent.Agent { return &startRefuser{Fake: agenttest.New(), started: map[string]bool{}} },
		},
		"a call works in its group's directory": {
			"its directory": breaking(broken{start: func(spec agent.Spec) agent.Spec {
				spec.Group.Dir = t.TempDir()
				return spec
			}}),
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
	refusing := fake(func() agent.Agent { return &broken{Fake: agenttest.New(), read: refusals} })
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
	neverExits := fake(func() agent.Agent {
		return &broken{Fake: agenttest.New(), call: func(c agent.Call, _ agent.Spec) agent.Call {
			return brokenCall{Call: c, wait: func() error { <-never; return nil }}
		}}
	})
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

// A broken fake changes what it starts from, the calls it starts, or what it
// reads.
type broken struct {
	*agenttest.Fake
	start func(agent.Spec) agent.Spec
	call  func(agent.Call, agent.Spec) agent.Call
	read  func(f *agenttest.Fake, spec agent.Spec, offset int64) ([]agent.Event, int64, error)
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
