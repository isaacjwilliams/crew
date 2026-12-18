# Agent

The agent connection is the one interface through which the worker machine starts an agent call, steers it, follows what it does and reads back what it returned: `agent.Agent` and `agent.Call`, in `cmd/crew/agent`. Nothing in it names an agent. Each agent crew can run is an implementation of its own, and every one keeps these obligations.

Each obligation is a check in `agent.Contract` that runs against any implementation, in a scratch directory, with prompts any agent can follow. `agenttest.Fake` passes every check in `go test`, and each check fails against copies of the fake that each break a part of its obligation. Claude Code's implementation, `cmd/crew/agent/claude`, passes A1 to A5, A7 and A10 to A15 in `go test` too, each replayed from a recording of the check run against real Claude Code on Haiku. A6, A8 and A9 wait on files and processes the agent's own commands make, which a replay doesn't run: they're left to a live run by `crew doctor`, still to be built. What one agent alone promises, such as its hooks firing, belongs to that agent's own checks.

## Obligations

- **A1** A call returns a result that meets its schema, in the session crew chose for it, with the usage and cost of the whole session so far, kept apart by model: a later turn's are the totals of every turn, for each model.
- **A2** A call that can't meet its schema ends its turn with `ErrNoResult`, and no result.
- **A3** A call that resumes a session carries it on, in the same session, and its usage counts the earlier calls', for each model.
- **A4** A call's events show its text, its tool calls and their ends, a subagent's text under the tool call that started it, and background work starting and ending.
- **A5** A message sent into a call while a tool runs is taken in, with the ID `Send` gave it, before the turn ends.
- **A6** An interrupt ends the turn, and what it was running, with `ErrInterrupted`. A call resuming the session carries on from what the interrupted turn did.
- **A7** A call whose input closes mid-turn ends that turn before it exits: with its result, or with `ErrInterrupted`.
- **A8** A call whose input has closed exits only once its background work has ended.
- **A9** Ending a call's group leaves nothing it started running: a background command, a command in a session of its own, or one that left the directory. The call then exits.
- **A10** Reading a running call's output a piece at a time, each read starting where the last ended, gives the same events as one read of the whole output after the call exits: none twice, none half-read.
- **A11** A call's events can be read as it runs, before its turn ends.
- **A12** A reader that didn't start a call reads the same events from its output as the one that did.
- **A13** A call that resumes a session the agent can't resume ends its only turn with `ErrCannotResume`, and does nothing else.
- **A14** In a call with no schema, a turn that ends of its own accord ends with no error and no result, and the agent's answer is its `Message`.
- **A15** Among a call's events, `Read` returns what's said about the call besides its agent's own output, each as a `Diagnostic` event: a warning beside its answer, say, or why the agent, or what starts it, couldn't run. A new session under an ID already in use is one: the agent refuses the session, but starting its call is no error, and the call's events say why it was refused.

The Go code these obligations speak for is below.

```covers
cmd/crew/agent.Agent
cmd/crew/agent.Call
cmd/crew/agent.Contract
cmd/crew/agent/agenttest.Fake
```
